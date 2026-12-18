package app

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/internal/infra/migration"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
	"github.com/zeroy1024/Burrow/internal/service/transfer"
)

// Phase returns the current global lifecycle phase atomically.
func (a *App) Phase() Phase {
	return Phase(a.phase.Load())
}

// BusinessReady reports whether the application is unlocked, initialized, and
// neither migrating nor quitting.
func (a *App) BusinessReady() bool {
	return a.Phase() == PhaseReady
}

// setPhase updates the global lifecycle phase atomically, closes ReadyChan on
// the first transition into PhaseReady, and emits TopicLifecycle outside the state lock
// whenever the phase changes.
func (a *App) setPhase(next Phase) {
	prev := Phase(a.phase.Swap(int32(next)))
	if next == PhaseReady {
		a.readyOnce.Do(func() { close(a.readyCh) })
	}
	if prev != next {
		a.NotifyDirty(TopicLifecycle)
	}
}

// StartupError reports the error that blocked business initialization.
func (a *App) StartupError() error {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.startupErr
}

func (a *App) failStartup(err error) error {
	a.stateMu.Lock()
	a.startupErr = err
	a.stateMu.Unlock()
	if a.Phase() == PhaseLocked {
		a.NotifyDirty(TopicLifecycle)
	} else {
		a.setPhase(PhaseLocked)
	}
	return err
}

func (a *App) checkBusinessReady() error {
	switch a.Phase() {
	case PhaseReady:
		return nil
	case PhaseQuitting:
		return ErrAppQuitting
	default:
		return errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	}
}

// ReadyChan returns a channel closed the first time App enters PhaseReady.
func (a *App) ReadyChan() <-chan struct{} {
	return a.readyCh
}

// Backgrounded reports whether EnterBackground is currently active.
func (a *App) Backgrounded() bool {
	return a.backgrounded.Load()
}

// SubscribeDirty registers an observer and returns an idempotent unsubscribe
// function. Observers run synchronously and can read snapshots or dispatch
// work to another worker.
func (a *App) SubscribeDirty(fn func(Topic)) (unsubscribe func()) {
	if fn == nil {
		return func() {}
	}
	a.dirtyMu.Lock()
	a.nextSubID++
	id := a.nextSubID
	a.dirtySubs = append(a.dirtySubs, dirtySubscriber{id: id, fn: fn})
	a.dirtyMu.Unlock()

	return func() {
		a.dirtyMu.Lock()
		for i, sub := range a.dirtySubs {
			if sub.id == id {
				a.dirtySubs = append(a.dirtySubs[:i], a.dirtySubs[i+1:]...)
				break
			}
		}
		a.dirtyMu.Unlock()
	}
}

// NotifyDirty delivers topic without holding the subscriber registry lock.
func (a *App) NotifyDirty(topic Topic) {
	if topic == 0 {
		return
	}
	a.dirtyMu.RLock()
	if len(a.dirtySubs) == 0 {
		a.dirtyMu.RUnlock()
		return
	}
	callbacks := make([]func(Topic), len(a.dirtySubs))
	for i, sub := range a.dirtySubs {
		callbacks[i] = sub.fn
	}
	a.dirtyMu.RUnlock()

	for _, fn := range callbacks {
		fn(topic)
	}
}

// RegisterTrimHook adds an optional callback invoked by TrimMemory (for
// example to prune terminal scrollback or agent output caches) and returns an
// idempotent unregister function.
func (a *App) RegisterTrimHook(fn func(MemoryPressure)) (unregister func()) {
	if fn == nil {
		return func() {}
	}
	a.trimMu.Lock()
	a.nextTrimID++
	id := a.nextTrimID
	a.trimHooks = append(a.trimHooks, trimHook{id: id, fn: fn})
	a.trimMu.Unlock()

	return func() {
		a.trimMu.Lock()
		for i, hook := range a.trimHooks {
			if hook.id == id {
				a.trimHooks = append(a.trimHooks[:i], a.trimHooks[i+1:]...)
				break
			}
		}
		a.trimMu.Unlock()
	}
}

// EnterBackground suspends mobile/Pad background activity: marks backgrounded,
// flushes a durable desktop state checkpoint, pauses active non-cleanup
// transfers via transfer.OnBackground, suppresses background connection probes
// via conn.OnBackground, and emits TopicLifecycle.
func (a *App) EnterBackground(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	if a.backgrounded.Swap(true) {
		return nil
	}

	needSave := a.Store() != nil && a.businessInitialized.Load()
	var desktopSaveDone <-chan error
	if needSave {
		// Submit desktop state persistence before pausing transfers so slow
		// transfer checkpoint writes cannot occupy PersistWriter ahead of
		// workspace and preference durability before a tight deadline expires.
		desktopSaveDone = a.SaveDesktopStateAsync(ctx, nil)
	}
	transferCtx, cancelTransfer := backgroundTransferContext(ctx, needSave)
	a.syncBackground(transferCtx)
	cancelTransfer()
	var flushErr error
	if needSave {
		flushErr = errors.Join(waitPersistResult(ctx, desktopSaveDone), a.writer.Flush(ctx))
	}
	a.NotifyDirty(TopicLifecycle)
	return flushErr
}

// backgroundTransferContext caps how much of a deadline-bounded backgrounding
// context transfer.OnBackground may consume so SaveDesktopState and writer.Flush
// still have guaranteed time to persist desktop state before ctx expires.
func backgroundTransferContext(ctx context.Context, reserveForSave bool) (context.Context, context.CancelFunc) {
	if !reserveForSave {
		return ctx, func() {}
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return ctx, func() {}
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return ctx, func() {}
	}
	reserve := min(time.Second, remaining/2)
	return context.WithDeadline(ctx, deadline.Add(-reserve))
}

// EnterForeground resumes foreground operation after EnterBackground: calls
// conn.OnForeground and transfer.OnForeground and emits TopicLifecycle.
func (a *App) EnterForeground(ctx context.Context) error {
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	a.backgrounded.Store(false)
	a.syncBackground(ctx)
	a.NotifyDirty(TopicLifecycle)
	return nil
}

// A newer lifecycle callback can arrive while an older one is saving paused
// transfers. Reconcile without holding a lock across I/O or dirty callbacks.
func (a *App) syncBackground(ctx context.Context) {
	for {
		background := a.backgrounded.Load()
		if background {
			a.conn.OnBackground()
			a.transfer.OnBackground(ctx)
		} else {
			a.conn.OnForeground()
			a.transfer.OnForeground()
		}
		if a.backgrounded.Load() == background {
			return
		}
	}
}

// TrimMemory responds to OS memory pressure by trimming monitor sparkline
// histories, invoking all registered trim hooks off-lock, and emitting
// TopicLifecycle.
func (a *App) TrimMemory(level MemoryPressure) {
	a.monitor.TrimMemory()

	a.trimMu.RLock()
	hooks := make([]func(MemoryPressure), len(a.trimHooks))
	for i, hook := range a.trimHooks {
		hooks[i] = hook.fn
	}
	a.trimMu.RUnlock()

	for _, hook := range hooks {
		hook(level)
	}
	a.NotifyDirty(TopicLifecycle)
}

// MigrationStage returns the currently staged import directory, if any.
func (a *App) MigrationStage() string {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.migrationStage
}

// StageMigration accepts ownership of a validated import pending restart.
func (a *App) StageMigration(ctx context.Context, stageDir string) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	stageDir = filepath.Clean(stageDir)
	if err := migration.ValidateStaging(a.caps.DataDir, stageDir); err != nil {
		return err
	}
	a.setMigrationStage(stageDir)
	a.setPhase(PhaseMigrating)
	if err := a.suspendService(ctx); err != nil {
		a.setMigrationStage("")
		a.recomputePhase()
		return err
	}
	return nil
}

// CancelMigration discards a confirmed import and restores the applicable phase.
func (a *App) CancelMigration() error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	if a.MigrationStage() == "" {
		return nil
	}
	err := a.discardMigration()
	a.recomputePhase()
	return err
}

func (a *App) setMigrationStage(stageDir string) {
	a.stateMu.Lock()
	a.migrationStage = stageDir
	a.stateMu.Unlock()
}

func (a *App) discardMigration() error {
	stage := a.MigrationStage()
	if stage == "" {
		return nil
	}
	a.setMigrationStage("")
	return migration.DiscardStaging(a.caps.DataDir, stage)
}

func (a *App) suspendService(ctx context.Context) error {
	if suspend := a.serviceLifecycle().Suspend; suspend != nil {
		return suspend(ctx)
	}
	return nil
}

// Boot opens SQLite and the credential vault inside Capabilities.DataDir,
// reconciles any staged migration recovery/apply, and transitions Phase to
// PhaseReady (when automatically unlocked), PhaseLocked (when password-locked
// or blocked), or PhaseMigrating (when legacy credential migration is pending).
func (a *App) Boot(ctx context.Context) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	if a.caps.DataDir == "" {
		return errors.New("data directory is required")
	}

	a.stateMu.Lock()
	if a.booted {
		a.stateMu.Unlock()
		return ErrAlreadyBooted
	}
	a.booted = true
	a.stateMu.Unlock()

	if err := localfs.MkdirAll(a.caps.DataDir, 0700); err != nil {
		a.resetBootFlag()
		return errcode.Wrap("messageProtectAppDataDirectory", err)
	}

	opened, err := a.openData(ctx, a.caps.DataDir)
	if err != nil {
		a.resetBootFlag()
		return err
	}

	a.stateMu.Lock()
	a.store = opened.db
	a.vault = opened.vault
	a.startupNotice = opened.notice
	a.stateMu.Unlock()

	a.catalog.AttachVault(opened.vault, opened.vaultErr)

	// A corrupt optional installation must not prevent SSH or vault recovery.
	if err := a.plugins.Initialize(ctx); err != nil {
		a.stateMu.Lock()
		a.pluginLoadErr = err
		a.stateMu.Unlock()
	}

	// Load non-secret themes and preferences early so appearance, locale, and
	// updater settings apply immediately even when the vault starts locked.
	if opened.db != nil {
		if settingsData, settingsErr := catalog.ReadSettingsData(ctx, opened.db); settingsErr == nil {
			_ = a.catalog.LoadSettings(settingsData)
		}
	}

	if opened.vaultErr != nil || opened.vault == nil {
		return a.failStartup(opened.vaultErr)
	}

	if err := a.catalog.LoadErrors().Preferences; err != nil {
		a.failStartup(err)
		return nil
	}
	switch opened.vault.State() {
	case "pending_migration":
		a.setPhase(PhaseMigrating)
		return nil
	case "pending_init":
		if err := a.catalog.InitVault(ctx, nil, nil); err != nil {
			return a.failStartup(err)
		}
		if err := a.initializeBusiness(ctx); err != nil {
			return a.failStartup(err)
		}
		a.recomputePhase()
		return nil
	case "ready":
		if opened.vault.RequiresPassword() && !opened.vault.Unlocked() {
			a.setPhase(PhaseLocked)
			return nil
		}
		if err := a.initializeBusiness(ctx); err != nil {
			return a.failStartup(err)
		}
		a.recomputePhase()
		return nil
	default:
		return a.failStartup(errors.New("unsupported vault state"))
	}
}

func (a *App) resetBootFlag() {
	a.stateMu.Lock()
	a.booted = false
	a.stateMu.Unlock()
}

func (a *App) recomputePhase() {
	if a.Phase() == PhaseQuitting {
		return
	}
	previous := a.Phase()
	next := a.desiredNonQuittingPhase()
	a.setPhase(next)
	if next == PhaseReady && previous != PhaseReady {
		if asset.JumpServerOAuth {
			a.restoreOAuthSources()
		}
		if ready := a.serviceLifecycle().Ready; ready != nil {
			ready()
		}
	}
}

func (a *App) desiredNonQuittingPhase() Phase {
	if a.StartupError() != nil {
		return PhaseLocked
	}
	vm := a.Vault()
	status := a.catalog.VaultStatus()
	if status.MigrationNeeded {
		return PhaseMigrating
	}
	if vm == nil || !vm.Unlocked() || !status.Unlocked || status.Blocked || status.Changing {
		return PhaseLocked
	}
	if !a.businessInitialized.Load() {
		return PhaseLocked
	}
	if a.MigrationStage() != "" {
		return PhaseMigrating
	}
	return PhaseReady
}

func (a *App) restorePhaseAfterQuitAbort(previousPhase Phase) {
	if previousPhase == PhaseBooting && a.Store() == nil {
		a.setPhase(PhaseBooting)
		return
	}
	a.setPhase(a.desiredNonQuittingPhase())
}

// UnlockVault unlocks a password-protected vault, loads initial business data
// on first unlock, and transitions Phase to PhaseReady.
func (a *App) UnlockVault(ctx context.Context, password []byte) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	if a.Store() == nil {
		return ErrNotBooted
	}
	if err := a.StartupError(); err != nil {
		return err
	}
	if err := a.catalog.UnlockVault(ctx, password); err != nil {
		if a.catalog.VaultStatus().Blocked {
			return a.failStartup(err)
		}
		return err
	}
	if err := a.initializeBusiness(ctx); err != nil {
		return a.failStartup(err)
	}
	a.recomputePhase()
	return a.StartupError()
}

// LockVault zeroes the vault's in-memory DEK, clears cached FTP passwords,
// blocks new work and suspends the attached service.
func (a *App) LockVault(ctx context.Context) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	a.setPhase(PhaseLocked)
	a.catalog.LockVault()
	a.closeDesktops()
	a.drainManaged(ctx)
	a.plugins.StopAll()
	a.conn.ClearCachedPassword("")
	a.NotifyDirty(TopicLifecycle)
	return a.suspendService(ctx)
}

// MigrateLegacyVault completes one-time legacy credential migration into the
// vault, hydrates business state, and transitions Phase to PhaseReady.
func (a *App) MigrateLegacyVault(ctx context.Context, temporary map[string]string) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	if err := a.StartupError(); err != nil {
		return err
	}
	if err := a.catalog.MigrateLegacyVault(ctx, db, temporary); err != nil {
		if a.catalog.VaultStatus().Blocked {
			return a.failStartup(err)
		}
		return err
	}
	if err := a.initializeBusiness(ctx); err != nil {
		return a.failStartup(err)
	}
	a.recomputePhase()
	return a.StartupError()
}

func (a *App) initializeBusiness(ctx context.Context) error {
	if a.businessInitialized.Load() {
		return nil
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}

	initial, err := catalog.ReadInitialData(ctx, db)
	if err != nil {
		return err
	}
	// Catalog.Load records per-section decode errors (LoadErrors) and applies
	// safe defaults without overwriting unreadable rows.
	_ = a.catalog.Load(initial)

	snap := a.catalog.Snapshot()
	a.applyTransferLimit(snap.Preferences.TransferParallel)
	keyIDs := make(map[string]bool, len(snap.Keys))
	for _, k := range snap.Keys {
		keyIDs[k.ID] = true
	}

	var decodedWS *workspace.Snapshot
	var wsLoadErr error
	if initial.Catalog.Workspace != nil {
		ws, err := DecodeWorkspace(*initial.Catalog.Workspace)
		if err != nil {
			wsLoadErr = err
		} else if err := ws.Validate(keyIDs); err != nil {
			wsLoadErr = err
		} else {
			decodedWS = ws
		}
	}

	rawTransfers, err := db.ReadTransfers(ctx)
	if err != nil {
		a.transfer.SetStoreErr(err)
	} else {
		decodedTransfers, decErr := DecodeTransfers(rawTransfers)
		if decErr != nil {
			a.transfer.SetStoreErr(decErr)
		} else if valErr := decodedTransfers.Validate(); valErr != nil {
			a.transfer.SetStoreErr(valErr)
		} else {
			knownProfiles := make(map[string]bool, len(snap.Hosts))
			for _, h := range snap.Hosts {
				knownProfiles[h.ID] = true
			}
			if restoreErr := a.transfer.Restore(decodedTransfers, transfer.RestoreOptions{
				KnownProfiles: knownProfiles,
				VerifyMCP: func(task transfer.TaskSnapshot) (string, error) {
					return verifyMCPTransferOwner(ctx, db, store.MCPTask{
						ID: task.ID, KeyID: task.MCPKeyID,
						OperationID: task.MCPOperationID, ConnectionID: task.MCPConnectionID,
					})
				},
			}); restoreErr != nil {
				a.transfer.SetStoreErr(restoreErr)
			}
		}
	}

	loadErrs := a.catalog.LoadErrors()
	var startupErr error
	for _, err := range []error{loadErrs.Preferences, loadErrs.Catalog, wsLoadErr, loadErrs.FilePrefs, a.transfer.Snapshot().StoreErr} {
		if err != nil {
			startupErr = err
			break
		}
	}
	a.stateMu.Lock()
	a.savedWorkspace = decodedWS
	a.workspaceLoadErr = wsLoadErr
	a.startupErr = startupErr
	a.stateMu.Unlock()
	a.businessInitialized.Store(true)
	return nil
}

type openedAppData struct {
	db       *store.Store
	vault    *vault.Manager
	vaultErr error
	notice   *StartupNotice
}

func (a *App) openData(ctx context.Context, directory string) (openedAppData, error) {
	name := filepath.Join(directory, DatabaseFilename)
	var (
		data    openedAppData
		restore *migration.Restore
		err     error
	)

	data.db, err = store.OpenPrepared(ctx, name, func() error {
		recovered, recErr := migration.Recover(directory)
		if recErr != nil {
			return recErr
		}
		if recovered {
			data.notice = &StartupNotice{ID: "migration-rolled-back", Tone: NoticeDanger}
		}
		if cleanErr := migration.CleanStaging(directory); cleanErr != nil {
			data.notice = &StartupNotice{ID: "migration-cleanup", Tone: NoticeWarning, Err: cleanErr}
		}
		restore, recErr = migration.Apply(directory, a.caps.AppVersion)
		if recErr == nil {
			return nil
		}
		if restore != nil {
			if _, rollbackErr := migration.Recover(directory); rollbackErr != nil {
				restore = nil
				return errors.Join(recErr, rollbackErr)
			}
		}
		restore = nil
		data.notice = &StartupNotice{ID: "migration-rolled-back", Tone: NoticeDanger, Err: recErr}
		return nil
	})
	if err == nil {
		data.vault, data.vaultErr = vault.OpenWithKeyStore(ctx, data.db, directory, a.caps.LegacyKeyStore)
	}
	if restore == nil {
		return data, err
	}

	switch {
	case err == nil && data.vaultErr != nil:
		err = data.vaultErr
	case err == nil && data.vault.State() != "ready":
		err = migration.ErrInvalid
	}
	if err == nil {
		backup, commitErr := restore.Commit()
		if backup != "" {
			tone := NoticeSuccess
			if commitErr != nil {
				tone = NoticeWarning
			}
			data.notice = &StartupNotice{
				ID:         "migration-imported",
				Tone:       tone,
				BackupPath: backup,
				Err:        commitErr,
			}
			return data, nil
		}
		err = commitErr
	}

	if data.vault != nil {
		data.vault.Close()
		data.vault = nil
	}
	if data.db != nil {
		err = errors.Join(err, data.db.Close())
		data.db = nil
	}
	data.notice = &StartupNotice{ID: "migration-rolled-back", Tone: NoticeDanger, Err: err}
	data.db, err = store.OpenPrepared(ctx, name, func() error {
		_, rollbackErr := migration.Recover(directory)
		return rollbackErr
	})
	if err == nil {
		data.vault, data.vaultErr = vault.OpenWithKeyStore(ctx, data.db, directory, a.caps.LegacyKeyStore)
	}
	return data, err
}
