package thread

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answeredAt records an answer in Deck at this very moment of the test's clock.
func (w *world) answeredAt(run, block, value string) {
	at := w.at.Format(time.RFC3339)
	w.write(filepath.Join(w.conf[0].Checkouts[0], ".harness/reports", run, "responses.json"),
		fmt.Sprintf(`{"version":1,"project":"garden","run":%q,"updated":%q,"responses":{%q:{"block":%q,"value":%q,"at":%q}}}`, run, at, block, block, value, at))
}

// wrote dates the file of a report.
func (w *world) wrote(run string, at time.Time) {
	w.t.Helper()
	if err := os.Chtimes(filepath.Join(w.conf[0].Checkouts[0], ".harness/reports", run, "report.json"), at, at); err != nil {
		w.t.Fatal(err)
	}
}

// An answer belongs to the words that it was given to. A report that asks something else
// under the same names, with the same date, is not answered by it.
func TestAnAnswerDoesNotCountForOtherWords(t *testing.T) {
	t.Parallel()
	const first, second = `{"type":"approval","id":"go","prompt":"Approve the seed plan"}`, `{"type":"approval","id":"go","prompt":"Approve selling the garden"}`
	start := func(t *testing.T) *world {
		w := newWorld(t, "Garden")
		w.report("r1", "awaiting-review", "", first)
		w.wrote("r1", w.at)
		w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
		w.init().refresh(time.Hour)
		return w
	}
	closed := func(w *world, when string) {
		w.t.Helper()
		if w.listed("selling the garden") || w.listed("seed plan") {
			w.t.Errorf("%s: %s, %s", when, w.list("need"), w.list("unclear"))
		}
	}
	open := func(w *world, when string) {
		w.t.Helper()
		row := w.row("selling the garden")
		if text := strings.Join(append(row.Lines, row.Why), " "); row.Group != inUnclear || !strings.Contains(text, "The question changed, and the answer in Deck may be to the earlier words.") || strings.Contains(text, "No answer is recorded") {
			w.t.Errorf("%s: %s, %q, %q", when, row.Group, row.Why, row.Lines)
		}
		if row.Deck != "" || row.Can["o"] != "" || row.Can["r"] == "" || row.Can["d"] == "" {
			w.t.Errorf("%s: Deck shows the earlier answer and takes no other: %v", when, row.Can)
		}
	}
	t.Run("answered, checked, then changed", func(t *testing.T) {
		w := start(t)
		w.answeredAt("r1", "go", "approved")
		w.refresh(time.Hour)
		if w.listed("seed plan") {
			t.Fatal("the answer was not seen")
		}
		w.report("r1", "awaiting-review", "", second)
		w.wrote("r1", noon) // a copy can keep an old date
		w.refresh(time.Hour)
		open(w, "after the change")
		w.refresh(time.Hour)
		open(w, "one check later")
		n := w.done("selling the garden")
		for _, r := range w.view().Projects[0].Rows {
			if strings.HasPrefix(r.ID, "deck-") {
				t.Errorf("Deck has an answer, so it does not wait: %+v", r)
			}
		}
		w.undo(n)
		w.at = w.at.Add(time.Minute)
		w.answeredAt("r1", "go", "approved")
		w.refresh(time.Hour)
		closed(w, "after a new answer")
	})
	t.Run("answered and changed between two checks, with an old date", func(t *testing.T) {
		w := start(t)
		w.at = w.at.Add(time.Hour)
		w.answeredAt("r1", "go", "approved")
		w.report("r1", "awaiting-review", "", second)
		w.wrote("r1", noon)
		w.refresh(time.Hour)
		open(w, "after both")
	})
	t.Run("closed here and answered long ago", func(t *testing.T) {
		w := start(t)
		w.done("seed plan")
		w.at = w.at.Add(time.Minute)
		w.answeredAt("r1", "go", "approved")
		for range 9 {
			w.refresh(24 * time.Hour)
		}
		closed(w, "before the change")
		w.report("r1", "awaiting-review", "", second)
		w.refresh(24 * time.Hour)
		open(w, "after the change")
	})
	t.Run("closed here, answered, changed with an old date, and not checked for long", func(t *testing.T) {
		w := start(t)
		w.done("seed plan")
		between := w.at.Add(time.Minute)
		w.at = w.at.Add(time.Hour)
		w.answeredAt("r1", "go", "approved")
		w.refresh(time.Hour)
		w.report("r1", "awaiting-review", "", second)
		w.wrote("r1", between)
		w.refresh(9 * 24 * time.Hour)
		open(w, "after the break")
	})
	for name, change := range map[string][2]string{"other options": {`"north","south"`, `"steel","brass"`}, "a newer report": {"2026-12-23T10:00:00", "2026-12-23T23:00:00"}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "Garden")
			w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
			w.report("r1", "awaiting-review", "", `{"type":"ask","id":"go","mode":"choice","prompt":"Choose the bed","options":["north","south"]}`)
			w.init().refresh(time.Hour)
			w.answeredAt("r1", "go", "north")
			path := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/report.json")
			data, _ := os.ReadFile(path)
			text := strings.Replace(string(data), change[0], change[1], 1)
			if text == string(data) {
				t.Fatal("nothing was changed")
			}
			w.write(path, text)
			w.refresh(24 * time.Hour)
			row := w.row("Choose the bed")
			if row.Group != inUnclear || row.Can["o"] != "" || !strings.Contains(strings.Join(append(row.Lines, row.Why), " "), askAnew) {
				t.Errorf("%s, %v, %q, %q", row.Group, row.Can, row.Why, row.Lines)
			}
			n := w.done("Choose the bed")
			for _, r := range w.view().Projects[0].Rows {
				if strings.HasPrefix(r.ID, "deck-") {
					t.Errorf("Deck does not wait for it: %+v", r)
				}
			}
			if w.undo(n); !w.listed("Choose the bed") {
				t.Fatal("it is open again")
			}
			w.write(path, strings.Replace(text, `"awaiting-review"`, `"done"`, 1))
			for _, when := range []string{"right after", "a day later"} {
				if w.refresh(24 * time.Hour); w.listed("Choose the bed") {
					t.Errorf("%s: its report is closed: %s", when, w.list("unclear"))
				}
			}
		})
	}
	for _, status := range []string{"open", "closed here"} {
		t.Run(status+", answered, then changed and closed with a date in between", func(t *testing.T) {
			w := start(t)
			if status == "closed here" {
				w.done("seed plan")
			}
			w.at = w.at.Add(time.Hour)
			between := w.at
			w.at = w.at.Add(time.Hour)
			w.answeredAt("r1", "go", "approved")
			w.report("r1", "done", "", second)
			w.wrote("r1", between)
			for range 2 {
				w.refresh(time.Hour)
				if text := w.all(); strings.Contains(text, "selling the garden") || !strings.Contains(text, inDeck) {
					t.Error("the answer stands beside words that it was not given to")
				}
				closed(w, "its report is closed")
			}
		})
	}
	// However Thread came to forget the earlier words, a closed report cannot put the old
	// answer beside new ones.
	for name, days := range map[string]int{"not checked for long": 0, "closed here long ago": 46, "the answers are away for one check": 0} {
		t.Run("changed and closed, "+name, func(t *testing.T) {
			w := start(t)
			w.done("seed plan")
			for range days {
				w.refresh(24 * time.Hour)
			}
			w.at = w.at.Add(8 * 24 * time.Hour)
			w.answeredAt("r1", "go", "approved")
			w.report("r1", "done", "", second)
			path := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/responses.json")
			answers, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for n := range 4 {
				if name == "the answers are away for one check" && n == 1 {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else {
					w.write(path, string(answers))
				}
				if w.refresh(24 * time.Hour); strings.Contains(w.all(), "selling the garden") {
					t.Errorf("check %d: the answer stands beside words that it was not given to", n+1)
				}
			}
		})
	}
	// A question that is not asked any more is settled by an answer that Deck has then, and
	// by nothing else. steps are what the lead does, with a check after each.
	const bed = `{"type":"ask","id":"go","mode":"choice","prompt":"Choose the bed","options":["north","south"]}`
	metal, anew := strings.Replace(bed, `"north","south"`, `"steel","brass"`, 1), strings.NewReplacer(`"go"`, `"go2"`, "the bed", "another bed").Replace(bed)
	const none, foreign, broken, rest = "none", "of another run", "broken", `{"type":"markdown","markdown":"Nothing else."}`
	type step struct{ status, blocks, answers string }
	for name, tc := range map[string]struct {
		steps []step
		open  bool
		says  string
	}{
		"closed":                          {[]step{{"done", metal, ""}}, false, "there is an answer in Deck"},
		"changed, then closed":            {[]step{{"awaiting-review", metal, ""}, {"done", metal, ""}}, false, "there is an answer in Deck"},
		"changed, dropped, then closed":   {[]step{{"awaiting-review", metal, ""}, {"awaiting-review", rest, ""}, {"done", rest, ""}}, false, "there is an answer in Deck"},
		"changed, dropped and closed":     {[]step{{"awaiting-review", metal, ""}, {"done", rest, ""}}, false, "there is an answer in Deck"},
		"changed, then asked anew":        {[]step{{"awaiting-review", metal, ""}, {"awaiting-review", anew, ""}}, false, "there is an answer in Deck"},
		"dropped":                         {[]step{{"awaiting-review", rest, ""}}, false, "there is an answer in Deck"},
		"closed without the answer":       {[]step{{"done", metal, none}}, true, "no answer is recorded"},
		"changed, closed without it":      {[]step{{"awaiting-review", metal, ""}, {"done", metal, none}}, true, "no answer is recorded"},
		"closed with one of another run":  {[]step{{"done", bed, foreign}}, true, "could not be used"},
		"closed with a broken file":       {[]step{{"done", bed, broken}}, true, "could not be used"},
		"dropped, then without it":        {[]step{{"awaiting-review", rest, ""}, {"awaiting-review", rest, none}}, true, "no answer is recorded"},
		"dropped, then with a bad file":   {[]step{{"awaiting-review", rest, ""}, {"awaiting-review", rest, broken}}, true, "could not be used"},
		"dropped, then deleted":           {[]step{{"awaiting-review", rest, ""}, {"", "", ""}}, false, "there is an answer in Deck"},
		"changed, then deleted":           {[]step{{"awaiting-review", metal, ""}, {"", "", ""}}, true, "It is not there any more."},
		"changed, closed with a bad file": {[]step{{"awaiting-review", metal, ""}, {"done", metal, broken}}, true, "could not be used"},
	} {
		t.Run("not asked any more: "+name, func(t *testing.T) {
			w := newWorld(t, "Garden")
			w.report("r1", "awaiting-review", "", bed)
			w.init().refresh(time.Hour)
			w.answeredAt("r1", "go", "north")
			path := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/responses.json")
			data, _ := os.ReadFile(path)
			for _, s := range tc.steps {
				if w.report("r1", s.status, "", s.blocks); s.status == "" {
					if err := os.RemoveAll(filepath.Dir(path)); err != nil {
						t.Fatal(err)
					}
				}
				switch s.answers {
				case none:
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				case foreign:
					w.write(path, strings.Replace(string(data), `"r1"`, `"r0"`, 1))
				case broken:
					w.write(path, strings.Replace(string(data), `"north"`, `23`, 1))
				}
				w.refresh(time.Hour)
			}
			for _, when := range []string{"right after", "a day later"} {
				text := w.find(Question, "Choose the bed").Note
				if tc.open {
					row := w.row("Choose the bed")
					text = strings.Join(append(row.Lines, row.Why), " ")
				}
				if w.listed("Choose the bed") != tc.open || !strings.Contains(text, tc.says) || strings.Contains(text, askAnew) {
					t.Errorf("%s: %s, %s, %q", when, w.list("need"), w.list("unclear"), text)
				}
				w.refresh(24 * time.Hour)
			}
		})
	}
	t.Run("two questions with one id", func(t *testing.T) {
		w := newWorld(t, "Garden")
		w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
		w.report("r1", "awaiting-review", "", bed+","+strings.Replace(bed, "the bed", "the pump", 1))
		w.init().refresh(time.Hour)
		if row := w.row("Choose the bed"); row.Group != inUnclear || row.Can["o"] != "" || row.Can["d"] == "" {
			t.Errorf("one answer would count for both: %s, %v", row.Group, row.Can)
		}
	})
	t.Run("answered while the check ran", func(t *testing.T) {
		w := start(t)
		w.at = w.at.Add(2 * time.Hour)
		w.answeredAt("r1", "go", "approved")
		w.at = w.at.Add(-2 * time.Hour)
		w.refresh(time.Hour)
		row := w.row("seed plan")
		if text := strings.Join(append(row.Lines, row.Why), " "); row.Group != inUnclear || row.Can["o"] != "" || !strings.Contains(text, "check again") || strings.Contains(text, askAnew) {
			t.Errorf("%s, %v, %q", row.Group, row.Can, text)
		}
		w.refresh(2 * time.Hour)
		closed(w, "at the next check")
	})
	for name, end := range map[string][2]string{"finished": {"done", ""}, "archived": {"awaiting-review", `,"archived":true`}} {
		t.Run("a "+name+" report asks nothing", func(t *testing.T) {
			w := start(t)
			w.answeredAt("r1", "go", "approved")
			w.refresh(time.Hour)
			w.report("r1", end[0], end[1], second)
			w.refresh(time.Hour)
			closed(w, "right after")
			w.refresh(24 * time.Hour)
			closed(w, "a day later")
			// What was approved is the seed plan. Nothing may say more.
			if text := w.all(); !strings.Contains(text, "seed plan") || strings.Contains(text, "selling the garden") {
				t.Error("the answer stands beside words that it was not given to")
			}
		})
	}
	t.Run("answered and changed between two checks", func(t *testing.T) {
		w := start(t)
		w.at = w.at.Add(time.Hour)
		w.answeredAt("r1", "go", "approved")
		w.report("r1", "awaiting-review", "", second)
		w.wrote("r1", w.at.Add(time.Minute))
		w.refresh(time.Hour)
		open(w, "after both")
	})
	t.Run("changed and then answered between two checks", func(t *testing.T) {
		w := start(t)
		w.at = w.at.Add(time.Hour)
		w.report("r1", "awaiting-review", "", second)
		w.wrote("r1", w.at)
		w.at = w.at.Add(time.Minute)
		w.answeredAt("r1", "go", "approved")
		w.refresh(time.Hour)
		closed(w, "answered after the change")
	})
	t.Run("another layout", func(t *testing.T) {
		w := start(t)
		w.answeredAt("r1", "go", "approved")
		w.report("r1", "awaiting-review", "", strings.Replace(first, `"id"`, "\n \"id\"", 1))
		w.refresh(time.Hour)
		if w.listed("seed plan") {
			t.Error("the words are the same")
		}
	})
}

// Names that only differ late are still two names.
func TestLongNamesOfReportsAndQuestionsStayApart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	run, block := strings.Repeat("r", 110), strings.Repeat("q", 90)
	ask := func(id, prompt string) string {
		return fmt.Sprintf(`{"type":"approval","id":%q,"prompt":%q}`, id, prompt)
	}
	w.report(run+"1", "awaiting-review", "", ask("a", "Approve the north bed"))
	w.report(run+"2", "awaiting-review", "", ask("a", "Approve the south bed"))
	w.report("r3", "awaiting-review", "", ask(block+"1", "Approve the east bed")+","+ask(block+"2", "Approve the west bed"))
	w.report("r4", "awaiting-review", "", ask("/tmp/one", "Approve the first pot")+","+ask("/tmp/two", "Approve the second pot"))
	w.init().refresh(time.Hour)
	for _, bed := range []string{"north bed", "south bed", "east bed", "west bed", "first pot", "second pot"} {
		if !w.listed(bed) {
			t.Errorf("%s is missing in %s", bed, w.list("need"))
		}
	}
	w.done("north bed")
	if w.listed("north bed") || !w.listed("south bed") {
		t.Error("closing one closed another")
	}
	hasNot(t, w.all(), "/tmp/one")
}

func TestAProjectNameIsNoOption(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	for _, name := range []string{"--all", "-x", "-"} {
		e := w.conf[0]
		e.Name = name
		if err := w.app.Check(e); err == nil {
			t.Errorf("%q was accepted", name)
		}
		if err := w.app.Add(e); err == nil {
			t.Errorf("%q was added", name)
		}
	}
}

// A state that no build of Thread writes is refused as a whole, or it is harmless. It
// never stops the program, so the owner can always look and remove it.
func TestAStateOfAnotherShapeStopsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden").talk()
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seeds\n- Pick a pot\n")
	w.report("r1", "awaiting-review", "", approve)
	w.items = []Item{user("1", noon.Add(-time.Hour), "Don't sell the clay pots."), lead("2", noon.Add(-time.Minute), "The pump failed twice.")}
	w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
	w.init().refresh(time.Hour)
	w.fix("seeds", "Beans.", true)
	w.undo(w.done("Pick a pot"))
	full := w.raw()
	w.app.Remove("")
	for name, text := range map[string]string{"after a check": full, "just added": w.init().raw()} {
		t.Run(name, func(t *testing.T) { damage(t, w, text) })
	}
}

func damage(t *testing.T, w *world, text string) {
	path := filepath.Join(w.app.Dir, StateName)
	w.write(path, text)
	var state any
	if err := json.Unmarshal([]byte(text), &state); err != nil {
		t.Fatal(err)
	}
	try := func(name string) (err error) {
		t.Helper()
		data, _ := json.Marshal(state)
		w.write(path, string(data))
		defer func() {
			if p := recover(); p != nil {
				t.Errorf("%s: %v", name, p)
			}
		}()
		_, err = w.app.View()
		w.app.Projects()
		w.app.Leaves(w.conf[0])
		return err
	}
	if err := try("as it was"); err != nil {
		t.Fatal(err)
	}
	other := []any{nil, "", "x", thread, 0.0, -1.0, false, []any{}, map[string]any{}}
	refused := map[string]error{}
	var walk func(name string, v any, set func(any))
	walk = func(name string, v any, set func(any)) {
		for i, o := range other {
			set(o)
			refused[fmt.Sprint(name, " ", i)] = try(fmt.Sprintf("%s as %#v", name, o))
		}
		set(v)
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				walk(name+"."+k, x, func(o any) { v[k] = o })
			}
		case []any:
			for i, x := range v {
				walk(fmt.Sprint(name, ".", i), x, func(o any) { v[i] = o })
			}
		}
	}
	walk("", state, func(o any) {
		if o != nil {
			state = o
		}
	})
	for _, name := range []string{".projects.0.sources 0", ".projects.0.sources 7", ".projects.0.sources.0.kind 1", ".projects.0.sources.0.kind 2", ".projects.0.sources.1.kind 2", ".projects.0.sources.0.enrolled 1"} {
		if err, ok := refused[name]; !ok || err != errState {
			t.Errorf("%s: %v, %v", name, ok, err)
		}
	}
	w.write(path, "{")
	if err := w.app.Remove(""); err != nil {
		t.Fatal(err)
	}
}

// What an owner agreed to is what they were shown, also if someone changed it meanwhile.
func TestAddingAgainDeletesOnlyWhatWasAgreedTo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seeds\n")
	w.init().refresh(time.Hour)
	mine := w.conf[0]
	if gone, _, err := w.app.Leaves(mine); err != nil || len(gone) != 0 {
		t.Fatal(gone, err)
	}
	both := mine
	both.Checkouts = []string{mine.Checkouts[0], w.checkout("shed")} // from another terminal
	if err := w.app.Add(both); err != nil {
		t.Fatal(err)
	}
	if err := w.app.Add(mine); err == nil {
		t.Error("nobody was told that the shed would go")
	}
	if list, err := w.app.Projects(); err != nil || len(list[0].Checkouts) != 2 {
		t.Error(list, err)
	}
	gone, agreed, err := w.app.Leaves(mine)
	if err != nil || len(gone) != 1 || gone[0] != both.Checkouts[1] {
		t.Fatal(gone, err)
	}
	mine.Agreed = agreed
	if err := w.app.Add(both); err != nil { // the same folder, but added anew after the question
		t.Fatal(err)
	}
	if err := w.app.Add(mine); err == nil {
		t.Error("an old yes was used for something newer")
	}
	if err := w.app.Add(w.agreed(mine)); err != nil {
		t.Error(err)
	}
	if !w.listed("Choose the seeds") {
		t.Error("what stays was lost")
	}
}
