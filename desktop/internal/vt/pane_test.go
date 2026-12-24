package vt

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type testStream struct {
	*io.PipeReader
	writes chan string
}

func (s testStream) Write(b []byte) (int, error) { s.writes <- string(b); return len(b), nil }

func TestLiveTerminalPreservesExtendedPaletteAndTrueColor(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	theme := terminal.DarkTheme()
	extra := map[int]color.NRGBA{200: {R: 11, G: 22, B: 33, A: 255}}
	term, err := NewWithPalette(terminal.Options{Conn: testStream{r, make(chan string, 4)}, Theme: theme}, 8, 2, nil, extra)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("\x1b[38;5;200;48;2;1;2;3mX"))
	check := func(want ui.Color) {
		t.Helper()
		term.mu.Lock()
		defer term.mu.Unlock()
		frame, err := term.g.frame(NewLayout(80, 44, 0, 0, 0, 10, 20), 1, frame{}, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range frame.rows {
			if row.y == 0 && len(row.cells) > 0 {
				if got := row.cells[0]; got.fg != want || got.bg != ui.RGB(1, 2, 3) {
					t.Fatalf("got fg=%v bg=%v, want fg=%v and explicit RGB background", got.fg, got.bg, want)
				}
				return
			}
		}
		t.Fatal("missing colored cell")
	}
	check(ui.RGB(11, 22, 33))
	preview, err := term.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	term.SetTheme(theme)
	check(ui.RGB(255, 0, 215))
	term.SetThemeWithPalette(theme, extra)
	check(ui.RGB(11, 22, 33))
	term.SetTheme(theme)
	term.Feed(preview.Data)
	check(ui.RGB(11, 22, 33))
}

func TestFrameKeepsStyledBlankCells(t *testing.T) {
	g, err := newGrid(8, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.close)
	g.write([]byte(" \x1b[41m\x1b[X\x1b[C\x1b[48;2;1;2;3m\x1b[X\x1b[C\x1b[0mz"))
	f, err := g.frame(NewLayout(80, 44, 0, 0, 0, 10, 20), 1, frame{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range f.rows {
		if row.y != 0 {
			continue
		}
		cells := row.cells
		if len(cells) != 4 {
			t.Fatalf("got %d cells, want the explicit space, two background cells and z", len(cells))
		}
		if cells[0].text != " " || cells[1].bg != colorOf(f.colors.Palette[1]) ||
			cells[2].bg != ui.RGB(1, 2, 3) || cells[3].text != "z" {
			t.Fatalf("unexpected rendered cells: %+v", cells)
		}
		return
	}
	t.Fatal("missing first visible row")
}

// A wrapped CJK row, the drag hit test and the IME caret must all use the
// same physical grid, including the fractional part of a scroll.
func TestPaneCoordinates(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	s := testStream{r, make(chan string, 32)}
	term, err := New(terminal.Options{Conn: s, Theme: terminal.DarkTheme(), Font: terminal.Font{Family: "Menlo, monospace", Size: 16, LineHeight: 1.2}}, 67, 15, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	test := ui.NewTester(func(c *ui.Context) { View(c, term, 38, 32, 12).Fill().AutoFocus() }, 700, 424)
	test.SetScale(2)
	test.Frame()
	l := term.layout
	t.Logf("columns %d rows %d top %.2f cell %.2f × %.2f", l.Columns, l.Rows, l.GridTop, l.CellWidth, l.LineHeight)
	for i := range 45 {
		term.Feed([]byte(fmt.Sprintf("%03d-%s\r\n", i, strings.Repeat("中文", 22))))
	}
	test.Frame()
	test.Advance(200 * time.Millisecond)
	test.Scroll(200, 200, 0, -l.LineHeight*4.5)
	test.Frame()
	f := term.visible
	if term.follow || term.fraction == 0 {
		t.Fatal("wheel did not enter fractional scrollback")
	}
	var before, after bool
	for i, r := range f.rows {
		if i > 0 && r.y != f.rows[i-1].y+1 {
			t.Fatal("gap between rendered rows")
		}
		before = before || r.y < 0 && len(r.cells) > 0
		after = after || r.y >= l.Rows && len(r.cells) > 0
	}
	if !before || !after {
		t.Fatal("missing real neighboring rows")
	}
	var first, second screenRow
	for i := 0; i+1 < len(f.rows); i++ {
		row := f.rows[i]
		if row.y >= 1 && row.y < l.Rows-2 && len(row.cells) > 5 && row.cells[0].text != "中" && row.cells[0].text != "文" {
			first, second = row, f.rows[i+1]
			break
		}
	}
	if len(first.cells) == 0 {
		t.Fatal("missing wrapped rows")
	}
	drawn := term.viewLayout(f.scroll)
	x := func(col int) float32 { return l.Side + (float32(col)+.4)*l.CellWidth }
	y := func(row screenRow) float32 { return drawn.RowTop(row.y) + l.LineHeight*.5 }
	test.Press(x(0), y(first))
	test.Move(x(5), y(second))
	test.Release(x(5), y(second))
	test.Command("copy")
	var want strings.Builder
	for _, cell := range first.cells {
		want.WriteString(cell.text)
	}
	for _, cell := range second.cells {
		if cell.column <= 5 {
			want.WriteString(cell.text)
		}
	}
	if got := test.Clipboard(); got != want.String() {
		t.Fatalf("wrapped selection %q, want %q", got, want.String())
	}
	test.Compose("zhongwen", 8)
	test.Key(0, ui.KeyEnter)
	select {
	case got := <-s.writes:
		t.Fatalf("preedit leaked %q", got)
	case <-time.After(20 * time.Millisecond):
	}
	test.Type("中文")
	test.Frame()
	select {
	case got := <-s.writes:
		if got != "中文" {
			t.Fatalf("commit %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("missing commit")
	}
	if !term.follow || term.preedit != "" || term.cursorRect().Y+l.LineHeight != l.Height-l.Footer {
		t.Fatal("input did not return above the status bar")
	}
}

func TestHistoryClickStaysLocalAndPressKeepsItsRecipient(t *testing.T) {
	reader, writer := io.Pipe()
	writes := make(chan string, 16)
	term, err := New(terminal.Options{
		Conn: testStream{reader, writes}, Theme: terminal.LightTheme(),
		Font: terminal.Font{Family: "monospace", Size: 13},
	}, 40, 12, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); writer.Close() })
	view := ui.NewTester(func(c *ui.Context) { View(c, term, 0, 0, 4).Fill().AutoFocus() }, 250, 120)
	term.Feed([]byte(strings.Repeat("history\r\n", 80) + "current screen\x1b[?1000h\x1b[?1006h"))
	view.Frame()
	send := func(kind ui.InputKind, mods ui.Modifiers, delta float32) {
		t.Helper()
		term.inputEvent(term.inputOwner, ui.InputEvent{Kind: kind, Mods: mods, X: 30, Y: 30, DY: delta}, ui.Services{})
	}
	readWrites := func() []string {
		t.Helper()
		term.queueWrite([]byte("end"))
		var got []string
		for {
			select {
			case data := <-writes:
				if data == "end" {
					return got
				}
				got = append(got, data)
			case <-time.After(time.Second):
				t.Fatal("terminal output queue stalled")
			}
		}
	}

	send(ui.InputScroll, ui.Shift, -700)
	view.Frame()
	if term.follow {
		t.Fatal("did not enter scrollback")
	}
	send(ui.InputPointerDown, 0, 0)
	send(ui.InputPointerUp, 0, 0)
	if got := readWrites(); len(got) != 0 {
		t.Fatalf("clicking history sent input to the live screen: %q", got)
	}

	send(ui.InputScroll, 0, 10000)
	view.Frame()
	if !term.follow {
		t.Fatal("did not return to the live screen")
	}
	send(ui.InputPointerDown, 0, 0)
	send(ui.InputPointerUp, ui.Shift, 0)
	got := readWrites()
	if len(got) != 2 || !strings.HasSuffix(got[0], "M") || !strings.HasSuffix(got[1], "m") {
		t.Fatalf("changing Shift split a remote press from its release: %q", got)
	}
	send(ui.InputPointerDown, ui.Shift, 0)
	send(ui.InputPointerUp, 0, 0)
	if got := readWrites(); len(got) != 0 {
		t.Fatalf("releasing a local selection sent an unmatched remote release: %q", got)
	}
}

func TestResizePublishesCurrentCaret(t *testing.T) {
	term, view := regressionPane(t)
	term.Feed([]byte(strings.Repeat("some output\r\n", 38)))
	view.Frame()
	before, _ := view.TextCaret()
	view.SetSize(300, 250)
	got, active := view.TextCaret()
	if want := term.cursorRect(); !active || got != want || got.Y == before.Y {
		t.Fatalf("input-method caret after resize = %v (active %t), want %v", got, active, want)
	}
}

func TestReducedMotionStopsOutputSlideButKeepsCursorBlink(t *testing.T) {
	term, view := regressionPane(t)
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	term.Feed([]byte(strings.Repeat("one line\r\n", 80)))
	view.Frame()
	term.Feed([]byte("another line\r\n\x1b[1 q"))
	view.Frame()
	if term.lag != 0 {
		t.Fatalf("reduced motion left a %.2f-row live-output slide", term.lag)
	}
	caret := term.cursorRect()
	pixel := func() color.RGBA {
		return view.Image().RGBAAt(int(2*(caret.X+caret.W/2)), int(2*(caret.Y+caret.H/2)))
	}
	before := pixel()
	view.Advance(650 * time.Millisecond)
	if pixel() == before {
		t.Fatal("the cursor stopped blinking despite the terminal's cursor mode")
	}
}

func TestResolvedTerminalKeepsTransparentCursorAndSelection(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	th := terminal.LightTheme()
	th.Background = ui.RGB(255, 255, 255)
	th.Foreground = ui.RGB(0, 0, 0)
	th.Cursor, th.CursorText = ui.Transparent, ui.Transparent
	th.Selection, th.SelectionText = ui.RGBA(17, 34, 51, 0), ui.Transparent
	term, err := NewWithPalette(terminal.Options{
		Conn: testStream{r, make(chan string, 4)}, Theme: th,
		Font: terminal.Font{Family: "monospace", Size: 13}, NoBlink: true,
	}, 40, 12, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	view := ui.NewTester(func(c *ui.Context) { View(c, term, 0, 0, 4).Fill().AutoFocus() }, 250, 120)
	term.Feed([]byte("Text    "))
	view.Frame()
	l := term.layout
	x := func(col int) float32 { return l.Side + (float32(col)+.4)*l.CellWidth }
	y := l.GridTop + 3
	pixel := func() color.RGBA { return view.Image().RGBAAt(int(x(8)), int(y)) }
	white := color.RGBA{255, 255, 255, 255}
	if got := pixel(); got != white {
		t.Fatalf("transparent cursor painted %v", got)
	}
	term.Feed([]byte("\x1b]12;#ff0000\x07"))
	view.Frame()
	if got := pixel(); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("OSC cursor color = %v", got)
	}
	term.Feed([]byte("\x1b]112\x07"))
	view.Frame()
	if got := pixel(); got != white {
		t.Fatalf("reset did not restore transparent cursor: %v", got)
	}
	view.Press(x(0), y)
	view.Move(x(12), y)
	view.Release(x(12), y)
	img := view.Image()
	if !term.visible.rows[0].selected {
		t.Fatal("missing live selection")
	}
	for py := int(l.GridTop); py < int(l.GridTop+l.LineHeight); py++ {
		for px := int(l.Side); px < int(x(11)); px++ {
			if got := img.RGBAAt(px, py); got != white {
				t.Fatalf("transparent selection painted %v at %d,%d", got, px, py)
			}
		}
	}
}

func TestTerminalPaletteAlphaOnlyAppliesToItsOwnCells(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	th := terminal.DarkTheme()
	th.Foreground = ui.RGBA(1, 2, 3, .5)
	th.Palette[1] = ui.RGBA(11, 22, 33, 0)
	extra := map[int]color.NRGBA{200: {R: 11, G: 22, B: 33, A: 80}}
	term, err := NewWithPalette(terminal.Options{Conn: testStream{r, make(chan string, 4)}, Theme: th}, 8, 2, nil, extra)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("A\x1b[31;48;5;200mB\x1b[38;2;11;22;33mC\x1b[2X\x1b[2C\x1b[48;2;11;22;33m\x1b[K"))
	var previous frame
	check := func(fg, red, bg ui.Color) {
		t.Helper()
		term.mu.Lock()
		defer term.mu.Unlock()
		f, err := term.g.frame(NewLayout(80, 44, 0, 0, 0, 10, 20), 1, previous, false)
		if err != nil {
			t.Fatal(err)
		}
		previous = f
		cells := f.rows[0].cells
		if len(cells) < 3 || cells[0].fg != fg || cells[1].fg != red || cells[1].bg != bg || cells[2].fg != ui.RGB(11, 22, 33) {
			t.Fatalf("wrong default, indexed or RGB inks: %+v", cells)
		}
		if len(cells) != 8 || cells[3].bg != bg || cells[4].bg != bg || cells[5].bg != ui.RGB(11, 22, 33) {
			t.Fatalf("erased indexed and RGB cells lost their background: %+v", cells)
		}
	}
	bg := ui.Color{R: 11, G: 22, B: 33, A: 80}
	check(th.Foreground, th.Palette[1], bg)
	term.Feed([]byte("\x1b]4;1;#006699\x07"))
	check(th.Foreground, ui.RGB(0, 102, 153), bg)
	term.Feed([]byte("\x1b]104;1\x07"))
	check(th.Foreground, th.Palette[1], bg)
	th.Foreground.A, th.Palette[1].A = 255, 255
	term.SetThemeWithPalette(th, extra)
	check(th.Foreground, th.Palette[1], bg)
}

func TestTranslucentSelectionUsesTheSameFillAcrossBlankCells(t *testing.T) {
	reader, writer := io.Pipe()
	scheme := terminal.LightTheme()
	scheme.Background, scheme.Selection = ui.RGB(255, 255, 255), ui.RGBA(0, 0, 0, .5)
	term, err := New(terminal.Options{
		Conn: testStream{reader, make(chan string, 16)}, Theme: scheme,
		Font: terminal.Font{Family: "monospace", Size: 13}, NoBlink: true,
	}, 40, 12, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); writer.Close() })
	view := ui.NewTester(func(c *ui.Context) { View(c, term, 0, 0, 4).Fill().AutoFocus() }, 250, 120)
	term.Feed([]byte("        "))
	view.Frame()
	l := term.layout
	x := func(col int) float32 { return l.Side + (float32(col)+.4)*l.CellWidth }
	y := l.GridTop + 3
	view.Press(x(0), y)
	view.Move(x(12), y)
	view.Release(x(12), y)
	img := view.Image()
	written := img.RGBAAt(int(x(0)), int(y))
	empty := img.RGBAAt(int(x(10)), int(y))
	if written != empty || empty.R < 126 || empty.R > 128 {
		t.Fatalf("50%% selection over white gave %v on written spaces and %v on empty cells", written, empty)
	}
}

func TestKeyBytesPasteBytesOutOfSpaceAndGestureCleanup(t *testing.T) {
	g, err := newGrid(20, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer g.close()
	enc, err := g.newInput()
	if err != nil {
		t.Fatal(err)
	}
	defer g.freeInput(enc)

	// Retry on GHOSTTY_OUT_OF_SPACE (-3) with resized buffer.
	calls := 0
	got := retryOutOfSpace(2, func(buf []byte, n *uintptr) int32 {
		calls++
		payload := []byte("resized-ok")
		if len(buf) < len(payload) {
			*n = uintptr(len(payload))
			return outOfSpace
		}
		copy(buf, payload)
		*n = uintptr(len(payload))
		return 0
	})
	if calls != 2 || string(got) != "resized-ok" {
		t.Fatalf("retryOutOfSpace = (%d calls, %q), want (2, resized-ok)", calls, got)
	}
	if fail := retryOutOfSpace(4, func([]byte, *uintptr) int32 { return -1 }); fail != nil {
		t.Fatalf("expected nil on non-space error, got %q", fail)
	}

	// Real keyBytes with empty text and non-empty text, and pasteBytes in bracketed mode.
	kEmpty := g.keyBytes(enc, keyActionPress, specialKeys[ui.KeyEnter].code, 0, 0, '\r', "")
	if string(kEmpty) != "\r" {
		t.Fatalf("keyBytes(Enter) = %q, want \\r", kEmpty)
	}
	kText := g.keyBytes(enc, keyActionPress, keyFor(ui.KeyA).code, 0, 0, 'a', "abc")
	if len(kText) == 0 {
		t.Fatal("keyBytes with text returned empty")
	}
	if g.pasteBytes("") != nil {
		t.Fatal("pasteBytes empty string should return nil")
	}
	g.write([]byte("\x1b[?2004h"))
	pasted := g.pasteBytes(strings.Repeat("xy", 40))
	if !bytes.HasPrefix(pasted, []byte("\x1b[200~")) || !bytes.HasSuffix(pasted, []byte("\x1b[201~")) {
		t.Fatalf("bracketed pasteBytes = %q", pasted)
	}

	// closeGesture must zero handles so calling twice is safe.
	g.closeGesture()
	if g.selection != (gesture{}) {
		t.Fatalf("closeGesture left non-zero handles: %+v", g.selection)
	}
	g.closeGesture()
}

func TestNewValidationSetCursorSetThemeNilAndExtremeResize(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	s := testStream{r, make(chan string, 16)}

	if _, err := New(terminal.Options{
		Conn: s, Theme: terminal.DarkTheme(), Cursor: terminal.CursorStyle(99),
	}, 20, 4, nil); err == nil {
		t.Fatal("expected error for invalid opts.Cursor")
	}

	term, err := New(terminal.Options{
		Conn: s, Theme: terminal.DarkTheme(), Font: terminal.Font{Family: "monospace", Size: 13},
	}, 20, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	// nil wake and SetTheme(nil) must not panic.
	term.Feed([]byte("hello"))
	term.SetTheme(nil)

	// SetCursor under lock updates options and native VT state.
	term.SetCursor(terminal.CursorUnderline, false)
	term.mu.Lock()
	f, ferr := term.g.frame(NewLayout(200, 100, 0, 0, 0, 10, 20), 1, frame{}, false)
	term.mu.Unlock()
	if ferr != nil {
		t.Fatal(ferr)
	}
	if term.opts.Cursor != terminal.CursorUnderline || !term.opts.NoBlink || f.cursor.Shape != cursorStyleUnderline || f.cursor.Blinking {
		t.Fatalf("SetCursor did not apply: opts=%+v cursor=%+v", term.opts, f.cursor)
	}
	term.SetCursor(terminal.CursorBar, true)
	term.mu.Lock()
	f2, ferr2 := term.g.frame(NewLayout(200, 100, 0, 0, 0, 10, 20), 1, frame{}, false)
	term.mu.Unlock()
	if ferr2 != nil {
		t.Fatal(ferr2)
	}
	if term.opts.Cursor != terminal.CursorBar || term.opts.NoBlink || f2.cursor.Shape != cursorStyleBar || !f2.cursor.Blinking {
		t.Fatalf("SetCursor(Bar, true) did not apply: opts=%+v cursor=%+v", term.opts, f2.cursor)
	}
	term.SetCursor(terminal.CursorStyle(-1), true)

	// Extreme resize dimensions clamp safely.
	term.mu.Lock()
	ok := term.updateLayout(1e9, 1e9, 0, 0, 0, 1)
	cols, rows := term.g.cols, term.g.rows
	okTiny := term.updateLayout(1, 1, 0, 0, 0, 0.01)
	px, py := term.cellPixelsX, term.cellPixelsY
	tCols, tRows := term.g.cols, term.g.rows
	term.mu.Unlock()
	if !ok || cols > maxGridDimension || rows > maxGridDimension || cols < 1 || rows < 1 || cols*rows > maxGridCells {
		t.Fatalf("huge resize gave ok=%v cols=%d rows=%d", ok, cols, rows)
	}
	if !okTiny || px < 1 || py < 1 || tCols < 1 || tRows < 1 {
		t.Fatalf("tiny resize gave ok=%v px=%d py=%d cols=%d rows=%d", okTiny, px, py, tCols, tRows)
	}
}

func TestPlaceholderTileZeroGuardAndLinksSchemeFilter(t *testing.T) {
	bmp := ui.NewBitmap(image.NewNRGBA(image.Rect(0, 0, 10, 10)))
	pl := placement{picture: &picture{bitmap: bmp}}
	if _, ok := pl.placeholderTile(virtualCell{}, 0, 0, Layout{CellWidth: 0, LineHeight: 16}, 1); ok {
		t.Fatal("expected false for cw == 0")
	}
	if _, ok := pl.placeholderTile(virtualCell{}, 0, 0, Layout{CellWidth: 8, LineHeight: 0}, 1); ok {
		t.Fatal("expected false for ch == 0")
	}
	if _, ok := pl.placeholderTile(virtualCell{}, 0, 0, Layout{CellWidth: 8, LineHeight: 16}, 0); ok {
		t.Fatal("expected false for scale == 0")
	}
	if _, ok := pl.placeholderTile(virtualCell{}, 0, 0, Layout{CellWidth: 0.5, LineHeight: 0.5}, 1); ok {
		// Sub-pixel tile truncates uint32 width/height to 0, must reject without div-by-zero.
		t.Fatal("expected false when tile pixel size truncates to 0")
	}

	g, err := newGrid(60, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer g.close()
	term := &Terminal{
		g: g,
		visible: frame{
			rows: []screenRow{
				{y: 0, cells: cellsFromString("https://example.com/a")},
				{y: 1, cells: cellsFromString("mailto:ops@example.com")},
				{y: 2, cells: cellsFromString("javascript:alert(1)")},
				{y: 3, cells: cellsFromString("http:///no-host")},
			},
		},
	}
	var ref gridRef
	if got := term.linkAt(&ref, 2, 0); got != "https://example.com/a" {
		t.Fatalf("https linkAt = %q", got)
	}
	if got := term.linkAt(&ref, 2, 1); got != "mailto:ops@example.com" {
		t.Fatalf("mailto linkAt = %q", got)
	}
	if got := term.linkAt(&ref, 2, 2); got != "" {
		t.Fatalf("javascript scheme should be rejected, got %q", got)
	}
	if got := term.linkAt(&ref, 2, 3); got != "" {
		t.Fatalf("hostless http URL should be rejected, got %q", got)
	}
}

func cellsFromString(s string) []glyphCell {
	out := make([]glyphCell, 0, len(s))
	for i, r := range s {
		out = append(out, glyphCell{column: i, text: string(r)})
	}
	return out
}

func TestOutboundQueueOverflowNotifiesOnUserInputOnly(t *testing.T) {
	term := &Terminal{}
	term.writeReady = sync.NewCond(&term.writeMu)

	var drops int
	term.SetOnWriteDrop(func() { drops++ })

	// Oversized single user write on an empty queue always notifies.
	oversized := make([]byte, maxTerminalOutboundBytes+1)
	term.queueUserWrite(oversized)
	term.queueUserWrite(oversized)
	if drops != 2 {
		t.Fatalf("oversized user writes notified %d times, want 2", drops)
	}

	// Fill the queue with a non-user burst; subsequent non-user overflow stays silent.
	term.queueWrite(make([]byte, maxTerminalOutboundBytes))
	term.queueWrite([]byte("vt-reply"))
	if drops != 2 {
		t.Fatalf("non-user overflow unexpectedly notified (drops=%d)", drops)
	}

	// User writes dropped while backed up notify once until the queue drains.
	term.queueUserWrite([]byte("a"))
	term.queueUserWrite([]byte("b"))
	if drops != 3 {
		t.Fatalf("backed-up user writes notified %d times total, want 3", drops)
	}

	// Simulate writeLoop draining the queue; next overflow notifies again.
	term.writeMu.Lock()
	term.out = nil
	term.outBytes = 0
	term.dropNotified = false
	term.writeMu.Unlock()

	term.queueWrite(make([]byte, maxTerminalOutboundBytes))
	term.queueUserWrite([]byte("c"))
	if drops != 4 {
		t.Fatalf("user write drop after drain notified %d times total, want 4", drops)
	}
}

func TestUnmountReleasesInputAndRetainsHiddenOutput(t *testing.T) {
	reader, writer := io.Pipe()
	writes := make(chan string, 32)
	var wakes atomic.Int32
	reconnect := 0
	term, err := New(terminal.Options{
		Conn: testStream{reader, writes}, Theme: terminal.DarkTheme(), Font: terminal.Font{Family: "monospace", Size: 13},
		OnKey: func(_ ui.Modifiers, key ui.Key) bool {
			if key == ui.KeyEnter {
				reconnect++
				return true
			}
			return false
		},
	}, 40, 12, func() { wakes.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); writer.Close() })
	show := true
	owner := "first"
	tt := ui.NewTester(func(c *ui.Context) {
		if show {
			View(c.Key(owner), term, 0, 0, 4).Fill().AutoFocus()
		}
	}, 360, 200)
	term.Feed([]byte("\x1b[?1000h\x1b[?1006h\x1b[>3u"))
	tt.Frame()
	tt.Frame()
	original := term.inputOwner
	owner = "second"
	tt.Frame()
	tt.Frame()
	if original == term.inputOwner || term.inputOwner == 0 || term.inputEvent(original, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter}, ui.Services{}) {
		t.Fatal("old view still owns input")
	}
	send := func(ev ui.InputEvent) bool { return term.inputEvent(term.inputOwner, ev, ui.Services{}) }
	send(ui.InputEvent{Kind: ui.InputCompose, Text: "zhong"})
	send(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter})
	if reconnect != 0 {
		t.Fatal("composition triggered reconnect")
	}
	send(ui.InputEvent{Kind: ui.InputText, Text: "中"})
	send(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter})
	if reconnect != 1 {
		t.Fatal("committed text blocked next enter")
	}
	send(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
	send(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 30, Y: 30})
	send(ui.InputEvent{Kind: ui.InputPointerDown, Button: 1, X: 30, Y: 30})
	send(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, X: 30, Y: 30})
	if term.remoteButtons != 2 || len(term.heldKeys) != 1 {
		t.Fatal("losing a held input before hide")
	}
	send(ui.InputEvent{Kind: ui.InputCompose, Text: "ni"})
	show = false
	tt.Frame()
	tt.Frame()
	if term.focused || term.remoteButtons != 0 || len(term.heldKeys) != 0 || term.preedit != "" || len(term.visible.rows) != 0 || send(ui.InputEvent{Kind: ui.InputText, Text: "late"}) {
		t.Fatal("hidden view retained input or paint state")
	}
	term.queueWrite([]byte("end"))
	var output strings.Builder
	for {
		select {
		case chunk := <-writes:
			if chunk == "end" {
				goto drained
			}
			output.WriteString(chunk)
		case <-time.After(time.Second):
			t.Fatal("input did not drain")
		}
	}
drained:
	got := output.String()
	if strings.Count(got, "M") != 2 || strings.Count(got, "m") != 2 || strings.Count(got, ":3A") != 1 || !strings.Contains(got, "中") {
		t.Fatalf("unbalanced releases: %q", got)
	}
	before := wakes.Load()
	term.Feed([]byte("background"))
	if wakes.Load() != before || !strings.Contains(term.Text(), "background") {
		t.Fatal("hidden output lost or requested a repaint")
	}
	show = true
	tt.Frame()
	if len(term.visible.rows) == 0 || !strings.Contains(term.Text(), "background") {
		t.Fatal("output not restored")
	}
	tt.SetWindowHidden(true)
	tt.Frame()
	if term.inputOwner != 0 || term.focused || len(term.visible.rows) != 0 {
		t.Fatal("minimized window retained terminal input or rows")
	}
	tt.SetWindowHidden(false)
	tt.Frame()
	if term.inputOwner == 0 || len(term.visible.rows) == 0 {
		t.Fatal("restoring window failed to refresh rows")
	}
}
