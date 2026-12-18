package shell

import (
	"context"
	"strings"
	"time"

	coreapp "github.com/zeroy1024/Burrow/internal/app"
	mcpctrl "github.com/zeroy1024/Burrow/internal/app/mcp"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
)

var errAppUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

func (s *Shell) businessReady() bool {
	return s.core != nil && s.core.BusinessReady()
}

func (s *Shell) discardRequestedMigration() {
	if s.core.MigrationStage() == "" {
		return
	}
	if err := s.core.CancelMigration(); err != nil {
		s.persistenceNotice(locales.Fn("migrationCleanupFailed"), err)
	}
	s.refreshTray()
}

func (s *Shell) startupModalActive() bool {
	if s.startupViewErr != nil || s.core.StartupError() != nil {
		return true
	}
	status := s.core.VaultStatus()
	switch s.core.Phase() {
	case coreapp.PhaseLocked:
		return status.Blocked || !status.Unlocked
	case coreapp.PhaseMigrating:
		return status.State == "pending_migration"
	default:
		return false
	}
}

func (s *Shell) workspaceVisible() bool {
	return s.workspaceInitialized && !s.startupModalActive()
}

func (s *Shell) observeLifecycle() {
	if err := s.core.StartupError(); err != nil && s.startupViewErr == nil {
		s.settings.SetStartupError(err)
	}
	if s.workspaceInitialized && s.core.VaultStatus().Blocked {
		s.gateway.ClearSecrets()
		s.settings.CancelCredentialWork()
	}
	if s.businessReady() && !s.workspaceInitialized && s.startupViewErr == nil {
		if err := s.initializeWorkspace(); err != nil {
			s.startupViewErr = err
			s.settings.SetStartupError(err)
		}
	}
	if s.updater != nil {
		ready := s.businessReady()
		s.updater.NotifyReadyChanged(ready)
		if !ready && s.updateModalOpen && !s.updater.IsInstalling() {
			s.updateModalOpen = false
		}
	}
	s.refreshTray()
}

func (s *Shell) initializeWorkspace() error {
	if err := s.files.SyncFilePrefs(); err != nil {
		return err
	}
	loadErrs := s.core.LoadErrors()
	if loadErrs.HostFacts != nil {
		s.persistenceNotice(locales.Fn("messageUnableToReadHostInformation"), loadErrs.HostFacts)
	}
	s.catalog.LoadSources()
	if missing := s.core.PluginPreflight(s.catalog.HasSources(), true); len(missing) > 0 {
		s.ShowToast(desktophost.Toast{
			ID: "required-plugins", TitleText: locales.Key("pluginPreflight"), Detail: strings.Join(missing, ", "),
			Tone: uikit.ToneWarning, ActionText: locales.Key("pluginManage"), Timeout: 12 * time.Second,
			OnAction: func() { s.openSettingsCategory(settingsview.CategoryPlugins) },
		})
	}
	s.savedWorkspace = s.core.SavedWorkspace()
	s.restoreWorkspace()
	// Until restoration succeeds the shell has no workspace to save on exit.
	s.core.SetWorkspaceSnapshot(s.cachedWorkspaceSnapshot)
	prefs := s.prefs()
	s.restoreSessionsFlag.Store(prefs.RestoreSessions)
	if prefs.RestoreSessions {
		s.core.ReconcileTransfers(s.files.ActiveViewIDs())
	} else {
		s.core.ReconcileTransfers(nil)
	}
	s.ssh.SyncCatalog()
	s.ssh.SyncTerminalConfig()
	s.terminalError = loadErrs.Terminal
	s.workspaceInitialized = true
	if s.ssh.TabCount() > 0 && s.section == desktophost.SectionSSH {
		s.ssh.SelectTab(s.ssh.ActiveTabIndex())
	}
	return nil
}

func (s *Shell) beginStartup() {
	if s.businessReady() && s.startupViewErr == nil {
		s.splash.arm()
	}
	s.observeLifecycle()
}

// attachMCP presents the same controller used by a headless host.
func (s *Shell) attachMCP(newServer mcpctrl.ServerFactory) error {
	ctrl, err := mcpctrl.New(s.core, newServer, mcpctrl.Options{
		QueuePolicyApprovals: true,
		ApprovalTimeout:      2 * time.Minute,
		OnStorageFault: func(err error) {
			s.persistenceNotice(locales.Fn("messageUnableToSaveMcpTask"), err)
		},
		OnStartFault: func(err error) {
			s.persistenceNotice(locales.Fn("messageUnableToStartTheMcpService"), err)
		},
	})
	if err != nil {
		return err
	}
	s.mcpCtrl = ctrl
	s.mcp.SetController(ctrl)
	return nil
}

func (s *Shell) syncMCPApproverAttached(attached bool) {
	// Opening a window must not opt ordinary SSH calls into blanket approval.
	if !attached && s.mcpCtrl != nil {
		s.mcpCtrl.DetachApprover()
	}
}

func (s *Shell) handleCoreDirty(topic coreapp.Topic) {
	if s.ctx != nil && s.ctx.Err() != nil {
		return
	}
	if topic.Has(coreapp.TopicCatalog) {
		s.catalogDirty.Store(true)
	}
	if topic.Has(coreapp.TopicTransfer) {
		s.transferDirty.Store(true)
	}
	if topic.Has(coreapp.TopicMCP) {
		s.mcpDirty.Store(true)
	}
	if topic.Has(coreapp.TopicLifecycle) {
		s.lifecycleDirty.Store(true)
	}
	if s.dirtyPending.Swap(true) {
		return
	}
	w := s.windowAtomic.Load()
	if w == nil {
		s.dirtyPending.Store(false)
		return
	}
	w.Update(func() {
		s.dirtyPending.Store(false)
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		if s.catalogDirty.Swap(false) {
			s.ssh.SyncCatalog()
			if s.core != nil {
				s.restoreSessionsFlag.Store(s.core.Preferences().RestoreSessions)
			}
		}
		if s.transferDirty.Swap(false) {
			s.files.Tick()
		}
		if s.mcpDirty.Swap(false) {
			s.mcp.SyncFromController()
			s.refreshTray()
		}
		if s.lifecycleDirty.Swap(false) {
			s.observeLifecycle()
		}
		w.Invalidate()
		s.tray.InvalidatePanel()
	})
}

func (s *Shell) closeConnections() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.files != nil {
		s.files.Close()
	}
	if s.ssh != nil {
		s.ssh.Close()
	}
	s.promptUI.secret = ""
	if s.promptQueue != nil {
		s.promptQueue.CancelAll()
	}
	if s.core != nil {
		s.core.CloseInteractiveSessions()
	}
}

func (s *Shell) resetQuitAttempt() {
	s.quitReady, s.quitPending, s.quitRelaunch = false, false, false
	if s.updater != nil {
		s.updater.CancelPrepareQuit()
	}
	s.refreshTray()
}

// OnEnterBackground forwards OS background suspension to internal/app.
func (s *Shell) OnEnterBackground(ctx context.Context) error {
	if s.core == nil {
		return nil
	}
	s.syncMCPApproverAttached(false)
	return s.core.EnterBackground(ctx)
}

// OnEnterForeground forwards OS foreground resume to internal/app.
func (s *Shell) OnEnterForeground(ctx context.Context) error {
	if s.core == nil {
		return nil
	}
	if s.window != nil && s.window.IsVisible() {
		s.syncMCPApproverAttached(true)
	}
	return s.core.EnterForeground(ctx)
}

// OnTrimMemory forwards OS memory-pressure trimming to internal/app.
func (s *Shell) OnTrimMemory(level coreapp.MemoryPressure) {
	if s.core != nil {
		s.core.TrimMemory(level)
	}
}

func startupNoticeToast(notice *coreapp.StartupNotice) *desktophost.Toast {
	if notice == nil {
		return nil
	}
	switch notice.ID {
	case "migration-rolled-back":
		t := settingsview.MigrationRollbackToast(notice.Err)
		return &t
	case "migration-cleanup":
		return &desktophost.Toast{
			ID:         "migration-cleanup",
			TitleText:  locales.Key("migrationCleanupFailed"),
			DetailText: locales.ErrorText(notice.Err),
			Tone:       uikit.ToneWarning,
		}
	case "migration-imported":
		toast := desktophost.Toast{
			ID:         "migration-imported",
			TitleText:  locales.Key("migrationImported"),
			DetailText: locales.Format(locales.Fn("migrationBackupLocation"), notice.BackupPath),
			Tone:       uikit.ToneSuccess,
		}
		if notice.Err != nil {
			toast.Tone = uikit.ToneWarning
			toast.DetailText = locales.Format(locales.Fn("migrationBackupSyncFailed"), notice.BackupPath, notice.Err)
		}
		return &toast
	default:
		return nil
	}
}
