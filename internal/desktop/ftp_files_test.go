package desktop

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFilePaneSelectionUsesDisplayedEntries(t *testing.T) {
	pane := newFilePane(true)
	pane.path, pane.query = "/fixture", ".TXT"
	pane.table.Sort = ui.SortOrder{Column: "name", Descending: true}
	pane.directories[pane.path] = []fileEntry{
		{name: "alpha.txt", path: "/fixture/alpha.txt"},
		{name: "hidden.log", path: "/fixture/hidden.log"},
		{name: "bravo.TXT", path: "/fixture/bravo.TXT"},
		{name: "unselected.txt", path: "/fixture/unselected.txt"},
	}
	for _, name := range []string{"alpha.txt", "hidden.log", "bravo.TXT"} {
		pane.table.Selection.Add("/fixture/" + name)
	}
	selected := pane.selectionFromEntries(pane.entries())
	want := []fileEntry{pane.directories[pane.path][2], pane.directories[pane.path][0]}
	if !slices.Equal(selected, want) {
		t.Fatalf("displayed selection = %v, want %v", selected, want)
	}
}

func TestFilePaneRowCacheIsolatedFromEntriesMutation(t *testing.T) {
	pane := newFilePane(false)
	pane.path = "/fixture"
	pane.directories[pane.path] = []fileEntry{
		{name: "alpha.txt", path: "/fixture/alpha.txt", size: 10},
		{name: "bravo.txt", path: "/fixture/bravo.txt", size: 20},
		{name: "charlie.txt", path: "/fixture/charlie.txt", size: 30},
	}
	oldEntries := pane.entries()
	snapshot := pane.rowCacheFor(oldEntries, "en-US")

	// Shrink the live directory and rebuild pane.entries(), as happens on refresh
	// while a translucent Exit ghost copy still holds the previous snapshot.
	pane.directories[pane.path] = []fileEntry{
		{name: "only.txt", path: "/fixture/only.txt", size: 1},
	}
	newEntries := pane.entries()
	if len(newEntries) != 1 {
		t.Fatalf("new entries len = %d, want 1", len(newEntries))
	}
	_, vals := snapshot.get(2)
	if len(vals) == 0 || vals[0] != "charlie.txt" {
		t.Fatalf("snapshot row 2 = %v, want charlie.txt", vals)
	}
}
