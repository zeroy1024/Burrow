// Package testkit exposes minimal typed aliases and constructors from
// core/internal packages for cross-module client tests (e.g. desktop tests).
// Production client packages must never import this package; arch tests enforce this.
package testkit

import (
	"context"
	"io"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/netstats"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/infra/wggateway"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/remotedesktop"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
	"golang.org/x/crypto/ssh"
)

// Store test helpers.
const LocalUserKeyName = store.LocalUserKeyName

type (
	MCPCommandRule = store.MCPCommandRule
	MCPEvent       = store.MCPEvent
	MCPGrant       = store.MCPGrant
	MCPKey         = store.MCPKey
	MCPOperation   = store.MCPOperation
	MCPPolicy      = store.MCPPolicy
	MCPTask        = store.MCPTask
)

func OpenStore(ctx context.Context, path string) (*store.Store, error) {
	return store.Open(ctx, path)
}

// Vault test helpers.
var ErrVaultNotFound = vault.ErrNotFound

func OpenVaultWithKeyStore(ctx context.Context, db *store.Store, dir string, ks vault.KeyStore) (*vault.Manager, error) {
	return vault.OpenWithKeyStore(ctx, db, dir, ks)
}

// File client test helpers.
type (
	FileClient    = fileclient.Client
	FTPConfig     = fileclient.FTPConfig
	RenameOptions = fileclient.RenameOptions
)

// Hostinfo / monitor test helpers.
const (
	PlatformDarwin  = hostinfo.Darwin
	PlatformLinux   = hostinfo.Linux
	PlatformWindows = hostinfo.Windows
	PlatformOther   = hostinfo.Other
	MetricCPU       = hostinfo.MetricCPU
	MetricMemory    = hostinfo.MetricMemory
	MetricMount     = hostinfo.MetricMount
)

type (
	MetricProcess = hostinfo.Process
	MetricUsage   = hostinfo.Usage
)

// Netstats & remote desktop test helpers.
type NetMeter = netstats.Meter

func StartRemoteDesktop(parent context.Context, driver remotedesktop.Driver, policy *remote.Policy, readOnly bool, notify func()) *remotedesktop.Session {
	return remotedesktop.Start(parent, driver, policy, readOnly, notify)
}

func StartMeteredRemoteDesktop(parent context.Context, driver remotedesktop.Driver, policy *remote.Policy, readOnly bool, notify func(), meter *netstats.Meter) *remotedesktop.Session {
	return remotedesktop.StartMetered(parent, driver, policy, readOnly, notify, meter)
}

// WireGuard credential test helper.
type WGCredential = wggateway.Credential

// Catalog service test helpers.
type (
	CatalogService     = catalog.Service
	WireGuardSaveInput = catalog.WireGuardSaveInput
)

func NewCatalogID() string { return catalog.NewID() }

var (
	DefaultPreferences    = catalog.DefaultPreferences
	DefaultTerminalConfig = catalog.DefaultTerminalConfig
	ValidatePreferences   = catalog.ValidatePreferences
)

func HostFactsKey(route []profile.GatewayHop, ep profile.Endpoint) string {
	return catalog.HostFactsKey(route, ep)
}
func GatewayCredentialKey(id string) string   { return catalog.GatewayCredentialKey(id) }
func WireGuardCredentialKey(id string) string { return catalog.WireGuardCredentialKey(id) }

// Connection service test helpers.
const ConnScopeTerminal = conn.ScopeTerminal

type (
	ConnOptions          = conn.Options
	AuthPromptRequest    = conn.AuthPromptRequest
	HostKeyPromptRequest = conn.HostKeyPromptRequest
	WGTunnel             = conn.WGTunnel
)

func ClassifyConnectionError(err error) errcode.Code { return conn.ClassifyConnectionError(err) }

// Transfer service test helpers.
const TransferOwnerDesktop = transfer.OwnerDesktop

type (
	TransferOptions        = transfer.Options
	TransferEnqueueRequest = transfer.EnqueueRequest
)

// FixtureShellStream matches terminal.Conn for standalone SSH pane integration tests.
type FixtureShellStream interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

// DialSSHFixtureShell opens a single SSH shell against a local integration fixture.
func DialSSHFixtureShell(ctx context.Context, host string, port int, user, keyPath string, hostKey ssh.HostKeyCallback, cols, rows int) (FixtureShellStream, error) {
	client, err := sshclient.Dial(ctx, sshclient.Config{
		Host: host, Port: port, User: user, Auth: "key", KeyPath: keyPath, HostKey: hostKey,
	})
	if err != nil {
		return nil, err
	}
	stream, err := client.OpenShell(ctx, sshclient.ShellOptions{Columns: cols, Rows: rows})
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return stream, nil
}
