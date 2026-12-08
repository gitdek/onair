package mp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Inspect consumes a complete piece, including its copy of opening. It checks
// box structure and declared sample extents, not whether a decoder can play it.
// Duration is the longest track's summed sample durations, rounded up once to
// milliseconds. Decode times and composition offsets do not lengthen a piece.
// Usable timing survives damaged media; only absent timing gets the 4000 ms
// fallback. No file is written, so callers can inspect before staging bytes.
func Inspect(r io.Reader, opening []byte) (int, error) {
	data, readErr := io.ReadAll(r)
	duration, err := inspectPiece(data, opening)
	return duration, errors.Join(readErr, err)
}

func inspectPiece(data, opening []byte) (int, error) {
	s := pieceInspection{tracks: map[uint32]*inspectionTrack{}}
	var err error
	if len(opening) == 0 || !bytes.HasPrefix(data, opening) {
		err = errors.New("piece doesn't start with this recording's opening segment")
	}
	boxes, boxErr := inspectionBoxes(data)
	err = errors.Join(err, boxErr)
	boundary, movie, fragments := false, false, false
	for _, b := range boxes {
		if b.end == int64(len(opening)) {
			boundary = true
		}
		body := data[b.body:b.end]
		switch b.kind {
		case "moov":
			if movie || fragments {
				err = errors.Join(err, errors.New("movie box is outside the opening or repeated"))
				continue
			}
			if b.end > int64(len(opening)) {
				err = errors.Join(err, errors.New("movie box is outside the opening"))
			}
			// A mismatched opening still supplies this piece's own timing.
			movie = true
			err = errors.Join(err, inspectStructure(body, 0), s.movie(body))
		case "moof":
			fragments = true
			if !movie || b.start < int64(len(opening)) {
				err = errors.Join(err, errors.New("movie fragment comes before the opening ends"))
			}
			err = errors.Join(err, inspectStructure(body, 0), s.fragment(body, uint64(b.start)))
		case "mdat":
			if b.start < int64(len(opening)) {
				err = errors.Join(err, errors.New("media data is in the opening"))
			}
			s.media = append(s.media, sampleExtent{uint64(b.body), uint64(b.end)})
		case "mfra":
			err = errors.Join(err, inspectStructure(body, 0))
		}
	}
	if !boundary || !movie || !fragments {
		err = errors.Join(err, errors.New("piece needs a complete opening and movie fragments"))
	}
	if len(s.media) == 0 {
		err = errors.Join(err, errors.New("piece has no media data"))
	}
	for _, sample := range s.samples {
		contained := false
		for _, media := range s.media {
			if sample.start >= media.start && sample.end <= media.end {
				contained = true
				break
			}
		}
		if !contained {
			err = errors.Join(err, fmt.Errorf("sample data at %d..%d is outside media data", sample.start, sample.end))
			break
		}
	}
	duration, durationErr := s.milliseconds()
	return duration, errors.Join(err, durationErr)
}

// FragmentForJoin prepares the media of a piece already accepted by Inspect.
// shift is the number of fragment bytes already in the join, after its opening.
// It may change piece's buffer: absolute sample bases move, and a box extending
// to EOF gets an explicit 64-bit size so it cannot swallow the next piece.
// Sample offsets account for that larger header; timestamps are left alone.
func FragmentForJoin(piece, opening []byte, shift uint64) ([]byte, error) {
	if len(opening) == 0 || !bytes.HasPrefix(piece, opening) {
		return nil, errors.New("piece doesn't start with this recording's opening segment")
	}
	boxes, err := inspectionBoxes(piece)
	if err != nil {
		return nil, err
	}
	s := pieceInspection{tracks: map[uint32]*inspectionTrack{}}
	var throughEnd *box
	for _, b := range boxes {
		if b.kind == "moov" {
			if err := s.movie(piece[b.body:b.end]); err != nil {
				return nil, err
			}
		}
		if binary.BigEndian.Uint32(piece[b.start:]) == 0 {
			if b.start < int64(len(opening)) {
				return nil, errors.New("opening contains an end-sized box")
			}
			throughEnd = &b
		}
	}
	move := func(at uint64) (uint64, error) {
		delta := shift
		if throughEnd != nil && at >= uint64(throughEnd.body) {
			if delta > ^uint64(0)-8 {
				return 0, errors.New("joined sample offset overflows")
			}
			delta += 8
		}
		if at > ^uint64(0)-delta {
			return 0, errors.New("joined sample offset overflows")
		}
		return at + delta, nil
	}
	for _, b := range boxes {
		if b.kind == "moof" {
			if err := s.relocateFragment(piece[b.body:b.end], uint64(b.start), move); err != nil {
				return nil, err
			}
		}
	}
	fragment := piece[len(opening):]
	if throughEnd == nil {
		return fragment, nil
	}
	if len(fragment) > int(^uint(0)>>1)-8 {
		return nil, errors.New("joined fragment size overflows")
	}
	binary.BigEndian.PutUint32(piece[throughEnd.start:], 1)
	cut := int(throughEnd.body) - len(opening)
	bounded := make([]byte, len(fragment)+8)
	copy(bounded, fragment[:cut])
	binary.BigEndian.PutUint64(bounded[cut:], uint64(throughEnd.end-throughEnd.start)+8)
	copy(bounded[cut+8:], fragment[cut:])
	return bounded, nil
}

func (s *pieceInspection) relocateFragment(body []byte, start uint64, move func(uint64) (uint64, error)) error {
	parts, err := children(body)
	if err != nil {
		return err
	}
	implicit := start
	for _, traf := range parts["traf"] {
		track, err := children(traf)
		if err != nil {
			return err
		}
		tfhd, err := one(track, "tfhd", "a track fragment")
		if err != nil {
			return err
		}
		d, err := s.defaults(tfhd, start, implicit)
		if err != nil {
			return err
		}
		base, err := move(d.base)
		if err != nil {
			return err
		}
		if binary.BigEndian.Uint32(tfhd)&1 != 0 {
			binary.BigEndian.PutUint64(tfhd[8:], base)
		}
		end := d.base
		for _, trun := range track["trun"] {
			next, err := s.run(trun, d, end)
			if err != nil {
				return err
			}
			if binary.BigEndian.Uint32(trun)&1 != 0 {
				offset := int64(int32(binary.BigEndian.Uint32(trun[8:])))
				at := d.base + uint64(offset)
				if offset < 0 {
					at = d.base - uint64(-offset)
				}
				at, err = move(at)
				if err != nil {
					return err
				}
				// The run offset is signed even when its base is 64 bits.
				if (at >= base && at-base > 1<<31-1) || (at < base && base-at > 1<<31) {
					return errors.New("joined run offset exceeds signed 32 bits")
				}
				binary.BigEndian.PutUint32(trun[8:], uint32(at-base))
			}
			end = next
		}
		implicit = end
	}
	return nil
}

type inspectionTrack struct {
	scale, duration, size uint32
	description           uint32
	ticks                 uint64
	timingBad             bool
}

type sampleExtent struct{ start, end uint64 }

type pieceInspection struct {
	tracks  map[uint32]*inspectionTrack
	media   []sampleExtent
	samples []sampleExtent
}

// Keep complete boxes before an error so timing before damaged media survives.
func inspectionBoxes(data []byte) ([]box, error) {
	var boxes []box
	r := bytes.NewReader(data)
	for at := int64(0); at < int64(len(data)); {
		b, err := header(r, at, int64(len(data)))
		if err != nil {
			return boxes, err
		}
		boxes = append(boxes, b)
		at = b.end
	}
	return boxes, nil
}

// These containers hold boxes directly. Sample descriptions and codec bytes
// are opaque here; their contents are not a sequence of ordinary box headers.
func inspectStructure(data []byte, depth int) error {
	if depth > 64 {
		return errors.New("boxes are nested too deeply")
	}
	boxes, err := inspectionBoxes(data)
	for _, b := range boxes {
		switch b.kind {
		case "moov", "trak", "mdia", "minf", "dinf", "stbl", "edts", "mvex", "moof", "traf", "mfra", "udta":
			err = errors.Join(err, inspectStructure(data[b.body:b.end], depth+1))
		}
	}
	return err
}

func (s *pieceInspection) movie(body []byte) error {
	parts, err := children(body)
	if err != nil {
		return err
	}
	for _, trak := range parts["trak"] {
		track, err := children(trak)
		if err != nil {
			return err
		}
		tkhd, err := one(track, "tkhd", "a track")
		if err != nil {
			return err
		}
		mdia, err := one(track, "mdia", "a track")
		if err != nil {
			return err
		}
		media, err := children(mdia)
		if err != nil {
			return err
		}
		mdhd, err := one(media, "mdhd", "a track's media")
		if err != nil {
			return err
		}
		id, err := inspectionTimeField(tkhd, "tkhd")
		if err != nil {
			return err
		}
		scale, err := inspectionTimeField(mdhd, "mdhd")
		if err != nil {
			return err
		}
		if id == 0 || s.tracks[id] != nil {
			return fmt.Errorf("invalid or repeated track %d", id)
		}
		s.tracks[id] = &inspectionTrack{scale: scale}
	}
	if len(s.tracks) == 0 {
		return errors.New("movie has no tracks")
	}
	seen := map[uint32]bool{}
	for _, mvex := range parts["mvex"] {
		defaults, err := children(mvex)
		if err != nil {
			return err
		}
		for _, trex := range defaults["trex"] {
			if len(trex) != 24 || trex[0] != 0 {
				return errors.New("invalid trex box")
			}
			id := binary.BigEndian.Uint32(trex[4:])
			t := s.tracks[id]
			if t == nil || seen[id] {
				return fmt.Errorf("invalid or repeated defaults for track %d", id)
			}
			seen[id] = true
			t.description = binary.BigEndian.Uint32(trex[8:])
			t.duration = binary.BigEndian.Uint32(trex[12:])
			t.size = binary.BigEndian.Uint32(trex[16:])
		}
	}
	return nil
}

// Both track ID and timescale follow the creation and modification times.
func inspectionTimeField(data []byte, kind string) (uint32, error) {
	if len(data) < 4 || data[0] > 1 {
		return 0, fmt.Errorf("invalid %s box version", kind)
	}
	skip := 8
	if data[0] == 1 {
		skip = 16
	}
	v, err := field(data, skip, 4, kind)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(v), nil
}

type fragmentDefaults struct {
	track          *inspectionTrack
	base           uint64
	duration, size uint32
	description    uint32
	empty          bool
}

func (s *pieceInspection) fragment(body []byte, start uint64) error {
	parts, err := children(body)
	if err != nil {
		return err
	}
	mfhd, err := one(parts, "mfhd", "a movie fragment")
	if err != nil {
		return err
	}
	if len(mfhd) != 8 || mfhd[0] != 0 || len(parts["traf"]) == 0 {
		return errors.New("invalid movie fragment header or missing track fragments")
	}
	// Without a base flag, the first traf uses moof; subsequent trafs use
	// the end of the data defined by the preceding track fragment.
	implicit := start
	var result error
	for _, traf := range parts["traf"] {
		end, err := s.trackFragment(traf, start, implicit)
		result = errors.Join(result, err)
		implicit = end
	}
	return result
}

func (s *pieceInspection) trackFragment(body []byte, start, implicit uint64) (uint64, error) {
	parts, err := children(body)
	if err != nil {
		return implicit, err
	}
	tfhd, err := one(parts, "tfhd", "a track fragment")
	if err != nil {
		return implicit, err
	}
	d, err := s.defaults(tfhd, start, implicit)
	if err != nil {
		return implicit, err
	}
	var result error
	if len(parts["tfdt"]) > 1 {
		result = errors.New("repeated decode time")
	}
	for _, tfdt := range parts["tfdt"] {
		if len(tfdt) < 4 || (tfdt[0] != 0 && tfdt[0] != 1) || (tfdt[0] == 0 && len(tfdt) != 8) || (tfdt[0] == 1 && len(tfdt) != 12) {
			result = errors.Join(result, errors.New("invalid decode time"))
		}
	}
	if len(parts["trun"]) == 0 && !d.empty {
		result = errors.Join(result, errors.New("track fragment has no runs"))
	}
	end := d.base
	for _, trun := range parts["trun"] {
		next, err := s.run(trun, d, end)
		result = errors.Join(result, err)
		end = next
	}
	return end, result
}

func (s *pieceInspection) defaults(data []byte, start, implicit uint64) (fragmentDefaults, error) {
	var d fragmentDefaults
	if len(data) < 8 || data[0] != 0 {
		return d, errors.New("invalid tfhd box")
	}
	flags := binary.BigEndian.Uint32(data[:4])
	if flags & ^uint32(0x03003b) != 0 || flags&0x020001 == 0x020001 {
		return d, errors.New("invalid tfhd flags")
	}
	id := binary.BigEndian.Uint32(data[4:])
	d.track = s.tracks[id]
	if d.track == nil {
		return d, fmt.Errorf("fragment for unknown track %d", id)
	}
	d.base, d.duration, d.size = implicit, d.track.duration, d.track.size
	d.description = d.track.description
	d.empty = flags&0x010000 != 0
	if flags&0x020000 != 0 {
		d.base = start
	}
	at := 8
	for _, option := range []struct {
		flag uint32
		size int
	}{{1, 8}, {2, 4}, {8, 4}, {16, 4}, {32, 4}} {
		if flags&option.flag == 0 {
			continue
		}
		if len(data)-at < option.size {
			return d, errors.New("tfhd optional field is cut short")
		}
		switch option.flag {
		case 1:
			d.base = binary.BigEndian.Uint64(data[at:])
		case 2:
			d.description = binary.BigEndian.Uint32(data[at:])
		case 8:
			d.duration = binary.BigEndian.Uint32(data[at:])
		case 16:
			d.size = binary.BigEndian.Uint32(data[at:])
		}
		at += option.size
	}
	if at != len(data) {
		return d, errors.New("tfhd has unexpected fields")
	}
	return d, nil
}

func (s *pieceInspection) run(data []byte, d fragmentDefaults, previous uint64) (uint64, error) {
	if len(data) < 8 || data[0] > 1 {
		d.track.timingBad = true
		return previous, errors.New("invalid trun box")
	}
	flags := binary.BigEndian.Uint32(data[:4]) & 0xffffff
	if flags & ^uint32(0xf05) != 0 || flags&0x404 == 0x404 {
		d.track.timingBad = true
		return previous, errors.New("invalid trun flags")
	}
	count := uint64(binary.BigEndian.Uint32(data[4:]))
	at := 8
	start := previous
	var result error
	if flags&1 != 0 {
		if len(data)-at < 4 {
			d.track.timingBad = true
			return previous, errors.New("trun offset is cut short")
		}
		offset := int64(int32(binary.BigEndian.Uint32(data[at:])))
		if offset < 0 {
			if d.base < uint64(-offset) {
				result = errors.New("trun offset is before the file")
			} else {
				start = d.base - uint64(-offset)
			}
		} else if uint64(offset) > ^uint64(0)-d.base {
			result = errors.New("trun offset overflows")
		} else {
			start = d.base + uint64(offset)
		}
		at += 4
	}
	if flags&4 != 0 {
		at += 4
	}
	width := 0
	for flag := uint32(0x100); flag <= 0x800; flag <<= 1 {
		if flags&flag != 0 {
			width += 4
		}
	}
	if at > len(data) || count*uint64(width) != uint64(len(data)-at) {
		d.track.timingBad = true
		return previous, errors.New("trun sample fields don't fit its count")
	}
	ticks, size := count*uint64(d.duration), count*uint64(d.size)
	if flags&0x100 != 0 {
		ticks = 0
	}
	if flags&0x200 != 0 {
		size = 0
	}
	// With no per-sample fields the products above suffice, even for a bogus
	// count of billions. Otherwise the checked box size bounds this loop.
	if width != 0 {
		for i := uint64(0); i < count; i++ {
			if flags&0x100 != 0 {
				ticks += uint64(binary.BigEndian.Uint32(data[at:]))
				at += 4
			}
			if flags&0x200 != 0 {
				size += uint64(binary.BigEndian.Uint32(data[at:]))
				at += 4
			}
			if flags&0x400 != 0 {
				at += 4
			}
			if flags&0x800 != 0 {
				at += 4
			}
		}
	}
	if ticks > ^uint64(0)-d.track.ticks {
		d.track.timingBad = true
		result = errors.Join(result, errors.New("track duration overflows"))
	} else {
		d.track.ticks += ticks
	}
	if d.empty && count != 0 {
		d.track.timingBad = true
		result = errors.Join(result, errors.New("empty track fragment declares samples"))
	}
	if size > ^uint64(0)-start {
		return previous, errors.Join(result, errors.New("sample extent overflows"))
	}
	end := start + size
	if count != 0 {
		// Samples in a run are contiguous, so their combined extent must fit
		// within one mdat payload, never spilling into a header or another box.
		s.samples = append(s.samples, sampleExtent{start, end})
	}
	return end, result
}

func (s *pieceInspection) milliseconds() (int, error) {
	longest := uint64(0)
	limit := uint64(^uint(0) >> 1)
	for _, t := range s.tracks {
		if t.scale == 0 || t.ticks == 0 {
			continue
		}
		scale := uint64(t.scale)
		seconds, rest := t.ticks/scale, t.ticks%scale
		fraction := (rest*1000 + scale - 1) / scale
		if seconds > limit/1000 || seconds*1000 > limit-fraction {
			return int(limit), errors.New("piece duration exceeds integer milliseconds")
		}
		if ms := seconds*1000 + fraction; ms > longest {
			longest = ms
		}
	}
	if longest == 0 {
		return 4000, nil
	}
	return int(longest), nil
}
