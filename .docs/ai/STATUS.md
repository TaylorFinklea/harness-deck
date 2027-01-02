# Harness Deck status
As of 2027-01-02

## Shipped
### [done] Reports and dashboard
- Reports, inbox, live updates, answers, Projects, search, themes and the phone app
### [done] Herdr mobile inbox
- Answer a blocked agent from the phone
### [done] Alerts
- Agent-raised alerts with ack, resolve, notes and fixers
### [done] Status boards
- Validate STATUS.md and read each project's roadmap in Projects

## Now
### [done] Multi-host dashboard and native iPhone
- Choose local access, built-in Tailscale or system Tailscale in Hosts
- Read and answer work from a laptop and homelab independently
- Keep the last summaries visible when one host goes offline
### [done] Archify reports
- Import diagrams and explainers or collect them from enabled projects
- Explore saved versions on desktop and phone
### [done] Roadmap snapshots in Projects
- Open the matching Archify snapshot, compare versions and see when the board has changed
### [done] Interactive and automated iPhone trials
- Read reports at larger text sizes and add hosts with clearer connection guidance
- Confirm or cancel an answer and retry a host after an outage
### [done] Agent publishing and follow-up
- Connect Codex and Claude Code and resume a decision from its original report
- Distinguish project reports from central copies with the same name
### [done] Desktop and homelab services
- Run a signed desktop package at login and keep the homelab running independently
### [done] Reach each host from the iPhone
> The owner confirmed the iPhone could open the homelab report while the laptop was asleep.
### [done] Native notifications
- Open new decisions, approvals and critical alerts on their own host from a generic banner
> The owner saw both iPhone banners and confirmed each opened the correct item on its host.
### [now] Thread: act on a briefing
- Close, correct or bring back an item where you read it, and copy an editable message for the lead
- Get asked again when an agent rewords a question you answered, and see what you said to which wording
- Follow up to twelve projects, each in its own color, with reports from Deck's own folder if you name it
> Released in v0.4.0, and off by default. It is on for the owner, who adds the projects.

## Later
### [later] Larkline view of the same STATUS.md
### [later] Tickets view in place of the Beads backlog
### [later] Small faults of report pages that the v0.4.0 reviews left open

## Needs you
- Add your projects to Thread, live with it, and say what felt wrong or was missing
- Move the iPhone notification key to the new Mac by hand, then connect that Mac and the iPhone again

## Recently delivered
- 2027-01-02 Released v0.4.0: Thread in color, and answer keys that only reach the question you are at
- 2027-01-01 Merged Thread, and answers that keep the wording they were given to, into main
- 2026-12-19 Shipped Archify roadmap snapshots and version history to both hosts while preserving reports and decisions

## Not verified
- Thread with a real project, that a phone cannot open it, and saved answer wording with the iPhone app
- Report pages with a screen reader, on a real phone, and in the real Safari and Firefox
- Archify and status boards on a real phone, Archify through Copilot CLI, real session hooks, and configured fixers
