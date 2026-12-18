# Harness Deck status
As of 2026-12-17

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
### [done] Open the right item from a notification
- Open the original host’s question or alert even when a different host is selected
> Simulated taps worked with the app running and closed. Opening an item left both hosts unchanged.
### [now] Release checks
- Verify the signed package and service upgrade before everyday use
> A private rehearsal preserved reports, settings and answers through upgrade and rollback
### [next] Live phone testing
- Check a physical iPhone and separate Tailscale setup when ready

## Later
### [later] Larkline view of the same STATUS.md
### [later] Tickets view in place of the Beads backlog

## Needs you
- Try a real fixer and session hook for Alerts on your Mac

## Recently delivered
- 2026-12-17 Opened specific decisions and alerts from simulated notifications on iPhone and web
- 2026-12-17 Automated two-host iPhone checks for answers, outages, recovery and large text
- 2026-12-17 Made central and in-project answers discoverable in fresh agent sessions
- 2026-12-17 Rehearsed a desktop upgrade and rollback with local and HTTPS settings
- 2026-12-17 Verified Codex and Claude Code applied decisions and repaired a failed backup in isolated trials

## Not verified
- Real session hooks, configured fixers and notification delivery to an exact item
- Live Tailscale sign-in, cross-device access and a sleeping laptop on a real tailnet
- Physical iPhone, signing, notarization and installation from a published package
- Archify and status boards on a physical phone, plus Archify generation through Copilot CLI
