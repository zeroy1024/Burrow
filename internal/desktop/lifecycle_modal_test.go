package desktop

import (
	"context"
	"testing"
	"time"

	coreapp "github.com/zeroy1024/Burrow/internal/app"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

func TestAppLifecyclePhaseAndUpdaterSync(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &app{
		ctx:           ctx,
		cancel:        cancel,
		updateReadyCh: make(chan struct{}),
	}

	assertPhase := func(label string, want appLifecyclePhase, wantReady bool) {
		t.Helper()
		a.syncLifecycle()
		if got := a.lifecyclePhase(); got != want {
			t.Fatalf("%s: lifecyclePhase() = %s, want %s", label, got, want)
		}
		if got := a.businessReady(); got != wantReady {
			t.Fatalf("%s: businessReady() = %v, want %v", label, got, wantReady)
		}
		if got := a.updatesAllowed(); got != wantReady {
			t.Fatalf("%s: updatesAllowed() = %v, want %v", label, got, wantReady)
		}
	}

	assertPhase("initial booting", phaseBooting, false)

	a.security.status = "migration"
	assertPhase("startup vault migration", phaseMigrating, false)

	a.security.status = "locked"
	a.security.requirePassword = true
	assertPhase("startup locked", phaseLocked, false)

	a.security.status = "blocked"
	assertPhase("startup blocked", phaseLocked, false)

	// Entering phaseReady must close updateReadyCh once and allow updates.
	a.security.status = "ready"
	a.security.ready = true
	a.security.initialized = true
	assertPhase("ready", phaseReady, true)
	select {
	case <-a.updateReadyCh:
	default:
		t.Fatal("updateReadyCh was not closed upon entering phaseReady")
	}

	// Rekeying protection suspends business operations cleanly.
	a.security.changing = true
	assertPhase("protection changing", phaseLocked, false)
	a.security.changing = false
	assertPhase("restored ready after protection change", phaseReady, true)

	// Device migration dialog/file-picker busy keeps businessReady() true so active
	// MCP requests and transfers are not interrupted; only staged restart enters phaseMigrating.
	a.migrationDraft = &migrationDraft{step: migrationExport}
	assertPhase("migration dialog idle", phaseReady, true)
	a.migrationDraft.busy = true
	assertPhase("migration dialog busy", phaseReady, true)
	a.migrationDraft = nil
	a.migrationStage = "/tmp/staged"
	assertPhase("migration staged for restart", phaseMigrating, false)
	a.discardRequestedMigration()
	if got := a.lifecyclePhase(); got != phaseReady {
		t.Fatalf("after discardRequestedMigration: lifecyclePhase() = %s, want %s", got, phaseReady)
	}
	assertPhase("ready after discarding migration", phaseReady, true)

	// Quitting flags and context cancellation take highest precedence.
	a.quitPending = true
	assertPhase("quitPending", phaseQuitting, false)
	a.quitPending = false
	a.quitReady = true
	assertPhase("quitReady", phaseQuitting, false)
	a.quitReady = false
	a.closeConnections()
	if got := a.lifecyclePhase(); got != phaseQuitting {
		t.Fatalf("after closeConnections: lifecyclePhase() = %s, want %s", got, phaseQuitting)
	}
	if a.updatesAllowed() {
		t.Fatal("updatesAllowed() remained true after closeConnections")
	}
}

func TestAppLifecycleSyncsCorePhase(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &app{
		ctx:           ctx,
		cancel:        cancel,
		updateReadyCh: make(chan struct{}),
	}
	core := a.initCoreApp(t.TempDir())
	t.Cleanup(func() {
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
		}
		_ = core.Close()
	})

	a.syncLifecycle()
	if got := core.Phase(); got != coreapp.PhaseBooting || core.BusinessReady() {
		t.Fatalf("booting: core.Phase()=%s ready=%v", got, core.BusinessReady())
	}

	a.security.status = "locked"
	a.security.requirePassword = true
	a.syncLifecycle()
	if got := core.Phase(); got != coreapp.PhaseLocked || core.BusinessReady() || a.updatesAllowed() {
		t.Fatalf("locked: core.Phase()=%s ready=%v updates=%v", got, core.BusinessReady(), a.updatesAllowed())
	}

	a.security.status = "ready"
	a.security.ready = true
	a.security.initialized = true
	a.syncLifecycle()
	if got := core.Phase(); got != coreapp.PhaseReady || !core.BusinessReady() || !a.updatesAllowed() {
		t.Fatalf("ready: core.Phase()=%s ready=%v updates=%v", got, core.BusinessReady(), a.updatesAllowed())
	}

	a.migrationStage = "/tmp/staged"
	a.syncLifecycle()
	if got := core.Phase(); got != coreapp.PhaseMigrating || core.BusinessReady() {
		t.Fatalf("migrating: core.Phase()=%s ready=%v", got, core.BusinessReady())
	}
	a.discardRequestedMigration()
	if got := core.Phase(); got != coreapp.PhaseReady || !core.BusinessReady() {
		t.Fatalf("discard migration: core.Phase()=%s ready=%v", got, core.BusinessReady())
	}

	a.quitPending = true
	a.syncLifecycle()
	if got := core.Phase(); got != coreapp.PhaseQuitting || core.BusinessReady() {
		t.Fatalf("quitting: core.Phase()=%s ready=%v", got, core.BusinessReady())
	}
	a.quitPending = false
	a.syncLifecycle()
	if err := core.Transfer().PrepareQuit(ctx); err != nil {
		t.Fatalf("Transfer().PrepareQuit: %v", err)
	}
	a.syncLifecycle()
	if got := core.Phase(); got != coreapp.PhaseQuitting || core.BusinessReady() {
		t.Fatalf("transfer quitting: core.Phase()=%s ready=%v", got, core.BusinessReady())
	}
}

func TestSetHostWithEmptyIDPreservesLazyHostIndex(t *testing.T) {
	a := &app{}
	group, err := a.catalogSvc().UpsertGroup(svccatalog.ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatal(err)
	}
	existing := endpointFromHost(host{
		name: "Existing", address: "10.0.0.1", port: 22, user: "ops",
		session: sessionConfig{ID: "existing-host", Auth: "agent"},
	})
	if _, err := a.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: existing.ID, Endpoint: existing}, group.ID); err != nil {
		t.Fatal(err)
	}
	unbound := endpointFromHost(host{
		name: "Unbound", address: "10.0.0.2", port: 22, user: "ops",
		session: sessionConfig{Auth: "agent"},
	})
	if _, err := a.catalogSvc().UpsertHost(svccatalog.HostRecord{Endpoint: unbound}, group.ID); err != nil {
		t.Fatal(err)
	}
	a.syncCatalogView()
	if !a.hasHost("existing-host") {
		t.Fatal("existing host disappeared from hostIndex after upserting host with empty ID")
	}
	if got, ok := a.hostByID("existing-host"); !ok || got.name != "Existing" {
		t.Fatalf("hostByID(existing-host) = (%+v, %v), want Existing", got, ok)
	}
}

func TestCentralModalGuardCoversEveryModalFlag(t *testing.T) {
	a := &app{}
	if a.anyModalOpen() || a.windowDialogOpen() || a.openModalName() != "" {
		t.Fatalf("clean app reported open modal: %q", a.openModalName())
	}

	// Partial gateway state must not falsely report an open modal.
	a.gatewayUI.open = true
	if a.anyModalOpen() {
		t.Fatal("gatewayUI.open without draft falsely triggered anyModalOpen")
	}
	a.gatewayUI.open, a.gatewayUI.draft = false, &gatewayDraft{}
	if a.anyModalOpen() {
		t.Fatal("gatewayUI.draft without open falsely triggered anyModalOpen")
	}
	a.gatewayUI.draft = nil

	cases := []struct {
		name  string
		open  func(*app)
		close func(*app)
	}{
		{"host-dialog", func(a *app) { a.page().addHostOpen = true }, func(a *app) { a.page().addHostOpen = false }},
		{"group-dialog", func(a *app) { a.page().groupDialogOpen = true }, func(a *app) { a.page().groupDialogOpen = false }},
		{"file-dialog", func(a *app) { a.files.dialog = &fileActionDialog{} }, func(a *app) { a.files.dialog = nil }},
		{"file-conflict", func(a *app) { a.files.conflict = &fileConflict{} }, func(a *app) { a.files.conflict = nil }},
		{"credential-dialog", func(a *app) { a.credentials.draft = &credentialDraft{} }, func(a *app) { a.credentials.draft = nil }},
		{"ssh-prompt", func(a *app) {
			a.promptQueue = svcconn.NewPromptQueue(nil)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = a.promptQueue.PromptAuth(ctx, svcconn.AuthPromptRequest{Address: "127.0.0.1:22"})
			}()
			deadline := time.Now().Add(time.Second)
			for !a.hasSSHPrompt() && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			a.cancel = func() {
				cancel()
				<-done
			}
		}, func(a *app) {
			if a.cancel != nil {
				a.cancel()
				a.cancel = nil
			}
			a.promptQueue = nil
		}},
		{"close-tab", func(a *app) { a.closeRequest = &workspaceTab{} }, func(a *app) { a.closeRequest = nil }},
		{"close-file-tab", func(a *app) { a.closeFileRequest = &fileSession{} }, func(a *app) { a.closeFileRequest = nil }},
		{"close-pane", func(a *app) { a.closePaneRequest = &paneCloseRequest{} }, func(a *app) { a.closePaneRequest = nil }},
		{"security-dialog", func(a *app) { a.security.dialog = &protectionDraft{} }, func(a *app) { a.security.dialog = nil }},
		{"migration-dialog", func(a *app) { a.migrationDraft = &migrationDraft{} }, func(a *app) { a.migrationDraft = nil }},
		{"gateway-dialog", func(a *app) { a.gatewayUI.open, a.gatewayUI.draft = true, &gatewayDraft{} }, func(a *app) { a.gatewayUI.open, a.gatewayUI.draft = false, nil }},
		{"forward-dialog", func(a *app) { a.forwardUI.dialog = &forwardDialog{} }, func(a *app) { a.forwardUI.dialog = nil }},
		{"mcp-policy", func(a *app) { a.mcp.policyModalOpen = true }, func(a *app) { a.mcp.policyModalOpen = false }},
		{"mcp-policy-delete", func(a *app) { a.mcp.policyDelete.Open = true }, func(a *app) { a.mcp.policyDelete.Open = false }},
		{"mcp-key", func(a *app) { a.mcp.keyModal.Open = true }, func(a *app) { a.mcp.keyModal.Open = false }},
		{"mcp-key-confirm", func(a *app) { a.mcp.keyConfirm.Open = true }, func(a *app) { a.mcp.keyConfirm.Open = false }},
		{"mcp-listen", func(a *app) { a.mcp.listenModalOpen = true }, func(a *app) { a.mcp.listenModalOpen = false }},
		{"mcp-retention", func(a *app) { a.mcp.retentionOpen = true }, func(a *app) { a.mcp.retentionOpen = false }},
		{"mcp-client-config", func(a *app) { a.mcp.configModalOpen = true }, func(a *app) { a.mcp.configModalOpen = false }},
		{"mcp-approval", func(a *app) { a.mcp.pendingApprovals = []mcpctrl.PendingApproval{{ID: "approval-1"}} }, func(a *app) { a.mcp.pendingApprovals = nil }},
	}

	if len(cases) != len(appModalGuards) {
		t.Fatalf("modal guard test covers %d guards, appModalGuards has %d", len(cases), len(appModalGuards))
	}

	seen := map[string]bool{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if seen[tc.name] {
				t.Fatalf("duplicate modal case %q", tc.name)
			}
			seen[tc.name] = true
			tc.open(a)
			defer tc.close(a)
			if !a.anyModalOpen() || !a.windowDialogOpen() {
				t.Fatalf("modal %q not detected by anyModalOpen/windowDialogOpen", tc.name)
			}
			if got := a.openModalName(); got != tc.name {
				t.Fatalf("openModalName() = %q, want %q", got, tc.name)
			}
		})
		if a.anyModalOpen() || a.windowDialogOpen() {
			t.Fatalf("modal %q leaked open state after close", tc.name)
		}
	}
}
