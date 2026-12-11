package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
)

const validStatus = `# Larkline status
As of 2026-12-01

## Launch
### [done] Palette
- Fuzzy search
### [now] Plugins
- Plugin API
> Loader still open

## Needs you
- Pick a name

## Recently delivered
- 2026-11-30 Palette shipped

## Not verified
- Windows terminal
`

// statusResponse mirrors the status part of the /api/projects payload.
type statusResponse struct {
	Projects []struct {
		Project string `json:"project"`
		Status  *struct {
			Board struct {
				Title string `json:"title"`
				AsOf  string `json:"as_of"`
				Lanes []struct {
					Name  string `json:"name"`
					Cards []struct {
						State string   `json:"state"`
						Title string   `json:"title"`
						Items []string `json:"items"`
						Note  string   `json:"note"`
					} `json:"cards"`
				} `json:"lanes"`
				NeedsYou []string `json:"needs_you"`
			} `json:"board"`
			Problems []struct {
				Line    int    `json:"line"`
				Message string `json:"message"`
			} `json:"problems"`
			Raw        string `json:"raw"`
			LastCommit string `json:"last_commit"`
			Stale      bool   `json:"stale"`
		} `json:"status"`
	} `json:"projects"`
}

func statusProjects(t *testing.T, s *Server) statusResponse {
	t.Helper()
	code, body := get(t, s.Handler(), "/api/projects")
	if code != http.StatusOK {
		t.Fatalf("GET /api/projects = %d, want 200", code)
	}
	var got statusResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode: %v; body: %s", err, body)
	}
	return got
}

func TestProjectsViewStatusBoard(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	mkAIDoc(t, gitDir, "larkline", "STATUS.md", validStatus)
	mkAIDoc(t, gitDir, "legacy", "roadmap.md", "# Plan")

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.readCommitTime = func(string) time.Time { return time.Time{} }

	got := statusProjects(t, s)
	if len(got.Projects) != 2 {
		t.Fatalf("got %d projects, want 2", len(got.Projects))
	}
	for _, p := range got.Projects {
		if p.Project == "legacy" {
			if p.Status != nil {
				t.Errorf("legacy has a status board without a STATUS.md")
			}
			continue
		}
		st := p.Status
		if st == nil {
			t.Fatalf("larkline has no status board")
		}
		if len(st.Problems) != 0 || st.Raw != "" {
			t.Errorf("valid file reported problems=%v raw=%q", st.Problems, st.Raw)
		}
		b := st.Board
		if b.Title != "Larkline status" || b.AsOf != "2026-12-01" || len(b.Lanes) != 1 || len(b.Lanes[0].Cards) != 2 {
			t.Fatalf("board = %+v", b)
		}
		if c := b.Lanes[0].Cards[1]; c.State != "now" || c.Title != "Plugins" || c.Note != "Loader still open" {
			t.Errorf("second card = %+v", c)
		}
		if len(b.NeedsYou) != 1 {
			t.Errorf("needs_you = %v", b.NeedsYou)
		}
		if st.Stale || st.LastCommit != "" {
			t.Errorf("no commit time known, got stale=%v last_commit=%q", st.Stale, st.LastCommit)
		}
	}
}

func TestProjectsViewInvalidStatusShowsProblemsAndSource(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	body := "# Broken\nAs of 2026-12-01\n\n## Launch\n### [doing] Wrong\n"
	mkAIDoc(t, gitDir, "broken", "STATUS.md", body)

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.readCommitTime = func(string) time.Time { return time.Time{} }

	st := statusProjects(t, s).Projects[0].Status
	if st == nil {
		t.Fatal("no status board")
	}
	if len(st.Problems) == 0 || st.Problems[0].Line != 5 || !strings.Contains(st.Problems[0].Message, "state") {
		t.Errorf("problems = %+v, want a state problem on line 5", st.Problems)
	}
	if st.Raw != body {
		t.Errorf("raw = %q, want the file text", st.Raw)
	}
}

func TestProjectsViewFlagsStaleStatus(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	mkAIDoc(t, gitDir, "larkline", "STATUS.md", validStatus)

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	commit := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	calls := 0
	s.readCommitTime = func(string) time.Time { calls++; return commit }

	st := statusProjects(t, s).Projects[0].Status
	if st == nil || !st.Stale || st.LastCommit != "2026-12-20" {
		t.Fatalf("status = %+v, want stale with last_commit 2026-12-20", st)
	}
	// A second poll inside commitTTL reuses the cached commit time.
	statusProjects(t, s)
	if calls != 1 {
		t.Errorf("commit time read %d times, want 1 (cached)", calls)
	}
}

func TestStaleBoard(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.Local) }
	cases := []struct {
		name   string
		asOf   string
		commit time.Time
		want   bool
	}{
		{"same day", "2026-12-01", day(1), false},
		{"a week later", "2026-12-01", day(8), false},
		{"nine days later", "2026-12-01", day(10), true},
		{"commit before as-of", "2026-12-10", day(1), false},
		{"unparsable date", "", day(20), false},
	}
	for _, c := range cases {
		if got := staleBoard(c.asOf, c.commit); got != c.want {
			t.Errorf("%s: staleBoard(%q, %s) = %v, want %v", c.name, c.asOf, c.commit.Format(time.DateOnly), got, c.want)
		}
	}
}

func TestProjectsViewNeverFollowsStatusSymlink(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("do not leak"), 0o600); err != nil {
		t.Fatal(err)
	}
	mkAIDoc(t, gitDir, "sneaky", "roadmap.md", "# Plan")
	if err := os.Symlink(secret, filepath.Join(gitDir, "sneaky", ".docs", "ai", "STATUS.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	code, body := get(t, s.Handler(), "/api/projects")
	if code != http.StatusOK {
		t.Fatalf("GET /api/projects = %d", code)
	}
	if strings.Contains(body, "do not leak") {
		t.Fatalf("symlinked STATUS.md target leaked into the response")
	}
	if st := statusProjects(t, s).Projects[0].Status; st != nil {
		t.Errorf("symlinked STATUS.md produced a status board: %+v", st)
	}
}

func TestProjectsViewOversizedStatusIsNotRead(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	big := "# T\nAs of 2026-12-01\n" + strings.Repeat("marker-text\n", maxStatusBytes/8)
	mkAIDoc(t, gitDir, "big", "STATUS.md", big)

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.readCommitTime = func(string) time.Time { return time.Time{} }
	st := statusProjects(t, s).Projects[0].Status
	if st == nil || len(st.Problems) != 1 || !strings.Contains(st.Problems[0].Message, "too large") || st.Raw != "" {
		t.Fatalf("status = %+v, want one too-large problem and no raw text", st)
	}
}

func TestProjectsViewCapsReportedProblems(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	mkAIDoc(t, gitDir, "noisy", "STATUS.md", "# T\nAs of 2026-12-01\n"+strings.Repeat("stray text\n", 200))

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.readCommitTime = func(string) time.Time { return time.Time{} }
	if st := statusProjects(t, s).Projects[0].Status; st == nil || len(st.Problems) != maxStatusProblems {
		t.Fatalf("problems = %d, want %d", len(st.Problems), maxStatusProblems)
	}
}

func TestRepoActivity(t *testing.T) {
	root := t.TempDir()
	if at := repoActivity(root); !at.IsZero() {
		t.Errorf("plain directory reported activity %s", at)
	}
	logs := filepath.Join(root, ".git", "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(logs, "HEAD")
	if err := os.WriteFile(head, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	if err := os.Chtimes(head, want, want); err != nil {
		t.Fatal(err)
	}
	if at := repoActivity(root); !at.Equal(want) {
		t.Errorf("activity = %s, want %s", at, want)
	}
	// A directory inside the repository is not itself a repository.
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if at := repoActivity(child); !at.IsZero() {
		t.Errorf("nested directory borrowed the parent's activity %s", at)
	}
	// A .git that links outside the project is not followed.
	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(root, ".git"), filepath.Join(linked, ".git")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if at := repoActivity(linked); !at.IsZero() {
		t.Errorf("linked .git was followed: %s", at)
	}
}

func TestProjectsViewRefusesStatusBehindLinkedDirectory(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "STATUS.md"), []byte("outside text"), 0o644); err != nil {
		t.Fatal(err)
	}
	docs := filepath.Join(gitDir, "linked", ".docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(docs, "ai")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, body := get(t, s.Handler(), "/api/projects")
	if strings.Contains(body, "outside text") {
		t.Fatalf("STATUS.md behind a linked directory leaked into the response")
	}
}

func TestProjectsViewRefusesHardLinkedStatus(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	secret := filepath.Join(gitDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("linked text"), 0o600); err != nil {
		t.Fatal(err)
	}
	mkAIDoc(t, gitDir, "linked", "roadmap.md", "# Plan")
	if err := os.Link(secret, filepath.Join(gitDir, "linked", ".docs", "ai", "STATUS.md")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, body := get(t, s.Handler(), "/api/projects"); strings.Contains(body, "linked text") {
		t.Fatalf("hard-linked STATUS.md leaked into the response")
	}
}

func TestProjectsViewNeverFollowsLinkedDocs(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("outside doc text"), 0o600); err != nil {
		t.Fatal(err)
	}
	mkAIDoc(t, gitDir, "sneaky", "decisions.md", "# Decisions")
	aiDir := filepath.Join(gitDir, "sneaky", ".docs", "ai")
	for _, name := range []string{"current-state.md", "roadmap.md"} {
		if err := os.Symlink(secret, filepath.Join(aiDir, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, body := get(t, s.Handler(), "/api/projects")
	if strings.Contains(body, "outside doc text") {
		t.Fatalf("a linked current-state.md or roadmap.md leaked into the response")
	}
	var got projectsResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if p := got.Projects[0]; p.HasState || p.HasRoadmap {
		t.Errorf("linked docs were shown: has_state=%v has_roadmap=%v", p.HasState, p.HasRoadmap)
	}
}

func TestProjectsViewIgnoresFIFOAndHardLinkedDocs(t *testing.T) {
	isolateState(t)
	gitDir := t.TempDir()
	mkAIDoc(t, gitDir, "odd", "decisions.md", "# Decisions")
	aiDir := filepath.Join(gitDir, "odd", ".docs", "ai")
	if err := syscall.Mkfifo(filepath.Join(aiDir, "roadmap.md"), 0o644); err != nil {
		t.Skipf("FIFOs unavailable: %v", err)
	}
	if err := syscall.Mkfifo(filepath.Join(aiDir, "STATUS.md"), 0o644); err != nil {
		t.Skipf("FIFOs unavailable: %v", err)
	}
	secret := filepath.Join(gitDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("hard linked doc text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(secret, filepath.Join(aiDir, "current-state.md")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}

	s, err := New(config.Config{CentralDir: t.TempDir(), ScanRoots: []string{gitDir}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	done := make(chan string, 1)
	go func() { _, body := get(t, s.Handler(), "/api/projects"); done <- body }()
	select {
	case body := <-done:
		if strings.Contains(body, "hard linked doc text") {
			t.Fatalf("a hard-linked current-state.md leaked into the response")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("/api/projects hung on a FIFO")
	}
}
