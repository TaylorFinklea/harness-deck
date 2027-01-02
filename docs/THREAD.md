# Thread: act on what your projects say

Thread is one page for the projects that you choose. It puts together what their status
boards and Deck reports say, and what one conversation with each lead says. You can answer
right where you read something: it is done, it is wrong, or the lead should look at it.

It is off by default, and works on this computer only.

## Turn it on

1. Put this into `~/.config/harness-deck/config.json` and restart Harness Deck:

   ```json
   { "thread": { "enabled": true } }
   ```

2. Add a project. The command shows what will be read and kept, and saves nothing until
   you type `yes`:

   ```sh
   hdeck thread add --name Garden --checkout ~/git/garden
   ```

   Name `--checkout` again for up to three folders of the same project. With
   `--conversation` and the id of a Codex session you add what you and the lead wrote there.
   The session has to run in the first folder. It has to be a session of Codex 0.178 to
   0.180 that was started in a terminal and is no fork. Thread says so on the first check
   if it cannot read one. Everything else works without a conversation.

   Adding a name again replaces what it reads. The command first lists what would go with
   that, such as an earlier session and what you said about it.

3. Open it, and press **Check now**:

   ```sh
   hdeck thread
   ```

   This opens a window of Chrome or a similar browser if there is one. Otherwise, and with
   `--default-browser`, the system opens a small `.html` file, so your browser has to be
   the program that opens such files.

There is room for twelve projects. Each one gets its own color and sign, and keeps them
for as long as it is there.

`hdeck thread list` shows what was added. `hdeck thread remove Garden` stops reading a
project and deletes what was kept about it. `--all` does so for everything.

## Include reports in Deck's own folder

By default Thread reads reports saved in the checkout. To include reports saved in
Deck's own folder (usually `~/.harness/reports`), give the project name that Deck
shows on those reports. It can differ from the checkout's name.

```sh
hdeck thread add --name Garden --checkout ~/git/garden --deck-reports garden
```

Use `--deck-reports` up to three times. Each name must be a single folder name
without a leading dot. Deck's own folder can be a link. The project folder inside
it must be a real folder. The command shows the resolved path before you type
`yes`. Without the flag it can suggest a matching folder by name, but reads no
reports there, even if Deck's folder is inside a checkout.

On **Check now**, Thread opens reports in that folder to check their project name.
Only exact matches count. If two projects share the same name and folder, their
reports appear together. Two Thread projects cannot use the same folder.

- Thread reads up to 200 reports in each Deck folder, newest file first. **What
  was read** shows any gaps. If an older report there also has a copy in the
  checkout, that copy is shown, even if you answered the one in Deck.
- For the same project and run in both places, Deck's own copy wins. It can
  bring back a question you closed on the checkout copy. If Thread cannot check
  Deck's folder, checkout copies that might be duplicates are marked as unchecked.
- If you change `central_dir`, Thread keeps looking in the folder you agreed to.
  If it moves or is replaced, add the project again. A folder that was Deck's own
  and lies inside a checkout is never read as part of that checkout, as long as the
  project stays in Thread.
- To stop reading a folder, add the project again with the sources you want to
  keep. Check the list of what will be deleted before typing `yes`. This removes
  the folder's entries and what you said about them. Do this for all Deck folders
  before going back to a version of Thread that predates `--deck-reports`. If
  `central_dir` is or was inside a checkout, remove that project instead.

## What you can do with an item

| Key | What it does |
| --- | --- |
| `D` | **Done.** The item leaves your lists. |
| `E` | **Correct.** You write what is true. Your words stay with the item. |
| `R` | **Message.** A question or a job for the lead, which you edit and copy. |
| `O` | **Answer in Deck.** Opens the question in its report. Only an answer there counts as one. |
| `B` | **Bring it back**, if you had closed it. |
| `Z` | **Undo** what the page names. |

`?` shows the other keys.

- What you say is kept in Thread. It never changes a board, a report or a session. If a
  board still lists what you closed, the project says so, and you can copy one message that
  asks for the board to match.
- A closed item comes back if its words, state or date change, if the lead raises it again,
  or if a newer failure speaks against you. A new date on the board alone does not do that,
  and neither does a board that now says done too, or your own answer in Deck.
- If an item changed after you opened it, nothing is saved, and what you typed is kept.
- What you type is stored nowhere until you save or copy it. The browser asks before you
  close or reload a page with such words.
- An answer in Deck counts for the words that it was given to, and Deck keeps those words
  with it. If a waiting report then changes the question, it is under **Needs you** again, and
  you can answer it in Deck. Once its report does not ask it any more, only an answer to the
  words that Thread last saw settles it. Without one it is **Unclear**.
- Answers from before Deck kept the words have only a date. If such an answer may be from
  before the question changed, the item is **Unclear**, and says if Deck asks you once more.
  If it does not, ask the lead to put it as a new question, with an id of its own, or close it
  here.
- A question that Thread first sees in a closed report is not shown.
- **Answer in Deck** opens the very question that you see. If it changed, or if Deck shows
  another report of the same name by then, Deck says so, and takes no answer from that page.
- Thread does not see if a copied message was sent. The item is on your list again at the
  next check.

## What it reads and keeps

Thread reads the contents of your sources only when you press **Check now**. Nothing goes to a model, to a session or to
another computer.

| Read | Kept for |
| --- | --- |
| The status board, the Deck reports saved in these folders with your answers, and the times of commits | 7 days after a check no longer finds the entry |
| Your messages and the final answers of the lead, from the last 7 days | 7 days after each message |
| What you say in Thread, and the messages you copy | 7 days after the item left your lists, or after you said it if that is later. A message can go earlier, with the words that it quotes |

After that only identifiers and dates stay, and none of the words, so that a closed item does
not come back by itself. If you do not check for 8 weeks, all entries go. Harness Deck has to run for that, but Thread
can be off. `hdeck thread remove` deletes at once.

All of it is in `~/.harness/thread`, which only your account can open. `thread.dir` in the
config names another folder.

What you agreed to holds for these very folders on this computer. On a new computer, or after
you clone a project again, copying `~/.harness/thread` is not enough. Add the projects again
there. What you said in Thread does not move along.

## How it is protected

Thread has a listener of its own on `127.0.0.1`, with a port that changes at every start. No
route of the dashboard, the phone app or a connected host leads to it. `hdeck thread` asks
for a page over a socket that only your account can use. That page works once and for a
short time. The browser tab then holds a key, which opens nothing once Harness Deck stops.

This does not protect you from a program that already runs under your account. Such a
program can read the same files.
