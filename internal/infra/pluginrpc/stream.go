package pluginrpc

import (
	"context"
	"net"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/rpc"
)

type offer = contract.StreamOffer

func attach(ctx context.Context, o offer) (net.Conn, error) { return rpc.Attach(ctx, o) }
func Relay(ctx context.Context, a, b net.Conn)              { rpc.Relay(ctx, a, b) }
func listenLocal() (net.Listener, func(), error)            { return rpc.ListenLocal() }
