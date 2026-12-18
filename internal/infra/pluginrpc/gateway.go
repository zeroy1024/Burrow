package pluginrpc

import (
	"context"
	"net"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/gateway"
)

type GatewayConfig = gateway.GatewayConfig
type Tunnel = gateway.Tunnel
type DialRequest = gateway.DialRequest
type gatewayProxy struct{ p *Process }

func (t *gatewayProxy) Done() <-chan struct{} { return t.p.Exited() }
func (t *gatewayProxy) Close()                { t.p.Stop() }
func (t *gatewayProxy) Probe(ctx context.Context) error {
	return t.p.Call(ctx, "gateway.probe", nil, nil)
}
func (t *gatewayProxy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := t.p.Open(ctx, "gateway.dial", DialRequest{Network: network, Address: address}, nil)
	if err == nil {
		t.p.used("network")
	}
	return conn, err
}

func OpenGateway(ctx context.Context, launcher Launcher, id string, cfg GatewayConfig, report func(plugin.Status)) (Tunnel, plugin.Status, error) {
	var status plugin.Status
	if launcher == nil {
		return nil, status, plugin.Missing(id)
	}
	save := cfg.Identity.Save
	p, err := launcher.Start(ctx, id, func(ctx context.Context, _ *Peer, r Request, c net.Conn) (any, error) {
		if c != nil {
			return nil, plugin.ErrProtocol
		}
		switch r.Method {
		case "identity.save":
			var state []byte
			if save == nil || r.Decode(&state) != nil || len(state) == 0 || len(state) > 4<<20 {
				return nil, plugin.ErrProtocol
			}
			defer clear(state)
			return nil, save(ctx, state)
		case "gateway.status":
			var s plugin.Status
			if report == nil || r.Decode(&s) != nil {
				return nil, plugin.ErrProtocol
			}
			report(s)
			return nil, nil
		default:
			return nil, plugin.ErrProtocol
		}
	})
	if err != nil {
		return nil, status, err
	}
	if cfg.Identity.Secret != "" || cfg.Credential.PrivateKey != "" {
		p.used("credentials")
	}
	if len(cfg.Identity.State) > 0 {
		p.used("identity")
	}
	if err = p.Call(ctx, "gateway.open", cfg, &status); err != nil || !status.Ready {
		p.Stop()
		if err == nil {
			err = plugin.ErrProtocol
		}
		return nil, plugin.Status{}, err
	}
	p.used("tunnel")
	return &gatewayProxy{p}, status, nil
}
