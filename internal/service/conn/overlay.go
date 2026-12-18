package conn

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
	"github.com/zeroy1024/Burrow/internal/infra/wgconfig"
)

// Drivers prepare a non-secret sharing identity before the pool decides
// whether a new tunnel needs to be opened.
type overlayDriver func(profile.GatewayHop) (overlayPlan, error)

type overlayKey struct {
	kind, identity string
}

type overlayPlan struct {
	identity, configKey string
	conflict, probeOK   errcode.Code
	// Open may report authorization waits before returning the tunnel and
	// its initial status together. Later reports update the live entry.
	open func(context.Context, func(TunnelStatus)) (OverlayTunnel, TunnelStatus, error)
}

type overlayLease struct {
	dial    DialFunc
	release func()
	detail  errcode.Text
}

func (s *Service) acquireOverlay(ctx context.Context, hop profile.GatewayHop, probe bool) (overlayLease, error) {
	driver := s.overlayDrivers[hop.Kind]
	if driver == nil {
		return overlayLease{}, errcode.New("messageUnknownGatewaySnapshotType")
	}
	plan, err := driver(hop)
	if err != nil {
		return overlayLease{}, err
	}
	key := overlayKey{kind: hop.Kind, identity: plan.identity}
	tunnel, release, err := s.gatewayPool.acquireOverlay(ctx, key, hop.ID, plan)
	if err != nil {
		return overlayLease{}, err
	}
	lease := overlayLease{dial: tunnel.DialContext, release: release}
	if probe {
		if err := tunnel.Probe(ctx); err != nil {
			release()
			return overlayLease{}, err
		}
		lease.detail = errcode.Key(plan.probeOK)
		if hop.Mesh != nil {
			if status, ok := s.GatewayTunnel(hop.ID); ok {
				parts := append([]string{}, status.VirtualIPs...)
				if status.NodeID != "" {
					parts = append(parts, status.NodeID)
				}
				if len(parts) > 0 {
					lease.detail = errcode.Concat(" · ", errcode.RawText(strings.Join(parts, ", ")), lease.detail)
				}
			}
		}
	}
	return lease, nil
}

// GatewayTunnel returns live authorization data only for the selected gateway.
func (s *Service) GatewayTunnel(id string) (TunnelStatus, bool) {
	p := s.gatewayPool
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.overlays {
		if entry.gatewayID == id && !entry.closing {
			return entry.status.clone(), true
		}
	}
	return TunnelStatus{}, false
}

func (s TunnelStatus) clone() TunnelStatus {
	s.VirtualIPs = slices.Clone(s.VirtualIPs)
	s.Detail = cloneStatusDetail(s.Detail)
	return s
}

func cloneStatusDetail(t errcode.Text) errcode.Text {
	t.Args = maps.Clone(t.Args)
	t.Parts = slices.Clone(t.Parts)
	for i := range t.Parts {
		t.Parts[i] = cloneStatusDetail(t.Parts[i])
	}
	return t
}

func wireGuardDriver(opts Options) overlayDriver {
	secrets, open := opts.Secrets, opts.OpenWG
	connect := func(ctx context.Context, id string, cfg wgconfig.Config) (OverlayTunnel, error) {
		if secrets == nil {
			return nil, errcode.Errorf("wgReadCredential", ErrSecretNotFound)
		}
		cred, err := secrets.WireGuardCredential(ctx, id, cfg.CredentialRevision)
		if err != nil {
			return nil, errcode.Errorf("wgReadCredential", err)
		}
		defer func() {
			cred.PrivateKey, cred.PresharedKey = "", ""
		}()
		if cred.Revision != cfg.CredentialRevision {
			return nil, errcode.New("wgCredentialChanged")
		}
		if open != nil {
			return open(ctx, cfg, cred)
		}
		tunnel, _, err := pluginrpc.OpenGateway(ctx, opts.Plugins, "wireguard", pluginrpc.GatewayConfig{WireGuard: cfg, Credential: cred}, nil)
		if err != nil {
			return nil, err
		}
		return tunnel, nil
	}
	return func(hop profile.GatewayHop) (overlayPlan, error) {
		if hop.WG == nil {
			return overlayPlan{}, errcode.New("wgRouteFirst")
		}
		if open == nil {
			if err := pluginrpc.Check(opts.Plugins, "wireguard"); err != nil {
				return overlayPlan{}, err
			}
		}
		cfg := *hop.WG
		data, err := json.Marshal(cfg)
		if err != nil {
			return overlayPlan{}, err
		}
		// Devices with the same client and peer keys would compete for the
		// peer's roaming endpoint, even under different gateway IDs.
		return overlayPlan{
			identity:  cfg.Identity(),
			configKey: sha256Hex(data),
			conflict:  errcode.Code("wgConflictingIdentity"),
			probeOK:   errcode.Code("wgHandshakeOK"),
			open: func(ctx context.Context, _ func(TunnelStatus)) (OverlayTunnel, TunnelStatus, error) {
				tunnel, err := connect(ctx, hop.ID, cfg)
				if err != nil {
					return tunnel, TunnelStatus{}, err
				}
				ips := make([]string, len(cfg.Addresses))
				for i, addr := range cfg.Addresses {
					ips[i], _, _ = strings.Cut(addr, "/")
				}
				return tunnel, TunnelStatus{State: TunnelOnline, VirtualIPs: ips}, nil
			},
		}, nil
	}
}
