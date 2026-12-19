package connect

import (
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
)

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON", 400)
		return false
	}
	return true
}

func (m *Manager) writeStatus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(m.status())
}

func (m *Manager) network(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var req struct {
			Selection
			Retry   bool `json:"retry_devices"`
			Dismiss bool `json:"dismiss"`
			Forget  bool `json:"forget"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Retry {
			if req.Dismiss || req.Forget || req.Selection != (Selection{}) || !m.retryDevices() {
				http.Error(w, "device settings changed, refresh first", http.StatusConflict)
				return
			}
		} else if err := m.change(req.Selection, req.Dismiss, req.Forget); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	m.writeStatus(w)
}

func (m *Manager) peers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL    string `json:"url"`
		Remove string `json:"remove"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := m.pair(r.Context(), req.URL, req.Remove); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	m.writeStatus(w)
}

// No local routes are mounted on any externally reachable listener.
// Require a literal local Host in addition to binding the console to loopback.
// Reject proxy headers even for SameSite requests.
func (m *Manager) console(addr string) http.Handler {
	mux := http.NewServeMux()
	if m.pushDiagnostics != nil {
		mux.Handle("GET /api/local/push-diagnostics", m.pushDiagnostics)
	}
	mux.HandleFunc("GET /api/local/network", m.network)
	mux.HandleFunc("POST /api/local/network", m.network)
	mux.HandleFunc("POST /api/local/peers", m.peers)
	mux.HandleFunc("GET /api/local/hosts/{host}/inbox", m.item)
	mux.HandleFunc("GET /api/local/hosts/{host}/{kind}/{project}/{item}", m.item)
	mux.HandleFunc("POST /api/local/hosts/{host}/{kind}/{project}/{item}", m.item)
	_, port, _ := net.SplitHostPort(addr)
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(ip).IsLoopback() || (r.Host != addr && r.Host != "localhost:"+port) {
			http.NotFound(w, r)
			return
		}
		for k := range r.Header {
			if k == "Forwarded" || strings.HasPrefix(k, "X-Forwarded-") || strings.HasPrefix(k, "Tailscale-") {
				http.NotFound(w, r)
				return
			}
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "invalid origin", 403)
			return
		}
		if r.Method == "POST" {
			mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if r.Header.Get("X-Hdeck-Local") != "1" || mt != "application/json" {
				http.Error(w, "local JSON request required", 403)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		mux.ServeHTTP(w, r)
	})
	root := http.NewServeMux()
	root.Handle("/api/local/", http.NewCrossOriginProtection().Handler(local))
	root.Handle("/", m.legacy)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/alerts" || r.URL.Path == "/agents" || strings.HasPrefix(r.URL.Path, "/api/local/") {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		root.ServeHTTP(w, r)
	})
}
