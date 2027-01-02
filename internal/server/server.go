// Package server runs the harness-deck dashboard: the aggregator shell, the
// report-index API, and individual rendered report pages.
package server

import (
	"context"
	"crypto/x509"
	"embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	harnessdeck "github.com/TaylorFinklea/harness-deck"
	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/assets"
	"github.com/TaylorFinklea/harness-deck/internal/beads"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/connect"
	"github.com/TaylorFinklea/harness-deck/internal/herdr"
	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/projects"
	"github.com/TaylorFinklea/harness-deck/internal/push"
	"github.com/TaylorFinklea/harness-deck/internal/render"
	"github.com/TaylorFinklea/harness-deck/internal/respond"
	"github.com/TaylorFinklea/harness-deck/internal/store"
	"github.com/TaylorFinklea/harness-deck/internal/usage"
)

//go:embed shell.html.tmpl
var shellFS embed.FS

// pollInterval is how often the watcher rescans for report changes.
const pollInterval = 2 * time.Second

// Server wires the report store, the HTML renderer, and the HTTP routes.
type Server struct {
	cfg      config.Config
	store    *store.Store
	projects *projects.Manager
	renderer *render.Renderer
	shell    *template.Template
	hub      *hub
	mux      *http.ServeMux
	// handler is mux behind the request guard (network, Host, cross-origin
	// and body-size checks). Serve uses it; Handler exposes the bare mux.
	handler http.Handler
	// Push state. pushKeys is nil until the user runs `harness-deck vapid`;
	// when nil the push endpoints return 503 and the watcher skips notifying.
	native   *nativePush
	pushKeys *push.Keys
	subs     *push.Store
	// usage is the footer usage monitor, or nil when no usage providers are
	// configured. Serve starts it; /api/usage serves its cached samples.
	usage *usage.Monitor

	// Beads Backlog view (read-only bd issues), all nil unless beads.enabled
	// and the bd binary was found. beads serves cached snapshots (an interface
	// so tests inject a fake), beadsMonitor is started by Serve, and beadsClient
	// shells drill-in detail on demand.
	beads        beadsSource
	beadsMonitor *beads.Monitor
	beadsClient  beadsDetailer
	beadsMutator beadsMutator // write surface (claim/close/create); nil unless enabled+found

	// docCache memoizes rendered project markdown (roadmap.md / current-state.md)
	// keyed by file path, invalidated by mtime, so /api/projects doesn't
	// re-render every doc on every poll. Guarded by docMu.
	docMu    sync.Mutex
	docCache map[string]docCacheEntry
	// statusCache memoizes parsed STATUS.md boards by mtime, and commitCache
	// each project's last commit time for commitTTL. Both guarded by docMu.
	// readCommitTime is repoActivity outside tests.
	statusCache    map[string]statusCacheEntry
	commitCache    map[string]commitCacheEntry
	readCommitTime func(root string) time.Time
	// notifMu guards cfg.Notifications + cfg.PublicURL against concurrent
	// reads from the watcher and writes from /api/notifications/* CRUD.
	notifMu sync.RWMutex

	// agents is the herdr client used by the agent-status watcher. nil when the
	// feature is disabled (config.Agents.Enabled == false) or herdr is absent.
	agents herdrClient
	// agentsSnap is the latest agent snapshot served by GET /api/agents.
	// setAgentSnapshot writes it; handleAgents reads it.
	agentsSnap agentSnapshot
	// answers makes phone answers idempotent (see answerLedger).
	answers answerLedger

	// alerts is the Alerts view's store (always on: it is just files), and
	// fixers starts configured fixer agents on instructions (nil when no
	// fixers are configured).
	alerts *alerts.Store
	fixers *alerts.Runner

	// testAlertNotifyFn, when non-nil, replaces the push/fan-out for alerts.
	testAlertNotifyFn func(alerts.Alert)

	// testNotifyFn, when non-nil, is called once per new-ask notification
	// instead of (in addition to) the real push/fanout path. Tests use this
	// seam to count notification fires without needing real VAPID keys.
	testNotifyFn func()

	// testAgentNotifyFn, when non-nil, is called once per newly-blocked agent
	// notification. Tests use this seam to count fires without real VAPID keys.
	testAgentNotifyFn func()

	// testAgentPushFn, when non-nil, is called with the push.Payload instead of
	// (not in addition to) the real deliverPush path. Tests use this seam to
	// assert on payload fields without needing real VAPID keys or subscriptions.
	testAgentPushFn func(push.Payload)

	// testDigestCountFn, when non-nil, is called each time currentAskDigests
	// is actually invoked. Tests use this seam to verify signature-gated
	// skipping behaviour.
	testDigestCountFn func()

	// testScanLogFn, when non-nil, receives scan-timing log messages instead
	// of (in addition to) the real log.Printf calls. Tests use this to assert
	// on the warn path without parsing real log output.
	testScanLogFn func(string)

	// testScanDuration, when non-zero, overrides the measured scan duration
	// reported in scan-timing log lines. Tests set this to trigger the
	// warn path without actually sleeping.
	testScanDuration time.Duration
}

// New builds a Server and performs the initial report scan.
func New(cfg config.Config) (*Server, error) {
	renderer, err := render.New()
	if err != nil {
		return nil, err
	}
	shell, err := template.New("shell").ParseFS(shellFS, "shell.html.tmpl")
	if err != nil {
		return nil, fmt.Errorf("parse shell template: %w", err)
	}
	pm := projects.NewManager(cfg.ScanRoots, cfg.Projects, cfg.ProjectMarkers, projects.StatePath())
	st := store.New(cfg)

	// Push is optional. A missing vapid.json means the user hasn't run
	// `harness-deck vapid` yet; everything else keeps working without it.
	vapidPath := filepath.Join(config.Dir(), "vapid.json")
	keys, _, kerr := push.LoadOrMissing(vapidPath)
	if kerr != nil {
		log.Printf("harness-deck: vapid keys: %v — push disabled", kerr)
	}
	subs := push.NewStore(filepath.Join(config.Dir(), "subscriptions.json"))

	s := &Server{cfg: cfg, store: st, projects: pm, renderer: renderer, shell: shell, hub: newHub(), pushKeys: keys, subs: subs, docCache: map[string]docCacheEntry{},
		statusCache: map[string]statusCacheEntry{}, commitCache: map[string]commitCacheEntry{}, readCommitTime: repoActivity}
	s.store.ScanProjects(s.projects.Enabled())
	s.initAlerts()

	// Footer usage monitors (CodexBar-style). nil when no providers configured.
	s.usage = usage.NewMonitor(usage.Build(usage.Options{
		Providers:       cfg.Usage.Providers,
		OpenRouterKey:   cfg.Usage.OpenRouterKey,
		OpenCodeDays:    cfg.Usage.OpenCodeDays,
		OpenCodeEnabled: cfg.Usage.OpenCodeEnabled,
	}), time.Duration(cfg.Usage.RefreshSec)*time.Second)

	// Herdr mobile-inbox (opt-in). The feature stays dark when Agents.Enabled
	// is false or herdr is not installed — nothing shells out to herdr otherwise.
	if cfg.Agents.Enabled {
		if hc, ok := herdr.New(); ok {
			s.agents = hc
		} else {
			log.Print("harness-deck: agents enabled but herdr not found — feature dark")
		}
	}

	// Beads Backlog view (read-only). Opt-in and dark unless bd is installed.
	if cfg.Beads.Enabled {
		if bc, ok := beads.New(); ok {
			s.beadsClient = bc
			s.beadsMutator = bc
			repos := func() []beads.Repo { return beads.Discover(s.cfg.ScanRoots, s.cfg.Projects) }
			s.beadsMonitor = beads.NewMonitor(bc, repos,
				time.Duration(cfg.Beads.RefreshSec)*time.Second,
				func() { s.hub.broadcastEvent("beads", "changed") })
			s.beads = s.beadsMonitor
		} else {
			log.Print("harness-deck: beads enabled but bd not found — Backlog view dark")
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleShell)
	mux.HandleFunc("GET /agents", s.handleShell) // push notification URL → agents view
	mux.HandleFunc("GET /alerts", s.handleShell) // push notification URL → alerts view
	mux.HandleFunc("GET /api/alerts", s.handleAlerts)
	mux.HandleFunc("POST /api/alerts", s.handleAlertRaise)
	mux.HandleFunc("POST /api/alerts/{project}/{id}", s.handleAlertChange)
	mux.HandleFunc("GET /api/alerts/{project}/{id}/log", s.handleAlertLog)
	mux.HandleFunc("GET /api/reports", s.handleReports)
	mux.HandleFunc("GET /api/projects", s.handleProjects)
	mux.HandleFunc("POST /api/projects/toggle", s.handleProjectToggle)
	mux.HandleFunc("POST /api/projects/reorder", s.handleProjectReorder)
	mux.HandleFunc("GET /events", s.handleEvents)
	mux.HandleFunc("GET /r/{project}/{run}", s.handleReport)
	mux.HandleFunc("GET /r/{project}/{run}/archify", s.handleArchify)
	mux.HandleFunc("POST /r/{project}/{run}/respond", s.handleRespond)
	mux.HandleFunc("GET /r/{project}/{run}/sig", s.handleReportSig)
	mux.HandleFunc("POST /r/{project}/{run}/close", s.handleReportClose)
	mux.HandleFunc("POST /r/{project}/{run}/reopen", s.handleReportReopen)
	mux.HandleFunc("POST /r/{project}/{run}/archive", s.handleReportArchive)
	mux.HandleFunc("POST /r/{project}/{run}/unarchive", s.handleReportUnarchive)
	mux.HandleFunc("DELETE /r/{project}/{run}", s.handleReportDelete)
	mux.HandleFunc("GET /api/search", s.handleSearch)
	mux.HandleFunc("GET /api/search/schema", s.handleSearchSchema)
	mux.HandleFunc("GET /api/usage", s.handleUsage)
	mux.HandleFunc("GET /api/agents", s.handleAgents)
	mux.HandleFunc("POST /api/agents/{key}/answer", s.handleAgentAnswer)
	mux.HandleFunc("GET /api/beads", s.handleBeads)
	mux.HandleFunc("GET /api/beads/{project}/{id}", s.handleBeadsIssue)
	mux.HandleFunc("POST /api/beads/{project}/{id}/claim", s.handleBeadsClaim)
	mux.HandleFunc("POST /api/beads/{project}/{id}/close", s.handleBeadsClose)
	mux.HandleFunc("POST /api/beads/{project}/create", s.handleBeadsCreate)
	mux.HandleFunc("GET /api/push/vapid-key", s.handleVAPIDKey)
	mux.HandleFunc("GET /api/push/status", s.handlePushStatus)
	mux.HandleFunc("POST /api/push/subscribe", s.handlePushSubscribe)
	mux.HandleFunc("POST /api/push/unsubscribe", s.handlePushUnsubscribe)
	mux.HandleFunc("GET /api/notifications", s.handleNotificationsList)
	mux.HandleFunc("POST /api/notifications", s.handleNotificationsAdd)
	mux.HandleFunc("DELETE /api/notifications/{name}", s.handleNotificationsDelete)
	mux.HandleFunc("POST /api/notifications/test", s.handleNotificationsTest)
	mux.HandleFunc("GET /contract.md", s.handleContract)
	mux.HandleFunc("GET /manifest.webmanifest", s.handleManifest)
	mux.HandleFunc("GET /service-worker.js", s.handleServiceWorker)
	mux.HandleFunc("GET /icon.svg", s.handleIcon)
	mux.HandleFunc("GET /icon-180.png", s.handleIconPNG(assets.IconPNG180))
	mux.HandleFunc("GET /icon-192.png", s.handleIconPNG(assets.IconPNG192))
	mux.HandleFunc("GET /icon-512.png", s.handleIconPNG(assets.IconPNG512))
	mux.HandleFunc("GET /icon-1024.png", s.handleIconPNG(assets.IconPNG1024))
	s.mux = mux
	s.handler = newGuard(cfg, mux)
	return s, nil
}

// enabledRoots is the filesystem paths of the projects the user is tracking.
func (s *Server) enabledRoots() []string {
	enabled := s.projects.Enabled()
	roots := make([]string, len(enabled))
	for i, p := range enabled {
		roots[i] = p.Path
	}
	return roots
}

// changeFingerprint digests everything the dashboard reflects — the report
// index plus discovered projects and their docs — so the watcher can detect
// any of it changing.
func (s *Server) changeFingerprint() string {
	return s.store.Signature() + "|" + s.projects.Fingerprint()
}

// Handler exposes the bare routes, without the request guard. Tests use it to
// drive handlers directly; GuardedHandler is what Serve listens with.
func (s *Server) Handler() http.Handler { return s.mux }

// GuardedHandler is the production handler: the routes behind the request
// guard (see guard.go).
func (s *Server) GuardedHandler() http.Handler { return s.handler }

// Serve starts one set of watchers. Switching networks only replaces
// listeners. Requests through the helper have already passed owner checks.
func (s *Server) Serve() error {
	s.usage.Start(context.Background())
	s.beadsMonitor.Start(context.Background()) // nil-safe
	if s.cfg.Archify.AutoImport {
		go s.collectArchify()
	}
	if s.cfg.Thread.Enabled {
		go s.serveThread(context.Background())
	} else { // what it kept while it was on still goes after its time
		go s.expireThread(context.Background())
	}
	if s.agents != nil {
		agentInterval := time.Duration(s.cfg.Agents.RefreshSec) * time.Second
		if agentInterval <= 0 {
			agentInterval = pollInterval
		}
		go s.watchAgents(agentInterval)
	}
	if s.cfg.TLS.Enabled() {
		// Expand ~ in cert/key paths so config files can use the standard
		// shorthand (e.g. "~/.config/tailscale-certs/host.crt").
		certPath := config.Expand(s.cfg.TLS.Cert)
		if warn := certExpiryWarning(certPath, time.Now()); warn != "" {
			log.Printf("harness-deck: WARNING: %s", warn)
		}
		// Re-check daily so a long-running server surfaces an approaching
		// expiry. Tied to Serve's lifetime (done closes when ListenAndServeTLS
		// returns) so the goroutine never outlives the call.
		done := make(chan struct{})
		defer close(done)
		go func() {
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if warn := certExpiryWarning(certPath, time.Now()); warn != "" {
						log.Printf("harness-deck: WARNING: %s", warn)
					}
				case <-done:
					return
				}
			}
		}()
	}
	return connect.ServeWithSharing(s.cfg, s.GuardedHandler(), http.HandlerFunc(s.pushDiagnostics), func(id, name string, sharing connect.Sharing) http.Handler {
		// The manager now owns the private state lock. Initialize before either watcher.
		s.native = openNativePush(config.Dir(), id, sharing)
		if s.native != nil {
			go s.runNative()
		}
		go s.watch(pollInterval)
		go s.watchAlerts(pollInterval)
		return newGuard(config.Default(), s.peerAPI(id, name))
	})
}

// certExpiryWarning reads the PEM file at certPath, parses the first
// certificate, and returns a non-empty warning string when the cert is already
// expired or expires within 30 days of now. It returns "" on any read/parse
// error (errors that matter will surface via ListenAndServeTLS).
func certExpiryWarning(certPath string, now time.Time) (warn string) {
	data, err := os.ReadFile(certPath)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	switch {
	case now.After(cert.NotAfter):
		return fmt.Sprintf("TLS certificate %s expired on %s", certPath, cert.NotAfter.Format("2006-01-02"))
	case now.After(cert.NotAfter.Add(-30 * 24 * time.Hour)):
		return fmt.Sprintf("TLS certificate %s expires on %s (within 30 days)", certPath, cert.NotAfter.Format("2006-01-02"))
	}
	return ""
}

// handleShell serves the aggregator dashboard page.
func (s *Server) handleShell(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	err := s.shell.ExecuteTemplate(w, "shell", struct {
		CSS                                                                 template.CSS
		HDDomJS, VimJS, AppJS, MobileJS, TabsJS, SavedJS, SearchJS, UsageJS template.JS
		Favicon                                                             template.URL
		Addr                                                                string
		BeadsEnabled                                                        bool
		BeadsWritable                                                       bool
		AgentsEnabled                                                       bool
	}{
		CSS:           template.CSS(assets.DeckUICSS),
		HDDomJS:       template.JS(assets.HDDomJSInline),
		VimJS:         template.JS(assets.VimNavJSInline),
		AppJS:         template.JS(assets.AggregatorJS),
		MobileJS:      template.JS(assets.MobileJSInline),
		TabsJS:        template.JS(assets.TabsJSInline),
		SavedJS:       template.JS(assets.SavedJSInline),
		SearchJS:      template.JS(assets.SearchJSInline),
		UsageJS:       template.JS(assets.UsageJSInline),
		Favicon:       template.URL(assets.FaviconDataURI),
		Addr:          statusAddr(s.cfg),
		BeadsEnabled:  s.beads != nil,
		BeadsWritable: s.beads != nil && s.cfg.Beads.Writable,
		AgentsEnabled: s.agents != nil,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleUsage serves the cached footer usage samples (CodexBar-style). The
// array is empty when no usage providers are configured; entries with ok:false
// carry an err for diagnostics and are skipped by the footer.
func (s *Server) handleUsage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	samples := s.usage.Samples() // nil-safe
	if samples == nil {
		samples = []usage.Sample{}
	}
	_ = json.NewEncoder(w).Encode(samples)
}

// statusAddr is the host:port shown in the footer — the dashboard's reachable
// address, scheme stripped (the footer's previous value was hardcoded).
func statusAddr(cfg config.Config) string {
	u := cfg.BaseURL()
	if i := strings.Index(u, "://"); i >= 0 {
		return u[i+3:]
	}
	return u
}

// handleManifest serves the PWA web app manifest.
func (s *Server) handleManifest(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	_, _ = w.Write([]byte(assets.ManifestJSON))
}

// handleContract serves the embedded report contract (CONTRACT.md) as
// markdown, so an agent can fetch the schema from a running deck without a
// repo clone. It's the HTTP twin of `harness-deck contract` and the MCP
// harness-deck://contract resource — all three read the same embedded bytes.
func (s *Server) handleContract(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(harnessdeck.Contract))
}

// handleServiceWorker serves the service worker script. Browsers require
// it to be served from same-origin and with a JS MIME type, so we set
// the Content-Type explicitly. The Service-Worker-Allowed header lets the
// SW control the whole site even if browsers ever serve it from a
// subdirectory.
func (s *Server) handleServiceWorker(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Service-Worker-Allowed", "/")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(assets.ServiceWorkerJS))
}

// handleIcon serves the hd monogram as the PWA icon (manifest icons +
// apple-touch-icon both fetch this).
func (s *Server) handleIcon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(assets.FaviconSVG))
}

// handleIconPNG returns a closure that serves a single prerendered PNG icon.
// Each size gets its own route so the manifest can declare exact dimensions,
// and so iOS / Android caches can fetch the closest match without resampling.
func (s *Server) handleIconPNG(payload []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(payload)
	}
}

// handleReports returns the report index as JSON. The watcher keeps the store
// fresh, so this serves the current snapshot without rescanning.
func (s *Server) handleReports(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"reports": s.store.Entries(),
		"errors":  s.store.Errors(),
	})
}

// handleReport renders one report to a full HTML page, including any responses
// already recorded for its interactive blocks.
func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	rep, entry, err := s.store.Get(r.PathValue("project"), r.PathValue("run"))
	if err == store.ErrReplaced && r.URL.Query().Has("thread") {
		threadRefuses(w, entry)
		return
	}
	if err != nil {
		http.Error(w, "report not found: "+err.Error(), http.StatusNotFound)
		return
	}
	if q := r.URL.Query(); q.Has("thread") && !threadMeant(rep, entry, q.Get("thread")) {
		threadRefuses(w, entry)
		return
	}
	var answers respond.File
	if entry.ArchifyRoot != "" {
		w.Header().Set("Cache-Control", "no-store")
		rep.Blocks[0].Body.(*manifest.ArchifyBlock).ViewerURL = archifyURL(entry.Project, entry.Run)
	} else {
		answers, _ = respond.LoadFor(entry.Dir, entry.Project, entry.Run)
	}
	html, err := s.renderer.Report(rep, answers, entry.Sig())
	if err != nil {
		http.Error(w, "render failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(html)
}

// respondRequest is the POST body for recording one answer.
type respondRequest struct {
	Block  string   `json:"block"`
	Value  string   `json:"value"`
	Values []string `json:"values"`
	Note   string   `json:"note"`
	Asked  string   `json:"asked"` // manifest.Asked of the question as the page showed it
}

var errAsksNothing = errors.New("This report is finished and its answers belong to another report, so nothing is asked here.")

var errQuestionChanged = errors.New("This question changed after you opened the page. Copy what you typed, then reload.")

// handleRespond records the user's answer to an interactive block into the
// run's responses.json, fires the notify command, and refreshes the dashboard.
func (s *Server) handleRespond(w http.ResponseWriter, r *http.Request) {
	project, run := r.PathValue("project"), r.PathValue("run")
	_, entry, err := s.store.Get(project, run)
	if err != nil && err != store.ErrReplaced { // that is said below, in words for what was typed
		http.Error(w, "report not found: "+err.Error(), http.StatusNotFound)
		return
	}
	if entry.ArchifyRoot != "" {
		http.Error(w, "Saved visuals are read-only", http.StatusConflict)
		return
	}
	var req respondRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Block == "" {
		http.Error(w, "missing block id", http.StatusBadRequest)
		return
	}
	// For multi-select asks, join the selected values into a single summary
	// string and record both the joined value and the individual values slice.
	value := req.Value
	var values []string
	if len(req.Values) > 0 {
		value = strings.Join(req.Values, ", ")
		values = req.Values
	}
	query := r.URL.Query()
	seal, linked := query.Get("thread"), query.Has("thread") // sent by a page that a link from Thread opened
	answer := respond.Response{Block: req.Block, Value: value, Values: values, Note: req.Note}
	// The report can have changed since the page was opened, and until the answer is saved. So
	// all of it is checked once, under the lock that other writers of the report use too.
	status := http.StatusInternalServerError
	_, err = respond.RecordIf(entry.Dir, project, run, answer, func(saved respond.File) (manifest.Block, error) {
		status = http.StatusConflict
		now, e, err := s.store.Get(project, run)
		if linked && (err != nil || e.Dir != entry.Dir || !threadMeant(now, e, seal)) {
			return manifest.Block{}, errThreadChanged
		}
		if err != nil || e.Dir != entry.Dir || e.ArchifyRoot != "" {
			return manifest.Block{}, errQuestionChanged
		}
		b, err := manifest.Question(now, req.Block)
		if err != nil && err != manifest.ErrSharedID || err == nil && manifest.Asked(b) != req.Asked {
			err = errQuestionChanged
		}
		if _, _, found := saved.For(now, b); err == nil && !found && !saved.Open(now, b) {
			err = errAsksNothing
		}
		if err != nil {
			return b, err
		}
		// Only answers the report actually offered are recorded, so a harness
		// reading responses.json can trust an approval is exactly "approved" or
		// "changes-requested" rather than whatever a client chose to send.
		if err := manifest.CheckAnswer(now, req.Block, value, values); err != nil {
			status = http.StatusBadRequest
			return b, fmt.Errorf("invalid answer: %w", err)
		}
		status = http.StatusInternalServerError
		return b, nil
	})
	if err != nil {
		if status == http.StatusInternalServerError {
			err = fmt.Errorf("could not record response: %w", err)
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.answerRecorded(entry, answer)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}
