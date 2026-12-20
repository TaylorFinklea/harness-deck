package server

import (
	"testing"

	"github.com/TaylorFinklea/harness-deck/internal/store"
)

func TestSnapshotSelection(t *testing.T) {
	const root = "/one/atlas"
	entries := []store.Entry{
		{Run: "other", ArchifyRoot: "/two/atlas", BoardHash: "a"},
		{Run: "archived", ArchifyRoot: root, BoardHash: "a", Archived: true},
		{Run: "ordinary", BoardHash: "a"},
		{Run: "diagram", ArchifyRoot: root},
	}
	entries = append(entries, make([]store.Entry, historyCap)...)
	a := &statusView{fingerprint: "a"}
	if s := snapshotsFor(root, a, entries); s.State != "missing" || len(s.Versions) != 0 {
		t.Fatal(s)
	}
	if snapshotsFor(root, nil, entries) != nil {
		t.Fatal("no board or versions")
	}
	entries = append(entries, store.Entry{Run: "second", ArchifyRoot: root, BoardHash: "b"}, store.Entry{Run: "first", ArchifyRoot: root, BoardHash: "a"})
	for _, tc := range []struct {
		board      *statusView
		state, run string
	}{
		{a, "match", "first"},
		{&statusView{fingerprint: "b"}, "match", "second"},
		{&statusView{fingerprint: "c"}, "edited", "second"},
		{nil, "unknown", "second"},
		{&statusView{}, "unknown", "second"},
	} {
		s := snapshotsFor(root, tc.board, entries)
		if s.State != tc.state || len(s.Versions) != 2 || s.Versions[0].Run != tc.run || s.Versions[0] == s.Versions[1] {
			t.Fatal(s)
		}
	}
}
