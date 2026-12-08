package spool

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func stagedWriterRecording(t *testing.T) (*Recording, []byte, []byte) {
	t.Helper()
	r, _ := newRecording(t)
	opening := read(t, filepath.Join("testdata", "writer", "init.mp4"))
	piece := read(t, filepath.Join("testdata", "writer", "piece-000001.mp4"))
	if err := r.PutOpening(opening); err != nil {
		t.Fatal(err)
	}
	return r, opening, piece
}

type stagingCloseFailure struct {
	io.ReadCloser
	err    error
	closed *int
}

func (f stagingCloseFailure) Close() error {
	*f.closed++
	return errors.Join(f.ReadCloser.Close(), f.err)
}

func TestStagingInputCloseFailureOmitsWholePiece(t *testing.T) {
	r, _, piece := stagedWriterRecording(t)
	for _, n := range []int{1, 3} {
		if err := os.WriteFile(filepath.Join(r.Dir, pieceName(n)), piece, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fault := errors.New("input close failed")
	closed := 0
	s := r.Staging(StageOptions{OpenPiece: func(path string) (io.ReadCloser, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		var closeErr error
		if filepath.Base(path) == pieceName(1) {
			closeErr = fault
		}
		return stagingCloseFailure{ReadCloser: f, err: closeErr, closed: &closed}, nil
	}})
	if duration, err := s.InspectPiece(1); duration != 2006 || !errors.Is(err, fault) || closed != 1 {
		t.Fatalf("inspection close: %d, %v, %d closes", duration, err, closed)
	}
	closed = 0
	dst := filepath.Join(r.Dir, "close-error.mp4")
	report, err := s.PrepareJoin(dst, []int{1, 3})
	if err != nil || !reflect.DeepEqual(report.Omitted, []int{1}) || !reflect.DeepEqual(report.DurationsMS, []int{2006, 2006}) || closed != 2 {
		t.Fatalf("join after close failure: %+v, %v, %d closes", report, err, closed)
	}
	if !bytes.Equal(read(t, hiddenPath(dst)), piece) {
		t.Fatal("failed input contributed media or prevented the later input")
	}
	for _, n := range []int{1, 3} {
		if !bytes.Equal(read(t, filepath.Join(r.Dir, pieceName(n))), piece) {
			t.Fatalf("closed piece %d changed", n)
		}
	}
}

type stagingShortOutput struct {
	*os.File
	synced, closed bool
	closeErr       error
}

func (f *stagingShortOutput) Write(p []byte) (int, error) {
	return f.File.Write(p[:len(p)/2])
}

func (f *stagingShortOutput) Sync() error {
	f.synced = true
	return f.File.Sync()
}

func (f *stagingShortOutput) Close() error {
	f.closed = true
	return errors.Join(f.File.Close(), f.closeErr)
}

func TestStagingShortWriteKeepsPartialForExplicitDiscard(t *testing.T) {
	r, opening, piece := stagedWriterRecording(t)
	closeErr := errors.New("close failed")
	dirErr := errors.New("directory flush failed")
	var output *stagingShortOutput
	s := r.Staging(StageOptions{
		CreateOutput: func(path string) (SyncWriteCloser, error) {
			f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, err
			}
			output = &stagingShortOutput{File: f, closeErr: closeErr}
			return output, nil
		},
		SyncDir: func(string) error { return dirErr },
	})
	err := s.WritePiece(9, bytes.NewReader(piece[len(opening):]))
	if !errors.Is(err, io.ErrShortWrite) || !errors.Is(err, closeErr) || !errors.Is(err, dirErr) || !output.closed || output.synced {
		t.Fatalf("short write was not kept as failed: %v, %+v", err, output)
	}
	dst := filepath.Join(r.Dir, pieceName(9))
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("short write published: %v", err)
	}
	partial := read(t, hiddenPath(dst))
	if err := r.Staging(StageOptions{}).WritePiece(9, bytes.NewReader(piece[len(opening):])); err == nil || !bytes.Equal(read(t, hiddenPath(dst)), partial) {
		t.Fatal("retry replaced the partial output")
	}
	if err := r.Staging(StageOptions{}).DiscardPiece(9); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read(t, filepath.Join(r.Dir, openingName)), opening) {
		t.Fatal("failure changed the opening")
	}
}

func TestStagingJoinNamesAndSuppliedDirectorySpelling(t *testing.T) {
	r, _, piece := stagedWriterRecording(t)
	if err := os.WriteFile(filepath.Join(r.Dir, pieceName(1)), piece, 0o600); err != nil {
		t.Fatal(err)
	}
	s := r.Staging(StageOptions{})
	// Piece numbers remain caller-chosen even beyond the six-digit minimum.
	dst := filepath.Join(r.Dir, pieceName(1000000))
	if _, err := s.PrepareJoin(dst, []int{1}); err == nil {
		t.Fatal("join took a piece name")
	}
	if err := os.WriteFile(hiddenPath(dst), piece, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, op := range []func(string) error{s.PublishJoin, s.DiscardJoin} {
		if err := op(dst); err == nil || !bytes.Equal(read(t, hiddenPath(dst)), piece) {
			t.Fatal("rejected destination changed its hidden output")
		}
	}
	r = Open(r.Dir + "/./")
	flushes := 0
	s = r.Staging(StageOptions{SyncDir: func(dir string) error {
		if dir != r.Dir {
			t.Fatalf("SyncDir got %q, want supplied %q", dir, r.Dir)
		}
		flushes++
		return syncDir(dir)
	}})
	dst = filepath.Join(r.Dir, "spelling.mp4")
	if _, err := s.PrepareJoin(dst, []int{1}); err != nil {
		t.Fatal(err)
	}
	if err := s.PublishJoin(dst); err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardJoin(dst); err != nil {
		t.Fatal(err)
	}
	if flushes < 3 || !bytes.Equal(read(t, dst), piece) {
		t.Fatal("directory spelling prevented a flushed join")
	}
}

func TestCaptureJoinNoTimingDoesNotInventEndpoint(t *testing.T) {
	r, opening, _ := stagedWriterRecording(t)
	if err := os.WriteFile(filepath.Join(r.Dir, pieceName(2)), []byte("broken media"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := r.Staging(StageOptions{})
	dst := filepath.Join(r.Dir, "no-timing.mp4")
	report, err := s.PrepareCaptureJoin(dst, []int{1, 2}, []Capture{
		{FirstPiece: 1, Opening: opening, OffsetTicks: 100, OffsetTimescale: 1},
	})
	if err == nil || !reflect.DeepEqual(report.Omitted, []int{1, 2}) || !reflect.DeepEqual(report.DurationsMS, []int{4000, 4000}) || report.EndTimescale != 0 || report.EndTicks != 0 {
		t.Fatalf("unusable input invented media time: %+v, %v", report, err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed join published: %v", err)
	}
	if err := s.DiscardJoin(dst); err != nil {
		t.Fatal(err)
	}
}
