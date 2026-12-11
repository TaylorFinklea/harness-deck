package server

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/status"
)

// staleAfter is how far a repository's last activity may run ahead of a status
// board's "As of" date before the board is flagged as stale.
const staleAfter = 7 * 24 * time.Hour

// commitTTL bounds how often a project's last repository activity is re-read.
const commitTTL = time.Minute

// statusView is a project's .docs/ai/STATUS.md as the projects view shows it.
// Board holds the valid parts; a non-empty Problems means the file broke the
// format, and Raw then carries its text so the view can show the source
// beside the problems instead of guessing.
type statusView struct {
	Board      status.Board     `json:"board"`
	Problems   []status.Problem `json:"problems"`
	Raw        string           `json:"raw,omitempty"`
	LastCommit string           `json:"last_commit,omitempty"` // YYYY-MM-DD, local time
	Stale      bool             `json:"stale"`
}

// maxStatusBytes bounds how much of a STATUS.md is read. A valid file is at
// most 60 short lines; anything near this size is not a status file.
const maxStatusBytes = 64 << 10

// maxStatusProblems bounds how many problems one file reports to the view.
const maxStatusProblems = 50

// statusCacheEntry is one parsed STATUS.md, memoized by mtime and size.
type statusCacheEntry struct {
	mod  time.Time
	size int64
	view statusView
}

// commitCacheEntry is a project's last commit time, memoized for commitTTL.
type commitCacheEntry struct {
	read time.Time
	at   time.Time // zero when unknown (not a repository, no commits, no git)
}

// projectStatus returns the project's status board, or nil when the project
// has no STATUS.md. now is passed in so tests control the activity cache.
func (s *Server) projectStatus(root string, now time.Time) *statusView {
	view, ok := s.parseStatus(root)
	if !ok {
		return nil
	}
	if at := s.lastCommit(root, now); !at.IsZero() {
		view.LastCommit = at.Local().Format(time.DateOnly)
		view.Stale = staleBoard(view.Board.AsOf, at)
	}
	return &view
}

// staleBoard reports whether the repository's last activity is more than
// staleAfter past the end of the board's "As of" day. An unparsable date is
// not stale: the format problem is already reported.
func staleBoard(asOf string, lastActivity time.Time) bool {
	day, err := time.ParseInLocation(time.DateOnly, asOf, time.Local)
	if err != nil {
		return false
	}
	return lastActivity.After(day.Add(24*time.Hour + staleAfter))
}

// statusRelPath is STATUS.md relative to a project root, for os.Root.
var statusRelPath = filepath.Join(".docs", "ai", status.FileName)

// parseStatus reads and parses a project's STATUS.md, reusing the cached
// parse while the file's mtime and size are unchanged. ok is false when the
// file is absent, unreadable, or not a plain file inside the project (see
// openProjectFile). The read is bounded, so a file that grows after it is
// opened still cannot be read whole.
func (s *Server) parseStatus(root string) (statusView, bool) {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	f, fi, ok := openProjectFile(root, statusRelPath)
	if !ok {
		return statusView{}, false
	}
	defer f.Close()
	path := status.Path(root)
	if c, ok := s.statusCache[path]; ok && c.mod.Equal(fi.ModTime()) && c.size == fi.Size() {
		return c.view, true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStatusBytes+1))
	if err != nil {
		return statusView{}, false
	}
	var view statusView
	if len(data) > maxStatusBytes {
		view = statusView{
			Board:    status.Board{Lanes: []status.Lane{}, NeedsYou: []string{}, Delivered: []status.Delivery{}, NotVerified: []string{}},
			Problems: []status.Problem{{Line: 1, Message: "file is too large to be a status file, keep it within 60 lines"}},
		}
	} else {
		board, problems := status.Parse(data)
		view = statusView{Board: board, Problems: problems}
		if len(view.Problems) > maxStatusProblems {
			view.Problems = view.Problems[:maxStatusProblems]
		}
		if view.Problems == nil {
			view.Problems = []status.Problem{}
		} else {
			view.Raw = string(data)
		}
	}
	s.statusCache[path] = statusCacheEntry{mod: fi.ModTime(), size: fi.Size(), view: view}
	return view, true
}

// openProjectFile opens rel inside the project root for reading and returns
// the open file with its descriptor's FileInfo. ok is false unless it is a
// plain, singly linked file that lies inside the project.
//
// The open goes through os.Root, which refuses any path component leading
// outside the project (a linked file or a linked .docs directory), and the
// checks run on the open descriptor, so swapping the path between the check
// and the read gains nothing. A file with a second hard link may be some
// other file on the same volume under a borrowed name, so it is refused too.
// This server has no login: it must never echo a file from outside a project.
func openProjectFile(root, rel string) (*os.File, os.FileInfo, bool) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, false
	}
	defer dir.Close()
	// Non-blocking, so a FIFO planted under one of these names cannot hang
	// the open (and with it every request waiting on docMu); it is rejected
	// below as not a regular file. Reads of a regular file are unaffected.
	f, err := dir.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, false
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, nil, false
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		f.Close()
		return nil, nil, false
	}
	return f, fi, true
}

// pruneStatusCache drops cached boards and commit times for projects that are
// no longer shown.
func (s *Server) pruneStatusCache(activeRoots map[string]bool) {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	activePaths := make(map[string]bool, len(activeRoots))
	for root := range activeRoots {
		activePaths[status.Path(root)] = true
	}
	for path := range s.statusCache {
		if !activePaths[path] {
			delete(s.statusCache, path)
		}
	}
	for root := range s.commitCache {
		if !activeRoots[root] {
			delete(s.commitCache, root)
		}
	}
}

// lastCommit returns when the project's repository last moved (see
// repoActivity), or the zero time when unknown. Results are cached for
// commitTTL.
func (s *Server) lastCommit(root string, now time.Time) time.Time {
	s.docMu.Lock()
	if c, ok := s.commitCache[root]; ok && now.Sub(c.read) < commitTTL {
		s.docMu.Unlock()
		return c.at
	}
	s.docMu.Unlock()

	at := s.readCommitTime(root)

	s.docMu.Lock()
	s.commitCache[root] = commitCacheEntry{read: now, at: at}
	s.docMu.Unlock()
	return at
}

// repoActivity returns when the project's repository last moved: the
// modification time of .git/logs/HEAD, which git appends to on every commit,
// checkout, merge and reset. It returns the zero time when root is not itself
// a repository with a reflog (a plain directory, a linked worktree, or a
// directory inside some other repository).
//
// This deliberately does not run git. A project directory's .git/config can
// name programs that git would start (a signature verifier, a transport for
// a partial clone's lazy fetch), and this server answers requests with no
// login. Reading one file's timestamp cannot execute anything.
func repoActivity(root string) time.Time {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return time.Time{}
	}
	defer dir.Close()
	fi, err := dir.Lstat(filepath.Join(".git", "logs", "HEAD"))
	if err != nil || !fi.Mode().IsRegular() {
		return time.Time{}
	}
	return fi.ModTime()
}
