package thread

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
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
	// open checks an answer whose words are not known. Deck asks once more if the report was
	// written since, and otherwise it shows the answer and takes no other.
	open := func(w *world, when string, asks bool) {
		w.t.Helper()
		row := w.row("selling the garden")
		why := "The question changed, and the answer in Deck may be to the earlier words."
		if asks {
			why = "The report was written after this answer, so it may belong to an earlier question. " + askAgain
		}
		if text := strings.Join(append(row.Lines, row.Why), " "); row.Group != inUnclear || !strings.Contains(text, why) || strings.Contains(text, "No answer is recorded") {
			w.t.Errorf("%s: %s, %q, %q", when, row.Group, row.Why, row.Lines)
		}
		if (row.Deck != "") != asks || (row.Can["o"] != "") != asks || row.Can["r"] == "" || row.Can["d"] == "" {
			w.t.Errorf("%s: Deck asks is %v: %v", when, asks, row.Can)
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
		open(w, "after the change", false)
		w.refresh(time.Hour)
		open(w, "one check later", false)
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
		open(w, "after both", false)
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
		open(w, "after the change", true)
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
		open(w, "after the break", false)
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
			if row.Group != inUnclear || row.Can["o"] == "" || !strings.Contains(strings.Join(append(row.Lines, row.Why), " "), askAgain) {
				t.Errorf("%s, %v, %q, %q", row.Group, row.Can, row.Why, row.Lines)
			}
			w.wrote("r1", noon) // so Deck takes the answer as it is
			w.refresh(time.Hour)
			row = w.row("Choose the bed")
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
	const none, foreign, broken, worded, rest = "none", "of another run", "broken", "with its words", `{"type":"markdown","markdown":"Nothing else."}`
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
		"changed, then asked anew":        {[]step{{"awaiting-review", metal, ""}, {"awaiting-review", anew, ""}}, true, "could not be used"},
		"changed, then dropped":           {[]step{{"awaiting-review", metal, ""}, {"awaiting-review", rest, ""}}, true, "could not be used"},
		"dropped":                         {[]step{{"awaiting-review", rest, ""}}, true, "could not be used"}, // what it was given to is not known
		"dropped, with its words":         {[]step{{"awaiting-review", rest, worded}}, false, "there is an answer in Deck"},
		"changed and dropped, with them":  {[]step{{"awaiting-review", metal, worded}, {"awaiting-review", rest, worded}}, true, otherWords},
		"closed without the answer":       {[]step{{"done", metal, none}}, true, "no answer is recorded"},
		"changed, closed without it":      {[]step{{"awaiting-review", metal, ""}, {"done", metal, none}}, true, "no answer is recorded"},
		"closed with one of another run":  {[]step{{"done", bed, foreign}}, true, "could not be used"},
		"closed with a broken file":       {[]step{{"done", bed, broken}}, true, "could not be used"},
		"dropped, then without it":        {[]step{{"awaiting-review", rest, ""}, {"awaiting-review", rest, none}}, true, "no answer is recorded"},
		"dropped, then with a bad file":   {[]step{{"awaiting-review", rest, ""}, {"awaiting-review", rest, broken}}, true, "could not be used"},
		"dropped, then deleted":           {[]step{{"awaiting-review", rest, worded}, {"", "", ""}}, false, "there is an answer in Deck"},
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
				case worded:
					w.write(path, strings.Replace(string(data), `"value":`, `"asked":`+bed+`,"value":`, 1))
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
		open(w, "after both", true)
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
	t.Run("answered and changed before the first check", func(t *testing.T) {
		w := newWorld(t, "Garden")
		w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
		w.report("r1", "awaiting-review", "", first)
		w.answeredAt("r1", "go", "approved")
		w.at = w.at.Add(time.Minute)
		w.report("r1", "awaiting-review", "", second)
		w.init().refresh(time.Hour)
		open(w, "at the first check", true)
		w.answeredAt("r1", "go", "approved")
		w.refresh(time.Hour)
		closed(w, "answered again")
	})
	t.Run("another layout", func(t *testing.T) {
		w := start(t)
		w.answeredAt("r1", "go", "approved")
		path := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/responses.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		w.write(path, strings.Replace(string(data), `"value":`, `"asked":`+first+`,"value":`, 1))
		w.report("r1", "awaiting-review", "", strings.Replace(first, `"id"`, "\n \"id\"", 1))
		w.refresh(time.Hour)
		if w.listed("seed plan") {
			t.Error("the words are the same")
		}
	})
}

// answeredTo records an answer with the words that the report has now, as Deck does.
func (w *world) answeredTo(run, block, value string) {
	w.t.Helper()
	dir := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports", run)
	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		w.t.Fatal(err)
	}
	rep, err := manifest.Parse(data)
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := manifest.Question(rep, block)
	if err != nil {
		w.t.Fatal(err)
	}
	w.answeredAt(run, block, value)
	path := filepath.Join(dir, "responses.json")
	if data, err = os.ReadFile(path); err != nil {
		w.t.Fatal(err)
	}
	w.write(path, strings.Replace(string(data), `"value"`, `"asked":`+string(manifest.Words(b))+`,"value"`, 1))
}

// If Deck kept the words that an answer was given to, they alone decide, whatever the dates are.
func TestTheWordsOfAnAnswerDecide(t *testing.T) {
	t.Parallel()
	const (
		bed    = `{"type":"ask","id":"go","mode":"choice","prompt":"Choose the bed","options":["north","south"]}`
		rest   = `{"type":"markdown","markdown":"Nothing else."}`
		mine   = otherWords
		inNeed = "need"
	)
	metal, pump := strings.Replace(bed, `"north","south"`, `"steel","brass"`, 1), strings.Replace(bed, "the bed", "the pump", 1)
	type step struct{ status, blocks, answer string } // an answer is to the words of this step
	for name, tc := range map[string]struct {
		steps []step
		bed   string // where it is listed in the end, if at all
		pump  string
		not   string // what nothing may say
	}{
		"answered":           {[]step{{"", "", "north"}}, "", "", mine},
		"and other options":  {[]step{{"", "", "north"}, {"awaiting-review", metal, ""}}, inNeed, "", askAnew},
		"and other words":    {[]step{{"", "", "north"}, {"awaiting-review", pump, ""}}, "", inNeed, askAnew},
		"and its words back": {[]step{{"", "", "north"}, {"awaiting-review", pump, ""}, {"awaiting-review", bed, ""}}, "", "", mine},
		"and other words, and an answer to those":   {[]step{{"", "", "north"}, {"awaiting-review", pump, "south"}}, "", "", mine},
		"and closed with other words":               {[]step{{"", "", "north"}, {"done", pump, ""}}, "", "", "the pump"},
		"and dropped":                               {[]step{{"", "", "north"}, {"awaiting-review", rest, ""}}, "", "", mine},
		"other words, answered and then dropped":    {[]step{{"awaiting-review", pump, "south"}, {"awaiting-review", rest, ""}}, "", "", mine},
		"other words, answered and then closed":     {[]step{{"awaiting-review", pump, "south"}, {"done", pump, ""}}, "", "", mine},
		"other words, closed in the same check":     {[]step{{"done", pump, "south"}}, "", "", mine},
		"an answer to words that Thread never saw":  {[]step{{"?", pump, "south"}, {"awaiting-review", rest, ""}}, inUnclear, "", inDeck},
		"the same, and the report is finished then": {[]step{{"?", pump, "south"}, {"done", rest, ""}}, inUnclear, "", inDeck},
	} {
		for _, date := range []string{"new", "old"} {
			t.Run(name+", with a "+date+" date", func(t *testing.T) {
				w := newWorld(t, "Garden")
				w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
				w.report("r1", "awaiting-review", "", bed)
				w.init().refresh(time.Hour)
				for _, s := range tc.steps {
					w.at = w.at.Add(time.Minute)
					unseen := s.status == "?"
					if unseen {
						s.status = "awaiting-review"
					}
					if s.status != "" {
						w.report("r1", s.status, "", s.blocks)
					}
					if s.answer != "" {
						w.answeredTo("r1", "go", s.answer)
					}
					if at := w.at.Add(time.Minute); date == "new" {
						w.wrote("r1", at)
					} else {
						w.wrote("r1", noon)
					}
					if !unseen {
						w.refresh(time.Hour)
					}
				}
				for _, when := range []string{"right after", "a day later"} {
					for title, want := range map[string]string{"Choose the bed": tc.bed, "Choose the pump": tc.pump} {
						if got := w.listed(title); got != (want != "") {
							t.Fatalf("%s: %q is listed: %v. %s, %s", when, title, got, w.list("need"), w.list("unclear"))
						} else if got {
							row := w.row(title)
							text := strings.Join(append(row.Lines, row.Why), " ")
							if row.Group != want || (row.Can["o"] != "") != (want == inNeed) || !strings.Contains(text, mine) {
								t.Errorf("%s: %q is in %s: %v, %q", when, title, row.Group, row.Can, text)
							}
						}
					}
					if strings.Contains(w.all(), tc.not) {
						t.Errorf("%s: it says %q", when, tc.not)
					}
					w.refresh(24 * time.Hour)
				}
			})
		}
	}
	t.Run("closed here, then answered and changed", func(t *testing.T) {
		w := newWorld(t, "Garden")
		w.report("r1", "awaiting-review", "", bed)
		w.init().refresh(time.Hour)
		w.done("Choose the bed")
		w.answeredTo("r1", "go", "north")
		if w.refresh(time.Hour); w.listed("Choose the bed") {
			t.Error("it is closed, and answered too")
		}
		w.report("r1", "awaiting-review", "", pump)
		if w.refresh(time.Hour); !w.listed("Choose the pump") {
			t.Error("nobody answered or closed this")
		}
	})
	// An older Deck writes the file without the words. Then the dates have to do again.
	t.Run("the words are dropped", func(t *testing.T) {
		w := newWorld(t, "Garden")
		w.report("r1", "awaiting-review", "", bed)
		w.init().refresh(time.Hour)
		w.answeredTo("r1", "go", "north")
		w.report("r1", "awaiting-review", "", pump)
		w.refresh(time.Hour)
		w.answeredAt("r1", "go", "north")
		w.at = w.at.Add(-2 * time.Hour)
		w.answeredAt("r1", "go", "north")
		w.at = w.at.Add(2 * time.Hour)
		w.refresh(time.Hour)
		if row := w.row("Choose the pump"); row.Group != inUnclear {
			t.Errorf("%s, %q", row.Group, row.Why)
		}
	})
}

// Until 2026, a question was named after the raw text of its block, with what Deck does not
// show. Nothing of what the owner said about it changes with the new name.
func TestWhatWasSaidStandsUnderANewName(t *testing.T) {
	t.Parallel()
	for name, gap := range map[string]time.Duration{"soon": time.Hour, "after the record of a closed item is gone": 9 * 24 * time.Hour} {
		t.Run(name, func(t *testing.T) { whatWasSaidStands(t, gap) })
	}
}

func whatWasSaidStands(t *testing.T, gap time.Duration) {
	blocks := map[string]string{
		"Paint the shed":   `{"type":"ask","id":"a","mode":"yesno","prompt":"Paint the shed?","options":[]}`,
		"Order the gravel": `{"type":"approval","id":"b","title":"","prompt":"Order the gravel","hint":"not shown"}`,
		"Move the fence":   `{"type":"approval","id":"c","pills":[{"text":"soon","level":""}],"prompt":"Move the fence"}`,
		"Sell the mower":   `{"type":"approval","id":"d","title":"","prompt":"Sell the mower"}`,
		"Plant the hedge":  `{"type":"approval","id":"e","title":"","prompt":"Plant the hedge"}`,
	}
	w := newWorld(t, "Garden")
	w.app.Report = func(string, string, int, string) string { return "https://deck.example/r/garden/r1" }
	w.report("r1", "awaiting-review", "", strings.Join(slices.Sorted(maps.Values(blocks)), ","))
	w.at = noon.Add(-24 * time.Hour)
	w.answeredAt("r1", "d", "approved") // before the report, so it is not known if it counts
	w.at = noon
	w.init().refresh(time.Hour)
	w.done("Paint the shed")
	w.fix("Order the gravel", "It is sand.", true)
	w.undo(w.done("Move the fence"))
	w.done("Sell the mower")
	look := func() string {
		var out []string
		for _, r := range w.view().Projects[0].Rows {
			out = append(out, strings.Join([]string{r.Group, r.Title, r.Note, r.News, strings.Join(r.Lines, "/")}, "|"))
		}
		slices.Sort(out)
		return strings.Join(out, "\n")
	}
	w.refresh(time.Hour)
	before := look()
	// The state as that Deck had it.
	st, rev := w.state(), map[string]string{}
	for _, r := range st.Projects[0].Records {
		for title, block := range blocks {
			if strings.Contains(r.Title, title) {
				was := r.Rev
				r.Asked, r.Note = manifest.Asked(manifest.Block{Raw: []byte(block)}), strings.Replace(r.Note, askAgain, askAnew, 1)
				r.Rev = r.revision()
				if rev[was] = r.Rev; was == r.Rev {
					t.Fatal("it has the same name")
				}
			}
		}
	}
	for _, a := range st.Projects[0].Acts {
		for i, s := range a.On {
			for _, r := range st.Projects[0].Records {
				if r.ID == s.ID {
					a.On[i].Asked, a.On[i].Rev = r.Asked, rev[s.Rev]
				}
			}
		}
	}
	data, err := json.Marshal(st)
	if err != nil || len(rev) != len(blocks) {
		t.Fatal(err, rev)
	}
	w.write(filepath.Join(w.app.Dir, StateName), string(data))
	for _, gap := range []time.Duration{gap, time.Hour} {
		if w.refresh(gap); look() != before {
			t.Fatalf("it was\n%s\nand is\n%s", before, look())
		}
	}
	// A real change still counts.
	w.report("r1", "awaiting-review", "", strings.Replace(blocks["Paint the shed"], "shed", "shed red", 1))
	if w.refresh(time.Hour); !w.listed("Paint the shed red") {
		t.Error("this is another question")
	}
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

// What Thread says about an answer to other words is true, also after a second change and once
// the report is finished. The words before the last change need not be those of the answer.
func TestWhatIsSaidAboutAnEarlierAnswer(t *testing.T) {
	t.Parallel()
	const bed, mine = `{"type":"approval","id":"go","prompt":"Dig the bed"}`, otherWords
	dig := func(what string) string { return strings.Replace(bed, "the bed", what, 1) }
	for name, tc := range map[string]struct {
		checked bool // between the changes
		row     string
		first   string
	}{
		"each change was seen":  {true, "Dig the pond by", "The report no longer asks for this."},
		"all between two looks": {false, "Dig the bed", "The report no longer asks for this."},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "Garden")
			w.report("r1", "awaiting-review", "", bed)
			w.init().refresh(time.Hour)
			step := func(status, blocks string) {
				w.at = w.at.Add(time.Minute)
				if w.report("r1", status, "", blocks); tc.checked {
					w.refresh(time.Hour)
				}
			}
			step("awaiting-review", dig("the well"))
			path := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/responses.json")
			w.write(path, `{"version":1,"project":"garden","run":"r1","responses":{"go":{"block":"go","value":"approved","at":"`+w.at.Format(time.RFC3339)+`","asked":`+dig("the well")+`}}}`)
			step("awaiting-review", dig("the ditch"))
			step("awaiting-review", dig("the pond"))
			if tc.checked {
				if r := w.row("Dig the pond"); r.Why != mine || strings.Contains(strings.Join(r.Lines, " "), "ditch") {
					t.Errorf("%q, %q", r.Why, r.Lines)
				}
			}
			if tc.checked { // a date in the words takes nothing of that away
				step("awaiting-review", dig("the pond by 2026-12-29"))
				if r := w.row("Dig the pond by"); r.Why != mine || !strings.Contains(strings.Join(r.Lines, " "), "It is due") {
					t.Errorf("%q, %q", r.Why, r.Lines)
				}
			}
			step("done", dig("the lake"))
			w.refresh(time.Hour)
			r := w.row(tc.row)
			if text := strings.Join(r.Lines, " "); r.Why != tc.first || !strings.Contains(text, mine) || strings.Contains(text, "ditch") || strings.Contains(r.Why+text, "no answer") || strings.Contains(text, "It is due") {
				t.Errorf("%q, %q", r.Why, r.Lines)
			}
		})
	}
}

// A page with another explanation of an item than now cannot close it.
func TestAnEarlierAnswerIsPartOfWhatIsShown(t *testing.T) {
	t.Parallel()
	const bed = `{"type":"approval","id":"go","prompt":"Dig the bed"}`
	w := newWorld(t, "Garden")
	w.report("r1", "awaiting-review", "", bed)
	w.init().refresh(time.Hour)
	path := filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/responses.json")
	w.report("r1", "done", "", `{"type":"markdown","markdown":"Nothing else."}`)
	shown := map[string]string{}
	for _, step := range []struct{ file, says, not string }{
		{"broken", "could not be used", "other words"},
		{`{"version":1,"project":"garden","run":"r1","responses":{"go":{"block":"go","value":"approved","at":"2026-12-23T12:30:00-06:00","asked":` + strings.Replace(bed, "bed", "pond", 1) + `}}}`, otherWords, "could not"},
		{"broken", "could not be used", "other words"},
		{`{"version":1,"project":"garden","run":"r1","responses":{}}`, "no answer is recorded", "other words"},
	} {
		w.write(path, step.file)
		w.refresh(time.Hour)
		r := w.row("Dig the bed")
		text := r.Why + " " + strings.Join(r.Lines, " ")
		if !strings.Contains(text, step.says) || strings.Contains(text, step.not) {
			t.Errorf("after %.20q it says %q", step.file, text)
		}
		if was, ok := shown[r.Shown]; ok && was != text {
			t.Errorf("%q and %q count as the same", was, text)
		}
		shown[r.Shown] = text
	}
}

// A date in a question presses nobody once its report does not ask it any more.
func TestADateInADroppedQuestionCountsForNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.report("r1", "awaiting-review", "", `{"type":"approval","id":"go","prompt":"Dig the bed by 2026-12-24"}`)
	w.init().refresh(time.Hour)
	if r := w.row("Dig the bed"); r.Kind != "Deadline" || !strings.Contains(r.Why, "It is due") {
		t.Fatalf("%q, %q", r.Kind, r.Why)
	}
	w.report("r1", "done", "", `{"type":"markdown","markdown":"Nothing else."}`)
	w.refresh(time.Hour)
	for _, later := range []time.Duration{time.Hour, 48 * time.Hour} {
		w.refresh(later)
		r := w.row("Dig the bed")
		if text := r.Why + " " + strings.Join(r.Lines, " "); r.Kind != "Decision" || r.News != "" || strings.Contains(text, "due") {
			t.Errorf("%q, %q, %q", r.Kind, r.News, text)
		}
	}
}

// If a report ends with two questions of one id, it is not known which one the answer was to.
func TestADroppedQuestionWithASharedIDStaysInDoubt(t *testing.T) {
	t.Parallel()
	ask := func(what string) string { return `{"type":"approval","id":"go","prompt":"Dig the ` + what + `"}` }
	for name, saved := range map[string]string{"with its words": `,"asked":` + ask("bed"), "without words": ""} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "Garden")
			w.report("r1", "awaiting-review", "", ask("bed"))
			w.init().refresh(time.Hour)
			w.write(filepath.Join(w.conf[0].Checkouts[0], ".harness/reports/r1/responses.json"),
				`{"version":1,"project":"garden","run":"r1","responses":{"go":{"block":"go","value":"approved","at":"2026-12-23T12:30:00-06:00"`+saved+`}}}`)
			w.report("r1", "done", "", ask("pond")+","+ask("well"))
			w.refresh(time.Hour)
			r := w.row("Dig the bed")
			if text := r.Why + " " + strings.Join(r.Lines, " "); !strings.Contains(text, "It is not known if this was answered") || strings.Contains(text, "no answer") {
				t.Errorf("%q", text)
			}
		})
	}
}
