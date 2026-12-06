// Package sshclient manages authenticated SSH connections and their independent channels.
package sshclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

const (
	dialChannelConcurrency = 32
	execChannelConcurrency = 8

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
	HostKeyAlgorithms []string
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
	client      *ssh.Client
	raw         net.Conn
	ctx         context.Context
	stopCancel  func() bool
	mu          sync.Mutex
	leases      map[*lease]struct{}
	started     bool
	opening     bool
	openingDone chan struct{}
	dialSlots   chan struct{}
	execSlots   chan struct{}
	closed      bool
	localClose  bool
	workers     sync.WaitGroup
	done        chan struct{}
	waitErr     error
	failureErr  error
	closeOnce   sync.Once
	closeErr    error
	tcp         *net.TCPConn // only a direct connection to the SSH endpoint
	activity    *activityConn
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
	if cfg.HostKey == nil {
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
	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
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
	transport, channels, requests, err := ssh.NewClientConn(handshakeConn, address, &ssh.ClientConfig{
		User: cfg.User, Auth: methods, HostKeyCallback: cfg.HostKey, HostKeyAlgorithms: cfg.HostKeyAlgorithms,
	})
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
		dialSlots: make(chan struct{}, dialChannelConcurrency),
		execSlots: make(chan struct{}, execChannelConcurrency),
		tcp:       tcp, activity: activity,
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
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && maxBytes-n < utf8.UTFMax && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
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
	leases := make([]*lease, 0, len(c.leases))
	for l := range c.leases {
		leases = append(leases, l)
	}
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
		leases := make([]*lease, 0, len(c.leases))
		for l := range c.leases {
			leases = append(leases, l)
		}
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
