# End a hand-over cleanly when a taken name is freed, or its copy goes before it has its name

Issue #16 in gitdek/onair, opened by @gitdek.

Project: core/handover

The hand-over's core, from #1, decides each step of handing a recording to the folder On the Record watches, and its caller, `internal/delivery` from #11, carries each step out. There are two places the core's model doesn't go, and the real folder can still take a hand-over there. In each, the caller has no true answer the core accepts. So the hand-over stops and keeps On Air's own copy, and it stops the same way at every launch and folder pick after that, whatever folder is picked, while the menu says On Air can't carry it on by itself. Nothing is lost, and nothing more happens either.

1. **A taken name that is freed.** While the copy is made under its hidden name, a file takes the recording's name, so giving the copy its name finds the name taken. The core then has that file compared. If the file is gone by then, the comparison finds nothing under the name, and the core stays where it was and asks for the same comparison again, because in its model a name that is taken is never freed.
2. **A copy that goes before it has its name.** The copy is made and found the same, and before it is given its name, it is removed from under its hidden name, by a person, a cleaner, or the folder being swapped for another at the same place. Giving it its name has no answer for "the copy isn't there". The answers it takes are: done, the name is taken, the folder is gone, and the disk is full.

What must be true after the change:

- In both cases the attempt ends, rather than staying where it is, with On Air's own copy kept and a reason that says what happened.
- A hand-over that ended that way is carried on as one that failed today: at the next launch and when a folder is picked, removing first what the attempt left under the hidden name, and making a new copy.
- Every rule the core holds today still holds, through crashes and repeated steps: the copy takes the recording's name only once it was found the same, and at most once; nothing is copied again once the copy has its name; On Air's own copy goes only once the folder holds the recording and the time to keep it has passed; in the folder, only the hand-over's two names are asked for; and a file under the recording's name that isn't the hand-over's is left as it is.
- A hand-over that was started still ends, handed over or failed, unless it is interrupted for good.
- The model lets the folder do both things: free a taken name while an attempt is under way, and remove the hidden copy. A comparison of a hidden copy that isn't there finds it not the same, as the caller answers today.

**The question to settle first.** How each case ends.

1. **The attempt fails, with a reason of its own,** such as "the name was freed" and "the copy went". The caller tries again as it does for a folder that was gone. An attempt can't go round in a loop while names come and go, and whether to try again at once stays the caller's choice.
2. **The attempt goes back a step.** A freed name sends it back to giving the copy its name, and a copy that went sends it back to copying. It finishes sooner, without waiting for a launch. But a name that keeps coming and going could keep an attempt going round, so the model would need a bound on it, or an assumption that the folder settles.

Recommended: 1. It is the smaller change, it keeps the promise that every attempt ends without a new assumption about the folder, and a retry already does the cleaning up the second option would add.

Whichever is chosen:

- Records kept by `core/handover/v0.1.0` must still be read the same. The app keeps the core's values in `handover.json` as numbers, so a new reason or answer goes after the existing ones, never between them.
- The core gets a new tag, `core/handover/v0.2.0`, on a commit the gate verified, and the app moves to it in a change of its own, which takes out the caller's two stops and says the new reasons in the menu.

Could be settled in the same change, or left for later: a folder that refuses a step for good, such as one On Air may not write to, a read-only disk, or a disk without hard links, as exFAT and many network shares are. Only a folder that is gone or full can end an attempt today, so such a step stays outstanding in that folder at every launch, even after another folder is picked. An answer that ends the attempt for that reason would let the next attempt go to the folder picked then.

Mistakes worth guarding against:

- Answering a freed name as the same file, which counts a recording as handed over when nothing holds it, or as a different one, which calls the name taken.
- Making a new copy within the attempt without removing what is under the hidden name first.
- Giving the recording's name to a copy that wasn't found the same.

Out of scope here: how the caller copies and compares, and the menu's words.

## Decided

- **F1. When a taken name is absent at comparison or the hidden copy is absent at publication, should the attempt fail immediately or recover within a finite shared retry limit?** A. End the attempt with a distinct name-freed or copy-gone failure, keep the original, and leave a new attempt to the caller (recommended). (decided by @gitdek: https://github.com/gitdek/onair/issues/16#issuecomment-7011552955)
- **F2. Should this amendment also end an attempt when the folder permanently refuses a step, such as a permission, read-only-disk or unsupported-hard-link error?** B. Accept a permanent folder-refusal answer that fails the attempt with its own reason while keeping the original and allowing the existing retry path. (decided by @gitdek: https://github.com/gitdek/onair/issues/16#issuecomment-7011552955)

## Discussion

**@gitdek:**

Keep everything in this proposal, and add two statements.

1. The known bug `FreedNameAsSame`, as both F1 alternatives had it: when the comparison of a taken name finds nothing under it, the hand-over is counted as handed over. It must break `SuccessHasEvidence`. It is the first mistake this issue names, and the costliest: On Air's own copy would be removed three days later with nothing in the folder.
2. A witness that a refusal at publication, after the copy was found the same, ends the attempt with the folder-refused reason and On Air's own copy kept. It's the only step a disk without hard links refuses: on exFAT and FAT a hard link fails with ENOTSUP and every other step works. The current witnesses reach a refusal only at the first comparison and at the copy.

Nothing else changes.
