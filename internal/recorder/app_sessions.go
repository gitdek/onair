package recorder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/delivery"
)

// UseSessions binds the same lazy driver used by Menu, Event and Segment.
// Only the disk, finishing, observation and fault seams are replaceable here;
// App still owns capture preparation, its menu and legacy migration.
func (a *App) UseSessions(opts SessionOptions) (*SessionDriver, error) {
	a.initMu.Lock()
	defer a.initMu.Unlock()
	a.mu.Lock()
	if a.sessions != nil || a.sessionErr != nil {
		d, err := a.sessions, a.sessionErr
		a.mu.Unlock()
		return d, err
	}
	a.mu.Unlock()
	observe := opts.Display
	opts.Display = func(n SessionNotice) error {
		a.sessionNotice(n)
		if observe != nil {
			return observe(n)
		}
		return nil
	}
	opts.Capture = a.sessionCapture
	opts.Preflight = func(t SessionToken, c Config) {
		a.mu.Lock()
		if a.sessionFault() != nil || a.quitting || a.stopAsked {
			a.mu.Unlock()
			return
		}
		if !c.Microphone {
			d := a.sessions
			a.mu.Unlock()
			_ = d.Ready(t, nil)
			return
		}
		a.token, a.asked = t, c
		a.state, a.note = asking, askingNote
		if t.Attempt > 1 {
			a.unheard = ""
			a.note = join("Restarting…", askingNote)
			a.restarting = true
		}
		ask := a.preflight.ID == 0
		if ask {
			a.preflight = t
		}
		a.show()
		a.mu.Unlock()
		if ask {
			a.edge.AskMicrophone()
		}
	}
	opts.Quit = a.sessionQuit
	opts.Legacy = nil
	opts.Folder = func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.destination()
	}
	d, err := a.openSessions(opts, true)
	a.mu.Lock()
	a.sessions, a.sessionErr = d, err
	if err != nil {
		a.note = "On Air couldn't read its own pieces: " + err.Error()
	} else if d.recovering != 0 {
		if strings.HasPrefix(a.note, "On Air couldn't read what to record") {
			a.launchNote = a.note
		}
		intent := d.kept.CaptureIntents[d.recovering]
		a.token, a.asked = intent.Token, intent.Selection
		a.state, a.note, a.restarting = starting, "Recovering…", true
	}
	a.show()
	a.mu.Unlock()
	if err == nil {
		d.watchHalt(func() { a.halted(d) })
		d.progress = a.sessionProgress
		d.mu.Lock()
		d.kickLocked()
		d.mu.Unlock()
	}
	return d, err
}

func (a *App) sessionMenu(action Action) {
	d, err := a.UseSessions(SessionOptions{})
	defer a.halted(d)
	if err != nil || d.failed() != nil {
		a.mu.Lock()
		if action == Stop || action == Quit {
			a.stopAsked = true
			a.quitting = a.quitting || action == Quit
		}
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	t := a.token
	switch action {
	case Start:
		if a.quitting {
			a.note = "On Air quits once the last recording is handed over."
			a.show()
			a.mu.Unlock()
			return
		}
		if a.state != idle {
			c, waiting := a.asked, a.state == asking
			a.mu.Unlock()
			_, _ = d.Start(c)
			if waiting {
				a.mu.Lock()
				a.note = askingNote
				a.show()
				a.mu.Unlock()
			}
			return
		}
		target, f := a.target()
		if !target.Window && target.Display == "" {
			a.note = "On Air couldn't start: no main display is available."
			a.show()
			a.mu.Unlock()
			return
		}
		a.asked = a.config
		a.asked.Target, a.asked.LeaveOutOwnWindows = target, a.live
		a.mic, a.unheard, a.stopped = "", "", ""
		a.restarting = false
		a.gaps = ""
		a.fallback, a.stopAsked = f, false
		a.notices, a.noticeIDs, a.handed = nil, nil, ""
		a.state, a.note = starting, "Starting…"
		c, context := a.asked, a.sessionContext()
		a.mu.Unlock()
		_, err = d.start(c, context)
		if err != nil {
			a.mu.Lock()
			a.state, a.note = idle, "On Air couldn't start: "+err.Error()
			a.show()
			a.mu.Unlock()
		}
		return
	case Stop, Quit:
		if action == Quit {
			a.quitting = true
		}
		a.stopAsked = true
		if a.state == asking {
			if a.restarting {
				a.note = "Finishing…"
			}
			a.state, a.token = idle, SessionToken{}
		} else if a.state == recording {
			a.state = stopping
		}
		if a.state != idle {
			a.note = "Finishing…"
		}
		a.show()
	}
	a.mu.Unlock()
	switch action {
	case Stop:
		_ = d.Stop(t.ID, "")
	case Quit:
		_ = d.Quit()
	case RetryFailed:
		_ = d.retryAll(false)
	}
}

func (a *App) sessionCapture(t SessionToken, mode int, c Config) {
	a.mu.Lock()
	if a.sessionFault() != nil {
		a.mu.Unlock()
		return
	}
	a.token = t
	if mode == session.StartMode {
		a.captureOutstanding, a.captureStopSent = true, false
		a.asked, a.state = c, starting
		if t.Attempt > 1 {
			a.note = "Restarting…"
			a.restarting = true
		}
	} else {
		if !a.captureOutstanding || a.captureStopSent {
			a.mu.Unlock()
			return
		}
		a.captureStopSent = true
		a.stopAsked, a.state = true, stopping
		a.note = "Finishing…"
	}
	call := a.edge.Stop
	if mode == session.StartMode {
		call = func() { a.edge.Start(c) }
	}
	dispatch := a.queueCapture(call)
	a.show()
	a.mu.Unlock()
	if dispatch {
		a.runCaptureCalls()
	}
}

// The App lock is held. Claim one dispatcher before releasing it, so an
// emergency Stop cannot overtake a Start that has not reached the edge yet.
// Quit uses the same order. Callbacks may reenter App and queue the next call.
func (a *App) queueCapture(call func()) bool {
	a.captureCalls = append(a.captureCalls, call)
	if a.captureDispatching {
		return false
	}
	a.captureDispatching = true
	return true
}

func (a *App) runCaptureCalls() {
	for {
		a.mu.Lock()
		if len(a.captureCalls) == 0 {
			a.captureDispatching = false
			a.mu.Unlock()
			return
		}
		call := a.captureCalls[0]
		a.captureCalls[0] = nil
		a.captureCalls = a.captureCalls[1:]
		a.mu.Unlock()
		call()
	}
}

// Segment forwards the writer's bytes unchanged to their durable owner.
func (a *App) Segment(opening bool, data []byte) {
	a.mu.Lock()
	d, t := a.sessions, a.token
	a.mu.Unlock()
	if d != nil && t.ID != 0 {
		_ = d.Segment(t, opening, data)
	}
}

func (a *App) Event(event Event, message string) {
	a.mu.Lock()
	d, t := a.sessions, a.token
	if event == Finished || event == Failed || event == MicrophoneFailed || event == TargetGone {
		a.captureOutstanding = false
	}
	if a.sessionFault() != nil {
		stop := event == PersonStopped && !a.stopAsked
		if stop {
			a.stopAsked = true
		}
		a.show()
		a.mu.Unlock()
		if stop {
			a.halted(d)
		}
		return
	}
	defer a.halted(d)
	if event == MicrophoneAllowed || event == MicrophoneRefused {
		owner := a.preflight
		a.preflight = SessionToken{}
		if owner.ID == 0 {
			a.mu.Unlock()
			return
		}
		if owner != t {
			// Drain the cancelled request's answer before asking for the
			// current session. Never have two untagged replies in flight.
			ask := d != nil && d.failed() == nil && t.ID != 0 && a.state == asking
			if ask {
				a.preflight = t
			}
			a.mu.Unlock()
			if ask {
				a.edge.AskMicrophone()
			}
			return
		}
	}
	if event == PickerFailed {
		a.note = "The window picker didn't open: " + message
		a.show()
		a.mu.Unlock()
		return
	}
	if event == WindowClosed {
		a.window = ""
		if d == nil || t.ID == 0 || a.state == idle || !a.asked.Target.Window {
			a.show()
			a.mu.Unlock()
			return
		}
		a.stopped = "the window being recorded closed."
		a.stopAsked = true
		a.mu.Unlock()
		_ = d.Stop(t.ID, "Recording stopped by itself: the window being recorded closed.")
		return
	}
	if event == PersonStopped {
		// The person stopped sharing from macOS's own controls. That is their
		// Stop: the recording ends, and capture's end follows.
		if d == nil || t.ID == 0 || a.state == idle {
			a.mu.Unlock()
			return
		}
		a.stopAsked = true
		if a.state == recording {
			a.state = stopping
		}
		a.note = "Finishing…"
		a.show()
		a.mu.Unlock()
		_ = d.Stop(t.ID, "Recording stopped: sharing was stopped from macOS.")
		return
	}
	if d == nil || t.ID == 0 || d.failed() != nil {
		a.mu.Unlock()
		return
	}
	switch event {
	case MicrophoneAllowed, MicrophoneRefused:
		if a.state != asking {
			a.mu.Unlock()
			return
		}
		a.state, a.note = starting, "Starting…"
		if a.restarting {
			a.note = "Restarting…"
		}
		if event == MicrophoneRefused {
			a.mic = "On Air isn't allowed to use it. Allow On Air in System Settings, Privacy & Security, Microphone, then start a new recording."
			a.asked.Microphone = false
			a.note = "Starting without the microphone…"
			if a.restarting {
				a.note = "Restarting without the microphone…"
			}
		}
		c, context := a.asked, a.sessionContext()
		a.show()
		a.mu.Unlock()
		if d.configure(t, c, context, false) == nil {
			_ = d.Ready(t, nil)
		}
		return
	case MicrophoneQuiet, MicrophoneHeard:
		if !a.asked.Microphone || (a.state != recording && a.state != stopping) {
			a.mu.Unlock()
			return
		}
		if event == MicrophoneQuiet {
			if message == "" {
				message = "none of its sound came."
			}
			a.unheard = message
		} else {
			a.unheard = ""
		}
		if a.state == recording {
			a.note = a.recordingNote()
			a.show()
		}
		c, context := a.asked, a.sessionContext()
		a.mu.Unlock()
		_ = d.configure(t, c, context, false)
		return
	case MicrophoneFailed, TargetGone:
		again := false
		if !a.stopAsked {
			if event == MicrophoneFailed {
				again = a.withoutMicrophone(message)
			} else {
				again = a.withoutTarget()
			}
		}
		if again {
			c, context := a.asked, a.sessionContext()
			a.mu.Unlock()
			if err := d.configure(t, c, context, true); errors.Is(err, errDiskCaptureClosed) {
				a.mu.Lock()
				if a.token == t {
					a.state, a.token, a.note = idle, SessionToken{}, ""
					a.show()
				}
				a.mu.Unlock()
			}
			return
		}
		if event == TargetGone && message == "" {
			message = "the established capture target is unavailable."
		}
		event = Failed
	}
	context := a.sessionContext()
	c := a.asked
	switch event {
	case Started:
		if a.state != starting {
			a.mu.Unlock()
			return
		}
		a.state, a.note = recording, a.recordingNote()
	case Finished, Failed:
		if event == Finished && message != "" {
			message = "Not all of it was written: " + message
		} else if event == Failed && message != "" {
			// Capture stopped, not necessarily the recording: the driver may
			// restart capture in the same recording.
			message = "Capture stopped by itself: " + sentence(message)
		}
		// Keep selection locked while the driver drains the old capture and
		// decides its replacement. Only permanent core closure releases it.
		restart := !a.stopAsked && a.state != starting
		a.note = "Finishing…"
		if restart {
			a.note = "Restarting…"
		}
		a.restarting = restart
		a.state = starting
	default:
		a.mu.Unlock()
		return
	}
	a.show()
	a.mu.Unlock()
	if d.configure(t, c, context, false) == nil {
		_ = d.Report(t, event, message)
	}
}

func (a *App) withoutMicrophone(why string) bool {
	if a.state != starting || !a.asked.Microphone || a.mic != "" || a.quitting {
		return false
	}
	if why == "" {
		why = "no reason was given."
	}
	a.mic, a.note = why, "Starting without the microphone…"
	a.asked.Microphone = false
	a.show()
	return true
}

func (a *App) sessionContext() string {
	mic, unheard := "", ""
	if a.mic != "" {
		mic = "The microphone wasn't recorded: " + a.mic
	}
	if a.unheard != "" {
		unheard = "The microphone wasn't heard: " + a.unheard
	}
	return join(a.fallback.then(), mic, unheard)
}

func (a *App) sessionNotice(n SessionNotice) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch n.Kind {
	case "capture-ended":
		if a.token.ID == n.ID && a.state != idle {
			a.state, a.token, a.note = idle, SessionToken{}, "Finishing…"
			a.restarting = false
			if a.launchNote != "" {
				a.note, a.launchNote = a.launchNote, ""
			}
		}
	case "gap":
		if a.token.ID == n.ID {
			a.gaps = n.Text
			if a.state == recording {
				a.note = a.recordingNote()
			}
		}
	case "end", "hand-over", "retry":
		if a.notices == nil {
			a.notices = make(map[int]string)
		}
		if _, exists := a.notices[n.ID]; !exists {
			a.noticeIDs = append(a.noticeIDs, n.ID)
		}
		a.notices[n.ID] = n.Text
		var words []string
		for _, id := range a.noticeIDs {
			words = append(words, a.notices[id])
		}
		a.handed = join(words...)
		if !n.Result.Empty && (a.last == "" || filepath.Base(n.Path) >= filepath.Base(a.last)) {
			a.last = n.Path
		}
		if a.state == idle {
			// Keep the capture's note separate from delivery's words after
			// displaying the complete saved end. Picking a new target clears
			// that note, as it did before sessions owned the recording.
			kept := ""
			if strings.HasPrefix(a.note, "On Air couldn't read what to record") {
				kept = a.note
			}
			w := ""
			if n.Result.Outcome == session.Handed {
				w = word(delivery.Report{Handed: true, File: filepath.Base(n.Path), Path: n.Path}, filepath.Dir(n.Path))
			}
			if w != "" && strings.HasSuffix(a.handed, w) {
				a.note = join(kept, strings.TrimSpace(strings.TrimSuffix(a.handed, w)))
				a.handed = w
			} else {
				a.note, a.handed = join(kept, a.handed), ""
			}
		}
	case "progress":
		if a.state == idle && !strings.HasPrefix(a.note, "On Air couldn't read what to record") {
			a.note = ""
		}
		a.handed = n.Text
	case "automatic-stop":
		if a.token.ID == n.ID {
			a.note = n.Text
		}
	default:
		a.note = n.Text
	}
	a.show()
}

// This runs inside the pieces caller's hand-over boundary, after all launch
// records have been read. Only On Air's default folder may be created.
func (a *App) sessionProgress(id int, name string) error {
	a.mu.Lock()
	folder, own := a.destination(), a.folder == ""
	a.mu.Unlock()
	if own {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			return err
		}
	}
	a.sessionNotice(SessionNotice{ID: id, Kind: "progress", Text: fmt.Sprintf("Handing “%s” to “%s”…", name, filepath.Base(folder))})
	return nil
}
