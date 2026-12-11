// The part of On Air that touches macOS: the menu-bar item, the screen and
// sound capture, and the writer that cuts them into segments. It decides
// nothing. It reports what happened to Go through the callbacks in mac.go,
// and Go tells it what to show and what to record.
#ifndef ONAIR_RECORDER_H
#define ONAIR_RECORDER_H

typedef struct {
    int rows;            // the picture's height at most; its width follows the display
    int fps;             // frames a second at most
    double pieceSeconds; // how long a piece is
    int videoBitrate;    // bits a second
    int microphone;      // 1 to mix the microphone into the display's sound
    double quietSeconds; // how long to wait for the microphone's sound before saying none came; 0 never
    int window;          // 1 to record the picked window
    const char *display; // otherwise the display to record, by its identifier, or "" for the main one
    double areaX, areaY, areaWidth, areaHeight; // a part of it, in its points from its top left; no width for all of it
    int leaveOutOwn;     // 1 to leave On Air's own windows, such as the live panel, out of a display's picture
} onair_config;

// What onairEvent reports.
enum {
    ONAIR_STARTED = 1,           // capture is running
    ONAIR_FINISHED = 2,          // the last segment was handed over; the message says what was left out, if anything
    ONAIR_FAILED = 3,            // capture stopped or never started; the message says why
    ONAIR_MICROPHONE_FAILED = 4, // capture didn't start because of the microphone, and isn't running; the message says why
    ONAIR_TARGET_GONE = 5,       // capture didn't start because what it was asked to record isn't there, and isn't running
    ONAIR_WINDOW_CLOSED = 6,     // the picked window closed
    ONAIR_PICKER_FAILED = 7,     // the window picker didn't open; the message says why
    ONAIR_MICROPHONE_ALLOWED = 8, // On Air may use the microphone
    ONAIR_MICROPHONE_REFUSED = 9, // it may not
    ONAIR_MICROPHONE_QUIET = 10,  // none of the microphone's sound came in quietSeconds; the message says what came instead
    ONAIR_MICROPHONE_HEARD = 11,  // its sound came after ONAIR_MICROPHONE_QUIET
    ONAIR_PERSON_STOPPED = 12,    // the person stopped sharing from macOS's own controls; capture's end follows
};

// What onairMenu reports.
enum {
    ONAIR_MENU_START = 1,
    ONAIR_MENU_STOP = 2,
    ONAIR_MENU_LAST = 3,
    ONAIR_MENU_FOLDER = 4,
    ONAIR_MENU_QUIT = 5,
    ONAIR_MENU_AREA = 6,   // Select Area…
    ONAIR_MENU_WHOLE = 7,  // Whole Display
    ONAIR_MENU_WINDOW = 8, // Select Window…
    ONAIR_MENU_CHOOSE = 9, // Choose Folder…
    ONAIR_MENU_LIVE = 10,  // Show Live Context
    ONAIR_MENU_LOCAL = 11, // Ask a local model about the call
};

// What onairLive reports about listening for the live side.
enum {
    ONAIR_LIVE_ALLOWED = 1,     // On Air may recognize speech
    ONAIR_LIVE_REFUSED = 2,     // it may not; the message says how
    ONAIR_LIVE_UNSUPPORTED = 3, // the Mac can't recognize the language by itself; the message names it
    ONAIR_LIVE_FAILED = 4,      // recognition reported an error; the message says what
    ONAIR_LIVE_DROPPED = 5,     // sound was dropped because recognition fell behind; the message is how many buffers so far
    ONAIR_LIVE_DIAG = 6,        // a line for the diagnostic log, of counts, kinds and codes only
};

// A word or so of a result of speech recognition, as onairHeard reports
// it.
typedef struct {
    const char *text;
    double at, length; // when it was said, in seconds from the start of its request's sound
} onair_segment;

// A row of the live panel: a difference from the record, a card's title,
// a line of a card, a source of the line before it, or a word on a card.
typedef struct {
    const char *kind;  // "differs", "title", "line", "source" or "note"
    const char *text;  // for a source: its label, such as "Nov 9"
    const char *where; // for a difference: where the record says it
    const char *link;  // for a difference or a source: what a click opens
} onair_row;

// A connected display, as onairDisplays reports it.
typedef struct {
    const char *id;       // stays the same across launches and reconnections
    const char *name;     // what macOS calls it
    double width, height; // in points
    int main;             // 1 for the display with the menu bar
} onair_display;

// A display, as the menu offers it.
typedef struct {
    const char *id;
    const char *title;
    int picked; // 1 for the one that is marked
} onair_choice;

// AskMicrophone asks whether On Air may use the microphone and returns at
// once. When macOS hasn't asked the person yet, it asks them now.
// ONAIR_MICROPHONE_ALLOWED or ONAIR_MICROPHONE_REFUSED follows, once there is
// an answer.
void onair_ask_microphone(void);
// Start asks for capture and returns at once. ONAIR_STARTED, ONAIR_FAILED,
// ONAIR_MICROPHONE_FAILED or ONAIR_TARGET_GONE follows. Segments arrive
// through onairPiece: kind 0 is the opening segment, kind 1 a media segment.
void onair_start(onair_config cfg);
// Stop ends capture. ONAIR_FINISHED follows the last segment.
void onair_stop(void);
// Lock the retained picker target throughout capture and its replacements.
void onair_capture_selection(int open);
// Permission-free regression seams for native callback draining and sealing.
void *onair_test_writer_new(void);
void onair_test_writer_piece(void *handle);
void onair_test_writer_finish(void *handle);
void onair_test_release(void *handle);
void *onair_test_capture_new(int code);
int onair_test_capture_late(void *handle);
// For a person's debugger check: stop the real stream as an unexpected end.
void onair_test_interrupt_capture(void);

// Selftest writes segments from made-up frames and sound through the same
// writer, with no capture, and returns once the last one was handed over.
// Each sound track goes to the writer directly. It returns 0, or -1 with a
// message the caller frees.
int onair_selftest(double seconds, int audioTracks, double pieceSeconds, char **error);

// What onair_selftest_mix plays: two made-up sources shaped like capture's.
typedef struct {
    double seconds;      // how long
    double pieceSeconds; // how long a piece is
    double quietFrom;    // when the microphone stops sending
    double quietTo;      // and when it starts again
    double switchAt;     // when the microphone goes from 44.1 kHz to 48 kHz
} onair_mix;

// What the mixer did in onair_selftest_mix.
typedef struct {
    long late, early; // sound frames it left out
    long handed;      // mixed buffers it handed to the writer
    long dropped;     // of those, ones the writer refused
} onair_mix_report;

// Selftest_mix does what onair_selftest does with the display's sound and
// the microphone mixed into one sound track, as capture does.
int onair_selftest_mix(onair_mix plan, onair_mix_report *report, char **error);

// What onair_probe read from a movie file.
typedef struct {
    double seconds;                   // its length
    int videoTracks, audioTracks;     // its tracks
    double videoStart, audioStart;    // where the first of each kind starts
} onair_movie;

// Probe reads a movie file's length and tracks, as a player would. It
// returns 0, or -1 with a message the caller frees.
int onair_probe(const char *path, onair_movie *movie, char **error);

// Sound decodes a movie file's sound track to 48 kHz stereo float samples,
// interleaved, in memory the caller frees. start is when its first sample is
// played, in seconds from the first frame. It returns 0, or -1 with a
// message the caller frees.
int onair_sound(const char *path, float **samples, long *frames, double *start, char **error);

// FrameSize is the picture's size in pixels for content of a size in points
// at a scale, brought down to rows at most, with even sides.
void onair_frame_size(double width, double height, double scale, int rows, int *wide, int *high);

// Run shows the menu-bar item and runs the app. It doesn't return.
// onairDisplays reports the connected displays when it starts and whenever
// they change.
void onair_run(void);
// Show sets what the menu-bar item says. Any thread may call it.
void onair_show(int recording, const char *last, const char *note);
// Choices sets the part of the menu that picks what to record, and where
// recordings go: whether what to record can be picked, the displays, what
// names the picked area and the picked window, if any, what names the
// folder recordings go to, whether Live Context is on, and which model is
// asked about the call, if any. Any thread may call it.
void onair_choices(int open, int can_stop, const onair_choice *displays, int count, const char *area, const char *window, const char *folder, int live, const char *judge);
// SelectArea dims a display and lets a person drag out an area of it.
// onairArea follows, unless they cancel.
void onair_select_area(const char *display);
// SelectWindow shows the system's picker for one window, which the edge
// keeps. onairWindow follows, unless they cancel.
void onair_select_window(void);
// ChooseFolder shows the system's folder picker, folders only, opened on
// current. onairFolder follows with the folder picked, unless they cancel.
void onair_choose_folder(const char *current);
// Reveal shows a file or a folder in the Finder.
void onair_reveal(const char *path);

// LiveAsk asks whether On Air may recognize speech, which macOS asks the
// person the first time, and returns at once. ONAIR_LIVE_ALLOWED or
// ONAIR_LIVE_REFUSED follows.
void onair_live_ask(void);
// LiveListen starts or stops recognizing speech in capture's two sounds,
// added into one, on the Mac only, and returns at once. While on,
// onairHeard reports the words of a request every chunk seconds of sound,
// partial ones as they come and how far its sound has gone four times a
// second, then its final ones, with how loud each of the two sounds was
// meanwhile, and onairLive
// reports what goes wrong, and what the diagnostic log counts.
void onair_live_listen(int on, double chunk);
// LiveShow sets what the live panel shows, or hides it: a status line,
// what a model said about the call, a line each, and its rows: a
// difference from the record, then its cards, newest first. Any thread
// may call it.
void onair_live_show(int visible, const char *display, const char *status, const char *calls, const onair_row *rows, int count);
// For tests, whose main thread runs nothing else. TestRunMain runs the
// main thread's run loop for at most seconds, so that what was handed to
// the main queue runs; only the main thread may call it. TestWaitMain
// waits, on any other thread, until all that was handed to the main queue
// before has run. TestMallocInUse is how many bytes malloc holds.
void onair_test_run_main(double seconds);
void onair_test_wait_main(void);
long onair_test_malloc_in_use(void);
int onair_test_menu(int recording, int open, int can_stop, int *enabled, int *clock, int *quit);
// TestPanelLayout lays out what the panel would show of rows, without a
// window, on the main thread, and says how tall it is and how many parts
// of it a click opens. Any thread but the main one may call it.
double onair_test_panel_layout(const onair_row *rows, int count, int *clickable);
// Quit ends the app.
void onair_quit(void);

#endif
