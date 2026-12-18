// Package app exposes Burrow's headless client operations. A host supplies
// platform capabilities and a runtime profile, boots one App, and subscribes
// to changes with SubscribeDirty. Read snapshots from those notifications
// and run commands that can block off the UI thread.
//
// App owns persistence, secrets, connection lifetimes and transfers. Hosts own
// presentation, navigation and UI dispatch. Service and storage accessors are
// for backend adapters and tests.
package app

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/service/conn"
	"github.com/zeroy1024/Burrow/internal/service/monitor"
	"github.com/zeroy1024/Burrow/internal/service/transfer"
)

// DatabaseFilename is the SQLite filename created inside Capabilities.DataDir.
const DatabaseFilename = "burrow.db"

var (
	// ErrNotBooted reports an operation requiring an opened database before Boot.
	ErrNotBooted = errors.New("application is not booted")
	// ErrAlreadyBooted reports calling Boot more than once on the same App.
	ErrAlreadyBooted = errors.New("application is already booted")
	// ErrAppQuitting reports operations rejected once shutdown has started.
	ErrAppQuitting = errors.New("application is quitting")
	// ErrSiteDeletionInProgress reports overlapping site deletion or vault rekey work.
	ErrSiteDeletionInProgress = errors.New("site deletion or protection change is already in progress")
	// ErrPersistWriterClosed reports submitting work to a stopped PersistWriter.
	ErrPersistWriterClosed = errors.New("persistence writer is closed")
)

// Phase represents the global application lifecycle state stored atomically.
type Phase int32

const (
	PhaseBooting Phase = iota
	PhaseLocked
	PhaseReady
	PhaseMigrating
	PhaseQuitting
)

// String returns a human-readable identifier for p.
func (p Phase) String() string {
	switch p {
	case PhaseBooting:
		return "booting"
	case PhaseLocked:
		return "locked"
	case PhaseReady:
		return "ready"
	case PhaseMigrating:
		return "migrating"
	case PhaseQuitting:
		return "quitting"
	default:
		return "unknown"
	}
}

// Topic is a bitmask identifying coarse observable domains whose snapshots
// changed (Ch1 coalesced dirty bus).
type Topic uint32

const (
	TopicCatalog Topic = 1 << iota
	TopicConn
	TopicTransfer
	TopicMonitor
	TopicMCP
	TopicLifecycle
)

// Has reports whether every topic bit in target is present in t.
func (t Topic) Has(target Topic) bool {
	return target != 0 && t&target == target
}

// String formats the active topic bit(s) for diagnostics.
func (t Topic) String() string {
	if t == 0 {
		return "none"
	}
	names := make([]string, 0, 6)
	for _, entry := range []struct {
		bit  Topic
		name string
	}{
		{TopicCatalog, "catalog"},
		{TopicConn, "conn"},
		{TopicTransfer, "transfer"},
		{TopicMonitor, "monitor"},
		{TopicMCP, "mcp"},
		{TopicLifecycle, "lifecycle"},
	} {
		if t&entry.bit != 0 {
			names = append(names, entry.name)
		}
	}
	if len(names) == 0 {
		return "unknown"
	}
	return strings.Join(names, "|")
}

// MemoryPressure classifies OS low-memory notifications forwarded to TrimMemory.
type MemoryPressure int32

const (
	MemoryPressureModerate MemoryPressure = iota
	MemoryPressureCritical
)

// String returns a human-readable identifier for m.
func (m MemoryPressure) String() string {
	switch m {
	case MemoryPressureModerate:
		return "moderate"
	case MemoryPressureCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// ConflictResolver handles interactive file conflicts until the worker cancels the request.
type ConflictResolver interface {
	ResolveConflict(ctx context.Context, req ConflictRequest) (ConflictDecision, error)
}

// ConflictResolverFunc adapts a function to ConflictResolver.
type ConflictResolverFunc func(ctx context.Context, req ConflictRequest) (ConflictDecision, error)

// ResolveConflict invokes f(ctx, req).
func (f ConflictResolverFunc) ResolveConflict(ctx context.Context, req ConflictRequest) (ConflictDecision, error) {
	return f(ctx, req)
}

// NoticeTone classifies non-fatal startup notices without UI dependencies.
type NoticeTone string

const (
	NoticeInfo    NoticeTone = "info"
	NoticeSuccess NoticeTone = "success"
	NoticeWarning NoticeTone = "warning"
	NoticeDanger  NoticeTone = "danger"
)

// StartupNotice reports a non-fatal migration recovery, staging cleanup, or
// backup notice observed during Boot.
type StartupNotice struct {
	ID         string
	Tone       NoticeTone
	BackupPath string
	Err        error
}

// LifecycleHooks binds an optional service to the application lifetime.
// Callbacks may read app state but must not call back into lifecycle operations.
type LifecycleHooks struct {
	Attach      func()
	Ready       func()
	Suspend     func(context.Context) error
	PrepareQuit func(context.Context) error
	QuitAborted func() error
	Close       func() error
}

// Capabilities injects host-platform paths, legacy credential stores,
// interactive prompters, and optional subsystem hooks into App. All fields
// except DataDir (required by Boot) are optional and nil-safe for headless and
// mobile targets.
type Capabilities struct {
	PluginFetch           func(context.Context, string, bool) (io.ReadCloser, error)
	DataDir               string
	LocalFSRoot           string
	EnableMCP             bool
	LegacyKeyStore        LegacyKeyStore
	LegacyCredentialStore LegacyCredentialStore
	Prompter              conn.Prompter
	ConflictResolver      ConflictResolver
	OnTransferComplete    func(TransferTask)
	KeepCompletedForView  func(string) bool
	WorkspaceSnapshot     func() workspace.Snapshot

	// Optional configuration and service overrides (all zero/nil-safe).
	ValidateMigrationMCP func(context.Context, *store.Store) error
	AppVersion           string
	SupportedLocales     []string
	SyncGlobalTermTheme  bool
	ConnOptions          *conn.Options
	MonitorOptions       *monitor.Options
	TransferOptions      *transfer.Options
}

// RuntimeProfile defines platform-appropriate concurrency and memory budgets.
type RuntimeProfile struct {
	Name                          string
	MaxTransferConcurrency        int
	MaxMonitorHistoryPoints       int
	LowMemoryMonitorHistoryPoints int
	MaxAgentSessions              int
	MaxAgentOpsPerSession         int
	MaxAgentOutputBytes           int
	MaxScrollbackBytes            int
	MaxKittyCacheBytes            int
}

// DesktopProfile returns the default resource budgets for desktop hosts.
func DesktopProfile() RuntimeProfile {
	return RuntimeProfile{
		Name:                          "desktop",
		MaxTransferConcurrency:        3,
		MaxMonitorHistoryPoints:       120,
		LowMemoryMonitorHistoryPoints: 20,
		MaxAgentSessions:              200,
		MaxAgentOpsPerSession:         2000,
		MaxAgentOutputBytes:           64 * 1024 * 1024,
		MaxScrollbackBytes:            32 * 1024 * 1024,
		MaxKittyCacheBytes:            64 * 1024 * 1024,
	}
}

// TabletProfile returns resource budgets tuned for tablet devices.
func TabletProfile() RuntimeProfile {
	return RuntimeProfile{
		Name:                          "tablet",
		MaxTransferConcurrency:        2,
		MaxMonitorHistoryPoints:       60,
		LowMemoryMonitorHistoryPoints: 15,
		MaxAgentSessions:              50,
		MaxAgentOpsPerSession:         500,
		MaxAgentOutputBytes:           16 * 1024 * 1024,
		MaxScrollbackBytes:            8 * 1024 * 1024,
		MaxKittyCacheBytes:            16 * 1024 * 1024,
	}
}

// PhoneProfile returns resource budgets tuned for phone devices.
func PhoneProfile() RuntimeProfile {
	return RuntimeProfile{
		Name:                          "phone",
		MaxTransferConcurrency:        1,
		MaxMonitorHistoryPoints:       30,
		LowMemoryMonitorHistoryPoints: 10,
		MaxAgentSessions:              20,
		MaxAgentOpsPerSession:         200,
		MaxAgentOutputBytes:           4 * 1024 * 1024,
		MaxScrollbackBytes:            4 * 1024 * 1024,
		MaxKittyCacheBytes:            4 * 1024 * 1024,
	}
}

func normalizeRuntimeProfile(p RuntimeProfile) RuntimeProfile {
	def := DesktopProfile()
	if p.Name == "" {
		p.Name = def.Name
	}
	if p.MaxTransferConcurrency <= 0 {
		p.MaxTransferConcurrency = def.MaxTransferConcurrency
	}
	if p.MaxMonitorHistoryPoints <= 0 {
		p.MaxMonitorHistoryPoints = def.MaxMonitorHistoryPoints
	}
	if p.LowMemoryMonitorHistoryPoints <= 0 {
		p.LowMemoryMonitorHistoryPoints = min(def.LowMemoryMonitorHistoryPoints, max(1, p.MaxMonitorHistoryPoints/2))
	} else if p.LowMemoryMonitorHistoryPoints > p.MaxMonitorHistoryPoints {
		p.LowMemoryMonitorHistoryPoints = p.MaxMonitorHistoryPoints
	}
	if p.MaxAgentSessions <= 0 {
		p.MaxAgentSessions = def.MaxAgentSessions
	}
	if p.MaxAgentOpsPerSession <= 0 {
		p.MaxAgentOpsPerSession = def.MaxAgentOpsPerSession
	}
	if p.MaxAgentOutputBytes <= 0 {
		p.MaxAgentOutputBytes = def.MaxAgentOutputBytes
	}
	if p.MaxScrollbackBytes <= 0 {
		p.MaxScrollbackBytes = def.MaxScrollbackBytes
	}
	if p.MaxKittyCacheBytes <= 0 {
		p.MaxKittyCacheBytes = def.MaxKittyCacheBytes
	}
	return p
}
