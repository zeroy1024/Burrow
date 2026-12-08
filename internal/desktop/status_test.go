package desktop

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svcmonitor "github.com/zeroy1024/Burrow/internal/service/monitor"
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
	if got := locales.T(string(svcconn.ClassifyConnectionError(err))); got != locales.T("messageRevoked") {
		t.Fatalf("ClassifyConnectionError(RevokedError) = %q, want %q", got, locales.T("messageRevoked"))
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
	saved, items, err := a.catalogSvc().PrepareWireGuardGateway(t.Context(), svccatalog.WireGuardSaveInput{
		ID:         "wg-1",
		Name:       "WG",
		Endpoint:   "127.0.0.1:51820",
		PublicKey:  pub,
		Addresses:  "10.0.0.2/32",
		AllowedIPs: "10.0.0.0/24",
		MTU:        "1420",
		Keepalive:  "  ",
		ListenPort: "",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("PrepareWireGuardGateway failed with blank optional fields: %v", err)
	}
	if saved.WG.Keepalive != 0 || saved.WG.ListenPort != 0 || len(items) != 1 {
		t.Fatalf("unexpected saved WireGuard config: keepalive=%d listenPort=%d items=%d", saved.WG.Keepalive, saved.WG.ListenPort, len(items))
	}
}

func TestStatusGatewayPoolAcquireDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	a := &app{ctx: ctx, dataDirectory: dir}
	core := a.initCoreApp(dir)
	if err := core.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
		}
		_ = core.Close()
	})

	// Reserve and immediately close a local TCP port so SSH dial fails deterministically.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	hop := gatewayHop{
		ID:   "gw-fail",
		Name: "Unreachable Jump",
		Kind: "ssh",
		SSH: &profile.Endpoint{
			Config: profile.Config{ID: "jump-1", Auth: "agent"},
			Name:   "Jump",
			Host:   "127.0.0.1",
			Port:   port,
			User:   "ops",
		},
	}
	if _, _, err := core.Conn().AcquireGatewayDialer(ctx, svcconn.ScopeTerminal, []gatewayHop{hop}, ""); err == nil {
		t.Fatal("expected AcquireGatewayDialer to fail against closed port")
	}
	if entries := core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed gateway pool entry remained pooled: %+v", entries)
	}
	// Second call must retry cleanly rather than returning a stuck pooled entry.
	if _, _, err2 := core.Conn().AcquireGatewayDialer(ctx, svcconn.ScopeTerminal, []gatewayHop{hop}, ""); err2 == nil {
		t.Fatal("expected second AcquireGatewayDialer to fail against closed port")
	}
	if entries := core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed gateway pool entry remained pooled after retry: %+v", entries)
	}
}

func TestStatusAcquireWGGatewayDeletesFailedEntryBeforeReady(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	// Pre-create a password-protected vault so core.Boot leaves it locked.
	db, err := store.Open(ctx, filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	vm, err := vault.OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := vm.Initialize(ctx, nil, nil); err != nil {
		vm.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := vm.ChangeProtection(ctx, "", "lock-passphrase", true); err != nil {
		vm.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	vm.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	a := &app{ctx: ctx, dataDirectory: dir}
	core := a.initCoreApp(dir)
	if err := core.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if a.coreDirtyUnsub != nil {
			a.coreDirtyUnsub()
		}
		_ = core.Close()
	})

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
	if _, _, err := core.Conn().AcquireGatewayDialer(ctx, svcconn.ScopeTerminal, []gatewayHop{hop}, ""); err == nil {
		t.Fatal("expected AcquireGatewayDialer(WG) to fail when vault is locked")
	}
	if entries := core.Conn().Snapshot().GatewayEntries; len(entries) != 0 {
		t.Fatalf("failed wireguard entry remained pooled: %+v", entries)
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
