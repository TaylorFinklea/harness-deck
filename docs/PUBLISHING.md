# Publishing to harness-deck

A walkthrough for anyone — human or agent — who wants their project to show up
in the local harness-deck dashboard. By the end you'll have a `report.json`
that renders, lives under a project the user has registered, and can ask the
user a question whose answer comes back as a file.

The full block vocabulary lives in [`CONTRACT.md`](../CONTRACT.md). This guide
is the on-ramp.

## Choosing what to publish

Codex and Claude Code can use the same workflow through the local MCP server
or the files and CLI described below. Keep unrelated outcomes separate.

| Situation | What the user should see |
|---|---|
| Routine work in progress | Keep trivial updates in the terminal. |
| Substantial work finished | A quiet report in Reports. Include the result, evidence and limits. Use `done` with no interactive blocks. |
| A choice that needs context or must outlive the session | A separate `awaiting-review` report with the question, options and tradeoffs. Use the harness picker for short, immediate choices. |
| A failing check or stuck job that needs attention now | One alert per condition. Reuse its key while it persists. |

### Resuming work in a fresh session

1. Check instructions with `check_alerts` scoped to your project. Reading them
   claims them. A phone note adds context only. The desktop’s “Ask the agent”
   can start work immediately in an available agent pane or through a configured
   fixer. Otherwise the instruction waits in the mailbox for pickup.
2. Find outstanding choices with `list_reports`. Use the row marked
   `source: "central"` (omit `repo_path`) or `source: "project"` with the
   `repo_path` to pass. Call `get_responses` with that row's project, run
   and `repo_path`, and reuse the same address for `update_status` and
   `update_live`. Match the block ID, value and note. Act only on an answer
   whose `counts` is `yes`: the others were given to other words, or may have
   been. Leave unanswered choices pending. If the row is `ambiguous` or not `addressable`, tell the
   user instead of guessing (see [Where a report lives](#where-a-report-lives)).
3. Act within the authorized scope and verify the outcome. For a configuration
   change, read back the saved setting. For a backup, compare the restored
   bytes with the source.
4. Record the choice, change and verification in a quiet follow-up report and
   mark the original decision done. For an incident, reply on the original
   alert with the finding and evidence. Leave failed or unverified repairs
   open with a note. Resolve only when the condition has cleared.

## What you're producing

A **report** is a single JSON file (`report.json`) that describes one run of
your tool. harness-deck:

1. discovers the file under either the central reports directory or the
   project's `.harness/`,
2. renders it into a consistent themed HTML page,
3. lists it on the dashboard (with an open-asks counter if your report
   contains interactive blocks),
4. writes the user's answers to `responses.json` next to your report.

You only own step 1. Everything else is the renderer's job — your job is to
emit content, never layout. There is no HTML in a manifest (except the
deliberate `html` escape-hatch block).

## 60-second smoke test

```sh
# 1. Install harness-deck if you don't already have it.
brew install taylorfinklea/tap/harness-deck

# 2. From inside your project's root:
harness-deck register .

# 3. Write a starter manifest. --in-repo puts it in `.harness/<id>/` next to
#    your code, so it ships with the repo rather than landing in the central
#    reports dir. Add --template <kind> to start from a pre-filled skeleton
#    (see "Start from a template" below) instead of a blank prose block.
harness-deck new --in-repo --title "hello from <your-tool>"

# 4. Validate it before publishing — strict schema check.
harness-deck validate .harness/<id>/report.json

# 5. Look at it.
harness-deck serve   # then open http://127.0.0.1:7420
```

You should see your project appear in the sidebar and a single report under
it. Edit the JSON file and the dashboard live-reloads (~2s).

For full host setup — persistent service, Linux `loginctl` linger, macOS
LaunchAgent, Tailscale HTTPS, and phone push — see
[`docs/SETUP.md`](SETUP.md).

## Start from a template

`harness-deck new --template <kind>` scaffolds a report already shaped for a
common kind of work, so you fill in placeholders instead of assembling the
block list by hand. The template also supplies a default `--title` and
`--kind` (both overridable), so the common case is one flag.

| `--template` | pre-filled blocks |
|---|---|
| `audit` | prose summary · findings `table` · `recommendations` · `warn` callout |
| `review` | prose scope · `recommendations` (comments) · `approval` sign-off |
| `progress` | prose status · `recommendations` (next steps) |
| `decision` | prose context · `decision` (A/B) |
| `idea` | prose pitch · yes/no `ask` |

```sh
harness-deck new --template audit                 # title + kind default from the template
harness-deck new --template decision --title "Adopt X?"
```

Templates that carry an interactive block (`review`, `decision`, `idea`)
scaffold as `status: "draft"`; fill in the placeholders, then flip `status`
to `awaiting-review` so the question surfaces on the dashboard. Without
`--template` you get a single placeholder prose block.

## Where to write the file

You choose one of two locations, whichever fits your run model:

| Location | Path | When to use |
|---|---|---|
| **Per-project** | `<project-root>/.harness/<run>/report.json` | Reports that belong to a repo, are short-lived, and you want auto-discovered along with the project. |
| **Central** | `~/.harness/reports/<project>/<run>/report.json` | Cross-repo work, ad-hoc runs, or runs that outlive any one checkout. |

`<run>` is any stable id you want — a timestamp (`20260526-104210`), a hash,
or your harness's session id. harness-deck never invents one for you; the
directory is yours and may also contain artifacts (logs, diffs,
intermediate files).

A project shows up in the dashboard once it's been registered with
`harness-deck register <path>` **and** it has a `.docs/ai/` directory.
(The `.docs/ai/` requirement is intentional — it's how harness-deck
distinguishes a real project from any other directory under `scan_roots`.)

## The minimum viable manifest

This is the smallest legal report. Save it as `report.json`:

```json
{
  "schema":  "harness-deck/report@1",
  "id":      "20260526-104210",
  "project": "your-project",
  "harness": "your-tool",
  "title":   "First run",
  "status":  "awaiting-review",
  "created": "2026-05-26T10:42:10Z",
  "blocks": [
    {
      "type": "prose",
      "title": "what happened",
      "markdown": "Ran the **initial pass**. Found 3 things worth surfacing.\n\n- one\n- two\n- three"
    }
  ]
}
```

That's it. The renderer will give you a fully themed page.

Run `harness-deck validate report.json` after every write — the validator is
strict (unknown fields are errors; enum values are checked) so it catches
typos that the lenient parser would silently drop.

Atomic writes are recommended (write to a temp file, then `rename(2)`):
harness-deck polls every 2s and may catch a partial write otherwise. Every
tool inside harness-deck does this already; do the same.

## The most useful blocks (in order)

You can ship 90% of useful reports with just these four block types.
The rest of the vocabulary is in [`CONTRACT.md`](../CONTRACT.md).

### `prose` — Markdown panel

Drop-in for any narrative section. Supports headings, lists, **bold**,
*italic*, `inline code`, fenced code blocks (rendered with a copy button),
tables (`| h | h |` / `| - | - |` / rows), `> ` blockquotes, GitHub task
lists (`- [x]` / `- [ ]`), `---` horizontal rules, and inline links
(`[text](url)` or `<https://…>`).

```json
{
  "type": "prose",
  "title": "summary",
  "markdown": "Hot path is **84% covered**.\n\n```bash\nrun tests\n```"
}
```

### `recommendations` — numbered next-steps

When you want the user to see "do these N things next."

```json
{
  "type": "recommendations",
  "items": [
    {"id": "r1", "owner": "platform",  "markdown": "Reindex `users.email` before cutover."},
    {"id": "r2", "owner": "data",      "markdown": "Backfill `events.tags` opclass on a replica first."}
  ]
}
```

### `callout` — info / warn / error aside

For one-line "heads up" content.

```json
{
  "type": "callout",
  "level": "warn",
  "tag":   "rollback",
  "markdown": "WAL diverges after the writer flip. **Decide before** you run the cutover."
}
```

### `ask` — pose a question

This is what makes the report interactive. The user's answer comes back to
you in `responses.json` (see below).

```json
{
  "type": "ask",
  "id":   "ship-decision",
  "prompt": "Ship now, or wait until after the freeze?",
  "mode":   "choice",
  "options": ["ship", "wait"]
}
```

`mode` is one of:

- `choice` — user picks from `options[]`.
- `yesno` — user picks yes or no. No `options` needed.
- `text` — free-form text response.

The two other interactive blocks (`decision`, `approval`) are documented
in `CONTRACT.md` — same response shape, different UI affordance.

## Reading the user's answer

When the user answers, harness-deck writes a sibling file to your report:

```jsonc
// <run-dir>/responses.json
{
  "run": "20260526-104210",
  "project": "your-project",
  "updated": "2026-05-26T10:47:01Z",
  "responses": {
    "ship-decision": {
      "block": "ship-decision",
      "value": "ship",
      "note":  "",
      "at":    "2026-05-26T10:47:01Z",
      "asked": { "type": "ask", "id": "ship-decision", "prompt": "Ship it?", "options": ["ship", "hold"] }
    }
  }
}
```

The `responses` map is keyed by your interactive block's `id`. Read it at
the start of your next run (or as a session-start hook) to pick up answers
the user gave between invocations. The server only records answers your
report offered (an approval is exactly `approved` or `changes-requested`, a
choice is one of your `options`), so you can match on the value directly.

If `responses.json` doesn't exist, the user hasn't answered yet — no error,
just an empty answer set. Ignore the file unless its `project` and `run` are your
report's. Otherwise it came with a copied folder or an earlier report.

`asked` is the question as the user saw it. The answer is for those words only.
If you change an answered question, even to fix a typo, a report that awaits
review asks the user again. So put what you want approved into the question
itself, leave answered questions alone, and use a new `id` for a new decision.
`publish_report` tells you if you changed one, and `get_responses` says which
answers still count. See
[CONTRACT.md](../CONTRACT.md#what-an-answer-was-given-to-asked).

## Driving the lifecycle from the harness

The `status` field changes the report's accent in the inbox. You're free to
set it however your harness models a run; a typical progression is:

- `draft` — written but not ready for the user yet. Interactive blocks in a
  `draft` do **not** count as open asks or fire notifications; they still
  render and stay answerable on the report page. Flip to `awaiting-review` when
  the questions are real.
- `awaiting-review` — questions are live, the user should look.
- `answered` — user has responded, harness has not yet acted on it.
- `done` — terminal state.

You can also opt into a `kind`: most are just labels (`audit`, `progress`,
`idea`, …), but `kind: "roadmap"` lands the report in the **projects** view
alongside that project's `.docs/ai/roadmap.md`.

## Optional but recommended

- **Validate in CI** — `harness-deck validate path/to/report.json` is exit-0
  on success. Hook it into whatever guards your harness's outputs.
- **Use absolute, RFC 3339 `created` timestamps** — relative or vague ones
  break ordering in the inbox.
- **Reach for an existing block before `html`** — the `html` escape hatch
  exists so you're never blocked, but a real typed block survives renderer
  upgrades. If you find yourself reaching for `html` repeatedly, that's a
  signal a new block type should be promoted.
- **Keep one report per run.** Updating a manifest in place is fine; the
  store fingerprints content + mtime and re-renders. Multiple runs go in
  separate `<run>` directories.

## A complete worked example

For a non-trivial report that exercises ~10 block types, see
[`samples/postgres-audit.report.json`](../samples/postgres-audit.report.json).
That file is the renderer's reference fixture and is kept current with
the manifest schema.

## Optional: publish via MCP instead of file writes

The file path described above is the canonical, durable contract. If your
harness already speaks **Model Context Protocol** (MCP), you can call
harness-deck's tools instead of writing `report.json` yourself — they
end up doing exactly the same atomic file writes.

Use the absolute path to the binary when registering it.

```sh
claude mcp add --scope local harness-deck -- "$(command -v hdeck)" mcp   # Claude Code, this project
codex mcp add harness-deck -- "$(command -v hdeck)" mcp                  # Codex, this user
```

That registers `harness-deck` as a stdio MCP server (`hdeck mcp` is a
subcommand of the same binary). Remove it with `claude mcp remove --scope
local harness-deck` or `codex mcp remove harness-deck`. See [setup and approvals](SETUP.md#7-optional-harness-publishing-integration).

| tool | purpose |
|---|---|
| `publish_report` | atomic-write a full manifest, validating first |
| `validate_report` | validate without writing |
| `update_status` | flip status (draft / awaiting-review / answered / done) |
| `update_live` | push in-flight telemetry (step, elapsed, tokens, …) without rewriting the full manifest |
| `get_responses` | read responses.json for a run, with whether each answer still counts |
| `list_reports` | the inbox-style index, with where each copy is stored |

### Where a report lives

`publish_report` writes to the central reports dir by default, or to
`<repo_path>/.harness/<id>/` when you pass `repo_path`. The other tools
also default to central storage. A fresh session
can find the right copy using these fields in `list_reports`.

| field | meaning |
|---|---|
| `source` | `central`, `project` (in a repo's `.harness/`) or `archify` (read-only saved visual) |
| `repo_path` | for `project` rows, pass it unchanged to `get_responses`, `update_status` and `update_live` |
| `addressable` | `false` when the file sits somewhere those tools can't reach, e.g. a nested `.harness/a/b/` or a central folder that doesn't match its project and id |
| `dashboard` | `false` when the dashboard shows a different copy with the same project and id, so the user can't answer this one there |
| `ambiguous` | the same project and id are stored more than once. The `warnings` field lists every copy |

Those three tools check that the report at the address has the project and
id you named, and refuse otherwise, so a `repo_path` for one project can't
change another's report. A miss creates no files and points to other
indexed copies when available. Publishing also checks existing report and
answer identities before overwriting a run. When another indexed copy
exists, `get_responses` and `update_status`
say which one the call used. `publish_report` warns when a repository
is outside discovery or another copy hides the published report.

Use this when it's a lower-friction path for your harness. Use the file
path when you want zero coupling, when you want to publish to a remote
machine that mounts the reports dir, or when MCP isn't available.

## Surfacing live progress

For long-running operations, populate the optional `live` field in your
manifest. The dashboard pulses a banner above the report and a dot in
the inbox while `live.updated` is within the last 60 seconds:

```jsonc
"live": {
  "updated":    "2026-05-26T10:42:10Z",
  "step":       "running tests · pkg/parser",
  "elapsed_ms": 42000,
  "tokens":     14230,
  "cost_usd":   "0.42",
  "progress":   0.63
}
```

The MCP `update_live` tool is the cheap way to push these updates every
few seconds; it merges into the manifest's `live` field without
rewriting other fields.

## Where the notifications go

Each host can deliver notifications through these optional channels.

- **Web Push** — installed PWA on your phone or browser (after running
  `harness-deck vapid` and subscribing in `/settings`).
- **Native iPhone** — the development app can opt into generic banners
  for new unanswered `decision` and `approval` blocks in `awaiting-review`
  reports and for critical alerts. Ordinary `ask` blocks stay quiet.
- **Configured fan-out destinations** — Slack incoming webhooks,
  Discord webhooks, or generic HTTP webhooks listed under
  `notifications` in `config.json`. See the README's "Notification
  fan-out" section for the schema, or add them from the settings view
  (`5` key in the dashboard).

Per-destination project allowlists let you route work asks to `#team`
and personal asks to your Discord without crossing wires. Fan-out fires
once per newly-appeared open ask — answered, archived, or duplicate
asks don't re-fire. An answered question that you change is announced once more
for each new wording.

## Raising an alert (when something needs the user now)

Raise an alert when a current failure needs attention. For example, a nightly
backup could not complete.

```sh
harness-deck alert raise --title "Nightly backup failed" --key nightly-backup \
  --severity warning --source "claude-code:backup-check" \
  --detail "restic exited 1: repository locked"
```

- Use a stable `--key` per condition. A check that runs every 10 minutes and
  raises the same key bumps one alert's count; the user is paged once.
- `warning` and `critical` can trigger Web Push. Only `critical` can trigger
  a native iPhone banner. Use `info` for items that can wait.
- When the condition clears, resolve it yourself:
  `harness-deck alert resolve --id <id> "backup ran clean"`.

The user can ack, resolve, or leave a note marked "ask the agent to do this".
That note is an **instruction** for you. Pick instructions up at the start of
your work in a project:

```sh
harness-deck alert inbox            # JSON; marks them picked up
harness-deck alert inbox --peek     # look without marking
```

Act on them, then report back with `alert note` or `alert resolve`. If you run
on a schedule, make `alert inbox` the first step of every run. MCP clients use
`raise_alert`, `check_alerts`, `note_alert`, `resolve_alert` and `list_alerts`
instead. The full rules are in `CONTRACT.md` under "Alerts".

## Getting unstuck

- `harness-deck validate <file>` — strict schema check.
- `harness-deck render <file> -o out.html` — render without the dashboard.
- `harness-deck serve` then watch `/api/reports` — the live index.
- `~/.config/harness-deck/config.json` — bind, TLS, scan roots, optional
  `notify_command` that fires whenever the user records an answer.
- [`docs/SETUP.md`](SETUP.md) — install, persistent service, Tailscale, and
  push-notification setup.

Found a rough edge? File it at
<https://github.com/TaylorFinklea/harness-deck/issues>.

## Archify visuals

Generate a diagram or explainer with Archify in Codex, Claude Code or Copilot CLI.
Run Archify from the project root and keep its HTML, delivery and full finalize
receipts in a run folder under `.archify/`. A summary alone cannot verify
the delivery. Deck never launches an agent or Node.

To enable **Automatically collect Archify reports**, set `"archify": {"auto_import": true}`
in the Deck configuration and restart the service. Collection defaults to off.
It includes old and new reports in every enabled project, including newly
discovered projects. Anyone with access to this Deck may read the imported
content, including source material embedded in the HTML.

For a single import, even with automatic collection off, use
`hdeck archify import /path/to/visual.html --project /path/to/enabled/project`.
This also restores an explicitly deleted version. Register and enable the
project first. Only completed Archify v1 deliveries qualify. Native diagrams
require browser verification. Explainers can omit it when not requested.

Deck keeps snapshots next to the configured central directory, appending
`.archify` to its name. Each project keeps one version per distinct
HTML digest. Hiding a project hides its snapshots. Removing the original or
turning off collection leaves saved versions intact. Delete in Deck removes
only that copy and suppresses automatic reimport of those bytes.

The isolated viewer targets Archify 3.3.5. Unsupported scripts cannot run.
Network access, external navigation, exports and nested readers are restricted.
Use the original trusted file for features unavailable inside Deck. Preserve
the embedded license notices when redistributing a visual and check rights
to any logos or other third-party content.

### Roadmap snapshots

For projects where the owner has authorized roadmap snapshots, the lead
agent refreshes the visual when updating a milestone, blocker, decision or
verification gap materially changes what can proceed. Skip cosmetic changes.
Deck never starts an agent. From the enabled project root:

1. Run `hdeck status check .` and `hdeck archify roadmap --project .`.
   Save the first field as the board SHA-256. If the second field is a run
   ID, reuse that snapshot and stop. This also handles a board reverting
   to a previous version. Stop on errors.
2. Use the Archify skill to author a dated explainer in a fresh run folder
   under `.archify/`. Use only the checked STATUS.md. Show what is blocked,
   what a choice unlocks and what can proceed. Draw a dependency only when
   the board states it. Keep inferences separate and labeled. Card order
   never establishes a dependency. Include Needs you and Not verified,
   flag missing evidence, and never claim live activity. Keep the meaning
   clear in text or steps because Deck suppresses nested readers. Inspect
   all embedded content for sensitive details before generating the HTML.
3. With `run` set to the new folder, `hash` to the saved first field and
   `ARCHIFY_CLI` to the skill's bin/archify.mjs, run:

   ```sh
   ARCHIFY_UPDATE_CHECK_DISABLED=1 node "$ARCHIFY_CLI" finalize explainer \
     "$run/candidate.archify.md" "$run/roadmap.html" --json > "$run/roadmap.finalize.json" &&
   hdeck archify import "$run/roadmap.html" --project . --roadmap "$hash"
   ```

4. Repeat the roadmap check and confirm the saved run ID. If the board
   changed during generation, start again with the updated board. Report
   failures without deleting older versions or enabling collection.
   When collection is already enabled it may import the visual first.
   Linking it preserves the saved copy, its archive state and deletion
   protections. Never restore a deleted version as part of a refresh.

Projects shows the newest matching version and links other unarchived
versions. If no version matches, even after a date-only edit, it shows the
latest with a warning. Missing or invalid boards leave freshness unknown.
A match verifies the source bytes recorded by the agent, not the accuracy
of its interpretation.
