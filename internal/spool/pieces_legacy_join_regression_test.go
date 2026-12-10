package spool_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/spool"
)

func legacyJoinedRecord(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "pieces.json")
	var k map[string]json.RawMessage
	must41(t, json.Unmarshal(read41(t, path), &k))
	k["version"] = json.RawMessage("1")
	for _, field := range []string{"captures", "closures", "lastClosedAt", "pending"} {
		delete(k, field)
	}
	data, err := json.Marshal(k)
	must41(t, err)
	write41(t, path, data)
}

func TestLegacyJoinedRecoveryWithoutItsOpening(t *testing.T) {
	for _, point := range []string{"after-publish-join", "before-discard-join", "before-handover", "after-handover", "retained", "before-remove-piece", "done"} {
		for _, opening := range []string{"missing", "damaged", "directory"} {
			t.Run(point+"/"+opening, func(t *testing.T) {
				p := new41(t)
				opts := spool.PiecesOptions{Now: func() time.Time { return p.clock }, Boundary: func(at string) error {
					if at == point {
						return killed41
					}
					return nil
				}}
				c, err := p.r.StartPieces("legacy-joined", joined41, opts)
				must41(t, err)
				must41(t, c.PutPiece(p.whole[0][len(p.opening):]))
				must41(t, c.FinishCapture())
				err = c.Run(p.folder)
				elapsed := point == "before-remove-piece" || point == "done"
				if elapsed {
					must41(t, err)
					p.clock = p.clock.Add(72 * time.Hour)
					err = c.Run(p.folder)
				}
				if point == "retained" || point == "done" {
					must41(t, err)
				} else if !errors.Is(err, killed41) {
					t.Fatalf("did not stop at %s: %v", point, err)
				}
				legacyJoinedRecord(t, p.r.Dir)
				path := filepath.Join(p.r.Dir, "init.mp4")
				if opening == "damaged" {
					write41(t, path, []byte("damaged legacy opening"))
				} else {
					must41(t, os.Remove(path))
					if opening == "directory" {
						must41(t, os.Mkdir(path, 0o700))
					}
				}
				p.clock = p.clock.Add(time.Hour)
				opts.Boundary = func(at string) error {
					switch at {
					case "before-prepare-join", "before-write-opening", "before-publish-opening", "before-discard-opening":
						return errors.New("already joined recovery tried to use source media: " + at)
					}
					return nil
				}
				for i := 0; i < 2; i++ {
					c, err = p.r.LoadPieces(opts)
					must41(t, err)
					s := c.Snapshot()
					if len(s.Captures) != 1 || s.Captures[0].FirstPiece != 1 || s.Captures[0].LastPiece != 1 || len(s.Captures[0].Opening) != 0 || s.Captures[0].TimingKnown || !s.Captures[0].RequestedAt.IsZero() || !s.LastClosedAt.IsZero() {
						t.Fatal("legacy upgrade invented unavailable opening or timing evidence")
					}
					fraction56(t, s.Captures[0].OffsetTicks, s.Captures[0].OffsetTimescale, 0, 1)
					if cl := s.Closures[1]; len(s.Closures) != 1 || cl.Attempt != 1 || !cl.At.IsZero() || cl.EndTimescale != 0 || cl.EndTicks != 0 {
						t.Fatal("legacy upgrade lost a closure or invented an endpoint")
					}
				}
				must41(t, c.Run(p.folder))
				if !c.Snapshot().Core.Meta.HandedOver || !bytes.Equal(read41(t, filepath.Join(p.folder, joined41)), p.whole[0]) {
					t.Fatal("legacy recovery lost the published join")
				}
				delivered, err := os.Stat(filepath.Join(p.folder, joined41))
				must41(t, err)
				if !elapsed {
					var hand struct {
						HandedOver time.Time `json:"handedOver"`
					}
					must41(t, json.Unmarshal(read41(t, filepath.Join(p.r.Dir, "handover.json")), &hand))
					if hand.HandedOver.IsZero() {
						t.Fatal("delivery has no retention anchor")
					}
					p.clock = hand.HandedOver.Add(72*time.Hour - time.Nanosecond)
					must41(t, c.Run(p.folder))
					if !bytes.Equal(read41(t, piece41(p.r, 1)), p.whole[0]) {
						t.Fatal("legacy upgrade changed media before retention elapsed")
					}
					p.clock = p.clock.Add(time.Nanosecond)
					must41(t, c.Run(p.folder))
				}
				absent41(t, piece41(p.r, 1))
				c, err = p.r.LoadPieces(opts)
				must41(t, err)
				must41(t, c.Run(p.folder))
				after, err := os.Stat(filepath.Join(p.folder, joined41))
				must41(t, err)
				if c.Snapshot().Core.Meta.Phase != "Done" || !os.SameFile(delivered, after) || !bytes.Equal(read41(t, filepath.Join(p.folder, joined41)), p.whole[0]) {
					t.Fatal("legacy cleanup changed the delivery or did not finish")
				}
				switch opening {
				case "missing":
					absent41(t, path)
				case "damaged":
					if string(read41(t, path)) != "damaged legacy opening" {
						t.Fatal("recovery rewrote the damaged legacy opening")
					}
				case "directory":
					info, err := os.Stat(path)
					must41(t, err)
					if !info.IsDir() {
						t.Fatal("recovery changed the unavailable opening path")
					}
				}
			})
		}
	}
}

func TestMissingLegacyOpeningRequiresAReportedOrProvenJoin(t *testing.T) {
	for _, state := range []string{"capture", "unnamed-join", "foreign-join"} {
		t.Run(state, func(t *testing.T) {
			p := new41(t)
			c, err := p.r.StartPieces("legacy-unjoined", joined41, spool.PiecesOptions{Boundary: func(at string) error {
				if at == "before-publish-join" {
					return killed41
				}
				return nil
			}})
			must41(t, err)
			must41(t, c.PutPiece(p.whole[0][len(p.opening):]))
			if state != "capture" {
				must41(t, c.FinishCapture())
				if err := c.Run(p.folder); !errors.Is(err, killed41) {
					t.Fatal(err)
				}
				if state == "foreign-join" {
					write41(t, filepath.Join(p.r.Dir, joined41), p.whole[0])
				}
			}
			legacyJoinedRecord(t, p.r.Dir)
			must41(t, os.Remove(filepath.Join(p.r.Dir, "init.mp4")))
			before, calls := tree56(t, p.r.Dir), 0
			_, err = p.r.LoadPieces(spool.PiecesOptions{Boundary: func(string) error { calls++; return nil }})
			if err == nil || calls != 0 || !reflect.DeepEqual(before, tree56(t, p.r.Dir)) {
				t.Fatal("unjoined legacy recording accepted missing capture evidence or changed files")
			}
		})
	}
}

func TestJoinedTimedCaptureStillRequiresItsSavedOpening(t *testing.T) {
	p := new56(t, spool.PiecesOptions{})
	op := opening54(tracks54(), 1, 0, 0)
	begin56(t, p, 1, op)
	put56(t, p, op, basic54(26, 0, "A"))
	must41(t, p.c.FinishCapture())
	must41(t, p.c.Run(p.folder))
	path := filepath.Join(p.r.Dir, "pieces.json")
	var k map[string]any
	must41(t, json.Unmarshal(read41(t, path), &k))
	k["captures"].([]any)[0].(map[string]any)["Opening"] = nil
	data, err := json.Marshal(k)
	must41(t, err)
	write41(t, path, data)
	before, calls := tree56(t, p.r.Dir), 0
	_, err = p.r.LoadPieces(spool.PiecesOptions{Boundary: func(string) error { calls++; return nil }})
	if err == nil || calls != 0 || !reflect.DeepEqual(before, tree56(t, p.r.Dir)) {
		t.Fatal("legacy compatibility weakened validation of timed captures")
	}
}
