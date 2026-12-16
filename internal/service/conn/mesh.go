package conn

import (
	"context"
	"encoding/json"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/mesh"
)

func meshStatus(s mesh.Status) TunnelStatus {
	status := TunnelStatus{State: TunnelConnecting, VirtualIPs: s.VirtualIPs, NodeID: s.NodeID, AuthURL: s.AuthURL}
	switch {
	case s.NeedsAuth:
		status.State = TunnelNeedsAuth
	case s.Ready:
		status.State = TunnelOnline
	}
	return status
}

func meshDriver(opts Options) overlayDriver {
	return func(hop profile.GatewayHop) (overlayPlan, error) {
		if hop.Mesh == nil {
			return overlayPlan{}, errcode.New("meshInvalidConfig")
		}
		cfg := *hop.Mesh
		if err := cfg.Validate(hop.Kind); err != nil {
			return overlayPlan{}, err
		}
		data, err := json.Marshal(cfg)
		if err != nil {
			return overlayPlan{}, err
		}
		return overlayPlan{
			identity: hop.ID, configKey: sha256Hex(data), conflict: errcode.Code("meshBusy"), probeOK: errcode.Code("meshConnected"),
			open: func(ctx context.Context, report func(TunnelStatus)) (OverlayTunnel, TunnelStatus, error) {
				if opts.MeshIdentity == nil {
					return nil, TunnelStatus{}, ErrSecretNotFound
				}
				id, e := opts.MeshIdentity(ctx, hop.ID, hop.Kind, cfg.CredentialRevision)
				if e != nil {
					return nil, TunnelStatus{}, e
				}
				node, status, e := mesh.Open(ctx, hop.Kind, cfg, id, func(s mesh.Status) { report(meshStatus(s)) })
				if e != nil {
					return nil, TunnelStatus{}, e
				}
				return node, meshStatus(status), nil
			},
		}, nil
	}
}
