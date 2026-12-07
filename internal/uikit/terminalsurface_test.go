package uikit

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestTerminalPaneCardCompositesChromeBeforeClipping(t *testing.T) {
	const radius = 10
	colors := TerminalColors{Background: color.NRGBA{R: 30, G: 30, B: 46, A: 255}}
	background := Color(colors.Background)
	render := func(withChrome, translucent bool) *image.RGBA {
		return ui.Render(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(232, 230, 230)).Children(func() {
				ui.Box(c).Absolute().Top(8).Left(8).Size(64, 48).Children(func() {
					if !withChrome {
						ui.Box(c).Fill().Radius(radius).Background(background)
						return
					}
					card := TerminalPaneCard(c, radius, colors, true)
					card.Children(func() {
						ScrollFade(c, EdgeBottom, ScrollFadeProps{
							Height: 24, Background: background, Translucent: translucent,
						})
					})
				})
			})
		}, 80, 64, 2)
	}
	corner := image.Rect(12, 80, 50, 116)
	reference := render(false, false)
	for _, translucent := range []bool{false, true} {
		got := render(true, translucent)
		for y := corner.Min.Y; y < corner.Max.Y; y++ {
			for x := corner.Min.X; x < corner.Max.X; x++ {
				if got.RGBAAt(x, y) != reference.RGBAAt(x, y) {
					t.Fatalf("translucent=%t, corner pixel (%d, %d) = %v, single rounded fill = %v",
						translucent, x, y, got.RGBAAt(x, y), reference.RGBAAt(x, y))
				}
			}
		}
	}
}

func TestTerminalPaneFocusKeepsSplitGapClear(t *testing.T) {
	const scale = 2
	const left, top, width, height, gap = 4, 4, 32, 40, 8
	surface := theme.Dark()
	colors := TerminalColors{Background: color.NRGBA{R: 30, G: 30, B: 46, A: 255}}
	window := color.NRGBA{R: 232, G: 230, B: 230, A: 255}
	ring := color.RGBA(surface.Shadow.FocusRing[0].Color)
	gapStart, gapEnd := (left+width)*scale, (left+width+gap)*scale
	y := (top + height/2) * scale
	for active := range 2 {
		got := ui.Render(func(c *ui.Context) {
			ui.Box(c).Fill().Background(Color(window)).Children(func() {
				for index := range 2 {
					props := PaneProps{Surface: surface, Multiple: true, Focused: index == active}
					pane := Pane(c, props).Absolute().Top(top).Left(float32(left+index*(width+gap))).Size(width, height)
					pane.Children(func() {
						card := TerminalPaneCard(c, surface.Radius.Pane, colors, true)
						StylePaneFocus(pane, card, props)
					})
				}
			})
		}, 80, 48, scale)
		for x := gapStart; x < gapEnd; x++ {
			if pixel := got.RGBAAt(x, y); pixel != color.RGBA(window) {
				t.Fatalf("focused pane %d paints into the divider gap at x=%d: %v", active, x, pixel)
			}
		}
		edge := [2]int{gapStart - 1, gapEnd}[active]
		if pixel := got.RGBAAt(edge, y); pixel != ring {
			t.Errorf("focused pane %d inner edge = %v, want %v", active, pixel, ring)
		}
	}
}

func TestTerminalChromeAdaptsToActualBackground(t *testing.T) {
	light, dark := theme.Light(), theme.Dark()
	for _, hex := range []string{"#fbfbfc", "#1e1e2e", "#666666", "#6d6d6d", "#7a7a7a"} {
		t.Run(hex, func(t *testing.T) {
			background := theme.Hex(hex)
			surface := TerminalChrome(background, light, dark)

			for _, role := range []struct {
				name            string
				ink, background color.NRGBA
				minimum         float64
			}{
				{"title", surface.Color.Text.Primary, background, 4.5},
				{"inactive title", surface.Color.Text.Muted, background, 4.5},
				{"login", surface.Color.Text.Disabled, background, 4.5},
				{"shortcut", surface.Color.Pane.KbdText, theme.Composite(surface.Color.Fill.Quiet, background), 4.5},
				{"status bar", surface.Color.Text.Secondary, background, 4.5},
				{"latency warning", surface.Color.Warning.Text, background, 4.5},
				{"new output", surface.Color.Text.Accent, theme.Composite(surface.Color.Accent.Tint10, background), 4.5},
				{"new output dot", surface.Color.Accent.Indicator, theme.Composite(surface.Color.Accent.Tint10, background), 3},
				{"bell", surface.Color.Pane.BellText, theme.Composite(surface.Color.Warning.Tint14, background), 3},
				{"focus outline", surface.Shadow.FocusRing[0].Color, background, 3},
				{"scrollbar", surface.Color.Status.Scrollbar, background, 3},
			} {
				if got := theme.Contrast(role.ink, role.background); got < role.minimum {
					t.Errorf("%s contrast = %.2f, want at least %.1f", role.name, got, role.minimum)
				}
			}
		})
	}
}

func TestScrollFadeBlursContentPassingUnderBars(t *testing.T) {
	const width, height, bar = 96, 100, 20
	first, last := ui.RGB(255, 0, 0), ui.RGB(0, 255, 0)
	translucent := true
	pane := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			ui.Box(c).Absolute().Left(0).Right(0).Top(0).Height(bar).Background(first)
			ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(bar).Background(last)
			props := ScrollFadeProps{Height: bar, Translucent: translucent, Background: ui.RGB(0, 0, 0)}
			ScrollFade(c.Key("top"), EdgeTop, props)
			ScrollFade(c.Key("bottom"), EdgeBottom, props)
		})
	}, width, height)
	check := func() {
		t.Helper()
		frame := pane.Image()
		for _, edge := range []struct {
			barY, bodyY int
			want        ui.Color
		}{{bar - 3, bar + 10, first}, {height - bar + 3, height - bar - 10, last}} {
			tint := frame.RGBAAt(width/2, edge.barY)
			if edge.want.R > 0 && int(tint.R)-int(tint.G) < 20 || edge.want.G > 0 && int(tint.G)-int(tint.R) < 20 {
				t.Fatalf("bar at y=%d has tint %v, expected the underlying color %v", edge.barY, tint, edge.want)
			}
			body := frame.RGBAAt(width/2, edge.bodyY)
			if body.R != 0 || body.G != 0 {
				t.Fatalf("body at y=%d changed to %v, want black", edge.bodyY, body)
			}
		}
	}
	check()
	first, last = last, first
	pane.Frame()
	check()
	translucent = false
	pane.Frame()
	for _, y := range []int{bar - 3, height - bar + 3} {
		if pixel := pane.Image().RGBAAt(width/2, y); pixel.R != 0 || pixel.G != 0 {
			t.Fatalf("opaque bar sampled the content at y=%d: %v", y, pixel)
		}
	}
}

func TestTerminalGlassKeepsTextReadableOverOutput(t *testing.T) {
	const width, height, scale = 96, 112, 2
	light, dark := theme.Light(), theme.Dark()
	for _, tc := range []struct{ name, background, output string }{
		{"light over black", "#fbfbfc", "#000000"},
		{"dark over white", "#1e1e2e", "#ffffff"},
		{"imported gray above the crossover", "#7a7a7a", "#000000"},
		{"imported gray below the crossover", "#757575", "#ffffff"},
		{"saturated import near the crossover", "#fa1c9d", "#000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bg, output := theme.Hex(tc.background), theme.Hex(tc.output)
			surface := TerminalChrome(bg, light, dark)
			header, footer := int(surface.Size.PaneHeader), int(surface.Size.PaneStatusBar)
			for _, inactive := range []float64{0, .5, 1} {
				paneBackground := theme.Mix(bg, theme.Hex("#000000"), float64(surface.Opacity.InactivePaneTint)*inactive)
				for _, translucent := range []bool{true, false} {
					frame := ui.Render(func(c *ui.Context) {
						// Reverse video passing beneath the bars stresses the same pane
						// background at each stage of the focus fade.
						c.Root().Background(Color(output))
						props := ScrollFadeProps{
							Height:          float32(header),
							Background:      Color(paneBackground),
							Translucent:     translucent,
							TextBandOpacity: surface.Glass.Fade.TextBandOpacity,
						}
						ScrollFade(c.Key("header"), EdgeTop, props)
						props.Height = float32(footer)
						ScrollFade(c.Key("footer"), EdgeBottom, props)
					}, width, height, scale)
					for _, band := range []struct {
						name           string
						centerY, edgeY int
						ink            color.NRGBA
					}{
						{"header", header / 2, header - 2, surface.Color.Text.Disabled},
						{"footer", height - footer/2, height - footer + 2, surface.Color.Text.Secondary},
					} {
						sample := func(y int) color.NRGBA {
							return color.NRGBA(frame.RGBAAt(width*scale/2, y*scale))
						}
						center := sample(band.centerY)
						if ratio := theme.Contrast(band.ink, center); ratio < 4.5 {
							t.Errorf("%s text band, inactive=%g translucent=%t: %v on %v gives %.2f",
								band.name, inactive, translucent, band.ink, center, ratio)
						}
						if translucent {
							if theme.Contrast(output, sample(band.edgeY)) >= theme.Contrast(output, center) {
								t.Errorf("%s does not reveal more output at the inner edge", band.name)
							}
						} else if center != paneBackground || sample(band.edgeY) != paneBackground {
							t.Errorf("%s allowed color bleed with translucency disabled", band.name)
						}
					}
				}
			}
		})
	}
}
