package recorder

import (
	"strings"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

// open61 starts a recording of a display, with one closed piece.
func open61(t *testing.T, microphone bool) (*rig49, int) {
	t.Helper()
	p := new49(t)
	p.config.Microphone = microphone
	must45(t, p.open(SessionOptions{}))
	p.wait()
	p.app.Displays([]Display{builtIn, wide})
	p.app.PickDisplay("B")
	id, _ := p.start()
	p.feed(1)
	p.wait()
	return p, id
}

// A person who stops sharing from macOS's own controls has stopped the
// recording: it ends and is handed over, and capture doesn't restart.
func TestPersonStopFromMacOSEndsTheRecording(t *testing.T) {
	p, id := open61(t, false)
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
// counting from the recording's start. The end words say capture restarted,
// not that the recording stopped by itself.
func TestRestartGoesOnShowingTheRecording(t *testing.T) {
	for _, microphone := range []bool{false, true} {
		p, id := open61(t, microphone)
		p.time(epoch49.Add(5 * time.Second))
		restart58(t, p, Failed, "stream ended unexpectedly")
		v, choices := p.edge.view()
		if !v.Recording || !strings.Contains(v.Note, "Restarting") || choices.Open {
			t.Fatalf("microphone %v: restart shown as %+v, want recording, restarting and selection locked", microphone, v)
		}
		resumeMedia58(t, p, epoch49.Add(6*time.Second), epoch49.Add(7*time.Second), "replacement")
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
		if n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "Capture stopped by itself: stream ended unexpectedly.") || !strings.Contains(n.Text, "Capture restarted.") || strings.Contains(n.Text, "Recording stopped by itself") {
			t.Fatalf("microphone %v: restarted recording's end words: %q", microphone, n.Text)
		}
	}
}

// A Stop that lands while a replacement asks for the microphone ends the
// recording, and says so: it isn't a cancelled preflight of a recording
// that recorded nothing.
func TestStopDuringARestartSaysSo(t *testing.T) {
	p, id := open61(t, true)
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
