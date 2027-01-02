package thread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

// Every record here is invented and every folder is a fresh temporary one.

var noon = time.Date(2026, 12, 23, 12, 0, 0, 0, time.FixedZone("test", -6*3600))

const talkID = "00000000-0000-4000-8000-000000000001"

type world struct {
	t     *testing.T
	root  string
	app   *App
	at    time.Time
	items []Item
	err   error
	part  bool
	left  Result // what the reader says that it left out
	calls int
	hook  func()
	conf  []Enrollment
	keys  int
	pass  func(time.Duration) // moves the clock while the server runs
}

func newWorld(t *testing.T, names ...string) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, root: root, at: noon}
	for _, name := range names {
		w.conf = append(w.conf, Enrollment{Name: name, Checkouts: []string{w.checkout(name)}})
	}
	w.app = &App{Dir: filepath.Join(root, "Thread"), Host: "test-mac", Home: root, Now: func() time.Time { return w.at },
		Read: func(_ context.Context, g Grant, from Checkpoint, since, until time.Time) (Result, error) {
			w.calls++
			if g.Path != w.conf[0].Conversation || g.Thread != talkID || g.Checkout != w.conf[0].Checkouts[0] || !since.Equal(w.at.Add(-keep)) || !until.Equal(w.at) {
				t.Errorf("the reader was asked for something else: %+v %v %v", g, since, until)
			}
			if w.hook != nil {
				w.hook()
			}
			r := w.left
			r.Next = Checkpoint{Inode: 1, Size: from.Size + 1, Sum: "test"}
			if r.Items = w.items; w.part {
				r.Partial, r.Reason = true, "Some lines were too long."
			}
			return r, w.err
		}}
	return w
}

func (w *world) checkout(name string) string {
	dir := filepath.Join(w.root, "code", strings.ToLower(strings.ReplaceAll(name, " ", "-")))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	return dir
}

func (w *world) talk() *world {
	w.conf[0].Conversation = filepath.Join(w.root, ".codex/sessions/2026/12/22/rollout-2026-12-22T09-00-00-"+talkID+".jsonl")
	return w
}

func (w *world) write(path, text string) {
	w.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) boardIn(dir, day, body string) {
	w.write(filepath.Join(dir, ".docs/ai/STATUS.md"), "# Board\nAs of "+day+"\n"+body)
}

func (w *world) board(n int, day, body string) { w.boardIn(w.conf[n].Checkouts[0], day, body) }

// report writes one now, by the clock of the test.
func (w *world) report(run, status, more, blocks string) {
	w.t.Helper()
	defer w.wrote(run, w.at)
	w.write(filepath.Join(w.conf[0].Checkouts[0], ".harness/reports", run, "report.json"),
		fmt.Sprintf(`{"schema":"harness-deck/report@1","id":%q,"project":"garden","harness":"test","title":"Garden guide release","status":%q,"created":"2026-12-23T10:00:00-06:00"%s,"blocks":[%s]}`, run, status, more, blocks))
}

// agreed is what an owner says yes to after they saw what would go.
func (w *world) agreed(e Enrollment) Enrollment {
	w.t.Helper()
	var err error
	if _, e.Agreed, err = w.app.Leaves(e); err != nil {
		w.t.Fatal(err)
	}
	return e
}

func (w *world) init() *world {
	w.t.Helper()
	for _, e := range w.conf {
		if err := w.app.Add(w.agreed(e)); err != nil {
			w.t.Fatal(err)
		}
	}
	return w
}

// refresh moves the clock on and checks with a new App, as a new process would.
func (w *world) refresh(after time.Duration) {
	w.t.Helper()
	w.at = w.at.Add(after)
	next := *w.app
	w.app = &next
	if err := w.app.Refresh(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) view() View {
	w.t.Helper()
	v, err := w.app.View()
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) raw() string {
	data, err := os.ReadFile(filepath.Join(w.app.Dir, StateName))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

// shown is all that the page gets.
func (w *world) shown() string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(w.view()); err != nil {
		w.t.Fatal(err)
	}
	return b.String()
}

func (w *world) all() string { return w.shown() + w.raw() }

func (w *world) state() *State {
	w.t.Helper()
	st := &State{}
	if err := json.Unmarshal([]byte(w.raw()), st); err != nil {
		w.t.Fatal(err)
	}
	return st
}

func (w *world) find(kind Kind, title string) *Record {
	w.t.Helper()
	for _, p := range w.state().Projects {
		for _, r := range p.Records {
			if r.Kind == kind && strings.Contains(r.Title, title) {
				return r
			}
		}
	}
	w.t.Fatalf("no %s with %q", kind, title)
	return nil
}

// list names the rows of one group in their order, as project/kind/news/title.
func (w *world) list(group string) string {
	type line struct {
		order int
		text  string
	}
	var out []line
	for _, p := range w.view().Projects {
		for _, r := range p.Rows {
			if r.Group == group || group == "fyi" && r.FYI {
				out = append(out, line{r.Order, r.Kind + "/" + r.News + "/" + r.Title})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b line) int { return a.order - b.order })
	var text []string
	for _, l := range out {
		text = append(text, l.text)
	}
	return strings.Join(text, "\n")
}

func (w *world) count(group string) int {
	if s := w.list(group); s != "" {
		return strings.Count(s, "\n") + 1
	}
	return 0
}

// row is the first that has these words in its title, and stands for itself.
func (w *world) row(title string) *Row {
	w.t.Helper()
	for _, p := range w.view().Projects {
		for _, r := range p.Rows {
			if strings.Contains(r.Title, title) && r.Of == "" {
				return r
			}
		}
	}
	w.t.Fatalf("no row with %q", title)
	return nil
}

// say does something to a row, as the page would.
func (w *world) say(row *Row, s Say) (int, error) {
	w.keys++
	s.Key, s.Item, s.Shown = fmt.Sprintf("key-%08d", w.keys), row.ID, row.Shown
	return w.app.Say(s)
}

func (w *world) done(title string) int {
	w.t.Helper()
	n, err := w.say(w.row(title), Say{Kind: Done})
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) fix(title, note string, keep bool) int {
	w.t.Helper()
	n, err := w.say(w.row(title), Say{Kind: Fix, Note: note, Keep: keep})
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) undo(n int) {
	w.t.Helper()
	if err := w.app.Undo(w.act(n), "undo-key"); err != nil {
		w.t.Fatal(err)
	}
}

// act is the name that the page has for an act.
func (w *world) act(n int) string {
	for _, p := range w.state().Projects {
		for _, a := range p.Acts {
			if a.N == n {
				return a.id()
			}
		}
	}
	return "none"
}

// told names closed items as the page shows them.
func told(rows ...*Row) (out []Told) {
	for _, r := range rows {
		out = append(out, Told{r.ID, r.Shown})
	}
	return out
}

func has(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%.3000s", want, text)
		}
	}
}

func hasNot(t *testing.T, text string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(text, b) {
			t.Errorf("%q must not be there", b)
		}
	}
}

func user(id string, at time.Time, text string) Item {
	return Item{ID: id, Role: "user", Text: text, At: at}
}
func lead(id string, at time.Time, text string) Item {
	return Item{ID: id, Role: "lead", Text: text, At: at}
}

// session is an invented Codex conversation in the one form the reader supports.
type session struct {
	w    *world
	g    *Grant
	log  bytes.Buffer
	n    int
	turn string
}

// real connects the reader itself, which looks for the home folder on its own, so
// such a test cannot run in parallel. The file is written with save.
func (w *world) real() *session {
	w.t.Helper()
	w.t.Setenv("HOME", w.root)
	w.talk()
	return w.session(0, noon.Add(-3*24*time.Hour))
}

// session starts the conversation of one project, for the reader itself.
func (w *world) session(n int, start time.Time) *session {
	w.t.Helper()
	host, err := os.Hostname()
	if err != nil {
		w.t.Fatal(err)
	}
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", n+1)
	e := &w.conf[n]
	e.Conversation = filepath.Join(w.root, ".codex/sessions/2026/12/22/rollout-2026-12-22T09-00-00-"+id+".jsonl")
	g := &Grant{Path: e.Conversation, Checkout: e.Checkouts[0], Thread: id, Host: host}
	w.app.Host, w.app.Read = "", threadsource.Read
	s := &session{w: w, g: g, turn: "t"}
	s.add(start, "session_meta", map[string]any{"id": g.Thread, "session_id": g.Thread, "cwd": g.Checkout, "cli_version": "0.180.0", "source": "cli", "thread_source": "user", "history_mode": "paginated"})
	s.context(start)
	return s
}

// context says where a turn runs. Without it the reader leaves the turn out.
func (s *session) context(at time.Time) {
	s.add(at, "turn_context", map[string]any{"turn_id": s.turn, "cwd": s.g.Checkout})
}

func (s *session) add(at time.Time, kind string, payload any) {
	s.w.t.Helper()
	data, err := json.Marshal(map[string]any{"timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"), "ordinal": s.n, "type": kind, "payload": payload})
	if err != nil {
		s.w.t.Fatal(err)
	}
	s.n++
	s.log.Write(append(data, '\n'))
}

func (s *session) say(at time.Time, role, text string) {
	item := map[string]any{"type": "UserMessage", "id": fmt.Sprint("i", s.n), "content": []any{map[string]any{"type": "text", "text": text}}}
	if role != "user" {
		item["type"], item["phase"], item["content"] = "AgentMessage", role, []any{map[string]any{"type": "Text", "text": text}}
	}
	s.add(at, "event_msg", map[string]any{"type": "item_completed", "thread_id": s.g.Thread, "turn_id": s.turn, "item": item, "completed_at_ms": at.UnixMilli()})
}

// save appends what is new to the file, as Codex does.
func (s *session) save() {
	s.w.t.Helper()
	path := s.g.Path
	old, err := os.ReadFile(path)
	if err != nil {
		s.w.write(path, s.log.String())
		return
	}
	if !bytes.HasPrefix(s.log.Bytes(), old) {
		s.w.t.Fatal("the file on disk is not a start of the session")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		s.w.t.Fatal(err)
	}
	_, err = f.Write(s.log.Bytes()[len(old):])
	if err := errors.Join(err, f.Close()); err != nil {
		s.w.t.Fatal(err)
	}
}

const (
	final = "final_answer"
	notes = "commentary"
)
