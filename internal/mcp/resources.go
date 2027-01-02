package mcp

import harnessdeck "github.com/TaylorFinklea/harness-deck"

// instructions is the short, stable guidance the MCP server hands a client
// during the initialize handshake. It explains *when* to use harness-deck and
// points at the contract resource for the full schema — so it stays small and
// can't drift from CONTRACT.md (the detail lives in the resource, not here).
const instructions = `harness-deck is the user's local dashboard for AI coding work.
Use the current project's name and keep independent outcomes separate.

• Skip trivial updates. For substantial completed work (audit, feature,
  investigation), publish_report with the result, evidence and any limits.
  Keep routine reports quiet: status done, no interactive blocks. Use kind
  "roadmap" for multi-session plans.
• Where the owner has authorized roadmap snapshots, the lead agent
  refreshes Archify after material STATUS.md changes. Follow Roadmap
  snapshots in harness-deck://publishing, checking for a saved match first.
• Use the harness picker for a simple immediate choice. When a choice needs
  context or must survive the session, publish a separate awaiting-review
  report with an ask, decision or approval. Include options and tradeoffs.
  Keep its project, run and block IDs, and its repo_path if you used one.
  On resuming, find it with list_reports and call get_responses with that
  row's project, run and, for source "project", its repo_path (omit it for
  "central"). Reuse that address for update_status and update_live. If
  the row is ambiguous or not addressable, say so rather than guess. Match
  the block, check the answer and note, and stay pending if unanswered.
  Act only on an answer whose counts is "yes". Put what is being approved
  into the question itself and leave answered questions alone: any edit to
  one asks the user again. Use a new id for a new decision.
  Apply only authorized work. Verify the result before update_status done.
  Leave a quiet record in Deck of the choice, what changed and how you
  checked it.
• Interrupt with raise_alert for a current failure or blocker. Reuse one
  stable key per condition. At session start use check_alerts scoped to the
  project. This claims instructions, not completion. Comments are context
  only. Investigate within scope, verify the actual outcome independently,
  and reply on that same alert with the finding and evidence. Use note_alert
  and leave it open if blocked or verification fails. Use resolve_alert
  with a final note only when the condition is confirmed clear.

For the full report schema and every block type, read the
harness-deck://contract resource (or run ` + "`harness-deck contract`" + `).
The harness-deck://publishing resource is a gentler walkthrough.`

// defaultResources exposes the embedded agent-facing docs as MCP resources, so
// a client can pull the schema with no repo clone — version-locked to this
// binary. Bodies come from the root harnessdeck package's go:embed vars.
func defaultResources() []resourceDef {
	return []resourceDef{
		{
			Resource: Resource{
				URI:         "harness-deck://contract",
				Name:        "report-contract",
				Description: "The full harness-deck report schema (CONTRACT.md): every top-level field and block type.",
				MimeType:    "text/markdown",
			},
			Text: harnessdeck.Contract,
		},
		{
			Resource: Resource{
				URI:         "harness-deck://publishing",
				Name:        "publishing-guide",
				Description: "Gentler walkthrough (PUBLISHING.md): minimum-viable manifest and the common blocks.",
				MimeType:    "text/markdown",
			},
			Text: harnessdeck.Publishing,
		},
	}
}
