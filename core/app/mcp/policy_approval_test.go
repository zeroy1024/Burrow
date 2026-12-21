package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestPolicyApprovalPrecedenceAndAudit(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	s, db, _ := newTestService(t, &testMCPBackend{
		connections: []Connection{{ConnectionInfo: ConnectionInfo{ID: "c", Protocol: "ssh", Identity: "host"}}},
		execFn: func(context.Context, Connection, string, func(bool, []byte)) (sshclient.ExecResult, error) {
			calls.Add(1)
			return sshclient.ExecResult{}, nil
		},
	})
	s.accepting.Store(true)
	key, _, err := s.CreateKey(ctx, store.MCPKey{Name: "operator", Grants: []store.MCPGrant{{ConnectionID: "c", EndpointDigest: "host", Exec: true}}})
	if err != nil {
		t.Fatal(err)
	}
	save := func(id, effect, pattern string) {
		t.Helper()
		if err := s.SavePolicy(ctx, store.MCPPolicy{ID: id, Version: 1, Name: id, Category: "ssh", Effect: effect, Enabled: true, AllConnections: true, AllKeys: true,
			CommandRules: []store.MCPCommandRule{{Mode: "contains", Pattern: pattern}}}); err != nil {
			t.Fatal(err)
		}
	}
	save("a-allow", "allow", "echo")
	save("b-ask", "ask", "review")
	save("c-legacy", "", "blocked")
	save("d-deny", "deny", "blocked")
	save("e-allow", "allow", "echo")
	q := NewApprovalQueue(ApprovalOptions{Fallback: FallbackAllow, Timeout: time.Second})
	defer q.Close()
	s.CommandApprover = q.Request
	call := func(cmd string) (map[string]any, error) {
		args, _ := json.Marshal(map[string]string{"connection_id": "c", "command": cmd})
		return testRequest(s, key.ID).Call(ctx, "ssh_exec", args)
	}
	allow, err := call("echo ok")
	if err != nil {
		t.Fatal(err)
	}
	op, err := db.MCPOperation(ctx, allow["operation_id"].(string))
	if err != nil || len(op.Hits) != 2 || op.Hits[0].Effect != "allow" {
		t.Fatalf("allow audit missing: %+v, %v", op.Hits, err)
	}
	if _, err := call("echo review"); ErrorCode(err) != "approval_denied" {
		t.Fatalf("unattended approval: %v", err)
	}
	q = NewApprovalQueue(ApprovalOptions{Fallback: FallbackAllow, Timeout: time.Second, QueuePolicyApprovals: true})
	defer q.Close()
	s.CommandApprover = q.Request
	blocked, err := call("echo review blocked")
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "intercepted" || q.Len() != 0 || len(failure.Hits) != 2 || len(failure.Matches) != 2 {
		t.Fatalf("deny did not win: %v", err)
	}
	op, err = db.MCPOperation(ctx, blocked["operation_id"].(string))
	preview, probeErr := s.PreviewPolicy(ctx, PolicyProbe{KeyID: key.ID, ConnectionID: "c", Action: "exec", Value: "echo review blocked"})
	if err != nil || probeErr != nil || len(op.Hits) != 5 || !slices.Equal(op.Hits, preview.Hits) {
		t.Errorf("denied audit = %+v, preview = %+v, errors: %v %v", op.Hits, preview.Hits, err, probeErr)
	}
	for _, approve := range []bool{true, false} {
		type result struct {
			out map[string]any
			err error
		}
		done := make(chan result, 1)
		go func() { out, err := call("echo review"); done <- result{out, err} }()
		waitUntil(t, time.Second, func() bool { return q.Len() == 1 }, "SSH policy approval")
		req := q.PendingApprovals()[0]
		for _, policyID := range []string{"a-allow", "b-ask"} {
			list, total, err := db.MCPOperations(ctx, store.MCPOperationFilter{Limit: 10, PolicyID: policyID, Approval: "pending"})
			if err != nil || total != 1 || list[0].ID != req.OperationID || len(list[0].Hits) != 3 {
				t.Fatalf("missing pending request in policy filter %s: %v, %v", policyID, list, err)
			}
		}
		if req.Command != "echo review" || req.Policies != "b-ask · v1" || len(s.slots) != 0 {
			t.Fatalf("unexpected pending request: %+v", req)
		}
		if approve {
			q.Approve(req.ID)
		} else {
			q.Deny(req.ID, "")
		}
		r := <-done
		if approve && r.err != nil || !approve && ErrorCode(r.err) != "approval_denied" {
			t.Fatalf("approve=%v, result=%+v", approve, r)
		}
		op, err := db.MCPOperation(ctx, req.OperationID)
		if err != nil || len(op.Hits) != 3 || len(op.Timeline) < 4 || op.Timeline[len(op.Timeline)-3].Stage != "waiting_user" || !strings.Contains(op.Timeline[len(op.Timeline)-2].Detail, "b-ask") {
			t.Fatalf("approval history missing: %+v, %v", op.Timeline, err)
		}
	}
	q.SetTimeout(20 * time.Millisecond)
	if _, err := call("echo review"); !errors.Is(err, context.DeadlineExceeded) || q.Len() != 0 {
		t.Fatalf("timeout result: %v, queue=%d", err, q.Len())
	}
	if calls.Load() != 2 {
		t.Fatalf("executed %d commands", calls.Load())
	}
	for _, outcome := range []string{"approved", "denied", "timed_out", "cancelled"} {
		_, total, err := db.MCPOperations(ctx, store.MCPOperationFilter{Limit: 10, Approval: outcome})
		if err != nil || total != 1 {
			t.Errorf("approval %s: got %d, %v", outcome, total, err)
		}
	}
	if err := ValidatePolicy(store.MCPPolicy{Effect: "unknown", Name: "bad", AllKeys: true, AllConnections: true, Category: "ssh", CommandRules: []store.MCPCommandRule{{Mode: "exact", Pattern: "echo"}}}); err == nil {
		t.Fatal("accepted unknown policy effect")
	}
}

func TestPolicyApprovalFileToolsAndRevalidation(t *testing.T) {
	ctx := t.Context()
	fs := newMemRemoteFS()
	fs.files["/srv/a"] = []byte("read me")
	var writes int
	b := &testMCPBackend{
		connections: []Connection{{ConnectionInfo: ConnectionInfo{ID: "c", Protocol: "sftp", Identity: "host", OS: "linux"}}},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return fs.client(), nil },
		writeTextFn: func(ctx context.Context, _ Connection, p, text, mode string, check func(context.Context, fileclient.Client, string) error) error {
			for range 2 {
				if err := check(ctx, fs.client(), p); err != nil {
					return err
				}
			}
			writes++
			return nil
		},
	}
	s, db, _ := newTestService(t, b)
	s.accepting.Store(true)
	key, _, err := s.CreateKey(ctx, store.MCPKey{Name: "agent", Grants: []store.MCPGrant{{ConnectionID: "c", EndpointDigest: "host", Read: true, Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	p := store.MCPPolicy{ID: "docs", Version: 1, Name: "docs", Effect: "ask", Enabled: true, Category: "files", AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/srv", IncludeSubdirs: true, DeniedActions: map[string]bool{"browse": true, "read": true, "create": true, "write": true}}}}
	if err := s.SavePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ tool, action, mode string }{
		{"files_stat", "browse", ""}, {"files_list", "browse", ""}, {"files_read", "read", ""}, {"files_write", "create", "create"}, {"files_write", "write", "replace"},
	} {
		args := map[string]string{"connection_id": "c", "path": "/srv/a"}
		if tc.tool == "files_list" {
			args["path"] = "/srv"
		}
		if tc.mode != "" {
			args["mode"], args["text"] = tc.mode, "fixture new text"
		}
		raw, _ := json.Marshal(args)
		count := 0
		s.FileApprover = func(_ context.Context, req ApprovalRequest) error {
			count++
			if req.Tool != tc.tool || req.Action != tc.action || req.Path != args["path"] || req.Text != args["text"] || req.Side != "remote" || len(s.slots) != 0 {
				t.Fatalf("unexpected request: %+v", req)
			}
			return nil
		}
		out, err := testRequest(s, key.ID).Call(ctx, tc.tool, raw)
		if err != nil || count != 1 {
			t.Fatalf("%s (%s): approvals=%d, %v", tc.tool, tc.action, count, err)
		}
		op, err := db.MCPOperation(ctx, out["operation_id"].(string))
		if err != nil || len(op.Hits) != 1 || op.Hits[0].Effect != "ask" || strings.Contains(string(op.Request), "fixture new text") {
			t.Fatalf("unexpected audit: %+v, %v", op, err)
		}
	}
	raw := json.RawMessage(`{"connection_id":"c","path":"/srv/a","mode":"replace","text":"new"}`)
	s.FileApprover = func(context.Context, ApprovalRequest) error { return ErrApprovalDenied }
	if _, err := testRequest(s, key.ID).Call(ctx, "files_write", raw); ErrorCode(err) != "approval_denied" {
		t.Fatalf("denial: %v", err)
	}
	s.FileApprover = func(context.Context, ApprovalRequest) error {
		b.connections[0].Identity = "another-host"
		return nil
	}
	if _, err := testRequest(s, key.ID).Call(ctx, "files_write", raw); ErrorCode(err) != "permission_denied" || writes != 2 {
		t.Fatalf("host changed during approval: %v, writes=%d", err, writes)
	}
	b.connections[0].Identity = "host"
	s.FileApprover = func(context.Context, ApprovalRequest) error {
		p.Version++
		p.Effect = "deny"
		return s.SavePolicy(ctx, p)
	}
	if _, err := testRequest(s, key.ID).Call(ctx, "files_write", raw); ErrorCode(err) != "intercepted" || writes != 2 {
		t.Fatalf("rule changed during approval: %v, writes=%d", err, writes)
	}
}

func TestFileApprovalRechecksConnection(t *testing.T) {
	ctx := t.Context()
	fs := newMemRemoteFS()
	fs.files["/srv/a"] = []byte("data")
	b := &testMCPBackend{
		connections: []Connection{
			{ConnectionInfo: ConnectionInfo{ID: "c", Protocol: "sftp", Identity: "host", OS: "linux"}},
			{ConnectionInfo: ConnectionInfo{ID: "merged", Protocol: "ssh", Identity: "ssh-host"}},
		},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return fs.client(), nil },
	}
	s, _, _ := newTestService(t, b)
	s.accepting.Store(true)
	key, _, err := s.CreateKey(ctx, store.MCPKey{Name: "agent", Grants: []store.MCPGrant{{ConnectionID: "c", EndpointDigest: "host", Read: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []struct{ effect, id, path string }{
		{"ask", "c", "/srv/a"},
		{"deny", "c", "/srv/A"},
		{"deny", "merged", "/srv/a"},
	} {
		if err := s.SavePolicy(ctx, store.MCPPolicy{
			Name: rule.effect + "-" + rule.id, Category: "files", Effect: rule.effect, Enabled: true, AllKeys: true, ConnectionIDs: []string{rule.id},
			FileRules: []store.MCPFileRule{{Side: "remote", Kind: "file", Path: rule.path, DeniedActions: map[string]bool{"browse": true}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	original := b.connections[0]
	for _, change := range []string{"platform", "alias"} {
		t.Run(change, func(t *testing.T) {
			b.connections[0] = original
			asked := false
			s.FileApprover = func(context.Context, ApprovalRequest) error {
				asked = true
				if change == "platform" {
					b.connections[0].OS = "darwin"
				} else {
					b.connections[0].CanonicalID = "merged"
				}
				return nil
			}
			out, err := testRequest(s, key.ID).Call(ctx, "files_stat", json.RawMessage(`{"connection_id":"c","path":"/srv/a"}`))
			if !asked || ErrorCode(err) != "intercepted" || out["entry"] != nil {
				t.Fatalf("asked=%v, entry=%v, err=%v", asked, out["entry"], err)
			}
		})
	}
}

func TestFileAllowWithoutCanonicalPaths(t *testing.T) {
	ctx := t.Context()
	fs := newMemRemoteFS()
	fs.files["/srv/b"] = []byte("public")
	canonical := false
	s, _, _ := newTestService(t, &testMCPBackend{
		connections: []Connection{
			{ConnectionInfo: ConnectionInfo{ID: "ftp", Protocol: "ftp", Identity: "one", CanonicalPaths: &canonical}},
			{ConnectionInfo: ConnectionInfo{ID: "ftps", Protocol: "ftps", Identity: "two", CanonicalPaths: &canonical}},
		},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return fs.client(), nil },
	})
	s.accepting.Store(true)
	key, _, err := s.CreateKey(ctx, store.MCPKey{Name: "agent", Grants: []store.MCPGrant{
		{ConnectionID: "ftp", EndpointDigest: "one", Read: true},
		{ConnectionID: "ftps", EndpointDigest: "two", Read: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, effect := range []string{"allow", "ask"} {
		if err := s.SavePolicy(ctx, store.MCPPolicy{
			Name: effect, Category: "files", Effect: effect, Enabled: true, AllConnections: true, AllKeys: true,
			FileRules: []store.MCPFileRule{{Side: "remote", Kind: "file", Path: "/srv/a", DeniedActions: map[string]bool{"read": true}}},
		}); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"ftp", "ftps"} {
			raw, _ := json.Marshal(map[string]string{"connection_id": id, "path": "/srv/b"})
			out, err := testRequest(s, key.ID).Call(ctx, "files_read", raw)
			if effect == "allow" && (err != nil || out["text"] != "public") {
				t.Errorf("%s: allow blocked authorized read: %v, %v", id, out, err)
			}
			if effect == "ask" && (ErrorCode(err) != "path_unverifiable" || out["text"] != nil) {
				t.Errorf("%s: approval rule not enforced: %v, %v", id, out, err)
			}
		}
	}
}

func newApprovalTransfer(t *testing.T, fs *memRemoteFS) (*app.App, *Controller, store.MCPKey, string, string) {
	t.Helper()
	ctx := t.Context()
	srv := startTestSSHServer(t, "secret", func(string) (string, string, int) { return "", "", 0 })
	a := bootHeadlessApp(t, app.Capabilities{EnableMCP: true,
		TransferOptions: &transfer.Options{OpenClient: func(context.Context, transfer.SessionSpec) (fileclient.Client, error) { return fs.client(), nil }},
		ConnOptions: &conn.Options{OpenSFTP: func(_ context.Context, ssh *sshclient.Connection, _ fileclient.SFTPOptions) (fileclient.Client, error) {
			release, err := ssh.Retain()
			if err != nil {
				return nil, err
			}
			c := fs.client()
			c.onClose = release
			return c, nil
		}},
	}, app.DesktopProfile())
	addr := net.JoinHostPort(srv.host, strconv.Itoa(srv.port))
	if err := a.Store().TrustHostKey(ctx, addr, &net.TCPAddr{IP: net.ParseIP(srv.host), Port: srv.port}, srv.hostPubKey); err != nil {
		t.Fatal(err)
	}
	addTestHost(t, a, profile.Endpoint{Config: profile.Config{ID: "sftp", Auth: "password"},
		Protocol: "sftp", Name: "test", Host: srv.host, Port: srv.port, User: "tester"}, "secret")
	ctrl, err := New(a, newTestServer, Options{QueuePolicyApprovals: true, ApprovalTimeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if err := ctrl.Configure(ctx, Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}); err != nil {
		t.Fatal(err)
	}
	conns, err := ctrl.Backend().Connections(ctx)
	if err != nil || len(conns) != 1 {
		t.Fatalf("connections: %v, %v", conns, err)
	}
	dir, dest := t.TempDir(), t.TempDir()
	key, _, err := ctrl.CreateKey(ctx, store.MCPKey{Name: "test", UploadDirs: []string{dir}, DownloadDirs: []string{dest}, Grants: []store.MCPGrant{{ConnectionID: "sftp", EndpointDigest: conns[0].Identity, Read: true, Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	return a, ctrl, key, dir, dest
}

func TestTransferPolicyApprovalBothDirections(t *testing.T) {
	ctx := t.Context()
	a, ctrl, key, dir, dest := newApprovalTransfer(t, newMemRemoteFS())
	src := filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.SavePolicy(ctx, store.MCPPolicy{Name: "review", Category: "files", Effect: "ask", AllConnections: true, AllKeys: true, Enabled: true, FileRules: []store.MCPFileRule{
		{Side: "remote", Kind: "dir", Path: "/srv", IncludeSubdirs: true, DeniedActions: map[string]bool{"read": true, "create": true}},
		{Side: "local", Kind: "file", Path: src, DeniedActions: map[string]bool{"read": true}},
		{Side: "local", Kind: "dir", Path: dest, IncludeSubdirs: true, DeniedActions: map[string]bool{"create": true}},
	}}); err != nil {
		t.Fatal(err)
	}
	q := ctrl.Approvals()
	blocked := filepath.Join(dest, "blocked")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"upload", "reject download", "download"} {
		tool, local, remote, sourceSide, targetSide := "files_upload", src, "/srv", "local", "remote"
		if scenario != "upload" {
			tool, local, remote, sourceSide, targetSide = "files_download", dest, "/srv/a", "remote", "local"
		}
		status := "completed"
		if scenario == "reject download" {
			local, status = blocked, "failed"
		}
		args, _ := json.Marshal(map[string]string{"connection_id": "sftp", "path": remote, "local_path": local, "conflict": "error"})
		done := make(chan error, 1)
		go func() { _, err := testRequest(ctrl.Service(), key.ID).Call(ctx, tool, args); done <- err }()
		var opID string
		for step, pair := range [][2]string{{sourceSide, "read"}, {targetSide, "create"}} {
			waitUntil(t, 2*time.Second, func() bool {
				if opID != "" {
					op, err := a.Store().MCPOperation(ctx, opID)
					if err == nil && op.Error != "" {
						t.Fatalf("transfer stopped before approval: %v %s", op.Status, op.Error)
					}
				}
				return q.Len() > 0
			}, tool+" "+pair[0]+" "+pair[1])
			req := q.PendingApprovals()[0]
			wantLocal, err := filepath.EvalSymlinks(local)
			if err != nil {
				t.Fatal(err)
			}
			wantRemote := remote
			if step == 1 {
				if tool == "files_download" {
					wantLocal = filepath.Join(wantLocal, "a")
				} else {
					wantRemote = "/srv/a"
				}
			}
			if req.Tool != tool || req.Side != pair[0] || req.Action != pair[1] || req.Conflict != "error" || req.ApprovedSteps != step || step > 0 && req.TaskID == 0 {
				t.Fatalf("wrong approval: %+v", req)
			}
			if req.LocalPath != wantLocal || req.RemotePath != wantRemote {
				t.Fatalf("approval paths %q and %q, want %q and %q", req.LocalPath, req.RemotePath, wantLocal, wantRemote)
			}
			opID = req.OperationID
			if scenario == "upload" && req.Side == targetSide {
				// A worker can reach its approval before its start notification is delivered.
				tasks := a.Transfer().Snapshot().Tasks
				if len(tasks) != 1 || tasks[0].State != transfer.Running {
					t.Fatalf("expected one active upload, got %+v", tasks)
				}
				ctrl.handleTransferStateChange(tasks[0], nil)
				if err := a.PersistWriter().Flush(ctx); err != nil {
					t.Fatal(err)
				}
				task, err := a.Store().MCPTask(ctx, tasks[0].ID)
				if err != nil || task.State != "waiting_user" {
					t.Fatalf("late start notification overwrote approval: %+v, %v", task, err)
				}
			}
			if scenario == "reject download" && req.Side == targetSide {
				q.Deny(req.ID, "")
			} else {
				q.Approve(req.ID)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 3*time.Second, func() bool {
			op, err := a.Store().MCPOperation(ctx, opID)
			if err == nil && op.Status == "failed" && status != "failed" {
				t.Fatalf("transfer failed: %s", op.Error)
			}
			return err == nil && op.Status == status && q.Len() == 0
		}, tool+" completion")
		op, err := a.Store().MCPOperation(ctx, opID)
		if err != nil || len(op.Hits) != 2 {
			t.Fatalf("%s: expected a source and a target rule, got %v, %v", tool, op.Hits, err)
		}
	}
	if entries, err := os.ReadDir(blocked); err != nil || len(entries) != 0 {
		t.Fatalf("rejected download left files: %v, %v", entries, err)
	}
	if body, err := os.ReadFile(filepath.Join(dest, "a")); err != nil || string(body) != "abc" {
		t.Fatalf("download: %s, %v", body, err)
	}
}

func TestUnresolvableFileRule(t *testing.T) {
	ctx := t.Context()
	s, _, _ := newTestService(t, &testMCPBackend{})
	client := &mockFileClient{statFn: func(_ context.Context, p string) (fileclient.Entry, error) {
		return fileclient.Entry{Symlink: p == "/srv/current"}, nil
	}}
	for _, tc := range []struct{ effect, rule, want string }{
		{"allow", "/srv/current", ""},
		{"ask", "/srv/a", "approval_required"},
		{"deny", "/srv/current", "path_unverifiable"},
	} {
		if err := s.SavePolicy(ctx, store.MCPPolicy{Name: tc.effect, Effect: tc.effect, Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
			FileRules: []store.MCPFileRule{{Side: "remote", Kind: "file", Path: tc.rule, DeniedActions: map[string]bool{"read": true}}}}); err != nil {
			t.Fatal(err)
		}
		err := s.CheckFile(ctx, "key", "conn", "remote", "/srv/a", "read", client)
		if tc.want == "" && err != nil || tc.want != "" && ErrorCode(err) != tc.want {
			t.Errorf("after adding %s: got %v, want %q", tc.effect, err, tc.want)
		}
	}
}

func TestTransferApprovalResolvesConflicts(t *testing.T) {
	ctx := t.Context()
	fs := newMemRemoteFS()
	fs.files["/srv/a.txt"] = []byte("original")
	a, ctrl, key, dir, _ := newApprovalTransfer(t, fs)
	src := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(src, []byte("incoming"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, effect := range []string{"allow", "ask"} {
		if err := ctrl.SavePolicy(ctx, store.MCPPolicy{Name: effect, Effect: effect, Category: "files", Enabled: true, AllKeys: true, AllConnections: true,
			FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/srv", IncludeSubdirs: true, DeniedActions: map[string]bool{"create": true, "write": true}}}}); err != nil {
			t.Fatal(err)
		}
	}
	q := ctrl.Approvals()
	for _, tc := range []struct{ conflict, status, action, path string }{
		{"skip", "completed", "", ""},
		{"error", "failed", "", ""},
		{"rename", "completed", "create", "/srv/a (2).txt"},
		{"overwrite", "completed", "write", "/srv/a.txt"},
	} {
		args, _ := json.Marshal(map[string]string{"connection_id": "sftp", "path": "/srv", "local_path": src, "conflict": tc.conflict})
		out, err := testRequest(ctrl.Service(), key.ID).Call(ctx, "files_upload", args)
		if err != nil {
			t.Fatal(err)
		}
		id := out["operation_id"].(string)
		decisions := 0
		waitUntil(t, 3*time.Second, func() bool {
			for _, req := range q.PendingApprovals() {
				decisions++
				if req.Action != tc.action || req.Path != tc.path || req.RemotePath != tc.path || req.Policies != "ask · v1" {
					q.Deny(req.ID, "")
					t.Fatalf("%s: unexpected approval %s %q (%s)", tc.conflict, req.Action, req.Path, req.Policies)
				}
				q.Approve(req.ID)
			}
			op, err := a.Store().MCPOperation(ctx, id)
			if err != nil || op.FinishedAt.IsZero() {
				return false
			}
			wantDecisions := 0
			if tc.action != "" {
				wantDecisions = 1
			}
			if op.Status != tc.status || decisions != wantDecisions || len(op.Hits) != 2*wantDecisions {
				t.Fatalf("%s: status=%s, error=%s, approvals=%d, hits=%+v", tc.conflict, op.Status, op.Error, decisions, op.Hits)
			}
			return true
		}, tc.conflict)
		if tc.conflict == "skip" {
			files, _, counts, err := a.Store().MCPFileSummary(ctx, id, 10, 0)
			if err != nil || counts["skipped"] != 2 || !slices.ContainsFunc(files, func(f store.MCPFileEvent) bool { return f.Side == "remote" && f.Path == "/srv/a.txt" }) {
				t.Fatalf("skip lost its audit paths: %v, %v", files, err)
			}
		}
		fs.mu.Lock()
		original, renamed := string(fs.files["/srv/a.txt"]), string(fs.files["/srv/a (2).txt"])
		fs.mu.Unlock()
		wantOriginal := "original"
		if tc.conflict == "overwrite" {
			wantOriginal = "incoming"
		}
		if original != wantOriginal || tc.conflict == "rename" && renamed != "incoming" {
			t.Fatalf("%s: original=%q, renamed=%q", tc.conflict, original, renamed)
		}
	}
}
