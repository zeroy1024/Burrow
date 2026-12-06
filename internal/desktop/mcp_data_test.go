package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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
