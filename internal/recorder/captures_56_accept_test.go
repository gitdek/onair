package recorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
)

// Ordinary App and independent SessionDriver use the same capture bookkeeping.
// Before a capture-start effect, session.json version 2 keeps captureIntents,
// indexed by session ID, containing Token, RequestedAt, Selection and
// TargetKnown as below. This intent precedes the corresponding BeginCapture
// save in pieces.json. Configure keeps actual microphone/target fallback
// selection without inventing another session/core attempt. Capture intent
// survives recovery until the existing end acknowledgement releases its owner.
// Version-1 session records have unknown missing evidence, remain finishable
// and retain their saved end text. The restart limit stays exactly zero.
//
// Opening callbacks go through PiecesCaller.PutOpening; complete-piece bounds
// use that caller's CURRENT opening and keep current post-piece disk readings.
// Whole-record writes use the existing session/* and pieces/ID/* save seams;
// any new disk effects are bracketed too. A stopped handle authorizes nothing.
// Session recovery validates ALL new metadata and references read-only before
// it saves any launch record, reconciles a piece, or dispatches any callback.
// An outer intent legitimately ahead of pieces at a save cut is not corruption.
//
// The named existing test edits preserve behavior: update version assertions,
// retain newly written fields when adapters rewrite records, use an unsupported
// version (not 2) in corruption fixtures, and supply actual stsd/codec setup in
// recorder_test.go's and sessions_accept_test.go's synthetic openings. Preserve
// their timestamps, durations, bytes-as-constructed, closure causes, FIFO and
// fault expectations. Extend their existing dynamic sweeps for any new seams;
// do not replace original writer fixtures, reduce sweep coverage, enable
// restarts, or relax existing preservation tests in other files.

type appCapture56 struct {
	Attempt               int
	FirstPiece, LastPiece int
	Opening               []byte
	OffsetTicks           uint64
	OffsetTimescale       uint32
	RequestedAt           time.Time
	StartedAt             time.Time
	InterruptionStart     time.Time
	InterruptionDuration  time.Duration
	TimingKnown           bool
}

type appClosure56 struct {
	Attempt      int
	At           time.Time
	EndTicks     uint64
	EndTimescale uint32
}

type appEvidence56 struct {
	Captures     []appCapture56       `json:"captures"`
	Closures     map[int]appClosure56 `json:"closures"`
	LastClosedAt time.Time            `json:"lastClosedAt"`
}

type appIntent56 struct {
	Token       SessionToken
	RequestedAt time.Time
	Selection   Config
	TargetKnown bool
}

type appSession56 struct {
	Version        int                 `json:"version"`
	CaptureIntents map[int]appIntent56 `json:"captureIntents"`
}

func evidenceApp56(t *testing.T, dir string) appEvidence56 {
	t.Helper()
	var k appEvidence56
	must45(t, json.Unmarshal(read45(t, filepath.Join(dir, "pieces.json")), &k))
	if len(k.Captures) == 0 {
		t.Fatal("App wrote pieces without durable capture metadata")
	}
	return k
}

func sessionApp56(t *testing.T, root string) appSession56 {
	t.Helper()
	var k appSession56
	must45(t, json.Unmarshal(read45(t, filepath.Join(root, "session.json")), &k))
	if k.Version != 2 || k.CaptureIntents == nil {
		t.Fatal("App has no version-2 durable capture intents")
	}
	return k
}

func TestApp56CaptureEvidence(t *testing.T) {
	p := new49(t)
	started := false
	must45(t, p.open(SessionOptions{Boundary: func(at string) error {
		if at == "pieces/1/after-save" {
			outer := saved45(t, p.root)
			if dir := outer.Directories[1]; dir != "" {
				var pc appEvidence56
				b, err := os.ReadFile(filepath.Join(dir, "pieces.json"))
				if err != nil {
					return err
				}
				if err = json.Unmarshal(b, &pc); err != nil {
					return err
				}
				if len(pc.Captures) != 0 && !pc.Captures[0].RequestedAt.IsZero() {
					var k appSession56
					b, err = os.ReadFile(filepath.Join(p.root, "session.json"))
					if err != nil {
						return err
					}
					if err = json.Unmarshal(b, &k); err != nil {
						return err
					}
					i, ok := k.CaptureIntents[1]
					if !ok || i.Token.ID != 1 || i.Token.Attempt != pc.Captures[0].Attempt || !i.RequestedAt.Equal(pc.Captures[0].RequestedAt) {
						return errors.New("pieces capture save preceded the outer session intent")
					}
				}
			}
		}
		if at != "before-capture-start" {
			return nil
		}
		var k appSession56
		b, err := os.ReadFile(filepath.Join(p.root, "session.json"))
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &k); err != nil {
			return err
		}
		i, ok := k.CaptureIntents[1]
		if k.Version != 2 || !ok || i.Token.ID != 1 || i.Token.Attempt != 1 || i.Token.Launch == 0 || !i.TargetKnown || !i.RequestedAt.Equal(epoch49) {
			return errors.New("capture-start preceded durable token, time and target evidence")
		}
		var pc appEvidence56
		outer := saved45(t, p.root)
		b, err = os.ReadFile(filepath.Join(outer.Directories[1], "pieces.json"))
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &pc); err != nil {
			return err
		}
		if len(pc.Captures) != 1 || pc.Captures[0].Attempt != 1 || !pc.Captures[0].RequestedAt.Equal(i.RequestedAt) {
			return errors.New("capture-start preceded pieces boundary intent")
		}
		started = true
		return nil
	}}))
	p.wait()
	id, dir := p.start()
	if !started {
		t.Fatal("capture-start boundary was not observed")
	}
	i := sessionApp56(t, p.root).CaptureIntents[id]
	if i.Selection != p.d.Snapshot().Selections[id] {
		t.Fatal("saved capture target differs from the actual request")
	}
	op := read45(t, filepath.Join("..", "spool", "testdata", "writer", "init.mp4"))
	whole := read45(t, filepath.Join("..", "spool", "testdata", "writer", "piece-000001.mp4"))
	p.time(epoch49.Add(time.Second))
	p.app.Segment(true, op)
	p.time(epoch49.Add(3 * time.Second))
	p.app.Segment(false, whole[len(op):])
	e := evidenceApp56(t, dir)
	if len(e.Captures) != 1 || !e.Captures[0].TimingKnown || e.Captures[0].FirstPiece != 1 || e.Captures[0].LastPiece != 1 || !bytes.Equal(e.Captures[0].Opening, op) || !e.Captures[0].StartedAt.Equal(epoch49.Add(time.Second)) {
		t.Fatalf("ordinary capture evidence: %+v", e)
	}
	if !e.LastClosedAt.Equal(epoch49.Add(3*time.Second)) || e.Closures[1].Attempt != 1 || !e.Closures[1].At.Equal(e.LastClosedAt) || e.Closures[1].EndTimescale == 0 {
		t.Fatal("App did not keep the real closed piece's clock and media endpoint")
	}
	p.app.Menu(Stop)
	p.time(epoch49.Add(4 * time.Second))
	last := read45(t, filepath.Join("..", "spool", "testdata", "writer", "piece-000002.mp4"))
	p.app.Segment(false, last[len(op):])
	p.app.Event(Finished, "")
	p.wait()
	n := p.endNotice(id)
	if n.Result.Outcome != session.Handed || len(n.Gaps) != 0 || !bytes.Equal(read45(t, n.Path), append(append([]byte(nil), whole...), last[len(op):]...)) {
		t.Fatal("capture metadata changed ordinary final-piece delivery")
	}
	e = evidenceApp56(t, dir)
	if len(e.Closures) != 2 || !e.LastClosedAt.Equal(epoch49.Add(4*time.Second)) {
		t.Fatal("final piece did not keep its own closure time")
	}
	p.time(epoch49.Add(time.Hour))
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if starts, stops, _, _ := p.edge.counts(); starts != 0 || stops != 0 {
		t.Fatal("metadata enabled automatic restart")
	}
	if p.d.Snapshot().Core.Control.RetryLimit != 0 || !reflect.DeepEqual(e, evidenceApp56(t, dir)) || len(p.notes("end")) != 0 {
		t.Fatal("launch changed evidence or repeated the acknowledged end")
	}
}

func TestApp56CurrentOpeningBound(t *testing.T) {
	p := new49(t)
	reads := 0
	must45(t, p.open(SessionOptions{FreeSpace: func(string) (int64, error) { reads++; return 30_000_000_000, nil }}))
	p.wait()
	_, dir := p.start()
	op := read45(t, filepath.Join("..", "spool", "testdata", "writer", "init.mp4"))
	whole := read45(t, filepath.Join("..", "spool", "testdata", "writer", "piece-000001.mp4"))
	p.app.Segment(true, op)
	p.app.Segment(false, whole[len(op):])
	_ = evidenceApp56(t, dir) // fails on base before the test-only second capture
	// Exercise the caller's second-capture capability without enabling session
	// restart policy. No edge Start is asked for by this test setup.
	h := p.d.handles[dir]
	h.mu.Lock()
	x, ok := any(h.caller).(interface {
		BeginCapture(int) error
		PutOpening([]byte) error
	})
	if !ok {
		h.mu.Unlock()
		t.Fatal("caller has no capture-aware opening API")
	}
	must45(t, h.caller.CaptureEnded())
	must45(t, h.caller.Run(p.out))
	p.time(epoch49.Add(time.Second))
	must45(t, x.BeginCapture(2))
	must45(t, h.caller.CarryOn())
	h.mu.Unlock()
	// A legal larger opening, different from init.mp4, makes the complete
	// piece exceed the bound although the old opening would have fitted it.
	larger := append(append([]byte(nil), op...), atom45("free", make([]byte, 2048))...)
	p.app.Segment(true, larger)
	e := evidenceApp56(t, dir)
	if len(e.Captures) != 2 || !bytes.Equal(e.Captures[1].Opening, larger) {
		t.Fatal("App did not save the current capture's opening")
	}
	beforeReads := reads
	fragment := make([]byte, 64_000_000-len(op))
	p.app.Segment(false, fragment)
	if reads != beforeReads+1 {
		t.Fatal("complete-piece refusal lost the existing post-piece disk reading")
	}
	if _, stops, _, _ := p.edge.counts(); stops != 1 {
		t.Fatal("oversized current complete piece did not request one ordinary Stop")
	}
	for _, name := range []string{"piece-000002.mp4", ".piece-000002.mp4.part"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("oversized replacement staged media: %s: %v", name, err)
		}
	}
	if !bytes.Equal(read45(t, filepath.Join(dir, "init.mp4")), op) || !bytes.Equal(read45(t, filepath.Join(dir, "piece-000001.mp4")), whole) {
		t.Fatal("new opening changed previously named media")
	}
	p.app.Event(Finished, "")
	p.wait()
	n := p.endNotice(1)
	if n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "64") || !strings.Contains(n.Text, "MB") || !bytes.Equal(read45(t, n.Path), whole) {
		t.Fatal("size fault lost earlier media or its saved explanation")
	}
	if starts, _, _, _ := p.edge.counts(); starts != 1 {
		t.Fatal("test path enabled automatic capture startup")
	}
}

func TestApp56InvalidEnvelope(t *testing.T) {
	for _, mutation := range []string{"capture-range", "capture-offset", "closure-reference", "capture-path", "intent-owner", "intent-target-type", "intent-missing", "intent-time"} {
		p := new45(t)
		p.open()
		_, token, first := p.live(1)
		p.end(token)
		_, _, dir := p.live(1)
		_ = evidenceApp56(t, dir)
		_ = sessionApp56(t, p.root)
		path := filepath.Join(dir, "pieces.json")
		if strings.HasPrefix(mutation, "intent-") {
			path = filepath.Join(p.root, "session.json")
		}
		var k map[string]any
		must45(t, json.Unmarshal(read45(t, path), &k))
		switch mutation {
		case "capture-range":
			k["captures"].([]any)[0].(map[string]any)["LastPiece"] = 21601
		case "capture-offset":
			k["captures"].([]any)[0].(map[string]any)["OffsetTimescale"] = 0
		case "closure-reference":
			k["closures"].(map[string]any)["1"].(map[string]any)["Attempt"] = 999
		case "capture-path":
			k["core"].(map[string]any)["Spool"] = filepath.Join(first, "..", "escaped")
		case "intent-owner":
			k["captureIntents"].(map[string]any)["2"].(map[string]any)["Token"].(map[string]any)["ID"] = 1
		case "intent-target-type":
			k["captureIntents"].(map[string]any)["2"].(map[string]any)["TargetKnown"] = "yes"
		case "intent-missing":
			delete(k, "captureIntents")
		case "intent-time":
			k["captureIntents"].(map[string]any)["2"].(map[string]any)["RequestedAt"] = "not a time"
		}
		json45(t, path, k)
		// Includes a valid earlier delivered recording: it too must remain
		// byte-for-byte untouched before the invalid later envelope is refused.
		sessionValidationRefused(t, p)
	}
}

func TestApp56EveryBoundary(t *testing.T) {
	probe := new49(t)
	must45(t, probe.open(SessionOptions{}))
	probe.wait()
	_, probeDir := probe.start()
	probe.feed(1)
	_ = evidenceApp56(t, probeDir)
	probe.end()
	exhausted := false
	points := map[string]bool{}
	for nth := 1; nth <= 800; nth++ {
		p := new49(t)
		var mu sync.Mutex
		calls, later, hit := 0, 0, ""
		err := exerciseApp49(p, SessionOptions{Boundary: func(at string) error {
			mu.Lock()
			defer mu.Unlock()
			if hit != "" {
				later++
				return cut49
			}
			points[at] = true
			calls++
			if calls == nth {
				hit = at
				return cut49
			}
			return nil
		}}, "capture")
		if p.d != nil {
			_ = wait49(p.d)
		}
		mu.Lock()
		where, after := hit, later
		mu.Unlock()
		if where == "" {
			must45(t, err)
			exhausted = true
			break
		}
		if err == nil || after != 0 {
			t.Fatalf("cut %d (%s) was hidden or authorized %d later effects: %v", nth, where, after, err)
		}
		outer := optionalSession49(t, p.root)
		dir := outer.Directories[1]
		if dir == "" {
			entries, e := os.ReadDir(p.root)
			if e != nil && !os.IsNotExist(e) {
				t.Fatal(e)
			}
			for _, entry := range entries {
				if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
					dir = filepath.Join(p.root, entry.Name())
				}
			}
		}
		var named []byte
		if dir != "" {
			named, _ = os.ReadFile(filepath.Join(dir, "piece-000001.mp4"))
		}
		pending, hasEnd := outer.Ends[1]
		p.time(epoch49.Add(24 * time.Hour))
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if starts, stops, _, _ := p.edge.counts(); starts != 0 || stops != 0 {
			t.Fatal("fault recovery restarted dead capture")
		}
		if len(named) > 0 {
			e := evidenceApp56(t, dir)
			if len(e.Captures) != 1 || len(e.Closures) != 1 || e.Closures[1].Attempt != 1 || !e.Closures[1].At.Equal(epoch49) || !e.LastClosedAt.Equal(epoch49) {
				t.Fatalf("cut %d (%s) lost original closure evidence: %+v", nth, where, e)
			}
			if !bytes.Equal(named, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
				t.Fatal("recovery rewrote published capture media")
			}
			files := movieNames49(t, p.out)
			if len(files) != 1 || !bytes.Equal(read45(t, filepath.Join(p.out, files[0])), named) {
				t.Fatal("fault recovery lost or duplicated delivered bytes")
			}
		}
		if hasEnd {
			n := p.endNotice(1)
			if n.Text != pending.Text || n.Path != pending.Path || n.Result != pending.Result || !reflect.DeepEqual(n.Gaps, pending.Gaps) {
				t.Fatal("recovery changed saved end words or gaps")
			}
		}
		var before appEvidence56
		if len(named) > 0 {
			before = evidenceApp56(t, dir)
		}
		p.time(epoch49.Add(25 * time.Hour))
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if len(p.notes("end")) != 0 {
			t.Fatal("second recovery repeated acknowledged end")
		}
		if len(named) > 0 && !reflect.DeepEqual(before, evidenceApp56(t, dir)) {
			t.Fatal("second recovery reset timing evidence")
		}
	}
	if !exhausted {
		t.Fatal("App boundary sweep did not exhaust the complete path")
	}
	for _, prefix := range []string{"session/", "pieces/1/"} {
		for _, suffix := range []string{"before-save", "save-written", "save-flushed", "save-renamed", "after-save"} {
			if !points[prefix+suffix] {
				t.Fatal(fmt.Sprintf("missing capture metadata fault seam %s%s", prefix, suffix))
			}
		}
	}
}
