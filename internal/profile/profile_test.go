package profile

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

func TestForwardRuleBindAddressSOCKSRequiresLoopback(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "::", "192.0.2.10", "2001:db8::1"} {
		rule := ForwardRule{ID: "r1", ListenHost: host, LocalPort: 1080, SOCKS: true}
		if _, err := rule.BindAddress(); !errcode.IsCode(err, "forwardInvalidListenHost") {
			t.Fatalf("SOCKS rule with host %q got err=%v, want forwardInvalidListenHost", host, err)
		}
	}
	for _, host := range []string{"", "127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		rule := ForwardRule{ID: "r1", ListenHost: host, LocalPort: 1080, SOCKS: true}
		if _, err := rule.BindAddress(); err != nil {
			t.Fatalf("SOCKS rule with loopback host %q failed: %v", host, err)
		}
	}
	// Local TCP forwarding continues to support non-loopback listen addresses.
	for _, host := range []string{"0.0.0.0", "::", "192.0.2.10"} {
		rule := ForwardRule{ID: "r2", ListenHost: host, LocalPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80, SOCKS: false}
		if _, err := rule.BindAddress(); err != nil {
			t.Fatalf("local forward rule with host %q failed: %v", host, err)
		}
	}
}

func TestValidateTransferEndpointValidHostAndForwards(t *testing.T) {
	base := func() Endpoint {
		return Endpoint{
			Config: Config{
				ID:   "ep-1",
				Auth: "password",
				SSH: &SSHOptions{
					KeepAlive: 30,
				},
			},
			Protocol: "sftp",
			Name:     "prod",
			Host:     "prod.example.com",
			Port:     22,
			User:     "deploy",
			OS:       SystemUbuntu,
		}
	}
	if err := ValidateTransferEndpoint(base(), true); err != nil {
		t.Fatalf("valid endpoint failed: %v", err)
	}

	for _, badHost := range []string{"bad host", "host/path", "a..b.com", "[::1", "[127.0.0.1]", "example.com:22"} {
		ep := base()
		ep.Host = badHost
		if err := ValidateTransferEndpoint(ep, true); err == nil {
			t.Fatalf("expected error for invalid host %q", badHost)
		}
	}
	if got := NormalizeHost(" [::1] "); got != "::1" {
		t.Fatalf("NormalizeHost([::1]) = %q, want ::1", got)
	}

	epBadEnv := base()
	epBadEnv.SSH.Env = []string{"BAD ENV=1"}
	if err := ValidateTransferEndpoint(epBadEnv, false); err == nil {
		t.Fatal("expected error for invalid SSH.Env")
	}

	// Self-loop and duplicate SSH hop ID in GatewayRoute must be rejected.
	jump := base()
	jump.Protocol = ""
	jump.ID = "jump-1"
	selfRoute := []GatewayHop{{ID: "gw-1", Kind: "ssh", SSH: &jump}}
	epSelf := base()
	epSelf.ID = "jump-1"
	epSelf.GatewayRoute = &selfRoute
	if err := ValidateTransferEndpoint(epSelf, false); err == nil {
		t.Fatal("expected error for self-referencing SSH gateway route")
	}
	dupSSHRoute := []GatewayHop{
		{ID: "gw-1", Kind: "ssh", SSH: &jump},
		{ID: "gw-2", Kind: "ssh", SSH: &jump},
	}
	if err := ValidateRoute(dupSSHRoute); err == nil {
		t.Fatal("expected error for duplicate SSH hop profile ID in route")
	}

	for _, goodHost := range []string{"127.0.0.1", "[::1]", "server-1.example.com."} {
		ep := base()
		ep.Host = goodHost
		if err := ValidateTransferEndpoint(ep, false); err != nil {
			t.Fatalf("expected valid host %q to succeed, got %v", goodHost, err)
		}
	}

	epBadForward := base()
	epBadForward.SSH.Forwards = []ForwardRule{{
		ID:         "f1",
		ListenHost: "0.0.0.0",
		LocalPort:  1080,
		SOCKS:      true,
	}}
	if err := ValidateTransferEndpoint(epBadForward, false); err == nil {
		t.Fatal("expected error for non-loopback SOCKS forward rule on transfer endpoint")
	}

	epDupForward := base()
	epDupForward.SSH.Forwards = []ForwardRule{
		{ID: "dup", LocalPort: 8080, TargetHost: "localhost", TargetPort: 80},
		{ID: "dup", LocalPort: 8081, TargetHost: "localhost", TargetPort: 81},
	}
	if err := ValidateTransferEndpoint(epDupForward, false); err == nil {
		t.Fatal("expected error for duplicate forward rule IDs on transfer endpoint")
	}
}

func TestRouteIdentityGuardsAndSameRoute(t *testing.T) {
	// Must not panic on nil payload pointers, unknown hop kinds, or nil sshStep.
	route := []GatewayHop{
		{ID: "g1", Kind: "wireguard", WG: nil},
		{ID: "g2", Kind: "socks5", SOCKS: nil},
		{ID: "g3", Kind: "ssh", SSH: nil},
		{ID: "g4", Kind: "unknown"},
	}
	id := RouteIdentity(route, "scope", nil)
	if id == "" {
		t.Fatal("expected non-empty RouteIdentity")
	}

	// WireGuard hop with config and SOCKS hop with config produce distinct identities.
	idWithWG := RouteIdentity([]GatewayHop{
		{ID: "g1", Kind: "wireguard", WG: &WireGuardConfig{Endpoint: "127.0.0.1:51820"}},
	}, "scope", nil)
	if idWithWG == id {
		t.Fatal("expected distinct RouteIdentity values")
	}

	empty := []GatewayHop{}
	if SameRoute(nil, &empty) {
		t.Fatal("SameRoute must distinguish nil from non-nil empty slice")
	}
	if SameRoute(&empty, nil) {
		t.Fatal("SameRoute must distinguish non-nil empty slice from nil")
	}
	if !SameRoute(nil, nil) {
		t.Fatal("SameRoute(nil, nil) should be true")
	}
	if !SameRoute(&empty, &[]GatewayHop{}) {
		t.Fatal("SameRoute on two empty routes should be true")
	}
	if !SameRoute(&route, &route) {
		t.Fatal("SameRoute on identical routes with nil hop fields should not panic and return true")
	}
}

func TestForwardTargetValidationAndCanonicalRuleLabels(t *testing.T) {
	for _, good := range []struct {
		host string
		port int
		want string
	}{
		{"127.0.0.1", 8080, "127.0.0.1:8080"},
		{"[::1]", 8080, "[::1]:8080"},
		{"::1", 8080, "[::1]:8080"},
		{"Example.COM", 443, "example.com:443"},
		{"server-1.example.com.", 22, "server-1.example.com.:22"},
		{"xn--bcher-kva.example", 80, "xn--bcher-kva.example:80"},
	} {
		got, err := ForwardTarget(good.host, good.port)
		if err != nil || got != good.want {
			t.Fatalf("ForwardTarget(%q, %d) = (%q, %v), want (%q, nil)", good.host, good.port, got, err, good.want)
		}
	}
	for _, bad := range []struct {
		host string
		port int
	}{
		{"", 80},
		{"example.com", 0},
		{"example.com", 65536},
		{"fe80::1%eth0", 80},
		{"[fe80::1%eth0]", 80},
		{"127.0.0.1%lo0", 80},
		{"[127.0.0.1]", 80},
		{"[example.com]", 80},
		{".", 80},
		{"a..b.test", 80},
		{"-bad.test", 80},
		{"bad-.test", 80},
		{"bücher.example", 80},
		{strings.Repeat("a", 64) + ".test", 80},
		{strings.Repeat("a.", 127) + "a", 80},
	} {
		if _, err := ForwardTarget(bad.host, bad.port); !errcode.IsCode(err, "forwardInvalidTarget") {
			t.Fatalf("ForwardTarget(%q, %d) got %v, want forwardInvalidTarget", bad.host, bad.port, err)
		}
	}

	local := ForwardRule{ID: "r1"}
	if local.Kind() != "local" || local.Title() != "local" {
		t.Fatalf("local rule Kind/Title = (%q, %q), want (local, local)", local.Kind(), local.Title())
	}
	socks := ForwardRule{ID: "r2", SOCKS: true}
	if socks.Kind() != "socks" || socks.Title() != "socks" {
		t.Fatalf("socks rule Kind/Title = (%q, %q), want (socks, socks)", socks.Kind(), socks.Title())
	}
	named := ForwardRule{ID: "r3", Name: "db", SOCKS: true}
	if named.Title() != "db" {
		t.Fatalf("named rule Title = %q, want db", named.Title())
	}
}

func TestWireGuardPublicKeyRFC7748(t *testing.T) {
	privBytes, err := hex.DecodeString("77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a")
	if err != nil {
		t.Fatal(err)
	}
	wantPubBytes, err := hex.DecodeString("8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a")
	if err != nil {
		t.Fatal(err)
	}
	got, err := WireGuardPublicKey(base64.StdEncoding.EncodeToString(privBytes))
	if err != nil {
		t.Fatalf("WireGuardPublicKey: %v", err)
	}
	if want := base64.StdEncoding.EncodeToString(wantPubBytes); got != want {
		t.Fatalf("WireGuardPublicKey = %q, want %q", got, want)
	}
}
