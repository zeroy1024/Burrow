//go:build integration && pluginbenchmark

package mesh

import (
	"bytes"
	"context"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
)

type fixtureLauncher struct{}

func (fixtureLauncher) Start(ctx context.Context, id string, h pluginrpc.Handler) (*pluginrpc.Process, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return pluginrpc.Launch(ctx, filepath.Join(filepath.Dir(exe), "plugin-"+id), id, h)
}

// Reuse the same private node identity, SSH host key and in-memory SFTP
// server. Report medians instead of asserting a wall-clock threshold in CI.
func TestPluginSFTP(t *testing.T) {
	if os.Getenv("BURROW_MESH_TEST") != "loopback" {
		t.Skip("requires a private peer")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	raw, err := base64.StdEncoding.DecodeString(os.Getenv("LAB_HOSTKEY"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePublicKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	host, _, err := net.SplitHostPort(os.Getenv("LAB_TS_DEST"))
	if err != nil {
		t.Fatal(err)
	}
	endpoint := net.JoinHostPort(host, "23146")
	var state []byte
	cfg := profile.MeshConfig{ControlURL: os.Getenv("LAB_CONTROL"), Hostname: "test-perf", CredentialRevision: "bench"}
	data := bytes.Repeat([]byte("test-upload-data"), 512*1024)
	var rates [2][]float64
	for _, i := range []int{0, 1, 1, 0} {
		func() {
			child, stop := context.WithCancel(ctx)
			defer stop()
			identity := Identity{State: state, Save: func(_ context.Context, s []byte) error { state = bytes.Clone(s); return nil }}
			var tunnel pluginrpc.Tunnel
			start := time.Now()
			if i == 0 {
				tunnel, _, err = Open(child, "tailscale", cfg, identity, func(Status) {})
			} else {
				tunnel, _, err = pluginrpc.OpenGateway(child, fixtureLauncher{}, plugin.Tailscale, pluginrpc.GatewayConfig{Mesh: cfg, Identity: identity}, func(Status) {})
			}
			if err != nil {
				t.Fatal(err)
			}
			defer tunnel.Close()
			t.Logf("worker=%t node ready in %s", i == 1, time.Since(start))
			stream, err := tunnel.DialContext(child, "tcp", endpoint)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			deadline, _ := ctx.Deadline()
			_ = stream.SetDeadline(deadline)
			cc, ch, req, err := ssh.NewClientConn(stream, endpoint, &ssh.ClientConfig{User: "demo", HostKeyCallback: ssh.FixedHostKey(key), Auth: []ssh.AuthMethod{ssh.Password(os.Getenv("LAB_NET"))}})
			if err != nil {
				t.Fatal(err)
			}
			client := ssh.NewClient(cc, ch, req)
			defer client.Close()
			files, err := sftp.NewClient(client)
			if err != nil {
				t.Fatal(err)
			}
			defer files.Close()
			for n := range 6 {
				start := time.Now()
				f, err := files.Create("payload")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.ReadFromWithConcurrency(bytes.NewReader(data), 16); err != nil {
					t.Fatal(err)
				}
				if err = f.Close(); err != nil {
					t.Fatal(err)
				}
				f, err = files.Open("payload")
				if err != nil {
					t.Fatal(err)
				}
				var received bytes.Buffer
				received.Grow(len(data))
				_, err = f.WriteTo(&received)
				if err != nil {
					t.Fatal(err)
				}
				if err = f.Close(); err != nil {
					t.Fatal(err)
				}
				elapsed := time.Since(start)
				if !bytes.Equal(data, received.Bytes()) {
					t.Fatal("SFTP data mismatch")
				}
				t.Logf("worker=%t roundtrip %s", i == 1, elapsed)
				if n != 0 {
					rates[i] = append(rates[i], float64(len(data)*2)/elapsed.Seconds()/(1<<20))
				}
			}
		}()
	}
	for i, r := range rates {
		slices.Sort(r)
		t.Logf("worker=%t SFTP MiB/s median %.2f, min %.2f, max %.2f", i == 1, (r[4]+r[5])/2, r[0], r[len(r)-1])
	}
}
