package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
)

// ImportPieces requires the host's durable import intent. The old writer's
// named files are already flushed publications. Report that evidence through
// the core's ordinary transitions, saving each report without writing media.
// Until this returns, the host must resume import rather than LoadPieces: an
// interrupted import's Write/Name phases describe old evidence, not a new write.
func (r *Recording) ImportPieces(id, name string, opts PiecesOptions) (*PiecesCaller, error) {
	c := newPiecesCaller(r, opts)
	if id == "" || !c.validJoinedName(name) {
		return nil, errors.New("invalid legacy import identity or name")
	}
	path := filepath.Join(r.Dir, piecesRecordName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		c.kept = piecesRecord{Core: *pieces.New(pieceCapacity, pieceLimit, id, r.Dir), JoinedName: name}
		if err := c.legacyCapture(); err != nil {
			return nil, err
		}
		if err := c.save(); err != nil {
			return nil, err
		}
	} else {
		if err != nil {
			return nil, err
		}
		if err := ValidatePiecesRecord(data, r.Dir); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &c.kept); err != nil {
			return nil, err
		}
		if !c.validRecord() || c.kept.Core.ID != id || c.kept.JoinedName != name {
			return nil, errors.New("legacy import does not match its saved intent")
		}
		if c.kept.Version == 1 {
			if err := c.legacyCapture(); err != nil {
				return nil, err
			}
		}
		slots := make([]pieces.Piece, pieceCapacity)
		copy(slots, c.kept.Core.Pieces)
		c.kept.Core.Pieces = slots
	}
	if err := c.DiscardRemnants(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(r.Dir)
	if err != nil {
		return nil, err
	}
	last := 0
	for _, entry := range entries {
		if n, ok := pieceNumber(entry.Name()); ok {
			if !entry.Type().IsRegular() || n > pieceCapacity || n != last+1 {
				return nil, fmt.Errorf("legacy pieces in %s are not a closed numbered inventory", r.Dir)
			}
			last = n
		}
	}
	b := &c.kept.Core
	for b.Meta.Capture != "final" && b.Meta.NextNumber <= last {
		n := b.Meta.NextNumber
		switch b.Meta.Phase {
		case "Capture":
			duration := 4000
			cl := PieceClosure{Attempt: 1}
			if err := c.effect("inspect-import", func() error {
				// Damaged media still has a closed name. The join omits it;
				// usable timing is kept even when inspection reports damage.
				duration, _ = c.stage.InspectPiece(n)
				opening := c.kept.Captures[0].Opening
				if data, err := os.ReadFile(filepath.Join(r.Dir, pieceName(n))); err == nil && len(data) >= len(opening) {
					cl, _ = c.closure(opening, data[len(opening):], time.Time{})
				}
				return nil
			}); err != nil {
				return nil, err
			}
			c.kept.Pending = &pendingClosure{Number: n, Closure: cl}
			if err := c.changed(b.AcceptPiece(duration)); err != nil {
				return nil, err
			}
		case "Write", "Name":
			present, err := regularOutput(filepath.Join(r.Dir, pieceName(n)))
			if err != nil || !present {
				return nil, fmt.Errorf("legacy piece %d is no longer present: %v", n, err)
			}
			ok := false
			if b.Meta.Phase == "Write" {
				ok = b.ReportPieceFlushed(true)
			} else {
				ok = b.ReportPieceNamed(true)
				if ok {
					c.commitClosure()
				}
			}
			if err := c.changed(ok); err != nil {
				return nil, err
			}
		default:
			return nil, c.refused("import legacy evidence")
		}
	}
	if err := c.FinishCapture(); err != nil {
		return nil, err
	}
	return c, nil
}

// DiscardRemnants removes only the old writer's hidden piece names. On normal
// recovery LoadPieces must reconcile publication evidence before this is used.
// Named media and unrelated files are never touched.
func (c *PiecesCaller) DiscardRemnants() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.halt != nil {
		return c.halt
	}
	entries, err := os.ReadDir(c.r.Dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".piece-") || !strings.HasSuffix(name, ".mp4.part") {
			continue
		}
		n, ok := pieceNumber(strings.TrimSuffix(strings.TrimPrefix(name, "."), ".part"))
		if !ok || name != "."+pieceName(n)+".part" {
			continue
		}
		if err := c.effect("discard-remnant", func() error { return c.stage.DiscardPiece(n) }); err != nil {
			return err
		}
	}
	return nil
}
