<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logo-animated-dark.svg">
    <img src="docs/brand/logo-animated.svg" alt="On Air: a studio sign, lit red while a recording is live" width="480">
  </picture>
</p>

<p align="center">
  <strong>A recorder that never loses a meeting.</strong><br>
  The recording plays from disk from its first seconds, so nothing is left to fail when you press Stop.
</p>

<p align="center">
  <img alt="Status: milestone one, under way" src="https://img.shields.io/badge/status-milestone%20one%2C%20under%20way-bf8700?style=flat-square">
  <img alt="Go 1.27" src="https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white">
  <img alt="Platform: macOS" src="https://img.shields.io/badge/platform-macOS-1f2328?style=flat-square&logo=apple&logoColor=white">
  <img alt="Rules: 12 written, 8 held through proved cores" src="https://img.shields.io/badge/rules-12%20written%20%C2%B7%208%20with%20proved%20cores-6e7781?style=flat-square">
  <img alt="Built with Invariant" src="https://img.shields.io/badge/built%20with-Invariant-0CA678?style=flat-square">
</p>

<br>

Most screen recorders hold a recording together with an index they write at the very end. If that last step fails, or the app or the computer dies first, the whole recording is gone, however long it ran. On Air works the other way round. It writes short pieces that each play on their own, so the recording exists from the moment it starts, and the end has nothing left to get wrong.

| Most recorders | On Air |
| :-- | :-- |
| Write the index at Stop. A failure there costs the whole recording | Writes pieces a few seconds long. A crash costs at most the piece that was open |
| Take longer to stop the longer they ran | Closes one piece, in about a second |
| Leave a file for someone to rename, move and upload | Hands each finished recording to its archive by itself, whole or not at all, through a proved core |
| Keep going until someone remembers to stop them | Stops through the proved disk guard when spool space runs low ([#29](https://github.com/gitdek/onair/issues/29)); asking when a recording runs long is still to come |

> **Status: milestone one, under way.** The recorder runs from the menu bar and keeps each recording in pieces that survive a kill. It was checked by hand on the owner's Mac on 14 November 2026: recording with the microphone, Stop and playback, a hard kill and what it recovered, a covered window, and an area of a display. Asking for the microphone before a recording starts is done, and was checked by hand the same day: macOS asked before the first recording, and that recording had the voice. Each finished recording is handed to the folder picked from the menu, the one On the Record watches, through the hand-over's proved core. That was checked by hand the same day: the recording arrived whole under its name, left no hidden copy behind, and On the Record transcribed it within a minute. The proved cores of a recording's life ([#8](https://github.com/gitdek/onair/issues/8)), of its pieces ([#9](https://github.com/gitdek/onair/issues/9)) and of the disk guard ([#10](https://github.com/gitdek/onair/issues/10)) are built, merged and released for the app to require. App now uses the durable session driver and pieces caller through its ordinary entry points (#49, step 4 of #26), with FIFO finishing, saved end acknowledgements, migration, retries and full 72-hour retention. `App.UseSessions` binds the same driver for integration tests; `App.OpenSessions` remains independent. App and the independent driver now call the pinned disk guard (#29). Still to come for milestone one: a retry menu item ([#27](https://github.com/gitdek/onair/issues/27)), asking when a recording runs long, carrying a recording on after a crash, and the milestone's own hand checks. Ahead of them, a first experiment from milestone three is built and was tried by hand on the owner's Mac, in a real meeting among other tries: Live Context, a panel beside the call. It transcribed the call, answered in about 3 seconds and showed what differed from the record, but in the meeting what it showed came too slowly and wasn't what the conversation was about. It now shows a card about each project, person or company On the Record knows as soon as it is named, tuned on a replay of that meeting. [`docs/PRD.md`](docs/PRD.md) is the spec, and [`SPEC.md`](SPEC.md) says what exists today and what was checked.

## How it works

[#56](https://github.com/gitdek/onair/issues/56) completes step 2 of #28: durable capture attempts, distinct openings, global piece numbers, original closure clocks and exact offsets now feed the capture-aware join. Replacement offsets include the lost open tail, and empty attempts do not count an earlier interruption twice. App saves its capture token and selected target before capture effects and bounds each fragment with its current opening at 64,000,000 bytes. Version-2 session and pieces records read version-1 recordings and imports with missing historical evidence explicitly unknown, preserving media and saved end text. The cores still own finality, omissions, retries and retention; delivery identity, filename and full 72-hour retention are unchanged. Automatic restart remains pending #28 work.

Capture timing uses wall clocks consistently across saves and reloads, including clock adjustments during capture. Already joined version-1 recordings can still deliver, replay saved ends and complete retention when their old opening is unavailable; missing evidence stays unknown and legacy media stays untouched.

Repair regressions cover wall-clock changes with monotonic readings, unavailable legacy openings across publication and retention cuts, and App's saved end replay. They also retain refusal of invalid timed capture metadata and unjoined recordings without opening evidence.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-it-works-dark.svg">
  <img src="docs/assets/how-it-works.svg" alt="While recording, picture and sound go to disk in short pieces that each play on their own, so a crash costs only the open piece. At Stop the last piece is closed, the pieces are joined, and the finished file is handed over whole." width="100%">
</picture>

1. **Record in pieces.** Picture and sound go to disk a few seconds at a time. Every closed piece is a small recording of its own, and nothing is held back for the end.
2. **Stop in a second.** Stop closes the piece that's open. A three-hour meeting stops as fast as a three-minute one.
3. **Join, then hand over.** The pieces become one file, which goes to the archive's folder under a hidden name and takes its real name only once it matches On Air's own copy byte for byte, never replacing a file that is there. On Air keeps its own joined copy and eligible pieces for the full 72 hours from delivery's saved completion time, then removes them at launch or Tidy, showing cleanup failures and retrying them later. Undelivered and unrelated files stay. A hand-over cut short anywhere carries on at the next launch, without a second copy.
4. **Come back from anything.** If On Air stops mid-meeting, the closed pieces are still there, and the next launch joins the readable pieces at the recording's saved target, with any omissions and their measured gaps reported. Unjoined legacy recordings select a recovered name once; already joined legacy recordings retain their pieces. The earlier path's hard-kill recovery was tried by hand. A power loss hasn't been tried yet, and picking the same recording up again, with the gap marked, is still to come.

The disk guard reads `statfs` space available to On Air on the spool's filesystem, rather than Finder's estimate including purgeable space. All units are decimal: 20 GB to start, a 10 GB reserve, and 64 MB at most for a complete piece, opening included. The core allows continuation at 10.128 GB and asks for one ordinary Stop below it or on a failed reading. Start refusals explain available space or measurement failure and the required 20 GB. Final-piece readings keep the stop latched; its nearly-full reason survives joining, delivery and recovery. Injected readers keep the same path testable without opening a lazy App. Automatic restart remains disabled until #28.

If a nonempty failed recording already had its end saved when recovery began, that launch keeps a retry pending while it shows the exact saved end, gaps included, and durably saves its acknowledgement. It then retries the join or failed or stopped hand-over without another launch or manual action, keeping the recording's identity, target name and media and reusing any joined file. Later success is a separate hand-over notice. A failed display or acknowledgement withholds the retry; a failed retry waits for another existing trigger. Failures whose ends are first saved during recovery also wait for another trigger.

On Air is the live side of On the Record, a meeting archive that turns each recording into something to play, read and search. Later milestones use that: while a meeting happens, On Air shows what the conversation connects to.

## The rules it holds

On Air is built with [Invariant](https://github.com/gitdek/invariant). The rules come first: a person ratifies what must always be true, and only then is the code written and checked against it on every pull request.

| # | Rule | How it will be held | Today |
| :-- | :-- | :-- | :-- |
| 1 | One recording at a time. A second Start is refused, and says so | Proved | App now uses the proved session core through its durable driver (#49), with acceptance, FIFO finishing and displayed end acknowledgement tested across interruptions |
| 2 | Every recording that starts ends one of two ways: handed over, or kept on disk with its error shown. None is dropped silently | Proved | App now uses the proved session core through its durable driver (#49), with acceptance, FIFO finishing and displayed end acknowledgement tested across interruptions |
| 3 | A closed piece is never changed or removed until its recording has been handed over | Proved | App uses the proved pieces core; removal waits for confirmed delivery and its full 72 hours, tested through fresh Apps |
| 4 | After any stop, crash or power loss, On Air can tell which pieces are whole, and loses at most the open one | Proved for the bookkeeping, tried by hand for the files | App now uses the pieces core's durable recovery; fresh-App fault tests include imports and publication boundaries. The earlier path's hard kill was tried by hand; PRD 3/4 through this path remain for a person |
| 5 | The archive's folder never shows a partial file | Proved, and tested on a real folder | Proved in the hand-over's core, which the app calls, and tested on a real folder with a kill at every step |
| 6 | Each recording is handed over once. A retry after a crash never leaves two copies | Proved | Proved in the same core, and tested the same way |
| 7 | On Air removes its own copy only after the handed-over file matches it byte for byte | Proved | Proved in the same core, and tested on a clock: the copy goes three days after the hand-over |
| 8 | It never starts without room to spare, and stops cleanly before the disk fills | Proved, and tested with a fake disk | App and its independent session driver call the pinned disk guard (#29): 20 GB to start, a 10.128 GB continuation line and a 64 MB complete-piece bound. PRD hand check 5 remains |
| 9 | A failed join never costs the recording: the pieces stay on disk while the join is tried again, a piece that can't be read is left out with the gap marked, and the archive only ever gets one file for a recording | Proved, and tried by hand | App keeps failed recordings, retries them at launch or RetryFailed, and joins later readable pieces with saved omission durations and one stable target. Choices.CanRetry exposes availability; the menu item awaits #27, and PRD 6/7 remain pending |
| 10 | Stop takes about a second, however long the recording ran | Tested, and tried by hand | Tested, and Stop was tried by hand |
| 11 | In the archive's folder On Air writes only its own files | Tested | Tested: the recording's name and its hidden one are all it asks for there |
| 12 | It records only between Start and Stop, shows that it's recording, and sends nothing off the computer | Tried by hand, with a test that the core has no network code | Built. The test for network code isn't written yet. Live Context speaks only to a loopback address on the computer |

**Proved** means a small model of the rule, which a model checker explores in every order of events at small sizes, crashes included, and Go code proved to follow that model. It covers On Air's own decisions. It doesn't cover macOS, the disk or the encoder, which is what the checks by hand are for.

## How it's built

One Go app in two layers, and only one of them makes decisions.

| Layer | What it does | How it's checked |
| :-- | :-- | :-- |
| **The core**, plain Go | Decides when to start and stop, keeps track of which pieces are whole, joins them, and hands the file over | Models and proofs for the rules, tests for the rest. The app calls the proved session, pieces, disk guard and hand-over cores; their callers have tests against injected space readings, a fake edge and real temporary folders. Builds and tests on any machine |
| **The edge**, cgo and small Objective-C files | Draws the menu-bar dot, captures the screen and the sound, and reports what happened | Tried by hand on the owner's Mac, on 14 November 2026. It does what the core tells it and decides nothing |

## Milestones

| Milestone | What it adds |
| :-- | :-- |
| **1. Never lose a recording** | The menu-bar recorder, pieces on disk, recovery after a crash, the disk and length guards, and the hand-over |
| **2. Stops when the meeting does** | Stops by itself when the call ends, names the recording, makes a lighter copy, and leaves a transcript beside the video |
| **3. Live context** | While a meeting happens, a panel shows the earlier moments, notes and open items the conversation connects to. The spec says [where it's headed](docs/PRD.md#where-milestone-three-is-headed) |

## Status

- [x] **Founding.** The spec's first cut, the rules for agents, the checks and the gate.
- [ ] **Milestone one.** Under way.
  - [x] The menu-bar recorder. It records the display, area or window a person picks, with its sound and the microphone mixed into one track, in pieces that each play on their own, joins them at Stop and recovers them after a kill. Checked by hand on the owner's Mac on 14 November 2026: recording with the microphone, Stop and playback, a hard kill and its recovery, a covered window, and an area of a display.
  - [x] The hand-over's core, proved and merged from [#1](https://github.com/gitdek/onair/issues/1), and released as `core/handover/v0.1.0` for the app to require. [#16](https://github.com/gitdek/onair/issues/16) had it end an attempt cleanly where its first model didn't go, released as `core/handover/v0.2.0`, which the app doesn't require yet.
  - [x] Asking for the microphone before a recording starts, and saying when it isn't heard ([#7](https://github.com/gitdek/onair/issues/7)). Checked by hand on 14 November 2026: macOS asked before the first recording, and that recording had the voice. A refused or silent microphone hasn't been tried by hand.
  - [x] Handing each recording to On the Record's folder through that core ([#11](https://github.com/gitdek/onair/issues/11)). Checked by hand on 14 November 2026: the recording arrived whole, and On the Record transcribed it.
  - [x] The proved core of a recording's life ([#8](https://github.com/gitdek/onair/issues/8)): one recording at a time, and every recording that starts ends once, handed over or kept with its error shown. Merged, and released as `core/session/v0.1.0`, which the app requires. App now calls it through the durable session driver (#49).
  - [x] The proved core of a recording's pieces ([#9](https://github.com/gitdek/onair/issues/9)): every closed piece is kept until its recording is handed over and three days have passed, through crashes and failed joins, and a failed join leaves an unreadable piece out with its gap recorded. Merged, and released as `core/pieces/v0.1.0`, which the app requires. App now uses the spool caller (#49).
  - [x] The disk guard's proved core ([#10](https://github.com/gitdek/onair/issues/10)): a Start refused without room to spare, and one clean stop asked for before the disk runs low. Built and merged by the factory, and released as `core/diskguard/v0.1.0`, which the app requires and now calls through the session driver (#29).
  - [x] Piece inspection and separate staging operations ([#36](https://github.com/gitdek/onair/issues/36)), now used by the separate pieces caller. Plain Go reads complete piece bytes before any write, checks box and sample bounds, and reports metadata duration independently of readability. Staging writes, publishes by a nonreplacing hard link and discards hidden remnants in separate steps; a prepared join can omit unreadable pieces, retain later fragments and preserve timestamps, bounding end-sized media and relocating sample addresses. Join destinations use their validated, cleaned paths. Tests use real folders, injected I/O failures, synthetic boxes and the original writer fixtures. App now uses these operations through the pieces caller; the core-free self-test remains unchanged; [`SPEC.md`](SPEC.md#piece-inspection-and-staging) describes the support and the Merger work for unavailable environment checks or missing originals.
  - [x] The independently tested pieces caller ([#41](https://github.com/gitdek/onair/issues/41)). It uses 21,600 slots and a cumulative interruption limit of three, keeps whole durable records before effects, recovers named outputs, saves omission manifests, waits for explicit or launch retries after failure, and retains pieces for the full 72 hours from delivery's saved completion time. Tests exercise the original writer bytes, save and I/O failures, recovery, retry, cleanup and independent recordings. It loads only supplied recordings with readable `pieces.json`; legacy recordings are left alone. [`SPEC.md`](SPEC.md#the-pieces-caller) describes its API and limits. App adoption is complete in #49; macOS checks remain for a person.
  - [x] The independent durable session driver ([#45](https://github.com/gitdek/onair/issues/45)), constructed through `App.OpenSessions`. It saves compact records, never-reused identities, capture selections and exact end words before effects; keeps capture responsive during FIFO finishing; cancels preflight and latches startup Stop; closes failed and interrupted capture without restarting; and drains recording ends before Quit. It recovers each pieces handle once, retries acknowledged failures at launch or explicit Retry with separate hand-over notices, and maintains the full 72-hour retention across relaunch. Incomplete session records and unreadable pieces records are refused without changing existing files. Fault tests cover saves, callbacks, delivery snapshots and acknowledgements. [`SPEC.md`](SPEC.md#the-session-driver) describes its API and limits. App adoption is complete in #49; unavailable Docker, network and macOS checks are Merger work for a person.
  - [x] Session and pieces App plumbing (#49, step 4 of [#26](https://github.com/gitdek/onair/issues/26)). Startup Stop is latched, microphone waits can be cancelled without capture, a new capture can run during FIFO finishing, and Quit drains finishes and displayed ends. Saved complete end words are acknowledged after display. Launch retries failed or stopped work; RetryFailed requests all of it without interrupting capture. Folder selection retries delivery with each in-flight destination preserved. Legacy import and retention recover across kills without rewriting named media.
  - [x] The disk guard caller ([#29](https://github.com/gitdek/onair/issues/29)): fresh spool-space readings before acceptance, after closed pieces and before subsequent capture attempts; one durable nearly-full Stop; final-piece delivery; and a 64 MB complete-piece bound. The real nearly-full-disk check remains for a person.
  - [x] Independent capture-aware join preparation ([#54](https://github.com/gitdek/onair/issues/54)). `Stager.PrepareCaptureJoin(dst, inventory, captures)` accepts explicit capture boundaries, each opening and rational timeline offsets supplied by the caller. It keeps the first opening, shifts compatible fragments without transcoding, preserves priming and gaps, omits unusable pieces with durations and reports an exact media endpoint separately. Publication and discard remain separate steps. The existing join API and original writer bytes are preserved. [`SPEC.md`](SPEC.md#piece-inspection-and-staging) describes the API and limits; #56 now supplies durable capture evidence; automatic resumption remains pending.
  - [ ] A retry menu item ([#27](https://github.com/gitdek/onair/issues/27)) and carrying a recording on after a crash ([#28](https://github.com/gitdek/onair/issues/28)).
  - [ ] Asking at two hours and stopping at four, and carrying a recording on after a crash.
  - [ ] The milestone's hand checks in [`docs/PRD.md`](docs/PRD.md#trying-milestone-one-by-hand), among them a 60-minute call, a power loss, a full disk and a broken join.
- [ ] **Milestone two.**
- [ ] **Milestone three.**
  - [ ] A first, experimental live panel ([#18](https://github.com/gitdek/onair/issues/18)): speech recognized on the Mac, and On the Record asked at its read-only door on the Mac. Built, and tried by hand on the owner's Mac. A first try heard almost nothing, since only one recognition runs at a time, so it now recognizes the two sounds as one. Since then it transcribed the call, and answers showed about 3 seconds after their question, but in a real meeting what it showed came too slowly and wasn't what the conversation was about. So now, when a project, a person or a company the archive knows is named, its card shows at once with what the archive's lists hold, and a few seconds later with a few short lines written on the Mac from the archive's notes, each checked and linked to its source; a standing card shows the owners' open items; and only a question that names something the archive knows gets an answer. Three cards at most, newest on top. Tuned on an offline replay of that meeting (`onair replay`), where a card about a name came 2 to 4 seconds after it was said, where before only a link to a related meeting came, a median of 44 seconds after it; its next try is on a call.
  - [ ] Two local models on the Mac: d1-2B's typed questions about the call, a decision and where it stands and a change of topic; and Qwen3 4B, which rewords each question for the archive's search, writes each answer from the archive's lines and checks what is said against them, with Go checking its citations, the figures its answers and cards give and the quotes of its checks before anything shows. Built, and tried by hand with Live Context on the owner's Mac: answers showed about 3 seconds after their question, and differences from the record showed. Whether the decision model's typed questions and their thresholds work on a call hasn't been checked.

The #29 tests cover fresh Start readings, continuation and final-piece boundaries, failed queries, cancellation, durable stop reasons and recovery, late readings from old captures, the complete-piece bound, actual spool statfs and the independent driver. Helper regressions cover resume/recovery readings, the stop latch and reader precedence. The reserve guarantee covers this recording's bounded pieces; other applications, joins and delivery copies also consume space. **Merger work for a person:** PRD hand check 5, the existing Mac tests and `onair selftest` before rebuilding the running app, plus unavailable Docker/network checks. These offline checks do not establish real disk-exhaustion or Mac behavior; record only results actually obtained. [`SPEC.md`](SPEC.md#the-disk-guard-core) describes the caller and remaining limits.

For #51, the offline factory format, vet, build and full-suite checks passed, along with all four pinned acceptance selectors for saved failed ends, launch retries and durable acknowledgement. The existing recovery, save-point, FIFO finishing, once-per-launch reconciliation and retention tests passed unchanged, including a recorder run without the added regression. The new regression confirms that a failure first ended during recovery waits for another retry trigger. [`SPEC.md`](SPEC.md#the-session-driver) records the test evidence.

For #54, the offline factory format, vet, build and full Go suite passed, together with all seven pinned native acceptance selectors. They cover exact multiple-capture timelines, measured interruptions, incompatible setups, decode-time growth and relocated sample addresses, malformed media and overflow, input/output failures, publication retries, and the original writer fixture hashes and exact single-capture bytes. The named regression files also cover edit compatibility, arithmetic limits, extended parent boxes and retained duration and endpoint timing when opening mismatches or invalid sample-description references omit a final piece, including a movie box longer than the expected opening. **Merger work for a person:** unavailable Docker/network checks, existing Mac tests and `onair selftest` before rebuilding the running app. Integrated multiple-capture playback belongs to parent step 4; this independent preparation API does not enable automatic resumption.

The #49 build's captured Linux format, vet, build and full-suite checks, and all 14 pinned acceptance selectors, passed as recorded in `tests.txt`. Mac checks are separate and outstanding. **Merger work for a person:** after checks and merge, before rebuilding the owner's running app from main, run `go test ./...`, `onair selftest` and a short recording that delivers whole without omissions on the Mac. Run PRD 3/4 through the cores without restarting capture, repeat PRD 1 for the changed writes, and record actual results. PRD 6/7 await #27 and 2 awaits #28. Run PRD 5 against the disk guard caller before rebuilding the running app. Unavailable Docker/network checks remain a handoff.

## Working here

For #56, the offline factory format, vet, build and full Go suite passed, together with all twelve pinned acceptance selectors. They cover durable capture timing and openings, retimed delivery, publication and save cuts, omissions, legacy bytes, invalid-record refusal, capacity and App integration. The existing spool suite also passed with the new regressions excluded. **Merger work for a person:** unavailable Docker/network checks, existing Mac tests and `onair selftest` before rebuilding the running app. Automatic restarts and integrated multiple-capture playback checks remain pending #28 work.

```bash
go vet ./...
go test ./...
tools/check-format
go run ./cmd/onair selftest       # on a Mac: made-up picture and sound through the real writer, no permission asked
go run ./cmd/onair replay -as NAME TRANSCRIPT.json   # on a Mac: a transcript through the live side, kept in On Air's own folder, never here
tools/build-app                   # on a Mac: builds On Air.app into build/
python3 docs/assets/generate.py   # redraws the README's graphics
```

Every change starts as an issue and goes through a pull request and the gate. [`AGENTS.md`](AGENTS.md) has the rules for coding agents.
