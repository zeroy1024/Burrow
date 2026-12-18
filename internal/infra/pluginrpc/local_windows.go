package pluginrpc

import (
	"golang.org/x/sys/windows"
	"os/exec"
	"syscall"
)

const tcpReset = windows.WSAECONNRESET

func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
