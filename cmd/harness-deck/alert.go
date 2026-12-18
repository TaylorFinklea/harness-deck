package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/alerts"
	"github.com/TaylorFinklea/harness-deck/internal/config"
)

const alertUsage = `usage: harness-deck alert <command> [flags]

Raise and work alerts: short signals that something needs the user. The user
acks, resolves, or leaves notes in the dashboard's alerts view; a note marked
"ask the agent" is an instruction that lands in the alert's mailbox until an
agent picks it up with ` + "`alert inbox`" + `.

commands:
  raise    --title T [--project P] [--key K] [--severity info|warning|critical]
           [--detail D] [--source S] [--link URL] [--pane PANE]
                     create an alert, or bump the open one with the same key
  inbox    [--project P | --all] [--source S] [--id ID] [--peek] [--hook]
                     print pending instructions and mark them picked up
  note     --id ID [--project P] TEXT
                     add a note (what you did, what you need)
  resolve  --id ID [--project P] [TEXT]
                     close the alert, optionally with a final note
  list     [--project P | --all] [--resolved] [--json]
                     list alerts

--project defaults to the name of the git repository (or directory) you run
the command in, so a hook and a raise from the same repo agree.
`

func cmdAlert(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(os.Stderr, alertUsage)
		if len(args) == 0 {
			os.Exit(2)
		}
		return
	}
	cfg, err := config.Load()
	if err != nil {
		fatal("alert: config", err)
	}
	st := alerts.New(cfg.AlertsDir())
	switch args[0] {
	case "raise":
		alertRaise(st, args[1:])
	case "inbox":
		alertInbox(st, args[1:])
	case "note":
		alertChange(st, "note", args[1:])
	case "resolve":
		alertChange(st, "resolve", args[1:])
	case "list":
		alertList(st, args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown alert command %q\n\n%s", args[0], alertUsage)
		os.Exit(2)
	}
}

// defaultProject names the project the way agents and hooks both can without
// configuration: the git repository root's directory name, else the cwd's.
func defaultProject() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	for d := wd; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return sanitizeProject(filepath.Base(d))
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return sanitizeProject(filepath.Base(wd))
}

func sanitizeProject(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return b.String()
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func alertRaise(st *alerts.Store, args []string) {
	fs := flag.NewFlagSet("alert raise", flag.ExitOnError)
	project := fs.String("project", "", "project name (default: this repo's name)")
	title := fs.String("title", "", "one-line summary (required)")
	key := fs.String("key", "", "dedupe key; repeats of the same key bump one alert (default: from the title)")
	sev := fs.String("severity", "warning", "info | warning | critical (Web Push for warning and critical, native iPhone only for critical)")
	detail := fs.String("detail", "", "a few lines of detail (markdown is shown as text)")
	source := fs.String("source", "", "who is raising it, e.g. claude-code:backup-check")
	link := fs.String("link", "", "optional link, e.g. /r/<project>/<run> for a report")
	pane := fs.String("pane", "", "herdr pane id of this agent, so instructions can be typed into it")
	_ = fs.Parse(args)
	if *project == "" {
		*project = defaultProject()
	}
	res, err := st.Raise(alerts.RaiseInput{
		Project: *project, Key: *key, Title: *title, Severity: *sev,
		Detail: *detail, Source: *source, Link: *link, Pane: *pane,
	})
	if err != nil {
		fatal("alert raise", err)
	}
	printJSON(map[string]any{
		"project": res.Alert.Project, "id": res.Alert.ID, "key": res.Alert.Key,
		"state": res.Alert.State, "count": res.Alert.Count,
		"created": res.Created, "reopened": res.Reopened,
	})
}

func alertInbox(st *alerts.Store, args []string) {
	fs := flag.NewFlagSet("alert inbox", flag.ExitOnError)
	project := fs.String("project", "", "project name (default: this repo's name)")
	all := fs.Bool("all", false, "every project")
	source := fs.String("source", "", "only alerts from this source (a trailing * matches a prefix)")
	id := fs.String("id", "", "only this alert")
	peek := fs.Bool("peek", false, "show without marking picked up")
	hook := fs.Bool("hook", false, "print plain text for a SessionStart / UserPromptSubmit hook (nothing when empty)")
	by := fs.String("by", "", "who is picking these up, shown on the alert (default: an agent, or a session hook with --hook)")
	_ = fs.Parse(args)
	f := alerts.Filter{Source: *source, ID: *id}
	if !*all {
		f.Project = *project
		if f.Project == "" {
			f.Project = defaultProject()
		}
	}
	who := *by
	if who == "" && *hook {
		who = "a session hook"
	}
	got, err := st.Inbox(f, who, *peek)
	if err != nil {
		if *hook {
			return // a hook must never break the session
		}
		fatal("alert inbox", err)
	}
	if !*hook {
		if got == nil {
			got = []alerts.Delivery{}
		}
		printJSON(got)
		return
	}
	if len(got) == 0 {
		return
	}
	bin := "harness-deck"
	var b strings.Builder
	b.WriteString("The user left instructions on Harness Deck alerts for this project. Act on them as part of this session:\n")
	for _, d := range got {
		fmt.Fprintf(&b, "\n- Alert %q (%s, id %s)\n", d.Title, d.Severity, d.ID)
		for _, n := range d.Instructions {
			fmt.Fprintf(&b, "  Instruction: %s\n", n.Text)
		}
		fmt.Fprintf(&b, "  Report back: %s alert note --project %s --id %s \"what you did\"  (or `alert resolve` when fixed)\n", bin, d.Project, d.ID)
	}
	fmt.Print(b.String())
}

func alertChange(st *alerts.Store, action string, args []string) {
	fs := flag.NewFlagSet("alert "+action, flag.ExitOnError)
	project := fs.String("project", "", "project name (default: this repo's name)")
	id := fs.String("id", "", "alert id (required)")
	_ = fs.Parse(args)
	if *project == "" {
		*project = defaultProject()
	}
	text := strings.Join(fs.Args(), " ")
	c := alerts.Change{By: alerts.ByAgent, Kind: alerts.KindComment, Text: text}
	if action != "note" {
		c.Action = action
	}
	res, err := st.Apply(*project, *id, c)
	if err != nil {
		fatal("alert "+action, err)
	}
	fmt.Printf("%s/%s: %s\n", res.Alert.Project, res.Alert.ID, res.Alert.State)
}

func alertList(st *alerts.Store, args []string) {
	fs := flag.NewFlagSet("alert list", flag.ExitOnError)
	project := fs.String("project", "", "project name (default: this repo's name)")
	all := fs.Bool("all", false, "every project")
	resolved := fs.Bool("resolved", false, "include resolved alerts")
	asJSON := fs.Bool("json", false, "JSON output")
	_ = fs.Parse(args)
	f := alerts.Filter{Active: !*resolved}
	if !*all {
		f.Project = *project
		if f.Project == "" {
			f.Project = defaultProject()
		}
	}
	list, err := st.List(f)
	if err != nil {
		fatal("alert list", err)
	}
	if *asJSON {
		if list == nil {
			list = []alerts.Alert{}
		}
		printJSON(list)
		return
	}
	if len(list) == 0 {
		fmt.Println("no alerts")
		return
	}
	for _, a := range list {
		pending := ""
		if n := len(a.Pending()); n > 0 {
			pending = fmt.Sprintf("  [%d instruction(s) pending]", n)
		}
		fmt.Printf("%-9s %-8s %s/%s  %s (x%d)%s\n", a.State, a.Severity, a.Project, a.ID, a.Title, a.Count, pending)
	}
}
