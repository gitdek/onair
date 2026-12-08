package mp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"sort"
)

// MediaTime is an exact nonnegative number of seconds. A zero timescale means
// no usable endpoint, not zero seconds and not the omission-duration fallback.
type MediaTime struct {
	Ticks     uint64
	Timescale uint32
}

// After compares without rounding or overflowing the cross products.
func (t MediaTime) After(other MediaTime) bool {
	if t.Timescale == 0 {
		return false
	}
	if other.Timescale == 0 {
		return true
	}
	hi, lo := bits.Mul64(t.Ticks, uint64(other.Timescale))
	ohi, olo := bits.Mul64(other.Ticks, uint64(t.Timescale))
	return hi > ohi || hi == ohi && lo > olo
}

func (t MediaTime) inScale(scale uint32) (uint64, error) {
	if t.Timescale == 0 || scale == 0 {
		return 0, errors.New("capture time needs a nonzero timescale")
	}
	hi, lo := bits.Mul64(t.Ticks, uint64(scale))
	if hi >= uint64(t.Timescale) {
		return 0, errors.New("capture offset overflows track ticks")
	}
	q, r := bits.Div64(hi, lo, uint64(t.Timescale))
	if r != 0 {
		if q == ^uint64(0) {
			return 0, errors.New("rounded capture offset overflows")
		}
		q++
	}
	return q, nil
}

// CaptureOpening retains a capture's own opening and its media setup. It can
// be reused across pieces; preparing fragments never changes it or the inputs.
type CaptureOpening struct {
	data, setup  []byte
	tracks       map[uint32]*inspectionTrack
	descriptions map[uint32]uint32
}

// ParseCaptureOpening validates an opening before any join output is created.
func ParseCaptureOpening(data []byte) (*CaptureOpening, error) {
	boxes, err := inspectionBoxes(data)
	if err != nil {
		return nil, err
	}
	for _, b := range boxes {
		if binary.BigEndian.Uint32(data[b.start:]) == 0 {
			return nil, errors.New("capture opening contains an end-sized box")
		}
	}
	parts, err := children(data)
	if err != nil {
		return nil, err
	}
	if _, err := one(parts, "ftyp", "a capture opening"); err != nil {
		return nil, err
	}
	movie, err := one(parts, "moov", "a capture opening")
	if err != nil {
		return nil, err
	}
	for kind := range parts {
		if kind != "ftyp" && kind != "moov" && !capturePadding(kind) {
			return nil, fmt.Errorf("unsupported capture opening box %q", kind)
		}
	}
	s := pieceInspection{tracks: map[uint32]*inspectionTrack{}}
	if err := s.movie(movie); err != nil {
		return nil, err
	}
	if _, err := readMovie(movie); err != nil {
		return nil, err
	}
	setup, err := captureSetup(data, 0)
	if err != nil {
		return nil, err
	}
	descriptions, err := captureDescriptions(movie)
	if err != nil {
		return nil, err
	}
	return &CaptureOpening{data: bytes.Clone(data), setup: setup, tracks: s.tracks, descriptions: descriptions}, nil
}

// captureSetup has checked each stsd's count and entries. Keep its count by
// track so each fragment's effective description can be checked independently.
func captureDescriptions(movie []byte) (map[uint32]uint32, error) {
	parts, err := children(movie)
	if err != nil {
		return nil, err
	}
	counts := map[uint32]uint32{}
	for _, trak := range parts["trak"] {
		track, err := children(trak)
		if err != nil {
			return nil, err
		}
		tkhd, err := one(track, "tkhd", "a capture track")
		if err != nil {
			return nil, err
		}
		id, err := inspectionTimeField(tkhd, "tkhd")
		if err != nil {
			return nil, err
		}
		body := trak
		for _, kind := range []string{"mdia", "minf", "stbl", "stsd"} {
			boxes, err := children(body)
			if err != nil {
				return nil, err
			}
			body, err = one(boxes, kind, "a capture track")
			if err != nil {
				return nil, err
			}
		}
		counts[id] = binary.BigEndian.Uint32(body[4:])
	}
	return counts, nil
}

// Compatible compares layout, sample descriptions (including codec bytes),
// edits and defaults. Only padding and creation/modification metadata differ.
func (o *CaptureOpening) Compatible(other *CaptureOpening) bool {
	return bytes.Equal(o.setup, other.setup)
}

func capturePadding(kind string) bool {
	return kind == "free" || kind == "skip" || kind == "wide"
}

// The comparison uses canonical box lengths and time-header widths, but the
// join writes the first opening's original bytes, including its priming edits.
func captureSetup(data []byte, depth int) ([]byte, error) {
	if depth > 64 {
		return nil, errors.New("capture opening is nested too deeply")
	}
	boxes, err := inspectionBoxes(data)
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, b := range boxes {
		if capturePadding(b.kind) {
			continue
		}
		body := data[b.body:b.end]
		switch b.kind {
		case "moov", "trak", "mdia", "minf", "dinf", "stbl", "edts", "mvex", "udta":
			body, err = captureSetup(body, depth+1)
		case "mvhd", "tkhd", "mdhd":
			body, err = captureTimeHeader(body, b.kind)
		case "stsd":
			if len(body) < 8 || binary.BigEndian.Uint32(body) != 0 {
				return nil, errors.New("invalid capture sample descriptions")
			}
			entries, e := inspectionBoxes(body[8:])
			if e != nil || len(entries) == 0 || uint64(len(entries)) != uint64(binary.BigEndian.Uint32(body[4:])) {
				return nil, errors.New("capture sample description count doesn't fit")
			}
			var descriptions []byte
			descriptions, err = captureSetup(body[8:], depth+1)
			body = append(bytes.Clone(body[:8]), descriptions...)
		case "avc1", "avc3", "mp4a":
			prefix := 78
			if b.kind == "mp4a" {
				prefix = 28
				if len(body) >= 10 {
					switch binary.BigEndian.Uint16(body[8:]) {
					case 0:
					case 1:
						prefix = 44
					case 2:
						prefix = 64
					default:
						return nil, errors.New("unsupported audio sample description version")
					}
				}
			}
			if len(body) < prefix {
				return nil, errors.New("capture sample description is cut short")
			}
			var configuration []byte
			configuration, err = captureSetup(body[prefix:], depth+1)
			body = append(bytes.Clone(body[:prefix]), configuration...)
		}
		if err != nil {
			return nil, err
		}
		out = binary.BigEndian.AppendUint64(out, uint64(len(body)))
		out = append(out, b.kind...)
		out = append(out, body...)
	}
	return out, nil
}

func captureTimeHeader(body []byte, kind string) ([]byte, error) {
	if len(body) < 4 || body[0] > 1 {
		return nil, fmt.Errorf("invalid capture %s version", kind)
	}
	start, width, middle, tail := 12, 4, 4, 4
	if body[0] == 1 {
		start, width = 20, 8
	}
	switch kind {
	case "mvhd":
		tail = 80
	case "tkhd":
		middle, tail = 8, 60
	}
	if len(body) != start+middle+width+tail {
		return nil, fmt.Errorf("invalid capture %s size", kind)
	}
	out := append([]byte{0}, body[1:4]...)
	out = append(out, body[start:start+middle]...)
	duration := uint64(binary.BigEndian.Uint32(body[start+middle:]))
	if width == 8 {
		duration = binary.BigEndian.Uint64(body[start+middle:])
	}
	out = binary.BigEndian.AppendUint64(out, duration)
	return append(out, body[start+middle+width:]...), nil
}

// CaptureFragment reports timing even when damaged media cannot be transformed.
// End includes usable decode endpoints; DurationMS excludes gaps and priming.
type CaptureFragment struct {
	Data       []byte
	DurationMS int
	End        MediaTime
}

// PrepareFragment shifts every decode time by offset in its track's scale,
// rounding the offset upward once per track. position is the absolute byte
// position where this piece's media will start beneath the canonical opening.
// Callers must finish reading and closing the input before using Data.
func (o *CaptureOpening) PrepareFragment(piece []byte, offset MediaTime, position uint64) (CaptureFragment, error) {
	var report CaptureFragment
	var inspectErr error
	report.DurationMS, inspectErr = inspectPiece(piece, o.data)
	decodes, end, timingErr := o.captureTimeline(piece, offset)
	report.End = end
	if err := errors.Join(inspectErr, timingErr); err != nil {
		return report, err
	}
	data, err := o.rewriteCapture(piece, decodes, position)
	if err != nil {
		return report, err
	}
	report.Data = data
	return report, nil
}

func (o *CaptureOpening) inspection() *pieceInspection {
	s := &pieceInspection{tracks: map[uint32]*inspectionTrack{}}
	for id, track := range o.tracks {
		copy := *track
		s.tracks[id] = &copy
	}
	return s
}

// Timing uses the piece's own movie even when its opening doesn't match.
// Sample bounds and description errors don't erase it; malformed runs do.
func (o *CaptureOpening) captureTimeline(piece []byte, offset MediaTime) (map[int64]uint64, MediaTime, error) {
	decodes := map[int64]uint64{}
	shifts := map[uint32]uint64{}
	var endpoint MediaTime
	boxes, result := inspectionBoxes(piece)
	s := &pieceInspection{tracks: map[uint32]*inspectionTrack{}}
	movie := false
	for _, m := range boxes {
		if m.kind == "moov" {
			if movie {
				result = errors.Join(result, errors.New("capture piece repeats its movie box"))
				continue
			}
			movie = true
			result = errors.Join(result, s.movie(piece[m.body:m.end]))
			for id, track := range s.tracks {
				shift, err := offset.inScale(track.scale)
				if err != nil {
					result = errors.Join(result, err)
					continue
				}
				shifts[id] = shift
			}
			continue
		}
		if m.kind != "moof" {
			continue
		}
		trafs, err := inspectionBoxes(piece[m.body:m.end])
		result = errors.Join(result, err)
		implicit := uint64(m.start)
		for _, traf := range trafs {
			if traf.kind != "traf" {
				continue
			}
			parts, err := children(piece[m.body+traf.body : m.body+traf.end])
			if err != nil {
				result = errors.Join(result, err)
				continue
			}
			tfhd, err := one(parts, "tfhd", "a capture track fragment")
			if err != nil {
				result = errors.Join(result, err)
				continue
			}
			d, err := s.defaults(tfhd, uint64(m.start), implicit)
			if err != nil {
				result = errors.Join(result, err)
				continue
			}
			id := binary.BigEndian.Uint32(tfhd[4:])
			if d.description == 0 || d.description > o.descriptions[id] {
				result = errors.Join(result, fmt.Errorf("invalid sample description %d for track %d", d.description, id))
			}
			d.track.ticks, d.track.timingBad = 0, false
			runEnd := d.base
			for _, run := range parts["trun"] {
				runEnd, err = s.run(run, d, runEnd)
				result = errors.Join(result, err)
			}
			implicit = runEnd
			tfdt, err := one(parts, "tfdt", "a capture track fragment")
			if err != nil || len(tfdt) < 4 || binary.BigEndian.Uint32(tfdt)&0xffffff != 0 || (tfdt[0] != 0 && tfdt[0] != 1) || (tfdt[0] == 0 && len(tfdt) != 8) || (tfdt[0] == 1 && len(tfdt) != 12) {
				result = errors.Join(result, errors.New("capture needs a valid explicit decode time"))
				continue
			}
			decode := uint64(binary.BigEndian.Uint32(tfdt[4:]))
			if tfdt[0] == 1 {
				decode = binary.BigEndian.Uint64(tfdt[4:])
			}
			shift, ok := shifts[binary.BigEndian.Uint32(tfhd[4:])]
			if !ok {
				continue
			}
			if shift > ^uint64(0)-decode || d.track.ticks > ^uint64(0)-(decode+shift) {
				result = errors.Join(result, errors.New("capture decode endpoint overflows"))
				continue
			}
			decode += shift
			fields, _ := inspectionBoxes(piece[m.body+traf.body : m.body+traf.end])
			for _, field := range fields {
				if field.kind == "tfdt" {
					decodes[m.body+traf.body+field.start] = decode
				}
			}
			if !d.track.timingBad && d.track.ticks != 0 {
				end := MediaTime{decode + d.track.ticks, d.track.scale}
				if end.After(endpoint) {
					endpoint = end
				}
			}
		}
	}
	return decodes, endpoint, result
}

type captureBox struct {
	box
	children []*captureBox
	time     []byte
	size     uint64
	large    bool
}

type captureGrowth struct {
	at    uint64
	bytes uint64
}

// Plan all insertions before relocating any addresses. This includes ancestor
// headers, so each old byte position has one mapping into the final layout.
func captureBoxes(data []byte, start int64, decodes map[int64]uint64, growth *[]captureGrowth, depth int) ([]*captureBox, error) {
	if depth > 2 {
		return nil, errors.New("unexpected nested capture fragment")
	}
	boxes, err := inspectionBoxes(data)
	if err != nil {
		return nil, err
	}
	var out []*captureBox
	for _, b := range boxes {
		body := data[b.body:b.end]
		original := b
		b.start, b.body, b.end = b.start+start, b.body+start, b.end+start
		n := &captureBox{box: b, size: uint64(b.end - b.start), large: b.body-b.start == 16}
		switch b.kind {
		case "moof", "traf":
			if b.kind == "moof" && depth != 0 || b.kind == "traf" && depth != 1 {
				return nil, errors.New("capture fragment has misplaced containers")
			}
			n.children, err = captureBoxes(body, b.body, decodes, growth, depth+1)
			if err != nil {
				return nil, err
			}
			for _, child := range n.children {
				n.size += child.size - uint64(child.end-child.start)
			}
		case "tfdt":
			decode, ok := decodes[b.start]
			if !ok || depth != 2 {
				return nil, errors.New("capture fragment has no usable decode time")
			}
			n.time = bytes.Clone(body[:4])
			if body[0] == 1 || decode > 1<<32-1 {
				n.time[0] = 1
				n.time = binary.BigEndian.AppendUint64(n.time, decode)
			} else {
				n.time = binary.BigEndian.AppendUint32(n.time, uint32(decode))
			}
			if len(n.time) > len(body) {
				*growth = append(*growth, captureGrowth{uint64(b.end), 4})
				n.size += 4
			}
		case "mdat", "styp":
			if depth != 0 {
				return nil, errors.New("misplaced capture media box")
			}
		case "mfhd":
			if depth != 1 {
				return nil, errors.New("misplaced capture fragment header")
			}
		case "tfhd", "trun", "sdtp", "sgpd", "sbgp", "subs":
			if depth != 2 {
				return nil, errors.New("misplaced capture track box")
			}
		default:
			if !capturePadding(b.kind) {
				return nil, fmt.Errorf("cannot relocate capture box %q", b.kind)
			}
		}
		if !n.large && (n.size > 1<<32-1 || binary.BigEndian.Uint32(data[original.start:]) == 0) {
			n.large = true
			n.size += 8
			*growth = append(*growth, captureGrowth{uint64(b.start + 8), 8})
		}
		out = append(out, n)
	}
	return out, nil
}

func (o *CaptureOpening) rewriteCapture(piece []byte, decodes map[int64]uint64, position uint64) ([]byte, error) {
	var growth []captureGrowth
	boxes, err := captureBoxes(piece[len(o.data):], int64(len(o.data)), decodes, &growth, 0)
	if err != nil {
		return nil, err
	}
	sort.Slice(growth, func(i, j int) bool { return growth[i].at < growth[j].at })
	move := func(at uint64) (uint64, error) {
		var extra uint64
		for _, g := range growth {
			if g.at > at {
				break
			}
			extra += g.bytes
		}
		// Subtract the capture's opening without an unsigned negative delta.
		if at >= uint64(len(o.data)) {
			at -= uint64(len(o.data))
			if at > ^uint64(0)-position {
				return 0, errors.New("joined capture address overflows")
			}
			at += position
		} else {
			before := uint64(len(o.data)) - at
			if before > position {
				// An explicit base can point into the discarded opening.
				// Rebase it to zero; relocateFragment adjusts each signed
				// offset to its mapped sample, whose bounds were inspected.
				return 0, nil
			}
			at = position - before
		}
		if extra > ^uint64(0)-at {
			return 0, errors.New("grown capture address overflows")
		}
		return at + extra, nil
	}
	data := bytes.Clone(piece)
	s := o.inspection()
	var size uint64
	for _, b := range boxes {
		if b.kind == "moof" {
			if err := s.relocateFragment(data[b.body:b.end], uint64(b.start), move); err != nil {
				return nil, err
			}
		}
		if b.size > uint64(^uint(0)>>1)-size {
			return nil, errors.New("grown capture size overflows")
		}
		size += b.size
	}
	if size > ^uint64(0)-position {
		return nil, errors.New("joined capture size overflows")
	}
	out := make([]byte, 0, int(size))
	for _, b := range boxes {
		out = b.appendTo(out, data)
	}
	return out, nil
}

func (b *captureBox) appendTo(out, data []byte) []byte {
	if b.large {
		out = binary.BigEndian.AppendUint32(out, 1)
		out = append(out, b.kind...)
		out = binary.BigEndian.AppendUint64(out, b.size)
	} else {
		out = binary.BigEndian.AppendUint32(out, uint32(b.size))
		out = append(out, b.kind...)
	}
	switch {
	case b.children != nil:
		for _, child := range b.children {
			out = child.appendTo(out, data)
		}
	case b.time != nil:
		out = append(out, b.time...)
	default:
		out = append(out, data[b.body:b.end]...)
	}
	return out
}
