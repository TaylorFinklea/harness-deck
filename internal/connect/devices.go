package connect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

const DeviceMode = "builtin-devices"

func UsesHelper(mode string) bool { return mode == "builtin" || mode == DeviceMode }

// Device grants are directional. The phone is the sole push principal.
type Grants struct {
	SelfID  string `json:"self_id,omitempty"`
	Tailnet string `json:"tailnet,omitempty"`
	Phone   string `json:"phone,omitempty"`
	Reader  string `json:"reader,omitempty"`
	Target  string `json:"target,omitempty"`
}

type Candidate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	IP   string `json:"ip"`
}

var stableID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (s Selection) validateDevices() error {
	if s.Mode != DeviceMode {
		if s.Grants != (Grants{}) {
			return errors.New("device grants require selected devices mode")
		}
		return nil
	}
	if s.Grants == (Grants{}) {
		return nil
	}
	if !stableID.MatchString(s.SelfID) || !strings.HasSuffix(s.Tailnet, ".ts.net") || len(s.Tailnet) > 253 {
		return errors.New("verify this device and tailnet before granting access")
	}
	for _, id := range []string{s.Phone, s.Reader, s.Target} {
		if id != "" && (!stableID.MatchString(id) || id == s.SelfID) {
			return errors.New("invalid remote device ID")
		}
	}
	if s.Phone != "" && (s.Phone == s.Reader || s.Phone == s.Target) {
		return errors.New("choose a separate phone")
	}
	if !s.Share && (s.Phone != "" || s.Reader != "") {
		return errors.New("enable sharing before allowing incoming devices")
	}
	return nil
}

// Retry reads the current selection under lock. A stale tab cannot restore
// grants revoked elsewhere or supply any replacement settings.
func (m *Manager) retryDevices() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.Mode != DeviceMode {
		return false
	}
	m.stop()
	m.activate()
	return true
}

func (m *Manager) prepareDevices(next *settings, s Selection) error {
	// An unchanged retry restarts the existing activation with all pins intact.
	if next.Selection == s {
		return nil
	}
	if s.Mode == DeviceMode && s.Grants != (Grants{}) {
		if next.Mode != DeviceMode || m.active == nil {
			return errors.New("start selected devices mode without grants first")
		}
		p := m.active.current()
		if p.State != "ready" || s.SelfID != p.LocalID || s.Tailnet != p.LocalTailnet {
			return errors.New("device or tailnet changed, verify this host again")
		}
		for _, id := range []string{s.Phone, s.Reader, s.Target} {
			if id == "" {
				continue
			}
			found := false
			for _, c := range p.Candidates {
				if c.ID == id {
					found = true
					break
				}
			}
			if !found && id != next.Phone && id != next.Reader && id != next.Target && !m.active.helperCurrent("candidate/"+id) {
				return errors.New("verify device ID in the current peer list")
			}
		}
	}
	if s.Phone == "" {
		next.Generation = ""
	} else if s.Phone != next.Phone || s.SelfID != next.SelfID || s.Tailnet != next.Tailnet || next.Generation == "" {
		var b [16]byte
		rand.Read(b[:])
		next.Generation = hex.EncodeToString(b[:])
	}
	return nil
}

type readerOnly struct{}

// CanManagePhone is evaluated only inside the authenticated peer API.
// Owner modes retain their existing permission. Device-mode readers never
// see registration metadata, even if they supply their own headers.
func CanManagePhone(ctx context.Context) bool { return ctx.Value(readerOnly{}) == nil }

func deviceIPC(a *activation, s Selection, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.ctx.Err() != nil || a.current().State != "ready" {
			http.Error(w, "sharing unavailable", 503)
			return
		}
		if s.Phone == "" || r.Header.Get("X-Hdeck-Phone") != "1" {
			if s.Reader == "" {
				http.Error(w, "device unavailable", 403)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), readerOnly{}, true))
		}
		r.Header.Del("X-Hdeck-Phone")
		next.ServeHTTP(w, r)
	})
}
