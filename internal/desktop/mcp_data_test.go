package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/store"
)

func TestAgentActivityQueueCoalescesOutputAndPreservesOrder(t *testing.T) {
	var q agentActivityQueue
	var dispatches []func()
	dispatch := func(fn func()) {
		dispatches = append(dispatches, fn)
	}
	var applied []mcpserver.Activity
	apply := func(ev mcpserver.Activity) {
		applied = append(applied, ev)
	}

	now := time.Now()
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityStarted, OperationID: "op1", At: now}, dispatch, apply)
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", Stderr: false, Data: []byte("hel"), At: now}, dispatch, apply)
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", Stderr: false, Data: []byte("lo"), At: now}, dispatch, apply)
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", Stderr: true, Data: []byte("err"), At: now}, dispatch, apply)
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityFinished, OperationID: "op1", Status: "completed", At: now}, dispatch, apply)

	if len(dispatches) != 1 {
		t.Fatalf("dispatches = %d, want 1 coalesced UI flush", len(dispatches))
	}
	dispatches[0]()
	if len(applied) != 4 {
		t.Fatalf("applied events = %d, want 4 (start, merged stdout, stderr, finish)", len(applied))
	}
	if applied[0].Phase != mcpserver.ActivityStarted ||
		applied[1].Phase != mcpserver.ActivityOutput || string(applied[1].Data) != "hello" ||
		applied[2].Phase != mcpserver.ActivityOutput || !applied[2].Stderr || string(applied[2].Data) != "err" ||
		applied[3].Phase != mcpserver.ActivityFinished {
		t.Fatalf("unexpected applied order/content: %+v", applied)
	}

	// Next push after flush schedules a new UI update.
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityStarted, OperationID: "op2", At: now}, dispatch, apply)
	if len(dispatches) != 2 {
		t.Fatalf("dispatches after flush = %d, want 2", len(dispatches))
	}
}

func TestAgentActivityQueueThrottlesOutputBurstsAndFlushesLifecycleImmediately(t *testing.T) {
	q := agentActivityQueue{minOutputInterval: 40 * time.Millisecond}
	dispatchCh := make(chan func(), 8)
	dispatch := func(fn func()) { dispatchCh <- fn }
	var applied []mcpserver.Activity
	apply := func(ev mcpserver.Activity) { applied = append(applied, ev) }

	now := time.Now()
	// First output chunk flushes immediately (0ms initial latency).
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", Data: []byte("first\n"), At: now}, dispatch, apply)
	select {
	case fn := <-dispatchCh:
		fn()
	default:
		t.Fatal("first output chunk did not dispatch immediately")
	}
	if len(applied) != 1 || string(applied[0].Data) != "first\n" {
		t.Fatalf("first applied = %+v", applied)
	}

	// Rapid subsequent output chunks coalesce behind minOutputInterval without immediate dispatch.
	for range 5 {
		q.push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op1", Data: []byte("x"), At: now}, dispatch, apply)
	}
	select {
	case <-dispatchCh:
		t.Fatal("throttled output burst dispatched immediately instead of pacing")
	default:
	}

	// ActivityFinished bypasses output throttle and flushes both coalesced output and finish immediately.
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityFinished, OperationID: "op1", Status: "completed", At: now}, dispatch, apply)
	select {
	case fn := <-dispatchCh:
		fn()
	default:
		t.Fatal("ActivityFinished did not cancel throttle and flush immediately")
	}
	if len(applied) != 3 || string(applied[1].Data) != "xxxxx" || applied[2].Phase != mcpserver.ActivityFinished {
		t.Fatalf("applied after urgent finish = %+v", applied)
	}

	// Output burst without finish flushes automatically once minOutputInterval elapses.
	q.push(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op2", Data: []byte("delayed"), At: now}, dispatch, apply)
	select {
	case fn := <-dispatchCh:
		fn()
	case <-time.After(500 * time.Millisecond):
		t.Fatal("delayed output timer never fired")
	}
	if len(applied) != 4 || string(applied[3].Data) != "delayed" {
		t.Fatalf("applied after delayed flush = %+v", applied)
	}
}

func TestValidateMigrationMCPRejectsCorruptRecords(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	// Valid baseline passes.
	cfgBytes, _ := json.Marshal(mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30})
	if err := db.SaveSetting(ctx, "mcp", cfgBytes); err != nil {
		t.Fatal(err)
	}
	if err := validateMigrationMCP(ctx, db); err != nil {
		t.Fatalf("valid MCP config rejected: %v", err)
	}

	// Corrupt settings['mcp'] port is rejected.
	badCfg, _ := json.Marshal(mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: 0, RetentionDays: 30})
	if err := db.SaveSetting(ctx, "mcp", badCfg); err != nil {
		t.Fatal(err)
	}
	if err := validateMigrationMCP(ctx, db); err == nil {
		t.Fatal("accepted invalid MCP port in migration")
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
	if err := validateMigrationMCP(ctx, db); err == nil {
		t.Fatal("accepted non-absolute upload dir in migration mcp_keys")
	}
}

func TestMCPEnqueueChecksSourcePolicyBeforeLstat(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	uploadRoot := t.TempDir()
	secretFile := filepath.Join(uploadRoot, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("secret-payload"), 0600); err != nil {
		t.Fatal(err)
	}
	missingProtected := filepath.Join(uploadRoot, "missing-secret.txt")

	svc, err := mcpserver.New(ctx, db, nil, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })

	if err := db.MCPSavePolicy(ctx, store.MCPPolicy{
		ID: "p1", Name: "block-local-read", Category: "files", Enabled: true, AllConnections: true, AllKeys: true, Version: 1,
		FileRules: []store.MCPFileRule{
			{Side: "local", Kind: "file", Path: secretFile, DeniedActions: map[string]bool{"read": true}},
			{Side: "local", Kind: "file", Path: missingProtected, DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	b := &mcpDesktop{a: &app{ctx: ctx, store: db}, service: svc}
	key := store.MCPKey{ID: "k1", UploadDirs: []string{uploadRoot}}
	conn := mcpserver.Connection{ID: "c1", Protocol: "sftp"}

	// Protected existing file must fail with intercepted (not expose size or enqueue).
	if _, err := b.Enqueue(ctx, mcpserver.TransferRequest{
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
	if _, err := b.Enqueue(ctx, mcpserver.TransferRequest{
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
	path := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(path, []byte("private-key-material"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeSecretFile(path); err != nil {
		t.Fatalf("removeSecretFile: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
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
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	svc, err := mcpserver.New(ctx, db, nil, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })

	if err := db.MCPSavePolicy(ctx, store.MCPPolicy{
		ID: "p1", Name: "protect-secret", Category: "files", Enabled: true, AllConnections: true, AllKeys: true, Version: 1,
		FileRules: []store.MCPFileRule{
			{Side: "remote", Kind: "file", Path: "/srv/secret.txt", DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	a := &app{
		ctx:   ctx,
		store: db,
		hosts: []host{
			{name: "ssh-lin", protocol: "ssh", address: "10.0.0.1", port: 22, user: "u",
				session: sessionConfig{ID: "ssh-lin", SSH: &sshOptions{Platform: "linux"}}},
			{name: "ssh-mac", protocol: "ssh", address: "10.0.0.2", port: 22, user: "u",
				session: sessionConfig{ID: "ssh-mac", SSH: &sshOptions{Platform: "darwin"}}},
			{name: "ssh-unk", protocol: "ssh", address: "10.0.0.3", port: 22, user: "u",
				session: sessionConfig{ID: "ssh-unk"}},
			{name: "sftp-only", protocol: "sftp", address: "10.0.0.4", port: 22, user: "u",
				session: sessionConfig{ID: "sftp-only"}},
			{name: "ftp-plain", protocol: "ftp", address: "10.0.0.5", port: 21, user: "u",
				session: sessionConfig{ID: "ftp-plain"}},
			{name: "ftps-tls", protocol: "ftp", address: "10.0.0.6", port: 21, user: "u",
				session: sessionConfig{ID: "ftps-tls", Files: &fileOptions{FTPTLS: "explicit"}}},
		},
	}
	b := &mcpDesktop{a: a, service: svc, sessions: map[string]*fileSession{}}

	conns, err := b.captureConnections()
	if err != nil {
		t.Fatalf("captureConnections: %v", err)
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
