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

	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

func TestRestart58DispatchHasDurableAttemptAndBoundary(t *testing.T) {
	p := new45(t)
	baseCapture := p.opts.Capture
	p.opts.Capture = func(token token45, mode int, c Config) {
		if mode == session.StartMode {
			k := saved45(t, p.root)
			pc := pieces45(t, k.Directories[token.ID])
			i := k.CaptureIntents[token.ID]
			if k.RetryLimit != 3 || k.Records[token.ID].Retries != token.Attempt-1 || i.Token.ID != token.ID || i.Token.Launch != token.Launch || i.Token.Attempt != token.Attempt || i.Selection != c || i.RequestedAt.IsZero() {
				t.Error("capture saw an unsaved or uncounted restart intent")
			}
			if len(pc.Captures) == 0 || pc.Captures[len(pc.Captures)-1].Attempt != token.Attempt || !pc.Captures[len(pc.Captures)-1].RequestedAt.Equal(i.RequestedAt) || pc.Core.Meta.Capture != "active" {
				t.Error("capture was invoked before its pieces boundary and CarryOn were saved")
			}
		}
		baseCapture(token, mode, c)
	}
	p.open()
	id, old, dir := p.live(1)
	for n := 1; n <= 3; n++ {
		p.setTime(epoch45.Add(time.Duration(n*5) * time.Second))
		must45(t, p.d.Report(old, Failed, "capture interrupted"))
		p.wait()
		next := latest45_58(t, p)
		if next.Attempt != old.Attempt+1 {
			t.Fatal("no newly counted replacement was dispatched")
		}
		must45(t, p.d.Report(next, Started, ""))
		o, m := media45(0, 1000, fmt.Sprintf("piece-%d", n+1))
		must45(t, p.d.Segment(next, true, o))
		// Timing and opening must be in the whole record before fragment effects.
		pc := pieces45(t, dir)
		if len(pc.Captures[n].Opening) == 0 || !pc.Captures[n].TimingKnown || pc.Captures[n].StartedAt.IsZero() {
			t.Fatal("replacement opening/timing was not durable before its piece")
		}
		must45(t, p.d.Segment(next, false, m))
		old = next
	}
	p.end(old)
	if p.endNotice(id).Result.Outcome != session.Handed {
		t.Fatal("durably dispatched captures were not finished")
	}
}

func exerciseRestart58(t *testing.T, p *rig49, opts SessionOptions, armed *bool) error {
	t.Helper()
	if err := p.open(opts); err != nil {
		return err
	}
	if err := wait49(p.d); err != nil {
		return err
	}
	p.app.Displays([]Display{builtIn, wide})
	p.app.PickDisplay("B")
	p.start()
	p.feed(1)
	if err := wait49(p.d); err != nil {
		return err
	}
	*armed = true
	for attempt := 2; attempt <= 3; attempt++ {
		p.time(epoch49.Add(time.Duration(attempt*5) * time.Second))
		before := startCount58(p)
		p.app.Event(Failed, fmt.Sprintf("saved interruption %d", attempt-1))
		if err := wait49(p.d); err != nil {
			return err
		}
		if startCount58(p) != before+1 {
			return errors.New("unexpected end never dispatched a replacement")
		}
		p.app.Event(Started, "")
		if err := wait49(p.d); err != nil {
			return err
		}
		o, m := media45(0, 1000, fmt.Sprintf("replacement %d", attempt))
		p.app.Segment(true, o)
		if err := wait49(p.d); err != nil {
			return err
		}
		p.app.Segment(false, m)
		if err := wait49(p.d); err != nil {
			return err
		}
	}
	p.app.Menu(Stop)
	if err := wait49(p.d); err != nil {
		return err
	}
	p.app.Event(Finished, "last writer detail")
	return wait49(p.d)
}

func TestRestart58EveryReplacementBoundaryRecovers(t *testing.T) {
	// Discover actual boundary occurrences on the real driver, then interrupt
	// every occurrence. No fabricated transition history or replacement driver.
	var trace []string
	var traceMu sync.Mutex
	armed := false
	probe := new49(t)
	err := exerciseRestart58(t, probe, SessionOptions{Boundary: func(at string) error {
		traceMu.Lock()
		defer traceMu.Unlock()
		if armed {
			trace = append(trace, at)
		}
		return nil
	}}, &armed)
	must45(t, err)
	if len(probe.notes("end")) != 1 || startCount58(probe) != 3 {
		t.Fatal("fault workload did not exercise two restarts and one final end")
	}
	points := make(map[string]bool)
	for _, point := range trace {
		points[point] = true
	}
	for _, need := range []string{"session/before-save", "session/save-written", "session/save-flushed", "session/save-renamed", "session/after-save", "before-capture-start", "after-capture-start", "pieces/1/before-save", "pieces/1/after-save", "before-display", "after-display"} {
		if !points[need] {
			t.Fatalf("missing fault boundary %s", need)
		}
	}
	for nth := 1; nth <= len(trace); nth++ {
		p := new49(t)
		armed, count, hit := false, 0, false
		var mu sync.Mutex
		boundary := func(at string) error {
			mu.Lock()
			defer mu.Unlock()
			if !armed {
				return nil
			}
			if hit {
				t.Errorf("effect after cut %d at %s", nth, at)
				return cut49
			}
			count++
			if count == nth {
				hit = true
				return cut49
			}
			return nil
		}
		err := exerciseRestart58(t, p, SessionOptions{Boundary: boundary}, &armed)
		if !errors.Is(err, cut49) || !hit {
			t.Fatalf("boundary %d/%d was not interrupted: %v", nth, len(trace), err)
		}
		k := saved45(t, p.root)
		if k.RetryLimit != 3 || k.NextID != 2 {
			t.Fatal("interrupted replacement changed policy or allocated another identity")
		}
		for id, r := range k.Records {
			if session.IsRunning(r) && (r.Retries < 0 || r.Retries > 3 || k.CaptureIntents[id].Token.Attempt != r.Retries+1) {
				t.Fatal("saved replacement was not counted with its boundary intent")
			}
		}
		// Every Start that escaped the fault must already be counted on disk.
		if r, ok := k.Records[1]; ok && session.IsRunning(r) && r.Retries+1 < startCount58(p) {
			t.Fatal("edge saw an uncounted attempt")
		}
		var originals = make(map[string][]byte)
		must45(t, filepath.WalkDir(p.root, func(path string, de os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !de.IsDir() && strings.HasPrefix(de.Name(), "piece-") && strings.HasSuffix(de.Name(), ".mp4") {
				originals[path] = read45(t, path)
			}
			return nil
		}))
		pending := k.Ends[1]
		// A recent, unstopped recording may consume another restart at launch.
		// Finish that capture before asserting the same saved end and delivery.
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if starts := startCount58(p); starts > 1 {
			t.Fatalf("cut %d dispatched overlapping replacements", nth)
		} else if starts == 1 {
			s := p.d.Snapshot()
			tok := s.CaptureIntents[1].Token
			if k.Records[1].Stopped || tok.Attempt != k.CaptureIntents[1].Token.Attempt+1 || tok.Launch <= k.Launch || s.Directories[1] != k.Directories[1] {
				t.Fatal("relaunch forgot a counted attempt, identity or saved Stop")
			}
			p.app.Event(Started, "")
			p.end()
		}
		if len(movieNames49(t, p.out)) != 1 || p.d.Snapshot().Core.Control.RetryLimit != 3 {
			t.Fatalf("cut %d failed to deliver once", nth)
		}
		if pending.Kind == "end" {
			n := p.endNotice(1)
			if n.Text != pending.Text || n.Result != pending.Result || n.Path != pending.Path || !reflect.DeepEqual(n.Gaps, pending.Gaps) {
				t.Fatal("saved interrupted end was rerendered")
			}
		}
		for path, b := range originals {
			if !bytes.Equal(b, read45(t, path)) {
				t.Fatalf("recovery changed closed original %s", path)
			}
		}
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if len(p.notes("end")) != 0 || startCount58(p) != 0 || len(movieNames49(t, p.out)) != 1 {
			t.Fatal("repeated launch repeated end, capture or delivery")
		}
	}
}

func TestRestart58SavedAttemptCountsBeforeAndAfterEdge(t *testing.T) {
	for _, point := range []string{"before-capture-start", "after-capture-start"} {
		p := new45(t)
		armed := false
		p.opts.Boundary = func(at string) error {
			if armed && at == point {
				return cut45
			}
			return nil
		}
		p.open()
		id, token, dir := p.live(1)
		armed = true
		err := p.d.Report(token, Finished, "interruption before replacement")
		err = errors.Join(err, wait45(p.d))
		if !errors.Is(err, cut45) {
			t.Fatalf("replacement did not reach %s: %v", point, err)
		}
		k := saved45(t, p.root)
		pc := pieces45(t, dir)
		if k.Records[id].Retries != 1 || k.CaptureIntents[id].Token.Attempt != 2 || len(pc.Captures) != 2 || pc.Captures[1].Attempt != 2 {
			t.Fatal("attempt was not durably counted before its edge dispatch")
		}
		wantCalls := 1
		if point == "after-capture-start" {
			wantCalls = 2
		}
		if len(p.calls()) != wantCalls {
			t.Fatal("edge dispatch crossed its cut")
		}
		p.opts.Boundary = nil
		p.clearNotices()
		// This independent host reports no displays, so the saved target is
		// unavailable and this interrupted attempt must finish at launch.
		p.open()
		p.wait()
		if len(p.calls()) != wantCalls || p.endNotice(id).Result.Outcome != session.Handed || len(archive45(t, p.folder)) != 1 {
			t.Fatal("interrupted attempt was retried on relaunch or failed to finish")
		}
	}
}

func TestRestart58MigratesZeroPolicyAndValidatesRecords(t *testing.T) {
	for _, version := range []int{1, 2} {
		p := new45(t)
		p.open()
		id, _, dir := p.live(1)
		path := filepath.Join(p.root, "session.json")
		k := raw58(t, path)
		k["retryLimit"] = json.RawMessage("0")
		k["version"] = json.RawMessage(fmt.Sprint(version))
		if version == 1 {
			delete(k, "captureIntents")
			pc := raw58(t, filepath.Join(dir, "pieces.json"))
			pc["version"] = json.RawMessage("1")
			for _, key := range []string{"captures", "closures", "lastClosedAt", "pending"} {
				delete(pc, key)
			}
			json45(t, filepath.Join(dir, "pieces.json"), pc)
		}
		json45(t, path, k)
		original := read45(t, filepath.Join(dir, "piece-000001.mp4"))
		before := len(p.calls())
		// Migration with an unavailable target is finish-only, even in v2.
		p.open()
		p.wait()
		if p.d.Snapshot().Core.Control.RetryLimit != 3 || saved45(t, p.root).RetryLimit != 3 {
			t.Fatal("validated retryLimit:0 record was not migrated to the new policy")
		}
		if len(p.calls()) != before || p.endNotice(id).Result.Outcome != session.Handed || !bytes.Equal(original, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
			t.Fatal("migration resumed dead capture or rewrote its original")
		}
		id2, tok2, _ := p.live(1)
		must45(t, p.d.Report(tok2, Failed, "new capture failed"))
		p.wait()
		if current := latest45_58(t, p); current.ID != id2 || current.Attempt != 2 {
			t.Fatal("migrated policy does not allow in-process restart")
		} else {
			p.end(current)
		}
	}
	for _, mutation := range []string{"negative-retries", "too-many-retries", "foreign-policy", "zero-policy-with-retries", "wrong-intent", "future-pieces-attempt"} {
		p := new45(t)
		p.open()
		_, token, dir := p.live(1)
		must45(t, p.d.Report(token, Failed, "restart before corruption"))
		p.wait()
		if latest45_58(t, p).Attempt != 2 {
			t.Fatal("record validation fixture did not restart")
		}
		path := filepath.Join(p.root, "session.json")
		k := raw58(t, path)
		switch mutation {
		case "foreign-policy":
			k["retryLimit"] = json.RawMessage("4")
		case "zero-policy-with-retries":
			k["retryLimit"] = json.RawMessage("0")
		case "wrong-intent":
			var intents map[int]CaptureIntent
			must45(t, json.Unmarshal(k["captureIntents"], &intents))
			i := intents[1]
			i.Token.Attempt = 4
			intents[1] = i
			b, err := json.Marshal(intents)
			must45(t, err)
			k["captureIntents"] = b
		case "future-pieces-attempt":
			pp := filepath.Join(dir, "pieces.json")
			pc := raw58(t, pp)
			var captures []spool.CaptureRecord
			must45(t, json.Unmarshal(pc["captures"], &captures))
			captures[len(captures)-1].Attempt = 4
			b, err := json.Marshal(captures)
			must45(t, err)
			pc["captures"] = b
			json45(t, pp, pc)
		default:
			var records map[int]session.Record
			must45(t, json.Unmarshal(k["records"], &records))
			r := records[1]
			r.Retries = -1
			if mutation == "too-many-retries" {
				r.Retries = 4
			}
			records[1] = r
			b, err := json.Marshal(records)
			must45(t, err)
			k["records"] = b
		}
		json45(t, path, k)
		sessionValidationRefused(t, p)
	}
}

func TestRestart58CapacityIsNotReset(t *testing.T) {
	p := app58(t, false, SessionOptions{})
	id, dir := p.start()
	p.feed(1)
	restart58(t, p, Failed, "interruption before reaching capacity")
	resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "capacity fixture")
	// The same core-generated full-size fixture technique as the existing
	// App capacity regression; no change to production capacity or limits.
	h := p.d.handles[dir]
	h.mu.Lock()
	var k sessionPieceRecord
	must45(t, json.Unmarshal(read45(t, filepath.Join(dir, "pieces.json")), &k))
	b := pieces.New(21600, 3, fmt.Sprint(id), dir)
	for n := 1; n < 21600; n++ {
		if n > 2 {
			must45(t, os.Link(filepath.Join(dir, "piece-000002.mp4"), filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", n))))
		}
		if !b.AcceptPiece(1000) || !b.ReportPieceFlushed(true) || !b.ReportPieceNamed(true) {
			t.Fatal("cannot seed preceding published pieces through core")
		}
		if n > 2 {
			k.Closures[n] = k.Closures[2]
		}
	}
	b.Pieces = b.Pieces[:21599]
	k.Core = *b
	k.Captures[1].LastPiece = 21599
	json45(t, filepath.Join(dir, "pieces.json"), k)
	var err error
	h.caller, err = spool.Open(dir).LoadPieces(p.d.piecesOptions(h))
	must45(t, err)
	must45(t, h.caller.CarryOn())
	h.mu.Unlock()
	_, m := media45(1000, 1000, "last slot")
	p.app.Segment(false, m)
	starts := startCount58(p)
	_, stops, _, _ := p.edge.counts()
	if stops != 1 {
		t.Fatal("full capacity did not ask for one Stop")
	}
	p.app.Segment(false, m)
	p.app.Event(Failed, "capture ended at capacity")
	p.wait()
	if startCount58(p) != starts || !strings.Contains(strings.ToLower(p.endNotice(id).Text), "capacity") || p.endNotice(id).Result.Outcome != session.Handed {
		t.Fatal("capacity reset or final capacity reason was lost")
	}
	if _, err := os.Stat(filepath.Join(dir, "piece-021601.mp4")); !os.IsNotExist(err) {
		t.Fatal("replacement wrote beyond real capacity")
	}
}
