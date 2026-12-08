package shell

import (
	"context"
	"errors"
	"testing"
	"time"

	coreapp "github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	catalogview "github.com/zeroy1024/Burrow/internal/desktop/views/catalog"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

func newTestShell(t *testing.T, dir string) *Shell {
	t.Helper()
	s := New(Config{DataDir: dir, AppVersion: "dev"})
	t.Cleanup(func() {
		s.closeConnections()
		s.catalog.Close()
		s.gateway.ClearTransientState()
		s.gateway.Wait()
		s.mcp.Wait()
		s.settings.Close()
		s.workers.Wait()
		if s.coreDirtyUnsub != nil {
			s.coreDirtyUnsub()
			s.coreDirtyUnsub = nil
		}
		if s.mcpCtrl != nil {
			_ = s.mcpCtrl.Close()
		}
		if s.core != nil {
			_ = s.core.Close()
		}
	})
	return s
}

func TestAppLifecyclePhaseAndUpdaterSync(t *testing.T) {
	s := newTestShell(t, t.TempDir())

	assertPhase := func(label string, want coreapp.Phase, wantReady bool) {
		t.Helper()
		s.syncLifecycle()
		if got := s.lifecyclePhase(); got != want {
			t.Fatalf("%s: lifecyclePhase() = %s, want %s", label, got, want)
		}
		if got := s.businessReady(); got != wantReady {
			t.Fatalf("%s: businessReady() = %v, want %v", label, got, wantReady)
		}
		if got := s.updatesAllowed(); got != wantReady {
			t.Fatalf("%s: updatesAllowed() = %v, want %v", label, got, wantReady)
		}
	}

	assertPhase("initial booting", coreapp.PhaseBooting, false)

	s.security.status = "migration"
	assertPhase("startup vault migration", coreapp.PhaseMigrating, false)

	s.security.status = "locked"
	s.security.requirePassword = true
	assertPhase("startup locked", coreapp.PhaseLocked, false)

	s.security.status = "blocked"
	assertPhase("startup blocked", coreapp.PhaseLocked, false)

	// Entering PhaseReady must close updateReadyCh once and allow updates.
	s.security.status = "ready"
	s.security.ready = true
	s.security.initialized = true
	assertPhase("ready", coreapp.PhaseReady, true)
	select {
	case <-s.updateReadyCh:
	default:
		t.Fatal("updateReadyCh was not closed upon entering PhaseReady")
	}

	// Rekeying protection suspends business operations cleanly.
	s.security.changing = true
	assertPhase("protection changing", coreapp.PhaseLocked, false)
	s.security.changing = false
	assertPhase("restored ready after protection change", coreapp.PhaseReady, true)

	// Device migration dialog open keeps businessReady() true; only staged restart enters PhaseMigrating.
	s.settings.OpenMigrationExport()
	assertPhase("migration dialog open", coreapp.PhaseReady, true)
	s.settings.ClearTransientState()
	s.migrationStage = "/tmp/staged"
	assertPhase("migration staged for restart", coreapp.PhaseMigrating, false)
	s.discardRequestedMigration()
	if got := s.lifecyclePhase(); got != coreapp.PhaseReady {
		t.Fatalf("after discardRequestedMigration: lifecyclePhase() = %s, want %s", got, coreapp.PhaseReady)
	}
	assertPhase("ready after discarding migration", coreapp.PhaseReady, true)

	// Quitting flags and context cancellation take highest precedence.
	s.quitPending = true
	assertPhase("quitPending", coreapp.PhaseQuitting, false)
	s.quitPending = false
	s.quitReady = true
	assertPhase("quitReady", coreapp.PhaseQuitting, false)
	s.quitReady = false
	s.closeConnections()
	if got := s.lifecyclePhase(); got != coreapp.PhaseQuitting {
		t.Fatalf("after closeConnections: lifecyclePhase() = %s, want %s", got, coreapp.PhaseQuitting)
	}
	if s.updatesAllowed() {
		t.Fatal("updatesAllowed() remained true after closeConnections")
	}
}

func TestAppLifecycleSyncsCorePhase(t *testing.T) {
	s := newTestShell(t, t.TempDir())

	s.syncLifecycle()
	if got := s.core.Phase(); got != coreapp.PhaseBooting || s.core.BusinessReady() {
		t.Fatalf("booting: core.Phase()=%s ready=%v", got, s.core.BusinessReady())
	}

	s.security.status = "locked"
	s.security.requirePassword = true
	s.syncLifecycle()
	if got := s.core.Phase(); got != coreapp.PhaseLocked || s.core.BusinessReady() || s.updatesAllowed() {
		t.Fatalf("locked: core.Phase()=%s ready=%v updates=%v", got, s.core.BusinessReady(), s.updatesAllowed())
	}

	s.security.status = "ready"
	s.security.ready = true
	s.security.initialized = true
	s.syncLifecycle()
	if got := s.core.Phase(); got != coreapp.PhaseReady || !s.core.BusinessReady() || !s.updatesAllowed() {
		t.Fatalf("ready: core.Phase()=%s ready=%v updates=%v", got, s.core.BusinessReady(), s.updatesAllowed())
	}

	s.migrationStage = "/tmp/staged"
	s.syncLifecycle()
	if got := s.core.Phase(); got != coreapp.PhaseMigrating || s.core.BusinessReady() {
		t.Fatalf("migrating: core.Phase()=%s ready=%v", got, s.core.BusinessReady())
	}
	s.discardRequestedMigration()
	if got := s.core.Phase(); got != coreapp.PhaseReady || !s.core.BusinessReady() {
		t.Fatalf("discard migration: core.Phase()=%s ready=%v", got, s.core.BusinessReady())
	}

	s.quitPending = true
	s.syncLifecycle()
	if got := s.core.Phase(); got != coreapp.PhaseQuitting || s.core.BusinessReady() {
		t.Fatalf("quitting: core.Phase()=%s ready=%v", got, s.core.BusinessReady())
	}
	s.quitPending = false
	s.syncLifecycle()
	if err := s.core.Transfer().PrepareQuit(t.Context()); err != nil {
		t.Fatalf("Transfer().PrepareQuit: %v", err)
	}
	s.syncLifecycle()
	if got := s.core.Phase(); got != coreapp.PhaseQuitting || s.core.BusinessReady() {
		t.Fatalf("transfer quitting: core.Phase()=%s ready=%v", got, s.core.BusinessReady())
	}
}

func TestSetHostWithEmptyIDPreservesLazyHostIndex(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	svc := s.core.Catalog()
	group, err := svc.UpsertGroup(svccatalog.ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatal(err)
	}
	existing := profile.Endpoint{
		Name: "Existing", Host: "10.0.0.1", Port: 22, User: "ops",
		Config: profile.Config{ID: "existing-host", Auth: "agent"},
	}
	if _, err := svc.UpsertHost(svccatalog.HostRecord{ID: existing.ID, Endpoint: existing}, group.ID); err != nil {
		t.Fatal(err)
	}
	unbound := profile.Endpoint{
		Name: "Unbound", Host: "10.0.0.2", Port: 22, User: "ops",
		Config: profile.Config{Auth: "agent"},
	}
	if _, err := svc.UpsertHost(svccatalog.HostRecord{Endpoint: unbound}, group.ID); err != nil {
		t.Fatal(err)
	}
	if !svc.HasHost("existing-host") {
		t.Fatal("existing host disappeared from catalog index after upserting host with empty ID")
	}
	if got, ok := svc.HostByID("existing-host"); !ok || got.Endpoint.Name != "Existing" {
		t.Fatalf("HostByID(existing-host) = (%+v, %v), want Existing", got, ok)
	}
}

func TestCentralModalGuardCoversEveryModalFlag(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	s.security.ready = true
	s.security.status = "ready"
	if s.AnyModalOpen() || s.ActiveModal() != "" {
		t.Fatalf("clean shell reported open modal: %q", s.ActiveModal())
	}

	// Seed saved hosts & groups so catalog/files/gateway/settings modals can open cleanly.
	group, err := s.core.Catalog().UpsertGroup(svccatalog.ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.core.Catalog().UpsertGroup(svccatalog.ScopeSSH, "", "Staging"); err != nil {
		t.Fatal(err)
	}
	hostRec, err := s.core.Catalog().UpsertHost(svccatalog.HostRecord{
		Endpoint: profile.Endpoint{
			Name: "Web-1", Host: "10.0.0.1", Port: 22, User: "ops",
			Config: profile.Config{Auth: "agent"},
		},
	}, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	fileGroup, err := s.core.Catalog().UpsertGroup(svccatalog.ScopeFiles, "", "Files")
	if err != nil {
		t.Fatal(err)
	}
	fileHostRec, err := s.core.Catalog().UpsertHost(svccatalog.HostRecord{
		Endpoint: profile.Endpoint{
			Name: "SFTP-1", Host: "10.0.0.2", Port: 22, User: "ops", Protocol: "sftp",
			Config: profile.Config{Auth: "agent"},
		},
	}, fileGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	gwRec, err := s.core.Catalog().UpsertGateway(svccatalog.GatewayRecord{
		Name: "Jump-1", Kind: "ssh", SSHProfileID: hostRec.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	var promptCleanup func()
	var conflictCleanup func()

	cases := []struct {
		name  string
		open  func()
		close func()
	}{
		// Shell-owned modals
		{"ssh-prompt", func() {
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = s.promptQueue.PromptAuth(ctx, svcconn.AuthPromptRequest{Address: "127.0.0.1:22"})
			}()
			deadline := time.Now().Add(time.Second)
			for !s.hasSSHPrompt() && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			promptCleanup = func() {
				cancel()
				<-done
			}
		}, func() {
			if promptCleanup != nil {
				promptCleanup()
				promptCleanup = nil
			}
		}},
		{"quit-confirm", func() { s.quitConfirmOpen = true }, func() { s.quitConfirmOpen = false }},
		{"terminal-error", func() { s.terminalErrorAlert = errors.New("terminal broken") }, func() { s.terminalErrorAlert = nil }},
		{"startup-unlock", func() { s.security.ready = false; s.security.status = "locked" }, func() { s.security.ready = true; s.security.status = "ready" }},

		// Catalog view modals
		{"host-dialog", func() { s.catalog.OpenAddHost(svccatalog.ScopeSSH) }, func() { s.catalog.CleanupDeletedHost(""); s.catalog = newCleanCatalogForModalTest(s) }},
		{"host-delete-dialog", func() { s.catalog.OpenDeleteHost(hostRec.ID) }, func() { s.catalog.CleanupDeletedHost(hostRec.ID) }},
		{"group-dialog", func() { s.catalog.OpenAddGroup(svccatalog.ScopeSSH) }, func() { s.catalog = newCleanCatalogForModalTest(s) }},
		{"group-rename-dialog", func() { s.catalog.OpenRenameGroup(group.ID) }, func() { s.catalog = newCleanCatalogForModalTest(s) }},
		{"group-delete-dialog", func() { s.catalog.OpenDeleteGroup(group.ID) }, func() { s.catalog = newCleanCatalogForModalTest(s) }},

		// Files view modal (Ch3 conflict resolver)
		{"file-conflict", func() {
			s.SwitchSection(desktophost.SectionFiles)
			s.files.RestoreWorkspace(&workspace.Snapshot{
				FileTabs: []workspace.FileTab{{
					ID: "file-view-1",
					Session: workspace.Session{
						ProfileID: fileHostRec.ID,
						Endpoint:  fileHostRec.Endpoint,
					},
				}},
				ActiveFile: 0,
			})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = s.files.ResolveConflict(ctx, svctransfer.ConflictRequest{
					TaskID: 1, ViewID: "file-view-1", TargetDir: "/", Entry: fileclient.Entry{Name: "a.txt"},
				})
			}()
			deadline := time.Now().Add(time.Second)
			for s.files.ActiveModal() == "" && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			conflictCleanup = func() {
				cancel()
				<-done
				s.files.CloseByProfile(fileHostRec.ID)
				s.SwitchSection(desktophost.SectionSSH)
			}
		}, func() {
			if conflictCleanup != nil {
				conflictCleanup()
				conflictCleanup = nil
			}
		}},

		// Gateway view modals
		{"gateway-dialog", func() { s.gateway.OpenAddDialog() }, func() { s.gateway.ClearTransientState() }},
		{"gateway-delete", func() { s.gateway.OpenDeleteDialog(gwRec.ID) }, func() { s.gateway.ClearTransientState() }},

		// MCP view modals
		{"mcp-policy", func() { s.mcp.OpenNewPolicyModal() }, func() { s.mcp.SetController(nil); s.reinitMCPForModalTest() }},
		{"mcp-key", func() { s.mcp.OpenNewKeyModal() }, func() { s.reinitMCPForModalTest() }},

		// Settings view modals
		{"unlock-modal", func() { s.settings.OpenUnlock() }, func() { s.settings.CloseUnlock() }},
		{"security-dialog", func() { s.settings.OpenProtectionDialog(svccatalog.ProtectionEnable) }, func() { s.settings.ClearTransientState() }},
		{"migration-dialog", func() { s.settings.OpenMigrationExport() }, func() { s.settings.ClearTransientState() }},
		{"credential-dialog", func() { s.settings.OpenClearPasswordsDialog() }, func() { s.settings.ClearTransientState() }},
		{"licenses-modal", func() { s.settings.OpenLicense(0) }, func() { s.settings.CloseLicense() }},
		{"shortcut-capture", func() { s.settings.StartShortcutRecording("app.settings") }, func() { s.settings.CancelShortcutRecording() }},
	}

	seen := map[string]bool{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if seen[tc.name] {
				t.Fatalf("duplicate modal case %q", tc.name)
			}
			seen[tc.name] = true
			tc.open()
			defer tc.close()
			if !s.AnyModalOpen() {
				t.Fatalf("modal %q not detected by Shell.AnyModalOpen()", tc.name)
			}
			if got := s.ActiveModal(); got != tc.name {
				t.Fatalf("Shell.ActiveModal() = %q, want %q", got, tc.name)
			}
		})
		if s.AnyModalOpen() {
			t.Fatalf("modal %q leaked open state after close: ActiveModal()=%q", tc.name, s.ActiveModal())
		}
	}

	// Verify SSH modal source registration is wired into ModalRegistry as well.
	var registryCheck desktophost.ModalSource = s.ssh
	if registryCheck.ActiveModal() != "" {
		t.Fatalf("fresh ssh view reported active modal %q", registryCheck.ActiveModal())
	}
}

func newCleanCatalogForModalTest(s *Shell) *catalogview.View {
	// Rebuild a clean catalog view and refresh the modal registry so subsequent cases stay isolated.
	s.catalog.Close()
	s.initViews(Config{}, "dev")
	s.modals = desktophost.ModalRegistry{}
	s.registerModalSources()
	return s.catalog
}

func (s *Shell) reinitMCPForModalTest() {
	s.mcp.Wait()
	s.initViews(Config{}, "dev")
	s.modals = desktophost.ModalRegistry{}
	s.registerModalSources()
}
