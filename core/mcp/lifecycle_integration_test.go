package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	mcpapp "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func bootHeadlessApp(t *testing.T, caps app.Capabilities, profile app.RuntimeProfile) *app.App {
	t.Helper()
	a := app.New(caps, profile)
	if err := a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestHeadlessMCPFollowsAppLifecycle(t *testing.T) {
	ctx := t.Context()
	const password = "lifecycle-passphrase"
	var failTransferSave, stoppedAtSave atomic.Bool
	transferSaveErr := errors.New("test transfer save failure")
	var ctrl *mcpapp.Controller
	dir := t.TempDir()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(mcpapp.Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30})
	if err != nil {
		t.Fatal(err)
	}
	seed := bootHeadlessApp(t, app.Capabilities{DataDir: dir}, app.DesktopProfile())
	if err := seed.Store().MCPConfigure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	a := bootHeadlessApp(t, app.Capabilities{
		DataDir: dir,
		TransferOptions: &transfer.Options{OnPersist: func(context.Context, transfer.PersistPayload) error {
			if failTransferSave.Load() {
				_, running, _, _ := ctrl.Service().Status()
				stoppedAtSave.Store(!running)
				return transferSaveErr
			}
			return nil
		}},
	}, app.DesktopProfile())
	ctrl, err = mcpapp.New(a, NewServer, mcpapp.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })
	_, secret, err := ctrl.CreateKey(ctx, store.MCPKey{Name: "headless lifecycle"})
	if err != nil {
		t.Fatal(err)
	}

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	request := func() (*http.Response, error) {
		t.Helper()
		const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(initialize))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		return client.Do(req)
	}
	requireServing := func() {
		t.Helper()
		if !a.BusinessReady() || !ctrl.StatusSnapshot().Accepting {
			t.Fatalf("phase=%s MCP=%+v", a.Phase(), ctrl.StatusSnapshot())
		}
		resp, err := request()
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "serverInfo") {
			t.Fatalf("MCP initialization: status=%d body=%s err=%v", resp.StatusCode, body, err)
		}
	}
	requireStopped := func() {
		t.Helper()
		if state := ctrl.StatusSnapshot(); state.Running || state.Accepting {
			t.Fatalf("MCP still running: %+v", state)
		}
		if resp, err := request(); err == nil {
			resp.Body.Close()
			t.Fatalf("MCP listener still answered: status=%d", resp.StatusCode)
		}
	}
	requireServing()

	if err := a.ChangeVaultProtection(ctx, catalog.ProtectionChangeRequest{
		Kind: catalog.ProtectionEnable, New: password, Confirm: password,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.LockVault(ctx); err != nil {
		t.Fatal(err)
	}
	requireStopped()
	const unavailable = "messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain"
	if _, err := a.Conn().OpenShell(ctx, conn.ScopeTerminal, conn.EndpointSpec{}, conn.PTYOptions{}); !errcode.IsCode(err, unavailable) {
		t.Fatalf("OpenShell while locked: %v", err)
	}
	if _, err := a.Transfer().Enqueue(transfer.EnqueueRequest{}); !errcode.IsCode(err, unavailable) {
		t.Fatalf("Enqueue while locked: %v", err)
	}
	if err := a.Transfer().Resume(1, transfer.OwnerDesktop); !errcode.IsCode(err, unavailable) {
		t.Fatalf("Resume while locked: %v", err)
	}
	if err := a.UnlockVault(ctx, []byte(password)); err != nil {
		t.Fatal(err)
	}
	requireServing()

	stage, err := os.MkdirTemp(dir, ".migration-staging-")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.StageMigration(ctx, stage); err != nil {
		t.Fatal(err)
	}
	requireStopped()
	if err := a.CancelMigration(); err != nil {
		t.Fatal(err)
	}
	requireServing()

	started := ctrl.StatusSnapshot().StartedAt
	a.SetWorkspaceSnapshot(func() workspace.Snapshot {
		return workspace.Snapshot{Version: -1}
	})
	if err := a.PrepareQuit(ctx); err == nil {
		t.Fatal("quit accepted unsavable workspace")
	}
	requireServing()
	if got := ctrl.StatusSnapshot().StartedAt; !got.Equal(started) {
		t.Fatal("early quit failure restarted the still-running listener")
	}
	a.SetWorkspaceSnapshot(nil)

	failTransferSave.Store(true)
	if err := a.PrepareQuit(ctx); !errors.Is(err, transferSaveErr) {
		t.Fatalf("quit should fail during transfer save: %v", err)
	}
	if !stoppedAtSave.Load() {
		t.Fatal("save failed before the listener stopped")
	}
	requireServing()
	if got := ctrl.StatusSnapshot().StartedAt; !got.After(started) {
		t.Fatal("late quit failure did not restart the MCP listener")
	}

	if err := ctrl.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.PrepareQuit(ctx); !errors.Is(err, transferSaveErr) {
		t.Fatalf("second quit should also fail during transfer save: %v", err)
	}
	if !a.BusinessReady() {
		t.Fatal("failed quit did not restore application readiness")
	}
	requireStopped()

	failTransferSave.Store(false)
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("retry quit: %v", err)
	}
	requireStopped()
}

func TestPrepareQuitSucceedsWithStalledAndPreconnectedMCPClients(t *testing.T) {
	origGrace := mcpGracefulShutdownTimeout
	mcpGracefulShutdownTimeout = 50 * time.Millisecond
	t.Cleanup(func() { mcpGracefulShutdownTimeout = origGrace })

	ctx := t.Context()
	dir := t.TempDir()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	a := bootHeadlessApp(t, app.Capabilities{DataDir: dir}, app.DesktopProfile())
	ctrl, err := mcpapp.New(a, NewServer, mcpapp.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })

	if err := ctrl.Configure(ctx, mcpapp.Config{
		Enabled:       true,
		Host:          "127.0.0.1",
		Port:          port,
		RetentionDays: 30,
	}); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	_, secret, err := ctrl.CreateKey(ctx, store.MCPKey{Name: "quit-stalled-client"})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}

	preConn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial pre-connected socket: %v", err)
	}
	t.Cleanup(func() { _ = preConn.Close() })

	stalledConn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial stalled request socket: %v", err)
	}
	t.Cleanup(func() { _ = stalledConn.Close() })
	_ = stalledConn.SetDeadline(time.Now().Add(5 * time.Second))
	req := fmt.Sprintf(
		"POST /mcp HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nAccept: application/json, text/event-stream\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: 32\r\n\r\n",
		addr, secret,
	)
	if _, err := stalledConn.Write([]byte(req)); err != nil {
		t.Fatalf("write partial request: %v", err)
	}
	line, err := bufio.NewReader(stalledConn).ReadString('\n')
	if err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("expected 100 Continue, got %q (%v)", line, err)
	}

	quitCtx, quitCancel := context.WithTimeout(ctx, 5*time.Second)
	defer quitCancel()
	if err := a.PrepareQuit(quitCtx); err != nil {
		t.Fatalf("PrepareQuit failed with stalled/pre-connected MCP clients: %v", err)
	}
	if st := ctrl.StatusSnapshot(); st.Running || st.Accepting {
		t.Fatalf("MCP still active after PrepareQuit: %+v", st)
	}
	if db, err := store.Open(ctx, filepath.Join(dir, app.DatabaseFilename)); err != nil {
		t.Fatalf("database lock not released after PrepareQuit: %v", err)
	} else {
		_ = db.Close()
	}
}
