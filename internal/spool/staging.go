package spool

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gitdek/onair/internal/mp4"
)

// SyncWriteCloser is a hidden output that can be flushed before it is closed.
type SyncWriteCloser interface {
	io.WriteCloser
	Sync() error
}

// StageOptions substitutes disk operations for tests. Nil fields use the
// real disk. CreateOutput must create a new file exclusively, never truncate
// an existing name or follow a symlink.
type StageOptions struct {
	OpenPiece    func(string) (io.ReadCloser, error)
	CreateOutput func(string) (SyncWriteCloser, error)
	SyncDir      func(string) error
}

// Stager carries out caller-directed disk steps. The caller serializes calls,
// chooses piece numbers and inventory, and keeps results before acting on them.
// It owns the recording's life; staging neither marks it done nor removes pieces.
type Stager struct {
	r    *Recording
	opts StageOptions
}

// Staging leaves the existing PutPiece and Join path alone.
func (r *Recording) Staging(opts StageOptions) *Stager {
	if opts.OpenPiece == nil {
		opts.OpenPiece = func(path string) (io.ReadCloser, error) { return os.Open(path) }
	}
	if opts.CreateOutput == nil {
		opts.CreateOutput = func(path string) (SyncWriteCloser, error) {
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}
	}
	if opts.SyncDir == nil {
		opts.SyncDir = syncDir
	}
	return &Stager{r: r, opts: opts}
}

// InspectPiece reads a closed piece through its end. Its duration remains
// available when its media cannot be read; absent usable timing it is 4000 ms.
func (s *Stager) InspectPiece(n int) (int, error) {
	if _, err := s.piecePath(n); err != nil {
		return 4000, err
	}
	opening, err := os.ReadFile(filepath.Join(s.r.Dir, openingName))
	if err != nil {
		return 4000, err
	}
	return s.inspectPiece(n, opening, nil)
}

func (s *Stager) inspectPiece(n int, opening []byte, keep io.Writer) (int, error) {
	f, err := s.opts.OpenPiece(filepath.Join(s.r.Dir, pieceName(n)))
	if err != nil {
		return 4000, err
	}
	var source io.Reader = f
	if keep != nil {
		source = io.TeeReader(f, keep)
	}
	duration, err := mp4.Inspect(source, opening)
	return duration, errors.Join(err, f.Close())
}

// WritePiece writes opening plus media under the hidden name and flushes it.
// Any positive number is allowed. A failed attempt stays for explicit discard.
// Callers can inspect their complete piece bytes with mp4.Inspect before writing.
func (s *Stager) WritePiece(n int, media io.Reader) error {
	opening, err := os.ReadFile(filepath.Join(s.r.Dir, openingName))
	if err != nil {
		return err
	}
	return s.writeCapturePiece(n, opening, media)
}

func (s *Stager) writeCapturePiece(n int, opening []byte, media io.Reader) error {
	dst, err := s.piecePath(n)
	if err != nil {
		return err
	}
	return s.writeHidden(dst, func(w io.Writer) error {
		_, err := io.Copy(w, io.MultiReader(bytes.NewReader(opening), media))
		return err
	})
}

// PublishPiece gives a flushed piece its nonreplacing name, retaining the
// hidden hard link as evidence until the caller has kept the result.
func (s *Stager) PublishPiece(n int) error {
	dst, err := s.piecePath(n)
	if err != nil {
		return err
	}
	return s.publish(dst)
}

// DiscardPiece removes only the hidden name, even after publication.
func (s *Stager) DiscardPiece(n int) error {
	dst, err := s.piecePath(n)
	if err != nil {
		return err
	}
	return s.discard(dst)
}

// JoinPreparation describes the requested inventory, including omitted pieces.
// DurationsMS has one positive duration per requested number, in the same order.
type JoinPreparation struct {
	Omitted     []int
	DurationsMS []int
}

// PrepareJoin writes only a hidden output. Inventory must be positive and
// strictly increasing; gaps are allowed. Each input is read and closed once
// before any of its media is copied, leaving unreadable pieces out in full.
// The caller keeps the report before publishing, so gaps can be reported.
func (s *Stager) PrepareJoin(dst string, inventory []int) (JoinPreparation, error) {
	var report JoinPreparation
	dst, err := s.joinDestination(dst)
	if err != nil {
		return report, err
	}
	if err := joinInventory(inventory); err != nil {
		return report, err
	}
	opening, err := os.ReadFile(filepath.Join(s.r.Dir, openingName))
	if err != nil {
		return report, err
	}
	err = s.writeHidden(dst, func(w io.Writer) error {
		if _, err := io.Copy(w, bytes.NewReader(opening)); err != nil {
			return err
		}
		readable := 0
		shift := uint64(0)
		var piece bytes.Buffer
		for _, n := range inventory {
			piece.Reset()
			duration, err := s.inspectPiece(n, opening, &piece)
			report.DurationsMS = append(report.DurationsMS, duration)
			if err != nil {
				report.Omitted = append(report.Omitted, n)
				continue
			}
			fragment, err := mp4.FragmentForJoin(piece.Bytes(), opening, shift)
			if err != nil {
				return err
			}
			if uint64(len(fragment)) > ^uint64(0)-shift {
				return errors.New("joined file size overflows")
			}
			if _, err := io.Copy(w, bytes.NewReader(fragment)); err != nil {
				return err
			}
			shift += uint64(len(fragment))
			readable++
		}
		if readable == 0 {
			return errors.New("nothing to join: no readable pieces")
		}
		return nil
	})
	return report, err
}

func joinInventory(inventory []int) error {
	previous := 0
	for _, n := range inventory {
		if n <= previous {
			return errors.New("join inventory must be positive and strictly increasing")
		}
		previous = n
	}
	if len(inventory) == 0 {
		return errors.New("nothing to join: no pieces requested")
	}
	return nil
}

// PublishJoin gives a prepared join its name, retaining its hidden hard link.
func (s *Stager) PublishJoin(dst string) error {
	dst, err := s.joinDestination(dst)
	if err != nil {
		return err
	}
	return s.publish(dst)
}

// DiscardJoin removes only the hidden output, partial or already published.
func (s *Stager) DiscardJoin(dst string) error {
	dst, err := s.joinDestination(dst)
	if err != nil {
		return err
	}
	return s.discard(dst)
}

func (s *Stager) piecePath(n int) (string, error) {
	if n <= 0 {
		return "", fmt.Errorf("piece number %d must be positive", n)
	}
	return filepath.Join(s.r.Dir, pieceName(n)), nil
}

func (s *Stager) joinDestination(dst string) (string, error) {
	clean := filepath.Clean(dst)
	name := filepath.Base(clean)
	// Include numbers wider than six digits, which WritePiece can also name.
	digits := strings.TrimSuffix(strings.TrimPrefix(name, piecePrefix), pieceSuffix)
	piece := strings.HasPrefix(name, piecePrefix) && strings.HasSuffix(name, pieceSuffix) && len(digits) >= 6
	for _, c := range digits {
		if c < '0' || c > '9' {
			piece = false
		}
	}
	if filepath.Dir(clean) != filepath.Clean(s.r.Dir) || strings.HasPrefix(name, ".") || name == openingName || piece {
		return "", fmt.Errorf("join destination %q must be a recording filename in %q", dst, s.r.Dir)
	}
	return clean, nil
}

func hiddenPath(dst string) string {
	return filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".part")
}

func (s *Stager) writeHidden(dst string, write func(io.Writer) error) error {
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s exists already", dst)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := s.opts.CreateOutput(hiddenPath(dst))
	if err != nil {
		return err
	}
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close(), s.opts.SyncDir(s.r.Dir))
}

func (s *Stager) publish(dst string) error {
	hidden := hiddenPath(dst)
	source, err := os.Lstat(hidden)
	if err != nil {
		return err
	}
	if !source.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", hidden)
	}
	if err := os.Link(hidden, dst); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		named, statErr := os.Lstat(dst)
		if statErr != nil {
			return statErr
		}
		if !named.Mode().IsRegular() || !os.SameFile(source, named) {
			return fmt.Errorf("%s conflicts with the hidden output", dst)
		}
	}
	return s.opts.SyncDir(s.r.Dir)
}

func (s *Stager) discard(dst string) error {
	if err := os.Remove(hiddenPath(dst)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A previous removal may have happened before a failed directory flush.
	return s.opts.SyncDir(s.r.Dir)
}
