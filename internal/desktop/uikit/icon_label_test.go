package uikit

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestIconHeaderLayout(t *testing.T) {
	props := ModalProps{Title: "JumpServer", Icon: IconSVG(IconServer)}
	var header ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Padding(16).Children(func() {
			header = ModalHeader(c, props).Bounds()
		})
	}, 300, 320)
	measure := func(subtitle string) float32 {
		props.Subtitle = subtitle
		tt.Frame()
		tt.Frame()
		return header.H
	}
	tile := theme.Current().Size.ModalIconTile
	if h := measure(""); h != tile {
		t.Fatalf("single-line height %v, want %v", h, tile)
	}
	if h := measure("Sign in"); h != tile {
		t.Fatalf("two-line height %v, want %v", h, tile)
	}
	if h := measure(strings.Repeat("Long description ", 6)); h <= tile {
		t.Fatalf("wrapped subtitle did not expand header: %v", h)
	}
}
