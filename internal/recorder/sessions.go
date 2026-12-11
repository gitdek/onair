package recorder

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

const sessionCapacity = 65536
const sessionRetries = 3

// SessionToken belongs to one capture request, including the launch that made
// it. The host must kill old capture before opening another driver on its spool.
type SessionToken struct {
	ID      int
	Launch  uint64
	Attempt int
}

// CaptureIntent is saved before pieces or the capture edge sees this request.
// Version-1 sessions and imports have explicitly unknown time and target.
type CaptureIntent struct {
	Token       SessionToken
	RequestedAt time.Time
	Selection   Config
	TargetKnown bool
}

type SessionNotice struct {
	ID         int
	Kind       string
	Result     session.Result
	Text, Path string
	Gaps       map[int]int
}

// SessionOptions supplies the edges of the independent session driver. Ready
// answers Preflight; Report and Segment answer Capture. A nil Preflight starts
// capture directly. Display must return nil only after actually showing words.
// Finish wraps the real pieces operation, and Boundary errors stop all dispatch
// until a fresh open. Legacy is an explicit import boundary, not an adoption.
type SessionOptions struct {
	Now       func() time.Time
	Folder    func() string
	Capture   func(SessionToken, int, Config)
	Preflight func(SessionToken, Config)
	Display   func(SessionNotice) error
	Quit      func()
	Legacy    func(string) error
	Pieces    func(int, string) spool.PiecesOptions
	Finish    func(int, func() error) error
	Boundary  func(string) error
	FreeSpace func(string) (int64, error)
}

type SessionSnapshot struct {
	Core           session.Session
	NextID         int
	Directories    map[int]string
	Selections     map[int]Config
	Reasons        map[int]string
	Ends           map[int]SessionNotice
	CaptureIntents map[int]CaptureIntent
}

// SessionDriver persists the session core's decisions before dispatching them.
// App's existing event path is independent and is not changed by OpenSessions.
// mu protects control and whole-record saves, never media work or edge calls.
// Each pieces handle serializes its media; the worker alone drives finishing.
type SessionDriver struct {
	mu   sync.Mutex
	root string

	integrated bool
	progress   func(int, string) error
	target     func(Target) string
	launchedAt time.Time
	recovering int

	opts SessionOptions
	core *session.Session
	kept sessionRecord

	handles  map[string]*sessionPieces
	jobs     []sessionJob
	jobDir   string
	legacy   []string
	opening  []*sessionPieces
	adopting []*sessionPieces
	working  bool
	done     chan struct{}

	preflight     bool
	preflightSent bool
	captureReady  bool
	captureSent   bool
	stopSent      bool
	draining      SessionToken
	disk          *diskGuard
	startCheck    uint64
	quitting      bool
	quitSent      bool

	// Fault callbacks from control and pieces share a latch. Once one fails,
	// even the other worker may not expose a subsequent boundary or effect.
	faultMu  sync.Mutex
	halt     error
	onHalt   func()
	haltDone chan struct{}
}

type sessionPieces struct {
	mu           sync.Mutex
	id           int
	dir          string
	name         string
	caller       *spool.PiecesCaller
	creating     bool
	saving       bool   // accessed only while this handle is held
	delivered    bool   // protected by the driver's mu
	phase        string // protected by the driver's mu
	retryable    bool   // protected by the driver's mu
	handoverOnly bool
	importing    bool
}

type sessionJob struct {
	h     *sessionPieces
	retry bool
}

// OpenSessions reads every outer, pieces and delivery record before dispatch.
// Eligible interrupted capture continues in its original directory. Recovery
// and finishing run asynchronously, including on the initial launch.
func (a *App) OpenSessions(opts SessionOptions) (*SessionDriver, error) {
	return a.openSessions(opts, false)
}

func (a *App) openSessions(opts SessionOptions, integrated bool) (*SessionDriver, error) {
	a.mu.Lock()
	root, edge, now := a.spool, a.edge, a.now
	if opts.FreeSpace == nil {
		opts.FreeSpace = a.freeSpace
	}
	a.mu.Unlock()
	if opts.Now == nil {
		opts.Now = now
		if opts.Now == nil {
			opts.Now = time.Now
		}
	}
	if opts.Folder == nil {
		opts.Folder = func() string {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.destination()
		}
	}
	if opts.Capture == nil && edge != nil {
		opts.Capture = func(_ SessionToken, mode int, c Config) {
			if mode == session.StartMode {
				edge.Start(c)
			} else if mode == session.StopMode {
				edge.Stop()
			}
		}
	}
	d := &SessionDriver{integrated: integrated, root: root, opts: opts, core: session.New(sessionCapacity, sessionRetries), handles: make(map[string]*sessionPieces)}
	d.target = a.recoveryTarget
	if d.opts.Display == nil {
		d.opts.Display = func(n SessionNotice) error {
			if edge == nil {
				return errors.New("no session display was supplied")
			}
			s := d.Snapshot()
			edge.Show(s.Core.Control.Capture.Mode != session.NoMode, n.Path, n.Text)
			return nil
		}
	}
	if d.opts.Quit == nil && edge != nil {
		d.opts.Quit = edge.Quit
	}
	if err := d.restore(); err != nil {
		return nil, err
	}
	if !integrated {
		d.mu.Lock()
		d.kickLocked()
		d.mu.Unlock()
	}
	return d, nil
}

// Snapshot owns its maps and both full-capacity core arrays.
func (d *SessionDriver) Snapshot() SessionSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := *d.core
	b.Records = append([]session.Record(nil), b.Records...)
	b.Queue = append([]int(nil), b.Queue...)
	ends := make(map[int]SessionNotice, len(d.kept.Ends))
	for id, n := range d.kept.Ends {
		ends[id] = copySessionNotice(n)
	}
	return SessionSnapshot{Core: b, NextID: d.kept.NextID,
		Directories: maps.Clone(d.kept.Directories), Selections: maps.Clone(d.kept.Selections),
		Reasons: maps.Clone(d.kept.Reasons), Ends: ends, CaptureIntents: maps.Clone(d.kept.CaptureIntents)}
}

func copySessionNotice(n SessionNotice) SessionNotice {
	n.Gaps = maps.Clone(n.Gaps)
	return n
}

// Wait drains eligible background work. Capture and preflight replies, and
// dormant failures awaiting a retry trigger, are not work it waits for.
func (d *SessionDriver) Wait(ctx context.Context) error {
	for {
		d.mu.Lock()
		working, done := d.working, d.done
		d.mu.Unlock()
		if !working {
			return d.waitHalt(ctx)
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (d *SessionDriver) failed() error {
	d.faultMu.Lock()
	defer d.faultMu.Unlock()
	return d.halt
}

func (d *SessionDriver) fail(err error) error {
	d.faultMu.Lock()
	defer d.faultMu.Unlock()
	if d.halt == nil && err != nil {
		d.halt = err
		d.notifyHalt()
	}
	return d.halt
}

func (d *SessionDriver) at(point string) error {
	d.faultMu.Lock()
	defer d.faultMu.Unlock()
	if d.halt == nil && d.opts.Boundary != nil {
		d.halt = d.opts.Boundary(point)
		if d.halt != nil {
			d.notifyHalt()
		}
	}
	return d.halt
}

func (d *SessionDriver) effect(name string, run func() error) error {
	if err := d.at("before-" + name); err != nil {
		return err
	}
	if err := run(); err != nil {
		return d.fail(err)
	}
	return d.at("after-" + name)
}

func (d *SessionDriver) display(n SessionNotice) error {
	return d.effect("display", func() error { return d.opts.Display(copySessionNotice(n)) })
}
