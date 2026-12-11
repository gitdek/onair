package recorder

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

func TestRelaunchUsesSavedMicrophoneConfiguration(t *testing.T) {
	for _, microphone := range []bool{false, true} {
		p := new65(t)
		p.cfg.Microphone = microphone
		old, dir := p.seed(epoch65.Add(time.Second))
		saved := p.cfg
		p.cfg.Microphone = !microphone
		p.time(epoch65.Add(time.Minute))
		must65(t, p.open(SessionOptions{}, true))
		p.wait()
		p.e.mu.Lock()
		asks, on, open := p.e.asks, p.e.on, p.e.choices.Open
		p.e.mu.Unlock()
		if !on || open || asks != map[bool]int{false: 0, true: 1}[microphone] {
			t.Fatal("recovery did not use the saved permission configuration or lock selection")
		}
		if microphone {
			if len(p.e.list(session.StartMode)) != 0 {
				t.Fatal("capture started before its saved microphone request was answered")
			}
			p.app.Event(MicrophoneAllowed, "")
		}
		calls := p.e.list(session.StartMode)
		if len(calls) != 1 || calls[0].Config != saved || p.d.Snapshot().Directories[old.ID] != dir {
			t.Fatal("relaunch used future configuration or changed the recording directory")
		}
		p.app.Event(Started, "")
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		p.wait()
		if len(movies65(t, p.out)) != 1 {
			t.Fatal("saved microphone configuration did not finish one recording")
		}
	}
}

func TestAppStopWhileRecoveryReadsDisk(t *testing.T) {
	p := new65(t)
	p.seed(epoch65.Add(time.Second))
	p.time(epoch65.Add(time.Minute))
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	must65(t, p.open(SessionOptions{FreeSpace: func(string) (int64, error) {
		close(entered)
		<-release
		return line65, nil
	}}, true))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery did not read disk")
	}
	p.e.mu.Lock()
	on, open := p.e.on, p.e.choices.Open
	p.e.mu.Unlock()
	if !on || open {
		t.Fatal("pending recovery was not visible with selection locked")
	}
	done := make(chan struct{})
	go func() { p.app.Menu(Stop); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("App Stop waited for the disk query")
	}
	unblock()
	p.wait()
	if len(p.e.list(session.StartMode))+len(p.e.list(session.StopMode)) != 0 || len(movies65(t, p.out)) != 1 {
		t.Fatal("late disk reply escaped Stop or lost saved media")
	}
	p.e.mu.Lock()
	on, open = p.e.on, p.e.choices.Open
	p.e.mu.Unlock()
	if on || !open {
		t.Fatal("completed recovery kept the menu recording or selection locked")
	}
}

func TestRelaunchRejectsFaultyPiecesAndUnknownEndpoint(t *testing.T) {
	for _, scenario := range []string{"fault", "endpoint", "final"} {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		path := filepath.Join(dir, "pieces.json")
		k := load65[pieceDisk45](t, path)
		switch scenario {
		case "fault":
			k.Core.Meta.CaptureFault = true
			k.StopReason = "saved writer fault"
		case "endpoint":
			cl := k.Closures[1]
			cl.EndTicks, cl.EndTimescale = 0, 0
			k.Closures[1] = cl
		case "final":
			k.Core.Meta.Capture = "final"
		}
		json65(t, path, k)
		p.time(epoch65.Add(time.Minute))
		var reads atomic.Int32
		must65(t, p.open(SessionOptions{FreeSpace: func(string) (int64, error) {
			reads.Add(1)
			return line65, nil
		}}, false))
		p.closed(old.ID)
		if reads.Load() != 0 || !strings.Contains(p.end(old.ID).Text, "could not continue") {
			t.Fatal("ineligible pieces read disk or lost their continuation explanation")
		}
		quiet65(t, p)
	}
}

func TestRelaunchContinuesBesideLegacyImport(t *testing.T) {
	p := new65(t)
	old, dir := p.seed(epoch65.Add(time.Second))
	legacy, want := legacy49(t, p.root, "2026-12-09 10.00.00", 1)
	p.time(epoch65.Add(time.Minute))
	must65(t, p.open(SessionOptions{}, true))
	p.wait()
	if len(p.e.list(session.StartMode)) != 1 || p.token().ID != old.ID || p.d.Snapshot().Directories[old.ID] != dir {
		t.Fatal("legacy import prevented eligible recovery or changed its owner")
	}
	if len(movies65(t, p.out)) != 0 {
		t.Fatal("legacy import overlapped an active session")
	}
	p.finish(p.token())
	if len(movies65(t, p.out)) != 2 || p.saved().NextID != 3 || len(p.notes("end")) != 2 {
		t.Fatal("legacy import did not finish once after resumed capture closed")
	}
	if got := read65(t, filepath.Join(legacy.Dir, "piece-000001.mp4")); string(got) != string(want) {
		t.Fatal("deferred legacy import changed its original piece")
	}
}
