# AGENTS.md

Instructions for any AI coding agent working with this repository (Claude Code,
Codex, OpenCode, Cursor, Copilot, Pi, Gemini, …).

**Route yourself first:**

- Asked to **install / set up harness-deck** on the user's machine → [Installing
  harness-deck](#installing-harness-deck) below. You do **not** need to build
  from source or understand the architecture.
- Asked to **publish a report** to a running harness-deck → you don't need this
  repo at all. Run `hdeck contract` (the schema ships inside the binary), or read
  [`CONTRACT.md`](CONTRACT.md) / [`docs/PUBLISHING.md`](docs/PUBLISHING.md).
- Asked to **change harness-deck's code** → [Architecture](#architecture) and
  everything below it.

## What this is

harness-deck is a local Go dashboard for AI coding work. Any AI harness writes a
structured JSON **report manifest** (`report.json`); harness-deck renders it into
consistent themed HTML, aggregates every report into a live dashboard, and routes
the user's answers to interactive blocks back to the harness as `responses.json`.

## Installing harness-deck

Full runbook: [`docs/SETUP.md`](docs/SETUP.md). The short version, which is
correct on both macOS and Linux:

```sh
brew install taylorfinklea/tap/harness-deck   # installs `harness-deck` + `hdeck` alias
brew services start harness-deck              # start now + on login (launchd/systemd)
hdeck doctor                                  # verify; every failure prints its fix
hdeck open                                    # open the dashboard (--print over SSH: no GUI)
```

Ask the user two things: where their code lives (e.g. `~/git`) → `scan_roots`,
and what marks a repo as a project for them. Discovery only surfaces scan-root
children containing a **project marker** — default `.docs/ai/`, an AI-handoff
convention most people don't use. If their repos won't have that, set
`project_markers` too (any listed path, directory or file, qualifies — e.g.
`[".git"]` for "every repo", or `[".docs/ai", ".beads"]`):

```json
{ "scan_roots": ["~/git"], "project_markers": [".git"] }
```

Without `scan_roots` the projects view is empty — the first thing they'll
notice. With `scan_roots` set but no marker match, it's just as empty;
`hdeck doctor` warns about both and names the fix.

Then confirm `hdeck doctor` exits 0 before telling the user it's done. Do not
report success on a doctor run you didn't actually read — a FAIL there is the
difference between a working install and one the user discovers is broken later.

Rules for doing this well:

- **Check for an existing install first.** If `hdeck version` already reports a
  version, this is an upgrade: use `brew upgrade harness-deck`. A host set up
  before v0.2.14 also has a **hand-rolled LaunchAgent/systemd unit that must be
  removed**, or it will start a second server at login and fight the Homebrew
  service for the port (the loser crash-loops). Homebrew uses `sh.brew.*` (or
  `homebrew.mxcl.*` on older Homebrew); preserve those units. Check `brew
  services info harness-deck` and remove only confirmed obsolete hand-rolled
  units in `~/Library/LaunchAgents` or `~/.config/systemd/user`. Removal
  commands: [SETUP.md step 4](docs/SETUP.md). Use `rm -f` — a bare `rm` can hit
  an interactive prompt, silently no-op, and leave the landmine in place.
- **`brew services` is the persistence path on both OSes.** Do not hand-write a
  LaunchAgent plist or a systemd unit when Homebrew is available — the formula
  ships a service definition. Hand-rolled units are the fallback for `go install`
  / raw-binary hosts only ([SETUP.md Appendix A](docs/SETUP.md)). On Linux also
  run `sudo loginctl enable-linger "$USER"` so the service survives logout.
- **`hdeck doctor` is the verification step**, not `curl`. It checks the config
  (including `usage.providers` typos, an empty `scan_roots`, and scan roots
  that discover zero projects — the fix names `project_markers`), TLS cert
  validity/expiry/hostname, push keys, whether the server actually answers —
  including on the non-loopback interface a phone uses — Tailscale, and the macOS
  firewall. Every failure prints a concrete fix. `--json` for machine-readable
  output; exit 1 on any FAIL. `brew services start` is asynchronous, so if doctor
  reports `nothing listening` immediately after starting the service, wait a
  second and rerun once before treating it as real.
- **It runs with no config file at all** (every field defaults: `127.0.0.1:7420`,
  reports in `~/.harness/reports`). Only write
  `~/.config/harness-deck/config.json` to change something — most commonly
  `scan_roots` (e.g. `["~/git"]`) so the projects view discovers repos, since that
  has no default, plus `project_markers` when the user's repos don't follow the
  default `.docs/ai` convention. Doctor warns when either leaves the projects
  view empty.
- **Never `go get` a dependency** to make an install work. See the zero-dependency
  constraint below.

### Multiple hosts and native iPhone (optional)

See [docs/HOSTS.md](docs/HOSTS.md). Keep the default loopback console and
use Hosts or `hdeck network` to select a connection. The owner-only peer API
is separate from the full web dashboard. The Go core runs by itself.
Homebrew and release archives include the optional helper next to it.

### Legacy phone PWA / Tailscale / push (optional)

HTTPS is required for iOS push. Set `"bind": "0.0.0.0"` in the config, then:

```sh
hdeck cert                        # Tailscale HTTPS cert; writes files + patches config
hdeck vapid                       # one-time push identity
brew services restart harness-deck
hdeck network set custom   # restore the full dashboard listener
hdeck doctor
```

Do **not** run `tailscale cert --cert-file <path>` directly — the Mac App Store
build of Tailscale is sandboxed and cannot write to any path (it fails with
`operation not permitted` even for `/tmp`). `hdeck cert` reads the PEM over stdout
and writes the files itself, which works on every Tailscale build.

Certs last 90 days and nothing auto-renews them: schedule `hdeck cert --renew`
(a no-op while >30 days remain) or act on doctor's expiry warning.

### macOS firewall

If the dashboard answers on `127.0.0.1` but times out from a phone, the macOS
Application Firewall is dropping inbound connections. Signed release binaries
(v0.2.14+) are auto-allowed and need nothing. Binaries built locally with
`go install` are ad-hoc signed and can still be blocked — silently, with no log
entry. `hdeck doctor` detects this and prints the `socketfilterfw` fix.

### MCP (optional)

Lets an agent publish reports without shelling out. Not needed for the dashboard
to run.

```sh
claude mcp add harness-deck -- hdeck mcp        # Claude Code
```

Other MCP-capable harnesses: register a stdio server named `harness-deck`, command
`hdeck`, args `["mcp"]`.

## Commands

```sh
go build ./...                              # build everything
go test ./...                               # run all tests
go test ./internal/render -run TestReport   # run one package / one test
./harness-deck serve                        # start the dashboard (default :7420)
./harness-deck open                         # open the dashboard in a dedicated window
./harness-deck doctor                       # preflight checks; every FAIL prints its fix
./harness-deck cert                         # Tailscale HTTPS cert, wired into config
./harness-deck vapid                        # generate the VAPID keypair for push (one-time)
./harness-deck validate report.json         # check a manifest
./harness-deck render report.json -o out.html
./harness-deck new --title "first report"   # scaffold a starter report.json
./harness-deck register /path/to/project    # add a project root to the config
./harness-deck contract                     # print the embedded report contract (--publishing for the guide)
./harness-deck alert raise --title "…"      # raise an alert (inbox / note / resolve / list)
./harness-deck thread                       # open Thread (add / list / remove choose what it reads)
THREAD_DEMO=/tmp/demo go test ./internal/thread -run TestDemo  # an invented home folder to try it with
./harness-deck version
```

There is no Makefile or linter config — `go build` / `go test` are the whole
toolchain. `gofmt` before committing.

Manual end-to-end testing uses fixtures outside the repo; point `serve` at an
alternate config with the env override:

```sh
HARNESS_DECK_CONFIG=/tmp/hd-test/config.json ./harness-deck serve
```

## Hard constraint: zero external dependencies in the core

The separate `helper/` Go module is the sole Go dependency exception. Its
tsnet dependency must stay out of the root module. Build and test that module
separately with `-tags=ts_omit_logtail`. The iPhone project lives under `ios/`.


`go.mod` has **no `require` block** — the project is stdlib-only on purpose
(see `.docs/ai/decisions.md`). Do not `go get` anything. This is why the repo
has an in-house Markdown renderer (`internal/render/markdown.go`), JSON config
instead of TOML, and a 2s polling watcher instead of `fsnotify`. If a task
seems to need a library, reach for stdlib or stop and ask.

The frontend is likewise build-step-free: vanilla HTML/CSS/JS vendored under
`internal/assets/` and embedded with `go:embed`. No npm, no bundler.

## Architecture

The data flow is a one-way pipeline with a file-based response loop:

```
harness → report.json → store (discovers) → render → server (serves)
                                                         ↓
harness ← responses.json ← respond (writes) ← server (records answer) → notify
```

Packages (`internal/`), each with a package doc comment that is the best
starting point:

- **`manifest`** — the report schema. **Go structs are the schema** (no
  `report.schema.json`). `Parse` is lenient (unknown block types leave `Body`
  nil, unknown fields ignored) so a stale renderer degrades gracefully;
  `Validate` is strict (`DisallowUnknownFields` + enum/semantic checks).
- **`render`** — `html/template` → a complete v1-TUI HTML page. The renderer
  **owns every byte of layout and CSS**; manifests carry content only. One bad
  block renders a fallback error panel instead of failing the whole page.
- **`store`** — discovers `report.json` under the central dir and each
  given project's `.harness/`; in-memory index; `Signature()` fingerprint
  drives change detection.
- **`projects`** — discovers project roots (depth-1 children of `scan_roots`
  holding one of the `project_markers` paths — default `.docs/ai` — plus
  explicit `projects`); persists which ones the user hid in an app-owned
  `projects.json`; new projects default to enabled.
- **`status`** — the strict parser for a project's `.docs/ai/STATUS.md`
  roadmap file (format in the package doc). It is the one definition of a
  valid file: `hdeck status check` and the projects view's status board both
  call `Parse`, so "valid" and "renders" cannot disagree. Anything outside
  the grammar is a line-numbered problem, never a guess; the view then shows
  the problems and the source instead of a partial board. Wired in
  `server/status.go`, which opens the file through `os.Root` (never outside
  the project) and flags a board whose repository moved more than a week
  after its "As of" date. That check reads the timestamp of `.git/logs/HEAD`
  and never runs git: a project's git config can name programs to execute.
- **`usage`** — opt-in footer usage monitors. `Build`'s switch is the list of
  valid provider ids; `UnknownProviders` (pinned to it by test) is what lets
  `doctor` name a typo instead of silently ignoring it.
- **`herdr`** — opt-in adapter over the herdr CLI (`herdr … --json`) for the
  mobile inbox: List/Read/Send plus `resolveBin` (launchd-PATH fallbacks).
  herdr's argv parser has no `--` terminator, so `Send` refuses `-`-leading
  values; the server's answer handler also rejects control characters and
  answers over 4 KB. Wired in `server/agents.go` (watcher tick, `GET
  /api/agents`, `POST /api/agents/{key}/answer`, `/agents` shell route).
- **`alerts`** — the Alerts view's store: one JSON file per alert under
  `~/.harness/alerts/<project>/`, written only through this package (CLI
  `alert …`, MCP `raise_alert`/`check_alerts`/…, and `/api/alerts`) under one
  flock. Raise dedupes by `key`; user actions carry a `request_id` so retries
  are no-ops; instructions are a mailbox with a `delivered_seq` cursor.
  `Runner` starts config-defined fixers (argv, never from an alert). Wired in
  `server/alerts.go` (watcher, push fan-out, herdr pane handoff).
- **`thread`** — Thread, the opt-in page at `docs/THREAD.md` (`thread.enabled`):
  observes boards, reports and pinned conversations on request, keeps the
  owner's own acts (done, correct, copy, undo) as dated records, and derives the
  lists from both. `Say` is bound to what was shown, so a changed item is
  refused. All state is one private file under `~/.harness/thread`; `prune` and
  `fade` own retention. `page/` is the one vanilla page, with a hash-based CSP.
- **`threadgate`** — Thread's trust boundary: its own `127.0.0.1` listener on a
  random port, one-time opening pages handed out over an owner-only Unix
  socket, a bearer token per tab, and a live stream whose end locks the page.
  Never add a Thread route to `server`, the phone or the peer API.
- **`threadsource`** / **`checkoutsource`** — the read-only readers behind it:
  one pinned Codex session file, and a checkout's board, reports and commit
  times (Git files are parsed, `git` is never run).
- **`push`** — Web Push delivery, stdlib-only: VAPID (RFC 8292) keypair gen
  + JWT signing, RFC 8291 `aes128gcm` payload encryption (HKDF + AES-GCM),
  HTTP POST to subscription endpoints, plus a JSON-backed subscription store.
  The watcher fires one push per newly-appeared open ask.
- **`server`** — aggregator shell, `/api/reports`, `/api/projects`, `POST
  /api/projects/toggle`, `/events` (SSE), `/r/{project}/{run}` report pages,
  `POST .../respond`. PWA endpoints: `/manifest.webmanifest`,
  `/service-worker.js`, `/icon.svg`. Push endpoints under `/api/push/*`. A 2s
  watcher polls store + projects and broadcasts SSE.
- **`respond`** / **`notify`** — `responses.json` read/write; the configured
  notify command fired when an answer is recorded. Each answer keeps the
  question it was given to (`asked`). `File.For` is the one rule for whether
  an answer still counts and `File.Open` for whether to ask: never read "there
  is an entry under this id" as "answered". `RecordIf` takes the question from
  its check, under the lock that other writers of the report use.
- **`config`** — JSON config at `~/.config/harness-deck/config.json` (or
  `$XDG_CONFIG_HOME/harness-deck/` when set and absolute — an existing legacy
  `~/.config` install keeps winning; `HARNESS_DECK_CONFIG` overrides both);
  every field defaults, so it runs with no config file. `scan_roots` lists
  directories searched for project roots; `project_markers` (default
  `[".docs/ai"]`) is what marks a child as a project. `bind` (default
  `127.0.0.1`) controls the listen interface — set it to a Tailscale IP or
  `0.0.0.0` to reach the dashboard from a phone. `trusted_networks` (default:
  the Tailscale ranges) and `allowed_hosts` feed the server's request guard.
  `tls.cert` + `tls.key`
  enable HTTPS (required for iOS push); issue them with `hdeck cert`.
  `push_subject` sets the VAPID contact for forks/self-hosters (validated at
  load: `https://` or `mailto:`).
- **`assets`** — vendored frontend files embedded for self-contained output.

## Key conventions

- **`CONTRACT.md` is the agent-facing spec and must stay in sync with the
  `manifest` structs.** Any change to report/block fields updates both.
- **The binary is self-describing.** `embed.go` at the repo root
  (`package harnessdeck`) `go:embed`s `CONTRACT.md` + `docs/PUBLISHING.md`, so
  the `contract` subcommand, the MCP `harness-deck://contract` resource, and
  the HTTP `GET /contract.md` route all serve the same embedded bytes —
  version-locked to the build, no repo clone needed. The MCP `initialize`
  handshake also returns an `instructions` string (`internal/mcp/resources.go`)
  so an MCP-connected agent learns when to publish without the skill file. Edit
  `CONTRACT.md` in place; the embed picks it up at compile time.
- **Adding a block type** touches four places: a `Block` struct + registry
  entry in `internal/manifest/`, a `block-<type>` template in
  `internal/render/templates/`, a default title in `render.go`'s
  `defaultTitles` (non-interactive types only), and a row in `CONTRACT.md`.
  The `html` block is the deliberate escape hatch — recurring `html` usage
  is the signal to promote a pattern to a real typed block.
  `TestRegistryCrossCheck` in `internal/render` enforces all four places
  automatically — if you add a registry entry without the rest, the test
  will name exactly what's missing. Interactive types (`ask`/`decision`/
  `approval`) are exempt from `defaultTitles` but must still have a
  template and a CONTRACT.md row. If the new type produces searchable prose,
  add a case to `manifest.BlockText`; if it's interactive, confirm
  `manifest.BlockPrompt` covers it — both helpers live in `internal/manifest/`
  and the cross-check test exercises them.
- **Graceful degradation is a design rule**, not an accident: unknown block
  types, missing `responses.json`, and absent config files all resolve to a
  sensible fallback rather than an error. This extends to writes — `hdeck cert`
  patches `config.json` as a raw map so fields it doesn't know survive.
- **Trust boundary is enforced, not assumed.** There is no login, so
  `internal/server/guard.go` filters every request: client address (loopback,
  this machine, `trusted_networks`), `Host` header (DNS-rebinding defense),
  cross-origin state changes (`http.CrossOriginProtection`), and body size.
  `Server.Handler()` is the bare mux for tests; `Serve` uses
  `GuardedHandler()`. Answers are checked against the report
  (`manifest.CheckAnswer`) before `responses.json` is written. A report page
  also sends `manifest.Asked` of the question as it showed it, and gets 409 if
  the question changed since. The peer API proves the same with its `version`.
- The `html` block and `safeHTML` template func intentionally bypass HTML
  escaping, which is safe only because report pages carry a nonce-based
  Content-Security-Policy (`page.tmpl`): author HTML can style and lay out but
  never run script. Every renderer `<script>` must carry `nonce="{{.Nonce}}"`,
  and renderer markup must not use inline `on*=` handlers — wire listeners in
  script instead. `TestReportPageCSP` enforces both.

## Landing page

`site/index.html` is the static landing page (hand-written HTML/CSS, no build
step). `.github/workflows/pages.yml` assembles it with `docs/screenshots/` and
`docs/brand/` and deploys to GitHub Pages on pushes to `main` that touch them,
served at https://harnessdeck.finklea.dev/ (custom domain set in Settings →
Pages; DNS is a proxied Cloudflare CNAME). It is the only landing page: the
old `harnessdeck-site` repo is retired.
README screenshots come from an isolated demo dataset; keep them in sync with
UI changes.

## Release

Pushing a `vX.Y.Z` tag triggers `.github/workflows/release.yml`. The workflow
requires the tap token and all five signing and notarization secrets before
GoReleaser runs. It packages the core and helper together, signs and notarizes
both macOS executables with Developer ID via quill, publishes the GitHub
Release and commits the formula to `TaylorFinklea/homebrew-tap`.

Signing is load-bearing, not cosmetic: the macOS Application Firewall auto-allows
Developer-ID-signed binaries and silently drops inbound connections to ad-hoc
ones, which is what makes the phone/Tailscale path work out of the box.

## Status and plans (`.docs/ai/`)

- `STATUS.md` is the roadmap board and the place to start: what is shipped, in
  progress and next, what needs the owner, and what is not verified. Only the
  lead session edits it. Run `hdeck status check .` after every edit.
- `decisions.md` holds the durable decisions and their reasons.
- `phases/<slug>-{spec,plan,report}.md` holds the design work of one feature.
- `roadmap.md` and `current-state.md` are history from before the board. Do not
  update them. Check an idea from their lists with the owner before building it.
- `MEMORY.md` holds a few facts that a new session would otherwise relearn.
- `handoff.md` is a private note and never committed, so a fresh clone has none.
  This repo does not ignore it by itself. Write it only after
  `git check-ignore -q .docs/ai/handoff.md` succeeds.
