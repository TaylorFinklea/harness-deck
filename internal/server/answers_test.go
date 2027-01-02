package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

// recordAnswer saves an answer to what the report in dir asks now.
func recordAnswer(dir, project, run string, r respond.Response) (respond.File, error) {
	return respond.RecordIf(dir, project, run, r, func(respond.File) (manifest.Block, error) {
		data, err := os.ReadFile(filepath.Join(dir, "report.json"))
		if err != nil {
			return manifest.Block{}, err
		}
		rep, err := manifest.Parse(data)
		if err != nil {
			return manifest.Block{}, err
		}
		return manifest.Question(rep, r.Block)
	})
}

// pageAsked is what an open report page sends with an answer to this question.
func pageAsked(t *testing.T, h http.Handler, page, block string) string {
	t.Helper()
	code, body := get(t, h, page)
	m := regexp.MustCompile(`data-block-id="` + regexp.QuoteMeta(block) + `" data-asked="([0-9a-f]{64})"`).FindStringSubmatch(body)
	if code != http.StatusOK || m == nil {
		t.Fatalf("GET %s: %d, and it does not name the question %q", page, code, block)
	}
	return m[1]
}

const (
	deckRun  = "/r/org%2Fp%20&%20q/run%20%231"
	peerPath = "/api/v1/reports/org%2Fp%20&%20q/run%20%231"
)

// Every place that reads an answer has to say the same about it. An agent that rewords a
// question which was answered must not find it still approved anywhere.
func TestAnswerToOtherWordsIsOpenEverywhere(t *testing.T) {
	s, dir, _ := peerFixture(t)
	peer, _ := nativeFixture(t, s)
	h := s.Handler()
	enroll(t, peer, randomID())
	fired := 0
	s.testNotifyFn = func() { fired++ }
	sample := strings.Replace(peerSample, `"Approve it?"`, `"Ship 1.4 to the two testers?"`, 1)
	reworded := strings.Replace(sample, "1.4 to the two testers", "1.4 to everyone", 1)
	file := filepath.Join(dir, "report.json")
	long := time.Now().Add(-time.Hour)
	ws := watchState{}
	write := func(body string) {
		t.Helper()
		writePrivate(t, file, []byte(body))
		long = long.Add(time.Second) // older than the answer, as a file that was restored can be
		if err := os.Chtimes(file, long, long); err != nil {
			t.Fatal(err)
		}
		ws = s.tick(ws)
	}
	writePrivate(t, file, []byte(sample))
	ws = s.initWatchState()

	type seen struct {
		Controls, Banner, Earlier, Peer, Ref bool
		Open, History                        int
		Standing                             respond.Standing
		Said, Was                            bool // the phone's text has the answer, and what it was given to
	}
	look := func() (got seen) {
		t.Helper()
		_, page := get(t, h, deckRun)
		got.Controls = strings.Contains(page, `data-block="ok"`)
		got.Banner = strings.Contains(page, `<span class="kind approval">`)
		got.Earlier = strings.Contains(page, "earlier answer: <b>approved</b>")
		_, body := get(t, h, "/api/reports")
		var list struct {
			Reports []struct {
				OpenAsks int `json:"open_asks"`
			} `json:"reports"`
		}
		if err := json.Unmarshal([]byte(body), &list); err != nil || len(list.Reports) != 1 {
			t.Fatalf("%v: %s", err, body)
		}
		got.Open = list.Reports[0].OpenAsks
		_, body = get(t, h, "/api/projects")
		if strings.Contains(body, `"asked"`) || strings.Contains(body, "the two testers") {
			t.Errorf("Projects got the words of a question: %s", body)
		}
		var projects struct {
			Projects []struct {
				History []struct {
					OpenAsks  int `json:"open_asks"`
					Responses []struct {
						Block    string           `json:"block"`
						Standing respond.Standing `json:"standing"`
					} `json:"responses"`
				} `json:"history"`
			} `json:"projects"`
		}
		if err := json.Unmarshal([]byte(body), &projects); err != nil || len(projects.Projects) != 1 {
			t.Fatalf("%v: %s", err, body)
		}
		run := projects.Projects[0].History[0]
		got.History = run.OpenAsks
		for _, r := range run.Responses {
			got.Standing = r.Standing
		}
		_, body = peerDetail(t, peer, peerPath)
		var detail struct {
			Text      string         `json:"text"`
			Questions []peerQuestion `json:"questions"`
		}
		if err := json.Unmarshal([]byte(body), &detail); err != nil {
			t.Fatal(err)
		}
		for _, q := range detail.Questions {
			got.Peer = got.Peer || q.ID == "ok"
		}
		got.Said = strings.Contains(detail.Text, "nswer — approved") || strings.Contains(detail.Text, "nswered — approved")
		got.Was = strings.Contains(detail.Text, "It was given to other words:\nShip 1.4 to the two testers?\nApprove or request changes")
		_, refs := inboxRefs(t, peer)
		for _, r := range refs {
			got.Ref = got.Ref || r.Block == "ok"
		}
		return got
	}
	expect := func(name string, want seen) {
		t.Helper()
		if got := look(); got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	nobody := seen{Controls: true, Banner: true, Peer: true, Ref: true, Open: 6, History: 6}
	settled := seen{Open: 5, History: 5, Said: true}
	again := seen{Controls: true, Banner: true, Earlier: true, Peer: true, Ref: true, Open: 6, History: 6, Standing: respond.OtherWords, Said: true, Was: true}

	expect("nobody answered", nobody)
	if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved"}); err != nil {
		t.Fatal(err)
	}
	ws = s.tick(ws)
	expect("answered", settled)
	if fired != 0 || len(s.native.queue) != 0 {
		t.Fatalf("an answer is not a question: %d, %d", fired, len(s.native.queue))
	}
	write(reworded)
	expect("reworded", again)
	if fired != 1 || len(s.native.queue) != 1 {
		t.Errorf("asked again: %d by web push, %d to the phone, want one each", fired, len(s.native.queue))
	}
	write(sample)
	expect("put back", settled)
	// A finished report does not come back. It still says that the answer was to other words.
	write(strings.Replace(reworded, "awaiting-review", "done", 1))
	expect("finished and reworded", seen{Open: 5, History: 5, Said: true, Was: true, Standing: respond.OtherWords})
}

// The page names the question as it was shown. An answer to words that changed since is not
// saved, and another question on the same page is not affected.
func TestRespondRefusesAQuestionThatChanged(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h := s.Handler()
	file, saved := filepath.Join(dir, "report.json"), filepath.Join(dir, respond.FileName)
	approve := func(asked string) (int, string) {
		t.Helper()
		return postJSON(t, h, deckRun+"/respond", fmt.Sprintf(`{"block":"ok","value":"approved","note":"fine","asked":%q}`, asked))
	}
	shown, other := pageAsked(t, h, deckRun, "ok"), pageAsked(t, h, deckRun, "yn")
	for name, body := range map[string]string{
		"reworded":          strings.Replace(peerSample, "Approve it?", "Delete it?", 1),
		"titled":            strings.Replace(peerSample, `"id":"ok",`, `"id":"ok","title":"Delete",`, 1),
		"spelled twice":     strings.Replace(peerSample, `"prompt":"Approve it?"`, `"prompt":"Approve it?","Prompt":"Delete it?"`, 1),
		"gone":              strings.Replace(peerSample, `"id":"ok"`, `"id":"ok2"`, 1),
		"not a question":    strings.Replace(peerSample, `{"type":"approval","id":"ok","prompt":"Approve it?"}`, `{"type":"prose","markdown":"ok"}`, 1),
		"another kind":      strings.Replace(peerSample, `{"type":"approval"`, `{"type":"ask"`, 1),
		"asked in two ways": strings.Replace(peerSample, `"id":"yn"`, `"id":"ok"`, 1),
	} {
		writePrivate(t, file, []byte(body))
		code, why := approve(shown)
		want := "Copy what you typed, then reload."
		if name == "asked in two ways" {
			want = "Ask the agent to fix the report."
		}
		if code != http.StatusConflict || !strings.Contains(why, want) {
			t.Errorf("%s: %d %s", name, code, why)
		}
	}
	writePrivate(t, file, []byte(peerSample))
	for name, asked := range map[string]string{"a page from before the upgrade": "", "another question": other} {
		if code, why := approve(asked); code != http.StatusConflict {
			t.Errorf("%s: %d %s", name, code, why)
		}
	}
	if _, err := os.Stat(saved); err == nil {
		t.Fatal("a refused answer was saved")
	}
	// The report changed beside the question, and another question did.
	writePrivate(t, file, []byte(strings.NewReplacer("Read this first.", "Read this.", "Ready?", "Ready now?", "private-telemetry", "x").Replace(peerSample)))
	if code, why := approve(shown); code != http.StatusOK {
		t.Errorf("only another question changed: %d %s", code, why)
	}
	f, err := respond.Load(dir)
	if b, ok := f.Responses["ok"].Question(); err != nil || !ok || manifest.Asked(b) != shown || len(f.Responses) != 1 {
		t.Errorf("%v: it has to keep the words that the page showed: %+v", err, f)
	}
}

// The peer API has its own proof. Its requests stay as they are, because hosts refuse unknown
// fields, and the words are saved all the same.
func TestPeerAnswerKeepsItsWords(t *testing.T) {
	s, dir, path := peerFixture(t)
	h := s.peerAPI("host-a", "Kitchen")
	v, _ := peerDetail(t, h, path)
	peerPost(t, h, path, peerBody(v, "a", `"block":"ok","value":"approved","asked":"`+pageAsked(t, s.Handler(), deckRun, "ok")+`"`), 400)
	peerPost(t, h, path, peerBody(v, "b", `"block":"ok","value":"approved"`), 200)
	f, err := respond.Load(dir)
	if b, ok := f.Responses["ok"].Question(); err != nil || !ok || manifest.BlockPrompt(b) != "Approve it?" {
		t.Fatalf("%v %+v", err, f)
	}
	// It is settled for these words, and asked again for others.
	v, _ = peerDetail(t, h, path)
	peerPost(t, h, path, peerBody(v, "c", `"block":"ok","value":"changes-requested"`), 409)
	writePrivate(t, filepath.Join(dir, "report.json"), []byte(strings.Replace(peerSample, "Approve it?", "Delete it?", 1)))
	peerPost(t, h, path, peerBody(v, "d", `"block":"ok","value":"approved"`), 409)
	v, _ = peerDetail(t, h, path)
	peerPost(t, h, path, peerBody(v, "e", `"block":"ok","value":"changes-requested"`), 200)
	if f, err = respond.Load(dir); err != nil || f.Responses["ok"].Value != "changes-requested" || len(f.Responses["ok"].Prior) != 1 || f.Responses["ok"].Prior[0].Asked == nil {
		t.Fatalf("%v %+v", err, f)
	}
}

// Each wording of a question is announced at most once while Deck runs. An agent that goes back
// and forth, or publishes the same again, does not keep notifying.
func TestEachWordingIsAnnouncedOnce(t *testing.T) {
	s, dir, _ := peerFixture(t)
	peer, _ := nativeFixture(t, s)
	enroll(t, peer, randomID())
	web := 0
	s.testNotifyFn = func() { web++ }
	file := filepath.Join(dir, "report.json")
	at := time.Now().Add(-time.Hour)
	var ws watchState
	step := func(name string, body string, wantWeb, wantPhone int) {
		t.Helper()
		if body != "" {
			writePrivate(t, file, []byte(body))
			at = at.Add(time.Second)
			if err := os.Chtimes(file, at, at); err != nil {
				t.Fatal(err)
			}
		}
		web = 0
		ws = s.tick(ws)
		phone := len(s.native.queue)
		for range phone {
			<-s.native.queue
		}
		if web != wantWeb || phone != wantPhone {
			t.Errorf("%s: %d by web push and %d to the phone, want %d and %d", name, web, phone, wantWeb, wantPhone)
		}
	}
	answered := time.Now()
	answer := func(value string) {
		t.Helper()
		answered = answered.Add(time.Second)
		if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: value, At: answered.UTC().Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	words := func(s string) string { return strings.Replace(peerSample, "Approve it?", s, 1) }
	writePrivate(t, file, []byte("{}"))
	s.store.Scan(nil)
	ws = s.initWatchState()
	step("new", words("A"), 6, 2)
	step("open and reworded", words("A2"), 0, 0) // as before: it is open already
	step("open and put back", words("A"), 0, 0)
	answer("approved")
	step("answered", "", 0, 0)
	step("reworded", words("B"), 1, 1)
	step("published again", words("B"), 0, 0)
	step("put back", words("A"), 0, 0)
	step("reworded as before", words("B"), 0, 0)
	step("other new words", words("C"), 1, 1)
	step("another question is new", strings.Replace(words("C"), `"id":"yn"`, `"id":"yn2"`, 1), 1, 0)
	// The answers cannot be read for a moment.
	saved, err := os.ReadFile(filepath.Join(dir, respond.FileName))
	if err != nil {
		t.Fatal(err)
	}
	waiting := maps.Clone(s.native.latest)
	writePrivate(t, filepath.Join(dir, respond.FileName), []byte("broken"))
	step("unreadable", "", 0, 0)
	if len(waiting) == 0 || !maps.Equal(s.native.latest, waiting) {
		t.Errorf("what waits for the phone is lost: %v, was %v", s.native.latest, waiting)
	}
	writePrivate(t, filepath.Join(dir, respond.FileName), saved)
	step("readable", "", 0, 0)
	// An answer and new words between two looks.
	answer("changes-requested")
	step("answered and reworded", words("D"), 2, 1) // and yn is back
	answer("approved")
	step("an earlier wording, after an answer to others", words("B"), 1, 1)
	step("put back once more", words("D"), 0, 0)
	step("and again", words("B"), 0, 0)
	// Other words were asked and answered between two looks, and these are back.
	if err := os.WriteFile(file, []byte(words("C")), 0o600); err != nil {
		t.Fatal(err)
	}
	answer("approved")
	step("back after an answer that nobody saw", words("B"), 1, 1)
	// A restart knows what is open, and nothing else.
	ws = s.initWatchState()
	step("restarted", "", 0, 0)
	step("put back after a restart", words("C"), 0, 0)
	step("reworded after a restart", words("B"), 0, 0)
	step("new after a restart", words("E"), 1, 1)
}

// If the answers cannot be read, nobody knows what is open, so nothing is announced.
func TestUnreadableAnswersAnnounceNothing(t *testing.T) {
	s, dir, _ := peerFixture(t)
	fired := 0
	s.testNotifyFn = func() { fired++ }
	for _, id := range []string{"ok", "plan", "yn", "say", "many", "pick"} {
		value := map[string]string{"plan": "a", "yn": "yes", "say": "x", "many": "one", "pick": "one"}[id]
		if value == "" {
			value = "approved"
		}
		if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: id, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	ws := s.tick(s.initWatchState())
	path := filepath.Join(dir, respond.FileName)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		writePrivate(t, path, []byte("broken"))
		for range askRetainTicks + 1 {
			ws = s.tick(ws)
		}
		writePrivate(t, path, saved)
		ws = s.tick(ws)
	}
	if fired != 0 {
		t.Errorf("%d notifications for a report that is answered", fired)
	}
	writePrivate(t, filepath.Join(dir, "report.json"), []byte(strings.Replace(peerSample, "Approve it?", "Delete it?", 1)))
	if ws = s.tick(ws); fired != 1 {
		t.Errorf("%d notifications for one question that is asked again", fired)
	}
	// What is asked meanwhile is announced once the answers can be read.
	fired = 0
	writePrivate(t, path, []byte("broken"))
	writePrivate(t, filepath.Join(dir, "report.json"), []byte(strings.Replace(strings.Replace(peerSample, "Approve it?", "Delete it?", 1), `"id":"yn"`, `"id":"new"`, 1)))
	if ws = s.tick(ws); fired != 0 {
		t.Errorf("%d notifications while the answers cannot be read", fired)
	}
	writePrivate(t, path, saved)
	for range 3 {
		ws = s.tick(ws)
	}
	if fired != 1 {
		t.Errorf("%d notifications for a question that came while the answers could not be read", fired)
	}
}

// Nor does a finished report whose other questions were never answered.
func TestUnreadableAnswersOfAFinishedReportAnnounceNothing(t *testing.T) {
	s, dir, _ := peerFixture(t)
	fired := 0
	s.testNotifyFn = func() { fired++ }
	writePrivate(t, filepath.Join(dir, "report.json"), []byte(strings.Replace(peerSample, "awaiting-review", "done", 1)))
	if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved"}); err != nil {
		t.Fatal(err)
	}
	ws := s.tick(s.initWatchState())
	path := filepath.Join(dir, respond.FileName)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writePrivate(t, path, []byte("broken"))
	for range askRetainTicks + 1 {
		ws = s.tick(ws)
	}
	writePrivate(t, path, saved)
	ws = s.tick(ws)
	if s.tick(ws); fired != 0 {
		t.Errorf("%d notifications for a finished report", fired)
	}
}

// The questions of a draft are news once it is published, also if its answers could not be read.
func TestDraftWithUnreadableAnswersIsAnnouncedOnceItAsks(t *testing.T) {
	s, dir, _ := peerFixture(t)
	fired := 0
	s.testNotifyFn = func() { fired++ }
	report, path := filepath.Join(dir, "report.json"), filepath.Join(dir, respond.FileName)
	writePrivate(t, report, []byte(strings.Replace(peerSample, "awaiting-review", "draft", 1)))
	writePrivate(t, path, []byte("broken"))
	ws := s.tick(s.initWatchState())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writePrivate(t, report, []byte(peerSample))
	ws = s.tick(ws)
	if s.tick(ws); fired == 0 {
		t.Error("nothing was announced")
	}
}

// A start of Deck while the answers cannot be read does not announce what was open already,
// neither to a browser nor to the phone. New words, or a question that is new, still are.
func TestStartWithUnreadableAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		report string
		want   int
	}{
		"as it was":           {strings.Replace(peerSample, "Approve it?", "Delete it?", 1), 0},
		"with new words":      {strings.Replace(peerSample, "Approve it?", "Burn it?", 1), 1},
		"with a new question": {strings.NewReplacer("Approve it?", "Delete it?", `"id":"plan"`, `"id":"plan2"`).Replace(peerSample), 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir, _ := peerFixture(t)
			h, _ := nativeFixture(t, s)
			enroll(t, h, randomID())
			fired := 0
			s.testNotifyFn = func() { fired++ }
			if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved"}); err != nil {
				t.Fatal(err)
			}
			file, path := filepath.Join(dir, "report.json"), filepath.Join(dir, respond.FileName)
			writePrivate(t, file, []byte(strings.Replace(peerSample, "Approve it?", "Delete it?", 1)))
			saved, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writePrivate(t, path, []byte("broken"))
			s.store.Scan(nil)
			ws := s.initWatchState()
			writePrivate(t, file, []byte(tc.report))
			ws = s.tick(ws)
			writePrivate(t, path, saved)
			for range 3 {
				ws = s.tick(ws)
			}
			if fired != tc.want || len(s.native.queue) != tc.want {
				t.Errorf("%d in the browser and %d on the phone, want %d", fired, len(s.native.queue), tc.want)
			}
		})
	}
}

// What can be made out of a damaged answers file says nothing about what was open.
func TestStartWithDamagedAnswers(t *testing.T) {
	s, dir, _ := peerFixture(t)
	fired := 0
	s.testNotifyFn = func() { fired++ }
	path := filepath.Join(dir, respond.FileName)
	for id, value := range map[string]string{"ok": "approved", "plan": "a", "yn": "yes", "say": "x", "many": "one", "pick": "one"} {
		if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: id, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writePrivate(t, path, []byte(strings.Replace(string(saved), `"version": 1`, `"version": "x"`, 1)))
	s.store.Scan(nil)
	ws := s.initWatchState()
	writePrivate(t, path, []byte(`{"responses":{}}`))
	for range 3 {
		ws = s.tick(ws)
	}
	if fired != 0 {
		t.Errorf("%d notifications for what was open at the start", fired)
	}
}

// Everything that an answer stands for is in the phone's text, also what the page shows beside
// the title.
func TestPeerTextHasThePills(t *testing.T) {
	s, dir, path := peerFixture(t)
	h := s.peerAPI("host-a", "Kitchen")
	file := filepath.Join(dir, "report.json")
	for _, pill := range []string{"two testers only", "all customers"} {
		writePrivate(t, file, []byte(strings.Replace(peerSample, `"id":"ok",`, `"id":"ok","pills":[{"text":"`+pill+`"}],`, 1)))
		v, body := peerDetail(t, h, path)
		if !strings.Contains(body, `\n`+pill+`\nApprove it?`) {
			t.Errorf("%q is not shown: %s", pill, body)
		}
		peerPost(t, h, path, peerBody(v, "a", `"block":"ok","value":"approved"`), 200)
	}
}

// An answer to a shared id is never shown as one to either question, nor taken from the phone.
func TestAnAnswerForTwoQuestions(t *testing.T) {
	s, dir, path := peerFixture(t)
	file := filepath.Join(dir, "report.json")
	if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved"}); err != nil {
		t.Fatal(err)
	}
	both := strings.Replace(peerSample, `{"type":"ask","id":"yn"`, `{"type":"approval","id":"ok","prompt":"Delete it?"},{"type":"ask","id":"yn"`, 1)
	if both == peerSample {
		t.Fatal("nothing was changed")
	}
	writePrivate(t, file, []byte(both))
	v, body := peerDetail(t, s.peerAPI("host-a", "Kitchen"), path)
	if strings.Contains(body, `{"id":"ok"`) || strings.Count(body, "Two questions share its id") != 2 {
		t.Error(body)
	}
	peerPost(t, s.peerAPI("host-a", "Kitchen"), path, peerBody(v, "a", `"block":"ok","value":"approved"`), 409)
	writePrivate(t, file, []byte(strings.Replace(both, `"awaiting-review"`, `"done"`, 1)))
	if _, body := peerDetail(t, s.peerAPI("host-a", "Kitchen"), path); strings.Contains(body, "Answered — approved") || strings.Count(body, "Two questions share its id") != 2 {
		t.Error("the phone shows the answer as one to both", body)
	}
	if _, page := get(t, s.Handler(), deckRun); strings.Count(page, "two questions share its id") != 2 {
		t.Error("a finished report shows the answer as one to both")
	}
}

// An answer that an older Deck saved, or saved again without the words, asks once more if the
// waiting report was written since, and says why.
func TestAnswerWithoutWordsSaysSo(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h := s.Handler()
	if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved"}); err != nil {
		t.Fatal(err)
	}
	f, err := respond.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := maps.Clone(f.Responses)
	r := old["ok"]
	r.Asked = nil
	old["ok"] = r
	data, _ := json.Marshal(map[string]any{"version": 1, "run": f.Run, "project": f.Project, "responses": old})
	writePrivate(t, filepath.Join(dir, respond.FileName), data)
	file := filepath.Join(dir, "report.json")
	look := func(written time.Time) string {
		t.Helper()
		if err := os.Chtimes(file, written, written); err != nil {
			t.Fatal(err)
		}
		_, page := get(t, h, deckRun)
		return page
	}
	if page := look(time.Now().Add(-time.Hour)); strings.Contains(page, `data-block="ok"`) || !strings.Contains(page, "▸ <b>approved</b>") {
		t.Error("nothing changed since, so the answer stays")
	}
	if page := look(time.Now().Add(time.Hour)); !strings.Contains(page, `data-block="ok"`) || !strings.Contains(page, "Deck does not know what this was given to") {
		t.Error("it may be for other words, so the page has to ask once more and say why")
	}
	s.store.Scan(nil)
	if e := s.store.Entries(); e[0].OpenAsks != 6 || e[0].Standing["ok"] != respond.NotKnown {
		t.Errorf("%+v", e)
	}
	code, why := postJSON(t, h, deckRun+"/respond", fmt.Sprintf(`{"block":"ok","value":"approved","asked":%q}`, pageAsked(t, h, deckRun, "ok")))
	if code != http.StatusOK {
		t.Fatal(code, why)
	}
	if page := look(time.Now().Add(2 * time.Hour)); strings.Contains(page, `data-block="ok"`) {
		t.Error("asked once more, it is settled")
	}
}

// What a question said before is the agent's own text, in a page that has the owner's trust.
func TestEarlierWordsAreText(t *testing.T) {
	s, dir, _ := peerFixture(t)
	file := filepath.Join(dir, "report.json")
	writePrivate(t, file, []byte(strings.Replace(peerSample, "Approve it?", `<script>alert(1)</script> & **bold**`, 1)))
	if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved", Note: "<b>n</b>"}); err != nil {
		t.Fatal(err)
	}
	writePrivate(t, file, []byte(peerSample))
	_, page := get(t, s.Handler(), deckRun)
	if strings.Contains(page, "<script>alert") || strings.Contains(page, "<b>n</b>") || !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt; &amp; **bold**") {
		t.Error("the page has to show the earlier words as plain text")
	}
	if got, err := url.PathUnescape(deckRun); err != nil || got != "/r/org/p & q/run #1" {
		t.Fatal(got, err)
	}
}

// A page can still be open when an agent puts another report in the place of the one it shows.
// Its answer must not go there, nor push aside what was answered there.
func TestAPageOfAReplacedReportCannotAnswerTheNewOne(t *testing.T) {
	s := newAlertsServer(t)
	dir := filepath.Join(s.cfg.CentralDir, "fixture")
	report := func(run string) *manifest.Report {
		body := `{"schema":"harness-deck/report@1","id":"` + run + `","project":"garden","harness":"codex","title":"t","status":"awaiting-review","created":"2026-05-18T18:39:50Z","blocks":[{"type":"approval","id":"ok","prompt":"Ship it?"}]}`
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "report.json"), []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
		rep, err := manifest.Parse([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	rep := report("one")
	s.store.Scan(nil)
	report("two") // not scanned yet
	if _, err := recordAnswer(dir, "garden", "two", respond.Response{Block: "ok", Value: "approved"}); err != nil {
		t.Fatal(err)
	}
	body := `{"block":"ok","value":"changes-requested","asked":"` + manifest.Asked(rep.Blocks[0]) + `"}`
	if code, out := postJSON(t, s.Handler(), "/r/garden/one/respond", body); code != 409 {
		t.Errorf("%d %s", code, out)
	}
	if f, err := respond.LoadFor(dir, "garden", "two"); err != nil || f.Other || f.Responses["ok"].Value != "approved" {
		t.Errorf("%+v %v", f, err)
	}
}
