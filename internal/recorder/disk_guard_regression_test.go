package recorder

import (
	"errors"
	"testing"

	"github.com/gitdek/onair/core/diskguard/diskguard"
)

func TestDiskContinuationHelpersReadFreshAndKeepStop(t *testing.T) {
	for _, recovery := range []bool{false, true} {
		name := "resume"
		if recovery {
			name = "recovery"
		}
		t.Run(name, func(t *testing.T) {
			free, readErr, reads := int64(20_000_000_000), error(nil), 0
			g := newDiskGuard("spool", func(path string) (int64, error) {
				if path != "spool" {
					t.Fatalf("reading another filesystem: %s", path)
				}
				reads++
				return free, readErr
			})
			if d, ran := g.start(); !ran || !d.Allowed {
				t.Fatal("start boundary refused")
			}
			g.started()
			check := g.resume
			if recovery {
				check = g.recover
			}
			free = 10_128_000_000
			if d, ran := check(); !ran || !d.Allowed || d.EmitsStop || reads != 2 {
				t.Fatalf("fresh continuation at its boundary: %+v, reads=%d", d, reads)
			}
			free, readErr = 100_000_000_000, errors.New("disk unavailable")
			if d, ran := check(); !ran || d.Allowed || !d.EmitsStop || d.Reading != diskguard.FailedReading || reads != 3 {
				t.Fatalf("failed fresh continuation: %+v, reads=%d", d, reads)
			}
			readErr = nil
			if d, ran := check(); !ran || d.Allowed || d.EmitsStop || !d.WasStopped || reads != 4 {
				t.Fatalf("good reading withdrew or repeated Stop: %+v, reads=%d", d, reads)
			}
			if d, ran := g.piece(true); !ran || d.EmitsStop || !d.WasStopped {
				t.Fatalf("final piece lost the latch: %+v", d)
			}
			g.end()
			if command, reason := g.core.RequestedStop(); command != diskguard.NoCommand || reason != diskguard.NoReason {
				t.Fatal("permanent closure did not clear the core's stop")
			}
			if _, ran := check(); ran {
				t.Fatal("a permanently closed capture used a late reading")
			}
		})
	}
}

func TestDiskContinuationHelpersRefuseLowAndInvalidReadings(t *testing.T) {
	for _, free := range []int64{10_127_999_999, -9} {
		for _, recovery := range []bool{false, true} {
			g := newDiskGuard("spool", func(string) (int64, error) { return free, nil })
			check := g.resume
			if recovery {
				check = g.recover
			}
			d, ran := check()
			if !ran || d.Allowed || !d.EmitsStop {
				t.Fatalf("unsafe continuation (%d, recovery=%t): %+v", free, recovery, d)
			}
			if free < 0 && d.Reading != diskguard.FailedReading {
				t.Fatal("invalid byte count was not a failed reading")
			}
		}
	}
}

func TestDiskReaderOptionsOverrideAppDefault(t *testing.T) {
	for _, integrated := range []bool{false, true} {
		f := newFixture(t)
		if err := f.app.SetFreeSpaceReader(func(string) (int64, error) {
			t.Error("App default used despite explicit reader")
			return 0, nil
		}); err != nil {
			t.Fatal(err)
		}
		reads := 0
		opts := SessionOptions{FreeSpace: func(string) (int64, error) {
			reads++
			return 0, nil
		}}
		open := f.app.OpenSessions
		if integrated {
			open = f.app.UseSessions
		}
		d, err := open(opts)
		if err != nil {
			t.Fatal(err)
		}
		if id, err := d.Start(Config{}); id != 0 || err == nil || reads != 1 {
			t.Fatalf("explicit refusal: id=%d, err=%v, reads=%d", id, err, reads)
		}
		if err := wait49(d); err != nil {
			t.Fatal(err)
		}
	}
}
