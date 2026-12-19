// Command harness-deck-tsnet runs one supervised tsnet node. Build with
// -tags ts_omit_logtail: tsnet otherwise independently stores and uploads logs.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"tailscale.com/util/dnsname"
)

type config struct {
	Key        string `json:"key"`
	Protocol   int    `json:"protocol"`
	StateDir   string `json:"state_dir"`
	Hostname   string `json:"hostname"`
	Share      bool   `json:"share"`
	CoreSocket string `json:"core_socket"`
	DialSocket string `json:"dial_socket"`
	// Devices replaces account ownership with explicit device trust. With
	// no pins and no grants the helper only discovers; it grants nothing.
	Devices bool   `json:"devices"`
	SelfID  string `json:"self_id"`
	Tailnet string `json:"tailnet"`
	Phone   string `json:"phone"`
	Reader  string `json:"reader"`
	Target  string `json:"target"`
}

const protocol = 2

type candidate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	IP   string `json:"ip"`
}

type event struct {
	OwnerPin   string      `json:"owner_pin,omitempty"`
	State      string      `json:"state"`
	URL        string      `json:"url,omitempty"`
	LoginURL   string      `json:"login_url,omitempty"`
	Error      string      `json:"error,omitempty"`
	SelfID     string      `json:"self_id,omitempty"`
	Tailnet    string      `json:"tailnet,omitempty"`
	Candidates []candidate `json:"candidates,omitempty"`
}

func main() {
	log.SetOutput(io.Discard)
	if len(os.Args) == 2 && os.Args[1] == "version" {
		io.WriteString(os.Stdout, strconv.Itoa(protocol))
		return
	}
	// A login event can contain a one-time URL. Never write it to a terminal
	// or a file when invoked outside the core's supervision.
	out, err := os.Stdout.Stat()
	if len(os.Args) != 1 || err != nil || out.Mode()&os.ModeNamedPipe == 0 {
		os.Exit(2)
	}
	syscall.Umask(0077)
	// Never pick up ambient tsnet enrollment credentials or a control override.
	for _, k := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CLIENT_SECRET", "TS_CLIENT_ID", "TS_ID_TOKEN", "TS_AUDIENCE", "TS_CONTROL_URL", "TSNET_FORCE_LOGIN"} {
		os.Unsetenv(k)
	}
	if !supervise(os.Stdin, os.Stdout, launch) {
		os.Exit(1)
	}
}

type emit func(event) bool

func supervise(in io.Reader, out io.Writer, start func(context.Context, config, emit) string) bool {
	enc := json.NewEncoder(out)
	send := func(e event) bool { return enc.Encode(e) == nil }
	r := bufio.NewReaderSize(in, 16<<10)
	line, err := r.ReadSlice('\n')
	var c config
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF || !c.valid() {
		send(event{State: "error", Error: "invalid helper configuration"})
		return false
	}

	// The open input pipe is the parent's lease. A second command, EOF, or
	// a broken pipe revokes it, even if tsnet is blocked starting or closing.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = r.ReadByte()
		cancel()
	}()
	done := make(chan string, 1)
	go func() {
		if ctx.Err() != nil || !send(event{State: "starting"}) {
			done <- "parent pipe unavailable"
			return
		}
		done <- start(ctx, c, send)
	}()
	select {
	case <-ctx.Done():
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		return true
	case reason := <-done:
		if ctx.Err() == nil && reason != "" {
			send(event{State: "error", Error: reason})
			return false
		}
		return true
	}
}

func (c config) valid() bool {
	if c.Protocol != protocol || len(c.Key) != 64 || dnsname.ValidLabel(c.Hostname) != nil ||
		!filepath.IsAbs(c.StateDir) || !filepath.IsAbs(c.DialSocket) ||
		(c.Share && (!filepath.IsAbs(c.CoreSocket) || c.CoreSocket == c.DialSocket)) {
		return false
	}
	grants := []string{c.Phone, c.Reader, c.Target}
	if !c.Devices {
		return c.SelfID == "" && c.Tailnet == "" && c.Phone == "" && c.Reader == "" && c.Target == ""
	}
	// Pins come as a pair. Any grant requires both, and a grant never names
	// this node itself.
	if (c.SelfID == "") != (c.Tailnet == "") ||
		(c.SelfID != "" && (!stableID(c.SelfID) || !tailHost(c.Tailnet))) {
		return false
	}
	for _, g := range grants {
		if g != "" && (c.SelfID == "" || !stableID(g) || g == c.SelfID) {
			return false
		}
	}
	return true
}

// Stable node IDs are opaque, but in practice short and alphanumeric. A
// narrow alphabet keeps them unambiguous inside the device pin preimage.
func stableID(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// Reject links, other owners, or loose permissions. Never chmod or remove
// anything supplied by the parent.
func private(path string, mode os.FileMode) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode() == mode && fi.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func privateDir(dir string) bool {
	return filepath.IsAbs(dir) && os.MkdirAll(dir, 0700) == nil && private(dir, os.ModeDir|0700)
}
