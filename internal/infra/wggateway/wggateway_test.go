package wggateway

import (
	"bytes"
	"context"
	"encoding/binary"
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
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

func validWGTestConfig(t *testing.T) (Config, Credential) {
	t.Helper()
	priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	clientPub, err := PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	peerPriv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPub, err := PublicKey(peerPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Endpoint:           "127.0.0.1:51820",
		PublicKey:          peerPub,
		ClientPublicKey:    clientPub,
		Addresses:          []string{"10.0.0.2/32"},
		AllowedIPs:         []string{"10.0.0.0/24"},
		DNS:                []string{"10.0.0.1"},
		MTU:                1420,
		CredentialRevision: "rev1",
	}
	cred := Credential{Revision: "rev1", PrivateKey: priv}
	return cfg, cred
}

type fakeHalfCloseConn struct {
	net.Conn
	closeWriteCalled bool
	mu               sync.Mutex
	reads            int
	closed           bool
}

func (f *fakeHalfCloseConn) Read(p []byte) (int, error) {
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	return f.Conn.Read(p)
}

func (f *fakeHalfCloseConn) CloseWrite() error {
	f.mu.Lock()
	f.closeWriteCalled = true
	f.mu.Unlock()
	return nil
}

func (f *fakeHalfCloseConn) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return f.Conn.Close()
}

func TestStreamCloseGuardsReadAndSetReadDeadline(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close()

	tunnel := &Tunnel{}
	tunnel.settled = sync.NewCond(&tunnel.mu)
	hc := &fakeHalfCloseConn{Conn: c1}
	s := &stream{Conn: hc, tunnel: tunnel}

	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := s.Read(buf)
		readErr <- err
	}()
	time.Sleep(20 * time.Millisecond)

	if err := s.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}
	select {
	case err := <-readErr:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("blocked Read after Close returned %v, want net.ErrClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked Read did not unblock on Close")
	}

	if _, err := s.Read(make([]byte, 8)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Read after Close returned %v, want net.ErrClosed", err)
	}
	if err := s.SetReadDeadline(time.Now().Add(time.Second)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("SetReadDeadline after Close returned %v, want net.ErrClosed", err)
	}
	if err := s.SetDeadline(time.Now().Add(time.Second)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("SetDeadline after Close returned %v, want net.ErrClosed", err)
	}

	// Peer closes to let drain finish cleanly without waiting closeGrace.
	c2.Close()
	tunnel.mu.Lock()
	for tunnel.closing > 0 {
		tunnel.settled.Wait()
	}
	tunnel.mu.Unlock()
}

func TestConfigValidateUnmapCanonicalPortAndDNSFamily(t *testing.T) {
	cfg, _ := validWGTestConfig(t)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid config failed: %v", err)
	}

	// Non-canonical ports rejected.
	for _, ep := range []string{"127.0.0.1:051820", "127.0.0.1:+51820"} {
		c := cfg
		c.Endpoint = ep
		if err := c.Validate(); !errcode.IsCode(err, "wgInvalidEndpoint") {
			t.Fatalf("endpoint %q got err=%v, want wgInvalidEndpoint", ep, err)
		}
	}

	// IPv4-mapped IPv6 addresses are unmapped consistently.
	mapped := cfg
	mapped.Addresses = []string{"::ffff:10.0.0.2/128"}
	mapped.AllowedIPs = []string{"::ffff:10.0.0.0/120"}
	mapped.DNS = []string{"::ffff:10.0.0.1"}
	if err := mapped.Validate(); err != nil {
		t.Fatalf("IPv4-mapped IPv6 config failed: %v", err)
	}
	if !mapped.Allows(netip.MustParseAddr("10.0.0.5")) || !mapped.Allows(netip.MustParseAddr("::ffff:10.0.0.5")) {
		t.Fatal("Allows failed to match unmapped IPv4-mapped IPv6 address")
	}

	// M7: IPv4-mapped IPv6 AllowedIPs with prefix length < 96 must be rejected (not widened to 0.0.0.0/0).
	badMapped := cfg
	badMapped.AllowedIPs = []string{"::ffff:10.0.0.0/24"}
	if err := badMapped.Validate(); !errcode.IsCode(err, "wgInvalidAllowedIPs") {
		t.Fatalf("IPv4-mapped IPv6 prefix < 96 got err=%v, want wgInvalidAllowedIPs", err)
	}
	if badMapped.Allows(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("Allows widened ::ffff:10.0.0.0/24 to allow 8.8.8.8")
	}

	// Duplicate after unmapping is rejected.
	dup := cfg
	dup.Addresses = []string{"10.0.0.2/32", "::ffff:10.0.0.2/128"}
	if err := dup.Validate(); !errcode.IsCode(err, "wgInvalidAddress") {
		t.Fatalf("duplicate unmapped address got err=%v, want wgInvalidAddress", err)
	}

	// DNS address family must match Addresses.
	v6DNS := cfg
	v6DNS.AllowedIPs = []string{"10.0.0.0/24", "fd00::/64"}
	v6DNS.DNS = []string{"fd00::1"}
	if err := v6DNS.Validate(); !errcode.IsCode(err, "wgInvalidDNS") {
		t.Fatalf("IPv6 DNS with IPv4-only Addresses got err=%v, want wgInvalidDNS", err)
	}

	v4DNS := cfg
	v4DNS.Addresses = []string{"fd00::2/128"}
	v4DNS.AllowedIPs = []string{"10.0.0.0/24", "fd00::/64"}
	v4DNS.DNS = []string{"10.0.0.1"}
	if err := v4DNS.Validate(); !errcode.IsCode(err, "wgInvalidDNS") {
		t.Fatalf("IPv4 DNS with IPv6-only Addresses got err=%v, want wgInvalidDNS", err)
	}

	dual := cfg
	dual.Addresses = []string{"10.0.0.2/32", "fd00::2/128"}
	dual.AllowedIPs = []string{"10.0.0.0/24", "fd00::/64"}
	dual.DNS = []string{"10.0.0.1", "fd00::1"}
	if err := dual.Validate(); err != nil {
		t.Fatalf("dual-stack DNS failed: %v", err)
	}
}

func TestParseStripsBOMAndAcceptsKeepaliveOff(t *testing.T) {
	cfg, cred := validWGTestConfig(t)
	ini := "\xef\xbb\xbf[Interface]\n" +
		"PrivateKey = " + cred.PrivateKey + "\n" +
		"Address = " + cfg.Addresses[0] + "\n" +
		"DNS = " + cfg.DNS[0] + "\n" +
		"\n" +
		"[Peer]\n" +
		"PublicKey = " + cfg.PublicKey + "\n" +
		"Endpoint = " + cfg.Endpoint + "\n" +
		"AllowedIPs = " + cfg.AllowedIPs[0] + "\n" +
		"PersistentKeepalive = off\n"

	parsed, parsedCred, err := Parse([]byte(ini))
	if err != nil {
		t.Fatalf("Parse with BOM and PersistentKeepalive=off failed: %v", err)
	}
	if parsed.Keepalive != 0 || parsedCred.PrivateKey != cred.PrivateKey {
		t.Fatalf("unexpected parsed result: keepalive=%d", parsed.Keepalive)
	}
	iniUpper := bytes.ReplaceAll([]byte(ini), []byte("= off"), []byte("= OFF"))
	parsedUpper, _, err := Parse(iniUpper)
	if err != nil || parsedUpper.Keepalive != 0 {
		t.Fatalf("Parse with PersistentKeepalive=OFF failed: %v", err)
	}
}

func TestOpenCanceledContextAndDialContextPreFilter(t *testing.T) {
	cfg, cred := validWGTestConfig(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if tunnel, err := Open(ctx, cfg, cred); err == nil {
		tunnel.Close()
		t.Fatal("Open should fail when context is canceled")
	}

	// Open a real netstack tunnel (single loopback endpoint does not probe) and verify
	// DialContext error paths and pre-filtering.
	tunnel, err := Open(t.Context(), cfg, cred)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer tunnel.Close()

	if _, err := tunnel.DialContext(t.Context(), "udp", "10.0.0.1:53"); !errcode.IsCode(err, "wgUnsupportedNetwork") {
		t.Fatalf("expected wgUnsupportedNetwork for udp, got %v", err)
	}
	if _, err := tunnel.DialContext(t.Context(), "tcp", "192.0.2.1:22"); !errcode.IsCode(err, "wgTargetOutsideAllowedIPs") {
		t.Fatalf("expected wgTargetOutsideAllowedIPs for disallowed IP, got %v", err)
	}
	if _, err := tunnel.DialContext(t.Context(), "tcp6", "10.0.0.1:22"); !errcode.IsCode(err, "wgTargetOutsideAllowedIPs") {
		t.Fatalf("expected wgTargetOutsideAllowedIPs for tcp6 on IPv4 target, got %v", err)
	}
	// IPv4-mapped IPv6 literal is unmapped and rejected if tcp6-only or dialed if tcp.
	if _, err := tunnel.DialContext(t.Context(), "tcp6", "[::ffff:10.0.0.1]:22"); !errcode.IsCode(err, "wgTargetOutsideAllowedIPs") {
		t.Fatalf("expected wgTargetOutsideAllowedIPs for tcp6 on mapped IPv4, got %v", err)
	}
}

func TestConfigValidateRejectsMTUAboveWireGuardMaxContentSize(t *testing.T) {
	if profile.MaxWireGuardMTU != device.MaxContentSize {
		t.Fatalf("profile.MaxWireGuardMTU = %d, want device.MaxContentSize (%d)", profile.MaxWireGuardMTU, device.MaxContentSize)
	}
	cfg, _ := validWGTestConfig(t)
	cfg.MTU = device.MaxContentSize
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate rejected MaxContentSize MTU %d: %v", cfg.MTU, err)
	}
	cfg.MTU = device.MaxContentSize + 1
	if err := cfg.Validate(); !errcode.IsCode(err, "wgInvalidMTU") {
		t.Fatalf("Validate accepted MTU %d exceeding MaxContentSize (%d): got %v", cfg.MTU, device.MaxContentSize, err)
	}
}

func TestDialContextDNSCancellationReturnsPromptly(t *testing.T) {
	cfg, cred := validWGTestConfig(t)
	tunnel, err := Open(t.Context(), cfg, cred)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer tunnel.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = tunnel.DialContext(ctx, "tcp", "unreachable.internal:22")
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("DialContext unexpectedly succeeded against unreachable DNS")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DialContext err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > time.Second {
		t.Fatalf("DNS cancellation took %v, expected prompt cancellation (< 1s)", elapsed)
	}
}

func startLoopbackWGPeer(t *testing.T, clientAddresses, clientAllowedIPs, clientDNS []string, peerAddresses []netip.Addr) (*Tunnel, *netstack.Net) {
	t.Helper()
	clientPriv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	clientPub, err := PublicKey(clientPriv)
	if err != nil {
		t.Fatal(err)
	}
	peerPriv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPub, err := PublicKey(peerPriv)
	if err != nil {
		t.Fatal(err)
	}

	peerTun, peerNet, err := netstack.CreateNetTUN(peerAddresses, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	peerDev := device.NewDevice(peerTun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(func() {
		peerDev.Down()
		peerDev.Close()
	})
	peerPrivRaw, _ := DecodeKey(peerPriv)
	clientPubRaw, _ := DecodeKey(clientPub)
	var peerIPC bytes.Buffer
	fmt.Fprintf(&peerIPC, "private_key=%s\nlisten_port=0\nreplace_peers=true\npublic_key=%s\n",
		hex.EncodeToString(peerPrivRaw), hex.EncodeToString(clientPubRaw))
	for _, cidr := range clientAddresses {
		p := netip.MustParsePrefix(cidr)
		fmt.Fprintf(&peerIPC, "allowed_ip=%s\n", p.Masked())
	}
	if err := peerDev.IpcSetOperation(bytes.NewReader(peerIPC.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := peerDev.Up(); err != nil {
		t.Fatal(err)
	}
	var gotIPC bytes.Buffer
	if err := peerDev.IpcGetOperation(&gotIPC); err != nil {
		t.Fatal(err)
	}
	var listenPort int
	for _, line := range strings.Split(gotIPC.String(), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k == "listen_port" {
			listenPort, _ = strconv.Atoi(v)
		}
	}
	if listenPort == 0 {
		t.Fatalf("peer listen_port was 0: %s", gotIPC.String())
	}

	cfg := Config{
		Endpoint:           fmt.Sprintf("127.0.0.1:%d", listenPort),
		PublicKey:          peerPub,
		ClientPublicKey:    clientPub,
		Addresses:          clientAddresses,
		AllowedIPs:         clientAllowedIPs,
		DNS:                clientDNS,
		MTU:                1420,
		CredentialRevision: "rev1",
	}
	tunnel, err := Open(t.Context(), cfg, Credential{Revision: "rev1", PrivateKey: clientPriv})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tunnel.Close)
	if err := tunnel.Probe(t.Context()); err != nil {
		t.Fatalf("loopback WireGuard handshake failed: %v", err)
	}
	return tunnel, peerNet
}

func buildDNSTestReply(id uint16, q dnsmessage.Question, truncated bool, a []netip.Addr) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 id,
		Response:           true,
		Authoritative:      true,
		RecursionDesired:   true,
		RecursionAvailable: true,
		Truncated:          truncated,
		RCode:              dnsmessage.RCodeSuccess,
	})
	_ = b.StartQuestions()
	_ = b.Question(q)
	if !truncated {
		_ = b.StartAnswers()
		for _, ip := range a {
			if ip.Is4() {
				_ = b.AResource(dnsmessage.ResourceHeader{
					Name:  q.Name,
					Type:  dnsmessage.TypeA,
					Class: dnsmessage.ClassINET,
					TTL:   60,
				}, dnsmessage.AResource{A: ip.As4()})
			} else {
				_ = b.AAAAResource(dnsmessage.ResourceHeader{
					Name:  q.Name,
					Type:  dnsmessage.TypeAAAA,
					Class: dnsmessage.ClassINET,
					TTL:   60,
				}, dnsmessage.AAAAResource{AAAA: ip.As16()})
			}
		}
	}
	out, _ := b.Finish()
	return out
}

func TestWireGuardDNSTCPFallbackOnTruncatedUDP(t *testing.T) {
	tunnel, peerNet := startLoopbackWGPeer(
		t,
		[]string{"10.0.0.2/32"},
		[]string{"10.0.0.0/24"},
		[]string{"10.0.0.1"},
		[]netip.Addr{netip.MustParseAddr("10.0.0.1")},
	)

	udpSock, err := peerNet.ListenUDPAddrPort(netip.MustParseAddrPort("10.0.0.1:53"))
	if err != nil {
		t.Fatal(err)
	}
	defer udpSock.Close()
	tcpLn, err := peerNet.ListenTCPAddrPort(netip.MustParseAddrPort("10.0.0.1:53"))
	if err != nil {
		t.Fatal(err)
	}
	defer tcpLn.Close()

	var tcpHits atomic.Int32
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := udpSock.ReadFrom(buf)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			hdr, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			reply := buildDNSTestReply(hdr.ID, q, true, nil)
			_, _ = udpSock.WriteTo(reply, addr)
		}
	}()
	go func() {
		for {
			conn, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var lb [2]byte
				if _, err := io.ReadFull(c, lb[:]); err != nil {
					return
				}
				req := make([]byte, binary.BigEndian.Uint16(lb[:]))
				if _, err := io.ReadFull(c, req); err != nil {
					return
				}
				var p dnsmessage.Parser
				hdr, err := p.Start(req)
				if err != nil {
					return
				}
				q, err := p.Question()
				if err != nil {
					return
				}
				tcpHits.Add(1)
				reply := buildDNSTestReply(hdr.ID, q, false, []netip.Addr{netip.MustParseAddr("10.0.0.9")})
				frame := make([]byte, 2+len(reply))
				binary.BigEndian.PutUint16(frame[:2], uint16(len(reply)))
				copy(frame[2:], reply)
				_, _ = c.Write(frame)
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addrs, err := tunnel.resolveHost(ctx, "tcp", "big.internal")
	if err != nil {
		t.Fatalf("resolveHost with truncated UDP failed: %v", err)
	}
	if tcpHits.Load() == 0 {
		t.Fatal("expected TCP DNS fallback after truncated UDP response")
	}
	if len(addrs) != 1 || addrs[0] != netip.MustParseAddr("10.0.0.9") {
		t.Fatalf("resolved addrs = %v, want [10.0.0.9]", addrs)
	}
}

func TestWireGuardDualStackKeepsOtherQueryWhenFastReplyOutsideAllowedIPs(t *testing.T) {
	tunnel, peerNet := startLoopbackWGPeer(
		t,
		[]string{"10.0.0.2/32", "fd00::2/128"},
		[]string{"10.0.0.0/24"},
		[]string{"10.0.0.1"},
		[]netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("fd00::1")},
	)

	udpSock, err := peerNet.ListenUDPAddrPort(netip.MustParseAddrPort("10.0.0.1:53"))
	if err != nil {
		t.Fatal(err)
	}
	defer udpSock.Close()

	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := udpSock.ReadFrom(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			go func(raw []byte, dst net.Addr) {
				var p dnsmessage.Parser
				hdr, err := p.Start(raw)
				if err != nil {
					return
				}
				q, err := p.Question()
				if err != nil {
					return
				}
				switch q.Type {
				case dnsmessage.TypeAAAA:
					// Fast reply outside AllowedIPs (10.0.0.0/24).
					reply := buildDNSTestReply(hdr.ID, q, false, []netip.Addr{netip.MustParseAddr("2001:db8::1")})
					_, _ = udpSock.WriteTo(reply, dst)
				case dnsmessage.TypeA:
					// Slower than dnsDualStackGrace (250ms), but inside AllowedIPs.
					time.Sleep(dnsDualStackGrace + 120*time.Millisecond)
					reply := buildDNSTestReply(hdr.ID, q, false, []netip.Addr{netip.MustParseAddr("10.0.0.7")})
					_, _ = udpSock.WriteTo(reply, dst)
				}
			}(pkt, addr)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addrs, err := tunnel.resolveHost(ctx, "tcp", "dual.internal")
	if err != nil {
		t.Fatalf("resolveHost failed: %v", err)
	}
	want := netip.MustParseAddr("10.0.0.7")
	found := false
	for _, ip := range addrs {
		if ip == want {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("resolveHost addrs = %v; expected allowed IPv4 %s not to be canceled by fast disallowed AAAA", addrs, want)
	}
}

func TestWireGuardDualStackDialFallsBackToSlowFamilyWhenFastFamilyFails(t *testing.T) {
	tunnel, peerNet := startLoopbackWGPeer(
		t,
		[]string{"10.0.0.2/32", "fd00::2/128"},
		[]string{"10.0.0.0/24", "fd00::/64"},
		[]string{"10.0.0.1"},
		[]netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("fd00::1")},
	)

	// Listen ONLY on IPv4 10.0.0.1:2222; IPv6 fd00::1:2222 refuses connections.
	v4Ln, err := peerNet.ListenTCPAddrPort(netip.MustParseAddrPort("10.0.0.1:2222"))
	if err != nil {
		t.Fatal(err)
	}
	defer v4Ln.Close()
	go func() {
		conn, err := v4Ln.Accept()
		if err != nil {
			return
		}
		_, _ = io.WriteString(conn, "OK-V4\n")
		_ = conn.Close()
	}()

	udpSock, err := peerNet.ListenUDPAddrPort(netip.MustParseAddrPort("10.0.0.1:53"))
	if err != nil {
		t.Fatal(err)
	}
	defer udpSock.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := udpSock.ReadFrom(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			go func(raw []byte, dst net.Addr) {
				var p dnsmessage.Parser
				hdr, err := p.Start(raw)
				if err != nil {
					return
				}
				q, err := p.Question()
				if err != nil {
					return
				}
				switch q.Type {
				case dnsmessage.TypeAAAA:
					// Fast allowed IPv6 whose port 2222 refuses connections.
					reply := buildDNSTestReply(hdr.ID, q, false, []netip.Addr{netip.MustParseAddr("fd00::1")})
					_, _ = udpSock.WriteTo(reply, dst)
				case dnsmessage.TypeA:
					// Slow allowed IPv4 arriving after dnsDualStackGrace (250ms).
					time.Sleep(dnsDualStackGrace + 120*time.Millisecond)
					reply := buildDNSTestReply(hdr.ID, q, false, []netip.Addr{netip.MustParseAddr("10.0.0.1")})
					_, _ = udpSock.WriteTo(reply, dst)
				}
			}(pkt, addr)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := tunnel.DialContext(ctx, "tcp", "fallback.internal:2222")
	if err != nil {
		t.Fatalf("DialContext failed to fall back to slow IPv4 family: %v", err)
	}
	defer conn.Close()
	data, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read fallback stream: %v", err)
	}
	if string(data) != "OK-V4\n" {
		t.Fatalf("fallback stream payload = %q, want %q", string(data), "OK-V4\n")
	}
}
