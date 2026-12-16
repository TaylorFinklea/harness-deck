package main

import (
	"context"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/util/dnsname"
)

type localAPI interface {
	Status(context.Context) (*ipnstate.Status, error)
	StatusWithoutPeers(context.Context) (*ipnstate.Status, error)
	WhoIs(context.Context, string) (*apitype.WhoIsResponse, error)
}

type network interface {
	Up(context.Context) (*ipnstate.Status, error)
	ListenTLS(string, string) (net.Listener, error)
	Dial(context.Context, string, string) (net.Conn, error)
}

func launch(ctx context.Context, c config, send emit) string {
	// Logf and UserLogf alone don't suppress tsnet's own logtail sink.
	if buildfeatures.HasLogTail {
		return "helper requires a build with ts_omit_logtail"
	}
	if !privateDir(c.StateDir) || !privateDir(filepath.Dir(c.DialSocket)) ||
		(c.Share && !privateCore(c.CoreSocket)) {
		return "private directory or socket unavailable"
	}
	discard := func(string, ...any) {}
	s := &tsnet.Server{Dir: c.StateDir, Hostname: c.Hostname, Logf: discard, UserLogf: discard}
	lc, err := s.LocalClient()
	if err != nil {
		return "cannot start Tailscale"
	}
	defer s.Close()
	return run(ctx, c, send, s, lc)
}

func run(ctx context.Context, c config, send emit, s network, lc localAPI) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	up := make(chan *ipnstate.Status, 1)
	go func() {
		st, err := s.Up(ctx)
		if err != nil {
			st = nil
		}
		up <- st
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last string
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-tick.C:
			st, err := lc.StatusWithoutPeers(ctx)
			if err != nil || st == nil {
				return "cannot read Tailscale login state"
			}
			if raw := st.AuthURL; raw != "" && raw != last {
				u, err := url.Parse(raw)
				if err != nil || u.Scheme != "https" || u.Host != "login.tailscale.com" || u.User != nil || len(u.Path) < 2 {
					return "invalid Tailscale login address"
				}
				if !send(event{State: "login", LoginURL: raw}) {
					return "parent pipe unavailable"
				}
				last = raw
			}
		case st := <-up:
			if st == nil {
				return "Tailscale connection failed"
			}
			id, ok := identify(ctx, lc, st)
			if !ok {
				return "cannot verify Tailscale node owner"
			}
			if c.Share && (st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled || !slices.Contains(st.CertDomains, id.host)) {
				return "enable MagicDNS and HTTPS for this Tailscale node"
			}
			return serve(ctx, c, send, s, id)
		}
	}
}

type identity struct {
	lc    localAPI
	host  string
	addr  string
	node  tailcfg.StableNodeID
	owner tailcfg.UserID
}

func tailHost(host string) bool {
	return !strings.HasPrefix(host, ".") && strings.HasSuffix(host, ".ts.net") && dnsname.ValidHostname(host) == nil
}

func identify(ctx context.Context, lc localAPI, st *ipnstate.Status) (identity, bool) {
	self := st.Self
	if self == nil || self.IsTagged() || self.Expired || self.UserID.IsZero() || self.ID == "" ||
		len(st.TailscaleIPs) == 0 || !tsaddr.IsTailscaleIP(st.TailscaleIPs[0]) {
		return identity{}, false
	}
	id := identity{lc: lc, host: strings.TrimSuffix(self.DNSName, "."), addr: st.TailscaleIPs[0].String(), node: self.ID, owner: self.UserID}
	return id, tailHost(id.host) && id.owns(ctx, id.addr, id.node)
}

// Pin the local node and numeric user ID for this process. Recheck both
// endpoints on every request, including requests on reused connections.
// The tsnet listener separately enforces the tailnet packet filter.
func (id identity) owns(ctx context.Context, addr string, node tailcfg.StableNodeID) bool {
	w, err := id.lc.WhoIs(ctx, addr)
	return err == nil && w != nil && w.Node != nil && w.UserProfile != nil &&
		!id.owner.IsZero() && w.UserProfile.ID == id.owner && w.Node.User == id.owner &&
		!w.Node.IsTagged() && !w.Node.Expired && w.Node.Sharer.IsZero() && w.Node.StableID != "" &&
		(node == "" || node == w.Node.StableID)
}

// Resolve only through the live peer map. Passing an unknown DNS name to
// tsnet.Dial directly can fall through to ordinary DNS and the host network.
// Pairing and TLS authentication of the requested name belong to the core.
func (id identity) peerAddress(ctx context.Context, host, port string) string {
	st, err := id.lc.Status(ctx)
	if err != nil || st == nil || !id.owns(ctx, id.addr, id.node) {
		return ""
	}
	for _, p := range st.Peer {
		if p == nil || !p.InNetworkMap || p.Expired || p.IsTagged() || p.UserID != id.owner ||
			p.ID == "" || p.ID == id.node || !strings.EqualFold(strings.TrimSuffix(p.DNSName, "."), host) {
			continue
		}
		for _, ip := range p.TailscaleIPs {
			if tsaddr.IsTailscaleIP(ip) && id.owns(ctx, ip.String(), p.ID) {
				return net.JoinHostPort(ip.String(), port)
			}
		}
	}
	return ""
}
