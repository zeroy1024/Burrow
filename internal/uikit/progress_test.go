package uikit

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

func TestProgressPaintPreservesFillAndRoundedClip(t *testing.T) {
	const width, height = 80, 14
	style := theme.Current().C.Progress
	track := color.NRGBA{R: 40, G: 50, B: 60, A: 255}
	fill := color.NRGBA{R: 230, G: 150, B: 50, A: 255}
	for _, direction := range []ui.Direction{ui.LeftToRight, ui.RightToLeft} {
		for _, value := range []float32{0, 0.031, 0.425, 1} {
			render := func(view func(*ui.Context)) *image.RGBA {
				return ui.Render(func(c *ui.Context) {
					ui.Box(c).Direction(direction).Absolute().Left(4).Top(4).Size(width, height).Children(func() { view(c) })
				}, width+8, height+8, 2)
			}
			want := render(func(c *ui.Context) {
				ui.Box(c).Height(height).Radius(style.Radius).Background(Color(track)).Clip().FillWidth().Children(func() {
					ui.Box(c).Height(height).WidthPercent(value * 100).Radius(style.Radius).Background(Color(fill))
				})
			})
			got := render(func(c *ui.Context) {
				Progress(c, ProgressProps{Value: value, Track: track, Fill: fill, Height: height})
			})
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("progress at %.3f with direction %v changed the rendered track or fill", value, direction)
			}
		}
	}
}
