package recorder

import (
	"errors"
	"fmt"
)

// The App lock is held. The driver's original fault remains the authority;
// a failed emergency save must neither replace it nor clear it.
func (a *App) sessionFault() error {
	if a.sessionErr != nil {
		return a.sessionErr
	}
	if a.sessions != nil {
		return a.sessions.failed()
	}
	return nil
}

func (a *App) haltNote(err error) string {
	note := fmt.Sprintf("On Air halted on a recording fault: %s Saved pieces remain in %s. Choose Stop or Quit, then relaunch On Air to finish the saved recording.", sentence(err.Error()), a.spool)
	if a.haltStopErr != nil {
		note = join(note, "On Air couldn't save Stop: "+sentence(a.haltStopErr.Error()), "The next launch may continue the recording.")
	}
	return note
}

// Called both by the fault notification and after a person's action. The
// latter must still take effect when its own ordinary processing faults.
func (a *App) halted(d *SessionDriver) {
	a.mu.Lock()
	if a.sessionFault() == nil {
		a.mu.Unlock()
		return
	}
	a.preflight = SessionToken{}
	stop := a.stopAsked || a.quitting
	a.show()
	a.mu.Unlock()
	if stop {
		a.stopHalted(d)
	}
}

// No driver worker or capture reply is needed to stop and quit. The lock
// orders repeated actions and their best-effort saves; no App lock is held
// across capture or disk calls. Late edge replies only update the fault view.
func (a *App) stopHalted(d *SessionDriver) {
	a.haltMu.Lock()
	defer a.haltMu.Unlock()
	a.mu.Lock()
	dispatch := false
	if a.captureOutstanding && !a.captureStopSent {
		a.captureStopSent = true
		dispatch = a.queueCapture(a.edge.Stop)
	}
	a.stopAsked = true
	a.state, a.token, a.preflight = idle, SessionToken{}, SessionToken{}
	saved := a.haltStopSaved
	a.show()
	a.mu.Unlock()
	if dispatch {
		a.runCaptureCalls()
	}
	if !saved {
		err := errors.New("no readable session driver is available")
		if d != nil {
			err = d.stopHalted()
		}
		a.mu.Lock()
		a.haltStopErr, a.haltStopSaved = err, err == nil
		a.mu.Unlock()
	}
	a.mu.Lock()
	quit := a.quitting
	a.show()
	a.mu.Unlock()
	if quit {
		a.sessionQuit()
	}
}

func (a *App) sessionQuit() {
	a.mu.Lock()
	dispatch := false
	if !a.quitSent {
		dispatch = a.queueCapture(a.edge.Quit)
	}
	a.quitSent = true
	a.mu.Unlock()
	if dispatch {
		a.runCaptureCalls()
	}
}
