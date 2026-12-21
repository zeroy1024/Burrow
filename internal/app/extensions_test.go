package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/extension"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/wgconfig"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
	"github.com/zeroy1024/Burrow/internal/service/conn"
)

type fakeExtensionTunnel struct {
	done   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

func newFakeExtensionTunnel() *fakeExtensionTunnel {
	return &fakeExtensionTunnel{done: make(chan struct{})}
}

func (f *fakeExtensionTunnel) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("test dial blocked")
}

func (f *fakeExtensionTunnel) Probe(context.Context) error { return nil }
func (f *fakeExtensionTunnel) Done() <-chan struct{}       { return f.done }
func (f *fakeExtensionTunnel) Close() {
	f.once.Do(func() {
		f.closed.Store(true)
		close(f.done)
	})
}

func writeLegacyPluginState(t *testing.T, dir string, entries map[string]any) {
	t.Helper()
	pluginDir := filepath.Join(dir, "plugins")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"Entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func saveTestWGGateway(t *testing.T, a *App, name string) GatewayRecord {
	t.Helper()
	ctx := t.Context()
	priv, err := GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPriv, err := GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPub := WireGuardClientKey(peerPriv, nil)
	g, err := a.SaveGateway(ctx, GatewayInput{
		Gateway: GatewayRecord{
			Name: name,
			Kind: extension.WireGuard,
			WG: &profile.WireGuardConfig{
				Endpoint:  "127.0.0.1:51820",
				PublicKey: peerPub,
			},
		},
		Addresses:  "10.9.0.2/32",
		AllowedIPs: "10.9.0.0/24",
		MTU:        "1420",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("SaveGateway(wg): %v", err)
	}
	return g
}

func TestExtensionsFreshInstallDefaultsAllOff(t *testing.T) {
	ctx := t.Context()
	a := New(Capabilities{DataDir: t.TempDir()}, DesktopProfile())
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	if got := a.Preferences().ExtensionsMigrationVersion; got != catalog.CurrentExtensionsMigrationVersion {
		t.Fatalf("ExtensionsMigrationVersion = %d, want %d", got, catalog.CurrentExtensionsMigrationVersion)
	}
	for _, info := range a.Extensions() {
		if info.Enabled {
			t.Fatalf("fresh install unexpectedly enabled extension %q", info.ID)
		}
		if a.ExtensionEnabled(info.ID) {
			t.Fatalf("ExtensionEnabled(%q) = true on fresh install", info.ID)
		}
	}
}

func TestExtensionsMigrationRespectsLegacyPluginState(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()

	// Seed a database with configs for WireGuard, Tailscale, EasyTier, and JumpServer,
	// simulating an older install before ExtensionsMigrationVersion existed.
	seed := New(Capabilities{DataDir: dir}, DesktopProfile())
	if err := seed.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	saveTestWGGateway(t, seed, "WG Lab")
	if _, err := seed.SaveGateway(ctx, GatewayInput{
		Gateway: GatewayRecord{Name: "TS Lab", Kind: extension.Tailscale, Mesh: &profile.MeshConfig{Hostname: "ts-lab"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := seed.SaveGateway(ctx, GatewayInput{
		Gateway: GatewayRecord{Name: "ET Lab", Kind: extension.EasyTier, Mesh: &profile.MeshConfig{NetworkName: "lab", IPv4: "10.144.0.1/24", Peers: "tcp://127.0.0.1:11010"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := seed.SaveSource(ctx, asset.Source{Name: "JMS", Site: "https://jms.invalid", Username: "ops"}); err != nil {
		t.Fatal(err)
	}
	// Reset migration version to 0 in SQLite to simulate upgrading from a plugin-era version.
	prefs := seed.Preferences()
	prefs.ExtensionsMigrationVersion = 0
	prefs.EnabledExtensions = map[string]bool{}
	if err := seed.Catalog().UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	rawPrefs, err := seed.Catalog().EncodePreferences()
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.SaveSetting(ctx, "preferences", rawPrefs); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	// Legacy plugins/state.json:
	// - wireguard: installed + enabled -> MUST become ON
	// - tailscale: installed + disabled -> MUST stay OFF (config preserved)
	// - easytier: uninstalled (Slot="") with Highest set -> MUST stay OFF (config preserved)
	// - jumpserver: absent from Entries despite DB config -> MUST stay OFF (config preserved)
	writeLegacyPluginState(t, dir, map[string]any{
		extension.WireGuard: map[string]any{
			"Current": map[string]any{"Slot": "wireguard-1", "Version": "0.1.0", "Grant": "ok"},
			"Highest": "0.1.0",
			"Enabled": true,
		},
		extension.Tailscale: map[string]any{
			"Current": map[string]any{"Slot": "tailscale-1", "Version": "0.1.0", "Grant": "ok"},
			"Highest": "0.1.0",
			"Enabled": false,
		},
		extension.EasyTier: map[string]any{
			"Current": map[string]any{"Slot": ""},
			"Highest": "0.1.0",
			"Enabled": false,
		},
	})

	upgraded := New(Capabilities{DataDir: dir}, DesktopProfile())
	if err := upgraded.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if !upgraded.ExtensionEnabled(extension.WireGuard) {
		t.Fatal("expected installed+enabled wireguard to migrate ON")
	}
	for _, off := range []string{extension.Tailscale, extension.EasyTier, extension.ZeroTier, extension.JumpServer} {
		if upgraded.ExtensionEnabled(off) {
			t.Fatalf("expected %q to stay OFF after plugin-state migration", off)
		}
	}
	// Verify all DB configs were preserved.
	if len(upgraded.CatalogSnapshot().Gateways) != 3 {
		t.Fatalf("expected 3 preserved gateways, got %d", len(upgraded.CatalogSnapshot().Gateways))
	}
	sources, err := upgraded.Sources(ctx)
	if err != nil || len(sources) != 1 {
		t.Fatalf("expected 1 preserved JumpServer source, got %d (%v)", len(sources), err)
	}

	// Disable wireguard, reboot, and confirm one-time migration does NOT re-enable it.
	// Also verify legacy official plugin files were cleaned up while unrelated user files survive.
	if _, err := os.Stat(filepath.Join(dir, "plugins", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy plugins/state.json to be cleaned up, stat err = %v", err)
	}
	if err := upgraded.SetExtensionEnabled(ctx, extension.WireGuard, false); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}

	restarted := New(Capabilities{DataDir: dir}, DesktopProfile())
	if err := restarted.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restarted.Close() }()
	if restarted.ExtensionEnabled(extension.WireGuard) {
		t.Fatal("one-time migration re-enabled user-disabled wireguard extension")
	}
}

func TestExtensionsMigrationPrePluginDBAutoEnablesConfigured(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()

	seed := New(Capabilities{DataDir: dir}, DesktopProfile())
	if err := seed.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := seed.SaveGateway(ctx, GatewayInput{
		Gateway: GatewayRecord{Name: "TS Legacy", Kind: extension.Tailscale, Mesh: &profile.MeshConfig{Hostname: "ts-legacy"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := seed.SaveSource(ctx, asset.Source{Name: "JMS Legacy", Site: "https://jms.invalid", Username: "ops"}); err != nil {
		t.Fatal(err)
	}
	prefs := seed.Preferences()
	prefs.ExtensionsMigrationVersion = 0
	prefs.EnabledExtensions = map[string]bool{}
	if err := seed.Catalog().UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	rawPrefs, err := seed.Catalog().EncodePreferences()
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.SaveSetting(ctx, "preferences", rawPrefs); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	// Ensure no plugins/state.json exists (pre-plugin installation).
	_ = os.Remove(filepath.Join(dir, "plugins", "state.json"))

	upgraded := New(Capabilities{DataDir: dir}, DesktopProfile())
	if err := upgraded.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = upgraded.Close() }()

	if !upgraded.ExtensionEnabled(extension.Tailscale) || !upgraded.ExtensionEnabled(extension.JumpServer) {
		t.Fatalf("expected pre-plugin configured extensions to auto-enable, got %+v", upgraded.Preferences().EnabledExtensions)
	}
	for _, off := range []string{extension.WireGuard, extension.EasyTier, extension.ZeroTier} {
		if upgraded.ExtensionEnabled(off) {
			t.Fatalf("expected unconfigured extension %q to stay OFF", off)
		}
	}
}

func TestExtensionDisableClosesTunnelAndNeverFallsBackDefaultGatewayToDirect(t *testing.T) {
	ctx := t.Context()
	var (
		directCalls atomic.Int32
		activeTun   *fakeExtensionTunnel
	)
	a := New(Capabilities{
		DataDir: t.TempDir(),
		ConnOptions: &conn.Options{
			BaseDialContext: func(context.Context, string, string) (net.Conn, error) {
				directCalls.Add(1)
				return nil, errors.New("direct dial unexpectedly called")
			},
			OpenWG: func(context.Context, wgconfig.Config, wgconfig.Credential) (conn.OverlayTunnel, error) {
				activeTun = newFakeExtensionTunnel()
				return activeTun, nil
			},
		},
	}, DesktopProfile())
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()

	wg := saveTestWGGateway(t, a, "Corp WG")
	if err := a.SetDefaultGateway(ctx, wg.ID); err != nil {
		t.Fatal(err)
	}
	// Host with empty Gateway follows the global default gateway.
	route, err := a.Catalog().CaptureGatewayRoute(profile.Endpoint{Name: "Intranet", Host: "10.9.0.10", Port: 22})
	if err != nil || len(route) != 1 {
		t.Fatalf("CaptureGatewayRoute: %v (len=%d)", err, len(route))
	}

	// Extension starts OFF -> MUST fail with extensionDefaultGatewayDisabled and NEVER dial direct.
	if _, err := a.Conn().AcquireTransport(ctx, conn.ScopeTerminal, route, ""); !errcode.IsCode(err, "extensionDefaultGatewayDisabled") {
		t.Fatalf("AcquireTransport(disabled default WG) err = %v, want extensionDefaultGatewayDisabled", err)
	}
	if directCalls.Load() != 0 {
		t.Fatalf("direct dialer was invoked %d times when default gateway extension was disabled", directCalls.Load())
	}

	// Enable WireGuard -> AcquireTransport succeeds and opens pooled tunnel.
	if err := a.SetExtensionEnabled(ctx, extension.WireGuard, true); err != nil {
		t.Fatal(err)
	}
	lease, err := a.Conn().AcquireTransport(ctx, conn.ScopeTerminal, route, "")
	if err != nil {
		t.Fatalf("AcquireTransport(enabled WG): %v", err)
	}
	defer lease.Release()
	if activeTun == nil || activeTun.closed.Load() {
		t.Fatal("expected active WireGuard tunnel")
	}

	// Verify ExtensionUsage reports default gateway, saved gateway, and active count.
	usage, err := a.ExtensionUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := usage[extension.WireGuard]; got.Gateways != 1 || got.Active != 1 || !got.DefaultGateway {
		t.Fatalf("unexpected ExtensionUsage(wireguard): %+v", got)
	}

	// General UpdatePreferences must NOT clobber EnabledExtensions.
	prefs := a.Preferences()
	prefs.EnabledExtensions = map[string]bool{}
	prefs.ExtensionsMigrationVersion = 0
	if err := a.UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	if !a.ExtensionEnabled(extension.WireGuard) {
		t.Fatal("UpdatePreferences clobbered EnabledExtensions")
	}

	// Disable WireGuard -> active tunnel is closed immediately, saved gateway remains,
	// and new connections following the default gateway fail explicitly without falling back to direct.
	if err := a.SetExtensionEnabled(ctx, extension.WireGuard, false); err != nil {
		t.Fatal(err)
	}
	if !activeTun.closed.Load() {
		t.Fatal("disabling wireguard extension did not close active tunnel")
	}
	if _, ok := a.Gateway(wg.ID); !ok {
		t.Fatal("disabling wireguard extension deleted saved gateway config")
	}
	if _, err := a.Conn().AcquireTransport(ctx, conn.ScopeTerminal, route, ""); !errcode.IsCode(err, "extensionDefaultGatewayDisabled") {
		t.Fatalf("AcquireTransport(after disable) err = %v, want extensionDefaultGatewayDisabled", err)
	}
	if directCalls.Load() != 0 {
		t.Fatalf("direct dialer was invoked %d times after disabling default gateway extension", directCalls.Load())
	}

	// Clear default gateway -> direct explicit connection works, explicit WG route reports extensionDisabled.
	if err := a.SetDefaultGateway(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Conn().AcquireTransport(ctx, conn.ScopeTerminal, route, ""); !errcode.IsCode(err, "extensionDisabled") {
		t.Fatalf("AcquireTransport(explicit disabled WG) err = %v, want extensionDisabled", err)
	}
	directLease, err := a.Conn().AcquireTransport(ctx, conn.ScopeTerminal, nil, "")
	if err != nil || !directLease.Direct {
		t.Fatalf("AcquireTransport(direct) = (%+v, %v), want Direct=true", directLease, err)
	}
	directLease.Release()
}
