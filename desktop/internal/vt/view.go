package vt

import (
	"image/color"
	"math"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

// View paints the VT over the entire pane. Header and footer reserve PTY
// space; their materials are composed by the caller after the grid is drawn.
func View(c *ui.Context, t *Terminal, header, footer, side float32) ui.Element {
	grid, overlay := view(c, t, header, footer, side, ui.Transparent, c.Preferences().ReduceMotion, false)
	return grid.DrawOver(overlay)
}

// DrawPreview paints a snapshot at its captured grid dimensions. The drag
// source already positions and scales the rows, so this must not reflow them
// or mount a second input handler.
func (t *Terminal) DrawPreview(p *ui.Painter, r ui.Rect) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if t.layout.Rows == 0 || t.scale != p.Scale() {
		t.scale = p.Scale()
		cw, ch, baseline := fontGrid(t.font, t.requestedHeight, t.scale)
		t.baseline = baseline
		t.layout = Layout{Columns: t.g.cols, Rows: t.g.rows, Width: r.W, Height: r.H, CellWidth: cw, LineHeight: ch}
		t.paint.rows = nil
		t.revision++
	}
	t.refresh(p.Now(), true)
	t.drawRows(p, r, func(y int) float32 { return r.Y + float32(y)*t.layout.LineHeight }, t.opts.Theme.Background)
}

// ViewOnBackground shares a background painted by the parent across the grid
// and its chrome. Call PaneBackground before building the parent so it and the
// terminal use the same snapshot.
func ViewOnBackground(c *ui.Context, t *Terminal, header, footer, side float32, background ui.Color, reduceMotion bool) ui.Element {
	grid, overlay := LayeredView(c, t, header, footer, side, background, reduceMotion)
	return grid.DrawOver(overlay)
}

// LayeredView lets the pane keep the grid in its cached card and paint the
// cursor and scrollbar in the same bounds outside that cache.
func LayeredView(c *ui.Context, t *Terminal, header, footer, side float32, background ui.Color, reduceMotion bool) (ui.Element, func(*ui.Painter, ui.Rect)) {
	return view(c, t, header, footer, side, background, reduceMotion, true)
}

func view(c *ui.Context, t *Terminal, header, footer, side float32, background ui.Color, reduceMotion, sharedBackground bool) (ui.Element, func(*ui.Painter, ui.Rect)) {
	e := ui.Box(c).Direction(ui.LeftToRight).Focusable().FocusRing(false).Cursor(ui.CursorText).Clip()
	x, y, over := e.PointerPosition()
	hovered := over && e.Hovered()
	services := c.Services()
	highContrast := c.Preferences().HighContrast
	owner := e.ID()
	detach := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		// A split can remount the same terminal before this callback runs.
		if !t.closed && t.inputOwner == owner {
			t.inputOwner = 0
			t.setFocus(false)
			t.visible = frame{}
			t.g.releaseKittyBytes()
			// Retain only a small font working set on a hidden pane.
			t.paint.rows = nil
			if len(t.paint.shapes) > 256 {
				t.paint = rowPainter{}
			}
			t.revision++
			t.resetSlide()
		}
	}
	e.OnUnmount(detach)
	if c.WindowHidden() {
		detach()
		return e, func(*ui.Painter, ui.Rect) {}
	}
	focused := e.Focused() && c.WindowActive()
	t.mu.Lock()
	if !t.closed {
		t.inputOwner = owner
		if focused != t.focused {
			t.setFocus(focused)
			t.startBlink = c.Now()
		}
	}
	if !sharedBackground && !t.closed && t.layout.Rows > 0 {
		t.refresh(c.Now(), reduceMotion)
	}
	caret := t.cursorRect()
	if t.preedit != "" {
		pre := []rune(t.preedit)
		for _, g := range t.paint.shape(string(pre[:min(len(pre), max(t.preeditCaret, 0))]), t.font, paintFont{}) {
			caret.X += g.Advance
		}
	}
	t.mu.Unlock()
	e.ContextMenu(func(m *ui.Menu) { t.menu(m, services) }).TextCaret(caret).HandleInput(func(ev ui.InputEvent) bool { return t.inputEvent(owner, ev, services) })
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.closed {
			return
		}
		if sharedBackground {
			// Paint the frame already used by the pane chrome. Resizing the
			// VT prepares new rows and caret geometry for the requested frame.
			if t.layout.Rows != 0 {
				t.advanceSlide(p.Now(), reduceMotion)
				t.drawGrid(p, r, background)
			}
			if t.updateLayout(r.W, r.H, header, footer, side, p.Scale()) {
				services.Invalidate()
			}
			return
		}
		if t.updateLayout(r.W, r.H, header, footer, side, p.Scale()) {
			// TextCaret was published before the painter measured the grid.
			services.Invalidate()
		}
		if t.layout.Rows == 0 || t.scale <= 0 {
			return
		}
		t.refresh(p.Now(), reduceMotion)
		t.drawGrid(p, r, background)
	})
	return e, func(p *ui.Painter, r ui.Rect) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.closed || len(t.visible.rows) == 0 {
			return
		}
		t.drawOverlay(p, r, hovered && t.overScrollbar(x, y), highContrast, background)
	}
}
func (t *Terminal) cursorRect() ui.Rect {
	l := t.viewLayout(t.visible.scroll)
	cur := t.visible.cursor
	return ui.Rect{X: l.Side + float32(cur.X)*l.CellWidth, Y: l.RowTop(int(cur.Y)), W: l.CellWidth, H: l.LineHeight}
}

const slideDuration = 110 * time.Millisecond

func (t *Terminal) resetSlide() {
	t.outputPending = false
	t.lag = 0
}
func (t *Terminal) advanceSlide(now time.Time, reduceMotion bool) {
	if reduceMotion {
		t.lag = 0
	} else if !t.animatedAt.IsZero() {
		dt := max(0, now.Sub(t.animatedAt))
		t.lag = max(0, t.lag-dt.Seconds()/slideDuration.Seconds()*t.slideDistance)
	}
	t.animatedAt = now
}

func (t *Terminal) refresh(now time.Time, reduceMotion bool) {
	t.advanceSlide(now, reduceMotion)
	if t.lastRevision == t.revision {
		return
	}
	before := t.visible
	next, err := t.g.frame(t.layout, t.scale, before, t.viewportRevision == t.revision)
	if err != nil {
		t.report(err)
		return
	}
	t.visible, t.lastRevision = next, t.revision
	if reduceMotion || !t.follow || now.Before(t.typingUntil) || len(before.rows) == 0 || t.g.alternate() {
		t.resetSlide()
		return
	}
	moved := t.outputDistance(next.scroll)
	t.outputPending = false
	// A burst that replaces all overscan has no adjoining old frame to slide.
	if moved > 0 {
		if len(next.rows) == 0 || moved > float64(-next.rows[0].y) {
			t.lag = 0
			return
		}
		t.lag = min(t.lag+moved, float64(-next.rows[0].y))
		t.slideDistance = t.lag
	}
}
func (t *Terminal) drawGrid(p *ui.Painter, r ui.Rect, background ui.Color) {
	f := t.visible
	l := t.viewLayout(f.scroll)
	if background.A == 0 {
		fill := t.backgroundColor(f.colors.Background)
		if !t.opts.Transparent || fill != t.opts.Theme.Background {
			p.Fill(r, fill, 0)
		}
		background = colorOf(f.colors.Background)
	}
	lineY := func(y int) float32 { return r.Y + l.RowTop(y) }
	if t.lag > 0 {
		p.AnimationFrame()
	}
	mask := t.pageClip()
	paint := func() { t.drawRows(p, r, lineY, background) }
	if mask.top == 0 && mask.prefixWidth == 0 {
		paint()
	} else {
		if mask.prefixWidth > 0 {
			p.Clip(ui.Rect{X: r.X, Y: r.Y + mask.prefixBottom, W: mask.prefixWidth, H: r.H - mask.prefixBottom}, 0, paint)
		}
		p.Clip(ui.Rect{X: r.X + mask.prefixWidth, Y: r.Y + mask.top, W: r.W - mask.prefixWidth, H: r.H - mask.top}, 0, paint)
	}
}

func (t *Terminal) drawOverlay(p *ui.Painter, r ui.Rect, barHovered, highContrast bool, background ui.Color) {
	f := t.visible
	if background.A == 0 {
		background = colorOf(f.colors.Background)
	}
	t.drawScrollbar(p, r, barHovered, highContrast, background)
	cur := f.cursor
	if !t.follow || !cur.InView || !cur.Visible {
		return
	}
	if t.lag > 0 {
		// Paint the cursor again on the frame where the grid settles.
		p.AnimationFrame()
		return
	}
	if cur.Blinking && !t.ended && t.preedit == "" {
		const half = time.Millisecond * 600
		if t.startBlink.IsZero() {
			t.startBlink = p.Now()
		}
		elapsed := max(0, p.Now().Sub(t.startBlink))
		p.After(half - elapsed%half)
		if elapsed/half%2 != 0 {
			return
		}
	}
	cursorColor := t.opts.Theme.Cursor
	if f.colors.HasCursor {
		cursorColor = configuredColor(f.colors.Cursor, cursorColor)
	}
	rect := t.cursorRect()
	rect.X += r.X
	rect.Y += r.Y
	if t.preedit != "" {
		g := t.paint.shape(t.preedit, t.font, paintFont{})
		w := float32(0)
		for _, v := range g {
			w += v.Advance
		}
		box := rect
		box.W = max(w, rect.W)
		p.Fill(box, background, 0)
		p.Glyphs(g, rect.X, rect.Y+t.baseline, configuredColor(f.colors.Foreground, t.opts.Theme.Foreground))
		p.Fill(ui.Rect{X: rect.X, Y: rect.Y + rect.H - 1, W: box.W, H: 1}, cursorColor, 0)
		return
	}
	if cursorColor.A == 0 {
		return
	}
	if cur.Shape == cursorStyleBlockHollow {
		p.Stroke(rect, cursorColor, 0, 1/t.scale)
		return
	}
	switch cur.Shape {
	case cursorStyleBar:
		rect.W = max(1, 1.5*t.scale) / t.scale
	case cursorStyleUnderline:
		h := float32(math.Round(float64(1.5*t.scale))) / t.scale
		rect.Y += rect.H - h
		rect.H = h
	}
	p.Fill(rect, cursorColor, 0)
	if cur.Shape == cursorStyleBlock {
		for _, row := range f.rows {
			if row.y == int(cur.Y) {
				for _, cell := range row.cells {
					if cell.column == int(cur.X) {
						p.Glyphs(t.paint.shape(cell.text, t.font, paintFont{cell.attrs&cellBold != 0, cell.attrs&cellItalic != 0}), rect.X, rect.Y+t.baseline, t.opts.Theme.CursorText)
						break
					}
				}
				break
			}
		}
	}
}

// Positions are relative to the start of the row. A pane can move, or
// scroll a fraction of a line, without reshaping or regrouping its text.
type rowOp struct {
	rect     ui.Rect
	ink      ui.Color
	glyphEnd int
}

type paintedRow struct {
	first                    *glyphCell
	selected                 bool
	selection                selectionRange
	bg                       ui.Color
	glyphs                   []ui.Glyph
	backgrounds, foregrounds []rowOp
}

func (t *Terminal) prepareRow(row *paintedRow, line *screenRow, bg ui.Color) {
	// frame reuses the immutable cells of a clean row. A new slice means
	// new content even when the VT kept the row's ID.
	var first *glyphCell
	if len(line.cells) > 0 {
		first = &line.cells[0]
	}
	if row.first == first && row.bg == bg && row.selected == line.selected && row.selection == line.selection {
		return
	}
	row.first, row.bg, row.selected, row.selection = first, bg, line.selected, line.selection
	row.glyphs = row.glyphs[:0]
	row.backgrounds = row.backgrounds[:0]
	row.foregrounds = row.foregrounds[:0]
	l := t.layout
	if line.selected {
		band := ui.Rect{X: float32(line.selection.First) * l.CellWidth, W: float32(line.selection.Last-line.selection.First+1) * l.CellWidth, H: l.LineHeight}
		row.backgrounds = append(row.backgrounds, rowOp{rect: band, ink: t.opts.Theme.Selection})
	}
	var ink ui.Color
	rendered := 0
	flush := func() {
		if len(row.glyphs) > rendered {
			rendered = len(row.glyphs)
			row.foregrounds = append(row.foregrounds, rowOp{ink: ink, glyphEnd: rendered})
		}
	}
	for _, cell := range line.cells {
		x := float32(cell.column) * l.CellWidth
		fg, back := cell.fg, cell.bg
		if cell.attrs&cellInverse != 0 {
			if cell.attrs&cellHasBackground == 0 {
				back = bg
			}
			fg, back = back, fg
		}
		if line.selected && cell.column >= int(line.selection.First) && cell.column <= int(line.selection.Last) {
			if t.useSelectionText {
				fg = t.opts.Theme.SelectionText
			}
		} else if back.A != 0 {
			row.backgrounds = append(row.backgrounds, rowOp{rect: ui.Rect{X: x, W: l.CellWidth, H: l.LineHeight}, ink: back})
		}
		if cell.attrs&cellInvisible != 0 || cell.kitty != nil {
			continue
		}
		if len(cell.text) > 0 && cell.text[0] >= utf8.RuneSelf {
			if runeAtCell, _ := utf8.DecodeRuneInString(cell.text); runeAtCell == kittyPlaceholder {
				continue
			}
		}
		if cell.attrs&cellFaint != 0 {
			fg = fg.Alpha(.6)
		}
		if cell.text != "" {
			if fg != ink {
				flush()
				ink = fg
			}
			for _, glyph := range t.paint.shape(cell.text, t.font, paintFont{cell.attrs&cellBold != 0, cell.attrs&cellItalic != 0}) {
				glyph.X += x
				row.glyphs = append(row.glyphs, glyph)
			}
		}
		rule := func(dy float32) {
			flush()
			row.foregrounds = append(row.foregrounds, rowOp{rect: ui.Rect{X: x, Y: dy, W: l.CellWidth, H: 1 / t.scale}, ink: fg})
		}
		if cell.attrs&cellUnderline != 0 {
			rule(t.baseline + 1)
		}
		if cell.attrs&cellStrike != 0 {
			rule(l.LineHeight * .5)
		}
		if cell.attrs&cellOverline != 0 {
			rule(0)
		}
	}
	flush()
}

func (t *Terminal) drawRows(p *ui.Painter, r ui.Rect, lineY func(int) float32, bg ui.Color) {
	l, f := t.layout, t.visible
	if len(t.paint.rows) != len(f.rows) {
		t.paint.rows = make([]paintedRow, len(f.rows))
	}
	start := r.X + l.Side
	t.paintPictures(p, r, lineY, -1)
	for _, backgrounds := range [...]bool{true, false} {
		if !backgrounds {
			t.paintPictures(p, r, lineY, 0)
		}
		for i := range f.rows {
			line := &f.rows[i]
			y := lineY(line.y)
			if y+l.LineHeight <= r.Y || y >= r.Y+r.H {
				continue
			}
			row := &t.paint.rows[i]
			ops := row.foregrounds
			if backgrounds {
				t.prepareRow(row, line, bg)
				ops = row.backgrounds
			}
			first := 0
			for _, op := range ops {
				if op.glyphEnd != 0 {
					p.Glyphs(row.glyphs[first:op.glyphEnd], start, y+t.baseline, op.ink)
					first = op.glyphEnd
				} else {
					rect := op.rect
					rect.X += start
					rect.Y += y
					p.Fill(rect, op.ink, 0)
				}
			}
		}
	}
	t.paintPictures(p, r, lineY, 1)
}

func (t *Terminal) scrollbar(s scrollRange) ui.Scrollbar {
	l := t.layout
	// Pixel units let the thumb reach a live edge that falls within a row.
	tail := s.Total - s.Len
	content := float32(s.Total) * l.LineHeight
	pageHeight := float32(s.Len)*l.LineHeight + float32(float64(tail)-t.livePosition(tail))*l.LineHeight
	return ui.Scrollbar{Box: ui.Rect{Y: l.Header, W: l.Width, H: l.Height - l.Header - l.Footer}, View: pageHeight, Content: content, Offset: float32(t.position(s)) * l.LineHeight, Style: ui.ScrollbarStyle{MinLength: 22}}
}

const (
	scrollbarStrip = 12
	scrollbarHold  = time.Second
	scrollbarFade  = 300 * time.Millisecond
)

func (t *Terminal) overScrollbar(x, y float32) bool {
	l := t.layout
	return x >= l.Width-scrollbarStrip && x < l.Width && y >= l.Header && y < l.Height-l.Footer
}

type scrollbarInk struct {
	foreground, background rgb
	highContrast           bool
	color                  ui.Color
}

func (t *Terminal) scrollbarColor(highContrast bool, fill ui.Color) ui.Color {
	fg, bg := t.visible.colors.Foreground, rgb{fill.R, fill.G, fill.B}
	cached := t.barInk
	sameColors := fg == cached.foreground && bg == cached.background
	if sameColors && highContrast == cached.highContrast && cached.color.A != 0 {
		return cached.color
	}
	foreground := color.NRGBA{R: fg.R, G: fg.G, B: fg.B, A: 255}
	background := color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: 255}
	minimum := 3.1
	if highContrast {
		minimum = 4.5
	}
	ink := theme.EnsureContrast(theme.Mix(background, foreground, .5), background, minimum)
	t.barInk = scrollbarInk{
		foreground: fg, background: bg, highContrast: highContrast, color: ui.RGB(ink.R, ink.G, ink.B),
	}
	return t.barInk.color
}

func (t *Terminal) drawScrollbar(p *ui.Painter, r ui.Rect, hovered, highContrast bool, background ui.Color) {
	s := t.visible.scroll
	bar := t.scrollbar(s)
	now := p.Now()
	// Measuring from the live edge keeps incoming output from waking the
	// scrollbar while the viewport follows it.
	back := t.livePosition(s.Total-s.Len) - t.position(s)
	lit := bar.Scrolls() && (hovered || t.dragBar)
	if back != t.barBack || (t.barLit && !lit) {
		t.barSeen = now
	}
	t.barBack, t.barLit = back, lit
	if !bar.Scrolls() {
		return
	}
	opacity := float32(1)
	if !lit {
		elapsed := now.Sub(t.barSeen)
		switch {
		case t.barSeen.IsZero() || elapsed >= scrollbarHold+scrollbarFade:
			return
		case elapsed < scrollbarHold:
			p.After(scrollbarHold - elapsed)
		default:
			opacity = float32(scrollbarHold+scrollbarFade-elapsed) / float32(scrollbarFade)
			p.AnimationFrame()
		}
	}
	ink := t.scrollbarColor(highContrast, background).Alpha(opacity)
	if ink.A == 0 {
		return
	}
	bar.Box.X += r.X
	bar.Box.Y += r.Y
	// The SDK's color override multiplies alpha by the theme thumb. Style
	// colors carry the final opacity so the existing fade is applied once.
	bar.Style.Thumb, bar.Style.Hover, bar.Style.Active = ink, ink, ink
	p.ScrollbarThumb(bar, ui.ScrollbarState{Dragging: t.dragBar, Hovered: hovered})
}
