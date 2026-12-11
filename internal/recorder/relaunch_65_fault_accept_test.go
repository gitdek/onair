package recorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

func workload65(p *rig65, opts SessionOptions) error {
	if err := p.open(opts, false); err != nil {
		return err
	}
	if err := wait65(p.d); err != nil {
		return err
	}
	if len(p.e.list(session.StartMode)) != 1 {
		return errors.New("eligible launch did not dispatch its replacement capture")
	}
	tok := p.token()
	if err := p.d.Report(tok, Started, ""); err != nil {
		return err
	}
	p.time(epoch65.Add(12 * time.Second))
	o, m := media65(0, 1000, "after-cut-relaunch")
	if err := p.d.Segment(tok, true, o); err != nil {
		return err
	}
	p.time(epoch65.Add(13 * time.Second))
	if err := p.d.Segment(tok, false, m); err != nil {
		return err
	}
	if err := p.d.Stop(tok.ID, ""); err != nil {
		return err
	}
	if err := p.d.Report(tok, Finished, ""); err != nil {
		return err
	}
	return wait65(p.d)
}
func mediaFiles65(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	must65(t, filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.IsDir() && strings.HasPrefix(e.Name(), "piece-") && strings.HasSuffix(e.Name(), ".mp4") {
			out[path] = read65(t, path)
		}
		return nil
	}))
	return out
}
func TestRelaunch65EveryBoundary(t *testing.T) {
	probe := new65(t)
	probe.seed(epoch65.Add(time.Second))
	probe.time(epoch65.Add(10 * time.Second))
	var mu sync.Mutex
	var trace []string
	must65(t, workload65(probe, SessionOptions{Boundary: func(point string) error { mu.Lock(); trace = append(trace, point); mu.Unlock(); return nil }}))
	points := map[string]bool{}
	for _, point := range trace {
		points[point] = true
	}
	for _, point := range []string{"session/before-save", "session/save-written", "session/save-flushed", "session/save-renamed", "session/after-save", "before-capture-start", "after-capture-start", "pieces/1/before-save", "pieces/1/after-save", "pieces/1/before-publish-piece", "pieces/1/after-publish-piece", "before-finish", "after-finish", "before-display", "after-display"} {
		if !points[point] {
			t.Fatalf("relaunch workload missed %s", point)
		}
	}
	for nth := 1; nth <= len(trace); nth++ {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		p.time(epoch65.Add(10 * time.Second))
		calls, later := 0, 0
		hit := false
		boundary := func(point string) error {
			mu.Lock()
			defer mu.Unlock()
			if hit {
				later++
				return cut65
			}
			calls++
			if calls == nth {
				hit = true
				return cut65
			}
			return nil
		}
		err := workload65(p, SessionOptions{Boundary: boundary})
		if p.d != nil {
			_ = wait65(p.d)
		}
		if !errors.Is(err, cut65) || !hit || later != 0 {
			t.Fatalf("cut %d/%d at %s: err=%v hit=%v later=%d", nth, len(trace), trace[nth-1], err, hit, later)
		}
		saved := p.saved()
		pending, hasEnd := saved.Ends[old.ID]
		if saved.NextID != 2 {
			t.Fatal("recovery allocated another recording identity")
		}
		for _, call := range p.e.list(session.StartMode) {
			if saved.Records[old.ID].Phase != session.Absent && session.IsRunning(saved.Records[old.ID]) && (saved.CaptureIntents[old.ID].Token.Attempt < call.Token.Attempt || saved.Records[old.ID].Retries < call.Token.Attempt-1) {
				t.Fatal("capture escaped before the attempt was durable")
			}
		}
		originals := mediaFiles65(t, p.root)
		var published os.FileInfo
		file := filepath.Join(p.out, pieces65(t, dir).JoinedName)
		if info, e := os.Stat(file); e == nil {
			published = info
		} else if !os.IsNotExist(e) {
			t.Fatal(e)
		}
		p.time(epoch65.Add(30 * time.Second))
		must65(t, p.open(SessionOptions{}, false))
		p.wait()
		starts := p.e.list(session.StartMode)
		if len(starts) > 1 {
			t.Fatal("recovery dispatched overlapping replacements")
		}
		if len(starts) == 1 {
			tok := p.token()
			prior := saved.CaptureIntents[old.ID].Token
			if tok.ID != old.ID || tok.Launch <= prior.Launch || tok.Attempt != prior.Attempt+1 {
				t.Fatal("recovery reused an interrupted attempt or token")
			}
			p.finish(tok)
		}
		if len(movies65(t, p.out)) != 1 || p.saved().NextID != 2 {
			t.Fatalf("cut %d did not preserve one identity and one delivered file", nth)
		}
		if hasEnd && !reflect.DeepEqual(p.end(old.ID), pending) {
			t.Fatal("cut changed exact pending end")
		}
		for path, want := range originals {
			if !bytes.Equal(want, read65(t, path)) {
				t.Fatalf("cut %d changed closed bytes at %s", nth, path)
			}
		}
		if published != nil {
			after, e := os.Stat(file)
			must65(t, e)
			if !os.SameFile(published, after) {
				t.Fatal("recovery replaced a published delivery")
			}
		}
		quiet65(t, p)
	}
}

func readSession65(root string) (sessionDisk65, error) {
	var k sessionDisk65
	b, err := os.ReadFile(filepath.Join(root, "session.json"))
	if err == nil {
		err = json.Unmarshal(b, &k)
	}
	return k, err
}
func TestRelaunch65CountBeforeDispatch(t *testing.T) {
	for _, where := range []string{"count-saved", "before-capture-start", "after-capture-start"} {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		for attempt := 2; attempt <= 3; attempt++ {
			p.time(epoch65.Add(time.Duration(attempt*5) * time.Second))
			opts := SessionOptions{Boundary: func(point string) error {
				if where == "count-saved" && point == "session/after-save" {
					k, err := readSession65(p.root)
					if err != nil {
						return err
					}
					if k.Records[old.ID].Retries == attempt-1 {
						return cut65
					}
				} else if point == where {
					return cut65
				}
				return nil
			}}
			err := p.open(opts, false)
			if err == nil {
				err = wait65(p.d)
			}
			if !errors.Is(err, cut65) {
				t.Fatalf("launch failed to reach counted restart %d at %s: %v", attempt, where, err)
			}
			k := p.saved()
			tok := k.CaptureIntents[old.ID].Token
			if k.Records[old.ID].Retries != attempt-1 || tok.Attempt != attempt || tok.Launch <= old.Launch || k.NextID != 2 {
				t.Fatal("crash forgot the counted, unused attempt")
			}
			if where != "after-capture-start" && len(p.e.list(session.StartMode)) != 0 {
				t.Fatal("edge call crossed its dispatch boundary")
			}
			old = tok
		}
		p.time(epoch65.Add(25 * time.Second))
		must65(t, p.open(SessionOptions{}, false))
		tok := p.resumed(old, dir)
		must65(t, p.d.Report(tok, Started, ""))
		p.time(epoch65.Add(31 * time.Second))
		o, m := media65(0, 1000, "last-allowed-attempt")
		must65(t, p.d.Segment(tok, true, o))
		p.time(epoch65.Add(32 * time.Second))
		must65(t, p.d.Segment(tok, false, m))
		k := pieces65(t, dir)
		last := k.Captures[len(k.Captures)-1]
		if last.Attempt != 4 || last.FirstPiece != 2 || last.InterruptionDuration != 30*time.Second || !last.InterruptionStart.Equal(epoch65.Add(time.Second)) {
			t.Fatalf("empty attempts reset or double counted the original anchor: %+v", last)
		}
		must65(t, p.d.Report(tok, Failed, "last capture ended"))
		p.wait()
		if p.end(tok.ID).Result.Outcome != session.Handed || len(p.e.list(session.StartMode)) != 1 {
			t.Fatal("exhaustion allowed a fourth restart")
		}
		quiet65(t, p)
	}
	// Even the final attempt can be consumed before its edge sees a request.
	p := new65(t)
	old, _ := p.seed(epoch65.Add(time.Second))
	for attempt := 2; attempt <= 4; attempt++ {
		p.time(epoch65.Add(time.Duration(attempt*5) * time.Second))
		err := p.open(SessionOptions{Boundary: func(point string) error {
			if point == "before-capture-start" {
				return cut65
			}
			return nil
		}}, false)
		if err == nil {
			err = wait65(p.d)
		}
		if !errors.Is(err, cut65) || p.saved().Records[old.ID].Retries != attempt-1 {
			t.Fatal("attempt before edge dispatch was not consumed")
		}
	}
	must65(t, p.open(SessionOptions{}, false))
	p.closed(old.ID)
	quiet65(t, p)
}

func tree65(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	must65(t, filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		files[path] = nil
		if !e.IsDir() {
			files[path] = read65(t, path)
		}
		return nil
	}))
	return files
}
func TestRelaunch65Validation(t *testing.T) {
	for _, which := range []string{"session", "pieces", "capture", "delivery"} {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		p.time(epoch65.Add(time.Minute))
		file := filepath.Join(p.root, "session.json")
		if which == "pieces" || which == "capture" {
			file = filepath.Join(dir, "pieces.json")
		}
		if which == "delivery" {
			file = filepath.Join(dir, "handover.json")
		}
		original, readErr := os.ReadFile(file)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		if which == "capture" {
			k := load65[map[string]json.RawMessage](t, file)
			captures := pieces65(t, dir).Captures
			captures[0].OffsetTimescale = 0
			b, err := json.Marshal(captures)
			must65(t, err)
			k["captures"] = b
			json65(t, file, k)
		} else {
			write65(t, file, []byte("{incomplete record"))
		}
		before := tree65(t, filepath.Dir(p.root))
		var effects atomic.Int32
		called := func() { effects.Add(1) }
		opts := SessionOptions{
			Boundary: func(string) error { called(); return nil },
			Capture:  func(SessionToken, int, Config) { called() }, Preflight: func(SessionToken, Config) { called() },
			FreeSpace: func(string) (int64, error) { called(); return line65, nil },
			Pieces:    func(int, string) spool.PiecesOptions { called(); return spool.PiecesOptions{} },
			Folder:    func() string { called(); return p.out }, Display: func(SessionNotice) error { called(); return nil },
		}
		err := p.open(opts, false)
		if err == nil {
			if p.d != nil {
				_ = wait65(p.d)
			}
			t.Fatal("invalid launch metadata was not refused")
		}
		if effects.Load() != 0 || !reflect.DeepEqual(before, tree65(t, filepath.Dir(p.root))) {
			t.Fatal("validation failure changed files or allowed launch effects")
		}
		if os.IsNotExist(readErr) {
			must65(t, os.Remove(file))
		} else {
			write65(t, file, original)
		}
		must65(t, p.open(SessionOptions{}, false))
		tok := p.resumed(old, dir)
		p.finish(tok)
	}
}

func TestRelaunch65FailureRetry(t *testing.T) {
	p := new65(t)
	var broken atomic.Bool
	broken.Store(true)
	var joinCalls atomic.Int32
	piecesOpts := func(id int, _ string) spool.PiecesOptions {
		if id != 1 {
			return spool.PiecesOptions{}
		}
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			if !strings.HasPrefix(filepath.Base(path), ".piece-") {
				joinCalls.Add(1)
				if broken.Load() {
					return nil, errors.New("join unavailable for first recording")
				}
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		}}}
	}
	// Hold the real end display while the next recording is accepted, then
	// lose the process before that display can be acknowledged.
	displaying, releaseDisplay := make(chan struct{}), make(chan struct{})
	must65(t, p.open(SessionOptions{Pieces: piecesOpts, Display: func(n SessionNotice) error {
		if n.Kind == "end" {
			close(displaying)
			<-releaseDisplay
			return cut65
		}
		return nil
	}}, false))
	first, _ := p.seed(epoch65.Add(time.Second))
	must65(t, p.d.Stop(first.ID, ""))
	_ = p.d.Report(first, Finished, "")
	select {
	case <-displaying:
	case <-time.After(2 * time.Second):
		t.Fatal("failed end was never displayed")
	}
	p.time(epoch65.Add(2 * time.Second))
	secondID, err := p.d.Start(p.cfg)
	must65(t, err)
	second := p.token()
	secondDir := p.d.Snapshot().Directories[secondID]
	must65(t, p.d.Report(second, Started, ""))
	o, m := media65(0, 1000, "second-live-recording")
	must65(t, p.d.Segment(second, true, o))
	p.time(epoch65.Add(3 * time.Second))
	must65(t, p.d.Segment(second, false, m))
	close(releaseDisplay)
	if err := wait65(p.d); !errors.Is(err, cut65) {
		t.Fatalf("failure acknowledgement was not interrupted: %v", err)
	}
	pending := p.saved().Ends[first.ID]
	if second.ID != 2 || pending.Result.Outcome != session.Kept || pending.Result.Empty {
		t.Fatal("fixture lacks the pending failed end beside its newer live recording")
	}
	broken.Store(false)
	p.time(epoch65.Add(30 * time.Second))
	var ordered atomic.Bool
	opts := SessionOptions{Pieces: func(id int, path string) spool.PiecesOptions {
		result := piecesOpts(id, path)
		result.Boundary = func(point string) error {
			if id == first.ID && point == "before-prepare-join" {
				saved, err := readSession65(p.root)
				if err != nil {
					return err
				}
				ends := 0
				for _, n := range p.notes("end") {
					if n.ID == first.ID {
						ends++
					}
				}
				if saved.Records[first.ID].Phase != session.Absent || ends != 1 {
					return errors.New("launch retried failure before durable acknowledgement")
				}
				ordered.Store(true)
			}
			return nil
		}
		return result
	}}
	must65(t, p.open(opts, false))
	p.wait()
	cs := p.e.list(session.StartMode)
	if len(cs) != 1 || cs[0].Token.ID != second.ID || p.d.Snapshot().Directories[second.ID] != secondDir {
		t.Fatal("eligible recording did not resume beside saved failed end")
	}
	if !ordered.Load() || !reflect.DeepEqual(p.end(first.ID), pending) || len(p.notes("hand-over")) != 1 {
		t.Fatal("saved failure lost its words, acknowledgement ordering or separate retry notice")
	}
	p.finish(p.token())
	if len(movies65(t, p.out)) != 2 || len(p.notes("end")) != 2 {
		t.Fatal("concurrent recovery lost a recording or repeated an end")
	}

	// A failure first completed by this recovery must wait for another trigger.
	q := new65(t)
	tok, qdir := q.seed(epoch65.Add(time.Second))
	q.time(epoch65.Add(20 * time.Minute))
	var attempts atomic.Int32
	failJoin := SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(string) (spool.SyncWriteCloser, error) {
			attempts.Add(1)
			return nil, errors.New("join unavailable during recovery")
		}}}
	}}
	must65(t, q.open(failJoin, false))
	q.wait()
	if q.end(tok.ID).Result.Outcome != session.Kept || attempts.Load() != 1 || len(q.notes("hand-over"))+len(q.notes("retry")) != 0 {
		t.Fatal("failure first ended in recovery was retried in that launch")
	}
	must65(t, q.d.Maintain())
	q.wait()
	if attempts.Load() != 1 {
		t.Fatal("maintenance retried a newly ended failure")
	}
	must65(t, q.d.Retry(qdir))
	q.wait()
	if attempts.Load() != 2 || len(q.notes("end")) != 1 {
		t.Fatal("explicit retry repeated a final session end")
	}
}
