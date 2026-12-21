package uikit

import (
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
)

type tableLabelKey struct {
	text   string
	font   ui.Font
	middle bool
}

type tableLabels map[tableLabelKey]*tableLabel

// The visible rows and the two glass bands share one cache per mounted table.
// Bound it independently of the number of files visited while scrolling.
func (labels tableLabels) get(text string, font ui.Font, middle bool) *tableLabel {
	key := tableLabelKey{text, font, middle}
	if label := labels[key]; label != nil {
		return label
	}
	if len(labels) >= 192 {
		clear(labels)
	}
	label := new(tableLabel)
	labels[key] = label
	return label
}

type tableLabel struct {
	fullWidth float32
	cuts      []int
	widths    []float32
	keep      int
	shown     string
	shaped    *ui.TextLayout
}

func (l *tableLabel) layout(text string, font ui.Font) *ui.TextLayout {
	if l.shaped == nil {
		if l.widths != nil {
			text = l.shown
		}
		l.shaped = ui.ShapeText(text, font, 0)
	}
	return l.shaped
}

func (l *tableLabel) fit(text string, font ui.Font, width float32) string {
	if l.cuts == nil {
		layout := l.layout(text, font)
		l.fullWidth, _ = layout.Size()
		if width >= l.fullWidth {
			return text
		}
		// MyGo boundary offsets are UTF-16. Keep byte slices at whole
		// graphemes, including combining marks and joined emoji.
		units, next := 0, 0
		for i, r := range text {
			if units == next {
				l.cuts = append(l.cuts, i)
				next = layout.NextBoundary(units)
			}
			units += utf16.RuneLen(r)
		}
		l.cuts = append(l.cuts, len(text))
		l.widths = make([]float32, len(l.cuts))
		l.keep = -1
	}
	n := len(l.cuts) - 1
	clipped := func(k int) string {
		return text[:l.cuts[k/2]] + "…" + text[l.cuts[n-(k-k/2)]:]
	}
	keep := n
	if width < l.fullWidth {
		lo, hi := 0, n-1
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if l.widths[mid] == 0 {
				l.widths[mid], _ = ui.ShapeText(clipped(mid), font, 0).Size()
			}
			if l.widths[mid] <= width {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		keep = lo
	}
	if l.keep != keep {
		l.keep, l.shaped, l.shown = keep, nil, text
		if keep < n {
			l.shown = clipped(keep)
		}
	}
	return l.shown
}
