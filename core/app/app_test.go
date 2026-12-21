package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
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

	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/monitor"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
	"golang.org/x/crypto/ssh"
)

// ---------- Test Helpers & Doubles ----------

type blockingFileClient struct {
	root       string
	local      fileclient.Client
	done       chan struct{}
	closeOnce  sync.Once
	closed     atomic.Bool
	readStart  chan struct{}
	startOnce  sync.Once
	blockReads bool
}

func newBlockingFileClient(root string, blockReads bool) *blockingFileClient {
	return &blockingFileClient{
		root:       root,
		local:      fileclient.NewLocal(),
		done:       make(chan struct{}),
		readStart:  make(chan struct{}),
		blockReads: blockReads,
	}
}

func (c *blockingFileClient) resolve(name string) string {
	return filepath.Join(c.root, filepath.FromSlash(strings.TrimPrefix(path.Clean("/"+name), "/")))
}

func (c *blockingFileClient) InitialPath(context.Context) (string, error) {
	return "/", nil
}

func (c *blockingFileClient) ReadDir(ctx context.Context, name string) ([]fileclient.Entry, error) {
	return c.local.ReadDir(ctx, c.resolve(name))
}

func (c *blockingFileClient) Stat(ctx context.Context, name string) (fileclient.Entry, error) {
	return c.local.Stat(ctx, c.resolve(name))
}

func (c *blockingFileClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	f, err := c.local.OpenRead(ctx, c.resolve(name), offset)
	if err != nil {
		return nil, err
	}
	if !c.blockReads {
		return f, nil
	}
	return &blockingReader{
		rc:        f,
		ctx:       ctx,
		done:      c.done,
		startOnce: &c.startOnce,
		readStart: c.readStart,
	}, nil
}

func (c *blockingFileClient) OpenWrite(ctx context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	return c.local.OpenWrite(ctx, c.resolve(name), offset, truncate)
}

func (c *blockingFileClient) Mkdir(ctx context.Context, name string) error {
	return c.local.Mkdir(ctx, c.resolve(name))
}

func (c *blockingFileClient) Rename(ctx context.Context, oldName, newName string, opts ...fileclient.RenameOptions) error {
	return c.local.Rename(ctx, c.resolve(oldName), c.resolve(newName), opts...)
}

func (c *blockingFileClient) Remove(ctx context.Context, name string, dir bool) error {
	return c.local.Remove(ctx, c.resolve(name), dir)
}

func (c *blockingFileClient) Done() <-chan struct{} { return c.done }

func (c *blockingFileClient) Close() error {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		close(c.done)
	})
	return nil
}

type blockingReader struct {
	rc        io.ReadCloser
	ctx       context.Context
	done      <-chan struct{}
	startOnce *sync.Once
	readStart chan struct{}
}

func (r *blockingReader) Read(p []byte) (int, error) {
	r.startOnce.Do(func() { close(r.readStart) })
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	case <-r.done:
		return 0, io.ErrClosedPipe
	}
}

func (r *blockingReader) Close() error { return r.rc.Close() }

type fakeSampler struct {
	mu      sync.Mutex
	samples int
}

func (s *fakeSampler) Sample(_ context.Context) (hostinfo.Metrics, error) {
	s.mu.Lock()
	s.samples++
	v := float64(s.samples)
	s.mu.Unlock()
	cpu := v
	mem := v
	down := v * 10
	up := v * 5
	return hostinfo.Metrics{
		CPU:    &cpu,
		Memory: &mem,
		Load:   "0.50 0.40 0.30",
		Cores:  4,
		Down:   &down,
		Up:     &up,
	}, nil
}

func (s *fakeSampler) Reset() {}

func (s *fakeSampler) Disk(context.Context, string) (hostinfo.Usage, error) {
	return hostinfo.Usage{Total: 1000, Free: 400}, nil
}

type loopbackSSHServer struct {
	host   string
	port   int
	pubKey ssh.PublicKey
	ln     net.Listener
	wg     sync.WaitGroup
}

func startLoopbackSSHServer(t *testing.T, user, password string) *loopbackSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == user && string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("invalid credentials")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	srv := &loopbackSSHServer{
		host:   host,
		port:   port,
		pubKey: signer.PublicKey(),
		ln:     ln,
	}

	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			srv.wg.Add(1)
			go func(raw net.Conn) {
				defer srv.wg.Done()
				sconn, chans, reqs, hsErr := ssh.NewServerConn(raw, cfg)
				if hsErr != nil {
					_ = raw.Close()
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						_ = ch.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					channel, creqs, err := ch.Accept()
					if err != nil {
						continue
					}
					srv.wg.Add(1)
					go func(ch ssh.Channel, in <-chan *ssh.Request) {
						defer srv.wg.Done()
						defer ch.Close()
						for req := range in {
							switch req.Type {
							case "pty-req", "shell", "window-change", "env":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}(channel, creqs)
				}
			}(c)
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		srv.wg.Wait()
	})
	return srv
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not satisfied before timeout")
}

// ---------- Tests ----------

func TestHeadlessLifecycleBootUnlockLockAndProtectionChange(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	var stopMCPCalls atomic.Int32
	a := New(Capabilities{
		DataDir: dataDir,
	}, DesktopProfile())
	if err := a.AttachLifecycle(&LifecycleHooks{PrepareQuit: func(context.Context) error {
		stopMCPCalls.Add(1)
		return nil
	}}); err != nil {
		t.Fatal(err)
	}

	if a.Phase() != PhaseBooting || a.BusinessReady() {
		t.Fatalf("expected PhaseBooting before Boot, got %v (ready=%v)", a.Phase(), a.BusinessReady())
	}

	var lifecycleTopics atomic.Uint32
	unsub := a.SubscribeDirty(func(topic Topic) {
		lifecycleTopics.Or(uint32(topic))
	})
	defer unsub()

	if err := a.Boot(ctx); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if a.Phase() != PhaseReady || !a.BusinessReady() {
		t.Fatalf("expected PhaseReady after initial local Boot, got %v", a.Phase())
	}
	select {
	case <-a.ReadyChan():
	default:
		t.Fatal("expected ReadyChan to be closed upon entering PhaseReady")
	}
	if !Topic(lifecycleTopics.Load()).Has(TopicLifecycle) {
		t.Fatalf("expected TopicLifecycle dirty signal, got %s", Topic(lifecycleTopics.Load()))
	}

	// Create a host with a saved password secret and persist atomically.
	grp, err := a.Catalog().UpsertGroup(catalog.ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{
		Name: "app-host",
		Host: "10.0.0.10",
		Port: 22,
		User: "ops",
		Config: profile.Config{
			Auth: "password",
		},
	}
	catalog.InitializeEndpoint(&ep)
	vaultChanges, err := a.Catalog().PrepareSessionSecrets(&ep, "s3cr3t-pass", true, "", false)
	if err != nil {
		t.Fatalf("PrepareSessionSecrets: %v", err)
	}
	hostRec, err := a.Catalog().UpsertHost(catalog.HostRecord{ID: ep.ID, Endpoint: ep}, grp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveCatalogWithWorkspace(ctx, nil, vaultChanges); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}

	// Enable password protection via ChangeVaultProtection saga.
	const unlockPass = "unlock-pass-123"
	if err := a.ChangeVaultProtection(ctx, catalog.ProtectionChangeRequest{
		Kind:    catalog.ProtectionEnable,
		New:     unlockPass,
		Confirm: unlockPass,
	}); err != nil {
		t.Fatalf("ChangeVaultProtection(enable): %v", err)
	}
	if a.Phase() != PhaseReady || !a.BusinessReady() {
		t.Fatalf("expected PhaseReady after enabling protection, got %v", a.Phase())
	}
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("PrepareQuit: %v", err)
	}
	if stopMCPCalls.Load() != 1 {
		t.Fatalf("expected StopMCP called once on PrepareQuit, got %d", stopMCPCalls.Load())
	}

	// Re-open on the same DataDir: password-protected vault boots into PhaseLocked.
	stopMCPCalls.Store(0)
	b := New(Capabilities{
		DataDir: dataDir,
	}, DesktopProfile())
	if err := b.AttachLifecycle(&LifecycleHooks{Suspend: func(context.Context) error {
		stopMCPCalls.Add(1)
		return nil
	}}); err != nil {
		t.Fatal(err)
	}

	defer func() { _ = b.PrepareQuit(context.Background()) }()

	if err := b.Boot(ctx); err != nil {
		t.Fatalf("second Boot failed: %v", err)
	}
	if b.Phase() != PhaseLocked || b.BusinessReady() {
		t.Fatalf("expected PhaseLocked for password-protected vault, got %v", b.Phase())
	}
	select {
	case <-b.ReadyChan():
		t.Fatal("ReadyChan must stay open while locked")
	default:
	}

	// Secret access is denied while locked.
	if _, err := b.Catalog().ReadSecret(ctx, catalog.SessionCredentialKey(hostRec.ID)); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("expected vault.ErrLocked while locked, got %v", err)
	}

	// Wrong password keeps PhaseLocked.
	if err := b.UnlockVault(ctx, []byte("wrong-password")); !errors.Is(err, vault.ErrUnlock) {
		t.Fatalf("expected vault.ErrUnlock for wrong password, got %v", err)
	}
	if b.Phase() != PhaseLocked || b.BusinessReady() {
		t.Fatalf("expected PhaseLocked after failed unlock, got %v", b.Phase())
	}

	// Correct password unlocks -> PhaseReady -> BusinessReady()==true.
	if err := b.UnlockVault(ctx, []byte(unlockPass)); err != nil {
		t.Fatalf("UnlockVault failed: %v", err)
	}
	if b.Phase() != PhaseReady || !b.BusinessReady() {
		t.Fatalf("expected PhaseReady after UnlockVault, got %v", b.Phase())
	}
	select {
	case <-b.ReadyChan():
	default:
		t.Fatal("ReadyChan must close after UnlockVault")
	}

	// Secret adapter decrypts saved password cleanly once unlocked.
	sp := catalogSecretProvider{catalog: b.Catalog()}
	gotPass, err := sp.SessionPassword(ctx, hostRec.ID, hostRec.Endpoint.PasswordRevision)
	if err != nil || gotPass != "s3cr3t-pass" {
		t.Fatalf("SessionPassword = (%q, %v), want (s3cr3t-pass, nil)", gotPass, err)
	}
	if _, err := sp.SessionPassword(ctx, "missing-host", "rev"); !errors.Is(err, conn.ErrSecretNotFound) {
		t.Fatalf("expected conn.ErrSecretNotFound for missing secret, got %v", err)
	}

	// Wrong current password during ChangeVaultProtection keeps vault unlocked & returns to PhaseReady.
	if err := b.ChangeVaultProtection(ctx, catalog.ProtectionChangeRequest{
		Kind:    catalog.ProtectionDisable,
		Current: "bad-current",
	}); !errors.Is(err, vault.ErrUnlock) {
		t.Fatalf("expected vault.ErrUnlock for wrong current password, got %v", err)
	}
	if b.Phase() != PhaseReady || !b.BusinessReady() {
		t.Fatalf("expected PhaseReady when vault remains unlocked, got %v", b.Phase())
	}

	// LockVault -> PhaseLocked, BusinessReady()==false, StopMCP invoked.
	if err := b.LockVault(ctx); err != nil {
		t.Fatalf("LockVault failed: %v", err)
	}
	if b.Phase() != PhaseLocked || b.BusinessReady() {
		t.Fatalf("expected PhaseLocked after LockVault, got %v", b.Phase())
	}
	if stopMCPCalls.Load() != 1 {
		t.Fatalf("expected StopMCP invoked on LockVault, got %d", stopMCPCalls.Load())
	}
	if _, err := b.Catalog().ReadSecret(ctx, catalog.SessionCredentialKey(hostRec.ID)); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("expected vault.ErrLocked after LockVault, got %v", err)
	}
}

func TestChangeVaultProtectionLocksAndStopsMCPWhenVaultLocks(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	var stopMCPCalls atomic.Int32
	a := New(Capabilities{
		DataDir: dataDir,
	}, DesktopProfile())
	if err := a.AttachLifecycle(&LifecycleHooks{Suspend: func(context.Context) error {
		stopMCPCalls.Add(1)
		return nil
	}}); err != nil {
		t.Fatal(err)
	}

	defer func() { _ = a.PrepareQuit(context.Background()) }()

	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	// Trigger a commit failure inside ChangeProtection by passing an already-canceled
	// context right after submitting? Wait: vault.ChangeProtection checks ctx.Err()
	// before commit; to force vault into !Unlocked() (blocked) during commit,
	// close the underlying DB lock/trigger a SQLite error? Instead, lock the vault
	// concurrently inside a preceding PersistWriter job so ApplyProtectionChange
	// sees !vm.Unlocked() and returns ErrLocked while !vault.Unlocked().
	gate := make(chan struct{})
	started := make(chan struct{})
	a.PersistWriter().SubmitAsync(ctx, func(context.Context) error {
		close(started)
		<-gate
		a.Vault().Close() // Simulates vault losing its DEK / becoming locked before apply runs.
		return nil
	})
	<-started

	errCh := make(chan error, 1)
	go func() {
		errCh <- a.ChangeVaultProtection(ctx, catalog.ProtectionChangeRequest{
			Kind:    catalog.ProtectionEnable,
			New:     "new-pass-456",
			Confirm: "new-pass-456",
		})
	}()

	// Wait until ChangeVaultProtection has entered PhaseLocked and queued behind our barrier.
	waitForCondition(t, 2*time.Second, func() bool {
		return a.Phase() == PhaseLocked
	})
	close(gate)

	err := <-errCh
	if err == nil {
		t.Fatal("expected error when vault became locked before apply")
	}
	if a.Phase() != PhaseLocked || a.BusinessReady() {
		t.Fatalf("expected PhaseLocked after vault locked, got %v", a.Phase())
	}
	if stopMCPCalls.Load() != 1 {
		t.Fatalf("expected StopMCP invoked when vault became locked, got %d", stopMCPCalls.Load())
	}
}

func TestWorkspaceSelectionAfterDeletingMultipleTabs(t *testing.T) {
	for _, tc := range []struct {
		tabs         []string
		active, want int
	}{
		{[]string{"x", "x", "y", "z"}, 2, 0},
		{[]string{"y", "x", "x", "z"}, 2, 1},
		{[]string{"y", "x", "x"}, 2, 0},
		{[]string{"x", "x"}, 1, 0},
	} {
		ws := &workspace.Snapshot{Version: 2, ActiveSSH: tc.active, ActiveFile: tc.active}
		for i, id := range tc.tabs {
			session := workspace.Session{ProfileID: id}
			ws.Tabs = append(ws.Tabs, workspace.SavedTab{Root: &workspace.Layout[workspace.Session]{Session: &session}})
			ws.FileTabs = append(ws.FileTabs, workspace.FileTab{ID: strconv.Itoa(i), Session: session})
		}
		got := filterWorkspaceExcludingProfile(ws, "x")
		if got.ActiveSSH != tc.want || got.ActiveFile != tc.want {
			t.Errorf("deleting x from %v at %d selected SSH %d, files %d, want %d", tc.tabs, tc.active, got.ActiveSSH, got.ActiveFile, tc.want)
		}
	}
}

func TestDeleteSiteSagaDrainsTransferDeletesSecretWorkspaceAndEvictsConn(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	remoteDir := t.TempDir()
	localDir := t.TempDir()

	// Create source file on fake remote filesystem for active download transfer.
	remoteFile := filepath.Join(remoteDir, "payload.bin")
	if err := os.WriteFile(remoteFile, bytes.Repeat([]byte("A"), 4096), 0600); err != nil {
		t.Fatal(err)
	}

	transferClient := newBlockingFileClient(remoteDir, true)
	liveConnClient := newBlockingFileClient(remoteDir, false)

	var currentWS workspace.Snapshot
	var wsMu sync.Mutex

	a := New(Capabilities{
		DataDir: dataDir,
		WorkspaceSnapshot: func() workspace.Snapshot {
			wsMu.Lock()
			defer wsMu.Unlock()
			return currentWS
		},
		ConnOptions: &conn.Options{
			DialFTP: func(context.Context, fileclient.FTPConfig) (fileclient.Client, error) {
				return liveConnClient, nil
			},
		},
		TransferOptions: &transfer.Options{
			OpenClient: func(context.Context, transfer.SessionSpec) (fileclient.Client, error) {
				return transferClient, nil
			},
		},
	}, DesktopProfile())
	defer func() { _ = a.PrepareQuit(context.Background()) }()

	if err := a.Boot(ctx); err != nil {
		t.Fatalf("Boot: %v", err)
	}

	grp, err := a.Catalog().UpsertGroup(catalog.ScopeFiles, "", "Files")
	if err != nil {
		t.Fatal(err)
	}

	targetEP := profile.Endpoint{
		Name:     "ftp-target",
		Protocol: "ftp",
		Host:     "127.0.0.1",
		Port:     2121,
		User:     "ftpuser",
		Config:   profile.Config{Auth: "password"},
	}
	catalog.InitializeEndpoint(&targetEP)
	vaultChanges, err := a.Catalog().PrepareSessionSecrets(&targetEP, "ftp-secret", true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	targetHost, err := a.Catalog().UpsertHost(catalog.HostRecord{ID: targetEP.ID, Endpoint: targetEP}, grp.ID)
	if err != nil {
		t.Fatal(err)
	}

	keepEP := profile.Endpoint{
		Name:     "ftp-keep",
		Protocol: "ftp",
		Host:     "127.0.0.2",
		Port:     2121,
		User:     "keepuser",
		Config:   profile.Config{Auth: "anonymous"},
	}
	catalog.InitializeEndpoint(&keepEP)
	keepHost, err := a.Catalog().UpsertHost(catalog.HostRecord{ID: keepEP.ID, Endpoint: keepEP}, grp.ID)
	if err != nil {
		t.Fatal(err)
	}

	wsMu.Lock()
	currentWS = workspace.Snapshot{
		Version: 2,
		Section: workspace.Files,
		FileTabs: []workspace.FileTab{
			{
				ID:         "tab-delete",
				Session:    workspace.Session{ProfileID: targetHost.ID, Endpoint: targetHost.Endpoint},
				LocalPath:  localDir,
				RemotePath: "/",
			},
			{
				ID:         "tab-keep",
				Session:    workspace.Session{ProfileID: keepHost.ID, Endpoint: keepHost.Endpoint},
				LocalPath:  localDir,
				RemotePath: "/",
			},
		},
		ActiveFile: 0,
	}
	wsMu.Unlock()

	if err := a.SaveCatalogWithWorkspace(ctx, nil, vaultChanges); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}

	// Open a live FTP connection for targetHost via conn.Service (uses catalogSecretProvider!).
	liveClient, err := a.Conn().OpenFiles(ctx, conn.ScopeTerminal, conn.EndpointSpec{
		ProfileID: targetHost.ID,
		Endpoint:  targetHost.Endpoint,
	})
	if err != nil {
		t.Fatalf("OpenFiles: %v", err)
	}
	if a.Conn().RefCount(conn.RefFilter{ProfileID: targetHost.ID}) != 1 {
		t.Fatalf("expected RefCount=1 before DeleteSite, got %d", a.Conn().RefCount(conn.RefFilter{ProfileID: targetHost.ID}))
	}

	// Enqueue an active blocking transfer for targetHost.
	_, err = a.Transfer().Enqueue(transfer.EnqueueRequest{
		Context: ctx,
		Owner:   transfer.OwnerDesktop,
		Session: transfer.SessionSpec{
			ProfileID: targetHost.ID,
			ViewID:    "tab-delete",
			Endpoint:  targetHost.Endpoint,
			LocalDir:  localDir,
			RemoteDir: "/",
		},
		SourceRemote:   true,
		SourcePath:     "/payload.bin",
		TargetPath:     localDir,
		Entry:          fileclient.Entry{Name: "payload.bin", Size: 4096},
		ConflictPolicy: "overwrite",
		WaitDurable:    true,
	})
	if err != nil {
		t.Fatalf("Enqueue transfer: %v", err)
	}

	// Wait until the transfer worker is actively executing OpenRead.
	select {
	case <-transferClient.readStart:
	case <-time.After(3 * time.Second):
		t.Fatal("transfer worker did not start reading in time")
	}

	// Run DeleteSite saga!
	if err := a.DeleteSite(ctx, targetHost.ID); err != nil {
		t.Fatalf("DeleteSite failed: %v", err)
	}

	// 1. Transfer drained cleanly.
	if a.Transfer().HasActiveForProfile(targetHost.ID) {
		t.Fatal("expected no active transfers remaining for deleted host")
	}
	if len(a.Transfer().Snapshot().Tasks) != 0 {
		t.Fatalf("expected 0 transfer tasks after DeleteSite, got %d", len(a.Transfer().Snapshot().Tasks))
	}

	// 2. Host deleted from catalog in memory AND SQLite.
	if a.Catalog().HasHost(targetHost.ID) {
		t.Fatal("deleted host still present in catalog")
	}
	storedCat, err := a.Store().ReadCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(storedCat.Profiles) != 1 || storedCat.Profiles[0].ID != keepHost.ID {
		t.Fatalf("unexpected persisted profiles after DeleteSite: %+v", storedCat.Profiles)
	}

	// 3. Vault secret deleted atomically.
	if _, err := a.Catalog().ReadSecret(ctx, catalog.SessionCredentialKey(targetHost.ID)); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("expected vault.ErrNotFound for deleted host secret, got %v", err)
	}

	// 4. Persisted workspace excluded deleted host's tab while preserving keepHost.
	if storedCat.Workspace == nil {
		t.Fatal("expected persisted workspace in store.Catalog")
	}
	decodedWS, err := DecodeWorkspace(*storedCat.Workspace)
	if err != nil {
		t.Fatalf("DecodeWorkspace: %v", err)
	}
	if len(decodedWS.FileTabs) != 1 || decodedWS.FileTabs[0].ID != "tab-keep" {
		t.Fatalf("expected only tab-keep in persisted workspace, got %+v", decodedWS.FileTabs)
	}

	// 5. Matching connection evicted across scopes and underlying client closed.
	if refs := a.Conn().RefCount(conn.RefFilter{ProfileID: targetHost.ID}); refs != 0 {
		t.Fatalf("expected RefCount=0 after DeleteSite, got %d", refs)
	}
	select {
	case <-liveClient.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expected live connection client to be closed by DeleteSite")
	}
}

func TestDeleteSiteBlocksOnGatewayRefAcrossBothScopes(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	sshSrv := startLoopbackSSHServer(t, "jumpuser", "jumppass")

	a := New(Capabilities{DataDir: dataDir}, DesktopProfile())
	defer func() { _ = a.PrepareQuit(context.Background()) }()

	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	// Pre-trust the loopback SSH server key in SQLite through appHostKeyStore -> store.TrustHostKey.
	addr := net.JoinHostPort(sshSrv.host, strconv.Itoa(sshSrv.port))
	if err := a.Store().TrustHostKey(ctx, addr, nil, sshSrv.pubKey); err != nil {
		t.Fatal(err)
	}

	grp, err := a.Catalog().UpsertGroup(catalog.ScopeSSH, "", "Infra")
	if err != nil {
		t.Fatal(err)
	}
	jumpEP := profile.Endpoint{
		Name:   "bastion",
		Host:   sshSrv.host,
		Port:   sshSrv.port,
		User:   "jumpuser",
		Config: profile.Config{Auth: "password"},
	}
	catalog.InitializeEndpoint(&jumpEP)
	vaultChanges, err := a.Catalog().PrepareSessionSecrets(&jumpEP, "jumppass", true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	jumpHost, err := a.Catalog().UpsertHost(catalog.HostRecord{ID: jumpEP.ID, Endpoint: jumpEP}, grp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SaveCatalogWithWorkspace(ctx, nil, vaultChanges); err != nil {
		t.Fatal(err)
	}

	// Acquire a runtime gateway dialer lease in ScopeMCP using jumpHost as an SSH jump hop
	// (without even keeping a static gateway record in catalog) — DeleteSite must check
	// conn.RefCount across BOTH ScopeTerminal and ScopeMCP and reject deletion.
	hopEP := catalog.CloneEndpoint(jumpHost.Endpoint)
	hopEP.Gateway = catalog.DirectGateway
	route := []profile.GatewayHop{{
		ID:   "gw-ephemeral",
		Name: "Bastion GW",
		Kind: "ssh",
		SSH:  &hopEP,
	}}
	_, releaseMCP, err := a.Conn().AcquireGatewayDialer(ctx, conn.ScopeMCP, route, "mcp:test")
	if err != nil {
		t.Fatalf("AcquireGatewayDialer(ScopeMCP): %v", err)
	}

	if err := a.DeleteSite(ctx, jumpHost.ID); !errcode.IsCode(err, "messageThisHostIsUsedByAGatewayConnectionCloseRelatedSessionsAndTransfers") {
		releaseMCP()
		t.Fatalf("expected gateway-in-use error for ScopeMCP ref, got %v", err)
	}
	releaseMCP()

	// Verify ScopeTerminal gateway lease also blocks DeleteSite.
	_, releaseTerm, err := a.Conn().AcquireGatewayDialer(ctx, conn.ScopeTerminal, route, "")
	if err != nil {
		t.Fatalf("AcquireGatewayDialer(ScopeTerminal): %v", err)
	}
	if err := a.DeleteSite(ctx, jumpHost.ID); !errcode.IsCode(err, "messageThisHostIsUsedByAGatewayConnectionCloseRelatedSessionsAndTransfers") {
		releaseTerm()
		t.Fatalf("expected gateway-in-use error for ScopeTerminal ref, got %v", err)
	}
	releaseTerm()

	// Once both scopes release the gateway lease, DeleteSite succeeds.
	if err := a.DeleteSite(ctx, jumpHost.ID); err != nil {
		t.Fatalf("expected DeleteSite to succeed after releasing gateway leases, got %v", err)
	}
}

func TestMobileHooksTrimMemoryProfileBudgetsAndDirtyBusRace(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	// Use PhoneProfile to verify RuntimeProfile budgets wire into monitor and transfer!
	prof := PhoneProfile()
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	sampler := &fakeSampler{}

	a := New(Capabilities{
		DataDir: dataDir,
		MonitorOptions: &monitor.Options{
			PollInterval: time.Hour, // Disable background auto-poll noise; drive via RefreshNow.
			NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler {
				return sampler
			},
			Now: func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				now = now.Add(time.Second)
				return now
			},
		},
	}, prof)
	defer func() { _ = a.PrepareQuit(context.Background()) }()

	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify dirty bus receives signals from every topic and supports concurrent ops under -race.
	var seenMask atomic.Uint32
	var subOnce sync.Once
	var unsubSelf func()
	unsubSelf = a.SubscribeDirty(func(topic Topic) {
		seenMask.Or(uint32(topic))
		// Verify calling unsubscribe inside a callback never deadlocks (invoked outside locks).
		if topic.Has(TopicMCP) {
			subOnce.Do(func() { unsubSelf() })
		}
	})
	unsubAll := a.SubscribeDirty(func(topic Topic) {
		seenMask.Or(uint32(topic))
	})
	defer unsubAll()

	// Trigger Catalog, Monitor, MCP, Transfer, Lifecycle topics concurrently under -race.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tmpUnsub := a.SubscribeDirty(func(Topic) {
				_ = a.Phase()
				_ = a.Backgrounded()
			})
			defer tmpUnsub()
			a.NotifyDirty(TopicMCP)
			if idx%2 == 0 {
				a.NotifyDirty(TopicConn)
			}
		}(i)
	}

	// Attach a monitor target and push 40 samples (> PhoneProfile MaxMonitorHistoryPoints=30)
	// to prove BOTH MaxMonitorHistoryPoints capping AND TrimMemory low-memory trimming.
	a.Monitor().Attach("host-1", nil, hostinfo.Linux)
	for range 40 {
		if err := a.Monitor().RefreshNow(ctx, "host-1"); err != nil {
			t.Fatalf("RefreshNow: %v", err)
		}
	}
	snap, ok := a.Monitor().Snapshot("host-1")
	if !ok {
		t.Fatal("expected monitor snapshot for host-1")
	}
	if len(snap.History.CPU) != prof.MaxMonitorHistoryPoints {
		t.Fatalf("expected %d CPU points capped by PhoneProfile before TrimMemory, got %d", prof.MaxMonitorHistoryPoints, len(snap.History.CPU))
	}

	// Register trim hook and fire TrimMemory.
	var gotPressure atomic.Int32
	gotPressure.Store(-1)
	unregTrim := a.RegisterTrimHook(func(level MemoryPressure) {
		gotPressure.Store(int32(level))
	})
	a.TrimMemory(MemoryPressureCritical)
	if MemoryPressure(gotPressure.Load()) != MemoryPressureCritical {
		t.Fatalf("expected MemoryPressureCritical in trim hook, got %d", gotPressure.Load())
	}
	unregTrim()
	gotPressure.Store(-1)
	a.TrimMemory(MemoryPressureModerate)
	if gotPressure.Load() != -1 {
		t.Fatal("unregistered trim hook should not be called")
	}

	trimmedSnap, _ := a.Monitor().Snapshot("host-1")
	if len(trimmedSnap.History.CPU) != prof.LowMemoryMonitorHistoryPoints {
		t.Fatalf("expected %d CPU points after TrimMemory, got %d", prof.LowMemoryMonitorHistoryPoints, len(trimmedSnap.History.CPU))
	}

	// Update a preference so EnterBackground checkpoints it to SQLite.
	prefs := a.Catalog().Snapshot().Preferences
	prefs.ConfirmCloseActive = false
	if err := a.Catalog().UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}

	if err := a.EnterBackground(ctx); err != nil {
		t.Fatalf("EnterBackground: %v", err)
	}
	if !a.Backgrounded() {
		t.Fatal("expected Backgrounded() == true")
	}
	if !a.Conn().Snapshot().Backgrounded {
		t.Fatal("expected conn.Service Backgrounded == true")
	}
	if !a.Transfer().Snapshot().Background {
		t.Fatal("expected transfer.Service Background == true")
	}

	// Verify EnterBackground flushed preferences checkpoint into SQLite.
	var rawPrefs []byte
	found, err := a.Store().ReadSetting(ctx, "preferences", &rawPrefs)
	if err != nil || !found || !bytes.Contains(rawPrefs, []byte(`"confirmCloseActive":false`)) {
		t.Fatalf("expected checkpointed preferences in SQLite, found=%v err=%v raw=%s", found, err, rawPrefs)
	}

	if err := a.EnterForeground(ctx); err != nil {
		t.Fatalf("EnterForeground: %v", err)
	}
	if a.Backgrounded() || a.Conn().Snapshot().Backgrounded || a.Transfer().Snapshot().Background {
		t.Fatal("expected foreground state restored across app, conn, and transfer")
	}

	wg.Wait()

	mask := Topic(seenMask.Load())
	for _, want := range []Topic{TopicCatalog, TopicConn, TopicTransfer, TopicMonitor, TopicMCP, TopicLifecycle} {
		if !mask.Has(want) {
			t.Errorf("dirty bus never received topic %s (seen=%s)", want, mask)
		}
	}
}

func TestPersistWriterSaveValidateDatabaseAndPrepareQuitZeroLeaks(t *testing.T) {
	ctx := t.Context()

	// 1. Verify PersistWriter strict FIFO ordering, Flush barrier, and Close rejection.
	w := NewPersistWriter()
	var order []int
	var orderMu sync.Mutex
	for i := range 20 {
		idx := i
		w.SubmitAsync(ctx, func(context.Context) error {
			orderMu.Lock()
			order = append(order, idx)
			orderMu.Unlock()
			return nil
		})
	}
	if err := w.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	orderMu.Lock()
	if len(order) != 20 {
		t.Fatalf("expected 20 executed jobs after Flush, got %d", len(order))
	}
	for i, v := range order {
		if v != i {
			t.Fatalf("FIFO violated at index %d: got %d", i, v)
		}
	}
	orderMu.Unlock()
	w.Close()
	if err := w.Submit(ctx, func(context.Context) error { return nil }); !errors.Is(err, ErrPersistWriterClosed) {
		t.Fatalf("expected ErrPersistWriterClosed after Close, got %v", err)
	}

	// Capture goroutine baseline before creating & tearing down a full App.
	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	dataDir := t.TempDir()
	const sourceTheme = "App Validate Source Theme"
	const receiverOnlyTheme = "App Receiver Only Theme"
	termtheme.Register(&termtheme.Scheme{Name: receiverOnlyTheme})
	t.Cleanup(func() { _ = termtheme.Unregister(receiverOnlyTheme) })

	a := New(Capabilities{DataDir: dataDir}, TabletProfile())
	if err := a.Boot(ctx); err != nil {
		t.Fatalf("Boot: %v", err)
	}

	// Exercise SaveTheme, SaveSetting, SaveCatalogWithWorkspace, SaveTransfersWithMCP, DeleteTheme.
	if err := a.SaveTheme(ctx, store.Theme{
		Name:     sourceTheme,
		Filename: sourceTheme + ".conf",
		Source:   []byte("background = #102030\nforeground = #f0f0f0\n"),
	}); err != nil {
		t.Fatalf("SaveTheme: %v", err)
	}
	if err := a.SaveSetting(ctx, "preferences", []byte(`{"termMode":"fixed:App Validate Source Theme","termFollowDark":"App Validate Source Theme"}`)); err != nil {
		t.Fatalf("SaveSetting(preferences): %v", err)
	}

	grp, err := a.Catalog().UpsertGroup(catalog.ScopeSSH, "", "Servers")
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{
		Name:   "srv-1",
		Host:   "192.0.2.10",
		Port:   22,
		User:   "admin",
		Config: profile.Config{Auth: "password"},
	}
	catalog.InitializeEndpoint(&ep)
	hostRec, err := a.Catalog().UpsertHost(catalog.HostRecord{ID: ep.ID, Endpoint: ep}, grp.ID)
	if err != nil {
		t.Fatal(err)
	}
	ws := &workspace.Snapshot{
		Version: 2,
		Section: workspace.SSH,
		Tabs: []workspace.SavedTab{{
			Root: &workspace.Layout[workspace.Session]{
				Session: &workspace.Session{ProfileID: hostRec.ID, Endpoint: hostRec.Endpoint},
			},
			Focused: 0,
		}},
		ActiveSSH: 0,
	}
	if err := a.SaveCatalogWithWorkspace(ctx, ws, nil); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}
	if saved := a.SavedWorkspace(); saved == nil || len(saved.Tabs) != 1 {
		t.Fatalf("expected SavedWorkspace to hold 1 tab, got %+v", saved)
	}

	// Persist an empty valid transfer queue via SaveTransfersWithMCP.
	if err := a.SaveTransfersWithMCP(ctx, transfer.PersistPayload{
		Revision: 1,
		Snapshot: &transfer.SavedSnapshot{Version: 4},
	}); err != nil {
		t.Fatalf("SaveTransfersWithMCP: %v", err)
	}

	// ValidateDatabase passes on valid DB and does NOT mutate global termtheme registry.
	mcpValidated := false
	if err := ValidateDatabase(ctx, a.Store(), catalog.Options{}, func(context.Context, *store.Store) error {
		mcpValidated = true
		return nil
	}); err != nil {
		t.Fatalf("ValidateDatabase(valid): %v", err)
	}
	if !mcpValidated {
		t.Fatal("expected optional MCP validator to run")
	}
	if _, registered := termtheme.Lookup(sourceTheme); registered {
		t.Fatal("ValidateDatabase polluted global termtheme registry")
	}

	// Optional MCP validator error propagates cleanly.
	sentinelMCP := errors.New("mcp validation failed")
	if err := ValidateDatabase(ctx, a.Store(), catalog.Options{}, func(context.Context, *store.Store) error {
		return sentinelMCP
	}); !errors.Is(err, sentinelMCP) {
		t.Fatalf("expected sentinelMCP error, got %v", err)
	}

	// Receiver-only theme in preferences fails ValidateDatabase.
	if err := a.SaveSetting(ctx, "preferences", []byte(`{"termMode":"fixed:App Receiver Only Theme"}`)); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDatabase(ctx, a.Store(), catalog.Options{}); err == nil {
		t.Fatal("expected ValidateDatabase to reject receiver-only theme")
	}

	// DeleteTheme works and removes theme cleanly.
	if err := a.SaveSetting(ctx, "preferences", []byte(`{"version":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteTheme(ctx, sourceTheme); err != nil {
		t.Fatalf("DeleteTheme: %v", err)
	}
	if err := ValidateDatabase(ctx, a.Store(), catalog.Options{}); err != nil {
		t.Fatalf("ValidateDatabase after DeleteTheme: %v", err)
	}

	// PrepareQuit cleanly drains everything and is idempotent.
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("PrepareQuit: %v", err)
	}
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("second PrepareQuit: %v", err)
	}
	if a.Phase() != PhaseQuitting || a.Store() != nil || a.Vault() != nil {
		t.Fatalf("expected torn-down state after PrepareQuit: phase=%v store=%v vault=%v", a.Phase(), a.Store(), a.Vault())
	}

	// Verify database lock was released by immediately reopening SQLite.
	reopened, err := store.Open(ctx, filepath.Join(dataDir, DatabaseFilename))
	if err != nil {
		t.Fatalf("expected DB lock released after PrepareQuit, got %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify zero goroutine leaks after PrepareQuit.
	waitForCondition(t, 2*time.Second, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseGoroutines
	})
}

func TestRuntimeProfileTransferConcurrencyAndSecretAdapters(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	remoteDir := t.TempDir()
	localDir := t.TempDir()

	for _, name := range []string{"a.bin", "b.bin"} {
		if err := os.WriteFile(filepath.Join(remoteDir, name), []byte("payload"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	client1 := newBlockingFileClient(remoteDir, true)
	client2 := newBlockingFileClient(remoteDir, false)
	var openCalls atomic.Int32

	a := New(Capabilities{
		DataDir: dataDir,
		ConnOptions: &conn.Options{
			DialFTP: func(context.Context, fileclient.FTPConfig) (fileclient.Client, error) {
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				if openCalls.Add(1) == 1 {
					return client1, nil
				}
				return client2, nil
			},
		},
	}, PhoneProfile()) // PhoneProfile => MaxTransferConcurrency == 1
	defer func() { _ = a.PrepareQuit(context.Background()) }()

	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify catalogSecretProvider with generated SSH key + passphrase and SOCKS5 gateway.
	keyRes, err := a.Catalog().GenerateKey(ctx, catalog.GenerateKeyRequest{
		Name:               "deploy-key",
		Passphrase:         "key-pass-99",
		RememberPassphrase: true,
	})
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if err := a.SaveCatalogWithWorkspace(ctx, nil, keyRes.VaultChanges); err != nil {
		t.Fatal(err)
	}

	socksGW, socksItems, socksDel, err := catalog.PrepareSOCKSGateway(catalog.SOCKSSaveInput{
		Name:            "corp-socks",
		Address:         "127.0.0.1",
		Port:            1080,
		Username:        "proxyuser",
		Password:        "proxypass",
		PasswordChanged: true,
	})
	if err != nil {
		t.Fatalf("PrepareSOCKSGateway: %v", err)
	}
	socksChanges, err := a.Catalog().PrepareCatalogVaultChanges(socksItems, socksDel)
	if err != nil {
		t.Fatalf("PrepareCatalogVaultChanges: %v", err)
	}
	if _, err := a.Catalog().UpsertGateway(socksGW); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveCatalogWithWorkspace(ctx, nil, socksChanges); err != nil {
		t.Fatal(err)
	}

	sp := catalogSecretProvider{catalog: a.Catalog()}
	meta, err := sp.SSHKeyMeta(ctx, keyRes.Key.ID)
	if err != nil || meta.ID != keyRes.Key.ID || meta.SecretID != keyRes.Key.SecretID {
		t.Fatalf("SSHKeyMeta = (%+v, %v)", meta, err)
	}
	privBytes, err := sp.SSHPrivateKey(ctx, meta.SecretID)
	if err != nil || len(privBytes) == 0 {
		t.Fatalf("SSHPrivateKey = (%d bytes, %v)", len(privBytes), err)
	}
	clear(privBytes)
	passphrase, err := sp.SSHKeyPassphrase(ctx, keyRes.Key.ID)
	if err != nil || passphrase != "key-pass-99" {
		t.Fatalf("SSHKeyPassphrase = (%q, %v)", passphrase, err)
	}
	gwPass, err := sp.GatewayPassword(ctx, socksGW.ID, socksGW.SOCKS.PasswordRevision)
	if err != nil || gwPass != "proxypass" {
		t.Fatalf("GatewayPassword = (%q, %v)", gwPass, err)
	}

	// Enqueue 2 transfers against the default connClientOpener (wired to conn.Service -> DialFTP)
	// and verify PhoneProfile's MaxTransferConcurrency == 1 enforces at most 1 active client!
	ep := profile.Endpoint{
		Name:     "ftp-phone",
		Protocol: "ftp",
		Host:     "127.0.0.1",
		Port:     2121,
		User:     "anonymous",
		Config:   profile.Config{Auth: "anonymous", Gateway: catalog.DirectGateway},
	}
	catalog.InitializeEndpoint(&ep)
	spec := transfer.SessionSpec{
		ProfileID: ep.ID,
		Endpoint:  ep,
		LocalDir:  localDir,
		RemoteDir: "/",
		Temporary: true,
	}
	for _, name := range []string{"a.bin", "b.bin"} {
		if _, err := a.Transfer().Enqueue(transfer.EnqueueRequest{
			Context:        ctx,
			Owner:          transfer.OwnerDesktop,
			Session:        spec,
			SourceRemote:   true,
			SourcePath:     path.Join("/", name),
			TargetPath:     localDir,
			Entry:          fileclient.Entry{Name: name, Size: 7},
			ConflictPolicy: "overwrite",
			WaitDurable:    true,
		}); err != nil {
			t.Fatalf("Enqueue(%s): %v", name, err)
		}
	}

	select {
	case <-client1.readStart:
	case <-time.After(3 * time.Second):
		t.Fatal("first transfer did not start via connClientOpener")
	}
	time.Sleep(50 * time.Millisecond)
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("expected PhoneProfile MaxTransferConcurrency=1 (got max %d concurrent opens)", got)
	}
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("PrepareQuit: %v", err)
	}
}

func TestLockedBootHydratesSettingsAndSaveWorkspaceAsync(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	// Seed a password-protected vault plus custom preferences and a saved workspace.
	a1 := New(Capabilities{DataDir: dataDir}, DesktopProfile())
	if err := a1.Boot(ctx); err != nil {
		t.Fatalf("Boot(1): %v", err)
	}
	prefs := a1.Catalog().Snapshot().Preferences
	prefs.AppTheme = "dark"
	prefs.Locale = "en"
	if err := a1.Catalog().UpdatePreferences(prefs); err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}
	encodedPrefs, err := a1.Catalog().EncodePreferences()
	if err != nil {
		t.Fatalf("EncodePreferences: %v", err)
	}
	if err := <-a1.SaveSettingAsync(ctx, "preferences", encodedPrefs); err != nil {
		t.Fatalf("SaveSettingAsync: %v", err)
	}
	ws := &workspace.Snapshot{
		Version:  2,
		Section:  workspace.Files,
		Tabs:     []workspace.SavedTab{},
		FileTabs: []workspace.FileTab{},
	}
	if err := <-a1.SaveWorkspaceAsync(ctx, ws); err != nil {
		t.Fatalf("SaveWorkspaceAsync: %v", err)
	}
	if err := a1.ChangeVaultProtection(ctx, catalog.ProtectionChangeRequest{
		Kind:    catalog.ProtectionEnable,
		New:     "boot-secret",
		Confirm: "boot-secret",
	}); err != nil {
		t.Fatalf("ChangeVaultProtection(enable): %v", err)
	}
	if err := a1.PrepareQuit(ctx); err != nil {
		t.Fatalf("PrepareQuit(1): %v", err)
	}

	// Re-booting while password-locked must hydrate non-secret preferences immediately.
	a2 := New(Capabilities{DataDir: dataDir, SupportedLocales: []string{"zh-Hans", "en"}}, DesktopProfile())
	defer func() { _ = a2.PrepareQuit(context.Background()) }()
	if err := a2.Boot(ctx); err != nil {
		t.Fatalf("Boot(2): %v", err)
	}
	if a2.Phase() != PhaseLocked {
		t.Fatalf("Phase() = %s, want locked", a2.Phase())
	}
	gotPrefs := a2.Catalog().Snapshot().Preferences
	if gotPrefs.AppTheme != "dark" || gotPrefs.Locale != "en" {
		t.Fatalf("locked Boot did not hydrate settings: theme=%q locale=%q", gotPrefs.AppTheme, gotPrefs.Locale)
	}

	// Unlocking loads the previously persisted workspace cleanly with no WorkspaceLoadErr.
	if err := a2.UnlockVault(ctx, []byte("boot-secret")); err != nil {
		t.Fatalf("UnlockVault: %v", err)
	}
	if a2.WorkspaceLoadErr() != nil {
		t.Fatalf("WorkspaceLoadErr = %v, want nil", a2.WorkspaceLoadErr())
	}
	saved := a2.SavedWorkspace()
	if saved == nil || saved.Section != workspace.Files {
		t.Fatalf("SavedWorkspace = %+v, want section Files", saved)
	}
}

func TestPersistWriterCancelsQueuedAndWaitsInFlight(t *testing.T) {
	w := NewPersistWriter()
	defer w.Close()

	// Block the worker with job 1.
	j1Started := make(chan struct{})
	j1Release := make(chan struct{})
	j1Done := w.SubmitAsync(context.Background(), func(context.Context) error {
		close(j1Started)
		<-j1Release
		return nil
	})
	<-j1Started

	// Job 2 is queued behind job 1; cancelling its ctx must return immediately
	// without executing job 2.
	j2Ctx, j2Cancel := context.WithCancel(context.Background())
	var j2Ran atomic.Bool
	j2ErrCh := make(chan error, 1)
	go func() {
		j2ErrCh <- w.Submit(j2Ctx, func(context.Context) error {
			j2Ran.Store(true)
			return nil
		})
	}()
	// Give job 2 a brief moment to enqueue, then cancel.
	time.Sleep(15 * time.Millisecond)
	j2Cancel()
	select {
	case err := <-j2ErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued canceled job err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued canceled Submit did not return promptly while worker was busy")
	}

	// Release job 1 and verify job 2 never ran.
	close(j1Release)
	if err := <-j1Done; err != nil {
		t.Fatalf("job 1 err = %v", err)
	}
	if j2Ran.Load() {
		t.Fatal("canceled queued job unexpectedly ran")
	}

	// Job 3 starts executing; cancelling its ctx mid-flight must NOT cause
	// Submit to return before job 3 completes its own commit outcome.
	j3Ctx, j3Cancel := context.WithCancel(context.Background())
	j3Started := make(chan struct{})
	j3AllowFinish := make(chan struct{})
	var j3Finished atomic.Bool
	j3ErrCh := make(chan error, 1)
	go func() {
		j3ErrCh <- w.Submit(j3Ctx, func(context.Context) error {
			close(j3Started)
			<-j3AllowFinish
			j3Finished.Store(true)
			return nil
		})
	}()
	<-j3Started
	j3Cancel()
	select {
	case err := <-j3ErrCh:
		t.Fatalf("in-flight Submit returned early (%v) before work finished", err)
	case <-time.After(40 * time.Millisecond):
	}
	close(j3AllowFinish)
	if err := <-j3ErrCh; err != nil {
		t.Fatalf("in-flight committed job err = %v, want nil", err)
	}
	if !j3Finished.Load() {
		t.Fatal("Submit returned before job 3 finished")
	}
}

func TestChangeVaultProtectionCancelNoRaceOrPrematureReady(t *testing.T) {
	ctx := t.Context()
	a := New(Capabilities{DataDir: t.TempDir()}, DesktopProfile())
	defer func() { _ = a.PrepareQuit(context.Background()) }()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}

	// Hold the PersistWriter so ChangeVaultProtection queues behind it, then
	// cancel before apply runs to verify CancelProtectionChange runs race-free.
	started := make(chan struct{})
	release := make(chan struct{})
	a.PersistWriter().SubmitAsync(ctx, func(context.Context) error {
		close(started)
		<-release
		return nil
	})
	<-started

	changeCtx, cancel := context.WithCancel(ctx)
	errCh := make(chan error, 1)
	go func() {
		errCh <- a.ChangeVaultProtection(changeCtx, catalog.ProtectionChangeRequest{
			Kind:    catalog.ProtectionEnable,
			New:     "secret-pass",
			Confirm: "secret-pass",
		})
	}()
	waitForCondition(t, 2*time.Second, func() bool {
		return a.Catalog().VaultStatus().Changing
	})
	cancel()
	err := <-errCh
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ChangeVaultProtection(canceled) = %v, want context.Canceled", err)
	}
	if a.Catalog().VaultStatus().Changing {
		t.Fatal("VaultStatus.Changing remained true after canceled ChangeVaultProtection")
	}
	if a.Phase() != PhaseReady {
		t.Fatalf("Phase() = %s, want PhaseReady after queued cancel", a.Phase())
	}
}

func TestForegroundWinsWhileBackgroundSaveIsPending(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	a := New(Capabilities{DataDir: t.TempDir()}, PhoneProfile())
	defer a.Close()
	defer cancel()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	a.PersistWriter().SubmitAsync(ctx, func(c context.Context) error {
		select {
		case <-release:
			return nil
		case <-c.Done():
			return c.Err()
		}
	})
	done := make(chan error, 1)
	go func() { done <- a.EnterBackground(ctx) }()
	waitForCondition(t, time.Second, func() bool { return a.Transfer().Snapshot().Background })
	if err := a.EnterForeground(ctx); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a.Backgrounded() || a.Conn().Snapshot().Backgrounded || a.Transfer().Snapshot().Background {
		t.Fatal("an older background save suspended foreground services")
	}
}

func TestEnterBackgroundReservesSaveBudgetFromDeadline(t *testing.T) {
	// Tight deadline (< 2s): splits 50/50 so desktop save retains half the budget.
	shortCtx, shortCancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer shortCancel()
	shortDeadline, _ := shortCtx.Deadline()
	trCtx, trCancel := backgroundTransferContext(shortCtx, true)
	defer trCancel()
	trDeadline, ok := trCtx.Deadline()
	if !ok {
		t.Fatal("expected bounded transfer deadline")
	}
	if reserved := shortDeadline.Sub(trDeadline); reserved < 150*time.Millisecond || reserved > 250*time.Millisecond {
		t.Fatalf("short deadline reserve = %v, want ~200ms", reserved)
	}

	// Generous deadline (> 2s): caps reserve at 1s so transfer pause gets the rest.
	longCtx, longCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer longCancel()
	longDeadline, _ := longCtx.Deadline()
	longTrCtx, longTrCancel := backgroundTransferContext(longCtx, true)
	defer longTrCancel()
	longTrDeadline, ok := longTrCtx.Deadline()
	if !ok {
		t.Fatal("expected bounded transfer deadline for long context")
	}
	if reserved := longDeadline.Sub(longTrDeadline); reserved != time.Second {
		t.Fatalf("long deadline reserve = %v, want 1s", reserved)
	}

	// End-to-end: EnterBackground queues desktop workspace + preferences BEFORE
	// pausing an active transfer, so even when the transfer pauses and persists
	// into the shared PersistWriter, desktop state commits first and reads back
	// intact from SQLite.
	workerRunning := make(chan struct{})
	desktopSavedBeforeTransferPause := atomic.Bool{}
	transferPausePersistRan := atomic.Bool{}
	var a *App
	a = New(Capabilities{
		DataDir: t.TempDir(),
		WorkspaceSnapshot: func() workspace.Snapshot {
			return workspace.Snapshot{
				Version: 2,
				Section: workspace.Files,
			}
		},
		TransferOptions: &transfer.Options{
			MaxConcurrent: 1,
			OpenClient: func(ctx context.Context, _ transfer.SessionSpec) (fileclient.Client, error) {
				select {
				case <-workerRunning:
				default:
					close(workerRunning)
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
			OnPersist: func(ctx context.Context, payload transfer.PersistPayload) error {
				for _, task := range payload.Snapshot.Tasks {
					if task.State == transfer.Paused {
						// Verify desktop preferences + workspace were already flushed ahead of
						// the transfer pause write on the shared PersistWriter.
						var raw []byte
						if found, err := a.Store().ReadSetting(context.Background(), "preferences", &raw); err == nil && found && bytes.Contains(raw, []byte(`"confirmCloseActive":false`)) {
							desktopSavedBeforeTransferPause.Store(true)
						}
						transferPausePersistRan.Store(true)
					}
				}
				return a.SaveTransfersWithMCP(ctx, payload)
			},
		},
	}, DesktopProfile())
	defer func() { _ = a.PrepareQuit(context.Background()) }()
	if err := a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "payload.bin")
	if err := os.WriteFile(srcFile, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Transfer().Enqueue(transfer.EnqueueRequest{
		Context: t.Context(),
		Owner:   transfer.OwnerDesktop,
		Session: transfer.SessionSpec{
			ViewID: "tab-1",
			Endpoint: profile.Endpoint{
				Config:   profile.Config{ID: "host-bg", Auth: "password"},
				Name:     "bg",
				Host:     "127.0.0.1",
				Port:     22,
				User:     "u",
				Protocol: "sftp",
			},
			LocalDir:  srcDir,
			RemoteDir: "/tmp",
		},
		SourcePath:     srcFile,
		TargetPath:     "/tmp/payload.bin",
		Entry:          fileclient.Entry{Name: "payload.bin", Size: 7},
		ConflictPolicy: "overwrite",
	}); err != nil {
		t.Fatalf("Enqueue active transfer: %v", err)
	}
	select {
	case <-workerRunning:
	case <-time.After(3 * time.Second):
		t.Fatal("active transfer worker did not start")
	}

	prefs := a.Catalog().Snapshot().Preferences
	prefs.ConfirmCloseActive = false
	if err := a.Catalog().UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	bgCtx, bgCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer bgCancel()
	if err := a.EnterBackground(bgCtx); err != nil {
		t.Fatalf("EnterBackground with active transfer: %v", err)
	}
	if !transferPausePersistRan.Load() {
		t.Fatal("expected active transfer pause to persist during EnterBackground")
	}
	if !desktopSavedBeforeTransferPause.Load() {
		t.Fatal("desktop state was not committed ahead of transfer pause persistence")
	}
	var rawPrefs []byte
	found, err := a.Store().ReadSetting(t.Context(), "preferences", &rawPrefs)
	if err != nil || !found || !bytes.Contains(rawPrefs, []byte(`"confirmCloseActive":false`)) {
		t.Fatalf("desktop preferences not durably saved on EnterBackground: found=%v err=%v raw=%s", found, err, rawPrefs)
	}
	initial, err := catalog.ReadInitialData(t.Context(), a.Store())
	if err != nil || initial.Catalog.Workspace == nil {
		t.Fatalf("workspace not durably saved on EnterBackground: ws=%v err=%v", initial.Catalog.Workspace, err)
	}
	ws, err := DecodeWorkspace(*initial.Catalog.Workspace)
	if err != nil || ws.Section != workspace.Files {
		t.Fatalf("decoded workspace on EnterBackground = %+v, err=%v; want Section=Files", ws, err)
	}
}
