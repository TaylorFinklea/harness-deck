package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var quiet = log.New(io.Discard, "", 0)

// This binding travels only over the private parent pipe. The same device
// name can be reassigned after removing a node or changing accounts.
func (id identity) ownerPin() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("deck/%d/%s", uint64(id.owner), id.node))))
}

func privateCore(path string) bool {
	return private(filepath.Dir(path), os.ModeDir|0700) && private(path, os.ModeSocket|0600)
}

func serve(ctx context.Context, c config, send emit, s network, id identity) string {
	dial, err := net.Listen("unix", c.DialSocket)
	if err != nil {
		return "cannot create dial socket"
	}
	defer dial.Close()
	if os.Chmod(c.DialSocket, 0600) != nil {
		return "cannot protect dial socket"
	}
	failed := make(chan struct{}, 2)
	start := func(ln net.Listener, h http.Handler) *http.Server {
		srv := &http.Server{
			Handler: h, ErrorLog: quiet, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 90 * time.Second,
			BaseContext: func(net.Listener) context.Context { return ctx },
		}
		go func() {
			srv.Serve(ln)
			failed <- struct{}{}
		}()
		return srv
	}
	if c.Share {
		ln, err := s.ListenTLS("tcp", ":443")
		if err != nil {
			return "cannot listen on Tailscale HTTPS"
		}
		defer start(ln, id.inbound(c.CoreSocket, c.Key)).Close()
	}
	defer start(dial, id.connect(s, c.Key)).Close()
	if !send(event{State: "ready", URL: "https://" + id.host, OwnerPin: id.ownerPin()}) {
		return "parent pipe unavailable"
	}
	select {
	case <-ctx.Done():
		return ""
	case <-failed:
		return "helper listener stopped"
	}
}

func (id identity) inbound(socket, key string) http.Handler {
	proxy := &httputil.ReverseProxy{
		ErrorLog: quiet,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				if !privateCore(socket) {
					return nil, os.ErrPermission
				}
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
			IdleConnTimeout: 30 * time.Second,
		},
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", "core"
			p.Out.Host = p.In.Host
			p.Out.Header.Set("X-Hdeck-IPC", key)
			// Rewrite already removes Forwarded and the standard X-Forwarded
			// headers. Drop other client-supplied proxy/identity hints too.
			for k := range p.Out.Header {
				if strings.HasPrefix(k, "X-Forwarded-") || strings.HasPrefix(k, "Tailscale-") || k == "X-Real-Ip" {
					p.Out.Header.Del(k)
				}
			}
			// A hostile Connection header may have named these as hop-by-hop.
			for k, values := range p.In.Header {
				if k == "Origin" || strings.HasPrefix(k, "Sec-Fetch-") {
					p.Out.Header[k] = values
				}
			}
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, id.host) && !strings.EqualFold(r.Host, id.host+":443") {
			w.WriteHeader(http.StatusMisdirectedRequest)
			return
		}
		if r.Method == http.MethodConnect || r.Header.Get("Upgrade") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if !id.owns(ctx, id.addr, id.node) || !id.owns(ctx, r.RemoteAddr, "") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func (id identity) connect(s network, key string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Hdeck-IPC")), []byte(key)) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// Only the core can ask this over the authenticated Unix socket.
		if key != "" && r.Method == http.MethodHead && r.RequestURI == "/owner" {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if !id.owns(ctx, id.addr, id.node) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		host, port, err := net.SplitHostPort(r.RequestURI)
		if r.Method != http.MethodConnect || r.Proto != "HTTP/1.1" || err != nil || (port != "443" && port != "7420") ||
			r.Host != r.RequestURI || !tailHost(host) || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		addr := id.peerAddress(ctx, host, port)
		if addr == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		peer, err := s.Dial(ctx, "tcp", addr)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer peer.Close()
		client, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		// Preserve TLS bytes already buffered alongside CONNECT. Closing
		// either end or losing the parent tears down both copy directions.
		done := make(chan struct{}, 2)
		go func() { io.Copy(peer, rw.Reader); done <- struct{}{} }()
		go func() { io.Copy(client, peer); done <- struct{}{} }()
		select {
		case <-done:
		case <-r.Context().Done():
		}
	})
}
