//go:build remote_p0 && (darwin || linux)

package remotep0

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

// A single in-process SOCKS endpoint terminates the synthetic RDP handshake.
// It never opens a connection to the address requested by the client.
func fixtureRDP(c net.Conn, cfg *tls.Config) error {
	defer c.Close()
	expect := func(want []byte) error {
		got := make([]byte, len(want))
		if _, err := io.ReadFull(c, got); err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("unexpected SOCKS exchange %x", got)
		}
		return nil
	}
	if err := expect([]byte{5, 1, 0}); err != nil {
		return err
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return err
	}
	if err := expect([]byte{5, 1, 0, 1, 192, 0, 2, 1, 13, 61}); err != nil {
		return err
	}
	if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 1}); err != nil {
		return err
	}
	var header [4]byte
	if _, err := io.ReadFull(c, header[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint16(header[2:]))
	if header[0] != 3 || n < 19 || n > 512 {
		return fmt.Errorf("invalid TPKT %x", header)
	}
	req := make([]byte, n-4)
	if _, err := io.ReadFull(c, req); err != nil {
		return err
	}
	protocols := binary.LittleEndian.Uint32(req[len(req)-4:])
	if req[1] != 0xe0 || protocols&2 == 0 || protocols & ^uint32(10) != 0 {
		return fmt.Errorf("unexpected X.224 request %x", req)
	}
	if _, err := c.Write(confirm(2)); err != nil {
		return err
	}
	return tls.Server(c, cfg).Handshake()
}

func confirm(protocol byte) []byte {
	return []byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, protocol, 0, 0, 0}
}

func TestIron(t *testing.T) {
	path := os.Getenv("BURROW_P0_LIB")
	if path == "" {
		t.Fatal("set BURROW_P0_LIB to the locally built probe")
	}
	lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	// Keep Rust loaded for process lifetime (thread-local destructors).
	var create func() uintptr
	var free func(uintptr)
	var step func(uintptr, uint32, []byte, uintptr, []byte, uintptr) int32
	purego.RegisterLibFunc(&create, lib, "probe_new")
	purego.RegisterLibFunc(&free, lib, "probe_free")
	purego.RegisterLibFunc(&step, lib, "probe_step")
	run := func(t *testing.T) func(uint32, []byte) ([]byte, int32) {
		handle := create()
		if handle == 0 {
			t.Fatal("no connector")
		}
		t.Cleanup(func() { free(handle) })
		return func(op uint32, input []byte) ([]byte, int32) {
			out := make([]byte, 512)
			size := step(handle, op, input, uintptr(len(input)), out, uintptr(len(out)))
			if size < 0 {
				return nil, size
			}
			return out[:size], size
		}
	}
	for _, host := range []string{"example.com", "wrong.invalid"} {
		t.Run("GatewayTLS/"+host, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cert := httptest.NewTLSServer(http.NotFoundHandler())
			defer cert.Close()
			done := make(chan error, 1)
			svc := conn.New(conn.Options{BaseDialContext: func(context.Context, string, string) (net.Conn, error) {
				client, server := net.Pipe()
				server.SetDeadline(time.Now().Add(5 * time.Second))
				go func() { done <- fixtureRDP(server, cert.TLS) }()
				return client, nil
			}})
			defer svc.CloseAll()
			route := []profile.GatewayHop{{ID: "p0", Name: "test", Kind: "socks5", SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080}}}
			dial, release, err := svc.AcquireGatewayDialer(ctx, conn.ScopeTerminal, route, "p0")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if !svc.ActiveGatewayIDs()["p0"] {
				t.Fatal("missing gateway lease")
			}
			c, err := dial(ctx, "tcp", "192.0.2.1:3389")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			call := run(t)
			req, n := call(0, nil)
			if n <= 0 {
				t.Fatalf("init %d", n)
			}
			if _, err = c.Write(req); err != nil {
				t.Fatal(err)
			}
			reply := make([]byte, 19)
			if _, err = io.ReadFull(c, reply); err != nil {
				t.Fatal(err)
			}
			if _, n = call(1, reply); n != 0 {
				t.Fatalf("confirm %d", n)
			}
			secure := tls.Client(c, &tls.Config{ServerName: host, RootCAs: cert.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs})
			err = secure.HandshakeContext(ctx)
			c.Close()
			peerErr := <-done
			if host == "wrong.invalid" {
				var mismatch x509.HostnameError
				if !errors.As(err, &mismatch) || peerErr == nil {
					t.Fatalf("expected hostname rejection, got %v / %v", err, peerErr)
				}
			} else {
				if err != nil || peerErr != nil {
					t.Fatalf("TLS: %v / %v", err, peerErr)
				}
				if _, n = call(2, nil); n != 0 {
					t.Fatalf("expected CredSSP boundary: %d", n)
				}
			}
			release()
			if svc.ActiveGatewayIDs()["p0"] {
				t.Fatal("gateway lease retained")
			}
		})
	}
	t.Run("RejectDowngrade", func(t *testing.T) {
		for _, protocol := range []byte{0, 1} {
			call := run(t)
			if _, n := call(0, nil); n <= 0 {
				t.Fatal(n)
			}
			if _, n := call(1, confirm(protocol)); n >= 0 {
				t.Fatalf("accepted %d", protocol)
			}
		}
	})
	t.Run("Bitmap", func(t *testing.T) {
		call := run(t)
		// TS_UPDATE_BITMAP_DATA, one uncompressed 24-bit row (BGR, padded).
		pdu := []byte{1, 0, 1, 0, 0, 0, 0, 0, 1, 0, 0, 0, 2, 0, 1, 0, 24, 0, 0, 0, 8, 0, 0, 0, 255, 0, 255, 0, 0, 0}
		pixels, n := call(3, pdu)
		if !bytes.Equal(pixels, []byte{255, 0, 0, 255, 0, 255, 0, 255}) {
			t.Fatalf("bitmap %d: %x", n, pixels)
		}
		assertSurface(t, &image.RGBA{Pix: pixels, Stride: 8, Rect: image.Rect(0, 0, 2, 1)})
		if _, n = call(3, pdu[:8]); n >= 0 {
			t.Fatal("accepted truncated update")
		}
	})
}
