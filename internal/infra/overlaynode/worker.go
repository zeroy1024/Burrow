package overlaynode

import "github.com/zeroy1024/Burrow/sdk/gateway"

func Serve(kind string, factory Factory) { gateway.ServeMesh(kind, factory) }
