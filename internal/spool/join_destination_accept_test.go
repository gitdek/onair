package spool_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/gitdek/onair/internal/spool"
)

func TestJoinStagingConfinesDestinationsToTheRecording(t *testing.T) {
	opening, piece := sample36(0, 250, "whole media")
	r := recording36(t, opening)
	write36(t, name36(r, 1), piece)
	s := newStager36(t, r, options36{})

	outside := t.TempDir()
	nested := filepath.Join(r.Dir, "nested")
	sibling := r.Dir + "-sibling"
	for _, dir := range []string{nested, sibling} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(outside, "recording-alias")
	if err := os.Symlink(r.Dir, alias); err != nil {
		t.Fatal(err)
	}

	// A valid input ensures preparation cannot fail merely for lack of media.
	// A hidden source is added only after preparation is refused, so it cannot
	// mask a missing destination check; it then makes publication and removal
	// possible unless each operation independently validates its destination.
	for _, c := range []struct{ name, dst string }{
		{"outside", filepath.Join(outside, "outside.mp4")},
		{"parent traversal", r.Dir + "/../escaped.mp4"},
		{"nested directory", filepath.Join(nested, "nested.mp4")},
		{"sibling sharing prefix", filepath.Join(sibling, "sibling.mp4")},
		{"hidden name", filepath.Join(r.Dir, ".private.mp4")},
		{"opening name", filepath.Join(r.Dir, "init.mp4")},
		{"existing piece name", name36(r, 1)},
		{"unused piece name", name36(r, 2)},
		{"different spelling through symlink", filepath.Join(alias, "alias.mp4")},
	} {
		before, statErr := os.Lstat(c.dst)
		var kept []byte
		if statErr == nil {
			kept = read36(t, c.dst)
		} else if !os.IsNotExist(statErr) {
			t.Fatal(statErr)
		}
		unchanged := func() {
			t.Helper()
			if before == nil {
				absent36(t, c.dst)
				return
			}
			after, err := os.Lstat(c.dst)
			if err != nil || !os.SameFile(before, after) || !bytes.Equal(read36(t, c.dst), kept) {
				t.Fatalf("%s: rejected join changed its destination: %v", c.name, err)
			}
		}
		if _, err := s.PrepareJoin(c.dst, []int{1}); err == nil {
			t.Fatalf("%s: preparation accepted %q", c.name, c.dst)
		}
		absent36(t, hidden36(c.dst))
		unchanged()

		write36(t, hidden36(c.dst), piece)
		hiddenBefore, err := os.Lstat(hidden36(c.dst))
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range []struct {
			name string
			call func(string) error
		}{{"publish", s.PublishJoin}, {"discard", s.DiscardJoin}} {
			if err := op.call(c.dst); err == nil {
				t.Fatalf("%s: %s accepted %q", c.name, op.name, c.dst)
			}
			unchanged()
			hiddenAfter, err := os.Lstat(hidden36(c.dst))
			if err != nil || !os.SameFile(hiddenBefore, hiddenAfter) || !bytes.Equal(read36(t, hidden36(c.dst)), piece) {
				t.Fatalf("%s: rejected %s changed the hidden source: %v", c.name, op.name, err)
			}
		}
		if err := os.Remove(hidden36(c.dst)); err != nil {
			t.Fatal(err)
		}
	}

	// The same spelling of a symlinked directory is valid for both the
	// recording and dst. Clean redundant path components, but do not resolve
	// the alias (or the macOS runner's /var) or change SyncDir's argument.
	flushes := 0
	s = newStager36(t, spool.Open(alias), options36{SyncDir: func(path string) error {
		flushes++
		if path != alias {
			t.Fatalf("directory spelling changed: got %q, want %q", path, alias)
		}
		d, err := os.Open(path)
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Sync()
	}})
	dst := alias + "/./cleaned.mp4"
	report, err := s.PrepareJoin(dst, []int{1})
	if err != nil || len(report.Omitted) != 0 || len(report.DurationsMS) != 1 || report.DurationsMS[0] != 250 {
		t.Fatalf("lexically matching destination refused: %+v, %v", report, err)
	}
	absent36(t, dst)
	if !bytes.Equal(read36(t, hidden36(dst)), piece) {
		t.Fatal("cleaned destination has the wrong prepared bytes")
	}
	if err := s.PublishJoin(dst); err != nil {
		t.Fatal(err)
	}
	same36(t, dst, hidden36(dst))
	if err := s.DiscardJoin(dst); err != nil {
		t.Fatal(err)
	}
	absent36(t, hidden36(dst))
	if flushes < 2 || !bytes.Equal(read36(t, dst), piece) || !bytes.Equal(read36(t, name36(r, 1)), piece) || !bytes.Equal(read36(t, filepath.Join(r.Dir, "init.mp4")), opening) {
		t.Fatal("confined join failed to flush names or preserve media and opening")
	}
}
