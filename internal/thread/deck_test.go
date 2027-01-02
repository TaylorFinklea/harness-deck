package thread

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func (w *world) deck(name string) string {
	w.t.Helper()
	w.app.CentralDir = filepath.Join(w.root, "deck")
	dir := filepath.Join(w.app.CentralDir, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		w.t.Fatal(err)
	}
	d, err := w.app.DeckFolder(name)
	if err != nil {
		w.t.Fatal(err)
	}
	w.conf[0].DeckReports = append(w.conf[0].DeckReports, d)
	return dir
}

func (w *world) deckQuestion(dir, run, project, prompt string) {
	w.t.Helper()
	file := filepath.Join(dir, run, "report.json")
	defer func() {
		if err := os.Chtimes(file, w.at, w.at); err != nil {
			w.t.Fatal(err)
		}
	}()
	w.write(file, fmt.Sprintf(`{"schema":"harness-deck/report@1","id":%q,"project":%q,"title":"Seeds","status":"awaiting-review","created":"2026-12-23T10:00:00-06:00","blocks":[{"type":"approval","id":"seed","prompt":%q}]}`, run, project, prompt))
}

func TestDeckIsOffForOldAndNewProjects(t *testing.T) {
	for _, old := range []bool{true, false} {
		w := newWorld(t, "Garden")
		root := w.conf[0].Checkouts[0]
		w.app.CentralDir = filepath.Join(root, ".harness/central")
		w.deckQuestion(filepath.Join(w.app.CentralDir, "garden"), "seed", "garden", "CANARY")
		if old {
			if err := w.app.Prepare(); err != nil {
				t.Fatal(err)
			}
			info, why := pin(root)
			if why != "" {
				t.Fatal(why)
			}
			w.write(filepath.Join(w.app.Dir, StateName), fmt.Sprintf(`{"schema":"harness-deck/thread@1","projects":[{"id":"old","name":"Garden","allowed":"2026-12-23T10:00:00Z","sources":[{"id":"src","kind":"checkout","label":"garden","path":%q,"inode":%d,"enrolled":"before"}],"records":[],"acts":[]}]}`, root, info.Sys().(*syscall.Stat_t).Ino))
		} else {
			w.init()
		}
		w.refresh(time.Hour)
		hasNot(t, w.all(), "CANARY")
		has(t, w.shown(), "Reports in Deck's own folder are not read.", "--deck-reports")
	}
}

func TestDeckMatchesBothNames(t *testing.T) {
	w := newWorld(t, "Worktree")
	dir := w.deck("garden")
	w.deckQuestion(dir, "one", "garden", "Keep the seeds?")
	w.deckQuestion(dir, "two", "Garden", "CANARY other case")
	w.deckQuestion(dir, "three", "", "CANARY blank")
	w.write(filepath.Join(dir, "four/report.json"), `{"schema":"harness-deck/report@1","id":"four","title":"CANARY missing","status":"done"}`)
	w.deckQuestion(filepath.Join(w.app.CentralDir, "other"), "five", "garden", "CANARY sibling")
	w.init().refresh(time.Hour)
	has(t, w.list(inNeed), "Keep the seeds?")
	has(t, w.shown(), "1 report was not used, because it names another project.", "2 reports were not used, because their project name is missing or unclear.")
	hasNot(t, w.all(), "CANARY", "no usable board. Some reports", "Reports in Deck's own folder are not read")
	w.fix("Keep the seeds", "This belongs to someone else.", false)
	has(t, w.list(inAway), "Keep the seeds")
	w.app.CentralDir = filepath.Join(w.root, "new")
	w.deckQuestion(filepath.Join(w.app.CentralDir, "garden"), "six", "garden", "CANARY moved")
	w.refresh(time.Hour)
	hasNot(t, w.all(), "CANARY")
	has(t, w.shown(), "This belongs to someone else.")
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	w.deckQuestion(dir, "seven", "garden", "CANARY replacement")
	w.refresh(time.Hour)
	hasNot(t, w.all(), "CANARY")
	has(t, w.shown(), "Another folder")
}

func TestDeckWithdrawalWinsDuringCheck(t *testing.T) {
	w := newWorld(t, "Garden").talk()
	dir := w.deck("garden")
	w.deckQuestion(dir, "one", "garden", "CANARY seeds?")
	w.deckQuestion(filepath.Join(w.conf[0].Checkouts[0], ".harness"), "two", "garden", "Project seeds?")
	w.init().refresh(time.Hour)
	w.fix("CANARY", "Private correction", true)
	has(t, w.raw(), "Private correction", "CANARY")
	e := w.conf[0]
	e.DeckReports = nil
	if err := w.app.Add(e); err == nil {
		t.Fatal("removed without consent")
	}
	other := *w.app
	w.hook = func() {
		if err := other.Add(w.agreed(e)); err != nil {
			t.Fatal(err)
		}
	}
	w.deckQuestion(dir, "two", "garden", "CANARY new?")
	w.at = w.at.Add(time.Hour)
	if err := w.app.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "projects changed") {
		t.Fatal(err)
	}
	hasNot(t, w.all(), "CANARY", "Private correction", dir, `"pair":`, `"device":`)
	has(t, w.raw(), "Project seeds?")
}

func TestDeckCopyWinsAndUnreadCopiesStayUncertain(t *testing.T) {
	w := newWorld(t, "Garden")
	local := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports")
	w.deckQuestion(local, "one", "garden", "Old copy?")
	w.deckQuestion(local, "two", "garden", "Only here?")
	w.init().refresh(time.Hour)
	hasNot(t, w.raw(), `"pair":`)
	w.done("Old copy")
	dir := w.deck("garden")
	w.deckQuestion(dir, "one", "garden", "Deck copy?")
	w.init().refresh(time.Hour)
	has(t, w.list(inNeed), "Deck copy?", "Only here?")
	hasNot(t, w.list(inAway), "Old copy")
	has(t, w.shown(), "both folders")
	w.write(filepath.Join(dir, "one/responses.json"), `{"version":1,"project":"garden","run":"one","responses":{"seed":{"block":"seed","value":"approved","at":"2026-12-23T14:30:00-06:00"}}}`)
	w.refresh(time.Hour)
	check := func() {
		t.Helper()
		if w.row("Deck copy").Kind != "Answered" || count(w.view().Projects[0].Rows, func(r *Row) bool { return r.Type == Decision }) != 2 {
			t.Error(w.shown())
		}
	}
	check()
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	w.refresh(time.Hour)
	check()
	has(t, w.list(inUnclear), "Only here?")
	hasNot(t, w.list(inNeed), "Old copy", "Deck copy", "Only here")
	if err := os.Rename(dir+"-old", dir); err != nil {
		t.Fatal(err)
	}
	w.refresh(time.Hour)
	has(t, w.list(inNeed), "Only here?")
}

// What is not used in Deck's folder says nothing about the reports in the checkout.
func TestOneBadReportInDeckDoubtsNoOther(t *testing.T) {
	w := newWorld(t, "Garden")
	w.app.Report = func(folder, _ string, _ int, _ string) string { return folder }
	w.deckQuestion(filepath.Join(w.conf[0].Checkouts[0], ".harness"), "one", "garden", "Only here?")
	dir := w.deck("garden")
	w.deckQuestion(dir, "two", "meadow", "CANARY")
	w.write(filepath.Join(dir, "three/report.json"), "broken")
	w.init().refresh(time.Hour)
	if r := w.row("Only here"); r.Group != inNeed || r.Deck != filepath.Join(w.conf[0].Checkouts[0], ".harness") {
		t.Errorf("%+v", r)
	}
	has(t, w.shown(), "it names another project")
	hasNot(t, w.all(), "CANARY", "meadow")
}

func TestDeckFolderIsNamedAsDeckSpellsIt(t *testing.T) {
	w := newWorld(t, "Garden")
	dir := w.deck("garden")
	w.deckQuestion(dir, "one", "garden", "Buy seeds?")
	if _, err := os.Lstat(filepath.Join(filepath.Dir(dir), "GARDEN")); err != nil {
		t.Skip("this disk tells the two names apart")
	}
	d, err := w.app.DeckFolder("GARDEN")
	if err != nil || d.Path != dir {
		t.Fatalf("%q, %v", d.Path, err)
	}
	w.conf[0].DeckReports = []DeckFolder{d}
	w.init().refresh(time.Hour)
	has(t, w.list(inNeed), "Buy seeds?")
}

func TestDeckFolderIsNamedOnlyIfThereAreSeveral(t *testing.T) {
	w := newWorld(t, "Garden")
	w.deckQuestion(w.deck("garden"), "one", "garden", "Buy seeds?")
	w.init().refresh(time.Hour)
	if r := w.row("Buy seeds"); r.Place != "" {
		t.Errorf("%q", r.Place)
	}
	w.deckQuestion(w.deck("garden-shop"), "two", "garden-shop", "Order bags?")
	w.init().refresh(time.Hour)
	if a, b := w.row("Buy seeds"), w.row("Order bags"); a.Place != "garden" || b.Place != "garden-shop" {
		t.Errorf("%q, %q", a.Place, b.Place)
	}
}

// The words that an answer was given to decide for these reports too.
func TestDeckAnswerToOtherWords(t *testing.T) {
	w := newWorld(t, "Garden")
	dir := w.deck("garden")
	w.deckQuestion(dir, "one", "garden", "Buy seeds?")
	w.init().refresh(time.Hour)
	w.write(filepath.Join(dir, "one/responses.json"), `{"version":1,"project":"garden","run":"one","responses":{"seed":{"block":"seed","value":"approved","at":"2026-12-23T12:30:00-06:00","asked":{"type":"approval","id":"seed","prompt":"Buy seeds?"}}}}`)
	if w.refresh(time.Hour); w.listed("Buy seeds") {
		t.Error("it is answered")
	}
	w.deckQuestion(dir, "one", "garden", "Buy a tractor?")
	w.refresh(time.Hour)
	if r := w.row("Buy a tractor"); r.Group != inNeed || !strings.Contains(r.Why, "it had other words then") {
		t.Errorf("%+v", r)
	}
}

func TestDeckCutDoesNotEndAnOlderQuestion(t *testing.T) {
	w := newWorld(t, "Garden")
	dir := w.deck("garden")
	w.deckQuestion(dir, "z", "garden", "Older seeds?")
	if err := os.Chtimes(filepath.Join(dir, "z/report.json"), noon, noon); err != nil {
		t.Fatal(err)
	}
	w.init().refresh(time.Hour)
	for i := range 200 {
		w.write(filepath.Join(dir, fmt.Sprint(i), "report.json"), fmt.Sprintf(`{"schema":"harness-deck/report@1","id":"%d","project":"garden","status":"done","created":"2025-01-01T01:00:00Z"}`, i))
	}
	w.refresh(time.Hour)
	if r := w.find(Decision, "Older seeds"); !r.Gone.IsZero() || !r.Unchecked {
		t.Errorf("%+v", r)
	}
	has(t, w.shown(), "newest")
}

func TestDeckOldFolderStaysSeparate(t *testing.T) {
	w := newWorld(t, "Garden")
	w.app.CentralDir = filepath.Join(w.conf[0].Checkouts[0], ".harness/central")
	dir := filepath.Join(w.app.CentralDir, "garden")
	w.deckQuestion(dir, "one", "garden", "Keep these?")
	w.deckQuestion(filepath.Join(w.app.CentralDir, "sibling"), "two", "garden", "CANARY sibling")
	d, err := w.app.DeckFolder("garden")
	if err != nil {
		t.Fatal(err)
	}
	w.conf[0].DeckReports = []DeckFolder{d}
	w.init().refresh(time.Hour)
	has(t, w.shown(), "Keep these?")
	hasNot(t, w.all(), "CANARY")
	w.app.CentralDir = filepath.Join(w.root, "new")
	w.refresh(time.Hour)
	hasNot(t, w.all(), "CANARY")
	has(t, w.shown(), "Keep these?")
	// Taking it back does not let the checkout read it.
	w.conf[0].DeckReports = nil
	if err := w.app.Add(w.agreed(w.conf[0])); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w.refresh(time.Hour)
		hasNot(t, w.all(), "CANARY", "Keep these?")
	}
}

// It is the same if nobody ever asked for Deck's folder, and only central_dir moved on.
func TestDeckFormerFolderIsNotTheCheckouts(t *testing.T) {
	w := newWorld(t, "Garden", "Meadow")
	root := w.conf[0].Checkouts[0]
	w.deckQuestion(filepath.Join(root, ".harness/reports"), "own", "garden", "Water the beds?")
	w.app.CentralDir = filepath.Join(root, ".harness/central")
	w.deckQuestion(filepath.Join(w.app.CentralDir, "garden"), "one", "garden", "CANARY one")
	w.init()
	w.app.CentralDir = filepath.Join(w.root, "new")
	for range 2 {
		w.refresh(time.Hour)
		has(t, w.list(inNeed), "Water the beds?")
		hasNot(t, w.all(), "CANARY")
	}
	if err := w.app.Remove("Garden"); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.raw(), root)
}

// Nothing was published yet when Thread looked, and the place cannot be looked at later.
func TestDeckFormerFolderThatCameLate(t *testing.T) {
	w := newWorld(t, "Garden", "Meadow")
	root := w.conf[0].Checkouts[0]
	w.app.CentralDir = filepath.Join(root, ".harness/central")
	w.init().refresh(time.Hour)
	w.deckQuestion(filepath.Join(w.app.CentralDir, "garden"), "one", "garden", "CANARY one")
	w.app.CentralDir = filepath.Join(w.root, "new")
	w.refresh(time.Hour)
	hasNot(t, w.all(), "CANARY")
	if err := os.RemoveAll(filepath.Join(root, ".harness")); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(root, ".harness"), "a file")
	w.deckQuestion(filepath.Join(w.conf[1].Checkouts[0], ".harness"), "two", "meadow", "Mow it?")
	w.refresh(time.Hour)
	has(t, w.list(inNeed), "Mow it?")
}

// A new central_dir inside the folder that was agreed to holds the reports of all projects.
func TestDeckMovedIntoTheNamedFolder(t *testing.T) {
	for _, below := range []string{"all", "."} {
		w := newWorld(t, "Garden")
		dir := w.deck("garden")
		w.deckQuestion(dir, "one", "garden", "Keep these?")
		w.init().refresh(time.Hour)
		w.app.CentralDir = filepath.Join(dir, below)
		w.deckQuestion(filepath.Join(w.app.CentralDir, "garden"), "two", "garden", "CANARY not agreed")
		w.deckQuestion(filepath.Join(w.app.CentralDir, "sibling"), "three", "garden", "CANARY sibling")
		w.refresh(time.Hour)
		hasNot(t, w.all(), "CANARY")
		has(t, w.shown(), "Keep these?")
		w.app.CentralDir = filepath.Join(w.root, "deck") // and back again
		if w.refresh(time.Hour); below != "." {          // or they are in the folder that was agreed to
			hasNot(t, w.all(), "CANARY")
		}
		has(t, w.list(inNeed), "Keep these?")
	}
}

// The same inside a checkout. The folder that was agreed to is not lost for good.
func TestDeckNamedFolderInACheckoutComesBack(t *testing.T) {
	w := newWorld(t, "Garden")
	deck := filepath.Join(w.conf[0].Checkouts[0], ".harness/central")
	w.app.CentralDir = deck
	w.deckQuestion(filepath.Join(deck, "garden"), "one", "garden", "Keep these?")
	d, err := w.app.DeckFolder("garden")
	if err != nil {
		t.Fatal(err)
	}
	w.conf[0].DeckReports = []DeckFolder{d}
	w.init().refresh(time.Hour)
	for _, central := range []string{filepath.Join(deck, "garden"), deck} {
		w.app.CentralDir = central
		w.refresh(time.Hour)
	}
	has(t, w.list(inNeed), "Keep these?")
}

// A copy that left Deck's folder does not hide the one in the checkout, whatever else is there.
func TestDeckCopyThatLeftHidesNothing(t *testing.T) {
	for name, other := range map[string]string{"broken": "broken", "of another project": `{"schema":"harness-deck/report@1","id":"x","project":"meadow","status":"done"}`} {
		w := newWorld(t, "Garden")
		w.deckQuestion(filepath.Join(w.conf[0].Checkouts[0], ".harness"), "one", "garden", "Delete the shed?")
		dir := w.deck("garden")
		w.deckQuestion(dir, "one", "garden", "Paint the shed?")
		w.write(filepath.Join(dir, "x/report.json"), other)
		w.init().refresh(time.Hour)
		has(t, w.list(inNeed), "Paint the shed?")
		hasNot(t, w.shown(), "Delete the shed?")
		if err := os.RemoveAll(filepath.Join(dir, "one")); err != nil {
			t.Fatal(err)
		}
		w.refresh(time.Hour)
		if group := w.row("Delete the shed").Group; group != inUnclear && name == "broken" || group != inNeed && name != "broken" {
			t.Errorf("%s: it is in %q", name, group)
		}
	}
}

// Two files of one run in Deck's folder say nothing certain, and nor does the checkout's copy.
func TestDeckDoubtAboutARunIsForItsCopyToo(t *testing.T) {
	w := newWorld(t, "Garden")
	local := filepath.Join(w.conf[0].Checkouts[0], ".harness")
	w.deckQuestion(local, "one", "garden", "Paint the shed?")
	w.deckQuestion(local, "two", "garden", "Water the beds?")
	dir := w.deck("garden")
	w.deckQuestion(dir, "one", "garden", "Paint the shed?")
	w.write(filepath.Join(dir, "again/report.json"), `{"schema":"harness-deck/report@1","id":"one","project":"garden","status":"done"}`)
	w.init().refresh(time.Hour)
	if a, b := w.row("Paint the shed"), w.row("Water the beds"); a.Group != inUnclear || b.Group != inNeed {
		t.Errorf("%q, %q", a.Group, b.Group)
	}
}

func TestDeckReportThatMovedShowsOnce(t *testing.T) {
	w := newWorld(t, "Garden")
	from, dir := filepath.Join(w.conf[0].Checkouts[0], ".harness/one"), w.deck("garden")
	w.deckQuestion(filepath.Dir(from), "one", "garden", "Paint the shed?")
	w.init().refresh(time.Hour)
	if err := os.Rename(from, filepath.Join(dir, "one")); err != nil {
		t.Fatal(err)
	}
	w.refresh(time.Hour)
	if n := count(w.view().Projects[0].Rows, func(r *Row) bool { return strings.HasPrefix(r.Title, "Paint the shed") }); n != 1 || w.row("Paint the shed").Group != inNeed {
		t.Errorf("%d times: %s", n, w.shown())
	}
	w.conf[0].DeckReports = nil
	if err := w.app.Add(w.agreed(w.conf[0])); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.raw(), `"pair":`)
}

// What a message says about an item goes with the folder that it came from.
func TestDeckWithdrawalLeavesNoNames(t *testing.T) {
	p := &Project{Sources: []*Source{{ID: "stays", Kind: checkout}}, Records: []*Record{{ID: "mine", Source: "stays", Part: reports}}}
	p.Acts = []*Act{{N: 1, Kind: Copy, Item: "mine", On: []Stand{{ID: "mine", Of: "stays"}}, Told: []Stand{{ID: "theirs", Of: "gone"}}, Near: []string{"mine", "theirs"}, Text: "words"}}
	p.forget()
	if len(p.Acts) != 1 || p.Acts[0].Text != "" || len(p.Acts[0].Told) != 0 || len(p.Acts[0].Near) != 1 {
		t.Errorf("%+v", p.Acts)
	}
}

func TestDeckFailedFirstRead(t *testing.T) {
	w := newWorld(t, "Garden")
	dir := w.deck("garden")
	w.deckQuestion(filepath.Join(w.conf[0].Checkouts[0], ".harness"), "one", "garden", "Keep these?")
	w.init()
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	w.refresh(time.Hour)
	if r := w.row("Keep these"); r.Group != inUnclear || !r.r.Unchecked || r.Deck != "" {
		t.Errorf("%+v", r)
	}
}
