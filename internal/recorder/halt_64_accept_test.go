package recorder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

// #64 is App plumbing around a permanently halted driver. The ordinary
// driver's no-dispatch-after-fault contract remains intact. App may show a
// fault and carry out the person's emergency Stop/Quit, including a narrowly
// scoped durable stop write; it may not restart the worker, acknowledge an
// end, run a join or accept media by clearing the fault latch.
//
// Use the existing real-folder App rig and media fixtures. No test changes a
// core state to manufacture a history. A fresh App represents a new process
// after the old edge has stopped. Choices.CanStop is the menu's independent
// Stop availability: the Mac bridge must carry it to the actual menu instead
// of using the recording indicator to choose the action. Its native menu test
// and the live menu/clock check are also required by the plan.

type fault64 struct {
	point string
	err   error
	armed atomic.Bool
	hit   atomic.Bool
	later atomic.Int32
}

func newFault64(point string) *fault64 {
	return &fault64{point: point, err: fmt.Errorf("recording storage fault at %s", point)}
}

func (f *fault64) boundary(point string) error {
	if f.hit.Load() {
		f.later.Add(1)
		return f.err
	}
	if f.armed.Load() && point == f.point {
		f.hit.Store(true)
		return f.err
	}
	return nil
}

func live64(t *testing.T, opts SessionOptions) (*rig49, int, string, []byte) {
	t.Helper()
	p := new49(t)
	p.config.Microphone = true
	must45(t, p.open(opts))
	p.wait()
	p.app.PickDisplay("B")
	id, dir := p.start()
	p.time(epoch49.Add(2 * time.Second))
	want := p.feed(1)
	p.wait()
	return p, id, dir, want
}

func waitHalt64(t *testing.T, p *rig49) error {
	t.Helper()
	err := wait49(p.d)
	if err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("fixture did not reach a completed driver halt: %v", err)
	}
	return err
}

func cutLive64(t *testing.T, p *rig49, f *fault64) {
	t.Helper()
	f.armed.Store(true)
	if strings.HasPrefix(f.point, "session/") {
		p.app.Event(MicrophoneQuiet, "microphone has gone quiet")
	} else {
		_, m := media45(1000, 1000, "interrupted second piece")
		p.app.Segment(false, m)
	}
	if err := waitHalt64(t, p); !f.hit.Load() || !errors.Is(err, f.err) {
		t.Fatalf("did not halt at %s: %v", f.point, err)
	}
}

func faultView64(t *testing.T, p *rig49, cause string) show49 {
	t.Helper()
	// Background failures must be reported without a Menu, Event, Segment or
	// settings callback to discover them. Allow asynchronous notification.
	deadline := time.Now().Add(3 * time.Second)
	for {
		v, _ := p.edge.view()
		words := strings.ToLower(v.Note)
		if !v.Recording && strings.Contains(v.Note, cause) && strings.Contains(v.Note, p.root) &&
			strings.Contains(words, "quit") && (strings.Contains(words, "launch") || strings.Contains(words, "reopen") || strings.Contains(words, "open on air")) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("halt was not shown with the cause, saved location and quit/relaunch guidance: %+v", v)
		}
		time.Sleep(time.Millisecond)
	}
}

func canStop64(t *testing.T, p *rig49) {
	t.Helper()
	_, c := p.edge.view()
	v := reflect.ValueOf(c).FieldByName("CanStop")
	if !v.IsValid() || v.Kind() != reflect.Bool || !v.Bool() {
		t.Fatalf("a fault hid Stop with the recording indicator: Choices must expose CanStop: %+v", c)
	}
}

func quietHalt64(t *testing.T, p *rig49, f *fault64, cause string) {
	t.Helper()
	starts, _, asks, _ := p.edge.counts()
	saved := read45(t, filepath.Join(p.root, "session.json"))
	p.app.Menu(Start)
	p.app.Menu(RetryFailed)
	p.app.Event(MicrophoneAllowed, "")
	p.app.Event(Started, "late startup")
	p.app.Event(Finished, "late terminal reply")
	p.app.Segment(false, []byte("late media"))
	p.app.Displays([]Display{builtIn, wide})
	p.app.Event(PickerFailed, "unrelated picker report")
	if n, _, a, _ := p.edge.counts(); n != starts || a != asks {
		t.Fatal("a halted driver started or asked for capture again")
	}
	if !bytes.Equal(saved, read45(t, filepath.Join(p.root, "session.json"))) {
		t.Fatal("late input or Start/Retry changed the halted session record")
	}
	if f != nil && f.later.Load() != 0 {
		t.Fatal("normal driver boundaries were dispatched after the fault")
	}
	_ = waitHalt64(t, p)
	faultView64(t, p, cause)
}

func TestHalt64LiveControls(t *testing.T) {
	for _, source := range []string{"pieces/1/before-save", "session/before-save", "real-pieces-save", "real-session-save"} {
		f := newFault64(source)
		p, _, dir, _ := live64(t, SessionOptions{Boundary: f.boundary})
		cause := f.err.Error()
		if strings.HasPrefix(source, "real-") {
			blocked := filepath.Join(dir, ".pieces.json.part")
			if source == "real-session-save" {
				blocked = filepath.Join(p.root, ".session.json.part")
			}
			// A real open failure, not just a simulated boundary interruption.
			must45(t, os.Mkdir(blocked, 0700))
			if source == "real-session-save" {
				p.app.Event(MicrophoneQuiet, "quiet")
			} else {
				_, m := media45(1000, 1000, "real save failure")
				p.app.Segment(false, m)
			}
			cause = waitHalt64(t, p).Error()
			must45(t, os.Remove(blocked))
		} else {
			cutLive64(t, p, f)
		}
		faultView64(t, p, cause)
		canStop64(t, p)
		p.app.Menu(Stop)
		if _, stops, _, _ := p.edge.counts(); stops != 1 {
			t.Fatalf("%s: Stop after the halt made %d edge Stop calls, want one", source, stops)
		}
		p.app.Menu(Quit)
		if _, _, _, quits := p.edge.counts(); quits != 1 {
			t.Fatalf("%s: Quit after the halt made %d edge Quit calls", source, quits)
		}
		quietHalt64(t, p, f, cause)
	}
}

func TestHalt64RestartControls(t *testing.T) {
	for _, point := range []string{"before-capture-start", "after-capture-start"} {
		for _, action := range []Action{Stop, Quit} {
			f := newFault64(point)
			p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary})
			f.armed.Store(true)
			p.time(epoch49.Add(5 * time.Second))
			p.app.Event(Failed, "capture unexpectedly ended")
			p.app.Event(MicrophoneAllowed, "")
			if err := waitHalt64(t, p); !f.hit.Load() || !errors.Is(err, f.err) {
				t.Fatalf("replacement never reached %s: %v", point, err)
			}
			faultView64(t, p, f.err.Error())
			canStop64(t, p)
			p.app.Menu(action)
			if point == "after-capture-start" {
				if _, stops, _, _ := p.edge.counts(); stops != 1 {
					t.Fatalf("replacement dispatched before the fault was not stopped: %d stops", stops)
				}
			}
			if action == Stop {
				p.app.Menu(Quit)
			}
			if _, _, _, quits := p.edge.counts(); quits != 1 {
				t.Fatal("Quit could not escape a halted restart")
			}
			quietHalt64(t, p, f, f.err.Error())
		}
	}
}

func TestHalt64FinishingControls(t *testing.T) {
	for _, newer := range []bool{false, true} {
		f := newFault64("pieces/1/before-prepare-join")
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		unblock := func() { once.Do(func() { close(release) }) }
		defer unblock()
		p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary, Finish: func(id int, run func() error) error {
			if id == 1 {
				close(entered)
				<-release
				f.armed.Store(true)
			}
			return run()
		}})
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("fixture never reached finishing")
		}
		if newer {
			p.time(epoch49.Add(5 * time.Second))
			p.start()
			p.feed(1)
		}
		unblock()
		if err := waitHalt64(t, p); !errors.Is(err, f.err) {
			t.Fatalf("finishing did not halt at its join: %v", err)
		}
		faultView64(t, p, f.err.Error())
		if newer {
			canStop64(t, p)
			p.app.Menu(Stop)
			if _, stops, _, _ := p.edge.counts(); stops != 2 {
				t.Fatalf("the newer live capture was not stopped: %d stops including the first recording", stops)
			}
		}
		p.app.Menu(Quit)
		if _, _, _, quits := p.edge.counts(); quits != 1 {
			t.Fatal("Quit waited for halted finishing")
		}
		if len(movieNames49(t, p.out)) != 0 {
			t.Fatal("halted finishing dispatched a hand-over")
		}
		quietHalt64(t, p, f, f.err.Error())
	}
}

func TestHalt64StoppedRelaunch(t *testing.T) {
	for _, action := range []Action{Stop, Quit} {
		for _, prefix := range []string{"session/", "pieces/1/"} {
			for _, stage := range []string{"before-save", "save-written", "save-flushed", "save-renamed", "after-save"} {
				f := newFault64(prefix + stage)
				p, id, dir, want := live64(t, SessionOptions{Boundary: f.boundary})
				cutLive64(t, p, f)
				p.app.Menu(action)
				p.app.Event(Finished, "")
				_ = waitHalt64(t, p)
				original := read45(t, filepath.Join(dir, "piece-000001.mp4"))
				name := pieces45(t, dir).JoinedName
				p.time(epoch49.Add(time.Minute))
				must45(t, p.open(SessionOptions{}))
				p.wait()
				if starts, _, asks, _ := p.edge.counts(); starts != 0 || asks != 0 {
					t.Fatalf("action %v after %s%s resumed a stopped recording: %d starts, %d microphone requests", action, prefix, stage, starts, asks)
				}
				n := p.endNotice(id)
				if n.Result.Outcome != session.Handed || n.Path != filepath.Join(p.out, name) || len(movieNames49(t, p.out)) != 1 {
					t.Fatalf("saved pieces did not finish once at their original name: %+v", n)
				}
				if !bytes.Equal(read45(t, n.Path), want) || !bytes.Equal(original, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
					t.Fatal("emergency Stop or recovery changed the saved media")
				}
				must45(t, p.open(SessionOptions{}))
				p.wait()
				if len(p.notes("end")) != 0 || len(movieNames49(t, p.out)) != 1 {
					t.Fatal("a later launch repeated the end or delivery")
				}
			}
		}
	}
	// macOS's sharing control is the person's Stop too, even though it has
	// already stopped the physical capture outside App's menu.
	f := newFault64("session/before-save")
	p, id, _, _ := live64(t, SessionOptions{Boundary: f.boundary})
	cutLive64(t, p, f)
	p.app.Event(PersonStopped, "")
	p.app.Event(Finished, "")
	p.time(epoch49.Add(time.Minute))
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if starts, _, asks, _ := p.edge.counts(); starts != 0 || asks != 0 {
		t.Fatal("a person's stop from macOS after the halt was forgotten")
	}
	if p.endNotice(id).Result.Outcome != session.Handed {
		t.Fatal("the recording stopped from macOS did not finish")
	}
}

func TestHalt64StopSaveFailure(t *testing.T) {
	for _, action := range []Action{Stop, Quit} {
		f := newFault64("pieces/1/before-save")
		p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary})
		cutLive64(t, p, f)
		path := filepath.Join(p.root, "session.json")
		original := read45(t, path)
		held := filepath.Join(p.root, ".unavailable-session64")
		must45(t, os.Rename(path, held))
		must45(t, os.Mkdir(path, 0700))
		// Both reading and replacing the ledger are now impossible. Keep the
		// original record to check the warning's consequence on a fresh launch.
		p.app.Menu(action)
		v, _ := p.edge.view()
		words := strings.ToLower(v.Note)
		if v.Recording || !strings.Contains(words, "next launch") || !strings.Contains(words, "may") || !strings.Contains(words, "continu") || !strings.Contains(v.Note, f.err.Error()) {
			t.Fatalf("failed durable Stop lacked the next-launch warning and original fault: %+v", v)
		}
		if _, stops, _, _ := p.edge.counts(); stops != 1 {
			t.Fatal("failed durable Stop prevented stopping capture")
		}
		if action == Stop {
			p.app.Menu(Quit)
		}
		if _, _, _, quits := p.edge.counts(); quits != 1 {
			t.Fatal("failed durable Stop prevented Quit")
		}
		if !bytes.Equal(original, read45(t, held)) {
			t.Fatal("failed emergency persistence changed the unavailable saved record")
		}
		must45(t, os.Remove(path))
		must45(t, os.Rename(held, path))
		p.time(epoch49.Add(time.Minute))
		must45(t, p.open(SessionOptions{}))
		p.wait()
		// Recovery may resume, exactly as the warning says; stop it normally
		// if it does. The fault path must not corrupt otherwise valid records.
		if s := p.d.Snapshot(); s.Core.Control.Capture.ID != 0 {
			p.app.Menu(Stop)
			p.wait()
		}
	}
}

func TestHalt64PreservesDurableEnds(t *testing.T) {
	for _, stage := range []string{"session/before-save", "session/after-save"} {
		f := newFault64(stage)
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		unblock := func() { once.Do(func() { close(release) }) }
		defer unblock()
		p, first, _, _ := live64(t, SessionOptions{Boundary: f.boundary, Display: func(n SessionNotice) error {
			if n.Kind == "end" && n.ID == 1 {
				close(entered)
				<-release
				f.armed.Store(true)
			}
			return nil
		}})
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("first recording never reached its end display")
		}
		p.time(epoch49.Add(5 * time.Second))
		second, _ := p.start()
		p.feed(1)
		unblock()
		if err := waitHalt64(t, p); !errors.Is(err, f.err) {
			t.Fatalf("acknowledgement did not fault: %v", err)
		}
		before := saved45(t, p.root)
		p.app.Menu(Stop)
		after := saved45(t, p.root)
		if !after.Records[second].Stopped {
			t.Fatal("Stop after an acknowledgement fault was not durably saved")
		}
		if before.Records[first] != after.Records[first] || !reflect.DeepEqual(before.Ends, after.Ends) ||
			!reflect.DeepEqual(before.Directories, after.Directories) || !reflect.DeepEqual(before.CaptureIntents, after.CaptureIntents) || before.NextID != after.NextID {
			t.Fatal("saving emergency Stop committed or undid an end acknowledgement or changed capture identity")
		}
		p.app.Event(Finished, "")
		p.time(epoch49.Add(time.Minute))
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if starts, _, asks, _ := p.edge.counts(); starts != 0 || asks != 0 {
			t.Fatal("the newer recording resumed after its emergency Stop")
		}
		wantEnds := 1
		if pending, ok := before.Ends[first]; ok {
			wantEnds++
			if got := p.endNotice(first); !reflect.DeepEqual(notice45(got), pending) {
				t.Fatal("recovery changed the saved, unacknowledged end")
			}
		}
		if len(p.notes("end")) != wantEnds || p.endNotice(second).Result.Outcome != session.Handed || len(movieNames49(t, p.out)) != 2 {
			t.Fatal("recovery lost an end, resurrected an acknowledgement or repeated delivery")
		}
	}
}

func TestHalt64FaultDuringStopOrQuit(t *testing.T) {
	for _, point := range []string{"session/before-save", "before-capture-stop", "after-capture-stop"} {
		for _, action := range []Action{Stop, Quit} {
			f := newFault64(point)
			p, id, _, _ := live64(t, SessionOptions{Boundary: f.boundary})
			f.armed.Store(true)
			p.app.Menu(action)
			if err := waitHalt64(t, p); !errors.Is(err, f.err) {
				t.Fatalf("action %v did not reach %s: %v", action, point, err)
			}
			if _, stops, _, _ := p.edge.counts(); stops != 1 {
				t.Fatalf("action %v faulting at %s made %d edge Stop calls", action, point, stops)
			}
			if !saved45(t, p.root).Records[id].Stopped {
				t.Fatal("the user action that encountered the fault lost its durable Stop")
			}
			faultView64(t, p, f.err.Error())
			p.app.Menu(Stop)
			p.app.Menu(Quit)
			p.app.Menu(Quit)
			if _, stops, _, quits := p.edge.counts(); stops != 1 || quits != 1 {
				t.Fatalf("repeated actions duplicated or lost emergency effects: %d stops, %d quits", stops, quits)
			}
			quietHalt64(t, p, f, f.err.Error())
		}
	}
}
