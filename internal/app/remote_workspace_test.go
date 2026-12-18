package app

import (
	"bytes"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"testing"
)

func TestManagedSnapshotRoundTrip(t *testing.T) {
	ref := asset.Ref{SourceID: "company", IdentityID: "jane", OrgID: "org", AssetID: "vm", AccountID: "admin", Protocol: "ssh"}
	local := profile.Endpoint{Name: "Test", Host: "vm.example", Port: 22, Config: profile.Config{ID: "local", Auth: "agent"}}
	first := &workspace.Session{Connection: 1, Endpoint: local}
	second := &workspace.Session{Managed: &ref}
	layout := &workspace.Layout[workspace.Session]{Ratio: .4, First: &workspace.Layout[workspace.Session]{Session: first}, Second: &workspace.Layout[workspace.Session]{Session: second}}
	ws := workspace.Snapshot{Version: workspace.RemoteVersion, Connections: []workspace.Connection{{ID: 1, Endpoint: local}}, Tabs: []workspace.SavedTab{{Root: layout, Focused: 1, Maximized: true}}}
	if err := ws.Validate(nil); err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodeWorkspace(&ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded.Endpoints) != 1 || bytes.Count(encoded.Layout, []byte("endpointRef")) != 2 || bytes.Contains(encoded.Layout, []byte("vm.example")) || first.Endpoint.Host != local.Host {
		t.Fatalf("managed leaf leaked local data: %s", encoded.Layout)
	}
	decoded, err := DecodeWorkspace(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := decoded.Validate(nil); err != nil {
		t.Fatal(err)
	}
	tab := decoded.Tabs[0]
	if tab.Root.Ratio != .4 || !tab.Maximized || tab.Focused != 1 || *tab.Root.Second.Session.Managed != ref || tab.Root.First.Session.Endpoint.Host != local.Host {
		t.Fatalf("lost layout: %+v", tab)
	}
	ws.Version = 2
	if ws.Validate(nil) == nil {
		t.Fatal("managed data in V2")
	}
	ws.Version = 3
	bad := ref
	bad.AssetID = "../org"
	for _, mixed := range []workspace.Session{{Managed: &ref, ProfileID: "local"}, {Managed: &ref, Endpoint: local}, {Managed: &ref, EndpointRef: "digest"}, {Managed: &ref, Connection: 1}, {Managed: &bad}, {Managed: &ref, Temporary: true}} {
		layout.Second.Session = &mixed
		if ws.Validate(nil) == nil {
			t.Fatal("accepted invalid managed leaf")
		}
	}
}
