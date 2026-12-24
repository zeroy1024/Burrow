// Package shell composes Burrow's desktop views, native window, navigation
// rail, titlebar, tray flyout, global shortcuts, central modal registry,
// startup splash, and lifecycle coordination over internal/app.
package shell

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	nativeterm "github.com/egoist/mygo/plugins/terminal"
	mygotransfer "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	mcpctrl "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	catalogview "github.com/zeroy1024/Burrow/desktop/internal/views/catalog"
	filesview "github.com/zeroy1024/Burrow/desktop/internal/views/files"
	gatewayview "github.com/zeroy1024/Burrow/desktop/internal/views/gateway"
	mcpview "github.com/zeroy1024/Burrow/desktop/internal/views/mcp"
	settingsview "github.com/zeroy1024/Burrow/desktop/internal/views/settings"
	sshview "github.com/zeroy1024/Burrow/desktop/internal/views/ssh"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

type pageHeaderKey desktophost.Section

var (
	sidebarIcon  = uikit.IconSVG(uikit.IconSidebar)
	terminalIcon = uikit.IconSVG(uikit.IconTerminal)
	filesIcon    = uikit.IconSVG(uikit.IconFiles)
	routeIcon    = uikit.IconSVG(uikit.IconRoute)
	mcpIcon      = uikit.IconSVG(uikit.IconMCP)
	settingsIcon = uikit.IconSVG(uikit.IconSettings)
)

// Config supplies injected static resources and optional test hooks when
// building or running the desktop shell.
type Config struct {
	NewMCPServer   mcpctrl.ServerFactory
	LicenseTexts   map[string]string
	DataDir        string
	Dialogs        desktophost.Dialogs
	UIDispatch     func(func())
	AppVersion     string
	UpdaterBackend desktophost.UpdaterBackend
	QuitHost       func()
	RelaunchHost   func()
}

// Shell coordinates Burrow's native desktop window, all six feature-sliced
// views, the central modal registry, global toasts, tray, and lifecycle.
type Shell struct {
	core    *coreapp.App
	mcpCtrl mcpadmin.Controller
	updater *desktophost.UpdateManager

	catalog  *catalogview.View
	ssh      *sshview.View
	files    *filesview.View
	gateway  *gatewayview.View
	mcp      *mcpview.View
	settings *settingsview.View

	modals   desktophost.ModalRegistry
	surfaces *vt.SurfaceCache
	dialogs  desktophost.Dialogs

	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup

	dataDirectory string
	appVersion    string

	window         *mygo.Window
	windowAtomic   atomic.Pointer[mygo.Window]
	windowMaterial mygo.Vibrancy
	minimumWindow  [2]int
	uiDispatch     func(func())
	quitHost       func()
	relaunchHost   func()

	tray          desktophost.Tray
	trayPanel     trayPanelState
	approvalBadge int
	appMenu       *desktophost.AppMenu

	section               desktophost.Section
	settingsOpen          bool
	settingsReturnSection desktophost.Section
	settingsPrevFocus     ui.Handle
	settingsButton        ui.Handle

	workspaceInitialized bool
	startupViewErr       error
	splash               startupSplash

	promptQueue *coreapp.PromptQueue
	conflicts   *coreapp.ConflictQueue
	promptUI    sshPromptUIState

	toastsMu      sync.Mutex
	pendingToasts []desktophost.Toast
	fallbackUIMu  sync.Mutex
	closing       atomic.Bool

	quitReady          bool
	quitPending        bool
	quitRelaunch       bool
	quitConfirmOpen    bool
	quitConfirmModal   uikit.ModalController
	updateModalOpen    bool
	updateModal        uikit.ModalController
	updateNotesScroll  ui.ScrollState
	terminalError      error
	terminalErrorAlert error
	terminalErrorModal uikit.ModalController

	workspaceSave  workspaceSaveState
	filePrefsSave  preferenceSaveState
	savedWorkspace *workspace.Snapshot

	wsSnapMu            sync.Mutex
	wsSnapCached        workspace.Snapshot
	activeViewsMu       sync.RWMutex
	activeViews         map[string]bool
	restoreSessionsFlag atomic.Bool

	coreDirtyUnsub func()
	dirtyPending   atomic.Bool
	catalogDirty   atomic.Bool

	transferDirty  atomic.Bool
	mcpDirty       atomic.Bool
	lifecycleDirty atomic.Bool

	uiTheme            *ui.Theme
	reduceTransparency bool
	highContrast       bool
	pointer            ui.Point
}

var _ desktophost.ShellActions = (*Shell)(nil)

// New constructs a Shell wired to internal/app, all six views, the shared
// SurfaceCache, DialogHost, and central ModalRegistry. Call Boot (or Run) to
// open storage and start the desktop lifecycle.
func New(cfg Config) *Shell {
	RegisterOSLogos()
	ctx, cancel := context.WithCancel(context.Background())
	s := &Shell{
		ctx:           ctx,
		cancel:        cancel,
		dataDirectory: cfg.DataDir,
		uiDispatch:    cfg.UIDispatch,
		section:       desktophost.SectionSSH,
		surfaces:      vt.NewSurfaceCache(),
		activeViews:   map[string]bool{},
	}
	s.promptQueue = coreapp.NewPromptQueue(s.onConnPromptChange)
	s.conflicts = coreapp.NewConflictQueue(s.Invalidate)

	version := cfg.AppVersion
	if version == "" {
		version = desktophost.AppVersion()
	}
	s.appVersion = version
	s.quitHost = cfg.QuitHost
	if s.quitHost == nil {
		s.quitHost = desktophost.Quit
	}
	s.relaunchHost = cfg.RelaunchHost
	if s.relaunchHost == nil {
		s.relaunchHost = desktophost.Relaunch
	}

	s.core = coreapp.New(coreapp.Capabilities{
		DataDir:               cfg.DataDir,
		NativeLibDir:          desktophost.NativeLibDir(),
		EnableMCP:             true,
		ValidateMigrationMCP:  mcpctrl.ValidateMigration,
		LegacyKeyStore:        desktophost.LegacyUnlockKeys(),
		LegacyCredentialStore: desktophost.LegacyCredentialStore(),
		Prompter:              s.promptQueue,
		ConflictResolver:      s.conflicts,
		AppVersion:            version,
		SupportedLocales:      []string{"zh-Hans", "en"},
		SyncGlobalTermTheme:   true,
		OnTransferComplete:    s.onCoreTransferComplete,
		KeepCompletedForView:  s.shouldKeepCompletedForView,
	}, coreapp.DesktopProfile())
	s.coreDirtyUnsub = s.core.SubscribeDirty(s.handleCoreDirty)
	s.updater = desktophost.NewUpdateManager(desktophost.UpdateManagerOptions{
		Backend:   cfg.UpdaterBackend,
		DataDir:   cfg.DataDir,
		IsReady:   s.core.BusinessReady,
		OnChange:  s.onUpdaterChange,
		OnPresent: s.onUpdaterPresent,
		OnStateError: func(err error) {
			s.persistenceNotice(locales.Fn("updateSettingsError"), err)
		},
	})

	if cfg.Dialogs != nil {
		s.dialogs = cfg.Dialogs
	} else {
		// Native file pickers block non-cancellably on the main event loop, so
		// keep them detached from s.workers (waited during OnQuit/finish).
		s.dialogs = desktophost.NewDialogHost(func() *mygo.Window {
			return s.windowAtomic.Load()
		}, s.RunOnUI, nil)
	}

	s.initViews(cfg, version)
	s.registerModalSources()
	return s
}

func (s *Shell) initViews(cfg Config, version string) {
	s.catalog = catalogview.New(catalogview.Deps{
		OnExtensions: func() { s.openSettingsCategory(settingsview.CategoryExtensions) },
		App:          s.core,
		Host:         s,
		Dialogs:      s.dialogs,
		Theme:        theme.Current,
		ThemeEnv:     s.themeEnv,
		OnOpenHost: func(scope coreapp.Scope, hostID string) {
			if scope == coreapp.ScopeFiles {
				s.OpenFileSession(hostID)
				return
			}
			s.OpenHostSession(hostID)
		},
		OnOpenManaged: func(item asset.Choice) {
			s.SwitchSection(desktophost.SectionSSH)
			s.ssh.OpenManaged(item)
			s.Invalidate()
		},
		OnQuickConnect: func(ep profile.Endpoint, tempPassword string) {
			if ep.Protocol == "sftp" || ep.Protocol == "ftp" || ep.Protocol == "ftps" {
				s.SwitchSection(desktophost.SectionFiles)
				s.files.OpenEndpoint(ep, tempPassword)
				return
			}
			s.SwitchSection(desktophost.SectionSSH)
			s.ssh.OpenEndpoint(ep, tempPassword)
		},
		OnDirty:  s.Invalidate,
		CopyText: desktophost.WriteClipboardText,
		OnManageCredentials: func() {
			s.openSettingsCategory(settingsview.CategoryKeys)
		},
		OnImportPrivateKey: func() {
			s.settings.BeginKeyImport()
		},
		OnViewTransfers: func(profileID string) {
			if s.core == nil || profileID == "" {
				return
			}
			matched := s.core.SiteViewTransfers(profileID)
			if len(matched) > 0 {
				s.files.RecoverTransferTabs(matched)
			}
		},
		OnSiteDeleted: func(hostID string) {
			s.ssh.CloseByProfile(hostID)
			s.files.CloseByProfile(hostID)
			s.catalog.CleanupDeletedHost(hostID)
			s.publishWorkspaceSnapshot()
			s.Invalidate()
		},
		OpenTabCount: func(hostID string) int {
			return s.ssh.OpenTabCountForHost(hostID) + s.files.OpenTabCountForHost(hostID)
		},
		ShortcutBinding: func(actionID string) string {
			if s.settings == nil {
				return ""
			}
			return s.settings.ShortcutBinding(actionID)
		},
		IsQuitting: func() bool {
			return s.core.Phase() == coreapp.PhaseQuitting
		},
		OnHostDragPreview: func(scope coreapp.Scope, drag catalogview.HostDragTransfer) bool {
			if scope != coreapp.ScopeSSH {
				return false
			}
			if !drag.InsideSidebar {
				s.ssh.SyncCatalogHostDrag(drag.HostID, drag.Origin, drag.Held)
				return true
			}
			s.ssh.ClearCatalogHostDrag()
			return false
		},
		OnHostDragSettle: func(scope coreapp.Scope, settleRect ui.Rect, externalDrop bool) {
			if scope != coreapp.ScopeSSH {
				return
			}
			s.ssh.FinishCatalogHostDrag(settleRect, externalDrop)
		},
	})

	s.ssh = sshview.New(sshview.Deps{
		App:                  s.core,
		Host:                 s,
		Theme:                theme.Current,
		ThemeEnv:             s.themeEnv,
		Surfaces:             s.surfaces,
		SaveWorkspace:        s.publishWorkspaceSnapshot,
		OnManagedUnavailable: s.catalog.ForgetManagedAsset,
		OnOpenFilesForHost: func(hostID string) {
			s.OpenFileSession(hostID)
		},
		OnAddHost: func() {
			s.catalog.OpenAddHost(coreapp.ScopeSSH)
		},
		OnEditHost: func(hostID string) {
			s.catalog.OpenEditHost(hostID)
		},
		OnRDPSettings:   s.catalog.OpenRDPSettings,
		RDPSettingsBusy: func() bool { return s.catalog.ActiveModal() != "" || s.hasSSHPrompt() },
		OnLastTabClosed: s.afterLastTabClosed,
		OnDirty:         s.Invalidate,
		AnimateStartupPane: func(c *ui.Context, pane ui.Element, primary bool) {
			part := splashSplitPane
			if primary {
				part = splashMainPane
			}
			s.splash.pose(c, pane, part)
		},
		AnimateStartupStatus: func(c *ui.Context, status ui.Element) {
			s.splash.pose(c, status, splashStatus)
		},
		CopyText: func(text string) error {
			return mygo.Clipboard.Write(mygotransfer.TextData(text))
		},
		ShortcutBinding: func(actionID string) string {
			if s.settings == nil {
				return ""
			}
			return s.settings.ShortcutBinding(actionID)
		},
		ToggleFullScreen: func() {
			if s.window != nil {
				s.window.ToggleFullScreen()
			}
		},
		WindowVisible: func() bool {
			// Offscreen hosts report visibility through Context.WindowHidden.
			// A native window can additionally be hidden by the tray.
			return !s.closing.Load() && (s.window == nil || s.window.IsVisible())
		},
		CatalogDrag: func() (sshview.CatalogHostDrag, bool, bool) {
			drag, ok := s.catalog.ActiveHostDrag(coreapp.ScopeSSH)
			if !ok {
				return sshview.CatalogHostDrag{}, false, false
			}
			return sshview.CatalogHostDrag{HostID: drag.HostID, Origin: drag.Origin}, true, drag.Released
		},
		OnCatalogDrop: func() {
			s.catalog.MarkExternalDrop(coreapp.ScopeSSH)
		},
		ResolveOSIcon: resolveOSIcon,
	})

	s.files = filesview.New(filesview.Deps{
		Conflicts: s.conflicts,
		App:       s.core,
		Host:      s,
		Dialogs:   s.dialogs,
		Theme:     theme.Current,
		ThemeEnv:  s.themeEnv,
		SaveFilePrefs: func(coreapp.FilePrefs) {
			s.filePrefsSave.dirty = true
			s.filePrefsSave.dirtyAt = time.Time{}
		},
		SaveWorkspace: s.publishWorkspaceSnapshot,
		OnDirty:       s.Invalidate,
		Context:       s.appCtx,
		CopyText:      desktophost.WriteClipboardText,
		ShowInFolder: func(p string) {
			mygo.Shell.ShowItemInFolder(p)
		},
		FormatLocale: desktophost.FormatLocale,
		OnEditHost: func(hostID string) {
			s.catalog.OpenEditHost(hostID)
		},
		OnActiveViewsChanged: s.syncActiveTransferViews,
		OnLastTabClosed:      s.afterLastTabClosed,
		DeferDragAction:      s.deferWorkspaceDragAction,
	})

	s.gateway = gatewayview.New(gatewayview.Deps{
		OpenExternal: mygo.Shell.OpenExternal,
		App:          s.core,
		Host:         s,
		Dialogs:      s.dialogs,
		ThemeEnv:     s.themeEnv,
		ExtraRuntimeRefs: func(gatewayID string) gatewayview.RuntimeRefPresence {
			return gatewayview.RuntimeRefPresence{
				Terminal: s.ssh.HasGatewayRef(gatewayID),
				Files:    s.files.HasGatewayRef(gatewayID),
			}
		},
		OnEditHost: func(scope coreapp.Scope, hostID string) {
			s.SwitchSection(sectionForScope(scope))
			s.catalog.OpenEditHost(hostID)
		},
		OnDirty: s.Invalidate,
	})

	s.mcp = mcpview.New(mcpview.Deps{
		App:            s.core,
		Host:           s,
		Dialogs:        s.dialogs,
		Theme:          theme.Current,
		ThemeEnv:       s.themeEnv,
		Surfaces:       s.surfaces,
		CopyText:       desktophost.WriteClipboardText,
		OpenInFolder:   func(p string) { mygo.Shell.ShowItemInFolder(p) },
		ShowMainWindow: s.showMainWindow,
		FormatLocale:   desktophost.FormatLocale,
		OnDirty: func() {
			s.Invalidate()
			s.refreshTray()
		},
		Workers: &s.workers,
	})

	s.settings = settingsview.New(settingsview.Deps{
		ExtensionIcon: func(c *ui.Context, id string) {
			switch id {
			case "jumpserver":
				catalogview.JumpServerIcon(c)
			default:
				gatewayview.ExtensionIcon(c, id)
			}
		},
		App:          s.core,
		Host:         s,
		Dialogs:      s.dialogs,
		Palette:      theme.Current,
		ThemeEnv:     s.themeEnv,
		Surfaces:     s.surfaces,
		LicenseTexts: cfg.LicenseTexts,
		AppVersion:   func() string { return version },

		SetLocale: func(locale string) { mygo.App.SetLocale(locale) },
		SetAppTheme: func(mode string) {
			source := mygo.ThemeSystem
			switch mode {
			case "light":
				source = mygo.ThemeLight
			case "dark":
				source = mygo.ThemeDark
			}
			mygo.Theme.SetSource(source)
		},
		SystemTheme: func() (bool, settingsview.SystemThemePreferences) {
			p := mygo.Theme.Preferences()
			return mygo.Theme.IsDark(), settingsview.SystemThemePreferences{
				Accent:             p.Accent,
				HighContrast:       p.HighContrast,
				ReduceTransparency: p.ReduceTransparency,
			}
		},
		CopyText: func(text string) error {
			return mygo.Clipboard.Write(mygotransfer.TextData(text))
		},
		OpenExternal:          func(url string) error { return mygo.Shell.OpenExternal(url) },
		CheckForUpdates:       s.checkForUpdates,
		OpenUpdateModal:       s.openUpdateModal,
		RequestRelaunch:       s.RequestRelaunch,
		UpdateSnapshot:        s.updater.Snapshot,
		AutomaticUpdateChecks: s.updater.AutomaticChecks,
		SetAutomaticUpdate: func(on bool) {
			s.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), s.updater.SetAutomaticChecks(on))
		},
		ConfigureUpdater: func(prefs coreapp.Preferences) {
			desktophost.ConfigureUpdater(desktophost.UpdateConfig{
				Prereleases:    prefs.UpdateChannel == "preview",
				SystemProxy:    prefs.UpdateSystemProxy,
				Mirror:         prefs.UpdateMirror,
				Ready:          s.core.ReadyChan(),
				AppCtx:         s.ctx,
				IsReady:        s.core.BusinessReady,
				UnavailableErr: errAppUnavailable,
			})
			if s.updater != nil {
				s.updater.ConfigChanged()
			}
		},
		ApplyBackgroundPrefs: s.applyBackgroundPreferences,

		PrepareExport:   s.prepareDesktopState,
		CheckThemeInUse: s.ssh.ImportedThemeUse,
		ExtraKeyUseRefs: func(keyID string) []string {
			return append(s.ssh.KeyUseRefs(keyID), s.files.KeyUseRefs(keyID)...)
		},
		IsBusy: func() bool {
			return s.isCatalogSaving() || s.catalog.Busy()
		},
		OnPrefsApplied: func(prefs coreapp.Preferences) {
			s.restoreSessionsFlag.Store(prefs.RestoreSessions)
			s.syncWindowMaterial()
			s.ssh.SyncCatalog()
			s.Invalidate()
		},
		OnTerminalConfigChanged: func() {
			s.ssh.SyncTerminalConfig()
			s.Invalidate()
		},
		ManagedPasswordCount: func() int { return s.catalog.ManagedPasswordCount() },
		OnPasswordsCleared: func(profileIDs []string) {
			s.catalog.LoadSources()
			ids := make(map[string]bool, len(profileIDs))
			for _, id := range profileIDs {
				ids[id] = true
			}
			s.files.ClearSavedPasswordFlags(ids)
			s.ssh.ClearSavedPasswordFlags(ids)
		},
		OnDirty: s.Invalidate,
	})
}

func (s *Shell) registerModalSources() {
	// Register shell's own modals and all six feature views in priority order.
	s.modals.Register(desktophost.ModalSourceFunc(func() string {
		if s.hasSSHPrompt() {
			return "ssh-prompt"
		}
		if s.quitConfirmOpen {
			return "quit-confirm"
		}
		if s.updateModalOpen {
			return "update-modal"
		}
		if s.terminalErrorAlert != nil {
			return "terminal-error"
		}
		if s.startupModalActive() {
			return "startup-unlock"
		}
		return ""
	}))
	s.modals.Register(s.catalog)
	s.modals.Register(s.files)
	s.modals.Register(s.ssh)
	s.modals.Register(s.gateway)
	s.modals.Register(s.mcp)
	s.modals.Register(s.settings)
}

// Run starts the native desktop application, boots internal/app, creates the
// main window, and runs MyGo's event loop until shutdown completes.
func Run(cfg Config) (runErr error) {
	RegisterOSLogos()
	directory, err := desktophost.ConfigureDataDirectory()
	if err != nil {
		return err
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	if err := nativeterm.Load(); err != nil {
		return locales.Errf("messageLoadNativeTerminal", err)
	}

	cfg.DataDir = directory
	s := New(cfg)
	bootErr := s.core.Boot(s.ctx)
	if !s.core.StorageReady() {
		if s.coreDirtyUnsub != nil {
			s.coreDirtyUnsub()
			s.coreDirtyUnsub = nil
		}
		_ = s.core.Close()
		s.cancel()
		if errcode.IsCode(bootErr, "messageProtectAppDataDirectory") {
			return bootErr
		}
		return locales.Errf("messageOpenAppDatabase", bootErr)
	}
	if toast := startupNoticeToast(s.core.StartupNotice()); toast != nil {
		s.ShowToast(*toast)
	}

	finish := sync.OnceFunc(func() {
		s.closing.Store(true)
		s.cancel()
		if s.updater != nil {
			s.updater.Close()
		}
		s.syncMCPApproverAttached(false)
		s.windowAtomic.Store(nil)
		if s.promptQueue != nil {
			s.promptQueue.CancelAll()
		}
		if s.coreDirtyUnsub != nil {
			s.coreDirtyUnsub()
			s.coreDirtyUnsub = nil
		}
		if s.core != nil {
			quitCtx, quitCancel := context.WithTimeout(context.Background(), 15*time.Second)
			runErr = errors.Join(runErr, s.core.Shutdown(quitCtx))
			quitCancel()
		}
		s.catalog.Close()
		s.ssh.Close()
		s.files.Close()
		s.gateway.ClearTransientState()
		s.gateway.Wait()
		s.mcp.Wait()
		s.settings.Close()
		s.workers.Wait()
	})
	defer finish()

	s.terminalError = s.core.LoadErrors().Terminal
	if err := s.settings.ApplyLoadedPreferences(); err != nil {
		s.settings.SetStartupError(err)
		s.startupViewErr = err
	}
	s.settings.ApplyUpdatePreferences()
	if err := s.attachMCP(cfg.NewMCPServer); err != nil {
		s.persistenceNotice(locales.Fn("messageUnableToInitializeMcp"), err)
	}

	mygo.Theme.SetSource([]mygo.ThemeSource{mygo.ThemeLight, mygo.ThemeDark, mygo.ThemeSystem}[s.settings.Appearance()])
	stopTokens := theme.OnChange(func(*theme.Theme) {
		s.Invalidate()
		s.tray.InvalidatePanel()
	})
	defer stopTokens()
	stopTerminal := termtheme.OnChange(func(*termtheme.Scheme) {
		s.Invalidate()
	})
	defer stopTerminal()
	stopAppearance := mygo.Theme.OnUpdated(func() {
		p := mygo.Theme.Preferences()
		s.highContrast = p.HighContrast
		s.reduceTransparency = p.ReduceTransparency
		s.settings.SyncAppearance()
		s.syncWindowMaterial()
	})
	defer stopAppearance()

	var stopMenuLocale func()
	defer func() {
		if stopMenuLocale != nil {
			stopMenuLocale()
		}
	}()

	var stopPowerResume func()
	defer func() {
		if stopPowerResume != nil {
			stopPowerResume()
		}
	}()

	openWindow := func() {
		p := mygo.Theme.Preferences()
		s.highContrast = p.HighContrast
		s.reduceTransparency = p.ReduceTransparency
		s.settings.SyncAppearance()
		t := theme.Current()
		material := desktophost.WindowVibrancy()
		transparent := desktophost.WindowContentVibrancy()
		backgroundColor := "#00000000"
		if !transparent {
			bg := t.Color.Bg.Window
			backgroundColor = fmt.Sprintf("#%02x%02x%02x", bg.R, bg.G, bg.B)
		}
		s.window = mygo.NewWindow(mygo.WindowOptions{
			Title:                "Burrow",
			Hidden:               true,
			Width:                int(t.Size.WindowWidth),
			Height:               int(t.Size.WindowHeight),
			MinWidth:             int(t.Size.WindowMinWidth),
			MinHeight:            int(t.Size.WindowMinHeight),
			TitleBarStyle:        mygo.TitleBarHidden,
			TitleBarHeight:       int(t.Size.Titlebar),
			TrafficLightPosition: &mygo.Point{X: 12, Y: int(t.Size.TrafficLightY)},
			BackgroundColor:      backgroundColor,
			Transparent:          transparent,
			Vibrancy:             material,
			Content:              ui.View(s.view),
		})
		s.windowAtomic.Store(s.window)
		s.window.OnHide(func() { s.ssh.SyncMonitorWindow(true) })
		s.window.OnMinimize(func() { s.ssh.SyncMonitorWindow(true) })
		resumeMonitor := func() {
			s.ssh.SyncMonitorWindow(!s.window.IsVisible() || s.window.IsMinimized())
		}
		s.window.OnShow(resumeMonitor)
		s.window.OnRestore(resumeMonitor)
		s.windowMaterial = material
		s.syncWindowMaterial()
		s.window.OnClose(func(e *mygo.CloseEvent) {
			if s.quitReady {
				return
			}
			e.PreventDefault()
			if s.prefs().WindowClose == "background" {
				if s.tray.Active() {
					s.hideMainWindow()
					return
				}
				s.reportTrayError(s.tray.Err())
			}
			s.invokeQuit()
		})
		if stopMenuLocale != nil {
			stopMenuLocale()
		}
		stopMenuLocale = s.installAppMenu()
		if err := s.syncTray(); err != nil {
			s.reportTrayError(err)
		}
		// Windows can build the first frame synchronously when shown. Choose the
		// startup surface before that frame, while initialization runs in parallel.
		s.beginStartup()
		s.showMainWindow()
		if s.updater != nil {
			if stopPowerResume != nil {
				stopPowerResume()
			}
			stopPowerResume = desktophost.OnPowerResume(s.updater.Reschedule)
			s.updater.Start()
		}
	}
	mygo.App.WhenReady(openWindow)

	stopSecondInstance := mygo.App.OnSecondInstance(func([]string, string) {
		s.splash.dismiss()
		s.showMainWindow()
	})
	defer stopSecondInstance()

	stopActivate := mygo.App.OnActivate(func(visible bool) {
		if !visible && s.ctx.Err() == nil {
			s.splash.dismiss()
			s.showMainWindow()
		}
	})
	defer stopActivate()

	stopQuit := mygo.App.OnBeforeQuit(s.handleBeforeQuit)
	defer stopQuit()

	stopShutdown := mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		s.destroyTray()
		s.closeConnections()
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

func (s *Shell) handleBeforeQuit(e *mygo.QuitEvent) {
	prevent := func() {
		if e != nil {
			e.PreventDefault()
		}
	}
	if e != nil && e.SessionEnding {
		// OS logout/shutdown ignores PreventDefault; terminate synchronously
		// without spawning async quit attempts onto the shutting-down loop.
		s.quitReady = true
		s.cancel()
		s.settings.CancelCredentialWork()
		s.catalog.ClearTransientState()
		return
	}
	if s.quitReady {
		// PrepareQuitResult already closed the store, vault, and core services;
		// never block or roll back the final quit handoff.
		s.settings.CancelCredentialWork()
		s.catalog.ClearTransientState()
		return
	}
	if !s.workspaceInitialized {
		if s.settings.IsBusy() {
			prevent()
			return
		}
		s.quitReady = true
		s.cancel()
		return
	}
	if s.settings.ProtectionChanging() || s.settings.ActiveModal() == "migration-dialog" && s.settings.IsBusy() {
		s.quitRelaunch = false
		prevent()
		return
	}
	if s.quitPending {
		prevent()
		return
	}
	if s.updater != nil && s.updater.IsInstalling() {
		prevent()
		s.blockQuitForUpdateInstall()
		return
	}
	if s.mcp.Busy() || s.settings.IsBusy() || s.catalog.Busy() || s.ssh.Busy() || s.gateway.Busy() || s.files.Busy() {
		s.resetQuitAttempt()
		s.discardRequestedMigration()
		prevent()
		s.ShowToast(desktophost.Toast{
			ID:        "work-before-quit",
			Tone:      uikit.ToneWarning,
			TitleText: locales.Key("messageAFileOrCredentialOperationIsInProgressWaitForItToFinish"),
		})
		if s.window != nil {
			s.showMainWindow()
			s.window.Invalidate()
		}
		return
	}
	prevent()
	s.beginQuitAttempt()
}

func (s *Shell) blockQuitForUpdateInstall() {
	s.resetQuitAttempt()
	s.discardRequestedMigration()
	s.ShowToast(desktophost.Toast{
		ID:        "update-installing-before-quit",
		Tone:      uikit.ToneWarning,
		TitleText: locales.Key("updateInstallingBeforeQuit"),
	})
	s.openUpdateModal()
}

func (s *Shell) beginQuitAttempt() {
	if s.updater != nil && !s.updater.PrepareQuit() {
		s.blockQuitForUpdateInstall()
		return
	}
	// An installation may have finished while the import was being staged.
	if s.core.MigrationStage() != "" && s.updater != nil && s.updater.Snapshot().Phase == desktophost.UpdateReadyToRelaunch {
		s.resetQuitAttempt()
		s.discardRequestedMigration()
		s.ShowToast(desktophost.Toast{
			ID:        "migration-update-pending",
			Tone:      uikit.ToneWarning,
			TitleText: locales.Key("migrationUpdatePending"),
		})
		s.openUpdateModal()
		return
	}
	if err := s.prepareDesktopState(); err != nil {
		s.abortQuitAttempt(err)
		return
	}

	wantRelaunch := s.quitRelaunch
	s.quitPending = true
	s.refreshTray()
	if s.promptQueue != nil {
		s.promptQueue.CancelPending()
	}
	s.workers.Go(func() {
		quitCtx, quitCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer quitCancel()
		relaunch, err := s.core.PrepareQuitResult(quitCtx)
		s.RunOnUI(func() {
			if err != nil && s.core.Context().Err() == nil {
				s.abortQuitAttempt(err)
				return
			}
			if err != nil {
				s.persistenceNotice(locales.Fn("messageUnableToSaveBeforeQuitting"), err)
			}
			s.quitPending = false
			s.quitReady = true
			s.quitRelaunch = false
			if relaunch || wantRelaunch {
				s.invokeRelaunch()
			} else {
				s.invokeQuit()
			}
		})
	})
}

func (s *Shell) abortQuitAttempt(err error) {
	s.resetQuitAttempt()
	s.discardRequestedMigration()
	if errcode.IsCode(err, "migrationScheduleFailed") {
		s.persistenceNotice(locales.Fn("migrationScheduleFailed"), errors.Unwrap(err))
	} else {
		s.persistenceNotice(locales.Fn("messageUnableToSaveBeforeQuitting"), err)
	}
	s.showMainWindow()
}

// --- host.ShellActions implementation ---

// Invalidate schedules a redraw of the main window if attached.
func (s *Shell) Invalidate() {
	if w := s.windowAtomic.Load(); w != nil {
		w.Invalidate()
	}
}

// RunOnUI marshals fn onto the main UI thread (or invokes the test dispatcher).
func (s *Shell) RunOnUI(fn func()) {
	if fn == nil || s.closing.Load() {
		return
	}
	if s.uiDispatch != nil {
		s.uiDispatch(fn)
		return
	}
	if w := s.windowAtomic.Load(); w != nil {
		w.Update(fn)
		return
	}
	if s.closing.Load() {
		return
	}
	s.fallbackUIMu.Lock()
	defer s.fallbackUIMu.Unlock()
	if s.closing.Load() {
		return
	}
	fn()
}

// ShowToast enqueues a transient notification onto the central shell toast queue.
func (s *Shell) ShowToast(toast desktophost.Toast) {
	s.toastsMu.Lock()
	if toast.ID != "" {
		for i := range s.pendingToasts {
			if s.pendingToasts[i].ID == toast.ID {
				s.pendingToasts[i] = toast
				s.toastsMu.Unlock()
				s.Invalidate()
				return
			}
		}
	}
	s.pendingToasts = append(s.pendingToasts, toast)
	s.toastsMu.Unlock()
	s.Invalidate()
}

func (s *Shell) flushToasts(c *ui.Context) {
	s.toastsMu.Lock()
	queued := s.pendingToasts
	s.pendingToasts = nil
	s.toastsMu.Unlock()
	for _, toast := range queued {
		uikit.Toast(c, toast.ToUIKitProps())
	}
}

// OpenHostSession switches to the SSH section and opens a session tab for hostID.
func (s *Shell) OpenHostSession(hostID string) {
	if hostID == "" {
		return
	}
	s.SwitchSection(desktophost.SectionSSH)
	s.ssh.OpenHost(hostID)
	s.Invalidate()
}

// OpenFileSession switches to the Files section and opens a file session for hostID.
func (s *Shell) OpenFileSession(hostID string) {
	if hostID == "" {
		return
	}
	s.SwitchSection(desktophost.SectionFiles)
	s.files.OpenHost(hostID)
	s.Invalidate()
}

// RevealAgentSession switches to MCP Live AI Sessions and selects sessionID.
func (s *Shell) RevealAgentSession(sessionID string) {
	s.mcp.RevealSession(sessionID)
	s.Invalidate()
}

// CurrentSection returns the currently visible top-level section (Settings overlays
// the remembered workspace section while open).
func (s *Shell) CurrentSection() desktophost.Section {
	if s.settingsOpen {
		return desktophost.SectionSettings
	}
	return s.section
}

// SwitchSection switches the active top-level section and cleans up transient state.
func (s *Shell) SwitchSection(target desktophost.Section) {
	if target == desktophost.SectionSettings {
		s.openSettings()
		return
	}
	if s.CurrentSection() == target {
		return
	}
	if s.section == desktophost.SectionGateways {
		s.gateway.CancelTest()
	}
	if s.settingsOpen {
		s.settingsPrevFocus = ui.Handle{}
		s.closeSettings()
	}
	s.clearWorkspaceGestures()
	s.mcp.ClearTransientState()
	s.section = target
	s.focusWorkspace()
	s.Invalidate()
}

// RequestQuit triggers the native application quit flow.
func (s *Shell) RequestQuit() {
	s.invokeQuit()
}

// RequestRelaunch triggers an application quit followed by relaunch once
// quit preparation succeeds (for example after installing a software update).
func (s *Shell) RequestRelaunch() {
	s.quitRelaunch = true
	if !s.workspaceInitialized {
		s.invokeRelaunch()
		return
	}
	s.invokeQuit()
}

func (s *Shell) invokeQuit() {
	if s.quitHost != nil {
		s.quitHost()
		return
	}
	desktophost.Quit()
}

func (s *Shell) invokeRelaunch() {
	if s.relaunchHost != nil {
		s.relaunchHost()
		return
	}
	desktophost.Relaunch()
}

// AnyModalOpen reports whether any registered view or shell modal is open.
func (s *Shell) AnyModalOpen() bool {
	return s.modals.AnyOpen()
}

// ActiveModal returns the first open modal identifier across the central
// ModalRegistry, or "" when no modal is open.
func (s *Shell) ActiveModal() string {
	return s.modals.ActiveModal()
}

// --- Workspace navigation, settings overlay, theme, and root view ---

func (s *Shell) appCtx() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

func (s *Shell) prefs() coreapp.Preferences {
	if s.settings != nil {
		return s.settings.Preferences()
	}
	if s.core != nil {
		return s.core.Preferences()
	}
	return coreapp.DefaultPreferences()
}

func (s *Shell) themeEnv() desktophost.ThemeEnv {
	prefs := s.prefs()
	return desktophost.ThemeEnv{
		Tokens:             theme.Current(),
		UITheme:            s.uiTheme,
		Translucency:       prefs.Translucency,
		ReduceTransparency: s.reduceTransparency,
		HighContrast:       s.highContrast,
		ReduceMotion:       prefs.ReduceMotion,
	}
}

func (s *Shell) surfaceTranslucent(c *ui.Context) bool {
	return s.themeEnv().SurfaceTranslucent(c)
}

func (s *Shell) reduceMotion(c *ui.Context) bool {
	return s.themeEnv().ReducedMotion(c)
}

func (s *Shell) motion(c *ui.Context) uikit.MotionMode {
	return s.themeEnv().Motion(c)
}

func (s *Shell) syncWindowMaterial() {
	if s.window == nil {
		return
	}
	material := desktophost.DesiredWindowVibrancy(s.themeEnv().TranslucencyEnabled())
	if material != s.windowMaterial {
		s.windowMaterial = material
		s.window.SetVibrancy(material)
	}
}

func (s *Shell) openSettings() {
	if s.settingsOpen {
		return
	}
	if s.section == desktophost.SectionGateways {
		s.gateway.CancelTest()
	}
	s.settingsReturnSection = s.section
	if s.section == desktophost.SectionFiles {
		s.settingsPrevFocus = s.files.ActiveFocusHandle()
	} else {
		s.settingsPrevFocus = ui.Handle{}
	}
	s.clearWorkspaceGestures()
	s.settingsOpen = true
	s.settings.FocusSearch()
}

func (s *Shell) openSettingsCategory(cat settingsview.Category) {
	s.openSettings()
	s.settings.SetCategory(cat)
}

func (s *Shell) closeSettings() {
	if !s.settingsOpen {
		return
	}
	previousFocus := s.settingsPrevFocus
	s.settingsOpen = false
	s.settingsPrevFocus = ui.Handle{}
	s.settings.ClearTransientState()
	if previousFocus != (ui.Handle{}) {
		previousFocus.Focus()
	} else if s.section == desktophost.SectionSSH {
		s.ssh.FocusActive()
	}
}

func (s *Shell) focusWorkspace() {
	switch s.CurrentSection() {
	case desktophost.SectionSSH:
		s.ssh.FocusActive()
	case desktophost.SectionFiles:
		s.files.FocusActivePane()
	}
}

func (s *Shell) clearWorkspaceGestures() {
	if s.catalog != nil {
		s.catalog.ClearTransientState()
	}
	if s.ssh != nil {
		s.ssh.ClearTransientGestures()
	}
	if s.files != nil {
		s.files.ClearTransientGestures()
	}
}

func (s *Shell) deferWorkspaceDragAction(action func()) bool {
	if s.ssh != nil && s.ssh.DeferDragAction(action) {
		return true
	}
	if s.files != nil && s.files.DeferDragAction(action) {
		return true
	}
	return false
}

func (s *Shell) interactionBlocked() bool {
	return s.quitPending || s.quitReady || s.core.Phase() == coreapp.PhaseQuitting ||
		s.isCatalogSaving() ||
		(s.catalog != nil && s.catalog.SiteDeletionPending()) ||
		(s.settings != nil && s.settings.InteractionBlocked())
}

func (s *Shell) view(c *ui.Context) {
	s.highContrast = c.Preferences().HighContrast
	s.advanceStartupSplash(c)
	if !s.workspaceVisible() {
		if s.splash.visible {
			s.startupSplashOverlay(c)
		} else {
			s.uiTheme = uikit.Install(c)
			s.settings.RenderUnlockScreen(c)
		}
		return
	}

	s.mcp.Tick(c)
	t := theme.Current()
	s.uiTheme = uikit.Install(c)
	uikit.SetBackdropTranslucent(c, s.surfaceTranslucent(c))

	background := uikit.Color(t.Color.Bg.Window)
	headerBackground, contentBackground := ui.Transparent, ui.Transparent
	if s.themeEnv().TranslucencyEnabled() && c.Vibrancy() {
		switch runtime.GOOS {
		case "darwin":
			if c.Preferences().HighContrast {
				background = background.Alpha(t.Opacity.WindowTint)
			} else {
				background = ui.Transparent
			}
		case "windows":
			background = ui.Transparent
		default:
			headerBackground = background.Alpha(t.Opacity.TitlebarTint)
			contentBackground = background
			background = ui.Transparent
		}
	}
	c.Root().Background(background)
	handoff := s.splash.behindWorkspace()
	if handoff {
		s.drawStartupSplash(c)
		headerBackground, contentBackground = ui.Transparent, ui.Transparent
	}

	root := ui.Column(c).Fill()
	if handoff {
		// MyGo paints absolute children after flow siblings. Keep the workspace
		// above the splash artwork while both occupy the full client area.
		root.Absolute().Top(0).Left(0)
	}
	x, y, _ := root.PointerPosition()
	s.pointer = ui.Point{X: x, Y: y}

	if s.splash.returnFocus {
		s.splash.returnFocus = false
		if !s.interactionBlocked() {
			s.focusWorkspace()
		}
	}
	if !s.interactionBlocked() && !s.splash.visible {
		s.appShortcuts(c)
	}

	active := s.CurrentSection()
	s.ssh.BeginFrame(c, s.pointer, active == desktophost.SectionSSH)
	if active.HasCatalog() {
		s.catalog.BeginFrame(c, scopeForSection(active))
	}
	s.enforcePaneMinimum(c)
	s.files.Tick()
	s.settings.Tick(c)
	s.tickFilePreferences(c)
	s.tickWorkspace(c)

	shown := float32(1)
	if active.HasCatalog() {
		shown = s.catalog.AnimateSidebarShown(root, scopeForSection(active))
	}

	root.Children(func() {
		header := ui.Column(c).Key(pageHeaderKey(active)).FillWidth().Shrink(0).Background(headerBackground)
		s.splash.pose(c, header, splashTabs)
		header.Children(func() {
			switch active {
			case desktophost.SectionSSH:
				s.sshTitleBar(c, shown)
			case desktophost.SectionFiles:
				s.fileTitleBar(c, shown)
			case desktophost.SectionGateways:
				uikit.TitleBar(c).FillWidth().Children(func() {
					label := locales.T("messageCollapseGatewaySidebar")
					if s.gateway.SidebarCollapsed() {
						label = locales.T("messageExpandGatewaySidebar")
					}
					s.sidebarToggleButton(c, 0, label, s.gateway.ToggleSidebar)
				})
			case desktophost.SectionMCP, desktophost.SectionSettings:
				uikit.TitleBar(c).FillWidth()
			}
		})
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Background(contentBackground).Children(func() {
			s.navigation(c)
			content := ui.Box(c).Key(active).Grow(1).MinWidth(0).FillHeight()
			if !active.HasCatalog() {
				s.splash.pose(c, content, splashMainPane)
			}
			content.Children(func() {
				switch active {
				case desktophost.SectionSSH:
					s.sshWorkspacePanel(c, shown)
				case desktophost.SectionFiles:
					s.filesWorkspacePanel(c)
				case desktophost.SectionMCP:
					ui.Box(c).Fill().Padding(0, uikit.WorkspaceGap, uikit.WorkspaceGap, 0).Children(func() { s.mcp.Render(c) })
				case desktophost.SectionGateways:
					s.gateway.Render(c)
				case desktophost.SectionSettings:
					ui.Box(c).Fill().Padding(0, uikit.WorkspaceGap, uikit.WorkspaceGap, 0).Children(func() { s.settings.Render(c) })
				}
			})
		})
		if active == desktophost.SectionSSH {
			s.ssh.RenderDragOverlay(c)
		}
		if active == desktophost.SectionFiles {
			s.files.RenderDragOverlay(c)
		}
		if active.HasCatalog() {
			s.catalog.RenderDragOverlay(c, scopeForSection(active))
		}
	})

	if s.terminalError != nil {
		if s.settingsOpen {
			s.settings.SetNotice(locales.ErrorText(s.terminalError))
		}
		s.ShowToast(desktophost.Toast{
			ID:         "terminal-settings-error",
			TitleText:  locales.Key("messageTerminalSettings"),
			DetailText: locales.ErrorText(s.terminalError),
			Tone:       uikit.ToneDanger,
		})
		s.terminalError = nil
	}

	if active.HasCatalog() {
		s.catalog.RenderModals(c)
	}
	if active == desktophost.SectionFiles || s.files.ActiveModal() == "file-conflict" {
		s.files.RenderModals(c)
	}
	s.mcp.RenderModals(c)
	s.gateway.RenderModals(c)
	s.renderSSHPromptModal(c)
	s.ssh.RenderModals(c)
	s.settings.RenderModals(c)
	s.renderUpdateModal(c)
	s.renderQuitConfirmModal(c)
	s.renderTerminalErrorModal(c)

	s.flushToasts(c)
	uikit.ToastViewport(c, s.motion(c))
	if s.interactionBlocked() {
		ui.Overlay(c.Key("application-input-shield"), func() {
			uikit.InputShield(c).Modal().AutoFocus().Role(ui.RoleStatus).Label(locales.T("messageProcessing2"))
		})
	}
	if s.splash.visible {
		s.startupSplashOverlay(c)
	}
}

func (s *Shell) navigation(c *ui.Context) {
	rail := uikit.Rail(c)
	s.splash.pose(c, rail, splashRail)
	rail.Children(func() {
		s.navigationButton(c, desktophost.SectionSSH, locales.T("messageRemoteSessions"), terminalIcon)
		s.navigationButton(c, desktophost.SectionFiles, "SFTP / FTP", filesIcon)
		s.navigationButton(c, desktophost.SectionGateways, locales.T("gatewaysTitle"), routeIcon)
		s.navigationButton(c, desktophost.SectionMCP, "MCP", mcpIcon)
		ui.Spacer(c).DragWindow()
		s.navigationButton(c, desktophost.SectionSettings, locales.T("settingsTitle"), settingsIcon)
	})
}

func (s *Shell) navigationButton(c *ui.Context, target desktophost.Section, label string, icon *ui.SVG) {
	props := uikit.RailButtonProps{
		Motion:   s.motion(c),
		Key:      label,
		Label:    label,
		Icon:     icon,
		Selected: s.CurrentSection() == target,
	}
	if target == desktophost.SectionSettings {
		props.Handle = &s.settingsButton
	}
	button := uikit.RailButton(c, props).OnClick(func() {
		opening := target == desktophost.SectionSettings && !s.settingsOpen
		s.SwitchSection(target)
		if opening {
			s.settingsPrevFocus = s.settingsButton
		}
	})
	if target == desktophost.SectionMCP && s.mcp != nil {
		t := theme.Current()
		dotTarget := float32(0)
		onLiveSessions := s.CurrentSection() == desktophost.SectionMCP && s.mcp.ActiveTab() == mcpview.TabSessions
		_, running, unread := s.mcp.ActiveAgentCounts()
		if running > 0 || (unread > 0 && !onLiveSessions) {
			dotTarget = 1
		}
		uikit.DrawFadeOver(c, button, "mcp-agent-dot", dotTarget, t.Motion.Duration.Focus, func(p *ui.Painter, r ui.Rect, opacity float32) {
			size := t.Size.DotSm
			p.Fill(ui.Rect{X: r.X + r.W - size - 4, Y: r.Y + 4, W: size, H: size},
				uikit.Color(t.Color.Accent.Default).Alpha(opacity), size/2)
		})
	}
	if target == desktophost.SectionSettings && s.updater != nil {
		t := theme.Current()
		dotTarget := float32(0)
		onAbout := s.CurrentSection() == desktophost.SectionSettings && s.settings.Category() == settingsview.CategoryAbout
		if s.updater.Snapshot().HasAttention && !onAbout && !s.updateModalOpen {
			dotTarget = 1
		}
		uikit.DrawFadeOver(c, button, "settings-update-dot", dotTarget, t.Motion.Duration.Focus, func(p *ui.Painter, r ui.Rect, opacity float32) {
			size := t.Size.DotSm
			p.Fill(ui.Rect{X: r.X + r.W - size - 4, Y: r.Y + 4, W: size, H: size},
				uikit.Color(t.Color.Accent.Default).Alpha(opacity), size/2)
		})
	}
}

func (s *Shell) titleBarSidebarToggle(c *ui.Context, scope coreapp.Scope, shown float32, collapseLabel, expandLabel string) {
	label := collapseLabel
	if s.catalog.SidebarCollapsed(scope) {
		label = expandLabel
	}
	s.sidebarToggleButton(c, (s.catalog.SidebarWidth(scope)+uikit.WorkspaceGap)*shown, label, func() { s.catalog.ToggleSidebar(scope) })
}

func (s *Shell) sidebarToggleButton(c *ui.Context, tabInset float32, label string, toggle func()) {
	uikit.TitleBarLeading(c, theme.Current().Size.Rail+tabInset).Children(func() {
		uikit.IconButton(c, sidebarIcon, uikit.IconButtonProps{
			Key: "sidebar-toggle", Label: label, Variant: uikit.IconOnWindow,
			Disabled: s.CurrentSection() == desktophost.SectionSettings,
		}).OnClick(toggle)
	})
}

func (s *Shell) sshTitleBar(c *ui.Context, shown float32) {
	uikit.TitleBar(c).Children(func() {
		s.titleBarSidebarToggle(c, coreapp.ScopeSSH, shown, locales.T("messageCollapseSessionSidebar"), locales.T("messageExpandSessionSidebar"))
		s.ssh.RenderTabs(c)
		uikit.TitleBarActions(c).Children(func() {
			s.mcp.RenderAgentPopover(c)
			s.ssh.RenderTitleBarActions(c)
		})
	})
}

func (s *Shell) fileTitleBar(c *ui.Context, shown float32) {
	sessions, _, _ := s.mcp.ActiveAgentCounts()
	opts := filesview.TitleBarOptions{
		Leading: func(c *ui.Context) {
			s.titleBarSidebarToggle(c, coreapp.ScopeFiles, shown, locales.T("messageCollapseSiteSidebar"), locales.T("messageExpandSiteSidebar"))
		},
	}
	if sessions > 0 {
		opts.Trailing = func(c *ui.Context) {
			s.mcp.RenderAgentPopover(c)
		}
	}
	s.files.RenderTitleBar(c, opts)
}

func (s *Shell) sshWorkspacePanel(c *ui.Context, shown float32) {
	t := theme.Current()
	panel := uikit.Workspace(c, desktophost.SectionSSH)
	panel.Children(func() {
		sidebar := s.catalog.RenderSidebar(c, coreapp.ScopeSSH)
		s.splash.pose(c, sidebar, splashSidebar)
		width, height := c.Size()
		sidebarWidth := (s.catalog.SidebarWidth(coreapp.ScopeSSH) + uikit.WorkspaceGap) * shown
		available := ui.Point{
			X: max(0, width-t.Size.Rail-uikit.WorkspaceGap-sidebarWidth),
			Y: max(0, height-max(t.Size.Titlebar, c.TitleBar().Height)-uikit.WorkspaceGap),
		}
		s.ssh.RenderWorkspace(c, available)
		s.catalog.RenderSidebarResizeHandle(c, coreapp.ScopeSSH)
	})
}

func (s *Shell) filesWorkspacePanel(c *ui.Context) {
	panel := uikit.Workspace(c, desktophost.SectionFiles)
	panel.Children(func() {
		sidebar := s.catalog.RenderSidebar(c, coreapp.ScopeFiles)
		s.splash.pose(c, sidebar, splashSidebar)
		ws := s.files.Render(c)
		s.splash.pose(c, ws, splashMainPane)
		s.catalog.RenderSidebarResizeHandle(c, coreapp.ScopeFiles)
	})
}

func (s *Shell) enforcePaneMinimum(c *ui.Context) {
	if s.window == nil {
		return
	}
	t := theme.Current()
	active := s.CurrentSection()
	minimum := ui.Point{X: t.Size.PaneMinWidth, Y: t.Size.PaneMinHeight}
	if active == desktophost.SectionFiles {
		minimum.X = t.Size.PaneMinRemote
		if s.files.FilePrefs().LocalPaneOpen {
			minimum.X += t.Size.PaneMinLocal + uikit.WorkspaceGap
		}
	} else if active == desktophost.SectionSSH {
		minimum = s.ssh.MinimumSize()
	}
	width := minimum.X + t.Size.Rail + uikit.WorkspaceGap
	if active.HasCatalog() {
		scope := scopeForSection(active)
		if !s.catalog.SidebarCollapsed(scope) {
			width += s.catalog.SidebarWidth(scope) + uikit.WorkspaceGap
		}
	}
	size := [2]int{
		max(int(t.Size.WindowMinWidth), int(math.Ceil(float64(width)))),
		max(int(t.Size.WindowMinHeight), int(minimum.Y+t.Size.Titlebar+uikit.WorkspaceGap)),
	}
	if size == s.minimumWindow {
		return
	}
	s.minimumWindow = size
	s.window.SetMinimumSize(size[0], size[1])
	w, h := c.Size()
	if w < float32(size[0]) || h < float32(size[1]) {
		s.window.SetContentSize(max(int(w), size[0]), max(int(h), size[1]))
	}
}

func sectionForScope(scope coreapp.Scope) desktophost.Section {
	if scope == coreapp.ScopeFiles {
		return desktophost.SectionFiles
	}
	return desktophost.SectionSSH
}
