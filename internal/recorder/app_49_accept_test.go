package recorder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/mp4"
	"github.com/gitdek/onair/internal/spool"
)

// Integration contract for #49:
//
// New retains its signature and lazy construction. Launched and the ordinary
// Menu/Event/Segment path use one durable session driver per App. OpenSessions
// remains the independent constructor exercised by the preceding acceptance
// suite; its existing contracts and tests are preservation constraints.
//
// App.UseSessions(SessionOptions) (*SessionDriver, error) initializes and binds
// that SAME integrated driver, or returns it if already initialized. It permits
// injection of the existing Pieces, Finish and Boundary seams before launch.
// Display, when supplied here, observes notices AFTER App has shown them through
// Edge; its error withholds acknowledgement just as an interrupted display does.
// It must not replace App's capture, preflight, display or migration plumbing.
// Nil options use the real path. The returned driver's Wait/Snapshot are used
// for synchronization and observation, never to feed capture in these tests.
// Ordinary callers require no new call and the Mac bridge stays unchanged.
//
// The adapter keeps preparation of a capture request (target and microphone
// fallbacks) separate from session restart, with the same session identity and
// no restart after a latched Stop. Capturing controls the dot and Choices.Open;
// a previous recording's finish may add its notice but cannot change a newer
// recording's active target, microphone context or dot. Existing menu wording
// is preserved unless its facts change. New recordings keep the usual date/time
// names; their already selected joined targets do not gain a second recovered
// name on relaunch. A newly imported unjoined legacy recording can select its
// recovered name once. Empty sessions now say nothing recorded plus the cause.
//
// RetryFailed is appended after AskLocal (value 12); Choices.CanRetry reports
// failed/stopped join or delivery work. No menu item is added. Later retry
// success is Kind "hand-over", never another end for the acknowledged session.
//
// Existing tests needing edits are explicitly scoped by plan.json: convert all
// recorder-path OPEN| fixtures (including direct Segment calls and legacy
// setup) to valid boxes, retain assertions about capture and wording, replace
// state/handing waits, and ignore the session ledger when counting recordings.
// TestAKilledRecordingIsRecoveredAtTheNextLaunch must require hidden-remnant
// removal; TestAFailedJoinLeavesThePieces and TestEveryRecoveryIsSaid must cause
// an actual join failure, not treat one unreadable piece as fatal to the rest.
// New recordings lose eligible pieces at 72 hours; explicit old joined formats
// keep them. Empty and cancelled starts retain durable bookkeeping and report
// their cause. Live isolation still compares all edge calls and files.
// recorder/live_test.go, spool/spool_test.go, delivery/delivery_test.go and the
// previous session/pieces acceptance suites are preserved without edits.
//
// Build validation also adds a capacity regression through App for the last
// real 21,600th slot using the preceding core-generated boundary fixture
// technique, and checks that later media never writes slot 21,601. No model,
// proof, dependency or delivery production changes are part of this work.
//
// Merger work: after checks and merge, BEFORE rebuilding the owner's running
// app from main, run go test ./..., onair selftest, and a short recording that
// delivers whole without omitted pieces on the Mac. Run PRD 3/4 through the
// cores (launch recovers and delivers without restarting capture), repeat PRD 1
// for changed piece writes, and record actual results. PRD 6/7 await #27, 2
// awaits #28 and 5 awaits #29. Unavailable Docker/network checks are a handoff.

type show49 struct {
	Recording  bool
	Last, Note string
}

type edge49 struct {
	mu                 sync.Mutex
	starts             []Config
	stops, asks, quits int
	shows              []show49
	choices            Choices
	revealed           []string
}

func (e *edge49) AskMicrophone() { e.mu.Lock(); e.asks++; e.mu.Unlock() }
func (e *edge49) Start(c Config) { e.mu.Lock(); e.starts = append(e.starts, c); e.mu.Unlock() }
func (e *edge49) Stop()          { e.mu.Lock(); e.stops++; e.mu.Unlock() }
func (e *edge49) Quit()          { e.mu.Lock(); e.quits++; e.mu.Unlock() }
func (e *edge49) Show(on bool, last, note string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.shows = append(e.shows, show49{on, last, note})
}
func (e *edge49) Choices(c Choices)   { e.mu.Lock(); e.choices = c; e.mu.Unlock() }
func (e *edge49) SelectArea(string)   {}
func (e *edge49) SelectWindow()       {}
func (e *edge49) ChooseFolder(string) {}
func (e *edge49) Reveal(p string)     { e.mu.Lock(); e.revealed = append(e.revealed, p); e.mu.Unlock() }
func (e *edge49) counts() (int, int, int, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.starts), e.stops, e.asks, e.quits
}
func (e *edge49) view() (show49, Choices) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.shows) == 0 {
		return show49{}, e.choices
	}
	return e.shows[len(e.shows)-1], e.choices
}
func (e *edge49) history() []show49 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]show49(nil), e.shows...)
}
func (e *edge49) configs() []Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Config(nil), e.starts...)
}

type rig49 struct {
	t                   *testing.T
	root, out, settings string
	config              Config
	mu                  sync.Mutex
	at                  time.Time
	notices             []SessionNotice
	edge                *edge49
	app                 *App
	d                   *SessionDriver
}

var epoch49 = time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
var cut49 = errors.New("simulated App process interruption")

func new49(t *testing.T) *rig49 {
	t.Helper()
	dir := t.TempDir()
	p := &rig49{t: t, root: filepath.Join(dir, "spool"), out: filepath.Join(dir, "recordings"), settings: filepath.Join(dir, "settings.json"), config: Config{Rows: 1080, FPS: 15, PieceSeconds: 4}, at: epoch49, edge: &edge49{}}
	must45(t, os.Mkdir(p.out, 0o700))
	return p
}
func (p *rig49) clock() time.Time  { p.mu.Lock(); defer p.mu.Unlock(); return p.at }
func (p *rig49) time(at time.Time) { p.mu.Lock(); p.at = at; p.mu.Unlock() }
func (p *rig49) fresh() {
	p.edge = &edge49{}
	p.app = New(p.edge, p.config, p.root, p.out, p.settings, p.clock)
	p.app.Displays([]Display{builtIn, wide})
	must45(p.t, p.app.SetFreeSpaceReader(ampleSpace))
	p.mu.Lock()
	p.notices = nil
	p.mu.Unlock()
}
func use49(t *testing.T, a *App, opts SessionOptions) (*SessionDriver, error) {
	t.Helper()
	bound, ok := any(a).(interface {
		UseSessions(SessionOptions) (*SessionDriver, error)
	})
	if !ok {
		t.Fatal("App has no UseSessions integration: menu and capture still bypass the durable callers")
	}
	return bound.UseSessions(opts)
}
func (p *rig49) open(opts SessionOptions) error {
	p.fresh()
	observe := opts.Display
	opts.Display = func(n SessionNotice) error {
		// The callback observes production words; it neither renders them nor
		// manufactures a core outcome. Edge must have received them already.
		if n.Kind == "end" || n.Kind == "hand-over" {
			seen := false
			for _, s := range p.edge.history() {
				seen = seen || strings.Contains(s.Note, n.Text)
			}
			if !seen {
				return fmt.Errorf("notice %d was acknowledged without displaying its saved words", n.ID)
			}
		}
		p.mu.Lock()
		p.notices = append(p.notices, n)
		p.mu.Unlock()
		if observe != nil {
			return observe(n)
		}
		return nil
	}
	d, err := use49(p.t, p.app, opts)
	p.d = d
	return err
}
func wait49(d *SessionDriver) error {
	if d == nil {
		return errors.New("no bound driver")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.Wait(ctx)
}
func (p *rig49) wait() { p.t.Helper(); must45(p.t, wait49(p.d)) }
func (p *rig49) notes(kind string) []SessionNotice {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []SessionNotice
	for _, n := range p.notices {
		if n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}
func (p *rig49) endNotice(id int) SessionNotice {
	p.t.Helper()
	var found []SessionNotice
	for _, n := range p.notes("end") {
		if n.ID == id {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		p.t.Fatalf("session %d has %d end notices: %+v", id, len(found), found)
	}
	return found[0]
}
func prompt49(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("%s waited for earlier media work", what)
	}
}
func (p *rig49) start() (int, string) {
	p.t.Helper()
	before, _, _, _ := p.edge.counts()
	p.app.Menu(Start)
	if p.config.Microphone {
		p.app.Event(MicrophoneAllowed, "")
	}
	if n, _, _, _ := p.edge.counts(); n != before+1 {
		p.t.Fatalf("Start did not ask for exactly one capture: %d -> %d", before, n)
	}
	p.app.Event(Started, "")
	s := p.d.Snapshot()
	id := s.Core.Control.Capture.ID
	if id == 0 || s.Directories[id] == "" {
		p.t.Fatal("App capture has no durable session owner")
	}
	return id, s.Directories[id]
}
func (p *rig49) feed(n int) []byte {
	p.t.Helper()
	o, _ := media45(0, 1000, "one")
	p.app.Segment(true, o)
	want := append([]byte(nil), o...)
	for i := 1; i <= n; i++ {
		_, m := media45(uint32((i-1)*1000), uint32(i*1000), fmt.Sprintf("app-piece-%d", i))
		p.app.Segment(false, m)
		want = append(want, m...)
	}
	return want
}
func (p *rig49) end() { p.app.Menu(Stop); p.app.Event(Finished, ""); p.wait() }
func canRetry49(t *testing.T, e *edge49) bool {
	t.Helper()
	_, c := e.view()
	v := reflect.ValueOf(c).FieldByName("CanRetry")
	if !v.IsValid() || v.Kind() != reflect.Bool {
		t.Fatal("Choices.CanRetry must expose failed or stopped finishing work")
	}
	return v.Bool()
}
func retry49(p *rig49) { p.app.Menu(Action(12)) }
func movieNames49(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	must45(t, err)
	var names []string
	for _, e := range es {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasSuffix(n, ".mp4") && n != "init.mp4" && !strings.HasPrefix(n, "piece-") && !strings.HasPrefix(n, ".") {
			names = append(names, n)
		}
	}
	return names
}

func TestApp49DefaultWriterPath(t *testing.T) {
	p := new49(t)
	p.fresh()
	p.app.Launched()
	p.app.Menu(Start)
	// This first assertion uses only the unchanged normal entry points.
	k := saved45(t, p.root)
	if k.NextID != 2 || k.Records[1].Phase != session.Starting || k.Capacity != 65536 || k.RetryLimit != 3 {
		t.Fatalf("ordinary Start bypassed the session core: %+v", k)
	}
	dir := k.Directories[1]
	name := epoch49.Format("2006-01-02 15.04.05") + " On Air.mp4"
	if filepath.Base(dir) != epoch49.Format("2006-01-02 15.04.05") {
		t.Fatalf("ordinary directory name changed: %s", dir)
	}
	d, err := use49(t, p.app, SessionOptions{})
	must45(t, err)
	again, err := use49(t, p.app, SessionOptions{})
	must45(t, err)
	if again != d {
		t.Fatal("UseSessions opened a second driver for one App")
	}
	p.app.Event(Started, "")
	o := read45(t, "../spool/testdata/writer/init.mp4")
	p.app.Segment(true, o)
	want := append([]byte(nil), o...)
	durations := []int{2006, 2006, 2006, 2000, 2006, 64}
	for i, wantDuration := range durations {
		piece := read45(t, fmt.Sprintf("../spool/testdata/writer/piece-%06d.mp4", i+1))
		if !bytes.HasPrefix(piece, o) {
			t.Fatal("original writer fixture lost its opening")
		}
		ms, err := mp4.Inspect(bytes.NewReader(piece), o)
		must45(t, err)
		if ms != wantDuration {
			t.Fatalf("writer fixture %d duration %d", i+1, ms)
		}
		p.app.Segment(false, piece[len(o):])
		if !bytes.Equal(read45(t, filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", i+1))), piece) {
			t.Fatal("App changed a writer piece")
		}
		want = append(want, piece[len(o):]...)
	}
	p.app.Menu(Start)
	if starts, _, _, _ := p.edge.counts(); starts != 1 {
		t.Fatal("second Start invoked capture")
	}
	if s, _ := p.edge.view(); !s.Recording || !strings.Contains(s.Note, "already recording") {
		t.Fatal("second Start lost today's refusal notice")
	}
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	must45(t, wait49(d))
	if names := movieNames49(t, p.out); !reflect.DeepEqual(names, []string{name}) {
		t.Fatalf("archive files: %v", names)
	}
	if !bytes.Equal(read45(t, filepath.Join(p.out, name)), want) {
		t.Fatal("App did not deliver all six original writer pieces byte for byte")
	}
	pk := pieces45(t, dir)
	if !pk.Core.Meta.HandedOver || pk.Core.Limit != 3 || pk.JoinedName != name || len(pk.Core.Pieces) != 6 {
		t.Fatalf("App bypassed pieces bookkeeping: %+v", pk.Core.Meta)
	}
	for i, piece := range pk.Core.Pieces {
		if piece.Omitted || piece.Gap != 0 || piece.Duration != durations[i] {
			t.Fatalf("writer piece %d was omitted or mistimed: %+v", i+1, piece)
		}
	}
	if k := saved45(t, p.root); len(k.Records) != 0 || len(k.Ends) != 0 || k.NextID != 2 {
		t.Fatal("displayed session end was not durably acknowledged")
	}
	if s, c := p.edge.view(); s.Recording || !c.Open || s.Last != filepath.Join(p.out, name) || s.Note != "Handed “"+name+"” to “recordings”." {
		t.Fatalf("normal completed recording changed menu wording: %+v %+v", s, c)
	}
	p.app.Menu(Quit)
	must45(t, wait49(d))
	if _, _, _, quits := p.edge.counts(); quits != 1 {
		t.Fatal("drained App did not quit")
	}
}

func TestApp49StartupCancellation(t *testing.T) {
	p := new49(t)
	must45(t, p.open(SessionOptions{}))
	p.wait()
	p.app.Menu(Start)
	p.app.Menu(Stop)
	if _, stops, _, _ := p.edge.counts(); stops != 0 {
		t.Fatal("Stop reached capture before Started")
	}
	p.app.Event(Started, "")
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatal("Stop during startup was not latched")
	}
	p.app.Event(Finished, "")
	p.wait()
	n := p.endNotice(1)
	if !n.Result.Empty || n.Result.Why != session.StopCause || !strings.Contains(strings.ToLower(n.Text), "nothing was recorded") {
		t.Fatalf("empty Stop lost its cause: %+v", n)
	}
	for _, action := range []Action{Stop, Quit} {
		q := new49(t)
		q.config.Microphone = true
		must45(t, q.open(SessionOptions{}))
		q.wait()
		q.app.Menu(Start)
		if starts, _, asks, _ := q.edge.counts(); starts != 0 || asks != 1 {
			t.Fatal("microphone preflight bypassed")
		}
		q.app.Menu(action)
		q.wait()
		q.app.Event(MicrophoneAllowed, "")
		q.app.Event(MicrophoneRefused, "")
		if starts, stops, _, quits := q.edge.counts(); starts != 0 || stops != 0 || (action == Quit && quits != 1) {
			t.Fatal("cancelled microphone answer invoked capture or lost Quit")
		}
		n := q.endNotice(1)
		if !n.Result.Empty || !strings.Contains(strings.ToLower(n.Text), "nothing was recorded") || strings.TrimSpace(n.Text) == "Nothing was recorded." {
			t.Fatalf("cancelled acceptance did not end with its cause: %+v", n)
		}
		if len(movieNames49(t, q.out)) != 0 || saved45(t, q.root).NextID != 2 {
			t.Fatal("cancellation lost durable identity or published an empty recording")
		}
		if action == Stop {
			q.time(epoch49.Add(time.Second))
			q.app.Menu(Start)
			q.app.Event(MicrophoneRefused, "")
			q.app.Event(Started, "")
			if starts, _, asks, _ := q.edge.counts(); starts != 1 || asks != 2 || q.edge.configs()[0].Microphone {
				t.Fatal("refusal did not start the next recording without microphone")
			}
			q.end()
		}
	}
	// Startup fallback remains the same core capture request; Stop prevents it.
	for _, event := range []Event{MicrophoneFailed, TargetGone} {
		q := new49(t)
		q.config.Microphone = true
		must45(t, q.open(SessionOptions{}))
		q.wait()
		q.app.Displays([]Display{{ID: "B", Width: 1920, Height: 1080, Main: true}})
		q.app.PickDisplay("B")
		q.app.WindowPicked("Call")
		q.app.Menu(Start)
		q.app.Event(MicrophoneAllowed, "")
		q.app.Menu(Stop)
		q.app.Event(event, "startup unavailable")
		q.wait()
		if starts, _, _, _ := q.edge.counts(); starts != 1 {
			t.Fatal("latched Stop allowed startup fallback to start again")
		}
		if n := q.endNotice(1); !n.Result.Empty || !strings.Contains(n.Text, "startup unavailable") {
			t.Fatalf("startup failure reason lost: %+v", n)
		}
	}
}

func TestApp49FinishingDoesNotOwnCapture(t *testing.T) {
	p := new49(t)
	entered := make(chan int, 4)
	release1 := make(chan struct{})
	release2 := make(chan struct{})
	var once1, once2 sync.Once
	defer once1.Do(func() { close(release1) })
	defer once2.Do(func() { close(release2) })
	opts := SessionOptions{Finish: func(id int, run func() error) error {
		entered <- id
		if id == 1 {
			<-release1
		}
		if id == 2 {
			<-release2
		}
		return run()
	}}
	must45(t, p.open(opts))
	p.wait()
	id1, _ := p.start()
	p.feed(1)
	prompt49(t, "Stop", func() { p.app.Menu(Stop) })
	prompt49(t, "Finished", func() { p.app.Event(Finished, "") })
	if id := receive45(t, entered); id != id1 {
		t.Fatal("wrong FIFO head")
	}
	if s, c := p.edge.view(); s.Recording || !c.Open {
		t.Fatal("finishing kept capture or choices occupied")
	}
	p.time(epoch49.Add(time.Second))
	p.app.WindowPicked("Second call")
	prompt49(t, "new Start", func() { p.app.Menu(Start) })
	p.app.Event(Started, "")
	p.feed(1)
	s := p.d.Snapshot()
	id2 := s.Core.Control.Capture.ID
	if id2 != 2 || !p.edge.configs()[1].Target.Window {
		t.Fatal("second capture was not independently selected")
	}
	mark := len(p.edge.history())
	once1.Do(func() { close(release1) })
	// Wait drains the first finish while the second capture remains live.
	p.wait()
	p.endNotice(id1)
	for _, shown := range p.edge.history()[mark:] {
		if !shown.Recording {
			t.Fatal("earlier finish turned the active recording's dot grey")
		}
	}
	if shown, c := p.edge.view(); !shown.Recording || c.Open || c.Window != "Window: Second call" {
		t.Fatal("earlier finish overwrote active capture context")
	}
	p.app.Event(WindowClosed, "")
	if _, stops, _, _ := p.edge.counts(); stops != 2 {
		t.Fatal("newer window context was lost")
	}
	p.app.Event(Finished, "2 sound buffers were dropped")
	if id := receive45(t, entered); id != id2 {
		t.Fatal("second finish skipped FIFO")
	}
	p.time(epoch49.Add(2 * time.Second))
	p.start()
	p.feed(1)
	prompt49(t, "third Stop", func() { p.app.Menu(Stop) })
	prompt49(t, "third Finished", func() { p.app.Event(Finished, "") })
	select {
	case id := <-entered:
		t.Fatalf("finish %d passed blocked FIFO head", id)
	default:
	}
	prompt49(t, "idle-capture Quit", func() { p.app.Menu(Quit) })
	if _, _, _, quits := p.edge.counts(); quits != 0 {
		t.Fatal("Quit did not drain finishing with idle capture")
	}
	once2.Do(func() { close(release2) })
	p.wait()
	if id := receive45(t, entered); id != 3 {
		t.Fatal("third finish lost FIFO order")
	}
	if starts, stops, _, quits := p.edge.counts(); starts != 3 || stops != 3 || quits != 1 {
		t.Fatalf("wrong capture/quit calls: %d %d %d", starts, stops, quits)
	}
	if len(movieNames49(t, p.out)) != 3 || len(p.notes("end")) != 3 {
		t.Fatal("Quit lost a recording or end notice")
	}
	n := p.endNotice(2)
	if !strings.Contains(n.Text, "window being recorded closed") || !strings.Contains(n.Text, "2 sound buffers were dropped") {
		t.Fatalf("finishing lost capture-specific reasons: %+v", n)
	}
}

func TestApp49AutomaticStopsAndEmptyFailure(t *testing.T) {
	p := new49(t)
	var writes int
	must45(t, p.open(SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			if strings.Contains(filepath.Base(path), "piece-") {
				writes++
				if writes == 2 {
					return nil, errors.New("device full: injected piece failure")
				}
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}}}
	}}))
	p.wait()
	id, dir := p.start()
	p.feed(2)
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatal("piece failure did not stop App capture through session")
	}
	if k := saved45(t, p.root); !k.Records[id].Stopped || !strings.Contains(k.Reasons[id], "device full") {
		t.Fatal("automatic stop reason was not saved")
	}
	p.app.Event(Finished, "")
	p.wait()
	if n := p.endNotice(id); n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "device full") {
		t.Fatalf("piece failure did not keep the readable piece and cause: %+v", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "piece-000002.mp4")); !os.IsNotExist(err) {
		t.Fatal("failed piece became named")
	}
	p.time(epoch49.Add(time.Second))
	p.app.Menu(Start)
	p.app.Event(Failed, "screen access denied")
	p.wait()
	n := p.endNotice(2)
	if !n.Result.Empty || n.Result.Code != session.NothingRecordedCode || !strings.Contains(n.Text, "screen access denied") || !strings.Contains(strings.ToLower(n.Text), "nothing was recorded") {
		t.Fatalf("failed empty start lost its cause: %+v", n)
	}
	p.time(epoch49.Add(2 * time.Second))
	p.start()
	p.feed(1)
	p.app.Event(Failed, "capture disappeared")
	p.wait()
	if starts, _, _, _ := p.edge.counts(); starts != 4 {
		t.Fatal("unexpected capture end did not restart capture")
	}
	p.app.Event(Failed, "replacement startup failed")
	p.wait()
	if n := p.endNotice(3); n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "capture disappeared") {
		t.Fatal("unexpected end lost media or reason")
	}
}

// A JSON round trip is used only to read the existing delivery timestamp.
func handedAt49(t *testing.T, dir string) time.Time {
	t.Helper()
	var record struct {
		HandedOver time.Time `json:"handedOver"`
	}
	must45(t, json.Unmarshal(read45(t, filepath.Join(dir, "handover.json")), &record))
	if record.HandedOver.IsZero() {
		t.Fatal("confirmed delivery has no durable timestamp")
	}
	return record.HandedOver
}

func TestApp49RetentionUsesDeliveryTime(t *testing.T) {
	p := new49(t)
	var failRemove bool
	var removeMu sync.Mutex
	must45(t, p.open(SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{RemovePiece: func(path string) error {
			removeMu.Lock()
			fail := failRemove
			removeMu.Unlock()
			if fail {
				return errors.New("piece removal refused")
			}
			return os.Remove(path)
		}}
	}}))
	p.wait()
	_, dir := p.start()
	want := p.feed(1)
	p.end()
	name := pieces45(t, dir).JoinedName
	joined, piece, archive := filepath.Join(dir, name), filepath.Join(dir, "piece-000001.mp4"), filepath.Join(p.out, name)
	write45(t, filepath.Join(dir, "notes.txt"), []byte("keep spool notes"))
	write45(t, filepath.Join(p.out, "other.txt"), []byte("keep destination notes"))
	at := handedAt49(t, dir)
	p.time(at.Add(delivery.Keep - time.Nanosecond))
	p.app.Tidy()
	p.wait()
	_ = read45(t, piece)
	_ = read45(t, joined)
	removeMu.Lock()
	failRemove = true
	removeMu.Unlock()
	p.time(at.Add(delivery.Keep))
	p.app.Tidy()
	p.wait()
	_ = read45(t, piece)
	removeMu.Lock()
	failRemove = false
	removeMu.Unlock()
	p.app.Tidy()
	p.wait()
	for _, path := range []string{piece, joined} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("eligible copy remains: %s %v", path, err)
		}
	}
	if !bytes.Equal(read45(t, archive), want) || string(read45(t, filepath.Join(dir, "notes.txt"))) != "keep spool notes" || string(read45(t, filepath.Join(p.out, "other.txt"))) != "keep destination notes" {
		t.Fatal("retention changed archive or unrelated files")
	}
	// A fresh process must discover retention after the session was acknowledged.
	q := new49(t)
	must45(t, q.open(SessionOptions{}))
	q.wait()
	_, qdir := q.start()
	q.feed(1)
	q.end()
	qname := pieces45(t, qdir).JoinedName
	q.time(handedAt49(t, qdir).Add(delivery.Keep))
	must45(t, q.open(SessionOptions{}))
	q.wait()
	for _, name := range []string{"piece-000001.mp4", qname} {
		if _, err := os.Stat(filepath.Join(qdir, name)); !os.IsNotExist(err) {
			t.Fatalf("launch did not drive retention: %s %v", name, err)
		}
	}
	if len(q.notes("end")) != 0 {
		t.Fatal("retention replayed an acknowledged end")
	}
}
