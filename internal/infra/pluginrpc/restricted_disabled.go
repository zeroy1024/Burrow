//go:build !darwin

package pluginrpc

import "os/exec"

func configureWorker(*exec.Cmd, string, *transportPolicy) (func(), error) { return nil, nil }
