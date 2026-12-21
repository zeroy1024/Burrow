package app

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestRestoreDropsLegacyCompletedMCPQueueRow(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, DatabaseFilename))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	op := store.MCPOperation{ID: "example-op", KeyID: "example-key", ConnectionID: "example-site", Action: "files_upload", Status: "running", StartedAt: now}
	if err := db.MCPBegin(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	owner := store.MCPTask{ID: 1, OperationID: op.ID, KeyID: op.KeyID, ConnectionID: op.ConnectionID, State: "running", CreatedAt: now, UpdatedAt: now}
	ep := profile.Endpoint{Name: "FTP", Host: "example.invalid", Protocol: "ftp", Port: 21, Config: profile.Config{ID: "example-site", Auth: "anonymous"}}
	old := &transfer.SavedSnapshot{Version: 4, NextID: 1, NextBatchID: 1, Batches: []transfer.SavedBatch{{ID: 1}}, Sessions: []transfer.SavedSession{{ID: 1, Session: workspace.Session{Endpoint: ep}}}, Tasks: []transfer.SavedTask{{ID: 1, Batch: 1, Session: 1, Name: "example.txt", Entry: fileclient.Entry{Name: "example.txt"}, State: transfer.Running, SourcePath: filepath.Join(dir, "example.txt"), TargetPath: "/target", MCP: &transfer.MCPOwner{OperationID: op.ID, KeyID: op.KeyID, ConnectionID: op.ConnectionID, Identity: "fixture", LocalRoot: dir, CreatedAt: now}}}}
	encoded, err := EncodeTransfers(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTransfersWithMCP(ctx, encoded, []store.MCPTask{owner}); err != nil {
		t.Fatal(err)
	}
	owner.State = "completed"
	if err := db.MCPSaveTask(ctx, owner); err != nil {
		t.Fatal(err)
	}
	op.TaskID, op.Status, op.FinishedAt = owner.ID, "completed", now
	if err := db.MCPFinish(ctx, op); err != nil {
		t.Fatal(err)
	}
	// The process isolated here stopped without its separate queue-removal commit.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	a := New(Capabilities{DataDir: dir, EnableMCP: true}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if task, ok := a.Transfer().Task(owner.ID); ok {
		t.Fatalf("legacy completed task restored: %+v", task)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		q, err := a.Store().ReadTransfers(waitCtx)
		if err != nil {
			t.Fatal(err)
		}
		if len(q.Tasks) == 0 {
			break
		}
		select {
		case <-waitCtx.Done():
			t.Fatal("stale recovery row was not removed")
		case <-time.After(time.Millisecond):
		}
	}
	if err := a.Store().MCPPrune(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store().MCPTask(ctx, owner.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("removed queue row still blocked audit retention: %v", err)
	}
}
