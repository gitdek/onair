package spool_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gitdek/onair/internal/spool"
)

func piecesRegressionRecording(t *testing.T) (*spool.Recording, []byte) {
	t.Helper()
	r, err := spool.Create(t.TempDir(), "recording")
	if err != nil {
		t.Fatal(err)
	}
	opening, err := os.ReadFile(filepath.Join("testdata", "writer", "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(filepath.Join("testdata", "writer", "piece-000001.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PutOpening(opening); err != nil {
		t.Fatal(err)
	}
	return r, whole[len(opening):]
}

func TestPiecesCallerRefusedLinkInterruptedBeforeReport(t *testing.T) {
	for _, output := range []string{"piece", "join"} {
		t.Run(output, func(t *testing.T) {
			r, media := piecesRegressionRecording(t)
			name := "joined.mp4"
			point := "publish-join"
			if output == "piece" {
				name, point = "piece-000001.mp4", "publish-piece"
			}
			foreign := []byte("keep this foreign file")
			cut := errors.New("interrupted before refusal report")
			c, err := r.StartPieces("identity", "joined.mp4", spool.PiecesOptions{Boundary: func(at string) error {
				if at == "before-"+point {
					return os.WriteFile(filepath.Join(r.Dir, name), foreign, 0o600)
				}
				if at == "after-"+point {
					return cut
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			err = c.PutPiece(media)
			if output == "join" {
				if err != nil {
					t.Fatal(err)
				}
				if err := c.FinishCapture(); err != nil {
					t.Fatal(err)
				}
				err = c.Run(t.TempDir())
			}
			if !errors.Is(err, cut) {
				t.Fatalf("did not interrupt the refusal: %v", err)
			}
			c, err = r.LoadPieces(spool.PiecesOptions{})
			if err != nil {
				t.Fatal(err)
			}
			folder := t.TempDir()
			_ = c.Run(folder)
			s := c.Snapshot()
			if s.Core.Meta.HandedOver || output == "piece" && s.Core.Pieces[0].Known {
				t.Fatal("recovery accepted a foreign publication")
			}
			got, err := os.ReadFile(filepath.Join(r.Dir, name))
			if err != nil || !bytes.Equal(got, foreign) {
				t.Fatalf("foreign output changed: %q %v", got, err)
			}
			entries, err := os.ReadDir(folder)
			if err != nil || len(entries) != 0 {
				t.Fatalf("foreign output reached delivery: %v %v", entries, err)
			}
		})
	}
}

func TestPiecesCallerNamedEvidenceDiscardAtLaunch(t *testing.T) {
	r, media := piecesRegressionRecording(t)
	cut := errors.New("interrupted after naming report")
	c, err := r.StartPieces("identity", "joined.mp4", spool.PiecesOptions{Boundary: func(at string) error {
		if at == "before-discard-piece" {
			return cut
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutPiece(media); !errors.Is(err, cut) {
		t.Fatalf("did not interrupt evidence disposal: %v", err)
	}
	c, err = r.LoadPieces(spool.PiecesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Run(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(r.Dir, ".piece-000001.mp4.part")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hidden publication evidence remains: %v", err)
	}
	if !c.Snapshot().Core.Pieces[0].Known {
		t.Fatal("discard forgot the named piece")
	}
	if err := c.CarryOn(); err != nil {
		t.Fatal(err)
	}
	if err := c.PutPiece(media); err != nil {
		t.Fatal(err)
	}
	if c.Snapshot().Core.Meta.NextNumber != 3 {
		t.Fatal("capture reused a named number")
	}
}

func TestPiecesCallerInvalidRecordRemainsUnchanged(t *testing.T) {
	for _, field := range []string{"version", "joinedName", "core"} {
		t.Run(field, func(t *testing.T) {
			r, _ := piecesRegressionRecording(t)
			if _, err := r.StartPieces("identity", "joined.mp4", spool.PiecesOptions{}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(r.Dir, "pieces.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var record map[string]any
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatal(err)
			}
			switch field {
			case "version":
				record[field] = 3
			case "joinedName":
				record[field] = "handover.json"
			case "core":
				record[field].(map[string]any)["Limit"] = 0
			}
			data, err = json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := r.LoadPieces(spool.PiecesOptions{}); err == nil {
				t.Fatal("invalid record accepted")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, after) {
				t.Fatalf("invalid record replaced: %v", err)
			}
		})
	}
}
