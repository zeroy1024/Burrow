package main

import (
	"github.com/zeroy1024/Burrow/internal/infra/tsnode"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/gateway"
)

func main() { gateway.ServeMesh(contract.Tailscale, tsnode.Open) }
