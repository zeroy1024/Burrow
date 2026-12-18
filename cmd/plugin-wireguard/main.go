package main

import (
	"context"

	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/gateway"
)

func main() {
	gateway.Serve(contract.WireGuard, func(ctx context.Context, cfg gateway.GatewayConfig, _ func(contract.Status)) (gateway.Tunnel, contract.Status, error) {
		t, err := wggateway.Open(ctx, cfg.WireGuard, cfg.Credential)
		if err != nil {
			return nil, contract.Status{}, err
		}
		return t, contract.Status{Ready: true}, nil
	})
}
