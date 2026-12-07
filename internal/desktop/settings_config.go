package desktop

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/assets"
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
	updateMirrorDraft              string
	updateMirrorLoaded             bool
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
		WindowClose: "quit", ShowTray: true,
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
		return locales.Errf("messageReadSettings", err)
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
		return locales.Err("messageInvalidInterfaceLanguage")
	}
	if p.Keymap == nil || p.ModalAdvancedOpen == nil {
		return locales.Err("messageSettingsMapsCannotBeNull")
	}
	if p.Version != 1 {
		return locales.Errf("messageUnsupportedSettingsVersion", p.Version)
	}
	if !slices.Contains([]string{"light", "dark", "system"}, p.AppTheme) {
		return locales.Err("messageInvalidAppTheme")
	}
	if !slices.Contains([]string{"system", "on", "off"}, p.ReduceMotion) {
		return locales.Err("messageInvalidReducedMotionSetting")
	}
	if !slices.Contains([]string{"keep", "closeWindow", "quit"}, p.LastTabClose) {
		return locales.Err("messageInvalidTabCloseSetting")
	}
	if !slices.Contains([]string{"quit", "background"}, p.WindowClose) {
		return locales.Err("messageInvalidWindowCloseSetting")
	}
	if !slices.Contains([]string{"stable", "preview"}, p.UpdateChannel) {
		return locales.Err("messageInvalidUpdateChannel")
	}
	if _, err := validateUpdateMirror(p.UpdateMirror); err != nil {
		return err
	}
	if p.backgroundEnabled() && !p.ShowTray {
		return locales.Err("messageBackgroundRunningRequiresTrayIcon")
	}
	if !slices.Contains([]string{"ask", "overwrite", "skip", "rename"}, p.ConflictPolicy) {
		return locales.Err("messageInvalidFileConflictSetting")
	}
	if !slices.Contains([]string{"scheme", "card"}, p.TermBackground) {
		return locales.Err("messageInvalidTerminalBackgroundSource")
	}
	hasTheme := func(name string) bool {
		_, imported := importedThemes[name]
		return imported || termtheme.IsBundled(name)
	}
	if p.TermMode != "follow" {
		name, ok := strings.CutPrefix(p.TermMode, "fixed:")
		if !ok {
			return locales.Err("messageInvalidTerminalColorSchemeMode")
		}
		if !hasTheme(name) {
			return locales.Err("messageTheTerminalColorSchemeDoesNotExist")
		}
	}
	for _, name := range []string{p.TermFollowLight, p.TermFollowDark} {
		if !hasTheme(name) {
			return locales.Err("messageTheLightOrDarkTerminalColorSchemeDoesNotExist")
		}
	}
	if p.TransferParallel < 1 || p.TransferParallel > 8 {
		return locales.Err("messageConcurrentTransfersMustBeBetweenAnd")
	}
	if _, _, err := resolveAccentPreference(p.Accent, color.NRGBA{}); err != nil {
		return locales.Errf("messageInvalidAccentColor", err)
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
				return locales.Errf("messageInvalidShortcut", binding)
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
		a.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
		return
	}
	a.persist(func() error { return a.store.SaveSetting(a.ctx, "preferences", data) }, func(err error) {
		if err != nil {
			a.settingsUI.notice = locales.ErrorText(err)
			a.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
		}
	})
}

func (a *app) preferencesData() ([]byte, error) {
	if a.store == nil {
		return nil, nil
	}
	if a.prefsLoadErr != nil {
		return nil, locales.Errf("messageTheOriginalSettingsCouldNotBeReadOverwritingBlocked", a.prefsLoadErr)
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

type shortcutAction struct{ id, label, group, binding string }

func defaultShortcutActions() []shortcutAction {
	return []shortcutAction{
		{"session.new", locales.T("messageNewSession"), locales.T("messageSessions"), "Cmd+N"},
		{"tab.close", locales.T("messageClosePaneOrTab"), locales.T("messageSessions"), "Cmd+W"},
		{"tab.reopen", locales.T("messageReopenClosedTab"), locales.T("messageSessions"), "Cmd+Shift+T"},
		{"session.reconnect", locales.T("messageReconnectCurrentSession"), locales.T("messageSessions"), "Cmd+Shift+R"},
		{"tab.select.1", locales.T("messageSelectPaneOrTab"), locales.T("messageSessions"), "Cmd+1"},
		{"tab.select.2", locales.T("messageSelectPaneOrTab2"), locales.T("messageSessions"), "Cmd+2"},
		{"tab.select.3", locales.T("messageSelectPaneOrTab3"), locales.T("messageSessions"), "Cmd+3"},
		{"tab.select.4", locales.T("messageSelectPaneOrTab4"), locales.T("messageSessions"), "Cmd+4"},
		{"tab.prev", locales.T("messagePreviousPaneOrTab"), locales.T("messageSessions"), "Cmd+["},
		{"tab.next", locales.T("messageNextPaneOrTab"), locales.T("messageSessions"), "Cmd+]"},
		{"sidebar.toggle", locales.T("messageToggleSidebar"), locales.T("messageView2"), "Cmd+\\"},
		{"mode.terminal", locales.T("messageTerminalMode"), locales.T("messageView2"), "Cmd+Alt+1"},
		{"mode.files", locales.T("messageFileTransferMode"), locales.T("messageView2"), "Cmd+Alt+2"},
		{"pane.split", locales.T("messageSplitPane"), locales.T("messageView2"), "Cmd+D"},
		{"host.search", locales.T("messageSearchCurrentPage"), locales.T("messageSearch"), "Cmd+F"},
		{"app.settings", locales.T("settingsTitle"), locales.T("messageApp"), "Cmd+,"},
	}
}

func (a *app) shortcutBinding(id string) string {
	if binding, ok := a.prefs.Keymap[id]; ok {
		return binding
	}
	for _, action := range defaultShortcutActions() {
		if action.id == id {
			return action.binding
		}
	}
	return ""
}

func (a *app) shortcutSettings(c *ui.Context) {
	var groups []string
	actions := map[string][]shortcutAction{}
	for _, action := range defaultShortcutActions() {
		if !a.settingMatches(action.label, action.group+locales.T("messageKeyboardShortcuts")) {
			continue
		}
		if _, ok := actions[action.group]; !ok {
			groups = append(groups, action.group)
		}
		actions[action.group] = append(actions[action.group], action)
	}
	if len(groups) == 0 {
		return
	}
	ui.Row(c).Key("shortcut-toolbar").FillWidth().Justify(ui.End).Children(func() {
		uikit.Button(c, locales.T("messageResetAll"), uikit.ButtonProps{Disabled: len(a.prefs.Keymap) == 0}).OnClick(func() {
			a.prefs.Keymap = map[string]string{}
			a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
			a.preferencesChanged()
		})
	})
	for _, group := range groups {
		help := ""
		if group == locales.T("messageSessions") {
			help = locales.T("messageWithMultipleSshPanesSwitchPanesWithOnePaneOrInFileTransfer")
		}
		uikit.SettingsGroup(c, uikit.SettingsGroupProps{Key: group, Title: group, Help: help}, func() {
			for index, action := range actions[group] {
				a.shortcutRow(c, action, index > 0)
			}
		})
	}
}

func (a *app) shortcutRow(c *ui.Context, action shortcutAction, divider bool) {
	t := theme.Current()

	row := ui.Column(c).Key(action.id).FillWidth()
	// Recording ends once the focus leaves the row: a click elsewhere moves it
	// or clears it. The row holds the conflict's Replace button too.
	if a.settingsUI.recording == action.id && !row.FocusWithin() {
		a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
	}
	recording := a.settingsUI.recording == action.id
	conflict := ""
	if recording && a.settingsUI.conflictAction != "" {
		index := slices.IndexFunc(defaultShortcutActions(), func(v shortcutAction) bool { return v.id == a.settingsUI.conflictAction })
		if index >= 0 {
			conflict = fmt.Sprintf(locales.T("messageConflictsWith"), defaultShortcutActions()[index].label)
		}
	}
	binding := a.shortcutBinding(action.id)
	row.Children(func() {
		uikit.SettingsRow(c, uikit.SettingsRowProps{
			Gap: 16, Divider: divider,
			Text: func() {
				a.settingsText(c, action.label, uikit.TextProps{}, t.Font.Size.BodyLg)
				if conflict == "" {
					return
				}
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					uikit.FieldMessage(c, conflict, uikit.FieldMessageProps{Tone: uikit.ToneDanger}).Grow(1)
					uikit.Button(c, locales.T("messageReplace"), uikit.ButtonProps{Size: uikit.SizeSm}).OnClick(func() {
						a.prefs.Keymap[a.settingsUI.conflictAction] = ""
						a.storeShortcut(action.id, a.settingsUI.pendingBinding)
					})
				})
			},
			Control: func() {
				ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
					a.shortcutField(c, action, binding, recording, conflict)
					size := t.Size.ControlSm
					if binding == action.binding {
						ui.Box(c).Size(size, size)
						return
					}
					uikit.IconButton(c, uikit.IconRetry, uikit.IconButtonProps{Key: "reset", Label: locales.T("messageReset"), Size: uikit.SizeSm}).
						Label(locales.T("messageReset2") + action.label).OnClick(func() { a.storeShortcut(action.id, action.binding) })
				})
			},
		})
	})
}

func (a *app) shortcutField(c *ui.Context, action shortcutAction, binding string, recording bool, conflict string) {
	props := uikit.ShortcutFieldProps{Label: action.label + " " + locales.T("messageKeyboardShortcuts"), Recording: recording, Error: conflict}
	switch {
	case conflict != "":
		props.Keys = uikit.ShortcutKeys(a.settingsUI.pendingBinding)
	case recording:
		props.Text = locales.T("messagePressANewShortcut")
	case binding == "":
		props.Text = locales.T("messageUnassigned")
	default:
		props.Keys = uikit.ShortcutKeys(binding)
	}
	field := uikit.ShortcutField(c.Key("binding"), props)
	if field.Clicked() {
		a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = action.id, "", ""
		// Take the focus once; the row checks it in later frames.
		field.Focus()
	}
	if !recording {
		return
	}
	field.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown {
			return false
		}
		if ev.Key == ui.KeyEscape {
			a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
			return true
		}
		if ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete {
			a.storeShortcut(action.id, "")
			return true
		}
		binding, ok := keyToBinding(ev.Mods, ev.Key)
		if !ok {
			return true
		}
		a.storeShortcut(action.id, binding)
		return true
	})
}

func (a *app) storeShortcut(id, binding string) {
	if binding != "" {
		for _, candidate := range defaultShortcutActions() {
			if candidate.id != id && a.shortcutBinding(candidate.id) == binding {
				a.settingsUI.recording = id
				a.settingsUI.pendingBinding = binding
				a.settingsUI.conflictAction = candidate.id
				return
			}
		}
	}
	for _, action := range defaultShortcutActions() {
		if action.id == id && binding == action.binding {
			delete(a.prefs.Keymap, id)
			a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
			a.preferencesChanged()
			return
		}
	}
	a.prefs.Keymap[id] = binding
	a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
	a.preferencesChanged()
}

var shortcutKeys = map[string]ui.Key{
	"Enter": ui.KeyEnter, "Space": ui.KeySpace, "Tab": ui.KeyTab, "Backspace": ui.KeyBackspace, "Delete": ui.KeyDelete,
	"Left": ui.KeyLeft, "Right": ui.KeyRight, "Up": ui.KeyUp, "Down": ui.KeyDown,
	"[": ui.KeyBracketLeft, "]": ui.KeyBracketRight, "\\": ui.KeyBackslash, ",": ui.KeyComma, ".": ui.KeyPeriod, "/": ui.KeySlash,
	"-": ui.KeyMinus, "=": ui.KeyEqual, ";": ui.KeySemicolon, "'": ui.KeyQuote, "`": ui.KeyBackquote,
	"0": ui.Key0, "1": ui.Key1, "2": ui.Key2, "3": ui.Key3, "4": ui.Key4, "5": ui.Key5, "6": ui.Key6, "7": ui.Key7, "8": ui.Key8, "9": ui.Key9,
	"A": ui.KeyA, "B": ui.KeyB, "C": ui.KeyC, "D": ui.KeyD, "E": ui.KeyE, "F": ui.KeyF, "G": ui.KeyG, "H": ui.KeyH, "I": ui.KeyI, "J": ui.KeyJ, "K": ui.KeyK, "L": ui.KeyL, "M": ui.KeyM, "N": ui.KeyN, "O": ui.KeyO, "P": ui.KeyP, "Q": ui.KeyQ, "R": ui.KeyR, "S": ui.KeyS, "T": ui.KeyT, "U": ui.KeyU, "V": ui.KeyV, "W": ui.KeyW, "X": ui.KeyX, "Y": ui.KeyY, "Z": ui.KeyZ,
	"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4, "F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8, "F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
}

func bindingToKey(binding string) (ui.Modifiers, ui.Key, bool) {
	parts := strings.Split(binding, "+")
	var mods ui.Modifiers
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "Cmd":
			mods |= ui.Cmd
		case "Ctrl":
			mods |= ui.Ctrl
		case "Alt":
			mods |= ui.Alt
		case "Shift":
			mods |= ui.Shift
		case "Super":
			mods |= ui.Super
		default:
			return 0, 0, false
		}
	}
	key, ok := shortcutKeys[parts[len(parts)-1]]
	return mods, key, ok
}

func keyToBinding(mods ui.Modifiers, key ui.Key) (string, bool) {
	label := ""
	for text, candidate := range shortcutKeys {
		if candidate == key {
			label = text
			break
		}
	}
	if label == "" {
		return "", false
	}
	hasNonShiftMod := mods&(ui.Cmd|ui.Ctrl|ui.Super|ui.Alt) != 0
	isFunctionKey := key >= ui.KeyF1 && key <= ui.KeyF12
	if !hasNonShiftMod && !isFunctionKey {
		return "", false
	}
	var parts []string
	if mods&ui.Cmd != 0 {
		parts = append(parts, "Cmd")
		mods &^= ui.Cmd
	}
	if mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Super != 0 {
		parts = append(parts, "Super")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	return strings.Join(append(parts, label), "+"), true
}

func shortcutDisplay(binding string) string {
	return uikit.ShortcutDisplay(binding)
}

func (a *app) importedThemeUse(name string) string {
	if name == a.terminal.followLight || name == a.terminal.followDark {
		return locales.T("messageUsedByTheLightOrDarkSchemeSlot")
	}
	if a.terminal.mode.Kind == termtheme.FixedScheme && a.terminal.mode.Name == name {
		return locales.T("messageUsedByTheGlobalTerminal")
	}
	for _, h := range a.hosts {
		if h.session.SSH != nil && termtheme.ParseMode(h.session.SSH.TermScheme) == termtheme.Fixed(name) {
			return locales.T("messageUsedByASavedSession")
		}
	}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			if session.config.SSH != nil && termtheme.ParseMode(session.config.SSH.TermScheme) == termtheme.Fixed(name) {
				return locales.T("messageUsedByAnOpenSession")
			}
		}
	}
	for _, closed := range a.closedTabs {
		if options := closed.endpoint.session.SSH; options != nil && termtheme.ParseMode(options.TermScheme) == termtheme.Fixed(name) {
			return locales.T("messageUsedByARecoverableSession")
		}
	}
	for _, group := range a.runtimeSSHGroups() {
		if options := group.endpoint.session.SSH; options != nil && termtheme.ParseMode(options.TermScheme) == termtheme.Fixed(name) {
			return locales.T("messageUsedByAConnectionSnapshot")
		}
		for _, step := range group.plan.steps {
			if options := step.endpoint.session.SSH; options != nil && termtheme.ParseMode(options.TermScheme) == termtheme.Fixed(name) {
				return locales.T("messageUsedByAConnectionSnapshot")
			}
		}
	}

	return ""
}

func (a *app) importedThemeMenu(c *ui.Context, name string) func(*ui.Menu) {
	return func(menu *ui.Menu) {
		reason := a.importedThemeUse(name)
		label := locales.T("messageDeleteScheme")
		if reason != "" {
			label = locales.Named("commonNameWithReason", "name", label, "reason", reason)
		}
		if menu.Item(label).Disabled(reason != "").Chosen() {
			if err := a.deleteImportedTheme(name); err != nil {
				uikit.Toast(
					c,
					uikit.ToastProps{Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToDeleteColorScheme"), Detail: locales.ErrorText(err)},
				)
			}
		}
	}
}

func (a *app) deleteImportedTheme(name string) error {
	if a.terminal.importing {
		return locales.Err("messageProcessingColorScheme")
	}
	if termtheme.IsBundled(name) {
		return locales.Err("messageBuiltInSchemesCannotBeDeleted")
	}
	if reason := a.importedThemeUse(name); reason != "" {
		return errors.New(reason)
	}
	_, ok := a.terminal.imported[name]
	if !ok {
		return locales.Errf("messageColorSchemeFileNotFound", name)
	}
	a.terminal.importing = true
	a.persist(func() error { return a.store.DeleteTheme(a.ctx, name) }, func(err error) {
		a.terminal.importing = false
		if err == nil {
			err = termtheme.Unregister(name)
		}
		if err != nil {
			a.persistenceNotice(locales.Fn("messageUnableToDeleteColorScheme"), err)
			return
		}
		delete(a.terminal.imported, name)
	})
	return nil
}

func settingsSchemeOptions(c *ui.Context, names []string) []uikit.Option[string] {
	t := theme.Current()
	options := make([]uikit.Option[string], 0, len(names))
	for _, name := range names {
		scheme, ok := termtheme.Lookup(name)
		if !ok {
			continue
		}
		background := uikit.Color(scheme.Background)
		options = append(options, uikit.Option[string]{Value: name, Label: name, Leading: func() {
			ui.Box(c).Size(t.Size.IconSm, t.Size.IconSm).Radius(t.Radius.Chip).
				Background(background).Border(t.Size.Hairline, uikit.Color(t.Color.Border.Field)).PassThrough()
		}})
	}
	return options
}

//go:embed licenses/*.txt
var bundledLicenses embed.FS

func bundledLicense(file string) string {
	data, err := bundledLicenses.ReadFile("licenses/" + file + ".txt")
	if err != nil {
		panic(err)
	}
	return string(data)
}

var burrowIcon = func() *ui.Bitmap {
	bitmap, err := ui.DecodeBitmap(assets.IconPNG)
	if err != nil {
		panic(err)
	}
	return bitmap
}()

var dependencyNotices = []struct {
	name          locales.Text
	license, text string
}{
	{locales.Raw("MyGo"), "MIT", bundledLicense("mygo")},
	{locales.Raw("WireGuard / gVisor netstack"), "MIT / Apache-2.0", bundledLicense("wireguard")},
	{locales.Key("messageGhosttyVtAndNativeDependencies"), "MIT / Apache-2.0 / BSD-3-Clause / Unicode-3.0", bundledLicense("ghostty")},
	{locales.Key("messagePkgSftpAndKrFs"), "BSD-2-Clause / BSD-3-Clause", bundledLicense("sftp")},
	{locales.Key("messageGoStandardLibraryGolangOrgXSys"), "BSD-3-Clause", bundledLicense("go")},
	{locales.Key("messageModerncSqliteAndRuntimeDependencies"), "BSD / MIT", bundledLicense("sqlite")},
	{locales.Key("messageMcpGoSdkAndRuntimeDependencies"), "Apache-2.0 / MIT / BSD-3-Clause", bundledLicense("mcp")},
	{locales.Raw("Lucide Icons " + uikit.LucideVersion), "ISC / MIT", uikit.LucideLicense},
	{locales.Raw("Radix Colors 3.0.0"), "MIT", bundledLicense("radix-colors")},
	{locales.Key("messageSimpleIconsOperatingSystemLogos"), "CC0-1.0", bundledLicense("simple-icons")},
	{locales.Raw("age"), "BSD-3-Clause", bundledLicense("age")},
	{locales.Raw("golang.org/x/crypto / x/mod / filippo.io/hpke"), "BSD-3-Clause", bundledLicense("x-crypto")},
	{locales.Raw("go-winio"), "MIT", bundledLicense("go-winio")},
	{locales.Raw("PureGo"), "Apache-2.0", bundledLicense("purego")},
	{locales.Raw("go-text/typesetting"), "Unlicense / BSD-3-Clause", bundledLicense("go-text")},
	{locales.Raw("golang.org/x/image"), "BSD-3-Clause", bundledLicense("x-image")},
	{locales.Raw("golang.org/x/net"), "BSD-3-Clause", bundledLicense("x-net")},
	{locales.Raw("golang.org/x/text"), "BSD-3-Clause", bundledLicense("x-text")},
	{locales.Raw("mvdan.cc/sh"), "BSD-3-Clause", bundledLicense("mvdan-sh")},
	{locales.Raw("Catppuccin / Dracula / Nord"), "MIT", termtheme.Licenses},
	{locales.Raw("JetBrains Mono"), "SIL Open Font License 1.1", bundledLicense("jetbrains-mono")},
}

func (a *app) aboutSettings(c *ui.Context) {
	t := theme.Current()
	if a.settingMatches(locales.T("aboutTitle"), locales.T("messageBurrowVersion")) {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(16).Children(func() {
			ui.Image(c, burrowIcon).Size(t.Size.ModalIconTile*2, t.Size.ModalIconTile*2)
			uikit.Text(c, "Burrow", uikit.TextProps{Style: uikit.TextTitle})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, appVersion(), uikit.TextProps{Tone: uikit.ToneSecondary})
				uikit.Button(c, locales.T("commonCopy"), uikit.ButtonProps{}).OnClick(func() {
					if err := mygo.Clipboard.Write(transfer.TextData("Burrow " + appVersion())); err != nil {
						a.settingsUI.notice = locales.ErrorText(err)
						return
					}
					uikit.Toast(c, uikit.ToastProps{
						ID: "about-version-copied", Tone: uikit.ToneSuccess, Title: locales.Key("messageCopied"),
					})
				})
			})
		})
	}
	projectURL := updateGitHub + updateRepository
	a.settingsGroup(c, "AboutProject", locales.T("aboutProject"), "", []settingField{
		{"AboutProject", locales.T("aboutProject"), projectURL, "", func() {
			uikit.Button(c, locales.T("aboutOpenInBrowser"), uikit.ButtonProps{}).OnClick(func() {
				a.sshWorkers.Go(func() {
					if err := mygo.Shell.OpenExternal(projectURL); err != nil {
						mygo.RunOnMain(func() {
							a.settingsUI.notice = locales.ErrorText(err)
							if a.window != nil {
								a.window.Invalidate()
							}
						})
					}
				})
			})
			uikit.Button(c, locales.T("messageCopyAddress"), uikit.ButtonProps{}).OnClick(func() {
				if err := mygo.Clipboard.Write(transfer.TextData(projectURL)); err != nil {
					a.settingsUI.notice = locales.ErrorText(err)
					return
				}
				uikit.Toast(c, uikit.ToastProps{
					ID: "about-project-copied", Tone: uikit.ToneSuccess, Title: locales.Key("messageCopied"),
				})
			})
		}},
	})
	a.updateSettings(c)
	fields := make([]settingField, 0, len(dependencyNotices))
	for index, notice := range dependencyNotices {
		name := notice.name.String()
		fields = append(fields, settingField{index, name, notice.license, "", func() {
			anchor := uikit.Button(c, locales.T("messageView"), uikit.ButtonProps{}).OnClick(func() { a.settingsUI.license = index + 1 })
			open := a.settingsUI.license == index+1
			var viewer ui.Element
			var scroll *ui.ScrollState
			panel := uikit.Popover(c, anchor, &open, uikit.PopoverProps{
				Width: t.Size.SettingsContent * 3 / 4, Label: name + " · " + notice.license,
				Motion: a.motion(c),
			}, func() {
				uikit.Text(c, name+" · "+notice.license, uikit.TextProps{Style: uikit.TextBodyStrong}).FontWeight(t.Font.Weight.Semibold)
				viewer = ui.Scroll(c).FillWidth().MaxHeight(t.Size.SettingsContent / 3)
				scroll = ui.Local(viewer, "uikit.license.scroll", func() ui.ScrollState { return ui.ScrollState{} })
				viewer.TrackScroll(scroll).Children(func() {
					uikit.Text(c, notice.text, uikit.TextProps{Style: uikit.TextMono}).Selectable()
				})
			}).MaxHeight(t.Size.SettingsContent / 2)
			if viewer.ID() != 0 {
				uikit.Scrollbars(c, panel, viewer, scroll, uikit.ScrollbarProps{Label: locales.T("messageLicenseTextScrollbar")})
			}
			if !open && a.settingsUI.license == index+1 {
				a.settingsUI.license = 0
			}
		}})
	}
	a.settingsGroup(c, "MessageOpenSourceLicenses", locales.T("messageOpenSourceLicenses"), "", fields)
}
