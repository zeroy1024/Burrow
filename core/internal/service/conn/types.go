// Package conn provides Burrow's headless L2 connection service: scoped SSH,
// SFTP, and FTP transport pools, ref-counted proxy and tunnel gateway
// chains, port forwarding, and connection diagnostics.
//
// Service is the single synchronized owner of every session.Group, gateway
// pool entry, forward listener, and in-memory FTP secret cache. It has zero UI
// dependencies and stops at the PTY byte stream (ShellStream) and
// fileclient.Client.
package conn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/overlaynode"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/wgconfig"
)

// Scope isolates live SSH, SFTP, and FTP transport pools while sharing the
// underlying ref-counted gateway dialer pool and secret/prompt contracts.
type Scope string

const (
	ScopeTerminal Scope = "terminal"
	ScopeAgent    Scope = "agent"
)

func normalizeScope(scope Scope) Scope {
	if scope == "" {
		return ScopeTerminal
	}
	return scope
}

// ShellStream is the raw PTY byte stream boundary where service/conn stops.
// *sshclient.Conn implements ShellStream directly.
type ShellStream interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	Size() (cols, rows int)
	Wait() error
}

// Compile-time assertion that *sshclient.Conn satisfies ShellStream.
var _ ShellStream = (*sshclient.Conn)(nil)

// DialFunc dials a network connection, optionally chained through gateways.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (f DialFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

func (f DialFunc) Dial(network, address string) (net.Conn, error) {
	return f(context.Background(), network, address)
}

// OverlayTunnel is a userspace network shared by gateway routes. Done closes
// once the underlying network has stopped and its identity can be reused.
type OverlayTunnel interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	Probe(ctx context.Context) error
	Done() <-chan struct{}
	Close()
}

type WGTunnel = OverlayTunnel

var _ OverlayTunnel = (*overlaynode.Tunnel)(nil)

type TunnelState string

const (
	TunnelOffline    TunnelState = "offline"
	TunnelConnecting TunnelState = "connecting"
	TunnelNeedsAuth  TunnelState = "needs_auth"
	TunnelOnline     TunnelState = "online"
	TunnelError      TunnelState = "error"
)

// TunnelStatus is transient. Online means the local tunnel can dial, not
// that a particular destination has passed a connection test.
type TunnelStatus struct {
	State      TunnelState  `json:"state"`
	AuthURL    string       `json:"authUrl,omitempty"`
	NodeID     string       `json:"nodeId,omitempty"`
	VirtualIPs []string     `json:"virtualIps,omitempty"`
	Detail     errcode.Text `json:"detail,omitzero"`
}

// KeyMeta describes the non-secret identity of a managed SSH private key.
type KeyMeta struct {
	ID          string
	SecretID    string
	Fingerprint string
}

// SecretProvider resolves credentials and managed key metadata by ID.
// Implementations must be safe for concurrent use from worker goroutines.
// When an optional secret is absent or stale, return ErrSecretNotFound (or an
// error wrapping it) so interactive authentication may fall back to Prompter.
type SecretProvider interface {
	SessionPassword(ctx context.Context, profileID, expectedRevision string) (string, error)
	GatewayPassword(ctx context.Context, gatewayID, expectedRevision string) (string, error)
	WireGuardCredential(ctx context.Context, gatewayID, expectedRevision string) (wgconfig.Credential, error)
	SSHKeyMeta(ctx context.Context, keyID string) (KeyMeta, error)
	SSHPrivateKey(ctx context.Context, secretID string) ([]byte, error)
	SSHKeyPassphrase(ctx context.Context, keyID string) (string, error)
}

// EndpointSpec is a pure-value connection target passed across L2/L3/FFI
// boundaries. Callers may set GroupID to bind multiple shells, forwards, or
// SFTP tabs to one shared transport group within a Scope; leaving GroupID empty
// auto-pools by (Scope, ProfileID, dial plan).
type EndpointSpec struct {
	ProfileID      string
	GroupID        string
	Endpoint       profile.Endpoint
	Route          []profile.GatewayHop
	GatewayScope   string
	TempPassword   *string
	TempPassphrase *string
	Temporary      bool
}

func cloneSpec(spec EndpointSpec) EndpointSpec {
	spec.Endpoint = profile.CloneEndpoint(spec.Endpoint)
	if spec.ProfileID == "" {
		spec.ProfileID = spec.Endpoint.ID
	} else if spec.Endpoint.ID == "" {
		spec.Endpoint.ID = spec.ProfileID
	}
	if spec.Route != nil {
		spec.Route = profile.CloneGatewayHops(spec.Route)
	} else if spec.Endpoint.GatewayRoute != nil {
		spec.Route = profile.CloneGatewayHops(*spec.Endpoint.GatewayRoute)
	}
	if spec.TempPassword != nil {
		v := *spec.TempPassword
		spec.TempPassword = &v
	}
	if spec.TempPassphrase != nil {
		v := *spec.TempPassphrase
		spec.TempPassphrase = &v
	}
	return spec
}

// PTYOptions configures an interactive PTY shell opened via OpenShell.
type PTYOptions struct {
	Columns     int
	Rows        int
	Env         []string
	InitCommand string
	// OnError receives asynchronous channel write/setup errors after OpenShell
	// attaches the stream. It is always called outside Service locks.
	OnError func(error)
}

// RefFilter selects active connection references across pools. Empty fields act
// as wildcards; non-empty fields are combined with logical AND.
type RefFilter struct {
	Scope     Scope
	ProfileID string
	GatewayID string
	KeyID     string
}

// GroupState represents the coarse lifecycle state of a live connection group.
type GroupState string

const (
	StateIdle         GroupState = "idle"
	StateConnecting   GroupState = "connecting"
	StateConnected    GroupState = "connected"
	StateFailed       GroupState = "failed"
	StateDisconnected GroupState = "disconnected"
)

// ForwardStatus represents the lifecycle state of a managed port forward.
type ForwardStatus string

const (
	ForwardStopped   ForwardStatus = "stopped"
	ForwardListening ForwardStatus = "listening"
	ForwardFailed    ForwardStatus = "failed"
)

// ForwardSnapshot is an immutable pure-value view of one port-forwarding rule.
type ForwardSnapshot struct {
	ID          string
	GroupID     string
	Scope       Scope
	Rule        profile.ForwardRule
	Saved       bool
	Status      ForwardStatus
	ListenAddr  string
	TargetAddr  string
	Tested      bool
	Testing     bool
	StartError  errcode.Text
	TargetError errcode.Text
	// Payload bytes received from and sent to the remote side in the most recent listener run.
	BytesIn  int64
	BytesOut int64
}

// GroupSnapshot is an immutable pure-value view of one connection group.
type GroupSnapshot struct {
	ID                 string
	Scope              Scope
	ProfileID          string
	State              GroupState
	Generation         int
	Connecting         bool
	Connected          bool
	ActiveShells       int
	ActiveFiles        int
	ActiveExecs        int
	QueueLength        int
	ServerVersion      string
	LatencyMS          int
	LatencyKnown       bool
	LatencyUnsupported bool
	LatencyUpdatedAt   time.Time
	Facts              *hostinfo.Facts
	FactsPending       bool
	FactsError         errcode.Text
	Forwards           []ForwardSnapshot
	LastError          errcode.Text
}

// GatewayPoolEntrySnapshot is an immutable view of a shared gateway transport.
type GatewayPoolEntrySnapshot struct {
	Key       string
	Kind      string
	GatewayID string
	Identity  string
	Refs      int
	Ready     bool
	Closing   bool
	Status    *TunnelStatus `json:"status,omitempty"`
}

// Snapshot is an immutable point-in-time view of Service state suitable for
// Ch1 dirty-topic notifications and FFI boundaries.
type Snapshot struct {
	Rev               uint64
	Backgrounded      bool
	Groups            []GroupSnapshot
	GatewayEntries    []GatewayPoolEntrySnapshot
	ActiveGatewayUses map[string]int
	ActiveKeyUses     map[string]int
}

// Options configures a Service instance.
type Options struct {
	MeshIdentity func(context.Context, string, string, string) (overlaynode.Identity, error)
	// CheckAdmission gates new connection work using the application phase.
	CheckAdmission func() error
	// ExtensionEnabled reports whether an optional extension (wireguard,
	// easytier, zerotier, tailscale) is enabled. When nil, all extensions
	// are allowed.
	ExtensionEnabled func(id string) bool
	// DefaultGatewayID optionally returns the active global default gateway ID
	// so blocked default-exit routes return a distinct error without falling
	// back to direct.
	DefaultGatewayID func() string

	ParentContext context.Context
	Secrets       SecretProvider
	HostKeys      sshclient.HostKeyStore
	Prompter      Prompter

	// OnDirty is called outside Service locks whenever observable state changes.
	OnDirty func()
	// OnPromptState observes prompt wait transitions (e.g. MCP waiting_user
	// timeline). It is always called outside Service locks.
	OnPromptState func(ctx context.Context, waiting bool, detail errcode.Text)
	// OnHostFacts is invoked outside Service locks when host facts are
	// successfully collected for a connection group.
	OnHostFacts func(key string, facts hostinfo.Facts)

	// Optional timeouts and intervals. Zero values select defaults.
	SetupTimeout    time.Duration
	LatencyInterval time.Duration
	LatencyMaxAge   time.Duration

	// Optional transport hooks primarily for deterministic unit tests and
	// registering additional TransportDriver implementations.
	Transports      []TransportDriver
	DialSSH         func(ctx context.Context, cfg sshclient.Config) (*sshclient.Connection, error)
	OpenWG          func(ctx context.Context, cfg wgconfig.Config, cred wgconfig.Credential) (OverlayTunnel, error)
	OpenMesh        func(ctx context.Context, kind string, cfg profile.MeshConfig, id overlaynode.Identity, report func(overlaynode.Status)) (OverlayTunnel, overlaynode.Status, error)
	DialFTP         func(ctx context.Context, cfg fileclient.FTPConfig) (fileclient.Client, error)
	OpenSFTP        func(ctx context.Context, conn *sshclient.Connection, opts fileclient.SFTPOptions) (fileclient.Client, error)
	BaseDialContext DialFunc
}

const (
	defaultSetupTimeout    = 2 * time.Minute
	defaultLatencyInterval = 5 * time.Second
	defaultLatencyMaxAge   = 2 * defaultLatencyInterval
	defaultSFTPSetupBudget = 20 * time.Second
	defaultForwardTestWait = 5 * time.Second
	defaultTCPDialTimeout  = 20 * time.Second
)

// ShellHandle owns one interactive PTY shell leased from a Service connection
// group. Call Close when the terminal pane detaches or exits.
type ShellHandle struct {
	service       *Service
	scope         Scope
	groupID       string
	group         *connGroup
	shell         *sshsession.Shell
	stream        ShellStream
	services      *sshsession.ShellServices
	runner        hostinfo.Runner
	serverVersion string
	ctx           context.Context
	closeOnce     func()
}

func (h *ShellHandle) GroupID() string                     { return h.groupID }
func (h *ShellHandle) Scope() Scope                        { return h.scope }
func (h *ShellHandle) Stream() ShellStream                 { return h.stream }
func (h *ShellHandle) Services() *sshsession.ShellServices { return h.services }
func (h *ShellHandle) Runner() hostinfo.Runner             { return h.runner }
func (h *ShellHandle) ServerVersion() string               { return h.serverVersion }
func (h *ShellHandle) Context() context.Context            { return h.ctx }

// Close closes this shell channel and releases its ShellServices lease through
// Service's serialized owner boundary without closing sibling shells.
func (h *ShellHandle) Close() error {
	if h == nil || h.closeOnce == nil {
		return nil
	}
	h.closeOnce()
	return nil
}

// ConnectionTestResult reports the outcome of TestConnection.
type ConnectionTestResult struct {
	DesktopPin   string // Explicitly accepted for the current site draft.
	Summary      errcode.Text
	Detail       errcode.Text
	Fingerprint  string
	Elapsed      time.Duration
	Err          error
	NewHost      bool
	HostFacts    *hostinfo.Facts
	HostFactsKey string
	HostFactsErr error
}

// GatewayTestProgress reports live hop progress during TestGatewayChain.
type GatewayTestProgress struct {
	TotalHops  int
	ProvenHops int
	CurrentHop int
}

// GatewayTestResult reports the outcome of TestGatewayChain.
type GatewayTestResult struct {
	Summary     errcode.Text
	Detail      errcode.Text
	Fingerprint string
	Elapsed     time.Duration
	Err         error
	NewHost     bool
	ProvenHops  int
	TotalHops   int
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HostFactsKey computes the stable cache key for host facts from a spec's
// resolved route and target identity, excluding credential revisions.
func HostFactsKey(spec EndpointSpec) (string, error) {
	spec = cloneSpec(spec)
	if err := profile.ValidateRoute(spec.Route); err != nil {
		return "", err
	}
	return hostFactsKeyParts(spec.Route, spec.Endpoint), nil
}

func hostFactsKeyParts(route []profile.GatewayHop, target profile.Endpoint) string {
	return profile.HostFactsKey(route, target)
}

func cloneFacts(f *hostinfo.Facts) *hostinfo.Facts {
	if f == nil {
		return nil
	}
	cp := *f
	return &cp
}

func isSecretNotFound(err error) bool {
	return errors.Is(err, ErrSecretNotFound) || errcode.IsCode(err, "messageTheCredentialDoesNotExist")
}
