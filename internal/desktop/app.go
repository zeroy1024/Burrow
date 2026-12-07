package desktop

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	nativeterm "github.com/egoist/mygo/plugins/terminal"
	updatewindow "github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/localfs"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	"github.com/zeroy1024/Burrow/internal/migration"
	"github.com/zeroy1024/Burrow/internal/persistence"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

type section = workspace.Section

type sidebarMotionKey section

type pageHeaderKey section

type pageDialogKey struct {
	section section
	kind    string
}

const (
	sectionSSH      = workspace.SSH
	sectionFiles    = workspace.Files
	sectionSettings = workspace.Settings
	sectionMCP      = workspace.MCP
	sectionGateways = workspace.Gateways
)

type pageState struct {
	lastGroup         *hostGroup
	sidebarCollapsed  bool
	sidebarWidth      float32
	query             string
	search            ui.Handle
	addHostOpen       bool
	draft             hostDraft
	groupDialogOpen   bool
	groupModal        uikit.ModalController
	groupDraft        string
	groupDelete       *hostGroup
	groupRename       *hostGroup
	catalogScroll     ui.ScrollState
	catalogScrollbar  scrollbarState
	catalogItems      map[catalogKey]*catalogItemMotion
	catalogDrag       *catalogDragState
	catalogSlots      []catalogSlot
	catalogFlash      *catalogKey
	catalogFlashSeed  int
	catalogFlashUntil time.Time
}

type app struct {
	core                   *coreapp.App
	mcpCtrl                *mcpctrl.Controller
	coreDirtyUnsub         func()
	coreBootErr            error
	windowAtomic           atomic.Pointer[mygo.Window]
	dirtyPending           atomic.Bool
	mcpDirty               atomic.Bool
	mcpActivityRev         uint64
	transferMerge          transferMergeState
	vault                  *vault.Manager
	security               applicationSecurityState
	splash                 startupSplash
	store                  *store.Store
	persistence            *persistence.Writer
	dataDirectory          string
	catalogSaving          bool
	catalogReady           []func()
	siteDeletion           *siteDeletion
	workspaceSave          workspaceSaveState
	quitReady, quitPending bool
	migrationDraft         *migrationDraft
	migrationStage         string
	migrationRestart       bool
	migrationNotice        *uikit.ToastProps
	terminalCapture        terminalCaptureState
	terminalPreviews       map[*remoteSession]*terminalPreview
	agents                 map[string]*agentView
	agentRev               uint64
	agentCache             agentFeedCache
	nextAgentSeq           int
	agentPopoverOpen       bool
	hostFacts              hostFactsState
	ctx                    context.Context
	cancel                 context.CancelFunc
	sshWorkers             sync.WaitGroup
	nextConnection         int
	nextCatalogGroupID     int
	sshPrompts             []*sshPrompt
	gateways               []gatewayConfig
	defaultGateway         string
	gatewayUI              gatewayUIState
	gatewayPool            gatewayPool

	section                 section
	settingsButton          ui.Handle
	pages                   [sectionGateways + 1]pageState
	mcp                     mcpUIState
	appearance              int
	theme                   *ui.Theme
	hosts                   []host
	hostIndex               map[hostID]int
	groups                  []*hostGroup
	tabs                    workspace.Tabs[workspaceTab]
	nextTab                 int
	nextSession             int
	tabScroll               ui.ScrollState
	tabPress                ui.Point
	statusVisible           bool
	forwardUI               forwardPanel
	window                  *mygo.Window
	tray                    trayState
	quitMenu                *mygo.MenuItem
	backgroundMenu          *mygo.MenuItem
	windowMaterial          mygo.Vibrancy
	minimumWindow           [2]int
	workArea                ui.Handle
	sshAreaSize             ui.Point
	sshAreaScale            float32
	pointer                 ui.Point
	cellWidth               float32
	cellFont                ui.Font
	terminal                terminalSettingsState
	terminalError           error
	drag                    *paneDragState
	dragSeen                bool
	pendingDock             func()
	dockPreview             *ui.Rect
	dockPreviewHeld         ui.Rect
	dockPreviewLost         time.Time
	resizing                *terminalLayout
	catalogConfig           catalogConfigState
	catalogError            error
	statusScroll            ui.ScrollState
	statusScrollbar         scrollbarState
	fileSessions            []*fileSession
	fileTabScroll           ui.ScrollState
	activeFile              int
	nextFileSession         int
	files                   fileWorkspaceState
	filePrefs               filePreferencesState
	transfers               transferQueueState
	settingsCategory        int
	prefs                   appPreferences
	prefsSave               preferenceSaveState
	settingsUI              settingsState
	prefsLoadErr            error
	keys                    []managedKey
	credentials             credentialState
	closedTabs              []closedWorkspaceTab
	closeRequest            *workspaceTab
	closeFileRequest        *fileSession
	closePaneRequest        *paneCloseRequest
	closeConfirmed          bool
	savedWorkspace          *storedWorkspace
	reduceTransparency      bool
	highContrast            bool
	choosingDefaultLocalDir bool
	updateReadyCh           chan struct{}
	updateReadyOnce         sync.Once
	publishedPhase          atomic.Uint32
}

func (a *app) page() *pageState {
	return &a.pages[a.section]
}

// Settings is a peer page; section remembers the last workspace while it is open.
func (a *app) activeSection() section {
	if a.settingsUI.open {
		return sectionSettings
	}
	return a.section
}

func (a *app) switchSection(target section) {
	if target == sectionSettings {
		a.openSettings()
		return
	}
	if a.activeSection() == target {
		return
	}
	if a.section == sectionGateways {
		a.cancelGatewayTest()
	}
	if a.settingsUI.open {
		a.settingsUI.previousFocus = ui.Handle{}
		a.closeSettings()
	}
	a.clearWorkspaceGestures()
	a.agentPopoverOpen = false
	a.section = target
	a.focusWorkspace()
}

func (a *app) focusWorkspace() {
	switch a.activeSection() {
	case sectionSSH:
		if tab := a.currentTab(); tab != nil {
			a.focusSession(tab, tab.Focused)
		}
	case sectionFiles:
		if session := a.currentFileSession(); session != nil {
			pane := session.remote
			if a.files.localOpen && !a.files.activeRemote {
				pane = session.local
			}
			pane.focus.Focus()
		}
	}
}

func (a *app) clearWorkspaceGestures() {
	// Drag previews belong to the page being left; catalog data is only changed on drop.
	page := a.page()
	page.catalogDrag, page.catalogFlash = nil, nil
	for _, item := range page.catalogItems {
		item.offset = ui.Point{}
	}
	if d := a.drag; d != nil && d.kind == dragTab && d.phase == dragActive {
		a.tabs.RestoreOrder(d.order)
	}
	a.drag, a.resizing, a.pendingDock, a.dockPreview = nil, nil, nil, nil
	drag := a.files.drag
	a.files.drag = nil
	a.flushFileDrag(drag)
}

func (a *app) flushFileDrag(drag *fileDrag) {
	if drag == nil {
		return
	}
	publishDir, publishDisc, afterCancel := drag.publishDirectory, drag.publishDisconnect, drag.afterCancel
	drag.publishDirectory, drag.publishDisconnect, drag.afterCancel = nil, nil, nil
	if publishDir != nil {
		publishDir()
	}
	if publishDisc != nil {
		publishDisc()
	}
	if afterCancel != nil {
		afterCancel()
	}
}

func appVersion() string {
	if version := mygo.App.Version(); version != "" {
		return version
	}
	// Plain go run has no package version metadata.
	return "dev"
}

// Run starts the native desktop application and its main window.
func Run() (runErr error) {
	directory, err := configureDataDirectory()
	if err != nil {
		return err
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	if err := localfs.MkdirAll(directory, 0700); err != nil {
		return locales.Errf("messageProtectAppDataDirectory", err)
	}
	if err := nativeterm.Load(); err != nil {
		return locales.Errf("messageLoadNativeTerminal", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{
		ctx: ctx, cancel: cancel, dataDirectory: directory,
		updateReadyCh: make(chan struct{}),
	}
	core := a.initCoreApp(directory)
	bootErr := core.Boot(ctx)
	if core.Store() == nil {
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
			a.coreDirtyUnsub = nil
		}
		_ = core.Close()
		cancel()
		return locales.Errf("messageOpenAppDatabase", bootErr)
	}
	a.store = core.Store()
	a.vault = core.Vault()
	a.migrationNotice = startupNoticeToast(core.StartupNotice())
	var vaultErr error
	if a.vault == nil {
		vaultErr = bootErr
	} else if bootErr != nil {
		a.coreBootErr = bootErr
	}
	finish := sync.OnceFunc(func() {
		a.cancel()
		a.syncLifecycle()
		a.syncMCPApproverAttached(false)
		a.windowAtomic.Store(nil)
		if a.mcpCtrl != nil {
			runErr = errors.Join(runErr, a.mcpCtrl.Close())
		}
		a.sshWorkers.Wait()
		a.clearSecurityInputs()
		if a.migrationDraft != nil && a.migrationDraft.stage != "" {
			runErr = errors.Join(runErr, os.RemoveAll(a.migrationDraft.stage))
		}
		if a.migrationStage != "" {
			runErr = errors.Join(runErr, os.RemoveAll(a.migrationStage))
		}
		if a.persistence != nil {
			a.persistence.Close()
		}
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
			a.coreDirtyUnsub = nil
		}
		if a.core != nil {
			runErr = errors.Join(runErr, a.core.Close())
		} else {
			if a.vault != nil {
				a.vault.Close()
			}
			runErr = errors.Join(runErr, a.store.Close())
		}
	})
	defer finish()
	a.persistence = persistence.NewWriter(func(f func()) {
		if a.window != nil && a.ctx.Err() == nil {
			a.window.Update(f)
		}
	})
	for i := range a.pages {
		a.pages[i].sidebarWidth = theme.Current().Size.Sider
	}
	a.terminalError = a.loadTerminalSettings()
	if err := a.loadAppPreferences(); err != nil {
		a.security.errorText = locales.ErrorText(err)
	}
	a.applyUpdatePreferences()
	mygo.Use(updatewindow.Plugin)
	if vaultErr != nil {
		a.security.errorText = locales.ErrorText(vaultErr)
		a.security.status = "blocked"
	} else if a.vault != nil {
		a.security.migration = a.vault.State() == "pending_migration"
		a.security.requirePassword = a.vault.RequiresPassword()
	}
	a.syncLifecycle()
	mygo.Theme.SetSource([]mygo.ThemeSource{mygo.ThemeLight, mygo.ThemeDark, mygo.ThemeSystem}[a.appearance])
	stopTokens := theme.OnChange(func(*theme.Theme) {
		if a.window != nil {
			a.window.Invalidate()
		}
		if a.tray.panel != nil {
			a.tray.panel.Invalidate()
		}
	})
	defer stopTokens()
	stopTerminal := termtheme.OnChange(func(*termtheme.Scheme) {
		if a.window != nil {
			a.window.Invalidate()
		}
	})
	defer stopTerminal()
	stopAppearance := mygo.Theme.OnUpdated(func() {
		a.highContrast = mygo.Theme.Preferences().HighContrast
		a.syncAppearance()
	})
	defer stopAppearance()
	var stopMenuLocale func()
	defer func() {
		if stopMenuLocale != nil {
			stopMenuLocale()
		}
	}()
	openWindow := func() {
		a.highContrast = mygo.Theme.Preferences().HighContrast
		a.syncAppearance()
		t := theme.Current()
		material := windowVibrancy()
		a.window = mygo.NewWindow(mygo.WindowOptions{
			Title:                "Burrow",
			Hidden:               true,
			Width:                int(t.Size.WindowWidth),
			Height:               int(t.Size.WindowHeight),
			MinWidth:             int(t.Size.WindowMinWidth),
			MinHeight:            int(t.Size.WindowMinHeight),
			TitleBarStyle:        mygo.TitleBarHidden,
			TitleBarHeight:       int(t.Size.Titlebar),
			TrafficLightPosition: &mygo.Point{X: int(12), Y: int(t.Size.TrafficLightY)},
			BackgroundColor:      "#00000000",
			Transparent:          true,
			Vibrancy:             material,
			Content:              ui.View(a.view),
		})
		a.windowAtomic.Store(a.window)
		a.windowMaterial = material
		a.syncWindowMaterial()
		a.window.OnClose(func(e *mygo.CloseEvent) {
			if a.quitReady {
				return
			}
			e.PreventDefault()
			if a.prefs.WindowClose == "background" {
				if a.tray.icon != nil {
					a.hideMainWindow()
					return
				}
				a.reportTrayError(a.tray.err)
			}
			mygo.App.Quit()
		})
		if stopMenuLocale != nil {
			stopMenuLocale()
		}
		stopMenuLocale = a.installAppMenu()
		if err := a.syncTray(); err != nil {
			a.reportTrayError(err)
		}
		// Windows can build the first frame synchronously when shown. Choose the
		// startup surface before that frame, while initialization runs in parallel.
		a.beginStartup()
		a.showMainWindow()
	}
	mygo.App.WhenReady(openWindow)
	stopSecondInstance := mygo.App.OnSecondInstance(func([]string, string) {
		a.splash.dismiss()
		a.showMainWindow()
	})
	defer stopSecondInstance()
	stopActivate := mygo.App.OnActivate(func(visible bool) {
		if !visible && a.ctx.Err() == nil {
			a.splash.dismiss()
			a.showMainWindow()
		}
	})
	defer stopActivate()
	stopQuit := mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !a.security.initialized {
			if a.security.busy || a.security.changing {
				e.PreventDefault()
				return
			}
			a.quitReady = true
			a.cancel()
			a.syncLifecycle()
			return
		}
		if a.security.changing || a.migrationDraft != nil && a.migrationDraft.busy {
			e.PreventDefault()
			return
		}
		if a.quitPending {
			e.PreventDefault()
			return
		}
		if a.mcpBusy() || a.credentials.busy || a.terminal.importing || a.savingSession() || a.catalogSaving || a.siteDeletion != nil || a.files.dialog != nil && a.files.dialog.busy {
			a.resetQuitAttempt()
			a.discardRequestedMigration()
			e.PreventDefault()
			a.files.notice = &uikit.ToastProps{ID: "work-before-quit", Tone: uikit.ToneWarning, Title: locales.Key("messageAFileOrCredentialOperationIsInProgressWaitForItToFinish")}
			if a.window != nil {
				a.showMainWindow()
				a.window.Invalidate()
			}
			return
		}
		if !a.quitReady {
			e.PreventDefault()
			a.quitPending = true
			a.syncLifecycle()
			a.refreshTray()
			a.persistBeforeClose(func(err error) {
				if err != nil {
					a.resetQuitAttempt()
					a.discardRequestedMigration()
					a.persistenceNotice(locales.Fn("messageUnableToSaveBeforeQuitting"), err)
					a.showMainWindow()
					return
				}
				mcpWasRunning := a.mcpAccepting()
				a.stopMCPForQuit(func(err error) {
					if err != nil {
						a.resetQuitAttempt()
						a.discardRequestedMigration()
						if mcpWasRunning {
							a.startMCPBackend()
						}
						a.persistenceNotice(locales.Fn("messageUnableToStopTheMcpService"), err)
						a.showMainWindow()
						return
					}
					a.prepareTransferQuit(func(err error) {
						if err != nil {
							a.resetQuitAttempt()
							a.discardRequestedMigration()
							if mcpWasRunning {
								a.startMCPBackend()
							}
							a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), err)
							a.showMainWindow()
							return
						}
						a.quitPending = false
						if a.migrationStage != "" {
							if err := migration.Schedule(a.dataDirectory, a.migrationStage); err != nil {
								a.resetQuitAttempt()
								a.discardRequestedMigration()
								if mcpWasRunning {
									a.startMCPBackend()
								}
								a.persistenceNotice(locales.Fn("migrationScheduleFailed"), err)
								a.showMainWindow()
								return
							}
							a.migrationStage = ""
							a.migrationRestart = true
						}
						a.quitReady = true
						a.syncLifecycle()
						a.window.Update(func() {
							if a.migrationRestart {
								mygo.App.Relaunch()
							} else {
								mygo.App.Quit()
							}
						})
					})
				})
			})
			return
		}
		a.cancelCredentialWork()
		for i := range a.pages {
			a.pages[i].draft.cancelTest()
		}
	})
	defer stopQuit()
	stopShutdown := mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		a.destroyTray()
		a.clearTerminalPreviews()
		a.closeConnections()
	})
	defer stopShutdown()
	// MyGo relaunches (both migration and updater) before Run returns. Release
	// the database lock, vault, persistence writer, and MCP listener first.
	stopFinish := mygo.App.OnQuit(func() {
		finish()
	})
	defer stopFinish()
	appErr := mygo.App.Run()
	return errors.Join(runErr, appErr)
}

func (a *app) view(c *ui.Context) {
	a.highContrast = c.Preferences().HighContrast
	a.advanceStartupSplash(c)
	if !a.security.ready {
		if a.splash.visible {
			a.startupSplashOverlay(c)
		} else {
			a.startupView(c)
		}
		return
	}
	a.tickMCPBackend(c)
	t := theme.Current()
	a.theme = uikit.Install(c)
	uikit.SetBackdropTranslucent(c, a.surfaceTranslucent(c))
	background := uikit.Color(t.Color.Bg.Window)
	headerBackground, contentBackground := ui.Transparent, ui.Transparent
	if a.translucencyEnabled(c) && c.Vibrancy() {
		switch runtime.GOOS {
		case "darwin":
			// Let the native sidebar vibrancy show cleanly without a heavy gray veil;
			// keep a light tint only under High Contrast for extra edge separation.
			if c.Preferences().HighContrast {
				background = background.Alpha(t.Opacity.WindowTint)
			} else {
				background = ui.Transparent
			}
		case "windows":
			// Mica supplies the base color; content cards keep their own fills.
			background = ui.Transparent
		default:
			headerBackground = background.Alpha(t.Opacity.TitlebarTint)
			contentBackground = background
			background = ui.Transparent
		}
	}
	c.Root().Background(background)
	handoff := a.splash.behindWorkspace()
	if handoff {
		a.drawStartupSplash(c)
		headerBackground, contentBackground = ui.Transparent, ui.Transparent
	}
	root := ui.Column(c).Fill()
	if handoff {
		// MyGo paints absolute children after flow siblings. Keep the workspace
		// above the splash artwork while both occupy the full client area.
		root.Absolute().Top(0).Left(0)
	}
	x, y, _ := root.PointerPosition()
	a.pointer = ui.Point{X: x, Y: y}
	if a.splash.returnFocus {
		a.splash.returnFocus = false
		if !a.interactionBlocked() {
			a.focusWorkspace()
		}
	}
	if !a.interactionBlocked() && !a.splash.visible {
		a.appShortcuts(c)
	}
	if a.drag == nil && !a.terminalCapturePressed(c) {
		a.clearTerminalPreviews()
	}
	active := a.activeSection()
	a.updatePaneClosures(c)
	if active == sectionSSH {
		a.beginWorkspaceFrame(c)
	}
	if active.HasCatalog() {
		a.beginCatalogFrame(c)
	}
	a.enforcePaneMinimum(c)
	a.files.dragSeen = false
	a.tickTransfers(c)
	a.updateSSHLatency(c)
	a.tickPreferences(c)
	a.tickFilePreferences(c)
	a.tickWorkspace(c)
	target := float32(1)
	if a.page().sidebarCollapsed {
		target = 0
	}
	sidebarSpring := uikit.Spring(t.Motion.Spring.Smooth)
	sidebarSpring.Precision = 0.002
	shown := root.AnimateTo(sidebarMotionKey(a.section), target, a.positionAnimation(ui.Animation{Spring: sidebarSpring}))
	root.Children(func() {
		header := ui.Column(c).Key(pageHeaderKey(active)).FillWidth().Shrink(0).Background(headerBackground)
		a.splash.pose(c, header, splashTabs)
		header.Children(func() {
			switch active {
			case sectionSSH:
				a.titleBar(c, shown)
			case sectionFiles:
				a.fileTitleBar(c, shown)
			case sectionMCP, sectionSettings, sectionGateways:
				uikit.TitleBar(c).FillWidth()
			}
		})
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Background(contentBackground).Children(func() {
			a.navigation(c)
			content := ui.Box(c).Key(active).Grow(1).MinWidth(0).FillHeight()
			if !active.HasCatalog() {
				a.splash.pose(c, content, splashMainPane)
			}
			content.Children(func() {
				switch active {
				case sectionSSH, sectionFiles:
					a.workspace(c, shown)
				case sectionMCP:
					ui.Box(c).Fill().Padding(0, 8, 8, 0).
						Children(func() { a.mcpPage(c) })
				case sectionGateways:
					ui.Box(c).Fill().Padding(0, 8, 8, 0).Children(func() { a.gatewayPage(c) })
				case sectionSettings:
					ui.Box(c).Fill().Padding(0, 8, 8, 0).
						Children(func() { a.settingsPage(c) })
				}
			})
		})
		if active == sectionSSH {
			if a.pendingDock != nil {
				a.pendingDock()
				a.pendingDock = nil
				c.AnimationFrame()
			}
			a.finishWorkspaceDrag(c)
			a.dragPreview(c)
		}
		if active.HasCatalog() {
			a.finishCatalogDrag(c)
			a.catalogDragPreview(c)
		}
	})
	a.showCatalogError(c)
	if a.terminalError != nil {
		if a.settingsUI.open {
			a.settingsUI.notice = locales.ErrorText(a.terminalError)
		}
		uikit.Toast(
			c,
			uikit.ToastProps{ID: "terminal-settings-error", Title: locales.Key("messageTerminalSettings"), Detail: locales.ErrorText(
				a.terminalError,
			), Tone: uikit.ToneDanger},
		)
		a.terminalError = nil
	}
	if active.HasCatalog() {
		if a.page().addHostOpen {
			a.hostDialog(c.Key(pageDialogKey{section: a.section, kind: "host"}))
		}
		if a.page().groupDialogOpen {
			a.groupDialog(c.Key(pageDialogKey{section: a.section, kind: "group"}))
		}
	}
	if active == sectionFiles || a.files.conflict != nil {
		a.fileDialogs(c)
	}
	if active == sectionMCP {
		a.mcpDialogs(c)
	}
	a.mcpApprovalDialog(c)
	a.gatewayDialog(c)
	a.sshDialogs(c)
	a.sshForwardDialog(c)
	a.credentialDialogs(c)
	a.applicationSecurityDialog(c)
	a.migrationDialog(c)
	a.closeTabDialog(c)
	if a.files.drag != nil && !a.files.dragSeen {
		drag := a.files.drag
		a.files.drag = nil
		a.flushFileDrag(drag)
		c.AnimationFrame()
	}
	if a.files.notice != nil {
		uikit.Toast(c, *a.files.notice)
		a.files.notice = nil
	}
	if a.migrationNotice != nil {
		uikit.Toast(c, *a.migrationNotice)
		a.migrationNotice = nil
	}
	uikit.ToastViewport(c, a.motion(c))
	if a.interactionBlocked() {
		ui.Overlay(c.Key("application-input-shield"), func() {
			uikit.InputShield(c).Modal().AutoFocus().Role(ui.RoleStatus).Label(locales.T("messageProcessing2"))
		})
	}
	if a.splash.visible {
		a.startupSplashOverlay(c)
	}
}

func (a *app) interactionBlocked() bool {
	return a.lifecyclePhase() == phaseQuitting || a.security.changing || a.catalogSaving || a.siteDeletion != nil || a.terminal.importing
}

func (a *app) navigation(c *ui.Context) {
	rail := uikit.Rail(c)
	a.splash.pose(c, rail, splashRail)
	rail.Children(func() {
		a.navigationButton(c, sectionSSH, "SSH", terminalIcon)
		a.navigationButton(c, sectionFiles, "SFTP / FTP", filesIcon)
		a.navigationButton(c, sectionGateways, locales.T("gatewaysTitle"), routeIcon)
		a.navigationButton(c, sectionMCP, "MCP", mcpIcon)
		ui.Spacer(c).DragWindow()
		a.navigationButton(c, sectionSettings, locales.T("settingsTitle"), settingsIcon)
	})
}

func (a *app) navigationButton(c *ui.Context, target section, label string, icon *ui.SVG) {
	props := uikit.RailButtonProps{
		Motion:   a.motion(c),
		Key:      label,
		Label:    label,
		Icon:     icon,
		Selected: a.navigationSelected(target),
	}
	if target == sectionSettings {
		props.Handle = &a.settingsButton
	}
	button := uikit.RailButton(c, props).OnClick(func() {
		opening := target == sectionSettings && !a.settingsUI.open
		a.switchSection(target)
		if opening {
			a.settingsUI.previousFocus = a.settingsButton
		}
	})
	if target == sectionMCP {
		t := theme.Current()
		dotTarget := float32(0)
		onLiveSessions := a.activeSection() == sectionMCP && a.mcp.activeTab == mcpTabSessions
		if a.agentRunningCount() > 0 || (a.agentUnreadCount() > 0 && !onLiveSessions) {
			dotTarget = 1
		}
		uikit.DrawFadeOver(c, button, "mcp-agent-dot", dotTarget, t.Motion.Duration.Focus, func(p *ui.Painter, r ui.Rect, opacity float32) {
			size := t.Size.DotSm
			p.Fill(ui.Rect{X: r.X + r.W - size - 4, Y: r.Y + 4, W: size, H: size},
				uikit.Color(t.Color.Accent.Default).Alpha(opacity), size/2)
		})
	}
}

func (a *app) workspace(c *ui.Context, shown float32) {
	t := theme.Current()
	panel := uikit.Workspace(c, a.section)
	statusTarget := float32(1)
	if a.section != sectionSSH || !a.statusVisible {
		statusTarget = 0
	}
	statusSpring := uikit.Spring(t.Motion.Spring.Smooth)
	statusSpring.Precision = 0.002
	statusShown := panel.AnimateTo("status", statusTarget, a.positionAnimation(ui.Animation{Spring: statusSpring}))
	statusOpacity := uikit.Visual(panel, "status-opacity", statusTarget, t.Motion.Duration.Sidebar)
	panel.Children(func() {
		sidebar := uikit.Card(c, a.cardProps(c, uikit.CardSidebar)).Key("sessions").Width(a.page().sidebarWidth * shown).Shrink(0).
			MarginEnd(8 * shown).Hidden(shown == 0)
		a.splash.pose(c, sidebar, splashSidebar)
		sidebar.Children(func() { a.sidebar(c, shown) })
		if a.section == sectionFiles {
			a.fileWorkspace(c)
			a.sidebarResizeHandle(c, shown)
			return
		}
		width, height := c.Size()
		// Both cards and the terminal use this frame's sidebar/monitor progress.
		sidebarWidth := (a.page().sidebarWidth + 8) * shown
		statusWidth := (t.Size.StatsPanel + 8) * statusShown
		size := ui.Point{
			X: width - t.Size.Rail - 8 - sidebarWidth - statusWidth,
			Y: height - max(t.Size.Titlebar, c.TitleBar().Height) - 8,
		}
		a.sshWorkspace(c, size)
		status := uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("status").Width(t.Size.StatsPanel * statusShown).Shrink(0).
			MarginStart(8 * statusShown).Hidden(statusShown == 0 && statusOpacity == 0)
		a.splash.pose(c, status, splashStatus)
		if !a.statusVisible {
			status.PassThrough()
		}
		if a.reduceMotion(c) && !a.statusVisible && statusOpacity > 0 {
			// Geometry changes immediately; the old panel can still fade over the
			// expanded workspace without animating its width.
			status.Absolute().Top(0).Right(0).Bottom(0).Width(t.Size.StatsPanel)
		}
		status.Opacity(statusOpacity).Children(func() {
			if a.statusVisible {
				uikit.SidePanelBody(c).Key("status-content").Transition(ui.ElementTransition{
					Colors: true, Duration: t.Motion.Duration.Sidebar, Exit: &ui.Motion{},
				}).Children(func() { a.serverStatus(c) })
			}
		})
		a.sidebarResizeHandle(c, shown)
	})
}

func (a *app) sidebarResizeHandle(c *ui.Context, shown float32) {
	t := theme.Current()
	label := locales.T("messageResizeSessionSidebar")
	switch a.section {
	case sectionFiles:
		label = locales.T("messageResizeSiteSidebar")
	case sectionSettings:
		label = locales.T("messageResizeSettingsSidebar")
	}
	// The transparent resize target covers the gap above both cards.
	edge := uikit.SidebarDivider(c, label, a.page().sidebarWidth*shown, shown)
	uikit.ResizeGutter(c, edge, &a.page().sidebarWidth, t.Size.SiderMinWidth, t.Size.SiderMaxWidth, false)
}

func (a *app) resetQuitAttempt() {
	a.quitReady, a.quitPending, a.transfers.Quitting = false, false, false
	a.syncLifecycle()
	a.refreshTray()
	a.scheduleTransfers()
}
