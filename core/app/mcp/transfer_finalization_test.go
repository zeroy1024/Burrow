package mcp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestCancelCommitsAuditWithQueueRemoval(t *testing.T) {
	running := make(chan struct{})
	a := bootHeadlessApp(t, app.Capabilities{EnableMCP: true, TransferOptions: &transfer.Options{MaxConcurrent: 1,
		OpenClient: func(ctx context.Context, _ transfer.SessionSpec) (fileclient.Client, error) {
			close(running)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}, app.DesktopProfile())
	c, err := New(a, newTestServer, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root := t.TempDir()
	source := filepath.Join(root, "payload")
	if err := os.WriteFile(source, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	session := transfer.SessionSpec{Endpoint: profile.Endpoint{Config: profile.Config{ID: "fixture-host", Auth: "password"}, Name: "fixture", Host: "127.0.0.1", Port: 22, User: "fixture", Protocol: "sftp"}}
	if _, err := a.Transfer().Enqueue(transfer.EnqueueRequest{Context: ctx, Owner: transfer.OwnerDesktop, Session: session, SourcePath: source, TargetPath: "/fixture", Entry: fileclient.Entry{Name: "payload", Size: 1}, ConflictPolicy: "overwrite"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-running:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	op := store.MCPOperation{ID: "fixture-op", KeyID: "fixture-key", ConnectionID: "fixture-host", Action: "files_upload", Status: "running", StartedAt: time.Now()}
	if err := a.Store().MCPBegin(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	enqueueHooks := c.transferHooks()
	enqueueHooks.MCPAccepting = nil
	a.Transfer().SetMCPHooks(enqueueHooks)

	task, err := a.Transfer().Enqueue(transfer.EnqueueRequest{
		Context: ctx, Owner: transfer.OwnerMCP,
		Session:    transfer.SessionSpec{Endpoint: profile.Endpoint{Config: profile.Config{ID: "fixture-host", Auth: "password"}, Name: "fixture", Host: "127.0.0.1", Port: 22, User: "fixture", Protocol: "sftp"}},
		SourcePath: filepath.Join(root, "payload"), TargetPath: "/fixture", Entry: fileclient.Entry{Name: "payload", Size: 1}, ConflictPolicy: "overwrite",
		MCP: &transfer.MCPMeta{KeyID: op.KeyID, OperationID: op.ID, ConnectionID: op.ConnectionID, Identity: "fixture", LocalRoot: root, Conflict: "overwrite"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.PersistWriter().Submit(ctx, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	removed := make(chan error, 1)
	hooks := c.transferHooks()
	publish := hooks.OnMCPStateChange
	hooks.OnMCPStateChange = func(task transfer.TaskSnapshot, err error) {
		if task.RemoveRequested {
			close(entered)
			<-release
		}
		publish(task, err)
	}
	a.Transfer().SetMCPHooks(hooks)
	go func() { removed <- a.Transfer().Remove(task.ID, transfer.OwnerMCP) }()
	defer func() { close(release); <-removed }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for {
		q, err := a.Store().ReadTransfers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(q.Tasks, func(row store.TransferTask) bool { return row.ID == task.ID }) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(2 * time.Millisecond):
		}
	}
	audit, err := a.Store().MCPTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	final, err := a.Store().MCPOperation(ctx, op.ID)
	if err != nil || audit.State != "cancelled" || final.Status != "cancelled" || final.FinishedAt.IsZero() {
		t.Fatalf("durable cancellation disagrees with the removed queue row: task=%q operation=%+v err=%v", audit.State, final, err)
	}
}
