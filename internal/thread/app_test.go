package thread

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/threadsource"
)

// ---- which sources are read ----

func TestEnrollmentIsExact(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden", "Kiln").talk()
	link := filepath.Join(w.root, "link")
	if err := os.Symlink(w.conf[0].Checkouts[0], link); err != nil {
		t.Fatal(err)
	}
	inner := w.checkout("garden") + "/inner/garden"
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(e *Enrollment){
		"no name":           func(e *Enrollment) { e.Name = "" },
		"email as name":     func(e *Enrollment) { e.Name = "a@example.com" },
		"two lines as name": func(e *Enrollment) { e.Name = "a\nb" },
		"no checkout":       func(e *Enrollment) { e.Checkouts = nil },
		"relative":          func(e *Enrollment) { e.Checkouts[0] = "kiln" },
		"missing":           func(e *Enrollment) { e.Checkouts[0] += "-gone" },
		"a file":            func(e *Enrollment) { e.Checkouts[0] += "/file"; w.write(e.Checkouts[0], "x") },
		"link":              func(e *Enrollment) { e.Checkouts[0] = link },
		"twice":             func(e *Enrollment) { e.Checkouts = append(e.Checkouts, e.Checkouts[0]) },
		"same folder name":  func(e *Enrollment) { e.Checkouts = append(e.Checkouts, inner) },
		"not a thread":      func(e *Enrollment) { e.Conversation = w.root + "/.codex/sessions/2026/12/22/rollout-latest.jsonl" },
		"outside of codex":  func(e *Enrollment) { e.Conversation = "/etc/rollout-2026-12-22T09-00-00-" + talkID + ".jsonl" },
		"dots in the path": func(e *Enrollment) {
			e.Conversation = w.root + "/.codex/sessions/2026/12/22/../22/rollout-2026-12-22T09-00-00-" + talkID + ".jsonl"
		},
		"private inside it": func(e *Enrollment) { e.Checkouts[0] = w.root },
	} {
		e := Enrollment{Name: "Garden", Checkouts: []string{w.conf[0].Checkouts[0]}, Conversation: w.conf[0].Conversation}
		change(&e)
		if w.app.Check(e) == nil || w.app.Add(e) == nil {
			t.Errorf("%s was accepted", name)
		}
		if _, err := os.Lstat(w.app.Dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s left a folder", name)
		}
	}
	if err := w.app.Check(w.conf[0]); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(w.app.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a look at what would be read saved something")
	}
	w.init()
	for name, e := range map[string]Enrollment{
		"a checkout of another project":   {Name: "Loom", Checkouts: []string{w.conf[1].Checkouts[0]}},
		"the conversation of another one": {Name: "Loom", Checkouts: []string{w.checkout("loom")}, Conversation: w.conf[0].Conversation},
	} {
		if err := w.app.Add(e); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAddingAgainKeepsOnlyTheSameSources(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.conf[0].Checkouts = append(w.conf[0].Checkouts, w.checkout("garden second"))
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.boardIn(w.conf[0].Checkouts[1], "2026-12-23", "## Needs you\n- Pick the CANARY-SECOND pot\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you check the CANARY-TALK sensor?")}
	w.init().refresh(time.Hour)
	first := w.find(Need, "seed").First
	w.fix("seed order", "It waits for the price.", true)
	w.done("CANARY-SECOND")
	w.done("CANARY-TALK")
	w.conf[0].Checkouts, w.conf[0].Conversation = w.conf[0].Checkouts[:1], ""
	w.at = w.at.Add(time.Hour)
	w.init()
	hasNot(t, w.all(), "CANARY", talkID)
	w.refresh(time.Hour)
	if r := w.find(Need, "seed"); !r.First.Equal(first) || w.row("seed").Note != "It waits for the price." || w.row("seed").News != "" {
		t.Errorf("the history of an unchanged source was lost: %+v", r)
	}
	hasNot(t, w.all(), "CANARY")
}

func TestAReplacedCheckoutIsNotRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you check the CANARY-TALK sensor?")}
	w.init().refresh(time.Hour)
	dir := w.conf[0].Checkouts[0]
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	w.board(0, "2026-12-23", "## Needs you\n- CANARY-OTHER\n")
	calls := w.calls
	w.refresh(time.Hour)
	has(t, w.shown(), "Another folder is now at this path.", "Choose the seed order")
	hasNot(t, w.shown(), "CANARY") // the conversation was granted for the folder that is gone
	if w.calls != calls {
		t.Error("the conversation was read for another folder")
	}
	if err := errors.Join(os.RemoveAll(dir), os.Symlink(dir+"-old", dir)); err != nil {
		t.Fatal(err)
	}
	has(t, w.shown(), "has a link in its path")
}

func TestARenamedComputerHasToBeAddedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you check the CANARY sensor?")}
	w.init().refresh(time.Hour)
	calls := w.calls
	w.app.Host = "renamed-mac"
	w.refresh(time.Hour)
	has(t, w.shown(), "This computer had another name when this was added.")
	hasNot(t, w.shown(), "CANARY")
	if w.calls != calls {
		t.Error("it was read under another name")
	}
}

// ---- withdrawal ----

func TestAWithdrawalWinsOverARunningCheck(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(w *world, other *App) error{
		"the project": func(_ *world, other *App) error { return other.Remove("garden") },
		"everything":  func(_ *world, other *App) error { return other.Remove("") },
		"its conversation": func(w *world, other *App) error {
			e := w.conf[0]
			e.Conversation = ""
			return other.Add(w.agreed(e))
		},
		"added again":            func(w *world, other *App) error { return other.Add(w.conf[0]) },
		"removed, and added too": func(w *world, other *App) error { return errors.Join(other.Remove("Garden"), other.Add(w.conf[0])) },
	} {
		w := newWorld(t, "Garden").talk()
		w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you check the CANARY-TALK sensor?")}
		w.init()
		other := *w.app
		w.hook = func() { // from another process, while this one reads
			w.hook = nil
			if err := change(w, &other); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		w.at = w.at.Add(time.Hour)
		err := w.app.Refresh(t.Context())
		if name == "everything" || name == "the project" {
			if err == nil || len(w.view().Projects) != 0 {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		hasNot(t, w.all(), "CANARY")
		for _, r := range w.state().Projects[0].Records {
			t.Errorf("%s: a read for the earlier permission was used: %+v", name, r)
		}
		if w.refresh(time.Hour); name != "its conversation" {
			has(t, w.shown(), "CANARY-TALK")
		}
	}
}

func TestRemovingAllWorksWithADamagedState(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose CANARY seeds\n")
	w.init().refresh(time.Hour)
	path := filepath.Join(w.app.Dir, StateName)
	good := w.raw()
	for name, bad := range map[string]string{"cut": good[:len(good)/2], "unknown field": `{"x":1,` + good[1:], "other schema": strings.Replace(good, Schema, "harness-deck/thread@9", 1), "empty": "", "two": good + good} {
		w.write(path, bad)
		_, err := w.app.View()
		if err != errState || w.app.Refresh(t.Context()) != errState || w.app.Add(w.conf[0]) != errState || w.app.Tidy() != errState {
			t.Errorf("%s: %v", name, err)
		}
		if w.raw() != bad {
			t.Errorf("%s: a state in doubt has to be left alone", name)
		}
	}
	if err := w.app.Remove(""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("it stayed")
	}
	w.init().refresh(time.Hour)
	w.row("CANARY")
}

// ---- the private folder ----

func TestThePrivateFolderIsStrict(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	dir := w.app.Dir
	refused := func(name string, prepare func()) {
		t.Helper()
		os.RemoveAll(dir)
		prepare()
		if err := w.app.Add(w.conf[0]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	refused("an open folder", func() { os.Mkdir(dir, 0o700); os.Chmod(dir, 0o755) })
	refused("a link", func() { os.Mkdir(dir+"-x", 0o700); os.Symlink(dir+"-x", dir) })
	refused("a folder with files", func() { os.Mkdir(dir, 0o700); w.write(filepath.Join(dir, "mine.txt"), "mine") })
	if data, _ := os.ReadFile(filepath.Join(dir, "mine.txt")); string(data) != "mine" {
		t.Error("a refused folder has to stay as it was")
	}
	os.RemoveAll(dir)
	w.init().refresh(time.Hour)
	list, err := os.ReadDir(dir)
	if err != nil || len(list) == 0 {
		t.Fatal(err)
	}
	for _, e := range list {
		if info, err := e.Info(); err != nil || info.Mode() != 0o600 {
			t.Errorf("%s: %v %v", e.Name(), info.Mode(), err)
		}
	}
	// A state that has a second name could be read elsewhere, or changed from there.
	if err := os.Link(filepath.Join(dir, StateName), filepath.Join(w.root, "second-name")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.app.View(); err != errState {
		t.Error("a state with a second name was used")
	}
	// Removing leaves what it did not make.
	w.write(filepath.Join(dir, "mine.txt"), "mine")
	if err := w.app.Remove(""); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "mine.txt")); string(data) != "mine" {
		t.Error("something else was removed")
	}
}

func TestOneCheckAtATimeAndAStopKeepsTheRest(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	state := w.raw()
	ctx, cancel := context.WithCancel(t.Context())
	other := *w.app
	w.hook = func() {
		if err := other.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "another check") {
			t.Errorf("a second check ran: %v", err)
		}
		cancel()
	}
	w.at = w.at.Add(time.Hour)
	if w.app.Refresh(ctx) == nil {
		t.Error("a stopped check has to say so")
	}
	if w.raw() != state {
		t.Error("a stopped check changed something")
	}
	if w.hook, w.at = nil, w.at.Add(-2*time.Hour); w.app.Refresh(t.Context()) == nil {
		t.Error("the clock went back")
	}
	none := newWorld(t)
	if err := none.app.Refresh(t.Context()); err != errNone && !errors.Is(err, fs.ErrNotExist) {
		t.Error(err)
	}
	if err := none.app.Prepare(); err != nil {
		t.Fatal(err)
	}
	if v, err := none.app.View(); err != nil || len(v.Projects) != 0 {
		t.Errorf("without a project there is an empty page: %v", err)
	}
}

// ---- what is kept, and what is shown ----

func TestNothingPrivateGetsIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-10", "## Needs you\n- Look in /Volumes/Garden/secret-place now\n- Set token=abcdefgh12345678 first\n- Open https://example.com/CANARY-LINK\n")
	at := noon.Add(-time.Hour)
	w.write(filepath.Join(w.conf[0].Checkouts[0], ".git/logs/HEAD"), fmt.Sprintf("%s %040x A Person <person@example.com> %d -0600\tcommit: CANARY-SUBJECT\n", strings.Repeat("0", 40), 1, at.Unix()))
	w.items = []Item{lead("1", at, "Can you change the CANARY password?"), user("2", at, "My phone number is +1 555 0100 200.")}
	w.init().refresh(time.Hour)
	hasNot(t, w.raw(), "CANARY", "person@example.com", "secret-place", "abcdefgh12345678")
	hasNot(t, w.shown(), "CANARY", w.root, talkID, "test-mac", "person@example.com")
	has(t, w.shown(), "The board is dated Dec 10, and the repository moved since.")
}

func TestTheReaderAndTheBriefingWorkTogether(t *testing.T) {
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	s := w.real()
	at := func(m int) time.Time { return noon.Add(time.Duration(m) * time.Minute) }
	for i := range 150 {
		s.say(at(-200+i), notes, "CANARY-PROGRESS")
	}
	s.say(at(-30), "user", "Don't publish the garden guide yet. The backup comes first.")
	s.say(at(-20), final, "The seed list was published. The phone still shows the old one. Can you press the \"Allow\" button on the test phone?")
	s.save()
	w.init().refresh(time.Hour)
	ask := w.find(Ask, `Press the "Allow" button`)
	if w.count("need") != 2 || w.count("unclear") != 0 || w.find(Hold, "garden guide").Nearby != "The backup comes first." {
		t.Fatalf("%s | %s", w.list("need"), w.list("unclear"))
	}
	hasNot(t, w.all(), "CANARY")

	// A message that cannot be shown puts what it may correct in doubt, and no more.
	w.done(`Allow`)
	s.say(at(70), "user", "Stop, CANARY says \"never mind what I wrote about the phone\".")
	s.save()
	w.refresh(time.Hour)
	if row := w.row("Allow"); row.Group != inAway {
		t.Errorf("a gap is no news against what the owner said: %+v", row)
	}
	has(t, w.list("need"), "Needs you//Choose the seed order")
	hasNot(t, w.all(), "CANARY")
	if w.find(Ask, "Allow").ID != ask.ID {
		t.Error("the identity changed between checks")
	}

	// A damaged file is not used, and what was known and said stays.
	path := w.conf[0].Conversation
	w.write(path, "{CANARY\n"+s.log.String())
	w.refresh(time.Hour)
	has(t, w.shown(), "The conversation file was replaced")
	hasNot(t, w.shown(), "CANARY")
	if w.row("Allow").Group != inAway {
		t.Error("it came back because its source is unreadable")
	}
	// Even the full file does not end that doubt. Removing and adding the project does.
	w.write(path, s.log.String())
	w.refresh(time.Hour)
	has(t, w.shown(), "The conversation file was replaced")
	if err := w.app.Remove("Garden"); err != nil {
		t.Fatal(err)
	}
	w.init().refresh(time.Hour)
	hasNot(t, w.shown(), "The conversation file was replaced")
	if w.row("Allow").Group == inAway {
		t.Error("a removed project left feedback behind")
	}
}

func TestAFailedConversationKeepsWhatWasKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you unlock the soil sensor?")}
	w.init().refresh(time.Hour)
	w.err = errors.New("/Users/someone/private CANARY-ERROR")
	w.refresh(time.Hour)
	has(t, w.shown(), "Conversation not read", "Unlock the soil sensor")
	hasNot(t, w.all(), "CANARY-ERROR")
	w.err, w.part, w.items = nil, true, nil // a partial read proves no absence
	w.refresh(time.Hour)
	if r := w.find(Ask, "soil"); !r.Unchecked || !r.Gone.IsZero() {
		t.Errorf("%+v", r)
	}
	w.part = false
	w.refresh(time.Hour)
	if r := w.find(Ask, "soil"); r.Gone.IsZero() || r.Settled != "" {
		t.Errorf("a full read without it leaves it in doubt: %+v", r)
	}
	w.app.Read, w.items = nil, nil
	w.refresh(time.Hour)
	has(t, w.shown(), "This build has no conversation reader yet.")
}

func TestABusyProjectDoesNotFillTheFirstPlaces(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "One", "Two")
	w.board(0, "2026-12-23", "## Needs you\n- Alpha pot\n- Beta pot\n- Gamma pot\n- Delta pot\n")
	w.board(1, "2026-12-23", "## Needs you\n- Omega pot\n")
	w.init().refresh(time.Hour)
	first := map[string]int{}
	for _, p := range w.view().Projects {
		for _, r := range p.Rows {
			if r.Band == "first" {
				first[p.Name]++
			}
		}
	}
	if first["Two"] != 1 || first["One"] == 0 {
		t.Errorf("%v", first)
	}
}

func TestTooManyProjectsAreRefusedBeforeTheQuestion(t *testing.T) {
	t.Parallel()
	var names []string
	for i := range maxProjects + 1 {
		names = append(names, fmt.Sprintf("Plot %d", i+1))
	}
	w := newWorld(t, names...)
	last := w.conf[maxProjects]
	if err := w.app.Check(last); err != nil {
		t.Fatal(err)
	}
	w.conf = w.conf[:maxProjects]
	w.init()
	if err := w.app.Check(last); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Error(err)
	}
	if err := w.app.Check(w.conf[0]); err != nil {
		t.Error("adding one of them again needs no room:", err)
	}
}

func TestAWrongClockIsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.init().refresh(24 * time.Hour)
	w.at = w.at.Add(-24 * time.Hour)
	if err := w.app.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "Dec 24 2026, 12:00 PM") {
		t.Error(err)
	}
}

// A first start that was stopped before its folder was marked can be tried again.
func TestAnUnfinishedFolderIsTakenOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	left := filepath.Join(w.app.Dir, ".harness-deck-thread.ABC.new")
	if err := errors.Join(os.Mkdir(w.app.Dir, 0o700), os.WriteFile(left, []byte("har"), 0o600)); err != nil {
		t.Fatal(err)
	}
	w.init()
	if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
		t.Error("the unfinished file stayed", err)
	}
}

func TestThePrivateFolderMayStillHaveToBeMade(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link, nowhere := filepath.Join(root, "real"), filepath.Join(root, "link"), filepath.Join(root, "nowhere")
	if err := errors.Join(os.Mkdir(real, 0o700), os.Symlink(real, link), os.Symlink(filepath.Join(root, "gone"), nowhere)); err != nil {
		t.Fatal(err)
	}
	if got, err := physical(filepath.Join(link, "a", "b", "Thread")); err != nil || got != filepath.Join(real, "a", "b", "Thread") {
		t.Error(got, err)
	}
	if got, err := physical(filepath.Join(nowhere, "a", "Thread")); err == nil {
		t.Error(got)
	}
	// So a folder that would come to lie in a checkout is noticed before it exists.
	w := newWorld(t, "Garden")
	in := filepath.Join(root, "in")
	if err := os.Symlink(w.conf[0].Checkouts[0], in); err != nil {
		t.Fatal(err)
	}
	w.app.Dir = filepath.Join(in, "new", "Thread")
	if err := w.app.Check(w.conf[0]); err == nil {
		t.Error("the private folder would be in the project")
	}
}

// Each project has a color and a sign of its own, as long as there is room for it.
func TestEveryProjectHasItsOwnColorAndSign(t *testing.T) {
	t.Parallel()
	css, err := pageFiles.ReadFile("page/thread.css")
	if err != nil {
		t.Fatal(err)
	}
	js, err := pageFiles.ReadFile("page/thread.js")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i := range maxProjects {
		_, rest, ok := strings.Cut(string(css), fmt.Sprintf(".ib-color%d { --p:", i))
		if !ok {
			t.Errorf("no color %d", i)
			continue
		}
		color, _, _ := strings.Cut(rest, ";")
		if j, twice := seen[color]; twice {
			t.Errorf("%d and %d have the same color", i, j)
		}
		seen[color] = i
		if !strings.Contains(string(js), fmt.Sprintf(" %d: '", i)) {
			t.Errorf("no sign %d", i)
		}
	}
}

// The color is how you find a project again, so it stays when others come and go.
func TestAProjectKeepsItsColor(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "One", "Two", "Three", "Four")
	last := w.conf[3]
	w.conf = w.conf[:3]
	w.init()
	colors := func() string {
		var list []string
		for _, p := range w.view().Projects {
			list = append(list, fmt.Sprint(p.Name, " ", p.Color))
		}
		return strings.Join(list, ", ")
	}
	if got := colors(); got != "One 0, Two 1, Three 2" {
		t.Fatal(got)
	}
	if err := w.app.Remove("One"); err != nil {
		t.Fatal(err)
	}
	if got := colors(); got != "Two 1, Three 2" {
		t.Error("after one is gone:", got)
	}
	if err := w.app.Add(last); err != nil {
		t.Fatal(err)
	}
	if err := w.app.Add(w.conf[1]); err != nil { // once more, with the same sources
		t.Fatal(err)
	}
	if got := colors(); got != "Two 1, Three 2, Four 0" {
		t.Error("after another came:", got)
	}
}

// What was saved before projects had a color gets them in the order of the projects.
func TestOlderStateGetsColors(t *testing.T) {
	t.Parallel()
	st := &State{Projects: []*Project{{}, {}, {Color: 1}, {}}}
	st.color()
	for i, want := range []int{0, 2, 1, 3} {
		if st.Projects[i].Color != want {
			t.Errorf("project %d has %d", i, st.Projects[i].Color)
		}
	}
}

// Leaving out the conversation is a choice. It is named where the sources are, and it is no gap.
func TestAProjectWithoutAConversationHasNoGap(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Alpha pot\n")
	w.init().refresh(time.Hour)
	p := w.view().Projects[0]
	if p.Limit != "" {
		t.Errorf("a gap: %q", p.Limit)
	}
	if !slices.ContainsFunc(p.Read[0].Notes, func(s string) bool { return strings.Contains(s, "--conversation") }) {
		t.Errorf("not said: %q", p.Read[0].Notes)
	}
}

// An empty folder is read without a fault, but that is no evidence that nothing waits.
func TestAProjectWithNothingToReadSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Empty", "Garden", "Reports", "Deck")
	deck := filepath.Join(w.root, "deck", "empty")
	w.app.CentralDir = filepath.Dir(deck)
	if err := os.MkdirAll(deck, 0o700); err != nil {
		t.Fatal(err)
	}
	folder, why := w.app.DeckFolder("empty")
	if why != nil {
		t.Fatal(why)
	}
	w.conf[3].DeckReports = []DeckFolder{folder}
	w.board(1, "2026-12-23", "## Later\n### [later] Alpha pot\n")
	w.conf[2].Checkouts = []string{w.checkout("reports")}
	w.write(filepath.Join(w.conf[2].Checkouts[0], ".harness/reports/one/report.json"), `{"schema":"harness-deck/report@1","id":"one","project":"reports","harness":"codex","title":"Pots","status":"awaiting-review","created":"2026-12-23T10:00:00Z","blocks":[{"type":"ask","id":"q","prompt":"Which pot?","mode":"text"}]}`)
	w.init()
	if p := w.view().Projects[0]; p.Bare {
		t.Error("said before anything was read")
	}
	w.refresh(time.Hour)
	for i, bare := range []bool{true, false, false, true} {
		p := w.view().Projects[i]
		if p.Bare != bare || bare != strings.Contains(p.Limit, "No board and no recent report") {
			t.Errorf("%s: bare %v, %q", p.Name, p.Bare, p.Limit)
		}
	}
}

// A home folder behind a link is common on Linux. The reader follows no link, so the file is
// kept under the real folder, whichever way it was named.
func TestAConversationUnderALinkedHome(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	linked := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(w.root, linked); err != nil {
		t.Fatal(err)
	}
	e := w.conf[0]
	for _, path := range []string{e.Conversation, strings.Replace(e.Conversation, w.root, linked, 1)} {
		e.Conversation = path
		p, err := e.enroll("test-mac", linked)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		} else if got := p.Sources[1].Grant.Path; got != w.conf[0].Conversation {
			t.Errorf("kept %s", got)
		}
	}
}

// Another version of Codex is the likely reason, so it is named.
func TestAnotherKindOfConversationIsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.init()
	w.err = threadsource.ErrForm
	w.refresh(time.Hour)
	has(t, w.shown(), "Codex "+threadsource.Versions)
}

// Without the commits nobody can tell if a board is out of date, so that is a gap.
func TestHistoryThatCannotBeReadIsAGap(t *testing.T) {
	t.Parallel()
	zero, one := strings.Repeat("0", 40), strings.Repeat("1", 40)
	good := fmt.Sprintf("%s %s A <a@b.example> %d +0000\tcommit: x\n", zero, one, noon.Unix()-3600)
	for name, c := range map[string]struct {
		log string
		gap bool
	}{"none": {"", false}, "good": {good, false}, "malformed": {good + "nonsense\n", true}} {
		w := newWorld(t, "Garden")
		w.board(0, "2026-12-23", "## Later\n### [later] Alpha pot\n")
		if c.log != "" {
			git := filepath.Join(w.conf[0].Checkouts[0], ".git")
			w.write(filepath.Join(git, "HEAD"), "ref: refs/heads/main\n")
			w.write(filepath.Join(git, "logs/HEAD"), c.log)
			w.write(filepath.Join(git, "logs/refs/heads/main"), good)
		}
		w.init()
		w.refresh(time.Hour)
		if p := w.view().Projects[0]; strings.Contains(p.Limit, "Some commits not read") != c.gap {
			t.Errorf("%s: %q, %+v", name, p.Limit, p.Read)
		}
	}
}
