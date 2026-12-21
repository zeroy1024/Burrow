package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/mesh"
	"github.com/zeroy1024/Burrow/core/internal/infra/overlaynode"
	"github.com/zeroy1024/Burrow/core/internal/infra/rdp"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/tsnode"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/infra/wgconfig"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/monitor"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
	"golang.org/x/crypto/ssh"
)

// PrepareProcessEnv sanitizes process-level environment variables before
// initializing client subsystems so inherited shell settings do not hijack
// embedded protocol runtimes such as Tailscale.
func PrepareProcessEnv() {
	tsnode.SanitizeProcessEnv()
}

type dirtySubscriber struct {
	id uint64
	fn func(Topic)
}

type trimHook struct {
	id uint64
	fn func(MemoryPressure)
}

// App is the thin, headless L3 application coordinator. It owns no transport
// pools, transfer queues, or catalog internals directly; it composes the L2
// services with narrow adapters, serial persistence, lifecycle gating, and
// cross-module sagas.
type App struct {
	caps    Capabilities
	profile RuntimeProfile

	ctx    context.Context
	cancel context.CancelFunc

	catalog  *catalog.Service
	conn     *conn.Service
	transfer *transfer.Service
	monitor  *monitor.Service
	writer   *PersistWriter

	stateMu          sync.RWMutex
	store            *store.Store
	vault            *vault.Manager
	booted           bool
	savedWorkspace   *workspace.Snapshot
	workspaceLoadErr error
	startupNotice    *StartupNotice
	startupErr       error
	migrationStage   string
	lifecycleHooks   *LifecycleHooks
	workspaceFn      func() workspace.Snapshot

	phase               atomic.Int32
	backgrounded        atomic.Bool
	businessInitialized atomic.Bool

	readyCh   chan struct{}
	readyOnce sync.Once

	dirtyMu   sync.RWMutex
	nextSubID uint64
	dirtySubs []dirtySubscriber

	trimMu     sync.RWMutex
	nextTrimID uint64
	trimHooks  []trimHook

	sagaMu              sync.Mutex
	siteDeletionProfile string
	protectionChanging  bool

	desktops     desktopSessions
	managed      managedSources
	nextFiles    atomic.Uint64
	nextTerminal atomic.Uint64
	settingsMu   sync.Mutex
	lifecycleMu  sync.Mutex
	quitDone     bool
	quitRelaunch bool
	quitErr      error
}

// New constructs an unbooted App, wiring all four L2 services together through
// narrow adapters and applying RuntimeProfile budgets. Call Boot to open
// SQLite and the vault, and call PrepareQuit (or Close) to release resources.
func New(caps Capabilities, prof RuntimeProfile) *App {
	prof = normalizeRuntimeProfile(prof)
	if caps.AppVersion == "" {
		caps.AppVersion = "dev"
	}
	caps.SupportedLocales = slices.Clone(caps.SupportedLocales)
	if caps.NativeLibDir != "" {
		rdp.SetLibraryDir(caps.NativeLibDir)
		mesh.SetLibraryDir(caps.NativeLibDir)
	}

	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		caps:        caps,
		profile:     prof,
		ctx:         ctx,
		cancel:      cancel,
		writer:      NewPersistWriter(),
		workspaceFn: caps.WorkspaceSnapshot,
		readyCh:     make(chan struct{}),
	}
	a.phase.Store(int32(PhaseBooting))

	a.catalog = catalog.New(catalog.Options{
		LegacyKeyStore:        caps.LegacyKeyStore,
		LegacyCredentialStore: caps.LegacyCredentialStore,
		DataDir:               caps.DataDir,
		SupportedLocales:      caps.SupportedLocales,
		SyncGlobalTermTheme:   caps.SyncGlobalTermTheme,
		OnDirty:               func() { a.NotifyDirty(TopicCatalog) },
	})

	connOpts := conn.Options{}
	if caps.ConnOptions != nil {
		connOpts = *caps.ConnOptions
	}
	if connOpts.ParentContext == nil {
		connOpts.ParentContext = a.ctx
	}
	connOpts.CheckAdmission = a.checkBusinessReady
	if connOpts.ExtensionEnabled == nil {
		connOpts.ExtensionEnabled = a.ExtensionEnabled
	}
	if connOpts.DefaultGatewayID == nil {
		connOpts.DefaultGatewayID = func() string { return a.catalog.Snapshot().DefaultGatewayID }
	}
	if connOpts.Secrets == nil {
		connOpts.Secrets = catalogSecretProvider{catalog: a.catalog}
	}
	if connOpts.MeshIdentity == nil {
		connOpts.MeshIdentity = func(ctx context.Context, id, kind, revision string) (overlaynode.Identity, error) {
			cred, err := a.catalog.MeshCredential(ctx, id, kind, revision)
			if err != nil {
				return overlaynode.Identity{}, mapSecretNotFound(err)
			}
			out := overlaynode.Identity{Secret: cred.Secret, State: cred.State}
			cred.State = nil
			out.Save = func(ctx context.Context, state []byte) error { return a.catalog.UpdateMeshState(ctx, id, cred, state) }
			return out, nil
		}
	}
	if connOpts.HostKeys == nil {
		connOpts.HostKeys = appHostKeyStore{app: a}
	}
	if connOpts.Prompter == nil {
		connOpts.Prompter = caps.Prompter
	}
	customConnDirty := connOpts.OnDirty
	connOpts.OnDirty = func() {
		if customConnDirty != nil {
			customConnDirty()
		}
		a.NotifyDirty(TopicConn)
	}
	customHostFacts := connOpts.OnHostFacts
	connOpts.OnHostFacts = func(key string, facts hostinfo.Facts) {
		a.handleCollectedHostFacts(key, facts)
		if customHostFacts != nil {
			customHostFacts(key, facts)
		}
	}
	a.conn = conn.New(connOpts)

	monOpts := monitor.Options{}
	if caps.MonitorOptions != nil {
		monOpts = *caps.MonitorOptions
	}
	if monOpts.MaxHistoryPoints <= 0 {
		monOpts.MaxHistoryPoints = prof.MaxMonitorHistoryPoints
	}
	if monOpts.LowMemoryHistoryPoints <= 0 {
		monOpts.LowMemoryHistoryPoints = prof.LowMemoryMonitorHistoryPoints
	}
	customMonDirty := monOpts.OnDirty
	monOpts.OnDirty = func(targetKey string) {
		if customMonDirty != nil {
			customMonDirty(targetKey)
		}
		a.NotifyDirty(TopicMonitor)
	}
	a.monitor = monitor.New(monOpts)

	trOpts := transfer.Options{}
	if caps.TransferOptions != nil {
		trOpts = *caps.TransferOptions
	}
	trOpts.CheckAdmission = a.checkBusinessReady
	if caps.OnTransferComplete != nil {
		trOpts.OnTaskComplete = caps.OnTransferComplete
	}
	if caps.KeepCompletedForView != nil {
		trOpts.KeepCompletedForView = caps.KeepCompletedForView
	}
	if trOpts.NeedsPassword == nil {
		trOpts.NeedsPassword = a.transferNeedsPassword
	}
	if trOpts.MaxConcurrent <= 0 {
		trOpts.MaxConcurrent = prof.MaxTransferConcurrency
	}
	if trOpts.OpenClient == nil {
		trOpts.OpenClient = connClientOpener{conn: a.conn, catalog: a.catalog}.OpenClient
	}
	if trOpts.ResolveConflict == nil && caps.ConflictResolver != nil {
		resolver := caps.ConflictResolver
		trOpts.ResolveConflict = resolver.ResolveConflict
	}
	if trOpts.OnPersist == nil {
		trOpts.OnPersist = a.persistTransferPayload
	}
	if trOpts.SaveManifest == nil {
		trOpts.SaveManifest = a.saveTransferManifest
	}
	if trOpts.SaveCheckpoint == nil {
		trOpts.SaveCheckpoint = a.saveTransferCheckpoint
	}
	if trOpts.OnMCPProgress == nil {
		trOpts.OnMCPProgress = a.saveMCPTransferProgress
	}
	customTrDirty := trOpts.OnDirty
	trOpts.OnDirty = func() {
		if customTrDirty != nil {
			customTrDirty()
		}
		a.NotifyDirty(TopicTransfer)
	}
	a.transfer = transfer.New(trOpts)

	return a
}

// Context returns the root lifetime context canceled during PrepareQuit.
func (a *App) Context() context.Context { return a.ctx }

// Capabilities returns a copy of the configured platform capabilities.
func (a *App) Capabilities() Capabilities {
	out := a.caps
	out.SupportedLocales = slices.Clone(a.caps.SupportedLocales)
	return out
}

// Profile returns the active normalized RuntimeProfile.
func (a *App) Profile() RuntimeProfile { return a.profile }

// Catalog returns the composed L2 catalog service.
func (a *App) Catalog() *catalog.Service { return a.catalog }

// Conn returns the composed L2 connection service.
func (a *App) Conn() *conn.Service { return a.conn }

// Transfer returns the composed L2 transfer queue service.
func (a *App) Transfer() *transfer.Service { return a.transfer }

// Monitor returns the composed L2 host monitor service.
func (a *App) Monitor() *monitor.Service { return a.monitor }

// PersistWriter returns the serial headless persistence writer.
func (a *App) PersistWriter() *PersistWriter { return a.writer }

// StorageReady distinguishes startup failures from a recoverable locked workspace.
func (a *App) StorageReady() bool { return a.Store() != nil }

// Store returns the opened SQLite store, or nil before Boot / after PrepareQuit.
func (a *App) Store() *store.Store {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.store
}

// Vault returns the opened vault manager, or nil before Boot / after CloseVault.
func (a *App) Vault() *vault.Manager {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.vault
}

// SavedWorkspace returns a deep copy of the last loaded or saved workspace
// snapshot, or nil if no workspace has been persisted.
func (a *App) SavedWorkspace() *workspace.Snapshot {
	a.stateMu.RLock()
	ws := a.savedWorkspace
	a.stateMu.RUnlock()
	return cloneWorkspaceSnapshot(ws)
}

// WorkspaceLoadErr returns any decode/validation error recorded when loading
// the saved workspace during Boot or unlock.
func (a *App) WorkspaceLoadErr() error {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.workspaceLoadErr
}

// StartupNotice returns a copy of any non-fatal migration notice recorded
// during Boot, or nil if startup completed without notices.
func (a *App) StartupNotice() *StartupNotice {
	a.stateMu.RLock()
	n := a.startupNotice
	a.stateMu.RUnlock()
	if n == nil {
		return nil
	}
	cp := *n
	return &cp
}

// AttachLifecycle binds a service and delivers the current Ready state if it
// attached after Boot. Only one binding can own service lifecycle callbacks.
func (a *App) AttachLifecycle(hooks *LifecycleHooks) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if a.Phase() == PhaseQuitting {
		return ErrAppQuitting
	}
	a.stateMu.Lock()
	if a.lifecycleHooks != nil {
		a.stateMu.Unlock()
		return errors.New("application already has a lifecycle service")
	}
	a.lifecycleHooks = hooks
	a.stateMu.Unlock()
	if hooks.Attach != nil {
		hooks.Attach()
	}
	if a.BusinessReady() && hooks.Ready != nil {
		hooks.Ready()
	}
	return nil
}

// DetachLifecycle removes the binding after the attached service has closed.
func (a *App) DetachLifecycle(hooks *LifecycleHooks) {
	a.stateMu.Lock()
	if a.lifecycleHooks == hooks {
		a.lifecycleHooks = nil
	}
	a.stateMu.Unlock()
}

// SetWorkspaceSnapshot installs or replaces the workspace snapshot provider
// used by SaveCatalogWithWorkspace, SaveDesktopState, and DeleteSite.
func (a *App) SetWorkspaceSnapshot(fn func() workspace.Snapshot) {
	a.stateMu.Lock()
	a.workspaceFn = fn
	a.stateMu.Unlock()
}

func (a *App) serviceLifecycle() LifecycleHooks {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	if a.lifecycleHooks == nil {
		return LifecycleHooks{}
	}
	return *a.lifecycleHooks
}

func (a *App) captureWorkspaceSnapshot() *workspace.Snapshot {
	a.stateMu.RLock()
	fn := a.workspaceFn
	a.stateMu.RUnlock()
	if fn == nil {
		return nil
	}
	ws := fn()
	return &ws
}

func (a *App) handleCollectedHostFacts(key string, facts hostinfo.Facts) {
	a.saveHostFacts(a.ctx, key, facts)
}

func (a *App) saveHostFacts(ctx context.Context, key string, facts HostFacts) <-chan error {
	updated, err := a.catalog.UpdateHostFacts(key, facts)
	if err != nil || !updated || a.Phase() == PhaseQuitting {
		return errChan(err)
	}
	db := a.Store()
	if db == nil {
		return errChan(ErrNotBooted)
	}
	return a.writer.SubmitAsync(ctx, func(wctx context.Context) error {
		// Encode inside the FIFO writer so concurrent collectors always persist
		// the latest merged host facts rather than overwriting with stale snapshots.
		data, err := a.catalog.EncodeHostFacts()
		if err != nil {
			return err
		}
		return db.SaveSetting(wctx, "hostFacts", data)
	})
}

// Close releases resources even if saving fails.
func (a *App) Close() error {
	return a.Shutdown(context.Background())
}

// catalogSecretProvider adapts *catalog.Service to conn.SecretProvider.
type catalogSecretProvider struct {
	catalog *catalog.Service
}

var _ conn.SecretProvider = catalogSecretProvider{}

func mapSecretNotFound(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, vault.ErrNotFound) {
		return fmt.Errorf("%w: %w", conn.ErrSecretNotFound, err)
	}
	return err
}

func (p catalogSecretProvider) SessionPassword(ctx context.Context, profileID, expectedRevision string) (string, error) {
	if expectedRevision == "" {
		secret, err := p.catalog.SessionPassword(ctx, profileID)
		return secret, mapSecretNotFound(err)
	}
	secret, err := p.catalog.EndpointPassword(ctx, profile.Endpoint{
		Config: profile.Config{
			ID:               profileID,
			PasswordSaved:    true,
			PasswordRevision: expectedRevision,
		},
	})
	return secret, mapSecretNotFound(err)
}

func (p catalogSecretProvider) GatewayPassword(ctx context.Context, gatewayID, expectedRevision string) (string, error) {
	if expectedRevision == "" {
		secret, err := p.catalog.GatewayPassword(ctx, gatewayID)
		return secret, mapSecretNotFound(err)
	}
	secret, err := p.catalog.SOCKSGatewayPassword(ctx, gatewayID, profile.SOCKSGateway{
		Username:         "_",
		PasswordSaved:    true,
		PasswordRevision: expectedRevision,
	})
	return secret, mapSecretNotFound(err)
}

func (p catalogSecretProvider) WireGuardCredential(ctx context.Context, gatewayID, expectedRevision string) (wgconfig.Credential, error) {
	var (
		cred catalog.WireGuardCredential
		err  error
	)
	if expectedRevision == "" {
		cred, err = p.catalog.WireGuardCredential(ctx, gatewayID)
	} else {
		cred, err = p.catalog.WireGuardCredentialForHop(ctx, gatewayID, expectedRevision)
	}
	if err != nil {
		return wgconfig.Credential{}, mapSecretNotFound(err)
	}
	return wgconfig.Credential{
		Revision:     cred.Revision,
		PrivateKey:   cred.PrivateKey,
		PresharedKey: cred.PresharedKey,
	}, nil
}

func (p catalogSecretProvider) SSHKeyMeta(_ context.Context, keyID string) (conn.KeyMeta, error) {
	k, ok := p.catalog.KeyByID(keyID)
	if !ok {
		return conn.KeyMeta{}, errcode.New("messageSelectAPrivateKey")
	}
	return conn.KeyMeta{
		ID:          k.ID,
		SecretID:    k.SecretID,
		Fingerprint: k.Fingerprint,
	}, nil
}

func (p catalogSecretProvider) SSHPrivateKey(ctx context.Context, secretID string) ([]byte, error) {
	data, err := p.catalog.ReadSecret(ctx, secretID)
	return data, mapSecretNotFound(err)
}

func (p catalogSecretProvider) SSHKeyPassphrase(ctx context.Context, keyID string) (string, error) {
	secret, err := p.catalog.SSHKeyPassphrase(ctx, keyID)
	return secret, mapSecretNotFound(err)
}

// appHostKeyStore adapts App's opened *store.Store to sshclient.HostKeyStore
// and sshclient.HostKeyAlgorithmProvider.
type appHostKeyStore struct {
	app *App
}

var (
	_ sshclient.HostKeyAlgorithmProvider = (*store.Store)(nil)
	_ sshclient.HostKeyAlgorithmProvider = appHostKeyStore{}
)

func (h appHostKeyStore) CheckHostKey(ctx context.Context, address string, remote net.Addr, key ssh.PublicKey) error {
	db := h.app.Store()
	if db == nil {
		return conn.ErrHostKeyStoreRequired
	}
	return db.CheckHostKey(ctx, address, remote, key)
}

func (h appHostKeyStore) TrustHostKey(ctx context.Context, address string, remote net.Addr, key ssh.PublicKey) error {
	db := h.app.Store()
	if db == nil {
		return conn.ErrHostKeyStoreRequired
	}
	return db.TrustHostKey(ctx, address, remote, key)
}

func (h appHostKeyStore) HostKeyAlgorithms(ctx context.Context, host string, port int) ([]string, error) {
	db := h.app.Store()
	if db == nil {
		return nil, conn.ErrHostKeyStoreRequired
	}
	return db.HostKeyAlgorithms(ctx, host, port)
}

// connClientOpener adapts *conn.Service (with *catalog.Service route capture)
// to transfer.Options.OpenClient.
type connClientOpener struct {
	conn    *conn.Service
	catalog *catalog.Service
}

func (o connClientOpener) OpenClient(ctx context.Context, spec transfer.SessionSpec) (fileclient.Client, error) {
	scope := conn.ScopeTerminal
	if spec.GatewayScope == "mcp" || strings.HasPrefix(spec.GatewayScope, "mcp:") {
		scope = conn.ScopeMCP
	}
	var route []profile.GatewayHop
	if spec.Endpoint.GatewayRoute != nil {
		route = *spec.Endpoint.GatewayRoute
	} else if o.catalog != nil {
		captured, err := o.catalog.CaptureGatewayRoute(spec.Endpoint)
		if err != nil {
			return nil, err
		}
		route = captured
	}
	groupID := spec.ConnectionID
	if groupID == "" && (strings.EqualFold(spec.Endpoint.Protocol, "ftp") || strings.EqualFold(spec.Endpoint.Protocol, "ftps")) {
		groupID = spec.RestoreID
	}
	return o.conn.OpenFiles(ctx, scope, conn.EndpointSpec{
		ProfileID:    spec.ProfileID,
		GroupID:      groupID,
		Endpoint:     catalog.CloneEndpoint(spec.Endpoint),
		Route:        route,
		GatewayScope: spec.GatewayScope,
		Temporary:    spec.Temporary,
	})
}

func cloneWorkspaceSnapshot(ws *workspace.Snapshot) *workspace.Snapshot {
	if ws == nil {
		return nil
	}
	data, err := json.Marshal(ws)
	if err != nil {
		return nil
	}
	var cp workspace.Snapshot
	if err := json.Unmarshal(data, &cp); err != nil {
		return nil
	}
	return &cp
}
