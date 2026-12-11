//go:build darwin

package mac

import "testing"

func TestTheMenuKeepsStopWhenTheRecordingClockIsOff(t *testing.T) {
	for _, c := range []struct {
		name                     string
		recording, open, canStop bool
		action                   int
		enabled                  bool
	}{
		{"recording", true, false, true, 2, true},
		{"fault with capture", false, false, true, 2, true},
		{"fault after Stop", false, false, false, 1, false},
		{"healthy idle", false, true, false, 1, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			action, enabled, clock, quit := testMenu(c.recording, c.open, c.canStop)
			if action != c.action || enabled != c.enabled || clock != c.recording || !quit {
				t.Fatalf("menu action=%d enabled=%v clock=%v quit=%v", action, enabled, clock, quit)
			}
		})
	}
}
