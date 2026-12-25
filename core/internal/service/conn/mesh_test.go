package conn

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/overlaynode"
)

type fakeMeshTunnel struct {
	done   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

func newFakeMeshTunnel() *fakeMeshTunnel {
	return &fakeMeshTunnel{done: make(chan struct{})}
}

func (f *fakeMeshTunnel) DialContext(context.Context, string, string) (net.Conn, error) {
	c1, c2 := net.Pipe()
	_ = c2.Close()
	return c1, nil
}

func (f *fakeMeshTunnel) Probe(context.Context) error { return nil }
func (f *fakeMeshTunnel) Done() <-chan struct{}       { return f.done }
func (f *fakeMeshTunnel) Close() {
	f.once.Do(func() {
		f.closed.Store(true)
		close(f.done)
	})
}

func TestMeshInProcessSharingStatusConflictAndCycle(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"easytier", "zerotier", "tailscale"} {
		t.Run(kind, func(t *testing.T) {
			var (
				enabled atomic.Bool
				opens   atomic.Int32
				mu      sync.Mutex
				tunnels []*fakeMeshTunnel
			)
			enabled.Store(true)

			var cfg profile.MeshConfig
			switch kind {
			case "easytier":
				cfg = profile.MeshConfig{NetworkName: "lab", IPv4: "10.144.0.1/24", Peers: "tcp://127.0.0.1:11010", CredentialRevision: "rev1"}
			case "zerotier":
				cfg = profile.MeshConfig{NetworkID: "8056c2e21c000001", CredentialRevision: "rev1"}
			case "tailscale":
				cfg = profile.MeshConfig{Hostname: "burrow-ts", CredentialRevision: "rev1"}
			}
			hop := profile.GatewayHop{ID: "gw-" + kind, Name: kind, Kind: kind, Mesh: &cfg}

			svc := New(Options{
				ExtensionEnabled: func(id string) bool {
					return id == kind && enabled.Load()
				},
				MeshIdentity: func(context.Context, string, string, string) (overlaynode.Identity, error) {
					return overlaynode.Identity{Secret: "secret"}, nil
				},
				OpenMesh: func(_ context.Context, gotKind string, _ profile.MeshConfig, _ overlaynode.Identity, report func(overlaynode.Status)) (OverlayTunnel, overlaynode.Status, error) {
					if gotKind != kind {
						t.Errorf("OpenMesh kind = %q, want %q", gotKind, kind)
					}
					opens.Add(1)
					if kind == "tailscale" {
						report(overlaynode.Status{NeedsAuth: true, AuthURL: "https://login.tailscale.invalid/a/123"})
					}
					tun := newFakeMeshTunnel()
					mu.Lock()
					tunnels = append(tunnels, tun)
					mu.Unlock()
					return tun, overlaynode.Status{Ready: true, NodeID: "node-" + kind, VirtualIPs: []string{"100.64.0.1"}}, nil
				},
			})
			defer svc.CloseAll()

			// Concurrent sharing across ScopeTerminal and ScopeAgent reuses one tunnel.
			l1, err := svc.AcquireTransport(ctx, ScopeTerminal, []profile.GatewayHop{hop}, "term")
			if err != nil {
				t.Fatalf("AcquireTransport(terminal): %v", err)
			}
			l2, err := svc.AcquireTransport(ctx, ScopeAgent, []profile.GatewayHop{hop}, "mcp")
			if err != nil {
				l1.Release()
				t.Fatalf("AcquireTransport(mcp): %v", err)
			}
			if opens.Load() != 1 {
				t.Fatalf("expected shared tunnel open=1, got %d", opens.Load())
			}
			st, ok := svc.GatewayTunnel(hop.ID)
			if !ok || st.State != TunnelOnline || st.NodeID != "node-"+kind {
				t.Fatalf("unexpected GatewayTunnel status: ok=%v status=%+v", ok, st)
			}

			// Mutated configKey on same identity must refuse reuse with meshBusy.
			mutated := cfg
			mutated.CredentialRevision = "rev2"
			conflictHop := profile.GatewayHop{ID: hop.ID, Name: kind, Kind: kind, Mesh: &mutated}
			if _, err := svc.AcquireTransport(ctx, ScopeTerminal, []profile.GatewayHop{conflictHop}, ""); !errcode.IsCode(err, "meshBusy") {
				t.Fatalf("conflicting configKey err = %v, want meshBusy", err)
			}

			// Disable extension & close kind -> active tunnel shuts down cleanly.
			enabled.Store(false)
			svc.CloseTransportKind(kind)
			l1.Release()
			l2.Release()

			mu.Lock()
			first := tunnels[0]
			mu.Unlock()
			if !first.closed.Load() {
				t.Fatal("expected tunnel to be closed after CloseTransportKind")
			}
			if entries := svc.Snapshot().GatewayEntries; len(entries) != 0 {
				t.Fatalf("expected 0 pooled entries after CloseTransportKind, got %+v", entries)
			}

			// Re-enable and start a second cycle.
			enabled.Store(true)
			l3, err := svc.AcquireTransport(ctx, ScopeTerminal, []profile.GatewayHop{hop}, "")
			if err != nil {
				t.Fatalf("second cycle AcquireTransport: %v", err)
			}
			l3.Release()
			if opens.Load() != 2 {
				t.Fatalf("expected 2 opens across 2 cycles, got %d", opens.Load())
			}
		})
	}
}
