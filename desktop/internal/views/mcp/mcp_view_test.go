package mcpview

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"net"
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
	coreapp "github.com/zeroy1024/Burrow/core/app"
	mcpctrl "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	mcphttp "github.com/zeroy1024/Burrow/core/mcp"
	"github.com/zeroy1024/Burrow/core/testkit"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func bootAppAndMCPController(t testing.TB) (*coreapp.App, *mcpctrl.Controller) {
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
		t.Fatalf("core is not ready after Boot: %s", core.Phase())
	}
	ctrl, err := mcpctrl.New(core, mcphttp.NewServer, mcpctrl.Options{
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
		{"mcp-policy-probe", func(v *View) { v.openProbe() }, func(v *View) { v.state.probe = nil }},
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
		Connection:  mcpctrl.ConnectionInfo{ID: "c1", Name: "prod-1", Protocol: "ssh", Host: "10.0.0.9", Port: 22, User: "ops"},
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

	click := func(label string) {
		t.Helper()
		tt.Advance(500 * time.Millisecond)
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing approval button %q", label)
		}
		tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Frame()
		if ctrl.Approvals().Len() != 0 {
			t.Fatalf("clicking %q did not resolve request", label)
		}
	}
	click(locales.T("mcpApproveOnce"))
	if err := <-errCh; err != nil {
		t.Fatalf("approved request returned error: %v", err)
	}
	if v.HasPendingApproval() {
		t.Fatal("approval modal remained open after approve")
	}

	req.OperationID = "op-deny"
	req.Command = ""
	req.ApprovalDetails = mcpctrl.ApprovalDetails{Tool: "files_write", Side: "remote", Path: "/srv/a", Action: "write", Text: "new text", Policies: "docs · v1"}
	go func() {
		errCh <- ctrl.Approvals().Request(ctx, req)
	}()
	deadline = time.Now().Add(time.Second)
	for ctrl.Approvals().Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	v.syncPendingApprovals()
	tt.Frame()
	if _, ok := tt.Find(fmt.Sprintf(locales.T("mcpWritePreview"), len(req.Text))); !ok {
		t.Fatal("file approval dialog did not display the write preview")
	}
	click(locales.T("mcpPolicyDeny"))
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
	conn := mcpctrl.ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityStarted, OperationID: "op1", KeyID: "k1", KeyName: "agent", Connection: conn, Tool: "ssh_exec", Command: "echo hi", At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("hel"), At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("lo\n"), At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: true, Data: []byte("err\n"), At: now})
	activity.Push(mcpctrl.Activity{Phase: mcpctrl.ActivityFinished, OperationID: "op1", KeyID: "k1", Connection: conn, Status: "completed", At: now})

	snap := activity.ActivitySnapshot()
	v := New(Deps{})
	v.syncActivitySnapshot(snap)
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

func TestFirstAgentSessionReadsOnlyWhenVisible(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	shell := &stubShellActions{section: host.SectionMCP}
	v := New(Deps{App: core, MCP: ctrl, Host: shell})
	v.SetTab(TabSessions)
	activity := ctrl.Activity()
	event := mcpctrl.Activity{
		Phase: mcpctrl.ActivityStarted, OperationID: "op1", KeyID: "k1", Tool: "ssh_exec",
		Connection: mcpctrl.ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh"}, At: time.Now(),
	}
	activity.Record(event)
	v.SyncFromController()
	if sessions, _, unread := v.ActiveAgentCounts(); sessions != 1 || unread != 1 {
		t.Fatalf("first session projection: got %d sessions and %d unread", sessions, unread)
	}

	tester := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1100, 720)
	tester.Frame()
	if sessions := activity.ActivitySnapshot().Sessions; sessions[0].Unread {
		t.Fatal("the first visible session remained unread")
	}

	tester.SetWindowHidden(true)
	event.Phase, event.Data = mcpctrl.ActivityOutput, []byte("hidden output\n")
	activity.Record(event)
	v.SyncFromController()
	tester.Frame()
	if sessions := activity.ActivitySnapshot().Sessions; !sessions[0].Unread {
		t.Fatal("hidden window acknowledged the new output")
	}
	tester.SetWindowHidden(false)
	tester.Frame()
	if sessions := activity.ActivitySnapshot().Sessions; sessions[0].Unread {
		t.Fatal("reopened session did not acknowledge the visible output")
	}
}

func TestActivitySnapshotAcknowledgesOnlyProjectedRevision(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	v := New(Deps{App: core, MCP: ctrl})
	activity := ctrl.Activity()
	event := mcpctrl.Activity{
		Phase: mcpctrl.ActivityStarted, OperationID: "op1", KeyID: "k1", Tool: "ssh_exec",
		Connection: mcpctrl.ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh"}, At: time.Now(),
	}
	activity.Record(event)
	first := activity.ActivitySnapshot()
	event.Phase, event.Data = mcpctrl.ActivityOutput, []byte("second revision\n")
	activity.Record(event)
	v.syncActivitySnapshot(first)
	if v.activityRev != first.Rev || v.activityRev == activity.Rev() {
		t.Fatalf("applied revision = %d, first = %d, latest = %d", v.activityRev, first.Rev, activity.Rev())
	}
	v.SyncFromController()
	block := v.agents[first.Sessions[0].ID].blocks[0]
	if v.activityRev != activity.Rev() || len(block.lines) != 1 || block.lines[0][0].Text != "second revision" {
		t.Fatalf("later output did not load: revision=%d lines=%v", v.activityRev, block.lines)
	}
}

type countingMCPController struct {
	mcpadmin.Controller
	countsCalls   int
	snapshotCalls int
}

func (c *countingMCPController) ActivityCounts() mcpadmin.ActivityCounts {
	c.countsCalls++
	return c.Controller.ActivityCounts()
}

func (c *countingMCPController) ActivitySnapshot() mcpadmin.ActivitySnapshot {
	c.snapshotCalls++
	return c.Controller.ActivitySnapshot()
}

func TestHiddenMCPViewUsesLightweightActivityCounts(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	spy := &countingMCPController{Controller: ctrl}
	shell := &stubShellActions{section: host.SectionSSH}
	v := New(Deps{
		App:          core,
		MCP:          spy,
		Host:         shell,
		FormatLocale: func() string { return "en-US" },
	})
	v.SetTab(TabAudit)

	activity := ctrl.Activity()
	conn := mcpctrl.ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	now := time.Now()
	activity.Record(mcpctrl.Activity{Phase: mcpctrl.ActivityStarted, OperationID: "op1", KeyID: "k1", KeyName: "agent", Connection: conn, Tool: "ssh_exec", Command: "tail -f app.log", At: now})
	activity.Record(mcpctrl.Activity{Phase: mcpctrl.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Data: []byte(strings.Repeat("\x1b[32mline\x1b[0m\n", 100)), At: now})

	// While hidden on SSH with the popover closed, sync/tick/badge/popover button
	// must read ActivityCounts() without calling ActivitySnapshot() or projecting lines.
	tester := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Tick(c)
		v.RenderAgentPopover(c)
	}, 900, 600)
	v.SyncFromController()
	tester.Frame()
	sessions, running, unread := v.ActiveAgentCounts()
	if sessions != 1 || running != 1 || unread != 1 {
		t.Fatalf("ActiveAgentCounts() = (%d, %d, %d), want (1, 1, 1)", sessions, running, unread)
	}
	if spy.snapshotCalls != 0 {
		t.Fatalf("ActivitySnapshot called %d times while hidden on SSH, want 0", spy.snapshotCalls)
	}
	if spy.countsCalls == 0 {
		t.Fatal("expected ActivityCounts to be used while hidden")
	}
	if len(v.agents) != 0 {
		t.Fatalf("expected v.agents to remain empty while hidden, got %d", len(v.agents))
	}

	// Switching to MCP -> Audit tab still renders the Sessions tab badge via
	// ActivityCounts() without calling ActivitySnapshot().
	shell.section = host.SectionMCP
	v.SetTab(TabAudit)
	v.SyncFromController()
	v.Tick(nil)
	v.Wait()
	auditTester := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1100, 720)
	auditTester.Frame()
	if spy.snapshotCalls != 0 {
		t.Fatalf("ActivitySnapshot called %d times on MCP Audit tab, want 0", spy.snapshotCalls)
	}
	if len(v.agents) != 0 {
		t.Fatalf("expected v.agents to remain empty on Audit tab, got %d", len(v.agents))
	}

	// Switching to MCP -> Sessions tab immediately projects the live session.
	v.SetTab(TabSessions)
	auditTester.Frame()
	if spy.snapshotCalls == 0 {
		t.Fatal("expected ActivitySnapshot to be called once TabSessions is visible")
	}
	if len(v.agents) != 1 {
		t.Fatalf("expected 1 projected agent session, got %d", len(v.agents))
	}
}

func TestEditingMCPSettingsPreservesEnabledWhileStopped(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	freePort := func() int {
		t.Helper()
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		return port
	}
	ctx := t.Context()
	cfg, _, _, _ := ctrl.Service().Status()
	cfg.Enabled, cfg.Port = true, freePort()
	if err := ctrl.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	v := New(Deps{App: core, MCP: ctrl, Host: &stubShellActions{section: host.SectionMCP}})
	port := freePort()
	for _, test := range []struct {
		name   string
		update func(*mcpctrl.Config)
		check  func(mcpctrl.Config) bool
	}{
		{"retention", func(c *mcpctrl.Config) { c.RetentionDays = 90 }, func(c mcpctrl.Config) bool { return c.RetentionDays == 90 && c.Port == cfg.Port }},
		{"listener", func(c *mcpctrl.Config) { c.Port = port }, func(c mcpctrl.Config) bool { return c.Port == port && c.RetentionDays == 90 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ctrl.Stop(ctx); err != nil {
				t.Fatal(err)
			}
			v.SyncFromController()
			if v.state.running {
				t.Fatal("MCP service is still running before the edit")
			}
			v.configureBackend(test.update)
			v.Wait()
			got, running, _, err := ctrl.Service().Status()
			if err != nil || !got.Enabled || !running || !test.check(got) {
				t.Fatalf("edited config = %+v, running=%t, err=%v", got, running, err)
			}
		})
	}

	// Failed Configure while the retention modal is open must revert UI toggle/chip
	// state back to the persisted controller config.
	v.SyncFromController()
	v.state.retentionOpen = true
	v.state.autoPrune = true
	v.state.retentionDays = "7"
	v.configureBackend(func(c *mcpctrl.Config) {
		c.AutoPrune = true
		c.RetentionDays = 0 // invalid; forces Configure to fail
	})
	v.Wait()
	if v.state.autoPrune {
		t.Fatal("v.state.autoPrune remained true after failed Configure")
	}
	if v.state.retentionDays != "90" {
		t.Fatalf("v.state.retentionDays = %q after failed Configure, want %q", v.state.retentionDays, "90")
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
	if got, want := AuditKeyName(testkit.LocalUserKeyName), locales.T("messageBurrowLocalUser"); got != want {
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

func TestRenderTabsAndModalsAfterFirstRefresh(t *testing.T) {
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
	v.Tick(nil)
	v.Wait()

	for _, tab := range []Tab{TabKeys, TabPolicies, TabAudit, TabSessions, TabApprovals} {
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
	v.Tick(nil)
	v.Wait()

	// Create an access key via the modal draft and verify OneTimeView + persisted refresh.
	mu.Lock()
	v.OpenNewKeyModal()
	v.state.keyModal.Name = "ci-runner"
	v.saveKey()
	mu.Unlock()
	v.Wait()

	mu.Lock()
	v.Tick(nil)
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

	v.OpenNewPolicyModal()
	if v.state.policyDraft.Effect != "deny" {
		mu.Unlock()
		t.Fatal("new policy should default to deny")
	}
	v.state.policyDraft.Name = "review-rm"
	v.state.policyDraft.Effect = "ask"
	v.state.policyDraft.CategorySeg = 0
	v.state.policyDraft.CmdRules = []mcpCommandRule{{Mode: "command", Pattern: "rm -rf /"}}
	v.savePolicy()
	mu.Unlock()
	v.Wait()

	mu.Lock()
	v.Tick(nil)
	mu.Unlock()
	v.Wait()
	mu.Lock()
	if len(v.state.policies) != 1 || v.state.policies[0].Name != "review-rm" {
		pols := slices.Clone(v.state.policies)
		mu.Unlock()
		t.Fatalf("expected 1 refreshed policy named review-rm, got %+v", pols)
	}
	v.loadPolicyIntoDraft(&v.state.policies[0])
	if v.state.policyDraft.Effect != "ask" {
		mu.Unlock()
		t.Fatal("saved approval policy lost its effect on edit")
	}
	v.SyncFromController()
	mu.Unlock()
	v.Wait()

	if dirty.Load() == 0 {
		t.Fatal("expected OnDirty to fire during async MCP operations")
	}
}

func TestRefreshConnectionsDoesNotNotifyView(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	view := New(Deps{App: core, MCP: ctrl, FormatLocale: func() string { return "en-US" }})
	var notices atomic.Int32
	unsubscribe := core.SubscribeDirty(func(topic coreapp.Topic) {
		if topic.Has(coreapp.TopicMCP) {
			notices.Add(1)
		}
	})
	defer unsubscribe()

	view.Refresh()
	view.Tick(nil)
	view.Wait()
	if view.state.refreshed.IsZero() || view.state.refreshFailed {
		t.Fatal("requested refresh did not load the MCP view")
	}
	if got := notices.Load(); got != 0 {
		t.Fatalf("reading the current connection snapshot sent %d MCP change notifications", got)
	}
}

func TestAuditDrawerRespectsPreferredWidthAfterWindowResize(t *testing.T) {
	v := New(Deps{})
	v.SetTab(TabAudit)
	v.state.auditDrawerOpen = true
	const preferred = 540
	v.state.auditDrawerWidth = preferred
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1200, 660)
	tt.Advance(time.Second)
	divider := func() ui.Rect {
		t.Helper()
		r, ok := tt.Find(locales.T("messageResizeAuditDetails"))
		if !ok || r.W <= 0 {
			t.Fatalf("missing audit divider: %v", r)
		}
		return r
	}
	start := divider().X
	tt.SetSize(880, 660)
	tt.Advance(time.Second)
	r := divider()
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Key(0, ui.KeyLeft)
	tt.SetSize(1200, 660)
	tt.Advance(time.Second)
	if v.state.auditDrawerWidth != preferred || divider().X != start {
		t.Fatalf("drawer width was overwritten: %v", v.state.auditDrawerWidth)
	}
	tt.Key(0, ui.KeyRight)
	if v.state.auditDrawerWidth != preferred-10 {
		t.Fatalf("drawer keyboard adjustment: %v", v.state.auditDrawerWidth)
	}
}

func TestAuditTimeFilterDefaultsAndResetsToAll(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	yesterday := time.Now().AddDate(0, 0, -1)
	op := testkit.MCPOperation{
		ID: "yesterday", Action: "ssh_exec", Status: "completed",
		StartedAt: yesterday, FinishedAt: yesterday,
	}
	if err := core.Store().MCPBegin(t.Context(), op, nil); err != nil {
		t.Fatal(err)
	}
	v := New(Deps{App: core, MCP: ctrl, FormatLocale: func() string { return "en-US" }})
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1120, 625)
	check := func(period string, count int) {
		t.Helper()
		v.Tick(nil)
		v.Wait()
		tt.Frame()
		if v.state.query.Period != period || v.state.auditTotal != 1 || v.state.auditFiltered != count || len(v.state.audits) != count {
			t.Fatalf("period %q, total %d, filtered %d, rows %d; want %q, 1, %d, %d",
				v.state.query.Period, v.state.auditTotal, v.state.auditFiltered, len(v.state.audits), period, count, count)
		}
	}
	check("all", 1)
	for _, label := range []string{locales.T("messageTime") + " " + locales.T("messageAll"), locales.T("messageToday2")} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
	}
	check("today", 0)
	if err := tt.Click(locales.T("messageResetFilters")); err != nil {
		t.Fatal(err)
	}
	check("all", 1)
}

func TestMCPRefreshDefersHiddenDataAndKeepsActivityLive(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	shell := &stubShellActions{section: host.SectionSSH}
	var uiMu sync.Mutex
	view := New(Deps{
		App:          core,
		MCP:          ctrl,
		Host:         &lockedShellActions{mu: &uiMu, inner: shell},
		FormatLocale: func() string { return "en-US" },
	})
	tester := ui.NewTester(func(c *ui.Context) {
		uiMu.Lock()
		defer uiMu.Unlock()
		view.Tick(c)
	}, 640, 480)

	op := testkit.MCPOperation{
		ID:        "audit-visible-after-return",
		KeyID:     "fixture-key",
		Action:    "ssh_exec",
		Status:    "running",
		StartedAt: time.Now(),
	}
	if err := core.Store().MCPBegin(t.Context(), op, nil); err != nil {
		t.Fatal(err)
	}
	ctrl.Service().Changed()
	view.Refresh()
	tester.Frame()
	view.Wait()
	if !view.state.refreshed.IsZero() {
		t.Fatal("the SSH page loaded full MCP data")
	}

	dataRev := ctrl.DataRevision()
	connection := mcpctrl.ConnectionInfo{ID: "fixture-host", Name: "Fixture", Protocol: "ssh"}
	ctrl.Activity().Record(mcpctrl.Activity{
		Phase: mcpctrl.ActivityStarted, OperationID: op.ID, Connection: connection,
		Tool: op.Action, KeyID: op.KeyID, At: op.StartedAt,
	})
	ctrl.Activity().Record(mcpctrl.Activity{
		Phase: mcpctrl.ActivityOutput, OperationID: op.ID, Connection: connection,
		Tool: op.Action, KeyID: op.KeyID, At: op.StartedAt, Data: []byte("running\n"),
	})
	sessions, running, _ := view.ActiveAgentCounts()
	if sessions != 1 || running != 1 || ctrl.DataRevision() != dataRev {
		t.Fatalf("live activity did not stay independent of persisted MCP data: sessions=%d running=%d", sessions, running)
	}

	shell.section = host.SectionMCP
	tester.SetWindowHidden(true)
	tester.Frame()
	view.Wait()
	if !view.state.refreshed.IsZero() {
		t.Fatal("the hidden MCP page loaded full MCP data")
	}

	tester.SetWindowHidden(false)
	tester.Frame()
	view.Wait()
	if len(view.state.audits) != 1 || view.state.audits[0].ID != op.ID || view.state.loadedDataRev != dataRev {
		t.Fatal("restoring the MCP page did not load the queued audit update")
	}
	ctrl.Activity().Record(mcpctrl.Activity{
		Phase: mcpctrl.ActivityOutput, OperationID: op.ID, Connection: connection,
		Tool: op.Action, KeyID: op.KeyID, At: op.StartedAt, Data: []byte("still running\n"),
	})
	lastRefresh := time.Now()
	view.state.refreshed = lastRefresh
	view.SyncFromController()
	tester.Frame()
	view.Wait()
	if view.state.refreshed != lastRefresh {
		t.Fatal("streaming output triggered an audit reload before the regular refresh")
	}
	count, err := ctrl.CallCountSince(t.Context(), op.StartedAt.Add(-time.Minute))
	if err != nil || count != 1 {
		t.Fatalf("tray count = %d, err = %v, want one recorded tool call", count, err)
	}
}

func TestMCPRefreshRetriesUnappliedDataRevision(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	view := New(Deps{App: core, MCP: ctrl, FormatLocale: func() string { return "en-US" }})
	view.Tick(nil)
	view.Wait()
	loaded := view.state.loadedDataRev

	op := testkit.MCPOperation{
		ID:         "audit-retry",
		Action:     "ssh_exec",
		Status:     "completed",
		StartedAt:  time.Now(),
		FinishedAt: time.Now(),
		Request:    []byte(`[]`),
	}
	if err := core.Store().MCPBegin(t.Context(), op, nil); err != nil {
		t.Fatal(err)
	}
	ctrl.Service().Changed()
	view.Tick(nil)
	view.Wait()
	if !view.state.refreshFailed || view.state.loadedDataRev != loaded {
		t.Fatal("failed refresh acknowledged the new data revision")
	}

	op.Request = []byte(`{}`)
	if err := core.Store().MCPFinish(t.Context(), op); err != nil {
		t.Fatal(err)
	}
	view.state.refreshed = time.Time{}
	view.Tick(nil)
	view.Wait()
	if view.state.refreshFailed || view.state.loadedDataRev != ctrl.DataRevision() || len(view.state.audits) != 1 {
		t.Fatal("the next visible refresh did not retry the same revision")
	}
}

func TestMCPModalErrorsStayInModalWithoutDuplicateToast(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	var mu sync.Mutex
	shell := &stubShellActions{section: host.SectionMCP}
	v := New(Deps{
		App:          core,
		MCP:          ctrl,
		Host:         &lockedShellActions{mu: &mu, inner: shell},
		FormatLocale: func() string { return "en-US" },
	})
	v.Tick(nil)
	v.Wait()

	// 1. Key creation failure stays in modal NameError without firing a duplicate toast.
	mu.Lock()
	v.OpenNewKeyModal()
	v.state.keyModal.Name = ""
	v.saveKey()
	mu.Unlock()
	v.Wait()
	mu.Lock()
	if !v.state.keyModal.Open || v.state.keyModal.NameError.Empty() {
		errText := v.state.keyModal.NameError.String()
		mu.Unlock()
		t.Fatalf("expected key modal to stay open with NameError, got open=%v err=%q", v.state.keyModal.Open, errText)
	}
	if len(shell.toasts) != 0 {
		toasts := slices.Clone(shell.toasts)
		mu.Unlock()
		t.Fatalf("expected no duplicate toast for in-modal key error, got %+v", toasts)
	}
	v.state.keyModal.Open = false

	// 2. Listener configuration failure keeps listen modal open with listenError (no premature dismiss or duplicate toast).
	v.state.listenModalOpen = true
	v.configureListener("127.0.0.1", 0)
	mu.Unlock()
	v.Wait()
	mu.Lock()
	if !v.state.listenModalOpen || v.state.listenError.Empty() {
		errText := v.state.listenError.String()
		mu.Unlock()
		t.Fatalf("expected listen modal to stay open with listenError, got open=%v err=%q", v.state.listenModalOpen, errText)
	}
	if len(shell.toasts) != 0 {
		toasts := slices.Clone(shell.toasts)
		mu.Unlock()
		t.Fatalf("expected no duplicate toast for in-modal listen error, got %+v", toasts)
	}

	// 3. Valid listener configuration succeeds and requests modal close.
	v.configureListener("127.0.0.1", 7801)
	mu.Unlock()
	v.Wait()
	mu.Lock()
	if !v.state.listenError.Empty() {
		errText := v.state.listenError.String()
		mu.Unlock()
		t.Fatalf("expected listenError cleared on success, got %q", errText)
	}
	mu.Unlock()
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
				strings.HasPrefix(imp, "github.com/zeroy1024/Burrow/desktop/internal/shell") ||
				strings.HasPrefix(imp, "github.com/zeroy1024/Burrow/desktop/internal/views/") {
				t.Errorf("%s imports forbidden package %q", name, imp)
			}
		}
	}
}
