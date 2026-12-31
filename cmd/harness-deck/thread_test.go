package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/thread"
)

func TestThreadAddNeedsATypedYes(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	garden := filepath.Join(root, "garden")
	if err := os.MkdirAll(filepath.Join(garden, ".docs/ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(garden, link); err != nil {
		t.Fatal(err)
	}
	app := &thread.App{Dir: filepath.Join(root, "new", "Thread")}
	args := []string{"--name", "Garden", "--checkout", link}
	run := func(answer string, terminal bool) (string, error) {
		var out strings.Builder
		err := threadAdd(app, args, strings.NewReader(answer), terminal, &out)
		return out.String(), err
	}
	for _, c := range []struct {
		answer   string
		terminal bool
	}{{"yes\n", false}, {"", true}, {"no\n", true}, {"y\n", true}, {"yes please\n", true}} {
		out, err := run(c.answer, c.terminal)
		if err == nil {
			t.Errorf("%+v was enough", c)
		}
		// What is read is named with its real folder before the question.
		for _, want := range []string{garden, "status board", "until 7 days after", "Nothing goes to a model", app.Dir} {
			if !strings.Contains(out, want) {
				t.Errorf("%+v: %q is missing in %s", c, want, out)
			}
		}
		if _, err := os.Stat(filepath.Dir(app.Dir)); !os.IsNotExist(err) {
			t.Fatalf("%+v left something behind", c)
		}
	}
	if _, err := run("yes\n", true); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := threadList(app, &out); err != nil || out.String() != "Garden\n  "+garden+"\n" {
		t.Error(err, out.String())
	}
	// Adding it again with other folders says first what would go.
	if again, err := run("yes\n", true); err != nil || strings.Contains(again, "deletes what it kept") {
		t.Errorf("nothing goes: %v, %s", err, again)
	}
	shed := filepath.Join(root, "shed")
	if err := os.MkdirAll(filepath.Join(shed, ".docs/ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	args = []string{"--name", "Garden", "--checkout", shed}
	said, err := run("no\n", true)
	if _, after, ok := strings.Cut(said, "deletes what it kept"); err == nil || !ok || !strings.Contains(after, garden) || !strings.Contains(after, "yes to replace it") {
		t.Errorf("%v, %s", err, said)
	}
	out.Reset()
	if err := threadList(app, &out); err != nil || out.String() != "Garden\n  "+garden+"\n" {
		t.Error(err, out.String())
	}
	args = []string{"--name=--all", "--checkout", shed}
	if _, err := run("yes\n", true); err == nil {
		t.Error("removing this project would remove every project")
	}
	if err := threadRemove(app, []string{"Beans"}, &out); err == nil {
		t.Error("it removed what was never added")
	}
	if err := threadRemove(app, []string{"Garden"}, &out); err != nil {
		t.Error(err)
	}
	out.Reset()
	if err := threadList(app, &out); err != nil || !strings.Contains(out.String(), "reads nothing") {
		t.Error(err, out.String())
	}
	for _, args := range [][]string{nil, {"--name", "Garden"}, {"--checkout", garden}, {"--name", "Garden", "--checkout", garden, "more"}, {"--nope"}} {
		if err := threadAdd(app, args, strings.NewReader("yes\n"), true, &out); !errors.Is(err, flag.ErrHelp) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// Reports and sessions name a folder as it is, and not as somebody typed it.
func TestAFolderKeepsItsOwnSpelling(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	garden := filepath.Join(root, "Code", "garden")
	if err := os.MkdirAll(garden, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := realPath(garden); err != nil || got != garden {
		t.Error(got, err)
	}
	typed := filepath.Join(root, "code", "Garden")
	if _, err := os.Stat(typed); err != nil {
		t.Skip("this disk tells upper and lower case apart")
	}
	if got, err := realPath(typed); err != nil || got != garden {
		t.Error(got, err)
	}
}

func TestThreadOpensOnlyWhenItIsOn(t *testing.T) {
	t.Setenv("HARNESS_DECK_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	var cfg config.Config
	cfg.Thread.Dir = filepath.Join(t.TempDir(), "Thread")
	if err := threadOpen(cfg, nil); err == nil || !strings.Contains(err.Error(), "Thread is off") {
		t.Error(err)
	}
	cfg.Thread.Enabled = true
	if err := threadOpen(cfg, nil); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Error(err)
	}
	if left, _ := os.ReadDir(cfg.Thread.Dir); len(left) != 0 {
		t.Errorf("%v", left)
	}
}

func TestAConversationIsFoundByItsID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	id := "01a2b3c4-0000-7000-8000-000000000001"
	if _, err := conversationFile(id); err == nil {
		t.Error("there is none")
	}
	file := filepath.Join(home, ".codex/sessions/2026/12/30/rollout-2026-12-30T10-00-00-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := conversationFile(id); err != nil || got != file {
		t.Error(got, err)
	}
	if got, err := conversationFile("~/x.jsonl"); err != nil || got != filepath.Join(home, "x.jsonl") {
		t.Error(got, err)
	}
}
