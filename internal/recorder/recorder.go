// Package recorder decides what On Air does: what a recording captures,
// when it starts and stops, where its pieces go, what is joined, where the
// joined file is handed over, and what a kill left behind. It touches no
// screen and no menu. An Edge does that and reports back, so everything
// here runs and is tested without a Mac.
package recorder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gitdek/onair/internal/delivery"
	"github.com/gitdek/onair/internal/settings"
)

// Edge is the part that touches the machine.
type Edge interface {
	// AskMicrophone asks whether On Air may use the microphone, which
	// macOS asks the person the first time. MicrophoneAllowed or
	// MicrophoneRefused follows, once there is an answer.
	AskMicrophone()
	// Start asks for capture. Started, Failed, MicrophoneFailed or
	// TargetGone follows.
	Start(Config)
	// Stop ends capture. Finished follows the last segment.
	Stop()
	// Show sets what the menu-bar item says.
	Show(recording bool, last, note string)
	// Choices sets the part of the menu that picks what to record.
	Choices(Choices)
	// SelectArea lets a person drag out an area of a display. AreaPicked
	// follows, unless they cancel.
	SelectArea(display string)
	// SelectWindow lets a person pick a window, which the edge keeps.
	// WindowPicked follows, unless they cancel.
	SelectWindow()
	// ChooseFolder lets a person pick the folder recordings go to, with
	// the system's folder picker, opened on current. FolderChosen follows,
	// unless they cancel.
	ChooseFolder(current string)
	Reveal(path string)
	Quit()
}

// Config is what a recording is asked to be.
type Config struct {
	Rows         int     // the picture's height at most
	FPS          int     // frames a second at most
	PieceSeconds float64 // how long a piece is
	VideoBitrate int     // bits a second
	Microphone   bool    // mix the microphone into the display's sound
	QuietSeconds float64 // how long capture waits for the microphone's sound before saying none came
	Target       Target  // what to capture
	// LeaveOutOwnWindows leaves On Air's own windows, such as the live
	// panel, out of a display's picture. It is set while Live Context is
	// on.
	LeaveOutOwnWindows bool
}

// Action is something chosen from the menu.
type Action int

const (
	Start Action = iota + 1
	Stop
	ShowLast
	OpenFolder
	Quit
	SelectArea
	WholeDisplay
	SelectWindow
	ChooseFolder
	// ToggleLive turns Live Context on or off: the panel that shows, while
	// recording, what the call connects to in On the Record.
	ToggleLive
	// AskLocal turns on or off asking a model on this Mac typed questions
	// about the call, while Live Context is on.
	AskLocal
	// RetryFailed requests every failed join and failed or stopped hand-over.
	RetryFailed
)

// Local names the model on this Mac, as Choices.Judge and the settings
// name it.
const Local = "local"

// Event is something the edge reports about capture.
type Event int

const (
	Started Event = iota + 1
	// Finished says the last segment was handed over. Its message says
	// what capture left out, if anything.
	Finished
	// Failed says capture stopped or never started. Its message says why.
	Failed
	// MicrophoneFailed says capture didn't start because of the
	// microphone, and isn't running.
	MicrophoneFailed
	// TargetGone says capture didn't start because what it was asked to
	// record isn't there, and isn't running.
	TargetGone
	// WindowClosed says the picked window closed.
	WindowClosed
	// PickerFailed says the window picker didn't open.
	PickerFailed
	// MicrophoneAllowed says On Air may use the microphone.
	MicrophoneAllowed
	// MicrophoneRefused says it may not.
	MicrophoneRefused
	// MicrophoneQuiet says that capture, recording with the microphone, has
	// had none of its sound for QuietSeconds. Its message says what came
	// instead.
	MicrophoneQuiet
	// MicrophoneHeard says the microphone's sound came after
	// MicrophoneQuiet.
	MicrophoneHeard
	// PersonStopped says the person stopped capture from macOS's own
	// controls, outside On Air's menu. Capture's end follows, and the
	// recording ends there, as after Stop.
	PersonStopped
)

type state int

const (
	idle state = iota
	// asking waits for the answer about the microphone, before capture
	// starts.
	asking
	starting
	recording
	stopping
	joining
)

// App is On Air's state: at most one recording at a time (docs/PRD.md,
// rule 1), whose pieces are in the spool until they are joined, and whose
// joined file is handed to the folder picked for recordings.
type App struct {
	edge     Edge
	config   Config
	spool    string
	out      string // On Air's own folder, where recordings go until one is picked
	settings string
	now      func() time.Time

	mu       sync.Mutex
	state    state
	last     string
	note     string
	quitting bool
	// mic says why this recording has no microphone, when one was asked
	// for and couldn't be had.
	mic string
	// unheard is what capture said came from the microphone instead of its
	// sound, until its sound comes.
	unheard string
	gaps    string // measured interruptions of this recording

	displays []Display // connected, as the edge last reported
	picked   picked    // the display and area to record, remembered
	window   string    // the picked window's name, until it closes or On Air quits
	asked    Config    // what this recording's last start asked for
	fallback fallback  // why this recording isn't of what was picked
	stopped  string    // why On Air stopped this recording itself

	folder string // the folder picked for recordings, remembered; empty until one is
	live   bool   // whether Live Context is on, remembered; off until it is turned on
	judge  string // the model asked about the call, remembered; none until one is chosen
	// handed is what the menu says of hand-overs: the one under way, or how
	// the last ones went. It follows the note, and a Start clears it.
	handed     string
	initMu     sync.Mutex
	sessions   *SessionDriver
	sessionErr error
	launchNote string // unreadable settings, kept beside the recovered end
	freeSpace  func(string) (int64, error)
	token      SessionToken
	stopAsked  bool
	// restarting says capture ended by itself and a replacement is under
	// way in the same recording, which the menu goes on showing as
	// recording, with Stop.
	restarting bool
	notices    map[int]string
	noticeIDs  []int

	// preflight owns the outstanding microphone reply, even after its
	// session is cancelled. Edge replies carry no identity.
	preflight SessionToken

	// These track actual edge calls, independently of the driver's dispatch
	// claims, which may fault before or after invoking App.
	captureOutstanding bool
	captureStopSent    bool
	captureCalls       []func()
	captureDispatching bool
	quitSent           bool
	haltMu             sync.Mutex
	haltStopSaved      bool
	haltStopErr        error
}

// kept is what settings.json holds: what to record, and where recordings
// go.
type kept struct {
	picked
	Folder string `json:"folder,omitempty"`
	Live   bool   `json:"live,omitempty"`
	Judge  string `json:"judge,omitempty"`
}

// New returns an App that keeps pieces under spoolDir, hands joined
// recordings to outDir until a folder is picked, and keeps what to record
// and where recordings go in settingsFile.
func New(edge Edge, config Config, spoolDir, outDir, settingsFile string, now func() time.Time) *App {
	a := &App{edge: edge, config: config, spool: spoolDir, out: outDir, settings: settingsFile, now: now}
	if settingsFile != "" {
		var k kept
		if err := settings.Load(settingsFile, &k); err != nil {
			a.note = "On Air couldn't read what to record or where recordings go, so it records the main display and hands recordings to its own folder: " + err.Error()
		} else {
			a.picked, a.folder, a.live, a.judge = k.picked, k.Folder, k.Live, k.Judge
		}
	}
	return a
}

// SetFreeSpaceReader installs the lazy App's default without opening its spool.
// Once UseSessions binds the driver, its reader cannot be replaced.
func (a *App) SetFreeSpaceReader(read func(string) (int64, error)) error {
	a.initMu.Lock()
	defer a.initMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions != nil || a.sessionErr != nil {
		return errors.New("the session disk reader is already bound")
	}
	a.freeSpace = read
	return nil
}

// Launched opens the durable callers and drains recovery in the background.
func (a *App) Launched() {
	_, _ = a.UseSessions(SessionOptions{})
}

// Menu acts on a choice from the menu.
func (a *App) Menu(action Action) {
	if action == Start || action == Stop || action == Quit || action == RetryFailed {
		a.sessionMenu(action)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch action {
	case ShowLast:
		if a.last != "" {
			a.edge.Reveal(a.last)
		}
	case OpenFolder:
		folder := a.destination()
		if folder == a.out {
			if err := os.MkdirAll(a.out, 0o755); err != nil {
				return
			}
		} else if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			a.note = fmt.Sprintf("The folder recordings go to isn't there: %s", folder)
			a.show()
			return
		}
		a.edge.Reveal(folder)
	case ChooseFolder:
		a.edge.ChooseFolder(a.destination())
	case SelectArea:
		if a.canChoose() {
			a.edge.SelectArea(a.areaDisplay())
		}
	case WholeDisplay:
		if a.canChoose() {
			a.remember(picked{Display: a.picked.Display})
		}
	case SelectWindow:
		if a.canChoose() {
			a.edge.SelectWindow()
		}
	case ToggleLive:
		// It can be turned on or off at any time, recording or not, and
		// says nothing in the menu: what goes wrong on the live side shows
		// in its panel.
		a.live = !a.live
		if err := a.keep(); err != nil {
			a.note = "On Air keeps Live Context as it is until it quits, but couldn't remember it: " + err.Error()
		}
		a.show()
	case AskLocal:
		if a.judge == Local {
			a.judge = ""
		} else {
			a.judge = Local
		}
		if err := a.keep(); err != nil {
			a.note = "On Air keeps asking the model as it is until it quits, but couldn't remember it: " + err.Error()
		}
		a.show()
	}
}

// askingNote is what the menu says while the microphone is being asked for.
const askingNote = "Recording starts once macOS's question about the microphone is answered."

// recordingNote is what the menu says while this recording runs: whether it
// is of something else than was picked, whether it lacks the microphone,
// and whether the microphone's sound hasn't come. The lock is held.
func (a *App) recordingNote() string {
	mic := ""
	switch {
	case a.mic != "":
		mic = "The microphone isn't being recorded: " + a.mic
	case a.unheard != "":
		mic = "The microphone isn't being heard: " + a.unheard + " If macOS asked about the microphone, allow it, then stop and start again. Otherwise check that it's plugged in and not muted."
	}
	return join(a.fallback.now(), mic, a.gaps)
}

// destination is the folder recordings go to: the one picked, or On Air's
// own until one is. The lock is held.
func (a *App) destination() string {
	if a.folder != "" {
		return a.folder
	}
	return a.out
}

// FolderChosen keeps the folder a person picked for recordings to go to,
// and tries again each hand-over that failed, now to that folder. A folder
// in On Air's spool is refused: a recording handed to it would be handed
// to itself.
func (a *App) FolderChosen(path string) {
	a.mu.Lock()
	if path == "" {
		a.mu.Unlock()
		return
	}
	if a.inSpool(path) {
		a.note = fmt.Sprintf("“%s” is in On Air's spool, where it keeps its own copies, so recordings can't go there. Choose the folder On the Record watches.", filepath.Base(path))
		a.show()
		a.mu.Unlock()
		return
	}
	a.folder = path
	if a.state == idle {
		a.note = ""
	}
	if a.settings != "" {
		if err := a.keep(); err != nil {
			a.note = "On Air hands recordings to this folder until it quits, but couldn't remember it: " + err.Error()
		}
	}
	a.show()
	a.mu.Unlock()
	if d, err := a.UseSessions(SessionOptions{}); err == nil {
		_ = d.retryAll(true)
	}
}

// inSpool says whether folder is On Air's spool or a folder in it, once
// links are followed.
func (a *App) inSpool(folder string) bool {
	resolve := func(path string) string {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return real
		}
		return filepath.Clean(path)
	}
	rel, err := filepath.Rel(resolve(a.spool), resolve(folder))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Tidy visits delivered recordings only; failures wait for a retry request.
func (a *App) Tidy() {
	if d, err := a.UseSessions(SessionOptions{}); err == nil {
		_ = d.Maintain()
	}
}

// word is what the menu says of how a run of a hand-over went, if anything.
func word(r delivery.Report, folder string) string {
	if r.Folder != "" {
		folder = r.Folder
	}
	to, safe := filepath.Base(folder), filepath.Dir(r.Path)
	switch {
	case r.Handed:
		return fmt.Sprintf("Handed “%s” to “%s”.", r.File, to)
	case r.Failed != "":
		return fmt.Sprintf("“%s” couldn't be handed to “%s”: %s. It is safe in %s, and On Air tries again at the next launch and when a folder is picked.", r.File, to, r.Failed, safe)
	case r.Err != nil && !r.Delivered && errors.Is(r.Err, delivery.ErrStuck):
		// Carried on, it stops there again.
		return fmt.Sprintf("Handing “%s” to “%s” stopped: %v. It is safe in %s, and stays there: On Air can't carry this hand-over on by itself.", r.File, to, r.Err, safe)
	case r.Err != nil && !r.Delivered:
		return fmt.Sprintf("Handing “%s” to “%s” stopped: %v. It is safe in %s, and On Air carries on at the next launch and when a folder is picked.", r.File, to, r.Err, safe)
	case r.RemoveErr != nil:
		return fmt.Sprintf("On Air couldn't remove its own copy of “%s”, which “%s” has held for three days: %v. It tries again later.", r.File, to, r.RemoveErr)
	case r.Err != nil:
		return fmt.Sprintf("Removing On Air's own copy of “%s” stopped: %v. It tries again later.", r.File, r.Err)
	}
	return ""
}

// keep writes what is remembered to the settings file. The lock is held.
func (a *App) keep() error {
	if a.settings == "" {
		return nil
	}
	return settings.Save(a.settings, kept{picked: a.picked, Folder: a.folder, Live: a.live, Judge: a.judge})
}

// show tells the edge what to say. The lock is held. A restart is part of
// the recording, so the menu shows it as recording, and its clock keeps
// counting from the recording's start. A halted driver cannot vouch for
// recording; its fault stays visible through every later menu update.
func (a *App) show() {
	if err := a.sessionFault(); err != nil {
		a.restarting = false
		a.last = a.spool
		a.edge.Show(false, a.last, join(a.haltNote(err), a.handed))
		a.edge.Choices(a.choices())
		return
	}
	if a.state == idle || a.state == recording || a.state == stopping {
		a.restarting = false
	}
	restarting := a.restarting && (a.state == starting || a.state == asking)
	a.edge.Show(a.state == recording || a.state == stopping || restarting, a.last, join(a.note, a.handed))
	a.edge.Choices(a.choices())
}

// count says how much a number of pieces holds.
func count(pieces int, seconds float64) string {
	total := time.Duration(float64(pieces) * seconds * float64(time.Second)).Round(time.Second)
	if pieces == 1 {
		return fmt.Sprintf("1 piece, about %s", total)
	}
	return fmt.Sprintf("%d pieces, about %s", pieces, total)
}
