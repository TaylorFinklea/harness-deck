package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
)

// registerAlertTools binds the alert tools: the MCP twins of
// `harness-deck alert raise|inbox|note|resolve|list`.
func (s *Server) registerAlertTools() {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	s.register(Tool{
		Name: "raise_alert",
		Description: "Raise an alert when something needs the user's attention (a failing check, a " +
			"blocked job, an incident needing intervention). Use sparingly: alerts page the user's " +
			"phone. Raising again with the same key bumps the existing alert's count instead of " +
			"paging again; raising on a resolved alert reopens it.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project":  str("project name, usually the repo's directory name"),
				"title":    str("one-line summary"),
				"key":      str("dedupe key for this condition (default: derived from the title)"),
				"severity": map[string]any{"type": "string", "enum": []string{"info", "warning", "critical"}, "description": "warning (default) and critical page the user; info does not"},
				"detail":   str("a few lines of detail"),
				"source":   str("who is raising it, e.g. claude-code:backup-check"),
				"link":     str("optional link, e.g. /r/<project>/<run> for a report"),
			},
			"required": []string{"project", "title"},
		},
	}, s.toolRaiseAlert)

	s.register(Tool{
		Name: "check_alerts",
		Description: "Return instructions the user left on alerts (\"ask the agent to do this\") that no " +
			"agent has picked up yet, and mark them picked up. Call at the start of work in a " +
			"project. Pickup does not prove completion. Verify first, then reply on the same alert with note_alert or resolve_alert.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": str("project name (omit for every project)"),
				"source":  str("only alerts from this source; a trailing * matches a prefix"),
				"id":      str("only this alert"),
				"peek":    map[string]any{"type": "boolean", "description": "return without marking picked up"},
			},
		},
	}, s.toolCheckAlerts)

	s.register(Tool{
		Name:        "note_alert",
		Description: "Add a note to an alert: what you did, or what you need from the user.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": str("project name"),
				"id":      str("alert id"),
				"text":    str("the note"),
			},
			"required": []string{"project", "id", "text"},
		},
	}, s.toolNoteAlert)

	s.register(Tool{
		Name:        "resolve_alert",
		Description: "Resolve only after verifying the condition has cleared. Include the finding and verification in the final note.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project": str("project name"),
				"id":      str("alert id"),
				"text":    str("optional final note"),
			},
			"required": []string{"project", "id"},
		},
	}, s.toolResolveAlert)

	s.register(Tool{
		Name:        "list_alerts",
		Description: "List alerts (unresolved by default), optionally for one project.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project":  str("optional filter"),
				"resolved": map[string]any{"type": "boolean", "description": "include resolved alerts"},
			},
		},
	}, s.toolListAlerts)
}

func (s *Server) alertStore() *alerts.Store { return alerts.New(s.cfg.AlertsDir()) }

func jsonOK(v any) ToolCallResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErr(err.Error())
	}
	return toolOK(string(b))
}

func (s *Server) toolRaiseAlert(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var a struct {
		Project, Title, Key, Severity, Detail, Source, Link string
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	res, err := s.alertStore().Raise(alerts.RaiseInput{
		Project: a.Project, Title: a.Title, Key: a.Key, Severity: a.Severity,
		Detail: a.Detail, Source: a.Source, Link: a.Link,
	})
	if err != nil {
		return toolErr(err.Error()), nil
	}
	return jsonOK(map[string]any{
		"project": res.Alert.Project, "id": res.Alert.ID, "key": res.Alert.Key,
		"state": res.Alert.State, "count": res.Alert.Count,
		"created": res.Created, "reopened": res.Reopened,
	}), nil
}

func (s *Server) toolCheckAlerts(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var a struct {
		Project, Source, ID string
		Peek                bool
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return toolErr("bad arguments: " + err.Error()), nil
		}
	}
	got, err := s.alertStore().Inbox(alerts.Filter{Project: a.Project, Source: a.Source, ID: a.ID}, "an agent (MCP)", a.Peek)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if len(got) == 0 {
		return toolOK("no pending instructions"), nil
	}
	return jsonOK(got), nil
}

type alertRef struct {
	Project string `json:"project"`
	ID      string `json:"id"`
	Text    string `json:"text"`
}

func (s *Server) alertChange(raw json.RawMessage, action string) (ToolCallResult, error) {
	var a alertRef
	if err := json.Unmarshal(raw, &a); err != nil {
		return toolErr("bad arguments: " + err.Error()), nil
	}
	res, err := s.alertStore().Apply(a.Project, a.ID, alerts.Change{Action: action, By: alerts.ByAgent, Kind: alerts.KindComment, Text: a.Text})
	if err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("%s/%s: %s", res.Alert.Project, res.Alert.ID, res.Alert.State)), nil
}

func (s *Server) toolNoteAlert(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	return s.alertChange(raw, "")
}

func (s *Server) toolResolveAlert(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	return s.alertChange(raw, "resolve")
}

func (s *Server) toolListAlerts(_ context.Context, raw json.RawMessage) (ToolCallResult, error) {
	var a struct {
		Project  string
		Resolved bool
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return toolErr("bad arguments: " + err.Error()), nil
		}
	}
	list, err := s.alertStore().List(alerts.Filter{Project: a.Project, Active: !a.Resolved})
	if err != nil {
		return toolErr(err.Error()), nil
	}
	if len(list) == 0 {
		return toolOK("no alerts"), nil
	}
	var b strings.Builder
	for _, x := range list {
		fmt.Fprintf(&b, "%s %s %s/%s %q x%d pending=%d\n", x.State, x.Severity, x.Project, x.ID, x.Title, x.Count, len(x.Pending()))
	}
	return toolOK(b.String()), nil
}
