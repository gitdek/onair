package spool_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gitdek/onair/internal/mp4"
	"github.com/gitdek/onair/internal/spool"
)

// Proposed public contract:
//
//	type Capture struct {
//	    FirstPiece int
//	    Opening []byte
//	    OffsetTicks uint64
//	    OffsetTimescale uint32
//	}
//
//	type CaptureJoinPreparation struct {
//	    Omitted, DurationsMS []int
//	    EndTicks uint64
//	    EndTimescale uint32
//	}
//
// func (*Stager) PrepareCaptureJoin(dst string, inventory []int,
//
//	captures []Capture) (CaptureJoinPreparation, error)
//
// Capture boundaries are positive and strictly increasing, beginning at 1;
// a boundary applies through the piece before the next boundary, even if
// that boundary's piece is absent from the requested inventory. Inventory is
// positive, strictly increasing and nonempty. Every offset has a nonzero
// timescale. The first supplied opening is canonical, independently of which
// pieces are readable; a later incompatible opening never replaces it.
//
// Offsets are absolute rational seconds supplied by the caller, not durations
// to accumulate here. Convert each offset once to each track's ticks, rounding
// upward only when necessary (less than one track tick), and add that same
// value to every tfdt of that capture. Do not subtract its first tfdt: priming
// and existing A/V differences are intentional. The caller supplies preceding
// recording endpoint + measured interruption; this layer reads no wall clock.
//
// EndTicks/EndTimescale is an exact rational maximum of usable shifted
// (tfdt + sample durations) endpoints across requested inputs, including
// omitted inputs whose timing remains usable. It is not the sum of rounded
// DurationsMS. Fractions may be reduced. No usable representable endpoint is
// signalled by EndTimescale == 0, never by inventing a 4000 ms endpoint.
// Overflowing/unusable timing contributes no endpoint; it cannot wrap.
//
// Helpers use reflection ONLY to bind the new method/struct types. Missing API
// is a completed assertion failure on the base; no implementation is supplied.
type capture54 struct {
	FirstPiece      int
	Opening         []byte
	OffsetTicks     uint64
	OffsetTimescale uint32
}
type report54 struct {
	Omitted, DurationsMS []int
	EndTicks             uint64
	EndTimescale         uint32
}

func prepare54(t *testing.T, s *spool.Stager, dst string, ns []int, cs []capture54) (report54, error) {
	t.Helper()
	m := reflect.ValueOf(s).MethodByName("PrepareCaptureJoin")
	if !m.IsValid() {
		t.Fatal("Stager.PrepareCaptureJoin is missing: explicit capture openings and timeline offsets are required")
	}
	mt := m.Type()
	if mt.NumIn() != 3 || mt.In(0) != reflect.TypeOf("") || mt.In(1) != reflect.TypeOf([]int{}) || mt.In(2).Kind() != reflect.Slice || mt.In(2).Elem().Kind() != reflect.Struct || mt.NumOut() != 2 || mt.Out(0).Kind() != reflect.Struct || mt.Out(1) != reflect.TypeOf((*error)(nil)).Elem() {
		t.Fatal("PrepareCaptureJoin must take (string, []int, []Capture) and return (CaptureJoinPreparation, error)")
	}
	arg := reflect.MakeSlice(mt.In(2), len(cs), len(cs))
	for i, c := range cs {
		for name, value := range map[string]any{"FirstPiece": c.FirstPiece, "Opening": c.Opening, "OffsetTicks": c.OffsetTicks, "OffsetTimescale": c.OffsetTimescale} {
			f, v := arg.Index(i).FieldByName(name), reflect.ValueOf(value)
			if !f.IsValid() || !f.CanSet() || f.Type() != v.Type() {
				t.Fatalf("Capture.%s has the wrong type", name)
			}
			f.Set(v)
		}
	}
	out := m.Call([]reflect.Value{reflect.ValueOf(dst), reflect.ValueOf(ns), arg})
	var r report54
	for name, ptr := range map[string]any{"Omitted": &r.Omitted, "DurationsMS": &r.DurationsMS, "EndTicks": &r.EndTicks, "EndTimescale": &r.EndTimescale} {
		f, v := out[0].FieldByName(name), reflect.ValueOf(ptr).Elem()
		if !f.IsValid() || !f.CanInterface() || f.Type() != v.Type() {
			t.Fatalf("CaptureJoinPreparation.%s has the wrong type", name)
		}
		v.Set(f)
	}
	var err error
	if !out[1].IsNil() {
		err = out[1].Interface().(error)
	}
	return r, err
}

func cat54(bs ...[]byte) []byte { return bytes.Join(bs, nil) }
func u54(n uint32) []byte       { return binary.BigEndian.AppendUint32(nil, n) }
func q54(n uint64) []byte       { return binary.BigEndian.AppendUint64(nil, n) }
func box54(k string, bs ...[]byte) []byte {
	b := cat54(bs...)
	return cat54(u54(uint32(8+len(b))), []byte(k), b)
}
func full54(v byte, flags uint32, bs ...[]byte) []byte {
	return cat54([]byte{v, byte(flags >> 16), byte(flags >> 8), byte(flags)}, cat54(bs...))
}

type track54 struct {
	id, scale, duration, size, sampleFlags, description uint32
	handler, codec                                      string
	width, height, channels, bits                       uint16
	rate                                                uint32
	config                                              []byte
}

func tracks54() []track54 {
	return []track54{
		{id: 1, scale: 600, duration: 1, size: 2, description: 1, handler: "vide", codec: "avc1", width: 1920, height: 1080, config: []byte{1, 66, 0, 30, 255, 225, 0, 4, 103, 66, 0, 30, 1, 0, 2, 104, 0}},
		{id: 2, scale: 48000, duration: 80, size: 2, description: 1, handler: "soun", codec: "mp4a", channels: 2, bits: 16, rate: 48000, config: full54(0, 0, []byte{3, 25, 0, 2, 0, 4, 17, 64, 21, 0, 0, 0, 0, 1, 244, 0, 0, 1, 244, 0, 5, 2, 17, 144, 6, 1, 2})},
	}
}

// Real ISO boxes with two sample descriptions, edit lists, mvex defaults and
// independent movie/track/media creation and modification times. No decoder is
// needed; the samples are sentinel bytes whose addresses can be checked.
func opening54(ts []track54, stamp uint64, version byte, padding int) []byte {
	times, zero := cat54(u54(uint32(stamp)), u54(uint32(stamp+1))), u54(0)
	if version == 1 {
		times, zero = cat54(q54(stamp), q54(stamp+1)), q54(0)
	}
	matrix := cat54(u54(0x10000), u54(0), u54(0), u54(0), u54(0x10000), u54(0), u54(0), u54(0), u54(0x40000000))
	mvhd := box54("mvhd", full54(version, 0, times, u54(600), zero, u54(0x10000), []byte{1, 0}, make([]byte, 10), matrix, make([]byte, 24), u54(3)))
	parts, defaults := [][]byte{mvhd}, [][]byte{}
	for _, tr := range ts {
		volume := []byte{0, 0}
		if tr.handler == "soun" {
			volume = []byte{1, 0}
		}
		tkhd := box54("tkhd", full54(version, 3, times, u54(tr.id), u54(0), zero, make([]byte, 12), volume, []byte{0, 0}, matrix, u54(uint32(tr.width)<<16), u54(uint32(tr.height)<<16)))
		mdhd := box54("mdhd", full54(version, 0, times, u54(tr.scale), zero, []byte{0x55, 0xc4, 0, 0}))
		hdlr := box54("hdlr", full54(0, 0, u54(0), []byte(tr.handler), make([]byte, 12), []byte("capture fixture\x00")))
		base := cat54(make([]byte, 6), []byte{0, 1})
		var entry, mediaHeader []byte
		if tr.handler == "vide" {
			dims := binary.BigEndian.AppendUint16(nil, tr.width)
			dims = binary.BigEndian.AppendUint16(dims, tr.height)
			entry = box54(tr.codec, base, make([]byte, 16), dims, u54(0x480000), u54(0x480000), u54(0), []byte{0, 1}, make([]byte, 32), []byte{0, 24, 255, 255}, box54("avcC", tr.config))
			mediaHeader = box54("vmhd", full54(0, 1, make([]byte, 8)))
		} else {
			format := binary.BigEndian.AppendUint16(nil, tr.channels)
			format = binary.BigEndian.AppendUint16(format, tr.bits)
			entry = box54(tr.codec, base, make([]byte, 8), format, make([]byte, 4), u54(tr.rate<<16), box54("esds", tr.config))
			mediaHeader = box54("smhd", full54(0, 0, make([]byte, 4)))
		}
		stbl := box54("stbl", box54("stsd", full54(0, 0, u54(1), entry)), box54("stts", full54(0, 0, u54(0))), box54("stsc", full54(0, 0, u54(0))), box54("stsz", full54(0, 0, u54(0), u54(0))), box54("stco", full54(0, 0, u54(0))))
		dinf := box54("dinf", box54("dref", full54(0, 0, u54(1), box54("url ", full54(0, 1)))))
		// Identical edit setup must remain byte-for-byte in the canonical moov.
		edts := box54("edts", box54("elst", full54(0, 0, u54(1), u54(0), u54(0), []byte{0, 1, 0, 0})))
		parts = append(parts, box54("trak", tkhd, edts, box54("mdia", mdhd, hdlr, box54("minf", mediaHeader, dinf, stbl))))
		defaults = append(defaults, box54("trex", full54(0, 0, u54(tr.id), u54(tr.description), u54(tr.duration), u54(tr.size), u54(tr.sampleFlags))))
	}
	parts = append(parts, box54("mvex", defaults...))
	op := cat54(box54("ftyp", []byte("iso6"), u54(0), []byte("iso6mp41")), box54("moov", parts...))
	if padding != 0 {
		op = append(op, box54("free", make([]byte, padding))...)
	}
	return op
}

type frag54 struct {
	v, a         uint64
	version      byte
	mode         string // moof, absolute, implicit
	toEnd, large bool
	video, audio string // two bytes per sample
	inheritFlags bool
}

func fragment54(at int, c frag54) []byte {
	header := 8
	if c.large {
		header = 16
	}
	makeMoof := func(length int) []byte {
		parts := [][]byte{box54("mfhd", full54(0, 0, u54(1)))}
		for i, dt := range []uint64{c.v, c.a} {
			flags, fields := uint32(0x020000), u54(uint32(i+1))
			if c.mode == "absolute" {
				flags = 1
				fields = cat54(fields, q54(uint64(at+length+header+2*i+2)))
			} else if c.mode == "implicit" {
				flags = 0
			}
			time := full54(0, 0, u54(uint32(dt)))
			if c.version == 1 {
				time = full54(1, 0, q54(dt))
			}
			runFlags, run := uint32(0x805), u54(1) // first-sample flags, signed composition offset
			offset := int32(length + header + 2*i)
			if c.mode == "absolute" {
				offset = -2
			}
			if c.mode == "implicit" && i == 1 {
				runFlags &^= 1
			} else {
				run = cat54(run, u54(uint32(offset)))
			}
			cto := int32(-1)
			if i == 1 {
				cto = 2
			}
			if c.inheritFlags {
				runFlags &^= 4
			} else {
				run = cat54(run, u54(0x02000000))
			}
			run = cat54(run, u54(uint32(cto)))
			parts = append(parts, box54("traf", box54("tfhd", full54(0, flags, fields)), box54("tfdt", time), box54("trun", full54(1, runFlags, run))))
		}
		return box54("moof", parts...)
	}
	moof := makeMoof(len(makeMoof(0)))
	payload := []byte(c.video + c.audio)
	mdat := box54("mdat", payload)
	if c.large {
		mdat = cat54(u54(1), []byte("mdat"), q54(uint64(16+len(payload))), payload)
	} else if c.toEnd {
		mdat = cat54(u54(0), []byte("mdat"), payload)
	}
	return cat54(moof, mdat)
}
func piece54(op []byte, fs ...frag54) []byte {
	b := bytes.Clone(op)
	for _, f := range fs {
		b = append(b, fragment54(len(b), f)...)
	}
	return b
}
func basic54(v, a uint64, label string) frag54 {
	return frag54{v: v, a: a, version: 1, mode: "moof", video: label + "v", audio: label + "a"}
}

type atom54 struct {
	kind             string
	start, body, end int
}

func atoms54(t *testing.T, b []byte, lo, hi int) []atom54 {
	t.Helper()
	var out []atom54
	for at := lo; at < hi; {
		if hi-at < 8 {
			t.Fatal("short box header in prepared output")
		}
		n, body := uint64(binary.BigEndian.Uint32(b[at:])), at+8
		if n == 0 {
			t.Fatal("prepared box can swallow following captures")
		}
		if n == 1 {
			if hi-at < 16 {
				t.Fatal("short extended box header")
			}
			n, body = binary.BigEndian.Uint64(b[at+8:]), at+16
		}
		if n < uint64(body-at) || n > uint64(hi-at) {
			t.Fatal("prepared box has invalid parent/child size")
		}
		out = append(out, atom54{string(b[at+4 : at+8]), at, body, at + int(n)})
		at += int(n)
	}
	return out
}

type sample54 struct {
	id      uint32
	decode  uint64
	version byte
	cto     int32
	flags   uint32
	payload string
}

// This parser does not call the production inspector to verify transformed
// times or addresses. It resolves tfhd/trun bases in the FINAL byte layout and
// requires each track to address its own sentinel bytes in that moof's mdat.
func samples54(t *testing.T, data, canonical []byte) []sample54 {
	t.Helper()
	if !bytes.HasPrefix(data, canonical) {
		t.Fatal("canonical opening or priming edits changed")
	}
	all := atoms54(t, data, 0, len(data))
	moovs, ftyps := 0, 0
	var result []sample54
	for index, m := range all {
		if m.kind == "moov" {
			moovs++
		}
		if m.kind == "ftyp" {
			ftyps++
		}
		if m.kind != "moof" {
			continue
		}
		if index+1 >= len(all) || all[index+1].kind != "mdat" {
			t.Fatal("fragment lost its media box")
		}
		mdat := all[index+1]
		implicit := int64(m.start)
		for _, traf := range atoms54(t, data, m.body, m.end) {
			if traf.kind != "traf" {
				continue
			}
			var hd, dt, run []byte
			for _, child := range atoms54(t, data, traf.body, traf.end) {
				b := data[child.body:child.end]
				switch child.kind {
				case "tfhd":
					hd = b
				case "tfdt":
					dt = b
				case "trun":
					run = b
				}
			}
			if len(hd) < 8 || len(dt) < 8 || len(run) < 16 {
				t.Fatal("missing or truncated track fragment fields")
			}
			base := implicit
			hflags := binary.BigEndian.Uint32(hd) & 0xffffff
			if hflags&0x020000 != 0 {
				base = int64(m.start)
			}
			if hflags&1 != 0 {
				if len(hd) < 16 || binary.BigEndian.Uint64(hd[8:]) > uint64(^uint64(0)>>1) {
					t.Fatal("unusable absolute base in output")
				}
				base = int64(binary.BigEndian.Uint64(hd[8:]))
			}
			decode := uint64(binary.BigEndian.Uint32(dt[4:]))
			if dt[0] == 1 {
				if len(dt) != 12 {
					t.Fatal("grown tfdt has wrong size")
				}
				decode = binary.BigEndian.Uint64(dt[4:])
			} else if dt[0] != 0 || len(dt) != 8 {
				t.Fatal("invalid tfdt version/size")
			}
			rflags, p, at := binary.BigEndian.Uint32(run)&0xffffff, 8, base
			if binary.BigEndian.Uint32(run[4:]) != 1 || run[0] != 1 || rflags&^uint32(0x805) != 0 || rflags&0x804 != 0x804 {
				t.Fatal("sample count, composition version or flags changed")
			}
			if rflags&1 != 0 {
				at += int64(int32(binary.BigEndian.Uint32(run[p:])))
				p += 4
			}
			if len(run) != p+8 || at < int64(mdat.body) || at+2 > int64(mdat.end) {
				t.Fatal("sample address no longer refers to its own payload")
			}
			result = append(result, sample54{binary.BigEndian.Uint32(hd[4:]), decode, dt[0], int32(binary.BigEndian.Uint32(run[p+4:])), binary.BigEndian.Uint32(run[p:]), string(data[at : at+2])})
			implicit = at + 2
		}
	}
	if moovs != 1 || ftyps != 1 {
		t.Fatalf("got %d movies and %d file headers, want one canonical opening", moovs, ftyps)
	}
	return result
}
func checkSamples54(t *testing.T, b, op []byte, fs []frag54) {
	t.Helper()
	got := samples54(t, b, op)
	if len(got) != 2*len(fs) {
		t.Fatalf("got %d samples, want %d", len(got), 2*len(fs))
	}
	for i, f := range fs {
		for j, want := range []sample54{{1, f.v, 0, -1, 0x02000000, f.video}, {2, f.a, 0, 2, 0x02000000, f.audio}} {
			g := got[2*i+j]
			if g.id != want.id || g.decode != want.decode || g.cto != want.cto || g.flags != want.flags || g.payload != want.payload || (g.decode > 1<<32-1 && g.version != 1) {
				t.Fatalf("fragment %d track %d: got %+v, want %+v", i, j+1, g, want)
			}
		}
	}
}
func endpoint54(t *testing.T, r report54, ticks uint64, scale uint32) {
	t.Helper()
	a := new(big.Int).Mul(new(big.Int).SetUint64(r.EndTicks), new(big.Int).SetUint64(uint64(scale)))
	b := new(big.Int).Mul(new(big.Int).SetUint64(ticks), new(big.Int).SetUint64(uint64(r.EndTimescale)))
	if r.EndTimescale == 0 || a.Cmp(b) != 0 {
		t.Fatalf("endpoint %d/%d, want exactly %d/%d, independent of rounded durations", r.EndTicks, r.EndTimescale, ticks, scale)
	}
}
func rec54(t *testing.T, op []byte, pieces map[int][]byte) *spool.Recording {
	t.Helper()
	r, err := spool.Create(t.TempDir(), "recording")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PutOpening(op); err != nil {
		t.Fatal(err)
	}
	for n, b := range pieces {
		write54(t, name54(r, n), b)
	}
	return r
}
func name54(r *spool.Recording, n int) string {
	return filepath.Join(r.Dir, fmt.Sprintf("piece-%06d.mp4", n))
}
func hidden54(dst string) string {
	return filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".part")
}
func write54(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
func read54(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func absent54(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s unexpectedly exists: %v", path, err)
	}
}
func originals54(t *testing.T, r *spool.Recording, op []byte, pieces map[int][]byte) {
	t.Helper()
	if !bytes.Equal(read54(t, filepath.Join(r.Dir, "init.mp4")), op) {
		t.Fatal("recording opening changed")
	}
	for n, b := range pieces {
		if !bytes.Equal(read54(t, name54(r, n)), b) {
			t.Fatalf("piece %d changed", n)
		}
	}
	if _, done := r.Done(); done {
		t.Fatal("staging decided recording finality")
	}
}

func TestCapture54TimelinesAndExactEndpoints(t *testing.T) {
	op := opening54(tracks54(), 1, 0, 0)
	op2 := opening54(tracks54(), 923, 1, 31)
	op3 := opening54(tracks54(), 445, 0, 7)
	first, next, middle, last := basic54(26, 0, "A"), basic54(27, 80, "B"), basic54(28, 160, "X"), basic54(29, 240, "C")
	bad := piece54(op, middle)
	bad = bad[:len(bad)-1]
	binary.BigEndian.PutUint32(bad[len(bad)-11:], 11) // valid box, one declared byte absent
	pieces := map[int][]byte{
		1: piece54(op, first, next), 2: bad, 3: piece54(op, last),
		4: piece54(op2, basic54(26, 0, "D")), 5: piece54(op3, basic54(26, 0, "E")),
	}
	r := rec54(t, op, pieces)
	s := r.Staging(spool.StageOptions{})
	cs := []capture54{{1, op, 0, 1}}
	before := filepath.Join(r.Dir, "first-capture.mp4")
	a, err := prepare54(t, s, before, []int{1, 2, 3}, cs)
	if err != nil || !reflect.DeepEqual(a.Omitted, []int{2}) || !reflect.DeepEqual(a.DurationsMS, []int{4, 2, 2}) {
		t.Fatalf("first capture: %+v, %v", a, err)
	}
	endpoint54(t, a, 30, 600)
	absent54(t, before)
	// This is the caller, not the joiner, adding a measured 1/8 second gap to
	// the exact endpoint. Summed per-piece milliseconds cannot produce this.
	cs = append(cs, capture54{4, op2, a.EndTicks*8 + uint64(a.EndTimescale), a.EndTimescale * 8})
	mid := filepath.Join(r.Dir, "two-captures.mp4")
	b, err := prepare54(t, s, mid, []int{1, 2, 3, 4}, cs)
	if err != nil {
		t.Fatal(err)
	}
	endpoint54(t, b, 132, 600)
	d := basic54(131, 8400, "D")
	checkSamples54(t, read54(t, hidden54(mid)), op, []frag54{first, next, last, d})
	// Another measured quarter second; a fresh capture still starts at its
	// own video priming offset, not at the audio's zero.
	cs = append(cs, capture54{5, op3, b.EndTicks*4 + uint64(b.EndTimescale), b.EndTimescale * 4})
	dst := filepath.Join(r.Dir, "three-captures.mp4")
	report, err := prepare54(t, s, dst, []int{1, 2, 3, 4, 5}, cs)
	if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{4, 2, 2, 2, 2}) {
		t.Fatalf("three captures: %+v, %v", report, err)
	}
	endpoint54(t, report, 309, 600)
	absent54(t, dst)
	prepared := read54(t, hidden54(dst))
	checkSamples54(t, prepared, op, []frag54{first, next, last, d, basic54(308, 22560, "E")})
	if err := s.PublishJoin(dst); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read54(t, dst), prepared) {
		t.Fatal("publication changed the prepared timeline")
	}
	for _, path := range []string{before, mid, dst} {
		if err := s.DiscardJoin(path); err != nil {
			t.Fatal(err)
		}
	}
	originals54(t, r, op, pieces)
	// Timing on an omitted final piece is still useful to the caller.
	badLast := piece54(op, basic54(99, 7000, "X"))
	badLast = badLast[:len(badLast)-1]
	binary.BigEndian.PutUint32(badLast[len(badLast)-11:], 11)
	write54(t, name54(r, 8), badLast)
	end, err := prepare54(t, s, filepath.Join(r.Dir, "omitted-end.mp4"), []int{1, 8}, []capture54{{1, op, 0, 1}})
	if err != nil || !reflect.DeepEqual(end.Omitted, []int{8}) {
		t.Fatalf("omitted endpoint: %+v, %v", end, err)
	}
	endpoint54(t, end, 100, 600)
	// The longest endpoint can belong to audio, and a nonintegral conversion
	// must round upward once rather than close the caller's measured gap.
	ts := tracks54()
	ts[1].duration = 1024
	audioOp := opening54(ts, 4, 0, 0)
	audioPieces := map[int][]byte{
		1: piece54(audioOp, basic54(26, 0, "A"), basic54(27, 1024, "B"), basic54(28, 2048, "C")),
		2: piece54(audioOp, basic54(26, 0, "D")),
	}
	ar := rec54(t, audioOp, audioPieces)
	as := ar.Staging(spool.StageOptions{})
	firstAudio, err := prepare54(t, as, filepath.Join(ar.Dir, "audio-end.mp4"), []int{1}, []capture54{{1, audioOp, 0, 1}})
	if err != nil || !reflect.DeepEqual(firstAudio.DurationsMS, []int{64}) {
		t.Fatalf("audio endpoint: %+v, %v", firstAudio, err)
	}
	endpoint54(t, firstAudio, 3072, 48000)
	quantized := filepath.Join(ar.Dir, "submillisecond-gap.mp4")
	if _, err := prepare54(t, as, quantized, []int{1, 2}, []capture54{{1, audioOp, 0, 1}, {2, audioOp, 3073, 48000}}); err != nil {
		t.Fatal(err)
	}
	checkSamples54(t, read54(t, hidden54(quantized)), audioOp, []frag54{basic54(26, 0, "A"), basic54(27, 1024, "B"), basic54(28, 2048, "C"), basic54(65, 3073, "D")})
}

func TestCapture54GrowthAndSampleAddresses(t *testing.T) {
	for _, mode := range []string{"moof", "absolute", "implicit"} {
		for _, shorter := range []bool{false, true} {
			padding1, padding2 := 0, 73
			if shorter {
				padding1, padding2 = 113, 0
			}
			op := opening54(tracks54(), 1, 0, padding1)
			op2 := opening54(tracks54(), 20, 0, padding2)
			f0 := basic54(26, 0, "A")
			f1, f2, f3 := basic54(26, 0, "B"), basic54(27, 80, "C"), basic54(28, 160, "D")
			f0.mode = mode
			f1.mode, f2.mode, f3.mode = mode, mode, mode
			f1.version, f2.version, f3.version = 0, 0, 0
			f1.large, f3.toEnd = true, true
			pieces := map[int][]byte{1: piece54(op, f0), 3: piece54(op2, f1, f2, f3)}
			// Confirm the fixture's declared sample bounds before exercising
			// transformation. The independent output walker is the oracle.
			for n, own := range map[int][]byte{1: op, 3: op2} {
				if _, err := mp4.Inspect(bytes.NewReader(pieces[n]), own); err != nil {
					t.Fatalf("%s fixture %d: %v", mode, n, err)
				}
			}
			r := rec54(t, op, pieces)
			const shift = uint64(1 << 33)
			dst := filepath.Join(r.Dir, "grown.mp4")
			report, err := prepare54(t, r.Staging(spool.StageOptions{}), dst, []int{1, 3}, []capture54{{1, op, 0, 1}, {2, op2, shift, 600}})
			if err != nil || len(report.Omitted) != 0 || !reflect.DeepEqual(report.DurationsMS, []int{2, 5}) {
				t.Fatalf("%s shorter=%v: %+v, %v", mode, shorter, report, err)
			}
			endpoint54(t, report, shift+29, 600)
			for _, f := range []*frag54{&f1, &f2, &f3} {
				f.v += shift
				f.a += shift * 80
			}
			joined := read54(t, hidden54(dst))
			checkSamples54(t, joined, op, []frag54{f0, f1, f2, f3})
			if _, err := mp4.Inspect(bytes.NewReader(joined), op); err != nil {
				t.Fatalf("joined bounds: %v", err)
			}
			absent54(t, dst)
			originals54(t, r, op, pieces)
		}
	}
	// A large numerator is not an overflow when division makes the result
	// representable. Also exercise growth of only the faster audio track.
	for _, numerator := range []uint64{1 << 32, 1 << 63} {
		op := opening54(tracks54(), 1, 0, 0)
		f := basic54(26, 0, "B")
		f.version = 0
		r := rec54(t, op, map[int][]byte{1: piece54(op, basic54(26, 0, "A")), 2: piece54(op, f)})
		dst := filepath.Join(r.Dir, "rational.mp4")
		report, err := prepare54(t, r.Staging(spool.StageOptions{}), dst, []int{1, 2}, []capture54{{1, op, 0, 1}, {2, op, numerator, 48000}})
		if err != nil || len(report.Omitted) != 0 {
			t.Fatalf("representable rational %d/48000 refused: %+v, %v", numerator, report, err)
		}
		videoShift := numerator/80 + 1 // both numerators have a remainder
		f.v, f.a = 26+videoShift, numerator
		checkSamples54(t, read54(t, hidden54(dst)), op, []frag54{basic54(26, 0, "A"), f})
		endpoint54(t, report, videoShift+27, 600)
	}
}

func TestCapture54IncompatibleSetupsAreOmissions(t *testing.T) {
	changes := []struct {
		name string
		edit func([]track54) []track54
		ms   int
	}{
		{"video dimensions", func(ts []track54) []track54 { ts[0].width = 1280; return ts }, 2},
		{"video codec config", func(ts []track54) []track54 { ts[0].config[3]++; return ts }, 2},
		{"video sample description", func(ts []track54) []track54 { ts[0].codec = "avc3"; return ts }, 2},
		{"video timescale", func(ts []track54) []track54 { ts[0].scale = 300; return ts }, 4},
		{"audio channels", func(ts []track54) []track54 { ts[1].channels = 1; return ts }, 2},
		{"audio sample size", func(ts []track54) []track54 { ts[1].bits = 24; return ts }, 2},
		{"audio format rate", func(ts []track54) []track54 { ts[1].rate = 44100; return ts }, 2},
		{"audio codec config", func(ts []track54) []track54 { ts[1].config[len(ts[1].config)-4] ^= 1; return ts }, 2},
		{"audio timescale", func(ts []track54) []track54 { ts[1].scale = 24000; return ts }, 4},
		{"track layout", func(ts []track54) []track54 {
			return append(ts, track54{id: 3, scale: 1000, handler: "soun", codec: "mp4a", channels: 1, bits: 16, rate: 48000, description: 1, config: ts[1].config})
		}, 2},
		{"inherited duration", func(ts []track54) []track54 { ts[0].duration = 150; return ts }, 250},
		{"inherited sample size", func(ts []track54) []track54 { ts[0].size = 0; return ts }, 2},
		{"inherited sample flags", func(ts []track54) []track54 { ts[0].sampleFlags = 0x01010000; return ts }, 2},
		{"inherited description index", func(ts []track54) []track54 { ts[0].description = 2; return ts }, 2},
	}
	for _, c := range changes {
		op := opening54(tracks54(), 1, 0, 0)
		foreign := opening54(c.edit(tracks54()), 400, 0, 17)
		later := opening54(tracks54(), 800, 1, 3)
		badFragment := basic54(26, 0, "X")
		badFragment.inheritFlags = c.name == "inherited sample flags"
		pieces := map[int][]byte{1: piece54(op, basic54(26, 0, "A")), 2: piece54(foreign, badFragment), 3: piece54(later, basic54(26, 0, "B"))}
		r := rec54(t, op, pieces)
		dst := filepath.Join(r.Dir, "compatible.mp4")
		report, err := prepare54(t, r.Staging(spool.StageOptions{}), dst, []int{1, 2, 3}, []capture54{{1, op, 0, 1}, {2, foreign, 1, 1}, {3, later, 2, 1}})
		if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{2, c.ms, 2}) {
			t.Fatalf("%s: %+v, %v", c.name, report, err)
		}
		checkSamples54(t, read54(t, hidden54(dst)), op, []frag54{basic54(26, 0, "A"), basic54(1226, 96000, "B")})
		absent54(t, dst)
		originals54(t, r, op, pieces)
	}
	// Neither a missing first capture nor an incompatible first readable
	// capture may promote a new canonical opening.
	op := opening54(tracks54(), 1, 0, 0)
	ts := tracks54()
	ts[1].channels = 1
	foreign := opening54(ts, 4, 0, 27)
	later := opening54(tracks54(), 8, 1, 9)
	pieces := map[int][]byte{2: piece54(foreign, basic54(26, 0, "X")), 3: piece54(later, basic54(26, 0, "A"))}
	r := rec54(t, op, pieces)
	dst := filepath.Join(r.Dir, "canonical.mp4")
	report, err := prepare54(t, r.Staging(spool.StageOptions{}), dst, []int{1, 2, 3}, []capture54{{1, op, 0, 1}, {2, foreign, 1, 1}, {3, later, 2, 1}})
	if err != nil || !reflect.DeepEqual(report.Omitted, []int{1, 2}) || !reflect.DeepEqual(report.DurationsMS, []int{4000, 2, 2}) {
		t.Fatalf("canonical opening after missing/incompatible capture: %+v, %v", report, err)
	}
	checkSamples54(t, read54(t, hidden54(dst)), op, []frag54{basic54(1226, 96000, "A")})
}

func TestCapture54MalformedAndOverflowingMedia(t *testing.T) {
	op := opening54(tracks54(), 1, 0, 0)
	good := piece54(op, basic54(26, 0, "X"))
	mutate := func(kind string, offset int, raw []byte) []byte {
		b := bytes.Clone(good)
		at := bytes.Index(b[len(op):], []byte(kind)) + len(op) + 4 + offset
		copy(b[at:], raw)
		return b
	}
	missingTime := bytes.Clone(good)
	copy(missingTime[bytes.Index(missingTime[len(op):], []byte("tfdt"))+len(op):], []byte("free"))
	audioOverflow := bytes.Clone(good)
	copy(audioOverflow[bytes.LastIndex(audioOverflow, []byte("tfdt"))+8:], q54(^uint64(0)-2))
	badCases := []struct {
		name string
		data []byte
		ms   int
	}{
		{"bad decode version", mutate("tfdt", 0, []byte{2}), 2},
		{"missing decode time", missingTime, 2},
		{"decode addition overflow", mutate("tfdt", 4, q54(^uint64(0)-2)), 2},
		{"audio decode addition overflow", audioOverflow, 2},
		{"endpoint overflow", mutate("tfdt", 4, q54(^uint64(0))), 2},
		{"unknown fragment track", mutate("tfhd", 4, u54(99)), 2},
		{"run before file", mutate("trun", 8, u54(0x80000000)), 2},
		{"run outside media", mutate("trun", 8, u54(0x7fffffff)), 2},
		{"bad later container", cat54(good, u54(7), []byte("moof")), 2},
		{"no usable timing", []byte("damaged bytes"), 4000},
	}
	for _, c := range badCases {
		pieces := map[int][]byte{1: piece54(op, basic54(26, 0, "A")), 2: c.data, 3: piece54(op, basic54(26, 0, "B"))}
		r := rec54(t, op, pieces)
		s := r.Staging(spool.StageOptions{})
		dst := filepath.Join(r.Dir, "omit.mp4")
		report, err := prepare54(t, s, dst, []int{1, 2, 3}, []capture54{{1, op, 0, 1}, {2, op, 1, 1}, {3, op, 2, 1}})
		if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{2, c.ms, 2}) {
			t.Fatalf("%s: %+v, %v", c.name, report, err)
		}
		checkSamples54(t, read54(t, hidden54(dst)), op, []frag54{basic54(26, 0, "A"), basic54(1226, 96000, "B")})
		failed := filepath.Join(r.Dir, "none.mp4")
		if _, err := prepare54(t, s, failed, []int{2}, []capture54{{1, op, 1, 1}}); err == nil {
			t.Fatalf("%s: no readable pieces reported success", c.name)
		}
		absent54(t, failed)
		if err := s.DiscardJoin(failed); err != nil {
			t.Fatal(err)
		}
		originals54(t, r, op, pieces)
	}
	// Offset conversion itself must be checked before multiplying by either
	// track scale. The first capture remains usable after the second is omitted.
	r := rec54(t, op, map[int][]byte{1: good, 2: good})
	dst := filepath.Join(r.Dir, "offset-overflow.mp4")
	report, err := prepare54(t, r.Staging(spool.StageOptions{}), dst, []int{1, 2}, []capture54{{1, op, 0, 1}, {2, op, ^uint64(0), 1}})
	if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{2, 2}) {
		t.Fatalf("offset multiplication overflow: %+v, %v", report, err)
	}
	checkSamples54(t, read54(t, hidden54(dst)), op, []frag54{basic54(26, 0, "X")})
}

type observed54 struct {
	data              []byte
	at, closed, ends  int
	readErr, closeErr error
}

func (r *observed54) Read(p []byte) (int, error) {
	if r.at == len(r.data) {
		r.ends++
		if r.readErr != nil {
			return 0, r.readErr
		}
		return 0, io.EOF
	}
	if len(p) > 7 {
		p = p[:7]
	}
	n := copy(p, r.data[r.at:])
	r.at += n
	return n, nil
}
func (r *observed54) Close() error { r.closed++; return r.closeErr }

type output54 struct {
	f       *os.File
	t       *testing.T
	readers map[string]*observed54
	mode    string
	left    int
	events  *[]string
}

func (w *output54) Write(p []byte) (int, error) {
	for path, r := range w.readers {
		if r.closed != 1 || r.ends != 1 || r.at != len(r.data) {
			w.t.Fatalf("output used %s before its one complete read and close: %+v", path, r)
		}
	}
	*w.events = append(*w.events, "write")
	if (w.mode == "write" || w.mode == "short") && len(p) > w.left {
		n, err := w.f.Write(p[:w.left])
		w.left = 0
		if w.mode == "write" && err == nil {
			err = errors.New("injected output write failure")
		}
		return n, err
	}
	n, err := w.f.Write(p)
	w.left -= n
	return n, err
}
func (w *output54) Sync() error {
	*w.events = append(*w.events, "sync")
	if w.mode == "sync" {
		return errors.New("injected output flush failure")
	}
	return w.f.Sync()
}
func (w *output54) Close() error {
	*w.events = append(*w.events, "close")
	err := w.f.Close()
	if w.mode == "close" {
		return errors.Join(err, errors.New("injected output close failure"))
	}
	return err
}

func TestCapture54ReadsCloseBeforeUse(t *testing.T) {
	op, op2 := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 50, 1, 21)
	pieces := map[int][]byte{
		1: piece54(op, basic54(26, 0, "A")), 2: piece54(op, basic54(27, 80, "X")),
		3: piece54(op2, basic54(26, 0, "Y")), 5: piece54(op2, basic54(28, 160, "B")),
	}
	r := rec54(t, op, pieces)
	seen := map[string]*observed54{}
	var opened, events []string
	dirFlushes := 0
	fault := errors.New("injected input fault")
	s := r.Staging(spool.StageOptions{
		OpenPiece: func(path string) (io.ReadCloser, error) {
			for _, p := range opened {
				if p == path {
					t.Fatalf("opened input twice: %s", path)
				}
			}
			opened = append(opened, path)
			if path == name54(r, 4) {
				return nil, fault
			}
			b := read54(t, path)
			x := &observed54{data: b}
			if path == name54(r, 2) {
				x.readErr = fault // bytes were valid; only final read fails
			}
			if path == name54(r, 3) {
				x.closeErr = fault
			}
			seen[path] = x
			return x, nil
		},
		CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, err
			}
			return &output54{f: f, t: t, readers: seen, events: &events}, nil
		},
		SyncDir: func(path string) error {
			if path != r.Dir {
				t.Fatalf("directory flush changed path spelling: %q", path)
			}
			dirFlushes++
			return nil
		},
	})
	dst := filepath.Join(r.Dir, "read-faults.mp4")
	report, err := prepare54(t, s, dst, []int{1, 2, 3, 4, 5}, []capture54{{1, op, 0, 1}, {3, op2, 1, 1}})
	if err != nil || !reflect.DeepEqual(report.Omitted, []int{2, 3, 4}) || !reflect.DeepEqual(report.DurationsMS, []int{2, 2, 2, 4000, 2}) {
		t.Fatalf("read/close faults: %+v, %v", report, err)
	}
	wantOpened := []string{name54(r, 1), name54(r, 2), name54(r, 3), name54(r, 4), name54(r, 5)}
	if !reflect.DeepEqual(opened, wantOpened) {
		t.Fatalf("requested inventory not opened once in order: %v", opened)
	}
	for path, x := range seen {
		if x.closed != 1 || x.ends != 1 || x.at != len(x.data) {
			t.Fatalf("%s: incomplete read or duplicate close: %+v", path, x)
		}
	}
	if dirFlushes == 0 || len(events) < 3 || events[len(events)-2] != "sync" || events[len(events)-1] != "close" {
		t.Fatalf("output did not flush then close: %v, directory flushes=%d", events, dirFlushes)
	}
	checkSamples54(t, read54(t, hidden54(dst)), op, []frag54{basic54(26, 0, "A"), basic54(628, 48160, "B")})
	absent54(t, dst)
	originals54(t, r, op, pieces)
}

func TestCapture54StagingAndPublication(t *testing.T) {
	op, op2 := opening54(tracks54(), 1, 0, 0), opening54(tracks54(), 3, 1, 19)
	pieces := map[int][]byte{1: piece54(op, basic54(26, 0, "A")), 2: piece54(op2, basic54(26, 0, "B"))}
	cs := []capture54{{1, op, 0, 1}, {2, op2, 1, 1}}
	for _, mode := range []string{"create", "write", "short", "sync", "close", "directory"} {
		r := rec54(t, op, pieces)
		var events []string
		s := r.Staging(spool.StageOptions{
			CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
				if mode == "create" {
					return nil, errors.New("injected create failure")
				}
				f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
				if err != nil {
					return nil, err
				}
				return &output54{f: f, t: t, mode: mode, left: len(op) + 5, events: &events}, nil
			},
			SyncDir: func(string) error {
				if mode == "directory" {
					return errors.New("injected directory flush failure")
				}
				return nil
			},
		})
		dst := filepath.Join(r.Dir, "failed.mp4")
		if _, err := prepare54(t, s, dst, []int{1, 2}, cs); err == nil {
			t.Fatalf("%s failure reported a prepared join", mode)
		}
		absent54(t, dst)
		if mode != "create" {
			if len(events) == 0 || events[len(events)-1] != "close" {
				t.Fatalf("%s failed to close output: %v", mode, events)
			}
			partial := read54(t, hidden54(dst))
			if _, err := prepare54(t, r.Staging(spool.StageOptions{}), dst, []int{1, 2}, cs); err == nil || !bytes.Equal(read54(t, hidden54(dst)), partial) {
				t.Fatalf("%s failed output was replaced without discard", mode)
			}
		}
		fresh := r.Staging(spool.StageOptions{})
		if err := fresh.DiscardJoin(dst); err != nil {
			t.Fatal(err)
		}
		if _, err := prepare54(t, fresh, dst, []int{1, 2}, cs); err != nil {
			t.Fatalf("retry after %s and explicit discard: %v", mode, err)
		}
		absent54(t, dst)
		originals54(t, r, op, pieces)
	}

	r := rec54(t, op, pieces)
	r = spool.Open(r.Dir + "/./")
	flushes, failFlush := 0, false
	opts := spool.StageOptions{SyncDir: func(path string) error {
		if path != r.Dir {
			t.Fatalf("SyncDir got %q, want supplied %q", path, r.Dir)
		}
		flushes++
		if failFlush {
			return errors.New("interrupted directory flush")
		}
		return nil
	}}
	s := r.Staging(opts)
	outside := t.TempDir()
	for i, dst := range []string{filepath.Join(outside, "escaped.mp4"), r.Dir + "/../escaped.mp4", filepath.Join(r.Dir, ".hidden.mp4"), filepath.Join(r.Dir, "init.mp4"), name54(r, 1), name54(r, 1000000), filepath.Join(r.Dir, "child", "nested.mp4")} {
		if _, err := prepare54(t, s, dst, []int{1, 2}, cs); err == nil {
			t.Fatalf("unconfined destination %d accepted: %s", i, dst)
		}
		absent54(t, hidden54(dst))
	}
	for i, ns := range [][]int{nil, {0}, {-1}, {2, 1}, {1, 1}} {
		dst := filepath.Join(r.Dir, fmt.Sprintf("inventory-%d.mp4", i))
		if _, err := prepare54(t, s, dst, ns, cs); err == nil {
			t.Fatalf("invalid inventory accepted: %v", ns)
		}
		absent54(t, dst)
		absent54(t, hidden54(dst))
	}
	for i, bad := range [][]capture54{nil, {{0, op, 0, 1}}, {{2, op, 0, 1}}, {{1, op, 0, 0}}, {{1, nil, 0, 1}}, {{1, op, 0, 1}, {1, op2, 1, 1}}, {{1, op, 0, 1}, {3, op2, 1, 1}, {2, op, 2, 1}}} {
		dst := filepath.Join(r.Dir, fmt.Sprintf("boundaries-%d.mp4", i))
		if _, err := prepare54(t, s, dst, []int{1, 2}, bad); err == nil {
			t.Fatalf("invalid capture boundaries accepted: %+v", bad)
		}
		absent54(t, dst)
		absent54(t, hidden54(dst))
	}
	dst := r.Dir + "/./joined.mp4"
	write54(t, hidden54(dst), []byte("prior partial"))
	if _, err := prepare54(t, s, dst, []int{1, 2}, cs); err == nil || string(read54(t, hidden54(dst))) != "prior partial" {
		t.Fatal("preparation replaced a hidden prior attempt")
	}
	if err := s.DiscardJoin(dst); err != nil {
		t.Fatal(err)
	}
	report, err := prepare54(t, s, dst, []int{1, 2}, cs)
	if err != nil || len(report.Omitted) != 0 {
		t.Fatalf("prepare publication: %+v, %v", report, err)
	}
	absent54(t, dst)
	prepared := read54(t, hidden54(dst))
	checkSamples54(t, prepared, op, []frag54{basic54(26, 0, "A"), basic54(626, 48000, "B")})
	// Byte-equal foreign output and a symlink are both conflicts.
	write54(t, dst, prepared)
	if err := s.PublishJoin(dst); err == nil || !bytes.Equal(read54(t, dst), prepared) {
		t.Fatal("equal foreign file counted as owned publication")
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hidden54(dst), dst); err != nil {
		t.Fatal(err)
	}
	if err := s.PublishJoin(dst); err == nil {
		t.Fatal("symlink counted as owned publication")
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	failFlush = true
	if err := s.PublishJoin(dst); err == nil {
		t.Fatal("publication hid directory flush failure")
	}
	a, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Lstat(hidden54(dst))
	if err != nil || !os.SameFile(a, b) {
		t.Fatalf("publication did not retain its hidden inode evidence: %v", err)
	}
	failFlush = false
	before := flushes
	s = spool.Open(r.Dir).Staging(opts)
	if err := s.PublishJoin(dst); err != nil || flushes <= before {
		t.Fatalf("fresh publication retry failed to flush: %v", err)
	}
	failFlush = true
	if err := s.DiscardJoin(dst); err == nil {
		t.Fatal("discard hid directory flush failure")
	}
	failFlush = false
	before = flushes
	if err := s.DiscardJoin(dst); err != nil || flushes <= before {
		t.Fatalf("discard retry failed to flush: %v", err)
	}
	absent54(t, hidden54(dst))
	if !bytes.Equal(read54(t, dst), prepared) {
		t.Fatal("publication/discard retries changed prepared bytes")
	}
	originals54(t, r, op, pieces)
}

func TestCapture54OriginalWriterBytes(t *testing.T) {
	hashes := []string{
		"820066af01b1c181ba972201ede8a77bb59a780b83769c9ede1da0b1b9da1510",
		"ec1e3ca8573bd69eff9cc782c75ef23fa5ac36bd5bece8f686bc0d7c54893319",
		"09dbda8b60b1d4860e8cf0d471513a1348085fba307bdb9a940f54fcaa8a7014",
		"b4aa296231e8bc83f3840fedb769bf38c63979089fe20cfd24f35bbc5908b9fa",
		"33c5f8cbc07cf094dc46237412de72cff0c51cca20baf5be609d53b08f7dba07",
		"956e6b15f13f47af86b0591c778035a011905df9f579ec295c708a09018ef4b4",
		"fdb03e7e10ff8055b9293661a1451b5ab953c2cbb8dea86574150b3a4ce5196c",
	}
	var op, want []byte
	pieces := map[int][]byte{}
	for i, hash := range hashes {
		name := "init.mp4"
		if i != 0 {
			name = fmt.Sprintf("piece-%06d.mp4", i)
		}
		b := read54(t, filepath.Join("testdata", "writer", name))
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != hash {
			t.Fatalf("original writer fixture %s changed: %s", name, got)
		}
		if i == 0 {
			op, want = b, bytes.Clone(b)
		} else {
			pieces[i] = b
			want = append(want, b[len(op):]...)
		}
	}
	r := rec54(t, op, pieces)
	s := r.Staging(spool.StageOptions{})
	dst := filepath.Join(r.Dir, "explicit.mp4")
	report, err := prepare54(t, s, dst, []int{1, 2, 3, 4, 5, 6}, []capture54{{1, op, 0, 1}})
	wantDurations := []int{2006, 2006, 2006, 2000, 2006, 64}
	if err != nil || len(report.Omitted) != 0 || !reflect.DeepEqual(report.DurationsMS, wantDurations) || !bytes.Equal(read54(t, hidden54(dst)), want) {
		t.Fatalf("explicit single-capture writer join changed: %+v, %v", report, err)
	}
	old := filepath.Join(r.Dir, "ordinary.mp4")
	legacy, err := s.PrepareJoin(old, []int{1, 2, 3, 4, 5, 6})
	if err != nil || len(legacy.Omitted) != 0 || !reflect.DeepEqual(legacy.DurationsMS, wantDurations) || !bytes.Equal(read54(t, hidden54(old)), want) {
		t.Fatalf("existing PrepareJoin changed: %+v, %v", legacy, err)
	}
	for _, path := range []string{dst, old} {
		absent54(t, path)
		if err := s.PublishJoin(path); err != nil {
			t.Fatal(err)
		}
		if err := s.DiscardJoin(path); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(read54(t, path), want) {
			t.Fatal("writer bytes changed during publication")
		}
	}
	originals54(t, r, op, pieces)
}
