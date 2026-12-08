package mcpview

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
)

func bootAppAndMCPController(t *testing.T) (*coreapp.App, *mcpctrl.Controller) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	core := coreapp.New(coreapp.Capabilities{
		DataDir:          dir,
		EnableMCP:        true,
		AppVersion:       "test",
		SupportedLocales: []string{"zh-Hans", "en"},
	}, coreapp.DesktopProfile())
	if err := core.Boot(ctx); err != nil {
		_ = core.Close()
		t.Fatalf("core.Boot: %v", err)
	}
	if !core.BusinessReady() {
		if err := core.Catalog().InitVault(ctx, nil, nil); err != nil {
			_ = core.Close()
			t.Fatalf("InitVault: %v", err)
		}
		core.SetPhase(coreapp.PhaseReady)
	}
	ctrl, err := mcpctrl.New(core, mcpctrl.Options{
		InteractiveApproverAttached: true,
	})
	if err != nil {
		_ = core.Close()
		t.Fatalf("mcpctrl.New: %v", err)
	}
	t.Cleanup(func() {
		_ = ctrl.Close()
		_ = core.Close()
	})
	return core, ctrl
}

type stubDialogs struct {
	mu       sync.Mutex
	nextDir  string
	nextErr  error
	pending  []func()
	asyncRun bool
}

func (d *stubDialogs) OpenFile(host.OpenFileOptions) (string, error)    { return "", nil }
func (d *stubDialogs) OpenFiles(host.OpenFileOptions) ([]string, error) { return nil, nil }
func (d *stubDialogs) OpenDirectory(host.OpenFileOptions) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.nextDir, d.nextErr
}
func (d *stubDialogs) SaveFile(host.SaveFileOptions) (string, error)                            { return "", nil }
func (d *stubDialogs) OpenFileAsync(context.Context, host.OpenFileOptions, func(string, error)) {}
func (d *stubDialogs) OpenFilesAsync(context.Context, host.OpenFileOptions, func([]string, error)) {
}
func (d *stubDialogs) SaveFileAsync(context.Context, host.SaveFileOptions, func(string, error)) {}
func (d *stubDialogs) OpenDirectoryAsync(_ context.Context, _ host.OpenFileOptions, done func(string, error)) {
	d.mu.Lock()
	dir, err, immediate := d.nextDir, d.nextErr, !d.asyncRun
	if !immediate {
		d.pending = append(d.pending, func() { done(dir, err) })
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	done(dir, err)
}

func (d *stubDialogs) flushPending() {
	d.mu.Lock()
	items := slices.Clone(d.pending)
	d.pending = nil
	d.mu.Unlock()
	for _, fn := range items {
		fn()
	}
}

func TestActiveModalCoversAllMCPGuards(t *testing.T) {
	v := New(Deps{})
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("clean view ActiveModal() = %q, want empty", got)
	}

	// Opening the inline audit detail drawer must not report a blocking modal.
	v.state.auditDrawerOpen = true
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("auditDrawerOpen reported blocking ActiveModal() = %q, want empty", got)
	}
	v.state.auditDrawerOpen = false

	cases := []struct {
		name  string
		open  func(*View)
		close func(*View)
	}{
		{"mcp-policy", func(v *View) { v.state.policyModalOpen = true }, func(v *View) { v.state.policyModalOpen = false }},
		{"mcp-policy-delete", func(v *View) { v.state.policyDelete.Open = true }, func(v *View) { v.state.policyDelete.Open = false }},
		{"mcp-key", func(v *View) { v.state.keyModal.Open = true }, func(v *View) { v.state.keyModal.Open = false }},
		{"mcp-key-confirm", func(v *View) { v.state.keyConfirm.Open = true }, func(v *View) { v.state.keyConfirm.Open = false }},
		{"mcp-listen", func(v *View) { v.state.listenModalOpen = true }, func(v *View) { v.state.listenModalOpen = false }},
		{"mcp-retention", func(v *View) { v.state.retentionOpen = true }, func(v *View) { v.state.retentionOpen = false }},
		{"mcp-client-config", func(v *View) { v.state.configModalOpen = true }, func(v *View) { v.state.configModalOpen = false }},
		{"mcp-approval", func(v *View) { v.state.pendingApprovals = []mcpctrl.PendingApproval{{ID: "a-1"}} }, func(v *View) { v.state.pendingApprovals = nil }},
	}

	var reg host.ModalRegistry
	reg.Register(v)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.open(v)
			defer tc.close(v)
			if got := reg.ActiveModal(); got != tc.name {
				t.Fatalf("ModalRegistry.ActiveModal() = %q, want %q", got, tc.name)
			}
			if !reg.AnyOpen() {
				t.Fatalf("ModalRegistry.AnyOpen() = false for %q", tc.name)
			}
		})
		if reg.AnyOpen() {
			t.Fatalf("modal %q leaked open state after close", tc.name)
		}
	}
}

func TestHandleShortcutSwitchesTabsAndOpensContextualModals(t *testing.T) {
	v := New(Deps{})
	if !v.HandleShortcut("tab.select.1") || v.ActiveTab() != TabKeys {
		t.Fatalf("tab.select.1 failed: tab=%v", v.ActiveTab())
	}
	if !v.HandleShortcut("tab.select.2") || v.ActiveTab() != TabPolicies {
		t.Fatalf("tab.select.2 failed: tab=%v", v.ActiveTab())
	}
	if !v.HandleShortcut("session.new") || v.ActiveModal() != "mcp-policy" {
		t.Fatalf("session.new on Policies tab opened modal %q, want mcp-policy", v.ActiveModal())
	}
	v.state.policyModalOpen = false

	if !v.HandleShortcut("tab.select.3") || v.ActiveTab() != TabAudit {
		t.Fatalf("tab.select.3 failed: tab=%v", v.ActiveTab())
	}
	if !v.HandleShortcut("session.new") || v.ActiveModal() != "mcp-key" {
		t.Fatalf("session.new on Audit tab opened modal %q, want mcp-key", v.ActiveModal())
	}
	v.state.keyModal.Open = false

	if !v.HandleShortcut("tab.select.4") || v.ActiveTab() != TabSessions {
		t.Fatalf("tab.select.4 failed: tab=%v", v.ActiveTab())
	}
	if v.HandleShortcut("unknown.action") {
		t.Fatal("unknown shortcut unexpectedly returned true")
	}
}

func TestMCPApprovalModalFlow(t *testing.T) {
	ctx := t.Context()
	core, ctrl := bootAppAndMCPController(t)
	shell := &stubShellActions{section: host.SectionSSH}
	var shownWindow atomic.Int32
	v := New(Deps{
		App:            core,
		MCP:            ctrl,
		Host:           shell,
		ShowMainWindow: func() { shownWindow.Add(1) },
	})

	req := mcpctrl.CommandApprovalRequest{
		OperationID: "op-approve",
		KeyID:       "k1",
		KeyName:     "Claude",
		Connection:  mcpctrl.Connection{ID: "c1", Name: "prod-1", Protocol: "ssh", Host: "10.0.0.9", Port: 22, User: "ops"},
		Command:     "systemctl restart nginx",
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- ctrl.Approvals().Request(ctx, req)
	}()

	deadline := time.Now().Add(time.Second)
	for ctrl.Approvals().Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	v.syncPendingApprovals()
	if !v.HasPendingApproval() || v.ActiveModal() != "mcp-approval" {
		t.Fatalf("expected pending MCP approval modal, got active=%q", v.ActiveModal())
	}
	if shownWindow.Load() != 1 {
		t.Fatalf("ShowMainWindow called %d times, want 1", shownWindow.Load())
	}

	// RenderModals renders the global approval dialog even while on SectionSSH.
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderModals(c)
	}, 640, 480)
	tt.Frame()
	if _, ok := tt.Find("ops@10.0.0.9:22"); !ok {
		t.Fatal("approval dialog did not display target endpoint")
	}

	v.approveApproval(v.state.pendingApprovals[0].ID)
	if err := <-errCh; err != nil {
		t.Fatalf("approved request returned error: %v", err)
	}
	if v.HasPendingApproval() {
		t.Fatal("approval modal remained open after approve")
	}

	// Verify deny flow as well.
	req.OperationID = "op-deny"
	go func() {
		errCh <- ctrl.Approvals().Request(ctx, req)
	}()
	deadline = time.Now().Add(time.Second)
	for ctrl.Approvals().Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	v.syncPendingApprovals()
	v.denyApproval(v.state.pendingApprovals[0].ID)
	if err := <-errCh; !errors.Is(err, mcpctrl.ErrApprovalDenied) {
		t.Fatalf("denied request returned %v, want ErrApprovalDenied", err)
	}
	if v.HasPendingApproval() {
		t.Fatal("approval modal remained open after deny")
	}
}

func TestSyncActivitySnapshotProjectsLinesAndResultsIncrementally(t *testing.T) {
	activity := mcpctrl.NewActivityStore(mcpctrl.ActivityLimits{
		MinOutputInterval: 40 * time.Millisecond,
	}, nil)
	defer activity.Close()

	now := time.Now()
	conn := mcpctrl.Connection{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityStarted, OperationID: "op1", KeyID: "k1", KeyName: "agent", Connection: conn, Tool: "ssh_exec", Command: "echo hi", At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("hel"), At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("lo\n"), At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: true, Data: []byte("err\n"), At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityFinished, OperationID: "op1", KeyID: "k1", Connection: conn, Status: "completed", At: now})

	snap := activity.ActivitySnapshot()
	v := New(Deps{})
	v.syncActivitySnapshot(snap, activity)
	view := v.agents[snap.Sessions[0].ID]
	if view == nil || len(view.blocks) != 1 {
		t.Fatalf("agent views not synced: %+v", v.agents)
	}
	block := view.blocks[0]
	if len(block.lines) != 2 || len(block.lines[0]) == 0 || block.lines[0][0].Text != "hello" || len(block.lines[1]) == 0 || block.lines[1][0].Text != "err" {
		t.Fatalf("synced block lines mismatch: %+v", block.lines)
	}
	if len(block.results) != 1 || block.results[0].status != "completed" {
		t.Fatalf("synced block results mismatch: %+v", block.results)
	}

	summaries := v.AgentSessions()
	if len(summaries) != 1 || summaries[0].Name != "web-1" || summaries[0].EndpointHost != "root@10.0.0.1" {
		t.Fatalf("AgentSessions() = %+v", summaries)
	}
}

func TestKeyModalDirectoryPickerHonorsDraftIDAndDedup(t *testing.T) {
	dialogs := &stubDialogs{nextDir: "/tmp/uploads", asyncRun: true}
	v := New(Deps{Dialogs: dialogs})
	v.OpenNewKeyModal()

	// Pick an upload dir while draft 1 is open, then replace with draft 2 before completion.
	v.pickDirectory(true)
	v.OpenNewKeyModal()
	dialogs.flushPending()
	if len(v.state.keyModal.UploadDirs) != 0 {
		t.Fatalf("stale draft callback mutated UploadDirs: %v", v.state.keyModal.UploadDirs)
	}

	// Pick twice with same path on active draft: must deduplicate.
	dialogs.asyncRun = false
	v.pickDirectory(true)
	v.pickDirectory(true)
	if !slices.Equal(v.state.keyModal.UploadDirs, []string{"/tmp/uploads"}) {
		t.Fatalf("UploadDirs = %v, want [/tmp/uploads]", v.state.keyModal.UploadDirs)
	}

	// Switching to OneTimeView ignores directory picker calls.
	dialogs.nextDir = "/tmp/downloads"
	v.state.keyModal.OneTimeView = true
	v.pickDirectory(false)
	if len(v.state.keyModal.DownloadDirs) != 0 {
		t.Fatalf("OneTimeView accepted DownloadDirs: %v", v.state.keyModal.DownloadDirs)
	}
}

func TestAuditKeyNameAndCommandRuleValidation(t *testing.T) {
	if got, want := AuditKeyName(store.LocalUserKeyName), locales.T("messageBurrowLocalUser"); got != want {
		t.Fatalf("AuditKeyName(LocalUserKeyName) = %q, want %q", got, want)
	}
	if got := AuditKeyName("legacy-user"); got != "legacy-user" {
		t.Fatalf("AuditKeyName(legacy-user) = %q, want legacy-user", got)
	}
	if errText := commandRuleError(mcpCommandRule{Mode: "regex", Pattern: "[unclosed"}); errText == "" {
		t.Fatal("invalid regex rule did not return error")
	}
	if errText := commandRuleError(mcpCommandRule{Mode: "regex", Pattern: "^rm\\s+-rf"}); errText != "" {
		t.Fatalf("valid regex rule returned error %q", errText)
	}
	if errText := commandRuleError(mcpCommandRule{Mode: "command", Pattern: "rm -rf /"}); errText != "" {
		t.Fatalf("valid command rule returned error %q", errText)
	}
}

func TestLoadInitialRenderTabsAndModalsSmoke(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	shell := &stubShellActions{section: host.SectionMCP}
	var copied string
	v := New(Deps{
		App:          core,
		MCP:          ctrl,
		Host:         shell,
		CopyText:     func(s string) { copied = s },
		FormatLocale: func() string { return "en-US" },
	})
	if err := v.LoadInitial(t.Context()); err != nil {
		t.Fatalf("LoadInitial: %v", err)
	}

	for _, tab := range []Tab{TabKeys, TabPolicies, TabAudit, TabSessions} {
		v.SetTab(tab)
		tt := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			v.Render(c)
			v.RenderModals(c)
		}, 1100, 720)
		tt.Frame()
	}

	// Exercise key modal, policy modal, listen modal, retention modal, client config modal rendering.
	v.OpenNewKeyModal()
	v.OpenNewPolicyModal()
	v.state.listenModalOpen = true
	v.state.hostDraft, v.state.portDraft = "127.0.0.1", "7801"
	v.state.retentionOpen = true
	v.state.configModalOpen = true
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderModals(c)
	}, 1100, 720)
	tt.Frame()

	v.copyText("hello")
	if copied != "hello" {
		t.Fatalf("CopyText callback got %q, want hello", copied)
	}
	v.ClearTransientState()
	v.Wait()
}

func TestSaveKeyAndPolicyAsyncWorkflowUnderRace(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	var mu sync.Mutex
	shell := &stubShellActions{section: host.SectionMCP}
	var dirty atomic.Int32
	v := New(Deps{
		App:          core,
		MCP:          ctrl,
		Host:         &lockedShellActions{mu: &mu, inner: shell},
		FormatLocale: func() string { return "en-US" },
		OnDirty: func() {
			dirty.Add(1)
		},
	})
	if err := v.LoadInitial(t.Context()); err != nil {
		t.Fatalf("LoadInitial: %v", err)
	}

	// Create an access key via the modal draft and verify OneTimeView + persisted refresh.
	mu.Lock()
	v.OpenNewKeyModal()
	v.state.keyModal.Name = "ci-runner"
	v.saveKey()
	mu.Unlock()
	v.Wait()

	mu.Lock()
	if !v.state.keyModal.OneTimeView || v.state.keyModal.GeneratedKey == "" {
		mu.Unlock()
		t.Fatalf("expected OneTimeView with generated secret, got oneTime=%v secretLen=%d err=%q",
			v.state.keyModal.OneTimeView, len(v.state.keyModal.GeneratedKey), v.state.keyModal.NameError.String())
	}
	if len(v.state.keys) != 1 || v.state.keys[0].Name != "ci-runner" {
		keys := slices.Clone(v.state.keys)
		mu.Unlock()
		t.Fatalf("expected 1 refreshed key named ci-runner, got %+v", keys)
	}
	v.state.keyModal.Open = false

	// Create a command interception policy and verify persistence + refresh.
	v.OpenNewPolicyModal()
	v.state.policyDraft.Name = "block-rm"
	v.state.policyDraft.CategorySeg = 0
	v.state.policyDraft.CmdRules = []mcpCommandRule{{Mode: "command", Pattern: "rm -rf /"}}
	v.savePolicy()
	mu.Unlock()
	v.Wait()

	mu.Lock()
	if len(v.state.policies) != 1 || v.state.policies[0].Name != "block-rm" {
		pols := slices.Clone(v.state.policies)
		mu.Unlock()
		t.Fatalf("expected 1 refreshed policy named block-rm, got %+v", pols)
	}
	v.SyncFromController()
	mu.Unlock()
	v.Wait()

	if dirty.Load() == 0 {
		t.Fatal("expected OnDirty to fire during async MCP operations")
	}
}

type lockedShellActions struct {
	mu    *sync.Mutex
	inner *stubShellActions
}

func (l *lockedShellActions) Invalidate() { l.inner.Invalidate() }
func (l *lockedShellActions) RunOnUI(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inner.RunOnUI(fn)
}
func (l *lockedShellActions) ShowToast(t host.Toast)       { l.inner.ShowToast(t) }
func (l *lockedShellActions) OpenHostSession(id string)    { l.inner.OpenHostSession(id) }
func (l *lockedShellActions) OpenFileSession(id string)    { l.inner.OpenFileSession(id) }
func (l *lockedShellActions) RevealAgentSession(id string) { l.inner.RevealAgentSession(id) }
func (l *lockedShellActions) SwitchSection(s host.Section) { l.inner.SwitchSection(s) }
func (l *lockedShellActions) CurrentSection() host.Section { return l.inner.CurrentSection() }
func (l *lockedShellActions) RequestQuit()                 { l.inner.RequestQuit() }
func (l *lockedShellActions) AnyModalOpen() bool           { return l.inner.AnyModalOpen() }

func TestStrictPackageImports(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Clean(name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("Unquote(%s): %v", spec.Path.Value, err)
			}
			if imp == "github.com/egoist/mygo" ||
				imp == "github.com/zeroy1024/Burrow/internal/desktop" ||
				strings.HasPrefix(imp, "github.com/zeroy1024/Burrow/internal/desktop/shell") ||
				strings.HasPrefix(imp, "github.com/zeroy1024/Burrow/internal/desktop/views/") {
				t.Errorf("%s imports forbidden package %q", name, imp)
			}
		}
	}
}
