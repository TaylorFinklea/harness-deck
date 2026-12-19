package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/TaylorFinklea/harness-deck/internal/archify"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/projects"
	"github.com/TaylorFinklea/harness-deck/internal/status"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

func cmdArchify(args []string) error {
	var project, html, hash string
	switch {
	case len(args) == 3 && args[0] == "roadmap" && args[1] == "--project":
		project = args[2]
	case (len(args) == 4 || len(args) == 6 && args[4] == "--roadmap" && args[5] != "") && args[0] == "import" && args[1] != "" && args[2] == "--project":
		project = args[3]
		var err error
		html, err = filepath.Abs(args[1])
		if err != nil {
			return err
		}
		if len(args) == 6 {
			hash = args[5]
		}
	default:
		return fmt.Errorf("usage: hdeck archify import <file.html> --project <root> [--roadmap <sha256>] or hdeck archify roadmap --project <root>")
	}
	if project == "" {
		return fmt.Errorf("project root required")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	root, err := filepath.Abs(project)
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
		var id string
		if html == "" || hash != "" {
			canonical, resolveErr := filepath.EvalSymlinks(root)
			if resolveErr != nil || archify.ProjectDir(central, canonical) != target {
				return fmt.Errorf("project path changed")
			}
			if html == "" {
				return checkRoadmap(cfg, p, canonical)
			}
			id, err = archify.ImportRoadmap(central, canonical, html, hash)
		} else {
			id, err = archify.ImportInto(target, p.Path, html)
		}
		if err != nil {
			return err
		}
		fmt.Printf("Imported %s/%s\n", p.Name, id)
		return nil
	}
	return fmt.Errorf("project must be registered and enabled in Harness Deck")
}

func checkRoadmap(cfg config.Config, p projects.Project, canonical string) error {
	dir, err := os.OpenRoot(canonical)
	if err != nil {
		return err
	}
	defer dir.Close()
	hash, err := status.CheckedFingerprint(dir)
	if err != nil {
		return err
	}
	index := store.New(cfg)
	index.ScanProjects([]projects.Project{p})
	for _, e := range index.Entries() {
		if e.ArchifyRoot == p.Path && e.BoardHash == hash && !e.Archived {
			if _, err := archify.VerifiedViewer(e.Dir); err != nil {
				return err
			}
			fmt.Println(hash, e.Run)
			return nil
		}
	}
	fmt.Println(hash)
	return nil
}
