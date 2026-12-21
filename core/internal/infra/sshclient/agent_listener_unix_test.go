//go:build !windows

package sshclient_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func listenTestAgent(t *testing.T) (net.Listener, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "burrow-ag-")
	if err != nil {
		dir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	address := filepath.Join(dir, "a.sock")
	listener, err := net.Listen("unix", address)
	if err != nil {
		t.Fatalf("listen on test agent socket: %v", err)
	}
	return listener, address
}
