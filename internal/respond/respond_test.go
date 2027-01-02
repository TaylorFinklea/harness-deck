package respond

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
)

// question is a text question with this id and prompt.
func question(t testing.TB, id, prompt string) manifest.Block {
	t.Helper()
	var b manifest.Block
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"type":"ask","id":%q,"mode":"text","prompt":%q}`, id, prompt)), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// record saves an answer to a question that always has the same words.
func record(dir, project, run string, r Response) (File, error) {
	return RecordIf(dir, project, run, r, func(File) (manifest.Block, error) {
		var b manifest.Block
		err := json.Unmarshal([]byte(fmt.Sprintf(`{"type":"ask","id":%q,"mode":"text","prompt":"Same"}`, r.Block)), &b)
		return b, err
	})
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	f, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load of a missing file should not error: %v", err)
	}
	if len(f.Responses) != 0 {
		t.Errorf("expected no responses, got %d", len(f.Responses))
	}
}

func TestRecordPersistsAndMerges(t *testing.T) {
	dir := t.TempDir()

	if _, err := record(dir, "proj", "run1", Response{Block: "q1", Value: "A"}); err != nil {
		t.Fatalf("Record q1: %v", err)
	}
	if _, err := record(dir, "proj", "run1", Response{Block: "q2", Value: "yes"}); err != nil {
		t.Fatalf("Record q2: %v", err)
	}

	f, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Responses) != 2 {
		t.Fatalf("got %d responses, want 2 (the first must persist)", len(f.Responses))
	}
	if f.Responses["q1"].Value != "A" || f.Responses["q2"].Value != "yes" {
		t.Errorf("responses = %+v", f.Responses)
	}
	if f.Responses["q1"].At == "" {
		t.Error("Record should stamp a timestamp when none is given")
	}
}

func TestRecordOverwritesSameBlock(t *testing.T) {
	dir := t.TempDir()
	_, _ = record(dir, "p", "r", Response{Block: "q1", Value: "first"})
	_, _ = record(dir, "p", "r", Response{Block: "q1", Value: "second"})

	f, _ := Load(dir)
	if len(f.Responses) != 1 || f.Responses["q1"].Value != "second" {
		t.Errorf("re-answering a block should overwrite; got %+v", f.Responses)
	}
}

func TestRecordMultiValuesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	vals := []string{"fix-auth", "fix-logging"}
	_, err := record(dir, "proj", "run1", Response{
		Block:  "findings",
		Value:  "fix-auth, fix-logging",
		Values: vals,
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	f, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	r := f.Responses["findings"]
	if r.Value != "fix-auth, fix-logging" {
		t.Errorf("Value = %q, want %q", r.Value, "fix-auth, fix-logging")
	}
	if len(r.Values) != 2 || r.Values[0] != "fix-auth" || r.Values[1] != "fix-logging" {
		t.Errorf("Values = %v, want [fix-auth fix-logging]", r.Values)
	}
}

func TestRecordHistoryTwoAnswers(t *testing.T) {
	dir := t.TempDir()

	// First answer: A.
	_, err := record(dir, "p", "r", Response{Block: "q1", Value: "A", At: "2026-01-01T00:00:00Z"})
	if err != nil {
		t.Fatalf("Record A: %v", err)
	}

	// Second answer: B — should push A into Prior.
	f, err := record(dir, "p", "r", Response{Block: "q1", Value: "B", At: "2026-01-02T00:00:00Z"})
	if err != nil {
		t.Fatalf("Record B: %v", err)
	}

	got := f.Responses["q1"]
	if got.Value != "B" {
		t.Errorf("Value = %q, want B", got.Value)
	}
	if len(got.Prior) != 1 {
		t.Fatalf("len(Prior) = %d, want 1", len(got.Prior))
	}
	if got.Prior[0].Value != "A" || got.Prior[0].At != "2026-01-01T00:00:00Z" {
		t.Errorf("Prior[0] = %+v, want {Value:A At:2026-01-01T00:00:00Z}", got.Prior[0])
	}
	if f.Version != responsesVersion {
		t.Errorf("File.Version = %d, want %d", f.Version, responsesVersion)
	}
}

func TestRecordHistoryThreeAnswers(t *testing.T) {
	dir := t.TempDir()

	_, _ = record(dir, "p", "r", Response{Block: "q1", Value: "A", At: "2026-01-01T00:00:00Z"})
	_, _ = record(dir, "p", "r", Response{Block: "q1", Value: "B", At: "2026-01-02T00:00:00Z"})
	f, err := record(dir, "p", "r", Response{Block: "q1", Value: "C", At: "2026-01-03T00:00:00Z"})
	if err != nil {
		t.Fatalf("Record C: %v", err)
	}

	got := f.Responses["q1"]
	if got.Value != "C" {
		t.Errorf("Value = %q, want C", got.Value)
	}
	if len(got.Prior) != 2 {
		t.Fatalf("len(Prior) = %d, want 2 (newest-first: B, A)", len(got.Prior))
	}
	if got.Prior[0].Value != "B" {
		t.Errorf("Prior[0].Value = %q, want B (newest-first)", got.Prior[0].Value)
	}
	if got.Prior[1].Value != "A" {
		t.Errorf("Prior[1].Value = %q, want A", got.Prior[1].Value)
	}
}

func TestRecordHistoryCap(t *testing.T) {
	dir := t.TempDir()

	// Record maxPrior+2 answers — should never grow beyond maxPrior entries in Prior.
	for i := 0; i < maxPrior+2; i++ {
		_, err := record(dir, "p", "r", Response{Block: "q1", Value: fmt.Sprintf("v%d", i)})
		if err != nil {
			t.Fatalf("Record v%d: %v", i, err)
		}
	}

	f, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := f.Responses["q1"]
	if len(got.Prior) != maxPrior {
		t.Errorf("len(Prior) = %d, want %d (cap)", len(got.Prior), maxPrior)
	}
}

func TestLoadLegacyNoVersionNoHistory(t *testing.T) {
	// Simulate a legacy responses.json with no version field and no prior arrays.
	dir := t.TempDir()
	legacy := `{"run":"r","project":"p","updated":"2026-01-01T00:00:00Z","responses":{"q1":{"block":"q1","value":"old","at":"2026-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacy), 0o644); err != nil {
		t.Fatalf("write legacy file: %v", err)
	}

	f, err := Load(dir)
	if err != nil {
		t.Fatalf("Load legacy: %v", err)
	}
	if f.Responses["q1"].Value != "old" {
		t.Errorf("Value = %q, want old", f.Responses["q1"].Value)
	}
	if len(f.Responses["q1"].Prior) != 0 {
		t.Errorf("Prior should be empty on legacy file, got %v", f.Responses["q1"].Prior)
	}

	// Now record a new answer — it should build history from the legacy entry.
	f2, err := record(dir, "p", "r", Response{Block: "q1", Value: "new"})
	if err != nil {
		t.Fatalf("Record over legacy: %v", err)
	}
	if f2.Responses["q1"].Value != "new" {
		t.Errorf("Value = %q, want new", f2.Responses["q1"].Value)
	}
	if len(f2.Responses["q1"].Prior) != 1 || f2.Responses["q1"].Prior[0].Value != "old" {
		t.Errorf("Prior after legacy upgrade = %v, want [{old}]", f2.Responses["q1"].Prior)
	}
	if f2.Version != responsesVersion {
		t.Errorf("File.Version = %d after legacy upgrade, want %d", f2.Version, responsesVersion)
	}
}

func TestRecordConcurrentWritersLoseNoAnswers(t *testing.T) {
	// Two clients answering different blocks of the same run (phone +
	// desktop) must both land: Record's read-modify-write has to be
	// serialized, or the later writer resurrects the earlier writer's
	// pre-answer snapshot.
	dir := t.TempDir()
	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := record(dir, "acme", "run-1", Response{
				Block: fmt.Sprintf("ask-%02d", i),
				Value: "yes",
			})
			if err != nil {
				t.Errorf("Record ask-%02d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	f, err := Load(dir)
	if err != nil {
		t.Fatalf("Load after concurrent records: %v", err)
	}
	if len(f.Responses) != n {
		t.Errorf("answers recorded = %d, want %d (lost updates)", len(f.Responses), n)
	}
}

// The words of a question are compared as Deck shows them, and all of them count.
func TestAnswerCountsOnlyForItsWords(t *testing.T) {
	parse := func(status, blocks string) *manifest.Report {
		t.Helper()
		rep, err := manifest.Parse([]byte(`{"project":"p","id":"r","status":"` + status + `","blocks":[` + blocks + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	const shown = `{"type":"decision","id":"q","title":"Route","pills":[{"text":"needed","level":"warn"}],"prompt":"Which?",
		"a":{"tag":"A","title":"North","items":[{"kind":"pro","text":"short"},{"kind":"con","text":"steep"}]},
		"b":{"tag":"B","title":"South","items":[]}}`
	dir := t.TempDir()
	file := filepath.Join(dir, "report.json")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	waits := parse(waiting, shown)
	f, err := RecordIf(dir, "p", "r", Response{Block: "q", Value: "A"}, func(File) (manifest.Block, error) { return manifest.Question(waits, "q") })
	if err != nil {
		t.Fatal(err)
	}
	// A date says nothing once the words are kept: agents write a report for other reasons too.
	for _, when := range []time.Time{time.Now().Add(-time.Hour), time.Now().Add(time.Hour)} {
		if err := os.Chtimes(file, when, when); err != nil {
			t.Fatal(err)
		}
		if f, err = Load(dir); err != nil {
			t.Fatal(err)
		}
		check := func(name, status, blocks string, want Standing, open bool) {
			t.Helper()
			rep := parse(status, blocks)
			if _, got, found := f.For(rep, rep.Blocks[0]); !found || got != want || f.Open(rep, rep.Blocks[0]) != open {
				t.Errorf("%s in a report that is %s: %q, open %v", name, status, got, !open)
			}
		}
		check("the same words", waiting, shown, Counts, false)
		check("the same words in another layout", waiting, `{"B":{"items":[],"title":"South","tag":"B"},"a":{"title":"North","tag":"A","items":[{"text":"short","kind":"pro"},
			{"kind":"con","text":"steep"}]},"prompt":"Other","Prompt":"Which?","id":"q","pills":[{"level":"warn","text":"needed"}],"title":"Route","type":"decision","later":1}`, Counts, false)
		for from, to := range map[string]string{
			"Which?": "Which one?", "Route": "Way", "needed": "soon", `"warn"`: `"ok"`, "North": "Nord", "steep": "flat", `"con"`: `"neu"`,
			`{"kind":"pro","text":"short"},{"kind":"con","text":"steep"}`: `{"kind":"con","text":"steep"},{"kind":"pro","text":"short"}`,
			`"prompt":"Which?"`: `"prompt":"Which?","Prompt":"Delete all?"`, `"decision"`: `"approval"`,
		} {
			other := strings.Replace(shown, from, to, 1)
			if other == shown {
				t.Fatal(from)
			}
			check(from+" as "+to, waiting, other, OtherWords, true)
			for _, status := range []string{"draft", "answered", "done"} {
				check(from+" as "+to, status, other, OtherWords, false) // a finished report does not come back
			}
		}
	}
	// Nobody can say which of two questions with one id it is for, in whatever order they are.
	other := strings.Replace(shown, "Which?", "Delete all?", 1)
	for _, blocks := range []string{shown + "," + other, other + "," + shown} {
		for status, open := range map[string]bool{waiting: true, "done": false} {
			rep := parse(status, blocks)
			for _, b := range rep.Blocks {
				if _, got, _ := f.For(rep, b); got != NotKnown || f.Open(rep, b) != open {
					t.Errorf("two questions with one id in a report that is %s: %q", status, got)
				}
			}
		}
	}
	ask := func(options string) *manifest.Report {
		return parse(waiting, `{"type":"ask","id":"q","prompt":"Which?","options":[`+options+`]}`)
	}
	if f, err = RecordIf(dir, "p", "r", Response{Block: "q", Value: "A"}, func(File) (manifest.Block, error) { return ask(`"A","B"`).Blocks[0], nil }); err != nil {
		t.Fatal(err)
	}
	for options, open := range map[string]bool{`"A","B"`: false, `"B","A"`: true, `"A","B","C"`: true, `"A"`: true} {
		if rep := ask(options); f.Open(rep, rep.Blocks[0]) != open {
			t.Errorf("options %s: open is %v", options, !open)
		}
	}
}

// An answer from before Deck kept the words asks once more only if its report still waits and
// was written since.
func TestAnswerWithoutItsWords(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	old := `{"version":1,"run":"r","project":"p","updated":"` + at.Format(time.RFC3339) + `","responses":{"q":{"block":"q","value":"yes","at":"` + at.Format(time.RFC3339) + `"}}}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "report.json")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := question(t, "q", "Ship it?")
	for _, c := range []struct {
		written time.Duration
		status  string
		want    Standing
	}{
		{-time.Minute, waiting, Counts}, {-100 * time.Millisecond, waiting, Counts}, {time.Second, waiting, NotKnown},
		{0, waiting, NotKnown}, {900 * time.Millisecond, waiting, NotKnown}, // within one second nobody can tell
		{time.Second, "done", Counts}, {time.Second, "answered", Counts}, {time.Second, "draft", Counts},
	} {
		if err := os.Chtimes(file, at.Add(c.written), at.Add(c.written)); err != nil {
			t.Fatal(err)
		}
		f, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		rep := &manifest.Report{Status: c.status, Blocks: []manifest.Block{b}}
		if _, got, _ := f.For(rep, b); got != c.want || f.Open(rep, b) != (c.want == NotKnown) {
			t.Errorf("written %v after the answer, %s: %q", c.written, c.status, got)
		}
	}
	// Asked once more, it is settled for these words, whatever the date.
	if _, err := RecordIf(dir, "p", "r", Response{Block: "q", Value: "no"}, func(File) (manifest.Block, error) { return b, nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, time.Now().Add(time.Hour), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f, err := Load(dir)
	if rep := (&manifest.Report{Status: waiting, Blocks: []manifest.Block{b}}); err != nil || f.Open(rep, b) || f.Responses["q"].Prior[0].Asked != nil {
		t.Errorf("%v %+v", err, f)
	}
}

func TestRecordNeedsTheQuestion(t *testing.T) {
	dir := t.TempDir()
	stale := errors.New("stale")
	for name, check := range map[string]func(File) (manifest.Block, error){
		"refused":          func(File) (manifest.Block, error) { return question(t, "q", "Ship it?"), stale },
		"no question":      func(File) (manifest.Block, error) { return manifest.Block{}, nil },
		"another question": func(File) (manifest.Block, error) { return question(t, "other", "Ship it?"), nil },
	} {
		if _, err := RecordIf(dir, "p", "r", Response{Block: "q", Value: "yes"}, check); err == nil || (name == "refused") != errors.Is(err, stale) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
			t.Fatalf("%s: saved an answer", name)
		}
	}
}

// A long question that is answered again and again does not fill the file with its copies. The
// current answer, and all the earlier answers themselves, stay.
func TestEarlierWordsMakeRoom(t *testing.T) {
	dir := t.TempDir()
	prompt := strings.Repeat("long ", 52<<10/5)
	var f File
	for i := range maxPrior + 1 {
		var err error
		if f, err = RecordIf(dir, "p", "r", Response{Block: "q", Value: fmt.Sprint(i), At: fmt.Sprintf("2026-01-%02dT00:00:00Z", i/5+1)}, func(File) (manifest.Block, error) {
			return question(t, "q", fmt.Sprintf("%s%d", prompt, i)), nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || info.Size() > maxPriorWords+1 {
		t.Fatalf("%v: %d bytes", err, info.Size())
	}
	got := f.Responses["q"]
	if b, ok := got.Question(); !ok || !strings.HasSuffix(manifest.BlockPrompt(b), fmt.Sprint(maxPrior)) || len(got.Prior) != maxPrior {
		t.Fatalf("lost the current words or an earlier answer: %d", len(got.Prior))
	}
	kept := 0
	for i, was := range got.Prior {
		if was.Value != fmt.Sprint(maxPrior-1-i) {
			t.Errorf("earlier answer %d is %q", i, was.Value)
		}
		if was.Asked != nil {
			if kept != i {
				t.Errorf("answer %d kept its words and a newer one did not", i)
			}
			kept++
		}
	}
	if kept == 0 || kept > 3 {
		t.Errorf("%d earlier answers kept their words", kept)
	}
	// A question above the limit by itself is still kept with the current answer.
	if f, err = RecordIf(dir, "p", "r", Response{Block: "q", Value: "last"}, func(File) (manifest.Block, error) {
		return question(t, "q", strings.Repeat("x", 2*maxPriorWords)), nil
	}); err != nil || len(f.Responses["q"].Asked) < 2*maxPriorWords || f.Responses["q"].Prior[0].Asked != nil {
		t.Errorf("%v", err)
	}
}

// To put a report away does not make an answer count for words that it may not have been given to.
func TestArchivingEndsNoDoubt(t *testing.T) {
	rep, err := manifest.Parse([]byte(`{"schema":"harness-deck/report@1","id":"r","status":"awaiting-review","blocks":[{"type":"approval","id":"ok","prompt":"Ship it?"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	f := File{Written: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), Responses: map[string]Response{"ok": {Block: "ok", Value: "approved", At: "2027-01-01T11:00:00Z"}}}
	for _, archived := range []bool{false, true} {
		rep.Archived = archived
		if _, got, _ := f.For(rep, rep.Blocks[0]); got != NotKnown {
			t.Errorf("archived %v: %s", archived, got)
		}
	}
}

// Answers stand beside another report once its folder is copied, or once an agent puts a new
// report in the place of the old one. They must not count there, and they must not be lost.
func TestAnswersToAnotherReportDoNotCount(t *testing.T) {
	dir := t.TempDir()
	b := question(t, "ship", "Ship it?")
	record := func(run, value string) (File, error) {
		return RecordIf(dir, "p", run, Response{Block: "ship", Value: value}, func(f File) (manifest.Block, error) {
			if _, there := f.Responses["ship"]; there {
				t.Error("the check saw the other answer")
			}
			return b, nil
		})
	}
	if _, err := record("one", "yes"); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFor(dir, "p", "two")
	if err != nil || !f.Other || len(f.Responses) != 0 {
		t.Fatalf("%+v %v", f, err)
	}
	if f, err = LoadFor(dir, "p", "one"); err != nil || f.Other || f.Responses["ship"].Value != "yes" {
		t.Fatalf("its own: %+v %v", f, err)
	}
	if f, err = record("two", "no"); err != nil || f.Run != "two" || len(f.Responses["ship"].Prior) != 0 {
		t.Fatalf("%+v %v", f, err)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, FileName+".other-*"))
	if len(kept) != 1 {
		t.Fatalf("kept %v", kept)
	}
	if data, err := os.ReadFile(kept[0]); err != nil || !strings.Contains(string(data), `"run": "one"`) {
		t.Errorf("%s %v", data, err)
	}
}

func TestALinkedAnswersFileIsRefused(t *testing.T) {
	dir, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "theirs.json")
	theirs := `{"version":1,"run":"r","project":"p","responses":{"ship":{"block":"ship","value":"yes","at":"2026-01-01T00:00:00Z"}}}`
	if err := errors.Join(os.WriteFile(elsewhere, []byte(theirs), 0o600), os.Symlink(elsewhere, filepath.Join(dir, FileName))); err != nil {
		t.Fatal(err)
	}
	if f, err := Load(dir); err == nil || len(f.Responses) != 0 {
		t.Errorf("read through the link: %+v", f)
	}
	if _, err := RecordIf(dir, "p", "r", Response{Block: "ship", Value: "no"}, func(File) (manifest.Block, error) { return question(t, "ship", "Ship it?"), nil }); err == nil {
		t.Error("recorded")
	}
	if data, _ := os.ReadFile(elsewhere); string(data) != theirs {
		t.Error("the other file changed")
	}
}

// The file repeats the words of the report, so nobody may read it who cannot read that.
func TestAnswersAreNoMorePublicThanTheirReport(t *testing.T) {
	for _, c := range []struct{ report, answers, want os.FileMode }{{0o644, 0, 0o644}, {0o600, 0, 0o600}, {0o600, 0o644, 0o600}, {0o644, 0o600, 0o600}, {0o640, 0, 0o640}, {0o444, 0, 0o644&0o444 | 0o600}} {
		dir := t.TempDir()
		for name, mode := range map[string]os.FileMode{"report.json": c.report, FileName: c.answers} {
			if mode != 0 {
				path := filepath.Join(dir, name)
				if err := errors.Join(os.WriteFile(path, []byte("{}"), 0o600), os.Chmod(path, mode)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := RecordIf(dir, "p", "r", Response{Block: "q", Value: "yes"}, func(File) (manifest.Block, error) { return question(t, "q", "Ship it?"), nil }); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(dir, FileName))
		if err != nil || info.Mode().Perm() != c.want {
			t.Errorf("report %o, answers %o: now %o, want %o", c.report, c.answers, info.Mode().Perm(), c.want)
		}
	}
}

// What cannot be told apart from a stale or foreign approval does not count as one.
func TestDoubtfulAnswersDoNotCount(t *testing.T) {
	b := question(t, "ship", "Ship it?")
	rep := &manifest.Report{Status: waiting, Blocks: []manifest.Block{b}}
	good := `{"version":1,"run":"r","project":"p","responses":{"ship":{"block":"ship","value":"yes","at":"2026-01-02T10:00:00.2Z"}}}`
	for name, c := range map[string]struct {
		file, written string
		counts        bool
	}{
		"good":             {good, "2026-01-02T09:59:59.9Z", true},
		"fractions":        {good, "2026-01-02T10:00:00.9Z", false},
		"another question": {strings.Replace(good, `"block":"ship"`, `"block":"sink"`, 1), "2026-01-01T00:00:00Z", false},
		"no question":      {strings.Replace(good, `"block":"ship",`, "", 1), "2026-01-01T00:00:00Z", false},
		"words unread":     {strings.Replace(good, `"value":`, `"asked":{"prompt":"Ship it?"},"value":`, 1), "2026-01-01T00:00:00Z", false},
		"no name":          {strings.Replace(good, `"run":"r","project":"p",`, "", 1), "2026-01-01T00:00:00Z", false},
		"half a name":      {strings.Replace(good, `"run":"r",`, "", 1), "2026-01-01T00:00:00Z", false},
		"damaged":          {strings.Replace(good, `"version":1,`, "", 1)[:len(good)-13] + `,"version":"x"}`, "2026-01-01T00:00:00Z", false},
	} {
		dir := t.TempDir()
		at, err := time.Parse(time.RFC3339, c.written)
		if err != nil {
			t.Fatal(err)
		}
		report := filepath.Join(dir, "report.json")
		if err := errors.Join(os.WriteFile(filepath.Join(dir, FileName), []byte(c.file), 0o600), os.WriteFile(report, []byte("{}"), 0o600), os.Chtimes(report, at, at)); err != nil {
			t.Fatal(err)
		}
		f, err := LoadFor(dir, "p", "r")
		if (err != nil) != (name == "damaged") {
			t.Errorf("%s: %v", name, err)
		}
		if _, standing, _ := f.For(rep, b); (standing == Counts) != c.counts || f.Open(rep, b) == c.counts {
			t.Errorf("%s: %q, open %v, %+v", name, standing, f.Open(rep, b), f)
		}
	}
}
