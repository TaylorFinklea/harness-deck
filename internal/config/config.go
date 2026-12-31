// Package config loads harness-deck's settings: where reports live, which
// project roots to scan, and how to notify on responses. The config file is
// JSON at ~/.config/harness-deck/config.json; every field has a sensible
// default, so harness-deck runs with no config file at all.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/notify"
)

// Config is the harness-deck runtime configuration.
type Config struct {
	Archify struct {
		AutoImport bool `json:"auto_import"`
	} `json:"archify"`
	// CentralDir is the catch-all reports directory scanned for
	// <project>/<run>/report.json.
	CentralDir string `json:"central_dir"`
	// Projects are project roots; each is scanned for .harness/<run>/report.json.
	Projects []string `json:"projects"`
	// ScanRoots are directories searched (depth-1) for project roots: a
	// direct child holding one of ProjectMarkers is a discovered project.
	ScanRoots []string `json:"scan_roots"`
	// ProjectMarkers are the paths (relative to a candidate directory, with
	// / separators) whose presence marks a scan-root child as a project. A
	// marker may name a directory or a file. Default [".docs/ai"]; set e.g.
	// [".docs/ai", ".beads"] or ["go.mod"] to match your own conventions.
	ProjectMarkers []string `json:"project_markers,omitempty"`
	// NotifyCommand runs when a response is recorded (Phase 4). The report
	// directory is appended as a final argument. Empty disables notification.
	NotifyCommand string `json:"notify_command"`
	// Port is the local HTTP port for `harness-deck serve`.
	Port int `json:"port"`
	// Bind is the interface the server listens on. Default "127.0.0.1" keeps
	// the dashboard private to the local machine; set "0.0.0.0" or a specific
	// interface address (e.g. a Tailscale IP) to make it reachable from a phone.
	Bind string `json:"bind"`
	// TLS holds optional cert + key paths. When both are set the server
	// listens with HTTPS, which is required for iOS web push notifications.
	// Generate certs once with `tailscale cert <hostname>`.
	TLS TLSConfig `json:"tls"`
	// PublicURL is the externally-reachable base URL of the dashboard,
	// e.g. "https://your-mac.your-tailnet.ts.net:7420". Used by notification
	// fan-out (Slack/Discord/webhook) to build clickable links to reports.
	// Empty falls back to best-effort construction from Bind + Port + TLS;
	// that fallback works for localhost but produces "0.0.0.0:7420" for
	// 0.0.0.0 binds — links won't resolve externally, set this explicitly.
	PublicURL string `json:"public_url,omitempty"`
	// PushSubject is the contact URL or mailto: embedded in Web Push VAPID
	// JWTs (RFC 8292 "sub"). Push services may use it to reach the operator.
	// Apple's push service rejects malformed values — use an https:// URL or
	// a mailto: with a real public TLD. Empty falls back to the harness-deck
	// repo URL; forks should set their own.
	PushSubject string `json:"push_subject,omitempty"`
	// Notifications are fan-out destinations (Slack / Discord / generic
	// webhook) fired alongside Web Push whenever a new ask appears.
	// Validation happens at Load time; a malformed entry is fatal so
	// misconfig surfaces immediately rather than silently dropping
	// notifications later.
	Notifications []notify.Destination `json:"notifications,omitempty"`
	// TrustedNetworks lists the CIDR ranges whose clients may use the
	// dashboard when it is bound beyond loopback. Loopback and this
	// machine's own addresses are always trusted. Empty means
	// DefaultTrustedNetworks (the Tailscale ranges) — so "bind": "0.0.0.0"
	// exposes the dashboard to the tailnet, not to the café Wi-Fi. Add a LAN
	// range (e.g. "192.168.1.0/24") to opt that network in.
	TrustedNetworks []string `json:"trusted_networks,omitempty"`
	// AllowedHosts lists extra Host header names that refer to this machine
	// (e.g. a custom DNS name). IP literals, localhost, *.ts.net names, the
	// machine's hostname and public_url's host are always allowed; any other
	// name is refused as a DNS-rebinding defense.
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
	// Usage configures the footer usage monitors (CodexBar-style). Opt-in:
	// nothing reads credentials or hits the network unless a provider is
	// listed in Usage.Providers.
	Usage UsageConfig `json:"usage,omitempty"`
	// Agents drives the herdr mobile-inbox feature. Opt-in: nothing shells
	// out to herdr unless Agents.Enabled is true.
	Agents AgentsConfig `json:"agents,omitempty"`
	// Beads gates the read-only Backlog view over `bd` (beads) issues. Opt-in:
	// the dashboard shells `bd` and shows the view only when Beads.Enabled.
	Beads BeadsConfig `json:"beads,omitempty"`
	// Alerts configures the Alerts view: where alert files live and which
	// fixer commands may be started when the user leaves an instruction.
	Alerts AlertsConfig `json:"alerts,omitempty"`
	// Thread is the page that puts boards, reports and pinned conversations of chosen
	// projects together, on its own port of this computer. Off by default.
	Thread ThreadConfig `json:"thread,omitzero"`
}

// AlertsConfig drives the Alerts view. The store itself is always on (it is
// just files); Fixers are opt-in — with none configured an instruction waits
// in the alert's mailbox for an agent to pick it up.
type AlertsConfig struct {
	// Dir is the alerts store. Default "~/.harness/alerts".
	Dir string `json:"dir,omitempty"`
	// Fixers start an agent when the user leaves an instruction on a
	// matching alert. First match wins.
	Fixers []alerts.Fixer `json:"fixers,omitempty"`
}

// AlertsDir is the expanded alerts store directory.
func (c Config) AlertsDir() string {
	if c.Alerts.Dir == "" {
		return Expand("~/.harness/alerts")
	}
	return Expand(c.Alerts.Dir)
}

// ThreadConfig gates Thread. While it is off there is no listener, file or button.
type ThreadConfig struct {
	Enabled bool `json:"enabled,omitempty"`
	// Dir is Thread's private folder. Default ~/.harness/thread.
	Dir string `json:"dir,omitempty"`
}

// ThreadDir is Thread's expanded private folder.
func (c Config) ThreadDir() string {
	if c.Thread.Dir == "" {
		return Expand("~/.harness/thread")
	}
	return Expand(c.Thread.Dir)
}

// BeadsConfig gates the read-only Backlog view. Fully opt-in: with Enabled
// false (the default) nothing shells `bd` and the view is not registered.
type BeadsConfig struct {
	// Enabled turns the Backlog view on. Requires the `bd` binary on PATH.
	Enabled bool `json:"enabled,omitempty"`
	// RefreshSec is the poll cadence in seconds for re-reading `bd` across the
	// discovered repos. Default 15 when <= 0.
	RefreshSec int `json:"refresh_sec,omitempty"`
	// Writable enables mutations (claim/close/create) from the Backlog view.
	// Off by default so the view stays read-only even when Enabled. Restart to
	// apply.
	Writable bool `json:"writable,omitempty"`
}

// UsageConfig drives the footer usage indicators. It is fully opt-in: an empty
// Providers list means the feature is off.
type UsageConfig struct {
	// Providers lists the tools to monitor, in footer order. Known ids:
	// "codex", "openrouter", "claude-code", "copilot", "opencode". Several
	// touch credentials (Keychain) or the network, so listing is the consent.
	Providers []string `json:"providers,omitempty"`
	// OpenRouterKey authenticates the OpenRouter usage GET; falls back to the
	// OPENROUTER_API_KEY environment variable when empty.
	OpenRouterKey string `json:"openrouter_key,omitempty"`
	// OpenCodeCookie is deprecated and unused. opencode usage now reads
	// `opencode stats` locally — no cookie is needed. This field is kept so
	// existing config files still parse without error.
	OpenCodeCookie string `json:"opencode_cookie,omitempty"`
	// OpenCodeWorkspaceID is deprecated and unused. opencode usage now reads
	// `opencode stats` locally. This field is kept so existing configs parse.
	OpenCodeWorkspaceID string `json:"opencode_workspace_id,omitempty"`
	// OpenCodeDays is the rolling window in days for the opencode spend tile
	// (reads `opencode stats --days N`). Default 7.
	OpenCodeDays int `json:"opencode_days,omitempty"`
	// OpenCodeEnabled is a feature flag for the opencode tile, off by default.
	// `opencode stats` only sees local TUI sessions, so the tile reads $0 for
	// anyone whose real spend runs through the opencode-go/Zen cloud plan. Even
	// with "opencode" in Providers, the tile stays hidden unless this is true.
	// Set it on to revisit once a cloud-usage source lands. See decisions.md.
	OpenCodeEnabled bool `json:"opencode_enabled,omitempty"`
	// RefreshSec is the poll cadence in seconds (default 60). HTTP providers
	// count against their service's rate limits, so keep it sane.
	RefreshSec int `json:"refresh_sec,omitempty"`
}

// AgentsConfig drives the herdr mobile-inbox feature. Opt-in: nothing shells
// out to herdr unless Enabled. RefreshSec is the herdr poll cadence (default
// 2s, matching the report watcher) when zero.
type AgentsConfig struct {
	// Enabled turns on herdr agent polling, the /api/agents channel, and
	// block→push. Off by default — the dashboard never touches herdr otherwise.
	Enabled bool `json:"enabled,omitempty"`
	// RefreshSec is the herdr poll cadence in seconds (default 2 when zero).
	RefreshSec int `json:"refresh_sec,omitempty"`
}

// TLSConfig points at the cert + key files used when HTTPS is enabled.
type TLSConfig struct {
	Cert string `json:"cert"`
	Key  string `json:"key"`
}

// Enabled reports whether TLS is configured.
func (t TLSConfig) Enabled() bool { return t.Cert != "" && t.Key != "" }

// Default returns the configuration used when no config file is present.
func Default() Config {
	return Config{
		CentralDir:     "~/.harness/reports",
		Port:           7420,
		Bind:           "127.0.0.1",
		ProjectMarkers: []string{".docs/ai"},
	}
}

// Path is the config file location. The HARNESS_DECK_CONFIG env var overrides
// it; a leading ~ in the override is expanded to the user's home directory.
// An absolute $XDG_CONFIG_HOME relocates the default (per the XDG basedir
// spec, which says to ignore relative values) — but an existing config at the
// legacy ~/.config location keeps winning until a file exists at the XDG
// location, so upgrading the binary can't orphan a pre-XDG install (and its
// companion state, which Dir() co-locates). ~/.config is the non-XDG default
// on every OS — deliberately not os.UserConfigDir(), which would move
// existing macOS installs to ~/Library/Application Support.
func Path() string {
	if p := os.Getenv("HARNESS_DECK_CONFIG"); p != "" {
		return Expand(p)
	}
	legacy := "config.json"
	if home, err := os.UserHomeDir(); err == nil {
		legacy = filepath.Join(home, ".config", "harness-deck", "config.json")
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		p := filepath.Join(x, "harness-deck", "config.json")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
		return p
	}
	return legacy
}

// Load reads the config file, falling back to defaults for a missing file or
// any unset field. A malformed file is an error.
func Load() (Config, error) {
	c := Default()
	data, err := os.ReadFile(Path())
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	if c.Port == 0 {
		c.Port = Default().Port
	}
	if c.CentralDir == "" {
		c.CentralDir = Default().CentralDir
	}
	if c.Bind == "" {
		c.Bind = Default().Bind
	}
	// Strip blank marker entries here so every consumer — discovery, and
	// doctor's "what was actually tested" warning — sees the effective set.
	kept := c.ProjectMarkers[:0:0]
	for _, m := range c.ProjectMarkers {
		if strings.TrimSpace(m) != "" {
			kept = append(kept, m)
		}
	}
	c.ProjectMarkers = kept
	if len(c.ProjectMarkers) == 0 {
		c.ProjectMarkers = Default().ProjectMarkers
	}
	for i, d := range c.Notifications {
		if err := d.Validate(); err != nil {
			return c, fmt.Errorf("notifications[%d] (%q): %w", i, d.Name, err)
		}
	}
	for i, f := range c.Alerts.Fixers {
		if err := f.Validate(); err != nil {
			return c, fmt.Errorf("alerts.fixers[%d] (%q): %w", i, f.Name, err)
		}
	}
	if _, err := c.TrustedNets(); err != nil {
		return c, err
	}
	if c.PushSubject != "" {
		if err := validatePushSubject(c.PushSubject); err != nil {
			return c, fmt.Errorf("push_subject %q: %w", c.PushSubject, err)
		}
	}
	return c, nil
}

// validatePushSubject enforces the VAPID "sub" shapes push services accept
// (RFC 8292): an https:// URL or a mailto: address. Validated at load time —
// like notifications — because a bad value otherwise surfaces only as
// silently failed push delivery long after the config edit.
func validatePushSubject(s string) error {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "https":
		if u.Host == "" {
			return errors.New("https form needs a host")
		}
	case "mailto":
		if u.Opaque == "" {
			return errors.New("mailto: form needs an address")
		}
	default:
		return errors.New("must be an https:// URL or a mailto: address")
	}
	return nil
}

// Dir returns the directory the config file lives in, e.g.
// ~/.config/harness-deck. Companion state (VAPID keys, push subscriptions)
// is stored alongside it.
func Dir() string { return filepath.Dir(Path()) }

// Expand resolves a leading ~ to the user's home directory.
func Expand(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// BaseURL returns the canonical base URL a client should use to reach the
// dashboard, without a trailing slash. It prefers PublicURL when set;
// otherwise it builds scheme://host:port, substituting a loopback host for an
// unspecified bind ("0.0.0.0"/"::"/"") since those are listen addresses, not
// ones a client can connect to. Note: with TLS and an unspecified bind, the
// loopback fallback will mismatch a hostname cert — set PublicURL to the
// cert's hostname (e.g. a Tailscale name) for a clean HTTPS URL.
func (c Config) BaseURL() string {
	if u := strings.TrimRight(c.PublicURL, "/"); u != "" {
		return u
	}
	scheme := "http"
	if c.TLS.Enabled() {
		scheme = "https"
	}
	host := c.Bind
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, c.Port)
}

// DefaultTrustedNetworks are the Tailscale address ranges (CGNAT IPv4 and the
// Tailscale ULA IPv6 prefix). They are the trusted networks when the config
// names none, which matches the documented trust boundary: the tailnet is the
// auth.
var DefaultTrustedNetworks = []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}

// TrustedNets parses TrustedNetworks (or DefaultTrustedNetworks when empty)
// into prefixes. An entry may be a CIDR or a bare IP (treated as /32 or
// /128).
func (c Config) TrustedNets() ([]netip.Prefix, error) {
	src := c.TrustedNetworks
	if len(src) == 0 {
		src = DefaultTrustedNetworks
	}
	out := make([]netip.Prefix, 0, len(src))
	for _, s := range src {
		s = strings.TrimSpace(s)
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
			continue
		}
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		return nil, fmt.Errorf("trusted_networks: %q is not a CIDR range or IP address", s)
	}
	return out, nil
}
