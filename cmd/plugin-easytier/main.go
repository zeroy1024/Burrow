package main

import (
	"github.com/zeroy1024/Burrow/internal/infra/mesh"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/gateway"
)

func main() { gateway.ServeMesh(contract.EasyTier, mesh.OpenEasy) }
