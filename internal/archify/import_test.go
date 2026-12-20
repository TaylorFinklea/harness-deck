package archify

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	receiptID = "12345678-abcd-4321-abcd-123456789012"
	finished  = "2026-12-16T17:41:39.648Z"
	page      = "<html><head><title>  One &amp;\n two </title></head><body>diagram</body></html>"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	must(t, err)
	return data
}

func write(t *testing.T, name string, data any) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(name), 0700))
	raw, ok := data.(string)
	if !ok {
		b, err := json.Marshal(data)
		must(t, err)
		raw = string(b)
	}
	must(t, os.WriteFile(name, []byte(raw), 0600))
}

type obj = map[string]any

// The recorded paths deliberately point nowhere near the test source.
func fixture(t *testing.T, dir, review, kind, html string) (string, string) {
	t.Helper()
	stem := filepath.Join(dir, "view")
	final := filepath.Join(dir, review, "view.finalize.json")
	artifact := obj{"sha256": digestOf([]byte(html)), "bytes": len(html), "path": "/elsewhere/secret"}
	spec := obj{"sha256": strings.Repeat("a", 64), "bytes": 42}
	deliver := obj{"schemaVersion": 1, "command": "deliver", "type": kind, "status": "current", "receiptId": receiptID, "specification": spec, "artifact": artifact, "output": "/elsewhere/secret"}
	write(t, stem+".html", html)
	write(t, stem+".delivery.json", deliver)
	delete(deliver, "status")
	deliver["ok"] = true
	pass := func(receipt obj) obj { return obj{"status": "pass", "exitCode": 0, "receipt": receipt} }
	browser := kind != "explainer"
	stages := obj{
		"validate":      pass(obj{"schemaVersion": 1, "command": "validate", "ok": true, "specification": spec}),
		"deliver":       pass(deliver),
		"check":         pass(obj{"ok": true, "deliveryReceiptId": receiptID, "provenance": "current", "artifact": artifact}),
		"browser-check": pass(obj{"schemaVersion": 1, "command": "browser-check", "status": "pass", "ok": true, "deliveryReceiptId": receiptID, "provenance": "current", "artifact": artifact}),
	}
	if !browser {
		stages["browser-check"] = obj{"status": "not-run", "execution": "not-requested"}
	}
	write(t, final, obj{"schemaVersion": 1, "command": "finalize", "type": kind, "status": "pass", "ok": true, "finishedAt": finished, "specification": spec, "artifact": artifact, "stages": stages, "browserCheck": obj{"requested": browser, "ran": browser}})
	return stem + ".html", final
}

func TestDemo(t *testing.T) {
	path := os.Getenv("ARCHIFY_TEST_HTML")
	if path == "" {
		t.Skip("set ARCHIFY_TEST_HTML to verify a local finalized viewer")
	}
	dir := t.TempDir()
	central := filepath.Join(dir, "reports")
	id, err := Import(central, dir, path)
	must(t, err)
	html := load(t, path)
	digest := digestOf(html)
	dest := filepath.Join(ProjectDir(central, dir), digest)
	if id != "archify-"+digest || !bytes.Equal(load(t, filepath.Join(dest, "viewer.html")), html) {
		t.Fatal("import did not preserve demo")
	}
	var r struct {
		Title string
		Tags  []string
	}
	must(t, json.Unmarshal(load(t, filepath.Join(dest, "report.json")), &r))
	t.Logf("%s %s %q", id, r.Tags, r.Title)
}

func TestImport(t *testing.T) {
	dir := t.TempDir()
	central, project := filepath.Join(dir, "reports"), filepath.Join(dir, "project")
	must(t, os.Mkdir(project, 0700))
	for _, kind := range strings.Fields("architecture workflow sequence dataflow lifecycle erd class tree timeline waterfall explainer") {
		t.Run(kind, func(t *testing.T) {
			html := page + kind
			path, _ := fixture(t, filepath.Join(dir, "external"), "review-2", kind, html)
			id, err := Import(central, project, path)
			must(t, err)
			hash := digestOf([]byte(html))
			canonical, err := filepath.EvalSymlinks(project)
			must(t, err)
			dest := filepath.Join(central+".archify", digestOf([]byte(canonical)), hash)
			if id != "archify-"+hash || string(load(t, filepath.Join(dest, "viewer.html"))) != html {
				t.Fatal("incorrect id or viewer")
			}
			var r struct {
				Schema, ID, Project, Harness, Title, Kind, Created, Status string
				Tags                                                       []string
				Blocks                                                     []struct{ Type, Digest, Description string }
			}
			must(t, json.Unmarshal(load(t, filepath.Join(dest, "report.json")), &r))
			if r.Schema != "harness-deck/report@1" || r.ID != id || r.Project != "project" || r.Harness != "archify" || r.Title != "One & two" || r.Kind != "archify" || r.Created != finished || r.Status != "done" || len(r.Tags) != 2 || r.Tags[1] != kind || len(r.Blocks) != 1 || r.Blocks[0].Type != "archify" || r.Blocks[0].Digest != hash || !strings.Contains(r.Blocks[0].Description, kind) {
				t.Fatalf("unexpected report %+v", r)
			}
		})
	}
}

func TestRejectInvalid(t *testing.T) {
	for _, tc := range []struct{ name, file, from, to string }{
		{"summary", "finalize", "stages", "gates"},
		{"version", "finalize", `"schemaVersion":1`, `"schemaVersion":2`},
		{"finished", "finalize", finished, "yesterday"},
		{"gate", "finalize", `"status":"pass"`, `"status":"fail"`},
		{"code", "finalize", `"exitCode":0`, `"exitCode":2`},
		{"checkID", "finalize", receiptID, "12345678-abcd-4321-abcd-123456789013"},
		{"browser", "finalize", `"ran":true`, `"ran":false`},
		{"id", "delivery", receiptID, "12345678-abcd-4321-abcd-123456789013"},
		{"stale", "delivery", "current", "failed"},
		{"spec", "delivery", strings.Repeat("a", 64), strings.Repeat("b", 64)},
		{"size", "delivery", `"bytes":42`, `"bytes":51`},
		{"hash", "delivery", digestOf([]byte(page)), strings.Repeat("b", 64)},
		{"type", "delivery", "workflow", "sequence"},
		{"html", "html", "diagram", "changed"},
		{"unknown", "both", "workflow", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path, final := fixture(t, dir, "", "workflow", page)
			for k, name := range map[string]string{"html": path, "finalize": final, "delivery": filepath.Join(dir, "view.delivery.json")} {
				if tc.file != k && !(tc.file == "both" && k != "html") {
					continue
				}
				in := string(load(t, name))
				if !strings.Contains(in, tc.from) {
					t.Fatal("bad fixture")
				}
				write(t, name, strings.ReplaceAll(in, tc.from, tc.to))
			}
			if _, err := Import(filepath.Join(dir, "reports"), dir, path); err == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
}

func checkExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Lstat(path)
	if (want && err != nil) || (!want && !os.IsNotExist(err)) {
		t.Fatalf("expected %s present=%v, got %v", path, want, err)
	}
}

func TestCollection(t *testing.T) {
	dir := t.TempDir()
	central, project, disabled := filepath.Join(dir, "reports"), filepath.Join(dir, "a", "project"), filepath.Join(dir, "b", "project")
	source := filepath.Join(project, ".archify", "sequence-one")
	path, old := fixture(t, source, "", "sequence", page+"old")
	_, _ = fixture(t, filepath.Join(disabled, ".archify"), "", "sequence", page)
	_, _ = fixture(t, project, "", "sequence", page+"outside")
	var c Collector
	collect := func() {
		t.Helper()
		if errs := c.Collect(central, []string{project}); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
	dest := ProjectDir(central, project)
	hash := digestOf([]byte(page))
	run := filepath.Join(dest, hash)
	collect()
	checkExists(t, ProjectDir(central, disabled), false)
	checkExists(t, filepath.Join(dest, digestOf([]byte(page+"outside"))), false)
	oldRun := filepath.Join(dest, digestOf([]byte(page+"old")))
	checkExists(t, oldRun, true)
	_, final := fixture(t, source, "review-2/evidence", "sequence", page)
	must(t, os.Rename(final, final+".partial"))
	collect()
	checkExists(t, run, false)
	must(t, os.Rename(final+".partial", final))
	collect()
	checkExists(t, old, true)
	checkExists(t, oldRun, true)
	checkExists(t, run, true)
	collect()
	if len(c.cache) != 4 {
		t.Fatalf("cache has %d entries", len(c.cache))
	}
	must(t, Delete(central, project, hash))
	checkExists(t, run, false)
	checkExists(t, run+".deleted", true)
	checkExists(t, oldRun, true)
	checkExists(t, path, true)
	c.Collect(central, nil)
	if len(c.cache) != 0 {
		t.Fatal("cache retained disabled project")
	}
	collect()
	checkExists(t, run, false)
	_, err := Import(central, project, path)
	must(t, err)
	checkExists(t, run, true)
	checkExists(t, run+".deleted", false)
}

func TestUnsafeSources(t *testing.T) {
	for _, target := range []string{"view.html", "view.delivery.json", "view.finalize.json"} {
		for _, mode := range []string{"link", "hardlink", "fifo", "oversized"} {
			t.Run(target+"-"+mode, func(t *testing.T) {
				dir := t.TempDir()
				source := filepath.Join(dir, ".archify")
				path, _ := fixture(t, source, "", "sequence", page)
				name := filepath.Join(source, target)
				other := filepath.Join(dir, "other")
				must(t, os.Rename(name, other))
				switch mode {
				case "link":
					must(t, os.Symlink(other, name))
				case "hardlink":
					must(t, os.Link(other, name))
				case "fifo":
					must(t, syscall.Mkfifo(name, 0600))
				case "oversized":
					write(t, name, "")
					must(t, os.Truncate(name, maxHTML+1))
				}
				central := filepath.Join(dir, "reports")
				if _, err := Import(central, dir, path); err == nil {
					t.Fatal("unsafe explicit import")
				}
				var c Collector
				c.Collect(central, []string{dir})
				checkExists(t, ProjectDir(central, dir), false)
			})
		}
	}
}

func TestDeleteDuringCollection(t *testing.T) {
	dir := t.TempDir()
	central := filepath.Join(dir, "reports")
	source := filepath.Join(dir, ".archify")
	path, _ := fixture(t, source, "", "sequence", page)
	hash := digestOf([]byte(page))
	run := filepath.Join(ProjectDir(central, dir), hash)
	for range 8 {
		_, err := Import(central, dir, path)
		must(t, err)
		errs := make(chan []error)
		go func() {
			var c Collector
			errs <- c.Collect(central, []string{dir})
		}()
		must(t, Delete(central, dir, hash))
		if got := <-errs; len(got) != 0 {
			t.Fatal(got)
		}
		checkExists(t, run, false)
		checkExists(t, run+".deleted", true)
	}
}

func TestDeleteScope(t *testing.T) {
	dir := t.TempDir()
	central := filepath.Join(dir, "reports")
	project := filepath.Join(dir, "project")
	must(t, os.Mkdir(project, 0700))
	alias := filepath.Join(dir, "alias")
	must(t, os.Symlink(project, alias))
	hash := digestOf([]byte(page))
	dest := ProjectDir(central, project)
	if ProjectDir(central, alias) != dest {
		t.Fatal("alias got separate history")
	}
	for _, name := range []string{"", ".", "..", strings.ToUpper(hash), "../" + hash, hash + "/viewer.html"} {
		if err := Delete(central, project, name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	path, _ := fixture(t, filepath.Join(dir, "outside"), "", "sequence", page)
	for _, target := range []string{central + ".archify", dest, filepath.Join(dest, hash)} {
		must(t, os.MkdirAll(filepath.Dir(target), 0700))
		must(t, os.Symlink(filepath.Dir(path), target))
		if err := Delete(central, project, hash); err == nil {
			t.Fatal("deleted via symlink")
		}
		if _, err := Import(central, project, path); err == nil {
			t.Fatal("published via symlink")
		}
		checkExists(t, path, true)
		checkExists(t, filepath.Join(filepath.Dir(path), hash+".deleted"), false)
		must(t, os.Remove(target))
	}
}

func TestLinkedDirectoryAndPendingDelivery(t *testing.T) {
	dir := t.TempDir()
	central, project := filepath.Join(dir, "reports"), filepath.Join(dir, "project")
	source := filepath.Join(project, ".archify")
	must(t, os.Mkdir(project, 0700))
	outside := filepath.Join(dir, "outside")
	fixture(t, outside, "", "workflow", page)
	must(t, os.Symlink(outside, source))
	var c Collector
	c.Collect(central, []string{project})
	checkExists(t, ProjectDir(central, project), false)
	must(t, os.Remove(source))
	must(t, os.Mkdir(source, 0700))
	must(t, os.Symlink(outside, filepath.Join(source, "link")))
	c.Collect(central, []string{project})
	checkExists(t, ProjectDir(central, project), false)
	path, _ := fixture(t, source, "", "workflow", page)
	for _, base := range []string{".archify-delivery-lock.json", "view.delivery-pending.json"} {
		lock := filepath.Join(source, base)
		write(t, lock, "")
		c.Collect(central, []string{project})
		checkExists(t, ProjectDir(central, project), false)
		if _, err := Import(central, project, path); err == nil {
			t.Fatal("imported mid-delivery")
		}
		must(t, os.Remove(lock))
	}
	if errs := c.Collect(central, []string{project}); len(errs) > 0 {
		t.Fatal(errs)
	}
	checkExists(t, filepath.Join(ProjectDir(central, project), digestOf([]byte(page))), true)
}

func TestManagedSnapshotLinks(t *testing.T) {
	base := t.TempDir()
	central := filepath.Join(base, "reports")
	digest := digestOf([]byte(page))
	dir := ProjectDir(central, base)
	must(t, publish(dir, digest, []byte("{}"), []byte(page), false, nil))
	for _, path := range []string{dir, filepath.Join(dir, digest), filepath.Join(dir, digest, "report.json")} {
		must(t, os.Rename(path, path+".moved"))
		must(t, os.Symlink(path+".moved", path))
		if _, err := ReadSnapshot(filepath.Join(dir, digest), "report.json"); err == nil {
			t.Fatal("followed link", path)
		}
		if err := SetArchived(filepath.Join(dir, digest), true); err == nil {
			t.Fatal("archived through link", path)
		}
		must(t, os.Remove(path))
		must(t, os.Rename(path+".moved", path))
	}
}

func TestManualImportKeepsValidatedProject(t *testing.T) {
	base := t.TempDir()
	central := filepath.Join(base, "reports")
	a, b, link := filepath.Join(base, "a"), filepath.Join(base, "b"), filepath.Join(base, "alias")
	must(t, os.Mkdir(a, 0700))
	must(t, os.Mkdir(b, 0700))
	must(t, os.Symlink(a, link))
	dest := ProjectDir(central, link)
	must(t, os.Remove(link))
	must(t, os.Symlink(b, link))
	path, _ := fixture(t, filepath.Join(base, "external"), "", "sequence", page)
	_, err := ImportInto(dest, link, path)
	must(t, err)
	checkExists(t, filepath.Join(ProjectDir(central, a), digestOf([]byte(page))), true)
	checkExists(t, ProjectDir(central, b), false)
}

func TestOpenCanonicalRejectsRedirect(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "other", "project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias", "alias/project"} {
		if root, err := openCanonical(filepath.Join(base, name)); err == nil {
			root.Close()
			t.Fatal(name)
		}
	}
}
