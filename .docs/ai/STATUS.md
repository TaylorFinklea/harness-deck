# Harness Deck status
As of 2026-12-18

## Shipped
### [done] Reports and dashboard
- Reports, inbox, live updates and answers
- Projects view, search, themes and the phone app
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
- Read both hosts on desktop and reach the homelab from the phone with the laptop offline
### [now] Native notifications
- Open new decisions, approvals and critical alerts on their own host from a generic banner
> Each host has its own development key. Simulated taps opened the right item without changing it.

## Later
### [later] Larkline view of the same STATUS.md
### [later] Tickets view in place of the Beads backlog

## Needs you
- Sign in to both built-in Tailscale devices and the iPhone using the same personal account
- Allow notifications on the iPhone and choose which connected hosts can send them

## Recently delivered
- 2026-12-18 Installed the signed companion on iPhone and tested native notification rules with simulated delivery
- 2026-12-18 Set up an independent homelab inbox and verified publishing after restart
- 2026-12-18 Verified fresh Codex and Claude Code sessions applied a decision and checked the repaired backup
- 2026-12-18 Installed both signed Mac executables and verified the existing reports and answers
- 2026-12-17 Opened specific decisions and alerts from simulated notifications on iPhone and web

## Not verified
- Real session hooks and configured fixers
- Live Tailscale sign-in, cross-device access and a sleeping laptop on a real tailnet
- Apple notification delivery and opening a live item on a physical iPhone
- Archify and status boards on a physical phone, plus Archify generation through Copilot CLI
