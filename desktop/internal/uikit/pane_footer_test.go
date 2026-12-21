package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFilePaneFooterExpandsWhenTextGrowsOrSpaceReturns(t *testing.T) {
	width := float32(360)
	source := "本机"
	item := "0 项"
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Box(c).Absolute().Left(0).Top(0).Size(width, 40).Children(func() {
			footer := FilePaneFooter(c, FooterProps{
				Leading:    IconLaptop,
				Source:     source,
				Items:      []string{item},
				NoDividers: true,
			})
			footer.Children(func() { ui.Spacer(c) })
		})
	}, 400, 60)

	tt.Frame()
	if !tt.HasText("0 项") {
		t.Fatal("initial footer text not rendered")
	}

	// Growing from a shorter count to a longer label must not get trapped at
	// the earlier shrink-to-fit width.
	item = "52 项"
	tt.Frame()
	tt.Frame()
	if !tt.HasText("52 项") {
		t.Fatal("footer truncated '52 项' even with plenty of horizontal space")
	}

	// Shrinking to a tight width and expanding back must restore full text.
	item = "52 项 · 已选 2 项 (1.2 MB)"
	width = 72
	tt.Frame()
	tt.Frame()
	width = 360
	tt.Frame()
	tt.Frame()
	if !tt.HasText(item) {
		t.Fatalf("footer stayed truncated after space returned; want %q", item)
	}

	// Remote compact footer (no source, count only) must also show full text.
	source = ""
	item = "18 项"
	width = 360
	tt.Frame()
	tt.Frame()
	if !tt.HasText("18 项") {
		t.Fatal("remote footer truncated '18 项' even with empty space")
	}
}
