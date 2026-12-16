package vt

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

// Plain cells share an immutable style instead of copying the ABI's three
// color unions into every character of a line.
var plainCellStyle cellStyle

type glyphCell struct {
	column int
	text   string
	style  *cellStyle
	fg, bg ui.Color
}

type screenRow struct {
	wrapped, keepBackground bool
	selection               selectionRange
	selected                bool
	id                      rowID
	y                       int
	cells                   []glyphCell
}
type frame struct {
	pageStart      pagePoint
	hasPageStart   bool
	keepBackground bool
	pictures       []placement
	bitmaps        map[uint32]*picture
	rows           []screenRow
	cursor         frameCursor
	colors         frameColors
	scroll         scrollRange
}

func colorOf(c rgb) ui.Color { return ui.RGB(c.R, c.G, c.B) }

func (g *grid) frame(l Layout, scale float32, previous frame, viewportOnly bool) (frame, error) {
	above, below := l.overscan()
	if err := g.setOverscan(above, below); err != nil {
		return frame{}, err
	}
	if err := nativeError(g.begin(g.state, g.term)); err != nil {
		return frame{}, err
	}
	if err := nativeError(g.end(g.state)); err != nil {
		return frame{}, err
	}
	var f frame
	var err error
	if f.pageStart, f.hasPageStart, err = g.locate(&g.pageStart); err != nil {
		return f, err
	}
	if f.scroll, err = g.scrollbar(); err != nil {
		return f, err
	}
	f.colors.Size = unsafe.Sizeof(f.colors)
	f.cursor.Size = unsafe.Sizeof(f.cursor)
	for _, field := range []struct {
		key renderStateKey
		ptr unsafe.Pointer
	}{
		{renderStateColors, unsafe.Pointer(&f.colors)},
		{renderStateCursor, unsafe.Pointer(&f.cursor)},
		{renderStateRowIterator, unsafe.Pointer(&g.iterator)},
	} {
		if err := nativeError(g.getState(g.state, field.key, field.ptr)); err != nil {
			return f, err
		}
	}
	var dirty renderStateDirtyState
	if err := nativeError(g.getState(g.state, renderStateDirty, unsafe.Pointer(&dirty))); err != nil {
		return f, err
	}
	var cache map[rowID]*screenRow
	// Ghostty marks rows dirty when the viewport moves, even though shifting
	// an existing row to another viewport position cannot change its cells.
	if (viewportOnly || dirty != renderDirtyFull) && f.colors == previous.colors {
		cache = make(map[rowID]*screenRow, len(previous.rows))
		for i := range previous.rows {
			r := &previous.rows[i]
			if r.id != (rowID{}) {
				cache[r.id] = r
			}
		}
	}
	f.rows = make([]screenRow, 0, l.Rows+int(above)+int(below))
	for g.nextRow(g.iterator) {
		var y int32
		var r screenRow
		var changed bool
		for _, field := range []struct {
			key renderRowKey
			ptr unsafe.Pointer
		}{
			{renderRowViewportY, unsafe.Pointer(&y)},
			{renderRowID, unsafe.Pointer(&r.id)},
			{renderRowDirty, unsafe.Pointer(&changed)},
		} {
			if err := nativeError(g.getRow(g.iterator, field.key, field.ptr)); err != nil {
				return f, err
			}
		}
		r.y = int(y)
		var raw uint64
		if g.getRow(g.iterator, renderRowRaw, unsafe.Pointer(&raw)) == abiSuccess {
			g.rowData(raw, rowDataWrap, unsafe.Pointer(&r.wrapped))
		}
		r.selection.Size = unsafe.Sizeof(r.selection)
		r.selected = g.getRow(g.iterator, renderRowSelection, unsafe.Pointer(&r.selection)) == abiSuccess
		if old, ok := cache[r.id]; ok && (viewportOnly || !changed) {
			r.cells, r.keepBackground = old.cells, old.keepBackground
		} else if err := g.readRowCells(&r, f.colors); err != nil {
			return f, err
		}
		f.keepBackground = f.keepBackground || r.keepBackground
		f.rows = append(f.rows, r)
	}
	if err := nativeError(g.clean(g.state)); err != nil {
		return f, err
	}
	f.pictures, f.bitmaps = g.placements(previous.bitmaps, f.rows, l, scale)
	return f, nil
}

func (g *grid) readRowCells(row *screenRow, colors frameColors) error {
	// GhosttyCellsView borrows the row's packed cells from the render state.
	// A zero word has no grapheme or background, so it needs no per-cell calls.
	var raw cellsView
	if err := nativeError(g.getRow(g.iterator, renderRowCellsRaw, unsafe.Pointer(&raw))); err != nil {
		return err
	}
	if raw.cells == nil || raw.len != uintptr(g.cols) {
		return fmt.Errorf("Ghostty VT returned an invalid view of the %d-column row", g.cols)
	}
	if err := nativeError(g.getRow(g.iterator, renderRowCells, unsafe.Pointer(&g.cells))); err != nil {
		return err
	}
	words := unsafe.Slice(raw.cells, int(raw.len))
	used := 0
	for _, word := range words {
		if word != 0 {
			used++
		}
	}
	if used > 0 {
		row.cells = make([]glyphCell, 0, used)
	}
	var scratch [8]rune
	for x, value := range words {
		if value == 0 {
			continue
		}
		// A plain ASCII codepoint is self-contained. Any style, wide cell,
		// grapheme, or other tag still goes through the full VT accessors.
		if value&^uint64(0x7f<<cellCodepointShift) == 0 {
			row.cells = append(row.cells, glyphCell{
				column: x, text: string(rune(value >> cellCodepointShift)),
				style: &plainCellStyle, fg: colorOf(colors.Foreground),
			})
			continue
		}
		if err := nativeError(g.selectCell(g.cells, uint16(x))); err != nil {
			return err
		}
		var count uint32
		if err := nativeError(g.getCell(g.cells, renderCellGraphemesLen, unsafe.Pointer(&count))); err != nil {
			return err
		}
		var bg rgb
		hasBG := g.getCell(g.cells, renderCellBGColor, unsafe.Pointer(&bg)) == abiSuccess
		var style cellStyle
		style.Size = unsafe.Sizeof(style)
		if err := nativeError(g.getCell(g.cells, renderCellStyle, unsafe.Pointer(&style))); err != nil {
			return err
		}
		// Keep default-background cells that still paint inverse backgrounds or
		// text rules, including erased cells and wide-character right halves.
		hasDecoration := style.Inverse || style.Underline != 0 || style.Strike || style.Overline
		if count == 0 && !hasBG && !hasDecoration {
			continue
		}
		cell := glyphCell{column: x, style: &style, fg: colorOf(colors.Foreground)}
		if hasBG {
			cell.bg = colorOf(bg)
		}
		var fg rgb
		if g.getCell(g.cells, renderCellFGColor, unsafe.Pointer(&fg)) == abiSuccess {
			cell.fg = colorOf(fg)
		}
		if style.Inverse && !style.Invisible {
			row.keepBackground = true
		}
		if count > 0 {
			cp := scratch[:]
			if int(count) > len(cp) {
				cp = make([]rune, count)
			} else {
				cp = cp[:count]
			}
			if err := nativeError(g.getCell(g.cells, renderCellGraphemesBuf, unsafe.Pointer(&cp[0]))); err != nil {
				return err
			}
			cell.text = string(cp)
			// The standard palette tint cannot account for a cell's own
			// RGB, extended palette, faint, or reverse-video foreground.
			row.keepBackground = row.keepBackground || !style.Invisible && (style.Faint || style.Inverse ||
				style.FG.Tag == styleColorRGB || style.FG.Tag == styleColorPalette && style.FG.Value[0] >= 16)
		}
		row.cells = append(row.cells, cell)
	}
	return nil
}

type paintFont struct{ bold, italic bool }
type glyphKey struct {
	font paintFont
	text string
}
type rowPainter struct {
	font   ui.Font
	shapes map[glyphKey][]ui.Glyph
	rows   []paintedRow
}

func (p *rowPainter) shape(text string, base ui.Font, style paintFont) []ui.Glyph {
	if base != p.font || p.shapes == nil || len(p.shapes) > 4096 {
		p.shapes = make(map[glyphKey][]ui.Glyph)
		p.font = base
	}
	key := glyphKey{style, text}
	if glyphs, ok := p.shapes[key]; ok {
		return glyphs
	}
	if style.bold {
		base.Weight = 700
	}
	base.Italic = style.italic
	glyphs := ui.Shape(text, base)
	p.shapes[key] = glyphs
	return glyphs
}

func fontGrid(font ui.Font, height, scale float32) (float32, float32, float32) {
	const ascii = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~"
	advance := float32(0)
	for _, g := range ui.Shape(ascii, font) {
		advance = max(advance, g.Advance)
	}
	metrics := font.Metrics()
	cw := max(float32(1), float32(math.Ceil(float64(advance*scale-.05)))) / scale
	ch := max(float32(1), float32(math.Ceil(float64(height*scale-.05)))) / scale
	baseline := float32(math.Round(float64(((ch-metrics.Ascent-metrics.Descent)/2+metrics.Ascent)*scale))) / scale
	return cw, ch, baseline
}
