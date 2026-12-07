package recorder

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

func TestAppLateMicrophoneReplyBelongsToCancelledSession(t *testing.T) {
	for _, test := range []struct {
		name       string
		late, next Event
		microphone bool
	}{
		{"late-allow", MicrophoneAllowed, MicrophoneRefused, false},
		{"late-refusal", MicrophoneRefused, MicrophoneAllowed, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := new49(t)
			p.config.Microphone = true
			must45(t, p.open(SessionOptions{}))
			defer func() { _ = wait49(p.d) }()
			p.wait()
			p.app.Menu(Start)
			p.app.Menu(Stop)
			p.wait()
			if n := p.endNotice(1); !n.Result.Empty || !strings.Contains(n.Text, "cancelled") {
				t.Fatalf("cancelled request did not end: %+v", n)
			}
			p.time(epoch49.Add(time.Second))
			p.app.Menu(Start)
			if k := saved45(t, p.root); k.NextID != 3 || k.Records[2].Phase != session.Starting {
				t.Fatal("new session was not accepted while the old reply was outstanding")
			}
			if starts, stops, asks, _ := p.edge.counts(); starts != 0 || stops != 0 || asks != 1 {
				t.Fatal("App overlapped untagged microphone requests")
			}
			p.app.Event(test.late, "")
			if starts, stops, asks, _ := p.edge.counts(); starts != 0 || stops != 0 || asks != 2 {
				t.Fatal("late reply started capture instead of asking for the new session")
			}
			if show, _ := p.edge.view(); show.Recording || show.Note != askingNote {
				t.Fatalf("late reply changed the new session's microphone wait: %+v", show)
			}
			p.app.Event(test.next, "")
			if configs := p.edge.configs(); len(configs) != 1 || configs[0].Microphone != test.microphone {
				t.Fatalf("capture did not use its own microphone answer: %+v", configs)
			}
			p.app.Event(Started, "")
			p.feed(1)
			p.end()
			n := p.endNotice(2)
			if n.Result.Outcome != session.Handed || strings.Contains(n.Text, "microphone wasn't recorded") == test.microphone {
				t.Fatalf("new session's end inherited the old reply: %+v", n)
			}
		})
	}
}

func TestAppInvalidImportDestinationsWithholdEffects(t *testing.T) {
	for _, test := range []struct {
		name, destination string
	}{
		{"empty", ""},
		{"pieces-record", "pieces.json"},
		{"pieces-case", "PIECES.JSON"},
		{"pieces-fold", "pieceſ.json"},
		{"handover-record", "handover.json"},
		{"handover-case", "HANDOVER.JSON"},
		{"handover-fold", "handover.jſon"},
		{"done", "done"},
		{"done-case", "DONE"},
		{"opening", "init.mp4"},
		{"opening-case", "INIT.MP4"},
		{"piece", "piece-000001.mp4"},
		{"piece-case", "PIECE-000001.MP4"},
		{"hidden", ".joined.mp4"},
		{"dot", "."},
		{"parent", ".."},
		{"relative", "../joined.mp4"},
		{"separator", "folder/joined.mp4"},
		{"backslash", "folder\\joined.mp4"},
		{"nul", "joined\x00.mp4"},
		{"mismatched-intent", "another recording.mp4"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := new49(t)
			r, _ := legacy49(t, p.root, "2026-12-02 10.00.00", 1)
			write45(t, filepath.Join(r.Dir, ".piece-000002.mp4.part"), []byte("unfinished"))
			point := "pieces/1/before-save"
			if test.name == "mismatched-intent" {
				point = "pieces/1/after-save"
			}
			must45(t, p.open(SessionOptions{Boundary: func(name string) error {
				if name == point {
					return cut49
				}
				return nil
			}}))
			if err := wait49(p.d); !errors.Is(err, cut49) {
				t.Fatalf("import did not stop at its first pieces save: %v", err)
			}
			path := filepath.Join(p.root, "session.json")
			var k sessionRecord
			must45(t, json.Unmarshal(read45(t, path), &k))
			if k.Imports[1] == "" || k.Directories[1] != r.Dir {
				t.Fatal("fixture has no durable import intent")
			}
			k.Imports[1] = test.destination
			json45(t, path, k)
			// A healthy earlier directory must also stay untouched, including
			// its open remnant, when a later import record is invalid.
			healthy, _ := legacy49(t, p.root, "2026-12-01 10.00.00", 1)
			write45(t, filepath.Join(healthy.Dir, ".piece-000002.mp4.part"), []byte("unfinished"))
			before := sessionValidationFiles(t, p.root, p.out)
			var mu sync.Mutex
			var boundaries []string
			err := p.open(SessionOptions{Boundary: func(point string) error {
				mu.Lock()
				boundaries = append(boundaries, point)
				mu.Unlock()
				return nil
			}})
			if err == nil {
				t.Error("invalid import destination was not refused at open")
			}
			p.app.Launched()
			p.app.Menu(Start)
			p.app.Tidy()
			if p.d != nil {
				_ = wait49(p.d)
			}
			mu.Lock()
			got := append([]string(nil), boundaries...)
			mu.Unlock()
			if len(got) != 0 {
				t.Errorf("invalid import destination allowed saves or effects: %v", got)
			}
			if starts, stops, asks, quits := p.edge.counts(); starts != 0 || stops != 0 || asks != 0 || quits != 0 {
				t.Error("invalid import destination allowed capture effects")
			}
			if after := sessionValidationFiles(t, p.root, p.out); !reflect.DeepEqual(before, after) {
				t.Error("invalid import destination changed existing bytes or directory contents")
			}
		})
	}
}
