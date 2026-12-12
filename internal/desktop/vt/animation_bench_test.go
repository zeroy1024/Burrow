package vt

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

const benchmarkLine = "2026-01-02 15:04:05 INFO worker-04 completed request method=GET path=/assets/index.html status=200 bytes=4018 time=12ms\r\n"

func benchmarkTerminal(b *testing.B, blink, rail bool) (*Terminal, *ui.Tester) {
	b.Helper()
	reader, writer := io.Pipe()
	term, err := New(terminal.Options{
		Conn: testStream{reader, make(chan string, 16)}, Theme: terminal.DarkTheme(),
		Font: terminal.Font{Family: "Menlo, monospace", Size: 13}, NoBlink: !blink,
	}, 140, 40, func() {})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { term.Close(); writer.Close() })
	view := ui.NewTester(func(c *ui.Context) {
		bg, _ := term.PaneBackground(c.Now(), false, false)
		c.Root().Background(bg)
		ui.Row(c).Fill().Children(func() {
			if rail {
				uikit.Install(c)
				uikit.Rail(c).Children(func() {
					uikit.RailButton(c, uikit.RailButtonProps{Key: "files", Label: "Files", Icon: uikit.IconSVG(uikit.IconFolder)})
				})
			}
			ViewOnBackground(c, term, 36, 32, 8, bg, false).Grow(1).FillHeight().AutoFocus()
		})
	}, 1280, 800)
	view.SetScale(2)
	term.Feed([]byte(strings.Repeat(benchmarkLine, 120)))
	view.Frame()
	view.Advance(2 * time.Second)
	return term, view
}

func BenchmarkTerminalCursorBlink(b *testing.B) {
	term, view := benchmarkTerminal(b, true, false)
	if !term.focused || !term.visible.cursor.Blinking || !term.visible.cursor.Visible {
		b.Fatal("cursor is not blinking")
	}
	b.ReportAllocs()
	for b.Loop() {
		view.Advance(600 * time.Millisecond)
	}
}

func BenchmarkTerminalScrollbarFade(b *testing.B) {
	term, view := benchmarkTerminal(b, false, false)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		dy := -4 * term.layout.LineHeight
		if !term.follow {
			dy = -dy
		}
		view.Scroll(400, 300, 0, dy)
		if term.barSeen != view.Now() {
			b.Fatal("scroll did not reveal thumb")
		}
		b.StartTimer()
		view.Advance(scrollbarHold + scrollbarFade + 20*time.Millisecond)
	}
}

func BenchmarkTerminalOutputSlide(b *testing.B) {
	term, view := benchmarkTerminal(b, false, false)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		term.Feed([]byte(benchmarkLine))
		view.Frame()
		if term.lag == 0 {
			b.Fatal("output did not start sliding")
		}
		b.StartTimer()
		view.Advance(slideDuration + 20*time.Millisecond)
	}
}

func BenchmarkTerminalRailHover(b *testing.B) {
	_, view := benchmarkTerminal(b, false, true)
	r, ok := view.Find("Files")
	if !ok {
		b.Fatal("missing rail button")
	}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		view.Move(r.X+r.W/2, r.Y+r.H/2)
		b.StartTimer()
		view.Advance(250 * time.Millisecond)
		b.StopTimer()
		view.Move(400, 300)
		b.StartTimer()
		view.Advance(250 * time.Millisecond)
	}
}
