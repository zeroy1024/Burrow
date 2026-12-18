//go:build !jms_oauth_lab

package app

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func TestPluginPreflightExistingRoutes(t *testing.T) {
	t.Setenv("BURROW_DEV_PLUGIN_DIR", "")
	ctx := t.Context()
	dir := t.TempDir()
	a := remoteCore(t, dir)
	g, err := a.SaveGateway(ctx, GatewayInput{Gateway: GatewayRecord{
		Name: "Lab", Kind: plugin.Tailscale, Mesh: &profile.MeshConfig{Hostname: "gateway-lab"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetDefaultGateway(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	in := NewSiteInput(ScopeSSH)
	in.ChangeProtocol("rdp")
	in.Host, in.User, in.Group, in.CreateGroup = "desktop.invalid", "user", "Lab", true
	host, err := a.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	in.ChangeProtocol("vnc")
	in.Group, in.CreateGroup, in.Host = "Lab", false, "vnc.invalid"
	vnc, err := a.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	src, err := a.SaveSource(ctx, asset.Source{Name: "Lab", Site: "https://bastion.invalid", Username: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	a = remoteCore(t, dir)
	got, err := a.PluginUsage(ctx)
	want := map[string]PluginImpact{
		plugin.Tailscale: {Gateways: 1, Hosts: 2, Sites: 1},
		plugin.RDP:       {Hosts: 1}, plugin.VNC: {Hosts: 1}, plugin.JumpServer: {Sites: 1},
	}
	if err != nil || !maps.Equal(got, want) {
		t.Fatal("missing inherited route", got, err)
	}
	names := a.PluginPreflight(true, true)
	if len(names) != len(want) {
		t.Fatal("incomplete preflight", names)
	}
	for id := range want {
		if !slices.Contains(names, plugin.Name(id)) {
			t.Fatal("missing provider", id, names)
		}
	}
	check := func(primary string, err error) {
		t.Helper()
		var e *errcode.Error
		if !errors.As(err, &e) || e.Code != "pluginRequired" || e.Args["names"] != plugin.Name(primary)+", "+plugin.Name(plugin.Tailscale) {
			t.Fatal("missing both providers before prompting or dialing", primary, err)
		}
	}
	saved, ok := a.Host(host.ID)
	if !ok {
		t.Fatal("missing host")
	}
	_, err = a.OpenDesktop(ctx, DesktopOptions{Endpoint: saved.Endpoint})
	check(plugin.RDP, err)
	_, err = a.OpenDesktop(ctx, DesktopOptions{Endpoint: vnc.Endpoint})
	check(plugin.VNC, err)
	_, err = a.LoginSource(ctx, src.ID, "", nil)
	check(plugin.JumpServer, err)
	if err := a.PluginOperation(ctx, plugin.RDP, "launch", ""); !errors.Is(err, plugin.ErrInvalid) {
		t.Fatal(err)
	}
	for _, entry := range a.Plugins() {
		if entry.Installed || entry.Running != 0 {
			t.Fatal("preflight had side effects", entry)
		}
	}
}
