package main

import (
	"log"

	"github.com/zeroy1024/Burrow/core/app"
)

func main() {
	app.PrepareProcessEnv()
	if err := runDesktop(); err != nil {
		log.Fatal(err)
	}
}
