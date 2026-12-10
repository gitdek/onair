package spool_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/internal/mp4"
	"github.com/gitdek/onair/internal/spool"
)

// #56's public caller contract. These tests only invoke production operations;
// the interface assertion allows a completed failure on the independent base.
//
// BeginCapture(attempt int) error saves an intent with a positive, increasing
// attempt identity within this recording. Repeating its current attempt is
// idempotent. The first attempt is 1. A replacement requires paused, settled,
// unfaulted pieces; BeginCapture does not replace CarryOn's core transition.
// PutOpening([]byte) error resolves that intent using the injected clock and
// durably keeps its opening and offset before any of its pieces can be written.
// A repeated identical opening is harmless; a different opening for an already
// resolved attempt is refused. init.mp4 remains the first opening forever.
// CaptureEnded pauses; Run settles remnants; CarryOn resumes; FinishCapture is
// the sole host declaration of finality. Old PutOpening on Recording followed
// by StartPieces/PutPiece and old CarryOn without a new intent still work.
//
// Snapshot adds detached Captures []CaptureRecord, Closures map[int]PieceClosure
// and LastClosedAt time.Time, with the fields below. pieces.json version 2 uses
// top-level captures, closures and lastClosedAt (inner fields as below); any
// extra pending-publication evidence is implementation-owned and validated.
// LastPiece == FirstPiece-1 denotes an empty attempt, never a closed slot.
// RequestedAt belongs to the intent; StartedAt is the clock when its opening
// is resolved. An unresolved intent has no opening/endpoint and owns no pieces.
// A complete fragment's closure time is sampled when PutPiece receives it,
// kept BEFORE publication, and counted in Closures/LastClosedAt only if named.
// Its exact GLOBAL endpoint comes from step 1's media reader, not rounded
// duration sums. Omitted but timed media still supplies endpoint evidence.
//
// For a replacement with evidence, offset = maximum published global media
// endpoint + max(0, replacement StartedAt - last published closure time).
// This includes the lost open tail. Empty replacement attempts do not move
// either anchor: the next offset is resolved afresh from the same last piece,
// not by adding their already measured gaps. With no published piece, an
// explicitly timed first start may anchor empty attempts; they never join.
// Missing evidence is explicitly unknown, never time.Now or file mtime on
// recovery. Backwards clocks clamp the interval to zero; unrepresentable time
// arithmetic refuses the replacement without wrapping or rewriting old media.
// Empty history entries are excluded from the strictly increasing piece
// descriptors sent to PrepareCaptureJoin. The first nonempty capture supplies
// the join's opening; if prior nonempty inventory later goes missing its saved
// descriptor still supplies the canonical opening and the core owns omissions.
//
// SessionNotice.Gaps remains exclusively the core's omitted-piece map. Captures
// exposes interruption starts/durations separately for future session notices.
// New records are validated before saves/effects, including pending metadata,
// core/range ownership, unique attempts, confined names and exact timescales.
// Legacy version 1 and ImportPieces create one zero-offset capture with unknown
// historical wall time; named files and saved end words are never rewritten.
// No model, core, dependency, delivery implementation or restart policy changes.

type captureOps56 interface {
	BeginCapture(int) error
	PutOpening([]byte) error
}

type capture56 struct {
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

type closure56 struct {
	Attempt      int
	At           time.Time
	EndTicks     uint64
	EndTimescale uint32
}

type evidence56 struct {
	Captures     []capture56
	Closures     map[int]closure56
	LastClosedAt time.Time
}

type record56 struct {
	Version      int               `json:"version"`
	Core         pieces.Recording  `json:"core"`
	JoinedName   string            `json:"joinedName"`
	Captures     []capture56       `json:"captures"`
	Closures     map[int]closure56 `json:"closures"`
	LastClosedAt time.Time         `json:"lastClosedAt"`
}

type rig56 struct {
	r      *spool.Recording
	c      *spool.PiecesCaller
	folder string
	clock  time.Time
	opts   spool.PiecesOptions
}

var epoch56 = time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
var cut56 = errors.New("capture metadata interruption")

func ops56(t *testing.T, c *spool.PiecesCaller) captureOps56 {
	t.Helper()
	x, ok := any(c).(captureOps56)
	if !ok {
		t.Fatal("PiecesCaller lacks durable BeginCapture and PutOpening operations")
	}
	return x
}

func new56(t *testing.T, opts spool.PiecesOptions) *rig56 {
	t.Helper()
	r, err := spool.Create(t.TempDir(), "recording")
	must41(t, err)
	p := &rig56{r: r, folder: t.TempDir(), clock: epoch56, opts: opts}
	p.opts.Now = func() time.Time { return p.clock }
	p.c, err = r.StartPieces("capture-recording-56", "meeting.mp4", p.opts)
	must41(t, err)
	return p
}

func (p *rig56) load(t *testing.T, opts spool.PiecesOptions) {
	t.Helper()
	opts.Now = func() time.Time { return p.clock }
	var err error
	p.c, err = p.r.LoadPieces(opts)
	must41(t, err)
}

func snapshot56(t *testing.T, c *spool.PiecesCaller) evidence56 {
	t.Helper()
	b, err := json.Marshal(c.Snapshot())
	must41(t, err)
	var s evidence56
	must41(t, json.Unmarshal(b, &s))
	if len(s.Captures) == 0 {
		t.Fatal("the pieces snapshot has no durable capture history")
	}
	return s
}

func saved56(t *testing.T, p *rig56) record56 {
	t.Helper()
	var k record56
	must41(t, json.Unmarshal(read41(t, filepath.Join(p.r.Dir, "pieces.json")), &k))
	if k.Version != 2 {
		t.Fatalf("new pieces record is version %d, want capture-aware version 2", k.Version)
	}
	return k
}

func fraction56(t *testing.T, ticks uint64, scale uint32, want uint64, denominator uint32) {
	t.Helper()
	a := new(big.Int).Mul(new(big.Int).SetUint64(ticks), new(big.Int).SetUint64(uint64(denominator)))
	b := new(big.Int).Mul(new(big.Int).SetUint64(want), new(big.Int).SetUint64(uint64(scale)))
	if scale == 0 || a.Cmp(b) != 0 {
		t.Fatalf("time %d/%d, want exactly %d/%d", ticks, scale, want, denominator)
	}
}

func begin56(t *testing.T, p *rig56, attempt int, opening []byte) {
	t.Helper()
	x := ops56(t, p.c)
	must41(t, x.BeginCapture(attempt))
	if attempt > 1 {
		must41(t, p.c.CarryOn())
	}
	must41(t, x.PutOpening(opening))
}

func put56(t *testing.T, p *rig56, opening []byte, f frag54) {
	t.Helper()
	must41(t, p.c.PutPiece(piece54(opening, f)[len(opening):]))
}

func pause56(t *testing.T, p *rig56) {
	t.Helper()
	must41(t, p.c.CaptureEnded())
	must41(t, p.c.Run(p.folder))
	absent41(t, filepath.Join(p.r.Dir, "meeting.mp4"))
	absent41(t, filepath.Join(p.r.Dir, "handover.json"))
}

func TestCaptures56TimelineAndRetention(t *testing.T) {
	p := new56(t, spool.PiecesOptions{})
	ops := [][]byte{opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 2, 1, 31), opening54(tracks54(), 3, 0, 7)}
	begin56(t, p, 1, ops[0])
	x := ops56(t, p.c)
	must41(t, x.BeginCapture(1))
	must41(t, x.PutOpening(ops[0]))
	if x.PutOpening(ops[1]) == nil || x.BeginCapture(2) == nil {
		t.Fatal("active capture allowed its opening or boundary to be replaced")
	}
	if len(snapshot56(t, p.c).Captures) != 1 || !bytes.Equal(read41(t, filepath.Join(p.r.Dir, "init.mp4")), ops[0]) {
		t.Fatal("duplicate or refused input changed capture identity or opening")
	}
	p.clock = epoch56.Add(100 * time.Millisecond)
	put56(t, p, ops[0], basic54(26, 0, "A"))
	pause56(t, p)
	p.clock = p.clock.Add(125 * time.Millisecond)
	begin56(t, p, 2, ops[1])
	p.clock = p.clock.Add(100 * time.Millisecond)
	put56(t, p, ops[1], basic54(26, 0, "B"))
	pause56(t, p)
	p.clock = p.clock.Add(250 * time.Millisecond)
	begin56(t, p, 3, ops[2])
	p.clock = p.clock.Add(100 * time.Millisecond)
	put56(t, p, ops[2], basic54(26, 0, "C"))
	pause56(t, p)
	want := snapshot56(t, p.c)
	if len(want.Captures) != 3 || len(want.Closures) != 3 || !want.LastClosedAt.Equal(p.clock) {
		t.Fatalf("capture/closure inventory: %+v", want)
	}
	for i, c := range want.Captures {
		if c.Attempt != i+1 || c.FirstPiece != i+1 || c.LastPiece != i+1 || !bytes.Equal(c.Opening, ops[i]) || !c.TimingKnown {
			t.Fatalf("capture %d: %+v", i+1, c)
		}
		b := read41(t, piece41(p.r, i+1))
		if !bytes.Equal(b, piece54(ops[i], basic54(26, 0, string(rune('A'+i))))) {
			t.Fatal("piece lost its own opening or original timestamps")
		}
		if _, err := mp4.Inspect(bytes.NewReader(b), ops[i]); err != nil {
			t.Fatalf("piece %d is not independently readable: %v", i+1, err)
		}
	}
	fraction56(t, want.Captures[0].OffsetTicks, want.Captures[0].OffsetTimescale, 0, 1)
	fraction56(t, want.Captures[1].OffsetTicks, want.Captures[1].OffsetTimescale, 102, 600)
	fraction56(t, want.Captures[2].OffsetTicks, want.Captures[2].OffsetTimescale, 279, 600)
	if want.Captures[1].InterruptionDuration != 125*time.Millisecond || want.Captures[2].InterruptionDuration != 250*time.Millisecond || !want.Captures[1].InterruptionStart.Equal(want.Closures[1].At) {
		t.Fatal("interruption evidence differs from the measured lost intervals")
	}
	for i, end := range []uint64{27, 129, 306} {
		c := want.Closures[i+1]
		if c.Attempt != i+1 {
			t.Fatal("closure belongs to the wrong capture")
		}
		fraction56(t, c.EndTicks, c.EndTimescale, end, 600)
	}
	// Mutation of the public snapshot must never mutate the live or saved copy.
	v := reflect.ValueOf(p.c.Snapshot()).FieldByName("Captures")
	v.Index(0).FieldByName("Opening").Index(0).SetUint(255)
	if !bytes.Equal(snapshot56(t, p.c).Captures[0].Opening, ops[0]) {
		t.Fatal("snapshot aliases opening bytes")
	}
	p.clock = p.clock.Add(time.Hour)
	p.load(t, spool.PiecesOptions{})
	must41(t, p.c.Run(p.folder))
	if !reflect.DeepEqual(want, snapshot56(t, p.c)) {
		t.Fatal("reload changed capture/closure evidence")
	}
	if p.c.Snapshot().Core.Meta.HandedOver {
		t.Fatal("merely paused capture was delivered")
	}
	must41(t, p.c.FinishCapture())
	must41(t, p.c.Run(p.folder))
	joined := read41(t, filepath.Join(p.folder, "meeting.mp4"))
	checkSamples54(t, joined, ops[0], []frag54{basic54(26, 0, "A"), basic54(128, 8160, "B"), basic54(305, 22320, "C")})
	if !bytes.Equal(read41(t, filepath.Join(p.r.Dir, "init.mp4")), ops[0]) {
		t.Fatal("later capture overwrote init.mp4")
	}
	info, err := os.Stat(filepath.Join(p.folder, "meeting.mp4"))
	must41(t, err)
	write41(t, filepath.Join(p.r.Dir, "notes.txt"), []byte("keep"))
	p.clock = p.clock.Add(72*time.Hour - time.Nanosecond)
	must41(t, p.c.Run(p.folder))
	for i := 1; i <= 3; i++ {
		_ = read41(t, piece41(p.r, i))
	}
	p.clock = p.clock.Add(time.Nanosecond)
	must41(t, p.c.Run(p.folder))
	for i := 1; i <= 3; i++ {
		absent41(t, piece41(p.r, i))
	}
	if p.c.Snapshot().Core.Meta.Phase != "Done" || string(read41(t, filepath.Join(p.r.Dir, "notes.txt"))) != "keep" {
		t.Fatal("retention changed its authority or unrelated files")
	}
	after, err := os.Stat(filepath.Join(p.folder, "meeting.mp4"))
	must41(t, err)
	if !os.SameFile(info, after) || !bytes.Equal(read41(t, filepath.Join(p.folder, "meeting.mp4")), joined) {
		t.Fatal("retention changed the delivered file")
	}
}

func TestCaptures56EmptyAttemptsAndClocks(t *testing.T) {
	op := opening54(tracks54(), 1, 0, 0)
	p := new56(t, spool.PiecesOptions{})
	begin56(t, p, 1, op)
	p.clock = epoch56.Add(time.Second)
	put56(t, p, op, basic54(26, 0, "A"))
	pause56(t, p)
	p.clock = epoch56.Add(2 * time.Second)
	begin56(t, p, 2, opening54(tracks54(), 2, 0, 9))
	pause56(t, p) // replacement opened but never closed a piece
	before := snapshot56(t, p.c)
	for i := 0; i < 3; i++ {
		p.clock = epoch56.Add(time.Duration(3+i) * time.Second)
		p.load(t, spool.PiecesOptions{})
		must41(t, p.c.Run(p.folder))
		if !reflect.DeepEqual(before, snapshot56(t, p.c)) {
			t.Fatal("recovery reset empty-attempt evidence")
		}
	}
	p.clock = epoch56.Add(6 * time.Second)
	begin56(t, p, 3, op)
	s := snapshot56(t, p.c)
	if len(s.Captures) != 3 || s.Captures[1].FirstPiece != 2 || s.Captures[1].LastPiece != 1 || !s.LastClosedAt.Equal(epoch56.Add(time.Second)) {
		t.Fatal("empty attempt became a closed piece")
	}
	fraction56(t, s.Captures[2].OffsetTicks, s.Captures[2].OffsetTimescale, 3027, 600)
	if s.Captures[2].InterruptionDuration != 5*time.Second {
		t.Fatal("empty attempt counted the earlier gap twice or lost the open tail")
	}
	put56(t, p, op, basic54(26, 0, "C"))
	pause56(t, p)
	p.clock = epoch56.Add(-time.Hour)
	begin56(t, p, 4, op)
	s = snapshot56(t, p.c)
	fraction56(t, s.Captures[3].OffsetTicks, s.Captures[3].OffsetTimescale, 3054, 600)
	if s.Captures[3].InterruptionDuration != 0 {
		t.Fatal("backwards clock made a negative or wrapped interruption")
	}
	pause56(t, p)
	p.clock = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	x := ops56(t, p.c)
	err := x.BeginCapture(5)
	if err == nil {
		err = p.c.CarryOn()
	}
	if err == nil {
		err = x.PutOpening(op)
	}
	if err == nil {
		t.Fatal("unrepresentable wall-clock interval silently saturated or wrapped")
	}
	if !bytes.Equal(read41(t, piece41(p.r, 1)), piece54(op, basic54(26, 0, "A"))) {
		t.Fatal("clock failure altered closed media")
	}
	q := new56(t, spool.PiecesOptions{})
	begin56(t, q, 1, op)
	pause56(t, q)
	q.clock = q.clock.Add(time.Second)
	begin56(t, q, 2, op)
	must41(t, q.c.FinishCapture())
	must41(t, q.c.Run(q.folder))
	if q.c.Snapshot().Core.Meta.Phase != "Empty" || !snapshot56(t, q.c).LastClosedAt.IsZero() {
		t.Fatal("empty captures manufactured closed evidence")
	}
	absent41(t, filepath.Join(q.r.Dir, "handover.json"))
}

func TestCaptures56PublicationBeforeReport(t *testing.T) {
	for _, point := range []string{"before-write-piece", "after-write-piece", "before-publish-piece", "after-publish-piece", "before-discard-piece"} {
		armed, hit := false, false
		p := new56(t, spool.PiecesOptions{Boundary: func(at string) error {
			if armed && at == point {
				hit = true
				return cut56
			}
			return nil
		}})
		op1, op2 := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 2, 1, 19)
		begin56(t, p, 1, op1)
		p.clock = epoch56.Add(time.Second)
		put56(t, p, op1, basic54(26, 0, "A"))
		pause56(t, p)
		p.clock = epoch56.Add(2 * time.Second)
		begin56(t, p, 2, op2)
		p.clock = epoch56.Add(3 * time.Second)
		armed = true
		if err := p.c.PutPiece(piece54(op2, basic54(26, 0, "B"))[len(op2):]); !errors.Is(err, cut56) || !hit {
			t.Fatalf("%s was not interrupted: %v", point, err)
		}
		named := point == "after-publish-piece" || point == "before-discard-piece"
		p.clock = epoch56.Add(24 * time.Hour)
		p.load(t, spool.PiecesOptions{})
		must41(t, p.c.Run(p.folder))
		s := snapshot56(t, p.c)
		if len(s.Captures) != 2 || p.c.Snapshot().Core.Meta.Capture != "paused" || p.c.Snapshot().Core.Pieces[1].Known != named {
			t.Fatalf("%s changed capture ownership or finality", point)
		}
		wantNext, wantLast := 2, epoch56.Add(time.Second)
		if named {
			wantNext, wantLast = 3, epoch56.Add(3*time.Second)
		}
		if p.c.Snapshot().Core.Meta.NextNumber != wantNext || !s.LastClosedAt.Equal(wantLast) {
			t.Fatalf("%s invented a closure or used recovery time: %+v", point, s)
		}
		if named {
			if c := s.Closures[2]; c.Attempt != 2 || !c.At.Equal(wantLast) {
				t.Fatal("publication before report lost original closure provenance")
			}
			if !bytes.Equal(read41(t, piece41(p.r, 2)), piece54(op2, basic54(26, 0, "B"))) {
				t.Fatal("recovery rewrote the replacement piece")
			}
		} else if _, ok := s.Closures[2]; ok {
			t.Fatal("an abandoned hidden write became a closure")
		}
		absent41(t, hidden41(piece41(p.r, 2)))
		absent41(t, filepath.Join(p.r.Dir, "meeting.mp4"))
		for i := 0; i < 2; i++ {
			p.clock = p.clock.Add(time.Hour)
			p.load(t, spool.PiecesOptions{})
			must41(t, p.c.Run(p.folder))
			if !reflect.DeepEqual(s, snapshot56(t, p.c)) {
				t.Fatal("repeated recovery reset closure evidence")
			}
		}
		// A new replacement can use only the next core-authorized number.
		begin56(t, p, 3, op1)
		next := snapshot56(t, p.c).Captures[2]
		priorEnd := uint64(27)
		if named {
			priorEnd = 654
		}
		fraction56(t, next.OffsetTicks, next.OffsetTimescale, priorEnd+uint64(p.clock.Sub(wantLast)/time.Second)*600, 600)
		if next.InterruptionDuration != p.clock.Sub(wantLast) {
			t.Fatal("replacement omitted the lost tail or counted an earlier gap twice")
		}
		put56(t, p, op1, basic54(26, 0, "C"))
		if c := snapshot56(t, p.c).Closures[wantNext]; c.Attempt != 3 || !c.At.Equal(p.clock) {
			t.Fatal("reused open slot retained abandoned capture evidence")
		}
		must41(t, p.c.FinishCapture())
		must41(t, p.c.Run(p.folder))
		if !p.c.Snapshot().Core.Meta.HandedOver {
			t.Fatal("settled multiple captures did not deliver")
		}
		if !bytes.Equal(read41(t, piece41(p.r, 1)), piece54(op1, basic54(26, 0, "A"))) {
			t.Fatal("first closed piece changed")
		}
	}
}

func TestCaptures56OmissionsAndNamedJoin(t *testing.T) {
	op1 := opening54(tracks54(), 1, 0, 0)
	badTracks := tracks54()
	badTracks[0].width = 1280
	badTracks[0].duration = 600
	op2 := opening54(badTracks, 2, 0, 13)
	op3 := opening54(tracks54(), 3, 1, 9)
	var p *rig56
	seen := false
	p = new56(t, spool.PiecesOptions{Boundary: func(at string) error {
		if at == "before-publish-join" {
			k := saved56(t, p)
			if !k.Core.Meta.Prepared || !k.Core.Pieces[1].Omitted || k.Core.Pieces[1].Gap != 1000 {
				return errors.New("capture omission was not saved before publication")
			}
			seen = true
		}
		if at == "after-publish-join" {
			return cut56
		}
		return nil
	}})
	for i, op := range [][]byte{op1, op2, op3} {
		p.clock = epoch56.Add(time.Duration(i) * time.Second)
		begin56(t, p, i+1, op)
		put56(t, p, op, basic54(26, 0, string(rune('A'+i))))
		if i < 2 {
			pause56(t, p)
		}
	}
	s := snapshot56(t, p.c)
	// The incompatible piece still carries usable timing for the next capture.
	fraction56(t, s.Closures[2].EndTicks, s.Closures[2].EndTimescale, 1253, 600)
	fraction56(t, s.Captures[2].OffsetTicks, s.Captures[2].OffsetTimescale, 1853, 600)
	if p.c.Snapshot().Core.Pieces[1].Omitted {
		t.Fatal("metadata replaced the core's join decision")
	}
	must41(t, p.c.FinishCapture())
	if err := p.c.Run(p.folder); !errors.Is(err, cut56) || !seen {
		t.Fatalf("join did not persist omissions before its cut: %v", err)
	}
	path := filepath.Join(p.r.Dir, "meeting.mp4")
	want := read41(t, path)
	info, err := os.Stat(path)
	must41(t, err)
	checkSamples54(t, want, op1, []frag54{basic54(26, 0, "A"), basic54(1879, 148240, "C")})
	prepares := 0
	p.clock = p.clock.Add(time.Hour)
	p.load(t, spool.PiecesOptions{Boundary: func(at string) error {
		if at == "before-prepare-join" {
			prepares++
		}
		return nil
	}})
	must41(t, p.c.Run(p.folder))
	after, err := os.Stat(path)
	must41(t, err)
	if prepares != 0 || !os.SameFile(info, after) || !bytes.Equal(read41(t, filepath.Join(p.folder, "meeting.mp4")), want) {
		t.Fatal("recovery rebuilt or renamed an already published join")
	}
	if x := p.c.Snapshot().Core.Pieces[1]; !x.Omitted || x.Gap != 1000 || x.Duration != 1000 {
		t.Fatal("recovery lost the core's original omission duration")
	}
	if !reflect.DeepEqual(snapshot56(t, p.c), s) {
		t.Fatal("join recovery changed capture interruption metadata")
	}
	if !bytes.Equal(read41(t, piece41(p.r, 2)), piece54(op2, basic54(26, 0, "B"))) {
		t.Fatal("omitted source was changed or removed")
	}
}

func TestCaptures56EveryBoundary(t *testing.T) {
	op1, op2 := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 2, 1, 7)
	points := map[string]bool{}
	exhausted := false
	for nth := 1; nth <= 600; nth++ {
		armed, calls, later, hit := false, 0, 0, ""
		p := new56(t, spool.PiecesOptions{Boundary: func(at string) error {
			if !armed {
				return nil
			}
			if hit != "" {
				later++
				return cut56
			}
			points[at] = true
			calls++
			if calls == nth {
				hit = at
				return cut56
			}
			return nil
		}})
		begin56(t, p, 1, op1)
		p.clock = epoch56.Add(time.Second)
		put56(t, p, op1, basic54(26, 0, "A"))
		p.clock = epoch56.Add(2 * time.Second)
		armed = true
		x := ops56(t, p.c)
		var err error
		for _, f := range []func() error{
			p.c.CaptureEnded,
			func() error { return p.c.Run(p.folder) },
			func() error { return x.BeginCapture(2) },
			p.c.CarryOn,
			func() error { return x.PutOpening(op2) },
			func() error { return p.c.PutPiece(piece54(op2, basic54(26, 0, "B"))[len(op2):]) },
			p.c.FinishCapture,
			func() error { return p.c.Run(p.folder) },
		} {
			if err = f(); err != nil {
				break
			}
		}
		if hit == "" {
			must41(t, err)
			exhausted = true
			break
		}
		if !errors.Is(err, cut56) {
			t.Fatalf("cut %d (%s) was hidden: %v", nth, hit, err)
		}
		_ = x.BeginCapture(3)
		_ = x.PutOpening(op1)
		_ = p.c.Run(p.folder)
		if later != 0 {
			t.Fatalf("%s authorized later effects on the disabled handle", hit)
		}
		named := map[int][]byte{1: read41(t, piece41(p.r, 1))}
		if b, e := os.ReadFile(piece41(p.r, 2)); e == nil {
			named[2] = b
		} else if !os.IsNotExist(e) {
			t.Fatal(e)
		}
		p.clock = epoch56.Add(time.Hour)
		p.load(t, spool.PiecesOptions{})
		wasFinal := p.c.Snapshot().Core.Meta.Capture == "final"
		must41(t, p.c.Run(p.folder))
		if !wasFinal {
			absent41(t, filepath.Join(p.r.Dir, "meeting.mp4"))
		}
		s := snapshot56(t, p.c)
		if len(s.Captures) > 2 || len(s.Closures) != len(named) {
			t.Fatalf("%s duplicated or lost capture evidence: %+v", hit, s)
		}
		for n, b := range named {
			if !bytes.Equal(read41(t, piece41(p.r, n)), b) || s.Closures[n].Attempt != n || !s.Closures[n].At.Equal(epoch56.Add(time.Duration(n)*time.Second)) {
				t.Fatalf("%s lost named piece %d's original bytes or evidence", hit, n)
			}
		}
		if !wasFinal {
			must41(t, p.c.FinishCapture())
		}
		must41(t, p.c.Run(p.folder))
		want := []frag54{basic54(26, 0, "A")}
		if len(named) == 2 {
			want = append(want, basic54(653, 50160, "B"))
		}
		checkSamples54(t, read41(t, filepath.Join(p.folder, "meeting.mp4")), op1, want)
		if k := saved56(t, p); k.Core.ID != "capture-recording-56" || k.Core.Spool != p.r.Dir || k.JoinedName != "meeting.mp4" {
			t.Fatal("cut changed recording identity or destination")
		}
		p.load(t, spool.PiecesOptions{})
		must41(t, p.c.Run(p.folder))
		if !reflect.DeepEqual(s, snapshot56(t, p.c)) {
			t.Fatal("second recovery changed evidence")
		}
	}
	if !exhausted {
		t.Fatal("boundary sweep did not cover the full path")
	}
	for _, at := range []string{"before-save", "save-written", "save-flushed", "save-renamed", "after-save", "before-write-piece", "after-write-piece", "before-publish-piece", "after-publish-piece", "before-prepare-join", "after-prepare-join", "before-publish-join", "after-publish-join", "before-handover", "after-handover"} {
		if !points[at] {
			t.Fatalf("unobserved save/effect boundary %s", at)
		}
	}
}

func tree56(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	must41(t, filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			out[path] = "directory"
			return nil
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	}))
	return out
}

func TestCaptures56InvalidMetadata(t *testing.T) {
	mutations := []struct {
		name   string
		change func(map[string]any)
	}{
		{"missing-captures", func(k map[string]any) { delete(k, "captures") }},
		{"missing-closures", func(k map[string]any) { delete(k, "closures") }},
		{"range", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["FirstPiece"] = 0 }},
		{"end-range", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["LastPiece"] = 21601 }},
		{"offset-scale", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["OffsetTimescale"] = 0 }},
		{"negative-offset", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["OffsetTicks"] = -1 }},
		{"first-offset", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["OffsetTicks"] = 99 }},
		{"no-opening", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["Opening"] = nil }},
		{"negative-gap", func(k map[string]any) { k["captures"].([]any)[0].(map[string]any)["InterruptionDuration"] = -1 }},
		{"duplicate-attempt", func(k map[string]any) { a := k["captures"].([]any); k["captures"] = append(a, a[0]) }},
		{"closure-owner", func(k map[string]any) { k["closures"].(map[string]any)["1"].(map[string]any)["Attempt"] = 99 }},
		{"closure-out-of-range", func(k map[string]any) { k["closures"].(map[string]any)["21601"] = k["closures"].(map[string]any)["1"] }},
		{"closure-anchor", func(k map[string]any) { k["lastClosedAt"] = epoch56.Add(time.Hour).Format(time.RFC3339Nano) }},
		{"outside-spool", func(k map[string]any) { k["core"].(map[string]any)["Spool"] = "../elsewhere" }},
	}
	for _, tc := range mutations {
		p := new56(t, spool.PiecesOptions{})
		op := opening54(tracks54(), 1, 0, 0)
		begin56(t, p, 1, op)
		put56(t, p, op, basic54(26, 0, "A"))
		_ = saved56(t, p)
		var k map[string]any
		path := filepath.Join(p.r.Dir, "pieces.json")
		must41(t, json.Unmarshal(read41(t, path), &k))
		tc.change(k)
		b, err := json.Marshal(k)
		must41(t, err)
		write41(t, path, b)
		before := tree56(t, p.r.Dir)
		calls := 0
		_, err = p.r.LoadPieces(spool.PiecesOptions{Boundary: func(string) error { calls++; return nil }})
		if err == nil || calls != 0 || !reflect.DeepEqual(before, tree56(t, p.r.Dir)) {
			t.Fatalf("%s was not refused before all effects: %v, calls=%d", tc.name, err, calls)
		}
	}
}

func TestCaptures56LegacyCompatibility(t *testing.T) {
	for _, mode := range []string{"version1", "import", "old-api"} {
		p := new41(t) // checks all seven original writer fixture hashes
		var c *spool.PiecesCaller
		var err error
		opts := spool.PiecesOptions{Now: func() time.Time { return p.clock }}
		if mode == "old-api" {
			c, err = p.r.StartPieces("old-api", joined41, opts)
			must41(t, err)
			for _, whole := range p.whole {
				must41(t, c.PutPiece(whole[len(p.opening):]))
			}
		} else {
			core := pieces.New(21600, 3, "old-recording", p.r.Dir)
			for i, whole := range p.whole {
				write41(t, piece41(p.r, i+1), whole)
				duration, e := mp4.Inspect(bytes.NewReader(whole), p.opening)
				must41(t, e)
				if !core.AcceptPiece(duration) || !core.ReportPieceFlushed(true) || !core.ReportPieceNamed(true) {
					t.Fatal("invalid legacy seed")
				}
			}
			if mode == "version1" {
				core.Pieces = core.Pieces[:6]
				b, e := json.Marshal(disk41{Version: 1, Core: *core, JoinedName: joined41})
				must41(t, e)
				write41(t, filepath.Join(p.r.Dir, "pieces.json"), b)
				c, err = p.r.LoadPieces(opts)
			} else {
				c, err = p.r.ImportPieces("old-recording", joined41, opts)
			}
			must41(t, err)
		}
		s := snapshot56(t, c)
		if len(s.Captures) != 1 || s.Captures[0].FirstPiece != 1 || s.Captures[0].LastPiece != 6 || s.Captures[0].TimingKnown {
			t.Fatalf("%s fabricated a timed capture: %+v", mode, s)
		}
		fraction56(t, s.Captures[0].OffsetTicks, s.Captures[0].OffsetTimescale, 0, 1)
		if mode != "old-api" {
			if !s.LastClosedAt.IsZero() {
				t.Fatal("legacy closure time came from recovery clock or mtime")
			}
			for _, cl := range s.Closures {
				if !cl.At.IsZero() {
					t.Fatal("import invented a historical closure time")
				}
			}
		}
		if c.Snapshot().Core.Meta.Capture != "final" {
			must41(t, c.FinishCapture())
		}
		must41(t, c.Run(p.folder))
		want := joinedBytes41(p, 1, 2, 3, 4, 5, 6)
		if !bytes.Equal(read41(t, filepath.Join(p.folder, joined41)), want) {
			t.Fatalf("%s changed original single-capture bytes", mode)
		}
		keptPieces41(t, p, 6)
		p.clock = p.clock.Add(time.Hour)
		c, err = p.r.LoadPieces(opts)
		must41(t, err)
		must41(t, c.Run(p.folder))
		if !reflect.DeepEqual(s, snapshot56(t, c)) {
			t.Fatal("legacy reload reset or invented evidence")
		}
	}
}

func TestCaptures56WriteFaultAndCapacity(t *testing.T) {
	op1, op2 := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 2, 1, 9)
	failed := false
	p := new56(t, spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
		if strings.Contains(path, ".piece-000002.") {
			failed = true
			return nil, errors.New("disk full")
		}
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}}})
	begin56(t, p, 1, op1)
	put56(t, p, op1, basic54(26, 0, "A"))
	pause56(t, p)
	p.clock = p.clock.Add(time.Second)
	begin56(t, p, 2, op2)
	if p.c.PutPiece(piece54(op2, basic54(26, 0, "B"))[len(op2):]) == nil || !failed {
		t.Fatal("write failure did not stop capture")
	}
	s := snapshot56(t, p.c)
	if len(s.Closures) != 1 || !s.LastClosedAt.Equal(epoch56) || p.c.Snapshot().StopReason == "" || !p.c.Snapshot().Core.Meta.CaptureFault {
		t.Fatal("write failure fabricated a closed replacement piece")
	}
	if p.c.CarryOn() == nil {
		t.Fatal("write-faulted capture resumed")
	}
	must41(t, p.c.FinishCapture())
	must41(t, p.c.Run(p.folder))
	checkSamples54(t, read41(t, filepath.Join(p.folder, "meeting.mp4")), op1, []frag54{basic54(26, 0, "A")})
	// The full real bound, seeded with core transitions and hard links to avoid
	// 86,000 flushes. Metadata remains consistent with every published number.
	q := new56(t, spool.PiecesOptions{})
	begin56(t, q, 1, op1)
	put56(t, q, op1, basic54(26, 0, "A"))
	k := saved56(t, q)
	core := pieces.New(21600, 3, k.Core.ID, k.Core.Spool)
	for n := 1; n < 21600; n++ {
		if n > 1 {
			must41(t, os.Link(piece41(q.r, 1), piece41(q.r, n)))
		}
		if !core.AcceptPiece(2) || !core.ReportPieceFlushed(true) || !core.ReportPieceNamed(true) {
			t.Fatal("capacity seed transition refused")
		}
		k.Closures[n] = k.Closures[1]
	}
	core.Pieces = core.Pieces[:21599]
	k.Core, k.Captures[0].LastPiece = *core, 21599
	b, err := json.Marshal(k)
	must41(t, err)
	write41(t, filepath.Join(q.r.Dir, "pieces.json"), b)
	q.load(t, spool.PiecesOptions{})
	q.clock = q.clock.Add(time.Second)
	begin56(t, q, 2, op2)
	last := piece54(op2, basic54(26, 0, "Z"))
	if q.c.PutPiece(last[len(op2):]) == nil {
		t.Fatal("last closed slot did not request Stop")
	}
	state := q.c.Snapshot()
	if state.Core.Meta.NextNumber != 21601 || !state.Core.Pieces[21599].Known || state.StopReason == "" || state.Core.Meta.Capture == "final" {
		t.Fatal("capacity changed core authority or fabricated finality")
	}
	s = snapshot56(t, q.c)
	if s.Closures[21600].Attempt != 2 || !s.LastClosedAt.Equal(q.clock) || len(s.Closures) != 21600 {
		t.Fatal("last slot lost capture closure evidence")
	}
	if q.c.PutPiece(last[len(op2):]) == nil || ops56(t, q.c).BeginCapture(3) == nil {
		t.Fatal("capacity admitted more capture")
	}
	absent41(t, piece41(q.r, 21601))
	if !bytes.Equal(read41(t, piece41(q.r, 21600)), last) {
		t.Fatal("capacity overwrote last closed media")
	}
}
