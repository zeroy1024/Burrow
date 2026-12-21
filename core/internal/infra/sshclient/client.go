package sshclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/internal/infra/netstats"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	dialChannelConcurrency    = 32
	forwardChannelConcurrency = 24
	execChannelConcurrency    = 8

	maxKeyboardInteractiveChallenges   = 32
	maxKeyboardInteractivePerPacket    = 16
	maxKeyboardInteractiveTotalPrompts = 32
	maxKeyboardInteractiveTextBytes    = 4 * 1024
)

var (
	ErrClosed         = errors.New("SSH connection is closed")
	ErrChannelPending = errors.New("an SSH channel is still being created")
)

// Config describes one authenticated connection. Credentials are not retained after Dial.
type Config struct {
	Host              string
	Port              int
	User              string
	Auth              string // "agent", "password", or "key"
	Password          string
	KeyPath           string
	Passphrase        string
	Signer            ssh.Signer
	HostKey           ssh.HostKeyCallback
	HostKeySetup      func(context.Context) ssh.HostKeyCallback
	HostKeyAlgorithms []string
	// LegacyAlgorithms opts into legacy SSH algorithms (including SHA-1/DSA)
	// for older servers. False negotiates only ssh.SupportedAlgorithms().
	LegacyAlgorithms bool
	// SetupTimeout bounds authentication and underlying TCP/tunnel creation.
	// Zero uses two minutes; it does not limit an established connection.
	SetupTimeout        time.Duration
	KeyboardInteractive ssh.KeyboardInteractiveChallenge
	// DialContext opens the underlying connection, such as through a jump host.
	// Nil uses a TCP dialer with a 20-second timeout.
	DialContext func(context.Context, string, string) (net.Conn, error)
	// KeepAlive configures idle time and probe spacing on an accessible TCP
	// socket, with three failed probes. Zero disables TCP keepalive. A tunneled
	// connection leaves its carrier's keepalive policy with that carrier.
	KeepAlive time.Duration
	// HealthCheck opts into SSH requests after this much receive inactivity.
	// Zero disables them; three idle intervals without data end the transport.
	HealthCheck time.Duration
}

// Connection owns a transport. Each channel or temporary Retain holds a lease;
// once ownership has begun, releasing the final lease closes the transport.
type Connection struct {
	client       *ssh.Client
	raw          net.Conn
	ctx          context.Context
	stopCancel   func() bool
	mu           sync.Mutex
	leases       map[*lease]struct{}
	started      bool
	opening      bool
	openingDone  chan struct{}
	userOpens    int
	monitor      *monitorChannel
	dialSlots    chan struct{}
	forwardSlots chan struct{}
	forwardConns chan struct{} // charged until the SSH channel closes
	execSlots    chan struct{}
	closed       bool
	localClose   bool
	workers      sync.WaitGroup
	done         chan struct{}
	waitErr      error
	failureErr   error
	closeOnce    sync.Once
	closeErr     error
	tcp          *net.TCPConn // only a direct connection to the SSH endpoint
	activity     *activityConn
}

// User returns the username authenticated on this SSH transport.
func (c *Connection) User() string { return c.client.User() }

type lease struct {
	owner *Connection
	done  chan struct{}
	once  sync.Once
	abort func() // read and set under owner.mu
}

// Dial only authenticates. The caller must Close an unused connection; an
// initial zero-lease connection remains open until its first consumer starts.
func Dial(ctx context.Context, cfg Config) (*Connection, error) {
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.User) == "" {
		return nil, errors.New("SSH host and user must not be empty")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("SSH port must be between 1 and 65535")
	}
	if cfg.HostKey == nil && cfg.HostKeySetup == nil {
		return nil, errors.New("SSH host key verification is required")
	}
	if cfg.KeepAlive < 0 {
		return nil, errors.New("TCP keepalive interval must not be negative")
	}
	if cfg.HealthCheck < 0 {
		return nil, errors.New("SSH health-check interval must not be negative")
	}
	if cfg.SetupTimeout < 0 {
		return nil, errors.New("SSH setup timeout must not be negative")
	}
	timeout := cfg.SetupTimeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, timeout)
	defer cancelSetup()
	auth, agentConn, err := authentication(setupCtx, cfg)
	if err != nil {
		return nil, err
	}
	if agentConn != nil {
		defer agentConn.Close()
		stopAgent := context.AfterFunc(setupCtx, func() { agentConn.Close() })
		defer stopAgent()
	}
	address := net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(cfg.Port))
	dial := cfg.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 20 * time.Second}).DialContext
	}
	raw, err := dial(setupCtx, "tcp", address)
	if err != nil {
		if setupCtx.Err() != nil {
			return nil, fmt.Errorf("connect SSH: %w", setupCtx.Err())
		}
		return nil, fmt.Errorf("connect SSH: %w", err)
	}
	stopCancel := context.AfterFunc(ctx, func() { raw.Close() })
	success := false
	defer func() {
		if !success {
			stopCancel()
			raw.Close()
		}
	}()
	var tcp *net.TCPConn
	if socket, ok := raw.(*net.TCPConn); ok {
		if err := socket.SetKeepAliveConfig(net.KeepAliveConfig{
			Enable: cfg.KeepAlive > 0, Idle: cfg.KeepAlive, Interval: cfg.KeepAlive, Count: 3,
		}); err != nil {
			return nil, fmt.Errorf("configure TCP keepalive: %w", err)
		}
		// A custom dialer may return a TCP socket to a SOCKS proxy. Its RTT
		// does not describe the SSH endpoint, even though its type is TCPConn.
		if cfg.DialContext == nil {
			tcp = socket
		}
	}
	handshakeConn := raw
	var activity *activityConn
	if cfg.HealthCheck > 0 {
		activity = &activityConn{Conn: raw, started: time.Now()}
		handshakeConn = activity
	}
	// A jump-host channel has no socket deadline of its own. Closing only this
	// raw connection bounds setup without changing a shared parent's deadline.
	stopSetup := context.AfterFunc(setupCtx, func() { raw.Close() })
	defer stopSetup()
	methods := []ssh.AuthMethod{auth}
	if cfg.KeyboardInteractive != nil {
		methods = append(methods, ssh.KeyboardInteractive(wrapKeyboardInteractive(cfg.KeyboardInteractive)))
	}
	hostKey := cfg.HostKey
	if cfg.HostKeySetup != nil {
		hostKey = cfg.HostKeySetup(setupCtx)
	}
	if hostKey == nil {
		return nil, errors.New("SSH host key verification is required")
	}
	verifyHostKey := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := setupCtx.Err(); err != nil {
			return err
		}
		if err := hostKey(hostname, remote, key); err != nil {
			return err
		}
		return setupCtx.Err()
	}
	clientCfg := &ssh.ClientConfig{
		User:              cfg.User,
		Auth:              methods,
		HostKeyCallback:   verifyHostKey,
		HostKeyAlgorithms: hostKeyAlgorithmsForDial(cfg.HostKeyAlgorithms, cfg.LegacyAlgorithms),
	}
	applyTransportAlgorithms(&clientCfg.Config, cfg.LegacyAlgorithms)
	transport, channels, requests, err := ssh.NewClientConn(handshakeConn, address, clientCfg)
	if err != nil {
		if setupCtx.Err() != nil {
			return nil, fmt.Errorf("authenticate SSH: %w", setupCtx.Err())
		}
		return nil, fmt.Errorf("authenticate SSH: %w", err)
	}
	if !stopSetup() {
		return nil, fmt.Errorf("authenticate SSH: %w", setupCtx.Err())
	}
	c := &Connection{
		client: ssh.NewClient(transport, channels, requests), raw: raw, ctx: ctx,
		stopCancel: stopCancel, leases: make(map[*lease]struct{}), done: make(chan struct{}),
		dialSlots:    make(chan struct{}, dialChannelConcurrency),
		forwardSlots: make(chan struct{}, forwardChannelConcurrency),
		forwardConns: make(chan struct{}, maxTransportForwardChannels),
		execSlots:    make(chan struct{}, execChannelConcurrency),
		tcp:          tcp, activity: activity,
	}
	if cfg.HealthCheck > 0 {
		c.workers.Go(func() { c.healthCheck(cfg.HealthCheck) })
	}
	go c.watch()
	success = true
	return c, nil
}

// Retain protects an intent while its owner schedules a channel-opening worker.
// Its release is idempotent and must be called on success, failure, or cancellation.
func (c *Connection) Retain() (func(), error) {
	l, err := c.retainLease()
	if err != nil {
		return nil, err
	}
	return func() { l.release(false) }, nil
}

func (c *Connection) retainLease() (*lease, error) {
	c.mu.Lock()
	if c.closed || c.ctx.Err() != nil {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	l := c.addLeaseLocked()
	c.mu.Unlock()
	return l, nil
}

func (c *Connection) addLeaseLocked() *lease {
	l := &lease{owner: c, done: make(chan struct{})}
	c.leases[l], c.started = struct{}{}, true
	return l
}

func (c *Connection) beginOpen(ctx context.Context) (*lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ctx.Err() != nil {
		return nil, ErrClosed
	}
	if c.opening {
		return nil, ErrChannelPending
	}
	l := c.addLeaseLocked()
	c.opening = true
	c.openingDone = make(chan struct{})
	// Register workers before transport completion can make Wait return.
	c.workers.Add(2)
	go func() {
		defer c.workers.Done()
		select {
		case <-ctx.Done():
			l.release(true)
		case <-l.done:
		}
	}()
	return l, nil
}

func (c *Connection) endOpen() {
	c.mu.Lock()
	c.opening = false
	close(c.openingDone)
	c.openingDone = nil
	c.mu.Unlock()
}

// acquireSlot reserves one slot from a bounded channel-open semaphore and
// attaches a lease bound to ctx cancellation.
func (c *Connection) acquireSlot(ctx context.Context, slots chan struct{}) (*lease, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	retainRelease, err := c.Retain()
	if err != nil {
		return nil, nil, err
	}
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		retainRelease()
		return nil, nil, ctx.Err()
	case <-c.done:
		retainRelease()
		return nil, nil, ErrClosed
	}
	releaseSlot := sync.OnceFunc(func() { <-slots })
	c.mu.Lock()
	if c.closed || c.ctx.Err() != nil {
		c.mu.Unlock()
		releaseSlot()
		retainRelease()
		return nil, nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		releaseSlot()
		retainRelease()
		return nil, nil, err
	}
	l := c.addLeaseLocked()
	// Register workers before transport completion can make Wait return.
	c.workers.Add(2)
	c.mu.Unlock()
	retainRelease()
	go func() {
		defer c.workers.Done()
		select {
		case <-ctx.Done():
			l.release(true)
		case <-l.done:
		}
	}()
	return l, releaseSlot, nil
}

func wrapKeyboardInteractive(challenge ssh.KeyboardInteractiveChallenge) ssh.KeyboardInteractiveChallenge {
	var mu sync.Mutex
	var challenges, totalPrompts int
	return func(user, instruction string, questions []string, echoes []bool) ([]string, error) {
		mu.Lock()
		challenges++
		if challenges > maxKeyboardInteractiveChallenges {
			mu.Unlock()
			return nil, errors.New("SSH keyboard-interactive authentication exceeded challenge limit")
		}
		if len(questions) > maxKeyboardInteractivePerPacket {
			mu.Unlock()
			return nil, errors.New("SSH keyboard-interactive authentication sent too many prompts")
		}
		totalPrompts += len(questions)
		if totalPrompts > maxKeyboardInteractiveTotalPrompts {
			mu.Unlock()
			return nil, errors.New("SSH keyboard-interactive authentication exceeded total prompt limit")
		}
		mu.Unlock()
		instruction = truncateUTF8(instruction, maxKeyboardInteractiveTextBytes)
		bounded := make([]string, len(questions))
		for i, q := range questions {
			bounded[i] = truncateUTF8(q, maxKeyboardInteractiveTextBytes)
		}
		answers, err := challenge(user, instruction, bounded, echoes)
		if err != nil {
			clear(answers)
			return nil, err
		}
		return answers, nil
	}
}

func truncateUTF8(s string, maxBytes int) string {
	s = sanitizePromptText(s)
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && maxBytes-n < utf8.UTFMax && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func sanitizePromptText(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WaitChannelReady waits for the current channel creation to finish. It does
// not reserve the next slot; callers that schedule several intents serialize them.
func (c *Connection) WaitChannelReady(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed || c.ctx.Err() != nil {
		c.mu.Unlock()
		return ErrClosed
	}
	done := c.openingDone
	c.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	case <-done:
		c.mu.Lock()
		closed := c.closed || c.ctx.Err() != nil
		c.mu.Unlock()
		if closed {
			return ErrClosed
		}
		return nil
	}
}

func (l *lease) bind(abort func()) bool {
	c := l.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.leases[l]; !ok || c.closed {
		return false
	}
	l.abort = abort
	return true
}

func (l *lease) bindWorker(abort func()) bool {
	c := l.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.leases[l]; !ok || c.closed {
		return false
	}
	l.abort = abort
	// Register the worker while c.mu guarantees c.closed is false so Wait()
	// cannot race with a 0->1 WaitGroup.Add.
	c.workers.Add(1)
	return true
}

func (l *lease) release(abort bool) {
	l.once.Do(func() {
		c := l.owner
		c.mu.Lock()
		delete(c.leases, l)
		cleanup := l.abort
		last := c.started && len(c.leases) == 0 && !c.closed
		if last {
			c.closed = true
		}
		c.mu.Unlock()
		close(l.done)
		if abort && cleanup != nil {
			cleanup()
		}
		if last {
			c.Close()
		}
	})
}

func (c *Connection) snapshotLeasesLocked() []*lease {
	leases := make([]*lease, 0, len(c.leases))
	for l := range c.leases {
		leases = append(leases, l)
	}
	return leases
}

func (c *Connection) watch() {
	err := c.client.Wait()
	c.mu.Lock()
	c.closed = true
	if c.ctx.Err() != nil {
		err = c.ctx.Err()
	} else if c.failureErr != nil {
		err = c.failureErr
	} else if c.localClose {
		err = nil
	}
	c.waitErr = err
	leases := c.snapshotLeasesLocked()
	c.mu.Unlock()
	c.stopCancel()
	for _, l := range leases {
		l.release(true)
	}
	close(c.done)
}

func (c *Connection) failTransport(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.failureErr = err
	c.mu.Unlock()
	c.Close()
}

// Done closes when the transport has ended. Wait also joins channel workers.
func (c *Connection) Done() <-chan struct{} { return c.done }

// ServerVersion is the identification string the server sent, such as
// "SSH-2.0-OpenSSH_for_Windows_9.5". Servers choose it freely.
func (c *Connection) ServerVersion() string { return string(c.client.ServerVersion()) }

func (c *Connection) Wait() error {
	<-c.done
	c.workers.Wait()
	return c.waitErr
}

// Close stops the entire transport. Child handles use their own Close instead.
func (c *Connection) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed, c.localClose = true, true
		leases := c.snapshotLeasesLocked()
		c.mu.Unlock()
		c.stopCancel()
		c.closeErr = c.raw.Close()
		if errors.Is(c.closeErr, net.ErrClosed) {
			c.closeErr = nil
		}
		for _, l := range leases {
			l.release(true)
		}
	})
	return c.closeErr
}

func authentication(ctx context.Context, cfg Config) (ssh.AuthMethod, net.Conn, error) {
	switch cfg.Auth {
	case "password":
		return ssh.Password(cfg.Password), nil, nil
	case "key":
		if cfg.Signer != nil {
			signer, err := restrictUserAuthSigner(cfg.Signer, cfg.LegacyAlgorithms)
			if err != nil {
				return nil, nil, err
			}
			return ssh.PublicKeys(signer), nil, nil
		}
		keyPath := cfg.KeyPath
		if strings.HasPrefix(keyPath, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, nil, fmt.Errorf("locate SSH key directory: %w", err)
			}
			keyPath = filepath.Join(home, keyPath[2:])
		}
		if keyPath == "" {
			return nil, nil, errors.New("SSH private key path is required")
		}
		const maxPrivateKeyBytes = 1 << 20
		file, err := os.Open(keyPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read SSH private key: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(file, maxPrivateKeyBytes+1))
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			clear(data)
			return nil, nil, fmt.Errorf("read SSH private key: %w", err)
		}
		defer clear(data)
		if len(data) > maxPrivateKeyBytes {
			return nil, nil, fmt.Errorf("read SSH private key: file exceeds %d bytes", maxPrivateKeyBytes)
		}
		var signer ssh.Signer
		if cfg.Passphrase == "" {
			signer, err = ssh.ParsePrivateKey(data)
		} else {
			passphrase := []byte(cfg.Passphrase)
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, passphrase)
			clear(passphrase)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		signer, err = restrictUserAuthSigner(signer, cfg.LegacyAlgorithms)
		if err != nil {
			return nil, nil, err
		}
		return ssh.PublicKeys(signer), nil, nil
	case "agent":
		conn, err := DialAgent(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("connect SSH agent: %w", err)
		}
		if err := conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			conn.Close()
			return nil, nil, fmt.Errorf("set SSH agent deadline: %w", err)
		}
		agentClient := agent.NewClient(conn)
		return ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			signers, err := agentClient.Signers()
			if err != nil || cfg.LegacyAlgorithms {
				return signers, err
			}
			filtered := make([]ssh.Signer, 0, len(signers))
			var firstErr error
			for _, s := range signers {
				restricted, rerr := restrictUserAuthSigner(s, false)
				if rerr != nil {
					if firstErr == nil {
						firstErr = rerr
					}
					continue
				}
				filtered = append(filtered, restricted)
			}
			if len(filtered) == 0 && firstErr != nil {
				return nil, firstErr
			}
			return filtered, nil
		}), conn, nil
	default:
		return nil, nil, fmt.Errorf("unsupported SSH authentication method %q", cfg.Auth)
	}
}

func underlyingPublicKeyAlgorithm(pub ssh.PublicKey) string {
	if cert, ok := pub.(*ssh.Certificate); ok && cert.Key != nil {
		return cert.Key.Type()
	}
	// agent.NewClient(conn).Signers() returns *agent.Key rather than
	// *ssh.Certificate; parse the wire blob so modern certificates in ssh-agent
	// resolve to their underlying key algorithm (e.g. ssh-ed25519, ssh-rsa).
	if parsed, err := ssh.ParsePublicKey(pub.Marshal()); err == nil {
		if cert, ok := parsed.(*ssh.Certificate); ok && cert.Key != nil {
			return cert.Key.Type()
		}
	}
	return pub.Type()
}

func restrictUserAuthSigner(signer ssh.Signer, allowLegacy bool) (ssh.Signer, error) {
	if signer == nil || allowLegacy {
		return signer, nil
	}
	pub := signer.PublicKey()
	keyType := pub.Type()
	underlying := underlyingPublicKeyAlgorithm(pub)
	supported := ssh.SupportedAlgorithms().PublicKeyAuths
	var candidates []string
	if underlying == ssh.KeyAlgoRSA {
		for _, algo := range []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512} {
			if slices.Contains(supported, algo) {
				candidates = append(candidates, algo)
			}
		}
	} else if slices.Contains(supported, underlying) {
		candidates = []string{underlying}
	}
	if mas, ok := signer.(ssh.MultiAlgorithmSigner); ok {
		signerAlgos := mas.Algorithms()
		candidates = slices.DeleteFunc(candidates, func(algo string) bool {
			return !slices.Contains(signerAlgos, algo)
		})
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("SSH public key algorithm %q requires legacy SSH algorithms", keyType)
	}
	if as, ok := signer.(ssh.AlgorithmSigner); ok {
		return ssh.NewSignerWithAlgorithms(as, candidates)
	}
	// A signer without AlgorithmSigner signs only with its key format; reject
	// formats outside SupportedAlgorithms().PublicKeyAuths (including SHA-1 RSA).
	if !slices.Contains(supported, underlying) {
		return nil, fmt.Errorf("SSH public key algorithm %q requires legacy SSH algorithms", keyType)
	}
	return signer, nil
}

// HostKeyStore separates SSH verification from the app's persistence backend.
// TrustHostKey must atomically recheck before persisting an unknown key.
type HostKeyStore interface {
	CheckHostKey(context.Context, string, net.Addr, ssh.PublicKey) error
	TrustHostKey(context.Context, string, net.Addr, ssh.PublicKey) error
}

// HostKeyAlgorithmProvider is an optional extension of HostKeyStore that returns
// trusted public key algorithms for (host, port) in preference order.
type HostKeyAlgorithmProvider interface {
	HostKeyAlgorithms(ctx context.Context, host string, port int) ([]string, error)
}

// PreferredHostKeyAlgorithms returns trusted algorithms for (host, port) first,
// followed by the remaining modern supported host key algorithms so key changes
// are still detected during handshake verification.
func PreferredHostKeyAlgorithms(ctx context.Context, store HostKeyStore, host string, port int) []string {
	return PreferredHostKeyAlgorithmsWithLegacy(ctx, store, host, port, false)
}

// PreferredHostKeyAlgorithmsWithLegacy prioritizes trusted host key algorithms
// for (host, port). Legacy SHA-1/DSA algorithms are appended only when
// allowLegacy is true.
func PreferredHostKeyAlgorithmsWithLegacy(ctx context.Context, store HostKeyStore, host string, port int, allowLegacy bool) []string {
	provider, ok := store.(HostKeyAlgorithmProvider)
	if !ok || provider == nil {
		return nil
	}
	trusted, err := provider.HostKeyAlgorithms(ctx, host, port)
	if err != nil || len(trusted) == 0 {
		return nil
	}
	supported := ssh.SupportedAlgorithms().HostKeys
	var insecure []string
	if allowLegacy {
		insecure = ssh.InsecureAlgorithms().HostKeys
	}
	seen := make(map[string]bool, len(trusted)+len(supported)+len(insecure))
	algos := make([]string, 0, len(trusted)+len(supported)+len(insecure))
	add := func(algo string) {
		if algo == "" || seen[algo] {
			return
		}
		if !slices.Contains(supported, algo) && !(allowLegacy && slices.Contains(insecure, algo)) {
			return
		}
		seen[algo] = true
		algos = append(algos, algo)
	}
	for _, algo := range trusted {
		if algo == ssh.KeyAlgoRSA {
			add(ssh.KeyAlgoRSASHA512)
			add(ssh.KeyAlgoRSASHA256)
			if allowLegacy {
				add(ssh.KeyAlgoRSA)
			}
			continue
		}
		add(algo)
	}
	for _, algo := range supported {
		add(algo)
	}
	for _, algo := range insecure {
		add(algo)
	}
	return algos
}

func appendUniqueStrings(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, item := range base {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	for _, item := range extra {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

func applyTransportAlgorithms(cfg *ssh.Config, allowLegacy bool) {
	supported := ssh.SupportedAlgorithms()
	if !allowLegacy {
		cfg.KeyExchanges = slices.Clone(supported.KeyExchanges)
		cfg.Ciphers = slices.Clone(supported.Ciphers)
		cfg.MACs = slices.Clone(supported.MACs)
		return
	}
	insecure := ssh.InsecureAlgorithms()
	cfg.KeyExchanges = appendUniqueStrings(supported.KeyExchanges, insecure.KeyExchanges)
	cfg.Ciphers = appendUniqueStrings(supported.Ciphers, insecure.Ciphers)
	cfg.MACs = appendUniqueStrings(supported.MACs, insecure.MACs)
}

func hostKeyAlgorithmsForDial(configured []string, allowLegacy bool) []string {
	supported := ssh.SupportedAlgorithms().HostKeys
	if !allowLegacy {
		if len(configured) > 0 {
			return slices.Clone(configured)
		}
		return slices.Clone(supported)
	}
	insecure := ssh.InsecureAlgorithms().HostKeys
	if len(configured) > 0 {
		return appendUniqueStrings(configured, insecure)
	}
	return appendUniqueStrings(supported, insecure)
}

// KnownHosts confirms only unknown hosts. Changed and revoked keys always fail;
// no transaction or database connection is held while confirm waits for the UI.
func KnownHosts(ctx context.Context, store HostKeyStore, confirm func(hostname, fingerprint, keyType string) bool) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := store.CheckHostKey(ctx, hostname, remote, key)
		var unknown *knownhosts.KeyError
		if err == nil || !errors.As(err, &unknown) || len(unknown.Want) > 0 {
			return err
		}
		if confirm == nil || !confirm(hostname, ssh.FingerprintSHA256(key), key.Type()) {
			return fmt.Errorf("SSH host key was not trusted for %s", hostname)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return store.TrustHostKey(ctx, hostname, remote, key)
	}
}

// activityConn tracks SSH input, including replies and ordinary channel traffic.
// Elapsed times share a monotonic origin and do not depend on wall-clock changes.
type activityConn struct {
	net.Conn
	started  time.Time
	received atomic.Int64
}

func (c *activityConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.received.Store(time.Since(c.started).Nanoseconds())
	}
	return n, err
}

func (c *Connection) healthCheck(interval time.Duration) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	var pending <-chan error
	lastReceived := c.activity.received.Load()
	missed := 0
	for {
		select {
		case <-c.done:
			return
		case <-c.ctx.Done():
			return
		case err := <-pending:
			pending = nil
			if err != nil {
				c.failTransport(fmt.Errorf("SSH health check: %w", err))
				return
			}
			missed = 0
			timer.Reset(interval)
		case <-timer.C:
			received := c.activity.received.Load()
			if received != lastReceived {
				lastReceived, missed = received, 0
			}
			idle := time.Since(c.activity.started) - time.Duration(received)
			if idle < interval {
				missed = 0
				timer.Reset(interval - idle)
				continue
			}
			// Count observed idle intervals, so waking from sleep does not
			// turn a single delayed timer into three failed checks.
			missed++
			if missed >= 3 {
				c.failTransport(errors.New("SSH health check timed out"))
				return
			}
			if pending == nil {
				// SendRequest cannot be cancelled independently of the transport.
				// Keep at most one pending request, even if the peer never replies.
				result := make(chan error, 1)
				pending = result
				c.workers.Go(func() {
					_, _, err := c.client.SendRequest("keepalive@"+"openssh.com", true, nil)
					result <- err
				})
			}
			timer.Reset(interval)
		}
	}
}

// TCPRTT reads the kernel's RTT estimate without sending SSH requests. Custom
// dialers, proxies and tunnels have no direct endpoint socket here and report
// errors.ErrUnsupported rather than presenting the carrier's RTT as the target's.
// An idle connection may retain an estimate from its last traffic.
func (c *Connection) TCPRTT() (time.Duration, error) {
	c.mu.Lock()
	if c.closed || c.ctx.Err() != nil {
		c.mu.Unlock()
		return 0, ErrClosed
	}
	c.mu.Unlock()
	if c.tcp == nil {
		return 0, errors.ErrUnsupported
	}
	return netstats.TCPRTT(c.tcp)
}

type ShellOptions struct {
	Columns, Rows int
	OnError       func(error)
	Env           []string
	InitCommand   string
}

// Stream is one leased SSH channel. It never closes a sibling channel.
type Stream struct {
	owner           *Connection
	lease           *lease
	session         *ssh.Session
	stdin           io.Writer
	input           chan streamWrite
	initialized     chan struct{}
	initializedOnce sync.Once
	output          *io.PipeReader
	sink            *io.PipeWriter
	onError         func(error)
	shell           bool
	done            chan struct{}
	waitErr         error
	abortOnce       sync.Once
	remoteCloseOnce sync.Once
	errorOnce       sync.Once
	discardOutput   atomic.Bool
}

type streamOutput struct{ stream *Stream }

func (output streamOutput) Write(p []byte) (int, error) {
	s := output.stream
	if s.discardOutput.Load() {
		return len(p), nil
	}
	n, err := s.sink.Write(p)
	if err != nil && s.discardOutput.Load() {
		// A canceled view stops displaying output, but SSH must keep draining
		// this channel's receive window for the peer to complete channel close.
		return len(p), nil
	}
	return n, err
}

type streamWrite struct {
	data []byte
	done chan streamWriteResult
}

type streamWriteResult struct {
	n   int
	err error
}

// Conn is an independent interactive Shell on a shared Connection.
type Conn struct {
	*Stream
	resizeMu      sync.Mutex
	columns, rows int
}

func (c *Connection) OpenShell(ctx context.Context, opts ShellOptions) (*Conn, error) {
	if opts.Columns < 1 || opts.Rows < 1 {
		return nil, errors.New("SSH terminal size must be positive")
	}
	stream, err := c.open(ctx, "", opts)
	if err != nil {
		return nil, err
	}
	return &Conn{Stream: stream, columns: opts.Columns, rows: opts.Rows}, nil
}

// InitializationDone closes after the initial-command write finishes or the
// channel closes. Write failures are reported through ShellOptions.OnError.
func (c *Conn) InitializationDone() <-chan struct{} { return c.initialized }

// OpenSubsystem opens a binary subsystem without a PTY. Its stdout is the
// protocol stream; stderr is drained separately and never mixed into it.
func (c *Connection) OpenSubsystem(ctx context.Context, name string) (*Stream, error) {
	if name == "" {
		return nil, errors.New("SSH subsystem name must not be empty")
	}
	return c.open(ctx, name, ShellOptions{})
}

func (c *Connection) open(ctx context.Context, subsystem string, opts ShellOptions) (*Stream, error) {
	release, err := c.prioritizeChannelOpen(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	l, err := c.beginOpen(ctx)
	if err != nil {
		return nil, err
	}
	type result struct {
		stream *Stream
		err    error
	}
	ready := make(chan result, 1)
	go func() {
		defer c.workers.Done()
		publish := func(opened result) {
			c.endOpen()
			ready <- opened
		}
		session, err := c.client.NewSession()
		if err != nil {
			l.release(false)
			publish(result{err: fmt.Errorf("open SSH channel: %w", err)})
			return
		}
		output, sink := io.Pipe()
		s := &Stream{
			owner: c, lease: l, session: session, output: output, sink: sink,
			onError: opts.OnError, done: make(chan struct{}),
			input: make(chan streamWrite), initialized: make(chan struct{}),
			shell: subsystem == "",
		}
		if !l.bind(s.abort) {
			s.abort()
			publish(result{err: ctx.Err()})
			return
		}
		stdin, err := session.StdinPipe()
		s.stdin = stdin
		if err == nil {
			if subsystem == "" {
				err = s.startShell(opts)
			} else {
				err = s.startSubsystem(subsystem)
			}
		}
		if err != nil {
			l.release(true)
			publish(result{err: err})
			return
		}
		select {
		case <-l.done:
			s.abort()
			publish(result{err: ctx.Err()})
		default:
			publish(result{stream: s})
			// Publish before starting the first write: its echoed output may
			// need the caller's reader before stdin can make progress.
			c.workers.Go(func() { s.writeInput(opts.InitCommand) })
		}
	}()
	select {
	case opened := <-ready:
		if err := ctx.Err(); err != nil {
			l.release(true)
			return nil, err
		}
		if opened.stream == nil && opened.err == nil {
			opened.err = ErrClosed
		}
		return opened.stream, opened.err
	case <-ctx.Done():
		l.release(true)
		return nil, ctx.Err()
	case <-c.done:
		l.release(true)
		return nil, ErrClosed
	}
}

func (s *Stream) startShell(opts ShellOptions) error {
	s.session.Stdout, s.session.Stderr = streamOutput{s}, streamOutput{s}
	for _, value := range opts.Env {
		name, value, ok := strings.Cut(value, "=")
		if !ok || name == "" || strings.ContainsRune(name, '\x00') || strings.ContainsRune(value, '\x00') {
			return errors.New("SSH environment entries must have the form KEY=VALUE without NUL")
		}
		if err := s.session.Setenv(name, value); err != nil {
			return fmt.Errorf("set SSH environment %s: %w", name, err)
		}
	}
	if err := s.session.RequestPty("xterm-256color", opts.Rows, opts.Columns, ssh.TerminalModes{
		ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400,
	}); err != nil {
		return fmt.Errorf("request SSH terminal: %w", err)
	}
	if err := s.session.Shell(); err != nil {
		return fmt.Errorf("start SSH shell: %w", err)
	}
	s.owner.workers.Go(func() { s.finish(s.session.Wait()) })
	return nil
}

func (s *Stream) writeInput(initial string) {
	select {
	case <-s.lease.done:
		s.completeInitialization()
		return
	default:
	}
	if initial != "" {
		_, err := io.WriteString(s.stdin, initial+"\n")
		if err != nil {
			s.inputFailed(fmt.Errorf("write SSH initial command: %w", err))
			s.completeInitialization()
			return
		}
	}
	s.completeInitialization()
	for {
		select {
		case <-s.lease.done:
			return
		case request := <-s.input:
			n, err := s.stdin.Write(request.data)
			if err != nil {
				s.inputFailed(fmt.Errorf("write SSH input: %w", err))
			}
			request.done <- streamWriteResult{n: n, err: err}
			if err != nil {
				return
			}
		}
	}
}

func (s *Stream) completeInitialization() {
	s.initializedOnce.Do(func() { close(s.initialized) })
}

func (s *Stream) inputFailed(err error) {
	select {
	case <-s.lease.done:
		// An explicit close/cancel already owns the view's final state.
	default:
		s.fail(err)
	}
}

func (s *Stream) startSubsystem(name string) error {
	stdout, err := s.session.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open SSH subsystem output: %w", err)
	}
	stderr, err := s.session.StderrPipe()
	if err != nil {
		return fmt.Errorf("open SSH subsystem errors: %w", err)
	}
	if err := s.session.RequestSubsystem(name); err != nil {
		return fmt.Errorf("start SSH subsystem: %w", err)
	}
	s.owner.workers.Go(func() {
		// Subsystem diagnostics are not protocol bytes.
		_, _ = io.Copy(io.Discard, stderr)
	})
	s.owner.workers.Go(func() {
		_, err := io.Copy(streamOutput{s}, stdout)
		s.finish(err)
	})
	return nil
}

func (s *Stream) finish(err error) {
	s.waitErr = err
	// The final successful pipe Write has already been read by the consumer.
	s.sink.Close()
	s.closeRemote()
	s.lease.release(false)
	s.completeInitialization()
	close(s.done)
}

func (s *Stream) Read(p []byte) (int, error) { return s.output.Read(p) }

func (s *Stream) Write(p []byte) (int, error) {
	select {
	case <-s.lease.done:
		return 0, io.ErrClosedPipe
	default:
	}
	request := streamWrite{data: append([]byte(nil), p...), done: make(chan streamWriteResult, 1)}
	select {
	case <-s.lease.done:
		return 0, io.ErrClosedPipe
	case s.input <- request:
	}
	select {
	case <-s.lease.done:
		return 0, io.ErrClosedPipe
	case result := <-request.done:
		return result.n, result.err
	}
}

func (s *Stream) fail(err error) {
	s.errorOnce.Do(func() {
		s.Close()
		if s.onError != nil {
			s.onError(err)
		}
	})
}

func (s *Stream) closeRemote() {
	s.remoteCloseOnce.Do(func() {
		// Session.Close can block on network I/O. Keep it off the caller/UI thread
		// and join it when the connection owner shuts down.
		s.owner.workers.Go(func() {
			if s.shell {
				// OpenSSH can keep a PTY alive while a canceled stdin write is
				// flow-controlled. Hang up this shell's process group first;
				// a peer that does not support signals still receives Close.
				s.session.Signal(ssh.SIGHUP)
			}
			s.session.Close()
		})
	})
}

func (s *Stream) abort() {
	s.abortOnce.Do(func() {
		s.completeInitialization()
		s.discardOutput.Store(true)
		s.output.Close()
		s.sink.Close()
		s.closeRemote()
	})
}

// Close ends local I/O immediately and initiates the channel-close request.

func (s *Stream) Close() error {
	s.abort()
	s.lease.release(false)
	return nil
}

func (s *Stream) Wait() error {
	<-s.done
	return s.waitErr
}

// Size returns the last PTY grid accepted by the server.
func (c *Conn) Size() (columns, rows int) {
	c.resizeMu.Lock()
	defer c.resizeMu.Unlock()
	return c.columns, c.rows
}

func (c *Conn) Resize(columns, rows int) error {
	if columns < 1 || rows < 1 {
		return errors.New("SSH terminal size must be positive")
	}
	select {
	case <-c.lease.done:
		return io.ErrClosedPipe
	default:
	}
	c.resizeMu.Lock()
	defer c.resizeMu.Unlock()
	if columns == c.columns && rows == c.rows {
		return nil
	}
	if err := c.session.WindowChange(rows, columns); err != nil {
		err = fmt.Errorf("resize SSH terminal: %w", err)
		c.inputFailed(err)
		return err
	}
	c.columns, c.rows = columns, rows
	return nil
}

const (
	maxExecOutput = 1024 * 1024
	maxExecStderr = 64 * 1024
)

var (
	errExecOutputLimit    = errors.New("SSH command output exceeds its limit")
	ErrCommandDiagnostics = errors.New("SSH command diagnostics")
)

type ExecResult struct {
	Stdout    []byte
	Stderr    []byte
	ExitCode  *int
	Truncated bool
}

type commandOutput struct {
	buffer   bytes.Buffer
	limit    int
	abort    func()
	exceeded bool
	// observe sees the bytes kept in buffer as they arrive.
	observe func([]byte)
}

func (b *commandOutput) Write(p []byte) (int, error) {
	left := b.limit - b.buffer.Len()
	if len(p) <= left {
		if b.observe != nil {
			b.observe(p)
		}
		return b.buffer.Write(p)
	}
	n, _ := b.buffer.Write(p[:left])
	if b.observe != nil && n > 0 {
		b.observe(p[:n])
	}
	b.exceeded = true
	b.abort()
	return n, errExecOutputLimit
}

// Exec runs a command in an independent channel with no PTY. Callers supply
// fixed commands and a deadline. Stdout is limited to 1 MiB, stderr to 64 KiB;
// stderr diagnostics accompany failures and are never mixed into stdout.
// Concurrent channel opens share a bounded semaphore released once the command
// starts, independent of interactive shells and forwarding tunnels.
func (c *Connection) Exec(ctx context.Context, command string) ([]byte, error) {
	result, err := c.ExecCommand(ctx, command)
	// Remote stderr is arbitrary bytes, such as a Windows console code page.
	// Error text reaches UI and accessibility APIs that require valid UTF-8.
	diagnostics := strings.ToValidUTF8(strings.TrimSpace(string(result.Stderr)), "\uFFFD")
	if err != nil && diagnostics != "" {
		err = fmt.Errorf("%w; stderr: %s", err, diagnostics)
	} else if err == nil && diagnostics != "" {
		err = fmt.Errorf("%w: %s", ErrCommandDiagnostics, diagnostics)
	}
	return result.Stdout, err
}

// ExecCommand keeps diagnostics and the remote exit status separate. A nil
// ExitCode means the remote result is unknown, including interrupted channels.
func (c *Connection) ExecCommand(ctx context.Context, command string) (ExecResult, error) {
	return c.ExecObserved(ctx, command, nil)
}

// ExecObserved is ExecCommand with a live view of the output: observe sees
// each chunk within the limits as it arrives, before the result returns. The
// two streams call it from separate goroutines, and it must not keep the
// slice. Nil observes nothing.
func (c *Connection) ExecObserved(ctx context.Context, command string, observe func(stderr bool, data []byte)) (ExecResult, error) {
	return c.ExecObservedWithSetup(ctx, command, observe, nil)
}

// ExecObservedWithSetup calls started once the command's channel owns its
// transport lease, so the caller can release its channel setup reservation.
func (c *Connection) ExecObservedWithSetup(ctx context.Context, command string, observe func(stderr bool, data []byte), started func()) (ExecResult, error) {
	return c.execObserved(ctx, command, observe, started, nil)
}

func (c *Connection) execObserved(ctx context.Context, command string, observe func(stderr bool, data []byte), started func(), finish func()) (ExecResult, error) {
	if finish == nil {
		finish = func() {}
	}
	if strings.TrimSpace(command) == "" {
		finish()
		return ExecResult{}, errors.New("SSH command must not be empty")
	}
	l, releaseSlot, err := c.acquireSlot(ctx, c.execSlots)
	if err != nil {
		finish()
		return ExecResult{}, err
	}
	type result struct {
		output ExecResult
		err    error
	}
	ready := make(chan result, 1)
	go func() {
		defer c.workers.Done()
		defer finish()
		defer releaseSlot()
		session, err := c.client.NewSession()
		if err != nil {
			l.release(false)
			ready <- result{err: fmt.Errorf("open SSH command channel: %w", err)}
			return
		}
		var closeOnce sync.Once
		var completed atomic.Bool
		abort := func() {
			closeOnce.Do(func() {
				c.workers.Go(func() {
					if !completed.Load() {
						_ = session.Signal(ssh.SIGTERM)
					}
					_ = session.Close()
				})
			})
		}
		defer abort()
		defer l.release(false)
		if !l.bind(abort) {
			ready <- result{err: ErrClosed}
			return
		}
		stdout := &commandOutput{limit: maxExecOutput, abort: abort}
		stderr := &commandOutput{limit: maxExecStderr, abort: abort}
		if observe != nil {
			stdout.observe = func(data []byte) { observe(false, data) }
			stderr.observe = func(data []byte) { observe(true, data) }
		}
		session.Stdout, session.Stderr = stdout, stderr
		err = session.Start(command)
		releaseSlot()
		if err == nil {
			if started != nil {
				started()
			}
			err = session.Wait()
		}
		completed.Store(true)
		output := ExecResult{Stdout: stdout.buffer.Bytes(), Stderr: stderr.buffer.Bytes()}
		var exit *ssh.ExitError
		if err == nil {
			code := 0
			output.ExitCode = &code
		} else if errors.As(err, &exit) {
			code := exit.ExitStatus()
			if code >= 0 {
				output.ExitCode = &code
			}
		}
		if stdout.exceeded || stderr.exceeded {
			output.Truncated = true
			err = errors.Join(errExecOutputLimit, err)
		}
		if err != nil {
			err = fmt.Errorf("run SSH command: %w", err)
		}
		ready <- result{output: output, err: err}
	}()
	select {
	case completed := <-ready:
		if err := ctx.Err(); err != nil {
			l.release(true)
			return ExecResult{}, err
		}
		return completed.output, completed.err
	case <-ctx.Done():
		l.release(true)
		return ExecResult{}, ctx.Err()
	case <-c.done:
		l.release(true)
		return ExecResult{}, ErrClosed
	}
}
