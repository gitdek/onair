package recorder

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

func TestAppLaunchDoesNotRetryFailureFirstEndedDuringRecovery(t *testing.T) {
	p := new49(t)
	var broken atomic.Bool
	broken.Store(true)
	var attempts atomic.Int32
	opts := SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{Stage: spool.StageOptions{CreateOutput: func(path string) (spool.SyncWriteCloser, error) {
			if !strings.HasPrefix(filepath.Base(path), ".piece-") {
				attempts.Add(1)
				if broken.Load() {
					return nil, errors.New("join output is unavailable")
				}
			}
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		}}}
	}, Boundary: func(point string) error {
		if point == "after-finish" {
			return cut49
		}
		return nil
	}}
	must45(t, p.open(opts))
	p.wait()
	id, dir := p.start()
	want := p.feed(1)
	name := pieces45(t, dir).JoinedName
	p.app.Menu(Stop)
	p.app.Event(Finished, "")
	if err := wait49(p.d); !errors.Is(err, cut49) {
		t.Fatalf("did not interrupt finishing before its end was saved: %v", err)
	}
	if k := saved45(t, p.root); len(k.Ends) != 0 || k.Records[id].Phase != session.QueuedPhase || attempts.Load() != 1 {
		t.Fatal("fixture did not leave failed finishing without a saved end")
	}

	opts.Boundary = nil
	must45(t, p.open(opts))
	p.wait()
	end := p.endNotice(id)
	if end.Result.Outcome != session.Kept || end.Result.Empty || attempts.Load() != 2 || len(p.notes("retry")) != 0 || len(p.notes("hand-over")) != 0 || len(movieNames49(t, p.out)) != 0 {
		t.Fatal("recovery retried a failure whose end was first saved on this launch")
	}
	if k := saved45(t, p.root); len(k.Records)+len(k.Ends)+len(k.Directories) != 0 {
		t.Fatal("recovered failure was not acknowledged")
	}
	broken.Store(false)
	p.app.Tidy()
	p.wait()
	if attempts.Load() != 2 || len(movieNames49(t, p.out)) != 0 || !canRetry49(t, p.edge) {
		t.Fatal("maintenance retried a newly ended failure")
	}
	if !bytes.Equal(read45(t, filepath.Join(dir, "piece-000001.mp4")), want) {
		t.Fatal("failed recovery changed the kept piece")
	}
	p.app.Menu(RetryFailed)
	p.wait()
	if attempts.Load() != 3 || len(p.notes("end")) != 1 || len(p.notes("hand-over")) != 1 || canRetry49(t, p.edge) || len(movieNames49(t, p.out)) != 1 {
		t.Fatal("explicit retry did not deliver once with a separate notice")
	}
	if !bytes.Equal(read45(t, filepath.Join(p.out, name)), want) {
		t.Fatal("explicit retry changed the recording")
	}
}
