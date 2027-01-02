package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/jsonfile"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

// safeNameRe gates the project / run / status path components. We accept
// dotted, dashed, underscored alphanumerics — no slashes, no `..`, no
// shell metacharacters — so a malicious caller can't escape the central
// reports dir via the same path joining the real harness uses.
var safeNameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// safePathComponent validates one segment. Empty + over-long + non-matching
// inputs all fail; callers should treat the boolean as authoritative.
func safePathComponent(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	if s == "." || s == ".." {
		return false
	}
	return safeNameRe.MatchString(s)
}

// registerDefaults binds the built-in tool set. Each tool's input schema
// is a small JSON Schema fragment; clients use it to coach the user
// (Claude Code, for example, surfaces it as a popover on the tool call).
func (s *Server) registerDefaults() {
	s.registerAlertTools()
	s.register(Tool{
		Name: "publish_report",
		Description: "Publish a harness-deck report. Atomically writes report.json " +
			"either to the central reports dir (~/.harness/reports/<project>/<id>/) " +
			"or to <repo_path>/.harness/<id>/ when repo_path is set. Validates the " +
			"manifest first; validation failures return a tool error with the " +
			"problem list and no file is written. The result notes when the " +
			"dashboard won't show the written copy or another copy shares its project and id.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"manifest": map[string]any{
					"type":        "object",
					"description": "The full report manifest (matching CONTRACT.md). Required fields: schema, id, project, harness, title, status, created.",
				},
				"repo_path": map[string]any{
					"type":        "string",
					"description": "Optional — when set, write under <repo_path>/.harness/<id>/ instead of the central dir.",
				},
			},
			"required": []string{"manifest"},
		},
	}, s.toolPublishReport)

	s.register(Tool{
		Name:        "validate_report",
		Description: "Validate a harness-deck manifest without writing it. Returns the list of problems (empty if valid).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"manifest": map[string]any{
					"type":        "object",
					"description": "The report manifest to validate.",
				},
			},
			"required": []string{"manifest"},
		},
	}, s.toolValidateReport)

	s.register(Tool{
		Name: "get_responses",
		Description: "Read responses.json for a published report. Returns " +
			"an empty responses object if the user hasn't answered any " +
			"interactive blocks yet — not an error. Act on an answer only if its counts is \"yes\". " +
			"\"other-words\" means the question was changed after it was answered, \"not-known\" that " +
			"Deck does not know what the answer was given to. If the report awaits review, the user is asked again. " +
			"\"not-asked\" means the report has no such question now. " +
			"asked is the question as the user saw it. Address the copy list_reports " +
			"returned: pass its repo_path for source \"project\", omit it for \"central\". " +
			"Errors if no report with that project and id is stored there.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project":   map[string]any{"type": "string"},
				"run":       map[string]any{"type": "string", "description": "the report id"},
				"repo_path": map[string]any{"type": "string", "description": "the repo_path list_reports gave for a source \"project\" report; omit for the central dir"},
			},
			"required": []string{"project", "run"},
		},
	}, s.toolGetResponses)

	s.register(Tool{
		Name: "list_reports",
		Description: "List every indexed report — title, status, open_asks, kind, created — optionally filtered to one project. " +
			"Each row says where it is stored: source \"central\" (address it without repo_path), \"project\" " +
			"(pass its repo_path to get_responses, update_status and update_live) or \"archify\" (read-only). " +
			"addressable=false means the tools can't reach that file; ambiguous=true and warnings mean the same " +
			"project and run is stored more than once; dashboard=false means the user can't answer that copy in the dashboard.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": map[string]any{"type": "string", "description": "optional filter"},
			},
		},
	}, s.toolListReports)

	s.register(Tool{
		Name: "update_live",
		Description: "Push in-flight telemetry to a published report. Atomically " +
			"merges {step, elapsed_ms, tokens, cost_usd, progress} into the " +
			"manifest's `live` field; `updated` is set to the current UTC time " +
			"automatically. Cheap to call repeatedly (every few seconds) — every " +
			"other manifest field is preserved.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project":    map[string]any{"type": "string"},
				"run":        map[string]any{"type": "string"},
				"step":       map[string]any{"type": "string", "description": "short human description of the current step"},
				"elapsed_ms": map[string]any{"type": "integer", "description": "milliseconds since the run started"},
				"tokens":     map[string]any{"type": "integer", "description": "cumulative token count"},
				"cost_usd":   map[string]any{"type": "string", "description": "free-form dollar amount (e.g. \"0.42\" or \"$1.84\")"},
				"progress":   map[string]any{"type": "number", "description": "0..1 progress fraction (optional)"},
				"repo_path":  map[string]any{"type": "string", "description": "the listed repo_path for a source \"project\" report; omit for central"},
			},
			"required": []string{"project", "run"},
		},
	}, s.toolUpdateLive)

	s.register(Tool{
		Name: "update_status",
		Description: "Set the status of a published report (draft / awaiting-review / answered / done). " +
			"Reads the manifest, mutates the status field, writes atomically — every other field is preserved. " +
			"Refuses when the stored report's project or id differ from the ones given.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project":   map[string]any{"type": "string"},
				"run":       map[string]any{"type": "string"},
				"status":    map[string]any{"type": "string", "enum": []string{"draft", "awaiting-review", "answered", "done"}},
				"repo_path": map[string]any{"type": "string", "description": "the listed repo_path for a source \"project\" report; omit for central"},
			},
			"required": []string{"project", "run", "status"},
		},
	}, s.toolUpdateStatus)
}

// runDir resolves the directory a report's files live in. With repo_path
// set it's <repo_path>/.harness/<run>/; otherwise it's the central
// reports dir from config. Both project and run go through
// safePathComponent.
func (s *Server) runDir(project, run, repoPath string) (string, error) {
	if !safePathComponent(project) {
		return "", fmt.Errorf("invalid project name %q", project)
	}
	if !safePathComponent(run) {
		return "", fmt.Errorf("invalid run id %q", run)
	}
	if repoPath != "" {
		// Resolve repoPath but don't enforce that it exists — the writer
		// will MkdirAll. We do require an absolute path so a relative
		// "../etc" can't sneak past the joiner.
		abs, err := filepath.Abs(repoPath)
		if err != nil {
			return "", fmt.Errorf("repo_path: %w", err)
		}
		return unlinked(abs, ".harness", run)
	}
	return unlinked(config.Expand(s.cfg.CentralDir), project, run)
}

// unlinked joins a path below root. Deck follows no link there, so a report behind one would
// never be shown, and its folder could be anywhere.
func unlinked(root string, names ...string) (string, error) {
	for _, name := range names {
		root = filepath.Join(root, name)
		if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a link, which Deck does not follow. Put a real folder there", root)
		}
	}
	return root, nil
}

// publishArgs is the input shape for publish_report. Manifest stays as
// RawMessage so we can validate the original bytes (strict-mode
// json.Decoder catches typos that a re-encode would silently smooth over).
type publishArgs struct {
	Manifest json.RawMessage `json:"manifest"`
	RepoPath string          `json:"repo_path,omitempty"`
}

func (s *Server) toolPublishReport(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var args publishArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	if len(args.Manifest) == 0 {
		return toolErr("missing manifest"), nil
	}
	// Parse + strict-validate. Parse is lenient (tolerates unknown blocks),
	// Validate is strict. Both run because we want the bytes shape known
	// good AND the semantic constraints satisfied.
	rep, err := manifest.Parse(args.Manifest)
	if err != nil {
		return toolErr("parse: " + err.Error()), nil
	}
	if problems := rep.Validate(); len(problems) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "validation failed (%d problem(s)):\n", len(problems))
		for _, p := range problems {
			fmt.Fprintf(&b, "  · %s\n", p)
		}
		return toolErr(b.String()), nil
	}
	dir, err := s.runDir(rep.Project, rep.ID, args.RepoPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return toolErr("mkdir: " + err.Error()), nil
	}
	target := filepath.Join(dir, "report.json")
	// Write the publisher's own bytes through, only re-indenting for a
	// consistent on-disk shape. Re-marshaling the parsed *Report would lose
	// the publisher's exact field order and any forward-compatible keys the
	// struct doesn't model; json.Indent preserves both while normalizing
	// whitespace the way a human reader expects.
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, args.Manifest, "", "  "); err != nil {
		return toolErr("indent: " + err.Error()), nil
	}
	unlock, err := jsonfile.Lock(target + ".lock")
	if err != nil {
		return toolErr("lock: " + err.Error()), nil
	}
	var answers respond.File
	// A repository run directory is keyed only by run, not project. Check
	// both files while locked before replacing an existing publication.
	err = func() error {
		defer unlock()
		if err := checkStoredReport(target, rep.Project, rep.ID); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if answers, err = loadAnswers(dir, rep.Project, rep.ID); err != nil {
			return err
		}
		return jsonfile.AtomicWrite(target, append(pretty.Bytes(), '\n'), jsonfile.Perm(target))
	}()
	if err != nil {
		return toolErr("write: " + err.Error()), nil
	}
	msg := fmt.Sprintf("wrote %s (%d block(s))", target, len(rep.Blocks))
	answers.Written = time.Now()
	if note := changedAnswered(rep, answers); note != "" {
		msg += "\n" + note
	}
	if note := s.visibility(rep, target); note != "" {
		msg += "\n" + note
	}
	return toolOK(msg), nil
}

// changedAnswered tells an agent which answers do not count for what it published.
func changedAnswered(rep *manifest.Report, answers respond.File) string {
	ids := map[respond.Standing][]string{}
	for _, b := range rep.Blocks {
		if _, standing, found := answers.For(rep, b); found {
			ids[standing] = append(ids[standing], strconv.Quote(manifest.InteractiveID(b)))
		}
	}
	var notes []string
	if changed := ids[respond.OtherWords]; len(changed) > 0 {
		again := "The report does not await review, so the user is not asked again."
		if rep.Status == "awaiting-review" {
			again = "The user is asked again."
		}
		notes = append(notes, "The user had answered "+strings.Join(changed, ", ")+" with other words, so that answer does not count for these. "+again+
			" Leave answered questions as they were, and use a new id for a new decision.")
	}
	if unsure := ids[respond.NotKnown]; len(unsure) > 0 && rep.Status == "awaiting-review" {
		notes = append(notes, "Deck does not know what the answer to "+strings.Join(unsure, ", ")+" was given to, so the user is asked once more. Don't act on that answer.")
	}
	return strings.Join(notes, "\n")
}

// validateArgs is shared with toolValidateReport.
type validateArgs struct {
	Manifest json.RawMessage `json:"manifest"`
}

func (s *Server) toolValidateReport(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var args validateArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	if len(args.Manifest) == 0 {
		return toolErr("missing manifest"), nil
	}
	rep, err := manifest.Parse(args.Manifest)
	if err != nil {
		return toolErr("parse: " + err.Error()), nil
	}
	problems := rep.Validate()
	if len(problems) == 0 {
		return toolOK(fmt.Sprintf("ok — %d block(s), no problems", len(rep.Blocks))), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d problem(s):\n", len(problems))
	for _, p := range problems {
		fmt.Fprintf(&b, "  · %s\n", p)
	}
	return ToolCallResult{
		Content: []ContentItem{{Type: "text", Text: b.String()}},
		IsError: true,
	}, nil
}

type getRespArgs struct {
	Project  string `json:"project"`
	Run      string `json:"run"`
	RepoPath string `json:"repo_path,omitempty"`
}

func (s *Server) toolGetResponses(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var args getRespArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	dir, err := s.openReport(args.Project, args.Run, args.RepoPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	rep, err := readReport(dir) // before the answers, which note when it was last written
	if err != nil {
		return toolErr("read report: " + err.Error()), nil
	}
	file, err := loadAnswers(dir, args.Project, args.Run)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	// Marshal back to JSON. A run with no answers serializes to a non-error
	// payload with an empty Responses map — that's the documented "not an
	// error" state.
	type standingAnswer struct {
		respond.Response
		Counts respond.Standing `json:"counts"`
	}
	answers := map[string]standingAnswer{}
	for id, r := range file.Responses {
		answers[id] = standingAnswer{r, respond.NotAsked}
	}
	for _, b := range rep.Blocks {
		if r, standing, ok := file.For(rep, b); ok {
			answers[manifest.InteractiveID(b)] = standingAnswer{r, standing}
		}
	}
	out, err := json.MarshalIndent(struct {
		respond.File
		Responses map[string]standingAnswer `json:"responses"`
	}{file, answers}, "", "  ")
	if err != nil {
		return toolErr("marshal: " + err.Error()), nil
	}
	res := toolOK(string(out))
	if note := s.alsoNote(args.Project, args.Run, dir); note != "" {
		res.Content = append(res.Content, ContentItem{Type: "text", Text: note})
	}
	return res, nil
}

type listArgs struct {
	Project string `json:"project,omitempty"`
}

func (s *Server) toolListReports(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var args listArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return toolErr("bad arguments: " + err.Error()), nil
		}
	}
	// Fresh scan on every call: the MCP process doesn't share state with a
	// long-running `harness-deck serve`. The roots mirror
	// server.enabledRoots (scan_roots discovery + explicit projects, minus
	// hidden ones) so list_reports and the dashboard agree on what exists;
	// catalog adds where each copy lives.
	rows, problems := s.catalog()
	out := make([]reportRow, 0, len(rows))
	for _, r := range rows {
		if args.Project == "" || r.Project == args.Project {
			out = append(out, r)
		}
	}
	var warnings []string
	for _, p := range problems {
		if args.Project == "" || p.project == "" || p.project == args.Project {
			warnings = append(warnings, p.text)
		}
	}
	payload := map[string]any{"reports": out}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	body, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return toolErr("marshal: " + err.Error()), nil
	}
	return toolOK(string(body)), nil
}

type updateStatusArgs struct {
	Project  string `json:"project"`
	Run      string `json:"run"`
	Status   string `json:"status"`
	RepoPath string `json:"repo_path,omitempty"`
}

func (s *Server) toolUpdateStatus(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var args updateStatusArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	if !manifest.ValidStatus(args.Status) {
		return toolErr(fmt.Sprintf("invalid status %q (must be draft / awaiting-review / answered / done)", args.Status)), nil
	}
	dir, err := s.openReport(args.Project, args.Run, args.RepoPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	target := filepath.Join(dir, "report.json")
	// jsonfile.Patch round-trips through map[string]any, so it preserves any
	// field we don't know about (newer manifest field added by a future
	// renderer, future Live block, …) and keeps number literals exact across
	// the rewrite. The deliberate trade-off: json.Marshal emits map keys in
	// alphabetical order, so the rewrite re-sorts top-level keys rather than
	// preserving the publisher's authored order. We accept that churn because
	// forward-compatible field preservation and number fidelity matter more
	// than key order for a status/live patch — re-marshaling from *Report to
	// keep a canonical order would instead silently drop unmodeled fields.
	err = jsonfile.Patch(target, func(doc map[string]any) error {
		if err := identityGuard(target, args.Project, args.Run, doc); err != nil {
			return err
		}
		doc["status"] = args.Status
		return nil
	})
	if err != nil {
		return toolErr(err.Error()), nil
	}
	msg := fmt.Sprintf("status = %q at %s", args.Status, time.Now().UTC().Format(time.RFC3339))
	if note := s.alsoNote(args.Project, args.Run, dir); note != "" {
		msg += "\n" + note
	}
	return toolOK(msg), nil
}

type updateLiveArgs struct {
	Project   string   `json:"project"`
	Run       string   `json:"run"`
	Step      *string  `json:"step,omitempty"`
	ElapsedMs *int64   `json:"elapsed_ms,omitempty"`
	Tokens    *int64   `json:"tokens,omitempty"`
	CostUSD   *string  `json:"cost_usd,omitempty"`
	Progress  *float64 `json:"progress,omitempty"`
	RepoPath  string   `json:"repo_path,omitempty"`
}

// toolUpdateLive merges live telemetry into a report.json without
// rewriting unrelated fields. The pointer types in updateLiveArgs let us
// distinguish "client didn't send this field" from "client sent zero":
// missing fields are preserved as-is, explicit zeros overwrite. This is
// what makes the tool cheap to call every few seconds — a harness can
// push just `step` and `tokens` while leaving cost alone.
func (s *Server) toolUpdateLive(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var args updateLiveArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	// No catalog scan here: this tool is meant to be called every few
	// seconds. The identity check still pins the exact file.
	dir, err := s.openReport(args.Project, args.Run, args.RepoPath)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	target := filepath.Join(dir, "report.json")
	updated := time.Now().UTC().Format(time.RFC3339)
	// Same trade-off as toolUpdateStatus: the map[string]any round-trip in
	// jsonfile.Patch preserves unmodeled fields and exact number literals but
	// re-sorts top-level keys alphabetically (json.Marshal map ordering). We
	// keep authored order out of the equation deliberately — preserving
	// forward-compatible fields beats canonical key order for a telemetry
	// patch fired every few seconds.
	err = jsonfile.Patch(target, func(doc map[string]any) error {
		if err := identityGuard(target, args.Project, args.Run, doc); err != nil {
			return err
		}
		live, _ := doc["live"].(map[string]any)
		if live == nil {
			live = map[string]any{}
		}
		live["updated"] = updated
		if args.Step != nil {
			live["step"] = *args.Step
		}
		if args.ElapsedMs != nil {
			live["elapsed_ms"] = *args.ElapsedMs
		}
		if args.Tokens != nil {
			live["tokens"] = *args.Tokens
		}
		if args.CostUSD != nil {
			live["cost_usd"] = *args.CostUSD
		}
		if args.Progress != nil {
			live["progress"] = *args.Progress
		}
		doc["live"] = live
		return nil
	})
	if err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("live updated at %s", updated)), nil
}

// toolOK is the standard "happy path" tool result.
func toolOK(text string) ToolCallResult {
	return ToolCallResult{Content: []ContentItem{{Type: "text", Text: text}}}
}

// toolErr is a tool-level (not protocol-level) error — surfaces inline in
// the client UI with isError set.
func toolErr(text string) ToolCallResult {
	return ToolCallResult{Content: []ContentItem{{Type: "text", Text: text}}, IsError: true}
}
