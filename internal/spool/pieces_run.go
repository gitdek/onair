package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gitdek/onair/internal/delivery"
)

// Run drains eligible work. Failed joins and hand-overs wait for AskRetry or
// LoadPieces; a stopped delivery retains its outstanding request. A paused
// capture is never finalized just because Run was called at launch. A new
// hand-over, or a retry of a failed one, goes to folder; an attempt that has
// asked anything of its own folder keeps to it.
func (c *PiecesCaller) Run(folder string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	if err := c.keepFirstOpening(); err != nil {
		return err
	}
	if err := c.discardEvidence(); err != nil {
		return err
	}
	maintained := false
	b := &c.kept.Core
	for {
		var err error
		switch b.Meta.Phase {
		case "Capture":
			if b.Meta.Capture != "final" {
				return nil
			}
			err = c.changed(b.FinalizeCapture())
		case "DiscardPiece":
			err = c.effect("discard-piece", func() error { return c.stage.DiscardPiece(b.Meta.Open) })
			if err != nil {
				return c.keepError(err)
			}
			c.kept.Pending = nil
			err = c.changed(b.ReportRemnantDiscarded(true))
		case "JoinReady":
			err = c.changed(b.RequestJoin())
		case "Join":
			err = c.prepareJoin()
		case "PublishJoin":
			err = c.publishJoin()
		case "DiscardJoinRetry", "DiscardJoinFailed":
			err = c.effect("discard-join", func() error { return c.stage.DiscardJoin(c.joinedPath()) })
			if err != nil {
				return c.keepError(err)
			}
			err = c.changed(b.ReportPartialJoinDiscarded(true))
		case "JoinFailed", "HandoverFailed":
			if !b.Meta.RetryPending {
				return fmt.Errorf("%s in %s: %s", b.Meta.Error, b.Meta.ErrorAt, c.kept.Detail)
			}
			err = c.changed(b.ScheduleRetry())
		case "HandoverReady":
			err = c.changed(b.RequestHandover())
		case "Handover":
			err = c.handover(folder)
		case "Retained":
			if !maintained {
				if err := c.maintainDelivery(folder); err != nil {
					return err
				}
				maintained = true
			}
			if !b.Meta.RetentionElapsed {
				origin, err := c.deliveryRecord()
				if err != nil {
					return c.keepError(err)
				}
				if origin.HandedOver.IsZero() || c.opts.Now().Sub(origin.HandedOver) < delivery.Keep {
					return nil
				}
				if err := c.changed(b.ReportThreeDaysElapsed()); err != nil {
					return err
				}
			}
			err = c.changed(b.RequestRemoval())
		case "Remove":
			err = c.removePieces()
		case "Done":
			if !maintained {
				return c.maintainDelivery(folder)
			}
			return nil
		case "Empty":
			return nil
		default:
			return c.refused("run a pieces request")
		}
		if err != nil {
			return err
		}
	}
}

func (c *PiecesCaller) prepareJoin() error {
	b := &c.kept.Core
	inventory := make([]int, b.Meta.JoinCount)
	for i := range inventory {
		inventory[i] = i + 1
	}
	var captures []Capture
	for _, a := range c.kept.Captures {
		if a.LastPiece >= a.FirstPiece {
			captures = append(captures, Capture{FirstPiece: a.FirstPiece, Opening: a.Opening,
				OffsetTicks: a.OffsetTicks, OffsetTimescale: a.OffsetTimescale})
		}
	}
	var report CaptureJoinPreparation
	err := c.effect("prepare-join", func() error {
		var err error
		report, err = c.stage.PrepareCaptureJoin(c.joinedPath(), inventory, captures)
		return err
	})
	if c.halt != nil {
		return c.halt
	}
	if err != nil {
		reason := "join failed"
		if len(inventory) > 0 && len(report.Omitted) == len(inventory) {
			reason = "none readable"
		}
		return c.joinFailed(reason, err)
	}
	missing := make([]bool, pieceCapacity)
	for _, n := range report.Omitted {
		missing[n-1] = true
	}
	// ReportJoinPrepared uses the saved durations, not a reinspection of media
	// that may since have been damaged. Its manifest is durable before naming.
	return c.changed(b.ReportJoinPrepared(missing, true))
}

func (c *PiecesCaller) publishJoin() error {
	err := c.effect("publish-join", func() error { return c.stage.PublishJoin(c.joinedPath()) })
	if c.halt != nil {
		return c.halt
	}
	if err != nil {
		named, statErr := publishedOutput(c.joinedPath())
		if statErr != nil {
			return c.uncertain(errors.Join(err, statErr))
		}
		if !named {
			return c.joinFailed("join failed", err)
		}
	}
	if err := c.changed(c.kept.Core.ReportJoinNamed(true)); err != nil {
		return err
	}
	return c.discardNamedJoin()
}

func (c *PiecesCaller) joinFailed(reason string, err error) error {
	err = fmt.Errorf("join in %s: %w", c.r.Dir, err)
	c.kept.Detail = err.Error()
	if saveErr := c.changed(c.kept.Core.ReportJoinFailure(reason, false, reason == "none readable")); saveErr != nil {
		return saveErr
	}
	return err
}

// Named reports authorize letting go of their hidden evidence. These cleanups
// need no new core transition: the durable Known bit or joined phase remains
// their authorization through an interruption before or after the discard.
func (c *PiecesCaller) discardEvidence() error {
	for i, p := range c.kept.Core.Pieces {
		if !p.Known {
			continue
		}
		if _, err := os.Lstat(hiddenPath(filepath.Join(c.r.Dir, pieceName(i+1)))); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return c.keepError(err)
		}
		if err := c.discardNamedPiece(i + 1); err != nil {
			return err
		}
	}
	switch c.kept.Core.Meta.Phase {
	case "HandoverReady", "Handover", "HandoverFailed", "Retained", "Remove", "Done":
		if _, err := os.Lstat(hiddenPath(c.joinedPath())); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return c.keepError(err)
		}
		return c.discardNamedJoin()
	}
	return nil
}

func (c *PiecesCaller) discardNamedPiece(n int) error {
	if err := c.effect("discard-piece", func() error { return c.stage.DiscardPiece(n) }); err != nil {
		return c.keepError(err)
	}
	return nil
}

func (c *PiecesCaller) discardNamedJoin() error {
	if err := c.effect("discard-join", func() error { return c.stage.DiscardJoin(c.joinedPath()) }); err != nil {
		return c.keepError(err)
	}
	return nil
}

// deliveryOrigin reads only the existing delivery format. Delivery remains
// the sole writer and owns both the saved destination and its completion time.
type deliveryOrigin struct {
	Folder     string    `json:"folder"`
	HandedOver time.Time `json:"handedOver"`
}

func (c *PiecesCaller) deliveryRecord() (deliveryOrigin, error) {
	var origin deliveryOrigin
	data, err := os.ReadFile(filepath.Join(c.r.Dir, "handover.json"))
	if err == nil {
		err = json.Unmarshal(data, &origin)
	}
	return origin, err
}

func (c *PiecesCaller) loadDelivery(prepare bool) (*delivery.Delivery, error) {
	d, ok, err := delivery.Load(c.r.Dir)
	if err != nil {
		return nil, err
	}
	if !ok {
		if !prepare {
			return nil, errors.New("the recording's hand-over record is missing")
		}
		d, err = delivery.Prepare(c.r.Dir, c.kept.JoinedName)
		if err != nil {
			return nil, err
		}
	}
	if d.File() != c.kept.JoinedName {
		return nil, errors.New("the hand-over record names a different joined file")
	}
	return d, nil
}

// runDelivery hands delivery the folder Run was given. Delivery keeps an
// attempt to its own folder once it has asked anything of it, and starts a
// new one, such as a retry after a failure, in the folder given, once it has
// cleaned up after the attempt before. The saved folder stands in only when
// none is given, and for clean-up once the recording is delivered.
func (c *PiecesCaller) runDelivery(d *delivery.Delivery, folder string) (delivery.Report, error) {
	if folder != "" && !d.Delivered() {
		return d.Run(folder, c.opts.Now), nil
	}
	origin, err := c.deliveryRecord()
	if err != nil {
		return delivery.Report{}, err
	}
	if origin.Folder != "" {
		folder = origin.Folder
	}
	return d.Run(folder, c.opts.Now), nil
}

func (c *PiecesCaller) handover(folder string) error {
	var report delivery.Report
	err := c.effect("handover", func() error {
		d, err := c.loadDelivery(true)
		if err != nil {
			return err
		}
		report, err = c.runDelivery(d, folder)
		return err
	})
	if c.halt != nil {
		return c.halt
	}
	if err != nil {
		c.kept.Stopped = true
		return c.keepError(err)
	}
	if report.Delivered {
		c.kept.Stopped = false
		if !c.kept.Core.Meta.CaptureFault {
			c.kept.Detail = ""
		}
		if err := c.changed(c.kept.Core.ReportHandoverSuccess(true)); err != nil {
			return err
		}
		if err := errors.Join(report.Err, report.RemoveErr); err != nil {
			return c.keepError(err)
		}
		return nil
	}
	if report.Err != nil {
		c.kept.Stopped = true
		return c.keepError(report.Err)
	}
	if report.Failed != "" {
		c.kept.Stopped = false
		c.kept.Detail = report.Failed
		if err := c.changed(c.kept.Core.ReportHandoverFailure()); err != nil {
			return err
		}
		return errors.New(report.Failed)
	}
	c.kept.Stopped = true
	return c.keepError(errors.New("the hand-over has not settled"))
}

// Maintenance is only for an already delivered recording, never an implicit
// retry from HandoverFailed. The joined copy is removed by delivery alone.
func (c *PiecesCaller) maintainDelivery(folder string) error {
	d, err := c.loadDelivery(false)
	if err != nil {
		return c.keepError(err)
	}
	if !d.Delivered() {
		return c.keepError(errors.New("the hand-over record does not confirm delivery"))
	}
	report, err := c.runDelivery(d, folder)
	if err == nil {
		err = errors.Join(report.Err, report.RemoveErr)
	}
	if err != nil {
		return c.keepError(err)
	}
	return nil
}

func (c *PiecesCaller) removePieces() error {
	for i, p := range c.kept.Core.Pieces {
		if !p.Known {
			continue
		}
		path := filepath.Join(c.r.Dir, pieceName(i+1))
		err := c.effect("remove-piece", func() error {
			if err := c.opts.RemovePiece(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				if err != nil {
					return err
				}
				return fmt.Errorf("piece %d is still present after removal", i+1)
			}
			return syncDir(c.r.Dir)
		})
		if err != nil {
			return c.keepError(err)
		}
	}
	return c.changed(c.kept.Core.ReportRemovalComplete(true))
}
