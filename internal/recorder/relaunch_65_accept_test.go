package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

// #65 is caller plumbing. These tests use existing public entry points, real
// session/pieces/delivery operations and inert capture edges. A fresh App is a
// new process: the old edge is dead, and no old worker is left running.
// OpenSessions uses Displays on its host to test exact target availability;
// it must not need a user Start or a second open to resume eligible capture.
// Existing Start fallbacks are preserved. No new model, core, dependency,
// process, watchdog, login-start setting or confirmation prompt is in scope.
//
// Preserve existing stopped recovery, empty acknowledgement, legacy import,
// capacity, delivery snapshots, #51 retry ordering and live isolation tests.
// Fault sweeps must keep every occurrence, including new launch work. Change
// only tests named in plan.json, completing eligible captures before assertions
// or explicitly aging finish-only fixtures beyond ten minutes. Do not weaken
// delivery, byte preservation, cancellation or acknowledgement assertions.

var epoch65 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
var cut65 = errors.New("simulated process loss for issue 65")
var displays65 = []Display{{ID: "A", Width: 1920, Height: 1080, Main: true}, {ID: "B", Width: 2560, Height: 1440}}
var config65 = Config{Rows: 1080, FPS: 15, PieceSeconds: 4, Target: Target{Display: "B"}}

const line65 int64 = 10_128_000_000

type call65 struct {
	Token  SessionToken
	Mode   int
	Config Config
}
type edge65 struct {
	mu          sync.Mutex
	calls       []call65
	asks, quits int
	on          bool
	note        string
	choices     Choices
}

func (e *edge65) AskMicrophone() { e.mu.Lock(); e.asks++; e.mu.Unlock() }
func (e *edge65) Start(c Config) { e.capture(SessionToken{}, session.StartMode, c) }
func (e *edge65) Stop()          { e.capture(SessionToken{}, session.StopMode, Config{}) }
func (e *edge65) capture(t SessionToken, m int, c Config) {
	e.mu.Lock()
	e.calls = append(e.calls, call65{t, m, c})
	e.mu.Unlock()
}
func (e *edge65) Show(on bool, _, note string) { e.mu.Lock(); e.on, e.note = on, note; e.mu.Unlock() }
func (e *edge65) Choices(c Choices)            { e.mu.Lock(); e.choices = c; e.mu.Unlock() }
func (*edge65) SelectArea(string)              {}
func (*edge65) SelectWindow()                  {}
func (*edge65) ChooseFolder(string)            {}
func (*edge65) Reveal(string)                  {}
func (e *edge65) Quit()                        { e.mu.Lock(); e.quits++; e.mu.Unlock() }
func (e *edge65) list(mode int) []call65 {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []call65
	for _, c := range e.calls {
		if c.Mode == mode {
			out = append(out, c)
		}
	}
	return out
}

type rig65 struct {
	t                   *testing.T
	root, out, settings string
	mu                  sync.Mutex
	at                  time.Time
	notices             []SessionNotice
	boundary            func(string) error
	app                 *App
	d                   *SessionDriver
	e                   *edge65
	displays            []Display
	cfg                 Config
}

func new65(t *testing.T) *rig65 {
	t.Helper()
	root := t.TempDir()
	p := &rig65{t: t, root: filepath.Join(root, "spool"), out: filepath.Join(root, "out"), settings: filepath.Join(root, "settings.json"), at: epoch65, displays: append([]Display(nil), displays65...), cfg: config65}
	must65(t, os.Mkdir(p.out, 0700))
	must65(t, p.open(SessionOptions{}, false))
	p.wait()
	return p
}
func must65(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func (p *rig65) clock() time.Time   { p.mu.Lock(); defer p.mu.Unlock(); return p.at }
func (p *rig65) time(at time.Time)  { p.mu.Lock(); p.at = at; p.mu.Unlock() }
func ample65(string) (int64, error) { return 100_000_000_000, nil }
func (p *rig65) fresh() {
	p.e = &edge65{}
	p.app = New(p.e, p.cfg, p.root, p.out, p.settings, p.clock)
	must65(p.t, p.app.SetFreeSpaceReader(ample65))
	p.app.Displays(p.displays)
	p.mu.Lock()
	p.notices = nil
	p.boundary = nil
	p.mu.Unlock()
}
func (p *rig65) options(opts SessionOptions) SessionOptions {
	if opts.Now == nil {
		opts.Now = p.clock
	}
	if opts.Folder == nil {
		opts.Folder = func() string { return p.out }
	}
	if opts.Capture == nil {
		opts.Capture = p.e.capture
	}
	if opts.FreeSpace == nil {
		opts.FreeSpace = ample65
	}
	if opts.Quit == nil {
		opts.Quit = p.e.Quit
	}
	boundary := opts.Boundary
	opts.Boundary = func(point string) error {
		p.mu.Lock()
		hook := p.boundary
		p.mu.Unlock()
		if hook != nil {
			if err := hook(point); err != nil {
				return err
			}
		}
		if boundary != nil {
			return boundary(point)
		}
		return nil
	}
	observe := opts.Display
	opts.Display = func(n SessionNotice) error {
		p.mu.Lock()
		p.notices = append(p.notices, n)
		p.mu.Unlock()
		if observe != nil {
			return observe(n)
		}
		return nil
	}
	return opts
}
func (p *rig65) open(opts SessionOptions, integrated bool) error {
	p.fresh()
	var err error
	if integrated {
		p.d, err = p.app.UseSessions(p.options(opts))
	} else {
		p.d, err = p.app.OpenSessions(p.options(opts))
	}
	return err
}
func wait65(d *SessionDriver) error {
	if d == nil {
		return errors.New("no session driver")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.Wait(ctx)
}
func (p *rig65) setBoundary(hook func(string) error) { p.mu.Lock(); p.boundary = hook; p.mu.Unlock() }
func (p *rig65) wait()                               { p.t.Helper(); must65(p.t, wait65(p.d)) }
func (p *rig65) notes(kind string) []SessionNotice {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []SessionNotice
	for _, n := range p.notices {
		if n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}
func (p *rig65) token() SessionToken {
	p.t.Helper()
	s := p.d.Snapshot()
	c := s.Core.Control.Capture
	if c.ID == 0 {
		p.t.Fatal("eligible interrupted recording was finished instead of resumed")
	}
	return s.CaptureIntents[c.ID].Token
}
func (p *rig65) seed(closed time.Time) (SessionToken, string) {
	p.t.Helper()
	id, err := p.d.Start(p.cfg)
	must65(p.t, err)
	token := p.token()
	if token.ID != id {
		p.t.Fatal("wrong accepted capture owner")
	}
	must65(p.t, p.d.Report(token, Started, ""))
	o, m := media65(0, 1000, "before-gap")
	must65(p.t, p.d.Segment(token, true, o))
	p.time(closed)
	must65(p.t, p.d.Segment(token, false, m))
	p.wait()
	return token, p.d.Snapshot().Directories[id]
}
func (p *rig65) resumed(previous SessionToken, dir string) SessionToken {
	p.t.Helper()
	p.wait()
	cs := p.e.list(session.StartMode)
	if len(cs) != 1 {
		p.t.Fatalf("launch must automatically resume exactly once; capture requests=%d, ends=%+v", len(cs), p.notes("end"))
	}
	token := p.token()
	s := p.d.Snapshot()
	if token.ID != previous.ID || token.Attempt != previous.Attempt+1 || token.Launch <= previous.Launch || s.Directories[token.ID] != dir || s.NextID != token.ID+1 || s.Core.Records[token.ID-1].Retries != token.Attempt-1 {
		p.t.Fatalf("recovery lost identity or counted attempt: old=%+v new=%+v", previous, token)
	}
	if cs[0].Config != p.cfg {
		p.t.Fatalf("resumed configuration %+v, want saved %+v", cs[0].Config, p.cfg)
	}
	if len(p.notes("end")) != 0 || len(movies65(p.t, p.out)) != 0 {
		p.t.Fatal("recovery joined or ended a recording that is still capturing")
	}
	return token
}
func (p *rig65) finish(token SessionToken) {
	p.t.Helper()
	if p.d.Snapshot().Core.Control.Capture.Mode == session.StartMode {
		must65(p.t, p.d.Report(token, Started, ""))
	}
	must65(p.t, p.d.Stop(token.ID, ""))
	must65(p.t, p.d.Report(token, Finished, ""))
	p.wait()
}
func (p *rig65) end(id int) SessionNotice {
	p.t.Helper()
	var ends []SessionNotice
	for _, n := range p.notes("end") {
		if n.ID == id {
			ends = append(ends, n)
		}
	}
	if len(ends) != 1 {
		p.t.Fatalf("want one end for %d, got %+v", id, ends)
	}
	return ends[0]
}
func (p *rig65) closed(id int) {
	p.t.Helper()
	p.wait()
	if len(p.e.list(session.StartMode))+len(p.e.list(session.StopMode)) != 0 {
		p.t.Fatal("ineligible relaunch called capture")
	}
	n := p.end(id)
	if n.Result.Outcome != session.Handed || len(movies65(p.t, p.out)) != 1 || p.d.Snapshot().Core.Records[id-1].Phase != session.Absent {
		p.t.Fatalf("recovery did not finish and acknowledge saved media: %+v", n)
	}
}
func read65(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must65(t, err)
	return b
}
func write65(t *testing.T, path string, b []byte) { t.Helper(); must65(t, os.WriteFile(path, b, 0600)) }
func json65(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	must65(t, err)
	write65(t, path, b)
}
func load65[T any](t *testing.T, path string) T {
	t.Helper()
	var v T
	must65(t, json.Unmarshal(read65(t, path), &v))
	return v
}

type sessionDisk65 struct {
	Records        map[int]session.Record `json:"records"`
	Directories    map[int]string         `json:"directories"`
	CaptureIntents map[int]CaptureIntent  `json:"captureIntents"`
	Ends           map[int]SessionNotice  `json:"ends"`
	NextID         int                    `json:"nextID"`
	Launch         uint64                 `json:"launch"`
}
type piecesDisk65 struct {
	Core         pieces.Recording           `json:"core"`
	Captures     []spool.CaptureRecord      `json:"captures"`
	Closures     map[int]spool.PieceClosure `json:"closures"`
	LastClosedAt time.Time                  `json:"lastClosedAt"`
	JoinedName   string                     `json:"joinedName"`
}

func (p *rig65) saved() sessionDisk65 {
	return load65[sessionDisk65](p.t, filepath.Join(p.root, "session.json"))
}
func pieces65(t *testing.T, dir string) piecesDisk65 {
	return load65[piecesDisk65](t, filepath.Join(dir, "pieces.json"))
}
func movies65(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	must65(t, err)
	var out []string
	for _, e := range es {
		n := e.Name()
		if !e.IsDir() && strings.HasSuffix(n, ".mp4") && n != "init.mp4" && !strings.HasPrefix(n, ".") && !strings.HasPrefix(n, "piece-") {
			out = append(out, n)
		}
	}
	return out
}
func quiet65(t *testing.T, p *rig65) {
	t.Helper()
	must65(t, p.open(SessionOptions{}, false))
	p.wait()
	if len(p.e.list(session.StartMode))+len(p.e.list(session.StopMode))+len(p.notes("end")) != 0 || len(movies65(t, p.out)) != 1 {
		t.Fatal("closed recording revived or repeated its end or delivery")
	}
}

// Synthetic structurally valid two-track fragmented MP4. Both tracks have a
// 1000 Hz scale, so expected decode ticks are independent integer arithmetic.
func word65(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
func box65(kind string, parts ...[]byte) []byte {
	b := bytes.Join(parts, nil)
	return bytes.Join([][]byte{word65(uint32(8 + len(b))), []byte(kind), b}, nil)
}
func full65(flags uint32, parts ...[]byte) []byte {
	return append(word65(flags), bytes.Join(parts, nil)...)
}
func media65(decode, duration uint32, payload string) ([]byte, []byte) {
	var tracks, defaults []byte
	for id := uint32(1); id <= 2; id++ {
		tk := box65("tkhd", full65(3, make([]byte, 8), word65(id), word65(0), word65(0), make([]byte, 60)))
		md := box65("mdhd", full65(0, make([]byte, 8), word65(1000), word65(0), word65(0)))
		handler, kind, prefix, codec := "vide", "avc1", make([]byte, 78), box65("avcC", []byte{1, 66, 0, 30, 255, 225, 0, 1, 103, 1, 0, 1, 104})
		if id == 2 {
			handler, kind, prefix, codec = "soun", "mp4a", make([]byte, 28), box65("esds", full65(0, []byte{3, 1, 0}))
		}
		binary.BigEndian.PutUint16(prefix[6:], 1)
		sd := box65("stsd", full65(0, word65(1), box65(kind, prefix, codec)))
		tr := box65("trak", tk, box65("mdia", md, box65("hdlr", full65(0, word65(0), []byte(handler), make([]byte, 12), []byte("fixture\x00"))), box65("minf", box65("stbl", sd))))
		tracks = append(tracks, tr...)
		defaults = append(defaults, box65("trex", full65(0, word65(id), word65(1), word65(0), word65(0), word65(0)))...)
	}
	o := bytes.Join([][]byte{box65("ftyp", []byte("iso6"), word65(0), []byte("iso6mp41")), box65("moov", box65("mvhd", full65(0, make([]byte, 8), word65(1000), word65(0), make([]byte, 80))), tracks, box65("mvex", defaults))}, nil)
	moof := func(offset uint32) []byte {
		var trafs []byte
		for id := uint32(1); id <= 2; id++ {
			tfhd := box65("tfhd", full65(0x020018, word65(id), word65(duration), word65(uint32(len(payload)))))
			tfdt := box65("tfdt", full65(0x01000000, binary.BigEndian.AppendUint64(nil, uint64(decode))))
			trun := box65("trun", full65(1, word65(1), word65(offset+(id-1)*uint32(len(payload)))))
			trafs = append(trafs, box65("traf", tfhd, tfdt, trun)...)
		}
		return box65("moof", box65("mfhd", full65(0, word65(1))), trafs)
	}
	m := bytes.Join([][]byte{moof(uint32(len(moof(0)) + 8)), box65("mdat", []byte(payload+payload))}, nil)
	return o, m
}
func decode65(t *testing.T, b []byte) []uint64 {
	t.Helper()
	var out []uint64
	var walk func([]byte)
	walk = func(data []byte) {
		for len(data) > 0 {
			if len(data) < 8 {
				t.Fatal("short joined box")
			}
			n := int(binary.BigEndian.Uint32(data))
			if n < 8 || n > len(data) {
				t.Fatal("invalid joined box length")
			}
			kind := string(data[4:8])
			body := data[8:n]
			if kind == "moof" || kind == "traf" {
				walk(body)
			}
			if kind == "tfdt" {
				if len(body) < 8 {
					t.Fatal("short tfdt")
				}
				if body[0] == 1 {
					if len(body) < 12 {
						t.Fatal("short tfdt64")
					}
					out = append(out, binary.BigEndian.Uint64(body[4:]))
				} else {
					out = append(out, uint64(binary.BigEndian.Uint32(body[4:])))
				}
			}
			data = data[n:]
		}
	}
	walk(b)
	return out
}

func TestRelaunch65Recency(t *testing.T) {
	for _, age := range []time.Duration{0, 10*time.Minute - time.Nanosecond, 10 * time.Minute, 10*time.Minute + time.Nanosecond, -time.Nanosecond} {
		p := new65(t)
		// A long meeting with a newly closed piece is just as eligible.
		closed := epoch65.Add(3 * time.Hour)
		old, dir := p.seed(closed)
		original := read65(t, filepath.Join(dir, "piece-000001.mp4"))
		p.time(closed.Add(age))
		must65(t, p.open(SessionOptions{}, false))
		p.wait()
		if age >= 0 && age <= 10*time.Minute {
			token := p.resumed(old, dir)
			p.finish(token)
		} else {
			p.closed(old.ID)
			if !strings.Contains(strings.ToLower(p.end(old.ID).Text), "resum") && !strings.Contains(strings.ToLower(p.end(old.ID).Text), "continu") {
				t.Fatal("ineligible recording has no explanation of why it was not continued")
			}
		}
		if !bytes.Equal(original, read65(t, filepath.Join(dir, "piece-000001.mp4"))) {
			t.Fatal("recovery changed closed media")
		}
		p.time(closed.Add(time.Minute))
		quiet65(t, p)
	}
}

func TestRelaunch65TargetsAndEvidence(t *testing.T) {
	for _, scenario := range []string{"same-area", "missing-display", "area-off", "window", "no-piece", "old-evidence"} {
		p := new65(t)
		p.displays[0].Main, p.displays[1].Main = false, true
		p.app.Displays(p.displays)
		p.cfg.Target = Target{Display: "B", Area: Area{X: 100, Y: 100, Width: 1000, Height: 800}}
		if scenario == "window" {
			p.cfg.Target = Target{Window: true}
		}
		old, dir := p.seed(epoch65.Add(time.Second))
		if scenario == "no-piece" {
			// Use a genuinely accepted capture without any closed publication.
			p.finish(old)
			p.time(epoch65.Add(2 * time.Second))
			id, err := p.d.Start(p.cfg)
			must65(t, err)
			old = p.token()
			dir = p.d.Snapshot().Directories[id]
			must65(t, p.d.Report(old, Started, ""))
		}
		if scenario == "old-evidence" {
			for _, file := range []string{filepath.Join(p.root, "session.json"), filepath.Join(dir, "pieces.json")} {
				k := load65[map[string]json.RawMessage](t, file)
				k["version"] = json.RawMessage("1")
				for _, key := range []string{"captureIntents", "captures", "closures", "lastClosedAt", "pending"} {
					delete(k, key)
				}
				json65(t, file, k)
			}
		}
		p.displays = []Display{{ID: "A", Width: 1920, Height: 1080, Main: true}, {ID: "B", Width: 2560, Height: 1440}}
		if scenario == "missing-display" {
			p.displays = p.displays[:1]
		}
		if scenario == "area-off" {
			p.displays[1].Width = 600
		}
		// Future selection and the main screen do not select recovered capture.
		json65(t, p.settings, map[string]any{"display": "A"})
		p.time(epoch65.Add(30 * time.Second))
		must65(t, p.open(SessionOptions{}, false))
		p.wait()
		if scenario == "same-area" {
			token := p.resumed(old, dir)
			p.finish(token)
		} else if scenario == "no-piece" {
			n := p.end(old.ID)
			if !n.Result.Empty || len(p.e.list(session.StartMode)) != 0 {
				t.Fatal("capture without a closed piece resumed")
			}
		} else {
			p.closed(old.ID)
			if p.end(old.ID).Text == "" {
				t.Fatal("missing ineligibility explanation")
			}
		}
		quiet65(t, p)
	}
}

func TestRelaunch65AppLaunch(t *testing.T) {
	p := new65(t)
	old, dir := p.seed(epoch65.Add(time.Second))
	json65(t, p.settings, map[string]any{"display": "missing-future-selection"})
	p.time(epoch65.Add(20 * time.Second))
	p.fresh()
	// This is the native bridge's normal launch order. No UseSessions until
	// capture has actually been dispatched by Launched alone.
	p.app.Launched()
	deadline := time.Now().Add(3 * time.Second)
	for len(p.e.list(session.StartMode)) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cs := p.e.list(session.StartMode)
	if len(cs) != 1 || cs[0].Config != p.cfg {
		t.Fatalf("first ordinary launch did not resume saved capture: %+v", cs)
	}
	var err error
	p.d, err = p.app.UseSessions(SessionOptions{})
	must65(t, err)
	p.wait()
	token := p.token()
	if token.ID != old.ID || token.Attempt != 2 || p.d.Snapshot().Directories[old.ID] != dir {
		t.Fatal("App allocated a new recording on launch")
	}
	p.e.mu.Lock()
	on, open, note := p.e.on, p.e.choices.Open, p.e.note
	p.e.mu.Unlock()
	if !on || open || (!strings.Contains(strings.ToLower(note), "recover") && !strings.Contains(strings.ToLower(note), "restart")) {
		t.Fatal("App does not show recovery as an active recording with locked selection")
	}
	p.app.Launched()
	p.app.Menu(Start)
	if len(p.e.list(session.StartMode)) != 1 {
		t.Fatal("repeated launch or Start overlapped recovery")
	}
	p.app.Event(Started, "")
	p.time(epoch65.Add(25 * time.Second))
	o, m := media65(0, 1000, "after-App-launch")
	p.app.Segment(true, o)
	p.time(epoch65.Add(26 * time.Second))
	p.app.Segment(false, m)
	p.e.mu.Lock()
	note = p.e.note
	p.e.mu.Unlock()
	if !strings.Contains(note, "24s") {
		t.Fatalf("App did not show measured recovery gap: %q", note)
	}
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	p.wait()
	if len(movies65(t, p.out)) != 1 {
		t.Fatal("App did not deliver one resumed recording")
	}
	p.time(epoch65.Add(time.Minute))
	p.app.Menu(Start)
	cs = p.e.list(session.StartMode)
	if len(cs) != 2 || cs[1].Config.Target != (Target{Display: "A"}) {
		t.Fatal("normal future Start lost its main-display fallback")
	}
	p.app.Event(Started, "")
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	p.wait()
}

func TestRelaunch65Disk(t *testing.T) {
	for _, free := range []int64{line65, 15_000_000_000, line65 - 1, -1, -2} {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		p.time(epoch65.Add(time.Minute))
		var reads atomic.Int32
		opts := SessionOptions{FreeSpace: func(root string) (int64, error) {
			if root != p.root {
				t.Error("recovery queried a filesystem other than the spool")
			}
			reads.Add(1)
			if free == -2 {
				return 0, errors.New("disk query unavailable")
			}
			return free, nil
		}}
		must65(t, p.open(opts, false))
		p.wait()
		if free >= line65 {
			token := p.resumed(old, dir)
			if reads.Load() != 1 {
				t.Fatalf("recovery needs one fresh continuation reading, got %d", reads.Load())
			}
			must65(t, p.d.Report(token, Started, ""))
			p.time(epoch65.Add(62 * time.Second))
			o, m := media65(0, 1000, "resumed-with-room")
			must65(t, p.d.Segment(token, true, o))
			must65(t, p.d.Segment(token, false, m))
			p.finish(token)
			if _, err := p.d.Start(p.cfg); err == nil {
				t.Fatal("a new Start below 20 GB used the continuation threshold")
			}
		} else {
			p.closed(old.ID)
			if reads.Load() != 1 || !strings.Contains(strings.ToLower(p.end(old.ID).Text), "disk") {
				t.Fatal("unsafe recovery reading was bypassed or lost its reason")
			}
		}
		quiet65(t, p)
	}
	p := new65(t)
	old, _ := p.seed(epoch65.Add(time.Second))
	must65(t, p.d.Stop(old.ID, "automatic disk Stop kept verbatim"))
	var reads atomic.Int32
	must65(t, p.open(SessionOptions{FreeSpace: func(string) (int64, error) { reads.Add(1); return 0, errors.New("unavailable") }}, false))
	p.closed(old.ID)
	if reads.Load() != 0 || !strings.Contains(p.end(old.ID).Text, "automatic disk Stop kept verbatim") {
		t.Fatal("saved Stop was replaced or needed a recovery disk reading")
	}
}

func TestRelaunch65Cancellation(t *testing.T) {
	for _, mode := range []string{"permission-stop", "permission-quit", "disk-stop", "disk-quit", "failed-start"} {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		p.time(epoch65.Add(time.Minute))
		entered, release := make(chan SessionToken, 1), make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer func() {
			unblock()
			if p.d != nil {
				_ = wait65(p.d)
			}
		}()
		opts := SessionOptions{}
		if strings.HasPrefix(mode, "permission") {
			opts.Preflight = func(tok SessionToken, _ Config) { entered <- tok }
		}
		if strings.HasPrefix(mode, "disk") {
			opts.FreeSpace = func(string) (int64, error) { entered <- SessionToken{}; <-release; return line65, nil }
		}
		must65(t, p.open(opts, false))
		if mode == "failed-start" {
			token := p.resumed(old, dir)
			must65(t, p.d.Report(token, Failed, "replacement encoder refused"))
			p.wait()
			if len(p.e.list(session.StartMode)) != 1 || !strings.Contains(p.end(old.ID).Text, "replacement encoder refused") {
				t.Fatal("failed replacement startup retried or lost its reason")
			}
		} else {
			var token SessionToken
			select {
			case token = <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("eligible recovery never reached its disk or permission seam")
			}
			done := make(chan error, 1)
			go func() {
				if strings.HasSuffix(mode, "quit") {
					done <- p.d.Quit()
				} else {
					done <- p.d.Stop(old.ID, "cancelled recovery")
				}
			}()
			select {
			case err := <-done:
				must65(t, err)
			case <-time.After(time.Second):
				unblock()
				t.Fatal("Stop/Quit waited for recovery preflight")
			}
			if strings.HasPrefix(mode, "disk") {
				unblock()
			} else {
				must65(t, p.d.Ready(token, nil))
			}
			p.closed(old.ID)
			if strings.HasSuffix(mode, "quit") {
				p.e.mu.Lock()
				quits := p.e.quits
				p.e.mu.Unlock()
				if quits != 1 {
					t.Fatal("Quit did not drain and quit once")
				}
			}
		}
		quiet65(t, p)
	}
}

func TestRelaunch65Attempts(t *testing.T) {
	p := new65(t)
	first, dir := p.seed(epoch65.Add(time.Second))
	p.time(epoch65.Add(10 * time.Second))
	must65(t, p.open(SessionOptions{}, false))
	current := p.resumed(first, dir)
	var tokens = []SessionToken{first, current}
	for attempt := 2; attempt <= 4; attempt++ {
		must65(t, p.d.Report(current, Started, ""))
		p.time(epoch65.Add(time.Duration(attempt*10) * time.Second))
		o, m := media65(0, 1000, fmt.Sprintf("attempt-%d", attempt))
		must65(t, p.d.Segment(current, true, o))
		must65(t, p.d.Segment(current, false, m))
		beforeSession := read65(t, filepath.Join(p.root, "session.json"))
		beforePieces := read65(t, filepath.Join(dir, "pieces.json"))
		for _, old := range tokens[:len(tokens)-1] {
			must65(t, p.d.Report(old, Finished, "stale end"))
			must65(t, p.d.Ready(old, nil))
			must65(t, p.d.Segment(old, false, []byte("stale piece")))
		}
		if !bytes.Equal(beforeSession, read65(t, filepath.Join(p.root, "session.json"))) || !bytes.Equal(beforePieces, read65(t, filepath.Join(dir, "pieces.json"))) {
			t.Fatal("stale launch token changed current work")
		}
		if attempt == 2 {
			must65(t, p.d.Report(current, Failed, "in-process interruption"))
			p.wait()
			current = p.token()
			if current.Attempt != 3 || current.Launch != tokens[1].Launch {
				t.Fatal("in-process restart did not share the launch allowance")
			}
			tokens = append(tokens, current)
		} else if attempt == 3 {
			p.time(epoch65.Add(35 * time.Second))
			must65(t, p.open(SessionOptions{}, false))
			current = p.resumed(current, dir)
			tokens = append(tokens, current)
		} else {
			must65(t, p.d.Report(current, Failed, "fourth capture ended"))
			p.wait()
		}
	}
	if n := p.end(first.ID); n.Result.Outcome != session.Handed || !strings.Contains(n.Text, "3") {
		t.Fatal("three cumulative restarts did not finish once with an explanation")
	}
	if pieces65(t, dir).Core.Meta.NextNumber != 5 {
		t.Fatal("relaunch reset global piece numbering")
	}
	quiet65(t, p)
}

func TestRelaunch65Timeline(t *testing.T) {
	p := new65(t)
	first, dir := p.seed(epoch65.Add(time.Second))
	originals := map[string][]byte{"piece-000001.mp4": read65(t, filepath.Join(dir, "piece-000001.mp4"))}
	p.time(epoch65.Add(5 * time.Second))
	must65(t, p.open(SessionOptions{}, false))
	token := p.resumed(first, dir)
	for attempt := 2; attempt <= 4; attempt++ {
		must65(t, p.d.Report(token, Started, ""))
		p.time(epoch65.Add(time.Duration(attempt*5) * time.Second))
		o, m := media65(0, 1000, fmt.Sprintf("timeline-%d", attempt))
		if attempt == 3 {
			at := bytes.Index(o, []byte("avcC"))
			o[at+5] ^= 1
		}
		must65(t, p.d.Segment(token, true, o))
		p.time(epoch65.Add(time.Duration(attempt*5+1) * time.Second))
		must65(t, p.d.Segment(token, false, m))
		name := fmt.Sprintf("piece-%06d.mp4", attempt)
		originals[name] = read65(t, filepath.Join(dir, name))
		if attempt < 4 {
			must65(t, p.d.Report(token, Failed, "interrupted again"))
			token = p.token()
		}
	}
	// Pause after the durable end display, before acknowledgement.
	p.setBoundary(func(point string) error {
		if point == "after-display" {
			return cut65
		}
		return nil
	})
	must65(t, p.d.Stop(first.ID, ""))
	_ = p.d.Report(token, Finished, "")
	if err := wait65(p.d); !errors.Is(err, cut65) {
		t.Fatalf("no cut at saved end: %v", err)
	}
	pending := p.saved().Ends[first.ID]
	if pending.Kind != "end" || pending.Gaps[3] != 1000 {
		t.Fatalf("incompatible capture did not retain its saved omission: %+v", pending)
	}
	for _, gap := range []string{"9s", "4s"} {
		if !strings.Contains(pending.Text, gap) {
			t.Fatalf("saved end lost gap %s: %s", gap, pending.Text)
		}
	}
	k := pieces65(t, dir)
	file := filepath.Join(p.out, k.JoinedName)
	movie := read65(t, file)
	if got := decode65(t, movie); !reflect.DeepEqual(got, []uint64{0, 0, 10000, 10000, 20000, 20000}) {
		t.Fatalf("both tracks must retain recording offsets: %v", got)
	}
	if bytes.Count(movie, []byte("moov")) != 1 || len(movies65(t, p.out)) != 1 {
		t.Fatal("joined captures contain multiple openings or files")
	}
	info, err := os.Stat(file)
	must65(t, err)
	must65(t, p.open(SessionOptions{}, false))
	p.wait()
	if n := p.end(first.ID); !reflect.DeepEqual(n, pending) {
		t.Fatal("relaunch changed pending end words, gaps or result")
	}
	after, err := os.Stat(file)
	must65(t, err)
	if !os.SameFile(info, after) {
		t.Fatal("relaunch republished delivered file")
	}
	for name, want := range originals {
		if !bytes.Equal(want, read65(t, filepath.Join(dir, name))) {
			t.Fatalf("closed original changed: %s", name)
		}
	}
	quiet65(t, p)
}

func TestRelaunch65Publication(t *testing.T) {
	for _, point := range []string{"pieces/1/after-write-piece", "pieces/1/after-publish-piece"} {
		p := new65(t)
		old, dir := p.seed(epoch65.Add(time.Second))
		original := read65(t, filepath.Join(dir, "piece-000001.mp4"))
		p.setBoundary(func(at string) error {
			if at == point {
				return cut65
			}
			return nil
		})
		p.time(epoch65.Add(20 * time.Second))
		_, m := media65(1000, 1000, "named-or-open")
		if err := p.d.Segment(old, false, m); !errors.Is(err, cut65) {
			t.Fatalf("publication cut did not happen: %v", err)
		}
		// At launch piece 1 is old, but the named publication is still recent.
		launch := epoch65.Add(10*time.Minute + 10*time.Second)
		if strings.Contains(point, "write") {
			launch = epoch65.Add(10*time.Minute + time.Second)
		}
		p.time(launch)
		var moved atomic.Bool
		opts := SessionOptions{Boundary: func(at string) error {
			if strings.HasPrefix(at, "pieces/") && moved.CompareAndSwap(false, true) {
				p.time(launch.Add(2 * time.Minute))
			}
			return nil
		}}
		must65(t, p.open(opts, false))
		token := p.resumed(old, dir)
		k := pieces65(t, dir)
		count, closed := 1, epoch65.Add(time.Second)
		if strings.Contains(point, "publish") {
			count, closed = 2, epoch65.Add(20*time.Second)
		}
		if k.Core.Meta.NextNumber != count+1 || !k.LastClosedAt.Equal(closed) || len(k.Closures) != count {
			t.Fatal("reconciliation lost original publication time or renumbered a closed piece")
		}
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf(".piece-%06d.mp4.part", count+1))); !os.IsNotExist(err) {
			t.Fatal("open unnamed tail survived recovery")
		}
		p.finish(token)
		if !bytes.Equal(original, read65(t, filepath.Join(dir, "piece-000001.mp4"))) {
			t.Fatal("reconciliation changed closed bytes")
		}
		quiet65(t, p)
	}
}
