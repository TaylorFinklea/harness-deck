package threadgate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"time"
)

func protect(h http.Header) {
	for key := range h {
		if strings.HasPrefix(strings.ToLower(key), "access-control-") {
			delete(h, key)
		}
	}
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if h.Get("Content-Security-Policy") == "" {
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	}
}

// Apply the policy after the shell has chosen its CSP, before the first write.
type response struct{ http.ResponseWriter }

func (w response) WriteHeader(status int) {
	protect(w.Header())
	w.ResponseWriter.WriteHeader(status)
}

func (w response) Write(b []byte) (int, error) {
	protect(w.Header())
	return w.ResponseWriter.Write(b)
}

func dispatch(w http.ResponseWriter, r *http.Request, h http.Handler) {
	w.Header().Del("Content-Security-Policy")
	defer protect(w.Header())
	r.Header.Del("Authorization")
	h.ServeHTTP(response{w}, r)
}

func (g *Gate) allowed(r *http.Request) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	// An absolute request target can override the Host header in net/http.
	if err != nil || !net.ParseIP(ip).IsLoopback() || r.Host != g.tcp.Addr().String() || r.URL.IsAbs() || r.URL.Host != "" {
		return false
	}
	for k, v := range r.Header {
		switch k {
		case "Host", "Forwarded", "Via", "X-Real-Ip":
			return false
		case "Origin", "Authorization", "Sec-Fetch-Site", "Content-Type":
			if len(v) != 1 || (k == "Authorization" || k == "Origin") && strings.Contains(v[0], ",") {
				return false
			}
		}
		if strings.HasPrefix(k, "X-Forwarded-") || strings.HasPrefix(k, "Tailscale-") {
			return false
		}
	}
	return true
}

func (g *Gate) handle(w http.ResponseWriter, r *http.Request) {
	protect(w.Header())
	refuse := func() { http.Error(w, "refused", http.StatusForbidden) }
	if !g.allowed(r) {
		refuse()
		return
	}
	// Read through EOF before dispatch, including for chunked requests whose
	// handler might ignore the body or only read the first JSON value.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		http.Error(w, "invalid body", http.StatusRequestEntityTooLarge)
		return
	}
	if len(r.Trailer) > 0 {
		refuse()
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	p := path.Clean(r.URL.Path)
	r.URL.Path, r.URL.RawPath = p, ""
	if p != "/api" && !strings.HasPrefix(p, "/api/") {
		if r.Method != "GET" && r.Method != "HEAD" {
			refuse()
			return
		}
		dispatch(w, r, g.opts.Page)
		return
	}
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	delete(params, "charset")
	site := r.Header.Values("Sec-Fetch-Site")
	if r.Method != "POST" || r.Header.Get("Origin") != g.Origin() ||
		(len(site) > 0 && site[0] != "same-origin") ||
		err != nil || mt != "application/json" || len(params) != 0 {
		refuse()
		return
	}
	if p == "/api/session" {
		var req struct {
			Code string `json:"code"`
		}
		if r.Header.Values("Authorization") != nil || json.Unmarshal(body, &req) != nil {
			refuse()
			return
		}
		token := g.exchange(req.Code)
		if token == "" {
			refuse()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"token": token})
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		refuse()
		return
	}
	t := g.authorize(token, p == "/api/live")
	if t == nil {
		refuse()
		return
	}
	if p == "/api/live" {
		g.live(w, r, t)
		return
	}
	dispatch(w, r, g.opts.API)
}

// Changed coalesces pending updates. A slow tab cannot delay another.
func (g *Gate) Changed() {
	g.streams.Range(func(key, _ any) bool {
		select {
		case key.(chan struct{}) <- struct{}{}:
		default:
		}
		return true
	})
}

func (g *Gate) live(w http.ResponseWriter, r *http.Request, t *tab) {
	changed := make(chan struct{}, 1)
	g.streams.Store(changed, true)
	defer func() {
		g.streams.Delete(changed)
		g.mu.Lock()
		t.live--
		t.last = g.now()
		g.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/x-ndjson")
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	rc := http.NewResponseController(w)
	event := "hello"
	for {
		if _, err := fmt.Fprintf(w, "{\"event\":%q}\n", event); err != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			event = "ping"
		case <-changed:
			event = "changed"
		}
	}
}
