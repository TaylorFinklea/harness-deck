package thread

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const approve = `{"type":"approval","id":"go","prompt":"Approve the release"}`

// answer records the owner's answer in Deck, one hour after noon.
func (w *world) answer(run string) {
	w.write(filepath.Join(w.conf[0].Checkouts[0], ".harness/reports", run, "responses.json"),
		`{"version":1,"project":"garden","run":"`+run+`","updated":"2026-12-23T12:30:00-06:00","responses":{"go":{"block":"go","value":"approved","at":"2026-12-23T12:30:00-06:00"}}}`)
}

func TestEverythingFromASourceCanBeClosedAndCorrected(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n## Work\n### [now] Greenhouse door\n### [later] Second greenhouse\n## Recently delivered\n- 2026-12-22 Seed catalog page\n## Not verified\n- Watering on a phone\n")
	w.report("r1", "awaiting-review", "", approve)
	w.answer("r1")
	w.report("r2", "awaiting-review", "", `{"type":"ask","id":"q","prompt":"Which bed comes first?"}`)
	w.items = []Item{
		user("1", noon.Add(-9*time.Minute), "Don't sell the clay pots."), user("2", noon.Add(-8*time.Minute), "The labels must stay readable."), user("3", noon.Add(-7*time.Minute), "Thanks for the list."),
		lead("4", noon.Add(-6*time.Minute), "Can you unlock the soil sensor?"), lead("5", noon.Add(-5*time.Minute), "The pump failed twice."), lead("6", noon.Add(-4*time.Minute), "The hose was fixed."), lead("7", noon.Add(-3*time.Minute), "I am sorting the trays."),
	}
	w.init().refresh(time.Hour)
	kinds := map[Kind]int{}
	for _, row := range w.view().Projects[0].Rows {
		if row.Type == "" {
			continue
		}
		kinds[row.Type]++
		if row.Can["d"] == "" || row.Can["e"] != "Correct" || row.Can["r"] != "Message lead" || row.Can["b"] != "" {
			t.Errorf("%s %q: %v", row.Type, row.Title, row.Can)
		}
	}
	for _, k := range []Kind{Need, Card, Outcome, Unverified, Decision, Question, Hold, Intent, Said, Ask, Blocker} {
		if kinds[k] == 0 {
			t.Errorf("no %s in the fixture: %v", k, kinds)
		}
	}
	labels := map[string]string{"clay pots": "No longer applies", "seed order": "Done", "catalog": "Confirm", "Approve the release": "Confirm", "pump": "Done"}
	for title, want := range labels {
		if got := w.row(title).Can["d"]; got != want {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
	for title, want := range map[string]string{"clay pots": "You lifted", "seed order": "You said done", "catalog": "You confirmed", "Approve the release": "You confirmed", "Second greenhouse": "You said done"} {
		w.done(title)
		if row := w.row(title); row.Group != inAway || row.Kind != want || row.Can["b"] != "Bring it back" || row.Can["d"] != "" {
			t.Errorf("%s: %s, %s, %v", title, row.Group, row.Kind, row.Can)
		}
	}
	// None of it touched a source.
	if r := w.find(Need, "seed order"); r.Settled != "" || !r.Gone.IsZero() {
		t.Errorf("%+v", r)
	}
}

func TestDoneHoldsUntilSomethingSpeaksAgainstIt(t *testing.T) {
	t.Parallel()
	const body = "## Needs you\n- Choose the seed order, due 2026-12-29\n## Work\n### [now] Greenhouse door\n"
	for name, c := range map[string]struct {
		title  string
		change func(w *world)
		back   string // why it is back, or nothing
	}{
		"nothing new":      {"seed order", func(w *world) {}, ""},
		"a new board date": {"seed order", func(w *world) { w.board(0, "2026-12-24", body) }, ""},
		"the board is unreadable": {"seed order", func(w *world) {
			w.write(filepath.Join(w.conf[0].Checkouts[0], ".docs/ai/STATUS.md"), "not a board")
		}, ""},
		"other words": {"seed order", func(w *world) {
			w.board(0, "2026-12-24", strings.Replace(body, "seed order,", "seed order for summer,", 1))
		}, "other words"},
		"another date": {"seed order", func(w *world) { w.board(0, "2026-12-24", strings.Replace(body, "12-29", "12-28", 1)) }, "another date"},
		"another state": {"Greenhouse door", func(w *world) {
			w.board(0, "2026-12-24", strings.Replace(body, "[now]", "[next]", 1))
		}, "another state"},
		"the same request again": {"soil sensor", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "Can you unlock the soil sensor?"))
		}, "said it again"},
		"the same failure again": {"pump", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "The garden pump failed twice."))
		}, "said it again"},
		"a failure in other words": {"pump", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "The garden pump is stuck since the frost."))
		}, "Something newer"},
		"a failure on another thing": {"pump", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "The label printer failed."))
		}, ""},
		"a failure of a neighbour": {"pump", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "The garden lamp failed twice."))
		}, ""},
		"a failure of one part of it": {"pump failed", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "The garden pump manual upload failed."))
		}, ""},
		"a failure of a result": {"hose was", func(w *world) {
			w.items = append(w.items, lead("8", w.at.Add(time.Minute), "The garden hose failed again."))
		}, "Something newer"},
	} {
		w := newWorld(t, "Garden").talk()
		w.board(0, "2026-12-23", body)
		w.items = []Item{lead("4", noon.Add(-6*time.Minute), "Can you unlock the soil sensor?"), lead("5", noon.Add(-5*time.Minute), "The garden pump failed twice."), lead("6", noon.Add(-4*time.Minute), "The garden hose was fixed.")}
		w.init().refresh(time.Hour)
		w.done(c.title)
		c.change(w)
		w.refresh(time.Hour)
		row := w.row(c.title)
		if c.back == "" {
			if row.Group != inAway || row.News != "" {
				t.Errorf("%s: it came back: %s, %s", name, row.Group, row.Why)
			}
			continue
		}
		if row.Group == inAway || row.News != "Back" || !strings.Contains(row.Why, c.back) {
			t.Errorf("%s: %q, %q, %q", name, row.Group, row.News, row.Why)
		}
		// It says so in every later check too, until the owner says something.
		w.refresh(time.Hour)
		if w.row(c.title).News != "Back" {
			t.Errorf("%s: forgotten at the check after that", name)
		}
	}
}

func TestANewerFailureIsShownWithWhatItContradicts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", noon.Add(-time.Hour), "The garden pump failed twice.")}
	w.init().refresh(time.Hour)
	w.done("pump")
	w.items = append(w.items, lead("2", w.at.Add(time.Minute), "The garden pump is stuck since the frost."))
	w.refresh(time.Hour)
	row := w.row("failed twice")
	if w.list("need") != "Blocked/Back/The garden pump failed twice" || row.Newer != w.find(Blocker, "stuck").ID || row.Can["d"] != "Still done" {
		t.Fatalf("%s, %+v", w.list("need"), row)
	}
	// The new one stands with it and nowhere else, and one key closes both.
	w.done("failed twice")
	if w.refresh(time.Hour); w.count("need") != 0 || w.count("away") != 2 {
		t.Errorf("%s | %s", w.list("need"), w.list("away"))
	}
	// Bringing one back brings back what was closed with it.
	if _, err := w.say(w.row("failed twice"), Say{Kind: Open}); err != nil {
		t.Fatal(err)
	}
	if w.count("away") != 0 || w.count("need") != 2 {
		t.Errorf("%s | %s", w.list("need"), w.list("away"))
	}
	w.items = append(w.items, lead("3", w.at.Add(time.Minute), "The garden pump is blocked by leaves."))
	w.done("stuck")
	w.refresh(time.Hour)
	has(t, w.list("need"), "/Back/The garden pump is stuck")
}

func TestARewordedEntryShowsWhatWasSaidAndIsNotClosedByIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	w.fix("seed order", "We settled on beans on Dec 20.", false)
	for _, words := range []string{"Choose the seed order for summer", "Choose the seed order for summer and autumn"} {
		w.board(0, "2026-12-24", "## Needs you\n- "+words+"\n")
		w.refresh(time.Hour)
		if row := w.row("seed order"); row.Title != words || row.Group != inNeed || row.Note != "We settled on beans on Dec 20." || row.Can["e"] != "Edit note" || len(w.view().Projects[0].Acts) != 1 {
			t.Errorf("%+v", row)
		}
	}
}

func TestWhatLeftAndCameAgainIsOpenAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	const body = "## Needs you\n- Choose the seed order\n"
	w.board(0, "2026-12-23", body)
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.board(0, "2026-12-24", "## Needs you\n- Something quite different\n")
	w.refresh(time.Hour)
	if w.row("seed order").Group != inAway || w.count("behind") != 0 {
		t.Error("a closed item that left its board has to stay closed")
	}
	w.board(0, "2026-12-24", body)
	w.refresh(time.Hour)
	if row := w.row("seed order"); row.News != "Back" || row.Group != inNeed {
		t.Errorf("%+v", row)
	}
}

func TestUndoTakesBackTheLastWordOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
	w.init().refresh(time.Hour)
	before := w.row("seed order").Shown
	note := w.fix("seed order", "It waits for the price.", true)
	other := w.done("pot")
	done := w.done("seed order")
	if err := w.app.Undo(w.act(note), "undo-key"); err == nil || w.row("seed order").Group != inAway {
		t.Errorf("something older was taken back: %v", err)
	}
	w.undo(done)
	if row := w.row("seed order"); row.Group != inNeed || row.Note == "" {
		t.Errorf("only the last word goes: %+v", row)
	}
	w.undo(done) // the same press again
	w.undo(note)
	if row := w.row("seed order"); row.Note != "" || row.Shown != before {
		t.Errorf("it has to stand as it did at first: %+v", row)
	}
	if w.row("pot").Group != inAway {
		t.Error("another item was touched")
	}
	if acts := w.state().Projects[0].Acts; len(acts) != 5 || acts[3].Kind != Undo || acts[3].Of != done {
		t.Errorf("an undo is an act of its own: %d", len(acts))
	}
	if err := w.app.Undo("none", "undo-key"); err != ErrStale {
		t.Error(err)
	}
	w.refresh(time.Hour)
	if w.undo(other); w.row("pot").Group != inNeed {
		t.Error("a later check has to leave the undo possible")
	}
}

func TestNothingIsSavedForWhatWasNotShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden", "Kiln")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.board(1, "2026-12-23", "## Needs you\n- Pick the glaze\n")
	w.init().refresh(time.Hour)
	old, glaze := w.row("seed order"), w.row("glaze")

	first := Say{Key: "one-press", Item: old.ID, Shown: old.Shown, Kind: Fix, Note: "It waits.", Keep: true}
	n, err := w.app.Say(first)
	again, err2 := w.app.Say(first)
	if err != nil || err2 != nil || n != again || len(w.state().Projects[0].Acts) != 1 {
		t.Errorf("one press counted twice: %d, %d, %v, %v", n, again, err, err2)
	}
	raw := w.raw()
	for name, s := range map[string]Say{
		"another tab said something": {Key: "key-second", Item: old.ID, Shown: old.Shown, Kind: Done},
		"no such item":               {Key: "key-second", Item: "e00", Shown: old.Shown, Kind: Done},
		"another item":               {Key: "key-second", Item: glaze.ID, Shown: w.row("seed order").Shown, Kind: Done},
	} {
		if _, err := w.app.Say(s); err != ErrStale {
			t.Errorf("%s: %v", name, err)
		}
	}
	row := w.row("seed order")
	for name, s := range map[string]Say{
		"not possible":         {Kind: Open},
		"unknown":              {Kind: "delete"},
		"an undo by this way":  {Kind: Undo},
		"a correction of none": {Kind: Fix, Note: " \n"},
		"an empty message":     {Kind: Copy},
		"far too long":         {Kind: Fix, Note: strings.Repeat("x", maxNote+1)},
	} {
		if _, err := w.say(row, s); err == nil || err == ErrStale {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := w.app.Say(Say{Item: row.ID, Shown: row.Shown, Kind: Done}); err == nil {
		t.Error("a press without a name was taken")
	}
	if w.raw() != raw {
		t.Error("something was saved")
	}

	// The board changed under an open page.
	w.board(1, "2026-12-23", "## Needs you\n- Pick the glaze, due 2026-12-24\n")
	w.refresh(time.Hour)
	if _, err := w.say(glaze, Say{Kind: Done}); err != ErrStale {
		t.Error(err)
	}
	// A new date of the board alone, or another check, changes nothing that was shown.
	glaze = w.row("glaze")
	w.board(1, "2026-12-24", "## Needs you\n- Pick the glaze, due 2026-12-24\n")
	w.refresh(time.Hour)
	if _, err := w.say(glaze, Say{Kind: Done}); err != nil {
		t.Error(err)
	}
}

func TestOneWordCoversEveryBoardItWasShownFor(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	for _, name := range []string{"garden second", "garden third"} {
		w.conf[0].Checkouts = append(w.conf[0].Checkouts, w.checkout(name))
	}
	const body = "## Needs you\n- Choose the seed order\n"
	w.boardIn(w.conf[0].Checkouts[0], "2026-12-23", body)
	w.boardIn(w.conf[0].Checkouts[1], "2026-12-22", body)
	w.init().refresh(time.Hour)
	row := w.row("seed order")
	if w.count("need") != 1 || row.Place != "garden" || !strings.Contains(strings.Join(row.Lines, " "), "on the board of garden-second") {
		t.Fatalf("%s, %+v", w.list("need"), row)
	}
	n := w.done("seed order")
	if on := w.state().Projects[0].Acts[0].On; len(on) != 2 {
		t.Errorf("%+v", on)
	}
	if w.refresh(time.Hour); w.count("need") != 0 || w.count("away") != 2 {
		t.Errorf("%s | %s", w.list("need"), w.list("away"))
	}
	w.undo(n)
	if w.count("need") != 1 || w.count("away") != 0 {
		t.Error("undo has to bring back both")
	}
	w.done("seed order")
	// The same words on one more board were not there when it was said.
	w.boardIn(w.conf[0].Checkouts[2], "2026-12-24", body)
	w.refresh(time.Hour)
	if w.count("need") != 1 || w.row("seed order").Place != "garden-third" && !strings.Contains(w.shown(), `"place":"garden-third"`) {
		t.Errorf("%s | %s", w.list("need"), w.list("away"))
	}
}

func TestACorrectionStaysOnItsItem(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n## Work\n### [later] Second greenhouse\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "The garden hose was fixed."), user("2", noon.Add(-time.Hour), "Don't sell the clay pots.")}
	w.init().refresh(time.Hour)
	if s := w.row("hose").Sides; len(s) != 0 {
		t.Error("a result has no second side")
	}
	for title, want := range map[string]string{"seed order": "It no longer needs me", "Second greenhouse": "It is no longer planned", "clay pots": "It no longer applies"} {
		if s := w.row(title).Sides; len(s) != 2 || s[0] != want {
			t.Errorf("%s: %q", title, s)
		}
	}
	w.fix("seed order", "It waits for the price list.", true)
	w.fix("hose", "It leaks at the tap.", true) // there is nothing to keep open
	w.refresh(24 * time.Hour)
	if row := w.row("seed order"); row.Group != inNeed || row.Note != "It waits for the price list." || !row.Keep || row.News != "" {
		t.Errorf("%+v", row)
	}
	if row := w.row("hose"); row.Group != inAway || row.Note != "It leaks at the tap." || row.Kind != "You corrected" {
		t.Errorf("%+v", row)
	}
	w.fix("seed order", "Beans, as of Dec 24.", false)
	row := w.row("seed order")
	if row.Group != inAway || row.Note != "Beans, as of Dec 24." {
		t.Errorf("%+v", row)
	}
	if _, err := w.say(row, Say{Kind: Open}); err != nil {
		t.Fatal(err)
	}
	if row = w.row("seed order"); row.Group != inNeed || row.Note != "" || row.News == "Back" {
		t.Errorf("brought back by the owner, it stands without the note: %+v", row)
	}
}

func TestWhatIsClosedHereAndOpenElsewhereIsListed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.app.Report = func(dir, run string, section int, asked string) string {
		if dir != w.conf[0].Checkouts[0]+"/.harness" || section != 1 || len(asked) != 64 {
			t.Errorf("asked about %s, %d", dir, section)
		}
		return map[string]string{RunKey("reports/r1/report.json", "garden", "r1"): "https://deck.example/r/garden/r1"}[run]
	}
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n## Recently delivered\n- 2026-12-22 Seed catalog page\n")
	w.report("r1", "awaiting-review", "", approve)
	w.report("r2", "awaiting-review", "", `{"type":"approval","id":"b","prompt":"Buy the second lamp"}`)
	w.init().refresh(time.Hour)
	if a, b := w.row("Approve"), w.row("lamp"); a.Can["o"] != "Answer in Deck" || a.Deck == "" || b.Can["o"] != "" {
		t.Errorf("%v, %v", a.Can, b.Can)
	}
	w.done("catalog") // confirmed, so its board says the same
	w.done("seed order")
	w.fix("pot", "We have the blue one.", false)
	w.done("Approve")
	behind := func() (board, deck *Row) {
		for _, r := range w.view().Projects[0].Rows {
			switch {
			case strings.HasPrefix(r.ID, "board-"):
				board = r
			case strings.HasPrefix(r.ID, "deck-"):
				deck = r
			}
		}
		return board, deck
	}
	board, deck := behind()
	if board == nil || board.Title != "2 items you closed are still on the board" || board.Can["r"] != "Message agent" || len(board.Can) != 1 {
		t.Fatalf("%+v", board)
	}
	if deck == nil || deck.Title != "1 question you closed is still open in Deck" || deck.Can["o"] == "" || len(deck.Can) != 1 {
		t.Fatalf("%+v", deck)
	}
	if row := w.row("Approve the release"); row.Can["r"] != "" || row.Can["o"] == "" || row.Can["b"] == "" {
		t.Errorf("a closed question is answered in Deck, and not by a message: %v", row.Can)
	}
	// A message about it leaves that alone until the next check, which looks again.
	pot, seeds := w.row("pot"), w.row("seed order")
	n, err := w.say(board, Say{Kind: Copy, Text: "The pot is chosen.", Intent: "job", Told: told(pot)})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := behind(); b == nil || len(b.Items) != 1 || b.Items[0].ID != seeds.ID {
		t.Errorf("only what the message still says counts: %+v", b)
	}
	w.undo(n)
	if board, _ = behind(); len(board.Items) != 2 {
		t.Errorf("%+v", board)
	}
	if _, err := w.say(board, Say{Kind: Copy, Text: "Please make the board match.", Intent: "job", Told: told(pot, seeds)}); err != nil {
		t.Fatal(err)
	}
	if b, _ := behind(); b != nil || w.row("seed order").Group != inAway {
		t.Error("the message is out, so it is not listed now")
	}
	w.board(0, "2026-12-24", "## Needs you\n- Pick a pot\n")
	w.refresh(time.Hour)
	if b, _ := behind(); b == nil || b.Title != "1 item you closed is still on the board" || b.Items[0].Note != "We have the blue one." {
		t.Errorf("%+v", b)
	}
	// An added sentence counts for exactly the closed items that it names.
	lamp := w.row("lamp")
	if _, err := w.say(lamp, Say{Kind: Copy, Text: "Buy it.", Told: told(lamp)}); err != ErrStale {
		t.Errorf("an open item cannot be told as closed: %v", err)
	}
	if _, err := w.say(lamp, Say{Kind: Copy, Text: "Buy it. The pot is chosen.", Told: told(w.row("pot"))}); err != nil {
		t.Fatal(err)
	}
	if b, _ := behind(); b != nil {
		t.Errorf("%+v", b)
	}
}

func TestACopiedMessageHidesNothingForLong(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	if _, err := w.say(w.row("seed order"), Say{Kind: Copy, Text: "Beans, please.", Intent: "reply"}); err != nil {
		t.Fatal(err)
	}
	if w.count("need") != 0 || w.list("copied") != "Needs you//Choose the seed order" {
		t.Errorf("%s | %s", w.list("need"), w.list("copied"))
	}
	w.refresh(24 * time.Hour)
	row := w.row("seed order")
	if row.Group != inNeed || !strings.Contains(strings.Join(row.Lines, " "), "You copied a message about this on Dec 23. Thread does not see if it was sent.") {
		t.Errorf("%+v", row)
	}
	if a := w.view().Projects[0].Acts; len(a) != 1 || a[0].Text != "Beans, please." || !a[0].Last {
		t.Errorf("%+v", a)
	}
}

func TestOnlyDeckAnswersClose(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.report("r1", "awaiting-review", "", approve)
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you unlock the soil sensor?")}
	w.init().refresh(time.Hour)
	w.answer("r1")
	w.items = append(w.items, user("2", noon.Add(80*time.Minute), "Yes, the soil sensor is open now."), lead("3", noon.Add(90*time.Minute), "The soil sensor unlock is complete."))
	w.refresh(time.Hour)
	if row := w.row("Approve the release"); row.Group != "" || row.Kind != "Answered" || row.News != "Changed" || !row.FYI {
		t.Errorf("%+v", row)
	}
	if row := w.row("Unlock the soil sensor"); row.Group != inUnclear || row.Can["d"] != "Done" {
		t.Errorf("an answer in words closes nothing by itself: %+v", row)
	}
	w.done("Unlock the soil sensor")
	if w.refresh(time.Hour); w.count("unclear") != 0 {
		t.Error(w.list("unclear"))
	}
}

// ---- how long words stay ----

func TestWordsLeaveSevenDaysAfterTheItem(t *testing.T) {
	t.Parallel()
	const body = "## Needs you\n- Choose the seed order\n- Pick a pot\n- Call the printer\n"
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", body)
	w.init().refresh(time.Hour)
	w.fix("seed order", "CANARY-CLOSED beans", false)
	w.fix("pot", "CANARY-OPEN waits for the price", true)
	w.undo(w.fix("printer", "CANARY-UNDONE", false))
	if _, err := w.say(w.row("printer"), Say{Kind: Copy, Text: "CANARY-MESSAGE"}); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		w.refresh(24 * time.Hour)
	}
	has(t, w.raw(), "CANARY-CLOSED", "CANARY-OPEN", "CANARY-UNDONE", "CANARY-MESSAGE")
	w.refresh(25 * time.Hour)
	hasNot(t, w.raw(), "CANARY-CLOSED", "CANARY-UNDONE")
	has(t, w.raw(), "CANARY-OPEN", "CANARY-MESSAGE") // those items are still on the list
	for range 9 {
		w.refresh(24 * time.Hour)
	}
	if row := w.row("seed order"); row.Group != inAway || row.Note != "" {
		t.Errorf("without its words it still has to stay closed: %+v", row)
	}
	hasNot(t, w.shown(), "CANARY-CLOSED", `"You corrected: `)

	// What left its board takes the words along seven days later, also if nobody checks.
	w.board(0, "2027-01-08", "## Needs you\n- Choose the seed order\n")
	w.refresh(time.Hour)
	w.at = w.at.Add(7*24*time.Hour + time.Hour)
	// With it goes all that its board said, and a week later what you had written.
	hasNot(t, w.shown(), "CANARY-MESSAGE", "Pick a pot")
	has(t, w.shown(), "CANARY-OPEN")
	w.at = w.at.Add(7*24*time.Hour + time.Hour)
	hasNot(t, w.shown(), "CANARY")
	has(t, w.raw(), "CANARY-OPEN")
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.raw(), "CANARY")
	raw := w.raw()
	if err := w.app.Tidy(); err != nil || w.raw() != raw {
		t.Error("with nothing too old there is nothing to save", err)
	}
	// And if it is written there again, it is open.
	w.board(0, "2027-01-22", body)
	w.refresh(time.Hour)
	if row := w.row("pot"); row.Group != inNeed || row.Note != "" {
		t.Errorf("%+v", row)
	}
	if w.row("seed order").Group != inAway {
		t.Error("what stood there all the time stays closed")
	}
}

func TestAnUnreadableBoardDoesNotReopenWhatWasClosed(t *testing.T) {
	t.Parallel()
	const body = "## Needs you\n- Choose the seed order\n"
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", body)
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.write(filepath.Join(w.conf[0].Checkouts[0], ".docs/ai/STATUS.md"), "not a board")
	for range 9 {
		w.refresh(24 * time.Hour)
	}
	hasNot(t, w.raw(), "seed order")
	w.board(0, "2026-12-23", body)
	w.refresh(time.Hour)
	if row := w.row("seed order"); row.Group != inAway {
		t.Errorf("%+v", row)
	}
}

func TestWithdrawingRemovesEverything(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden", "Kiln").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose CANARY-BOARD seeds\n")
	w.board(1, "2026-12-23", "## Needs you\n- Pick the glaze\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "Can you check the CANARY-TALK sensor?")}
	w.init().refresh(time.Hour)
	w.fix("CANARY-TALK", "CANARY-NOTE one", true)
	w.fix("CANARY-BOARD", "CANARY-NOTE two", false)
	w.done("glaze")

	// Without its conversation the project keeps what came from the board.
	only := w.conf[0]
	only.Conversation = ""
	if err := w.app.Add(w.agreed(only)); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.all(), "CANARY-TALK", "CANARY-NOTE one", talkID)
	has(t, w.all(), "CANARY-BOARD", "CANARY-NOTE two")
	if err := w.app.Remove("garden"); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.all(), "CANARY", "Garden")
	if w.row("glaze").Group != inAway {
		t.Error("the other project was touched")
	}
	if err := w.app.Remove("nothing"); err == nil {
		t.Error("an unknown project has to be an error")
	}
	if err := w.app.Remove("Kiln"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(w.app.Dir, StateName)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the state stayed")
	}
	if v := w.view(); len(v.Projects) != 0 || v.Check != "" {
		t.Errorf("%+v", v)
	}
}

func TestAMessageLeavesWithTheConversationItQuotes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Work\n### [now] Main lift\n- The garden pump failed twice\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "The seed list was published.")}
	w.init().refresh(time.Hour)
	w.done("pump failed")
	w.items = append(w.items, lead("2", w.at.Add(time.Minute), "The garden pump is stuck, CANARY."))
	w.refresh(time.Hour)
	row := w.row("pump failed")
	if row.Newer == "" {
		t.Fatalf("%+v", row)
	}
	if _, err := w.say(row, Say{Kind: Copy, Text: "You wrote: The garden pump is stuck, CANARY."}); err != nil {
		t.Fatal(err)
	}
	only := w.conf[0]
	only.Conversation = ""
	if err := w.app.Add(w.agreed(only)); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.all(), "CANARY")
	if w.row("pump failed").Group != inAway {
		t.Error("with nothing left against it, what was said holds again")
	}
}

func TestASaveThatFailsChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	row, raw := w.row("seed order"), w.raw()
	if err := os.Chmod(w.app.Dir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := w.say(row, Say{Kind: Done})
	if err2 := os.Chmod(w.app.Dir, 0o700); err2 != nil {
		t.Fatal(err2)
	}
	if err == nil || w.raw() != raw || w.row("seed order").Shown != row.Shown {
		t.Errorf("%v", err)
	}
	// A copy that a killed process left half way is not used, and goes.
	staged := filepath.Join(w.app.Dir, "."+StateName+".X.new")
	w.write(staged, raw[:len(raw)/2])
	w.done("seed order")
	if _, err := os.Lstat(staged); err == nil || w.row("seed order").Group != inAway {
		t.Error("a half-way copy stayed")
	}
}

func TestManyActsKeepTheirOrder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	for i := range 20 { // at one and the same moment
		w.fix("seed order", fmt.Sprint("Note ", i), true)
	}
	w.at = w.at.Add(-time.Minute) // and with a clock that was set back
	w.fix("seed order", "The last", true)
	p := w.state().Projects[0]
	for i, a := range p.Acts {
		if a.N != i+1 || i > 0 && !a.At.After(p.Acts[i-1].At) {
			t.Fatalf("%d: %+v", i, a)
		}
	}
	if w.row("seed order").Note != "The last" {
		t.Error(w.row("seed order").Note)
	}
}

func TestWhatIsSaidDuringACheckIsNotOverlooked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", noon.Add(-time.Hour), "The garden pump failed twice."), lead("2", noon.Add(-time.Hour), "Can you unlock the soil sensor?")}
	w.init().refresh(time.Hour)
	pump, sensor := w.row("pump"), w.row("sensor")
	page := *w.app // the open page, while the check reads
	w.items = append(w.items, lead("3", w.at.Add(time.Minute), "The garden pump is stuck."))
	w.hook = func() {
		w.hook, w.at = nil, w.at.Add(time.Second)
		for i, row := range []*Row{pump, sensor} {
			if _, err := page.Say(Say{Key: fmt.Sprint("during-", i), Item: row.ID, Shown: row.Shown, Kind: Done}); err != nil {
				t.Error(err)
			}
		}
	}
	w.at = w.at.Add(time.Hour)
	if err := w.app.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if w.row("sensor").Group != inAway {
		t.Error("what was said during a check was lost")
	}
	if row := w.row("failed twice"); row.News != "Back" || row.Newer == "" {
		t.Errorf("the owner had not seen the new failure: %+v", row)
	}
}

func TestABreakWithoutChecksChangesNothing(t *testing.T) {
	t.Parallel()
	const body = "## Needs you\n- Choose the seed order\n- Pick a pot\n- Call the printer\n- Paint the shed\n"
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", body)
	w.init().refresh(time.Hour)
	w.done("seed order")
	if _, err := w.say(w.row("seed order"), Say{Kind: Open}); err != nil {
		t.Fatal(err)
	}
	w.done("printer")
	w.fix("printer", "Not before spring.", true)
	w.fix("pot", "It waits for the price.", true)
	w.done("shed")
	w.board(0, "2026-12-23", strings.Replace(body, "- Paint the shed\n", "", 1))
	w.refresh(time.Hour)
	w.board(0, "2026-12-23", body)
	w.refresh(time.Hour)
	look := func(when string) {
		t.Helper()
		if row := w.row("seed order"); row.Group == inAway || row.Group == "" {
			t.Errorf("%s: what was brought back closed itself: %+v", when, row)
		}
		if row := w.row("printer"); row.Group == inAway || row.Note != "Not before spring." {
			t.Errorf("%s: %+v", when, row)
		}
		if row := w.row("pot"); row.Note != "It waits for the price." {
			t.Errorf("%s: %+v", when, row)
		}
		if row := w.row("shed"); row.Group == inAway || row.News != "Back" {
			t.Errorf("%s: what was dropped and written again closed itself: %+v", when, row)
		}
	}
	look("at once")
	w.at = w.at.Add(9 * 24 * time.Hour)
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	look("on the ninth day")
	w.refresh(time.Hour)
	look("at the next check")
	if n := w.count("need") + w.count("unclear"); n != 4 {
		t.Errorf("%d", n)
	}
	// It is no archive, though.
	w.at = w.at.Add(unread + time.Hour)
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.raw(), "seed order", "a pot", "printer")
	w.at = w.at.Add(keep + time.Hour)
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.raw(), "price", "spring", `"kind":"done"`)
}

func TestANewRequestIsAlwaysOnAList(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{user("1", noon.Add(-2*time.Hour), "Don't sell the clay pots."), lead("2", noon.Add(-time.Hour), "Can you unlock the test phone?")}
	w.init().refresh(time.Hour)
	w.done("clay pots")
	w.done("test phone")
	w.items = append(w.items, lead("3", w.at.Add(time.Minute), "Can you sell the clay pots?"), lead("4", w.at.Add(2*time.Minute), "Can you charge the test phone?"))
	w.refresh(time.Hour)
	has(t, w.list("need")+"\n"+w.list("unclear"), "Sell the clay pots", "Charge the test phone")
	if row := w.row("Unlock"); row.Group != inAway {
		t.Errorf("another request about the same phone is no reason to bring this back: %+v", row)
	}
}

func TestWhatCannotBeShownIsNotClosed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Recently delivered\n- 2026-12-22 The garden pump was fixed\n")
	w.items = []Item{lead("1", noon.Add(-time.Hour), "The seed list was published.")}
	w.init().refresh(time.Hour)
	w.done("pump was fixed")
	w.items = append(w.items, lead("2", w.at.Add(time.Minute), "The garden pump is stuck since the frost."))
	w.refresh(time.Hour)
	if row := w.row("pump was fixed"); row.Newer == "" {
		t.Fatalf("%+v", row)
	}
	w.app.Host = "another-name"
	row := w.row("pump was fixed")
	if row.Newer != "" || !strings.Contains(strings.Join(row.Lines, " "), "cannot be shown now") {
		t.Errorf("%+v", row)
	}
	w.done("pump was fixed")
	w.app.Host = "test-mac"
	if got := w.list("need"); got != "Blocked/New/The garden pump is stuck since the frost" {
		t.Errorf("a failure that nobody saw was closed: %s", got)
	}
}

func TestASourceThatAgreesBringsNothingBack(t *testing.T) {
	t.Parallel()
	const body = "## Work\n### [now] Greenhouse door\n### [next] Seed shelf\n"
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", body)
	w.report("r1", "awaiting-review", "", approve)
	w.init().refresh(time.Hour)
	w.done("Greenhouse door")
	w.fix("Seed shelf", "We dropped it.", false)
	w.done("Approve")
	w.board(0, "2026-12-24", strings.NewReplacer("[now]", "[done]", "[next]", "[done]").Replace(body))
	w.answer("r1")
	w.refresh(time.Hour)
	for _, title := range []string{"Greenhouse door", "Approve"} {
		if row := w.row(title); row.Group != inAway || row.News != "" {
			t.Errorf("%s: %s, %s, %s", title, row.Group, row.News, row.Why)
		}
	}
	if w.find(Decision, "Approve").Settled != Recorded {
		t.Error("the answer was not read")
	}
	if w.count("behind") != 0 {
		t.Errorf("the board has it as done: %s", w.list("behind"))
	}
	if row := w.row("Seed shelf"); row.News != "Back" || row.Note != "We dropped it." {
		t.Errorf("done does not fit what the owner wrote: %+v", row)
	}
}

func TestALiftedHoldEndsItsCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Work\n### [now] Sell the clay pots\n### [done] Label printer\n## Not verified\n- Label printer on the old laptop\n")
	w.items = []Item{user("1", noon.Add(-2*time.Hour), "Don't sell the clay pots.")}
	w.init().refresh(time.Hour)
	has(t, w.list("need"), "Check//Sell the clay pots", "Check//Label printer")
	hold := w.done("Don't sell")
	w.done("old laptop")
	if w.count("need") != 0 {
		t.Errorf("at once: %s", w.list("need"))
	}
	w.undo(hold)
	has(t, w.list("need"), "Sell the clay pots")
	w.done("Don't sell")
	w.refresh(time.Hour)
	if w.count("need") != 0 {
		t.Errorf("at the next check: %s", w.list("need"))
	}
}

func TestOnlyALaterFailureSpeaksAgainstAnAct(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Recently delivered\n- 2026-12-22 The garden pump was fixed\n")
	w.init().refresh(time.Hour)
	w.done("pump was fixed")
	// The conversation is added later, and holds a failure of before.
	w.talk()
	w.items = []Item{lead("1", noon.Add(-5*24*time.Hour), "The garden pump is stuck since the frost.")}
	w.init().refresh(time.Hour)
	if row := w.row("pump was fixed"); row.Group != inAway {
		t.Errorf("an old failure brought it back: %+v", row)
	}
	// The same words again are a new failure, although they are no new record.
	w.items = append(w.items, lead("2", w.at.Add(time.Minute), "The garden pump is stuck since the frost."))
	w.refresh(time.Hour)
	if row := w.row("pump was fixed"); row.News != "Back" || row.Newer == "" {
		t.Errorf("%+v", row)
	}
}

func TestEarlierWordsDoNotCloseByThemselves(t *testing.T) {
	t.Parallel()
	const body = "## Needs you\n- Choose the seed order\n## Work\n### [next] Greenhouse door\n"
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", body)
	w.init().refresh(time.Hour)
	w.done("seed order")
	w.done("Greenhouse door")
	was := w.row("seed order").ID
	w.board(0, "2026-12-23", strings.NewReplacer("seed order", "seed order for summer", "[next]", "[now]").Replace(body))
	w.refresh(time.Hour)
	// The page still finds what was said, and a draft, under the new name of the item.
	v := w.view()
	row := v.row(t, "seed order")
	if row.ID == was || !slices.Equal(row.Was, []string{was}) || v.Projects[0].Acts[0].Item != row.ID || !slices.Equal(v.Projects[0].Acts[0].On, []string{row.ID}) {
		t.Errorf("%+v, %+v", row, v.Projects[0].Acts[0])
	}
	w.board(0, "2026-12-23", body)
	w.refresh(time.Hour)
	for _, title := range []string{"seed order", "Greenhouse door"} {
		if row := w.row(title); row.Group == inAway || row.News != "Back" {
			t.Errorf("it closed itself: %+v", row)
		}
	}
	if row := w.row("seed order"); row.ID != was || slices.Contains(row.Was, was) {
		t.Errorf("%+v", row)
	}
}

func TestAnUndoOfAnEarlierStateDoesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	w.init().refresh(time.Hour)
	old := w.act(w.done("seed order"))
	if err := w.app.Remove("Garden"); err != nil {
		t.Fatal(err)
	}
	w.init().refresh(time.Hour)
	if n := w.done("seed order"); n != 1 {
		t.Fatal(n)
	}
	if err := w.app.Undo(old, "undo-key"); err != ErrStale || w.row("seed order").Group != inAway {
		t.Errorf("a page from before undid something else: %v", err)
	}
}

func TestAMessageCountsOnlyForWhatItsPageShowed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n- Pick a pot\n")
	w.init().refresh(time.Hour)
	w.done("seed order")
	seeds := w.row("seed order")
	w.undo(1)
	w.fix("seed order", "We took beans.", false)
	if _, err := w.say(w.row("pot"), Say{Kind: Copy, Text: "The seed order is done.", Told: told(seeds)}); err != ErrStale {
		t.Errorf("the page showed something else: %v", err)
	}
	board := w.row("still on the board")
	if len(board.Items) != 1 || board.Items[0].Shown != w.row("seed order").Shown {
		t.Errorf("%+v", board)
	}
	if _, err := w.say(w.row("pot"), Say{Kind: Copy, Text: "The seed order is done.", Told: told(w.row("seed order"))}); err != nil {
		t.Error(err)
	}
}

func TestANoteOutlivesTheMessageItIsAbout(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{lead("1", noon.Add(-6*24*time.Hour), "Can you check the CANARY sensor?")}
	w.init().refresh(time.Hour)
	w.fix("CANARY", "It was moved to the shed.", true)
	w.at = w.at.Add(25 * time.Hour)
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.all(), "CANARY")
	if acts := w.view().Projects[0].Acts; len(acts) != 1 || acts[0].Note != "It was moved to the shed." {
		t.Errorf("%+v", acts)
	}
	w.at = w.at.Add(keep + time.Hour)
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.raw(), "moved to the shed")
}

func TestTheWordsOfACheckLeaveWithItsMessages(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.items = []Item{user("1", noon.Add(-6*24*time.Hour), "Don't publish the CANARY guide."), lead("2", noon.Add(-6*24*time.Hour+time.Hour), "The CANARY guide was published.")}
	w.init().refresh(time.Hour)
	row := w.row("CANARY")
	for _, r := range w.view().Projects[0].Rows {
		if r.Type == Check {
			row = r
		}
	}
	if row.Type != Check {
		t.Fatalf("%+v", row)
	}
	if _, err := w.say(row, Say{Kind: Copy, Text: "You published the CANARY guide."}); err != nil {
		t.Fatal(err)
	}
	w.at = w.at.Add(48 * time.Hour)
	if err := w.app.Tidy(); err != nil {
		t.Fatal(err)
	}
	hasNot(t, w.all(), "CANARY")
}

func TestTomorrowIsNoNewsOnANewBoard(t *testing.T) {
	t.Parallel()
	const body = "## Needs you\n- Revisit the seed order tomorrow\n- Water the beans\n- Air the shed\n"
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", body)
	w.init().refresh(time.Hour)
	due := w.find(Need, "tomorrow").Due
	w.done("tomorrow")
	w.board(0, "2026-12-24", body)
	w.refresh(time.Hour)
	if row := w.row("tomorrow"); row.Group != inAway || w.find(Need, "tomorrow").Due.Equal(due) {
		t.Errorf("%+v", row)
	}
	// What waits for equally long keeps the order that its board has.
	if got := w.list("need"); got != "Needs you//Water the beans\nNeeds you//Air the shed" {
		t.Error(got)
	}
}
