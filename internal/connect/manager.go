// Package connect owns this installation's optional network transport. Only
// the dedicated local console can change it or request another host's data.
package connect

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/jsonfile"
)

type Peer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type Selection struct {
	Grants
	Mode     string `json:"mode"`
	Share    bool   `json:"share"`
	Hostname string `json:"hostname"`
}

type settings struct {
	// Stored separately from client-supplied Selection. Never trust a pin supplied by the browser.
	Generation  string `json:"phone_generation,omitempty"`
	SystemOwner string `json:"system_owner,omitempty"`
	Selection
	HostID     string `json:"host_id"`
	Peers      []Peer `json:"peers"`
	Onboarding bool   `json:"onboarding"`
}

type progress struct {
	LocalID      string      `json:"local_id,omitempty"`
	LocalTailnet string      `json:"local_tailnet,omitempty"`
	Candidates   []Candidate `json:"candidates,omitempty"`
	ownerPin     string      // built-in only, never serialized by the console
	State        string      `json:"state"`
	URL          string      `json:"url"`
	LoginURL     string      `json:"login_url"`
	Error        string      `json:"error"`
}

type Status struct {
	settings
	progress
	Name            string `json:"name"`
	Helper          bool   `json:"helper"`
	CustomAvailable bool   `json:"custom_available"`
}

// Each activation owns its own listeners, outbound connections and cancellation.
// A late event from a retired activation cannot change the next one's status.
type activation struct {
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	transport http.RoundTripper
	mu        sync.Mutex
	progress
	dialSocket, key string
	verifyOwner     func() bool // set before reporting system listener readiness
}

func (a *activation) update(p progress) {
	a.mu.Lock()
	a.progress = p
	a.mu.Unlock()
}

func (a *activation) current() progress {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.progress
}

type Manager struct {
	mu                sync.Mutex
	cfg               config.Config
	dir, name, helper string
	settings          settings
	active            *activation
	pushDiagnostics   http.Handler
	// The remote handler has no access to the desktop mux, even over IPC.
	remote http.Handler
	legacy http.Handler
	lock   *os.File
}

func Home() string { return filepath.Join(config.Dir(), "connect") }

func customConfig(cfg config.Config) bool {
	return cfg.Bind != "127.0.0.1" || cfg.TLS.Enabled() || cfg.PublicURL != ""
}

var labelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var hostIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

func defaultLabel(name string) string {
	label := strings.ToLower(strings.Split(name, ".")[0])
	if !labelRE.MatchString(label) || len(label) > 57 {
		label = "host"
	}
	return "hdeck-" + label
}

func (m *Manager) validate(s Selection) error {
	if err := s.validateDevices(); err != nil {
		return err
	}
	switch s.Mode {
	case "local":
		if s.Share {
			return errors.New("local mode cannot share")
		}
	case "builtin", DeviceMode:
		if !labelRE.MatchString(s.Hostname) {
			return errors.New("choose a DNS label for this host")
		}
	case "system":
	case "custom":
		if !customConfig(m.cfg) {
			return errors.New("configure bind, TLS or public_url in config.json first, then restart")
		}
	default:
		return errors.New("unknown network mode")
	}
	return nil
}

func (m *Manager) save(s settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err = jsonfile.AtomicWrite(filepath.Join(m.dir, "network.json"), data, 0600); err != nil {
		return err
	}
	m.settings = s
	return nil
}

func openManager(cfg config.Config, dir string) (*Manager, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0700 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("connect directory must be a private directory (0700)")
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another Harness Deck process owns this network state")
	}
	name, _ := os.Hostname()
	m := &Manager{cfg: cfg, dir: dir, name: name, helper: helperPath(), lock: f}
	data, err := os.ReadFile(filepath.Join(dir, "network.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		var id [16]byte
		rand.Read(id[:])
		s := settings{HostID: hex.EncodeToString(id[:]), Selection: Selection{Mode: "local", Hostname: defaultLabel(name)}, Peers: []Peer{}}
		_, e := os.Stat(config.Path())
		s.Onboarding = errors.Is(e, os.ErrNotExist)
		if customConfig(cfg) {
			s.Mode = "custom"
			s.Share = true
			s.Onboarding = false
		}
		err = m.save(s)
	case err == nil:
		err = json.Unmarshal(data, &m.settings)
		if err == nil && !hostIDRE.MatchString(m.settings.HostID) {
			err = errors.New("invalid network identity")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return m, nil
}

func (m *Manager) status() Status {
	m.mu.Lock()
	a := m.active
	st := Status{settings: m.settings, progress: a.current(), Name: m.name, Helper: m.helper != "", CustomAvailable: customConfig(m.cfg)}
	m.mu.Unlock()
	st.Generation = ""
	if st.Mode == DeviceMode && st.State == "ready" && !a.helperCurrent("self") {
		st.progress = progress{State: "error", Error: "cannot verify this device and tailnet, reconnect and verify grants"}
	}
	return st
}

func (m *Manager) stop() {
	if m.active != nil {
		m.active.cancel()
		<-m.active.done
	}
}

func (m *Manager) activate() {
	ctx, cancel := context.WithCancel(context.Background())
	a := &activation{ctx: ctx, cancel: cancel, done: make(chan struct{}), progress: progress{State: "starting"}}
	a.transport = &http.Transport{DialContext: a.dial, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	m.active = a
	sel, owner := m.settings.Selection, m.settings.SystemOwner
	go func() {
		defer close(a.done)
		var err error
		if err = m.validate(sel); err == nil {
			switch sel.Mode {
			case "builtin", DeviceMode:
				err = m.builtin(a, sel)
			case "system":
				err = m.system(a, sel, owner)
			case "custom":
				err = m.custom(a)
			case "local":
				a.update(progress{State: "ready"})
			}
		}
		if err != nil && ctx.Err() == nil {
			a.update(progress{State: "error", Error: err.Error()})
			cancel()
		}
	}()
}

func (m *Manager) change(s Selection, dismiss, forget bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.settings
	next.Onboarding = false
	if dismiss {
		return m.save(next)
	}
	if forget {
		if UsesHelper(next.Mode) {
			return errors.New("disable built-in Tailscale before forgetting its identity")
		}
		// This directory belongs exclusively to our embedded node.
		return os.RemoveAll(filepath.Join(m.dir, "tsnet"))
	}
	if s.Hostname == "" || !UsesHelper(s.Mode) {
		s.Hostname = next.Hostname
	}
	if s.Mode == "custom" {
		s.Share = true
	}
	if err := m.validate(s); err != nil {
		return err
	}
	if UsesHelper(s.Mode) && m.helper == "" {
		return errors.New("helper missing: install the full Harness Deck package")
	}
	if err := m.prepareDevices(&next, s); err != nil {
		return err
	}
	next.SystemOwner = ""
	if s.Mode == "system" && s.Share {
		// Only an explicit switch can authorize the current system account.
		bin, err := systemCLI()
		if err != nil {
			return err
		}
		st, err := systemStatus(context.Background(), bin)
		if err != nil {
			return err
		}
		next.SystemOwner = st.ownerPin()
		if next.SystemOwner == "" {
			return errors.New("cannot identify this Tailscale device and tailnet")
		}
	}
	next.Selection = s
	// Save before stopping. On a crash the next launch adopts the selection.
	// A failed activation stays closed rather than reviving a retired listener.
	if err := m.save(next); err != nil {
		return err
	}
	m.stop()
	m.activate()
	return nil
}

func (m *Manager) custom(a *activation) error {
	srv := newServer(m.legacy)
	ln, err := net.Listen("tcp", net.JoinHostPort(m.cfg.Bind, fmt.Sprint(m.cfg.Port)))
	if err != nil {
		return fmt.Errorf("custom listener: %w", err)
	}
	defer ln.Close()
	stop := context.AfterFunc(a.ctx, func() { srv.Close() })
	defer stop()
	a.update(progress{State: "ready", URL: m.cfg.BaseURL()})
	if m.cfg.TLS.Enabled() {
		return srv.ServeTLS(ln, config.Expand(m.cfg.TLS.Cert), config.Expand(m.cfg.TLS.Key))
	}
	return srv.Serve(ln)
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
}

// ConsoleURL is always loopback. A pre-existing custom listener may need
// the entire configured port, so its separate console uses a discovered port.
func ConsoleURL() string {
	data, err := os.ReadFile(filepath.Join(Home(), "port"))
	if err != nil {
		return ""
	}
	var port int
	if json.Unmarshal(data, &port) != nil || port < 1 || port > 65535 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// Sharing returns the current owner-only listener lifetime and opaque identity.
// The sender requests a live owner check before contacting Apple.
type Sharing func(verify bool) (context.Context, string)

func (m *Manager) sharing(verify bool) (context.Context, string) {
	m.mu.Lock()
	a, sel, owner, gen := m.active, m.settings.Selection, m.settings.SystemOwner, m.settings.Generation
	m.mu.Unlock()
	if a == nil || !sel.Share || a.ctx.Err() != nil {
		return nil, ""
	}
	p := a.current()
	if p.State != "ready" || p.URL == "" {
		return nil, ""
	}
	switch sel.Mode {
	case "system":
		if owner == "" {
			return nil, ""
		}
		if verify && (a.verifyOwner == nil || !a.verifyOwner()) {
			return nil, ""
		}
	case "builtin", DeviceMode:
		if sel.Mode == DeviceMode && (sel.Phone == "" || !hostIDRE.MatchString(gen)) {
			return nil, ""
		}
		owner = p.ownerPin
		if owner == "" || (verify && !a.helperCurrent("owner")) {
			return nil, ""
		}
	default:
		return nil, ""
	}
	return a.ctx, fmt.Sprintf("%x", sha256.Sum256([]byte(sel.Mode+"|"+owner+"|"+p.URL+gen)))
}

func Serve(cfg config.Config, legacy http.Handler, api func(string, string) http.Handler) error {
	return ServeWithSharing(cfg, legacy, nil, func(id, name string, _ Sharing) http.Handler { return api(id, name) })
}

func ServeWithSharing(cfg config.Config, legacy, diagnostics http.Handler, api func(string, string, Sharing) http.Handler) error {
	m, err := openManager(cfg, Home())
	if err != nil {
		return err
	}
	defer m.lock.Close()
	port := cfg.Port
	if customConfig(cfg) {
		port = 0
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
	if err != nil {
		return err
	}
	defer ln.Close()
	port = ln.Addr().(*net.TCPAddr).Port
	m.remote = api(m.settings.HostID, m.name, m.sharing)
	m.legacy = legacy
	m.pushDiagnostics = diagnostics
	addrFile := filepath.Join(m.dir, "port")
	if err := jsonfile.AtomicWrite(addrFile, []byte(fmt.Sprint(port)), 0600); err != nil {
		return err
	}
	defer os.Remove(addrFile)
	fmt.Printf("harness-deck · local dashboard http://%s\n", ln.Addr())
	m.mu.Lock()
	m.activate()
	m.mu.Unlock()
	defer m.stop()
	return newServer(m.console(ln.Addr().String())).Serve(ln)
}
