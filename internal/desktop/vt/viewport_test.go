package vt

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestRowPaintMatchesFreshGrid(t *testing.T) {
	term, view := regressionPane(t)
	term.Feed([]byte("\x1b[?25lASCII 中e\u0301\x1b[1;4;31mred\x1b[0m\r\n\x1b[7msecond\x1b[0m"))
	view.Frame()
	before := view.Image()
	check := func(name string) {
		t.Helper()
		view.Frame()
		got := view.Image()
		if bytes.Equal(before.Pix, got.Pix) {
			t.Fatalf("%s left the previous image on screen", name)
		}
		term.paint.rows = nil
		view.Frame()
		if !bytes.Equal(got.Pix, view.Image().Pix) {
			t.Fatalf("%s differs from a fresh grid", name)
		}
		before = got
	}
	term.Feed([]byte("\x1b[1;2HZ"))
	check("in-place edit")
	// Selection belongs to the row, independent of its reused cells.
	for i := range term.visible.rows {
		row := &term.visible.rows[i]
		if row.y == 0 {
			row.selected = true
			row.selection.First, row.selection.Last = 1, 4
		}
	}
	check("selection")
	term.Feed([]byte("\x1b[2;1H\x1b[2K"))
	check("erase")
}

func regressionPane(t *testing.T) (*Terminal, *ui.Tester) {
	t.Helper()
	reader, writer := io.Pipe()
	stream := testStream{reader, make(chan string, 32)}
	font := ui.Font{Family: "Menlo, monospace", Size: 13}
	m := font.Metrics()
	term, err := New(terminal.Options{Conn: stream, Theme: terminal.DarkTheme(), Font: terminal.Font{Family: font.Family, Size: font.Size, LineHeight: 19 / (m.Ascent + m.Descent + m.LineGap)}, NoBlink: true}, 52, 34, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); writer.Close() })
	view := ui.NewTester(func(c *ui.Context) { View(c, term, 36, 32, 8).Fill().AutoFocus() }, 432, 723)
	view.SetScale(2)
	view.Frame()
	// The number of columns depends on the installed font on other platforms;
	// the native macOS gate requires the exact 52 by 34 PTY.
	return term, view
}

func TestScrollbarHidesAfterInteraction(t *testing.T) {
	term, view := regressionPane(t)
	checkContrast := func(minimum float64) {
		t.Helper()
		img := view.Image()
		start, length := term.scrollbar(term.visible.scroll).Thumb()
		y := int(2 * (start + length/2))
		background := color.NRGBA(img.RGBAAt(img.Rect.Max.X-40, y))
		thumb := color.NRGBA(img.RGBAAt(img.Rect.Max.X-12, y))
		if contrast := theme.Contrast(thumb, background); contrast < minimum {
			t.Errorf("scrollbar against terminal background has contrast %.2f, want at least %.1f", contrast, minimum)
		}
	}
	ink := func() int {
		img := view.Image()
		var total int
		for y := 72; y < img.Rect.Max.Y-64; y++ {
			for x := img.Rect.Max.X - 24; x < img.Rect.Max.X; x++ {
				total += int(img.RGBAAt(x, y).R)
			}
		}
		return total
	}
	view.Move(200, 220)
	idle := ink()
	term.Feed([]byte(strings.Repeat("\r\n", 90)))
	view.Frame()
	view.Advance(2 * time.Second)
	if ink() != idle {
		t.Fatal("scrollbar still visible while following idle output")
	}

	view.Scroll(200, 220, 0, -90)
	shown := ink()
	if shown <= idle {
		t.Fatal("scrolling did not reveal scrollbar")
	}
	checkContrast(3)
	view.Advance(1150 * time.Millisecond)
	if faded := ink(); faded <= idle || faded >= shown {
		t.Fatalf("scrollbar did not fade: idle=%d shown=%d faded=%d", idle, shown, faded)
	}
	view.Advance(200 * time.Millisecond)
	if ink() != idle {
		t.Fatal("scrollbar did not disappear after fading")
	}

	view.Move(426, 220)
	view.Advance(2 * time.Second)
	if ink() <= idle {
		t.Fatal("right-edge hover did not keep scrollbar visible")
	}
	checkContrast(3)
	view.SetPreferences(ui.Preferences{HighContrast: true})
	checkContrast(4.5)
	view.Press(426, 220)
	view.Move(400, 240)
	view.Advance(2 * time.Second)
	if !term.dragBar || ink() <= idle {
		t.Fatal("scrollbar did not stay visible during drag")
	}
	checkContrast(4.5)
	view.Release(400, 240)
	view.Advance(2 * time.Second)
	if term.dragBar || ink() != idle {
		t.Fatal("scrollbar did not disappear after releasing drag")
	}
	term.SetTheme(terminal.LightTheme())
	view.Move(426, 220)
	checkContrast(4.5)
	view.SetPreferences(ui.Preferences{})
	checkContrast(3)
}

func TestEraseBoundary(t *testing.T) {
	term, view := regressionPane(t)
	for i := range 90 {
		term.Feed([]byte(fmt.Sprintf("old-%03d-%s\r\n", i, strings.Repeat("中", 27))))
	}
	term.Feed([]byte("\x1b[3;1H\x1b[J\x1b]0;title [2J\x07\x1b[\x18" + "2J"))
	view.Frame()
	if term.visible.hasPageStart {
		t.Fatal("partial erase, title, or cancelled CSI created a page boundary")
	}
	for _, b := range []byte("\x1b[H\x1b[JNEW") {
		term.Feed([]byte{b})
	}
	view.Frame()
	start := int(term.visible.scroll.Offset)
	if start == 0 || !term.visible.hasPageStart || int(term.visible.pageStart.Y) != start || term.pageClip().top != term.layout.Header+topInset || !strings.Contains(term.Text(), "old-007") {
		t.Fatal("fragmented full erase lost history or exposed it at the live top")
	}
	view.Scroll(100, 150, 0, -4)
	view.Frame()
	if top := term.pageClip().top; math.Abs(float64(top-(term.layout.Header+topInset-4))) > .01 {
		t.Fatalf("first four points of reveal: %v", top)
	}
	view.Scroll(100, 150, 0, -120)
	view.Frame()
	if term.pageClip().top != 0 {
		t.Fatal("history remained clipped")
	}
	term.Feed([]byte("\x1b[H\x1b[2JNEW"))
	view.Frame()
	if term.follow || !term.visible.hasPageStart || int(term.visible.pageStart.Y) != start || term.pageClip().top != 0 {
		t.Fatal("remote clear disturbed active history review")
	}
	view.Scroll(100, 150, 0, 1000)
	view.Frame()
	if !term.follow || term.viewLayout(term.visible.scroll).GridTop != term.layout.Header+topInset || term.pageClip().top != term.layout.Header+topInset {
		t.Fatal("returning to the sparse page left history above the prompt")
	}
	term.Feed([]byte("\x1b[?1049h\x1b[H\x1b[2Jalternate"))
	view.Frame()
	if term.pageClip().top != 0 {
		t.Fatal("main page boundary leaked into alternate screen")
	}
	term.Feed([]byte("\x1b[?1049l"))
	view.Frame()
	view.SetSize(344, 723)
	view.Frame()
	f := term.visible
	found := false
	for _, r := range f.rows {
		if int(f.scroll.Offset)+r.y != int(f.pageStart.Y) {
			continue
		}
		for _, cell := range r.cells {
			if cell.column == int(f.pageStart.X) && cell.text == "N" {
				found = true
			}
		}
	}
	if !f.hasPageStart || !found {
		t.Fatalf("tracked boundary %+v did not follow NEW after reflow", f.pageStart)
	}
	if term.cursorRect().Y != term.layout.GridTop {
		t.Fatalf("narrowing pulled old rows above the cleared prompt: cursor at %.1f, want %.1f", term.cursorRect().Y, term.layout.GridTop)
	}
	if f.pageStart.X > 0 && term.pageClip().topAt(term.layout.Side) <= term.pageClip().top {
		t.Fatal("pre-clear prefix of reflowed row would be visible")
	}
	term.Feed([]byte("\x1b[3J"))
	view.Frame()
	if strings.Contains(term.Text(), "old-007") {
		t.Fatal("explicit erase of saved history was ignored")
	}
}

func TestClearBreaksHistoryWrapBeforeResize(t *testing.T) {
	const prompt = "root@OpenWrt:~# "
	for _, tc := range []struct {
		name  string
		cols  int
		clear string
	}{
		{"erase-from-home", 58, "\x1b[H\x1b[J"},
		{"erase-display", 58, "\x1b[H\x1b[2J"},
		{"erase-then-home", 119, "\x1b[2J\x1b[H"},
		{"erase-from-bottom-right", 58, "\x1b[999;999H\x1b[1J\x1b[H"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term, view := regressionPane(t)
			resize := func(cols int) {
				t.Helper()
				width := 2*term.layout.Side + float32(cols)*term.layout.CellWidth
				view.SetSize(int(math.Ceil(float64(width))), 723)
				view.Frame()
				if term.g.cols != cols {
					t.Fatalf("got %d columns, want %d", term.g.cols, cols)
				}
			}
			resize(tc.cols)
			// Each line spans two rows. The last saved row continues onto the
			// first active row, which the remote erase is about to discard.
			line := strings.Repeat("x", tc.cols+15)
			term.Feed([]byte(strings.Repeat(line+"\r\n", 80)))
			if term.g.rows%2 != 0 {
				term.Feed([]byte("\r\n"))
			}
			term.Feed([]byte(tc.clear + prompt))
			view.Frame()
			history := term.Text()
			if !strings.HasSuffix(history, line+"\n"+line[:tc.cols]+"\n"+strings.TrimSpace(prompt)) {
				t.Fatal("clear did not preserve the last saved row separately from the prompt")
			}
			for _, cols := range []int{61, 119, 61, 51, 58} {
				resize(cols)
				f := term.visible
				if !f.hasPageStart || f.pageStart.X != 0 || uint64(f.pageStart.Y) != f.scroll.Offset ||
					f.cursor.X != uint16(len(prompt)) || f.cursor.Y != 0 {
					t.Fatalf("%d columns: page=%+v offset=%d cursor=(%d,%d)", cols, f.pageStart, f.scroll.Offset, f.cursor.X, f.cursor.Y)
				}
				if term.Text() != history {
					t.Fatalf("%d columns: resize changed the saved text", cols)
				}
			}
		})
	}
}

func TestLocalClearRetainsEditingLineAndScrollback(t *testing.T) {
	term, view := regressionPane(t)
	cmd := "prompt> " + strings.Repeat("文", term.layout.Columns)
	term.Feed([]byte("first\r\nsecond\r\n" + cmd))
	view.Frame()
	x, y := term.g.cursorPosition()
	term.Feed([]byte("\x1b[38;2;"))
	term.perform(terminal.ActionClearScreen, false, ui.Services{})
	term.Feed([]byte("24;"))
	term.Feed([]byte("80;150m"))
	view.Frame()
	afterX, afterY := term.g.cursorPosition()
	if !strings.Contains(term.Text(), "first\nsecond\n"+cmd) || x != afterX || int(y)-int(afterY) != 2 || term.pageClip().top != term.layout.Header+topInset {
		t.Fatalf("local clear did not preserve wrapped command and scrollback: cursor (%d,%d) -> (%d,%d), text %q", x, y, afterX, afterY, term.Text())
	}
}
func TestPreciseMomentumAtLiveEdge(t *testing.T) {
	term, view := regressionPane(t)
	for i := range 85 {
		term.Feed([]byte(fmt.Sprintf("row-%03d\r\n", i)))
	}
	view.Frame()
	view.Advance(time.Second)
	var marker rowID
	for _, r := range term.visible.rows {
		if r.y == 6 {
			marker = r.id
		}
	}
	position := func() float32 {
		for _, r := range term.visible.rows {
			if r.id == marker {
				return term.viewLayout(term.visible.scroll).RowTop(r.y)
			}
		}
		t.Fatal("marker disappeared")
		return 0
	}
	wheel := func(dy float32, momentum bool) {
		term.inputEvent(term.inputOwner, ui.InputEvent{Kind: ui.InputScroll, X: 130, Y: 180, Precise: true, Momentum: momentum, DY: dy}, ui.Services{})
		view.Frame()
	}
	wheel(-45.6, false)
	prev := position()
	landed := false
	for i := range 90 {
		view.Advance(8 * time.Millisecond)
		wheel(float32(3.4-.031*float64(i)), i >= 3)
		now := position()
		if now > prev+.01 || (landed && !term.follow) {
			t.Fatalf("gesture reversed at event %d: %.2f -> %.2f", i, prev, now)
		}
		landed = term.follow
		prev = now
	}
	if !landed {
		t.Fatal("did not reach live tail")
	}
	term.Feed([]byte("output during momentum\r\n"))
	view.Frame()
	for range 3 {
		view.Advance(16 * time.Millisecond)
		wheel(.4, true)
	}
	if !(term.lag > 0 && term.lag < 1) || !term.follow {
		t.Fatal("momentum interrupted live output animation")
	}
	drawn := position()
	wheel(-2, false)
	if term.follow || term.lag != 0 || math.Abs(float64(position()-drawn-2)) > .01 {
		t.Fatal("reverse gesture did not take over at the painted position")
	}
}

func TestFractionalHistoryScrollKeepsCurrentVTRows(t *testing.T) {
	term, view := regressionPane(t)
	for range 90 {
		term.Feed([]byte("row\r\n"))
	}
	view.Frame()
	term.scrollTo(10)
	view.Frame()
	revision := term.revision
	view.Scroll(100, 150, 0, term.layout.LineHeight/4)
	view.Frame()
	if term.revision != revision || term.position(term.visible.scroll) != 10.25 {
		t.Fatalf("fractional scroll changed VT revision or position: %d, %v",
			term.revision, term.position(term.visible.scroll))
	}
	view.Scroll(100, 150, 0, term.layout.LineHeight)
	view.Frame()
	if term.revision != revision+1 || term.position(term.visible.scroll) != 11.25 {
		t.Fatalf("scroll past a row did not update the viewport: %d, %v",
			term.revision, term.position(term.visible.scroll))
	}
}

func TestHistoryViewportReusesOnlyUnchangedCells(t *testing.T) {
	term, view := regressionPane(t)
	for i := range 80 {
		term.Feed([]byte(fmt.Sprintf("\x1b[1;34;45mrow-%02d-中e\u0301\x1b[0m\r\n", i)))
	}
	term.Feed([]byte("before"))
	view.Frame()
	previous := make(map[rowID][]glyphCell, len(term.visible.rows))
	for _, row := range term.visible.rows {
		previous[row.id] = row.cells
	}

	view.Scroll(100, 150, 0, -2*term.layout.LineHeight)
	view.Frame()
	reused := false
	for _, row := range term.visible.rows {
		if old := previous[row.id]; len(old) > 0 && len(row.cells) > 0 && &old[0] == &row.cells[0] {
			reused = true
			break
		}
	}
	if !reused {
		t.Fatal("scrolling across rows discarded all overlapping cells")
	}
	checkAgainstFullRead := func() {
		t.Helper()
		expected, err := term.g.frame(term.layout, term.scale, frame{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(term.visible.rows, expected.rows) || term.visible.cursor != expected.cursor {
			t.Fatal("cached viewport differs from a full Ghostty read")
		}
	}
	checkAgainstFullRead()

	// Remote output reaches the live page while still browsing history.
	// Returning before another paint must not reuse the old live row.
	term.Feed([]byte("\r\x1b[38;2;4;5;6m後\x1b[0m"))
	term.inputEvent(term.inputOwner, ui.InputEvent{Kind: ui.InputScroll, X: 100, Y: 150, Precise: true, DY: 1000}, ui.Services{})
	view.Frame()
	if !term.follow || term.viewportRevision == term.revision {
		t.Fatal("returning to live with unseen output was treated as viewport-only movement")
	}
	checkAgainstFullRead()
}

func TestOutputBetweenLandingAndPaint(t *testing.T) {
	term, view := regressionPane(t)
	for range 45 {
		term.Feed([]byte("row\r\n"))
	}
	view.Frame()
	view.Scroll(100, 150, 0, -4)
	term.inputEvent(term.inputOwner, ui.InputEvent{Kind: ui.InputScroll, X: 100, Y: 150, Precise: true, Momentum: true, DY: 5}, ui.Services{})
	term.Feed([]byte("new\r\n"))
	view.Frame()
	if !term.follow || term.lag != 1 {
		t.Fatalf("one new row after unpainted landing: follow=%v lag=%v", term.follow, term.lag)
	}
}

func TestFixedGridInsets(t *testing.T) {
	for _, tc := range []struct {
		height float32
		rows   int
		bottom float32
	}{
		{700, 33, 3}, {711, 33, 14}, {715, 33, 18},
		{716, 34, 0}, {717, 34, 1}, {718, 34, 2}, {723, 34, 7},
		{735, 35, 0}, {736, 35, 1}, {737, 35, 2},
	} {
		l := NewLayout(432, tc.height, 36, 32, 8, 8, 19)
		gap := l.Height - l.Footer - l.RowTop(l.Rows)
		if l.GridTop != 38 || l.Rows != tc.rows || gap != tc.bottom {
			t.Errorf("height %v: first row at %v, %d rows, bottom gap %v; want 38, %d, %v", tc.height, l.GridTop, l.Rows, gap, tc.rows, tc.bottom)
		}
	}
	single := NewLayout(432, 700, 0, 32, 8, 8, 19)
	if single.GridTop != 8 {
		t.Errorf("headerless pane first row at %v, want 8 to match side inset", single.GridTop)
	}
}

func TestFixedPageOrigin(t *testing.T) {
	term, view := regressionPane(t)
	top := term.layout.Header + topInset
	checkTop := func() {
		t.Helper()
		if got := term.viewLayout(term.visible.scroll).GridTop; got != top {
			t.Fatalf("first row at %v, want %v", got, top)
		}
	}
	checkTop()
	for i := range 85 {
		term.Feed(fmt.Appendf(nil, "saved-%d\r\n", i))
	}
	term.Feed([]byte("\x1b[H\x1b[2JPROMPT>"))
	view.Frame()
	checkTop()
	if term.cursorRect().Y != top {
		t.Fatal("caret missed first row after clear")
	}
	term.Feed([]byte("\r\nSECOND"))
	view.Frame()
	line2 := top + term.layout.LineHeight + 1
	left := term.layout.Side
	view.Press(left+1, line2)
	view.Move(left+4.8*term.layout.CellWidth, line2)
	view.Release(left+4.8*term.layout.CellWidth, line2)
	view.Command("copy")
	if got := view.Clipboard(); got != "SECON" {
		t.Fatalf("top-aligned selection: %q", got)
	}
	term.Feed(fmt.Appendf(nil, "\x1b[%d;1Hpenultimate", term.layout.Rows-1))
	view.Frame()
	checkTop()
	term.Feed([]byte("\r\n"))
	view.Frame()
	checkTop()
	for range 5 {
		view.Advance(slideDuration / 5)
		view.Frame()
		checkTop()
	}
	gap := term.layout.Height - term.layout.Footer - term.cursorRect().Y - term.layout.LineHeight
	if gap != 7 {
		t.Fatalf("filled input row clears footer by %v pt, want 7", gap)
	}
	term.Feed(fmt.Appendf(nil, "\x1b[H\x1b[2Jwhole screen\x1b[%d;1Hlast\x1b[H", term.layout.Rows))
	view.Frame()
	checkTop()
}

func TestHistoryWhilePageFills(t *testing.T) {
	term, view := regressionPane(t)
	for i := range 85 {
		term.Feed(fmt.Appendf(nil, "old-%d\r\n", i))
	}
	term.Feed([]byte("\x1b[H\x1b[2JP"))
	view.Frame()
	var marker rowID
	for _, r := range term.visible.rows {
		if r.y == 2 {
			marker = r.id
		}
	}
	markerY := func() float32 {
		for _, r := range term.visible.rows {
			if r.id == marker {
				return term.viewLayout(term.visible.scroll).RowTop(r.y)
			}
		}
		t.Fatal("lost anchor")
		return 0
	}
	before := markerY()
	view.Scroll(120, 180, 0, -2)
	view.Frame()
	if term.follow || math.Abs(float64(markerY()-before-2)) > .01 {
		t.Fatal("first sub-row gesture jumped")
	}
	before = markerY()
	term.Feed(fmt.Appendf(nil, "\x1b[%d;1Hlast", term.layout.Rows))
	view.Frame()
	view.Advance(2 * slideDuration)
	if term.follow || math.Abs(float64(markerY()-before)) > .01 {
		t.Fatal("background output shifted the reading position")
	}
	view.Scroll(120, 180, 0, 80)
	view.Frame()
	view.Advance(2 * slideDuration)
	view.Frame()
	if !term.follow || term.cursorRect().Y+term.layout.LineHeight != term.layout.RowTop(term.layout.Rows) {
		t.Fatal("returning from history missed the last grid row")
	}
}

func TestFirstOverflowUsesSpareHeight(t *testing.T) {
	for _, height := range []int{715, 716, 723} {
		t.Run(fmt.Sprint(height), func(t *testing.T) {
			term, view := regressionPane(t)
			view.SetSize(432, height)
			view.Frame()
			// Retained pre-clear rows must not count as overflow of the new page.
			term.Feed([]byte(strings.Repeat("old\r\n", 85) + "\x1b[H\x1b[2Jmarker"))
			l := term.layout
			for i := 1; i < l.Rows; i++ {
				term.Feed([]byte("\r\ntext"))
			}
			view.Frame()
			view.Advance(time.Second)
			view.Frame()
			f := term.visible
			var id rowID
			for _, r := range f.rows {
				if r.y == 0 {
					id = r.id
				}
			}
			markerY := func() float32 {
				for _, r := range term.visible.rows {
					if r.id == id {
						return term.viewLayout(term.visible.scroll).RowTop(r.y)
					}
				}
				t.Fatal("lost first physical row")
				return 0
			}
			top := l.Header + topInset
			if y := markerY(); y != top {
				t.Fatalf("filling page moved marker to %v, want %v", y, top)
			}
			spare := l.Height - l.Footer - l.RowTop(l.Rows)
			for scroll := 1; scroll <= 2; scroll++ {
				before := markerY()
				term.Feed([]byte("\r\nnext"))
				view.Frame()
				if math.Abs(float64(markerY()-before)) > .01 {
					t.Fatal("new output jumped on its first frame")
				}
				prev := markerY()
				for range 5 {
					view.Advance(slideDuration / 5)
					view.Frame()
					y := markerY()
					if y >= prev {
						t.Fatalf("marker stopped or reversed: %v -> %v", prev, y)
					}
					prev = y
				}
				want := top - float32(scroll)*l.LineHeight + spare
				if math.Abs(float64(prev-want)) > .01 || math.Abs(float64(term.cursorRect().Y+l.LineHeight-(l.Height-l.Footer))) > .01 {
					t.Fatalf("overflow %d: marker %v, want %v; cursor bottom %v", scroll, prev, want, term.cursorRect().Y+l.LineHeight)
				}
			}
			term.Feed([]byte("\x1b[H\x1b[2Jagain"))
			view.Frame()
			if term.cursorRect().Y != top || term.pageClip().top != top {
				t.Fatal("clear did not restore a clean top-aligned page")
			}
		})
	}
}

func TestGrowAfterClearOnlyPullsPostClearRows(t *testing.T) {
	for _, tc := range []struct{ lines, wantCursorRow int }{{38, 34}, {39, 40}, {85, 40}} {
		t.Run(fmt.Sprint(tc.lines), func(t *testing.T) {
			term, view := regressionPane(t)
			term.Feed([]byte(strings.Repeat("before clear\r\n", 90) + "\x1b[H\x1b[2J"))
			term.Feed([]byte(strings.Repeat("after clear\r\n", tc.lines) + "PROMPT>"))
			view.Frame()
			view.SetSize(432, 837)
			view.Frame()
			f := term.visible
			if got := int(f.cursor.Y) + 1; got != tc.wantCursorRow {
				t.Fatalf("cursor in row %d after growing to 40 rows, want %d", got, tc.wantCursorRow)
			}
			if f.scroll.Total-f.scroll.Len < uint64(f.pageStart.Y) {
				t.Fatal("resize pulled pre-clear history into the active screen")
			}
		})
	}
}
