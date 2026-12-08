package shell

import (
	"context"
	"errors"

	coreapp "github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

var errAppUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

type shellSecurityState struct {
	ready           bool
	initialized     bool
	busy            bool
	migration       bool
	requirePassword bool
	status          string
}

func (s *Shell) lifecyclePhase() coreapp.Phase {
	if s.quitPending || s.quitReady ||
		(s.core != nil && s.core.Transfer().Snapshot().Quitting) ||
		(s.ctx != nil && s.ctx.Err() != nil) {
		return coreapp.PhaseQuitting
	}
	if !s.security.ready {
		if s.security.migration || s.security.status == "migration" {
			return coreapp.PhaseMigrating
		}
		if s.security.status == "locked" || s.security.status == "blocked" || s.security.requirePassword {
			return coreapp.PhaseLocked
		}
		return coreapp.PhaseBooting
	}
	if s.core != nil && s.core.Catalog().VaultStatus().Changing {
		return coreapp.PhaseLocked
	}
	if s.stagedMigrationDir() != "" {
		return coreapp.PhaseMigrating
	}
	return coreapp.PhaseReady
}

func (s *Shell) businessReady() bool {
	return s.lifecyclePhase() == coreapp.PhaseReady
}

// syncLifecycle publishes the UI-thread lifecycle phase for background readers
// such as the updater and closes updateReadyCh on first entry into PhaseReady.
func (s *Shell) syncLifecycle() {
	phase := s.lifecyclePhase()
	s.publishedPhase.Store(uint32(phase))
	if s.core != nil {
		s.core.SetPhase(phase)
	}
	if phase == coreapp.PhaseReady && s.updateReadyCh != nil {
		s.updateReadyOnce.Do(func() { close(s.updateReadyCh) })
	}
}

func (s *Shell) updatesAllowed() bool {
	if s.core != nil {
		return s.core.BusinessReady()
	}
	return coreapp.Phase(s.publishedPhase.Load()) == coreapp.PhaseReady
}

func (s *Shell) stagedMigrationDir() string {
	if s.migrationStage != "" {
		return s.migrationStage
	}
	if s.settings != nil {
		return s.settings.StagedMigration()
	}
	return ""
}

func (s *Shell) takeStagedMigrationDir() string {
	stage := s.migrationStage
	s.migrationStage = ""
	if s.settings != nil {
		if fromSettings := s.settings.TakeStagedMigration(); stage == "" {
			stage = fromSettings
		}
	}
	return stage
}

func (s *Shell) discardRequestedMigration() {
	s.migrationStage = ""
	if s.settings != nil {
		s.settings.DiscardStagedMigration()
	}
	s.syncLifecycle()
	s.refreshTray()
}

func (s *Shell) startupModalActive() bool {
	if s.security.ready {
		return false
	}
	switch s.security.status {
	case "locked", "migration", "blocked":
		return true
	default:
		return false
	}
}

func (s *Shell) initializeBusiness() error {
	if s.security.initialized {
		return errors.New("application already initialized")
	}
	if s.core == nil {
		return errors.New("application core is unavailable")
	}
	loadErrs := s.core.Catalog().LoadErrors()
	if loadErrs.Preferences != nil {
		return loadErrs.Preferences
	}
	if loadErrs.Catalog != nil {
		return loadErrs.Catalog
	}
	if wsErr := s.core.WorkspaceLoadErr(); wsErr != nil {
		return wsErr
	}
	if err := s.files.SyncFilePrefs(); err != nil {
		return err
	}
	if loadErrs.HostFacts != nil {
		s.persistenceNotice(locales.Fn("messageUnableToReadHostInformation"), loadErrs.HostFacts)
	}
	s.savedWorkspace = s.core.SavedWorkspace()
	s.restoreWorkspace()
	if err := s.core.Transfer().Snapshot().StoreErr; err != nil {
		return err
	}
	prefs := s.prefs()
	s.restoreSessionsFlag.Store(prefs.RestoreSessions)
	if prefs.RestoreSessions {
		s.core.Transfer().ReconcileViews(s.files.ActiveViewIDs())
	} else {
		s.core.Transfer().ReconcileViews(nil)
	}
	s.core.Transfer().SetMaxConcurrent(prefs.TransferParallel)

	s.ssh.SyncCatalog()
	s.ssh.SyncTerminalConfig()
	s.terminalError = loadErrs.Terminal

	s.security.initialized = true
	s.security.ready = true
	s.security.status = "ready"
	s.security.migration = false
	s.syncLifecycle()

	if err := s.initMCPBackend(); err != nil {
		s.persistenceNotice(locales.Fn("messageUnableToInitializeMcp"), err)
	}
	if s.ssh.TabCount() > 0 && s.section == desktophost.SectionSSH {
		s.ssh.SelectTab(s.ssh.ActiveTabIndex())
	}
	s.startMCPBackend()
	s.refreshTray()
	return nil
}

func (s *Shell) completeStartup(err error) {
	s.security.busy = false
	if s.ctx != nil && s.ctx.Err() != nil {
		return
	}
	if err == nil {
		err = s.initializeBusiness()
	}
	if err != nil {
		s.security.ready = false
		s.security.status = "blocked"
		if s.settings != nil {
			s.settings.SetStartupError(err)
		}
		s.syncLifecycle()
	}
	s.Invalidate()
}

// syncBootState aligns Shell's startup security state with the result of
// s.core.Boot so syncLifecycle preserves core.Phase monotonically without
// regressing an already-ready core back to PhaseBooting.
func (s *Shell) syncBootState(bootErr error) {
	if s.core == nil {
		s.syncLifecycle()
		return
	}
	if s.core.Vault() == nil || bootErr != nil {
		s.security.ready = false
		s.security.status = "blocked"
		if bootErr != nil && s.settings != nil {
			s.settings.SetStartupError(bootErr)
		}
		s.syncLifecycle()
		return
	}
	status := s.core.Catalog().VaultStatus()
	s.security.migration = status.State == "pending_migration"
	s.security.requirePassword = status.RequirePassword
	switch {
	case s.security.status == "blocked":
		s.security.ready = false
	case status.State == "pending_migration":
		s.security.ready = false
		s.security.status = "migration"
	case status.State == "ready" && status.RequirePassword && !status.Unlocked:
		s.security.ready = false
		s.security.status = "locked"
	case s.core.Phase() == coreapp.PhaseReady || (status.State == "ready" && status.Unlocked):
		s.security.ready = true
		s.security.status = "ready"
	}
	s.syncLifecycle()
}

func (s *Shell) beginStartup() {
	if s.core == nil || s.core.Vault() == nil || s.security.busy || s.security.initialized {
		return
	}
	if s.security.status == "blocked" {
		s.syncLifecycle()
		return
	}
	status := s.core.Catalog().VaultStatus()
	if status.State == "pending_migration" {
		s.security.ready = false
		s.security.status = "migration"
		s.security.migration = true
		s.syncLifecycle()
		return
	}
	if status.State == "ready" && status.RequirePassword && !status.Unlocked {
		s.security.ready = false
		s.security.status = "locked"
		s.security.requirePassword = true
		s.syncLifecycle()
		return
	}
	if s.core.Catalog().LoadErrors().Preferences == nil {
		s.splash.arm()
	}
	if s.core.Phase() == coreapp.PhaseReady && status.State == "ready" && status.Unlocked {
		s.completeStartup(nil)
		return
	}
	s.security.busy = true
	s.workers.Go(func() {
		var err error
		if status.State == "pending_init" {
			err = s.core.Catalog().InitVault(s.appCtx(), nil, nil)
		}
		s.RunOnUI(func() { s.completeStartup(err) })
	})
}

func (s *Shell) initMCPBackend() error {
	if s.core == nil {
		return nil
	}
	ctrl, err := mcpctrl.New(s.core, mcpctrl.Options{
		OnStorageFault: func(err error) {
			s.RunOnUI(func() {
				s.persistenceNotice(locales.Fn("messageUnableToSaveMcpTask"), err)
			})
		},
	})
	if err != nil {
		return err
	}
	// mcpctrl.New installs ctrl.Stop directly on s.core; restore the desktop
	// wrapper so shutdown and lock errors retain their localized errcode wrap.
	s.core.SetStopMCP(s.stopMCPForCore)
	initialized := false
	defer func() {
		if !initialized {
			_ = ctrl.Close()
		}
	}()
	s.mcpCtrl = ctrl
	s.mcp.SetController(ctrl)
	if s.core.BusinessReady() {
		if err := s.mcp.LoadInitial(s.appCtx()); err != nil {
			s.mcpCtrl = nil
			s.mcp.SetController(nil)
			return err
		}
	}
	initialized = true
	return nil
}

func (s *Shell) startMCPBackend() {
	if !s.businessReady() || s.mcpCtrl == nil {
		return
	}
	ctrl := s.mcpCtrl
	if !ctrl.StatusSnapshot().Config.Enabled {
		return
	}
	s.workers.Go(func() {
		err := ctrl.StartIfEnabled(s.appCtx())
		s.RunOnUI(func() {
			if err != nil {
				s.persistenceNotice(locales.Fn("messageUnableToStartTheMcpService"), err)
			}
			s.mcp.Refresh()
			s.refreshTray()
		})
	})
}

func (s *Shell) stopMCPForCore(ctx context.Context) error {
	if s.mcpCtrl == nil {
		return nil
	}
	if err := s.mcpCtrl.Stop(ctx); err != nil {
		return errcode.Wrap("messageUnableToStopTheMcpService", err)
	}
	return nil
}

func (s *Shell) syncMCPApproverAttached(attached bool) {
	// Per-command interactive approval is opt-in; never auto-attach on window show,
	// while still detaching cleanly when hiding to tray or quitting.
	if !attached && s.mcpCtrl != nil {
		s.mcpCtrl.Approvals().SetInteractiveApproverAttached(false)
	}
}

func (s *Shell) handleCoreDirty(topic coreapp.Topic) {
	if s.ctx != nil && s.ctx.Err() != nil {
		return
	}
	if topic.Has(coreapp.TopicCatalog) {
		s.catalogDirty.Store(true)
	}
	if topic.Has(coreapp.TopicConn) {
		s.connDirty.Store(true)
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
				s.restoreSessionsFlag.Store(s.core.Catalog().Snapshot().Preferences.RestoreSessions)
			}
		}
		if s.connDirty.Swap(false) {
			s.ssh.SyncConnectedMonitors()
		}
		if s.transferDirty.Swap(false) {
			s.files.Tick()
		}
		if s.mcpDirty.Swap(false) {
			s.mcp.SyncFromController()
			s.refreshTray()
		}
		if s.lifecycleDirty.Swap(false) {
			s.refreshTray()
		}
		w.Invalidate()
		s.tray.InvalidatePanel()
	})
}

func (s *Shell) closeConnections() {
	if s.cancel != nil {
		s.cancel()
	}
	s.syncLifecycle()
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
		s.core.Conn().CloseScope(svcconn.ScopeTerminal)
	}
}

func (s *Shell) resetQuitAttempt() {
	s.quitReady, s.quitPending = false, false
	s.syncLifecycle()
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
