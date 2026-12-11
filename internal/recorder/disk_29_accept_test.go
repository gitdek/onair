//go:build linux || darwin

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
	"syscall"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

// Issue 29's caller contract:
//
// SessionOptions gains FreeSpace func(spoolDir string) (int64, error). Nil uses
// statfs Bavail * Bsize, with checked conversion, on the spool's filesystem,
// including when the spool path is a symlink. Errors and invalid byte counts
// become the pinned guard's FailedReading, never cached or invented space.
// Linux and darwin use plain Go; other platforms may return an unsupported
// reading error. No shell command, cgo, new dependency or Finder estimate.
// UseSessions and OpenSessions both use the reader. App.New keeps its signature
// and lazy initialization. App.SetFreeSpaceReader(func(string) (int64, error))
// error installs a default before initialization, without opening the driver;
// an explicit SessionOptions.FreeSpace overrides it, and nil uses statfs when
// neither supplies a reader. Changing the reader after UseSessions binds the
// driver returns an error and changes nothing. Named existing tests inject ample space in their
// shared fixtures (including options45's reflective shape) but keep assertions.
//
// The pinned disk core decides from 20_000_000_000, 10_000_000_000 and 64_000_000
// byte parameters. An eligible fresh Start is checked before ANY session-core
// Start/RefuseStart acceptance transition, identity increment, recording record,
// preflight or capture. Busy Start keeps its existing already-recording words.
// Every closed media piece gets a fresh read after its write attempt, including
// during Stop; an opening segment is not a closed piece. Check the complete
// piece (saved opening plus incoming fragment) against 64 MB before writing;
// oversized input gets the ordinary piece-error Stop and preserves prior media.
// The opening itself must also be bounded before its write.
//
// Feed lifecycle notifications to the guard and use its decision's EmitsStop,
// not repeated polling of its latch, to call the ordinary SessionDriver.Stop.
// Keep the nearly-full reason durable before Stop is dispatched and in the end
// notice even if a later read succeeds or the process dies. Permanent closure
// permits a new guard lifecycle while older media is finishing; a late reading
// cannot affect another recording. Reads must not hold control or App locks
// across callbacks and must not block Stop/terminal reports/new capture behind
// older media. Guard state is volatile; saved session reasons already survive.
//
// Recheck subsequent capture attempts through the same guard's continuation
// path, including today's microphone/target preparation fallback, at the
// stopping line rather than the new-Start line. When such a retry is refused,
// capture is already dead: ordinary Stop plus permanent closure must finish the
// accepted recording without another edge Start or waiting for another event.
// The helper in disk_guard.go also supplies fresh resumption/recovery checks
// using ResumeCapture/RecoverRecording for #28; do not enable automatic restart
// or change the saved retryLimit:0 policy in this issue. Add regular regression
// tests for those helper entry points, failed reads and the retained stop latch.
//
// These tests observe production App/driver effects, records and real media.
// Reflection only installs the new reader option so absence on the base is a
// completed test assertion, rather than preventing the captured suite building.
// edge49 and media45 are the existing fake edge and valid synthetic MP4 fixture.

const start29 int64 = 20_000_000_000
const line29 int64 = 10_000_000_000 + 2*64_000_000
const piece29 = 64_000_000

var interrupted29 = errors.New("issue 29 simulated process interruption")

type space29 struct {
	mu    sync.Mutex
	free  int64
	err   error
	paths []string
}

func (s *space29) set(free int64, err error) {
	s.mu.Lock()
	s.free, s.err = free, err
	s.mu.Unlock()
}

func (s *space29) read(path string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, path)
	return s.free, s.err
}

func (s *space29) count(t *testing.T, root string, want int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.paths) != want {
		t.Fatalf("space reads = %d, want %d: %v", len(s.paths), want, s.paths)
	}
	for _, path := range s.paths {
		if filepath.Clean(path) != filepath.Clean(root) {
			t.Fatalf("read %q instead of the spool filesystem %q", path, root)
		}
	}
}

func reader29(t *testing.T, opts SessionOptions, read func(string) (int64, error)) SessionOptions {
	t.Helper()
	f := reflect.ValueOf(&opts).Elem().FieldByName("FreeSpace")
	want := reflect.TypeOf((func(string) (int64, error))(nil))
	if !f.IsValid() || !f.CanSet() || f.Type() != want {
		t.Fatal("SessionOptions.FreeSpace must supply fresh byte readings for the spool filesystem")
	}
	f.Set(reflect.ValueOf(read))
	return opts
}

type rig29 struct {
	t         *testing.T
	root, out string
	app       *App
	d         *SessionDriver
	edge      *edge49
	mu        sync.Mutex
	at        time.Time
	notices   []SessionNotice
}

func new29(t *testing.T, microphone bool, read func(string) (int64, error), opts SessionOptions) *rig29 {
	t.Helper()
	dir := t.TempDir()
	p := &rig29{t: t, root: filepath.Join(dir, "spool"), out: filepath.Join(dir, "out"), at: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	p.open(microphone, read, opts)
	return p
}

func (p *rig29) open(microphone bool, read func(string) (int64, error), opts SessionOptions) {
	p.t.Helper()
	opts = reader29(p.t, opts, read)
	p.edge = &edge49{}
	p.app = New(p.edge, Config{PieceSeconds: 4, Microphone: microphone}, p.root, p.out, "", func() time.Time {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.at = p.at.Add(time.Second)
		return p.at
	})
	p.mu.Lock()
	p.notices = nil
	p.mu.Unlock()
	p.app.Displays([]Display{builtIn, wide})
	observe := opts.Display
	opts.Display = func(n SessionNotice) error {
		p.mu.Lock()
		p.notices = append(p.notices, n)
		p.mu.Unlock()
		if observe != nil {
			return observe(n)
		}
		return nil
	}
	var err error
	p.d, err = p.app.UseSessions(opts)
	if err != nil {
		p.t.Fatal(err)
	}
	d := p.d
	p.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := d.Wait(ctx); err != nil && !errors.Is(err, interrupted29) {
			p.t.Error(err)
		}
	})
	p.wait()
}

func (p *rig29) wait() {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.d.Wait(ctx); err != nil {
		p.t.Fatal(err)
	}
}

func (p *rig29) start() (int, string) {
	p.t.Helper()
	before, _, _, _ := p.edge.counts()
	p.app.Menu(Start)
	if p.app.config.Microphone {
		p.app.Event(MicrophoneAllowed, "")
	}
	if after, _, _, _ := p.edge.counts(); after != before+1 {
		p.t.Fatalf("capture starts = %d, want %d", after, before+1)
	}
	p.app.Event(Started, "")
	s := p.d.Snapshot()
	id := s.Core.Control.Capture.ID
	if id == 0 {
		p.t.Fatal("no accepted capture owner")
	}
	return id, s.Directories[id]
}

func (p *rig29) end(id int) SessionNotice {
	p.t.Helper()
	p.wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	var ns []SessionNotice
	for _, n := range p.notices {
		if n.Kind == "end" && n.ID == id {
			ns = append(ns, n)
		}
	}
	if len(ns) != 1 {
		p.t.Fatalf("want one durable end for %d, got %+v", id, ns)
	}
	return ns[0]
}

func diskWords29(t *testing.T, words string) {
	t.Helper()
	w := strings.ToLower(words)
	if !strings.Contains(w, "disk") || !strings.Contains(w, "nearly full") {
		t.Fatalf("disk stop reason missing from %q", words)
	}
}

func delivered29(t *testing.T, p *rig29, id int, want []byte) {
	t.Helper()
	n := p.end(id)
	if n.Result.Outcome != session.Handed || n.Result.Empty || filepath.Dir(n.Path) != p.out {
		t.Fatalf("recording not handed over through the normal path: %+v", n)
	}
	got, err := os.ReadFile(n.Path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("delivered bytes differ: got %d bytes, want %d: %v", len(got), len(want), err)
	}
	diskWords29(t, n.Text)
	v, _ := p.edge.view()
	if v.Recording || v.Last != n.Path {
		t.Fatalf("finished menu: %+v", v)
	}
	diskWords29(t, v.Note)
	es, err := os.ReadDir(p.out)
	if err != nil || len(es) != 1 || es[0].Name() != filepath.Base(n.Path) {
		t.Fatalf("hand-over left unexpected files: %v, %v", es, err)
	}
}

func TestDisk29StartReadsBeforeAcceptance(t *testing.T) {
	s := &space29{}
	p := new29(t, true, s.read, SessionOptions{})
	s.count(t, p.root, 0)
	before := p.d.Snapshot()
	ledger, err := os.ReadFile(filepath.Join(p.root, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		free int64
		err  error
	}{
		{15_000_000_000, nil},
		{start29, errors.New("statfs unavailable")},
		{start29 - 1, nil},
		{-9, nil},
	} {
		s.set(tc.free, tc.err)
		p.app.Menu(Start)
		s.count(t, p.root, i+1)
		if got := p.d.Snapshot(); !reflect.DeepEqual(got, before) {
			t.Fatal("a refused disk reading reached session acceptance or changed its identity/records")
		}
		after, err := os.ReadFile(filepath.Join(p.root, "session.json"))
		if err != nil || !bytes.Equal(after, ledger) {
			t.Fatalf("refusal changed the session ledger: %v", err)
		}
		es, err := os.ReadDir(p.root)
		if err != nil || len(es) != 1 || es[0].Name() != "session.json" {
			t.Fatalf("refusal created recording work: %v, %v", es, err)
		}
		if starts, stops, asks, _ := p.edge.counts(); starts != 0 || stops != 0 || asks != 0 {
			t.Fatalf("refused Start asked the edge: starts=%d stops=%d asks=%d", starts, stops, asks)
		}
		view, _ := p.edge.view()
		if view.Recording || !strings.Contains(view.Note, "20") || !strings.Contains(view.Note, "GB") {
			t.Fatalf("refusal does not explain the needed 20 GB: %+v", view)
		}
		if i == 0 && !strings.Contains(view.Note, "15") {
			t.Fatalf("refusal does not say this Start's 15 GB reading: %q", view.Note)
		}
		if tc.err != nil && !strings.Contains(strings.ToLower(view.Note), "couldn't") && !strings.Contains(strings.ToLower(view.Note), "unavailable") && !strings.Contains(strings.ToLower(view.Note), "failed") {
			t.Fatalf("failed read was presented as a successful measurement: %q", view.Note)
		}
	}
	s.set(start29, nil)
	p.app.Menu(Start)
	s.count(t, p.root, 5)
	if starts, _, asks, _ := p.edge.counts(); starts != 0 || asks != 1 {
		t.Fatal("exactly 20 GB must admit the session and ask for its microphone")
	}
	if got := p.d.Snapshot(); got.NextID != before.NextID+1 || got.Core.Control.Capture.ID != before.NextID {
		t.Fatal("refused attempts consumed identities before the allowed Start")
	}
	p.app.Event(MicrophoneAllowed, "")
	p.app.Event(Started, "")
	s.count(t, p.root, 5) // answering preflight is still the first attempt
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	p.wait()
}

func TestDisk29LazyReaderAndCancelledPreflight(t *testing.T) {
	s := &space29{free: start29}
	e := &edge49{}
	root := filepath.Join(t.TempDir(), "spool")
	at := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	a := New(e, Config{Microphone: true, PieceSeconds: 4}, root, t.TempDir(), "", func() time.Time {
		at = at.Add(time.Second)
		return at
	})
	a.Displays([]Display{builtIn, wide})
	set, ok := any(a).(interface {
		SetFreeSpaceReader(func(string) (int64, error)) error
	})
	if !ok {
		t.Fatal("App needs a lazy SetFreeSpaceReader seam for its ordinary entry points")
	}
	if err := set.SetFreeSpaceReader(s.read); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("installing the reader eagerly opened the spool: %v", err)
	}
	s.count(t, root, 0)
	a.Menu(Start)
	d, err := a.UseSessions(SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wait := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := d.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(wait)
	if err := set.SetFreeSpaceReader(func(string) (int64, error) { return 0, nil }); err == nil {
		t.Fatal("an active App allowed its disk reader to be replaced")
	}
	if starts, _, asks, _ := e.counts(); starts != 0 || asks != 1 {
		t.Fatal("the allowed Start did not wait for microphone permission")
	}
	a.Menu(Stop)
	wait()
	s.set(start29-1, nil)
	a.Menu(Start)
	s.count(t, root, 2)
	if starts, _, asks, _ := e.counts(); starts != 0 || asks != 1 {
		t.Fatal("a refused Start after cancellation reached preflight or capture")
	}
	// Drain the cancelled request's permission answer before a fresh Start.
	a.Event(MicrophoneAllowed, "")
	s.set(start29, nil)
	a.Menu(Start)
	a.Event(MicrophoneAllowed, "")
	a.Event(Started, "")
	s.count(t, root, 3)
	if starts, _, asks, _ := e.counts(); starts != 1 || asks != 2 {
		t.Fatal("cancelled preflight left the guard stuck or reassigned a late reply")
	}
	a.Menu(Stop)
	a.Event(Finished, "")
	wait()
}

func TestDisk29PiecesStopOnceAndDeliver(t *testing.T) {
	for _, finalError := range []bool{false, true} {
		s := &space29{free: start29}
		var p *rig29
		stopSaved := false
		opts := SessionOptions{Boundary: func(point string) error {
			if point != "before-capture-stop" || stopSaved {
				return nil
			}
			b, err := os.ReadFile(filepath.Join(p.root, "session.json"))
			if err != nil {
				return err
			}
			var k struct {
				Records map[int]session.Record `json:"records"`
				Reasons map[int]string         `json:"reasons"`
			}
			if err := json.Unmarshal(b, &k); err != nil {
				return err
			}
			for id, r := range k.Records {
				if r.Stopped && strings.Contains(strings.ToLower(k.Reasons[id]), "nearly full") {
					stopSaved = true
					return nil
				}
			}
			return errors.New("disk stop was dispatched before its ordinary Stop and reason were durable")
		}}
		p = new29(t, false, s.read, opts)
		id, dir := p.start()
		o, m1 := media45(0, 1000, "at the continuation boundary")
		p.app.Segment(true, o)
		s.count(t, p.root, 1)
		s.set(line29, nil)
		p.app.Segment(false, m1)
		s.count(t, p.root, 2)
		if _, stops, _, _ := p.edge.counts(); stops != 0 {
			t.Fatal("exactly reserve plus two pieces must continue, even below 20 GB")
		}
		s.set(line29-1, nil)
		_, m2 := media45(1000, 1000, "first unsafe reading")
		p.app.Segment(false, m2)
		s.count(t, p.root, 3)
		if _, stops, _, _ := p.edge.counts(); stops != 1 || !stopSaved {
			t.Fatal("first unsafe reading did not dispatch exactly one saved ordinary Stop")
		}
		if snap := p.d.Snapshot(); !snap.Core.Records[id-1].Stopped {
			t.Fatal("disk stop bypassed the session core")
		}
		v, _ := p.edge.view()
		diskWords29(t, v.Note)
		if !v.Recording {
			t.Fatal("the dot went idle before capture closed its final piece")
		}
		s.set(start29*2, nil)
		if finalError {
			s.set(start29*2, errors.New("last piece's statfs failed"))
		}
		_, m3 := media45(2000, 1000, "the open piece at Stop")
		p.app.Segment(false, m3)
		s.count(t, p.root, 4)
		if _, stops, _, _ := p.edge.counts(); stops != 1 {
			t.Fatal("a final reading re-emitted the latched disk Stop")
		}
		p.app.Event(Finished, "")
		want := bytes.Join([][]byte{o, m1, m2, m3}, nil)
		delivered29(t, p, id, want)
		for i, m := range [][]byte{m1, m2, m3} {
			got, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", i+1)))
			if err != nil || !bytes.Equal(got, bytes.Join([][]byte{o, m}, nil)) {
				t.Fatalf("closed piece %d changed: %v", i+1, err)
			}
		}
		s.set(start29, nil)
		id2, _ := p.start()
		if id2 != id+1 {
			t.Fatal("permanent capture closure did not leave the guard reusable")
		}
		s.count(t, p.root, 5)
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		p.wait()
	}
}

func TestDisk29FailedRunningReadStops(t *testing.T) {
	s := &space29{free: start29}
	p := new29(t, false, s.read, SessionOptions{})
	id, _ := p.start()
	o, m := media45(0, 1000, "kept after a failed measurement")
	p.app.Segment(true, o)
	s.set(100_000_000_000, errors.New("statfs: input/output error"))
	p.app.Segment(false, m)
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatal("a failed running read must stop even when it also returns a large byte count")
	}
	s.set(line29, nil)
	_, last := media45(1000, 1000, "final fragment")
	p.app.Segment(false, last)
	p.app.Event(Finished, "")
	delivered29(t, p, id, bytes.Join([][]byte{o, m, last}, nil))
	s.count(t, p.root, 3)
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatal("later sufficient space withdrew or repeated the disk stop")
	}
}

func TestDisk29SubsequentCaptureUsesContinuation(t *testing.T) {
	for _, tc := range []struct {
		free int64
		err  error
		want bool
	}{
		{15_000_000_000, nil, true},
		{line29, nil, true},
		{line29 - 1, nil, false},
		{start29, errors.New("retry read failed"), false},
	} {
		s := &space29{free: start29}
		p := new29(t, true, s.read, SessionOptions{})
		p.app.Menu(Start)
		p.app.Event(MicrophoneAllowed, "")
		before := p.d.Snapshot()
		id := before.Core.Control.Capture.ID
		s.set(tc.free, tc.err)
		p.app.Event(MicrophoneFailed, "microphone disappeared during startup")
		s.count(t, p.root, 2)
		starts, _, _, _ := p.edge.counts()
		if tc.want {
			if starts != 2 {
				t.Fatalf("safe continuation below the new-Start line was refused: %d starts", starts)
			}
			cs := p.edge.configs()
			if !cs[0].Microphone || cs[1].Microphone || p.d.Snapshot().NextID != before.NextID {
				t.Fatal("retry changed the recording identity or lost the existing microphone fallback")
			}
			p.app.Event(Started, "")
			p.app.Menu(Stop)
			p.app.Event(Finished, "")
			p.wait()
		} else {
			if starts != 1 {
				t.Fatal("unsafe continuation started capture again")
			}
			// No Finished or Started reply follows a capture that never restarted.
			n := p.end(id)
			if !n.Result.Empty || n.Result.Outcome != session.Kept || p.d.Snapshot().Core.Control.Capture.ID != 0 {
				t.Fatalf("refused retry did not finish its accepted session: %+v", n)
			}
			diskWords29(t, n.Text)
			v, _ := p.edge.view()
			if v.Recording {
				t.Fatal("refused retry left capture shown as running")
			}
		}
		s.set(start29, nil)
		p.start()
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		p.wait()
	}
}

func TestDisk29ReasonSurvivesRecovery(t *testing.T) {
	s := &space29{free: start29}
	p := new29(t, false, s.read, SessionOptions{Boundary: func(point string) error {
		if point == "before-capture-stop" {
			return interrupted29
		}
		return nil
	}})
	id, _ := p.start()
	o, m := media45(0, 1000, "durable before the interrupted disk Stop")
	p.app.Segment(true, o)
	s.set(line29-1, nil)
	p.app.Segment(false, m)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.d.Wait(ctx); !errors.Is(err, interrupted29) {
		t.Fatalf("no disk Stop reached the interruption boundary: %v", err)
	}
	s.count(t, p.root, 2)
	// The previous process and capture are dead. Finishing existing media must
	// not be refused merely because the disk reader is now failing.
	s.set(0, errors.New("unavailable after relaunch"))
	p.open(false, s.read, SessionOptions{})
	delivered29(t, p, id, bytes.Join([][]byte{o, m}, nil))
	s.count(t, p.root, 2)
	if starts, stops, _, _ := p.edge.counts(); starts != 0 || stops != 0 {
		t.Fatal("launch restarted capture or repeated an old disk Stop")
	}
	before := p.d.Snapshot()
	p.app.Menu(Start)
	s.count(t, p.root, 3)
	if after := p.d.Snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatal("a failed new reading was bypassed after recovered delivery")
	}
	// Acknowledged end notices remain quiet at the next launch.
	p.open(false, s.read, SessionOptions{})
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.notices {
		if n.Kind == "end" {
			t.Fatal("relaunch repeated an acknowledged disk-stop end")
		}
	}
}

func TestDisk29LateReadCannotStopANewerRecording(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var mu sync.Mutex
	reads := 0
	read := func(string) (int64, error) {
		mu.Lock()
		reads++
		n := reads
		mu.Unlock()
		if n == 2 {
			close(entered)
			<-release
			return line29 - 1, nil
		}
		return start29, nil
	}
	p := new29(t, false, read, SessionOptions{})
	id, _ := p.start()
	o, m := media45(0, 1000, "old capture")
	p.app.Segment(true, o)
	done := make(chan struct{})
	go func() { p.app.Segment(false, m); close(done) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("piece close never read space")
	}
	control := make(chan struct{})
	go func() {
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		p.app.Menu(Start)
		p.app.Event(Started, "")
		close(control)
	}()
	select {
	case <-control:
	case <-time.After(3 * time.Second):
		once.Do(func() { close(release) })
		select {
		case <-control:
		case <-time.After(3 * time.Second):
		}
		t.Fatal("a piece's disk read held up Stop, permanent closure or the next capture")
	}
	id2 := p.d.Snapshot().Core.Control.Capture.ID
	if id2 != id+1 {
		t.Fatal("a new recording could not capture while older media finished")
	}
	once.Do(func() { close(release) })
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("old piece did not return after its read completed")
	}
	snap := p.d.Snapshot()
	if snap.Core.Control.Capture.ID != id2 || snap.Core.Records[id2-1].Stopped {
		t.Fatal("old disk reading stopped the newer recording")
	}
	if starts, stops, _, _ := p.edge.counts(); starts != 2 || stops != 1 {
		t.Fatalf("late reading changed capture calls: starts=%d stops=%d", starts, stops)
	}
	p.app.Segment(true, o)
	p.app.Segment(false, m)
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	p.wait()
	if n := p.end(id2); n.Result.Outcome != session.Handed || strings.Contains(strings.ToLower(n.Text), "nearly full") {
		t.Fatalf("new recording inherited the old reading: %+v", n)
	}
}

func TestDisk29CompletePieceBound(t *testing.T) {
	s := &space29{free: start29}
	p := new29(t, false, s.read, SessionOptions{})
	id, dir := p.start()
	o, m := media45(0, 1000, "kept before oversized input")
	p.app.Segment(true, o)
	p.app.Segment(false, m)
	// The fragment alone fits 64 MB; including its saved opening it does not.
	_, empty := media45(1000, 1000, "")
	_, huge := media45(1000, 1000, strings.Repeat("x", piece29-len(empty)))
	if len(huge) != piece29 || len(o)+len(huge) <= piece29 {
		t.Fatal("bad complete-piece bound fixture")
	}
	p.app.Segment(false, huge)
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatal("oversized complete piece did not request the ordinary error Stop")
	}
	if _, err := os.Stat(filepath.Join(dir, "piece-000002.mp4")); !os.IsNotExist(err) {
		t.Fatalf("oversized piece was published: %v", err)
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".piece-000002") {
			t.Fatal("oversized input left staged media on disk")
		}
	}
	p.app.Event(Finished, "")
	n := p.end(id)
	if n.Result.Outcome != session.Handed {
		t.Fatalf("oversized later input cost an earlier closed piece: %+v", n)
	}
	got, err := os.ReadFile(n.Path)
	if err != nil || !bytes.Equal(got, bytes.Join([][]byte{o, m}, nil)) {
		t.Fatalf("earlier media changed: %v", err)
	}
	if !strings.Contains(n.Text, "64") || !strings.Contains(n.Text, "MB") {
		t.Fatalf("piece size failure not explained in the saved end: %q", n.Text)
	}
	// Oversized openings must be rejected before their bytes reach the spool.
	q := new29(t, false, s.read, SessionOptions{})
	id2, dir2 := q.start()
	q.app.Segment(true, make([]byte, piece29+1))
	if _, err := os.Stat(filepath.Join(dir2, "init.mp4")); !os.IsNotExist(err) {
		t.Fatalf("oversized opening was written: %v", err)
	}
	if _, stops, _, _ := q.edge.counts(); stops != 1 {
		t.Fatal("oversized opening did not stop capture")
	}
	q.app.Event(Finished, "")
	if n := q.end(id2); !n.Result.Empty || n.Result.Outcome != session.Kept {
		t.Fatalf("oversized opening invented a recording: %+v", n)
	}
}

func TestDisk29DefaultReaderUsesSpoolStatfs(t *testing.T) {
	// Nil is production wiring, not an injected byte count. A nested spool is
	// created on first launch; a symlink to that directory keeps its filesystem.
	p := new29(t, false, nil, SessionOptions{})
	old := p.root + "-saved"
	if err := os.Rename(p.root, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old, p.root); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Remove(p.root)
		_ = os.Rename(old, p.root)
	}()
	var stat syscall.Statfs_t
	if err := syscall.Statfs(p.root, &stat); err != nil {
		t.Fatal(err)
	}
	free := uint64(stat.Bavail) * uint64(stat.Bsize)
	before := p.d.Snapshot()
	p.app.Menu(Start)
	starts, _, _, _ := p.edge.counts()
	// Leave a generous band for other processes' unrelated writes; the missing
	// spool check below is deterministic on every supported filesystem.
	if free > uint64(start29)+1_000_000_000 && starts != 1 {
		t.Fatal("nil reader did not use available space on a real, roomy spool")
	}
	if free+1_000_000_000 < uint64(start29) && starts != 0 {
		t.Fatal("nil reader ignored a real spool with less than 20 GB available")
	}
	if starts != 0 {
		p.app.Event(Started, "")
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		p.wait()
	} else if got := p.d.Snapshot(); !reflect.DeepEqual(before, got) {
		t.Fatal("default reader refused only after accepting the session")
	}
	// Replacing this App-owned spool by a dangling symlink forces statfs to
	// fail even if the cwd and the delivery folder have ample space.
	if err := os.Remove(p.root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.root+"-absent", p.root); err != nil {
		t.Fatal(err)
	}
	before = p.d.Snapshot()
	p.app.Menu(Start)
	if got := p.d.Snapshot(); !reflect.DeepEqual(before, got) {
		t.Fatal("failed statfs reached the session core; the reader used another directory or skipped its error")
	}
	view, _ := p.edge.view()
	if !strings.Contains(view.Note, "20") || !strings.Contains(view.Note, "GB") {
		t.Fatalf("default statfs failure did not explain the space requirement: %q", view.Note)
	}
}

func TestDisk29IndependentDriverUsesTheGuard(t *testing.T) {
	s := &space29{free: start29 - 1}
	root, out := filepath.Join(t.TempDir(), "spool"), t.TempDir()
	var mu sync.Mutex
	var token SessionToken
	var modes []int
	var notes []SessionNotice
	opts := reader29(t, SessionOptions{
		Capture: func(t SessionToken, mode int, _ Config) {
			mu.Lock()
			defer mu.Unlock()
			token, modes = t, append(modes, mode)
		},
		Display: func(n SessionNotice) error {
			mu.Lock()
			notes = append(notes, n)
			mu.Unlock()
			return nil
		},
	}, s.read)
	a := New(nil, Config{}, root, out, "", time.Now)
	d, err := a.OpenSessions(opts)
	if err != nil {
		t.Fatal(err)
	}
	wait := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := d.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(wait)
	wait()
	before := d.Snapshot()
	if id, err := d.Start(Config{PieceSeconds: 4}); id != 0 || err == nil {
		t.Fatal("independent driver accepted a low-space Start")
	}
	if got := d.Snapshot(); !reflect.DeepEqual(before, got) {
		t.Fatal("independent refusal changed session state")
	}
	s.set(start29, nil)
	id, err := d.Start(Config{PieceSeconds: 4})
	if err != nil || id != before.NextID {
		t.Fatalf("exact start line refused: id=%d, %v", id, err)
	}
	mu.Lock()
	owner := token
	mu.Unlock()
	if err := d.Report(owner, Started, ""); err != nil {
		t.Fatal(err)
	}
	o, m := media45(0, 1000, "independent caller")
	if err := d.Segment(owner, true, o); err != nil {
		t.Fatal(err)
	}
	s.set(line29-1, nil)
	if err := d.Segment(owner, false, m); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotModes := append([]int(nil), modes...)
	mu.Unlock()
	if !reflect.DeepEqual(gotModes, []int{session.StartMode, session.StopMode}) {
		t.Fatalf("disk stop bypassed ordinary capture dispatch: %v", gotModes)
	}
	s.set(start29, nil)
	_, last := media45(1000, 1000, "closed at stop")
	if err := d.Segment(owner, false, last); err != nil {
		t.Fatal(err)
	}
	if err := d.Report(owner, Finished, ""); err != nil {
		t.Fatal(err)
	}
	wait()
	s.count(t, root, 4)
	// Terminal/stale media must not consume readings or disturb a fresh guard.
	if err := d.Segment(owner, false, last); err != nil {
		t.Fatal(err)
	}
	s.count(t, root, 4)
	mu.Lock()
	defer mu.Unlock()
	ends := 0
	for _, n := range notes {
		if n.Kind == "end" && n.ID == id {
			ends++
			if n.Result.Outcome != session.Handed {
				t.Fatalf("independent guard did not finish and hand over: %+v", n)
			}
			diskWords29(t, n.Text)
			got, err := os.ReadFile(n.Path)
			if err != nil || !bytes.Equal(got, bytes.Join([][]byte{o, m, last}, nil)) {
				t.Fatalf("independent caller lost the final piece: %v", err)
			}
		}
	}
	if ends != 1 || len(modes) != 2 {
		t.Fatalf("duplicate finish or Stop: ends=%d modes=%v", ends, modes)
	}
}
