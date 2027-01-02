package checkoutsource

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func deckReport(t *testing.T, dir, run string) string {
	t.Helper()
	file := filepath.Join(dir, run, "report.json")
	put(t, file, fmt.Sprintf(`{"schema":"harness-deck/report@1","project":"garden","id":%q,"created":%q,"status":"awaiting-review","blocks":[%s]}`, run, old, askBlock))
	if when, err := time.Parse(time.RFC3339, old); err != nil || os.Chtimes(file, when, when) != nil {
		t.Fatal("no date for the file", err)
	}
	return file
}

func readFolder(t *testing.T, dir string, input Input) Facts {
	t.Helper()
	f, err := input.Collect(t.Context(), dir, Interval{from, until})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestDeckOpensOnlyTheNamedFolder(t *testing.T) {
	root := t.TempDir()
	garden := filepath.Join(root, "garden")
	deckReport(t, filepath.Join(root, "sibling"), "also-garden")
	file := deckReport(t, garden, "beans")
	answers := filepath.Join(garden, "beans", "responses.json")
	put(t, answers, answer("garden", "beans", "q", "green"))
	put(t, filepath.Join(garden, ".docs/ai/STATUS.md"), board("2026-12-23", "## Needs you\n- CANARY\n"))
	put(t, filepath.Join(garden, ".git/logs/HEAD"), logLine(1, from, "commit: x"))
	var files []string
	f := readFolder(t, garden, Input{Deck: true, opened: func(path string) { files = append(files, path) }})
	for i, path := range files {
		files[i], _ = filepath.EvalSymlinks(path)
	}
	file, _ = filepath.EvalSymlinks(file)
	answers, _ = filepath.EvalSymlinks(answers)
	if !slices.Equal(files, []string{file, answers}) || len(f.Reports) != 1 || f.Reports[0].Questions[0].State != Answered {
		t.Fatalf("opened %q, reports %+v", files, f.Reports)
	}
}

func TestDeckInsideCheckoutIsSkipped(t *testing.T) {
	for _, at := range []string{".harness", ".harness/nested", ".docs", ".git/logs"} {
		t.Run(at, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "garden")
			central := filepath.Join(root, at)
			deckReport(t, filepath.Join(central, "garden"), "beans")
			put(t, filepath.Join(root, ".docs/ai/STATUS.md"), board("2026-12-23", ""))
			put(t, filepath.Join(root, ".git/logs/HEAD"), logLine(1, from, "commit: x"))
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(central, link); err != nil {
				t.Fatal(err)
			}
			real, err := filepath.EvalSymlinks(central)
			if err != nil {
				t.Fatal(err)
			}
			var opened int
			f := readFolder(t, root, Input{Exclude: []string{link}, opened: func(path string) {
				opened++
				if strings.HasPrefix(path, real+"/") {
					t.Errorf("opened %s", path)
				}
			}})
			if opened == 0 || len(f.Reports) != 0 {
				t.Errorf("opened %d, reports %+v", opened, f.Reports)
			}
		})
	}
}

func TestDeckNewestFilesAndGaps(t *testing.T) {
	garden := filepath.Join(t.TempDir(), "garden")
	for i := 0; i <= 200; i++ {
		file := deckReport(t, garden, fmt.Sprintf("run-%03d", i))
		when := until.Add(-time.Duration(i) * time.Minute)
		if err := os.Chtimes(file, when, when); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	f := readFolder(t, garden, Input{Deck: true, opened: func(string) { n++ }})
	if len(f.Reports) != 200 || n != 200 || !hasGap(f.Gaps, FromDeck, Truncated) || !says(f.Gaps, "newest") {
		t.Fatalf("%d reports, %d files, %v", len(f.Reports), n, f.Gaps)
	}
	for _, r := range f.Reports {
		if r.Run == "run-200" {
			t.Error("read the oldest file")
		}
	}
}

func TestDeckRefusesBadInputsAndReadsTheRest(t *testing.T) {
	for _, bad := range []struct {
		name  string
		state State
		make  func(string, string) error
	}{
		{"linked run", Refused, func(dir, file string) error { return os.Symlink(filepath.Dir(file), filepath.Join(dir, "bad")) }},
		{"linked file", Refused, func(dir, file string) error { return os.Symlink(file, filepath.Join(dir, "bad/report.json")) }},
		{"second name", Refused, func(dir, file string) error { return os.Link(file, filepath.Join(dir, "bad/report.json")) }},
		{"broken", Invalid, func(dir, _ string) error {
			return os.WriteFile(filepath.Join(dir, "bad/report.json"), []byte("{"), 0600)
		}},
		{"too large", Truncated, func(dir, _ string) error {
			return os.WriteFile(filepath.Join(dir, "bad/report.json"), make([]byte, 2<<20), 0600)
		}},
		{"too deep", Truncated, func(dir, _ string) error { deckReport(t, dir, "one/two/three/four/five"); return nil }},
	} {
		t.Run(bad.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "garden")
			deckReport(t, dir, "good")
			if bad.name != "linked run" {
				if err := os.Mkdir(filepath.Join(dir, "bad"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := bad.make(dir, deckReport(t, t.TempDir(), "elsewhere")); err != nil {
				t.Fatal(err)
			}
			f := readFolder(t, dir, Input{Deck: true})
			if len(f.Reports) != 1 || f.Reports[0].Run != "good" || !hasGap(f.Gaps, FromDeck, bad.state) {
				t.Errorf("%+v, %v", f.Reports, f.Gaps)
			}
		})
	}
}

// Deck can make its folder while a checkout is read, which then may have had a part of it.
func TestDeckFolderThatComesDuringTheRead(t *testing.T) {
	garden := filepath.Join(t.TempDir(), "garden")
	central := filepath.Join(garden, ".harness/central")
	put(t, filepath.Join(garden, ".docs/ai/STATUS.md"), board("2026-12-23", ""))
	deckReport(t, filepath.Join(garden, ".harness"), "own")
	input := Input{Exclude: []string{central}, opened: func(path string) {
		if strings.HasSuffix(path, "STATUS.md") {
			deckReport(t, filepath.Join(central, "garden"), "beans")
		}
	}}
	if f, err := input.Collect(t.Context(), garden, Interval{from, until}); err == nil {
		t.Errorf("%+v", f.Reports)
	}
	if f := readFolder(t, garden, input); len(f.Reports) != 1 {
		t.Errorf("%+v", f.Reports)
	}
}
