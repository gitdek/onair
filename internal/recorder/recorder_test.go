package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/spool"
)

// fakeEdge records what the app asked of the machine.
type fakeEdge struct {
	mu       sync.Mutex
	starts   int
	asked    []Config
	stops    int
	quits    int
	revealed []string
	shows    []shown
	choices  Choices
	areas    []string // displays an area was asked for on
	windows  int      // times a window was asked for
	asks     int      // times the microphone was asked for
	folders  []string // where the folder picker opened, each time it was asked for
}

type shown struct {
	recording  bool
	last, note string
}

func (e *fakeEdge) Start(c Config) {
	e.mu.Lock()
	e.starts++
	e.asked = append(e.asked, c)
	e.mu.Unlock()
}
func (e *fakeEdge) AskMicrophone() {
	e.mu.Lock()
	e.asks++
	e.mu.Unlock()
}
func (e *fakeEdge) Stop() { e.mu.Lock(); e.stops++; e.mu.Unlock() }
func (e *fakeEdge) Quit() { e.mu.Lock(); e.quits++; e.mu.Unlock() }
func (e *fakeEdge) Reveal(p string) {
	e.mu.Lock()
	e.revealed = append(e.revealed, p)
	e.mu.Unlock()
}
func (e *fakeEdge) Show(recording bool, last, note string) {
	e.mu.Lock()
	e.shows = append(e.shows, shown{recording, last, note})
	e.mu.Unlock()
}
func (e *fakeEdge) Choices(c Choices) { e.mu.Lock(); e.choices = c; e.mu.Unlock() }
func (e *fakeEdge) SelectArea(display string) {
	e.mu.Lock()
	e.areas = append(e.areas, display)
	e.mu.Unlock()
}
func (e *fakeEdge) SelectWindow() { e.mu.Lock(); e.windows++; e.mu.Unlock() }
func (e *fakeEdge) ChooseFolder(current string) {
	e.mu.Lock()
	e.folders = append(e.folders, current)
	e.mu.Unlock()
}
func (e *fakeEdge) latest() shown {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.shows) == 0 {
		return shown{}
	}
	return e.shows[len(e.shows)-1]
}
func (e *fakeEdge) counts() (starts, stops, quits int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.starts, e.stops, e.quits
}

// questions says how many times the microphone was asked for.
func (e *fakeEdge) questions() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.asks
}

// microphones says, for each start, whether it asked for the microphone.
func (e *fakeEdge) microphones() []bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	var asked []bool
	for _, c := range e.asked {
		asked = append(asked, c.Microphone)
	}
	return asked
}

type fixture struct {
	t        *testing.T
	edge     *fakeEdge
	app      *App
	config   Config
	spool    string
	out      string
	settings string
	at       time.Time // the clock, which a fresh process carries on
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, edge: &fakeEdge{}, config: Config{PieceSeconds: 4}, spool: filepath.Join(dir, "spool"), out: filepath.Join(dir, "recordings"),
		settings: filepath.Join(dir, "settings.json"), at: time.Date(2026, 11, 13, 18, 30, 0, 0, time.UTC)}
	f.app = f.newApp()
	return f
}

// withMicrophone is a fixture whose recordings ask for the microphone.
func withMicrophone(t *testing.T) *fixture {
	f := newFixture(t)
	f.config.Microphone = true
	f.app = f.newApp()
	return f
}

// newApp is a fresh process over the same directories.
func (f *fixture) newApp() *App {
	app := New(f.edge, f.config, f.spool, f.out, f.settings, func() time.Time { f.at = f.at.Add(time.Second); return f.at })
	if err := app.SetFreeSpaceReader(ampleSpace); err != nil {
		f.t.Fatal(err)
	}
	app.Displays([]Display{builtIn, wide})
	// Launch maintenance may outlive a test's last capture assertion. Drain
	// each App before TempDir removes files its worker still owns.
	f.t.Cleanup(func() { f.idle(app) })
	return app
}

func ampleSpace(string) (int64, error) { return 100_000_000_000, nil }

// idle waits for the join that follows a recording's end, and for the
// hand-overs under way.
func (f *fixture) idle(app *App) {
	f.t.Helper()
	app.mu.Lock()
	d := app.sessions
	app.mu.Unlock()
	if d == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Wait(ctx); err != nil {
		f.t.Fatal(err)
	}
}

// launch is a fresh process over the same directories, launched, once
// what its launch started is done.
func (f *fixture) launch() *App {
	f.t.Helper()
	app := f.newApp()
	app.Launched()
	f.idle(app)
	return app
}

// handed is what the menu says once the last recording was handed over,
// after what it says of the recording: where it went.
func (f *fixture) handed(note string) string {
	f.t.Helper()
	return join(note, fmt.Sprintf("Handed “%s” to “%s”.", filepath.Base(f.edge.latest().last), filepath.Base(f.out)))
}

func (f *fixture) files() []string {
	f.t.Helper()
	entries, err := os.ReadDir(f.out)
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (f *fixture) record(app *App, media ...string) {
	f.t.Helper()
	app.Menu(Start)
	app.Event(Started, "")
	app.Segment(true, fixtureOpening())
	for _, m := range media {
		app.Segment(false, fixtureMedia(m))
	}
}

func TestARecordingIsJoinedWhenItStops(t *testing.T) {
	f := newFixture(t)
	f.app.Launched()
	if s := f.edge.latest(); s.recording || s.last != "" || s.note != "" {
		t.Fatalf("a first launch shows %+v", s)
	}
	f.app.Menu(Start)
	if s := f.edge.latest(); s.recording || s.note != "Starting…" {
		t.Fatalf("before capture runs the dot shows %+v", s)
	}
	f.app.Event(Started, "")
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("while recording the dot shows %+v", s)
	}
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Segment(false, fixtureMedia("two|"))
	f.app.Menu(Stop)
	if _, stops, _ := f.edge.counts(); stops != 1 {
		t.Fatalf("stop was asked %d times", stops)
	}
	// The writer hands its last segment over before it says it finished.
	f.app.Segment(false, fixtureMedia("three|"))
	f.app.Event(Finished, "")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 || names[0] != "2026-11-13 18.30.01 On Air.mp4" {
		t.Fatalf("recordings: %v", names)
	}
	path := filepath.Join(f.out, names[0])
	if got, _ := os.ReadFile(path); string(got) != fixtureMovie("one|", "two|", "three|") {
		t.Fatalf("the recording holds %q", got)
	}
	if s := f.edge.latest(); s.recording || s.last != path || s.note != "Handed “2026-11-13 18.30.01 On Air.mp4” to “recordings”." {
		t.Fatalf("after stopping the dot shows %+v", s)
	}
	// Joined and handed over, so it isn't taken for one that was cut short,
	// nor handed over again.
	f.launch()
	if names := f.files(); len(names) != 1 {
		t.Fatalf("a finished recording was recovered again: %v", names)
	}
	f.app.Menu(ShowLast)
	f.app.Menu(OpenFolder)
	if len(f.edge.revealed) != 2 || f.edge.revealed[0] != path || f.edge.revealed[1] != f.out {
		t.Fatalf("revealed %v", f.edge.revealed)
	}
}

func TestOneRecordingAtATime(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	f.app.Menu(Start)
	if starts, _, _ := f.edge.counts(); starts != 1 {
		t.Fatalf("a second recording was started: %d", starts)
	}
	if s := f.edge.latest(); !s.recording || !strings.Contains(s.note, "already recording") {
		t.Fatalf("a refused start shows %+v", s)
	}
	entries := recordingDirs(t, f.spool)
	if len(entries) != 1 {
		t.Fatalf("a refused start made a second recording: %v", entries)
	}
	// Stop does nothing when nothing is recording.
	idleApp := newFixture(t)
	idleApp.app.Menu(Stop)
	if _, stops, _ := idleApp.edge.counts(); stops != 0 {
		t.Fatal("stop was asked with nothing recording")
	}
}

// A kill leaves the pieces and no word of how it ended. The next launch
// resumes what is whole, and Stop joins it once, leaving the pieces in place.
func TestAKilledRecordingIsRecoveredAtTheNextLaunch(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|", "two|")
	// Killed: no Stop, no Finished. A part of piece 3 never got its name.
	dirs := recordingDirs(t, f.spool)
	rec := filepath.Join(f.spool, dirs[0].Name())
	if err := os.WriteFile(filepath.Join(rec, ".piece-000003.mp4.part"), []byte("OPEN|thr"), 0o600); err != nil {
		t.Fatal(err)
	}
	if names := f.files(); len(names) != 0 {
		t.Fatalf("something was joined before the recording ended: %v", names)
	}
	f.app = f.launch()
	if s := f.edge.latest(); !s.recording || len(f.files()) != 0 {
		t.Fatal("recent recording did not resume before finishing")
	}
	f.app.Event(Started, "")
	f.app.Menu(Stop)
	f.app.Event(Finished, "")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 || names[0] != "2026-11-13 18.30.01 On Air.mp4" {
		t.Fatalf("recovered: %v", names)
	}
	path := filepath.Join(f.out, names[0])
	if got, _ := os.ReadFile(path); string(got) != fixtureMovie("one|", "two|") {
		t.Fatalf("the recovered recording holds %q", got)
	}
	// Handed over as any other recording is.
	if s := f.edge.latest(); s.recording || s.last != path || s.note != f.handed("Recovered a recording that was cut short: 2 pieces, about 8s.") {
		t.Fatalf("after recovery the dot shows %+v", s)
	}
	if _, err := os.Stat(filepath.Join(rec, ".piece-000003.mp4.part")); !os.IsNotExist(err) {
		t.Fatal("recovery left an open hidden remnant")
	}
	for name, want := range map[string]string{"piece-000001.mp4": fixtureMovie("one|"), "piece-000002.mp4": fixtureMovie("two|")} {
		if got, err := os.ReadFile(filepath.Join(rec, name)); err != nil || string(got) != want {
			t.Fatalf("recovery changed %s: %q, %v", name, got, err)
		}
	}
	f.launch()
	if names := f.files(); len(names) != 1 {
		t.Fatalf("a recording was recovered twice: %v", names)
	}
}

func TestCaptureThatStopsByItselfKeepsWhatItRecorded(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	f.app.Event(Failed, "capture stopped: the display went away.")
	if starts, _, _ := f.edge.counts(); starts != 2 {
		t.Fatal("unexpected capture end did not request a replacement")
	}
	f.app.Event(TargetGone, "the established display went away.")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 {
		t.Fatalf("recordings: %v", names)
	}
	s := f.edge.latest()
	if s.recording || s.last != filepath.Join(f.out, names[0]) || !strings.Contains(s.note, "the display went away") || !strings.Contains(s.note, "1 piece, about 4s") {
		t.Fatalf("after capture stopped the dot shows %+v", s)
	}
	// Capture that never started leaves nothing behind, and says why.
	g := newFixture(t)
	g.app.Menu(Start)
	g.app.Event(Failed, "On Air can't see the screen.")
	g.idle(g.app)
	if s := g.edge.latest(); s.recording || s.last != "" || !strings.Contains(s.note, "Nothing was recorded") || !strings.Contains(s.note, "On Air can't see the screen.") {
		t.Fatalf("a start that failed shows %+v", s)
	}
	if entries := recordingDirs(t, g.spool); len(entries) != 1 {
		t.Fatalf("empty acceptance lost its durable recording: %v", entries)
	}
	g.app.Menu(Start)
	if starts, _, _ := g.edge.counts(); starts != 2 {
		t.Fatal("a failed start can't be tried again")
	}
}

func TestAPieceThatCantBeWrittenStopsTheRecording(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	dirs := recordingDirs(t, f.spool)
	rec := filepath.Join(f.spool, dirs[0].Name())
	block := filepath.Join(rec, ".piece-000002.mp4.part")
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(block)
	f.app.Segment(false, fixtureMedia("two|"))
	if _, stops, _ := f.edge.counts(); stops != 1 {
		t.Fatalf("stop was asked %d times after a piece couldn't be written", stops)
	}
	if s := f.edge.latest(); !strings.Contains(s.note, "a piece couldn't be written") {
		t.Fatalf("a failed piece shows %+v", s)
	}
	os.Remove(block)
	f.app.Event(Finished, "")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 {
		t.Fatalf("recordings: %v", names)
	}
	if got, _ := os.ReadFile(filepath.Join(f.out, names[0])); string(got) != fixtureMovie("one|") {
		t.Fatalf("the recording holds %q", got)
	}
	if s := f.edge.latest(); !strings.Contains(s.note, "a piece couldn't be written") {
		t.Fatalf("the reason was lost: %+v", s)
	}
}

// A piece that can't be written once Stop was pressed ends the recording
// early. Nothing stops for it, since capture is stopping already, and the
// menu says so once the recording is saved.
func TestAPieceThatCantBeWrittenAfterStopIsSaid(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	f.app.Menu(Stop)
	dirs := recordingDirs(t, f.spool)
	rec := filepath.Join(f.spool, dirs[0].Name())
	block := filepath.Join(rec, ".piece-000002.mp4.part")
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(block)
	f.app.Segment(false, fixtureMedia("two|"))
	os.Remove(block)
	if _, stops, _ := f.edge.counts(); stops != 1 {
		t.Fatalf("stop was asked %d times", stops)
	}
	f.app.Event(Finished, "")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 {
		t.Fatalf("recordings: %v", names)
	}
	if got, _ := os.ReadFile(filepath.Join(f.out, names[0])); string(got) != fixtureMovie("one|") {
		t.Fatalf("the recording holds %q", got)
	}
	if s := f.edge.latest(); s.last != filepath.Join(f.out, names[0]) || !strings.Contains(s.note, "a piece couldn't be written") {
		t.Fatalf("a last piece that couldn't be written shows %+v", s)
	}
}

// What capture says it left out of a recording is said once it is saved.
func TestWhatCaptureLeftOutIsSaid(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	f.app.Menu(Stop)
	f.app.Event(Finished, "0 frames and 3 sound buffers were dropped, and 0 frames of sound came too late or too early to mix.")
	f.idle(f.app)
	if s := f.edge.latest(); s.last == "" || !strings.Contains(s.note, "3 sound buffers were dropped") {
		t.Fatalf("what capture left out shows %+v", s)
	}
}

// Every recording a launch finds is said, the ones it couldn't join with
// where their pieces are, so one that is recovered doesn't hide another
// that wasn't.
func TestEveryRecoveryIsSaid(t *testing.T) {
	f := newFixture(t)
	// Leave the newer capture unfinished, with no old launch worker still
	// writing when the fresh App opens the same spool.
	f.record(f.app, "one|")
	f.idle(f.app)
	// An older recording whose join output is blocked.
	bad, err := spool.Create(f.spool, "2026-11-13 18.00.00")
	if err != nil {
		t.Fatal(err)
	}
	if err := bad.PutOpening(fixtureOpening()); err != nil {
		t.Fatal(err)
	}
	if err := bad.PutPiece(1, fixtureMedia("a|")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bad.Dir, ".2026-11-13 18.00.00 On Air (recovered).mp4.part", "blocked"), 0o700); err != nil {
		t.Fatal(err)
	}
	// This checks both finish notices; the newer capture is too old to resume.
	f.at = f.at.Add(11 * time.Minute)
	f.launch()
	names := f.files()
	if len(names) != 1 || names[0] != "2026-11-13 18.30.01 On Air.mp4" {
		t.Fatalf("recovered: %v", names)
	}
	s := f.edge.latest()
	if s.last != filepath.Join(f.out, names[0]) || !strings.Contains(s.note, "safe in pieces in "+bad.Dir+",") ||
		!strings.Contains(s.note, "Recovered a recording that was cut short: 1 piece, about 4s.") {
		t.Fatalf("after recovery the dot shows %+v", s)
	}
}

func TestAFailedJoinLeavesThePieces(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	// A blocked output causes a real join failure without damaging media.
	dirs := recordingDirs(t, f.spool)
	rec := filepath.Join(f.spool, dirs[0].Name())
	bad := filepath.Join(rec, "."+first+".part")
	if err := os.MkdirAll(filepath.Join(bad, "blocked"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.app.Menu(Stop)
	f.app.Event(Finished, "")
	f.idle(f.app)
	// The menu says where the pieces are, and Show opens their folder.
	s := f.edge.latest()
	if s.recording || s.last != rec || !strings.Contains(s.note, "safe in pieces in "+rec+",") {
		t.Fatalf("a failed join shows %+v", s)
	}
	f.app.Menu(ShowLast)
	if len(f.edge.revealed) != 1 || f.edge.revealed[0] != rec {
		t.Fatalf("revealed %v", f.edge.revealed)
	}
	if got, _ := os.ReadFile(filepath.Join(rec, "piece-000001.mp4")); string(got) != fixtureMovie("one|") {
		t.Fatalf("the piece is %q", got)
	}
	// Nothing was handed over, and nothing waits to be.
	if names := f.files(); len(names) != 0 {
		t.Fatalf("recordings: %v", names)
	}
	if _, err := os.Stat(filepath.Join(rec, "handover.json")); !os.IsNotExist(err) {
		t.Fatalf("a hand-over was kept for a recording that wasn't joined: %v", err)
	}
	// With the way clear, the next launch joins it, and hands it over.
	if err := os.RemoveAll(bad); err != nil {
		t.Fatal(err)
	}
	f.launch()
	if names := f.files(); len(names) != 1 || names[0] != first {
		t.Fatalf("recordings: %v", names)
	}
}

func TestQuitFinishesTheRecordingFirst(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	f.app.Menu(Quit)
	if _, stops, quits := f.edge.counts(); stops != 1 || quits != 0 {
		t.Fatalf("quit while recording: %d stops, %d quits", stops, quits)
	}
	f.app.Event(Finished, "")
	f.idle(f.app)
	for i := 0; i < 2000; i++ {
		if _, _, quits := f.edge.counts(); quits == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, _, quits := f.edge.counts(); quits != 1 || len(f.files()) != 1 {
		t.Fatalf("after the recording finished: %d quits, %v", quits, f.files())
	}
	g := newFixture(t)
	g.app.Menu(Quit)
	g.idle(g.app)
	if _, _, quits := g.edge.counts(); quits != 1 {
		t.Fatal("quit with nothing recording didn't quit")
	}
}

// The display is recorded without the microphone rather than not at all,
// and the menu says so while it records and after.
func TestTheDisplayIsRecordedWhenTheMicrophoneCantBe(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(MicrophoneFailed, "no microphone was found.")
	if asked := f.edge.microphones(); len(asked) != 2 || !asked[0] || asked[1] {
		t.Fatalf("starts asked for the microphone: %v", asked)
	}
	if s := f.edge.latest(); s.recording || s.note != "Starting without the microphone…" {
		t.Fatalf("starting again shows %+v", s)
	}
	f.app.Event(Started, "")
	if s := f.edge.latest(); !s.recording || s.note != "The microphone isn't being recorded: no microphone was found." {
		t.Fatalf("recording without the microphone shows %+v", s)
	}
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Menu(Stop)
	f.app.Event(Finished, "")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 {
		t.Fatalf("recordings: %v", names)
	}
	if s := f.edge.latest(); s.recording || s.last != filepath.Join(f.out, names[0]) || s.note != f.handed("The microphone wasn't recorded: no microphone was found.") {
		t.Fatalf("after stopping the dot shows %+v", s)
	}
	// The next recording asks for the microphone again.
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	if asked := f.edge.microphones(); len(asked) != 3 || !asked[2] || f.edge.questions() != 2 {
		t.Fatalf("starts asked for the microphone: %v", asked)
	}
	f.app.Event(Started, "")
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("recording with the microphone shows %+v", s)
	}
}

func TestTheMicrophoneIsLeftOutOnceARecording(t *testing.T) {
	// Capture that doesn't start without the microphone either has failed,
	// and nothing is kept.
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(MicrophoneFailed, "On Air isn't allowed to use it.")
	f.app.Event(Failed, "On Air can't see the screen.")
	f.idle(f.app)
	if starts, _, _ := f.edge.counts(); starts != 2 {
		t.Fatalf("capture was started %d times", starts)
	}
	if s := f.edge.latest(); s.recording || s.last != "" || !strings.Contains(s.note, "Nothing was recorded") || !strings.Contains(s.note, "On Air can't see the screen.") {
		t.Fatalf("a start that failed shows %+v", s)
	}
	if entries := recordingDirs(t, f.spool); len(entries) != 1 {
		t.Fatalf("empty acceptance lost its durable recording: %v", entries)
	}
	// A second word about the microphone is a failure, not a third start.
	g := withMicrophone(t)
	g.app.Menu(Start)
	g.app.Event(MicrophoneAllowed, "")
	g.app.Event(MicrophoneFailed, "capture didn't start with it.")
	g.app.Event(MicrophoneFailed, "capture didn't start with it, again.")
	g.idle(g.app)
	if starts, _, _ := g.edge.counts(); starts != 2 {
		t.Fatalf("capture was started %d times", starts)
	}
	if s := g.edge.latest(); s.recording || !strings.Contains(s.note, "Nothing was recorded") || !strings.Contains(s.note, "capture didn't start with it, again.") {
		t.Fatalf("a second microphone failure shows %+v", s)
	}
	// So is any word about it when none was asked for.
	h := newFixture(t)
	h.app.Menu(Start)
	h.app.Event(MicrophoneFailed, "no microphone was found.")
	h.idle(h.app)
	if starts, _, _ := h.edge.counts(); starts != 1 {
		t.Fatalf("capture was started %d times", starts)
	}
}

// A recording that stops by itself says why, and that it has no microphone.
func TestARecordingWithoutTheMicrophoneThatStopsByItselfSaysBoth(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(MicrophoneFailed, "no microphone was found.")
	f.app.Event(Started, "")
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Event(Failed, "capture stopped: the display went away.")
	f.app.Event(MicrophoneAllowed, "")
	if starts, _, _ := f.edge.counts(); starts != 3 {
		t.Fatal("unexpected capture end did not request a replacement")
	}
	f.app.Event(TargetGone, "the established display went away.")
	f.idle(f.app)
	s := f.edge.latest()
	if !strings.Contains(s.note, "the display went away") || !strings.HasSuffix(s.note, f.handed("The microphone wasn't recorded: no microphone was found.")) {
		t.Fatalf("the dot shows %+v", s)
	}
}

// Quit while capture is starting keeps what it records, as Quit while
// recording does, and quits once it is joined.
func TestQuitWhileStartingFinishesTheRecording(t *testing.T) {
	f := newFixture(t)
	f.app.Menu(Start)
	f.app.Menu(Quit)
	if _, stops, quits := f.edge.counts(); stops != 0 || quits != 0 {
		t.Fatalf("quit while starting: %d stops, %d quits", stops, quits)
	}
	f.app.Event(Started, "")
	if _, stops, _ := f.edge.counts(); stops != 1 {
		t.Fatalf("capture that started after Quit was stopped %d times", stops)
	}
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Event(Finished, "")
	f.idle(f.app)
	for i := 0; i < 2000; i++ {
		if _, _, quits := f.edge.counts(); quits == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, _, quits := f.edge.counts(); quits != 1 || len(f.files()) != 1 {
		t.Fatalf("after the recording finished: %d quits, %v", quits, f.files())
	}
	// Quit while the microphone is being left out doesn't start again.
	g := withMicrophone(t)
	g.app.Menu(Start)
	g.app.Event(MicrophoneAllowed, "")
	g.app.Menu(Quit)
	g.app.Event(MicrophoneFailed, "no microphone was found.")
	g.idle(g.app)
	for i := 0; i < 2000; i++ {
		if _, _, quits := g.edge.counts(); quits == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if starts, _, quits := g.edge.counts(); starts != 1 || quits != 1 {
		t.Fatalf("quit while starting with the microphone: %d starts, %d quits", starts, quits)
	}
}

// The microphone is asked for before capture starts. Capture starts once
// there is an answer, with the microphone when it is allowed.
func TestTheMicrophoneIsAskedForBeforeCaptureStarts(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	if starts, _, _ := f.edge.counts(); starts != 0 || f.edge.questions() != 1 {
		t.Fatalf("Start asked for the microphone %d times and started capture %d times", f.edge.questions(), starts)
	}
	waiting := "Recording starts once macOS's question about the microphone is answered."
	if s := f.edge.latest(); s.recording || s.note != waiting || f.edge.latestChoices().Open {
		t.Fatalf("while the microphone is asked for the dot shows %+v, %+v", s, f.edge.latestChoices())
	}
	// Another Start waits for the same answer, and asks nothing more.
	f.app.Menu(Start)
	if starts, _, _ := f.edge.counts(); starts != 0 || f.edge.questions() != 1 {
		t.Fatalf("a second Start asked for the microphone %d times and started capture %d times", f.edge.questions(), starts)
	}
	if s := f.edge.latest(); s.recording || s.note != waiting {
		t.Fatalf("a second Start shows %+v", s)
	}
	f.app.Event(MicrophoneAllowed, "")
	if asked := f.edge.microphones(); len(asked) != 1 || !asked[0] {
		t.Fatalf("starts asked for the microphone: %v", asked)
	}
	if s := f.edge.latest(); s.recording || s.note != "Starting…" {
		t.Fatalf("once allowed the dot shows %+v", s)
	}
	f.app.Event(Started, "")
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("recording with the microphone shows %+v", s)
	}
	// An answer that nothing waits for starts nothing.
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(MicrophoneRefused, "")
	if starts, _, _ := f.edge.counts(); starts != 1 {
		t.Fatalf("capture was started %d times", starts)
	}
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("a late answer shows %+v", s)
	}
	// A recording without the microphone doesn't ask for it.
	g := newFixture(t)
	g.app.Menu(Start)
	if starts, _, _ := g.edge.counts(); starts != 1 || g.edge.questions() != 0 {
		t.Fatalf("without the microphone, Start asked for it %d times and started capture %d times", g.edge.questions(), starts)
	}
}

// A refused microphone leaves the recording without it, and the menu says
// so and how to allow it, while it records and once it is saved. The next
// recording asks again.
func TestARefusedMicrophoneIsSaidWithHowToAllowIt(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Event(MicrophoneRefused, "")
	if asked := f.edge.microphones(); len(asked) != 1 || asked[0] {
		t.Fatalf("starts asked for the microphone: %v", asked)
	}
	if s := f.edge.latest(); s.recording || s.note != "Starting without the microphone…" {
		t.Fatalf("starting without the microphone shows %+v", s)
	}
	f.app.Event(Started, "")
	refused := "On Air isn't allowed to use it. Allow On Air in System Settings, Privacy & Security, Microphone, then start a new recording."
	if s := f.edge.latest(); !s.recording || s.note != "The microphone isn't being recorded: "+refused {
		t.Fatalf("recording without the microphone shows %+v", s)
	}
	// Word of the microphone's sound means nothing in a recording without it.
	f.app.Event(MicrophoneQuiet, "nothing came from it.")
	if s := f.edge.latest(); s.note != "The microphone isn't being recorded: "+refused {
		t.Fatalf("word of a microphone that isn't recorded shows %+v", s)
	}
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Menu(Stop)
	f.app.Event(Finished, "")
	f.idle(f.app)
	names := f.files()
	if len(names) != 1 {
		t.Fatalf("recordings: %v", names)
	}
	if s := f.edge.latest(); s.recording || s.last != filepath.Join(f.out, names[0]) || s.note != f.handed("The microphone wasn't recorded: "+refused) {
		t.Fatalf("after stopping the dot shows %+v", s)
	}
	// Allowed since, the next recording has it.
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(Started, "")
	if asked := f.edge.microphones(); len(asked) != 2 || !asked[1] || f.edge.questions() != 2 {
		t.Fatalf("starts asked for the microphone: %v, after %d questions", asked, f.edge.questions())
	}
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("recording with the microphone shows %+v", s)
	}
}

// Quit while the microphone is asked for quits at once: nothing has been
// recorded, nothing is left in the spool, and an answer after it starts
// nothing.
func TestQuitWhileTheMicrophoneIsAskedFor(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Menu(Quit)
	f.idle(f.app)
	for i := 0; i < 2000; i++ {
		if _, _, quits := f.edge.counts(); quits == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	f.app.Event(MicrophoneAllowed, "")
	if starts, _, quits := f.edge.counts(); starts != 0 || quits != 1 {
		t.Fatalf("quit while the microphone was asked for: %d starts, %d quits", starts, quits)
	}
	if entries := recordingDirs(t, f.spool); len(entries) != 1 {
		t.Fatalf("empty acceptance lost its durable recording: %v", entries)
	}
}

// The menu says when none of the microphone's sound has come, and stops
// saying it once it comes.
func TestTheMenuSaysWhenTheMicrophoneIsntHeard(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(Started, "")
	f.app.Event(MicrophoneQuiet, "only silence came from it.")
	quiet := "The microphone isn't being heard: only silence came from it. If macOS asked about the microphone, allow it, then stop and start again. Otherwise check that it's plugged in and not muted."
	if s := f.edge.latest(); !s.recording || s.note != quiet {
		t.Fatalf("a microphone that isn't heard shows %+v", s)
	}
	f.app.Event(MicrophoneHeard, "")
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("once the microphone is heard the dot shows %+v", s)
	}
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Menu(Stop)
	f.app.Event(Finished, "")
	f.idle(f.app)
	// It was heard in the end, so nothing is said of it once saved.
	if s := f.edge.latest(); s.recording || s.last == "" || s.note != f.handed("") {
		t.Fatalf("after stopping the dot shows %+v", s)
	}
	// Said with what else the menu says while recording.
	g := withMicrophone(t)
	g.connected(builtIn, wide)
	g.app.PickDisplay("B")
	g.connected(builtIn)
	g.app.Menu(Start)
	g.app.Event(MicrophoneAllowed, "")
	g.app.Event(Started, "")
	g.app.Event(MicrophoneQuiet, "")
	if s := g.edge.latest(); s.note != "The picked display isn't connected, so On Air is recording the main display. The microphone isn't being heard: none of its sound came. If macOS asked about the microphone, allow it, then stop and start again. Otherwise check that it's plugged in and not muted." {
		t.Fatalf("a fallback and a microphone that isn't heard show %+v", s)
	}
}

// A microphone that is never heard is said once the recording is saved,
// with what came instead, also when capture said so after Stop.
func TestAMicrophoneNeverHeardIsSaidOnceSaved(t *testing.T) {
	f := withMicrophone(t)
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(Started, "")
	f.app.Segment(true, fixtureOpening())
	f.app.Segment(false, fixtureMedia("one|"))
	f.app.Menu(Stop)
	f.app.Event(MicrophoneQuiet, "nothing came from it.")
	if s := f.edge.latest(); s.note != "Finishing…" {
		t.Fatalf("word of the microphone while finishing shows %+v", s)
	}
	f.app.Event(Finished, "")
	f.idle(f.app)
	saved := f.handed("The microphone wasn't heard: nothing came from it.")
	if s := f.edge.latest(); s.recording || s.last == "" || s.note != saved {
		t.Fatalf("after stopping the dot shows %+v", s)
	}
	// Word of it with nothing recording changes nothing.
	f.app.Event(MicrophoneQuiet, "only silence came from it.")
	f.app.Event(MicrophoneHeard, "")
	if s := f.edge.latest(); s.note != saved {
		t.Fatalf("word of the microphone after the recording shows %+v", s)
	}
	// The next recording starts afresh.
	f.app.Menu(Start)
	f.app.Event(MicrophoneAllowed, "")
	f.app.Event(Started, "")
	if s := f.edge.latest(); !s.recording || s.note != "" {
		t.Fatalf("the next recording shows %+v", s)
	}
}

// These fixtures use the same valid fragmented MP4 shape as the staging tests.
// Every named fragment is four seconds, matching the behavior tests' clock.
func wordFixture(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
func atomFixture(kind string, parts ...[]byte) []byte {
	b := bytes.Join(parts, nil)
	return bytes.Join([][]byte{wordFixture(uint32(8 + len(b))), []byte(kind), b}, nil)
}
func fullFixture(flags uint32, parts ...[]byte) []byte {
	return bytes.Join(append([][]byte{wordFixture(flags)}, parts...), nil)
}

// Valid synthetic boxes, the same shape used by the staging acceptance suite.
// Returned media excludes its opening, exactly as capture supplies it.
func mediaFixture(decode, duration uint32, payload string) (opening, media []byte) {
	tkhd := atomFixture("tkhd", fullFixture(3, make([]byte, 8), wordFixture(1), wordFixture(0), wordFixture(0), make([]byte, 60)))
	mdhd := atomFixture("mdhd", fullFixture(0, make([]byte, 8), wordFixture(1000), wordFixture(0), wordFixture(0)))
	hdlr := atomFixture("hdlr", fullFixture(0, wordFixture(0), []byte("vide"), make([]byte, 12), []byte("fixture\x00")))
	sample := make([]byte, 78)
	binary.BigEndian.PutUint16(sample[6:], 1)
	binary.BigEndian.PutUint16(sample[24:], 1920)
	binary.BigEndian.PutUint16(sample[26:], 1080)
	stsd := atomFixture("stsd", fullFixture(0, wordFixture(1), atomFixture("avc1", sample, atomFixture("avcC", []byte{1, 66, 0, 30, 255, 225, 0, 1, 103, 1, 0, 1, 104}))))
	track := atomFixture("trak", tkhd, atomFixture("mdia", mdhd, hdlr, atomFixture("minf", atomFixture("stbl", stsd))))
	trex := atomFixture("trex", fullFixture(0, wordFixture(1), wordFixture(1), wordFixture(0), wordFixture(0), wordFixture(0)))
	opening = bytes.Join([][]byte{atomFixture("ftyp", []byte("iso6"), wordFixture(0), []byte("iso6mp41")), atomFixture("moov", atomFixture("mvhd", fullFixture(0, make([]byte, 8), wordFixture(1000), wordFixture(0), make([]byte, 80))), track, atomFixture("mvex", trex))}, nil)
	moof := func(offset uint32) []byte {
		tfhd := atomFixture("tfhd", fullFixture(0x020018, wordFixture(1), wordFixture(duration), wordFixture(uint32(len(payload)))))
		tfdt := atomFixture("tfdt", fullFixture(0x01000000, binary.BigEndian.AppendUint64(nil, uint64(decode))))
		trun := atomFixture("trun", fullFixture(1, wordFixture(1), wordFixture(offset)))
		return atomFixture("moof", atomFixture("mfhd", fullFixture(0, wordFixture(1))), atomFixture("traf", tfhd, tfdt, trun))
	}
	media = bytes.Join([][]byte{moof(uint32(len(moof(0)) + 8)), atomFixture("mdat", []byte(payload))}, nil)
	return
}

func fixtureOpening() []byte {
	o, _ := mediaFixture(0, 4000, "")
	return o
}

func recordingDirs(t *testing.T, path string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var dirs []os.DirEntry
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e)
		}
	}
	return dirs
}

func fixtureMedia(payload string) []byte {
	_, m := mediaFixture(0, 4000, payload)
	return m
}

func fixtureMovie(payloads ...string) string {
	b := fixtureOpening()
	for _, p := range payloads {
		b = append(b, fixtureMedia(p)...)
	}
	return string(b)
}
