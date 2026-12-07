package desktop

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/hostinfo"
	"github.com/zeroy1024/Burrow/internal/locales"
	svcmonitor "github.com/zeroy1024/Burrow/internal/service/monitor"
	"github.com/zeroy1024/Burrow/internal/sshclient"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
	"github.com/zeroy1024/Burrow/internal/wggateway"
	"github.com/zeroy1024/Burrow/internal/workspace"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestServerStatusIdentifiesDisconnectedPinnedSession(t *testing.T) {
	const name = "Build server"
	a := &app{}
	session := &remoteSession{
		endpoint: host{name: name, session: sessionConfig{SSH: &sshOptions{Platform: string(hostinfo.Windows)}}},
	}
	a.tabs.Items = []*workspaceTab{{paneTab: workspace.NewTab(session)}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		a.serverStatus(c)
	}, 320, 460)
	for _, label := range []string{locales.T("messageServerStatus"), name, platformDisplayName(hostinfo.Windows)} {
		if _, ok := view.Find(label); !ok {
			t.Errorf("server status did not show %q", label)
		}
	}
}

func TestMonitorUptimeBounds(t *testing.T) {
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), 1e15 + 1, 2e19} {
		v := bad
		if got := monitorUptime(&v, false); got != "—" {
			t.Fatalf("monitorUptime(%v) = %q, want —", bad, got)
		}
		if got := monitorUptime(&v, true); got != "—" {
			t.Fatalf("monitorUptime(%v, brief) = %q, want —", bad, got)
		}
	}
	if got := monitorUptime(nil, false); got != "—" {
		t.Fatalf("monitorUptime(nil) = %q, want —", got)
	}
	ok := 90061.0
	if got := monitorUptime(&ok, false); got == "—" || got == "" {
		t.Fatalf("monitorUptime(90061) = %q, want formatted uptime", got)
	}
}

func TestServerStatusGuardsInvalidDiskStats(t *testing.T) {
	for _, stats := range []*hostinfo.Usage{
		{Total: 0, Free: 0},
		{Total: 100, Free: 200},
	} {
		snap := &svcmonitor.TargetSnapshot{
			Metrics: &hostinfo.Metrics{DiskKey: "root"},
			DiskKey: "root",
			Disk:    stats,
		}
		view := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			ui.Column(c).Children(func() {
				statusMetrics(c, snap, false, true)
			})
		}, 320, 640)
		if _, foundNaN := view.Find("NaN%"); foundNaN {
			t.Fatalf("disk stats %+v rendered NaN%%", *stats)
		}
	}
}

func TestStatusConnectionErrorSummaryClassifiesRevokedHostKey(t *testing.T) {
	err := fmt.Errorf("authenticate SSH: %w", &knownhosts.RevokedError{})
	if got := connectionErrorSummary(err); got != locales.T("messageRevoked") {
		t.Fatalf("connectionErrorSummary(RevokedError) = %q, want %q", got, locales.T("messageRevoked"))
	}
}

func TestStatusPrepareWireguardSaveDefaultsBlankOptionalFields(t *testing.T) {
	a := &app{}
	priv, err := wggateway.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := wggateway.PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	d := &gatewayDraft{
		value: gatewayConfig{
			ID:   "wg-1",
			Name: "WG",
			Kind: "wireguard",
			WG: &wggateway.Config{
				Endpoint:  "127.0.0.1:51820",
				PublicKey: pub,
			},
		},
		wg: wireguardDraft{
			addresses:  "10.0.0.2/32",
			allowed:    "10.0.0.0/24",
			mtu:        "1420",
			keepalive:  "  ",
			listenPort: "",
			private:    priv,
		},
	}
	saved, items, err := a.prepareWireguardSave(d)
	if err != nil {
		t.Fatalf("prepareWireguardSave failed with blank optional fields: %v", err)
	}
	if saved.WG.Keepalive != 0 || saved.WG.ListenPort != 0 || len(items) != 1 {
		t.Fatalf("unexpected saved WireGuard config: keepalive=%d listenPort=%d items=%d", saved.WG.Keepalive, saved.WG.ListenPort, len(items))
	}
}

func TestStatusGatewayPoolAcquireDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &app{ctx: ctx}
	defer a.sshWorkers.Wait()

	attempts := 0
	wantErr := errors.New("first build failed")
	_, _, err := a.gatewayPool.acquire(a, ctx, "k1", func(context.Context) (*sshclient.Connection, error) {
		attempts++
		return nil, wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("got err=%v, want %v", err, wantErr)
	}
	a.gatewayPool.mu.Lock()
	_, stillPresent := a.gatewayPool.entries["k1"]
	a.gatewayPool.mu.Unlock()
	if stillPresent {
		t.Fatal("failed gatewayPool entry was not deleted before closing ready")
	}

	// Second call must retry build rather than returning stale error.
	wantErr2 := errors.New("second build attempt")
	_, _, err2 := a.gatewayPool.acquire(a, ctx, "k1", func(context.Context) (*sshclient.Connection, error) {
		attempts++
		return nil, wantErr2
	})
	if !errors.Is(err2, wantErr2) || attempts != 2 {
		t.Fatalf("expected retry on second acquire: attempts=%d err=%v", attempts, err2)
	}
}

func TestStatusAcquireWGGatewayDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	vm, err := vault.OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{ctx: ctx, store: db, vault: vm}
	defer a.sshWorkers.Wait()

	priv, err := wggateway.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := wggateway.PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	hop := gatewayHop{
		ID:   "wg-fail",
		Name: "WG",
		Kind: "wireguard",
		WG: &wggateway.Config{
			PublicKey:          pub,
			ClientPublicKey:    pub,
			Endpoint:           "127.0.0.1:51820",
			Addresses:          []string{"10.0.0.2/32"},
			AllowedIPs:         []string{"10.0.0.0/24"},
			MTU:                1420,
			CredentialRevision: "rev1",
		},
	}
	if _, _, err := a.acquireWGGateway(ctx, hop); err == nil {
		t.Fatal("expected acquireWGGateway to fail when vault is locked")
	}
	a.gatewayPool.mu.Lock()
	_, stillPresent := a.gatewayPool.wireguard[hop.WG.Identity()]
	a.gatewayPool.mu.Unlock()
	if stillPresent {
		t.Fatal("failed wireguard entry was not deleted before closing ready")
	}
}

func TestPlatformDisplayNameAndMonitorUnavailableLocalization(t *testing.T) {
	if got, want := platformDisplayName(hostinfo.Other), locales.T("messageOtherSystem"); got != want {
		t.Fatalf("platformDisplayName(Other) = %q, want %q", got, want)
	}
	if got := platformDisplayName(hostinfo.Darwin); got != "macOS" {
		t.Fatalf("platformDisplayName(Darwin) = %q, want macOS", got)
	}

	snap := &svcmonitor.TargetSnapshot{
		Metrics: &hostinfo.Metrics{
			Unavailable: []string{hostinfo.MetricCPU, hostinfo.MetricMemory, hostinfo.MetricMount},
		},
		DiskError: errors.New("sftp unavailable"),
	}
	want := locales.T("messageUnavailable") + "CPU" + locales.T("commonListSeparator") +
		locales.T("messageMemory") + locales.T("commonListSeparator") +
		locales.T("messageMountInformation") + locales.T("commonListSeparator") +
		locales.T("messageDiskCapacity")
	if got := monitorNotice(snap); got != want {
		t.Fatalf("monitorNotice = %q, want %q", got, want)
	}

	if got, want := mcpAuditKeyName(store.LocalUserKeyName), locales.T("messageBurrowLocalUser"); got != want {
		t.Fatalf("mcpAuditKeyName(LocalUserKeyName) = %q, want %q", got, want)
	}
	if got := mcpAuditKeyName("legacy-user"); got != "legacy-user" {
		t.Fatalf("mcpAuditKeyName(legacy-user) = %q, want legacy-user", got)
	}
}
