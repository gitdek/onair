package spool

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/gitdek/onair/internal/mp4"
)

// Capture describes a caller-chosen boundary in global piece numbers. The
// first boundary is 1; each applies until the next, including across absent
// pieces. Opening is that capture's own initialization segment. Its absolute
// offset in seconds is OffsetTicks/OffsetTimescale, with a nonzero timescale.
// The caller supplies the preceding exact endpoint plus measured interruption;
// staging reads no clock and never starts capture.
type Capture struct {
	FirstPiece      int
	Opening         []byte
	OffsetTicks     uint64
	OffsetTimescale uint32
}

// CaptureJoinPreparation reports every requested piece in inventory order.
// DurationsMS are positive rounded media durations (4000 only without timing).
// EndTicks/EndTimescale is the exact maximum shifted media endpoint, including
// usable timing of omitted pieces. EndTimescale is zero without such timing.
type CaptureJoinPreparation struct {
	Omitted      []int
	DurationsMS  []int
	EndTicks     uint64
	EndTimescale uint32
}

// PrepareCaptureJoin prepares one hidden, flushed join beneath the first
// capture's unchanged opening. It omits incompatible or unreadable pieces in
// full and continues in global number order. Each input is opened once, read
// through EOF and closed before its bytes are used. Originals remain intact.
// Keep the report before PublishJoin; DiscardJoin removes a failed attempt
// before retry, or its hidden publication evidence after keeping the result.
func (s *Stager) PrepareCaptureJoin(dst string, inventory []int, captures []Capture) (CaptureJoinPreparation, error) {
	var report CaptureJoinPreparation
	dst, err := s.joinDestination(dst)
	if err != nil {
		return report, err
	}
	if err := joinInventory(inventory); err != nil {
		return report, err
	}
	if len(captures) == 0 || captures[0].FirstPiece != 1 {
		return report, errors.New("capture boundaries must begin at piece 1")
	}
	openings := make([]*mp4.CaptureOpening, len(captures))
	previous := 0
	for i, capture := range captures {
		if capture.FirstPiece <= previous || capture.OffsetTimescale == 0 {
			return report, errors.New("capture boundaries must increase and offsets need nonzero timescales")
		}
		previous = capture.FirstPiece
		openings[i], err = mp4.ParseCaptureOpening(capture.Opening)
		if err != nil {
			return report, fmt.Errorf("capture at piece %d: %w", capture.FirstPiece, err)
		}
	}
	err = s.writeHidden(dst, func(w io.Writer) error {
		if _, err := io.Copy(w, bytes.NewReader(captures[0].Opening)); err != nil {
			return err
		}
		position := uint64(len(captures[0].Opening))
		readable, current := 0, 0
		var endpoint mp4.MediaTime
		for _, n := range inventory {
			for current+1 < len(captures) && captures[current+1].FirstPiece <= n {
				current++
			}
			f, err := s.opts.OpenPiece(filepath.Join(s.r.Dir, pieceName(n)))
			if err != nil {
				report.DurationsMS = append(report.DurationsMS, 4000)
				report.Omitted = append(report.Omitted, n)
				continue
			}
			data, readErr := io.ReadAll(f)
			closeErr := f.Close()
			capture := captures[current]
			fragment, transformErr := openings[current].PrepareFragment(data, mp4.MediaTime{
				Ticks: capture.OffsetTicks, Timescale: capture.OffsetTimescale,
			}, position)
			report.DurationsMS = append(report.DurationsMS, fragment.DurationMS)
			if fragment.End.After(endpoint) {
				endpoint = fragment.End
				report.EndTicks, report.EndTimescale = endpoint.Ticks, endpoint.Timescale
			}
			if readErr != nil || closeErr != nil || transformErr != nil || !openings[0].Compatible(openings[current]) {
				report.Omitted = append(report.Omitted, n)
				continue
			}
			if uint64(len(fragment.Data)) > ^uint64(0)-position {
				return errors.New("joined file size overflows")
			}
			if _, err := io.Copy(w, bytes.NewReader(fragment.Data)); err != nil {
				return err
			}
			position += uint64(len(fragment.Data))
			readable++
		}
		if readable == 0 {
			return errors.New("nothing to join: no readable pieces")
		}
		return nil
	})
	return report, err
}
