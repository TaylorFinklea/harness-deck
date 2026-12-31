<p align="center">
  <img src="docs/brand/hd.png" alt="harness-deck" width="128" />
</p>

# harness-deck

A local dashboard for AI coding work across every harness (Claude Code, Codex,
OpenCode, Pi, …) and project. Homebrew installs the standard-library Go core
and an optional Tailscale helper together. It starts local-only.

Any harness writes a structured **report manifest** (`report.json`); harness-deck
renders it into a consistent, terminal-styled HTML report and aggregates every
report across every project into one live dashboard. Reports can ask for your
opinion, surface a decision, or share an idea — and your responses flow back to
the harness as a `responses.json` file plus a notification.

## Screenshots

The aggregator dashboard — every report across every project and every harness,
with an inbox of the items that are awaiting your review:

![The harness-deck aggregator dashboard](docs/screenshots/dashboard.png)

A rendered report. The renderer turns a JSON block manifest into a consistent,
terminal-styled page — so every report looks like this, and old reports restyle
when the renderer changes:

![A rendered harness-deck report](docs/screenshots/report.png)

The **Projects** view shows what's in progress across your repositories.
Each project's `.docs/ai/STATUS.md` becomes a board with phase cards,
decisions that need you, recent deliveries and outstanding checks.
Run `hdeck status new` to print a starter and `hdeck status check .` to
validate it with the same parser the board uses. Keep the file to 60 lines
and each card to six bullets. Text fields can have up to 120 characters.

![Three project roadmaps and the Atlas release board with four phases and a pending map choice](docs/screenshots/projects.png)

Set `scan_roots` and `project_markers` to control discovery. Use **Tracked
projects** to hide individual projects. Existing `current-state.md` and
`roadmap.md` files under `.docs/ai/` and reports with `kind: "roadmap"`
remain visible when present.

## Status

Actively developed and used daily by its author. Releases ship via Homebrew,
the manifest contract is versioned (`harness-deck/report@1`), and a stale
binary degrades gracefully rather than breaking when the schema grows. Expect
fast iteration on the UI before v1. See the
[project status board](.docs/ai/STATUS.md) for current work and verification gaps.

## How it works

```mermaid
flowchart TD
  H["AI harness<br/>Claude Code · Pi Mono · OpenCode · Codex"]
  H -->|"1 · publish a report"| R[("report.json<br/>in a run directory")]

  subgraph DECK["harness-deck serve — local Go server"]
    direction TB
    ST["store<br/>scans + watches every 2s"]
    RN["render<br/>manifest → themed HTML"]
    SR["HTTP + SSE"]
    ST --> SR
    RN --> SR
  end

  R -->|"2 · discovered"| ST
  SR -->|"3 · live dashboard + report pages"| B["Browser<br/>TUI dashboard"]
  B -->|"4 · approve / answer / decide"| SR
  SR -->|"5 · record answer + fire notify"| RESP[("responses.json<br/>beside the report")]
  RESP -.->|"6 · picked up next session"| H
```

- **Authoring contract:** a JSON block manifest (`report.json`) — an ordered list
  of typed blocks. The renderer owns all HTML/CSS, so every report looks
  consistent and old reports restyle when the renderer changes. A raw-`html`
  block is the escape hatch for UI the vocabulary doesn't cover yet. See
  [`CONTRACT.md`](CONTRACT.md) for the full schema, or
  [`docs/PUBLISHING.md`](docs/PUBLISHING.md) for a walkthrough aimed at tools
  that want to publish into the dashboard. The contract also ships **inside the
  binary** — run `hdeck contract` to print it, or read it over MCP (the
  `harness-deck://contract` resource) — so an agent on any machine has the
  schema without cloning this repo.
- **Visual design:** the "v1 TUI dashboard" — terminal chrome, sidebar tree +
  table of contents + run metadata, stacked content panels, vim navigation,
  Tokyo Night theme.

## Why this exists

AI coding agents are good at editing repos, but their human-facing artifacts can
sprawl: Markdown reports in chat, one-off HTML mockups, decisions buried in
scrollback, and review notes that disappear with the session. harness-deck gives
those artifacts one local place to land.

Think of it as a pane of glass for agent output. Chat is where you talk to the
agent; harness-deck is where the agent shows you things: reports, mockups,
comparisons, approvals, and decisions that should survive a context clear.

The launch article draft lives in
[`docs/launch/medium-pane-of-glass.md`](docs/launch/medium-pane-of-glass.md).

## Install

```sh
brew install taylorfinklea/tap/harness-deck   # installs `harness-deck` + the short `hdeck` alias
brew services start harness-deck              # run now, and again at login (macOS + Linux)
hdeck doctor                                  # verify — every failure prints its fix
hdeck open                                    # open the dashboard
```

On Linux, add `sudo loginctl enable-linger "$USER"` so it keeps running after
you log out.

That's it. **No config file is required** — harness-deck runs on defaults
(`127.0.0.1:7420`, reports in `~/.harness/reports`). macOS binaries are signed
and notarized, so nothing prompts you and nothing gets silently firewalled.

### Show your projects in the dashboard

The one setting most people want is `scan_roots` — the parent directories to
discover projects in (it has no default). Any depth-1 child containing a
project marker shows up in the projects view; the default marker is a
`.docs/ai/` directory, and `project_markers` overrides it (any listed path,
directory or file, qualifies — e.g. `[".git"]` to discover every repo):

```sh
mkdir -p ~/.config/harness-deck
cat > ~/.config/harness-deck/config.json <<'JSON'
{
  "scan_roots": ["~/git"],
  "project_markers": [".docs/ai", ".beads"]
}
JSON
brew services restart harness-deck
```

For a repo outside those roots: `hdeck register /path/to/project`.

### Other ways to install

```sh
go install github.com/TaylorFinklea/harness-deck/cmd/harness-deck@latest   # Go 1.26+
```

The Go install command builds the core only. For built-in Tailscale, keep both
executables together from the
[releases page](https://github.com/TaylorFinklea/harness-deck/releases). After
`brew tap taylorfinklea/tap`, the bare `brew install harness-deck` also works.

Binaries you build yourself aren't Apple-signed, so on macOS the Application
Firewall may silently block connections from other devices (your phone). `hdeck
doctor` detects exactly that and prints the one-line fix. Homebrew and
release-page binaries are signed and unaffected.

### Or let your coding agent install it

Point any harness (Claude Code, Codex, OpenCode, Cursor, Copilot, …) at this
repo and say **"install harness-deck"**. The repo ships agent instructions —
[`AGENTS.md`](AGENTS.md) for the routing and rules, and
[`docs/SETUP.md`](docs/SETUP.md) as the full runbook — so the agent installs the
binary, registers the start-on-login service, optionally wires up phone access
over Tailscale, and verifies with `hdeck doctor` instead of guessing.

## Build & run

```sh
go build -o harness-deck ./cmd/harness-deck
go -C helper build -tags=ts_omit_logtail -o ../harness-deck-tsnet .  # optional
./harness-deck serve         # start the local dashboard
./harness-deck open          # open the dashboard in a dedicated app window
./harness-deck validate report.json
./harness-deck render report.json -o out.html
./harness-deck new --title "first report"  # scaffold a starter report.json
./harness-deck register /path/to/project   # add a project root to the config
./harness-deck contract      # print the embedded report contract (--publishing for the guide)
./harness-deck vapid         # generate the VAPID keypair for phone push (one-time)
./harness-deck cert          # get a Tailscale HTTPS cert + wire it into config
./harness-deck doctor        # preflight checks — every failure prints its fix
./harness-deck version       # print build metadata
```

## Multiple hosts and native iPhone

Open **Hosts** on the local dashboard to choose built-in Tailscale or use the
Tailscale already on your computer. Sharing is a separate choice. Your
desktop and iPhone each connect to your selected hosts directly, so a sleeping
laptop never hides work running on the homelab. See [Connect your hosts](docs/HOSTS.md)
and the [iPhone companion](ios/README.md).

The development app can opt into [native notifications](docs/NATIVE-PUSH.md)
from each host for decisions, approvals and critical alerts. Banners contain
no report text. Tap one to load the original item from its host.

![A homelab alert remains available while a laptop is offline, using synthetic data](docs/screenshots/hosts.png)

## Mobile (PWA) + push notifications

harness-deck is also a PWA. Open it on your phone over Tailscale, tap _Add to
Home Screen_, and it installs as a standalone app. iOS lock-screen push
notifications work too — the requirements are tailnet reachability and HTTPS.
Set `"bind": "0.0.0.0"` (or your Tailscale IP) in the config — the server
still only answers loopback, this machine, and your tailnet (see
[Security model](#security-model)) — then:

```sh
hdeck cert        # Tailscale HTTPS cert, written + wired into config.json
hdeck vapid       # one-time push identity
brew services restart harness-deck
hdeck network set custom   # restore the full dashboard listener
hdeck doctor      # verifies TLS, push, and the phone path end to end
```

<p align="center">
  <img src="docs/screenshots/mobile-approval.png" alt="Approving a rollout from the phone PWA" width="300" />
</p>

Open the dashboard on your phone, visit the **settings** view, and tap
_Enable notifications on this browser_. New asks land on the lock screen and
deep-link straight to the report.

If the dashboard works on the Mac but times out from the phone, run `hdeck
doctor` — the macOS Application Firewall silently drops inbound connections
to unsigned binaries, and doctor prints the exact fix. Details, cert renewal
(`hdeck cert --renew` in cron), and manual steps for older binaries:
[`docs/SETUP.md`](docs/SETUP.md#6-optional-tailscale-https-pwa-and-push).

## Alerts

Reports are records; alerts are interruptions. An agent raises one only when
something needs you (`hdeck alert raise --title "Nightly backup failed"`, or the
`raise_alert` MCP tool). It pages your phone, and repeats of the same problem
bump one alert instead of paging again. In the **alerts** tab you ack it,
resolve it, or leave a note marked _ask the agent to do this_. That instruction
is typed into the agent's herdr pane if it is still there, handed to a fixer
command you configured (for example `claude -p`), or held until an agent checks
in with `hdeck alert inbox` (a one-line session hook does it for Claude Code and
Codex). Setup: [`docs/SETUP.md`](docs/SETUP.md#11-optional-alerts-session-hooks-and-fixers);
the rules agents follow: [`CONTRACT.md`](CONTRACT.md#alerts).

## Thread

Optional, and off by default. [Thread](docs/THREAD.md) is one page for what the boards,
reports and lead conversations that you choose say. It reads them on this computer only.
On each item you say that it is done, correct it, or copy a message to the lead.

## Security model

The [optional peer API](docs/HOSTS.md) requires a verified Tailscale owner.
The full web dashboard uses a different network boundary. Its guards check
each request before a handler runs.

- **Who can connect.** Loopback and this machine always; beyond that only
  `trusted_networks` (default: the Tailscale ranges `100.64.0.0/10` and
  `fd7a:115c:a1e0::/48`). `"bind": "0.0.0.0"` reaches your tailnet, not the
  café Wi-Fi. Add a range such as `"192.168.1.0/24"` to opt a LAN in.
- **Which Host.** The `Host` header must name this machine (IP literals,
  `localhost`, `*.ts.net`, the hostname, `public_url`, the TLS cert's names, or
  `allowed_hosts`). That defeats DNS rebinding: a web page can't point its own
  domain at `127.0.0.1` and read your reports.
- **Which origin.** State-changing requests from another origin are refused
  (Go's `http.CrossOriginProtection`), so a page you visit can't answer an
  approval or add a webhook. Harness scripts and `curl` are unaffected.
- **Which answers.** An answer is recorded only if the report offered it: an
  approval is exactly `approved` or `changes-requested`, a choice is one of its
  options.
- **What a report can run.** Report pages carry a Content-Security-Policy
  whose script nonce only the renderer knows. Raw `html` blocks render
  styles, layout and SVG, but their `<script>` tags and `on*=` handlers never
  run, so a report written by a prompt-injected agent can't act as you.

`hdeck doctor` reports the effective boundary and warns if it has been opened
to everyone.

## Notification fan-out

Alongside Web Push, harness-deck can fan every new ask out to Slack, Discord,
or any HTTP webhook (n8n, Zapier, custom). Add destinations from the
**settings** view (or directly to `config.json`):

```jsonc
// ~/.config/harness-deck/config.json
{
  "public_url": "https://your-mac.your-tailnet.ts.net:7420",
  "notifications": [
    {"name": "team-alerts", "type": "slack",   "url": "https://hooks.slack.com/services/…"},
    {"name": "my-server",   "type": "discord", "url": "https://discord.com/api/webhooks/…"},
    {"name": "n8n",         "type": "webhook", "url": "https://n8n.example.com/…",
     "projects": ["work-project"]}
  ]
}
```

`public_url` is the URL the chat-side link should point at — without it the
fallback is `<bind>:<port>` which won't resolve when `bind` is `0.0.0.0`.
Per-destination `projects` is an optional allowlist; omit it to fire for
every project. Sends are fire-and-forget with a per-attempt log line — no
retry queue, on the principle that the next still-open ask re-fires
automatically.

## Contributing

Issues and PRs welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) for the build
commands, the core’s zero-dependency constraint, and notes on forking/self-hosting
(discovery markers, push subject, releasing your own builds).

## License

MIT — see [LICENSE](LICENSE).
