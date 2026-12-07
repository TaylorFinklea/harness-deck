package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/config"
)

func callTool(t *testing.T, cfg config.Config, name, args string) (string, bool) {
	t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": json.RawMessage(args)}}
	line, _ := json.Marshal(req)
	r := runOne(t, cfg, string(line))
	if r.Error != nil {
		t.Fatalf("protocol error: %+v", r.Error)
	}
	res := r.Result.(map[string]any)
	isErr, _ := res["isError"].(bool)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	return text, isErr
}

func TestAlertToolsRoundTrip(t *testing.T) {
	cfg := config.Default()
	cfg.Alerts.Dir = t.TempDir()

	out, isErr := callTool(t, cfg, "raise_alert", `{"project":"homelab","title":"Backup failed","source":"claude-code:backup"}`)
	if isErr {
		t.Fatalf("raise: %s", out)
	}
	var raised struct{ ID string }
	_ = json.Unmarshal([]byte(out), &raised)

	if out, _ := callTool(t, cfg, "check_alerts", `{"project":"homelab"}`); out != "no pending instructions" {
		t.Fatalf("empty inbox: %s", out)
	}
	st := alerts.New(cfg.Alerts.Dir)
	if _, err := st.Apply("homelab", raised.ID, alerts.Change{By: alerts.ByUser, Kind: alerts.KindInstruction, Text: "clear the lock"}); err != nil {
		t.Fatal(err)
	}
	if out, _ := callTool(t, cfg, "check_alerts", `{"source":"claude-code:*"}`); !strings.Contains(out, "clear the lock") {
		t.Fatalf("inbox should carry the instruction: %s", out)
	}
	if out, isErr := callTool(t, cfg, "resolve_alert", `{"project":"homelab","id":"`+raised.ID+`","text":"lock cleared"}`); isErr || !strings.Contains(out, "resolved") {
		t.Fatalf("resolve: %s", out)
	}
	if out, _ := callTool(t, cfg, "list_alerts", `{}`); out != "no alerts" {
		t.Fatalf("list after resolve: %s", out)
	}
	if out, isErr := callTool(t, cfg, "raise_alert", `{"project":"../x","title":"t"}`); !isErr {
		t.Fatalf("bad project accepted: %s", out)
	}
}
