package wggateway

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"golang.zx2c4.com/wireguard/device"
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
