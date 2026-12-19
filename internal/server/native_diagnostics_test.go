package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
)

func diagnostics(t *testing.T, s *Server, private ...string) []pushEvent {
	t.Helper()
	w := httptest.NewRecorder()
	s.pushDiagnostics(w, httptest.NewRequest("GET", "/api/local/push-diagnostics", nil))
	for _, value := range private {
		if value != "" && strings.Contains(w.Body.String(), value) {
			t.Fatal("diagnostics leaked private material")
		}
	}
	var data struct {
		Available bool        `json:"provider_available"`
		Events    []pushEvent `json:"events"`
	}
	dec := json.NewDecoder(w.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&data) != nil || data.Available != (s.native != nil) || data.Events == nil {
		t.Fatal("invalid diagnostics")
	}
	return data.Events
}

func TestNativeDiagnostics(t *testing.T) {
	s := newAlertsServer(t)
	if len(diagnostics(t, s)) != 0 {
		t.Fatal("unconfigured provider")
	}
	h, stop := nativeFixture(t, s)
	n := s.native
	const secret = "private-testing-text"
	raised, err := s.alerts.Raise(alerts.RaiseInput{Project: "private-project", Title: secret, Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	item := alertTarget(raised.Alert)
	n.enqueue(item)
	token := randomID()
	enroll(t, h, token)
	read := func() []pushEvent {
		return diagnostics(t, s, secret, token, item.Project, item.ID, testDevice, n.slot.Key, n.slot.Owner, n.slot.Host, n.slot.reference(item).Ref, n.provider.jwt, "delivered")
	}
	if events := read(); len(events) != 1 || events[0].Outcome != "skipped_no_registration" || len(n.queue) != 0 {
		t.Fatal("unregistered target")
	}
	original := n.sharing
	n.sharing = func(live bool) (context.Context, string) {
		if live {
			return nil, ""
		}
		return original(false)
	}
	n.enqueue(item)
	s.deliverNative(<-n.queue)
	if read()[1].Outcome != "skipped_owner_check" {
		t.Fatal("missing owner check skip")
	}
	n.sharing = original
	for i, tc := range []struct {
		code    int
		outcome string
	}{
		{200, "apple_accepted"}, {403, "apple_rejected"}, {429, "apple_rejected"}, {500, "apple_rejected"}, {307, "unexpected_response"}, {0, "transport_unknown"}, {400, "apple_rejected"}, {410, "apple_rejected"},
	} {
		calls := 0
		n.provider.transport = fakeAPNS(func(r *http.Request) (*http.Response, error) {
			calls++
			events := read()
			e := events[len(events)-1]
			if e.Outcome != "attempted" || e.Status != 0 || e.Attempt != uint64(i+1) {
				t.Fatal("attempt missing during request")
			}
			if tc.code == 0 {
				return nil, errors.New(r.URL.String() + secret)
			}
			return apnsResponse(tc.code, `{"reason":"`+secret+token+`"}`), nil
		})
		n.enqueue(item)
		s.deliverNative(<-n.queue)
		events := read()
		e := events[len(events)-1]
		if calls != 1 || len(events) != 2+2*(i+1) || e.Outcome != tc.outcome || e.Status != tc.code || e.Kind != "critical_alert" || e.Attempt != uint64(i+1) || e.At.IsZero() {
			t.Fatal("unexpected result for status", tc.code)
		}
		if (n.slot.Token == "") != (tc.code == 410) {
			t.Fatal("token retirement changed")
		}
	}
	stop()
	for range pushHistoryLimit + 1 {
		n.enqueue(item)
	}
	events := read()
	if len(events) != pushHistoryLimit || events[0].Outcome != "skipped_sharing_unavailable" {
		t.Fatal("history not bounded")
	}
	for _, handler := range []http.Handler{h, s.Handler()} {
		if code, _ := get(t, handler, "/api/local/push-diagnostics"); code != 404 {
			t.Fatalf("unexpected route outside local console: %d", code)
		}
	}
}

func TestNativeCancelledBeforeTransport(t *testing.T) {
	s := newAlertsServer(t)
	nativeFixture(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	n := s.native
	if n.provider.send(ctx, randomID(), "host-a", randomID(), &n.history, false) {
		t.Fatal("unexpected invalidation")
	}
	if events := diagnostics(t, s); len(events) != 1 || events[0].Outcome != "skipped_request_not_ready" || events[0].Attempt != 0 {
		t.Fatal("cancelled request counted as attempted")
	}
}
