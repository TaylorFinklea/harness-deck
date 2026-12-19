package main

import (
	"cmp"
	"context"
	"net"
	"net/netip"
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
			if c.Devices {
				id, cands, reason := identifyDevice(ctx, lc, c)
				if reason != "" {
					return reason
				}
				return serve(ctx, c, send, s, id, cands)
			}
			id, ok := identify(ctx, lc, st)
			if !ok {
				return "cannot verify Tailscale node owner"
			}
			if c.Share && (st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled || !slices.Contains(st.CertDomains, id.host)) {
				return "enable MagicDNS and HTTPS for this Tailscale node"
			}
			return serve(ctx, c, send, s, id, nil)
		}
	}
}

type identity struct {
	lc    localAPI
	host  string
	addr  string
	node  tailcfg.StableNodeID
	owner tailcfg.UserID

	// Device mode only. Every grant is an exact stable node ID.
	devices               bool
	tailnet               string
	phone, reader, target tailcfg.StableNodeID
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

const maxCandidates = 50

// Device mode trusts only explicitly granted stable node IDs, never a user,
// a tag, or a name. Tags may be shared by many devices the ACL lets through.
// It verifies this node from a fresh read of the live map, not from Up.
func identifyDevice(ctx context.Context, lc localAPI, c config) (identity, []candidate, string) {
	st, err := lc.Status(ctx)
	if err != nil || st == nil || st.Self == nil || st.CurrentTailnet == nil || len(st.TailscaleIPs) == 0 {
		return identity{}, nil, "cannot verify this Tailscale device"
	}
	id := identity{
		lc: lc, host: strings.TrimSuffix(st.Self.DNSName, "."), addr: st.TailscaleIPs[0].String(),
		node: st.Self.ID, devices: true, tailnet: st.CurrentTailnet.MagicDNSSuffix,
		phone: tailcfg.StableNodeID(c.Phone), reader: tailcfg.StableNodeID(c.Reader), target: tailcfg.StableNodeID(c.Target),
	}
	if !stableID(string(id.node)) || !tailHost(id.tailnet) || !id.inTailnet(id.host) || !id.selfIn(st) || !id.selfWho(ctx) {
		return identity{}, nil, "cannot verify this Tailscale device"
	}
	if c.SelfID != "" && (string(id.node) != c.SelfID || id.tailnet != c.Tailnet) {
		return identity{}, nil, "this Tailscale device changed, pair it again"
	}
	if c.Share && (!st.CurrentTailnet.MagicDNSEnabled || !slices.Contains(st.CertDomains, id.host)) {
		return identity{}, nil, "enable MagicDNS and HTTPS for this Tailscale node"
	}
	return id, id.candidates(st), ""
}

// A name belongs to this tailnet only as a strict subdomain of its suffix.
func (id identity) inTailnet(name string) bool {
	name = strings.TrimSuffix(name, ".")
	return id.tailnet != "" && tailHost(name) && strings.HasSuffix(strings.ToLower(name), "."+strings.ToLower(id.tailnet))
}

func (id identity) selfIn(st *ipnstate.Status) bool {
	self := st.Self
	return st.BackendState == "Running" && self != nil && self.Online && strings.TrimSuffix(self.DNSName, ".") == id.host && self.ID != "" && self.ID == id.node && self.InNetworkMap && !self.Expired && !self.ShareeNode &&
		st.CurrentTailnet != nil && st.CurrentTailnet.MagicDNSSuffix == id.tailnet &&
		len(st.TailscaleIPs) != 0 && st.TailscaleIPs[0].String() == id.addr && tsaddr.IsTailscaleIP(st.TailscaleIPs[0])
}

func (id identity) selfWho(ctx context.Context) bool {
	ip, err := netip.ParseAddr(id.addr)
	return err == nil && id.deviceWho(ctx, ip, id.node)
}

func (id identity) deviceWho(ctx context.Context, ip netip.Addr, want tailcfg.StableNodeID) bool {
	if want == "" || !tsaddr.IsTailscaleIP(ip) {
		return false
	}
	w, err := id.lc.WhoIs(ctx, ip.String())
	return err == nil && w != nil && w.Node != nil && w.Node.StableID == want && !w.Node.Expired && w.Node.Sharer.IsZero()
}

// Read the live map, then confirm this node is still the verified one.
func (id identity) liveSelf(ctx context.Context) (*ipnstate.Status, bool) {
	st, err := id.lc.Status(ctx)
	if err != nil || st == nil || !id.selfIn(st) || !id.selfWho(ctx) {
		return nil, false
	}
	return st, true
}

// The one live, current, non-shared peer with exactly this stable ID.
func (id identity) peerIn(st *ipnstate.Status, want tailcfg.StableNodeID) *ipnstate.PeerStatus {
	if want == "" || want == id.node {
		return nil
	}
	var found *ipnstate.PeerStatus
	for _, p := range st.Peer {
		if p != nil && p.ID == want {
			if found != nil {
				return nil
			}
			found = p
		}
	}
	if found == nil || !found.InNetworkMap || found.Expired || found.ShareeNode || !id.inTailnet(found.DNSName) {
		return nil
	}
	return found
}

// grantLive reports whether a granted peer is live; with a valid ip it
// also requires that address to belong to that exact peer.
func (id identity) grantLive(ctx context.Context, st *ipnstate.Status, want tailcfg.StableNodeID, ip netip.Addr) bool {
	p := id.peerIn(st, want)
	if p == nil {
		return false
	}
	for _, a := range p.TailscaleIPs {
		if (!ip.IsValid() || a == ip) && id.deviceWho(ctx, a, want) {
			return true
		}
	}
	return false
}

// Admit only the reader or the phone, rechecked live on every request.
func (id identity) admitDevice(ctx context.Context, remote string) (phone, ok bool) {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false, false
	}
	st, ok := id.liveSelf(ctx)
	if !ok {
		return false, false
	}
	ip := ap.Addr().Unmap()
	if id.grantLive(ctx, st, id.phone, ip) {
		return true, true
	}
	return false, id.grantLive(ctx, st, id.reader, ip)
}

// Outbound goes only to the target, by its live name and address.
func (id identity) targetAddress(ctx context.Context, host, port string) string {
	st, ok := id.liveSelf(ctx)
	if !ok {
		return ""
	}
	p := id.peerIn(st, id.target)
	if p == nil || !strings.EqualFold(strings.TrimSuffix(p.DNSName, "."), host) {
		return ""
	}
	for _, ip := range p.TailscaleIPs {
		if id.deviceWho(ctx, ip, id.target) {
			return net.JoinHostPort(ip.String(), port)
		}
	}
	return ""
}

// Candidates are names and addresses only: what the core needs to offer a
// choice of device to grant. They grant nothing by themselves.
func (id identity) candidates(st *ipnstate.Status) []candidate {
	var out []candidate
	for _, p := range st.Peer {
		if p == nil || p.ID == id.node || !stableID(string(p.ID)) || !p.InNetworkMap || p.Expired || p.ShareeNode || !id.inTailnet(p.DNSName) {
			continue
		}
		var ip netip.Addr
		for _, a := range p.TailscaleIPs {
			if tsaddr.IsTailscaleIP(a) && (!ip.IsValid() || a.Is4() && !ip.Is4()) {
				ip = a
			}
		}
		if ip.IsValid() {
			out = append(out, candidate{ID: string(p.ID), Name: strings.TrimSuffix(p.DNSName, "."), IP: ip.String()})
		}
	}
	slices.SortFunc(out, func(a, b candidate) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	if len(out) > maxCandidates {
		out = out[:maxCandidates]
	}
	return out
}
