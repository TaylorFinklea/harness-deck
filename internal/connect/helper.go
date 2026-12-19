package connect

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Never look up the helper on PATH or relative to the current repository.
func helperPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return ""
	}
	bin := filepath.Join(filepath.Dir(exe), "harness-deck-tsnet")
	if fi, err := os.Lstat(bin); err != nil || !fi.Mode().IsRegular() || fi.Mode()&0111 == 0 {
		return ""
	}
	return bin
}

type launch struct {
	Grants
	Devices    bool   `json:"devices,omitempty"`
	Key        string `json:"key"`
	Protocol   int    `json:"protocol"`
	StateDir   string `json:"state_dir"`
	Hostname   string `json:"hostname"`
	Share      bool   `json:"share"`
	CoreSocket string `json:"core_socket"`
	DialSocket string `json:"dial_socket"`
}

func helperCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin", "TMPDIR=" + os.TempDir()}
	cmd.WaitDelay = time.Second
	return cmd
}

func (m *Manager) builtin(a *activation, s Selection) error {
	if m.helper == "" {
		return errors.New("missing helper, install the full Harness Deck package")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	ver, err := helperCommand(ctx, m.helper, "version").Output()
	cancel()
	if err != nil || strings.TrimSpace(string(ver)) != "2" {
		return errors.New("incompatible Tailscale helper, reinstall both binaries together")
	}
	// Short paths also fit Darwin's sockaddr_un. Only the launching user can
	// enter this random directory; no identity assertion travels over TCP.
	dir, err := os.MkdirTemp("/tmp", "hdeck-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	state, err := filepath.Abs(filepath.Join(m.dir, "tsnet"))
	if err != nil {
		return err
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	c := launch{Key: hex.EncodeToString(nonce[:]), Protocol: 2, Devices: s.Mode == DeviceMode, Grants: s.Grants, StateDir: state, Hostname: s.Hostname, Share: s.Share, CoreSocket: filepath.Join(dir, "core.sock"), DialSocket: filepath.Join(dir, "dial.sock")}
	if s.Share {
		ln, err := net.Listen("unix", c.CoreSocket)
		if err != nil {
			return err
		}
		defer ln.Close()
		if err = os.Chmod(c.CoreSocket, 0600); err != nil {
			return err
		}
		remote := m.remote
		if c.Devices {
			remote = deviceIPC(a, s, remote)
		}
		srv := newServer(authenticatedIPC(c.Key, remote))
		defer srv.Close()
		go srv.Serve(ln)
	}
	a.mu.Lock()
	a.dialSocket, a.key = c.DialSocket, c.Key
	a.mu.Unlock()
	cmd := helperCommand(a.ctx, m.helper)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Cancel = func() error { return stdin.Close() }
	cmd.WaitDelay = 3 * time.Second
	if err = cmd.Start(); err != nil {
		return errors.New("unable to launch built-in Tailscale")
	}
	defer func() {
		stdin.Close()
		// A malformed event is also a reason to retire the child immediately.
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	if err = json.NewEncoder(stdin).Encode(c); err != nil {
		return errors.New("helper handshake failed")
	}
	return readEvents(stdout, a, s)
}

func authenticatedIPC(key string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Hdeck-IPC")), []byte(key)) != 1 {
			http.Error(w, "invalid helper", http.StatusForbidden)
			return
		}
		r.Header.Del("X-Hdeck-IPC")
		next.ServeHTTP(w, r)
	})
}

func (a *activation) helperCurrent(path string) bool {
	a.mu.Lock()
	socket, key := a.dialSocket, a.key
	a.mu.Unlock()
	if key == "" || socket == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(a.ctx, 4*time.Second)
	defer cancel()
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://helper/"+path, nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Hdeck-IPC", key)
	res, err := tr.RoundTrip(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}

func readEvents(r io.Reader, a *activation, s Selection) error {
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		var p struct {
			progress
			OwnerPin string `json:"owner_pin"`
			SelfID   string `json:"self_id"`
			Tailnet  string `json:"tailnet"`
		}
		if json.Unmarshal(scan.Bytes(), &p) != nil {
			break
		}
		switch p.State {
		case "starting":
			continue
		case "ready":
			if _, err := peerURL(p.URL); err != nil {
				return errors.New("invalid Tailscale address")
			}
			if pin, err := hex.DecodeString(p.OwnerPin); err != nil || len(pin) != 32 {
				p.OwnerPin = ""
			}
			if s.Mode == DeviceMode {
				if !stableID.MatchString(p.SelfID) || !strings.HasSuffix(p.Tailnet, ".ts.net") || (s.SelfID != "" && (s.SelfID != p.SelfID || s.Tailnet != p.Tailnet)) {
					return errors.New("Tailscale device or tailnet changed")
				}
			}
			a.update(progress{State: "ready", URL: p.URL, ownerPin: p.OwnerPin, LocalID: p.SelfID, LocalTailnet: p.Tailnet, Candidates: p.Candidates})
		case "login":
			u, err := url.Parse(p.LoginURL)
			if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "login.tailscale.com" && u.Host != "controlplane.tailscale.com") {
				return errors.New("unrecognized Tailscale sign-in address")
			}
			a.update(progress{State: "login", LoginURL: p.LoginURL})
		case "error":
			if p.Error != "" && len(p.Error) < 180 && !strings.ContainsAny(p.Error, "/:\n") {
				return errors.New(p.Error)
			}
			return errors.New("built-in Tailscale could not start")
		default:
			return errors.New("invalid helper event")
		}
	}
	return errors.New("Tailscale helper stopped, reselect built-in mode to retry")
}
