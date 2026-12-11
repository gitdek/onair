package recorder

import (
	"reflect"
	"sync"
	"testing"
	"time"
)

type pendingHaltEdge struct {
	*edge49
	entered, release chan struct{}
	mu               sync.Mutex
	calls            []string
	running          bool
	quitWhileRunning bool
	started, stopped func()
}

func (e *pendingHaltEdge) Start(c Config) {
	close(e.entered)
	<-e.release
	e.mu.Lock()
	e.calls = append(e.calls, "start")
	e.running = true
	e.mu.Unlock()
	e.edge49.Start(c)
	if e.started != nil {
		e.started()
	}
}

func (e *pendingHaltEdge) Stop() {
	e.mu.Lock()
	e.calls = append(e.calls, "stop")
	e.running = false
	e.mu.Unlock()
	e.edge49.Stop()
	if e.stopped != nil {
		e.stopped()
	}
}

func (e *pendingHaltEdge) Quit() {
	e.mu.Lock()
	e.calls = append(e.calls, "quit")
	e.quitWhileRunning = e.running
	e.mu.Unlock()
	e.edge49.Quit()
}

func (e *pendingHaltEdge) check(t *testing.T, want []string) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if !reflect.DeepEqual(e.calls, want) || e.running || e.quitWhileRunning {
		t.Fatalf("edge calls=%v, want %v; running=%v, quit while running=%v", e.calls, want, e.running, e.quitWhileRunning)
	}
}

func awaitHaltDispatch(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestHaltedStopOrdersPendingCaptureDispatch(t *testing.T) {
	for _, action := range []Action{Stop, Quit} {
		t.Run(map[Action]string{Stop: "Stop", Quit: "Quit"}[action], func(t *testing.T) {
			f := newFault64("pieces/1/before-prepare-join")
			finishing, fail := make(chan struct{}), make(chan struct{})
			var onceFail sync.Once
			unfail := func() { onceFail.Do(func() { close(fail) }) }
			defer unfail()
			p, _, _, _ := live64(t, SessionOptions{Boundary: f.boundary, Finish: func(_ int, run func() error) error {
				close(finishing)
				<-fail
				f.armed.Store(true)
				return run()
			}})
			p.app.Menu(Stop)
			p.app.Event(Finished, "")
			awaitHaltDispatch(t, finishing, "the first recording's finish")

			// Hold the newer Start before its effect reaches capture. Stop must
			// not overtake it, even though App already claimed it as outstanding.
			e := &pendingHaltEdge{edge49: p.edge, entered: make(chan struct{}), release: make(chan struct{})}
			var onceStart sync.Once
			unblock := func() { onceStart.Do(func() { close(e.release) }) }
			defer unblock()
			p.app.mu.Lock()
			p.app.edge = e
			p.app.mu.Unlock()
			p.time(epoch49.Add(5 * time.Second))
			p.app.Menu(Start)
			started := make(chan struct{})
			go func() {
				p.app.Event(MicrophoneAllowed, "")
				close(started)
			}()
			awaitHaltDispatch(t, e.entered, "the newer Start dispatch")
			unfail()
			_ = waitHalt64(t, p)
			faultView64(t, p, f.err.Error())
			canStop64(t, p)
			prompt49(t, "emergency action during Start dispatch", func() { p.app.Menu(action) })
			p.app.Menu(Stop)
			p.app.Menu(Quit)
			p.app.Menu(Quit)
			if !saved45(t, p.root).Records[2].Stopped {
				t.Fatal("the pending capture lost its durable Stop")
			}
			e.check(t, nil)
			unblock()
			awaitHaltDispatch(t, started, "Start followed by emergency Stop and Quit")
			e.check(t, []string{"start", "stop", "quit"})
			quietHalt64(t, p, f, f.err.Error())
			p.app.Menu(Stop)
			p.app.Menu(Quit)
			e.check(t, []string{"start", "stop", "quit"})
		})
	}
}

func TestCaptureDispatchAllowsSynchronousRepliesAfterStartupStop(t *testing.T) {
	p := new49(t)
	must45(t, p.open(SessionOptions{}))
	p.wait()
	e := &pendingHaltEdge{
		edge49:  p.edge,
		entered: make(chan struct{}),
		release: make(chan struct{}),
		started: func() { p.app.Event(Started, "") },
		stopped: func() { p.app.Event(Finished, "") },
	}
	var once sync.Once
	unblock := func() { once.Do(func() { close(e.release) }) }
	defer unblock()
	p.app.mu.Lock()
	p.app.edge = e
	p.app.mu.Unlock()
	started := make(chan struct{})
	go func() {
		p.app.Menu(Start)
		close(started)
	}()
	awaitHaltDispatch(t, e.entered, "Start dispatch")
	p.app.Menu(Stop)
	unblock()
	awaitHaltDispatch(t, started, "synchronous Started and Finished replies")
	p.wait()
	p.app.Menu(Quit)
	p.wait()
	e.check(t, []string{"start", "stop", "quit"})
	if !p.endNotice(1).Result.Empty {
		t.Fatal("startup Stop did not finish its empty recording")
	}
}
