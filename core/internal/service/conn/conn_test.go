package conn

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/wggateway"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ---------- Test Doubles & In-Process Servers ----------

type memHostKeyStore struct {
	mu      sync.Mutex
	trusted map[string]ssh.PublicKey
	trusts  int
}

func newMemHostKeyStore(preTrusted ...ssh.PublicKey) *memHostKeyStore {
	s := &memHostKeyStore{trusted: make(map[string]ssh.PublicKey)}
	for _, k := range preTrusted {
		s.trusted["*"] = k
	}
	return s
}

func (s *memHostKeyStore) CheckHostKey(_ context.Context, hostname string, _ net.Addr, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if want, ok := s.trusted[hostname]; ok {
		if bytes.Equal(want.Marshal(), key.Marshal()) {
			return nil
		}
		return &knownhosts.KeyError{Want: []knownhosts.KnownKey{{Key: want}}}
	}
	if want, ok := s.trusted["*"]; ok {
		if bytes.Equal(want.Marshal(), key.Marshal()) {
			return nil
		}
		return &knownhosts.KeyError{Want: []knownhosts.KnownKey{{Key: want}}}
	}
	return &knownhosts.KeyError{}
}

func (s *memHostKeyStore) TrustHostKey(_ context.Context, hostname string, _ net.Addr, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trusted[hostname] = key
	s.trusts++
	return nil
}

type memSecrets struct {
	mu           sync.Mutex
	sessionPw    map[string]string
	gatewayPw    map[string]string
	wgCreds      map[string]wggateway.Credential
	keyMetas     map[string]KeyMeta
	privateKeys  map[string][]byte
	passphrases  map[string]string
	wgReadErr    error
	sessionPwErr error
}

func newMemSecrets() *memSecrets {
	return &memSecrets{
		sessionPw:   make(map[string]string),
		gatewayPw:   make(map[string]string),
		wgCreds:     make(map[string]wggateway.Credential),
		keyMetas:    make(map[string]KeyMeta),
		privateKeys: make(map[string][]byte),
		passphrases: make(map[string]string),
	}
}

func (m *memSecrets) SessionPassword(_ context.Context, profileID, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessionPwErr != nil {
		return "", m.sessionPwErr
	}
	v, ok := m.sessionPw[profileID]
	if !ok {
		return "", ErrSecretNotFound
	}
	return v, nil
}

func (m *memSecrets) GatewayPassword(_ context.Context, gatewayID, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.gatewayPw[gatewayID]
	if !ok {
		return "", ErrSecretNotFound
	}
	return v, nil
}

func (m *memSecrets) WireGuardCredential(_ context.Context, gatewayID, _ string) (wggateway.Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.wgReadErr != nil {
		return wggateway.Credential{}, m.wgReadErr
	}
	v, ok := m.wgCreds[gatewayID]
	if !ok {
		return wggateway.Credential{}, ErrSecretNotFound
	}
	return v, nil
}

func (m *memSecrets) SSHKeyMeta(_ context.Context, keyID string) (KeyMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.keyMetas[keyID]
	if !ok {
		return KeyMeta{}, ErrSecretNotFound
	}
	return v, nil
}

func (m *memSecrets) SSHPrivateKey(_ context.Context, secretID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.privateKeys[secretID]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memSecrets) SSHKeyPassphrase(_ context.Context, keyID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.passphrases[keyID]
	if !ok {
		return "", ErrSecretNotFound
	}
	return v, nil
}

type fakeFileClient struct {
	mu       sync.Mutex
	done     chan struct{}
	closed   bool
	initial  string
	entries  []fileclient.Entry
	closeErr error
	onClose  func()
}

func newFakeFileClient() *fakeFileClient {
	return &fakeFileClient{
		done:    make(chan struct{}),
		initial: "/home/tester",
		entries: []fileclient.Entry{{Name: "hello.txt", Size: 5}},
	}
}

func (f *fakeFileClient) InitialPath(context.Context) (string, error) { return f.initial, nil }
func (f *fakeFileClient) ReadDir(context.Context, string) ([]fileclient.Entry, error) {
	return f.entries, nil
}
func (f *fakeFileClient) Stat(context.Context, string) (fileclient.Entry, error) {
	return fileclient.Entry{Name: "hello.txt", Size: 5}, nil
}
func (f *fakeFileClient) OpenRead(context.Context, string, int64) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("hello")), nil
}
func (f *fakeFileClient) OpenWrite(context.Context, string, int64, bool) (io.WriteCloser, error) {
	return nil, errors.ErrUnsupported
}
func (f *fakeFileClient) Mkdir(context.Context, string) error { return nil }
func (f *fakeFileClient) Rename(context.Context, string, string, ...fileclient.RenameOptions) error {
	return nil
}
func (f *fakeFileClient) Remove(context.Context, string, bool) error { return nil }
func (f *fakeFileClient) Done() <-chan struct{}                      { return f.done }
func (f *fakeFileClient) Close() error {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.done)
		if f.onClose != nil {
			f.onClose()
		}
	}
	f.mu.Unlock()
	return f.closeErr
}
func (f *fakeFileClient) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

type fakeWGTunnel struct {
	mu       sync.Mutex
	done     chan struct{}
	closed   bool
	probeErr error
	dialFn   func(context.Context, string, string) (net.Conn, error)
}

func newFakeWGTunnel() *fakeWGTunnel {
	return &fakeWGTunnel{done: make(chan struct{})}
}

func (t *fakeWGTunnel) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if t.dialFn != nil {
		return t.dialFn(ctx, network, address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}
func (t *fakeWGTunnel) Probe(context.Context) error { return t.probeErr }
func (t *fakeWGTunnel) Done() <-chan struct{}       { return t.done }
func (t *fakeWGTunnel) Close() {
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		close(t.done)
	}
	t.mu.Unlock()
}
func (t *fakeWGTunnel) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

// testSSHServer is a multi-connection in-process SSH server supporting shells,
// exec, direct-tcpip forwarding, password/key/keyboard-interactive auth.
type testSSHServer struct {
	host          string
	port          int
	hostPubKey    ssh.PublicKey
	listener      net.Listener
	acceptedCount atomic.Int32
	execCount     atomic.Int32

	mu       sync.Mutex
	rawConns map[net.Conn]struct{}
	wg       sync.WaitGroup
}

type sshServerOpts struct {
	password      string
	authorizedKey ssh.PublicKey
	kbPrompt      string
	kbAnswer      string
	onExec        func(cmd string) (stdout, stderr string, exitCode int)
}

func startTestSSHServer(t *testing.T, opts sshServerOpts) *testSSHServer {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-BurrowTest",
	}
	if opts.password == "" && opts.authorizedKey == nil && opts.kbPrompt == "" {
		cfg.NoClientAuth = true
	} else {
		if opts.password != "" {
			cfg.PasswordCallback = func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
				if string(pass) == opts.password {
					return &ssh.Permissions{}, nil
				}
				return nil, errors.New("bad password")
			}
		}
		if opts.authorizedKey != nil {
			cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
				if bytes.Equal(key.Marshal(), opts.authorizedKey.Marshal()) {
					return &ssh.Permissions{}, nil
				}
				return nil, errors.New("unknown key")
			}
		}
		if opts.kbPrompt != "" {
			cfg.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				ans, err := client("fixture", "verify code", []string{opts.kbPrompt}, []bool{false})
				if err != nil {
					return nil, err
				}
				if len(ans) == 1 && ans[0] == opts.kbAnswer {
					return &ssh.Permissions{}, nil
				}
				return nil, errors.New("bad keyboard-interactive answer")
			}
		}
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	srv := &testSSHServer{
		host:       host,
		port:       port,
		hostPubKey: hostSigner.PublicKey(),
		listener:   ln,
		rawConns:   make(map[net.Conn]struct{}),
	}

	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			// The client can return from authentication before NewServerConn does.
			srv.acceptedCount.Add(1)
			srv.mu.Lock()
			srv.rawConns[raw] = struct{}{}
			srv.mu.Unlock()
			srv.wg.Add(1)
			go func(c net.Conn) {
				defer srv.wg.Done()
				defer func() {
					c.Close()
					srv.mu.Lock()
					delete(srv.rawConns, c)
					srv.mu.Unlock()
				}()
				sc, channels, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()

				var cwg sync.WaitGroup
				cwg.Go(func() { ssh.DiscardRequests(reqs) })
				for incoming := range channels {
					switch incoming.ChannelType() {
					case "session":
						cwg.Go(func() { srv.handleSession(incoming, opts.onExec) })
					case "direct-tcpip":
						cwg.Go(func() { srv.handleDirectTCPIP(incoming) })
					default:
						incoming.Reject(ssh.UnknownChannelType, "unsupported")
					}
				}
				cwg.Wait()
			}(raw)
		}
	}()

	t.Cleanup(func() {
		srv.killAll()
		ln.Close()
		srv.wg.Wait()
	})
	return srv
}

func (s *testSSHServer) killAll() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.rawConns))
	for c := range s.rawConns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

func (s *testSSHServer) handleSession(incoming ssh.NewChannel, onExec func(string) (string, string, int)) {
	ch, reqs, err := incoming.Accept()
	if err != nil {
		return
	}
	defer ch.Close()

	var wg sync.WaitGroup
	for req := range reqs {
		switch req.Type {
		case "pty-req", "window-change", "env":
			req.Reply(true, nil)
		case "shell":
			req.Reply(true, nil)
			wg.Go(func() { _, _ = io.Copy(ch, ch) })
		case "exec":
			var payload struct{ Command string }
			if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			s.execCount.Add(1)
			stdout, stderr, code := "out:"+payload.Command, "", 0
			if onExec != nil {
				stdout, stderr, code = onExec(payload.Command)
			}
			if stdout != "" {
				_, _ = io.WriteString(ch, stdout)
			}
			if stderr != "" {
				_, _ = io.WriteString(ch.Stderr(), stderr)
			}
			status := make([]byte, 4)
			binary.BigEndian.PutUint32(status, uint32(code))
			_, _ = ch.SendRequest("exit-status", false, status)
			ch.Close()
			wg.Wait()
			return
		default:
			req.Reply(false, nil)
		}
	}
	wg.Wait()
}

func (s *testSSHServer) handleDirectTCPIP(incoming ssh.NewChannel) {
	var payload struct {
		DestAddr   string
		DestPort   uint32
		OriginAddr string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(incoming.ExtraData(), &payload); err != nil {
		incoming.Reject(ssh.Prohibited, "bad payload")
		return
	}
	target, err := net.DialTimeout("tcp", net.JoinHostPort(payload.DestAddr, strconv.Itoa(int(payload.DestPort))), 3*time.Second)
	if err != nil {
		incoming.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := incoming.Accept()
	if err != nil {
		target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(target, ch)
		if tc, ok := target.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	})
	_, _ = io.Copy(ch, target)
	ch.CloseWrite()
	wg.Wait()
	target.Close()
	ch.Close()
}

func makeSSHSpec(profileID string, srv *testSSHServer, pw string) EndpointSpec {
	ep := profile.Endpoint{
		Config: profile.Config{
			ID:   profileID,
			Auth: "password",
			SSH:  &profile.SSHOptions{KeepAlive: 30},
		},
		Name: profileID,
		Host: srv.host,
		Port: srv.port,
		User: "tester",
	}
	var tempPw *string
	if pw != "" {
		v := pw
		tempPw = &v
	}
	return EndpointSpec{
		ProfileID:    profileID,
		Endpoint:     ep,
		TempPassword: tempPw,
	}
}

func generateTestEd25519Key(t *testing.T, passphrase string) ([]byte, ssh.PublicKey, string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "test@burrow")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test@burrow", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block), signer.PublicKey(), ssh.FingerprintSHA256(signer.PublicKey())
}

func startTCPEchoServer(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		wg.Wait()
	})
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func startTestSOCKS5Server(t *testing.T, wantUser, wantPass string) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				var hdr [2]byte
				if _, err := io.ReadFull(conn, hdr[:]); err != nil || hdr[0] != 5 {
					return
				}
				methods := make([]byte, int(hdr[1]))
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				if wantUser != "" {
					_, _ = conn.Write([]byte{5, 2})
					var authHdr [2]byte
					if _, err := io.ReadFull(conn, authHdr[:]); err != nil {
						return
					}
					u := make([]byte, int(authHdr[1]))
					if _, err := io.ReadFull(conn, u); err != nil {
						return
					}
					var plen [1]byte
					if _, err := io.ReadFull(conn, plen[:]); err != nil {
						return
					}
					p := make([]byte, int(plen[0]))
					if _, err := io.ReadFull(conn, p); err != nil {
						return
					}
					if string(u) != wantUser || string(p) != wantPass {
						_, _ = conn.Write([]byte{1, 1})
						return
					}
					_, _ = conn.Write([]byte{1, 0})
				} else {
					_, _ = conn.Write([]byte{5, 0})
				}
				// Optional CONNECT relay.
				var req [4]byte
				if _, err := io.ReadFull(conn, req[:]); err != nil || req[0] != 5 || req[1] != 1 {
					return
				}
				var host string
				switch req[3] {
				case 1:
					var ip [4]byte
					if _, err := io.ReadFull(conn, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				case 3:
					var l [1]byte
					if _, err := io.ReadFull(conn, l[:]); err != nil {
						return
					}
					buf := make([]byte, int(l[0]))
					if _, err := io.ReadFull(conn, buf); err != nil {
						return
					}
					host = string(buf)
				case 4:
					var ip [16]byte
					if _, err := io.ReadFull(conn, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(conn, portBuf[:]); err != nil {
					return
				}
				port := int(binary.BigEndian.Uint16(portBuf[:]))
				remote, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 3*time.Second)
				if err != nil {
					_, _ = conn.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				defer remote.Close()
				_, _ = conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				var relay sync.WaitGroup
				relay.Go(func() {
					_, _ = io.Copy(remote, conn)
					remote.Close()
				})
				_, _ = io.Copy(conn, remote)
				conn.Close()
				relay.Wait()
			}(c)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		wg.Wait()
	})
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(msg)
}

// ---------- Tests ----------

func TestScopeIsolationTerminalVsMCP(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	var dirtyCount atomic.Int32
	svc := New(Options{
		HostKeys: newMemHostKeyStore(srv.hostPubKey),
		OpenSFTP: func(ctx context.Context, conn *sshclient.Connection, _ fileclient.SFTPOptions) (fileclient.Client, error) {
			rel, err := conn.Retain()
			if err != nil {
				return nil, err
			}
			fc := newFakeFileClient()
			fc.onClose = rel
			return fc, nil
		},
		OnDirty: func() { dirtyCount.Add(1) },
	})
	defer svc.CloseAll()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	spec := makeSSHSpec("host-1", srv, "pw")

	// Open a live terminal shell in ScopeTerminal AND a live SFTP client in ScopeAgent
	// targeting the exact same ProfileID and endpoint.
	termShell, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 100, Rows: 30})
	if err != nil {
		t.Fatalf("OpenShell(ScopeTerminal): %v", err)
	}
	if cols, rows := termShell.Stream().Size(); cols != 100 || rows != 30 {
		t.Fatalf("Size() = (%d,%d), want (100,30)", cols, rows)
	}
	if err := termShell.Stream().Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}

	mcpClient, err := svc.OpenFiles(ctx, ScopeAgent, spec)
	if err != nil {
		t.Fatalf("OpenFiles(ScopeAgent): %v", err)
	}

	// Both scopes must use separate underlying SSH transports.
	if got := srv.acceptedCount.Load(); got != 2 {
		t.Fatalf("server saw %d SSH connections, want 2 (isolated pools)", got)
	}
	if got := svc.RefCount(RefFilter{ProfileID: "host-1"}); got != 2 {
		t.Fatalf("RefCount(host-1) = %d, want 2", got)
	}

	// Closing ScopeTerminal must NOT touch ScopeAgent.
	svc.CloseScope(ScopeTerminal)
	waitUntil(t, 2*time.Second, func() bool {
		return svc.RefCount(RefFilter{Scope: ScopeTerminal, ProfileID: "host-1"}) == 0
	}, "ScopeTerminal refcount did not drop to 0")

	if got := svc.RefCount(RefFilter{Scope: ScopeAgent, ProfileID: "host-1"}); got != 1 {
		t.Fatalf("ScopeAgent refcount after CloseScope(ScopeTerminal) = %d, want 1", got)
	}
	select {
	case <-mcpClient.Done():
		t.Fatal("ScopeAgent file client was closed when ScopeTerminal closed")
	default:
	}

	// Exec in ScopeAgent should reuse the surviving ScopeAgent SSH transport (still 2 total server conns).
	execRes, err := svc.Exec(ctx, ScopeAgent, spec, "echo alive", nil)
	if err != nil {
		t.Fatalf("Exec(ScopeAgent) after CloseScope(ScopeTerminal): %v", err)
	}
	if string(execRes.Stdout) != "out:echo alive" {
		t.Fatalf("Exec stdout = %q, want %q", execRes.Stdout, "out:echo alive")
	}
	if got := srv.acceptedCount.Load(); got != 2 {
		t.Fatalf("ScopeAgent Exec unexpectedly dialed new transport: conns=%d, want 2", got)
	}

	// Re-open ScopeTerminal shell, then close ScopeAgent — ScopeTerminal must stay alive!
	termShell2, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("second OpenShell(ScopeTerminal): %v", err)
	}
	defer termShell2.Close()

	svc.CloseScope(ScopeAgent)
	waitUntil(t, 2*time.Second, func() bool {
		return svc.RefCount(RefFilter{Scope: ScopeAgent, ProfileID: "host-1"}) == 0
	}, "ScopeAgent refcount did not drop to 0")
	select {
	case <-mcpClient.Done():
	case <-time.After(time.Second):
		t.Fatal("ScopeAgent client did not close on CloseScope(ScopeAgent)")
	}

	// ScopeTerminal PTY byte stream must still echo seamlessly!
	const payload = "terminal-still-alive"
	if _, err := io.WriteString(termShell2.Stream(), payload); err != nil {
		t.Fatalf("Write to ScopeTerminal after CloseScope(ScopeAgent): %v", err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(termShell2.Stream(), buf); err != nil || string(buf) != payload {
		t.Fatalf("Read from ScopeTerminal = %q, err=%v", buf, err)
	}
	if dirtyCount.Load() == 0 {
		t.Fatal("expected OnDirty to be invoked")
	}
}

func TestUnifiedRefCountAndCloseByProfileAcrossScopes(t *testing.T) {
	jumpSrv := startTestSSHServer(t, sshServerOpts{})
	targetSrv := startTestSSHServer(t, sshServerOpts{})

	jumpKeyPEM, jumpPub, jumpFP := generateTestEd25519Key(t, "")
	targetKeyPEM, targetPub, targetFP := generateTestEd25519Key(t, "pass123")
	_ = jumpPub
	_ = targetPub

	secrets := newMemSecrets()
	secrets.keyMetas["key-jump"] = KeyMeta{ID: "key-jump", SecretID: "key/key-jump/private", Fingerprint: jumpFP}
	secrets.privateKeys["key/key-jump/private"] = jumpKeyPEM
	secrets.keyMetas["key-target"] = KeyMeta{ID: "key-target", SecretID: "key/key-target/private", Fingerprint: targetFP}
	secrets.privateKeys["key/key-target/private"] = targetKeyPEM
	secrets.passphrases["key-target"] = "pass123"

	hostStore := newMemHostKeyStore()
	hostStore.trusted[net.JoinHostPort(jumpSrv.host, strconv.Itoa(jumpSrv.port))] = jumpSrv.hostPubKey
	hostStore.trusted[net.JoinHostPort(targetSrv.host, strconv.Itoa(targetSrv.port))] = targetSrv.hostPubKey

	svc := New(Options{
		Secrets:  secrets,
		HostKeys: hostStore,
		OpenSFTP: func(ctx context.Context, conn *sshclient.Connection, _ fileclient.SFTPOptions) (fileclient.Client, error) {
			rel, err := conn.Retain()
			if err != nil {
				return nil, err
			}
			fc := newFakeFileClient()
			fc.onClose = rel
			return fc, nil
		},
	})
	defer svc.CloseAll()

	route := []profile.GatewayHop{
		{
			ID:   "gw-jump",
			Name: "Jump",
			Kind: "ssh",
			SSH: &profile.Endpoint{
				Config: profile.Config{
					ID:    "p-jump",
					Auth:  "key",
					KeyID: "key-jump",
					SSH:   &profile.SSHOptions{KeepAlive: 30},
				},
				Name: "Jump",
				Host: jumpSrv.host,
				Port: jumpSrv.port,
				User: "jump",
			},
		},
	}
	spec := EndpointSpec{
		ProfileID: "p-target",
		Endpoint: profile.Endpoint{
			Config: profile.Config{
				ID:    "p-target",
				Auth:  "key",
				KeyID: "key-target",
				SSH:   &profile.SSHOptions{KeepAlive: 30},
			},
			Name: "Target",
			Host: targetSrv.host,
			Port: targetSrv.port,
			User: "target",
		},
		Route: route,
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	termShell, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell via jump host: %v", err)
	}
	defer termShell.Close()

	mcpFiles, err := svc.OpenFiles(ctx, ScopeAgent, spec)
	if err != nil {
		t.Fatalf("OpenFiles(ScopeAgent) via jump host: %v", err)
	}
	defer mcpFiles.Close()

	// Unified cross-scope RefCount must include BOTH scopes and jump-hop references!
	checks := []struct {
		name   string
		filter RefFilter
		want   int
	}{
		{"all target", RefFilter{ProfileID: "p-target"}, 2},
		{"terminal target", RefFilter{Scope: ScopeTerminal, ProfileID: "p-target"}, 1},
		{"mcp target", RefFilter{Scope: ScopeAgent, ProfileID: "p-target"}, 1},
		{"gateway across scopes", RefFilter{GatewayID: "gw-jump"}, 2},
		{"target key across scopes", RefFilter{KeyID: "key-target"}, 2},
		{"jump key across scopes", RefFilter{KeyID: "key-jump"}, 2},
		{"jump profile across scopes", RefFilter{ProfileID: "p-jump"}, 2},
	}
	for _, tc := range checks {
		if got := svc.RefCount(tc.filter); got != tc.want {
			t.Errorf("RefCount(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	// Targeted CloseByProfile on ScopeAgent only leaves ScopeTerminal running.
	svc.CloseByProfile("p-target", ScopeAgent)
	waitUntil(t, 2*time.Second, func() bool {
		return svc.RefCount(RefFilter{ProfileID: "p-target"}) == 1
	}, "ScopeAgent target did not close")
	if got := svc.RefCount(RefFilter{Scope: ScopeTerminal, GatewayID: "gw-jump"}); got != 1 {
		t.Fatalf("ScopeTerminal gateway refcount = %d, want 1", got)
	}

	// Unscoped CloseByProfile closes all remaining scopes.
	svc.CloseByProfile("p-target")
	waitUntil(t, 2*time.Second, func() bool {
		return svc.RefCount(RefFilter{ProfileID: "p-target"}) == 0 &&
			svc.RefCount(RefFilter{GatewayID: "gw-jump"}) == 0 &&
			svc.RefCount(RefFilter{KeyID: "key-jump"}) == 0
	}, "CloseByProfile did not release all cross-scope refs")
}

func TestPromptQueueCh3BidirectionalCancellationAndSyncOnce(t *testing.T) {
	var changes atomic.Int32
	pq := NewPromptQueue(func() { changes.Add(1) })

	// 1. Caller cancels ctx -> prompt immediately removed from queue, late RespondAuth is no-op.
	ctx1, cancel1 := context.WithCancel(t.Context())
	done1 := make(chan error, 1)
	go func() {
		_, err := pq.PromptAuth(ctx1, AuthPromptRequest{
			Kind:      AuthPromptSSHPassword,
			Scope:     ScopeTerminal,
			ProfileID: "p1",
			Address:   "user@host:22",
			Title:     errcode.Key("messageEnterSshPassword"),
		})
		done1 <- err
	}()
	waitUntil(t, time.Second, func() bool { return pq.Len() == 1 }, "prompt did not enqueue")
	pending := pq.Pending()
	cancel1()

	select {
	case err := <-done1:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled PromptAuth err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("PromptAuth did not unblock on ctx cancel")
	}
	if pq.Len() != 0 {
		t.Fatalf("dangling prompt left in queue after ctx cancel: len=%d", pq.Len())
	}
	if pending[0].RespondAuth(AuthPromptReply{Accepted: true, Secret: "late"}) {
		t.Fatal("RespondAuth after ctx cancel must return false")
	}

	// 2. Concurrent RespondAuth + Cancel + ctx cancel race: sync.Once delivers exactly once.
	for range 20 {
		ctx2, cancel2 := context.WithCancel(t.Context())
		resCh := make(chan AuthPromptReply, 1)
		errCh := make(chan error, 1)
		go func() {
			r, err := pq.PromptAuth(ctx2, AuthPromptRequest{Kind: AuthPromptSSHPassword})
			resCh <- r
			errCh <- err
		}()
		waitUntil(t, time.Second, func() bool { return pq.Len() == 1 }, "prompt2 did not enqueue")
		p := pq.Pending()[0]
		var wins atomic.Int32
		var wg sync.WaitGroup
		wg.Go(func() {
			if p.RespondAuth(AuthPromptReply{Accepted: true, Secret: "s"}) {
				wins.Add(1)
			}
		})
		wg.Go(func() {
			if p.Cancel() {
				wins.Add(1)
			}
		})
		wg.Go(func() { cancel2() })
		wg.Wait()
		<-resCh
		<-errCh
		if wins.Load() > 1 {
			t.Fatalf("sync.Once violated: %d winners", wins.Load())
		}
		if pq.Len() != 0 {
			t.Fatalf("queue not empty after race: len=%d", pq.Len())
		}
	}

	// 3. End-to-end SSH dial with unknown host key + keyboard-interactive auth via PromptQueue,
	// verifying paired OnPromptState transitions and HostKeyChangedError.
	srv := startTestSSHServer(t, sshServerOpts{
		password: "wrong-password-forces-kb",
		kbPrompt: "OTP:",
		kbAnswer: "654321",
	})
	hostStore := newMemHostKeyStore()
	var promptOpenCount, promptCloseCount atomic.Int32
	pq2 := NewPromptQueue(nil)
	svc := New(Options{
		HostKeys: hostStore,
		Prompter: pq2,
		OnPromptState: func(_ context.Context, waiting bool, _ errcode.Text) {
			if waiting {
				promptOpenCount.Add(1)
			} else {
				promptCloseCount.Add(1)
			}
		},
	})
	defer svc.CloseAll()

	// Drive PromptQueue from a simulated UI goroutine.
	stopUI := make(chan struct{})
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		for {
			select {
			case <-stopUI:
				return
			default:
			}
			for _, p := range pq2.Pending() {
				if p.HostKey != nil {
					p.RespondHostKey(HostKeyDecision{Trusted: true})
				} else if p.Auth != nil {
					if p.Auth.Kind == AuthPromptKeyboardInteractive {
						p.RespondAuth(AuthPromptReply{Accepted: true, Secret: "654321"})
					} else {
						p.RespondAuth(AuthPromptReply{Accepted: true, Secret: "initial"})
					}
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	spec := makeSSHSpec("kb-host", srv, "")
	res, err := svc.Exec(ctx, ScopeTerminal, spec, "whoami", nil)
	close(stopUI)
	<-uiDone
	if err != nil {
		t.Fatalf("Exec with Ch3 hostkey + keyboard-interactive prompt: %v", err)
	}
	if string(res.Stdout) != "out:whoami" {
		t.Fatalf("stdout = %q, want out:whoami", res.Stdout)
	}
	if promptOpenCount.Load() == 0 || promptOpenCount.Load() != promptCloseCount.Load() {
		t.Fatalf("unpaired OnPromptState: open=%d close=%d", promptOpenCount.Load(), promptCloseCount.Load())
	}

	// Host key changed detection: overwrite trusted key with a different key.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherSigner, _ := ssh.NewSignerFromKey(otherPriv)
	hostStore.mu.Lock()
	hostStore.trusted[net.JoinHostPort(srv.host, strconv.Itoa(srv.port))] = otherSigner.PublicKey()
	hostStore.mu.Unlock()

	for range 5 {
		_, err = svc.Exec(ctx, ScopeTerminal, makeSSHSpec("kb-host-2", srv, "wrong-password-forces-kb"), "id", nil)
		var changed *HostKeyChangedError
		if !errors.As(err, &changed) {
			t.Fatalf("Exec expected *HostKeyChangedError, got %v", err)
		}
		_, err = svc.OpenShell(ctx, ScopeTerminal, makeSSHSpec("kb-host-2", srv, "wrong-password-forces-kb"), PTYOptions{Columns: 80, Rows: 24})
		if !errors.As(err, &changed) {
			t.Fatalf("OpenShell expected *HostKeyChangedError, got %v", err)
		}
		_, err = svc.OpenFiles(ctx, ScopeAgent, makeSSHSpec("kb-host-2", srv, "wrong-password-forces-kb"))
		if !errors.As(err, &changed) {
			t.Fatalf("OpenFiles expected *HostKeyChangedError, got %v", err)
		}
	}
	if ClassifyConnectionError(&HostKeyChangedError{Old: "a", Current: "b"}) != "messageHostKeyChanged" {
		t.Fatalf("ClassifyConnectionError(HostKeyChangedError) = %q", ClassifyConnectionError(&HostKeyChangedError{}))
	}
}

func TestGatewayPoolRefCountCleanupAndFailureEviction(t *testing.T) {
	// 1. Failed SSH gateway build deletes entry BEFORE closing ready so immediate retry rebuilds.
	svc := New(Options{})
	defer svc.CloseAll()

	ctx := t.Context()
	attempts := 0
	wantErr1 := errors.New("first build failed")
	_, _, err := svc.gatewayPool.acquireSSH(ctx, "k1", "gw-1", func(context.Context) (*sshclient.Connection, error) {
		attempts++
		return nil, wantErr1
	})
	if !errors.Is(err, wantErr1) {
		t.Fatalf("first acquireSSH err = %v, want %v", err, wantErr1)
	}
	svc.gatewayPool.mu.Lock()
	_, stillPresent := svc.gatewayPool.entries["k1"]
	svc.gatewayPool.mu.Unlock()
	if stillPresent {
		t.Fatal("failed SSH gateway entry was not deleted before ready closed")
	}

	wantErr2 := errors.New("second build failed")
	_, _, err2 := svc.gatewayPool.acquireSSH(ctx, "k1", "gw-1", func(context.Context) (*sshclient.Connection, error) {
		attempts++
		return nil, wantErr2
	})
	if !errors.Is(err2, wantErr2) || attempts != 2 {
		t.Fatalf("second acquireSSH retry failed: attempts=%d err=%v", attempts, err2)
	}

	// 2. WireGuard: failed open deletes entry before ready; successful open shares across scopes
	//    with refcount, rejects conflicting config, and closes tunnel when refs hit 0.
	priv, err := wggateway.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := wggateway.PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	peerPriv, _ := wggateway.GenerateKey()
	peerPub, _ := wggateway.PublicKey(peerPriv)

	wgHop := profile.GatewayHop{
		ID:   "wg-1",
		Name: "Office WG",
		Kind: "wireguard",
		WG: &wggateway.Config{
			PublicKey:          peerPub,
			ClientPublicKey:    pub,
			Endpoint:           "127.0.0.1:51820",
			Addresses:          []string{"10.0.0.2/32"},
			AllowedIPs:         []string{"10.0.0.0/24"},
			MTU:                1420,
			CredentialRevision: "rev1",
		},
	}

	secrets := newMemSecrets()
	secrets.wgReadErr = errors.New("vault locked")
	var wgOpens atomic.Int32
	var createdTunnel *fakeWGTunnel
	svcWG := New(Options{
		Secrets: secrets,
		OpenWG: func(_ context.Context, _ wggateway.Config, _ wggateway.Credential) (WGTunnel, error) {
			wgOpens.Add(1)
			createdTunnel = newFakeWGTunnel()
			return createdTunnel, nil
		},
	})
	defer svcWG.CloseAll()

	if _, _, err := svcWG.AcquireGatewayDialer(ctx, ScopeTerminal, []profile.GatewayHop{wgHop}, ""); err == nil {
		t.Fatal("expected WireGuard acquire to fail when secret read fails")
	}
	if len(svcWG.Snapshot().GatewayEntries) != 0 {
		t.Fatal("failed WireGuard entry was not deleted before ready closed")
	}

	// Now unlock credentials and acquire from both ScopeTerminal and ScopeAgent.
	secrets.mu.Lock()
	secrets.wgReadErr = nil
	secrets.wgCreds["wg-1"] = wggateway.Credential{Revision: "rev1", PrivateKey: priv}
	secrets.mu.Unlock()

	_, relTerm, err := svcWG.AcquireGatewayDialer(ctx, ScopeTerminal, []profile.GatewayHop{wgHop}, "")
	if err != nil {
		t.Fatalf("AcquireGatewayDialer(ScopeTerminal, WG): %v", err)
	}
	_, relMCP, err := svcWG.AcquireGatewayDialer(ctx, ScopeAgent, []profile.GatewayHop{wgHop}, "")
	if err != nil {
		t.Fatalf("AcquireGatewayDialer(ScopeAgent, WG): %v", err)
	}
	if wgOpens.Load() != 1 {
		t.Fatalf("expected shared WG tunnel (1 open), got %d", wgOpens.Load())
	}
	entries := svcWG.Snapshot().GatewayEntries
	if len(entries) != 1 || entries[0].Kind != "wireguard" || entries[0].Identity != wgHop.WG.Identity() ||
		!entries[0].Ready || entries[0].Refs != 2 || entries[0].Status == nil || entries[0].Status.State != TunnelOnline ||
		!slices.Equal(entries[0].Status.VirtualIPs, []string{"10.0.0.2"}) {
		t.Fatalf("unexpected pooled WireGuard status: %+v", entries)
	}
	if got := svcWG.RefCount(RefFilter{GatewayID: "wg-1"}); got != 2 {
		t.Fatalf("RefCount(wg-1) = %d, want 2", got)
	}
	if result := svcWG.TestGatewayChain(ctx, []profile.GatewayHop{wgHop}, nil); result.Err != nil || result.Detail.Code != "wgHandshakeOK" {
		t.Fatalf("WireGuard diagnostics: %+v", result)
	}
	createdTunnel.probeErr = errors.New("probe failed")
	if result := svcWG.TestGatewayChain(ctx, []profile.GatewayHop{wgHop}, nil); !errors.Is(result.Err, createdTunnel.probeErr) {
		t.Fatalf("WireGuard probe error = %v", result.Err)
	}
	if wgOpens.Load() != 1 || svcWG.Snapshot().GatewayEntries[0].Refs != 2 {
		t.Fatal("diagnostics must reuse the live tunnel and release only their own reference")
	}

	// Conflicting config for same WG identity must be rejected with wgConflictingIdentity.
	conflictHop := wgHop
	conflictCfg := *wgHop.WG
	conflictCfg.MTU = 1280
	conflictHop.WG = &conflictCfg
	_, _, conflictErr := svcWG.AcquireGatewayDialer(ctx, ScopeTerminal, []profile.GatewayHop{conflictHop}, "")
	if !errcode.IsCode(conflictErr, "wgConflictingIdentity") {
		t.Fatalf("expected wgConflictingIdentity, got %v", conflictErr)
	}

	// Releasing ScopeTerminal leaves tunnel alive for ScopeAgent.
	relTerm()
	if createdTunnel.isClosed() {
		t.Fatal("WG tunnel closed prematurely while ScopeAgent still holds ref")
	}
	if got := svcWG.RefCount(RefFilter{GatewayID: "wg-1"}); got != 1 {
		t.Fatalf("RefCount(wg-1) after terminal release = %d, want 1", got)
	}

	// Releasing ScopeAgent drops refs to 0 and closes the tunnel cleanly.
	relMCP()
	waitUntil(t, 2*time.Second, func() bool {
		return createdTunnel.isClosed() &&
			svcWG.RefCount(RefFilter{GatewayID: "wg-1"}) == 0 &&
			len(svcWG.Snapshot().GatewayEntries) == 0
	}, "WG tunnel did not close and evict on zero refs")
}

func TestPortForwardingLifecycleSyncAndTargetTest(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	echoHost, echoPort := startTCPEchoServer(t)

	svc := New(Options{HostKeys: newMemHostKeyStore(srv.hostPubKey)})
	defer svc.CloseAll()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	spec := makeSSHSpec("fwd-host", srv, "pw")
	spec.GroupID = "tab-fwd"
	shell, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	if services, ok := svc.ShellServices(ScopeTerminal, "tab-fwd"); !ok || services == nil {
		t.Fatal("expected live ShellServices for active shell group")
	}

	// Reserve a free local port >= 1024 for the forward rule.
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	localPort := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	rule := profile.ForwardRule{
		ID:         "rule-1",
		Name:       "Echo",
		ListenHost: "127.0.0.1",
		LocalPort:  localPort,
		TargetHost: echoHost,
		TargetPort: echoPort,
	}
	if err := svc.SyncForwards(ScopeTerminal, "tab-fwd", []profile.ForwardRule{rule}, true); err != nil {
		t.Fatalf("SyncForwards: %v", err)
	}
	snaps := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")
	if len(snaps) != 1 || snaps[0].Status != ForwardStopped {
		t.Fatalf("after SyncForwards: %+v", snaps)
	}

	started, err := svc.StartForward(ScopeTerminal, "tab-fwd", rule, true)
	if err != nil {
		t.Fatalf("StartForward: %v", err)
	}
	if started.Status != ForwardListening {
		t.Fatalf("started.Status = %q, want listening", started.Status)
	}

	const payload = "ping-forward"
	exchange := func(addr string) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial local forward %s: %v", addr, err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, payload); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, len(payload))
		if _, err := io.ReadFull(conn, reply); err != nil || string(reply) != payload {
			t.Fatalf("forward echo = %q, err=%v", reply, err)
		}
		waitUntil(t, time.Second, func() bool {
			snapshot := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")[0]
			return snapshot.BytesIn == int64(len(payload)) && snapshot.BytesOut == int64(len(payload))
		}, "running forward did not count both directions")
	}
	exchange(started.ListenAddr)

	// TestForward verifies target reachability through SSH connection.
	if err := svc.TestForward(ctx, ScopeTerminal, "tab-fwd", "rule-1", ""); err != nil {
		t.Fatalf("TestForward: %v", err)
	}
	snaps = svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")
	if len(snaps) != 1 || !snaps[0].Tested || snaps[0].Testing {
		t.Fatalf("after TestForward: %+v", snaps)
	}

	// SyncForwards with unchanged rule keeps listener alive.
	if err := svc.SyncForwards(ScopeTerminal, "tab-fwd", []profile.ForwardRule{rule}, true); err != nil {
		t.Fatalf("SyncForwards unchanged: %v", err)
	}
	if got := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")[0].Status; got != ForwardListening {
		t.Fatalf("unchanged SyncForwards stopped listener: status=%q", got)
	}

	// StopForward and RemoveForward.
	if err := svc.StopForward(ScopeTerminal, "tab-fwd", "rule-1"); err != nil {
		t.Fatalf("StopForward: %v", err)
	}
	stopped := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")[0]
	if stopped.Status != ForwardStopped || stopped.BytesIn != int64(len(payload)) || stopped.BytesOut != int64(len(payload)) {
		t.Fatalf("StopForward did not retain traffic totals: %+v", stopped)
	}
	occupied, err := net.Listen("tcp4", stopped.ListenAddr)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := svc.StartForward(ScopeTerminal, "tab-fwd", rule, true)
	occupied.Close()
	if err == nil || failed.Status != ForwardFailed || failed.BytesIn != 0 || failed.BytesOut != 0 {
		t.Fatalf("failed restart should have no traffic totals: %+v, %v", failed, err)
	}
	restarted, err := svc.StartForward(ScopeTerminal, "tab-fwd", rule, true)
	if err != nil {
		t.Fatalf("restart forward: %v", err)
	}
	if restarted.BytesIn != 0 || restarted.BytesOut != 0 {
		t.Fatalf("restarted forward inherited previous traffic: %+v", restarted)
	}
	exchange(restarted.ListenAddr)
	updated := rule
	updated.Name = "Updated echo"
	if err := svc.SetForwardRule(ScopeTerminal, "tab-fwd", updated, true); err != nil {
		t.Fatal(err)
	}
	if snap := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")[0]; snap.Status != ForwardStopped || snap.BytesIn != 0 || snap.BytesOut != 0 {
		t.Fatalf("edited forward retained old traffic: %+v", snap)
	}
	restarted, err = svc.StartForward(ScopeTerminal, "tab-fwd", updated, true)
	if err != nil {
		t.Fatal(err)
	}
	exchange(restarted.ListenAddr)
	if err := svc.SyncForwards(ScopeTerminal, "tab-fwd", []profile.ForwardRule{rule}, true); err != nil {
		t.Fatal(err)
	}
	if snap := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd")[0]; snap.Status != ForwardStopped || snap.BytesIn != 0 || snap.BytesOut != 0 {
		t.Fatalf("synced forward retained old traffic: %+v", snap)
	}
	if err := svc.StopForward(ScopeTerminal, "tab-fwd", "rule-1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveForward(ScopeTerminal, "tab-fwd", "rule-1"); err != nil {
		t.Fatalf("RemoveForward: %v", err)
	}
	if got := svc.ForwardSnapshots(ScopeTerminal, "tab-fwd"); len(got) != 0 {
		t.Fatalf("RemoveForward left %d forwards", len(got))
	}

	shell.Close()
}

func TestFTPSecretCacheEvictionAndActiveGatewayRejection(t *testing.T) {
	var promptCalls atomic.Int32
	pq := NewPromptQueue(nil)

	var lastPassword atomic.Value
	svc := New(Options{
		Prompter: pq,
		DialFTP: func(ctx context.Context, cfg fileclient.FTPConfig) (fileclient.Client, error) {
			lastPassword.Store(cfg.Password)
			fc := newFakeFileClient()
			return fc, nil
		},
	})
	defer svc.CloseAll()

	// Auto-answer prompts with "ftp-secret-1".
	stopUI := make(chan struct{})
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		for {
			select {
			case <-stopUI:
				return
			default:
			}
			for _, p := range pq.Pending() {
				if p.Auth != nil {
					promptCalls.Add(1)
					p.RespondAuth(AuthPromptReply{Accepted: true, Secret: "ftp-secret-1"})
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	defer func() {
		close(stopUI)
		<-uiDone
	}()

	ftpSpec := EndpointSpec{
		ProfileID: "ftp-1",
		Endpoint: profile.Endpoint{
			Config: profile.Config{
				ID:    "ftp-1",
				Auth:  "password",
				Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"},
			},
			Protocol: "ftp",
			Name:     "FTP",
			Host:     "127.0.0.1",
			Port:     2121,
			User:     "ftpuser",
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// First OpenFiles prompts once and caches ftpSecret inside Service.
	c1, err := svc.OpenFiles(ctx, ScopeTerminal, ftpSpec)
	if err != nil {
		t.Fatalf("first FTP OpenFiles: %v", err)
	}
	if promptCalls.Load() != 1 || lastPassword.Load() != "ftp-secret-1" {
		t.Fatalf("unexpected prompt count=%d pw=%v", promptCalls.Load(), lastPassword.Load())
	}

	// Second OpenFiles in same scope reuses cached secret without prompting again!
	c2, err := svc.OpenFiles(ctx, ScopeTerminal, ftpSpec)
	if err != nil {
		t.Fatalf("second FTP OpenFiles: %v", err)
	}
	if promptCalls.Load() != 1 {
		t.Fatalf("expected cached FTP secret reuse, got %d prompts", promptCalls.Load())
	}

	// ScopeAgent has its own isolated FTP secret cache and live client pool.
	cMCP, err := svc.OpenFiles(ctx, ScopeAgent, ftpSpec)
	if err != nil {
		t.Fatalf("MCP FTP OpenFiles: %v", err)
	}
	if promptCalls.Load() != 2 {
		t.Fatalf("ScopeAgent should not share ScopeTerminal ftpSecret cache: prompts=%d", promptCalls.Load())
	}
	if got := svc.RefCount(RefFilter{ProfileID: "ftp-1"}); got != 3 {
		t.Fatalf("RefCount(ftp-1) = %d, want 3", got)
	}

	// Closing ScopeTerminal closes c1 & c2 and wipes ScopeTerminal ftpSecret cache,
	// leaving ScopeAgent client cMCP alive!
	svc.CloseScope(ScopeTerminal)
	waitUntil(t, 2*time.Second, func() bool {
		return svc.RefCount(RefFilter{Scope: ScopeTerminal, ProfileID: "ftp-1"}) == 0
	}, "ScopeTerminal FTP clients did not close")
	select {
	case <-c1.Done():
	default:
		t.Fatal("c1 not closed on CloseScope(ScopeTerminal)")
	}
	select {
	case <-c2.Done():
	default:
		t.Fatal("c2 not closed on CloseScope(ScopeTerminal)")
	}
	select {
	case <-cMCP.Done():
		t.Fatal("ScopeAgent FTP client closed when ScopeTerminal closed")
	default:
	}

	// ClearCachedPassword forces a fresh prompt on ScopeAgent too.
	svc.ClearCachedPassword("ftp-1")
	cMCP2, err := svc.OpenFiles(ctx, ScopeAgent, ftpSpec)
	if err != nil {
		t.Fatalf("ScopeAgent FTP OpenFiles after ClearCachedPassword: %v", err)
	}
	if promptCalls.Load() != 3 {
		t.Fatalf("expected prompt after ClearCachedPassword, got %d", promptCalls.Load())
	}
	cMCP.Close()
	cMCP2.Close()

	// Active FTP through a gateway must be rejected with canonical errcode.
	activeSpec := ftpSpec
	activeSpec.Endpoint.Files = &profile.FileOptions{Encoding: "UTF-8", FTPMode: "active", FTPTLS: "none"}
	activeSpec.Route = []profile.GatewayHop{
		{
			ID:    "socks-1",
			Name:  "Proxy",
			Kind:  "socks5",
			SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080},
		},
	}
	_, err = svc.OpenFiles(ctx, ScopeTerminal, activeSpec)
	if !errcode.IsCode(err, "messageActiveFtpDoesNotSupportGatewaysSelectPassiveMode") {
		t.Fatalf("expected active FTP gateway rejection, got %v", err)
	}
}

func TestOnBackgroundOnForegroundAndCloseAll(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	svc := New(Options{HostKeys: newMemHostKeyStore(srv.hostPubKey)})

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	spec := makeSSHSpec("mobile-host", srv, "pw")
	spec.GroupID = "mobile-g1"
	sh, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}

	svc.OnBackground()
	if !svc.Snapshot().Backgrounded {
		t.Fatal("expected Snapshot.Backgrounded == true after OnBackground")
	}

	// Simulate OS dropping the socket while backgrounded.
	srv.killAll()
	waitUntil(t, 2*time.Second, func() bool {
		// Wait for underlying connection to notice EOF.
		select {
		case <-sh.Services().Connection().Done():
			return true
		default:
			return false
		}
	}, "connection did not observe killed server socket")

	svc.OnForeground()
	snap := svc.Snapshot()
	if snap.Backgrounded {
		t.Fatal("expected Snapshot.Backgrounded == false after OnForeground")
	}
	if len(snap.Groups) != 0 {
		t.Fatalf("OnForeground did not prune dead group: %+v", snap.Groups)
	}

	// CloseAll is idempotent and rejects subsequent opens cleanly.
	svc.CloseAll()
	svc.CloseAll()
	if _, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24}); !errors.Is(err, ErrServiceClosed) {
		t.Fatalf("OpenShell after CloseAll err = %v, want ErrServiceClosed", err)
	}
}

func TestDiagnosticsConnectionAndGatewayChain(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{
		password: "secret-password",
		onExec: func(cmd string) (string, string, int) {
			if cmd == "uname -snr" {
				return "Linux testbox 6.8.0\n", "", 0
			}
			return "__BURROW_HOST_FACTS_V1__\x00" +
				"hostname\x00testbox\x00" +
				"kernel\x006.8.0\x00" +
				"system\x00PRETTY_NAME=\"Ubuntu 24.04\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n\x00" +
				"arch\x00x86_64\x00", "", 0
		},
	})
	socksHost, socksPort := startTestSOCKS5Server(t, "proxyuser", "proxypass")

	secrets := newMemSecrets()
	secrets.gatewayPw["gw-socks"] = "proxypass"

	hostStore := newMemHostKeyStore()
	pq := NewPromptQueue(nil)
	svc := New(Options{
		Secrets:  secrets,
		HostKeys: hostStore,
		Prompter: pq,
		DialFTP: func(context.Context, fileclient.FTPConfig) (fileclient.Client, error) {
			return nil, errors.New("530 login incorrect for super-secret-pw")
		},
	})
	defer svc.CloseAll()

	// Auto-trust host key during diagnostics.
	stopUI := make(chan struct{})
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		for {
			select {
			case <-stopUI:
				return
			default:
			}
			for _, p := range pq.Pending() {
				if p.HostKey != nil {
					p.RespondHostKey(HostKeyDecision{Trusted: true})
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	defer func() {
		close(stopUI)
		<-uiDone
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// 1. TestGatewayChain across SOCKS5 -> SSH hop with live progress callback.
	route := []profile.GatewayHop{
		{
			ID:   "gw-socks",
			Name: "SOCKS",
			Kind: "socks5",
			SOCKS: &profile.SOCKSGateway{
				Address:          socksHost,
				Port:             socksPort,
				Username:         "proxyuser",
				PasswordSaved:    true,
				PasswordRevision: "r1",
			},
		},
		{
			ID:   "gw-ssh",
			Name: "SSH Jump",
			Kind: "ssh",
			SSH: &profile.Endpoint{
				Config: profile.Config{
					ID:               "jump-host",
					Auth:             "password",
					PasswordSaved:    true,
					PasswordRevision: "r1",
					SSH:              &profile.SSHOptions{KeepAlive: 30},
				},
				Name: "SSH Jump",
				Host: srv.host,
				Port: srv.port,
				User: "tester",
			},
		},
	}
	secrets.sessionPw["jump-host"] = "secret-password"

	var progressMu sync.Mutex
	var progressEvents []GatewayTestProgress
	gwRes := svc.TestGatewayChain(ctx, route, func(p GatewayTestProgress) {
		progressMu.Lock()
		progressEvents = append(progressEvents, p)
		progressMu.Unlock()
	})
	if gwRes.Err != nil {
		t.Fatalf("TestGatewayChain failed: %v (detail=%s)", gwRes.Err, gwRes.Detail.String())
	}
	if gwRes.ProvenHops != 2 || gwRes.TotalHops != 2 || !gwRes.NewHost || gwRes.Fingerprint == "" {
		t.Fatalf("unexpected GatewayTestResult: %+v", gwRes)
	}
	progressMu.Lock()
	numEvents := len(progressEvents)
	progressMu.Unlock()
	if numEvents == 0 {
		t.Fatal("expected GatewayTestProgress callbacks")
	}

	// 2. TestConnection on FTP redacts secret from error detail and classifies auth error.
	ftpPw := "super-secret-pw"
	ftpRes := svc.TestConnection(ctx, EndpointSpec{
		ProfileID:    "ftp-err",
		TempPassword: &ftpPw,
		Endpoint: profile.Endpoint{
			Config: profile.Config{
				ID:    "ftp-err",
				Auth:  "password",
				Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"},
			},
			Protocol: "ftp",
			Name:     "FTP Err",
			Host:     "127.0.0.1",
			Port:     2121,
			User:     "tester",
		},
	})
	if ftpRes.Err == nil {
		t.Fatal("expected FTP test failure")
	}
	if ftpRes.Summary.Code != "messageAuthenticationFailed" {
		t.Fatalf("FTP error summary code = %q, want messageAuthenticationFailed", ftpRes.Summary.Code)
	}
	if strings.Contains(ftpRes.Detail.String(), "super-secret-pw") {
		t.Fatalf("FTP test error detail leaked password: %q", ftpRes.Detail.String())
	}

	// 3. ClassifyConnectionError covers RevokedError (ported from desktop/status_test.go).
	revokedErr := fmt.Errorf("authenticate SSH: %w", &knownhosts.RevokedError{})
	if got := ClassifyConnectionError(revokedErr); got != "messageRevoked" {
		t.Fatalf("ClassifyConnectionError(RevokedError) = %q, want messageRevoked", got)
	}

	// 4. TestConnection on SSH succeeds and collects HostFacts.
	sshRes := svc.TestConnection(ctx, makeSSHSpec("ssh-probe", srv, "secret-password"))
	if sshRes.Err != nil {
		t.Fatalf("TestConnection(SSH) failed: %v", sshRes.Err)
	}
	if sshRes.HostFacts == nil || sshRes.HostFacts.Hostname != "testbox" || sshRes.HostFactsKey == "" {
		t.Fatalf("unexpected SSH HostFacts: %+v (err=%v)", sshRes.HostFacts, sshRes.HostFactsErr)
	}
}

func TestReconnectGroupAndHostFactsCollection(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{
		password: "pw",
		onExec: func(cmd string) (string, string, int) {
			if cmd == "uname -snr" {
				return "Linux prod-node 6.8.0\n", "", 0
			}
			return "__BURROW_HOST_FACTS_V1__\x00" +
				"hostname\x00prod-node\x00" +
				"kernel\x006.8.0\x00" +
				"system\x00PRETTY_NAME=\"Debian 12\"\nID=debian\nVERSION_ID=\"12\"\n\x00" +
				"arch\x00arm64\x00", "", 0
		},
	})

	factsCh := make(chan string, 1)
	svc := New(Options{
		HostKeys: newMemHostKeyStore(srv.hostPubKey),
		OnHostFacts: func(key string, _ hostinfo.Facts) {
			select {
			case factsCh <- key:
			default:
			}
		},
	})
	defer svc.CloseAll()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	spec := makeSSHSpec("facts-host", srv, "pw")
	g1, err := svc.ReconnectGroup(ctx, ScopeTerminal, "", spec)
	if err != nil || g1 == "" {
		t.Fatalf("initial ReconnectGroup: id=%q err=%v", g1, err)
	}
	// Same plan must reuse the existing GroupID.
	g1Again, err := svc.ReconnectGroup(ctx, ScopeTerminal, g1, spec)
	if err != nil || g1Again != g1 {
		t.Fatalf("ReconnectGroup(same plan) = %q, want %q (err=%v)", g1Again, g1, err)
	}
	// Changed plan must allocate a fresh GroupID so sibling panes keep theirs.
	changedSpec := spec
	changedSpec.Endpoint.User = "other-user"
	g2, err := svc.ReconnectGroup(ctx, ScopeTerminal, g1, changedSpec)
	if err != nil || g2 == "" || g2 == g1 {
		t.Fatalf("ReconnectGroup(changed plan) = %q, want new id != %q (err=%v)", g2, g1, err)
	}

	// Open shell on g1 and collect host facts asynchronously.
	spec.GroupID = g1
	sh, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer sh.Close()

	svc.CollectHostFacts(ScopeTerminal, g1)
	wantKey, err := HostFactsKey(spec)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case gotKey := <-factsCh:
		if gotKey != wantKey {
			t.Fatalf("OnHostFacts key = %q, want %q", gotKey, wantKey)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OnHostFacts callback did not fire")
	}
	snap := svc.Snapshot()
	found := false
	for _, gs := range snap.Groups {
		if gs.ID == g1 && gs.Facts != nil && gs.Facts.Hostname == "prod-node" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Snapshot did not publish collected HostFacts: %+v", snap.Groups)
	}
}

func TestExecPublishesResultBeforeIdleGroupCleanup(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	spec := makeSSHSpec("exec-result", srv, "pw")
	spec.GroupID = "unshared"
	release := make(chan struct{})
	var svc *Service
	svc = New(Options{
		HostKeys: newMemHostKeyStore(srv.hostPubKey),
		OnDirty: func() {
			if srv.execCount.Load() == 0 {
				return
			}
			group, ok := svc.GroupSnapshot(ScopeAgent, spec.GroupID)
			if !ok || group.ActiveExecs == 0 {
				// Hold cleanup notifications after the last command finishes.
				<-release
			}
		},
	})
	defer svc.CloseAll()
	defer close(release)

	result := make(chan error, 1)
	go func() {
		out, err := svc.Exec(t.Context(), ScopeAgent, spec, "whoami", nil)
		if err == nil && (string(out.Stdout) != "out:whoami" || out.ExitCode == nil || *out.ExitCode != 0) {
			err = fmt.Errorf("unexpected command result: %+v", out)
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("completed command did not return its result while cleanup notifications were pending")
	}
}

func TestConcurrentAcquireExecOpenFilesSnapshotRace(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	svc := New(Options{
		HostKeys: newMemHostKeyStore(srv.hostPubKey),
		OpenSFTP: func(ctx context.Context, conn *sshclient.Connection, _ fileclient.SFTPOptions) (fileclient.Client, error) {
			rel, err := conn.Retain()
			if err != nil {
				return nil, err
			}
			fc := newFakeFileClient()
			fc.onClose = rel
			return fc, nil
		},
	})

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	specTerm := makeSSHSpec("race-host", srv, "pw")
	specTerm.GroupID = "shared-term"
	specMCP := makeSSHSpec("race-host", srv, "pw")

	// Anchor one shell in ScopeTerminal so the group remains active across concurrent readers.
	anchor, err := svc.OpenShell(ctx, ScopeTerminal, specTerm, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("anchor OpenShell: %v", err)
	}

	var wg sync.WaitGroup
	// Concurrent Exec callers across both scopes.
	for i := range 8 {
		i := i
		wg.Go(func() {
			sc := ScopeTerminal
			sp := specTerm
			if i%2 == 1 {
				sc = ScopeAgent
				sp = specMCP
			}
			for j := range 5 {
				res, err := svc.Exec(ctx, sc, sp, fmt.Sprintf("cmd-%d-%d", i, j), func(bool, []byte) {})
				if err != nil {
					t.Errorf("Exec(%s): %v", sc, err)
					return
				}
				if !strings.HasPrefix(string(res.Stdout), "out:cmd-") {
					t.Errorf("unexpected stdout: %q", res.Stdout)
				}
			}
		})
	}
	// Concurrent SFTP OpenFiles across both scopes.
	for i := range 6 {
		i := i
		wg.Go(func() {
			sc := ScopeTerminal
			sp := specTerm
			if i%2 == 1 {
				sc = ScopeAgent
				sp = specMCP
			}
			c, err := svc.OpenFiles(ctx, sc, sp)
			if err != nil {
				t.Errorf("OpenFiles(%s): %v", sc, err)
				return
			}
			_, _ = c.InitialPath(ctx)
			c.Close()
		})
	}
	// Concurrent Snapshot / RefCount / Latency / HostFacts / Lifecycle readers & mutators.
	wg.Go(func() {
		var prevRev uint64
		for range 40 {
			snap := svc.Snapshot()
			if snap.Rev < prevRev {
				t.Errorf("non-monotonic Snapshot.Rev: %d < %d", snap.Rev, prevRev)
			}
			prevRev = snap.Rev
			// Mutate returned snapshot maps/slices to verify deep-copy immutability.
			snap.ActiveGatewayUses["mutated"] = 999
			snap.ActiveKeyUses["mutated"] = 999
			if len(snap.Groups) > 0 {
				snap.Groups[0].ProfileID = "mutated"
			}
			_ = svc.RefCount(RefFilter{ProfileID: "race-host"})
			svc.SampleLatency(ScopeTerminal, "shared-term")
			svc.CollectHostFacts(ScopeTerminal, "shared-term")
			time.Sleep(2 * time.Millisecond)
		}
	})

	wg.Wait()
	anchor.Close()
	svc.CloseAll()

	// Verify immutability: mutations on earlier snapshots never leaked into service state.
	finalSnap := svc.Snapshot()
	if _, leaked := finalSnap.ActiveGatewayUses["mutated"]; leaked {
		t.Fatal("snapshot mutation leaked into gatewayPool uses")
	}
	if svc.RefCount(RefFilter{}) != 0 {
		t.Fatalf("expected 0 refs after CloseAll, got %d", svc.RefCount(RefFilter{}))
	}
}

type staticAuthPrompter string

func (p staticAuthPrompter) PromptAuth(context.Context, AuthPromptRequest) (AuthPromptReply, error) {
	return AuthPromptReply{Accepted: true, Secret: string(p)}, nil
}

func (staticAuthPrompter) PromptHostKey(context.Context, HostKeyPromptRequest) (HostKeyDecision, error) {
	return HostKeyDecision{Trusted: true}, nil
}

func TestGroupSnapshotHasCachedFTPPasswordAndSetForwardRule(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	svc := New(Options{
		HostKeys: newMemHostKeyStore(srv.hostPubKey),
		DialFTP: func(context.Context, fileclient.FTPConfig) (fileclient.Client, error) {
			return newFakeFileClient(), nil
		},
		Prompter: staticAuthPrompter("ftp-cached-secret"),
	})
	defer svc.CloseAll()

	// 1. GroupSnapshot O(1) lookup + SetForwardRule in-place rule update.
	if _, ok := svc.GroupSnapshot(ScopeTerminal, "missing"); ok {
		t.Fatal("GroupSnapshot unexpectedly found missing group")
	}
	spec := makeSSHSpec("fwd-host", srv, "pw")
	spec.GroupID = "g-snap"
	sh, err := svc.OpenShell(ctx, ScopeTerminal, spec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer sh.Close()

	snap, ok := svc.GroupSnapshot(ScopeTerminal, "g-snap")
	if !ok || snap.ID != "g-snap" || snap.ProfileID != "fwd-host" || !snap.Connected {
		t.Fatalf("GroupSnapshot = (%+v, %v)", snap, ok)
	}

	rule := profile.ForwardRule{ID: "f1", LocalPort: 18080, TargetHost: "127.0.0.1", TargetPort: 8080}
	if err := svc.SetForwardRule(ScopeTerminal, "g-snap", rule, true); err != nil {
		t.Fatalf("SetForwardRule: %v", err)
	}
	fwds := svc.ForwardSnapshots(ScopeTerminal, "g-snap")
	if len(fwds) != 1 || fwds[0].Rule.ID != "f1" || fwds[0].Rule.TargetPort != 8080 || fwds[0].Status != ForwardStopped {
		t.Fatalf("ForwardSnapshots after SetForwardRule = %+v", fwds)
	}

	// 2. HasCachedFTPPassword transitions from false to true after interactive FTP open.
	ftpSpec := EndpointSpec{
		ProfileID: "ftp-cache",
		Endpoint: profile.Endpoint{
			Config:   profile.Config{ID: "ftp-cache", Auth: "password"},
			Name:     "FTP",
			Protocol: "ftp",
			Host:     "127.0.0.1",
			Port:     21,
			User:     "bob",
		},
	}
	if svc.HasCachedFTPPassword(ScopeTerminal, ftpSpec) {
		t.Fatal("expected HasCachedFTPPassword=false before opening FTP")
	}
	fc, err := svc.OpenFiles(ctx, ScopeTerminal, ftpSpec)
	if err != nil {
		t.Fatalf("OpenFiles(FTP): %v", err)
	}
	_ = fc.Close()
	if !svc.HasCachedFTPPassword(ScopeTerminal, ftpSpec) {
		t.Fatal("expected HasCachedFTPPassword=true after opening FTP with interactive prompt")
	}
	if svc.HasCachedFTPPassword(ScopeAgent, ftpSpec) {
		t.Fatal("ScopeTerminal FTP password cache leaked into ScopeAgent")
	}

	// 3. Group-scoped FTP passwords stay isolated across tabs and clear on CloseGroup.
	tabA := ftpSpec
	tabA.GroupID = "tab-a"
	tabB := ftpSpec
	tabB.GroupID = "tab-b"
	fcA, err := svc.OpenFiles(ctx, ScopeTerminal, tabA)
	if err != nil {
		t.Fatalf("OpenFiles(FTP tab-a): %v", err)
	}
	_ = fcA.Close()
	if !svc.HasCachedFTPPassword(ScopeTerminal, tabA) {
		t.Fatal("expected tab-a FTP password to be cached")
	}
	if svc.HasCachedFTPPassword(ScopeTerminal, tabB) {
		t.Fatal("tab-a unsaved FTP password leaked into tab-b")
	}
	svc.CloseGroup(ScopeTerminal, "tab-a")
	if svc.HasCachedFTPPassword(ScopeTerminal, tabA) {
		t.Fatal("CloseGroup did not evict tab-a cached FTP password")
	}
}

func TestHostFactsKeyConsistencyAndHasGatewayRefForProfile(t *testing.T) {
	// 1. Mixed SSH -> SOCKS5 route produces identical canonical key in profile and conn.
	jumpEP := profile.Endpoint{
		Config: profile.Config{ID: "jump-1", Auth: "password"},
		Name:   "jump", Host: "10.0.0.1", Port: 22, User: "ops",
	}
	targetEP := profile.Endpoint{
		Config: profile.Config{ID: "target-1", Auth: "password"},
		Name:   "target", Host: "10.0.0.2", Port: 22, User: "app",
	}
	route := []profile.GatewayHop{
		{ID: "gw-ssh", Name: "ssh-hop", Kind: "ssh", SSH: &jumpEP},
		{ID: "gw-socks", Name: "socks-hop", Kind: "socks5", SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080}},
	}
	connKey, err := HostFactsKey(EndpointSpec{ProfileID: targetEP.ID, Endpoint: targetEP, Route: route})
	if err != nil {
		t.Fatalf("conn.HostFactsKey: %v", err)
	}
	if want := profile.HostFactsKey(route, targetEP); connKey != want {
		t.Fatalf("conn.HostFactsKey = %q, want profile.HostFactsKey = %q", connKey, want)
	}

	// 2. HasGatewayRefForProfile distinguishes direct target connections from jump-hop consumers.
	srv := startTestSSHServer(t, sshServerOpts{password: "pw"})
	svc := New(Options{
		HostKeys: newMemHostKeyStore(srv.hostPubKey),
		Prompter: staticAuthPrompter("pw"),
	})
	defer svc.CloseAll()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	directSpec := makeSSHSpec("bastion-1", srv, "pw")
	sh, err := svc.OpenShell(ctx, ScopeTerminal, directSpec, PTYOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("direct OpenShell: %v", err)
	}
	defer sh.Close()

	if svc.HasGatewayRefForProfile("bastion-1") {
		t.Fatal("HasGatewayRefForProfile returned true for direct target shell")
	}

	hopEP := directSpec.Endpoint
	hopRoute := []profile.GatewayHop{{ID: "gw-bastion", Name: "bastion", Kind: "ssh", SSH: &hopEP}}
	_, release, err := svc.AcquireGatewayDialer(ctx, ScopeTerminal, hopRoute, "")
	if err != nil {
		t.Fatalf("AcquireGatewayDialer: %v", err)
	}
	if !svc.HasGatewayRefForProfile("bastion-1") {
		release()
		t.Fatal("HasGatewayRefForProfile returned false while standalone route used bastion-1 as jump hop")
	}
	release()
	if svc.HasGatewayRefForProfile("bastion-1") {
		t.Fatal("HasGatewayRefForProfile stayed true after releasing standalone route")
	}
}
