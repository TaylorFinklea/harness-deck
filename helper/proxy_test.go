package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Short relative Unix addresses avoid macOS's socket path length limit.
func privateRunDir(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.Mkdir("run", 0700); err != nil {
		t.Fatal(err)
	}
}

func incoming(host string) *http.Request {
	r := httptest.NewRequest("POST", "https://"+host+"/api/v1/test?a=b", nil)
	r.RemoteAddr = peerIP + ":1234"
	return r
}

func TestInbound(t *testing.T) {
	privateRunDir(t)
	const path = "run/core"
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != selfHost+":443" || r.RequestURI != "/api/v1/test?a=b" || r.Method != "POST" ||
			r.Header.Get("Origin") != "https://other.invalid" || r.Header.Get("Sec-Fetch-Site") != "cross-site" ||
			r.Header.Get("X-Hdeck-IPC") != "private" || r.Header.Get("Sec-Fetch-Mode") != "cors" {
			t.Error("changed original request metadata")
		}
		for k := range r.Header {
			if strings.Contains(k, "Forwarded") || strings.HasPrefix(k, "Tailscale-") || k == "X-Real-Ip" {
				t.Errorf("untrusted header %s reached core", k)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go srv.Serve(ln)
	defer srv.Close()

	r := incoming(selfHost + ":443")
	r.Header.Set("X-Hdeck-IPC", "spoofed")
	r.Header.Set("Connection", "Origin, Sec-Fetch-Site")
	r.Header.Set("Origin", "https://other.invalid")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.Header.Set("Sec-Fetch-Mode", "cors")
	for _, k := range []string{"Forwarded", "X-Forwarded-Host", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Port", "Tailscale-User-Login", "X-Real-IP"} {
		r.Header.Set(k, "spoofed")
	}
	w := httptest.NewRecorder()
	fake().verified(t).inbound(path, "private").ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatalf("core response: %d", w.Code)
	}
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	fake().verified(t).inbound(path, "private").ServeHTTP(w, r)
	if w.Code != 502 {
		t.Fatal("dialed insecure socket")
	}
}

func TestInboundDenied(t *testing.T) {
	for _, host := range []string{peerHost, selfHost + ":444", selfHost + ".evil.invalid"} {
		w := httptest.NewRecorder()
		fake().verified(t).inbound("", "private").ServeHTTP(w, incoming(host))
		if w.Code != 421 {
			t.Errorf("accepted host %q", host)
		}
	}
	for name, mutate := range map[string]func(*fakeNode){
		"self owner changed": func(n *fakeNode) { n.selfWho.Node.User = 8; n.selfWho.UserProfile.ID = 8 },
		"self replaced":      func(n *fakeNode) { n.selfWho.Node.StableID = "changed" },
		"self tagged":        func(n *fakeNode) { n.selfWho.Node.Tags = []string{"tag:server"} },
		"missing peer":       func(n *fakeNode) { n.peerWho = nil },
		"missing node":       func(n *fakeNode) { n.peerWho.Node = nil },
		"missing profile":    func(n *fakeNode) { n.peerWho.UserProfile = nil },
		"missing owner":      func(n *fakeNode) { n.peerWho.Node.User = 0 },
		"other owner":        func(n *fakeNode) { n.peerWho.Node.User = 8; n.peerWho.UserProfile.ID = 8 },
		"wrong profile":      func(n *fakeNode) { n.peerWho.UserProfile.ID = 8 },
		"peer tagged":        func(n *fakeNode) { n.peerWho.Node.Tags = []string{"tag:client"} },
		"expired":            func(n *fakeNode) { n.peerWho.Node.Expired = true },
	} {
		t.Run(name, func(t *testing.T) {
			n := fake()
			h := n.verified(t).inbound("", "private")
			mutate(n)
			w := httptest.NewRecorder()
			r := incoming(selfHost)
			r.Header.Set("X-Forwarded-For", selfIP)
			h.ServeHTTP(w, r)
			if w.Code != 403 {
				t.Fatalf("got %d", w.Code)
			}
		})
	}
}

func TestOwnerCheckForNativeDelivery(t *testing.T) {
	n := fake()
	id := n.verified(t)
	pin := id.ownerPin()
	other := id
	other.node = "second"
	if len(pin) != 64 || other.ownerPin() == pin {
		t.Fatal("owner pin must distinguish nodes")
	}
	other = id
	other.owner++
	if other.ownerPin() == pin {
		t.Fatal("owner pin must distinguish accounts")
	}
	check := func(key string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodHead, "/owner", nil)
		r.Header.Set("X-Hdeck-IPC", key)
		w := httptest.NewRecorder()
		id.connect(n, "fixture").ServeHTTP(w, r)
		if w.Code != want || w.Body.Len() != 0 {
			t.Fatalf("got status %d, want %d without a body", w.Code, want)
		}
	}
	check("", http.StatusForbidden)
	check("fixture", http.StatusNoContent)
	n.selfWho.Node.Tags = []string{"tag:local"}
	check("fixture", http.StatusForbidden)
}

func TestConnectDenied(t *testing.T) {
	const addr = peerHost + ":443"
	for _, target := range []string{"127.0.0.1:443", "[::1]:443", peerIP + ":443", peerHost, peerHost + ":80",
		peerHost + ":0443", "ts.net:443", "peer.notts.net:443", "a..ts.net:443", ".bad.ts.net:443",
		"alien.ts.net:443", "bad_.ts.net:443", "other@" + addr, addr + "/", "https://" + addr} {
		n := fake()
		r := httptest.NewRequest("CONNECT", addr, nil)
		r.Host, r.RequestURI = target, target
		w := httptest.NewRecorder()
		n.verified(t).connect(n, "").ServeHTTP(w, r)
		if w.Code != 400 && w.Code != 403 {
			t.Errorf("accepted %q", target)
		}
	}
	for name, mutate := range map[string]func(*fakeNode){
		"absent from network map": func(n *fakeNode) { n.peer.InNetworkMap = false },
		"mismatched ID":           func(n *fakeNode) { n.peer.ID = "wrong" },
		"external IP":             func(n *fakeNode) { n.peer.TailscaleIPs = []netip.Addr{netip.MustParseAddr("192.0.2.1")} },
		"wrong user":              func(n *fakeNode) { n.peer.UserID = 9 },
		"tagged endpoint":         func(n *fakeNode) { n.peerWho.Node.Tags = []string{"tag:peer"} },
	} {
		t.Run(name, func(t *testing.T) {
			n := fake()
			mutate(n)
			w := httptest.NewRecorder()
			n.verified(t).connect(n, "").ServeHTTP(w, httptest.NewRequest("CONNECT", addr, nil))
			if w.Code != 403 {
				t.Fatalf("got %d", w.Code)
			}
		})
	}
	n := fake()
	n.dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("private dial details")
	}
	w := httptest.NewRecorder()
	n.verified(t).connect(n, "").ServeHTTP(w, httptest.NewRequest("CONNECT", addr, nil))
	if w.Code != 502 || w.Body.Len() != 0 {
		t.Fatal("unsafe dial failure")
	}
}

func TestServe(t *testing.T) {
	for _, mode := range []string{"dial-only", "share"} {
		t.Run(mode, func(t *testing.T) {
			privateRunDir(t)
			n := fake()
			cfg := config{Share: mode == "share", DialSocket: "run/dial", CoreSocket: "run/core"}
			port := ":443"
			if cfg.Share {
				port = ":7420"
			}
			var listened bool
			n.listen = func(network, addr string) (net.Listener, error) {
				if network != "tcp" || addr != ":443" {
					t.Error("wrong TLS endpoint")
				}
				listened = true
				return net.Listen("unix", "run/fake-tls")
			}
			tunnel, remote := net.Pipe()
			defer remote.Close()
			n.dial = func(_ context.Context, network, addr string) (net.Conn, error) {
				if network != "tcp" || addr != peerIP+port {
					t.Error("did not pin tailnet peer")
				}
				return tunnel, nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := make(chan event, 1)
			done := make(chan string, 1)
			go func() { done <- run(ctx, cfg, func(e event) bool { ready <- e; return true }, n, n) }()
			select {
			case e := <-ready:
				if !reflect.DeepEqual(e, event{State: "ready", URL: "https://" + selfHost, OwnerPin: fake().verified(t).ownerPin()}) || listened != cfg.Share {
					t.Fatal("incorrect ready state or listener")
				}
			case reason := <-done:
				t.Fatalf("failed to start: %s", reason)
			case <-time.After(3 * time.Second):
				t.Fatal("not ready")
			}
			if !private(cfg.DialSocket, os.ModeSocket|0600) {
				t.Fatal("wrong dial socket mode")
			}
			client, err := net.Dial("unix", cfg.DialSocket)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			deadline := time.Now().Add(3 * time.Second)
			client.SetDeadline(deadline)
			remote.SetDeadline(deadline)
			addr := peerHost + port
			// A synthetic TLS prefix is pipelined in the CONNECT write.
			const data = "\x16\x03\x01\x00\x00"
			_, err = io.WriteString(client, "CONNECT "+addr+" HTTP/1.1\r\nHost: "+addr+"\r\n\r\n"+data)
			if err != nil {
				t.Fatal(err)
			}
			br := bufio.NewReader(client)
			res, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
			if err != nil || res.StatusCode != 200 {
				t.Fatalf("tunnel not established: %v", err)
			}
			buf := make([]byte, len(data))
			if _, err := io.ReadFull(remote, buf); err != nil || string(buf) != data {
				t.Fatal("lost buffered client bytes")
			}
			if _, err := io.WriteString(remote, "reply"); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "reply" {
				t.Fatal("lost peer bytes")
			}
			cancel()
			select {
			case reason := <-done:
				if reason != "" {
					t.Fatal(reason)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown blocked")
			}
			if _, err := os.Lstat(cfg.DialSocket); !os.IsNotExist(err) {
				t.Fatal("dial socket remained")
			}
			if _, err := br.ReadByte(); err != io.EOF {
				t.Fatalf("hijacked socket remained: %v", err)
			}
		})
	}
}
