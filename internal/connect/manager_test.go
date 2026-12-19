package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
)

func testManager(t *testing.T, cfg config.Config) *Manager {
	t.Helper()
	t.Setenv("HARNESS_DECK_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	m, err := openManager(cfg, Home())
	if err != nil {
		t.Fatal(err)
	}
	m.legacy = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) })
	m.remote = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.URL.Path) })
	m.activate()
	t.Cleanup(func() { m.stop(); m.lock.Close() })
	waitFor(t, m, "ready")
	return m
}

func waitFor(t *testing.T, m *Manager, state string) Status {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		s := m.status()
		if s.State == state {
			return s
		}
		if s.State == "error" || time.Now().After(deadline) {
			t.Fatalf("expected %s, got %s: %s", state, s.State, s.Error)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLocalLifecycle(t *testing.T) {
	m := testManager(t, config.Default())
	s := m.status()
	if !s.Onboarding || s.Mode != "local" || s.Share || !hostIDRE.MatchString(s.HostID) {
		t.Fatal("unsafe initial settings")
	}
	if _, err := openManager(m.cfg, Home()); err == nil {
		t.Fatal("two managers accepted")
	}
	if fi, err := os.Stat(filepath.Join(Home(), "network.json")); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("settings not private")
	}
	m.helper = ""
	for _, sel := range []Selection{{Mode: "builtin"}, {Mode: "unknown"}, {Mode: "custom"}, {Mode: "local", Share: true}} {
		if m.change(sel, false, false) == nil || m.status().Mode != "local" {
			t.Fatal("accepted invalid change", sel)
		}
	}
	if err := m.change(Selection{}, true, false); err != nil {
		t.Fatal(err)
	}
	m.stop()
	m.lock.Close()
	again, err := openManager(m.cfg, Home())
	if err != nil {
		t.Fatal(err)
	}
	defer again.lock.Close()
	if again.settings.HostID != s.HostID || again.settings.Onboarding {
		t.Fatal("lost identity or preference after restart")
	}
}

func TestCustomListenerRetires(t *testing.T) {
	cfg := config.Default()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = ln.Addr().(*net.TCPAddr).Port
	cfg.PublicURL = "https://legacy.invalid"
	ln.Close()
	m := testManager(t, cfg)
	if m.status().Mode != "custom" || m.status().Onboarding {
		t.Fatal("legacy listener lost")
	}
	addr := fmt.Sprintf("http://127.0.0.1:%d/api/local/network", cfg.Port)
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get(addr)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 418 {
		t.Fatal("administration reachable via legacy listener")
	}
	if err := m.change(Selection{Mode: "local"}, false, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, "ready")
	if resp, err := client.Get(addr); err == nil {
		resp.Body.Close()
		t.Fatal("legacy listener still serving")
	}
	if err := m.change(Selection{Mode: "custom"}, false, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, "ready")
}

func TestHelperAndSystemLifecycle(t *testing.T) {
	m := testManager(t, config.Default())
	dir := t.TempDir()
	m.helper = filepath.Join(dir, "harness-deck-tsnet")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(m.helper, "echo 9")
	builtin := Selection{Mode: "builtin", Share: true}
	if err := m.change(builtin, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(waitFor(t, m, "error").Error, "incompatible") {
		t.Fatal("accepted wrong protocol")
	}
	write(m.helper, `if [ "$1" = "version" ]; then echo 2; exit; fi
read -r config
echo '{"state":"ready","url":"https://work.synthetic.ts.net","owner_pin":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}'
exec /bin/cat
`)
	if err := m.change(builtin, false, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, "ready")
	if m.change(Selection{}, false, true) == nil {
		t.Fatal("deleted a running identity")
	}
	dirIPC := filepath.Dir(m.active.dialSocket)
	st := filepath.Join(m.dir, "tsnet")
	if err := os.Mkdir(st, 0700); err != nil {
		t.Fatal(err)
	}
	life, pin := m.sharing(false)
	if life == nil || len(pin) != 64 {
		t.Fatal("missing shared helper identity")
	}
	if live, _ := m.sharing(true); live != nil {
		t.Fatal("sender trusted helper without a live owner check")
	}
	t.Setenv("PATH", dir)
	write(filepath.Join(dir, "tailscale"), `[ "$1" = "status" ] || exit 2
echo '{"BackendState":"Running","Self":{"UserID":42,"DNSName":"device.tail.ts.net."}}'
`)
	if err := m.change(Selection{Mode: "system"}, false, false); err != nil {
		t.Fatal(err)
	}
	if s := waitFor(t, m, "ready"); s.Share || s.URL != "" {
		t.Fatal("dial-only mode sharing")
	}
	if next, _ := m.sharing(false); next != nil || life.Err() == nil {
		t.Fatal("retired helper still available to sender")
	}
	if _, err := os.Stat(dirIPC); !os.IsNotExist(err) {
		t.Fatal("helper sockets left behind")
	}
	if _, err := os.Stat(st); err != nil {
		t.Fatal("switch removed identity")
	}
	if err := m.change(Selection{}, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st); !os.IsNotExist(err) {
		t.Fatal("forgotten identity still present")
	}
}

const consoleAddr = "127.0.0.1:7420"

func call(m *Manager, path, body string, modify func(*http.Request)) *httptest.ResponseRecorder {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, "http://"+consoleAddr+"/api/local/"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:19000"
	r.Header.Set("X-Hdeck-Local", "1")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Cookie", "never-forward")
	if modify != nil {
		modify(r)
	}
	w := httptest.NewRecorder()
	m.console(consoleAddr).ServeHTTP(w, r)
	return w
}
func TestConsoleAndIPC(t *testing.T) {
	m := testManager(t, config.Default())
	for _, f := range []func(*http.Request){
		func(r *http.Request) { r.Host = "outside.invalid:7420" },
		func(r *http.Request) { r.RemoteAddr = "100.64.0.1:1000" },
		func(r *http.Request) { r.Header.Set("Origin", "https://outside.invalid") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Del("X-Hdeck-Local") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Header.Set("Forwarded", "for=127.0.0.1") },
		func(r *http.Request) { r.Header.Set("Tailscale-User-Login", "spoofed") },
	} {
		if w := call(m, "network", `{"dismiss":true}`, f); w.Code < 400 || !m.status().Onboarding {
			t.Fatal("accepted unsafe mutation", w.Code)
		}
	}
	if w := call(m, "network", `{"dismiss":true}`, nil); w.Code != 200 || m.status().Onboarding || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code)
	}
	base := "hosts/" + m.status().HostID + "/"
	if w := call(m, base+"reports/p/id", "", nil); w.Body.String() != "/api/v1/reports/p/id" {
		t.Fatal(w.Body.String())
	}
	if w := call(m, base+"reports/org%2Fp%20%26%20q/run%20%231", "", nil); w.Code != 200 || w.Body.String() != "/api/v1/reports/org/p & q/run #1" {
		t.Fatal("escaped report id rejected", w.Code, w.Body.String())
	}
	for _, path := range []string{"/", "/agents", "/alerts"} {
		w := httptest.NewRecorder()
		m.console(consoleAddr).ServeHTTP(w, httptest.NewRequest("GET", path+"?v=hosts", nil))
		if w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal("frameable console", path)
		}
	}
	for _, suffix := range []string{"alerts/a%2Fb/id", "agents/p/id", "reports/%2e%2e/id"} {
		if w := call(m, base+suffix, "", nil); w.Code != 404 {
			t.Fatal("escaped path", w.Code)
		}
	}
	handler := authenticatedIPC("test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Hdeck-IPC") != "" {
			t.Error("leaked key")
		}
	}))
	for key, code := range map[string]int{"": 403, "wrong": 403, "test": 200} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("X-Hdeck-IPC", key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatal("ipc", w.Code)
		}
	}
}
func TestOwnerAndAddresses(t *testing.T) {
	for _, x := range []string{"http://a.b.ts.net", "https://a.b.ts.net:1234", "https://example.net", "https://a.b.ts.net/path", "https://user@a.b.ts.net", "https://a.b.ts.net?x", "https://a.b.ts.net.attacker.test", "https://127.0.0.1", "https://..ts.net"} {
		if _, err := peerURL(x); err == nil {
			t.Error(x)
		}
	}
	if a, err := peerURL("https://A.B.ts.net:7420/"); err != nil || a != "https://a.b.ts.net:7420" {
		t.Error(a, err)
	}
	var w who
	w.Node.User = 42
	w.UserProfile.ID = 42
	if !w.belongsTo(42) || w.belongsTo(0) || w.belongsTo(12) {
		t.Error("owner check")
	}
	w.Node.Tags = []string{"tag:shared"}
	if w.belongsTo(42) {
		t.Error("tagged node")
	}
	w.Node.Tags = nil
	w.Node.Sharer = 1
	if w.belongsTo(42) {
		t.Error("shared node")
	}
	w.Node.Sharer = 0
	w.Node.Expired = true
	if w.belongsTo(42) {
		t.Error("expired node")
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestIndependentHosts(t *testing.T) {
	m := testManager(t, config.Default())
	m.settings.Mode = "system"
	const a = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const b = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	offline, changed := false, false
	m.active.transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Hdeck-Local") != "" || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			t.Fatal("unexpected proxy request")
		}
		id := a
		if r.URL.Host == "lab.mine.ts.net:7420" {
			id = b
		} else if offline {
			return nil, errors.New("asleep")
		} else if changed {
			id = b
		}
		body, _ := json.Marshal(map[string]string{"host_id": id, "name": "shared name"})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})
	for _, host := range []string{"laptop.mine.ts.net", "lab.mine.ts.net:7420"} {
		if err := m.pair(context.Background(), "https://"+host, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.pair(t.Context(), "https://alias.mine.ts.net", ""); err == nil {
		t.Fatal("duplicate identity")
	}
	path := func(id string) string { return "hosts/" + id + "/reports/p/id" }
	if w := call(m, path(a), `{"host_id":"other"}`, nil); w.Code != 400 {
		t.Fatal("forwarded wrong host")
	}
	changed = true
	if w := call(m, path(a), "", nil); w.Code != 409 {
		t.Fatal("changed identity", w.Code)
	}
	offline = true
	if w := call(m, path(a), "", nil); w.Code != 502 {
		t.Error(w.Code)
	}
	if w := call(m, path(b), "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), b) {
		t.Fatal("healthy peer blocked", w.Code)
	}
	if err := m.pair(t.Context(), "", a); err != nil {
		t.Fatal(err)
	}
	if w := call(m, path(a), "", nil); w.Code != 404 {
		t.Fatal("forgotten host accessible")
	}
	if err := m.change(Selection{Mode: "local"}, false, false); err != nil {
		t.Fatal(err)
	}
	if w := call(m, path(b), "", nil); w.Code != 503 {
		t.Fatal("remote active in local mode")
	}
}

func TestSystemOwnerPinSurvivesRestart(t *testing.T) {
	m := testManager(t, config.Default())
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	status := func(user int, tail string) {
		t.Helper()
		script := fmt.Sprintf(`#!/bin/sh
[ "$1" = "status" ] || exit 2
echo '{"BackendState":"Running","MagicDNSSuffix":"%s.ts.net","Self":{"ID":"node1","UserID":%d,"DNSName":"my.%s.ts.net."}}'
`, tail, user, tail)
		if err := os.WriteFile(filepath.Join(dir, "tailscale"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	status(42, "example")
	if err := m.change(Selection{Mode: "system", Share: true}, false, false); err != nil {
		t.Fatal(err)
	}
	// No synthetic interface exists. Identity must be checked before binding.
	if s := waitFor(t, m, "error"); !strings.Contains(s.Error, "IPv4") {
		t.Fatal(s.Error)
	}
	m.stop()
	m.lock.Close()
	for _, other := range []struct {
		user int
		tail string
	}{{17, "example"}, {42, "other"}} {
		status(other.user, other.tail)
		next, err := openManager(m.cfg, Home())
		if err != nil {
			t.Fatal(err)
		}
		next.activate()
		if s := waitFor(t, next, "error"); !strings.Contains(s.Error, "account or device changed") {
			t.Fatal(s.Error)
		}
		next.stop()
		next.lock.Close()
	}
}

func TestLiveSystemAccountChangeRetiresListener(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &activation{ctx: ctx, cancel: cancel, progress: progress{State: "ready", URL: "https://test.example.ts.net:7420"}}
	var st machine
	st.BackendState = "Running"
	st.Self.ID = "node1"
	st.Self.DNSName = "test.example.ts.net."
	st.Self.UserID = 42
	st.MagicDNSSuffix = "example.ts.net"
	approved := st.ownerPin()
	if !a.checkSystemOwner(st, approved, st.Self.DNSName) || ctx.Err() != nil {
		t.Fatal("wrong account rejection")
	}
	tagged := st
	tagged.Self.Tags = []string{"tag:lab"}
	otherCtx, stop := context.WithCancel(t.Context())
	defer stop()
	other := &activation{ctx: otherCtx, cancel: stop}
	if other.checkSystemOwner(tagged, approved, st.Self.DNSName) || otherCtx.Err() == nil || other.current().State != "error" {
		t.Fatal("tagged account still active")
	}
	st.Self.UserID = 73
	if a.checkSystemOwner(st, approved, st.Self.DNSName) || ctx.Err() == nil || a.current().State != "error" || a.current().URL != "" {
		t.Fatal("changed account still active")
	}
}

func TestBuiltinSharingIdentity(t *testing.T) {
	m := testManager(t, config.Default())
	m.settings.Selection = Selection{Mode: "builtin", Share: true}
	read := func(pin string) string {
		line := fmt.Sprintf(`{"state":"ready","url":"https://test.example.ts.net","owner_pin":%q}`, pin)
		_ = readEvents(strings.NewReader(line), m.active, m.settings.Selection)
		_, owner := m.sharing(false)
		raw, err := json.Marshal(m.status())
		if err != nil || strings.Contains(string(raw), "owner_pin") || len(pin) == 64 && strings.Contains(string(raw), pin) {
			t.Fatal("private helper binding leaked to console")
		}
		return owner
	}
	if read("") != "" || read("invalid") != "" {
		t.Fatal("unverified helper can enable delivery")
	}
	first := read(strings.Repeat("a", 64))
	if first == "" || first == read(strings.Repeat("b", 64)) {
		t.Fatal("node replacement reused the original registration")
	}
	dir, err := os.MkdirTemp("/tmp", "deck-owner-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "test.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: authenticatedIPC("fixture", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != "/owner" {
			http.Error(w, "wrong request", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))}
	go srv.Serve(ln)
	defer srv.Close()
	m.active.dialSocket, m.active.key = socket, "fixture"
	if ctx, _ := m.sharing(true); ctx == nil {
		t.Fatal("valid owner check failed")
	}
	m.active.key = "different"
	if ctx, _ := m.sharing(true); ctx != nil {
		t.Fatal("unauthenticated owner check succeeded")
	}
}

func TestSharingIdentity(t *testing.T) {
	m := testManager(t, config.Default())
	if ctx, _ := m.sharing(false); ctx != nil {
		t.Fatal("local mode shares")
	}
	if w := call(m, "hosts/"+m.settings.HostID+"/device", `{}`, nil); w.Code != 404 && w.Code != 405 {
		t.Fatal("console forwarded enrollment")
	}
	m.settings.Selection = Selection{Mode: "custom", Share: true}
	m.active.update(progress{State: "ready", URL: "https://example.invalid"})
	if ctx, _ := m.sharing(false); ctx != nil {
		t.Fatal("legacy listener shares")
	}
	m.settings.Mode = "system"
	m.settings.SystemOwner = "test owner"
	m.active.verifyOwner = func() bool { return false }
	if ctx, _ := m.sharing(true); ctx != nil {
		t.Fatal("failed owner recheck")
	}
	m.active.verifyOwner = func() bool { return true }
	ctx, id := m.sharing(true)
	m.settings.SystemOwner = "different"
	if _, next := m.sharing(true); ctx == nil || id == next {
		t.Fatal("no system owner binding")
	}
	m.active.cancel()
	if ctx, _ := m.sharing(false); ctx != nil {
		t.Fatal("retired system listener shares")
	}
}

func TestPushDiagnosticsLocalOnly(t *testing.T) {
	m := testManager(t, config.Default())
	m.pushDiagnostics = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	const path = "push-diagnostics"
	if w := call(m, path, "", nil); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("local diagnostics unavailable or cacheable")
	}
	if w := call(m, path, "{}", nil); w.Code != 405 {
		t.Fatal("diagnostics accepted POST")
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:7777" },
		func(r *http.Request) { r.Host = "outside.invalid:7420" },
		func(r *http.Request) { r.Header.Set("Origin", "https://outside.invalid") },
		func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") },
	} {
		if w := call(m, path, "", modify); w.Code < 400 {
			t.Fatal("diagnostics escaped console guard")
		}
	}
}
