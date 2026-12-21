package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/infra/wgconfig"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

type (
	ConnSnapshot = conn.Snapshot
	TunnelState  = conn.TunnelState
	TunnelStatus = conn.TunnelStatus
)

const (
	TunnelOffline    = conn.TunnelOffline
	TunnelConnecting = conn.TunnelConnecting
	TunnelNeedsAuth  = conn.TunnelNeedsAuth
	TunnelOnline     = conn.TunnelOnline
	TunnelError      = conn.TunnelError
)

func (a *App) GatewayTunnel(id string) (TunnelStatus, bool) { return a.conn.GatewayTunnel(id) }

func (a *App) ConnSnapshot() ConnSnapshot { return a.conn.Snapshot() }

func (a *App) Gateway(id string) (GatewayRecord, bool) { return a.catalog.GatewayByID(id) }

func (a *App) GatewayChain(id string, preview *GatewayRecord) ([]GatewayRecord, error) {
	return a.catalog.GatewayChain(id, preview)
}

func GenerateWireGuardKey() (string, error) { return profile.GenerateWireGuardKey() }

// WireGuardClientKey previews the public key without retrieving an existing private key.
func WireGuardClientKey(private string, stored *profile.WireGuardConfig) string {
	if private == "" && stored != nil && stored.CredentialRevision != "" {
		return stored.ClientPublicKey
	}
	if private == "" {
		return ""
	}
	public, err := profile.WireGuardPublicKey(strings.TrimSpace(private))
	if err != nil {
		return ""
	}
	return public
}

type GatewayInput struct {
	MeshSecret                                             string
	ResetMeshIdentity                                      bool
	Gateway                                                GatewayRecord
	Port, Password                                         string
	Authenticate, PasswordChanged, ClearPassword           bool
	Addresses, AllowedIPs, DNS, MTU, Keepalive, ListenPort string
	PrivateKey, PresharedKey                               string
	RemovePresharedKey                                     bool
}

func (a *App) SaveGateway(ctx context.Context, input GatewayInput) (GatewayRecord, error) {
	var saved GatewayRecord
	err := a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		g, changes, err := input.prepare(ctx, draft)
		if err != nil {
			return nil, err
		}
		saved, err = draft.UpsertGateway(g)
		return changes, err
	})
	if err != nil {
		return GatewayRecord{}, err
	}
	return saved, nil
}

func (in GatewayInput) prepare(ctx context.Context, draft *catalog.Service) (GatewayRecord, *store.VaultChanges, error) {
	g := in.Gateway
	if g.ID == "" {
		g.ID = profile.NewID()
	}
	previous, _ := draft.GatewayByID(g.ID)
	var items []vault.PlainItem
	var deleted []string
	var err error
	if !profile.IsMesh(g.Kind) {
		g.Mesh = nil
	}
	switch g.Kind {
	case "easytier", "zerotier", "tailscale":
		g, items, err = draft.PrepareMeshGateway(ctx, g, previous, in.MeshSecret, in.ResetMeshIdentity)
		deleted = []string{catalog.GatewayCredentialKey(g.ID), catalog.WireGuardCredentialKey(g.ID)}
	case "ssh":
		g.SOCKS, g.WG, g.UpstreamID = nil, nil, ""
		g.Name = strings.TrimSpace(g.Name)
		changes, err := draft.PrepareDeleteGatewaySecrets(g.ID)
		return g, changes, err
	case "wireguard":
		wg := catalog.WireGuardSaveInput{
			ID: g.ID, Name: g.Name, Addresses: in.Addresses, AllowedIPs: in.AllowedIPs, DNS: in.DNS,
			MTU: in.MTU, Keepalive: in.Keepalive, ListenPort: in.ListenPort,
			PrivateKey: in.PrivateKey, PresharedKey: in.PresharedKey, RemovePresharedKey: in.RemovePresharedKey,
		}
		if g.WG != nil {
			wg.Endpoint, wg.PublicKey = g.WG.Endpoint, g.WG.PublicKey
		}
		if previous.WG != nil {
			wg.ClientPublicKey, wg.CredentialRevision = previous.WG.ClientPublicKey, previous.WG.CredentialRevision
		}
		deleted = []string{catalog.GatewayCredentialKey(g.ID)}
		g, items, err = draft.PrepareWireGuardGateway(ctx, wg)
	case "socks5":
		port, _ := strconv.Atoi(in.Port)
		proxy := catalog.SOCKSSaveInput{
			ID: g.ID, Name: g.Name, UpstreamID: g.UpstreamID, Port: port, Password: in.Password,
			PasswordChanged: in.PasswordChanged, ClearPassword: in.ClearPassword,
		}
		if g.SOCKS != nil {
			proxy.Address = g.SOCKS.Address
			if in.Authenticate {
				proxy.Username = g.SOCKS.Username
			}
		}
		if in.Authenticate && strings.TrimSpace(proxy.Username) == "" {
			return GatewayRecord{}, nil, errcode.New("messageEnterAUsername")
		}
		if previous.SOCKS != nil {
			proxy.PasswordSaved, proxy.PasswordRev = previous.SOCKS.PasswordSaved, previous.SOCKS.PasswordRevision
		}
		g, items, deleted, err = catalog.PrepareSOCKSGateway(proxy)
	default:
		return GatewayRecord{}, nil, errcode.New("messageUnknownGatewayType")
	}
	defer func() {
		for _, item := range items {
			clear(item.Data)
		}
	}()
	if err != nil {
		return GatewayRecord{}, nil, err
	}
	if previous.Mesh != nil && !profile.IsMesh(g.Kind) {
		deleted = append(deleted, catalog.MeshCredentialKey(g.ID))
	}
	changes, err := draft.PrepareCatalogVaultChanges(items, deleted)
	return g, changes, err
}

func (a *App) SetDefaultGateway(ctx context.Context, id string) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		return nil, draft.SetDefaultGateway(id)
	})
}

// WorkspaceRefs includes disconnected tabs whose captured routes are still recoverable.
type WorkspaceRefs struct{ Terminal, Files bool }
type GatewayUsage struct {
	WorkspaceRefs
	Connected bool
}

func (a *App) GatewayUsage(id string, tabs WorkspaceRefs) GatewayUsage {
	usage := GatewayUsage{WorkspaceRefs: tabs, Connected: a.conn.RefCount(conn.RefFilter{GatewayID: id}) > 0}
	for _, task := range a.transfer.Snapshot().Tasks {
		if route := task.Session.Endpoint.GatewayRoute; route != nil {
			for _, h := range *route {
				if h.ID == id {
					usage.Files = true
					return usage
				}
			}
		}
	}
	return usage
}

func (a *App) ActiveGatewayIDs() map[string]bool {
	live := a.conn.ActiveGatewayIDs()
	for _, task := range a.transfer.Snapshot().Tasks {
		if route := task.Session.Endpoint.GatewayRoute; route != nil {
			for _, h := range *route {
				if h.ID != "" {
					live[h.ID] = true
				}
			}
		}
	}
	return live
}

func (a *App) DeleteGateway(ctx context.Context, id string, tabs WorkspaceRefs) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		sources, err := a.Sources(ctx)
		if err != nil {
			return nil, err
		}
		for _, source := range sources {
			if source.Gateway == id {
				return nil, errcode.New("messageTheGatewayIsStillReferenced")
			}
		}
		usage := a.GatewayUsage(id, tabs)
		if usage.Connected || usage.Terminal || usage.Files {
			return nil, errcode.New("messageTheGatewayIsStillReferenced")
		}
		if _, err := draft.DeleteGateway(id); err != nil {
			return nil, err
		}
		return draft.PrepareDeleteGatewaySecrets(id)
	})
}

type WireGuardImport struct {
	Name                     string
	Config                   profile.WireGuardConfig
	PrivateKey, PresharedKey string
}

func ReadWireGuardConfig(path string) (WireGuardImport, error) {
	file, err := os.Open(path)
	if err != nil {
		return WireGuardImport{}, err
	}
	data, err := io.ReadAll(io.LimitReader(file, wgconfig.MaxConfigSize+1))
	defer clear(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return WireGuardImport{}, err
	}
	config, creds, err := wgconfig.Parse(data)
	if err != nil {
		return WireGuardImport{}, err
	}
	return WireGuardImport{Name: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), Config: config, PrivateKey: creds.PrivateKey, PresharedKey: creds.PresharedKey}, nil
}

type GatewayTestProgress = conn.GatewayTestProgress
type GatewayTestResult = conn.GatewayTestResult

// A test always uses the exact route shown while it is running.
type GatewayTest struct {
	app   *App
	route []profile.GatewayHop
}

func (a *App) PrepareGatewayTest(id string) (GatewayTest, error) {
	if err := a.checkBusinessReady(); err != nil {
		return GatewayTest{}, err
	}
	route, err := a.catalog.ResolveGatewayRoute(id)
	return GatewayTest{app: a, route: route}, err
}

func (t GatewayTest) Route() []profile.GatewayHop { return profile.CloneGatewayHops(t.route) }

func (t GatewayTest) Run(ctx context.Context, progress func(GatewayTestProgress)) GatewayTestResult {
	return t.app.conn.TestGatewayChain(ctx, t.route, progress)
}
