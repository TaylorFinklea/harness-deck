# harness-deck — current state

> **History.** `STATUS.md` replaced this file in December 2026. It is no longer updated, and parts of it are out of date.

_Loop state only. Shipped-work history → roadmap.md; rationale → decisions.md._


## 2026-12-07 — Alerts v1 (PR open)

- Branch `claude/project-thread-cpflp9`: new Alerts view separate from reports.
  Spec: `.docs/ai/phases/alerts-spec.md`. Store + fixer runner in
  `internal/alerts`, server wiring in `internal/server/alerts.go`, CLI
  `alert …`, MCP alert tools, `aggregator-alerts.js` tab.
- Verified: `go test ./...` green; browser suite 31/31; manual run with a fake
  fixer script: instruction → fixer started → fixer resolved via CLI → exit 0
  recorded; desktop + phone screenshots of the tab.
- Still human-gated: a real `claude -p` fixer and a real session hook on the
  user's Mac, then release.

## 2026-12-07 — phone answers can't be typed twice (branch `claude/project-thread-yomh24`)

- Answer ids + 202 "unconfirmed" on the herdr answer path (decisions.md
  2026-12-07). Eval: `go test ./internal/server -run
  'TestAnswerDeliveryEval|TestAnswerDoubleTap' -v` (fails on the old handler).
- Verified: `go test ./...` + `-race` on server green; Playwright phone run
  against a fake herdr that types then times out: card shows "may already be
  delivered", retry types nothing, card clears; force path and happy path OK.
- Next: design an agent publishing eval with Taylor (they want to co-design
  it to learn eval-making).

## 2026-12-05 — herdr mobile inbox merged up to main (PR open)

- Branch `claude/project-thread-tcp1z0` = `feat/herdr-mobile-inbox` + a merge
  of main (v0.2.18: beads Backlog, request guard, a11y). Both features coexist
  (config, routes, SSE events, views). herdr setup is now SETUP.md §10.
- Hardening on top: herdr calls time out after 10s; answers reject control
  chars/newlines and >4 KB; `agents` tab gated on `window.HD_AGENTS` like
  Backlog; an `agents` SSE fires when an entry clears; card shows send errors.
- Verified: `go test ./...` green, fake-herdr browser run (phone viewport):
  card renders, prefill doesn't submit, `-n` refused with reason, `yes`
  delivered, card clears; cross-site POST 403, rebound Host 421.
- Still human-gated: one real blocked-agent → phone push → answer check after
  merge, then release.

## 2026-11-24 — v0.2.18 released (trust boundary + public face)

- Branch: `main`, tracking `origin/main`. PR #2 (`security-and-polish`) merged
  as `78d7b57`; tagged `v0.2.18` on that commit. GoReleaser run green: signed +
  notarized macOS binaries, 5 assets, tap formula at 0.2.18.
- Release notes open with an upgrade warning: LAN-only (non-Tailscale) phones
  now get 403 until their range is in `trusted_networks`; unknown `Host` gets
  421 (`allowed_hosts`); cross-origin writes refused; answers validated; report
  CSP. Rationale: decisions.md 2026-11-19.
- Landing page: `site/` via `.github/workflows/pages.yml` (source = GitHub
  Actions), moving to https://harnessdeck.finklea.dev/ (2026-12-05; replaces
  the retired `harnessdeck-site` repo; decisions.md). Was at
  taylorfinklea.github.io/harness-deck/, which redirects once the custom domain
  is set. Repo homepage URL needs
  updating to the new domain; social preview is `docs/brand/og.png` (verified byte-identical).
- Portfolio case study (taylor.finklea.dev/work/harness-deck, repo
  `portfolio-new`) refreshed and merged (PR #3): cover/og images, safety
  section matches the shipped guard, links the landing page.
- Local host: Homebrew service runs 0.2.18 on 127.0.0.1:7420.
  `~/.config/harness-deck/config.json` now sets `scan_roots: ["~/git"]`
  (default `.docs/ai` marker → 34 projects). `hdeck doctor` exits 0, no
  warnings.

## Validation

- `go build`, `go test ./...`, gofmt clean on the tagged commit; CI (incl.
  govulncheck) green on main. Browser suite 30/30 on the PR.
- Live probes on an isolated server before merge: cross-site answer 403,
  rebound Host 421, html-block script/onerror blocked, real approve/archive
  clicks work.

## Next

- Dogfood: register the MCP server (`claude mcp add harness-deck -- hdeck mcp`)
  so agents publish without shelling out; few reports land today.
- Phone path on the local host: `bind`, `hdeck cert`, `hdeck vapid` (not yet
  configured here — the dashboard is loopback-only).
- Untracked `.beads/` at the repo root: commit or gitignore.
- Existing broader case left out of scope: if an arbitrary keyboard-focused
  dynamic control is replaced while a dialog is open, closing falls back to
  visible content rather than resolving an equivalent replacement.

## Blockers

- None.
