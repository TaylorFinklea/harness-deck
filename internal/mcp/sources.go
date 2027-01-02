package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/projects"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

// reportRow is one stored copy of a report as list_reports shows it. The
// dashboard index keeps one entry per (project, run) — central first — so on
// its own it cannot tell an agent which file it is looking at. A row adds the
// address the follow-up tools need: omit repo_path for source "central", pass
// RepoPath for source "project". RepoPath is an absolute local path; it is
// only ever returned over this process's stdio, never by the HTTP server.
type reportRow struct {
	Project     string `json:"project"`
	Run         string `json:"run"`
	Title       string `json:"title"`
	Kind        string `json:"kind,omitempty"`
	Status      string `json:"status"`
	Created     string `json:"created"`
	OpenAsks    int    `json:"open_asks"`
	Archived    bool   `json:"archived,omitempty"`
	Source      string `json:"source"` // central | project | archify
	RepoPath    string `json:"repo_path,omitempty"`
	Addressable bool   `json:"addressable"` // project+run(+repo_path) reach exactly this file
	Dashboard   bool   `json:"dashboard"`   // the dashboard shows (and records answers for) this copy
	Ambiguous   bool   `json:"ambiguous,omitempty"`
	Note        string `json:"note,omitempty"`

	path string // report.json; kept out of the payload
}

// warning is a list_reports problem; project is empty when it can't be
// attributed to one project.
type warning struct{ project, text string }

// catalog lists every stored report copy the dashboard would consider, plus
// project copies the dashboard hides because another copy claimed the same
// (project, run) first. Problems are human-readable and safe to show the
// local agent.
func (s *Server) catalog() ([]reportRow, []warning) {
	enabled := projects.NewManager(s.cfg.ScanRoots, s.cfg.Projects, s.cfg.ProjectMarkers, projects.StatePath()).Enabled()
	var rows []reportRow
	var problems []warning
	for _, copy := range store.ScanCopies(s.cfg, enabled) {
		e := copy.Entry
		r := rowOf(e)
		r.Dashboard = copy.Visible
		switch e.Source {
		case "central":
			r.Addressable = safePathComponent(e.Project) && safePathComponent(e.Run) &&
				e.Dir == filepath.Join(copy.Root, e.Project, e.Run)
			if !r.Addressable {
				r.Note = "unsupported location: tools can only address <central>/<project>/<run>/report.json"
			}
		case "project":
			r.RepoPath = filepath.Dir(copy.Root)
			r.Addressable = safePathComponent(e.Project) && safePathComponent(e.Run) &&
				e.Dir == filepath.Join(copy.Root, e.Run)
			if !r.Addressable {
				r.Note = "unsupported location: tools can only address <repo_path>/.harness/<run>/report.json"
			}
		default:
			r.Note = "saved visual; read-only"
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Created > rows[j].Created })

	groups := map[string][]int{}
	var order []string
	for i, r := range rows {
		k := r.Project + "\x00" + r.Run
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}
	for _, k := range order {
		idx := groups[k]
		if len(idx) < 2 {
			continue
		}
		var where []string
		for _, i := range idx {
			rows[i].Ambiguous = true
			where = append(where, describe(rows[i]))
			if !rows[i].Dashboard && rows[i].Note == "" {
				rows[i].Note = "hidden in the dashboard by another copy with the same project and run; the user cannot answer this copy there"
			}
		}
		r := rows[idx[0]]
		problems = append(problems, warning{r.Project, fmt.Sprintf("%s/%s is stored in %d places (%s). Pass the listed repo_path, or omit it for central, to choose one.",
			r.Project, r.Run, len(idx), strings.Join(where, "; "))})
	}
	return rows, problems
}

func rowOf(e store.Entry) reportRow {
	return reportRow{
		Project: e.Project, Run: e.Run, Title: e.Title, Kind: e.Kind,
		Status: e.Status, Created: e.Created, OpenAsks: e.OpenAsks,
		Archived: e.Archived, Source: e.Source, path: e.Path,
	}
}

func describe(r reportRow) string {
	if r.Source == "project" {
		return fmt.Sprintf("source project, repo_path %q", r.RepoPath)
	}
	return "source " + r.Source
}

// sameFile reports whether a and b name one file, tolerating spellings that
// differ only by symlinks (/tmp vs /private/tmp).
func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ai, bi)
}

// elsewhere lists the other stored copies of project/run, or of run under
// another project, so a miss or an ambiguous hit can say where to look.
func elsewhere(rows []reportRow, project, run, target string, allowOtherProjects bool) []string {
	var out []string
	for _, r := range rows {
		if r.Run != run || sameFile(r.path, target) {
			continue
		}
		if r.Project == project {
			out = append(out, fmt.Sprintf("%s/%s is also stored at %s", r.Project, r.Run, describe(r)))
		} else if allowOtherProjects {
			out = append(out, fmt.Sprintf("run %s also exists under project %q (%s)", r.Run, r.Project, describe(r)))
		}
	}
	return out
}

// openReport resolves the addressed run directory and confirms the report
// there is the one the caller named. It never creates anything, so a wrong
// address can't leave an empty run directory behind.
func (s *Server) openReport(project, run, repoPath string) (string, error) {
	dir, err := s.runDir(project, run, repoPath)
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, "report.json")
	err = checkStoredReport(target, project, run)
	if errors.Is(err, fs.ErrNotExist) {
		where := "central reports dir"
		if repoPath != "" {
			where = "repo_path " + filepath.Dir(filepath.Dir(dir))
		}
		msg := fmt.Sprintf("no report %s/%s in the %s", project, run, where)
		rows, _ := s.catalog()
		if hints := elsewhere(rows, project, run, target, true); len(hints) > 0 {
			msg += "\n  · " + strings.Join(hints, "\n  · ") + "\nUse list_reports and pass the listed repo_path (omit it for central)."
		}
		return "", errors.New(msg)
	}
	return dir, err
}

func checkStoredReport(target, project, run string) error {
	data, err := os.ReadFile(target)
	if err != nil {
		return fmt.Errorf("read %s: %w", target, err)
	}
	var id struct{ Project, ID string }
	if err := json.Unmarshal(data, &id); err != nil {
		return fmt.Errorf("parse %s: %w", target, err)
	}
	return checkIdentity(target, id.Project, id.ID, project, run)
}

func readReport(dir string) (*manifest.Report, error) {
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		return nil, err
	}
	return manifest.Parse(data)
}

func loadAnswers(dir, project, run string) (respond.File, error) {
	file, err := respond.Load(dir)
	if err != nil {
		return respond.File{}, fmt.Errorf("read answers: %w", err)
	}
	// A missing file is an empty response set. Saved answers need both
	// identity fields, even when the old manifest has been removed.
	if len(file.Responses) > 0 || file.Project != "" || file.Run != "" {
		if err := checkIdentity(filepath.Join(dir, respond.FileName), file.Project, file.Run, project, run); err != nil {
			return respond.File{}, err
		}
	}
	return file, nil
}

// checkIdentity refuses to act on a report whose own project/id differ from
// the ones the caller named — a repo_path for one project combined with
// another project's name, or a hand-copied run directory.
func checkIdentity(target, gotProject, gotRun, project, run string) error {
	if gotProject != project || gotRun != run {
		return fmt.Errorf("refusing: %s is project %q run %q, not %q/%q", target, gotProject, gotRun, project, run)
	}
	return nil
}

// identityGuard is the same check inside a jsonfile.Patch, under the file
// lock, so the identity can't change between the check and the write.
func identityGuard(target, project, run string, doc map[string]any) error {
	p, _ := doc["project"].(string)
	r, _ := doc["id"].(string)
	return checkIdentity(target, p, r, project, run)
}

// alsoNote returns a trailing note when project/run is stored elsewhere too,
// so an agent that omitted repo_path learns its call used the central copy.
func (s *Server) alsoNote(project, run, dir string) string {
	rows, _ := s.catalog()
	return copyNote(rows, project, run, dir)
}

func copyNote(rows []reportRow, project, run, dir string) string {
	same := elsewhere(rows, project, run, filepath.Join(dir, "report.json"), false)
	if len(same) == 0 {
		return ""
	}
	return "note: this used " + dir + "; " + strings.Join(same, "; ") + ". Pass repo_path (or omit it for central) to choose."
}

// visibility explains, after a publish, when the written file is not the
// copy list_reports and the dashboard will show.
func (s *Server) visibility(rep *manifest.Report, target string) string {
	rows, _ := s.catalog()
	var notes []string
	found := false
	for _, r := range rows {
		if !sameFile(r.path, target) {
			continue
		}
		found = true
		if !r.Dashboard {
			notes = append(notes, "note: the dashboard shows another copy of "+rep.Project+"/"+rep.ID+", so the user cannot answer this one there")
		}
	}
	if !found {
		notes = append(notes, "note: list_reports and the dashboard do not include this location. Publish without repo_path, or add the repository to scan_roots or projects (harness-deck register <repo>).")
	}
	notes = append(notes, copyNote(rows, rep.Project, rep.ID, filepath.Dir(target)))
	return strings.TrimSpace(strings.Join(notes, "\n"))
}
