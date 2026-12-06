package theme

import (
	"image/color"
	"testing"
)

func TestGlobalRadixRoles(t *testing.T) {
	for _, th := range []*Theme{Light(), Dark()} {
		scale := &RadixLight
		if th.IsDark {
			scale = &RadixDark
		}
		checks := map[string][2]color.NRGBA{
			"body text":    {th.Color.Text.Primary, scale.Gray[11]},
			"brand accent": {th.Color.Accent.Default, scale.Blue[8]},
			"window":       {th.C.Window.Bg, th.Color.Bg.Window},
			"cards":        {th.C.Card.Bg, th.Color.Surface.Card},
			"selection":    {th.C.SiderItem.BgSelected, th.Color.State.Selected},
			"focus ring":   {th.C.PaneFocus.RingFocused[0].Color, th.Color.Focus.Ring},
		}
		for name, pair := range checks {
			if pair[0] != pair[1] {
				t.Errorf("%s %s = %v, want %v", th.Name, name, pair[0], pair[1])
			}
		}
		if th.C.Window.TintOpacity != .18 || th.C.PaneFocus.Transition.Milliseconds() != 160 ||
			th.C.ReorderMotion.Displace.Stiffness != 420 || th.C.ReorderMotion.Displace.Damping != 34 {
			t.Fatalf("%s: window tint or motion geometry changed", th.Name)
		}
	}
}

func TestSwap(t *testing.T) {
	var got *Theme
	cancel := OnChange(func(x *Theme) { got = x })
	defer cancel()
	Set(Dark())
	if got == nil || !Current().IsDark || Current().C.Window.Bg == Light().C.Window.Bg {
		t.Fatal("dark swap failed")
	}
	// components follow semantic overrides automatically
	if Current().C.Sider.Bg != Current().Color.Surface.Card {
		t.Fatal("component not derived from semantic")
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
					if th.C.Button.PrimaryText != wantInk {
						t.Fatalf("solid foreground = %v, want %v", th.C.Button.PrimaryText, wantInk)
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
		{"light badge", light.C.Badge.RunText, RadixLight.Orange[10]},
		{"light selected file", light.C.FilePaneFocus.SelTextActive, RadixLight.Orange[10]},
		{"dark navigation", dark.C.Settings.NavTextOn, RadixDark.Orange[10]},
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
	if th.C.Rail.BgOn != railFill || th.C.Rail.IconOn != th.Color.Text.Primary {
		t.Fatal("the outer navigation selection should keep its neutral colors when the accent changes")
	}
	checkContrast(t, "selected navigation icon", th.C.Rail.IconOn, Composite(railFill, th.C.Window.Bg), 3)
	p, k := th.C.Button, th.C.Kbd
	if p.PrimaryBg == p.PrimaryBgHover || p.PrimaryBg == p.PrimaryBgPressed || p.PrimaryBgHover == p.PrimaryBgPressed {
		t.Fatal("idle, hover, and pressed colors should be distinct")
	}
	for _, bg := range []color.NRGBA{p.PrimaryBg, p.PrimaryBgHover, p.PrimaryBgPressed} {
		checkContrast(t, "primary label", p.PrimaryText, bg, 2.5)
		checkContrast(t, "primary shortcut", k.AccentText, Composite(k.AccentBg, bg), 2.5)
	}
	checkContrast(t, "checked mark", th.C.Check.Mark, th.C.Check.On, 3)
	checkContrast(t, "radio selection", th.C.Check.On, th.C.Card.Bg, 3)
	checkContrast(t, "enabled switch knob", th.C.Switch.KnobOn, th.C.Switch.On, 2.9)
	checkContrast(t, "selected settings label", th.C.Settings.NavTextOn, th.C.Settings.NavItemOn, 3.9)
	checkContrast(t, "selected settings icon", th.C.Settings.NavIconOn, th.C.Card.Bg, 3)
	checkContrast(t, "selected file", th.C.FilePaneFocus.SelTextActive, th.C.FilePaneFocus.SelBgActive, 3.5)
	checkContrast(t, "running badge", th.C.Badge.RunText, th.C.Badge.RunBg, 3.9)
	if got := th.C.Input.FocusShadow[0].Color; got == th.C.Input.ErrorShadow[0].Color || got != base.Color.Focus.Ring {
		t.Errorf("input focus color %v should be independent of the accent and error color", got)
	}

	high := WithSurfacePreferences(th, true, false)
	hp, hk := high.C.Button, high.C.Kbd
	if hp.PrimaryBg == hp.PrimaryBgHover || hp.PrimaryBg == hp.PrimaryBgPressed || hp.PrimaryBgHover == hp.PrimaryBgPressed {
		t.Fatal("high-contrast idle, hover, and pressed colors should be distinct")
	}
	for _, bg := range []color.NRGBA{hp.PrimaryBg, hp.PrimaryBgHover, hp.PrimaryBgPressed} {
		checkContrast(t, "high-contrast primary label", hp.PrimaryText, bg, 4.5)
		checkContrast(t, "high-contrast primary shortcut", hk.AccentText, Composite(hk.AccentBg, bg), 4.5)
	}
	checkContrast(t, "high-contrast selected settings label", high.C.Settings.NavTextOn, high.C.Settings.NavItemOn, 4.5)
	checkContrast(t, "high-contrast selected file", high.C.FilePaneFocus.SelTextActive, high.C.FilePaneFocus.SelBgActive, 4.5)
	checkContrast(t, "high-contrast running badge", high.C.Badge.RunText, high.C.Badge.RunBg, 4.5)
}

func TestSystemBlueKeepsWhiteTextOnSolidControls(t *testing.T) {
	blue := Hex("#007aff")
	for _, base := range []*Theme{Light(), Dark()} {
		th := WithAccent(base, blue)
		if th.Color.Accent.Default != blue || th.Color.Accent.Solid != blue {
			t.Fatalf("%s: system blue should preserve its solid control fill in normal mode", th.Name)
		}
		if th.C.Button.PrimaryText != white || th.C.PaneFocus.KbdTextFocused != white || th.C.Kbd.AccentText != white {
			t.Fatalf("%s: system blue controls should carry white lettering", th.Name)
		}
		high := WithSurfacePreferences(th, true, false)
		for _, fill := range []color.NRGBA{high.C.Button.PrimaryBg, high.C.Button.PrimaryBgHover, high.C.Button.PrimaryBgPressed} {
			checkContrast(t, "high-contrast system blue and white", white, fill, 4.5)
		}
	}
}

func TestThemeSemanticContrast(t *testing.T) {
	for _, th := range []*Theme{Light(), Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			p, k := th.C.Button, th.C.Kbd
			if p.PrimaryText != white || p.DangerText != white {
				t.Fatal("default primary and destructive buttons should both use white lettering")
			}
			for _, bg := range []color.NRGBA{p.PrimaryBg, p.PrimaryBgHover, p.PrimaryBgPressed} {
				checkContrast(t, "base primary label", p.PrimaryText, bg, 2.7)
				checkContrast(t, "base primary shortcut", k.AccentText, Composite(k.AccentBg, bg), 2.7)
			}
			for _, bg := range []color.NRGBA{p.DangerBg, p.DangerBgHover, p.DangerBgPressed} {
				checkContrast(t, "danger label", p.DangerText, bg, 3.3)
				checkContrast(t, "danger shortcut", k.DangerText, Composite(k.DangerBg, bg), 3.3)
			}
			b := th.C.Badge
			for _, pair := range []struct {
				name    string
				ink, bg color.NRGBA
				min     float64
			}{
				{"success badge", b.OkText, b.OkBg, 4.2}, {"warning badge", b.WarnText, b.WarnBg, 4.2},
				{"error badge", b.ErrText, b.ErrBg, 4.5}, {"warning field message", th.Color.Warning.Text, th.C.Card.Bg, 4.5},
				{"field hint", th.C.Input.Placeholder, th.C.Input.Bg, 3.0},
			} {
				checkContrast(t, pair.name, pair.ink, pair.bg, pair.min)
			}
			group := Composite(th.C.Settings.GroupBg, th.C.Card.Bg)
			gray := RadixLight.Gray
			if th.IsDark {
				gray = RadixDark.Gray
			}
			if th.C.Input.Border != gray[5] || th.C.Input.BorderHover != gray[6] {
				t.Fatal("regular fields should use the Radix subtle and hovered border steps")
			}
			if th.C.Switch.Knob != white {
				t.Fatal("regular switch knob should remain pure white in off state")
			}
			high := WithSurfacePreferences(th, true, false)
			for _, bg := range []color.NRGBA{th.C.Card.Bg, th.C.Input.Bg, group} {
				checkContrast(t, "focus outline", th.Color.Focus.Ring, bg, 3)
				checkContrast(t, "high-contrast field outline", high.C.Input.Border, bg, 4.5)
			}
			for _, bg := range []color.NRGBA{high.C.Button.PrimaryBg, high.C.Button.PrimaryBgHover, high.C.Button.PrimaryBgPressed} {
				checkContrast(t, "high-contrast primary label", high.C.Button.PrimaryText, bg, 4.5)
			}
			for _, bg := range []color.NRGBA{high.C.Button.DangerBg, high.C.Button.DangerBgHover, high.C.Button.DangerBgPressed} {
				checkContrast(t, "high-contrast danger label", high.C.Button.DangerText, bg, 4.5)
			}
			hb := high.C.Badge
			for _, pair := range []struct {
				name    string
				ink, bg color.NRGBA
			}{
				{"high-contrast success badge", hb.OkText, hb.OkBg},
				{"high-contrast warning badge", hb.WarnText, hb.WarnBg},
				{"high-contrast error badge", hb.ErrText, hb.ErrBg},
			} {
				checkContrast(t, pair.name, pair.ink, pair.bg, 4.5)
			}
			checkContrast(t, "directory icon", th.C.FileList.FolderIcon, th.Color.Surface.Zebra, 3)
			checkContrast(t, "high-contrast paused switch knob", high.C.Switch.Knob, high.C.Switch.Off, 3)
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
			{high.C.Menu.Bg, base.C.Menu.Shadow, high.C.Menu.Shadow},
			{high.C.Popover.Bg, base.C.Popover.Shadow, high.C.Popover.Shadow},
			{high.C.Modal.Bg, base.C.Modal.Shadow, high.C.Modal.Shadow},
			{high.C.Dialog.Bg, base.C.Dialog.Shadow, high.C.Dialog.Shadow},
		} {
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
			if th.C.Menu.BgOnGlass != th.Color.Glass.PopupBg || th.C.Popover.BgOnGlass != th.Color.Glass.PopupBg {
				t.Fatalf("menu and popover BgOnGlass should reference Color.Glass.PopupBg")
			}
			if th.C.Menu.BgOnGlass.A == 255 {
				t.Fatalf("PopupBg alpha = %d, want translucent (<255)", th.C.Menu.BgOnGlass.A)
			}
			if th.C.Menu.DangerHoverOnGlass.A == 0 || th.C.Menu.DangerHoverOnGlass.A == 255 {
				t.Fatalf("Menu.DangerHoverOnGlass alpha = %d, want translucent overlay", th.C.Menu.DangerHoverOnGlass.A)
			}
			for _, bd := range backdrops {
				popupSurface := Composite(th.C.Menu.BgOnGlass, bd.color)
				checkContrast(t, "popup primary text over "+bd.name, th.Color.Text.Primary, popupSurface, 4.5)
				checkContrast(t, "popup secondary text over "+bd.name, th.Color.Text.Secondary, popupSurface, 4.5)
				checkContrast(t, "popup muted text over "+bd.name, th.Color.Text.Muted, popupSurface, 4.5)
				checkContrast(t, "popup danger text over "+bd.name, th.C.Menu.DangerTextOnGlass, popupSurface, 4.5)

				hoverSurface := Composite(th.C.Menu.ItemHoverOnGlass, popupSurface)
				checkContrast(t, "menu hover text over "+bd.name, th.C.Menu.ItemHoverText, hoverSurface, 4.5)

				dangerHoverSurface := Composite(th.C.Menu.DangerHoverOnGlass, popupSurface)
				checkContrast(t, "menu danger hover text over "+bd.name, th.C.Menu.DangerTextOnGlass, dangerHoverSurface, 4.5)
			}

			sidebar := th.Color.Glass.SidebarBackdrop
			checkContrast(t, "sidebar primary text", th.Color.Text.Primary, sidebar, 4.5)
			checkContrast(t, "sidebar secondary text", th.Color.Text.Secondary, sidebar, 4.5)
			checkContrast(t, "sidebar row hover primary text", th.Color.Text.Primary, Composite(th.C.SiderItem.BgHoverOnGlass, sidebar), 4.5)
			checkContrast(t, "sidebar row active primary text", th.Color.Text.Primary, Composite(th.C.SiderItem.BgActiveOnGlass, sidebar), 4.5)
			checkContrast(t, "list row zebra primary text on glass", th.Color.Text.Primary, Composite(th.C.FileList.ZebraOnGlass, sidebar), 4.5)
			checkContrast(t, "list row selected text on glass", th.C.FilePaneFocus.SelTextActive, Composite(th.C.ListRow.BgSelectedOnGlass, sidebar), 3.2)
		})
	}
}

func checkContrast(t *testing.T, name string, ink, bg color.NRGBA, minimum float64) {
	t.Helper()
	if got := Contrast(ink, bg); got < minimum {
		t.Errorf("%s contrast of %v on %v = %.3f, want at least %.1f", name, ink, bg, got, minimum)
	}
}
