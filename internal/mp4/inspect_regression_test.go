package mp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func inspectFull(flags uint32, fields ...[]byte) []byte {
	return join(u32(flags), join(fields...))
}

func inspectOpening(scale, duration, size uint32) []byte {
	return join(mkbox("ftyp", []byte("iso6"), u32(0)),
		mkbox("moov", trak(1, scale, "vide", 0),
			mkbox("mvex", mkbox("trex", full(0, u32(1), u32(1), u32(duration), u32(size), u32(0))))))
}

func inspectFragment(tfhd []byte, runs ...[]byte) []byte {
	return moof(mkbox("traf", mkbox("tfhd", tfhd), mkbox("tfdt", full(1, u64(9000000000))), join(runs...)))
}

// Each run has one sample, addressed relative to moof, with optional sample
// duration and size overriding the track and movie defaults.
func inspectSample(duration, size, flags uint32, payload []byte) []byte {
	tfhd := inspectFull(0x020018, u32(1), u32(duration), u32(size))
	run := func(offset uint32) []byte {
		fields := join(u32(1), u32(offset))
		if flags&0x100 != 0 {
			fields = join(fields, u32(duration))
		}
		if flags&0x200 != 0 {
			fields = join(fields, u32(size))
		}
		return mkbox("trun", inspectFull(flags|1, fields))
	}
	fragment := inspectFragment(tfhd, run(0))
	return join(inspectFragment(tfhd, run(uint32(len(fragment)+8))), mkbox("mdat", payload))
}

func TestInspectShortDeclaredMediaWithItsOwnOpening(t *testing.T) {
	for _, flags := range []uint32{0, 0x300} {
		t.Run(fmt.Sprintf("flags-%x", flags), func(t *testing.T) {
			op := inspectOpening(1000, 9, 9)
			whole := join(op, inspectSample(125, 4, flags, []byte("abcd")))
			if duration, err := Inspect(bytes.NewReader(whole), op); err != nil || duration != 125 {
				t.Fatalf("whole piece: %d, %v", duration, err)
			}
			// Rebuild mdat with a truthful size; only the declared sample
			// extent is wrong. The opening must still match exactly.
			short := join(op, inspectSample(125, 4, flags, []byte("abc")))
			if duration, err := Inspect(bytes.NewReader(short), op); err == nil || duration != 125 {
				t.Fatalf("short sample was readable or lost timing: %d, %v", duration, err)
			}
		})
	}
}

func TestInspectSumsBeforeRoundingAndKeepsUnknownTimingReadable(t *testing.T) {
	op := inspectOpening(48000, 0, 0)
	piece := join(op, inspectSample(1, 1, 0, []byte("a")), inspectSample(1, 1, 0, []byte("b")))
	if duration, err := Inspect(bytes.NewReader(piece), op); err != nil || duration != 1 {
		t.Fatalf("rounding two submillisecond fragments: %d, %v", duration, err)
	}
	for _, scale := range []uint32{0, 1000} {
		op := inspectOpening(scale, 0, 0)
		piece := join(op, inspectSample(0, 1, 0, []byte("a")))
		if duration, err := Inspect(bytes.NewReader(piece), op); err != nil || duration != 4000 {
			t.Fatalf("unknown duration at scale %d: %d, %v", scale, duration, err)
		}
	}
}

func TestInspectImplicitBaseFollowsPreviousTrackData(t *testing.T) {
	op := join(mkbox("ftyp", []byte("iso6"), u32(0)),
		mkbox("moov", trak(1, 600, "vide", 0), trak(2, 48000, "soun", 1)))
	fragment := func(offset uint32) []byte {
		return moof(
			mkbox("traf", mkbox("tfhd", inspectFull(0x18, u32(1), u32(40), u32(2))),
				mkbox("trun", inspectFull(1, u32(1), u32(offset)))),
			mkbox("traf", mkbox("tfhd", inspectFull(0x18, u32(2), u32(1024), u32(1))),
				mkbox("trun", inspectFull(0, u32(4)))))
	}
	moof := fragment(uint32(len(fragment(0)) + 8))
	piece := join(op, moof, mkbox("mdat", []byte("abcdef")))
	if duration, err := Inspect(bytes.NewReader(piece), op); err != nil || duration != 86 {
		t.Fatalf("implicit base or longest track: %d, %v", duration, err)
	}
	short := join(op, moof, mkbox("mdat", []byte("abcde")))
	if duration, err := Inspect(bytes.NewReader(short), op); err == nil || duration != 86 {
		t.Fatalf("short second track: %d, %v", duration, err)
	}
}

type inspectReadError struct {
	data []byte
	err  error
}

func (r *inspectReadError) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, r.err
	}
	return n, nil
}

func TestInspectReadErrorWithFinalBytesAndEveryTruncation(t *testing.T) {
	op := inspectOpening(1000, 0, 0)
	piece := join(op, inspectSample(25, 4, 0x300, []byte("abcd")))
	fault := errors.New("read failed with final bytes")
	if duration, err := Inspect(&inspectReadError{data: piece, err: fault}, op); duration != 25 || !errors.Is(err, fault) {
		t.Fatalf("lost read error or timing: %d, %v", duration, err)
	}
	if duration, err := Inspect(&inspectReadError{data: piece, err: io.EOF}, op); duration != 25 || err != nil {
		t.Fatalf("final bytes with EOF: %d, %v", duration, err)
	}
	for length := 0; length < len(piece); length++ {
		if duration, err := Inspect(bytes.NewReader(piece[:length]), op); err == nil || duration <= 0 {
			t.Fatalf("prefix of length %d: %d, %v", length, duration, err)
		}
	}
}

func TestInspectRejectsMalformedOptionalFieldsAndLaterContainers(t *testing.T) {
	op := inspectOpening(1000, 0, 0)
	good := join(op, inspectSample(125, 4, 0x300, []byte("abcd")))
	tfhd := bytes.Index(good, []byte("tfhd")) + 4
	trun := bytes.Index(good, []byte("trun")) + 4
	mutate := func(at int, v uint32) []byte {
		data := bytes.Clone(good)
		binary.BigEndian.PutUint32(data[at:], v)
		return data
	}
	for name, data := range map[string][]byte{
		"missing optional base":  mutate(tfhd, 0x19),
		"unsupported tfhd":       mutate(tfhd, 0x01020018),
		"trun missing fields":    mutate(trun, 0x701),
		"trun trailing fields":   mutate(trun, 1),
		"first and sample flags": mutate(trun, 0x705),
		"malformed later traf":   join(good, moof(mkbox("traf", u32(7), []byte("free")))),
		"malformed later index":  join(good, mkbox("mfra", u32(7), []byte("tfra"))),
	} {
		if _, err := Inspect(bytes.NewReader(data), op); err == nil {
			t.Errorf("%s was readable", name)
		}
	}
	// A large base plus a positive run offset must not wrap into media.
	tf := inspectFull(1|8|16, u32(1), u64(^uint64(0)), u32(125), u32(4))
	bad := join(op, inspectFragment(tf, mkbox("trun", inspectFull(1, u32(1), u32(1)))), mkbox("mdat", []byte("abcd")))
	if duration, err := Inspect(bytes.NewReader(bad), op); err == nil || duration != 125 {
		t.Fatalf("overflowed offset: %d, %v", duration, err)
	}
}

func TestInspectOriginalWriterBytesWithoutWriting(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "spool", "testdata", "writer", name))
		if err != nil {
			t.Fatalf("original #30 fixture %s is required; restoration is Merger work: %v", name, err)
		}
		return data
	}
	op := read("init.mp4")
	for i, want := range []int{2006, 2006, 2006, 2000, 2006, 64} {
		piece := read(fmt.Sprintf("piece-%06d.mp4", i+1))
		if got, err := Inspect(bytes.NewReader(piece), op); got != want || err != nil {
			t.Fatalf("original writer piece %d: %d, %v; want %d", i+1, got, err, want)
		}
	}
}

func TestFragmentForJoinKeepsImplicitTrackBases(t *testing.T) {
	op := join(mkbox("ftyp", []byte("iso6"), u32(0)),
		mkbox("moov", trak(1, 600, "vide", 0), trak(2, 48000, "soun", 1)))
	fragment := func(offset uint32) []byte {
		return moof(
			mkbox("traf", mkbox("tfhd", inspectFull(0x18, u32(1), u32(40), u32(2))),
				mkbox("trun", inspectFull(1, u32(1), u32(offset)))),
			mkbox("traf", mkbox("tfhd", inspectFull(0x18, u32(2), u32(1024), u32(1))),
				mkbox("trun", inspectFull(0, u32(4)))))
	}
	length := len(fragment(0))
	first := join(fragment(uint32(length+8)), mkbox("mdat", []byte("abcdef")))
	piece := join(op, fragment(uint32(length+8)), u32(0), []byte("mdatghijkl"))
	if duration, err := Inspect(bytes.NewReader(piece), op); duration != 86 || err != nil {
		t.Fatalf("implicit tracks: %d, %v", duration, err)
	}
	got, err := FragmentForJoin(piece, op, uint64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	want := join(fragment(uint32(length+16)), u32(1), []byte("mdat"), u64(22), []byte("ghijkl"))
	if !bytes.Equal(got, want) {
		t.Fatal("bounding media changed the implicit track base or its samples")
	}
	if duration, err := Inspect(bytes.NewReader(join(op, first, got)), op); duration != 171 || err != nil {
		t.Fatalf("joined implicit tracks: %d, %v", duration, err)
	}
}

func TestFragmentForJoinRelocatesEveryAbsoluteBaseIn64Bits(t *testing.T) {
	op := inspectOpening(1000, 125, 2)
	fragment := func(at uint64, payload string) []byte {
		makeMoof := func(base uint64) []byte {
			return inspectFragment(inspectFull(1, u32(1), u64(base)),
				mkbox("trun", inspectFull(0, u32(2))))
		}
		return join(makeMoof(at+uint64(len(makeMoof(0)))+8), mkbox("mdat", []byte(payload)))
	}
	first := fragment(uint64(len(op)), "aabb")
	second := fragment(uint64(len(op)+len(first)), "ccdd")
	piece := join(op, first, second)
	if duration, err := Inspect(bytes.NewReader(piece), op); duration != 500 || err != nil {
		t.Fatalf("absolute fragments: %d, %v", duration, err)
	}
	const shift = uint64(1 << 33)
	got, err := FragmentForJoin(bytes.Clone(piece), op, shift)
	if err != nil {
		t.Fatal(err)
	}
	want := join(fragment(uint64(len(op))+shift, "aabb"), fragment(uint64(len(op)+len(first))+shift, "ccdd"))
	if !bytes.Equal(got, want) {
		t.Fatal("relocation lost high offset bits, changed timing, or missed a fragment")
	}
	if _, err := FragmentForJoin(bytes.Clone(piece), op, ^uint64(0)); err == nil {
		t.Fatal("overflowing relocation succeeded")
	}
}

func captureWriterOpening(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "spool", "testdata", "writer", "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCaptureOpeningKeepsEditsAndCodecSetup(t *testing.T) {
	op := captureWriterOpening(t)
	// The original writer has no edit list. Add one to a derived opening so
	// compatibility also checks priming that a later writer may put there.
	moov := bytes.Index(op, []byte("moov")) - 4
	trak := bytes.Index(op, []byte("trak")) - 4
	trackSize := binary.BigEndian.Uint32(op[trak:])
	end := trak + int(trackSize)
	edit := mkbox("edts", mkbox("elst", full(0, u32(1), u32(0), u32(2112), u32(0x10000))))
	op = join(op[:end], edit, op[end:])
	binary.BigEndian.PutUint32(op[trak:], trackSize+uint32(len(edit)))
	binary.BigEndian.PutUint32(op[moov:], binary.BigEndian.Uint32(op[moov:])+uint32(len(edit)))
	canonical, err := ParseCaptureOpening(op)
	if err != nil {
		t.Fatal(err)
	}
	equivalent := bytes.Clone(op)
	for _, kind := range []string{"mvhd", "tkhd", "mdhd"} {
		for at := 0; at < len(equivalent); {
			i := bytes.Index(equivalent[at:], []byte(kind))
			if i < 0 {
				break
			}
			at += i + 4
			equivalent[at+4] ^= 1 // creation metadata, in either version
		}
	}
	equivalent = append(equivalent, mkbox("free", []byte("independent padding"))...)
	other, err := ParseCaptureOpening(equivalent)
	if err != nil || !canonical.Compatible(other) {
		t.Fatalf("metadata-only opening: %v", err)
	}
	for _, kind := range []string{"elst", "avcC", "esds", "trex"} {
		changed := bytes.Clone(op)
		at := bytes.Index(changed, []byte(kind))
		if at < 4 {
			t.Fatalf("writer opening lacks %s", kind)
		}
		end := at - 4 + int(binary.BigEndian.Uint32(changed[at-4:]))
		changed[end-1] ^= 1
		other, err := ParseCaptureOpening(changed)
		if err == nil && canonical.Compatible(other) {
			t.Fatalf("changed %s setup was compatible", kind)
		}
	}
}

func TestCaptureTimingSurvivesBoundsAndUntransformableIndex(t *testing.T) {
	op := captureWriterOpening(t)
	opening, err := ParseCaptureOpening(op)
	if err != nil {
		t.Fatal(err)
	}
	good := join(op, inspectSample(125, 4, 0, []byte("abcd")))
	badOffset := bytes.Clone(good)
	at := bytes.Index(badOffset, []byte("trun")) + 12
	binary.BigEndian.PutUint32(badOffset[at:], 0x80000000)
	for _, piece := range [][]byte{badOffset, join(good, mkbox("sidx", make([]byte, 24)))} {
		r, err := opening.PrepareFragment(piece, MediaTime{1, 8}, uint64(len(op)))
		if err == nil || r.Data != nil || r.DurationMS != 209 || r.End != (MediaTime{9000000200, 600}) {
			t.Fatalf("unusable media lost its exact timing: %+v, %v", r, err)
		}
	}
	unknown := join(op, inspectSample(0, 4, 0, []byte("abcd")))
	r, err := opening.PrepareFragment(unknown, MediaTime{0, 1}, uint64(len(op)))
	if err != nil || r.DurationMS != 4000 || r.End.Timescale != 0 || len(r.Data) == 0 {
		t.Fatalf("unknown duration invented an endpoint or lost readable media: %+v, %v", r, err)
	}
}

func TestCaptureExactTimeAtArithmeticLimits(t *testing.T) {
	for _, c := range []struct {
		time  MediaTime
		scale uint32
		want  uint64
	}{
		{MediaTime{^uint64(0), 1}, 1, ^uint64(0)},
		{MediaTime{^uint64(0), ^uint32(0)}, ^uint32(0), ^uint64(0)},
		{MediaTime{1, 48000}, 600, 1},
	} {
		if got, err := c.time.inScale(c.scale); err != nil || got != c.want {
			t.Fatalf("%+v at %d: %d, %v", c.time, c.scale, got, err)
		}
	}
	if _, err := (MediaTime{^uint64(0), 1}).inScale(2); err == nil {
		t.Fatal("offset multiplication wrapped")
	}
	a := MediaTime{^uint64(0), ^uint32(0) - 1}
	b := MediaTime{^uint64(0), ^uint32(0)}
	if !a.After(b) || b.After(a) || a.After(a) || (MediaTime{}).After(a) {
		t.Fatal("endpoint comparison rounded or overflowed")
	}
}

func TestCaptureOpeningRejectsEndSizedCanonicalPadding(t *testing.T) {
	op := join(captureWriterOpening(t), u32(0), []byte("free"), []byte("padding"))
	if _, err := ParseCaptureOpening(op); err == nil {
		t.Fatal("canonical end-sized padding would swallow every appended capture")
	}
}

func TestCaptureAbsoluteBaseBeforeRemovedOpening(t *testing.T) {
	canonical := captureWriterOpening(t)
	op := join(canonical, mkbox("free", make([]byte, 400)))
	opening, err := ParseCaptureOpening(op)
	if err != nil {
		t.Fatal(err)
	}
	fragment := func(offset uint32) []byte {
		return inspectFragment(inspectFull(1|8|16, u32(1), u64(0), u32(125), u32(4)),
			mkbox("trun", inspectFull(1, u32(1), u32(offset))))
	}
	length := len(fragment(0))
	piece := join(op, fragment(uint32(len(op)+length+8)), mkbox("mdat", []byte("abcd")))
	r, err := opening.PrepareFragment(piece, MediaTime{0, 1}, uint64(len(canonical)))
	want := join(fragment(uint32(len(canonical)+length+8)), mkbox("mdat", []byte("abcd")))
	if err != nil || !bytes.Equal(r.Data, want) {
		t.Fatalf("absolute base in the removed opening was not rebased: %v", err)
	}
	if _, err := Inspect(bytes.NewReader(join(canonical, r.Data)), canonical); err != nil {
		t.Fatalf("rebased sample bounds: %v", err)
	}
}

func TestCaptureOpeningMismatchKeepsOwnEndpoint(t *testing.T) {
	op := captureWriterOpening(t)
	opening, err := ParseCaptureOpening(op)
	if err != nil {
		t.Fatal(err)
	}
	for _, changedScale := range []bool{false, true} {
		own := bytes.Clone(op)
		at := bytes.Index(own, []byte("mvhd")) + 8
		own[at] ^= 1
		scale, duration := uint32(600), 209
		if changedScale {
			at := bytes.Index(own, []byte("mdhd")) + 4
			skip := 12
			if own[at] == 1 {
				skip = 20
			}
			scale, duration = 300, 417
			binary.BigEndian.PutUint32(own[at+skip:], scale)
		}
		for _, padding := range []string{"none", "after movie", "inside movie"} {
			padded := own
			switch padding {
			case "after movie":
				padded = join(own, mkbox("free", []byte("different opening length")))
			case "inside movie":
				at := bytes.Index(own, []byte("moov")) - 4
				size := binary.BigEndian.Uint32(own[at:])
				end := at + int(size)
				padded = join(own[:end], mkbox("free"), own[end:])
				binary.BigEndian.PutUint32(padded[at:], size+8)
			}
			piece := join(padded, inspectSample(125, 4, 0, []byte("abcd")))
			if got, err := Inspect(bytes.NewReader(piece), padded); err != nil || got != duration {
				t.Fatalf("own opening with %s padding at scale %d: %d, %v", padding, scale, got, err)
			}
			if got, err := Inspect(bytes.NewReader(piece), op); err == nil || got != duration {
				t.Fatalf("mismatched opening with %s padding at scale %d lost duration: %d, %v", padding, scale, got, err)
			}
			r, err := opening.PrepareFragment(piece, MediaTime{1, 1}, uint64(len(op)))
			want := MediaTime{9000000125 + uint64(scale), scale}
			if err == nil || r.Data != nil || r.DurationMS != duration || r.End != want {
				t.Fatalf("mismatched opening with %s padding at scale %d lost its own timing: %+v, %v", padding, scale, r, err)
			}
		}
	}
}

func TestCaptureEffectiveSampleDescription(t *testing.T) {
	for _, c := range []struct {
		name                       string
		count, inherited, explicit uint32
		override, valid            bool
	}{
		{"inherited first", 1, 1, 0, false, true},
		{"inherited zero", 1, 0, 0, false, false},
		{"inherited past end", 1, 2, 0, false, false},
		{"explicit first overrides invalid default", 1, 2, 1, true, true},
		{"explicit zero", 1, 1, 0, true, false},
		{"explicit past end", 1, 1, 2, true, false},
		{"explicit maximum", 1, 1, ^uint32(0), true, false},
		{"inherited second", 2, 2, 0, false, true},
		{"explicit second", 2, 1, 2, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			op := captureWriterOpening(t)
			if c.count == 2 {
				at := bytes.Index(op, []byte("stsd")) - 4
				end := at + int(binary.BigEndian.Uint32(op[at:]))
				entry := bytes.Clone(op[at+16 : end])
				binary.BigEndian.PutUint32(op[at+12:], 2)
				for _, kind := range []string{"moov", "trak", "mdia", "minf", "stbl", "stsd"} {
					at := bytes.Index(op, []byte(kind)) - 4
					binary.BigEndian.PutUint32(op[at:], binary.BigEndian.Uint32(op[at:])+uint32(len(entry)))
				}
				op = join(op[:end], entry, op[end:])
			}
			at := bytes.Index(op, []byte("trex")) + 12
			binary.BigEndian.PutUint32(op[at:], c.inherited)
			opening, err := ParseCaptureOpening(op)
			if err != nil {
				t.Fatal(err)
			}
			for _, absolute := range []bool{false, true} {
				flags, fields := uint32(0x020018), u32(1)
				if absolute {
					flags = 0x19
					fields = join(fields, u64(uint64(len(op))))
				}
				if c.override {
					flags |= 2
					fields = join(fields, u32(c.explicit))
				}
				tfhd := inspectFull(flags, fields, u32(125), u32(4))
				fragment := func(offset uint32) []byte {
					return inspectFragment(tfhd, mkbox("trun", inspectFull(1, u32(1), u32(offset))))
				}
				piece := join(op, fragment(uint32(len(fragment(0))+8)), mkbox("mdat", []byte("abcd")))
				r, err := opening.PrepareFragment(piece, MediaTime{1, 8}, uint64(len(op)))
				if (err == nil) != c.valid || (len(r.Data) != 0) != c.valid || r.DurationMS != 209 || r.End != (MediaTime{9000000200, 600}) {
					t.Fatalf("absolute=%v: sample description validation lost timing: %+v, %v", absolute, r, err)
				}
			}
		})
	}
}

func TestCaptureWriterAudioDescriptionIsChecked(t *testing.T) {
	op := captureWriterOpening(t)
	opening, err := ParseCaptureOpening(op)
	if err != nil {
		t.Fatal(err)
	}
	piece, err := os.ReadFile(filepath.Join("..", "spool", "testdata", "writer", "piece-000001.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := opening.PrepareFragment(piece, MediaTime{0, 1}, uint64(len(op)))
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.LastIndex(piece, []byte("tfhd")) + 4
	flags := binary.BigEndian.Uint32(piece[at:])
	if binary.BigEndian.Uint32(piece[at+4:]) != 2 || flags&2 == 0 {
		t.Fatal("writer fixture must have an explicit audio sample description")
	}
	at += 8
	if flags&1 != 0 {
		at += 8
	}
	binary.BigEndian.PutUint32(piece[at:], 2)
	after, err := opening.PrepareFragment(piece, MediaTime{0, 1}, uint64(len(op)))
	if err == nil || after.Data != nil || after.DurationMS != 2006 || after.End != before.End || after.End.Timescale == 0 {
		t.Fatalf("invalid audio description was accepted or lost timing: %+v, %v; before %+v", after, err, before)
	}
}
