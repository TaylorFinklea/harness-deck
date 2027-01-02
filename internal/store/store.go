// Package store discovers report manifests on disk and keeps an in-memory
// index of them. Reports are found in two places: the central reports
// directory and the .harness/ directory of each project root Scan is given.
package store

import (
	"cmp"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/archify"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/projects"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

// Entry is the indexed summary of one report. The full manifest is loaded
// on demand via Get.
type Entry struct {
	BoardHash   string    `json:"-"`
	ArchifyRoot string    `json:"-"`
	Project     string    `json:"project"`
	Run         string    `json:"run"`
	Harness     string    `json:"harness"`
	Agent       string    `json:"agent"`
	Title       string    `json:"title"`
	Kind        string    `json:"kind"`
	Scope       string    `json:"scope,omitempty"`
	Status      string    `json:"status"`
	Created     string    `json:"created"`
	Verdict     string    `json:"verdict"`
	Tags        []string  `json:"tags,omitempty"`
	Source      string    `json:"source"` // "central" or "project"
	Blocks      int       `json:"blocks"`
	OpenAsks    int       `json:"open_asks"`
	Archived    bool      `json:"archived"` // soft-deleted; hidden from default views
	Dir         string    `json:"-"`        // run directory
	Path        string    `json:"-"`        // report.json path
	ModTime     time.Time `json:"-"`        // report.json modification time
	RespModTime time.Time `json:"-"`        // responses.json modification time, zero if absent
	// A partial decode can leave OpenAsks at zero even when the answers are unreadable.
	AnswersUnreadable bool `json:"-"`
	// Standing has the answers that do not count for what the report asks now, by question.
	Standing map[string]respond.Standing `json:"-"`
	// SearchText is the precomputed BlockText body for full-text search;
	// kept out of the API payload and held in memory as a deliberate cache.
	SearchText string `json:"-"`
	// Live carries in-flight telemetry from the manifest's optional
	// `live` field. The index keeps it shallow so inbox-rendering decisions
	// (pulse vs. static, "X in flight" counts) don't need to re-read the
	// full manifest. nil means the report has no live block.
	Live *manifest.LiveStatus `json:"live,omitempty"`
}

// Sig returns a stable per-entry fingerprint. Changes whenever the
// report.json or its sibling responses.json is rewritten — which is the
// trigger for the report page's live-reload behavior.
func (e Entry) Sig() string {
	return fmt.Sprintf("%d-%d-%t", e.ModTime.UnixNano(), e.RespModTime.UnixNano(), e.Archived)
}

// Store holds the discovered report index. It is safe for concurrent use.
type Store struct {
	cfg     config.Config
	scanMu  sync.Mutex // serializes Scan so walk+commit is atomic across callers
	mu      sync.RWMutex
	entries []Entry
	errs    []string // paths that failed to parse, with the reason
	sig     string   // fingerprint of the indexed files; changes when they do
	// cache carries the previous scan's parsed entries keyed by report.json
	// path, so an unchanged report is reused instead of re-read+re-parsed.
	// Touched only inside Scan (under scanMu), never by readers.
	cache map[string]cachedEntry
}

// cachedEntry is one report's parsed result, kept across scans so the next
// scan can skip the read+parse when the file is unchanged. warn is retained so
// a persistent soft problem (e.g. a corrupt responses.json) keeps surfacing in
// Errors() on cache-hit scans, exactly as it would on a full re-parse.
type cachedEntry struct {
	entry Entry
	warn  string
}

// New returns an empty Store; call Scan to populate it.
func New(cfg config.Config) *Store { return &Store{cfg: cfg} }

// Scan rebuilds the index from disk: the central directory plus the
// .harness/ directory of each project root it is given. The caller decides
// which projects count — typically the enabled set from the projects
// package.
func (s *Store) Scan(projectRoots []string) {
	scoped := make([]projects.Project, 0, len(projectRoots))
	for _, root := range projectRoots {
		scoped = append(scoped, projects.Project{Path: root, Name: filepath.Base(root), Enabled: true})
	}
	s.ScanProjects(scoped)
}

// ScanProjects indexes saved visuals only for their enabled project, including
// projects whose names needed disambiguation. Scanning never imports files.
func (s *Store) ScanProjects(enabled []projects.Project) {
	s.scanProjects(enabled, nil)
}

// ReportCopy includes the scan root and whether this copy won the dashboard's
// collision check. Only local callers need this provenance, never HTTP clients.
type ReportCopy struct {
	Entry   Entry
	Root    string
	Visible bool
}

// ScanCopies gives a local publisher the same discovery and collision rules
// as the dashboard, including reports hidden by another copy, in a single walk.
func ScanCopies(cfg config.Config, enabled []projects.Project) []ReportCopy {
	var copies []ReportCopy
	New(cfg).scanProjects(enabled, &copies)
	return copies
}

func (s *Store) scanProjects(enabled []projects.Project, copies *[]ReportCopy) {
	// Serialize scans so a slower/partial walk can never commit over a
	// complete one (the walk runs unlocked; only the commit takes s.mu).
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	old := s.cache // previous scan's parsed entries; nil on the first scan
	var entries []Entry
	var errs []string
	newCache := make(map[string]cachedEntry)
	seen := map[string]string{} // project\x00run -> first-seen Path; central wins ties (scanned first)

	// register applies the collision check, indexes the entry, surfaces its
	// soft warning, and carries it into the next scan's cache. Shared by the
	// cache-hit and freshly-parsed paths.
	register := func(e Entry, warn, root string) {
		if warn != "" {
			// Soft problem (e.g. corrupt responses.json): the report stays
			// indexed, but the issue is visible instead of silently flipping
			// answered asks back to open.
			errs = append(errs, warn)
		}
		key := e.Project + "\x00" + e.Run
		first, duplicate := seen[key]
		if copies != nil && first != e.Path {
			*copies = append(*copies, ReportCopy{Entry: e, Root: root, Visible: !duplicate})
		}
		if duplicate {
			if first != e.Path {
				// Two reports claim the same (project,run) from different
				// files. The first wins; surface the collision instead of
				// silently shadowing.
				errs = append(errs, fmt.Sprintf("%s: duplicate (project,run) %s/%s already indexed from %s", e.Path, e.Project, e.Run, first))
			}
			return
		}
		seen[key] = e.Path
		entries = append(entries, e)
		newCache[e.Path] = cachedEntry{entry: e, warn: warn}
	}

	managed := filepath.Clean(config.Expand(s.cfg.CentralDir)) + ".archify"
	managedInfo, _ := os.Stat(managed)
	collect := func(root, source string) {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable dir/file — skip quietly
			}
			if d.IsDir() {
				// A custom central directory can sit inside a project scan root.
				if filepath.Clean(path) == managed {
					return fs.SkipDir
				}
				if managedInfo != nil && d.Name() == filepath.Base(managed) {
					if fi, err := d.Info(); err == nil && os.SameFile(fi, managedInfo) {
						return fs.SkipDir
					}
				}
				if n := d.Name(); n == ".git" || n == "node_modules" {
					return fs.SkipDir
				}
				return nil
			}
			if d.Name() != "report.json" {
				return nil
			}
			// Reuse the previous scan's parse when neither report.json nor its
			// responses.json sibling has changed. This keys on the same
			// (path, mtime, respMtime) tuple Signature() already trusts for
			// change detection, so it adds no staleness beyond what the
			// watcher accepts — it just skips the read+parse+respond.Load.
			modTime := dirEntryModTime(d)
			respMod := respModTime(filepath.Dir(path))
			if c, ok := old[path]; ok && c.entry.ModTime.Equal(modTime) && c.entry.RespModTime.Equal(respMod) {
				register(c.entry, c.warn, root)
				return nil
			}
			e, warn, perr := loadEntry(path, source)
			if perr != nil {
				errs = append(errs, path+": "+perr.Error())
				return nil
			}
			register(e, warn, root)
			return nil
		})
	}

	// The separator at the end opens the folder that a link stands for, and keeps the paths as configured.
	collect(config.Expand(s.cfg.CentralDir)+string(filepath.Separator), "central")
	for _, p := range enabled {
		if !p.Enabled {
			continue
		}
		collect(filepath.Join(config.Expand(p.Path), ".harness"), "project")
		dir := archify.ProjectDir(config.Expand(s.cfg.CentralDir), p.Path)
		tree, err := archify.OpenProject(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, err.Error())
			}
			continue
		}
		dirs, err := fs.ReadDir(tree.FS(), ".")
		if err != nil {
			tree.Close()
			errs = append(errs, err.Error())
			continue
		}
		for _, d := range dirs {
			if !d.IsDir() || !validDigest(d.Name()) {
				continue
			}
			path := filepath.Join(dir, d.Name(), "report.json")
			fi, err := archify.ManifestInfo(tree, d.Name())
			if err != nil {
				continue
			}
			cached, ok := old[path]
			e := cached.entry
			if !ok || !fi.ModTime().Equal(e.ModTime) || e.ArchifyRoot != p.Path {
				e, _, err = loadEntry(path, "archify")
				if err != nil {
					errs = append(errs, err.Error())
					continue
				}
			}
			if e.Run != "archify-"+d.Name() || e.Kind != "archify" || e.OpenAsks != 0 {
				continue
			}
			e.ArchifyRoot = p.Path
			e.Project = p.Name
			e.ModTime = fi.ModTime()
			register(e, "", dir)
		}
		tree.Close()
	}
	// Newest first. RFC3339 timestamps sort correctly as strings.
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Created > entries[j].Created })

	s.mu.Lock()
	s.entries, s.errs, s.sig = entries, errs, signature(entries)
	s.mu.Unlock()
	s.cache = newCache
}

// Signature is a fingerprint of the indexed report files. It changes whenever
// a report is added, removed, or modified — the live-update watcher polls it.
func (s *Store) Signature() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sig
}

// signature hashes each report's path, modification time, and the mtime
// of its responses.json sibling. Including responses.json means the
// watcher fires on cross-device answers, which the live-reload behavior
// on the report page relies on.
func signature(entries []Entry) string {
	h := fnv.New64a()
	for _, e := range entries {
		fmt.Fprintf(h, "%s|%d|%d|%t\n", e.Path, e.ModTime.UnixNano(), e.RespModTime.UnixNano(), e.Archived)
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

// Entries returns a snapshot of the indexed reports, newest first.
func (s *Store) Entries() []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Entry(nil), s.entries...)
}

// Errors returns the list of report files that failed to parse during the
// last scan.
func (s *Store) Errors() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.errs...)
}

func validDigest(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }

// Get loads and parses the full manifest for one indexed report.
func (s *Store) Get(project, run string) (*manifest.Report, Entry, error) {
	s.mu.RLock()
	var found *Entry
	for i := range s.entries {
		if s.entries[i].Project == project && s.entries[i].Run == run {
			e := s.entries[i]
			found = &e
			break
		}
	}
	s.mu.RUnlock()
	if found == nil {
		return nil, Entry{}, fmt.Errorf("no report %s/%s", project, run)
	}
	data, err := readManifest(found.Path, found.Source)
	if err != nil {
		return nil, *found, err
	}
	rep, err := manifest.Parse(data)
	if err == nil && found.ArchifyRoot != "" {
		if err := archify.CheckReport(rep, run); err != nil {
			return nil, *found, err
		}
		rep.Project = found.Project
	}
	if err == nil {
		if p, r := names(rep, found.Dir); p != project || r != run {
			return nil, *found, ErrReplaced
		}
	}
	return rep, *found, err
}

// ErrReplaced says that the folder of a listed report holds another one by now. The next scan
// lists that.
var ErrReplaced = errors.New("another report took its place")

// names is how Deck lists a report, also if it does not name itself.
func names(rep *manifest.Report, dir string) (project, run string) {
	return cmp.Or(rep.Project, "(unknown)"), cmp.Or(rep.ID, filepath.Base(dir))
}

func readManifest(path, source string) ([]byte, error) {
	if source == "archify" {
		return archify.ReadSnapshot(filepath.Dir(path), "report.json")
	}
	return os.ReadFile(path)
}

// loadEntry reads one report.json into an index Entry. The warn return
// carries soft problems that should surface in scan errors without
// dropping the report from the index.
func loadEntry(path, source string) (Entry, string, error) {
	data, err := readManifest(path, source)
	if err != nil {
		return Entry{}, "", err
	}
	rep, err := manifest.Parse(data)
	if err != nil {
		return Entry{}, "", err
	}
	e := Entry{
		Project: rep.Project, Run: rep.ID, Harness: rep.Harness, Agent: rep.Agent,
		Title: rep.Title, Kind: rep.Kind, Scope: rep.Scope, Status: rep.Status, Created: rep.Created,
		Verdict: rep.Verdict, Source: source, Blocks: len(rep.Blocks),
		Tags: rep.Tags, Archived: rep.Archived, Live: rep.Live,
		Dir: filepath.Dir(path), Path: path,
		SearchText: manifest.BlockText(rep),
	}
	if source == "archify" {
		if err := archify.CheckReport(rep, e.Run); err != nil {
			return Entry{}, "", err
		}
		for _, kv := range rep.Meta {
			if kv.Key == archify.BoardKey && validDigest(kv.Value) {
				e.BoardHash = kv.Value
			}
		}
		return e, "", nil
	}
	if fi, statErr := os.Stat(path); statErr == nil {
		e.ModTime = fi.ModTime()
	}
	e.RespModTime = respModTime(e.Dir)
	// OpenAsks is the count of interactive blocks that are open by
	// respond's rule — the "needs you" signal for the inbox. A corrupt
	// responses.json can't tell us what was answered, so every ask of a report
	// that still waits counts as open — but the problem is reported, not swallowed.
	e.Project, e.Run = names(rep, e.Dir)
	warn := ""
	answers, aerr := respond.LoadFor(e.Dir, e.Project, e.Run)
	if aerr != nil {
		e.AnswersUnreadable = true
		warn = filepath.Join(e.Dir, respond.FileName) + ": " + aerr.Error()
	}
	if answers.Other {
		warn = filepath.Join(e.Dir, respond.FileName) + ": these are the answers to another report, so they do not count for this one"
	}
	for _, b := range rep.Blocks {
		if !manifest.InteractiveTypes[b.Type] {
			continue
		}
		if _, standing, found := answers.For(rep, b); found && standing != respond.Counts {
			if e.Standing == nil {
				e.Standing = map[string]respond.Standing{}
			}
			e.Standing[manifest.InteractiveID(b)] = standing
		}
		if answers.Open(rep, b) {
			e.OpenAsks++
		}
	}
	// A draft report is "not ready for the user yet" (the status lifecycle in
	// docs/PUBLISHING.md), so its asks must not surface as open asks or fire a
	// push — a freshly scaffolded `new --template decision` shouldn't notify
	// for placeholder content. The asks still render and stay answerable on the
	// report page; they just don't count until the author flips status off
	// draft. (Push and the inbox/projects/MCP counters all key off OpenAsks.)
	if e.Status == "draft" {
		e.OpenAsks = 0
	}
	return e, warn, nil
}

// dirEntryModTime returns the modification time from a walk entry without an
// extra os.Stat where the platform already has it. Zero on error, which simply
// forces a cache miss (a full re-parse).
func dirEntryModTime(d fs.DirEntry) time.Time {
	if info, err := d.Info(); err == nil {
		return info.ModTime()
	}
	return time.Time{}
}

// respModTime returns the mtime of a run directory's responses.json, or the
// zero time if it is absent (matching how loadEntry records "no answers yet").
func respModTime(dir string) time.Time {
	if fi, err := os.Lstat(filepath.Join(dir, "responses.json")); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// RoadmapEntries returns visible snapshots newest first without reordering
// the shared index. Finalize receipts may differ in UTC offset and precision.
func RoadmapEntries(entries []Entry, root string) []Entry {
	var versions []Entry
	for _, e := range entries {
		if e.ArchifyRoot == root && e.BoardHash != "" && !e.Archived {
			versions = append(versions, e)
		}
	}
	sort.Slice(versions, func(i, j int) bool {
		a, b := versions[i], versions[j]
		at, _ := time.Parse(time.RFC3339, a.Created)
		bt, _ := time.Parse(time.RFC3339, b.Created)
		if at.Equal(bt) {
			return a.Run > b.Run
		}
		return at.After(bt)
	})
	return versions
}
