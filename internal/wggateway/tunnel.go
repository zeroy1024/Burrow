package wggateway

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/locales"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// closeGrace bounds how long a closed stream waits for its peer to close.
const closeGrace = 2 * time.Second

type Tunnel struct {
	device *device.Device
	net    *netstack.Net
	config Config
	peer   *device.Peer
	stop   func() bool

	shut    sync.Once
	mu      sync.Mutex
	closing int // streams closed locally whose peer has not closed yet
	settled *sync.Cond
}

// stream is a connection inside the tunnel. netstack sends its FIN after
// Close returns; a device closed in between would drop it and leave the
// remote side of the connection open.
type stream struct {
	net.Conn
	tunnel     *Tunnel
	once       sync.Once
	closed     atomic.Bool
	readMu     sync.Mutex
	deadlineMu sync.Mutex
	err        error
}

func (s *stream) Read(p []byte) (int, error) {
	if s.closed.Load() {
		return 0, net.ErrClosed
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if s.closed.Load() {
		return 0, net.ErrClosed
	}
	n, err := s.Conn.Read(p)
	if n == 0 && s.closed.Load() {
		return 0, net.ErrClosed
	}
	return n, err
}

func (s *stream) SetReadDeadline(t time.Time) error {
	if s.closed.Load() {
		return net.ErrClosed
	}
	s.deadlineMu.Lock()
	defer s.deadlineMu.Unlock()
	if s.closed.Load() {
		return net.ErrClosed
	}
	return s.Conn.SetReadDeadline(t)
}

func (s *stream) SetDeadline(t time.Time) error {
	if err := s.SetReadDeadline(t); err != nil {
		return err
	}
	return s.Conn.SetWriteDeadline(t)
}

// Close ends the caller's use at once and lets the tunnel outlive the stream
// until the peer has closed too, or closeGrace has passed.
func (s *stream) Close() error {
	s.once.Do(func() {
		s.deadlineMu.Lock()
		s.closed.Store(true)
		half, ok := s.Conn.(interface{ CloseWrite() error })
		if !ok || half.CloseWrite() != nil {
			s.deadlineMu.Unlock()
			s.err = s.Conn.Close()
			return
		}
		t := s.tunnel
		t.mu.Lock()
		t.closing++
		t.mu.Unlock()
		// Wake readers blocked in the caller; only the drain reads from here on.
		s.Conn.SetReadDeadline(time.Unix(1, 0))
		s.deadlineMu.Unlock()
		go func() {
			s.readMu.Lock()
			defer s.readMu.Unlock()
			s.Conn.SetReadDeadline(time.Now().Add(closeGrace))
			io.Copy(io.Discard, s.Conn)
			s.Conn.Close()
			t.mu.Lock()
			t.closing--
			t.settled.Broadcast()
			t.mu.Unlock()
		}()
	})
	return s.err
}

func Open(ctx context.Context, config Config, credential Credential) (*Tunnel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if config.CredentialRevision == "" || credential.Revision != config.CredentialRevision {
		return nil, locales.NewError(locales.WgCredentialChanged)
	}
	public, err := PublicKey(credential.PrivateKey)
	if err != nil {
		return nil, err
	}
	if public != config.ClientPublicKey {
		return nil, locales.NewError(locales.WgKeyMismatch)
	}
	private, err := DecodeKey(credential.PrivateKey)
	if err != nil {
		return nil, err
	}
	defer clear(private)
	peer, err := DecodeKey(config.PublicKey)
	if err != nil {
		return nil, err
	}
	defer clear(peer)
	var preshared []byte
	if credential.PresharedKey != "" {
		preshared, err = DecodeKey(credential.PresharedKey)
		if err != nil {
			return nil, err
		}
		defer clear(preshared)
	}
	host, portText, _ := net.SplitHostPort(config.Endpoint)
	portNum, _ := strconv.Atoi(portText)
	port := strconv.Itoa(portNum)
	setup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	endpoints, err := net.DefaultResolver.LookupNetIP(setup, "ip", host)
	if err != nil {
		return nil, locales.Errorf(locales.WgSetup, err)
	}
	if len(endpoints) == 0 {
		return nil, locales.NewError(locales.WgInvalidEndpoint)
	}
	seen := make(map[netip.Addr]bool, len(endpoints))
	candidates := make([]string, 0, len(endpoints))
	for _, resolved := range endpoints {
		address := resolved.Unmap()
		if !seen[address] {
			candidates = append(candidates, net.JoinHostPort(address.String(), port))
			seen[address] = true
		}
	}
	t, err := openTunnelEndpoints(setup, config, candidates, private, peer, preshared)
	if err != nil {
		return nil, locales.Errorf(locales.WgSetup, err)
	}
	t.stop = context.AfterFunc(ctx, t.shutdown)
	if err := ctx.Err(); err != nil {
		t.Close()
		return nil, locales.Errorf(locales.WgSetup, err)
	}
	return t, nil
}

func openTunnelEndpoints(setup context.Context, config Config, endpoints []string, private, peer, preshared []byte) (*Tunnel, error) {
	deadline, _ := setup.Deadline()
	var failures []error
	for index, endpoint := range endpoints {
		if err := setup.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		t, err := openTunnel(config, private, peer, preshared, endpoint)
		if err == nil && len(endpoints) > 1 {
			// Try one device at a time. Concurrent peers with this identity
			// would compete for the server's roaming endpoint.
			budget := min(device.RekeyTimeout+2*time.Second, time.Until(deadline)/time.Duration(len(endpoints)-index))
			attempt, cancel := context.WithTimeout(setup, budget)
			err = t.Probe(attempt)
			cancel()
			if err != nil {
				t.shutdown()
			}
		}
		if err == nil {
			return t, nil
		}
		failures = append(failures, err)
	}
	return nil, errors.Join(failures...)
}

func openTunnel(config Config, private, peer, preshared []byte, endpoint string) (*Tunnel, error) {
	addresses := make([]netip.Addr, 0, len(config.Addresses))
	for _, value := range config.Addresses {
		prefix, _ := netip.ParsePrefix(value)
		addresses = append(addresses, prefix.Addr().Unmap())
	}
	dns := make([]netip.Addr, 0, len(config.DNS))
	for _, value := range config.DNS {
		address, _ := netip.ParseAddr(value)
		dns = append(dns, address.Unmap())
	}
	// CreateNetTUN allocates only a gVisor stack. Do not replace this with
	// tun.CreateTUN, wg-quick, or platform network configuration APIs.
	tun, network, err := netstack.CreateNetTUN(addresses, dns, config.MTU)
	if err != nil {
		return nil, err
	}
	wg := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	var ipc bytes.Buffer
	fmt.Fprintf(&ipc, "private_key=%s\nlisten_port=%d\nreplace_peers=true\npublic_key=%s\nendpoint=%s\npersistent_keepalive_interval=%d\n",
		hex.EncodeToString(private), config.ListenPort, hex.EncodeToString(peer),
		endpoint, config.Keepalive)
	if len(preshared) > 0 {
		fmt.Fprintf(&ipc, "preshared_key=%s\n", hex.EncodeToString(preshared))
	}
	for _, value := range config.AllowedIPs {
		prefix, _ := netip.ParsePrefix(value)
		if prefix.Addr().Is4In6() {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), max(prefix.Bits()-96, 0))
		}
		fmt.Fprintf(&ipc, "allowed_ip=%s\n", prefix.Masked())
	}
	err = wg.IpcSetOperation(bytes.NewReader(ipc.Bytes()))
	clear(ipc.Bytes())
	if err == nil {
		err = wg.Up()
	}
	if err != nil {
		wg.Close()
		return nil, err
	}
	var publicKey device.NoisePublicKey
	copy(publicKey[:], peer)
	t := &Tunnel{device: wg, net: network, config: config, peer: wg.LookupPeer(publicKey)}
	t.settled = sync.NewCond(&t.mu)
	return t, nil
}

func (t *Tunnel) Done() <-chan struct{} { return t.device.Wait() }

func (t *Tunnel) Close() {
	t.stop()
	t.shutdown()
}

// shutdown closes the device once streams closed before it have reached
// their peers. Streams still open are cut off with the device.
func (t *Tunnel) shutdown() {
	t.shut.Do(func() {
		t.mu.Lock()
		for t.closing > 0 {
			t.settled.Wait()
		}
		t.mu.Unlock()
		// Device.Close closes the netstack TUN while packets are still being
		// received; a late segment for a finished stream then makes the stack
		// answer into the closed TUN, which panics. Stop receiving first.
		t.device.Down()
		t.device.Close()
	})
}

func (t *Tunnel) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, locales.Errorf(locales.WgUnsupportedNetwork, network)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if _, err := netip.ParseAddr(host); err != nil && len(t.config.DNS) == 0 {
		return nil, locales.NewError(locales.WgNoDNS)
	}
	// netstack appends the DNS root label itself.
	resolved, err := t.net.LookupContextHost(ctx, strings.TrimSuffix(host, "."))
	if err != nil {
		return nil, locales.Errorf(locales.WgDial, err)
	}
	targets := make([]netip.Addr, 0, len(resolved))
	for _, value := range resolved {
		ip, err := netip.ParseAddr(value)
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if !t.config.Allows(ip) || network == "tcp4" && !ip.Is4() || network == "tcp6" && !ip.Is6() {
			continue
		}
		targets = append(targets, ip)
	}
	if len(targets) == 0 {
		return nil, locales.NewError(locales.WgTargetOutsideAllowedIPs)
	}
	var failures []error
	for index, ip := range targets {
		attempt, cancel := context.WithCancel(ctx)
		if deadline, ok := ctx.Deadline(); ok {
			cancel()
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(targets)-index))
		}
		connection, err := t.net.DialContext(attempt, network, net.JoinHostPort(ip.String(), port))
		cancel()
		if err == nil {
			return &stream{Conn: connection, tunnel: t}, nil
		}
		failures = append(failures, err)
	}
	return nil, locales.Errorf(locales.WgDial, errors.Join(failures...))
}

// Probe verifies an authenticated handshake, independently of any target
// service. Reuse a handshake completed within the protocol's five-second
// initiation limit; otherwise request one and wait without owning the tunnel.
func (t *Tunnel) Probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	previous, err := t.lastHandshake()
	if err != nil {
		return err
	}
	if !previous.IsZero() && time.Since(previous) < 5*time.Second {
		return nil
	}
	if err := t.peer.SendHandshakeInitiation(false); err != nil {
		return locales.Errorf(locales.WgHandshake, err)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return locales.Errorf(locales.WgHandshake, ctx.Err())
		case <-t.Done():
			return locales.NewError(locales.WgRuntimeClosed)
		case <-ticker.C:
			current, err := t.lastHandshake()
			if err != nil {
				return err
			}
			if current.After(previous) {
				return nil
			}
		}
	}
}

// IpcGetOperation also emits private keys. Consume only handshake counters;
// never retain or log its raw output, or expose it through MCP snapshots.
type handshakeReader struct{ seconds, nanos int64 }

func (s *handshakeReader) Write(data []byte) (int, error) {
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		key, value, ok := bytes.Cut(line, []byte{'='})
		if !ok {
			continue
		}
		switch string(key) {
		case "last_handshake_time_sec":
			s.seconds, _ = strconv.ParseInt(string(value), 10, 64)
		case "last_handshake_time_nsec":
			s.nanos, _ = strconv.ParseInt(string(value), 10, 64)
		}
	}
	return len(data), nil
}

func (t *Tunnel) lastHandshake() (time.Time, error) {
	var state handshakeReader
	if err := t.device.IpcGetOperation(&state); err != nil {
		return time.Time{}, locales.Errorf(locales.WgHandshake, err)
	}
	if state.seconds == 0 {
		return time.Time{}, nil
	}
	return time.Unix(state.seconds, state.nanos), nil
}
