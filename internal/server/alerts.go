package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/notify"
	"github.com/TaylorFinklea/harness-deck/internal/push"
)

// initAlerts wires the alerts store and, when fixers are configured, the
// runner that starts them. Called from New.
func (s *Server) initAlerts() {
	s.alerts = alerts.New(s.cfg.AlertsDir())
	if len(s.cfg.Alerts.Fixers) == 0 {
		return
	}
	bin, err := os.Executable()
	if err != nil || bin == "" {
		bin = "harness-deck"
	}
	s.fixers = &alerts.Runner{
		Store:  s.alerts,
		Fixers: s.cfg.Alerts.Fixers,
		Bin:    bin,
		ProjectDir: func(name string) string {
			for _, p := range s.projects.Discovered() {
				if p.Name == name {
					return p.Path
				}
			}
			return ""
		},
		OnChange: func() { s.hub.broadcastEvent("alerts", "changed") },
	}
}

// alertView is an alert as the dashboard sees it: the stored alert minus the
// idempotency bookkeeping, plus derived fields the view needs.
type alertView struct {
	alerts.Alert
	RequestIDs []string `json:"request_ids,omitempty"` // shadowed: never sent
	Pending    int      `json:"pending"`
	HasFixer   bool     `json:"has_fixer"`
}

func (s *Server) viewOf(a alerts.Alert) alertView {
	_, fix := s.fixers.Find(a)
	return alertView{Alert: a, Pending: len(a.Pending()), HasFixer: fix}
}

// handleAlerts serves GET /api/alerts: every alert, active first.
func (s *Server) handleAlerts(w http.ResponseWriter, _ *http.Request) {
	list, err := s.alerts.List(alerts.Filter{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]alertView, 0, len(list))
	for _, a := range list {
		out = append(out, s.viewOf(a))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"alerts": out})
}

// raiseRequest is the POST /api/alerts body — the HTTP twin of
// `harness-deck alert raise` for harnesses that can only make a request.
type raiseRequest struct {
	Project  string `json:"project"`
	Key      string `json:"key"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	Detail   string `json:"detail"`
	Source   string `json:"source"`
	Link     string `json:"link"`
	Pane     string `json:"pane"`
}

func (s *Server) handleAlertRaise(w http.ResponseWriter, r *http.Request) {
	var req raiseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	res, err := s.alerts.Raise(alerts.RaiseInput(req))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.hub.broadcastEvent("alerts", "changed")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"alert": s.viewOf(res.Alert), "created": res.Created, "reopened": res.Reopened,
	})
}

// changeRequest is the POST /api/alerts/{project}/{id} body. The dashboard
// sends a fresh request_id per user action and reuses it on retry, so a
// phone that timed out and tried again never adds a note twice or starts a
// second fixer.
type changeRequest struct {
	RequestID string `json:"request_id"`
	Action    string `json:"action"` // ack | resolve | reopen | "" (note only)
	Kind      string `json:"kind"`   // comment | instruction
	Text      string `json:"text"`
}

// handleAlertChange applies a user action. A new instruction is handed off
// immediately when something can take it: a live herdr pane that raised the
// alert, else a configured fixer. Otherwise it waits in the mailbox.
func (s *Server) handleAlertChange(w http.ResponseWriter, r *http.Request) {
	project, id := r.PathValue("project"), r.PathValue("id")
	var req changeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	res, err := s.alerts.Apply(project, id, alerts.Change{
		RequestID: req.RequestID, Action: req.Action,
		By: alerts.ByUser, Kind: req.Kind, Text: req.Text,
	})
	if errors.Is(err, alerts.ErrNotFound) {
		http.Error(w, "alert not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := map[string]any{"applied": res.Applied}
	if res.Applied && res.Note != nil && res.Note.Kind == alerts.KindInstruction {
		resp["handoff"] = s.handOff(r.Context(), res.Alert)
	}
	a, _ := s.alerts.Get(project, id)
	if a.ID == "" {
		a = res.Alert
	}
	resp["alert"] = s.viewOf(a)
	s.hub.broadcastEvent("alerts", "changed")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// handOff delivers an alert's pending instructions to whatever can act on
// them now, and says which: "pane", "fixer:<name>", or "mailbox".
func (s *Server) handOff(ctx context.Context, a alerts.Alert) string {
	if s.deliverToPane(ctx, a) {
		return "pane"
	}
	name, err := s.fixers.Start(a.Project, a.ID)
	if err != nil {
		log.Printf("harness-deck: alert %s/%s: fixer: %v", a.Project, a.ID, err)
	}
	if name != "" {
		return "fixer:" + name
	}
	return "mailbox"
}

// deliverToPane types the instructions into the herdr pane that raised the
// alert, when that agent is idle or blocked (never into one mid-turn). It is
// best-effort: any doubt leaves the instruction in the mailbox.
func (s *Server) deliverToPane(parent context.Context, a alerts.Alert) bool {
	if s.agents == nil || a.Pane == "" {
		return false
	}
	pending := a.Pending()
	if len(pending) == 0 {
		return false
	}
	var texts []string
	for _, n := range pending {
		texts = append(texts, n.Text)
	}
	msg := fmt.Sprintf("[harness-deck alert %s/%s: %s] %s", a.Project, a.ID, a.Title, strings.Join(texts, " / "))
	if validAnswer(msg) != "" {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, herdrCallTimeout)
	defer cancel()
	agents, err := s.agents.List(ctx)
	if err != nil {
		return false
	}
	ready := false
	for _, ag := range agents {
		if ag.Key() == a.Pane && (ag.Status == "idle" || ag.Blocked()) {
			ready = true
		}
	}
	if !ready {
		return false
	}
	// Claim first so a hook or check_alerts racing this can't also act on
	// the same instructions; then type exactly what was claimed.
	_, claimed, err := s.alerts.Claim(a.Project, a.ID, "herdr pane "+a.Pane)
	if err != nil || len(claimed) == 0 {
		return false
	}
	texts = texts[:0]
	for _, n := range claimed {
		texts = append(texts, n.Text)
	}
	msg = fmt.Sprintf("[harness-deck alert %s/%s: %s] %s", a.Project, a.ID, a.Title, strings.Join(texts, " / "))
	if validAnswer(msg) != "" || s.agents.Send(ctx, a.Pane, msg) != nil {
		// herdr may have typed it before failing; never retype it, but say so.
		_, _ = s.alerts.Apply(a.Project, a.ID, alerts.Change{By: alerts.BySystem, Kind: alerts.KindComment,
			Text: "Sending to herdr pane " + a.Pane + " reported an error; the instruction may not have arrived. Leave it again to retry."})
		log.Printf("harness-deck: alert %s/%s: herdr send failed", a.Project, a.ID)
	}
	return true
}

// handleAlertLog serves the tail of the alert's latest fixer log.
func (s *Server) handleAlertLog(w http.ResponseWriter, r *http.Request) {
	project, id := r.PathValue("project"), r.PathValue("id")
	if !alerts.SafeName(project) || !alerts.SafeName(id) {
		http.Error(w, "alert not found", http.StatusNotFound)
		return
	}
	f, err := os.Open(s.alerts.LogPath(project, id))
	if err != nil {
		http.Error(w, "no fixer log", http.StatusNotFound)
		return
	}
	defer f.Close()
	const tail = 64 * 1024
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(-tail, io.SeekEnd)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.Copy(w, f)
}

// alertWatchState is the alerts watcher's memory between ticks.
type alertWatchState struct {
	sig      string
	known    map[string]string // project/id → state at last tick
	critical map[string]bool
	init     bool
}

// tickAlerts notices alert files changed by other processes (CLI, MCP),
// broadcasts SSE, and pages for alerts that newly need the user: a new
// active warning/critical alert, or one that went from resolved to open.
func (s *Server) tickAlerts(prev alertWatchState) alertWatchState {
	sig := s.alerts.Signature()
	if prev.init && sig == prev.sig {
		return prev
	}
	list, err := s.alerts.List(alerts.Filter{})
	if err != nil {
		return prev
	}
	known := make(map[string]string, len(list))
	critical := map[string]bool{}
	for _, a := range list {
		k := a.Project + "/" + a.ID
		known[k] = a.State
		if s.native != nil && criticalOpen(a) {
			critical[k] = true
			if prev.init && !prev.critical[k] {
				s.native.enqueue(alertTarget(a))
			}
		}
		if !prev.init || a.Severity == alerts.SeverityInfo || !a.Active() {
			continue
		}
		was, existed := prev.known[k]
		if !existed || was == alerts.StateResolved {
			s.notifyAlert(a)
		}
	}
	// List skips unreadable files. A temporary read failure must not
	// turn an existing critical alert into a new one on recovery.
	for key := range prev.critical {
		if critical[key] {
			continue
		}
		project, id, _ := strings.Cut(key, "/")
		if _, seen := known[key]; !seen {
			a, err := s.alerts.Get(project, id)
			if !errors.Is(err, alerts.ErrNotFound) && (err != nil || a.Schema != alerts.Schema || criticalOpen(a)) {
				critical[key] = true
				continue
			}
		}
		s.native.forget(nativeTarget{Kind: "alert", Project: project, ID: id})
	}
	if prev.init {
		s.hub.broadcastEvent("alerts", "changed")
	}
	return alertWatchState{sig: sig, known: known, critical: critical, init: true}
}

func (s *Server) watchAlerts(interval time.Duration) {
	st := s.tickAlerts(alertWatchState{})
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		st = s.tickAlerts(st)
	}
}

// notifyAlert pages the user: Web Push plus the configured Slack / Discord /
// webhook destinations, the same fan-out new asks use.
func (s *Server) notifyAlert(a alerts.Alert) {
	title := a.Project + " — " + a.Title
	if a.Severity == alerts.SeverityCritical {
		title = "CRITICAL · " + title
	}
	body := a.Detail
	if body == "" {
		body = "needs your attention"
	}
	body = truncateBody(body)
	tag := "alert:" + a.Project + ":" + a.ID
	path := "/alerts?project=" + url.QueryEscape(a.Project) + "&id=" + url.QueryEscape(a.ID)
	if s.testAlertNotifyFn != nil {
		s.testAlertNotifyFn(a)
		return
	}
	if s.pushEnabled() && s.subs != nil && s.subs.Count() > 0 {
		go s.deliverPush(push.Payload{Title: title, Body: body, Tag: tag, URL: path, Project: a.Project})
	}
	s.notifMu.RLock()
	dests := append([]notify.Destination(nil), s.cfg.Notifications...)
	s.notifMu.RUnlock()
	if len(dests) > 0 {
		go notify.Fanout(context.Background(), notify.Notification{
			Title: title, Body: body, Tag: tag, URL: s.cfg.BaseURL() + path, Project: a.Project,
		}, dests, log.Printf)
	}
}
