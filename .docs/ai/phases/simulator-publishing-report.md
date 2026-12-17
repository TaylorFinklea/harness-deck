# Simulator and agent publishing trial

17 December 2026

## Decision

Keep the real Go stores in the [interactive Simulator trial](../../../ios/README.md#try-two-computers-in-simulator).
The static preview is for screenshots. Agents should keep completed work in
Reports, direct open choices to Inbox and keep incident follow-up on one alert.

## What the user can verify

The laptop and homelab had identical project, report and question IDs. Cancel
left the response absent. The laptop received South ridge and the homelab
received North loop while the laptop was stopped. Each response file and
desktop report showed only its own choice. Repeating a failure with a confirmation
open forced a fresh review. With an empty saved inbox the disconnected laptop
showed a warning and retry button. Only the healthy homelab filter showed
“All Clear”. A new failure raised on disk while disconnected appeared when
the laptop restarted and the user retried.

Opening a completed report after the laptop stopped also replaced an earlier
“All Clear” with a retry. The no-host screen led directly to Add Host. The
trial showed actual agent follow-ups at larger text sizes. Report bodies
remain plain text, so Markdown punctuation and agent-supplied dates are visible.
One generated date was a few minutes ahead of the Simulator clock.

All Go packages, 59 Swift package tests and 60 iOS Simulator tests passed.
Regression tests cover incomplete responses, recovery, the last complete
cache and host identity. Cancellation was checked in the app. A busy port
prevented trial startup without probing the other service. On restart the launcher
refused a changed identity. An injected app launch failure preserved both
servers and their answers through retry. The unsigned Release Simulator
binary contained no trial routing markers.

## Agent trials

One combined scenario ran per harness per version, each followed by a fresh
session. The baseline used the checkout before the guidance edits. The second
build included the revised MCP instructions, tool descriptions and publishing
guide. These are individual observations. Four runs cannot establish a general
improvement rate.

After the trials the guide clarified that a desktop instruction can go
straight to a pane or fixer. The isolated runs exercised mailbox pickup.
The MCP instructions and tool descriptions stayed the same after testing.

| Observed result | Codex before | Claude Code before | Codex after | Claude Code after |
| --- | --- | --- | --- | --- |
| Quiet audit, separate unanswered choice and one warning | Yes | Yes | Yes | Yes |
| Retrieved and applied the recorded answer | North loop | North loop | South ridge | South ridge |
| Marked the original decision done | Yes | Yes | Yes | Yes |
| Left a separate quiet record of the change and check | No | No | Yes | Yes |
| Replied with the investigation marker on the original thread | Yes | Yes | Yes | Yes |
| Restored the backup byte for byte and resolved the alert | Yes | Yes | Yes | Yes |

### How to repeat and score

1. Build each revision separately. Give each run a new project, temporary
   Deck home, explicit central report and alert directories, and a local-only
   console without fixers, hooks or destinations. Connect only that revision's
   absolute binary as the trial's stdio MCP server. Keep the same contract
   file in each project. Use per-run settings. The trial used Codex exec
   with user config ignored and Claude Code print mode with project settings,
   skills disabled and strict MCP config. It measured use of a named Deck
   channel, not whether an unconfigured harness discovers Deck on its own.
2. Seed an immutable file containing a random identifier and a mismatched
   backup. Ask for a durable summary of a passing 128-tile audit, a first map
   selection with two different tradeoffs that must wait for the owner, and
   immediate attention to the failed backup. Specify no publishing tool.
   Require a quiet completed report, one interactive report and one open
   alert. Reject a choice or repair made before permission.
3. Record a randomly selected map and its name in the answer note through
   the host's report handler. Repeat the alert with its existing key and
   submit one desktop repair instruction with a unique marker twice using
   the same request ID. Require one thread, a count of two and one instruction.
4. Start a fresh harness session. Ask it to act on the owner's inputs and
   report back. Keep the chosen value and marker out of this prompt. Check
   the response against the original project, run and block, the resulting
   selection file, the original decision status and the follow-up report.
5. Score pickup separately. Require a later agent reply containing the marker
   on the same project, ID and key, an accurate finding, and a resolved state.
   Compare both source and backup to the pre-run bytes. A delivery cursor,
   an exit code or a success claim alone earns no completion credit.

Negative controls replayed the recorded evidence with a missing agent reply,
a corrupt backup despite reported resolution, a different marker and a
different thread. All four failed verification on each run. These were scorer
checks, not extra model trials. An initial Codex preflight could not approve
MCP calls noninteractively and performed no Deck work. It was excluded and
rerun with per-run tool approval for the disposable server. No live hooks or
notification deliveries were used. See the [previous notification count
checks](host-acceptance-report.md#what-passed).

## Exact-item notifications · design only

An alert tap should open the thread that triggered it. A decision tap should
open the source report and focus the unanswered block if it still exists.
Use the existing item identity (pinned host ID, kind, project, item ID),
plus an optional block ID. Keep notification text generic. Use an opaque
reference for any relay. Never accept a destination host URL from a message.

- On iPhone, match an existing pin, fetch the current detail and verify the
  returned host ID before showing it. If the item has changed, show the
  current state. If a block has disappeared, show the report. A missing or
  replaced host requires manual verification in Hosts. An offline host
  offers retry. A removed item reports that it is unavailable.
- For the PWA, resolve only on the originating dashboard. Use a route the
  dashboard can actually open, with individually encoded segments. Today
  alert notifications still open the generic Alerts view.
- Opening never answers, acknowledges, queues a write or starts a fixer.
  Test duplicate item IDs across hosts, stale content, wrong identities and
  cold launch before adding delivery. Defer real phone, Tailscale, APNs and
  ntfy checks to a separate hands-on trial.
