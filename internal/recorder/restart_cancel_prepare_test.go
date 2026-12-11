package recorder

import (
	"errors"
	"strings"
	"testing"

	"github.com/gitdek/onair/core/session/session"
)

// Stop can be saved between App receiving a preparation failure and the
// driver's fallback call. That capture is already dead; no more reply follows.
func TestStoppedPreparationCannotWaitForAnotherEdgeReply(t *testing.T) {
	for _, quit := range []bool{false, true} {
		p := new45(t)
		p.open()
		id, token, _ := p.start()
		before := len(p.calls())
		if quit {
			must45(t, p.d.Quit())
		} else {
			must45(t, p.d.Stop(id, ""))
		}
		// Use the real driver behind the independent adapter for this private
		// preparation seam, just as App does after receiving MicrophoneFailed.
		d := p.d.value.Interface().(*SessionDriver)
		err := d.configure(SessionToken(token), Config{}, "microphone preparation failed", true)
		if !errors.Is(err, errDiskCaptureClosed) {
			t.Fatalf("cancelled dead preparation was not closed: %v", err)
		}
		p.wait()
		if len(p.calls()) != before || !p.endNotice(id).Result.Empty || p.endNotice(id).Result.Outcome != session.Kept {
			t.Fatal("cancelled dead preparation requested capture or lost its single empty end")
		}
	}
}

func TestWindowClosureCancelsReplacementPreflight(t *testing.T) {
	p := new49(t)
	p.config.Microphone = true
	must45(t, p.open(SessionOptions{}))
	p.wait()
	p.app.WindowPicked("call window")
	id, _ := p.start()
	p.feed(1)
	p.app.Event(Failed, "interrupted window capture")
	p.app.Event(WindowClosed, "")
	p.wait()
	if starts, _, _, _ := p.edge.counts(); starts != 1 {
		t.Fatal("window closure dispatched a replacement from preflight")
	}
	if n := p.endNotice(id); n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "window being recorded closed") {
		t.Fatalf("window closure lost its permanent end: %+v", n)
	}
	p.app.Event(MicrophoneAllowed, "")
	if starts, _, _, _ := p.edge.counts(); starts != 1 {
		t.Fatal("late permission reply replaced a closed window")
	}
}
