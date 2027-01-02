package thread

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	maxTop     = 3
	perProject = 2 // in the first three, while another project still waits
	maxFew     = 6 // board requests that are still counted like everything else
	soon       = 24 * time.Hour
	oldBoard   = 7 * 24 * time.Hour
)

// View is the whole page for one moment. It is made from the saved state alone.
type View struct {
	Date     string         `json:"date"`  // of today
	Check    string         `json:"check"` // the date and the time of the last check, or empty
	Clock    string         `json:"clock"`
	Projects []*ProjectView `json:"projects"`
}

type ProjectView struct {
	Hidden bool       `json:"hidden,omitempty"` // a conversation cannot be shown right now
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Color  int        `json:"color"`
	Lead   string     `json:"lead"`           // a name for the conversation of its lead, if that is read here
	Limit  string     `json:"limit"`          // what is known to be missing
	Bare   bool       `json:"bare,omitempty"` // nothing was found that could say what waits
	Read   []ReadView `json:"read"`
	Rows   []*Row     `json:"rows"`
	Acts   []ActView  `json:"acts"`
}

type ReadView struct {
	Label string   `json:"label"`
	State string   `json:"state"`
	Bad   bool     `json:"bad"`
	Notes []string `json:"notes"`
}

// Where a row stands. An empty group is history only.
const (
	inNeed    = "need"
	inUnclear = "unclear"
	inCopied  = "copied" // a message was copied since the last check
	inAway    = "away"   // the owner closed it
	inBehind  = "behind" // closed here, and still open elsewhere
	inCover   = "cover"
)

// Row is one item or one entry of the timeline.
type Row struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Order int    `json:"order"`
	Band  string `json:"band,omitempty"` // first or board, among those that need the owner
	FYI   bool   `json:"fyi,omitempty"`

	Type   Kind     `json:"type,omitempty"`
	Kind   string   `json:"kind"`
	From   string   `json:"from"`
	Place  string   `json:"place,omitempty"` // the checkout, if the project has several
	Date   string   `json:"date"`
	Clock  string   `json:"clock,omitempty"`
	Tick   string   `json:"tick,omitempty"` // the same time in full, for the order
	Title  string   `json:"title"`
	Why    string   `json:"why"`
	Lines  []string `json:"lines,omitempty"`
	Quote  string   `json:"quote,omitempty"`
	Nearby string   `json:"nearby,omitempty"`
	News   string   `json:"news,omitempty"`
	Refs   []string `json:"refs,omitempty"`  // the records it rests on
	Was    []string `json:"was,omitempty"`   // the ids it had with other words
	Of     string   `json:"of,omitempty"`    // the row that stands for it on the lists
	Newer  string   `json:"newer,omitempty"` // what speaks against an earlier word of the owner
	Items  []Listed `json:"items,omitempty"`
	Old    string   `json:"old,omitempty"` // why a board may be out of date

	Note  string            `json:"note,omitempty"`
	Can   map[string]string `json:"can"` // the actions by key, with their names
	Sides []string          `json:"sides,omitempty"`
	Keep  bool              `json:"keep,omitempty"`
	Sure  bool              `json:"sure,omitempty"`  // done means confirmed
	Fixed bool              `json:"fixed,omitempty"` // a correction closed it, also when its words are gone
	Deck  string            `json:"deck,omitempty"`
	Shown string            `json:"shown"`

	p  *Project
	r  *Record
	on []Stand
}

// Listed is one closed item that something else still has open.
type Listed struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Place string `json:"place,omitempty"`
	Note  string `json:"note,omitempty"`
	Fixed bool   `json:"fixed,omitempty"`
	Deck  string `json:"deck,omitempty"`
	Shown string `json:"shown"`
}

type ActView struct {
	ID     string   `json:"id"`
	N      int      `json:"n"`
	Item   string   `json:"item"`
	On     []string `json:"on"`
	Kind   string   `json:"kind"`
	Said   string   `json:"said"`
	Date   string   `json:"date"`
	Clock  string   `json:"clock"`
	Tick   string   `json:"tick"`
	Title  string   `json:"title"`
	Note   string   `json:"note,omitempty"`
	Text   string   `json:"text,omitempty"`
	Intent string   `json:"intent,omitempty"`
	Last   bool     `json:"last"` // it can be taken back
}

type news int

const (
	notNews news = iota
	isNew
	isChanged
)

// news compares a record with the check before. A source's first read is a starting
// point, so nothing in it is new.
func (st *State) news(p *Project, r *Record) news {
	first := func(s *Source) bool { return s.First.Equal(st.Refreshed) }
	baseline := st.Before.IsZero()
	if s := p.source(r.Source); s != nil {
		baseline = first(s)
	} else {
		baseline = baseline || slices.ContainsFunc(r.Refs, func(id string) bool { // a suggestion is no newer than that
			x := p.record(id)
			return x != nil && p.source(x.Source) != nil && first(p.source(x.Source))
		})
	}
	switch {
	case st.Refreshed.IsZero() || baseline || p.repeats(r):
	case r.First.Equal(st.Refreshed):
		return isNew
	case r.Changed.Equal(st.Refreshed):
		return isChanged
	}
	return notNews
}

// same is true for one request that stands on the boards of two checkouts of one
// project, in exactly the same words and with the same date in them, if any.
func (r *Record) same(x *Record) bool {
	return r != x && r.Same != "" && r.Same == x.Same && r.Source != x.Source && r.Due.Equal(x.Due) && r.DueBy == x.DueBy
}

// repeats says that another board of the project already had this request, so
// that it is here too is no news.
func (p *Project) repeats(r *Record) bool {
	return r.Same != "" && slices.ContainsFunc(p.Records, func(x *Record) bool {
		return r.same(x) && x.Settled == "" && (x.First.Before(r.First) || x.First.Equal(r.First) && x.ID < r.ID)
	})
}

// pager arranges the state for one moment.
type pager struct {
	*State
	app     *App
	now     time.Time
	loc     *time.Location
	trouble map[string]string // by source, why it cannot be used right now
	words   map[*Record]word
	copies  map[*Record][]*Record // the same request on other boards
	of      map[*Record]*Record   // what stands for a record on the lists
	view    View
}

func (a *App) pager(st *State, now time.Time) *pager {
	g := &pager{State: st, app: a, now: now, loc: now.Location(), trouble: map[string]string{}, words: map[*Record]word{}, copies: map[*Record][]*Record{}, of: map[*Record]*Record{}}
	for _, p := range st.Projects {
		for _, s := range p.Sources {
			if why := s.verify(a.host()); why != "" {
				g.trouble[s.ID] = why
			}
		}
		for _, r := range p.Records {
			g.words[r] = p.word(r)
		}
	}
	g.arrange()
	return g
}

// View is what the page shows now. It reads no source.
func (a *App) View() (v View, err error) {
	err = a.with(func(f *folder, st *State) error {
		v = a.pager(st, a.now()).view
		return nil
	})
	return v, err
}

func (g *pager) find(id string) *Row {
	for _, p := range g.view.Projects {
		for _, row := range p.Rows {
			if row.ID == id {
				return row
			}
		}
	}
	return nil
}

// ---- how much a record matters now ----

type item struct {
	p     *Project
	r     *Record
	score int
	since time.Time
}

// Ranks, lower first. Each step is worth ten, and a record that is no news is
// put back by one and a half. A board only says what stood there on its date, so
// its requests come after what is known to be going on.
const (
	rankDue = iota
	rankDecide
	rankCheck
	rankBlocked
	rankNeed
	rankQuestion

	unsure = 80 // added if it is in doubt or old, which is more than any other score
)

// reached reports whether the moment of a record has come. A day has come when
// it starts, and a deadline of a day passes when it ends.
func (r *Record) reached(now time.Time) bool {
	due := r.Due
	if r.DueDay && r.DueBy == Deadline {
		due = due.AddDate(0, 0, 1)
	}
	return !r.Due.IsZero() && !due.After(now)
}

func (g *pager) close(r *Record) bool {
	return !r.Due.IsZero() && r.DueBy == Deadline && r.Due.Sub(g.now) <= soon
}

// doubt says why a record may no longer hold, or "".
func (g *pager) doubt(p *Project, r *Record) string {
	switch s := p.source(r.Source); {
	case r.Settled == Recorded:
		return ""
	case !r.Gone.IsZero() && r.Part == board:
		return "It is no longer on the board. That does not say it was done."
	case !r.Gone.IsZero() && r.Part == reports && r.Note != "":
		return "The report no longer asks for this. " + r.Note
	case !r.Gone.IsZero() && r.Part == reports && r.State == reworded: // what else there is to say follows
		return "The report no longer asks for this."
	case !r.Gone.IsZero() && r.Part == reports:
		return "The report no longer asks for this, and no answer is recorded."
	case !r.Gone.IsZero():
		return "It is no longer in the conversation. That does not say it was settled."
	case r.Settled == Likely:
		return "A newer record suggests that this is settled. It was reported, and not verified."
	case r.Unchecked && s != nil && s.Lost:
		return "The conversation file was replaced since, or lost a part, so this cannot be checked."
	case r.Unchecked && s != nil && !s.Good.IsZero():
		why, _ := g.gap(s)
		return upper(cmp.Or(why, r.Part+" not checked in full")) + ". It said this on " + g.stamp(r.Last) + "."
	case r.Unchecked:
		return "A record that it rests on could not be checked this time."
	case s != nil && g.trouble[s.ID] != "":
		return "Its source cannot be checked right now. " + g.trouble[s.ID]
	case (r.Kind == Decision || r.Kind == Question) && r.Note != "":
		return r.Note
	}
	list := []*Record{r}
	if r.derived() { // it is no more certain than what it rests on
		for _, id := range r.Refs {
			list = append(list, p.record(id))
		}
	}
	for _, x := range list {
		if x == nil {
			continue
		}
		if at, by, yes := p.overtaken(x); yes && !at.IsZero() {
			return by + " (" + g.stamp(at) + ") was left out, and could change this."
		} else if yes {
			return "Part of the conversation is missing, and could change this."
		}
	}
	if r.Kind == Ask && r.Replied {
		return "A user message came after this. It is not known if that settles it."
	}
	return ""
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// stale says why the board of a record may be out of date, or "".
func (g *pager) stale(p *Project, r *Record) string {
	s := p.source(r.Source)
	if s == nil || r.Part != board {
		return ""
	}
	return s.outdated(g.now, g.loc)
}

func (s *Source) outdated(now time.Time, loc *time.Location) string {
	if s.Board == "" {
		return ""
	}
	day, err := time.ParseInLocation(time.DateOnly, s.Board, loc)
	if err != nil {
		return ""
	}
	name := "The board is dated " + day.Format("Jan 2")
	switch {
	case s.Git.Newest.After(day.AddDate(0, 0, 3)):
		return name + ", and the repository moved since. It may be out of date."
	case now.Sub(day) > oldBoard:
		return name + ". It may be out of date."
	}
	return ""
}

// open is true for what waits, and for what only seems to be settled. Nothing closes
// by itself but a question that Deck has an answer to.
func (r *Record) open() bool {
	if r.Settled != Likely {
		return r.waits()
	}
	x := *r
	x.Settled = ""
	return x.waits()
}

// weigh places a record among those that wait, or leaves it out.
func (g *pager) weigh(p *Project, r *Record) (int, bool) {
	if g.conceal(p, r) || g.moot(p, r) || !r.open() || g.words[r].closed {
		return 0, false
	}
	rank := map[Kind]int{Decision: rankDecide, Ask: rankDecide, Need: rankNeed, Check: rankCheck, Direction: rankCheck, Blocker: rankBlocked, Question: rankQuestion, FollowUp: rankDue, Hold: rankDue, Deadline: rankDue}[r.Kind]
	early, now := 0, r.reached(g.now) || g.close(r)
	switch {
	case now && !r.DueDay:
		rank = rankDue
	case now: // a mere date is no alarm, but it goes before what has none
		if rank == rankDue {
			rank = rankCheck
		}
		rank, early = min(rank, rankCheck), 5
	case r.State == againstHold:
		rank = rankDecide
	case r.DueBy == FollowUp, r.Kind == FollowUp, r.Kind == Hold, r.Kind == Deadline:
		return 0, false // not yet, or it only limits what may be done
	}
	back := g.words[r].why != ""
	score := 10*rank - early
	if g.doubt(p, r) != "" || !back && g.stale(p, r) != "" {
		score += unsure
	}
	if !g.dueNow(r) && !back && g.news(p, r) == notNews {
		score += 15
	}
	return score, true
}

// group orders a list of one project, in which one request on two boards is one
// thing. The surest copy stands for it, with the others beside it, and it has
// waited since the first of them did.
func (g *pager) group(list []item) (out []item) {
	// Of the same request on several boards, the newest one speaks for all.
	slices.SortStableFunc(list, func(a, b item) int {
		return cmp.Or(a.score-b.score, b.r.At.Compare(a.r.At), strings.Compare(a.r.ID, b.r.ID))
	})
	for _, it := range list {
		i := slices.IndexFunc(out, func(x item) bool { return x.r.same(it.r) })
		if i < 0 {
			out = append(out, it)
			continue
		}
		g.of[it.r] = out[i].r
		if g.copies[out[i].r] = append(g.copies[out[i].r], it.r); it.since.Before(out[i].since) {
			out[i].since = it.since
		}
	}
	order(out)
	return out
}

func order(list []item) {
	slices.SortStableFunc(list, func(a, b item) int {
		return cmp.Or(a.score-b.score, a.since.Compare(b.since), strings.Compare(a.r.Source, b.r.Source), a.r.N-b.r.N, strings.Compare(a.r.ID, b.r.ID))
	})
}

// standing is true for a board request without a time that has come. If there are
// many of them, they are a list to go through and not as many urgent things.
func (g *pager) standing(r *Record) bool {
	return r.Kind == Need && !r.reached(g.now) && !g.close(r)
}

// apart splits off the standing requests if there are many. A few new ones in one
// project stay with the rest, but not all of a board that was written again.
func (g *pager) apart(list []item) (now, board []item) {
	if count(list, func(it item) bool { return g.standing(it.r) }) <= maxFew {
		return list, nil
	}
	fresh := func(it item) bool {
		return g.standing(it.r) && (g.words[it.r].why != "" || g.latest(it.p, it.r) != notNews)
	}
	added := map[*Project]int{}
	for _, it := range list {
		if fresh(it) {
			added[it.p]++
		}
	}
	for _, it := range list {
		if g.standing(it.r) && !(fresh(it) && added[it.p] <= maxTop) {
			board = append(board, it)
		} else {
			now = append(now, it)
		}
	}
	return now, board
}

// latest is the news of a request, or of a copy of it on another board.
func (g *pager) latest(p *Project, r *Record) news {
	n := g.news(p, r)
	for _, x := range g.copies[r] {
		if n == notNews {
			n = g.news(p, x)
		}
	}
	return n
}

// dropped is true for a question that its report does not ask any more. A date in it is
// not named then, because nothing is due.
func (r *Record) dropped() bool {
	return r.Section > 0 && !r.Gone.IsZero()
}

// dueNow is true if the moment came since the check before.
func (g *pager) dueNow(r *Record) bool {
	return !r.dropped() && r.reached(g.now) && !g.Before.IsZero() && !r.reached(g.Before)
}

// conceal is true for words from a conversation whose permission does not fit right
// now, and for a check that repeats them.
func (g *pager) conceal(p *Project, r *Record) bool {
	hidden := func(r *Record) bool {
		s := p.source(r.Source)
		return s != nil && s.Kind == conversation && g.trouble[s.ID] != ""
	}
	return hidden(r) || r.derived() && slices.ContainsFunc(r.Refs, func(id string) bool { x := p.record(id); return x == nil || hidden(x) })
}

// moot is true for a check that the owner's own words have ended, also before the next
// check looks at it again.
func (g *pager) moot(p *Project, r *Record) bool {
	if !r.derived() || len(r.Refs) != 2 {
		return false
	}
	of, against := p.record(r.Refs[0]), p.record(r.Refs[1])
	return of != nil && against != nil && p.moot(r.State, of, against)
}

// since is how long a record has waited, as far as this knows.
func (r *Record) since() time.Time {
	if !r.At.IsZero() && r.At.Before(r.First) {
		return r.At
	}
	return r.First
}

// first takes the top of a list. One project gets two places at most, unless no other
// project has anything.
func first(list []item) (top []item) {
	per := map[*Project]int{}
	for _, limit := range []int{perProject, maxTop} {
		for _, it := range list {
			if len(top) < maxTop && per[it.p] < limit && !slices.ContainsFunc(top, func(x item) bool { return x.r == it.r }) {
				top, per[it.p] = append(top, it), per[it.p]+1
			}
		}
	}
	return top
}

// ---- the page ----

func (g *pager) arrange() {
	g.view = View{Date: g.now.Format(time.DateOnly), Projects: []*ProjectView{}}
	if !g.Refreshed.IsZero() {
		at := g.Refreshed.In(g.loc)
		g.view.Check, g.view.Clock = at.Format(time.DateOnly), at.Format("15:04")
	}
	// What speaks against an earlier word is shown with that item, and not twice. It
	// stands for itself if that item is on no list.
	for _, p := range g.Projects {
		for _, r := range p.Records {
			if x := g.words[r].newer; x != nil {
				if _, listed := g.weigh(p, r); listed {
					g.of[x] = r
				}
			}
		}
	}
	var waiting []item
	score := map[*Record]int{}
	for _, p := range g.Projects {
		var own []item
		for _, r := range p.Records {
			if n, ok := g.weigh(p, r); ok && g.of[r] == nil {
				own = append(own, item{p, r, n, r.since()})
			}
		}
		own = g.group(own)
		var later []item // what comes up is grouped too, so that it stands there once
		for _, r := range p.Records {
			if g.ahead(p, r) && g.of[r] == nil {
				later = append(later, item{p, r, 0, r.since()})
			}
		}
		g.group(later)
		waiting = append(waiting, own...)
	}
	order(waiting)
	var sure []item
	place := map[*Record]int{}
	for i, it := range waiting {
		if place[it.r], score[it.r] = i, it.score; it.score < unsure && !g.copied(it.r) {
			sure = append(sure, it)
		}
	}
	now, onBoard := g.apart(sure)
	band := map[*Record]string{}
	for _, it := range onBoard {
		band[it.r] = "board"
	}
	for _, it := range first(now) {
		band[it.r] = "first"
	}
	for _, p := range g.Projects {
		v := &ProjectView{ID: p.ID, Name: p.Name, Color: p.Color, Rows: []*Row{}, Acts: []ActView{}}
		for _, s := range p.Sources {
			if s.Kind == conversation {
				v.Lead, v.Hidden = opaque(s.ID), g.trouble[s.ID] != ""
			}
		}
		g.view.Projects = append(g.view.Projects, v)
		for _, r := range p.Records {
			if g.conceal(p, r) || g.moot(p, r) {
				continue
			}
			row := g.row(p, r)
			if n, ok := score[r]; ok {
				row.Order, row.Band = place[r], band[r]
				switch {
				case g.copied(r):
					row.Group = inCopied
				case n < unsure:
					row.Group = inNeed
				default:
					row.Group = inUnclear
				}
			}
			row.FYI = row.Group == "" && row.Of == "" && (row.News != "" || g.ahead(p, r) ||
				(r.Kind == Outcome || r.Kind == Correction) && r.Settled == "" && r.Gone.IsZero() && r.At.After(g.now.Add(-keep)))
			g.finish(row, v)
			v.Rows = append(v.Rows, row)
		}
		v.Rows = append(v.Rows, g.elsewhere(p, v)...)
		v.Rows = append(v.Rows, g.cover(p, v))
		for _, a := range p.counting() {
			item := p.current(a.Item)
			if x := p.record(item); a.Bare || x != nil && g.conceal(p, x) || x == nil && v.Hidden || a.Kind == Copy && g.quotes(p, a) {
				continue
			}
			at := a.At.In(g.loc)
			on := []string{}
			for _, s := range a.On {
				on = append(on, p.current(s.ID))
			}
			v.Acts = append(v.Acts, ActView{ID: a.id(), N: a.N, Item: item, On: on, Kind: a.Kind, Said: a.label(), Date: at.Format(time.DateOnly), Clock: at.Format("15:04"), Tick: at.Format(tick), Title: a.Title, Note: a.Note, Text: a.Text, Intent: a.Intent, Last: p.last(a)})
		}
	}
}

// current is the id that a record has now, if its words changed since.
func (p *Project) current(id string) string {
	if p.record(id) == nil {
		for _, r := range p.Records {
			if slices.Contains(r.Earlier, id) {
				return r.ID
			}
		}
	}
	return id
}

// quotes is true for a message that could repeat words that must not be shown right now.
func (g *pager) quotes(p *Project, a *Act) bool {
	return slices.ContainsFunc(a.Near, func(id string) bool { x := p.record(p.current(id)); return x != nil && g.conceal(p, x) })
}

// together lists what else was closed with a record by one act, and opens with it. What
// cannot be shown right now is not part of that.
func (g *pager) together(p *Project, r *Record) (out []*Record) {
	w := g.words[r]
	if !w.closed {
		return nil
	}
	for _, s := range w.state.On {
		if x := p.record(s.ID); x != nil && x != r && g.words[x].closed && g.words[x].state == w.state && !g.conceal(p, x) {
			out = append(out, x)
		}
	}
	return out
}

// label names an act in the timeline.
func (a *Act) label() string {
	switch {
	case a.Kind == Fix:
		return "You corrected"
	case a.Kind == Open:
		return "You reopened"
	case a.Kind == Copy:
		return "You copied"
	case a.Sure:
		return "You confirmed"
	case a.Type.limits():
		return "You lifted"
	}
	return "You said done"
}

// ahead is true for what comes up at a time that is still to come.
func (g *pager) ahead(p *Project, r *Record) bool {
	_, waits := g.weigh(p, r)
	return !waits && !g.conceal(p, r) && r.waits() && !g.words[r].closed && r.Gone.IsZero() && r.Due.After(g.now)
}

// copied is true until the next check, because Thread cannot see what became of a
// message that it did not send.
func (g *pager) copied(r *Record) bool {
	w := g.words[r]
	return w.last != nil && w.last.Kind == Copy && !w.closed && !g.Refreshed.After(w.last.At)
}

// behind is true for something that is closed here and open on its board. A message
// about it hides that until the next check.
func (g *pager) behind(r *Record) bool {
	w := g.words[r]
	return w.closed && r.Who == Board && r.Kind != Outcome && r.Gone.IsZero() && !w.state.Sure && !g.told(r, w.state)
}

func (g *pager) told(r *Record, since *Act) bool {
	for _, p := range g.Projects {
		for _, a := range p.counting() {
			if a.Kind == Copy && a.N > since.N && !g.Refreshed.After(a.At) && (a.names(r) || slices.Contains(a.Told, stand(r))) {
				return true
			}
		}
	}
	return false
}

var kindWords = map[Kind]string{
	Need: "Needs you", Decision: "Decision", Question: "Question", Ask: "Lead asks", FollowUp: "Follow-up", Deadline: "Deadline", Hold: "Hold", Intent: "User message",
	Blocker: "Blocked", Direction: "Drift?", Check: "Check", Unverified: "Not verified", Outcome: "Reported done", Correction: "Lead corrected", Card: "On the board", Said: "Message",
}

var firstSentence = regexp.MustCompile(`^(\S+(?:\s+\S+)+?\pL{3,}[.?!…])\s+["“‘(]?[\p{Lu}\d]`)

// heading is the first sentence of an entry. The page quotes the whole of it below.
func heading(s string) string {
	if m := firstSentence.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if !strings.HasSuffix(s, "..") {
		s = strings.TrimSuffix(s, ".")
	}
	return s
}

const tick = "15:04:05.000000"

// row is one record as it stands now.
func (g *pager) row(p *Project, r *Record) *Row {
	w := g.words[r]
	out := &Row{ID: r.ID, Type: r.Kind, Kind: kindWords[r.Kind], From: map[string]string{Report: "Deck report"}[r.Who], Title: heading(r.Title), Nearby: r.Nearby, Refs: slices.Clone(r.Refs), Was: r.Earlier, p: p, r: r}
	out.From = cmp.Or(out.From, r.Who)
	if s := p.source(r.Source); s != nil && s.Kind != conversation && p.several(s.Kind) {
		out.Place = filepath.Base(s.Path) // the name that it has in Deck
		if s.Kind == checkout {
			out.Place = s.Label
		}
	}
	if !r.At.IsZero() {
		if r.Day {
			out.Date = r.At.UTC().Format(time.DateOnly)
		} else {
			at := r.At.In(g.loc)
			out.Date, out.Clock, out.Tick = at.Format(time.DateOnly), at.Format("15:04"), at.Format(tick)
		}
	}
	if q := r.words(); q != out.Title {
		out.Quote = q
	}
	if r.Kind == Card {
		out.Kind = map[string]string{"now": "In progress", "next": "Next", "later": "Later", "frozen": "Frozen"}[r.State]
	}
	if x := g.of[r]; x != nil {
		out.Of = x.ID
		out.Refs = append(out.Refs, x.ID)
	}
	doubt, stale := g.doubt(p, r), g.stale(p, r)
	switch {
	case w.closed:
		out.Group, out.Kind, out.Fixed = inAway, w.state.label(), w.state.Kind == Fix
	case r.Settled == Recorded:
		out.Kind = "Answered"
	case r.Settled == Likely:
		out.Kind = "Likely settled"
	case r.waits() && !r.Due.IsZero() && !r.dropped():
		switch reached := r.reached(g.now); {
		case reached && r.DueBy == Deadline:
			out.Kind = "Deadline passed"
		case reached && r.DueDay:
			out.Kind = "Date reached"
		case reached:
			out.Kind = "Due now"
		case r.DueBy == Deadline:
			out.Kind = "Deadline"
		default:
			out.Kind = "Follow-up"
		}
	}
	if !w.closed && r.Kind != Said {
		switch change := g.latest(p, r); {
		case w.why != "":
			out.News = "Back"
		case g.dueNow(r) && r.waits(), change == isNew:
			out.News = "New"
		case change == isChanged:
			out.News = "Changed"
		}
	}
	var why []string
	say := func(s string) {
		if s != "" && s != r.Title && !slices.Contains(why, s) {
			why = append(why, s)
		}
	}
	say(w.why)
	if w.newer != nil && g.conceal(p, w.newer) {
		say("Its words cannot be shown now, because the conversation cannot be used.")
	}
	if r.open() || r.Settled == Recorded {
		say(doubt)
		say(stale)
	}
	other := r.State == reworded && r.Settled == ""
	if other {
		say(otherWords)
	}
	if !other || r.Gone.IsZero() {
		say(g.why(r))
	}
	if w.last != nil && w.last.Kind == Copy && !w.closed && !g.copied(r) {
		say("You copied a message about this on " + w.last.At.In(g.loc).Format("Jan 2") + ". Thread does not see if it was sent.")
	}
	if r.Was != "" && !r.Changed.IsZero() && !other { // it would seem to be what was answered
		say("It said before: “" + r.Was + "”")
	}
	say(r.Detail)
	if r.Settled != Recorded {
		say(r.Note)
	}
	if r.Cut > 0 {
		say(plural(r.Cut, "part of this message is", "parts of this message are") + " not shown.")
	}
	if len(why) > 0 {
		out.Why, out.Lines = why[0], why[1:]
	}
	for _, x := range g.together(p, r) {
		name := "“" + heading(x.Title) + "”"
		if out.Place != "" && x.Explicit() {
			name += " of " + p.source(x.Source).Label
		}
		out.Lines = append(out.Lines, "Closed together with "+name+". They open again together.")
	}
	for _, x := range g.copies[r] {
		line := "The same words are on the board of " + p.source(x.Source).Label + ", so they count once."
		if r.At.Before(x.At) {
			line = "The same words are on the board of " + p.source(x.Source).Label + ", which is newer. They count once."
		}
		out.Lines, out.Refs = append(out.Lines, line), append(out.Refs, x.ID)
	}
	if w.newer != nil && !g.conceal(p, w.newer) {
		out.Newer, out.Refs = w.newer.ID, append(out.Refs, w.newer.ID)
	}
	if w.note != nil {
		out.Note, out.Keep = w.note.Note, w.note.Keep
	}
	if (r.Kind == Decision || r.Kind == Question) && r.Settled == "" && r.Gone.IsZero() && !r.Unchecked && !r.Stale && g.app.Report != nil {
		if s := p.source(r.Source); s != nil && g.trouble[s.ID] == "" {
			folder := s.Path
			if s.Kind == checkout {
				folder = filepath.Join(folder, ".harness")
			}
			out.Deck = g.app.Report(folder, r.Run, r.Section, r.Asked)
		}
	}
	return out
}

// why is one plain sentence on what a record is, and what it is not.
func (g *pager) why(r *Record) string {
	reached, by := r.reached(g.now), r.DueBy
	if r.dropped() {
		by = ""
	}
	switch {
	case r.Settled == Recorded:
		return r.Note
	case by == FollowUp && reached && r.Kind == Hold:
		return "The time in this message has come. That alone does not lift the hold."
	case by == FollowUp && reached:
		return "The time set for this has come. That is a reminder, not a permission."
	case by == Deadline && reached:
		return "It was due " + g.due(r) + ". Nothing here says if it was met."
	case by == Deadline && r.waits():
		return "It is due " + g.due(r) + "."
	case by == FollowUp && r.Kind == Hold && r.waits():
		return "Nothing read here lifts it. It comes up again " + g.due(r) + "."
	case by == FollowUp && r.waits():
		return "It comes up again " + g.due(r) + "."
	}
	covered := ""
	if len(r.Refs) > 0 && r.Settled == "" {
		covered = "A result may already cover it, so compare the linked record first."
	}
	switch r.Kind { // only what the label does not say already
	case Need:
		return cmp.Or(covered, "The board lists it under Needs you.")
	case Decision, Question:
		if r.Section > 0 && r.Note != "" { // it is not that simple
			return cmp.Or(covered, r.Note)
		}
		if r.State == reworded {
			return covered
		}
		return join("No answer is recorded in Deck.", covered)
	case Ask:
		return cmp.Or(covered, "The lead asked for it in the conversation.")
	case Hold:
		if r.Replied {
			return "A later user message is about this too."
		}
		return "Nothing read here lifts it."
	case Intent:
		return "It may be a limit or a wish, and gives no permission."
	case Blocker:
		if r.Part == board {
			return "The board says so."
		}
		return join("The lead reported it.", covered)
	case Direction:
		return "The report says so itself."
	case Check:
		return r.Detail
	case Outcome:
		return "The " + strings.ToLower(r.Who) + " says so. Nothing here verifies it."
	case Correction:
		return "The lead took something back."
	case Unverified:
		return "The board lists it as not verified."
	case Card:
		return "A plan on the board, and not a delivery."
	}
	return ""
}

// finish says what can be done with a row, and binds that to exactly what it shows.
func (g *pager) finish(row *Row, v *ProjectView) {
	p, r, w := row.p, row.r, g.words[row.r]
	message := "Message agent"
	if v.Lead != "" {
		message = "Message lead"
	}
	row.Can = map[string]string{}
	row.on = []Stand{stand(r)}
	shown := []*Record{r}
	add := func(x *Record) {
		if x != nil && !slices.Contains(shown, x) {
			shown, row.on = append(shown, x), append(row.on, stand(x))
		}
	}
	if w.closed { // what was closed together opens together
		for _, x := range g.together(p, r) {
			add(x)
		}
	} else {
		for _, x := range g.copies[r] {
			add(x)
		}
		if w.newer != nil && !g.conceal(p, w.newer) { // nobody can close what is not shown
			add(w.newer)
		}
	}
	question := r.Kind == Decision || r.Kind == Question
	switch waits := r.open(); {
	case waits && !r.Kind.limits():
		row.Sides = []string{"It no longer needs me", "It still needs me"}
	case r.Kind == Card:
		row.Sides = []string{"It is no longer planned", "It is still planned"}
	case r.Kind.limits():
		row.Sides = []string{"It no longer applies", "It still applies"}
	}
	if row.Of == "" {
		row.Sure = !w.closed && w.why == "" && (r.Kind == Outcome || r.Kind == Correction || r.Settled == Recorded)
		switch {
		case w.closed:
			row.Can["b"] = "Bring it back"
		case w.why != "" && w.state.Kind == Done && !w.state.Sure && !r.Kind.limits():
			row.Can["d"] = "Still done"
		case row.Sure:
			row.Can["d"] = "Confirm"
		case r.Kind.limits(), r.Kind == Said && r.Who == User:
			row.Can["d"] = "No longer applies"
		default:
			row.Can["d"] = "Done"
		}
		if row.Can["e"] = "Correct"; w.note != nil {
			row.Can["e"] = "Edit note"
		}
		if !w.closed || !question {
			row.Can["r"] = message
		}
		if row.Deck != "" {
			row.Can["o"] = "Answer in Deck"
		}
	}
	parts := []string{p.Sources[0].Enrolled} // a page from before a removal shows nothing that counts
	for _, x := range shown {
		parts = append(parts, x.ID, x.Rev, x.words(), x.Nearby, fmt.Sprint(x.Cut, x.Gone.IsZero(), x.Settled, x.Again.UnixNano(), x.Due.Unix()))
		if x.dropped() { // nothing else names what is known of an answer to it
			parts = append(parts, x.State, x.Note)
		}
		if x.Part == conversation { // a new date of a board or a report is no news
			parts = append(parts, x.At.UTC().Format(time.RFC3339Nano))
		}
	}
	for _, id := range r.Refs {
		if x := p.record(id); x != nil {
			parts = append(parts, x.ID, x.Rev, x.words())
		}
	}
	for _, a := range w.acts { // not by number, because those begin again
		parts = append(parts, a.id())
	}
	row.Shown = digest(append(parts, fmt.Sprint(w.closed, w.why), row.Place)...)[:16]
}

// elsewhere lists what is closed here and still open on a board or in Deck.
func (g *pager) elsewhere(p *Project, v *ProjectView) (out []*Row) {
	list := func(id, from, one, many, why string, is func(*Record) bool) *Row {
		row := &Row{ID: id + "-" + p.ID, Group: inBehind, From: from, Kind: "Still open", Date: g.view.Date, Can: map[string]string{}, p: p}
		parts := []string{id}
		for _, x := range v.Rows {
			if r := x.r; r != nil && is(r) {
				row.Items = append(row.Items, Listed{ID: x.ID, Title: x.Title, Place: x.Place, Note: x.Note, Fixed: x.Fixed, Deck: x.Deck, Shown: x.Shown})
				row.Refs = append(row.Refs, x.ID) // a message names those that it is still about
				parts = append(parts, x.Shown)
			}
		}
		if len(row.Items) == 0 {
			return nil
		}
		row.Title, row.Why, row.Shown = plural(len(row.Items), one, many), why, digest(parts...)[:16]
		return row
	}
	if row := list("board", Board, "item you closed is still on the board", "items you closed are still on the board", "They stay closed here either way. Whoever works on the project can make the board match.", g.behind); row != nil {
		if len(row.Items) == 1 {
			row.Why = "It stays closed here either way. Whoever works on the project can make the board match."
		}
		row.Can["r"] = map[bool]string{true: "Message lead", false: "Message agent"}[v.Lead != ""]
		out = append(out, row)
	}
	if row := list("deck", "Deck report", "question you closed is still open in Deck", "questions you closed are still open in Deck", "Deck keeps waiting until you answer there.", func(r *Record) bool {
		return g.words[r].closed && (r.Kind == Decision || r.Kind == Question) && r.Settled == "" && r.Gone.IsZero() && !r.Stale
	}); row != nil {
		if i := slices.IndexFunc(row.Items, func(x Listed) bool { return x.Deck != "" }); i >= 0 {
			row.Deck, row.Can["o"] = row.Items[i].Deck, "Answer in Deck"
		}
		out = append(out, row)
	}
	return out
}

// cover says what was read of a project, and what is known to be missing.
func (g *pager) cover(p *Project, v *ProjectView) *Row {
	var gaps []string
	for _, s := range p.Sources {
		v.Read = append(v.Read, g.source(s))
		// Even an intentional omission can hide a reply.
		if why, _ := g.gap(s); why != "" {
			if m := s.Missing; s.Kind == conversation && !g.unread(s) && m.User+m.Lead > 0 {
				left := plural(m.User+m.Lead, "message omitted", "messages omitted")
				if why = left + ", " + why; !m.UserNewer && !m.LeadNewer && !s.Partial {
					why = left
				}
			}
			gaps = append(gaps, why)
		}
	}
	if !p.hasDeck() {
		v.Read[0].Notes = append(v.Read[0].Notes, "Reports in Deck's own folder are not read. To include them, add this project again with --deck-reports and its name in Deck.")
	}
	if v.Lead == "" { // its owner chose that, so nothing is missing
		v.Read[0].Notes = append(v.Read[0].Notes, "No conversation with a lead is read. To include one, add this project again with --conversation and its id.")
	}
	if v.Bare = !g.Refreshed.IsZero() && len(gaps) == 0 && len(p.Records) == 0 && !slices.ContainsFunc(p.Sources, func(s *Source) bool {
		return s.Kind == conversation || s.Board != ""
	}); v.Bare {
		gaps = append(gaps, "no board and no recent report found")
	}
	if p.Aged.Open > 0 {
		gaps = append(gaps, plural(p.Aged.Open, "unresolved item aged out", "unresolved items aged out"))
	}
	if g.Refreshed.IsZero() {
		gaps = []string{"not checked yet"}
	}
	v.Limit = upper(strings.Join(gaps, ". "))
	row := &Row{ID: "cover-" + p.ID, Group: inCover, Title: cmp.Or(v.Limit, "Sources checked"), Can: map[string]string{}, p: p}
	for _, s := range p.Sources {
		if why := s.outdated(g.now, g.loc); why != "" && row.Old == "" {
			if row.Old = why; p.several(checkout) {
				row.Place = s.Label
			}
			row.Can["r"] = map[bool]string{true: "Message lead", false: "Message agent"}[v.Lead != ""]
		}
	}
	last := ""
	for _, a := range p.counting() {
		if a.Item == row.ID {
			last = a.id()
			row.Lines = []string{"You copied a message about the board on " + a.At.In(g.loc).Format("Jan 2") + "."}
		}
	}
	row.Shown = digest(p.Sources[0].Enrolled, row.ID, row.Title, row.Old, last)[:16]
	return row
}

// several says that a project has more than one of a kind, so that each has to be named.
func (p *Project) several(kind string) bool {
	return count(p.Sources, func(s *Source) bool { return s.Kind == kind }) > 1
}
