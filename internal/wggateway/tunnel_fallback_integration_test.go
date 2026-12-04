//go:build integration

package wggateway

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWireGuardIntegrationTriesAnotherResolvedAddress(t *testing.T) {
	directory := os.Getenv("BURROW_TEST_DIR")
	if directory == "" {
		t.Skip("BURROW_TEST_DIR is required for the Docker WireGuard fixture")
	}
	data, err := os.ReadFile(filepath.Join(directory, "gateway-server.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		WireGuard struct{ Config string }
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(fixture.WireGuard.Config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clear(source) })
	config, credential, err := Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(config.Endpoint)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("expected the integration peer on IPv4 loopback")
	}
	decode := func(value string) []byte {
		data, err := DecodeKey(value)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { clear(data) })
		return data
	}
	var preshared []byte
	if credential.PresharedKey != "" {
		preshared = decode(credential.PresharedKey)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	// The fixture publishes only IPv4. The other resolved address has no peer.
	tunnel, err := openTunnelEndpoints(ctx, config, []string{net.JoinHostPort("::1", port), config.Endpoint},
		decode(credential.PrivateKey), decode(config.PublicKey), preshared)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tunnel.shutdown)
	handshake, err := tunnel.lastHandshake()
	if err != nil || handshake.IsZero() {
		t.Fatalf("the alternate endpoint did not finish a handshake: %v", err)
	}
}
