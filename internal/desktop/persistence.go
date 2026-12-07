package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/persistence"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

func (a *app) persist(work func() error, done func(error)) {
	a.persistence.Submit(work, func(err error) {
		if done != nil {
			done(err)
		}
	})
}

func (a *app) saveCatalogAsync(done func(error)) { a.saveCatalogSecretsAsync(nil, done) }

func (a *app) saveCatalogSecretsAsync(changes *store.VaultChanges, done func(error)) {
	c, err := a.catalogSnapshotData()
	if err != nil {
		done(err)
		return
	}
	c.VaultChanges = changes
	a.catalogSaving = true
	a.persist(func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		defer cancel()
		if err := a.store.SaveCatalog(ctx, c); err != nil {
			return err
		}
		a.syncCoreCatalogFromStore(ctx)
		return nil
	}, func(err error) {
		a.catalogSaving = false
		done(err)
		ready := a.catalogReady
		a.catalogReady = nil
		for _, next := range ready {
			next()
		}
	})
}

func (a *app) commitCatalogMoveAsync(change func(), done func(error)) {
	a.commitCatalogSecretsAsync(nil, change, done)
}

func (a *app) commitCatalogSecretsAsync(changes *store.VaultChanges, change func(), done func(error)) {
	complete := a.beginCatalogMove(change)
	a.saveCatalogSecretsAsync(changes, func(err error) {
		complete(err)
		done(err)
	})
}

func (a *app) persistenceNotice(title func() string, err error) {
	if err == nil {
		return
	}
	a.files.notice = &uikit.ToastProps{ID: "database-write-error", Tone: uikit.ToneDanger, Title: locales.Deferred(title), Detail: locales.ErrorText(err)}
	if a.window != nil {
		a.window.Invalidate()
	}
}

func (a *app) persistTransfers() {
	a.persistTransfersDone(nil)
}

func (a *app) persistTransfersDone(done func(error)) {
	if a.store == nil || a.transfers.Quitting || a.transfers.StoreErr != nil {
		if done != nil {
			done(locales.Err("messageTransferStorageIsUnavailable"))
		}
		return
	}
	saved := a.transferSnapshot()
	if err := saved.Validate(); err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), err)
		if done != nil {
			done(err)
		}
		return
	}
	q, err := persistence.EncodeTransfers(saved)
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), err)
		if done != nil {
			done(err)
		}
		return
	}
	a.transfers.persistenceRevision++
	revision := a.transfers.persistenceRevision
	active := map[int]bool{}
	for _, task := range a.transfers.Tasks {
		active[task.ID] = task.Run != nil
		if task.Run == nil {
			task.Persisted = false
		}
	}
	for i := range q.Tasks {
		q.Tasks[i].PreserveManifest = active[q.Tasks[i].ID]
	}
	if a.core != nil {
		a.setDesktopTransferSnapshot(saved, active)
		a.persist(func() error {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
			defer cancel()
			return a.saveMergedTransfers(ctx)
		}, func(err error) {
			defer a.advanceSiteDeletion()
			if done != nil {
				defer done(err)
			}
			if err != nil {
				a.transfers.WriteErr = err
				a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), err)
				return
			}
			a.transfers.WriteErr = nil
			if revision != a.transfers.persistenceRevision {
				return
			}
			for _, task := range a.transfers.Tasks {
				for _, item := range q.Tasks {
					if task.ID == item.ID {
						task.Persisted = true
						break
					}
				}
			}
			a.scheduleTransfers()
		})
		return
	}
	a.persist(func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		defer cancel()
		return a.store.SaveTransfersWithMCP(ctx, q, nil)
	}, func(err error) {
		defer a.advanceSiteDeletion()
		if done != nil {
			defer done(err)
		}
		if err != nil {
			a.transfers.WriteErr = err
			a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), err)
			return
		}
		a.transfers.WriteErr = nil
		if revision != a.transfers.persistenceRevision {
			return
		}
		for _, task := range a.transfers.Tasks {
			for _, saved := range q.Tasks {
				if task.ID == saved.ID {
					task.Persisted = true
					break
				}
			}
		}
		a.scheduleTransfers()
	})
}

func (a *app) journalTransfer(taskID int, run *transferRun, job *transferJob) error {
	m := transfer.SnapshotManifest(job)
	run.Manifest.Store(m)
	if a.store == nil {
		return nil
	}
	root, err := json.Marshal(m.Root)
	if err != nil {
		return err
	}
	temporary, err := json.Marshal(m.Temporary)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	name := job.Name
	if m.Root != nil && m.Root.Destination != "" {
		name = transfer.Base(!job.SourceRemote, m.Root.Destination)
	}
	if err := a.store.SaveManifest(ctx, taskID, store.Manifest{Root: root, Temporary: temporary, Total: m.Total, Done: m.Done, SourcePath: m.SourcePath, TargetPath: m.TargetPath, EntryName: name}); err != nil {
		return err
	}
	return a.journalTransferProgress(ctx, taskID, run)
}

func (a *app) journalTransferNode(taskID int, run *transferRun, job *transferJob, node *transferNode) error {
	if a.store == nil {
		return nil
	}
	state, header, err := persistence.EncodeTransferCheckpoint(job, node)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	if err := a.store.SaveTransferCheckpoint(ctx, taskID, node.Source, state, header); err != nil {
		return err
	}
	return a.journalTransferProgress(ctx, taskID, run)
}

func (a *app) journalTransferProgress(ctx context.Context, taskID int, run *transferRun) error {
	if run.MCP != nil {
		return a.store.MCPProgress(ctx, taskID, max(run.Bytes.Load(), 0), max(run.Total.Load(), 0))
	}
	return nil
}

func (a *app) finishPersistence() error {
	if a.persistence != nil {
		a.persistence.Close()
	}
	return a.store.Close()
}

type storedWorkspace = workspace.Snapshot
type storedWorkspaceConnection = workspace.Connection
type storedWorkspaceTab = workspace.SavedTab
type storedWorkspaceSession = workspace.Session
type storedFileTab = workspace.FileTab

func (a *app) workspaceSnapshot() *storedWorkspace {
	return a.workspaceSnapshotExcluding("")
}

func (a *app) workspaceSnapshotExcluding(excludeProfileID string) *storedWorkspace {
	result := &storedWorkspace{
		Version: 2, Tabs: []storedWorkspaceTab{}, FileTabs: []storedFileTab{},
		Section: a.section, ActiveFile: a.activeFile,
	}
	groups := map[*sshConnectionGroup]int{}
	connectionID := func(group *sshConnectionGroup) int {
		if group == nil {
			return 0
		}
		if id, exists := groups[group]; exists {
			return id
		}
		id := len(groups) + 1
		groups[group] = id
		stored := snapshotWorkspaceSession(group.endpoint, group.endpoint.session, true, 0)
		result.Connections = append(result.Connections, storedWorkspaceConnection{ID: id, Endpoint: stored.Endpoint})
		return id
	}
	var filterLayout func(n *workspace.Layout[remoteSession]) (*workspace.Layout[workspace.Session], []*remoteSession)
	filterLayout = func(n *workspace.Layout[remoteSession]) (*workspace.Layout[workspace.Session], []*remoteSession) {
		if n == nil {
			return nil, nil
		}
		if n.Session != nil {
			if excludeProfileID != "" && !n.Session.temporary && n.Session.endpoint.session.ID == excludeProfileID {
				return nil, nil
			}
			stored := snapshotWorkspaceSession(n.Session.endpoint, n.Session.config, n.Session.temporary, connectionID(n.Session.connection))
			return &workspace.Layout[workspace.Session]{Session: &stored}, []*remoteSession{n.Session}
		}
		first, firstSessions := filterLayout(n.First)
		second, secondSessions := filterLayout(n.Second)
		if first == nil {
			return second, secondSessions
		}
		if second == nil {
			return first, firstSessions
		}
		return &workspace.Layout[workspace.Session]{First: first, Second: second, Stacked: n.Stacked, Ratio: n.Ratio}, append(firstSessions, secondSessions...)
	}
	activeSSH := a.tabs.Active
	for i, tab := range a.tabs.Items {
		if excludeProfileID == "" {
			result.Tabs = append(result.Tabs, workspace.SaveTab(tab.paneTab, func(s *remoteSession) *workspace.Session {
				stored := snapshotWorkspaceSession(s.endpoint, s.config, s.temporary, connectionID(s.connection))
				return &stored
			}))
			continue
		}
		root, kept := filterLayout(tab.Root)
		if root == nil {
			if i < activeSSH {
				activeSSH--
			}
			continue
		}
		focused := slices.Index(kept, tab.Focused)
		maximized := tab.Maximized && len(kept) > 1
		if focused < 0 {
			focused = 0
			maximized = false
		}
		result.Tabs = append(result.Tabs, storedWorkspaceTab{Root: root, Focused: focused, Maximized: maximized})
	}
	if len(result.Tabs) == 0 {
		activeSSH = 0
	} else if activeSSH >= len(result.Tabs) {
		activeSSH = len(result.Tabs) - 1
	}
	result.ActiveSSH = activeSSH
	activeFile := a.activeFile
	for i, session := range a.fileSessions {
		if excludeProfileID != "" && !session.temporary && session.endpoint.session.ID == excludeProfileID {
			if i < activeFile {
				activeFile--
			}
			continue
		}
		result.FileTabs = append(result.FileTabs, storedFileTab{
			ID:        session.restoreID,
			Session:   snapshotWorkspaceSession(session.endpoint, session.config, session.temporary, connectionID(session.connection)),
			LocalPath: session.local.path, RemotePath: session.remote.path,
		})
	}
	if len(result.FileTabs) == 0 {
		activeFile = 0
	} else if activeFile >= len(result.FileTabs) {
		activeFile = len(result.FileTabs) - 1
	}
	result.ActiveFile = activeFile
	return result
}

func snapshotWorkspaceSession(endpoint host, config sessionConfig, temporary bool, connection int) storedWorkspaceSession {
	endpoint.session = config
	endpoint = cloneHostEndpoint(endpoint)
	stored := storedSession{
		Config: endpoint.session, Protocol: endpoint.protocol, Name: endpoint.name,
		Host: endpoint.address, Port: endpoint.port, User: endpoint.user, OS: endpoint.os, System: endpoint.system,
	}
	profile := ""
	if !temporary {
		profile = endpoint.session.ID
	}
	return storedWorkspaceSession{ProfileID: profile, Endpoint: stored, Temporary: temporary, Connection: connection}
}

func (a *app) restoreWorkspace() {
	if a.prefs.RestoreSessions && a.savedWorkspace != nil {
		a.restoreWorkspaceTabs(a.savedWorkspace)
	}
}

func (a *app) restoreWorkspaceTabs(saved *storedWorkspace) {
	groups := map[int]*sshConnectionGroup{}
	for _, connection := range saved.Connections {
		value := connection.Endpoint
		endpoint := host{
			name: value.Name, user: value.User, address: value.Host, port: value.Port,
			os: value.OS, system: value.System, protocol: value.Protocol, session: value.Config,
		}
		groups[connection.ID] = a.newSSHGroup(endpoint)
	}
	restore := func(stored storedWorkspaceSession) (hostID, host, bool, *sshConnectionGroup) {
		value := stored.Endpoint
		endpoint := host{
			name: value.Name, user: value.User, address: value.Host, port: value.Port,
			os: value.OS, system: value.System, protocol: value.Protocol, session: value.Config,
		}
		initializeSession(&endpoint)
		id := hostID("")
		if a.hasHost(hostID(stored.ProfileID)) {
			id = hostID(stored.ProfileID)
		}
		temporary := stored.Temporary || id == ""
		var group *sshConnectionGroup
		if stored.Connection > 0 {
			group = groups[stored.Connection]
		}
		return id, endpoint, temporary, group
	}
	for _, stored := range saved.Tabs {
		tab := workspace.RestoreTab(stored, func(s *workspace.Session) *remoteSession {
			id, endpoint, temporary, group := restore(*s)
			return a.newDisconnectedSession(id, endpoint, temporary, group)
		})
		a.nextTab++
		a.tabs.Items = append(a.tabs.Items, &workspaceTab{id: a.nextTab, paneTab: tab})
	}
	for _, stored := range saved.FileTabs {
		id, endpoint, temporary, group := restore(stored.Session)
		session := a.newFileSession(id, endpoint, temporary, group)
		if stored.ID != "" {
			session.restoreID = stored.ID
		}
		if stored.LocalPath != "" {
			session.local.path, session.local.history = stored.LocalPath, []string{stored.LocalPath}
			session.local.historyIndex = 0
		}
		session.remote.path, session.remote.history, session.remote.historyIndex = "", []string{}, -1
		if stored.RemotePath != "" {
			session.remote.path, session.remote.history = stored.RemotePath, []string{stored.RemotePath}
			session.remote.historyIndex = 0
		}
		a.fileSessions = append(a.fileSessions, session)
	}
	a.tabs.Active, a.activeFile, a.section = saved.ActiveSSH, saved.ActiveFile, saved.Section
	if len(a.tabs.Items) > 0 && a.tabs.Active >= 0 && a.tabs.Active < len(a.tabs.Items) && a.tabs.Items[a.tabs.Active].Focused != nil {
		// Let Enter reach the active pane's connect prompt without a click first.
		a.tabs.Items[a.tabs.Active].Focused.focusPending = true
	}
}

func validateStoredWorkspace(saved *storedWorkspace, keys []managedKey) error {
	keyIDs := map[string]bool{}
	for _, key := range keys {
		keyIDs[key.ID] = true
	}
	return saved.Validate(keyIDs)
}

type workspaceSaveState struct {
	last    []byte
	dirtyAt time.Time
}

func (a *app) tickWorkspace(c *ui.Context) {
	if a.catalogConfig.loadErr != nil || a.catalogSaving || a.lifecyclePhase() == phaseQuitting {
		return
	}
	saved := a.workspaceSnapshot()
	data, err := json.Marshal(saved)
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		return
	}
	if !bytes.Equal(data, a.workspaceSave.last) {
		a.workspaceSave.last = data
		a.workspaceSave.dirtyAt = c.Now()
	}
	if a.workspaceSave.dirtyAt.IsZero() {
		return
	}
	remaining := 300*time.Millisecond - c.Now().Sub(a.workspaceSave.dirtyAt)
	if remaining > 0 {
		c.After(remaining)
		return
	}
	a.workspaceSave.dirtyAt = time.Time{}
	if err := validateStoredWorkspace(saved, a.keys); err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		return
	}
	value, err := persistence.EncodeWorkspace(saved)
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		return
	}
	a.persist(func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		defer cancel()
		return a.store.SaveWorkspace(ctx, value)
	}, func(err error) {
		if err == nil {
			a.savedWorkspace = saved
		} else {
			a.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		}
	})
}

func (a *app) persistBeforeClose(done func(error)) {
	var workspace *store.Workspace
	settings := map[string][]byte{}
	if a.catalogConfig.loadErr == nil {
		saved := a.workspaceSnapshot()
		if err := validateStoredWorkspace(saved, a.keys); err != nil {
			done(err)
			return
		}
		value, err := persistence.EncodeWorkspace(saved)
		if err != nil {
			done(err)
			return
		}
		workspace = &value
	}
	if a.prefsLoadErr == nil {
		data, err := a.preferencesData()
		if err != nil {
			done(err)
			return
		}
		settings["preferences"] = data
	}
	if a.filePrefs.loadErr == nil {
		data, err := a.filePreferencesData()
		if err != nil {
			done(err)
			return
		}
		settings["files"] = data
	}
	a.persist(func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		defer cancel()
		if err := a.store.SaveDesktopState(ctx, workspace, settings); err != nil {
			return err
		}
		a.syncCoreCatalogFromStore(ctx)
		return nil
	}, done)
}

func (a *app) savingSession() bool {
	for i := range a.pages {
		if a.pages[i].draft.saving {
			return true
		}
	}
	return false
}
