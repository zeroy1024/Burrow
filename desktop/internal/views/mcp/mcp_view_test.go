package mcpview

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	desktopmcp "github.com/zeroy1024/Burrow/desktop/internal/mcp"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type testHost struct {
	mu    sync.Mutex
	queue []func()
}

func (h *testHost) Invalidate()                {}
func (h *testHost) ShowToast(host.Toast)       {}
func (h *testHost) OpenHostSession(string)     {}
func (h *testHost) OpenFileSession(string)     {}
func (h *testHost) SwitchSection(host.Section) {}
func (h *testHost) CurrentSection() host.Section {
	return host.SectionMCP
}
func (h *testHost) RequestQuit()       {}
func (h *testHost) AnyModalOpen() bool { return false }
func (h *testHost) RunOnUI(fn func()) {
	h.mu.Lock()
	h.queue = append(h.queue, fn)
	h.mu.Unlock()
}
func (h *testHost) drain() {
	for {
		h.mu.Lock()
		if len(h.queue) == 0 {
			h.mu.Unlock()
			return
		}
		batch := h.queue
		h.queue = nil
		h.mu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

type stubController struct {
	cfg         desktopmcp.Config
	running     bool
	started     time.Time
	dataRev     uint64
	liveRev     uint64
	approvalRev uint64
	conns       []desktopmcp.Connection
	templates   []desktopmcp.GrantTemplate
	adminData   desktopmcp.AdminData
	liveEntries []desktopmcp.LiveEntry
	pending     []desktopmcp.PendingApproval
	savedEdits  []desktopmcp.KeyEdit
	decided     []struct {
		id    string
		allow bool
	}
}

func (s *stubController) DataRevision() uint64 { return s.dataRev }
func (s *stubController) RuntimeStatus() (desktopmcp.Config, bool, time.Time) {
	return s.cfg, s.running, s.started
}
func (s *stubController) StatusSnapshot() desktopmcp.StatusSnapshot {
	return desktopmcp.StatusSnapshot{
		Config:           s.cfg,
		Running:          s.running,
		StartedAt:        s.started,
		PendingApprovals: len(s.pending),
		RunningOps:       s.RunningCount(),
	}
}
func (s *stubController) ConnectionsSnapshot() []desktopmcp.Connection {
	return slices.Clone(s.conns)
}
func (s *stubController) RefreshConnections(context.Context) ([]desktopmcp.Connection, error) {
	return slices.Clone(s.conns), nil
}
func (s *stubController) GrantTemplates() []desktopmcp.GrantTemplate {
	return slices.Clone(s.templates)
}
func (s *stubController) Configure(_ context.Context, cfg desktopmcp.Config) error {
	s.cfg = cfg
	s.running = cfg.Enabled
	s.dataRev++
	return nil
}
func (s *stubController) ReadAdminData(context.Context, desktopmcp.AuditQuery) (desktopmcp.AdminData, error) {
	return s.adminData, nil
}
func (s *stubController) SaveKeyEdit(_ context.Context, edit desktopmcp.KeyEdit) (string, string, error) {
	s.savedEdits = append(s.savedEdits, edit)
	if edit.ID != "" {
		return edit.ID, "", nil
	}
	return "key_new", "brw_mcp_key_new.secret_token", nil
}
func (s *stubController) SetKeyState(context.Context, string, string) error { return nil }
func (s *stubController) PruneAudit(context.Context, int) error             { return nil }
func (s *stubController) CallCountSince(context.Context, time.Time) (int, error) {
	return s.adminData.Page.TodayCalls, nil
}
func (s *stubController) CallHistory(context.Context, time.Time, time.Duration, int) ([]desktopmcp.CallBucket, error) {
	return nil, nil
}
func (s *stubController) SetInteractiveApproverAttached(bool) {}
func (s *stubController) ApprovalCount() int                  { return len(s.pending) }
func (s *stubController) ApprovalRevision() uint64            { return s.approvalRev }
func (s *stubController) PendingApprovals() []desktopmcp.PendingApproval {
	return slices.Clone(s.pending)
}
func (s *stubController) DecideApproval(id string, allow bool) bool {
	s.decided = append(s.decided, struct {
		id    string
		allow bool
	}{id: id, allow: allow})
	s.pending = slices.DeleteFunc(s.pending, func(p desktopmcp.PendingApproval) bool { return p.ID == id })
	s.approvalRev++
	return true
}
func (s *stubController) RunningCount() int {
	n := 0
	for _, e := range s.liveEntries {
		if e.Running {
			n++
		}
	}
	return n
}
func (s *stubController) LiveRevision() uint64 { return s.liveRev }
func (s *stubController) LiveSnapshot() (uint64, []desktopmcp.LiveEntry) {
	return s.liveRev, slices.Clone(s.liveEntries)
}
func (s *stubController) LiveEntry(opID string) (desktopmcp.LiveEntry, bool) {
	for _, e := range s.liveEntries {
		if e.OperationID == opID {
			return e, true
		}
	}
	return desktopmcp.LiveEntry{}, false
}
func (s *stubController) Close() error { return nil }

func newTestView(ctrl desktopmcp.Controller) (*View, *testHost) {
	h := &testHost{}
	v := New(Deps{
		MCP:          ctrl,
		Host:         h,
		Theme:        theme.Current,
		ThemeEnv:     func() host.ThemeEnv { return host.ThemeEnv{Tokens: theme.Current(), ReduceMotion: "on"} },
		CopyText:     func(string) {},
		FormatLocale: func() string { return "en-US" },
	})
	v.SetController(ctrl)
	return v, h
}

func TestTwoTabsAndShortcuts(t *testing.T) {
	now := time.Now()
	ctrl := &stubController{
		cfg:     desktopmcp.DefaultConfig(),
		running: true,
		started: now.Add(-5 * time.Minute),
		dataRev: 1,
		conns: []desktopmcp.Connection{{
			ID: "c1", Name: "prod-web", Protocol: "ssh", Host: "10.0.0.10", Port: 22, User: "ops",
		}},
		templates: []desktopmcp.GrantTemplate{{
			ConnectionID: "c1", EndpointDigest: "d1", Name: "prod-web", Protocol: "ssh",
			Endpoint: "ops@10.0.0.10:22", SupportsFiles: true, SupportsSSH: true,
			Sources: []desktopmcp.Grant{{ConnectionID: "c1", EndpointDigest: "d1"}},
		}},
		adminData: desktopmcp.AdminData{
			Keys: []desktopmcp.Key{{
				ID: "k1", Name: "Claude Desktop", Prefix: "brw_mcp_k1…", State: "active",
				ApprovalMode: desktopmcp.ApprovalWritesAndExec,
				CreatedAt:    now.Add(-time.Hour),
				Grants:       []desktopmcp.Grant{{ConnectionID: "c1", EndpointDigest: "d1", Read: true, Exec: true}},
			}},
			Page: desktopmcp.OperationPage{
				TodayCalls: 4, TodayIssues: 1, Total: 1, Filtered: 1,
				Operations: []desktopmcp.Operation{{
					ID: "op-done", KeyID: "k1", KeyName: "Claude Desktop",
					ConnectionID: "c1", ConnectionName: "prod-web",
					Action: "files_read", Summary: "/etc/hosts", Status: "completed",
					StartedAt: now.Add(-time.Minute), FinishedAt: now.Add(-59 * time.Second),
				}},
			},
		},
	}

	v, h := newTestView(ctrl)
	if v.ActiveTab() != TabAudit {
		t.Fatalf("default tab = %v, want TabAudit", v.ActiveTab())
	}
	if !v.HandleShortcut("tab.select.1") || v.ActiveTab() != TabKeys {
		t.Fatalf("tab.select.1 failed: tab=%v", v.ActiveTab())
	}

	tt := ui.NewTester(func(c *ui.Context) {
		h.drain()
		uikit.Install(c)
		v.Tick(c)
		v.Render(c)
		v.RenderModals(c)
	}, 1160, 760)
	v.Wait()
	h.drain()
	tt.Frame()

	if !tt.HasText("Claude Desktop") || !tt.HasText(locales.T("mcpApprovalModeWritesAndExec")) {
		t.Fatalf("Keys tab missing key row or approval mode: texts=%v", tt.Texts())
	}

	if !v.HandleShortcut("tab.select.2") || v.ActiveTab() != TabAudit {
		t.Fatalf("tab.select.2 failed: tab=%v", v.ActiveTab())
	}
	tt.Frame()
	if !tt.HasText("/etc/hosts") {
		t.Fatalf("Audit tab missing persisted operation summary: texts=%v", tt.Texts())
	}
}

func TestUnifiedAuditMergesLiveOutputPreview(t *testing.T) {
	now := time.Now()
	ctrl := &stubController{
		cfg:     desktopmcp.DefaultConfig(),
		running: true,
		started: now.Add(-time.Minute),
		dataRev: 1,
		liveRev: 2,
		liveEntries: []desktopmcp.LiveEntry{{
			OperationID:    "op-live-1",
			KeyID:          "k1",
			KeyName:        "Cursor",
			ConnectionID:   "c1",
			ConnectionName: "prod-api",
			Action:         "ssh_exec",
			Summary:        "tail -n 20 /var/log/app.log",
			Running:        true,
			Status:         "running",
			StartedAt:      now.Add(-3 * time.Second),
			Output:         "line-1 ok\nline-2 ready\n",
			Truncated:      true,
		}},
		adminData: desktopmcp.AdminData{
			Page: desktopmcp.OperationPage{
				Total: 1, Filtered: 1,
				Operations: []desktopmcp.Operation{{
					ID: "op-old-1", KeyID: "k1", KeyName: "Cursor",
					ConnectionID: "c1", ConnectionName: "prod-api",
					Action: "files_stat", Summary: "/tmp/a", Status: "completed",
					StartedAt: now.Add(-2 * time.Minute), FinishedAt: now.Add(-2*time.Minute + time.Second),
				}},
			},
		},
	}

	v, h := newTestView(ctrl)
	if v.RunningCount() != 1 {
		t.Fatalf("RunningCount() = %d, want 1", v.RunningCount())
	}

	tt := ui.NewTester(func(c *ui.Context) {
		h.drain()
		uikit.Install(c)
		v.Tick(c)
		v.Render(c)
		v.RenderModals(c)
	}, 1200, 760)
	v.Wait()
	h.drain()
	tt.Frame()

	if !tt.HasText("tail -n 20 /var/log/app.log") {
		t.Fatalf("live running op missing from unified audit table: texts=%v", tt.Texts())
	}

	// Open the live op detail drawer and verify trailing plain-text output preview renders.
	v.state.selectedAuditID = "op-live-1"
	v.state.auditDrawerOpen = true
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, locales.T("mcpLiveOutput")) {
		t.Fatalf("detail drawer missing live output section header; texts=%v", tt.Texts())
	}
	if !strings.Contains(joined, locales.T("mcpLiveOutputTruncated")) {
		t.Fatalf("detail drawer missing truncation notice; texts=%v", tt.Texts())
	}
	box, ok := tt.AccessByRole(ui.RoleTextField, locales.T("mcpLiveOutput"))
	if !ok || !strings.Contains(box.Value, "line-2 ready") {
		t.Fatalf("detail drawer live output textbox = %+v (ok=%v), want line-2 ready", box, ok)
	}
}

func TestKeyModalSavesApprovalModeAndOverrides(t *testing.T) {
	ctrl := &stubController{
		cfg:     desktopmcp.DefaultConfig(),
		running: true,
		dataRev: 1,
		templates: []desktopmcp.GrantTemplate{{
			ConnectionID: "c1", EndpointDigest: "d1", Name: "staging", Protocol: "ssh",
			Endpoint: "dev@10.0.0.2:22", SupportsFiles: true, SupportsSSH: true,
			Sources: []desktopmcp.Grant{{ConnectionID: "c1", EndpointDigest: "d1"}},
		}},
	}
	v, h := newTestView(ctrl)
	v.OpenNewKeyModal()
	if v.ActiveModal() != "mcp-key" {
		t.Fatalf("ActiveModal() = %q, want mcp-key", v.ActiveModal())
	}
	v.state.keyModal.Name = "My Agent"
	v.state.keyModal.ApprovalMode = desktopmcp.ApprovalAll
	v.state.keyModal.Grants[0].SetPermission("exec", true)
	v.state.keyModal.Grants[0].SetApprovalMode(desktopmcp.ApprovalAuto)

	tt := ui.NewTester(func(c *ui.Context) {
		h.drain()
		uikit.Install(c)
		v.Render(c)
		v.RenderModals(c)
	}, 1160, 760)
	tt.Frame()

	if !tt.HasText(locales.T("mcpApprovalMode")) {
		t.Fatalf("key modal missing approval mode label; texts=%v", tt.Texts())
	}

	v.saveKey()
	v.Wait()
	h.drain()
	if len(ctrl.savedEdits) != 1 {
		t.Fatalf("saved edits = %d, want 1", len(ctrl.savedEdits))
	}
	edit := ctrl.savedEdits[0]
	if edit.ApprovalMode != desktopmcp.ApprovalAll {
		t.Fatalf("saved key ApprovalMode = %q, want %q", edit.ApprovalMode, desktopmcp.ApprovalAll)
	}
	if edit.Grants[0].ApprovalMode != desktopmcp.ApprovalAuto {
		t.Fatalf("saved grant ApprovalMode = %q, want %q", edit.Grants[0].ApprovalMode, desktopmcp.ApprovalAuto)
	}
	if !v.state.keyModal.OneTimeView || v.state.keyModal.GeneratedKey == "" {
		t.Fatalf("expected one-time secret view after creating key")
	}
}

func TestApprovalModalCyclesAndDecides(t *testing.T) {
	now := time.Now()
	ctrl := &stubController{
		cfg:         desktopmcp.DefaultConfig(),
		running:     true,
		approvalRev: 1,
		pending: []desktopmcp.PendingApproval{
			{
				ID: "a1", KeyName: "Claude", Tool: "ssh_exec",
				Connection: desktopmcp.Connection{Name: "prod", User: "root", Host: "10.0.0.1", Port: 22},
				Command:    "systemctl restart nginx",
				ExpiresAt:  now.Add(2 * time.Minute),
			},
			{
				ID: "a2", KeyName: "Cursor", Tool: "files_upload",
				Connection: desktopmcp.Connection{Name: "staging", User: "app", Host: "10.0.0.2", Port: 22},
				LocalPath:  "/tmp/app.tar.gz", RemotePath: "/srv/app.tar.gz", Mode: "overwrite",
				ExpiresAt: now.Add(2 * time.Minute),
			},
		},
	}

	v, _ := newTestView(ctrl)
	if !v.HasPendingApproval() || v.ActiveModal() != "mcp-approval" {
		t.Fatalf("expected mcp-approval modal active, got %q", v.ActiveModal())
	}

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
		v.RenderModals(c)
	}, 1160, 760)
	tt.Frame()

	if !tt.HasText("1 / 2") {
		t.Fatalf("first approval modal missing pager: texts=%v", tt.Texts())
	}
	cmdBox, ok := tt.AccessByRole(ui.RoleTextField, locales.T("messageOriginalCommand"))
	if !ok || cmdBox.Value != "systemctl restart nginx" {
		t.Fatalf("first approval command box = %+v (ok=%v), want systemctl restart nginx", cmdBox, ok)
	}

	// Advance to second pending approval via next button.
	if err := tt.Click(locales.T("mcpNextRequest")); err != nil {
		t.Fatalf("click next pending request: %v", err)
	}
	tt.Frame()
	if !tt.HasText("2 / 2") {
		t.Fatalf("second approval modal missing pager: texts=%v", tt.Texts())
	}
	dstBox, ok := tt.AccessByRole(ui.RoleTextField, "↓  "+locales.T("messageRemotePath"))
	if !ok || dstBox.Value != "/srv/app.tar.gz" {
		t.Fatalf("second approval destination box = %+v (ok=%v), want /srv/app.tar.gz", dstBox, ok)
	}

	// Wait past anti-misclick delay and approve second request.
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(locales.T("mcpApproveOnce")); err != nil {
		t.Fatalf("click approve once: %v", err)
	}
	tt.Frame()

	if len(ctrl.decided) != 1 || ctrl.decided[0].id != "a2" || !ctrl.decided[0].allow {
		t.Fatalf("decided = %+v, want a2 allow=true", ctrl.decided)
	}
	// First request remains and can be denied.
	if err := tt.Click(locales.T("mcpPolicyDeny")); err != nil {
		t.Fatalf("click deny: %v", err)
	}
	tt.Frame()
	if len(ctrl.decided) != 2 || ctrl.decided[1].id != "a1" || ctrl.decided[1].allow {
		t.Fatalf("decided = %+v, want a1 allow=false", ctrl.decided)
	}
	if v.HasPendingApproval() {
		t.Fatal("expected zero pending approvals after deciding both")
	}
}

func TestAuditDrawerHeaderNoOverflowAtMinWidth(t *testing.T) {
	now := time.Now()
	longID := "op_0123456789abcdefghijklmnopqrstuvwxyz"
	ctrl := &stubController{
		cfg:     desktopmcp.DefaultConfig(),
		running: true,
		started: now.Add(-time.Minute),
		dataRev: 1,
		adminData: desktopmcp.AdminData{
			Page: desktopmcp.OperationPage{
				Total: 1, Filtered: 1,
				Operations: []desktopmcp.Operation{{
					ID: longID, KeyID: "k1", KeyName: "Claude Desktop",
					ConnectionID: "c1", ConnectionName: "prod-api-01",
					Action: "files_write", Summary: "/etc/nginx/conf.d/upstream.conf",
					Status: "permission_denied", ErrorCode: "permission_denied",
					StartedAt: now.Add(-time.Minute), FinishedAt: now.Add(-59 * time.Second),
				}},
			},
		},
	}

	v, h := newTestView(ctrl)
	v.state.auditDrawerWidth = theme.Current().Size.McpDrawerMinWidth
	v.state.selectedAuditID = longID
	v.state.auditDrawerOpen = true

	const winW = 900
	tt := ui.NewTester(func(c *ui.Context) {
		h.drain()
		uikit.Install(c)
		v.Tick(c)
		v.Render(c)
	}, winW, 700)
	v.Wait()
	h.drain()
	tt.Frame()

	titleRect, ok := tt.Find(locales.T("messageOperationDetails"))
	if !ok {
		t.Fatalf("drawer title missing; texts=%v", tt.Texts())
	}
	headerH := theme.Current().Size.PanelHeader
	if titleRect.H >= headerH {
		t.Fatalf("drawer title wrapped vertically out of header: titleRect=%+v headerH=%v", titleRect, headerH)
	}
	closeBtn, ok := tt.Find(locales.T("messageCloseDetailsDrawer"))
	if !ok {
		t.Fatal("drawer close button missing")
	}
	if closeBtn.X+closeBtn.W > winW {
		t.Fatalf("drawer close button overflowed window right edge: closeBtn=%+v winW=%d", closeBtn, winW)
	}
}
