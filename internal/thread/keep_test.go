package thread

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const day = 24 * time.Hour

func (w *world) tidy(after time.Duration) {
	w.t.Helper()
	w.at = w.at.Add(after)
	if err := w.app.Tidy(); err != nil {
		w.t.Fatal(err)
	}
}

// titled is the row with exactly this title.
func (w *world) titled(title string) *Row {
	w.t.Helper()
	for _, r := range w.view().Projects[0].Rows {
		if r.Title == title {
			return r
		}
	}
	w.t.Fatalf("no row is called %q", title)
	return nil
}

func (w *world) listed(title string) bool {
	return strings.Contains(w.list("need")+w.list("unclear")+w.list("copied"), title)
}

// Whatever happens to an item and to its source, the owner's words go seven days after
// it left the lists, and not before. An open item that nothing took away stays.
func TestTheOwnersWordsLeaveSevenDaysAfterTheItemInEveryCase(t *testing.T) {
	t.Parallel()
	const with, without = "## Needs you\n- Choose the CANARY order\n- Pick a pot\n", "## Needs you\n- Pick a pot\n"
	acts := map[string]func(w *world) (off time.Time){
		"open":   func(w *world) time.Time { w.fix("CANARY", "MINE", true); return w.at },
		"closed": func(w *world) time.Time { w.fix("CANARY", "MINE", false); return w.at },
		"noted then done": func(w *world) time.Time {
			w.fix("CANARY", "MINE", true)
			w.tidy(5 * day)
			w.done("CANARY")
			return w.at
		},
		"closed and copied": func(w *world) time.Time {
			w.fix("CANARY", "MINE", false)
			off := w.at
			w.tidy(4 * day)
			if _, err := w.say(w.row("CANARY"), Say{Kind: Copy, Text: "Please look."}); err != nil {
				w.t.Fatal(err)
			}
			return off
		},
		"closed, opened, taken back": func(w *world) time.Time {
			w.fix("CANARY", "MINE", false)
			w.tidy(4 * day)
			n, err := w.say(w.row("CANARY"), Say{Kind: Open})
			if err != nil {
				w.t.Fatal(err)
			}
			w.tidy(day)
			w.undo(n)
			return w.at
		},
	}
	events := map[string]struct {
		first func(w *world)
		daily bool
		stays int // on the lists, in days, if it is open. The board entry was read on day 0
	}{
		"nobody checks":              {func(w *world) {}, false, 56},
		"checked daily":              {func(w *world) {}, true, 70},
		"it leaves":                  {func(w *world) { w.board(0, "2026-12-24", without); w.refresh(time.Hour) }, false, 7},
		"it leaves, checked daily":   {func(w *world) { w.board(0, "2026-12-24", without); w.refresh(time.Hour) }, true, 7},
		"it leaves during a break":   {func(w *world) { w.board(0, "2026-12-24", without); w.tidy(12 * day); w.refresh(time.Hour) }, false, 19},
		"the board is broken once":   {func(w *world) { w.board(0, "2026-12-24", "garbage\n"+with); w.refresh(time.Hour) }, false, 56},
		"the board is broken, daily": {func(w *world) { w.board(0, "2026-12-24", "garbage\n"+with); w.refresh(time.Hour) }, true, 56},
	}
	for did, act := range acts {
		for name, event := range events {
			for _, where := range []string{board, conversation} {
				if where == conversation && name != "nobody checks" && name != "checked daily" {
					continue
				}
				t.Run(did+", "+name+", "+where, func(t *testing.T) {
					t.Parallel()
					w := newWorld(t, "Garden").talk()
					w.board(0, "2026-12-23", map[string]string{board: with, conversation: without}[where])
					if where == conversation {
						w.items = []Item{lead("1", noon, "Can you check the CANARY sensor?")}
					}
					w.init().refresh(time.Hour)
					start := w.at
					left, gone := act(w), time.Time{}
					event.first(w)
					for w.at.Before(start.Add(70*day)) && gone.IsZero() {
						if w.listed("CANARY") {
							left = w.at
						}
						if !strings.Contains(w.raw(), "MINE") {
							gone = w.at
							break
						}
						if event.daily && where == board {
							w.refresh(day / 4)
						} else {
							w.tidy(day / 4)
						}
					}
					stays := event.stays
					if where == conversation {
						stays = 7
					}
					if did != "open" && name == "it leaves during a break" {
						if strings.Contains(w.raw(), "MINE") {
							t.Error("the words of a closed item are still there")
						}
						return // they went during the break, which this cannot time
					}
					days := func(d time.Duration) float64 { return d.Hours() / 24 }
					if did == "open" {
						if on := days(left.Sub(start)); on < float64(stays)-1 || on > float64(stays)+1 {
							t.Errorf("it was on the lists for %.1f days and not for %d", on, stays)
						}
						if stays == 70 {
							if !gone.IsZero() {
								t.Error("the note of an open item went")
							}
							return
						}
					}
					if after := days(gone.Sub(left)); gone.IsZero() || after < 7 || after > 8 {
						t.Errorf("the note went %.1f days after the item", after)
					}
				})
			}
		}
	}
}

func TestDoneAfterABreakCanBeTakenBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
	w.init().refresh(time.Hour)
	w.tidy(8 * day)
	n := w.done("seed order")
	if row := w.row("seed order"); row.Group != inAway || row.Can["b"] == "" || w.count("behind") != 1 {
		t.Errorf("%+v, %s", row, w.list("behind"))
	}
	w.undo(n)
	if !w.listed("seed order") {
		t.Error("undo lost the item")
	}
}

func TestFirstWordsThatReturnLaterAreShown(t *testing.T) {
	t.Parallel()
	for _, wait := range []time.Duration{time.Hour, 9 * day} {
		w := newWorld(t, "Garden")
		set := func(after time.Duration, lines string) {
			w.board(0, w.at.Add(after).Format(time.DateOnly), "## Needs you\n"+lines+"- Pick a pot\n")
			w.refresh(after)
		}
		w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
		w.init().refresh(time.Hour)
		w.done("seed order")
		set(time.Hour, "- Choose the seed order for summer\n")
		set(time.Hour, "")
		w.tidy(wait)
		set(time.Hour, "- Choose the seed order\n")
		if r := w.titled("Choose the seed order"); r.Group != inNeed {
			t.Errorf("after %v it closed itself: %+v", wait, r)
		}
	}
}

// Both wordings on one board are two items. Closing one of them again holds.
func TestAReturnIsShownOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order for summer\n")
	w.refresh(time.Hour)
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Choose the seed order for summer\n")
	w.refresh(time.Hour)
	find := func() *Row { return w.titled("Choose the seed order") }
	if r := find(); r.Group == inAway {
		t.Errorf("%+v", r)
	}
	if _, err := w.say(find(), Say{Kind: Done}); err != nil {
		t.Fatal(err)
	}
	w.refresh(time.Hour)
	w.refresh(time.Hour)
	if r := find(); r.Group != inAway {
		t.Errorf("it came back for no reason: %+v", r)
	}
	// Neither a break nor the end of the other wording opens it.
	w.tidy(9 * day)
	w.refresh(time.Hour)
	if r := find(); r.Group != inAway {
		t.Errorf("it came back after a break: %+v", r)
	}
	w.board(0, "2027-01-02", "## Needs you\n- Choose the seed order\n")
	for range 9 {
		w.refresh(day)
	}
	if r := find(); r.Group != inAway {
		t.Errorf("it came back when the other left: %+v", r)
	}
}

// What is said about one of two wordings is not about the other.
func TestClosingOneWordingLeavesTheOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order for summer\n")
	w.refresh(time.Hour)
	w.done("for summer")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Choose the seed order for summer\n")
	w.refresh(time.Hour)
	if got := w.list("need"); got != "Needs you/Back/Choose the seed order" {
		t.Errorf("%s", got)
	}
	if _, err := w.say(w.titled("Choose the seed order"), Say{Kind: Done}); err != nil {
		t.Fatal(err)
	}
	w.refresh(time.Hour)
	if got := w.list("need"); got != "" {
		t.Errorf("%s", got)
	}
}

// The first words are news again, also if the ones that replaced them were closed since.
func TestFirstWordsReturnAfterBothWereClosed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order for summer\n")
	w.refresh(time.Hour)
	w.done("for summer")
	w.tidy(9 * day)
	w.refresh(time.Hour)
	if r := w.titled("Choose the seed order for summer"); r.Group != inAway {
		t.Errorf("%+v", r)
	}
	w.board(0, "2027-01-02", "## Needs you\n- Choose the seed order\n")
	w.refresh(time.Hour)
	if r := w.titled("Choose the seed order"); r.Group != inNeed {
		t.Errorf("%+v", r)
	}
}

func TestWhatLeftDuringABreakIsStillShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
	w.init().refresh(time.Hour)
	w.tidy(12 * day)
	n := w.done("Pick a pot")
	w.board(0, "2027-01-04", "## Work\n### [now] Beds\n")
	w.refresh(time.Hour)
	if row := w.row("seed order"); row.Group != inUnclear || !strings.Contains(row.Why, "no longer on the board") {
		t.Errorf("%+v", row)
	}
	w.undo(n)
	if !w.listed("Pick a pot") {
		t.Error("undo lost the item")
	}
}

// One damaged report file does not keep the words of the others.
func TestAnOldReportLeavesBesideADamagedOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.report("r1", "done", `,"verdict":"All CANARY seeds came up."`, "")
	w.write(w.conf[0].Checkouts[0]+"/.harness/reports/bad/report.json", "{")
	w.init().refresh(time.Hour)
	if !strings.Contains(w.raw(), "CANARY") {
		t.Fatal("it was not read")
	}
	for range 16 {
		w.refresh(day)
	}
	hasNot(t, w.raw(), "CANARY")
}

func TestAConfirmedResultThatChangesIsShownAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.report("r1", "done", `,"verdict":"All seeds came up."`, "")
	w.init().refresh(time.Hour)
	w.done("Garden guide release")
	if w.row("Garden guide release").Group != inAway {
		t.Fatal("it was not confirmed")
	}
	w.report("r1", "done", `,"verdict":"No seeds came up."`, "")
	w.refresh(time.Hour)
	if row := w.row("Garden guide release"); row.Group == inAway || row.News != "Back" || !strings.Contains(strings.Join(row.Lines, " "), "No seeds came up.") {
		t.Errorf("%+v", row)
	}
}

func TestOtherOptionsAreAnotherQuestion(t *testing.T) {
	t.Parallel()
	ask := func(b, layout string) string {
		return `{"type":"decision","id":"pick",` + layout + `"prompt":"Which bed?","a":{"tag":"a","title":"North"},"b":{"tag":"b","title":"` + b + `"}}`
	}
	w := newWorld(t, "Garden")
	w.report("r1", "awaiting-review", "", ask("South", ""))
	w.init().refresh(time.Hour)
	old := w.row("Which bed")
	w.done("Which bed")
	w.report("r1", "awaiting-review", "", ask("South", "\n   "))
	w.refresh(time.Hour)
	if row := w.row("Which bed"); row.Group != inAway {
		t.Errorf("another layout of the file is no news: %+v", row)
	}
	w.report("r1", "awaiting-review", "", ask("Sell the garden", ""))
	w.refresh(time.Hour)
	row := w.row("Which bed")
	if row.Group == inAway || !strings.Contains(row.Why, "its options") {
		t.Errorf("%+v", row)
	}
	if _, err := w.say(old, Say{Kind: Done}); err != ErrStale {
		t.Errorf("a page with the old options was accepted: %v", err)
	}
}

func TestLinesThatOnlyLookTheSameAreTwo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Check /tmp/one\n- Check /tmp/One\n- Write to a@example.com\n- Write to b@example.com\n")
	w.init().refresh(time.Hour)
	if n := w.count("need"); n != 4 {
		t.Fatalf("%d: %s", n, w.list("need"))
	}
	w.done("Check")
	if n := w.count("need"); n != 3 || strings.Contains(w.all(), "/tmp/one") || strings.Contains(w.all(), "/tmp/One") {
		t.Errorf("%d: %s", n, w.list("need"))
	}
}

func TestACopiedMessageHidesWithWhatItQuotes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Recently delivered\n- 2026-12-22 The garden pump was fixed\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Hello there my friend.")}
	w.init().refresh(time.Hour)
	w.done("pump was fixed")
	w.items = append(w.items, lead("2", w.at.Add(time.Minute), "The garden pump is stuck since the frost."))
	w.refresh(time.Hour)
	if _, err := w.say(w.row("pump was fixed"), Say{Kind: Copy, Text: "You wrote: The garden pump is stuck since the frost."}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.shown(), "since the frost") {
		t.Fatal("the message is not there")
	}
	w.app.Host = "another-name"
	hasNot(t, w.shown(), "since the frost")
}

// Closed together, but only one of them can be shown now: that one opens alone.
func TestWhatCannotBeShownDoesNotOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Recently delivered\n- 2026-12-22 The garden pump was fixed\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Hello there my friend.")}
	w.init().refresh(time.Hour)
	w.done("pump was fixed")
	w.items = append(w.items, lead("2", w.at.Add(time.Minute), "The garden pump is stuck since the frost."))
	w.refresh(time.Hour)
	w.done("pump was fixed")
	row := w.row("pump was fixed")
	if row.Group != inAway || !strings.Contains(strings.Join(row.Lines, " "), "Closed together with “The garden pump is stuck since the frost”") {
		t.Errorf("%+v", row)
	}
	host := w.app.Host
	w.app.Host = "another-name"
	row = w.row("pump was fixed")
	hasNot(t, strings.Join(row.Lines, " "), "frost")
	if _, err := w.say(row, Say{Kind: Open}); err != nil {
		t.Fatal(err)
	}
	w.app.Host = host
	if w.row("pump was fixed").Group == inAway || w.row("since the frost").Group != inAway {
		t.Errorf("%+v, %+v", w.row("pump was fixed"), w.row("since the frost"))
	}
}

func TestAPageFromBeforeARemovalChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	first := w.row("seed order")
	w.fix("seed order", "Beans.", true)
	old := w.row("seed order")
	if err := w.app.Remove("Garden"); err != nil {
		t.Fatal(err)
	}
	w.init().refresh(time.Hour)
	if _, err := w.say(first, Say{Kind: Done}); err != ErrStale {
		t.Errorf("%v", err)
	}
	w.fix("seed order", "Peas.", true)
	if _, err := w.say(old, Say{Kind: Fix, Note: "Beans, really."}); err != ErrStale {
		t.Errorf("%v", err)
	}
}

func TestWithoutItsConversationAProjectKeepsTheRest(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
	w.items = []Item{lead("1", noon, "Can you check the CANARY sensor?")}
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.fix("CANARY", "MINE", false)
	w.tidy(9 * day) // only the names of what was closed are left
	w.fix("pot", "The blue one.", true)
	w.conf[0].Conversation = ""
	w.init()
	hasNot(t, w.raw(), "CANARY", "MINE")
	w.refresh(time.Hour)
	if w.row("seed order").Group != inAway || w.row("pot").Note != "The blue one." {
		t.Errorf("%+v, %+v", w.row("seed order"), w.row("pot"))
	}
}

// A correction does not turn into “done” when its words are gone.
func TestACorrectionStaysOneWithoutItsWords(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
	w.init().refresh(time.Hour)
	w.fix("seed order", "MINE", false)
	w.done("pot")
	for range 9 {
		w.refresh(day)
	}
	hasNot(t, w.raw(), "MINE")
	if a, b := w.row("seed order"), w.row("pot"); !a.Fixed || a.Note != "" || a.Kind != "You corrected" || b.Fixed {
		t.Errorf("%+v, %+v", a, b)
	}
	if list := w.row("still on the board").Items; len(list) != 2 || list[0].Fixed == list[1].Fixed {
		t.Errorf("%+v", list)
	}
}

// A check has no checkout, so a project with two of them has no name to say for it.
func TestStillDoneOnACheckInAProjectWithTwoFolders(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.conf[0].Checkouts = append(w.conf[0].Checkouts, w.checkout("shed"))
	const body = "## Recently delivered\n- 2026-12-22 The garden pump was fixed\n## Not verified\n- The garden pump on the new terrace\n"
	w.board(0, "2026-12-23", body)
	w.boardIn(w.conf[0].Checkouts[1], "2026-12-23", "## Needs you\n- Pick a pot\n")
	w.init().refresh(time.Hour)
	check := func(news string) *Row {
		for _, r := range w.view().Projects[0].Rows {
			if r.Type == Check && r.News == news {
				return r
			}
		}
		t.Fatalf("there is no check: %s", w.all())
		return nil
	}
	if _, err := w.say(check(""), Say{Kind: Done}); err != nil {
		t.Fatal(err)
	}
	w.board(0, "2026-12-24", "## Work\n### [now] Water\n- The garden pump is stuck\n"+body)
	w.refresh(day)
	n, err := w.say(check("Back"), Say{Kind: Done})
	if err != nil {
		t.Fatal(err)
	}
	if r := w.row("pump is stuck"); r.Group != inAway || !strings.Contains(strings.Join(r.Lines, " "), "They open again together.") {
		t.Errorf("%+v", r)
	}
	w.refresh(time.Hour)
	w.undo(n)
	if r := check("Back"); r.Group != inNeed || r.Newer == "" { // the failure stands with it
		t.Errorf("%+v", r)
	}
}

// What was closed can leave its board after its words were deleted here. If it comes
// again, that is news.
func TestAClosedRequestThatLeftDuringABreakReturns(t *testing.T) {
	t.Parallel()
	const with, without = "## Needs you\n- Choose the seed order\n- Pick a pot\n", "## Needs you\n- Pick a pot\n"
	for name, during := range map[string]func(w *world){
		"it left":           func(w *world) { w.board(0, "2027-01-01", without) },
		"it stayed":         func(w *world) {},
		"it was unreadable": func(w *world) { w.board(0, "2027-01-01", "garbage\n"+without) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "Garden")
			w.board(0, "2026-12-23", with)
			w.init().refresh(time.Hour)
			w.done("seed order")
			w.tidy(9 * day)
			during(w)
			w.refresh(time.Hour)
			w.board(0, "2027-01-02", with)
			w.refresh(time.Hour)
			if got := w.titled("Choose the seed order").Group; (got == inNeed) != (name == "it left") {
				t.Errorf("%s", got)
			}
		})
	}
}

// A report that was read says for itself what it does not ask any more.
func TestAQuestionLeavesItsReportBesideADamagedOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	const other = `{"type":"ask","id":"q","prompt":"Which bed comes first?"}`
	w.report("r1", "awaiting-review", "", `{"type":"approval","id":"a","prompt":"Buy the CANARY lamp"},`+other)
	w.write(w.conf[0].Checkouts[0]+"/.harness/reports/bad/report.json", "{")
	w.init().refresh(time.Hour)
	w.report("r1", "awaiting-review", "", other)
	w.refresh(time.Hour)
	if r := w.row("CANARY"); r.Group != inUnclear || strings.Contains(r.Why, "could not be checked") {
		t.Errorf("%+v", r)
	}
	if r := w.row("Which bed"); r.Group != inNeed {
		t.Errorf("%+v", r)
	}
	for range 16 {
		w.refresh(day)
	}
	hasNot(t, w.raw(), "CANARY")
	// But a question whose own report cannot be read is only not known.
	w.write(w.conf[0].Checkouts[0]+"/.harness/reports/r1/report.json", "{")
	w.refresh(time.Hour)
	if r := w.row("Which bed"); r.Group != inUnclear || !w.find(Question, "Which bed").Unchecked {
		t.Errorf("%+v", r)
	}
}

func TestACorrectionThatWasTakenBackStaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	n := w.fix("seed order", "Beans.", true)
	w.board(0, "2026-12-24", "## Needs you\n- Pick a pot\n")
	w.refresh(day)
	w.tidy(4 * day)
	w.undo(n)
	for range 80 {
		w.tidy(day / 4)
		if v := w.view().Projects[0]; len(v.Acts) != 0 || strings.Contains(w.shown(), "Beans.") {
			t.Fatalf("it counts again: %+v", v.Acts)
		}
	}
	hasNot(t, w.raw(), "Beans.")
}

// The page tells by this name if a draft was written with another conversation in view.
func TestEveryConversationHasItsOwnName(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Pick a pot\n")
	lead := func() string { w.t.Helper(); return w.init().view().Projects[0].Lead }
	if got := lead(); got != "" {
		t.Errorf("%q without one", got)
	}
	first := func() string { w.talk(); return lead() }()
	if first == "" || lead() != first {
		t.Errorf("%q does not stay", first)
	}
	w.conf[0].Conversation = strings.Replace(w.conf[0].Conversation, talkID, strings.Replace(talkID, talkID[:1], "9", 1), 1)
	if got := lead(); got == "" || got == first {
		t.Errorf("%q is the name of both", got)
	}
}

// The lead did what the copied message asks for. That is no reason to lose the message.
func TestACopiedMessageStaysWhenTheBoardMatches(t *testing.T) {
	t.Parallel()
	for _, from := range []string{"seed order", "item you closed is still on the board"} {
		w := newWorld(t, "Garden")
		w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
		w.init().refresh(time.Hour)
		w.done("seed order")
		w.tidy(6 * day)
		s := Say{Kind: Copy, Text: "Please make the CANARY board match."}
		if from != "seed order" {
			s.Told = told(w.row("seed order"))
		}
		if _, err := w.say(w.row(from), s); err != nil {
			t.Fatal(err)
		}
		w.board(0, "2026-12-31", "## Needs you\n- Pick a pot\n")
		w.refresh(2 * day)
		w.refresh(4 * day)
		if !strings.Contains(w.shown(), "CANARY") {
			t.Errorf("%s: the message is gone after six days", from)
		}
		w.refresh(2 * day)
		hasNot(t, w.all(), "CANARY")
	}
}

// An entry for which there was no room did not leave its report.
func TestWhatThereWasNoRoomForIsNotGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.report("a1", "done", "", "")
	w.init().refresh(time.Hour)
	w.done("Garden guide release")
	dir := func(i int) string { return fmt.Sprintf("b%03d", i) }
	for i := range maxRecords + 10 {
		w.report(dir(i), "awaiting-review", "", `{"type":"approval","id":"a","prompt":"Buy the lamp"}`)
	}
	w.refresh(time.Hour)
	if r := w.find(Outcome, "Garden guide"); !r.Unchecked || !r.Gone.IsZero() {
		t.Errorf("%+v", r)
	}
	for i := range maxRecords + 10 {
		if err := os.RemoveAll(filepath.Join(w.conf[0].Checkouts[0], ".harness/reports", dir(i))); err != nil {
			t.Fatal(err)
		}
	}
	w.refresh(time.Hour)
	if r := w.row("Garden guide release"); r.Group != inAway {
		t.Errorf("%+v", r)
	}
}

// A message about an open item can also name a closed one. Its words do not stay with
// the open item, however long nobody checked.
func TestAMessageDoesNotKeepTheWordsOfAnotherItem(t *testing.T) {
	t.Parallel()
	for _, wait := range []time.Duration{2 * day, 8 * day} {
		w := newWorld(t, "Garden")
		w.board(0, "2026-12-23", "## Needs you\n- Choose the CANARY seeds\n- Pick a pot\n")
		w.init().refresh(time.Hour)
		w.done("CANARY")
		if _, err := w.say(w.row("Pick a pot"), Say{Kind: Copy, Text: "About the pot. I also closed this: Choose the CANARY seeds", Told: told(w.row("CANARY"))}); err != nil {
			t.Fatal(err)
		}
		w.board(0, "2026-12-31", "## Needs you\n- Pick a pot\n")
		w.refresh(wait)
		w.refresh(8 * day)
		if hasNot(t, w.all(), "CANARY"); !w.listed("Pick a pot") {
			t.Errorf("after %v the open item is gone", wait)
		}
	}
	// A result that is only linked to it is not in the message, which stays with its item.
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Repeat the bank import\n## Recently delivered\n- 2026-12-22 Bank import repeated\n")
	w.init().refresh(time.Hour)
	if row := w.row("Repeat the bank"); len(row.Refs) == 0 {
		t.Fatalf("%+v", row)
	}
	w.done("Bank import repeated")
	if _, err := w.say(w.row("Repeat the bank"), Say{Kind: Copy, Text: "It is MINE to repeat."}); err != nil {
		t.Fatal(err)
	}
	w.refresh(8 * day)
	if !w.listed("Repeat the bank") || !strings.Contains(w.shown(), "MINE") {
		t.Errorf("the message of an open item is gone: %s", w.list("need"))
	}
}
