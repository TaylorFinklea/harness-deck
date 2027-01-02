package server

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/render"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

// historyCap bounds the per-project run timeline in /api/projects by default;
// the full set is available with ?all=1. Capping keeps a project with a deep
// history from loading every responses.json on every poll.
const historyCap = 50

// historyRun is one run as the project-history timeline shows it: the entry
// fields the inbox already exposes, plus the responses recorded against it
// so the retrospective view doesn't need a second round-trip per run.
type historyRun struct {
	Run       string          `json:"run"`
	Title     string          `json:"title"`
	Kind      string          `json:"kind,omitempty"`
	Status    string          `json:"status"`
	Created   string          `json:"created"`
	OpenAsks  int             `json:"open_asks"`
	Archived  bool            `json:"archived,omitempty"`
	Harness   string          `json:"harness,omitempty"`
	Responses []historyAnswer `json:"responses"`
}

// historyAnswer is one answer without the words that it was given to. Standing is set if it
// does not count for what the report asks now.
type historyAnswer struct {
	respond.Response
	Standing respond.Standing `json:"standing,omitempty"`
}

// projectView is one tracked project as the dashboard shows it: its status
// board (STATUS.md), its rendered .docs/ai docs, plus any reports it published with kind "roadmap" (the plan)
// and the full timeline of every run for the project (the history).
type projectView struct {
	Snapshots        *roadmapSnapshots `json:"snapshots,omitempty"`
	Offline          *offlineHistory   `json:"offline,omitempty"`
	Project          string            `json:"project"`
	Status           *statusView       `json:"status,omitempty"`   // parsed STATUS.md, nil when absent
	CurrentStateHTML string            `json:"current_state_html"` // rendered current-state.md
	HasState         bool              `json:"has_state"`
	RoadmapHTML      string            `json:"roadmap_html"` // rendered roadmap.md
	HasRoadmap       bool              `json:"has_roadmap"`
	Reports          []store.Entry     `json:"reports"`       // reports of kind "roadmap"
	History          []historyRun      `json:"history"`       // runs, newest first (capped unless ?all=1)
	HistoryTotal     int               `json:"history_total"` // total runs before the cap
}

type offlineHistory struct {
	History []historyRun `json:"history"`
	Total   int          `json:"history_total"`
}

// Filter before capping so visuals never displace ordinary cached history.
func ordinaryHistory(entries []store.Entry, limit int) *offlineHistory {
	var ordinary []store.Entry
	for i, e := range entries {
		if e.ArchifyRoot != "" {
			if ordinary == nil {
				ordinary = make([]store.Entry, i, len(entries))
				copy(ordinary, entries[:i])
			}
		} else if ordinary != nil {
			ordinary = append(ordinary, e)
		}
	}
	if ordinary == nil {
		return nil
	}
	runs, total := buildHistory(ordinary, limit)
	return &offlineHistory{runs, total}
}

// maxDocBytes bounds how much of a project markdown file is read and rendered.
const maxDocBytes = 1 << 20

// docCacheEntry is one rendered project markdown file, memoized by mtime and
// size.
type docCacheEntry struct {
	mod  time.Time
	size int64
	html string
}

// renderDoc returns the rendered HTML of a .docs/ai markdown file in the
// project at root, reusing the cached render while the file's mtime and size
// are unchanged. ok is false when the file is absent, unreadable, or not a
// plain file inside the project (see openProjectFile). The key is the file's
// path, which pruneDocCache matches against the paths shown.
func (s *Server) renderDoc(root, name string) (string, bool) {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	f, fi, ok := openProjectFile(root, filepath.Join(".docs", "ai", name))
	if !ok {
		return "", false
	}
	defer f.Close()
	path := filepath.Join(root, ".docs", "ai", name)
	if c, ok := s.docCache[path]; ok && c.mod.Equal(fi.ModTime()) && c.size == fi.Size() {
		return c.html, true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxDocBytes))
	if err != nil {
		return "", false
	}
	html := string(render.Markdown(string(data)))
	s.docCache[path] = docCacheEntry{mod: fi.ModTime(), size: fi.Size(), html: html}
	return html, true
}

// pruneDocCache drops cached renders whose path is not in the active set, so a
// hidden or removed project's docs don't linger in the cache forever.
func (s *Server) pruneDocCache(active map[string]bool) {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	for path := range s.docCache {
		if !active[path] {
			delete(s.docCache, path)
		}
	}
}

// handleProjects renders the projects view: for every enabled project its
// current-state.md and roadmap.md, plus reports of kind "roadmap". It also
// returns the full discovered list so the settings panel can show toggles.
func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	limit := historyCap
	if r.URL.Query().Get("all") == "1" {
		limit = 0 // 0 = no cap
	}
	// Group reports by project. Two slices per project:
	//   - roadmapReports: kind="roadmap", non-archived — the "plan" panel.
	//   - allReports: every entry (any kind, including archived) — the
	//     retrospective history timeline.
	// Both walk the same store.Entries() snapshot so they stay consistent.
	roadmapReports := map[string][]store.Entry{}
	allReports := map[string][]store.Entry{}
	for _, e := range s.store.Entries() {
		allReports[e.Project] = append(allReports[e.Project], e)
		if e.Kind == "roadmap" && !e.Archived {
			roadmapReports[e.Project] = append(roadmapReports[e.Project], e)
		}
	}

	discovered := s.projects.Discovered()
	known := map[string]bool{}       // every discovered name, hidden or not
	activeDocs := map[string]bool{}  // doc paths rendered this request (for cache pruning)
	activeRoots := map[string]bool{} // project roots shown this request (for status cache pruning)
	now := time.Now()
	views := []projectView{}
	for _, p := range discovered {
		known[p.Name] = true
		if !p.Enabled {
			continue
		}
		hist, total := buildHistory(allReports[p.Name], limit)
		pv := projectView{
			Offline:      ordinaryHistory(allReports[p.Name], limit),
			Project:      p.Name,
			Reports:      roadmapReports[p.Name],
			History:      hist,
			HistoryTotal: total,
		}
		activeRoots[p.Path] = true
		pv.Status = s.projectStatus(p.Path, now)
		pv.Snapshots = snapshotsFor(p.Path, pv.Status, allReports[p.Name])
		aiDir := filepath.Join(p.Path, ".docs", "ai")
		csPath := filepath.Join(aiDir, "current-state.md")
		rmPath := filepath.Join(aiDir, "roadmap.md")
		activeDocs[csPath] = true
		activeDocs[rmPath] = true
		if html, ok := s.renderDoc(p.Path, "current-state.md"); ok {
			pv.HasState = true
			pv.CurrentStateHTML = html
		}
		if html, ok := s.renderDoc(p.Path, "roadmap.md"); ok {
			pv.HasRoadmap = true
			pv.RoadmapHTML = html
		}
		views = append(views, pv)
	}
	s.pruneDocCache(activeDocs)
	s.pruneStatusCache(activeRoots)
	// Projects seen only through reports (e.g. a central-dir report whose
	// project has no discovered root) still get an entry — but a discovered
	// project the user hid stays hidden. The history needs the full report
	// set (not just roadmap-kind), so we key the orphan loop on allReports.
	for name, reports := range allReports {
		if known[name] {
			continue
		}
		hist, total := buildHistory(reports, limit)
		views = append(views, projectView{
			Offline:      ordinaryHistory(reports, limit),
			Project:      name,
			Reports:      roadmapReports[name],
			History:      hist,
			HistoryTotal: total,
		})
	}

	// Older workers cannot sanitize roadmap links. They must skip this index.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"projects":   views,
		"discovered": discovered,
	})
}

// buildHistory turns a project's entry list into the retrospective timeline:
// runs newest-first, with each run's responses.json inlined. It sorts first,
// then applies limit (0 = no cap), then loads responses only for the kept runs
// — so a deep history doesn't read every responses.json on every poll. It
// returns the kept runs plus the total before capping (for "N of M" display).
func buildHistory(entries []store.Entry, limit int) (runs []historyRun, total int) {
	sorted := append([]store.Entry(nil), entries...)
	// store.Entries() is already sorted by Created desc, but the per-project
	// slices were built in that traversal order; re-sort to be defensive.
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Created > sorted[j].Created })
	total = len(sorted)
	if limit > 0 && len(sorted) > limit {
		sorted = sorted[:limit]
	}
	runs = make([]historyRun, 0, len(sorted))
	for _, e := range sorted {
		var resps []historyAnswer
		if e.ArchifyRoot == "" {
			if file, err := respond.LoadFor(e.Dir, e.Project, e.Run); err == nil {
				resps = make([]historyAnswer, 0, len(file.Responses))
				for id, r := range file.Responses {
					r.Asked = nil
					for i := range r.Prior {
						r.Prior[i].Asked = nil
					}
					resps = append(resps, historyAnswer{r, e.Standing[id]})
				}
				// Sort responses newest first so the most recent answer is
				// the first one the user sees under a run.
				sort.SliceStable(resps, func(i, j int) bool { return resps[i].At > resps[j].At })
			}
		}
		runs = append(runs, historyRun{
			Run:       e.Run,
			Title:     e.Title,
			Kind:      e.Kind,
			Status:    e.Status,
			Created:   e.Created,
			OpenAsks:  e.OpenAsks,
			Archived:  e.Archived,
			Harness:   e.Harness,
			Responses: resps,
		})
	}
	return runs, total
}

// projectToggleRequest is the POST body for hiding or showing a project.
type projectToggleRequest struct {
	Name string `json:"name"`
}

// projectReorderRequest is the POST body for setting the display order.
type projectReorderRequest struct {
	Order []string `json:"order"`
}

// handleProjectReorder records the user's preferred project order and
// refreshes the dashboard so every project listing follows it.
func (s *Server) handleProjectReorder(w http.ResponseWriter, r *http.Request) {
	var req projectReorderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.projects.Reorder(req.Order); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.ScanProjects(s.projects.Enabled())
	s.hub.broadcast("reports")

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// handleProjectToggle flips a project's visibility, re-indexes reports for the
// new enabled set, and refreshes the dashboard.
func (s *Server) handleProjectToggle(w http.ResponseWriter, r *http.Request) {
	var req projectToggleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		http.Error(w, "missing project name", http.StatusBadRequest)
		return
	}
	if err := s.projects.Toggle(req.Name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.ScanProjects(s.projects.Enabled())
	s.hub.broadcast("reports")

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// Select from all managed visuals before the ordinary history cap. The first
// matching version wins even if a later snapshot describes a different board.
type roadmapSnapshots struct {
	State    string            `json:"state"`
	Versions []snapshotVersion `json:"versions"`
}
type snapshotVersion struct {
	Run     string `json:"run"`
	Created string `json:"created"`
}

func snapshotsFor(root string, board *statusView, entries []store.Entry) *roadmapSnapshots {
	out := &roadmapSnapshots{State: "unknown", Versions: []snapshotVersion{}}
	if board != nil && board.fingerprint != "" {
		out.State = "edited"
	}
	for _, e := range store.RoadmapEntries(entries, root) {
		out.Versions = append(out.Versions, snapshotVersion{e.Run, e.Created})
		if out.State == "edited" && board.fingerprint == e.BoardHash {
			out.State = "match"
			i := len(out.Versions) - 1
			match := out.Versions[i]
			copy(out.Versions[1:], out.Versions[:i])
			out.Versions[0] = match
		}
	}
	if len(out.Versions) == 0 {
		if out.State == "unknown" {
			return nil
		}
		out.State = "missing"
	}
	return out
}
