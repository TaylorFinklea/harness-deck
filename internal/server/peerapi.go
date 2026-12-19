package server

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/connect"
)

// peerAPI is mounted only behind the peer listener's authentication and
// request guards. Never delegate a peer request to the dashboard mux.
func (s *Server) peerAPI(hostID, name string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/device", func(w http.ResponseWriter, r *http.Request) {
		if !connect.CanManagePhone(r.Context()) {
			http.Error(w, "phone required", 403)
			return
		}
		s.peerDevice(w, r, hostID)
	})
	mux.HandleFunc("GET /api/v1/inbox", func(w http.ResponseWriter, r *http.Request) {
		s.peerInbox(w, hostID, name, connect.CanManagePhone(r.Context()))
	})
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /api/v1/reports/{project}/{run}", func(w http.ResponseWriter, r *http.Request) {
			s.peerReport(w, r, hostID)
		})
		mux.HandleFunc(method+" /api/v1/alerts/{project}/{id}", func(w http.ResponseWriter, r *http.Request) {
			s.peerAlert(w, r, hostID)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if hostID == "" {
			http.Error(w, "host unavailable", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Project only inbox fields. In particular, don't expose scan errors, live
// telemetry, pane IDs, links, fixer details or request history.
func (s *Server) peerInbox(w http.ResponseWriter, hostID, name string, phone bool) {
	list, err := s.alerts.List(alerts.Filter{})
	if err != nil {
		http.Error(w, "inbox unavailable", http.StatusInternalServerError)
		return
	}
	slot, ctx := s.native.snapshot()
	if !phone {
		ctx = nil
	}
	registered := ctx != nil && slot.Host == hostID && slot.Token != ""
	var refs []notificationRef
	var reports, signals []map[string]any
	for _, e := range s.store.Entries() {
		if e.Archived {
			continue
		}
		if registered && e.OpenAsks > 0 {
			for _, t := range s.liveReportTargets(e.Project, e.Run) {
				refs = append(refs, slot.reference(t))
			}
		}
		reports = append(reports, map[string]any{
			"project": e.Project, "run": e.Run, "title": e.Title, "created": e.Created,
			"harness": e.Harness, "status": e.Status, "verdict": e.Verdict, "open_asks": e.OpenAsks,
		})
	}
	for _, a := range list {
		if registered && criticalOpen(a) {
			refs = append(refs, slot.reference(alertTarget(a)))
		}
		signals = append(signals, map[string]any{
			"project": a.Project, "id": a.ID, "state": a.State, "severity": a.Severity,
			"title": a.Title, "count": a.Count, "updated": a.Updated, "pending": len(a.Pending()),
		})
	}
	inbox := map[string]any{
		"host_id": hostID, "name": name, "reports": reports, "alerts": signals,
	}
	if ctx != nil && slot.Host == hostID {
		inbox["push_version"] = slot.Version
		if registered {
			inbox["notification_refs"] = refs
		}
	}
	writeJSONStatus(w, http.StatusOK, inbox)
}

// Bind the version to this host, resource and durable contents. A retry
// after a restart must still fail even for two edits in the same second.
func peerVersion(hostID, resource string, snapshot ...any) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, v := range append([]any{hostID, resource}, snapshot...) {
		if err := enc.Encode(v); err != nil {
			return "" // never accepted as a precondition
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

type peerPrecondition struct {
	HostID    string `json:"host_id"`
	Version   string `json:"version"`
	RequestID string `json:"request_id"`
}

var errPeerStale = errors.New("item changed, reload and confirm again")

func readPeerWrite(w http.ResponseWriter, r *http.Request, hostID string, body any, pre *peerPrecondition) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if dec.Decode(body) != nil || dec.Decode(new(any)) != io.EOF ||
		pre.HostID == "" || pre.Version == "" || !validAnswerID(pre.RequestID) {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	if pre.HostID != hostID {
		http.Error(w, errPeerStale.Error(), http.StatusConflict)
		return false
	}
	return true
}

func (s *Server) peerAlert(w http.ResponseWriter, r *http.Request, hostID string) {
	project, id := r.PathValue("project"), r.PathValue("id")
	if !alerts.SafeName(project) || !alerts.SafeName(id) {
		http.Error(w, "alert not found", http.StatusNotFound)
		return
	}
	valid := func(a alerts.Alert) bool {
		return a.Schema == alerts.Schema && a.Project == project && a.ID == id
	}
	if r.Method != http.MethodPost {
		a, err := s.alerts.Get(project, id)
		if err != nil || !valid(a) {
			http.Error(w, "alert not found", http.StatusNotFound)
			return
		}
		var notes []map[string]any
		for _, n := range a.Notes {
			// System notes include fixer working directories and exec errors.
			if n.By == alerts.BySystem {
				continue
			}
			notes = append(notes, map[string]any{
				"by": n.By, "kind": n.Kind, "text": n.Text, "at": n.At,
			})
		}
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"host_id": hostID, "version": peerVersion(hostID, "alert", a),
			"title": a.Title, "text": a.Detail, "state": a.State, "notes": notes,
		})
		return
	}
	var req struct {
		peerPrecondition
		Action string `json:"action"`
		Kind   string `json:"kind"`
		Text   string `json:"text"`
	}
	if !readPeerWrite(w, r, hostID, &req, &req.peerPrecondition) {
		return
	}
	if (req.Kind != "" && req.Kind != alerts.KindComment) || strings.ContainsRune(req.Text, '\x00') ||
		(req.Action != "" && req.Action != "ack" && req.Action != "resolve" && req.Action != "reopen") {
		http.Error(w, "invalid alert change", http.StatusBadRequest)
		return
	}
	res, err := s.alerts.ApplyIf(project, id, alerts.Change{
		RequestID: req.RequestID, Action: req.Action, By: alerts.ByUser, Kind: alerts.KindComment, Text: req.Text,
	}, func(a alerts.Alert) error {
		if !valid(a) || peerVersion(hostID, "alert", a) != req.Version {
			return errPeerStale
		}
		return nil
	})
	switch {
	case errors.Is(err, alerts.ErrNotFound):
		http.Error(w, "alert not found", http.StatusNotFound)
	case errors.Is(err, errPeerStale):
		http.Error(w, errPeerStale.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, "could not apply alert change", http.StatusBadRequest)
	default:
		if res.Applied {
			s.hub.broadcastEvent("alerts", "changed")
		}
		writeJSONStatus(w, http.StatusOK, map[string]bool{"applied": res.Applied})
	}
}
