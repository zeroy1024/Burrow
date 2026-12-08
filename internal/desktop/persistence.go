package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func (a *app) saveCatalogAsync(done func(error)) { a.saveCatalogSecretsAsync(nil, done) }

func (a *app) saveCatalogSecretsAsync(changes *store.VaultChanges, done func(error)) {
	if a.core == nil || a.core.Store() == nil {
		done(nil)
		return
	}
	ws := a.workspaceSnapshot()
	a.catalogSaving = true
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(a.appCtx()), 10*time.Second)
	a.awaitPersist(a.core.SaveCatalogWithWorkspaceAsync(saveCtx, ws, changes), cancel, func(err error) {
		a.catalogSaving = false
		a.syncCatalogView()
		done(err)
		ready := a.catalogReady
		a.catalogReady = nil
		for _, next := range ready {
			next()
		}
	})
}

func (a *app) commitCatalogMoveAsync(change func() error, done func(error)) {
	a.commitCatalogSecretsAsync(nil, change, done)
}

func (a *app) commitCatalogSecretsAsync(changes *store.VaultChanges, change func() error, done func(error)) {
	complete, err := a.beginCatalogMove(change)
	if err != nil {
		done(err)
		return
	}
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
	stored := endpointFromHost(endpoint)
	profileID := ""
	if !temporary {
		profileID = endpoint.session.ID
	}
	return storedWorkspaceSession{ProfileID: profileID, Endpoint: stored, Temporary: temporary, Connection: connection}
}

func (a *app) restoreWorkspace() {
	saved := a.savedWorkspace
	if saved == nil && a.core != nil {
		saved = a.core.SavedWorkspace()
		a.savedWorkspace = saved
	}
	if a.prefs.RestoreSessions && saved != nil {
		a.restoreWorkspaceTabs(saved)
	}
	a.syncActiveTransferViews()
}

func (a *app) restoreWorkspaceTabs(saved *storedWorkspace) {
	groups := map[int]*sshConnectionGroup{}
	for _, connection := range saved.Connections {
		endpoint := hostFromEndpoint(connection.Endpoint)
		groups[connection.ID] = a.newSSHGroup(endpoint)
	}
	restore := func(stored storedWorkspaceSession) (hostID, host, bool, *sshConnectionGroup) {
		endpoint := hostFromEndpoint(stored.Endpoint)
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

type workspaceSaveState struct {
	last    []byte
	dirtyAt time.Time
}

func (a *app) tickWorkspace(c *ui.Context) {
	if a.core == nil || a.core.Store() == nil || a.catalogConfig.loadErr != nil || a.catalogSaving || a.lifecyclePhase() == phaseQuitting {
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
	a.publishWorkspaceSnapshotValue(*saved)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(a.appCtx()), 10*time.Second)
	a.awaitPersist(a.core.SaveWorkspaceAsync(saveCtx, saved), cancel, func(err error) {
		if err == nil {
			a.savedWorkspace = saved
		} else {
			a.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		}
	})
}

func (a *app) persistBeforeClose(done func(error)) {
	if a.core == nil || a.core.Store() == nil {
		done(nil)
		return
	}
	var ws *storedWorkspace
	if a.catalogConfig.loadErr == nil {
		ws = a.workspaceSnapshot()
		a.publishWorkspaceSnapshotValue(*ws)
	}
	if a.prefsLoadErr == nil {
		if _, err := a.preferencesData(); err != nil {
			done(err)
			return
		}
	}
	if a.filePrefs.loadErr == nil {
		if _, err := a.filePreferencesData(); err != nil {
			done(err)
			return
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(a.appCtx()), 10*time.Second)
	a.awaitPersist(a.core.SaveDesktopStateAsync(saveCtx, ws), cancel, done)
}

func (a *app) savingSession() bool {
	for i := range a.pages {
		if a.pages[i].draft.saving {
			return true
		}
	}
	return false
}
