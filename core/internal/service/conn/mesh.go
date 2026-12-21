package conn

import (
	"context"
	"encoding/json"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/mesh"
	"github.com/zeroy1024/Burrow/core/internal/infra/overlaynode"
	"github.com/zeroy1024/Burrow/core/internal/infra/tsnode"
)

func meshStatus(s overlaynode.Status) TunnelStatus {
	status := TunnelStatus{State: TunnelConnecting, VirtualIPs: s.VirtualIPs, NodeID: s.NodeID, AuthURL: s.AuthURL}
	switch {
	case s.NeedsAuth:
		status.State = TunnelNeedsAuth
	case s.Ready:
		status.State = TunnelOnline
	}
	return status
}

func meshFactory(kind string) overlaynode.Factory {
	switch kind {
	case "easytier":
		return mesh.OpenEasy
	case "zerotier":
		return mesh.OpenZero
	case "tailscale":
		return tsnode.Open
	default:
		return nil
	}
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
		factory := meshFactory(hop.Kind)
		if opts.OpenMesh == nil && factory == nil {
			return overlayPlan{}, errcode.New("messageUnknownGatewaySnapshotType")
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
				onStatus := func(s overlaynode.Status) { report(meshStatus(s)) }
				if opts.OpenMesh != nil {
					node, status, e := opts.OpenMesh(ctx, hop.Kind, cfg, id, onStatus)
					if e != nil {
						return nil, TunnelStatus{}, e
					}
					return node, meshStatus(status), nil
				}
				node, status, e := overlaynode.Start(ctx, hop.Kind, factory, cfg, id, onStatus)
				if e != nil {
					return nil, TunnelStatus{}, e
				}
				return node, meshStatus(status), nil
			},
		}, nil
	}
}
