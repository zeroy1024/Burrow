package gateway

import (
	"context"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

func ServeMesh(kind string, factory Factory) {
	Serve(kind, func(ctx context.Context, cfg GatewayConfig, report func(contract.Status)) (Tunnel, contract.Status, error) {
		return Start(ctx, kind, factory, cfg.Mesh, cfg.Identity, report)
	})
}
