package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
	"github.com/zeroy1024/Burrow/internal/service/conn"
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
//     PersistWriter -> store.SaveCatalog, rolling back catalog on failure.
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

	if err := a.transfer.CancelByProfile(ctx, hostID); err != nil {
		return err
	}
	if a.transfer.HasActiveForProfile(hostID) {
		return errcode.New("messageCancelOrRemoveThisSessionSTransfersFirst")
	}

	// Re-check after transfer drain in case a gateway connection started concurrently.
	if err := a.checkSiteDeletable(hostID); err != nil {
		return err
	}

	vaultChanges, err := a.catalog.PrepareDeleteHostSecrets(hostID)
	if err != nil {
		return err
	}

	ws := a.captureWorkspaceSnapshot()
	if ws == nil {
		ws = a.SavedWorkspace()
	}
	filteredWS := filterWorkspaceExcludingProfile(ws, hostID)

	cp := a.catalog.Checkpoint()
	if _, err := a.catalog.DeleteHost(hostID); err != nil {
		return err
	}

	if err := a.SaveCatalogWithWorkspace(ctx, filteredWS, vaultChanges); err != nil {
		a.catalog.Restore(cp)
		return err
	}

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

	// Check runtime gateway references across BOTH ScopeTerminal and ScopeMCP.
	// Only SSH hosts (Protocol == "") can serve as SSH jump hops; direct active
	// groups targeting hostID itself are evicted post-commit by CloseByProfile,
	// whereas any additional reference counted by conn.RefCount represents a
	// live gateway/jump-hop consumer that must block deletion.
	if rec.Endpoint.Protocol == "" {
		totalRefs := a.conn.RefCount(conn.RefFilter{ProfileID: rec.ID})
		if totalRefs > 0 {
			connSnap := a.conn.Snapshot()
			directGroups := 0
			for _, g := range connSnap.Groups {
				if g.ProfileID == rec.ID && groupSnapshotActive(g) {
					directGroups++
				}
			}
			if totalRefs > directGroups {
				return errcode.New("messageThisHostIsUsedByAGatewayConnectionCloseRelatedSessionsAndTransfers")
			}
		}
	}
	return nil
}

func groupSnapshotActive(g conn.GroupSnapshot) bool {
	if g.Connected || g.Connecting || g.ActiveShells > 0 || g.ActiveFiles > 0 || g.ActiveExecs > 0 {
		return true
	}
	for _, f := range g.Forwards {
		if f.Status == conn.ForwardListening {
			return true
		}
	}
	return false
}

// ChangeVaultProtection serializes a vault protection transition against
// PersistWriter, keeps Phase in PhaseLocked while rekeying, and if the vault
// ends up locked or blocked (!vault.Unlocked()), keeps PhaseLocked and triggers
// the StopMCP hook.
func (a *App) ChangeVaultProtection(ctx context.Context, req catalog.ProtectionChangeRequest) error {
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

	a.SetPhase(PhaseLocked)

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
	unlocked := vm != nil && vm.Unlocked() && status.Unlocked && !status.Blocked
	if !unlocked {
		if a.Phase() != PhaseQuitting {
			a.SetPhase(PhaseLocked)
		}
		if stopMCP := a.currentStopMCP(); stopMCP != nil {
			if stopErr := stopMCP(ctx); stopErr != nil {
				applyErr = errors.Join(applyErr, stopErr)
			}
		}
		return applyErr
	}

	if a.Phase() != PhaseQuitting {
		if a.MigrationStage() != "" {
			a.SetPhase(PhaseMigrating)
		} else {
			a.SetPhase(PhaseReady)
		}
	}
	return applyErr
}

// PrepareQuit executes the ordered application shutdown sequence:
// transitions to PhaseQuitting, stops MCP, drains transfers via
// transfer.PrepareQuit, saves desktop state and flushes PersistWriter, closes
// all connection, monitor, and transfer workers, closes PersistWriter, zeroes
// the vault DEK via catalog.CloseVault, and closes the SQLite store.
// PrepareQuit is idempotent.
func (a *App) PrepareQuit(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	a.quitMu.Lock()
	defer a.quitMu.Unlock()
	if a.quitDone {
		return a.quitErr
	}
	a.quitDone = true

	var errs []error
	a.SetPhase(PhaseQuitting)

	if stopMCP := a.currentStopMCP(); stopMCP != nil {
		if err := stopMCP(ctx); err != nil {
			errs = append(errs, err)
		}
	}

	if err := a.transfer.PrepareQuit(ctx); err != nil {
		errs = append(errs, err)
	}

	if a.Store() != nil && a.businessInitialized.Load() {
		if err := a.SaveDesktopState(ctx, nil); err != nil {
			errs = append(errs, err)
		}
	}

	if err := a.writer.Flush(ctx); err != nil {
		errs = append(errs, err)
	}

	a.cancel()
	a.transfer.Close()
	a.conn.CloseAll()
	a.monitor.Close()
	a.writer.Close()

	a.catalog.CloseVault()

	a.stateMu.Lock()
	db := a.store
	a.store = nil
	a.vault = nil
	a.stateMu.Unlock()

	if db != nil {
		if err := db.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	a.quitErr = errors.Join(errs...)
	return a.quitErr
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
			if i < activeSSH {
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
			if i < activeFile {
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
