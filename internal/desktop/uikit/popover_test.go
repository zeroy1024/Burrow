package uikit

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestOpaquePopupHighlightAndDivider(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, th := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			theme.Set(th)
			img := ui.Render(func(c *ui.Context) {
				Install(c)
				SetBackdropTranslucent(c, false)
				ui.Column(c).Fill().Background(Color(th.Color.Surface.Raised)).Children(func() {
					styleOptionRow(c, ui.Row(c).Height(36), Option[string]{Label: "A"}, true, false)
					PopupDivider(c)
				})
			}, 120, 60, 1)
			highlight := color.NRGBA(img.RGBAAt(60, 18))
			divider := color.NRGBA(img.RGBAAt(60, 36))
			background := color.NRGBA(img.RGBAAt(60, 48))
			if highlight != th.Color.State.PopupHover || highlight == background {
				t.Errorf("highlight = %v, want %v distinct from %v", highlight, th.Color.State.PopupHover, background)
			}
			if divider != th.Color.Border.PopupDivider || divider == background {
				t.Errorf("divider = %v, want %v distinct from %v", divider, th.Color.Border.PopupDivider, background)
			}
		})
	}
}

func TestPopupGlassBlursAndTintsBackdrop(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	accent := color.NRGBA{R: 0x00, G: 0x90, B: 0xff, A: 0xff}
	for _, th := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			theme.Set(th)
			render := func(backdrop color.NRGBA, translucent bool) color.NRGBA {
				img := ui.Render(func(c *ui.Context) {
					Install(c)
					SetBackdropTranslucent(c, translucent)
					c.Root().Background(Color(backdrop))
					panel := ui.Box(c).Absolute().Left(20).Top(20).Size(120, 80)
					styleSelectPopupSurface(c, panel)
				}, 160, 120, 1)
				return color.NRGBA(img.RGBAAt(80, 60))
			}
			glassPx := render(accent, true)
			opaquePx := render(accent, false)
			if opaquePx != th.Color.Surface.Raised {
				t.Errorf("opaque popup fill = %v, want %v", opaquePx, th.Color.Surface.Raised)
			}
			if glassPx.A != 0xff {
				t.Errorf("frosted popup alpha over content = %d, want 255 (no sharp bleed)", glassPx.A)
			}
			if glassPx.B <= glassPx.R {
				t.Errorf("frosted popup pixel = %v, expected blue backdrop tint", glassPx)
			}
			for _, backdrop := range []string{
				"#000000", "#ffffff", "#808080", "#c0c0c0", "#1e1e2e", "#4b75da",
				"#ff0000", "#00ff00", "#0000ff", "#ff00ff", "#00ffff", "#ffff00",
			} {
				surface := render(theme.Hex(backdrop), true)
				check := func(role string, ink, bg color.NRGBA) {
					t.Helper()
					if ratio := theme.Contrast(ink, bg); ratio < 4.5 {
						t.Errorf("%s contrast over %s = %.3f, want at least 4.5", role, backdrop, ratio)
					}
				}
				check("primary", th.Color.Text.Primary, surface)
				check("secondary", th.Color.Text.Secondary, surface)
				check("muted", th.Color.Text.Muted, surface)
				check("danger", th.Color.Glass.DangerText, surface)
				check("hover", th.Color.Text.Primary, theme.Composite(th.Color.Glass.RowHover, surface))
				check("danger hover", th.Color.Glass.DangerText, theme.Composite(th.Color.Glass.DangerHover, surface))
			}
		})
	}
}

func TestPopupGlassSmoothsSharpEdgeOverTranslucentCard(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)
	// Paint a sharp dark-to-light step on a 76% frosted sidebar card, then
	// place a frosted popup over the seam. Gaussian blur + opaque cover must
	// eliminate any sharp unblurred edge jump right across the seam.
	img := ui.Render(func(c *ui.Context) {
		Install(c)
		SetBackdropTranslucent(c, true)
		c.Root().Background(ui.Transparent)
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(100).FillHeight().Background(ui.RGBA(0, 0, 0, .76))
			ui.Box(c).Width(100).FillHeight().Background(ui.RGBA(255, 255, 255, .76))
		})
		panel := ui.Box(c).Absolute().Left(20).Top(20).Size(160, 80)
		styleSelectPopupSurface(c, panel)
	}, 200, 120, 1)
	leftNear := color.NRGBA(img.RGBAAt(98, 60))
	rightNear := color.NRGBA(img.RGBAAt(102, 60))
	if jump := maxAbsDiff(leftNear, rightNear); jump > 6 {
		t.Errorf("sharp edge leaked across popup seam: left=%v right=%v (jump=%d)", leftNear, rightNear, jump)
	}
	leftFar := color.NRGBA(img.RGBAAt(35, 60))
	rightFar := color.NRGBA(img.RGBAAt(165, 60))
	if rightFar.R <= leftFar.R+12 {
		t.Errorf("expected subtle translucent contrast across dark/light halves: left=%v right=%v", leftFar, rightFar)
	}
}

func maxAbsDiff(a, b color.NRGBA) int {
	diff := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return max(diff(a.R, b.R), diff(a.G, b.G), diff(a.B, b.B), diff(a.A, b.A))
}
