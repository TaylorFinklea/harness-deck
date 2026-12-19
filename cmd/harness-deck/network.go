package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/connect"
)

func localConsole(cfg config.Config) string {
	if addr := connect.ConsoleURL(); addr != "" {
		return addr
	}
	return cfg.BaseURL()
}

const networkUsage = `hdeck network status
hdeck network set local
hdeck network set builtin [--hostname NAME] [--share]
hdeck network set builtin-devices [--hostname NAME] [--share] [--self ID --tailnet SUFFIX] [--phone ID] [--reader ID] [--target ID]
  Start without grants to inspect local_id, local_tailnet and candidates.
  Each set replaces all grants. Verify stable IDs independently first.
hdeck network set system [--share]
hdeck network set custom
hdeck network add https://HOST.TAILNET.ts.net[:7420]
hdeck network remove HOST_ID
hdeck network forget --confirm

Start the local service first. Built-in and system modes can connect out.
--share also serves the owner-only API. System sharing requests an HTTPS
certificate. Custom restores the listener configured in config.json.
Forget erases the disabled helper's local identity, not the tailnet record.`

func requestNetwork(path string, body any) (connect.Status, error) {
	var state connect.Status
	addr := connect.ConsoleURL()
	if addr == "" {
		return state, errors.New("start the local service first")
	}
	method := "GET"
	var raw []byte
	if body != nil {
		method = "POST"
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return state, err
		}
	}
	req, err := http.NewRequest(method, addr+"/api/local/"+path, bytes.NewReader(raw))
	if err != nil {
		return state, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hdeck-Local", "1")
	tr := http.Transport{DisableKeepAlives: true}
	client := http.Client{Timeout: 16 * time.Second, Transport: &tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return state, errors.New("local console unavailable, check the Harness Deck service")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return state, fmt.Errorf("local console (%d): %q", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&state) != nil || state.HostID == "" {
		return state, errors.New("invalid Harness Deck console response")
	}
	return state, nil
}

func cmdNetwork(args []string) {
	path := "network"
	var body any
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "status":
	case len(args) >= 2 && args[0] == "set":
		flags := flag.NewFlagSet("network set", flag.ExitOnError)
		share := flags.Bool("share", false, "enable incoming owner connections")
		name := flags.String("hostname", "", "built-in node name")
		var g connect.Grants
		flags.StringVar(&g.SelfID, "self", "", "verified local node ID")
		flags.StringVar(&g.Tailnet, "tailnet", "", "verified tailnet suffix")
		flags.StringVar(&g.Phone, "phone", "", "incoming phone with push")
		flags.StringVar(&g.Reader, "reader", "", "incoming desktop")
		flags.StringVar(&g.Target, "target", "", "outbound Deck host")
		flags.Parse(args[2:])
		if flags.NArg() != 0 {
			fatal("network", errors.New(networkUsage))
		}
		body = connect.Selection{Grants: g, Mode: args[1], Share: *share, Hostname: *name}
	case len(args) == 2 && args[0] == "add":
		path = "peers"
		body = map[string]string{"url": args[1]}
	case len(args) == 2 && args[0] == "remove":
		path = "peers"
		body = map[string]string{"remove": args[1]}
	case len(args) == 2 && args[0] == "forget" && args[1] == "--confirm":
		body = map[string]bool{"forget": true}
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		fmt.Println(networkUsage)
		return
	default:
		fmt.Fprintln(os.Stderr, networkUsage)
		os.Exit(2)
	}
	s, err := requestNetwork(path, body)
	if err != nil {
		fatal("network", err)
	}
	// Keep the one-time authentication URL out of terminal logs. Forward the
	// loopback console over SSH when using a machine without a browser.
	s.LoginURL = ""
	json.NewEncoder(os.Stdout).Encode(s)
	if s.State == "login" || s.State == "starting" && connect.UsesHelper(s.Mode) {
		fmt.Fprintf(os.Stderr, "To finish sign-in, open Hosts at %s (on a headless host forward that same port over SSH).\n", connect.ConsoleURL())
	}
	if s.State == "error" {
		os.Exit(1)
	}
}

func activeNetwork(cfg config.Config) (config.Config, checkResult, bool) {
	s, err := requestNetwork("network", nil)
	if err != nil {
		return cfg, checkResult{}, false
	}
	result := checkResult{Name: "network", Status: statusOK, Detail: s.Mode + " · " + s.State}
	switch s.State {
	case "error":
		result.Status = statusFail
		result.Detail += " · " + s.Error
		result.Fix = "open Hosts or run hdeck network set local to disable remote access"
	case "starting", "login":
		result.Status = statusWarn
		result.Fix = "open Hosts to finish connecting"
	}
	if !s.Helper && !connect.UsesHelper(s.Mode) {
		result.Detail += " · core only (install full package for built-in Tailscale)"
	}
	if s.Mode != "custom" {
		if s.CustomAvailable {
			result.Detail += " · full dashboard settings in config.json are inactive"
			if result.Status == statusOK {
				result.Status = statusWarn
				result.Fix = "for the legacy web dashboard, check your access settings then run hdeck network set custom"
			}
		}
		cfg.TLS = config.TLSConfig{}
		cfg.Bind = "127.0.0.1"
		cfg.PublicURL = ""
		u, _ := url.Parse(connect.ConsoleURL())
		if u != nil {
			if n, err := strconv.Atoi(u.Port()); err == nil {
				cfg.Port = n
			}
		}
	}
	return cfg, result, true
}
