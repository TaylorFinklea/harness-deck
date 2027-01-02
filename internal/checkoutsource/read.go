package checkoutsource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
)

// State says what happened to one input. Thread names each one, because an
// input that was not read is never evidence that nothing happened.
type State string

const (
	Read        State = "read"
	Absent      State = "absent"
	Invalid     State = "invalid"
	Unreadable  State = "unreadable"
	Unsupported State = "unsupported"
	Refused     State = "refused"
	Elsewhere   State = "elsewhere" // it was read, and is about another project
	Truncated   State = "truncated"
	Ambiguous   State = "ambiguous"
)

// Read limits. An input past its limit is reported as truncated.
const (
	maxTotalBytes    = 128 << 20
	maxReportBytes   = 1 << 20
	maxAnswerBytes   = 2 << 20 // answers keep the questions they were given to
	maxLogBytes      = 1 << 20
	maxLogLine       = 4 << 10
	maxDirEntries    = 5000  // one folder
	maxEntries       = 50000 // every folder together
	maxItems         = 5000  // every report and question together
	maxReportDepth   = 4
	maxBranchDepth   = 8
	maxBranchLogs    = 400
	maxWorktrees     = 100
	maxLogEntries    = 5000 // per project, inside the interval
	maxReportsPerDir = 200
	maxQuestions     = 50 // per report
	maxCleanBytes    = 8 << 10
	maxDrift         = 5
)

// reader reads explicit inputs under one shared budget of bytes, folder
// entries, items and time, so many tiny inputs cost no more than a few large
// ones. It never
// follows a link below an input root, and never reads a file that has a second
// name, because that could be some other file under a borrowed one.
type reader struct {
	opened  func(string)
	exclude []os.FileInfo // Deck's own folder, even under a different spelling
	ctx     context.Context
	left    int64
	entries int
	items   int
}

func (r *reader) expired() bool { return r.ctx.Err() != nil }

// take reserves one item. It is false when the run is out of items or time,
// and the caller must then report what it did not reach.
func (r *reader) take() bool {
	if r.expired() || r.items <= 0 {
		return false
	}
	r.items--
	return true
}

func plain(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return fi.Mode().IsRegular() && ok && st.Nlink == 1
}

func failure(err error) State {
	if errors.Is(err, fs.ErrNotExist) {
		return Absent
	}
	return Unreadable
}

// OpenDir pins a directory the caller named and returns its real path. Links in
// the named path itself are the caller's choice, so they are resolved once,
// here and nowhere else. The path must not be cleaned first: that turns
// "link/../app" into a sibling of the link, not of the folder it leads to.
func OpenDir(path string) (*os.Root, string, error) {
	want, err := os.Stat(path) // the directory the system itself finds
	if err != nil {
		return nil, "", err
	}
	if !want.IsDir() { // opening a FIFO would block
		return nil, "", errors.New("not a directory")
	}
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return nil, "", err
		}
		path = wd + string(filepath.Separator) + path // Join would clean it
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, "", err
	}
	if got, err := root.Stat("."); err != nil || !os.SameFile(want, got) {
		root.Close()
		return nil, "", errors.New("the path does not lead to one fixed directory")
	}
	return root, resolved, nil
}

// dir opens a directory below root one component at a time. os.Root alone
// would follow a link that stays inside the root, so each component must be a
// real directory and must still be the same one after the open.
func (r *reader) dir(root *os.Root, parts ...string) (*os.Root, State) {
	cur := root
	for _, name := range parts {
		next, st := r.openChild(cur, name)
		if cur != root {
			cur.Close()
		}
		if st != Read {
			return nil, st
		}
		cur = next
	}
	return cur, Read
}

// A separate report folder is outside the checkout's scope.
const skipped State = "skipped"

func (r *reader) excluded(info os.FileInfo) bool {
	return slices.ContainsFunc(r.exclude, func(dir os.FileInfo) bool { return os.SameFile(info, dir) })
}

func (r *reader) openChild(parent *os.Root, name string) (*os.Root, State) {
	want, err := parent.Lstat(name)
	if err != nil {
		return nil, failure(err)
	}
	if r.excluded(want) {
		return nil, skipped
	}
	if !want.IsDir() {
		return nil, Refused
	}
	next, err := parent.OpenRoot(name)
	if err != nil {
		return nil, failure(err)
	}
	if got, err := next.Stat("."); err != nil || !os.SameFile(want, got) {
		next.Close()
		return nil, Refused
	}
	return next, Read
}

// list returns at most limit names in a stable order. What it returns with
// Truncated is a part of the folder, never the whole.
func (r *reader) list(dir *os.Root, limit int) ([]fs.DirEntry, State) {
	r.entries-- // an empty folder is work too
	if limit = min(limit, r.entries); r.expired() || limit <= 0 {
		return nil, Truncated
	}
	f, err := dir.Open(".")
	if err != nil {
		return nil, failure(err)
	}
	defer f.Close()
	var entries []fs.DirEntry
	st := Read
	for st == Read {
		batch, err := f.ReadDir(min(256, limit+1-len(entries)))
		entries = append(entries, batch...)
		if errors.Is(err, io.EOF) {
			break
		}
		switch {
		case err != nil:
			return nil, Unreadable
		case len(entries) > limit:
			entries, st = entries[:limit], Truncated
		case r.expired():
			st = Truncated
		}
	}
	r.entries -= len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, st
}

// file reads one plain file directly inside dir, whole or not at all.
func (r *reader) file(dir *os.Root, name string, limit int64) ([]byte, State) {
	f, size, st := r.open(dir, name)
	if st != Read {
		return nil, st
	}
	defer f.Close()
	if size > limit || size > r.left {
		return nil, Truncated
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	r.left -= int64(len(data))
	switch {
	case err != nil:
		return nil, Unreadable
	case int64(len(data)) > limit:
		return nil, Truncated
	}
	return data, Read
}

// tail reads the last complete lines of an append-only log. Truncated data is
// still returned: the newest entries are the ones that matter.
func (r *reader) tail(dir *os.Root, name string, limit int64) ([]byte, State) {
	f, size, st := r.open(dir, name)
	if st != Read {
		return nil, st
	}
	defer f.Close()
	limit = min(limit, r.left)
	if size > limit {
		// Start one byte early, so a cut on a line boundary keeps that line.
		if _, err := f.Seek(size-limit-1, io.SeekStart); err != nil {
			return nil, Unreadable
		}
		limit++
		st = Truncated
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	r.left = max(0, r.left-int64(len(data)))
	if err != nil {
		return nil, Unreadable
	}
	if st == Truncated {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	return data, st
}

func (r *reader) open(dir *os.Root, name string) (*os.File, int64, State) {
	if r.expired() || r.left <= 0 {
		return nil, 0, Truncated
	}
	want, err := dir.Lstat(name)
	if err != nil {
		return nil, 0, failure(err)
	}
	if !plain(want) {
		return nil, 0, Refused
	}
	// Non-blocking, so a FIFO swapped in after the check cannot hang the run.
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, failure(err)
	}
	got, err := f.Stat()
	if err != nil || !plain(got) || !os.SameFile(want, got) {
		f.Close()
		return nil, 0, Refused
	}
	if r.opened != nil {
		r.opened(filepath.Join(dir.Name(), name))
	}
	return f, got.Size(), Read
}

// repeatsKey reports a JSON object that names a field twice, or data that
// could not be checked to its end. encoding/json silently keeps the last one
// and also matches field names in any case, so such a file could show one
// answer here and another elsewhere. Keys directly under "responses" are
// question ids, which are case-sensitive.
func repeatsKey(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // a number too large for a float must not end the check
	var walk func(ids bool) (bool, error)
	walk = func(ids bool) (bool, error) {
		tok, err := dec.Token()
		if err != nil {
			return false, err
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				tok, err := dec.Token()
				if err != nil {
					return false, err
				}
				key, _ := tok.(string)
				if !ids {
					key = foldKey(key)
				}
				if seen[key] {
					return true, nil
				}
				seen[key] = true
				if dup, err := walk(!ids && key == foldKey("responses")); dup || err != nil {
					return dup, err
				}
			}
			_, err = dec.Token()
		case json.Delim('['):
			for dec.More() {
				if dup, err := walk(false); dup || err != nil {
					return dup, err
				}
			}
			_, err = dec.Token()
		}
		return false, err
	}
	if dup, err := walk(false); dup || err != nil {
		return true
	}
	_, err := dec.Token()
	return !errors.Is(err, io.EOF)
}

// topStrings returns each distinct string that the outermost object gives a
// field, however often it is repeated and in any spelling encoding/json would
// accept for it. Nested objects do not count.
func topStrings(data []byte, field string) []string {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var found []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			break
		}
		var value *string // null leaves a field as it was, so it names nothing
		if key, _ := tok.(string); foldKey(key) == foldKey(field) && json.Unmarshal(raw, &value) == nil && value != nil {
			found = append(found, *value)
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// foldKey maps names that encoding/json treats as equal to one spelling. That
// is wider than lower case: "ſtatus" also sets a field called status.
func foldKey(s string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, s)
}
