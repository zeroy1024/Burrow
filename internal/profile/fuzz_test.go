package profile

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/wggateway"
)

func FuzzHostValidation(f *testing.F) {
	seeds := []string{
		"",
		".",
		"..",
		"localhost",
		"prod.example.com",
		"server-1.example.com.",
		"127.0.0.1",
		"::1",
		"[::1]",
		" [::1] ",
		"::ffff:127.0.0.1",
		"[::ffff:127.0.0.1]",
		"[127.0.0.1]",
		"[",
		"]",
		"[]",
		"[::1",
		"::1]",
		"a..b.com",
		"-bad.com",
		"bad-.com",
		"bad host",
		"host/path",
		"example.com:22",
		"fe80::1%eth0",
		strings.Repeat("a", 63) + ".com",
		strings.Repeat("a", 64) + ".com",
		strings.Repeat("a.", 127) + "a",
		"host\x00",
		"host\r\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, host string) {
		norm := NormalizeHost(host)
		if got := NormalizeHost(norm); got != norm {
			t.Fatalf("NormalizeHost is not idempotent: NormalizeHost(%q) = %q, second = %q", host, norm, got)
		}
		if ValidHost(host) {
			if !ValidHost(norm) {
				t.Fatalf("NormalizeHost invalidated valid host %q -> %q", host, norm)
			}
			if strings.ContainsAny(norm, " \t\r\n\x00[]") {
				t.Fatalf("NormalizeHost(%q) = %q retained forbidden characters", host, norm)
			}
		}
	})
}

func deterministicWGConfig(tb testing.TB) *wggateway.Config {
	tb.Helper()
	clientPriv := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	peerPriv := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	clientPub, err := wggateway.PublicKey(clientPriv)
	if err != nil {
		tb.Fatal(err)
	}
	peerPub, err := wggateway.PublicKey(peerPriv)
	if err != nil {
		tb.Fatal(err)
	}
	return &wggateway.Config{
		Endpoint:           "127.0.0.1:51820",
		PublicKey:          peerPub,
		ClientPublicKey:    clientPub,
		Addresses:          []string{"10.0.0.2/32"},
		AllowedIPs:         []string{"10.0.0.0/24"},
		MTU:                1420,
		CredentialRevision: "rev-1",
	}
}

func FuzzValidateRoute(f *testing.F) {
	jump := &Endpoint{
		Config: Config{ID: "jump-1", Auth: "password"},
		Name:   "bastion",
		Host:   "bastion.example.com",
		Port:   22,
		User:   "ops",
		OS:     SystemUbuntu,
	}
	wg := deterministicWGConfig(f)
	seedRoutes := [][]GatewayHop{
		{},
		{{ID: "gw-1", Kind: "ssh", SSH: jump}},
		{{ID: "gw-1", Kind: "socks5", SOCKS: &SOCKSGateway{Address: "127.0.0.1", Port: 1080}}},
		{
			{ID: "gw-wg", Kind: "wireguard", WG: wg},
			{ID: "gw-ssh", Kind: "ssh", SSH: jump},
		},
		{
			{ID: "gw-ssh", Kind: "ssh", SSH: jump},
			{ID: "gw-wg", Kind: "wireguard", WG: wg},
		},
		{
			{ID: "gw-1", Kind: "ssh", SSH: jump},
			{ID: "gw-2", Kind: "ssh", SSH: jump},
		},
		{{ID: "gw-bad", Kind: "unknown"}},
		{{ID: "gw-nil", Kind: "ssh", SSH: nil}},
	}
	for _, r := range seedRoutes {
		if data, err := json.Marshal(r); err == nil {
			f.Add(data)
		}
	}
	f.Add([]byte("null"))
	f.Add([]byte("[]"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		var route []GatewayHop
		if err := json.Unmarshal(raw, &route); err != nil {
			return
		}
		_ = RouteIdentity(route, "fuzz", nil)
		if !SameRoute(&route, &route) {
			t.Fatal("SameRoute returned false for identical route")
		}
		if err := ValidateRoute(route); err != nil {
			return
		}
		if len(route) > maxGatewayHops {
			t.Fatalf("ValidateRoute accepted %d hops > %d", len(route), maxGatewayHops)
		}
		seenID := make(map[string]bool, len(route))
		seenSSH := make(map[string]bool)
		for i, hop := range route {
			if hop.ID == "" || seenID[hop.ID] {
				t.Fatalf("ValidateRoute accepted empty or duplicate hop ID %q", hop.ID)
			}
			seenID[hop.ID] = true
			switch hop.Kind {
			case "wireguard":
				if i != 0 || hop.WG == nil {
					t.Fatalf("ValidateRoute accepted invalid wireguard hop at index %d", i)
				}
				if err := hop.WG.Validate(); err != nil {
					t.Fatalf("ValidateRoute accepted invalid WG config: %v", err)
				}
			case "ssh":
				if hop.SSH == nil || !ValidHost(hop.SSH.Host) || hop.SSH.GatewayRoute != nil || seenSSH[hop.SSH.ID] {
					t.Fatalf("ValidateRoute accepted invalid SSH hop: %+v", hop)
				}
				seenSSH[hop.SSH.ID] = true
			case "socks5":
				if hop.SOCKS == nil || !ValidHost(hop.SOCKS.Address) {
					t.Fatalf("ValidateRoute accepted invalid SOCKS5 hop: %+v", hop)
				}
			default:
				t.Fatalf("ValidateRoute accepted unknown hop kind %q", hop.Kind)
			}
		}
	})
}

func FuzzValidateTransferEndpoint(f *testing.F) {
	jump := Endpoint{
		Config: Config{ID: "jump-1", Auth: "password"},
		Name:   "bastion",
		Host:   "bastion.example.com",
		Port:   22,
		User:   "ops",
		OS:     SystemUbuntu,
	}
	validRoute := []GatewayHop{{ID: "gw-1", Kind: "ssh", SSH: &jump}}
	selfLoop := []GatewayHop{{ID: "gw-1", Kind: "ssh", SSH: &jump}}

	seeds := []struct {
		ep    Endpoint
		files bool
	}{
		{
			ep: Endpoint{
				Config: Config{
					ID:           "ep-1",
					Auth:         "password",
					GatewayRoute: &validRoute,
					SSH: &SSHOptions{
						KeepAlive:   30,
						HealthCheck: 60,
						Env:         []string{"LANG=en_US.UTF-8"},
						Forwards: []ForwardRule{
							{ID: "f1", ListenHost: "127.0.0.1", LocalPort: 1080, SOCKS: true},
							{ID: "f2", ListenHost: "0.0.0.0", LocalPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80},
						},
					},
					Files: &FileOptions{Encoding: "UTF-8"},
				},
				Protocol: "sftp",
				Name:     "prod",
				Host:     "[::1]",
				Port:     22,
				User:     "deploy",
				OS:       SystemUbuntu,
			},
			files: true,
		},
		{
			ep: Endpoint{
				Config: Config{
					ID:    "ep-ftp",
					Auth:  "anonymous",
					Files: &FileOptions{Encoding: "GBK", FTPMode: "passive", FTPTLS: "explicit"},
				},
				Protocol: "ftp",
				Name:     "archive",
				Host:     "ftp.example.com",
				Port:     21,
				User:     "anonymous",
				OS:       SystemLinux,
			},
			files: true,
		},
		{
			ep: Endpoint{
				Config: Config{ID: "jump-1", Auth: "key", KeyID: "mykey", GatewayRoute: &selfLoop},
				Name:   "self-loop",
				Host:   "127.0.0.1",
				Port:   22,
				User:   "root",
				OS:     SystemDebian,
			},
			files: false,
		},
		{
			ep: Endpoint{
				Config: Config{ID: "ep-badkey", Auth: "key", KeyID: "../escape"},
				Name:   "badkey",
				Host:   "127.0.0.1",
				Port:   22,
				User:   "root",
				OS:     SystemUbuntu,
			},
			files: false,
		},
	}
	for _, s := range seeds {
		if data, err := json.Marshal(s.ep); err == nil {
			f.Add(data, s.files)
		}
	}

	f.Fuzz(func(t *testing.T, raw []byte, files bool) {
		var ep Endpoint
		if err := json.Unmarshal(raw, &ep); err != nil {
			return
		}
		if err := ValidateTransferEndpoint(ep, files); err != nil {
			return
		}
		if !ValidHost(ep.Host) || !ValidHost(NormalizeHost(ep.Host)) {
			t.Fatalf("ValidateTransferEndpoint accepted invalid host %q", ep.Host)
		}
		if ep.Port < 1 || ep.Port > 65535 || ep.ID == "" || strings.TrimSpace(ep.Name) == "" {
			t.Fatalf("ValidateTransferEndpoint accepted invalid basic fields: %+v", ep)
		}
		if strings.ContainsAny(ep.Host+ep.User, "\r\n\x00") {
			t.Fatalf("ValidateTransferEndpoint accepted control characters in host/user")
		}
		if ep.GatewayRoute != nil {
			if err := ValidateRoute(*ep.GatewayRoute); err != nil {
				t.Fatalf("ValidateTransferEndpoint accepted invalid GatewayRoute: %v", err)
			}
			for _, hop := range *ep.GatewayRoute {
				if hop.Kind == "ssh" && hop.SSH != nil && hop.SSH.ID == ep.ID {
					t.Fatalf("ValidateTransferEndpoint accepted self-referencing SSH hop %q", ep.ID)
				}
			}
		}
		if ep.SSH != nil {
			for _, rule := range ep.SSH.Forwards {
				bind, err := rule.BindAddress()
				if err != nil {
					t.Fatalf("ValidateTransferEndpoint accepted invalid forward BindAddress: %v", err)
				}
				if rule.SOCKS && !bind.Addr().IsLoopback() {
					t.Fatalf("ValidateTransferEndpoint accepted non-loopback SOCKS bind %s", bind)
				}
				if _, err := rule.Target(); err != nil {
					t.Fatalf("ValidateTransferEndpoint accepted invalid forward Target: %v", err)
				}
			}
		}
	})
}
