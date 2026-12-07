package desktop

import (
	"bytes"
	"image/color"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func TestSettingsSearchFindsNoticesByName(t *testing.T) {
	a := &app{}
	a.settingsUI.query = "Radix Colors"
	if !a.settingsCategoryHasMatch(6) {
		t.Fatal("About settings should be searched for the Radix Colors notice")
	}
}

func TestAccentPreferencesDistinguishPresetsFromCustomColor(t *testing.T) {
	previous := theme.Current()
	light, dark := terminalLightSurface, terminalDarkSurface
	t.Cleanup(func() {
		setTerminalSurfaces(light, dark)
		theme.Set(previous)
	})
	a := new(app)
	for _, option := range appAccentOptions {
		t.Run(string(option.preset), func(t *testing.T) {
			for _, value := range []string{option.legacy, strings.ToUpper(option.legacy)} {
				a.prefs.Accent = value
				for _, dark := range []bool{false, true} {
					a.applyColorPreferences(dark, mygo.ThemePreferences{})
					want := theme.WithAccentPreset(theme.ForAppearance(dark), option.preset)
					if got := theme.Current(); got.Color.Accent != want.Color.Accent || a.accentName() != option.label() {
						t.Fatalf("%q dark=%t did not select %s", value, dark, option.preset)
					}
				}
			}
		})
	}
	for _, option := range []struct {
		name, value string
		system, ink color.NRGBA
	}{
		{"legacy swatch from system", systemAccent, theme.Hex("#ff3b30"), theme.Hex("#ff3b30")},
		{"system has no accent", systemAccent, color.NRGBA{}, theme.RadixLight.Blue[8]},
		{"fully transparent custom", "#ff3b3000", color.NRGBA{}, theme.RadixLight.Blue[8]},
		{"custom with alpha", "#ff3b3066", color.NRGBA{}, theme.Hex("#ff3b3066")},
		{"opaque eight-digit custom", "#ff3b30ff", color.NRGBA{}, theme.Hex("#ff3b30")},
	} {
		t.Run(option.name, func(t *testing.T) {
			a.prefs.Accent = option.value
			a.applyColorPreferences(false, mygo.ThemePreferences{Accent: option.system})
			if got := theme.Current().Color.Accent.Default; got != option.ink {
				t.Errorf("%q resolved to %v, want %v", option.value, got, option.ink)
			}
			if a.prefs.Accent != option.value {
				t.Errorf("resolving %q rewrote it to %q", option.value, a.prefs.Accent)
			}
		})
	}
	if _, _, err := resolveAccentPreference("radix:unknown", color.NRGBA{}); err == nil {
		t.Fatal("unknown preset unexpectedly accepted")
	}
}

func TestSystemContrastFollowsPreferencesAndPreservesAccent(t *testing.T) {
	previous := theme.Current()
	light, dark := terminalLightSurface, terminalDarkSurface
	t.Cleanup(func() {
		setTerminalSurfaces(light, dark)
		theme.Set(previous)
	})
	a := new(app)
	prefs := mygo.ThemePreferences{Accent: theme.Hex("#30c45a")}
	draw := func() []byte {
		return ui.Render(func(c *ui.Context) {
			uikit.Install(c)
			uikit.Card(c).Fill().Children(func() {
				uikit.SettingsGroupBody(c).Fill().Children(func() {
					uikit.ShortcutField(c, uikit.ShortcutFieldProps{Text: "Unassigned", Label: "Binding"})
					uikit.SettingsDivider(c)
				})
			})
		}, 240, 70, 2).Pix
	}
	for _, darkMode := range []bool{false, true} {
		for _, accent := range []string{"system", "#8e5cf7ff"} {
			a.prefs.Accent = accent
			prefs.HighContrast = false
			a.applyColorPreferences(darkMode, prefs)
			normal := theme.Current()
			before := draw()
			prefs.HighContrast = true
			a.applyColorPreferences(darkMode, prefs)
			high := theme.Current()
			wantAccent := prefs.Accent
			if accent != "system" {
				wantAccent = theme.Hex(accent)
			}
			if high.Color.Accent.Default != wantAccent || high.IsDark != darkMode {
				t.Fatalf("accent %s, dark %t: preference change replaced the selected appearance", accent, darkMode)
			}
			group := theme.Composite(high.Color.Surface.SettingsGroup, high.Color.Surface.Card)
			if high.Color.Border.Field == normal.Color.Border.Field || theme.Contrast(high.Color.Border.Field, group) < 4.5 ||
				theme.Contrast(high.Color.Text.Placeholder, group) < 7 || high.Color.Status.Scrollbar.A <= normal.Color.Status.Scrollbar.A ||
				high.Shadow.InputFocus[0].Spread <= normal.Shadow.InputFocus[0].Spread || bytes.Equal(before, draw()) {
				t.Fatalf("accent %s, dark %t: high contrast did not strengthen controls", accent, darkMode)
			}
			for _, surface := range []*theme.Theme{terminalLightSurface, terminalDarkSurface} {
				if surface.Color.Accent.Default != wantAccent || surface.Color.Status.Scrollbar.A != high.Color.Status.Scrollbar.A {
					t.Fatal("terminal chrome did not follow the accent and contrast preferences")
				}
			}
			prefs.HighContrast = false
			a.applyColorPreferences(darkMode, prefs)
			if !bytes.Equal(before, draw()) {
				t.Fatalf("accent %s, dark %t: turning increase contrast off did not restore the original colors", accent, darkMode)
			}
		}
	}
}

func TestNotificationSurfacePreferences(t *testing.T) {
	previous := theme.Current()
	light, dark := terminalLightSurface, terminalDarkSurface
	t.Cleanup(func() {
		setTerminalSurfaces(light, dark)
		theme.Set(previous)
	})
	a := new(app)
	for _, isDark := range []bool{false, true} {
		for _, systemReduced := range []bool{false, true} {
			for _, translucent := range []bool{true, false} {
				a.prefs.Translucency = translucent
				a.applyColorPreferences(isDark, mygo.ThemePreferences{ReduceTransparency: systemReduced})
				s := theme.Current()
				if wantOpaque := systemReduced || !translucent; (s.Color.Tooltip.Bg.A == 255) != wantOpaque ||
					s.Color.Tooltip.Bg != s.Color.Tooltip.Bg || uikit.UITheme(s).Inverse != uikit.Color(s.Color.Tooltip.Bg) {
					t.Errorf("dark=%t reduced=%t translucent=%t: notification and tooltip surfaces disagree with preference", isDark, systemReduced, translucent)
				}
				// White is the lightest backdrop that can show through these dark overlays.
				background := theme.Composite(s.Color.Tooltip.Bg, theme.Hex("#ffffff"))

				if theme.Contrast(s.Color.Toast.Action, background) < 4.5 ||
					theme.Contrast(s.Color.Keycap.InkText, theme.Composite(s.Color.Keycap.InkBg, background)) < 4.5 {
					t.Errorf("%s: notification action or shortcut is faint over white", s.Name)
				}
			}
		}
	}
}

func TestTerminalPreviewOutputPreservesWrappedLayout(t *testing.T) {
	prefs := termtheme.DefaultPrefs()
	scheme := termtheme.Current()
	style := terminalTextStyle{background: uikit.Color(scheme.Background), boldIsBright: prefs.BoldIsBright}
	spans := terminalSpans(terminalPreviewOutput(), scheme, style, 0, 0)
	for _, width := range []int{85, 155, 480} {
		for _, scale := range []float32{1, 1.25, 2} {
			render := func(view func(*ui.Context)) []byte {
				return ui.Render(func(c *ui.Context) {
					ui.Column(c).FillWidth().Background(uikit.Color(scheme.Background)).
						Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).Children(func() { view(c) })
				}, width, 480, scale).Pix
			}
			want := render(func(c *ui.Context) {
				var line []ui.Span
				for _, span := range spans {
					text, end := strings.CutSuffix(span.Text, "\n")
					span.Text = text
					line = append(line, span)
					if end {
						ui.RichText(c, line...).FixedLineHeight(prefs.LineHeight).FillWidth()
						line = nil
					}
				}
				ui.RichText(c, line...).FixedLineHeight(prefs.LineHeight).FillWidth()
			})
			got := render(func(c *ui.Context) {
				ui.RichText(c, spans...).FixedLineHeight(prefs.LineHeight).FillWidth()
			})
			if !bytes.Equal(got, want) {
				t.Fatalf("terminal preview changed at width %d, scale %.2f", width, scale)
			}
		}
	}
}

func TestSettingsDraftCommittedIsolation(t *testing.T) {
	a := terminalAppForTest(t, filepath.Join(t.TempDir(), "burrow.db"))

	// Invalid UpdateMirror draft must not corrupt committed prefs or block saving before close.
	if err := a.commitUpdateMirrorDraft("https://mirror.example/"); err != nil {
		t.Fatalf("valid mirror rejected: %v", err)
	}
	if a.prefs.UpdateMirror != "https://mirror.example" {
		t.Fatalf("committed UpdateMirror = %q, want normalized URL", a.prefs.UpdateMirror)
	}
	a.settingsUI.updateMirrorDraft = "http://localhost:8080"
	a.settingsUI.updateMirrorLoaded = true
	if err := a.commitUpdateMirrorDraft(a.settingsUI.updateMirrorDraft); err == nil {
		t.Fatal("invalid UpdateMirror draft unexpectedly committed")
	}
	if a.prefs.UpdateMirror != "https://mirror.example" {
		t.Fatalf("invalid draft mutated committed UpdateMirror to %q", a.prefs.UpdateMirror)
	}
	if _, err := a.preferencesData(); err != nil {
		t.Fatalf("preferencesData blocked by invalid mirror draft: %v", err)
	}

	// Invalid terminal mutations via changeTerminalSettings must roll back completely.
	beforeTerm := a.terminal
	a.prefs.LineHeightEdited = false
	for _, mutate := range []struct {
		name string
		fn   func()
	}{
		{"empty font", func() { a.terminal.prefs.FontFamily = []string{""} }},
		{"font size out of range", func() { a.terminal.prefs.FontSize = 99 }},
		{"line height out of range", func() { a.terminal.prefs.LineHeight = 2; a.prefs.LineHeightEdited = true }},
		{"missing fixed theme", func() { a.terminal.mode = termtheme.Fixed("NonExistentScheme") }},
		{"missing follow light", func() { a.terminal.followLight = "NonExistentScheme" }},
		{"invalid cursor shape", func() { a.terminal.prefs.CursorShape = termtheme.CursorShape(99) }},
	} {
		t.Run(mutate.name, func(t *testing.T) {
			a.terminalError = nil
			a.changeTerminalSettings(mutate.fn)
			if a.terminalError == nil {
				t.Fatalf("%s: expected validation error", mutate.name)
			}
			if a.terminal.mode != beforeTerm.mode || a.terminal.followLight != beforeTerm.followLight ||
				a.terminal.prefs.FontSize != beforeTerm.prefs.FontSize || a.terminal.prefs.LineHeight != beforeTerm.prefs.LineHeight ||
				a.terminal.prefs.Background != beforeTerm.prefs.Background || a.prefs.LineHeightEdited {
				t.Fatalf("%s: failed mutation leaked into live terminal/prefs state", mutate.name)
			}
			if _, err := a.preferencesData(); err != nil {
				t.Fatalf("%s: preferencesData failed after rejected change: %v", mutate.name, err)
			}
		})
	}

	// Invalid shortcut bindings must be rejected without making prefs un-savable.
	a.storeShortcut("session.new", "NotAValid+Shortcut")
	if _, exists := a.prefs.Keymap["session.new"]; exists {
		t.Fatalf("invalid shortcut stored in Keymap: %q", a.prefs.Keymap["session.new"])
	}
	if _, err := a.preferencesData(); err != nil {
		t.Fatalf("preferencesData failed after invalid shortcut attempt: %v", err)
	}
}
