//go:build !windows

package rpc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

func ListenLocal() (net.Listener, func(), error) {
	// A long macOS per-user temp path may exceed sockaddr_un.sun_path.
	base := os.TempDir()
	if len(base) > 80 {
		base = "/tmp"
	}
	return ListenIn(base)
}

func ListenIn(base string) (net.Listener, func(), error) {
	dir, err := os.MkdirTemp(base, "brw-")
	if err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		_ = os.Remove(dir)
		return nil, nil, err
	}
	return l, func() { _ = l.Close(); _ = os.Remove(dir) }, nil
}
func dialLocal(ctx context.Context, addr string) (net.Conn, error) {
	if !filepath.IsAbs(addr) || filepath.Base(addr) != "s" || !strings.HasPrefix(filepath.Base(filepath.Dir(addr)), "brw-") {
		return nil, contract.ErrProtocol
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", addr)
}
