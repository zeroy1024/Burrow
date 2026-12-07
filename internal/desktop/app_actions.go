package desktop

import (
	"fmt"
	"github.com/zeroy1024/Burrow/internal/workspace"
	"runtime"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type closedWorkspaceTab struct {
	file       *fileSession
	endpoint   host
	temporary  bool
	connection *sshConnectionGroup
	host       hostID
	section    section
}

type paneCloseRequest struct {
	tab     *workspaceTab
	session *remoteSession
}

func (a *app) navigationSelected(target section) bool {
	return a.activeSection() == target
}

func (a *app) translucencyEnabled(c *ui.Context) bool {
	return a.prefs.Translucency && !a.reduceTransparency
}

func windowContentVibrancy() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows"
}

func (a *app) surfaceTranslucent(c *ui.Context) bool {
	return windowContentVibrancy() && a.translucencyEnabled(c) && c.Vibrancy() && !c.Preferences().HighContrast
}

func (a *app) cardProps(c *ui.Context, variant uikit.CardVariant) uikit.CardProps {
	return uikit.CardProps{
		Clip:        true,
		Variant:     variant,
		Translucent: a.surfaceTranslucent(c),
	}
}

func windowVibrancy() mygo.Vibrancy {
	switch runtime.GOOS {
	case "darwin":
		return mygo.VibrancySidebar
	case "windows":
		return mygo.VibrancyMica
	default:
		return mygo.VibrancyTitlebar
	}
}

func flyoutVibrancy() mygo.Vibrancy {
	switch runtime.GOOS {
	case "darwin":
		return mygo.VibrancyPopover
	case "windows":
		return mygo.VibrancyAcrylic
	default:
		return mygo.VibrancyNone
	}
}

func (a *app) syncWindowMaterial() {
	if a.window == nil {
		return
	}
	material := mygo.VibrancyNone
	if a.prefs.Translucency && !a.reduceTransparency {
		material = windowVibrancy()
	}
	if material != a.windowMaterial {
		a.windowMaterial = material
		a.window.SetVibrancy(material)
	}
}

func (a *app) positionAnimation(animation ui.Animation) ui.Animation {
	return uikit.Position(animation, a.prefs.ReduceMotion)
}

func (a *app) actionPressed(c *ui.Context, id string) bool {
	binding := a.shortcutBinding(id)
	if binding == "" {
		return false
	}
	mods, key, ok := bindingToKey(binding)
	return ok && c.Shortcut(mods, key)
}

func (a *app) appShortcuts(c *ui.Context) {
	if a.settingsUI.recording != "" {
		return
	}
	run := func(action func()) {
		if !a.deferWorkspaceDragAction(action) {
			action()
		}
	}
	count, index := len(a.tabs.Items), a.tabs.Active
	if a.section == sectionFiles {
		count, index = len(a.fileSessions), a.activeFile
	}
	selectTab := func(next int) {
		if next < 0 || next >= count {
			return
		}
		if a.section == sectionFiles {
			a.activateFileTab(next)
		} else {
			tab := a.tabs.Items[next]
			run(func() { a.activateTab(slices.Index(a.tabs.Items, tab)) })
		}
	}
	// These keys always navigate tabs, even when the current tab is split.
	if !a.settingsUI.open && a.section.HasCatalog() && count > 0 {
		if c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab) {
			a.cycleTab(-1)
			return
		}
		if c.Shortcut(ui.Ctrl, ui.KeyTab) {
			a.cycleTab(1)
			return
		}
	}
	if a.actionPressed(c, "app.settings") {
		run(a.openSettings)
	}
	if a.actionPressed(c, "mode.terminal") {
		run(func() { a.switchSection(sectionSSH) })
	}
	if a.actionPressed(c, "mode.files") {
		run(func() { a.switchSection(sectionFiles) })
	}
	if a.actionPressed(c, "session.new") {
		run(func() {
			a.closeSettings()
			if a.section == sectionGateways {
				a.startGatewayDraft(gatewayConfig{}, false)
				return
			}
			if a.section == sectionMCP {
				if a.mcp.activeTab == 1 {
					a.openNewMCPPolicyModal()
				} else {
					a.openNewMCPKeyModal()
				}
				return
			}
			a.startHostDraft()
		})
	}
	if a.settingsUI.open {
		if a.actionPressed(c, "host.search") {
			a.settingsUI.search.Focus()
		}
		return
	}
	if a.section == sectionGateways {
		if a.actionPressed(c, "host.search") {
			a.page().search.Focus()
		}
		return
	}
	if a.section == sectionMCP {
		for n := range 4 {
			if a.actionPressed(c, fmt.Sprintf("tab.select.%d", n+1)) {
				a.mcp.activeTab = n
				return
			}
		}
		return
	}
	selectTarget := selectTab
	targetCount, targetIndex := count, index
	if a.section == sectionSSH {
		if tab := a.currentTab(); tab != nil && tab.Root.Count() > 1 {
			sessions := tab.Root.Sessions()
			targetCount, targetIndex = len(sessions), slices.Index(sessions, tab.Focused)
			selectTarget = func(next int) {
				if next < 0 || next >= len(sessions) {
					return
				}
				run(func() { a.focusSession(tab, sessions[next]) })
			}
		}
	}
	for n := range 4 {
		if a.actionPressed(c, fmt.Sprintf("tab.select.%d", n+1)) {
			selectTarget(n)
			return
		}
	}
	if targetCount > 0 {
		if a.actionPressed(c, "tab.prev") {
			selectTarget((targetIndex + targetCount - 1) % targetCount)
			return
		}
		if a.actionPressed(c, "tab.next") {
			selectTarget((targetIndex + 1) % targetCount)
			return
		}
	}
	if count > 0 && a.actionPressed(c, "tab.close") {
		if a.section == sectionFiles {
			a.requestCloseFileTab(a.activeFile)
		} else if tab := a.currentTab(); tab != nil && tab.Root.Count() > 1 {
			session := tab.Focused
			run(func() { a.requestClosePane(tab, session) })
		} else {
			a.requestCloseTab(a.tabs.Active)
		}
	}
	if a.actionPressed(c, "host.search") {
		a.page().sidebarCollapsed = false
		a.page().search.Focus()
	}
	if a.actionPressed(c, "tab.reopen") && len(a.closedTabs) > 0 {
		run(func() {
			closed := a.closedTabs[len(a.closedTabs)-1]
			a.closedTabs = a.closedTabs[:len(a.closedTabs)-1]
			a.switchSection(closed.section)
			if closed.section == sectionFiles {
				// Reopening this tab restores its identity and task ownership;
				// opening the same site from the catalog still creates a new one.
				session := closed.file
				a.fileSessions = append(a.fileSessions, session)
				a.syncActiveTransferViews()
				a.reattachFileSessionTransfers(session)
				a.activeFile = len(a.fileSessions) - 1
				a.reconnectFileSession(session)
			} else {
				session := a.newDisconnectedSession(closed.host, closed.endpoint, closed.temporary, closed.connection)
				a.nextTab++
				a.tabs.Items = append(a.tabs.Items, &workspaceTab{id: a.nextTab, paneTab: workspace.NewTab(session)})
				a.activateTab(len(a.tabs.Items) - 1)
				a.startSSHSession(session, false)
			}
		})
	}
	// Reconnecting only revives a session; it never drops a live one.
	if a.actionPressed(c, "session.reconnect") {
		if a.section == sectionFiles {
			if session := a.currentFileSession(); session != nil && session.state != connected && session.state != connecting {
				a.reconnectFileSession(session)
			}
		} else if tab := a.currentTab(); a.section == sectionSSH && tab != nil && tab.Focused != nil && tab.Focused.awaitingConnect() {
			session := tab.Focused
			run(func() { a.connectSession(session) })
		}
	}
	if a.actionPressed(c, "sidebar.toggle") {
		a.page().sidebarCollapsed = !a.page().sidebarCollapsed
	}
	if a.section == sectionSSH && a.actionPressed(c, "pane.split") {
		if tab := a.currentTab(); tab != nil && tab.Focused != nil {
			session := tab.Focused
			run(func() {
				bounds := session.layoutRect
				a.splitSession(session, tab.Root.Count() > 1 && bounds.H > bounds.W)
			})
		}
	}
}

func (a *app) cycleTab(direction int) {
	count, index := len(a.tabs.Items), a.tabs.Active
	if a.section == sectionFiles {
		count, index = len(a.fileSessions), a.activeFile
	}
	if count == 0 {
		return
	}
	next := (index + direction + count) % count
	if a.section == sectionFiles {
		a.activateFileTab(next)
		return
	}
	tab := a.tabs.Items[next]
	action := func() { a.activateTab(slices.Index(a.tabs.Items, tab)) }
	if !a.deferWorkspaceDragAction(action) {
		action()
	}
}

func (a *app) installAppMenu() func() {
	settings := &mygo.MenuItem{
		Label: locales.T("messageSettings"),
		Click: func(*mygo.MenuItem, *mygo.Window) { a.openSettingsFromMenu() },
	}
	checkUpdates := &mygo.MenuItem{
		Label: locales.T("updateCheckMenu"),
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if !a.businessReady() || a.migrationDraft != nil {
				return
			}
			updater.CheckForUpdates()
		},
	}
	cycle := func(direction int) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) {
			// AppKit handles Control-Tab before the native view's keyDown.
			// Menu accelerators need their own guard for the UI's modal scope.
			if !a.businessReady() || a.settingsUI.open || a.settingsUI.recording != "" || a.anyModalOpen() {
				return
			}
			a.cycleTab(direction)
			a.window.Invalidate()
		}
	}
	previous := &mygo.MenuItem{
		Label: locales.T("messagePreviousTab"), Accelerator: "Ctrl+Shift+Tab", Click: cycle(-1),
	}
	next := &mygo.MenuItem{
		Label: locales.T("messageNextTab"), Accelerator: "Ctrl+Tab", Click: cycle(1),
	}
	tabs := &mygo.MenuItem{
		Label: locales.T("messageTabs"), Submenu: []*mygo.MenuItem{previous, next},
	}
	a.backgroundMenu = &mygo.MenuItem{
		Label: locales.T("messageRunInBackground"), Hidden: true,
		Click: func(*mygo.MenuItem, *mygo.Window) { a.hideMainWindow() },
	}
	a.quitMenu = &mygo.MenuItem{Role: mygo.RoleQuit}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Burrow", Submenu: []*mygo.MenuItem{
			settings, checkUpdates,
			{Type: mygo.MenuItemSeparator}, a.backgroundMenu, a.quitMenu,
		}},
		{Role: mygo.RoleEditMenu},
		tabs,
		{Role: mygo.RoleWindowMenu},
	})
	mygo.App.SetMenu(menu)
	a.syncQuitShortcut()
	return mygo.App.OnLocaleChanged(func(string) {
		settings.SetLabel(locales.T("messageSettings"))
		checkUpdates.SetLabel(locales.T("updateCheckMenu"))
		tabs.SetLabel(locales.T("messageTabs"))
		previous.SetLabel(locales.T("messagePreviousTab"))
		next.SetLabel(locales.T("messageNextTab"))
		a.backgroundMenu.SetLabel(locales.T("messageRunInBackground"))
		a.refreshLocalizedViews()
		a.refreshTray()
	})
}

func (a *app) syncQuitShortcut() {
	if runtime.GOOS != "darwin" {
		return
	}
	quitShortcut, backgroundShortcut := "Cmd+Q", ""
	if a.prefs.CmdQBackground {
		quitShortcut, backgroundShortcut = "", "Cmd+Q"
	}
	// Keep explicit quit actions intact; only the app menu owns Command+Q.
	a.quitMenu.SetAccelerator(quitShortcut)
	a.backgroundMenu.SetAccelerator(backgroundShortcut)
	a.backgroundMenu.SetVisible(a.prefs.CmdQBackground)
	if a.tray.quit != nil {
		a.tray.quit.SetAccelerator("")
	}
}

func (a *app) openSettingsFromMenu() {
	a.showMainWindow()
	if !a.businessReady() || a.windowDialogOpen() {
		return
	}
	if !a.deferWorkspaceDragAction(a.openSettings) {
		a.openSettings()
	}
	a.window.Invalidate()
}

type modalGuard struct {
	name string
	open func(*app) bool
}

var appModalGuards = []modalGuard{
	{"host-dialog", func(a *app) bool { return a.page().addHostOpen }},
	{"group-dialog", func(a *app) bool { return a.page().groupDialogOpen }},
	{"file-dialog", func(a *app) bool { return a.files.dialog != nil }},
	{"file-conflict", func(a *app) bool { return a.files.conflict != nil }},
	{"credential-dialog", func(a *app) bool { return a.credentials.draft != nil }},
	{"ssh-prompt", func(a *app) bool { return a.hasSSHPrompt() }},
	{"close-tab", func(a *app) bool { return a.closeRequest != nil }},
	{"close-file-tab", func(a *app) bool { return a.closeFileRequest != nil }},
	{"close-pane", func(a *app) bool { return a.closePaneRequest != nil }},
	{"security-dialog", func(a *app) bool { return a.security.dialog != nil }},
	{"migration-dialog", func(a *app) bool { return a.migrationDraft != nil }},
	{"gateway-dialog", func(a *app) bool { return a.gatewayUI.open && a.gatewayUI.draft != nil }},
	{"forward-dialog", func(a *app) bool { return a.forwardUI.dialog != nil }},
	{"mcp-policy", func(a *app) bool { return a.mcp.policyModalOpen }},
	{"mcp-policy-delete", func(a *app) bool { return a.mcp.policyDelete.Open }},
	{"mcp-key", func(a *app) bool { return a.mcp.keyModal.Open }},
	{"mcp-key-confirm", func(a *app) bool { return a.mcp.keyConfirm.Open }},
	{"mcp-listen", func(a *app) bool { return a.mcp.listenModalOpen }},
	{"mcp-retention", func(a *app) bool { return a.mcp.retentionOpen }},
	{"mcp-client-config", func(a *app) bool { return a.mcp.configModalOpen }},
	{"mcp-approval", func(a *app) bool { return a.hasMCPApprovalModal() }},
}

func (a *app) openModalName() string {
	for _, guard := range appModalGuards {
		if guard.open(a) {
			return guard.name
		}
	}
	return ""
}

func (a *app) anyModalOpen() bool {
	return a.openModalName() != ""
}

// windowDialogOpen guards actions from outside the window, as native menus
// and the tray panel, which do not pass through the UI modal scope.
func (a *app) windowDialogOpen() bool {
	return a.anyModalOpen()
}

func (a *app) requestCloseTab(index int) {
	if index < 0 || index >= len(a.tabs.Items) {
		return
	}
	tab := a.tabs.Items[index]
	if tab == nil {
		return
	}
	if a.deferWorkspaceDragAction(func() { a.requestCloseTab(slices.Index(a.tabs.Items, tab)) }) {
		return
	}
	if a.prefs.ConfirmCloseActive && slices.ContainsFunc(tab.Root.Sessions(), func(s *remoteSession) bool {
		return s.state == connected || s.state == connecting
	}) {
		a.closeRequest, a.closeFileRequest, a.closePaneRequest = tab, nil, nil
		return
	}
	a.closeTab(index)
	a.afterLastTabClosed()
}

func (a *app) requestClosePane(tab *workspaceTab, session *remoteSession) {
	if !tab.canClosePane(session) {
		return
	}
	if a.prefs.ConfirmCloseActive && (session.state == connected || session.state == connecting) {
		a.closePaneRequest = &paneCloseRequest{tab: tab, session: session}
		a.closeRequest, a.closeFileRequest = nil, nil
		return
	}
	a.closePane(tab, session)
}

func (a *app) closeTabDialog(c *ui.Context) {
	open := a.closeRequest != nil || a.closeFileRequest != nil || a.closePaneRequest != nil
	if !open {
		return
	}
	t := theme.Current()
	fileRequest := a.closeFileRequest
	paneRequest := a.closePaneRequest
	var key any = a.closeRequest
	detail := locales.T("messageClosingThisTabWillEndItsSessions")
	button := locales.T("messageCloseTab")
	if fileRequest != nil {
		key, detail = fileRequest, locales.T("messageClosingThisTabWillEndTheFileSession")
	} else if paneRequest != nil {
		key, detail, button = paneRequest.session, locales.T("messageClosingThisPaneWillEndItsSession"), locales.T("messageClosePane")
	}
	closeRequested := false
	result := uikit.Modal(c.Key(key), &open, uikit.ModalProps{
		Title: locales.T("messageCloseActiveConnection"), Compact: true, Width: t.Size.GroupDialogWidth,
		Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, detail, uikit.TextProps{})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			closeRequested = uikit.Button(c, button, uikit.ButtonProps{Variant: uikit.ButtonDanger}).Clicked()
		})
	})
	if closeRequested || result.Submit {
		a.closeConfirmed = true
		result.Close()
	}
	if result.Dismissed && a.closeConfirmed {
		tabRequest := a.closeRequest
		a.closeRequest, a.closeFileRequest, a.closePaneRequest = nil, nil, nil
		if paneRequest != nil {
			if slices.Contains(a.tabs.Items, paneRequest.tab) {
				a.closePane(paneRequest.tab, paneRequest.session)
			}
		} else if fileRequest != nil {
			if index := slices.Index(a.fileSessions, fileRequest); index >= 0 {
				a.pushClosedTab(closedWorkspaceTab{file: fileRequest, section: sectionFiles})
				a.closeFileSession(index)
				a.afterLastTabClosed()
			}
		} else if index := slices.Index(a.tabs.Items, tabRequest); index >= 0 {
			a.closeTab(index)
			a.afterLastTabClosed()
		}
	}
	if !open {
		a.closeRequest, a.closeFileRequest, a.closePaneRequest = nil, nil, nil
		a.closeConfirmed = false
	}
}

func (a *app) afterLastTabClosed() {
	if len(a.tabs.Items) > 0 || len(a.fileSessions) > 0 || a.window == nil {
		return
	}
	switch a.prefs.LastTabClose {
	case "closeWindow":
		a.window.Close()
	case "quit":
		mygo.App.Quit()
	}
}

func (a *app) requestCloseFileTab(index int) {
	if index < 0 || index >= len(a.fileSessions) {
		return
	}
	session := a.fileSessions[index]
	if session == nil {
		return
	}
	if a.deferWorkspaceDragAction(func() { a.requestCloseFileTab(slices.Index(a.fileSessions, session)) }) {
		return
	}
	if a.prefs.ConfirmCloseActive && (session.state == connected || session.state == connecting) {
		a.closeFileRequest, a.closeRequest, a.closePaneRequest = session, nil, nil
		return
	}
	a.pushClosedTab(closedWorkspaceTab{file: session, section: sectionFiles})
	a.closeFileSession(index)
	a.afterLastTabClosed()
}

func (a *app) sessionScheme(session *remoteSession) *termtheme.Scheme {
	if options := session.config.SSH; options != nil && options.TermScheme != "" {
		return termtheme.Resolve(termtheme.ParseMode(options.TermScheme), theme.Current().IsDark)
	}
	return termtheme.Current()
}
