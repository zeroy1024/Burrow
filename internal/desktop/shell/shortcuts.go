package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
)

func (s *Shell) actionPressed(c *ui.Context, id string) bool {
	if s.settings == nil {
		return false
	}
	binding := s.settings.ShortcutBinding(id)
	if binding == "" {
		return false
	}
	mods, key, ok := settingsview.BindingToKey(binding)
	return ok && c.Shortcut(mods, key)
}

func (s *Shell) appShortcuts(c *ui.Context) {
	if s.settings != nil && s.settings.RecordingShortcut() != "" {
		return
	}
	run := func(action func()) {
		if !s.deferWorkspaceDragAction(action) {
			action()
		}
	}
	count := s.ssh.TabCount()
	if s.section == desktophost.SectionFiles {
		count = s.files.TabCount()
	}

	// These keys always navigate tabs, even when the current tab is split.
	if !s.settingsOpen && s.section.HasCatalog() && count > 0 {
		if c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab) {
			s.cycleTab(-1)
			return
		}
		if c.Shortcut(ui.Ctrl, ui.KeyTab) {
			s.cycleTab(1)
			return
		}
	}
	if s.actionPressed(c, "app.settings") {
		run(s.openSettings)
	}
	if s.actionPressed(c, "mode.terminal") {
		run(func() { s.SwitchSection(desktophost.SectionSSH) })
	}
	if s.actionPressed(c, "mode.files") {
		run(func() { s.SwitchSection(desktophost.SectionFiles) })
	}
	if s.actionPressed(c, "session.new") {
		run(func() {
			s.closeSettings()
			switch s.section {
			case desktophost.SectionGateways:
				s.gateway.OpenAddDialog()
			case desktophost.SectionMCP:
				s.mcp.HandleShortcut("session.new")
			default:
				s.catalog.OpenAddHost(scopeForSection(s.section))
			}
		})
	}
	if s.settingsOpen {
		if s.actionPressed(c, "host.search") {
			s.settings.FocusSearch()
		}
		return
	}
	if s.section == desktophost.SectionGateways {
		if s.actionPressed(c, "host.search") {
			s.gateway.FocusSearch()
		}
		return
	}
	if s.section == desktophost.SectionMCP {
		for n := range 4 {
			actionID := fmt.Sprintf("tab.select.%d", n+1)
			if s.actionPressed(c, actionID) {
				s.mcp.HandleShortcut(actionID)
				return
			}
		}
		return
	}

	for n := range 4 {
		if s.actionPressed(c, fmt.Sprintf("tab.select.%d", n+1)) {
			if s.section == desktophost.SectionFiles {
				s.files.ActivateTab(n)
			} else {
				s.ssh.SelectPaneOrTab(n)
			}
			return
		}
	}
	if count > 0 {
		if s.actionPressed(c, "tab.prev") {
			if s.section == desktophost.SectionFiles {
				s.files.CycleTab(-1)
			} else {
				s.ssh.StepPaneOrTab(-1)
			}
			return
		}
		if s.actionPressed(c, "tab.next") {
			if s.section == desktophost.SectionFiles {
				s.files.CycleTab(1)
			} else {
				s.ssh.StepPaneOrTab(1)
			}
			return
		}
	}
	if count > 0 && s.actionPressed(c, "tab.close") {
		if s.section == desktophost.SectionFiles {
			s.files.CloseActiveTab()
		} else {
			s.ssh.CloseActivePaneOrTab()
		}
	}
	if s.actionPressed(c, "host.search") {
		s.catalog.FocusSearch(scopeForSection(s.section))
	}
	if s.actionPressed(c, "tab.reopen") {
		run(s.reopenClosedTab)
	}
	// Reconnecting only revives a session; it never drops a live one.
	if s.actionPressed(c, "session.reconnect") {
		if s.section == desktophost.SectionFiles {
			s.files.ReconnectActive()
		} else if s.section == desktophost.SectionSSH {
			s.ssh.ReconnectActive()
		}
	}
	if s.actionPressed(c, "sidebar.toggle") {
		s.catalog.ToggleSidebar(scopeForSection(s.section))
	}
	if s.section == desktophost.SectionSSH && s.actionPressed(c, "pane.split") {
		s.ssh.SplitActivePane()
	}
}

func (s *Shell) reopenClosedTab() {
	if s.section == desktophost.SectionFiles {
		if s.files.HasClosedTabs() {
			s.files.ReopenClosedTab()
			return
		}
		if s.ssh.HasClosedTabs() {
			s.SwitchSection(desktophost.SectionSSH)
			s.ssh.ReopenLastClosedTab()
		}
		return
	}
	if s.ssh.HasClosedTabs() {
		s.SwitchSection(desktophost.SectionSSH)
		s.ssh.ReopenLastClosedTab()
		return
	}
	if s.files.HasClosedTabs() {
		s.SwitchSection(desktophost.SectionFiles)
		s.files.ReopenClosedTab()
	}
}

func (s *Shell) cycleTab(direction int) {
	if s.section == desktophost.SectionFiles {
		s.files.CycleTab(direction)
		return
	}
	s.ssh.CycleTab(direction)
}

func appMenuLabels() desktophost.AppMenuLabels {
	return desktophost.AppMenuLabels{
		Settings:        locales.T("messageSettings"),
		CheckUpdates:    locales.T("updateCheckMenu"),
		Tabs:            locales.T("messageTabs"),
		PreviousTab:     locales.T("messagePreviousTab"),
		NextTab:         locales.T("messageNextTab"),
		RunInBackground: locales.T("messageRunInBackground"),
	}
}

func (s *Shell) installAppMenu() func() {
	cycle := func(direction int) func() {
		return func() {
			// AppKit handles Control-Tab before the native view's keyDown.
			// Menu accelerators need their own guard for the UI's modal scope.
			if !s.businessReady() || s.settingsOpen || s.settings.RecordingShortcut() != "" || s.AnyModalOpen() {
				return
			}
			s.cycleTab(direction)
			s.Invalidate()
		}
	}
	s.appMenu = desktophost.InstallAppMenu(appMenuLabels(), desktophost.AppMenuHandlers{
		OnSettings: s.openSettingsFromMenu,
		OnCheckUpdates: func() {
			if !s.businessReady() || s.settings.ActiveModal() == "migration-dialog" {
				return
			}
			desktophost.CheckForUpdates()
		},
		OnPreviousTab: cycle(-1),
		OnNextTab:     cycle(1),
		OnBackground:  s.hideMainWindow,
	})
	s.syncQuitShortcut()
	return desktophost.OnLocaleChanged(func(string) {
		s.appMenu.SetLabels(appMenuLabels())
		s.refreshLocalizedViews()
		s.refreshTray()
	})
}

func (s *Shell) syncQuitShortcut() {
	s.syncQuitShortcutFor(s.prefs().CmdQBackground)
}

func (s *Shell) syncQuitShortcutFor(cmdQBackground bool) {
	s.appMenu.SyncQuitShortcut(cmdQBackground, &s.tray)
}

func (s *Shell) openSettingsFromMenu() {
	s.showMainWindow()
	if !s.businessReady() || s.AnyModalOpen() {
		return
	}
	if !s.deferWorkspaceDragAction(s.openSettings) {
		s.openSettings()
	}
	s.Invalidate()
}

func (s *Shell) refreshLocalizedViews() {
	if s.businessReady() {
		s.mcp.Refresh()
	}
	s.Invalidate()
}

func (s *Shell) afterLastTabClosed() {
	if s.ssh.TabCount() > 0 || s.files.TabCount() > 0 || s.window == nil {
		return
	}
	switch s.prefs().LastTabClose {
	case "closeWindow":
		s.window.Close()
	case "quit":
		desktophost.Quit()
	}
}
