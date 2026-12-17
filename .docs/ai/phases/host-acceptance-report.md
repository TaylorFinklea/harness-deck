# Multi-host acceptance and publishing checks

16–17 December 2026 · Local verification

**A stopped laptop left the homelab usable.** Two independent Go processes held
identical project, report, question and alert IDs in separate temporary homes.
The browser, Swift client library and native app in iPhone Simulator used
loopback test transports. This exercised the real stores, API handlers, client
models and SwiftUI screens. Live tailnet access, physical sleep and operation
on an iPhone remain open.

## iPhone Simulator · 17 December

All 55 tests passed on an iPhone 15 Pro simulator running iOS 27.2 with a clean
copy of the app and package. For the separate interactive check, a temporary
build used its own bundle ID and a test-only URLProtocol adapter. It routed
two fixture addresses to the local Go consoles and supplied distinct display
names. This bypassed private DNS, TLS and peer authorization. A separate
system-mode check rejected a tagged Tailscale identity with sharing off.

- Added both hosts through the app. Identical alerts and questions stayed
  separate. Routine reports appeared in Reports and stayed out of Inbox.
- Raised the same alert again with its confirmation open. The old action
  failed, both alerts remained open and a fresh confirmation acknowledged
  only the homelab alert.
- Stopped the laptop process and relaunched the app. Its saved rows remained
  visible. Opening its report offered a retry and no answer controls. Dismissing
  the homelab confirmation wrote nothing. Sending it recorded “North loop”.
- Returned the homelab's identity at the laptop address. The app warned of
  a different server and preserved the saved laptop rows. Restarting the
  original laptop restored sync with its question still unanswered. After
  choosing “South ridge” there, each desktop report and each responses.json
  showed just its own choice.

**Open issue · “All Clear” during a failed sync.** Resolve both alerts, answer
both questions and sync until the inbox is empty. Stop the laptop server,
raise a new alert in its store with the CLI and relaunch the app. Inbox shows
both “Laptop: couldn't sync” and “All Clear”. The new alert appears after
restarting the server and refreshing. The empty state in
[`FeedViews.swift`](../../../ios/HarnessDeck/Views/FeedViews.swift) checks
whether syncing has finished, but a finished attempt can have failed. Reserve
“All Clear” for a successful refresh of every host in the current filter.

## What passed

| Check | Evidence |
| --- | --- |
| Duplicate IDs and restart | The desktop kept the offline row visible, disabled sending, and preserved its draft. The other host received its own answer. After restart, each store held its own choice. Run `python tests/browser.py BrowserTests.test_hosts_same_item_survives_peer_restart` using the browser suite prerequisites. |
| Swift client against Go | A temporary URLProtocol adapter mapped two test addresses to the local consoles. A changed alert rejected a stale acknowledgement and a second submission of the old confirmation. Reconfirmation worked. The healthy host recorded an approval. Restarting the client restored saved summaries, then both hosts refreshed without duplicates. |
| Failed backup | Two raises produced one thread. A comment was passive. An instruction submitted twice with the same request ID appeared once in CLI hook output. No agent had replied at that point. A simulated agent then posted its finding and resolution to the source thread. |
| Notification counts | An isolated HTTP recorder saw zero requests for a routine report, one for an approval, one for the initial warning, zero for a repeat and one for reopening. The alert link ended in `/alerts`. |
| Archify | Codex and Claude Code finalized the same sample workflow with browser verification. Automatic collection deduplicated identical output. A changed diagram survived restart alongside its original after removing the source from discovery. A diagram and an explainer expanded and collapsed in sandboxed frames at phone width. |
| Projects | Checked light and dark themes in Chromium. The layout test covers a future date, stale warning and long note at 320, 390, 768 and 1440 pixels. |

## Live acceptance still needed

Keep testing in Simulator for now. Defer the following checks until a build
is ready for hands-on testing with a separate Tailscale setup.

Use two approved machines, a disposable project on each and a development iPhone
build with its own identity. Record existing modes and sharing first. Check
[who can reach a shared inbox](../../../docs/HOSTS.md#modes-and-permissions)
before enabling it. Keep real projects, fixers and destinations out of the test.

1. Add each source directly on the phone. Add the homelab on the laptop.
   Confirm which host owns each identically named item. Submit different answers
   and check each source's `responses.json`.
2. Open a phone confirmation, edit the item on desktop and confirm on the phone.
   Expect a conflict and fresh review. Sleep the laptop, refresh and answer
   homelab work. Wake the laptop and verify no replay.
3. Turn off sharing at the source and confirm that peer access stops while
   local access continues. Re-enable it and check that the original pin still
   works. Restore previous modes and sharing, stop disposable processes and
   remove test associations. Forgetting a helper identity and removing its
   tailnet record are separate destructive choices.

## Publishing eval for co-design

Give the agent an isolated backup job with a known failure, a unique run marker
and a checkable result. Score report selection, thread identity, notification
count, answer handling and investigation separately. Use the counts above as
the baseline. For investigation, require a new agent note tied to the marker
and verify the actual backup result before crediting resolution. A claim,
process exit or delivery cursor alone earns no completion credit. Include a
pickup-only case and an intentionally failed repair. Test the real hook and
configured fixer separately so one cannot silently do the other's work.

## Notification direction

Start with exact-thread navigation. A tap should only open the matching host,
project and alert. Use the full dashboard's own origin for the PWA. The native
client should resolve only an existing pinned host and fetch live detail.
An unknown or offline source should show that state without connecting to a
new address, approving work or running an instruction.

Both design peers suggested optional ntfy delivery from each source. First
prove [ntfy click actions](https://docs.ntfy.sh/publish/#click-action) on a
physical phone with a generic message and an opaque reference. Check what
appears on the lock screen and in the relay. Keep current Web Push available
for the full dashboard. Defer APNs until sender operation and credential
ownership are decided. Keep comments passive and investigation local.

## Distribution

GoReleaser 2.20.6 produced four unsigned snapshots and a formula with one
service. Both executables and the formula hashes matched for macOS and Linux
on arm64 and amd64. The extracted Mac arm64 build passed `doctor` with a clean
fixture and with data written by 0.2.19. The upgrade preserved the config
and alert. The published Homebrew install and service upgrade still need a
separate run. `goreleaser check` exits 2 for the existing
[`brews` deprecation](https://goreleaser.com/resources/deprecations/#brews).
Preserve service and upgrade behavior when evaluating a replacement.

The phone target has no configured team. Its 1024-pixel icon has an alpha
channel with all pixels opaque. Review the processed icon, signing, privacy
disclosures and device behavior before distribution. The app persists host
records and protected summaries. It retrieves details on demand.
