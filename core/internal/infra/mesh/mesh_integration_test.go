//go:build integration

package mesh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/overlaynode"
	"github.com/zeroy1024/Burrow/core/internal/infra/tsnode"
)

// The fixture provides a private EasyTier peer and tsnet control plane.
// Never join the user's production networks during an integration run.
func TestEmbeddedMesh(t *testing.T) {
	if os.Getenv("BURROW_MESH_TEST") != "loopback" {
		t.Skip("local two-node fixture required")
	}
	t.Run("login", exerciseTailEnrollment)
	t.Run("dhcp", exerciseEasyDHCP)
	t.Run("cancel-start", exerciseZeroCancellation)
	for _, kind := range []string{"easytier", "tailscale", "zerotier"} {
		t.Run(kind, func(t *testing.T) {
			cfg := profile.MeshConfig{CredentialRevision: "test"}
			state := []byte(nil)
			dest := ""
			switch kind {
			case "easytier":
				cfg.NetworkName = "burrow-lab"
				cfg.IPv4 = "10.144.0.1/24"
				cfg.Peers = "tcp://" + os.Getenv("LAB_EASY")
				dest = "10.144.0.2:23145"
			case "tailscale":
				cfg.ControlURL = os.Getenv("LAB_CONTROL")
				cfg.Hostname = "burrow-mesh"
				dest = os.Getenv("LAB_TS_DEST")
			case "zerotier":
				cfg.NetworkID = "ff5a695a6a000000"
			}
			var first Status
			for i := 0; i < 2; i++ {
				ctx, cancel := context.WithTimeout(t.Context(), 22*time.Second)
				defer cancel()
				creds := Identity{State: state, Save: func(_ context.Context, next []byte) error { state = bytes.Clone(next); return nil }}
				if kind == "easytier" {
					creds.Secret = os.Getenv("LAB_NET")
				}
				node, status, err := Open(ctx, kind, cfg, creds, func(s Status) { t.Log("waiting", s.NeedsAuth, len(s.VirtualIPs)) })
				if err != nil {
					t.Fatal(err)
				}
				if !status.Ready || len(status.VirtualIPs) == 0 {
					node.Close()
					t.Fatal("no virtual address")
				}
				if i == 0 {
					first = status
				} else if status.NodeID != first.NodeID || status.VirtualIPs[0] != first.VirtualIPs[0] {
					node.Close()
					t.Fatal("identity changed on restart")
				}
				if kind != "easytier" && len(state) == 0 {
					node.Close()
					t.Fatal("missing encrypted state update")
				}
				if kind == "zerotier" && i == 0 {
					if other, _, err := Open(ctx, kind, cfg, creds, func(Status) {}); err == nil {
						other.Close()
						node.Close()
						t.Fatal("a second independent ZeroTier node started")
					}
				}
				if err := node.Probe(ctx); err != nil {
					node.Close()
					t.Fatal(err)
				}
				if dest != "" {
					c, err := node.DialContext(ctx, "tcp", dest)
					if err != nil {
						node.Close()
						t.Fatal(err)
					}
					msg := bytes.Repeat([]byte("Burrow echo"), 512)
					_ = c.SetDeadline(time.Now().Add(4 * time.Second))
					if _, err = c.Write(msg); err != nil {
						node.Close()
						t.Fatal(err)
					}
					got := make([]byte, len(msg))
					_, err = io.ReadFull(c, got)
					if err != nil || !bytes.Equal(got, msg) {
						node.Close()
						t.Fatalf("echo failed %v", err)
					}
					_ = c.Close()
				} else {
					if _, err = node.DialContext(ctx, "tcp", net.JoinHostPort("no-dns.invalid", "22")); err == nil {
						node.Close()
						t.Fatal("expected IP-only routing")
					}
				}
				node.Close()
				select {
				case <-node.Done():
				default:
					t.Fatal("close did not drain")
				}
				cancel()
			}
		})
	}
}

// Complete the synthetic provider's challenge locally. Never open the URL,
// which is exposed only to a user action in the real gateway view.
func exerciseTailEnrollment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := profile.MeshConfig{ControlURL: os.Getenv("LAB_LOGIN"), Hostname: "login-test", CredentialRevision: "test"}
	approved := false
	n, st, err := Open(ctx, "tailscale", cfg, Identity{Save: func(context.Context, []byte) error { return nil }}, func(s Status) {
		if approved || s.AuthURL == "" {
			return
		}
		u, err := url.Parse(s.AuthURL)
		if err != nil || !s.NeedsAuth || s.Ready || u.Scheme != "https" || u.Host != "login.mesh.invalid" || !strings.HasPrefix(u.Path, "/auth/") {
			t.Error("unexpected authorization challenge")
			cancel()
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ControlURL+u.Path, nil)
		if err != nil {
			t.Error(err)
			cancel()
			return
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			cancel()
			return
		}
		defer response.Body.Close()
		approved = response.StatusCode == http.StatusNoContent
	})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if !approved || !st.Ready || st.AuthURL != "" || st.NeedsAuth {
		t.Fatal("authorization did not transition to online")
	}
}

func exerciseEasyDHCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := profile.MeshConfig{NetworkName: "burrow-lab", Peers: "tcp://" + os.Getenv("LAB_EASY"), CredentialRevision: "test"}
	node, s, err := Open(ctx, "easytier", cfg, Identity{Secret: os.Getenv("LAB_NET")}, func(Status) {})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	if !s.Ready || len(s.VirtualIPs) != 1 {
		t.Fatal("missing assigned address")
	}
	conn, err := node.DialContext(ctx, "tcp", "10.144.0.2:23145")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
}

// Cancel between identity creation and the asynchronous native startup. The
// next ZeroTier subtest must be able to acquire the single process node.
func exerciseZeroCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := profile.MeshConfig{NetworkID: "ff5a695a6a000000", CredentialRevision: "test"}
	id := Identity{Save: func(context.Context, []byte) error {
		cancel()
		return nil
	}}
	n, _, err := Open(ctx, "zerotier", cfg, id, func(Status) {})
	if n != nil {
		n.Close()
	}
	if !errors.Is(err, context.Canceled) || !zeroActive.TryLock() {
		t.Fatalf("node was not released after startup cancellation: %v", err)
	}
	zeroActive.Unlock()
}

func Open(ctx context.Context, kind string, cfg profile.MeshConfig, id Identity, report func(Status)) (*overlaynode.Tunnel, Status, error) {
	factory := map[string]overlaynode.Factory{"tailscale": tsnode.Open, "easytier": OpenEasy, "zerotier": OpenZero}
	return overlaynode.Start(ctx, kind, factory[kind], cfg, id, report)
}
