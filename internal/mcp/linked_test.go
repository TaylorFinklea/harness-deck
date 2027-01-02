package mcp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/config"
)

// Deck does not show a report behind a link in a project, so none is written or read there.
func TestReportsBehindALinkAreRefused(t *testing.T) {
	root := t.TempDir()
	repo, elsewhere, real, central := filepath.Join(root, "repo"), filepath.Join(root, "elsewhere"), filepath.Join(root, "real"), filepath.Join(root, "central")
	if err := errors.Join(os.Mkdir(repo, 0o755), os.Mkdir(elsewhere, 0o755), os.Mkdir(real, 0o755), os.Symlink(elsewhere, filepath.Join(repo, ".harness")), os.Symlink(real, central)); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: config.Config{CentralDir: central}}
	if dir, err := s.runDir("garden", "one", repo); err == nil {
		t.Errorf("went to %s", dir)
	}
	if dir, err := s.runDir("garden", "one", ""); err != nil || dir != filepath.Join(central, "garden", "one") {
		t.Errorf("Deck's own folder can be a link: %s %v", dir, err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(real, "garden")); err != nil {
		t.Fatal(err)
	}
	if dir, err := s.runDir("garden", "one", ""); err == nil {
		t.Errorf("went to %s", dir)
	}
}
