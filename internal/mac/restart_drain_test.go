//go:build darwin

package mac

import (
	"sync"
	"testing"
	"time"
)

type drainHandler struct {
	mu      sync.Mutex
	pieces  int
	events  []int
	entered chan struct{}
	release chan struct{}
	ended   chan struct{}
}

func (h *drainHandler) Segment(_ bool, _ []byte) {
	h.mu.Lock()
	h.pieces++
	h.mu.Unlock()
	if h.entered != nil {
		h.entered <- struct{}{}
		<-h.release
	}
}
func (h *drainHandler) Event(code int, _ string) {
	h.mu.Lock()
	h.events = append(h.events, code)
	h.mu.Unlock()
	h.ended <- struct{}{}
}
func (*drainHandler) Menu(int)           {}
func (*drainHandler) Displays([]Display) {}
func (*drainHandler) Pick(string)        {}
func (*drainHandler) Area(string, Area)  {}
func (*drainHandler) Window(string)      {}
func (*drainHandler) Folder(string)      {}
func (*drainHandler) Heard(Said)         {}
func (*drainHandler) Live(int, string)   {}

func drainWait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("native callback did not drain")
	}
}

func TestWriterDrainsAcceptedMediaAndSealsLateDelegates(t *testing.T) {
	h := &drainHandler{entered: make(chan struct{}, 4), release: make(chan struct{}), ended: make(chan struct{}, 8)}
	Handle(h)
	defer Handle(nil)
	w := testWriterNew()
	defer testNativeRelease(w)
	var once sync.Once
	release := func() { once.Do(func() { close(h.release) }) }
	defer release()
	pieceDone := make(chan struct{})
	go func() { testWriterPiece(w); close(pieceDone) }()
	drainWait(t, h.entered)
	finishDone := make(chan struct{})
	go func() { testWriterFinish(w); close(finishDone) }()
	select {
	case <-h.ended:
		t.Fatal("writer finished while its accepted media still belonged to Go")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	drainWait(t, pieceDone)
	drainWait(t, finishDone)
	drainWait(t, h.ended)
	testWriterPiece(w)
	testWriterFinish(w)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pieces != 1 || len(h.events) != 1 || h.events[0] != Finished {
		t.Fatalf("late delegate or repeated finish escaped the seal: %d pieces, %v", h.pieces, h.events)
	}
}

func TestCaptureSealsLateStartupTimerAndTerminalCallbacks(t *testing.T) {
	for _, code := range []int{Finished, Failed, MicrophoneFailed, TargetGone} {
		h := &drainHandler{ended: make(chan struct{}, 16)}
		Handle(h)
		c := testCaptureNew(code)
		drainWait(t, h.ended)
		sealed := testCaptureLate(c)
		testNativeRelease(c)
		Handle(nil)
		h.mu.Lock()
		if !sealed || h.pieces != 0 || len(h.events) != 1 || h.events[0] != code {
			t.Errorf("capture %d leaked after drain: sealed %v, pieces %d, events %v", code, sealed, h.pieces, h.events)
		}
		h.mu.Unlock()
	}
}
