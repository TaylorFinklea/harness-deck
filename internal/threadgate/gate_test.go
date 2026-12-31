package threadgate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "thread-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(dir)) })
	return dir
}

type fixture struct {
	*Gate
	client *http.Client
	offset atomic.Int64
	stop   func()
}

func start(t *testing.T, dir string) *fixture {
	t.Helper()
	g, err := Listen(Options{
		Dir: dir,
		Page: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/custom" {
				w.Header().Add("Content-Security-Policy", "default-src 'self'")
			}
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Cache-Control", "public")
			io.WriteString(w, "shell")
		}),
		API: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("bearer passed downstream")
			}
			data, _ := io.ReadAll(r.Body)
			if r.URL.Path == "/api/panic" {
				panic(string(data))
			}
			w.Header().Add("Access-Control-Allow-Credentials", "true")
			io.WriteString(w, "private "+r.URL.Path)
		}),
	})
	must(t, err)
	f := &fixture{Gate: g, client: &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}}
	epoch := time.Now()
	g.now = func() time.Time { return epoch.Add(time.Duration(f.offset.Load())) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Serve(ctx) }()
	f.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Serve did not stop")
		}
		f.client.CloseIdleConnections()
	})
	t.Cleanup(f.stop)
	return f
}

func (f *fixture) post(p, token, body string) *http.Request {
	r, err := http.NewRequest("POST", f.Origin()+p, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	r.Header.Set("Origin", f.Origin())
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func (f *fixture) send(t *testing.T, r *http.Request, status int) string {
	t.Helper()
	resp, err := f.client.Do(r)
	must(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != status {
		t.Fatalf("%s %s returned %d, want %d", r.Method, r.URL.Path, resp.StatusCode, status)
	}
	for k, v := range map[string]string{
		"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
		"X-Frame-Options": "DENY", "Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
	} {
		if resp.Header.Get(k) != v {
			t.Errorf("wrong %s", k)
		}
	}
	for k := range resp.Header {
		if strings.HasPrefix(k, "Access-Control-") {
			t.Error("CORS header", k)
		}
	}
	csp := "default-src 'none'; frame-ancestors 'none'"
	if r.URL.Path == "/custom" {
		csp = "default-src 'self'"
	}
	if resp.Header.Get("Content-Security-Policy") != csp {
		t.Error("wrong CSP")
	}
	return string(data)
}

func (f *fixture) ask(t *testing.T) (string, string) {
	t.Helper()
	name, err := Ask(t.Context(), f.opts.Dir)
	must(t, err)
	fi, err := os.Lstat(name)
	must(t, err)
	if filepath.Dir(name) != f.opts.Dir || fi.Mode() != 0600 || !private(fi) {
		t.Fatal("opening page is not private")
	}
	data, err := os.ReadFile(name)
	must(t, err)
	m := regexp.MustCompile(`<script>(location\.replace\("([^"]+)/#code=([a-f0-9]{64})"\))</script>`).FindStringSubmatch(string(data))
	if m == nil || m[2] != f.Origin() || strings.Contains(name, m[3]) {
		t.Fatal("invalid opening page or code in path")
	}
	hash := sha256.Sum256([]byte(m[1]))
	if !strings.Contains(string(data), "script-src 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+"'") || !strings.Contains(string(data), "default-src 'none'") {
		t.Fatal("bad CSP hash")
	}
	return name, m[3]
}

func (f *fixture) exchangeRequest(code string) *http.Request {
	return f.post("/api/session", "", `{"code":"`+code+`"}`)
}

func (f *fixture) login(t *testing.T) string {
	t.Helper()
	name, code := f.ask(t)
	reply := f.send(t, f.exchangeRequest(code), 200)
	var data map[string]string
	must(t, json.Unmarshal([]byte(reply), &data))
	if len(data) != 1 || len(data["token"]) != 64 || strings.Contains(reply, code) {
		t.Fatal("invalid session reply")
	}
	gone(t, name)
	return data["token"]
}

func gone(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Error("file was not removed", filepath.Base(name))
	}
}

func (f *fixture) check(t *testing.T, token string) {
	t.Helper()
	r := f.post("/api/read", token, "{}")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if f.send(t, r, 200) != "private /api/read" {
		t.Fatal("did not reach API")
	}
}

func TestOnceAndExpiry(t *testing.T) {
	f := start(t, tempDir(t))
	other := f.login(t)
	name, code := f.ask(t)
	const n = 20
	starting := make(chan struct{})
	results := make(chan int, n)
	for range n {
		go func() {
			<-starting
			resp, err := f.client.Do(f.exchangeRequest(code))
			if err != nil {
				results <- 0
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			results <- resp.StatusCode
		}()
	}
	close(starting)
	winners := 0
	for range n {
		switch <-results {
		case 200:
			winners++
		case 403:
		default:
			t.Error("unexpected exchange result")
		}
	}
	if winners != 1 {
		t.Fatalf("%d exchanges succeeded", winners)
	}
	gone(t, name)
	f.check(t, other)
	refusal := f.send(t, f.exchangeRequest(code), 403)
	f.check(t, other)
	name, old := f.ask(t)
	f.offset.Add(int64(time.Minute))
	for _, bad := range []string{old, randomHex(32), ""} {
		if f.send(t, f.exchangeRequest(bad), 403) != refusal {
			t.Error("distinguishable refusals")
		}
		f.check(t, other)
	}
	gone(t, name)
	f.offset.Add(int64(23 * time.Hour))
	f.check(t, other)
	f.offset.Add(int64(24 * time.Hour))
	f.send(t, f.post("/api/read", other, "{}"), 403)
}

func TestCapacity(t *testing.T) {
	f := start(t, tempDir(t))
	var codes []string
	for range 8 {
		_, code := f.ask(t)
		codes = append(codes, code)
	}
	if _, err := Ask(t.Context(), f.opts.Dir); err == nil || errors.Is(err, ErrClosed) {
		t.Fatal("expected full table")
	}
	var tokens []string
	for _, code := range codes {
		var result struct{ Token string }
		must(t, json.Unmarshal([]byte(f.send(t, f.exchangeRequest(code), 200)), &result))
		tokens = append(tokens, result.Token)
	}
	for len(tokens) < 32 {
		tokens = append(tokens, f.login(t))
	}
	// A code that was made up closes nothing. A real one takes the place of the tab that
	// was used least lately, and never that of an open one.
	f.send(t, f.exchangeRequest(strings.Repeat("0", 64)), 403)
	if len(f.Gate.tabs) != 32 {
		t.Fatal(len(f.Gate.tabs))
	}
	for i, tab := range f.Gate.tabs {
		tab.last = f.Gate.now().Add(time.Duration(i-40) * time.Minute)
	}
	f.Gate.tabs[0].live = 1
	tokens = append(slices.Delete(tokens, 1, 2), f.login(t))
	for _, token := range tokens {
		f.check(t, token)
	}
	for _, tab := range f.Gate.tabs {
		tab.live = 1
	}
	_, extra := f.ask(t)
	f.send(t, f.exchangeRequest(extra), 403)
}

func TestGuard(t *testing.T) {
	f := start(t, tempDir(t))
	token := f.login(t)
	for _, p := range []string{"/", "/custom"} {
		r, _ := http.NewRequest("GET", f.Origin()+p, nil)
		if f.send(t, r, 200) != "shell" {
			t.Error("expected shell")
		}
		r.Method = "HEAD"
		f.send(t, r, 200)
	}
	for _, h := range []string{"Forwarded", "Via", "X-Forwarded-For", "X-Forwarded-Weird", "X-Real-IP", "Tailscale-User-Login", "Tailscale-Anything"} {
		for _, p := range []string{"/", "/api/read"} {
			r := f.post(p, token, "")
			if p == "/" {
				r.Method = "GET"
			}
			r.Header.Set(h, "")
			f.send(t, r, 403)
		}
	}
	for _, h := range []string{"Origin", "Authorization", "Content-Type"} {
		for _, v := range []string{"", "wrong", "same", "conflict"} {
			r := f.post("/api/read", token, "{}")
			switch v {
			case "":
				r.Header.Del(h)
			case "same":
				r.Header.Add(h, r.Header.Get(h))
			case "conflict":
				r.Header.Add(h, "other")
			default:
				r.Header.Set(h, v)
			}
			f.send(t, r, 403)
		}
	}
	for _, host := range []string{"evil.example", strings.Replace(f.tcp.Addr().String(), "127.0.0.1", "localhost", 1), "127.0.0.1"} {
		r := f.post("/api/read", token, "{}")
		r.Host = host
		f.send(t, r, 403)
	}
	for _, site := range []string{"", "same-site", "cross-site", "none"} {
		r := f.post("/api/read", token, "{}")
		r.Header.Set("Sec-Fetch-Site", site)
		f.send(t, r, 403)
	}
	for _, ct := range []string{"application/x-www-form-urlencoded", "text/plain", "application/json; boundary=x"} {
		r := f.post("/api/read", token, "{}")
		r.Header.Set("Content-Type", ct)
		f.send(t, r, 403)
	}
	for _, p := range []string{"/api", "/api/", "//api/read", "/./api/read", "/%61pi/read", "/public/%2e%2e/api/read", "/api%2fread"} {
		for _, method := range []string{"GET", "HEAD", "OPTIONS", "POST"} {
			r := f.post(p, "", "")
			r.Method = method
			f.send(t, r, 403)
		}
	}
	if f.send(t, f.post("//./api/read", token, "{}"), 200) != "private /api/read" {
		t.Error("unclean API path")
	}
	f.send(t, f.post("/", token, "{}"), 403)
	for _, chunked := range []bool{false, true} {
		r := f.post("/api/read", token, strings.Repeat("x", 128<<10+1))
		if chunked {
			r.ContentLength = -1
		}
		f.send(t, r, 413)
	}
	f.send(t, f.post("/api/read", token, strings.Repeat("x", 128<<10)), 200)
	r := f.post("/api/read", token, "{}")
	r.RemoteAddr = "192.0.2.1:123"
	r.URL.Scheme, r.URL.Host = "", ""
	w := httptest.NewRecorder()
	f.handle(w, r)
	if w.Code != 403 {
		t.Fatal("non-loopback client accepted")
	}
	f.check(t, token)
}

func TestWireHost(t *testing.T) {
	f := start(t, tempDir(t))
	addr := f.tcp.Addr().String()
	for _, req := range []string{
		"GET / HTTP/1.1", "GET / HTTP/1.0",
		"GET / HTTP/1.1\r\nHost: " + addr + "\r\nHost: " + addr,
		"GET / HTTP/1.1\r\nHost: " + addr + "\r\nhost: elsewhere",
		"GET " + f.Origin() + "/ HTTP/1.1\r\nHost: elsewhere",
		"OPTIONS * HTTP/1.1\r\nHost: " + addr,
	} {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		must(t, err)
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		fmt.Fprintf(conn, "%s\r\nConnection: close\r\n\r\n", req)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		conn.Close()
		must(t, err)
		resp.Body.Close()
		if resp.StatusCode/100 != 4 {
			t.Error("invalid wire request accepted")
		}
	}
}

func TestNoSecrets(t *testing.T) {
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)
	f := start(t, tempDir(t))
	token := f.login(t)
	conn, err := net.Dial("unix", filepath.Join(f.opts.Dir, "thread.sock"))
	must(t, err)
	defer conn.Close()
	io.WriteString(conn, request)
	reply, err := io.ReadAll(conn)
	must(t, err)
	f.mu.Lock()
	code := f.codes[0].value
	f.mu.Unlock()
	refused := f.send(t, f.post("/api/read", token+"x", code), 403)
	resp, err := f.client.Do(f.post("/api/panic", token, code+token))
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil && resp.StatusCode < 500 {
		t.Fatal("API panic not contained")
	}
	f.check(t, token)
	f.stop()
	for _, output := range []string{string(reply), fmt.Sprint(err), refused, logs.String()} {
		if strings.Contains(output, code) || strings.Contains(output, token) {
			t.Error("secret escaped")
		}
	}
}

func TestLiveRestart(t *testing.T) {
	dir := tempDir(t)
	f := start(t, dir)
	addr := f.tcp.Addr().String()
	token := f.login(t)
	idle := f.login(t)
	pending, _ := f.ask(t)
	var streams []*bufio.Reader
	for range 2 {
		resp, err := f.client.Do(f.post("/api/live", token, "{}"))
		must(t, err)
		defer resp.Body.Close()
		if resp.Header.Get("Content-Type") != "application/x-ndjson" {
			t.Fatal("not a stream")
		}
		streams = append(streams, bufio.NewReader(resp.Body))
	}
	event := func(want string) {
		t.Helper()
		for _, s := range streams {
			line, err := s.ReadString('\n')
			must(t, err)
			if line != fmt.Sprintf("{\"event\":%q}\n", want) {
				t.Fatal("wrong stream event")
			}
		}
	}
	event("hello")
	f.offset.Add(int64(25 * time.Hour))
	f.send(t, f.post("/api/read", idle, "{}"), 403)
	f.check(t, token)
	f.Changed()
	event("changed")
	gone(t, pending)
	pending, code := f.ask(t)
	f.stop()
	gone(t, pending)
	gone(t, filepath.Join(dir, "thread.sock"))
	if _, err := Ask(t.Context(), dir); !errors.Is(err, ErrClosed) {
		t.Fatal("expected closed gate")
	}
	// A new owner of this address cannot inherit the old streams.
	replacement, err := net.Listen("tcp4", addr)
	must(t, err)
	defer replacement.Close()
	for _, s := range streams {
		if _, err := s.ReadByte(); err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("stream did not end at shutdown")
		}
	}
	next := start(t, dir)
	next.send(t, next.post("/api/read", token, "{}"), 403)
	next.send(t, next.exchangeRequest(code), 403)
	next.check(t, next.login(t))
	replacement.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Millisecond))
	if c, err := replacement.Accept(); err == nil {
		c.Close()
		t.Fatal("unexpected reconnect to reused port")
	}
}

func TestPingAndDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &Gate{now: time.Now}
		tab := &tab{live: 1}
		ctx, cancel := context.WithCancel(t.Context())
		r := httptest.NewRequestWithContext(ctx, "POST", "/api/live", nil)
		w := httptest.NewRecorder()
		go g.live(w, r, tab)
		synctest.Wait()
		time.Sleep(20 * time.Second) // virtual time
		synctest.Wait()
		cancel()
		synctest.Wait()
		if !w.Flushed || tab.live != 0 || !tab.last.Equal(time.Now()) || w.Body.String() != "{\"event\":\"hello\"}\n{\"event\":\"ping\"}\n" {
			t.Fatal("ping or disconnect not recorded")
		}
	})
}
