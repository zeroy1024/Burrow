package tsnode

import (
	"net/netip"
	"testing"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
)

func TestTailTargetOnlyAdvertisedDestinations(t *testing.T) {
	routes := views.SliceOf([]netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("0.0.0.0/0")})
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		{}: {DNSName: "dev.lab.invalid.", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.1.2"), netip.MustParseAddr("fd7a:115c:a1e0::1")}, PrimaryRoutes: &routes},
	}}
	for _, tc := range []struct{ network, dest, want string }{
		{"tcp", "DEV:22", "100.64.1.2:22"},
		{"tcp6", "dev.lab.invalid.:22", "[fd7a:115c:a1e0::1]:22"},
		{"tcp", "192.0.2.43:443", "192.0.2.43:443"},
		{"tcp", "100.64.1.2:22", "100.64.1.2:22"},
		{"tcp6", "100.64.1.2:22", ""},
		{"tcp", "127.0.0.1:22", ""},
		{"tcp", "dev.example:22", ""},
		{"tcp", "203.0.113.10:22", ""},
	} {
		got, err := tailTarget(st, tc.network, tc.dest)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s %s: got %q, %v", tc.network, tc.dest, got, err)
		}
	}
}
