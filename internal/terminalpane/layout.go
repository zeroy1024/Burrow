// Package terminalpane positions a terminal's real physical rows in a Burrow pane.
package terminalpane

import "math"

// Layout describes the logical PTY inside the fixed pane chrome. All distances
// are DIPs, including the cell metrics rounded to the device pixel grid.
type Layout struct {
	Columns, Rows                                                       int
	Width, Height, Header, Footer, Side, CellWidth, LineHeight, GridTop float32
}

const topInset = 2

func NewLayout(width, height, header, footer, side, cellWidth, lineHeight float32) Layout {
	cols, rows := 1, 1
	if cellWidth > 0 {
		cols = min(max(1, int((width-2*side)/cellWidth)), 65535)
	}
	if lineHeight > 0 {
		rows = min(max(1, int((height-header-footer-topInset)/lineHeight)), 65535)
	}
	return Layout{Columns: cols, Rows: rows, Width: width, Height: height, Header: header, Footer: footer, Side: side, CellWidth: cellWidth, LineHeight: lineHeight, GridTop: header + topInset}
}

func (l Layout) RowTop(viewportY int) float32 {
	return l.GridTop + float32(viewportY)*l.LineHeight
}

// Height available for the trailing slice of a preceding row once output overflows.
func (l Layout) partialHeight() float32 {
	return max(0, l.Height-l.Footer-l.RowTop(l.Rows))
}

// At the live edge, a preceding post-clear row fills the spare vertical space.
func (l Layout) visibleHistoryHeight(tail uint64, pageStart uint32) float32 {
	if tail <= uint64(pageStart) {
		return 0
	}
	return l.partialHeight()
}

func (l Layout) overscan() (uint16, uint16) {
	above := math.Ceil(float64(max(0, l.GridTop)/l.LineHeight)) + 1
	below := math.Ceil(float64((l.Footer+l.partialHeight())/l.LineHeight)) + 1
	return uint16(min(above, 65535)), uint16(min(below, 65535))
}
