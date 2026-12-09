package wggateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

type Config = profile.WireGuardConfig

type Credential struct {
	Revision     string `json:"revision"`
	PrivateKey   string `json:"privateKey"`
	PresharedKey string `json:"presharedKey,omitempty"`
}

func DecodeKey(value string) ([]byte, error) { return profile.DecodeWireGuardKey(value) }

func PublicKey(private string) (string, error) { return profile.WireGuardPublicKey(private) }

func GenerateKey() (string, error) { return profile.GenerateWireGuardKey() }

func SplitList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

const MaxConfigSize = 1 << 20

// Parse accepts a single-peer client configuration. OS integration settings
// and executable hooks are rejected rather than passed to wg-quick or a shell.
func Parse(data []byte) (Config, Credential, error) {
	c := Config{MTU: 1420}
	var credential Credential
	if len(data) > MaxConfigSize {
		return c, credential, errcode.New("wgConfigTooLarge")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	section, peers, interfaces, line := "", 0, 0, 0
	seen := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 4096), MaxConfigSize)
	for scanner.Scan() {
		line++
		text, _, _ := strings.Cut(scanner.Text(), "#")
		text = strings.TrimSpace(text)
		if text == "" || strings.HasPrefix(text, ";") {
			continue
		}
		if strings.HasPrefix(text, "[") {
			switch text {
			case "[Interface]":
				interfaces++
				section = "interface"
			case "[Peer]":
				peers++
				section = "peer"
			default:
				return c, Credential{}, errcode.Errorf("wgConfigLine", line)
			}
			if interfaces > 1 || peers > 1 {
				return c, Credential{}, errcode.New("wgSinglePeer")
			}
			continue
		}
		key, value, ok := strings.Cut(text, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || section == "" {
			return c, Credential{}, errcode.Errorf("wgConfigLine", line)
		}
		field := section + "." + key
		if seen[field] && key != "Address" && key != "DNS" && key != "AllowedIPs" {
			return c, Credential{}, errcode.Errorf("wgConfigLine", line)
		}
		seen[field] = true
		var err error
		switch field {
		case "interface.PrivateKey":
			credential.PrivateKey = value
		case "interface.Address":
			c.Addresses = append(c.Addresses, SplitList(value)...)
		case "interface.DNS":
			c.DNS = append(c.DNS, SplitList(value)...)
		case "interface.MTU":
			c.MTU, err = strconv.Atoi(value)
		case "interface.ListenPort":
			c.ListenPort, err = strconv.Atoi(value)
		case "peer.PublicKey":
			c.PublicKey = value
		case "peer.Endpoint":
			c.Endpoint = value
		case "peer.AllowedIPs":
			c.AllowedIPs = append(c.AllowedIPs, SplitList(value)...)
		case "peer.PersistentKeepalive":
			if strings.EqualFold(value, "off") {
				c.Keepalive = 0
			} else {
				c.Keepalive, err = strconv.Atoi(value)
			}
		case "peer.PresharedKey":
			credential.PresharedKey = value
		default:
			return c, Credential{}, errcode.Errorf("wgUnsupportedSetting", line)
		}
		if err != nil {
			return c, Credential{}, errcode.Errorf("wgConfigLine", line)
		}
	}
	if err := scanner.Err(); err != nil {
		return c, Credential{}, errcode.New("wgConfigTooLarge")
	}
	if interfaces != 1 || peers != 1 {
		return c, Credential{}, errcode.New("wgSinglePeer")
	}
	var err error
	c.ClientPublicKey, err = PublicKey(credential.PrivateKey)
	if err != nil {
		return c, Credential{}, err
	}
	if credential.PresharedKey != "" {
		key, err := DecodeKey(credential.PresharedKey)
		if err != nil {
			return c, Credential{}, err
		}
		clear(key)
	}
	if err := c.Validate(); err != nil {
		return c, Credential{}, err
	}
	return c, credential, nil
}

const (
	// closeGrace bounds how long a closed stream waits for its peer to close.
	closeGrace = 2 * time.Second

	dnsAttemptTimeout   = 2500 * time.Millisecond
	dnsMaxAttempts      = 2
	dnsDualStackGrace   = 250 * time.Millisecond
	dnsMaxUDPPacketSize = 1500
)

type Tunnel struct {
	device *device.Device
	net    *netstack.Net
	config Config
	dns    []netip.Addr
	hasV4  bool
	hasV6  bool
	peer   *device.Peer
	stop   func() bool

	shut         sync.Once
	mu           sync.Mutex
	closing      int // streams closed locally whose peer has not closed yet
	shuttingDown bool
	settled      *sync.Cond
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
		if !ok {
			s.deadlineMu.Unlock()
			s.err = s.Conn.Close()
			return
		}
		t := s.tunnel
		// Claim a closing slot before sending FIN so Tunnel.shutdown cannot
		// tear down the TUN while netstack is still transmitting or draining.
		t.mu.Lock()
		if t.shuttingDown {
			t.mu.Unlock()
			s.deadlineMu.Unlock()
			s.err = s.Conn.Close()
			return
		}
		t.closing++
		t.mu.Unlock()
		if half.CloseWrite() != nil {
			s.deadlineMu.Unlock()
			s.err = s.Conn.Close()
			t.mu.Lock()
			t.closing--
			t.settled.Broadcast()
			t.mu.Unlock()
			return
		}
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
		return nil, errcode.New("wgCredentialChanged")
	}
	public, err := PublicKey(credential.PrivateKey)
	if err != nil {
		return nil, err
	}
	if public != config.ClientPublicKey {
		return nil, errcode.New("wgKeyMismatch")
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
		return nil, errcode.Wrap("wgSetup", err)
	}
	if len(endpoints) == 0 {
		return nil, errcode.New("wgInvalidEndpoint")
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
		return nil, errcode.Wrap("wgSetup", err)
	}
	t.stop = context.AfterFunc(ctx, t.shutdown)
	if err := ctx.Err(); err != nil {
		t.Close()
		return nil, errcode.Wrap("wgSetup", err)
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
	hasV4, hasV6 := false, false
	for _, value := range config.Addresses {
		prefix, _ := netip.ParsePrefix(value)
		addr := prefix.Addr().Unmap()
		if addr.Is4() {
			hasV4 = true
		} else if addr.Is6() {
			hasV6 = true
		}
		addresses = append(addresses, addr)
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
			if prefix.Bits() < 96 {
				continue
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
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
	t := &Tunnel{
		device: wg,
		net:    network,
		config: config,
		dns:    dns,
		hasV4:  hasV4,
		hasV6:  hasV6,
		peer:   wg.LookupPeer(publicKey),
	}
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
		t.shuttingDown = true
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

type dnsFamilyResult struct {
	addrs []netip.Addr
	err   error
}

func (t *Tunnel) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, errcode.Errorf("wgUnsupportedNetwork", network)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	resolved, pending, cancelPending, err := t.resolveHostDual(ctx, network, host)
	if err != nil {
		return nil, err
	}
	defer cancelPending()

	filterTargets := func(addrs []netip.Addr) []netip.Addr {
		out := make([]netip.Addr, 0, len(addrs))
		for _, ip := range addrs {
			ip = ip.Unmap()
			if !t.config.Allows(ip) || network == "tcp4" && !ip.Is4() || network == "tcp6" && !ip.Is6() {
				continue
			}
			out = append(out, ip)
		}
		return out
	}

	dialTargets := func(targets []netip.Addr, reserveFallback bool) (net.Conn, []error) {
		var errs []error
		for index, ip := range targets {
			if err := ctx.Err(); err != nil {
				errs = append(errs, err)
				break
			}
			attempt, cancel := context.WithCancel(ctx)
			if deadline, ok := ctx.Deadline(); ok {
				cancel()
				slots := len(targets) - index
				if reserveFallback {
					slots++
				}
				budget := max(time.Until(deadline)/time.Duration(slots), time.Millisecond)
				attempt, cancel = context.WithTimeout(ctx, budget)
			}
			connection, err := t.net.DialContext(attempt, network, net.JoinHostPort(ip.String(), port))
			cancel()
			if err == nil {
				return &stream{Conn: connection, tunnel: t}, nil
			}
			errs = append(errs, err)
		}
		return nil, errs
	}

	targets := filterTargets(resolved)
	if len(targets) == 0 && pending == nil {
		return nil, errcode.New("wgTargetOutsideAllowedIPs")
	}

	var failures []error
	if len(targets) > 0 {
		conn, errs := dialTargets(targets, pending != nil)
		if conn != nil {
			return conn, nil
		}
		failures = append(failures, errs...)
	}

	if pending != nil && ctx.Err() == nil {
		select {
		case second := <-pending:
			cancelPending()
			fallback := filterTargets(second.addrs)
			if len(fallback) > 0 {
				conn, errs := dialTargets(fallback, false)
				if conn != nil {
					return conn, nil
				}
				failures = append(failures, errs...)
			} else if second.err != nil && !errors.Is(second.err, context.Canceled) {
				failures = append(failures, second.err)
			}
		case <-ctx.Done():
			failures = append(failures, ctx.Err())
		}
	}

	if len(failures) == 0 {
		return nil, errcode.New("wgTargetOutsideAllowedIPs")
	}
	return nil, errcode.Wrap("wgDial", errors.Join(failures...))
}

// resolveHost resolves host over the tunnel's configured DNS servers with
// immediate context cancellation.
func (t *Tunnel) resolveHost(ctx context.Context, network, host string) ([]netip.Addr, error) {
	addrs, _, cancel, err := t.resolveHostDual(ctx, network, host)
	if cancel != nil {
		cancel()
	}
	return addrs, err
}

// resolveHostDual resolves host over the tunnel's configured DNS servers with
// immediate context cancellation. When dual-stack resolution returns an allowed
// address from one family before the other responds, the slower query stays
// alive in pending so DialContext can fall back to it if the fast family fails
// to connect, while cancelling it immediately once a connection succeeds.
func (t *Tunnel) resolveHostDual(ctx context.Context, network, host string) ([]netip.Addr, <-chan dnsFamilyResult, func(), error) {
	noop := func() {}
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.Unmap()}, nil, noop, nil
	}
	if len(t.dns) == 0 {
		return nil, nil, noop, errcode.New("wgNoDNS")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, noop, errcode.Wrap("wgDial", err)
	}
	trimmed := strings.TrimSuffix(host, ".")
	if trimmed == "" {
		return nil, nil, noop, errcode.Wrap("wgDial", errors.New("empty hostname"))
	}
	qname, err := dnsmessage.NewName(trimmed + ".")
	if err != nil {
		return nil, nil, noop, errcode.Wrap("wgDial", err)
	}

	wantV4 := network == "tcp4" || (network == "tcp" && t.hasV4)
	wantV6 := network == "tcp6" || (network == "tcp" && t.hasV6)
	if !wantV4 && !wantV6 {
		return nil, nil, noop, errcode.New("wgTargetOutsideAllowedIPs")
	}

	if wantV4 && !wantV6 {
		addrs, err := t.lookupDNSFamily(ctx, qname, dnsmessage.TypeA)
		if err != nil {
			return nil, nil, noop, errcode.Wrap("wgDial", err)
		}
		if len(addrs) == 0 {
			return nil, nil, noop, errcode.Wrap("wgDial", fmt.Errorf("no such host %q", host))
		}
		return addrs, nil, noop, nil
	}
	if wantV6 && !wantV4 {
		addrs, err := t.lookupDNSFamily(ctx, qname, dnsmessage.TypeAAAA)
		if err != nil {
			return nil, nil, noop, errcode.Wrap("wgDial", err)
		}
		if len(addrs) == 0 {
			return nil, nil, noop, errcode.Wrap("wgDial", fmt.Errorf("no such host %q", host))
		}
		return addrs, nil, noop, nil
	}

	qctx, qcancel := context.WithCancel(ctx)
	v4Ch := make(chan dnsFamilyResult, 1)
	v6Ch := make(chan dnsFamilyResult, 1)
	go func() {
		addrs, err := t.lookupDNSFamily(qctx, qname, dnsmessage.TypeA)
		v4Ch <- dnsFamilyResult{addrs: addrs, err: err}
	}()
	go func() {
		addrs, err := t.lookupDNSFamily(qctx, qname, dnsmessage.TypeAAAA)
		v6Ch <- dnsFamilyResult{addrs: addrs, err: err}
	}()

	hasAllowedAddr := func(addrs []netip.Addr) bool {
		for _, ip := range addrs {
			if t.config.Allows(ip.Unmap()) {
				return true
			}
		}
		return false
	}

	var first, second dnsFamilyResult
	var otherCh <-chan dnsFamilyResult
	select {
	case first = <-v4Ch:
		otherCh = v6Ch
	case first = <-v6Ch:
		otherCh = v4Ch
	}
	if hasAllowedAddr(first.addrs) {
		timer := time.NewTimer(dnsDualStackGrace)
		select {
		case second = <-otherCh:
			timer.Stop()
			qcancel()
		case <-timer.C:
			// Return the fast family now while keeping the slower family query
			// alive as a fallback if dialing first.addrs fails.
			return first.addrs, otherCh, qcancel, nil
		case <-ctx.Done():
			timer.Stop()
			qcancel()
			return nil, nil, noop, errcode.Wrap("wgDial", ctx.Err())
		}
	} else {
		second = <-otherCh
		qcancel()
	}

	combined := make([]netip.Addr, 0, len(first.addrs)+len(second.addrs))
	combined = append(combined, first.addrs...)
	combined = append(combined, second.addrs...)
	if len(combined) > 0 {
		return combined, nil, noop, nil
	}
	if err := errors.Join(first.err, second.err); err != nil {
		return nil, nil, noop, errcode.Wrap("wgDial", err)
	}
	return nil, nil, noop, errcode.Wrap("wgDial", fmt.Errorf("no such host %q", host))
}

func (t *Tunnel) lookupDNSFamily(ctx context.Context, qname dnsmessage.Name, qtype dnsmessage.Type) ([]netip.Addr, error) {
	var lastErr error
	for range dnsMaxAttempts {
		for _, server := range t.dns {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			select {
			case <-t.Done():
				return nil, errcode.New("wgRuntimeClosed")
			default:
			}
			addrs, authoritativeEmpty, err := t.queryDNSServer(ctx, server, qname, qtype)
			if err == nil {
				if len(addrs) > 0 || authoritativeEmpty {
					return addrs, nil
				}
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, errDNSNotFound) {
				return nil, err
			}
			lastErr = err
		}
	}
	return nil, lastErr
}

var errDNSNotFound = errors.New("no such host")

func (t *Tunnel) queryDNSServer(ctx context.Context, server netip.Addr, qname dnsmessage.Name, qtype dnsmessage.Type) ([]netip.Addr, bool, error) {
	var idBytes [2]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, false, err
	}
	txID := binary.BigEndian.Uint16(idBytes[:])

	builder := dnsmessage.NewBuilder(make([]byte, 0, 128), dnsmessage.Header{
		ID:               txID,
		RecursionDesired: true,
	})
	if err := builder.StartQuestions(); err != nil {
		return nil, false, err
	}
	if err := builder.Question(dnsmessage.Question{
		Name:  qname,
		Type:  qtype,
		Class: dnsmessage.ClassINET,
	}); err != nil {
		return nil, false, err
	}
	packet, err := builder.Finish()
	if err != nil {
		return nil, false, err
	}

	udpConn, err := t.net.DialUDPAddrPort(netip.AddrPort{}, netip.AddrPortFrom(server, 53))
	if err != nil {
		return nil, false, err
	}
	defer udpConn.Close()

	// Use one timer so the context reports the deadline before I/O is unblocked.
	attemptCtx, cancel := context.WithTimeout(ctx, dnsAttemptTimeout)
	defer cancel()
	stopCancel := context.AfterFunc(attemptCtx, func() { _ = udpConn.Close() })
	defer stopCancel()

	if _, err := udpConn.Write(packet); err != nil {
		if attemptErr := attemptCtx.Err(); attemptErr != nil {
			return nil, false, attemptErr
		}
		return nil, false, err
	}

	buf := make([]byte, dnsMaxUDPPacketSize)
	for {
		n, err := udpConn.Read(buf)
		if err != nil {
			if attemptErr := attemptCtx.Err(); attemptErr != nil {
				return nil, false, attemptErr
			}
			return nil, false, err
		}
		addrs, authoritativeEmpty, truncated, matched, err := parseDNSResponse(buf[:n], server, txID, qname, qtype)
		if !matched {
			continue
		}
		if truncated {
			_ = udpConn.Close()
			return t.queryDNSServerTCP(ctx, server, packet, txID, qname, qtype)
		}
		return addrs, authoritativeEmpty, err
	}
}

func (t *Tunnel) queryDNSServerTCP(ctx context.Context, server netip.Addr, packet []byte, txID uint16, qname dnsmessage.Name, qtype dnsmessage.Type) ([]netip.Addr, bool, error) {
	if len(packet) > math.MaxUint16 {
		return nil, false, errors.New("dns query exceeds TCP frame limit")
	}
	attemptCtx, cancel := context.WithTimeout(ctx, dnsAttemptTimeout)
	defer cancel()

	tcpConn, err := t.net.DialContextTCPAddrPort(attemptCtx, netip.AddrPortFrom(server, 53))
	if err != nil {
		if attemptErr := attemptCtx.Err(); attemptErr != nil {
			return nil, false, attemptErr
		}
		return nil, false, err
	}
	defer tcpConn.Close()

	stopCancel := context.AfterFunc(attemptCtx, func() { _ = tcpConn.Close() })
	defer stopCancel()

	frame := make([]byte, 2+len(packet))
	binary.BigEndian.PutUint16(frame[:2], uint16(len(packet)))
	copy(frame[2:], packet)
	if _, err := tcpConn.Write(frame); err != nil {
		if attemptErr := attemptCtx.Err(); attemptErr != nil {
			return nil, false, attemptErr
		}
		return nil, false, err
	}

	var lenBuf [2]byte
	if _, err := io.ReadFull(tcpConn, lenBuf[:]); err != nil {
		if attemptErr := attemptCtx.Err(); attemptErr != nil {
			return nil, false, attemptErr
		}
		return nil, false, err
	}
	respLen := int(binary.BigEndian.Uint16(lenBuf[:]))
	if respLen == 0 {
		return nil, false, fmt.Errorf("dns server %s returned empty TCP response", server)
	}
	resp := make([]byte, respLen)
	if _, err := io.ReadFull(tcpConn, resp); err != nil {
		if attemptErr := attemptCtx.Err(); attemptErr != nil {
			return nil, false, attemptErr
		}
		return nil, false, err
	}

	addrs, authoritativeEmpty, truncated, matched, err := parseDNSResponse(resp, server, txID, qname, qtype)
	if err != nil {
		return nil, false, err
	}
	if !matched || truncated {
		return nil, false, fmt.Errorf("dns server %s returned invalid TCP response", server)
	}
	return addrs, authoritativeEmpty, nil
}

func parseDNSResponse(packet []byte, server netip.Addr, txID uint16, qname dnsmessage.Name, qtype dnsmessage.Type) ([]netip.Addr, bool, bool, bool, error) {
	var parser dnsmessage.Parser
	hdr, err := parser.Start(packet)
	if err != nil || !hdr.Response || hdr.ID != txID {
		return nil, false, false, false, nil
	}
	matchedQuestion := false
	for {
		q, err := parser.Question()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			break
		}
		if err != nil {
			matchedQuestion = false
			break
		}
		if strings.EqualFold(q.Name.String(), qname.String()) && q.Type == qtype && q.Class == dnsmessage.ClassINET {
			matchedQuestion = true
		}
	}
	if !matchedQuestion {
		return nil, false, false, false, nil
	}
	if hdr.Truncated {
		return nil, false, true, true, nil
	}
	switch hdr.RCode {
	case dnsmessage.RCodeNameError:
		return nil, false, false, true, errDNSNotFound
	case dnsmessage.RCodeSuccess:
		cnames := make(map[string]string)
		records := make(map[string][]netip.Addr)
		for {
			ah, err := parser.AnswerHeader()
			if errors.Is(err, dnsmessage.ErrSectionDone) {
				break
			}
			if err != nil {
				return nil, false, false, true, err
			}
			owner := strings.ToLower(ah.Name.String())
			switch ah.Type {
			case dnsmessage.TypeCNAME:
				r, err := parser.CNAMEResource()
				if err != nil {
					return nil, false, false, true, err
				}
				cnames[owner] = strings.ToLower(r.CNAME.String())
			case dnsmessage.TypeA:
				if qtype != dnsmessage.TypeA {
					if err := parser.SkipAnswer(); err != nil {
						return nil, false, false, true, err
					}
					continue
				}
				r, err := parser.AResource()
				if err != nil {
					return nil, false, false, true, err
				}
				records[owner] = append(records[owner], netip.AddrFrom4(r.A))
			case dnsmessage.TypeAAAA:
				if qtype != dnsmessage.TypeAAAA {
					if err := parser.SkipAnswer(); err != nil {
						return nil, false, false, true, err
					}
					continue
				}
				r, err := parser.AAAAResource()
				if err != nil {
					return nil, false, false, true, err
				}
				records[owner] = append(records[owner], netip.AddrFrom16(r.AAAA).Unmap())
			default:
				if err := parser.SkipAnswer(); err != nil {
					return nil, false, false, true, err
				}
			}
		}
		// Walk CNAME chain (bounded to avoid loops) to collect matching addresses.
		cur := strings.ToLower(qname.String())
		visited := map[string]bool{cur: true}
		for range 16 {
			if addrs := records[cur]; len(addrs) > 0 {
				return addrs, false, false, true, nil
			}
			next, ok := cnames[cur]
			if !ok || visited[next] {
				break
			}
			visited[next] = true
			cur = next
		}
		return nil, true, false, true, nil
	default:
		return nil, false, false, true, fmt.Errorf("dns server %s returned %s", server, hdr.RCode)
	}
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
	if !previous.IsZero() {
		if age := time.Since(previous); age >= 0 && age < 5*time.Second {
			return nil
		}
	}
	if err := t.peer.SendHandshakeInitiation(false); err != nil {
		return errcode.Wrap("wgHandshake", err)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return errcode.Wrap("wgHandshake", ctx.Err())
		case <-t.Done():
			return errcode.New("wgRuntimeClosed")
		case <-ticker.C:
			current, err := t.lastHandshake()
			if err != nil {
				return err
			}
			if !current.IsZero() && !current.Equal(previous) {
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
		return time.Time{}, errcode.Wrap("wgHandshake", err)
	}
	if state.seconds == 0 {
		return time.Time{}, nil
	}
	return time.Unix(state.seconds, state.nanos), nil
}
