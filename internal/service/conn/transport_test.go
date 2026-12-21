package conn

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

type stubTransportDriver struct {
	meta  TransportMeta
	chain func(context.Context, TransportChainStep, DialFunc) (TransportLease, error)
}

func (d stubTransportDriver) Meta() TransportMeta { return d.meta }
func (d stubTransportDriver) Chain(ctx context.Context, step TransportChainStep, upstream DialFunc) (TransportLease, error) {
	return d.chain(ctx, step, upstream)
}

func TestTransportRegistryPeerMetadataAndDirectLease(t *testing.T) {
	calledBase := false
	s := New(Options{
		BaseDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			calledBase = true
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		},
	})
	defer s.CloseAll()

	expected := []TransportMeta{
		{Kind: TransportKindDirect, RootOnly: true, ExtensionID: ""},
		{Kind: "wireguard", RootOnly: true, ExtensionID: "wireguard"},
		{Kind: "easytier", RootOnly: true, ExtensionID: "easytier"},
		{Kind: "zerotier", RootOnly: true, ExtensionID: "zerotier"},
		{Kind: "tailscale", RootOnly: true, ExtensionID: "tailscale"},
		{Kind: "ssh", RootOnly: false, ExtensionID: ""},
		{Kind: "socks5", RootOnly: false, ExtensionID: ""},
	}
	for _, want := range expected {
		driver, ok := s.TransportDriver(want.Kind)
		if !ok {
			t.Fatalf("missing transport driver %q", want.Kind)
		}
		if got := driver.Meta(); got != want {
			t.Fatalf("driver %q meta = %+v, want %+v", want.Kind, got, want)
		}
	}

	lease, err := s.AcquireTransport(t.Context(), ScopeTerminal, nil, "")
	if err != nil {
		t.Fatalf("AcquireTransport(direct): %v", err)
	}
	defer lease.Release()
	if !lease.Direct || lease.Dial == nil {
		t.Fatalf("expected non-nil Direct lease, got %+v", lease)
	}
	c, err := lease.Dial(t.Context(), "tcp", "example.invalid:22")
	if err != nil {
		t.Fatalf("direct dial: %v", err)
	}
	_ = c.Close()
	if !calledBase {
		t.Fatal("direct transport did not use BaseDialContext")
	}
}

func TestTransportCustomDriverExtensionAndRootOnlyEnforcement(t *testing.T) {
	s := New(Options{})
	defer s.CloseAll()

	var order []string
	s.RegisterTransport(stubTransportDriver{
		meta: TransportMeta{Kind: "custom-root", RootOnly: true},
		chain: func(_ context.Context, _ TransportChainStep, upstream DialFunc) (TransportLease, error) {
			if upstream != nil {
				t.Fatal("root-only driver received non-nil upstream")
			}
			order = append(order, "custom-root")
			return TransportLease{
				Dial: func(_ context.Context, _, _ string) (net.Conn, error) {
					c1, c2 := net.Pipe()
					_ = c2.Close()
					return c1, nil
				},
			}, nil
		},
	})
	s.RegisterTransport(stubTransportDriver{
		meta: TransportMeta{Kind: "custom-relay", RootOnly: false},
		chain: func(_ context.Context, _ TransportChainStep, upstream DialFunc) (TransportLease, error) {
			if upstream == nil {
				t.Fatal("relay driver received nil upstream")
			}
			order = append(order, "custom-relay")
			return TransportLease{Dial: upstream}, nil
		},
	})

	lease, err := s.dialGatewayChain(t.Context(), ScopeTerminal, sshDialPlan{
		route: []profile.GatewayHop{
			{ID: "r1", Kind: "custom-root"},
			{ID: "r2", Kind: "custom-relay"},
		},
	})
	if err != nil {
		t.Fatalf("custom root + relay chain: %v", err)
	}
	lease.Release()
	if len(order) != 2 || order[0] != "custom-root" || order[1] != "custom-relay" {
		t.Fatalf("unexpected chain order: %v", order)
	}

	_, err = s.dialGatewayChain(t.Context(), ScopeTerminal, sshDialPlan{
		route: []profile.GatewayHop{
			{ID: "r2", Kind: "custom-relay"},
			{ID: "r1", Kind: "custom-root"},
		},
	})
	if !errcode.IsCode(err, "messageInvalidGatewaySnapshotIdOrRoutingLoop") {
		t.Fatalf("expected RootOnly rejection on hop 1, got %v", err)
	}
}

func TestCloseTransportKindClosesOnlyTargetKind(t *testing.T) {
	s := New(Options{})
	defer s.CloseAll()
	mkDriver := func(kind string) overlayDriver {
		return func(profile.GatewayHop) (overlayPlan, error) {
			return overlayPlan{
				identity: "node", configKey: "v1",
				open: func(context.Context, func(TunnelStatus)) (OverlayTunnel, TunnelStatus, error) {
					return newFakeWGTunnel(), TunnelStatus{State: TunnelOnline, NodeID: kind}, nil
				},
			}, nil
		}
	}
	s.overlayDrivers["kind-a"] = mkDriver("kind-a")
	s.overlayDrivers["kind-b"] = mkDriver("kind-b")

	la, err := s.acquireOverlay(t.Context(), profile.GatewayHop{Kind: "kind-a", ID: "ga"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer la.release()
	lb, err := s.acquireOverlay(t.Context(), profile.GatewayHop{Kind: "kind-b", ID: "gb"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lb.release()

	s.CloseTransportKind("kind-a")
	waitUntil(t, time.Second, func() bool {
		entries := s.Snapshot().GatewayEntries
		return len(entries) == 1 && entries[0].Kind == "kind-b" && entries[0].Ready
	}, "CloseTransportKind did not isolate target kind")
}
