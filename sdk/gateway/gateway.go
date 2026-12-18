package gateway

import (
	"context"
	"net"
	"sync"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/rpc"
	"github.com/zeroy1024/Burrow/sdk/wgconfig"
)

type GatewayConfig struct {
	Mesh       contract.MeshConfig
	Identity   contract.Identity
	WireGuard  wgconfig.Config
	Credential wgconfig.Credential
}

type Tunnel interface {
	DialContext(context.Context, string, string) (net.Conn, error)
	Probe(context.Context) error
	Done() <-chan struct{}
	Close()
}
type GatewayFactory func(context.Context, GatewayConfig, func(contract.Status)) (Tunnel, contract.Status, error)
type DialRequest = contract.DialRequest

// Serve never shares state or keys between different gateway identities.
func Serve(id string, open GatewayFactory) {
	var mu sync.Mutex
	var node Tunnel
	var started bool
	descriptor := contract.OfficialProvider(id)
	if descriptor.Type != "gateway" || open == nil {
		return
	}
	rpc.Serve(id, &descriptor, func(ctx context.Context, p *rpc.Peer, r rpc.Request, c net.Conn) (any, error) {
		if r.Method == "gateway.open" && c == nil {
			mu.Lock()
			if started {
				mu.Unlock()
				return nil, contract.ErrProtocol
			}
			started = true
			mu.Unlock()
			var cfg GatewayConfig
			if err := r.Decode(&cfg); err != nil {
				return nil, err
			}
			cfg.Identity.Save = func(ctx context.Context, state []byte) error {
				return p.Call(ctx, "identity.save", state, nil)
			}
			report := func(s contract.Status) {
				if p.Call(p.Context(), "gateway.status", s, nil) != nil {
					p.Close()
				}
			}
			// The pool owns the node lifetime, not the open request.
			t, s, err := open(p.Context(), cfg, report)
			if err != nil {
				return nil, err
			}
			if t == nil {
				return nil, contract.ErrProtocol
			}
			mu.Lock()
			node = t
			mu.Unlock()
			go func() { <-t.Done(); p.Close() }()
			return s, nil
		}
		mu.Lock()
		t := node
		mu.Unlock()
		if t == nil {
			return nil, contract.ErrProtocol
		}
		switch {
		case r.Method == "gateway.probe" && c == nil:
			return nil, t.Probe(ctx)
		case r.Method == "gateway.dial" && c != nil:
			var req DialRequest
			if err := r.Decode(&req); err != nil {
				return nil, err
			}
			dst, err := t.DialContext(ctx, req.Network, req.Address)
			if err != nil {
				return nil, err
			}
			go rpc.Relay(p.Context(), c, dst)
			return nil, nil
		}
		return nil, contract.ErrProtocol
	}, func() {
		mu.Lock()
		t := node
		mu.Unlock()
		if t != nil {
			t.Close()
		}
	})
}
