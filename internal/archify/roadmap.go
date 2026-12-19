package archify

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaylorFinklea/harness-deck/internal/manifest"
	"github.com/TaylorFinklea/harness-deck/internal/status"
)

const BoardKey = "status-sha256"

// ImportRoadmap pins the enabled project and accepts only its own Archify
// output. Ordinary explicit imports intentionally allow arbitrary locations.
func ImportRoadmap(central, canonical, html, expected string) (string, error) {
	if !digestPattern.MatchString(expected) || !strings.HasSuffix(html, ".html") {
		return "", errors.New("expected an HTML file and STATUS.md SHA-256")
	}
	project, err := openCanonical(canonical)
	if err != nil {
		return "", err
	}
	defer project.Close()
	dir, err := filepath.EvalSymlinks(filepath.Dir(html))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(filepath.Join(canonical, ".archify"), dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("roadmap must be inside the project's .archify directory")
	}
	root, err := openChild(project, ".archify")
	if err != nil {
		return "", err
	}
	if rel != "." {
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			next, err := openChild(root, part)
			root.Close()
			if err != nil {
				return "", err
			}
			root = next
		}
	}
	defer root.Close()
	s := newScan(root, canonicalDir(central, canonical), canonical)
	s.board = &boardLink{project, expected}
	return s.importHTML(filepath.Base(html), true)
}

type boardLink struct {
	project *os.Root
	digest  string
}

// link runs under the destination lock, including when collection won the race.
func (b *boardLink) link(raw []byte, digest string) ([]byte, error) {
	current, err := status.CheckedFingerprint(b.project)
	if err != nil {
		return nil, err
	}
	if current != b.digest {
		return nil, errors.New("STATUS.md changed, refresh the snapshot")
	}
	rep, err := manifest.Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := CheckReport(rep, "archify-"+digest); err != nil {
		return nil, err
	}
	for _, kv := range rep.Meta {
		if kv.Key == BoardKey {
			if kv.Value != current {
				return nil, errors.New("snapshot already linked to another board version")
			}
			return nil, nil
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["meta"], err = json.Marshal(append(rep.Meta, manifest.KV{Key: BoardKey, Value: current}))
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(fields, "", "  ")
}

// CheckReport binds a managed manifest to the single viewer in its run.
func CheckReport(rep *manifest.Report, run string) error {
	if rep.ID != run || rep.Kind != "archify" || len(rep.Blocks) != 1 {
		return errors.New("invalid Archify report")
	}
	seen := false
	for _, kv := range rep.Meta {
		if kv.Key != BoardKey {
			continue
		}
		if seen || !digestPattern.MatchString(kv.Value) {
			return errors.New("invalid or duplicate roadmap association")
		}
		seen = true
	}
	b, ok := rep.Blocks[0].Body.(*manifest.ArchifyBlock)
	if !ok || "archify-"+b.Digest != run {
		return errors.New("invalid Archify digest")
	}
	return nil
}
