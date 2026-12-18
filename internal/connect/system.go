package connect

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

func systemCLI() (string, error) {
	if bin, err := exec.LookPath("tailscale"); err == nil {
		return bin, nil
	}
	for _, p := range []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale", "/usr/bin/tailscale"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", errors.New("system Tailscale CLI unavailable")
}

type machine struct {
	BackendState   string
	MagicDNSSuffix string
	Peer           map[string]struct {
		UserID                int64
		DNSName               string
		Tags                  []string
		TailscaleIPs          []netip.Addr
		InNetworkMap, Expired bool
	}
	Self struct {
		ID           string
		Expired      bool
		UserID       int64
		DNSName      string
		Tags         []string
		TailscaleIPs []netip.Addr
	}
}
type who struct {
	Node struct {
		User, Sharer int64
		Expired      bool
		Tags         []string
	}
	UserProfile struct{ ID int64 }
}

func (w who) belongsTo(owner int64) bool {
	return owner > 0 && w.Node.User == owner && w.UserProfile.ID == owner && len(w.Node.Tags) == 0 && w.Node.Sharer == 0 && !w.Node.Expired
}

func systemStatus(ctx context.Context, bin string) (machine, error) {
	st, err := readSystemStatus(ctx, bin)
	if err != nil {
		return st, err
	}
	if !st.personal() {
		return st, errors.New("sign into system Tailscale with a personal, untagged device")
	}
	return st, nil
}

func (st machine) personal() bool {
	return st.BackendState == "Running" && st.Self.UserID > 0 && len(st.Self.Tags) == 0 && !st.Self.Expired
}

// Distinguish a failed CLI lookup from a successful status that revokes sharing.
func readSystemStatus(ctx context.Context, bin string) (machine, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var st machine
	data, err := exec.CommandContext(ctx, bin, "status", "--json").Output()
	if err != nil || json.Unmarshal(data, &st) != nil {
		return machine{}, errors.New("could not read system Tailscale status")
	}
	return st, nil
}

// Bind a sharing choice to the specific untagged user, tailnet and device.
// An account switch or a new node requires explicit reauthorization.
func (st machine) ownerPin() string {
	if !st.personal() || st.Self.ID == "" || st.MagicDNSSuffix == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s/%s", st.Self.UserID, st.Self.ID, st.MagicDNSSuffix))))
}

const ownerChanged = "system Tailscale account or device changed, verify the account before authorizing sharing again"

// Invalidate this activation, including its listener and in-flight requests.
// A retired activation never has access to a replacement activation's state.
func (a *activation) checkSystemOwner(st machine, approved, dns string) bool {
	if approved != "" && st.ownerPin() == approved && st.Self.DNSName == dns {
		return true
	}
	a.update(progress{State: "error", Error: ownerChanged})
	a.cancel()
	return false
}

func (m *Manager) system(a *activation, s Selection, approved string) error {
	bin, err := systemCLI()
	if err != nil {
		return err
	}
	initial, err := systemStatus(a.ctx, bin)
	if err != nil {
		return err
	}
	if !s.Share {
		a.update(progress{State: "ready"})
		return nil
	}
	if approved == "" || initial.ownerPin() != approved {
		return errors.New(ownerChanged)
	}
	host := strings.TrimSuffix(initial.Self.DNSName, ".")
	if _, err = peerURL("https://" + host); err != nil {
		return errors.New("enable MagicDNS for system Tailscale")
	}
	var ip netip.Addr
	for _, addr := range initial.Self.TailscaleIPs {
		if addr.Is4() && isTailIP(addr) {
			ip = addr
			break
		}
	}
	if !ip.IsValid() {
		return errors.New("system Tailscale has no local tailnet IPv4 address")
	}
	port := "7420"
	address := net.JoinHostPort(host, port)
	ln, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), port))
	if err != nil {
		return errors.New("cannot listen on the machine's Tailscale address")
	}
	defer ln.Close()
	var mutex sync.Mutex
	var cached *tls.Certificate
	certificate := func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
		mutex.Lock()
		defer mutex.Unlock()
		if cached != nil && time.Until(cached.Leaf.NotAfter) > 7*24*time.Hour {
			return cached, nil
		}
		ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
		defer cancel()
		pem, err := exec.CommandContext(ctx, bin, "cert", "--cert-file", "-", "--key-file", "-", host).Output()
		pair, bad := tls.X509KeyPair(pem, pem)
		if err != nil || bad != nil || pair.Leaf == nil || pair.Leaf.VerifyHostname(host) != nil || time.Until(pair.Leaf.NotAfter) <= 0 {
			return nil, errors.New("could not obtain an HTTPS certificate from system Tailscale")
		}
		cached = &pair
		return cached, nil
	}
	if _, err = certificate(nil); err != nil {
		return err
	}
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !isTailIP(addr.Addr()) || r.Host != address {
			http.Error(w, "invalid peer", 403)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		st, err := readSystemStatus(ctx, bin)
		if err != nil || !a.checkSystemOwner(st, approved, initial.Self.DNSName) {
			http.Error(w, "host identity changed", 403)
			return
		}
		data, err := exec.CommandContext(ctx, bin, "whois", "--json", "--proto=tcp", addr.String()).Output()
		var caller who
		if err != nil || json.Unmarshal(data, &caller) != nil || !caller.belongsTo(st.Self.UserID) {
			http.Error(w, "owner verification failed", 403)
			return
		}
		m.remote.ServeHTTP(w, r)
	}))
	srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certificate}
	stop := context.AfterFunc(a.ctx, func() { srv.Close() })
	defer stop()
	a.verifyOwner = func() bool {
		st, err := readSystemStatus(a.ctx, bin)
		return err == nil && a.checkSystemOwner(st, approved, initial.Self.DNSName)
	}
	a.update(progress{State: "ready", URL: fmt.Sprintf("https://%s", address)})
	return srv.ServeTLS(ln, "", "")
}
