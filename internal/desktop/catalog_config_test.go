package desktop

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

func catalogAppForTest(t *testing.T, path string) *app {
	t.Helper()
	dir := filepath.Dir(path)
	a := &app{ctx: context.Background(), dataDirectory: dir}
	core := a.initCoreApp(dir)
	if err := core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a.sshWorkers.Wait()
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
		}
		_ = core.Close()
	})
	a.security.status = "ready"
	a.security.ready = true
	a.security.initialized = true
	a.syncCatalogView()

	if len(a.hosts) == 0 {
		svc := a.catalogSvc()
		hosts := demoHosts()
		groups := demoGroups(hosts)
		for _, g := range groups {
			rec, err := svc.UpsertGroup(scopeFromSection(g.scope), g.stableID, g.name)
			if err != nil {
				t.Fatal(err)
			}
			g.stableID = rec.ID
		}
		for _, g := range groups[:3] {
			for _, id := range g.hosts {
				idx := slices.IndexFunc(hosts, func(h host) bool { return hostID(h.session.ID) == id })
				if idx < 0 {
					t.Fatalf("missing demo host %q", id)
				}
				ep := endpointFromHost(hosts[idx])
				if _, err := svc.UpsertHost(svccatalog.HostRecord{ID: ep.ID, Endpoint: ep}, g.stableID); err != nil {
					t.Fatal(err)
				}
				fileHost := cloneHostEndpoint(hosts[idx])
				fileHost.protocol, fileHost.session = "sftp", sessionConfig{Auth: "agent"}
				initializeSession(&fileHost)
				fep := endpointFromHost(fileHost)
				if _, err := svc.UpsertHost(svccatalog.HostRecord{ID: fep.ID, Endpoint: fep}, groups[g.id+3].stableID); err != nil {
					t.Fatal(err)
				}
			}
		}
		a.syncCatalogView()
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

func snapshotCatalogGroupsForTest(groups []*hostGroup) []hostGroup {
	out := make([]hostGroup, len(groups))
	for i, g := range groups {
		cp := *g
		cp.hosts = slices.Clone(g.hosts)
		out[i] = cp
	}
	return out
}

func TestCatalogFailedSaveRollsBackOnlyTheEditedCatalog(t *testing.T) {
	a := catalogAppForTest(t, filepath.Join(t.TempDir(), "burrow.db"))
	originalHosts := make([]host, len(a.hosts))
	for i, h := range a.hosts {
		originalHosts[i] = cloneHostEndpoint(h)
	}
	originalGroups := snapshotCatalogGroupsForTest(a.groups)
	if err := a.coreStore().Close(); err != nil {
		t.Fatal(err)
	}
	group := a.groups[0]
	firstID := hostID(a.hosts[0].session.ID)
	secondHost := cloneHostEndpoint(a.hosts[1])
	err := a.commitCatalogMove(func() error {
		if _, err := a.catalogSvc().DeleteHost(string(firstID)); err != nil {
			return err
		}
		if _, err := a.catalogSvc().RenameGroup(group.stableID, "changed"); err != nil {
			return err
		}
		secondHost.name = "mutated"
		ep := endpointFromHost(secondHost)
		_, err := a.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep.ID, Endpoint: ep}, group.stableID)
		return err
	})
	if err == nil {
		t.Fatal("saving to a closed database succeeded")
	}
	if !reflect.DeepEqual(a.hosts, originalHosts) || a.groups[0] != group {
		t.Fatal("failed save did not restore data and existing group identity")
	}
	if got, ok := a.hostByID(firstID); !ok || got.name != originalHosts[0].name {
		t.Fatal("failed save did not restore hostIndex for rolled-back host")
	}
	for i, current := range a.groups {
		if !reflect.DeepEqual(*current, originalGroups[i]) {
			t.Fatal("failed SSH edit changed group data, including the independent file catalog")
		}
	}
}

func TestCatalogDeletingHighestIDDoesNotReuseItAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "burrow.db")
	a := catalogAppForTest(t, path)
	var sshHosts []host
	for _, h := range a.hosts {
		if h.protocol == "" {
			sshHosts = append(sshHosts, h)
		}
	}
	deletedHost := sshHosts[len(sshHosts)-1]
	deleted := hostID(deletedHost.session.ID)
	deletedUUID := deletedHost.session.ID
	fileID := catalogHostForTest(t, a, deletedHost.name, true)
	fileHost, ok := a.hostByID(fileID)
	if !ok {
		t.Fatalf("missing file host %q", fileID)
	}
	fileUUID := fileHost.session.ID
	if err := a.commitCatalogMove(func() error {
		_, err := a.catalogSvc().DeleteHost(string(deleted))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.core.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := catalogAppForTest(t, path)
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
	c, err := a.catalogSvc().EncodeStoreCatalog()
	if err != nil {
		return err
	}
	return a.coreStore().SaveCatalog(a.ctx, c)
}

func (a *app) commitCatalogMove(change func() error) error {
	complete, err := a.beginCatalogMove(change)
	if err != nil {
		return err
	}
	err = a.saveCatalog()
	complete(err)
	return err
}

func TestStableHostIDAcrossMidSliceDeletionAndSubsystems(t *testing.T) {
	dir := t.TempDir()
	a := catalogAppForTest(t, filepath.Join(dir, "burrow.db"))
	if err := a.saveCatalog(); err != nil {
		t.Fatal(err)
	}

	// Pick an SSH host near the start and a File site in the middle so deleting
	// them compacts later slice slots across both SSH and File catalogs.
	var sshHosts []host
	for _, h := range a.hosts {
		if h.protocol == "" {
			sshHosts = append(sshHosts, h)
		}
	}
	deletedSSHID := hostID(sshHosts[1].session.ID)
	deletedSSH, _ := a.hostByID(deletedSSHID)
	survivorSSHID := hostID(sshHosts[5].session.ID)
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
	a.syncActiveTransferViews()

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

	// Enqueue a real transfer task for the surviving file site in core.Transfer()
	// while backgrounded so no network dial runs during this unit test.
	a.core.Transfer().OnBackground(t.Context())
	taskSnap, err := a.core.Transfer().Enqueue(svctransfer.EnqueueRequest{
		Context:        t.Context(),
		Owner:          svctransfer.OwnerDesktop,
		Session:        a.transferSessionSpec(survivorFileSess),
		SourceRemote:   false,
		SourcePath:     filepath.Join(dir, "keep.txt"),
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "keep.txt", Size: 12},
		ConflictPolicy: "overwrite",
		WaitDurable:    true,
	})
	if err != nil || taskSnap.ID <= 0 {
		t.Fatalf("Enqueue(survivor) = (%+v, %v)", taskSnap, err)
	}

	deleteHost := func(id hostID) {
		t.Helper()
		doneCh := make(chan error, 1)
		a.beginSiteDeletion(string(id), func(err error) {
			doneCh <- err
		})
		select {
		case deleteErr := <-doneCh:
			if deleteErr != nil {
				t.Fatalf("beginSiteDeletion(%q) failed: %v", id, deleteErr)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("beginSiteDeletion(%q) timed out", id)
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
	survTasks := a.core.Transfer().Snapshot().Tasks
	if len(survTasks) != 1 || survTasks[0].ProfileID != string(survivorFileID) || survTasks[0].Session.Temporary {
		t.Fatalf("surviving transfer task mutated: %+v", survTasks)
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
	a.beginSiteDeletion(string(stale), func(err error) { missingErr = err })
	if missingErr == nil {
		t.Fatal("beginSiteDeletion on missing hostID succeeded")
	}
}
