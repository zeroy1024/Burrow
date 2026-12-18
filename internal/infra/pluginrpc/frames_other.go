//go:build !darwin && !linux

package pluginrpc

import (
	"os"
	"os/exec"
)

func prepareFrames(*exec.Cmd) (*frameReader, *os.File) { return nil, nil }
