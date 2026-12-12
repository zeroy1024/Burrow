package settingsview

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

// ShortcutAction describes a rebindable desktop keyboard shortcut action.
type ShortcutAction struct {
	ID             string
	Label          string
	Group          string
	DefaultBinding string
}

// DefaultShortcutActions returns all built-in shortcut actions localized for
// the active language.
func DefaultShortcutActions() []ShortcutAction {
	return []ShortcutAction{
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

// ShortcutBinding returns the effective shortcut binding for action id, falling
// back to its default binding when no user override exists.
func (v *View) ShortcutBinding(id string) string {
	v.syncFromCatalog()
	if binding, ok := v.prefs.Keymap[id]; ok {
		return binding
	}
	for _, action := range DefaultShortcutActions() {
		if action.ID == id {
			return action.DefaultBinding
		}
	}
	return ""
}

// RecordingShortcut returns the action ID currently capturing a new shortcut,
// or "" when not recording.
func (v *View) RecordingShortcut() string {
	if v == nil {
		return ""
	}
	return v.recording
}

// StartShortcutRecording begins capturing a new key binding for action id.
func (v *View) StartShortcutRecording(id string) {
	if v == nil {
		return
	}
	v.recording, v.pendingBinding, v.conflictAction = id, "", ""
}

// CancelShortcutRecording discards any in-progress shortcut capture or
// unresolved conflict without modifying committed preferences.
func (v *View) CancelShortcutRecording() {
	if v == nil {
		return
	}
	v.recording, v.pendingBinding, v.conflictAction = "", "", ""
}

// PendingShortcutBinding returns the conflicting binding awaiting confirmation.
func (v *View) PendingShortcutBinding() string {
	if v == nil {
		return ""
	}
	return v.pendingBinding
}

// ConflictShortcutAction returns the action ID conflicting with PendingShortcutBinding.
func (v *View) ConflictShortcutAction() string {
	if v == nil {
		return ""
	}
	return v.conflictAction
}

// StoreShortcut validates and commits binding for action id. Invalid bindings
// and unresolved conflicts leave committed Keymap unchanged; commit errors roll
// back Keymap cleanly.
func (v *View) StoreShortcut(id, binding string) bool {
	v.syncFromCatalog()
	if binding != "" {
		if _, _, ok := BindingToKey(binding); !ok {
			return false
		}
		for _, candidate := range DefaultShortcutActions() {
			if candidate.ID != id && v.ShortcutBinding(candidate.ID) == binding {
				v.recording = id
				v.pendingBinding = binding
				v.conflictAction = candidate.ID
				return false
			}
		}
	}
	prevKeymap := maps.Clone(v.prefs.Keymap)
	if v.prefs.Keymap == nil {
		v.prefs.Keymap = map[string]string{}
	}
	isDefault := false
	for _, action := range DefaultShortcutActions() {
		if action.ID == id && binding == action.DefaultBinding {
			isDefault = true
			break
		}
	}
	if isDefault {
		delete(v.prefs.Keymap, id)
	} else {
		v.prefs.Keymap[id] = binding
	}
	if err := v.commitPreferences(); err != nil {
		v.prefs.Keymap = prevKeymap
		v.notice = locales.ErrorText(err)
		v.invalidate()
		return false
	}
	v.CancelShortcutRecording()
	return true
}

// ReplaceConflictShortcut unassigns the conflicting action and commits the
// pending binding atomically, rolling back completely if persistence validation fails.
func (v *View) ReplaceConflictShortcut() bool {
	if v.recording == "" || v.conflictAction == "" || v.pendingBinding == "" {
		return false
	}
	v.syncFromCatalog()
	targetID := v.recording
	conflictID := v.conflictAction
	binding := v.pendingBinding
	if _, _, ok := BindingToKey(binding); !ok {
		v.CancelShortcutRecording()
		return false
	}
	prevKeymap := maps.Clone(v.prefs.Keymap)
	if v.prefs.Keymap == nil {
		v.prefs.Keymap = map[string]string{}
	}
	v.prefs.Keymap[conflictID] = ""
	isDefault := false
	for _, action := range DefaultShortcutActions() {
		if action.ID == targetID && binding == action.DefaultBinding {
			isDefault = true
			break
		}
	}
	if isDefault {
		delete(v.prefs.Keymap, targetID)
	} else {
		v.prefs.Keymap[targetID] = binding
	}
	if err := v.commitPreferences(); err != nil {
		v.prefs.Keymap = prevKeymap
		v.notice = locales.ErrorText(err)
		v.invalidate()
		return false
	}
	v.CancelShortcutRecording()
	return true
}

// ResetShortcuts clears all custom shortcut overrides with rollback on error.
func (v *View) ResetShortcuts() bool {
	v.syncFromCatalog()
	prevKeymap := maps.Clone(v.prefs.Keymap)
	v.prefs.Keymap = map[string]string{}
	if err := v.commitPreferences(); err != nil {
		v.prefs.Keymap = prevKeymap
		v.notice = locales.ErrorText(err)
		v.invalidate()
		return false
	}
	v.CancelShortcutRecording()
	return true
}

func (v *View) shortcutSettings(c *ui.Context) {
	var groups []string
	actions := map[string][]ShortcutAction{}
	for _, action := range DefaultShortcutActions() {
		if !v.SettingMatches(action.Label, action.Group+locales.T("messageKeyboardShortcuts")) {
			continue
		}
		if _, ok := actions[action.Group]; !ok {
			groups = append(groups, action.Group)
		}
		actions[action.Group] = append(actions[action.Group], action)
	}
	if len(groups) == 0 {
		return
	}
	ui.Row(c).Key("shortcut-toolbar").FillWidth().Justify(ui.End).Children(func() {
		uikit.Button(c, locales.T("messageResetAll"), uikit.ButtonProps{Disabled: len(v.prefs.Keymap) == 0}).
			OnClick(func() { v.ResetShortcuts() })
	})
	for _, group := range groups {
		help := ""
		if group == locales.T("messageSessions") {
			help = locales.T("messageWithMultipleSshPanesSwitchPanesWithOnePaneOrInFileTransfer")
		}
		uikit.SettingsGroup(c, uikit.SettingsGroupProps{Key: group, Title: group, Help: help}, func() {
			for index, action := range actions[group] {
				v.shortcutRow(c, action, index > 0)
			}
		})
	}
}

func (v *View) shortcutRow(c *ui.Context, action ShortcutAction, divider bool) {
	t := v.palette()
	row := ui.Column(c).Key(action.ID).FillWidth()
	// Recording ends once the focus leaves the row: a click elsewhere moves it
	// or clears it. The row holds the conflict's Replace button too.
	if v.recording == action.ID && !row.FocusWithin() {
		v.CancelShortcutRecording()
	}
	recording := v.recording == action.ID
	conflict := ""
	if recording && v.conflictAction != "" {
		defaults := DefaultShortcutActions()
		index := slices.IndexFunc(defaults, func(item ShortcutAction) bool { return item.ID == v.conflictAction })
		if index >= 0 {
			conflict = fmt.Sprintf(locales.T("messageConflictsWith"), defaults[index].Label)
		}
	}
	binding := v.ShortcutBinding(action.ID)
	row.Children(func() {
		uikit.SettingsRow(c, uikit.SettingsRowProps{
			Gap: 16, Divider: divider,
			Text: func() {
				v.settingsText(c, action.Label, uikit.TextProps{}, t.Font.Size.BodyLg)
				if conflict == "" {
					return
				}
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					uikit.FieldMessage(c, conflict, uikit.FieldMessageProps{Tone: uikit.ToneDanger}).Grow(1)
					uikit.Button(c, locales.T("messageReplace"), uikit.ButtonProps{Size: uikit.SizeSm}).
						OnClick(func() { v.ReplaceConflictShortcut() })
				})
			},
			Control: func() {
				ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
					v.shortcutField(c, action, binding, recording, conflict)
					size := t.Size.ControlSm
					if binding == action.DefaultBinding {
						ui.Box(c).Size(size, size)
						return
					}
					uikit.IconButton(c, uikit.IconRetry, uikit.IconButtonProps{
						Key: "reset", Label: locales.T("messageReset"), Size: uikit.SizeSm, Variant: uikit.IconOnGroup,
					}).Label(locales.T("messageReset2") + action.Label).OnClick(func() {
						v.StoreShortcut(action.ID, action.DefaultBinding)
					})
				})
			},
		})
	})
}

func (v *View) shortcutField(c *ui.Context, action ShortcutAction, binding string, recording bool, conflict string) {
	props := uikit.ShortcutFieldProps{
		Label:     action.Label + " " + locales.T("messageKeyboardShortcuts"),
		Recording: recording,
		Error:     conflict,
	}
	switch {
	case conflict != "":
		props.Keys = uikit.ShortcutKeys(v.pendingBinding)
	case recording:
		props.Text = locales.T("messagePressANewShortcut")
	case binding == "":
		props.Text = locales.T("messageUnassigned")
	default:
		props.Keys = uikit.ShortcutKeys(binding)
	}
	field := uikit.ShortcutField(c.Key("binding"), props)
	if field.Clicked() {
		v.StartShortcutRecording(action.ID)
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
			v.CancelShortcutRecording()
			return true
		}
		if ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete {
			v.StoreShortcut(action.ID, "")
			return true
		}
		nextBinding, ok := KeyToBinding(ev.Mods, ev.Key)
		if !ok {
			return true
		}
		v.StoreShortcut(action.ID, nextBinding)
		return true
	})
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

// BindingToKey parses a serialized shortcut binding such as "Cmd+Shift+T".
func BindingToKey(binding string) (ui.Modifiers, ui.Key, bool) {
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

// KeyToBinding serializes a key press with modifiers into a persisted shortcut
// binding string.
func KeyToBinding(mods ui.Modifiers, key ui.Key) (string, bool) {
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

// ShortcutDisplay formats a serialized binding for human display.
func ShortcutDisplay(binding string) string {
	return uikit.ShortcutDisplay(binding)
}
