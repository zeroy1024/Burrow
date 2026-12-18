//go:build pluginintegration && burrow_dev_plugins

package pluginrpc_test

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
	"github.com/zeroy1024/Burrow/internal/service/plugins"
)

// A local X.224 server replies to the first TLS ClientHello with an alert,
// an orderly close, or a reset. No logon credentials should reach it.
func TestSignedRDPTransport(t *testing.T) {
	m := plugins.New(t.TempDir(), nil, nil)
	if err := m.Initialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer m.StopAll()
	for _, mode := range []string{"reset", "alert", "close", "legacy-reset"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			done := make(chan error, 1)
			go func() {
				serve := func() error {
					deadline, _ := ctx.Deadline()
					_ = l.SetDeadline(deadline)
					c, err := l.AcceptTCP()
					if err != nil {
						return err
					}
					defer c.Close()
					_ = c.SetDeadline(deadline)
					var header [5]byte
					if _, err = io.ReadFull(c, header[:4]); err != nil {
						return err
					}
					if header[0] != 3 {
						return io.ErrUnexpectedEOF
					}
					n := int(binary.BigEndian.Uint16(header[2:4])) - 4
					if n < 7 {
						return io.ErrUnexpectedEOF
					}
					if _, err = io.CopyN(io.Discard, c, int64(n)); err != nil {
						return err
					}
					if _, err = c.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0x12, 0x34, 0, 2, 0, 8, 0, 1, 0, 0, 0}); err != nil {
						return err
					}
					if _, err = io.ReadFull(c, header[:]); err != nil {
						return err
					}
					if header[0] != 22 {
						return io.ErrUnexpectedEOF
					}
					n = int(binary.BigEndian.Uint16(header[3:]))
					if _, err = io.CopyN(io.Discard, c, int64(n)); err != nil {
						return err
					}
					switch mode {
					case "reset", "legacy-reset":
						return c.SetLinger(0)
					case "alert":
						_, err = c.Write([]byte{21, 3, 3, 0, 2, 2, 70})
					}
					return err
				}
				done <- serve()
			}()
			policy := remote.NewPolicy(nil)
			policy.SetGrants(remote.Grants{})
			policy.EnableClipboard(false)
			var credentials atomic.Int32
			cfg := pluginrpc.RDPConfig{Host: "127.0.0.1", User: "test", Width: 800, Height: 600, Settings: profile.RDPOptions{Security: "tls", LegacyTLS: mode == "legacy-reset"}}
			d, err := pluginrpc.OpenRDP(ctx, ctx, m, func(ctx context.Context) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "tcp", l.Addr().String())
			}, cfg, policy, nil,
				func(context.Context) (string, error) { credentials.Add(1); return "", nil })
			_ = l.Close()
			if e := <-done; e != nil {
				t.Fatalf("fixture: %v, RDP: %v", e, err)
			}
			if err == nil || d != nil || credentials.Load() != 0 {
				t.Fatal("bad login boundary", err)
			}
			if errcode.IsCode(err, "rdpTLSReset") != (mode == "reset") || errcode.IsCode(err, "rdpLegacyTLSRequired") != (mode == "alert") {
				t.Fatal("incorrect TLS guidance", err)
			}
		})
	}
}
