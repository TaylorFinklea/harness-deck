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
### [done] Status boards
- Validate STATUS.md and read each project's roadmap in Projects
- Project documents are never read through links

## Now
### [done] Multi-host dashboard and native iPhone
- Choose local access, built-in Tailscale or system Tailscale in Hosts
- Read and answer work from a laptop and homelab independently
- Keep the last summaries visible when one host goes offline
> Browser and Swift clients passed a local two-host test with a stopped laptop process
### [done] Archify reports
- Import diagrams and explainers or collect them from enabled projects
- Explore saved versions on desktop and phone
> Codex and Claude Code diagrams collected locally and opened in a phone-sized browser
### [now] Release checks
- Check private sharing on two machines and a physical iPhone
- Verify the signed package and service upgrade
> Local Mac and Linux packages contain both executables
### [next] Agent publishing
- Decide how to score quiet reports, decisions and alert follow-up
- Design notifications that open the exact alert on its source host

## Later
### [later] Larkline view of the same STATUS.md
### [later] Tickets view in place of the Beads backlog

## Needs you
- Choose the two hosts and iPhone for a live test
- Try a real fixer and session hook for Alerts on your Mac
- Co-design the agent publishing eval

## Recently delivered
- 2026-12-16 Fixed status board overflow and checked answer routing through a host restart
- 2026-12-16 Added optional private sharing and independent desktop and iPhone inboxes
- 2026-12-16 Added opt-in Archify collection, version history and an isolated viewer
- 2026-12-11 Added roadmap boards to Projects

## Not verified
- Live Tailscale sign-in, cross-device access and a sleeping laptop on a real tailnet
- Physical iPhone, signing, notarization and installation from a published package
- Archify and status boards on a physical phone, plus Archify generation through Copilot CLI
