// Command plugin-jumpserver owns one site login and its associated streams.
package main

import (
	"github.com/zeroy1024/Burrow/internal/service/jumpserver"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/site"
)

func main() { site.Serve(contract.JumpServer, jumpserver.OpenProvider) }
