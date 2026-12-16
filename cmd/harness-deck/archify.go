package main

import (
	"fmt"
	"path/filepath"

	"github.com/TaylorFinklea/harness-deck/internal/archify"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/projects"
)

func cmdArchify(args []string) error {
	if len(args) != 4 || args[0] != "import" || args[2] != "--project" || args[3] == "" {
		return fmt.Errorf("usage: hdeck archify import <file.html> --project <root>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	root, err := filepath.Abs(args[3])
	if err != nil {
		return err
	}
	html, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	pm := projects.NewManager(cfg.ScanRoots, cfg.Projects, cfg.ProjectMarkers, projects.StatePath())
	central := config.Expand(cfg.CentralDir)
	target := archify.ProjectDir(central, root)
	for _, p := range pm.Enabled() {
		if archify.ProjectDir(central, p.Path) != target {
			continue
		}
		id, err := archify.ImportInto(target, p.Path, html)
		if err != nil {
			return err
		}
		fmt.Printf("Imported %s/%s\n", p.Name, id)
		return nil
	}
	return fmt.Errorf("project must be registered and enabled in Harness Deck")
}
