package main

import (
	"log"

	"github.com/zeroy1024/Burrow/internal/desktop"
	"github.com/zeroy1024/Burrow/internal/infra/tsnode"
	"github.com/zeroy1024/Burrow/internal/mcp"
)

func main() {
	tsnode.SanitizeProcessEnv()
	if err := desktop.Run(mcp.NewServer); err != nil {
		log.Fatal(err)
	}
}
