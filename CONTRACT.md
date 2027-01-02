# The harness-deck report contract

This is the spec a harness (Claude Code, Pi Mono, OpenCode, …) follows to
publish a report to harness-deck. A report is a single JSON file; harness-deck
renders it into a consistent themed page and aggregates it into the dashboard.

> New here? [`docs/PUBLISHING.md`](docs/PUBLISHING.md) is the gentler
> walkthrough — minimum viable manifest, the 60-second smoke test, and the
> handful of blocks that cover 90% of reports. This file is the exhaustive
> reference.

## Where to write the file

Write `report.json` into a run directory, in **either** location:

- **Central:** `~/.harness/reports/<project>/<run>/report.json`
- **Per-project:** `<project-root>/.harness/<run>/report.json`

`<run>` is any stable id for the run. The directory may also hold artifacts;
harness-deck writes `responses.json` next to `report.json` (see below).

Validate before publishing: `harness-deck validate path/to/report.json`.

## Top-level fields

```jsonc
{
  "schema":  "harness-deck/report@1",   // required, exact value
  "id":      "0x4a2f",                  // required, the run id
  "project": "acme-platform",           // required, groups reports
  "harness": "claude-code",             // required, who produced it
  "agent":   "claude-sonnet-4.5",       // optional, model id
  "title":   "14 → 16 readiness audit", // required
  "scope":   "postgres",                // optional, highlighted before the title
  "kind":    "audit",                   // optional: audit | progress | idea | roadmap | …
  "status":  "awaiting-review",         // required: draft | awaiting-review | answered | done
  "created": "2026-05-18T18:39:50Z",    // required, RFC3339
  "verdict": "conditional-go",          // optional, headline conclusion
  "tags":    ["devops", "backend"],      // optional, searchable labels rendered as chips
  "meta":    [{"key": "cost", "value": "$1.84"}],   // optional, ordered run metadata
  "related": [                           // optional, cross-report links
    {"id": "spec-run-01", "rel": "spec"},
    {"id": "audit-run-07", "project": "other-project", "rel": "audit", "label": "Security audit"}
  ],
  "blocks":  [ /* ordered content blocks — see below */ ]
}
```

A report with `kind: "roadmap"` also appears in the dashboard's roadmap view.

### Optional: `related` — cross-report links

The `related` array links this report to other reports, rendering a "related"
panel on the report page. Each entry is a typed pointer to another report:

```jsonc
{
  "id":      "spec-run-01",        // required — the target report's id (run)
  "project": "other-project",      // optional — defaults to THIS report's project
  "rel":     "spec",               // optional — free-text relationship label (spec | audit | follows | …)
  "label":   "Spec: Feature X"     // optional — display text; defaults to id when empty
}
```

Each entry renders as a link to `/r/{project}/{id}`. Forward links to
not-yet-published reports are valid — the link will resolve once the target
report is published.

### Optional: `tags` — searchable labels

`tags` is an optional array of short string labels:

```jsonc
"tags": ["devops", "backend"]
```

Tags are rendered as small chips below the report title in the banner area.
They are also queryable via the search query language:

| Query | Semantics |
|---|---|
| `tags = devops` | Matches if **any** tag equals `devops` (case-insensitive) |
| `tags IN (devops, backend)` | Matches if **any** tag is in the list |
| `tags != devops` | Matches if **no** tag equals `devops` (excluded when the tag is present) |
| `tags NOT IN (devops, backend)` | Matches if **no** tag is in the list |
| `tags ~ ops` | Matches if **any** tag contains `ops` |

An empty or whitespace-only tag is rejected by `harness-deck validate`.

### Optional: `live` — in-flight telemetry

An active harness can publish a `live` block to surface real-time progress
on the report page (a pulsing banner) and in the inbox (a pulsing dot
with the current step). Every field except `updated` is optional.

```jsonc
{
  // ... other top-level fields ...
  "live": {
    "updated":    "2026-05-26T10:42:10Z", // required when `live` is set
    "step":       "running tests · pkg/parser",
    "elapsed_ms": 42000,                  // since the run started
    "tokens":     14230,                  // cumulative
    "cost_usd":   "0.42",                 // string for precision
    "progress":   0.63                    // 0..1 fraction
  }
}
```

The dashboard treats a run as **live** when `live.updated` is within the
last 60 seconds; older reports still show their last reported state but
the pulse stops. Re-write the manifest (or call the MCP `update_live`
tool) every few seconds while the run is active.

## Content blocks

`blocks` is an ordered list. Every block has a `type`; most accept an optional
`title` (panel heading) and `pills` (`[{"text": "...", "level": "ok|warn|err"}]`).
The renderer owns all layout — blocks carry content, never markup. An unknown
block type degrades to a visible error panel rather than breaking the report.

| type | purpose | key fields |
|---|---|---|
| `prose` | Markdown text panel | `markdown` |
| `metrics` | metric grid + optional bars | `metrics[]` (`label,value,unit,delta,trend,spark,color`), `bars[]` |
| `risks` | severity register | `risks[]` (`severity: crit\|high\|med\|low`, `label`, `pct`), `callouts[]` |
| `diff` | code diffs | `files[]` (`path,lang,lines[]` where line `kind: ctx\|add\|del\|hunk`) |
| `timeline` | event log | `events[]` (`time,kind,markdown`) |
| `compare` | A/B comparison | `a`, `b` (each `tag,title,items[]` with item `kind: pro\|con\|neu`) |
| `recommendations` | numbered actions | `items[]` (`id,owner,markdown`) |
| `callout` | info/warn/err aside | `level`, `tag`, `markdown` |
| `barchart` | labeled bars | `bars[]` (`label,pct,color`) |
| `table` | columnar data | `columns[]`, `rows[][]` |
| `archify` | imported visual, bound to its stored snapshot by Deck | `digest` (lowercase SHA-256), `description?` (plain text) |
| `html` | raw HTML/CSS/SVG canvas — full control inside panel chrome | `html` |
| `card-grid` | responsive grid of titled cards | `cards[]` (`title`, `markdown?`, `pills?`) |
| `ask` | interactive question (choice / yesno / text / multi) | `id`, `prompt`, `mode`, `options[]` |
| `decision` | interactive A/B choice | `id`, `prompt`, `a`, `b` (same shape as `compare`) |
| `approval` | interactive sign-off | `id`, `prompt` |

Markdown fields support paragraphs, `# headings`, `- lists`, `**bold**`,
`*italic*`, `` `code` ``, fenced ``` ```lang ``` ``` blocks (rendered with a
copy button), GitHub-style tables (`| h | h |` / `| - | - |` / rows),
`> ` blockquotes, and links (`[text](url)` or `<https://…>`). See
`samples/postgres-audit.report.json` for a complete worked example.

### The `html` block

The `html` field is rendered **verbatim** as the contents of an isolated
**shadow root** inside the themed panel — arbitrary HTML, inline `<style>`, and
`<svg>` all work. It's the canvas for one-off rich content (custom layouts,
rendered mock-ups, inline charts) that markdown and the typed blocks can't
express; prefer a typed block for any *recurring* shape so it restyles with the
renderer and stays consistent.

Because the block is isolated:

- **Your `<style>` and selectors stay inside the block** — they can't leak out
  and restyle the dashboard, and the page's CSS won't bleed into your markup.
  Style freely with bare selectors (`div { … }`) or inline `style="…"`.
- **No JavaScript runs** — not `<script>` tags, not inline `on*=` handlers,
  not `javascript:` URLs, and forms can't submit. Report pages carry a
  Content-Security-Policy that only admits the renderer's own scripts, so html
  blocks are for layout/visuals, not interactive widgets. (Need interactivity?
  That's a feature request for a typed block.)
- **The Tokyo Night theme variables are available** (CSS custom properties
  inherit through the shadow boundary), so use them for colors that adapt to
  light/dark and restyle with the theme instead of hardcoding hex:

  `--tn-bg` `--tn-bg-dark` `--tn-bg-highlight` · `--tn-fg` `--tn-fg-dark`
  `--tn-comment` · `--tn-blue` `--tn-cyan` `--tn-purple` `--tn-green`
  `--tn-yellow` `--tn-orange` `--tn-red` `--tn-magenta` `--tn-teal` ·
  semantic: `--tn-ok` `--tn-warn` `--tn-err` `--tn-info` · `--tn-rule` (hairline).

  ```json
  { "type": "html", "html": "<div style=\"color:var(--tn-fg);border:1px solid var(--tn-rule);padding:10px\">themed <b style=\"color:var(--tn-green)\">ok</b></div>" }
  ```

  Images, SVG, video, and tables are capped to the panel width and the block
  scrolls horizontally if its content is wider, so a wide layout won't break
  the page.

### Interactive blocks

These pose a question; the user's answer is recorded in `responses.json`. Each
needs a unique `id` within the report.

- **`ask`** — `{id, prompt, mode: "choice"|"yesno"|"text"|"multi", options[]}` (options
  required for `choice` and `multi`). For `multi`, the user checks one or more
  options and submits them together; `responses.json` records a joined `value`
  (comma-separated) plus a `values: []` array of the individual selections.
- **`decision`** — `{id, prompt, a, b}` — same A/B shape as `compare`; records
  the chosen side's `tag`.
- **`approval`** — `{id, prompt}` — records `approved` or `changes-requested`.

The server records an answer only if the report offered it: a `choice` or
`multi` answer must come from `options`, `yesno` is `yes` or `no`, a
`decision` is one of its two `tag`s, an approval is exactly `approved` or
`changes-requested`, and a `text` answer is non-empty. Anything else is refused
with `400`, so a harness can match on these values without defensive parsing.

**An answer is for the words it was given to.** If you change a question after
the user answered it, the answer stops counting, and in an `awaiting-review`
report the user is asked again. Any edit to the block counts, even a typo:
title, pills, prompt, mode, options and both sides with their items. The rest of
the report does not. So:

- Put what is being decided or approved into the question itself. A change to
  the prose around it asks nobody again.
- Leave an answered question as it is. Use a new `id` for a new decision.
- Never use one `id` for two questions. Neither can be answered then.

## Versioning

The `schema` field follows the `<family>@<N>` format — currently
`harness-deck/report@1`. The family is `harness-deck/report`; the version is a
positive integer.

**Lenient parse / strict validate split:**

- `Parse` accepts any version of the canonical family. A manifest written by a
  newer harness (e.g. `harness-deck/report@2`) will still load: known blocks
  decode normally; unknown block types degrade to visible fallback panels. A
  different family (e.g. `other-tool/report@1`) is rejected immediately.
- `Validate` (run by `harness-deck validate`) only accepts the exact set of
  versions this binary knows. A newer version produces an error that says the
  schema is "newer than this binary supports — upgrade harness-deck".

**For publishers:** always write the exact schema string shown in the top-level
fields example above. Only upgrade `@N` when you intentionally target a newer
harness-deck release that documents the new version.

## Consuming responses

When the user answers, harness-deck writes `responses.json` into the run
directory:

```jsonc
{
  "version": 1,
  "run": "0x4a2f", "project": "acme-platform",
  "updated": "2026-05-20T00:44:27Z",
  "responses": {
    "token-strategy": { "block": "token-strategy", "value": "semantic tokens",
                        "note": "", "at": "2026-05-20T00:44:27Z",
                        "asked": { "type": "ask", "id": "token-strategy",
                                   "prompt": "Which tokens?",
                                   "options": ["semantic tokens", "inline literals"] },
                        "prior": [
                          { "value": "inline literals", "at": "2026-05-19T22:10:03Z" }
                        ] }
  }
}
```

A harness reads `responses.json` from the run directory (e.g. in a session-start
hook) to pick up the user's answers, keyed by interactive-block `id`. Ignore the
file unless its `project` and `run` are your report's: otherwise it came with a copied folder,
or with a report that was there before. Deck does the same, asks the user again,
and then keeps the other file as `responses.json.other-<time>`.

### What an answer was given to: `asked`

`asked` is the question as the user saw it. Before you act on an answer, compare
it with what your report asks now, or call the MCP tool `get_responses`, which
does that and adds `counts` to each answer:

| `counts` | Meaning |
|---|---|
| `yes` | The answer is for what the report asks now. |
| `other-words` | You changed the question after it was answered. Don't act on it. |
| `not-known` | There is no `asked`, and the file of a report that awaits review was written after the answer. Or two questions share the `id`, or the answer names another question in `block`. Don't act on it. |
| `not-asked` | The report has no such question now. |

After `other-words` and `not-known`, a report that is `awaiting-review` asks the
user again. Answers from before this field existed have no `asked`. Nor do
answers in a file that an older harness-deck wrote to after that, because it
drops the field. If you write to `responses.json` yourself, keep it.

### `version` field

`responses.json` carries a top-level `"version"` integer. The current value is
`1`. Files written by older harness-deck versions lack the field (it unmarshals
as `0`); treat `version: 0` as equivalent to `version: 1` — the format is the
same, just pre-history. Always read the current `value` from each response
regardless of version.

### Per-response `prior` history

Each response in `responses.json` may carry a `"prior"` array of superseded
answers, ordered **newest-first**. Each entry is:

```jsonc
{ "value": "inline literals", "values": ["a","b"], "note": "...", "at": "2026-05-19T22:10:03Z", "asked": { } }
```

Fields follow the same conventions as the parent response (`values` is omitted
when empty, `note` is omitted when empty). `asked` is omitted in the oldest
entries once the file grows above 200 KiB. The array is capped at 20 entries;
older answers are silently dropped. Re-answering with the same value still adds
a history entry — the history is a timeline, not a dedup log.

A harness that only needs the current answer can ignore `prior` entirely; it is
advisory context.

### Optional answer note

Interactive answers may carry an optional free-text `note`. The UI surfaces a
small "optional note…" input beside the buttons on the button-based prompts —
`ask` (choice / yes-no), `decision`, and `approval`; the free-text `ask` mode
omits it (its answer is already prose). The note is stored in the `note` field
of the response and rendered next to the recorded answer on the report page.

### SSE `response` event

The `/events` endpoint (Server-Sent Events) emits two event types:

- `event: change` — store changed; client should re-fetch `/api/reports`.
- `event: response` — user just answered an interactive block; data is a JSON
  object `{"project":"…","run":"…","block":"…","value":"…"}`.

A live harness can `addEventListener('response', …)` on the EventSource to be
pushed the answer instantly instead of polling `responses.json`. The event and
the notify command below only say that an answer came in. Read it afresh from
that report before you act on it, because the report may have changed since.

### Notify command environment

When the configured notify command runs, it receives:

| Variable | Content |
|---|---|
| `HD_PROJECT` | project id |
| `HD_RUN` | run id |
| `HD_BLOCK` | block id that was answered |
| `HD_RUN_DIR` | absolute path to the run directory |
| `HD_RESPONSE_VALUE` | the answer value (plain string) |
| `HD_RESPONSE_JSON` | `{"block":"…","value":"…","note":"…"}` |

## Alerts

Alerts are separate from reports. A report is the finished artifact of a run;
an alert is a short signal that something needs the user **now** (a failing
check, a stuck job, something only they can fix). Raise one only when that is
true. Both `warning` and `critical` can trigger Web Push. Only `critical`
can trigger a native iPhone banner.

Alerts are written through harness-deck, never as files you author: the CLI
(`harness-deck alert …`), the MCP tools, or `POST /api/alerts`. They live at
`~/.harness/alerts/<project>/<id>.json` (config `alerts.dir`).

### Raising

| field | required | meaning |
|---|---|---|
| `project` | yes | project name; the CLI defaults it to the git repo's directory name |
| `title` | yes | one-line summary, ≤ 200 bytes |
| `key` | no | dedupe key for the condition (default: slug of the title) |
| `severity` | no | `info` · `warning` (default) · `critical`; `info` never pages |
| `detail` | no | a few lines of plain text, ≤ 8 KB |
| `source` | no | who raised it, e.g. `claude-code:backup-check` |
| `link` | no | `/r/<project>/<run>` for a report, or an `https://` URL |
| `pane` | no | herdr pane id of the raising agent (CLI/HTTP only) |

Raising again with the same `project` + `key` bumps that alert's `count` and
`last_seen` instead of creating a second one, and does not page again. Raising
on a resolved alert reopens it (and pages once).

### Lifecycle

`open` → `acked` (the user has seen it) → `resolved`. The user acks, resolves,
reopens, and leaves notes in the dashboard. Agents add notes and may resolve an
alert themselves when the condition clears; they never ack.

### Instructions and the mailbox

A user note marked "ask the agent to do this" has `kind: "instruction"`. Each
alert keeps `delivered_seq`, the last instruction an agent picked up; any later
instruction is pending. When an instruction is left, harness-deck hands it off
to the first of:

1. the herdr pane that raised the alert (`pane`), if that agent is idle or
   blocked: the text is typed in;
2. a configured fixer (`alerts.fixers` in config) whose `projects` / `sources`
   match: harness-deck runs its command with the prompt;
3. otherwise the alert's mailbox, until an agent calls `alert inbox` /
   `check_alerts`.

Picking up instructions advances `delivered_seq` and adds a system note saying
who took them, so they are delivered once. Report back with `alert note` or
`alert resolve`.

### Commands and tools

| CLI | MCP tool | purpose |
|---|---|---|
| `alert raise --title T …` | `raise_alert` | create, or bump the alert with the same key |
| `alert inbox [--hook] [--peek]` | `check_alerts` | pending instructions, marked picked up |
| `alert note --id ID TEXT` | `note_alert` | add a note |
| `alert resolve --id ID [TEXT]` | `resolve_alert` | resolve, with an optional final note |
| `alert list [--all] [--resolved]` | `list_alerts` | list alerts |

`alert inbox --hook` prints plain text (nothing when empty) for a Claude Code or
Codex `SessionStart` / `UserPromptSubmit` hook, whose stdout both harnesses add
to the model's context.

### HTTP

- `GET /api/alerts` — every alert, active first.
- `POST /api/alerts` — raise; body uses the field names above.
- `POST /api/alerts/{project}/{id}` — a user action:
  `{"action":"ack|resolve|reopen|", "kind":"comment|instruction", "text":"…", "request_id":"…"}`.
  `request_id` makes it idempotent: a repeat of an id already applied returns
  `"applied": false` and changes nothing. The response's `handoff` is `pane`,
  `fixer:<name>` or `mailbox` for an instruction.
- `GET /api/alerts/{project}/{id}/log` — tail of the latest fixer log.
- SSE `event: alerts` fires whenever any alert changes.
