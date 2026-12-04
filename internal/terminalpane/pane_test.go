package terminalpane

import (
	"fmt"
	"io"
	"strings"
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
