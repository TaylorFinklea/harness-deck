package alerts

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Fixer is one configured "spawn an agent to act on an instruction" rule.
// The command comes from config only, never from an alert: an alert is
// written by any agent that can reach the store, so letting it name a command
// would hand every alert writer code execution.
type Fixer struct {
	// Name labels the fixer in notes and logs.
	Name string `json:"name"`
	// Projects limits the fixer to these alert projects (empty = any).
	Projects []string `json:"projects,omitempty"`
	// Sources limits the fixer to alerts whose source matches one entry,
	// exactly or by prefix when the entry ends in '*' (empty = any).
	Sources []string `json:"sources,omitempty"`
	// Command is the argv to run — no shell. "{prompt}", "{alert_id}" and
	// "{project}" inside any argument are replaced. The same values are also
	// in the environment as HDECK_PROMPT, HDECK_ALERT_ID, HDECK_ALERT_PROJECT.
	Command []string `json:"command"`
	// Dir is the working directory. Empty means the project's root as the
	// dashboard discovered it; a fixer with neither is skipped.
	Dir string `json:"dir,omitempty"`
	// TimeoutMin bounds one run (default 30).
	TimeoutMin int `json:"timeout_min,omitempty"`
}

// Validate checks a fixer at config load.
func (f Fixer) Validate() error {
	if strings.TrimSpace(f.Name) == "" {
		return errors.New("name is required")
	}
	if len(f.Command) == 0 || strings.TrimSpace(f.Command[0]) == "" {
		return errors.New("command is required (an argv array, e.g. [\"claude\", \"-p\", \"{prompt}\"])")
	}
	if f.TimeoutMin < 0 {
		return errors.New("timeout_min must not be negative")
	}
	return nil
}

// Matches reports whether the fixer applies to an alert.
func (f Fixer) Matches(a Alert) bool {
	if len(f.Projects) > 0 && !contains(f.Projects, a.Project) {
		return false
	}
	if len(f.Sources) > 0 {
		ok := false
		for _, s := range f.Sources {
			if p, wild := strings.CutSuffix(s, "*"); wild {
				ok = strings.HasPrefix(a.Source, p)
			} else {
				ok = a.Source == s
			}
			if ok {
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Prompt is the task handed to a fixer: the alert, the user's instructions,
// and how to report back. bin is the harness-deck executable to call.
func Prompt(a Alert, pending []Note, bin string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are acting on a Harness Deck alert. The user left you instructions.\n\n")
	fmt.Fprintf(&b, "Alert: %s\nSeverity: %s\nProject: %s\nAlert id: %s\n", a.Title, a.Severity, a.Project, a.ID)
	if a.Source != "" {
		fmt.Fprintf(&b, "Raised by: %s\n", a.Source)
	}
	if a.Detail != "" {
		fmt.Fprintf(&b, "Detail:\n%s\n", a.Detail)
	}
	b.WriteString("\nInstructions from the user:\n")
	for _, n := range pending {
		fmt.Fprintf(&b, "- %s\n", n.Text)
	}
	fmt.Fprintf(&b, "\nWhen you finish, report back on the alert so the user sees it:\n")
	fmt.Fprintf(&b, "  %s alert note --project %s --id %s \"what you did\"\n", bin, a.Project, a.ID)
	fmt.Fprintf(&b, "If the problem is fixed, resolve it instead:\n")
	fmt.Fprintf(&b, "  %s alert resolve --project %s --id %s \"what you did\"\n", bin, a.Project, a.ID)
	b.WriteString("If you cannot do it, leave a note saying why and what you need from the user.\n")
	return b.String()
}

// Runner launches fixers for alerts with pending instructions. One run per
// alert at a time; an instruction that arrives mid-run is picked up by a
// follow-up run when the current one exits.
type Runner struct {
	Store  *Store
	Fixers []Fixer
	// ProjectDir resolves a project name to its root (may return "").
	ProjectDir func(project string) string
	// Bin is the harness-deck executable named in the prompt.
	Bin string
	// OnChange is called after the runner writes to an alert.
	OnChange func()

	mu      sync.Mutex
	running map[string]bool
	// exec is swappable for tests.
	exec func(ctx context.Context, f Fixer, dir string, args, env []string, logPath string) (int, error)
}

// Find returns the first fixer matching the alert.
func (r *Runner) Find(a Alert) (Fixer, bool) {
	if r == nil {
		return Fixer{}, false
	}
	for _, f := range r.Fixers {
		if f.Matches(a) {
			return f, true
		}
	}
	return Fixer{}, false
}

// Start launches a fixer for the alert's pending instructions, if one is
// configured and none is already running for it. It returns the fixer's name
// when one was started.
func (r *Runner) Start(project, id string) (string, error) {
	if r == nil || len(r.Fixers) == 0 {
		return "", nil
	}
	key := project + "/" + id
	r.mu.Lock()
	if r.running == nil {
		r.running = map[string]bool{}
	}
	if r.running[key] {
		r.mu.Unlock()
		return "", nil // the follow-up run after this one picks it up
	}
	r.running[key] = true
	r.mu.Unlock()

	name, err := r.launch(project, id)
	if name == "" || err != nil {
		r.mu.Lock()
		delete(r.running, key)
		r.mu.Unlock()
	}
	return name, err
}

func (r *Runner) launch(project, id string) (string, error) {
	a, err := r.Store.Get(project, id)
	if err != nil {
		return "", err
	}
	if len(a.Pending()) == 0 {
		return "", nil
	}
	f, ok := r.Find(a)
	if !ok {
		return "", nil
	}
	dir := expandHome(f.Dir)
	if dir == "" && r.ProjectDir != nil {
		dir = r.ProjectDir(project)
	}
	if dir == "" {
		_, _ = r.Store.SetFixer(project, id, FixerRun{Name: f.Name, Started: r.Store.now(), Finished: ptrTime(r.Store.now()), Error: "no working directory"},
			fmt.Sprintf("Fixer %q not started: no dir configured and project %q was not found among the dashboard's projects.", f.Name, project))
		r.changed()
		return "", nil
	}
	// Claim under the store lock: only instructions this run now owns are
	// acted on. If a hook or check_alerts took them first, there is nothing
	// left and no fixer starts.
	a, pending, err := r.Store.Claim(project, id, "fixer "+f.Name)
	if err != nil {
		return "", err
	}
	if len(pending) == 0 {
		return "", nil
	}
	seq := pending[len(pending)-1].Seq
	prompt := Prompt(a, pending, r.Bin)
	args := make([]string, len(f.Command))
	for i, arg := range f.Command {
		arg = strings.ReplaceAll(arg, "{prompt}", prompt)
		arg = strings.ReplaceAll(arg, "{alert_id}", id)
		arg = strings.ReplaceAll(arg, "{project}", project)
		args[i] = arg
	}
	env := append(os.Environ(), "HDECK_PROMPT="+prompt, "HDECK_ALERT_ID="+id, "HDECK_ALERT_PROJECT="+project)
	logPath := r.Store.LogPath(project, id)

	started := r.Store.now()
	if _, err := r.Store.SetFixer(project, id, FixerRun{Name: f.Name, Seq: seq, Started: started, Log: logPath},
		fmt.Sprintf("Fixer %q started in %s.", f.Name, dir)); err != nil {
		return "", err
	}
	r.changed()

	timeout := time.Duration(f.TimeoutMin) * time.Minute
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	run := r.exec
	if run == nil {
		run = execFixer
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		code, err := run(ctx, f, dir, args, env, logPath)
		timedOut := ctx.Err() == context.DeadlineExceeded
		cancel()
		fin := r.Store.now()
		res := FixerRun{Name: f.Name, Seq: seq, Started: started, Finished: &fin, Log: logPath}
		var note string
		switch {
		case timedOut:
			res.Error = "timed out"
			note = fmt.Sprintf("Fixer %q timed out after %s.", f.Name, timeout)
		case err != nil:
			res.Error = err.Error()
			note = fmt.Sprintf("Fixer %q failed to run: %v", f.Name, err)
		default:
			res.Exit = &code
			note = fmt.Sprintf("Fixer %q exited with code %d.", f.Name, code)
		}
		if _, werr := r.Store.SetFixer(project, id, res, note); werr != nil {
			log.Printf("harness-deck: alert %s/%s: record fixer result: %v", project, id, werr)
		}
		r.mu.Lock()
		delete(r.running, project+"/"+id)
		r.mu.Unlock()
		r.changed()
		// Instructions that arrived during the run get their own run.
		if a, err := r.Store.Get(project, id); err == nil && len(a.Pending()) > 0 {
			if _, err := r.Start(project, id); err != nil {
				log.Printf("harness-deck: alert %s/%s: follow-up fixer: %v", project, id, err)
			}
		}
	}()
	return f.Name, nil
}

func (r *Runner) changed() {
	if r.OnChange != nil {
		r.OnChange()
	}
}

func execFixer(ctx context.Context, _ Fixer, dir string, args, env []string, logPath string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return -1, err
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return -1, err
	}
	defer lf.Close()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.WaitDelay = 10 * time.Second
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

func ptrTime(t time.Time) *time.Time { return &t }

func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/"))
}
