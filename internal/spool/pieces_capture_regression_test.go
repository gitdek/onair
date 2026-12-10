package spool_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/spool"
)

func TestCaptureEmptyFirstAttemptKeepsItsOpening(t *testing.T) {
	p := new56(t, spool.PiecesOptions{})
	first, second := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 2, 1, 19)
	begin56(t, p, 1, first)
	pause56(t, p)
	p.clock = p.clock.Add(time.Second)
	begin56(t, p, 2, second)
	put56(t, p, second, basic54(26, 0, "B"))
	want := snapshot56(t, p.c)
	p.load(t, spool.PiecesOptions{})
	must41(t, p.c.FinishCapture())
	must41(t, p.c.Run(p.folder))
	checkSamples54(t, read41(t, filepath.Join(p.folder, "meeting.mp4")), second, []frag54{basic54(626, 48000, "B")})
	if !bytes.Equal(read41(t, filepath.Join(p.r.Dir, "init.mp4")), first) || !reflect.DeepEqual(want, snapshot56(t, p.c)) {
		t.Fatal("empty first capture lost its opening or changed after joining")
	}
}

func TestCaptureUnreadableFirstRangeStillChoosesTheOpening(t *testing.T) {
	p := new56(t, spool.PiecesOptions{})
	first, second := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 2, 1, 31)
	begin56(t, p, 1, first)
	put56(t, p, first, basic54(26, 0, "A"))
	pause56(t, p)
	p.clock = p.clock.Add(time.Second)
	begin56(t, p, 2, second)
	put56(t, p, second, basic54(26, 0, "B"))
	p.load(t, spool.PiecesOptions{Stage: spool.StageOptions{OpenPiece: func(path string) (io.ReadCloser, error) {
		if filepath.Base(path) == "piece-000001.mp4" {
			return nil, os.ErrNotExist
		}
		return os.Open(path)
	}}})
	must41(t, p.c.FinishCapture())
	must41(t, p.c.Run(p.folder))
	checkSamples54(t, read41(t, filepath.Join(p.folder, "meeting.mp4")), first, []frag54{basic54(653, 50160, "B")})
	s := p.c.Snapshot()
	if !s.Core.Pieces[0].Omitted || s.Core.Pieces[0].Gap != 2 || len(s.Closures) != 2 || len(s.Captures) != 2 {
		t.Fatal("unreadable first range changed the core's gap or capture evidence")
	}
}

func TestCapturePendingEvidenceMustValidateBeforeRecovery(t *testing.T) {
	for _, field := range []string{"Number", "Attempt", "At", "EndTimescale"} {
		t.Run(field, func(t *testing.T) {
			p := new56(t, spool.PiecesOptions{Boundary: func(at string) error {
				if at == "after-publish-piece" {
					return cut56
				}
				return nil
			}})
			op := opening54(tracks54(), 1, 0, 0)
			begin56(t, p, 1, op)
			if err := p.c.PutPiece(piece54(op, basic54(26, 0, "A"))[len(op):]); !errors.Is(err, cut56) {
				t.Fatal(err)
			}
			path := filepath.Join(p.r.Dir, "pieces.json")
			var k map[string]any
			must41(t, json.Unmarshal(read41(t, path), &k))
			pending := k["pending"].(map[string]any)
			if field == "Number" {
				pending[field] = 2
			} else {
				cl := pending["Closure"].(map[string]any)
				switch field {
				case "Attempt":
					cl[field] = 99
				case "At":
					cl[field] = time.Time{}.Format(time.RFC3339Nano)
				case "EndTimescale":
					cl[field] = 0
				}
			}
			data, err := json.Marshal(k)
			must41(t, err)
			write41(t, path, data)
			before, calls := tree56(t, p.r.Dir), 0
			_, err = p.r.LoadPieces(spool.PiecesOptions{Boundary: func(string) error { calls++; return nil }})
			if err == nil || calls != 0 || !reflect.DeepEqual(before, tree56(t, p.r.Dir)) {
				t.Fatal("invalid pending evidence allowed reconciliation or a write")
			}
		})
	}
}
