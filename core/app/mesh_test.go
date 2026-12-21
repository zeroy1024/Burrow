package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

func TestMeshGatewayPersistenceAndIdentity(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	boot := func() *App {
		a := New(Capabilities{DataDir: dir}, PhoneProfile())
		if e := a.Boot(ctx); e != nil {
			t.Fatal(e)
		}
		return a
	}
	a := boot()
	secret := "fixture-network-credential"
	in := GatewayInput{Gateway: GatewayRecord{Name: "Lab", Kind: "easytier", Mesh: &profile.MeshConfig{NetworkName: "lab", IPv4: "10.20.30.1/24", Peers: "tcp://localhost:11010, udp://localhost:11010"}}, MeshSecret: secret}
	saved, e := a.SaveGateway(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if !saved.Mesh.SecretSaved || saved.Mesh.Peers != "tcp://localhost:11010 udp://localhost:11010" {
		t.Fatal("mesh not normalized")
	}
	if e = a.SetDefaultGateway(ctx, saved.ID); e != nil {
		t.Fatal(e)
	}
	overlay, e := a.Catalog().CaptureGatewayRoute(profile.Endpoint{})
	if e != nil || len(overlay) != 1 || overlay[0].Mesh == nil {
		t.Fatalf("invalid default route %v", e)
	}
	cp := profile.CloneGatewayHops(overlay)
	cp[0].Mesh.NetworkName = "other"
	if overlay[0].Mesh.NetworkName != "lab" || profile.SameRoute(&cp, &overlay) {
		t.Fatal("captured mesh route identity is not isolated")
	}
	cfg, e := a.Catalog().MeshCredential(ctx, saved.ID, saved.Kind, saved.Mesh.CredentialRevision)
	if e != nil || cfg.Secret != secret {
		t.Fatalf("vault credential missing %v", e)
	}
	if e = a.SetDefaultGateway(ctx, ""); e != nil {
		t.Fatal(e)
	}
	if e = a.Close(); e != nil {
		t.Fatal(e)
	}
	a = boot()
	defer a.Close()
	loaded, ok := a.Gateway(saved.ID)
	if !ok || *loaded.Mesh != *saved.Mesh {
		t.Fatal("gateway did not survive restart")
	}
	renamed, e := a.SaveGateway(ctx, GatewayInput{Gateway: loaded})
	if e != nil || renamed.Mesh.CredentialRevision != saved.Mesh.CredentialRevision {
		t.Fatalf("blank edit dropped secret %v", e)
	}
	in.Gateway = loaded
	in.MeshSecret = "replacement"
	changed, e := a.SaveGateway(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.Catalog().MeshCredential(ctx, saved.ID, saved.Kind, cfg.Revision); e == nil {
		t.Fatal("old route accepted a new credential")
	}
	if e = a.Catalog().UpdateMeshState(ctx, saved.ID, cfg, []byte("stale")); e == nil {
		t.Fatal("late state update accepted")
	}
	changed.Kind = "tailscale"
	changed.Mesh = &profile.MeshConfig{Hostname: "burrow"}
	tail, e := a.SaveGateway(ctx, GatewayInput{Gateway: changed})
	if e != nil {
		t.Fatal(e)
	}
	identity, e := a.Catalog().MeshCredential(ctx, tail.ID, tail.Kind, tail.Mesh.CredentialRevision)
	if e != nil || identity.Secret != "" || len(identity.State) != 0 {
		t.Fatalf("protocol inherited old credentials %v", e)
	}
	state := []byte("private-test-node")
	if e = a.Catalog().UpdateMeshState(ctx, tail.ID, identity, state); e != nil {
		t.Fatal(e)
	}
	c, e := a.Catalog().MeshCredential(ctx, tail.ID, tail.Kind, identity.Revision)
	if e != nil || !bytes.Equal(c.State, state) {
		t.Fatalf("state persistence %v", e)
	}
	exposed, e := json.Marshal([]any{a.CatalogSnapshot().Gateways, overlay})
	if e != nil || bytes.Contains(exposed, state) || bytes.Contains(exposed, []byte(secret)) {
		t.Fatal("identity exposed in catalog")
	}
	item, e := a.Store().ReadVaultItem(ctx, catalog.MeshCredentialKey(tail.ID))
	if e != nil || bytes.Contains(item.Ciphertext, state) {
		t.Fatalf("invalid encrypted record %v", e)
	}
	tail.Mesh.ControlURL = "https://controller.example"
	next, e := a.SaveGateway(ctx, GatewayInput{Gateway: tail})
	if e != nil {
		t.Fatal(e)
	}
	fresh, e := a.Catalog().MeshCredential(ctx, next.ID, next.Kind, next.Mesh.CredentialRevision)
	if e != nil || len(fresh.State) > 0 || fresh.Revision == c.Revision {
		t.Fatal("new controller inherited login")
	}
	if e = a.DeleteGateway(ctx, next.ID, WorkspaceRefs{}); e != nil {
		t.Fatal(e)
	}
	if e = a.Catalog().UpdateMeshState(ctx, next.ID, fresh, state); e == nil {
		t.Fatal("late state revived deleted node")
	}
	if _, e = a.Catalog().ReadSecret(ctx, catalog.MeshCredentialKey(next.ID)); !errors.Is(e, vault.ErrNotFound) {
		t.Fatalf("vault cleanup %v", e)
	}
}

func TestMeshRejectInvalidRoutingAndCredentialBearingURLs(t *testing.T) {
	for _, c := range []struct {
		kind   string
		config profile.MeshConfig
	}{
		{"zerotier", profile.MeshConfig{NetworkID: "bad"}},
		{"easytier", profile.MeshConfig{NetworkName: "test", Peers: "tcp://user@example.net:445"}},
		{"tailscale", profile.MeshConfig{ControlURL: "http://example.com"}},
		{"tailscale", profile.MeshConfig{ControlURL: "https://example.com?foo=1"}},
	} {
		c.config.CredentialRevision = "rev"
		if e := c.config.Validate(c.kind); e == nil {
			t.Fatalf("invalid %s accepted", c.kind)
		}
	}
	hop := profile.GatewayHop{ID: "test", Kind: "zerotier", Mesh: &profile.MeshConfig{CredentialRevision: "one", NetworkID: "8056c2e21c000001"}}
	s := profile.GatewayHop{ID: "proxy", Kind: "socks5", SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080}}
	if e := profile.ValidateRoute([]profile.GatewayHop{hop, s}); e != nil {
		t.Fatal(e)
	}
	if e := profile.ValidateRoute([]profile.GatewayHop{s, hop}); e == nil {
		t.Fatal("mesh accepted after a proxy")
	}
}
