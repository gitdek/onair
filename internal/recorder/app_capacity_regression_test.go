package recorder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/internal/spool"
)

func TestAppStopsAtTheLastRealPieceSlot(t *testing.T) {
	f := newFixture(t)
	f.record(f.app, "one|")
	d := f.app.sessions
	s := d.Snapshot()
	dir := s.Directories[s.Core.Control.Capture.ID]
	h := d.handles[dir]
	h.mu.Lock()
	defer h.mu.Unlock()
	// Seed the preceding 21,599 publications through public core transitions,
	// as in the pieces caller's boundary fixture, without 86,000 disk flushes.
	var k sessionPieceRecord
	data, err := os.ReadFile(filepath.Join(dir, "pieces.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &k); err != nil {
		t.Fatal(err)
	}
	b := pieces.New(21600, 3, "1", dir)
	for n := 1; n < 21600; n++ {
		if n > 1 {
			if err := os.Link(filepath.Join(dir, "piece-000001.mp4"), filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", n))); err != nil {
				t.Fatal(err)
			}
		}
		if !b.AcceptPiece(4000) || !b.ReportPieceFlushed(true) || !b.ReportPieceNamed(true) {
			t.Fatal("could not build the full-capacity core fixture")
		}
		k.Closures[n] = k.Closures[1]
	}
	b.Pieces = b.Pieces[:21599]
	k.Core, k.Captures[0].LastPiece = *b, 21599
	data, err = json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pieces.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.caller, err = spool.Open(dir).LoadPieces(d.piecesOptions(h))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.caller.CarryOn(); err != nil {
		t.Fatal(err)
	}
	h.mu.Unlock()
	f.app.Segment(false, fixtureMedia("last|"))
	f.app.Segment(false, fixtureMedia("too late|"))
	h.mu.Lock()
	last, err := os.ReadFile(filepath.Join(dir, "piece-021600.mp4"))
	if err != nil || !bytes.Equal(last, []byte(fixtureMovie("last|"))) {
		t.Fatalf("last closed piece changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "piece-021601.mp4")); !os.IsNotExist(err) {
		t.Fatal("App wrote beyond capacity")
	}
	if _, stops, _ := f.edge.counts(); stops != 1 {
		t.Fatalf("capacity requested %d stops", stops)
	}
	if s := h.caller.Snapshot(); s.Core.Meta.NextNumber != 21601 || !s.Core.Pieces[21599].Known || s.Core.Pieces[21599].Duration != 4000 {
		t.Fatal("the last publication was not kept through the real App path")
	}
}
