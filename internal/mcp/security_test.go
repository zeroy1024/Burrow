package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	_ "modernc.org/sqlite"
)

type mockFileClient struct {
	mu           sync.Mutex
	statFn       func(context.Context, string) (fileclient.Entry, error)
	readDirFn    func(context.Context, string) ([]fileclient.Entry, error)
	openReadFn   func(context.Context, string, int64) (io.ReadCloser, error)
	resolveCanFn func(context.Context, string) (string, error)
	doneCh       chan struct{}
	closed       atomic.Bool
}

func (c *mockFileClient) InitialPath(context.Context) (string, error) { return "/", nil }
func (c *mockFileClient) ReadDir(ctx context.Context, p string) ([]fileclient.Entry, error) {
	if c.readDirFn != nil {
		return c.readDirFn(ctx, p)
	}
	return nil, nil
}
func (c *mockFileClient) Stat(ctx context.Context, p string) (fileclient.Entry, error) {
	if c.statFn != nil {
		return c.statFn(ctx, p)
	}
	return fileclient.Entry{}, fs.ErrNotExist
}
func (c *mockFileClient) OpenRead(ctx context.Context, p string, off int64) (io.ReadCloser, error) {
	if c.openReadFn != nil {
		return c.openReadFn(ctx, p, off)
	}
	return io.NopCloser(strings.NewReader("")), nil
}
func (c *mockFileClient) OpenWrite(context.Context, string, int64, bool) (io.WriteCloser, error) {
	return nil, errors.New("unsupported")
}
func (c *mockFileClient) Mkdir(context.Context, string) error { return errors.New("unsupported") }
func (c *mockFileClient) Rename(context.Context, string, string, ...fileclient.RenameOptions) error {
	return errors.New("unsupported")
}
func (c *mockFileClient) Remove(context.Context, string, bool) error {
	return errors.New("unsupported")
}
func (c *mockFileClient) Done() <-chan struct{} {
	if c.doneCh != nil {
		return c.doneCh
	}
	return make(chan struct{})
}
func (c *mockFileClient) Close() error {
	c.closed.Store(true)
	return nil
}
func (c *mockFileClient) ResolveCanonicalDirectory(ctx context.Context, p string) (string, error) {
	if c.resolveCanFn != nil {
		return c.resolveCanFn(ctx, p)
	}
	return path.Clean(p), nil
}

type testMCPBackend struct {
	connections   []Connection
	connectionsFn func(context.Context) ([]Connection, error)
	openFilesFn   func(context.Context, Connection) (fileclient.Client, error)
	execFn        func(context.Context, Connection, string, func(bool, []byte)) (sshclient.ExecResult, error)
	writeTextFn   func(context.Context, Connection, string, string, string, func(context.Context, fileclient.Client, string) error) error
	openCalls     atomic.Int32
}

func (b *testMCPBackend) Available(context.Context) error { return nil }
func (b *testMCPBackend) Connections(ctx context.Context) ([]Connection, error) {
	if b.connectionsFn != nil {
		return b.connectionsFn(ctx)
	}
	return b.connections, nil
}
func (b *testMCPBackend) OpenFiles(ctx context.Context, c Connection) (fileclient.Client, error) {
	b.openCalls.Add(1)
	if b.openFilesFn != nil {
		return b.openFilesFn(ctx, c)
	}
	return &mockFileClient{}, nil
}
func (b *testMCPBackend) Exec(ctx context.Context, c Connection, cmd string, obs func(bool, []byte)) (sshclient.ExecResult, error) {
	if b.execFn != nil {
		return b.execFn(ctx, c, cmd, obs)
	}
	return sshclient.ExecResult{}, nil
}
func (b *testMCPBackend) WriteText(ctx context.Context, c Connection, p, text, mode string, check func(context.Context, fileclient.Client, string) error) error {
	if b.writeTextFn != nil {
		return b.writeTextFn(ctx, c, p, text, mode, check)
	}
	return nil
}
func (b *testMCPBackend) Enqueue(context.Context, TransferRequest) (store.MCPTask, error) {
	return store.MCPTask{}, nil
}
func (b *testMCPBackend) ControlTask(context.Context, int, string) error { return nil }
func (b *testMCPBackend) Quiesce(context.Context, string, bool) error    { return nil }

func newTestService(t *testing.T, backend Backend) (*Service, *store.Store, string) {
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
	s, err := NewService(ctx, db, backend, "test", nil)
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
			s.Handler(Config{Host: tc.listen, Port: 7801}).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}

func TestHTTPAuthOriginAndBatchRejection(t *testing.T) {
	ctx := t.Context()
	backend := &testMCPBackend{
		connections: []Connection{{ID: "c1", Name: "server", Protocol: "sftp", Host: "example.com", Port: 22, User: "alice", Identity: "id1"}},
	}
	s, db, _ := newTestService(t, backend)

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	cfg := Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}
	s.config = cfg
	s.serve(cfg, ln)

	_, secret, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "agent",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Read: true, Write: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	handler := s.Handler(cfg)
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

func TestRemoteDotSegmentsSymlinkAndNonRecursiveDirPolicy(t *testing.T) {
	ctx := t.Context()

	// decodeInput rejects remote paths with . or .. segments across file tools.
	for _, tool := range []string{"files_stat", "files_list", "files_read", "files_write", "files_upload", "files_download"} {
		for _, bad := range []string{"/dir/../secret", "/./secret", "/..", "/."} {
			raw, _ := json.Marshal(map[string]any{
				"connection_id": "c1",
				"path":          bad,
				"local_path":    filepath.Join(t.TempDir(), "x"),
				"text":          "hi",
				"mode":          "create",
				"conflict":      "error",
			})
			if _, err := decodeInput(tool, raw); err == nil {
				t.Fatalf("decodeInput(%q, %q) unexpectedly succeeded", tool, bad)
			}
		}
	}

	// Set up remote file client with symlink alias /alias -> /protected.
	client := &mockFileClient{
		statFn: func(_ context.Context, p string) (fileclient.Entry, error) {
			switch p {
			case "/alias":
				return fileclient.Entry{Name: "alias", Symlink: true}, nil
			case "/alias/secret.txt", "/protected/secret.txt", "/etc/passwd", "/etc/sub/deep", "/top", "/a/b":
				return fileclient.Entry{Name: path.Base(p), Size: 5, Mode: 0644, ModeKnown: true}, nil
			case "/etc", "/etc/sub", "/protected", "/", "/a":
				return fileclient.Entry{Name: path.Base(p), Directory: true, Mode: fs.ModeDir | 0755, ModeKnown: true}, nil
			default:
				return fileclient.Entry{}, fs.ErrNotExist
			}
		},
		resolveCanFn: func(_ context.Context, p string) (string, error) {
			if p == "/alias" {
				return "/protected", nil
			}
			return path.Clean(p), nil
		},
		openReadFn: func(_ context.Context, _ string, _ int64) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("hello")), nil
		},
	}

	backend := &testMCPBackend{
		connections: []Connection{{ID: "c1", Name: "ftps-srv", Protocol: "ftps", Host: "example.com", Port: 21, User: "u", Identity: "id1"}},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) {
			return client, nil
		},
	}
	s, _, _ := newTestService(t, backend)
	cfg := Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30}
	s.config = cfg
	s.accepting.Store(true)

	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "k1",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Read: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Policy 1: protect /protected recursively.
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "protect-dir", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/protected", IncludeSubdirs: true, DeniedActions: map[string]bool{"read": true, "browse": true}}},
	}); err != nil {
		t.Fatal(err)
	}

	// Reading /alias/secret.txt resolves /alias -> /protected, so it must be intercepted!
	rawRead, _ := json.Marshal(map[string]any{"connection_id": "c1", "path": "/alias/secret.txt"})
	if _, err := s.Call(ctx, key.ID, "files_read", rawRead); errorCode(err) != "intercepted" {
		t.Fatalf("files_read(/alias/secret.txt) code = %q (%v), want intercepted", errorCode(err), err)
	}

	// Policy 2: non-recursive dir rule on /etc must block /etc and /etc/passwd, allow /etc/sub/deep.
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "etc-shallow", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/etc", IncludeSubdirs: false, DeniedActions: map[string]bool{"read": true, "browse": true}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "remote", "/etc", "browse", client); errorCode(err) != "intercepted" {
		t.Fatalf("CheckFile(/etc) = %v, want intercepted", err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "remote", "/etc/passwd", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("CheckFile(/etc/passwd) = %v, want intercepted", err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "remote", "/etc/sub/deep", "read", client); err != nil {
		t.Fatalf("CheckFile(/etc/sub/deep) = %v, want nil", err)
	}

	// Policy 3: non-recursive dir rule on / must block /top (depth 1), allow /a/b (depth 2).
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "root-shallow", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/", IncludeSubdirs: false, DeniedActions: map[string]bool{"read": true}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "remote", "/top", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("CheckFile(/top) = %v, want intercepted", err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "remote", "/a/b", "read", client); err != nil {
		t.Fatalf("CheckFile(/a/b) = %v, want nil", err)
	}

	// Local non-recursive dir rule must block direct child and allow grandchild.
	localDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "local-shallow", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "local", Kind: "dir", Path: localDir, IncludeSubdirs: false, DeniedActions: map[string]bool{"read": true}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "local", filepath.Join(localDir, "child.txt"), "read", nil); errorCode(err) != "intercepted" {
		t.Fatalf("local direct child = %v, want intercepted", err)
	}
	if err := s.CheckFile(ctx, key.ID, "c1", "local", filepath.Join(localDir, "sub", "grand.txt"), "read", nil); err != nil {
		t.Fatalf("local grandchild = %v, want nil", err)
	}

	// Bounded read on FTPS with closed initial client must reopen for post-read checkFile.
	doneCh := make(chan struct{})
	close(doneCh)
	var reopened bool
	ftpsInitial := &mockFileClient{
		doneCh: doneCh,
		statFn: func(_ context.Context, p string) (fileclient.Entry, error) {
			if p == "/a" {
				return fileclient.Entry{Name: "a", Directory: true, Mode: fs.ModeDir | 0755, ModeKnown: true}, nil
			}
			return fileclient.Entry{Name: "notes.txt", Size: 100, Mode: 0644, ModeKnown: true}, nil
		},
		openReadFn: func(_ context.Context, _ string, _ int64) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("0123456789")), nil
		},
	}
	ftpsReopened := &mockFileClient{
		statFn: ftpsInitial.statFn,
		resolveCanFn: func(_ context.Context, p string) (string, error) {
			reopened = true
			return path.Clean(p), nil
		},
	}
	calls := 0
	backend.openFilesFn = func(context.Context, Connection) (fileclient.Client, error) {
		calls++
		if calls == 1 {
			return ftpsInitial, nil
		}
		return ftpsReopened, nil
	}
	readBounded, _ := json.Marshal(map[string]any{"connection_id": "c1", "path": "/a/notes.txt", "length": 4})
	res, err := s.Call(ctx, key.ID, "files_read", readBounded)
	if err != nil {
		t.Fatalf("bounded ftps read: %v", err)
	}
	if !reopened || res["text"] != "0123" {
		t.Fatalf("ftps reopen = %v, text = %v", reopened, res["text"])
	}
}

func TestPreAuthRateLimitAndNoStorageFaultCascade(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	releaseExec := make(chan struct{})
	backend := &testMCPBackend{
		connections: []Connection{{ID: "c1", Name: "ssh", Protocol: "ssh", Host: "example.com", Port: 22, User: "u", Identity: "id1"}},
		execFn: func(execCtx context.Context, _ Connection, _ string, _ func(bool, []byte)) (sshclient.ExecResult, error) {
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
	cfg := Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}
	s.config = cfg
	s.serve(cfg, ln)

	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "agent",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Exec: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Start an active authorized operation in the background.
	execErrCh := make(chan error, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"connection_id": "c1", "command": "sleep 1"})
		_, err := s.Call(ctx, key.ID, "ssh_exec", raw)
		execErrCh <- err
	}()
	<-started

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

	handler := s.Handler(cfg)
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
	if s.fault.Load() || !s.Accepting() {
		t.Fatalf("failed-auth audit contention triggered storageFault: fault=%v accepting=%v", s.fault.Load(), s.Accepting())
	}

	// Finish the active operation cleanly (it must NOT have been cancelled).
	close(releaseExec)
	if err := <-execErrCh; err != nil {
		t.Fatalf("active authorized op failed due to failed-auth contention: %v", err)
	}

	// Flood unauthenticated requests: pre-auth rate limiter must return 429.
	saw429 := false
	for range 30 {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader("{}"))
		req.Host = host
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			saw429 = true
			break
		}
	}
	if !saw429 {
		t.Fatal("unauthenticated request flood never triggered 429 rate limit")
	}
	if s.fault.Load() || !s.Accepting() {
		t.Fatalf("rate-limited flood faulted service: fault=%v accepting=%v", s.fault.Load(), s.Accepting())
	}
}

func TestCommandPolicyCacheUpdatesAcrossVersions(t *testing.T) {
	ctx := t.Context()
	backend := &testMCPBackend{
		connections: []Connection{{ID: "c1", Name: "ssh", Protocol: "ssh", Host: "example.com", Port: 22, User: "u", Identity: "id1"}},
	}
	s, _, _ := newTestService(t, backend)
	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "k1",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Exec: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := store.MCPPolicy{
		Name: "cmd-cache", Category: "ssh", Enabled: true, AllConnections: true, AllKeys: true,
		CommandRules: []store.MCPCommandRule{
			{Mode: "command", Pattern: "rm -rf"},
			{Mode: "regex", Pattern: `mkfs\.\w+`},
		},
	}
	if err := s.SavePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	policies, err := s.Store.MCPPolicies(ctx)
	if err != nil || len(policies) != 1 {
		t.Fatal(err)
	}
	p = policies[0]

	if err := s.CheckCommand(ctx, key.ID, "c1", "rm -rf /tmp/x"); errorCode(err) != "intercepted" {
		t.Fatalf("CheckCommand v1 command = %v, want intercepted", err)
	}
	if err := s.CheckCommand(ctx, key.ID, "c1", "mkfs.ext4 /dev/sda1"); errorCode(err) != "intercepted" {
		t.Fatalf("CheckCommand v1 regex = %v, want intercepted", err)
	}
	s.policyMu.Lock()
	entry, ok := s.policyCache[p.ID]
	s.policyMu.Unlock()
	if !ok || entry.version != 1 {
		t.Fatalf("policy cache v1 missing: ok=%v entry=%+v", ok, entry)
	}

	p.Version = 2
	p.CommandRules = []store.MCPCommandRule{{Mode: "command", Pattern: "shutdown"}}
	if err := s.SavePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCommand(ctx, key.ID, "c1", "rm -rf /tmp/x"); err != nil {
		t.Fatalf("CheckCommand v2 old rule still matched: %v", err)
	}
	if err := s.CheckCommand(ctx, key.ID, "c1", "shutdown -h now"); errorCode(err) != "intercepted" {
		t.Fatalf("CheckCommand v2 new rule = %v, want intercepted", err)
	}
	s.policyMu.Lock()
	entry, ok = s.policyCache[p.ID]
	s.policyMu.Unlock()
	if !ok || entry.version != 2 {
		t.Fatalf("policy cache v2 missing: ok=%v entry=%+v", ok, entry)
	}
}

type nonCanonicalProbeClient struct {
	inner *mockFileClient
}

func (c *nonCanonicalProbeClient) InitialPath(ctx context.Context) (string, error) {
	return c.inner.InitialPath(ctx)
}
func (c *nonCanonicalProbeClient) ReadDir(ctx context.Context, p string) ([]fileclient.Entry, error) {
	return c.inner.ReadDir(ctx, p)
}
func (c *nonCanonicalProbeClient) Stat(ctx context.Context, p string) (fileclient.Entry, error) {
	return c.inner.Stat(ctx, p)
}
func (c *nonCanonicalProbeClient) OpenRead(ctx context.Context, p string, o int64) (io.ReadCloser, error) {
	return c.inner.OpenRead(ctx, p, o)
}
func (c *nonCanonicalProbeClient) OpenWrite(ctx context.Context, p string, o int64, tr bool) (io.WriteCloser, error) {
	return c.inner.OpenWrite(ctx, p, o, tr)
}
func (c *nonCanonicalProbeClient) Mkdir(ctx context.Context, p string) error {
	return c.inner.Mkdir(ctx, p)
}
func (c *nonCanonicalProbeClient) Rename(ctx context.Context, a, b string, opts ...fileclient.RenameOptions) error {
	return c.inner.Rename(ctx, a, b, opts...)
}
func (c *nonCanonicalProbeClient) Remove(ctx context.Context, p string, r bool) error {
	return c.inner.Remove(ctx, p, r)
}
func (c *nonCanonicalProbeClient) Done() <-chan struct{} { return c.inner.Done() }
func (c *nonCanonicalProbeClient) Close() error          { return c.inner.Close() }

func TestPolicyRunsBeforeRemoteFileProbe(t *testing.T) {
	ctx := t.Context()
	var ftpStatCalls, readDirCalls, openReadCalls atomic.Int32
	sftpBase := &mockFileClient{
		statFn: func(context.Context, string) (fileclient.Entry, error) {
			return fileclient.Entry{Name: "secret.txt", Size: 10}, nil
		},
		readDirFn: func(context.Context, string) ([]fileclient.Entry, error) {
			readDirCalls.Add(1)
			return nil, nil
		},
		openReadFn: func(context.Context, string, int64) (io.ReadCloser, error) {
			openReadCalls.Add(1)
			return io.NopCloser(strings.NewReader("secret")), nil
		},
	}
	ftpClient := &nonCanonicalProbeClient{
		inner: &mockFileClient{
			statFn: func(context.Context, string) (fileclient.Entry, error) {
				ftpStatCalls.Add(1)
				return fileclient.Entry{Name: "a.txt", Size: 10}, nil
			},
			readDirFn: func(context.Context, string) ([]fileclient.Entry, error) {
				readDirCalls.Add(1)
				return nil, nil
			},
			openReadFn: func(context.Context, string, int64) (io.ReadCloser, error) {
				openReadCalls.Add(1)
				return io.NopCloser(strings.NewReader("secret")), nil
			},
		},
	}
	backend := &testMCPBackend{
		connections: []Connection{
			{ID: "c-sftp", Name: "sftp", Protocol: "sftp", Host: "example.com", Port: 22, User: "u", Identity: "id-sftp"},
			{ID: "c-ftp", Name: "ftp", Protocol: "ftp", Host: "example.com", Port: 21, User: "u", Identity: "id-ftp"},
		},
		openFilesFn: func(_ context.Context, c Connection) (fileclient.Client, error) {
			if c.ID == "c-ftp" {
				return ftpClient, nil
			}
			return sftpBase, nil
		},
	}
	s, _, _ := newTestService(t, backend)
	s.config = Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30}
	s.accepting.Store(true)

	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name: "k1",
		Grants: []store.MCPGrant{
			{ConnectionID: "c-sftp", EndpointDigest: "id-sftp", Read: true},
			{ConnectionID: "c-ftp", EndpointDigest: "id-ftp", Read: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "deny-protected", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/protected", IncludeSubdirs: true, DeniedActions: map[string]bool{"browse": true, "read": true}}},
	}); err != nil {
		t.Fatal(err)
	}

	// Policy checks must reject before ReadDir/OpenRead, before returning entry metadata,
	// and before any Stat call on non-canonical clients (FTP).
	for _, tc := range []struct {
		conn, tool, path, wantCode string
	}{
		{"c-sftp", "files_stat", "/protected/secret.txt", "intercepted"},
		{"c-sftp", "files_list", "/protected", "intercepted"},
		{"c-sftp", "files_read", "/protected/secret.txt", "intercepted"},
		{"c-ftp", "files_stat", "/public/a.txt", "path_unverifiable"},
		{"c-ftp", "files_list", "/public", "path_unverifiable"},
		{"c-ftp", "files_read", "/public/a.txt", "path_unverifiable"},
	} {
		raw, _ := json.Marshal(map[string]any{"connection_id": tc.conn, "path": tc.path})
		out, err := s.Call(ctx, key.ID, tc.tool, raw)
		if errorCode(err) != tc.wantCode {
			t.Fatalf("%s(%s, %s) code = %q (%v), want %q", tc.tool, tc.conn, tc.path, errorCode(err), err, tc.wantCode)
		}
		if _, leaked := out["entry"]; leaked {
			t.Fatalf("%s(%s, %s) leaked entry metadata after policy rejection", tc.tool, tc.conn, tc.path)
		}
	}
	if ftpStatCalls.Load() != 0 || readDirCalls.Load() != 0 || openReadCalls.Load() != 0 {
		t.Fatalf("remote probe ran before policy/canonical verification: ftpStat=%d readdir=%d openread=%d",
			ftpStatCalls.Load(), readDirCalls.Load(), openReadCalls.Load())
	}
}

func TestErrorCodeMapsStandardErrors(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fs.ErrExist, "conflict"},
		{fs.ErrNotExist, "not_found"},
		{context.Canceled, "cancelled"},
		{context.DeadlineExceeded, "timed_out"},
		{errors.New("other"), "operation_failed"},
	}
	for _, tc := range cases {
		if got := errorCode(tc.err); got != tc.want {
			t.Errorf("errorCode(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestRemotePolicyRejectsBackslashesAndFoldsCaseUnicode(t *testing.T) {
	ctx := context.Background()
	client := &mockFileClient{
		statFn: func(_ context.Context, p string) (fileclient.Entry, error) {
			if p == "/C:/secrets" || p == "/Users/alice/.ssh" {
				return fileclient.Entry{Name: path.Base(p), Directory: true}, nil
			}
			return fileclient.Entry{Name: path.Base(p)}, nil
		},
		resolveCanFn: func(_ context.Context, p string) (string, error) {
			return path.Clean(p), nil
		},
	}
	backend := &testMCPBackend{
		connections: []Connection{
			{ID: "win", Name: "Win", Protocol: "sftp", Host: "10.0.0.2", Port: 22, User: "admin", OS: "windows", Identity: "win-id"},
			{ID: "mac", Name: "Mac", Protocol: "sftp", Host: "10.0.0.3", Port: 22, User: "alice", OS: "darwin", Identity: "mac-id"},
			{ID: "lin", Name: "Lin", Protocol: "sftp", Host: "10.0.0.4", Port: 22, User: "root", OS: "linux", Identity: "lin-id"},
		},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return client, nil },
	}
	s, _, _ := newTestService(t, backend)
	s.accepting.Store(true)

	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name: "k1",
		Grants: []store.MCPGrant{
			{ConnectionID: "win", EndpointDigest: "win-id", Read: true},
			{ConnectionID: "mac", EndpointDigest: "mac-id", Read: true},
			{ConnectionID: "lin", EndpointDigest: "lin-id", Read: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "protect-remote", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{
			{Side: "remote", Kind: "dir", Path: "/C:/secrets", IncludeSubdirs: true, DeniedActions: map[string]bool{"read": true, "browse": true}},
			{Side: "remote", Kind: "file", Path: "/Users/alice/.ssh/id_ed25519", DeniedActions: map[string]bool{"read": true}},
			{Side: "remote", Kind: "file", Path: "/Users/alice/caf\u00e9", DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Backslashes in remote file paths must be rejected at decodeInput and canonicalRemote.
	rawBackslash, _ := json.Marshal(map[string]any{"connection_id": "win", "path": `/C:/public\..\secrets\key.txt`})
	if _, err := s.Call(ctx, key.ID, "files_read", rawBackslash); errorCode(err) != "invalid_argument" {
		t.Fatalf("files_read with backslash = %q (%v), want invalid_argument", errorCode(err), err)
	}
	if err := s.CheckFileForOS(ctx, key.ID, "win", "remote", "windows", `/C:/secrets\key.txt`, "read", client); errorCode(err) != "path_unverifiable" {
		t.Fatalf("CheckFileForOS with backslash = %q (%v), want path_unverifiable", errorCode(err), err)
	}

	// Case-insensitive and NFD/NFC remote paths must be intercepted on Windows/macOS (and unknown OS).
	if err := s.CheckFileForOS(ctx, key.ID, "win", "remote", "windows", "/c:/SECRETS/Key.txt", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("windows case mismatch = %q (%v), want intercepted", errorCode(err), err)
	}
	if err := s.CheckFileForOS(ctx, key.ID, "mac", "remote", "darwin", "/Users/alice/.ssh/ID_ED25519", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("darwin case mismatch = %q (%v), want intercepted", errorCode(err), err)
	}
	if err := s.CheckFileForOS(ctx, key.ID, "mac", "remote", "darwin", "/Users/alice/cafe\u0301", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("darwin NFD mismatch = %q (%v), want intercepted", errorCode(err), err)
	}
	// Confirmed Linux keeps case-sensitive matching.
	if err := s.CheckFileForOS(ctx, key.ID, "lin", "remote", "linux", "/Users/alice/.ssh/ID_ED25519", "read", client); err != nil {
		t.Fatalf("linux different case = %v, want nil", err)
	}
}

func TestAuthorizeLocalSymlinkAncestorAndUnreadableDir(t *testing.T) {
	base := t.TempDir()
	realWork := filepath.Join(base, "real", "work")
	if err := os.MkdirAll(realWork, 0755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(realWork, "a.txt")
	if err := os.WriteFile(targetFile, []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}
	aliasParent := filepath.Join(base, "alias")
	if err := os.Symlink(filepath.Join(base, "real"), aliasParent); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	insideLink := filepath.Join(realWork, "link.txt")
	if err := os.Symlink(targetFile, insideLink); err != nil {
		t.Fatal(err)
	}
	aliasWork := filepath.Join(aliasParent, "work")
	key := store.MCPKey{
		UploadDirs: []string{filepath.Join(base, "missing-dir"), aliasWork},
	}
	got, err := AuthorizeLocal(key, filepath.Join(aliasWork, "a.txt"), false)
	if err != nil {
		t.Fatalf("AuthorizeLocal via symlinked ancestor = %v", err)
	}
	wantReal, _ := filepath.EvalSymlinks(targetFile)
	if got != wantReal {
		t.Fatalf("AuthorizeLocal returned %q, want %q", got, wantReal)
	}
	if _, err := AuthorizeLocal(key, targetFile, false); err != nil {
		t.Fatalf("AuthorizeLocal via canonical path = %v", err)
	}
	if _, err := AuthorizeLocal(key, filepath.Join(aliasWork, "link.txt"), false); errorCode(err) != "path_unverifiable" {
		t.Fatalf("AuthorizeLocal on symlink inside root = %q (%v), want path_unverifiable", errorCode(err), err)
	}
}

func TestMCPAuthLimiterValidKeyRecoveryAndMgmtErrors(t *testing.T) {
	ctx := t.Context()
	symlinkClient := &mockFileClient{
		statFn: func(_ context.Context, p string) (fileclient.Entry, error) {
			switch p {
			case "/public/link", "/protected/link":
				return fileclient.Entry{Name: "link", Symlink: true}, nil
			case "/public", "/protected":
				return fileclient.Entry{Name: path.Base(p), Directory: true}, nil
			default:
				return fileclient.Entry{}, fs.ErrNotExist
			}
		},
	}
	backend := &testMCPBackend{
		connections: []Connection{{ID: "c1", Name: "sftp", Protocol: "sftp", Host: "example.com", Port: 22, User: "u", Identity: "id1"}},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return symlinkClient, nil },
	}
	s, _, _ := newTestService(t, backend)
	cfg := Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30}
	s.config = cfg
	s.accepting.Store(true)

	key, secret, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "k1",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Read: true, Write: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "p1", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{{Side: "remote", Kind: "dir", Path: "/protected", IncludeSubdirs: true, DeniedActions: map[string]bool{"browse": true, "write": true}}},
	}); err != nil {
		t.Fatal(err)
	}

	// L3: files_stat allows inspecting a symlink outside protected dir, while still blocking one inside.
	rawPub, _ := json.Marshal(map[string]any{"connection_id": "c1", "path": "/public/link"})
	if _, err := s.Call(ctx, key.ID, "files_stat", rawPub); err != nil {
		t.Fatalf("files_stat(/public/link) = %v, want nil", err)
	}
	rawProt, _ := json.Marshal(map[string]any{"connection_id": "c1", "path": "/protected/link"})
	if _, err := s.Call(ctx, key.ID, "files_stat", rawProt); errorCode(err) != "intercepted" {
		t.Fatalf("files_stat(/protected/link) = %q (%v), want intercepted", errorCode(err), err)
	}

	// M4: DeletePolicy on missing ID and stale SavePolicy version must not trigger storageFault.
	if err := s.DeletePolicy(ctx, "nonexistent"); errorCode(err) != "not_found" {
		t.Fatalf("DeletePolicy missing = %q (%v), want not_found", errorCode(err), err)
	}
	policies, _ := s.Store.MCPPolicies(ctx)
	stale := policies[0]
	if err := s.SavePolicy(ctx, stale); errorCode(err) != "conflict" {
		t.Fatalf("SavePolicy stale version = %q (%v), want conflict", errorCode(err), err)
	}
	if s.fault.Load() || !s.Accepting() {
		t.Fatalf("business errors faulted service: fault=%v accepting=%v", s.fault.Load(), s.Accepting())
	}

	// M3: Unauthenticated flood must not lock out a valid authenticated key.
	handler := s.Handler(cfg)
	for range 25 {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7801/mcp", strings.NewReader("{}"))
		req.Host = "127.0.0.1:7801"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
	}
	validInit := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7801/mcp", strings.NewReader(validInit))
	req.Host = "127.0.0.1:7801"
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid key locked out during unauth flood: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// L4: Unknown tasks_* tool in fault recovery mode must return unknown_tool.
	s.fault.Store(true)
	if _, err := s.Call(ctx, key.ID, "tasks_invalid", json.RawMessage(`{}`)); errorCode(err) != "unknown_tool" {
		t.Fatalf("faulted tasks_invalid = %q (%v), want unknown_tool", errorCode(err), err)
	}
}

func TestCommandApproverGate(t *testing.T) {
	ctx := t.Context()
	var execCalls atomic.Int32
	backend := &testMCPBackend{
		connections: []Connection{{ID: "c1", Name: "prod-ssh", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "ops", OS: "linux", Identity: "id1"}},
		execFn: func(_ context.Context, _ Connection, cmd string, _ func(bool, []byte)) (sshclient.ExecResult, error) {
			execCalls.Add(1)
			code := 0
			return sshclient.ExecResult{Stdout: []byte("ran:" + cmd), ExitCode: &code}, nil
		},
	}
	s, db, _ := newTestService(t, backend)
	s.accepting.Store(true)

	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "agent-key",
		Grants: []store.MCPGrant{{ConnectionID: "c1", EndpointDigest: "id1", Exec: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "block-reboot", Category: "ssh", Enabled: true, AllConnections: true, AllKeys: true,
		CommandRules: []store.MCPCommandRule{{Mode: "command", Pattern: "reboot"}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Nil CommandApprover preserves backward-compatible allow behavior.
	rawEcho, _ := json.Marshal(map[string]any{"connection_id": "c1", "command": "echo hi"})
	out, err := s.Call(ctx, key.ID, "ssh_exec", rawEcho)
	if err != nil || execCalls.Load() != 1 || out["stdout"] != "ran:echo hi" {
		t.Fatalf("nil approver call = (%v, %v), execCalls=%d", out, err, execCalls.Load())
	}

	// 2. CommandApprover allow receives analyzed Uncertain details and executes command.
	var gotReq CommandApprovalRequest
	var approverCalls atomic.Int32
	s.CommandApprover = func(_ context.Context, req CommandApprovalRequest) error {
		approverCalls.Add(1)
		gotReq = req
		return nil
	}
	pyCmd := `python3 -c 'print("ok")'`
	rawPy, _ := json.Marshal(map[string]any{"connection_id": "c1", "command": pyCmd})
	out, err = s.Call(ctx, key.ID, "ssh_exec", rawPy)
	if err != nil {
		t.Fatalf("approver allow failed: %v", err)
	}
	if execCalls.Load() != 2 || approverCalls.Load() != 1 {
		t.Fatalf("execCalls=%d approverCalls=%d, want 2 and 1", execCalls.Load(), approverCalls.Load())
	}
	if gotReq.OperationID == "" || gotReq.KeyID != key.ID || gotReq.KeyName != "agent-key" ||
		gotReq.Connection.ID != "c1" || gotReq.Command != pyCmd || len(gotReq.Uncertain) == 0 {
		t.Fatalf("unexpected approval request: %+v", gotReq)
	}
	opAllow, err := db.MCPOperation(ctx, out["operation_id"].(string))
	if err != nil || opAllow.Status != "completed" {
		t.Fatalf("allowed op audit = (%+v, %v), want completed", opAllow, err)
	}

	// 3. CommandApprover deny (plain error) maps to approval_denied, never runs Backend.Exec, audits cleanly.
	s.CommandApprover = func(_ context.Context, _ CommandApprovalRequest) error {
		approverCalls.Add(1)
		return errors.New("operator rejected command")
	}
	out, err = s.Call(ctx, key.ID, "ssh_exec", rawPy)
	if errorCode(err) != "approval_denied" {
		t.Fatalf("approver deny code = %q (%v), want approval_denied", errorCode(err), err)
	}
	if execCalls.Load() != 2 {
		t.Fatalf("Backend.Exec called after approval deny: execCalls=%d", execCalls.Load())
	}
	opDeny, err := db.MCPOperation(ctx, out["operation_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if opDeny.Status != "failed" || opDeny.ErrorCode != "approval_denied" || opDeny.Error != "operator rejected command" {
		t.Fatalf("denied op audit = %+v, want status=failed error_code=approval_denied", opDeny)
	}

	// 4. CommandApprover deny (*Failure) preserves its custom code in result and audit.
	s.CommandApprover = func(_ context.Context, _ CommandApprovalRequest) error {
		approverCalls.Add(1)
		return &Failure{Code: "permission_denied", Message: "interactive approval denied"}
	}
	out, err = s.Call(ctx, key.ID, "ssh_exec", rawPy)
	if errorCode(err) != "permission_denied" || execCalls.Load() != 2 {
		t.Fatalf("approver Failure deny = %q (%v), execCalls=%d", errorCode(err), err, execCalls.Load())
	}
	opCustom, err := db.MCPOperation(ctx, out["operation_id"].(string))
	if err != nil || opCustom.Status != "permission_denied" || opCustom.ErrorCode != "permission_denied" {
		t.Fatalf("custom Failure audit = (%+v, %v), want permission_denied", opCustom, err)
	}

	// 5. Static deny policy runs before CommandApprover (approver is not invoked).
	before := approverCalls.Load()
	rawBlocked, _ := json.Marshal(map[string]any{"connection_id": "c1", "command": "reboot"})
	if _, err := s.Call(ctx, key.ID, "ssh_exec", rawBlocked); errorCode(err) != "intercepted" {
		t.Fatalf("static deny code = %q (%v), want intercepted", errorCode(err), err)
	}
	if approverCalls.Load() != before || execCalls.Load() != 2 {
		t.Fatalf("approver or exec invoked after static deny: approver=%d->%d exec=%d", before, approverCalls.Load(), execCalls.Load())
	}
}

func TestConnectionCapabilityMetadataFilePolicy(t *testing.T) {
	ctx := t.Context()
	boolPtr := func(v bool) *bool { return &v }
	var statCalls, resolveCalls atomic.Int32
	client := &mockFileClient{
		statFn: func(_ context.Context, p string) (fileclient.Entry, error) {
			statCalls.Add(1)
			if p == "/Users/alice/.ssh" {
				return fileclient.Entry{Name: ".ssh", Directory: true, Mode: fs.ModeDir | 0700, ModeKnown: true}, nil
			}
			return fileclient.Entry{Name: path.Base(p), Size: 2, Mode: 0644, ModeKnown: true}, nil
		},
		resolveCanFn: func(_ context.Context, p string) (string, error) {
			resolveCalls.Add(1)
			return path.Clean(p), nil
		},
		openReadFn: func(_ context.Context, _ string, _ int64) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("ok")), nil
		},
	}
	darwinCS := Connection{ID: "mac-cs", Name: "MacCS", Protocol: "sftp", Host: "10.0.0.10", Port: 22, User: "alice", OS: "darwin", CaseSensitive: boolPtr(true), Identity: "id-mac-cs"}
	linuxCI := Connection{ID: "lin-ci", Name: "LinCI", Protocol: "sftp", Host: "10.0.0.11", Port: 22, User: "root", OS: "linux", CaseSensitive: boolPtr(false), Identity: "id-lin-ci"}
	noCanon := Connection{ID: "no-canon", Name: "NoCanon", Protocol: "sftp", Host: "10.0.0.12", Port: 22, User: "u", OS: "linux", CanonicalPaths: boolPtr(false), Identity: "id-nc"}
	backend := &testMCPBackend{
		connections: []Connection{darwinCS, linuxCI, noCanon},
		openFilesFn: func(context.Context, Connection) (fileclient.Client, error) { return client, nil },
	}
	s, _, _ := newTestService(t, backend)
	s.accepting.Store(true)

	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name: "k1",
		Grants: []store.MCPGrant{
			{ConnectionID: darwinCS.ID, EndpointDigest: darwinCS.Identity, Read: true},
			{ConnectionID: linuxCI.ID, EndpointDigest: linuxCI.Identity, Read: true},
			{ConnectionID: noCanon.ID, EndpointDigest: noCanon.Identity, Read: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "protect-keys", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{
			{Side: "remote", Kind: "file", Path: "/Users/alice/.ssh/id_ed25519", DeniedActions: map[string]bool{"read": true}},
			{Side: "remote", Kind: "file", Path: "/Users/alice/caf\u00e9", DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Explicit CaseSensitive=true on darwin uses exact case (allows different case, blocks exact match)
	// while still normalizing Unicode NFC/NFD aliases.
	rawDiffCase, _ := json.Marshal(map[string]any{"connection_id": darwinCS.ID, "path": "/Users/alice/.ssh/ID_ED25519"})
	if out, err := s.Call(ctx, key.ID, "files_read", rawDiffCase); err != nil || out["text"] != "ok" {
		t.Fatalf("darwin CaseSensitive=true different case = (%v, %v), want allowed", out, err)
	}
	rawExactCase, _ := json.Marshal(map[string]any{"connection_id": darwinCS.ID, "path": "/Users/alice/.ssh/id_ed25519"})
	if _, err := s.Call(ctx, key.ID, "files_read", rawExactCase); errorCode(err) != "intercepted" {
		t.Fatalf("darwin CaseSensitive=true exact case = %q (%v), want intercepted", errorCode(err), err)
	}
	if err := s.CheckFileForConnection(ctx, key.ID, darwinCS, "remote", "/Users/alice/cafe\u0301", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("darwin CaseSensitive=true NFD mismatch = %q (%v), want intercepted", errorCode(err), err)
	}

	// Explicit CaseSensitive=false on linux conservatively folds case and NFC (including UAX #15 D145).
	if err := s.SavePolicy(ctx, store.MCPPolicy{
		Name: "protect-d145", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{
			{Side: "remote", Kind: "file", Path: "/tmp/\u1e69", DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	rawLinDiff, _ := json.Marshal(map[string]any{"connection_id": linuxCI.ID, "path": "/Users/alice/.ssh/ID_ED25519"})
	if _, err := s.Call(ctx, key.ID, "files_read", rawLinDiff); errorCode(err) != "intercepted" {
		t.Fatalf("linux CaseSensitive=false case mismatch = %q (%v), want intercepted", errorCode(err), err)
	}
	if err := s.CheckFileForConnection(ctx, key.ID, linuxCI, "remote", "/Users/alice/cafe\u0301", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("linux CaseSensitive=false NFD mismatch = %q (%v), want intercepted", errorCode(err), err)
	}
	if err := s.CheckFileForConnection(ctx, key.ID, linuxCI, "remote", "/tmp/\u1e9b\u0323", "read", client); errorCode(err) != "intercepted" {
		t.Fatalf("linux CaseSensitive=false canonical caseless mismatch = %q (%v), want intercepted", errorCode(err), err)
	}

	// Explicit CanonicalPaths=false fails closed before probing remote Stat/ResolveCanonicalDirectory.
	statCalls.Store(0)
	resolveCalls.Store(0)
	rawNoCanon, _ := json.Marshal(map[string]any{"connection_id": noCanon.ID, "path": "/public/notes.txt"})
	if _, err := s.Call(ctx, key.ID, "files_read", rawNoCanon); errorCode(err) != "path_unverifiable" {
		t.Fatalf("CanonicalPaths=false code = %q (%v), want path_unverifiable", errorCode(err), err)
	}
	if statCalls.Load() != 0 || resolveCalls.Load() != 0 {
		t.Fatalf("CanonicalPaths=false probed remote client: stat=%d resolve=%d", statCalls.Load(), resolveCalls.Load())
	}
}

func TestCommandApproverReleasesSlotsReauthorizesAndRespectsTimeout(t *testing.T) {
	ctx := t.Context()
	conn := Connection{ID: "ssh-1", Name: "Box", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root", Identity: "id-1"}
	var mu sync.Mutex
	var execCalls atomic.Int32
	backend := &testMCPBackend{
		connections: []Connection{conn},
		execFn: func(_ context.Context, _ Connection, _ string, _ func(bool, []byte)) (sshclient.ExecResult, error) {
			execCalls.Add(1)
			code := 0
			return sshclient.ExecResult{Stdout: []byte("ok"), ExitCode: &code}, nil
		},
	}
	backend.connectionsFn = func(context.Context) ([]Connection, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]Connection(nil), backend.connections...), nil
	}
	s, _, _ := newTestService(t, backend)
	s.accepting.Store(true)
	key, _, err := s.CreateKey(ctx, store.MCPKey{
		Name:   "approver-hardening",
		Grants: []store.MCPGrant{{ConnectionID: conn.ID, EndpointDigest: conn.Identity, Exec: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Waiting approvals release s.slots so 8+ concurrent waiting ssh_exec calls do not starve other tools.
	entered := make(chan struct{}, 10)
	release := make(chan struct{})
	s.CommandApprover = func(approveCtx context.Context, _ CommandApprovalRequest) error {
		entered <- struct{}{}
		select {
		case <-release:
			return errors.New("denied")
		case <-approveCtx.Done():
			return approveCtx.Err()
		}
	}
	rawExec, _ := json.Marshal(map[string]any{"connection_id": conn.ID, "command": "echo hi", "timeout_seconds": 30})
	var wg sync.WaitGroup
	// Launch 9 calls one at a time up to the approval barrier so all 9 are
	// simultaneously blocked inside CommandApprover (exceeding cap(s.slots)=8).
	for range 9 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = s.Call(ctx, key.ID, "ssh_exec", rawExec)
		}()
		<-entered
	}
	if _, err := s.Call(ctx, key.ID, "connections_list", []byte(`{}`)); err != nil {
		t.Fatalf("connections_list starved by waiting approvals: %v", err)
	}
	close(release)
	wg.Wait()

	// 2. Endpoint identity change during approval wait is rejected before Exec.
	s.CommandApprover = func(_ context.Context, _ CommandApprovalRequest) error {
		mu.Lock()
		backend.connections[0].Identity = "id-2"
		mu.Unlock()
		return nil
	}
	if _, err := s.Call(ctx, key.ID, "ssh_exec", rawExec); errorCode(err) != "permission_denied" {
		t.Fatalf("identity drift during approval = %q (%v), want permission_denied", errorCode(err), err)
	}
	if execCalls.Load() != 0 {
		t.Fatalf("Exec ran after endpoint identity changed during approval")
	}

	// 3. Timeout bounds approval wait and sets timed_out=true.
	mu.Lock()
	backend.connections[0].Identity = "id-1"
	mu.Unlock()
	s.CommandApprover = func(approveCtx context.Context, _ CommandApprovalRequest) error {
		<-approveCtx.Done()
		return approveCtx.Err()
	}
	rawShort, _ := json.Marshal(map[string]any{"connection_id": conn.ID, "command": "echo hi", "timeout_seconds": 1})
	out, err := s.Call(ctx, key.ID, "ssh_exec", rawShort)
	if !errors.Is(err, context.DeadlineExceeded) || out["timed_out"] != true {
		t.Fatalf("approval timeout = (%v, %v), want DeadlineExceeded + timed_out=true", out, err)
	}

	// 4. agentHits does not panic when Failure.Hits exceeds Failure.Matches.
	hits := agentHits(&Failure{
		Code: "approval_denied",
		Hits: []store.MCPHit{{PolicyID: "p1", Name: "P1", Version: 1, Category: "command", Rule: "rm", Action: "exec"}},
	})
	if len(hits) != 1 || hits[0]["policy_id"] != "p1" {
		t.Fatalf("agentHits mismatch: %+v", hits)
	}
}

func TestValidatePolicyRejectsNestedQuantifierExplosion(t *testing.T) {
	p := store.MCPPolicy{
		Name:           "nested-quantifier",
		Category:       "ssh",
		Enabled:        true,
		AllConnections: true,
		AllKeys:        true,
		CommandRules: []store.MCPCommandRule{
			{Mode: "regex", Pattern: `((a{100}){100}){300}`},
		},
	}
	if err := ValidatePolicy(p); err == nil {
		t.Fatal("ValidatePolicy accepted nested quantifier bomb")
	}

	// Normal bounded quantifiers remain valid.
	p.CommandRules[0].Pattern = `^(sudo\s+)?(rm|mv)\s+-[rf]{1,4}\s+/[a-z0-9_]{1,64}$`
	if err := ValidatePolicy(p); err != nil {
		t.Fatalf("ValidatePolicy rejected normal bounded regex: %v", err)
	}
}
