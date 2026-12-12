package uikit

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestSecondaryButtonFilledStates(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(base.Name, func(t *testing.T) {
			theme.Set(base)
			s := base.Color.Surface
			if s.Control == s.SettingsGroup || s.Control == s.ControlStrong || s.ControlStrong == s.ControlPressed {
				t.Fatal("button must stand out from its group and change on hover and press")
			}
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				c.Root().Background(Color(theme.Current().Color.Surface.SettingsGroup))
				Button(c, "Cancel", ButtonProps{}).Absolute().Left(12).Top(12).Width(96)
			}, 120, 52)
			tt.SetScale(2)
			check := func(edge, fill color.NRGBA) {
				t.Helper()
				tt.Advance(2 * base.Motion.Duration.Focus)
				frame := tt.Image()
				if got := color.NRGBA(frame.RGBAAt(120, 25)); got != edge {
					t.Errorf("button edge %v, want %v", got, edge)
				}
				if got := color.NRGBA(frame.RGBAAt(120, 32)); got != fill {
					t.Errorf("button fill %v, want %v", got, fill)
				}
			}
			tt.Move(0, 0)
			check(s.Control, s.Control)
			tt.Move(60, 26)
			check(s.ControlStrong, s.ControlStrong)
			tt.Press(60, 26)
			check(s.ControlPressed, s.ControlPressed)
			tt.Release(60, 26)
			tt.Move(0, 0)
			high := theme.WithSurfacePreferences(base, true, false)
			theme.Set(high)
			tt.SetPreferences(ui.Preferences{HighContrast: true})
			check(high.Color.Border.Outline, s.Control)
		})
	}
}

func TestSolidButtonForegroundMatchesFilledBackground(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	const (
		scale    = 3
		left     = 12
		top      = 12
		width    = 148
		shortcut = "H"
	)
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		for _, choice := range []struct {
			name     string
			preset   theme.AccentPreset
			custom   color.NRGBA
			variant  ButtonVariant
			lightInk bool
		}{
			{name: "default blue", preset: theme.AccentBlue, variant: ButtonPrimary, lightInk: true},
			{name: "purple", preset: theme.AccentPurple, variant: ButtonPrimary, lightInk: true},
			{name: "pink", preset: theme.AccentPink, variant: ButtonPrimary, lightInk: true},
			{name: "red accent", preset: theme.AccentRed, variant: ButtonPrimary, lightInk: true},
			{name: "orange", preset: theme.AccentOrange, variant: ButtonPrimary, lightInk: true},
			{name: "yellow", preset: theme.AccentYellow, variant: ButtonPrimary},
			{name: "green", preset: theme.AccentGreen, variant: ButtonPrimary, lightInk: true},
			{name: "graphite", preset: theme.AccentGraphite, variant: ButtonPrimary, lightInk: true},
			{name: "custom deep blue", custom: theme.Hex("#005bbb"), variant: ButtonPrimary, lightInk: true},
			{name: "clear records", preset: theme.AccentYellow, variant: ButtonDanger, lightInk: true},
		} {
			t.Run(base.Name+"/"+choice.name, func(t *testing.T) {
				surface := theme.WithAccentPreset(base, choice.preset)
				if choice.custom.A > 0 {
					surface = theme.WithAccent(base, choice.custom)
				}
				theme.Set(surface)
				label := "Save"
				if choice.variant == ButtonDanger {
					label = "Delete"
				}
				tt := ui.NewTester(func(c *ui.Context) {
					Install(c)
					c.Root().Background(Color(surface.Color.Surface.Card))
					Button(c, label, ButtonProps{Variant: choice.variant, Kbd: shortcut}).
						Absolute().Left(left).Top(top).Width(width)
				}, 180, 62)
				tt.SetScale(scale)

				x, y := float32(left+width/2), float32(top)+surface.Size.Control/2
				middle := int(y * scale)
				var previousFill color.NRGBA
				for _, state := range []struct {
					name  string
					input func()
				}{
					{"rest", func() { tt.Move(0, 0) }},
					{"hover", func() { tt.Move(x, y) }},
					{"press", func() { tt.Press(x, y) }},
				} {
					state.input()
					tt.Advance(2 * surface.Motion.Duration.Focus)
					key, ok := tt.Find(shortcut)
					if !ok {
						t.Fatal("shortcut not drawn")
					}
					frame := tt.Image()
					buttonFill := color.NRGBA(frame.RGBAAt((left+width-4)*scale, middle))
					if buttonFill == previousFill {
						t.Errorf("%s: button fill did not change", state.name)
					}
					previousFill = buttonFill
					keyFill := color.NRGBA(frame.RGBAAt(int((key.X+2)*scale), middle))
					// Stay inside the flat parts of each fill when sampling the glyphs.
					for _, sample := range []struct {
						name string
						rect image.Rectangle
						fill color.NRGBA
					}{
						{"label", image.Rect((left+4)*scale, middle-5*scale, int(key.X*scale), middle+5*scale), buttonFill},
						{"shortcut", image.Rect(int((key.X+3)*scale), middle-4*scale, int((key.X+key.W-3)*scale), middle+4*scale), keyFill},
					} {
						ink, contrast := strongestButtonInk(frame, sample.rect, sample.fill)
						if lightInk := min(ink.R, ink.G, ink.B) >= 240; lightInk != choice.lightInk || contrast < 2.5 {
							t.Errorf("%s %s: ink %v on %v gives %.2f:1, want light ink %t and at least 2.5:1",
								state.name, sample.name, ink, sample.fill, contrast, choice.lightInk)
						}
					}
				}
			})
		}
	}
}

func TestPrimaryButtonKeepsReadableTextWhenAccentChanges(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	base := theme.Light()
	blue := theme.WithAccent(base, theme.Hex("#005bbb"))
	yellow := theme.WithAccentPreset(base, theme.AccentYellow)
	theme.Set(blue)

	const scale = 3
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Button(c, "Save", ButtonProps{Variant: ButtonPrimary}).Absolute().Left(12).Top(12).Width(100)
	}, 140, 62)
	tt.SetScale(scale)
	tt.Move(40, 26)
	tt.Advance(2 * blue.Motion.Duration.Focus)

	for _, next := range []*theme.Theme{yellow, blue} {
		theme.Set(next)
		tt.Frame()
		for _, moment := range []string{"first frame", "mid-transition"} {
			frame := tt.Image()
			fill := color.NRGBA(frame.RGBAAt(104*scale, 26*scale))
			rect := image.Rect(17*scale, 20*scale, 68*scale, 32*scale)
			if ink, contrast := strongestButtonInk(frame, rect, fill); contrast < 4.5 {
				t.Errorf("%s after selecting %v: ink %v on %v gives %.2f:1", moment, next.Color.Accent.Default, ink, fill, contrast)
			}
			tt.Advance(next.Motion.Duration.Focus / 2)
		}
	}
}

func TestDangerButtonKeepsWhiteTextWhenAppearanceChanges(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })

	light, dark := theme.Light(), theme.Dark()
	theme.Set(light)
	const scale = 3
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Button(c, "Delete", ButtonProps{Variant: ButtonDanger, Kbd: "H"}).
			Absolute().Left(12).Top(12).Width(152)
	}, 180, 62)
	tt.SetScale(scale)
	tt.Press(42, 26)
	tt.Advance(2 * light.Motion.Duration.Focus)

	for _, next := range []*theme.Theme{dark, light} {
		t.Run(next.Name, func(t *testing.T) {
			theme.Set(next)
			tt.Frame()
			key, ok := tt.Find("H")
			if !ok {
				t.Fatal("shortcut not drawn")
			}
			frame := tt.Image()
			fill := color.NRGBA(frame.RGBAAt(156*scale, 26*scale))
			if want := next.Color.Danger.Pressed; fill != want {
				t.Errorf("first frame uses %v for the pressed button, want %v", fill, want)
			}
			keyFill := color.NRGBA(frame.RGBAAt(int((key.X+2)*scale), 26*scale))
			for _, sample := range []struct {
				name string
				rect image.Rectangle
				fill color.NRGBA
			}{
				{"label", image.Rect(16*scale, 19*scale, int(key.X*scale), 32*scale), fill},
				{"shortcut", image.Rect(int((key.X+3)*scale), 22*scale, int((key.X+key.W-3)*scale), 30*scale), keyFill},
			} {
				ink, ratio := strongestButtonInk(frame, sample.rect, sample.fill)
				if min(ink.R, ink.G, ink.B) < 240 || ratio < 4.5 {
					t.Errorf("%s first frame: ink %v on %v gives %.2f:1, want white ink and at least 4.5:1",
						sample.name, ink, sample.fill, ratio)
				}
			}
		})
	}
}

func TestSolidButtonFocusRingShowsOnNeutralAndSelectedSurfaces(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })

	const scale = 3
	for _, specimen := range []struct {
		surface  *theme.Theme
		material color.NRGBA
	}{
		{theme.Light(), theme.Hex("#e7e5e6")},
		{theme.Dark(), theme.Hex("#424142")},
	} {
		palette := theme.WithAccentPreset(specimen.surface, theme.AccentYellow)
		theme.Set(palette)
		for _, backdrop := range []struct {
			name string
			fill color.NRGBA
		}{
			{name: "window material", fill: specimen.material},
			{name: "selected surface", fill: palette.Color.State.SelectedAccent},
		} {
			t.Run(palette.Name+"/"+backdrop.name, func(t *testing.T) {
				tt := ui.NewTester(func(c *ui.Context) {
					Install(c)
					c.Root().Background(Color(backdrop.fill))
					Button(c, "Delete", ButtonProps{Variant: ButtonDanger}).
						Absolute().Left(24).Top(18).Width(92)
				}, 140, 64)
				tt.SetScale(scale)
				tt.Key(0, ui.KeyTab)
				img := tt.Image()
				rim, ratio := strongestButtonInk(img, image.Rect(50*scale, 14*scale, 90*scale, 18*scale), backdrop.fill)
				if ratio < 2.8 {
					t.Errorf("keyboard focus: %v on %v gives %.2f:1, want at least 2.8:1", rim, backdrop.fill, ratio)
				}
			})
		}
	}
}

func strongestButtonInk(frame *image.RGBA, rect image.Rectangle, fill color.NRGBA) (color.NRGBA, float64) {
	ink, strongest := fill, 1.0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			sample := color.NRGBA(frame.RGBAAt(x, y))
			if ratio := theme.Contrast(sample, fill); ratio > strongest {
				ink, strongest = sample, ratio
			}
		}
	}
	return ink, strongest
}

func TestActiveWindowToggleUsesAccentFeedback(t *testing.T) {
	dark := theme.Dark()
	for _, surface := range []*theme.Theme{theme.Light(), theme.WithAccentPreset(dark, theme.AccentPurple)} {
		t.Run(surface.Name, func(t *testing.T) {
			const inset = 16
			size := surface.Size.ControlMd
			center := inset + size/2
			var on bool
			tt := ui.NewTester(func(c *ui.Context) {
				c.Root().Background(Color(surface.Color.Bg.Window))
				IconButton(c, IconActivity, IconButtonProps{Variant: IconOnWindow, On: &on, Surface: surface}).
					Absolute().Left(inset).Top(inset)
			}, 80, 64)
			check := func(state string, tint color.NRGBA) {
				t.Helper()
				tt.Advance(surface.Motion.Duration.Focus)
				reference := ui.Render(func(c *ui.Context) {
					c.Root().Background(Color(surface.Color.Bg.Window))
					ui.Box(c).Absolute().Left(inset).Top(inset).Size(size, size).
						Radius(surface.Radius.ControlSm).Background(Color(tint))
				}, 80, 64, 1)
				x, y := int(center), inset+3
				if got, want := tt.Image().RGBAAt(x, y), reference.RGBAAt(x, y); got != want {
					t.Errorf("%s background = %v, want %v", state, got, want)
				}
			}

			tt.ClickAt(center, center)
			if !on {
				t.Fatal("button did not toggle on")
			}
			tt.Move(0, 0)
			check("active", surface.Color.Accent.Tint10)
			tt.Move(center, center)
			check("active and hovered", surface.Color.Accent.Tint28)
			tt.Press(center, center)
			check("active and pressed", surface.Color.Accent.Tint35)
		})
	}
}
