package shell

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	catalogview "github.com/zeroy1024/Burrow/internal/desktop/views/catalog"
	mcpview "github.com/zeroy1024/Burrow/internal/desktop/views/mcp"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/migration"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

func newTestShell(t *testing.T, dir string) *Shell {
	t.Helper()
	s := New(Config{DataDir: dir, AppVersion: "dev"})
	// Avoid mygo.App.Region() main-thread dispatch when go test runs without mygo.App.Run().
	s.mcp = mcpview.New(mcpview.Deps{
		App:            s.core,
		MCP:            s.mcpCtrl,
		Host:           s,
		Dialogs:        s.dialogs,
		Theme:          theme.Current,
		ThemeEnv:       s.themeEnv,
		Surfaces:       s.surfaces,
		CopyText:       desktophost.WriteClipboardText,
		ShowMainWindow: s.showMainWindow,
		FormatLocale:   func() string { return "en-US" },
		OnDirty: func() {
			s.Invalidate()
			s.refreshTray()
		},
		Workers: &s.workers,
	})
	s.modals = desktophost.ModalRegistry{}
	s.registerModalSources()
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
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	prepared, err := s.core.Catalog().PrepareProtectionChange(svccatalog.ProtectionChangeRequest{
		Kind:    svccatalog.ProtectionEnable,
		New:     "strong-pass-123",
		Confirm: "strong-pass-123",
	})
	if err != nil {
		t.Fatalf("PrepareProtectionChange: %v", err)
	}
	assertPhase("protection changing", coreapp.PhaseLocked, false)
	s.core.Catalog().CancelProtectionChange(prepared)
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

type noopQuitHost struct {
	*Shell
	quitRequests int
}

func (h *noopQuitHost) RequestQuit() {
	h.quitRequests++
}

type stubOpenFileDialogs struct {
	openPath string
}

func (d stubOpenFileDialogs) OpenFile(desktophost.OpenFileOptions) (string, error) {
	return d.openPath, nil
}
func (d stubOpenFileDialogs) OpenFiles(desktophost.OpenFileOptions) ([]string, error) {
	return []string{d.openPath}, nil
}
func (d stubOpenFileDialogs) OpenDirectory(desktophost.OpenFileOptions) (string, error) {
	return "", nil
}
func (d stubOpenFileDialogs) SaveFile(desktophost.SaveFileOptions) (string, error) {
	return "", nil
}
func (d stubOpenFileDialogs) OpenFileAsync(_ context.Context, _ desktophost.OpenFileOptions, done func(string, error)) {
	done(d.openPath, nil)
}
func (d stubOpenFileDialogs) OpenFilesAsync(_ context.Context, _ desktophost.OpenFileOptions, done func([]string, error)) {
	done([]string{d.openPath}, nil)
}
func (d stubOpenFileDialogs) OpenDirectoryAsync(_ context.Context, _ desktophost.OpenFileOptions, done func(string, error)) {
	done("", nil)
}
func (d stubOpenFileDialogs) SaveFileAsync(_ context.Context, _ desktophost.SaveFileOptions, done func(string, error)) {
	done("", nil)
}

func TestTakeStagedMigrationDirDrainsBothShellAndSettings(t *testing.T) {
	dir := t.TempDir()
	s := newTestShell(t, dir)
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	s.syncBootState(nil)
	s.beginStartup()

	const (
		appVersion = "1.0.0"
		password   = "strong-migration-pass"
	)
	archivePath := filepath.Join(t.TempDir(), "backup."+migration.Extension)
	if err := migration.Export(t.Context(), s.core.Vault(), migration.ExportOptions{
		Directory:   dir,
		Destination: archivePath,
		Version:     appVersion,
		Password:    password,
	}); err != nil {
		t.Fatalf("migration.Export: %v", err)
	}

	host := &noopQuitHost{Shell: s}
	s.settings.Close()
	s.settings = settingsview.New(settingsview.Deps{
		App:           s.core,
		Host:          host,
		Dialogs:       stubOpenFileDialogs{openPath: archivePath},
		ThemeEnv:      s.themeEnv,
		Surfaces:      s.surfaces,
		AppVersion:    func() string { return appVersion },
		DataDirectory: func() string { return dir },
		OnMigrationStaged: func(stageDir string) {
			s.migrationStage = stageDir
			s.syncLifecycle()
			s.refreshTray()
		},
		OnDirty: s.Invalidate,
	})

	uiQueue := make(chan func(), 16)
	s.uiDispatch = func(fn func()) {
		uiQueue <- fn
	}
	drainUI := func() {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				return
			}
		}
	}

	s.settings.StartMigrationImport()
	s.settings.Wait()
	drainUI()

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		s.settings.RenderModals(c)
	}, 960, 680)
	tt.Frame()
	tt.Type(password)
	tt.Key(0, ui.KeyEnter)
	s.settings.Wait()
	drainUI()
	tt.Frame()

	if err := tt.Click(locales.T("migrationReplaceAction")); err != nil {
		t.Fatalf("click migrationReplaceAction: %v", err)
	}
	tt.Frame()

	wantStage := s.settings.StagedMigration()
	if wantStage == "" {
		t.Fatal("settings.StagedMigration() was empty after confirming replacement")
	}
	t.Cleanup(func() { _ = os.RemoveAll(wantStage) })

	if s.migrationStage != wantStage {
		t.Fatalf("Shell.migrationStage = %q, want %q", s.migrationStage, wantStage)
	}
	if host.quitRequests != 1 {
		t.Fatalf("quitRequests = %d, want 1", host.quitRequests)
	}
	if s.lifecyclePhase() != coreapp.PhaseMigrating || s.core.Phase() != coreapp.PhaseMigrating {
		t.Fatalf("phase = (%s, %s), want migrating", s.lifecyclePhase(), s.core.Phase())
	}

	first := s.takeStagedMigrationDir()
	if first != wantStage {
		t.Fatalf("first takeStagedMigrationDir() = %q, want %q", first, wantStage)
	}
	if s.migrationStage != "" || s.settings.StagedMigration() != "" || s.stagedMigrationDir() != "" {
		t.Fatalf("staged state not fully cleared: shell=%q settings=%q combined=%q",
			s.migrationStage, s.settings.StagedMigration(), s.stagedMigrationDir())
	}
	if second := s.takeStagedMigrationDir(); second != "" {
		t.Fatalf("second takeStagedMigrationDir() (finish path) = %q, want empty", second)
	}
}

func TestStartupBootPhaseIsMonotonicWithoutFlipFlop(t *testing.T) {
	t.Run("auto_unlocked_boot", func(t *testing.T) {
		s := newTestShell(t, t.TempDir())
		var (
			mu     sync.Mutex
			phases []coreapp.Phase
		)
		unsub := s.core.SubscribeDirty(func(topic coreapp.Topic) {
			if topic.Has(coreapp.TopicLifecycle) {
				mu.Lock()
				phases = append(phases, s.core.Phase())
				mu.Unlock()
			}
		})
		defer unsub()

		if got := s.core.Phase(); got != coreapp.PhaseBooting {
			t.Fatalf("initial core.Phase() = %s, want booting", got)
		}
		select {
		case <-s.core.ReadyChan():
			t.Fatal("core.ReadyChan() closed before Boot")
		default:
		}

		bootErr := s.core.Boot(t.Context())
		if bootErr != nil {
			t.Fatalf("core.Boot: %v", bootErr)
		}
		s.syncBootState(bootErr)

		if got := s.core.Phase(); got != coreapp.PhaseReady {
			t.Fatalf("after syncBootState: core.Phase() = %s, want ready", got)
		}
		if !s.security.ready || s.lifecyclePhase() != coreapp.PhaseReady {
			t.Fatalf("after syncBootState: security.ready=%v lifecyclePhase=%s", s.security.ready, s.lifecyclePhase())
		}
		select {
		case <-s.core.ReadyChan():
		default:
			t.Fatal("core.ReadyChan() still open after auto-unlocked Boot")
		}
		select {
		case <-s.updateReadyCh:
		default:
			t.Fatal("updateReadyCh still open after syncBootState on ready core")
		}

		s.beginStartup()
		if !s.security.initialized || !s.security.ready || !s.splash.visible || s.mcpCtrl == nil {
			t.Fatalf("after beginStartup: initialized=%v ready=%v splash=%v mcpCtrl=%v",
				s.security.initialized, s.security.ready, s.splash.visible, s.mcpCtrl != nil)
		}

		mu.Lock()
		gotPhases := slices.Clone(phases)
		mu.Unlock()
		wantPhases := []coreapp.Phase{coreapp.PhaseReady}
		if !slices.Equal(gotPhases, wantPhases) {
			t.Fatalf("core phase transitions = %v, want %v (no regression to booting)", gotPhases, wantPhases)
		}
	})

	t.Run("password_locked_then_unlock", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		db, err := store.Open(ctx, filepath.Join(dir, coreapp.DatabaseFilename))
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
		var (
			mu     sync.Mutex
			phases []coreapp.Phase
		)
		unsub := s.core.SubscribeDirty(func(topic coreapp.Topic) {
			if topic.Has(coreapp.TopicLifecycle) {
				mu.Lock()
				phases = append(phases, s.core.Phase())
				mu.Unlock()
			}
		})
		defer unsub()

		bootErr := s.core.Boot(ctx)
		if bootErr != nil {
			t.Fatalf("core.Boot(locked): %v", bootErr)
		}
		s.syncBootState(bootErr)
		s.beginStartup()

		if s.core.Phase() != coreapp.PhaseLocked || s.security.ready || s.security.status != "locked" || s.splash.visible {
			t.Fatalf("locked state mismatch: phase=%s ready=%v status=%q splash=%v",
				s.core.Phase(), s.security.ready, s.security.status, s.splash.visible)
		}
		select {
		case <-s.core.ReadyChan():
			t.Fatal("core.ReadyChan() closed while vault is locked")
		default:
		}
		select {
		case <-s.updateReadyCh:
			t.Fatal("updateReadyCh closed while vault is locked")
		default:
		}

		if err := s.core.UnlockVault(ctx, []byte("lock-passphrase")); err != nil {
			t.Fatalf("UnlockVault: %v", err)
		}
		s.completeStartup(nil)

		if s.core.Phase() != coreapp.PhaseReady || !s.security.ready || !s.security.initialized {
			t.Fatalf("unlocked state mismatch: phase=%s ready=%v initialized=%v",
				s.core.Phase(), s.security.ready, s.security.initialized)
		}
		select {
		case <-s.core.ReadyChan():
		default:
			t.Fatal("core.ReadyChan() not closed after unlock")
		}
		select {
		case <-s.updateReadyCh:
		default:
			t.Fatal("updateReadyCh not closed after unlock")
		}

		mu.Lock()
		gotPhases := slices.Clone(phases)
		mu.Unlock()
		wantPhases := []coreapp.Phase{coreapp.PhaseLocked, coreapp.PhaseReady}
		if !slices.Equal(gotPhases, wantPhases) {
			t.Fatalf("locked->unlocked phase transitions = %v, want %v", gotPhases, wantPhases)
		}
	})

	t.Run("boot_error_blocks_monotonically", func(t *testing.T) {
		s := newTestShell(t, t.TempDir())
		var (
			mu     sync.Mutex
			phases []coreapp.Phase
		)
		unsub := s.core.SubscribeDirty(func(topic coreapp.Topic) {
			if topic.Has(coreapp.TopicLifecycle) {
				mu.Lock()
				phases = append(phases, s.core.Phase())
				mu.Unlock()
			}
		})
		defer unsub()

		s.syncBootState(errors.New("vault open failed"))
		s.beginStartup()

		if s.core.Phase() != coreapp.PhaseLocked || s.security.ready || s.security.status != "blocked" || s.splash.visible {
			t.Fatalf("blocked state mismatch: phase=%s ready=%v status=%q splash=%v",
				s.core.Phase(), s.security.ready, s.security.status, s.splash.visible)
		}
		mu.Lock()
		gotPhases := slices.Clone(phases)
		mu.Unlock()
		wantPhases := []coreapp.Phase{coreapp.PhaseLocked}
		if !slices.Equal(gotPhases, wantPhases) {
			t.Fatalf("error boot phase transitions = %v, want %v", gotPhases, wantPhases)
		}
	})
}

func TestInitMCPBackendPreservesStopMCPWrapper(t *testing.T) {
	ctx := t.Context()
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(ctx); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	s.syncBootState(nil)
	s.beginStartup()
	if s.mcpCtrl == nil {
		t.Fatal("expected initMCPBackend to initialize mcpCtrl")
	}
	if s.mcpCtrl.Approvals().InteractiveApproverAttached() {
		t.Fatal("desktop shell must not enable interactive command approval by default")
	}
	s.syncMCPApproverAttached(true)
	if s.mcpCtrl.Approvals().InteractiveApproverAttached() {
		t.Fatal("syncMCPApproverAttached(true) must not auto-attach interactive command approval")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	if err := s.mcpCtrl.Configure(ctx, mcpctrl.Config{
		Enabled:       true,
		Host:          "127.0.0.1",
		Port:          port,
		RetentionDays: 30,
	}); err != nil {
		t.Fatalf("mcpCtrl.Configure: %v", err)
	}
	_, secret, err := s.mcpCtrl.CreateKey(ctx, store.MCPKey{Name: "stop-wrap-test"})
	if err != nil {
		t.Fatalf("mcpCtrl.CreateKey: %v", err)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial MCP listener %s: %v", addr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	req := fmt.Sprintf(
		"POST /mcp HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nAccept: application/json, text/event-stream\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: 32\r\n\r\n",
		addr, secret,
	)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("write partial MCP request: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read 100-continue response: %v", err)
	}
	if !strings.Contains(line, "100 Continue") {
		t.Fatalf("expected HTTP 100 Continue while holding request active, got %q", line)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	stopErr := s.core.LockVault(canceledCtx)
	if stopErr == nil {
		t.Fatal("expected LockVault with canceled context and active MCP request to return a stop error")
	}
	if !errcode.IsCode(stopErr, "messageUnableToStopTheMcpService") {
		t.Fatalf("stop error lost localized wrapper: %v", stopErr)
	}
	if !errors.Is(stopErr, context.Canceled) {
		t.Fatalf("stop error lost underlying context.Canceled cause: %v", stopErr)
	}
}
