package spool

import (
	"bytes"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/gitdek/onair/internal/mp4"
)

// CaptureRecord keeps an attempt even if it never publishes a piece. An empty
// range ends at FirstPiece-1. Unknown historical clocks remain zero.
type CaptureRecord struct {
	Attempt               int
	FirstPiece, LastPiece int
	Opening               []byte
	OffsetTicks           uint64
	OffsetTimescale       uint32
	RequestedAt           time.Time
	StartedAt             time.Time
	InterruptionStart     time.Time
	InterruptionDuration  time.Duration
	TimingKnown           bool
}

// PieceClosure is publication evidence, independent of later readability or
// retention. A zero EndTimescale means no usable exact media endpoint.
type PieceClosure struct {
	Attempt      int
	At           time.Time
	EndTicks     uint64
	EndTimescale uint32
}

type pendingClosure struct {
	Number  int
	Closure PieceClosure
}

func copyCaptures(in []CaptureRecord) []CaptureRecord {
	out := append([]CaptureRecord{}, in...)
	for i := range out {
		out[i].Opening = bytes.Clone(out[i].Opening)
	}
	return out
}

// BeginCapture records intent only. CarryOn remains the core's separate
// authorization to resume, after recovery has disposed of any open remnant.
func (c *PiecesCaller) BeginCapture(attempt int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	return c.beginCapture(attempt, c.opts.Now())
}

// BeginCaptureAt lets the session caller supply its already saved request time.
func (c *PiecesCaller) BeginCaptureAt(attempt int, requested time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	return c.beginCapture(attempt, requested)
}

func (c *PiecesCaller) beginCapture(attempt int, requested time.Time) error {
	m := c.kept.Core.Meta
	if attempt <= 0 || requested.IsZero() || m.Phase != "Capture" || m.CaptureFault || m.NextNumber > pieceCapacity || m.Capture == "final" || c.kept.Pending != nil {
		return c.refused("begin capture")
	}
	if len(c.kept.Captures) != 0 {
		last := c.kept.Captures[len(c.kept.Captures)-1]
		if attempt == last.Attempt {
			return nil
		}
		if attempt <= last.Attempt || m.Capture != "paused" || m.NextNumber != last.LastPiece+1 {
			return c.refused("replace capture")
		}
	} else if attempt != 1 || m.NextNumber != 1 {
		return c.refused("begin the first capture")
	}
	if err := c.discardEvidence(); err != nil {
		return err
	}
	c.kept.Captures = append(c.kept.Captures, CaptureRecord{Attempt: attempt,
		FirstPiece: m.NextNumber, LastPiece: m.NextNumber - 1, OffsetTimescale: 1, RequestedAt: requested.Round(0)})
	return c.save()
}

// PutOpening resolves the current intent before media can be staged. Earlier
// openings live in the whole record; init.mp4 keeps the first opening forever.
func (c *PiecesCaller) PutOpening(opening []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	m := c.kept.Core.Meta
	if len(c.kept.Captures) == 0 || m.Phase != "Capture" || m.Capture != "active" || m.CaptureFault || m.NextNumber > pieceCapacity {
		return c.refused("resolve capture opening")
	}
	a := &c.kept.Captures[len(c.kept.Captures)-1]
	if len(a.Opening) != 0 {
		if !bytes.Equal(a.Opening, opening) {
			return errors.New("this capture already has a different opening")
		}
		return c.keepFirstOpening()
	}
	if _, err := mp4.ParseCaptureOpening(opening); err != nil {
		return err
	}
	next := *a
	next.Opening, next.StartedAt = bytes.Clone(opening), c.opts.Now().Round(0)
	if next.StartedAt.IsZero() {
		return errors.New("capture opening needs a clock reading")
	}
	if err := c.resolveOffset(&next); err != nil {
		return err
	}
	*a = next
	if err := c.save(); err != nil {
		return err
	}
	return c.keepFirstOpening()
}

func measuredInterruption(start, end time.Time) (time.Duration, error) {
	// JSON keeps wall time only. Measure with the same clocks that a fresh
	// load will use, including when the wall clock changed during capture.
	start, end = start.Round(0), end.Round(0)
	if !end.After(start) {
		return 0, nil
	}
	d := end.Sub(start)
	if !start.Add(d).Equal(end) {
		return 0, errors.New("capture interruption overflows duration")
	}
	return d, nil
}

func addInterruption(end mp4.MediaTime, gap time.Duration) (mp4.MediaTime, error) {
	if end.Timescale == 0 {
		end.Timescale = 1
	}
	r := new(big.Rat).SetFrac(new(big.Int).SetUint64(end.Ticks), new(big.Int).SetUint64(uint64(end.Timescale)))
	r.Add(r, new(big.Rat).SetFrac(big.NewInt(int64(gap)), big.NewInt(int64(time.Second))))
	if !r.Num().IsUint64() || !r.Denom().IsUint64() || r.Denom().Uint64() > 1<<32-1 {
		return mp4.MediaTime{}, errors.New("capture offset cannot be represented exactly")
	}
	return mp4.MediaTime{Ticks: r.Num().Uint64(), Timescale: uint32(r.Denom().Uint64())}, nil
}

func (c *PiecesCaller) resolveOffset(a *CaptureRecord) error {
	var end mp4.MediaTime
	anchor := c.kept.LastClosedAt
	for _, cl := range c.kept.Closures {
		e := mp4.MediaTime{Ticks: cl.EndTicks, Timescale: cl.EndTimescale}
		if e.After(end) {
			end = e
		}
	}
	if len(c.kept.Closures) == 0 {
		for _, prior := range c.kept.Captures {
			if prior.TimingKnown && !prior.StartedAt.IsZero() {
				anchor = prior.StartedAt
				break
			}
		}
	} else if anchor.IsZero() || end.Timescale == 0 {
		// Historical media cannot supply a wall clock or a missing endpoint.
		return nil
	}
	a.TimingKnown = true
	if anchor.IsZero() {
		return nil
	}
	gap, err := measuredInterruption(anchor, a.StartedAt)
	if err != nil {
		return err
	}
	offset, err := addInterruption(end, gap)
	if err != nil {
		return err
	}
	a.OffsetTicks, a.OffsetTimescale = offset.Ticks, offset.Timescale
	a.InterruptionStart, a.InterruptionDuration = anchor, gap
	return nil
}

// OpeningSize avoids copying the capture history for the host's piece bound.
func (c *PiecesCaller) OpeningSize() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return 0, c.halt
	}
	if len(c.kept.Captures) == 0 || len(c.kept.Captures[len(c.kept.Captures)-1].Opening) == 0 {
		return 0, errors.New("the capture has no opening")
	}
	return len(c.kept.Captures[len(c.kept.Captures)-1].Opening), nil
}

func (c *PiecesCaller) keepFirstOpening() error {
	if c.joinedCapture() {
		return nil
	}
	for _, a := range c.kept.Captures {
		if len(a.Opening) == 0 {
			continue
		}
		path := filepath.Join(c.r.Dir, openingName)
		info, err := os.Lstat(path)
		if err == nil {
			if !info.Mode().IsRegular() {
				return errors.New("the first opening is not a regular file")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Equal(data, a.Opening) {
				return errors.New("the first opening differs from its saved bytes")
			}
			return c.discardOpening(path)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := c.discardOpening(path); err != nil {
			return err
		}
		// Stage options belong to the existing piece/join media seam. Opening
		// persistence has its own boundary points, as the whole records do.
		openingStage := c.r.Staging(StageOptions{})
		if err := c.effect("write-opening", func() error {
			return openingStage.writeHidden(path, func(w io.Writer) error {
				_, err := io.Copy(w, bytes.NewReader(a.Opening))
				return err
			})
		}); err != nil {
			return err
		}
		if err := c.effect("publish-opening", func() error { return openingStage.publish(path) }); err != nil {
			return err
		}
		return c.discardOpening(path)
	}
	return nil
}

func (c *PiecesCaller) discardOpening(path string) error {
	if _, err := os.Lstat(hiddenPath(path)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return c.effect("discard-opening", func() error { return c.r.Staging(StageOptions{}).discard(path) })
}

func (c *PiecesCaller) closure(opening, media []byte, at time.Time) (PieceClosure, int) {
	a := c.kept.Captures[len(c.kept.Captures)-1]
	cl := PieceClosure{Attempt: a.Attempt, At: at.Round(0)}
	whole := append(bytes.Clone(opening), media...)
	duration, _ := mp4.Inspect(bytes.NewReader(whole), opening)
	if parsed, err := mp4.ParseCaptureOpening(opening); err == nil {
		fragment, _ := parsed.PrepareFragment(whole, mp4.MediaTime{Ticks: a.OffsetTicks, Timescale: a.OffsetTimescale}, uint64(len(opening)))
		cl.EndTicks, cl.EndTimescale = fragment.End.Ticks, fragment.End.Timescale
	}
	return cl, duration
}

func (c *PiecesCaller) commitClosure() {
	p := c.kept.Pending
	if p == nil {
		return
	}
	c.kept.Closures[p.Number] = p.Closure
	c.kept.LastClosedAt = p.Closure.At
	c.kept.Captures[len(c.kept.Captures)-1].LastPiece = p.Number
	c.kept.Pending = nil
}

// Old callers and imports have one capture at offset zero. Reading media may
// recover an endpoint, but can never recover a historical wall-clock reading.
func (c *PiecesCaller) legacyCapture() error {
	optional := c.joinedCapture()
	if c.kept.Core.Meta.Phase == "PublishJoin" && c.kept.Core.Meta.Prepared {
		var err error
		optional, err = publishedOutput(c.joinedPath())
		if err != nil {
			return err
		}
	}
	var opening []byte
	path := filepath.Join(c.r.Dir, openingName)
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			err = errors.New("the legacy opening is not a regular file")
		} else {
			opening, err = os.ReadFile(path)
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) && !optional {
		return err
	}
	if optional {
		if _, parseErr := mp4.ParseCaptureOpening(opening); err != nil || parseErr != nil {
			// A published join no longer needs its source opening. Preserve
			// the files and keep unavailable historical evidence unknown.
			opening = nil
		}
	}
	c.kept.Version = 2
	c.kept.Captures = []CaptureRecord{{Attempt: 1, FirstPiece: 1, OffsetTimescale: 1, Opening: opening}}
	c.kept.Closures = make(map[int]PieceClosure)
	for i, p := range c.kept.Core.Pieces {
		if !p.Known && i+1 >= c.kept.Core.Meta.NextNumber && i+1 > c.kept.Core.Meta.JoinCount {
			continue
		}
		cl := PieceClosure{Attempt: 1}
		if data, err := os.ReadFile(filepath.Join(c.r.Dir, pieceName(i+1))); err == nil && len(opening) != 0 {
			if parsed, err := mp4.ParseCaptureOpening(opening); err == nil {
				fragment, _ := parsed.PrepareFragment(data, mp4.MediaTime{Timescale: 1}, uint64(len(opening)))
				cl.EndTicks, cl.EndTimescale = fragment.End.Ticks, fragment.End.Timescale
			}
		}
		c.kept.Closures[i+1] = cl
		c.kept.Captures[0].LastPiece = i + 1
	}
	if n := c.kept.Core.Meta.Open; n != 0 {
		c.kept.Pending = &pendingClosure{Number: n, Closure: PieceClosure{Attempt: 1}}
	}
	return nil
}

func (c *PiecesCaller) joinedCapture() bool {
	switch c.kept.Core.Meta.Phase {
	case "HandoverReady", "Handover", "HandoverFailed", "Retained", "Remove", "Done":
		return true
	}
	return false
}

func (c *PiecesCaller) validCaptures() bool {
	k := &c.kept
	if k.Captures == nil || k.Closures == nil {
		return false
	}
	missingLegacyOpening := c.joinedCapture() && k.Core.Meta.Capture == "final" && len(k.Captures) == 1 && len(k.Captures[0].Opening) == 0 && k.Captures[0].RequestedAt.IsZero()
	last, attempt := 0, 0
	owners := make(map[int]int)
	timed := make(map[int]bool)
	for i, a := range k.Captures {
		if a.Attempt <= attempt || i == 0 && a.Attempt != 1 || a.FirstPiece != last+1 || a.FirstPiece > pieceCapacity || a.LastPiece < last || a.LastPiece > pieceCapacity || a.LastPiece > len(k.Core.Pieces) || a.OffsetTimescale == 0 || a.InterruptionDuration < 0 {
			return false
		}
		if i == 0 && (a.OffsetTicks != 0 || !a.InterruptionStart.IsZero() || a.InterruptionDuration != 0) {
			return false
		}
		if len(a.Opening) == 0 {
			if a.LastPiece != last && !missingLegacyOpening || !a.StartedAt.IsZero() || a.TimingKnown || a.OffsetTicks != 0 || !a.InterruptionStart.IsZero() || a.InterruptionDuration != 0 {
				return false
			}
		} else {
			if _, err := mp4.ParseCaptureOpening(a.Opening); err != nil {
				return false
			}
		}
		if a.RequestedAt.IsZero() != a.StartedAt.IsZero() && len(a.Opening) != 0 || a.TimingKnown && a.StartedAt.IsZero() {
			return false
		}
		if !a.TimingKnown && (!a.InterruptionStart.IsZero() || a.InterruptionDuration != 0 || a.OffsetTicks != 0) {
			return false
		}
		if a.TimingKnown {
			var endpoint mp4.MediaTime
			anchor := time.Time{}
			for n := 1; n < a.FirstPiece; n++ {
				cl, ok := k.Closures[n]
				if !ok {
					return false
				}
				anchor = cl.At
				e := mp4.MediaTime{Ticks: cl.EndTicks, Timescale: cl.EndTimescale}
				if e.After(endpoint) {
					endpoint = e
				}
			}
			if a.FirstPiece == 1 {
				for _, prior := range k.Captures[:i] {
					if prior.TimingKnown && !prior.StartedAt.IsZero() {
						anchor = prior.StartedAt
						break
					}
				}
			} else if anchor.IsZero() || endpoint.Timescale == 0 {
				return false
			}
			gap := time.Duration(0)
			if !anchor.IsZero() {
				var err error
				gap, err = measuredInterruption(anchor, a.StartedAt)
				if err != nil {
					return false
				}
			}
			offset, err := addInterruption(endpoint, gap)
			got := mp4.MediaTime{Ticks: a.OffsetTicks, Timescale: a.OffsetTimescale}
			if err != nil || got.After(offset) || offset.After(got) || !anchor.Equal(a.InterruptionStart) || gap != a.InterruptionDuration {
				return false
			}
		}
		for n := a.FirstPiece; n <= a.LastPiece; n++ {
			owners[n] = a.Attempt
		}
		timed[a.Attempt] = !a.RequestedAt.IsZero()
		last, attempt = a.LastPiece, a.Attempt
	}
	if len(k.Closures) != last {
		return false
	}
	for n, cl := range k.Closures {
		if n < 1 || n > last || cl.Attempt != owners[n] || cl.EndTimescale == 0 && cl.EndTicks != 0 || timed[cl.Attempt] && cl.At.IsZero() {
			return false
		}
		if missingLegacyOpening && (!cl.At.IsZero() || cl.EndTimescale != 0) {
			return false
		}
	}
	if !k.LastClosedAt.Equal(k.Closures[last].At) {
		return false
	}
	for i, p := range k.Core.Pieces {
		if p.Known && owners[i+1] == 0 {
			return false
		}
	}
	p := k.Pending
	if p == nil {
		return k.Core.Meta.Open == 0
	}
	if len(k.Captures) == 0 || p.Number != k.Core.Meta.Open || p.Number != last+1 || p.Number > len(k.Core.Pieces) || p.Closure.Attempt != attempt || p.Closure.EndTimescale == 0 && p.Closure.EndTicks != 0 || timed[p.Closure.Attempt] && p.Closure.At.IsZero() || len(k.Captures[len(k.Captures)-1].Opening) == 0 {
		return false
	}
	switch k.Core.Meta.Phase {
	case "Write", "Name", "DiscardPiece":
		return true
	}
	return false
}
