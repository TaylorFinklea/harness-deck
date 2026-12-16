package server

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/archify"
	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/store"
)

func TestArchifySnapshotLifecycle(t *testing.T) {
	isolateState(t)
	base := t.TempDir()
	cfg := config.Default()
	cfg.CentralDir = filepath.Join(base, "two", "gallery", ".harness", "reports")
	if cfg.Archify.AutoImport {
		t.Fatal("automatic collection must default off")
	}
	data := []byte("unreviewed viewer")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	run := "archify-" + digest
	for _, prefix := range []string{"one", "two"} {
		root := filepath.Join(base, prefix, "gallery")
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		cfg.Projects = append(cfg.Projects, root)
		dir := filepath.Join(archify.ProjectDir(cfg.CentralDir, root), digest)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		doc := fmt.Sprintf(`{"schema":"harness-deck/report@1","id":"%s","project":"gallery","kind":"archify","title":"%s","status":"done","harness":"archify","created":"2026-01-01T00:00:00Z","blocks":[{"type":"archify","description":"hiddenneedle%s","digest":"%s"}]}`, run, prefix, prefix, digest)
		for name, b := range map[string][]byte{"viewer.html": data, "report.json": []byte(doc)} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if n := len(s.store.Entries()); n != 2 {
		t.Fatalf("%d entries, expected two", n)
	}
	u := "/r/gallery%20%28one%29/" + run
	fake := filepath.Join(base, "answers.json")
	if err := os.WriteFile(fake, []byte(`{"version":1,"responses":{"a":{"value":"not-for-a-visual"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fake, filepath.Join(archify.ProjectDir(cfg.CentralDir, cfg.Projects[0]), digest, "responses.json")); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, h, "/api/projects"); strings.Contains(body, "not-for-a-visual") {
		t.Fatal("loaded answers for a visual")
	}
	code, body := get(t, h, u)
	if code != 200 || !strings.Contains(body, `sandbox="allow-scripts"`) || !strings.Contains(body, "/archify?embed=1") || strings.Contains(body, "unreviewed viewer") {
		t.Fatalf("viewer binding failed (%d)", code)
	}
	if _, body := get(t, h, "/api/search?q=hiddenneedleone"); !strings.Contains(body, run) {
		t.Fatal("description missing from search")
	}
	for _, action := range []string{"archive", "unarchive"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, u+"/"+action, nil))
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
		_, entry, err := s.store.Get("gallery (one)", run)
		if err != nil || entry.Archived != (action == "archive") {
			t.Fatalf("archive state: %+v %v", entry, err)
		}
	}
	if err := s.projects.Toggle("gallery (one)"); err != nil {
		t.Fatal(err)
	}
	s.store.ScanProjects(s.projects.Enabled())
	if n := len(s.store.Entries()); n != 1 {
		t.Fatal("hidden project still listed")
	}
	for _, path := range []string{u, u + "/archify"} {
		if code, _ := get(t, h, path); code != 404 {
			t.Fatalf("%s: %d", path, code)
		}
	}
	if _, body := get(t, h, "/api/search?q=hiddenneedleone"); strings.Contains(body, run) {
		t.Fatal("hidden result leaked")
	}
	if err := s.projects.Toggle("gallery (one)"); err != nil {
		t.Fatal(err)
	}
	s.store.ScanProjects(s.projects.Enabled())
	dir := archify.ProjectDir(cfg.CentralDir, cfg.Projects[0])
	if err := os.WriteFile(filepath.Join(dir, digest, "viewer.html"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(t, h, u+"/archify"); code != 409 {
		t.Fatalf("tampered viewer: %d", code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, u, nil))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, digest+".deleted")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.Projects[0]); err != nil {
		t.Fatal("project removed")
	}
	if len(s.store.Entries()) != 1 {
		t.Fatal("wrong snapshot count after deletion")
	}
}

func TestOfflineHistoryFiltersBeforeCap(t *testing.T) {
	entries := []store.Entry{{ArchifyRoot: "root"}, {ArchifyRoot: "root"}, {Run: "a", Kind: "archify"}, {Run: "b"}, {Run: "c"}}
	h := ordinaryHistory(entries, 2)
	if h == nil || h.Total != 3 || len(h.History) != 2 || h.History[0].Run != "a" {
		t.Fatalf("%+v", h)
	}
	if ordinaryHistory(entries[2:], 2) != nil {
		t.Fatal("ordinary project duplicated")
	}
}
