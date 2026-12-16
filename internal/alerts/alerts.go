// Package alerts is the store behind the Alerts view: small, live signals an
// agent raises when something needs the user, each with a state (open, acked,
// resolved) and a note thread. It is deliberately separate from reports — a
// report is a finished artifact of one run; an alert is a condition that
// persists, gets raised again while it lasts, and ends when someone resolves
// it.
//
// Layout: <dir>/<project>/<id>.json, one file per alert, written only through
// this package (the CLI, the MCP server and the dashboard all call it). A
// single advisory lock at <dir>/.lock serializes every write across processes,
// which is plenty: raises are agent-paced and notes are human-paced.
//
// The note thread doubles as a mailbox: a note of kind "instruction" is work
// for the agent, and DeliveredSeq is the cursor of the last instruction an
// agent (or a fixer) picked up. Inbox returns what lies past it.
package alerts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TaylorFinklea/harness-deck/internal/jsonfile"
)

// Schema is the value stamped on every alert file.
const Schema = "harness-deck/alert@1"

// States.
const (
	StateOpen     = "open"
	StateAcked    = "acked"
	StateResolved = "resolved"
)

// Severities, lowest first.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// Note authors and kinds.
const (
	ByUser   = "user"
	ByAgent  = "agent"
	BySystem = "system"

	KindComment     = "comment"
	KindInstruction = "instruction"
)

// Limits. Alerts are short signals; anything larger is a mistake.
const (
	maxTitle      = 200
	maxText       = 8 * 1024
	maxNotes      = 500
	maxRequestIDs = 64
)

// ErrNotFound is returned for an unknown project/id.
var ErrNotFound = errors.New("alert not found")

// Alert is one alert file.
type Alert struct {
	Schema     string     `json:"schema"`
	ID         string     `json:"id"`
	Key        string     `json:"key"`
	Project    string     `json:"project"`
	Source     string     `json:"source,omitempty"`
	Severity   string     `json:"severity"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail,omitempty"`
	Link       string     `json:"link,omitempty"`
	Pane       string     `json:"pane,omitempty"` // herdr pane id of the raising agent, if any
	State      string     `json:"state"`
	Count      int        `json:"count"`
	FirstSeen  time.Time  `json:"first_seen"`
	LastSeen   time.Time  `json:"last_seen"`
	Updated    time.Time  `json:"updated"`
	AckedAt    *time.Time `json:"acked_at,omitempty"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	Notes      []Note     `json:"notes"`
	// DeliveredSeq is the Seq of the last instruction handed to an agent.
	DeliveredSeq int `json:"delivered_seq"`
	// Fixer is the latest fixer run for this alert, if any.
	Fixer *FixerRun `json:"fixer,omitempty"`
	// RequestIDs remembers the client request ids already applied, so a
	// retried ack/resolve/note (a phone that timed out and tried again) is a
	// no-op instead of a duplicate.
	RequestIDs []string `json:"request_ids,omitempty"`
}

// Note is one entry in an alert's thread.
type Note struct {
	Seq  int       `json:"seq"`
	By   string    `json:"by"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// FixerRun records the most recent fixer launched for an alert.
type FixerRun struct {
	Name     string     `json:"name"`
	Seq      int        `json:"seq"` // the instruction it was started for
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished,omitempty"`
	Exit     *int       `json:"exit,omitempty"`
	Error    string     `json:"error,omitempty"`
	Log      string     `json:"log,omitempty"`
}

// Running reports whether the fixer has started and not finished.
func (f *FixerRun) Running() bool { return f != nil && f.Finished == nil }

// Pending returns the instructions past the delivery cursor.
func (a Alert) Pending() []Note {
	var out []Note
	for _, n := range a.Notes {
		if n.Kind == KindInstruction && n.Seq > a.DeliveredSeq {
			out = append(out, n)
		}
	}
	return out
}

// Active reports whether the alert still needs attention.
func (a Alert) Active() bool { return a.State != StateResolved }

// Store is an alerts directory.
type Store struct {
	dir string
	now func() time.Time
}

// New returns a store rooted at dir (created lazily on first write).
func New(dir string) *Store {
	return &Store{dir: dir, now: func() time.Time { return time.Now().UTC() }}
}

// Dir is the store's root directory.
func (s *Store) Dir() string { return s.dir }

var safeNameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// SafeName reports whether s is usable as a project or id path component.
func SafeName(s string) bool {
	return s != "" && len(s) <= 200 && s != "." && s != ".." && safeNameRe.MatchString(s)
}

var keyStripRe = regexp.MustCompile(`[^a-z0-9]+`)

// slug derives a dedupe key from a title.
func slug(s string) string {
	k := strings.Trim(keyStripRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(k) > 80 {
		k = strings.TrimRight(k[:80], "-")
	}
	if k == "" {
		k = "alert"
	}
	return k
}

func newID(now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return "a-" + now.Format("20060102") + "-" + hex.EncodeToString(b[:])
}

func (s *Store) path(project, id string) string {
	return filepath.Join(s.dir, project, id+".json")
}

// LogPath is where a fixer's output for this alert is written.
func (s *Store) LogPath(project, id string) string {
	return filepath.Join(s.dir, project, id+".fixer.log")
}

func (s *Store) lock() (func(), error) { return jsonfile.Lock(filepath.Join(s.dir, ".lock")) }

func (s *Store) read(project, id string) (Alert, error) {
	var a Alert
	if !SafeName(project) || !SafeName(id) {
		return a, ErrNotFound
	}
	data, err := os.ReadFile(s.path(project, id))
	if errors.Is(err, fs.ErrNotExist) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return a, fmt.Errorf("%s/%s: %w", project, id, err)
	}
	return a, nil
}

func (s *Store) write(a Alert) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return jsonfile.AtomicWrite(s.path(a.Project, a.ID), append(data, '\n'), 0o644)
}

// Get reads one alert.
func (s *Store) Get(project, id string) (Alert, error) { return s.read(project, id) }

// Filter narrows List.
type Filter struct {
	Project string
	Source  string // exact match, or a prefix ending in '*'
	ID      string
	// Active limits to unresolved alerts.
	Active bool
}

func (f Filter) match(a Alert) bool {
	if f.Project != "" && a.Project != f.Project {
		return false
	}
	if f.ID != "" && a.ID != f.ID {
		return false
	}
	if f.Source != "" {
		if p, ok := strings.CutSuffix(f.Source, "*"); ok {
			if !strings.HasPrefix(a.Source, p) {
				return false
			}
		} else if a.Source != f.Source {
			return false
		}
	}
	if f.Active && !a.Active() {
		return false
	}
	return true
}

// List returns matching alerts: active first by severity then most recently
// seen; resolved after, most recently resolved first. Unreadable files are
// skipped (a half-written file from another tool shouldn't blank the view).
func (s *Store) List(f Filter) ([]Alert, error) {
	var projects []string
	if f.Project != "" {
		if !SafeName(f.Project) {
			return nil, nil
		}
		projects = []string{f.Project}
	} else {
		ents, err := os.ReadDir(s.dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if e.IsDir() && SafeName(e.Name()) {
				projects = append(projects, e.Name())
			}
		}
	}
	var out []Alert
	for _, p := range projects {
		ents, err := os.ReadDir(filepath.Join(s.dir, p))
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".json") {
				continue
			}
			a, err := s.read(p, strings.TrimSuffix(name, ".json"))
			if err != nil || a.Schema != Schema {
				continue
			}
			if f.match(a) {
				out = append(out, a)
			}
		}
	}
	Sort(out)
	return out, nil
}

var sevRank = map[string]int{SeverityCritical: 0, SeverityWarning: 1, SeverityInfo: 2}

// Sort orders alerts for display (see List).
func Sort(as []Alert) {
	sort.SliceStable(as, func(i, j int) bool {
		a, b := as[i], as[j]
		if a.Active() != b.Active() {
			return a.Active()
		}
		if !a.Active() {
			return a.Updated.After(b.Updated)
		}
		if sevRank[a.Severity] != sevRank[b.Severity] {
			return sevRank[a.Severity] < sevRank[b.Severity]
		}
		return a.LastSeen.After(b.LastSeen)
	})
}

// Signature fingerprints the store (file names, sizes, mtimes) so a poller
// can tell when anything changed without parsing every file.
func (s *Store) Signature() string {
	var b strings.Builder
	projects, _ := os.ReadDir(s.dir)
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		ents, _ := os.ReadDir(filepath.Join(s.dir, p.Name()))
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if info, err := e.Info(); err == nil {
				fmt.Fprintf(&b, "%s/%s:%d:%d;", p.Name(), e.Name(), info.Size(), info.ModTime().UnixNano())
			}
		}
	}
	return b.String()
}

// RaiseInput is what an agent supplies.
type RaiseInput struct {
	Project  string
	Key      string
	Title    string
	Severity string
	Detail   string
	Source   string
	Link     string
	Pane     string
}

// RaiseResult says what Raise did.
type RaiseResult struct {
	Alert    Alert `json:"alert"`
	Created  bool  `json:"created"`
	Reopened bool  `json:"reopened"`
}

func validText(field, s string, max int) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	if len(s) > max {
		return fmt.Errorf("%s is too long (max %d bytes)", field, max)
	}
	return nil
}

// Raise creates an alert, or — when an alert with the same project + key
// exists — bumps its count and last_seen (refreshing title/detail/severity).
// A raise on a resolved alert reopens it.
func (s *Store) Raise(in RaiseInput) (RaiseResult, error) {
	in.Title = strings.TrimSpace(in.Title)
	if !SafeName(in.Project) {
		return RaiseResult{}, fmt.Errorf("invalid project %q (letters, digits, . _ - only)", in.Project)
	}
	if in.Title == "" {
		return RaiseResult{}, errors.New("title is required")
	}
	if err := validText("title", in.Title, maxTitle); err != nil {
		return RaiseResult{}, err
	}
	if err := validText("detail", in.Detail, maxText); err != nil {
		return RaiseResult{}, err
	}
	if in.Severity == "" {
		in.Severity = SeverityWarning
	}
	if _, ok := sevRank[in.Severity]; !ok {
		return RaiseResult{}, fmt.Errorf("severity %q must be info, warning or critical", in.Severity)
	}
	if in.Key == "" {
		in.Key = slug(in.Title)
	}
	if err := validText("key", in.Key, maxTitle); err != nil {
		return RaiseResult{}, err
	}

	unlock, err := s.lock()
	if err != nil {
		return RaiseResult{}, err
	}
	defer unlock()

	now := s.now()
	existing, _ := s.List(Filter{Project: in.Project})
	var prev *Alert
	for i := range existing {
		if existing[i].Key != in.Key {
			continue
		}
		// Prefer an active alert; otherwise the most recently updated
		// resolved one (List puts active first).
		prev = &existing[i]
		break
	}
	if prev == nil {
		a := Alert{
			Schema: Schema, ID: newID(now), Key: in.Key, Project: in.Project,
			Source: in.Source, Severity: in.Severity, Title: in.Title,
			Detail: in.Detail, Link: in.Link, Pane: in.Pane, State: StateOpen,
			Count: 1, FirstSeen: now, LastSeen: now, Updated: now, Notes: []Note{},
		}
		if err := s.write(a); err != nil {
			return RaiseResult{}, err
		}
		return RaiseResult{Alert: a, Created: true}, nil
	}
	a := *prev
	reopened := a.State == StateResolved
	a.Count++
	a.LastSeen, a.Updated = now, now
	a.Title, a.Severity = in.Title, in.Severity
	if in.Detail != "" {
		a.Detail = in.Detail
	}
	if in.Link != "" {
		a.Link = in.Link
	}
	if in.Source != "" {
		a.Source = in.Source
	}
	if in.Pane != "" {
		a.Pane = in.Pane
	}
	if reopened {
		a.State = StateOpen
		a.ResolvedAt, a.AckedAt = nil, nil
		a.appendNote(BySystem, KindComment, "Raised again after being resolved; reopened.", now)
	}
	if err := s.write(a); err != nil {
		return RaiseResult{}, err
	}
	return RaiseResult{Alert: a, Reopened: reopened}, nil
}

func (a *Alert) appendNote(by, kind, text string, at time.Time) Note {
	seq := 1
	if n := len(a.Notes); n > 0 {
		seq = a.Notes[n-1].Seq + 1
	}
	note := Note{Seq: seq, By: by, Kind: kind, Text: text, At: at}
	a.Notes = append(a.Notes, note)
	if len(a.Notes) > maxNotes {
		a.Notes = a.Notes[len(a.Notes)-maxNotes:]
	}
	return note
}

func (a *Alert) seen(requestID string) bool {
	if requestID == "" {
		return false
	}
	for _, r := range a.RequestIDs {
		if r == requestID {
			return true
		}
	}
	return false
}

func (a *Alert) remember(requestID string) {
	if requestID == "" {
		return
	}
	a.RequestIDs = append(a.RequestIDs, requestID)
	if len(a.RequestIDs) > maxRequestIDs {
		a.RequestIDs = a.RequestIDs[len(a.RequestIDs)-maxRequestIDs:]
	}
}

// Change is a mutation on one alert.
type Change struct {
	// RequestID makes the change idempotent: a repeat is a no-op.
	RequestID string
	// Action is "ack", "resolve", "reopen" or "" (note only).
	Action string
	// Note, when Text is non-empty, is appended to the thread.
	By, Kind, Text string
}

// ChangeResult reports what Apply did.
type ChangeResult struct {
	Alert Alert `json:"alert"`
	// Applied is false when RequestID had already been applied.
	Applied bool `json:"applied"`
	// Note is the appended note, if any.
	Note *Note `json:"note,omitempty"`
}

// Apply performs one change under the store lock.
func (s *Store) Apply(project, id string, c Change) (ChangeResult, error) {
	return s.ApplyIf(project, id, c, nil)
}

// ApplyIf acknowledges retries before checking the version, since a successful
// write itself changed the version. New IDs must pass the check under the same
// store lock before any mutation.
func (s *Store) ApplyIf(project, id string, c Change, check func(Alert) error) (ChangeResult, error) {
	if c.By == "" {
		c.By = ByAgent
	}
	if c.Kind == "" {
		c.Kind = KindComment
	}
	switch c.By {
	case ByUser, ByAgent, BySystem:
	default:
		return ChangeResult{}, fmt.Errorf("by %q must be user, agent or system", c.By)
	}
	switch c.Kind {
	case KindComment, KindInstruction:
	default:
		return ChangeResult{}, fmt.Errorf("kind %q must be comment or instruction", c.Kind)
	}
	if c.Kind == KindInstruction && c.By != ByUser {
		return ChangeResult{}, errors.New("only the user can leave an instruction")
	}
	c.Text = strings.TrimSpace(c.Text)
	if err := validText("text", c.Text, maxText); err != nil {
		return ChangeResult{}, err
	}
	if c.Action == "" && c.Text == "" {
		return ChangeResult{}, errors.New("text is required")
	}
	if c.Kind == KindInstruction && c.Text == "" {
		return ChangeResult{}, errors.New("an instruction needs text")
	}
	if len(c.RequestID) > 128 {
		return ChangeResult{}, errors.New("request id too long")
	}

	unlock, err := s.lock()
	if err != nil {
		return ChangeResult{}, err
	}
	defer unlock()

	a, err := s.read(project, id)
	if err != nil {
		return ChangeResult{}, err
	}
	if a.seen(c.RequestID) {
		return ChangeResult{Alert: a, Applied: false}, nil
	}
	if check != nil {
		if err := check(a); err != nil {
			return ChangeResult{}, err
		}
	}
	now := s.now()
	switch c.Action {
	case "":
	case "ack":
		if a.State == StateOpen {
			a.State = StateAcked
			a.AckedAt = &now
		}
	case "resolve":
		if a.State != StateResolved {
			a.State = StateResolved
			a.ResolvedAt = &now
		}
	case "reopen":
		if a.State == StateResolved {
			a.State = StateOpen
			a.ResolvedAt, a.AckedAt = nil, nil
		}
	default:
		return ChangeResult{}, fmt.Errorf("unknown action %q", c.Action)
	}
	res := ChangeResult{Applied: true}
	if c.Text != "" {
		n := a.appendNote(c.By, c.Kind, c.Text, now)
		res.Note = &n
		// An instruction on a resolved alert reopens it: there is work again.
		if c.Kind == KindInstruction && a.State == StateResolved {
			a.State = StateOpen
			a.ResolvedAt = nil
		}
	}
	a.Updated = now
	a.remember(c.RequestID)
	if err := s.write(a); err != nil {
		return ChangeResult{}, err
	}
	res.Alert = a
	return res, nil
}

// Delivery is one alert's pending instructions, as handed to an agent.
type Delivery struct {
	Project      string `json:"project"`
	ID           string `json:"id"`
	Title        string `json:"title"`
	Severity     string `json:"severity"`
	State        string `json:"state"`
	Source       string `json:"source,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Instructions []Note `json:"instructions"`
}

// Inbox returns pending instructions for matching alerts and, unless peek,
// advances each alert's delivery cursor past them (with a system note saying
// who picked them up), so the next call does not return them again.
func (s *Store) Inbox(f Filter, by string, peek bool) ([]Delivery, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	list, err := s.List(f)
	if err != nil {
		return nil, err
	}
	var out []Delivery
	now := s.now()
	for _, a := range list {
		p := a.Pending()
		if len(p) == 0 {
			continue
		}
		out = append(out, Delivery{
			Project: a.Project, ID: a.ID, Title: a.Title, Severity: a.Severity,
			State: a.State, Source: a.Source, Detail: a.Detail, Instructions: p,
		})
		if peek {
			continue
		}
		if err := s.markDelivered(&a, p[len(p)-1].Seq, by, now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Claim atomically takes an alert's pending instructions: under the store
// lock it reads them, advances the cursor past them, and returns exactly the
// ones this caller now owns. A concurrent Inbox (a session hook, MCP
// check_alerts) or another Claim gets the rest or nothing, so the same
// instruction is never acted on twice. Used when a fixer or a herdr pane is
// handed the instructions directly.
func (s *Store) Claim(project, id, by string) (Alert, []Note, error) {
	unlock, err := s.lock()
	if err != nil {
		return Alert{}, nil, err
	}
	defer unlock()
	a, err := s.read(project, id)
	if err != nil {
		return Alert{}, nil, err
	}
	p := a.Pending()
	if len(p) == 0 {
		return a, nil, nil
	}
	if err := s.markDelivered(&a, p[len(p)-1].Seq, by, s.now()); err != nil {
		return Alert{}, nil, err
	}
	return a, p, nil
}

func (s *Store) markDelivered(a *Alert, seq int, by string, now time.Time) error {
	if seq <= a.DeliveredSeq {
		return nil
	}
	a.DeliveredSeq = seq
	if by == "" {
		by = "an agent"
	}
	a.appendNote(BySystem, KindComment, "Instructions picked up by "+by+".", now)
	a.Updated = now
	return s.write(*a)
}

// SetFixer records fixer state on an alert, appending a system note.
func (s *Store) SetFixer(project, id string, run FixerRun, note string) (Alert, error) {
	unlock, err := s.lock()
	if err != nil {
		return Alert{}, err
	}
	defer unlock()
	a, err := s.read(project, id)
	if err != nil {
		return Alert{}, err
	}
	now := s.now()
	a.Fixer = &run
	if note != "" {
		a.appendNote(BySystem, KindComment, note, now)
	}
	a.Updated = now
	if err := s.write(a); err != nil {
		return Alert{}, err
	}
	return a, nil
}
