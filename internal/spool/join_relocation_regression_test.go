package spool_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gitdek/onair/internal/mp4"
	"github.com/gitdek/onair/internal/spool"
)

func TestJoinUsesCleanDestinationForEveryDiskOperation(t *testing.T) {
	for _, occupied := range []string{"neither", "outside", "recording"} {
		t.Run(occupied, func(t *testing.T) {
			opening, piece := sample36(0, 250, "whole")
			r := recording36(t, opening)
			write36(t, name36(r, 1), piece)
			outside := t.TempDir()
			child := filepath.Join(outside, "child")
			if err := os.Mkdir(child, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(child, filepath.Join(r.Dir, "link")); err != nil {
				t.Fatal(err)
			}
			r = spool.Open(r.Dir + "/./")
			dst := r.Dir + "/link/../joined.mp4"
			clean := filepath.Clean(dst)
			elsewhere := filepath.Join(outside, "joined.mp4")
			kept := []byte("belongs to someone else")
			write36(t, hidden36(elsewhere), kept)
			if occupied == "outside" {
				write36(t, elsewhere, kept)
			} else if occupied == "recording" {
				write36(t, clean, kept)
			}
			flushes := 0
			s := r.Staging(spool.StageOptions{SyncDir: func(dir string) error {
				if dir != r.Dir {
					t.Fatalf("SyncDir got %q, want supplied %q", dir, r.Dir)
				}
				flushes++
				f, err := os.Open(dir)
				if err != nil {
					return err
				}
				defer f.Close()
				return f.Sync()
			}})
			report, err := s.PrepareJoin(dst, []int{1})
			if occupied == "recording" {
				if err == nil {
					t.Fatal("preparation ignored the occupied cleaned destination")
				}
				absent36(t, hidden36(clean))
				write36(t, hidden36(clean), piece)
				if err := s.PublishJoin(dst); err == nil {
					t.Fatal("publication ignored the occupied cleaned destination")
				}
				if !bytes.Equal(read36(t, clean), kept) {
					t.Fatal("publication changed the competing file")
				}
			} else {
				if err != nil || len(report.Omitted) != 0 {
					t.Fatalf("prepare cleaned destination: %+v, %v", report, err)
				}
				absent36(t, clean)
				if err := s.PublishJoin(dst); err != nil {
					t.Fatal(err)
				}
				same36(t, clean, hidden36(clean))
				if err := spool.Open(r.Dir).Staging(spool.StageOptions{}).PublishJoin(dst); err != nil {
					t.Fatalf("publication retry: %v", err)
				}
				if !bytes.Equal(read36(t, clean), piece) {
					t.Fatal("publication changed the prepared bytes")
				}
			}
			if err := s.DiscardJoin(dst); err != nil {
				t.Fatal(err)
			}
			absent36(t, hidden36(clean))
			if occupied == "outside" {
				if !bytes.Equal(read36(t, elsewhere), kept) {
					t.Fatal("changed the outside file")
				}
			} else {
				absent36(t, elsewhere)
			}
			if flushes == 0 || !bytes.Equal(read36(t, hidden36(elsewhere)), kept) || !bytes.Equal(read36(t, name36(r, 1)), piece) {
				t.Fatal("join did not flush or changed an original or outside hidden file")
			}
		})
	}
}

type joinedBox struct {
	kind             string
	start, body, end int
}

// Walk the prepared bytes independently of inspection, so a swallowed moof
// or a sample that addresses an earlier piece cannot pass on bounds alone.
func joinedBoxes(t *testing.T, data []byte, start, end int) []joinedBox {
	t.Helper()
	var boxes []joinedBox
	for at := start; at < end; {
		if end-at < 8 {
			t.Fatal("short joined box header")
		}
		size := uint64(binary.BigEndian.Uint32(data[at:]))
		body := at + 8
		if size == 0 {
			t.Fatal("joined box still extends to EOF")
		}
		if size == 1 {
			if end-at < 16 {
				t.Fatal("short joined large-size header")
			}
			size = binary.BigEndian.Uint64(data[at+8:])
			body += 8
		}
		if size < uint64(body-at) || size > uint64(end-at) {
			t.Fatal("joined box has invalid bounds")
		}
		boxes = append(boxes, joinedBox{string(data[at+4 : at+8]), at, body, at + int(size)})
		at += int(size)
	}
	return boxes
}

func TestJoinBoundsEndSizedMediaAndRelocatesAbsoluteSamples(t *testing.T) {
	for _, c := range []struct {
		name            string
		toEnd, absolute bool
	}{
		{"end-sized relative media", true, false},
		{"absolute sample bases", false, true},
		{"end-sized media with absolute bases", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			firstConfig := fragment36{scale: 1000, trexDur: 125, trexSize: 2, version: 1,
				explicit: c.absolute, toEnd: c.toEnd, payload: []byte("aabb"),
				runs: []run36{{count: 1}, {count: 1, continuing: true}}}
			opening, first := fixture36(firstConfig)
			secondConfig := firstConfig
			secondConfig.toEnd, secondConfig.large = false, true
			secondConfig.decode, secondConfig.payload = 9000000000, []byte("ccdd")
			_, second := fixture36(secondConfig)
			thirdConfig := firstConfig
			thirdConfig.decode, thirdConfig.payload = 9000001000, []byte("eeff")
			_, third := fixture36(thirdConfig)
			r := recording36(t, opening)
			originals := map[int][]byte{1: first, 4: second, 7: third}
			for n, piece := range originals {
				if duration, err := mp4.Inspect(bytes.NewReader(piece), opening); duration != 250 || err != nil {
					t.Fatalf("piece %d: %d, %v", n, duration, err)
				}
				write36(t, name36(r, n), piece)
			}
			s := r.Staging(spool.StageOptions{})
			dst := filepath.Join(r.Dir, "joined.mp4")
			report, err := s.PrepareJoin(dst, []int{1, 2, 4, 7})
			if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{250, 4000, 250, 250}) {
				t.Fatalf("preparation: %+v, %v", report, err)
			}
			absent36(t, dst)
			joined := read36(t, hidden36(dst))
			if duration, err := mp4.Inspect(bytes.NewReader(joined), opening); duration != 750 || err != nil {
				t.Fatalf("joined duration %d, error %v; want all three fragments", duration, err)
			}
			boxes := joinedBoxes(t, joined, len(opening), len(joined))
			if len(boxes) != 6 {
				t.Fatalf("got %d top-level media boxes, want three moof/mdat pairs", len(boxes))
			}
			for i, want := range []struct {
				decode  uint64
				payload string
			}{{0, "aabb"}, {9000000000, "ccdd"}, {9000001000, "eeff"}} {
				moof, mdat := boxes[2*i], boxes[2*i+1]
				if moof.kind != "moof" || mdat.kind != "mdat" || string(joined[mdat.body:mdat.end]) != want.payload {
					t.Fatalf("fragment %d lost its bounded media", i)
				}
				var tfhd, tfdt []byte
				var runs [][]byte
				for _, child := range joinedBoxes(t, joined, moof.body, moof.end) {
					if child.kind != "traf" {
						continue
					}
					for _, field := range joinedBoxes(t, joined, child.body, child.end) {
						body := joined[field.body:field.end]
						switch field.kind {
						case "tfhd":
							tfhd = body
						case "tfdt":
							tfdt = body
						case "trun":
							runs = append(runs, body)
						}
					}
				}
				if len(tfhd) < 8 || len(tfdt) != 12 || tfdt[0] != 1 || binary.BigEndian.Uint64(tfdt[4:]) != want.decode || len(runs) != 2 {
					t.Fatalf("fragment %d lost its timing or runs", i)
				}
				base := int64(moof.start)
				if c.absolute {
					if len(tfhd) < 16 || binary.BigEndian.Uint32(tfhd)&1 == 0 {
						t.Fatal("absolute sample base is missing")
					}
					base = int64(binary.BigEndian.Uint64(tfhd[8:]))
				}
				at := base
				for j, run := range runs {
					if len(run) < 8 || binary.BigEndian.Uint32(run[4:]) != 1 {
						t.Fatal("sample count changed")
					}
					if binary.BigEndian.Uint32(run)&1 != 0 {
						if len(run) < 12 {
							t.Fatal("missing run offset")
						}
						at = base + int64(int32(binary.BigEndian.Uint32(run[8:])))
					}
					if at != int64(mdat.body+2*j) || string(joined[at:at+2]) != want.payload[2*j:2*j+2] {
						t.Fatalf("fragment %d run %d addresses %d, want its own sample at %d", i, j, at, mdat.body+2*j)
					}
					at += 2
				}
			}
			if err := s.PublishJoin(dst); err != nil {
				t.Fatal(err)
			}
			if err := s.DiscardJoin(dst); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(read36(t, dst), joined) || !bytes.Equal(read36(t, filepath.Join(r.Dir, "init.mp4")), opening) {
				t.Fatal("publication changed prepared bytes or the opening")
			}
			for n, piece := range originals {
				if !bytes.Equal(read36(t, name36(r, n)), piece) {
					t.Fatalf("piece %d changed", n)
				}
			}
		})
	}
}

func TestCaptureJoinGrowsExtendedParentsAndContinuingRuns(t *testing.T) {
	op := read36(t, filepath.Join("testdata", "writer", "init.mp4"))
	large := func(kind string, body []byte) []byte {
		return cat36(u36(1), []byte(kind), q36(uint64(16+len(body))), body)
	}
	fragment := func(grown bool) []byte {
		decode := full36(0, 0, u36(26))
		if grown {
			decode = full36(1, 0, q36(1<<33+26))
		}
		makeMoof := func(offset uint32) []byte {
			return large("moof", cat36(box36("mfhd", full36(0, 0, u36(1))),
				large("traf", cat36(
					box36("tfhd", full36(0, 0x020018, u36(1), u36(1), u36(2))),
					box36("tfdt", decode),
					box36("trun", full36(0, 1, u36(1), u36(offset))),
					box36("trun", full36(0, 0, u36(1)))))))
		}
		header := 8
		media := cat36(u36(0), []byte("mdat"), []byte("aabb"))
		if grown {
			header = 16
			media = large("mdat", []byte("aabb"))
		}
		return cat36(makeMoof(uint32(len(makeMoof(0))+header)), media)
	}
	piece := cat36(op, fragment(false))
	r := recording36(t, op)
	write36(t, name36(r, 1), piece)
	dst := filepath.Join(r.Dir, "extended.mp4")
	report, err := r.Staging(spool.StageOptions{}).PrepareCaptureJoin(dst, []int{1}, []spool.Capture{
		{FirstPiece: 1, Opening: op, OffsetTicks: 1 << 33, OffsetTimescale: 600},
	})
	if err != nil || len(report.Omitted) != 0 || !reflect.DeepEqual(report.DurationsMS, []int{4}) || report.EndTicks != 1<<33+28 || report.EndTimescale != 600 {
		t.Fatalf("extended parents: %+v, %v", report, err)
	}
	if !bytes.Equal(read36(t, hidden36(dst)), cat36(op, fragment(true))) || !bytes.Equal(read36(t, name36(r, 1)), piece) {
		t.Fatal("growth changed continuing sample addresses or the original")
	}
	absent36(t, dst)
}

func TestCaptureJoinOmittedFinalTimingSetsNextCaptureOffset(t *testing.T) {
	op := read36(t, filepath.Join("testdata", "writer", "init.mp4"))
	fragment := func(decode uint64) []byte {
		makeMoof := func(offset uint32) []byte {
			return box36("moof", box36("mfhd", full36(0, 0, u36(1))),
				box36("traf",
					box36("tfhd", full36(0, 0x02001a, u36(1), u36(1), u36(125), u36(4))),
					box36("tfdt", full36(1, 0, q36(decode))),
					box36("trun", full36(0, 1, u36(1), u36(offset)))))
		}
		return cat36(makeMoof(uint32(len(makeMoof(0))+8)), box36("mdat", []byte("abcd")))
	}
	for _, defect := range []string{"opening timestamp", "longer movie", "sample description"} {
		t.Run(defect, func(t *testing.T) {
			first := cat36(op, fragment(26))
			last := cat36(op, fragment(9000))
			switch defect {
			case "opening timestamp":
				at := bytes.Index(last, []byte("mvhd")) + 8
				last[at] ^= 1
			case "longer movie":
				at := bytes.Index(last, []byte("moov")) - 4
				size := binary.BigEndian.Uint32(last[at:])
				end := at + int(size)
				last = cat36(last[:end], box36("free"), last[end:])
				binary.BigEndian.PutUint32(last[at:], size+8)
			case "sample description":
				at := bytes.Index(last, []byte("tfhd")) + 12
				binary.BigEndian.PutUint32(last[at:], 2)
			}
			r := recording36(t, op)
			write36(t, name36(r, 1), first)
			write36(t, name36(r, 2), last)
			write36(t, name36(r, 3), first)
			s := r.Staging(spool.StageOptions{})
			captures := []spool.Capture{{FirstPiece: 1, Opening: op, OffsetTicks: 1, OffsetTimescale: 8}}
			dst := filepath.Join(r.Dir, "omitted-end.mp4")
			report, err := s.PrepareCaptureJoin(dst, []int{1, 2}, captures)
			if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{209, 209}) || report.EndTicks != 9200 || report.EndTimescale != 600 {
				t.Fatalf("omitted final piece lost its endpoint: %+v, %v", report, err)
			}
			if !bytes.Equal(read36(t, hidden36(dst)), cat36(op, fragment(101))) {
				t.Fatal("omitted final piece was copied")
			}
			absent36(t, dst)
			// The caller adds a measured eighth of a second to that endpoint.
			captures = append(captures, spool.Capture{FirstPiece: 3, Opening: op,
				OffsetTicks: report.EndTicks*8 + uint64(report.EndTimescale), OffsetTimescale: report.EndTimescale * 8})
			next := filepath.Join(r.Dir, "later-capture.mp4")
			report, err = s.PrepareCaptureJoin(next, []int{1, 2, 3}, captures)
			if err != nil || !reflect.DeepEqual(report.Omitted, []int{2}) || !reflect.DeepEqual(report.DurationsMS, []int{209, 209, 209}) || report.EndTicks != 9426 || report.EndTimescale != 600 {
				t.Fatalf("later capture lost the omitted gap: %+v, %v", report, err)
			}
			if !bytes.Equal(read36(t, hidden36(next)), cat36(op, fragment(101), fragment(9301))) {
				t.Fatal("later capture did not retain the caller's full gap")
			}
			absent36(t, next)
			if !bytes.Equal(read36(t, name36(r, 1)), first) || !bytes.Equal(read36(t, name36(r, 2)), last) || !bytes.Equal(read36(t, name36(r, 3)), first) {
				t.Fatal("preparation changed original pieces")
			}
		})
	}
}
