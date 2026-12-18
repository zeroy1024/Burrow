package mcp

import (
	"testing"

	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestDesktopAndManagedSourcesOutsideMCP(t *testing.T) {
	ctx := t.Context()
	core, controller := bootCoreForIntegrationTest(t)
	in := coreapp.NewSiteInput(coreapp.ScopeSSH)
	in.Name, in.Host, in.User, in.Group, in.CreateGroup = "SSH", "lab.test", "user", "Lab", true
	ssh, err := core.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, proto := range []string{"rdp", "vnc"} {
		in.Name, in.CreateGroup = proto, false
		in.ChangeProtocol(proto)
		item, err := core.SaveSite(ctx, in, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = controller.Backend().resolveRuntime(Connection{ConnectionInfo: ConnectionInfo{ID: item.ID, Protocol: "ssh"}}); err == nil {
			t.Fatal("desktop resolved by forged ID", proto)
		}
	}
	if _, err := core.SaveSource(ctx, asset.Source{Name: "JMS", Site: "https://example.invalid"}); err != nil {
		t.Fatal(err)
	}
	list, err := controller.Backend().Connections(ctx)
	if err != nil || len(list) != 1 || list[0].ID != ssh.ID || list[0].Protocol != "ssh" {
		t.Fatal("wrong MCP catalog", len(list), err)
	}
}
