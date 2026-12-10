package live

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/recorder"
)

func restartedSession58(t *testing.T, wrap func(recorder.Edge) recorder.Edge) ([]string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	log := &edgeLog{dir: dir}
	var mu sync.Mutex
	at := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	app := recorder.New(wrap(log), recorder.Config{PieceSeconds: 4}, filepath.Join(dir, "spool"), filepath.Join(dir, "out"), "", now)
	if err := app.SetFreeSpaceReader(func(string) (int64, error) { return 100_000_000_000, nil }); err != nil {
		t.Fatal(err)
	}
	app.Displays([]recorder.Display{{ID: "display-A", Main: true, Width: 1920, Height: 1080}})
	app.Menu(recorder.ToggleLive)
	d, err := app.UseSessions(recorder.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wait := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := d.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	wait()
	opening, err := os.ReadFile("../spool/testdata/writer/init.mp4")
	if err != nil {
		t.Fatal(err)
	}
	piece, err := os.ReadFile("../spool/testdata/writer/piece-000001.mp4")
	if err != nil {
		t.Fatal(err)
	}
	app.Menu(recorder.Start)
	app.Event(recorder.Started, "")
	app.Segment(true, opening)
	app.Segment(false, piece[len(opening):])
	mu.Lock()
	at = at.Add(5 * time.Second)
	mu.Unlock()
	app.Event(recorder.Failed, "capture interrupted")
	wait()
	starts := 0
	for _, call := range log.said() {
		if strings.HasPrefix(call, "Start ") {
			starts++
		}
	}
	if starts != 2 || d.Snapshot().Core.Control.Capture.ID != 1 {
		t.Fatal("live tap path did not restart within the same recording")
	}
	app.Event(recorder.Started, "")
	app.Segment(true, opening)
	app.Segment(false, piece[len(opening):])
	app.Menu(recorder.Stop)
	app.Event(recorder.Finished, "")
	wait()
	files := make(map[string]string)
	err = filepath.WalkDir(dir, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !de.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[rel] = strings.ReplaceAll(string(b), dir, "<dir>")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return log.said(), files
}

func TestRestart58TapPreservesRequestsAndMedia(t *testing.T) {
	wantCalls, wantFiles := restartedSession58(t, func(e recorder.Edge) recorder.Edge { return e })
	// A nil controller panics at the live tap's notification boundary; every
	// recorder call must still have been forwarded unchanged before that panic.
	gotCalls, gotFiles := restartedSession58(t, func(e recorder.Edge) recorder.Edge { return Tap(e, nil) })
	if !reflect.DeepEqual(gotCalls, wantCalls) || !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatal("live notification failure changed restart requests, output or bookkeeping")
	}
	never := make(chan struct{})
	defer close(never)
	archive := &fakeArchive{answer: func(context.Context, string) (Found, error) { <-never; return Found{}, fmt.Errorf("unavailable") }}
	c := Start(fast, archive, &fakeScreen{}, time.Now, nil, nil)
	gotCalls, gotFiles = restartedSession58(t, func(e recorder.Edge) recorder.Edge { return Tap(e, c) })
	if !reflect.DeepEqual(gotCalls, wantCalls) || !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatal("live side changed same-recording restart behavior")
	}
}
