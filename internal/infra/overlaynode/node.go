package overlaynode

import (
	"context"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/gateway"
)

type Identity = contract.Identity
type Status = contract.Status
type Factory = gateway.Factory
type Tunnel = gateway.NodeTunnel

func Start(parent context.Context, kind string, open Factory, cfg contract.MeshConfig, id Identity, report func(Status)) (*Tunnel, Status, error) {
	return gateway.Start(parent, kind, open, cfg, id, report)
}
