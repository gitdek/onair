package recorder

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/spool"
)

func TestApp49RetriesEveryFailedRecording(t *testing.T) {
	p := new49(t)
	var mu sync.Mutex
	badJoin := true
	must45(t, p.open(SessionOptions{Pieces: func(id int, dir string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			mu.Lock()
			fail := badJoin
			mu.Unlock()
			if id == 1 && fail && !strings.HasPrefix(filepath.Base(path), ".piece-") {
				return nil, errors.New("join output temporarily unavailable")
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}}}
	}}))
	p.wait()
	if canRetry49(t, p.edge) {
		t.Fatal("fresh App offers retry")
	}
	id1, dir1 := p.start()
	want1 := p.feed(1)
	name1 := pieces45(t, dir1).JoinedName
	p.end()
	n1 := p.endNotice(id1)
	if n1.Result.Outcome != session.Kept || !strings.Contains(n1.Text, dir1) || !strings.Contains(n1.Text, "join output temporarily unavailable") || !canRetry49(t, p.edge) {
		t.Fatalf("failed join not exposed with reason/location: %+v", n1)
	}
	// A stopped hand-over remains retryable alongside the earlier failed join.
	p.time(epoch49.Add(time.Second))
	id2, dir2 := p.start()
	want2 := p.feed(1)
	name2 := pieces45(t, dir2).JoinedName
	block := filepath.Join(p.out, "."+name2)
	must45(t, os.MkdirAll(filepath.Join(block, "foreign"), 0o700))
	p.end()
	n2 := p.endNotice(id2)
	if n2.Result.Outcome != session.Kept || !strings.Contains(n2.Text, dir2) || !canRetry49(t, p.edge) {
		t.Fatal("stopped delivery not exposed with pieces location")
	}
	mu.Lock()
	badJoin = false
	mu.Unlock()
	must45(t, os.RemoveAll(block))
	p.app.Tidy()
	p.wait()
	if len(movieNames49(t, p.out)) != 0 {
		t.Fatal("Tidy silently retried failed work")
	}
	// Retry both while a third recording is active, including writing new media.
	p.time(epoch49.Add(2 * time.Second))
	id3, dir3 := p.start()
	p.feed(1)
	before, stops, _, _ := p.edge.counts()
	prompt49(t, "RetryFailed", func() { retry49(p) })
	p.wait()
	if starts, afterStops, _, _ := p.edge.counts(); starts != before || afterStops != stops {
		t.Fatal("RetryFailed changed active capture")
	}
	if shown, c := p.edge.view(); !shown.Recording || c.Open {
		t.Fatal("retry stole active capture projection")
	}
	if !bytes.Equal(read45(t, filepath.Join(p.out, name1)), want1) || !bytes.Equal(read45(t, filepath.Join(p.out, name2)), want2) {
		t.Fatal("retry failed to deliver both recordings whole")
	}
	if len(p.notes("end")) != 2 || len(p.notes("hand-over")) != 2 || canRetry49(t, p.edge) {
		t.Fatal("successful retry ended sessions again or kept CanRetry set")
	}
	if !reflect.DeepEqual(p.endNotice(id1), n1) || !reflect.DeepEqual(p.endNotice(id2), n2) {
		t.Fatal("retry revised a displayed end")
	}
	if s := p.d.Snapshot(); s.Core.Control.Capture.ID != id3 || s.Directories[id3] != dir3 {
		t.Fatal("retry changed current capture ownership")
	}
	p.end()
	if len(movieNames49(t, p.out)) != 3 {
		t.Fatal("current capture did not finish after retries")
	}
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if len(p.notes("end")) != 0 || len(movieNames49(t, p.out)) != 3 {
		t.Fatal("launch replayed acknowledged work")
	}
}

func TestApp49FolderRetryKeepsInflightDestination(t *testing.T) {
	p := new49(t)
	must45(t, p.open(SessionOptions{}))
	p.wait()
	chosen := filepath.Join(filepath.Dir(p.out), "chosen")
	must45(t, os.Mkdir(chosen, 0o700))
	p.app.FolderChosen(chosen)
	p.wait()
	must45(t, os.Remove(chosen))
	id, dir := p.start()
	want := p.feed(1)
	name := pieces45(t, dir).JoinedName
	p.end()
	if n := p.endNotice(id); n.Result.Outcome != session.Kept || !canRetry49(t, p.edge) {
		t.Fatal("missing chosen folder did not fail visibly")
	}
	if _, err := os.Stat(chosen); !os.IsNotExist(err) {
		t.Fatal("App recreated a missing chosen folder")
	}
	second := t.TempDir()
	p.app.FolderChosen(second)
	p.wait()
	if !bytes.Equal(read45(t, filepath.Join(second, name)), want) || len(p.notes("end")) != 1 || len(p.notes("hand-over")) != 1 {
		t.Fatal("folder choice did not retry failed hand-over without another end")
	}
	// A hand-over with an outstanding request must keep its saved destination.
	p.time(epoch49.Add(time.Second))
	_, dir2 := p.start()
	p.feed(1)
	name2 := pieces45(t, dir2).JoinedName
	block := filepath.Join(second, "."+name2)
	must45(t, os.MkdirAll(filepath.Join(block, "foreign"), 0o700))
	p.end()
	third := t.TempDir()
	p.app.FolderChosen(third)
	p.wait()
	if len(movieNames49(t, third)) != 0 || !canRetry49(t, p.edge) {
		t.Fatal("folder choice moved an in-flight hand-over")
	}
	must45(t, os.RemoveAll(block))
	p.app.FolderChosen(third)
	p.wait()
	if len(movieNames49(t, second)) != 2 || len(movieNames49(t, third)) != 0 {
		t.Fatal("outstanding hand-over did not resume in its saved folder")
	}
	// The next new attempt uses the newly picked folder.
	p.time(epoch49.Add(2 * time.Second))
	p.start()
	p.feed(1)
	p.end()
	if len(movieNames49(t, third)) != 1 {
		t.Fatal("new recording ignored current destination")
	}
}

func legacy49(t *testing.T, root, name string, n int) (*spool.Recording, []byte) {
	t.Helper()
	r, err := spool.Create(root, name)
	must45(t, err)
	o, _ := media45(0, 1000, "legacy")
	must45(t, r.PutOpening(o))
	want := append([]byte(nil), o...)
	for i := 1; i <= n; i++ {
		_, m := media45(uint32((i-1)*1000), uint32(i*1000), fmt.Sprintf("legacy-piece-%d", i))
		must45(t, r.PutPiece(i, m))
		want = append(want, m...)
	}
	return r, want
}

func TestApp49MigratesOnlyEligibleLegacyRecordings(t *testing.T) {
	p := new49(t)
	unjoined, want := legacy49(t, p.root, "2026-12-01 10.00.00", 3)
	remnant := filepath.Join(unjoined.Dir, ".piece-000004.mp4.part")
	write45(t, remnant, []byte("open incomplete piece"))
	// A directory by itself does not identify a recording format.
	stray := filepath.Join(p.root, "notes-directory")
	must45(t, os.Mkdir(stray, 0o700))
	write45(t, filepath.Join(stray, "notes.txt"), []byte("not a recording"))
	// Before hand-overs: done + no handover.json remains exactly as it is.
	pre, preBytes := legacy49(t, p.root, "2026-12-02 10.00.00", 1)
	preTarget := filepath.Join(p.out, "2026-12-02 10.00.00 On Air.mp4")
	_, err := pre.Join(preTarget)
	must45(t, err)
	must45(t, pre.MarkDone(preTarget))
	// Already joined by the old app: continue delivery and joined-copy
	// retention, but never enroll these pieces for deletion.
	old, oldBytes := legacy49(t, p.root, "2026-12-03 10.00.00", 1)
	oldName := "2026-12-03 10.00.00 On Air.mp4"
	oldDelivery, err := delivery.Prepare(old.Dir, oldName)
	must45(t, err)
	_, err = old.Join(oldDelivery.Spool())
	must45(t, err)
	must45(t, old.MarkDone(oldDelivery.Spool()))
	// Killed after publication but before the old done marker.
	prepared, preparedBytes := legacy49(t, p.root, "2026-12-04 10.00.00", 1)
	preparedName := "2026-12-04 10.00.00 On Air.mp4"
	preparedDelivery, err := delivery.Prepare(prepared.Dir, preparedName)
	must45(t, err)
	_, err = prepared.Join(preparedDelivery.Spool())
	must45(t, err)
	before, err := os.Stat(preparedDelivery.Spool())
	must45(t, err)
	var originalPieces = map[string][]byte{}
	for _, r := range []*spool.Recording{unjoined, pre, old, prepared} {
		ps, _, err := r.Pieces()
		must45(t, err)
		for _, piece := range ps {
			originalPieces[piece.Path] = read45(t, piece.Path)
		}
	}
	must45(t, p.open(SessionOptions{Boundary: func(point string) error {
		if strings.HasSuffix(point, "/before-prepare-join") {
			if _, err := os.Stat(remnant); !os.IsNotExist(err) {
				return errors.New("legacy join began before its open hidden remnant was discarded")
			}
		}
		return nil
	}}))
	p.wait()
	if starts, _, _, _ := p.edge.counts(); starts != 0 {
		t.Fatal("launch restarted legacy capture")
	}
	if _, err := os.Stat(remnant); !os.IsNotExist(err) {
		t.Fatal("legacy hidden remnant remains")
	}
	if len(p.notes("end")) != 1 || p.notes("end")[0].Result.Outcome != session.Handed {
		t.Fatalf("unjoined legacy import lost its session end: %+v", p.notes("end"))
	}
	if n := p.notes("end")[0]; !strings.Contains(strings.ToLower(n.Text), "cut short") {
		t.Fatalf("import did not explain recovery: %+v", n)
	}
	imported := pieces45(t, unjoined.Dir)
	if !imported.Core.Meta.HandedOver || imported.Core.ID == "" || len(imported.Core.Pieces) != 3 {
		t.Fatal("legacy inventory not imported through the pieces caller")
	}
	for _, entry := range []struct {
		name string
		want []byte
	}{{imported.JoinedName, want}, {oldName, oldBytes}, {preparedName, preparedBytes}} {
		if !bytes.Equal(read45(t, filepath.Join(p.out, entry.name)), entry.want) {
			t.Fatalf("legacy recording lost: %s", entry.name)
		}
	}
	if !bytes.Equal(read45(t, preTarget), preBytes) || len(movieNames49(t, p.out)) != 4 {
		t.Fatal("migration duplicated or rewrote a recording")
	}
	after, err := os.Stat(preparedDelivery.Spool())
	must45(t, err)
	if !os.SameFile(before, after) || len(movieNames49(t, prepared.Dir)) != 1 {
		t.Fatal("prepared hand-over's named join was replaced or joined under another name")
	}
	for path, want := range originalPieces {
		if !bytes.Equal(read45(t, path), want) {
			t.Fatalf("import rewrote %s", path)
		}
	}
	if len(movieNames49(t, stray)) != 0 || string(read45(t, filepath.Join(stray, "notes.txt"))) != "not a recording" {
		t.Fatal("migration changed an unrelated directory")
	}
	identity := imported.Core.ID
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if pieces45(t, unjoined.Dir).Core.ID != identity || len(p.notes("end")) != 0 || len(movieNames49(t, p.out)) != 4 {
		t.Fatal("repeated launch duplicated import identity, end or file")
	}
	p.time(epoch49.Add(delivery.Keep))
	p.app.Tidy()
	p.wait()
	if _, err := os.Stat(filepath.Join(unjoined.Dir, "piece-000001.mp4")); !os.IsNotExist(err) {
		t.Fatal("imported unjoined recording did not become eligible for retention")
	}
	for _, r := range []*spool.Recording{pre, old, prepared} {
		path := filepath.Join(r.Dir, "piece-000001.mp4")
		if !bytes.Equal(read45(t, path), originalPieces[path]) {
			t.Fatal("migration enrolled already joined legacy pieces for deletion")
		}
	}
	for _, path := range []string{oldDelivery.Spool(), preparedDelivery.Spool()} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("old joined-copy cleanup stopped: %s %v", path, err)
		}
	}
	if !bytes.Equal(read45(t, preTarget), preBytes) {
		t.Fatal("pre-hand-over recording was removed")
	}
}

func TestApp49LegacyImportOmitsUnreadablePieceAndKeepsLaterOnes(t *testing.T) {
	p := new49(t)
	r, _ := legacy49(t, p.root, "2026-12-05 09.00.00", 3)
	second := filepath.Join(r.Dir, "piece-000002.mp4")
	bad := read45(t, second)
	bad = bad[:len(bad)-1]
	write45(t, second, bad)
	o := read45(t, filepath.Join(r.Dir, "init.mp4"))
	want := append([]byte(nil), o...)
	for _, number := range []int{1, 3} {
		b := read45(t, filepath.Join(r.Dir, fmt.Sprintf("piece-%06d.mp4", number)))
		want = append(want, b[len(o):]...)
	}
	must45(t, p.open(SessionOptions{}))
	p.wait()
	n := p.endNotice(1)
	if n.Result.Outcome != session.Handed || !reflect.DeepEqual(n.Gaps, map[int]int{2: 2000}) || !(strings.Contains(n.Text, "2s") || strings.Contains(n.Text, "2000") || strings.Contains(n.Text, "2 second")) {
		t.Fatalf("legacy omission lost saved duration: %+v", n)
	}
	if !bytes.Equal(read45(t, n.Path), want) || !bytes.Equal(read45(t, second), bad) {
		t.Fatal("legacy omission lost later media or changed damaged bytes")
	}
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if len(p.notes("end")) != 0 || len(movieNames49(t, p.out)) != 1 {
		t.Fatal("legacy omission was imported or ended twice")
	}
}

func TestApp49LaunchRetriesFailedJoin(t *testing.T) {
	p := new49(t)
	must45(t, p.open(SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			if !strings.HasPrefix(filepath.Base(path), ".piece-") {
				return nil, errors.New("join temporarily broken")
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}}}
	}}))
	p.wait()
	id, dir := p.start()
	want := p.feed(1)
	name := pieces45(t, dir).JoinedName
	p.end()
	if p.endNotice(id).Result.Outcome != session.Kept {
		t.Fatal("join failure was not ended as kept")
	}
	// Tidy, even after many days, cannot remove an undelivered piece.
	p.time(epoch49.Add(1000 * time.Hour))
	p.app.Tidy()
	p.wait()
	_ = read45(t, filepath.Join(dir, "piece-000001.mp4"))
	must45(t, p.open(SessionOptions{}))
	p.wait()
	if !bytes.Equal(read45(t, filepath.Join(p.out, name)), want) || len(movieNames49(t, p.out)) != 1 || len(movieNames49(t, dir)) != 1 {
		t.Fatal("launch retry lost the stable join target")
	}
	if len(p.notes("end")) != 0 || len(p.notes("hand-over")) != 1 {
		t.Fatal("launch retry replayed an acknowledged end or lost its new hand-over notice")
	}
	if canRetry49(t, p.edge) {
		t.Fatal("successful launch retry left CanRetry set")
	}
}
