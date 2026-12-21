package catalog

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
)

func MeshCredentialKey(id string) string { return "gateway/" + id + "/mesh" }

type MeshCredential struct {
	Revision string `json:"revision"`
	Kind     string `json:"kind"`
	Secret   string `json:"secret,omitempty"`
	State    []byte `json:"state,omitempty"`
}

func (c MeshCredential) item(id string) (vault.PlainItem, error) {
	b, err := json.Marshal(c)
	return vault.PlainItem{ID: MeshCredentialKey(id), Kind: "gateway_password", Revision: c.Revision, Data: b}, err
}

func (s *Service) MeshCredential(ctx context.Context, id, kind, revision string) (MeshCredential, error) {
	b, err := s.ReadSecret(ctx, MeshCredentialKey(id))
	if err != nil {
		return MeshCredential{}, err
	}
	defer clear(b)
	var c MeshCredential
	if err := json.Unmarshal(b, &c); err != nil {
		return MeshCredential{}, err
	}
	if c.Revision == "" || c.Revision != revision || c.Kind != kind {
		return MeshCredential{}, errcode.New("meshCredentialChanged")
	}
	return c, nil
}

// UpdateMeshState is called by a live node. A deleted or replaced credential
// must never be recreated when an old node flushes its last state.
func (s *Service) UpdateMeshState(ctx context.Context, id string, c MeshCredential, state []byte) error {
	vm, err := s.unlockedVault()
	if err != nil {
		return err
	}
	c.State = state
	item, err := c.item(id)
	if err != nil {
		return err
	}
	defer clear(item.Data)
	return vm.UpdateExisting(ctx, item)
}

func (s *Service) PrepareMeshGateway(ctx context.Context, g, old GatewayRecord, secret string, reset bool) (GatewayRecord, []vault.PlainItem, error) {
	if g.Mesh == nil {
		return GatewayRecord{}, nil, errcode.New("meshInvalidConfig")
	}
	cfg := *g.Mesh
	cfg.Normalize()
	if g.Kind == "tailscale" {
		secret = strings.TrimSpace(secret)
	}
	if len(secret) > 4096 || strings.ContainsRune(secret, 0) || g.Kind == "zerotier" && secret != "" {
		return GatewayRecord{}, nil, errcode.New("meshInvalidSecret")
	}
	g = GatewayRecord{ID: g.ID, Name: strings.TrimSpace(g.Name), Kind: g.Kind, Mesh: &cfg}
	// Server changes never inherit a login or a key meant for another server.
	same := old.Kind == g.Kind && old.Mesh != nil && old.Mesh.ControlURL == cfg.ControlURL && old.Mesh.NetworkID == cfg.NetworkID
	if same && !reset && secret == "" {
		cfg.CredentialRevision = old.Mesh.CredentialRevision
		cfg.SecretSaved = old.Mesh.SecretSaved
		if *old.Mesh == cfg {
			return g, nil, cfg.Validate(g.Kind)
		}
	}
	cred := MeshCredential{Kind: g.Kind, Secret: secret}
	if same && !reset && secret == "" {
		prev, err := s.MeshCredential(ctx, g.ID, g.Kind, old.Mesh.CredentialRevision)
		if err != nil {
			return GatewayRecord{}, nil, err
		}
		cred = prev
	}
	cred.Revision = NewID()
	cfg.CredentialRevision = cred.Revision
	cfg.SecretSaved = cred.Secret != ""
	if err := cfg.Validate(g.Kind); err != nil {
		return GatewayRecord{}, nil, err
	}
	item, err := cred.item(g.ID)
	if err != nil {
		return GatewayRecord{}, nil, err
	}
	return g, []vault.PlainItem{item}, nil
}
