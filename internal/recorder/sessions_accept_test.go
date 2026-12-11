package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/mp4"
	"github.com/gitdek/onair/internal/spool"
)

// Driver contract, independent of App's existing event/menu wiring:
//
// (*App).OpenSessions(opts SessionOptions) (*SessionDriver, error) reads
// all session/pieces/delivery records before effects, restores offline, Launches
// and saves the session, reconciles each pieces handle once, and schedules work.
// It uses App's spool directory as its root; this constructor does not switch
// App's current recording path or mutate its existing recording state.
// Old capture must be dead before opening a fresh driver over these files.
// No alternative state machine decides session outcomes or schedules finishes.
//
// SessionOptions fields (nil means the ordinary implementation where applicable):
// Now func() time.Time; Folder func() string;
// Capture func(SessionToken, int, Config); Preflight func(SessionToken, Config);
// Display func(SessionNotice) error; Quit func(); Legacy func(string) error;
// Pieces func(id int, dir string) spool.PiecesOptions;
// Finish func(id int, run func() error) error; Boundary func(string) error.
// Capture receives session.StartMode or StopMode, never a new Edge method.
// SessionToken has ID int, Launch uint64, Attempt int and identifies one launch
// and core capture attempt, not merely a numeric recording ID. Preflight is an
// optional asynchronous adapter; Ready reports its completion. Without it the
// driver invokes capture directly. Finish wraps the real pieces Run operation
// on its worker; tests use it only to hold work, never to manufacture success.
// Legacy receives a supplied legacy directory once per launch, with no invented
// session record; nil leaves legacy media untouched for the integration caller.
//
// Methods: Start(Config) (int,error), Stop(id int, reason string) error,
// Ready(SessionToken,error) error, Report(SessionToken,Event,string) error,
// Segment(SessionToken,bool,[]byte) error, Quit() error, Retry(dir string) error,
// Maintain() error, Wait(context.Context) error, Snapshot() SessionSnapshot.
// Start returns a positive accepted ID, zero and an explanatory error on refusal.
// ID zero in Stop is a person/Quit stop; a positive ID retains the exact automatic
// reason. Report maps Started, Finished and Failed to the current core request.
// Segment accepts the opening or a media fragment only for the owned capture.
// Wrong/stale/duplicate reports do nothing (they may return an error).
// Wait waits for currently eligible background work, not a pending capture or
// preflight answer, and never retries a dormant failure. Ordinary finish failures
// are completed Kept results; persistence/boundary/display errors return errors.
// Snapshot is detached and exposes Core session.Session, NextID int,
// Directories map[int]string, Selections map[int]Config, Reasons map[int]string,
// Ends map[int]SessionNotice, with both core arrays restored to 65,536 slots.
// Control/capture methods and snapshots remain usable while a finish is blocked.
// Callbacks run outside the session mutex; read-only Snapshot reentry is allowed.
// Control methods dispatch their newly eligible capture/preflight requests before
// returning; finishing and media scans run on separate workers.
//
// SessionNotice has ID int, Kind string, Result session.Result, Text,Path string,
// Gaps map[int]int (omitted piece number -> saved milliseconds). Kind "end" is
// a session end; "hand-over" is later successful retry of a kept recording;
// "refused" and "automatic-stop" are ephemeral core menu effects. Other status
// notices are allowed. Display nil return means actually shown; only then may
// MenuSaid be persisted. A failed display halts dispatch until a fresh open.
// Pending end Result/Text/Path/Gaps must be replayed verbatim, not re-rendered.
//
// session.json version 2 is compact JSON with capacity:65536, retryLimit:3,
// nextID, records (map of nonabsent ID -> session.Record), queue (active FIFO),
// directories, selections, reasons, ends, and any further necessary caller data.
// Acknowledgement removes unneeded per-session metadata but keeps nextID; a
// nextID of 65537 is exhausted. Restore validates bounds before calling cores.
// Directory/join names are stable and unique even at the same clock instant.
//
// Boundary exposes session/before-save, session/save-written, session/save-flushed,
// session/save-renamed, session/after-save (same meanings as PiecesOptions),
// forwards EVERY pieces boundary as "pieces/<ID>/<point>", and exposes before-
// and after- preflight, capture-start, capture-stop, finish, display and quit.
// after-display is before MenuSaid; after-finish is before FinishReported.
// A boundary error halts this driver, including forwarded pieces faults, with no
// later effect or manufactured failure result. A fresh open recovers old/new
// whole state. Ordinary media I/O errors instead follow the cores' error paths.
// When both records change, the session is durable first, then pieces, before
// their effect; no I/O that scans/copies media runs under the control mutex.

var cut45 = errors.New("simulated process interruption")
var epoch45 = time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

type token45 struct {
	ID      int
	Launch  uint64
	Attempt int
}
type notice45 struct {
	ID         int
	Kind       string
	Result     session.Result
	Text, Path string
	Gaps       map[int]int
}
type options45 struct {
	Now       func() time.Time
	Folder    func() string
	Capture   func(token45, int, Config)
	Preflight func(token45, Config)
	Display   func(notice45) error
	Quit      func()
	Legacy    func(string) error
	Pieces    func(int, string) spool.PiecesOptions
	Finish    func(int, func() error) error
	Boundary  func(string) error
	FreeSpace func(string) (int64, error)
}
type snapshot45 struct {
	Core        session.Session
	NextID      int
	Directories map[int]string
	Selections  map[int]Config
	Reasons     map[int]string
	Ends        map[int]notice45
}
type driver45 struct {
	t     *testing.T
	value reflect.Value
}

// Runtime lookup follows pieces_caller_accept_test.go: absence is a completed
// assertion failure, so the captured vet/build checks can run on the base.
// These adapters translate values only. All behavior, disk work, scheduling,
// persistence and results come from production methods.
func adapt45(t *testing.T, from reflect.Value, to reflect.Type) reflect.Value {
	t.Helper()
	if from.Type().AssignableTo(to) {
		return from
	}
	switch to.Kind() {
	case reflect.Struct:
		if from.Kind() != reflect.Struct {
			t.Fatalf("expected struct %v, got %v", to, from.Type())
		}
		out := reflect.New(to).Elem()
		for i := 0; i < to.NumField(); i++ {
			name := to.Field(i).Name
			field := from.FieldByName(name)
			if !field.IsValid() {
				t.Fatalf("API field %s is missing from %v", name, from.Type())
			}
			out.Field(i).Set(adapt45(t, field, to.Field(i).Type))
		}
		return out
	case reflect.Func:
		if from.Kind() != reflect.Func || from.Type().NumIn() != to.NumIn() || from.Type().NumOut() != to.NumOut() {
			t.Fatalf("wrong callback signature: %v, want %v", from.Type(), to)
		}
		if from.IsNil() {
			return reflect.Zero(to)
		}
		return reflect.MakeFunc(to, func(in []reflect.Value) []reflect.Value {
			args := make([]reflect.Value, len(in))
			for i := range in {
				args[i] = adapt45(t, in[i], from.Type().In(i))
			}
			values := from.Call(args)
			for i := range values {
				values[i] = adapt45(t, values[i], to.Out(i))
			}
			return values
		})
	case reflect.Map:
		if from.Kind() != reflect.Map {
			t.Fatalf("wrong map type: %v", from.Type())
		}
		if from.IsNil() {
			return reflect.Zero(to)
		}
		out := reflect.MakeMap(to)
		it := from.MapRange()
		for it.Next() {
			out.SetMapIndex(adapt45(t, it.Key(), to.Key()), adapt45(t, it.Value(), to.Elem()))
		}
		return out
	}
	t.Fatalf("API type %v cannot be used as %v", from.Type(), to)
	return reflect.Value{}
}

func openSessions45(t *testing.T, root string, opts options45) (*driver45, error) {
	t.Helper()
	if opts.FreeSpace == nil {
		opts.FreeSpace = ampleSpace
	}
	host := New(nil, Config{}, root, "", "", nil)
	// This finish-only host reports no available displays. Its interrupted
	// recordings cannot continue; relaunch tests supply the original displays.
	method := reflect.ValueOf(host).MethodByName("OpenSessions")
	if !method.IsValid() {
		t.Fatal("App.OpenSessions is missing: the session core has no durable orchestration driver")
	}
	if method.Type().NumIn() != 1 || method.Type().NumOut() != 2 || method.Type().In(0).Kind() != reflect.Struct {
		t.Fatal("App.OpenSessions must accept SessionOptions and return (*SessionDriver, error)")
	}
	out := method.Call([]reflect.Value{adapt45(t, reflect.ValueOf(opts), method.Type().In(0))})
	var d *driver45
	if !out[0].IsNil() {
		d = &driver45{t: t, value: out[0]}
	}
	var err error
	if !out[1].IsNil() {
		err = out[1].Interface().(error)
	}
	if d == nil && err == nil {
		t.Fatal("OpenSessions returned neither a driver nor an error")
	}
	return d, err
}
func (d *driver45) call(name string, args ...any) []reflect.Value {
	d.t.Helper()
	method := d.value.MethodByName(name)
	if !method.IsValid() {
		d.t.Fatalf("SessionDriver.%s is missing", name)
	}
	if method.Type().NumIn() != len(args) {
		d.t.Fatalf("SessionDriver.%s has the wrong arguments", name)
	}
	in := make([]reflect.Value, len(args))
	for i, arg := range args {
		if arg == nil {
			in[i] = reflect.Zero(method.Type().In(i))
		} else {
			in[i] = adapt45(d.t, reflect.ValueOf(arg), method.Type().In(i))
		}
	}
	return method.Call(in)
}
func (d *driver45) err(name string, args ...any) error {
	d.t.Helper()
	out := d.call(name, args...)
	if len(out) != 1 {
		d.t.Fatalf("SessionDriver.%s must return error", name)
	}
	if out[0].IsNil() {
		return nil
	}
	return out[0].Interface().(error)
}
func (d *driver45) Start(c Config) (int, error) {
	d.t.Helper()
	out := d.call("Start", c)
	if len(out) != 2 {
		d.t.Fatal("Start must return (int, error)")
	}
	var err error
	if !out[1].IsNil() {
		err = out[1].Interface().(error)
	}
	return int(out[0].Int()), err
}
func (d *driver45) Stop(id int, why string) error        { return d.err("Stop", id, why) }
func (d *driver45) Ready(token token45, err error) error { return d.err("Ready", token, err) }
func (d *driver45) Report(token token45, event Event, text string) error {
	return d.err("Report", token, event, text)
}
func (d *driver45) Segment(token token45, opening bool, b []byte) error {
	return d.err("Segment", token, opening, b)
}
func (d *driver45) Quit() error                    { return d.err("Quit") }
func (d *driver45) Retry(dir string) error         { return d.err("Retry", dir) }
func (d *driver45) Maintain() error                { return d.err("Maintain") }
func (d *driver45) Wait(ctx context.Context) error { return d.err("Wait", ctx) }
func (d *driver45) Snapshot() snapshot45 {
	d.t.Helper()
	out := d.call("Snapshot")
	if len(out) != 1 {
		d.t.Fatal("Snapshot must return one value")
	}
	// Identical native slice/map types pass through unchanged in adapt45. The
	// production Snapshot, not this adapter, must detach Core and Directories.
	return adapt45(d.t, out[0], reflect.TypeOf(snapshot45{})).Interface().(snapshot45)
}

type disk45 struct {
	Version        int                    `json:"version"`
	Launch         uint64                 `json:"launch"`
	CaptureIntents map[int]CaptureIntent  `json:"captureIntents"`
	Contexts       map[int]string         `json:"contexts,omitempty"`
	Imports        map[int]string         `json:"imports,omitempty"`
	Creating       map[int]bool           `json:"creating,omitempty"`
	Capacity       int                    `json:"capacity"`
	RetryLimit     int                    `json:"retryLimit"`
	NextID         int                    `json:"nextID"`
	Records        map[int]session.Record `json:"records"`
	Queue          []int                  `json:"queue"`
	Directories    map[int]string         `json:"directories"`
	Selections     map[int]Config         `json:"selections"`
	Reasons        map[int]string         `json:"reasons"`
	Ends           map[int]notice45       `json:"ends"`
}

type pieceDisk45 struct {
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

type capture45 struct {
	Token  token45
	Mode   int
	Config Config
}

// Like recorder_test.go's fakeEdge, this fake records requests and lets the test
// report capture separately. It never joins, delivers, or decides a session end.
type rig45 struct {
	t       *testing.T
	root    string
	folder  string
	clock   time.Time
	d       *driver45
	mu      sync.Mutex
	capture []capture45
	pre     []capture45
	notices []notice45
	quits   int
	opts    options45
}

func new45(t *testing.T) *rig45 {
	t.Helper()
	p := &rig45{t: t, root: filepath.Join(t.TempDir(), "spool"), folder: t.TempDir(), clock: epoch45}
	p.opts = options45{
		Now:    func() time.Time { p.mu.Lock(); defer p.mu.Unlock(); return p.clock },
		Folder: func() string { return p.folder },
		Capture: func(token token45, mode int, c Config) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.capture = append(p.capture, capture45{token, mode, c})
		},
		Display: func(n notice45) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.notices = append(p.notices, n)
			return nil
		},
		Quit: func() { p.mu.Lock(); p.quits++; p.mu.Unlock() },
	}
	return p
}

func must45(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func read45(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must45(t, err)
	return b
}
func write45(t *testing.T, path string, b []byte) {
	t.Helper()
	must45(t, os.WriteFile(path, b, 0o600))
}
func json45(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	must45(t, err)
	write45(t, path, b)
}
func saved45(t *testing.T, root string) disk45 {
	t.Helper()
	var k disk45
	must45(t, json.Unmarshal(read45(t, filepath.Join(root, "session.json")), &k))
	return k
}
func pieces45(t *testing.T, dir string) pieceDisk45 {
	t.Helper()
	var k pieceDisk45
	must45(t, json.Unmarshal(read45(t, filepath.Join(dir, "pieces.json")), &k))
	return k
}
func (p *rig45) open() {
	p.t.Helper()
	d, err := openSessions45(p.t, p.root, p.opts)
	must45(p.t, err)
	p.d = d
}
func wait45(d *driver45) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Wait(ctx)
}
func (p *rig45) wait() { p.t.Helper(); must45(p.t, wait45(p.d)) }
func (p *rig45) calls() []capture45 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]capture45(nil), p.capture...)
}
func (p *rig45) notes(kind string) []notice45 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []notice45
	for _, n := range p.notices {
		if n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}
func (p *rig45) token(id int) token45 {
	p.t.Helper()
	for _, c := range p.calls() {
		if c.Token.ID == id && c.Mode == session.StartMode {
			return c.Token
		}
	}
	p.t.Fatalf("no capture request for accepted recording %d", id)
	return token45{}
}
func (p *rig45) start() (int, token45, string) {
	p.t.Helper()
	id, err := p.d.Start(Config{Rows: 1080, FPS: 15, PieceSeconds: 4, Target: Target{Display: "display-B"}})
	must45(p.t, err)
	p.wait()
	dir := p.d.Snapshot().Directories[id]
	if dir == "" {
		p.t.Fatal("accepted session has no directory")
	}
	return id, p.token(id), dir
}
func (p *rig45) live(n int) (int, token45, string) {
	p.t.Helper()
	id, token, dir := p.start()
	must45(p.t, p.d.Report(token, Started, ""))
	opening, _ := media45(0, 1000, "one")
	must45(p.t, p.d.Segment(token, true, opening))
	for i := 1; i <= n; i++ {
		_, media := media45(uint32((i-1)*1000), uint32(i*1000), strconv.Itoa(i))
		must45(p.t, p.d.Segment(token, false, media))
	}
	return id, token, dir
}
func (p *rig45) end(token token45) {
	p.t.Helper()
	must45(p.t, p.d.Stop(0, ""))
	must45(p.t, p.d.Report(token, Finished, ""))
	p.wait()
}
func (p *rig45) endNotice(id int) notice45 {
	p.t.Helper()
	var found []notice45
	for _, n := range p.notes("end") {
		if n.ID == id {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		p.t.Fatalf("session %d has %d end displays: %+v", id, len(found), found)
	}
	return found[0]
}
func (p *rig45) clearNotices()        { p.mu.Lock(); p.notices = nil; p.mu.Unlock() }
func (p *rig45) setTime(at time.Time) { p.mu.Lock(); p.clock = at; p.mu.Unlock() }

func word45(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
func atom45(kind string, parts ...[]byte) []byte {
	b := bytes.Join(parts, nil)
	return bytes.Join([][]byte{word45(uint32(8 + len(b))), []byte(kind), b}, nil)
}
func full45(flags uint32, parts ...[]byte) []byte {
	return bytes.Join(append([][]byte{word45(flags)}, parts...), nil)
}

// Valid synthetic boxes, the same shape used by the staging acceptance suite.
// Returned media excludes its opening, exactly as capture supplies it.
func media45(decode, duration uint32, payload string) (opening, media []byte) {
	tkhd := atom45("tkhd", full45(3, make([]byte, 8), word45(1), word45(0), word45(0), make([]byte, 60)))
	mdhd := atom45("mdhd", full45(0, make([]byte, 8), word45(1000), word45(0), word45(0)))
	hdlr := atom45("hdlr", full45(0, word45(0), []byte("vide"), make([]byte, 12), []byte("fixture\x00")))
	sample := make([]byte, 78)
	binary.BigEndian.PutUint16(sample[6:], 1)
	binary.BigEndian.PutUint16(sample[24:], 1920)
	binary.BigEndian.PutUint16(sample[26:], 1080)
	stsd := atom45("stsd", full45(0, word45(1), atom45("avc1", sample, atom45("avcC", []byte{1, 66, 0, 30, 255, 225, 0, 1, 103, 1, 0, 1, 104}))))
	track := atom45("trak", tkhd, atom45("mdia", mdhd, hdlr, atom45("minf", atom45("stbl", stsd))))
	trex := atom45("trex", full45(0, word45(1), word45(1), word45(0), word45(0), word45(0)))
	opening = bytes.Join([][]byte{atom45("ftyp", []byte("iso6"), word45(0), []byte("iso6mp41")), atom45("moov", atom45("mvhd", full45(0, make([]byte, 8), word45(1000), word45(0), make([]byte, 80))), track, atom45("mvex", trex))}, nil)
	moof := func(offset uint32) []byte {
		tfhd := atom45("tfhd", full45(0x020018, word45(1), word45(duration), word45(uint32(len(payload)))))
		tfdt := atom45("tfdt", full45(0x01000000, binary.BigEndian.AppendUint64(nil, uint64(decode))))
		trun := atom45("trun", full45(1, word45(1), word45(offset)))
		return atom45("moof", atom45("mfhd", full45(0, word45(1))), atom45("traf", tfhd, tfdt, trun))
	}
	media = bytes.Join([][]byte{moof(uint32(len(moof(0)) + 8)), atom45("mdat", []byte(payload))}, nil)
	return
}

func prompt45(t *testing.T, f func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		must45(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("control path waited for an earlier finish")
	}
}
func receive45(t *testing.T, c <-chan int) int {
	t.Helper()
	select {
	case id := <-c:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("finish was not dispatched")
		return 0
	}
}
func archive45(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	must45(t, err)
	var out []string
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), ".mp4") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestSessionsCaptureProgressAndFIFO(t *testing.T) {
	p := new45(t)
	entered, release := make(chan int, 3), make(chan struct{})
	reading := make(chan struct{})
	var readOnce sync.Once
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var finishMu sync.Mutex
	inFlight := 0
	p.opts.Finish = func(id int, run func() error) error {
		finishMu.Lock()
		inFlight++
		if inFlight > 1 {
			t.Errorf("finish %d began while another finish was still running", id)
		}
		finishMu.Unlock()
		defer func() { finishMu.Lock(); inFlight--; finishMu.Unlock() }()
		entered <- id
		return run()
	}
	p.opts.Pieces = func(id int, _ string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{OpenPiece: func(path string) (io.ReadCloser, error) {
			if id == 1 {
				readOnce.Do(func() { close(reading) })
				<-release
			}
			return os.Open(path)
		}}}
	}
	p.open()
	id1, tok1, dir1 := p.start()
	if id1 != 1 {
		t.Fatalf("first ID %d", id1)
	}
	refuse := func() {
		t.Helper()
		id, err := p.d.Start(Config{})
		if id != 0 || err == nil || err.Error() == "" {
			t.Fatalf("Start accepted while capture runs: %d %v", id, err)
		}
		if len(p.notes("refused")) == 0 {
			t.Fatal("refusal was not displayed")
		}
	}
	refuse()
	must45(t, p.d.Report(tok1, Started, ""))
	refuse()
	o, m := media45(0, 1000, "first")
	must45(t, p.d.Segment(tok1, true, o))
	must45(t, p.d.Segment(tok1, false, m))
	must45(t, p.d.Stop(0, ""))
	refuse()
	must45(t, p.d.Report(tok1, Finished, ""))
	if receive45(t, entered) != id1 {
		t.Fatal("wrong FIFO head")
	}
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("join never began reading media")
	}
	var id2 int
	prompt45(t, func() error {
		var err error
		id2, err = p.d.Start(Config{Target: Target{Window: true}, Microphone: true})
		return err
	})
	// Wait would wait for the blocked finish; capture dispatch itself must proceed.
	tok2 := p.token(id2)
	dir2 := p.d.Snapshot().Directories[id2]
	if id2 != 2 || dir1 == dir2 {
		t.Fatal("identity/directory reused during finishing")
	}
	prompt45(t, func() error { return p.d.Report(tok2, Started, "") })
	prompt45(t, func() error { return p.d.Segment(tok2, true, o) })
	prompt45(t, func() error { return p.d.Segment(tok2, false, m) })
	prompt45(t, func() error { return p.d.Stop(0, "") })
	prompt45(t, func() error { return p.d.Report(tok2, Finished, "") })
	if got := p.d.Snapshot().Core; got.Control.Count != 2 || !slices.Equal(got.Queue[:2], []int{1, 2}) {
		t.Fatalf("not the permanent-end FIFO: %+v", got.Control)
	}
	select {
	case id := <-entered:
		t.Fatalf("concurrent finish %d", id)
	case <-time.After(200 * time.Millisecond):
	}
	if k := pieces45(t, dir2); !k.Core.Pieces[0].Known {
		t.Fatal("new capture's piece did not reach disk")
	}
	unblock()
	p.wait()
	if receive45(t, entered) != 2 {
		t.Fatal("second recording did not follow first")
	}
	if p.endNotice(1).Result.Outcome != session.Handed || p.endNotice(2).Result.Outcome != session.Handed || len(archive45(t, p.folder)) != 2 {
		t.Fatal("FIFO did not deliver both recordings")
	}
	for _, c := range p.calls() {
		if c.Token.ID == 2 && c.Mode == session.StartMode && (!c.Config.Target.Window || !c.Config.Microphone) {
			t.Fatal("capture selection changed")
		}
	}
}

func TestSessionsStartupStopPreflightAndQuit(t *testing.T) {
	p := new45(t)
	p.open()
	_, tok, _ := p.start()
	must45(t, p.d.Stop(0, ""))
	if !saved45(t, p.root).Records[tok.ID].Stopped {
		t.Fatal("startup Stop was not saved")
	}
	if len(p.calls()) != 1 {
		t.Fatal("stopped capture before startup answered")
	}
	must45(t, p.d.Report(tok, Started, ""))
	if got := p.calls(); len(got) != 2 || got[1].Mode != session.StopMode {
		t.Fatalf("startup Stop not dispatched: %+v", got)
	}
	must45(t, p.d.Report(tok, Finished, ""))
	p.wait()
	if n := p.endNotice(tok.ID); !n.Result.Empty || n.Result.Why != session.StopCause {
		t.Fatalf("startup Stop end: %+v", n)
	}

	q := new45(t)
	q.opts.Preflight = func(token token45, c Config) {
		q.mu.Lock()
		q.pre = append(q.pre, capture45{Token: token, Config: c})
		q.mu.Unlock()
	}
	q.open()
	id, err := q.d.Start(Config{Microphone: true})
	must45(t, err)
	q.wait()
	q.mu.Lock()
	pending := append([]capture45(nil), q.pre...)
	q.mu.Unlock()
	if len(pending) != 1 {
		t.Fatal("missing preflight request")
	}
	must45(t, q.d.Stop(0, ""))
	q.wait()
	if len(q.calls()) != 0 {
		t.Fatal("cancelled preflight invoked capture before Ready")
	}
	if n := q.endNotice(id); !n.Result.Empty || n.Result.Outcome != session.Kept || n.Result.Code != session.NothingRecordedCode || n.Result.Why <= 0 || !strings.Contains(strings.ToLower(n.Text), "nothing") {
		t.Fatalf("cancelled accepted session did not end before Ready: %+v", n)
	}
	if next, err := q.d.Start(Config{}); err != nil || next != id+1 {
		t.Fatalf("Start after preflight Stop: %d %v", next, err)
	}
	_ = q.d.Ready(pending[0].Token, nil)
	q.wait()
	if len(q.calls()) != 0 {
		t.Fatal("cancelled preflight invoked capture")
	}
	if n := q.endNotice(id); !n.Result.Empty || n.Result.Outcome != session.Kept || n.Result.Code != session.NothingRecordedCode || n.Result.Why <= 0 || !strings.Contains(strings.ToLower(n.Text), "nothing") {
		t.Fatalf("cancelled accepted session has no truthful end: %+v", n)
	}
	t.Run("quit-during-preflight", func(t *testing.T) {
		p := new45(t)
		p.opts.Preflight = func(token45, Config) {}
		p.open()
		id, err := p.d.Start(Config{Microphone: true})
		must45(t, err)
		must45(t, p.d.Quit())
		p.wait()
		p.mu.Lock()
		quits := p.quits
		p.mu.Unlock()
		_ = p.endNotice(id)
		if len(p.notes("end")) != 1 || len(p.calls()) != 0 || quits != 1 {
			t.Fatal("Quit waited for Ready or invoked capture during preflight")
		}
	})

	t.Run("refused-preflight", func(t *testing.T) {
		p := new45(t)
		pending := make(chan token45, 1)
		p.opts.Preflight = func(token token45, _ Config) { pending <- token }
		p.open()
		id, err := p.d.Start(Config{Microphone: true})
		must45(t, err)
		var token token45
		select {
		case token = <-pending:
		case <-time.After(2 * time.Second):
			t.Fatal("preflight was not dispatched")
		}
		const why = "the picker was cancelled — exact refusal"
		_ = p.d.Ready(token, errors.New(why))
		p.wait()
		if len(p.calls()) != 0 {
			t.Fatal("refused preflight invoked capture")
		}
		if n := p.endNotice(id); !n.Result.Empty || n.Result.Outcome != session.Kept || n.Result.Code != session.NothingRecordedCode || n.Result.Why <= 0 || !strings.Contains(n.Text, why) || !strings.Contains(strings.ToLower(n.Text), "nothing") {
			t.Fatalf("refused preflight lost its empty end or reason: %+v", n)
		}
		if next, err := p.d.Start(Config{}); err != nil || next != id+1 {
			t.Fatalf("Start after refused preflight: %d %v", next, err)
		}
	})

	r := new45(t)
	entered, release := make(chan int, 2), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	r.opts.Finish = func(id int, run func() error) error {
		entered <- id
		if id == 1 {
			<-release
		}
		return run()
	}
	r.open()
	_, first, _ := r.live(1)
	must45(t, r.d.Stop(0, ""))
	must45(t, r.d.Report(first, Finished, ""))
	receive45(t, entered)
	var second int
	prompt45(t, func() error { var e error; second, e = r.d.Start(Config{}); return e })
	token := r.token(second)
	must45(t, r.d.Quit())
	if !saved45(t, r.root).Records[second].Stopped {
		t.Fatal("Quit did not save startup Stop")
	}
	must45(t, r.d.Report(token, Started, ""))
	must45(t, r.d.Report(token, Finished, ""))
	r.mu.Lock()
	quits := r.quits
	r.mu.Unlock()
	if quits != 0 {
		t.Fatal("Quit overtook finishing")
	}
	unblock()
	r.wait()
	r.mu.Lock()
	quits = r.quits
	r.mu.Unlock()
	if quits != 1 || len(r.notes("end")) != 2 || r.endNotice(second).Result.Outcome != session.Kept {
		t.Fatal("Quit did not drain Handed and Kept ends")
	}

	s := new45(t)
	s.open()
	failedID, failedToken, _ := s.live(1)
	must45(t, os.Remove(s.folder))
	must45(t, s.d.Quit())
	if calls := s.calls(); len(calls) == 0 || calls[len(calls)-1].Mode != session.StopMode || calls[len(calls)-1].Token != failedToken {
		t.Fatalf("Quit did not dispatch Stop for its live capture: %+v", calls)
	}
	must45(t, s.d.Report(failedToken, Finished, ""))
	s.wait()
	s.mu.Lock()
	failedQuits := s.quits
	s.mu.Unlock()
	if n := s.endNotice(failedID); failedQuits != 1 || n.Result.Outcome != session.Kept || n.Result.Code != session.Failure {
		t.Fatalf("terminal hand-over error held Quit: %+v", n)
	}
}

func TestSessionsClosureCausesAndAutomaticStops(t *testing.T) {
	probe := new45(t)
	probe.open()
	for _, how := range []string{"stop", "unexpected", "failed", "launch", "automatic"} {
		t.Run(how, func(t *testing.T) {
			p := new45(t)
			if how == "automatic" {
				var savedMu sync.Mutex
				savedStops := map[int]bool{}
				p.opts.Boundary = func(point string) error {
					if point == "session/after-save" {
						k := saved45(t, p.root)
						found := false
						for _, words := range k.Reasons {
							found = found || words == "window closed — exact reason"
						}
						savedMu.Lock()
						for id, record := range k.Records {
							if record.Stopped && found {
								savedStops[id] = true
							}
						}
						savedMu.Unlock()
					}
					return nil
				}
				baseDisplay := p.opts.Display
				p.opts.Display = func(n notice45) error {
					if n.Kind == "automatic-stop" {
						savedMu.Lock()
						saved := savedStops[n.ID]
						savedMu.Unlock()
						if !saved {
							t.Error("automatic-stop display preceded saved Stop and reason")
						}
					}
					return baseDisplay(n)
				}
			}
			p.open()
			id, token, _ := p.start()
			why := session.StopCause
			if how != "failed" {
				must45(t, p.d.Report(token, Started, ""))
			}
			switch how {
			case "stop":
				must45(t, p.d.Stop(0, ""))
				must45(t, p.d.Report(token, Finished, ""))
			case "automatic":
				must45(t, p.d.Stop(id, "window closed — exact reason"))
				must45(t, p.d.Report(token, Finished, ""))
			case "unexpected":
				why = session.RetryLimitCause
				must45(t, p.d.Report(token, Finished, "capture vanished"))
				for attempt := 2; attempt <= 4; attempt++ {
					cs := p.calls()
					token = cs[len(cs)-1].Token
					if token.Attempt != attempt {
						t.Fatal("restart did not consume its core attempt")
					}
					must45(t, p.d.Report(token, Started, ""))
					must45(t, p.d.Report(token, Finished, "capture vanished"))
				}
			case "failed":
				why = 1
				must45(t, p.d.Report(token, Failed, "encoder refused — exact reason"))
			case "launch":
				p.open()
			}
			p.wait()
			n := p.endNotice(id)
			if !n.Result.Empty || n.Result.Outcome != session.Kept || n.Result.Code != session.NothingRecordedCode || (how == "failed" && n.Result.Why <= 0) || (how != "failed" && n.Result.Why != why) {
				t.Fatalf("wrong empty closure: %+v", n)
			}
			lower := strings.ToLower(n.Text)
			if !strings.Contains(lower, "nothing") || !strings.Contains(lower, "record") || strings.TrimSpace(n.Text) == "Nothing was recorded." {
				t.Fatalf("empty notice lost its cause: %q", n.Text)
			}
			if how == "automatic" && (!strings.Contains(n.Text, "window closed — exact reason") || len(p.notes("automatic-stop")) != 1) {
				t.Fatal("automatic reason lost")
			}
			if how == "failed" && !strings.Contains(n.Text, "encoder refused — exact reason") {
				t.Fatal("failure reason lost")
			}
			starts := 0
			for _, c := range p.calls() {
				if c.Mode == session.StartMode {
					starts++
				}
			}
			wantStarts := 1
			if how == "unexpected" {
				wantStarts = 4
			}
			if starts != wantStarts || len(archive45(t, p.folder)) != 0 {
				t.Fatal("empty recording exceeded its restart policy or was handed over")
			}
			if next, err := p.d.Start(Config{}); err != nil || next != id+1 {
				t.Fatalf("Start after %s closure: %d %v", how, next, err)
			}
		})
	}
}

func TestSessionsOutcomesAndRetryNotices(t *testing.T) {
	probe := new45(t)
	probe.open()
	for _, how := range []string{"whole", "gap", "join-failed", "join-stopped", "handover-failed", "handover-moved", "handover-stopped"} {
		t.Run(how, func(t *testing.T) {
			p := new45(t)
			var mu sync.Mutex
			attempts := 0
			p.opts.Finish = func(_ int, run func() error) error { mu.Lock(); attempts++; mu.Unlock(); return run() }
			p.open()
			id, token, dir := p.live(3)
			k := pieces45(t, dir)
			joined := filepath.Join(dir, k.JoinedName)
			second := filepath.Join(dir, "piece-000002.mp4")
			original := read45(t, second)
			switch how {
			case "gap":
				write45(t, second, []byte("damaged media"))
			case "join-failed":
				for i := 1; i <= 3; i++ {
					write45(t, filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", i)), []byte("damaged media"))
				}
			case "join-stopped":
				must45(t, os.Mkdir(filepath.Join(dir, "."+k.JoinedName+".part"), 0o700))
			case "handover-failed", "handover-moved":
				must45(t, os.Remove(p.folder))
			case "handover-stopped":
				must45(t, os.MkdirAll(filepath.Join(p.folder, "."+k.JoinedName, "foreign"), 0o700))
			}
			p.end(token)
			n := p.endNotice(id)
			if how == "whole" || how == "gap" {
				if n.Result.Outcome != session.Handed || n.Result.Empty || n.Path != filepath.Join(p.folder, k.JoinedName) {
					t.Fatalf("not handed: %+v", n)
				}
				opening, _ := media45(0, 1000, "one")
				want := append([]byte(nil), opening...)
				for i := 1; i <= 3; i++ {
					if how == "gap" && i == 2 {
						continue
					}
					_, m := media45(uint32((i-1)*1000), uint32(i*1000), strconv.Itoa(i))
					want = append(want, m...)
				}
				if got := read45(t, n.Path); !bytes.Equal(got, want) {
					t.Fatal("join changed media order, timestamps or bytes")
				}
				if _, err := mp4.Inspect(bytes.NewReader(want), opening); err != nil {
					t.Fatal("acceptance media is invalid:", err)
				}
				if how == "gap" {
					if n.Result.Code != session.Failure || n.Result.Why <= 0 || !reflect.DeepEqual(n.Gaps, map[int]int{2: 2000}) || !strings.Contains(n.Text, "2") || !(strings.Contains(n.Text, "2s") || strings.Contains(n.Text, "2 second") || strings.Contains(n.Text, "2000")) {
						t.Fatalf("omission warning lost piece/duration: %+v", n)
					}
					if string(read45(t, second)) != "damaged media" {
						t.Fatal("omitted piece changed")
					}
				} else if n.Result.Code != session.NoErrorCode || n.Result.Why != 0 || len(n.Gaps) != 0 {
					t.Fatalf("clean success has an error: %+v", n)
				}
				return
			}
			if n.Result.Outcome != session.Kept || n.Result.Code != session.Failure || n.Result.Why <= 0 || n.Result.Empty || !strings.Contains(n.Text, dir) || n.Text == "" || (n.Path != dir && n.Path != joined) {
				t.Fatalf("failure lacks kept result/error/location: %+v", n)
			}
			mu.Lock()
			before := attempts
			mu.Unlock()
			for range 3 {
				p.wait()
				must45(t, p.d.Maintain())
				p.wait()
			}
			mu.Lock()
			after := attempts
			mu.Unlock()
			if before != after {
				t.Fatal("dormant error retried without a trigger")
			}
			if how == "handover-failed" {
				must45(t, os.Mkdir(p.folder, 0o700))
			}
			if how == "handover-moved" {
				p.folder = t.TempDir()
			}
			if how == "handover-stopped" {
				must45(t, os.RemoveAll(filepath.Join(p.folder, "."+k.JoinedName)))
			}
			if how == "join-stopped" {
				must45(t, os.RemoveAll(filepath.Join(dir, "."+k.JoinedName+".part")))
			}
			if how == "join-failed" {
				for i := 1; i <= 3; i++ {
					o, m := media45(uint32((i-1)*1000), uint32(i*1000), strconv.Itoa(i))
					write45(t, filepath.Join(dir, fmt.Sprintf("piece-%06d.mp4", i)), append(o, m...))
				}
			} else if !bytes.Equal(read45(t, second), original) {
				t.Fatal("failure changed a closed piece")
			}
			must45(t, p.d.Maintain())
			p.wait()
			mu.Lock()
			after = attempts
			mu.Unlock()
			if after != before || len(p.notes("hand-over")) != 0 || len(archive45(t, p.folder)) != 0 {
				t.Fatal("Maintain retried a failure after its cause was removed")
			}
			must45(t, p.d.Retry(dir))
			p.wait()
			if !reflect.DeepEqual(p.endNotice(id), n) {
				t.Fatal("retry revised the session end")
			}
			later := p.notes("hand-over")
			if len(later) != 1 || later[0].Path != filepath.Join(p.folder, k.JoinedName) || len(archive45(t, p.folder)) != 1 {
				t.Fatalf("retry has no separate hand-over notice: %+v", later)
			}
			if saved45(t, p.root).Records[id].Phase != session.Absent {
				t.Fatal("retry recreated an acknowledged session")
			}
		})
	}

	// An ordinary write failure asks the session to stop; it is not a session
	// persistence failure and must still reach a terminal result after capture ends.
	p := new45(t)
	p.opts.Pieces = func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(string) (spool.SyncWriteCloser, error) {
			return nil, errors.New("device full — exact write error")
		}}}
	}
	p.open()
	id, tok, _ := p.live(0)
	_, m := media45(0, 1000, "lost")
	if err := p.d.Segment(tok, false, m); err == nil {
		t.Fatal("piece write failure was hidden")
	}
	if calls := p.calls(); calls[len(calls)-1].Mode != session.StopMode {
		t.Fatal("piece failure did not request Stop")
	}
	must45(t, p.d.Report(tok, Finished, ""))
	p.wait()
	if n := p.endNotice(id); !strings.Contains(n.Text, "device full — exact write error") {
		t.Fatalf("write error lost: %+v", n)
	}
}

func TestSessionsSavedWordsAndAcknowledgements(t *testing.T) {
	probe := new45(t)
	probe.open()
	for _, point := range []string{"before-display", "after-display", "display-error"} {
		t.Run(point, func(t *testing.T) {
			p := new45(t)
			if point == "display-error" {
				p.opts.Display = func(n notice45) error {
					if n.Kind == "end" {
						return cut45
					}
					return nil
				}
			} else {
				p.opts.Boundary = func(at string) error {
					if at == point && len(saved45(t, p.root).Ends) != 0 {
						return cut45
					}
					return nil
				}
			}
			p.open()
			id, token, _ := p.live(1)
			must45(t, p.d.Stop(id, "the chosen window closed — keep these words"))
			_ = p.d.Report(token, Finished, "sound buffers left out: 7")
			if err := wait45(p.d); err == nil {
				t.Fatal("display interruption was hidden")
			}
			k := saved45(t, p.root)
			want, ok := k.Ends[id]
			if !ok || k.Records[id].Phase != session.EndedPhase || want.Result != k.Records[id].Result || !strings.Contains(want.Text, "the chosen window closed — keep these words") || !strings.Contains(want.Text, "sound buffers left out: 7") {
				t.Fatalf("full unacknowledged end missing: %+v", k)
			}
			p.clearNotices()
			p.opts.Boundary = nil
			p.opts.Display = func(n notice45) error { p.mu.Lock(); p.notices = append(p.notices, n); p.mu.Unlock(); return nil }
			p.open()
			p.wait()
			if got := p.endNotice(id); !reflect.DeepEqual(got, want) {
				t.Fatalf("re-rendered end: got %+v want %+v", got, want)
			}
			k = saved45(t, p.root)
			if len(k.Records)+len(k.Directories)+len(k.Selections)+len(k.Ends)+len(k.Reasons) != 0 || k.NextID != id+1 {
				t.Fatal("acknowledged metadata was not compacted")
			}
			p.clearNotices()
			p.open()
			p.wait()
			if len(p.notes("end")) != 0 || len(archive45(t, p.folder)) != 1 {
				t.Fatal("acknowledged end or recording replayed")
			}
		})
	}
}

func TestSessionsIdentityAndCompactPersistence(t *testing.T) {
	p := new45(t)
	p.open()
	for want := 1; want <= 3; want++ {
		id, token, _ := p.start()
		if id != want {
			t.Fatalf("ID %d, want %d", id, want)
		}
		s := p.d.Snapshot()
		if len(s.Core.Records) != 65536 || len(s.Core.Queue) != 65536 || s.Core.Control.RetryLimit != 3 || s.NextID != id+1 {
			t.Fatal("incorrect session parameters/identity")
		}
		s.Core.Records[id-1] = session.Record{}
		delete(s.Directories, id)
		if p.d.Snapshot().Core.Records[id-1].Phase != session.Starting || p.d.Snapshot().Directories[id] == "" {
			t.Fatal("Snapshot aliases driver state")
		}
		b := read45(t, filepath.Join(p.root, "session.json"))
		k := saved45(t, p.root)
		if len(b) > 16384 || k.Version != 2 || k.Capacity != 65536 || k.RetryLimit != 3 || len(k.Records) != 1 || len(k.Queue) != 0 || k.NextID != id+1 {
			t.Fatalf("not compact persisted state: %d bytes, %+v", len(b), k)
		}
		must45(t, p.d.Report(token, Failed, "cannot start"))
		p.wait()
		p.open()
		p.wait()
	}
	// Advance only the persisted identity counter, simulating a long-lived spool
	// without doing 65,000 captures or changing the constructor's real capacity.
	var k map[string]any
	path := filepath.Join(p.root, "session.json")
	must45(t, json.Unmarshal(read45(t, path), &k))
	k["nextID"] = 65536
	json45(t, path, k)
	p.open()
	p.wait()
	id, token, _ := p.start()
	if id != 65536 {
		t.Fatalf("last identity: %d", id)
	}
	must45(t, p.d.Report(token, Failed, "cannot start"))
	p.wait()
	p.open()
	p.wait()
	before := len(p.calls())
	id, err := p.d.Start(Config{})
	if id != 0 || err == nil || !strings.Contains(strings.ToLower(err.Error()), "exhaust") || len(p.calls()) != before || saved45(t, p.root).NextID != 65537 {
		t.Fatalf("exhaustion reused an identity or lacked explanation: %d %v", id, err)
	}
}

func TestSessionsLaunchAndCallbackOwnership(t *testing.T) {
	probe := new45(t)
	probe.open()
	for _, stopped := range []bool{false, true} {
		t.Run(strconv.FormatBool(stopped), func(t *testing.T) {
			p := new45(t)
			p.open()
			id, old, dir := p.live(1)
			if stopped {
				must45(t, p.d.Stop(id, "automatic stop survived launch"))
			}
			p.open()
			p.wait()
			if n := p.endNotice(id); n.Result.Outcome != session.Handed || (stopped && !strings.Contains(n.Text, "automatic stop survived launch")) {
				t.Fatalf("launch lost captured recording/reason: %+v", n)
			}
			if len(archive45(t, p.folder)) != 1 || !pieces45(t, dir).Core.Meta.HandedOver {
				t.Fatal("launch did not finish old capture")
			}
			id2, current, dir2 := p.live(1)
			if current.Launch == old.Launch || id2 != id+1 {
				t.Fatal("fresh driver reused capture ownership")
			}
			before := read45(t, filepath.Join(p.root, "session.json"))
			_ = p.d.Report(old, Started, "late started")
			_ = p.d.Report(old, Finished, "late finished")
			_ = p.d.Ready(old, nil)
			_ = p.d.Segment(old, false, []byte("late media"))
			wrong := current
			wrong.Attempt++
			_ = p.d.Report(wrong, Failed, "wrong attempt")
			_ = p.d.Report(current, Started, "duplicate started")
			if !bytes.Equal(before, read45(t, filepath.Join(p.root, "session.json"))) || pieces45(t, dir2).Core.Meta.NextNumber != 2 {
				t.Fatal("stale report changed current work")
			}
			p.end(current)
			starts := 0
			for _, c := range p.calls() {
				if c.Mode == session.StartMode {
					starts++
				}
			}
			if starts != 2 || len(archive45(t, p.folder)) != 2 {
				t.Fatal("launch or stale callback restarted capture")
			}
		})
	}
}

func TestSessionsDurableOrdering(t *testing.T) {
	p := new45(t)
	var mu sync.Mutex
	seen := map[string]int{}
	var beforeSave []byte
	var beforeMissing bool
	p.opts.Boundary = func(point string) error {
		mu.Lock()
		seen[point]++
		switch point {
		case "session/before-save", "session/save-written", "session/save-flushed":
			b, err := os.ReadFile(filepath.Join(p.root, "session.json"))
			if err != nil && !os.IsNotExist(err) {
				t.Errorf("read session at %s: %v", point, err)
			}
			if point == "session/before-save" {
				beforeSave, beforeMissing = b, os.IsNotExist(err)
			} else if beforeMissing != os.IsNotExist(err) || !bytes.Equal(beforeSave, b) {
				t.Errorf("session.json changed before rename at %s", point)
			}
		}
		mu.Unlock()
		if strings.HasPrefix(point, "pieces/") && strings.HasSuffix(point, "/before-save") {
			k := saved45(t, p.root)
			if k.NextID <= 1 || k.Directories[1] == "" {
				t.Error("pieces save preceded session creation")
			}
		}
		if strings.HasPrefix(point, "pieces/") && strings.HasSuffix(point, "/save-renamed") {
			k := saved45(t, p.root)
			for id, dir := range k.Directories {
				b, err := os.ReadFile(filepath.Join(dir, "pieces.json"))
				if os.IsNotExist(err) {
					continue
				}
				must45(t, err)
				var piece pieceDisk45
				must45(t, json.Unmarshal(b, &piece))
				if piece.Core.Meta.Capture == "final" && session.IsRunning(k.Records[id]) {
					t.Errorf("pieces finality preceded saved session finality for %d", id)
				}
			}
		}
		if point == "after-display" {
			k := saved45(t, p.root)
			if len(k.Ends) != 0 && k.Records[1].Phase != session.EndedPhase {
				t.Error("MenuSaid preceded display completion")
			}
		}
		return nil
	}
	baseCapture, baseDisplay := p.opts.Capture, p.opts.Display
	preflight := make(chan token45, 1)
	p.opts.Preflight = func(token token45, c Config) {
		_ = p.d.Snapshot()
		k := saved45(t, p.root)
		if k.Records[token.ID].Phase != session.Starting || k.Selections[token.ID] != c || k.Directories[token.ID] == "" {
			t.Error("preflight before durable acceptance")
		}
		preflight <- token
	}
	p.opts.Capture = func(token token45, mode int, c Config) {
		_ = p.d.Snapshot()
		k := saved45(t, p.root)
		if k.Directories[token.ID] == "" || k.Selections[token.ID] != c {
			t.Error("capture before saved directory/selection")
		}
		b := pieces45(t, k.Directories[token.ID])
		if b.Core.ID == "" || b.Core.Meta.Capture != "active" {
			t.Error("capture without pieces record")
		}
		if mode == session.StartMode && k.Records[token.ID].Phase != session.Starting {
			t.Error("unsaved Start effect")
		}
		if mode == session.StopMode && !k.Records[token.ID].Stopped {
			t.Error("unsaved Stop effect")
		}
		baseCapture(token, mode, c)
	}
	p.opts.Finish = func(id int, run func() error) error {
		k := saved45(t, p.root)
		if len(k.Queue) == 0 || k.Queue[0] != id || k.Records[id].Phase != session.QueuedPhase || pieces45(t, k.Directories[id]).Core.Meta.Capture != "final" {
			t.Error("finish before saved session and pieces finality")
		}
		// This must not deadlock: media work is outside the session lock.
		_ = p.d.Snapshot()
		return run()
	}
	p.opts.Display = func(n notice45) error {
		if n.Kind == "end" {
			k := saved45(t, p.root)
			if k.Records[n.ID].Phase != session.EndedPhase || !reflect.DeepEqual(k.Ends[n.ID], n) || k.Records[n.ID].Result != n.Result {
				t.Error("end displayed without durable exact words/result")
			}
			_ = p.d.Snapshot()
		}
		return baseDisplay(n)
	}
	p.open()
	prompt45(t, func() error {
		_, err := p.d.Start(Config{Target: Target{Display: "B"}})
		return err
	})
	var token token45
	select {
	case token = <-preflight:
	case <-time.After(5 * time.Second):
		t.Fatal("preflight was not dispatched")
	}
	prompt45(t, func() error { return p.d.Ready(token, nil) })
	must45(t, p.d.Report(token, Started, ""))
	o, m := media45(0, 1000, "one")
	must45(t, p.d.Segment(token, true, o))
	must45(t, p.d.Segment(token, false, m))
	prompt45(t, func() error { return p.d.Stop(0, "") })
	must45(t, p.d.Report(token, Finished, ""))
	p.wait()
	mu.Lock()
	defer mu.Unlock()
	for _, point := range []string{"session/before-save", "session/save-written", "session/save-flushed", "session/save-renamed", "session/after-save", "pieces/1/before-save", "pieces/1/after-save", "before-preflight", "after-preflight", "before-capture-start", "after-capture-start", "before-capture-stop", "after-capture-stop", "before-finish", "after-finish", "before-display", "after-display"} {
		if seen[point] == 0 {
			t.Errorf("missing observable boundary %s", point)
		}
	}
}

// exercise45 returns on the first error, so the fault sweep never manufactures
// later input that would not have happened in the killed process.
func exercise45(p *rig45, preflight bool) error {
	if preflight {
		p.opts.Preflight = func(token token45, c Config) {
			p.mu.Lock()
			p.pre = append(p.pre, capture45{Token: token, Config: c})
			p.mu.Unlock()
		}
	}
	d, err := openSessions45(p.t, p.root, p.opts)
	p.d = d
	if err != nil {
		return err
	}
	id, err := d.Start(Config{Target: Target{Display: "B"}})
	if err != nil {
		return err
	}
	if err = wait45(d); err != nil {
		return err
	}
	if preflight {
		if err = d.Stop(0, ""); err != nil {
			return err
		}
		if err = d.Quit(); err != nil {
			return err
		}
		return wait45(d)
	}
	var token token45
	for _, c := range p.calls() {
		if c.Token.ID == id && c.Mode == session.StartMode {
			token = c.Token
		}
	}
	if token.ID == 0 {
		return errors.New("no capture request")
	}
	if err = d.Report(token, Started, ""); err != nil {
		return err
	}
	o, m := media45(0, 1000, "one")
	if err = d.Segment(token, true, o); err != nil {
		return err
	}
	if err = d.Segment(token, false, m); err != nil {
		return err
	}
	if err = d.Stop(0, ""); err != nil {
		return err
	}
	if err = d.Quit(); err != nil {
		return err
	}
	if err = d.Report(token, Finished, ""); err != nil {
		return err
	}
	return wait45(d)
}

func TestSessionsEveryBoundaryRecovery(t *testing.T) {
	points := map[string]bool{}
	for _, preflight := range []bool{false, true} {
		exhausted := false
		for nth := 1; nth <= 400; nth++ {
			p := new45(t)
			var mu sync.Mutex
			calls, later, hit := 0, 0, ""
			p.opts.Boundary = func(point string) error {
				mu.Lock()
				defer mu.Unlock()
				if hit != "" {
					later++
					return cut45
				}
				points[point] = true
				calls++
				if calls == nth {
					hit = point
					return cut45
				}
				return nil
			}
			err := exercise45(p, preflight)
			if p.d != nil {
				_ = wait45(p.d)
			}
			mu.Lock()
			at := hit
			mu.Unlock()
			if at == "" {
				must45(t, err)
				exhausted = true
				break
			}
			if err == nil {
				t.Fatalf("boundary %d (%s) hid failure", nth, at)
			}
			if p.d != nil {
				_ = p.d.Stop(0, "")
				_, _ = p.d.Start(Config{})
				_ = wait45(p.d)
			}
			mu.Lock()
			after := later
			mu.Unlock()
			if after != 0 {
				t.Fatalf("boundary %d (%s) allowed %d later effects", nth, at, after)
			}
			var k disk45
			if b, e := os.ReadFile(filepath.Join(p.root, "session.json")); e == nil {
				must45(t, json.Unmarshal(b, &k))
			} else if !os.IsNotExist(e) {
				t.Fatal(e)
			}
			accepted := k.NextID > 1
			unacknowledged := k.Records[1].Phase != session.Absent
			dir := k.Directories[1]
			var namedPiece []byte
			if dir != "" {
				namedPiece, _ = os.ReadFile(filepath.Join(dir, "piece-000001.mp4"))
			}
			before := map[string]os.FileInfo{}
			for _, name := range archive45(t, p.folder) {
				info, e := os.Stat(filepath.Join(p.folder, name))
				must45(t, e)
				before[name] = info
			}
			captureCount := len(p.calls())
			p.clearNotices()
			p.opts.Boundary = nil
			p.open()
			p.wait()
			if len(p.calls()) != captureCount {
				t.Fatalf("restart invoked capture after boundary %d %s", nth, at)
			}
			if accepted && unacknowledged && len(p.notes("end")) != 1 {
				t.Fatalf("lost accepted end after %d %s: %+v", nth, at, p.notes("end"))
			}
			if accepted && !unacknowledged && len(p.notes("end")) != 0 {
				t.Fatalf("replayed acknowledged end after %d %s", nth, at)
			}
			if accepted && saved45(t, p.root).NextID != 2 {
				t.Fatal("restart lost next identity")
			}
			if len(namedPiece) != 0 {
				if !bytes.Equal(namedPiece, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
					t.Fatal("closed piece lost")
				}
				if len(archive45(t, p.folder)) != 1 {
					t.Fatalf("named piece not finished after %d %s", nth, at)
				}
			}
			for name, info := range before {
				after, e := os.Stat(filepath.Join(p.folder, name))
				must45(t, e)
				if !os.SameFile(info, after) {
					t.Fatal("recovery replaced archive file")
				}
			}
			if len(archive45(t, p.folder)) > 1 {
				t.Fatal("second archive file")
			}
			if dir != "" {
				es, e := os.ReadDir(dir)
				must45(t, e)
				joined := 0
				for _, entry := range es {
					n := entry.Name()
					if strings.HasSuffix(n, ".mp4") && n != "init.mp4" && !strings.HasPrefix(n, "piece-") && !strings.HasPrefix(n, ".") {
						joined++
					}
				}
				if joined > 1 {
					t.Fatal("second joined file")
				}
			}
			p.clearNotices()
			p.open()
			p.wait()
			if len(p.notes("end")) != 0 {
				t.Fatal("end replayed after recovered acknowledgement")
			}
		}
		if !exhausted {
			t.Fatal("fault sweep did not reach the end of the run")
		}
	}
	for _, prefix := range []string{"session/", "pieces/1/"} {
		for _, suffix := range []string{"before-save", "save-written", "save-flushed", "save-renamed", "after-save"} {
			if !points[prefix+suffix] {
				t.Fatalf("did not fault %s%s", prefix, suffix)
			}
		}
	}
	for _, point := range []string{"before-preflight", "after-preflight", "before-quit", "after-quit", "pieces/1/before-write-opening", "pieces/1/after-write-opening", "pieces/1/before-publish-opening", "pieces/1/after-publish-opening", "pieces/1/before-discard-opening", "pieces/1/after-discard-opening"} {
		if !points[point] {
			t.Fatalf("did not fault %s", point)
		}
	}
}

func TestSessionsReconcileOnceAndDeliveredAhead(t *testing.T) {
	p := new45(t)
	p.opts.Boundary = func(at string) error {
		if at == "pieces/1/after-prepare-join" {
			return cut45
		}
		return nil
	}
	p.open()
	id, token, dir := p.live(1)
	must45(t, p.d.Stop(0, ""))
	_ = p.d.Report(token, Finished, "")
	if err := wait45(p.d); err == nil {
		t.Fatal("join interruption did not happen")
	}
	k := pieces45(t, dir)
	if k.Core.Meta.Phase != "Join" {
		t.Fatalf("wrong interrupted phase: %+v", k.Core.Meta)
	}
	// The third interrupted attempt must fail this launch. Recover twice would
	// convert DiscardJoinFailed into DiscardJoinRetry and bypass that obligation.
	k.Core.Meta.Interruptions = 2
	json45(t, filepath.Join(dir, "pieces.json"), k)
	p.opts.Boundary = nil
	p.open()
	p.wait()
	n := p.endNotice(id)
	if n.Result.Outcome != session.Kept || !strings.Contains(n.Text, "interruption") || len(archive45(t, p.folder)) != 0 || pieces45(t, dir).Core.Meta.Interruptions != 3 {
		t.Fatalf("pieces recovered twice or limit forgotten: %+v", n)
	}
	must45(t, p.d.Retry(dir))
	p.wait()
	if len(p.notes("end")) != 1 || len(p.notes("hand-over")) != 1 || len(archive45(t, p.folder)) != 1 {
		t.Fatal("explicit retry after interrupted end failed")
	}

	q := new45(t)
	q.opts.Boundary = func(at string) error {
		if at == "pieces/1/after-handover" {
			return cut45
		}
		return nil
	}
	q.open()
	id, token, dir = q.live(3)
	write45(t, filepath.Join(dir, "piece-000002.mp4"), []byte("unreadable"))
	must45(t, q.d.Stop(0, ""))
	_ = q.d.Report(token, Finished, "")
	if err := wait45(q.d); err == nil {
		t.Fatal("delivery-before-report interruption did not happen")
	}
	d, ok, err := delivery.Load(dir)
	must45(t, err)
	if !ok || !d.Delivered() || pieces45(t, dir).Core.Meta.HandedOver || saved45(t, q.root).Records[id].Phase != session.QueuedPhase {
		t.Fatal("fixture does not separate delivery from both outer records")
	}
	name := pieces45(t, dir).JoinedName
	before, err := os.Stat(filepath.Join(q.folder, name))
	must45(t, err)
	q.opts.Boundary = nil
	q.open()
	q.wait()
	n = q.endNotice(id)
	after, err := os.Stat(filepath.Join(q.folder, name))
	must45(t, err)
	if !os.SameFile(before, after) || n.Result.Outcome != session.Handed || n.Result.Code != session.Failure || !reflect.DeepEqual(n.Gaps, map[int]int{2: 2000}) {
		t.Fatalf("delivery/manifest ahead of session was lost: %+v", n)
	}
	q.clearNotices()
	q.open()
	q.wait()
	if len(q.notes("end")) != 0 || len(archive45(t, q.folder)) != 1 {
		t.Fatal("recovery duplicated end/archive")
	}
}

func TestSessionsOrphanMaintenanceAndLegacy(t *testing.T) {
	p := new45(t)
	p.open()
	id, token, dir := p.live(1)
	name := pieces45(t, dir).JoinedName
	must45(t, os.Remove(p.folder))
	p.end(token)
	if p.endNotice(id).Result.Outcome != session.Kept || len(saved45(t, p.root).Records) != 0 {
		t.Fatal("failed recording was not acknowledged")
	}
	must45(t, os.Mkdir(p.folder, 0o700))
	p.clearNotices()
	p.open()
	p.wait()
	if len(p.notes("end")) != 0 || len(p.notes("hand-over")) != 1 {
		t.Fatal("orphan retry made a session end or lost separate notice")
	}
	joined := filepath.Join(dir, name)
	piece := filepath.Join(dir, "piece-000001.mp4")
	archive := filepath.Join(p.folder, name)
	want := read45(t, archive)
	write45(t, filepath.Join(dir, "notes.txt"), []byte("unrelated"))
	p.setTime(epoch45.Add(delivery.Keep - time.Second))
	must45(t, p.d.Maintain())
	p.wait()
	_ = read45(t, piece)
	_ = read45(t, joined)
	p.setTime(epoch45.Add(delivery.Keep))
	must45(t, p.d.Maintain())
	p.wait()
	for _, path := range []string{piece, joined} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("Maintain at 72 hours left %s: %v", path, err)
		}
	}
	p.clearNotices()
	p.open()
	p.wait()
	for _, path := range []string{piece, joined} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("orphan retention left %s: %v", path, err)
		}
	}
	if !bytes.Equal(read45(t, archive), want) || string(read45(t, filepath.Join(dir, "notes.txt"))) != "unrelated" || len(p.notes("end")) != 0 {
		t.Fatal("retention changed archive/unrelated file or recreated end")
	}
	legacy, err := spool.Create(p.root, "legacy-recording")
	must45(t, err)
	o, m := media45(0, 1000, "legacy")
	must45(t, legacy.PutOpening(o))
	must45(t, legacy.PutPiece(1, m))
	var mu sync.Mutex
	var imported []string
	p.opts.Legacy = func(dir string) error { mu.Lock(); imported = append(imported, dir); mu.Unlock(); return nil }
	before := saved45(t, p.root).NextID
	p.open()
	p.wait()
	mu.Lock()
	got := append([]string(nil), imported...)
	mu.Unlock()
	if !slices.Equal(got, []string{legacy.Dir}) || saved45(t, p.root).NextID != before || len(saved45(t, p.root).Records) != 0 {
		t.Fatalf("legacy import invented session state: %v", got)
	}
	if _, err := os.Stat(filepath.Join(legacy.Dir, "pieces.json")); !os.IsNotExist(err) {
		t.Fatal("driver fabricated legacy pieces bookkeeping")
	}
	if !bytes.Equal(read45(t, filepath.Join(legacy.Dir, "piece-000001.mp4")), append(o, m...)) {
		t.Fatal("legacy boundary changed media")
	}
}

func TestSessionsUnreadableRecordsWithholdEffects(t *testing.T) {
	probe := new45(t)
	probe.open()
	for _, which := range []string{"session.json", "pieces.json", "handover.json", "identity-bounds", "record-bounds", "retry-bounds", "outside-spool"} {
		t.Run(which, func(t *testing.T) {
			p := new45(t)
			p.open()
			_, _, dir := p.live(1)
			invalidState := which == "record-bounds" || which == "retry-bounds" || which == "outside-spool"
			outside := ""
			path := filepath.Join(dir, which)
			if which == "session.json" || which == "identity-bounds" || invalidState {
				path = filepath.Join(p.root, "session.json")
			}
			if which == "identity-bounds" {
				var k map[string]any
				must45(t, json.Unmarshal(read45(t, path), &k))
				k["nextID"] = 0
				json45(t, path, k)
			} else if invalidState {
				var k map[string]any
				must45(t, json.Unmarshal(read45(t, path), &k))
				k["nextID"] = 3
				id, directory := 1, dir
				record := session.Record{Phase: session.QueuedPhase, Cause: session.StopCause}
				switch which {
				case "record-bounds":
					id = 70000
				case "retry-bounds":
					record = session.Record{Phase: session.Retry, Retries: 1}
				case "outside-spool":
					outside = t.TempDir()
					directory = outside
				}
				k["records"] = map[int]session.Record{id: record}
				k["queue"] = []int{id}
				if which == "retry-bounds" {
					k["queue"] = []int{}
				}
				k["directories"] = map[int]string{id: directory}
				k["selections"] = map[int]Config{id: {}}
				json45(t, path, k)
			} else {
				write45(t, path, []byte("{not a complete record"))
			}
			paths := []string{path, filepath.Join(p.root, "session.json"), filepath.Join(dir, "pieces.json"), filepath.Join(dir, "piece-000001.mp4")}
			before := map[string][]byte{}
			for _, path := range paths {
				before[path] = read45(t, path)
			}
			p.clearNotices()
			count := len(p.calls())
			d, err := openSessions45(p.t, p.root, p.opts)
			if invalidState && err == nil {
				t.Fatal("impossible session record was not refused at open")
			}
			if err == nil {
				if d != nil {
					err = wait45(d)
				}
				if err == nil {
					t.Fatal("unreadable record was accepted")
				}
			}
			if len(p.calls()) != count || len(p.notes("end")) != 0 || len(archive45(t, p.folder)) != 0 {
				t.Fatal("unvalidated records authorized effects")
			}
			for path, b := range before {
				if !bytes.Equal(b, read45(t, path)) {
					t.Fatalf("unreadable launch changed %s", path)
				}
			}
			if outside != "" {
				entries, err := os.ReadDir(outside)
				must45(t, err)
				if len(entries) != 0 {
					t.Fatal("invalid session wrote outside its spool")
				}
			}
		})
	}
}

func TestSessionsCaptureFailsWhileRecording(t *testing.T) {
	p := new45(t)
	p.open()
	id, token, _ := p.live(1)
	must45(t, p.d.Report(token, Failed, "the display went away"))
	p.wait()
	cs := p.calls()
	if len(cs) != 2 || cs[1].Token.Attempt != 2 || cs[1].Token.ID != id {
		t.Fatal("live capture failure did not restart the same session")
	}
	must45(t, p.d.Report(cs[1].Token, Failed, "replacement startup failed"))
	p.wait()
	if n := p.endNotice(id); n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "the display went away") {
		t.Fatalf("live capture failure did not finish with its reason: %+v", n)
	}
	if len(p.notes("end")) != 1 || len(archive45(t, p.folder)) != 1 {
		t.Fatal("live capture failure did not deliver exactly one recording and end")
	}
	if next, err := p.d.Start(Config{}); err != nil || next != id+1 {
		t.Fatalf("Start after live capture failure: %d %v", next, err)
	}
}

func TestSessionsMediaAndFailureAfterStop(t *testing.T) {
	probe := new45(t)
	probe.open()
	t.Run("media", func(t *testing.T) {
		p := new45(t)
		p.open()
		id, token, _ := p.live(1)
		must45(t, p.d.Stop(0, ""))
		_, last := media45(1000, 2000, "2")
		must45(t, p.d.Segment(token, false, last))
		must45(t, p.d.Report(token, Finished, ""))
		p.wait()
		if n := p.endNotice(id); n.Result.Outcome != session.Handed {
			t.Fatalf("media after Stop was not handed over: %+v", n)
		}
		names := archive45(t, p.folder)
		if len(p.notes("end")) != 1 || len(names) != 1 {
			t.Fatal("Stop did not produce exactly one recording and end")
		}
		opening, first := media45(0, 1000, "1")
		want := bytes.Join([][]byte{opening, first, last}, nil)
		if got := read45(t, filepath.Join(p.folder, names[0])); !bytes.Equal(got, want) {
			t.Fatal("the handed-over recording lost or changed media written after Stop")
		}
	})
	t.Run("failed", func(t *testing.T) {
		p := new45(t)
		p.open()
		id, token, _ := p.live(1)
		must45(t, p.d.Stop(0, ""))
		const why = "the last piece wasn't written"
		must45(t, p.d.Report(token, Failed, why))
		p.wait()
		if n := p.endNotice(id); n.Result.Outcome != session.Handed || !strings.Contains(n.Text, why) {
			t.Fatalf("capture failure after Stop did not finish with its reason: %+v", n)
		}
		if len(p.notes("end")) != 1 || len(archive45(t, p.folder)) != 1 {
			t.Fatal("capture failure after Stop did not deliver exactly one recording and end")
		}
		if next, err := p.d.Start(Config{}); err != nil || next != id+1 {
			t.Fatalf("Start after capture failure while stopping: %d %v", next, err)
		}
	})
}

func TestSessionsRelaunchedRetention(t *testing.T) {
	p := new45(t)
	p.open()
	id, token, dir := p.live(1)
	name := pieces45(t, dir).JoinedName
	p.end(token)
	if n := p.endNotice(id); n.Result.Outcome != session.Handed {
		t.Fatalf("recording was not handed over: %+v", n)
	}
	piece := filepath.Join(dir, "piece-000001.mp4")
	joined := filepath.Join(dir, name)
	archive := filepath.Join(p.folder, name)
	want := read45(t, archive)
	before, err := os.Stat(archive)
	must45(t, err)
	p.clearNotices()
	p.setTime(epoch45.Add(time.Hour))
	p.open()
	p.wait()
	_ = read45(t, piece)
	_ = read45(t, joined)
	if len(p.notes("end")) != 0 {
		t.Fatal("relaunch replayed an acknowledged end during retention")
	}
	p.setTime(epoch45.Add(delivery.Keep))
	must45(t, p.d.Maintain())
	p.wait()
	for _, path := range []string{piece, joined} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("Maintain after relaunch left %s at 72 hours: %v", path, err)
		}
	}
	after, err := os.Stat(archive)
	must45(t, err)
	if len(archive45(t, p.folder)) != 1 || !os.SameFile(before, after) || !bytes.Equal(read45(t, archive), want) || len(p.notes("end")) != 0 {
		t.Fatal("retention after relaunch changed the archive or replayed an acknowledged end")
	}
}

func TestSessionsIdleQuit(t *testing.T) {
	p := new45(t)
	p.open()
	must45(t, p.d.Quit())
	p.wait()
	p.mu.Lock()
	quits := p.quits
	p.mu.Unlock()
	if quits != 1 {
		t.Fatalf("fresh driver Quit called the edge %d times", quits)
	}

	q := new45(t)
	q.open()
	_, token, _ := q.live(1)
	q.end(token)
	must45(t, q.d.Quit())
	q.wait()
	q.mu.Lock()
	quits = q.quits
	q.mu.Unlock()
	if quits != 1 {
		t.Fatalf("Quit after an acknowledged end called the edge %d times", quits)
	}
}

func TestSessionsLaunchRetriesFailedJoin(t *testing.T) {
	p := new45(t)
	p.open()
	id, token, dir := p.live(1)
	piece := filepath.Join(dir, "piece-000001.mp4")
	original := read45(t, piece)
	write45(t, piece, []byte("damaged media"))
	p.end(token)
	if n := p.endNotice(id); n.Result.Outcome != session.Kept || n.Result.Code != session.Failure {
		t.Fatalf("broken join did not keep the recording: %+v", n)
	}
	if len(archive45(t, p.folder)) != 0 {
		t.Fatal("failed join reached the archive")
	}
	write45(t, piece, original)
	p.clearNotices()
	p.open()
	p.wait()
	if len(p.notes("end")) != 0 || len(p.notes("hand-over")) != 1 || len(archive45(t, p.folder)) != 1 {
		t.Fatal("launch did not retry the failed join with a separate hand-over notice")
	}
}

func TestSessionsLaunchFinishingIsAsynchronous(t *testing.T) {
	p := new45(t)
	p.opts.Boundary = func(point string) error {
		if point == "before-finish" {
			return cut45
		}
		return nil
	}
	p.open()
	id, token, _ := p.live(1)
	must45(t, p.d.Stop(0, ""))
	_ = p.d.Report(token, Finished, "")
	if err := wait45(p.d); err == nil {
		t.Fatal("finish was not interrupted")
	}
	if saved45(t, p.root).Records[id].Phase != session.QueuedPhase {
		t.Fatal("interrupted recording was not queued for finishing")
	}
	entered, release := make(chan int, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	p.opts.Boundary = nil
	p.opts.Finish = func(id int, run func() error) error {
		entered <- id
		<-release
		return run()
	}
	var reopened *driver45
	prompt45(t, func() error {
		var err error
		reopened, err = openSessions45(t, p.root, p.opts)
		return err
	})
	p.d = reopened
	if got := receive45(t, entered); got != id {
		t.Fatalf("launch dispatched session %d instead of %d", got, id)
	}
	var next int
	prompt45(t, func() error {
		var err error
		next, err = p.d.Start(Config{})
		return err
	})
	if next != id+1 {
		t.Fatalf("Start while launch finishing waits: %d", next)
	}
	_ = p.token(next)
	unblock()
	p.wait()
	if p.endNotice(id).Result.Outcome != session.Handed || len(archive45(t, p.folder)) != 1 {
		t.Fatal("launch finishing did not complete after release")
	}
}

func TestSessionsFailedSaveWithholdsCapture(t *testing.T) {
	p := new45(t)
	p.open()
	path := filepath.Join(p.root, "session.json")
	must45(t, os.Remove(path))
	must45(t, os.Mkdir(path, 0o700))
	write45(t, filepath.Join(path, "block-rename"), []byte("keep"))
	id, err := p.d.Start(Config{})
	if id != 0 || err == nil {
		t.Fatalf("failed session save accepted Start: %d %v", id, err)
	}
	if len(p.calls()) != 0 {
		t.Fatal("failed session save invoked capture")
	}
}
