package app

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

func TestForwardPersistAddsAndRollsBackOnSaveError(t *testing.T) {
	core := New(Capabilities{DataDir: t.TempDir()}, DesktopProfile())
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	grp, err := core.catalog.UpsertGroup(ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{
		Config: profile.Config{ID: "fwd-host", Auth: "agent"},
		Name:   "fwd-box",
		Host:   "192.0.2.20",
		Port:   22,
		User:   "ops",
	}
	if _, err := core.catalog.UpsertHost(HostRecord{ID: ep.ID, Endpoint: ep}, grp.ID); err != nil {
		t.Fatal(err)
	}
	rule := profile.ForwardRule{
		ID:         "r-1",
		Name:       "DB",
		ListenHost: "127.0.0.1",
		LocalPort:  15432,
		TargetHost: "127.0.0.1",
		TargetPort: 5432,
	}

	if err := core.SaveForward(t.Context(), ep, nil, &rule); err != nil {
		t.Fatalf("persistForward save failed: %v", err)
	}
	if got := core.SavedForwardRules(ep); len(got) != 1 || got[0].ID != "r-1" {
		t.Fatalf("savedForwardRules = %+v, want [r-1]", got)
	}

	// Failed save rolls back catalog state cleanly.
	core.SetWorkspaceSnapshot(func() workspace.Snapshot { return workspace.Snapshot{Version: -1} })
	rule2 := rule
	rule2.ID = "r-2"
	rule2.LocalPort = 15433
	if err := core.SaveForward(t.Context(), ep, nil, &rule2); err == nil {
		t.Fatal("expected a failed workspace write")
	}
	if got := core.SavedForwardRules(ep); len(got) != 1 || got[0].ID != "r-1" {
		t.Fatalf("savedForwardRules after rollback = %+v, want [r-1]", got)
	}
}

// The test server accepts PTYs and rejects host-information commands. Even
// the failure path must leave an attached monitor until the final pane exits.
func TestTerminalGroupWithoutDesktop(t *testing.T) {
	srv := startLoopbackSSHServer(t, "alice", "test-password")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a := New(Capabilities{DataDir: t.TempDir()}, PhoneProfile())
	defer func() { _ = a.Close() }()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Store().TrustHostKey(ctx, net.JoinHostPort(srv.host, strconv.Itoa(srv.port)), nil, srv.pubKey); err != nil {
		t.Fatal(err)
	}
	in := SiteInput{Name: "Loopback", Host: srv.host, Port: strconv.Itoa(srv.port), PortEdited: true, User: "alice", Auth: "password", PasswordChanged: true, Password: "test-password", KeepAlive: "30", HealthCheck: "0", Group: "Local", CreateGroup: true}
	saved, err := a.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	rule := profile.ForwardRule{ID: "rule", Name: "Local", ListenHost: "127.0.0.1", LocalPort: 15432, TargetHost: "127.0.0.1", TargetPort: 5432}
	if err := a.SaveForward(ctx, saved.Endpoint, nil, &rule); err != nil {
		t.Fatal(err)
	}
	group := a.NewTerminalGroup(saved.Endpoint)
	firstCtx, closePane := context.WithCancel(ctx)
	defer closePane()
	first, err := group.Open(firstCtx, TerminalOptions{Columns: 100, Rows: 40})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if cols, rows := first.Stream().Size(); cols != 100 || rows != 40 {
		t.Fatalf("initial terminal size = %dx%d", cols, rows)
	}
	if err := first.Stream().Resize(90, 30); err != nil {
		t.Fatal(err)
	}
	if rows := a.ForwardSnapshots(group.ID()); len(rows) != 1 || !rows[0].Saved || rows[0].Rule != rule {
		t.Fatalf("missing saved forward: %+v", rows)
	}
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)
	input := ForwardInput{Name: "Busy", Listen: "127.0.0.1", Port: port, Target: "127.0.0.1", TargetPort: "443"}
	applied, startErr := a.ApplyForward(ctx, ForwardChange{Endpoint: saved.Endpoint, GroupID: group.ID(), Input: &input, Save: true})
	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}
	rows := a.ForwardSnapshots(group.ID())
	if !applied || startErr == nil || len(rows) != 2 || rows[1].StartError.Empty() || !rows[1].Saved {
		t.Fatalf("listener failure lost the saved rule: applied=%v error=%v rows=%+v", applied, startErr, rows)
	}
	if err := a.StartForward(group.ID(), rows[1].Rule, true); err != nil {
		t.Fatal(err)
	}
	rows = a.ForwardSnapshots(group.ID())
	if len(rows) != 2 || rows[1].Status != ForwardListening || !rows[1].StartError.Empty() || len(a.SavedForwardRules(saved.Endpoint)) != 2 {
		t.Fatal("retry did not start the original row")
	}
	if applied, err := a.ApplyForward(ctx, ForwardChange{Endpoint: saved.Endpoint, GroupID: group.ID(), Previous: &rows[1]}); err != nil || !applied {
		t.Fatalf("remove: %v, %v", applied, err)
	}
	if len(a.ForwardSnapshots(group.ID())) != 1 || len(a.SavedForwardRules(saved.Endpoint)) != 1 {
		t.Fatal("deleted forward remained in the running or saved rules")
	}

	second, err := group.Open(ctx, TerminalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if first.handle.Services() != second.handle.Services() {
		t.Fatal("split opened a different transport")
	}
	waitForCondition(t, 3*time.Second, func() bool {
		snap, ok := second.MonitorSnapshot()
		return ok && !snap.ErrorText.Empty()
	})
	same, _, _ := a.ReconnectTerminal(ctx, group, saved.Endpoint, false)
	if same != group {
		t.Fatal("unchanged reconnect did not reuse the group")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			_ = first.Stream()
			_ = first.Active()
		}
	}()
	closePane()
	waitForCondition(t, 3*time.Second, func() bool { return !first.Active() })
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	if first.Active() || !second.Active() {
		t.Fatal("closing one pane affected the sibling")
	}
	if _, ok := second.MonitorSnapshot(); !ok {
		t.Fatal("monitor stopped with a pane still connected")
	}
	in.ID = saved.ID
	in.CreateGroup = false
	in.PasswordChanged = false
	in.Password = ""
	in.KeepAlive = "60"
	if _, err := a.SaveSite(ctx, in, nil); err != nil {
		t.Fatal(err)
	}
	changed, ep, id := a.ReconnectTerminal(ctx, group, saved.Endpoint, false)
	if changed == group || ep.SSH.KeepAlive != 60 || id != saved.ID || !second.Active() {
		t.Fatal("reconnect did not isolate a changed connection plan")
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 3*time.Second, func() bool { _, ok := a.monitor.Snapshot(group.monitorKey()); return !ok })
}
