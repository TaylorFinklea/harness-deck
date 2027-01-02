# Project memory

- Keep worktrees and unfinished work out of `/private/tmp`. A restart on January 1, 2027 removed a dozen
  worktrees there. Their commits survived, but uncommitted files would not have.
- This repository is public. Never name a private project in it, also not on the board or in a commit message.
- `hdeck thread` is part of v0.4.0. Try it on invented data: make the demo home folder with
  `THREAD_DEMO` (see `AGENTS.md`), and run both the server and the command with `HOME` set to it. A separate
  `HARNESS_DECK_CONFIG` alone is not enough, because its folders and port default to those of the Deck in daily use.
- The owner chose how saved answers work: while a report still waits for review, any edit to an
  answered question asks again, even a typo, and only the question itself counts. A finished report stays closed.
  The reasons are in `phases/thread-answers-and-reports-spec.md`.
- Older Thread trials and demos are not on GitHub. The owner keeps them in a private archive.
