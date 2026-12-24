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
	coreapp "github.com/zeroy1024/Burrow/core/app"
	mcpctrl "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	mcphttp "github.com/zeroy1024/Burrow/core/mcp"
	"github.com/zeroy1024/Burrow/core/testkit"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	catalogview "github.com/zeroy1024/Burrow/desktop/internal/views/catalog"
	mcpview "github.com/zeroy1024/Burrow/desktop/internal/views/mcp"
	settingsview "github.com/zeroy1024/Burrow/desktop/internal/views/settings"
)

func newTestShell(t *testing.T, dir string) *Shell {
	t.Helper()
	return newTestShellWithVersion(t, dir, "dev")
}

func newTestShellWithVersion(t *testing.T, dir, version string) *Shell {
	t.Helper()
	s := New(Config{DataDir: dir, AppVersion: version})
	// Avoid mygo.App.Region() main-thread dispatch when go test runs without mygo.App.Run().
	s.mcp = mcpview.New(mcpview.Deps{
		App:            s.core,
		MCP:            s.mcpCtrl,
		Host:           s,
		Dialogs:        s.dialogs,
		Theme:          theme.Current,
		ThemeEnv:       s.themeEnv,
		Surfaces:       s.surfaces,
		CopyText:       func(string) { t.Error("unexpected system clipboard request in a background test") },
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
			_ = s.mcpCtrl.(*mcpctrl.Controller).Close()
		}
		if s.core != nil {
			_ = s.core.Close()
		}
	})
	return s
}

func TestShellObservesAppLifecycleAndUpdaterReadiness(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s := newTestShell(t, dir)
	assertPhase := func(want coreapp.Phase) {
		t.Helper()
		s.observeLifecycle()
		if s.core.Phase() != want || s.businessReady() != (want == coreapp.PhaseReady) {
			t.Fatalf("phase=%s ready=%v, want phase=%s", s.core.Phase(), s.businessReady(), want)
		}
	}

	if err := s.core.CancelMigration(); err != nil {
		t.Fatal(err)
	}
	assertPhase(coreapp.PhaseBooting)
	if err := s.core.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	assertPhase(coreapp.PhaseReady)
	select {
	case <-s.core.ReadyChan():
	default:
		t.Fatal("updater readiness was not published")
	}
	sawChanging := false
	defer s.core.SubscribeDirty(func(topic coreapp.Topic) {
		if topic.Has(coreapp.TopicLifecycle) && s.core.Phase() == coreapp.PhaseLocked {
			sawChanging = true
		}
	})()
	if err := s.core.ChangeVaultProtection(ctx, coreapp.ProtectionChangeRequest{
		Kind: coreapp.ProtectionEnable, New: "strong-pass-123", Confirm: "strong-pass-123",
	}); err != nil || !sawChanging {
		t.Fatalf("protection change did not publish a locked phase: %v", err)
	}
	assertPhase(coreapp.PhaseReady)
	if err := s.core.LockVault(ctx); err != nil {
		t.Fatal(err)
	}
	assertPhase(coreapp.PhaseLocked)
	if !s.startupModalActive() {
		t.Fatal("lock did not select the unlock UI")
	}
	if err := s.core.UnlockVault(ctx, []byte("strong-pass-123")); err != nil {
		t.Fatal(err)
	}
	assertPhase(coreapp.PhaseReady)
	s.settings.OpenMigrationExport()
	assertPhase(coreapp.PhaseReady)
	s.settings.ClearTransientState()
	stage, err := os.MkdirTemp(dir, ".migration-staging-")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.core.StageMigration(ctx, stage); err != nil {
		t.Fatal(err)
	}
	assertPhase(coreapp.PhaseMigrating)
	s.discardRequestedMigration()
	assertPhase(coreapp.PhaseReady)
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging still exists after cancellation: %v", err)
	}

	s.quitPending = true
	if !s.interactionBlocked() {
		t.Fatal("quit attempt did not block window interactions")
	}
	assertPhase(coreapp.PhaseReady)
	if err := s.core.PrepareQuit(ctx); err != nil {
		t.Fatal(err)
	}
	assertPhase(coreapp.PhaseQuitting)
}

func TestSetHostWithEmptyIDPreservesLazyHostIndex(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	svc := s.core.Catalog()
	group, err := svc.UpsertGroup(coreapp.ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatal(err)
	}
	existing := profile.Endpoint{
		Name: "Existing", Host: "10.0.0.1", Port: 22, User: "ops",
		Config: profile.Config{ID: "existing-host", Auth: "agent"},
	}
	if _, err := svc.UpsertHost(coreapp.HostRecord{ID: existing.ID, Endpoint: existing}, group.ID); err != nil {
		t.Fatal(err)
	}
	unbound := profile.Endpoint{
		Name: "Unbound", Host: "10.0.0.2", Port: 22, User: "ops",
		Config: profile.Config{Auth: "agent"},
	}
	if _, err := svc.UpsertHost(coreapp.HostRecord{Endpoint: unbound}, group.ID); err != nil {
		t.Fatal(err)
	}
	if !svc.HasHost("existing-host") {
		t.Fatal("existing host disappeared from catalog index after upserting host with empty ID")
	}
	if got, ok := svc.HostByID("existing-host"); !ok || got.Endpoint.Name != "Existing" {
		t.Fatalf("HostByID(existing-host) = (%+v, %v), want Existing", got, ok)
	}
}

func TestSSHAuthLongInstructionKeepsConnectVisible(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.promptQueue.PromptAuth(ctx, testkit.AuthPromptRequest{
			Address: "192.0.2.1:22", Instruction: strings.Repeat("Company access terms.\n", 42), Question: "Password",
		})
	}()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(time.Second); !s.hasSSHPrompt() && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		s.renderSSHPromptModal(c)
	}, 1000, 640)
	tt.Advance(time.Second)
	connect, ok := tt.Find(locales.T("messageConnect"))
	if !ok || connect.H < theme.Current().Size.Control-0.01 || connect.Y+connect.H > 640-theme.Current().Space.XL {
		t.Fatalf("long challenge clipped the connect button: %v", connect)
	}
	if err := tt.Click(locales.T("commonCancel")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not dismiss the long challenge")
	}
}

func TestCentralModalGuardCoversEveryModalFlag(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	if s.AnyModalOpen() || s.ActiveModal() != "" {
		t.Fatalf("clean shell reported open modal: %q", s.ActiveModal())
	}
	if err := s.core.ChangeVaultProtection(t.Context(), coreapp.ProtectionChangeRequest{
		Kind: coreapp.ProtectionEnable, New: "modal-test-passphrase", Confirm: "modal-test-passphrase",
	}); err != nil {
		t.Fatal(err)
	}

	// Seed saved hosts & groups so catalog/files/gateway/settings modals can open cleanly.
	group, err := s.core.Catalog().UpsertGroup(coreapp.ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.core.Catalog().UpsertGroup(coreapp.ScopeSSH, "", "Staging"); err != nil {
		t.Fatal(err)
	}
	hostRec, err := s.core.Catalog().UpsertHost(coreapp.HostRecord{
		Endpoint: profile.Endpoint{
			Name: "Web-1", Host: "10.0.0.1", Port: 22, User: "ops",
			Config: profile.Config{Auth: "agent"},
		},
	}, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	fileGroup, err := s.core.Catalog().UpsertGroup(coreapp.ScopeFiles, "", "Files")
	if err != nil {
		t.Fatal(err)
	}
	fileHostRec, err := s.core.Catalog().UpsertHost(coreapp.HostRecord{
		Endpoint: profile.Endpoint{
			Name: "SFTP-1", Host: "10.0.0.2", Port: 22, User: "ops", Protocol: "sftp",
			Config: profile.Config{Auth: "agent"},
		},
	}, fileGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	gwRec, err := s.core.Catalog().UpsertGateway(coreapp.GatewayRecord{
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
				_, _ = s.promptQueue.PromptAuth(ctx, testkit.AuthPromptRequest{Address: "127.0.0.1:22"})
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
		{"startup-unlock", func() {
			if err := s.core.LockVault(t.Context()); err != nil {
				t.Fatal(err)
			}
		}, func() {
			if err := s.core.UnlockVault(t.Context(), []byte("modal-test-passphrase")); err != nil {
				t.Fatal(err)
			}
		}},

		// Catalog view modals
		{"host-dialog", func() { s.catalog.OpenAddHost(coreapp.ScopeSSH) }, func() { s.catalog.CleanupDeletedHost(""); s.catalog = newCleanCatalogForModalTest(s) }},
		{"host-delete-dialog", func() { s.catalog.OpenDeleteHost(hostRec.ID) }, func() { s.catalog.CleanupDeletedHost(hostRec.ID) }},
		{"group-dialog", func() { s.catalog.OpenAddGroup(coreapp.ScopeSSH) }, func() { s.catalog = newCleanCatalogForModalTest(s) }},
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
				_, _ = s.conflicts.ResolveConflict(ctx, coreapp.ConflictRequest{
					TaskID: 1, ViewID: "file-view-1", TargetDir: "/", Entry: coreapp.FileEntry{Name: "a.txt"},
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
		{"security-dialog", func() { s.settings.OpenProtectionDialog(coreapp.ProtectionEnable) }, func() { s.settings.ClearTransientState() }},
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

func TestConfirmedMigrationIsHandedOffToCoreExactlyOnce(t *testing.T) {
	dir := t.TempDir()
	const appVersion = "1.0.0"
	s := newTestShellWithVersion(t, dir, appVersion)
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	s.beginStartup()

	const password = "strong-migration-pass"
	archivePath := filepath.Join(t.TempDir(), "backup."+coreapp.MigrationExtension)
	if err := s.core.ExportMigration(t.Context(), archivePath, password); err != nil {
		t.Fatalf("ExportMigration: %v", err)
	}

	host := &noopQuitHost{Shell: s}
	s.settings.Close()
	s.settings = settingsview.New(settingsview.Deps{
		App:        s.core,
		Host:       host,
		Dialogs:    stubOpenFileDialogs{openPath: archivePath},
		ThemeEnv:   s.themeEnv,
		Surfaces:   s.surfaces,
		AppVersion: func() string { return appVersion },
		OnDirty:    s.Invalidate,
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

	s.settings.Wait()
	drainUI()
	wantStage := s.core.MigrationStage()
	if wantStage == "" {
		t.Fatal("core did not take ownership after confirming replacement")
	}
	if host.quitRequests != 1 || s.core.Phase() != coreapp.PhaseMigrating {
		t.Fatalf("quitRequests=%d phase=%s, want one quit while migrating", host.quitRequests, s.core.Phase())
	}
	relaunch, err := s.core.PrepareQuitResult(t.Context())
	if err != nil || !relaunch || s.core.MigrationStage() != "" {
		t.Fatalf("migration handoff: relaunch=%v stage=%q err=%v", relaunch, s.core.MigrationStage(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".migration-pending", "incoming", "burrow.db")); err != nil {
		t.Fatalf("migration did not publish the staged data: %v", err)
	}
	if _, err := os.Stat(wantStage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage remains at the old path: %v", err)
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

		if got := s.core.Phase(); got != coreapp.PhaseReady {
			t.Fatalf("after Boot: core.Phase() = %s, want ready", got)
		}
		select {
		case <-s.core.ReadyChan():
		default:
			t.Fatal("core.ReadyChan() still open after auto-unlocked Boot")
		}

		if err := s.attachMCP(mcphttp.NewServer); err != nil {
			t.Fatal(err)
		}
		s.beginStartup()
		if !s.workspaceInitialized || !s.workspaceVisible() || !s.splash.visible || s.mcpCtrl == nil {
			t.Fatalf("after beginStartup: initialized=%v visible=%v splash=%v mcpCtrl=%v",
				s.workspaceInitialized, s.workspaceVisible(), s.splash.visible, s.mcpCtrl != nil)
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
		db, err := testkit.OpenStore(ctx, filepath.Join(dir, coreapp.DatabaseFilename))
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
		s.beginStartup()

		if s.core.Phase() != coreapp.PhaseLocked || s.workspaceVisible() || !s.startupModalActive() || s.splash.visible {
			t.Fatalf("locked state mismatch: phase=%s workspace=%v unlock=%v splash=%v",
				s.core.Phase(), s.workspaceVisible(), s.startupModalActive(), s.splash.visible)
		}
		select {
		case <-s.core.ReadyChan():
			t.Fatal("core.ReadyChan() closed while vault is locked")
		default:
		}

		if err := s.core.UnlockVault(ctx, []byte("lock-passphrase")); err != nil {
			t.Fatalf("UnlockVault: %v", err)
		}
		s.observeLifecycle()

		if s.core.Phase() != coreapp.PhaseReady || !s.workspaceVisible() || !s.workspaceInitialized {
			t.Fatalf("unlocked state mismatch: phase=%s ready=%v initialized=%v",
				s.core.Phase(), s.workspaceVisible(), s.workspaceInitialized)
		}
		select {
		case <-s.core.ReadyChan():
		default:
			t.Fatal("core.ReadyChan() not closed after unlock")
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
		ctx := t.Context()
		dir := t.TempDir()
		db, err := testkit.OpenStore(ctx, filepath.Join(dir, coreapp.DatabaseFilename))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SaveSetting(ctx, "preferences", []byte(`{"transferParallel":"invalid"}`)); err != nil {
			t.Fatal(err)
		}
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

		if err := s.core.Boot(ctx); err != nil {
			t.Fatal(err)
		}
		s.beginStartup()

		if s.core.Phase() != coreapp.PhaseLocked || s.workspaceVisible() || s.core.StartupError() == nil || s.splash.visible {
			t.Fatalf("blocked state mismatch: phase=%s workspace=%v startupErr=%v splash=%v",
				s.core.Phase(), s.workspaceVisible(), s.core.StartupError(), s.splash.visible)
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

func TestDesktopMCPApprovalOnMCPPage(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	dispatch, drain := newTestUIQueue()
	s.uiDispatch = dispatch
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.attachMCP(mcphttp.NewServer); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	s.splash.dismiss()
	s.SwitchSection(desktophost.SectionMCP)

	queue := s.mcpCtrl.(*mcpctrl.Controller).Approvals()
	pending := make(chan struct{}, 1)
	unsubscribe := s.core.SubscribeDirty(func(topic coreapp.Topic) {
		if topic.Has(coreapp.TopicMCP) && queue.Len() > 0 {
			select {
			case pending <- struct{}{}:
			default:
			}
		}
	})
	defer unsubscribe()
	result := make(chan error, 1)
	go func() {
		result <- queue.Request(t.Context(), mcpctrl.ApprovalRequest{
			ApprovalDetails: mcpctrl.ApprovalDetails{Tool: "ssh_exec", Policies: "manual"},
			Command:         "echo tray-wake-ok",
		})
	}()
	select {
	case <-pending:
		s.mcp.SyncFromController()
	case err := <-result:
		t.Fatalf("request completed before approval: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no pending approval notification")
	}

	// Render the entire window so page and global dialogs share a single frame.
	tt := ui.NewTester(s.view, 1110, 734)
	s.workers.Wait()
	drain()
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if err := tt.Click(locales.T("mcpApproveOnce")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("approval did not resolve the request")
	}
}

func TestDesktopMCPPresentsLocalizedStopError(t *testing.T) {
	ctx := t.Context()
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(ctx); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	if err := s.attachMCP(mcphttp.NewServer); err != nil {
		t.Fatal(err)
	}
	s.beginStartup()
	if s.mcpCtrl == nil {
		t.Fatal("expected desktop to present an attached MCP controller")
	}
	if s.mcpCtrl.(*mcpctrl.Controller).Approvals().InteractiveApproverAttached() {
		t.Fatal("desktop shell must not enable interactive command approval by default")
	}
	s.syncMCPApproverAttached(true)
	if s.mcpCtrl.(*mcpctrl.Controller).Approvals().InteractiveApproverAttached() {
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
	_, secret, err := s.mcpCtrl.(*mcpctrl.Controller).CreateKey(ctx, testkit.MCPKey{Name: "stop-wrap-test"})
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
