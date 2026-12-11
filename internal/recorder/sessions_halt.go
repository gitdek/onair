package recorder

import (
	"context"
	"errors"

	"github.com/gitdek/onair/core/session/session"
)

// App observes the latch independently of the finishing worker and media
// callbacks. Notification never calls App while a driver lock is held.
func (d *SessionDriver) watchHalt(notify func()) {
	d.faultMu.Lock()
	defer d.faultMu.Unlock()
	d.onHalt = notify
	if d.halt != nil {
		d.notifyHalt()
	}
}

// The fault lock is held. The first fault, or a later observer of that fault,
// schedules one notification; it cannot clear the latch or resume dispatch.
func (d *SessionDriver) notifyHalt() {
	if d.onHalt != nil {
		notify := d.onHalt
		d.onHalt = nil
		done := make(chan struct{})
		d.haltDone = done
		go func() {
			defer close(done)
			notify()
		}()
	}
}

// A caller draining this App before opening a fresh one also drains its fault
// response, so an old emergency save cannot race the new launch's ledger.
func (d *SessionDriver) waitHalt(ctx context.Context) error {
	d.faultMu.Lock()
	err, done := d.halt, d.haltDone
	d.faultMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

// stopHalted saves only the person's Stop, against the actual last valid
// record. A failed save may have renamed its record before reporting failure;
// neither d.kept nor d.core can tell which acknowledgements reached disk.
// Serialize with whole-record saves, without waiting for media or finishing.
func (d *SessionDriver) stopHalted() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failed() == nil {
		return errors.New("the session driver has not halted")
	}
	saved := &SessionDriver{root: d.root, core: session.New(sessionCapacity, sessionRetries)}
	if err := saved.readSession(); err != nil {
		return err
	}
	if saved.kept.Records == nil {
		return errors.New("the saved session record is missing")
	}
	if _, ok := saved.core.Stop(0, 0); !ok {
		return errors.New("the session core refused the saved Stop")
	}
	changed := false
	for id, r := range saved.kept.Records {
		stopped := saved.core.Records[id-1]
		if r != stopped {
			saved.kept.Records[id] = stopped
			changed = true
		}
	}
	if !changed {
		return syncSessionDir(d.root)
	}
	return writeSessionRecord(d.root, saved.kept, func(string) error { return nil })
}
