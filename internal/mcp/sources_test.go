package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

// callToolAll is callTool returning every content item. Each call builds a
// new Server, so consecutive calls behave like fresh agent sessions that
// share nothing but the files on disk.
func callToolAll(t *testing.T, cfg config.Config, name string, args any) ([]string, bool) {
	t.Helper()
	raw, _ := json.Marshal(args)
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": json.RawMessage(raw)}}
	line, _ := json.Marshal(req)
	r := runOne(t, cfg, string(line))
	if r.Error != nil {
		t.Fatalf("protocol error: %+v", r.Error)
	}
	res := r.Result.(map[string]any)
	isErr, _ := res["isError"].(bool)
	var texts []string
	for _, c := range res["content"].([]any) {
		texts = append(texts, c.(map[string]any)["text"].(string))
	}
	return texts, isErr
}

func decisionManifest(project, id string) json.RawMessage {
	return json.RawMessage(`{"schema":"harness-deck/report@1","id":"` + id + `","project":"` + project + `",` +
		`"harness":"test","title":"Pick a route","status":"awaiting-review","created":"2026-12-17T10:00:00Z",` +
		`"blocks":[{"type":"decision","id":"route","prompt":"Which route?",` +
		`"a":{"tag":"north","title":"North loop","items":[{"kind":"pro","text":"shorter"}]},` +
		`"b":{"tag":"south","title":"South ridge","items":[{"kind":"pro","text":"flatter"}]}}]}`)
}

// sourcesFixture is one discovered project (alpha) under a scan root plus an
// empty central dir and an isolated projects.json.
func sourcesFixture(t *testing.T) (config.Config, string) {
	t.Helper()
	t.Setenv("HARNESS_DECK_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	if err := os.MkdirAll(filepath.Join(alpha, ".docs", "ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.CentralDir = t.TempDir()
	cfg.ScanRoots = []string{root}
	cfg.Projects = nil
	return cfg, alpha
}

func readStatus(t *testing.T, path string) (string, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	s, _ := doc["status"].(string)
	return s, doc
}

func TestProjectReportRoundTripsDespiteCentralCollision(t *testing.T) {
	cfg, alpha := sourcesFixture(t)

	// Session 1 publishes the real choice in the repo. A stale central copy
	// with the same project and id, and another project's report with the
	// same id, already exist.
	ok := mustOKFn(t)
	if out, isErr := callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("alpha", "pick-1")}); isErr {
		t.Fatalf("central decoy: %v", out)
	}
	if out, isErr := callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("beta", "pick-1")}); isErr {
		t.Fatalf("beta decoy: %v", out)
	}
	out := ok(callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("alpha", "pick-1"), "repo_path": alpha}))
	if !strings.Contains(out[0], "also stored") || !strings.Contains(out[0], "dashboard shows another copy") {
		t.Errorf("publish should flag the shadowing central copy: %v", out)
	}

	projectDir := filepath.Join(alpha, ".harness", "pick-1")
	centralDir := filepath.Join(cfg.CentralDir, "alpha", "pick-1")
	betaDir := filepath.Join(cfg.CentralDir, "beta", "pick-1")
	// The owner's answers (written the way the dashboard writes them).
	for dir, value := range map[string]string{projectDir: "south", centralDir: "north", betaDir: "north"} {
		project := filepath.Base(filepath.Dir(dir))
		if dir == projectDir {
			project = "alpha"
		}
		if _, err := recordAnswer(dir, project, "pick-1", respond.Response{Block: "route", Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	betaBefore, _ := os.ReadFile(filepath.Join(betaDir, "report.json"))

	// Session 2: a fresh session finds both copies with exact addresses.
	out = ok(callToolAll(t, cfg, "list_reports", map[string]any{"project": "alpha"}))
	var listed struct {
		Reports  []reportRow `json:"reports"`
		Warnings []string    `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out[0]), &listed); err != nil {
		t.Fatal(err)
	}
	var proj, central *reportRow
	for i, r := range listed.Reports {
		switch {
		case r.Run == "pick-1" && r.Source == "project":
			proj = &listed.Reports[i]
		case r.Run == "pick-1" && r.Source == "central":
			central = &listed.Reports[i]
		}
	}
	if proj == nil || central == nil {
		t.Fatalf("want both copies listed: %s", out[0])
	}
	if proj.RepoPath != alpha || !proj.Addressable || proj.Dashboard || !proj.Ambiguous || proj.Note == "" {
		t.Errorf("project row = %+v", *proj)
	}
	if central.RepoPath != "" || !central.Addressable || !central.Dashboard || !central.Ambiguous {
		t.Errorf("central row = %+v", *central)
	}
	if len(listed.Warnings) != 1 || !strings.Contains(listed.Warnings[0], "stored in 2 places") {
		t.Errorf("warnings = %v", listed.Warnings)
	}
	if strings.Contains(out[0], "beta") {
		t.Errorf("project filter leaked another project: %s", out[0])
	}

	// Session 3: read the listed project copy by its address.
	out = ok(callToolAll(t, cfg, "get_responses", map[string]any{"project": "alpha", "run": "pick-1", "repo_path": proj.RepoPath}))
	if !strings.Contains(out[0], `"value": "south"`) || strings.Contains(out[0], `"value": "north"`) {
		t.Errorf("project responses = %v", out)
	}
	// The legacy default still reads central, and now says another copy exists.
	out = ok(callToolAll(t, cfg, "get_responses", map[string]any{"project": "alpha", "run": "pick-1"}))
	if !strings.Contains(out[0], `"value": "north"`) || len(out) != 2 || !strings.Contains(out[1], alpha) {
		t.Errorf("central responses should carry a note naming the project copy: %v", out)
	}

	// Sessions 4 and 5: status and live reach exactly the project copy.
	ok(callToolAll(t, cfg, "update_status", map[string]any{"project": "alpha", "run": "pick-1", "status": "done", "repo_path": proj.RepoPath}))
	ok(callToolAll(t, cfg, "update_live", map[string]any{"project": "alpha", "run": "pick-1", "step": "applied south", "repo_path": proj.RepoPath}))
	if s, doc := readStatus(t, filepath.Join(projectDir, "report.json")); s != "done" || doc["live"] == nil {
		t.Errorf("project copy status=%q live=%v", s, doc["live"])
	}
	if s, doc := readStatus(t, filepath.Join(centralDir, "report.json")); s != "awaiting-review" || doc["live"] != nil {
		t.Errorf("central copy changed: status=%q live=%v", s, doc["live"])
	}
	if after, _ := os.ReadFile(filepath.Join(betaDir, "report.json")); string(after) != string(betaBefore) {
		t.Error("another project's report with the same id changed")
	}

	// A repo_path for alpha with beta's identity is refused and writes nothing.
	before, _ := os.ReadFile(filepath.Join(projectDir, "report.json"))
	responses, _ := os.ReadFile(filepath.Join(projectDir, "responses.json"))
	out, refused := callToolAll(t, cfg, "publish_report", map[string]any{
		"manifest": decisionManifest("beta", "pick-1"), "repo_path": alpha,
	})
	if !refused || !strings.Contains(out[0], "refusing") {
		t.Errorf("cross-project publish should be refused: %v", out)
	}
	if after, _ := os.ReadFile(filepath.Join(projectDir, "responses.json")); string(after) != string(responses) {
		t.Error("cross-project publish changed saved answers")
	}
	for _, tool := range []string{"update_status", "update_live", "get_responses"} {
		out, isErr := callToolAll(t, cfg, tool, map[string]any{"project": "beta", "run": "pick-1", "status": "draft", "step": "x", "repo_path": alpha})
		if !isErr || !strings.Contains(out[0], "refusing") {
			t.Errorf("%s with mismatched identity: isErr=%v %v", tool, isErr, out)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(projectDir, "report.json")); string(after) != string(before) {
		t.Error("mismatched identity modified the project report")
	}
}

// mustOKFn adapts callToolAll's two results for one-line assertions.
func mustOKFn(t *testing.T) func([]string, bool) []string {
	return func(texts []string, isErr bool) []string {
		t.Helper()
		if isErr {
			t.Fatalf("tool failed: %v", texts)
		}
		return texts
	}
}

func TestMissedAddressPointsAtListedCopyWithoutWriting(t *testing.T) {
	cfg, alpha := sourcesFixture(t)
	ok := mustOKFn(t)
	ok(callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("alpha", "only-repo"), "repo_path": alpha}))

	// A fresh session that forgets repo_path used to read an empty central
	// answer set and wait forever; now it is told where the report lives.
	for _, tool := range []string{"get_responses", "update_status", "update_live"} {
		out, isErr := callToolAll(t, cfg, tool, map[string]any{"project": "alpha", "run": "only-repo", "status": "done"})
		if !isErr || !strings.Contains(out[0], "no report alpha/only-repo") || !strings.Contains(out[0], alpha) {
			t.Errorf("%s without repo_path: isErr=%v %v", tool, isErr, out)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.CentralDir, "alpha")); !os.IsNotExist(err) {
		t.Errorf("a missed address created a central directory: %v", err)
	}
	if s, _ := readStatus(t, filepath.Join(alpha, ".harness", "only-repo", "report.json")); s != "awaiting-review" {
		t.Errorf("project report status = %q", s)
	}
}

func TestListReportsFlagsUnsupportedLocations(t *testing.T) {
	cfg, alpha := sourcesFixture(t)
	write := func(dir string, m json.RawMessage) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report.json"), m, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(alpha, ".harness", "nested", "deep-1"), decisionManifest("alpha", "deep-1"))
	write(filepath.Join(cfg.CentralDir, "alpha", "renamed-dir"), decisionManifest("alpha", "moved-1"))

	out := mustOKFn(t)(callToolAll(t, cfg, "list_reports", map[string]any{}))
	var listed struct{ Reports []reportRow }
	if err := json.Unmarshal([]byte(out[0]), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Reports) != 2 {
		t.Fatalf("want 2 rows: %s", out[0])
	}
	for _, r := range listed.Reports {
		if r.Addressable || !strings.Contains(r.Note, "unsupported location") {
			t.Errorf("row %s/%s (%s) should be flagged unaddressable: %+v", r.Project, r.Run, r.Source, r)
		}
	}
}

func TestPublishNotesRepoOutsideDiscoveredProjects(t *testing.T) {
	cfg, _ := sourcesFixture(t)
	stray := t.TempDir() // not under scan_roots, not registered
	out := mustOKFn(t)(callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("stray", "s-1"), "repo_path": stray}))
	if !strings.Contains(out[0], "do not include this location") {
		t.Errorf("publish to an undiscovered repo should say it is invisible: %v", out)
	}
	// Legacy explicit addressing still works for it.
	mustOKFn(t)(callToolAll(t, cfg, "update_status", map[string]any{"project": "stray", "run": "s-1", "status": "done", "repo_path": stray}))
	// And a central publish with no other copy carries no note.
	out = mustOKFn(t)(callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("gamma", "g-1")}))
	if strings.Contains(out[0], "note:") {
		t.Errorf("plain central publish should be quiet: %v", out)
	}
}

// recordAnswer saves an answer to what the report in dir asks now, as the dashboard does.
func recordAnswer(dir, project, run string, r respond.Response) (respond.File, error) {
	return respond.RecordIf(dir, project, run, r, func(respond.File) (manifest.Block, error) {
		rep, err := readReport(dir)
		if err != nil {
			return manifest.Block{}, err
		}
		return manifest.Question(rep, r.Block)
	})
}

func TestResponsesIdentityMismatchRefused(t *testing.T) {
	cfg, _ := sourcesFixture(t)
	mustOKFn(t)(callToolAll(t, cfg, "publish_report", map[string]any{"manifest": decisionManifest("alpha", "r-1")}))
	dir := filepath.Join(cfg.CentralDir, "alpha", "r-1")
	// A responses.json copied in from another run must not be read as this one's.
	if _, err := recordAnswer(dir, "beta", "r-1", respond.Response{Block: "route", Value: "north"}); err != nil {
		t.Fatal(err)
	}
	out, isErr := callToolAll(t, cfg, "get_responses", map[string]any{"project": "alpha", "run": "r-1"})
	if !isErr || !strings.Contains(out[0], "refusing") {
		t.Errorf("foreign responses.json: isErr=%v %v", isErr, out)
	}
}

func TestPublishRefusesOrphanedAnswersWithoutExactIdentity(t *testing.T) {
	cfg, alpha := sourcesFixture(t)
	dir := filepath.Join(alpha, ".harness", "pick-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	answers := filepath.Join(dir, respond.FileName)
	for _, identity := range [][2]string{{"beta", "pick-1"}, {"alpha", ""}, {"", "pick-1"}, {"", ""}} {
		before, err := json.Marshal(respond.File{Project: identity[0], Run: identity[1],
			Responses: map[string]respond.Response{"route": {Block: "route", Value: "north"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(answers, before, 0o600); err != nil {
			t.Fatal(err)
		}
		out, refused := callToolAll(t, cfg, "publish_report", map[string]any{
			"manifest": decisionManifest("alpha", "pick-1"), "repo_path": alpha,
		})
		if !refused || !strings.Contains(out[0], "refusing") {
			t.Fatalf("expected refusal for saved identity %q, got %v", identity, out)
		}
		if _, err := os.Stat(filepath.Join(dir, "report.json")); !os.IsNotExist(err) {
			t.Fatalf("unexpected manifest after refusal, stat returned %v", err)
		}
		if after, err := os.ReadFile(answers); err != nil || string(after) != string(before) {
			t.Fatalf("orphaned answers changed for %q", identity)
		}
	}
}

// An agent learns from get_responses itself that an answer was given to other words, and from
// publish_report that it just changed a question that was answered.
func TestAnswersSayIfTheyCount(t *testing.T) {
	cfg, _ := sourcesFixture(t)
	ok := mustOKFn(t)
	dir := filepath.Join(cfg.CentralDir, "alpha", "pick-1")
	publish := func(from, to string) string {
		t.Helper()
		m := strings.Replace(string(decisionManifest("alpha", "pick-1")), from, to, 1)
		if from != "" && !strings.Contains(m, to) {
			t.Fatal(from)
		}
		return ok(callToolAll(t, cfg, "publish_report", map[string]any{"manifest": json.RawMessage(m)}))[0]
	}
	counts := func() (string, string) {
		t.Helper()
		out := ok(callToolAll(t, cfg, "get_responses", map[string]any{"project": "alpha", "run": "pick-1"}))
		var got struct {
			Version   int    `json:"version"`
			Run       string `json:"run"`
			Responses map[string]struct {
				Value, Counts string
				Asked         struct{ Prompt string }
			} `json:"responses"`
		}
		if err := json.Unmarshal([]byte(out[0]), &got); err != nil || got.Responses == nil {
			t.Fatalf("%v: %s", err, out[0])
		}
		r := got.Responses["route"]
		if r.Value != "" && (r.Value != "south" || got.Version != 1 || got.Run != "pick-1") {
			t.Errorf("%s", out[0])
		}
		return r.Counts, r.Asked.Prompt
	}
	publish("", "")
	if got, _ := counts(); got != "" {
		t.Errorf("nobody answered: %q", got)
	}
	if _, err := recordAnswer(dir, "alpha", "pick-1", respond.Response{Block: "route", Value: "south"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, to, counts, note string }{
		{"", "", "yes", ""},
		{"Pick a route", "Choose a route", "yes", ""}, // the title of the report
		{"Which route?", "Which route goes live?", "other-words", "The user is asked again."},
		{`"awaiting-review"`, `"done"`, "yes", ""},
		{`"id":"route"`, `"id":"way"`, "not-asked", ""},
	} {
		note := publish(c.from, c.to)
		if got, asked := counts(); got != c.counts || asked != "Which route?" {
			t.Errorf("%s as %s: counts %q, for %q", c.from, c.to, got, asked)
		}
		if strings.Contains(note, "had answered") != (c.note != "") || !strings.Contains(note, c.note) {
			t.Errorf("%s as %s: %s", c.from, c.to, note)
		}
	}
	note := publish(`"status":"awaiting-review","created":"2026-12-17T10:00:00Z","blocks":[{"type":"decision","id":"route","prompt":"Which`, `"status":"done","created":"2026-12-17T10:00:00Z","blocks":[{"type":"decision","id":"route","prompt":"What`)
	if got, _ := counts(); got != "other-words" || !strings.Contains(note, `"route"`) || !strings.Contains(note, "not asked again") {
		t.Errorf("finished and reworded: %q, %s", got, note)
	}
	// An older Deck drops the words.
	publish("", "")
	file := filepath.Join(dir, respond.FileName)
	if err := os.WriteFile(file, []byte(`{"version":1,"run":"pick-1","project":"alpha","responses":{"route":{"block":"route","value":"south","at":"2026-12-18T10:00:00Z"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := counts(); got != "not-known" {
		t.Errorf("written after the answer: %q", got)
	}
	if note := publish("", ""); !strings.Contains(note, `Deck does not know what the answer to "route" was given to`) || strings.Contains(note, "had answered") {
		t.Errorf("an answer without its words: %s", note)
	}
	if note := publish(`"awaiting-review"`, `"done"`); strings.Contains(note, "route") {
		t.Errorf("finished: %s", note)
	}
}
