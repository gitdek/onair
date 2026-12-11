package recorder

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHaltedQuitDoesNotWaitForFinishingToReturn(t *testing.T) {
	f := newFault64("pieces/1/before-prepare-join")
	entered, fail, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var onceFail, onceRelease sync.Once
	unfail := func() { onceFail.Do(func() { close(fail) }) }
	unblock := func() { onceRelease.Do(func() { close(release) }) }
	defer unblock()
	defer unfail()
	p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary, Finish: func(_ int, run func() error) error {
		close(entered)
		<-fail
		f.armed.Store(true)
		err := run()
		<-release
		return err
	}})
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("finishing never started")
	}
	p.app.Menu(Quit)
	if _, _, _, quits := p.edge.counts(); quits != 0 {
		t.Fatal("healthy Quit did not wait for finishing")
	}
	unfail()
	faultView64(t, p, f.err.Error())
	waitQuitHalt(t, p)
	p.app.Menu(Quit)
	if _, stops, _, quits := p.edge.counts(); stops != 1 || quits != 1 {
		t.Fatalf("faulted Quit repeated its effects: stops=%d quits=%d", stops, quits)
	}
	unblock()
	_ = waitHalt64(t, p)
}

func waitQuitHalt(t *testing.T, p *rig49) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, _, _, quits := p.edge.counts(); quits == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Quit waited for a halted worker")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHaltedInitialStartStillOffersStopAfterDispatch(t *testing.T) {
	f := newFault64("after-capture-start")
	p := new49(t)
	must45(t, p.open(SessionOptions{Boundary: f.boundary}))
	p.wait()
	f.armed.Store(true)
	p.app.Menu(Start)
	_ = waitHalt64(t, p)
	faultView64(t, p, f.err.Error())
	canStop64(t, p)
	p.app.Menu(Stop)
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatalf("a dispatched initial capture received %d stops", stops)
	}
	if !saved45(t, p.root).Records[1].Stopped {
		t.Fatal("the initial capture lost its emergency Stop")
	}
	p.app.Menu(Quit)
	waitQuitHalt(t, p)
}

func TestHaltedQuitAtItsOwnDispatchBoundary(t *testing.T) {
	for _, point := range []string{"before-quit", "after-quit"} {
		f := newFault64(point)
		p := new49(t)
		must45(t, p.open(SessionOptions{Boundary: f.boundary}))
		p.wait()
		f.armed.Store(true)
		p.app.Menu(Quit)
		_ = waitHalt64(t, p)
		waitQuitHalt(t, p)
		p.app.Menu(Quit)
		if _, stops, _, quits := p.edge.counts(); stops != 0 || quits != 1 {
			t.Fatalf("%s: stops=%d quits=%d", point, stops, quits)
		}
		faultView64(t, p, f.err.Error())
	}
}

type terminalHaltEdge struct {
	*edge49
	app *App
}

func (e *terminalHaltEdge) Stop() {
	e.edge49.Stop()
	e.app.Event(Finished, "late capture completion")
}

func TestHaltedStopAcceptsASynchronousTerminalReply(t *testing.T) {
	f := newFault64("session/before-save")
	p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary})
	p.app.mu.Lock()
	p.app.edge = &terminalHaltEdge{edge49: p.edge, app: p.app}
	p.app.mu.Unlock()
	cutLive64(t, p, f)
	done := make(chan struct{})
	go func() {
		p.app.Menu(Quit)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a terminal callback blocked emergency Stop or Quit")
	}
	if _, stops, _, quits := p.edge.counts(); stops != 1 || quits != 1 {
		t.Fatalf("stops=%d quits=%d", stops, quits)
	}
	faultView64(t, p, f.err.Error())
}

func TestHaltedStopDoesNotReplaceAnUnreadableLedger(t *testing.T) {
	for _, kind := range []string{"missing", "malformed", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			f := newFault64("pieces/1/before-save")
			p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary})
			cutLive64(t, p, f)
			path := filepath.Join(p.root, "session.json")
			held := filepath.Join(p.root, ".saved-ledger")
			original := read45(t, path)
			must45(t, os.Rename(path, held))
			if kind == "malformed" {
				must45(t, os.WriteFile(path, []byte("{incomplete"), 0600))
			} else if kind == "symlink" {
				must45(t, os.Symlink(held, path))
			}
			p.app.Menu(Stop)
			p.app.Menu(Quit)
			v, c := p.edge.view()
			if v.Recording || c.Open || c.CanRetry || c.CanStop || !strings.Contains(v.Note, "next launch may continue") {
				t.Fatalf("failed Stop view: %+v %+v", v, c)
			}
			if !bytes.Equal(original, read45(t, held)) {
				t.Fatal("emergency Stop changed the held ledger")
			}
			switch kind {
			case "missing":
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("emergency Stop invented a record: %v", err)
				}
			case "malformed":
				if string(read45(t, path)) != "{incomplete" {
					t.Fatal("emergency Stop replaced unreadable data")
				}
			case "symlink":
				info, err := os.Lstat(path)
				must45(t, err)
				if info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("emergency Stop replaced the symlink")
				}
			}
			if _, stops, _, quits := p.edge.counts(); stops != 1 || quits != 1 {
				t.Fatalf("stops=%d quits=%d", stops, quits)
			}
		})
	}
}
