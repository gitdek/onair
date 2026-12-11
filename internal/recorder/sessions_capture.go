package recorder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

// Start accepts through the core, then saves identity, selection and creation
// intent together before making the pieces record or invoking either edge.
func (d *SessionDriver) Start(c Config) (int, error) {
	return d.start(c, "")
}

func (d *SessionDriver) start(c Config, context string) (int, error) {
	at := d.opts.Now()
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return 0, err
	}
	if d.quitting {
		d.mu.Unlock()
		return 0, errors.New("On Air is draining recordings before quitting")
	}
	id := d.kept.NextID
	if id > sessionCapacity {
		d.mu.Unlock()
		return 0, errors.New("the session identity space is exhausted")
	}
	if d.core.Control.Capture.ID != 0 || d.draining.ID != 0 || d.recovering != 0 {
		menu, _ := d.core.RefuseStart(id)
		err := d.save()
		d.mu.Unlock()
		if err == nil {
			err = d.display(SessionNotice{ID: menu.ID, Kind: "refused", Text: "On Air is already recording. Stop it before starting another."})
		}
		return 0, errors.Join(errors.New("On Air is already recording"), err)
	}
	check := d.startCheck
	guard := newDiskGuard(d.root, d.opts.FreeSpace)
	d.mu.Unlock()
	decision, ran := guard.start()
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return 0, err
	}
	if d.quitting || check != d.startCheck || id != d.kept.NextID || d.core.Control.Capture.ID != 0 || d.recovering != 0 {
		d.mu.Unlock()
		return 0, errors.New("Start was cancelled or another recording started")
	}
	if !ran || !decision.Allowed {
		d.mu.Unlock()
		return 0, diskStartRefusal(decision)
	}
	name := at.Format("2006-01-02 15.04.05")
	if !d.integrated {
		name = fmt.Sprintf("%s-%06d", name, id)
	}
	dir := filepath.Join(d.root, name)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		d.mu.Unlock()
		if err == nil {
			err = fmt.Errorf("recording directory %s exists already", dir)
		}
		return 0, err
	}
	if !d.core.Start(id) {
		d.mu.Unlock()
		return 0, errors.New("the session core refused Start")
	}
	d.kept.NextID++
	d.disk = guard
	d.kept.Contexts[id] = context
	d.kept.Directories[id], d.kept.Selections[id], d.kept.Creating[id] = dir, c, true
	d.kept.CaptureIntents[id] = CaptureIntent{Token: d.token(d.core.Control.Capture), RequestedAt: at, Selection: c, TargetKnown: true}
	d.preflight, d.preflightSent = d.opts.Preflight != nil, false
	d.captureReady, d.captureSent, d.stopSent = false, false, false
	h := &sessionPieces{id: id, dir: dir, name: name + " On Air.mp4", creating: true}
	h.mu.Lock()
	d.handles[dir] = h
	err := d.save()
	d.mu.Unlock()
	if err == nil {
		err = d.createPieces(h)
	}
	if err == nil {
		d.mu.Lock()
		delete(d.kept.Creating, id)
		err = d.save()
		if d.core.Control.Capture.ID == id {
			d.captureReady = true
		}
		d.mu.Unlock()
	}
	h.mu.Unlock()
	if err != nil {
		return 0, d.fail(err)
	}
	return id, d.dispatchCapture()
}

func (d *SessionDriver) token(c session.Capture) SessionToken {
	// The core counts retries from zero; durable capture identities start at 1.
	return SessionToken{ID: c.ID, Launch: d.kept.Launch, Attempt: c.Attempt + 1}
}

func (d *SessionDriver) owns(t SessionToken) bool {
	c := d.core.Control.Capture
	return c.ID != 0 && t == d.token(c) || t.ID != 0 && t == d.draining
}

// Dispatch is claimed under mu, but invokes the edge after releasing it. A
// synchronous edge may report Started or read Snapshot from inside its call.
func (d *SessionDriver) dispatchCapture() error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	capture := d.core.Control.Capture
	if capture.ID == 0 || !d.captureReady {
		d.mu.Unlock()
		return nil
	}
	t, c := d.token(capture), d.kept.Selections[capture.ID]
	name := ""
	switch {
	case capture.Mode == session.StartMode && d.preflight && !d.preflightSent:
		d.preflightSent, name = true, "preflight"
	case capture.Mode == session.StartMode && !d.preflight && !d.captureSent:
		d.captureSent, name = true, "capture-start"
	case capture.Mode == session.StopMode && !d.stopSent:
		d.stopSent, name = true, "capture-stop"
	}
	d.mu.Unlock()
	if name == "" {
		return nil
	}
	return d.effect(name, func() error {
		if name == "preflight" {
			d.opts.Preflight(t, c)
		} else {
			if d.opts.Capture == nil {
				return errors.New("no session capture was supplied")
			}
			d.opts.Capture(t, capture.Mode, c)
		}
		return nil
	})
}

// Ready closes a refused preflight immediately. A cancelled or old answer has
// no ownership and cannot start capture, even if another session has started.
func (d *SessionDriver) Ready(t SessionToken, refusal error) error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	if !d.owns(t) || !d.preflight || !d.preflightSent {
		d.mu.Unlock()
		return nil
	}
	d.preflight = false
	if refusal != nil {
		d.addReason(t.ID, refusal.Error())
		if !d.core.CaptureFailed(t.ID, t.ID) {
			d.mu.Unlock()
			return d.fail(errors.New("the session core refused preflight finality"))
		}
		d.endDisk()
	}
	err := d.save()
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if refusal != nil {
		return d.captureClosed(t.ID)
	}
	return d.dispatchCapture()
}

func (d *SessionDriver) Stop(id int, reason string) error {
	return d.stop(id, reason, false, SessionToken{})
}

func (d *SessionDriver) Quit() error { return d.stop(0, "", true, SessionToken{}) }

func (d *SessionDriver) stop(id int, reason string, quit bool, owner SessionToken) error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	if owner.ID != 0 && !d.owns(owner) {
		d.mu.Unlock()
		return nil
	}
	if id < 0 || id > sessionCapacity {
		d.mu.Unlock()
		return errors.New("invalid session identity for Stop")
	}
	if quit {
		d.quitting = true
	}
	d.startCheck++
	handle := 0
	if id > 0 && session.IsRunning(d.core.Records[id-1]) && reason != "" {
		d.addReason(id, reason)
		handle = id
	}
	menu, ok := d.core.Stop(id, handle)
	if !ok {
		d.mu.Unlock()
		return errors.New("the session core refused Stop")
	}
	if d.recovering != 0 && (id == 0 || id == d.recovering) {
		d.endDisk()
	}
	c := d.core.Control.Capture
	if c.ID != 0 && (id == 0 || id == c.ID) {
		if d.preflight || !d.captureSent {
			// Capture has never been invoked. Startup refusal is the core's
			// permanent close for this accepted, cancelled request. After a
			// restart, earlier attempts recorded: only the restart stopped.
			words := "Preflight was cancelled before capture started."
			if d.core.Records[c.ID-1].Retries > 0 {
				words = "The recording was stopped while capture was restarting."
			}
			d.addReason(c.ID, words)
			d.core.CaptureFailed(c.ID, c.ID)
			d.endDisk()
			d.preflight = false
		} else {
			d.core.RequestStop(c.ID)
		}
	}
	err := d.save()
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if err := d.captureClosed(c.ID); err != nil {
		return err
	}
	if err := d.dispatchCapture(); err != nil {
		return err
	}
	if menu.Kind == session.AutomaticStopMenu {
		words := reason
		if d.integrated && reason == "Recording stopped by itself: the window being recorded closed." {
			words = "Finishing…"
		}
		if err := d.display(SessionNotice{ID: menu.ID, Kind: "automatic-stop", Text: words}); err != nil {
			return err
		}
	}
	d.mu.Lock()
	d.kickLocked()
	d.mu.Unlock()
	return nil
}

// Report uses CaptureFailed only for startup. Failed while live or stopping is
// a dead capture, just like Finished, and goes through CaptureEnded and the
// configured ResumeOrClose policy. Its exact words are kept in either case.
// Started's words aren't: they describe the capture, not how it went.
func (d *SessionDriver) Report(t SessionToken, event Event, words string) error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	if !d.owns(t) || !d.captureSent || d.preflight {
		d.mu.Unlock()
		return nil
	}
	c := d.core.Control.Capture
	ok := false
	terminal := false
	switch event {
	case Started:
		_, ok = d.core.CaptureStarted(t.ID)
		if ok && d.disk != nil {
			d.disk.started()
		}
		// The edge says what it started, such as "1920 by 1080, with the
		// microphone". That isn't how the recording went, so the end words
		// don't keep it. A replacement's start is told by its gap, "Capture
		// restarted with a gap of …".
		words = ""
	case Finished, Failed:
		terminal = true
		if c.Mode == session.StartMode {
			if words == "" {
				words = "Capture ended before startup completed."
			}
			ok = d.core.CaptureFailed(t.ID, t.ID)
		} else {
			ok = d.core.CaptureEnded(t.ID)
		}
	}
	if !ok {
		d.mu.Unlock()
		return nil
	}
	if terminal {
		d.captureReady, d.captureSent = false, false
		d.draining = t
	}
	d.addReason(t.ID, words)
	err := d.save()
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if terminal {
		return d.replaceCapture(t)
	}
	return d.dispatchCapture()
}

// Capture's terminal reply seals new input, but an accepted piece can still
// hold this handle. Drain it without the control lock or the finishing worker.
// Stop remains a saved core latch throughout the drain and the fresh disk read.
func (d *SessionDriver) replaceCapture(old SessionToken) error {
	d.mu.Lock()
	h, guard := d.handles[d.kept.Directories[old.ID]], d.disk
	retry := d.core.Records[old.ID-1].Phase == session.Retry
	d.mu.Unlock()
	h.mu.Lock()
	err := d.failed()
	if retry && err == nil {
		err = d.piecesError(h, h.caller.CaptureEnded())
	}
	if retry && err == nil {
		err = d.piecesError(h, h.caller.Run(d.opts.Folder()))
	}
	s := h.caller.Snapshot()
	h.mu.Unlock()
	if d.failed() != nil {
		return d.failed()
	}
	d.mu.Lock()
	if s.StopReason != "" || err != nil {
		d.addReason(old.ID, join(s.StopReason, s.Detail))
		if err != nil {
			d.addReason(old.ID, err.Error())
		}
		d.core.Stop(old.ID, old.ID)
	}
	r := d.core.Records[old.ID-1]
	check := r.Phase == session.Retry && !r.Stopped && r.Retries < sessionRetries
	d.mu.Unlock()
	if check {
		decision, ran := guard.resume()
		d.mu.Lock()
		if ran && !decision.Allowed {
			d.addReason(old.ID, diskStopReason)
			d.core.Stop(old.ID, old.ID)
		}
		d.mu.Unlock()
	}
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	r = d.core.Records[old.ID-1]
	if r.Phase == session.Retry {
		if !r.Stopped && r.Retries == sessionRetries {
			d.addReason(old.ID, "Recording ended after 3 capture restarts.")
		}
		if !d.core.ResumeOrClose(old.ID) {
			d.mu.Unlock()
			return d.fail(errors.New("the session core refused capture resumption"))
		}
	}
	d.draining = SessionToken{}
	capture := d.core.Control.Capture
	if capture.ID == 0 {
		d.endDisk()
		// Report already saved permanent finality. Only the retry transition
		// or a fault discovered during the drain adds another durable change.
		if retry || s.StopReason != "" || err != nil {
			err = d.save()
		}
		d.mu.Unlock()
		if err != nil {
			return err
		}
		return d.captureClosed(old.ID)
	}
	t := d.token(capture)
	intent := CaptureIntent{Token: t, RequestedAt: d.opts.Now(), Selection: d.kept.Selections[t.ID], TargetKnown: true}
	d.kept.CaptureIntents[t.ID] = intent
	d.preflight, d.preflightSent = d.opts.Preflight != nil, false
	d.captureReady, d.captureSent, d.stopSent = false, false, false
	err = d.save()
	d.mu.Unlock()
	if err != nil {
		return err
	}
	return d.startReplacement(h, intent)
}

// The counted session intent is durable before either pieces boundary or edge
// dispatch. A cut here consumes the attempt even if it never produces media.
func (d *SessionDriver) startReplacement(h *sessionPieces, intent CaptureIntent) error {
	t := intent.Token
	var err error
	h.mu.Lock()
	if d.failed() == nil {
		err = d.piecesError(h, h.caller.BeginCaptureAt(t.Attempt, intent.RequestedAt))
		if err == nil {
			err = d.piecesError(h, h.caller.CarryOn())
		}
	}
	h.mu.Unlock()
	if d.failed() != nil {
		return d.failed()
	}
	if err != nil {
		return d.failPreparation(t, err.Error())
	}
	d.mu.Lock()
	if d.owns(t) {
		d.captureReady = true
	}
	d.mu.Unlock()
	return d.dispatchCapture()
}

// A dead preparation cannot answer Stop. Close it immediately through the
// core's startup failure transition, even when the disk query was cancelled.
func (d *SessionDriver) failPreparation(t SessionToken, reason string) error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	if !d.owns(t) || d.core.Control.Capture.Mode != session.StartMode {
		d.mu.Unlock()
		return nil
	}
	d.addReason(t.ID, reason)
	d.core.CaptureFailed(t.ID, t.ID)
	d.captureReady, d.captureSent, d.preflight = false, false, false
	d.endDisk()
	err := d.save()
	d.mu.Unlock()
	if err != nil {
		return err
	}
	return d.captureClosed(t.ID)
}

func (d *SessionDriver) captureClosed(id int) error {
	d.mu.Lock()
	closed := d.core.Control.Capture.ID == 0 && d.draining.ID == 0 && d.recovering == 0
	d.mu.Unlock()
	if !closed {
		return nil
	}
	if d.integrated {
		if err := d.display(SessionNotice{ID: id, Kind: "capture-ended"}); err != nil {
			return err
		}
	}
	d.mu.Lock()
	d.kickLocked()
	d.mu.Unlock()
	return nil
}

// Segment holds only this recording's media lock. Stop can be saved and sent
// during its disk work. A terminal report is saved first; finishing waits for
// any already accepted segment before making pieces final.
func (d *SessionDriver) Segment(t SessionToken, opening bool, data []byte) error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	if !d.owns(t) || !d.captureSent {
		d.mu.Unlock()
		return nil
	}
	h := d.handles[d.kept.Directories[t.ID]]
	guard := d.disk
	d.mu.Unlock()
	h.mu.Lock()
	d.mu.Lock()
	owned := d.owns(t) && d.captureSent
	d.mu.Unlock()
	if !owned || d.failed() != nil {
		h.mu.Unlock()
		return d.failed()
	}
	var err error
	gap := ""
	if opening {
		if int64(len(data)) > diskPieceBytes {
			err = errors.New("the opening exceeds the 64 MB complete-piece limit")
		} else {
			err = h.caller.PutOpening(data)
			if err == nil {
				gap = captureGaps(h.caller.Snapshot())
			}
		}
	} else {
		err = completePieceSize(h.caller, len(data))
		if err == nil {
			err = h.caller.PutPiece(data)
		}
	}
	err = d.piecesError(h, err)
	h.mu.Unlock()
	if d.failed() != nil {
		return err
	}
	if gap != "" && err == nil {
		if err := d.display(SessionNotice{ID: t.ID, Kind: "gap", Text: gap}); err != nil {
			return err
		}
	}
	if err != nil {
		reason := err.Error()
		if d.integrated {
			reason = "Recording stopped, because a piece couldn't be written: " + reason
		}
		err = errors.Join(err, d.stop(t.ID, reason, false, t))
	}
	if !opening && guard != nil && d.failed() == nil {
		d.mu.Lock()
		final := d.owns(t) && d.core.Records[t.ID-1].Stopped
		d.mu.Unlock()
		if decision, ran := guard.piece(final); ran && decision.EmitsStop {
			err = errors.Join(err, d.stop(t.ID, diskStopReason, false, t))
		}
	}
	return err
}

func completePieceSize(c *spool.PiecesCaller, size int) error {
	if int64(size) > diskPieceBytes {
		return errors.New("the piece exceeds the 64 MB complete-piece limit")
	}
	opening, err := c.OpeningSize()
	if err != nil {
		return err
	}
	if int64(opening) > diskPieceBytes-int64(size) {
		return errors.New("the piece with its opening exceeds the 64 MB complete-piece limit")
	}
	return nil
}

// Called under the control lock only at permanent capture closure.
func (d *SessionDriver) endDisk() {
	if d.disk != nil {
		d.disk.end()
		d.disk = nil
	}
}

func (d *SessionDriver) addReason(id int, words string) {
	if words != "" {
		d.kept.Reasons[id] = join(d.kept.Reasons[id], words)
	}
}

// configure keeps capture preparation in the accepted request. A fallback is
// not a session restart, and a latched Stop makes a fallback ineligible.
func (d *SessionDriver) configure(t SessionToken, c Config, context string, again bool) error {
	d.mu.Lock()
	if err := d.failed(); err != nil {
		d.mu.Unlock()
		return err
	}
	if !d.owns(t) {
		d.mu.Unlock()
		return nil
	}
	if again && d.core.Control.Capture.Mode != session.StartMode {
		d.mu.Unlock()
		return nil
	}
	if again {
		// Keep the preparation's explanation even when Stop or the fresh
		// disk reading prevents its proposed fallback from being dispatched.
		d.kept.Contexts[t.ID] = context
	}
	if again && d.core.Records[t.ID-1].Stopped {
		d.mu.Unlock()
		if err := d.failPreparation(t, ""); err != nil {
			return err
		}
		return errDiskCaptureClosed
	}
	if again {
		guard := d.disk
		// The preparation reported its own end. No Stop reply can follow
		// while its continuation reading is outstanding.
		d.captureSent, d.captureReady = false, false
		d.mu.Unlock()
		decision, ran := guard.resume()
		if ran && !decision.Allowed {
			if err := d.failPreparation(t, diskStopReason); err != nil {
				return err
			}
			return errDiskCaptureClosed
		}
		d.mu.Lock()
		if err := d.failed(); err != nil {
			d.mu.Unlock()
			return err
		}
		if !ran || !d.owns(t) || d.core.Control.Capture.Mode != session.StartMode {
			d.mu.Unlock()
			return errDiskCaptureClosed
		}
		if d.core.Records[t.ID-1].Stopped {
			d.mu.Unlock()
			if err := d.failPreparation(t, ""); err != nil {
				return err
			}
			return errDiskCaptureClosed
		}
	}
	d.kept.Selections[t.ID], d.kept.Contexts[t.ID] = c, context
	intent := d.kept.CaptureIntents[t.ID]
	intent.Selection = c
	d.kept.CaptureIntents[t.ID] = intent
	err := d.save()
	if err == nil && again {
		d.captureReady = true
	}
	d.mu.Unlock()
	if err == nil && again {
		return d.dispatchCapture()
	}
	return err
}
