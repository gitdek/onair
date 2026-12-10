package spool

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
)

const (
	pieceCapacity = 21600
	pieceLimit    = 3
)

// PiecesOptions substitutes disk operations, the clock and interruption points.
// Nil fields use the real disk and time.Now. Boundary errors stop this handle;
// only a fresh LoadPieces may reconcile it and resume effects.
type PiecesOptions struct {
	Now         func() time.Time
	Stage       StageOptions
	Boundary    func(string) error
	RemovePiece func(string) error
}

// PiecesSnapshot is a detached copy of the saved bookkeeping. Durations and
// gaps are milliseconds. StopReason asks the host to stop capture; only the
// host's FinishCapture declares it final. Stopped denotes unresolved delivery
// I/O, as distinct from the core's explicit HandoverFailed outcome.
type PiecesSnapshot struct {
	Core         pieces.Recording
	JoinedName   string
	Detail       string
	StopReason   string
	Stopped      bool
	Captures     []CaptureRecord
	Closures     map[int]PieceClosure
	LastClosedAt time.Time
}

// PiecesCaller carries out the pieces core's requests for one supplied
// recording. Calls on a handle are serialized; other recordings never wait
// for its disk work. The host owns the handle, capture and launch scheduling.
type PiecesCaller struct {
	mu    sync.Mutex
	r     *Recording
	stage *Stager
	opts  PiecesOptions
	kept  piecesRecord
	halt  error
}

func newPiecesCaller(r *Recording, opts PiecesOptions) *PiecesCaller {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RemovePiece == nil {
		opts.RemovePiece = os.Remove
	}
	owned := &Recording{Dir: r.Dir}
	return &PiecesCaller{r: owned, stage: owned.Staging(opts.Stage), opts: opts}
}

// Snapshot includes unused slots, which are omitted only in the disk record.
func (c *PiecesCaller) Snapshot() PiecesSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.kept.Core
	b.Pieces = append([]pieces.Piece(nil), b.Pieces...)
	return PiecesSnapshot{Core: b, JoinedName: c.kept.JoinedName,
		Detail: c.kept.Detail, StopReason: c.kept.StopReason, Stopped: c.kept.Stopped,
		Captures: copyCaptures(c.kept.Captures), Closures: maps.Clone(c.kept.Closures), LastClosedAt: c.kept.LastClosedAt}
}

// PutPiece accepts media without its opening segment. The duration is inspected
// before any write; unreadable timing falls back to 4000 ms. Readability is the
// join's concern, so even damaged media is kept as a closed piece.
func (c *PiecesCaller) PutPiece(media []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	at := c.opts.Now()
	b := &c.kept.Core
	if b.Meta.Phase != "Capture" || b.Meta.Capture != "active" || b.Meta.CaptureFault || b.Meta.NextNumber > pieceCapacity {
		return c.refused("accept another piece")
	}
	if len(c.kept.Captures) == 0 {
		if err := c.legacyCapture(); err != nil {
			return err
		}
		if err := c.save(); err != nil {
			return err
		}
	}
	a := c.kept.Captures[len(c.kept.Captures)-1]
	if len(a.Opening) == 0 || b.Meta.NextNumber != a.LastPiece+1 {
		return c.refused("write without a resolved capture or reuse closed evidence")
	}
	if err := c.keepFirstOpening(); err != nil {
		return err
	}
	if err := c.discardEvidence(); err != nil {
		return err
	}
	closure, duration := c.closure(a.Opening, media, at)
	c.kept.Pending = &pendingClosure{Number: b.Meta.NextNumber, Closure: closure}
	if err := c.changed(b.AcceptPiece(duration)); err != nil {
		return err
	}
	n := b.Meta.Open
	err := c.effect("write-piece", func() error { return c.stage.writeCapturePiece(n, a.Opening, bytes.NewReader(media)) })
	if c.halt != nil {
		return c.halt
	}
	if err != nil {
		return c.writeFailed(n, err)
	}
	if err := c.changed(b.ReportPieceFlushed(true)); err != nil {
		return err
	}
	err = c.effect("publish-piece", func() error { return c.stage.PublishPiece(n) })
	if c.halt != nil {
		return c.halt
	}
	if err != nil {
		named, statErr := publishedOutput(filepath.Join(c.r.Dir, pieceName(n)))
		if statErr != nil {
			return c.uncertain(errors.Join(err, statErr))
		}
		if !named {
			return c.writeFailed(n, err)
		}
		// The link took effect. Saving its report also flushes the directory,
		// completing the flush that publication could not finish.
	}
	if !b.ReportPieceNamed(true) {
		return c.refused("report a named piece")
	}
	c.commitClosure()
	if b.Meta.NextNumber > pieceCapacity {
		c.kept.StopReason = "the recording has reached its piece capacity"
	}
	if err := c.save(); err != nil {
		return err
	}
	// The piece is kept, and its report is durable. If letting go of its
	// hidden evidence fails, the next PutPiece or Run lets go of what is
	// left, so only an interruption makes this call fail: a host told it
	// failed would send the piece again, and the join would hold it twice.
	if err := c.effect("discard-piece", func() error { return c.stage.DiscardPiece(n) }); err != nil && c.halt != nil {
		return err
	}
	if c.kept.StopReason != "" {
		return errors.New(c.kept.StopReason)
	}
	return nil
}

func (c *PiecesCaller) writeFailed(n int, err error) error {
	err = fmt.Errorf("piece %d in %s: %w", n, c.r.Dir, err)
	c.kept.Detail = err.Error()
	c.kept.StopReason = "a piece could not be written"
	if saveErr := c.changed(c.kept.Core.ReportWriteFailure(false)); saveErr != nil {
		return saveErr
	}
	return err
}

// CaptureEnded pauses capture without declaring that no further pieces can come.
func (c *PiecesCaller) CaptureEnded() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	return c.changed(c.kept.Core.CaptureEnded())
}

// CarryOn resumes a paused, unfaulted capture after recovery has settled its
// open piece. It cannot restart a final capture or extend its capacity.
func (c *PiecesCaller) CarryOn() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	m := c.kept.Core.Meta
	if m.NextNumber > pieceCapacity || m.Phase != "Capture" || m.Capture != "paused" || m.CaptureFault || c.kept.Pending != nil {
		return c.refused("carry on capture")
	}
	if len(c.kept.Captures) != 0 && m.NextNumber != c.kept.Captures[len(c.kept.Captures)-1].LastPiece+1 {
		return c.refused("reuse closed capture evidence")
	}
	if err := c.discardEvidence(); err != nil {
		return err
	}
	return c.changed(c.kept.Core.CarryOn())
}

// FinishCapture saves the host's irrevocable end of capture. Run settles any
// remnant before finalizing, and an empty recording never joins or hands over.
func (c *PiecesCaller) FinishCapture() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	if c.kept.Core.Meta.Capture == "final" {
		return nil
	}
	return c.changed(c.kept.Core.FinishCapture())
}

// AskRetry keeps an explicit request. Run consumes it through ScheduleRetry;
// neither call changes the filename or cumulative interruption count.
func (c *PiecesCaller) AskRetry() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	return c.changed(c.kept.Core.AskRetry())
}

func (c *PiecesCaller) changed(ok bool) error {
	if !ok {
		return c.refused("advance the pieces record")
	}
	return c.save()
}

func (c *PiecesCaller) refused(what string) error {
	return fmt.Errorf("cannot %s in %s (%s): %s", what, c.r.Dir, c.kept.Core.Meta.Phase, c.kept.StopReason)
}

func (c *PiecesCaller) at(point string) error {
	if c.halt != nil {
		return c.halt
	}
	if c.opts.Boundary != nil {
		c.halt = c.opts.Boundary(point)
	}
	return c.halt
}

func (c *PiecesCaller) effect(name string, run func() error) error {
	if err := c.at("before-" + name); err != nil {
		return err
	}
	err := run()
	if cut := c.at("after-" + name); cut != nil {
		return cut
	}
	return err
}

func (c *PiecesCaller) keepError(err error) error {
	if c.halt != nil {
		return c.halt
	}
	c.kept.Detail = err.Error()
	if saveErr := c.save(); saveErr != nil {
		return saveErr
	}
	return err
}

// An unreadable publication result cannot truthfully be reported as refusal.
// Keep the request and its evidence for a fresh load instead.
func (c *PiecesCaller) uncertain(err error) error {
	err = c.keepError(err)
	c.halt = err
	return err
}
