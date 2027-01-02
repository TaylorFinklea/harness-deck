package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/connect"
	"github.com/TaylorFinklea/harness-deck/internal/jsonfile"
)

var (
	deviceUUID  = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	deviceToken = regexp.MustCompile(`^([0-9a-f]{2}){16,256}$`)
	opaqueID    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type deviceSlot struct {
	Host    string `json:"host_id"`
	Version string `json:"version"`
	Owner   string `json:"owner,omitempty"`
	Device  string `json:"device_id,omitempty"`
	Token   string `json:"token,omitempty"`
	Key     string `json:"ref_key,omitempty"`
}

func randomID() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type nativePush struct {
	history  pushHistory
	provider *apnsProvider
	path     string
	sharing  connect.Sharing
	queue    chan *nativeJob
	mu       sync.Mutex
	latest   map[nativeTarget]*nativeJob
	slot     deviceSlot
	cancel   context.CancelFunc // cancel an in-flight send when registration changes
}

func openNativePush(dir, host string, sharing connect.Sharing) *nativePush {
	provider := loadAPNS(dir)
	if provider == nil {
		return nil
	}
	n := &nativePush{
		provider: provider, sharing: sharing, path: filepath.Join(dir, "connect", "apns-device.json"),
		queue: make(chan *nativeJob, 32), latest: make(map[nativeTarget]*nativeJob),
	}
	var d deviceSlot
	err := privateJSON(n.path, &d)
	if errors.Is(err, os.ErrNotExist) {
		d = deviceSlot{Host: host, Version: randomID()}
	} else if err != nil || d.Host != host || !opaqueID.MatchString(d.Version) {
		return nil
	}
	if d.Device == "" {
		if d.Token != "" || d.Key != "" || d.Owner != "" {
			return nil
		}
	} else if !deviceUUID.MatchString(d.Device) || !opaqueID.MatchString(d.Key) || !opaqueID.MatchString(d.Owner) || (d.Token != "" && !deviceToken.MatchString(d.Token)) {
		return nil
	}
	n.slot = d
	return n
}

// Caller holds mu. Every mutation consumes its precondition, including removal.
func (n *nativePush) save(d deviceSlot) bool {
	d.Version = randomID()
	data, _ := json.Marshal(d)
	if jsonfile.AtomicWrite(n.path, data, 0600) != nil {
		return false
	}
	if n.cancel != nil {
		n.cancel()
	}
	n.slot = d
	return true
}

func (n *nativePush) snapshot() (deviceSlot, context.Context) {
	if n == nil {
		return deviceSlot{}, nil
	}
	ctx, owner := n.sharing(false)
	n.mu.Lock()
	defer n.mu.Unlock()
	if ctx == nil || ctx.Err() != nil || owner == "" || (n.slot.Owner != "" && n.slot.Owner != owner) {
		return deviceSlot{}, nil
	}
	return n.slot, ctx
}

func (s *Server) peerDevice(w http.ResponseWriter, r *http.Request, host string) {
	n := s.native
	slot, ctx := n.snapshot()
	if ctx == nil || slot.Host != host {
		http.Error(w, "push unavailable", 503)
		return
	}
	var req struct {
		peerPrecondition
		Device  string          `json:"device_id"`
		Enabled *bool           `json:"enabled"`
		Token   json.RawMessage `json:"token"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if !readPeerWrite(w, r, host, &req, &req.peerPrecondition) {
		return
	}
	var token string
	if req.Enabled == nil || !deviceUUID.MatchString(req.RequestID) || !deviceUUID.MatchString(req.Device) ||
		(*req.Enabled && (json.Unmarshal(req.Token, &token) != nil || !deviceToken.MatchString(token))) ||
		(!*req.Enabled && req.Token != nil) {
		http.Error(w, "invalid device request", 400)
		return
	}
	device := strings.ToLower(req.Device)
	current, owner := n.sharing(false)
	n.mu.Lock()
	defer n.mu.Unlock()
	if ctx.Err() != nil || current != ctx || r.Context().Err() != nil || n.slot.Version != req.Version ||
		(n.slot.Device != "" && (n.slot.Device != device || n.slot.Owner != owner)) {
		http.Error(w, "registration changed", 409)
		return
	}
	next := deviceSlot{Host: host}
	if *req.Enabled {
		next.Device, next.Owner, next.Token, next.Key = device, owner, token, n.slot.Key
		if next.Key == "" {
			next.Key = randomID()
		}
	}
	// Confirming the existing token on app launch must not cancel active
	// sends or invalidate queued jobs. A disable still fences older writes.
	if !(*req.Enabled && token == n.slot.Token) && !n.save(next) {
		http.Error(w, "push unavailable", 503)
		return
	}
	writeJSONStatus(w, 200, map[string]any{"host_id": host, "enabled": *req.Enabled})
}

type nativeTarget struct {
	Kind    string `json:"kind"`
	Project string `json:"project"`
	ID      string `json:"id"`
	Block   string `json:"block_id,omitempty"`
	source  string // distinguish a central report from a project copy, never sent
	again   string // askedAgain, if the question is open again because its answer does not count, never sent
}

type notificationRef struct {
	nativeTarget
	Ref string `json:"ref"`
}

func (d deviceSlot) reference(t nativeTarget) notificationRef {
	mac := hmac.New(sha256.New, []byte(d.Key))
	// JSON array framing keeps delimiters, empty fields and escapes distinct.
	_ = json.NewEncoder(mac).Encode([]string{d.Host, t.Kind, t.Project, t.ID, t.Block, t.source})
	return notificationRef{t, hex.EncodeToString(mac.Sum(nil))}
}

type nativeJob struct {
	lifetime context.Context
	version  string
	target   nativeTarget
}

func (n *nativePush) enqueue(t nativeTarget) {
	if n == nil {
		return
	}
	alert := t.Kind == "alert"
	d, lifetime := n.snapshot()
	if lifetime == nil {
		n.history.skip(alert, "sharing_unavailable")
		return
	}
	if d.Token == "" {
		n.history.skip(alert, "no_registration")
		return
	}
	j := &nativeJob{lifetime, d.Version, t}
	n.mu.Lock()
	defer n.mu.Unlock()
	select {
	case n.queue <- j:
		n.latest[t] = j
	default: // best effort, never stall a watcher
		n.history.skip(alert, "queue_full")
	}
}

func (s *Server) runNative() {
	for j := range s.native.queue {
		s.deliverNative(j)
	}
}

// A later opening on disk must never revive a job the watcher saw close.
func (n *nativePush) forget(t nativeTarget) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.latest, t)
}

func (s *Server) deliverNative(j *nativeJob) {
	n := s.native
	defer func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.latest[j.target] == j {
			delete(n.latest, j.target)
		}
	}()
	alert := j.target.Kind == "alert"
	slot, lifetime := n.snapshot()
	if lifetime != j.lifetime || slot.Version != j.version {
		n.history.skip(alert, "registration_or_sharing_changed")
		return
	}
	current, owner := n.sharing(true)
	// Live owner verification may wait on the helper while another device
	// answers the question or acknowledges the alert.
	if current == nil || current != j.lifetime {
		n.history.skip(alert, "owner_check")
		return
	}
	if !s.stillOpen(j.target) {
		n.history.skip(alert, "no_longer_open_or_readable")
		return
	}
	n.mu.Lock()
	d := n.slot
	// A close and reopen during a queue or owner lookup supersedes the
	// earlier opening. Only the newest pending job can start a send.
	if n.latest[j.target] != j {
		n.mu.Unlock()
		n.history.skip(alert, "superseded")
		return
	}
	if current.Err() != nil || d.Version != j.version || d.Owner != owner || d.Token == "" {
		n.history.skip(alert, "registration_or_sharing_changed")
		n.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(current, 10*time.Second)
	n.cancel = cancel
	n.mu.Unlock()
	invalid := n.provider.send(ctx, d.Token, d.Host, d.reference(j.target).Ref, &n.history, alert)
	cancel()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cancel = nil
	// Even a permanent rejection belongs to one exact registration. Leave
	// ownership intact so another phone cannot claim the invalidated slot.
	if invalid && n.slot.Version == d.Version {
		d.Token = ""
		if !n.save(d) {
			n.slot.Token = ""
		}
	}
}
