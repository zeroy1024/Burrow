//go:build pluginintegration && burrow_dev_plugins

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/service/conn"
	"golang.org/x/crypto/ssh"
)

// The Docker target has no published port on its private bridge address.
// Persist a site and route with an empty store before installing the worker.
func TestWireGuardPluginUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	testDir, dev := os.Getenv("BURROW_TEST_DIR"), os.Getenv("BURROW_DEV_PLUGIN_DIR")
	if testDir == "" || dev == "" {
		t.Fatal("run through the local gateway and plugin fixture")
	}
	read := func(file string) []byte {
		b, err := os.ReadFile(filepath.Join(testDir, file))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var fixture struct {
		Target    struct{ Address string }
		WireGuard struct{ Config string }
	}
	if json.Unmarshal(read("gateway-server.json"), &fixture) != nil || !net.ParseIP(fixture.Target.Address).IsPrivate() {
		t.Fatal("invalid Docker target")
	}
	if c, err := net.DialTimeout("tcp", net.JoinHostPort(fixture.Target.Address, "22"), time.Second); err == nil {
		_ = c.Close()
		t.Fatal("target reachable without gateway")
	}
	wg, err := ReadWireGuardConfig(fixture.WireGuard.Config)
	if err != nil || !strings.HasPrefix(wg.Config.Endpoint, "127.0.0.1:") {
		t.Fatal("expected a disposable loopback peer", err)
	}
	dir := t.TempDir()
	t.Setenv("BURROW_DEV_PLUGIN_DIR", "")
	a := remoteCore(t, dir)
	g, err := a.SaveGateway(ctx, GatewayInput{Gateway: GatewayRecord{Name: "WireGuard lab", Kind: plugin.WireGuard, WG: &wg.Config},
		Addresses: strings.Join(wg.Config.Addresses, ","), AllowedIPs: strings.Join(wg.Config.AllowedIPs, ","), MTU: strconv.Itoa(wg.Config.MTU), PrivateKey: wg.PrivateKey})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SetDefaultGateway(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	site, err := a.SaveSite(ctx, SiteInput{Name: "Docker private host", Host: fixture.Target.Address, Port: "22", User: "burrow", Auth: "password", PasswordChanged: true, Password: string(read("password")), KeepAlive: "30", HealthCheck: "0", Group: "Test", CreateGroup: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(read("host.pub"))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store().TrustHostKey(ctx, net.JoinHostPort(fixture.Target.Address, "22"), nil, key); err != nil {
		t.Fatal(err)
	}
	route, err := a.Catalog().CaptureGatewayRoute(site.Endpoint)
	if err != nil || len(route) != 1 {
		t.Fatal("missing default route", err)
	}
	impact, err := a.PluginUsage(ctx)
	if err != nil || impact[plugin.WireGuard] != (PluginImpact{Hosts: 1, Gateways: 1}) {
		t.Fatal("preflight missed dependencies", impact, err)
	}
	if dial, _, err := a.Conn().AcquireGatewayDialer(ctx, conn.ScopeTerminal, route, ""); !errcode.IsCode(err, "pluginMissing") || dial != nil {
		t.Fatal("missing provider failed open", err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BURROW_DEV_PLUGIN_DIR", dev)
	a = remoteCore(t, dir)
	if !a.PluginEnabled(plugin.WireGuard) {
		t.Fatal("worker not installed", a.PluginLoadError())
	}
	saved, ok := a.Host(site.Endpoint.ID)
	if !ok || !saved.Endpoint.PasswordSaved {
		t.Fatal("credentials or site missing after migration")
	}
	group := a.NewTerminalGroup(saved.Endpoint)
	term, err := group.Open(ctx, TerminalOptions{Columns: 100, Rows: 40})
	if err != nil {
		t.Fatal("SSH PTY", err)
	}
	defer term.Close()
	if err = a.PluginOperation(ctx, plugin.WireGuard, "uninstall", ""); !errcode.IsCode(err, "pluginBusy") {
		t.Fatal("removed active gateway", err)
	}
	client, err := a.Conn().OpenFiles(ctx, conn.ScopeTerminal, conn.EndpointSpec{ProfileID: saved.Endpoint.ID, Endpoint: saved.Endpoint, Route: route})
	if err != nil {
		t.Fatal("SFTP", err)
	}
	defer client.Close()
	for _, i := range a.Plugins() {
		if i.ID == plugin.WireGuard && i.Running != 1 {
			t.Fatalf("expected one active process, got %d", i.Running)
		}
	}
	const filename = "/home/burrow/plugin.bin"
	data := bytes.Repeat([]byte("wireguard"), 32768)
	out, err := client.OpenWrite(ctx, filename, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = out.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	in, err := client.OpenRead(ctx, filename, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(in)
	_ = in.Close()
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("round trip", err)
	}
	client.Close()
	term.Close()
	if err = a.LockVault(ctx); err != nil {
		t.Fatal(err)
	}
	for _, i := range a.Plugins() {
		if i.Running != 0 {
			t.Fatal("vault lock left a process running", i.Name)
		}
	}
	t.Log("Verified fail-closed migration, shared SSH PTY and SFTP over WireGuard, busy protection and lock cleanup")
}
