package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/fileclient"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/profile"
	"github.com/zeroy1024/Burrow/internal/store"
	coretransfer "github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

func bootCoreForMCPTest(t *testing.T) (*app, *mcpctrl.Controller) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	a := &app{ctx: ctx, dataDirectory: dir}
	core := a.initCoreApp(dir)
	if err := core.Boot(ctx); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	if !core.BusinessReady() {
		if err := core.Catalog().InitVault(ctx, nil, nil); err != nil {
			t.Fatalf("InitVault: %v", err)
		}
		core.SetPhase(coreapp.PhaseReady)
	}
	a.store = core.Store()
	a.vault = core.Vault()
	a.security.status = "ready"
	a.security.ready = true
	a.security.initialized = true

	ctrl, err := mcpctrl.New(core, mcpctrl.Options{
		InteractiveApproverAttached: false,
	})
	if err != nil {
		_ = core.Close()
		t.Fatalf("mcpctrl.New: %v", err)
	}
	a.mcpCtrl = ctrl
	t.Cleanup(func() {
		_ = ctrl.Close()
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
		}
		_ = core.Close()
	})
	return a, ctrl
}

func TestAgentActivityQueueCoalescesOutputAndPreservesOrder(t *testing.T) {
	var dirty atomic.Int32
	activity := mcpctrl.NewActivityStore(mcpctrl.ActivityLimits{
		MinOutputInterval: 40 * time.Millisecond,
	}, func() {
		dirty.Add(1)
	})
	defer activity.Close()

	now := time.Now()
	conn := mcpserver.Connection{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityStarted, OperationID: "op1", KeyID: "k1", KeyName: "agent", Connection: conn, Tool: "ssh_exec", Command: "echo hi", At: now})
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("hel"), At: now})
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("lo\n"), At: now})
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: true, Data: []byte("err\n"), At: now})
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityFinished, OperationID: "op1", KeyID: "k1", Connection: conn, Status: "completed", At: now})

	snap := activity.ActivitySnapshot()
	if len(snap.Sessions) != 1 || len(snap.Sessions[0].Operations) != 1 {
		t.Fatalf("unexpected activity snapshot sessions=%d", len(snap.Sessions))
	}
	op := snap.Sessions[0].Operations[0]
	if len(op.Lines) != 2 || op.Lines[0].Text != "hello" || op.Lines[0].Stderr || op.Lines[1].Text != "err" || !op.Lines[1].Stderr {
		t.Fatalf("unexpected coalesced lines: %+v", op.Lines)
	}
	if op.Running || len(op.Results) != 1 || op.Results[0].Status != "completed" {
		t.Fatalf("unexpected operation result: running=%v results=%+v", op.Running, op.Results)
	}

	// Verify incremental desktop view sync projects lines and results cleanly.
	a := &app{}
	a.syncMCPActivitySnapshot(snap, activity)
	view := a.agents[snap.Sessions[0].ID]
	if view == nil || len(view.blocks) != 1 {
		t.Fatalf("desktop agents not synced: %+v", a.agents)
	}
	block := view.blocks[0]
	if len(block.lines) != 2 || len(block.lines[0]) == 0 || block.lines[0][0].Text != "hello" || len(block.lines[1]) == 0 || block.lines[1][0].Text != "err" {
		t.Fatalf("desktop block lines mismatch: %+v", block.lines)
	}
	if len(block.results) != 1 || block.results[0].status != "completed" {
		t.Fatalf("desktop block results mismatch: %+v", block.results)
	}
}

func TestAgentActivityQueueThrottlesOutputBurstsAndFlushesLifecycleImmediately(t *testing.T) {
	dirtyCh := make(chan struct{}, 16)
	activity := mcpctrl.NewActivityStore(mcpctrl.ActivityLimits{
		MinOutputInterval: 40 * time.Millisecond,
	}, func() {
		select {
		case dirtyCh <- struct{}{}:
		default:
		}
	})
	defer activity.Close()

	drainDirty := func() {
		for {
			select {
			case <-dirtyCh:
			default:
				return
			}
		}
	}

	now := time.Now()
	conn := mcpserver.Connection{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityStarted, OperationID: "op1", KeyID: "k1", Connection: conn, Tool: "ssh_exec", Command: "stream", At: now})
	drainDirty()

	// Rapid subsequent output chunks coalesce behind MinOutputInterval without immediate flush.
	for range 5 {
		activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Data: []byte("x"), At: now})
	}
	select {
	case <-dirtyCh:
		t.Fatal("throttled output burst flushed immediately instead of pacing")
	default:
	}

	// ActivityFinished bypasses output throttle and flushes both coalesced output and finish immediately.
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityFinished, OperationID: "op1", KeyID: "k1", Connection: conn, Status: "completed", At: now})
	select {
	case <-dirtyCh:
	default:
		t.Fatal("ActivityFinished did not cancel throttle and flush immediately")
	}
	snap := activity.ActivitySnapshot()
	op := snap.Sessions[0].Operations[0]
	if len(op.Lines) != 1 || op.Lines[0].Text != "xxxxx" || op.Running {
		t.Fatalf("unexpected op after urgent finish: lines=%+v running=%v", op.Lines, op.Running)
	}

	// Output burst without finish flushes automatically once MinOutputInterval elapses.
	drainDirty()
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityStarted, OperationID: "op2", KeyID: "k1", Connection: conn, Tool: "ssh_exec", Command: "tail", At: now})
	drainDirty()
	activity.Push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op2", KeyID: "k1", Connection: conn, Data: []byte("delayed\n"), At: now})
	select {
	case <-dirtyCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("delayed output timer never fired")
	}
	snap = activity.ActivitySnapshot()
	if len(snap.Sessions[0].Operations) != 2 || len(snap.Sessions[0].Operations[1].Lines) != 1 || snap.Sessions[0].Operations[1].Lines[0].Text != "delayed" {
		t.Fatalf("delayed output not applied: %+v", snap.Sessions[0].Operations)
	}
}

func TestValidateMigrationMCPRejectsCorruptRecords(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	a := &app{ctx: ctx}

	// Valid baseline passes both headless validator and desktop preflight wrapper.
	cfgBytes, _ := json.Marshal(mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30})
	if err := db.SaveSetting(ctx, "mcp", cfgBytes); err != nil {
		t.Fatal(err)
	}
	if err := mcpctrl.ValidateMigration(ctx, db); err != nil {
		t.Fatalf("valid MCP config rejected: %v", err)
	}
	if err := a.validateMigrationRecords(db); err != nil {
		t.Fatalf("validateMigrationRecords rejected valid DB: %v", err)
	}

	// Corrupt settings['mcp'] port is rejected.
	badCfg, _ := json.Marshal(mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: 0, RetentionDays: 30})
	if err := db.SaveSetting(ctx, "mcp", badCfg); err != nil {
		t.Fatal(err)
	}
	if err := mcpctrl.ValidateMigration(ctx, db); err == nil {
		t.Fatal("accepted invalid MCP port in migration")
	}
	if err := a.validateMigrationRecords(db); err == nil {
		t.Fatal("validateMigrationRecords accepted invalid MCP port")
	}
	if err := db.SaveSetting(ctx, "mcp", cfgBytes); err != nil {
		t.Fatal(err)
	}

	// Corrupt mcp_keys relative directory is rejected.
	if err := db.MCPCreateKey(ctx, store.MCPKey{
		ID: "k1", Name: "key", Prefix: "brw_mcp_k1", State: "active",
		Digest: make([]byte, 32), UploadDirs: []string{"relative/path"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mcpctrl.ValidateMigration(ctx, db); err == nil {
		t.Fatal("accepted non-absolute upload dir in migration mcp_keys")
	}
	if err := a.validateMigrationRecords(db); err == nil {
		t.Fatal("validateMigrationRecords accepted non-absolute upload dir")
	}
}

func TestMCPEnqueueChecksSourcePolicyBeforeLstat(t *testing.T) {
	ctx := t.Context()
	a, ctrl := bootCoreForMCPTest(t)
	db := a.store

	uploadRoot := t.TempDir()
	secretFile := filepath.Join(uploadRoot, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("secret-payload"), 0600); err != nil {
		t.Fatal(err)
	}
	missingProtected := filepath.Join(uploadRoot, "missing-secret.txt")

	if err := db.MCPSavePolicy(ctx, store.MCPPolicy{
		ID: "p1", Name: "block-local-read", Category: "files", Enabled: true, AllConnections: true, AllKeys: true, Version: 1,
		FileRules: []store.MCPFileRule{
			{Side: "local", Kind: "file", Path: secretFile, DeniedActions: map[string]bool{"read": true}},
			{Side: "local", Kind: "file", Path: missingProtected, DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	key := store.MCPKey{ID: "k1", UploadDirs: []string{uploadRoot}}
	conn := mcpserver.Connection{ID: "c1", Protocol: "sftp"}

	// Protected existing file must fail with intercepted (not expose size or enqueue).
	if _, err := ctrl.Backend().Enqueue(ctx, mcpserver.TransferRequest{
		Connection: conn, Key: key, LocalPath: secretFile, RemotePath: "/dst.txt", Conflict: "error",
	}); err == nil {
		t.Fatal("Enqueue allowed protected existing file")
	} else {
		var failure *mcpserver.Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("Enqueue(existing protected) = %v, want intercepted", err)
		}
	}

	// Protected missing file must fail with intercepted rather than leaking ErrNotExist.
	if _, err := ctrl.Backend().Enqueue(ctx, mcpserver.TransferRequest{
		Connection: conn, Key: key, LocalPath: missingProtected, RemotePath: "/dst.txt", Conflict: "error",
	}); err == nil {
		t.Fatal("Enqueue allowed protected missing file")
	} else {
		var failure *mcpserver.Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("Enqueue(missing protected) = %v, want intercepted (not ErrNotExist)", err)
		}
	}
}

func TestRemoveSecretFileDeletesWithoutTrash(t *testing.T) {
	secretPath := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(secretPath, []byte("private-key-material"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeSecretFile(secretPath); err != nil {
		t.Fatalf("removeSecretFile: %v", err)
	}
	if _, err := os.Stat(secretPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("secret file still exists after removeSecretFile: %v", err)
	}
}

type mcpPolicyStubClient struct {
	fileclient.Client
	statCalls    int
	resolveCalls int
}

func (c *mcpPolicyStubClient) Stat(_ context.Context, p string) (fileclient.Entry, error) {
	c.statCalls++
	if path.Clean(p) == "/srv" {
		return fileclient.Entry{Name: "srv", Directory: true, Mode: fs.ModeDir | 0755, ModeKnown: true}, nil
	}
	return fileclient.Entry{Name: path.Base(p), Size: 4, Mode: 0644, ModeKnown: true}, nil
}

func (c *mcpPolicyStubClient) ResolveCanonicalDirectory(_ context.Context, p string) (string, error) {
	c.resolveCalls++
	return path.Clean(p), nil
}

func TestMCPCaptureConnectionsCapabilitiesAndPolicy(t *testing.T) {
	ctx := t.Context()
	a, ctrl := bootCoreForMCPTest(t)
	db := a.store
	svc := ctrl.Service()

	if err := db.MCPSavePolicy(ctx, store.MCPPolicy{
		ID: "p1", Name: "protect-secret", Category: "files", Enabled: true, AllConnections: true, AllKeys: true, Version: 1,
		FileRules: []store.MCPFileRule{
			{Side: "remote", Kind: "file", Path: "/srv/secret.txt", DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	a.hosts = []host{
		{name: "ssh-lin", protocol: "ssh", address: "10.0.0.1", port: 22, user: "u",
			session: sessionConfig{ID: "ssh-lin", Auth: "agent", SSH: &sshOptions{Platform: "linux"}}},
		{name: "ssh-mac", protocol: "ssh", address: "10.0.0.2", port: 22, user: "u",
			session: sessionConfig{ID: "ssh-mac", Auth: "agent", SSH: &sshOptions{Platform: "darwin"}}},
		{name: "ssh-unk", protocol: "ssh", address: "10.0.0.3", port: 22, user: "u",
			session: sessionConfig{ID: "ssh-unk", Auth: "agent"}},
		{name: "sftp-only", protocol: "sftp", address: "10.0.0.4", port: 22, user: "u",
			session: sessionConfig{ID: "sftp-only", Auth: "agent"}},
		{name: "ftp-plain", protocol: "ftp", address: "10.0.0.5", port: 21, user: "u",
			session: sessionConfig{ID: "ftp-plain", Auth: "password"}},
		{name: "ftps-tls", protocol: "ftp", address: "10.0.0.6", port: 21, user: "u",
			session: sessionConfig{ID: "ftps-tls", Auth: "password", Files: &fileOptions{FTPTLS: "explicit", FTPMode: "passive", Encoding: "UTF-8"}}},
	}
	a.groups = []*hostGroup{
		{id: 0, name: "SSH", scope: sectionSSH, hosts: []hostID{"ssh-lin", "ssh-mac", "ssh-unk"}},
		{id: 1, name: "Files", scope: sectionFiles, hosts: []hostID{"sftp-only", "ftp-plain", "ftps-tls"}},
	}
	a.rebuildHostIndex()
	if err := a.saveCatalog(); err != nil {
		t.Fatalf("saveCatalog: %v", err)
	}
	a.syncCoreCatalogFromStore(ctx)

	conns, err := ctrl.Backend().Connections(ctx)
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	byID := make(map[string]mcpserver.Connection, len(conns))
	for _, c := range conns {
		byID[c.ID] = c
	}

	wantCanonical := map[string]bool{
		"ssh-lin":   true,
		"ssh-mac":   true,
		"ssh-unk":   true,
		"sftp-only": true,
		"ftp-plain": false,
		"ftps-tls":  false,
	}
	for id, want := range wantCanonical {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("missing connection %q", id)
		}
		if c.CanonicalPaths == nil || *c.CanonicalPaths != want {
			t.Fatalf("%s CanonicalPaths = %v, want %v", id, c.CanonicalPaths, want)
		}
		if c.CaseSensitive != nil {
			t.Fatalf("%s CaseSensitive = %v, want nil (unprobed)", id, *c.CaseSensitive)
		}
	}
	if byID["ftps-tls"].Protocol != "ftps" {
		t.Fatalf("ftps-tls Protocol = %q, want ftps", byID["ftps-tls"].Protocol)
	}

	// FTP/FTPS must fail closed with path_unverifiable before probing remote Stat/ResolveCanonicalDirectory.
	for _, id := range []string{"ftp-plain", "ftps-tls"} {
		stub := &mcpPolicyStubClient{}
		err := svc.CheckFileForConnection(ctx, "k1", byID[id], "remote", "/srv/public.txt", "read", stub)
		var failure *mcpserver.Failure
		if !errors.As(err, &failure) || failure.Code != "path_unverifiable" {
			t.Fatalf("%s CheckFileForConnection = %v, want path_unverifiable", id, err)
		}
		if stub.statCalls != 0 || stub.resolveCalls != 0 {
			t.Fatalf("%s probed remote client despite CanonicalPaths=false: stat=%d resolve=%d", id, stub.statCalls, stub.resolveCalls)
		}
	}

	// Unprobed SSH, macOS SSH, and standalone SFTP keep conservative case-folding.
	for _, id := range []string{"ssh-unk", "ssh-mac", "sftp-only"} {
		stub := &mcpPolicyStubClient{}
		err := svc.CheckFileForConnection(ctx, "k1", byID[id], "remote", "/srv/SECRET.txt", "read", stub)
		var failure *mcpserver.Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("%s CheckFileForConnection(/srv/SECRET.txt) = %v, want intercepted", id, err)
		}
	}

	// Confirmed Linux SSH preserves case-sensitive matching.
	linStub := &mcpPolicyStubClient{}
	if err := svc.CheckFileForConnection(ctx, "k1", byID["ssh-lin"], "remote", "/srv/SECRET.txt", "read", linStub); err != nil {
		t.Fatalf("ssh-lin CheckFileForConnection(/srv/SECRET.txt) = %v, want nil", err)
	}
	err = svc.CheckFileForConnection(ctx, "k1", byID["ssh-lin"], "remote", "/srv/secret.txt", "read", linStub)
	var failure *mcpserver.Failure
	if !errors.As(err, &failure) || failure.Code != "intercepted" {
		t.Fatalf("ssh-lin CheckFileForConnection(/srv/secret.txt) = %v, want intercepted", err)
	}
}

func TestMCPApprovalModalFlow(t *testing.T) {
	ctx := t.Context()
	a, ctrl := bootCoreForMCPTest(t)

	a.syncMCPApproverAttached(true)
	if !ctrl.Approvals().InteractiveApproverAttached() {
		t.Fatal("interactive approver was not attached")
	}

	req := mcpserver.CommandApprovalRequest{
		OperationID: "op-approve",
		KeyID:       "k1",
		KeyName:     "Claude",
		Connection:  mcpserver.Connection{ID: "c1", Name: "prod-1", Protocol: "ssh", Host: "10.0.0.9", Port: 22, User: "ops"},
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
	a.syncMCPPendingApprovals()
	if !a.hasMCPApprovalModal() {
		t.Fatal("expected pending MCP approval modal")
	}

	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		a.mcpApprovalDialog(c)
	}, 640, 480)
	view.Frame()
	if _, ok := view.Find("ops@10.0.0.9:22"); !ok {
		t.Fatal("approval dialog did not display target endpoint")
	}

	id := a.mcp.pendingApprovals[0].ID
	a.approveMCPApproval(id)
	if err := <-errCh; err != nil {
		t.Fatalf("approved request returned error: %v", err)
	}
	if a.hasMCPApprovalModal() {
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
	a.syncMCPPendingApprovals()
	a.denyMCPApproval(a.mcp.pendingApprovals[0].ID)
	if err := <-errCh; !errors.Is(err, mcpctrl.ErrApprovalDenied) {
		t.Fatalf("denied request returned %v, want ErrApprovalDenied", err)
	}
	if a.hasMCPApprovalModal() {
		t.Fatal("approval modal remained open after deny")
	}
}

func TestMergeTransferQueuesPreservesDesktopAndMCPRows(t *testing.T) {
	localDir := t.TempDir()
	localA := filepath.Join(localDir, "a.txt")
	localB := filepath.Join(localDir, "b.txt")
	ftpEndpoint := profile.Endpoint{
		ID:       "site-1",
		Name:     "FTP",
		Protocol: "ftp",
		Host:     "10.0.0.5",
		Port:     21,
		User:     "u",
		Auth:     "password",
	}
	mcpSnap := &storedTransferQueue{
		Version:     4,
		NextID:      1,
		NextBatchID: 1,
		Batches:     []storedTransferBatch{{ID: 1, Policy: 1}},
		Sessions:    []storedTransferSession{{ID: 1, Session: workspace.Session{ProfileID: "site-1", Endpoint: ftpEndpoint}}},
		Tasks: []storedTransferTask{{
			ID:         1,
			Batch:      1,
			Session:    1,
			Entry:      fileclient.Entry{Name: "a.txt", Size: 10},
			State:      coretransfer.Queued,
			Policy:     1,
			SourcePath: localA,
			TargetPath: "/dst",
			Name:       "a.txt",
			MCP: &coretransfer.MCPOwner{
				OperationID:  "op-1",
				KeyID:        "k1",
				ConnectionID: "site-1",
				Identity:     "id-1",
				LocalRoot:    localDir,
				CreatedAt:    time.Now().UTC(),
			},
		}},
	}
	desktopSnap := &storedTransferQueue{
		Version:     4,
		NextID:      10001,
		NextBatchID: 1,
		Batches:     []storedTransferBatch{{ID: 1, Policy: 2}},
		Sessions:    []storedTransferSession{{ID: 1, Session: workspace.Session{ProfileID: "site-1", Endpoint: ftpEndpoint}}},
		Tasks: []storedTransferTask{{
			ID:         10001,
			Batch:      1,
			Session:    1,
			Entry:      fileclient.Entry{Name: "b.txt", Size: 20},
			State:      coretransfer.Paused,
			Policy:     2,
			SourcePath: localB,
			TargetPath: "/dst",
			Name:       "b.txt",
		}},
	}

	merged, preserve := mergeTransferQueues(mcpSnap, map[int]bool{1: true}, desktopSnap, map[int]bool{10001: true})
	if err := merged.Validate(); err != nil {
		t.Fatalf("merged snapshot failed validation: %v", err)
	}
	if len(merged.Tasks) != 2 || len(merged.Batches) != 2 || len(merged.Sessions) != 2 {
		t.Fatalf("unexpected merged counts: tasks=%d batches=%d sessions=%d", len(merged.Tasks), len(merged.Batches), len(merged.Sessions))
	}
	if !preserve[1] || !preserve[10001] {
		t.Fatalf("preserve flags lost: %+v", preserve)
	}
}
