package recorder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gitdek/onair/core/pieces/pieces"
	"github.com/gitdek/onair/core/session/session"
	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/spool"
)

// This is a read-only envelope check before LoadPieces (which reconciles and
// writes). It makes unreadable records anywhere in the launch withhold every
// effect, including saves of otherwise readable records. Decisions stay in the
// cores; these checks only guard their restoration bounds and disk names.
type sessionPieceRecord struct {
	Version      int                        `json:"version"`
	Core         pieces.Recording           `json:"core"`
	JoinedName   string                     `json:"joinedName"`
	Detail       string                     `json:"detail,omitempty"`
	StopReason   string                     `json:"stopReason,omitempty"`
	Stopped      bool                       `json:"stopped,omitempty"`
	Captures     []spool.CaptureRecord      `json:"captures"`
	Closures     map[int]spool.PieceClosure `json:"closures"`
	LastClosedAt time.Time                  `json:"lastClosedAt"`
	Pending      json.RawMessage            `json:"pending,omitempty"`
}

func (d *SessionDriver) restore() error {
	if d.root == "" {
		return errors.New("sessions need a spool directory")
	}
	root, err := filepath.Abs(d.root)
	if err != nil {
		return err
	}
	d.root = root
	if err := d.readSession(); err != nil {
		return err
	}
	if d.kept.Directories == nil {
		d.kept.Directories = make(map[int]string)
	}
	if d.kept.Selections == nil {
		d.kept.Selections = make(map[int]Config)
	}
	if d.kept.Reasons == nil {
		d.kept.Reasons = make(map[int]string)
	}
	if d.kept.Ends == nil {
		d.kept.Ends = make(map[int]SessionNotice)
	}
	if d.kept.Creating == nil {
		d.kept.Creating = make(map[int]bool)
	}
	if d.kept.Contexts == nil {
		d.kept.Contexts = make(map[int]string)
	}
	if d.kept.Imports == nil {
		d.kept.Imports = make(map[int]string)
	}
	if d.kept.CaptureIntents == nil {
		d.kept.CaptureIntents = make(map[int]CaptureIntent)
	}
	if d.kept.Version == 1 {
		for id := range d.kept.Records {
			d.kept.CaptureIntents[id] = CaptureIntent{Token: SessionToken{ID: id, Attempt: 1}, Selection: d.kept.Selections[id]}
		}
		d.kept.Version = 2
	}
	var adopting []*sessionPieces
	dirs := make(map[string]int)
	for id, dir := range d.kept.Directories {
		dirs[dir] = id
	}
	entries, err := os.ReadDir(d.root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			dir := filepath.Join(d.root, entry.Name())
			if _, known := dirs[dir]; !known {
				dirs[dir] = 0
			}
		}
	}
	paths := make([]string, 0, len(dirs))
	for dir := range dirs {
		paths = append(paths, dir)
	}
	sort.Strings(paths)
	for _, dir := range paths {
		id := dirs[dir]
		if err := d.confined(dir); err != nil {
			return err
		}
		b, exists, err := readSessionFile(filepath.Join(dir, "pieces.json"))
		if err != nil {
			return err
		}
		if _, _, err := readSessionFile(filepath.Join(dir, "handover.json")); err != nil {
			return err
		}
		hand, hasHand, err := delivery.Load(dir)
		if err != nil {
			return err
		}
		if !exists {
			if id == 0 {
				if !d.integrated {
					d.legacy = append(d.legacy, dir)
				} else {
					h, err := d.legacyRecording(dir, hand, hasHand)
					if err != nil {
						return err
					}
					if h != nil {
						if h.handoverOnly {
							h.id = -len(d.handles) - 1
							d.handles[dir] = h
							d.jobs = append(d.jobs, sessionJob{h: h})
						} else {
							if !validSessionJoinedName(h.name) {
								return fmt.Errorf("%s has an invalid import destination", dir)
							}
							adopting = append(adopting, h)
						}
					}
				}
				continue
			}
			if name := d.kept.Imports[id]; name != "" {
				h := &sessionPieces{id: id, dir: dir, name: name, importing: true}
				d.handles[dir] = h
				d.opening = append(d.opening, h)
				continue
			}
			if !d.kept.Creating[id] || hasHand {
				return fmt.Errorf("the pieces record for session %d is missing", id)
			}
			if err := emptySessionCreation(dir); err != nil {
				return err
			}
			h := &sessionPieces{id: id, dir: dir, name: filepath.Base(dir) + " On Air.mp4", creating: true}
			d.handles[dir] = h
			d.opening = append(d.opening, h)
			continue
		}
		var k sessionPieceRecord
		if err := json.Unmarshal(b, &k); err != nil {
			return fmt.Errorf("%s isn't a pieces record On Air can read: %w", dir, err)
		}
		if spool.ValidatePiecesRecord(b, dir) != nil || id != 0 && k.Core.ID != strconv.Itoa(id) || hasHand && hand.File() != k.JoinedName {
			return fmt.Errorf("%s isn't a pieces record On Air can read", dir)
		}
		if id != 0 && k.Version == 2 {
			intent := d.kept.CaptureIntents[id]
			for _, capture := range k.Captures {
				if capture.Attempt > intent.Token.Attempt || !capture.RequestedAt.IsZero() && (!intent.TargetKnown || capture.Attempt == intent.Token.Attempt && !capture.RequestedAt.Equal(intent.RequestedAt)) {
					return fmt.Errorf("%s doesn't match its session capture intent", dir)
				}
			}
		}
		if name := d.kept.Imports[id]; name != "" && name != k.JoinedName {
			return fmt.Errorf("%s doesn't match its saved import destination", dir)
		}
		owner := id
		if owner == 0 {
			owner, _ = strconv.Atoi(k.Core.ID)
			if owner < 0 || owner > sessionCapacity {
				owner = 0
			}
		}
		h := &sessionPieces{id: owner, dir: dir, name: k.JoinedName, delivered: k.Core.Meta.HandedOver || hasHand && hand.Delivered(), importing: d.kept.Imports[id] != "", phase: k.Core.Meta.Phase, retryable: k.Stopped || k.Core.Meta.Phase == "JoinFailed" || k.Core.Meta.Phase == "HandoverFailed"}
		d.handles[dir] = h
		d.opening = append(d.opening, h)
		if id == 0 {
			// Acknowledgement releases session metadata, not the recording's
			// pieces handle. Launch is one retry/retention trigger for it.
			d.jobs = append(d.jobs, sessionJob{h: h})
		} else if n, ok := d.kept.Ends[id]; ok && n.Result.Outcome == session.Kept && !n.Result.Empty {
			// Keep this launch's retry behind replay and durable acknowledgement
			// of the saved end. Ends first produced during recovery must wait
			// for another retry trigger if their finishing fails.
			d.jobs = append(d.jobs, sessionJob{h: h})
		}
	}
	if d.integrated {
		for id, r := range d.kept.Records {
			if session.IsRunning(r) {
				d.addReason(id, "Recovered a recording that was cut short.")
			}
		}
	}
	// All envelopes have passed the read-only check. Migrate the old zero
	// policy, but explicitly stop interrupted sessions before ResumeOrClose.
	d.kept.RetryLimit = sessionRetries
	d.core.Control.Online = false
	d.core.Launch()
	d.kept.Launch++
	if err := os.MkdirAll(d.root, 0o700); err != nil {
		return err
	}
	if err := d.save(); err != nil {
		return err
	}
	for i, r := range d.core.Records {
		if r.Phase == session.Retry {
			d.core.Stop(i+1, 0)
			if err := d.save(); err != nil {
				return err
			}
			if !d.core.ResumeOrClose(i + 1) {
				return errors.New("the session core refused launch closure")
			}
			if err := d.save(); err != nil {
				return err
			}
		}
	}
	for _, h := range adopting {
		if err := d.acceptImport(h); err != nil {
			return err
		}
	}
	if len(adopting) != 0 {
		return d.save()
	}
	return nil
}

func validSessionJoinedName(name string) bool {
	lower := strings.ToLower(name)
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") || lower == "init.mp4" || strings.HasPrefix(lower, "piece-") {
		return false
	}
	for _, reserved := range []string{"pieces.json", "handover.json", "done"} {
		if strings.EqualFold(name, reserved) {
			return false
		}
	}
	return true
}

func emptySessionCreation(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != ".pieces.json.part" || !entry.Type().IsRegular() {
			return fmt.Errorf("unfinished creation in %s has unexpected files", dir)
		}
	}
	return nil
}

func (d *SessionDriver) piecesOptions(h *sessionPieces) spool.PiecesOptions {
	var opts spool.PiecesOptions
	if d.opts.Pieces != nil {
		opts = d.opts.Pieces(h.id, h.dir)
	}
	if opts.Now == nil {
		opts.Now = d.opts.Now
	}
	boundary := opts.Boundary
	opts.Boundary = func(point string) error {
		if err := d.at(fmt.Sprintf("pieces/%d/%s", h.id, point)); err != nil {
			return err
		}
		if boundary != nil {
			if err := boundary(point); err != nil {
				return d.fail(err)
			}
		}
		if point == "before-handover" && d.progress != nil {
			// Delivery reports any failure to create the default folder.
			_ = d.progress(h.id, h.name)
		}
		if point == "before-save" {
			h.saving = true
		} else if point == "after-save" {
			h.saving = false
		}
		return nil
	}
	return opts
}

// A real pieces save failure has no after-save boundary. Ordinary media errors
// have a completed error save and belong to the recording, not the driver.
func (d *SessionDriver) piecesError(h *sessionPieces, err error) error {
	if cut := d.failed(); cut != nil {
		return cut
	}
	if err != nil && h.saving {
		return d.fail(err)
	}
	return err
}

func (d *SessionDriver) createPieces(h *sessionPieces) error {
	if err := d.failed(); err != nil {
		return err
	}
	if err := d.confined(h.dir); err != nil {
		return err
	}
	if err := emptySessionCreation(h.dir); err != nil {
		return err
	}
	if err := os.Mkdir(h.dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := syncSessionDir(d.root); err != nil {
		return err
	}
	c, err := spool.Open(h.dir).StartPieces(strconv.Itoa(h.id), h.name, d.piecesOptions(h))
	if err != nil {
		return err
	}
	h.caller, h.creating = c, false
	d.mu.Lock()
	intent := d.kept.CaptureIntents[h.id]
	d.mu.Unlock()
	if intent.TargetKnown {
		return c.BeginCaptureAt(intent.Token.Attempt, intent.RequestedAt)
	}
	return nil
}

// The launch worker alone calls LoadPieces, once per handle. Later Retry and
// Maintain reuse it, so they cannot consume recovery twice or reset its limit.
func (d *SessionDriver) openPieces(h *sessionPieces) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := d.failed(); err != nil {
		return err
	}
	if h.importing {
		c, err := spool.Open(h.dir).ImportPieces(strconv.Itoa(h.id), h.name, d.piecesOptions(h))
		if err != nil {
			return d.fail(err)
		}
		h.caller = c
	} else if h.creating {
		if err := d.createPieces(h); err != nil {
			return d.fail(err)
		}
	} else {
		c, err := spool.Open(h.dir).LoadPieces(d.piecesOptions(h))
		if err != nil {
			return d.fail(err)
		}
		h.caller = c
	}
	if d.integrated {
		if err := h.caller.DiscardRemnants(); err != nil {
			return d.fail(err)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if h.importing {
		delete(d.kept.Imports, h.id)
		h.importing = false
		return d.save()
	}
	if d.kept.Creating[h.id] {
		delete(d.kept.Creating, h.id)
		return d.save()
	}
	return nil
}
