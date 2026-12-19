package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
)

const (
	selfHost = "deck.example.ts.net"
	peerHost = "phone.example.ts.net"
	selfIP   = "100.64.0.1"
	peerIP   = "100.64.0.2"
)

type fakeNode struct {
	st               *ipnstate.Status
	peer             *ipnstate.PeerStatus
	selfWho, peerWho *apitype.WhoIsResponse
	login            bool
	upErr            error
	who              map[string]*apitype.WhoIsResponse
	listen           func(string, string) (net.Listener, error)
	dial             func(context.Context, string, string) (net.Conn, error)
}

func fake() *fakeNode {
	peer := &ipnstate.PeerStatus{
		ID: "peer", UserID: 7, DNSName: peerHost + ".", InNetworkMap: true,
		TailscaleIPs: []netip.Addr{netip.MustParseAddr(peerIP)},
	}
	who := func(id tailcfg.StableNodeID) *apitype.WhoIsResponse {
		return &apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: id, User: 7}, UserProfile: &tailcfg.UserProfile{ID: 7}}
	}
	return &fakeNode{
		st: &ipnstate.Status{
			Self:         &ipnstate.PeerStatus{ID: "self", UserID: 7, DNSName: selfHost + "."},
			TailscaleIPs: []netip.Addr{netip.MustParseAddr(selfIP)},
			Peer:         map[key.NodePublic]*ipnstate.PeerStatus{{}: peer},
			CertDomains:  []string{selfHost}, CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSEnabled: true},
		},
		peer: peer, selfWho: who("self"), peerWho: who("peer"),
	}
}

func (n *fakeNode) Status(context.Context) (*ipnstate.Status, error)             { return n.st, nil }
func (n *fakeNode) StatusWithoutPeers(context.Context) (*ipnstate.Status, error) { return n.st, nil }
func (n *fakeNode) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	switch addr {
	case selfIP:
		return n.selfWho, nil
	case peerIP, peerIP + ":1234":
		return n.peerWho, nil
	default:
		if host, _, err := net.SplitHostPort(addr); err == nil {
			addr = host
		}
		if w, ok := n.who[addr]; ok {
			return w, nil
		}
		return nil, errors.New("synthetic lookup error")
	}
}
func (n *fakeNode) Up(ctx context.Context) (*ipnstate.Status, error) {
	if n.login {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return n.st, n.upErr
}
func (n *fakeNode) ListenTLS(network, addr string) (net.Listener, error) {
	return n.listen(network, addr)
}
func (n *fakeNode) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return n.dial(ctx, network, addr)
}

func (n *fakeNode) verified(t *testing.T) identity {
	t.Helper()
	id, ok := identify(t.Context(), n, n.st)
	if !ok {
		t.Fatal("valid identity rejected")
	}
	return id
}

func TestOwner(t *testing.T) {
	tags := views.SliceOf([]string{"tag:server"})
	for name, mutate := range map[string]func(*fakeNode){
		"missing":         func(n *fakeNode) { n.st.Self = nil },
		"no IP":           func(n *fakeNode) { n.st.TailscaleIPs = nil },
		"no stable ID":    func(n *fakeNode) { n.st.Self.ID = "" },
		"zero user":       func(n *fakeNode) { n.st.Self.UserID = 0; n.selfWho.Node.User = 0; n.selfWho.UserProfile.ID = 0 },
		"tagged":          func(n *fakeNode) { n.st.Self.Tags = &tags },
		"whois tagged":    func(n *fakeNode) { n.selfWho.Node.Tags = []string{"tag:test"} },
		"missing profile": func(n *fakeNode) { n.selfWho.UserProfile = nil },
		"different user":  func(n *fakeNode) { n.selfWho.Node.User = 9 },
		"wrong node":      func(n *fakeNode) { n.selfWho.Node.StableID = "other" },
		"bad DNS":         func(n *fakeNode) { n.st.Self.DNSName = "bad.example.com." },
	} {
		t.Run(name, func(t *testing.T) {
			n := fake()
			mutate(n)
			if _, ok := identify(t.Context(), n, n.st); ok {
				t.Fatal("accepted invalid owner")
			}
		})
	}
}

func TestPrivatePaths(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	if !privateDir(dir) || !private(dir, os.ModeDir|0700) {
		t.Fatal("state dir not private")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if privateDir(link) {
		t.Fatal("accepted symlink")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if privateDir(dir) || !private(dir, os.ModeDir|0755) {
		t.Fatal("accepted or modified loose permissions")
	}
}

const validLine = `{"protocol":2,"key":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","state_dir":"/synthetic","hostname":"deck","share":false,"core_socket":"","dial_socket":"/synthetic/dial"}` + "\n"

func TestProtocolErrors(t *testing.T) {
	for _, line := range []string{
		strings.TrimSpace(validLine), strings.Replace(validLine, `"protocol":2`, `"protocol":1`, 1), "{}\n",
		strings.Replace(validLine, "deck", "bad host", 1),
		strings.Replace(validLine, "}", `,"unexpected":"private"}`, 1),
		strings.Replace(validLine, "}", "} {}", 1),
	} {
		var out bytes.Buffer
		if supervise(strings.NewReader(line), &out, nil) || out.String() != `{"state":"error","error":"invalid helper configuration"}`+"\n" {
			t.Fatal("unsafe or unrecognized protocol failure")
		}
	}
}

func TestParentPipe(t *testing.T) {
	for _, mode := range []string{"login", "error", "bad login"} {
		t.Run(mode, func(t *testing.T) {
			n := fake()
			n.login = mode != "error"
			n.st.AuthURL = "https://login.tailscale.com/a/synthetic"
			if mode == "bad login" {
				n.st.AuthURL = "https://login.tailscale.com.evil.invalid/a/synthetic"
			}
			n.upErr = errors.New("private upstream diagnostic")
			in, parent := io.Pipe()
			defer parent.Close()
			events, out := io.Pipe()
			defer events.Close()
			done := make(chan bool, 1)
			go func() {
				done <- supervise(in, out, func(ctx context.Context, c config, send emit) string {
					return run(ctx, c, send, n, n)
				})
				out.Close()
				in.Close()
			}()
			if _, err := io.WriteString(parent, validLine); err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(events)
			var first, second event
			if dec.Decode(&first) != nil || !reflect.DeepEqual(first, event{State: "starting"}) || dec.Decode(&second) != nil {
				t.Fatal("bad event stream")
			}
			want := event{State: "login", LoginURL: n.st.AuthURL}
			switch mode {
			case "error":
				want = event{State: "error", Error: "Tailscale connection failed"}
			case "bad login":
				want = event{State: "error", Error: "invalid Tailscale login address"}
			}
			if !reflect.DeepEqual(second, want) {
				t.Fatal("unsafe or unexpected event")
			}
			if mode == "login" {
				parent.Close()
			}
			select {
			case ok := <-done:
				if ok != (mode == "login") {
					t.Fatal("unexpected exit status")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("helper did not exit")
			}
		})
	}
}
