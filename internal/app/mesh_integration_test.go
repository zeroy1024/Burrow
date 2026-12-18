//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
	"github.com/zeroy1024/Burrow/internal/service/conn"
	"golang.org/x/crypto/ssh"
)

// Only the integration fixture can launch a sibling test worker.
type meshFixture struct{ pid atomic.Int64 }

func (f *meshFixture) Start(ctx context.Context, id string, h pluginrpc.Handler) (*pluginrpc.Process, error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	p, err := pluginrpc.Launch(ctx, filepath.Join(filepath.Dir(bin), "plugin-"+id), id, h)
	if err == nil {
		f.pid.Store(int64(p.PID()))
	}
	return p, err
}
func meshMemory(t *testing.T, label string, pid int64) {
	t.Helper()
	if os.Getenv("BURROW_MESH_RSS") != "1" {
		return
	}
	// The parent samples only the two named processes. Keep the network
	// sandbox in force, including its prohibition on set-ID utilities.
	fmt.Printf("MESH_RSS %d %d %s\n", os.Getpid(), pid, label)
	var reply string
	if _, err := fmt.Scanln(&reply); err != nil || reply != "sampled" {
		t.Fatal("missing RSS sample", err)
	}
}

func TestMeshAppIntegration(t *testing.T) {
	if os.Getenv("BURROW_MESH_TEST") != "loopback" {
		t.Skip("requires isolated local test peers")
	}
	for _, kind := range []string{"easytier", "tailscale", "zerotier"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			dir := t.TempDir()
			cfg := &profile.MeshConfig{}
			secret, dest := "", ""
			switch kind {
			case "easytier":
				cfg.NetworkName = "burrow-lab"
				cfg.Peers = "tcp://" + os.Getenv("LAB_EASY")
				cfg.IPv4 = "10.144.0.1/24"
				secret = os.Getenv("LAB_NET")
				dest = "10.144.0.2:23145"
			case "tailscale":
				cfg.ControlURL = os.Getenv("LAB_CONTROL")
				cfg.Hostname = "gateway-fixture"
				dest = os.Getenv("LAB_TS_DEST")
			case "zerotier":
				cfg.NetworkID = "ff5a695a6a000000"
			}
			fixture := &meshFixture{}
			boot := func() *App {
				a := New(Capabilities{DataDir: dir, ConnOptions: &conn.Options{Plugins: fixture}}, PhoneProfile())
				if err := a.Boot(ctx); err != nil {
					t.Fatal(err)
				}
				return a
			}
			a := boot()
			defer func() { _ = a.Close() }()
			g, e := a.SaveGateway(ctx, GatewayInput{Gateway: GatewayRecord{Kind: kind, Name: kind, Mesh: cfg}, MeshSecret: secret})
			if e != nil {
				t.Fatal(e)
			}
			if e = a.SetDefaultGateway(ctx, g.ID); e != nil {
				t.Fatal(e)
			}
			var id string
			for i := 0; i < 2; i++ {
				if i == 1 {
					if e = a.Close(); e != nil {
						t.Fatal(e)
					}
					a = boot()
				}
				route, err := a.Catalog().CaptureGatewayRoute(profile.Endpoint{})
				if err != nil || len(route) != 1 {
					t.Fatalf("default route: %v", err)
				}
				meshMemory(t, "before "+kind, 0)
				dial, release, err := a.Conn().AcquireGatewayDialer(ctx, conn.ScopeTerminal, route, "terminal")
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				meshMemory(t, "active "+kind, fixture.pid.Load())
				status, ok := a.GatewayTunnel(g.ID)
				if !ok || status.State != TunnelOnline || len(status.VirtualIPs) == 0 {
					t.Fatal("missing tunnel status")
				}
				now := status.NodeID + status.VirtualIPs[0]
				if i == 1 && id != now {
					t.Fatal("restart changed node identity")
				}
				id = now
				second, stop, err := a.Conn().AcquireGatewayDialer(ctx, conn.ScopeMCP, route, "files")
				if err != nil {
					t.Fatal(err)
				}
				defer stop()
				test, err := a.PrepareGatewayTest(g.ID)
				if err != nil {
					t.Fatal(err)
				}
				if result := test.Run(ctx, nil); result.Err != nil || result.ProvenHops != 1 {
					t.Fatalf("diagnostics: %v", result.Err)
				}
				entries := a.ConnSnapshot().GatewayEntries
				if len(entries) != 1 || entries[0].Refs != 2 {
					t.Fatalf("connection reuse: %+v", entries)
				}
				if i == 0 && dest != "" {
					exerciseMeshSession(t, ctx, a, route, dest)
				}
				for _, call := range []conn.DialFunc{dial, second} {
					if dest != "" {
						stream, e := call(ctx, "tcp", dest)
						if e != nil {
							t.Fatal(e)
						}
						_ = stream.SetDeadline(time.Now().Add(4 * time.Second))
						data := bytes.Repeat([]byte("shared-overlay"), 2048)
						if _, e = stream.Write(data); e != nil {
							t.Fatal(e)
						}
						got := make([]byte, len(data))
						if _, e = io.ReadFull(stream, got); e != nil || !bytes.Equal(got, data) {
							t.Fatalf("invalid payload: %v", e)
						}
						_ = stream.Close()
					}
					release()
				}
				stop()
				if _, ok := a.GatewayTunnel(g.ID); ok {
					t.Fatal("last release left an active node")
				}
			}
		})
	}
}

func exerciseMeshSession(t *testing.T, ctx context.Context, a *App, route []profile.GatewayHop, dest string) {
	t.Helper()
	host, _, err := net.SplitHostPort(dest)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(os.Getenv("LAB_HOSTKEY"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePublicKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store().TrustHostKey(ctx, net.JoinHostPort(host, "23146"), nil, key); err != nil {
		t.Fatal(err)
	}
	site, err := a.SaveSite(ctx, SiteInput{Name: "Test", Host: host, Port: "23146", PortEdited: true, User: "demo", Auth: "password", PasswordChanged: true, Password: os.Getenv("LAB_NET"), KeepAlive: "30", HealthCheck: "0", Group: "Lab", CreateGroup: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	group := a.NewTerminalGroup(site.Endpoint)
	term, err := group.Open(ctx, TerminalOptions{Columns: 100, Rows: 40})
	if err != nil {
		t.Fatalf("terminal over mesh: %v", err)
	}
	defer term.Close()
	client, err := a.Conn().OpenFiles(ctx, conn.ScopeTerminal, conn.EndpointSpec{ProfileID: site.Endpoint.ID, Endpoint: site.Endpoint, Route: route})
	if err != nil {
		t.Fatalf("SFTP over mesh: %v", err)
	}
	defer client.Close()
	payload := bytes.Repeat([]byte("burrow-sftp-data"), 8192)
	out, err := client.OpenWrite(ctx, "/sample", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = out.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	in, err := client.OpenRead(ctx, "/sample", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	data, err := io.ReadAll(in)
	if err != nil || !bytes.Equal(payload, data) {
		t.Fatalf("SFTP contents (%d bytes): %v", len(data), err)
	}
	t.Logf("SSH PTY + SFTP roundtrip: %d bytes", len(data))
}
