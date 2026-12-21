package app

import (
	"runtime"
	"slices"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// ShortcutSpec defines one canonical rebindable desktop keyboard shortcut
// action with localization keys resolved by the caller.
type ShortcutSpec struct {
	ID             string       `json:"id"`
	LabelCode      errcode.Code `json:"labelCode"`
	GroupCode      errcode.Code `json:"groupCode"`
	DefaultBinding string       `json:"defaultBinding"`
}

var darwinShortcutSpecs = []ShortcutSpec{
	{ID: "session.new", LabelCode: errcode.Code("messageNewSession"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+N"},
	{ID: "tab.close", LabelCode: errcode.Code("messageClosePaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+W"},
	{ID: "tab.reopen", LabelCode: errcode.Code("messageReopenClosedTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+T"},
	{ID: "session.reconnect", LabelCode: errcode.Code("messageReconnectCurrentSession"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+R"},
	{ID: "tab.select.1", LabelCode: errcode.Code("messageSelectPaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+1"},
	{ID: "tab.select.2", LabelCode: errcode.Code("messageSelectPaneOrTab2"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+2"},
	{ID: "tab.select.3", LabelCode: errcode.Code("messageSelectPaneOrTab3"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+3"},
	{ID: "tab.select.4", LabelCode: errcode.Code("messageSelectPaneOrTab4"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+4"},
	{ID: "tab.prev", LabelCode: errcode.Code("messagePreviousPaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+["},
	{ID: "tab.next", LabelCode: errcode.Code("messageNextPaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+]"},
	{ID: "sidebar.toggle", LabelCode: errcode.Code("messageToggleSidebar"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+\\"},
	{ID: "mode.terminal", LabelCode: errcode.Code("messageTerminalMode"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+Alt+1"},
	{ID: "mode.files", LabelCode: errcode.Code("messageFileTransferMode"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+Alt+2"},
	{ID: "pane.split", LabelCode: errcode.Code("messageSplitPane"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+D"},
	{ID: "host.search", LabelCode: errcode.Code("messageSearchCurrentPage"), GroupCode: errcode.Code("messageSearch"), DefaultBinding: "Cmd+F"},
	{ID: "app.settings", LabelCode: errcode.Code("settingsTitle"), GroupCode: errcode.Code("messageApp"), DefaultBinding: "Cmd+,"},
}

// On Windows and Linux ui.Cmd maps to Ctrl, so single-Ctrl chords would hijack
// essential terminal control sequences (Ctrl+W, Ctrl+D, Ctrl+[, Ctrl+\, etc.)
// and remote desktop shortcuts. Use Ctrl+Shift and Alt defaults instead.
var nonDarwinShortcutSpecs = []ShortcutSpec{
	{ID: "session.new", LabelCode: errcode.Code("messageNewSession"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+N"},
	{ID: "tab.close", LabelCode: errcode.Code("messageClosePaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+W"},
	{ID: "tab.reopen", LabelCode: errcode.Code("messageReopenClosedTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+T"},
	{ID: "session.reconnect", LabelCode: errcode.Code("messageReconnectCurrentSession"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+R"},
	{ID: "tab.select.1", LabelCode: errcode.Code("messageSelectPaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Alt+1"},
	{ID: "tab.select.2", LabelCode: errcode.Code("messageSelectPaneOrTab2"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Alt+2"},
	{ID: "tab.select.3", LabelCode: errcode.Code("messageSelectPaneOrTab3"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Alt+3"},
	{ID: "tab.select.4", LabelCode: errcode.Code("messageSelectPaneOrTab4"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Alt+4"},
	{ID: "tab.prev", LabelCode: errcode.Code("messagePreviousPaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+["},
	{ID: "tab.next", LabelCode: errcode.Code("messageNextPaneOrTab"), GroupCode: errcode.Code("messageSessions"), DefaultBinding: "Cmd+Shift+]"},
	{ID: "sidebar.toggle", LabelCode: errcode.Code("messageToggleSidebar"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+Shift+\\"},
	{ID: "mode.terminal", LabelCode: errcode.Code("messageTerminalMode"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+Alt+1"},
	{ID: "mode.files", LabelCode: errcode.Code("messageFileTransferMode"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+Alt+2"},
	{ID: "pane.split", LabelCode: errcode.Code("messageSplitPane"), GroupCode: errcode.Code("messageView2"), DefaultBinding: "Cmd+Shift+D"},
	{ID: "host.search", LabelCode: errcode.Code("messageSearchCurrentPage"), GroupCode: errcode.Code("messageSearch"), DefaultBinding: "Cmd+Shift+F"},
	{ID: "app.settings", LabelCode: errcode.Code("settingsTitle"), GroupCode: errcode.Code("messageApp"), DefaultBinding: "Cmd+Shift+,"},
}

func defaultShortcutSpecsForOS(goos string) []ShortcutSpec {
	if goos == "darwin" {
		return darwinShortcutSpecs
	}
	return nonDarwinShortcutSpecs
}

// DefaultShortcutSpecs returns the ordered list of built-in shortcut action definitions.
func DefaultShortcutSpecs() []ShortcutSpec {
	return slices.Clone(defaultShortcutSpecsForOS(runtime.GOOS))
}

// DefaultShortcutBinding returns the default key binding for action id, or "".
func DefaultShortcutBinding(id string) string {
	for _, spec := range defaultShortcutSpecsForOS(runtime.GOOS) {
		if spec.ID == id {
			return spec.DefaultBinding
		}
	}
	return ""
}
