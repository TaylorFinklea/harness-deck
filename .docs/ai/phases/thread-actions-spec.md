# Thread in Harness Deck: act on what you read

Status: approved by the owner on December 30, 2026, for milestone 1 on a local branch, without merging, releasing
or installing. Milestone 1 was merged into main on January 1, 2027, and is in no release yet. Milestones 2 and 3 wait
for their own go-ahead. Written from an architect plan, a review by the other model family and transport tests in
throwaway sessions. What milestone 1 does differently is at the end.

## What the owner asked for

1. On any item, including board and report entries, I can say it's done or correct it right where I read it.
2. That feedback is still there after reopening, changes the next briefing, can be undone, and newer conflicting
   evidence brings the item back.
3. I can turn an item into an editable question or job and send it from Thread to the right running agent, or copy
   it when that isn't possible.
4. It keeps the restrained dark look, project-first lists, linked timeline and keyboard-first use.
5. It gives me nothing to maintain: no assigning, scheduling, tagging or filing.

Decided: send from Thread, build into Harness Deck, pinned leads only, notes go to the model step while an item is open.

## How sending works: Codex's own queue, no typing

`codex queue --thread <id> --message <text>` hands a message to an existing session. Tested with Codex 0.180.0,
an empty home, no login and a fake local model, in sessions with their own server (`--no-daemon`), which is how
the pinned leads run, and partly with the shared server.

| Case | Result |
| --- | --- |
| Idle session | Arrived once, 9 seconds later |
| Busy session, three messages, two of them identical | All arrived, in order, after the work |
| 1,773 characters, and line breaks | Arrived whole |
| Approval prompt on screen | Prompt untouched, command not run, message held |
| Prompt refused by the owner | Held until the owner's next message, then delivered |
| Unsent text in the input | Not touched |
| Closed session | Accepted, then delivered by itself when the session was reopened |
| Unknown session | Refused with an error |

For contrast, Return pressed on a surprise approval prompt approved the command. No check before it can rule that
out, so Thread never types and never presses a key. It needs no Rex, no pane and no look at a screen.

What follows from it:
- Accepted by Codex is not delivered. Thread says Waiting until the message is found in the conversation.
- There is no documented way to take a message back. Before sending, Thread checks that the lead is running and its
  last turn has ended. If not, it offers Copy. If the lead gets busy in that moment, the message waits its turn.
- The command shows the text in this Mac's process list for a moment. The build first tries Codex's app-server
  connection over standard input instead (`thread/queue/add`, a trial that is not on `main` had such a client in `internal/codexapp`).
- Not tested: a real lead, any other Codex version, a session in a different account folder.

## Trust

- Thread is off by default. When it is off there is no listener, file or button.
- Its own listener on 127.0.0.1 with a random port. It is on none of the dashboard, `0.0.0.0`, phone or peer routes.
- Opening it: `hdeck thread` or the Dock app asks Deck over a Unix socket that only this account can open. Deck
  writes a private one-time page that carries the code and opens that file, so no key appears in a command line
  or in output. The page swaps the code for a token kept in that tab. Every private read and every change needs
  the token, the exact Host and the exact Origin. A code used twice is refused and other tabs keep working.
- Text from conversations, boards and reports is shown as plain text under a strict content policy.
- Not stopped: a program that already runs under the owner's account. It can run `codex queue` by itself today.
- None of the trial's consent carries over. The owner consents again, in the product, to the served page, to
  sending per lead, and to notes in the model step.

## Rules

Feedback
- One dated record per act, separate from the board, report or lead. It never edits theirs.
- Every source-backed item has Done and Correct, including holds, planned entries and closed Deck questions. The
  prototype leaves Done off holds, which is wrong.
- An act is bound to exactly what was shown: every board copy it stood for, with revisions, and the checkout is
  named when a project has several. If something changed, nothing is saved, and the typed words are kept.
- It comes back when its words, state or due date change, the lead raises it again, or a newer failure
  contradicts it. A new board date alone is no news. A reworded entry is shown with the earlier feedback and is
  not closed by it.
- An answer never closes an item by itself. It is shown on the item, and Done is one key.
- Undo is its own act. A message found in the conversation cannot be undone.
- Notes, snapshots, message texts and undo history all go 7 days after the item leaves the lists. Only an
  identifier and a revision stay, so the item does not return. Withdrawing a project removes all of it.

Messages
- Attempts are saved before anything is sent, one at a time per lead, and never repeated by Thread.
- A short visible reference ends each message. A message counts as seen only on a new user event in the expected
  conversation, after the reader's identity and rollback checks. The answer must be in the same turn.
- Anything unclear says Unknown and stays in Needs you. The owner can let go of it, which claims nothing.
- Drafts say who said what. No board order and no private note is added unless the owner turns it on in that draft.
- A copied message for a session that is not pinned cannot be followed, and Thread says so.
- Only an observed board change counts as a board change. Answer in Deck appears only for the exact report read.

Model step
- Notes are a section of their own: the owner's account, never an instruction, approval or proof.
- A new note, an undo or a settled item makes the next briefing due, also when no source changed. A result that
  started before such a change is dropped.
- Report items, messages made from them, settled notes and the replies to those never enter the packet.

## Milestones

Each is usable by itself, tested on a separate Deck with invented projects, and reviewed before its first commit
by both model families, because each touches private text or security. A product review with a demo closes each.

1. **Act on a briefing.** Thread opens from Deck. Reading, Done, Correct, Bring it back, Undo, items that return,
   and editable messages to copy. Bring over `internal/threadsource` and the needed parts of
   `internal/threadtrial` as `internal/thread`, not the whole branch. Add turn state to the reader.
   Done when lines 1, 2, 4 and 5 hold on one real briefing across a restart and a second check, copying works with
   the real clipboard, and a phone finds nothing.
   Hostile tests: wrong Host, Origin and token, reused and old codes, proxy headers, a server squatting on the
   port, script in titles, two tabs, a stale item, a crash while saving, deletion and withdrawal.
2. **Send.** The Send button for pinned leads, waiting and unknown states, answers on the item, and Use this
   conversation when a lead has started a new one.
   Done when invented sessions pass every case in the table plus a stop and restart at each step, double clicks
   and two tabs. Then one real message to one lead the owner picks is sent from Thread, seen and answered.
3. **Notes shape the briefing.** The model step with notes, a preview of the exact text, and limits that do not
   need regular care. Done when one real correction visibly changes the next briefing.

Not in this plan: phone and other computers, Claude Code sessions, opening Thread from the dashboard page,
automatic settling, background checks.

## Risks

- Codex changes often. The reader accepts 0.178 to 0.180 and sending is tested on 0.180.0 only. After an untested
  update Thread reads less and offers Copy until Deck is updated. This will be the main annoyance.
- `codex queue` is young and its behavior is not promised. The tests above become part of the suite.
- The rules will sometimes bring back too much or too little. Both voices are shown, and Undo is one key.
- The reader refuses some conversations. Such a lead stays copy only.

## Review of the first plan

Adopted: no key presses after a check that can go stale, launch without a readable key, no look at terminals,
honest delivery states, stricter reply matching, report and settled text kept out of the packet, feedback that
makes a briefing due, retention for every text field, binding to the exact sources, a full action matrix, and
three milestones in place of eight.
Rejected: dropping `codex queue`. The review had only its help text to go by, and the tests above answer the
objections, except that a message cannot be taken back.
This revision itself has not had a second review.

## What milestone 1 does differently

- **Turn state** of a session comes with milestone 2, where it is first used.
- **Opening** is `hdeck thread` only. The Dock app is not wired to it.
- **What no longer comes back.** After Done, an entry that its board then marks done, or a question that the owner
  then answers in Deck, stays closed, although its state changed. It agrees with the owner.
- **Answers.** An answer recorded in Deck closes that question by itself. Nothing else does. A request that a result
  may already cover stays on the list with that remark.
- **Retention.** Open entries that were there at the last check stay up to 8 weeks without a check, not 7 days, so
  that a holiday does not empty the lists.
- **What you say after an item was closed**, such as a message copied about it, stays 7 days from then, and not 7 days
  from the closing. The consent text and the guide say so.
- **Answers to other words.** Since `thread-answers-and-reports-spec.md`, Deck keeps with each answer what it was given
  to. Then those words alone decide, and a question with other words waits again. For an older answer only dates are
  known: if it may be from before the words changed, the item is unclear while its report asks it. Once the report does
  not ask it any more, only what is in Deck then counts: with an answer the item is settled, and without one it stays
  unclear, as for every question that is dropped.
- **Answer in Deck** carries a fingerprint of the file and the question. The report page of the dashboard refuses the
  link, and an answer sent from the page it opened, if that does not match any more.
- **Unsaved words** are only in the page. The browser asks before they are lost. A reload does not bring them back,
  because browser storage outlives Harness Deck and another program could then answer on that port.
- **Reports** were read only where they are saved in the project's folder. The owner has since decided to allow Deck's own
  report folder as well, for the names that they give. `thread-answers-and-reports-spec.md` replaces this point.

## Color, January 1, 2027

The owner asked to see it in more projects, to live with it, and for more color and life, because it was "very mono".
This replaces point 4 above as far as the restrained look goes. Projects first, linked timelines and the keyboard stay.

- **A project is a thread with a color of its own.** Its tile, header, selected row, reading pane, filled button and
  timeline all take their tones from that one color, so moving to another project changes the page. The name is always
  next to it, and each color has its own sign. The color is saved with the project, because it is how you find it again.
- **Kinds have other colors**: amber waits for you, violet is unclear. They also differ in shape.
- **Linked records are joined by a drawn curve** from the record you came with. That is the one bold thing. It is drawn
  once, and not at all with reduced motion.
- **Twelve projects** in place of six, because there are twelve colors that can be told apart. The saved file may be
  8 MiB in place of 4.
- **No conversation is no gap.** Leaving it out is the owner's choice. With more projects nearly each of them had a gap
  mark for that, which hid the real ones. **What is read** still says so.

The other model family reviewed it in two rounds. Adopted: the curve keeps the record you came with after that is closed,
it follows rows that move while you write, lighter gray words on colored rows, a visible focus ring on filled buttons,
the project list and the filters keep what you chose in sight, and the saved color. Rejected: linked records for
addresses saved by an older build, because every start has a new port and a one-time opening page, so none can be opened.
