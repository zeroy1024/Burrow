package app

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestUpgradeV7ToV8CleansLegacyMCPTransfersAndPreservesKeys(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	dbPath := filepath.Join(dir, DatabaseFilename)
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ep := profile.Endpoint{
		Name: "FTP", Host: "example.invalid", Protocol: "ftp", Port: 21,
		Config: profile.Config{ID: "example-site", Auth: "anonymous"},
	}
	snap := &transfer.SavedSnapshot{
		Version: 4, NextID: 1, NextBatchID: 1,
		Batches:  []transfer.SavedBatch{{ID: 1}},
		Sessions: []transfer.SavedSession{{ID: 1, Session: workspace.Session{Endpoint: ep}}},
		Tasks: []transfer.SavedTask{{
			ID: 1, Batch: 1, Session: 1, Name: "desktop.txt",
			Entry: fileclient.Entry{Name: "desktop.txt"}, State: transfer.Paused,
			SourcePath: filepath.Join(dir, "desktop.txt"), TargetPath: "/target",
		}},
	}
	encoded, err := EncodeTransfers(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTransfers(ctx, encoded); err != nil {
		t.Fatal(err)
	}
	key := store.MCPKey{
		ID: "key-1", Name: "Claude", Prefix: "brw_1", State: "active",
		ApprovalMode: store.MCPApprovalWritesAndExec,
		Digest:       make([]byte, 32), CreatedAt: now,
		Grants:     []store.MCPGrant{{ConnectionID: "example-site", EndpointDigest: "dig", Read: true}},
		UploadDirs: []string{dir}, DownloadDirs: []string{dir},
	}
	if err := db.MCPCreateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	a := New(Capabilities{DataDir: dir}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Transfer().Task(1); !ok {
		t.Fatal("desktop transfer task did not survive restart")
	}
	gotKey, err := a.Store().MCPKey(ctx, "key-1")
	if err != nil || gotKey.Name != "Claude" || gotKey.ApprovalMode != store.MCPApprovalWritesAndExec {
		t.Fatalf("MCP key did not survive restart: %+v err=%v", gotKey, err)
	}
	if err := a.Store().MCPPrune(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store().MCPOperation(ctx, "missing"); err != sql.ErrNoRows {
		t.Fatalf("expected sql.ErrNoRows for missing op, got %v", err)
	}
}
