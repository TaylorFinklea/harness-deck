// Package thread keeps one private briefing for a few projects that their owner
// added, and what the owner said about it. Its steps:
//
//	observe  reads the added checkouts, and one conversation of each project, once
//	merge    compares that with what was known, and never infers a completion
//	derive   links records that may not fit together, by fixed wording rules
//	acts     lays the owner's own words over it, and says when they no longer hold
//	view     arranges all of it for one moment, for the page
//
// It starts no program, calls no model and sends nothing to a session. All it writes
// is in one private folder. It never edits a board, a report or an answer.
package thread

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/checkoutsource"
	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

// Schema names the form of the saved state.
const Schema = "harness-deck/thread@1"

const (
	keep        = 7 * 24 * time.Hour // how long text stays that is on no list any more
	unread      = 8 * keep           // and what still was, while nothing was read again
	maxProjects = 12
	maxRoots    = 3
	maxRecords  = 150 // from one source
)

// ---- the conversation reader ----

// The reader's own types. An Item with the role "user" came in on the user
// channel. That does not prove who wrote it, and it is never read as a permission.
type (
	Grant      = threadsource.Grant
	Item       = threadsource.Item
	Result     = threadsource.Result
	Checkpoint = threadsource.Checkpoint
)

// ReadFunc is threadsource.Read, or its double in a test.
type ReadFunc func(ctx context.Context, g Grant, from Checkpoint, since, until time.Time) (Result, error)

// ---- saved state ----

type State struct {
	Schema    string     `json:"schema"`
	Projects  []*Project `json:"projects"`
	Refreshed time.Time  `json:"refreshed"`       // the last check that read anything
	Before    time.Time  `json:"before"`          // the one before it, which “new” compares with
	Acts      int        `json:"acts"`            // how many acts there ever were, for their numbers
	Apart     []string   `json:"apart,omitempty"` // what is or was Deck's folder inside a folder of a project, which does not read it
}

type Project struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Color   int       `json:"color"`   // of the page, its own for as long as it is here
	Allowed time.Time `json:"allowed"` // when its owner agreed to all that is read here
	Sources []*Source `json:"sources"`
	Records []*Record `json:"records"`
	Acts    []*Act    `json:"acts"` // oldest first
	Aged    Totals    `json:"aged"` // what was removed after seven days, only as counts
}

type Totals struct {
	Open  int `json:"open"` // still unresolved when they were removed
	Other int `json:"other"`
}

const (
	checkout     = "checkout"
	deckReports  = "deck-reports"
	conversation = "conversation"
	thread       = "thread" // the source of checks that this package suggests
)

// Source is one enrolled folder or conversation. Its id covers its path and
// identity, so another folder or thread in the same place is another source.
type Source struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Path   string `json:"path"` // of the folder, never shown
	Inode  uint64 `json:"inode"`
	Device uint64 `json:"device,omitempty"` // with Inode, the identity of a Deck folder
	Grant  *Grant `json:"grant,omitempty"`

	// Enrolled is a random name of this very enrollment. A source that is added again
	// gets a new one, so a read that began before is told apart from one that was
	// allowed since. Nothing shows it.
	Enrolled string `json:"enrolled"`

	// How far a conversation was read. Lost says that a later read did not find
	// that again. Only a withdrawal ends it, because nothing else can tell what a
	// replaced file no longer says.
	Checkpoint Checkpoint `json:"checkpoint"`
	Lost       bool       `json:"lost"`

	First   time.Time `json:"first"` // first and last read that gave anything
	Good    time.Time `json:"good"`
	Tried   time.Time `json:"tried"`
	Problem string    `json:"problem"` // why the last try gave nothing
	Notes   []string  `json:"notes"`   // what the last read did not cover
	Partial bool      `json:"partial"` // that could hide something that waits
	Skipped int       `json:"skipped"` // statements left out on purpose
	Missing Missing   `json:"missing"`
	Board   string    `json:"board"` // the date the board gives itself
	Git     Git       `json:"git"`
}

// Missing is what the reader of a conversation left out whole. It has counts and
// times only. Progress notes are routine, and never a gap.
type Missing struct {
	Progress  int       `json:"progress"`
	User      int       `json:"user"`
	Lead      int       `json:"lead"` // final answers
	LastUser  time.Time `json:"last_user"`
	LastLead  time.Time `json:"last_lead"`
	UserNewer bool      `json:"user_newer"` // than every message of its channel that was read
	LeadNewer bool      `json:"lead_newer"`
	Undated   bool      `json:"undated"` // something may be missing at a time that is not known

	// The latest messages that are here without a part of them. Left is what was
	// not kept on purpose, and can take back what came before. Cut is that or
	// anything there was no room for, and keeps what came before from settling.
	Left Latest `json:"left"`
	Cut  Latest `json:"cut"`
}

// Latest is a time for each channel.
type Latest struct {
	User time.Time `json:"user"`
	Lead time.Time `json:"lead"`
}

func (l *Latest) note(who string, at time.Time) {
	t := &l.Lead
	if who == User {
		t = &l.User
	}
	if at.After(*t) {
		*t = at
	}
}

// of is the latest time that matters to what who said. Only the user channel can
// change what came from it.
func (l Latest) of(who string) time.Time {
	if who != User && l.Lead.After(l.User) {
		return l.Lead
	}
	return l.User
}

// Git is movement only. No subject, author, branch or path is kept.
type Git struct {
	Known   bool      `json:"known"`
	Partial bool      `json:"partial"`
	Commits int       `json:"commits"` // in the last seven days
	Since   int       `json:"since"`   // after the check before
	Newest  time.Time `json:"newest"`
}

type Kind string

const (
	Need       Kind = "need"       // the board says it needs the owner
	Decision   Kind = "decision"   // a report's decision or approval
	Question   Kind = "question"   // a report's ordinary question
	Ask        Kind = "ask"        // the lead asked in the conversation
	FollowUp   Kind = "follow-up"  // a time set in the user channel
	Deadline   Kind = "deadline"   // a date that some source states
	Hold       Kind = "hold"       // something not to do, or not yet
	Intent     Kind = "intent"     // a possible limit or wish from the user channel
	Blocker    Kind = "blocker"    // something failed or is stuck
	Direction  Kind = "direction"  // a report flags a possible drift itself
	Check      Kind = "check"      // a suggestion, see Record.Refs
	Unverified Kind = "unverified" // the board lists it as not verified
	Outcome    Kind = "outcome"    // reported as done, by whoever Who is
	Correction Kind = "correction" // the lead took something back
	Card       Kind = "card"       // a board card that is not done
	Said       Kind = "said"       // a recent message that fits no rule
)

// limits says that a statement asks for nothing, but limits what may be done.
func (k Kind) limits() bool { return k == Hold || k == Intent }

// Who said it.
const (
	Board  = "Board"
	Report = "Report"
	User   = "User message"
	Lead   = "Lead"
	Thread = "Thread"
)

// How sure it is that nothing waits any more.
const (
	Recorded = "recorded" // Deck holds the owner's answer
	Likely   = "likely"   // a cited, newer record suggests it
)

// Record is one short statement from a source, with its evidence id.
type Record struct {
	ID     string    `json:"id"`
	Source string    `json:"source"`
	Part   string    `json:"part"` // board, reports or conversation
	Kind   Kind      `json:"kind"`
	Who    string    `json:"who"`
	Title  string    `json:"title"`
	Detail string    `json:"detail"`
	Quote  string    `json:"quote"`  // the words themselves, if Title is not all of them
	Nearby string    `json:"nearby"` // what else its message says, which can qualify it
	Cut    int       `json:"cut"`    // parts of that message that are not kept
	State  string    `json:"state"`  // of a board card, the rule of a check, or reworded
	Same   string    `json:"same"`   // equal for a board request with exactly these words on another board
	At     time.Time `json:"at"`     // as the source states it, zero if it does not
	Day    bool      `json:"day"`    // only the date of At is known
	Due    time.Time `json:"due"`
	DueDay bool      `json:"due_day"`
	DueBy  Kind      `json:"due_by"` // follow-up or deadline

	Settled string   `json:"settled"`
	Replied bool     `json:"replied"` // a user message came later, and may settle it
	Note    string   `json:"note"`
	Refs    []string `json:"refs"` // the records that Note, Settled or a check rests on

	Rev       string    `json:"rev"`
	Was       string    `json:"was"`    // the title before it changed
	WasAt     time.Time `json:"was_at"` // when a source last had that title
	First     time.Time `json:"first"`
	Last      time.Time `json:"last"`
	Changed   time.Time `json:"changed"`
	Gone      time.Time `json:"gone"` // a full read no longer had it
	Unchecked bool      `json:"unchecked"`
	N         int       `json:"n,omitempty"` // place in its message, or on its board

	Again   time.Time `json:"again,omitzero"`    // when it came back after a full read did not have it
	Earlier []string  `json:"earlier,omitempty"` // the ids it had while its words were others
	Pair    string    `json:"pair,omitempty"`    // project and run, across folders
	Run     string    `json:"run,omitempty"`     // the RunKey of the report it is from
	Section int       `json:"section,omitempty"` // of that report, if it is a question
	Asked   string    `json:"asked,omitempty"`   // names exactly that question, with all it says
	Since   time.Time `json:"since,omitzero"`    // when it got these words, if it had others before
	Stale   bool      `json:"stale,omitempty"`   // no answer in Deck would count for these: it has one already, or for two questions

	settled string    // before this check
	former  string    // what Asked was for the same words until 2026
	created time.Time // of the report of a question, as it says
	written time.Time // and its file
	asking  bool      // and that report waits for answers
	worded  bool      // its answer is to exactly these words, which Deck kept
	offers  bool      // Deck takes an answer to it, also if it has one
	own     string    // id of this very sentence
}

// derived records are suggestions that only rest on others.
func (r *Record) derived() bool { return r.Source == thread }

// words are what the source says, and not how it is titled here.
func (r *Record) words() string { return cmp.Or(r.Quote, r.Title) }

// Explicit records come from the board or a report. They are the project's own words.
func (r *Record) Explicit() bool { return r.Who == Board || r.Who == Report }

// last is when the words were said, or when a source last had them. If they are gone,
// it is when a check noticed that, because nobody knows more.
func (r *Record) last() time.Time {
	switch {
	case r.Part == conversation && !r.At.IsZero():
		return r.At
	case !r.Gone.IsZero():
		return r.Gone
	}
	return r.Last
}

// message is one value for all statements of one message, or one line of a board.
func (r *Record) message() string {
	if r.Part == conversation && !r.At.IsZero() {
		return r.Source + r.Who + r.At.UTC().Format(time.RFC3339Nano)
	}
	return r.ID
}

// Open kinds wait for something. The rest is context.
func (r *Record) waits() bool {
	switch r.Kind {
	case Need, Decision, Question, Ask, FollowUp, Deadline, Hold, Blocker, Check:
		return r.Settled == ""
	case Direction: // it asks for nothing, so a closed report ends it
		return r.Gone.IsZero()
	}
	return false
}

func (p *Project) hasDeck() bool {
	return slices.ContainsFunc(p.Sources, func(s *Source) bool { return s.Kind == deckReports })
}

func (p *Project) source(id string) *Source {
	for _, s := range p.Sources {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// overtaken says that something which is not here is, or may be, newer than what
// r says, and so could take it back. The time is zero if it is not known. The
// board and reports stand alone.
func (p *Project) overtaken(r *Record) (at time.Time, by string, yes bool) {
	s := p.source(r.Source)
	if s == nil || s.Kind != conversation || r.Kind == Said {
		return time.Time{}, "", false
	}
	name := func(at, user time.Time) string {
		if at.Equal(user) {
			return "user message"
		}
		return "final answer of the lead"
	}
	m := s.Missing
	whole := Latest{m.LastUser, m.LastLead}.of(r.Who)
	if part := m.Left.of(r.Who); part.After(r.At) && part.After(whole) {
		return part, "Part of a " + name(part, m.Left.User), true
	}
	if !whole.IsZero() && !whole.Before(r.At) {
		return whole, "A " + name(whole, m.LastUser), true
	}
	return time.Time{}, "", m.Undated
}

// unheard says that something of a conversation is not here which could be from
// at or later. It is stricter than overtaken, and only keeps things from settling.
func (s *Source) unheard(at time.Time) bool {
	if s == nil || s.Kind != conversation {
		return false
	}
	m := s.Missing
	return m.Undated || slices.ContainsFunc([]time.Time{m.LastUser, m.LastLead, m.Left.User, m.Left.Lead, m.Cut.User, m.Cut.Lead}, func(t time.Time) bool {
		return !t.IsZero() && !t.Before(at)
	})
}

func (p *Project) record(id string) *Record {
	for _, r := range p.Records {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// RunKey names a report exactly, and says nothing itself.
// The file is its place below its report folder, with slashes.
func RunKey(file, project, run string) string { return digest("run", file, project, run) }

// opaque is a short id that says nothing about what it stands for.
func opaque(parts ...string) string { return "e" + digest(parts...)[:12] }

var errState = errors.New("Thread's saved state cannot be used, so nothing was changed. Remove it with hdeck thread remove --all, and add your projects again")

func (f *folder) load() (*State, error) {
	data, err := readPrivate(f.dir, StateName, maxState)
	if errors.Is(err, os.ErrNotExist) {
		return &State{Schema: Schema}, nil
	}
	if err != nil {
		return nil, errState
	}
	// A field that this build does not know would be lost with the next save.
	st, dec := &State{}, json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(st) != nil || dec.Decode(new(any)) != io.EOF || !st.sound() {
		return nil, errState
	}
	st.color()
	return st, nil
}

// color gives each project that has the color of an earlier one the first that is free.
func (st *State) color() {
	used := map[int]bool{}
	for _, p := range st.Projects {
		used[p.Color] = true
	}
	for i, p := range st.Projects {
		if slices.ContainsFunc(st.Projects[:i], func(o *Project) bool { return o.Color == p.Color }) {
			for p.Color = 0; used[p.Color]; p.Color++ {
			}
			used[p.Color] = true
		}
	}
}

// sound checks what the rest of this package relies on.
func (st *State) sound() bool {
	if st.Schema != Schema || len(st.Projects) > maxProjects || st.Refreshed.Before(st.Before) {
		return false
	}
	ids, numbers := map[string]bool{}, map[int]bool{}
	once := func(id string) bool { ok := id != "" && !ids[id]; ids[id] = true; return ok }
	for _, p := range st.Projects {
		if p == nil || !once(p.ID) || p.Name == "" || p.Color < 0 || p.Color >= maxProjects || p.Allowed.IsZero() || len(p.Sources) == 0 {
			return false
		}
		for n, s := range p.Sources {
			if s == nil || !once(s.ID) || s.Path == "" || s.Enrolled == "" || s.Kind != checkout && (n == 0 || s.Kind != conversation && s.Kind != deckReports) ||
				(s.Kind == conversation) != (s.Grant != nil) || s.Kind != conversation && (s.Lost || s.Checkpoint != Checkpoint{}) {
				return false
			}
		}
		for _, r := range p.Records {
			if r == nil || !once(r.ID) || r.First.IsZero() || r.Last.Before(r.First) || !r.derived() && p.source(r.Source) == nil || r.derived() && (r.Kind != Check || r.Part != thread) {
				return false
			}
		}
		last := 0
		for _, a := range p.Acts {
			if a == nil || a.N <= last || a.N > st.Acts || numbers[a.N] || a.At.IsZero() || a.Item == "" {
				return false
			}
			last, numbers[a.N] = a.N, true
		}
	}
	return true
}

var errFull = errors.New("there is no room for more, so nothing was saved. Remove a project that you no longer need with hdeck thread remove")

func (f *folder) save(st *State) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if len(data) > maxState {
		return errFull
	}
	return stage(f.dir, StateName, data)
}

// ---- adding a project ----

// Enrollment is what the owner names. Only that is ever read.
type Enrollment struct {
	Name         string
	Checkouts    []string // full paths. The lead runs in the first one
	DeckReports  []DeckFolder
	Conversation string // full path of the lead's session file, or empty
	Agreed       string // to what Add deletes for it, see App.Leaves
}

var (
	threadFile = regexp.MustCompile(`^rollout-.+-([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.jsonl$`)
	threadDir  = regexp.MustCompile(`^\d{4}/\d{2}/\d{2}$`)
)

// enroll checks what the owner named against this Mac and pins every checkout.
func (e Enrollment) enroll(host, home string) (*Project, error) {
	name := checkoutsource.Clean(e.Name, 40)
	if name == "" || name != e.Name || name[0] == '-' { // a dash would make it an option of a command
		return nil, errors.New("give the project a short, plain name")
	}
	if len(e.Checkouts) == 0 || len(e.Checkouts) > maxRoots {
		return nil, fmt.Errorf("name 1 to %d checkouts", maxRoots)
	}
	p := &Project{ID: opaque("project", strings.ToLower(name)), Name: name}
	labels, inodes := map[string]bool{}, map[uint64]bool{}
	for _, path := range e.Checkouts {
		info, why := pin(path)
		if why != "" {
			return nil, errors.New("a checkout " + why)
		}
		inode := info.Sys().(*syscall.Stat_t).Ino
		label := checkoutsource.Clean(filepath.Base(path), 40)
		if label == "" || labels[strings.ToLower(label)] || inodes[inode] {
			return nil, errors.New("name each checkout once, and give their folders different names")
		}
		labels[strings.ToLower(label)], inodes[inode] = true, true
		p.Sources = append(p.Sources, &Source{ID: opaque(checkout, p.ID, path, fmt.Sprint(inode)), Kind: checkout, Label: label, Path: path, Inode: inode})
	}
	if len(e.DeckReports) > maxRoots {
		return nil, fmt.Errorf("name at most %d report folders in Deck", maxRoots)
	}
	for _, d := range e.DeckReports {
		info, why := pin(d.Path)
		if why != "" || d.info == nil || !os.SameFile(d.info, info) {
			return nil, errors.New("the report folder changed. Nothing was added")
		}
		st := info.Sys().(*syscall.Stat_t)
		if slices.ContainsFunc(p.Sources, func(s *Source) bool { return s.Kind == deckReports && s.Inode == st.Ino && s.Device == uint64(st.Dev) }) {
			return nil, errors.New("name each report folder once")
		}
		p.Sources = append(p.Sources, &Source{
			ID:   opaque(deckReports, p.ID, d.Path, fmt.Sprint(st.Dev), fmt.Sprint(st.Ino)),
			Kind: deckReports, Label: "Deck reports for " + filepath.Base(d.Path),
			Path: d.Path, Inode: st.Ino, Device: uint64(st.Dev),
		})
	}
	if path := e.Conversation; path != "" {
		// The reader follows no link, so the file is kept under the real home folder.
		if real, err := filepath.EvalSymlinks(home); err == nil && real != home {
			if rel, below := strings.CutPrefix(path, strings.TrimSuffix(home, "/")+"/"); below {
				path = filepath.Clean(real) + "/" + rel
			}
			home = real
		}
		day, file := filepath.Split(strings.TrimPrefix(path, filepath.Join(home, ".codex", "sessions")+"/"))
		id := threadFile.FindStringSubmatch(file)
		if filepath.Clean(path) != path || id == nil || !threadDir.MatchString(strings.TrimSuffix(day, "/")) {
			return nil, errors.New("the conversation has to be a Codex session file, such as ~/.codex/sessions/2026/12/30/rollout-….jsonl")
		}
		at := p.Sources[0]
		grant := &Grant{Path: path, Checkout: at.Path, Thread: id[1], Host: host}
		p.Sources = append(p.Sources, &Source{ID: opaque(conversation, p.ID, at.ID, path, id[1], host), Kind: conversation, Label: "Conversation", Path: at.Path, Inode: at.Inode, Grant: grant})
	}
	for _, s := range p.Sources {
		s.Enrolled = rand.Text()
	}
	return p, nil
}

// pin returns the identity of a folder, or why its path cannot be used. A path
// with a link in it could lead somewhere else tomorrow.
func pin(path string) (os.FileInfo, string) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, "needs a full, plain path"
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, "is missing or not readable"
	}
	if real != path {
		return nil, "has a link in its path, name the real folder"
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return nil, "is not a folder"
	}
	_, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, "has no identity on this disk"
	}
	return info, ""
}

// verify says why a source must not be read, or used as if it had been, now.
func (s *Source) verify(host string) string {
	if s.Grant != nil && s.Grant.Host != host {
		return "This computer had another name when this was added. Add it again to use it."
	}
	info, why := pin(s.Path)
	switch {
	case why != "":
		if s.Kind == deckReports {
			return "The report folder " + why + "."
		}
		return "The checkout " + why + "."
	case !s.matches(info):
		return "Another folder is now at this path. Add it again to use it."
	}
	return ""
}

func (s *Source) matches(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Ino == s.Inode && (s.Kind != deckReports || uint64(st.Dev) == s.Device)
}

// apart fails if the private folder is, or would be, inside a checkout, or if a
// checkout is inside it. It compares folders and not spellings.
func apart(path string, projects []*Project) error {
	path, err := physical(path)
	if err != nil {
		return err
	}
	bad := errors.New("Thread's own folder has to be outside every checkout and report folder")
	above := func(child string, folder os.FileInfo) bool {
		for d := child; ; d = filepath.Dir(d) {
			if info, err := os.Stat(d); err == nil && os.SameFile(info, folder) {
				return true
			}
			if d == filepath.Dir(d) {
				return false
			}
		}
	}
	own, missing := os.Stat(path)
	for _, p := range projects {
		for _, s := range p.Sources {
			if info, err := os.Stat(s.Path); err != nil || above(path, info) || missing == nil && above(s.Path, own) {
				return bad
			}
		}
	}
	return nil
}

// DeckFolder is the real path and identity shown before asking for consent.
type DeckFolder struct {
	Path string
	info os.FileInfo
}

// DeckFolder finds the folder of one project, with its name as Deck spells it. On a Mac,
// Garden opens garden too, and then no report in it would match. It never names another one.
func (a *App) DeckFolder(name string) (DeckFolder, error) {
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\") || checkoutsource.Clean(name, 255) != name {
		return DeckFolder{}, errors.New("give --deck-reports one plain folder name without a leading dot")
	}
	missing := fmt.Errorf("there is no report folder named %q in Deck, or it is a link", name)
	if a.CentralDir == "" {
		return DeckFolder{}, missing
	}
	parent, err := filepath.EvalSymlinks(a.CentralDir)
	if err != nil {
		return DeckFolder{}, missing
	}
	if parent, err = filepath.Abs(parent); err != nil {
		return DeckFolder{}, missing
	}
	info, err := os.Lstat(filepath.Join(parent, name))
	if err != nil || !info.IsDir() {
		return DeckFolder{}, missing
	}
	list, err := os.ReadDir(parent)
	if err != nil {
		return DeckFolder{}, missing
	}
	for _, e := range list {
		if same, err := os.Lstat(filepath.Join(parent, e.Name())); strings.EqualFold(e.Name(), name) && err == nil && os.SameFile(same, info) {
			return DeckFolder{Path: filepath.Join(parent, e.Name()), info: info}, nil
		}
	}
	return DeckFolder{}, missing
}
