package checkoutsource

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

// Every record here is invented, and every folder is a fresh temporary one.

var (
	zone  = time.FixedZone("CST", -6*3600)
	until = time.Date(2026, 12, 23, 15, 0, 0, 0, zone)
	from  = until.Add(-time.Hour)
)

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func oid(n int) string { return fmt.Sprintf("%040x", n) }

func logLine(n int, at time.Time, message string) string {
	return fmt.Sprintf("%s %s Private Person <private@example.com> %d -0600\t%s\n", oid(n-1), oid(n), at.Unix(), message)
}

func collect(t *testing.T, dir string) Facts {
	t.Helper()
	facts, err := Collect(context.Background(), dir, Interval{from, until})
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// lacks fails if any of these words are anywhere in what was read.
func lacks(t *testing.T, facts Facts, no ...string) {
	t.Helper()
	all := strings.ToLower(fmt.Sprintf("%+v", facts))
	for _, s := range no {
		if strings.Contains(all, strings.ToLower(s)) {
			t.Errorf("%q was kept", s)
		}
	}
}

func hasGap(gaps []Gap, source string, st State) bool {
	return slices.ContainsFunc(gaps, func(g Gap) bool { return g.Source == source && g.State == st })
}

func says(gaps []Gap, text string) bool {
	return slices.ContainsFunc(gaps, func(g Gap) bool { return strings.Contains(g.Detail, text) })
}

func moved(a Activity, kind Movement) (n int) {
	for _, m := range a.Moves {
		if m.Kind == kind {
			n++
		}
	}
	return n
}

func recorded(a Activity) bool { return len(a.Revisions) > 0 || len(a.Moves) > 0 }

func board(date, body string) string { return "# Board\nAs of " + date + "\n\n" + body }

const (
	askBlock      = `{"type":"ask","id":"q","prompt":"Which name?","mode":"text"}`
	approvalBlock = `{"type":"approval","id":"ok","prompt":"Approve the plan"}`
	decisionBlock = `{"type":"decision","id":"d","prompt":"Which path?","a":{"tag":"A","title":"Left","items":[{"kind":"pro","text":"x"}]},"b":{"tag":"B","title":"Right","items":[{"kind":"con","text":"y"}]}}`
	awaiting      = "awaiting-review"
	old           = "2026-11-01T09:00:00Z"
)

// app is a checkout with one commit and nothing else.
func app(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "app")
	put(t, filepath.Join(dir, ".git/logs/HEAD"), logLine(3, from, "commit: x"))
	put(t, filepath.Join(dir, ".git/logs/refs/heads/main"), logLine(3, from, "commit: x"))
	return dir
}

func putReport(t *testing.T, dir, project, run, status, created string, blocks ...string) string {
	t.Helper()
	at := filepath.Join(dir, ".harness", run)
	put(t, filepath.Join(at, "report.json"), fmt.Sprintf(
		`{"schema":"harness-deck/report@1","id":%q,"project":%q,"harness":"x","title":"Report %s","status":%q,"created":%q,"blocks":[%s]}`,
		run, project, run, status, created, strings.Join(blocks, ",")))
	if when, err := time.Parse(time.RFC3339, created); err == nil { // and the file is as old
		if err := os.Chtimes(filepath.Join(at, "report.json"), when, when); err != nil {
			t.Fatal(err)
		}
	}
	return at
}

func answer(project, run, block, value string) string {
	return fmt.Sprintf(`{"version":1,"project":%q,"run":%q,"updated":"","responses":{%q:{"block":%q,"value":%q,"at":"2026-12-23T14:20:00-06:00"}}}`,
		project, run, block, block, value)
}

func TestBoards(t *testing.T) {
	dir := app(t)
	path := filepath.Join(dir, ".docs/ai/STATUS.md")
	if f := collect(t, dir); f.Board.State != Absent || !hasGap(f.Gaps, FromBoard, Absent) || !f.NoReportFolder {
		t.Errorf("a checkout without a board or reports: %+v", f)
	}
	put(t, path, board("2026-12-23", "## Needs you\n- Mail me@corp.example about /Users/someone/x\n"))
	if f := collect(t, dir); f.Board.State != Read || f.Board.AsOf != "2026-12-23" || f.Board.NeedsYou[0].Text != "Mail [contact] about [path]" {
		t.Errorf("board = %+v", f.Board)
	}
	// A board with an error is not partly used.
	put(t, path, board("2026-12-23", "## Now\n### [now] Half valid\n* wrong\n"))
	f := collect(t, dir)
	if f.Board.State != Invalid || !says(f.Gaps, "1 format problem, first on line 6") {
		t.Errorf("board = %+v, gaps %v", f.Board, f.Gaps)
	}
	lacks(t, f, "half valid")
	if info, err := os.Lstat(dir); err != nil || !f.Is(info) {
		t.Error("the facts do not know their folder")
	}
}

func TestAnswersAreTrustedOnlyWhenWholeAndMatching(t *testing.T) {
	good := answer("app", "r", "ok", "approved")
	for name, tc := range map[string]struct {
		answers string
		want    QuestionState
		blocks  []string
	}{
		"none":              {"", Pending, nil},
		"good":              {good, Answered, nil},
		"no version":        {strings.Replace(good, `"version":1,`, "", 1), Answered, nil},
		"other question":    {answer("app", "r", "gone", "approved"), Pending, nil},
		"corrupt":           {good[:len(good)-9], Unknown, nil},
		"trailing data":     {good + "{}", Unknown, nil},
		"null":              {"null", Unknown, nil},
		"future version":    {strings.Replace(good, `"version":1`, `"version":2`, 1), Unknown, nil},
		"other run":         {answer("app", "s", "ok", "approved"), Unknown, nil},
		"other project":     {answer("apps", "r", "ok", "approved"), Unknown, nil},
		"no identity":       {`{"version":1,"responses":{"ok":{"block":"ok","value":"approved"}}}`, Unknown, nil},
		"filed elsewhere":   {strings.Replace(good, `{"ok":{`, `{"old":{`, 1), Unknown, nil},
		"filed twice":       {strings.Replace(good, `"responses":{`, `"responses":{"old":{"block":"ok","value":"changes-requested"},`, 1), Unknown, nil},
		"wrong block":       {strings.Replace(good, `"block":"ok"`, `"block":"no"`, 1), Unknown, nil},
		"unoffered value":   {answer("app", "r", "ok", "maybe"), Unknown, nil},
		"repeated answer":   {strings.Replace(good, `"responses":{`, `"responses":{"ok":{"block":"ok","value":"changes-requested"},`, 1), Unknown, nil},
		"case repeat":       {strings.Replace(good, `"run":"r"`, `"run":"r","Run":"r"`, 1), Unknown, nil},
		"huge number first": {strings.Replace(good, `"version":1,`, `"version":1,"x":1e999,"run":"other",`, 1), Unknown, nil},
		"no time":           {strings.Replace(good, `"at":"2026-12-23T14:20:00-06:00"`, `"at":""`, 1), Unknown, nil},
		"unreadable time":   {strings.Replace(good, `2026-12-23T14:20:00-06:00`, `yesterday`, 1), Unknown, nil},
		"before the report": {strings.Replace(good, `2026-12-23T14:20`, `2026-10-23T14:20`, 1), Unknown, nil},
		"after the capture": {strings.Replace(good, `2026-12-23T14:20`, `2026-12-24T14:20`, 1), Unknown, nil},
		"file older":        {strings.Replace(good, `"updated":""`, `"updated":"2026-12-22T00:00:00Z"`, 1), Unknown, nil},
		"file undated":      {strings.Replace(good, `"updated":""`, `"updated":"soon"`, 1), Unknown, nil},
		"repeated id":       {"", Unknown, []string{approvalBlock, approvalBlock}},
		"unreadable body":   {"", Unknown, []string{`{"type":"approval","id":7}`}},
	} {
		t.Run(name, func(t *testing.T) {
			project := app(t)
			blocks := tc.blocks
			if blocks == nil {
				blocks = []string{approvalBlock}
			}
			dir := putReport(t, project, "app", "r", awaiting, old, blocks...)
			if tc.answers != "" {
				put(t, filepath.Join(dir, "responses.json"), tc.answers)
			}
			f := collect(t, project)
			q := f.Reports[0].Questions[0]
			if q.State != tc.want || (q.Answer != "") != (tc.want == Answered) || (q.Why != "") != (tc.want == Unknown) {
				t.Fatalf("question = %+v, want %s", q, tc.want)
			}
			// Deck shows what is in the file under this id, and takes no other answer then. It
			// does not show the answers to another report.
			shown, _ := respond.LoadFor(dir, "app", "r")
			if _, there := shown.Responses["ok"]; q.ID == "ok" && q.Filed != there {
				t.Errorf("filed = %v, but Deck has %+v", q.Filed, shown)
			}
			if f.Reports[0].File != "r/report.json" {
				t.Error(f.Reports[0].File)
			}
			if tc.want == Unknown && !hasGap(f.Gaps, FromAnswers, Ambiguous) && f.Reports[0].answersState == Read {
				t.Errorf("no gap in %v", f.Gaps)
			}
		})
	}
}

func TestReportIdentityMustBeUnique(t *testing.T) {
	project := app(t)
	dir := putReport(t, project, "app", "same", awaiting, old, approvalBlock)
	put(t, filepath.Join(dir, "responses.json"), answer("app", "same", "ok", "approved"))
	data, _ := os.ReadFile(filepath.Join(dir, "report.json"))
	for name, edit := range map[string]*strings.Replacer{
		"copy":   strings.NewReplacer(),
		"stray":  strings.NewReplacer(`"app"`, `"apple"`, `"same"`, `"stray"`),
		"twice":  strings.NewReplacer(`"status"`, `"status":"done","status"`, `"same"`, `"twice"`),
		"newer":  strings.NewReplacer("report@1", "report@2"),
		"broken": strings.NewReplacer("{", ""),
	} {
		put(t, filepath.Join(project, ".harness", name, "report.json"), edit.Replace(string(data)))
	}
	f := collect(t, project)
	if len(f.Reports) != 4 {
		t.Fatalf("reports = %d, want 4", len(f.Reports))
	}
	for _, r := range f.Reports {
		if r.Unresolved == "" || r.has(Pending) || r.has(Answered) || r.Foreign != (len(r.Questions) == 0) {
			t.Errorf("%s was resolved: %+v", r.Run, r)
		}
	}
	if !hasGap(f.Gaps, FromReports, Invalid) || !hasGap(f.Gaps, FromReports, Unsupported) || !says(f.Gaps, "2 report files claim this same run.") {
		t.Errorf("gaps = %v", f.Gaps)
	}
}

// Whichever of its repeated fields a decoder would keep, a copy that names this
// project and this run may hold the live answer. The question here is then not
// known to be waiting. A file of another project says nothing about a run here.
func TestAnotherFileCannotHideACollision(t *testing.T) {
	const projectField, idField = `"project":"app"`, `"id":"r"`
	for name, tc := range map[string]struct {
		field, with string
		want        QuestionState
	}{
		"same project":          {projectField, projectField, Unknown},
		"other project":         {projectField, `"project":"secret-apple"`, Pending},
		"project first":         {projectField, `"project":"app","project":"secret-apple"`, Unknown},
		"project last":          {projectField, `"project":"secret-apple","project":"app"`, Unknown},
		"project between":       {projectField, `"project":"x","project":"app","project":"y"`, Unknown},
		"project case first":    {projectField, `"PROJECT":"app","project":"secret-apple"`, Unknown},
		"project case last":     {projectField, `"project":"secret-apple","Project":"app"`, Unknown},
		"project escaped":       {projectField, `"\u0070roject":"\u0061pp","project":"secret-apple"`, Unknown},
		"project then null":     {projectField, `"project":"app","project":null`, Unknown},
		"project then number":   {projectField, `"project":"app","project":7`, Unknown},
		"project after number":  {projectField, `"project":7,"project":"app"`, Unknown},
		"run first":             {idField, `"id":"r","id":"secret-run"`, Unknown},
		"run last":              {idField, `"id":"secret-run","id":"r"`, Unknown},
		"run case first":        {idField, `"ID":"r","id":"secret-run"`, Unknown},
		"run case last":         {idField, `"id":"secret-run","Id":"r"`, Unknown},
		"both first":            {idField, `"id":"r","id":"secret-run","project":"app","project":"secret-apple"`, Unknown},
		"schema first":          {idField, `"id":"r","schema":"harness-deck/report@2"`, Unknown},
		"schema last":           {`"schema":`, `"schema":"harness-deck/report@2","schema":`, Unknown},
		"other projects":        {projectField, `"project":"secret-apple","project":"secret-pear"`, Pending},
		"other project, nested": {projectField, `"x":{"project":"app"},"project":"secret-apple","project":"secret-apple"`, Pending},
		"other project, longer": {projectField, `"projects":"app","project":"secret-apple","project":"secret-apple"`, Pending},
		"other spelling":        {projectField, `"project":"App","project":"secret-apple"`, Pending},
		"other runs":            {idField, `"id":"secret-run","id":"secret-two"`, Pending},
		"other run, nested":     {idField, `"x":[{"id":"r"}],"id":"secret-run","id":"secret-run"`, Pending},
	} {
		t.Run(name, func(t *testing.T) {
			project := app(t)
			data, err := os.ReadFile(filepath.Join(putReport(t, project, "app", "r", awaiting, old, approvalBlock), "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(string(data), tc.field) != 1 {
				t.Fatalf("%s is not in the fixture once", tc.field)
			}
			stray := filepath.Join(project, ".harness/stray")
			put(t, filepath.Join(stray, "report.json"), strings.Replace(string(data), tc.field, tc.with, 1))
			f := collect(t, project)
			if len(f.Reports) != 2 {
				t.Fatalf("reports = %d, want 2", len(f.Reports))
			}
			for _, r := range f.Reports {
				if r.Foreign {
					if r.Unresolved == "" || r.Run != "" || len(r.Questions) != 0 {
						t.Errorf("the copy kept its words: %+v", r)
					}
				} else if r.Questions[0].State != tc.want {
					t.Errorf("question = %+v, want %s", r.Questions[0], tc.want)
				}
			}
			if !hasGap(f.Gaps, FromReports, Ambiguous) {
				t.Errorf("gaps = %v", f.Gaps)
			}
		})
	}
}

func TestReplacedQuestionDoesNotInheritItsAnswer(t *testing.T) {
	project := app(t)
	dir := putReport(t, project, "app", "r", awaiting, "2026-12-23T14:10:00-06:00", approvalBlock)
	put(t, filepath.Join(dir, "responses.json"), answer("app", "r", "ok", "approved")) // 14:20
	putReport(t, project, "app", "r", awaiting, "2026-12-23T14:40:00-06:00", strings.Replace(approvalBlock, "the plan", "deleting the archive", 1))
	if q := collect(t, project).Reports[0].Questions[0]; q.State != Unknown || q.Answer != "" || !q.AnsweredAt.IsZero() || !strings.Contains(q.Why, "older than this report") {
		t.Errorf("question = %+v", q)
	}
}

// If Deck kept the words that an answer was given to, no date matters.
func TestSavedWordsDecide(t *testing.T) {
	long := strings.Replace(approvalBlock, "the plan", strings.Repeat("the plan ", 6<<10), 1)
	pick := strings.Replace(approvalBlock, `"approval"`, `"ask","mode":"choice","options":["a","b"]`, 1)
	other := strings.Replace(pick, `"a"`, `"c"`, 1)
	for name, tc := range map[string]struct {
		was, value, now, status string
		want                    QuestionState
		worded, open            bool
	}{
		"same":                        {approvalBlock, "approved", approvalBlock, awaiting, Answered, true, false},
		"same, finished":              {approvalBlock, "approved", approvalBlock, "done", Answered, true, false},
		"same, and long":              {long, "approved", long, awaiting, Answered, true, false},
		"other options":               {pick, "a", other, awaiting, Pending, false, true},
		"other options, finished":     {pick, "a", other, "done", Inactive, false, false},
		"two questions have that id":  {approvalBlock, "approved", approvalBlock + "," + pick, awaiting, Unknown, false, true},
		"two questions, finished":     {approvalBlock, "approved", approvalBlock + "," + pick, "done", Unknown, false, false},
		"another type, same as title": {approvalBlock, "approved", pick, awaiting, Pending, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			project := app(t)
			dir := putReport(t, project, "app", "r", awaiting, "2026-12-23T14:10:00-06:00", tc.was)
			for range 21 {
				if _, err := respond.RecordIf(dir, "app", "r", respond.Response{Block: "ok", Value: tc.value, At: "2026-12-23T14:20:00-06:00"}, func(respond.File) (manifest.Block, error) {
					rep, err := manifest.Parse([]byte(`{"blocks":[` + tc.was + `]}`))
					if err != nil {
						return manifest.Block{}, err
					}
					return rep.Blocks[0], nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			putReport(t, project, "app", "r", tc.status, "2026-12-23T14:40:00-06:00", tc.now) // newer than the answer
			r := collect(t, project).Reports[0]
			if q := r.Questions[0]; q.State != tc.want || q.Worded != tc.worded || q.Open != tc.open || !q.Filed || (q.Answer != "") != (tc.want == Answered) {
				t.Errorf("question = %+v", q)
			}
			rep, err := manifest.Parse([]byte(`{"blocks":[` + tc.was + `]}`))
			if err != nil {
				t.Fatal(err)
			}
			shared := strings.HasPrefix(name, "two questions") // nobody knows which of them
			want := []Given{{ID: "ok", Asked: manifest.Asked(rep.Blocks[0]), Doubt: shared}}
			if !slices.Equal(r.Answered, want) {
				t.Errorf("answered = %v, want %v", r.Answered, want)
			}
		})
	}
}

func TestNotedAnswerIsNotQuoted(t *testing.T) {
	project := app(t)
	dir := putReport(t, project, "app", "r", "done", old, approvalBlock)
	put(t, filepath.Join(dir, "responses.json"), strings.Replace(answer("app", "r", "ok", "approved"), `"value"`, `"note":"only if private","value"`, 1))
	f := collect(t, project)
	if q := f.Reports[0].Questions[0]; !q.Noted || q.Answer != "" || q.State != Answered {
		t.Errorf("question = %+v", q)
	}
	lacks(t, f, "only if private")
}

func TestUnknownValuesAreNotShown(t *testing.T) {
	project := app(t)
	putReport(t, project, "app", "r", "/Users/someone/x me@corp.example "+strings.Repeat("long", 500), old, approvalBlock)
	f := collect(t, project)
	if f.Reports[0].Status != unrecognized || f.Reports[0].Unresolved == "" {
		t.Errorf("report = %+v", f.Reports[0])
	}
	lacks(t, f, "someone", "corp.example", "longlong")
}

func TestDriftIsOnlyWhatAReportFlagsItself(t *testing.T) {
	project := app(t)
	putReport(t, project, "app", "a", "done", old, `{"type":"risks","title":"Scope drift?","risks":[{"severity":"high","label":"It grew"},{"severity":"low","label":"All well"}],"callouts":[{"level":"info","markdown":"Fine"},{"level":"warn","markdown":"Not asked for"}]}`)
	putReport(t, project, "app", "b", "done", old, `{"type":"risks","title":"Risks","risks":[{"severity":"high","label":"Scope drift"}]}`)
	for _, r := range collect(t, project).Reports {
		if want := map[string]string{"a": "It grew|Not asked for", "b": ""}[r.Run]; strings.Join(r.Drift, "|") != want {
			t.Errorf("%s: drift = %q", r.Run, r.Drift)
		}
	}
}

func TestRepeatedFieldsAreFoundPastIgnoredData(t *testing.T) {
	for text, want := range map[string]bool{
		`{"a":1,"b":[{"c":1},{"c":2}]}`:                  false,
		`{"responses":{"q":1,"Q":2}}`:                    false,
		`{"x":1e999,"b":2}`:                              false,
		`{"x":1e999,"id":"a","id":"b"}`:                  true,
		`{"status":"done","\u017ftatus":"draft"}`:        true,
		`{"responses":{"q":1},"re\u017fponses":{"q":2}}`: true,
		`{"a":1} {"a":1}`:                                true,
		`{"a":1`:                                         true,
		``:                                               true,
	} {
		if got := repeatsKey([]byte(text)); got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

type repo struct {
	t   *testing.T
	dir string
	at  time.Time
}

func newRepo(t *testing.T, dir string) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	r := &repo{t, dir, from.Add(-time.Hour)}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("init", "-q", "-b", "main", "--ref-format=files")
	r.commit("base")
	r.at = from.Add(time.Minute)
	return r
}

// git inherits nothing but PATH. These fixtures commit, reset --hard and delete
// branches, and an inherited GIT_DIR, GIT_WORK_TREE or GIT_INDEX_FILE would
// aim that at a real repository despite -C.
func (r *repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-c", "protocol.file.allow=always"}, args...)...)
	stamp := r.at.Format(time.RFC3339)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.t.TempDir(), "LC_ALL=C",
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(r.dir), // never look above the fixture
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_AUTHOR_DATE=" + stamp, "GIT_COMMITTER_DATE=" + stamp}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	r.at = r.at.Add(time.Minute)
	return strings.TrimSpace(string(out))
}

func (r *repo) commit(name string) string {
	put(r.t, filepath.Join(r.dir, name), name)
	r.git("add", ".")
	r.git("commit", "-qm", name)
	return r.git("rev-parse", "HEAD")
}

// The fixture helper itself must be safe to run from a hook or a worktree tool
// that exports Git's own variables. The canary is another temporary folder.
func TestGitFixturesIgnoreInheritedEnvironment(t *testing.T) {
	canary := newRepo(t, filepath.Join(t.TempDir(), "canary"))
	state := func() string {
		index, _ := os.ReadFile(filepath.Join(canary.dir, ".git/index"))
		logs, _ := os.ReadFile(filepath.Join(canary.dir, ".git/logs/HEAD"))
		return canary.git("for-each-ref") + string(index) + string(logs)
	}
	before := state()
	for name, value := range map[string]string{
		"GIT_DIR": ".git", "GIT_WORK_TREE": ".", "GIT_INDEX_FILE": ".git/index", "GIT_COMMON_DIR": ".git", "GIT_OBJECT_DIRECTORY": ".git/objects",
	} {
		t.Setenv(name, filepath.Join(canary.dir, value))
	}
	r := newRepo(t, filepath.Join(t.TempDir(), "app"))
	r.git("checkout", "-qb", "topic")
	r.commit("one")
	r.git("reset", "-q", "--hard", "HEAD~1")
	r.git("checkout", "-q", "main")
	r.git("branch", "-qD", "topic")
	if after := state(); after != before {
		t.Errorf("a fixture changed another repository:\n%s\n%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".git/logs/HEAD")); err != nil {
		t.Error("the fixture did not use its own repository")
	}
}

func TestHistoryFromRealRepositories(t *testing.T) {
	check := func(t *testing.T, f Facts, revisions int, moves ...Movement) {
		t.Helper()
		if len(f.Activity.Revisions) != revisions {
			t.Errorf("revisions = %d, want %d", len(f.Activity.Revisions), revisions)
		}
		for _, m := range moves {
			if moved(f.Activity, m) == 0 {
				t.Errorf("no %s in %v", m, f.Activity.Moves)
			}
		}
	}
	t.Run("amend, reset and rebase are not extra revisions", func(t *testing.T) {
		r := newRepo(t, filepath.Join(t.TempDir(), "app"))
		r.git("checkout", "-qb", "topic")
		r.commit("one")
		r.git("commit", "-q", "--amend", "-m", "one again")
		r.git("checkout", "-q", "main")
		r.commit("two")
		r.git("checkout", "-q", "topic")
		r.git("rebase", "-q", "main")
		r.git("reset", "-q", "--hard", "HEAD~1")
		check(t, collect(t, r.dir), 2, Amend, Rebase, Reset, Checkout)
	})
	t.Run("pull contents stay unknown", func(t *testing.T) {
		root := t.TempDir()
		up := newRepo(t, filepath.Join(root, "up"))
		up.git("clone", "-q", up.dir, filepath.Join(root, "app"))
		up.commit("one")
		down := &repo{t, filepath.Join(root, "app"), up.at}
		down.git("pull", "-q", "--ff-only")
		check(t, collect(t, down.dir), 0, Pull)
	})
	t.Run("work in linked worktrees", func(t *testing.T) {
		root := t.TempDir()
		r := newRepo(t, filepath.Join(root, "app"))
		r.git("worktree", "add", "-q", "-b", "side", filepath.Join(root, "side"))
		r.git("worktree", "add", "-q", "--detach", filepath.Join(root, "loose"))
		if f := collect(t, r.dir); recorded(f.Activity) || f.Activity.Partial {
			t.Errorf("adding a worktree counted as activity: %+v", f.Activity)
		}
		side, loose := &repo{t, filepath.Join(root, "side"), r.at}, &repo{t, filepath.Join(root, "loose"), r.at}
		id, other := side.commit("elsewhere"), loose.commit("detached")
		f := collect(t, r.dir)
		check(t, f, 2)
		for _, rev := range f.Activity.Revisions {
			if want := map[string]Seen{id: {OnWorktree: true, OnBranch: true}, other: {OnWorktree: true}}[rev.ID]; rev.Seen != want {
				t.Errorf("%s seen in %v, want %v", rev.ID, rev.Seen, want)
			}
		}
		if f.Activity.Partial || f.Activity.Worktrees != 2 {
			t.Errorf("worktrees that were read left a gap: %v", f.Gaps)
		}
		if linked := collect(t, side.dir); linked.Activity.State != Unsupported || recorded(linked.Activity) {
			t.Errorf("linked worktree = %+v", linked.Activity)
		}
	})
	t.Run("moves that move nothing", func(t *testing.T) {
		r := newRepo(t, filepath.Join(t.TempDir(), "app"))
		r.git("reset", "-q", "--hard")
		r.git("checkout", "-qb", "topic")
		if a := collect(t, r.dir).Activity; recorded(a) {
			t.Errorf("activity = %+v", a)
		}
	})
}

// A worktree log that was not read is a gap with its own reason. It is said on
// the page only where a missed commit would change what the page says.
func TestWorktreeLogsThatCannotBeRead(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	put(t, outside, logLine(9, from, "commit: stolen"))
	const missed = "Commits made there without a branch may not be shown."
	for name, tc := range map[string]struct {
		plant func(entry string) error // entry is .git/worktrees/loose
		state State
		says  string
	}{
		"absent": {func(e string) error { return os.MkdirAll(e, 0o755) }, Absent, "1 linked worktree log was missing. " + missed},
		"link": {func(e string) error {
			return errors.Join(os.MkdirAll(filepath.Join(e, "logs"), 0o755), os.Symlink(outside, filepath.Join(e, "logs/HEAD")))
		}, Refused, "1 linked worktree log was a link or special file, and not opened. " + missed},
		"hard link": {func(e string) error {
			return errors.Join(os.MkdirAll(filepath.Join(e, "logs"), 0o755), os.Link(outside, filepath.Join(e, "logs/HEAD")))
		}, Refused, "not opened"},
		"linked folder": {func(e string) error {
			return errors.Join(os.MkdirAll(filepath.Dir(e), 0o755), os.Symlink(filepath.Dir(outside), e))
		}, Refused, "not opened"},
		// The folder of all worktrees can hold any number of logs, so it is never "1 log".
		"linked parent": {func(e string) error { return os.Symlink(filepath.Dir(outside), filepath.Dir(e)) }, Refused,
			"The folder of linked worktrees is a link or special file, and was not opened. How many logs it holds is unknown. " + missed},
		"unreadable parent": {func(e string) error {
			for i := range 3 {
				put(t, filepath.Join(filepath.Dir(e), fmt.Sprint(i), "logs/HEAD"), logLine(9, from, "commit: x"))
			}
			return os.Chmod(filepath.Dir(e), 0)
		}, Unreadable, "The folder of linked worktrees could not be read. How many logs it holds is unknown. " + missed},
		"too long": {func(e string) error {
			return errors.Join(os.MkdirAll(filepath.Join(e, "logs"), 0o755),
				os.WriteFile(filepath.Join(e, "logs/HEAD"), []byte(strings.Repeat(logLine(2, from.Add(-time.Hour), "commit: x"), maxLogBytes/100)), 0o644))
		}, Truncated, "Some linked worktree logs were not read in full. " + missed},
		"too many": {func(e string) error {
			for i := range maxWorktrees + 1 {
				put(t, filepath.Join(filepath.Dir(e), fmt.Sprint(i), "logs/HEAD"), logLine(2, from.Add(-time.Hour), "commit: x"))
			}
			return nil
		}, Truncated, "Some linked worktree logs were not read in full. " + missed},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "unreadable parent" && os.Geteuid() == 0 {
				t.Skip("root can read every folder")
			}
			dir := filepath.Join(t.TempDir(), "app")
			t.Cleanup(func() { os.Chmod(filepath.Join(dir, ".git/worktrees"), 0o755) }) // so it can be removed
			quiet := logLine(2, from.Add(-time.Hour), "commit: before")
			put(t, filepath.Join(dir, ".git/logs/HEAD"), quiet)
			put(t, filepath.Join(dir, ".git/logs/refs/heads/main"), quiet)
			if err := tc.plant(filepath.Join(dir, ".git/worktrees/loose")); err != nil {
				t.Fatal(err)
			}
			f := collect(t, dir)
			if a := f.Activity; !hasGap(f.Gaps, FromGit, tc.state) || !a.Partial || !a.WorktreesCut || recorded(a) || !says(f.Gaps, tc.says) {
				t.Errorf("activity %+v, gaps %v", a, f.Gaps)
			}
			lacks(t, f, oid(9), outside)
		})
	}
}

func TestLogParsing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	long := "commit: " + strings.Repeat("x", 3*maxLogLine)
	put(t, filepath.Join(dir, ".git/logs/HEAD"), "garbage\n"+
		logLine(2, from.Add(-time.Second), "commit: before")+
		logLine(3, from, "commit: first moment")+
		logLine(4, from.Add(time.Minute), long)+
		logLine(5, from.Add(2*time.Minute), "custom-tool https://user:secret@example.com/x: thing")+
		logLine(6, until, "commit: next interval")+
		logLine(7, until.Add(24*time.Hour), "commit: wrong clock"))
	f := collect(t, dir)
	if a := f.Activity; len(a.Revisions) != 2 || !a.Later || moved(a, Other) != 1 || !a.Partial {
		t.Errorf("activity = %+v", a)
	}
	for _, st := range []State{Invalid, Ambiguous, Absent, Truncated} { // garbage, clock, no branch logs, long line
		if !hasGap(f.Gaps, FromGit, st) {
			t.Errorf("no %s gap in %v", st, f.Gaps)
		}
	}
	lacks(t, f, "secret", "custom-tool", "xxxx", "first moment", "private@", "private person")

	// A log too big to read whole still yields its newest entries, and is
	// always a gap: entries need not be in time order, so an old one near the
	// cut proves nothing about what came before it.
	for _, old := range []time.Time{from.Add(-time.Hour), from.Add(time.Second)} {
		filler := logLine(8, from.Add(time.Minute), "commit: out of order") +
			strings.Repeat(logLine(9, old, "checkout: moving"), maxLogBytes/100)
		put(t, filepath.Join(dir, ".git/logs/HEAD"), filler+logLine(3, from.Add(time.Minute), "commit: newest"))
		if f := collect(t, dir); len(f.Activity.Revisions) != 1 || !hasGap(f.Gaps, FromGit, Truncated) {
			t.Errorf("cut log from %v: %d revisions, gaps %v", old, len(f.Activity.Revisions), f.Gaps)
		}
	}
}

// vanishing removes a file or folder at the nth check of the deadline.
type vanishing struct {
	context.Context
	left int
	path string
}

func (v *vanishing) Err() error {
	if v.left--; v.left == 0 {
		os.RemoveAll(v.path)
	}
	return nil
}

func TestRecordsThatDisappearMidReadLeaveAGap(t *testing.T) {
	for path, source := range map[string]string{".harness/r/report.json": FromReports, ".harness/r": FromReports, ".harness/r/responses.json": FromAnswers} {
		project := app(t)
		seen := false
		for n := 1; n < 60; n++ {
			put(t, filepath.Join(putReport(t, project, "app", "r", awaiting, old, approvalBlock), "responses.json"), answer("app", "r", "ok", "approved"))
			f, err := Collect(&vanishing{context.Background(), n, filepath.Join(project, path)}, project, Interval{from, until})
			if err != nil {
				t.Fatal(err)
			}
			if hasGap(f.Gaps, source, Absent) {
				seen = true
				if len(f.Reports) > 0 && !f.Reports[0].has(Unknown) {
					t.Errorf("%s gone at check %d: %+v", path, n, f.Reports)
				}
			}
		}
		if !seen {
			t.Errorf("%s disappeared without a gap", path)
		}
	}
}

// hiccup fails one check of the deadline, which cuts one folder listing short.
type hiccup struct {
	context.Context
	left int
}

func (h *hiccup) Err() error {
	if h.left--; h.left == 0 {
		return context.DeadlineExceeded
	}
	return nil
}

// If the folder was not listed to its end, an answers file that is not there
// now may have been there before.
func TestPartialListingCannotProveThereIsNoAnswer(t *testing.T) {
	run := putReport(t, app(t), "app", "r", awaiting, old, approvalBlock)
	for check, want := range map[int]QuestionState{0: Pending, 2: Unknown} { // 2 is inside the listing
		c := &collector{reader: reader{ctx: &hiccup{context.Background(), check}, left: maxTotalBytes, entries: maxEntries, items: maxItems}, Interval: Interval{from, until}}
		dir, _, err := OpenDir(run)
		if err != nil {
			t.Fatal(err)
		}
		visited, bad := false, map[State]int{}
		c.walkReports(dir, nil, bad, func(dir *os.Root, _ string, answers State) bool {
			visited = true
			r, st := c.report(dir, answers, "app")
			if st != Read || r.Questions[0].State != want || (bad[Truncated] > 0) != (want == Unknown) {
				t.Errorf("check %d: %s, bad %v, report %+v", check, st, bad, r)
			}
			return true
		})
		dir.Close()
		if !visited {
			t.Errorf("check %d: the report was not reached", check)
		}
	}
}

// ---- unsafe inputs ----

func TestUnsafeFilesAreRefused(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	put(t, outside, board("2026-12-23", "## Now\n### [now] Stolen text\n"))
	for name, plant := range map[string]func(string) error{
		"link out":  func(p string) error { return os.Symlink(outside, p) },
		"link in":   func(p string) error { return os.Symlink("../../inside", p) },
		"hard link": func(p string) error { return os.Link(outside, p) },
		"fifo":      func(p string) error { return syscall.Mkfifo(p, 0o600) },
		"directory": func(p string) error { return os.Mkdir(p, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			project := app(t)
			put(t, filepath.Join(project, "inside"), board("2026-12-23", "## Now\n### [now] Stolen text\n"))
			run := putReport(t, project, "app", "r", awaiting, old, approvalBlock)
			if err := errors.Join(os.MkdirAll(filepath.Join(project, ".docs/ai"), 0o755), os.Remove(filepath.Join(project, ".git/logs/HEAD"))); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{filepath.Join(project, ".docs/ai/STATUS.md"), filepath.Join(project, ".git/logs/HEAD"), filepath.Join(run, "responses.json")} {
				if err := plant(p); err != nil {
					t.Fatal(err)
				}
			}
			f := collect(t, project)
			for _, source := range []string{FromBoard, FromGit, FromAnswers} {
				if !hasGap(f.Gaps, source, Refused) {
					t.Errorf("%s was not refused: %v", source, f.Gaps)
				}
			}
			if !f.Reports[0].has(Unknown) {
				t.Error("a question with refused answers counted as waiting")
			}
			lacks(t, f, "stolen")
		})
	}
	t.Run("linked folders", func(t *testing.T) {
		project := app(t)
		putReport(t, project, "app", "r", awaiting, old, approvalBlock)
		put(t, filepath.Join(project, "docs/ai/STATUS.md"), board("2026-12-23", "## Now\n### [now] Stolen text\n"))
		if err := errors.Join(os.Rename(filepath.Join(project, ".harness"), filepath.Join(project, "real")),
			os.Symlink("real", filepath.Join(project, ".harness")), os.Symlink("docs", filepath.Join(project, ".docs"))); err != nil {
			t.Fatal(err)
		}
		f := collect(t, project)
		if !hasGap(f.Gaps, FromBoard, Refused) || !hasGap(f.Gaps, FromReports, Refused) || len(f.Reports) > 0 {
			t.Errorf("a linked folder was followed: %+v", f)
		}
		lacks(t, f, "stolen", "approve the plan")
	})
}

func TestLimits(t *testing.T) {
	project := app(t)
	put(t, filepath.Join(project, ".docs/ai/STATUS.md"), strings.Repeat("x", 70<<10))
	put(t, filepath.Join(project, ".harness/big/report.json"), strings.Repeat(" ", maxReportBytes+1))
	many := make([]string, 20000)
	for i := range many {
		many[i] = fmt.Sprintf(`{"type":"ask","id":"q%d","prompt":"p"}`, i)
	}
	putReport(t, project, "app", "many", awaiting, old, many...)
	put(t, filepath.Join(project, ".git/logs/HEAD"), strings.Repeat(logLine(3, from, "commit: x"), maxLogEntries+1))
	f := collect(t, project)
	for _, source := range []string{FromBoard, FromReports, FromGit} {
		if !hasGap(f.Gaps, source, Truncated) {
			t.Errorf("no limit for %s: %v", source, f.Gaps)
		}
	}
	if len(f.Reports[0].Questions) != maxQuestions || !f.Reports[0].Cut || f.Activity.Entries != maxLogEntries {
		t.Errorf("%d questions, %d entries", len(f.Reports[0].Questions), f.Activity.Entries)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if f, err := Collect(ctx, project, Interval{from, until}); err != nil || !hasGap(f.Gaps, FromGit, Truncated) || !hasGap(f.Gaps, FromBoard, Truncated) {
		t.Errorf("out of time: %v, %v", f.Gaps, err)
	}
}

func TestManyReportsKeepTheNewest(t *testing.T) {
	project := app(t)
	start := until.Add(-300 * time.Hour)
	for i := range maxReportsPerDir + 50 {
		at := start.Add(time.Duration(i) * time.Hour)
		putReport(t, project, "app", at.UTC().Format("20060102T150405Z"), "done", at.Format(time.RFC3339))
	}
	newest := until.Add(-10 * time.Minute)
	run := newest.UTC().Format("20060102T150405Z")
	putReport(t, project, "app", run, awaiting, newest.Format(time.RFC3339), approvalBlock)
	if f := collect(t, project); len(f.Reports) != maxReportsPerDir || f.Reports[0].Run != run || !hasGap(f.Gaps, FromReports, Truncated) {
		t.Errorf("%d reports, newest %q, gaps %v", len(f.Reports), f.Reports[0].Run, f.Gaps)
	}
}

// expiring runs out of time after a number of checks.
type expiring struct {
	context.Context
	left int
}

func (e *expiring) Err() error {
	if e.left--; e.left < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

// Wherever the deadline falls, whatever is missing is a gap.
func TestDeadlineAtAnyPointLeavesAGap(t *testing.T) {
	project := app(t)
	put(t, filepath.Join(project, ".docs/ai/STATUS.md"), board("2026-12-22", "## Needs you\n- Ship\n"))
	put(t, filepath.Join(project, ".git/logs/HEAD"), logLine(3, from, "commit: x")+logLine(4, from, "commit: y"))
	putReport(t, project, "app", "a", awaiting, old, approvalBlock, askBlock)
	putReport(t, project, "app", "b", awaiting, old, decisionBlock)
	size := func(f Facts) (n int) {
		for _, r := range f.Reports {
			n += len(r.Questions)
		}
		return n + len(f.Activity.Revisions) + len(f.Board.NeedsYou)
	}
	whole := size(collect(t, project))
	for n := range 1000 {
		ctx := &expiring{context.Background(), n}
		f, err := Collect(ctx, project, Interval{from, until})
		if err != nil {
			t.Fatal(err)
		}
		if ctx.left >= 0 {
			if size(f) != whole || n < 20 {
				t.Errorf("finished after %d checks with %d records", n, size(f))
			}
			return
		}
		if size(f) < whole && !slices.ContainsFunc(f.Gaps, func(g Gap) bool { return g.State == Truncated }) {
			t.Fatalf("stopped after %d checks: %d of %d records and no gap", n, size(f), whole)
		}
	}
	t.Error("never finished")
}

func TestLongTextIsCutVisibly(t *testing.T) {
	c := &collector{}
	for in, want := range map[string]string{
		"short": "short",
		"a" + strings.Repeat(" ", 9000) + "/Users/someone/x": "a…",
		strings.Repeat("ab ", 9000):                          "ab ab ab…",
	} {
		if got := c.clean(in, 9); got != want {
			t.Errorf("clean(%.10q) = %q, want %q", in, got, want)
		}
	}
}

func TestTheInputMustBeValid(t *testing.T) {
	project := app(t)
	for path, in := range map[string]Interval{project: {until, until}, project + "-missing": {from, until}, " \t": {from, until}, project + "/.git/logs/HEAD": {from, until}} {
		if _, err := Collect(context.Background(), path, in); err == nil {
			t.Errorf("accepted %q %+v", path, in)
		}
	}
}

// The package must not be able to run programs, serve or call out itself.
func TestNoProcessOrNetworkImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, banned := range []string{"net", "os/exec", "plugin"} {
				if path == banned || strings.HasPrefix(path, "net/") || strings.HasSuffix(path, "internal/server") || strings.HasSuffix(path, "internal/config") {
					t.Errorf("%s imports %s", name, path)
				}
			}
		}
	}
}

// "link/../app" is a sibling of the folder the link leads to. Cleaning the
// text first would read a different checkout, beside the link.
func TestInputPathsFollowTheFileSystem(t *testing.T) {
	root := t.TempDir()
	for name, n := range map[string]int{"near/app": 5, "far/app": 6} {
		put(t, filepath.Join(root, name, ".git/logs/HEAD"), logLine(n, from, "commit: x"))
	}
	if err := os.Mkdir(filepath.Join(root, "far/deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../far/deep", filepath.Join(root, "near/link")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, "near/link")) // PWD keeps the link's spelling
	t.Setenv("PWD", filepath.Join(root, "near/link"))
	for path, want := range map[string]int{
		root + "/near/link/../app": 6, "../app": 6, "../../near/app": 5, "../../near/link/../app/.": 6, root + "/near/../far//app/": 6,
	} {
		if r := collect(t, path).Activity.Revisions; len(r) != 1 || r[0].ID != oid(want) {
			t.Errorf("%s read %+v, want revision %d", path, r, want)
		}
	}
	for _, path := range []string{"", "../missing/../app", "../app/.git/logs/HEAD/.."} {
		if dir, got, err := OpenDir(path); err == nil {
			dir.Close()
			t.Errorf("%q opened %s", path, got)
		}
	}
}

// An answer without its words is in doubt only while the report waits for its owner.
func TestAnswerToAGoneQuestion(t *testing.T) {
	for more, want := range map[string]bool{`"status":"awaiting-review"`: true, `"status":"awaiting-review","archived":true`: false, `"status":"done"`: false} {
		project := filepath.Join(t.TempDir(), "app")
		file := filepath.Join(project, ".harness/reports/r/report.json")
		put(t, file, `{"schema":"harness-deck/report@1","project":"app","id":"r","created":"2026-12-23T10:00:00-06:00",`+more+`,"blocks":[]}`)
		put(t, filepath.Join(filepath.Dir(file), "responses.json"), `{"version":1,"project":"app","run":"r","responses":{"q":{"block":"q","value":"yes","at":"2026-12-23T11:00:00-06:00"}}}`)
		when := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
		if err := os.Chtimes(file, when, when); err != nil {
			t.Fatal(err)
		}
		if r := collect(t, project).Reports[0]; len(r.Answered) != 1 || r.Answered[0].Doubt != want {
			t.Errorf("%s: %+v", more, r.Answered)
		}
	}
}
