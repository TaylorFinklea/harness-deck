package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

const peerSample = `{
	"schema":"harness-deck/report@1","project":"org/p & q","id":"run #1",
	"title":"Release","harness":"test","created":"2026-01-02T00:00:00Z",
	"status":"awaiting-review","verdict":"Review needed",
	"live":{"step":"private-telemetry"},
	"blocks":[
		{"type":"prose","markdown":"Read this first."},
		{"type":"html","html":"private-markup"},
		{"type":"ask","id":"pick","prompt":"Pick","options":["one","two"]},
		{"type":"ask","id":"many","prompt":"Select","mode":"multi","options":["one","two"]},
		{"type":"ask","id":"say","prompt":"Explain"},
		{"type":"ask","id":"yn","prompt":"Ready?","mode":"yesno"},
		{"type":"decision","id":"plan","prompt":"Which plan?",
		 "a":{"tag":"a","title":"Today","items":[{"kind":"pro","text":"Early delivery"}]},
		 "b":{"tag":"b","title":"Later","items":[{"kind":"con","text":"Extra cost"}]}},
		{"type":"approval","id":"ok","prompt":"Approve it?"}
	]
}`

func peerFixture(t *testing.T) (*Server, string, string) {
	t.Helper()
	s := newAlertsServer(t)
	dir := filepath.Join(s.cfg.CentralDir, "fixture")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(peerSample), 0o600); err != nil {
		t.Fatal(err)
	}
	s.store.Scan(nil)
	return s, dir, "/api/v1/reports/" + url.PathEscape("org/p & q") + "/" + url.PathEscape("run #1")
}

func peerDetail(t *testing.T, h http.Handler, path string) (string, string) {
	t.Helper()
	code, body := get(t, h, path)
	var d struct {
		HostID  string `json:"host_id"`
		Version string `json:"version"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &d) != nil || d.HostID != "host-a" || d.Version == "" {
		t.Fatalf("GET %s: %d %s", path, code, body)
	}
	return d.Version, body
}

func peerPost(t *testing.T, h http.Handler, path, body string, want int) {
	t.Helper()
	code, out := postJSON(t, h, path, body)
	if code != want || (code == 200 && (!json.Valid([]byte(out)) || !strings.HasPrefix(out, "{"))) {
		t.Fatalf("POST %s: %d %s, want %d", path, code, out, want)
	}
}

func peerBody(version, id, fields string) string {
	return fmt.Sprintf(`{"host_id":"host-a","version":%q,"request_id":%q,%s}`, version, id, fields)
}

// Different request IDs with the same snapshot must still compete for one write.
func peerCompete(t *testing.T, h http.Handler, path, version, fields string) {
	t.Helper()
	results := make(chan int, 8)
	for i := range cap(results) {
		go func() {
			code, _ := postJSON(t, h, path, peerBody(version, fmt.Sprint(i), fields))
			results <- code
		}()
	}
	counts := map[int]int{}
	for range cap(results) {
		counts[<-results]++
	}
	if counts[200] != 1 || counts[409] != cap(results)-1 {
		t.Fatalf("competing writes: %v", counts)
	}
}

func TestPeerReport(t *testing.T) {
	s, dir, path := peerFixture(t)
	h := s.peerAPI("host-a", "Kitchen")
	version, body := peerDetail(t, h, path)
	for _, part := range []string{"Read this first.", "a — Today", "Early delivery", "Extra cost",
		`"mode":"choice"`, `"mode":"multi"`, `"mode":"text"`, `"mode":"yesno"`, `"options":["yes","no"]`,
		`"mode":"decision"`, `"options":["a","b"]`, `"mode":"approval"`, `"options":["approved","changes-requested"]`} {
		if !strings.Contains(body, part) {
			t.Errorf("missing %q in %s", part, body)
		}
	}
	if strings.Contains(body, "private-") || strings.Contains(body, dir) {
		t.Fatalf("private data in report: %s", body)
	}
	const fields = `"block":"many","values":["two","one"],"note":"ordered"`
	request := peerBody(version, "0", fields)
	peerPost(t, s.peerAPI("host-b", "Kitchen"), path, request, 409)
	peerPost(t, s.peerAPI("host-b", "Kitchen"), path, strings.Replace(request, "host-a", "host-b", 1), 409)
	for _, invalid := range []string{
		`"block":"pick","value":"arbitrary"`, `"block":"ok","value":"yes"`,
		`"block":"ok","values":["approved"]`, `"block":"many","value":"one"`,
		`"block":"many","values":["one","one"]`, `"block":"unknown","value":"x"`,
		`"block":"say","value":"x","action":"ack"`,
	} {
		peerPost(t, h, path, peerBody(version, "bad", invalid), 400)
	}
	peerPost(t, h, path, request+" {}", 400)
	peerPost(t, h, path, peerBody(version, "", fields), 400)
	ch := s.hub.add()
	defer s.hub.remove(ch)
	peerCompete(t, h, path, version, fields)
	peerPost(t, h, path, request, 409)
	if len(ch) != 2 || (<-ch).data != "reports" || (<-ch).event != "response" {
		t.Fatal("expected one dashboard refresh and one response event")
	}
	restarted := newTestServerFull(t, s.cfg).peerAPI("host-a", "Kitchen")
	peerPost(t, restarted, path, request, 409)
	next, body := peerDetail(t, restarted, path)
	if next == version || strings.Contains(body, `"id":"many"`) || !strings.Contains(body, "two, one") || !strings.Contains(body, "ordered") {
		t.Fatalf("answered report: %s", body)
	}
	peerPost(t, restarted, path, peerBody(next, "new", fields), 409)
	f, err := respond.Load(dir)
	a := f.Responses["many"]
	if err != nil || len(f.Responses) != 1 || a.Value != "two, one" || len(a.Values) != 2 || len(a.Prior) != 0 {
		t.Fatalf("answers: %+v %v", f, err)
	}
	if code, inbox := get(t, h, "/api/v1/inbox"); code != 200 || !strings.Contains(inbox, `"open_asks":5`) ||
		!strings.Contains(inbox, `"name":"Kitchen"`) || strings.Contains(inbox, "private-") {
		t.Fatalf("inbox: %d %s", code, inbox)
	}
}

func TestPeerLocalEditsInvalidateReport(t *testing.T) {
	s, dir, path := peerFixture(t)
	h := s.peerAPI("host-a", "Kitchen")
	const fields = `"block":"pick","value":"one"`
	v, _ := peerDetail(t, h, path)
	peerPost(t, s.Handler(), "/r/"+strings.TrimPrefix(path, "/api/v1/reports/")+"/respond", fmt.Sprintf(`{"block":"yn","value":"yes","asked":%q}`, pageAsked(t, s.Handler(), deckRun, "yn")), 200)
	peerPost(t, h, path, peerBody(v, "a", fields), 409)
	v, _ = peerDetail(t, h, path)
	// No index scan. The precondition must use the live file.
	if err := patchReport(dir, map[string]any{"title": "Changed"}); err != nil {
		t.Fatal(err)
	}
	peerPost(t, h, path, peerBody(v, "b", fields), 409)
	v, _ = peerDetail(t, h, path)
	peerPost(t, h, path, peerBody(v, "c", fields), 200)
	f, err := respond.Load(dir)
	if err != nil || len(f.Responses) != 2 || f.Responses["yn"].Value != "yes" {
		t.Fatalf("lost local answer: %+v %v", f, err)
	}
}

func TestPeerAlert(t *testing.T) {
	s := newAlertsServer(t)
	h := s.peerAPI("host-a", "Kitchen")
	raised, err := s.alerts.Raise(alerts.RaiseInput{
		Project: "proj", Title: "Check backup", Detail: "Yesterday failed", Pane: "private-pane", Link: "private-link",
	})
	if err != nil {
		t.Fatal(err)
	}
	id := raised.Alert.ID
	if _, err := s.alerts.SetFixer("proj", id, alerts.FixerRun{Log: "private-log"}, "private-directory"); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/alerts/proj/" + id
	v, _ := peerDetail(t, h, path)
	peerPost(t, s.Handler(), "/api/alerts/proj/"+id, `{"kind":"comment","text":"local"}`, 200)
	const fields = `"action":"ack","kind":"comment","text":"investigating"`
	peerPost(t, h, path, peerBody(v, "stale", fields), 409)
	v, body := peerDetail(t, h, path)
	code, inbox := get(t, h, "/api/v1/inbox")
	if code != 200 || strings.Contains(body+inbox, "private-") || strings.Contains(body, "request_ids") ||
		!strings.Contains(body, "local") || !strings.Contains(body, "Yesterday failed") || !strings.Contains(inbox, `"pending":0`) {
		t.Fatalf("alert projection: %s %s", body, inbox)
	}
	for _, invalid := range []string{`"kind":"instruction","text":"no"`, `"action":"delete"`, `"action":"fix"`, `"by":"agent","text":"no"`} {
		peerPost(t, h, path, peerBody(v, "bad", invalid), 400)
	}
	ch := s.hub.add()
	defer s.hub.remove(ch)
	peerCompete(t, h, path, v, fields)
	if len(ch) != 1 || (<-ch).event != "alerts" {
		t.Fatal("expected one alert event")
	}
	h = newTestServerFull(t, s.cfg).peerAPI("host-a", "Kitchen")
	peerPost(t, h, path, peerBody(v, "unseen", fields), 409)
	v, body = peerDetail(t, h, path)
	if strings.Count(body, "investigating") != 1 || !strings.Contains(body, `"state":"acked"`) {
		t.Fatalf("duplicate or missing change: %s", body)
	}
	for i, field := range []string{`"action":"resolve"`, `"action":"reopen"`, `"action":"","kind":"comment","text":"ok"`} {
		request := peerBody(v, fmt.Sprintf("next-%d", i), field)
		peerPost(t, h, path, request, 200)
		// A lost response, followed by a restart and a retry with the same
		// request ID, must be acknowledged without a second action or note.
		h = newTestServerFull(t, s.cfg).peerAPI("host-a", "Kitchen")
		if code, reply := postJSON(t, h, path, request); code != 200 || !strings.Contains(reply, `"applied":false`) {
			t.Fatalf("retry status %d: %s", code, reply)
		}
		v, _ = peerDetail(t, h, path)
	}
	a, err := s.alerts.Get("proj", id)
	if err != nil || a.State != alerts.StateOpen || len(a.Pending()) != 0 || len(a.Notes) != 4 {
		t.Fatalf("final alert: %+v %v", a, err)
	}
}

func TestPeerAllowlist(t *testing.T) {
	s, dir, path := peerFixture(t)
	h := s.peerAPI("host-a", "Kitchen")
	for _, p := range []string{"/", "/events", "/api/agents", "/api/alerts", "/api/v1/alerts/p/id/log", "/api/v1/alerts/..%2Fproj/id",
		"/api/v1/reports/p/r/delete", "/api/v1/agents/a/answer", "/api/projects/toggle", "/api/v1/inbox/admin"} {
		if code, _ := get(t, h, p); code != 404 && code != 405 {
			t.Errorf("GET %s: %d", p, code)
		}
		if code, _ := postJSON(t, h, p, "{}"); code != 404 && code != 405 {
			t.Errorf("POST %s: %d", p, code)
		}
	}
	if _, err := recordAnswer(dir, "other", "run", respond.Response{Block: "pick", Value: "unrelated"}); err != nil {
		t.Fatal(err)
	}
	// The answers to another run are not shown, and do not stop this one from being answered.
	version, body := peerDetail(t, h, path)
	if strings.Contains(body, "unrelated") || !strings.Contains(body, `"id":"pick"`) {
		t.Fatalf("wrong run's answers: %s", body)
	}
	peerPost(t, h, path, peerBody(version, "0", `"block":"pick","value":"one"`), 200)
	if f, err := respond.LoadFor(dir, "org/p & q", "run #1"); err != nil || f.Other || f.Responses["pick"].Value != "one" {
		t.Fatalf("%+v %v", f, err)
	}
	if kept, _ := filepath.Glob(filepath.Join(dir, respond.FileName+".other-*")); len(kept) != 1 {
		t.Fatalf("kept %v", kept)
	}
	if err := os.WriteFile(filepath.Join(dir, respond.FileName), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, body := get(t, h, path); code != 500 || strings.Contains(body, dir) {
		t.Fatalf("unsafe error: %d %s", code, body)
	}
}
