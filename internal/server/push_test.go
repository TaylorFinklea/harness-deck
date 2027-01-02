package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/notify"
	"github.com/TaylorFinklea/harness-deck/internal/push"
)

// TestTruncateBodyCapsLongPrompts asserts an oversized body is trimmed to a
// rune-boundary-safe preview under the push cap, while a short body is left
// untouched. The cap matters because Web Push silently drops a payload whose
// encrypted record exceeds the aes128gcm limit.
func TestTruncateBodyCapsLongPrompts(t *testing.T) {
	short := "pick one"
	if got := truncateBody(short); got != short {
		t.Errorf("short body altered: got %q, want %q", got, short)
	}

	long := strings.Repeat("a", maxPushBody*2)
	got := truncateBody(long)
	if len(got) > maxPushBody {
		t.Errorf("truncated body = %d bytes, want <= %d", len(got), maxPushBody)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("truncated body missing ellipsis: %q", got[len(got)-8:])
	}

	// A run of multi-byte runes must not be split mid-rune.
	multibyte := strings.Repeat("é", maxPushBody) // 'é' is 2 bytes
	gotMB := truncateBody(multibyte)
	if len(gotMB) > maxPushBody {
		t.Errorf("multibyte truncation = %d bytes, want <= %d", len(gotMB), maxPushBody)
	}
	if !utf8.ValidString(gotMB) {
		t.Errorf("multibyte truncation split a rune: %q", gotMB)
	}
}

// TestTickReappearingAskNoRefire is the subtle case: an open ask that
// transiently vanishes for a tick or two (a momentary read failure, modeled
// here as the report file disappearing) and then returns must NOT re-fire the
// push notifier. The initial appearance fires exactly once; the round trip
// adds nothing.
func TestTickReappearingAskNoRefire(t *testing.T) {
	central := t.TempDir()
	s := newTestServerFull(t, config.Config{CentralDir: central})

	var pushFires int64
	s.testNotifyFn = func() { atomic.AddInt64(&pushFires, 1) }

	// Baseline is empty (report does not exist yet), mirroring startup.
	ws := s.initWatchState()

	// Ask appears — fires exactly once.
	askReportFull(t, central, "proj", "ask1")
	ws = s.tick(ws)
	time.Sleep(20 * time.Millisecond)
	if got := atomic.LoadInt64(&pushFires); got != 1 {
		t.Fatalf("after ask appears: pushFires=%d, want 1", got)
	}

	// Ask transiently disappears (report removed from disk).
	if err := os.RemoveAll(filepath.Join(central, "proj")); err != nil {
		t.Fatal(err)
	}
	ws = s.tick(ws)
	time.Sleep(20 * time.Millisecond)
	if got := atomic.LoadInt64(&pushFires); got != 1 {
		t.Fatalf("after transient disappearance: pushFires=%d, want 1", got)
	}

	// Same ask reappears — must be retained in the baseline, so no re-fire.
	askReportFull(t, central, "proj", "ask1")
	ws = s.tick(ws)
	time.Sleep(20 * time.Millisecond)
	if got := atomic.LoadInt64(&pushFires); got != 1 {
		t.Errorf("after reappearance: pushFires=%d, want 1 (no re-fire)", got)
	}
	_ = ws
}

// TestPushSubject checks the VAPID "sub" claim source: push_subject from the
// config wins, and the built-in repo-URL contact is only the fallback — a
// fork's pushes shouldn't identify the upstream project as the operator.
func TestPushSubject(t *testing.T) {
	s := &Server{cfg: config.Config{PushSubject: "https://example.com/my-fork"}}
	if got := s.pushSubject(); got != "https://example.com/my-fork" {
		t.Errorf("pushSubject() = %q, want configured value", got)
	}
	s = &Server{}
	if got := s.pushSubject(); got != defaultPushSubject {
		t.Errorf("pushSubject() = %q, want defaultPushSubject fallback", got)
	}
}

func TestNotificationLinks(t *testing.T) {
	links := make(chan string, 2)
	recorder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n notify.Notification
		if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
			t.Error(err)
		}
		links <- n.URL
	}))
	defer recorder.Close()
	const origin = "https://deck.example"
	central := t.TempDir()
	path := askReportFull(t, central, "alpha", "run")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.NewReplacer("alpha", "a/b +%", "run", "one?#/", "q1", "x +/#&").Replace(string(data)))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newTestServerFull(t, config.Config{
		CentralDir: central, PublicURL: origin,
		Notifications: []notify.Destination{{Type: "webhook", URL: recorder.URL}},
	})
	s.store.Scan(nil)
	asks, entries, _ := s.currentAskDigests(nil)
	s.notifyNewAsks(nil, asks, entries, toldAsks{})
	s.notifyAlert(alerts.Alert{Project: "alpha", ID: "issue-1"})
	want := map[string]bool{
		"/r/a%2Fb%20+%25/one%3F%23%2F?block=x+%2B%2F%23%26": true,
		"/alerts?project=alpha&id=issue-1":                  true,
	}
	for len(want) > 0 {
		select {
		case link := <-links:
			path := strings.TrimPrefix(link, origin)
			if link == path || !want[path] {
				t.Fatalf("unexpected notification link %q", link)
			}
			if code, _ := get(t, s.Handler(), path); code != http.StatusOK {
				t.Fatalf("GET %q = %d", path, code)
			}
			delete(want, path)
		case <-time.After(3 * time.Second):
			t.Fatalf("missing notification links %v", want)
		}
	}
}

func TestFitPushKeepsWholeLinks(t *testing.T) {
	p := push.Payload{Title: "Review", URL: "/r/p/r?block=question", Body: "Pick one", Tag: "p/r:question"}
	if fitPush(p) != p {
		t.Fatal("ordinary push changed")
	}
	p.Body = strings.Repeat("&", maxPushBody)
	for _, size := range []int{100, 1100, 5000} {
		p.Tag = strings.Repeat("?", size)
		p.URL = "/r/p/r?block=" + url.QueryEscape(p.Tag)
		got := fitPush(p)
		b, err := json.Marshal(got)
		if err != nil || len(b) > 3993 {
			t.Fatalf("push size %d: %v", len(b), err)
		}
		if got.URL != p.URL && !(len(p.URL) > 3993 && got.URL == "/") {
			t.Fatalf("lost or truncated link for size %d", size)
		}
	}
}
