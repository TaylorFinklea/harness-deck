# Desktop and Simulator readiness · 17 December 2026

All tests used disposable data. No release, installed service, live configuration,
phone, Tailscale account, hook, fixer or notification destination changed.

## Desktop

`python3 tests/upgrade.py` exercised v0.2.19 and the candidate on loopback.
Seven original files matched after upgrade. A new project answer remained
readable on the old version. A full backup restore returned the original
bytes and deliberately lost the newer answer. Keeping `connect/` kept the
same host identity. The second fixture used HTTPS and a separate console.

**Rollback can reopen a listener.** The old release ignores the new local
mode and uses the original config. See [the upgrade guide](../../../docs/UPGRADE.md)
before changing any real service.

The core and helper Go suites passed. Four unsigned GoReleaser archives for
Mac and Linux on arm64 and amd64 matched the generated formula checksums.
Each contained both executables. Ruby syntax, the alias and one service
were checked. GoReleaser 2.20.6 check still exits 2 for deprecated `brews`.

## Publishing

Both CLIs registered and removed the candidate in isolated profiles. Replaying
each stored command returned the publishing instructions and tool list.
`python3 tests/publishing.py` exercised fresh stdio sessions and a real local
console. It verified the choice applied, separate report, incident reply and
repaired bytes. Ten checks include a wrong choice, missing or misplaced
reply, replacement incident, missing follow-up and corrupt repair. This checks the integration. The earlier
[model trials](simulator-publishing-report.md) remain separate evidence.

The MCP index now shows each stored copy, the dashboard winner and the path
needed to resume a project report. Omitting the path still means central.
Choosing a report by guessing from its ID can pick the wrong copy.

## iPhone and web

`python3 ios/trial.py --test --headless` on a dedicated iOS 27.2 Simulator
drove the UI against two Go consoles. A filtered inbox opened the other
host's second question. A cold tap opened the backup alert. File digests
matched before and after both opens. A repeated alert required new
confirmation. Cancellation produced no answer. Laptop saved South ridge
and Homelab saved North loop with Laptop offline. Retry, cached reports,
large text and Add Host passed. The [trial guide](../../../ios/README.md)
explains how to repeat it.

All 63 Mac and 64 Simulator package tests passed. The unsigned Release
Simulator build contained no trial configuration. Seven browser checks used
synthetic service worker events and real dashboard pages, including old
resolved alerts, changed question order, duplicate IDs, missing targets
and a peer restart. With the real worker active and a seeded stale cache,
stopping the server returned an unavailable page for each linked destination.
No live delivery or phone connectivity was exercised.

## Review decisions

Use the existing peer text projection and native formatting. Additional
structured fields and server-generated timestamps would change contracts
outside this scope. Keep web navigation on the sending origin and use a
pinned identity for native taps. Only the trial app requests banner access.

The implementation reviews led to checks for mismatched and unidentified
answers at publish time, exact UTF-8 question IDs, stale web content, tab
navigation, a late alert response after leaving a thread and separate evidence
of follow-up on the original incident. The setup guide distinguishes the
local MCP fields from paths exposed in full-dashboard project discovery.
