package mcp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
	"github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
	coretransfer "github.com/zeroy1024/Burrow/internal/transfer"
	"golang.org/x/crypto/ssh"
)

// ---------- Test Helpers & In-Process Doubles ----------

func bootHeadlessApp(t *testing.T, caps app.Capabilities, prof app.RuntimeProfile) *app.App {
	t.Helper()
	if caps.DataDir == "" {
		caps.DataDir = t.TempDir()
	}
	if caps.AppVersion == "" {
		caps.AppVersion = "test"
	}
	a := app.New(caps, prof)
	if err := a.Boot(t.Context()); err != nil {
		t.Fatalf("App.Boot: %v", err)
	}
	t.Cleanup(func() {
		_ = a.Close()
	})
	return a
}

func addTestHost(t *testing.T, a *app.App, ep profile.Endpoint, password string) catalog.HostRecord {
	t.Helper()
	scope := catalog.ScopeSSH
	if ep.Protocol == "sftp" || ep.Protocol == "ftp" {
		scope = catalog.ScopeFiles
	}
	snap := a.Catalog().Snapshot()
	groupID := ""
	for _, g := range snap.Groups {
		if g.Scope == scope {
			groupID = g.ID
			break
		}
	}
	if groupID == "" {
		g, err := a.Catalog().UpsertGroup(scope, "", "default-"+string(scope))
		if err != nil {
			t.Fatalf("UpsertGroup(%s): %v", scope, err)
		}
		groupID = g.ID
	}

	var items []vault.PlainItem
	if password != "" {
		ep.PasswordSaved = true
		ep.PasswordRevision = "rev-" + ep.ID
		payload, _ := json.Marshal(struct {
			Revision string `json:"revision"`
			Secret   string `json:"secret"`
		}{Revision: ep.PasswordRevision, Secret: password})
		items = append(items, vault.PlainItem{
			ID:       catalog.SessionCredentialKey(ep.ID),
			Kind:     "session_password",
			Revision: ep.PasswordRevision,
			Data:     payload,
		})
	}
	rec, err := a.Catalog().UpsertHost(catalog.HostRecord{ID: ep.ID, Endpoint: ep}, groupID)
	if err != nil {
		t.Fatalf("UpsertHost(%s): %v", ep.ID, err)
	}
	var vaultChanges *store.VaultChanges
	if len(items) > 0 {
		vaultChanges, err = a.Catalog().PrepareCatalogVaultChanges(items, nil)
		if err != nil {
			t.Fatalf("PrepareCatalogVaultChanges: %v", err)
		}
	}
	if err := a.SaveCatalogWithWorkspace(t.Context(), nil, vaultChanges); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}
	return rec
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(msg)
}

type testSSHServer struct {
	host       string
	port       int
	hostPubKey ssh.PublicKey
	listener   net.Listener
	connCount  atomic.Int32
	execCount  atomic.Int32

	mu       sync.Mutex
	rawConns map[net.Conn]struct{}
	wg       sync.WaitGroup
}

func startTestSSHServer(t *testing.T, password string, onExec func(cmd string) (stdout, stderr string, exitCode int)) *testSSHServer {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{ServerVersion: "SSH-2.0-BurrowMCPTest"}
	if password == "" {
		cfg.NoClientAuth = true
	} else {
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("invalid password")
		}
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	srv := &testSSHServer{
		host:       "127.0.0.1",
		port:       tcpAddr.Port,
		hostPubKey: hostSigner.PublicKey(),
		listener:   ln,
		rawConns:   make(map[net.Conn]struct{}),
	}

	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			srv.mu.Lock()
			srv.rawConns[nc] = struct{}{}
			srv.mu.Unlock()
			srv.wg.Add(1)
			go func(raw net.Conn) {
				defer srv.wg.Done()
				defer func() {
					srv.mu.Lock()
					delete(srv.rawConns, raw)
					srv.mu.Unlock()
					_ = raw.Close()
				}()
				sconn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				srv.connCount.Add(1)
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for chReq := range chans {
					if chReq.ChannelType() != "session" {
						_ = chReq.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, chReqs, err := chReq.Accept()
					if err != nil {
						continue
					}
					go srv.handleSession(ch, chReqs, onExec)
				}
			}(nc)
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		srv.mu.Lock()
		for c := range srv.rawConns {
			_ = c.Close()
		}
		srv.mu.Unlock()
		srv.wg.Wait()
	})
	return srv
}

func (s *testSSHServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request, onExec func(string) (string, string, int)) {
	defer ch.Close()
	for req := range reqs {
		switch req.Type {
		case "pty-req", "window-change", "env":
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			_, _ = io.Copy(ch, ch)
			return
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			_ = req.Reply(true, nil)
			s.execCount.Add(1)
			stdout, stderr, code := "ok:"+payload.Command+"\n", "", 0
			if onExec != nil {
				stdout, stderr, code = onExec(payload.Command)
			}
			if stdout != "" {
				_, _ = io.WriteString(ch, stdout)
			}
			if stderr != "" {
				_, _ = io.WriteString(ch.Stderr(), stderr)
			}
			var exitPayload [4]byte
			binary.BigEndian.PutUint32(exitPayload[:], uint32(code))
			_, _ = ch.SendRequest("exit-status", false, exitPayload[:])
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

// memRemoteFS is a thread-safe in-memory fileclient.Client supporting
// canonical directory resolution, read/write, rename, and optional blocking hooks.
type memRemoteFS struct {
	mu          sync.Mutex
	files       map[string][]byte
	dirs        map[string]bool
	writeGate   chan struct{}
	writeSignal chan struct{}
}

func newMemRemoteFS() *memRemoteFS {
	return &memRemoteFS{
		files: map[string][]byte{},
		dirs:  map[string]bool{"/": true, "/srv": true},
	}
}

func (fsys *memRemoteFS) client() *memRemoteClient {
	return &memRemoteClient{fs: fsys, done: make(chan struct{})}
}

type memRemoteClient struct {
	fs      *memRemoteFS
	mu      sync.Mutex
	done    chan struct{}
	closed  bool
	onClose func()
}

var (
	_ fileclient.Client                     = (*memRemoteClient)(nil)
	_ fileclient.CanonicalDirectoryResolver = (*memRemoteClient)(nil)
	_ fileclient.DirectoryResolver          = (*memRemoteClient)(nil)
	_ fileclient.PermissionSetter           = (*memRemoteClient)(nil)
)

func (c *memRemoteClient) Chmod(context.Context, string, fs.FileMode) error { return nil }

func (c *memRemoteClient) InitialPath(context.Context) (string, error) { return "/srv", nil }

func (c *memRemoteClient) ResolveDirectory(_ context.Context, p string) (string, error) {
	return path.Clean(p), nil
}

func (c *memRemoteClient) ResolveCanonicalDirectory(_ context.Context, p string) (string, error) {
	clean := path.Clean(p)
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	if c.fs.dirs[clean] {
		return clean, nil
	}
	if _, ok := c.fs.files[clean]; ok {
		return clean, nil
	}
	return "", fs.ErrNotExist
}

func (c *memRemoteClient) Stat(_ context.Context, p string) (fileclient.Entry, error) {
	clean := path.Clean(p)
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	if c.fs.dirs[clean] {
		return fileclient.Entry{Name: path.Base(clean), Directory: true, Mode: fs.ModeDir | 0755, ModeKnown: true}, nil
	}
	if data, ok := c.fs.files[clean]; ok {
		return fileclient.Entry{Name: path.Base(clean), Size: int64(len(data)), Mode: 0644, ModeKnown: true}, nil
	}
	return fileclient.Entry{}, fs.ErrNotExist
}

func (c *memRemoteClient) ReadDir(_ context.Context, dir string) ([]fileclient.Entry, error) {
	clean := path.Clean(dir)
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	if !c.fs.dirs[clean] {
		return nil, fs.ErrNotExist
	}
	var out []fileclient.Entry
	for p, data := range c.fs.files {
		if path.Dir(p) == clean {
			out = append(out, fileclient.Entry{Name: path.Base(p), Size: int64(len(data)), Mode: 0644, ModeKnown: true})
		}
	}
	return out, nil
}

func (c *memRemoteClient) OpenRead(_ context.Context, p string, offset int64) (io.ReadCloser, error) {
	clean := path.Clean(p)
	c.fs.mu.Lock()
	data, ok := c.fs.files[clean]
	c.fs.mu.Unlock()
	if !ok {
		return nil, fs.ErrNotExist
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	return io.NopCloser(bytes.NewReader(bytes.Clone(data[offset:]))), nil
}

type memWriteCloser struct {
	ctx  context.Context
	fs   *memRemoteFS
	path string
	buf  bytes.Buffer
}

func (w *memWriteCloser) Write(p []byte) (int, error) {
	if gate := w.fs.writeGate; gate != nil {
		if sig := w.fs.writeSignal; sig != nil {
			select {
			case sig <- struct{}{}:
			default:
			}
		}
		select {
		case <-gate:
		case <-w.ctx.Done():
			return 0, w.ctx.Err()
		}
	}
	return w.buf.Write(p)
}

func (w *memWriteCloser) Close() error {
	w.fs.mu.Lock()
	w.fs.files[w.path] = bytes.Clone(w.buf.Bytes())
	w.fs.mu.Unlock()
	return nil
}

func (c *memRemoteClient) OpenWrite(ctx context.Context, p string, _ int64, _ bool) (io.WriteCloser, error) {
	clean := path.Clean(p)
	c.fs.mu.Lock()
	parent := path.Dir(clean)
	ok := c.fs.dirs[parent]
	c.fs.mu.Unlock()
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &memWriteCloser{ctx: ctx, fs: c.fs, path: clean}, nil
}

func (c *memRemoteClient) Mkdir(_ context.Context, p string) error {
	c.fs.mu.Lock()
	c.fs.dirs[path.Clean(p)] = true
	c.fs.mu.Unlock()
	return nil
}

func (c *memRemoteClient) Rename(_ context.Context, oldPath, newPath string, opts ...fileclient.RenameOptions) error {
	oldClean, newClean := path.Clean(oldPath), path.Clean(newPath)
	noReplace := false
	for _, o := range opts {
		noReplace = noReplace || o.NoReplace
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	data, ok := c.fs.files[oldClean]
	if !ok {
		return fs.ErrNotExist
	}
	if _, exists := c.fs.files[newClean]; exists && noReplace {
		return fs.ErrExist
	}
	c.fs.files[newClean] = data
	delete(c.fs.files, oldClean)
	return nil
}

func (c *memRemoteClient) Remove(_ context.Context, p string, _ bool) error {
	clean := path.Clean(p)
	c.fs.mu.Lock()
	delete(c.fs.files, clean)
	delete(c.fs.dirs, clean)
	c.fs.mu.Unlock()
	return nil
}

func (c *memRemoteClient) Done() <-chan struct{} { return c.done }

func (c *memRemoteClient) Close() error {
	c.mu.Lock()
	var onClose func()
	if !c.closed {
		c.closed = true
		close(c.done)
		onClose = c.onClose
	}
	c.mu.Unlock()
	if onClose != nil {
		onClose()
	}
	return nil
}

// ---------- 1. Lifecycle Phase Gating, Grouping, Capabilities & Control API ----------

func TestHeadlessLifecyclePhaseGatingGroupingAndControlAPI(t *testing.T) {
	ctx := t.Context()
	a := bootHeadlessApp(t, app.Capabilities{EnableMCP: true}, app.DesktopProfile())

	var dirtyCount atomic.Int32
	unsub := a.SubscribeDirty(func(topic app.Topic) {
		if topic.Has(app.TopicMCP) {
			dirtyCount.Add(1)
		}
	})
	defer unsub()

	// Seed SSH + matching SFTP (same saved password -> grouped), SFTP with
	// different password (NOT grouped), FTP plain, and FTPS explicit.
	sshEP := profile.Endpoint{
		Config: profile.Config{ID: "ssh-1", Auth: "password", SSH: &profile.SSHOptions{KeepAlive: 30, Platform: "linux"}},
		Name:   "prod-ssh", Host: "10.0.0.1", Port: 22, User: "ops",
	}
	addTestHost(t, a, sshEP, "same-secret")
	addTestHost(t, a, profile.Endpoint{
		Config:   profile.Config{ID: "sftp-same", Auth: "password", Files: &profile.FileOptions{Encoding: "UTF-8"}},
		Protocol: "sftp", Name: "prod-sftp", Host: "10.0.0.1", Port: 22, User: "ops",
	}, "same-secret")
	addTestHost(t, a, profile.Endpoint{
		Config:   profile.Config{ID: "sftp-diff", Auth: "password", Files: &profile.FileOptions{Encoding: "UTF-8"}},
		Protocol: "sftp", Name: "prod-sftp-other", Host: "10.0.0.1", Port: 22, User: "ops",
	}, "different-secret")
	addTestHost(t, a, profile.Endpoint{
		Config:   profile.Config{ID: "ftp-plain", Auth: "anonymous", Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"}},
		Protocol: "ftp", Name: "plain-ftp", Host: "10.0.0.2", Port: 21, User: "ftp",
	}, "")
	addTestHost(t, a, profile.Endpoint{
		Config:   profile.Config{ID: "ftps-tls", Auth: "anonymous", Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "explicit"}},
		Protocol: "ftp", Name: "secure-ftp", Host: "10.0.0.3", Port: 21, User: "ftp",
	}, "")

	// Record saved host facts matching ssh-1 and verify Connections() surfaces them.
	factsKey, err := conn.HostFactsKey(conn.EndpointSpec{ProfileID: "ssh-1", Endpoint: sshEP})
	if err != nil {
		t.Fatalf("HostFactsKey: %v", err)
	}
	if _, err := a.Catalog().UpdateHostFacts(factsKey, hostinfo.Facts{
		Platform:    hostinfo.Linux,
		OSName:      "Debian 12",
		Hostname:    "prod-ssh",
		Kernel:      "6.1.0",
		Arch:        "amd64",
		CollectedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpdateHostFacts: %v", err)
	}

	ctrl, err := New(a, Options{})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })

	// PhaseReady: Available & Connections succeed.
	if err := ctrl.Backend().Available(ctx); err != nil {
		t.Fatalf("Available in PhaseReady: %v", err)
	}
	conns, err := ctrl.Backend().Connections(ctx)
	if err != nil {
		t.Fatalf("Connections in PhaseReady: %v", err)
	}
	byID := make(map[string]mcpserver.Connection, len(conns))
	for _, c := range conns {
		byID[c.ID] = c
	}
	if byID["sftp-same"].CanonicalID != "ssh-1" {
		t.Fatalf("sftp-same CanonicalID = %q, want ssh-1", byID["sftp-same"].CanonicalID)
	}
	if byID["sftp-diff"].CanonicalID != "" {
		t.Fatalf("sftp-diff CanonicalID = %q, want empty (different vault password)", byID["sftp-diff"].CanonicalID)
	}
	if byID["ftps-tls"].Protocol != "ftps" {
		t.Fatalf("ftps-tls Protocol = %q, want ftps", byID["ftps-tls"].Protocol)
	}
	if byID["ssh-1"].CanonicalPaths == nil || !*byID["ssh-1"].CanonicalPaths {
		t.Fatalf("ssh-1 CanonicalPaths = %v, want true", byID["ssh-1"].CanonicalPaths)
	}
	if byID["ftp-plain"].CanonicalPaths == nil || *byID["ftp-plain"].CanonicalPaths {
		t.Fatalf("ftp-plain CanonicalPaths = %v, want false", byID["ftp-plain"].CanonicalPaths)
	}
	if byID["ssh-1"].CaseSensitive != nil {
		t.Fatalf("ssh-1 CaseSensitive = %v, want nil", *byID["ssh-1"].CaseSensitive)
	}
	if byID["ssh-1"].OS != "linux" || byID["ssh-1"].OSName != "Debian 12" || byID["ssh-1"].Arch != "amd64" {
		t.Fatalf("ssh-1 facts = os:%q osName:%q arch:%q", byID["ssh-1"].OS, byID["ssh-1"].OSName, byID["ssh-1"].Arch)
	}
	filterIDs := ctrl.ConnectionFilterIDs("ssh-1")
	if len(filterIDs) != 2 || filterIDs[0] != "ssh-1" || filterIDs[1] != "sftp-same" {
		t.Fatalf("ConnectionFilterIDs(ssh-1) = %v, want [ssh-1 sftp-same]", filterIDs)
	}
	if templates := ctrl.GrantTemplates(); len(templates) != 4 {
		t.Fatalf("GrantTemplates len = %d, want 4 (merged ssh-1+sftp-same)", len(templates))
	}

	// Control API: Configure/Start, Keys CRUD, Policies CRUD, Operations listing.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	if err := ctrl.Configure(ctx, mcpserver.Config{
		Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30,
	}); err != nil {
		t.Fatalf("Configure(enabled): %v", err)
	}
	if st := ctrl.StatusSnapshot(); !st.Running || !st.Accepting || st.Config.Port != port {
		t.Fatalf("StatusSnapshot after Configure = %+v", st)
	}

	createdKey, secret, err := ctrl.CreateKey(ctx, store.MCPKey{
		Name: "ci-agent",
		Grants: []store.MCPGrant{
			{ConnectionID: "ssh-1", EndpointDigest: byID["ssh-1"].Identity, Read: true, Write: true, Exec: true},
		},
	})
	if err != nil || !strings.HasPrefix(secret, "brw_mcp_") {
		t.Fatalf("CreateKey: key=%+v secret=%q err=%v", createdKey, secret, err)
	}
	createdKey.Name = "ci-agent-updated"
	if err := ctrl.UpdateKey(ctx, createdKey); err != nil {
		t.Fatalf("UpdateKey: %v", err)
	}
	keys, err := ctrl.ListKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].Name != "ci-agent-updated" {
		t.Fatalf("ListKeys = %+v, err=%v", keys, err)
	}

	if err := ctrl.SavePolicy(ctx, store.MCPPolicy{
		Name: "block-rm", Category: "ssh", Enabled: true, AllConnections: true, AllKeys: true,
		CommandRules: []store.MCPCommandRule{{Mode: "command", Pattern: "rm"}},
	}); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	policies, err := ctrl.ListPolicies(ctx)
	if err != nil || len(policies) != 1 {
		t.Fatalf("ListPolicies = %+v, err=%v", policies, err)
	}
	if err := ctrl.SetPolicyEnabled(ctx, policies[0].ID, false); err != nil {
		t.Fatalf("SetPolicyEnabled: %v", err)
	}
	if err := ctrl.DeletePolicy(ctx, policies[0].ID); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	if err := ctrl.DeleteKey(ctx, createdKey.ID); err != nil {
		t.Fatalf("DeleteKey: %v", err)
	}
	keys, err = ctrl.ListKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].State != "revoked" {
		t.Fatalf("ListKeys after DeleteKey = %+v, err=%v", keys, err)
	}
	page, err := ctrl.ListOperations(ctx, store.MCPOperationFilter{Limit: 20})
	if err != nil || page.Total == 0 {
		t.Fatalf("ListOperations = total:%d err=%v", page.Total, err)
	}
	if dirtyCount.Load() == 0 {
		t.Fatal("expected TopicMCP dirty notifications")
	}

	// PhaseLocked via app.LockVault: stops MCP via app.SetStopMCP and immediately rejects Available & Connections.
	if err := a.LockVault(ctx); err != nil {
		t.Fatalf("LockVault: %v", err)
	}
	if a.Phase() != app.PhaseLocked {
		t.Fatalf("Phase after LockVault = %v, want PhaseLocked", a.Phase())
	}
	if st := ctrl.StatusSnapshot(); st.Running || st.Accepting {
		t.Fatalf("MCP still running after LockVault: %+v", st)
	}
	if err := ctrl.Backend().Available(ctx); !errors.Is(err, ErrAppUnavailable) {
		t.Fatalf("Available while PhaseLocked = %v, want ErrAppUnavailable", err)
	}
	if _, err := ctrl.Backend().Connections(ctx); !errors.Is(err, ErrAppUnavailable) {
		t.Fatalf("Connections while PhaseLocked = %v, want ErrAppUnavailable", err)
	}

	// PhaseMigrating immediately rejects Available & Connections.
	a.SetMigrationStage("/tmp/stage")
	if a.Phase() != app.PhaseMigrating {
		t.Fatalf("Phase = %v, want PhaseMigrating", a.Phase())
	}
	if err := ctrl.Backend().Available(ctx); !errors.Is(err, ErrAppUnavailable) {
		t.Fatalf("Available while PhaseMigrating = %v, want ErrAppUnavailable", err)
	}

	// PhaseQuitting via app.PrepareQuit immediately rejects Available & Connections.
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("PrepareQuit: %v", err)
	}
	if a.Phase() != app.PhaseQuitting {
		t.Fatalf("Phase after PrepareQuit = %v, want PhaseQuitting", a.Phase())
	}
	if err := ctrl.Backend().Available(ctx); err == nil {
		t.Fatal("Available succeeded while PhaseQuitting")
	}
	if _, err := ctrl.Backend().Connections(ctx); err == nil {
		t.Fatal("Connections succeeded while PhaseQuitting")
	}
}

// ---------- 2. ScopeMCP vs ScopeTerminal Connection Isolation ----------

func TestScopeMCPIsolatedFromScopeTerminalOnStop(t *testing.T) {
	ctx := t.Context()
	srv := startTestSSHServer(t, "secret-pw", func(cmd string) (string, string, int) {
		return "ran:" + cmd + "\n", "", 0
	})

	remoteFS := newMemRemoteFS()

	a := bootHeadlessApp(t, app.Capabilities{
		EnableMCP: true,
		ConnOptions: &conn.Options{
			OpenSFTP: func(_ context.Context, sshConn *sshclient.Connection, _ fileclient.SFTPOptions) (fileclient.Client, error) {
				rel, err := sshConn.Retain()
				if err != nil {
					return nil, err
				}
				c := remoteFS.client()
				c.onClose = rel
				return c, nil
			},
		},
	}, app.DesktopProfile())

	// Pre-trust the test SSH server's host key in SQLite known_hosts.
	addr := net.JoinHostPort(srv.host, strconv.Itoa(srv.port))
	if err := a.Store().TrustHostKey(ctx, addr, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: srv.port}, srv.hostPubKey); err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}

	ep := profile.Endpoint{
		Config: profile.Config{ID: "host-iso", Auth: "password", SSH: &profile.SSHOptions{KeepAlive: 30}},
		Name:   "iso-box", Host: srv.host, Port: srv.port, User: "tester",
	}
	savedHost := addTestHost(t, a, ep, "secret-pw")

	ctrl, err := New(a, Options{})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })

	// 1. Open a live interactive terminal shell in ScopeTerminal.
	termSpec := conn.EndpointSpec{
		ProfileID: "host-iso",
		Endpoint:  savedHost.Endpoint,
	}
	shellHandle, err := a.Conn().OpenShell(ctx, conn.ScopeTerminal, termSpec, conn.PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell(ScopeTerminal): %v", err)
	}
	defer shellHandle.Close()

	// 2. Open an SFTP client AND run Exec through MCP Backend (strictly ScopeMCP).
	conns, err := ctrl.Backend().Connections(ctx)
	if err != nil || len(conns) != 1 {
		t.Fatalf("Connections = %+v, err=%v", conns, err)
	}
	mcpFileClient, err := ctrl.Backend().OpenFiles(ctx, conns[0])
	if err != nil {
		t.Fatalf("Backend.OpenFiles: %v", err)
	}
	execRes, err := ctrl.Backend().Exec(ctx, conns[0], "uname -a", nil)
	if err != nil {
		t.Fatalf("Backend.Exec: %v", err)
	}
	if string(execRes.Stdout) != "ran:uname -a\n" {
		t.Fatalf("Exec stdout = %q", string(execRes.Stdout))
	}

	// Both scopes must exist independently: 1 terminal ref + 1 MCP ref = 2 server conns.
	if got := a.Conn().RefCount(conn.RefFilter{Scope: conn.ScopeTerminal, ProfileID: "host-iso"}); got != 1 {
		t.Fatalf("ScopeTerminal RefCount = %d, want 1", got)
	}
	if got := a.Conn().RefCount(conn.RefFilter{Scope: conn.ScopeMCP, ProfileID: "host-iso"}); got != 1 {
		t.Fatalf("ScopeMCP RefCount = %d, want 1", got)
	}
	if got := srv.connCount.Load(); got != 2 {
		t.Fatalf("SSH server connection count = %d, want 2 (isolated ScopeTerminal + ScopeMCP)", got)
	}

	// 3. Stopping MCP must close ScopeMCP transports & file clients while leaving ScopeTerminal alive!
	if err := ctrl.Stop(ctx); err != nil {
		t.Fatalf("ctrl.Stop: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		return a.Conn().RefCount(conn.RefFilter{Scope: conn.ScopeMCP, ProfileID: "host-iso"}) == 0
	}, "ScopeMCP refcount did not drop to 0 after ctrl.Stop")

	select {
	case <-mcpFileClient.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("MCP file client was not closed by ctrl.Stop")
	}

	if got := a.Conn().RefCount(conn.RefFilter{Scope: conn.ScopeTerminal, ProfileID: "host-iso"}); got != 1 {
		t.Fatalf("ScopeTerminal RefCount after ctrl.Stop = %d, want 1", got)
	}
	// Verify the terminal shell stream still echoes data live!
	if _, err := shellHandle.Stream().Write([]byte("ping")); err != nil {
		t.Fatalf("ScopeTerminal stream write after ctrl.Stop failed: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(shellHandle.Stream(), buf); err != nil || string(buf) != "ping" {
		t.Fatalf("ScopeTerminal stream echo after ctrl.Stop = %q, err=%v", string(buf), err)
	}
}

// ---------- 3. Shared app.Transfer() Enqueue / ControlTask / Quiesce / WriteText ----------

func TestTransferEnqueueControlQuiesceAndPolicy(t *testing.T) {
	ctx := t.Context()
	remoteFS := newMemRemoteFS()
	remoteFS.writeGate = make(chan struct{})
	remoteFS.writeSignal = make(chan struct{}, 4)

	a := bootHeadlessApp(t, app.Capabilities{
		EnableMCP: true,
		TransferOptions: &svctransfer.Options{
			OpenClient: func(_ context.Context, _ svctransfer.SessionSpec) (fileclient.Client, error) {
				return remoteFS.client(), nil
			},
		},
		ConnOptions: &conn.Options{
			DialFTP: func(_ context.Context, _ fileclient.FTPConfig) (fileclient.Client, error) {
				return remoteFS.client(), nil
			},
		},
	}, app.DesktopProfile())

	// Use an FTP host (anonymous) so OpenFiles resolves through DialFTP without needing an SSH server.
	ftpEP := profile.Endpoint{
		Config:   profile.Config{ID: "ftp-tr", Auth: "anonymous", Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"}},
		Protocol: "ftp", Name: "tr-ftp", Host: "127.0.0.1", Port: 2121, User: "ftp",
	}
	addTestHost(t, a, ftpEP, "")

	ctrl, err := New(a, Options{})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if err := ctrl.Configure(ctx, mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	conns, err := ctrl.Backend().Connections(ctx)
	if err != nil || len(conns) != 1 {
		t.Fatalf("Connections = %+v, err=%v", conns, err)
	}

	uploadDir := t.TempDir()
	secretFile := filepath.Join(uploadDir, "secret.txt")
	missingSecret := filepath.Join(uploadDir, "missing-secret.txt")
	allowedFile := filepath.Join(uploadDir, "upload.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(allowedFile, []byte("hello-transfer-payload"), 0600); err != nil {
		t.Fatal(err)
	}

	key, _, err := ctrl.CreateKey(ctx, store.MCPKey{
		Name:       "transfer-agent",
		UploadDirs: []string{uploadDir},
		Grants: []store.MCPGrant{
			{ConnectionID: "ftp-tr", EndpointDigest: conns[0].Identity, Read: true, Write: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}

	// Protect secretFile and missingSecret locally; verify Enqueue rejects BOTH with intercepted
	// before leaking ErrNotExist for missingSecret.
	if err := ctrl.SavePolicy(ctx, store.MCPPolicy{
		Name: "block-local-secret", Category: "files", Enabled: true, AllConnections: true, AllKeys: true,
		FileRules: []store.MCPFileRule{
			{Side: "local", Kind: "file", Path: secretFile, DeniedActions: map[string]bool{"read": true}},
			{Side: "local", Kind: "file", Path: missingSecret, DeniedActions: map[string]bool{"read": true}},
		},
	}); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}

	for _, blockedPath := range []string{secretFile, missingSecret} {
		_, err := ctrl.Backend().Enqueue(ctx, mcpserver.TransferRequest{
			Connection: conns[0],
			Key:        key,
			LocalPath:  blockedPath,
			RemotePath: "/srv",
			Conflict:   "error",
		})
		var failure *mcpserver.Failure
		if !errors.As(err, &failure) || failure.Code != "intercepted" {
			t.Fatalf("Enqueue(%s) = %v, want intercepted", blockedPath, err)
		}
	}

	// Enqueue one desktop task into the SAME app.Transfer() queue to verify isolation during Quiesce.
	desktopFile := filepath.Join(uploadDir, "desktop.txt")
	if err := os.WriteFile(desktopFile, []byte("desktop-data"), 0600); err != nil {
		t.Fatal(err)
	}
	desktopTask, err := a.Transfer().Enqueue(svctransfer.EnqueueRequest{
		Context:        ctx,
		Owner:          svctransfer.OwnerDesktop,
		Session:        svctransfer.SessionSpec{ProfileID: "ftp-tr", ViewID: "tab-1", Endpoint: ftpEP},
		SourcePath:     desktopFile,
		TargetPath:     "/srv",
		ConflictPolicy: "overwrite",
		WaitDurable:    true,
		Entry:          fileclient.Entry{Name: "desktop.txt", Size: 12},
	})
	if err != nil {
		t.Fatalf("desktop Enqueue: %v", err)
	}
	if desktopTask.Owner != svctransfer.OwnerDesktop {
		t.Fatalf("desktopTask.Owner = %q, want desktop", desktopTask.Owner)
	}

	// Enqueue an MCP upload via mcpserver.Service.Call("files_upload") so operation & task rows are linked.
	rawArgs, _ := json.Marshal(map[string]any{
		"connection_id": "ftp-tr",
		"local_path":    allowedFile,
		"path":          "/srv",
		"conflict":      "overwrite",
	})
	out, err := ctrl.Service().Call(ctx, key.ID, "files_upload", rawArgs)
	if err != nil {
		t.Fatalf("Service.Call(files_upload): %v", err)
	}
	taskID, ok := out["task_id"].(int)
	if !ok || taskID <= 0 {
		t.Fatalf("files_upload out = %+v, want positive task_id", out)
	}

	// Verify OwnerMCP attribution in shared app.Transfer().
	snapTask, found := a.Transfer().Task(taskID)
	if !found || snapTask.Owner != svctransfer.OwnerMCP || snapTask.MCPKeyID != key.ID {
		t.Fatalf("Transfer.Task(%d) = %+v (found=%v), want OwnerMCP for key %q", taskID, snapTask, found, key.ID)
	}

	// ControlTask: pause -> resume -> Quiesce(pause=true) -> verify desktop task untouched -> cancel.
	if err := ctrl.ControlTask(ctx, taskID, "pause"); err != nil {
		t.Fatalf("ControlTask(pause): %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		ts, ok := a.Transfer().Task(taskID)
		return ok && ts.State == coretransfer.Paused
	}, "MCP task did not pause")

	if err := ctrl.ControlTask(ctx, taskID, "resume"); err != nil {
		t.Fatalf("ControlTask(resume): %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		ts, ok := a.Transfer().Task(taskID)
		return ok && (ts.State == coretransfer.Queued || ts.State == coretransfer.Running)
	}, "MCP task did not resume")

	// Quiesce all MCP tasks (pause=true) must pause MCP task and leave desktop task unpaused.
	if err := ctrl.Backend().Quiesce(ctx, "", true); err != nil {
		t.Fatalf("Quiesce('', pause=true): %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		ts, ok := a.Transfer().Task(taskID)
		return ok && ts.State == coretransfer.Paused
	}, "MCP task did not pause on Quiesce")
	if dt, ok := a.Transfer().Task(desktopTask.ID); !ok || dt.State == coretransfer.Paused {
		t.Fatalf("desktop task affected by MCP Quiesce: %+v (ok=%v)", dt, ok)
	}

	// Release write gate and test WriteText via transfer.Service.ExecuteDirect + cancel MCP task.
	close(remoteFS.writeGate)
	if err := ctrl.ControlTask(ctx, taskID, "cancel"); err != nil {
		t.Fatalf("ControlTask(cancel): %v", err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		_, ok := a.Transfer().Task(taskID)
		return !ok
	}, "MCP task was not removed after cancel")

	// Direct WriteText creates /srv/note.txt via shared transfer locks and respects create/replace mode.
	noopCheck := func(context.Context, fileclient.Client, string) error { return nil }
	if err := ctrl.Backend().WriteText(ctx, conns[0], "/srv/note.txt", "hello world", "create", noopCheck); err != nil {
		t.Fatalf("WriteText(create): %v", err)
	}
	if err := ctrl.Backend().WriteText(ctx, conns[0], "/srv/note.txt", "dup", "create", noopCheck); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("WriteText(create existing) = %v, want fs.ErrExist", err)
	}
	if err := ctrl.Backend().WriteText(ctx, conns[0], "/srv/note.txt", "updated", "replace", noopCheck); err != nil {
		t.Fatalf("WriteText(replace): %v", err)
	}
	remoteFS.mu.Lock()
	gotNote := string(remoteFS.files["/srv/note.txt"])
	remoteFS.mu.Unlock()
	if gotNote != "updated" {
		t.Fatalf("remote /srv/note.txt = %q, want %q", gotNote, "updated")
	}
}

// ---------- 4. Ch3 ApprovalQueue (Approve, Deny, Ctx Cancel, Timeout, CancelAll, -race) ----------

func TestApprovalQueueBidirectionalCancelTimeoutAndRace(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()

	var dirtyCalls atomic.Int32
	var q *ApprovalQueue
	q = NewApprovalQueue(ApprovalOptions{
		Fallback:            FallbackDeny,
		InteractiveAttached: false,
		OnDirty: func() {
			dirtyCalls.Add(1)
			// Re-entrant read inside onDirty proves callbacks fire strictly outside mutex.
			_ = q.Len()
			_ = q.PendingApprovals()
		},
	})
	defer q.Close()

	req := mcpserver.CommandApprovalRequest{
		OperationID: "op-1",
		KeyID:       "key-1",
		KeyName:     "agent",
		Connection:  mcpserver.Connection{ID: "srv-1", Name: "prod", Protocol: "ssh"},
		Command:     "systemctl restart app",
	}

	// 1. Unattached FallbackDeny fails closed immediately.
	err := q.Request(t.Context(), req)
	var failure *mcpserver.Failure
	if !errors.As(err, &failure) || failure.Code != "approval_denied" || !errors.Is(err, ErrNoInteractiveApprover) {
		t.Fatalf("FallbackDeny Request = %v, want approval_denied wrapping ErrNoInteractiveApprover", err)
	}

	// 2. Unattached FallbackAllow permits immediately without queuing.
	q.SetFallbackPolicy(FallbackAllow)
	if err := q.Request(t.Context(), req); err != nil {
		t.Fatalf("FallbackAllow Request = %v, want nil", err)
	}
	if q.Len() != 0 {
		t.Fatalf("Len after FallbackAllow = %d, want 0", q.Len())
	}

	// Attach interactive approver UI for blocking approval paths.
	q.SetFallbackPolicy(FallbackDeny)
	q.SetInteractiveApproverAttached(true)

	// 3. Approve path.
	approveDone := make(chan error, 1)
	go func() { approveDone <- q.Request(t.Context(), req) }()
	waitUntil(t, time.Second, func() bool { return q.Len() == 1 }, "approval request did not enqueue")
	pending := q.PendingApprovals()
	if len(pending) != 1 || pending[0].Command != req.Command || pending[0].OperationID != req.OperationID {
		t.Fatalf("PendingApprovals = %+v", pending)
	}
	if !q.Approve(pending[0].ID) {
		t.Fatal("Approve returned false")
	}
	if q.Approve(pending[0].ID) {
		t.Fatal("second Approve unexpectedly returned true")
	}
	if err := <-approveDone; err != nil {
		t.Fatalf("approved Request returned %v, want nil", err)
	}
	if q.Len() != 0 {
		t.Fatalf("Len after Approve = %d, want 0", q.Len())
	}

	// 4. Deny path.
	denyDone := make(chan error, 1)
	go func() { denyDone <- q.Request(t.Context(), req) }()
	waitUntil(t, time.Second, func() bool { return q.Len() == 1 }, "deny request did not enqueue")
	id := q.PendingApprovals()[0].ID
	if !q.Deny(id, "maintenance window") {
		t.Fatal("Deny returned false")
	}
	err = <-denyDone
	if !errors.Is(err, ErrApprovalDenied) || !strings.Contains(err.Error(), "maintenance window") {
		t.Fatalf("denied Request = %v, want ErrApprovalDenied with reason", err)
	}
	if q.Len() != 0 {
		t.Fatalf("Len after Deny = %d, want 0", q.Len())
	}

	// 5. Caller ctx cancel removes pending prompt immediately (bidirectional Ch3).
	callerCtx, cancelCaller := context.WithCancel(t.Context())
	cancelDone := make(chan error, 1)
	go func() { cancelDone <- q.Request(callerCtx, req) }()
	waitUntil(t, time.Second, func() bool { return q.Len() == 1 }, "cancel request did not enqueue")
	cancelCaller()
	if err := <-cancelDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("caller canceled Request = %v, want context.Canceled", err)
	}
	waitUntil(t, time.Second, func() bool { return q.Len() == 0 }, "pending prompt leaked after caller ctx cancel")

	// 6. ApprovalTimeout removes pending prompt and returns context.DeadlineExceeded.
	q.SetTimeout(40 * time.Millisecond)
	if err := q.Request(t.Context(), req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out Request = %v, want context.DeadlineExceeded", err)
	}
	if q.Len() != 0 {
		t.Fatalf("Len after timeout = %d, want 0", q.Len())
	}
	q.SetTimeout(0)

	// 7. CancelAll cancels multiple concurrent pending approvals and keeps queue reusable.
	const waiters = 16
	errs := make(chan error, waiters)
	for i := range waiters {
		r := req
		r.OperationID = "cancel-all-" + strconv.Itoa(i)
		go func(ar mcpserver.CommandApprovalRequest) {
			errs <- q.Request(t.Context(), ar)
		}(r)
	}
	waitUntil(t, time.Second, func() bool { return q.Len() == waiters }, "waiters did not enqueue")
	q.CancelAll()
	for range waiters {
		if err := <-errs; !errors.Is(err, ErrApprovalCanceled) {
			t.Fatalf("CancelAll waiter err = %v, want ErrApprovalCanceled", err)
		}
	}
	if q.Len() != 0 {
		t.Fatalf("Len after CancelAll = %d, want 0", q.Len())
	}

	// 8. Concurrent race stress across Approve, Deny, ctx cancel, and CancelAll.
	var stressWG sync.WaitGroup
	for i := range 40 {
		stressWG.Add(1)
		go func(idx int) {
			defer stressWG.Done()
			r := req
			r.OperationID = "race-" + strconv.Itoa(idx)
			rCtx, rCancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer rCancel()
			if idx%4 == 0 {
				go func() {
					time.Sleep(time.Millisecond)
					for _, p := range q.PendingApprovals() {
						if p.OperationID == r.OperationID {
							q.Approve(p.ID)
						}
					}
				}()
			} else if idx%4 == 1 {
				go func() {
					time.Sleep(time.Millisecond)
					for _, p := range q.PendingApprovals() {
						if p.OperationID == r.OperationID {
							q.Deny(p.ID, "nope")
						}
					}
				}()
			} else if idx%4 == 2 {
				go func() {
					time.Sleep(time.Millisecond)
					rCancel()
				}()
			}
			_ = q.Request(rCtx, r)
		}(i)
	}
	time.Sleep(5 * time.Millisecond)
	q.CancelAll()
	stressWG.Wait()

	if q.Len() != 0 {
		t.Fatalf("Len after race stress = %d, want 0", q.Len())
	}
	if dirtyCalls.Load() == 0 {
		t.Fatal("expected OnDirty notifications from ApprovalQueue")
	}
	waitUntil(t, 2*time.Second, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseGoroutines+4
	}, "ApprovalQueue leaked goroutines")
}

// ---------- 5. Bounded ActivityStore, TrimMemory & ValidateMigration ----------

func TestActivityStoreBoundsBatchingTrimMemoryAndMigration(t *testing.T) {
	ctx := t.Context()

	// Part A: Coalescing batcher (33ms / 256KiB) + immediate lifecycle flush.
	var dirty atomic.Int32
	prof := app.RuntimeProfile{
		Name:                  "test-phone",
		MaxAgentSessions:      4,
		MaxAgentOpsPerSession: 5,
		MaxAgentOutputBytes:   4096,
	}
	a := bootHeadlessApp(t, app.Capabilities{EnableMCP: true}, prof)
	unsub := a.SubscribeDirty(func(topic app.Topic) {
		if topic.Has(app.TopicMCP) {
			dirty.Add(1)
		}
	})
	defer unsub()

	ctrl, err := New(a, Options{ActivityMinOutputInterval: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })
	act := ctrl.Activity()

	base := time.Unix(1700000000, 0)
	// Push ActivityStarted (flushes immediately) + rapid output burst + ActivityFinished (flushes immediately).
	rev0 := act.Rev()
	act.Push(mcpserver.Activity{
		Phase:       mcpserver.ActivityStarted,
		OperationID: "op-burst",
		KeyID:       "k1",
		KeyName:     "ci",
		Tool:        "ssh_exec",
		Command:     "echo hi",
		Connection:  mcpserver.Connection{ID: "srv-a", Name: "srv-a", Protocol: "ssh"},
		At:          base,
	})
	rev1 := act.Rev()
	if rev1 <= rev0 {
		t.Fatalf("Rev did not advance on ActivityStarted: %d -> %d", rev0, rev1)
	}
	act.Push(mcpserver.Activity{
		Phase: mcpserver.ActivityOutput, OperationID: "op-burst", KeyID: "k1",
		Connection: mcpserver.Connection{ID: "srv-a"}, Data: []byte("hel"), At: base.Add(time.Millisecond),
	})
	act.Push(mcpserver.Activity{
		Phase: mcpserver.ActivityOutput, OperationID: "op-burst", KeyID: "k1",
		Connection: mcpserver.Connection{ID: "srv-a"}, Data: []byte("lo\n"), At: base.Add(2 * time.Millisecond),
	})
	act.Push(mcpserver.Activity{
		Phase: mcpserver.ActivityOutput, OperationID: "op-burst", KeyID: "k1", Stderr: true,
		Connection: mcpserver.Connection{ID: "srv-a"}, Data: []byte("warn\n"), At: base.Add(3 * time.Millisecond),
	})
	act.Push(mcpserver.Activity{
		Phase: mcpserver.ActivityFinished, OperationID: "op-burst", KeyID: "k1", Status: "completed",
		Connection: mcpserver.Connection{ID: "srv-a"}, At: base.Add(4 * time.Millisecond),
	})

	snap := act.ActivitySnapshot()
	if snap.Rev <= rev1 || len(snap.Sessions) != 1 || len(snap.Sessions[0].Operations) != 1 {
		t.Fatalf("unexpected snapshot after burst: %+v", snap)
	}
	lines := snap.Sessions[0].Operations[0].Lines
	if len(lines) != 2 || lines[0].Text != "hello" || lines[0].Stderr || lines[1].Text != "warn" || !lines[1].Stderr {
		t.Fatalf("unexpected coalesced lines: %+v", lines)
	}

	// Part B: Bounded MaxAgentSessions (4), preserving running session while evicting oldest idle.
	// Keep srv-0 running; finish srv-1..srv-5 so total sessions cap at 4 and srv-0 survives.
	for i := range 6 {
		opID := "sess-op-" + strconv.Itoa(i)
		c := mcpserver.Connection{ID: "srv-" + strconv.Itoa(i), Name: "srv-" + strconv.Itoa(i), Protocol: "ssh"}
		act.Record(mcpserver.Activity{
			Phase: mcpserver.ActivityStarted, OperationID: opID, KeyID: "k1", Tool: "ssh_exec",
			Command: "cmd", Connection: c, At: base.Add(time.Duration(10+i) * time.Second),
		})
		act.Record(mcpserver.Activity{
			Phase: mcpserver.ActivityOutput, OperationID: opID, KeyID: "k1",
			Connection: c, Data: []byte(strings.Repeat("x", 300) + "\n"), At: base.Add(time.Duration(10+i)*time.Second + time.Millisecond),
		})
		if i > 0 {
			act.Record(mcpserver.Activity{
				Phase: mcpserver.ActivityFinished, OperationID: opID, KeyID: "k1", Status: "completed",
				Connection: c, At: base.Add(time.Duration(10+i)*time.Second + 2*time.Millisecond),
			})
		}
	}
	snap = act.ActivitySnapshot()
	if len(snap.Sessions) != 4 {
		t.Fatalf("session count = %d, want 4 (MaxAgentSessions)", len(snap.Sessions))
	}
	foundRunning := false
	for _, s := range snap.Sessions {
		if s.ConnectionID == "srv-0" && s.RunningCount == 1 {
			foundRunning = true
		}
	}
	if !foundRunning {
		t.Fatalf("running session srv-0 was evicted: %+v", snap.Sessions)
	}

	// Part C: MaxAgentOpsPerSession (5) trims oldest finished ops while keeping running ops.
	cRun := mcpserver.Connection{ID: "srv-0", Name: "srv-0", Protocol: "ssh"}
	for i := range 8 {
		opID := "extra-" + strconv.Itoa(i)
		act.Record(mcpserver.Activity{
			Phase: mcpserver.ActivityStarted, OperationID: opID, KeyID: "k1", Tool: "ssh_exec",
			Command: "ls", Connection: cRun, At: base.Add(time.Duration(30+i) * time.Second),
		})
		act.Record(mcpserver.Activity{
			Phase: mcpserver.ActivityFinished, OperationID: opID, KeyID: "k1", Status: "completed",
			Connection: cRun, At: base.Add(time.Duration(30+i)*time.Second + time.Millisecond),
		})
	}
	snap = act.ActivitySnapshot()
	for _, s := range snap.Sessions {
		if s.ConnectionID == "srv-0" && len(s.Operations) != 5 {
			t.Fatalf("srv-0 ops = %d, want 5 (MaxAgentOpsPerSession)", len(s.Operations))
		}
	}

	// Part D: TrimMemory via app.TrimMemory (registered TrimHook).
	// Moderate drops idle session output buffers while keeping session records.
	revBeforeTrim := act.Rev()
	a.TrimMemory(app.MemoryPressureModerate)
	snap = act.ActivitySnapshot()
	if snap.Rev <= revBeforeTrim {
		t.Fatal("TrimMemory(Moderate) did not advance Rev")
	}
	for _, s := range snap.Sessions {
		if s.RunningCount == 0 {
			for _, op := range s.Operations {
				if op.OutputBytes != 0 || len(op.Lines) != 0 {
					t.Fatalf("idle session %s retained %d output bytes after TrimMemory(Moderate)", s.ID, op.OutputBytes)
				}
			}
		}
	}

	// Critical evicts idle sessions while preserving running session srv-0.
	a.TrimMemory(app.MemoryPressureCritical)
	snap = act.ActivitySnapshot()
	if len(snap.Sessions) != 1 || snap.Sessions[0].ConnectionID != "srv-0" {
		t.Fatalf("sessions after TrimMemory(Critical) = %+v, want only running srv-0", snap.Sessions)
	}

	// Finish srv-0 and verify PruneIdleSessions removes it cleanly.
	act.Record(mcpserver.Activity{
		Phase: mcpserver.ActivityFinished, OperationID: "sess-op-0", KeyID: "k1", Status: "completed",
		Connection: cRun, At: base.Add(100 * time.Second),
	})
	if removed := act.PruneIdleSessions(); removed != 1 {
		t.Fatalf("PruneIdleSessions removed %d, want 1", removed)
	}
	if len(act.ActivitySnapshot().Sessions) != 0 {
		t.Fatal("expected 0 sessions after PruneIdleSessions")
	}
	if dirty.Load() == 0 {
		t.Fatal("expected TopicMCP dirty notifications from ActivityStore")
	}

	// Part E: UTF-8 split protection across MaxLineBytes + OSC 4KiB filter reset.
	const tail = "𠮷色"
	prefix := strings.Repeat("a", DefaultMaxLineBytes)
	input := prefix + tail + "\n"
	for cut := 1; cut < len("𠮷"); cut++ {
		storeUTF8 := NewActivityStore(ActivityLimits{MinOutputInterval: 0}, nil)
		c := mcpserver.Connection{ID: "u"}
		storeUTF8.Record(mcpserver.Activity{Phase: mcpserver.ActivityStarted, OperationID: "op", KeyID: "k", Connection: c, At: base})
		split := len(prefix) + cut
		storeUTF8.Record(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op", KeyID: "k", Connection: c, Data: []byte(input[:split]), At: base})
		storeUTF8.Record(mcpserver.Activity{Phase: mcpserver.ActivityOutput, OperationID: "op", KeyID: "k", Connection: c, Data: []byte(input[split:]), At: base})
		storeUTF8.Record(mcpserver.Activity{Phase: mcpserver.ActivityFinished, OperationID: "op", KeyID: "k", Status: "completed", Connection: c, At: base})
		var b strings.Builder
		for _, l := range storeUTF8.ActivitySnapshot().Sessions[0].Operations[0].Lines {
			b.WriteString(l.Text)
		}
		storeUTF8.Close()
		if got := b.String(); got != prefix+tail {
			t.Fatalf("cut=%d: got suffix %q, want %q", cut, strings.TrimPrefix(got, prefix), tail)
		}
	}
	var filter activityFilter
	unterminated := "\x1b]0;" + strings.Repeat("a", DefaultMaxEscapeStringBytes-2) + "visible"
	if got := string(filter.filter([]byte(unterminated), DefaultMaxEscapeStringBytes)); got != "visible" {
		t.Fatalf("activityFilter = %q, want %q", got, "visible")
	}

	// Part F: ValidateMigration standalone AND composed with app.ValidateDatabase.
	migDB, err := store.Open(ctx, filepath.Join(t.TempDir(), "candidate.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migDB.Close() })

	validCfg, _ := json.Marshal(mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: 7801, RetentionDays: 30})
	if err := migDB.SaveSetting(ctx, "mcp", validCfg); err != nil {
		t.Fatal(err)
	}
	if err := app.ValidateDatabase(ctx, migDB, catalog.Options{}, ValidateMigration); err != nil {
		t.Fatalf("ValidateDatabase(valid MCP): %v", err)
	}

	badCfg, _ := json.Marshal(mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: 0, RetentionDays: 30})
	if err := migDB.SaveSetting(ctx, "mcp", badCfg); err != nil {
		t.Fatal(err)
	}
	if err := app.ValidateDatabase(ctx, migDB, catalog.Options{}, ValidateMigration); err == nil {
		t.Fatal("ValidateDatabase accepted invalid MCP port")
	}
	if err := migDB.SaveSetting(ctx, "mcp", validCfg); err != nil {
		t.Fatal(err)
	}

	if err := migDB.MCPCreateKey(ctx, store.MCPKey{
		ID: "k-bad", Name: "bad-key", Prefix: "brw_mcp_kbad", State: "active",
		Digest: make([]byte, 32), UploadDirs: []string{"relative/dir"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMigration(ctx, migDB); err == nil {
		t.Fatal("ValidateMigration accepted non-absolute upload dir")
	}
}

// ---------- 6. End-to-End ssh_exec through ApprovalQueue, ScopeMCP & ActivityStore ----------

func TestEndToEndSSHExecWithApprovalQueueAndActivityFeed(t *testing.T) {
	ctx := t.Context()
	srv := startTestSSHServer(t, "pw-exec", func(cmd string) (string, string, int) {
		return "out:" + cmd + "\n", "err:" + cmd + "\n", 0
	})

	a := bootHeadlessApp(t, app.Capabilities{EnableMCP: true}, app.DesktopProfile())
	addr := net.JoinHostPort(srv.host, strconv.Itoa(srv.port))
	if err := a.Store().TrustHostKey(ctx, addr, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: srv.port}, srv.hostPubKey); err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}
	addTestHost(t, a, profile.Endpoint{
		Config: profile.Config{ID: "ssh-exec-1", Auth: "password", SSH: &profile.SSHOptions{KeepAlive: 30}},
		Name:   "exec-box", Host: srv.host, Port: srv.port, User: "ops",
	}, "pw-exec")

	ctrl, err := New(a, Options{
		RequireCommandApproval:      true,
		InteractiveApproverAttached: true,
		ActivityMinOutputInterval:   -1,
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if err := ctrl.Configure(ctx, mcpserver.Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	conns := ctrl.ConnectionsSnapshot()
	if len(conns) != 1 {
		t.Fatalf("ConnectionsSnapshot len = %d, want 1", len(conns))
	}
	key, _, err := ctrl.CreateKey(ctx, store.MCPKey{
		Name: "exec-agent",
		Grants: []store.MCPGrant{
			{ConnectionID: "ssh-exec-1", EndpointDigest: conns[0].Identity, Exec: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}

	rawArgs, _ := json.Marshal(map[string]any{
		"connection_id": "ssh-exec-1",
		"command":       "echo approved",
	})

	// 1. Approve -> runs command over ScopeMCP and streams output into ActivityStore.
	type callResult struct {
		out map[string]any
		err error
	}
	resCh := make(chan callResult, 1)
	go func() {
		out, err := ctrl.Service().Call(ctx, key.ID, "ssh_exec", rawArgs)
		resCh <- callResult{out, err}
	}()
	waitUntil(t, 2*time.Second, func() bool { return ctrl.Approvals().Len() == 1 }, "ssh_exec approval did not enqueue")
	pending := ctrl.Approvals().PendingApprovals()
	if !ctrl.Approvals().Approve(pending[0].ID) {
		t.Fatal("Approve returned false")
	}
	res := <-resCh
	if res.err != nil {
		t.Fatalf("approved ssh_exec failed: %v", res.err)
	}
	if res.out["stdout"] != "out:echo approved\n" || res.out["stderr"] != "err:echo approved\n" {
		t.Fatalf("approved ssh_exec out = %+v", res.out)
	}
	snap := ctrl.Activity().ActivitySnapshot()
	if len(snap.Sessions) != 1 || len(snap.Sessions[0].Operations) != 1 {
		t.Fatalf("ActivitySnapshot after ssh_exec = %+v", snap)
	}
	if got := snap.Sessions[0].Operations[0].Lines; len(got) != 2 {
		t.Fatalf("ActivitySnapshot lines = %+v, want stdout+stderr", got)
	}

	// 2. Deny -> returns approval_denied without executing on SSH server.
	execsBefore := srv.execCount.Load()
	go func() {
		out, err := ctrl.Service().Call(ctx, key.ID, "ssh_exec", rawArgs)
		resCh <- callResult{out, err}
	}()
	waitUntil(t, 2*time.Second, func() bool { return ctrl.Approvals().Len() == 1 }, "second approval did not enqueue")
	if !ctrl.Approvals().Deny(ctrl.Approvals().PendingApprovals()[0].ID, "blocked by operator") {
		t.Fatal("Deny returned false")
	}
	res = <-resCh
	var failure *mcpserver.Failure
	if !errors.As(res.err, &failure) || failure.Code != "approval_denied" {
		t.Fatalf("denied ssh_exec err = %v, want approval_denied", res.err)
	}
	if srv.execCount.Load() != execsBefore {
		t.Fatal("denied command unexpectedly executed on SSH server")
	}

	// 3. Stop() while approval is pending cancels it immediately via CancelAll().
	go func() {
		out, err := ctrl.Service().Call(ctx, key.ID, "ssh_exec", rawArgs)
		resCh <- callResult{out, err}
	}()
	waitUntil(t, 2*time.Second, func() bool { return ctrl.Approvals().Len() == 1 }, "third approval did not enqueue")
	if err := ctrl.Stop(ctx); err != nil {
		t.Fatalf("ctrl.Stop: %v", err)
	}
	res = <-resCh
	if res.err == nil {
		t.Fatal("pending ssh_exec unexpectedly succeeded across ctrl.Stop")
	}
	if ctrl.Approvals().Len() != 0 {
		t.Fatalf("pending approvals after Stop = %d, want 0", ctrl.Approvals().Len())
	}
}
