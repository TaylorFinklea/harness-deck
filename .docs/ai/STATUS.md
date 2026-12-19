# Harness Deck status
As of 2026-12-19

## Shipped
### [done] Reports and dashboard
- Reports, inbox, live updates, answers, Projects, search, themes and the phone app
### [done] Herdr mobile inbox
- Answer a blocked agent from the phone
### [done] Alerts
- Agent-raised alerts with ack, resolve, notes and fixers
### [done] Status boards
- Validate STATUS.md and read each project's roadmap in Projects
- Project documents are never read through links

## Now
### [done] Multi-host dashboard and native iPhone
- Choose local access, built-in Tailscale or system Tailscale in Hosts
- Read and answer work from a laptop and homelab independently
- Keep the last summaries visible when one host goes offline
### [done] Archify reports
- Import diagrams and explainers or collect them from enabled projects
- Explore saved versions on desktop and phone
> Codex and Claude Code diagrams collected locally and opened in a phone-sized browser
### [done] Roadmap snapshots tested locally
- Open the matching Archify snapshot, compare versions and see when the board has changed
### [done] Interactive and automated iPhone trials
- Read reports at larger text sizes and add hosts with clearer connection guidance
- Confirm or cancel an answer and retry a host after an outage
> A repeatable Simulator check uses two independent computers and verifies the saved answers
### [done] Agent publishing and follow-up
- Connect Codex and Claude Code and resume a decision from its original report
- Distinguish project reports from central copies with the same name
### [done] Desktop and homelab services
- Run a signed desktop package at login and keep the homelab running independently
> The upgrade preserved reports and answers. A homelab decision survived a service restart.
### [now] Reach each host from the iPhone
> The iPhone synced both tagged hosts. The desktop opened the homelab inbox.
### [now] Native notifications
- Open new decisions, approvals and critical alerts on their own host from a generic banner
> Apple accepted both tests. The owner saw the Mac approval and homelab critical alert banners on the iPhone.

## Later
### [later] Larkline view of the same STATUS.md
### [later] Tickets view in place of the Beads backlog

## Needs you
- Confirm the homelab question from the iPhone with the laptop asleep

## Recently delivered
- 2026-12-19 Upgraded both hosts with private notification diagnostics and verified data and access were preserved
- 2026-12-18 Tested agent refresh and roadmap history with two saved Archify versions locally
- 2026-12-18 Installed the signed companion on iPhone and tested native notification rules with simulated delivery
- 2026-12-18 Set up an independent homelab inbox and verified publishing after restart
- 2026-12-18 Verified fresh Codex and Claude Code sessions applied a decision and checked the repaired backup

## Not verified
- Real session hooks and configured fixers
- Independent iPhone access with the laptop asleep
- Whether tapping each banner opens the correct item on the originating host
- Archify and status boards on a physical phone, plus Archify generation through Copilot CLI
