package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
)

const (
	devicePath  = "/api/v1/device"
	testDevice  = "cc14a583-e9e0-4d61-9762-fab2dde86497"
	otherDevice = "fff57754-9ec1-44b8-b47c-ba208171900d"
)

type fakeAPNS func(*http.Request) (*http.Response, error)

func (f fakeAPNS) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func apnsResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func writePrivate(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func providerFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "connect"), 0700); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.p8")
	writePrivate(t, path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: data}))
	writePrivate(t, filepath.Join(dir, "apns.json"), fmt.Appendf(nil, `{"team_id":"AAAAAAAAAA","key_id":"BBBBBBBBBB","key_path":%q}`, path))
	return dir
}

func nativeFixture(t *testing.T, s *Server) (http.Handler, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	owner := randomID()
	s.native = openNativePush(providerFixture(t), "host-a", func(bool) (context.Context, string) { return ctx, owner })
	if s.native == nil {
		t.Fatal("provider unavailable")
	}
	s.native.provider.transport = fakeAPNS(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected send")
		return apnsResponse(500, ""), nil
	})
	return s.peerAPI("host-a", "Private host"), cancel
}

func inboxRefs(t *testing.T, h http.Handler) (string, []notificationRef) {
	t.Helper()
	code, body := get(t, h, "/api/v1/inbox")
	var data struct {
		Version string            `json:"push_version"`
		Refs    []notificationRef `json:"notification_refs"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &data) != nil || strings.Contains(body, testDevice) || strings.Contains(body, "ref_key") || strings.Contains(body, "token") || strings.Contains(body, "device_id") {
		t.Fatal("bad inbox projection")
	}
	return data.Version, data.Refs
}

func registration(v, device, token string) string {
	fields := fmt.Sprintf(`"device_id":%q,"enabled":%t`, device, token != "")
	if token != "" {
		fields += fmt.Sprintf(`,"token":%q`, token)
	}
	return peerBody(v, "c392d82e-7367-4055-9c95-74d72a8df031", fields)
}

func enroll(t *testing.T, h http.Handler, token string) {
	t.Helper()
	v, _ := inboxRefs(t, h)
	code, body := postJSON(t, h, devicePath, registration(v, testDevice, token))
	if code != 200 || strings.TrimSpace(body) != fmt.Sprintf(`{"enabled":%t,"host_id":"host-a"}`, token != "") {
		t.Fatalf("unexpected device reply (%d)", code)
	}
}

func TestNativePrivateFiles(t *testing.T) {
	if loadAPNS(t.TempDir()) != nil {
		t.Fatal("enabled by default")
	}
	for _, name := range []string{"apns.json", "fixture.p8", "connect/apns-device.json"} {
		t.Run(name, func(t *testing.T) {
			dir := providerFixture(t)
			path := filepath.Join(dir, name)
			if strings.HasPrefix(name, "connect/") {
				writePrivate(t, path, fmt.Appendf(nil, `{"host_id":"host-a","version":%q}`, randomID()))
			}
			if openNativePush(dir, "host-a", nil) == nil {
				t.Fatal("private input rejected")
			}
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
			if openNativePush(dir, "host-a", nil) != nil {
				t.Fatal("accepted public file")
			}
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".old", path); err != nil {
				t.Fatal(err)
			}
			if openNativePush(dir, "host-a", nil) != nil {
				t.Fatal("followed symlink")
			}
		})
	}
	dir := providerFixture(t)
	path := filepath.Join(dir, "apns.json")
	b, _ := os.ReadFile(path)
	writePrivate(t, path, append(b[:len(b)-1], `,"endpoint":"https://example.invalid"}`...))
	if loadAPNS(dir) != nil {
		t.Fatal("accepted endpoint override")
	}
}

func TestNativeEnrollment(t *testing.T) {
	s, _, _ := peerFixture(t)
	off := s.peerAPI("host-a", "Private host")
	if v, refs := inboxRefs(t, off); v != "" || len(refs) != 0 {
		t.Fatal("unexpected capability")
	}
	peerPost(t, off, devicePath, "{}", 503)
	h, stop := nativeFixture(t, s)
	token := randomID()
	v, refs := inboxRefs(t, h)
	if v == "" || len(refs) != 0 {
		t.Fatal("missing capability or leaked refs")
	}
	good := registration(v, testDevice, token)
	if code, _ := postJSON(t, s.Handler(), devicePath, good); code != 404 && code != 405 {
		t.Fatal("dashboard enrollment")
	}
	if code, _ := get(t, h, devicePath); code != 405 {
		t.Fatal("device read route")
	}
	peerPost(t, h, devicePath, strings.Replace(good, "host-a", "host-b", 1), 409)
	for _, invalid := range []string{
		strings.Replace(good, testDevice, "bad", 1), strings.Replace(good, "c392d82e", "x", 1),
		strings.Replace(good, token, strings.Repeat("AA", 32), 1), strings.Replace(good, token, "aabbc", 1),
		strings.Replace(good, `"enabled":true,`, "", 1), strings.Replace(good, "true", "false", 1),
		strings.Replace(registration(v, testDevice, ""), "false", "true", 1),
		good + " {}", strings.Replace(good, "{", `{"endpoint":"x",`, 1),
	} {
		peerPost(t, h, devicePath, invalid, 400)
	}
	results := make(chan int, 6)
	for range cap(results) {
		go func() { code, _ := postJSON(t, h, devicePath, good); results <- code }()
	}
	counts := map[int]int{}
	for range cap(results) {
		counts[<-results]++
	}
	if counts[200] != 1 || counts[409] != 5 {
		t.Fatal("non-atomic enrollment")
	}
	v2, refs := inboxRefs(t, h)
	if v2 == v || len(refs) != 2 {
		t.Fatal("registration not visible")
	}
	peerPost(t, h, devicePath, registration(v2, testDevice, token), 200)
	if v3, _ := inboxRefs(t, h); v3 != v2 {
		t.Fatal("same-token confirmation invalidated pending jobs")
	}
	for _, token := range []string{"", randomID()} {
		peerPost(t, h, devicePath, registration(v2, otherDevice, token), 409)
	}
	path := s.native.path
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("unsafe state")
	}
	dir := filepath.Dir(filepath.Dir(path))
	if openNativePush(dir, "host-b", s.native.sharing) != nil {
		t.Fatal("cross-host reuse")
	}
	s.native = openNativePush(dir, "host-a", s.native.sharing)
	if v3, r := inboxRefs(t, h); v3 != v2 || len(r) != 2 {
		t.Fatal("lost registration on restart")
	}
	peerPost(t, h, devicePath, good, 409)
	enroll(t, h, "")
	if _, r := inboxRefs(t, h); len(r) != 0 {
		t.Fatal("refs after disable")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), token) || strings.Contains(string(data), testDevice) {
		t.Fatal("removal left identifiers")
	}
	v4, _ := inboxRefs(t, h)
	peerPost(t, h, devicePath, registration(v4, otherDevice, randomID()), 200)
	peerPost(t, h, devicePath, registration(v2, testDevice, ""), 409)
	stop()
	if v, _ := inboxRefs(t, h); v != "" {
		t.Fatal("capability after sharing stopped")
	}
	peerPost(t, h, devicePath, good, 503)
}

func TestNativeProvider(t *testing.T) {
	p := loadAPNS(providerFixture(t))
	tr := p.transport.(*http.Transport)
	if tr.Proxy != nil || !tr.Protocols.HTTP2() || tr.Protocols.HTTP1() {
		t.Fatal("unsafe transport")
	}
	token, ref := randomID(), randomID()
	calls := 0
	p.transport = fakeAPNS(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "https://api.sandbox.push.apple.com/3/device/"+token ||
			r.Header.Get("apns-topic") != "dev.finklea.harnessdeck.companion" || r.Header.Get("apns-push-type") != "alert" || r.Header.Get("apns-expiration") != "0" {
			t.Fatal("wrong APNs request")
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != fmt.Sprintf(`{"aps":{"alert":"Harness Deck needs your attention."},"hdeck":{"host_id":"host-a","ref":%q}}`, ref) {
			t.Fatal("non-generic payload")
		}
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("authorization"), "bearer "), ".")
		if len(parts) != 3 {
			t.Fatal("missing authorization")
		}
		decode := base64.RawURLEncoding.DecodeString
		header, _ := decode(parts[0])
		claims, _ := decode(parts[1])
		sig, _ := decode(parts[2])
		hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if string(header) != `{"alg":"ES256","kid":"BBBBBBBBBB"}` || string(claims) != fmt.Sprintf(`{"iat":%d,"iss":"AAAAAAAAAA"}`, p.issued.Unix()) ||
			len(sig) != 64 || !ecdsa.Verify(&p.key.PublicKey, hash[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			t.Fatal("invalid JWT")
		}
		resp := apnsResponse(307, "")
		resp.Header = http.Header{"Location": []string{"https://example.invalid"}}
		return resp, nil
	})
	if p.send(t.Context(), token, "host-a", ref, &pushHistory{}, false) || calls != 1 {
		t.Fatal("redirect or invalidation")
	}
	old := p.jwt
	if p.authorization(p.issued.Add(time.Minute)) != old {
		t.Fatal("provider token not reused")
	}
	if p.authorization(p.issued.Add(46*time.Minute)) == old {
		t.Fatal("provider token not renewed")
	}
}

func TestNativeReportDeltas(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	n := s.native
	ws := s.initWatchState()
	ws = s.tick(ws)
	if len(n.queue) != 0 {
		t.Fatal("paged startup inbox")
	}
	set := func(body string) {
		writePrivate(t, filepath.Join(dir, "report.json"), []byte(body))
		ws = s.tick(ws)
	}
	for _, status := range []string{"done", "answered", "draft"} {
		set(strings.Replace(peerSample, "awaiting-review", status, 1))
		if _, r := inboxRefs(t, h); len(r) != 0 || len(n.queue) != 0 {
			t.Fatal("paged quiet report")
		}
		set(peerSample)
		if len(n.queue) != 2 {
			t.Fatalf("expected both notifications after reopening from %s", status)
		}
		if status != "draft" {
			<-n.queue
			<-n.queue
		}
	}
	_, refs := inboxRefs(t, h)
	if len(refs) != 2 || len(n.queue) != 2 {
		t.Fatal("expected only decision and approval")
	}
	want := map[string]bool{}
	for _, r := range refs {
		if !opaqueID.MatchString(r.Ref) || r.Kind != "report" || r.Project != "org/p & q" || r.ID != "run #1" || (r.Block != "ok" && r.Block != "plan") {
			t.Fatal("wrong report ref")
		}
		want[r.Ref] = true
	}
	transport := n.provider.transport
	n.provider.transport = fakeAPNS(func(r *http.Request) (*http.Response, error) {
		var payload map[string]map[string]string
		if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 2 || len(payload["aps"]) != 1 || payload["aps"]["alert"] != "Harness Deck needs your attention." || len(payload["hdeck"]) != 2 || payload["hdeck"]["host_id"] != "host-a" {
			t.Fatal("unexpected notification data")
		}
		delete(want, payload["hdeck"]["ref"])
		return apnsResponse(200, ""), nil
	})
	for range 2 {
		s.deliverNative(<-n.queue)
	}
	n.provider.transport = transport
	events := diagnostics(t, s, "Approve it?", dir, "run #1")
	if len(events) != 4 || events[1].Kind != "report" || events[1].Outcome != "apple_accepted" || events[3].Outcome != "apple_accepted" {
		t.Fatal("missing decision and approval outcomes")
	}
	if len(want) != 0 {
		t.Fatal("payload and inbox refs differ")
	}
	set(strings.Replace(peerSample, "Approve it?", "Changed?", 1))
	n.enqueue(nativeTarget{"report", "org/p & q", "run #1", "ok", dir, ""})
	if _, err := recordAnswer(dir, "org/p & q", "run #1", respond.Response{Block: "ok", Value: "approved"}); err != nil {
		t.Fatal(err)
	}
	s.deliverNative(<-n.queue)
	ws = s.tick(ws)
	if _, r := inboxRefs(t, h); len(r) != 1 || r[0].Block != "plan" || len(n.queue) != 0 {
		t.Fatal("repeat or answered question")
	}
	path := filepath.Join(dir, respond.FileName)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writePrivate(t, path, []byte("broken"))
	ws = s.tick(ws)
	if _, r := inboxRefs(t, h); len(r) != 0 {
		t.Fatal("unreadable answers")
	}
	writePrivate(t, path, saved)
	_ = s.tick(ws)
	if _, r := inboxRefs(t, h); len(r) != 1 || len(n.queue) != 0 {
		t.Fatal("restoring unchanged answers paged the phone again")
	}
	d := n.slot
	a := nativeTarget{"report", "a/b", "c", "d", "central", ""}
	b := nativeTarget{"report", "a", "b/c", "d", "central", ""}
	c := a
	c.source = "project"
	original := d.reference(a).Ref
	if original == d.reference(b).Ref || original == d.reference(c).Ref {
		t.Fatal("ambiguous identity")
	}
	d.Host = "host-b"
	if original == d.reference(a).Ref {
		t.Fatal("missing host binding")
	}
}

func TestNativeObservedCloseInvalidatesPendingAlert(t *testing.T) {
	s := newAlertsServer(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	ws := s.tickAlerts(alertWatchState{})
	r, err := s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "Check", Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	ws = s.tickAlerts(ws)
	for _, action := range []string{"resolve", "reopen"} {
		if _, err := s.alerts.Apply("p", r.Alert.ID, alerts.Change{Action: action, By: alerts.ByUser}); err != nil {
			t.Fatal(err)
		}
		if action == "resolve" {
			ws = s.tickAlerts(ws)
		}
	}
	// Reopened on disk, but the watcher hasn't seen the new opening yet.
	s.deliverNative(<-s.native.queue) // fixture fails if sent
	_ = s.tickAlerts(ws)
	if len(s.native.queue) != 1 {
		t.Fatal("missing new alert after reopen")
	}
}

func TestNativeReopenDuringOwnerCheck(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	ws := s.initWatchState()
	set := func(status string) {
		writePrivate(t, filepath.Join(dir, "report.json"), []byte(strings.Replace(peerSample, "awaiting-review", status, 1)))
		ws = s.tick(ws)
	}
	set("done")
	set("awaiting-review")
	original := s.native.sharing
	s.native.sharing = func(live bool) (context.Context, string) {
		if live {
			set("done")
			writePrivate(t, filepath.Join(dir, "report.json"), []byte(peerSample))
			s.store.Scan(nil)
		}
		return original(live)
	}
	s.deliverNative(<-s.native.queue) // fixture fails if sent
	s.native.sharing = original
	_ = s.tick(ws)
	if len(s.native.queue) != 3 {
		t.Fatal("expected one obsolete job and two fresh ones")
	}
}

func TestNativePartialReads(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	single := `{"project":"p","id":"check","status":"awaiting-review","blocks":[{"type":"approval","id":"ok","prompt":"Proceed?"}]}`
	path := filepath.Join(dir, "report.json")
	writePrivate(t, path, []byte(single))
	answers := filepath.Join(dir, respond.FileName)
	writePrivate(t, answers, []byte(`{"version":"bad","responses":{"ok":{}}}`))
	s.store.Scan(nil)
	ws := s.initWatchState()
	writePrivate(t, answers, []byte(`{"responses":{}}`))
	ws = s.tick(ws)
	if len(s.native.queue) != 0 {
		t.Error("partial answers replayed startup approval")
		<-s.native.queue
	}
	writePrivate(t, path, []byte(strings.Replace(single, `"Proceed?"`, "3", 1)))
	ws = s.tick(ws)
	writePrivate(t, path, []byte(single))
	_ = s.tick(ws)
	if len(s.native.queue) != 0 {
		t.Fatal("malformed prompt replayed an approval")
	}
}

func TestNativeUnreadableStartupAnswers(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	path := filepath.Join(dir, respond.FileName)
	writePrivate(t, path, []byte("broken"))
	s.store.Scan(nil)
	ws := s.initWatchState()
	writePrivate(t, path, []byte(`{"responses":{}}`))
	_ = s.tick(ws)
	if len(s.native.queue) != 0 {
		t.Fatal("restoring answers after startup paged the backlog")
	}
}

func TestNativeUnreadableManifest(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	ws := s.initWatchState()
	path := filepath.Join(dir, "report.json")
	writePrivate(t, path, []byte("broken"))
	ws = s.tick(ws)
	for i := range askRetainTicks + 1 {
		other := filepath.Join(s.cfg.CentralDir, fmt.Sprint(i))
		if err := os.Mkdir(other, 0700); err != nil {
			t.Fatal(err)
		}
		writePrivate(t, filepath.Join(other, "report.json"), fmt.Appendf(nil, `{"project":"p","id":"other-%d","status":"done"}`, i))
		ws = s.tick(ws)
	}
	writePrivate(t, path, []byte(peerSample))
	_ = s.tick(ws)
	if len(s.native.queue) != 0 {
		t.Fatal("recovering a known manifest paged it again")
	}
}

func TestNativeCoalescesPendingReopens(t *testing.T) {
	s, dir, _ := peerFixture(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	ws := s.initWatchState()
	for range 2 {
		for _, status := range []string{"done", "awaiting-review"} {
			writePrivate(t, filepath.Join(dir, "report.json"), []byte(strings.Replace(peerSample, "awaiting-review", status, 1)))
			ws = s.tick(ws)
		}
	}
	sent := 0
	s.native.provider.transport = fakeAPNS(func(*http.Request) (*http.Response, error) {
		sent++
		return apnsResponse(200, ""), nil
	})
	for len(s.native.queue) > 0 {
		s.deliverNative(<-s.native.queue)
	}
	if events := diagnostics(t, s); len(events) != 6 || events[0].Outcome != "skipped_superseded" || events[1].Outcome != "skipped_superseded" {
		t.Fatal("missing superseded diagnostics")
	}
	if sent != 2 {
		t.Fatalf("got %d sends, want one per live block", sent)
	}
}

func TestNativeAlertDeltas(t *testing.T) {
	s := newAlertsServer(t)
	h, _ := nativeFixture(t, s)
	enroll(t, h, randomID())
	n := s.native
	raise := func(key, severity string) string {
		r, err := s.alerts.Raise(alerts.RaiseInput{Project: "p", Key: key, Title: "Private title", Severity: severity})
		if err != nil {
			t.Fatal(err)
		}
		return r.Alert.ID
	}
	change := func(id, action string) {
		if _, err := s.alerts.Apply("p", id, alerts.Change{Action: action, By: alerts.ByUser}); err != nil {
			t.Fatal(err)
		}
	}
	existing := raise("existing", "critical")
	state := s.tickAlerts(alertWatchState{})
	change(existing, "ack")
	raise("info", "info")
	id := raise("issue", "warning")
	tick := func(want int) {
		t.Helper()
		state = s.tickAlerts(state)
		if len(n.queue) != want {
			t.Fatalf("got %d pushes, want %d", len(n.queue), want)
		}
		if want != 0 {
			_, refs := inboxRefs(t, h)
			if len(refs) != 1 || refs[0].Kind != "alert" || refs[0].ID != id || refs[0].Block != "" || refs[0].Ref != n.slot.reference((<-n.queue).target).Ref {
				t.Fatal("incorrect live alert ref")
			}
		}
	}
	tick(0)
	raise("issue", "critical")
	tick(1)
	path := filepath.Join(s.cfg.AlertsDir(), "p", id+".json")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writePrivate(t, path, []byte("broken"))
	tick(0)
	writePrivate(t, path, saved)
	tick(0)
	raise("issue", "critical")
	tick(0)
	change(id, "ack")
	tick(0)
	raise("issue", "critical")
	tick(0)
	if _, refs := inboxRefs(t, h); len(refs) != 0 {
		t.Fatal("acknowledged ref")
	}
	change(id, "resolve")
	tick(0)
	change(id, "reopen")
	tick(1)
	change(id, "resolve")
	tick(0)
	id = raise("new", "critical")
	tick(1)
}

func TestNativeAcknowledgedDuringOwnerCheck(t *testing.T) {
	s := newAlertsServer(t)
	h, _ := nativeFixture(t, s)
	n := s.native
	enroll(t, h, randomID())
	raised, err := s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "Synthetic", Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	item := alertTarget(raised.Alert)
	n.enqueue(item)
	sharing := n.sharing
	checked := false
	n.sharing = func(verify bool) (context.Context, string) {
		if verify {
			checked = true
			if _, err := s.alerts.Apply("p", item.ID, alerts.Change{Action: "ack", By: alerts.ByUser}); err != nil {
				t.Fatal(err)
			}
		}
		return sharing(verify)
	}
	s.deliverNative(<-n.queue) // the fixture fails on any outgoing request
	if !checked {
		t.Fatal("skipped live owner check")
	}
}

func TestNativeSendLifetime(t *testing.T) {
	s := newAlertsServer(t)
	h, stop := nativeFixture(t, s)
	n := s.native
	enroll(t, h, randomID())
	raised, err := s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "Synthetic", Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	item := alertTarget(raised.Alert)
	n.enqueue(item)
	if _, err := s.alerts.Apply("p", item.ID, alerts.Change{Action: "ack", By: alerts.ByUser}); err != nil {
		t.Fatal(err)
	}
	s.deliverNative(<-n.queue)
	freshAlert, err := s.alerts.Raise(alerts.RaiseInput{Project: "p", Title: "Second", Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	item = alertTarget(freshAlert.Alert)
	for range cap(n.queue) + 1 {
		n.enqueue(item)
	}
	if len(n.queue) != cap(n.queue) {
		t.Fatal("queue not bounded")
	}
	if events := diagnostics(t, s); len(events) != 2 || events[0].Outcome != "skipped_no_longer_open_or_readable" || events[1].Outcome != "skipped_queue_full" {
		t.Fatal("missing skip diagnostics")
	}
	enroll(t, h, "")
	for len(n.queue) > 0 {
		s.deliverNative(<-n.queue)
	}
	enroll(t, h, randomID())
	n.enqueue(item)
	entered := make(chan struct{})
	n.provider.transport = fakeAPNS(func(r *http.Request) (*http.Response, error) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("no send deadline")
		}
		close(entered)
		<-r.Context().Done()
		return apnsResponse(410, ""), nil
	})
	done := make(chan struct{})
	go func() { defer close(done); s.deliverNative(<-n.queue) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("missing send")
	}
	fresh := randomID()
	enroll(t, h, fresh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh failed to cancel send")
	}
	if n.slot.Token != fresh {
		t.Fatal("old rejection cleared fresh token")
	}
	n.provider.transport = fakeAPNS(func(*http.Request) (*http.Response, error) {
		return apnsResponse(400, `{"reason":"BadDeviceToken"}`), nil
	})
	n.enqueue(item)
	s.deliverNative(<-n.queue)
	if n.slot.Token != "" || n.slot.Device != testDevice {
		t.Fatal("permanent rejection failed to retire token safely")
	}
	enroll(t, h, randomID())
	n.enqueue(item)
	stop()
	s.deliverNative(<-n.queue)
	events := diagnostics(t, s)
	if events[len(events)-1].Outcome != "skipped_registration_or_sharing_changed" {
		t.Fatal("missing sharing change diagnostic")
	}
	if n.slot.Token == "" {
		t.Fatal("sent with sharing off")
	}
}
