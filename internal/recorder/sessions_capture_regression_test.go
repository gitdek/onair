package recorder

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSessionVersionOneKeepsItsSavedEndAndUnknownEvidence(t *testing.T) {
	p := new45(t)
	p.opts.Boundary = func(at string) error {
		if at == "before-display" && len(saved45(t, p.root).Ends) != 0 {
			return cut45
		}
		return nil
	}
	p.open()
	id, token, dir := p.live(1)
	must45(t, p.d.Stop(id, "the original saved end"))
	_ = p.d.Report(token, Finished, "the original writer detail")
	if err := wait45(p.d); !errors.Is(err, cut45) {
		t.Fatal(err)
	}
	want := saved45(t, p.root).Ends[id]
	for _, path := range []string{filepath.Join(p.root, "session.json"), filepath.Join(dir, "pieces.json")} {
		var k map[string]json.RawMessage
		must45(t, json.Unmarshal(read45(t, path), &k))
		k["version"] = json.RawMessage("1")
		for _, key := range []string{"captureIntents", "captures", "closures", "lastClosedAt", "pending"} {
			delete(k, key)
		}
		json45(t, path, k)
	}
	before := read45(t, filepath.Join(dir, "piece-000001.mp4"))
	starts := len(p.calls())
	p.open()
	if err := wait45(p.d); !errors.Is(err, cut45) {
		t.Fatal(err)
	}
	intent := saved45(t, p.root).CaptureIntents[id]
	if intent.TargetKnown || !intent.RequestedAt.IsZero() || intent.Token.Launch != 0 || intent.Token.ID != id || intent.Token.Attempt != 1 {
		t.Fatal("version-one recovery manufactured capture intent evidence")
	}
	evidence := pieces45(t, dir)
	if len(evidence.Captures) != 1 || evidence.Captures[0].TimingKnown || evidence.Captures[0].OffsetTicks != 0 || !evidence.LastClosedAt.IsZero() || !evidence.Closures[1].At.IsZero() {
		t.Fatal("version-one recovery manufactured a clock or capture offset")
	}
	p.opts.Boundary = nil
	p.clearNotices()
	p.open()
	p.wait()
	if len(p.calls()) != starts || !reflect.DeepEqual(p.endNotice(id), want) || !reflect.DeepEqual(before, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
		t.Fatal("version-one recovery changed the saved end, media or restart policy")
	}
	if len(saved45(t, p.root).CaptureIntents) != 0 {
		t.Fatal("acknowledgement retained the old intent")
	}
}
