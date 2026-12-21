package main

import (
	"log"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/mcp"
)

func main() {
	app.PrepareProcessEnv()
	if err := runDesktop(mcp.NewServer); err != nil {
		log.Fatal(err)
	}
}
