package recorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/delivery"
)

// exerciseApp49 repeats the preceding driver's fault-harness workload through
// the ACTUAL App callbacks. It stops supplying input as soon as a durable
// boundary fails. There is no replacement recorder or model in this harness.
func exerciseApp49(p *rig49, opts SessionOptions, scenario string) error {
	if err := p.open(opts); err != nil {
		return err
	}
	if err := wait49(p.d); err != nil {
		return err
	}
	if scenario == "legacy" || scenario == "retention" {
		p.app.Menu(Quit)
		return wait49(p.d)
	}
	p.app.Menu(Start)
	if err := wait49(p.d); err != nil {
		return err
	}
	if scenario == "permission" {
		p.app.Menu(Stop)
		if err := wait49(p.d); err != nil {
			return err
		}
		p.app.Menu(Quit)
		return wait49(p.d)
	}
	p.app.Event(Started, "")
	if err := wait49(p.d); err != nil {
		return err
	}
	o, m := media45(0, 1000, "app fault sweep")
	p.app.Segment(true, o)
	if err := wait49(p.d); err != nil {
		return err
	}
	p.app.Segment(false, m)
	if err := wait49(p.d); err != nil {
		return err
	}
	p.app.Menu(Stop)
	if err := wait49(p.d); err != nil {
		return err
	}
	p.app.Event(Finished, "3 sound buffers were dropped")
	if err := wait49(p.d); err != nil {
		return err
	}
	p.app.Menu(Quit)
	return wait49(p.d)
}

func optionalSession49(t *testing.T, root string) disk45 {
	t.Helper()
	var k disk45
	b, err := os.ReadFile(filepath.Join(root, "session.json"))
	if os.IsNotExist(err) {
		return k
	}
	must45(t, err)
	must45(t, json.Unmarshal(b, &k))
	return k
}

func TestApp49EveryBoundaryRecovery(t *testing.T) {
	// Assert the proposed integration API before constructing fault fixtures.
	probe := new49(t)
	must45(t, probe.open(SessionOptions{}))
	probe.wait()
	points := map[string]bool{}
	for _, scenario := range []string{"capture", "permission", "legacy", "retention"} {
		exhausted := false
		for nth := 1; nth <= 600; nth++ {
			p := new49(t)
			var legacyDir, retainedDir, retainedName string
			var legacyBytes []byte
			if scenario == "permission" {
				p.config.Microphone = true
			}
			if scenario == "legacy" {
				r, want := legacy49(t, p.root, "2026-12-01 10.00.00", 1)
				legacyDir, legacyBytes = r.Dir, want
				write45(t, filepath.Join(r.Dir, ".piece-000002.mp4.part"), []byte("unfinished"))
			}
			if scenario == "retention" {
				must45(t, p.open(SessionOptions{}))
				p.wait()
				_, retainedDir = p.start()
				p.feed(1)
				p.end()
				retainedName = pieces45(t, retainedDir).JoinedName
				p.time(handedAt49(t, retainedDir).Add(delivery.Keep))
			}
			var mu sync.Mutex
			calls, later := 0, 0
			hit := ""
			opts := SessionOptions{Boundary: func(point string) error {
				mu.Lock()
				defer mu.Unlock()
				if hit != "" {
					later++
					return cut49
				}
				points[point] = true
				calls++
				if calls == nth {
					hit = point
					return cut49
				}
				return nil
			}}
			err := exerciseApp49(p, opts, scenario)
			if p.d != nil {
				_ = wait49(p.d)
			}
			mu.Lock()
			at := hit
			after := later
			mu.Unlock()
			if at == "" {
				must45(t, err)
				exhausted = true
				break
			}
			if err == nil || after != 0 {
				t.Fatalf("%s cut %d (%s): error %v, %d later boundaries", scenario, nth, at, err, after)
			}
			k := optionalSession49(t, p.root)
			dir := k.Directories[1]
			if dir == "" {
				dir = legacyDir
			}
			if dir == "" {
				dir = retainedDir
			}
			var namedPiece []byte
			if dir != "" {
				namedPiece, _ = os.ReadFile(filepath.Join(dir, "piece-000001.mp4"))
			}
			before := map[string]os.FileInfo{}
			for _, name := range movieNames49(t, p.out) {
				info, err := os.Stat(filepath.Join(p.out, name))
				must45(t, err)
				before[name] = info
			}
			wantEnd := k.Records[1].Phase != session.Absent || scenario == "legacy" && k.NextID < 2
			pending, hasSavedEnd := k.Ends[1]
			must45(t, p.open(SessionOptions{}))
			p.wait()
			if starts, stops, _, _ := p.edge.counts(); starts > 1 || stops != 0 {
				t.Fatalf("%s cut %d repeated capture effects", scenario, nth)
			} else if starts == 1 {
				s := p.d.Snapshot()
				tok := s.CaptureIntents[1].Token
				if k.Records[1].Stopped || tok.Attempt != k.CaptureIntents[1].Token.Attempt+1 || s.Directories[1] != dir {
					t.Fatal("recovery lost its saved Stop, attempt or directory")
				}
				p.app.Event(Started, "")
				p.end()
			}
			ends := p.notes("end")
			if wantEnd && len(ends) != 1 || !wantEnd && len(ends) != 0 {
				t.Fatalf("%s cut %d (%s) lost or replayed end: %+v", scenario, nth, at, ends)
			}
			if hasSavedEnd && len(ends) == 1 {
				got := ends[0]
				if got.ID != pending.ID || got.Kind != pending.Kind || got.Result != pending.Result || got.Text != pending.Text || got.Path != pending.Path || !reflect.DeepEqual(got.Gaps, pending.Gaps) {
					t.Fatal("App re-rendered durable end after a kill")
				}
			}
			if scenario == "legacy" || len(namedPiece) > 0 && scenario != "retention" {
				if len(movieNames49(t, p.out)) != 1 {
					t.Fatalf("%s cut %d lost a named piece's recording", scenario, nth)
				}
				if !bytes.Equal(namedPiece, read45(t, filepath.Join(dir, "piece-000001.mp4"))) {
					t.Fatal("recovery rewrote named media")
				}
				if scenario == "legacy" {
					name := pieces45(t, legacyDir).JoinedName
					if !bytes.Equal(read45(t, filepath.Join(p.out, name)), legacyBytes) {
						t.Fatal("interrupted import lost legacy bytes")
					}
					if _, err := os.Stat(filepath.Join(legacyDir, ".piece-000002.mp4.part")); !os.IsNotExist(err) {
						t.Fatal("interrupted import kept its open remnant")
					}
				}
			}
			if scenario == "retention" {
				for _, name := range []string{retainedName, "piece-000001.mp4"} {
					if _, err := os.Stat(filepath.Join(retainedDir, name)); !os.IsNotExist(err) {
						t.Fatalf("retention cut %d left %s: %v", nth, name, err)
					}
				}
			}
			for name, info := range before {
				after, err := os.Stat(filepath.Join(p.out, name))
				must45(t, err)
				if !os.SameFile(info, after) {
					t.Fatal("recovery replaced an already published archive file")
				}
			}
			if len(movieNames49(t, p.out)) > 1 || dir != "" && len(movieNames49(t, dir)) > 1 {
				t.Fatal("recovery published a second name for one recording")
			}
			if k.NextID > 1 && saved45(t, p.root).NextID != k.NextID {
				t.Fatal("recovery reused or duplicated an accepted identity")
			}
			must45(t, p.open(SessionOptions{}))
			p.wait()
			if len(p.notes("end")) != 0 {
				t.Fatal("end replayed after recovered acknowledgement")
			}
		}
		if !exhausted {
			t.Fatalf("%s fault sweep did not exhaust all occurrences", scenario)
		}
	}
	for _, prefix := range []string{"session/", "pieces/1/"} {
		for _, suffix := range []string{"before-save", "save-written", "save-flushed", "save-renamed", "after-save"} {
			if !points[prefix+suffix] {
				t.Fatalf("missing App fault coverage: %s%s", prefix, suffix)
			}
		}
	}
	for _, point := range []string{"before-preflight", "after-preflight", "before-capture-start", "after-capture-start", "before-capture-stop", "after-capture-stop", "before-finish", "after-finish", "before-display", "after-display", "before-quit", "after-quit", "pieces/1/before-publish-join", "pieces/1/after-publish-join", "pieces/1/before-handover", "pieces/1/after-handover", "pieces/1/before-remove-piece", "pieces/1/after-remove-piece"} {
		if !points[point] {
			t.Fatalf("missing App effect coverage: %s", point)
		}
	}
}

func TestApp49SavedOmissionsAndEndAcknowledgements(t *testing.T) {
	probe := new49(t)
	must45(t, probe.open(SessionOptions{}))
	probe.wait()
	for _, point := range []string{"pieces/1/after-publish-join", "pieces/1/after-handover", "before-display", "after-display", "display-error"} {
		p := new49(t)
		opts := SessionOptions{}
		if point == "display-error" {
			opts.Display = func(n SessionNotice) error {
				if n.Kind == "end" {
					return cut49
				}
				return nil
			}
		} else {
			opts.Boundary = func(at string) error {
				if at != point {
					return nil
				}
				if point == "before-display" || point == "after-display" {
					var k disk45
					b, err := os.ReadFile(filepath.Join(p.root, "session.json"))
					if err != nil {
						return err
					}
					if err := json.Unmarshal(b, &k); err != nil {
						return err
					}
					if len(k.Ends) == 0 {
						return nil
					}
				}
				return cut49
			}
		}
		must45(t, p.open(opts))
		p.wait()
		p.app.WindowPicked("Call")
		id, dir := p.start()
		p.feed(3)
		second := filepath.Join(dir, "piece-000002.mp4")
		write45(t, second, []byte("damaged after its duration was saved"))
		p.app.Event(WindowClosed, "")
		p.app.Event(Finished, "7 sound buffers were dropped")
		if err := wait49(p.d); !errors.Is(err, cut49) {
			t.Fatalf("did not interrupt %s: %v", point, err)
		}
		before := pieces45(t, dir)
		if !before.Core.Pieces[1].Omitted || before.Core.Pieces[1].Gap != 2000 {
			t.Fatal("manifest was not saved before join publication")
		}
		k := saved45(t, p.root)
		pending, hasEnd := k.Ends[id]
		name := before.JoinedName
		joined, err := os.Stat(filepath.Join(dir, name))
		must45(t, err)
		var archive os.FileInfo
		archive, _ = os.Stat(filepath.Join(p.out, name))
		must45(t, p.open(SessionOptions{}))
		p.wait()
		n := p.endNotice(id)
		if n.Result.Outcome != session.Handed || !reflect.DeepEqual(n.Gaps, map[int]int{2: 2000}) || !strings.Contains(n.Text, "7 sound buffers were dropped") || !strings.Contains(n.Text, "window being recorded closed") {
			t.Fatalf("%s lost saved gap or capture context: %+v", point, n)
		}
		if hasEnd && (n.Text != pending.Text || n.Path != pending.Path || n.Result != pending.Result || !reflect.DeepEqual(n.Gaps, pending.Gaps)) {
			t.Fatal("saved end changed on relaunch")
		}
		after, err := os.Stat(filepath.Join(dir, name))
		must45(t, err)
		if !os.SameFile(joined, after) || len(movieNames49(t, dir)) != 1 || len(movieNames49(t, p.out)) != 1 {
			t.Fatal("recovery rejoined or renamed a published recording")
		}
		if archive != nil {
			after, err = os.Stat(filepath.Join(p.out, name))
			must45(t, err)
			if !os.SameFile(archive, after) {
				t.Fatal("delivery ahead of outer success was copied again")
			}
		}
		if string(read45(t, second)) != "damaged after its duration was saved" {
			t.Fatal("omitted piece was changed")
		}
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if len(p.notes("end")) != 0 {
			t.Fatal("acknowledged end replayed")
		}
	}
}

func TestApp49DeliverySavePointSnapshots(t *testing.T) {
	probe := new49(t)
	must45(t, probe.open(SessionOptions{}))
	probe.wait()
	var snapshots []deliverySnapshot45
	must45(t, json.Unmarshal([]byte(deliverySnapshots45), &snapshots))
	if len(snapshots) != 30 {
		t.Fatal("preceding delivery snapshot coverage changed")
	}
	for i, s := range snapshots {
		p := new49(t)
		must45(t, p.open(SessionOptions{Boundary: func(at string) error {
			if at == "pieces/1/before-handover" {
				return cut49
			}
			return nil
		}}))
		p.wait()
		id, dir := p.start()
		p.feed(1)
		p.app.Menu(Stop)
		p.app.Event(Finished, "")
		if err := wait49(p.d); !errors.Is(err, cut49) {
			t.Fatal("App did not stop before handing over")
		}
		k := pieces45(t, dir)
		if k.Core.Meta.Phase != "Handover" || saved45(t, p.root).Records[id].Phase != session.QueuedPhase {
			t.Fatal("outer records not waiting for delivery")
		}
		movie := read45(t, filepath.Join(dir, k.JoinedName))
		replace := func(b []byte) []byte {
			name, err := json.Marshal(k.JoinedName)
			must45(t, err)
			folder, err := json.Marshal(p.out)
			must45(t, err)
			b = bytes.ReplaceAll(b, []byte("\"movie.mp4\""), name)
			return bytes.ReplaceAll(b, []byte("\"FOLDER\""), folder)
		}
		write45(t, filepath.Join(dir, "handover.json"), replace(s.Record))
		if len(s.Temp) > 0 && string(s.Temp) != "null" {
			write45(t, filepath.Join(dir, ".handover.json.part"), replace(s.Temp))
		}
		hidden, named := filepath.Join(p.out, "."+k.JoinedName), filepath.Join(p.out, k.JoinedName)
		if s.Hidden != 0 {
			b := movie
			if s.Hidden > 0 {
				b = b[:s.Hidden]
			}
			write45(t, hidden, b)
		}
		if s.Named {
			if s.Linked {
				must45(t, os.Link(hidden, named))
			} else {
				write45(t, named, movie)
			}
		}
		before, _ := os.Stat(named)
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if n := p.endNotice(id); n.Result.Outcome != session.Handed || n.Path != named {
			t.Fatalf("delivery snapshot %d %s failed: %+v", i, s.Point, n)
		}
		if !bytes.Equal(read45(t, named), movie) || len(movieNames49(t, p.out)) != 1 {
			t.Fatal("delivery snapshot recovery lost bytes or made a duplicate")
		}
		if before != nil {
			after, err := os.Stat(named)
			must45(t, err)
			if !os.SameFile(before, after) {
				t.Fatal("App recopied published delivery")
			}
		}
		if _, err := os.Stat(hidden); !os.IsNotExist(err) {
			t.Fatal("publication's hidden copy remains")
		}
		must45(t, p.open(SessionOptions{}))
		p.wait()
		if len(p.notes("end")) != 0 || len(movieNames49(t, p.out)) != 1 {
			t.Fatal("delivery replayed an acknowledged session")
		}
	}
}

func tree49(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[path] = string(b)
		}
		return nil
	})
	must45(t, err)
	return out
}

func TestApp49UnreadableRecordsWithholdEffects(t *testing.T) {
	probe := new49(t)
	must45(t, probe.open(SessionOptions{}))
	probe.wait()
	for _, record := range []string{"session.json", "pieces.json", "handover.json"} {
		p := new49(t)
		must45(t, p.open(SessionOptions{}))
		p.wait()
		_, dir := p.start()
		p.feed(1)
		path := filepath.Join(dir, record)
		if record == "session.json" {
			path = filepath.Join(p.root, record)
		}
		write45(t, path, []byte("unreadable saved record"))
		// Add a healthy legacy recording; reading a bad record must prevent
		// work on this one too, not merely skip the bad directory.
		legacy49(t, p.root, "2026-12-02 10.00.00", 1)
		before := tree49(t, p.root)
		if err := p.open(SessionOptions{}); err == nil {
			t.Fatalf("App accepted unreadable %s", record)
		}
		p.app.Launched()
		p.app.Menu(Start)
		if p.d != nil {
			_ = wait49(p.d)
		}
		if starts, stops, asks, _ := p.edge.counts(); starts != 0 || stops != 0 || asks != 0 {
			t.Fatal("unreadable records allowed capture effects")
		}
		if !reflect.DeepEqual(before, tree49(t, p.root)) || len(movieNames49(t, p.out)) != 0 {
			t.Fatalf("App changed files before reconciling all three records (%s)", record)
		}
	}
}
