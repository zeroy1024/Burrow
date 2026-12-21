package mcp

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	mcpapp "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	_ "modernc.org/sqlite"
)

type testMCPBackend struct {
	mcpapp.Backend
	connections []mcpapp.Connection
	openCalls   atomic.Int32
	execFn      func(context.Context, mcpapp.Connection, string, func(bool, []byte)) (sshclient.ExecResult, error)
}

func (b *testMCPBackend) Available(context.Context) error             { return nil }
func (b *testMCPBackend) Quiesce(context.Context, string, bool) error { return nil }
func (b *testMCPBackend) Connections(context.Context) ([]mcpapp.Connection, error) {
	return b.connections, nil
}
func (b *testMCPBackend) OpenFiles(context.Context, mcpapp.Connection) (fileclient.Client, error) {
	b.openCalls.Add(1)
	return nil, errors.New("unexpected file access")
}
func (b *testMCPBackend) Exec(ctx context.Context, c mcpapp.Connection, command string, observe func(bool, []byte)) (sshclient.ExecResult, error) {
	return b.execFn(ctx, c, command, observe)
}

func newTestService(t *testing.T, backend mcpapp.Backend) (*mcpapp.Service, *store.Store, string) {
	t.Helper()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "burrow.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := mcpapp.NewService(ctx, db, backend, "test", nil, NewServer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, db, dbPath
}

func TestHTTPLoopbackHostAndOriginNormalization(t *testing.T) {
	s, _, _ := newTestService(t, &testMCPBackend{})
	_, secret, err := s.CreateKey(t.Context(), store.MCPKey{Name: "local agent"})
	if err != nil {
		t.Fatal(err)
	}
	const initRequest = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	for _, tc := range []struct {
		name, listen, host, origin string
		status                     int
	}{
		{"uppercase request host", "localhost", "LOCALHOST:7801", "http://LOCALHOST:7801", http.StatusOK},
		{"localhost casing", "LOCALHOST", "localhost:7801", "http://LocalHost:7801", http.StatusOK},
		{"IPv6 spelling", "[::1]", "[0:0:0:0:0:0:0:1]:7801", "http://[0:0:0:0:0:0:0:1]:7801", http.StatusOK},
		{"configured IPv4 mapping", "[::ffff:127.0.0.2]", "127.0.0.2:7801", "http://127.0.0.2:7801", http.StatusOK},
		{"unconfigured loopback", "localhost", "127.0.0.2:7801", "http://127.0.0.2:7801", http.StatusForbidden},
		{"different origin host", "localhost", "localhost:7801", "http://127.0.0.1:7801", http.StatusForbidden},
		{"different origin port", "localhost", "LOCALHOST:7801", "http://localhost:7802", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initRequest))
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Authorization", "Bearer "+secret)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			rec := httptest.NewRecorder()
			handler(mcpapp.Config{Host: tc.listen, Port: 7801}, s.Protocol()).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}

func TestHTTPAuthOriginAndBatchRejection(t *testing.T) {
	ctx := t.Context()
	backend := &testMCPBackend{
		connections: []mcpapp.Connection{{ConnectionInfo: mcpapp.ConnectionInfo{ID: "c1", Name: "server", Protocol: "sftp", Host: "example.com", Port: 22, User: "alice", Identity: "id1"}}},
	}
	s, db, _ := newTestService(t, backend)

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	cfg := mcpapp.Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}
	startReserved(t, s, cfg, ln)

	_, secret, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "agent",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Read: true, Write: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	handler := handler(cfg, s.Protocol())
	host := net.JoinHostPort("127.0.0.1", ln.Addr().String()[strings.LastIndexByte(ln.Addr().String(), ':')+1:])
	validInit := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`

	// 1. Wrong Host -> 403.
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(validInit))
	req.Host = "evil.example:" + host[strings.LastIndexByte(host, ':')+1:]
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad Host status = %d, want 403", rec.Code)
	}

	// 2. Multiple Origin headers -> 403.
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(validInit))
	req.Host = host
	req.Header.Add("Origin", "http://"+host)
	req.Header.Add("Origin", "http://evil.example")
	req.Header.Set("Authorization", "Bearer "+secret)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("multi-Origin status = %d, want 403", rec.Code)
	}

	// 3. Invalid Origin -> 403.
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(validInit))
	req.Host = host
	req.Header.Set("Origin", "https://"+host)
	req.Header.Set("Authorization", "Bearer "+secret)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("https Origin status = %d, want 403", rec.Code)
	}

	// 4. Missing Bearer token -> 401 with WWW-Authenticate.
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(validInit))
	req.Host = host
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("missing auth status = %d, header = %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}

	// 5. Valid Host + Origin + Bearer -> 200 OK.
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(validInit))
	req.Host = host
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid request status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 6. JSON-RPC batch array -> 400 Bad Request, never executes files_read or leaks content, and sanitizes files_write text in audit.
	batchBody := `[
		{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"files_read","arguments":{"connection_id":"c1","path":"/secret.txt"}}},
		{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"files_write","arguments":{"connection_id":"c1","path":"/out.txt","text":"TOP_SECRET_WRITE","mode":"create"}}}
	]`
	req = httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(batchBody))
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("batch status = %d, want 400", rec.Code)
	}
	if backend.openCalls.Load() != 0 {
		t.Fatalf("OpenFiles called %d times on rejected batch", backend.openCalls.Load())
	}
	ops, _, err := db.MCPOperations(ctx, store.MCPOperationFilter{Limit: 10})
	if err != nil || len(ops) == 0 {
		t.Fatalf("MCPOperations: err=%v len=%d", err, len(ops))
	}
	payload, err := db.MCPPayload(ctx, ops[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload.Request), "TOP_SECRET_WRITE") || !strings.Contains(string(payload.Request), "file_body_omitted") {
		t.Fatalf("batch audit request leaked or did not omit write body: %s", payload.Request)
	}
	if strings.Contains(string(payload.Response), "files_read") {
		t.Fatalf("batch audit response unexpected: %s", payload.Response)
	}
}

func TestFailedAuthAuditContentionKeepsActiveOperation(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	releaseExec := make(chan struct{})
	backend := &testMCPBackend{
		connections: []mcpapp.Connection{{ConnectionInfo: mcpapp.ConnectionInfo{ID: "c1", Name: "ssh", Protocol: "ssh", Host: "example.com", Port: 22, User: "u", Identity: "id1"}}},
		execFn: func(execCtx context.Context, _ mcpapp.Connection, _ string, _ func(bool, []byte)) (sshclient.ExecResult, error) {
			close(started)
			select {
			case <-releaseExec:
				code := 0
				return sshclient.ExecResult{ExitCode: &code}, nil
			case <-execCtx.Done():
				return sshclient.ExecResult{}, execCtx.Err()
			}
		},
	}
	s, _, dbPath := newTestService(t, backend)

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	cfg := mcpapp.Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}
	startReserved(t, s, cfg, ln)

	_, secret, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "agent",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Exec: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Keep an authorized call running during a failed authentication audit.
	caller, err := s.Protocol().Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Release()
	request, err := caller.BeginAudit(ctx, http.MethodPost, []byte(`{"method":"tools/call","params":{"name":"ssh_exec"}}`), false)
	if err != nil {
		t.Fatal(err)
	}
	execErrCh := make(chan error, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"connection_id": "c1", "command": "sleep 1"})
		_, err := request.Call(ctx, "ssh_exec", raw)
		request.FinishAudit(ctx, mcpapp.Response{Status: http.StatusOK})
		execErrCh <- err
	}()
	select {
	case <-started:
	case err := <-execErrCh:
		t.Fatalf("authorized operation did not start: %v", err)
	}

	// Hold an external SQLite write lock across the 2s failed-auth audit timeout
	// so failed-auth audit hits contention; active ops must NOT be faulted.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	tx, err := rawDB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO settings(key, value) VALUES('test_lock', '1')"); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}

	handler := handler(cfg, s.Protocol())
	host := ln.Addr().String()
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader("{}"))
	req.Host = host
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("failed-auth audit contention status = %d, want 503", rec.Code)
	}
	if !s.Accepting() {
		t.Fatalf("failed-auth audit contention triggered storageFault: accepting=%v", s.Accepting())
	}

	// Finish the active operation cleanly (it must NOT have been cancelled).
	close(releaseExec)
	if err := <-execErrCh; err != nil {
		t.Fatalf("active authorized op failed due to failed-auth contention: %v", err)
	}
}

func TestPreAuthRateLimitAndValidKey(t *testing.T) {
	// Create the service inside the fake clock so slow SQLite audit writes
	// cannot refill the bucket between requests.
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newTestService(t, &testMCPBackend{})
		cfg := mcpapp.Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30}
		_, secret, err := s.CreateKey(t.Context(), store.MCPKey{Name: "active"})
		if err != nil {
			t.Fatal(err)
		}

		h := handler(cfg, s.Protocol())
		checkMissingKey := func(want int) {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7801/mcp", strings.NewReader("{}"))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Fatalf("missing key: status=%d, want %d, body=%s", rec.Code, want, rec.Body)
			}
			if want == http.StatusTooManyRequests && rec.Header().Get("Retry-After") != "1" {
				t.Fatalf("rate limit: Retry-After=%q, want 1", rec.Header().Get("Retry-After"))
			}
		}
		for range 20 {
			checkMissingKey(http.StatusUnauthorized)
		}
		checkMissingKey(http.StatusTooManyRequests)

		validInit := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7801/mcp", strings.NewReader(validInit))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("valid key locked out while rate-limited: status=%d body=%s", rec.Code, rec.Body.String())
		}
		// Serving the valid key must not clear the failed-auth limit.
		checkMissingKey(http.StatusTooManyRequests)
	})
}

func TestAgentHitsWithFewerMatches(t *testing.T) {
	// agentHits does not panic when Failure.Hits exceeds Failure.Matches.
	hits := agentHits(&mcpapp.Failure{
		Code: "approval_denied",
		Hits: []store.MCPHit{{PolicyID: "p1", Name: "P1", Version: 1, Category: "command", Rule: "rm", Action: "exec"}},
	})
	if len(hits) != 1 || hits[0]["policy_id"] != "p1" {
		t.Fatalf("agentHits mismatch: %+v", hits)
	}
}

func TestToolDiscoveryAndCallsFollowCurrentGrants(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	backend := &testMCPBackend{
		connections: []mcpapp.Connection{{ConnectionInfo: mcpapp.ConnectionInfo{ID: "demo", Name: "demo", Protocol: "ssh", Identity: "server-1"}}},
		execFn: func(context.Context, mcpapp.Connection, string, func(bool, []byte)) (sshclient.ExecResult, error) {
			calls.Add(1)
			code := 0
			return sshclient.ExecResult{Stdout: []byte("ok"), ExitCode: &code}, nil
		},
	}
	s, db, addr, _ := startTestHTTPService(t, backend)
	key, secret, err := s.CreateKey(ctx, store.MCPKey{Name: "agent", Grants: []store.MCPGrant{
		{ConnectionID: "demo", Read: true, Write: true, Exec: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, _, _ := s.Status()
	h := handler(cfg, s.Protocol())
	type result struct {
		Tools             []struct{ Name, Description string }
		IsError           bool
		StructuredContent struct {
			OperationID string `json:"operation_id"`
			Stdout      string
			Error       struct{ Code string }
		}
	}
	post := func(body string, want int) result {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-03-26")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("status %d, want %d", rec.Code, want)
		}
		var reply struct{ Result result }
		if want == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
		}
		return reply.Result
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	checkTools := func(want []string) {
		t.Helper()
		var names []string
		for _, tool := range post(list, http.StatusOK).Tools {
			if tool.Description == "" {
				t.Errorf("missing description for %s", tool.Name)
			}
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Fatalf("tools %v, want %v", names, want)
		}
	}
	checkTools([]string{"connections_list", "files_download", "files_list", "files_read", "files_stat", "files_upload", "files_write", "ssh_exec", "tasks_cancel", "tasks_get", "tasks_list"})
	checkCall := func(name, code string) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":{"connection_id":"demo","command":"echo ok"}}}`
		reply := post(body, http.StatusOK)
		out := reply.StructuredContent
		if reply.IsError != (code != "") || out.Error.Code != code || code == "" && out.Stdout != "ok" {
			t.Fatalf("%s: result %+v", name, reply)
		}
		op, err := db.MCPOperation(ctx, out.OperationID)
		if err != nil || op.Action != name || op.KeyID != key.ID || op.ErrorCode != code || op.FinishedAt.IsZero() {
			t.Fatalf("%s: operation %+v, error %v", name, op, err)
		}
		payload, err := db.MCPPayload(ctx, op.ID)
		if err != nil || len(payload.Request) == 0 || !bytes.Contains(payload.Response, []byte(op.ID)) {
			t.Fatalf("%s: incomplete request/response for %s: %v", name, op.ID, err)
		}
	}
	checkCall("ssh_exec", "")
	key.Grants[0].Exec, key.Grants[0].Write = false, false
	if err := s.UpdateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	checkTools([]string{"connections_list", "files_download", "files_list", "files_read", "files_stat", "tasks_cancel", "tasks_get", "tasks_list"})
	checkCall("ssh_exec", "permission_denied")
	checkCall("unknown", "unknown_tool")
	if calls.Load() != 1 {
		t.Fatalf("backend executed %d times", calls.Load())
	}
	if err := s.SetKeyState(ctx, key.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	post(list, http.StatusUnauthorized)
}
