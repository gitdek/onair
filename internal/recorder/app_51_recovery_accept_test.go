package recorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

// These tests use the existing App fake and media fixtures unchanged. The
// recovery and delivery save-point suites in app_49_recovery_accept_test.go,
// sessions_accept_test.go and sessions_delivery_accept_test.go, and the retry
// tests in app_49_retry_migration_accept_test.go, remain preservation checks.
// No production queue, session record or pieces record is fabricated here.
type pendingEnd51 struct {
	p      *rig49
	id     int
	dir    string
	name   string
	want   []byte
	end    SessionNotice
	pieces map[string][]byte
	joined os.FileInfo
}

func readSession51(root string) (disk45, error) {
	var k disk45
	b, err := os.ReadFile(filepath.Join(root, "session.json"))
	if err == nil {
		err = json.Unmarshal(b, &k)
	}
	return k, err
}

func brokenJoin51() spool.PiecesOptions {
	return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
		if !strings.HasPrefix(filepath.Base(path), ".piece-") {
			return nil, errors.New("join output temporarily unavailable for issue 51")
		}
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}}}
}

// Make an actual failed end through App's ordinary recording callbacks, then
// interrupt the process before its display acknowledgement is durable.
func makePendingEnd51(t *testing.T, failure, cutPoint string) *pendingEnd51 {
	t.Helper()
	p := new49(t)
	opts := SessionOptions{}
	if failure == "join" {
		opts.Pieces = func(int, string) spool.PiecesOptions { return brokenJoin51() }
	}
	if cutPoint == "display-error" {
		opts.Display = func(n SessionNotice) error {
			if n.Kind == "end" {
				return cut49
			}
			return nil
		}
	} else {
		opts.Boundary = func(point string) error {
			if point != cutPoint {
				return nil
			}
			k, err := readSession51(p.root)
			if err != nil {
				return err
			}
			if len(k.Ends) != 0 {
				return cut49
			}
			return nil
		}
	}
	must45(t, p.open(opts))
	p.wait()
	id, dir := p.start()
	f := &pendingEnd51{p: p, id: id, dir: dir, pieces: make(map[string][]byte)}
	n := 1
	if failure != "join" {
		n = 3
	}
	f.want = p.feed(n)
	f.name = pieces45(t, dir).JoinedName
	var blocker string
	if failure != "join" {
		// Keep a nonempty omission manifest in the saved failed end. Later
		// recovery must replay it verbatim and reuse the already joined file.
		write45(t, filepath.Join(dir, "piece-000002.mp4"), []byte("damaged second piece"))
		opening := read45(t, filepath.Join(dir, "init.mp4"))
		f.want = append([]byte(nil), read45(t, filepath.Join(dir, "piece-000001.mp4"))...)
		third := read45(t, filepath.Join(dir, "piece-000003.mp4"))
		f.want = append(f.want, third[len(opening):]...)
		if failure == "handover-failed" {
			blocker = filepath.Join(p.out, f.name)
			write45(t, blocker, []byte("somebody else's recording"))
		} else {
			blocker = filepath.Join(p.out, "."+f.name)
			must45(t, os.MkdirAll(filepath.Join(blocker, "foreign"), 0o700))
		}
	}
	for i := 1; i <= n; i++ {
		path := filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", i))
		f.pieces[path] = read45(t, path)
	}
	p.app.Menu(Stop)
	p.app.Event(Finished, "7 sound buffers were dropped")
	if err := wait49(p.d); !errors.Is(err, cut49) {
		t.Fatalf("%s at %s did not interrupt the saved failed end: %v", failure, cutPoint, err)
	}
	k := saved45(t, p.root)
	f.end = SessionNotice(k.Ends[id])
	if k.Records[id].Phase != session.EndedPhase || k.Directories[id] != dir || f.end.Result.Outcome != session.Kept || f.end.Result.Code != session.Failure || f.end.Result.Empty || !strings.Contains(f.end.Text, "7 sound buffers were dropped") {
		t.Fatalf("fixture lacks a complete unacknowledged failed end: %+v", f.end)
	}
	s := pieces45(t, dir)
	switch failure {
	case "join":
		if s.Core.Meta.Phase != "JoinFailed" {
			t.Fatal("fixture did not fail its join")
		}
	case "handover-failed":
		if s.Core.Meta.Phase != "HandoverFailed" || string(read45(t, blocker)) != "somebody else's recording" {
			t.Fatal("fixture did not preserve a conflicting recording and fail delivery")
		}
	case "handover-stopped":
		if !s.Stopped {
			t.Fatal("fixture did not stop delivery at its outstanding request")
		}
	}
	if failure != "join" {
		if !reflect.DeepEqual(f.end.Gaps, map[int]int{2: 2000}) {
			t.Fatalf("fixture lost its saved omission: %+v", f.end)
		}
		var err error
		f.joined, err = os.Stat(filepath.Join(dir, f.name))
		must45(t, err)
		if !bytes.Equal(read45(t, filepath.Join(dir, f.name)), f.want) {
			t.Fatal("fixture did not join the readable pieces")
		}
		must45(t, os.RemoveAll(blocker))
	}
	return f
}

// Reconciliation may save bookkeeping at launch, but joining and handing over
// must wait until the exact end's acknowledgement has reached session.json.
func (f *pendingEnd51) guard(point string) error {
	if !strings.HasSuffix(point, "/before-prepare-join") && !strings.HasSuffix(point, "/before-handover") {
		return nil
	}
	k, err := readSession51(f.p.root)
	if err != nil {
		return err
	}
	if k.Records[f.id].Phase != session.Absent || k.Directories[f.id] != "" || k.Ends[f.id].Kind != "" {
		return errors.New("retry media work preceded durable end acknowledgement")
	}
	return nil
}

func (f *pendingEnd51) checkDelivered(t *testing.T) {
	t.Helper()
	p := f.p
	got, err := os.ReadFile(filepath.Join(p.out, f.name))
	if err != nil || !bytes.Equal(got, f.want) {
		t.Fatalf("launch did not retry and deliver the recording whole: %v", err)
	}
	if len(movieNames49(t, p.out)) != 1 || len(movieNames49(t, f.dir)) != 1 || pieces45(t, f.dir).JoinedName != f.name {
		t.Fatal("retry changed the recording's target or published more than one file")
	}
	for path, want := range f.pieces {
		if !bytes.Equal(read45(t, path), want) {
			t.Fatalf("retry changed or removed a kept piece: %s", path)
		}
	}
	if f.joined != nil {
		after, err := os.Stat(filepath.Join(f.dir, f.name))
		must45(t, err)
		if !os.SameFile(f.joined, after) {
			t.Fatal("retry replaced the already joined recording")
		}
	}
	notes := p.notes("hand-over")
	if len(notes) != 1 || notes[0].ID != f.id || notes[0].Result.Outcome != session.Handed || notes[0].Path != filepath.Join(p.out, f.name) || !reflect.DeepEqual(notes[0].Gaps, f.end.Gaps) {
		t.Fatalf("retry lacks its separate hand-over notice: %+v", notes)
	}
	k := saved45(t, p.root)
	if len(k.Records)+len(k.Ends)+len(k.Directories) != 0 || k.NextID != f.id+1 {
		t.Fatal("retry recreated the ended session or changed its identity")
	}
	if starts, stops, asks, _ := p.edge.counts(); starts != 0 || stops != 0 || asks != 0 {
		t.Fatal("launch retry restarted capture or microphone preflight")
	}
	if canRetry49(t, p.edge) {
		t.Fatal("successful retry left failed work available")
	}
}

func (f *pendingEnd51) checkReplay(t *testing.T) {
	t.Helper()
	if got := f.p.endNotice(f.id); !reflect.DeepEqual(got, f.end) {
		t.Fatalf("recovery changed the saved end: got %+v, want %+v", got, f.end)
	}
}

func (f *pendingEnd51) checkQuietRelaunch(t *testing.T) {
	t.Helper()
	p := f.p
	path := filepath.Join(p.out, f.name)
	before, err := os.Stat(path)
	must45(t, err)
	must45(t, p.open(SessionOptions{}))
	p.wait()
	after, err := os.Stat(path)
	must45(t, err)
	if len(p.notes("end")) != 0 || len(p.notes("hand-over")) != 0 || len(movieNames49(t, p.out)) != 1 || !os.SameFile(before, after) {
		t.Fatal("later launch repeated an acknowledged end or a completed hand-over")
	}
}

func TestApp51LaunchRetriesSavedJoinFailure(t *testing.T) {
	for _, point := range []string{"before-display", "after-display", "display-error"} {
		f := makePendingEnd51(t, "join", point)
		must45(t, f.p.open(SessionOptions{Boundary: f.guard}))
		f.p.wait()
		f.checkReplay(t)
		f.checkDelivered(t)
		f.checkQuietRelaunch(t)
	}
}

func TestApp51LaunchRetriesSavedHandoverFailure(t *testing.T) {
	for _, failure := range []string{"handover-failed", "handover-stopped"} {
		f := makePendingEnd51(t, failure, "before-display")
		must45(t, f.p.open(SessionOptions{Boundary: f.guard}))
		f.p.wait()
		f.checkReplay(t)
		f.checkDelivered(t)
		f.checkQuietRelaunch(t)
	}
}

func TestApp51LaunchRetryWaitsForDurableEndAck(t *testing.T) {
	for _, point := range []string{"display-error", "session/before-save", "session/save-written", "session/save-flushed", "session/save-renamed", "session/after-save"} {
		f := makePendingEnd51(t, "join", "before-display")
		var displayed atomic.Bool
		var attempts atomic.Int32
		opts := SessionOptions{Display: func(n SessionNotice) error {
			if n.Kind == "end" {
				displayed.Store(true)
				if point == "display-error" {
					return cut49
				}
			}
			return nil
		}, Boundary: func(at string) error {
			if strings.HasSuffix(at, "/before-prepare-join") || strings.HasSuffix(at, "/before-handover") {
				attempts.Add(1)
			}
			if displayed.Load() && at == point {
				return cut49
			}
			return f.guard(at)
		}}
		must45(t, f.p.open(opts))
		if err := wait49(f.p.d); !errors.Is(err, cut49) || !displayed.Load() {
			t.Fatalf("did not interrupt replay acknowledgement at %s: %v", point, err)
		}
		f.checkReplay(t)
		if attempts.Load() != 0 || len(movieNames49(t, f.p.out)) != 0 {
			t.Fatalf("retry effects ran despite interrupted acknowledgement at %s", point)
		}
		k := saved45(t, f.p.root)
		pending := k.Records[f.id].Phase == session.EndedPhase
		if pending != (point != "session/save-renamed" && point != "session/after-save") {
			t.Fatalf("interruption at %s did not leave the expected durable acknowledgement", point)
		}
		must45(t, f.p.open(SessionOptions{Boundary: f.guard}))
		f.p.wait()
		if pending {
			f.checkReplay(t)
		} else if len(f.p.notes("end")) != 0 {
			t.Fatal("acknowledged end replayed after an interrupted save")
		}
		f.checkDelivered(t)
		f.checkQuietRelaunch(t)
	}
}

func TestApp51FailedLaunchRetryStaysDormant(t *testing.T) {
	f := makePendingEnd51(t, "join", "before-display")
	var broken atomic.Bool
	broken.Store(true)
	var attempts atomic.Int32
	opts := SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			if !strings.HasPrefix(filepath.Base(path), ".piece-") {
				attempts.Add(1)
				if broken.Load() {
					return nil, errors.New("join is still unavailable")
				}
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}}}
	}, Boundary: f.guard}
	must45(t, f.p.open(opts))
	f.p.wait()
	f.checkReplay(t)
	if attempts.Load() != 1 || len(f.p.notes("retry")) != 1 || len(f.p.notes("hand-over")) != 0 || len(movieNames49(t, f.p.out)) != 0 || !canRetry49(t, f.p.edge) {
		t.Fatalf("launch must make one retry and keep its failure dormant; attempts=%d, retry notices=%d", attempts.Load(), len(f.p.notes("retry")))
	}
	broken.Store(false)
	for range 2 {
		f.p.app.Tidy()
		f.p.wait()
	}
	if attempts.Load() != 1 || len(movieNames49(t, f.p.out)) != 0 {
		t.Fatal("maintenance retried a dormant failure after its cause disappeared")
	}
	for path, want := range f.pieces {
		if !bytes.Equal(read45(t, path), want) {
			t.Fatal("failed retry lost a closed piece")
		}
	}
	f.p.app.Menu(RetryFailed)
	f.p.wait()
	if attempts.Load() != 2 {
		t.Fatal("explicit retry did not make exactly one further attempt")
	}
	f.checkReplay(t)
	f.checkDelivered(t)
	f.checkQuietRelaunch(t)
}
