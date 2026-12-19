package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Only fixed labels and numbers cross this boundary. In particular never
// retain targets, request URLs, payloads, provider errors or response bodies.
type pushEvent struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Outcome string    `json:"outcome"`
	Attempt uint64    `json:"attempt,omitempty"`
	Status  int       `json:"http_status,omitempty"`
}

type pushHistory struct {
	mu     sync.Mutex
	next   uint64
	events []pushEvent
}

const pushHistoryLimit = 32

func (h *pushHistory) record(alert bool, outcome string, attempt uint64, status int) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if outcome == "attempted" {
		h.next++
		attempt = h.next
	}
	kind := "report"
	if alert {
		kind = "critical_alert"
	}
	if len(h.events) == pushHistoryLimit {
		copy(h.events, h.events[1:])
		h.events = h.events[:pushHistoryLimit-1]
	}
	h.events = append(h.events, pushEvent{time.Now().UTC(), kind, outcome, attempt, status})
	return attempt
}

func (h *pushHistory) skip(alert bool, reason string) {
	h.record(alert, "skipped_"+reason, 0, 0)
}

// Mounted only on the guarded loopback console. Reading this snapshot never
// queries a device, the sharing helper or APNs.
func (s *Server) pushDiagnostics(w http.ResponseWriter, _ *http.Request) {
	events := []pushEvent{}
	if s.native != nil {
		h := &s.native.history
		h.mu.Lock()
		events = append(events, h.events...)
		h.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Available bool        `json:"provider_available"`
		Events    []pushEvent `json:"events"`
	}{s.native != nil, events})
}
