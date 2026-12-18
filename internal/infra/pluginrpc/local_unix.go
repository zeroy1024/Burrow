//go:build !windows

package pluginrpc

import (
	"os/exec"
	"syscall"
)

const tcpReset = syscall.ECONNRESET

func hideWindow(*exec.Cmd) {}
