package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestSmallTransferCompletesCardBeforeQueuedReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	remote := newMemRemoteFS()
	persistFinished := make(chan error, 1)
	saveFinal := make(chan struct{})
	releaseFinal := sync.OnceFunc(func() { close(saveFinal) })
	var a *app.App
	a = bootHeadlessApp(t, app.Capabilities{EnableMCP: true, TransferOptions: &transfer.Options{
		OpenClient: func(context.Context, transfer.SessionSpec) (fileclient.Client, error) { return remote.client(), nil },
		OnPersist: func(ctx context.Context, payload transfer.PersistPayload) error {
			if len(payload.MCPFinalized) == 0 {
				return a.SaveTransfersWithMCP(ctx, payload)
			}
			select {
			case <-saveFinal:
			case <-ctx.Done():
				return ctx.Err()
			}
			err := a.SaveTransfersWithMCP(ctx, payload)
			persistFinished <- err
			return err
		},
	}}, app.DesktopProfile())
	addTestHost(t, a, profile.Endpoint{Config: profile.Config{ID: "fixture", Auth: "anonymous", Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"}}, Protocol: "ftp", Name: "fixture", Host: "127.0.0.1", Port: 2121, User: "ftp"}, "")
	c, err := New(a, newTestServer, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer releaseFinal()
	svc := c.Service()
	svc.accepting.Store(true)
	conns, err := c.Backend().Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(name, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	key, _, err := c.CreateKey(ctx, store.MCPKey{Name: "fixture", UploadDirs: []string{dir}, Grants: []store.MCPGrant{{ConnectionID: "fixture", EndpointDigest: conns[0].Identity, Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	completed := make(chan struct{})
	hooks := c.transferHooks()
	old := hooks.OnMCPStateChange
	hooks.OnMCPStateChange = func(s transfer.TaskSnapshot, err error) {
		old(s, err)
		if s.State == transfer.Done {
			close(completed)
		}
	}
	a.Transfer().SetMCPHooks(hooks)
	observe := svc.Observe
	svc.Observe = func(e Activity) {
		if e.Phase == ActivityFinished && e.Status == "queued" {
			select {
			case <-completed:
			case <-ctx.Done():
			}
		}
		observe(e)
	}
	args, _ := json.Marshal(map[string]any{"connection_id": "fixture", "path": "/", "local_path": name, "conflict": "overwrite"})
	out, err := testRequest(svc, key.ID).Call(ctx, "files_upload", args)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.PersistWriter().Submit(ctx, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	id := out["operation_id"].(string)
	pending, err := a.Store().MCPOperation(ctx, id)
	if err != nil || pending.Status == "completed" {
		t.Fatalf("audit finalized independently from the queue: %+v, %v", pending, err)
	}
	queued, err := a.Store().ReadTransfers(ctx)
	if err != nil || len(queued.Tasks) != 1 {
		t.Fatalf("recovery row disappeared ahead of completion: %+v, %v", queued.Tasks, err)
	}
	releaseFinal()
	select {
	case err := <-persistFinished:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("terminal checkpoint was not saved")
	}
	finalQueue, err := a.Store().ReadTransfers(ctx)
	if err != nil || len(finalQueue.Tasks) != 0 {
		t.Fatalf("completed recovery row was not removed: %+v, %v", finalQueue.Tasks, err)
	}
	op, err := a.Store().MCPOperation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	snap := c.Activity().ActivitySnapshot()
	if op.Status != "completed" || snap.RunningCount != 0 {
		t.Fatalf("durable status=%s, running cards=%d", op.Status, snap.RunningCount)
	}
	results := snap.Sessions[0].Operations[0].Results
	if len(results) != 2 || results[1].Status != "completed" {
		t.Fatalf("activity results=%+v", results)
	}
}
