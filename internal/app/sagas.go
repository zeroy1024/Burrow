package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/migration"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
)

// SiteDeletionPending reports whether DeleteSite is currently draining or
// committing deletion of profileID.
func (a *App) SiteDeletionPending(profileID string) bool {
	if profileID == "" {
		return false
	}
	a.sagaMu.Lock()
	defer a.sagaMu.Unlock()
	return a.siteDeletionProfile == profileID
}

// DeleteSite executes the cross-module site deletion saga:
//  1. Verifies hostID exists and has no static or live runtime gateway
//     references across BOTH ScopeTerminal and ScopeMCP via conn.RefCount.
//  2. Cancels and drains all transfer queue tasks for hostID via
//     transfer.CancelByProfile before retiring secrets.
//  3. Re-verifies gateway references, prepares catalog and vault secret
//     deletions, and strips hostID from the workspace snapshot.
//  4. Commits catalog + workspace + vault deletions atomically via
//     PersistWriter -> store.SaveCatalog before publishing the edit.
//  5. Evicts all matching live connections via conn.CloseByProfile(hostID).
func (a *App) DeleteSite(ctx context.Context, hostID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	if a.Store() == nil {
		return ErrNotBooted
	}

	a.sagaMu.Lock()
	if a.siteDeletionProfile != "" || a.protectionChanging {
		a.sagaMu.Unlock()
		return ErrSiteDeletionInProgress
	}
	a.siteDeletionProfile = hostID
	a.sagaMu.Unlock()

	a.NotifyDirty(TopicLifecycle)
	defer func() {
		a.sagaMu.Lock()
		a.siteDeletionProfile = ""
		a.sagaMu.Unlock()
		a.NotifyDirty(TopicLifecycle)
	}()

	if err := a.checkSiteDeletable(hostID); err != nil {
		return err
	}

	if err := a.transfer.Snapshot().StoreErr; err != nil {
		return err
	}
	if err := a.transfer.CancelByProfile(ctx, hostID); err != nil {
		return err
	}
	if a.transfer.HasActiveForProfile(hostID) {
		return errcode.New("messageCancelOrRemoveThisSessionSTransfersFirst")
	}

	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	// Re-check after transfer drain in case a gateway connection started concurrently.
	if err := a.checkSiteDeletable(hostID); err != nil {
		return err
	}

	var filteredWS *workspace.Snapshot
	if a.WorkspaceLoadErr() == nil {
		ws := a.captureWorkspaceSnapshot()
		if ws == nil {
			ws = a.SavedWorkspace()
		}
		filteredWS = filterWorkspaceExcludingProfile(ws, hostID)
	}

	err := a.commitCatalog(ctx, filteredWS, nil, func(draft *catalog.Service) (*store.VaultChanges, error) {
		changes, err := draft.PrepareDeleteHostSecrets(hostID)
		if err != nil {
			return nil, err
		}
		_, err = draft.DeleteHost(hostID)
		return changes, err
	})
	if err != nil {
		return err
	}
	a.closeDesktopsFor(hostID)
	a.conn.CloseByProfile(hostID)
	return nil
}

func (a *App) checkSiteDeletable(hostID string) error {
	rec, ok := a.catalog.HostByID(hostID)
	if !ok {
		return errcode.New("sessionUnavailableForTransfer")
	}
	catSnap := a.catalog.Snapshot()
	for _, g := range catSnap.Gateways {
		if g.SSHProfileID == rec.ID {
			return errcode.Errorf("messageThisHostIsReferencedByGatewayUpdateTheGatewayFirst", g.Name)
		}
	}

	// Check runtime gateway references atomically across BOTH ScopeTerminal and
	// ScopeMCP. Only SSH hosts (Protocol == "") can serve as SSH jump hops;
	// direct active groups targeting hostID itself are evicted post-commit by
	// CloseByProfile.
	if rec.Endpoint.Protocol == "" && a.conn.HasGatewayRefForProfile(rec.ID) {
		return errcode.New("messageThisHostIsUsedByAGatewayConnectionCloseRelatedSessionsAndTransfers")
	}
	return nil
}

// ChangeVaultProtection serializes a vault protection transition against
// PersistWriter, keeps Phase in PhaseLocked while rekeying, and if the vault
// ends up locked or blocked (!vault.Unlocked()), keeps PhaseLocked and triggers
// the attached service suspension hook.
func (a *App) ChangeVaultProtection(ctx context.Context, req catalog.ProtectionChangeRequest) error {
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
	if !a.BusinessReady() {
		return errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	}

	a.sagaMu.Lock()
	if a.siteDeletionProfile != "" || a.protectionChanging {
		a.sagaMu.Unlock()
		return ErrSiteDeletionInProgress
	}
	a.protectionChanging = true
	a.sagaMu.Unlock()
	defer func() {
		a.sagaMu.Lock()
		a.protectionChanging = false
		a.sagaMu.Unlock()
	}()

	prepared, err := a.catalog.PrepareProtectionChange(req)
	if err != nil {
		return err
	}

	a.setPhase(PhaseLocked)

	var applied atomic.Bool
	applyErr := a.writer.Submit(ctx, func(wctx context.Context) error {
		applied.Store(true)
		return a.catalog.ApplyProtectionChange(wctx, prepared)
	})
	if !applied.Load() {
		a.catalog.CancelProtectionChange(prepared)
	}

	vm := a.Vault()
	status := a.catalog.VaultStatus()
	unlocked := vm != nil && vm.Unlocked() && status.Unlocked && !status.Blocked && !status.Changing
	if !unlocked {
		a.CloseInteractiveSessions()
		a.NotifyDirty(TopicLifecycle)
		return errors.Join(applyErr, a.suspendService(ctx))
	}

	a.recomputePhase()
	return applyErr
}

// PrepareQuit saves and drains the app before closing it. Retriable failures
// leave the app open. A confirmed migration is scheduled before the SQLite
// store releases the data-directory lock.
func (a *App) PrepareQuit(ctx context.Context) error {
	_, err := a.PrepareQuitResult(ctx)
	return err
}

// PrepareQuitResult also reports whether the host should relaunch to apply a
// migration. An import whose publication succeeded still requires relaunch
// if the final directory sync returned an error.
func (a *App) PrepareQuitResult(ctx context.Context) (relaunch bool, err error) {
	return a.shutdown(ctx, false)
}

// Shutdown releases resources even if saving fails. Use it only once the host
// is already exiting and cannot keep the app open for a retry.
func (a *App) Shutdown(ctx context.Context) error {
	_, err := a.shutdown(ctx, true)
	return err
}

func (a *App) shutdown(ctx context.Context, force bool) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if a.quitDone {
		return a.quitRelaunch, a.quitErr
	}
	hooks := a.serviceLifecycle()
	previousPhase := a.Phase()
	a.setPhase(PhaseQuitting)
	err := a.flushQuitState(ctx, force, hooks.PrepareQuit)
	published := false
	if !force && err == nil {
		published, err = a.scheduleQuitMigration(ctx)
	}
	if !force && !published && err != nil {
		a.transfer.CancelPrepareQuit()
		a.restorePhaseAfterQuitAbort(previousPhase)
		if a.BusinessReady() && hooks.QuitAborted != nil {
			err = errors.Join(err, hooks.QuitAborted())
		}
		return false, err
	}

	if hooks.Close != nil {
		err = errors.Join(err, hooks.Close())
	}
	if force {
		if discardErr := a.discardMigration(); discardErr != nil {
			err = errors.Join(err, errcode.Wrap("migrationCleanupFailed", discardErr))
		}
	}
	a.quitDone = true
	a.quitRelaunch = published
	// Cancel approvals and close non-persistent grants before releasing gateways.
	// Offline sites must not prevent the rest of shutdown.
	a.drainManaged(ctx)
	a.cancel()
	a.closeDesktops()
	a.transfer.Close()
	a.conn.CloseAll()
	a.plugins.StopAll()
	a.monitor.Close()
	a.writer.Close()

	a.catalog.CloseVault()

	a.stateMu.Lock()
	db := a.store
	a.store = nil
	a.vault = nil
	a.stateMu.Unlock()

	if db != nil {
		err = errors.Join(err, db.Close())
	}

	a.quitErr = err
	return a.quitRelaunch, a.quitErr
}

func (a *App) flushQuitState(ctx context.Context, force bool, stop func(context.Context) error) error {
	steps := []func(context.Context) error{
		func(ctx context.Context) error {
			if a.Store() == nil || !a.businessInitialized.Load() {
				return nil
			}
			capture := a.WorkspaceLoadErr() == nil && a.catalog.LoadErrors().Catalog == nil
			return waitPersistResult(ctx, a.saveDesktopStateAsync(ctx, nil, capture))
		},
		stop,
		a.transfer.PrepareQuit,
		a.writer.Flush,
	}
	var errs []error
	for _, step := range steps {
		if step == nil {
			continue
		}
		if err := step(ctx); err != nil {
			if !force {
				return err
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (a *App) scheduleQuitMigration(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	stage := a.MigrationStage()
	if stage == "" {
		return false, nil
	}
	if a.Store() == nil {
		return false, errcode.Wrap("migrationScheduleFailed", ErrNotBooted)
	}
	published, err := migration.Schedule(a.caps.DataDir, stage)
	if published {
		a.setMigrationStage("")
	}
	if err != nil {
		err = errcode.Wrap("migrationScheduleFailed", err)
	}
	return published, err
}

func filterWorkspaceExcludingProfile(ws *workspace.Snapshot, excludeProfileID string) *workspace.Snapshot {
	if ws == nil || excludeProfileID == "" {
		return cloneWorkspaceSnapshot(ws)
	}
	src := cloneWorkspaceSnapshot(ws)
	if src == nil {
		return nil
	}

	matchesExcluded := func(s workspace.Session) bool {
		if s.Temporary {
			return false
		}
		return s.ProfileID == excludeProfileID || s.Endpoint.ID == excludeProfileID
	}

	var filterLayout func(n *workspace.Layout[workspace.Session]) (*workspace.Layout[workspace.Session], []*workspace.Session)
	filterLayout = func(n *workspace.Layout[workspace.Session]) (*workspace.Layout[workspace.Session], []*workspace.Session) {
		if n == nil {
			return nil, nil
		}
		if n.Session != nil {
			if matchesExcluded(*n.Session) {
				return nil, nil
			}
			s := *n.Session
			return &workspace.Layout[workspace.Session]{Session: &s}, []*workspace.Session{&s}
		}
		first, firstSessions := filterLayout(n.First)
		second, secondSessions := filterLayout(n.Second)
		if first == nil {
			return second, secondSessions
		}
		if second == nil {
			return first, firstSessions
		}
		return &workspace.Layout[workspace.Session]{
			First:   first,
			Second:  second,
			Stacked: n.Stacked,
			Ratio:   n.Ratio,
		}, append(firstSessions, secondSessions...)
	}

	out := &workspace.Snapshot{
		Version:  src.Version,
		Tabs:     []workspace.SavedTab{},
		FileTabs: []workspace.FileTab{},
		Section:  src.Section,
	}

	usedConns := map[int]bool{}
	activeSSH := src.ActiveSSH
	for i, tab := range src.Tabs {
		origSessions := tab.Root.Sessions()
		var focusedOrig *workspace.Session
		if tab.Focused >= 0 && tab.Focused < len(origSessions) {
			focusedOrig = origSessions[tab.Focused]
		}
		root, kept := filterLayout(tab.Root)
		if root == nil {
			if i < src.ActiveSSH {
				activeSSH--
			}
			continue
		}
		focused := 0
		if focusedOrig != nil && !matchesExcluded(*focusedOrig) {
			// Locate the kept leaf corresponding to the original focused session.
			keptIdx := 0
			for idx, orig := range origSessions {
				if matchesExcluded(*orig) {
					continue
				}
				if idx == tab.Focused {
					focused = keptIdx
					break
				}
				keptIdx++
			}
		}
		maximized := tab.Maximized && len(kept) > 1
		if focused >= len(kept) {
			focused = 0
			maximized = false
		}
		for _, s := range kept {
			if s.Connection > 0 {
				usedConns[s.Connection] = true
			}
		}
		out.Tabs = append(out.Tabs, workspace.SavedTab{
			Root:      root,
			Focused:   focused,
			Maximized: maximized,
		})
	}
	if len(out.Tabs) == 0 {
		activeSSH = 0
	} else if activeSSH >= len(out.Tabs) {
		activeSSH = len(out.Tabs) - 1
	} else if activeSSH < 0 {
		activeSSH = 0
	}
	out.ActiveSSH = activeSSH

	activeFile := src.ActiveFile
	for i, ft := range src.FileTabs {
		if matchesExcluded(ft.Session) {
			if i < src.ActiveFile {
				activeFile--
			}
			continue
		}
		if ft.Session.Connection > 0 {
			usedConns[ft.Session.Connection] = true
		}
		out.FileTabs = append(out.FileTabs, ft)
	}
	if len(out.FileTabs) == 0 {
		activeFile = 0
	} else if activeFile >= len(out.FileTabs) {
		activeFile = len(out.FileTabs) - 1
	} else if activeFile < 0 {
		activeFile = 0
	}
	out.ActiveFile = activeFile

	for _, c := range src.Connections {
		if usedConns[c.ID] {
			out.Connections = append(out.Connections, c)
		}
	}
	if len(out.Connections) == 0 {
		out.Connections = nil
	}
	out.Connections = slices.Clone(out.Connections)
	return out
}

func (a *App) drainManaged(ctx context.Context) {
	if pending := a.closeManaged(); len(pending) != 0 {
		drain, cancel := context.WithTimeout(ctx, 4*time.Second)
		for _, done := range pending {
			select {
			case <-done:
			case <-drain.Done():
			}
		}
		cancel()
	}
}
