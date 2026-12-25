package agenttools

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"golang.org/x/crypto/ssh"
)

func bootTestApp(t *testing.T, caps app.Capabilities) *app.App {
	t.Helper()
	if caps.DataDir == "" {
		caps.DataDir = t.TempDir()
	}
	if caps.AppVersion == "" {
		caps.AppVersion = "test"
	}
	a := app.New(caps, app.DesktopProfile())
	if err := a.Boot(t.Context()); err != nil {
		t.Fatalf("App.Boot: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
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
			t.Fatalf("UpsertGroup: %v", err)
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
		t.Fatalf("UpsertHost: %v", err)
	}
	var changes *store.VaultChanges
	if len(items) > 0 {
		changes, err = a.Catalog().PrepareCatalogVaultChanges(items, nil)
		if err != nil {
			t.Fatalf("PrepareCatalogVaultChanges: %v", err)
		}
	}
	if err := a.SaveCatalogWithWorkspace(t.Context(), nil, changes); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}
	return rec
}

type testSSHServer struct {
	host       string
	port       int
	hostPubKey ssh.PublicKey
	connCount  atomic.Int32
}

func startTestSSHServer(t *testing.T, password string, onExec func(string) (string, string, int)) *testSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{ServerVersion: "SSH-2.0-BurrowAgentTest"}
	cfg.PasswordCallback = func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if string(pass) == password {
			return &ssh.Permissions{}, nil
		}
		return nil, errors.New("bad password")
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	srv := &testSSHServer{host: "127.0.0.1", port: addr.Port, hostPubKey: signer.PublicKey()}

	var mu sync.Mutex
	rawConns := map[net.Conn]struct{}{}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			rawConns[nc] = struct{}{}
			mu.Unlock()
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(rawConns, c)
					mu.Unlock()
					_ = c.Close()
				}()
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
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
					go func() {
						defer ch.Close()
						for req := range chReqs {
							switch req.Type {
							case "pty-req", "window-change", "env":
								_ = req.Reply(true, nil)
							case "shell":
								_ = req.Reply(true, nil)
								_, _ = io.Copy(ch, ch)
								return
							case "exec":
								var p struct{ Command string }
								_ = ssh.Unmarshal(req.Payload, &p)
								_ = req.Reply(true, nil)
								stdout, stderr, code := "out:"+p.Command, "", 0
								if onExec != nil {
									stdout, stderr, code = onExec(p.Command)
								}
								if stdout != "" {
									_, _ = io.WriteString(ch, stdout)
								}
								if stderr != "" {
									_, _ = io.WriteString(ch.Stderr(), stderr)
								}
								var status [4]byte
								binary.BigEndian.PutUint32(status[:], uint32(code))
								_, _ = ch.SendRequest("exit-status", false, status[:])
								return
							default:
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}(nc)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for c := range rawConns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return srv
}

type staticHostKeyStore struct{ key ssh.PublicKey }

func (s staticHostKeyStore) HostKeyAlgorithms(context.Context, string, int) ([]string, error) {
	return nil, nil
}

func (s staticHostKeyStore) CheckHostKey(context.Context, string, net.Addr, ssh.PublicKey) error {
	return nil
}

func (s staticHostKeyStore) TrustHostKey(context.Context, string, net.Addr, ssh.PublicKey) error {
	return nil
}

// chrootLocalClient wraps fileclient.Local over a temp root so remote POSIX
// paths ("/...") execute against an isolated directory on disk.
type chrootLocalClient struct {
	root string
	base fileclient.Client
}

func newChrootClient(root string) fileclient.Client {
	return &chrootLocalClient{root: root, base: fileclient.NewLocal()}
}

func (c *chrootLocalClient) mapPath(p string) string {
	rel := strings.TrimPrefix(p, "/")
	if rel == "" {
		return c.root
	}
	return filepath.Join(c.root, filepath.FromSlash(rel))
}

func (c *chrootLocalClient) InitialPath(context.Context) (string, error) { return "/", nil }
func (c *chrootLocalClient) ReadDir(ctx context.Context, p string) ([]fileclient.Entry, error) {
	return c.base.ReadDir(ctx, c.mapPath(p))
}
func (c *chrootLocalClient) Stat(ctx context.Context, p string) (fileclient.Entry, error) {
	return c.base.Stat(ctx, c.mapPath(p))
}
func (c *chrootLocalClient) OpenRead(ctx context.Context, p string, off int64) (io.ReadCloser, error) {
	return c.base.OpenRead(ctx, c.mapPath(p), off)
}
func (c *chrootLocalClient) OpenWrite(ctx context.Context, p string, off int64, trunc bool) (io.WriteCloser, error) {
	return c.base.OpenWrite(ctx, c.mapPath(p), off, trunc)
}
func (c *chrootLocalClient) Mkdir(ctx context.Context, p string) error {
	return c.base.Mkdir(ctx, c.mapPath(p))
}
func (c *chrootLocalClient) Rename(ctx context.Context, oldName, newName string, opts ...fileclient.RenameOptions) error {
	return c.base.Rename(ctx, c.mapPath(oldName), c.mapPath(newName), opts...)
}
func (c *chrootLocalClient) Remove(ctx context.Context, p string, dir bool) error {
	return c.base.Remove(ctx, c.mapPath(p), dir)
}
func (c *chrootLocalClient) Done() <-chan struct{} { return c.base.Done() }
func (c *chrootLocalClient) Close() error          { return c.base.Close() }

func TestListConnectionsMergeQueryAndDigest(t *testing.T) {
	a := bootTestApp(t, app.Capabilities{})
	addTestHost(t, a, profile.Endpoint{ID: "ssh-1", Name: "prod-api", Host: "10.0.0.1", Port: 22, User: "ops", Auth: "password"}, "secret")
	addTestHost(t, a, profile.Endpoint{ID: "sftp-1", Name: "prod-api-files", Protocol: "sftp", Host: "10.0.0.1", Port: 22, User: "ops", Auth: "password"}, "secret")
	addTestHost(t, a, profile.Endpoint{ID: "ssh-2", Name: "staging-db", Host: "10.0.0.2", Port: 22, User: "dba", Auth: "password"}, "secret2")

	rt := New(a)
	all, err := rt.Connections(t.Context())
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	byID := map[string]Connection{}
	for _, c := range all {
		byID[c.ID] = c
	}
	if byID["sftp-1"].CanonicalID != "ssh-1" {
		t.Fatalf("expected sftp-1 to merge into ssh-1, got CanonicalID=%q", byID["sftp-1"].CanonicalID)
	}

	scope := StaticScope{
		{ConnectionID: "ssh-1", EndpointDigest: byID["ssh-1"].Identity, Exec: true},
		{ConnectionID: "sftp-1", EndpointDigest: byID["sftp-1"].Identity, Read: true},
		{ConnectionID: "ssh-2", EndpointDigest: "stale-digest", Exec: true},
	}

	listed, err := rt.ListConnections(t.Context(), scope, ListConnectionsInput{})
	if err != nil {
		t.Fatalf("ListConnections: %v", err)
	}
	if listed.Total != 1 || len(listed.Connections) != 1 {
		t.Fatalf("expected 1 merged valid connection, got %+v", listed)
	}
	got := listed.Connections[0]
	if got.ID != "ssh-1" || !got.SSHExec || !got.FilesRead || got.FilesWrite {
		t.Fatalf("unexpected merged flags: %+v", got)
	}

	// Query filter matches host/name/user.
	filtered, err := rt.ListConnections(t.Context(), scope, ListConnectionsInput{Query: "nonexistent"})
	if err != nil || filtered.Total != 0 {
		t.Fatalf("expected 0 results for nonexistent query, got %+v err=%v", filtered, err)
	}
	matched, err := rt.ListConnections(t.Context(), scope, ListConnectionsInput{Query: "PROD"})
	if err != nil || matched.Total != 1 {
		t.Fatalf("expected case-insensitive query match, got %+v err=%v", matched, err)
	}

	// Explicit protocol filter preserves original sftp profile ID.
	sftpOnly, err := rt.ListConnections(t.Context(), scope, ListConnectionsInput{Protocol: "sftp"})
	if err != nil || len(sftpOnly.Connections) != 1 || sftpOnly.Connections[0].ID != "sftp-1" {
		t.Fatalf("expected explicit sftp protocol filter to retain sftp-1, got %+v err=%v", sftpOnly, err)
	}

	// Resolve falls back to merged SFTP grant when requesting read via ssh-1.
	resolved, err := rt.Resolve(t.Context(), scope, "ssh-1", CapabilityRead)
	if err != nil || resolved.ID != "sftp-1" {
		t.Fatalf("expected read on ssh-1 to resolve to sftp-1, got %+v err=%v", resolved, err)
	}
}

func TestExecSSHScopeIsolationAndGateRevalidation(t *testing.T) {
	srv := startTestSSHServer(t, "pw", func(cmd string) (string, string, int) {
		return "hello " + cmd, "warn:" + cmd, 0
	})
	a := bootTestApp(t, app.Capabilities{
		ConnOptions: &conn.Options{HostKeys: staticHostKeyStore{key: srv.hostPubKey}},
	})
	addTestHost(t, a, profile.Endpoint{ID: "h1", Name: "srv", Host: srv.host, Port: srv.port, User: "ops", Auth: "password"}, "pw")

	rt := New(a)
	conns, err := rt.Connections(t.Context())
	if err != nil || len(conns) != 1 {
		t.Fatalf("Connections: %v (%d)", err, len(conns))
	}
	scope := StaticScope{{ConnectionID: "h1", EndpointDigest: conns[0].Identity, Exec: true}}

	// Open a terminal shell in ScopeTerminal to prove CloseConnections isolates ScopeAgent.
	spec := conn.EndpointSpec{
		ProfileID: "h1",
		Endpoint:  profile.Endpoint{ID: "h1", Host: srv.host, Port: srv.port, User: "ops", Auth: "password", PasswordSaved: true, PasswordRevision: "rev-h1"},
	}
	shell, err := a.Conn().OpenShell(t.Context(), conn.ScopeTerminal, spec, conn.PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	var observedOut, observedErr strings.Builder
	out, err := rt.ExecSSH(t.Context(), scope, nil, OutputFunc(func(stderr bool, data []byte) {
		if stderr {
			observedErr.Write(data)
		} else {
			observedOut.Write(data)
		}
	}), ExecSSHInput{ConnectionID: "h1", Command: "uname -a", TimeoutSeconds: 15})
	if err != nil {
		t.Fatalf("ExecSSH: %v", err)
	}
	if out.Stdout != "hello uname -a" || out.Stderr != "warn:uname -a" || out.ExitCode == nil || *out.ExitCode != 0 || !out.OutputComplete {
		t.Fatalf("unexpected ExecSSH output: %+v", out)
	}
	if observedOut.String() != "hello uname -a" || observedErr.String() != "warn:uname -a" {
		t.Fatalf("observer mismatch: out=%q err=%q", observedOut.String(), observedErr.String())
	}

	// Gate denial blocks execution.
	_, err = rt.ExecSSH(t.Context(), scope, GateFunc(func(context.Context, ActionRequest) error {
		return fail("approval_denied", errors.New("denied by user"))
	}), nil, ExecSSHInput{ConnectionID: "h1", Command: "rm -rf /tmp/x"})
	if ErrorCode(err) != "approval_denied" {
		t.Fatalf("expected approval_denied, got %v (code=%s)", err, ErrorCode(err))
	}

	// Mutating endpoint while waiting in Gate fails post-approval identity recheck.
	_, err = rt.ExecSSH(t.Context(), scope, GateFunc(func(ctx context.Context, req ActionRequest) error {
		addTestHost(t, a, profile.Endpoint{ID: "h1", Name: "srv", Host: srv.host, Port: srv.port, User: "root", Auth: "password"}, "pw")
		return nil
	}), nil, ExecSSHInput{ConnectionID: "h1", Command: "id"})
	if ErrorCode(err) != "permission_denied" {
		t.Fatalf("expected permission_denied after identity drift during approval, got %v (code=%s)", err, ErrorCode(err))
	}

	// CloseConnections closes ScopeAgent without touching ScopeTerminal.
	rt.CloseConnections()
	if got := a.Conn().RefCount(conn.RefFilter{Scope: conn.ScopeAgent, ProfileID: "h1"}); got != 0 {
		t.Fatalf("expected ScopeAgent refcount 0, got %d", got)
	}
	if got := a.Conn().RefCount(conn.RefFilter{Scope: conn.ScopeTerminal, ProfileID: "h1"}); got != 1 {
		t.Fatalf("expected ScopeTerminal refcount 1, got %d", got)
	}
}

func TestRemoteFileToolsSafetyAndSemantics(t *testing.T) {
	remoteRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteRoot, "hello.txt"), []byte("你好世界-hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(remoteRoot, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteRoot, "sub", "inner.txt"), []byte("inner"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(remoteRoot, "hello.txt"), filepath.Join(remoteRoot, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(remoteRoot, "sub"), filepath.Join(remoteRoot, "linkdir")); err != nil {
		t.Fatal(err)
	}

	srv := startTestSSHServer(t, "pw", nil)
	a := bootTestApp(t, app.Capabilities{
		ConnOptions: &conn.Options{
			HostKeys: staticHostKeyStore{key: srv.hostPubKey},
			OpenSFTP: func(context.Context, *sshclient.Connection, fileclient.SFTPOptions) (fileclient.Client, error) {
				return newChrootClient(remoteRoot), nil
			},
		},
	})
	addTestHost(t, a, profile.Endpoint{ID: "h1", Name: "srv", Host: srv.host, Port: srv.port, User: "ops", Auth: "password"}, "pw")

	rt := New(a)
	conns, err := rt.Connections(t.Context())
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	scope := StaticScope{{ConnectionID: "h1", EndpointDigest: conns[0].Identity, Read: true, Write: true}}

	// ListFiles returns sorted entries with pagination.
	listOut, err := rt.ListFiles(t.Context(), scope, nil, ListFilesInput{ConnectionID: "h1", Path: "/", Limit: 2})
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if listOut.Total < 4 || len(listOut.Entries) != 2 || !listOut.HasMore {
		t.Fatalf("unexpected ListFiles pagination: %+v", listOut)
	}

	// StatFile succeeds on leaf symlink without following it.
	statOut, err := rt.StatFile(t.Context(), scope, nil, StatFileInput{ConnectionID: "h1", Path: "/link.txt"})
	if err != nil || !statOut.Entry.Symlink {
		t.Fatalf("expected StatFile to report symlink metadata, got %+v err=%v", statOut, err)
	}

	// ReadFile, ListFiles, and WriteFile refuse symlinks (both leaf and ancestor).
	if _, err := rt.ReadFile(t.Context(), scope, nil, ReadFileInput{ConnectionID: "h1", Path: "/link.txt"}); ErrorCode(err) != "path_unverifiable" {
		t.Fatalf("expected path_unverifiable reading leaf symlink, got %v", err)
	}
	if _, err := rt.ReadFile(t.Context(), scope, nil, ReadFileInput{ConnectionID: "h1", Path: "/linkdir/inner.txt"}); ErrorCode(err) != "path_unverifiable" {
		t.Fatalf("expected path_unverifiable reading through symlink dir, got %v", err)
	}
	if _, err := rt.ListFiles(t.Context(), scope, nil, ListFilesInput{ConnectionID: "h1", Path: "/linkdir"}); ErrorCode(err) != "path_unverifiable" {
		t.Fatalf("expected path_unverifiable listing symlink dir, got %v", err)
	}

	// ReadFile aligns truncation to whole UTF-8 runes ("你好世界" = 12 bytes, 3 bytes per rune).
	readOut, err := rt.ReadFile(t.Context(), scope, nil, ReadFileInput{ConnectionID: "h1", Path: "/hello.txt", Offset: 0, Length: 5})
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if readOut.Text != "你" || readOut.Bytes != 3 || !readOut.Truncated {
		t.Fatalf("unexpected UTF-8 aligned ReadFile result: %+v", readOut)
	}

	// Path validation rejects relative paths and dot segments.
	if _, err := rt.ReadFile(t.Context(), scope, nil, ReadFileInput{ConnectionID: "h1", Path: "/sub/../hello.txt"}); ErrorCode(err) != "invalid_argument" {
		t.Fatalf("expected invalid_argument for dot segment, got %v", err)
	}

	// WriteFile create succeeds once, fails on conflict, replace updates atomically.
	writeOut, err := rt.WriteFile(t.Context(), scope, nil, WriteFileInput{
		ConnectionID: "h1", Path: "/new.txt", Text: "v1", Mode: "create",
	})
	if err != nil || writeOut.CommitStatus != "committed" || writeOut.Bytes != 2 {
		t.Fatalf("WriteFile create: %+v err=%v", writeOut, err)
	}
	if _, err := rt.WriteFile(t.Context(), scope, nil, WriteFileInput{
		ConnectionID: "h1", Path: "/new.txt", Text: "v2", Mode: "create",
	}); ErrorCode(err) != "conflict" {
		t.Fatalf("expected conflict on duplicate create, got %v", err)
	}
	if _, err := rt.WriteFile(t.Context(), scope, nil, WriteFileInput{
		ConnectionID: "h1", Path: "/missing.txt", Text: "v2", Mode: "replace",
	}); ErrorCode(err) != "not_found" {
		t.Fatalf("expected not_found on replace missing file, got %v", err)
	}
	if _, err := rt.WriteFile(t.Context(), scope, nil, WriteFileInput{
		ConnectionID: "h1", Path: "/new.txt", Text: "v2-updated", Mode: "replace",
	}); err != nil {
		t.Fatalf("WriteFile replace: %v", err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(remoteRoot, "new.txt"))
	if err != nil || string(gotBytes) != "v2-updated" {
		t.Fatalf("unexpected replaced content: %q err=%v", string(gotBytes), err)
	}

	// Synchronous UploadFile and DownloadFile with conflict policies and size cap.
	localDir := t.TempDir()
	uploadSrc := filepath.Join(localDir, "up.bin")
	if err := os.WriteFile(uploadSrc, []byte("upload-payload"), 0644); err != nil {
		t.Fatal(err)
	}
	upOut, err := rt.UploadFile(t.Context(), scope, nil, TransferFileInput{
		ConnectionID: "h1", LocalPath: uploadSrc, RemotePath: "/sub", Conflict: "error",
	})
	if err != nil || upOut.RemotePath != "/sub/up.bin" || upOut.Bytes != 14 {
		t.Fatalf("UploadFile: %+v err=%v", upOut, err)
	}
	if _, err := rt.UploadFile(t.Context(), scope, nil, TransferFileInput{
		ConnectionID: "h1", LocalPath: uploadSrc, RemotePath: "/sub/up.bin", Conflict: "error",
	}); ErrorCode(err) != "conflict" {
		t.Fatalf("expected conflict uploading duplicate file, got %v", err)
	}
	renamedOut, err := rt.UploadFile(t.Context(), scope, nil, TransferFileInput{
		ConnectionID: "h1", LocalPath: uploadSrc, RemotePath: "/sub/up.bin", Conflict: "rename",
	})
	if err != nil || renamedOut.RemotePath != "/sub/up (2).bin" {
		t.Fatalf("UploadFile rename: %+v err=%v", renamedOut, err)
	}
	if _, err := rt.UploadFile(t.Context(), scope, nil, TransferFileInput{
		ConnectionID: "h1", LocalPath: uploadSrc, RemotePath: "/sub/too-big.bin", Conflict: "overwrite", MaxBytes: 4,
	}); ErrorCode(err) != "invalid_argument" {
		t.Fatalf("expected invalid_argument for oversize upload, got %v", err)
	}

	dlOut, err := rt.DownloadFile(t.Context(), scope, nil, TransferFileInput{
		ConnectionID: "h1", RemotePath: "/sub/up.bin", LocalPath: localDir, Conflict: "rename",
	})
	if err != nil || filepath.Base(dlOut.LocalPath) != "up (2).bin" || dlOut.Bytes != 14 {
		t.Fatalf("DownloadFile rename: %+v err=%v", dlOut, err)
	}
	skipOut, err := rt.DownloadFile(t.Context(), scope, nil, TransferFileInput{
		ConnectionID: "h1", RemotePath: "/sub/up.bin", LocalPath: uploadSrc, Conflict: "skip",
	})
	if err != nil || !skipOut.Skipped {
		t.Fatalf("DownloadFile skip: %+v err=%v", skipOut, err)
	}
}
