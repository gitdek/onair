package recorder

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

func sessionValidationFiles(t *testing.T, roots ...string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	for _, root := range roots {
		must45(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			files[path] = nil
			if !entry.IsDir() {
				files[path] = read45(t, path)
			}
			return nil
		}))
	}
	return files
}

func sessionValidationRefused(t *testing.T, p *rig45) {
	t.Helper()
	before := sessionValidationFiles(t, p.root, p.folder)
	var mu sync.Mutex
	var calls []string
	called := func(name string) {
		mu.Lock()
		calls = append(calls, name)
		mu.Unlock()
	}
	app := New(nil, Config{}, p.root, "", "", nil)
	d, err := app.OpenSessions(SessionOptions{
		Now:       func() time.Time { return epoch45 },
		Folder:    func() string { called("folder"); return p.folder },
		Capture:   func(SessionToken, int, Config) { called("capture") },
		Preflight: func(SessionToken, Config) { called("preflight") },
		Display:   func(SessionNotice) error { called("display"); return nil },
		Quit:      func() { called("quit") },
		Legacy:    func(string) error { called("legacy"); return nil },
		Pieces: func(int, string) spool.PiecesOptions {
			called("pieces")
			return spool.PiecesOptions{}
		},
		Finish: func(_ int, run func() error) error { called("finish"); return run() },
		Boundary: func(point string) error {
			called(point)
			return nil
		},
	})
	if err == nil {
		t.Error("invalid record was not refused at open")
	}
	if d != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Wait(ctx)
	}
	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	if len(got) != 0 {
		t.Errorf("invalid record allowed saves or callbacks: %v", got)
	}
	if after := sessionValidationFiles(t, p.root, p.folder); !reflect.DeepEqual(before, after) {
		t.Error("refused open changed existing bytes or directory contents")
	}
}

func TestSessionsIncompleteRecordsLeaveFilesUnchanged(t *testing.T) {
	tests := []struct {
		name, field, value string
	}{
		{name: "empty-object", value: "{}"},
		{name: "null-record", value: "null"},
	}
	for _, field := range []string{"version", "capacity", "retryLimit", "nextID", "launch", "records", "queue", "directories", "selections", "reasons", "ends", "captureIntents"} {
		tests = append(tests, struct{ name, field, value string }{"missing-" + field, field, ""},
			struct{ name, field, value string }{"null-" + field, field, "null"})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			p := new45(t)
			p.opts.Boundary = func(point string) error {
				if point == "before-display" {
					return cut45
				}
				return nil
			}
			p.open()
			id, token, _ := p.live(1)
			must45(t, p.d.Stop(0, ""))
			_ = p.d.Report(token, Finished, "keep these end words")
			if err := wait45(p.d); !errors.Is(err, cut45) {
				t.Fatalf("end display was not interrupted: %v", err)
			}
			if k := saved45(t, p.root); k.Records[id].Phase != session.EndedPhase || k.NextID != id+1 || len(k.Ends) != 1 {
				t.Fatal("fixture has no pending end or next identity")
			}
			path := filepath.Join(p.root, "session.json")
			data := []byte(test.value)
			if test.field != "" {
				var record map[string]json.RawMessage
				must45(t, json.Unmarshal(read45(t, path), &record))
				if test.value == "" {
					delete(record, test.field)
				} else {
					record[test.field] = json.RawMessage(test.value)
				}
				var err error
				data, err = json.Marshal(record)
				must45(t, err)
			}
			write45(t, path, data)
			sessionValidationRefused(t, p)
		})
	}
}

func TestSessionsInvalidPiecesFieldsLeaveFilesUnchanged(t *testing.T) {
	for _, test := range []struct {
		name, field, value string
	}{
		{"detail", "detail", "42"},
		{"stop-reason", "stopReason", "42"},
		{"stopped", "stopped", `"yes"`},
		{"pieces-name", "joinedName", `"pieceſ.json"`},
		{"handover-name", "joinedName", `"handover.jſon"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := new45(t)
			p.open()
			_, first, _ := p.live(1)
			p.end(first)
			// The valid earlier recording must also stay untouched when the
			// later record cannot be decoded by the pieces caller.
			_, _, dir := p.live(1)
			path := filepath.Join(dir, "pieces.json")
			var record map[string]json.RawMessage
			must45(t, json.Unmarshal(read45(t, path), &record))
			record[test.field] = json.RawMessage(test.value)
			json45(t, path, record)
			sessionValidationRefused(t, p)
		})
	}
}
