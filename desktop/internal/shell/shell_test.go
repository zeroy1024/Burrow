package shell

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	settingsview "github.com/zeroy1024/Burrow/desktop/internal/views/settings"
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
		sshGroups := make([]coreapp.GroupRecord, 3)
		fileGroups := make([]coreapp.GroupRecord, 3)
		for i, name := range []string{"Prod", "Staging", "Dev"} {
			g, err := svc.UpsertGroup(coreapp.ScopeSSH, "", name)
			if err != nil {
				t.Fatal(err)
			}
			sshGroups[i] = g
			fg, err := svc.UpsertGroup(coreapp.ScopeFiles, "", name)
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
			if _, err := svc.UpsertHost(coreapp.HostRecord{Endpoint: ep}, sshGroups[gIdx].ID); err != nil {
				t.Fatal(err)
			}
			fep := profile.Endpoint{
				Name: name, Protocol: "sftp", Host: "10.0.0." + string(rune('1'+i)), Port: 22, User: "ops",
				Config: profile.Config{Auth: "agent"},
			}
			if _, err := svc.UpsertHost(coreapp.HostRecord{Endpoint: fep}, fileGroups[gIdx].ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.core.SaveCatalogWithWorkspace(t.Context(), s.workspaceSnapshot(), nil); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestTrayPanelInsets(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	dispatch, drain := newTestUIQueue()
	s.uiDispatch = dispatch
	openLabel := locales.T("messageOpenBurrow")
	tt := ui.NewTester(func(c *ui.Context) {
		drain()
		s.trayPanelView(c)
	}, 360, 480)
	s.workers.Wait()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q in %v", label, tt.Texts())
		}
		return r
	}
	panel := find("Burrow")
	title := find(locales.T("messageMcpService"))
	toggle := find(locales.T("messageEnableMcpService"))
	open := find(openLabel)
	settings := find(locales.T("settingsTitle"))
	quit := find(locales.T("messageQuitApp"))
	const pad, content = uikit.PopoverInset, uikit.PopoverActionInset
	near := func(a, b float32) bool { return a-b < 0.5 && b-a < 0.5 }
	if !near(title.X-panel.X, pad+content) || !near(panel.X+panel.W-toggle.X-toggle.W, pad+content) {
		t.Errorf("uneven header insets: panel=%v title=%v toggle=%v", panel, title, toggle)
	}
	// A full-width divider with outer margins would overflow the right edge.
	img := tt.Image()
	y := int(open.Y - theme.SpaceSM - theme.Current().Size.Divider/2)
	left, right := int(title.X), int(toggle.X+toggle.W)
	line := img.RGBAAt(left, y)
	if line == img.RGBAAt(left-1, y) || line != img.RGBAAt(right-1, y) || line == img.RGBAAt(right, y) {
		t.Errorf("divider does not align with header at x=[%d,%d), y=%d", left, right, y)
	}
	if !near(open.X-panel.X, pad) || !near(panel.X+panel.W-quit.X-quit.W, pad) {
		t.Errorf("uneven action insets: panel=%v open=%v quit=%v", panel, open, quit)
	}
	if !near(settings.X-open.X-open.W, pad) || !near(quit.X-settings.X-settings.W, pad) {
		t.Errorf("unexpected action spacing: open=%v settings=%v quit=%v", open, settings, quit)
	}
	for _, button := range []ui.Rect{open, settings, quit} {
		if !near(button.H, open.H) || !near(panel.Y+panel.H-button.Y-button.H, pad) {
			t.Errorf("misaligned action: panel=%v open=%v button=%v", panel, open, button)
		}
	}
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

func TestCatalogDeletingHighestIDDoesNotReuseItAfterRestart(t *testing.T) {
	dir := t.TempDir()
	s := bootedShellForCatalogTest(t, dir)
	svc := s.core.Catalog()
	snap := svc.Snapshot()

	var sshHosts []coreapp.HostRecord
	for _, h := range snap.Hosts {
		if h.Scope() == coreapp.ScopeSSH {
			sshHosts = append(sshHosts, h)
		}
	}
	deleted := sshHosts[len(sshHosts)-1]
	var matchingFile coreapp.HostRecord
	for _, h := range snap.Hosts {
		if h.Scope() == coreapp.ScopeFiles && h.Endpoint.Name == deleted.Endpoint.Name {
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
	if testkit.NewCatalogID() == deleted.ID {
		t.Fatal("fresh ID collided with deleted UUID")
	}
	if !slices.ContainsFunc(restartedSnap.Hosts, func(h coreapp.HostRecord) bool { return h.ID == matchingFile.ID }) {
		t.Fatal("deleting SSH host affected its independent file site")
	}
}

func TestStableHostIDAcrossMidSliceDeletionAndSubsystems(t *testing.T) {
	dir := t.TempDir()
	s := bootedShellForCatalogTest(t, dir)
	svc := s.core.Catalog()
	snap := svc.Snapshot()

	var sshHosts, fileHosts []coreapp.HostRecord
	for _, h := range snap.Hosts {
		if h.Scope() == coreapp.ScopeSSH {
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
	taskSnap, err := s.core.Transfer().Enqueue(testkit.TransferEnqueueRequest{
		Context: t.Context(),
		Owner:   testkit.TransferOwnerDesktop,
		Session: coreapp.TransferSession{
			ProfileID: survivorFile.ID,
			Endpoint:  survivorFile.Endpoint,
		},
		SourceRemote:   false,
		SourcePath:     filepath.Join(dir, "keep.txt"),
		TargetPath:     "/remote",
		Entry:          coreapp.FileEntry{Name: "keep.txt", Size: 12},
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

func TestGatewaySidebarControls(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	dispatch, drain := newTestUIQueue()
	s.uiDispatch = dispatch
	s.SwitchSection(desktophost.SectionGateways)
	tt := ui.NewTester(func(c *ui.Context) {
		drain()
		s.view(c)
	}, 1100, 720)
	tt.Advance(500 * time.Millisecond)
	edge, ok := tt.Find(locales.T("messageResizeGatewaySidebar"))
	if !ok {
		t.Fatalf("missing gateway sidebar splitter: %v", tt.Texts())
	}
	x := edge.X + edge.W/2
	tt.Press(x, edge.Y+100)
	tt.Move(x+40, edge.Y+100)
	tt.Release(x+40, edge.Y+100)
	tt.Frame()
	wider, ok := tt.Find(locales.T("messageResizeGatewaySidebar"))
	if !ok || wider.X <= edge.X {
		t.Fatalf("sidebar did not resize: %v -> %v", edge, wider)
	}
	if err := tt.Click(locales.T("messageCollapseGatewaySidebar")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !s.gateway.SidebarCollapsed() || !tt.HasText(locales.T("messageExpandGatewaySidebar")) {
		t.Fatal("gateway sidebar did not collapse")
	}
	mods, key, ok := settingsview.BindingToKey(s.settings.ShortcutBinding("host.search"))
	if !ok {
		t.Fatal("missing search shortcut")
	}
	tt.Key(mods, key)
	tt.Advance(time.Second)
	tt.Type("test")
	if s.gateway.SidebarCollapsed() || !tt.HasText(locales.T("messageNoMatchingGateways")) {
		t.Fatal("search did not reveal and focus the gateway sidebar")
	}
	tt.Key(0, ui.KeyEscape)
	if tt.HasText(locales.T("messageNoMatchingGateways")) {
		t.Fatal("clearing the query left an empty search message")
	}
	mods, key, ok = settingsview.BindingToKey(s.settings.ShortcutBinding("session.new"))
	if !ok {
		t.Fatal("missing new gateway shortcut")
	}
	tt.Key(mods, key)
	tt.Advance(300 * time.Millisecond)
	if s.gateway.ActiveModal() != "gateway-dialog" || !tt.HasText(locales.T("messageSelectASavedSshHost")) {
		t.Fatal("new shortcut should open the SSH editor directly")
	}
	if err := tt.Click("SSH"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	if s.gateway.ActiveModal() != "gateway-dialog" || tt.HasText(locales.T("gatewayTunnelsAndNetworks")) {
		t.Fatal("Escape should dismiss only the type menu")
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
	if err := s.core.ChangeVaultProtection(t.Context(), coreapp.ProtectionChangeRequest{
		Kind: coreapp.ProtectionEnable, New: "shell-test-passphrase", Confirm: "shell-test-passphrase",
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
	if got := locales.T(string(testkit.ClassifyConnectionError(err))); got != locales.T("messageRevoked") {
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
	if _, _, err := s.core.Conn().AcquireGatewayDialer(ctx, testkit.ConnScopeTerminal, []profile.GatewayHop{hop}, ""); err == nil {
		t.Fatal("expected AcquireGatewayDialer to fail against closed port")
	}
	if entries := s.core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed gateway pool entry remained pooled: %+v", entries)
	}
	if _, _, err2 := s.core.Conn().AcquireGatewayDialer(ctx, testkit.ConnScopeTerminal, []profile.GatewayHop{hop}, ""); err2 == nil {
		t.Fatal("expected second AcquireGatewayDialer to fail against closed port")
	}
	if entries := s.core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed gateway pool entry remained pooled after retry: %+v", entries)
	}
}

func TestStatusAcquireWGGatewayDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := testkit.OpenStore(ctx, filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	vm, err := testkit.OpenVaultWithKeyStore(ctx, db, dir, nil)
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

	priv, err := profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := profile.WireGuardPublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	hop := profile.GatewayHop{
		ID:   "wg-fail",
		Name: "WG",
		Kind: "wireguard",
		WG: &profile.WireGuardConfig{
			PublicKey:          pub,
			ClientPublicKey:    pub,
			Endpoint:           "127.0.0.1:51820",
			Addresses:          []string{"10.0.0.2/32"},
			AllowedIPs:         []string{"10.0.0.0/24"},
			MTU:                1420,
			CredentialRevision: "rev1",
		},
	}
	if _, _, err := s.core.Conn().AcquireGatewayDialer(ctx, testkit.ConnScopeTerminal, []profile.GatewayHop{hop}, ""); err == nil {
		t.Fatal("expected AcquireGatewayDialer(WG) to fail when vault is locked")
	}
	if entries := s.core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed wireguard entry remained pooled: %+v", entries)
	}
}
