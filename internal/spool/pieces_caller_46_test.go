package spool_test

// Regression tests for #46, from the review of #44. They use the rig of the
// ratified caller tests, and call the caller directly.

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/spool"
)

func start46(t *testing.T, p *rig41, o spool.PiecesOptions) *spool.PiecesCaller {
	t.Helper()
	if o.Now == nil {
		o.Now = func() time.Time { return p.clock }
	}
	c, err := p.r.StartPieces("stable-recording-46", joined41, o)
	must41(t, err)
	return c
}

func load46(t *testing.T, p *rig41) *spool.PiecesCaller {
	t.Helper()
	c, err := p.r.LoadPieces(spool.PiecesOptions{Now: func() time.Time { return p.clock }})
	must41(t, err)
	return c
}

// media46 is piece n without the opening segment, as the host sends it.
func media46(p *rig41, n int) []byte { return p.whole[n-1][len(p.opening):] }

// names46 lists a folder, and nothing for a folder that isn't there.
func names46(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	must41(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// delivered46 checks that folder holds the recording, and nothing else,
// joined from pieces ns.
func delivered46(t *testing.T, p *rig41, c *spool.PiecesCaller, folder string, ns ...int) {
	t.Helper()
	if s := c.Snapshot(); !s.Core.Meta.HandedOver {
		t.Fatalf("not handed over: %+v, %q", s.Core.Meta, s.Detail)
	}
	if got := names46(t, folder); len(got) != 1 || got[0] != joined41 {
		t.Fatalf("%s holds %v", folder, got)
	}
	if !bytes.Equal(read41(t, filepath.Join(folder, joined41)), joinedBytes41(p, ns...)) {
		t.Fatalf("%s doesn't hold exactly the join of pieces %v", folder, ns)
	}
}

// A hand-over that failed because of its folder is tried again, by the
// person or at a launch, in the folder Run is given then. Delivery starts a
// new attempt in the folder it is given, and a retry is a new attempt. The
// folder that failed is left as it was.
func TestPiecesCallerHandoverRetryGoesToTheFolderGiven(t *testing.T) {
	for _, cause := range []string{"folder gone", "name conflict"} {
		for _, retry := range []string{"person", "launch"} {
			t.Run(cause+"/"+retry, func(t *testing.T) {
				p := new41(t)
				c := start46(t, p, spool.PiecesOptions{})
				must41(t, c.PutPiece(media46(p, 1)))
				must41(t, c.PutPiece(media46(p, 2)))
				must41(t, c.FinishCapture())
				failed := filepath.Join(t.TempDir(), "unplugged disk")
				other := []byte("someone else's recording")
				if cause == "name conflict" {
					failed = t.TempDir()
					write41(t, filepath.Join(failed, joined41), other)
				}
				if c.Run(failed) == nil {
					t.Fatal("the hand-over to a folder that fails returned no error")
				}
				if s := c.Snapshot(); s.Core.Meta.Phase != "HandoverFailed" || s.Stopped {
					t.Fatalf("not an explicit failure: %+v, stopped %v, %q", s.Core.Meta, s.Stopped, s.Detail)
				}

				chosen := t.TempDir()
				if retry == "person" {
					must41(t, c.AskRetry())
				} else {
					c = load46(t, p)
				}
				if err := c.Run(chosen); err != nil {
					t.Fatalf("the retry didn't hand over to the folder given: %v; it holds %v", err, names46(t, chosen))
				}
				delivered46(t, p, c, chosen, 1, 2)
				var record struct {
					Folder string `json:"folder"`
				}
				must41(t, json.Unmarshal(read41(t, filepath.Join(p.r.Dir, "handover.json")), &record))
				if record.Folder != chosen {
					t.Fatalf("the hand-over's record keeps folder %q, not the one given", record.Folder)
				}
				if cause == "folder gone" {
					absent41(t, failed)
				} else {
					if got := names46(t, failed); len(got) != 1 || got[0] != joined41 {
						t.Fatalf("the folder that failed holds %v", got)
					}
					if !bytes.Equal(read41(t, filepath.Join(failed, joined41)), other) {
						t.Fatal("the other file in the folder that failed changed")
					}
				}
				keptPieces41(t, p, 2)
			})
		}
	}
}

// Once a piece's naming report is saved, the piece is kept. So PutPiece
// succeeds even when letting go of its hidden copy fails: a host told it
// failed would send the piece again, and the joined recording would hold it
// twice. The next PutPiece or Run lets go of what is left, and nothing hidden
// is left once the pieces are removed.
func TestPiecesCallerNamedPieceDespiteDiscardError(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stays bool   // the hidden name is still there after the failed discard
		next  string // the call after it
	}{
		{"flush failed/PutPiece", false, "PutPiece"},
		{"hidden name stays/PutPiece", true, "PutPiece"},
		{"hidden name stays/Run", true, "Run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := new41(t)
			named, hidden := piece41(p.r, 2), hidden41(piece41(p.r, 2))
			failed := false
			c := start46(t, p, spool.PiecesOptions{Stage: spool.StageOptions{SyncDir: func(dir string) error {
				_, namedErr := os.Lstat(named)
				_, hiddenErr := os.Lstat(hidden)
				if !failed && namedErr == nil && errors.Is(hiddenErr, os.ErrNotExist) {
					// Piece 2 has its name and its hidden name was just removed:
					// this is the discard of its hidden copy, after its report.
					failed = true
					if tc.stays {
						// As when the removal itself fails.
						must41(t, os.Link(named, hidden))
					}
					return errors.New("injected directory flush failure")
				}
				return sync41(dir)
			}}})
			must41(t, c.PutPiece(media46(p, 1)))
			if err := c.PutPiece(media46(p, 2)); err != nil {
				t.Fatalf("PutPiece failed for a piece it kept: %v", err)
			}
			if !failed {
				t.Fatal("the discard of piece 2's hidden copy never failed")
			}
			s := c.Snapshot()
			if !s.Core.Pieces[1].Known || s.Core.Meta.NextNumber != 3 || s.Core.Meta.CaptureFault || s.StopReason != "" || s.Detail != "" {
				t.Fatalf("piece 2 isn't kept cleanly: %+v, stop %q, detail %q", s.Core.Meta, s.StopReason, s.Detail)
			}
			if d := saved41(t, p.r); !d.Core.Pieces[1].Known || d.Core.Meta.NextNumber != 3 || d.Detail != "" {
				t.Fatalf("piece 2's report isn't saved: %+v, detail %q", d.Core.Meta, d.Detail)
			}
			if !tc.stays {
				absent41(t, hidden)
			} else if _, err := os.Lstat(hidden); err != nil {
				t.Fatalf("setup: piece 2's hidden name isn't there: %v", err)
			}

			kept := []int{1, 2}
			if tc.next == "PutPiece" {
				must41(t, c.PutPiece(media46(p, 3)))
				absent41(t, hidden)
				kept = append(kept, 3)
			}
			must41(t, c.FinishCapture())
			must41(t, c.Run(p.folder))
			absent41(t, hidden)
			delivered46(t, p, c, p.folder, kept...)

			p.clock = p.clock.Add(72 * time.Hour)
			must41(t, c.Run(p.folder))
			if s := c.Snapshot(); s.Core.Meta.Phase != "Done" {
				t.Fatalf("removal didn't finish: %+v, %q", s.Core.Meta, s.Detail)
			}
			for _, name := range names46(t, p.r.Dir) {
				if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".mp4") && name != "init.mp4" {
					t.Fatalf("removal left %s behind", name)
				}
			}
		})
	}
}

// A joined name can't be one of the recording's own files in another letter
// case, or spelled with a long s. macOS volumes ignore case by default, and
// take a long s for an s, so there "Handover.json" is delivery's record and
// "INIT.MP4" the opening segment. Neither starting a recording nor loading
// one takes such a name, and a record saved with one is left as it is.
func TestPiecesCallerRefusesReservedJoinedNamesInAnyCase(t *testing.T) {
	// Names that only begin like the recording's own files are still taken.
	for _, name := range []string{joined41, "Done.mp4", "Handover.json.mp4", "pieces.mp4", "Piece-1.mp4"} {
		p := new41(t)
		if _, err := p.r.StartPieces("stable-recording-46", name, spool.PiecesOptions{}); err != nil {
			t.Fatalf("StartPieces refused %q: %v", name, err)
		}
	}

	refused := []string{
		"Handover.json", "HANDOVER.JSON", "handover.jſon",
		"Pieces.json", "PIECES.JSON", "pieceſ.json",
		"Done", "DONE",
		"Init.mp4", "INIT.MP4",
		"Piece-000001.mp4", "PIECE-000001.MP4", "piece-000001.MP4",
	}
	t.Run("StartPieces", func(t *testing.T) {
		for _, name := range refused {
			t.Run(name, func(t *testing.T) {
				p := new41(t)
				if _, err := p.r.StartPieces("stable-recording-46", name, spool.PiecesOptions{}); err == nil {
					t.Fatalf("StartPieces took %q as the joined name", name)
				}
				absent41(t, filepath.Join(p.r.Dir, "pieces.json"))
			})
		}
	})
	t.Run("LoadPieces", func(t *testing.T) {
		for _, name := range refused {
			t.Run(name, func(t *testing.T) {
				p := new41(t)
				c := start46(t, p, spool.PiecesOptions{})
				must41(t, c.PutPiece(media46(p, 1)))
				d := saved41(t, p.r)
				d.JoinedName = name
				seed41(t, p.r, d)
				before := read41(t, filepath.Join(p.r.Dir, "pieces.json"))
				if _, err := p.r.LoadPieces(spool.PiecesOptions{}); err == nil {
					t.Fatalf("LoadPieces took a record whose joined name is %q", name)
				}
				if !bytes.Equal(read41(t, filepath.Join(p.r.Dir, "pieces.json")), before) {
					t.Fatal("LoadPieces changed the record it refused")
				}
			})
		}
	})
}
