package uikit

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

func TestListRowMetadataStaysReadableThroughSelection(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		for _, preset := range []theme.AccentPreset{theme.AccentBlue, theme.AccentYellow, theme.AccentPurple} {
			t.Run(base.Name+"/"+string(preset), func(t *testing.T) {
				th := theme.WithAccentPreset(base, preset)
				theme.Set(th)
				selected := false
				const scale = 3
				tester := ui.NewTester(func(c *ui.Context) {
					Install(c)
					c.Root().Background(Color(th.C.Card.Bg))
					row, text := ListRowWithText(c, ListRowProps{
						Table: true, Selected: selected, Focused: true,
					})
					row.Height(36).AlignItems(ui.Center).OnClick(func() { selected = !selected }).Children(func() {
						text(c, "KEY-ID-88", TextProps{Style: TextMono, Tone: ToneTertiary})
					})
				}, 176, 40)
				tester.SetScale(scale)
				for _, step := range []struct {
					name    string
					change  func()
					isClear bool
				}{
					{name: "unselected", change: func() { tester.Move(0, 39) }, isClear: true},
					{name: "selecting", change: func() {
						tester.ClickAt(140, 18)
						tester.Advance(th.C.FilePaneFocus.Transition / 2)
					}},
					{name: "selected", change: func() { tester.Advance(th.C.FilePaneFocus.Transition) }},
					{name: "leaving", change: func() {
						tester.ClickAt(140, 18)
						tester.Advance(th.C.FilePaneFocus.Transition / 2)
					}},
				} {
					step.change()
					img := tester.Image()
					background := color.NRGBA(img.RGBAAt(125*scale, 18*scale))
					best := 0.0
					var ink color.NRGBA
					for y := range 30 * scale {
						for x := range 110 * scale {
							pixel := color.NRGBA(img.RGBAAt(x+7*scale, y+3*scale))
							if ratio := theme.Contrast(pixel, background); ratio > best {
								best, ink = ratio, pixel
							}
						}
					}
					if best < 4.5 {
						t.Errorf("%s: %v on %v has %.2f:1 contrast, want at least 4.5:1", step.name, ink, background, best)
					}
					if step.isClear && ink != th.Color.Text.Tertiary {
						t.Errorf("%s: unselected metadata has %v, want existing ink %v", step.name, ink, th.Color.Text.Tertiary)
					}
				}
			})
		}
	}
}

func TestListRowOnGlassScopesTranslucentStyling(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, th := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			theme.Set(th)
			render := func(onGlass bool) color.NRGBA {
				img := ui.Render(func(c *ui.Context) {
					Install(c)
					SetBackdropTranslucent(c, true)
					c.Root().Background(Color(th.Color.Glass.SidebarBackdrop))
					row := ListRow(c, ListRowProps{
						OnGlass: onGlass, Selected: true, Focused: true,
					})
					row.Height(36)
				}, 120, 40, 1)
				return color.NRGBA(img.RGBAAt(60, 18))
			}
			glassFill := render(true)
			opaqueFill := render(false)
			wantGlass := theme.Composite(th.C.ListRow.BgSelectedOnGlass, th.Color.Glass.SidebarBackdrop)
			wantOpaque := theme.Composite(th.C.FilePaneFocus.SelBgActive, th.Color.Glass.SidebarBackdrop)
			if glassFill != wantGlass {
				t.Errorf("onGlass selected fill = %v, want %v", glassFill, wantGlass)
			}
			if opaqueFill != wantOpaque {
				t.Errorf("non-glass selected fill inside translucent window = %v, want %v", opaqueFill, wantOpaque)
			}
		})
	}
}
