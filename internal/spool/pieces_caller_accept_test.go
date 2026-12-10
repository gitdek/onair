package spool_test

import (
	"bytes"
	"crypto/sha256"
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

	"github.com/gitdek/onair/core/handover/handover"
	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/spool"
)

// Contract for the new, separate caller (legacy Recording methods stay intact):
//
// (*Recording).StartPieces(id, joinedName string, opts PiecesOptions)
// and (*Recording).LoadPieces(opts PiecesOptions) return (*PiecesCaller, error).
// Start refuses an existing pieces.json; Load restores and calls Recover once,
// saves that transition, and leaves eligible disk work to Run. Neither scans
// other recordings. Load does not decide that capture has permanently ended.
//
// PiecesCaller has PutPiece([]byte) error (media without the opening),
// CarryOn() error, FinishCapture() error, AskRetry() error, Run(folder string)
// error, and Snapshot() PiecesSnapshot. FinishCapture persists host finality;
// Run drains eligible work, including finalization, but never finalizes merely
// because capture is paused. Run returns detailed failure/stopped errors;
// repeated Run in a failed phase does no work until an explicit or launch retry.
// PutPiece returns a stop error immediately when the last slot closes.
// Snapshot is a detached value with Core pieces.Recording (all 21,600 slots),
// JoinedName string, Detail string, StopReason string, and Stopped bool.
// Stopped distinguishes unresolved delivery.Err from HandoverFailed; ErrStuck
// retains errors.Is identity. Detail and StopReason survive persistence/reload.
//
// pieces.json is version 2 JSON: {version, core, joinedName, detail, stopReason,
// stopped}. core uses pieces.Recording's fields but serializes only numbered
// slots, including an outstanding open slot, never the unused capacity. Omitted
// optional empty caller fields are fine. Load expands unused slots to zero.
// Metadata and identity are not inferred from legacy directory conventions.
//
// PiecesOptions has Now func() time.Time, Stage StageOptions,
// Boundary func(string) error, and RemovePiece func(string) error (default
// os.Remove). Nil options use real I/O and time.Now. Stage faults are ordinary
// I/O failures, truthfully reported, including errors AFTER a link took effect:
// same regular inode as the hidden output is a named success, never failure.
// The naming report's successful record save durably flushes that directory.
//
// Boundary is a crash/save-failure seam, not an alternative policy engine.
// For each pieces save it sees before-save, save-written (before file Sync),
// save-flushed (after file Sync/Close, before rename), save-renamed (before
// directory Sync), after-save. It also sees before-/after- around write-piece,
// publish-piece, discard-piece, prepare-join, publish-join, discard-join,
// handover and each remove-piece. After-effect boundaries precede the report's
// save; publication evidence is discarded only after its report is durable.
// A Boundary error returns immediately and disables further effects on that
// handle until a new Load; it does not fabricate a core failure. Stage/Remove
// errors instead leave truthful, persisted state and can be resumed as allowed.
// Saves are whole hidden writes, file flush, rename, directory flush. Failure
// at ANY save stage authorizes no next effect. Callback reentry is unnecessary.
// All operations on one handle are serialized, independently of other recordings.
// The handover boundary surrounds a core Handover request; later delivery-owned
// retention maintenance is not a new hand-over request.

const joined41 = "2026-12-07 10.00.00 On Air.mp4"

var killed41 = errors.New("injected caller interruption")
var epoch41 = time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

// Runtime lookup lets every selected test complete with an assertion failure
// on the independent base, where the proposed caller does not exist. These
// adapters supply no caller behavior; they invoke only production methods.
type options41 struct {
	Now         func() time.Time
	Stage       spool.StageOptions
	Boundary    func(string) error
	RemovePiece func(string) error
}
type snapshot41 struct {
	Core                           pieces.Recording
	JoinedName, Detail, StopReason string
	Stopped                        bool
}
type reflected41 struct {
	t     *testing.T
	value reflect.Value
}

func construct41(t *testing.T, r *spool.Recording, method, id, name string, o options41) (caller41, error) {
	t.Helper()
	m := reflect.ValueOf(r).MethodByName(method)
	if !m.IsValid() {
		t.Fatalf("Recording.%s is missing: the pieces core has no durable caller", method)
	}
	n := 1
	if method == "StartPieces" {
		n = 3
	}
	if m.Type().NumIn() != n || m.Type().NumOut() != 2 {
		t.Fatalf("Recording.%s has the wrong signature", method)
	}
	optType := m.Type().In(n - 1)
	if optType.Kind() != reflect.Struct {
		t.Fatal("PiecesOptions must be a struct")
	}
	opts := reflect.New(optType).Elem()
	from := reflect.ValueOf(o)
	for i := 0; i < from.NumField(); i++ {
		field := from.Type().Field(i).Name
		to := opts.FieldByName(field)
		if !to.IsValid() || !to.CanSet() || !from.Field(i).Type().AssignableTo(to.Type()) {
			t.Fatalf("PiecesOptions.%s has the wrong type", field)
		}
		to.Set(from.Field(i))
	}
	args := []reflect.Value{opts}
	if n == 3 {
		args = append([]reflect.Value{reflect.ValueOf(id), reflect.ValueOf(name)}, args...)
	}
	out := m.Call(args)
	var c caller41
	if !out[0].IsNil() {
		c = &reflected41{t, out[0]}
	}
	var err error
	if !out[1].IsNil() {
		err = out[1].Interface().(error)
	}
	if c == nil && err == nil {
		t.Fatal("constructor returned neither caller nor error")
	}
	return c, err
}
func (c *reflected41) call(name string, args ...any) []reflect.Value {
	c.t.Helper()
	m := c.value.MethodByName(name)
	if !m.IsValid() {
		c.t.Fatalf("PiecesCaller.%s is missing", name)
	}
	vs := make([]reflect.Value, len(args))
	for i, a := range args {
		vs[i] = reflect.ValueOf(a)
	}
	return m.Call(vs)
}
func (c *reflected41) err(name string, args ...any) error {
	c.t.Helper()
	out := c.call(name, args...)
	if len(out) != 1 {
		c.t.Fatalf("PiecesCaller.%s must return error", name)
	}
	if out[0].IsNil() {
		return nil
	}
	return out[0].Interface().(error)
}
func (c *reflected41) PutPiece(b []byte) error { return c.err("PutPiece", b) }
func (c *reflected41) CarryOn() error          { return c.err("CarryOn") }
func (c *reflected41) FinishCapture() error    { return c.err("FinishCapture") }
func (c *reflected41) AskRetry() error         { return c.err("AskRetry") }
func (c *reflected41) Run(folder string) error { return c.err("Run", folder) }
func (c *reflected41) Snapshot() snapshot41 {
	c.t.Helper()
	out := c.call("Snapshot")
	if len(out) != 1 || out[0].Kind() != reflect.Struct {
		c.t.Fatal("Snapshot must return PiecesSnapshot")
	}
	v := out[0]
	field := func(name string) reflect.Value {
		f := v.FieldByName(name)
		if !f.IsValid() {
			c.t.Fatalf("PiecesSnapshot.%s is missing", name)
		}
		return f
	}
	// Do not clone the slice here: the production snapshot must detach it.
	return snapshot41{Core: field("Core").Interface().(pieces.Recording),
		JoinedName: field("JoinedName").String(), Detail: field("Detail").String(),
		StopReason: field("StopReason").String(), Stopped: field("Stopped").Bool()}
}

type caller41 interface {
	PutPiece([]byte) error
	CarryOn() error
	FinishCapture() error
	AskRetry() error
	Run(string) error
	Snapshot() snapshot41
}
type disk41 struct {
	Version      int                        `json:"version"`
	Core         pieces.Recording           `json:"core"`
	JoinedName   string                     `json:"joinedName"`
	Detail       string                     `json:"detail"`
	StopReason   string                     `json:"stopReason"`
	Stopped      bool                       `json:"stopped"`
	Captures     []spool.CaptureRecord      `json:"captures"`
	Closures     map[int]spool.PieceClosure `json:"closures"`
	LastClosedAt time.Time                  `json:"lastClosedAt"`
	Pending      json.RawMessage            `json:"pending,omitempty"`
}
type rig41 struct {
	r       *spool.Recording
	folder  string
	clock   time.Time
	opening []byte
	whole   [][]byte
}

func read41(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func write41(t *testing.T, path string, b []byte) {
	t.Helper()
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
}
func absent41(t *testing.T, path string) {
	t.Helper()
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("expected absent %s: %v", path, e)
	}
}
func hidden41(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".part")
}
func piece41(r *spool.Recording, n int) string {
	return filepath.Join(r.Dir, fmt.Sprintf("piece-%06d.mp4", n))
}
func sync41(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func must41(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func saved41(t *testing.T, r *spool.Recording) disk41 {
	t.Helper()
	var d disk41
	must41(t, json.Unmarshal(read41(t, filepath.Join(r.Dir, "pieces.json")), &d))
	return d
}
func seed41(t *testing.T, r *spool.Recording, d disk41) {
	t.Helper()
	b, e := json.Marshal(d)
	must41(t, e)
	write41(t, filepath.Join(r.Dir, "pieces.json"), b)
}
func new41(t *testing.T) *rig41 {
	t.Helper()
	hashes := []string{
		"820066af01b1c181ba972201ede8a77bb59a780b83769c9ede1da0b1b9da1510",
		"ec1e3ca8573bd69eff9cc782c75ef23fa5ac36bd5bece8f686bc0d7c54893319",
		"09dbda8b60b1d4860e8cf0d471513a1348085fba307bdb9a940f54fcaa8a7014",
		"b4aa296231e8bc83f3840fedb769bf38c63979089fe20cfd24f35bbc5908b9fa",
		"33c5f8cbc07cf094dc46237412de72cff0c51cca20baf5be609d53b08f7dba07",
		"956e6b15f13f47af86b0591c778035a011905df9f579ec295c708a09018ef4b4",
		"fdb03e7e10ff8055b9293661a1451b5ab953c2cbb8dea86574150b3a4ce5196c",
	}
	p := &rig41{folder: t.TempDir(), clock: epoch41}
	var e error
	p.r, e = spool.Create(t.TempDir(), "recording")
	must41(t, e)
	for i, h := range hashes {
		name := "init.mp4"
		if i > 0 {
			name = fmt.Sprintf("piece-%06d.mp4", i)
		}
		b := read41(t, filepath.Join("testdata", "writer", name))
		if fmt.Sprintf("%x", sha256.Sum256(b)) != h {
			t.Fatalf("%s is not the original writer fixture", name)
		}
		if i == 0 {
			p.opening = b
		} else {
			p.whole = append(p.whole, b)
		}
	}
	must41(t, p.r.PutOpening(p.opening))
	return p
}
func (p *rig41) opts(o options41) options41 {
	if o.Now == nil {
		o.Now = func() time.Time { return p.clock }
	}
	return o
}
func start41(t *testing.T, p *rig41, o options41) caller41 {
	t.Helper()
	c, e := construct41(t, p.r, "StartPieces", "stable-recording-41", joined41, p.opts(o))
	must41(t, e)
	return c
}
func load41(t *testing.T, p *rig41, o options41) caller41 {
	t.Helper()
	c, e := construct41(t, p.r, "LoadPieces", "", "", p.opts(o))
	must41(t, e)
	return c
}
func put41(t *testing.T, p *rig41, c caller41, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		must41(t, c.PutPiece(p.whole[i][len(p.opening):]))
	}
}
func joinedBytes41(p *rig41, ns ...int) []byte {
	b := bytes.Clone(p.opening)
	for _, n := range ns {
		b = append(b, p.whole[n-1][len(p.opening):]...)
	}
	return b
}
func delivered41(t *testing.T, p *rig41, c caller41, want []byte) {
	t.Helper()
	s := c.Snapshot()
	if !s.Core.Meta.HandedOver {
		t.Fatalf("not delivered: %+v, %q", s.Core.Meta, s.Detail)
	}
	entries, e := os.ReadDir(p.folder)
	must41(t, e)
	if len(entries) != 1 || entries[0].Name() != joined41 {
		t.Fatalf("archive holds %v", entries)
	}
	if !bytes.Equal(read41(t, filepath.Join(p.folder, joined41)), want) {
		t.Fatal("archive does not hold exactly the whole expected join")
	}
}
func keptPieces41(t *testing.T, p *rig41, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		if !bytes.Equal(read41(t, piece41(p.r, i)), p.whole[i-1]) {
			t.Fatalf("piece %d changed", i)
		}
	}
}

func TestPiecesCallerWriterLifecycle(t *testing.T) {
	p := new41(t)
	c := start41(t, p, options41{})
	s := c.Snapshot()
	if len(s.Core.Pieces) != 21600 || s.Core.Limit != 3 || s.Core.ID != "stable-recording-41" || s.Core.Spool != p.r.Dir || s.JoinedName != joined41 {
		t.Fatalf("configuration: %+v", s.Core.Meta)
	}
	if d := saved41(t, p.r); d.Version != 2 || len(d.Core.Pieces) != 0 || d.Core.ID != s.Core.ID || d.JoinedName != joined41 {
		t.Fatal("new record is not compact and complete")
	}
	before := read41(t, filepath.Join(p.r.Dir, "pieces.json"))
	if _, e := construct41(t, p.r, "StartPieces", "replacement", "other.mp4", p.opts(options41{})); e == nil {
		t.Fatal("start replaced an existing identity")
	}
	if !bytes.Equal(before, read41(t, filepath.Join(p.r.Dir, "pieces.json"))) {
		t.Fatal("duplicate start changed record")
	}
	put41(t, p, c, 6)
	durations := []int{2006, 2006, 2006, 2000, 2006, 64}
	d := saved41(t, p.r)
	if len(d.Core.Pieces) != 6 || d.Core.Meta.NextNumber != 7 || d.Core.Meta.Open != 0 {
		t.Fatalf("numbered slots: %+v", d.Core.Meta)
	}
	for i, w := range durations {
		if d.Core.Pieces[i].Duration != w || !d.Core.Pieces[i].Known {
			t.Fatalf("piece %d: %+v", i+1, d.Core.Pieces[i])
		}
	}
	must41(t, c.Run(p.folder))
	absent41(t, filepath.Join(p.r.Dir, joined41))
	must41(t, c.FinishCapture())
	must41(t, c.Run(p.folder))
	delivered41(t, p, c, joinedBytes41(p, 1, 2, 3, 4, 5, 6))
	keptPieces41(t, p, 6)
	if c.PutPiece(p.whole[0][len(p.opening):]) == nil {
		t.Fatal("accepted media after finality")
	}
	s = c.Snapshot()
	s.Core.Pieces[0].Duration = 99
	if c.Snapshot().Core.Pieces[0].Duration != 2006 {
		t.Fatal("snapshot aliases live metadata")
	}
	c = load41(t, p, options41{})
	must41(t, c.Run(p.folder))
	delivered41(t, p, c, joinedBytes41(p, 1, 2, 3, 4, 5, 6))
	if c.Snapshot().Core.Pieces[21599] != (pieces.Piece{}) {
		t.Fatal("unused slots did not restore as zero")
	}
}

func TestPiecesCallerDurableOrdering(t *testing.T) {
	p := new41(t)
	seen := map[string]int{}
	phases := map[string]string{"before-write-piece": "Write", "before-publish-piece": "Name", "before-prepare-join": "Join", "before-publish-join": "PublishJoin", "before-handover": "Handover", "before-remove-piece": "Remove"}
	o := options41{Boundary: func(point string) error {
		seen[point]++
		if phase, ok := phases[point]; ok {
			d := saved41(t, p.r)
			if d.Core.Meta.Phase != phase {
				t.Fatalf("%s without persisted %s: %+v", point, phase, d.Core.Meta)
			}
			if point == "before-publish-piece" && !d.Core.Meta.FlushReported {
				t.Fatal("publication before durable flush report")
			}
			if point == "before-publish-join" && (!d.Core.Meta.Prepared || d.JoinedName != joined41) {
				t.Fatal("publication without manifest/name")
			}
			if point == "before-remove-piece" && (!d.Core.Meta.HandedOver || !d.Core.Meta.RetentionElapsed) {
				t.Fatal("deletion not authorized")
			}
		}
		return nil
	}}
	c := start41(t, p, o)
	put41(t, p, c, 2)
	must41(t, c.FinishCapture())
	must41(t, c.Run(p.folder))
	write41(t, filepath.Join(p.r.Dir, "notes.txt"), []byte("keep these notes"))
	p.clock = p.clock.Add(72 * time.Hour)
	must41(t, c.Run(p.folder))
	for point := range phases {
		if seen[point] == 0 {
			t.Fatalf("missing boundary %s", point)
		}
	}
	for _, point := range []string{"save-written", "save-flushed", "save-renamed", "after-save", "after-write-piece", "after-publish-piece", "after-prepare-join", "after-publish-join", "after-handover", "after-remove-piece"} {
		if seen[point] == 0 {
			t.Fatalf("missing boundary %s", point)
		}
	}
	if c.Snapshot().Core.Meta.Phase != "Done" {
		t.Fatal("retention did not finish")
	}
	must41(t, c.Run(p.folder))
	d, ok, e := delivery.Load(p.r.Dir)
	must41(t, e)
	if !ok {
		t.Fatal("delivery record disappeared")
	}
	report := d.Run(p.folder, func() time.Time { return p.clock })
	if !report.Delivered || !d.Done() {
		t.Fatalf("delivery no longer owns joined-copy cleanup: %+v", report)
	}
	entries, e := os.ReadDir(p.r.Dir)
	must41(t, e)
	for _, entry := range entries {
		name := entry.Name()
		if name != "init.mp4" && (strings.HasSuffix(name, ".mp4") || strings.HasSuffix(name, ".mp4.part")) {
			t.Fatalf("retention left media behind: %s", name)
		}
	}
	if !bytes.Equal(read41(t, filepath.Join(p.r.Dir, "init.mp4")), p.opening) {
		t.Fatal("retention changed the opening segment")
	}
	if string(read41(t, filepath.Join(p.r.Dir, "notes.txt"))) != "keep these notes" {
		t.Fatal("retention changed unrelated notes")
	}
}

func TestPiecesCallerEverySaveFailureStopsEffects(t *testing.T) {
	// Sweep every save in capture, join, hand-over reporting and retention. The
	// first run with no nth save ends the sweep, independently for each boundary.
	for _, point := range []string{"before-save", "save-written", "save-flushed", "save-renamed", "after-save"} {
		t.Run(point, func(t *testing.T) {
			exhausted := false
			for nth := 1; nth <= 80; nth++ {
				p := new41(t)
				c := start41(t, p, options41{})
				_ = c
				calls, hit, after := 0, false, 0
				o := options41{Boundary: func(at string) error {
					if hit {
						after++
					}
					if at == point {
						calls++
						if calls == nth {
							hit = true
							return killed41
						}
					}
					return nil
				}}
				c, e := construct41(t, p.r, "LoadPieces", "", "", p.opts(o))
				if e == nil {
					e = c.CarryOn()
				}
				if e == nil {
					e = c.PutPiece(p.whole[0][len(p.opening):])
				}
				if e == nil {
					e = c.FinishCapture()
				}
				if e == nil {
					e = c.Run(p.folder)
				}
				if e == nil {
					p.clock = epoch41.Add(72 * time.Hour)
					e = c.Run(p.folder)
				}
				if !hit {
					if e != nil {
						t.Fatal(e)
					}
					exhausted = true
					break
				}
				if e == nil {
					t.Fatalf("save %d at %s hid failure", nth, point)
				}
				if c != nil {
					_ = c.Run(p.folder)
					_ = c.PutPiece(p.whole[0][len(p.opening):])
				}
				if after != 0 {
					t.Fatalf("save %d at %s authorized %d later boundaries", nth, point, after)
				}
				// A saved old or new whole record must always be reloadable. Named media
				// survive recovery; the only possible absence is an unnamed open piece or
				// a piece already removed under the durable retention request.
				d := saved41(t, p.r)
				_, pieceErr := os.Lstat(piece41(p.r, 1))
				hadPiece := pieceErr == nil
				if d.Core.Meta.HandedOver && !bytes.Equal(read41(t, filepath.Join(p.folder, joined41)), joinedBytes41(p, 1)) {
					t.Fatal("delivery was not whole")
				}
				p.clock = epoch41
				again := load41(t, p, options41{})
				_ = again.Run(p.folder)
				if again.Snapshot().Core.Meta.Capture != "final" {
					must41(t, again.FinishCapture())
				}
				_ = again.Run(p.folder)
				if hadPiece && !d.Core.Meta.RetentionElapsed {
					keptPieces41(t, p, 1)
					delivered41(t, p, again, joinedBytes41(p, 1))
				}
			}
			if !exhausted {
				t.Fatal("save sweep did not finish")
			}
		})
	}
}

func TestPiecesCallerPieceRecoveryAndFinality(t *testing.T) {
	for _, point := range []string{"before-write-piece", "after-write-piece", "before-publish-piece", "after-publish-piece"} {
		t.Run(point, func(t *testing.T) {
			p := new41(t)
			armed, hit := false, false
			c := start41(t, p, options41{Boundary: func(at string) error {
				if armed && at == point {
					hit = true
					return killed41
				}
				return nil
			}})
			put41(t, p, c, 1)
			armed = true
			if e := c.PutPiece(p.whole[1][len(p.opening):]); e == nil || !hit {
				t.Fatal("piece interruption did not occur")
			}
			d := saved41(t, p.r)
			if d.Core.Meta.Open != 2 || len(d.Core.Pieces) != 2 || d.Core.Pieces[1].Duration != 2006 {
				t.Fatalf("open metadata lost: %+v", d.Core.Meta)
			}
			named := point == "after-publish-piece"
			c = load41(t, p, options41{})
			if c.Snapshot().Core.Meta.Capture != "paused" {
				t.Fatal("load fabricated permanent capture end")
			}
			must41(t, c.Run(p.folder))
			absent41(t, filepath.Join(p.r.Dir, joined41))
			absent41(t, hidden41(piece41(p.r, 2)))
			wantNext := 2
			if named {
				wantNext = 3
			}
			if s := c.Snapshot(); s.Core.Meta.Open != 0 || s.Core.Meta.NextNumber != wantNext || s.Core.Pieces[1].Known != named {
				t.Fatalf("reconciliation: %+v", s.Core.Meta)
			}
			must41(t, c.FinishCapture())
			must41(t, c.Run(p.folder))
			ns := []int{1}
			if named {
				ns = append(ns, 2)
			}
			delivered41(t, p, c, joinedBytes41(p, ns...))
		})
	}
	p := new41(t)
	c := start41(t, p, options41{})
	must41(t, c.FinishCapture())
	must41(t, c.Run(p.folder))
	if c.Snapshot().Core.Meta.Phase != "Empty" {
		t.Fatal("empty capture did not become Empty")
	}
	absent41(t, filepath.Join(p.r.Dir, joined41))
	absent41(t, filepath.Join(p.r.Dir, "handover.json"))
}

type outputFault41 struct {
	*os.File
	where string
	why   error
}

func (f *outputFault41) Write(b []byte) (int, error) {
	if f.where == "write" {
		n, e := f.File.Write(b[:len(b)/2])
		return n, errors.Join(e, f.why)
	}
	return f.File.Write(b)
}
func (f *outputFault41) Sync() error {
	if f.where == "sync" {
		return f.why
	}
	return f.File.Sync()
}
func (f *outputFault41) Close() error {
	e := f.File.Close()
	if f.where == "close" {
		return errors.Join(e, f.why)
	}
	return e
}

func TestPiecesCallerWriteFailureAndDurationFallback(t *testing.T) {
	for _, where := range []string{"create", "write", "sync", "close"} {
		t.Run(where, func(t *testing.T) {
			p := new41(t)
			armed := false
			why := errors.New("piece disk failure at " + where)
			c := start41(t, p, options41{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
				if armed && strings.Contains(path, ".piece-") && where == "create" {
					return nil, why
				}
				f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if e != nil {
					return nil, e
				}
				if armed && strings.Contains(path, ".piece-") {
					return &outputFault41{f, where, why}, nil
				}
				return f, nil
			}}})
			put41(t, p, c, 1)
			armed = true
			if e := c.PutPiece(p.whole[1][len(p.opening):]); e == nil || !strings.Contains(e.Error(), why.Error()) {
				t.Fatalf("failure reason: %v", e)
			}
			_ = c.Run(p.folder)
			s := c.Snapshot()
			if !s.Core.Meta.CaptureFault || s.StopReason == "" || !strings.Contains(s.Detail, why.Error()) || s.Core.Meta.ErrorAt != p.r.Dir {
				t.Fatalf("fault not recorded: %+v %q", s.Core.Meta, s.Detail)
			}
			absent41(t, piece41(p.r, 2))
			absent41(t, hidden41(piece41(p.r, 2)))
			if c.PutPiece(p.whole[1][len(p.opening):]) == nil {
				t.Fatal("faulted capture accepted another piece")
			}
			c = load41(t, p, options41{})
			if !strings.Contains(c.Snapshot().Detail, why.Error()) || c.Snapshot().StopReason == "" {
				t.Fatal("restart lost detailed capture error")
			}
			if c.CarryOn() == nil {
				t.Fatal("restarted a faulted capture")
			}
			must41(t, c.FinishCapture())
			must41(t, c.Run(p.folder))
			delivered41(t, p, c, joinedBytes41(p, 1))
			keptPieces41(t, p, 1)
		})
	}
	p := new41(t)
	c := start41(t, p, options41{})
	must41(t, c.PutPiece([]byte("no usable timing")))
	if s := c.Snapshot(); s.Core.Pieces[0].Duration != 4000 || !s.Core.Pieces[0].Known {
		t.Fatal("timing fallback was not saved")
	}
}

func TestPiecesCallerCapacityStopsAtLastClosedPiece(t *testing.T) {
	p := new41(t)
	c := start41(t, p, options41{})
	d := saved41(t, p.r)
	// Construct a long recording through public core transitions and real names,
	// without 86,000 fsyncs. This is not a reduced-capacity substitute.
	b := pieces.New(21600, 3, d.Core.ID, d.Core.Spool)
	write41(t, piece41(p.r, 1), p.whole[0])
	for n := 1; n < 21600; n++ {
		if n > 1 {
			must41(t, os.Link(piece41(p.r, 1), piece41(p.r, n)))
		}
		if !b.AcceptPiece(2006) || !b.ReportPieceFlushed(true) || !b.ReportPieceNamed(true) {
			t.Fatal("could not seed core")
		}
		d.Closures[n] = spool.PieceClosure{Attempt: 1}
	}
	d.Captures[0].LastPiece = 21599
	d.Core = *b
	d.Core.Pieces = d.Core.Pieces[:21599]
	seed41(t, p.r, d)
	c = load41(t, p, options41{})
	must41(t, c.CarryOn())
	if e := c.PutPiece(p.whole[5][len(p.opening):]); e == nil {
		t.Fatal("last closed piece did not immediately ask host to stop")
	}
	s := c.Snapshot()
	if s.StopReason == "" || s.Core.Meta.NextNumber != 21601 || !s.Core.Pieces[21599].Known || s.Core.Pieces[21599].Duration != 64 {
		t.Fatalf("capacity status: %+v %q", s.Core.Meta, s.StopReason)
	}
	last := read41(t, piece41(p.r, 21600))
	if e := c.PutPiece(p.whole[0][len(p.opening):]); e == nil {
		t.Fatal("accepted piece beyond capacity")
	}
	absent41(t, piece41(p.r, 21601))
	if !bytes.Equal(last, read41(t, piece41(p.r, 21600))) {
		t.Fatal("last piece overwritten")
	}
	if c.Snapshot().Core.Meta.Capture == "final" {
		t.Fatal("capacity fabricated host finality")
	}
}

func TestPiecesCallerNamedPieceDespitePublishError(t *testing.T) {
	p := new41(t)
	failed := false
	c := start41(t, p, options41{Stage: spool.StageOptions{SyncDir: func(dir string) error {
		if _, e := os.Lstat(piece41(p.r, 2)); e == nil && !failed {
			failed = true
			return errors.New("piece link succeeded; directory flush failed")
		}
		return sync41(dir)
	}}})
	put41(t, p, c, 1)
	_ = c.PutPiece(p.whole[1][len(p.opening):])
	if !failed {
		t.Fatal("did not fail after the piece's link")
	}
	s := c.Snapshot()
	if !s.Core.Pieces[1].Known || s.Core.Meta.Open != 0 || s.Core.Meta.NextNumber != 3 || s.Core.Meta.CaptureFault {
		t.Fatalf("named piece reported as failed: %+v", s.Core.Meta)
	}
	if !saved41(t, p.r).Core.Pieces[1].Known {
		t.Fatal("naming report not durably saved on the same handle")
	}
	must41(t, c.FinishCapture())
	must41(t, c.Run(p.folder))
	delivered41(t, p, c, joinedBytes41(p, 1, 2))
	keptPieces41(t, p, 2)
}

func TestPiecesCallerNamedJoinDespitePublishError(t *testing.T) {
	p := new41(t)
	failed := false
	handoverCalls := 0
	c := start41(t, p, options41{
		Stage: spool.StageOptions{SyncDir: func(dir string) error {
			if _, e := os.Lstat(filepath.Join(p.r.Dir, joined41)); e == nil && !failed {
				failed = true
				return errors.New("join link succeeded; directory flush failed")
			}
			return sync41(dir)
		}},
		Boundary: func(point string) error {
			if point == "before-handover" {
				handoverCalls++
			}
			return nil
		},
	})
	put41(t, p, c, 2)
	must41(t, c.FinishCapture())
	_ = c.Run(p.folder)
	if !failed {
		t.Fatal("did not fail after the joined name appeared")
	}
	// No Load, AskRetry or implicit Recover is permitted to repair this case.
	must41(t, c.Run(p.folder))
	must41(t, c.Run(p.folder))
	delivered41(t, p, c, joinedBytes41(p, 1, 2))
	keptPieces41(t, p, 2)
	if handoverCalls != 1 {
		t.Fatalf("hand-over requests = %d, want 1", handoverCalls)
	}
	if c.Snapshot().Core.Meta.Interruptions != 0 {
		t.Fatal("ordinary I/O error counted as a launch")
	}
}

func TestPiecesCallerManifestAndNamedJoinRecovery(t *testing.T) {
	for _, cut := range []string{"before-publish-join", "after-publish-join"} {
		t.Run(cut, func(t *testing.T) {
			p := new41(t)
			hit := false
			c := start41(t, p, options41{Boundary: func(point string) error {
				if point == "before-publish-join" {
					d := saved41(t, p.r)
					if !d.Core.Meta.Prepared || d.Core.Meta.JoinCount != 3 || !d.Core.Pieces[1].Omitted || d.Core.Pieces[1].Gap != 2006 || d.JoinedName != joined41 {
						t.Fatalf("unsaved or wrong manifest: %+v", d.Core.Meta)
					}
				}
				if point == cut {
					hit = true
					return killed41
				}
				return nil
			}})
			put41(t, p, c, 3)
			// Saved 2006ms is authoritative even if reinspection can find no duration.
			write41(t, piece41(p.r, 2), []byte("damaged after capture"))
			must41(t, c.FinishCapture())
			if c.Run(p.folder) == nil || !hit {
				t.Fatal("join did not stop at boundary")
			}
			if saved41(t, p.r).Core.Meta.Phase != "PublishJoin" {
				t.Fatal("publication request not kept")
			}
			prepared := read41(t, hidden41(filepath.Join(p.r.Dir, joined41)))
			if !bytes.Equal(prepared, joinedBytes41(p, 1, 3)) {
				t.Fatal("join did not omit only the damaged piece")
			}
			calls, discards := 0, 0
			c = load41(t, p, options41{Boundary: func(point string) error {
				if point == "before-discard-join" {
					discards++
				}
				if point == "before-prepare-join" {
					calls++
					if discards == 0 {
						t.Fatal("retry started before unnamed output was discarded")
					}
				}
				return nil
			}})
			must41(t, c.Run(p.folder))
			delivered41(t, p, c, joinedBytes41(p, 1, 3))
			want := 1
			if cut == "after-publish-join" {
				want = 0
			}
			if calls != want {
				t.Fatalf("prepared %d times, want %d", calls, want)
			}
			s := c.Snapshot()
			if !s.Core.Pieces[1].Omitted || s.Core.Pieces[1].Gap != 2006 || s.Core.Pieces[1].Duration != 2006 {
				t.Fatal("saved duration/omission lost")
			}
			if s.Core.Meta.Interruptions != want {
				t.Fatal("incorrect interruption count")
			}
			if string(read41(t, piece41(p.r, 2))) != "damaged after capture" {
				t.Fatal("damaged piece removed or rewritten")
			}
			for _, n := range []int{1, 3} {
				if !bytes.Equal(read41(t, piece41(p.r, n)), p.whole[n-1]) {
					t.Fatal("readable piece changed")
				}
			}
		})
	}
}

func TestPiecesCallerJoinFailureAndRetry(t *testing.T) {
	for _, kind := range []string{"all unreadable", "output failure", "occupied join name"} {
		for _, retry := range []string{"person", "launch"} {
			t.Run(kind+"/"+retry, func(t *testing.T) {
				p := new41(t)
				fail := true
				joins := 0
				why := errors.New("join output disk refused")
				opts := options41{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
					if fail && kind == "output failure" && filepath.Base(path) == "."+joined41+".part" {
						return nil, why
					}
					return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				}}, Boundary: func(point string) error {
					if point == "before-prepare-join" {
						joins++
					}
					return nil
				}}
				c := start41(t, p, opts)
				put41(t, p, c, 2)
				if kind == "all unreadable" {
					for n := 1; n <= 2; n++ {
						write41(t, piece41(p.r, n), []byte("unreadable"))
					}
				}
				if kind == "occupied join name" {
					write41(t, filepath.Join(p.r.Dir, joined41), []byte("a foreign join"))
				}
				must41(t, c.FinishCapture())
				if c.Run(p.folder) == nil {
					t.Fatal("failed join returned no error")
				}
				s := c.Snapshot()
				if s.Core.Meta.Phase != "JoinFailed" || s.Core.Meta.HandedOver || s.Detail == "" || s.Core.Meta.ErrorAt != p.r.Dir {
					t.Fatalf("join failure: %+v %q", s.Core.Meta, s.Detail)
				}
				if kind == "output failure" && !strings.Contains(s.Detail, why.Error()) {
					t.Fatal("lost output failure detail")
				}
				if kind == "all unreadable" && s.Core.Meta.Error != "none readable" {
					t.Fatal("all-unreadable result not reported")
				}
				_ = c.Run(p.folder)
				if joins != 1 {
					t.Fatal("failed join retried without permission")
				}
				absent41(t, filepath.Join(p.r.Dir, "handover.json"))
				entries, e := os.ReadDir(p.folder)
				must41(t, e)
				if len(entries) != 0 {
					t.Fatal("failed join reached archive")
				}
				if kind == "occupied join name" {
					if string(read41(t, filepath.Join(p.r.Dir, joined41))) != "a foreign join" {
						t.Fatal("foreign join changed")
					}
					must41(t, os.Remove(filepath.Join(p.r.Dir, joined41)))
				}
				for n := 1; n <= 2; n++ {
					if kind == "all unreadable" {
						if string(read41(t, piece41(p.r, n))) != "unreadable" {
							t.Fatal("bad piece disappeared")
						}
						write41(t, piece41(p.r, n), p.whole[n-1])
					} else if !bytes.Equal(read41(t, piece41(p.r, n)), p.whole[n-1]) {
						t.Fatal("undelivered piece changed")
					}
				}
				fail = false
				if retry == "person" {
					must41(t, c.AskRetry())
					if !saved41(t, p.r).Core.Meta.RetryPending {
						t.Fatal("retry request was not kept")
					}
				} else {
					c = load41(t, p, opts)
				}
				must41(t, c.Run(p.folder))
				delivered41(t, p, c, joinedBytes41(p, 1, 2))
				keptPieces41(t, p, 2)
				if joins != 2 {
					t.Fatalf("got %d join attempts", joins)
				}
			})
		}
	}
}

func TestPiecesCallerThreeInterruptionsAndRetry(t *testing.T) {
	for _, retry := range []string{"person", "launch"} {
		t.Run(retry, func(t *testing.T) {
			p := new41(t)
			joins, discards := 0, 0
			interrupt := true
			fault := options41{Boundary: func(point string) error {
				if point == "before-discard-join" {
					discards++
				}
				if point == "before-prepare-join" {
					joins++
				}
				if point == "after-prepare-join" && interrupt {
					return killed41
				}
				return nil
			}}
			c := start41(t, p, fault)
			put41(t, p, c, 2)
			must41(t, c.FinishCapture())
			for loss := 1; loss <= 3; loss++ {
				if e := c.Run(p.folder); !errors.Is(e, killed41) {
					t.Fatalf("interruption %d: %v", loss, e)
				}
				c = load41(t, p, fault)
				if c.Snapshot().Core.Meta.Interruptions != loss {
					t.Fatalf("count after launch %d: %+v", loss, c.Snapshot().Core.Meta)
				}
			}
			_ = c.Run(p.folder)
			if s := c.Snapshot(); s.Core.Meta.Phase != "JoinFailed" || s.Core.Meta.Error != "interruption limit" || s.Core.Meta.ErrorAt != p.r.Dir {
				t.Fatalf("third interruption: %+v", s.Core.Meta)
			}
			_ = c.Run(p.folder)
			_ = c.Run(p.folder)
			if joins != 3 || discards < 3 {
				t.Fatalf("join limit evaded or output not discarded: joins=%d discards=%d", joins, discards)
			}
			keptPieces41(t, p, 2)
			absent41(t, filepath.Join(p.folder, joined41))
			interrupt = false
			if retry == "person" {
				must41(t, c.AskRetry())
				if !saved41(t, p.r).Core.Meta.RetryPending {
					t.Fatal("retry not saved")
				}
			} else {
				c = load41(t, p, options41{})
			}
			must41(t, c.Run(p.folder))
			delivered41(t, p, c, joinedBytes41(p, 1, 2))
			if c.Snapshot().Core.Meta.Interruptions != 3 {
				t.Fatal("successful retry reset cumulative interruptions")
			}
		})
	}
}

func TestPiecesCallerDeliveryOutcomes(t *testing.T) {
	for _, retry := range []string{"person", "launch"} {
		t.Run("failed/"+retry, func(t *testing.T) {
			p := new41(t)
			calls := 0
			o := options41{Boundary: func(point string) error {
				if point == "before-handover" {
					calls++
				}
				return nil
			}}
			c := start41(t, p, o)
			put41(t, p, c, 2)
			must41(t, c.FinishCapture())
			conflict := filepath.Join(p.folder, joined41)
			write41(t, conflict, []byte("someone else's recording"))
			if c.Run(p.folder) == nil {
				t.Fatal("delivery conflict returned no error")
			}
			s := c.Snapshot()
			if s.Core.Meta.Phase != "HandoverFailed" || s.Stopped || s.Detail == "" {
				t.Fatalf("conflict not an explicit failure: %+v %q", s.Core.Meta, s.Detail)
			}
			_ = c.Run(p.folder)
			_ = c.Run(p.folder)
			if calls != 1 {
				t.Fatalf("failed hand-over retried on Run: %d attempts", calls)
			}
			if string(read41(t, conflict)) != "someone else's recording" {
				t.Fatal("conflicting file changed")
			}
			keptPieces41(t, p, 2)
			must41(t, os.Remove(conflict))
			other := t.TempDir()
			_ = c.Run(p.folder)
			_ = c.Run(other)
			for _, folder := range []string{p.folder, other} {
				entries, e := os.ReadDir(folder)
				must41(t, e)
				if len(entries) != 0 {
					t.Fatalf("failed hand-over wrote to %s without a retry: %v", folder, entries)
				}
			}
			if c.Snapshot().Core.Meta.Phase != "HandoverFailed" {
				t.Fatal("removing the conflict retried the hand-over without authorization")
			}
			if calls != 1 {
				t.Fatalf("failed hand-over retried after its conflict went away: %d attempts", calls)
			}
			if retry == "person" {
				must41(t, c.AskRetry())
				if !saved41(t, p.r).Core.Meta.RetryPending {
					t.Fatal("handover retry not persisted")
				}
			} else {
				c = load41(t, p, o)
			}
			must41(t, c.Run(p.folder))
			delivered41(t, p, c, joinedBytes41(p, 1, 2))
			if calls != 2 {
				t.Fatalf("got %d hand-over attempts", calls)
			}
		})
	}
	t.Run("stopped keeps folder", func(t *testing.T) {
		p := new41(t)
		c := start41(t, p, options41{})
		put41(t, p, c, 2)
		must41(t, c.FinishCapture())
		// A nonempty directory at the hidden copy is an unresolved I/O error,
		// neither FolderFull nor an explicit delivery failure.
		hidden := filepath.Join(p.folder, "."+joined41)
		must41(t, os.Mkdir(hidden, 0700))
		write41(t, filepath.Join(hidden, "blocker"), []byte("leave alone"))
		if c.Run(p.folder) == nil {
			t.Fatal("blocked disk operation returned no error")
		}
		s := c.Snapshot()
		if s.Core.Meta.Phase != "Handover" || !s.Stopped || s.Detail == "" {
			t.Fatalf("stopped operation reported as failure: %+v", s.Core.Meta)
		}
		c = load41(t, p, options41{})
		if c.Snapshot().Detail == "" || !c.Snapshot().Stopped {
			t.Fatal("restart lost stopped error")
		}
		other := t.TempDir()
		if c.Run(other) == nil {
			t.Fatal("unresolved request abandoned its folder")
		}
		entries, e := os.ReadDir(other)
		must41(t, e)
		if len(entries) != 0 {
			t.Fatal("stopped operation wrote to new folder")
		}
		if string(read41(t, filepath.Join(hidden, "blocker"))) != "leave alone" {
			t.Fatal("blocker changed")
		}
		must41(t, os.Remove(filepath.Join(hidden, "blocker")))
		must41(t, os.Remove(hidden))
		must41(t, c.Run(other))
		delivered41(t, p, c, joinedBytes41(p, 1, 2))
		keptPieces41(t, p, 2)
	})
}

func TestPiecesCallerPreservesDeliveryErrStuck(t *testing.T) {
	p := new41(t)
	hit := false
	c := start41(t, p, options41{Boundary: func(point string) error {
		if point == "before-handover" {
			hit = true
			return killed41
		}
		return nil
	}})
	put41(t, p, c, 1)
	must41(t, c.FinishCapture())
	if c.Run(p.folder) == nil || !hit {
		t.Fatal("handover did not stop")
	}
	// Build the real v0.1.0 hand-over's outstanding Publish request, representing
	// a copy removed before naming. No delivery implementation/fault hook changes.
	h, ok := handover.New(joined41, 3)
	if !ok {
		t.Fatal("new handover")
	}
	h, ok = h.Start(true)
	if !ok {
		t.Fatal("start handover")
	}
	for _, reply := range []handover.Reply{handover.Absent, handover.OK, handover.Same} {
		h, ok = h.Issue(true)
		if !ok {
			t.Fatal("issue handover")
		}
		h, ok = h.Consume(true, h.Record.Intent, true, reply)
		if !ok {
			t.Fatal("reply handover")
		}
	}
	h, ok = h.Issue(true)
	if !ok || h.Record.Intent.Kind != handover.Rename {
		t.Fatal("did not seed publish request")
	}
	record := map[string]any{"version": 1, "core": h, "folder": p.folder}
	b, e := json.Marshal(record)
	must41(t, e)
	write41(t, filepath.Join(p.r.Dir, "handover.json"), b)
	c = load41(t, p, options41{})
	for _, folder := range []string{p.folder, t.TempDir()} {
		e = c.Run(folder)
		if !errors.Is(e, delivery.ErrStuck) || c.Snapshot().Core.Meta.Phase != "Handover" || !c.Snapshot().Stopped {
			t.Fatalf("lost ErrStuck: %v %+v", e, c.Snapshot().Core.Meta)
		}
		absent41(t, filepath.Join(folder, joined41))
		keptPieces41(t, p, 1)
	}
}

func handoverTime41(t *testing.T, p *rig41) time.Time {
	t.Helper()
	var d struct {
		HandedOver time.Time `json:"handedOver"`
	}
	must41(t, json.Unmarshal(read41(t, filepath.Join(p.r.Dir, "handover.json")), &d))
	return d.HandedOver
}
func TestPiecesCallerRetentionUsesDeliveryOrigin(t *testing.T) {
	for _, delay := range []time.Duration{24 * time.Hour, 96 * time.Hour} {
		t.Run(delay.String(), func(t *testing.T) {
			p := new41(t)
			hit := false
			c := start41(t, p, options41{
				Now: func() time.Time {
					// Let completion occur an hour after the run began, as with a slow copy.
					if p.clock.Equal(epoch41) {
						if _, e := os.Lstat(filepath.Join(p.folder, joined41)); e == nil {
							p.clock = epoch41.Add(time.Hour)
						}
					}
					return p.clock
				},
				Boundary: func(point string) error {
					if point == "after-handover" {
						hit = true
						return killed41
					}
					return nil
				},
			})
			put41(t, p, c, 2)
			must41(t, c.FinishCapture())
			if c.Run(p.folder) == nil || !hit {
				t.Fatal("no interruption after delivery")
			}
			origin := handoverTime41(t, p)
			if !origin.Equal(epoch41.Add(time.Hour)) {
				t.Fatalf("delivery origin %s", origin)
			}
			if saved41(t, p.r).Core.Meta.HandedOver {
				t.Fatal("test did not interrupt before pieces success report")
			}
			keptPieces41(t, p, 2)
			p.clock = origin.Add(delay)
			c = load41(t, p, options41{})
			must41(t, c.Run(p.folder))
			delivered41(t, p, c, joinedBytes41(p, 1, 2))
			if !handoverTime41(t, p).Equal(origin) {
				t.Fatal("delayed report reset retention origin")
			}
			if delay > 72*time.Hour {
				if c.Snapshot().Core.Meta.Phase != "Done" {
					t.Fatal("delayed success report restarted the three days")
				}
				absent41(t, piece41(p.r, 1))
				absent41(t, piece41(p.r, 2))
				return
			}
			for _, at := range []time.Time{origin.Add(-time.Hour), epoch41.Add(72 * time.Hour), origin.Add(72*time.Hour - time.Nanosecond)} {
				p.clock = at
				must41(t, c.Run(p.folder))
				keptPieces41(t, p, 2)
				if c.Snapshot().Core.Meta.RetentionElapsed {
					t.Fatalf("retention elapsed early at %s", at)
				}
			}
			p.clock = origin.Add(72 * time.Hour)
			must41(t, c.Run(p.folder))
			if c.Snapshot().Core.Meta.Phase != "Done" {
				t.Fatal("exactly 72 hours did not remove pieces")
			}
			absent41(t, piece41(p.r, 1))
			absent41(t, piece41(p.r, 2))
			delivered41(t, p, c, joinedBytes41(p, 1, 2))
			// The caller may drive delivery cleanup, but must leave its format intact.
			d, ok, e := delivery.Load(p.r.Dir)
			must41(t, e)
			if !ok {
				t.Fatal("delivery record disappeared")
			}
			report := d.Run(p.folder, func() time.Time { return p.clock })
			if !report.Delivered || !d.Done() {
				t.Fatalf("delivery no longer owns joined-copy cleanup: %+v", report)
			}
			absent41(t, filepath.Join(p.r.Dir, joined41))
		})
	}
}

func TestPiecesCallerUnknownRetentionTimeKeepsPieces(t *testing.T) {
	p := new41(t)
	c := start41(t, p, options41{})
	put41(t, p, c, 2)
	must41(t, c.FinishCapture())
	must41(t, c.Run(p.folder))
	// Simulate an older delivered record with no durable timestamp. Delivery's
	// existing conservative fallback is allowed, but never early piece deletion.
	var d map[string]json.RawMessage
	must41(t, json.Unmarshal(read41(t, filepath.Join(p.r.Dir, "handover.json")), &d))
	delete(d, "handedOver")
	b, e := json.Marshal(d)
	must41(t, e)
	write41(t, filepath.Join(p.r.Dir, "handover.json"), b)
	p.clock = epoch41.Add(30 * 24 * time.Hour)
	c = load41(t, p, options41{})
	must41(t, c.Run(p.folder))
	keptPieces41(t, p, 2)
	if c.Snapshot().Core.Meta.RetentionElapsed {
		t.Fatal("unknown timestamp authorized removal")
	}
}

func TestPiecesCallerRemovalFailureAndInterruptions(t *testing.T) {
	for _, cut := range []string{"before-remove-piece", "after-remove-piece", "remove failure"} {
		t.Run(cut, func(t *testing.T) {
			p := new41(t)
			armed, hit := false, false
			why := errors.New("piece removal refused")
			c := start41(t, p, options41{
				Boundary: func(point string) error {
					if armed && point == cut && !hit {
						hit = true
						return killed41
					}
					return nil
				},
				RemovePiece: func(path string) error {
					if armed && cut == "remove failure" && path == piece41(p.r, 2) && !hit {
						hit = true
						return why
					}
					return os.Remove(path)
				},
			})
			put41(t, p, c, 2)
			must41(t, c.FinishCapture())
			must41(t, c.Run(p.folder))
			armed = true
			p.clock = epoch41.Add(72 * time.Hour)
			if c.Run(p.folder) == nil || !hit {
				t.Fatal("removal did not stop")
			}
			d := saved41(t, p.r)
			if d.Core.Meta.Phase != "Remove" || !d.Core.Meta.RetentionElapsed || !d.Core.Meta.HandedOver {
				t.Fatalf("removal completed prematurely: %+v", d.Core.Meta)
			}
			if cut == "remove failure" && !strings.Contains(d.Detail, why.Error()) {
				t.Fatal("failed deletion reason not saved")
			}
			c = load41(t, p, options41{})
			// Even if one requested name is already absent, the remainder is removed.
			must41(t, c.Run(p.folder))
			if c.Snapshot().Core.Meta.Phase != "Done" {
				t.Fatal("removal did not resume")
			}
			for n := 1; n <= 2; n++ {
				absent41(t, piece41(p.r, n))
				if c.Snapshot().Core.Pieces[n-1].Known {
					t.Fatal("removed piece still known")
				}
			}
			delivered41(t, p, c, joinedBytes41(p, 1, 2))
		})
	}
}

func TestPiecesCallerDiscardInterruptions(t *testing.T) {
	for _, effect := range []string{"discard-piece", "discard-join"} {
		for _, edge := range []string{"before-", "after-"} {
			t.Run(edge+effect, func(t *testing.T) {
				p := new41(t)
				killAt := "after-write-piece"
				if effect == "discard-join" {
					killAt = "after-prepare-join"
				}
				armed := false
				c := start41(t, p, options41{Boundary: func(point string) error {
					if armed && point == killAt {
						return killed41
					}
					return nil
				}})
				put41(t, p, c, 1)
				armed = true
				if effect == "discard-piece" {
					if c.PutPiece(p.whole[1][len(p.opening):]) == nil {
						t.Fatal("no write interruption")
					}
				} else {
					must41(t, c.FinishCapture())
					if c.Run(p.folder) == nil {
						t.Fatal("no join interruption")
					}
				}
				hit := false
				c = load41(t, p, options41{Boundary: func(point string) error {
					if point == edge+effect {
						hit = true
						return killed41
					}
					return nil
				}})
				if c.Run(p.folder) == nil || !hit {
					t.Fatal("no discard interruption")
				}
				keptPieces41(t, p, 1)
				c = load41(t, p, options41{})
				must41(t, c.Run(p.folder))
				if c.Snapshot().Core.Meta.Capture != "final" {
					must41(t, c.FinishCapture())
					must41(t, c.Run(p.folder))
				}
				delivered41(t, p, c, joinedBytes41(p, 1))
				keptPieces41(t, p, 1)
			})
		}
	}
}

func TestPiecesCallerRecordingsAreIndependent(t *testing.T) {
	for _, point := range []string{"before-prepare-join", "before-handover"} {
		t.Run(point, func(t *testing.T) {
			p, q := new41(t), new41(t)
			entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var once sync.Once
			unlock := func() { once.Do(func() { close(release) }) }
			defer unlock()
			blocked := false
			c := start41(t, p, options41{Boundary: func(at string) error {
				if at == point && !blocked {
					blocked = true
					close(entered)
					<-release
				}
				return nil
			}})
			other := start41(t, q, options41{})
			put41(t, p, c, 1)
			must41(t, c.FinishCapture())
			go func() { done <- c.Run(p.folder) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("join/delivery never entered")
			}
			written := make(chan error, 1)
			go func() { written <- other.PutPiece(q.whole[0][len(q.opening):]) }()
			select {
			case e := <-written:
				must41(t, e)
			case <-time.After(5 * time.Second):
				t.Fatal("another recording's write waited on join/delivery")
			}
			unlock()
			select {
			case e := <-done:
				must41(t, e)
			case <-time.After(5 * time.Second):
				t.Fatal("blocked run did not finish")
			}
			delivered41(t, p, c, joinedBytes41(p, 1))
			keptPieces41(t, q, 1)
		})
	}
}

func TestPiecesCallerExplicitLoading(t *testing.T) {
	t.Run("legacy recording", func(t *testing.T) {
		p := new41(t)
		must41(t, p.r.PutPiece(1, p.whole[0][len(p.opening):]))
		if _, e := construct41(t, p.r, "LoadPieces", "", "", p.opts(options41{})); e == nil {
			t.Fatal("load adopted a legacy recording without pieces.json")
		}
		absent41(t, filepath.Join(p.r.Dir, "pieces.json"))
		if !bytes.Equal(read41(t, piece41(p.r, 1)), p.whole[0]) {
			t.Fatal("load changed the legacy piece")
		}
	})
	t.Run("unreadable record", func(t *testing.T) {
		p := new41(t)
		_ = start41(t, p, options41{})
		path := filepath.Join(p.r.Dir, "pieces.json")
		unreadable := []byte("not a pieces record\n")
		write41(t, path, unreadable)
		if _, e := construct41(t, p.r, "LoadPieces", "", "", p.opts(options41{})); e == nil {
			t.Fatal("load accepted an unreadable pieces record")
		}
		if !bytes.Equal(read41(t, path), unreadable) {
			t.Fatal("load replaced the unreadable pieces record")
		}
	})
}

func TestPiecesCallerRefusedPublicationIsNotNamed(t *testing.T) {
	t.Run("piece", func(t *testing.T) {
		p := new41(t)
		armed, hit := false, false
		conflict := piece41(p.r, 2)
		foreign := []byte("someone else's piece")
		c := start41(t, p, options41{Boundary: func(point string) error {
			if armed && !hit && point == "before-publish-piece" {
				hit = true
				write41(t, conflict, foreign)
			}
			return nil
		}})
		put41(t, p, c, 1)
		armed = true
		if c.PutPiece(p.whole[1][len(p.opening):]) == nil {
			t.Fatal("refused piece publication returned no error")
		}
		if !hit {
			t.Fatal("piece publication never reached the conflict")
		}
		s := c.Snapshot()
		if s.Core.Pieces[1].Known || !s.Core.Meta.CaptureFault {
			t.Fatalf("refused piece publication was reported as named: %+v", s.Core.Meta)
		}
		if !bytes.Equal(read41(t, conflict), foreign) {
			t.Fatal("piece publication changed a conflicting file")
		}
	})
	t.Run("join", func(t *testing.T) {
		p := new41(t)
		hit := false
		conflict := filepath.Join(p.r.Dir, joined41)
		foreign := []byte("someone else's joined recording")
		c := start41(t, p, options41{Boundary: func(point string) error {
			if !hit && point == "before-publish-join" {
				hit = true
				write41(t, conflict, foreign)
			}
			return nil
		}})
		put41(t, p, c, 2)
		must41(t, c.FinishCapture())
		if c.Run(p.folder) == nil {
			t.Fatal("refused join publication returned no error")
		}
		if !hit {
			t.Fatal("join publication never reached the conflict")
		}
		if c.Snapshot().Core.Meta.Phase != "JoinFailed" {
			t.Fatal("refused join publication was not reported as a failed join")
		}
		entries, e := os.ReadDir(p.folder)
		must41(t, e)
		if len(entries) != 0 {
			t.Fatalf("refused join publication reached the archive: %v", entries)
		}
		if !bytes.Equal(read41(t, conflict), foreign) {
			t.Fatal("join publication changed a conflicting file")
		}
		must41(t, os.Remove(conflict))
		must41(t, c.AskRetry())
		must41(t, c.Run(p.folder))
		delivered41(t, p, c, joinedBytes41(p, 1, 2))
	})
}
