package wggateway

import (
	"bytes"
	"encoding/base64"
	"net/netip"
	"testing"

	"golang.zx2c4.com/wireguard/device"
)

func deterministicWGKeys(tb testing.TB) (clientPriv, clientPub, peerPub, psk string) {
	tb.Helper()
	clientPriv = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	peerPriv := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	psk = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x33}, 32))
	var err error
	clientPub, err = PublicKey(clientPriv)
	if err != nil {
		tb.Fatal(err)
	}
	peerPub, err = PublicKey(peerPriv)
	if err != nil {
		tb.Fatal(err)
	}
	return clientPriv, clientPub, peerPub, psk
}

func FuzzParse(f *testing.F) {
	clientPriv, _, peerPub, psk := deterministicWGKeys(f)

	validINI := "[Interface]\n" +
		"PrivateKey = " + clientPriv + "\n" +
		"Address = 10.0.0.2/32, fd00::2/128\n" +
		"DNS = 10.0.0.1, fd00::1\n" +
		"MTU = 1420\n" +
		"ListenPort = 51820\n" +
		"\n[Peer]\n" +
		"PublicKey = " + peerPub + "\n" +
		"PresharedKey = " + psk + "\n" +
		"Endpoint = 127.0.0.1:51820\n" +
		"AllowedIPs = 10.0.0.0/24, fd00::/64\n" +
		"PersistentKeepalive = 25\n"

	f.Add([]byte(validINI))
	f.Add([]byte("\xef\xbb\xbf" + validINI))
	f.Add([]byte("[Interface]\nPrivateKey = " + clientPriv + "\nAddress = ::ffff:10.0.0.2/128\n[Peer]\nPublicKey = " + peerPub + "\nEndpoint = [::1]:51820\nAllowedIPs = ::ffff:10.0.0.0/120\nPersistentKeepalive = off\n"))
	f.Add([]byte("[Interface]\nPrivateKey = " + clientPriv + "\nAddress = 10.0.0.2/32\n[Peer]\nPublicKey = " + peerPub + "\nEndpoint = 127.0.0.1:51820\nAllowedIPs = ::ffff:10.0.0.0/24\n"))
	f.Add([]byte("[Interface]\nPrivateKey = " + clientPriv + "\nPostUp = echo hi\n[Peer]\nPublicKey = " + peerPub + "\nEndpoint = 127.0.0.1:51820\nAllowedIPs = 0.0.0.0/0\n"))
	f.Add([]byte("[Interface]\nPrivateKey = AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n[Peer]\nPublicKey = " + peerPub + "\nEndpoint = 127.0.0.1:051820\nAllowedIPs = 0.0.0.0/0\n"))
	f.Add([]byte(""))
	f.Add([]byte("[Interface]\n[Peer]\n[Peer]\n"))
	f.Add([]byte("# comment\n; semicolon\n[Unknown]\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, cred, err := Parse(data)
		if err != nil {
			return
		}
		if len(data) > MaxConfigSize {
			t.Fatalf("Parse accepted config exceeding MaxConfigSize (%d > %d)", len(data), MaxConfigSize)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Parse returned config failing Validate(): %v", err)
		}
		pub, err := PublicKey(cred.PrivateKey)
		if err != nil || pub != cfg.ClientPublicKey {
			t.Fatalf("Parse ClientPublicKey mismatch: got %q, err=%v, want %q", pub, err, cfg.ClientPublicKey)
		}
		if cfg.PublicKey == cfg.ClientPublicKey {
			t.Fatal("Parse accepted identical peer and client public keys")
		}
		if cred.PresharedKey != "" {
			if _, err := DecodeKey(cred.PresharedKey); err != nil {
				t.Fatalf("Parse accepted invalid PresharedKey: %v", err)
			}
		}
		for _, raw := range cfg.AllowedIPs {
			p, err := netip.ParsePrefix(raw)
			if err != nil {
				t.Fatalf("Parse accepted invalid AllowedIPs entry %q: %v", raw, err)
			}
			if p.Addr().Is4In6() && p.Bits() < 96 {
				t.Fatalf("Parse accepted 4-in-6 prefix < 96: %q", raw)
			}
		}
		for _, raw := range cfg.DNS {
			addr, err := netip.ParseAddr(raw)
			if err != nil || !cfg.Allows(addr) {
				t.Fatalf("Parse accepted DNS %q not allowed by AllowedIPs (err=%v)", raw, err)
			}
		}
	})
}

func FuzzConfigValidateAndAllows(f *testing.F) {
	_, clientPub, peerPub, _ := deterministicWGKeys(f)

	f.Add("127.0.0.1:51820", "10.0.0.2/32", "", "10.0.0.0/24", "", "10.0.0.1", 1420, 25, 0, "10.0.0.5")
	f.Add("[::1]:51820", "fd00::2/128", "", "fd00::/64", "", "fd00::1", 1280, 0, 51820, "fd00::5")
	f.Add("vpn.example.com:51820", "::ffff:10.0.0.2/128", "", "::ffff:10.0.0.0/120", "", "::ffff:10.0.0.1", 1420, 0, 0, "10.0.0.5")
	f.Add("127.0.0.1:51820", "10.0.0.2/32", "", "::ffff:10.0.0.0/24", "", "", 1420, 0, 0, "8.8.8.8")
	f.Add("127.0.0.1:51820", "10.0.0.2/32", "", "::ffff:0.0.0.0/95", "", "", 1420, 0, 0, "1.1.1.1")
	f.Add("127.0.0.1:51820", "10.0.0.2/32", "", "::ffff:0.0.0.0/96", "", "", 1420, 0, 0, "1.1.1.1")
	f.Add("127.0.0.1:051820", "10.0.0.2/32", "::ffff:10.0.0.2/128", "10.0.0.0/24", "bad-prefix", "fd00::1", 1279, -1, 65536, "fe80::1%eth0")
	f.Add("127.0.0.1:51820", "10.0.0.2/32", "fd00::2/128", "0.0.0.0/0", "::/0", "10.0.0.1", device.MaxContentSize, 65535, 65535, "::ffff:8.8.8.8")

	fixedProbes := []netip.Addr{
		netip.MustParseAddr("0.0.0.0"),
		netip.MustParseAddr("8.8.8.8"),
		netip.MustParseAddr("10.0.0.1"),
		netip.MustParseAddr("::1"),
		netip.MustParseAddr("2001:db8::1"),
		netip.MustParseAddr("::ffff:10.0.0.1"),
		netip.MustParseAddr("::ffff:8.8.8.8"),
	}

	f.Fuzz(func(t *testing.T, endpoint, addr1, addr2, allow1, allow2, dns1 string, mtu, keepalive, listenPort int, probeIP string) {
		cfg := Config{
			Endpoint:        endpoint,
			PublicKey:       peerPub,
			ClientPublicKey: clientPub,
			MTU:             mtu,
			Keepalive:       keepalive,
			ListenPort:      listenPort,
		}
		if addr1 != "" {
			cfg.Addresses = append(cfg.Addresses, addr1)
		}
		if addr2 != "" {
			cfg.Addresses = append(cfg.Addresses, addr2)
		}
		if allow1 != "" {
			cfg.AllowedIPs = append(cfg.AllowedIPs, allow1)
		}
		if allow2 != "" {
			cfg.AllowedIPs = append(cfg.AllowedIPs, allow2)
		}
		if dns1 != "" {
			cfg.DNS = append(cfg.DNS, dns1)
		}

		validErr := cfg.Validate()
		if cfg.Allows(netip.Addr{}) {
			t.Fatal("Allows accepted invalid zero netip.Addr")
		}

		// Verify rejected/malformed and <96 4-in-6 prefixes never widen Allows or pass Validate.
		for _, raw := range cfg.AllowedIPs {
			p, err := netip.ParsePrefix(raw)
			if err != nil || (p.Addr().Is4In6() && p.Bits() < 96) {
				if validErr == nil {
					t.Fatalf("Validate accepted invalid/widening AllowedIPs %q", raw)
				}
				isolated := Config{AllowedIPs: []string{raw}}
				for _, probe := range fixedProbes {
					if isolated.Allows(probe) {
						t.Fatalf("Allows widened rejected AllowedIPs %q to match %s", raw, probe)
					}
				}
				if parsed, err := netip.ParseAddr(probeIP); err == nil && isolated.Allows(parsed) {
					t.Fatalf("Allows widened rejected AllowedIPs %q to match %s", raw, parsed)
				}
			}
		}

		if probe, err := netip.ParseAddr(probeIP); err == nil {
			got := cfg.Allows(probe)
			unmapped := probe.Unmap()
			if got != cfg.Allows(unmapped) {
				t.Fatalf("Allows(%s) = %v != Allows(%s) = %v", probe, got, unmapped, cfg.Allows(unmapped))
			}
			if unmapped.Is4() {
				mapped := netip.AddrFrom16(unmapped.As16())
				if got != cfg.Allows(mapped) {
					t.Fatalf("Allows(%s) = %v != Allows(%s) = %v", unmapped, got, mapped, cfg.Allows(mapped))
				}
			}
		}
	})
}
