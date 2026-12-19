package connect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

func isTailIP(ip netip.Addr) bool {
	return netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip)
}

// A peer is one MagicDNS origin, never a URL template, redirect or arbitrary
// proxy destination. System Tailscale uses the unprivileged Deck port.
func peerURL(raw string) (string, error) {
	bad := errors.New("use a private HTTPS host ending in .ts.net on port 443 or 7420")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") {
		return "", bad
	}
	name := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(name, ".ts.net") || len(name) > 253 || len(strings.Split(name, ".")) < 4 {
		return "", bad
	}
	for _, part := range strings.Split(name, ".") {
		if !labelRE.MatchString(part) {
			return "", bad
		}
	}
	switch u.Port() {
	case "", "443":
	case "7420":
		name += ":7420"
	default:
		return "", bad
	}
	return "https://" + name, nil
}

func viaHelper(ctx context.Context, socket, key, addr string) (net.Conn, error) {
	c, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(8 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if _, err = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nX-Hdeck-IPC: %s\r\n\r\n", addr, addr, key); err == nil {
		resp, e := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		if e == nil && resp.StatusCode == 200 {
			c.SetDeadline(time.Time{})
			return c, nil
		}
	}
	c.Close()
	return nil, errors.New("peer unavailable over built-in Tailscale")
}

func viaSystem(ctx context.Context, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	bin, err := systemCLI()
	if err != nil {
		return nil, err
	}
	st, err := systemStatus(ctx, bin)
	if err != nil {
		return nil, err
	}
	for _, peer := range st.Peer {
		if peer.UserID != st.Self.UserID || len(peer.Tags) > 0 || peer.Expired || !peer.InNetworkMap || !strings.EqualFold(strings.TrimSuffix(peer.DNSName, "."), host) {
			continue
		}
		for _, ip := range peer.TailscaleIPs {
			if isTailIP(ip) {
				return new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
			}
		}
	}
	return nil, errors.New("not an owner device on this tailnet")
}

func (a *activation) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	a.mu.Lock()
	socket, key := a.dialSocket, a.key
	a.mu.Unlock()
	if socket != "" {
		return viaHelper(ctx, socket, key, addr)
	}
	return viaSystem(ctx, addr)
}

const maxReply = 8 << 20

func (a *activation) request(ctx context.Context, method, origin, path string, body []byte) ([]byte, int, error) {
	base, err := peerURL(origin)
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()
	if a.ctx.Err() != nil {
		return nil, 0, errors.New("connection retired")
	}
	req, err := http.NewRequestWithContext(ctx, method, base+"/api/v1/"+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	// RoundTrip never follows redirects. Do not forward cookies or browser
	// headers, consult environment proxies, or pool across changes of identity.
	resp, err := a.transport.RoundTrip(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, errors.New("peer refused request")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(data) > maxReply || !json.Valid(data) {
		return nil, 0, errors.New("invalid peer response")
	}
	return data, 200, nil
}

func (m *Manager) transportLocked() (*activation, error) {
	if (!UsesHelper(m.settings.Mode) && m.settings.Mode != "system") || m.active.current().State != "ready" {
		return nil, errors.New("connect using built-in or system Tailscale first")
	}
	if m.settings.Mode == DeviceMode && m.settings.Target == "" {
		return nil, errors.New("authorize an outbound device before pairing")
	}
	return m.active, nil
}

func (m *Manager) pair(ctx context.Context, raw, remove string) error {
	m.mu.Lock()
	if remove != "" {
		defer m.mu.Unlock()
		next := m.settings
		next.Peers = slices.DeleteFunc(slices.Clone(next.Peers), func(p Peer) bool { return p.ID == remove })
		if len(next.Peers) == len(m.settings.Peers) {
			return errors.New("unknown peer")
		}
		return m.save(next)
	}
	a, err := m.transportLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	origin, err := peerURL(raw)
	if err != nil {
		return err
	}
	data, _, err := a.request(ctx, "GET", origin, "inbox", nil)
	if err != nil {
		return errors.New("cannot verify host, check its address and sharing settings")
	}
	var info struct {
		ID   string `json:"host_id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(data, &info) != nil || !hostIDRE.MatchString(info.ID) || info.Name == "" || len(info.Name) > 255 {
		return errors.New("invalid Harness Deck host")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a != m.active || a.ctx.Err() != nil {
		return errors.New("connection changed, retry pairing")
	}
	if info.ID == m.settings.HostID {
		return errors.New("this is the local host")
	}
	for _, p := range m.settings.Peers {
		if p.ID == info.ID || p.URL == origin {
			return errors.New("already paired, remove that host first to change its identity or address")
		}
	}
	next := m.settings
	next.Peers = append(slices.Clone(next.Peers), Peer{info.ID, info.Name, origin})
	return m.save(next)
}

func (m *Manager) item(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("host")
	path := "inbox"
	if kind := r.PathValue("kind"); kind != "" {
		if kind != "alerts" && kind != "reports" {
			http.NotFound(w, r)
			return
		}
		path = kind
		for _, key := range []string{"project", "item"} {
			part := r.PathValue(key)
			if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\\x00") || (kind != "reports" && strings.Contains(part, "/")) {
				http.NotFound(w, r)
				return
			}
			path += "/" + url.PathEscape(part)
		}
	}
	m.mu.Lock()
	if id == m.settings.HostID {
		m.mu.Unlock()
		r.URL, _ = url.Parse("/api/v1/" + path)
		// A local desktop request is never a notification client, even
		// when the mode changes while processing this request.
		m.remote.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), readerOnly{}, true)))
		return
	}
	peer, ok := m.lookup(id)
	a, err := m.transportLocked()
	m.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 503)
		return
	}
	var body []byte
	if r.Method == "POST" {
		body, err = io.ReadAll(r.Body)
		var pre struct {
			ID string `json:"host_id"`
		}
		if err != nil || json.Unmarshal(body, &pre) != nil || pre.ID != id {
			http.Error(w, "invalid host", 400)
			return
		}
	}
	data, status, err := a.request(r.Context(), r.Method, peer.URL, path, body)
	m.mu.Lock()
	current, paired := m.lookup(id)
	retired := a != m.active || !paired || current != peer
	m.mu.Unlock()
	if retired {
		http.Error(w, "connection changed, reload", 409)
		return
	}
	if err != nil {
		switch status {
		case 409:
			http.Error(w, "item changed, reload and confirm again", 409)
		case 400, 404, 403:
			http.Error(w, "host refused this request", status)
		default:
			http.Error(w, "host unavailable, refresh to verify changes", 502)
		}
		return
	}
	if r.Method == "GET" {
		var check struct {
			ID string `json:"host_id"`
		}
		if json.Unmarshal(data, &check) != nil || check.ID != id {
			http.Error(w, "host identity changed", 409)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

// Caller holds m.mu.
func (m *Manager) lookup(id string) (Peer, bool) {
	for _, p := range m.settings.Peers {
		if p.ID == id {
			return p, true
		}
	}
	return Peer{}, false
}
