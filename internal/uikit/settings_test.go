package uikit

import (
	"bytes"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

func TestSchemeCardPalettePreservesStripeGeometry(t *testing.T) {
	colors := [8]color.NRGBA{
		{R: 40, G: 50, B: 60, A: 255}, {R: 230, G: 150, B: 50, A: 255},
		{G: 230, B: 40, A: 255}, {R: 210, A: 255}, {B: 230, A: 255},
		{R: 40, B: 40, A: 255}, {R: 220, G: 220, A: 255}, {G: 220, B: 220, A: 255},
	}
	p := theme.Current().C.SchemeCard
	for _, width := range []int{13, 31, 146, 175} {
		for _, scale := range []float32{1, 1.25, 2} {
			for _, direction := range []ui.Direction{ui.LeftToRight, ui.RightToLeft} {
				render := func(view func(*ui.Context)) []byte {
					return ui.Render(func(c *ui.Context) {
						ui.Column(c).Absolute().Left(4).Top(4).Size(float32(width), 14).Direction(direction).
							Children(func() { view(c) })
					}, width+8, 22, scale).Pix
				}
				want := render(func(c *ui.Context) {
					ui.Row(c).FillWidth().Gap(p.StripeGap).Children(func() {
						for _, ink := range colors {
							ui.Box(c).Grow(1).Height(p.StripeHeight).Radius(p.StripeRadius).Background(Color(ink)).PassThrough()
						}
					})
				})
				got := render(func(c *ui.Context) { schemeCardPalette(c, colors[:]) })
				if !bytes.Equal(got, want) {
					t.Fatalf("palette changed at width %d, scale %.2f, direction %v", width, scale, direction)
				}
			}
		}
	}
}
