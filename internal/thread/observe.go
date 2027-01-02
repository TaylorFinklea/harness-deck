package thread

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/checkoutsource"
	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

const sourceLimit = 15 * time.Second // for one source

// The parts of a checkout that are read on their own.
const (
	board   = "board"
	reports = "reports"
)

// observation is one read of one source. A part is in full only if a record that
// is not here is really not there.
type observation struct {
	source  string
	under   string // the enrollment that allowed it, see Source.Enrolled
	records []*Record
	full    map[string]bool
	pairs   map[string]string               // RunKey to project and run, even for a report without questions
	vague   map[string]bool                 // project and run of those that say nothing certain
	runs    map[string]bool                 // the reports that were read, and whether all they ask was
	unread  map[string]bool                 // those of them whose answers are not known
	filed   map[string]checkoutsource.Given // the answers to questions, also if none asks them
	problem string                          // nothing was read
	notes   []string
	partial bool
	skipped int
	missing Missing
	date    string // of the board
	git     Git
	next    Checkpoint // where the next read can continue
	lost    bool       // it could not continue
}

func failed(source, why string) observation { return observation{source: source, problem: why} }

// observe reads one source, and checks its identity before and after.
func (a *App) observe(ctx context.Context, s *Source, before, now time.Time, exclude []string) observation {
	if why := s.verify(a.host()); why != "" {
		return failed(s.ID, why)
	}
	ctx, cancel := context.WithTimeout(ctx, sourceLimit)
	defer cancel()
	var o observation
	if s.Kind != conversation {
		o = observeFolder(ctx, s, before, now, exclude)
	} else {
		o = a.observeConversation(ctx, s, now)
	}
	if why := s.verify(a.host()); why != "" {
		return failed(s.ID, why)
	}
	return o
}

const lostText = "The conversation file was replaced, or no longer has something that was read before. It is not used, and what was known is kept as unclear. To start again, remove this project and add it again."

func (a *App) observeConversation(ctx context.Context, s *Source, now time.Time) observation {
	if a.Read == nil {
		return failed(s.ID, "This build has no conversation reader yet.")
	}
	// Without a checkpoint there is no telling if the file still has what was read.
	if s.Lost || !s.Good.IsZero() && s.Checkpoint == (Checkpoint{}) {
		return observation{source: s.ID, problem: lostText, lost: true}
	}
	since := now.Add(-keep)
	res, err := a.Read(ctx, *s.Grant, s.Checkpoint, since, now)
	if errors.Is(err, threadsource.ErrReplaced) {
		return observation{source: s.ID, problem: lostText, lost: true}
	}
	if errors.Is(err, threadsource.ErrForm) {
		return failed(s.ID, "Thread cannot read this kind of conversation. It reads the sessions of Codex "+threadsource.Versions+" that were started in a terminal and are no fork. Nothing of it was used.")
	}
	if err != nil { // its text could hold a path or a message, so it is not shown
		return failed(s.ID, "The conversation could not be read, or did not match what was enrolled. Nothing of it was used.")
	}
	ids := map[string]bool{}
	late := 0
	var items []Item
	for _, m := range res.Items {
		if m.ID == "" || len(m.ID) > 300 || ids[m.ID] || m.Role != "user" && m.Role != "lead" {
			return failed(s.ID, "Two messages could not be told apart, or one had no usable identity, so none was used.")
		}
		ids[m.ID] = true
		if !m.At.IsZero() && (m.At.Before(since) || !m.At.Before(now)) {
			late++
			continue
		}
		items = append(items, m)
	}
	talk := converse(s.ID, items, now.Location())
	for _, m := range talk.passed { // as if the reader had left it out
		n, last := &res.WithheldUser, &res.LastWithheldUser
		if m.Role != "user" {
			n, last = &res.WithheldLead, &res.LastWithheldLead
		}
		if *n++; m.At.After(*last) {
			*last = m.At
		}
		talk.undated = talk.undated || m.At.IsZero()
	}
	// A message that is left out can be one that was read before, so its records
	// are not gone then, only not checked.
	o := observation{source: s.ID, partial: res.Partial, next: res.Next, full: map[string]bool{conversation: !res.Partial && late == 0 && res.WithheldUser+res.WithheldLead == 0}}
	o.missing = Missing{Progress: res.Commentary, User: res.WithheldUser, Lead: res.WithheldLead, LastUser: res.LastWithheldUser, LastLead: res.LastWithheldLead, Undated: res.Undated() || late > 0}
	newest := map[string]time.Time{}
	for _, m := range items {
		if m.At.After(newest[m.Role]) && !passes(m.Text) {
			newest[m.Role] = m.At
		}
	}
	o.missing.UserNewer, o.missing.LeadNewer = res.LastWithheldUser.After(newest["user"]), res.LastWithheldLead.After(newest["lead"])
	o.records, o.skipped = talk.records, talk.skipped
	o.missing.Left, o.missing.Cut = talk.left, talk.lost
	o.missing.Undated = o.missing.Undated || talk.undated
	if res.Partial {
		why, _ := tidy(res.Reason, 160)
		o.notes = append(o.notes, join(onlyPart, why))
	}
	if late > 0 {
		o.notes = append(o.notes, plural(late, "message has a time", "messages have times")+" outside the last seven days or after this check, so it was left out.")
	}
	if n := count(items, func(m Item) bool { return m.At.IsZero() }); n > 0 {
		o.notes = append(o.notes, plural(n, "message has", "messages have")+" no usable time.")
	}
	if talk.older > 0 {
		o.notes = append(o.notes, plural(talk.older, "older message that fits no rule is", "older messages that fit no rule are")+" not kept.")
	}
	if talk.cut {
		o.full[conversation] = false
		o.notes = append(o.notes, "Only the newest statements were kept.")
	}
	return o
}

// A folder in Deck has reports only. Its name need not match a checkout.
func observeFolder(ctx context.Context, s *Source, before, now time.Time, exclude []string) observation {
	info, err := os.Lstat(s.Path)
	if err != nil || !s.matches(info) {
		return failed(s.ID, "The folder is missing or changed.")
	}
	input := checkoutsource.Input{Deck: s.Kind == deckReports, Exclude: exclude, Want: info}
	facts, err := input.Collect(ctx, s.Path, checkoutsource.Interval{From: now.Add(-keep), Until: now})
	if err != nil {
		return failed(s.ID, "The folder could not be read, or changed while it was.")
	}
	read := facts.Board.State == checkoutsource.Read
	o := observation{source: s.ID, runs: map[string]bool{}, unread: map[string]bool{}, filed: map[string]checkoutsource.Given{}, full: map[string]bool{board: read, reports: !facts.NoReportFolder}}
	for _, g := range facts.Gaps {
		switch {
		case g.Source == checkoutsource.FromGit && g.State == checkoutsource.Unsupported:
			o.notes = append(o.notes, "Its commits are not visible from here, because it is a linked worktree or uses another format. A worktree's commits count for its main checkout, if that is enrolled.")
			continue
		case g.Source == checkoutsource.FromGit:
			o.partial = o.partial || g.State != checkoutsource.Absent
		case g.Source == checkoutsource.FromBoard:
			o.partial = o.partial || g.State != checkoutsource.Absent // many projects have none
		case g.State == checkoutsource.Elsewhere: // it can look like a gap, but hides nothing of this project
			o.partial = true
		default:
			o.full[reports], o.partial = false, true
		}
		o.notes = append(o.notes, g.Source+": "+g.Detail)
	}
	if o.git = movement(facts.Activity, before); read {
		o.date = facts.Board.AsOf
		o.board(s.ID, facts.Board, now.Location())
	}
	o.reports(facts.Reports, now)
	o.pairs, o.vague = map[string]string{}, map[string]bool{}
	for _, r := range facts.Reports {
		if pair := opaque("pair", r.Project, r.Run); r.Foreign {
			continue
		} else if r.Unresolved != "" {
			o.vague[pair] = true
		} else {
			o.pairs[RunKey(r.File, r.Project, r.Run)] = pair
		}
	}
	if input.Deck {
		for _, r := range o.records {
			r.Pair = o.pairs[r.Run]
		}
	}
	return o
}

// preferDeck leaves one copy of a run that is in both folders, which is Deck's own, as in
// Deck. If nothing of Deck's folder could be read, one that is known from an earlier check
// counts too, and any other copy is in doubt. So is a copy of a run that is not certain there.
func (p *Project) preferDeck(seen []observation) {
	if !p.hasDeck() {
		return
	}
	local := map[string]string{}
	copies := map[string]*Source{}
	doubt, unsure := map[string]bool{}, map[string]bool{}
	for _, o := range seen {
		s := p.source(o.source)
		if s == nil {
			continue
		}
		if s.Kind != deckReports {
			for run, pair := range o.pairs {
				local[run] = pair
			}
			continue
		}
		for _, pair := range o.pairs {
			copies[pair] = s
		}
		for pair := range o.vague {
			doubt[pair] = true
		}
		if o.problem != "" {
			unsure[filepath.Base(s.Path)] = true
		}
	}
	for _, r := range p.Records {
		if s := p.source(r.Source); r.Pair == "" || !r.Unchecked || !r.Gone.IsZero() || s.Kind != deckReports {
			continue
		} else if s.Problem != "" {
			copies[r.Pair] = s
		} else {
			doubt[r.Pair] = true
		}
	}
	const note = "For reports in both folders, only the copy in Deck's own folder is shown."
	p.Records = slices.DeleteFunc(p.Records, func(r *Record) bool {
		if r.Part != reports {
			return false
		}
		s := p.source(r.Source)
		if s.Kind != checkout {
			return false
		}
		r.Pair = cmp.Or(local[r.Run], r.Pair) // it may move to Deck's folder
		if deck := copies[r.Pair]; deck != nil {
			if !slices.Contains(deck.Notes, note) {
				deck.Notes = append(deck.Notes, note)
			}
			return true
		}
		if unsure[filepath.Base(s.Path)] || doubt[r.Pair] {
			r.Unchecked = true
		}
		return false
	})
}

// limit keeps what matters most if there is too much from one source. What was
// answered long ago is never shown, so it takes no place. known are the records
// from before.
func (o *observation) limit(known map[string]*Record, now time.Time) {
	o.records = slices.DeleteFunc(o.records, func(r *Record) bool {
		return known[r.ID] == nil && r.Settled == Recorded && r.At.Before(now.Add(-keep))
	})
	over := len(o.records) - maxRecords
	if over <= 0 {
		return
	}
	rank := func(r *Record) int {
		switch {
		case r.Kind == Decision && r.waits():
			return 0
		case r.waits():
			return 1
		case r.Settled != "" && known[r.ID] != nil: // or it would seem to be still open
			return 2
		case r.Kind == Card && r.State != "now":
			return 4
		}
		return 3
	}
	slices.SortStableFunc(o.records, func(a, b *Record) int { return cmp.Compare(rank(a), rank(b)) })
	for _, r := range o.records[maxRecords:] {
		o.full[r.Part] = false
	}
	o.records, o.partial = o.records[:maxRecords], true
	o.notes = append(o.notes, plural(over, "statement was", "statements were")+" left out, because there are too many.")
}

func movement(a checkoutsource.Activity, before time.Time) Git {
	g := Git{Known: a.State == checkoutsource.Read, Partial: a.Partial, Commits: len(a.Revisions)}
	for _, r := range a.Revisions {
		if !before.IsZero() && r.At.After(before) {
			g.Since++
		}
		if r.At.After(g.Newest) {
			g.Newest = r.At
		}
	}
	for _, m := range a.Moves {
		if m.At.After(g.Newest) && m.Kind != checkoutsource.Checkout {
			g.Newest = m.At
		}
	}
	return g
}

// add completes a record. key tells it from others of its source for good, so a
// title that can change is only part of it where there is nothing better.
func (o *observation) add(r *Record, key ...string) {
	raw := r.Title
	var bad, worse bool
	r.Title, bad = tidy(raw, maxText)
	r.Detail, worse = tidy(r.Detail, 2*maxText)
	if bad || worse {
		o.skipped++
	}
	if worse {
		r.Detail = ""
	}
	r.Source = o.source
	r.ID = opaque(append([]string{o.source, r.Part}, key...)...)
	if r.Title != "" && !slices.ContainsFunc(o.records, func(x *Record) bool { return x.ID == r.ID }) {
		o.records = append(o.records, r)
	}
}

func (o *observation) board(source string, b checkoutsource.Board, loc *time.Location) {
	at, _ := time.Parse(time.DateOnly, b.AsOf)
	rec := func(kind Kind, title, detail string) *Record {
		return &Record{Part: board, Who: Board, Kind: kind, Title: title, Detail: detail, At: at, Day: true}
	}
	for n, l := range b.NeedsYou {
		r := rec(Need, l.Text, "")
		r.N = n + 1
		if exact(l.Text) {
			r.Same = opaque("same", l.Text)
		}
		r.schedule(l.Text, loc)
		o.add(r, "need", l.Key)
	}
	titles := map[string]int{}
	for _, lane := range b.Lanes {
		for _, c := range lane.Cards {
			titles[c.Title.Key]++
		}
	}
	for _, lane := range b.Lanes {
		for _, c := range lane.Cards {
			where := "" // a card keeps its id when it moves to another lane
			if titles[c.Title.Key] > 1 {
				where = lane.Name
			}
			var more []string
			for _, l := range c.Lines {
				more = append(more, l.Text)
			}
			r := rec(Card, c.Title.Text, strings.Join(more, " · "))
			if r.State = c.State; c.State == "done" {
				r.Kind = Outcome
			}
			o.add(r, "card", where, c.Title.Key)
			if c.State != "now" && c.State != "next" {
				continue
			}
			for _, l := range c.Lines {
				if problem.MatchString(l.Text) && !hedge.MatchString(l.Text) {
					o.add(rec(Blocker, l.Text, "On the board card “"+c.Title.Text+"”."), "blocker", where, c.Title.Key, l.Key)
				}
			}
		}
	}
	for _, d := range b.Delivered {
		r := rec(Outcome, d.Line.Text, "")
		r.At, _ = time.Parse(time.DateOnly, d.Date)
		o.add(r, "delivered", d.Date, d.Line.Key)
	}
	for _, l := range b.NotVerified {
		o.add(rec(Unverified, l.Text, ""), "unverified", l.Key)
	}
}

// exact is false for words that may stand for something else on another board: if
// a part was replaced or clipped, or if they name a command or this very place.
func exact(text string) bool {
	return !suspect(text) && !link.MatchString(text) && !inexact.MatchString(text)
}

var inexact = regexp.MustCompile("(?i)[`$…]|\\[(?:path|contact|link)\\]|\\b(?:run|this|here|current)\\b|--\\w")

func (o *observation) reports(list []checkoutsource.Report, now time.Time) {
	since := now.Add(-keep)
	for _, r := range list {
		if r.Foreign || r.Unresolved != "" {
			continue // the reader already named the gap
		}
		at := r.Created
		if at.After(now) {
			at = time.Time{}
		}
		waiting, run := !r.Archived && r.Status == "awaiting-review", RunKey(r.File, r.Project, r.Run)
		// What such a report does not have any more is gone, whatever the others are like.
		o.unread[run] = !r.AnswersRead
		for _, a := range r.Answered {
			o.filed[opaque(o.source, reports, "question", r.Run, a.ID)] = a
		}
		o.runs[run] = !waiting || !r.Cut && !slices.ContainsFunc(r.Questions, func(q checkoutsource.Question) bool { return q.ID == "" })
		rec := func(kind Kind, title, detail string) *Record {
			return &Record{Part: reports, Who: Report, Kind: kind, Title: title, Detail: detail, At: at, Run: run}
		}
		for _, q := range r.Questions {
			kind := Decision
			if q.Kind != "decision" && q.Kind != "approval" {
				kind = Question
			}
			x := rec(kind, q.Prompt, "In the report “"+r.Title+"”.")
			x.created, x.written, x.asking, x.worded, x.offers = at, r.Written, waiting, q.Worded, q.Open
			switch q.State {
			case checkoutsource.Pending:
				if x.schedule(q.Prompt, now.Location()); q.Filed {
					x.State = reworded
				}
			case checkoutsource.Unknown:
				if !waiting {
					continue // closed, so it asks for nothing any more
				}
				x.Stale = q.Filed && !q.Open || q.Why == checkoutsource.SharedID
				if x.Note = join("It is not known if this was answered.", q.Why); q.Filed && q.Why != checkoutsource.AfterCheck && q.Why != checkoutsource.SharedID {
					x.Note = join(x.Note, x.inDeck())
				}
			case checkoutsource.Answered:
				x.Settled, x.At = Recorded, q.AnsweredAt
				x.Note = "An answer is recorded in Deck."
				if q.Answer != "" {
					x.Note = "The answer recorded in Deck is “" + q.Answer + "”."
				} else if q.Noted {
					x.Note += " It has a note, so read it there."
				}
			default:
				continue // no longer asked, so what was open before is now in doubt
			}
			x.Section, x.Asked, x.former = q.Section, q.Asked, q.Former
			o.add(x, "question", r.Run, q.ID)
		}
		if len(r.Drift) > 0 && !r.Archived && r.Status != "draft" && (waiting || at.After(since)) {
			o.add(rec(Direction, r.Title, strings.Join(r.Drift, " ")), "drift", r.Run)
		}
		if !r.Archived && r.Status == "done" && at.After(since) {
			o.add(rec(Outcome, r.Title, r.Verdict), "report", r.Run)
		}
	}
}

func count[T any](list []T, is func(T) bool) (n int) {
	for _, x := range list {
		if is(x) {
			n++
		}
	}
	return n
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ---- comparing with what was known ----

// revision covers what a reader would call a change. The date of a board is not
// part of it, because a new date on the same words is no news, and neither is the
// day that “tomorrow” then means. In the conversation it is one, because somebody said
// it again, but a note that a rule adds to such a statement is not. The options of a
// question are part of it, although only its prompt is shown here. That Deck takes one more
// answer to it is no news about the question.
func (r *Record) revision() string {
	more := strings.Replace(r.Note, askAgain, askAnew, 1)
	if !r.Explicit() {
		more = r.Due.UTC().Format(time.RFC3339) + string(r.DueBy)
	}
	return digest(string(r.Kind), r.Title, r.Detail, r.State, more, r.Asked)
}

const (
	askAnew  = "Deck shows that answer and offers no second one, so it has to be asked as a new question."
	askAgain = "Deck does not know either, so it asks once more."
)

// reworded is the state of a question that the owner answered when it had other words.
const reworded = "reworded"

const otherWords = "Your last answer in Deck was to other words."

// inDeck says what Deck does with a question whose answer is in doubt.
func (r *Record) inDeck() string {
	if r.offers {
		return askAgain
	}
	return askAnew
}

// earlier is what is known of a question from the checks before this one. If the owner
// closed it, and its record is gone since, that is what they closed. When a check last saw
// those words is not known any more, so no date of the file is late enough.
func (p *Project) earlier(r, was *Record) *Record {
	if was != nil || r.Section == 0 {
		return was
	}
	for _, a := range slices.Backward(p.Acts) {
		for _, s := range a.On {
			if s.ID == r.ID && s.Asked != "" {
				return &Record{Asked: s.Asked, Last: r.written}
			}
		}
	}
	return nil
}

// rename puts the name that a question has now in what was saved about the same words under
// the former one, so that they are no change, and what the owner said about them stands.
func (p *Project) rename(r, was *Record) {
	if r.former == "" || r.former == r.Asked {
		return
	}
	then := *r // if its record is gone since, as it would have been
	then.Asked = r.former
	before, now := then.revision(), r.revision()
	if was != nil && was.Asked == r.former {
		before, was.Asked = was.Rev, r.Asked
		was.Rev = was.revision()
		now = was.Rev
	}
	for _, a := range p.Acts {
		for i := range a.On {
			if s := &a.On[i]; s.ID == r.ID && s.Asked == r.former {
				if s.Asked = r.Asked; s.Rev == before {
					s.Rev = now
				}
			}
		}
	}
}

// answers settles if the answer in Deck is one to the words that a question has now. If Deck
// kept the words that it was given to, they alone decide. Otherwise it is only filed under the
// name of the question, so one from before the words changed still stands there, and says
// nothing about the new ones. If it cannot be told, the question is in doubt for as long as
// its report asks for anything. It is false if that report is closed, and these words were not
// known before, or the answer may be from before they came back. Then nobody asks them, and
// the answer must not stand beside them.
func (r *Record) answers(was *Record, now time.Time) bool {
	switch {
	case r.Section == 0:
		return true
	case !r.asking && (was == nil || was.Asked != r.Asked && !r.worded):
		return false
	case was == nil:
		return true
	}
	if r.Since = was.Since; was.Asked != r.Asked {
		// A copied file can have an old date. Then it is only known that it changed by now.
		if r.Since = r.written; !r.Since.After(was.Last) {
			r.Since = now
		}
	}
	switch {
	case r.Settled != Recorded || r.worded || r.Since.IsZero() || r.At.After(r.Since):
	case !r.asking:
		return false
	default:
		r.Settled, r.At, r.Stale = "", r.created, !r.offers
		r.Note = "The question changed, and the answer in Deck may be to the earlier words. " + r.inDeck()
	}
	return true
}

const inDeck = "Its report does not ask for this any more, and there is an answer in Deck."

// ended settles what is known of a question that its report does not ask any more. Only what
// is in Deck now counts for it, because the answers can have changed along with the report.
// But what was answered while it was asked stays so, and so does all if the report is gone.
func (r *Record) ended(read, filed, unread bool) {
	switch r.Stale = false; {
	case r.Settled == Recorded && (r.Note != inDeck || !read):
	case filed:
		r.Settled, r.Note = Recorded, inDeck
	case !read:
		r.Note = "It is not there any more."
	case unread:
		r.Settled, r.Note = "", "It is not known if this was answered, because the answers in Deck could not be used."
	default:
		r.Settled, r.Note = "", ""
	}
}

// merge takes one observation into the project. A record that a full read no
// longer has is marked as gone. That is never proof that it was done.
func (p *Project) merge(o observation, now time.Time) {
	s := p.source(o.source)
	if s == nil {
		return
	}
	s.Lost = s.Lost || o.lost
	s.Tried, s.Problem = now, o.problem
	if o.problem != "" {
		for _, r := range p.Records {
			r.Unchecked = r.Unchecked || r.Source == s.ID
		}
		return
	}
	if s.First.IsZero() {
		s.First = now
	}
	old := map[string]*Record{}
	var others, kept []*Record
	for _, r := range p.Records {
		if r.Source == s.ID {
			old[r.ID] = r
		} else {
			others = append(others, r)
		}
	}
	for _, r := range o.records {
		p.rename(r, old[r.ID])
	}
	unasked := map[string]bool{} // left out here, but still in their report
	o.records = slices.DeleteFunc(o.records, func(r *Record) bool {
		unasked[r.ID] = !r.answers(p.earlier(r, old[r.ID]), now)
		return unasked[r.ID]
	})
	known := map[string]bool{} // all ids that are still something
	for _, r := range o.records {
		known[r.ID] = true
	}
	o.limit(old, now)
	s.Good, s.Notes, s.Skipped, s.Missing, s.Git, s.Board, s.Partial = now, o.notes, o.skipped, o.missing, o.git, o.date, o.partial
	s.Checkpoint = o.next
	for _, r := range o.records {
		r.Rev, r.First, r.Last = r.revision(), now, now
		if was := old[r.ID]; was != nil {
			delete(old, r.ID)
			r.First, r.Changed, r.Was, r.WasAt, r.Again, r.Earlier, r.settled = was.First, was.Changed, was.Was, was.WasAt, was.Again, was.Earlier, was.Settled
			// It was left out, and somebody wrote it again, or it has its earlier words back.
			if !was.Gone.IsZero() && r.Part != conversation || was.Rev != r.Rev && p.once(r) {
				r.Again = now
			}
			if was.Rev != r.Rev || !was.Gone.IsZero() {
				r.Changed = now
				if r.Was, r.WasAt = "", (time.Time{}); was.Title != r.Title {
					r.Was, r.WasAt = was.Title, was.last()
				}
			}
		} else if slices.ContainsFunc(p.Records, func(x *Record) bool { return slices.Contains(x.Earlier, r.ID) }) && p.once(r) {
			r.Again = now // its first words, some time after others had replaced them
		}
		kept = append(kept, r)
	}
	for id, r := range old {
		all, read := o.runs[r.Run]
		if r.Kind == Said { // only the latest are kept, so this says nothing
			delete(old, id)
		} else if !o.full[r.Part] && (known[id] || !read || !all && r.Section > 0) {
			r.Unchecked, s.Partial = true, true
		} else if r.Unchecked = false; r.Gone.IsZero() {
			r.Gone = now
		}
		if r.Section > 0 && !r.Unchecked {
			// An answer to other words says nothing about these.
			given, filed := o.filed[id]
			r.ended(read, filed && !given.Doubt && (given.Asked == "" || given.Asked == r.Asked), o.unread[r.Run] || given.Doubt)
			if r.State = ""; r.Settled == "" && r.Note == "" && given.Asked != "" {
				r.State = reworded
			}
		}
	}
	// A board has no ids. If one item left and just one like it came, they are the
	// same item with new words, and it has waited since the first one did.
	for _, r := range kept {
		if r.Part != board || !r.First.Equal(now) || s.First.Equal(now) {
			continue
		}
		same := func(a, b *Record) bool { return a.Kind == b.Kind && about(a.Title, b.Title) }
		var from []*Record
		for _, x := range old {
			if x.Gone.Equal(now) && same(x, r) {
				from = append(from, x)
			}
		}
		if len(from) == 1 && count(kept, func(x *Record) bool { return x.First.Equal(now) && same(x, from[0]) }) == 1 {
			if r.First, r.Changed = from[0].First, now; from[0].Title != r.Title { // or they differ only in what is not shown
				r.Was, r.WasAt = from[0].Title, from[0].last()
			}
			r.Earlier = slices.DeleteFunc(append(slices.Clone(from[0].Earlier), from[0].ID), func(id string) bool { return id == r.ID })
			if p.once(r) {
				r.Again = now
			}
			delete(old, from[0].ID)
		}
	}
	for _, r := range old {
		kept = append(kept, r)
	}
	// An id belongs to one record. Words that are back beside the ones that replaced them
	// are an item of their own, and what is said about one is not about the other.
	own := map[string]bool{}
	for _, r := range kept {
		own[r.ID], known[r.ID] = true, true
	}
	for _, r := range kept {
		r.Earlier = slices.DeleteFunc(slices.Clone(r.Earlier), func(id string) bool { return own[id] })
		for _, id := range r.Earlier {
			known[id] = true
		}
	}
	// The words of a closed entry can be deleted here before a check finds that it left
	// its source. It is over then too, and if it ever comes again, that is news.
	for _, a := range p.Acts {
		a.On = slices.DeleteFunc(a.On, func(x Stand) bool {
			return x.Of == s.ID && x.Part != conversation && o.full[x.Part] && !known[x.ID] && !unasked[x.ID]
		})
	}
	p.Records = append(others, kept...)
	slices.SortFunc(p.Records, func(a, b *Record) int { return strings.Compare(a.ID, b.ID) })
}

// remember keeps how each record stood, for settledNow to compare with.
func (p *Project) remember() {
	for _, r := range p.Records {
		r.settled = r.Settled
	}
}

// settledNow dates a record whose standing changed in this check, also if its words
// are the same.
func (p *Project) settledNow(now time.Time) {
	for _, r := range p.Records {
		if r.settled != r.Settled && !r.First.Equal(now) {
			r.Changed = now
		}
	}
}

// prune removes text after seven days, whether or not it was ever resolved, and
// counts what it removed. It runs before everything that is saved or shown. An entry
// that was there at the last read, or that this read could not look for, has not left
// its source just because nobody checked since. It stays for eight weeks at most, and
// once it is closed for as long as the owner can take that back.
func (st *State) prune(now time.Time) {
	limit := now.Add(-keep)
	for _, p := range st.Projects {
		closed := map[*Record]time.Time{} // and since when
		for _, r := range p.Records {
			if !r.last().Before(limit) {
				continue
			}
			if w := p.word(r); w.closed {
				closed[r] = p.off(r, w)
			}
		}
		p.Records = slices.DeleteFunc(p.Records, func(r *Record) bool {
			if r.WasAt.Before(limit) { // however new the present words are
				r.Was, r.WasAt = "", time.Time{}
			}
			if !r.last().Before(limit) {
				return false
			}
			forgotten := r.Last.Before(now.Add(-unread))
			if r.derived() { // it only repeats its records, and goes with them
				return forgotten
			}
			s, off := p.source(r.Source), closed[r]
			there := r.Part != conversation && r.Gone.IsZero() && s != nil && (r.Unchecked || !r.Last.Before(s.Good))
			if there && !forgotten && (off.IsZero() || off.After(limit)) {
				return false
			}
			left := r.last().Add(keep) // the lists
			switch {
			case !off.IsZero():
				left = off
			case there:
				left = r.Last.Add(unread)
			}
			if r.waits() && off.IsZero() {
				p.Aged.Open++
			} else {
				p.Aged.Other++
			}
			ids := slices.Clone(r.Earlier)
			if !r.Gone.IsZero() || r.Part == conversation || forgotten {
				ids = append(ids, r.ID) // or its source still has it, and then it stays closed
			}
			p.drop(ids, left)
			return true
		})
		p.unrest()
		p.fade(now)
	}
}

// unrest drops a check that lost a record it rests on, because it proves nothing
// then. What is only suggested to be settled is open again without the evidence.
func (p *Project) unrest() {
	missing := func(id string) bool { return p.record(id) == nil }
	p.Records = slices.DeleteFunc(p.Records, func(r *Record) bool { return r.derived() && slices.ContainsFunc(r.Refs, missing) })
	for _, r := range p.Records {
		if r.Refs = slices.DeleteFunc(r.Refs, missing); r.Settled == Likely && len(r.Refs) == 0 {
			r.Settled = ""
		}
	}
}
