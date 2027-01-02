package thread

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"
)

// What the owner can say. Each is one dated record of its own. None of them edits a
// board, a report, an answer or a conversation.
const (
	Done = "done" // it needs nothing any more, or a reported result is right
	Fix  = "fix"  // what is actually true, in the owner's words
	Open = "open" // it needs something after all
	Copy = "copy" // a message about it was copied
	Undo = "undo" // takes one act back
)

const (
	maxActs = 1000 // in one project
	maxNote = 2000 // characters
	maxCopy = 12000
)

// Act is one thing the owner did.
type Act struct {
	N    int       `json:"n"`
	Key  string    `json:"key"` // the page's own name for one press, so a second try is no second act
	At   time.Time `json:"at"`
	Last time.Time `json:"last"` // the check that the page showed, which may be older than one that ran just then
	Seen time.Time `json:"seen"` // when the sources of what was on the screen were read
	Kind string    `json:"kind"`
	Item string    `json:"item"`           // the record it is about, or the id of a list or of the coverage
	On   []Stand   `json:"on,omitempty"`   // that record as it stood, its copies, and what was shown against it
	Told []Stand   `json:"told,omitempty"` // of a message, the closed items it says something about
	Near []string  `json:"near,omitempty"` // the records whose words its title or its message can repeat
	Of   int       `json:"of,omitempty"`   // the act that an undo takes back
	Left time.Time `json:"left,omitzero"`  // when an item that it is about left the lists, once its record is gone

	Type   Kind   `json:"type,omitempty"` // of that record
	Keep   bool   `json:"keep,omitempty"` // a correction that leaves the item open
	Sure   bool   `json:"sure,omitempty"` // a result that was confirmed
	Intent string `json:"intent,omitempty"`

	// Text, which goes seven days after the item left the lists.
	Title string `json:"title,omitempty"`
	Note  string `json:"note,omitempty"`
	Text  string `json:"text,omitempty"`
	Bare  bool   `json:"bare,omitempty"` // it went
}

// Stand is a record exactly as it stood.
type Stand struct {
	ID   string `json:"id"`
	Rev  string `json:"rev"`
	Of   string `json:"of"` // its source, so that withdrawing that takes the act along
	Part string `json:"part,omitempty"`

	Asked string `json:"asked,omitempty"` // of a question, see Record
}

func stand(r *Record) Stand { return Stand{r.ID, r.Rev, r.Source, r.Part, r.Asked} }

// closes says that the act takes its item off the lists.
func (a *Act) closes() bool { return a.Kind == Done || a.Kind == Fix && !a.Keep }

// said is that act in words, to begin a sentence about it.
func (a *Act) said() string {
	switch {
	case a.Kind == Fix:
		return "You corrected this"
	case a.Sure:
		return "You confirmed this"
	case a.Type.limits():
		return "You said this no longer applied"
	}
	return "You said this was done"
}

// id names an act for the page. Numbers begin again once everything was removed, and a
// page from before that could then undo something else.
func (a *Act) id() string { return opaque(a.Key) }

func (a *Act) names(r *Record) bool {
	return slices.ContainsFunc(a.On, func(s Stand) bool { return s.ID == r.ID || slices.Contains(r.Earlier, s.ID) })
}

// counting lists the acts that were not taken back, oldest first.
func (p *Project) counting() []*Act {
	back := map[int]bool{}
	for _, a := range p.Acts {
		if a.Kind == Undo {
			back[a.Of] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(p.Acts), func(a *Act) bool { return a.Kind == Undo || back[a.N] })
}

// last says whether nothing that counts was said about the same thing after a.
func (p *Project) last(a *Act) bool {
	list := p.counting()
	i := slices.Index(list, a)
	return i >= 0 && !slices.ContainsFunc(list[i+1:], func(b *Act) bool {
		return b.Item == a.Item || slices.ContainsFunc(b.On, func(s Stand) bool { return slices.ContainsFunc(a.On, func(o Stand) bool { return o.ID == s.ID }) })
	})
}

// word is where an item stands with what the owner said about it.
type word struct {
	acts   []*Act  // all that count, oldest first
	last   *Act    // the latest of them
	note   *Act    // the latest correction since it was opened again
	state  *Act    // the latest that opened or closed it
	closed bool    // it is off the lists
	why    string  // the reason that it is back, although the owner had closed it
	newer  *Record // what was said after that, if it was something else
}

// word finds what the owner said about a record, and whether it still holds. It holds
// for exactly the record that was on the screen, and only until something newer speaks
// against it. A new date of a board is nothing newer.
func (p *Project) word(r *Record) (w word) {
	for _, a := range p.counting() {
		if !a.names(r) {
			continue
		}
		w.acts, w.last = append(w.acts, a), a
		switch {
		case a.Kind == Open:
			w.state, w.note = a, nil
		case a.Kind == Fix:
			w.state, w.note = a, a
		case a.Kind == Done:
			w.state = a
		}
	}
	state := w.state
	if state == nil || !state.closes() {
		return w
	}
	said := state.said()
	switch i := slices.IndexFunc(state.On, func(s Stand) bool { return s.ID == r.ID }); {
	case i < 0 || state.On[i].Rev != r.Rev && !state.agrees(r):
		w.why = said + " when it had other words, another state or another date."
		if r.Asked != "" {
			w.why = said + " when the question, its options or what is known of its answer was different."
		}
	case r.Again.After(state.Last):
		w.why = said + ". Its source dropped it, and then had it again."
	case r.Part == conversation && (r.Kind == Ask || r.Kind == Blocker) && r.At.After(state.Seen):
		w.why = said + ". The lead said it again after that."
	default:
		if w.newer = p.against(r, state); w.newer == nil {
			w.closed = true
			return w
		}
		w.why = said + ". Something newer speaks against that."
	}
	return w
}

// agrees says that a source changed to what the owner had said already: the board has
// a planned card as done too, or Deck has the owner's own answer. A result that says
// something else than the one that was confirmed does not agree.
func (a *Act) agrees(r *Record) bool {
	return r.Settled == Recorded || a.Kind == Done && a.Type == Card && r.Kind == Outcome
}

// against finds the newest failure about the same thing, or request for the same action,
// that came after an act, was not on the screen then and was not closed on its own.
func (p *Project) against(r *Record, act *Act) (found *Record) {
	opposes := func(x *Record) bool {
		return x.Kind == Blocker && contradicts(r.Title, x.Title) || x.Kind == Ask && sameAction(terms(r.Title), terms(x.Title))
	}
	for _, x := range p.Records {
		if x == r || !x.waits() || !x.Gone.IsZero() || !p.after(x, act) || r.same(x) || !opposes(x) ||
			slices.ContainsFunc(act.On, func(s Stand) bool { return s.ID == x.ID }) || p.settledBy(x) {
			continue
		}
		if found == nil || cmp.Or(x.At.Compare(found.At), strings.Compare(found.ID, x.ID)) > 0 {
			found = x
		}
	}
	return found
}

// after says that something was said after an act. Finding something old for the first
// time does not make it newer, and an old failure that is reported again is newer.
func (p *Project) after(x *Record, act *Act) bool {
	if x.Part == conversation && !x.At.IsZero() {
		return x.At.After(act.Seen)
	}
	s := p.source(x.Source) // it was read before without this, or it has a later date
	return x.First.After(act.Last) && (s == nil || x.First.After(s.First) || x.Day && x.At.UTC().Format(time.DateOnly) > act.Seen.Format(time.DateOnly))
}

// once says that the owner spoke about a record exactly as it stands. If it had other
// words since, that no longer counts, and the item does not close by itself.
func (p *Project) once(r *Record) bool {
	return slices.ContainsFunc(p.Acts, func(a *Act) bool { return slices.Contains(a.On, stand(r)) })
}

// moot says that a check has no point any more, because the owner closed what it rests
// on. A confirmed result does not end a hold that it may have gone against.
func (p *Project) moot(rule string, of, against *Record) bool {
	return p.closed(against) || (rule != againstHold || of.Kind == Card) && p.closed(of) || p.word(of).newer == against
}

// settledBy says that the owner closed this very record. It does not look for anything
// newer, so that two records cannot wait for each other.
func (p *Project) settledBy(r *Record) bool {
	list := p.counting()
	i := len(list) - 1
	for ; i >= 0 && (list[i].Kind == Copy || !list[i].names(r)); i-- {
	}
	return i >= 0 && list[i].closes() && slices.Contains(list[i].On, stand(r))
}

func (p *Project) closed(r *Record) bool { return p.word(r).closed }

// ---- how long the owner's words stay ----

// off is when the owner took a closed item off the lists: by closing it, or by taking
// back what had opened it again.
func (p *Project) off(r *Record, w word) time.Time {
	at := w.state.At
	for _, a := range p.Acts {
		if a.Kind == Undo && a.At.After(at) && slices.ContainsFunc(p.Acts, func(b *Act) bool { return b.N == a.Of && b.Kind != Copy && b.names(r) }) {
			at = a.At
		}
	}
	return at
}

// drop takes a record that left for good out of what was said, by all its ids and with
// all words that came from it. If it is ever said again, that is news. The owner's own
// note about it stays until seven days after the item left the lists.
func (p *Project) drop(ids []string, left time.Time) {
	is := func(s Stand) bool { return slices.Contains(ids, s.ID) }
	for _, a := range p.Acts {
		near := slices.ContainsFunc(a.Near, func(id string) bool { return slices.Contains(ids, id) })
		if near {
			a.Text = ""
		}
		if slices.ContainsFunc(a.On, is) {
			if a.On = slices.DeleteFunc(a.On, is); left.After(a.Left) {
				a.Left = left
			}
		}
		if slices.Contains(ids, a.Item) || near && a.Type == Check {
			a.Title, a.Bare = "", a.Note == ""
		}
	}
}

// fade removes the words of an act seven days after its item left the lists. Only the
// name and the revision of that item stay, so that it does not come back by itself.
func (p *Project) fade(now time.Time) {
	limit := now.Add(-keep)
	counts := map[int]bool{}
	for _, a := range p.counting() {
		counts[a.N] = true
	}
	back := map[int]time.Time{} // an act and its undo go together
	for _, a := range p.Acts {
		if a.Kind == Undo {
			back[a.Of] = a.At
		}
	}
	open := map[string]bool{} // on a list, or not off it for seven days yet
	for _, r := range p.Records {
		if w := p.word(r); w.closed && p.off(r, w).After(limit) || !w.closed && (r.Settled != Recorded || r.Changed.After(limit)) {
			open[r.ID] = true
			for _, id := range r.Earlier {
				open[id] = true
			}
		}
	}
	gone := map[int]bool{}
	p.Acts = slices.DeleteFunc(p.Acts, func(a *Act) bool {
		// A message about an item that is still open does not keep the words of a closed one.
		if !a.At.After(limit) && slices.ContainsFunc(a.Told, func(s Stand) bool { return p.record(p.current(s.ID)) == nil }) {
			a.Text = ""
		}
		if a.Kind == Undo || a.At.After(limit) || a.Left.After(limit) || back[a.N].After(limit) {
			return false
		}
		if slices.ContainsFunc(a.On, func(s Stand) bool { return open[s.ID] }) && counts[a.N] {
			return false
		}
		// An act that closes nothing has no use without its words, and neither has one
		// whose item was not seen for a long time.
		lost := !slices.ContainsFunc(a.On, func(s Stand) bool { return p.record(s.ID) != nil })
		if !counts[a.N] || !a.closes() || lost && a.At.Before(now.Add(-unread)) || len(a.On) == 0 {
			gone[a.N] = true
			return true
		}
		a.Title, a.Note, a.Text, a.Bare = "", "", "", true
		return false
	})
	// An undo is never left without what it took back, or the other way round.
	p.Acts = slices.DeleteFunc(p.Acts, func(a *Act) bool { return a.Kind == Undo && gone[a.Of] })
}

// ---- saying something ----

// Say is one press on the page.
type Say struct {
	Key    string `json:"key"`
	Item   string `json:"item"`
	Shown  string `json:"shown"` // the name of exactly what was on the screen
	Kind   string `json:"kind"`
	Keep   bool   `json:"keep"`
	Note   string `json:"note"`
	Text   string `json:"text"`
	Intent string `json:"intent"`
	Told   []Told `json:"told"`
}

// Told is a closed item that a message says something about, as it was shown.
type Told struct {
	ID    string `json:"id"`
	Shown string `json:"shown"`
}

// ErrStale means that nothing was saved, because the item is not what was shown.
var ErrStale = errors.New("this changed since it was shown, so nothing was saved. Look at it again")

type refusal string

func (r refusal) Error() string { return string(r) }

var verbs = map[string]string{Done: "d", Fix: "e", Open: "b", Copy: "r"}

// Say saves one act, if the item is still exactly what the page showed. It returns the
// number of the act. The same press again returns the same number.
func (a *App) Say(s Say) (n int, err error) {
	s.Note, s.Text = strings.TrimSpace(s.Note), strings.TrimSpace(s.Text)
	verb := verbs[s.Kind]
	switch {
	case verb == "" || len(s.Key) < 8 || len(s.Key) > 64 || len(s.Told) > maxRecords:
		return 0, refusal("the page asked for something that Thread does not know")
	case s.Kind == Fix && s.Note == "":
		return 0, refusal("write what is true, in your own words")
	case s.Kind == Copy && s.Text == "":
		return 0, refusal("the message is empty")
	case len([]rune(s.Note)) > maxNote || len([]rune(s.Text)) > maxCopy:
		return 0, refusal("that is too long")
	}
	err = a.with(func(f *folder, st *State) error {
		now := a.now()
		for _, p := range st.Projects {
			for _, x := range p.Acts {
				if x.Key == s.Key {
					n = x.N
					return errKnown
				}
			}
		}
		g := a.pager(st, now)
		row := g.find(s.Item)
		if row == nil || row.Shown != s.Shown {
			return ErrStale
		}
		if row.Can[verb] == "" {
			return refusal("that is not possible for this item")
		}
		act := &Act{Key: s.Key, Kind: s.Kind, Item: s.Item, Type: row.Type, On: row.on, Near: slices.Clone(row.Refs), Title: row.Title}
		for _, x := range row.on {
			act.Near = append(act.Near, x.ID)
		}
		switch s.Kind {
		case Done:
			act.Sure = row.Sure
		case Fix:
			act.Note, act.Keep = s.Note, s.Keep && len(row.Sides) > 0
		case Copy:
			act.Text, act.Intent = s.Text, checkIntent(s.Intent)
			for _, t := range s.Told {
				x := g.find(t.ID)
				if x == nil || x.p != row.p || x.r == nil || x.Shown != t.Shown || !g.behind(x.r) {
					return ErrStale
				}
				act.Told, act.Near = append(act.Told, stand(x.r)), append(act.Near, x.ID)
			}
		}
		if n, err = row.p.say(st, act, now); err != nil {
			return err
		}
		return a.put(f, st, now)
	})
	if errors.Is(err, errKnown) {
		err = nil
	}
	return n, err
}

var errKnown = errors.New("known")

func checkIntent(s string) string {
	if slices.Contains([]string{"reply", "question", "job"}, s) {
		return s
	}
	return ""
}

func (p *Project) say(st *State, a *Act, now time.Time) (int, error) {
	if len(p.Acts) >= maxActs {
		return 0, refusal("there is no room for more feedback on this project")
	}
	if l := len(p.Acts); l > 0 && !now.After(p.Acts[l-1].At) {
		now = p.Acts[l-1].At.Add(time.Millisecond) // the clock was set back, or two came at once
	}
	st.Acts++
	a.N, a.At, a.Last, a.Seen = st.Acts, now, st.Refreshed, st.Refreshed
	for _, s := range a.On { // nobody saw what came after the last read of that very source
		if r := p.record(s.ID); r != nil {
			if from := p.source(r.Source); from != nil && from.Good.Before(a.Seen) {
				a.Seen = from.Good
			}
		}
	}
	p.Acts = append(p.Acts, a)
	return a.N, nil
}

// Undo takes back one act by the name that the page has for it, if nothing was said
// about the same thing after it. It is an act of its own, and rewrites nothing.
func (a *App) Undo(id, key string) error {
	if len(key) < 8 || len(key) > 64 {
		return refusal("the page asked for something that Thread does not know")
	}
	return a.with(func(f *folder, st *State) error {
		for _, p := range st.Projects {
			for _, x := range p.Acts {
				switch {
				case x.id() != id || x.Kind == Undo:
					continue
				case slices.ContainsFunc(p.Acts, func(u *Act) bool { return u.Kind == Undo && u.Of == x.N }):
					return nil // it was taken back already
				case !p.last(x):
					return refusal("you said something newer about this, so undo that first")
				}
				if _, err := p.say(st, &Act{Key: key, Kind: Undo, Item: x.Item, Of: x.N}, a.now()); err != nil {
					return err
				}
				return a.put(f, st, a.now())
			}
		}
		return ErrStale
	})
}
