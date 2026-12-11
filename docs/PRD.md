# On Air: what it is meant to be

On Air sits in the menu bar during a meeting and does two things. It gets the meeting on tape in a way that can't be lost, and hands the tape to On the Record, a meeting archive. And while the meeting happens, it follows the conversation, decides fast what matters, and shows what On the Record already holds about it.

The decisions below were settled on 13 November 2026. Decision 1 and rule 9 were changed on 14 November. Decision 3's relaunch policy and hand checks were clarified for #65 on 10 December 2026. Only milestone one is specified in full.

## The whole idea

On Air has three jobs, and each one feeds the next.

1. **Record.** Picture and sound go to disk in short pieces, so the meeting is safe from its first seconds. This is milestone one, and it comes first because everything else stands on it.
2. **Follow.** On Air keeps the last minute of the call as text: the words, from on-device speech-to-text, and what is on screen, read off the frames on the Mac.
3. **Decide and connect.** Every few seconds a decision model answers typed questions about that minute. When an answer says something matters, On Air asks On the Record what it connects to, and shows the two or three strongest links beside the call.

### The live loop

The fast layer is a decision model in the style of jev: it is given state and typed questions, and answers with one of the options it was given, with probabilities, in well under a second. It never writes prose, and nothing waits on a long answer. A hosted model and a local one sit behind the same interface.

| Question about the last minute | Kind | What a yes or a high score does |
| :-- | :-- | :-- |
| Is a decision being made? | Yes or no | Marks the moment, and shows what was decided about the same thing before |
| Is someone taking on a task? | Yes or no | Marks it as a likely action item, and shows that person's open items |
| Which open item is this about? | One of the open items, or none | Shows that item's card: where it stands and what it waits on |
| Is a question being asked that the record can answer? | Yes or no | Asks On the Record, and shows the best passage with its link |
| How well does this passage fit what is being said? | A score | Drops weak matches, so the panel stays quiet |
| Has the topic changed? | Yes or no | Clears the panel and starts a fresh minute |
| Has the meeting ended? | Yes or no | Asks whether to stop recording |

The slow layer is an agent connected to On the Record. It writes a cited brief when asked a real question, which takes seconds to minutes, so it runs on request and never on every sentence.

Three rules come with the live side:

- Nothing the live side does can cost the recording. If the decision model, On the Record or the panel fails, recording carries on untouched.
- During a meeting On Air only reads from On the Record.
- Nothing leaves the Mac that its setting doesn't allow. With a local model, nothing leaves at all.

### Working with On the Record

On Air reads from On the Record during a meeting, and hands it files afterwards. It needs no models of its own for the matching, because On the Record's own search does that.

| When | What On Air does | How |
| :-- | :-- | :-- |
| At the start of a call | Reads the open items with the people on it | `list_action_items`, through On the Record's read-only door on the Mac |
| During the meeting | Asks what the last minute connects to: earlier moments, notebook entries and action items | `find_connections`, through the same door. Nothing leaves the Mac |
| When asked | Gets a cited brief on a topic | `gather_context`, by way of an agent |
| After the meeting | Hands over the recording | A file in the folder On the Record watches |
| After the meeting, from milestone two | Hands over a first transcript | A file beside the recording, in a shape On the Record already reads |

On Air never changes On the Record's board or notebook by itself. An action item it spots waits for a person to accept it.

## Why

macOS's own screen recorder writes a recording's index only when it stops, so a failure in that last step costs the whole recording, however long it ran. A recorder left running also captures whatever follows the meeting. On Air exists so that neither can happen.

## Decisions

| # | Decision | Decided |
| :-- | :-- | :-- |
| 1 | What it records | The display, the area of a display or the single window a person picks from the menu, and the whole main display until they pick. A display or an area is remembered; a window lasts until it closes or On Air quits. |
| 2 | Sound | The call's sound and the microphone, mixed into one track, which is what On the Record's transcription and speaker naming read today. |
| 3 | If On Air dies mid-meeting | At launch it automatically continues an unstopped recording in the same directory when its trustworthy last closed piece is zero through ten minutes old, inclusive, its saved display or area is still available, its pieces can continue and fewer than three total restarts have been consumed. It says so and marks the measured gap. Otherwise it finishes what it has with an explanation. |
| 4 | A recording that runs long | It asks at 2 hours and stops at 4, unless told to keep going. |
| 5 | Where finished recordings go | Straight into On the Record's folder, picked once in On Air's settings. |
| 6 | Picture | Up to 1080p at 15 frames a second, in H.264: name tiles stay readable, any browser plays it, and an hour is under 1 GB. |
| 7 | The pieces on disk after hand-over | Kept 3 days as a safety net, then deleted. |
| 8 | Where the project's progress shows | On Invariant's public dashboard, beside its other projects, with the repository public. |
| 9 | Which decision model | Built for both from the start: a hosted model and a local one behind one interface. Decision 10 says which one runs. |
| 10 | What may leave the Mac | A local model only, until the archive's owners agree that a call's words may go to a hosted one. |
| 11 | Where context shows | A slim panel at the side of the screen. The menu-bar dot shows a count when the panel is closed. |
| 12 | How often it looks | Every 10 seconds, and at once when the screen changes. |

## Milestone one: never lose a recording

- **In the menu bar.** A dot at the top of the screen: grey when idle, red with a running clock while recording. One click gives Start, Stop, what to record, the last recording and any error. A keyboard shortcut starts and stops it too.
- **While recording.** Picture and sound go to disk in short pieces, a few seconds each, and every finished piece plays on its own. Nothing is held back for the end.
- **At Stop.** On Air closes the last piece, which takes about a second however long the meeting ran. It then joins the pieces into one file and hands it to On the Record, where the meeting appears on the shelf by itself.
- **If something dies.** The closed pieces stay on disk. In-process capture failures and eligible relaunches share three cumulative restarts, including attempts saved before dispatch that never produce media. A relaunch uses the original concrete display or area and configuration; changed settings or a new main display cannot replace it. Windows, stopped or already finishing recordings, missing or future closure times, old records without target evidence, unavailable targets and exhausted or faulty pieces finish permanently with an explanation. Recency uses the launch instant and original publication evidence, never settings, file modification or join time. Closed recordings never revive. The measured gap includes startup and empty intervening attempts, and the final result is one retimed file, with incompatible pieces omitted and their saved durations reported.
- **If the disk runs low or the meeting runs long.** On Air won't start without room to spare, stops cleanly before the disk fills, and asks before a recording passes two hours.
- **If the join fails.** The pieces are the recording. They stay in On Air's spool, untouched, and nothing goes to On the Record until a join works, so it only ever gets one file for a recording. The menu says what failed and where the pieces are, and On Air tries the join again at the next launch and when the person asks from the menu. A piece that can't be read is left out of the join and stays in the spool, and the menu says how long the gap is.

## Rules that must always hold

| # | Rule | How it's held |
| :-- | :-- | :-- |
| 1 | One recording at a time. A second Start while one is running is refused, and says so. | Proved |
| 2 | Every recording that starts ends in exactly one of two ways: handed over, or kept on disk with its error shown. None is dropped silently. | Proved |
| 3 | A piece that was closed is never changed or removed until its recording has been handed over. | Proved |
| 4 | After any stop, crash or power loss, On Air can tell which pieces are whole, and loses at most the piece that was open. | Proved for the bookkeeping, tried by hand for the files |
| 5 | On the Record's folder never shows a partial file. The finished file appears under its name only when it is whole. | Proved, and tested on a real folder |
| 6 | Each recording is handed over once. A retry after a crash never leaves two copies. | Proved |
| 7 | On Air removes its own copy only after the file in the folder matches it byte for byte, and after the days in decision 7. | Proved |
| 8 | On Air never starts with less than 20 GB free, and stops cleanly before free space falls below 10 GB. | Proved, and tested with a fake disk |
| 9 | On Air never hands On the Record more than one file for a recording. A failed join never costs the recording: the pieces stay in On Air's spool, untouched and never removed while the recording is unjoined, the menu says what failed and where they are, and the join is tried again at the next launch and when the person asks. If a piece itself can't be read, the join leaves it out and the rest is handed over as one file, with the gap marked: the file jumps in time where the piece was, and the menu says how long. Pieces it couldn't read stay in the spool. | Proved, and tried by hand |
| 10 | Stop takes about a second, however long the recording ran. | Tested with a fake recorder, and tried by hand |
| 11 | In On the Record's folder On Air writes only its own files. It never changes or removes anything else there. | Tested |
| 12 | On Air records only between Start and Stop, shows that it is recording the whole time, and sends nothing off the Mac. | Tried by hand. A test checks the core has no network code |

A new Start needs 20 GB; continuing an already accepted recording, including after relaunch, uses the pinned disk guard's fresh-reading threshold of 10,128,000,000 bytes. Relaunch restores its volatile state with `RecoverRecording`. A failed or negative reading finishes capture. Stop or Quit defeats pending recovery and permission replies; a saved Stop keeps its reason without reading disk or stopping the dead edge again.

**Proved** means two things together: a small model of the rule, which a model checker explores in every order of events at small sizes, crashes included, and Go code proved to follow that model. It covers On Air's own decisions. It doesn't cover macOS, the disk or the encoder, which is what the hand checks are for.

## How it's built

On Air is one Go app in two layers, and only one layer makes decisions.

- **The edge** touches macOS: it draws the menu-bar dot, captures the screen and the sound, and reports what happened. It is a few small Objective-C files behind cgo, written by hand, and it builds only on darwin.
- **The core** decides when to start and stop, keeps track of which pieces are whole, joins them and hands the file over. It is plain Go that builds and tests anywhere. Its four proved parts are one recording at a time, the pieces' bookkeeping, the disk guard and the hand-over, with ordinary tested Go around them.

What On the Record needs from a finished recording:

- A `.mp4` or `.mov` in the folder it watches. It ignores names that start with `.`, so On Air writes under such a name and renames the file when it is whole.
- One file for each recording. It takes every video file in its folder for a meeting of its own, so a recording's pieces never go there.
- A name that carries the date and a title, which On the Record reads off the file name.
- Sound in the file, and name tiles sharp enough to read, since it names speakers from both.

## Trying milestone one by hand

Milestone one stays open for retry menu #27, the length guards and these remaining hand checks on the owner's Mac. #65 completes the relaunch plumbing, not these checks. Before rebuilding the running app, a person runs Mac `go test ./...`, `onair selftest` and a short recording delivered whole without omissions. Unavailable Docker/network checks also remain merger work. Record only actual results.

1. Record a 60-minute call. The finished file plays from start to end in On the Record, with every voice on it, and On the Record names the speakers as it does today.
2. Ten minutes into a recording, use a disposable debug build with symbols and the LLDB seam `expr -- (void)onair_test_interrupt_capture()` described in [SPEC.md](../SPEC.md#capture-restarts), then continue execution. It stops and drains the actual ScreenCaptureKit capture while On Air stays open. Recording must continue automatically on the same target, with selection locked and Stop available through startup. Repeat for display, area and retained window; a fourth interruption must finish once. This controlled interruption does not establish OS-caused failure behavior. On Air has no separate recorder process to kill.
3. Kill the whole app after a display or area piece closes, then relaunch while that piece is zero through ten minutes old, inclusive. Without Start, the same recording must continue in its original directory on the same target, even with a changed main display. Stop it, then play the one delivered file across the measured gap in QuickTime and On the Record, checking both sounds and the original pieces. Also try a launch after ten minutes, a window recording, an unavailable saved target and a saved Stop: each finishes without capture, with an explanation, and later launches never revive it. Mix relaunches with in-process failures to check the shared three-restart limit, including an empty attempt.
4. Hold the power button mid-recording, once. After restarting the Mac, launch On Air. If the last closed piece is within ten minutes and the same display or area is available, recording continues automatically; otherwise the saved pieces finish with an explanation. Stop any resumed capture and check the one delivered file and its measured gap in QuickTime and On the Record. Only the open tail may be lost.
5. Record with the disk nearly full. On Air stops cleanly, hands over what it has, and says why.
6. Press Stop on a two-hour recording, then break the join on purpose. The menu bar is back to idle in about a second. Nothing reaches On the Record, the menu says what failed and where the pieces are, and every piece is still in the spool. Let the join work again and ask for it from the menu: one file arrives, and nothing else.
7. Break the join of another recording the same way, damage one of its pieces, then let the join work and ask for it again. One file arrives, with a jump in time where that piece was, the menu says how long, and the damaged piece is still in the spool.

## Later milestones

| Milestone | What it adds | Done when |
| :-- | :-- | :-- |
| 2. Stops when the meeting does | On Air stops by itself when the call ends, names the recording from the calendar, makes the lighter copy On the Record's Lab asks for, trims to the meeting, and leaves a transcript beside the video, so the meeting is searchable in On the Record minutes after it ends | A week of meetings is recorded without anyone touching Stop or the files |
| 3. Live context | While a meeting happens, a panel shows what its last minute connects to in On the Record: earlier moments, notebook entries and open items, each with a link. A decision model picks what is worth showing | The panel brings up the right earlier moment while the call is still on its topic, and a question gets a cited answer |

The live loop and the interface with On the Record are described under [The whole idea](#the-whole-idea). Decisions 9 to 12 belong to milestone three and can wait until then.

### Where milestone three is headed

This is the direction, not settled design. Nothing in it is decided, and decisions 9 to 12 stand as they are. A first experiment, Live Context, builds some of it ahead of the milestones before it: [`SPEC.md`](../SPEC.md#live-context-a-first-experiment) says what, and how far it was tried.

- **Fetch first, then judge.** When someone refers to the past, On Air fetches the matching record from On the Record in the background, through its read-only door on the Mac, with `search`, `find_connections` or `get_action_item`. On the next pass the decision model sees the claim and the record side by side, and scores how far they differ. That is how a contradiction is caught, and nothing waits on the fetch.
- **Every turn carries its speaker.** The microphone and the call's sound reach On Air separately, before they are mixed for the file, so the live side can tell the person recording from everyone else. Names can come from the call's highlighted tile, as On the Record names speakers afterwards.
- **Questions about the newest turn,** beside the seven in [the live loop](#the-live-loop): what kind of record would settle it (a past decision, an item's status, this speaker's history, a document, or none); how far it differs from the fetched record; where a decision stands (proposed, agreed or taken back); and whether a task has an owner. Two are parked as too noisy for now: two people using one word differently, and the talk leaving the agenda.
- **Decisions that drift.** A decision taken back later in the same meeting, or one that differs from what was agreed in an earlier meeting, is shown with the record it differs from.
- **A profile for each kind of meeting.** A brainstorm wants a quiet panel, and a spec review a strict one. Thresholds are picked by a setting or from the kind of recording, and their numbers come from a test on the owner's own meetings, never a guess.
- **A decision list kept as a draft.** During the meeting On Air lists the decisions it marked, with when, who, and which records were on the panel. Afterwards the person accepts what goes to On the Record. Nothing is written during the meeting, so "During a meeting On Air only reads from On the Record" still holds.
- **On screen.** A slim panel beside the call with the two or three strongest links. It is never in the recording, and never in what is shared on the call.
- **Choosing the model.** Local first. A bake-off on the owner's own meetings decides between the shortlisted local models and a hosted one, and a hosted model is used only as decision 10 allows.
- **Later, for fun:** reading the faces on a call. Nothing is designed.

## Not in milestone one

- Stopping by itself, calendar names, the lighter copy, trimming and the transcript: milestone two.
- Anything live: milestone three.
- Pausing, recording more than one display or window at once, and changing what is recorded while a recording runs.
- Running on any Mac but the owner's. It isn't signed for anyone else to install.

**What nothing here checks.** Whether macOS keeps delivering the picture and the sound, and whether they stay in step over a long call. The first hand check is the only guard on that, so it is worth repeating whenever macOS updates.
