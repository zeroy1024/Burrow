package profile

import contract "github.com/zeroy1024/Burrow/sdk/contract"

type MeshConfig = contract.MeshConfig

func IsMesh(kind string) bool { return contract.IsMesh(kind) }
