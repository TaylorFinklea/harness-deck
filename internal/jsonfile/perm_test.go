package jsonfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPatchKeepsAPrivateFilePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Patch(path, func(doc map[string]any) error { doc["a"] = 2; return nil }); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info.Mode(), err)
	}
}
