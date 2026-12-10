package uikit

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestUnfocusedFilePaneKeepsHighContrastOutlineInsideClippedEdge(t *testing.T) {
	const width, height, gap = 240, 100, 8
	const paneWidth = (width - gap) / 2
	for _, palette := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(palette.Name, func(t *testing.T) {
			surface := theme.WithSurfacePreferences(palette, true, false)
			focused := 0
			tt := ui.NewTester(func(c *ui.Context) {
				FilePanels(c).Size(width, height).Children(func() {
					for i := range 2 {
						Pane(c, PaneProps{Key: i, Kind: PaneFile, Focused: focused == i, Surface: surface}).
							Absolute().Left(float32(i*(paneWidth+gap))).Top(0).Size(paneWidth, height).
							OnClick(func() { focused = i })
					}
				})
			}, width, height)
			tt.SetPreferences(ui.Preferences{HighContrast: true})
			tt.Frame()

			assertEdge := func(x int) {
				t.Helper()
				if got, want := tt.Image().RGBAAt(x, height/2), color.RGBA(surface.Color.Border.Raised); got != want {
					t.Errorf("unfocused file pane edge at x=%d: got %v, want %v", x, got, want)
				}
			}
			assertEdge(width - 1)
			tt.ClickAt(width-paneWidth/2, height/2)
			tt.Advance(2 * surface.Motion.Duration.Focus)
			if focused != 1 {
				t.Fatal("click did not move focus to the right file pane")
			}
			assertEdge(0)
		})
	}
}
