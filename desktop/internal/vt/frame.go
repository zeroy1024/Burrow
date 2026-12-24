package vt

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

// cellAttrs packs the cell style flags used by the renderer directly inside
// glyphCell so styled cells do not allocate a 72-byte cellStyle on the heap.
type cellAttrs uint16

const (
	cellBold cellAttrs = 1 << iota
	cellItalic
	cellFaint
	cellInverse
	cellInvisible
	cellStrike
	cellOverline
	cellUnderline
	cellHasBackground
)

type kittyCellIDs struct {
	image, placement uint32
}

type glyphCell struct {
	column int
	text   string
	fg, bg ui.Color
	attrs  cellAttrs
	kitty  *kittyCellIDs
}

// rowCellScratch lives inside heap-allocated grid so pointers and variadic
// argument slices passed across purego.SyscallN do not escape on every cell.
type rowCellScratch struct {
	args           [3]uintptr
	out            unsafe.Pointer
	y              int32
	id             rowID
	changed        bool
	rawRow         uint64
	wrapped        bool
	selection      selectionRange
	rawCells       cellsView
	count          uint32
	bg             rgb
	fg             rgb
	style          cellStyle
	graphemes      [8]rune
	graphemesExtra []rune
}

var asciiCellText = func() [128]string {
	var table [128]string
	for i := range table {
		table[i] = string(rune(i))
	}
	return table
}()

func packCellAttrs(s cellStyle) cellAttrs {
	var attrs cellAttrs
	if s.Bold {
		attrs |= cellBold
	}
	if s.Italic {
		attrs |= cellItalic
	}
	if s.Faint {
		attrs |= cellFaint
	}
	if s.Inverse {
		attrs |= cellInverse
	}
	if s.Invisible {
		attrs |= cellInvisible
	}
	if s.Strike {
		attrs |= cellStrike
	}
	if s.Overline {
		attrs |= cellOverline
	}
	if s.Underline != 0 {
		attrs |= cellUnderline
	}
	return attrs
}

type screenRow struct {
	wrapped   bool
	selection selectionRange
	selected  bool
	id        rowID
	y         int
	cells     []glyphCell
}
type frame struct {
	pageStart    pagePoint
	hasPageStart bool
	pictures     []placement
	bitmaps      map[uint32]*picture
	rows         []screenRow
	cursor       frameCursor
	colors       frameColors
	inks         *cellInks
	scroll       scrollRange
}

func colorOf(c rgb) ui.Color { return ui.RGB(c.R, c.G, c.B) }

// OSC overrides that change the RGB are opaque. Explicit RGB cells never
// inherit a theme alpha, even when their color matches a palette entry.
func configuredColor(current rgb, configured ui.Color) ui.Color {
	if current == (rgb{configured.R, configured.G, configured.B}) {
		return configured
	}
	return colorOf(current)
}

type cellInks struct {
	foreground ui.Color
	palette    [256]ui.Color
}

func (g *grid) cellColor(current rgb, source styleColor) ui.Color {
	if g.inks != nil && source.Tag == styleColorPalette {
		return configuredColor(current, g.inks.palette[source.Value[0]])
	}
	return colorOf(current)
}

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
	f.inks = g.inks
	if (viewportOnly || dirty != renderDirtyFull) && f.colors == previous.colors && f.inks == previous.inks {
		cache = make(map[rowID]*screenRow, len(previous.rows))
		for i := range previous.rows {
			r := &previous.rows[i]
			if r.id != (rowID{}) {
				cache[r.id] = r
			}
		}
	}
	f.rows = make([]screenRow, 0, l.Rows+int(above)+int(below))
	sc := &g.scratch
	for g.nextRow(g.iterator) {
		sc.y = 0
		sc.id = rowID{}
		sc.changed = false
		if err := nativeError(g.getRow(g.iterator, renderRowViewportY, unsafe.Pointer(&sc.y))); err != nil {
			return f, err
		}
		if err := nativeError(g.getRow(g.iterator, renderRowID, unsafe.Pointer(&sc.id))); err != nil {
			return f, err
		}
		if err := nativeError(g.getRow(g.iterator, renderRowDirty, unsafe.Pointer(&sc.changed))); err != nil {
			return f, err
		}
		r := screenRow{id: sc.id, y: int(sc.y)}
		sc.rawRow = 0
		if g.getRow(g.iterator, renderRowRaw, unsafe.Pointer(&sc.rawRow)) == abiSuccess {
			sc.wrapped = false
			g.rowData(sc.rawRow, rowDataWrap, unsafe.Pointer(&sc.wrapped))
			r.wrapped = sc.wrapped
		}
		sc.selection = selectionRange{Size: unsafe.Sizeof(sc.selection)}
		r.selected = g.getRow(g.iterator, renderRowSelection, unsafe.Pointer(&sc.selection)) == abiSuccess
		r.selection = sc.selection
		if old, ok := cache[r.id]; ok && (viewportOnly || !sc.changed) {
			r.cells = old.cells
		} else if err := g.readRowCells(&r, f.colors); err != nil {
			return f, err
		}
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
	sc := &g.scratch
	sc.rawCells = cellsView{}
	if err := nativeError(g.getRow(g.iterator, renderRowCellsRaw, unsafe.Pointer(&sc.rawCells))); err != nil {
		return err
	}
	if sc.rawCells.cells == nil || sc.rawCells.len != uintptr(g.cols) {
		return fmt.Errorf("Ghostty VT returned an invalid view of the %d-column row", g.cols)
	}
	if err := nativeError(g.getRow(g.iterator, renderRowCells, unsafe.Pointer(&g.cells))); err != nil {
		return err
	}
	words := unsafe.Slice(sc.rawCells.cells, int(sc.rawCells.len))
	used := 0
	for _, word := range words {
		if word != 0 {
			used++
		}
	}
	if used > 0 {
		row.cells = make([]glyphCell, 0, used)
	}
	defaultFG := colorOf(colors.Foreground)
	if g.inks != nil {
		defaultFG = configuredColor(colors.Foreground, g.inks.foreground)
	}
	for x, value := range words {
		if value == 0 {
			continue
		}
		// A plain ASCII codepoint is self-contained. Any style, wide cell,
		// grapheme, or other tag still goes through the full VT accessors.
		if value&^uint64(0x7f<<cellContentShift) == 0 {
			row.cells = append(row.cells, glyphCell{
				column: x,
				text:   asciiCellText[value>>cellContentShift],
				fg:     defaultFG,
			})
			continue
		}
		if err := nativeError(g.selectCell(g.cells, uint16(x))); err != nil {
			return err
		}
		sc.count = 0
		if err := nativeError(g.getCell(g.cells, renderCellGraphemesLen, unsafe.Pointer(&sc.count))); err != nil {
			return err
		}
		sc.bg = rgb{}
		hasBG := g.getCell(g.cells, renderCellBGColor, unsafe.Pointer(&sc.bg)) == abiSuccess
		sc.style = cellStyle{Size: unsafe.Sizeof(sc.style)}
		if err := nativeError(g.getCell(g.cells, renderCellStyle, unsafe.Pointer(&sc.style))); err != nil {
			return err
		}
		style := sc.style
		// Keep default-background cells that still paint inverse backgrounds or
		// text rules, including erased cells and wide-character right halves.
		hasDecoration := style.Inverse || style.Underline != 0 || style.Strike || style.Overline
		count := sc.count
		if count == 0 && !hasBG && !hasDecoration {
			continue
		}
		cell := glyphCell{column: x, attrs: packCellAttrs(style), fg: defaultFG}
		if hasBG {
			cell.attrs |= cellHasBackground
			// Erased cells can store an indexed background directly in
			// their packed content, with no background in the style.
			if g.inks != nil && value&cellContentMask == cellBGPalette {
				cell.bg = configuredColor(sc.bg, g.inks.palette[uint8(value>>cellContentShift)])
			} else {
				cell.bg = g.cellColor(sc.bg, style.BG)
			}
		}
		sc.fg = rgb{}
		if style.FG.Tag != styleColorNone && g.getCell(g.cells, renderCellFGColor, unsafe.Pointer(&sc.fg)) == abiSuccess {
			cell.fg = g.cellColor(sc.fg, style.FG)
		}
		if count > 0 {
			cp := sc.graphemes[:]
			if int(count) > len(cp) {
				if cap(sc.graphemesExtra) < int(count) {
					sc.graphemesExtra = make([]rune, count)
				}
				cp = sc.graphemesExtra[:count]
			} else {
				cp = cp[:count]
			}
			if err := nativeError(g.getCell(g.cells, renderCellGraphemesBuf, unsafe.Pointer(&cp[0]))); err != nil {
				return err
			}
			if count == 1 && cp[0] >= 0 && cp[0] < 128 {
				cell.text = asciiCellText[cp[0]]
			} else {
				cell.text = string(cp)
				if cp[0] == kittyPlaceholder {
					cell.kitty = &kittyCellIDs{
						image:     pictureID(style.FG),
						placement: pictureID(style.UnderlineColor),
					}
				}
			}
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
