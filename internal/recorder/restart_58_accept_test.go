package recorder

import (
	"bytes"
	"context"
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
	"github.com/gitdek/onair/internal/spool"
)

// #58 is the complete in-process restart step, using the existing pinned
// session, pieces, diskguard and handover cores. No counter may be emulated or
// reset. SessionToken.Attempt is one-based; core retries are zero-based.
// Existing public callbacks remain usable. The native adapter must make their
// untagged form safe: finish/drain the outgoing writer and stream, seal further
// callbacks (including late startup, timer, delegate and duplicate completion
// callbacks), then report terminality, including every failure path. Retain the
// same picked-window filter across replacements; stale picker replies cannot
// substitute a window. Keep the writer's permission-free selftest path working.
// Add a darwin regression exercising these seams without screen permission.
// The bridge already receives Displays before Launched. Resolve main-display
// choices to stable IDs, including initial fallbacks, before capture can resume.
// Do not change settings merely to pin this recording's actual selection.
//
// Preserve the existing fault boundaries and expose every replacement through
// them. Saves must precede effects, session intent before pieces intent; keep
// historical attempts valid while the newest outer intent leads pieces at a cut.
// Relaunch closes through core transitions, not by exhausting/resetting retries.
// It never restarts capture in this step. Ordinary I/O failures finish readable
// media; persistence faults halt until a fresh open. Media work never owns the
// control mutex. Preparation fallbacks belong to the same core attempt.
//
// Update old no-restart expectations only where the facts change, including
// TestCaptureThatStopsByItselfKeepsWhatItRecorded,
// TestARecordingWithoutTheMicrophoneThatStopsByItselfSaysBoth,
// TestSessionsClosureCausesAndAutomaticStops, TestSessionsCaptureFailsWhileRecording,
// TestApp49AutomaticStopsAndEmptyFailure and the compact retry policy assertions.
// Retain initial microphone/target fallbacks (TestWhatTheEdgeCantFindGivesWay),
// but expect concrete main-display IDs in choice/live fixtures. Supply a first
// display list in App fakes as the real bridge does; preserve all Stop, size,
// ownership, cancellation, disk, original writer, recovery and isolation checks.
//
// Merger work before rebuilding the running app: Mac tests, onair selftest and
// a documented reproducible interruption of ScreenCaptureKit while On Air stays
// open, verifying same-target replacement and multi-capture playback. PRD check
// 2 cannot literally kill a separate recorder process. Document actual results
// only; unavailable Docker/network checks and relaunch continuation stay explicit.

func app58(t *testing.T, mic bool, opts SessionOptions) *rig49 {
	t.Helper()
	p := new49(t)
	p.config.Microphone = mic
	must45(t, p.open(opts))
	p.wait()
	d := p.d
	t.Cleanup(func() {
		if err := wait49(d); err != nil && !errors.Is(err, cut49) {
			t.Error(err)
		}
	})
	p.app.Displays([]Display{builtIn, wide})
	return p
}

func startCount58(p *rig49) int { n, _, _, _ := p.edge.counts(); return n }

func endCapture58(t *testing.T, p *rig49, event Event, why string) {
	t.Helper()
	p.app.Event(event, why)
	p.wait()
}

// Terminal input is followed by a real replacement request, never a new Start.
func restart58(t *testing.T, p *rig49, event Event, why string) SessionToken {
	t.Helper()
	before := p.d.Snapshot()
	id := before.Core.Control.Capture.ID
	starts := startCount58(p)
	endCapture58(t, p, event, why)
	if p.config.Microphone {
		p.app.Event(MicrophoneAllowed, "")
		p.wait()
	}
	s := p.d.Snapshot()
	if startCount58(p) != starts+1 || s.Core.Control.Capture.ID != id || id == 0 || s.NextID != before.NextID || s.Directories[id] != before.Directories[id] {
		t.Fatalf("unexpected end did not request replacement in the same recording: starts %d -> %d, capture %+v", starts, startCount58(p), s.Core.Control.Capture)
	}
	if len(p.notes("end")) != 0 || s.Core.Control.Capture.Mode != session.StartMode {
		t.Fatal("replacement permanently ended or did not enter startup")
	}
	return s.CaptureIntents[id].Token
}

func resumeMedia58(t *testing.T, p *rig49, openingAt, closedAt time.Time, payload string) []byte {
	t.Helper()
	p.time(openingAt)
	p.app.Event(Started, "")
	o, m := media45(0, 1000, payload)
	p.app.Segment(true, o)
	p.time(closedAt)
	p.app.Segment(false, m)
	return append(append([]byte(nil), o...), m...)
}

func gap58(t *testing.T, words string, seconds int) {
	t.Helper()
	w := strings.ToLower(words)
	if !strings.Contains(w, "gap") || !(strings.Contains(w, fmt.Sprintf("%ds", seconds)) || strings.Contains(w, fmt.Sprintf("%d second", seconds)) || strings.Contains(w, fmt.Sprintf("%d ms", 1000*seconds))) {
		t.Fatalf("missing measured %d-second gap in %q", seconds, words)
	}
}

func latest45_58(t *testing.T, p *rig45) token45 {
	t.Helper()
	cs := p.calls()
	for i := len(cs) - 1; i >= 0; i-- {
		if cs[i].Mode == session.StartMode {
			return cs[i].Token
		}
	}
	t.Fatal("no capture request")
	return token45{}
}

func TestRestart58IndependentLimitAndOwnership(t *testing.T) {
	for _, target := range []Target{{Display: "display-B"}, {Display: "display-B", Area: Area{X: 10, Y: 20, Width: 800, Height: 600}}, {Window: true}} {
		p := new45(t)
		p.open()
		id, err := p.d.Start(Config{PieceSeconds: 4, Target: target})
		must45(t, err)
		p.wait()
		token := latest45_58(t, p)
		dir := p.d.Snapshot().Directories[id]
		var original []byte
		for attempt := 1; attempt <= 4; attempt++ {
			if token.ID != id || token.Attempt != attempt || token.Launch == 0 {
				t.Fatalf("wrong attempt owner %+v", token)
			}
			must45(t, p.d.Report(token, Started, ""))
			op, media := media45(0, 1000, fmt.Sprintf("attempt-%d", attempt))
			p.setTime(epoch45.Add(time.Duration(attempt*5) * time.Second))
			must45(t, p.d.Segment(token, true, op))
			must45(t, p.d.Segment(token, false, media))
			if attempt == 1 {
				original = read45(t, filepath.Join(dir, "piece-000001.mp4"))
			}
			before := len(p.calls())
			old := token
			event := Finished
			if attempt%2 == 0 {
				event = Failed
			}
			must45(t, p.d.Report(old, event, fmt.Sprintf("interruption-%d", attempt)))
			p.wait()
			if attempt == 4 {
				if len(p.calls()) != before {
					t.Fatal("the fourth unexpected end exceeded three restarts")
				}
				break
			}
			if len(p.calls()) != before+1 {
				t.Fatal("independent driver did not restart an unexpected live end")
			}
			token = latest45_58(t, p)
			s := p.d.Snapshot()
			k := saved45(t, p.root)
			if s.Core.Control.RetryLimit != 3 || k.RetryLimit != 3 || k.Records[id].Retries != attempt || k.CaptureIntents[id].Token.Attempt != attempt+1 || k.NextID != id+1 || k.Directories[id] != dir || k.Selections[id].Target != target {
				t.Fatal("restart lost its durable counter, boundary, identity or target")
			}
			pc := pieces45(t, dir)
			if len(pc.Captures) != attempt+1 || pc.Captures[attempt].Attempt != token.Attempt || pc.Core.Meta.NextNumber != attempt+1 || pc.Core.Meta.Capture != "active" {
				t.Fatal("replacement lacks a new, globally numbered pieces capture")
			}
			if next, err := p.d.Start(Config{}); next != 0 || err == nil {
				t.Fatal("second Start accepted during restart")
			}
			outer, piecesBefore := read45(t, filepath.Join(p.root, "session.json")), read45(t, filepath.Join(dir, "pieces.json"))
			for _, stale := range []token45{old, {ID: token.ID, Launch: token.Launch + 1, Attempt: token.Attempt}, {ID: token.ID, Launch: token.Launch, Attempt: token.Attempt + 1}} {
				_ = p.d.Ready(stale, nil)
				_ = p.d.Report(stale, Started, "late startup")
				_ = p.d.Report(stale, Finished, "duplicate old end")
				_ = p.d.Report(stale, Failed, "stale failure")
				_ = p.d.Segment(stale, true, []byte("stale opening"))
				_ = p.d.Segment(stale, false, []byte("stale media"))
			}
			if !bytes.Equal(outer, read45(t, filepath.Join(p.root, "session.json"))) || !bytes.Equal(piecesBefore, read45(t, filepath.Join(dir, "pieces.json"))) {
				t.Fatal("stale callback reached replacement")
			}
		}
		n := p.endNotice(id)
		if n.Result.Outcome != session.Handed || len(archive45(t, p.folder)) != 1 || len(p.notes("end")) != 1 || !bytes.Equal(original, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
			t.Fatal("restart lost originals or produced multiple deliveries/ends")
		}
		if !strings.Contains(strings.ToLower(n.Text), "restart") || !strings.Contains(n.Text, "3") {
			t.Fatalf("restart exhaustion has no durable explanation: %q", n.Text)
		}
		for n := 1; n <= 4; n++ {
			if !strings.Contains(p.endNotice(id).Text, fmt.Sprintf("interruption-%d", n)) {
				t.Fatal("interruption reason lost")
			}
		}
		before := len(p.calls())
		p.clearNotices()
		p.open()
		p.wait()
		if len(p.calls()) != before || len(p.notes("end")) != 0 || len(archive45(t, p.folder)) != 1 {
			t.Fatal("acknowledged recording restarted or ended twice on launch")
		}
	}
}

func TestRestart58ActualTargetsAndSettings(t *testing.T) {
	for _, which := range []string{"main", "display", "area", "window", "missing-picked-display", "initial-edge-fallback"} {
		p := app58(t, false, SessionOptions{})
		want := Target{Display: "A"}
		switch which {
		case "display":
			p.app.PickDisplay("B")
			want = Target{Display: "B"}
		case "area":
			want = Target{Display: "B", Area: Area{X: 10, Y: 20, Width: 800, Height: 600}}
			p.app.AreaPicked("B", want.Area)
		case "window":
			p.app.WindowPicked("Call window")
			want = Target{Window: true}
		case "missing-picked-display":
			p.app.PickDisplay("B")
			p.app.Displays([]Display{builtIn})
		case "initial-edge-fallback":
			p.app.PickDisplay("B")
		}
		p.app.Menu(Start)
		if which == "initial-edge-fallback" {
			p.app.Event(TargetGone, "picked display disappeared during preparation")
		}
		p.app.Event(Started, "")
		id := p.d.Snapshot().Core.Control.Capture.ID
		if id == 0 {
			t.Fatal("initial capture has no owner")
		}
		dir := p.d.Snapshot().Directories[id]
		p.feed(1)
		settingsBefore, settingsErr := os.ReadFile(p.settings)
		if settingsErr != nil && !os.IsNotExist(settingsErr) {
			t.Fatal(settingsErr)
		}
		// The old display survives, but it is no longer the main display.
		a, b := builtIn, wide
		a.Main, b.Main = false, true
		p.app.Displays([]Display{a, b})
		restart58(t, p, Failed, "stream ended unexpectedly")
		cs := p.edge.configs()
		if cs[len(cs)-1].Target != want || p.d.Snapshot().Selections[id].Target != want {
			t.Fatalf("%s moved recording to another target: %+v, want %+v", which, cs[len(cs)-1].Target, want)
		}
		v, choices := p.edge.view()
		if choices.Open || !strings.Contains(strings.ToLower(v.Note), "restart") {
			t.Fatalf("restart must be visible and lock selection: %+v %+v", v, choices)
		}
		before := startCount58(p)
		p.app.Menu(Start)
		p.app.PickDisplay("A")
		p.app.WindowPicked("late picker result")
		if startCount58(p) != before || p.d.Snapshot().NextID != 2 {
			t.Fatal("pending restart accepted another session or target")
		}
		resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "same target")
		v, choices = p.edge.view()
		if !v.Recording || choices.Open {
			t.Fatal("live replacement is not shown as recording with selection locked")
		}
		p.end()
		if n := p.endNotice(id); n.Result.Outcome != session.Handed || filepath.Base(n.Path) != pieces45(t, dir).JoinedName {
			t.Fatal("replacement changed delivery name or finality")
		}
		after, afterErr := os.ReadFile(p.settings)
		if !bytes.Equal(settingsBefore, after) || os.IsNotExist(settingsErr) != os.IsNotExist(afterErr) {
			t.Fatal("pinning the actual target changed future Start settings")
		}
		if which == "missing-picked-display" || which == "initial-edge-fallback" {
			if !strings.Contains(strings.ToLower(p.endNotice(id).Text), "main display") {
				t.Fatal("initial fallback explanation was lost")
			}
			p.time(epoch49.Add(time.Minute))
			p.app.Menu(Start)
			cs = p.edge.configs()
			if cs[len(cs)-1].Target.Display != "B" {
				t.Fatal("new user Start forgot the remembered target")
			}
			p.app.Event(Failed, "end fixture startup")
			p.wait()
		}
	}
}

func TestRestart58LostTargetsFinishWithoutSubstitution(t *testing.T) {
	for _, target := range []Target{{Display: "B"}, {Display: "B", Area: Area{X: 1900, Y: 0, Width: 640, Height: 480}}, {Window: true}} {
		p := app58(t, false, SessionOptions{})
		if target.Window {
			p.app.WindowPicked("Call window")
		} else if target.Area != (Area{}) {
			p.app.AreaPicked("B", target.Area)
		} else {
			p.app.PickDisplay("B")
		}
		id, _ := p.start()
		p.feed(1)
		restart58(t, p, Finished, "first interruption")
		resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "replacement")
		starts := startCount58(p)
		if target.Window {
			p.app.Event(WindowClosed, "")
			p.app.Event(Finished, "")
		} else {
			if target.Area != (Area{}) {
				smaller := wide
				smaller.Width = 1920
				p.app.Displays([]Display{builtIn, smaller})
			} else {
				p.app.Displays([]Display{builtIn})
			}
			p.app.Event(Failed, "capture target vanished")
			p.wait()
			// It is valid to detect loss in Go or have the same pinned request
			// rejected by the edge, but there can be no substitute capture.
			if startCount58(p) > starts {
				p.app.Event(TargetGone, "established target is unavailable")
			}
		}
		p.wait()
		n := p.endNotice(id)
		if n.Result.Outcome != session.Handed || p.d.Snapshot().Core.Control.Capture.ID != 0 {
			t.Fatal("lost target did not finish readable media")
		}
		for _, c := range p.edge.configs() {
			if c.Target != target {
				t.Fatal("lost established target was replaced by a display/area/window fallback")
			}
		}
		if !strings.Contains(strings.ToLower(n.Text), "window") && !strings.Contains(strings.ToLower(n.Text), "target") && !strings.Contains(strings.ToLower(n.Text), "display") && !strings.Contains(strings.ToLower(n.Text), "area") {
			t.Fatal("lost target has no final explanation")
		}
		if target.Window && startCount58(p) != starts {
			t.Fatal("WindowClosed restarted instead of keeping automatic Stop final")
		}
		// A surviving window may restart, but a lost window discovered while
		// preparing its replacement must not fall back to a display either.
		if target.Window {
			q := app58(t, false, SessionOptions{})
			q.app.WindowPicked("Other call")
			qid, _ := q.start()
			q.feed(1)
			restart58(t, q, Failed, "window stream failed")
			nstart := startCount58(q)
			q.app.Event(TargetGone, "window is gone")
			q.wait()
			if startCount58(q) != nstart || q.endNotice(qid).Result.Outcome != session.Handed {
				t.Fatal("missing replacement window substituted a display")
			}
		}
	}
}

func TestRestart58MicrophoneFallbackUsesSameAttempt(t *testing.T) {
	p := app58(t, true, SessionOptions{})
	p.app.PickDisplay("B")
	id, dir := p.start()
	p.feed(1)
	token := restart58(t, p, Failed, "capture interrupted")
	before := saved45(t, p.root)
	starts := startCount58(p)
	p.app.Event(MicrophoneFailed, "microphone vanished")
	p.wait()
	cs := p.edge.configs()
	k := saved45(t, p.root)
	if len(cs) != starts+1 || cs[len(cs)-1].Microphone || cs[len(cs)-1].Target != (Target{Display: "B"}) || k.NextID != before.NextID || k.Records[id].Retries != 1 || k.CaptureIntents[id].Token != token || len(pieces45(t, dir).Captures) != 2 {
		t.Fatal("preparation fallback allocated an identity, bypassed a restart or changed target")
	}
	resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "without microphone")
	if v, _ := p.edge.view(); !v.Recording || !strings.Contains(v.Note, "microphone vanished") {
		t.Fatal("live fallback lost its explanation")
	}
	p.end()
	n := p.endNotice(id)
	if n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "microphone vanished") || !strings.Contains(n.Text, "capture interrupted") {
		t.Fatal("final end lost microphone or interruption context")
	}
	// Failing the fallback permanently closes this accepted recording, even
	// though the core's three-restart allowance is not used up.
	q := app58(t, true, SessionOptions{})
	qid, _ := q.start()
	q.feed(1)
	restart58(t, q, Failed, "live capture failed")
	q.app.Event(MicrophoneFailed, "no microphone")
	lastStarts := startCount58(q)
	q.app.Event(Failed, "replacement startup failed too")
	q.wait()
	if startCount58(q) != lastStarts || !strings.Contains(q.endNotice(qid).Text, "replacement startup failed too") {
		t.Fatal("failed replacement startup was restarted or lost its reason")
	}
}

func TestRestart58MeasuredTimelineAndSavedEnd(t *testing.T) {
	cutEnd := true
	p := app58(t, true, SessionOptions{Display: func(n SessionNotice) error {
		if n.Kind == "end" && cutEnd {
			return cut49
		}
		return nil
	}})
	id, dir := p.start()
	first := resumeMedia58(t, p, epoch49.Add(time.Second), epoch49.Add(2*time.Second), "first")
	var originals = [][]byte{first}
	for i, at := range []struct{ begin, close, offset, gap int }{{5, 6, 4, 3}, {10, 11, 9, 4}, {13, 14, 12, 2}} {
		p.time(epoch49.Add(time.Duration(at.begin-1) * time.Second))
		restart58(t, p, Failed, fmt.Sprintf("interruption-%d", i+1))
		originals = append(originals, resumeMedia58(t, p, epoch49.Add(time.Duration(at.begin)*time.Second), epoch49.Add(time.Duration(at.close)*time.Second), fmt.Sprintf("replacement-%d", i+1)))
		e := pieces45(t, dir)
		c := e.Captures[len(e.Captures)-1]
		if !c.TimingKnown || c.FirstPiece != i+2 || c.LastPiece != i+2 || c.InterruptionDuration != time.Duration(at.gap)*time.Second || c.OffsetTimescale == 0 || c.OffsetTicks*1 != uint64(at.offset)*uint64(c.OffsetTimescale) {
			t.Fatalf("wrong durable measured capture boundary: %+v", c)
		}
		p.app.Event(MicrophoneQuiet, "nothing came")
		p.app.Event(MicrophoneHeard, "")
		v, _ := p.edge.view()
		gap58(t, v.Note, at.gap)
	}
	p.app.Menu(Stop)
	_, tail := media45(1000, 1000, "final piece after Stop")
	p.app.Segment(false, tail)
	p.app.Event(Finished, "2 sound buffers were dropped")
	if err := wait49(p.d); !errors.Is(err, cut49) {
		t.Fatalf("end-display cut not reached: %v", err)
	}
	k := saved45(t, p.root)
	n := k.Ends[id]
	if n.Result.Outcome != session.Handed || len(n.Gaps) != 0 {
		t.Fatal("interruptions were confused with omitted pieces or delivery failed")
	}
	for _, gap := range []int{3, 4, 2} {
		gap58(t, n.Text, gap)
	}
	if !strings.Contains(n.Text, "2 sound buffers were dropped") {
		t.Fatal("final writer detail lost")
	}
	op, m := media45(0, 1000, "first")
	want := append(append([]byte(nil), op...), m...)
	for i, off := range []uint32{4000, 9000, 12000} {
		_, m := media45(off, 1000, fmt.Sprintf("replacement-%d", i+1))
		want = append(want, m...)
	}
	_, m = media45(13000, 1000, "final piece after Stop")
	want = append(want, m...)
	if !bytes.Equal(read45(t, n.Path), want) {
		t.Fatal("delivered multi-capture file does not contain the exact measured gaps and final piece")
	}
	for i, b := range originals {
		if !bytes.Equal(read45(t, filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", i+1))), b) {
			t.Fatal("retiming changed an original piece")
		}
	}
	if !bytes.Equal(read45(t, filepath.Join(dir, "init.mp4")), op) {
		t.Fatal("replacement overwrote canonical opening")
	}
	cutEnd = false
	must45(t, p.open(SessionOptions{}))
	p.wait()
	got := p.endNotice(id)
	if got.Text != n.Text || got.Path != n.Path || got.Result != n.Result || !reflect.DeepEqual(got.Gaps, n.Gaps) || startCount58(p) != 0 || len(movieNames49(t, p.out)) != 1 {
		t.Fatal("relaunch rerendered the saved end, restarted capture or delivered twice")
	}
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if len(p.notes("end")) != 0 {
		t.Fatal("acknowledged end replayed")
	}
}

func TestRestart58EmptyReplacementKeepsEarlierAnchor(t *testing.T) {
	p := app58(t, false, SessionOptions{})
	id, dir := p.start()
	resumeMedia58(t, p, epoch49.Add(time.Second), epoch49.Add(2*time.Second), "first")
	restart58(t, p, Finished, "first interruption")
	p.time(epoch49.Add(4 * time.Second))
	p.app.Event(Started, "")
	// This live capture produced no opening and no piece.
	restart58(t, p, Failed, "empty capture ended")
	resumeMedia58(t, p, epoch49.Add(9*time.Second), epoch49.Add(10*time.Second), "after empty")
	pc := pieces45(t, dir)
	if len(pc.Captures) != 3 || pc.Captures[1].LastPiece >= pc.Captures[1].FirstPiece || pc.Captures[2].FirstPiece != 2 || pc.Captures[2].InterruptionDuration != 7*time.Second || pc.Captures[2].OffsetTicks != 8*uint64(pc.Captures[2].OffsetTimescale) {
		t.Fatal("empty replacement reused a number or reset/double-counted the previous closure anchor")
	}
	p.end()
	gap58(t, p.endNotice(id).Text, 7)
	if len(movieNames49(t, p.out)) != 1 {
		t.Fatal("empty replacement created another delivery")
	}
}

func TestRestart58DiskContinuationAndFallback(t *testing.T) {
	for _, tc := range []struct {
		free    int64
		err     error
		allowed bool
	}{{15_000_000_000, nil, true}, {line29, nil, true}, {line29 - 1, nil, false}, {start29, errors.New("cannot read disk"), false}, {-1, nil, false}} {
		s := &space29{free: start29}
		p := app58(t, true, SessionOptions{FreeSpace: s.read})
		id, _ := p.start()
		p.feed(1)
		// First show this is the real restart path; every selector must fail on base.
		restart58(t, p, Finished, "first gap")
		resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "second")
		s.mu.Lock()
		reads := len(s.paths)
		s.mu.Unlock()
		before := startCount58(p)
		s.set(tc.free, tc.err)
		p.app.Event(Failed, "capture ended again")
		p.app.Event(MicrophoneAllowed, "")
		p.wait()
		s.count(t, p.root, reads+1)
		if !tc.allowed {
			if startCount58(p) != before {
				t.Fatal("unsafe restart reached capture")
			}
			n := p.endNotice(id)
			diskWords29(t, n.Text)
			if n.Result.Outcome != session.Handed || p.d.Snapshot().Core.Control.Capture.ID != 0 {
				t.Fatal("refused dead capture waited for an edge reply")
			}
			continue
		}
		if startCount58(p) != before+1 {
			t.Fatal("safe continuation below Start threshold was refused")
		}
		// A failed preparation gets a fresh continuation reading too.
		s.set(line29-1, nil)
		p.app.Event(MicrophoneFailed, "microphone unavailable on replacement")
		p.wait()
		s.count(t, p.root, reads+2)
		if startCount58(p) != before+1 {
			t.Fatal("unsafe preparation fallback reached capture")
		}
		n := p.endNotice(id)
		diskWords29(t, n.Text)
		if n.Result.Outcome != session.Handed || p.d.Snapshot().Core.Control.Capture.ID != 0 {
			t.Fatal("refused fallback did not finish existing media without another event")
		}
	}
}

func TestRestart58StopAndQuitAcrossPreparation(t *testing.T) {
	for _, quit := range []bool{false, true} {
		for _, phase := range []string{"preflight", "startup", "microphone-fallback"} {
			p := app58(t, true, SessionOptions{})
			id, _ := p.start()
			p.feed(1)
			restart58(t, p, Finished, "first interruption")
			resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "second")
			before := startCount58(p)
			p.app.Event(Failed, "another interruption")
			p.wait()
			if phase != "preflight" {
				p.app.Event(MicrophoneAllowed, "")
			}
			if phase == "microphone-fallback" {
				p.app.Event(MicrophoneFailed, "microphone failed")
			}
			atStop := startCount58(p)
			action := Stop
			if quit {
				action = Quit
			}
			prompt49(t, "Stop/Quit during restart", func() { p.app.Menu(action) })
			if phase == "preflight" {
				p.wait()
				if p.d.Snapshot().Core.Control.Capture.ID != 0 {
					t.Fatal("cancelled preflight retained capture ownership")
				}
				p.app.Event(MicrophoneAllowed, "")
				if atStop != before {
					t.Fatal("preflight started capture before Ready")
				}
			} else {
				p.app.Event(Started, "")
				_, stops, _, _ := p.edge.counts()
				if stops != 1 {
					t.Fatal("late Started did not receive exactly one latched Stop")
				}
				p.app.Segment(true, fixtureOpening())
				p.app.Segment(false, fixtureMedia("owned final piece"))
				p.app.Event(Finished, "")
			}
			p.wait()
			if startCount58(p) != atStop || p.endNotice(id).Result.Outcome != session.Handed {
				t.Fatal("Stop/Quit allowed another replacement or dropped readable media")
			}
			_, _, _, quits := p.edge.counts()
			if (quit && quits != 1) || (!quit && quits != 0) {
				t.Fatal("Quit did not wait for exactly one final end")
			}
		}
	}
}

func TestRestart58BlockedDiskStopWins(t *testing.T) {
	for _, quit := range []bool{false, true} {
		for _, fallback := range []bool{false, true} {
			entered, release := make(chan struct{}), make(chan struct{})
			var mu sync.Mutex
			block := false
			read := func(string) (int64, error) {
				mu.Lock()
				b := block
				mu.Unlock()
				if b {
					close(entered)
					<-release
				}
				return line29, nil
			}
			// The initial Start needs the Start threshold, subsequent reads use
			// the exact continuation line. The blocked query belongs to one owner.
			first := true
			reader := func(path string) (int64, error) {
				mu.Lock()
				f := first
				first = false
				mu.Unlock()
				if f {
					return start29, nil
				}
				return read(path)
			}
			p := app58(t, true, SessionOptions{FreeSpace: reader})
			id, _ := p.start()
			p.feed(1)
			restart58(t, p, Finished, "first interruption")
			resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "second")
			if fallback {
				restart58(t, p, Failed, "next interruption")
			}
			mu.Lock()
			block = true
			mu.Unlock()
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			done := make(chan struct{})
			go func() {
				if fallback {
					p.app.Event(MicrophoneFailed, "microphone gone")
				} else {
					p.app.Event(Failed, "capture died")
				}
				close(done)
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("replacement did not take a fresh disk reading")
			}
			starts := startCount58(p)
			action := Stop
			if quit {
				action = Quit
			}
			prompt49(t, "Stop/Quit while resume disk reading is blocked", func() { p.app.Menu(action) })
			unblock()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("cancelled resume never settled")
			}
			p.app.Event(MicrophoneAllowed, "")
			p.wait()
			if startCount58(p) != starts || p.d.Snapshot().Core.Control.Capture.ID != 0 || p.endNotice(id).Result.Outcome != session.Handed {
				t.Fatal("late resume reading restarted a stopped dead capture or waited for another edge event")
			}
			_, _, _, quits := p.edge.counts()
			if quit && quits != 1 {
				t.Fatal("Quit did not drain cancelled restart")
			}
		}
	}
}

func TestRestart58PieceFailureStopsReplacement(t *testing.T) {
	var mu sync.Mutex
	failPiece := false
	p := app58(t, false, SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			mu.Lock()
			fail := failPiece
			mu.Unlock()
			if fail && strings.Contains(filepath.Base(path), "piece-") {
				return nil, errors.New("injected replacement piece failure")
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}}}
	}})
	id, dir := p.start()
	first := p.feed(1)
	restart58(t, p, Finished, "first interruption")
	p.app.Event(Started, "")
	op, media := media45(0, 1000, "broken second")
	p.app.Segment(true, op)
	mu.Lock()
	failPiece = true
	mu.Unlock()
	p.app.Segment(false, media)
	starts := startCount58(p)
	p.app.Event(Failed, "capture stopped after piece error")
	p.wait()
	n := p.endNotice(id)
	if startCount58(p) != starts || n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "injected replacement piece failure") || !bytes.Equal(read45(t, n.Path), first) {
		t.Fatal("piece-fault stop restarted capture or lost earlier media/reason")
	}
	if _, err := os.Stat(filepath.Join(dir, "piece-000002.mp4")); !os.IsNotExist(err) {
		t.Fatal("failed replacement piece was published")
	}
}

func TestRestart58StopDuringPieceDrain(t *testing.T) {
	for _, quit := range []bool{false, true} {
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		unblock := func() { once.Do(func() { close(release) }) }
		defer unblock()
		var mu sync.Mutex
		blocked := false
		p := app58(t, false, SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
			return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
				mu.Lock()
				block := blocked
				mu.Unlock()
				if block && strings.Contains(filepath.Base(path), "piece-") {
					close(entered)
					<-release
				}
				return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			}}}
		}})
		id, dir := p.start()
		p.feed(1)
		restart58(t, p, Finished, "first interruption")
		resumeMedia58(t, p, epoch49.Add(5*time.Second), epoch49.Add(6*time.Second), "second")
		mu.Lock()
		blocked = true
		mu.Unlock()
		mediaDone := make(chan struct{})
		_, m := media45(1000, 1000, "draining final piece")
		go func() { p.app.Segment(false, m); close(mediaDone) }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("media drain was not blocked")
		}
		before := startCount58(p)
		ended := make(chan struct{})
		go func() { p.app.Event(Failed, "capture died while its last piece drained"); close(ended) }()
		// Saving Stop must not acquire the pieces lock, even if capture's
		// terminal report is waiting for that already accepted piece.
		action := Stop
		if quit {
			action = Quit
		}
		prompt49(t, "Stop/Quit during piece drain", func() { p.app.Menu(action) })
		if startCount58(p) != before {
			t.Fatal("replacement was dispatched before old media drained")
		}
		unblock()
		for _, done := range []chan struct{}{mediaDone, ended} {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("cancelled drain did not finish")
			}
		}
		// Depending on scheduling Stop may have reached the live edge first;
		// terminality has already been reported, so no further reply is supplied.
		p.wait()
		if startCount58(p) != before || p.endNotice(id).Result.Outcome != session.Handed {
			t.Fatal("Stop lost to a pending restart")
		}
		if pc := pieces45(t, dir); len(pc.Closures) != 3 {
			t.Fatal("already owned final piece was dropped by Stop")
		}
		_, _, _, quits := p.edge.counts()
		if quit && quits != 1 {
			t.Fatal("Quit did not finish after draining media")
		}
	}
}

func TestRestart58OlderFinishDoesNotBlockRestart(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	p := app58(t, false, SessionOptions{Finish: func(id int, run func() error) error {
		if id == 1 {
			close(entered)
			<-release
		}
		return run()
	}})
	first, _ := p.start()
	p.feed(1)
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("older finishing not reached")
	}
	p.time(epoch49.Add(time.Minute))
	var second int
	prompt49(t, "new capture during older finish", func() { second, _ = p.start(); p.feed(1) })
	before := startCount58(p)
	prompt49(t, "restart during older finish", func() { p.app.Event(Failed, "second recording interrupted") })
	if startCount58(p) != before+1 || p.d.Snapshot().Core.Control.Capture.ID != second {
		t.Fatal("older media finish prevented same-recording restart")
	}
	resumeMedia58(t, p, epoch49.Add(65*time.Second), epoch49.Add(66*time.Second), "newer replacement")
	unblock()
	p.wait()
	v, c := p.edge.view()
	if !v.Recording || c.Open || p.endNotice(first).Result.Outcome != session.Handed {
		t.Fatal("older end unlocked or stopped the current recording")
	}
	gap58(t, v.Note, 5)
	p.end()
	ends := p.notes("end")
	if len(ends) != 2 || ends[0].ID != first || ends[1].ID != second || len(movieNames49(t, p.out)) != 2 {
		t.Fatal("replacement changed FIFO end/delivery order")
	}
}

// Referenced by the persistence acceptance file; helpers never decide outcomes.
func waitDriver58(d *SessionDriver) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.Wait(ctx)
}

func raw58(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	var k map[string]json.RawMessage
	must45(t, json.Unmarshal(read45(t, path), &k))
	return k
}
