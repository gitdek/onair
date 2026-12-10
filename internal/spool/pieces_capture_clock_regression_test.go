package spool_test

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"github.com/gitdek/onair/internal/spool"
)

// time.Add moves both clocks. Change only its monotonic reading to model a
// wall-clock adjustment without setting the machine's clock or waiting.
func captureClockJump(t *testing.T, start time.Time, wall, elapsed time.Duration) time.Time {
	t.Helper()
	stamp := start.Add(wall)
	if stamp == stamp.Round(0) {
		t.Fatal("clock fixture needs a monotonic reading")
	}
	ext := reflect.ValueOf(&stamp).Elem().FieldByName("ext")
	if !ext.IsValid() || ext.Kind() != reflect.Int64 || !ext.CanAddr() {
		t.Fatal("time.Time no longer exposes the expected monotonic storage")
	}
	*(*int64)(ext.Addr().UnsafePointer()) += int64(elapsed - wall)
	if stamp.Sub(start) != elapsed || stamp.Round(0).Sub(start.Round(0)) != wall {
		t.Fatal("clock fixture did not separate wall and monotonic intervals")
	}
	return stamp
}

func TestCaptureWallClockChangesSurviveSavingAndReload(t *testing.T) {
	for _, anchor := range []string{"closed-piece", "empty-attempt"} {
		for _, wall := range []time.Duration{time.Hour, -time.Hour} {
			t.Run(anchor+"/"+wall.String(), func(t *testing.T) {
				p := new56(t, spool.PiecesOptions{})
				p.clock = time.Now()
				op := opening54(tracks54(), 1, 0, 0)
				begin56(t, p, 1, op)
				endpoint := uint64(0)
				if anchor == "closed-piece" {
					p.clock = p.clock.Add(time.Second)
					put56(t, p, op, basic54(26, 0, "A"))
					endpoint = 27
				}
				pause56(t, p)
				p.clock = captureClockJump(t, p.clock, wall, 2*time.Second)
				begin56(t, p, 2, op)
				wantGap := wall
				if wantGap < 0 {
					wantGap = 0
				}
				s := p.c.Snapshot()
				a := s.Captures[1]
				if a.InterruptionDuration != wantGap {
					t.Fatalf("saved gap = %s, want wall interval %s", a.InterruptionDuration, wantGap)
				}
				fraction56(t, a.OffsetTicks, a.OffsetTimescale, endpoint+uint64(wantGap/time.Second)*600, 600)
				p.clock = p.clock.Add(time.Second)
				put56(t, p, op, basic54(26, 0, "B"))
				s = p.c.Snapshot()
				for _, a := range s.Captures {
					for _, at := range []time.Time{a.RequestedAt, a.StartedAt, a.InterruptionStart} {
						if at != at.Round(0) {
							t.Fatal("capture kept a clock that JSON cannot preserve")
						}
					}
				}
				for _, cl := range s.Closures {
					if cl.At != cl.At.Round(0) {
						t.Fatal("closure kept a clock that JSON cannot preserve")
					}
				}
				want := snapshot56(t, p.c)
				p.load(t, spool.PiecesOptions{})
				must41(t, p.c.Run(p.folder))
				if !reflect.DeepEqual(want, snapshot56(t, p.c)) {
					t.Fatal("reload changed wall-clock evidence")
				}
				must41(t, p.c.FinishCapture())
				must41(t, p.c.Run(p.folder))
				if !p.c.Snapshot().Core.Meta.HandedOver {
					t.Fatal("clock adjustment prevented delivery")
				}
				if anchor == "closed-piece" && !bytes.Equal(read41(t, piece41(p.r, 1)), piece54(op, basic54(26, 0, "A"))) {
					t.Fatal("clock adjustment changed prior media")
				}
			})
		}
	}
}
