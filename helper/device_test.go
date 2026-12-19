package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
)

const (
	tailnet    = "example.ts.net"
	readerHost = "reader.example.ts.net"
	targetHost = "homelab.example.ts.net"
	otherHost  = "other.example.ts.net"
	readerIP   = "100.64.0.3"
	targetIP   = "100.64.0.4"
	otherIP    = "100.64.0.5"
)

// Every device shares one tag, as an ACL granting tag-to-tag access would.
func deviceFake() *fakeNode {
	n := fake()
	n.st.BackendState = "Running"
	n.st.Self.Online = true
	tags := views.SliceOf([]string{"tag:deck"})
	n.st.Self.Tags, n.st.Self.UserID, n.st.Self.InNetworkMap = &tags, 99, true
	n.st.CurrentTailnet.MagicDNSSuffix = tailnet
	n.peer.Tags, n.peer.UserID = &tags, 99
	n.who = map[string]*apitype.WhoIsResponse{}
	for i, d := range []struct{ id, host, ip string }{
		{"reader", readerHost, readerIP}, {"target", targetHost, targetIP}, {"other", otherHost, otherIP},
	} {
		n.st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{
			ID: tailcfg.StableNodeID(d.id), UserID: 99, Tags: &tags, DNSName: d.host + ".", InNetworkMap: true,
			TailscaleIPs: []netip.Addr{netip.MustParseAddr(d.ip), netip.MustParseAddr(fmt.Sprintf("fd7a:115c:a1e0::%d", i+3))},
		}
		n.who[d.ip] = &apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: tailcfg.StableNodeID(d.id), User: 99, Tags: []string{"tag:deck"}}}
	}
	for _, w := range []*apitype.WhoIsResponse{n.selfWho, n.peerWho} {
		w.Node.User, w.Node.Tags, w.UserProfile = 99, []string{"tag:deck"}, nil
	}
	return n
}

func (n *fakeNode) byID(id string) *ipnstate.PeerStatus {
	for _, p := range n.st.Peer {
		if string(p.ID) == id {
			return p
		}
	}
	return nil
}

// "peer" is the phone at peerHost and peerIP.
func granted() config {
	return config{Devices: true, SelfID: "self", Tailnet: tailnet, Phone: "peer", Reader: "reader", Target: "target"}
}

func (n *fakeNode) device(t *testing.T, c config) identity {
	t.Helper()
	id, _, reason := identifyDevice(t.Context(), n, c)
	if reason != "" {
		t.Fatalf("valid device rejected: %s", reason)
	}
	return id
}

func TestDeviceConfig(t *testing.T) {
	base := func(mutate func(*config)) config {
		c := config{Protocol: 2, Key: strings.Repeat("a", 64), StateDir: "/s", Hostname: "deck", DialSocket: "/s/dial"}
		mutate(&c)
		return c
	}
	for name, mutate := range map[string]func(*config){
		"owner mode":    func(*config) {},
		"discover only": func(c *config) { c.Devices = true },
		"pinned only":   func(c *config) { c.Devices, c.SelfID, c.Tailnet = true, "self", tailnet },
		"granted": func(c *config) {
			*c = base(func(*config) {})
			g := granted()
			g.Protocol, g.Key, g.StateDir, g.Hostname, g.DialSocket = c.Protocol, c.Key, c.StateDir, c.Hostname, c.DialSocket
			*c = g
		},
		"reader only": func(c *config) {
			c.Devices, c.SelfID, c.Tailnet, c.Reader = true, "nSelf1CNTRL", tailnet, "nRead2CNTRL"
		},
	} {
		if !base(mutate).valid() {
			t.Errorf("rejected %s", name)
		}
	}
	for name, mutate := range map[string]func(*config){
		"old protocol":        func(c *config) { c.Protocol = 1 },
		"pins in owner mode":  func(c *config) { c.SelfID, c.Tailnet = "self", tailnet },
		"grant in owner mode": func(c *config) { c.Phone = "peer" },
		"grant without pins":  func(c *config) { c.Devices, c.Phone = true, "peer" },
		"self without tailnet": func(c *config) {
			c.Devices, c.SelfID = true, "self"
		},
		"tailnet without self": func(c *config) { c.Devices, c.Tailnet = true, tailnet },
		"bad tailnet":          func(c *config) { c.Devices, c.SelfID, c.Tailnet = true, "self", "example.com" },
		"bare ts.net":          func(c *config) { c.Devices, c.SelfID, c.Tailnet = true, "self", "ts.net" },
		"bad self ID":          func(c *config) { c.Devices, c.SelfID, c.Tailnet = true, "self/x", tailnet },
		"bad grant ID":         func(c *config) { c.Devices, c.SelfID, c.Tailnet, c.Target = true, "self", tailnet, "a/b" },
		"long grant ID": func(c *config) {
			c.Devices, c.SelfID, c.Tailnet, c.Reader = true, "self", tailnet, strings.Repeat("n", 65)
		},
		"grant names self": func(c *config) { c.Devices, c.SelfID, c.Tailnet, c.Phone = true, "self", tailnet, "self" },
	} {
		if base(mutate).valid() {
			t.Errorf("accepted %s", name)
		}
	}
	// The wire form carries the new fields under protocol 2.
	c := granted()
	c.Protocol, c.Key, c.StateDir, c.Hostname, c.DialSocket = 2, strings.Repeat("a", 64), "/s", "deck", "/s/dial"
	// Keep the parent lease open until the helper has read the configuration.
	in, parent := io.Pipe()
	defer in.Close()
	defer parent.Close()
	go func() { _ = json.NewEncoder(parent).Encode(c) }()
	var got config
	var out bytes.Buffer
	if !supervise(in, &out, func(_ context.Context, received config, _ emit) string { got = received; return "" }) || got != c {
		t.Fatalf("device configuration not accepted: %s", out.String())
	}
}

func TestDeviceIdentify(t *testing.T) {
	n := deviceFake()
	if _, ok := identify(t.Context(), n, n.st); ok {
		t.Fatal("owner mode accepted a tagged node")
	}
	id := n.device(t, config{Devices: true})
	if id.ownerPin() != "" || id.phone != "" || id.reader != "" || id.target != "" {
		t.Fatal("discovery granted something")
	}
	n.byID("other").Expired = true
	n.byID("target").ShareeNode = true
	n.byID("reader").DNSName = "reader.elsewhere.ts.net."
	n.st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{ID: "absent", DNSName: "absent.example.ts.net.", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.9")}}
	n.st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{ID: "v6only", DNSName: "a.example.ts.net.", InNetworkMap: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::9")}}
	n.st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{ID: "external", DNSName: "z.example.ts.net.", InNetworkMap: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}}
	_, cands, reason := identifyDevice(t.Context(), n, config{Devices: true})
	want := []candidate{{ID: "v6only", Name: "a.example.ts.net", IP: "fd7a:115c:a1e0::9"}, {ID: "peer", Name: peerHost, IP: peerIP}}
	if reason != "" || !reflect.DeepEqual(cands, want) {
		t.Fatalf("candidates %+v (%s)", cands, reason)
	}

	for name, tc := range map[string]struct {
		mutate func(*fakeNode)
		reason string
	}{
		"other self": {func(n *fakeNode) { n.st.Self.ID, n.selfWho.Node.StableID = "new", "new" }, "this Tailscale device changed, pair it again"},
		"other tailnet": {func(n *fakeNode) {
			n.st.CurrentTailnet.MagicDNSSuffix = "other.ts.net"
			n.st.Self.DNSName = "deck.other.ts.net."
		}, "this Tailscale device changed, pair it again"},
		"self expired":         {func(n *fakeNode) { n.st.Self.Expired = true }, ""},
		"self not in map":      {func(n *fakeNode) { n.st.Self.InNetworkMap = false }, ""},
		"self shared":          {func(n *fakeNode) { n.st.Self.ShareeNode = true }, ""},
		"self sharer":          {func(n *fakeNode) { n.selfWho.Node.Sharer = 5 }, ""},
		"self whois expired":   {func(n *fakeNode) { n.selfWho.Node.Expired = true }, ""},
		"self whois mismatch":  {func(n *fakeNode) { n.selfWho.Node.StableID = "other" }, ""},
		"no tailnet":           {func(n *fakeNode) { n.st.CurrentTailnet = nil }, ""},
		"host outside tailnet": {func(n *fakeNode) { n.st.Self.DNSName = "deck.other.ts.net." }, ""},
		"no address":           {func(n *fakeNode) { n.st.TailscaleIPs = nil }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			n := deviceFake()
			tc.mutate(n)
			want := tc.reason
			if want == "" {
				want = "cannot verify this Tailscale device"
			}
			if _, _, reason := identifyDevice(t.Context(), n, granted()); reason != want {
				t.Fatalf("got %q", reason)
			}
		})
	}
}

func TestDeviceCandidatesBounded(t *testing.T) {
	n := deviceFake()
	for i := range 60 {
		n.st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{
			ID: tailcfg.StableNodeID(fmt.Sprintf("n%02d", i)), DNSName: fmt.Sprintf("d%02d.%s.", 59-i, tailnet), InNetworkMap: true,
			TailscaleIPs: []netip.Addr{netip.AddrFrom4([4]byte{100, 64, 1, byte(i)})},
		}
	}
	_, cands, _ := identifyDevice(t.Context(), n, config{Devices: true})
	if len(cands) != maxCandidates || cands[0].Name != "d00."+tailnet || cands[0].ID != "n59" {
		t.Fatalf("unbounded or unordered candidates: %d", len(cands))
	}
	raw, _ := json.Marshal(event{State: "ready", Candidates: cands[:1]})
	if string(raw) != `{"state":"ready","candidates":[{"id":"n59","name":"d00.example.ts.net","ip":"100.64.1.59"}]}` {
		t.Fatalf("unexpected wire form %s", raw)
	}
}

func TestDevicePin(t *testing.T) {
	n := deviceFake()
	id := n.device(t, granted())
	want := fmt.Sprintf("%x", sha256.Sum256([]byte("deck-device/"+tailnet+"/self/peer")))
	if id.ownerPin() != want {
		t.Fatal("device pin must bind tailnet, self and phone")
	}
	for _, mutate := range []func(*identity){
		func(o *identity) { o.tailnet = "other.ts.net" },
		func(o *identity) { o.node = "second" },
		func(o *identity) { o.phone = "reader" },
	} {
		other := id
		mutate(&other)
		if other.ownerPin() == want {
			t.Fatal("device pin ignored a binding")
		}
	}
	noPhone := granted()
	noPhone.Phone = ""
	if n.device(t, noPhone).ownerPin() != "" {
		t.Fatal("pin issued without a phone grant")
	}
}

func deviceRequest(host, remote string) *http.Request {
	r := incoming(host)
	r.RemoteAddr = remote + ":1234"
	return r
}

func TestDeviceInbound(t *testing.T) {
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
	seen := make(chan http.Header, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	})}
	go srv.Serve(ln)
	defer srv.Close()

	spoof := func(r *http.Request) {
		r.Header.Set("X-Hdeck-Phone", "1")
		r.Header["x-hdeck-phone"] = []string{"1"}
		r.Header.Set("X-Hdeck-Other", "spoofed")
		r.Header.Set("X-Hdeck-IPC", "spoofed")
	}
	pass := func(c config, remote string, phone bool) {
		t.Helper()
		n := deviceFake()
		r := deviceRequest(selfHost, remote)
		spoof(r)
		w := httptest.NewRecorder()
		n.device(t, c).inbound(path, "private").ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatalf("%s denied: %d", remote, w.Code)
		}
		h := <-seen
		var hdeck []string
		for k := range h {
			if hdeckHeader(k) {
				hdeck = append(hdeck, k)
			}
		}
		want := []string{"X-Hdeck-IPC"}
		if phone {
			want = append(want, "X-Hdeck-Phone")
		}
		if len(hdeck) != len(want) || h.Get("X-Hdeck-IPC") != "private" || (phone && h.Get("X-Hdeck-Phone") != "1") || (!phone && h.Get("X-Hdeck-Phone") != "") {
			t.Fatalf("%s: forwarded %v", remote, hdeck)
		}
	}
	pass(granted(), peerIP, true)
	pass(granted(), readerIP, false)
	readerAlsoPhone := granted()
	readerAlsoPhone.Phone = ""
	pass(readerAlsoPhone, readerIP, false)

	deny := func(t *testing.T, n *fakeNode, id identity, r *http.Request, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		id.inbound(path, "private").ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("got %d, want %d", w.Code, code)
		}
		select {
		case <-seen:
			t.Fatal("reached core")
		default:
		}
	}
	for name, c := range map[string]config{"discover only": {Devices: true}, "pinned only": {Devices: true, SelfID: "self", Tailnet: tailnet}} {
		t.Run(name, func(t *testing.T) {
			n := deviceFake()
			for _, ip := range []string{peerIP, readerIP, targetIP, otherIP} {
				deny(t, n, n.device(t, c), deviceRequest(selfHost, ip), 403)
			}
		})
	}
	for name, remote := range map[string]string{"same tag": otherIP, "target is outbound only": targetIP, "self": selfIP, "unknown": "100.64.0.99"} {
		t.Run(name, func(t *testing.T) {
			n := deviceFake()
			deny(t, n, n.device(t, granted()), deviceRequest(selfHost, remote), 403)
		})
	}
	t.Run("trailers", func(t *testing.T) {
		n := deviceFake()
		r := deviceRequest(selfHost, peerIP)
		r.Trailer = http.Header{"X-Hdeck-Phone": nil}
		deny(t, n, n.device(t, granted()), r, 400)
		r = deviceRequest(selfHost, readerIP)
		r.Header.Set("Trailer", "X-Hdeck-Phone")
		deny(t, n, n.device(t, granted()), r, 400)
	})
	for name, mutate := range map[string]func(*fakeNode){
		"phone expired":      func(n *fakeNode) { n.peer.Expired = true },
		"phone left map":     func(n *fakeNode) { n.peer.InNetworkMap = false },
		"phone removed":      func(n *fakeNode) { n.peer.ID = "replaced" },
		"phone shared in":    func(n *fakeNode) { n.peer.ShareeNode = true },
		"phone sharer":       func(n *fakeNode) { n.peerWho.Node.Sharer = 5 },
		"phone whois other":  func(n *fakeNode) { n.peerWho.Node.StableID = "other" },
		"phone whois expiry": func(n *fakeNode) { n.peerWho.Node.Expired = true },
		"phone other tailnet": func(n *fakeNode) {
			n.peer.DNSName = "phone.elsewhere.ts.net."
		},
		"duplicate ID":   func(n *fakeNode) { n.byID("other").ID = "peer" },
		"address moved":  func(n *fakeNode) { n.peer.TailscaleIPs = []netip.Addr{netip.MustParseAddr(otherIP)} },
		"self expired":   func(n *fakeNode) { n.st.Self.Expired = true },
		"self replaced":  func(n *fakeNode) { n.st.Self.ID = "new"; n.selfWho.Node.StableID = "new" },
		"self whois":     func(n *fakeNode) { n.selfWho.Node.StableID = "other" },
		"tailnet change": func(n *fakeNode) { n.st.CurrentTailnet.MagicDNSSuffix = "other.ts.net" },
		"self left map":  func(n *fakeNode) { n.st.Self.InNetworkMap = false },
	} {
		t.Run(name, func(t *testing.T) {
			n := deviceFake()
			id := n.device(t, granted())
			mutate(n)
			deny(t, n, id, deviceRequest(selfHost, peerIP), 403)
		})
	}
}

func TestDeviceConnect(t *testing.T) {
	try := func(n *fakeNode, c config, host string) (int, string) {
		t.Helper()
		var dialed string
		n.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = addr
			a, b := net.Pipe()
			b.Close()
			return a, nil
		}
		w := httptest.NewRecorder()
		n.device(t, c).connect(n, "").ServeHTTP(w, httptest.NewRequest("CONNECT", host+":443", nil))
		return w.Code, dialed
	}
	if _, dialed := try(deviceFake(), granted(), targetHost); dialed != targetIP+":443" {
		t.Fatalf("target not pinned: %q", dialed)
	}
	for name, host := range map[string]string{"phone is inbound only": peerHost, "reader is inbound only": readerHost, "same tag": otherHost} {
		if code, dialed := try(deviceFake(), granted(), host); code != 403 || dialed != "" {
			t.Errorf("%s: dialed %q", name, dialed)
		}
	}
	if code, dialed := try(deviceFake(), config{Devices: true}, targetHost); code != 403 || dialed != "" {
		t.Error("discovery dialed a target")
	}
	for name, mutate := range map[string]func(*fakeNode){
		"target expired":     func(n *fakeNode) { n.byID("target").Expired = true },
		"target renamed":     func(n *fakeNode) { n.byID("target").DNSName = "renamed.example.ts.net." },
		"name taken by peer": func(n *fakeNode) { n.byID("target").ID = "gone"; n.byID("other").DNSName = targetHost + "." },
		"target whois":       func(n *fakeNode) { n.who[targetIP].Node.StableID = "other" },
		"target sharer":      func(n *fakeNode) { n.who[targetIP].Node.Sharer = 5 },
		"self replaced":      func(n *fakeNode) { n.st.Self.ID = "new" },
	} {
		t.Run(name, func(t *testing.T) {
			n := deviceFake()
			id := n.device(t, granted())
			mutate(n)
			n.dial = func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("dialed")
				return nil, nil
			}
			w := httptest.NewRecorder()
			id.connect(n, "").ServeHTTP(w, httptest.NewRequest("CONNECT", targetHost+":443", nil))
			if w.Code != 403 {
				t.Fatalf("got %d", w.Code)
			}
		})
	}
}

func TestDeviceOwnerAndSelf(t *testing.T) {
	head := func(id identity, n *fakeNode, path string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodHead, path, nil)
		r.Header.Set("X-Hdeck-IPC", "fixture")
		w := httptest.NewRecorder()
		id.connect(n, "fixture").ServeHTTP(w, r)
		if w.Body.Len() != 0 {
			t.Fatal("body in HEAD response")
		}
		return w.Code
	}
	n := deviceFake()
	id := n.device(t, granted())
	if head(id, n, "/owner") != 204 || head(id, n, "/self") != 204 {
		t.Fatal("live phone grant refused")
	}
	if head(id, n, "/candidate/peer") != 204 || head(id, n, "/candidate/unlisted") != 403 {
		t.Fatal("exact device lookup failed")
	}
	n.st.Self.Online = false
	if head(id, n, "/self") != 403 || head(id, n, "/owner") != 403 || id.targetAddress(t.Context(), targetHost, "443") != "" {
		t.Fatal("trusted cached map while disconnected")
	}
	n.st.Self.Online = true
	n.st.BackendState = "Stopped"
	if head(id, n, "/owner") != 403 {
		t.Fatal("trusted stopped backend")
	}
	n.st.BackendState = "Running"
	if head(id, n, "/owner") != 204 {
		t.Fatal("did not recover")
	}
	n.peer.Expired = true
	if head(id, n, "/owner") != 403 || head(id, n, "/self") != 204 {
		t.Fatal("owner check ignored phone grant")
	}
	n.st.Self.ID = "new"
	if head(id, n, "/self") != 403 || head(id, n, "/owner") != 403 {
		t.Fatal("self check ignored a replaced node")
	}
	for _, c := range []config{{Devices: true}, {Devices: true, SelfID: "self", Tailnet: tailnet, Reader: "reader"}} {
		n := deviceFake()
		id := n.device(t, c)
		if head(id, n, "/owner") != 403 || head(id, n, "/self") != 204 {
			t.Fatal("owner granted without a phone")
		}
	}
	// Owner mode keeps its account check and gains /self.
	o := fake()
	oid := o.verified(t)
	if head(oid, o, "/self") != 204 || head(oid, o, "/owner") != 204 {
		t.Fatal("owner mode live checks failed")
	}
	o.selfWho.Node.Tags = []string{"tag:local"}
	if head(oid, o, "/self") != 403 {
		t.Fatal("owner mode accepted a tagged self")
	}
}

func TestDeviceServe(t *testing.T) {
	privateRunDir(t)
	n := deviceFake()
	n.dial = func(context.Context, string, string) (net.Conn, error) { return nil, os.ErrPermission }
	cfg := config{Devices: true, DialSocket: "run/dial"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan event, 1)
	done := make(chan string, 1)
	go func() { done <- run(ctx, cfg, func(e event) bool { ready <- e; return true }, n, n) }()
	select {
	case e := <-ready:
		want := event{State: "ready", URL: "https://" + selfHost, SelfID: "self", Tailnet: tailnet,
			Candidates: []candidate{{ID: "target", Name: targetHost, IP: targetIP}, {ID: "other", Name: otherHost, IP: otherIP}, {ID: "peer", Name: peerHost, IP: peerIP}, {ID: "reader", Name: readerHost, IP: readerIP}}}
		if !reflect.DeepEqual(e, want) {
			t.Fatalf("ready event %+v", e)
		}
	case reason := <-done:
		t.Fatal(reason)
	case <-time.After(3 * time.Second):
		t.Fatal("not ready")
	}
	cancel()
	<-done

	// A pinned node that no longer matches stops before serving anything.
	privateRunDir(t)
	cfg = granted()
	cfg.SelfID, cfg.DialSocket = "previous", "run/dial"
	if reason := run(t.Context(), cfg, func(event) bool { t.Fatal("emitted ready"); return false }, n, n); reason != "this Tailscale device changed, pair it again" {
		t.Fatalf("got %q", reason)
	}
}
