package recorder

import (
	"errors"
	"fmt"
	"sync"

	"github.com/gitdek/onair/core/diskguard/diskguard"
)

var errDiskCaptureClosed = errors.New("capture ended after a refused disk continuation")

const (
	diskStartBytes   int64 = 20_000_000_000
	diskReserveBytes int64 = 10_000_000_000
	diskPieceBytes   int64 = 64_000_000
)

const diskStopReason = "Recording stopped because the disk is nearly full."

// Each accepted capture owns a guard. Readings hold no control or media lock;
// permanent closure retires this owner even when an old query is still out.
type diskGuard struct {
	mu    sync.Mutex
	core  *diskguard.Guard
	root  string
	read  func(string) (int64, error)
	ended bool
}

func newDiskGuard(root string, read func(string) (int64, error)) *diskGuard {
	g, ok := diskguard.New(diskStartBytes, diskReserveBytes, diskPieceBytes)
	if !ok {
		panic("invalid recording disk thresholds")
	}
	if read == nil {
		read = spoolFreeSpace
	}
	return &diskGuard{core: g, root: root, read: read}
}

func (g *diskGuard) check(run func(int64) (diskguard.Decision, bool)) (diskguard.Decision, bool) {
	free, err := g.read(g.root)
	if err != nil || free < 0 {
		free = diskguard.FailedReading
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ended {
		return diskguard.Decision{}, false
	}
	return run(free)
}

func (g *diskGuard) start() (diskguard.Decision, bool) {
	return g.check(func(free int64) (diskguard.Decision, bool) {
		return g.core.CheckStart(diskguard.Idle, free)
	})
}

func (g *diskGuard) piece(final bool) (diskguard.Decision, bool) {
	return g.check(func(free int64) (diskguard.Decision, bool) {
		if final {
			return g.core.ReportFinalPiece(diskguard.FinalReading, free)
		}
		return g.core.ReportPiece(diskguard.Reading, free)
	})
}

// Resume and recovery both need fresh continuation readings. Recovery is for
// a future capture-resumption caller; launch currently only finishes media.
func (g *diskGuard) resume() (diskguard.Decision, bool) {
	return g.check(func(free int64) (diskguard.Decision, bool) {
		return g.core.ResumeCapture(diskguard.Suspended, free)
	})
}

func (g *diskGuard) recover() (diskguard.Decision, bool) {
	return g.check(func(free int64) (diskguard.Decision, bool) {
		return g.core.RecoverRecording(diskguard.Idle, free)
	})
}

func (g *diskGuard) started() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ended {
		g.core.CaptureStarted(diskguard.Ready)
	}
}

func (g *diskGuard) end() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.core.CaptureEndedForGood(diskguard.Drained)
	g.ended = true
}

func diskStartRefusal(d diskguard.Decision) error {
	if d.NoticeFree == diskguard.FailedReading {
		return fmt.Errorf("couldn't read available disk space; %.0f GB is required to start", float64(d.NoticeNeed)/1e9)
	}
	return fmt.Errorf("the disk has %g GB available; %.0f GB is required to start", float64(d.NoticeFree)/1e9, float64(d.NoticeNeed)/1e9)
}
