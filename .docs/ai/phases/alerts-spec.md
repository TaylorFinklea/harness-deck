# Alerts — spec

_Status: implemented on `claude/project-thread-cpflp9` · 2026-12-07_

## Problem

Agents increasingly report to the user only when something needs attention.
Nothing lightweight supports that loop (Grafana/Datadog are the wrong scale):
raise → page → user acks/resolves or tells an agent to fix it → the agent
hears about it. Proposal doc with the option comparison:
https://claude.ai/artifact/R5Mp4FhofXugivLdjXHR4K

## Decisions (user-approved)

1. **Alerts are separate from reports.** A report is a run's artifact; an alert
   is a persisting condition with a state (open / acked / resolved), a dedupe
   `key`, a `count`, and a note thread.
2. **Mailbox plus doorbells** for getting replies to agents. harness-deck
   stores instructions durably (per-alert `delivered_seq` cursor); doorbells
   only shorten the wait: Claude Code / Codex `SessionStart` +
   `UserPromptSubmit` hooks (`hdeck alert inbox --hook`), scheduled runs
   calling `alert inbox` first, and typing into the raising herdr pane.
   Webhook-into-the-agent rejected as primary: most agents are not servers.
3. **Fixers in v1** (user chose this over deferring): config-defined argv
   commands started when the user leaves an instruction. The command never
   comes from an alert (that would be code execution for any alert writer).
4. **Idempotent user actions.** Every dashboard action carries a client
   `request_id`, reused on retry; the store ignores ids it already applied.
   Same lesson as the herdr answer double-delivery finding.
5. Claude Code channels deferred until custom channels leave research preview.

## Shape

- `internal/alerts`: store (one JSON file per alert, single flock at
  `<dir>/.lock`), `Raise` / `Apply` / `Inbox` / `MarkDelivered` / `SetFixer`,
  `Runner` for fixers.
- Server: `/api/alerts` (GET, POST raise), `POST /api/alerts/{p}/{id}` (user
  action), fixer log route, 2s signature watcher → SSE `alerts` + push/fan-out
  for new or reopened warning/critical alerts (baseline tick never pages).
- Hand-off order for an instruction: idle/blocked herdr pane → fixer → mailbox.
- CLI `alert raise|inbox|note|resolve|list`; MCP `raise_alert`, `check_alerts`,
  `note_alert`, `resolve_alert`, `list_alerts` + an instructions paragraph.
- UI: `alerts` tab (`g w`, `:alerts`, `/alerts` deep link), module
  `aggregator-alerts.js`.

## Not in v1

Escalation / re-paging unacked criticals, quiet hours, Claude Code channels,
per-alert retention/cleanup (resolved alerts stay on disk; the view shows the
latest 20).
