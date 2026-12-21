package gatewayview

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func switchGatewayKind(t *testing.T, tt *ui.Tester, from, to string) {
	t.Helper()
	tt.Advance(300 * time.Millisecond)
	if err := tt.Click(from); err != nil {
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText(locales.T("gatewayJumpsAndProxies")) || !tt.HasText(locales.T("gatewayTunnelsAndNetworks")) {
		t.Fatalf("missing grouped gateway options: %v", tt.Texts())
	}
	if err := tt.Click(to); err != nil {
		t.Fatal(err)
	}
}

func TestMeshGatewayEditorAndDetails(t *testing.T) {
	core := bootTestApp(t, nil)
	v := New(Deps{ExtensionEnabled: func(string) bool { return true }, App: core, Host: &fakeShellActions{}})
	for _, c := range []struct{ kind, label string }{
		{"easytier", locales.T("meshNetworkName")}, {"zerotier", locales.T("meshNetworkID")}, {"tailscale", locales.T("meshHostname")},
	} {
		menu := ui.NewTester(func(ctx *ui.Context) {
			uikit.Install(ctx)
			v.Render(ctx)
		}, 1100, 720)
		if err := menu.Click(locales.T("messageAddGateway")); err != nil {
			t.Fatal(err)
		}
		menu.Advance(200 * time.Millisecond)
		if err := menu.Click(gatewayKindLabel(c.kind)); err != nil {
			t.Fatal(err)
		}
		d := v.draft
		if d == nil || d.value.Kind != c.kind {
			t.Fatalf("expected %s from the add menu", c.kind)
		}
		if d.inputValues() != d.initial {
			t.Fatal("new dialog dirty")
		}
		d.value.Name = "Lab " + gatewayKindLabel(c.kind)
		switch c.kind {
		case "easytier":
			d.value.Mesh.NetworkName = "lab"
			d.value.Mesh.Peers = "tcp://127.0.0.1:11010"
			d.meshes[c.kind].secret = "example"
		case "zerotier":
			d.value.Mesh.NetworkID = "8056c2e21c000001"
		case "tailscale":
			d.value.Mesh.Hostname = "burrow"
		}
		render := func(modal bool) *ui.Tester {
			return ui.NewTester(func(ctx *ui.Context) {
				uikit.Install(ctx)
				v.Render(ctx)
				if modal {
					v.RenderModals(ctx)
				}
			}, 1100, 720)
		}
		tt := render(true)
		if _, found := tt.Find(c.label); !found {
			t.Fatalf("missing %s editor", c.kind)
		}
		if c.kind == "easytier" {
			switchGatewayKind(t, tt, "EasyTier", "Tailscale")
			if d.value.Kind != "tailscale" || d.meshes["tailscale"].secret != "" {
				t.Fatal("protocol or secret crossed drafts")
			}
			d.meshes["tailscale"].secret = "other"
			switchGatewayKind(t, tt, "Tailscale", "EasyTier")
			if d.value.Kind != "easytier" || d.value.Mesh.NetworkName != "lab" || d.meshes[c.kind].secret != "example" {
				t.Fatal("draft lost on switch")
			}
		}
		v.saveGateway(d)
		v.Wait()
		if !d.errorText.Empty() {
			t.Fatalf("save %s: %s", c.kind, d.errorText.String())
		}
		if d.meshes[c.kind].secret != "" {
			t.Fatal("retained secret draft")
		}
		if _, ok := render(false).Find(c.label); !ok {
			t.Fatalf("missing details for %s", c.kind)
		}
		v.OpenEditDialog(d.value.ID)
		if v.draft.meshes[c.kind].secret != "" || v.draft.inputValues() != v.draft.initial {
			t.Fatal("reopen exposed secret or dirty settings")
		}
		v.ClearTransientState()
	}
}
