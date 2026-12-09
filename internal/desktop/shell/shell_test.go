package shell

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestWorkspaceAutosaveRetriesUnchangedLayoutAfterWriteError(t *testing.T) {
	dir := t.TempDir()
	s := newTestShell(t, dir)
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TRIGGER fail_workspace BEFORE INSERT ON workspace BEGIN SELECT RAISE(ABORT, 'save failed'); END"); err != nil {
		t.Fatal(err)
	}
	// Deliver the completion on the test UI thread, just like Window.Update.
	callback := make(chan func(), 1)
	s.uiDispatch = func(f func()) { callback <- f }
	s.section = desktophost.SectionFiles
	tt := ui.NewTester(s.tickWorkspace, 100, 100)
	finishSave := func() {
		t.Helper()
		tt.Advance(301 * time.Millisecond)
		select {
		case f := <-callback:
			f()
		case <-time.After(2 * time.Second):
			t.Fatal("workspace save did not complete")
		}
	}
	finishSave()
	if len(s.workspaceSave.committed) != 0 {
		t.Fatal("failed write acknowledged a workspace")
	}
	if _, err := db.Exec("DROP TRIGGER fail_workspace"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	finishSave()
	if saved := s.core.SavedWorkspace(); saved == nil || saved.Section != desktophost.SectionFiles {
		t.Fatalf("unchanged workspace was not retried: %+v", saved)
	}
}

func TestFilePreferencesRetryAfterWriteFailure(t *testing.T) {
	dir := t.TempDir()
	s := newTestShell(t, dir)
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TRIGGER fail_file_preferences BEFORE INSERT ON settings WHEN new.key='files' BEGIN SELECT RAISE(ABORT, 'save failed'); END"); err != nil {
		t.Fatal(err)
	}
	callback := make(chan func(), 1)
	s.uiDispatch = func(f func()) { callback <- f }
	s.filePrefsSave.dirty = true
	tt := ui.NewTester(s.tickFilePreferences, 100, 100)
	finishSave := func() {
		t.Helper()
		tt.Advance(301 * time.Millisecond)
		select {
		case f := <-callback:
			f()
		case <-time.After(2 * time.Second):
			t.Fatal("file preferences save did not complete")
		}
	}
	finishSave()
	if !s.filePrefsSave.dirty || s.filePrefsSave.saving {
		t.Fatalf("failed file preferences write lost the pending update: %+v", s.filePrefsSave)
	}
	if _, err := db.Exec("DROP TRIGGER fail_file_preferences"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	finishSave()
	var saved []byte
	found, err := s.core.Store().ReadSetting(t.Context(), "files", &saved)
	if err != nil || !found || s.filePrefsSave.dirty || s.filePrefsSave.saving {
		t.Fatalf("file preferences retry did not commit: found=%v, pending=%+v, err=%v", found, s.filePrefsSave, err)
	}
}

func bootedShellForCatalogTest(t *testing.T, dir string) *Shell {
	t.Helper()
	s := newTestShell(t, dir)
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	s.workspaceInitialized = true

	svc := s.core.Catalog()
	if len(svc.Snapshot().Hosts) == 0 {
		sshGroups := make([]svccatalog.GroupRecord, 3)
		fileGroups := make([]svccatalog.GroupRecord, 3)
		for i, name := range []string{"Prod", "Staging", "Dev"} {
			g, err := svc.UpsertGroup(svccatalog.ScopeSSH, "", name)
			if err != nil {
				t.Fatal(err)
			}
			sshGroups[i] = g
			fg, err := svc.UpsertGroup(svccatalog.ScopeFiles, "", name)
			if err != nil {
				t.Fatal(err)
			}
			fileGroups[i] = fg
		}
		for i := range 6 {
			gIdx := i / 2
			name := "host-" + string(rune('a'+i))
			ep := profile.Endpoint{
				Name: name, Host: "10.0.0." + string(rune('1'+i)), Port: 22, User: "ops",
				Config: profile.Config{Auth: "agent"},
			}
			if _, err := svc.UpsertHost(svccatalog.HostRecord{Endpoint: ep}, sshGroups[gIdx].ID); err != nil {
				t.Fatal(err)
			}
			fep := profile.Endpoint{
				Name: name, Protocol: "sftp", Host: "10.0.0." + string(rune('1'+i)), Port: 22, User: "ops",
				Config: profile.Config{Auth: "agent"},
			}
			if _, err := svc.UpsertHost(svccatalog.HostRecord{Endpoint: fep}, fileGroups[gIdx].ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.core.SaveCatalogWithWorkspace(t.Context(), s.workspaceSnapshot(), nil); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestTrayNilErrorSafety(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	s.reportTrayError(nil)
	if !s.settings.Notice().Empty() || len(s.pendingToasts) != 0 {
		t.Fatalf("reportTrayError(nil) mutated notices: settings=%q toasts=%+v", s.settings.Notice().String(), s.pendingToasts)
	}
	s.reportTrayError(errors.New("tray failed"))
	if s.settings.Notice().Empty() || len(s.pendingToasts) == 0 {
		t.Fatal("reportTrayError(non-nil) did not populate settings notice and global toast queue")
	}
}

func TestKeyToBindingModifierGuard(t *testing.T) {
	for _, rejected := range []struct {
		mods ui.Modifiers
		key  ui.Key
	}{
		{0, ui.KeyA},
		{ui.Shift, ui.KeyA},
		{0, ui.KeySpace},
		{ui.Shift, ui.KeyEnter},
	} {
		if b, ok := settingsview.KeyToBinding(rejected.mods, rejected.key); ok {
			t.Errorf("KeyToBinding(%v, %v) = %q, want rejected", rejected.mods, rejected.key, b)
		}
	}
	type bindingCase struct {
		mods ui.Modifiers
		key  ui.Key
		want string
	}
	nonCmd := bindingCase{ui.Ctrl | ui.Shift, ui.KeyP, "Ctrl+Shift+P"}
	if ui.Cmd == ui.Ctrl {
		nonCmd = bindingCase{ui.Super | ui.Shift, ui.KeyP, "Super+Shift+P"}
	}
	for _, accepted := range []bindingCase{
		{ui.Cmd, ui.KeyK, "Cmd+K"},
		{ui.Cmd | ui.Shift, ui.KeyP, "Cmd+Shift+P"},
		nonCmd,
		{ui.Alt, ui.Key1, "Alt+1"},
		{0, ui.KeyF5, "F5"},
		{ui.Shift, ui.KeyF12, "Shift+F12"},
	} {
		got, ok := settingsview.KeyToBinding(accepted.mods, accepted.key)
		if !ok || got != accepted.want {
			t.Errorf("KeyToBinding(%v, %v) = (%q, %v), want (%q, true)", accepted.mods, accepted.key, got, ok, accepted.want)
		}
	}
}

func TestCatalogFailedSaveRollsBackOnlyTheEditedCatalog(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	svc := s.core.Catalog()
	before := svc.Snapshot()

	if err := s.core.Store().Close(); err != nil {
		t.Fatal(err)
	}
	firstHost := before.Hosts[0]
	secondHost := before.Hosts[1]
	firstGroup := before.Groups[0]

	doneCh := make(chan error, 1)
	s.queueCatalogMoveAsync(func() error {
		if _, err := svc.DeleteHost(firstHost.ID); err != nil {
			return err
		}
		if _, err := svc.RenameGroup(firstGroup.ID, "changed"); err != nil {
			return err
		}
		ep := secondHost.Endpoint
		ep.Name = "mutated"
		_, err := svc.UpsertHost(svccatalog.HostRecord{ID: secondHost.ID, Endpoint: ep}, firstGroup.ID)
		return err
	}, func(err error) {
		doneCh <- err
	})
	if err := <-doneCh; err == nil {
		t.Fatal("saving to a closed database succeeded")
	}

	after := svc.Snapshot()
	if len(after.Hosts) != len(before.Hosts) || len(after.Groups) != len(before.Groups) {
		t.Fatalf("rollback host/group count mismatch: got (%d,%d) want (%d,%d)", len(after.Hosts), len(after.Groups), len(before.Hosts), len(before.Groups))
	}
	if got, ok := svc.HostByID(firstHost.ID); !ok || got.Endpoint.Name != firstHost.Endpoint.Name {
		t.Fatalf("failed save did not restore rolled-back host: %+v %v", got, ok)
	}
	if idx := slices.IndexFunc(after.Groups, func(g svccatalog.GroupRecord) bool { return g.ID == firstGroup.ID }); idx < 0 || after.Groups[idx].Name != firstGroup.Name {
		t.Fatalf("failed save did not restore rolled-back group name: %+v", after.Groups)
	}
}

func TestCatalogDeletingHighestIDDoesNotReuseItAfterRestart(t *testing.T) {
	dir := t.TempDir()
	s := bootedShellForCatalogTest(t, dir)
	svc := s.core.Catalog()
	snap := svc.Snapshot()

	var sshHosts []svccatalog.HostRecord
	for _, h := range snap.Hosts {
		if h.Scope() == svccatalog.ScopeSSH {
			sshHosts = append(sshHosts, h)
		}
	}
	deleted := sshHosts[len(sshHosts)-1]
	var matchingFile svccatalog.HostRecord
	for _, h := range snap.Hosts {
		if h.Scope() == svccatalog.ScopeFiles && h.Endpoint.Name == deleted.Endpoint.Name {
			matchingFile = h
			break
		}
	}
	if matchingFile.ID == "" {
		t.Fatalf("missing matching file site for %q", deleted.Endpoint.Name)
	}

	if err := s.core.DeleteSite(t.Context(), deleted.ID); err != nil {
		t.Fatalf("DeleteSite: %v", err)
	}
	if err := s.core.Close(); err != nil {
		t.Fatal(err)
	}

	restarted := bootedShellForCatalogTest(t, dir)
	restartedSnap := restarted.core.Catalog().Snapshot()
	if restarted.core.Catalog().HasHost(deleted.ID) {
		t.Fatal("deleted host UUID reappeared after restart")
	}
	if svccatalog.NewID() == deleted.ID {
		t.Fatal("fresh ID collided with deleted UUID")
	}
	if !slices.ContainsFunc(restartedSnap.Hosts, func(h svccatalog.HostRecord) bool { return h.ID == matchingFile.ID }) {
		t.Fatal("deleting SSH host affected its independent file site")
	}
}

func TestStableHostIDAcrossMidSliceDeletionAndSubsystems(t *testing.T) {
	dir := t.TempDir()
	s := bootedShellForCatalogTest(t, dir)
	svc := s.core.Catalog()
	snap := svc.Snapshot()

	var sshHosts, fileHosts []svccatalog.HostRecord
	for _, h := range snap.Hosts {
		if h.Scope() == svccatalog.ScopeSSH {
			sshHosts = append(sshHosts, h)
		} else {
			fileHosts = append(fileHosts, h)
		}
	}
	deletedSSH := sshHosts[1]
	survivorSSH := sshHosts[5]
	deletedFile := fileHosts[1]
	survivorFile := fileHosts[5]

	// Populate disconnected SSH tabs, file tabs, edit modals, and a paused transfer task across subsystems.
	s.catalog.OpenEditHost(survivorSSH.ID)
	s.catalog.OpenEditHost(deletedFile.ID)

	s.ssh.RestoreWorkspace(workspace.Snapshot{
		Tabs: []workspace.SavedTab{
			{Root: &workspace.Layout[workspace.Session]{Session: &workspace.Session{ProfileID: deletedSSH.ID, Endpoint: deletedSSH.Endpoint}}},
			{Root: &workspace.Layout[workspace.Session]{Session: &workspace.Session{ProfileID: survivorSSH.ID, Endpoint: survivorSSH.Endpoint}}},
		},
		ActiveSSH: 0,
	})
	s.files.RestoreWorkspace(&workspace.Snapshot{
		FileTabs: []workspace.FileTab{
			{ID: "del-file-tab", Session: workspace.Session{ProfileID: deletedFile.ID, Endpoint: deletedFile.Endpoint}},
			{ID: "surv-file-tab", Session: workspace.Session{ProfileID: survivorFile.ID, Endpoint: survivorFile.Endpoint}},
		},
		ActiveFile: 0,
	})
	s.publishWorkspaceSnapshot()

	s.core.Transfer().OnBackground(t.Context())
	taskSnap, err := s.core.Transfer().Enqueue(svctransfer.EnqueueRequest{
		Context: t.Context(),
		Owner:   svctransfer.OwnerDesktop,
		Session: svctransfer.SessionSpec{
			ProfileID: survivorFile.ID,
			Endpoint:  survivorFile.Endpoint,
		},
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

	deleteHost := func(id string) {
		t.Helper()
		if err := s.core.DeleteSite(t.Context(), id); err != nil {
			t.Fatalf("DeleteSite(%q): %v", id, err)
		}
		s.ssh.CloseByProfile(id)
		s.files.CloseByProfile(id)
		s.catalog.CleanupDeletedHost(id)
		s.publishWorkspaceSnapshot()
	}

	deleteHost(deletedSSH.ID)
	deleteHost(deletedFile.ID)

	if svc.HasHost(deletedSSH.ID) || svc.HasHost(deletedFile.ID) {
		t.Fatal("deleted host still present in catalog")
	}
	if !svc.HasHost(survivorSSH.ID) || !svc.HasHost(survivorFile.ID) {
		t.Fatal("surviving host disappeared after deletion")
	}
	if s.ssh.OpenTabCountForHost(deletedSSH.ID) != 0 || s.ssh.OpenTabCountForHost(survivorSSH.ID) != 1 {
		t.Fatalf("ssh tabs mismatch: deleted=%d survivor=%d", s.ssh.OpenTabCountForHost(deletedSSH.ID), s.ssh.OpenTabCountForHost(survivorSSH.ID))
	}
	if s.files.OpenTabCountForHost(deletedFile.ID) != 0 || s.files.OpenTabCountForHost(survivorFile.ID) != 1 {
		t.Fatalf("file tabs mismatch: deleted=%d survivor=%d", s.files.OpenTabCountForHost(deletedFile.ID), s.files.OpenTabCountForHost(survivorFile.ID))
	}
	survTasks := s.core.Transfer().Snapshot().Tasks
	if len(survTasks) != 1 || survTasks[0].ProfileID != survivorFile.ID || survTasks[0].Session.Temporary {
		t.Fatalf("surviving transfer task mutated: %+v", survTasks)
	}

	// Stale/missing hostID operations must be total no-ops without panicking.
	const stale = "nonexistent-profile-id"
	s.OpenHostSession(stale)
	s.OpenFileSession(stale)
	s.catalog.OpenEditHost(stale)
	s.catalog.OpenOtherProtocolHost(stale)
	if err := s.core.DeleteSite(t.Context(), stale); err == nil {
		t.Fatal("DeleteSite on missing hostID succeeded")
	}
}

func TestCatalogSaveSerializationDoesNotOverlap(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	pending := make(chan func(), 8)
	s.uiDispatch = func(fn func()) {
		pending <- fn
	}

	groups := s.core.Catalog().Snapshot().Groups
	var order []string
	var active, maxActive int
	record := func(name string, groupIdx int, newName string) {
		groupID := groups[groupIdx].ID
		s.queueCatalogMoveAsync(func() error {
			active++
			maxActive = max(maxActive, active)
			if _, err := s.core.Catalog().RenameGroup(groupID, newName); err != nil {
				return err
			}
			order = append(order, name+"-start")
			return nil
		}, func(err error) {
			active--
			if err != nil {
				t.Errorf("%s failed: %v", name, err)
			}
			order = append(order, name+"-done")
		})
	}

	record("op1", 0, "Group-1")
	record("op2", 1, "Group-2")
	record("op3", 2, "Group-3")

	if !s.catalogSaving || len(s.catalogReady) != 2 || len(order) != 1 || order[0] != "op1-start" {
		t.Fatalf("unexpected initial state: saving=%v ready=%d order=%v", s.catalogSaving, len(s.catalogReady), order)
	}
	snapAfter := s.core.Catalog().Snapshot()
	if idx := slices.IndexFunc(snapAfter.Groups, func(g svccatalog.GroupRecord) bool { return g.ID == groups[1].ID }); idx >= 0 && snapAfter.Groups[idx].Name == "Group-2" {
		t.Fatalf("queued mutation op2 ran prematurely")
	}

	for _, expectedLen := range []int{3, 5, 6} {
		select {
		case fn := <-pending:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for serialized catalog callback (order=%v)", order)
		}
		if len(order) != expectedLen {
			t.Fatalf("order=%v len=%d, want %d", order, len(order), expectedLen)
		}
	}
	want := []string{"op1-start", "op1-done", "op2-start", "op2-done", "op3-start", "op3-done"}
	if s.catalogSaving || maxActive != 1 || strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("final state: saving=%v maxActive=%d order=%v, want=%v", s.catalogSaving, maxActive, order, want)
	}
}

func TestShellGlobalToastQueueAndSectionsRenderSmoke(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	s.ShowToast(desktophost.Toast{ID: "dup", Title: "First"})
	s.ShowToast(desktophost.Toast{ID: "dup", Title: "Updated"})
	if len(s.pendingToasts) != 1 || s.pendingToasts[0].Title != "Updated" {
		t.Fatalf("toast deduplication failed: %+v", s.pendingToasts)
	}

	tt := ui.NewTester(func(c *ui.Context) {
		s.view(c)
	}, 1100, 720)
	for _, sec := range []desktophost.Section{
		desktophost.SectionSSH,
		desktophost.SectionFiles,
		desktophost.SectionGateways,
		desktophost.SectionMCP,
		desktophost.SectionSettings,
	} {
		s.SwitchSection(sec)
		tt.Frame()
		if s.CurrentSection() != sec {
			t.Fatalf("CurrentSection() = %v, want %v", s.CurrentSection(), sec)
		}
	}
	if len(s.pendingToasts) != 0 {
		t.Fatalf("pendingToasts was not drained during frame render: %+v", s.pendingToasts)
	}

	// Render startup unlock screen cleanly too.
	if err := s.core.ChangeVaultProtection(t.Context(), svccatalog.ProtectionChangeRequest{
		Kind: svccatalog.ProtectionEnable, New: "shell-test-passphrase", Confirm: "shell-test-passphrase",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.core.LockVault(t.Context()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Exercise background/foreground lifecycle forwarding.
	if err := s.core.UnlockVault(t.Context(), []byte("shell-test-passphrase")); err != nil {
		t.Fatal(err)
	}
	if err := s.OnEnterBackground(context.Background()); err != nil {
		t.Fatalf("OnEnterBackground: %v", err)
	}
	if err := s.OnEnterForeground(context.Background()); err != nil {
		t.Fatalf("OnEnterForeground: %v", err)
	}
}

func TestStatusConnectionErrorSummaryClassifiesRevokedHostKey(t *testing.T) {
	err := fmt.Errorf("authenticate SSH: %w", &knownhosts.RevokedError{})
	if got := locales.T(string(svcconn.ClassifyConnectionError(err))); got != locales.T("messageRevoked") {
		t.Fatalf("ClassifyConnectionError(RevokedError) = %q, want %q", got, locales.T("messageRevoked"))
	}
}

func TestStatusGatewayPoolAcquireDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx := t.Context()
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	hop := profile.GatewayHop{
		ID:   "gw-fail",
		Name: "Unreachable Jump",
		Kind: "ssh",
		SSH: &profile.Endpoint{
			Config: profile.Config{ID: "jump-1", Auth: "agent"},
			Name:   "Jump",
			Host:   "127.0.0.1",
			Port:   port,
			User:   "ops",
		},
	}
	if _, _, err := s.core.Conn().AcquireGatewayDialer(ctx, svcconn.ScopeTerminal, []profile.GatewayHop{hop}, ""); err == nil {
		t.Fatal("expected AcquireGatewayDialer to fail against closed port")
	}
	if entries := s.core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed gateway pool entry remained pooled: %+v", entries)
	}
	if _, _, err2 := s.core.Conn().AcquireGatewayDialer(ctx, svcconn.ScopeTerminal, []profile.GatewayHop{hop}, ""); err2 == nil {
		t.Fatal("expected second AcquireGatewayDialer to fail against closed port")
	}
	if entries := s.core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed gateway pool entry remained pooled after retry: %+v", entries)
	}
}

func TestStatusAcquireWGGatewayDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	vm, err := vault.OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := vm.Initialize(ctx, nil, nil); err != nil {
		vm.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := vm.ChangeProtection(ctx, "", "lock-passphrase", true); err != nil {
		vm.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	vm.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s := newTestShell(t, dir)
	if err := s.core.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	priv, err := wggateway.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := wggateway.PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	hop := profile.GatewayHop{
		ID:   "wg-fail",
		Name: "WG",
		Kind: "wireguard",
		WG: &wggateway.Config{
			PublicKey:          pub,
			ClientPublicKey:    pub,
			Endpoint:           "127.0.0.1:51820",
			Addresses:          []string{"10.0.0.2/32"},
			AllowedIPs:         []string{"10.0.0.0/24"},
			MTU:                1420,
			CredentialRevision: "rev1",
		},
	}
	if _, _, err := s.core.Conn().AcquireGatewayDialer(ctx, svcconn.ScopeTerminal, []profile.GatewayHop{hop}, ""); err == nil {
		t.Fatal("expected AcquireGatewayDialer(WG) to fail when vault is locked")
	}
	if entries := s.core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed wireguard entry remained pooled: %+v", entries)
	}
}
