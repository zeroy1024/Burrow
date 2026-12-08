package mcp

import (
	"context"
	"encoding/json"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/service/transfer"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmallTransferCompletesCardBeforeQueuedReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	remote := newMemRemoteFS()
	a := bootHeadlessApp(t, app.Capabilities{EnableMCP: true, TransferOptions: &transfer.Options{OpenClient: func(context.Context, transfer.SessionSpec) (fileclient.Client, error) { return remote.client(), nil }}}, app.DesktopProfile())
	addTestHost(t, a, profile.Endpoint{Config: profile.Config{ID: "fixture", Auth: "anonymous", Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"}}, Protocol: "ftp", Name: "fixture", Host: "127.0.0.1", Port: 2121, User: "ftp"}, "")
	c, err := New(a, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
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
	out, err := svc.Call(ctx, key.ID, "files_upload", args)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.PersistWriter().Submit(ctx, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	op, err := a.Store().MCPOperation(ctx, out["operation_id"].(string))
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
