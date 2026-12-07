package desktop

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/zeroy1024/Burrow/internal/persistence"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/vault"
)

func catalogAppForTest(t *testing.T, path string) *app {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	hosts := demoHosts()
	a := &app{ctx: context.Background(), store: db, dataDirectory: filepath.Dir(path), hosts: hosts, groups: demoGroups(hosts)}
	a.rebuildHostIndex()
	for _, g := range a.groups[:3] {
		for _, id := range g.hosts {
			h, ok := a.hostByID(id)
			if !ok {
				t.Fatalf("missing demo host %q", id)
			}
			h.protocol, h.session = "sftp", sessionConfig{Auth: "agent"}
			initializeSession(&h)
			fileID := a.setHost(h)
			a.groups[g.id+3].hosts = append(a.groups[g.id+3].hosts, fileID)
		}
	}
	a.files.localPaths = map[string]string{}
	return a
}

func catalogHostForTest(t *testing.T, a *app, name string, files bool) hostID {
	t.Helper()
	idx := slices.IndexFunc(a.hosts, func(h host) bool { return h.name == name && (h.protocol == "sftp" || h.protocol == "ftp") == files })
	if idx < 0 {
		t.Fatalf("missing profile %q (files=%v)", name, files)
	}
	return hostID(a.hosts[idx].session.ID)
}

func removeCatalogFixtureHost(a *app, id hostID) {
	a.removeHost(id)
	for _, group := range a.groups {
		group.hosts = slices.DeleteFunc(group.hosts, func(candidate hostID) bool { return candidate == id })
	}
}

func TestCatalogFailedSaveRollsBackOnlyTheEditedCatalog(t *testing.T) {
	a := catalogAppForTest(t, filepath.Join(t.TempDir(), "burrow.db"))
	original := a.snapshotCatalog()
	if err := a.store.Close(); err != nil {
		t.Fatal(err)
	}
	group := a.groups[0]
	firstID := hostID(a.hosts[0].session.ID)
	err := a.commitCatalogMove(func() {
		removeCatalogFixtureHost(a, firstID)
		a.groups[0].name = "changed"
		a.hosts[0].session.ID = newSessionID()
		a.rebuildHostIndex()
	})
	if err == nil {
		t.Fatal("saving to a closed database succeeded")
	}
	if !reflect.DeepEqual(a.hosts, original.hosts) || a.groups[0] != group {
		t.Fatal("failed save did not restore data and existing group identity")
	}
	if got, ok := a.hostByID(firstID); !ok || got.name != original.hosts[0].name {
		t.Fatal("failed save did not restore hostIndex for rolled-back host")
	}
	for i, current := range a.groups {
		if !reflect.DeepEqual(*current, original.groupValues[i]) {
			t.Fatal("failed SSH edit changed group data, including the independent file catalog")
		}
	}
}

func TestCatalogDeletingHighestIDDoesNotReuseItAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "burrow.db")
	a := catalogAppForTest(t, path)
	deletedHost := a.hosts[len(demoHosts())-1]
	deleted := hostID(deletedHost.session.ID)
	deletedUUID := deletedHost.session.ID
	fileID := catalogHostForTest(t, a, deletedHost.name, true)
	fileHost, ok := a.hostByID(fileID)
	if !ok {
		t.Fatalf("missing file host %q", fileID)
	}
	fileUUID := fileHost.session.ID
	if err := a.commitCatalogMove(func() { removeCatalogFixtureHost(a, deleted) }); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := catalogAppForTest(t, path)
	if err := restarted.readCatalog(); err != nil {
		t.Fatal(err)
	}
	fresh := host{port: 22}
	initializeSession(&fresh)
	if fresh.session.ID == deletedUUID || slices.ContainsFunc(restarted.hosts, func(h host) bool { return h.session.ID == deletedUUID }) {
		t.Fatal("a deleted saved UUID was restored or reused")
	}
	if !slices.ContainsFunc(restarted.hosts, func(h host) bool { return h.session.ID == fileUUID }) {
		t.Fatal("deleting the highest SSH profile changed its independent file site")
	}
}
func (a *app) saveCatalog() error {
	c, err := a.catalogSnapshotData()
	if err != nil {
		return err
	}
	return a.store.SaveCatalog(a.ctx, c)
}

func (a *app) commitCatalogMove(change func()) error {
	complete := a.beginCatalogMove(change)
	err := a.saveCatalog()
	complete(err)
	return err
}

func TestStableHostIDAcrossMidSliceDeletionAndSubsystems(t *testing.T) {
	dir := t.TempDir()
	a := catalogAppForTest(t, filepath.Join(dir, "burrow.db"))
	manager, err := vault.OpenWithKeyStore(t.Context(), a.store, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	if err := manager.Initialize(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
	a.vault = manager
	pending := make(chan func(), 4)
	a.persistence = persistence.NewWriter(func(fn func()) { pending <- fn })
	t.Cleanup(func() { a.persistence.Close() })

	// Pick an SSH host near the start and a File site in the middle so deleting
	// them compacts later slice slots across both SSH and File catalogs.
	deletedSSHID := hostID(a.hosts[1].session.ID)
	deletedSSH, _ := a.hostByID(deletedSSHID)
	survivorSSHID := hostID(a.hosts[5].session.ID)
	survivorSSH, _ := a.hostByID(survivorSSHID)
	deletedFileID := catalogHostForTest(t, a, deletedSSH.name, true)
	deletedFile, _ := a.hostByID(deletedFileID)
	survivorFileID := catalogHostForTest(t, a, survivorSSH.name, true)
	survivorFile, _ := a.hostByID(survivorFileID)

	// Wire all 7 subsystems + catalog motion/flash keys to both deleted and surviving IDs.
	a.pages[sectionSSH].draft = hostDraft{id: survivorSSHID, editing: true}
	a.pages[sectionSSH].addHostOpen = true
	a.pages[sectionFiles].draft = hostDraft{id: deletedSSHID, editing: true}
	a.pages[sectionFiles].addHostOpen = true
	delKey, survKey := catalogHostKey(deletedSSHID), catalogHostKey(survivorSSHID)
	a.pages[sectionSSH].catalogItems = map[catalogKey]*catalogItemMotion{
		delKey:  {},
		survKey: {},
	}
	a.pages[sectionSSH].catalogFlash = &delKey

	deletedFileSess := a.newFileSession(deletedFileID, deletedFile, false, nil)
	survivorFileSess := a.newFileSession(survivorFileID, survivorFile, false, nil)
	a.fileSessions = []*fileSession{deletedFileSess, survivorFileSess}

	deletedSSHPane := a.newDisconnectedSession(deletedSSHID, deletedSSH, false, nil)
	survivorSSHPane := a.newDisconnectedSession(survivorSSHID, survivorSSH, false, nil)
	tab := &workspaceTab{
		id: 1,
		paneTab: paneTab{
			Root: &terminalLayout{
				First:  &terminalLayout{Session: deletedSSHPane},
				Second: &terminalLayout{Session: survivorSSHPane},
				Ratio:  0.5,
			},
			Focused: deletedSSHPane,
		},
	}
	a.tabs.Items = []*workspaceTab{tab}

	closedDeletedFile := a.newFileSession(deletedFileID, deletedFile, false, nil)
	closedSurvivorFile := a.newFileSession(survivorFileID, survivorFile, false, nil)
	a.closedTabs = []closedWorkspaceTab{
		{host: deletedSSHID, section: sectionSSH, endpoint: deletedSSH},
		{host: survivorSSHID, section: sectionSSH, endpoint: survivorSSH},
		{host: deletedFileID, section: sectionFiles, file: closedDeletedFile},
		{host: survivorFileID, section: sectionFiles, file: closedSurvivorFile},
	}

	taskFileSess := a.newFileSession(survivorFileID, survivorFile, false, nil)
	a.transfers.Tasks = []*transferTask{{ID: 1, Session: taskFileSess}}

	// MCP exposes SSH hosts as SFTP file sessions carrying the SSH host's profile ID.
	mcpDeletedEndpoint := cloneHostEndpoint(deletedSSH)
	mcpDeletedEndpoint.protocol = "sftp"
	mcpDeletedSess := a.newFileSession(deletedSSHID, mcpDeletedEndpoint, false, nil)
	mcpSurvivorSess := a.newFileSession(survivorFileID, survivorFile, false, nil)
	a.mcpBackend = &mcpDesktop{
		a: a,
		sessions: map[string]*fileSession{
			"deleted":  mcpDeletedSess,
			"survivor": mcpSurvivorSess,
		},
	}

	deleteHost := func(id hostID) {
		t.Helper()
		var deleteErr error
		done := false
		a.deleteFileSiteNow(id, func(err error) {
			deleteErr = err
			done = true
		})
		if !done {
			(<-pending)()
		}
		if !done || deleteErr != nil {
			t.Fatalf("deleteFileSiteNow(%q) failed: done=%v err=%v", id, done, deleteErr)
		}
	}

	deleteHost(deletedSSHID)
	deleteHost(deletedFileID)

	if _, ok := a.hostByID(deletedSSHID); ok {
		t.Fatal("deleted SSH host still present in hostIndex")
	}
	if _, ok := a.hostByID(deletedFileID); ok {
		t.Fatal("deleted File host still present in hostIndex")
	}
	if got, ok := a.hostByID(survivorSSHID); !ok || got.name != survivorSSH.name {
		t.Fatalf("survivor SSH host lookup after deletion = (%q, %v), want %q", got.name, ok, survivorSSH.name)
	}
	if got, ok := a.hostByID(survivorFileID); !ok || got.name != survivorFile.name {
		t.Fatalf("survivor file host lookup after deletion = (%q, %v), want %q", got.name, ok, survivorFile.name)
	}
	for _, g := range a.groups {
		if slices.Contains(g.hosts, deletedSSHID) || slices.Contains(g.hosts, deletedFileID) {
			t.Fatalf("group %q still contains deleted host", g.name)
		}
	}
	if a.pages[sectionSSH].draft.id != survivorSSHID || !a.pages[sectionSSH].addHostOpen {
		t.Fatalf("surviving draft mutated: id=%q open=%v", a.pages[sectionSSH].draft.id, a.pages[sectionSSH].addHostOpen)
	}
	if a.pages[sectionFiles].addHostOpen || a.pages[sectionFiles].draft.editing {
		t.Fatal("draft editing deleted host was not closed")
	}
	if _, exists := a.pages[sectionSSH].catalogItems[delKey]; exists || a.pages[sectionSSH].catalogFlash != nil {
		t.Fatal("deleted host catalog motion or flash key was not cleaned up")
	}
	if _, exists := a.pages[sectionSSH].catalogItems[survKey]; !exists {
		t.Fatal("surviving host catalog motion key was lost")
	}
	if len(a.fileSessions) != 1 || a.fileSessions[0] != survivorFileSess || survivorFileSess.host != survivorFileID {
		t.Fatalf("fileSessions after deletion = %+v", a.fileSessions)
	}
	if len(a.tabs.Items) != 1 || a.tabs.Items[0].Root.Count() != 1 || a.tabs.Items[0].Focused != survivorSSHPane || survivorSSHPane.host != survivorSSHID {
		t.Fatalf("SSH tabs after deletion did not preserve survivor pane with stable hostID: focused=%+v", a.tabs.Items[0].Focused)
	}
	if len(a.closedTabs) != 2 || a.closedTabs[0].host != survivorSSHID || a.closedTabs[1].file.host != survivorFileID {
		t.Fatalf("closedTabs after deletion = %+v", a.closedTabs)
	}
	if taskFileSess.host != survivorFileID {
		t.Fatalf("transfer task session host = %q, want %q", taskFileSess.host, survivorFileID)
	}
	if mcpDeletedSess.host != "" || !mcpDeletedSess.temporary {
		t.Fatalf("deleted MCP session not detached: host=%q temporary=%v", mcpDeletedSess.host, mcpDeletedSess.temporary)
	}
	if mcpSurvivorSess.host != survivorFileID || mcpSurvivorSess.temporary {
		t.Fatalf("surviving MCP session mutated: host=%q temporary=%v", mcpSurvivorSess.host, mcpSurvivorSess.temporary)
	}

	// Missing/stale hostID lookups must be total no-ops without panicking.
	stale := hostID("nonexistent-profile-id")
	a.openHost(stale)
	a.openNewFileHost(stale)
	a.startEditHostDraft(stale)
	a.startOtherProtocolDraft(stale)
	if a.catalogMatches(a.groups[0], stale) {
		t.Fatal("catalogMatches matched missing hostID")
	}
	var missingErr error
	a.deleteFileSite(stale, func(err error) { missingErr = err })
	if missingErr == nil {
		t.Fatal("deleteFileSite on missing hostID succeeded")
	}
}
