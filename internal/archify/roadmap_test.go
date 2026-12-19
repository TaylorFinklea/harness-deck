package archify

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/status"
)

func TestRoadmapImport(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	central := filepath.Join(base, "reports")
	project := filepath.Join(base, "atlas")
	board := "# Atlas\nAs of 2026-12-18\n\n## Release\n### [now] Maps\n"
	write(t, status.Path(project), board)
	a := status.Fingerprint([]byte(board))
	html, _ := fixture(t, filepath.Join(project, ".archify", "first"), "", "explainer", page)
	first := digestOf([]byte(page))
	dir := filepath.Join(ProjectDir(central, project), first)
	report := filepath.Join(dir, "report.json")
	link := func(file, hash string, ok bool) {
		t.Helper()
		_, err := ImportRoadmap(central, project, file, hash)
		if (err == nil) != ok {
			t.Fatalf("expected success %v, got %v", ok, err)
		}
	}
	outside, _ := fixture(t, filepath.Join(base, "other", ".archify"), "", "explainer", page)
	link(outside, a, false)
	link(html, strings.Repeat("0", 64), false)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("failed import saved a snapshot")
	}
	// Collection first, then explicit association. Preserve archive state.
	_, err = Import(central, project, html)
	must(t, err)
	must(t, SetArchived(dir, true))
	intact := load(t, report)
	write(t, report, strings.Replace(string(intact), `"blocks"`, `"missing"`, 1))
	link(html, a, false)
	write(t, report, string(intact))
	link(html, a, true)
	original := load(t, report)
	if !bytes.Contains(original, []byte(a)) || !bytes.Contains(original, []byte(`"archived": true`)) {
		t.Fatal(string(original))
	}
	link(html, a, true)
	for _, bad := range []string{
		strings.Replace(string(original), a, "invalid", 1),
		strings.Replace(string(original), `"meta": [`, `"meta": [{"key":"status-sha256","value":"`+a+`"},`, 1),
	} {
		write(t, report, bad)
		link(html, a, false)
	}
	write(t, report, string(original))
	write(t, status.Path(project), "bad")
	link(html, status.Fingerprint([]byte("bad")), false)
	board = strings.Replace(board, "now", "done", 1)
	write(t, status.Path(project), board)
	b := status.Fingerprint([]byte(board))
	link(html, b, false)
	second, final := fixture(t, filepath.Join(project, ".archify", "second"), "", "explainer", page+" v2")
	link(second, a, false)
	link(second, b, true)
	link(second, b, true)
	write(t, final, "broken")
	link(second, b, false)
	if !bytes.Equal(original, load(t, report)) {
		t.Fatal("original version changed")
	}
	entries, err := os.ReadDir(ProjectDir(central, project))
	must(t, err)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
	write(t, status.Path(project), strings.Replace(board, "done", "now", 1))
	write(t, filepath.Join(dir, "viewer.html"), "tampered")
	link(html, a, false)
	must(t, Delete(central, project, first))
	link(html, a, false)
}
