package desktop

import (
	"context"
	"errors"
	"slices"

	"github.com/egoist/mygo"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

type desktopLegacyCredentialStore struct{}

func (desktopLegacyCredentialStore) Get(account string) ([]byte, error) {
	value, err := legacyCredentialStore().Get(account)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, svccatalog.ErrLegacySecretNotFound
	}
	return value, err
}

func startupNoticeToast(notice *coreapp.StartupNotice) *uikit.ToastProps {
	if notice == nil {
		return nil
	}
	switch notice.ID {
	case "migration-rolled-back":
		return migrationRollbackNotice(notice.Err)
	case "migration-cleanup":
		return &uikit.ToastProps{
			ID:     "migration-cleanup",
			Title:  locales.Key("migrationCleanupFailed"),
			Detail: locales.ErrorText(notice.Err),
			Tone:   uikit.ToneWarning,
		}
	case "migration-imported":
		toast := &uikit.ToastProps{
			ID:     "migration-imported",
			Title:  locales.Key("migrationImported"),
			Detail: locales.Format(locales.Fn("migrationBackupLocation"), notice.BackupPath),
			Tone:   uikit.ToneSuccess,
		}
		if notice.Err != nil {
			toast.Tone = uikit.ToneWarning
			toast.Detail = locales.Format(locales.Fn("migrationBackupSyncFailed"), notice.BackupPath, notice.Err)
		}
		return toast
	default:
		return nil
	}
}

func (a *app) appCtx() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a *app) dispatchUI(fn func()) {
	if fn == nil {
		return
	}
	if a.uiDispatch != nil {
		a.uiDispatch(fn)
		return
	}
	if w := a.windowAtomic.Load(); w != nil {
		w.Update(fn)
		return
	}
	fn()
}

func (a *app) catalogSvc() *svccatalog.Service {
	if a.core != nil {
		return a.core.Catalog()
	}
	if a.fallbackCatalog == nil {
		a.fallbackCatalog = svccatalog.New(svccatalog.Options{SyncGlobalTermTheme: true})
	}
	return a.fallbackCatalog
}

func (a *app) coreStore() *store.Store {
	if a.core != nil {
		return a.core.Store()
	}
	return nil
}

func (a *app) coreVault() *vault.Manager {
	if a.core != nil {
		return a.core.Vault()
	}
	return nil
}

func (a *app) initCoreApp(directory string) *coreapp.App {
	if a.promptQueue == nil {
		a.promptQueue = svcconn.NewPromptQueue(a.onConnPromptChange)
	}
	core := coreapp.New(coreapp.Capabilities{
		DataDir:               directory,
		EnableMCP:             true,
		LegacyKeyStore:        legacyUnlockKeys(),
		LegacyCredentialStore: desktopLegacyCredentialStore{},
		Prompter:              a.promptQueue,
		ConflictResolver:      coreapp.ConflictResolverFunc(a.resolveTransferConflict),
		WorkspaceSnapshot:     a.cachedWorkspaceSnapshot,
		StopMCP:               a.stopMCPForCore,
		AppVersion:            appVersion(),
		SupportedLocales:      []string{"zh-Hans", "en"},
		SyncGlobalTermTheme:   true,
		TransferOptions: &svctransfer.Options{
			OnTaskComplete:       a.onCoreTransferComplete,
			KeepCompletedForView: a.shouldKeepCompletedForView,
			NeedsPassword:        a.transferNeedsPassword,
		},
	}, coreapp.DesktopProfile())
	a.core = core
	a.coreDirtyUnsub = core.SubscribeDirty(a.handleCoreDirty)
	return core
}

func (a *app) stopMCPForCore(ctx context.Context) error {
	if a.mcpCtrl == nil {
		return nil
	}
	if err := a.mcpCtrl.Stop(ctx); err != nil {
		return errcode.Wrap("messageUnableToStopTheMcpService", err)
	}
	return nil
}

func (a *app) publishWorkspaceSnapshot() {
	ws := a.workspaceSnapshot()
	if ws != nil {
		a.publishWorkspaceSnapshotValue(*ws)
	}
}

func (a *app) publishWorkspaceSnapshotValue(ws workspace.Snapshot) {
	a.wsSnapMu.Lock()
	a.wsSnapCached = ws
	a.wsSnapValid = true
	a.wsSnapMu.Unlock()
}

func (a *app) cachedWorkspaceSnapshot() workspace.Snapshot {
	a.wsSnapMu.Lock()
	defer a.wsSnapMu.Unlock()
	if !a.wsSnapValid {
		return workspace.Snapshot{
			Version:  2,
			Tabs:     []workspace.SavedTab{},
			FileTabs: []workspace.FileTab{},
		}
	}
	return a.wsSnapCached
}

func (a *app) awaitPersist(ch <-chan error, cancel context.CancelFunc, done func(error)) {
	if ch == nil {
		if cancel != nil {
			cancel()
		}
		if done != nil {
			a.dispatchUI(func() { done(nil) })
		}
		return
	}
	if done == nil && cancel == nil {
		return
	}
	a.sshWorkers.Go(func() {
		err := <-ch
		if cancel != nil {
			cancel()
		}
		if done == nil || (a.ctx != nil && a.ctx.Err() != nil) {
			return
		}
		a.dispatchUI(func() {
			if a.ctx != nil && a.ctx.Err() != nil {
				return
			}
			done(err)
		})
	})
}

// syncCatalogView projects the immutable snapshot owned by core.Catalog() onto
// desktop's UI-thread read cache while preserving *hostGroup pointer identity
// across sidebar drags and animations.
func (a *app) syncCatalogView() {
	svc := a.catalogSvc()
	rev := svc.Rev()
	if a.catalogSynced && rev == a.catalogRev {
		return
	}
	snap := svc.Snapshot()
	a.catalogRev = snap.Rev
	a.catalogSynced = true

	hosts := make([]host, len(snap.Hosts))
	for i, rec := range snap.Hosts {
		hosts[i] = hostFromEndpoint(rec.Endpoint)
	}
	a.hosts = hosts
	a.rebuildHostIndex()

	if a.catalogGroupsByID == nil {
		a.catalogGroupsByID = map[string]*hostGroup{}
	}
	seenGroups := make(map[string]bool, len(snap.Groups))
	groups := make([]*hostGroup, len(snap.Groups))
	for i, rec := range snap.Groups {
		seenGroups[rec.ID] = true
		g := a.catalogGroupsByID[rec.ID]
		if g == nil {
			g = &hostGroup{id: i, stableID: rec.ID}
			a.catalogGroupsByID[rec.ID] = g
		}
		g.id = i
		g.stableID = rec.ID
		g.scope = sectionFromScope(rec.Scope)
		g.name = rec.Name
		g.collapsed = rec.Collapsed
		ids := make([]hostID, len(rec.HostIDs))
		for j, hid := range rec.HostIDs {
			ids[j] = hostID(hid)
		}
		g.hosts = ids
		groups[i] = g
	}
	for id := range a.catalogGroupsByID {
		if !seenGroups[id] {
			delete(a.catalogGroupsByID, id)
		}
	}
	a.groups = groups

	a.gateways = slices.Clone(snap.Gateways)
	a.defaultGateway = snap.DefaultGatewayID

	keys := make([]managedKey, len(snap.Keys))
	for i, k := range snap.Keys {
		keys[i] = managedKeyFromStore(k)
	}
	a.keys = keys

	a.prefs = snap.Preferences
	a.restoreSessionsFlag.Store(snap.Preferences.RestoreSessions)

	errs := svc.LoadErrors()
	a.catalogConfig.loadErr = errs.Catalog
	a.prefsLoadErr = errs.Preferences
	a.filePrefs.loadErr = errs.FilePrefs
	a.terminal.loadErr = errs.Terminal

	a.terminal.mode = snap.TerminalConfig.Mode
	a.terminal.followLight = snap.TerminalConfig.FollowLight
	a.terminal.followDark = snap.TerminalConfig.FollowDark
	a.terminal.prefs = snap.TerminalConfig.Prefs
	imported := make(map[string]string, len(snap.TerminalConfig.Imported))
	for name, item := range snap.TerminalConfig.Imported {
		imported[name] = item.Filename
	}
	a.terminal.imported = imported
}

func (a *app) activeTransferViewMap() map[string]bool {
	views := make(map[string]bool, len(a.fileSessions))
	for _, s := range a.fileSessions {
		if s != nil && s.restoreID != "" {
			views[s.restoreID] = true
		}
	}
	return views
}

func (a *app) syncActiveTransferViews() {
	views := a.activeTransferViewMap()
	a.activeViewsMu.Lock()
	a.activeViews = views
	a.activeViewsMu.Unlock()
}

func (a *app) shouldKeepCompletedForView(viewID string) bool {
	if viewID == "" || !a.restoreSessionsFlag.Load() {
		return false
	}
	a.activeViewsMu.RLock()
	open := a.activeViews[viewID]
	a.activeViewsMu.RUnlock()
	return open
}

func (a *app) transferNeedsPassword(spec svctransfer.SessionSpec) bool {
	ep := spec.Endpoint
	if ep.Protocol != "ftp" && ep.Protocol != "ftps" {
		return false
	}
	if ep.Auth == "anonymous" || ep.PasswordSaved {
		return false
	}
	if a.core == nil {
		return true
	}
	return !a.core.Conn().HasCachedFTPPassword(svcconn.ScopeTerminal, svcconn.EndpointSpec{
		ProfileID: spec.ProfileID,
		Endpoint:  ep,
	})
}

func (a *app) onCoreTransferComplete(task svctransfer.TaskSnapshot) {
	if task.Owner != svctransfer.OwnerDesktop {
		return
	}
	a.dispatchUI(func() {
		a.completeFileTransfer(task)
	})
}

func (a *app) handleCoreDirty(topic coreapp.Topic) {
	if a.ctx != nil && a.ctx.Err() != nil {
		return
	}
	if topic.Has(coreapp.TopicCatalog) {
		a.catalogDirty.Store(true)
	}
	if topic.Has(coreapp.TopicConn) {
		a.connDirty.Store(true)
	}
	if topic.Has(coreapp.TopicTransfer) {
		a.transferDirty.Store(true)
	}
	if topic.Has(coreapp.TopicMCP) {
		a.mcpDirty.Store(true)
	}
	if topic.Has(coreapp.TopicLifecycle) {
		a.lifecycleDirty.Store(true)
	}
	if a.dirtyPending.Swap(true) {
		return
	}
	w := a.windowAtomic.Load()
	if w == nil {
		a.dirtyPending.Store(false)
		return
	}
	w.Update(func() {
		a.dirtyPending.Store(false)
		if a.ctx != nil && a.ctx.Err() != nil {
			return
		}
		if a.catalogDirty.Swap(false) {
			a.syncCatalogView()
		}
		if a.connDirty.Swap(false) {
			a.syncConnectedMonitors()
		}
		if a.transferDirty.Swap(false) {
			a.advanceTransferConflicts()
		}
		if a.mcpDirty.Swap(false) {
			a.onCoreMCPDirty()
		}
		if a.lifecycleDirty.Swap(false) {
			a.refreshTray()
		}
		w.Invalidate()
		if a.tray.panel != nil {
			a.tray.panel.Invalidate()
		}
	})
}

func (a *app) syncMCPApproverAttached(attached bool) {
	if a.mcpCtrl != nil {
		a.mcpCtrl.Approvals().SetInteractiveApproverAttached(attached)
	}
}
