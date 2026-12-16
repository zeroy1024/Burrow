//go:build integration

package mesh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

// Use a separate test build with LWIP_NETIF_LOOPBACK enabled. The production
// library has this option disabled and does not expose a test listener.
func TestZeroVirtualTCP(t *testing.T) {
	if os.Getenv("BURROW_MESH_TEST") != "zt-loopback" {
		t.Skip("requires a loopback-enabled test library")
	}
	var bind func(int32, string, uint16) int32
	var listen func(int32, int32) int32
	var accept func(int32, *byte, int32, *uint16) int32
	if err := bindLibrary("libzt", map[string]any{"zts_bind": &bind, "zts_listen": &listen, "zts_accept": &accept}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := profile.MeshConfig{NetworkID: "ff5a695a6a000000", CredentialRevision: "test"}
	n, s, e := Open(ctx, "zerotier", cfg, Identity{Save: func(context.Context, []byte) error { return nil }}, func(Status) {})
	if e != nil {
		t.Fatal(e)
	}
	defer n.Close()
	api, _ := zeroLibrary()
	fd := api.socket(10, 1, 0)
	if fd < 0 || bind(fd, "::", 23145) != 0 || listen(fd, 1) != 0 {
		t.Fatal("failed to listen on test interface")
	}
	defer api.close(fd)
	errch := make(chan error, 1)
	go func() {
		var buf [46]byte
		var port uint16
		accepted := accept(fd, &buf[0], 46, &port)
		if accepted < 0 {
			errch <- errors.New("accept failed")
			return
		}
		defer api.close(accepted)
		data := make([]byte, 8192)
		for offset := 0; offset < len(data); {
			n := api.read(accepted, &data[offset], uintptr(len(data)-offset))
			if n <= 0 {
				errch <- io.ErrUnexpectedEOF
				return
			}
			offset += n
		}
		if api.write(accepted, &data[0], uintptr(len(data))) != len(data) {
			errch <- io.ErrShortWrite
			return
		}
		errch <- nil
	}()
	c, e := n.DialContext(ctx, "tcp6", net.JoinHostPort(s.VirtualIPs[0], "23145"))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	msg := bytes.Repeat([]byte("burrowzt"), 1024)
	if _, err := c.Write(msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("echo failed: %v", err)
	}
	if err := <-errch; err != nil {
		t.Fatal(err)
	}
}
