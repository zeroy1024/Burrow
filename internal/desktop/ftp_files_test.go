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
