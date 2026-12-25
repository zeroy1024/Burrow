package theme

import (
	"image/color"
	"testing"
)

func TestLayoutScaleAndDensity(t *testing.T) {
	for _, th := range []*Theme{Light(), Dark()} {
		if th.Space != (Spacing{2, 4, 8, 12, 16, 20, 24, 32}) {
			t.Errorf("%s spacing changed: %+v", th.Name, th.Space)
		}
		s := th.Size
		if s.CatalogRowHeight != 40 || s.GroupRow != 28 || s.FileRow+th.Space.XS != 32 ||
			s.SegmentedItem+2*th.Space.XXS != s.Control {
			t.Errorf("%s row or control density changed", th.Name)
		}
		if InsetRadius(th.Radius.Popover, th.Space.XS) != th.Radius.Control ||
			InsetRadius(th.Radius.Control, th.Space.XXS) != th.Radius.ControlSm ||
			InsetRadius(th.Radius.Control, th.Space.XS) != th.Radius.Chip ||
			InsetRadius(th.Radius.Chip, th.Space.SM) != 0 {
			t.Errorf("%s nested radii no longer match their insets", th.Name)
		}
	}
}

func TestGlobalRadixRoles(t *testing.T) {
	for _, th := range []*Theme{Light(), Dark()} {
		scale := &RadixLight
		if th.IsDark {
			scale = &RadixDark
		}
		checks := map[string][2]color.NRGBA{
			"body text":    {th.Color.Text.Primary, scale.Gray[11]},
			"brand accent": {th.Color.Accent.Default, scale.Blue[8]},
			"focus ring":   {th.Shadow.FocusRing[0].Color, th.Color.Focus.Ring},
		}
		for name, pair := range checks {
			if pair[0] != pair[1] {
				t.Errorf("%s %s = %v, want %v", th.Name, name, pair[0], pair[1])
			}
		}
		if th.Opacity.WindowTint != .18 || th.Motion.Duration.Focus.Milliseconds() != 160 ||
			th.Motion.Spring.Displace.Stiffness != 420 || th.Motion.Spring.Displace.Damping != 34 {
			t.Fatalf("%s: window tint or motion geometry changed", th.Name)
		}
	}
}

func TestSwap(t *testing.T) {
	var got *Theme
	cancel := OnChange(func(x *Theme) { got = x })
	defer cancel()
	Set(Dark())
	if got == nil || !Current().IsDark || Current().Color.Bg.Window == Light().Color.Bg.Window {
		t.Fatal("dark swap failed")
	}
	Set(Light())
	if Current().IsDark {
		t.Fatal("swap back failed")
	}
}

func TestThemeControlContrast(t *testing.T) {
	for _, base := range []*Theme{Light(), Dark()} {
		t.Run(base.Name, func(t *testing.T) {
			scales := &RadixLight
			if base.IsDark {
				scales = &RadixDark
			}
			presets := []struct {
				preset AccentPreset
				scale  [12]color.NRGBA
			}{
				{AccentBlue, scales.Blue}, {AccentPurple, scales.Violet}, {AccentPink, scales.Pink},
				{AccentRed, scales.Red}, {AccentOrange, scales.Orange}, {AccentYellow, scales.Yellow},
				{AccentGreen, scales.Green}, {AccentGraphite, scales.Gray},
			}
			for _, option := range presets {
				t.Run(string(option.preset), func(t *testing.T) {
					th := WithAccentPreset(base, option.preset)
					if th.Color.Accent.Default != option.scale[8] {
						t.Fatal("swatch should use step 9 of the selected scale")
					}
					wantInk := white
					if option.preset == AccentYellow {
						wantInk = RadixLight.Gray[11]
					}
					if th.Color.Text.OnAccent != wantInk {
						t.Fatalf("solid foreground = %v, want %v", th.Color.Text.OnAccent, wantInk)
					}
					checkThemeControlContrast(t, base, th)
				})
			}
			accents := []struct {
				name string
				ink  color.NRGBA
			}{
				{"custom dark", Hex("#121824")}, {"custom light", Hex("#faf8ff")}, {"custom gray", Hex("#777777")},
				{"custom black", Hex("#000000")}, {"custom white", Hex("#ffffff")}, {"custom alpha", Hex("#00aaff50")},
				{"custom clear", Hex("#4488ff00")},
			}
			for _, accent := range accents {
				t.Run(accent.name, func(t *testing.T) {
					th := WithAccent(base, accent.ink)
					if th.Color.Accent.Default != accent.ink {
						t.Fatal("custom accent should retain its exact RGBA color")
					}
					if accent.ink.A < 255 && th.Color.Accent.Tint50.A >= base.Color.Accent.Tint50.A {
						t.Fatal("decorative tints should respect the custom accent opacity")
					}
					checkThemeControlContrast(t, base, th)
				})
			}
		})
	}
}

func TestTintedAccentLabelsUseReadableRadixSteps(t *testing.T) {
	light := WithAccentPreset(Light(), AccentOrange)
	dark := WithAccentPreset(Dark(), AccentOrange)
	for _, test := range []struct {
		name string
		ink  color.NRGBA
		want color.NRGBA
	}{
		{"light badge", light.Color.Text.AccentStrong, RadixLight.Orange[10]},
		{"light selected file", light.Color.Text.SelectedAccent, RadixLight.Orange[10]},
		{"dark navigation", dark.Color.Text.AccentStrong, RadixDark.Orange[10]},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.ink != test.want {
				t.Fatalf("label color = %v, want %v", test.ink, test.want)
			}
		})
	}
}

func checkThemeControlContrast(t *testing.T, base, th *Theme) {
	t.Helper()
	railFill := RadixLightAlpha.Gray[4]
	if th.IsDark {
		railFill = RadixDarkAlpha.Gray[4]
	}
	if th.Color.State.RailSelected != railFill || th.Color.Text.Primary != th.Color.Text.Primary {
		t.Fatal("the outer navigation selection should keep its neutral colors when the accent changes")
	}
	checkContrast(t, "selected navigation icon", th.Color.Text.Primary, Composite(railFill, th.Color.Bg.Window), 3)

	if th.Color.Accent.Solid == th.Color.Accent.Hover || th.Color.Accent.Solid == th.Color.Accent.Pressed || th.Color.Accent.Hover == th.Color.Accent.Pressed {
		t.Fatal("idle, hover, and pressed colors should be distinct")
	}
	for _, bg := range []color.NRGBA{th.Color.Accent.Solid, th.Color.Accent.Hover, th.Color.Accent.Pressed} {
		checkContrast(t, "primary label", th.Color.Text.OnAccent, bg, 2.5)
		checkContrast(t, "primary shortcut", th.Color.Text.OnAccent, Composite(th.Color.Keycap.AccentBg, bg), 2.5)
	}
	checkContrast(t, "checked mark", th.Color.Accent.OnIndicator, th.Color.Accent.Indicator, 3)
	checkContrast(t, "radio selection", th.Color.Accent.Indicator, th.Color.Surface.Card, 3)
	checkContrast(t, "enabled switch knob", th.Color.Text.OnAccent, th.Color.Accent.Solid, 2.9)
	checkContrast(t, "selected settings label", th.Color.Text.AccentStrong, th.Color.Accent.Subtle, 3.9)
	checkContrast(t, "selected settings icon", th.Color.Accent.Indicator, th.Color.Surface.Card, 3)
	checkContrast(t, "selected file", th.Color.Text.SelectedAccent, th.Color.State.SelectedAccent, 3.5)
	checkContrast(t, "running badge", th.Color.Text.AccentStrong, th.Color.Accent.Subtle, 3.9)
	if got := th.Shadow.InputFocus[0].Color; got == th.Shadow.InputError[0].Color || got != base.Color.Focus.Ring {
		t.Errorf("input focus color %v should be independent of the accent and error color", got)
	}

	high := WithSurfacePreferences(th, true, false)

	if high.Color.Accent.Solid == high.Color.Accent.Hover || high.Color.Accent.Solid == high.Color.Accent.Pressed || high.Color.Accent.Hover == high.Color.Accent.Pressed {
		t.Fatal("high-contrast idle, hover, and pressed colors should be distinct")
	}
	for _, bg := range []color.NRGBA{high.Color.Accent.Solid, high.Color.Accent.Hover, high.Color.Accent.Pressed} {
		checkContrast(t, "high-contrast primary label", high.Color.Text.OnAccent, bg, 4.5)
		checkContrast(t, "high-contrast primary shortcut", high.Color.Text.OnAccent, Composite(high.Color.Keycap.AccentBg, bg), 4.5)
	}
	checkContrast(t, "high-contrast selected settings label", high.Color.Text.AccentStrong, high.Color.Accent.Subtle, 4.5)
	checkContrast(t, "high-contrast selected file", high.Color.Text.SelectedAccent, high.Color.State.SelectedAccent, 4.5)
	checkContrast(t, "high-contrast running badge", high.Color.Text.AccentStrong, high.Color.Accent.Subtle, 4.5)
}

func TestSystemBlueKeepsWhiteTextOnSolidControls(t *testing.T) {
	blue := Hex("#007aff")
	for _, base := range []*Theme{Light(), Dark()} {
		th := WithAccent(base, blue)
		if th.Color.Accent.Default != blue || th.Color.Accent.Solid != blue {
			t.Fatalf("%s: system blue should preserve its solid control fill in normal mode", th.Name)
		}
		if th.Color.Text.OnAccent != white {
			t.Fatalf("%s: system blue controls should carry white lettering", th.Name)
		}
		high := WithSurfacePreferences(th, true, false)
		for _, fill := range []color.NRGBA{high.Color.Accent.Solid, high.Color.Accent.Hover, high.Color.Accent.Pressed} {
			checkContrast(t, "high-contrast system blue and white", white, fill, 4.5)
		}
	}
}

func TestThemeSemanticContrast(t *testing.T) {
	for _, th := range []*Theme{Light(), Dark()} {
		t.Run(th.Name, func(t *testing.T) {

			if th.Color.Text.OnAccent != white || th.Color.Danger.OnSolid != white {
				t.Fatal("default primary and destructive buttons should both use white lettering")
			}
			for _, bg := range []color.NRGBA{th.Color.Accent.Solid, th.Color.Accent.Hover, th.Color.Accent.Pressed} {
				checkContrast(t, "base primary label", th.Color.Text.OnAccent, bg, 2.7)
				checkContrast(t, "base primary shortcut", th.Color.Text.OnAccent, Composite(th.Color.Keycap.AccentBg, bg), 2.7)
			}
			for _, bg := range []color.NRGBA{th.Color.Danger.Solid, th.Color.Danger.Hover, th.Color.Danger.Pressed} {
				checkContrast(t, "danger label", th.Color.Danger.OnSolid, bg, 3.3)
				checkContrast(t, "danger shortcut", th.Color.Danger.OnSolid, Composite(th.Color.Keycap.DangerBg, bg), 3.3)
			}

			for _, pair := range []struct {
				name    string
				ink, bg color.NRGBA
				min     float64
			}{
				{"success badge", th.Color.Success.Text, th.Color.Success.Subtle, 4.2}, {"warning badge", th.Color.Warning.TextStrong, th.Color.Warning.Subtle, 4.2},
				{"error badge", th.Color.Danger.Text, th.Color.Danger.Subtle, 4.5}, {"warning field message", th.Color.Warning.Text, th.Color.Surface.Card, 4.5},
			} {
				checkContrast(t, pair.name, pair.ink, pair.bg, pair.min)
			}
			group := Composite(th.Color.Surface.SettingsGroup, th.Color.Surface.Card)
			gray := RadixLight.Gray
			if th.IsDark {
				gray = RadixDark.Gray
			}
			if th.Color.Border.Field != gray[5] || th.Color.Border.FieldHover != gray[6] {
				t.Fatal("field outline colors should use the Radix subtle and hovered border steps")
			}
			if th.Color.Border.Input.A != 0 || th.Color.Border.InputHover.A != 0 {
				t.Fatal("regular inputs should have no visible outline before focus")
			}
			if th.Color.Switch.KnobOff != white {
				t.Fatal("regular switch knob should remain pure white in off state")
			}
			high := WithSurfacePreferences(th, true, false)
			for _, bg := range []color.NRGBA{th.Color.Surface.Control, th.Color.Surface.ControlStrong, th.Color.Surface.Input, th.Color.Surface.Raised} {
				checkContrast(t, "input hint", th.Color.Text.InputPlaceholder, bg, 4.5)
				checkContrast(t, "high-contrast input hint", high.Color.Text.InputPlaceholder, bg, 7)
			}
			checkContrast(t, "grouped hovered input hint", th.Color.Text.InputPlaceholder, th.Color.Surface.ControlPressed, 4.2)
			checkContrast(t, "pressed group control label", th.Color.Text.Primary, th.Color.Surface.GroupControlPressed, 7)
			checkContrast(t, "pressed group control secondary ink", th.Color.Text.Secondary, th.Color.Surface.GroupControlPressed, 4.1)
			if th.Color.Surface.SettingsGroup == th.Color.Surface.Card || th.Color.Border.SettingsRow == th.Color.Surface.SettingsGroup {
				t.Fatal("settings group surface must stay distinct from card and row divider")
			}
			checkContrast(t, "high-contrast input outline", high.Color.Border.Input, high.Color.Surface.Control, 4.5)
			checkContrast(t, "high-contrast hovered input outline", high.Color.Border.InputHover, high.Color.Surface.ControlStrong, 7)
			for _, bg := range []color.NRGBA{th.Color.Surface.Card, th.Color.Surface.Input, group} {
				checkContrast(t, "focus outline", th.Color.Focus.Ring, bg, 3)
				checkContrast(t, "high-contrast field outline", high.Color.Border.Field, bg, 4.5)
			}
			for _, bg := range []color.NRGBA{high.Color.Accent.Solid, high.Color.Accent.Hover, high.Color.Accent.Pressed} {
				checkContrast(t, "high-contrast primary label", high.Color.Text.OnAccent, bg, 4.5)
			}
			for _, bg := range []color.NRGBA{high.Color.Danger.Solid, high.Color.Danger.Hover, high.Color.Danger.Pressed} {
				checkContrast(t, "high-contrast danger label", high.Color.Danger.OnSolid, bg, 4.5)
			}

			for _, pair := range []struct {
				name    string
				ink, bg color.NRGBA
			}{
				{"high-contrast success badge", high.Color.Success.Text, high.Color.Success.Subtle},
				{"high-contrast warning badge", high.Color.Warning.TextStrong, high.Color.Warning.Subtle},
				{"high-contrast error badge", high.Color.Danger.Text, high.Color.Danger.Subtle},
			} {
				checkContrast(t, pair.name, pair.ink, pair.bg, 4.5)
			}
			checkContrast(t, "directory icon", th.Color.Icon.Folder, th.Color.Surface.Zebra, 3)
			checkContrast(t, "high-contrast paused switch knob", high.Color.Switch.KnobOff, high.Color.Border.ControlHover, 3)
		})
	}
}

func TestHighContrastFloatingOutlines(t *testing.T) {
	for _, base := range []*Theme{Light(), Dark()} {
		high := WithSurfacePreferences(base, true, false)
		for _, panel := range []struct {
			fill              color.NRGBA
			regular, enhanced Shadow
		}{
			{Composite(high.Color.Glass.TitleTab, high.Color.Bg.Window), base.Shadow.TitleTab, high.Shadow.TitleTab},
			{high.Color.Surface.Raised, base.Shadow.Lift, high.Shadow.Lift},
			{high.Color.Surface.Card, base.Shadow.Modal, high.Shadow.Modal},
			{high.Color.Surface.Raised, base.Shadow.Dialog, high.Shadow.Dialog},
		} {
			for _, layer := range panel.regular {
				if layer.Blur == 0 && layer.Spread > 0 {
					t.Errorf("%s: default floating panel has a hard outline", base.Name)
				}
			}
			rim := panel.enhanced[0]
			if rim.Blur != 0 || rim.Spread < 1 || len(panel.enhanced) != len(panel.regular)+1 {
				t.Fatalf("%s: floating panel is missing its high-contrast outline", base.Name)
			}
			checkContrast(t, "floating panel outline", rim.Color, panel.fill, 3)
		}
	}
}

func TestFrostedGlassWorstCaseContrast(t *testing.T) {
	backdrops := []struct {
		name  string
		color color.NRGBA
	}{
		{"black", black},
		{"white", white},
	}
	for _, th := range []*Theme{Light(), Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			if th.Color.Glass.PopupBg.A == 255 || th.Color.Glass.TrayBg.A == 255 {
				t.Fatal("expected translucent popup and tray backgrounds")
			}
			if th.Color.Glass.DangerHover.A == 0 || th.Color.Glass.DangerHover.A == 255 {
				t.Fatalf("Menu.DangerHoverOnGlass alpha = %d, want translucent overlay", th.Color.Glass.DangerHover.A)
			}
			for _, bd := range backdrops {
				// Only the tray composites directly. In-window menus adjust contrast in the shader.
				popupSurface := Composite(th.Color.Glass.TrayBg, bd.color)
				badge, ink := th.PopupBadge(true)
				hover, pressed := th.PopupActionFills(true)
				last := popupSurface
				for _, fill := range []color.NRGBA{badge, hover, pressed} {
					next := Composite(fill, popupSurface)
					if next.R == last.R || (next.R > last.R) != th.IsDark {
						t.Errorf("popup controls over %s lost a shade between %v and %v", bd.name, last, next)
					}
					last = next
				}
				checkContrast(t, "tray count over "+bd.name, ink, Composite(badge, popupSurface), 4.5)
				checkContrast(t, "pressed tray action over "+bd.name, th.Color.Text.Primary, Composite(pressed, popupSurface), 4.5)
				checkContrast(t, "tray primary text over "+bd.name, th.Color.Text.Primary, popupSurface, 4.5)
				checkContrast(t, "tray secondary text over "+bd.name, th.Color.Text.Secondary, popupSurface, 4.5)
				checkContrast(t, "tray muted text over "+bd.name, th.Color.Text.Muted, popupSurface, 4.5)
			}
		})
	}
}

func checkContrast(t *testing.T, name string, ink, bg color.NRGBA, minimum float64) {
	t.Helper()
	if got := Contrast(ink, bg); got < minimum {
		t.Errorf("%s contrast of %v on %v = %.3f, want at least %.1f", name, ink, bg, got, minimum)
	}
}
