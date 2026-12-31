package thread

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/threadgate"
)

// open starts Thread and one page of it, as hdeck thread would.
type page struct {
	t             *testing.T
	origin, token string
}

func (w *world) serve() (*page, context.CancelFunc) {
	w.t.Helper()
	// The path of a socket has to be short on a Mac.
	short, err := os.MkdirTemp("/tmp", "thread")
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { os.RemoveAll(short) })
	if short, err = filepath.EvalSymlinks(short); err != nil {
		w.t.Fatal(err)
	}
	w.app.Dir = filepath.Join(short, "new", "Thread")
	// The server reads the clock while a test moves it.
	var clock sync.Mutex
	w.app.Now = func() time.Time { clock.Lock(); defer clock.Unlock(); return w.at }
	w.pass = func(d time.Duration) { clock.Lock(); defer clock.Unlock(); w.at = w.at.Add(d) }
	ctx, stop := context.WithCancel(w.t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, w.app) }()
	end := func() {
		stop()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			w.t.Error("it did not end")
		}
	}
	return w.open(done), end
}

func (w *world) open(done chan error) *page {
	w.t.Helper()
	for range 200 {
		file, err := threadgate.Ask(w.t.Context(), w.app.Dir)
		if err != nil {
			select {
			case err := <-done:
				w.t.Fatalf("it ended: %v", err)
			case <-time.After(25 * time.Millisecond):
			}
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			w.t.Fatal(err)
		}
		m := regexp.MustCompile(`"(http://127\.0\.0\.1:\d+)/#code=([0-9a-f]+)"`).FindSubmatch(data)
		if m == nil {
			w.t.Fatalf("%s", data)
		}
		p := &page{t: w.t, origin: string(m[1])}
		var got struct{ Token string }
		if status := p.post("session", map[string]string{"code": string(m[2])}, &got); status != 200 {
			w.t.Fatal(status)
		}
		p.token = got.Token
		return p
	}
	w.t.Fatal("it did not start")
	return nil
}

func (p *page) request(path string, body any) *http.Response {
	p.t.Helper()
	data, _ := json.Marshal(body)
	r, _ := http.NewRequest("POST", p.origin+"/api/"+path, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", p.origin)
	if p.token != "" {
		r.Header.Set("Authorization", "Bearer "+p.token)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	return res
}

func (p *page) post(path string, body, into any) int {
	p.t.Helper()
	res := p.request(path, body)
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(into); err != nil && res.StatusCode == 200 {
		p.t.Fatal(err)
	}
	return res.StatusCode
}

type reply struct {
	ID    string
	View  View
	Error string
}

func (v View) row(t *testing.T, title string) *Row {
	t.Helper()
	for _, p := range v.Projects {
		for _, r := range p.Rows {
			if strings.Contains(r.Title, title) {
				return r
			}
		}
	}
	t.Fatalf("no row with %q", title)
	return nil
}

func TestFromTheFirstOpenToARestart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "Garden")
	w.board(0, "2026-12-23", "## Needs you\n- Choose the seed order\n")
	p, end := w.serve()
	var v View
	if p.post("view", nil, &v); len(v.Projects) != 0 {
		t.Errorf("%+v", v)
	}
	var no reply
	if status := p.post("check", nil, &no); status != 500 || no.Error != errNone.Error() {
		t.Errorf("%d %s", status, no.Error)
	}

	// Adding a project from the command shows up in the open page.
	live := p.request("live", nil)
	defer live.Body.Close()
	events := bufio.NewScanner(live.Body)
	if !events.Scan() || !strings.Contains(events.Text(), "hello") {
		t.Fatal(events.Text())
	}
	time.Sleep(50 * time.Millisecond) // the watcher has had its first look
	w.init()
	if !events.Scan() || !strings.Contains(events.Text(), "changed") {
		t.Fatal(events.Text())
	}
	w.pass(time.Hour)
	if status := p.post("check", nil, &v); status != 200 || v.Check != "2026-12-23" || v.Clock != "13:00" {
		t.Fatalf("%d %+v", status, v)
	}
	row := v.row(t, "seed order")
	press := Say{Key: "press-0001", Item: row.ID, Shown: row.Shown, Kind: Fix, Note: "Beans, <b>as of</b> Dec 20."}
	var got reply
	if status := p.post("act", press, &got); status != 200 || got.ID == "" || got.View.row(t, "seed order").Group != inAway {
		t.Fatalf("%d %+v", status, got)
	}
	first := got.ID
	if status := p.post("act", press, &got); status != 200 || got.ID != first || len(got.View.Projects[0].Acts) != 1 || got.View.Projects[0].Acts[0].ID != first {
		t.Errorf("the same press again: %d %+v", status, got)
	}
	press.Key = "press-0002"
	if status := p.post("act", press, &got); status != 409 || got.Error != ErrStale.Error() {
		t.Errorf("another tab: %d %s", status, got.Error)
	}
	if status := p.post("act", map[string]any{"key": "press-0003", "path": "/etc"}, &got); status != 400 {
		t.Errorf("an unknown field: %d", status)
	}
	end()
	if _, err := io.ReadAll(live.Body); err == nil && events.Scan() {
		t.Error("the live connection has to end with the server")
	}
	if _, err := threadgate.Ask(t.Context(), w.app.Dir); err != threadgate.ErrClosed {
		t.Error(err)
	}

	// After a restart what was said is there, and the old page has to be opened again.
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, w.app) }()
	defer func() { stop(); <-done }()
	next := w.open(done)
	if status := next.post("view", nil, &v); status != 200 || v.row(t, "seed order").Note != "Beans, <b>as of</b> Dec 20." {
		t.Errorf("%d %+v", status, v)
	}
	if status := (&page{t, next.origin, p.token}).post("view", nil, &got); status != 403 {
		t.Errorf("a token of before the restart: %d", status)
	}
	if status := next.post("undo", map[string]any{"id": first, "key": "press-0004"}, &got); status != 200 || got.View.row(t, "seed order").Group != inNeed {
		t.Errorf("%d %+v", status, got)
	}
}

func TestThePageHoldsNothingPrivate(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "CANARY")
	w.board(0, "2026-12-23", "## Needs you\n- Choose CANARY seeds\n")
	p, end := w.serve()
	defer end()
	w.init().refresh(time.Hour)
	res, err := http.Get(p.origin + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	hasNot(t, string(body), "CANARY", w.root, p.token, "{{style}}", "{{script}}")
	policy := res.Header.Get("Content-Security-Policy")
	if strings.Contains(policy, "unsafe") || strings.Count(policy, "sha256-") != 2 || !strings.HasPrefix(policy, "default-src 'none';") {
		t.Error(policy)
	}
	if m := regexp.MustCompile(`(?i)\son[a-z]+=|\sstyle=|https?:|innerHTML|insertAdjacentHTML|\beval\b|localStorage`).Find(body); m != nil {
		t.Errorf("the page has %q", m)
	}
	// What a tab stores is there for whatever answers on this port later.
	if n := strings.Count(string(body), "sessionStorage.setItem("); n != 1 || !strings.Contains(string(body), "sessionStorage.setItem(TOKEN, v)") {
		t.Errorf("the page stores something other than its key, %d", n)
	}
	for _, path := range []string{"/state.json", "/thread.js", "/../state.json", "/open", "/api"} {
		if res, err := http.Get(p.origin + path); err != nil || res.StatusCode == 200 {
			t.Errorf("%s: %v %v", path, res.StatusCode, err)
		}
	}
}
