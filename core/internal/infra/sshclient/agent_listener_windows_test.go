package sshclient_test

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	winio "github.com/Microsoft/go-winio"
)

func listenTestAgent(t *testing.T) (net.Listener, string) {
	t.Helper()
	address := fmt.Sprintf(`\\.\pipe\burrow-test-agent-%d-%s`, os.Getpid(), filepath.Base(filepath.Dir(t.TempDir())))
	listener, err := winio.ListenPipe(address, nil)
	if err != nil {
		t.Fatalf("listen on test agent pipe: %v", err)
	}
	return listener, address
}
