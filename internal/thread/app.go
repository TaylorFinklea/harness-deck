package thread

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// App is Thread in one private folder. Only Dir is required.
type App struct {
	Dir        string
	CentralDir string           // Deck's report folder, excluded from every checkout
	Read       ReadFunc         // nil if this build cannot read a conversation
	Now        func() time.Time // nil for the clock of this Mac
	Host       string           // empty for its own name
	Home       string           // empty for the owner's own

	// Report is the address of a question in Deck, if Deck has that very report from this
	// folder. Nil or an empty answer means that Thread offers no link. It is asked while
	// the state is locked, so it must not read a report. Run is a RunKey, and asked names
	// the question exactly as it was read, see checkoutsource.Question.
	Report func(folder, run string, section int, asked string) string
}

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now().Round(0)
	}
	return time.Now().Round(0)
}

func (a *App) host() string {
	if a.Host != "" {
		return a.Host
	}
	name, _ := os.Hostname()
	return name
}

// locked runs one change with the folder's lock held.
func (a *App) locked(f *folder, do func() error) error {
	unlock, err := f.lock(lockName, lockWait)
	if err != nil {
		return err
	}
	defer unlock()
	f.sweep()
	return do()
}

// with opens the folder and runs do on the saved state, without what is too old.
func (a *App) with(do func(f *folder, st *State) error) error {
	f, err := openFolder(a.Dir, false)
	if err != nil {
		return err
	}
	defer f.close()
	return a.locked(f, func() error {
		st, err := f.load()
		if err != nil {
			return err
		}
		st.prune(a.now())
		return do(f, st)
	})
}

func (a *App) put(f *folder, st *State, now time.Time) error {
	st.prune(now)
	st.keepApart(a.CentralDir)
	return f.save(st)
}

// keepApart notes where Deck's folder is, if that is inside a folder that is read here. It must
// not be read as a part of that, also after central_dir changed or a folder in it was taken back.
func (st *State) keepApart(central string) {
	for _, p := range st.Projects {
		for _, s := range p.Sources {
			if at, ok := inside(central, s.Path); ok && at == "." {
				central = "" // it was agreed to, and is read again once Deck's folder is another one
			}
		}
	}
	var roots []string
	for _, p := range st.Projects {
		for _, s := range p.Sources {
			if s.Kind == conversation {
				continue
			}
			for _, dir := range st.Apart {
				if below, err := filepath.Rel(s.Path, dir); err == nil && filepath.IsLocal(below) {
					roots = append(roots, dir)
				}
			}
			if below, ok := inside(central, s.Path); ok {
				roots = append(roots, filepath.Join(s.Path, below))
			}
		}
	}
	slices.Sort(roots)
	st.Apart = slices.Compact(roots)
}

// inside says where a folder really is below another one.
func inside(dir, of string) (string, bool) {
	top, err := os.Stat(of)
	if err != nil || dir == "" {
		return "", false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil { // there may be nothing in it yet
		if real, err = physical(dir); err != nil {
			return "", false
		}
	}
	dir = real
	for d := dir; ; d = filepath.Dir(d) {
		if info, err := os.Stat(d); err == nil && os.SameFile(info, top) {
			below, err := filepath.Rel(d, dir)
			return below, err == nil
		}
		if d == filepath.Dir(d) {
			return "", false
		}
	}
}

// Prepare makes the private folder, if there is none.
func (a *App) Prepare() error {
	f, err := openFolder(a.Dir, true)
	if err == nil {
		f.close()
	}
	return err
}

// Tidy removes saved text whose time is over, also if nobody opens Thread.
func (a *App) Tidy() error {
	return a.with(func(f *folder, st *State) error {
		was, err := readPrivate(f.dir, StateName, maxState)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if is, bad := json.Marshal(st); err != nil || bad != nil || bytes.Equal(was, is) {
			return cmp.Or(err, bad)
		}
		return f.save(st)
	})
}

// Check looks at an enrollment without saving or reading anything of it.
func (a *App) Check(e Enrollment) error {
	p, err := a.enroll(e)
	if err != nil {
		return err
	}
	if err = a.with(func(_ *folder, st *State) error { return st.room(p) }); errors.Is(err, errNone) {
		err = nil
	}
	return err
}

// Leaves lists what a project of this name reads now and would not read any more if it
// was added again like this. What is known of that, and was said about it, would go.
// Agreed names exactly that, for an owner who was shown the list and says yes.
func (a *App) Leaves(e Enrollment) (list []string, agreed string, err error) {
	p, err := a.enroll(e)
	if err != nil {
		return nil, "", err
	}
	err = a.with(func(_ *folder, st *State) error {
		for _, o := range st.Projects {
			if o.ID == p.ID {
				list, agreed = p.leaves(o)
			}
		}
		return nil
	})
	if errors.Is(err, errNone) {
		err = nil
	}
	return list, agreed, err
}

func (p *Project) leaves(old *Project) (list []string, agreed string) {
	var names []string
	for _, s := range old.Sources {
		if p.source(s.ID) != nil {
			continue
		}
		path := s.Path
		if s.Kind == conversation {
			path = s.Grant.Path
		}
		list, names = append(list, path), append(names, s.ID, s.Enrolled)
	}
	if list == nil {
		return nil, ""
	}
	return list, digest(names...)
}

// room says why a project cannot be added to the others.
func (st *State) room(p *Project) error {
	for _, o := range st.Projects {
		for _, s := range o.Sources {
			if o.ID != p.ID && slices.ContainsFunc(p.Sources, func(x *Source) bool {
				return x.Kind == s.Kind && (x.Kind == conversation && x.Grant.Thread == s.Grant.Thread || x.Kind != conversation && x.Inode == s.Inode && x.Device == s.Device)
			}) {
				return errors.New("another project already has this folder or conversation")
			}
		}
	}
	if len(st.Projects) >= maxProjects && !slices.ContainsFunc(st.Projects, func(o *Project) bool { return o.ID == p.ID }) {
		return errors.New("there is no room for more projects, remove one first")
	}
	return nil
}

func (a *App) enroll(e Enrollment) (*Project, error) {
	home := a.Home
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return nil, errors.New("the home folder is not known")
		}
	}
	p, err := e.enroll(a.host(), home)
	if err != nil {
		return nil, err
	}
	return p, apart(a.Dir, []*Project{p})
}

// Add saves what the owner agreed to. A project of the same name is replaced. What is
// known of a source stays only if the very same source is named again, and the owner has
// to have agreed to everything that goes.
func (a *App) Add(e Enrollment) error {
	p, err := a.enroll(e)
	if err != nil {
		return err
	}
	if err := a.Prepare(); err != nil {
		return err
	}
	return a.with(func(f *folder, st *State) error {
		now := a.now()
		p.Allowed = now
		if err := st.room(p); err != nil {
			return err
		}
		if i := slices.IndexFunc(st.Projects, func(o *Project) bool { return o.ID == p.ID }); i >= 0 {
			if list, agreed := p.leaves(st.Projects[i]); agreed != e.Agreed {
				return errors.New("nothing was changed, because this would delete something else than you agreed to: what was kept from " + cmp.Or(strings.Join(list, ", "), "nothing"))
			}
			p.carry(st.Projects[i])
			st.Projects[i] = p
		} else {
			st.Projects = append(st.Projects, p)
			st.color()
		}
		return a.put(f, st, now)
	})
}

// carry keeps the history of every source that is still named.
func (p *Project) carry(old *Project) {
	p.Color, p.Aged, p.Records, p.Acts = old.Color, old.Aged, old.Records, old.Acts
	for n, s := range p.Sources {
		if was := old.source(s.ID); was != nil {
			was.Label, was.Enrolled = s.Label, s.Enrolled
			p.Sources[n] = was
		}
	}
	if slices.ContainsFunc(old.Sources, func(s *Source) bool { return p.source(s.ID) == nil }) {
		p.forget()
	}
}

// forget drops the records whose source is gone, what rested on them, and what was
// said about them. What was said about the sources that stay is kept, also if it is
// about an entry of which only the name is left.
func (p *Project) forget() {
	p.Records = slices.DeleteFunc(p.Records, func(r *Record) bool { return !r.derived() && p.source(r.Source) == nil })
	if !p.hasDeck() {
		for _, r := range p.Records {
			r.Pair = ""
		}
	}
	p.unrest()
	away := func(s Stand) bool {
		if s.Of == thread {
			return p.record(s.ID) == nil
		}
		return p.source(s.Of) == nil
	}
	gone := map[int]bool{}
	p.Acts = slices.DeleteFunc(p.Acts, func(a *Act) bool {
		if slices.ContainsFunc(a.On, away) { // no word here is known to be only about the rest
			a.On, a.Title, a.Note, a.Text, a.Bare = slices.DeleteFunc(a.On, away), "", "", "", true
		}
		if slices.ContainsFunc(a.Told, away) || slices.ContainsFunc(a.Near, func(id string) bool { return p.record(p.current(id)) == nil }) {
			a.Text = ""
		}
		a.Told = slices.DeleteFunc(a.Told, away)
		a.Near = slices.DeleteFunc(a.Near, func(id string) bool { return p.record(p.current(id)) == nil })
		gone[a.N] = a.Kind != Undo && len(a.On) == 0
		return gone[a.N] || a.Kind == Undo && gone[a.Of]
	})
}

// Projects lists what was added, without reading any of it.
func (a *App) Projects() (out []Enrollment, err error) {
	err = a.with(func(_ *folder, st *State) error {
		for _, p := range st.Projects {
			e := Enrollment{Name: p.Name}
			for _, s := range p.Sources {
				switch s.Kind {
				case checkout:
					e.Checkouts = append(e.Checkouts, s.Path)
				case deckReports:
					e.DeckReports = append(e.DeckReports, DeckFolder{Path: s.Path})
				case conversation:
					e.Conversation = s.Grant.Path
				}
			}
			out = append(out, e)
		}
		return nil
	})
	if errors.Is(err, errNone) {
		err = nil
	}
	return out, err
}

// Remove withdraws a project, with all that was read and said. An empty name means
// every project.
func (a *App) Remove(name string) error {
	if name == "" {
		f, err := openFolder(a.Dir, false)
		if err != nil {
			return err
		}
		defer f.close()
		return a.locked(f, f.empty) // also if the state is damaged
	}
	return a.with(func(f *folder, st *State) error {
		i := slices.IndexFunc(st.Projects, func(p *Project) bool { return strings.EqualFold(p.Name, name) })
		if i < 0 {
			return errors.New("no project has this name")
		}
		if st.Projects = slices.Delete(st.Projects, i, i+1); len(st.Projects) == 0 {
			return f.empty()
		}
		return a.put(f, st, a.now())
	})
}

// empty removes the saved state. The folder stays for the listener.
func (f *folder) empty() error {
	f.sweep()
	if err := f.dir.Remove(StateName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("the saved state could not be removed")
	}
	return settle(f.dir)
}

// Refresh reads every added source once and compares it with the last time. It holds
// the lock only to load and to save, so a withdrawal can come through at any moment.
// Each source is looked up again after its read and once more before anything is
// saved, and what was withdrawn in between is dropped. So is all that was read before
// it was added anew in between, because it was read under another permission.
func (a *App) Refresh(ctx context.Context) error {
	f, err := openFolder(a.Dir, false)
	if err != nil {
		return err
	}
	defer f.close()
	free, err := f.lock(busyName, 0)
	if err != nil {
		if errors.Is(err, errBusy) {
			err = refusal("another check is running")
		}
		return err
	}
	defer free()

	now := a.now()
	var st *State
	load := func() error {
		return a.locked(f, func() (err error) { st, err = f.load(); return err })
	}
	if err := load(); err != nil {
		return err
	}
	if len(st.Projects) == 0 {
		return errNone
	}
	if !now.After(st.Refreshed) {
		return refusal("the last check has the time " + st.Refreshed.In(now.Location()).Format("Jan 2 2006, 3:04 PM") + ", and the clock of this computer is not past that, so nothing was read. Look at the clock. If it was wrong at the last check, hdeck thread remove --all starts again, and deletes what you said")
	}
	if err := a.with(func(f *folder, now *State) error {
		now.keepApart(a.CentralDir)
		st.Apart = now.Apart
		return f.save(now)
	}); err != nil {
		return err
	}
	before := st.Refreshed
	var plan []*Source
	for _, p := range st.Projects {
		plan = append(plan, p.Sources...)
	}
	// A change of central_dir must not let the checkout reader into the old folder.
	exclude := slices.Clone(st.Apart)
	if a.CentralDir != "" {
		exclude = append(exclude, a.CentralDir)
	}
	for _, s := range plan {
		if s.Kind == deckReports {
			if dir := filepath.Dir(s.Path); !slices.Contains(exclude, dir) {
				exclude = append(exclude, dir)
			}
		}
	}
	var seen []observation
	for _, s := range plan {
		if !st.enrolled(s.ID, s.Enrolled) {
			continue
		}
		o := a.observe(ctx, s, before, now, exclude)
		if ctx.Err() != nil {
			return refusal("the check was stopped, and the earlier result was kept")
		}
		if err := load(); err != nil {
			return err
		}
		if o.under = s.Enrolled; st.enrolled(s.ID, s.Enrolled) {
			seen = append(seen, o)
		}
	}
	return a.locked(f, func() error {
		st, err := f.load()
		if err != nil {
			return err
		}
		seen = slices.DeleteFunc(seen, func(o observation) bool { return !st.enrolled(o.source, o.under) })
		if len(seen) == 0 {
			return refusal("the projects changed during this check, so nothing of it was used. Check again")
		}
		st.take(seen, now)
		return a.put(f, st, now)
	})
}

// enrolled reports whether a source is still allowed by the same enrollment.
func (st *State) enrolled(id, under string) bool {
	return slices.ContainsFunc(st.Projects, func(p *Project) bool {
		s := p.source(id)
		return s != nil && s.Enrolled == under
	})
}

// take merges what was observed. A check that read nothing at all leaves its reasons,
// but later ones still compare with the last that did.
func (st *State) take(seen []observation, now time.Time) {
	if slices.ContainsFunc(seen, func(o observation) bool { return o.problem == "" }) {
		st.Before, st.Refreshed = st.Refreshed, now
	}
	st.prune(now)
	for _, p := range st.Projects {
		p.remember()
		for _, o := range seen {
			p.merge(o, now)
		}
		p.preferDeck(seen)
		p.derive(now, now.Location())
		p.settledNow(now)
	}
}
