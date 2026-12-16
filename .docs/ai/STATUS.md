# Harness Deck status
As of 2026-12-16

## Shipped
### [done] Reports and dashboard
- Reports, inbox, live updates and answers
- Projects view, search, themes and the phone app
### [done] Herdr mobile inbox
- Answer a blocked agent from the phone
### [done] Alerts
- Agent-raised alerts with ack, resolve, notes and fixers

## Now
### [done] Multi-host dashboard and native iPhone
- Choose local access, built-in Tailscale or system Tailscale in Hosts
- Read and answer work from a laptop and homelab independently
- Keep the last summaries visible when one host goes offline
> Tested locally with synthetic hosts and awaiting live verification
### [done] Archify reports
- Import diagrams and explainers or collect them from enabled projects
- Explore saved versions on desktop and phone
> Tested locally and awaiting release
### [now] Status boards
- Strict STATUS.md format with `hdeck status check` and `new`
- A roadmap board per project in the projects view
- Project documents are never read through links
> Built and reviewed; ships in the next release

## Later
### [later] Larkline view of the same STATUS.md
### [later] Tickets view in place of the Beads backlog

## Needs you
- Try a real fixer and session hook for Alerts on your Mac
- Co-design the agent publishing eval

## Recently delivered
- 2026-12-16 Added optional private sharing and independent desktop and iPhone inboxes
- 2026-12-16 Added opt-in Archify collection, version history and an isolated viewer
- 2026-11-24 Version 0.2.18: trust boundary and landing page

## Not verified
- Live Tailscale sign-in, cross-device access and a sleeping laptop on a real tailnet
- Physical iPhone, signing, notarization and installation from a published package
- Archify on a physical phone and end-to-end generation from each agent
- The status board on a phone and in the light theme
- README screenshots do not show the status board yet
