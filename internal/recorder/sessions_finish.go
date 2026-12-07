package recorder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/spool"
)

// kickLocked starts at most one finishing worker. The session core alone
// chooses its FIFO head; the caller's jobs are later retries and maintenance,
// never a second queue of accepted sessions.
func (d *SessionDriver) kickLocked() {
	if d.working || d.failed() != nil {
		return
	}
	d.working, d.done = true, make(chan struct{})
	go d.work()
}

func (d *SessionDriver) work() {
	d.mu.Lock()
	defer func() {
		d.working = false
		close(d.done)
		d.mu.Unlock()
	}()
	for d.failed() == nil {
		if len(d.opening) != 0 {
			h := d.opening[0]
			d.opening = d.opening[1:]
			d.mu.Unlock()
			err := d.openPieces(h)
			d.mu.Lock()
			if err != nil {
				d.fail(err)
			}
			continue
		}
		id := 0
		for i, r := range d.core.Records {
			if r.Phase == session.EndedPhase && d.core.RequestEndNotice(i+1) {
				id = i + 1
				break
			}
		}
		if id != 0 {
			if err := d.save(); err != nil {
				return
			}
			n := copySessionNotice(d.kept.Ends[id])
			d.mu.Unlock()
			err := d.display(n)
			d.mu.Lock()
			if err != nil {
				return
			}
			if !d.core.MenuSaid(id) {
				d.fail(errors.New("the session core refused end acknowledgement"))
				return
			}
			if err := d.save(); err != nil {
				return
			}
			delete(d.kept.Directories, id)
			delete(d.kept.Selections, id)
			delete(d.kept.Reasons, id)
			delete(d.kept.Ends, id)
			delete(d.kept.Creating, id)
			continue
		}
		if d.core.RequestFinish() {
			id = d.core.Control.Finishing
			h := d.handles[d.kept.Directories[id]]
			cause, reason := d.core.Records[id-1].Cause, d.kept.Reasons[id]
			if err := d.save(); err != nil {
				return
			}
			d.mu.Unlock()
			n, err := d.finish(h, cause, reason)
			d.mu.Lock()
			if err != nil {
				d.fail(err)
				return
			}
			if !d.core.FinishReported(id, n.Result) {
				d.fail(errors.New("the session core refused the finishing result"))
				return
			}
			d.kept.Ends[id] = n
			if err := d.save(); err != nil {
				return
			}
			continue
		}
		if len(d.jobs) != 0 {
			job := d.jobs[0]
			d.jobs, d.jobDir = d.jobs[1:], job.h.dir
			d.mu.Unlock()
			err := d.runJob(job)
			d.mu.Lock()
			d.jobDir = ""
			if err != nil {
				d.fail(err)
				return
			}
			continue
		}
		if len(d.legacy) != 0 {
			dir := d.legacy[0]
			d.legacy = d.legacy[1:]
			d.mu.Unlock()
			if d.opts.Legacy != nil {
				d.effect("legacy", func() error { return d.opts.Legacy(dir) })
			}
			d.mu.Lock()
			continue
		}
		if d.quitting && !d.quitSent && d.drained() {
			d.quitSent = true
			d.mu.Unlock()
			d.effect("quit", func() error {
				if d.opts.Quit != nil {
					d.opts.Quit()
				}
				return nil
			})
			d.mu.Lock()
		}
		return
	}
}

func (d *SessionDriver) drained() bool {
	for _, r := range d.core.Records {
		if r.Phase != session.Absent {
			return false
		}
	}
	return true
}

func (d *SessionDriver) finish(h *sessionPieces, cause int, reason string) (SessionNotice, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := d.failed(); err != nil {
		return SessionNotice{}, err
	}
	if err := h.caller.FinishCapture(); err != nil {
		return SessionNotice{}, d.fail(err)
	}
	if err := d.at("before-finish"); err != nil {
		return SessionNotice{}, err
	}
	run := func() error { return h.caller.Run(d.opts.Folder()) }
	var err error
	if d.opts.Finish != nil {
		err = d.opts.Finish(h.id, run)
	} else {
		err = run()
	}
	err = d.piecesError(h, err)
	if cut := d.failed(); cut != nil {
		return SessionNotice{}, cut
	}
	if cut := d.at("after-finish"); cut != nil {
		return SessionNotice{}, cut
	}
	s := h.caller.Snapshot()
	d.mu.Lock()
	h.delivered = s.Core.Meta.HandedOver
	d.mu.Unlock()
	return sessionWords(h.id, h.dir, s, cause, reason, err)
}

// sessionWords runs only when the pieces operation settles. Once saved, these
// words are replayed verbatim; a retry cannot revise an acknowledged end.
func sessionWords(id int, dir string, s spool.PiecesSnapshot, cause int, reason string, runErr error) (SessionNotice, error) {
	n := SessionNotice{ID: id, Kind: "end", Path: dir}
	detail := join(reason, s.Detail)
	if runErr != nil {
		detail = join(detail, runErr.Error())
	}
	if s.Core.Meta.Phase == "Empty" {
		n.Result = session.Result{Outcome: session.Kept, Code: session.NothingRecordedCode, Why: cause, Empty: true}
		closure := "capture could not start."
		switch cause {
		case session.StopCause:
			closure = "capture was stopped."
		case session.RetryLimitCause:
			closure = "capture ended unexpectedly; this driver does not restart it."
		}
		n.Text = join("Nothing was recorded: "+closure, detail)
		return n, nil
	}
	var gaps []string
	total := 0
	for i, p := range s.Core.Pieces {
		if p.Omitted {
			if n.Gaps == nil {
				n.Gaps = make(map[int]int)
			}
			n.Gaps[i+1] = p.Gap
			gaps = append(gaps, fmt.Sprintf("Piece %d was omitted: a gap of %s (%d ms).", i+1, time.Duration(p.Gap)*time.Millisecond, p.Gap))
		} else if p.Known {
			total += p.Duration
		}
	}
	n.Result = session.Result{Outcome: session.Kept, Code: session.Failure, Why: id}
	if id <= 0 {
		n.Result.Why = 1
	}
	if s.Core.Meta.HandedOver {
		var origin struct {
			Folder string `json:"folder"`
		}
		b, err := os.ReadFile(filepath.Join(dir, "handover.json"))
		if err != nil {
			return n, err
		}
		if err := json.Unmarshal(b, &origin); err != nil {
			return n, err
		}
		if origin.Folder == "" {
			return n, errors.New("delivered recording has no saved destination")
		}
		n.Result.Outcome = session.Handed
		n.Path = filepath.Join(origin.Folder, s.JoinedName)
		n.Text = fmt.Sprintf("Recording handed over to %s; saved %s.", n.Path, time.Duration(total)*time.Millisecond)
		if detail == "" && len(gaps) == 0 {
			n.Result.Code, n.Result.Why = session.NoErrorCode, 0
		}
	} else {
		if detail == "" {
			detail = "The join or hand-over did not complete."
		}
		n.Text = fmt.Sprintf("The recording is kept in %s.", dir)
	}
	n.Text = join(n.Text, detail, join(gaps...))
	return n, nil
}

// Retry is an explicit trigger on an existing pieces handle. It neither loads
// that handle again nor invents another session record for its recording.
func (d *SessionDriver) Retry(dir string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.failed(); err != nil {
		return err
	}
	h := d.handles[filepath.Clean(dir)]
	if h == nil {
		return errors.New("no session pieces handle for that directory")
	}
	for _, active := range d.kept.Directories {
		if active == h.dir {
			return errors.New("the recording still has an unacknowledged session")
		}
	}
	d.queueJob(sessionJob{h: h, retry: true})
	d.kickLocked()
	return nil
}

// Maintain visits only delivered recordings, including ones found at launch
// after their session metadata was released. It does not recover or retry.
func (d *SessionDriver) Maintain() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.failed(); err != nil {
		return err
	}
	for _, h := range d.handles {
		if h.delivered {
			d.queueJob(sessionJob{h: h})
		}
	}
	d.kickLocked()
	return nil
}

func (d *SessionDriver) queueJob(job sessionJob) {
	if d.jobDir == job.h.dir {
		return
	}
	for i, pending := range d.jobs {
		if pending.h == job.h {
			d.jobs[i].retry = pending.retry || job.retry
			return
		}
	}
	d.jobs = append(d.jobs, job)
}

func (d *SessionDriver) runJob(job sessionJob) error {
	h := job.h
	h.mu.Lock()
	before := h.caller.Snapshot()
	if job.retry && (before.Core.Meta.Phase == "JoinFailed" || before.Core.Meta.Phase == "HandoverFailed") {
		if err := h.caller.AskRetry(); err != nil {
			h.mu.Unlock()
			return d.fail(err)
		}
	}
	err := d.piecesError(h, h.caller.Run(d.opts.Folder()))
	if cut := d.failed(); cut != nil {
		h.mu.Unlock()
		return cut
	}
	after := h.caller.Snapshot()
	d.mu.Lock()
	h.delivered = after.Core.Meta.HandedOver
	d.mu.Unlock()
	var n SessionNotice
	if !before.Core.Meta.HandedOver && after.Core.Meta.HandedOver {
		n, err = sessionWords(h.id, h.dir, after, session.RetryLimitCause, "", err)
		if err != nil {
			h.mu.Unlock()
			return err
		}
		n.Kind = "hand-over"
	}
	h.mu.Unlock()
	if n.Kind != "" {
		return d.display(n)
	}
	// Ordinary retry/retention errors stay dormant in pieces/delivery. The
	// next explicit trigger may try again, without a background error loop.
	return nil
}
