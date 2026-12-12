package mcpview

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	mcpctrl "github.com/zeroy1024/Burrow/internal/app/mcp"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
)

func TestEmptyApprovalQueueFillsCard(t *testing.T) {
	v := New(Deps{})
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		uikit.Card(c).Fill().Children(func() { v.approvalsTab(c) })
	}, 800, 480)
	tt.Frame()
	empty, ok := tt.AccessByRole(ui.RoleStatus, locales.T("mcpQueueNone"))
	if !ok || empty.Bounds.H != 480 {
		t.Fatalf("empty state does not fill the approval card: %+v", empty.Bounds)
	}
}

func TestApprovalQueueReviewByID(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	shell := &stubShellActions{section: host.SectionSSH}
	shown := 0
	v := New(Deps{App: core, MCP: ctrl, Host: shell, ShowMainWindow: func() { shown++ }})
	q := ctrl.Approvals()
	enqueue := func(ctx context.Context, name string) <-chan error {
		t.Helper()
		n := q.Len() + 1
		done := make(chan error, 1)
		go func() {
			done <- q.Request(ctx, mcpctrl.ApprovalRequest{
				OperationID: name, KeyName: name, Command: "echo " + name,
				Connection: mcpctrl.ConnectionInfo{Name: "target", Host: "127.0.0.1", User: "root", Port: 22},
			})
		}()
		deadline := time.Now().Add(2 * time.Second)
		for q.Len() != n && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if q.Len() != n {
			t.Fatalf("queue length = %d, want %d", q.Len(), n)
		}
		v.syncPendingApprovals()
		return done
	}

	firstCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := enqueue(firstCtx, "first")
	second := enqueue(t.Context(), "second")
	secondID := q.PendingApprovals()[1].ID
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		if shell.CurrentSection() == host.SectionMCP {
			v.Render(c)
		}
		v.RenderModals(c)
	}, 1000, 650)
	tt.Advance(500 * time.Millisecond)
	if tt.Focused(locales.T("mcpApproveOnce")) {
		t.Fatal("approval must not take default focus")
	}
	if err := tt.Click(fmt.Sprintf("%s  1 / 2", locales.T("mcpQueueOpen"))); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if !v.queueVisible() || v.ActiveModal() != "" || q.Len() != 2 {
		t.Fatalf("queue did not open without a decision: %v %q %d", v.queueVisible(), v.ActiveModal(), q.Len())
	}
	button, ok := tt.Find(locales.T("mcpReview"))
	row, found := tt.Find("second")
	if !ok || !found {
		t.Fatal("missing queue controls")
	}
	tt.ClickAt(button.X+button.W/2, row.Y+row.H/2)
	tt.Frame()
	if v.state.approvalID != secondID || v.ActiveModal() != "mcp-approval" {
		t.Fatalf("wrong selection: %q", v.state.approvalID)
	}
	if err := tt.Click(locales.T("mcpApproveOnce")); err != nil {
		t.Fatal(err)
	}
	if q.Len() != 2 {
		t.Fatal("an immediate follow-up click approved a request")
	}

	third := enqueue(t.Context(), "third")
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	v.syncPendingApprovals()
	tt.Advance(500 * time.Millisecond)
	if v.state.approvalID != secondID || shown != 1 || len(shell.toasts) != 1 {
		t.Fatalf("selection changed, window reopened or missing withdrawal: %q %d %d", v.state.approvalID, shown, len(shell.toasts))
	}
	if err := tt.Click(locales.T("mcpApproveOnce")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.Len() != 1 || q.PendingApprovals()[0].KeyName != "third" || !v.queueVisible() {
		t.Fatalf("wrong decision or did not return to queue: %+v", q.PendingApprovals())
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	q.CancelAll()
	<-third
	v.syncPendingApprovals()
	if len(shell.toasts) != 2 || v.HasPendingApproval() {
		t.Fatal("wrong dismissal notifications")
	}
}

func TestApprovalCommandSpansPreserveInput(t *testing.T) {
	command := " printf  '%s' \"$msg\" | grep 'a && b'\n\techo 中文 \\$ $\n"
	var buf strings.Builder
	for _, span := range commandSpans(command) {
		buf.WriteString(span.Text)
	}
	if buf.String() != command {
		t.Fatalf("highlighting changed command to %q", buf.String())
	}
}

func TestApprovalTimeSeparateFromExecution(t *testing.T) {
	start := time.Now().Add(-12 * time.Second)
	op := store.MCPOperation{Action: "files_upload", Status: "failed", StartedAt: start, FinishedAt: start.Add(12 * time.Second), Request: []byte("{}"), Target: []byte("{}"), Result: []byte("{}")}
	for _, p := range []struct {
		second   int
		decision string
	}{{1, "pending"}, {3, "approved"}, {4, "pending"}, {9, "approved"}} {
		op.Timeline = append(op.Timeline, store.MCPEvent{Approval: p.decision, At: start.Add(time.Duration(p.second) * time.Second)})
	}
	item, err := mcpAuditView(op, nil, store.MCPTask{}, "en-US")
	if err != nil {
		t.Fatal(err)
	}
	if item.Approval != "approved" || item.Status != uikit.StatusError || item.ApprovalTime != "7s" || item.ProcessingTime != "5s" || item.Waiting {
		t.Fatalf("incorrect display: %q %v %q %q", item.Approval, item.Status, item.ApprovalTime, item.ProcessingTime)
	}
}

func TestProbeSavedPolicyWhileStopped(t *testing.T) {
	ctx := t.Context()
	core, ctrl := bootAppAndMCPController(t)
	group, err := core.Catalog().UpsertGroup(catalog.ScopeSSH, "", "demo")
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{Config: profile.Config{ID: "test", Auth: "password"}, Protocol: "ssh", Name: "demo", Host: "127.0.0.1", Port: 22, User: "operator"}
	if _, err = core.Catalog().UpsertHost(catalog.HostRecord{ID: ep.ID, Endpoint: ep}, group.ID); err != nil {
		t.Fatal(err)
	}
	conns, err := ctrl.RefreshConnections(ctx)
	if err != nil || len(conns) != 1 {
		t.Fatalf("expected one connection, got %d: %v", len(conns), err)
	}
	key, _, err := ctrl.CreateKey(ctx, store.MCPKey{Name: "preview", Grants: []store.MCPGrant{{ConnectionID: conns[0].ID, EndpointDigest: conns[0].Identity, Exec: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ctrl.SavePolicy(ctx, store.MCPPolicy{Name: "confirm", Category: "ssh", Enabled: true, AllKeys: true, AllConnections: true, Effect: "ask",
		CommandRules: []store.MCPCommandRule{{Mode: "exact", Pattern: "echo test"}}}); err != nil {
		t.Fatal(err)
	}
	v := New(Deps{App: core, MCP: ctrl})
	v.state.keys = []mcpSecretKey{{ID: key.ID, Name: key.Name, State: key.State}}
	v.openProbe()
	form := v.state.probe
	form.input.Value = "echo test"
	tt := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.RenderModals(c) }, 900, 640)
	tt.Advance(500 * time.Millisecond)
	if form.input.KeyID != key.ID || form.input.ConnectionID != conns[0].ID || form.input.Action != "exec" {
		t.Fatalf("missing defaults: %+v", form.input)
	}
	v.runProbe(form)
	v.Wait()
	tt.Frame()
	if form.err != nil || form.result == nil || form.result.Effect != "ask" || ctrl.Approvals().Len() != 0 {
		t.Fatalf("incorrect decision: %+v %v", form.result, form.err)
	}
	if _, found := tt.Find(locales.T("mcpPolicyAsk")); !found {
		t.Fatal("missing approval decision")
	}
	if err := tt.Click(locales.T("messageFilePolicy")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if form.input.Side != "remote" || form.input.Value != "" || form.result != nil {
		t.Fatalf("stale result after switching to file policy: %+v", form)
	}
}
