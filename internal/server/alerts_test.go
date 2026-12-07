package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/herdr"
)

func newAlertsServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Config{CentralDir: t.TempDir(), Alerts: config.AlertsConfig{Dir: t.TempDir()}}
	return newTestServerFull(t, cfg)
}

func postAlertJSON(t *testing.T, h http.Handler, path, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestAlertsAPIRaiseListAndChange(t *testing.T) {
	s := newAlertsServer(t)
	h := s.Handler()

	code, out := postAlertJSON(t, h, "/api/alerts", `{"project":"homelab","title":"Backup failed","source":"cron"}`)
	if code != 200 || out["created"] != true {
		t.Fatalf("raise: %d %v", code, out)
	}
	id := out["alert"].(map[string]any)["id"].(string)

	code, _ = postAlertJSON(t, h, "/api/alerts", `{"project":"../x","title":"t"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("bad project should 400, got %d", code)
	}

	// ack, then the same request id again: applied once.
	code, out = postAlertJSON(t, h, "/api/alerts/homelab/"+id, `{"action":"ack","request_id":"r1"}`)
	if code != 200 || out["applied"] != true {
		t.Fatalf("ack: %d %v", code, out)
	}
	code, out = postAlertJSON(t, h, "/api/alerts/homelab/"+id, `{"action":"ack","request_id":"r1"}`)
	if code != 200 || out["applied"] != false {
		t.Fatalf("retried ack should not apply: %d %v", code, out)
	}

	// An instruction with nothing to hand it to stays in the mailbox.
	code, out = postAlertJSON(t, h, "/api/alerts/homelab/"+id, `{"kind":"instruction","text":"clear the lock","request_id":"r2"}`)
	if code != 200 || out["handoff"] != "mailbox" {
		t.Fatalf("instruction: %d %v", code, out)
	}
	if out["alert"].(map[string]any)["pending"].(float64) != 1 {
		t.Fatalf("pending count: %v", out["alert"])
	}

	code, _ = postAlertJSON(t, h, "/api/alerts/homelab/a-missing", `{"action":"ack"}`)
	if code != http.StatusNotFound {
		t.Fatalf("unknown alert should 404, got %d", code)
	}

	code, body := get(t, h, "/api/alerts")
	if code != 200 || !strings.Contains(body, "Backup failed") || strings.Contains(body, "request_ids") {
		t.Fatalf("list: %d %s", code, body)
	}
}

func TestAlertInstructionTypedIntoIdlePane(t *testing.T) {
	s := newAlertsServer(t)
	fh := &fakeHerdr{agents: []herdr.Agent{{PaneID: "w1:p2", Status: "idle"}}}
	s.agents = fh
	res, err := s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "Tests red", Pane: "w1:p2"})
	if err != nil {
		t.Fatal(err)
	}
	code, out := postAlertJSON(t, s.Handler(), "/api/alerts/p/"+res.Alert.ID, `{"kind":"instruction","text":"rerun them"}`)
	if code != 200 || out["handoff"] != "pane" {
		t.Fatalf("handoff: %d %v", code, out)
	}
	if len(fh.sent) != 1 || !strings.Contains(fh.sent[0], "rerun them") {
		t.Fatalf("sent: %v", fh.sent)
	}
	a, _ := s.alerts.Get("p", res.Alert.ID)
	if len(a.Pending()) != 0 {
		t.Fatal("instruction should be marked delivered")
	}

	// A working agent is never typed into.
	fh.agents[0].Status = "working"
	code, out = postAlertJSON(t, s.Handler(), "/api/alerts/p/"+res.Alert.ID, `{"kind":"instruction","text":"again"}`)
	if code != 200 || out["handoff"] != "mailbox" || len(fh.sent) != 1 {
		t.Fatalf("working pane: %d %v sent=%v", code, out, fh.sent)
	}
}

func TestTickAlertsNotifiesNewAndReopened(t *testing.T) {
	s := newAlertsServer(t)
	var paged []string
	s.testAlertNotifyFn = func(a alerts.Alert) { paged = append(paged, a.Title) }

	_, _ = s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "existing"})
	st := s.tickAlerts(alertWatchState{})
	if len(paged) != 0 {
		t.Fatalf("baseline tick must not page: %v", paged)
	}

	r, _ := s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "new one"})
	_, _ = s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "quiet", Severity: "info"})
	st = s.tickAlerts(st)
	if len(paged) != 1 || paged[0] != "new one" {
		t.Fatalf("want one page for the new warning: %v", paged)
	}

	// Repeat raise of an open alert: no page.
	_, _ = s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "new one"})
	st = s.tickAlerts(st)
	if len(paged) != 1 {
		t.Fatalf("repeat raise paged: %v", paged)
	}

	// Resolve, then raise again: reopened pages once.
	_, _ = s.alerts.Apply("p", r.Alert.ID, alerts.Change{Action: "resolve", By: alerts.ByUser})
	st = s.tickAlerts(st)
	_, _ = s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "new one"})
	_ = s.tickAlerts(st)
	if len(paged) != 2 {
		t.Fatalf("reopen should page: %v", paged)
	}
}
