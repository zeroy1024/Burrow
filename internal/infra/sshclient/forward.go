package sshclient

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/net/idna"
)

// A local pipe gives the SSH channel independent deadlines and lets Close
// unblock local I/O even when the remote server does not acknowledge channel
// close. The parent joins the bounded bridge workers on transport shutdown.
type tunnelConn struct {
	reader, writer          net.Conn
	bridgeRead, bridgeWrite net.Conn
	remote                  net.Conn
	lease                   *lease
	cancel                  context.CancelFunc
	once                    sync.Once
}

func (t *tunnelConn) finishClean() {
	t.once.Do(func() {
		t.cancel()
		t.writer.Close()
		t.bridgeRead.Close()
		t.bridgeWrite.Close()
		t.lease.owner.workers.Go(func() { t.remote.Close() })
	})
	t.lease.release(false)
}

func (t *tunnelConn) abort() {
	t.reader.Close()
	t.once.Do(func() {
		t.cancel()
		t.writer.Close()
		t.bridgeRead.Close()
		t.bridgeWrite.Close()
		t.lease.owner.workers.Go(func() { t.remote.Close() })
	})
}

func (t *tunnelConn) Close() error {
	t.abort()
	t.lease.release(false)
	return nil
}

func (t *tunnelConn) LocalAddr() net.Addr { return t.remote.LocalAddr() }

func (t *tunnelConn) RemoteAddr() net.Addr { return t.remote.RemoteAddr() }

func (t *tunnelConn) Read(b []byte) (int, error)  { return t.reader.Read(b) }
func (t *tunnelConn) Write(b []byte) (int, error) { return t.writer.Write(b) }
func (t *tunnelConn) CloseWrite() error           { return t.writer.Close() }

func (t *tunnelConn) SetDeadline(at time.Time) error {
	return errors.Join(t.SetReadDeadline(at), t.SetWriteDeadline(at))
}

func (t *tunnelConn) SetReadDeadline(at time.Time) error  { return t.reader.SetReadDeadline(at) }
func (t *tunnelConn) SetWriteDeadline(at time.Time) error { return t.writer.SetWriteDeadline(at) }

func (t *tunnelConn) relay() {
	var sendErr atomic.Bool
	var sender sync.WaitGroup
	sender.Go(func() {
		if _, err := io.Copy(t.remote, t.bridgeRead); err != nil {
			sendErr.Store(true)
			t.Close()
			return
		}
		// An SSH TCP connection embeds its channel and supports EOF independently of Close.
		if half, ok := t.remote.(interface{ CloseWrite() error }); !ok || half.CloseWrite() != nil {
			sendErr.Store(true)
			t.Close()
		}
	})
	_, recvErr := io.Copy(t.bridgeWrite, t.remote)
	if recvErr != nil {
		t.Close()
	} else {
		t.bridgeWrite.Close()
	}
	sender.Wait()
	if recvErr == nil && !sendErr.Load() {
		// Leave t.reader open after closing t.bridgeWrite so callers still
		// observe io.EOF instead of io.ErrClosedPipe on a half-closed tunnel.
		t.finishClean()
	} else {
		t.Close()
	}
}

// DialContext opens a TCP connection from the remote host for a jump-host
// handshake. Its context bounds establishment, as net.Dialer does; Close owns
// an established tunnel without closing siblings. Concurrent channel opens use
// a bounded semaphore independent of interactive shells and Exec channels.
func (c *Connection) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("unsupported SSH tunnel network %q", network)
	}
	lifetime, cancel := context.WithCancel(c.ctx)
	stopSetup := context.AfterFunc(ctx, cancel)
	keep := false
	defer func() {
		stopSetup()
		if !keep {
			cancel()
		}
	}()
	l, releaseSlot, err := c.acquireSlot(lifetime, c.dialSlots)
	if err != nil {
		return nil, err
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ready := make(chan result, 1)
	go func() {
		defer c.workers.Done()
		conn, err := c.client.Dial(network, address)
		releaseSlot()
		var tunnel *tunnelConn
		if err == nil {
			// A separate pipe per direction preserves TCP half-closes while keeping local deadlines.
			reader, bridgeWrite := net.Pipe()
			bridgeRead, writer := net.Pipe()
			tunnel = &tunnelConn{
				reader: reader, writer: writer, bridgeRead: bridgeRead, bridgeWrite: bridgeWrite,
				remote: conn, lease: l, cancel: cancel,
			}
			if !l.bind(tunnel.abort) {
				tunnel.abort()
				tunnel, err = nil, ErrClosed
			} else {
				c.workers.Go(tunnel.relay)
			}
		} else {
			err = fmt.Errorf("open SSH tunnel: %w", err)
		}
		if err != nil {
			l.release(true)
		}
		if tunnel == nil {
			ready <- result{err: err}
			return
		}
		ready <- result{conn: tunnel}
	}()
	select {
	case opened := <-ready:
		stopSetup()
		if err := ctx.Err(); err != nil {
			l.release(true)
			return nil, err
		}
		if lifetime.Err() != nil {
			l.release(true)
			return nil, ErrClosed
		}
		keep = opened.err == nil
		return opened.conn, opened.err
	case <-ctx.Done():
		l.release(true)
		return nil, ctx.Err()
	case <-c.done:
		l.release(true)
		return nil, ErrClosed
	}
}

const (
	forwardSetupTimeout         = 5 * time.Second
	maxForwardClients           = 64
	maxTransportForwardChannels = 4 * maxForwardClients
)

var ErrInvalidForwardTarget = errors.New("invalid forwarding target")
var errForwardChannelLimit = errors.New("SSH connection reached its forwarding channel limit")

var forwardIDNA = idna.New(idna.MapForLookup(), idna.VerifyDNSLength(true))

// ForwardTarget validates a destination without resolving it on the client.
func ForwardTarget(host string, port int) (string, error) {
	host = strings.TrimSpace(host)
	if port < 1 || port > 65535 || host == "" || strings.ContainsAny(host, "/\\@?#") ||
		strings.IndexFunc(host, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return "", ErrInvalidForwardTarget
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", ErrInvalidForwardTarget
		}
	} else {
		domain, err := forwardIDNA.ToASCII(host)
		if err != nil || domain == "" || len(domain) > 253 || strings.ContainsAny(domain, ":[]") {
			return "", ErrInvalidForwardTarget
		}
		host = domain
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// ForwardListener owns a local listener and its active forwarding streams.
type ForwardListener struct {
	listener      *net.TCPListener
	closeListener func()
	traffic       *ForwardTraffic
	cancel        context.CancelFunc
	done          chan struct{}
	err           error
}

// ForwardTraffic counts payload written to the local client and to the remote
// tunnel. It can still be sampled after the listener has stopped.
type ForwardTraffic struct {
	in, out atomic.Int64
}

func (t *ForwardTraffic) Bytes() (in, out int64) {
	return t.in.Load(), t.out.Load()
}

func (f *ForwardListener) Traffic() *ForwardTraffic { return f.traffic }

// ListenForward listens on the supplied local IP and opens destinations through this SSH transport.
// An empty target serves SOCKS5 CONNECT. Otherwise target must come from ForwardTarget.
func (c *Connection) ListenForward(ctx context.Context, bind netip.AddrPort, target string, destinationError func(error)) (*ForwardListener, error) {
	if !bind.IsValid() || bind.Port() < 1024 {
		return nil, fmt.Errorf("invalid local forwarding address %s", bind)
	}
	ip := bind.Addr().Unmap()
	if target == "" && !ip.IsLoopback() {
		return nil, fmt.Errorf("SOCKS5 forwarding requires a loopback listen address, got %s", bind.Addr())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	network := "tcp6"
	if ip.Is4() {
		network = "tcp4"
	}
	listener, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, bind.Port())))
	if err != nil {
		return nil, err
	}
	l, err := c.retainLease()
	if err != nil {
		listener.Close()
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	// Serialize listener closure so concurrent callers wait until poll.FD destroys
	// the OS socket instead of returning early on ErrNetClosing.
	closeListener := sync.OnceFunc(func() { _ = listener.Close() })
	forward := &ForwardListener{
		listener:      listener,
		closeListener: closeListener,
		traffic:       new(ForwardTraffic),
		cancel:        cancel,
		done:          make(chan struct{}),
	}
	if !l.bindWorker(func() {
		cancel()
		closeListener()
	}) {
		cancel()
		closeListener()
		l.release(false)
		return nil, ErrClosed
	}
	stopOnDisconnect := context.AfterFunc(c.ctx, cancel)
	go func() {
		defer c.workers.Done()
		defer close(forward.done)
		defer l.release(false)
		defer stopOnDisconnect()
		forward.err = forward.serve(lifetime, c, target, destinationError)
	}()
	return forward, nil
}

func (f *ForwardListener) Close() {
	f.cancel()
	f.closeListener()
}

func (f *ForwardListener) Wait() error {
	<-f.done
	return f.err
}

func (f *ForwardListener) serve(ctx context.Context, c *Connection, target string, destinationError func(error)) error {
	stop := context.AfterFunc(ctx, f.closeListener)
	defer stop()
	var clients sync.WaitGroup
	defer func() {
		f.Close()
		clients.Wait()
	}()
	slots := make(chan struct{}, maxForwardClients)
	for {
		client, err := f.listener.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			clients.Go(func() {
				defer func() { <-slots }()
				c.serveForwardClient(ctx, client, target, destinationError, f.traffic)
			})
		default:
			client.Close()
		}
	}
}

func (c *Connection) serveForwardClient(ctx context.Context, client *net.TCPConn, target string, destinationError func(error), traffic *ForwardTraffic) {
	ctx, cancelClient := context.WithCancel(ctx)
	defer cancelClient()
	defer client.Close()
	stopLocal := context.AfterFunc(ctx, func() { client.Close() })
	defer stopLocal()
	socks := target == ""
	if socks {
		if err := client.SetDeadline(time.Now().Add(forwardSetupTimeout)); err != nil {
			return
		}
		var err error
		target, err = readSOCKSTarget(client)
		if err != nil {
			return
		}
	}
	setup, cancel := context.WithTimeout(ctx, forwardSetupTimeout)
	stream, err := c.openForwardStream(ctx, setup, client, target, traffic)
	cancel()
	if err != nil {
		if socks {
			if client.SetWriteDeadline(time.Now().Add(forwardSetupTimeout)) == nil {
				writeSOCKSReply(client, socksFailure)
			}
		}
		if destinationError != nil && ctx.Err() == nil {
			destinationError(err)
		}
		return
	}
	if socks {
		if err := client.SetDeadline(time.Now().Add(forwardSetupTimeout)); err != nil {
			return
		}
		if err := writeSOCKSReply(client, socksGranted); err != nil {
			return
		}
		if err := client.SetDeadline(time.Time{}); err != nil {
			return
		}
	}
	close(stream.start)
	select {
	case <-stream.localDone:
	case <-ctx.Done():
	}
}

type forwardStream struct {
	start     chan struct{}
	localDone chan struct{}
}

func (c *Connection) openForwardStream(ctx, setup context.Context, local *net.TCPConn, target string, traffic *ForwardTraffic) (*forwardStream, error) {
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("open SSH tunnel: %w", err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("open SSH tunnel: %w", err)
	}
	select {
	case c.forwardConns <- struct{}{}:
	default:
		return nil, errForwardChannelLimit
	}
	l, releaseSlot, err := c.acquireSlot(setup, c.forwardSlots)
	if err != nil {
		<-c.forwardConns
		return nil, err
	}
	// The request stream reports full channel closure. A channel remains charged
	// to this transport even after the listener stops waiting for its local socket.
	request := ssh.Marshal(struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}{Host: host, Port: uint32(port), Origin: "0.0.0.0"})
	stream := &forwardStream{start: make(chan struct{}), localDone: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		defer c.workers.Done()
		defer func() { <-c.forwardConns }()
		remote, requests, err := c.client.OpenChannel("direct-tcpip", request)
		releaseSlot()
		l.release(false)
		if err != nil {
			ready <- fmt.Errorf("open SSH tunnel: %w", err)
			return
		}
		ready <- nil
		stream.relay(ctx, local, remote, requests, traffic)
	}()
	select {
	case err := <-ready:
		if setup.Err() != nil {
			return nil, setup.Err()
		}
		if err != nil {
			return nil, err
		}
		return stream, nil
	case <-setup.Done():
		return nil, setup.Err()
	case <-c.done:
		return nil, ErrClosed
	}
}

func (s *forwardStream) relay(ctx context.Context, local *net.TCPConn, remote ssh.Channel, requests <-chan *ssh.Request, traffic *ForwardTraffic) {
	var drains sync.WaitGroup
	drains.Go(func() { ssh.DiscardRequests(requests) })
	drains.Go(func() { _, _ = io.Copy(io.Discard, remote.Stderr()) })
	closeFinished := make(chan struct{})
	abort := sync.OnceFunc(func() {
		local.Close()
		close(s.localDone)
		go func() {
			defer close(closeFinished)
			_ = remote.Close()
		}()
	})
	stop := context.AfterFunc(ctx, abort)
	defer stop()
	select {
	case <-s.start:
		if ctx.Err() == nil {
			relayForward(local, remote, traffic, abort)
		}
	case <-ctx.Done():
	}
	abort()
	<-closeFinished
	drains.Wait()
}

type halfCloseStream interface {
	io.ReadWriter
	CloseWrite() error
}

type forwardWriter struct {
	io.Writer
	total *atomic.Int64
}

func (w forwardWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.total.Add(int64(n))
	return n, err
}

func relayForward(left, right halfCloseStream, traffic *ForwardTraffic, abort func()) {
	copyTo := func(dst, src halfCloseStream, total *atomic.Int64) {
		if _, err := io.Copy(forwardWriter{Writer: dst, total: total}, src); err == nil {
			if err := dst.CloseWrite(); err == nil {
				return
			}
		}
		abort()
	}
	var sender sync.WaitGroup
	sender.Go(func() { copyTo(right, left, &traffic.out) })
	copyTo(left, right, &traffic.in)
	sender.Wait()
}

const (
	socksVersion            = 5
	socksNoAuth             = 0
	socksNoAcceptedMethod   = 255
	socksConnect            = 1
	socksIPv4               = 1
	socksDomain             = 3
	socksIPv6               = 4
	socksGranted            = 0
	socksFailure            = 1
	socksUnsupportedCommand = 7
	socksUnsupportedAddress = 8
)

func readSOCKSTarget(stream io.ReadWriter) (string, error) {
	var greeting [2]byte
	if _, err := io.ReadFull(stream, greeting[:]); err != nil {
		return "", err
	}
	if greeting[0] != socksVersion || greeting[1] == 0 {
		return "", errors.New("invalid SOCKS5 greeting")
	}
	methods := make([]byte, int(greeting[1]))
	if _, err := io.ReadFull(stream, methods); err != nil {
		return "", err
	}
	method := byte(socksNoAcceptedMethod)
	if slices.Contains(methods, socksNoAuth) {
		method = socksNoAuth
	}
	if _, err := stream.Write([]byte{socksVersion, method}); err != nil {
		return "", err
	}
	if method != socksNoAuth {
		return "", errors.New("no compatible SOCKS5 authentication method")
	}

	var request [4]byte
	if _, err := io.ReadFull(stream, request[:]); err != nil {
		return "", err
	}
	if request[0] != socksVersion || request[2] != 0 {
		return "", errors.New("invalid SOCKS5 request")
	}
	if request[1] != socksConnect {
		writeSOCKSReply(stream, socksUnsupportedCommand)
		return "", errors.New("unsupported SOCKS5 command")
	}
	var length int
	switch request[3] {
	case socksIPv4:
		length = net.IPv4len
	case socksIPv6:
		length = net.IPv6len
	case socksDomain:
		var domainLength [1]byte
		if _, err := io.ReadFull(stream, domainLength[:]); err != nil {
			return "", err
		}
		length = int(domainLength[0])
	default:
		writeSOCKSReply(stream, socksUnsupportedAddress)
		return "", errors.New("unsupported SOCKS5 address type")
	}
	address := make([]byte, length+2)
	if _, err := io.ReadFull(stream, address); err != nil {
		return "", err
	}
	host := string(address[:length])
	if request[3] != socksDomain {
		host = net.IP(address[:length]).String()
	}
	target, err := ForwardTarget(host, int(binary.BigEndian.Uint16(address[length:])))
	if err != nil {
		writeSOCKSReply(stream, socksFailure)
	}
	return target, err
}

func writeSOCKSReply(w io.Writer, code byte) error {
	// The SSH direct-tcpip channel does not expose the far-end socket's bind address.
	_, err := w.Write([]byte{socksVersion, code, 0, socksIPv4, 0, 0, 0, 0, 0, 0})
	return err
}
