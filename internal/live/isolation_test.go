package live

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/recorder"
)

// edgeLog is the Mac as the recorder sees it, writing down every call the
// recorder makes of it, in order.
type edgeLog struct {
	mu    sync.Mutex
	dir   string // written as <dir>, so two runs compare
	calls []string
}

func (e *edgeLog) add(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, strings.ReplaceAll(fmt.Sprintf(format, args...), e.dir, "<dir>"))
}
func (e *edgeLog) AskMicrophone()          { e.add("AskMicrophone") }
func (e *edgeLog) Start(c recorder.Config) { e.add("Start %+v", c) }
func (e *edgeLog) Stop()                   { e.add("Stop") }
func (e *edgeLog) Show(recording bool, last, note string) {
	e.add("Show %v %q %q", recording, last, note)
}
func (e *edgeLog) Choices(c recorder.Choices)  { e.add("Choices %+v", c) }
func (e *edgeLog) SelectArea(display string)   { e.add("SelectArea %s", display) }
func (e *edgeLog) SelectWindow()               { e.add("SelectWindow") }
func (e *edgeLog) ChooseFolder(current string) { e.add("ChooseFolder %s", current) }
func (e *edgeLog) Reveal(path string)          { e.add("Reveal %s", path) }
func (e *edgeLog) Quit()                       { e.add("Quit") }

func (e *edgeLog) said() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}

// session records a meeting with Live Context on, turned off and on again
// halfway, with the live side wrapped around the recorder's edge by wrap
// and failing in its own way at two points, by trouble. It returns every
// call the recorder made of the Mac, and the files it left.
func session(t *testing.T, wrap func(recorder.Edge) recorder.Edge, trouble func()) ([]string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	log := &edgeLog{dir: dir}
	var mu sync.Mutex
	clock := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); clock = clock.Add(time.Second); return clock }
	app := recorder.New(wrap(log), recorder.Config{PieceSeconds: 4, Microphone: true}, filepath.Join(dir, "spool"), filepath.Join(dir, "out"), filepath.Join(dir, "settings.json"), now)
	if err := app.SetFreeSpaceReader(func(string) (int64, error) { return 100_000_000_000, nil }); err != nil {
		t.Fatal(err)
	}
	// Every call the recorder takes returns at once, whatever the live
	// side is doing.
	do := func(what string, call func()) {
		start := time.Now()
		call()
		if took := time.Since(start); took > time.Second {
			t.Fatalf("%s took %v", what, took)
		}
	}
	do("Displays", func() {
		app.Displays([]recorder.Display{{ID: "d1", Name: "Built-in", Width: 1512, Height: 982, Main: true}})
	})
	do("Show Live Context", func() { app.Menu(recorder.ToggleLive) })
	do("Start", func() { app.Menu(recorder.Start) })
	do("the microphone allowed", func() { app.Event(recorder.MicrophoneAllowed, "") })
	do("Started", func() { app.Event(recorder.Started, "") })
	opening, err := os.ReadFile("../spool/testdata/writer/init.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var media [][]byte
	for i := 1; i <= 3; i++ {
		b, err := os.ReadFile(fmt.Sprintf("../spool/testdata/writer/piece-%06d.mp4", i))
		if err != nil {
			t.Fatal(err)
		}
		media = append(media, b[len(opening):])
	}
	do("the opening segment", func() { app.Segment(true, opening) })
	trouble()
	do("a segment", func() { app.Segment(false, media[0]) })
	do("Show Live Context, off", func() { app.Menu(recorder.ToggleLive) })
	do("Show Live Context, on", func() { app.Menu(recorder.ToggleLive) })
	trouble()
	do("a segment", func() { app.Segment(false, media[1]) })
	do("Stop", func() { app.Menu(recorder.Stop) })
	do("the last segment", func() { app.Segment(false, media[2]) })
	do("Finished", func() { app.Event(recorder.Finished, "") })
	// Wait for the driver's end acknowledgement as well as publication.
	driver, err := app.UseSessions(recorder.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			files[rel] = strings.ReplaceAll(string(b), dir, "<dir>")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return log.said(), files
}

// listingArchive is On the Record with its lists, which come as lists
// says.
type listingArchive struct {
	fakeArchive
	lists func(ctx context.Context) (Library, error)
}

func (a *listingArchive) Library(ctx context.Context) (Library, error) { return a.lists(ctx) }

// TestTheRecorderIsTheSameWhateverTheLiveSideDoes records the same meeting
// with no live side, and then with the live side failing in each way it
// can: On the Record, its lists among them, down, slow, never answering,
// answering nonsense or panicking; the panel and recognition panicking or
// hanging; speech recognition refused, unsupported or failing, sound
// dropped, and a flood of words, naming someone the archive knows. Every
// call the recorder makes of the Mac, in order, and every file it leaves
// are the same each time, and no call it takes waits.
func TestTheRecorderIsTheSameWhateverTheLiveSideDoes(t *testing.T) {
	never := make(chan struct{})
	defer close(never)
	want, wantFiles := session(t, func(e recorder.Edge) recorder.Edge { return e }, func() {})
	opening, err := os.ReadFile("../spool/testdata/writer/init.mp4")
	if err != nil {
		t.Fatal(err)
	}
	expected := append([]byte(nil), opening...)
	for i := 1; i <= 3; i++ {
		piece, err := os.ReadFile(fmt.Sprintf("../spool/testdata/writer/piece-%06d.mp4", i))
		if err != nil {
			t.Fatal(err)
		}
		expected = append(expected, piece[len(opening):]...)
	}
	if wantFiles["out/2026-11-14 15.00.01 On Air.mp4"] != string(expected) || !strings.Contains(wantFiles["settings.json"], `"live": true`) {
		t.Fatal("the recording without the live side lost writer bytes or its saved setting")
	}
	nonsense := Found{Semantic: true, StrongMeetings: []string{"x", ""}, StrongItems: []string{"y"},
		Meetings: []Meeting{{ID: "x", Title: strings.Repeat("t", 1<<20), URL: "javascript:void(0)", Passages: []Passage{{}}}, {}},
		Items:    []Item{{ID: "y", Status: "open", URL: "http://[::1]:1/" + strings.Repeat("y", 1<<16)}}, Notes: []Note{{ID: "z", Why: []string{"close in meaning (NaN)"}}}}
	answers := map[string]func(context.Context, string) (Found, error){
		"down": func(context.Context, string) (Found, error) {
			return Found{}, fmt.Errorf("On the Record isn't answering on this Mac")
		},
		"slow":     func(ctx context.Context, _ string) (Found, error) { <-ctx.Done(); return Found{}, ctx.Err() },
		"never":    func(context.Context, string) (Found, error) { <-never; return Found{}, nil },
		"nonsense": func(context.Context, string) (Found, error) { return nonsense, nil },
		"panics":   func(context.Context, string) (Found, error) { panic("the archive broke") },
	}
	// The archive's lists fail in the same ways, and nonsense among them
	// is long, empty or strangely written.
	nonsenseLists := Library{
		Meetings: []Meeting{{ID: "x", Title: strings.Repeat("Zed Mid Caps ", 1<<12), URL: "javascript:void(0)", Summary: strings.Repeat("and Then Some ", 1<<12),
			People: []string{"", "  ", "?", "Priya", strings.Repeat("Priya ", 500)}}, {}},
		Items: []Item{{ID: "y", Owner: "/,&; and with", Text: strings.Repeat("Send Priya the Zed ", 1<<10), Ours: true, URL: "http://[::1]:1/" + strings.Repeat("y", 1<<16)}, {Ours: true}, {Owner: "Priya"}},
		Notes: []Note{{ID: "z", Title: "", Tags: []string{"", "-", "priya"}, URL: "file:///etc/passwd"}},
	}
	lists := map[string]func(context.Context) (Library, error){
		"down": func(context.Context) (Library, error) {
			return Library{}, fmt.Errorf("On the Record isn't answering on this Mac")
		},
		"slow":     func(ctx context.Context) (Library, error) { <-ctx.Done(); return Library{}, ctx.Err() },
		"never":    func(context.Context) (Library, error) { <-never; return Library{}, nil },
		"nonsense": func(context.Context) (Library, error) { return nonsenseLists, nil },
		"panics":   func(context.Context) (Library, error) { panic("the archive's lists broke") },
	}
	words := func(c *Controller) func() {
		return func() {
			for i := 0; i < 2000; i++ {
				c.Heard(Heard{Speaker: Speaker(i % 4), Text: fmt.Sprintf("word %d and more words", i), From: time.Now(), To: time.Now()})
			}
			// Questions, each asked of the archive, which fails as it does.
			for i := 0; i < 200; i++ {
				c.Said(Said{Began: time.Now(), Step: 100 * time.Millisecond, Mic: []float64{0.5, 0.5, 0.5}, Call: []float64{0.1, 0.1, 0.1},
					Segments: []Segment{{Text: fmt.Sprintf("how many mockups did Priya share in round %d?", i), At: 0, Length: 100 * time.Millisecond}}})
			}
			for _, p := range []Problem{SpeechRefused, SpeechUnsupported, SpeechFailed, SoundDropped, SpeechAllowed, 99} {
				c.Report(p, strings.Repeat("why ", 1000))
			}
			time.Sleep(60 * time.Millisecond)
		}
	}
	type failure struct {
		answer func(context.Context, string) (Found, error)
		lists  func(context.Context) (Library, error)
		screen *fakeScreen
	}
	failures := map[string]failure{
		"the panel panics":   {answer: answers["nonsense"], lists: lists["nonsense"], screen: &fakeScreen{broken: true}},
		"the panel hangs":    {answer: answers["nonsense"], lists: lists["nonsense"], screen: &fakeScreen{hang: never}},
		"everything at once": {answer: answers["panics"], lists: lists["panics"], screen: &fakeScreen{broken: true}},
		"recognition is fine": {answer: func(context.Context, string) (Found, error) { return strong("m1", "m2"), nil },
			lists: func(context.Context) (Library, error) { return madeUpLibrary(), nil }, screen: &fakeScreen{}},
		"no archive is set up": {answer: nil, screen: &fakeScreen{}},
	}
	for name, answer := range answers {
		failures["On the Record "+name] = failure{answer: answer, lists: lists[name], screen: &fakeScreen{}}
	}
	// Cards about names, and the standing card, as Live Context runs.
	cfg := fast
	cfg.Topics, cfg.TopicQuiet, cfg.TopicAgain, cfg.TopicLines, cfg.TopicTokens = true, Defaults.TopicQuiet, Defaults.TopicAgain, Defaults.TopicLines, Defaults.TopicTokens
	cfg.FirstMinute, cfg.HearShort, cfg.HearLong = Defaults.FirstMinute, Defaults.HearShort, Defaults.HearLong
	for name, f := range failures {
		t.Run(name, func(t *testing.T) {
			var archive Archive
			if f.answer != nil {
				archive = &listingArchive{fakeArchive: fakeArchive{answer: f.answer}, lists: f.lists}
			}
			// A judge is chosen, and fails in its own way: slow, never
			// answering, or panicking, by turns.
			judge := &fakeJudge{verdict: func(ctx context.Context, r Round) (Verdict, error) {
				switch len(r.Text) % 3 {
				case 0:
					<-ctx.Done()
					return Verdict{}, ctx.Err()
				case 1:
					<-never
				}
				panic("the model broke")
			}}
			// And its writer: slow, never answering, panicking, or
			// writing nonsense, by turns.
			var writes atomic.Int32
			writer := &fakeWriter{write: func(ctx context.Context, p Prompt) (string, error) {
				switch writes.Add(1) % 4 {
				case 0:
					<-ctx.Done()
					return "", ctx.Err()
				case 1:
					<-never
				case 2:
					return strings.Repeat("[99] {\"differs\": true} ", 10000), nil
				}
				panic("the model broke")
			}}
			c := Start(cfg, archive, f.screen, time.Now, map[string]Judge{"local": judge}, map[string]Writer{"local": writer})
			c.Judging("local")
			got, files := session(t, func(e recorder.Edge) recorder.Edge { return Tap(e, c) }, words(c))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("the recorder did something else with the live side:\n%s\n\nwithout it:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if !reflect.DeepEqual(files, wantFiles) {
				for path, want := range wantFiles {
					if got, ok := files[path]; !ok || got != want {
						t.Errorf("file differs with the live side: %s (got %d bytes, want %d)", path, len(got), len(want))
					}
				}
				t.Fatalf("the recorder left different files: got %d, want %d", len(files), len(wantFiles))
			}
		})
	}
}

// TestTheTapTellsTheLiveSideWhatTheRecorderDoes checks the other half:
// with the live side listening in, it learns that Live Context is on, what
// capture records, and when a recording runs.
func TestTheTapTellsTheLiveSideWhatTheRecorderDoes(t *testing.T) {
	screen := &fakeScreen{}
	c := Start(fast, &fakeArchive{answer: func(context.Context, string) (Found, error) { return Found{}, nil }}, screen, time.Now, nil, nil)
	dir := t.TempDir()
	app := recorder.New(Tap(&edgeLog{dir: dir}, c), recorder.Config{PieceSeconds: 4}, filepath.Join(dir, "spool"), filepath.Join(dir, "out"), filepath.Join(dir, "settings.json"), time.Now)
	if err := app.SetFreeSpaceReader(func(string) (int64, error) { return 100_000_000_000, nil }); err != nil {
		t.Fatal(err)
	}
	app.Displays([]recorder.Display{{ID: "d1", Name: "Built-in", Width: 1512, Height: 982, Main: true}, {ID: "d2", Name: "Studio", Width: 2560, Height: 1440}})
	app.PickDisplay("d2")
	app.Menu(recorder.ToggleLive)
	waitFor(t, "the question about speech recognition", func() bool { asks, _ := screen.said(); return asks == 1 })
	app.Menu(recorder.Start)
	app.Event(recorder.Started, "")
	waitFor(t, "listening", func() bool { _, l := screen.said(); return len(l) == 1 && l[0] })
	// The panel is shown in the same step as listening starts, just after.
	waitFor(t, "the panel", func() bool { return screen.last().Visible })
	if p := screen.last(); !p.Visible || p.Display != "d2" || p.Status != "Listening…" {
		t.Fatalf("while recording the panel shows %+v", p)
	}
	// Recording runs until capture has finished, after Stop.
	app.Menu(recorder.Stop)
	app.Event(recorder.Finished, "")
	waitFor(t, "listening to stop", func() bool { _, l := screen.said(); return len(l) == 2 && !l[1] })
	driver, err := app.UseSessions(recorder.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := driver.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}
