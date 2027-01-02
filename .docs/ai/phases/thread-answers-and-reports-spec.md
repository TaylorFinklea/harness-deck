# Plan: answers keep their wording, and Thread reads Deck's own report folder

Status: approved by the owner on January 1, 2027, with the three picks at the end. Built, and merged into main the same
day. It is in no release yet. It was based on `feature/thread-actions` at 15a2396.

## Order

Three parts on `feature/thread-actions`, each reviewed. They were planned to be reverted one by one. Repairs that came
later (`c1eb148`, `2018dc7`) touch more than one of them, so that is no longer possible without work by hand:

1. **1a**, answers keep their wording, in all of Deck. It works the same with Thread off.
2. **1b**, Thread uses the saved wording.
3. **2**, Deck's own report folder in Thread.

The owner may already use today's build on one real project (a trial of its own, apart from their Deck). None of the three
removes or renames a saved field of Thread, so what the owner said there stays.

# Change 1: answers keep their wording

## Every path, checked in the source

Only two places write an answer. Both go through `respond.RecordIf`.

| Path | Today | Change |
| --- | --- | --- |
| Report page, also in the phone web app: `handleRespond` | Takes the id and value, whatever the page showed | The page sends a fingerprint of the question. Other words: 409, nothing saved |
| Peer API: `peerReport` (iPhone app, and the desktop's Hosts view) | `version` already covers every word of the report and its answers, checked under the lock | No new request field. The host saves the words itself |

These read answers, and mostly treat "an entry under this id" as "answered":

| Reader | Where |
| --- | --- |
| Report page and its "unanswered" banner | `render.buildPage`, `renderBlock`, three templates |
| Open counts: inbox, title, `/api/reports`, `list_reports`, peer inbox | `store.loadEntry` |
| Web push, Slack and webhooks | `currentAskDigests` |
| Native banners and their targets | `reportTargets` |
| Peer text, peer questions, second-answer check | `peerReportText`, `checkPeerAnswer` |
| History in Projects | `buildHistory`, `historyRow` in `aggregator.js` |
| MCP | `get_responses`, and `loadAnswers` in `publish_report` |
| Thread | `checkoutsource.report` |

No change: push and iPhone banners only open a page, the CLI cannot answer, the notify command and the live `response` event
only pass on the new answer, and `/api/agents/…/answer` types into a terminal.

## What is stored

The words, as a copy of the question as Deck understood and showed it:

```jsonc
"ship": { "block": "ship", "value": "approved", "at": "…",
          "asked": { "type": "approval", "id": "ship", "prompt": "Ship 1.4?" } }
```

- It covers the whole block: type, id, title, pills, prompt, mode, options and both sides with their points, in order. It
  does not cover the rest of the report (question 2 below).
- It is written from the decoded question, in one fixed form, and compared in that form. The raw text will not do: `prompt`
  and `Prompt` in another order give the same fingerprint today and show other words. This form moves to `manifest.Asked`,
  and Thread's seals use it too.
- No digest is stored. The file stays `version: 1`, because the field is optional.
- Two questions with one id, which `hdeck validate` already refuses, cannot be answered: 409, "ask the agent to fix the
  report". Today the answer lands on both.
- **Size:** the current answer always keeps its words. Superseded answers keep theirs while the file stays under 200 KiB,
  and the oldest lose them first. Thread's limit for the file rises from 256 KiB to 2 MiB, above the largest report. Saved
  words are never sent to Projects, or to the phone except for the one earlier answer that it shows.

One rule in `respond`, used by every reader above:

- `File.For(report, id)` returns the answer and one of three states: **counts** (same words), **other words**, or **not
  known** (no words saved).
- Not known counts as an answer if the report does not wait any more, or if its file was not written since the answer.
  Otherwise Deck asks once more (question 3 below). That covers answers from before this change, and an older Deck or an
  agent that drops the words, which cannot be prevented.
- `File.Open(report, block)` says if Deck should count and announce a question: there is no answer, or the report is
  `awaiting-review` and the answer does not count. A finished report that an agent rewords does not come back.

`RecordIf` gets the words from its check, which runs under the lock, and fails without them. `Record`, which only tests call,
goes. If an agent overwrites the report between check and save, the saved words are still the ones the owner saw.

**Notifications:** the watcher remembers id and words of what it announced for a report, not only the id. New words are
announced once. Going back and forth between two wordings, or publishing the same again, announces nothing more.

## Old and new together

- **Installed iPhone app, or a Deck of another version in Hosts:** works unchanged. The peer request gets no new field,
  because hosts refuse unknown ones. So it gets a type of its own, as it shares one with the report page today.
- **A page that was open during the upgrade** sends no fingerprint and is refused until it is reloaded. Saving its answer
  would claim words that nobody checked. Our own tests that post directly need the field.
- **An older Deck that writes to the same file** drops all saved words in it. They are then not known. Each host has its own
  files, so this needs a rollback or a second build on one computer. `CONTRACT.md` and the guide say so.
- **A typo fix in an answered question** of a waiting report asks again: one notification and one press, with the old answer
  and words beside it. If the agent puts the old words back, the answer counts again. `publish_report` tells the agent
  which answered questions it just changed. Changes outside the question cost nothing.

## What the owner and the agent see

- **Refused:** a line under the buttons, not in them: "Not saved. This question changed after you opened the page. Copy what
  you typed, then reload." What was typed stays. This also fixes a fault on the Thread branch, which I confirmed: after a
  refusal the button read "approve — not saved, …", and the `n` key pressed it. That is fixed since in 15a2396.
- **Answer to other words:** "Earlier answer: approved, Dec 30. It was given to other words, so it does not count." Below,
  a folded "What it said then" in plain text. Then the normal buttons.
- **Lists:** the question counts as open again. History reads `ship → approved · to other words`. Its data gets
  that flag, and not the saved words.
- **Phone:** the text says the same, and the question is offered again. No app update.
- **Agents:** `get_responses` gives every answer a field `counts` (`yes`, `other-words`, `not-known`), and not only a note. The
  live event and the notify command only say that an answer came in, so agents are told to read it afresh from that report
  before they act. `CONTRACT.md`, `docs/PUBLISHING.md` and the MCP instructions say so, and ask agents to put what is being
  approved into the question itself, to leave answered questions alone, and to use a new id for a new decision.

## What Thread does with it (1b)

- In `checkoutsource.report`, if words are saved, only they decide. Same words: answered, whatever the file's date is. Other
  words in a waiting report: open, under Needs you, with Answer in Deck. This is tested before "the answer is not one this
  question offers", or changed options end up as Unclear.
- **A question that is not there any more:** today any answer under its id settles it. Now `Report.Answered` carries the
  words too, and only an answer to the words that Thread last saw settles it. Without that, an answer to A could settle B.
- **Without saved words, nothing gets looser.** All of today's caution by file dates stays for those answers. If Deck asks
  once more, because the report was written since, the item is Unclear here too, and not answered. An earlier draft
  deleted that code now. It can go later, once no such answers are left, and a test shows that nothing else needs it.
- The `?thread=` check on posting stays beside the new fingerprint. It also stops an answer that would go to another copy of
  the report, or to a second question with the same id. Another question on that page can be answered, if its own words
  are the same.
- `docs/THREAD.md` and the spec lose the two limits that this closes.

## Files, work and tests

**1a:** `internal/manifest/asked.go` (new), `internal/respond/respond.go`, `internal/store/store.go`,
`internal/server/{server,peerapi_reports,native_targets,push,projects}.go`, `internal/render/render.go` and `blocks.tmpl`,
`internal/assets/{respond,aggregator}.js` and a little CSS, `internal/mcp/{tools,resources}.go`, `CONTRACT.md`,
`docs/PUBLISHING.md`, `AGENTS.md`, `tests/{browser,publishing,upgrade}.py`.
**1b:** `internal/checkoutsource/{collect,read}.go`, `internal/thread/observe.go`, `internal/server/thread.go`,
`docs/THREAD.md`, the spec.

Order: failing tests, `manifest` and `respond`, writers, readers, page, MCP, documents, then 1b.

1. *Fails today:* approve, reword the question, give the file an older date. Page, inbox count, push, native target, peer,
   Projects history (also offline) and MCP must all say that it is open. One test walks the whole reader table.
2. *Fails today:* open a page with two questions, change one, answer it: 409 and no file. The other one is accepted.
3. *Fails today:* `prompt` and `Prompt` in both orders do not match each other. Order of options, one point of a side, a
   title: each counts as changed. Layout of the file does not. Two questions with one id: refused.
4. No fingerprint: refused. Peer answer without one: saved with its words. Peer request with one: still refused.
5. A file from before: a finished report, and a waiting one that was not written since, stay answered. A waiting one that was
   written since asks once, and then never again for the same words.
6. Reword, then restore: counts again. Reword in a finished report: not counted, not sent.
7. Real watcher ticks: reword, restore, reword again, publish the same twice, another open question beside it, a restart.
   Each wording is announced at most once per run of Deck.
8. Twenty earlier answers to a 52 KiB question: the file stays within its limit, and Thread still reads every answer.
9. Browser: type a note, change the question, press a button. The line appears, the note stays, `n` does not approve.
10. Upgrade script: the old build **writes** a second answer into the new file, and the new build then says "not known".
11. Thread: all of today's cases stay as they are for answers without words, and again with words saved. An answer to A does
    not settle B after B is gone. A page opened for A cannot answer B after A changed.
12. A state file from today's build, with a done, a corrected and a returned item, opens with all three as they were.

Checks: `gofmt -l .`, `go vet ./...`, `go build ./...`, the touched packages, then `go test -race ./...` once, and
`browser.py`, `browser_hosts.py`, `publishing.py` and `upgrade.py` from `tests/`. No Swift code changes.

**Undo:** revert 1b, then 1a. Saved files stay readable, but the older build drops the saved words with its next answer.

**Risks:** a forgotten reader (test 1). Agents that often reword answered questions cause more questions (the
`publish_report` note). Agents that ignore `asked` can act on an old approval, as today.

# Change 2: Deck's own folder in Thread

## Which reports belong to a project

The owner names it when they add the project:

```sh
hdeck thread add --name Garden --checkout ~/git/garden --deck-reports garden
```

`garden` is the project name that Deck shows on those reports. The flag can be given up to three times. Thread opens only the
folder `garden` in Deck's report folder, and uses only reports there that also call their project exactly `garden`.

If the flag is left out and Deck's folder has one with the same name as the checkout, `add` says so and prints the flag to
use. It looks for that one name, shows no other and opens no report. To get the spelling right, it goes through the names in
Deck's folder: on a Mac, `Garden` opens `garden` too, and then no report there would match.

| Case | What happens |
| --- | --- |
| No folder of that name | `add` says so and saves nothing. Checked by name only, before the yes |
| A report there names another project, or none | None of its words are kept. "What was read" counts it as not used |
| A report for this project in another folder | Not seen. Deck's own tool always writes to the right one |
| Two real projects use one name | Their reports cannot be told apart. The consent text says so |
| Two Thread projects name the same folder | The second is refused, as for a shared checkout today |
| An agent wrongly used this name and folder | It shows up as a Deck report of this project. The owner can correct it |

The name is not guessed from the checkout: agents use other spellings, and a worktree's folder has another name.

## Consent

- The folder is a source of its own, with its path, disk identity and permission, like a checkout. So taking it back and
  deletion use code that exists and is tested.
- The text before the yes gets one entry, with the real path:

  ```
    /Users/you/.harness/reports/garden
      Deck's own folder for reports that name their project “garden”, with your answers.
      Every report in it is opened to see which project it names. Only those that name “garden” are used.
      If another project uses this name too, its reports show up here as well.
  ```
- **People who already added a project:** nothing new is read, also after an update. "What was read" says: "Reports in Deck's
  own folder are not read. To include them, add this project again with --deck-reports and its name in Deck."
- **Turn it down:** leave the flag out, or do not type yes.
- **Take it back:** add the project again without the flag. The command lists that folder, and after a yes deletes what was
  kept from it. `hdeck thread list` shows the folder.
- NAME is one plain folder name, without a slash, a leading dot or a link. What the text showed is what is added: the
  folder's identity is taken before the question and checked after the yes, and at every check.
- **If Deck's report folder lies inside the project,** through a custom `central_dir`, the project's own reader now skips it.
  Today it would read all of it, with reports of other projects, as part of the checkout.
- If `central_dir` changes later, Thread does not follow it. It reads the agreed folder, or says that it is missing.

## Reading

- The same careful reader as for a project: no links below the folder, no files with a second name, 1 MiB a report,
  200 reports, 4 levels, 15 seconds. Deck's folder itself may be reached through a link, which is resolved once and shown.
  The project folder in it may not be one.
- Run names there are free text, so Thread takes the 200 reports with the newest file dates, not the last names. If there are
  more, it says so, and does not call an old one gone.
- Broken, unreadable or refused files are named as a gap, as now. The others are still read.

**In both places:** Deck shows the copy in its own folder and hides the one in the project. Thread does the same for the same
project and run, and notes it. If Deck's folder could not be read at this check, the project's copy is marked as unchecked
instead of shown as the only one. If the owner had closed the project's copy before, Deck's copy shows once more.

**Links:** `threadReport` takes the report folder instead of the checkout and compares the real path, as now. A link exists
only if Deck shows that very file.

## Files, work and tests

`internal/checkoutsource/{collect,read}.go` (read a report folder without a board, newest first),
`internal/thread/{state,app,observe,coverage,view}.go` (new kind of source, hidden copies, texts that say "checkout"),
`internal/server/thread.go`, `cmd/harness-deck/thread.go`, `docs/THREAD.md`, the spec, their tests.

Order: reader, source and consent, hidden copies, links, documents.

1. *Fails today:* an open question in Deck's folder appears after `add` with the flag and a check, with a link that opens it.
2. Without the flag, no word from that folder is in the saved state or on the page, also with a state file from before.
3. A count of every file that is opened shows none outside the named folder, with a sibling that also names `garden`.
4. Each row of the table above, and the consent text.
5. Take it back: its words, and what was said about them, are gone from the saved file, also if a check runs meanwhile.
6. Both copies, the project's still open and Deck's answered: one answered item. Again after a failed read of Deck's folder.
7. 201 reports: the newest 200, and a gap. Linked run folder, linked file, second name, broken JSON, 2 MiB: gap, rest read.
8. *Fails today:* Deck's folder inside the checkout, without the flag: not one file in it is opened.
9. The folder is swapped for another one, or for a link, while the question is open: nothing is added.

Checks: as above, then a run on a separate Deck with invented projects.

**Undo:** first add the affected projects again without the flag, then revert. An older build refuses a state file with the
new kind of source, and then only `hdeck thread remove --all` helps.

**Risks:** the first check can bring up many old open questions. They are open in Deck too, and end in both when the report
closes. A shared name mixes projects, and only the consent text guards against that.

# Left out, and why

- Fingerprint of the whole report: every progress update would void an answer.
- Judging if an edit was only a typo: Deck would guess about consent.
- Wording for old answers: nobody knows it.
- Searching the whole folder for a project's reports: it would read other projects without consent.
- A switch on Thread's page: the command already asks for consent.

# For the owner to decide

1. **Should any edit to an answered question ask you again, even a typo?** Pick: yes. It costs one press, and an approval
   never stands for words you did not see. Otherwise Deck would only mark the answer and keep it.
2. **Is it enough to cover the question itself?** If the report says "Approve?" and the plan above it changes, the approval
   still counts. Pick: yes, and tell agents to put what you approve into the question.
3. **What about answers from before this change, whose words nobody saved?** Pick: they stay, unless their report still waits
   and its file was written since you answered. Then Deck asks once more. Any progress update also writes the file, so a few
   old questions can come back once. Stricter: ask again for all of them in waiting reports. Looser: never ask.

# What the review found

GPT-6.3 Astra at high effort, one round, seven must-fix findings, each checked in the source.

- Adopted: one fixed form for the fingerprint, and no answers for shared ids. Words dropped by an older writer are "not
  known". Thread keeps its check on posting, and compares words for questions that are gone. Deck's folder inside a project
  is skipped, and the folder is pinned through the question. Notifications by words, `counts` for agents, the peer's own
  request type. A limit for the size of the file.
- Adopted from the optional ones: one branch instead of two, no saved list of hidden copies, a hint with the folder's name.
- Rejected as must-fix: Deck's list does not notice a changed question if the file keeps exactly the same time, to the
  nanosecond. True, but the page and the check on saving read the file itself, so no answer goes wrong. Only the count in the
  list is late until the next change. It is named as a limit.
- Kept although the review would defer it: newest reports first in Deck's folder. Run names there are free text, so today's
  order could leave out the newest question without a word about which.

## What the reviews of the code found

Change 1a, GPT-6.3 Astra at high and Opus 5.6 at medium effort, one round each, every finding checked in the source.

- Adopted: an answer under an id that two questions share does not count. The phone's text has the pills, which are part of
  what an answer is given to. Answers that cannot be read for a moment announce nothing, and keep what waits for the phone.
  An earlier wording is announced again if another one was answered since. `publish_report` also names answers whose words
  are not known. Within one second, the oldest answer loses its words first. `w` opens what a question said then. Thread
  keeps what the owner said about a question whose fingerprint was made in the earlier form.
- Rejected here, because both were so before, and have a scope of their own: HTML that an author writes can end its own
  frame and place a button that answers. Whoever can write the report can also write the answer file. And a report page
  takes an answer although the file beside it is from another run. Such an answer now only counts for the very same words.

The repairs of 1a and change 1b, again both reviewers, one round.

- Adopted: what the owner closed stays closed after the update, also if Thread was not used for over a week. A question that
  comes while the answers cannot be read is announced once they can. An answer without words that Deck does not trust is not
  taken as an answer by Thread either, also at its first check. A finished report never shows the answer to a shared id as
  one to either question, and the phone takes none. A phone page from before the update has to be loaded again, because its
  text did not have the pills. A newer answer between two looks is news too.
- Rejected: a page that Thread opened takes an answer to another question on it. That is so on purpose, see above.
- Left as a limit: a question from before the update whose raw text has parts that Deck does not show, such as an empty
  title, answered after it and dropped before Thread's next check, can end as Unclear, and as answered with other words.
  Only a state that the unreleased build of step 1 saved can have such a question.

The repairs of both, and change 2, again both reviewers, one round.

- Adopted for the answers: a start of Deck while the answers cannot be read does not announce what was open already. Thread
  does not take an answer without words for a question that is gone, if Deck does not trust it. The phone's text no longer
  says "Answered" to both of two questions with one id.
- Adopted for Deck's folder: a folder that is or was Deck's own inside a checkout stays apart for good, also after
  `central_dir` changed or the folder was taken back. Thread saves its place for that. A new `central_dir` inside the folder
  that was agreed to is not read either. A copy that left Deck's folder does not hide the checkout's copy. Two files of one
  run put the checkout's copy in doubt. A report that moves to Deck's folder shows once. A report that clearly names another
  project hides nothing, so it does not keep gone reports alive. Taking a folder back also removes its identifiers from what
  was said about other items.
- Rejected: a report file that is replaced by a link to another report with the same project, run and question, after Thread
  made its link. Whoever can do that can write the same words into the file, and the answer still goes beside the file that
  was named. And entries that an earlier build read from Deck's folder inside a checkout: no release had Thread.
- Left as a limit, in the guide: over 200 reports in Deck's folder, the checkout's copy of an older one is shown as it is.
- A change to the plan: to take a folder's name as the disk spells it, the command goes through the names in Deck's folder.
  It shows no other one.

These repairs, both reviewers, until neither had more than corner cases of a Deck folder inside a checkout.

- Adopted: nothing is taken from a damaged answers file, in the list and for announcements. The report's own page shows what
  it can read of one, as before. Thread does not take an archived report for one that waits. Deck's folder stays apart also
  if it did not exist yet when Thread looked, if it is made during a check, or if it was inside the folder that was agreed
  to. A path that leads nowhere any more does not stop the other projects.
- Rejected: `central_dir` as a link that leads nowhere. Deck cannot publish through such a link.
- Rejected: a former Deck folder that somebody also renames inside the checkout is read. It is then a report folder of the
  checkout like any other, and only reports that name this project are used. And an answer in the checkout's copy stays
  "Answered" if two files of its run are in Deck's folder: that copy has this answer, and Coverage names the two files.
- Left as a limit: an answer without wording in a report that waits, and is archived later, is "not known" to agents, because
  archiving writes the file. The other way round, an agent could be told that it counts for words the owner never saw. A
  folder inside a checkout that was `central_dir` itself before the owner agreed to it stays unread.
- Left as a limit: a report that moved to Deck's folder before that folder was added shows its old place as "not there any
  more" for up to a week, beside the new one.

The acceptance review used the product, and found three sentences in Thread that were not true. They are corrected: "It said
before" is left out where it seemed to quote what was answered. A question that left its report does not say "no answer is
recorded" if there is one to other words. "Nothing changed" counts what a check shows for the first time, and what moved.
It also saw a closed report come back. That was the demo's agent, which wrote it as waiting again. Deck does what the file
says, as before: if an agent publishes a closed report as waiting again, it is back.

Its second run found two more things, and both are corrected. Saving one answer reloaded the page and took what was typed in
another question, also in a refused one. Now the saved answer is shown in place while something is typed or ticked elsewhere. And an
answer that a later one replaced stood below the new words without a mark. Now it says that it was given to other words, and
unfolds to show them. If its question was not kept, it says that. Thread names no deadline any more for a question that its
report dropped. The review before had asked for that, and it was left out of its commit by mistake.

Reviews of these repairs: both reviewers, then twice more the one from the other family. Taken over: a field cannot change
while its answer is saved, by hand or by key. Ticked boxes count as unsaved. Tab goes on from an answer saved in place. The
summary after a check compares all that is shown, and counts what is gone. A page with an outdated explanation of a dropped
question cannot close it. If two questions share an id, an answer to it is in doubt also once they are dropped. Rejected: the
date of a dropped question still counts for its order within Unclear, and the focus does not jump to the next question by
itself after an answer is saved in place, because a second Y could answer that one.

There was no third acceptance run. The second one failed on the two points above, and its steps were repeated by a script.
