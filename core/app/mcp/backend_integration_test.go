package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/core/internal/service/catalog"
	svctransfer "github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func bootCoreForIntegrationTest(t *testing.T) (*coreapp.App, *Controller) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	core := coreapp.New(coreapp.Capabilities{
		DataDir:          dir,
		EnableMCP:        true,
		AppVersion:       "dev",
		SupportedLocales: []string{"zh-Hans", "en"},
	}, coreapp.DesktopProfile())
	if err := core.Boot(ctx); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	if !core.BusinessReady() {
		t.Fatalf("core is not ready after Boot: %s", core.Phase())
	}

	ctrl, err := New(core, newTestServer, Options{
		InteractiveApproverAttached: false,
	})
	if err != nil {
		_ = core.Close()
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() {
		_ = ctrl.Close()
		_ = core.Close()
	})
	return core, ctrl
}

func TestAgentActivityQueueCoalescesOutputAndPreservesOrder(t *testing.T) {
	var dirty atomic.Int32
	activity := NewActivityStore(ActivityLimits{
		MinOutputInterval: 40 * time.Millisecond,
	}, func() {
		dirty.Add(1)
	})
	defer activity.Close()

	now := time.Now()
	conn := ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	activity.Push(Activity{Phase: ActivityStarted, OperationID: "op1", KeyID: "k1", KeyName: "agent", Connection: conn, Tool: "ssh_exec", Command: "echo hi", At: now})
	activity.Push(Activity{Phase: ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("hel"), At: now})
	activity.Push(Activity{Phase: ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: false, Data: []byte("lo\n"), At: now})
	activity.Push(Activity{Phase: ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Stderr: true, Data: []byte("err\n"), At: now})
	activity.Push(Activity{Phase: ActivityFinished, OperationID: "op1", KeyID: "k1", Connection: conn, Status: "completed", At: now})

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
}

func TestAgentActivityQueueThrottlesOutputBurstsAndFlushesLifecycleImmediately(t *testing.T) {
	dirtyCh := make(chan struct{}, 16)
	activity := NewActivityStore(ActivityLimits{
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
	conn := ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	activity.Push(Activity{Phase: ActivityStarted, OperationID: "op1", KeyID: "k1", Connection: conn, Tool: "ssh_exec", Command: "stream", At: now})
	drainDirty()

	for range 5 {
		activity.Push(Activity{Phase: ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: conn, Data: []byte("x"), At: now})
	}
	select {
	case <-dirtyCh:
		t.Fatal("throttled output burst flushed immediately instead of pacing")
	default:
	}

	activity.Push(Activity{Phase: ActivityFinished, OperationID: "op1", KeyID: "k1", Connection: conn, Status: "completed", At: now})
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

	drainDirty()
	activity.Push(Activity{Phase: ActivityStarted, OperationID: "op2", KeyID: "k1", Connection: conn, Tool: "ssh_exec", Command: "tail", At: now})
	drainDirty()
	activity.Push(Activity{Phase: ActivityOutput, OperationID: "op2", KeyID: "k1", Connection: conn, Data: []byte("delayed\n"), At: now})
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

func TestAgentActivityStoppedTimerCannotFlushNewerBatch(t *testing.T) {
	activity := NewActivityStore(ActivityLimits{MinOutputInterval: time.Hour}, nil)
	defer activity.Close()
	connection := ConnectionInfo{ID: "host", Protocol: "ssh"}
	now := time.Now()
	event := func(operation string, phase ActivityPhase, data string) Activity {
		return Activity{
			OperationID: operation, Phase: phase, KeyID: "key", Connection: connection,
			Tool: "ssh_exec", Data: []byte(data), At: now, Status: "completed",
		}
	}
	activity.Push(event("before", ActivityStarted, ""))
	activity.Push(event("before", ActivityOutput, "first"))
	stoppedGeneration := activity.timerGeneration
	activity.Record(event("before", ActivityFinished, ""))
	activity.Push(event("after", ActivityStarted, ""))
	activity.Push(event("after", ActivityOutput, "second\n"))
	newGeneration := activity.timerGeneration
	beforeStaleFlush := activity.Rev()

	// A timer callback may already be queued when Record stops the timer.
	activity.flushFromTimer(stoppedGeneration)
	if activity.Rev() != beforeStaleFlush {
		t.Fatal("a stopped timer flushed the newer operation's pending output")
	}
	activity.flushFromTimer(newGeneration)
	activity.Record(event("after", ActivityFinished, ""))
	ops := activity.ActivitySnapshot().Sessions[0].Operations
	if len(ops) != 2 {
		t.Fatalf("operations = %d, want 2", len(ops))
	}
	for i, want := range []string{"first", "second"} {
		if len(ops[i].Lines) != 1 || ops[i].Lines[0].Text != want || ops[i].Running {
			t.Fatalf("operation %d = %+v, want completed with output %q", i, ops[i], want)
		}
	}
}

func TestValidateMigrationMCPRejectsCorruptRecords(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	validateAll := func() error {
		return coreapp.ValidateDatabase(ctx, db, svccatalog.Options{SupportedLocales: []string{"zh-Hans", "en"}}, ValidateMigration)
	}

	cfgBytes, _ := json.Marshal(Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30})
	if err := db.SaveSetting(ctx, "mcp", cfgBytes); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMigration(ctx, db); err != nil {
		t.Fatalf("valid MCP config rejected: %v", err)
	}
	if err := validateAll(); err != nil {
		t.Fatalf("ValidateDatabase rejected valid DB: %v", err)
	}

	badCfg, _ := json.Marshal(Config{Enabled: true, Host: "127.0.0.1", Port: 0, RetentionDays: 30})
	if err := db.SaveSetting(ctx, "mcp", badCfg); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMigration(ctx, db); err == nil {
		t.Fatal("accepted invalid MCP port in migration")
	}
	if err := validateAll(); err == nil {
		t.Fatal("ValidateDatabase accepted invalid MCP port")
	}
	if err := db.SaveSetting(ctx, "mcp", cfgBytes); err != nil {
		t.Fatal(err)
	}

	if err := db.MCPCreateKey(ctx, store.MCPKey{
		ID: "k1", Name: "key", Prefix: "brw_mcp_k1", State: "active",
		Digest: make([]byte, 32), UploadDirs: []string{"relative/path"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMigration(ctx, db); err == nil {
		t.Fatal("accepted non-absolute upload dir in migration mcp_keys")
	}
	if err := validateAll(); err == nil {
		t.Fatal("ValidateDatabase accepted non-absolute upload dir")
	}
}

func TestMCPEnqueueChecksSourcePolicyBeforeLstat(t *testing.T) {
	ctx := t.Context()
	core, ctrl := bootCoreForIntegrationTest(t)
	db := core.Store()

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
	conn := Connection{ConnectionInfo: ConnectionInfo{ID: "c1", Protocol: "sftp"}}

	if _, err := ctrl.Backend().Enqueue(ctx, TransferRequest{
		Connection: conn, Key: key, LocalPath: secretFile, RemotePath: "/dst.txt", Conflict: "error",
	}); err == nil {
		t.Fatal("Enqueue allowed protected existing file")
	} else {
		var failure *Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("Enqueue(existing protected) = %v, want intercepted", err)
		}
	}

	if _, err := ctrl.Backend().Enqueue(ctx, TransferRequest{
		Connection: conn, Key: key, LocalPath: missingProtected, RemotePath: "/dst.txt", Conflict: "error",
	}); err == nil {
		t.Fatal("Enqueue allowed protected missing file")
	} else {
		var failure *Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("Enqueue(missing protected) = %v, want intercepted (not ErrNotExist)", err)
		}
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
	core, ctrl := bootCoreForIntegrationTest(t)
	db := core.Store()
	svc := ctrl.Service()

	if err := db.MCPSavePolicy(ctx, store.MCPPolicy{
		ID: "p1", Name: "protect-secret", Category: "files", Enabled: true, AllConnections: true, AllKeys: true, Version: 1,
		FileRules: []store.MCPFileRule{
			{Side: "remote", Kind: "file", Path: "/srv/secret.txt", DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	sshGroup, err := core.Catalog().UpsertGroup(svccatalog.ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatal(err)
	}
	fileGroup, err := core.Catalog().UpsertGroup(svccatalog.ScopeFiles, "", "Files")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		ep    profile.Endpoint
		group string
	}{
		{profile.Endpoint{Name: "ssh-lin", Host: "10.0.0.1", Port: 22, User: "u",
			Config: profile.Config{ID: "ssh-lin", Auth: "agent", SSH: &profile.SSHOptions{Platform: "linux"}}}, sshGroup.ID},
		{profile.Endpoint{Name: "ssh-mac", Host: "10.0.0.2", Port: 22, User: "u",
			Config: profile.Config{ID: "ssh-mac", Auth: "agent", SSH: &profile.SSHOptions{Platform: "darwin"}}}, sshGroup.ID},
		{profile.Endpoint{Name: "ssh-unk", Host: "10.0.0.3", Port: 22, User: "u",
			Config: profile.Config{ID: "ssh-unk", Auth: "agent"}}, sshGroup.ID},
		{profile.Endpoint{Name: "sftp-only", Protocol: "sftp", Host: "10.0.0.4", Port: 22, User: "u",
			Config: profile.Config{ID: "sftp-only", Auth: "agent"}}, fileGroup.ID},
		{profile.Endpoint{Name: "ftp-plain", Protocol: "ftp", Host: "10.0.0.5", Port: 21, User: "u",
			Config: profile.Config{ID: "ftp-plain", Auth: "password"}}, fileGroup.ID},
		{profile.Endpoint{Name: "ftps-tls", Protocol: "ftp", Host: "10.0.0.6", Port: 21, User: "u",
			Config: profile.Config{ID: "ftps-tls", Auth: "password", Files: &profile.FileOptions{FTPTLS: "explicit", FTPMode: "passive", Encoding: "UTF-8"}}}, fileGroup.ID},
	} {
		if _, err := core.Catalog().UpsertHost(svccatalog.HostRecord{ID: item.ep.ID, Endpoint: item.ep}, item.group); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.SaveCatalogWithWorkspace(ctx, nil, nil); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}

	conns, err := ctrl.Backend().Connections(ctx)
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	byID := make(map[string]Connection, len(conns))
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

	for _, id := range []string{"ftp-plain", "ftps-tls"} {
		stub := &mcpPolicyStubClient{}
		err := svc.CheckFileForConnection(ctx, "k1", byID[id], "remote", "/srv/public.txt", "read", stub)
		var failure *Failure
		if !errors.As(err, &failure) || failure.Code != "path_unverifiable" {
			t.Fatalf("%s CheckFileForConnection = %v, want path_unverifiable", id, err)
		}
		if stub.statCalls != 0 || stub.resolveCalls != 0 {
			t.Fatalf("%s probed remote client despite CanonicalPaths=false: stat=%d resolve=%d", id, stub.statCalls, stub.resolveCalls)
		}
	}

	for _, id := range []string{"ssh-unk", "ssh-mac", "sftp-only"} {
		stub := &mcpPolicyStubClient{}
		err := svc.CheckFileForConnection(ctx, "k1", byID[id], "remote", "/srv/SECRET.txt", "read", stub)
		var failure *Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("%s CheckFileForConnection(/srv/SECRET.txt) = %v, want intercepted", id, err)
		}
	}

	linStub := &mcpPolicyStubClient{}
	if err := svc.CheckFileForConnection(ctx, "k1", byID["ssh-lin"], "remote", "/srv/SECRET.txt", "read", linStub); err != nil {
		t.Fatalf("ssh-lin CheckFileForConnection(/srv/SECRET.txt) = %v, want nil", err)
	}
	err = svc.CheckFileForConnection(ctx, "k1", byID["ssh-lin"], "remote", "/srv/secret.txt", "read", linStub)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "intercepted" {
		t.Fatalf("ssh-lin CheckFileForConnection(/srv/secret.txt) = %v, want intercepted", err)
	}
}

func TestUnifiedTransferQueuePreservesDesktopAndMCPRows(t *testing.T) {
	ctx := t.Context()
	core, _ := bootCoreForIntegrationTest(t)
	core.Transfer().SetMCPHooks(svctransfer.MCPHooks{
		MCPAccepting: func() bool { return true },
	})
	core.Transfer().OnBackground(ctx)

	localDir := t.TempDir()
	localA := filepath.Join(localDir, "a.txt")
	localB := filepath.Join(localDir, "b.txt")
	if err := core.Store().MCPCreateKey(ctx, store.MCPKey{
		ID: "k1", Name: "test-key", Prefix: "brw_mcp_k1", State: "active",
		Digest: make([]byte, 32), UploadDirs: []string{localDir},
	}); err != nil {
		t.Fatalf("MCPCreateKey: %v", err)
	}
	if err := core.Store().MCPBegin(ctx, store.MCPOperation{
		ID: "op-1", KeyID: "k1", KeyName: "test-key", ConnectionID: "site-1",
		Action: "files_upload", Status: "queued", StartedAt: time.Now().UTC(),
	}, nil); err != nil {
		t.Fatalf("MCPBegin: %v", err)
	}
	ftpEndpoint := profile.Endpoint{
		Config:   profile.Config{ID: "site-1", Auth: "password"},
		Name:     "FTP",
		Protocol: "ftp",
		Host:     "10.0.0.5",
		Port:     21,
		User:     "u",
	}
	spec := svctransfer.SessionSpec{
		ProfileID: "site-1",
		Endpoint:  ftpEndpoint,
	}

	mcpSnap, err := core.Transfer().Enqueue(svctransfer.EnqueueRequest{
		Context:        ctx,
		Owner:          svctransfer.OwnerMCP,
		Session:        spec,
		SourceRemote:   false,
		SourcePath:     localA,
		TargetPath:     "/dst",
		Entry:          fileclient.Entry{Name: "a.txt", Size: 10},
		ConflictPolicy: "overwrite",
		MCP: &svctransfer.MCPMeta{
			OperationID:  "op-1",
			KeyID:        "k1",
			ConnectionID: "site-1",
			Identity:     "id-1",
			LocalRoot:    localDir,
			Conflict:     "overwrite",
			CreatedAt:    time.Now().UTC(),
		},
		WaitDurable: true,
	})
	if err != nil {
		t.Fatalf("Enqueue(MCP): %v", err)
	}

	desktopSnap, err := core.Transfer().Enqueue(svctransfer.EnqueueRequest{
		Context: ctx,
		Owner:   svctransfer.OwnerDesktop,
		Session: svctransfer.SessionSpec{
			ViewID:    "view-1",
			RestoreID: "view-1",
			ProfileID: "site-1",
			Endpoint:  ftpEndpoint,
		},
		SourceRemote:   false,
		SourcePath:     localB,
		TargetPath:     "/dst",
		Entry:          fileclient.Entry{Name: "b.txt", Size: 20},
		ConflictPolicy: "skip",
		WaitDurable:    true,
	})
	if err != nil {
		t.Fatalf("Enqueue(Desktop): %v", err)
	}
	for _, op := range []struct {
		name string
		run  func(int) error
	}{
		{"pause", core.PauseTransfer},
		{"resume", core.ResumeTransfer},
		{"remove", core.RemoveTransfer},
	} {
		if err := op.run(mcpSnap.ID); !errors.Is(err, svctransfer.ErrTaskNotFound) {
			t.Errorf("desktop %s accepted an MCP task: %v", op.name, err)
		}
	}
	if err := core.PauseTransfer(desktopSnap.ID); err != nil {
		t.Fatalf("Pause(Desktop): %v", err)
	}

	snap := core.Transfer().Snapshot()
	if len(snap.Tasks) != 2 {
		t.Fatalf("unified queue tasks = %d, want 2", len(snap.Tasks))
	}

	stored, err := core.Store().ReadTransfers(ctx)
	if err != nil {
		t.Fatalf("ReadTransfers: %v", err)
	}
	decoded, err := coreapp.DecodeTransfers(stored)
	if err != nil {
		t.Fatalf("DecodeTransfers: %v", err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("persisted unified queue failed validation: %v", err)
	}
	if len(decoded.Tasks) != 2 {
		t.Fatalf("persisted unified tasks = %d, want 2", len(decoded.Tasks))
	}
	var sawMCP, sawDesktop bool
	for _, task := range decoded.Tasks {
		if task.ID == mcpSnap.ID && task.MCP != nil && task.MCP.OperationID == "op-1" {
			sawMCP = true
		}
		if task.ID == desktopSnap.ID && task.MCP == nil {
			sawDesktop = true
		}
	}
	if !sawMCP || !sawDesktop {
		t.Fatalf("persisted unified queue lost owner rows: sawMCP=%v sawDesktop=%v", sawMCP, sawDesktop)
	}
}

func TestAuditQueryUsesGroupedConnectionsAndLocalTime(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 30, 0, 0, time.FixedZone("client", 8*3600))
	connections := []ConnectionInfo{{ID: "ssh"}, {ID: "sftp", CanonicalID: "ssh"}, {ID: "other"}}
	q := mcpadmin.AuditQuery{Page: 2, ConnectionID: "ssh", KeyID: "all", Approval: "all",
		Result: "denied", Action: "mcp.", Period: "today"}
	want := store.MCPOperationFilter{
		Offset: mcpadmin.AuditPageSize, Limit: mcpadmin.AuditPageSize, ActionPrefix: "mcp.",
		ConnectionIDs: []string{"ssh", "sftp"}, Statuses: []string{"permission_denied", "authentication_failed"},
		Since: time.Date(2026, 5, 1, 0, 0, 0, 0, now.Location()),
	}
	if got := auditFilter(q, connections, now); !reflect.DeepEqual(got, want) {
		t.Fatalf("audit filter = %+v, want %+v", got, want)
	}
}

func TestAdminSnapshotsExcludeInternalState(t *testing.T) {
	for _, field := range []struct {
		model reflect.Type
		name  string
	}{
		{reflect.TypeFor[mcpadmin.Key](), "Digest"},
		{reflect.TypeFor[mcpadmin.Connection](), "Runtime"},
	} {
		if _, ok := field.model.FieldByName(field.name); ok {
			t.Errorf("admin API exposes %s.%s", field.model, field.name)
		}
	}
}

func TestAdminKeyEditPreservesDisabledState(t *testing.T) {
	_, ctrl := bootCoreForIntegrationTest(t)
	ctx := t.Context()
	id, secret, err := ctrl.SaveKeyEdit(ctx, mcpadmin.KeyEdit{Name: "initial"})
	if err != nil || id == "" || secret == "" {
		t.Fatalf("create key: %v", err)
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		<-start
		done <- ctrl.SetKeyState(ctx, id, "disabled")
	}()
	go func() {
		<-start
		edited, secret, err := ctrl.SaveKeyEdit(ctx, mcpadmin.KeyEdit{ID: id, Name: "updated"})
		if edited != id || secret != "" {
			t.Error("editing changed the key ID or returned a secret")
		}
		done <- err
	}()
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	data, err := ctrl.ReadAdminData(ctx, mcpadmin.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Keys) != 1 || data.Keys[0].ID != id || data.Keys[0].State != "disabled" || data.Keys[0].Name != "updated" {
		t.Fatal("admin snapshot lost an edit, re-enabled a disabled key, or exposed a digest")
	}
	if err := ctrl.SetKeyState(ctx, id, "revoked"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ctrl.SaveKeyEdit(ctx, mcpadmin.KeyEdit{ID: id, Name: "rejected"}); err == nil {
		t.Fatal("edited a revoked key")
	}
}
