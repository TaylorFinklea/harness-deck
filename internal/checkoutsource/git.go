package checkoutsource

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Seen says which logs held an entry. One log can repeat an entry, so a count
// of entries cannot say.
type Seen struct {
	OnHead     bool // the main checkout's own HEAD log
	OnWorktree bool // the HEAD log of some linked worktree
	OnBranch   bool // a branch's log, which every worktree shares
}

func (s *Seen) add(in Seen) {
	s.OnHead = s.OnHead || in.OnHead
	s.OnWorktree = s.OnWorktree || in.OnWorktree
	s.OnBranch = s.OnBranch || in.OnBranch
}

// Revision is one commit this repository recorded, keyed by its full object ID.
// A HEAD and its branch each log the same commit, so Entries can exceed one.
type Revision struct {
	ID      string
	At      time.Time
	Entries int
	Seen
	// Parent is where the log stood just before this commit. It is empty when
	// two logs disagree.
	Parent string
	origin
}

// origin tells one log from another without naming it, and keeps the order in
// which entries of the same second were logged.
type origin struct{ log, order int }

// Movement is a class of history change that is not a new commit. What it
// brought into view, or removed, is unknown.
type Movement string

const (
	Pull     Movement = "pull"
	Merge    Movement = "merge"
	Amend    Movement = "amend"
	Rebase   Movement = "rebase"
	Reset    Movement = "reset"
	Checkout Movement = "checkout"
	Other    Movement = "other"
)

// Move is one recorded movement. Without OnHead it may not have moved the main
// checkout.
type Move struct {
	Kind    Movement
	At      time.Time
	Entries int
	Seen
	From, To string // the object IDs it moved between
	origin
}

// Activity is what the local reflogs recorded inside the interval.
type Activity struct {
	State     State
	Entries   int // commit entries, before grouping into Revisions
	Revisions []Revision
	Moves     []Move // newest first
	// Later means the log holds entries at or after the end of the interval.
	Later bool
	// Worktrees counts linked worktrees whose HEAD log was read in full.
	// WorktreesCut means there may be others.
	Worktrees    int
	WorktreesCut bool
	// Partial means some log was missing, cut or malformed, so a quiet
	// interval cannot be told from an unread one.
	Partial bool
}

type logEntry struct {
	old, new, action string
	at               time.Time
}

// parseLogLine reads "<old> <new> <identity> <seconds> <zone>\t<message>". The
// identity is never kept: it is a name and an email address, and it says who
// configured Git, not who did the work.
func parseLogLine(line []byte) (logEntry, bool) {
	head, message, _ := strings.Cut(string(line), "\t")
	f := strings.Fields(head)
	if len(f) < 4 || !objectID(f[0]) || !objectID(f[1]) || len(f[0]) != len(f[1]) {
		return logEntry{}, false
	}
	sec, err := strconv.ParseInt(f[len(f)-2], 10, 64)
	if zone := f[len(f)-1]; err != nil || sec <= 0 || len(zone) != 5 || strings.Trim(zone[1:], "0123456789") != "" {
		return logEntry{}, false
	}
	action, _, _ := strings.Cut(message, ": ")
	return logEntry{f[0], f[1], strings.TrimSuffix(action, ":"), time.Unix(sec, 0)}, true
}

func objectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// classify maps a reflog action to a commit or a movement. Actions can carry
// branch names, remotes and URLs, so only the class is ever kept.
func classify(action string) (commit bool, move Movement) {
	verb, _, _ := strings.Cut(action, " ")
	switch verb {
	case "commit":
		switch {
		case strings.Contains(action, "(amend)"):
			return false, Amend
		case strings.Contains(action, "(merge)"):
			return false, Merge
		}
		return true, ""
	case "cherry-pick", "revert", "am":
		return true, ""
	case "pull":
		return false, Pull
	case "merge":
		return false, Merge
	case "rebase":
		return false, Rebase
	case "reset":
		return false, Reset
	case "checkout":
		return false, Checkout
	case "branch":
		return false, "" // creating or renaming a branch moves no work
	}
	return false, Other
}

// logGap describes n logs that ended in the same state. A cut can hide any
// number of them, so it is never given a count.
func logGap(st State, n int, one, many string) string {
	if st == Truncated {
		return "Some " + many + " were not read in full."
	}
	return plural(n, one+" was", many+" were") + map[State]string{
		Absent: " missing.", Unreadable: " not readable.", Refused: " a link or special file, and not opened."}[st]
}

const linkedOnly = "This is a linked worktree or a submodule, so its history is kept in another folder. What was committed here is unknown. " +
	"For a worktree, enroll its main checkout to include it."

// activity reads the main HEAD, local branch and linked worktree HEAD reflogs
// that are inside .git. It never runs Git, reads its config, or follows a
// pointer to or from a worktree.
func (c *collector) activity(root *os.Root) (Activity, []Gap) {
	act := Activity{State: Read}
	var gaps []Gap
	gap := func(st State, detail string) {
		act.Partial = true
		gaps = append(gaps, Gap{FromGit, st, detail})
	}
	stop := func(st State, detail string) (Activity, []Gap) {
		act.State = st
		gap(st, detail)
		return act, gaps
	}

	info, err := root.Lstat(".git")
	switch {
	case err != nil && failure(err) == Absent:
		return stop(Absent, "This folder is not itself a Git checkout.")
	case err != nil:
		return stop(Unreadable, "The Git folder could not be read.")
	case info.Mode().IsRegular():
		return stop(Unsupported, linkedOnly)
	}
	git, st := c.dir(root, ".git")
	if st != Read {
		return stop(st, "The Git folder is a link or could not be opened.")
	}
	defer git.Close()
	if _, err := git.Lstat("reftable"); err == nil {
		return stop(Unsupported, "This checkout stores its history in the reftable format.")
	}

	revisions := map[string]*Revision{}
	moves := map[logEntry]*Move{}
	malformed, long, kept, read, logs, future, capped := 0, 0, 0, 0, 0, false, false
	scan := func(dir *os.Root, name string, in Seen) State {
		data, st := c.tail(dir, name, maxLogBytes)
		if st != Read && st != Truncated {
			return st
		}
		read++
		logs++
		// The line an entry belongs to is its HEAD log. A branch log is read before
		// the worktrees that share it, so it gives way to one of them, and to the
		// place the entry has in that log.
		own := func(o *origin, had Seen) {
			if in.OnWorktree && !had.OnHead && !had.OnWorktree {
				*o = origin{logs, kept}
			}
		}
		// Newest first, so a limit drops the oldest entries.
		for rest := data; len(rest) > 0; {
			if c.expired() {
				return Truncated
			}
			start := bytes.LastIndexByte(rest, '\n')
			line := bytes.TrimRight(rest[start+1:], "\r")
			rest = rest[:max(start, 0)]
			if len(line) == 0 {
				continue
			}
			cut := len(line) > maxLogLine
			e, ok := parseLogLine(line[:min(len(line), maxLogLine)])
			if cut && (!ok || !e.at.Before(c.From)) {
				long++
			}
			if !ok {
				malformed++
				continue
			}
			if !e.at.Before(c.Until) {
				act.Later = true
				future = future || e.at.After(c.Until)
				continue
			}
			if e.at.Before(c.From) || strings.Trim(e.new, "0") == "" {
				continue
			}
			if kept >= maxLogEntries {
				capped = true
				return st
			}
			kept++
			commit, move := classify(e.action)
			if !commit {
				// "reset: moving to HEAD" and a new branch at the same commit
				// are logged too, but nothing moved.
				if move == "" || e.old == e.new {
					continue
				}
				// Adding a worktree starts its log with an entry from nothing.
				if in.OnWorktree && strings.Trim(e.old, "0") == "" {
					continue
				}
				// A HEAD and its branch both log one pull. Count it once. Two
				// checkouts moving alike in one second also count once, which
				// keeps the total a lower bound.
				key := logEntry{old: e.old, new: e.new, action: string(move), at: e.at}
				if moves[key] == nil {
					moves[key] = &Move{Kind: move, At: e.at, From: e.old, To: e.new, origin: origin{logs, kept}}
				}
				moves[key].Entries++
				own(&moves[key].origin, moves[key].Seen)
				moves[key].add(in)
				continue
			}
			act.Entries++
			rev := revisions[e.new]
			if rev == nil {
				rev = &Revision{ID: e.new, At: e.at, Parent: e.old, origin: origin{logs, kept}}
				revisions[e.new] = rev
			}
			if rev.Parent != e.old {
				rev.Parent = ""
			}
			rev.Entries++
			own(&rev.origin, rev.Seen)
			rev.add(in)
			if e.at.Before(rev.At) {
				rev.At = e.at
			}
		}
		// Entries are not always in time order, so an old entry in a cut log
		// does not prove that the part left out is older still.
		return st
	}

	headIn := func(dir *os.Root, in Seen, parts ...string) State {
		logs, st := c.dir(dir, parts...)
		if st != Read {
			return st
		}
		defer logs.Close()
		return scan(logs, "HEAD", in)
	}

	headLog := headIn(git, Seen{OnHead: true}, "logs")
	if headLog != Read {
		gap(headLog, map[State]string{Absent: "The main HEAD log is missing.", Unreadable: "The main HEAD log could not be read.",
			Refused: "The main HEAD log is a link or special file, and was not opened.", Truncated: "The main HEAD log was not read in full."}[headLog])
	}
	skipped, seen := map[State]int{}, 0
	var walk func(dir *os.Root, depth int)
	walk = func(dir *os.Root, depth int) {
		entries, st := c.list(dir, maxBranchLogs)
		if st != Read {
			skipped[st]++
		}
		for _, e := range entries {
			if c.expired() {
				skipped[Truncated]++
				return
			}
			switch {
			case e.IsDir() && depth < maxBranchDepth:
				sub, st := c.dir(dir, e.Name())
				if st != Read {
					skipped[st]++
					continue
				}
				walk(sub, depth+1)
				sub.Close()
			case e.IsDir() || seen >= maxBranchLogs:
				skipped[Truncated]++
			default:
				seen++
				if st := scan(dir, e.Name(), Seen{OnBranch: true}); st != Read {
					skipped[st]++
				}
			}
		}
	}
	heads, st := c.dir(git, "logs", "refs", "heads")
	if st == Read {
		walk(heads, 0)
		heads.Close()
	} else {
		skipped[st]++
	}
	for _, st := range []State{Absent, Unreadable, Refused, Truncated} {
		if n := skipped[st]; n > 0 {
			gap(st, logGap(st, n, "local branch log or folder", "local branch logs or folders"))
		}
	}

	// Last, so that many worktrees cannot crowd out the logs above. Having some
	// is ordinary. Only a log that could not be read is a gap.
	const unbranched = " Commits made there without a branch may not be shown."
	linked := map[State]int{}
	wt, folder := c.dir(git, "worktrees")
	if folder == Read {
		var entries []os.DirEntry
		if entries, folder = c.list(wt, maxWorktrees); folder == Truncated {
			linked[Truncated]++ // what was listed is still used
		}
		for _, e := range entries {
			if c.expired() {
				linked[Truncated]++
				break
			}
			if e.Type().IsRegular() {
				continue // Git keeps each worktree in a folder
			}
			switch st := headIn(wt, Seen{OnWorktree: true}, e.Name(), "logs"); {
			case st != Read:
				linked[st]++
			case capped: // it has a gap of its own below
				act.WorktreesCut = true
			default:
				act.Worktrees++
			}
		}
		wt.Close()
	} else if folder == Absent {
		folder = Read // there are no worktrees
	}
	// The folder can hold any number of logs, so losing it is not one lost log.
	if why := map[State]string{Absent: "was gone before it was listed.", Unreadable: "could not be read.",
		Refused: "is a link or special file, and was not opened."}[folder]; why != "" {
		act.WorktreesCut = true
		gap(folder, "The folder of linked worktrees "+why+" How many logs it holds is unknown."+unbranched)
	}
	act.WorktreesCut = act.WorktreesCut || len(linked) > 0
	for _, st := range []State{Absent, Unreadable, Refused, Truncated} {
		if n := linked[st]; n > 0 {
			gap(st, logGap(st, n, "linked worktree log", "linked worktree logs")+unbranched)
		}
	}
	if capped {
		gap(Truncated, fmt.Sprintf("Only %d history entries in this interval were read.", maxLogEntries))
	}
	if long > 0 {
		gap(Truncated, plural(long, "history entry was", "history entries were")+" too long and cut short.")
	}
	if malformed > 0 {
		gap(Invalid, plural(malformed, "history entry was", "history entries were")+" malformed and skipped.")
	}
	if future {
		gap(Ambiguous, "History contains entries dated after this check. A clock may be wrong.")
	}
	if read == 0 {
		if headLog == Absent && skipped[Truncated]+linked[Truncated] > 0 {
			headLog = Truncated
		}
		return stop(headLog, "No local history log could be read.")
	}

	for _, rev := range revisions {
		act.Revisions = append(act.Revisions, *rev)
	}
	slices.SortFunc(act.Revisions, func(a, b Revision) int {
		return cmp.Or(b.At.Compare(a.At), a.order-b.order)
	})
	for _, m := range moves {
		act.Moves = append(act.Moves, *m)
	}
	slices.SortFunc(act.Moves, func(a, b Move) int {
		return cmp.Or(b.At.Compare(a.At), a.order-b.order)
	})
	return act, gaps
}
