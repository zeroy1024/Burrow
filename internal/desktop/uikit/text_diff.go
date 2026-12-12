package uikit

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// TextDiff holds a read-only unified comparison and its scroll position.
type TextDiff struct {
	state           editor.DiffState
	LineEndingsOnly bool
}

func NewTextDiff(original, proposed string) *TextDiff {
	before, after := editor.NewBuffer(original), editor.NewBuffer(proposed)
	// The editor normalizes CRLF, so differentiate that case from identical input.
	return &TextDiff{
		LineEndingsOnly: original != proposed && before.String() == after.String(),
		state: editor.DiffState{
			Old: before, New: after, Layout: editor.DiffUnified,
			Indicators: editor.DiffClassic, ContextLines: 2,
		},
	}
}

func (d *TextDiff) View(c *ui.Context) ui.Element {
	d.state.Font = TextFont(TextMono)
	return editor.DiffView(c, &d.state)
}
