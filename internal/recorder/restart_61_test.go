package recorder

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

// started61 is what the edge says when capture starts: its size, and
// whether it has the microphone.
func started61(microphone bool) string {
	if microphone {
		return "1920 by 1080, with the microphone"
	}
	return "1920 by 1080"
}

// open61 starts a recording of a display, with one closed piece. Its capture
// starts with the edge's own words, as a real one does.
func open61(t *testing.T, microphone bool, opts SessionOptions) (*rig49, int) {
	t.Helper()
	p := new49(t)
	p.config.Microphone = microphone
	must45(t, p.open(opts))
	p.wait()
	p.app.Displays([]Display{builtIn, wide})
	p.app.PickDisplay("B")
	p.app.Menu(Start)
	if microphone {
		p.app.Event(MicrophoneAllowed, "")
	}
	p.app.Event(Started, started61(microphone))
	id := p.d.Snapshot().Core.Control.Capture.ID
	if id == 0 {
		t.Fatal("Start began no capture")
	}
	p.feed(1)
	p.wait()
	return p, id
}

// resume61 starts the replacement with the edge's words, and gives it one
// closed piece.
func resume61(p *rig49, microphone bool, openingAt, closedAt time.Time) {
	p.time(openingAt)
	p.app.Event(Started, started61(microphone))
	o, m := media45(0, 1000, "replacement")
	p.app.Segment(true, o)
	p.time(closedAt)
	p.app.Segment(false, m)
}

// plain61 refuses end words that repeat what the edge said at the start.
func plain61(t *testing.T, words string) {
	t.Helper()
	if strings.Contains(words, "1920 by 1080") {
		t.Fatalf("end words repeat the edge's Started words: %q", words)
	}
}

// A person who stops sharing from macOS's own controls has stopped the
// recording: it ends and is handed over, and capture doesn't restart.
func TestPersonStopFromMacOSEndsTheRecording(t *testing.T) {
	p, id := open61(t, false, SessionOptions{})
	starts := startCount58(p)
	p.app.Event(PersonStopped, "")
	p.app.Event(Finished, "")
	p.wait()
	if startCount58(p) != starts {
		t.Fatalf("a stop from macOS restarted capture: %d starts, then %d", starts, startCount58(p))
	}
	n := p.endNotice(id)
	if n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "sharing was stopped from macOS") || !strings.Contains(n.Text, "What was recorded is saved: 1 piece") || strings.Contains(strings.ToLower(n.Text), "restart") {
		t.Fatalf("end after a stop from macOS: %+v", n)
	}
	plain61(t, n.Text)
	if v, _ := p.edge.view(); v.Recording {
		t.Fatalf("still shown as recording after a stop from macOS: %+v", v)
	}
}

// Without a recording under way, a stop from macOS changes nothing.
func TestPersonStopWithoutARecordingDoesNothing(t *testing.T) {
	p := new49(t)
	must45(t, p.open(SessionOptions{}))
	p.wait()
	p.app.Event(PersonStopped, "")
	p.wait()
	if starts := startCount58(p); starts != 0 || len(p.notes("end")) != 0 {
		t.Fatalf("a stop from macOS with nothing recording did something: %d starts, %d ends", starts, len(p.notes("end")))
	}
}

// From the first capture to Stop, the menu shows the recording as recording,
// with Stop, through the restart between its captures: the clock keeps
// counting from the recording's start. The end words say capture stopped by
// itself and restarted, once, and what was saved, not that the recording
// stopped by itself.
func TestRestartGoesOnShowingTheRecording(t *testing.T) {
	for _, microphone := range []bool{false, true} {
		p, id := open61(t, microphone, SessionOptions{})
		p.time(epoch49.Add(5 * time.Second))
		restart58(t, p, Failed, "stream ended unexpectedly")
		v, choices := p.edge.view()
		if !v.Recording || !strings.Contains(v.Note, "Restarting") || choices.Open {
			t.Fatalf("microphone %v: restart shown as %+v, want recording, restarting and selection locked", microphone, v)
		}
		resume61(p, microphone, epoch49.Add(6*time.Second), epoch49.Add(7*time.Second))
		p.wait()
		shows := p.edge.history()
		first := -1
		for i, s := range shows {
			if s.Recording {
				first = i
				break
			}
		}
		if first < 0 {
			t.Fatalf("microphone %v: never shown as recording", microphone)
		}
		for i, s := range shows[first:] {
			if !s.Recording {
				t.Fatalf("microphone %v: show %d of %d, between the captures, says nothing is recording: %+v", microphone, first+i, len(shows), s)
			}
		}
		p.end()
		n := p.endNotice(id)
		if n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "Capture stopped by itself: stream ended unexpectedly.") || strings.Count(n.Text, "Capture restarted") != 1 || !strings.Contains(n.Text, "Capture restarted with a gap of") || !strings.Contains(n.Text, "What was recorded is saved: 2 pieces") || strings.Contains(n.Text, "Recording stopped by itself") {
			t.Fatalf("microphone %v: restarted recording's end words: %q", microphone, n.Text)
		}
		plain61(t, n.Text)
	}
}

// A Stop that lands while a replacement asks for the microphone ends the
// recording, and says so: it isn't a cancelled preflight of a recording
// that recorded nothing.
func TestStopDuringARestartSaysSo(t *testing.T) {
	p, id := open61(t, true, SessionOptions{})
	starts := startCount58(p)
	endCapture58(t, p, Failed, "stream ended unexpectedly")
	if v, _ := p.edge.view(); !v.Recording || !strings.Contains(v.Note, "Restarting") {
		t.Fatalf("replacement's microphone check shown as %+v, want recording and restarting", v)
	}
	p.app.Menu(Stop)
	p.wait()
	if startCount58(p) != starts {
		t.Fatalf("Stop during the restart still started capture: %d starts, then %d", starts, startCount58(p))
	}
	n := p.endNotice(id)
	if n.Result.Outcome != session.Handed || strings.Contains(n.Text, "Preflight was cancelled") || !strings.Contains(n.Text, "stopped while capture was restarting") {
		t.Fatalf("end words of a recording stopped during its restart: %q", n.Text)
	}
	if v, _ := p.edge.view(); v.Recording || strings.Contains(v.Note, "Restarting") {
		t.Fatalf("after Stop during a restart, shown as %+v", v)
	}
}

// The first capture's cancelled preflight keeps its words: nothing recorded.
func TestStopBeforeTheFirstCaptureKeepsItsWords(t *testing.T) {
	p := new49(t)
	p.config.Microphone = true
	must45(t, p.open(SessionOptions{}))
	p.wait()
	p.app.Displays([]Display{builtIn, wide})
	p.app.PickDisplay("B")
	p.app.Menu(Start)
	p.wait()
	if v, _ := p.edge.view(); v.Recording {
		t.Fatalf("a first start's microphone check shown as recording: %+v", v)
	}
	p.app.Menu(Stop)
	p.wait()
	ends := p.notes("end")
	if len(ends) != 1 || !strings.Contains(ends[0].Text, "Preflight was cancelled before capture started.") {
		t.Fatalf("first capture's cancelled preflight: %+v", ends)
	}
}

// A driver that halts on a fault while preparing a replacement will never
// start it, so the menu stops showing the recording, as when nothing is
// recording, and Stop doesn't bring it back.
func TestHaltDuringARestartStopsShowingTheRecording(t *testing.T) {
	for _, microphone := range []bool{false, true} {
		var armed atomic.Bool
		p, _ := open61(t, microphone, SessionOptions{Boundary: func(point string) error {
			if armed.Load() && point == "before-capture-start" {
				return errors.New("injected fault")
			}
			return nil
		}})
		armed.Store(true)
		p.app.Event(Failed, "stream ended unexpectedly")
		if microphone {
			p.app.Event(MicrophoneAllowed, "")
		}
		_ = wait49(p.d) // the driver has halted, so this returns its fault
		if p.d.failed() == nil {
			t.Fatalf("microphone %v: the injected fault didn't halt the driver", microphone)
		}
		if v, _ := p.edge.view(); v.Recording {
			t.Fatalf("microphone %v: a halted restart is shown as recording: %+v", microphone, v)
		}
		p.app.Menu(Stop)
		if v, _ := p.edge.view(); v.Recording {
			t.Fatalf("microphone %v: after Stop, a halted restart is shown as recording: %+v", microphone, v)
		}
	}
}

// A stop from macOS after a restart still says what was saved, though the
// reason opens with an earlier capture's words.
func TestStopFromMacOSAfterARestartSaysWhatWasSaved(t *testing.T) {
	p, id := open61(t, false, SessionOptions{})
	p.time(epoch49.Add(5 * time.Second))
	restart58(t, p, Finished, "the disk was slow")
	resume61(p, false, epoch49.Add(6*time.Second), epoch49.Add(7*time.Second))
	p.wait()
	p.app.Event(PersonStopped, "")
	p.app.Event(Finished, "")
	p.wait()
	n := p.endNotice(id)
	if n.Result.Outcome != session.Handed || !strings.HasPrefix(n.Text, "Not all of it was written: the disk was slow") || !strings.Contains(n.Text, "sharing was stopped from macOS") || !strings.Contains(n.Text, "What was recorded is saved: 2 pieces") {
		t.Fatalf("end after a restart and a stop from macOS: %q", n.Text)
	}
	plain61(t, n.Text)
}
