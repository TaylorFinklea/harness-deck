package connect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/config"
)

func TestDeviceGrants(t *testing.T) {
	m := testManager(t, config.Default())
	s := Selection{Mode: DeviceMode, Hostname: "lab", Share: true}
	if err := m.validate(s); err != nil {
		t.Fatal(err)
	}
	m.settings.Selection = s
	if err := m.change(Selection{}, false, true); err == nil {
		t.Fatal("forgot active identity")
	}
	if _, err := m.transportLocked(); err == nil {
		t.Fatal("no outbound grant")
	}
	m.active.update(progress{State: "ready", LocalID: "lab", LocalTailnet: "home.ts.net", Candidates: []Candidate{{ID: "mobile"}, {ID: "desktop"}}})
	s.Grants = Grants{SelfID: "lab", Tailnet: "home.ts.net", Phone: "mobile", Reader: "desktop"}
	for _, field := range []string{"self", "tailnet", "unknown", "duplicate", "mode", "share"} {
		bad := s
		switch field {
		case "self":
			bad.SelfID = "other"
		case "tailnet":
			bad.Tailnet = "other.ts.net"
		case "unknown":
			bad.Phone = "other"
		case "duplicate":
			bad.Phone = "desktop"
		case "mode":
			bad.Mode = "builtin"
		case "share":
			bad.Share = false
		}
		if m.validate(bad) == nil && m.prepareDevices(&m.settings, bad) == nil {
			t.Fatal("accepted", field)
		}
	}
	apply := func(sel Selection) string {
		t.Helper()
		if err := m.validate(sel); err != nil {
			t.Fatal(err)
		}
		if err := m.prepareDevices(&m.settings, sel); err != nil {
			t.Fatal(err)
		}
		m.settings.Selection = sel
		return m.settings.Generation
	}
	initial := apply(s)
	if initial == "" || apply(s) != initial {
		t.Fatal("unstable generation")
	}
	m.active.update(progress{State: "error"})
	if apply(s) != initial {
		t.Fatal("retry dropped grants")
	}
	m.active.update(progress{State: "ready", LocalID: "lab", LocalTailnet: "home.ts.net", Candidates: []Candidate{{ID: "mobile"}, {ID: "desktop"}}})
	revoked := s
	revoked.Phone = ""
	if apply(revoked) != "" || apply(s) == initial {
		t.Fatal("old phone grant revived")
	}
}

func TestDeviceIPC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &activation{ctx: ctx, progress: progress{State: "ready"}}
	s := Selection{Grants: Grants{Phone: "mobile", Reader: "desktop"}}
	h := authenticatedIPC("test", deviceIPC(a, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Hdeck-Phone") != "" {
			t.Fatal("leaked assertion")
		}
		if CanManagePhone(r.Context()) {
			w.WriteHeader(204)
		} else {
			w.WriteHeader(200)
		}
	})))
	for _, tc := range []struct {
		key, flag string
		code      int
	}{{"bad", "1", 403}, {"test", "", 200}, {"test", "1", 204}, {"test", "0", 200}, {"test", "1", 503}} {
		if tc.code == 503 {
			cancel()
		}
		r := httptest.NewRequest("GET", "/api/v1/inbox", nil)
		r.Header.Set("X-Hdeck-IPC", tc.key)
		r.Header.Set("X-Hdeck-Phone", tc.flag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("got %d want %d", w.Code, tc.code)
		}
	}
}

func TestDeviceHandshakeAndDelivery(t *testing.T) {
	m := testManager(t, config.Default())
	s := Selection{Mode: DeviceMode, Share: true, Grants: Grants{SelfID: "lab", Tailnet: "home.ts.net", Phone: "mobile"}}
	m.settings.Selection = s
	m.settings.Generation = strings.Repeat("1", 32)
	line := `{"state":"ready","url":"https://lab.home.ts.net","owner_pin":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","self_id":"lab","tailnet":"home.ts.net","candidates":[{"id":"mobile","name":"phone","ip":"100.64.0.2"}]}`
	for _, bad := range []string{strings.Replace(line, `"self_id":"lab"`, `"self_id":"other"`, 1), strings.ReplaceAll(line, "home.ts.net", "other.ts.net")} {
		if err := readEvents(strings.NewReader(bad), m.active, s); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Fatal("accepted wrong identity")
		}
	}
	_ = readEvents(strings.NewReader(line), m.active, s)
	p := m.active.current()
	if p.LocalID != "lab" || p.LocalTailnet != "home.ts.net" || len(p.Candidates) != 1 || p.Candidates[0].ID != "mobile" {
		t.Fatal("missing discovery information")
	}
	_, first := m.sharing(false)
	if first == "" {
		t.Fatal("missing push binding")
	}
	if ctx, _ := m.sharing(true); ctx != nil {
		t.Fatal("no live helper, permitted send")
	}
	if st := m.status(); st.State != "error" || st.URL != "" {
		t.Fatal("stale ready state")
	}
	m.settings.Generation = strings.Repeat("2", 32)
	if _, second := m.sharing(false); second == first || second == "" {
		t.Fatal("push binding did not change")
	}
	m.settings.Phone = ""
	if ctx, _ := m.sharing(false); ctx != nil {
		t.Fatal("reader can register")
	}
}

func TestRetryUsesSavedGrants(t *testing.T) {
	m := testManager(t, config.Default())
	m.helper = "" // Never start a real helper in this test.
	if w := call(m, "network", `{"retry_devices":true}`, nil); w.Code != 409 {
		t.Fatal("stale retry changed local mode")
	}
	m.settings.Selection = Selection{Mode: DeviceMode, Share: true, Hostname: "lab", Grants: Grants{SelfID: "lab", Tailnet: "home.ts.net", Reader: "desktop"}}
	saved := m.settings.Selection
	if w := call(m, "network", `{"retry_devices":true,"phone":"revoked"}`, nil); w.Code != 409 {
		t.Fatal("accepted stale phone grant")
	}
	previous := m.active
	if w := call(m, "network", `{"retry_devices":true}`, nil); w.Code != 200 || m.active == previous || m.settings.Selection != saved {
		t.Fatal("retry changed grants or did not restart")
	}
	m.remote = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if CanManagePhone(r.Context()) {
			t.Fatal("desktop received phone permissions")
		}
		w.WriteHeader(204)
	})
	if w := call(m, "hosts/"+m.settings.HostID+"/inbox", "", func(r *http.Request) { r.Header.Set("X-Hdeck-Phone", "1") }); w.Code != 204 {
		t.Fatal("desktop inbox unavailable")
	}
}
