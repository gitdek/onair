package recorder

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/spool"
)

func TestAppAcknowledgedEmptySessionsStayQuietAcrossLaunch(t *testing.T) {
	for _, test := range []struct {
		name, cause string
		microphone  bool
		finish      func(*rig49)
	}{
		{"permission-stop", "cancelled", true, func(p *rig49) { p.app.Menu(Stop) }},
		{"permission-quit", "cancelled", true, func(p *rig49) { p.app.Menu(Quit) }},
		{"failed-start", "screen access denied", false, func(p *rig49) { p.app.Event(Failed, "screen access denied") }},
		{"empty-stop", "capture was stopped", false, func(p *rig49) {
			p.app.Event(Started, "")
			p.app.Menu(Stop)
			p.app.Event(Finished, "")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := new49(t)
			p.config.Microphone = test.microphone
			must45(t, p.open(SessionOptions{}))
			p.wait()
			p.app.Menu(Start)
			test.finish(p)
			p.wait()
			n := p.endNotice(1)
			if !n.Result.Empty || !strings.Contains(n.Text, "Nothing was recorded") || !strings.Contains(n.Text, test.cause) {
				t.Fatalf("empty end lost its cause: %+v", n)
			}
			if shown, _ := p.edge.view(); shown.Note != n.Text {
				t.Fatalf("saved end was not shown: %+v", shown)
			}
			if k := saved45(t, p.root); len(k.Records) != 0 || len(k.Ends) != 0 || k.NextID != 2 {
				t.Fatal("empty end was not acknowledged")
			}
			for range 2 {
				must45(t, p.open(SessionOptions{}))
				p.app.Launched()
				p.wait()
				p.app.Tidy()
				retry49(p)
				p.wait()
				for _, shown := range p.edge.history() {
					if shown.Note != "" {
						t.Fatalf("acknowledged empty recording reappeared in the menu: %q", shown.Note)
					}
				}
				if len(p.notes("end"))+len(p.notes("retry"))+len(p.notes("hand-over")) != 0 || canRetry49(t, p.edge) {
					t.Fatal("completed empty recording became retry work")
				}
				if starts, stops, asks, _ := p.edge.counts(); starts != 0 || stops != 0 || asks != 0 {
					t.Fatal("relaunch invoked capture for an empty recording")
				}
			}
		})
	}
}

func TestAppJoinedCopyCleanupFailuresKeepTheirMenuWords(t *testing.T) {
	for _, failure := range []string{"remove", "save"} {
		for _, trigger := range []string{"tidy", "launch"} {
			t.Run(failure+"-"+trigger, func(t *testing.T) {
				p := new49(t)
				must45(t, p.open(SessionOptions{}))
				p.wait()
				_, dir := p.start()
				want := p.feed(1)
				p.end()
				name := pieces45(t, dir).JoinedName
				joined, archive := filepath.Join(dir, name), filepath.Join(p.out, name)
				published, err := os.Stat(archive)
				must45(t, err)
				at := handedAt49(t, dir)
				p.app.FolderChosen(t.TempDir())
				p.wait()
				var unblock func()
				if failure == "remove" {
					aside := joined + ".aside"
					must45(t, os.Rename(joined, aside))
					must45(t, os.Mkdir(joined, 0o700))
					write45(t, filepath.Join(joined, "blocker"), []byte("keep"))
					unblock = func() {
						must45(t, os.RemoveAll(joined))
						must45(t, os.Rename(aside, joined))
					}
				} else {
					block := filepath.Join(dir, ".handover.json.part")
					must45(t, os.Mkdir(block, 0o700))
					unblock = func() { must45(t, os.Remove(block)) }
				}
				p.time(at.Add(delivery.Keep - time.Nanosecond))
				p.app.Tidy()
				p.wait()
				if len(p.notes("retry")) != 0 {
					t.Fatal("cleanup ran before the full retention period")
				}
				p.time(at.Add(delivery.Keep))
				if trigger == "launch" {
					must45(t, p.open(SessionOptions{}))
				} else {
					p.app.Tidy()
				}
				p.wait()
				k := pieces45(t, dir)
				if !k.Core.Meta.HandedOver || k.Detail == "" {
					t.Fatal("cleanup failure lost confirmed delivery or its error")
				}
				expected := fmt.Sprintf("Removing On Air's own copy of “%s” stopped: %s. It tries again later.", name, k.Detail)
				if failure == "remove" {
					expected = fmt.Sprintf("On Air couldn't remove its own copy of “%s”, which “recordings” has held for three days: %s. It tries again later.", name, k.Detail)
				}
				if n := p.notes("retry"); len(n) != 1 || n[0].Text != expected || n[0].Path != archive {
					t.Fatalf("cleanup lost the existing notice: %+v; want %q", n, expected)
				}
				if shown, _ := p.edge.view(); !strings.Contains(shown.Note, expected) || shown.Last != archive {
					t.Fatalf("cleanup failure did not reach the menu: %+v", shown)
				}
				if canRetry49(t, p.edge) {
					t.Fatal("maintenance failure became a failed recording")
				}
				ends := len(p.notes("end"))
				p.app.Tidy()
				p.wait()
				if len(p.notes("retry")) != 2 || len(p.notes("end")) != ends {
					t.Fatal("failed cleanup was not retried or replayed the session end")
				}
				unblock()
				p.app.Tidy()
				p.wait()
				for _, path := range []string{joined, filepath.Join(dir, "piece-000001.mp4")} {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatalf("scheduled cleanup did not recover: %s: %v", path, err)
					}
				}
				if len(p.notes("retry")) != 2 || len(p.notes("end")) != ends || len(p.notes("hand-over")) != 0 {
					t.Fatal("successful maintenance replayed a recording notice")
				}
				if !bytes.Equal(read45(t, archive), want) {
					t.Fatal("cleanup changed the archive bytes")
				}
				info, err := os.Stat(archive)
				must45(t, err)
				if !os.SameFile(published, info) {
					t.Fatal("cleanup replaced the published file")
				}
			})
		}
	}
}

func TestAppPieceCleanupFailureIsSaidAndRetried(t *testing.T) {
	p := new49(t)
	refused := true
	must45(t, p.open(SessionOptions{Pieces: func(int, string) spool.PiecesOptions {
		return spool.PiecesOptions{RemovePiece: func(path string) error {
			if refused {
				return errors.New("piece removal refused")
			}
			return os.Remove(path)
		}}
	}}))
	p.wait()
	_, dir := p.start()
	want := p.feed(1)
	p.end()
	name := pieces45(t, dir).JoinedName
	p.time(handedAt49(t, dir).Add(delivery.Keep))
	p.app.Tidy()
	p.wait()
	expected := fmt.Sprintf("On Air couldn't remove the pieces in %s: piece removal refused. It tries again later.", dir)
	if shown, _ := p.edge.view(); !strings.Contains(shown.Note, expected) {
		t.Fatalf("piece cleanup error was not shown: %+v", shown)
	}
	_ = read45(t, filepath.Join(dir, "piece-000001.mp4"))
	refused = false
	p.app.Tidy()
	p.wait()
	if _, err := os.Stat(filepath.Join(dir, "piece-000001.mp4")); !os.IsNotExist(err) {
		t.Fatal("piece removal was not retried")
	}
	if !bytes.Equal(read45(t, filepath.Join(p.out, name)), want) || len(p.notes("end")) != 1 || canRetry49(t, p.edge) {
		t.Fatal("piece cleanup changed delivery or the acknowledged session")
	}
}
