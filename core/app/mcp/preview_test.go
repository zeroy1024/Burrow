package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

func TestPolicyPreviewNoExecution(t *testing.T) {
	ctx := t.Context()
	b := &testMCPBackend{
		connections: []Connection{{ConnectionInfo: ConnectionInfo{ID: "c", Identity: "host", Protocol: "ssh", OS: "linux"}}},
		execFn: func(context.Context, Connection, string, func(bool, []byte)) (sshclient.ExecResult, error) {
			t.Fatal("preview executed a command")
			return sshclient.ExecResult{}, nil
		},
	}
	s, db, _ := newTestService(t, b)
	dir := t.TempDir()
	key, _, err := s.CreateKey(ctx, store.MCPKey{Name: "operator", UploadDirs: []string{dir}, Grants: []store.MCPGrant{{ConnectionID: "c", EndpointDigest: "host", Exec: true, Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for effect, pattern := range map[string]string{"allow": "echo", "ask": "check", "deny": "stop"} {
		if err := s.SavePolicy(ctx, store.MCPPolicy{Name: effect, Category: "ssh", Effect: effect, Enabled: true, AllKeys: true, AllConnections: true, CommandRules: []store.MCPCommandRule{{Mode: "contains", Pattern: pattern}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{Name: "review", Category: "files", Effect: "ask", Enabled: true, AllKeys: true, AllConnections: true, FileRules: []store.MCPFileRule{
		{Side: "remote", Kind: "file", Path: "/srv/doc", DeniedActions: map[string]bool{"write": true}},
		{Side: "local", Kind: "dir", Path: dir, IncludeSubdirs: true, DeniedActions: map[string]bool{"read": true}},
	}}); err != nil {
		t.Fatal(err)
	}
	before, total, err := db.MCPOperations(ctx, store.MCPOperationFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		side, action, value, want string
		hits                      int
	}{
		{"", "exec", "echo check stop", "deny", 3}, {"", "exec", "echo check", "ask", 2}, {"", "exec", "date", "allow", 0},
		{"remote", "write", "/srv/doc", "ask", 1}, {"remote", "read", "/srv/doc", "permission_denied", 0},
		{"local", "read", filepath.Join(dir, "sample"), "ask", 1},
	} {
		got, err := s.PreviewPolicy(ctx, PolicyProbe{KeyID: key.ID, ConnectionID: "c", Side: tc.side, Action: tc.action, Value: tc.value})
		if err != nil && ErrorCode(err) != tc.want || err == nil && got.Effect != tc.want || len(got.Hits) != tc.hits {
			t.Errorf("%+v got %+v, %v", tc, got, err)
		}
	}
	after, count, err := db.MCPOperations(ctx, store.MCPOperationFilter{Limit: 10})
	if err != nil || total != count || len(before) != len(after) || b.openCalls.Load() != 0 {
		t.Fatalf("preview performed I/O: %v %d %v", after, b.openCalls.Load(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sample")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected preview file: %v", err)
	}
}

func TestApprovalOriginalRequiresIndependentRead(t *testing.T) {
	ctx := t.Context()
	fs := newMemRemoteFS()
	b := &testMCPBackend{
		connections: []Connection{{ConnectionInfo: ConnectionInfo{ID: "c", Protocol: "sftp", Identity: "host", OS: "linux"}}},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return fs.client(), nil },
		writeTextFn: func(ctx context.Context, c Connection, p, text, mode string, check func(context.Context, fileclient.Client, string) error) error {
			return check(ctx, fs.client(), p)
		},
	}
	s, db, _ := newTestService(t, b)
	s.accepting.Store(true)
	changed := make(chan struct{}, 1)
	q := NewApprovalQueue(ApprovalOptions{
		InteractiveAttached: true,
		OnDirty: func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	defer q.Close()
	ctrl := &Controller{approvals: q, service: s}
	s.FileApprover = q.Request
	policy := store.MCPPolicy{Name: "review", Category: "files", Effect: "ask", Enabled: true, AllKeys: true, AllConnections: true, FileRules: []store.MCPFileRule{{Side: "remote", Kind: "file", Path: "/srv/a", DeniedActions: map[string]bool{"write": true}}}}
	if err := s.SavePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"write only", "read granted", "binary", "oversize", "read needs approval", "read denied"} {
		switch mode {
		case "binary":
			fs.files["/srv/a"] = []byte("a\x00b")
		case "oversize":
			fs.files["/srv/a"] = bytes.Repeat([]byte("x"), MaxComparisonBytes+1)
		default:
			fs.files["/srv/a"] = []byte("old private text")
		}
		key, _, err := s.CreateKey(ctx, store.MCPKey{Name: mode, Grants: []store.MCPGrant{{ConnectionID: "c", EndpointDigest: "host", Read: mode != "write only", Write: true}}})
		if err != nil {
			t.Fatal(err)
		}
		switch mode {
		case "read needs approval", "read denied":
			policy.Name = mode
			if mode == "read denied" {
				policy.Effect = "deny"
			}
			policy.FileRules[0].DeniedActions = map[string]bool{"read": true}
			if err := s.SavePolicy(ctx, policy); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() {
			_, err := testRequest(s, key.ID).Call(ctx, "files_write", json.RawMessage(`{"connection_id":"c","path":"/srv/a","text":"new","mode":"replace"}`))
			done <- err
		}()
		// Denying the previous request also signals a change. Wait for a nonempty snapshot.
		var pending []PendingApproval
		timeout := time.After(10 * time.Second)
		for len(pending) == 0 {
			select {
			case <-changed:
				pending = q.PendingApprovals()
			case err := <-done:
				t.Fatalf("%s: files_write returned before approval: %v", mode, err)
			case <-timeout:
				t.Fatalf("%s: timed out waiting for files_write approval", mode)
			}
		}
		req := pending[0]
		original, err := ctrl.ReadApprovalOriginal(ctx, req.ID)
		if mode == "read granted" {
			if err != nil || original != "old private text" {
				t.Fatalf("%s: %q, %v", mode, original, err)
			}
		} else if err == nil || original != "" {
			t.Fatalf("%s: read leaked %q", mode, original)
		}
		if q.Len() != 1 || !q.Deny(req.ID, "") {
			t.Fatal("comparison changed pending approval")
		}
		if err := <-done; ErrorCode(err) != "approval_denied" {
			t.Fatal(err)
		}
		if _, err := ctrl.ReadApprovalOriginal(ctx, req.ID); !errors.Is(err, ErrApprovalCanceled) {
			t.Fatalf("stale request: %v", err)
		}
		op, err := db.MCPOperation(ctx, req.OperationID)
		if err != nil || op.Status == "completed" {
			t.Fatalf("write unexpectedly approved: %+v %v", op, err)
		}
	}
}
