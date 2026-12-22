package settingsview

import (
	"context"
	"image/color"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

const systemAccent = app.SystemAccent

type appAccentOption struct {
	preset theme.AccentPreset
	legacy string
	label  func() string
	swatch func(*theme.Theme) color.NRGBA
}

// The picker keeps its original stored hex values for older application builds.
var appAccentOptions = [...]appAccentOption{
	{theme.AccentBlue, "#0a84ff", locales.Fn("messageBlue"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Blue }},
	{theme.AccentPurple, "#8e5cf7", locales.Fn("messagePurple"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Purple }},
	{theme.AccentPink, "#ec4899", locales.Fn("messagePink"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Pink }},
	{theme.AccentRed, "#ff3b30", locales.Fn("messageRed"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Red }},
	{theme.AccentOrange, "#ff9500", locales.Fn("messageOrange"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Orange }},
	{theme.AccentYellow, "#f5b400", locales.Fn("messageYellow"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Yellow }},
	{theme.AccentGreen, "#30c45a", locales.Fn("messageGreen"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Green }},
	{theme.AccentGraphite, "#8e8e93", locales.Fn("messageGraphite"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Graphite }},
}

type preferenceSaveState struct {
	dirty   bool
	saving  bool
	dirtyAt time.Time
}

func (s *preferenceSaveState) ready(c *ui.Context) bool {
	if !s.dirty || s.saving {
		return false
	}
	now := c.Now()
	if s.dirtyAt.IsZero() {
		s.dirtyAt = now
	}
	if remaining := 300*time.Millisecond - now.Sub(s.dirtyAt); remaining > 0 {
		c.After(remaining)
		return false
	}
	s.dirty = false
	s.saving = true
	return true
}

func (s *preferenceSaveState) complete(err error) {
	s.saving = false
	if err != nil {
		s.dirty = true
		s.dirtyAt = time.Time{}
	}
}

func (v *View) syncFromCatalog() {
	if v.deps.App == nil {
		return
	}
	rev := v.deps.App.CatalogRevision()
	if v.catalogSynced && rev == v.catalogRev {
		return
	}
	snap := v.deps.App.CatalogSnapshot()
	v.catalogRev = snap.Rev
	v.catalogSynced = true

	v.prefs = snap.Preferences
	v.hosts = snap.Hosts
	v.keys = snap.Keys

	errs := v.deps.App.LoadErrors()
	v.prefsLoadErr = errs.Preferences
	v.terminal.loadErr = errs.Terminal

	v.terminal.mode = snap.TerminalConfig.Mode
	v.terminal.followLight = snap.TerminalConfig.FollowLight
	v.terminal.followDark = snap.TerminalConfig.FollowDark
	v.terminal.prefs = snap.TerminalConfig.Prefs
	imported := make(map[string]string, len(snap.TerminalConfig.Imported))
	for name, item := range snap.TerminalConfig.Imported {
		imported[name] = item.Filename
	}
	v.terminal.imported = imported

	if idx := slices.Index([]string{"light", "dark", "system"}, v.prefs.AppTheme); idx >= 0 {
		v.appearance = idx
	}
}

// ApplyLoadedPreferences applies the catalog's loaded preferences to View,
// global terminal themes, locale, and font prewarming.
func (v *View) ApplyLoadedPreferences() error {
	v.syncFromCatalog()
	v.appearance = 2
	loadErr := v.prefsLoadErr
	if loadErr != nil {
		return locales.Errf("messageReadSettings", loadErr)
	}
	if cat, ok := CategoryByID(v.prefs.LastSettingsTab); ok {
		v.category = cat
	} else {
		v.category = CategoryTerminal
	}
	v.ApplyTerminalSettings()
	if idx := slices.Index([]string{"light", "dark", "system"}, v.prefs.AppTheme); idx >= 0 {
		v.appearance = idx
	}
	if !desktophost.LocaleOverridden() && v.deps.SetLocale != nil {
		v.deps.SetLocale(v.prefs.Locale)
	}
	if v.deps.OnPrefsApplied != nil {
		v.deps.OnPrefsApplied(v.prefs.Clone())
	}
	// Pre-warm cold CoreText font faces (Mono, tabular numerals, weights) and
	// system font enumeration off the UI thread so first-frame opens of Settings
	// and Server Monitor stay within the 120 Hz budget.
	palette := v.palette()
	termFont := slices.Clone(v.terminal.prefs.FontFamily)
	termSize := v.terminal.prefs.FontSize
	go func() {
		warmStartupTypography(palette, termFont, termSize)
		terminalFontOptions()
	}()
	return nil
}

var startupTypographyOnce sync.Once

func warmStartupTypography(t *theme.Theme, termFont []string, termSize float32) {
	startupTypographyOnce.Do(func() {
		if t == nil {
			t = theme.Current()
		}
		// Pre-parse Settings search keyword catalogs off the UI thread so the
		// first Settings open does not spend ~4 ms in i18n message parsing.
		_ = terminalColorKeywords()
		_ = categorySearchCorpus()

		uiFamily, monoFamily := t.Font.Family.Ui, t.Font.Family.Mono
		samples := [...]struct {
			text string
			font ui.Font
		}{
			{"deploy@web:~$ ls", ui.Font{Family: monoFamily, Size: t.Size.SchemePreviewFont}},
			{"deploy@prod-web-01", ui.Font{Family: monoFamily, Size: t.Font.Size.Small}},
			{"12.4 / 32.0 GB", ui.Font{Family: monoFamily, Size: t.Font.Size.Caption}},
			{"42%", ui.Font{Family: uiFamily, Size: t.Size.StatsValueLarge, Weight: t.Font.Weight.Medium, Features: "tnum"}},
			{"64%", ui.Font{Family: uiFamily, Size: t.Font.Size.BodyLg, Weight: t.Font.Weight.Semibold, Features: "tnum"}},
			{"12.4 / 32.0 GB", ui.Font{Family: uiFamily, Size: t.Font.Size.Caption, Features: "tnum"}},
			{locales.T("messageServerStatus"), ui.Font{Family: uiFamily, Size: t.Font.Size.Title, Weight: t.Font.Weight.Semibold}},
			{locales.T("messageLive"), ui.Font{Family: uiFamily, Size: t.Font.Size.Caption2}},
			{locales.T("messageOperatingSystem"), ui.Font{Family: uiFamily, Size: t.Font.Size.Small, Weight: t.Font.Weight.Medium}},
			{locales.T("messageColorSchemes"), ui.Font{Family: uiFamily, Size: t.Font.Size.Body, Weight: t.Font.Weight.Medium}},
			{locales.T("messageColorsBackgroundFontAndCursorChangesApplyImmediately"), ui.Font{Family: uiFamily, Size: t.Font.Size.Footnote}},
		}
		for _, sample := range samples {
			ui.ShapeText(sample.text, sample.font, 0)
		}
		for _, cat := range settingsCategories() {
			ui.ShapeText(cat.label, ui.Font{Family: uiFamily, Size: t.Font.Size.Body, Weight: t.Font.Weight.Medium}, 0)
			ui.ShapeText(cat.subtitle, ui.Font{Family: uiFamily, Size: t.Font.Size.Footnote}, 0)
		}
		if len(termFont) > 0 && termSize > 0 {
			joined := strings.Join(termFont, ", ")
			if joined != monoFamily || termSize != t.Size.SchemePreviewFont {
				ui.ShapeText("deploy@prod-web-01:/srv/app$ git status -sb", ui.Font{Family: joined, Size: termSize}, 0)
			}
		}
	})
}

func (v *View) commitPreferences() error {
	if err := v.SyncPreferences(); err != nil {
		return err
	}
	v.markPreferencesChanged()
	return nil
}

func (v *View) markPreferencesChanged() {
	v.prefsSave.dirty = true
	v.prefsSave.dirtyAt = time.Time{}
	if v.deps.OnPrefsApplied != nil {
		v.deps.OnPrefsApplied(v.prefs.Clone())
	}
	v.invalidate()
}

func (v *View) preferencesChanged() {
	if err := v.commitPreferences(); err != nil {
		v.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
		v.invalidate()
	}
}

func (v *View) SyncPreferences() error {
	if v.deps.App == nil {
		return nil
	}
	if err := v.deps.App.UpdatePreferences(v.prefs); err != nil {
		return err
	}
	v.syncFromCatalog()
	return nil
}

func (v *View) FlushPreferences(ctx context.Context) error {
	if ctx == nil {
		ctx = v.appCtx()
	}
	if err := v.SyncPreferences(); err != nil {
		return err
	}
	if err := <-v.deps.App.SavePreferencesAsync(ctx); err != nil {
		return err
	}
	v.prefsSave.dirty = false
	return nil
}

// Appearance returns the selected app theme index (0=light, 1=dark, 2=system).
func (v *View) Appearance() int {
	if v == nil {
		return 2
	}
	return v.appearance
}

// SetAppearance updates the application theme preference (0=light, 1=dark, 2=system).
func (v *View) SetAppearance(index int) {
	if v == nil || index < 0 || index > 2 {
		return
	}
	v.appearance = index
	v.prefs.AppTheme = []string{"light", "dark", "system"}[index]
	if v.deps.SetAppTheme != nil {
		v.deps.SetAppTheme(v.prefs.AppTheme)
	}
	v.SyncAppearance()
	v.preferencesChanged()
}

// SyncAppearance re-derives light/dark design tokens, terminal surface chrome,
// and active terminal color scheme from current preferences and OS settings.
func (v *View) SyncAppearance() {
	if v == nil {
		return
	}
	isDark := v.appearance == 1
	var sysPrefs SystemThemePreferences
	if v.deps.SystemTheme != nil {
		isDark, sysPrefs = v.deps.SystemTheme()
	} else {
		env := v.themeEnv()
		if v.appearance == 2 && env.Tokens != nil {
			isDark = env.Tokens.IsDark
		}
		sysPrefs = SystemThemePreferences{
			HighContrast:       env.HighContrast,
			ReduceTransparency: env.ReduceTransparency,
		}
	}
	v.reduceTransparency = sysPrefs.ReduceTransparency
	v.ApplyColorPreferences(isDark, sysPrefs)
	termtheme.Apply(v.terminal.mode, isDark)
}

// ApplyColorPreferences updates the active theme tokens and terminal surface
// cache for the given dark mode and OS accessibility/accent preferences.
func (v *View) ApplyColorPreferences(isDark bool, preferences SystemThemePreferences) {
	preset, accent, err := ResolveAccentPreference(v.prefs.Accent, preferences.Accent)
	if err != nil {
		preset = theme.AccentBlue
	}
	opaque := preferences.ReduceTransparency || !v.prefs.Translucency
	apply := func(t *theme.Theme) *theme.Theme {
		if preset == "" {
			t = theme.WithAccent(t, accent)
		} else {
			t = theme.WithAccentPreset(t, preset)
		}
		return theme.WithSurfacePreferences(t, preferences.HighContrast, opaque)
	}
	light, dark := apply(theme.Light()), apply(theme.Dark())
	if v.surfaces != nil {
		v.surfaces.SetSchemes(light, dark)
	}
	if isDark {
		theme.Set(dark)
	} else {
		theme.Set(light)
	}
}

// ResolveAccentPreference resolves a saved accent string ("system", legacy hex
// preset, or custom hex color) against the OS accent color.
func ResolveAccentPreference(value string, systemColor color.NRGBA) (theme.AccentPreset, color.NRGBA, error) {
	ink := systemColor
	if value != systemAccent {
		if option := savedAccentOption(value); option != nil {
			return option.preset, color.NRGBA{}, nil
		}
		var err error
		ink, err = termtheme.ParseColor(value)
		if err != nil {
			return "", color.NRGBA{}, err
		}
	}
	if ink.A == 0 {
		return theme.AccentBlue, color.NRGBA{}, nil
	}
	return "", ink, nil
}

func savedAccentOption(value string) *appAccentOption {
	for index := range appAccentOptions {
		option := &appAccentOptions[index]
		if strings.EqualFold(value, option.legacy) {
			return option
		}
	}
	return nil
}

// AccentName returns the localized display name of the currently selected accent.
func (v *View) AccentName() string {
	if v.prefs.Accent == systemAccent {
		return locales.T("settingsLanguageSystem")
	}
	if option := savedAccentOption(v.prefs.Accent); option != nil {
		return option.label()
	}
	return v.prefs.Accent
}

func (v *View) setBackgroundPreferences(closeAction string, showTray, cmdQBackground bool) {
	previousClose, previousTray, previousCmdQ := v.prefs.WindowClose, v.prefs.ShowTray, v.prefs.CmdQBackground
	v.prefs.WindowClose, v.prefs.CmdQBackground = closeAction, cmdQBackground
	if v.prefs.BackgroundEnabled() {
		showTray = true
	}
	v.prefs.ShowTray = showTray
	if v.deps.ApplyBackgroundPrefs != nil {
		if err := v.deps.ApplyBackgroundPrefs(v.prefs.Clone()); err != nil {
			v.prefs.WindowClose, v.prefs.ShowTray, v.prefs.CmdQBackground = previousClose, previousTray, previousCmdQ
			v.persistenceNotice(locales.Fn("messageUnableToCreateTrayIcon"), err)
			return
		}
	}
	if err := v.commitPreferences(); err != nil {
		v.prefs.WindowClose, v.prefs.ShowTray, v.prefs.CmdQBackground = previousClose, previousTray, previousCmdQ
		v.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
		v.invalidate()
	}
}
