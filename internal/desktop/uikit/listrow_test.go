package uikit

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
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
					c.Root().Background(Color(th.Color.Surface.Card))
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
						tester.Advance(th.Motion.Duration.Focus / 2)
					}},
					{name: "selected", change: func() { tester.Advance(th.Motion.Duration.Focus) }},
					{name: "leaving", change: func() {
						tester.ClickAt(140, 18)
						tester.Advance(th.Motion.Duration.Focus / 2)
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

func TestListRowOnPopupScopesTranslucentStyling(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, th := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			theme.Set(th)
			render := func(onPopup bool) color.NRGBA {
				img := ui.Render(func(c *ui.Context) {
					Install(c)
					SetBackdropTranslucent(c, true)
					c.Root().Background(Color(th.Color.Surface.Card))
					row := ListRow(c, ListRowProps{
						OnPopup: onPopup, Selected: true, Focused: true,
					})
					row.Height(36)
				}, 120, 40, 1)
				return color.NRGBA(img.RGBAAt(60, 18))
			}
			popupFill := render(true)
			cardFill := render(false)
			wantPopup := theme.Composite(th.Color.Accent.Tint16, th.Color.Surface.Card)
			wantCard := theme.Composite(th.Color.State.SelectedAccent, th.Color.Surface.Card)
			if popupFill != wantPopup {
				t.Errorf("onPopup selected fill = %v, want %v", popupFill, wantPopup)
			}
			if cardFill != wantCard {
				t.Errorf("card selected fill inside translucent window = %v, want %v", cardFill, wantCard)
			}
		})
	}
}

func TestListRowOddUsesZebraAcrossBackdropModes(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, th := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			theme.Set(th)
			render := func(translucent bool) color.NRGBA {
				img := ui.Render(func(c *ui.Context) {
					Install(c)
					SetBackdropTranslucent(c, translucent)
					c.Root().Background(Color(th.Color.Surface.Card))
					ListRow(c, ListRowProps{
						Odd: true,
					}).Height(36)
				}, 120, 40, 1)
				return color.NRGBA(img.RGBAAt(60, 18))
			}
			wantZebra := theme.Composite(th.Color.Surface.Zebra, th.Color.Surface.Card)
			hover := th.Color.State.RowHover
			if hover == wantZebra || hover == th.Color.State.RowSelected {
				t.Error("table hover must differ from striped and selected rows")
			}
			for _, translucent := range []bool{true, false} {
				if got := render(translucent); got != wantZebra {
					t.Errorf("odd row (translucent=%t) = %v, want %v", translucent, got, wantZebra)
				}
			}
		})
	}
}
