package desktop

import (
	"encoding/json"
	"image/color"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type appPreferences struct {
	Version              int               `json:"version"`
	Locale               string            `json:"locale"`
	RestoreSessions      bool              `json:"restoreSessions"`
	LastTabClose         string            `json:"lastTabClose"`
	WindowClose          string            `json:"windowClose"`
	CmdQBackground       bool              `json:"cmdQBackground"`
	HideDockInBackground bool              `json:"hideDockInBackground"`
	ShowTray             bool              `json:"showTray"`
	ConfirmCloseActive   bool              `json:"confirmCloseActive"`
	ShowAgentSessions    bool              `json:"showAgentSessions"`
	UpdateChannel        string            `json:"updateChannel"`
	UpdateSystemProxy    bool              `json:"updateSystemProxy"`
	UpdateMirror         string            `json:"updateMirror"`
	AppTheme             string            `json:"appTheme"`
	Accent               string            `json:"accent"`
	ReduceMotion         string            `json:"reduceMotion"`
	Translucency         bool              `json:"translucency"`
	TermMode             string            `json:"termMode"`
	TermFollowLight      string            `json:"termFollowLight"`
	TermFollowDark       string            `json:"termFollowDark"`
	TermBackground       string            `json:"termBackground"`
	Term                 termtheme.Prefs   `json:"term"`
	LineHeightEdited     bool              `json:"lineHeightEdited"`
	DefaultLocalDir      string            `json:"defaultLocalDir"`
	TransferParallel     int               `json:"transferParallel"`
	ConflictPolicy       string            `json:"conflictPolicy"`
	Keymap               map[string]string `json:"keymap"`
	LastSettingsTab      string            `json:"lastSettingsTab"`
	ModalAdvancedOpen    map[string]bool   `json:"modalAdvancedOpen"`
}

type preferenceSaveState struct {
	dirty   bool
	dirtyAt time.Time
}

func (s *preferenceSaveState) ready(c *ui.Context) bool {
	if !s.dirty {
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
	return true
}

type settingsState struct {
	open          bool
	returnSection section
	previousFocus ui.Handle
	search        ui.Handle
	query         string

	scroll                         [7]ui.ScrollState
	notice                         locales.Text
	allSchemes                     bool
	recording                      string
	pendingBinding, conflictAction string
	license                        int
}

func (s *settingsState) reset() {
	clean := settingsState{
		search: s.search,
	}
	for index := range s.scroll {
		clean.scroll[index].Handle = s.scroll[index].Handle
	}
	// MyGo keeps handle bindings for the window's lifetime. Reuse those bindings
	// while releasing page data and callbacks.
	*s = clean
}

func defaultAppPreferences(terminal terminalSettingsState) appPreferences {
	return appPreferences{
		Version: 1, RestoreSessions: true, LastTabClose: "keep", ConfirmCloseActive: true,
		WindowClose: "quit", ShowTray: true, ShowAgentSessions: true,
		UpdateChannel: "preview", UpdateSystemProxy: true,
		AppTheme: "system", Accent: appAccentOptions[0].legacy, ReduceMotion: "system", Translucency: true,
		TermMode: terminal.mode.String(), TermFollowLight: terminal.followLight,
		TermFollowDark: terminal.followDark, TermBackground: terminal.prefs.Background.String(),
		Term: terminal.prefs, DefaultLocalDir: "~", TransferParallel: 3,
		ConflictPolicy: "ask", Keymap: map[string]string{},
		LastSettingsTab: "terminal", ModalAdvancedOpen: map[string]bool{},
	}
}

func (a *app) readAppPreferences() (appPreferences, error) {
	prefs := defaultAppPreferences(a.terminal)
	prefs.Term.FontFamily = slices.Clone(prefs.Term.FontFamily)
	var data []byte
	found, err := a.store.ReadSetting(a.ctx, "preferences", &data)
	if err != nil || !found {
		return prefs, err
	}
	if err := json.Unmarshal(data, &prefs); err != nil {
		return prefs, err
	}
	return prefs, prefs.validate(a.terminal.imported)
}

func (a *app) loadAppPreferences() error {
	a.appearance = 2
	prefs, err := a.readAppPreferences()
	if err != nil {
		a.prefs = defaultAppPreferences(a.terminal)
		a.prefsLoadErr = err
		return locales.Errorf(locales.MessageReadSettings, err)
	}
	a.prefs = prefs
	a.settingsCategory = slices.IndexFunc(settingsCategories()[:], func(v settingsCategory) bool { return v.id == a.prefs.LastSettingsTab })
	if a.settingsCategory < 0 {
		a.settingsCategory = 2
	}
	a.terminal.mode = termtheme.ParseMode(a.prefs.TermMode)
	a.terminal.followLight, a.terminal.followDark = a.prefs.TermFollowLight, a.prefs.TermFollowDark
	a.terminal.prefs = a.prefs.Term
	a.terminal.prefs.Background = termtheme.ParseBackgroundSource(a.prefs.TermBackground)
	a.applyTerminalSettings()
	a.appearance = slices.Index([]string{"light", "dark", "system"}, a.prefs.AppTheme)
	if os.Getenv("MYGO_LOCALE") == "" {
		mygo.App.SetLocale(a.prefs.Locale)
	}
	// Font enumeration can take tens of milliseconds on the first call.
	go terminalFontOptions()
	return nil
}

func (p appPreferences) backgroundEnabled() bool {
	return p.WindowClose == "background" || runtime.GOOS == "darwin" && p.CmdQBackground
}

func (p appPreferences) validate(importedThemes map[string]string) error {
	if p.Locale != "" && !slices.Contains(mygo.App.Languages(), p.Locale) {
		return locales.NewError(locales.MessageInvalidInterfaceLanguage)
	}
	if p.Keymap == nil || p.ModalAdvancedOpen == nil {
		return locales.NewError(locales.MessageSettingsMapsCannotBeNull)
	}
	if p.Version != 1 {
		return locales.Errorf(locales.MessageUnsupportedSettingsVersion, p.Version)
	}
	if !slices.Contains([]string{"light", "dark", "system"}, p.AppTheme) {
		return locales.NewError(locales.MessageInvalidAppTheme)
	}
	if !slices.Contains([]string{"system", "on", "off"}, p.ReduceMotion) {
		return locales.NewError(locales.MessageInvalidReducedMotionSetting)
	}
	if !slices.Contains([]string{"keep", "closeWindow", "quit"}, p.LastTabClose) {
		return locales.NewError(locales.MessageInvalidTabCloseSetting)
	}
	if !slices.Contains([]string{"quit", "background"}, p.WindowClose) {
		return locales.NewError(locales.MessageInvalidWindowCloseSetting)
	}
	if !slices.Contains([]string{"stable", "preview"}, p.UpdateChannel) {
		return locales.NewError(locales.MessageInvalidUpdateChannel)
	}
	if p.backgroundEnabled() && !p.ShowTray {
		return locales.NewError(locales.MessageBackgroundRunningRequiresTrayIcon)
	}
	if !slices.Contains([]string{"ask", "overwrite", "skip", "rename"}, p.ConflictPolicy) {
		return locales.NewError(locales.MessageInvalidFileConflictSetting)
	}
	if !slices.Contains([]string{"scheme", "card"}, p.TermBackground) {
		return locales.NewError(locales.MessageInvalidTerminalBackgroundSource)
	}
	hasTheme := func(name string) bool {
		_, imported := importedThemes[name]
		return imported || termtheme.IsBundled(name)
	}
	if p.TermMode != "follow" {
		name, ok := strings.CutPrefix(p.TermMode, "fixed:")
		if !ok {
			return locales.NewError(locales.MessageInvalidTerminalColorSchemeMode)
		}
		if !hasTheme(name) {
			return locales.NewError(locales.MessageTheTerminalColorSchemeDoesNotExist)
		}
	}
	for _, name := range []string{p.TermFollowLight, p.TermFollowDark} {
		if !hasTheme(name) {
			return locales.NewError(locales.MessageTheLightOrDarkTerminalColorSchemeDoesNotExist)
		}
	}
	if p.TransferParallel < 1 || p.TransferParallel > 8 {
		return locales.NewError(locales.MessageConcurrentTransfersMustBeBetweenAnd)
	}
	if _, _, err := resolveAccentPreference(p.Accent, color.NRGBA{}); err != nil {
		return locales.Errorf(locales.MessageInvalidAccentColor, err)
	}
	cfg := terminalConfig{
		FontFamily: p.Term.FontFamily, FontSize: p.Term.FontSize,
		LineHeight: p.Term.LineHeight, CursorShape: p.Term.CursorShape,
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	for _, binding := range p.Keymap {
		if binding != "" {
			if _, _, ok := bindingToKey(binding); !ok {
				return locales.Errorf(locales.MessageInvalidShortcut, binding)
			}
		}
	}
	return nil
}

func (a *app) preferencesChanged() {
	a.syncWindowMaterial()
	a.prefsSave = preferenceSaveState{dirty: true}
	if a.window != nil {
		a.window.Invalidate()
	}
}

func (a *app) tickPreferences(c *ui.Context) {
	if !a.prefsSave.ready(c) {
		return
	}
	data, err := a.preferencesData()
	if err != nil {
		a.persistenceNotice(locales.MessageUnableToSaveSettings, err)
		return
	}
	a.persist(func() error { return a.store.SaveSetting(a.ctx, "preferences", data) }, func(err error) {
		if err != nil {
			a.settingsUI.notice = locales.ErrorText(err)
			a.persistenceNotice(locales.MessageUnableToSaveSettings, err)
		}
	})
}

func (a *app) preferencesData() ([]byte, error) {
	if a.store == nil {
		return nil, nil
	}
	if a.prefsLoadErr != nil {
		return nil, locales.Errorf(locales.MessageTheOriginalSettingsCouldNotBeReadOverwritingBlocked, a.prefsLoadErr)
	}
	a.prefs.TermMode = a.terminal.mode.String()
	a.prefs.TermFollowLight, a.prefs.TermFollowDark = a.terminal.followLight, a.terminal.followDark
	a.prefs.TermBackground = a.terminal.prefs.Background.String()
	a.prefs.Term = a.terminal.prefs
	if err := a.prefs.validate(a.terminal.imported); err != nil {
		return nil, err
	}
	data, err := json.Marshal(a.prefs)
	if err != nil {
		return nil, err
	}
	return data, nil
}
func (a *app) reduceMotion(c *ui.Context) bool {
	return uikit.Reduced(c, a.prefs.ReduceMotion)
}

func (a *app) syncAppearance() {
	dark := mygo.Theme.IsDark()
	preferences := mygo.Theme.Preferences()
	a.reduceTransparency = preferences.ReduceTransparency
	a.applyColorPreferences(dark, preferences)
	termtheme.Apply(a.terminal.mode, dark)
	a.syncWindowMaterial()
}

func (a *app) applyColorPreferences(isDark bool, preferences mygo.ThemePreferences) {
	preset, accent, err := resolveAccentPreference(a.prefs.Accent, preferences.Accent)
	if err != nil {
		preset = theme.AccentBlue
	}
	opaque := preferences.ReduceTransparency || !a.prefs.Translucency
	apply := func(t *theme.Theme) *theme.Theme {
		if preset == "" {
			t = theme.WithAccent(t, accent)
		} else {
			t = theme.WithAccentPreset(t, preset)
		}
		return theme.WithSurfacePreferences(t, preferences.HighContrast, opaque)
	}
	light, dark := apply(theme.Light()), apply(theme.Dark())
	setTerminalSurfaces(light, dark)
	if isDark {
		theme.Set(dark)
	} else {
		theme.Set(light)
	}
}

func resolveAccentPreference(value string, systemColor color.NRGBA) (theme.AccentPreset, color.NRGBA, error) {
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

func (a *app) setAppearance(index int) {
	a.appearance = index
	a.prefs.AppTheme = []string{"light", "dark", "system"}[index]
	mygo.Theme.SetSource([]mygo.ThemeSource{mygo.ThemeLight, mygo.ThemeDark, mygo.ThemeSystem}[index])
	a.syncAppearance()
	a.preferencesChanged()
}

func (a *app) openSettings() {
	if a.settingsUI.open {
		return
	}
	if a.section == sectionGateways {
		a.cancelGatewayTest()
	}
	a.settingsUI.returnSection = a.section
	if a.section == sectionFiles {
		if session := a.currentFileSession(); session != nil {
			a.settingsUI.previousFocus = session.remote.focus
			if !a.files.activeRemote {
				a.settingsUI.previousFocus = session.local.focus
			}
		}
	} else if tab := a.currentTab(); tab != nil {
		a.settingsUI.previousFocus = tab.Focused.focus
	}
	a.clearWorkspaceGestures()
	a.settingsUI.open = true
	a.settingsUI.search.Focus()
}

func (a *app) openSettingsCategory(index int) {
	a.openSettings()
	a.selectSettingsCategory(index)
}

func (a *app) closeSettings() {
	if !a.settingsUI.open {
		return
	}
	previousFocus := a.settingsUI.previousFocus
	a.settingsUI.reset()
	previousFocus.Focus()
}

func (a *app) selectSettingsCategory(index int) {
	if index == a.settingsCategory {
		return
	}
	a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
	a.settingsCategory = index
	a.prefs.LastSettingsTab = settingsCategories()[index].id
	a.preferencesChanged()
}

func (a *app) queuePreferences() { a.preferencesChanged() }
