package recorder

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/spool"
)

// Saved format and publication evidence, rather than directory names, decide
// migration. Old joined recordings keep delivery's record and never gain a
// pieces record: their pieces were not enrolled in the retention policy.
func (d *SessionDriver) legacyRecording(dir string, hand *delivery.Delivery, hasHand bool) (*sessionPieces, error) {
	r := spool.Open(dir)
	_, done := r.Done()
	if !hasHand && done {
		return nil, nil
	}
	if hasHand {
		info, err := os.Lstat(hand.Spool())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if done || hand.Delivered() || err == nil && info.Mode().IsRegular() {
			return &sessionPieces{dir: dir, name: hand.File(), handoverOnly: true, delivered: hand.Delivered(), retryable: !hand.Delivered()}, nil
		}
	}
	info, err := os.Lstat(filepath.Join(dir, "init.mp4"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	name := filepath.Base(dir) + " On Air (recovered).mp4"
	if hasHand {
		name = hand.File()
	}
	return &sessionPieces{dir: dir, name: name, importing: true}, nil
}

// The outer intent precedes every import save and effect. It survives until
// the whole old inventory has passed the pieces transitions and become final.
func (d *SessionDriver) acceptImport(h *sessionPieces) error {
	id := d.kept.NextID
	if id > sessionCapacity || !d.core.Start(id) {
		return errors.New("the session core could not accept a legacy recording")
	}
	if !d.core.CaptureFailed(id, id) {
		return errors.New("the session core could not close legacy capture")
	}
	d.kept.NextID++
	d.kept.Directories[id], d.kept.Selections[id] = h.dir, Config{}
	d.kept.CaptureIntents[id] = CaptureIntent{Token: SessionToken{ID: id, Attempt: 1}}
	d.kept.Imports[id] = h.name
	d.addReason(id, "Recovered a recording that was cut short.")
	h.id = id
	d.handles[h.dir] = h
	d.opening = append(d.opening, h)
	return nil
}

func (d *SessionDriver) runOldHandover(h *sessionPieces) error {
	hand, ok, err := delivery.Load(h.dir)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the legacy hand-over record is missing")
	}
	folder := d.opts.Folder()
	if !hand.Delivered() && d.progress != nil {
		_ = d.progress(h.id, h.name)
	}
	var report delivery.Report
	if err := d.effect("legacy-handover", func() error {
		report = hand.Run(folder, d.opts.Now)
		return nil
	}); err != nil {
		return err
	}
	d.mu.Lock()
	h.delivered, h.retryable = report.Delivered, !report.Delivered
	d.mu.Unlock()
	if text := word(report, folder); text != "" {
		return d.display(SessionNotice{ID: h.id, Kind: "hand-over", Path: report.Path, Text: text})
	}
	return nil
}
