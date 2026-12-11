package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/projects"
	"github.com/TaylorFinklea/harness-deck/internal/status"
)

const statusUsage = `usage:
  harness-deck status check <path>...  check STATUS.md files or project directories
  harness-deck status check --all     check every discovered project
  harness-deck status new [title]     print a starter STATUS.md
`

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		params := args[1:]
		switch args[0] {
		case "check":
			if len(params) == 1 && params[0] == "--all" {
				return checkAllStatus(stdout, stderr)
			}
			if len(params) > 0 && !slices.Contains(params, "--all") {
				return checkStatusPaths(stdout, params)
			}
		case "new":
			if len(params) <= 1 {
				return newStatus(stdout, stderr, params)
			}
		}
	}
	fmt.Fprint(stderr, statusUsage)
	return 2
}

func newStatus(stdout, stderr io.Writer, args []string) int {
	var title string
	if len(args) == 1 {
		title = args[0]
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "harness-deck: status new: %v\n", err)
			return 1
		}
		title = filepath.Base(cwd) + " status"
	}
	fmt.Fprint(stdout, status.Skeleton(title, time.Now()))
	return 0
}

func checkStatusPaths(out io.Writer, paths []string) int {
	code := 0
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			path = status.Path(path)
		}
		if checkStatusFile(out, path, "") == statusInvalid {
			code = 1
		}
	}
	return code
}

func checkAllStatus(out, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "harness-deck: status check: config: %v\n", err)
		return 1
	}
	manager := projects.NewManager(cfg.ScanRoots, cfg.Projects, cfg.ProjectMarkers, projects.StatePath())
	var valid, invalid, missing int
	for _, project := range manager.Discovered() {
		switch checkStatusFile(out, status.Path(project.Path), project.Name) {
		case statusValid:
			valid++
		case statusInvalid:
			invalid++
		case statusMissing:
			missing++
		}
	}
	fmt.Fprintf(out, "%d valid, %d invalid, %d without STATUS.md\n", valid, invalid, missing)
	if invalid > 0 {
		return 1
	}
	return 0
}

type statusCheckResult int

const (
	statusValid statusCheckResult = iota
	statusInvalid
	statusMissing
)

// A project name means discovery mode, where a missing file is expected.
func checkStatusFile(out io.Writer, path, project string) statusCheckResult {
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		fmt.Fprintf(out, "%s: expected a regular file\n", path)
		return statusInvalid
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path)
	}
	if errors.Is(err, fs.ErrNotExist) && project != "" {
		fmt.Fprintf(out, "none  %s\n", project)
		return statusMissing
	}
	if err != nil {
		fmt.Fprintln(out, err)
		return statusInvalid
	}
	_, problems := status.Parse(data)
	for _, problem := range problems {
		fmt.Fprintf(out, "%s:%d: %s\n", path, problem.Line, problem.Message)
	}
	if len(problems) > 0 {
		return statusInvalid
	}
	fmt.Fprintf(out, "ok  %s\n", path)
	return statusValid
}
