package spool

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
)

const piecesRecordName = "pieces.json"

type piecesRecord struct {
	Version      int                  `json:"version"`
	Core         pieces.Recording     `json:"core"`
	JoinedName   string               `json:"joinedName"`
	Detail       string               `json:"detail,omitempty"`
	StopReason   string               `json:"stopReason,omitempty"`
	Stopped      bool                 `json:"stopped,omitempty"`
	Captures     []CaptureRecord      `json:"captures"`
	Closures     map[int]PieceClosure `json:"closures"`
	LastClosedAt time.Time            `json:"lastClosedAt"`
	Pending      *pendingClosure      `json:"pending,omitempty"`
}

// StartPieces creates bookkeeping for a new recording, with the supplied
// stable identity and joined filename. An existing record or legacy media is
// never adopted or replaced. The opening segment may already have been written.
func (r *Recording) StartPieces(id, joinedName string, opts PiecesOptions) (*PiecesCaller, error) {
	c := newPiecesCaller(r, opts)
	if id == "" || r.Dir == "" || !c.validJoinedName(joinedName) {
		return nil, errors.New("pieces need a recording identity, spool and joined filename")
	}
	entries, err := os.ReadDir(r.Dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		_, piece := pieceNumber(name)
		_, hiddenPiece := pieceNumber(strings.TrimSuffix(strings.TrimPrefix(name, "."), ".part"))
		if name == piecesRecordName || name == "handover.json" || name == doneName || name == joinedName || piece || hiddenPiece {
			return nil, fmt.Errorf("%s already has recording metadata or media: %s", r.Dir, name)
		}
	}
	c.kept = piecesRecord{Version: 2, Core: *pieces.New(pieceCapacity, pieceLimit, id, r.Dir), JoinedName: joinedName,
		Captures: []CaptureRecord{}, Closures: make(map[int]PieceClosure)}
	if _, err := os.Lstat(filepath.Join(r.Dir, openingName)); err == nil {
		if err := c.legacyCapture(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := c.save(); err != nil {
		return nil, err
	}
	return c, nil
}

// LoadPieces restores only this recording, reconciles exactly once, and saves
// that transition before returning. It runs no media effects and never infers
// host finality. A missing or unreadable record is left untouched.
func (r *Recording) LoadPieces(opts PiecesOptions) (*PiecesCaller, error) {
	c := newPiecesCaller(r, opts)
	path := filepath.Join(r.Dir, piecesRecordName)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular pieces record", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := ValidatePiecesRecord(data, r.Dir); err != nil {
		return nil, fmt.Errorf("%s isn't a pieces record On Air can read: %w", path, err)
	}
	if err := json.Unmarshal(data, &c.kept); err != nil {
		return nil, fmt.Errorf("%s isn't a pieces record On Air can read: %w", path, err)
	}
	if !c.validRecord() {
		return nil, fmt.Errorf("%s isn't a pieces record On Air can read", path)
	}
	if c.kept.Version == 1 {
		if err := c.legacyCapture(); err != nil {
			return nil, err
		}
	}
	b := &c.kept.Core
	slots := make([]pieces.Piece, pieceCapacity)
	copy(slots, b.Pieces)
	b.Pieces = slots
	named := make([]bool, pieceCapacity)
	for i, p := range b.Pieces {
		if !p.Known && i+1 != b.Meta.Open {
			continue
		}
		path := filepath.Join(r.Dir, pieceName(i+1))
		if p.Known {
			named[i], err = regularOutput(path)
		} else if b.Meta.Phase == "Name" && b.Meta.FlushReported {
			// Existence alone could be a refused publication's foreign file.
			named[i], err = publishedOutput(path)
		}
		if err != nil {
			return nil, err
		}
	}
	joined := false
	if b.Meta.Phase == "PublishJoin" && b.Meta.Prepared {
		joined, err = publishedOutput(c.joinedPath())
		if err != nil {
			return nil, err
		}
	}
	if p := c.kept.Pending; p != nil && named[p.Number-1] {
		c.commitClosure()
	}
	b.Recover(named, joined)
	if b.Meta.Error == "interruption limit" {
		c.kept.Detail = fmt.Sprintf("join in %s reached its interruption limit", r.Dir)
	}
	if b.Meta.NextNumber > pieceCapacity {
		c.kept.StopReason = "the recording has reached its piece capacity"
	}
	if err := c.save(); err != nil {
		return nil, err
	}
	return c, nil
}

// validJoinedName refuses the recording's own files in any letter case, since
// macOS volumes ignore it by default: "Handover.json" is delivery's record
// there, and "INIT.MP4" the opening segment. EqualFold also matches a long s,
// which those volumes take for an s. Of the names a join must not take, only
// the two records have an s, so lower case covers the opening and the pieces.
func (c *PiecesCaller) validJoinedName(name string) bool {
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	for _, reserved := range []string{piecesRecordName, "handover.json", doneName} {
		if strings.EqualFold(name, reserved) {
			return false
		}
	}
	for _, spelling := range []string{name, strings.ToLower(name)} {
		if _, err := c.stage.joinDestination(filepath.Join(c.r.Dir, spelling)); err != nil {
			return false
		}
	}
	return true
}

func (c *PiecesCaller) validRecord() bool {
	k := &c.kept
	b, m := &k.Core, k.Core.Meta
	if (k.Version != 1 && k.Version != 2) || b.ID == "" || b.Spool != c.r.Dir || b.Spool != filepath.Clean(b.Spool) || b.Limit != pieceLimit || !c.validJoinedName(k.JoinedName) || len(b.Pieces) > pieceCapacity {
		return false
	}
	switch m.Phase {
	case "Capture", "Write", "Name", "DiscardPiece", "Empty", "JoinReady", "Join", "PublishJoin", "JoinFailed", "DiscardJoinRetry", "DiscardJoinFailed", "HandoverReady", "Handover", "HandoverFailed", "Retained", "Remove", "Done":
	default:
		return false
	}
	switch m.Capture {
	case "active", "paused", "failed", "final":
	default:
		return false
	}
	if m.NextNumber < 1 || m.NextNumber > pieceCapacity+1 || m.NextNumber-1 > len(b.Pieces) || m.Open < 0 || m.Open > len(b.Pieces) || m.JoinCount < 0 || m.JoinCount > len(b.Pieces) || m.Interruptions < 0 || m.Interruptions > pieceLimit {
		return false
	}
	if (m.Phase == "Write" || m.Phase == "Name" || m.Phase == "DiscardPiece") && m.Open == 0 {
		return false
	}
	if m.RetentionElapsed && !m.HandedOver || (m.Phase == "Remove" || m.Phase == "Done") && (!m.HandedOver || !m.RetentionElapsed) {
		return false
	}
	for _, p := range b.Pieces {
		if p.Duration <= 0 || p.Gap < 0 || p.Omitted && p.Gap != p.Duration || !p.Omitted && p.Gap != 0 {
			return false
		}
	}
	return k.Version == 1 || c.validCaptures()
}

// ValidatePiecesRecord checks the same envelope LoadPieces reads, without
// reconciliation, callbacks or writes. Session launch checks every file first.
func ValidatePiecesRecord(data []byte, dir string) error {
	c := newPiecesCaller(Open(dir), PiecesOptions{})
	if err := json.Unmarshal(data, &c.kept); err != nil {
		return err
	}
	if c.kept.Version == 2 {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		for _, name := range []string{"captures", "closures", "lastClosedAt"} {
			if value, ok := fields[name]; !ok || string(value) == "null" {
				return fmt.Errorf("pieces record has no %s evidence", name)
			}
		}
	}
	if !c.validRecord() {
		return errors.New("invalid pieces record or capture evidence")
	}
	return nil
}

// save writes all scalars and numbered slots, including an open or discarded
// slot's duration. Only the unused zero tail is left out. A failed save stops
// this handle even if its rename took effect; Load can read the old or new whole.
func (c *PiecesCaller) save() (err error) {
	if c.halt != nil {
		return c.halt
	}
	defer func() {
		if err != nil {
			c.halt = err
		}
	}()
	k := c.kept
	n := len(k.Core.Pieces)
	for n > 0 && k.Core.Pieces[n-1] == (pieces.Piece{}) {
		n--
	}
	k.Core.Pieces = k.Core.Pieces[:n]
	data, err := json.Marshal(k)
	if err != nil {
		return err
	}
	if err = ValidatePiecesRecord(data, c.r.Dir); err != nil {
		return err
	}
	if err = c.at("before-save"); err != nil {
		return err
	}
	tmp := filepath.Join(c.r.Dir, "."+piecesRecordName+".part")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	data = append(data, '\n')
	written, err := f.Write(data)
	if err != nil {
		return err
	}
	if written != len(data) {
		return io.ErrShortWrite
	}
	if err = c.at("save-written"); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = c.at("save-flushed"); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(c.r.Dir, piecesRecordName)); err != nil {
		return err
	}
	if err = c.at("save-renamed"); err != nil {
		return err
	}
	if err = syncDir(c.r.Dir); err != nil {
		return err
	}
	return c.at("after-save")
}

func (c *PiecesCaller) joinedPath() string {
	return filepath.Join(c.r.Dir, c.kept.JoinedName)
}

func regularOutput(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

// publishedOutput recognizes only our hidden output's regular-file inode.
// Equal bytes, a symlink or mere occupation of the name are not publication.
func publishedOutput(path string) (bool, error) {
	named, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	hidden, err := os.Lstat(hiddenPath(path))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return named.Mode().IsRegular() && hidden.Mode().IsRegular() && os.SameFile(named, hidden), nil
}
