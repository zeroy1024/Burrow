package uikit

import (
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestSparklineKeepsDataStrokeAndDotVisible(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		for _, choice := range []struct {
			name   string
			preset theme.AccentPreset
			accent color.NRGBA
		}{
			{name: "yellow", preset: theme.AccentYellow},
			{name: "orange", preset: theme.AccentOrange},
			{name: "green", preset: theme.AccentGreen},
			{name: "custom low-alpha blue", accent: theme.Hex("#007aff2e")},
		} {
			t.Run(base.Name+"/"+choice.name, func(t *testing.T) {
				surface := theme.WithAccentPreset(base, choice.preset)
				if choice.accent.A > 0 {
					surface = theme.WithAccent(base, choice.accent)
				}
				theme.Set(surface)
				pixels := ui.Render(func(c *ui.Context) {
					Install(c)
					c.Root().Background(Color(surface.Color.Surface.Card))
					value := .5
					Sparkline(c, []SparklinePoint{
						{At: c.Now().Add(-time.Second), Value: &value},
						{At: c.Now(), Value: &value},
					}, SparklineProps{Height: 40, Window: time.Second, Grid: true}).Width(100)
				}, 100, 42, 2)
				for _, mark := range []struct {
					name string
					x, y int
					bx   int
					by   int
				}{
					{name: "stroke on chart", x: 80, y: 41, bx: 80, by: 34},
					{name: "stroke against area fill", x: 80, y: 41, bx: 80, by: 45},
					{name: "end dot against halo", x: 195, y: 41, bx: 195, by: 48},
				} {
					ink := color.NRGBA(pixels.RGBAAt(mark.x, mark.y))
					backdrop := color.NRGBA(pixels.RGBAAt(mark.bx, mark.by))
					if contrast := theme.Contrast(ink, backdrop); contrast < 3 {
						t.Errorf("%s: %v on %v has %.2f:1 contrast, want at least 3:1", mark.name, ink, backdrop, contrast)
					}
					orange := theme.RadixDark.Orange[7]
					if !surface.IsDark && choice.preset == theme.AccentOrange &&
						int(ink.R)-int(ink.B) < int(orange.R)-int(orange.B) {
						t.Errorf("%s: light orange graph lost its color: %v", mark.name, ink)
					}
				}
			})
		}
	}
}
