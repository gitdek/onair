package recorder

import (
	"strings"
	"testing"
	"time"
)

// An opening without a published fragment cannot advance the gap anchor or
// add a second, overlapping interruption to the final recording's words.
func TestRestartEmptyOpeningDoesNotCountItsGapTwice(t *testing.T) {
	p := new45(t)
	p.open()
	id, first, dir := p.live(1)
	must45(t, p.d.Report(first, Failed, "first interruption"))
	cs := p.calls()
	empty := cs[len(cs)-1].Token
	must45(t, p.d.Report(empty, Started, ""))
	p.setTime(epoch45.Add(5 * time.Second))
	op, media := media45(0, 1000, "after empty opening")
	must45(t, p.d.Segment(empty, true, op))
	must45(t, p.d.Report(empty, Failed, "empty replacement"))
	cs = p.calls()
	last := cs[len(cs)-1].Token
	must45(t, p.d.Report(last, Started, ""))
	p.setTime(epoch45.Add(9 * time.Second))
	must45(t, p.d.Segment(last, true, op))
	p.setTime(epoch45.Add(10 * time.Second))
	must45(t, p.d.Segment(last, false, media))
	p.end(last)
	pc := pieces45(t, dir)
	if len(pc.Captures) != 3 || pc.Captures[1].LastPiece >= pc.Captures[1].FirstPiece || pc.Captures[2].FirstPiece != 2 {
		t.Fatal("empty opening changed capture ownership or piece numbering")
	}
	if words := p.endNotice(id).Text; strings.Count(words, "gap of") != 1 || !strings.Contains(words, pc.Captures[2].InterruptionDuration.String()) {
		t.Fatalf("final end counted overlapping empty-capture gaps: %s", words)
	}
}
