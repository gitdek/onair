package recorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestAppLegacyJoinedEndReplaysWithoutItsOpening(t *testing.T) {
	for _, opening := range []string{"missing", "damaged"} {
		t.Run(opening, func(t *testing.T) {
			p := new49(t)
			must45(t, p.open(SessionOptions{Display: func(n SessionNotice) error {
				if n.Kind == "end" {
					return cut49
				}
				return nil
			}}))
			p.wait()
			id, dir := p.start()
			op := read45(t, filepath.Join("..", "spool", "testdata", "writer", "init.mp4"))
			whole := read45(t, filepath.Join("..", "spool", "testdata", "writer", "piece-000001.mp4"))
			p.app.Segment(true, op)
			p.app.Segment(false, whole[len(op):])
			p.app.Menu(Stop)
			p.app.Event(Finished, "the original saved writer detail")
			if err := wait49(p.d); !errors.Is(err, cut49) {
				t.Fatalf("did not interrupt end acknowledgement: %v", err)
			}
			want := SessionNotice(saved45(t, p.root).Ends[id])
			for _, path := range []string{filepath.Join(p.root, "session.json"), filepath.Join(dir, "pieces.json")} {
				var k map[string]json.RawMessage
				must45(t, json.Unmarshal(read45(t, path), &k))
				k["version"] = json.RawMessage("1")
				for _, field := range []string{"captureIntents", "captures", "closures", "lastClosedAt", "pending"} {
					delete(k, field)
				}
				json45(t, path, k)
			}
			path := filepath.Join(dir, "init.mp4")
			if opening == "missing" {
				must45(t, os.Remove(path))
			} else {
				write45(t, path, []byte("damaged legacy opening"))
			}
			p.time(epoch49.Add(time.Hour))
			must45(t, p.open(SessionOptions{}))
			p.wait()
			if got := p.endNotice(id); !reflect.DeepEqual(got, want) {
				t.Fatalf("legacy recovery changed the saved end: got %+v, want %+v", got, want)
			}
			if !bytes.Equal(read45(t, want.Path), whole) || !bytes.Equal(read45(t, filepath.Join(dir, "piece-000001.mp4")), whole) {
				t.Fatal("legacy recovery changed named media")
			}
			if starts, stops, _, _ := p.edge.counts(); starts != 0 || stops != 0 {
				t.Fatal("legacy recovery restarted capture")
			}
			e := evidenceApp56(t, dir)
			if len(e.Captures) != 1 || len(e.Captures[0].Opening) != 0 || e.Captures[0].TimingKnown || e.Captures[0].OffsetTicks != 0 || !e.LastClosedAt.IsZero() || !e.Closures[1].At.IsZero() {
				t.Fatal("legacy recovery manufactured historical capture evidence")
			}
			if len(saved45(t, p.root).Ends) != 0 || len(saved45(t, p.root).CaptureIntents) != 0 {
				t.Fatal("replayed end was not durably acknowledged")
			}
			p.time(epoch49.Add(2 * time.Hour))
			must45(t, p.open(SessionOptions{}))
			p.wait()
			if len(p.notes("end")) != 0 || !reflect.DeepEqual(e, evidenceApp56(t, dir)) || len(movieNames49(t, p.out)) != 1 {
				t.Fatal("fresh launch repeated the end, changed evidence or duplicated delivery")
			}
			if opening == "missing" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("recovery recreated the unavailable opening: %v", err)
				}
			} else if string(read45(t, path)) != "damaged legacy opening" {
				t.Fatal("recovery changed the legacy opening bytes")
			}
		})
	}
}
