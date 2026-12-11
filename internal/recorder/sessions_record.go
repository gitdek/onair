package recorder

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/gitdek/onair/core/session/session"
)

type sessionRecord struct {
	Version        int                    `json:"version"`
	Capacity       int                    `json:"capacity"`
	RetryLimit     int                    `json:"retryLimit"`
	NextID         int                    `json:"nextID"`
	Launch         uint64                 `json:"launch"`
	Records        map[int]session.Record `json:"records"`
	Queue          []int                  `json:"queue"`
	Directories    map[int]string         `json:"directories"`
	Selections     map[int]Config         `json:"selections"`
	Reasons        map[int]string         `json:"reasons"`
	Ends           map[int]SessionNotice  `json:"ends"`
	Contexts       map[int]string         `json:"contexts,omitempty"`
	Imports        map[int]string         `json:"imports,omitempty"`
	Creating       map[int]bool           `json:"creating,omitempty"`
	CaptureIntents map[int]CaptureIntent  `json:"captureIntents"`
}

func (d *SessionDriver) readSession() error {
	path := filepath.Join(d.root, "session.json")
	b, exists, err := readSessionFile(path)
	if err != nil {
		return err
	}
	if !exists {
		d.kept = sessionRecord{Version: 2, Capacity: sessionCapacity, RetryLimit: sessionRetries, NextID: 1}
		return nil
	}
	// Only an absent file starts fresh. Every nonoptional field is written
	// even when empty; missing or null fields cannot stand for saved state.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return fmt.Errorf("%s isn't a session record On Air can read: %w", path, err)
	}
	for _, field := range []string{"version", "capacity", "retryLimit", "nextID", "launch", "records", "queue", "directories", "selections", "reasons", "ends"} {
		value, ok := fields[field]
		if !ok || string(value) == "null" {
			return fmt.Errorf("%s is an incomplete session record: %s is missing or null", path, field)
		}
	}
	var k sessionRecord
	if err := json.Unmarshal(b, &k); err != nil {
		return fmt.Errorf("%s isn't a session record On Air can read: %w", path, err)
	}
	d.kept = k
	if err := d.validateSession(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for id, r := range d.kept.Records {
		d.core.Records[id-1] = r
	}
	copy(d.core.Queue, d.kept.Queue)
	d.core.Control.Count = len(d.kept.Queue)
	return nil
}

func (d *SessionDriver) validateSession() error {
	k := &d.kept
	bad := errors.New("invalid session identity, records or FIFO")
	if (k.Version != 1 && k.Version != 2) || k.Capacity != sessionCapacity || (k.RetryLimit != 0 && k.RetryLimit != sessionRetries) || k.NextID < 1 || k.NextID > sessionCapacity+1 || k.Launch == ^uint64(0) || len(k.Queue) > sessionCapacity {
		return bad
	}
	queued := make(map[int]bool)
	for _, id := range k.Queue {
		if id < 1 || id >= k.NextID || queued[id] || k.Records[id].Phase != session.QueuedPhase {
			return bad
		}
		queued[id] = true
	}
	running := 0
	dirs := make(map[string]bool)
	for id, r := range k.Records {
		if id < 1 || id > sessionCapacity || id >= k.NextID || r.Retries < 0 || r.Retries > k.RetryLimit || k.Version == 1 && r.Retries != 0 {
			return bad
		}
		switch r.Phase {
		case session.Starting, session.Live, session.Retry:
			running++
			if running > 1 || r.Cause != 0 || r.Result != (session.Result{}) {
				return bad
			}
		case session.QueuedPhase:
			if !queued[id] || !sessionCause(r.Cause) || r.Stopped || r.Retries != 0 || r.Result != (session.Result{}) {
				return bad
			}
		case session.EndedPhase:
			n, ok := k.Ends[id]
			if !ok || !session.ValidResult(r.Result) || r.Cause != 0 || r.Stopped || r.Retries != 0 || n.ID != id || n.Kind != "end" || n.Result != r.Result || n.Text == "" || n.Path == "" {
				return bad
			}
			for number, gap := range n.Gaps {
				if number < 1 || gap <= 0 {
					return bad
				}
			}
		default:
			return bad
		}
		dir, ok := k.Directories[id]
		if !ok || dirs[dir] {
			return bad
		}
		if err := d.confined(dir); err != nil {
			return err
		}
		dirs[dir] = true
		if _, ok := k.Selections[id]; !ok {
			return bad
		}
	}
	if len(k.Directories) != len(k.Records) || len(k.Selections) != len(k.Records) {
		return bad
	}
	if k.Version == 2 {
		if k.CaptureIntents == nil || len(k.CaptureIntents) != len(k.Records) {
			return bad
		}
		for id, intent := range k.CaptureIntents {
			r := k.Records[id]
			if r.Phase == session.Absent || intent.Token.ID != id || intent.Token.Attempt < 1 || intent.Token.Attempt > k.RetryLimit+1 || intent.Token.Launch > k.Launch || intent.Selection != k.Selections[id] {
				return bad
			}
			if session.IsRunning(r) && intent.Token.Attempt != r.Retries+1 {
				return bad
			}
			if intent.TargetKnown {
				if intent.Token.Launch == 0 || intent.RequestedAt.IsZero() {
					return bad
				}
			} else if !intent.RequestedAt.IsZero() || intent.Token.Launch != 0 || intent.Token.Attempt != 1 {
				return bad
			}
		}
	}
	for id := range k.Reasons {
		if k.Records[id].Phase == session.Absent {
			return bad
		}
	}
	for id := range k.Ends {
		if k.Records[id].Phase != session.EndedPhase {
			return bad
		}
	}
	for id, name := range k.Imports {
		if k.Records[id].Phase == session.Absent || k.Records[id].Phase == session.EndedPhase || !validSessionJoinedName(name) {
			return bad
		}
	}
	for id := range k.Contexts {
		if k.Records[id].Phase == session.Absent {
			return bad
		}
	}
	for id, creating := range k.Creating {
		if !creating || k.Records[id].Phase == session.Absent || k.Records[id].Phase == session.EndedPhase {
			return bad
		}
	}
	return nil
}

func sessionCause(cause int) bool {
	return cause > 0 || cause == session.StopCause || cause == session.RetryLimitCause
}

// Only direct, nonsymlink children of this spool are recording directories.
// A missing child is allowed solely for the durable creation intent; restore
// checks that intent before creating anything.
func (d *SessionDriver) confined(dir string) error {
	if dir == "" || dir != filepath.Clean(dir) || filepath.Dir(dir) != d.root || filepath.Base(dir)[0] == '.' {
		return fmt.Errorf("recording directory %q is outside the spool", dir)
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("recording directory %q is not a directory in the spool", dir)
	}
	return nil
}

func readSessionFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular record", path)
	}
	b, err := os.ReadFile(path)
	return b, true, err
}

// Metadata is omitted from the acknowledgement's whole record, but remains
// in memory until that save succeeds. No crash can forget an unacknowledged end.
func sessionMetadata[T any](values map[int]T, records map[int]session.Record) map[int]T {
	out := make(map[int]T)
	for id, value := range values {
		if _, ok := records[id]; ok {
			out[id] = value
		}
	}
	return out
}

func (d *SessionDriver) save() (err error) {
	if err = d.failed(); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			d.fail(err)
		}
	}()
	if err = d.at("session/before-save"); err != nil {
		return err
	}
	k := d.kept
	k.Records = make(map[int]session.Record)
	// Identities at or beyond NextID have never been accepted. Keep the
	// record sparse without visiting the rest of the fixed core capacity.
	for i, r := range d.core.Records[:d.kept.NextID-1] {
		if r.Phase != session.Absent {
			k.Records[i+1] = r
		}
	}
	k.Queue = append([]int{}, d.core.Queue[:d.core.Control.Count]...)
	k.Directories = sessionMetadata(k.Directories, k.Records)
	k.Selections = sessionMetadata(k.Selections, k.Records)
	k.Reasons = sessionMetadata(k.Reasons, k.Records)
	k.Ends = sessionMetadata(k.Ends, k.Records)
	k.Creating = sessionMetadata(k.Creating, k.Records)
	k.Contexts = sessionMetadata(k.Contexts, k.Records)
	k.Imports = sessionMetadata(k.Imports, k.Records)
	k.CaptureIntents = sessionMetadata(k.CaptureIntents, k.Records)
	return writeSessionRecord(d.root, k, d.at)
}

// Both ordinary saves and the halted driver's Stop replace one whole record.
// The latter supplies no normal dispatch boundary and never saves d.core.
func writeSessionRecord(root string, k sessionRecord, at func(string) error) error {
	data, err := json.Marshal(k)
	if err != nil {
		return err
	}
	tmp := filepath.Join(root, ".session.json.part")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	data = append(data, '\n')
	n, err := f.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if err = at("session/save-written"); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = at("session/save-flushed"); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(root, "session.json")); err != nil {
		return err
	}
	if err = at("session/save-renamed"); err != nil {
		return err
	}
	if err = syncSessionDir(root); err != nil {
		return err
	}
	return at("session/after-save")
}

func syncSessionDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
