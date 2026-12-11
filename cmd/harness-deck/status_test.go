package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/status"
)

func writeStatusFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStatusCheckPaths(t *testing.T) {
	root := t.TempDir()
	valid := status.Path(root)
	invalid := status.Path(filepath.Join(root, "broken"))
	missing := status.Path(filepath.Join(root, "missing"))
	writeStatusFixture(t, valid, status.Skeleton("Roadmap", time.Now()))
	writeStatusFixture(t, invalid, "# Broken\nAs of 2026-02-30\n## Needs you\n* list\n")

	var stdout, stderr strings.Builder
	if code := cmdStatus([]string{"check", root, valid}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if want := strings.Repeat("ok  "+valid+"\n", 2); stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	stdout.Reset()
	if code := cmdStatus([]string{"check", invalid, missing, valid}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, want := range []string{invalid + ":2: ", invalid + ":4: ", missing, "ok  " + valid + "\n"} {
		if !strings.Contains(stdout.String()+stderr.String(), want) {
			t.Errorf("output missing %q: stdout = %q, stderr = %q", want, stdout.String(), stderr.String())
		}
	}
}

func TestStatusCheckAll(t *testing.T) {
	root := t.TempDir()
	scan := filepath.Join(root, "scan")
	good := filepath.Join(scan, "good")
	bad := filepath.Join(scan, "bad")
	missing := filepath.Join(root, "registered")
	ignored := filepath.Join(scan, "ignored")
	for _, project := range []string{good, bad} {
		writeStatusFixture(t, filepath.Join(project, "marker"), "")
	}
	writeStatusFixture(t, status.Path(good), status.Skeleton("Roadmap", time.Now()))
	writeStatusFixture(t, status.Path(bad), "# Invalid\nAs of wrong\n")
	writeStatusFixture(t, status.Path(ignored), "invalid")
	if err := os.Mkdir(missing, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ScanRoots = []string{scan}
	cfg.ProjectMarkers = []string{"marker"}
	cfg.Projects = []string{missing}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(root, "config.json")
	t.Setenv("HARNESS_DECK_CONFIG", cfgPath)
	writeStatusFixture(t, cfgPath, string(data))
	writeStatusFixture(t, filepath.Join(root, "projects.json"), `{"disabled":["bad"]}`)

	var stdout, stderr strings.Builder
	args := []string{"check", "--all"}
	if code := cmdStatus(args, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if want := "1 valid, 1 invalid, 1 without STATUS.md\n"; !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("output should end with %q: %q", want, stdout.String())
	}
	for _, want := range []string{status.Path(bad) + ":2: ", "ok  " + status.Path(good), "none  registered\n"} {
		if !strings.Contains(stdout.String()+stderr.String(), want) {
			t.Errorf("output missing %q: stdout = %q, stderr = %q", want, stdout.String(), stderr.String())
		}
	}
	if strings.Contains(stdout.String()+stderr.String(), ignored) {
		t.Errorf("checked a project without the configured marker: %q", ignored)
	}

	writeStatusFixture(t, status.Path(bad), status.Skeleton("Fixed", time.Now()))
	stdout.Reset()
	if code := cmdStatus(args, &stdout, &stderr); code != 0 || !strings.HasSuffix(stdout.String(), "2 valid, 0 invalid, 1 without STATUS.md\n") {
		t.Errorf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
}

func TestStatusNew(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "demo-project")
	if err := os.Mkdir(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	for _, tc := range []struct {
		args  []string
		title string
	}{
		{[]string{"new"}, "demo-project status"},
		{[]string{"new", "Custom roadmap"}, "Custom roadmap"},
	} {
		var stdout, stderr strings.Builder
		if code := cmdStatus(tc.args, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("status %v: exit = %d, stderr = %q", tc.args, code, stderr.String())
		}
		board, problems := status.Parse([]byte(stdout.String()))
		if board.Title != tc.title || len(problems) != 0 {
			t.Errorf("status %v generated %q with problems %#v, want title %q", tc.args, stdout.String(), problems, tc.title)
		}
	}
}

func TestStatusUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"check"}, {"check", "--all", "."}, {"new", "too", "many"}} {
		var stdout, stderr strings.Builder
		if code := cmdStatus(args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage:") || stdout.Len() != 0 {
			t.Errorf("status %v: exit = %d, stdout = %q, stderr = %q", args, code, stdout.String(), stderr.String())
		}
	}
}
