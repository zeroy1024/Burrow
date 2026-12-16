package transfer

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
)

const (
	// DefaultMaxConcurrent is the default concurrent transfer worker limit when
	// Options.MaxConcurrent is not specified.
	DefaultMaxConcurrent = 3

	// DefaultMaxQueueSize caps MCP task admission when Options.MaxQueueSize is
	// not specified, matching desktop queue admission limits.
	DefaultMaxQueueSize = 1000

	defaultPersistTimeout    = 10 * time.Second
	defaultCheckpointTimeout = 5 * time.Second
)

var (
	// ErrTaskNotFound reports that a requested task ID is not in the queue.
	ErrTaskNotFound = errors.New("transfer task not found")
)

// Owner identifies which subsystem owns a transfer task in the unified queue.
type Owner string

const (
	OwnerDesktop Owner = "desktop"
	OwnerMCP     Owner = "mcp"
)

// ConflictAction is the user or policy decision for a destination conflict.
type ConflictAction int

const (
	ConflictCancel    ConflictAction = 0
	ConflictOverwrite ConflictAction = 1
	ConflictSkip      ConflictAction = 2
	ConflictRename    ConflictAction = 3
	// ConflictPause closes a prompt during teardown without cancelling its batch.
	ConflictPause ConflictAction = 4
)

// SessionSpec is the pure-value headless session snapshot stored as the type
// parameter S in internal transfer.Queue[SessionSpec]. It carries no UI
// pointers or transport handles.
type SessionSpec struct {
	ProfileID       string
	ViewID          string
	RestoreID       string
	GatewayScope    string
	Endpoint        profile.Endpoint
	LocalDir        string
	RemoteDir       string
	Temporary       bool
	ConnectionID    string
	ConnectionSteps []profile.Endpoint
}

// MCPMeta holds MCP-specific ownership metadata for OwnerMCP tasks.
type MCPMeta struct {
	KeyID              string
	OperationID        string
	ConnectionID       string
	PolicyConnectionID string
	Identity           string
	LocalRoot          string
	Conflict           string
	Outcome            string
	CleanupOnly        bool
	CreatedAt          time.Time
}

// EnqueueRequest describes a single desktop or MCP transfer to enqueue.
type EnqueueRequest struct {
	// Context optionally bounds waiting when WaitDurable is true (or for MCP
	// tasks when OnPersist is configured).
	Context context.Context

	Owner          Owner
	Session        SessionSpec
	SourceRemote   bool
	SourcePath     string
	TargetPath     string
	Entry          fileclient.Entry
	ConflictPolicy string
	BatchID        int
	MCP            *MCPMeta
	// WaitDurable waits for the durable OnPersist write to succeed before
	// returning and rolls back the unpersisted task on persistence failure.
	// OwnerMCP tasks automatically wait when OnPersist is configured.
	WaitDurable bool
}

// EnqueueEntry describes one file or directory entry inside an EnqueueBatchRequest.
type EnqueueEntry struct {
	SourcePath string
	Entry      fileclient.Entry
}

// EnqueueBatchRequest enqueues multiple entries sharing one SessionSpec snapshot
// and one conflict-policy Batch.
type EnqueueBatchRequest struct {
	Context        context.Context
	Owner          Owner
	Session        SessionSpec
	SourceRemote   bool
	TargetPath     string
	Entries        []EnqueueEntry
	ConflictPolicy string
	WaitDurable    bool
}

// CleanupRequest registers a persisted MCP cleanup-only task for temporary files
// left behind by a failed direct write operation.
type CleanupRequest struct {
	Context context.Context
	Session SessionSpec
	Job     *Job
	MCP     MCPMeta
	Cause   error
}

// ConflictRequest is passed to Options.ResolveConflict when a transfer hits an
// existing destination under an interactive ("ask") batch policy.
type ConflictRequest struct {
	TaskID       int
	BatchID      int
	Owner        Owner
	ViewID       string
	ProfileID    string
	SourceRemote bool
	TargetDir    string
	Entry        fileclient.Entry
}

// ConflictDecision is the response returned by Options.ResolveConflict.
type ConflictDecision struct {
	Action   ConflictAction
	ApplyAll bool
}

// ManifestUpdate carries a worker-owned transfer manifest publication for
// atomic storage updates (matching store.Manifest).
type ManifestUpdate struct {
	TaskID     int
	Root       []byte
	Temporary  []byte
	Total      int64
	Done       int64
	SourcePath string
	TargetPath string
	EntryName  string
}

// CheckpointUpdate carries an incremental per-node checkpoint patch for atomic
// storage updates (matching store.SaveTransferCheckpoint).
type CheckpointUpdate struct {
	TaskID int
	Source string
	Node   []byte
	Header []byte
}

// PersistPayload carries a validated, point-in-time transfer queue snapshot for
// durable persistence (for example app/persist.go -> store.SaveTransfersWithMCP).
type PersistPayload struct {
	Revision         uint64
	Snapshot         *SavedSnapshot
	PreserveManifest map[int]bool
	MCPTasks         []TaskSnapshot
	MCPFinalized     []TaskSnapshot // Terminal audit states committed with queue removal.
}

// RestoreOptions configures how Restore hydrates persisted transfer records.
type RestoreOptions struct {
	// ActiveViews lists currently open view IDs. When non-nil, restored tasks
	// whose saved ViewID is not in ActiveViews become detached (ViewID=""),
	// while retaining RestoreID for tab recovery.
	ActiveViews map[string]bool

	// KnownProfiles lists catalog profile IDs that still exist. When non-nil,
	// restored tasks referencing an unknown profile degrade to Temporary=true
	// with an empty ProfileID.
	KnownProfiles map[string]bool

	// SessionSpecs optionally supplies caller overrides (such as GatewayScope)
	// keyed by RestoreID or ProfileID.
	SessionSpecs map[string]SessionSpec

	// VerifyMCP optionally verifies each restored MCP task against durable MCP
	// audit storage and returns any persisted outcome ("intercepted" or
	// "partial_intercepted").
	VerifyMCP func(task TaskSnapshot) (outcome string, err error)
}

// TaskSnapshot is an immutable, pure-value DTO representing a single transfer
// task. It is safe for UI rendering, JSON serialization, and FFI boundaries.
type TaskSnapshot struct {
	ID              int
	BatchID         int
	BatchPolicy     int
	Owner           Owner
	ViewID          string
	RestoreID       string
	ProfileID       string
	Session         SessionSpec
	SourceRemote    bool
	SourcePath      string
	TargetPath      string
	Entry           fileclient.Entry
	State           State
	Transferred     int64
	Total           int64
	Speed           float64
	Started         time.Time
	Completed       time.Time
	ErrorText       errcode.Text
	Persisted       bool
	RemoveRequested bool
	CleanupPending  bool
	FailureNotice   bool
	Active          bool
	HasTemporary    bool

	MCPKeyID              string
	MCPOperationID        string
	MCPConnectionID       string
	MCPIdentity           string
	MCPPolicyConnectionID string
	MCPLocalRoot          string
	MCPConflict           string
	MCPOutcome            string
	MCPCleanupOnly        bool
	MCPCreatedAt          time.Time
	MCPFinalizedAt        time.Time // Nonzero when the queue writer owns this terminal state.
}

// Snapshot is an immutable, versioned view of the entire transfer queue state.
type Snapshot struct {
	Rev        uint64
	Tasks      []TaskSnapshot
	Summary    Summary
	Quitting   bool
	Background bool
	StoreErr   error
	WriteErr   error
}

// Options injects all external transport, persistence, conflict, and MCP
// dependencies into Service. Asynchronous/I/O callbacks and notification hooks
// (OpenClient, ResolveConflict, OnPersist, SaveManifest, SaveCheckpoint,
// OnDirty, OnTaskComplete, OnMCPProgress, OnMCPFinish, OnMCPStateChange,
// MCPAccepting, MCPPreflight, MCPWrapSource, MCPCheck, MCPFinish) are always
// invoked outside the internal mutex. Lightweight pure predicates/helpers
// (NeedsPassword, KeepCompletedForView, EnrichMCPContext, ClassifyMCPOutcome)
// may run under the mutex and must not re-enter Service.
type Options struct {
	// CheckAdmission gates user-requested queue additions and resumes.
	CheckAdmission func() error

	// MaxConcurrent limits simultaneous active transfer and cleanup workers.
	// Respects RuntimeProfile concurrency budgets; defaults to DefaultMaxConcurrent.
	MaxConcurrent int

	// MaxQueueSize bounds MCP task admission; defaults to DefaultMaxQueueSize.
	MaxQueueSize int

	// ConflictTimeout optionally bounds interactive ResolveConflict waits.
	// Zero waits until resolved or cancelled via ctx/Pause/Remove/PrepareQuit.
	ConflictTimeout time.Duration

	// PersistTimeout bounds OnPersist calls; defaults to 10s.
	PersistTimeout time.Duration

	// CheckpointTimeout bounds SaveManifest/SaveCheckpoint/OnMCPProgress calls;
	// defaults to 5s.
	CheckpointTimeout time.Duration

	// OpenClient opens an isolated remote fileclient.Client for one transfer
	// attempt. Required for remote transfers and remote cleanups.
	OpenClient func(ctx context.Context, spec SessionSpec) (fileclient.Client, error)

	// ResolveConflict prompts for a conflict decision under Ch3 bidirectional
	// ctx cancellation. Returning ConflictCancel or canceling ctx cancels the
	// transfer with transfer.ErrConflictCanceled.
	ResolveConflict func(ctx context.Context, req ConflictRequest) (ConflictDecision, error)

	// NeedsPassword reports whether opening a client for spec may prompt
	// interactively for an uncached FTP password so queued tasks for the same
	// session coalesce behind the first pending authentication.
	NeedsPassword func(spec SessionSpec) bool

	// OnPersist commits a durable queue snapshot. When non-nil, the scheduler
	// waits for newly queued/mutated tasks to become persisted before launching
	// workers so crash recovery never orphans staging files.
	OnPersist func(ctx context.Context, payload PersistPayload) error

	// SaveManifest persists worker-owned manifest updates during execution.
	SaveManifest func(ctx context.Context, update ManifestUpdate) error

	// SaveCheckpoint persists incremental per-node checkpoints during execution.
	SaveCheckpoint func(ctx context.Context, update CheckpointUpdate) error

	// KeepCompletedForView reports whether completed desktop tasks for viewID
	// should be retained in persisted queue snapshots (for restorable tabs).
	// When nil, all completed desktop tasks are retained.
	KeepCompletedForView func(viewID string) bool

	// OnDirty notifies observers (such as UI invalidation) after any state
	// change. Always invoked outside the internal mutex.
	OnDirty func()

	// OnTaskComplete is invoked after a transfer commits and transitions to Done.
	OnTaskComplete func(task TaskSnapshot)

	// OnMCPProgress reports durable checkpoint progress for MCP tasks.
	OnMCPProgress func(ctx context.Context, taskID int, transferred, total int64) error

	// OnMCPFinish is invoked when an MCP transfer attempt finishes.
	OnMCPFinish func(task TaskSnapshot, err error)

	// OnMCPStateChange is invoked on every MCP task lifecycle transition
	// (enqueue, start, pause, resume, cancel, finish).
	OnMCPStateChange func(task TaskSnapshot, err error)

	// MCPAccepting reports whether the MCP service is accepting new/resumed work.
	MCPAccepting func() bool

	// MCPPreflight validates MCP authorization before opening a remote client.
	MCPPreflight func(ctx context.Context, task TaskSnapshot) error

	// MCPWrapSource wraps the source fileclient.Client for MCP policy/audit hooks.
	MCPWrapSource func(task TaskSnapshot, client fileclient.Client) fileclient.Client

	// MCPCheck enforces per-node MCP policy before staging/committing.
	MCPCheck func(ctx context.Context, task TaskSnapshot, source, target fileclient.Client, node *Node, destination string) error

	// MCPFinish records per-node MCP audit completion.
	MCPFinish func(ctx context.Context, task TaskSnapshot, node *Node, err error) error

	// EnrichMCPContext attaches MCP operation context values to a worker context.
	EnrichMCPContext func(ctx context.Context, task TaskSnapshot) context.Context

	// ClassifyMCPOutcome inspects a finished MCP transfer error and returns an
	// override outcome string (such as "intercepted" or "partial_intercepted").
	ClassifyMCPOutcome func(task TaskSnapshot, doneBytes int64, err error) string
}

// MCPHooks groups the MCP policy, audit, progress, and lifecycle callbacks that
// may be attached dynamically via Service.SetMCPHooks after construction.
type MCPHooks struct {
	OnMCPProgress      func(ctx context.Context, taskID int, transferred, total int64) error
	OnMCPFinish        func(task TaskSnapshot, err error)
	OnMCPStateChange   func(task TaskSnapshot, err error)
	MCPAccepting       func() bool
	MCPPreflight       func(ctx context.Context, task TaskSnapshot) error
	MCPWrapSource      func(task TaskSnapshot, client fileclient.Client) fileclient.Client
	MCPCheck           func(ctx context.Context, task TaskSnapshot, source, target fileclient.Client, node *Node, destination string) error
	MCPFinish          func(ctx context.Context, task TaskSnapshot, node *Node, err error) error
	EnrichMCPContext   func(ctx context.Context, task TaskSnapshot) context.Context
	ClassifyMCPOutcome func(task TaskSnapshot, doneBytes int64, err error) string
}

func cloneSessionSpec(spec SessionSpec) SessionSpec {
	spec.Endpoint = cloneEndpoint(spec.Endpoint)
	if len(spec.ConnectionSteps) > 0 {
		steps := make([]profile.Endpoint, len(spec.ConnectionSteps))
		for i, step := range spec.ConnectionSteps {
			steps[i] = cloneEndpoint(step)
		}
		spec.ConnectionSteps = steps
	} else {
		spec.ConnectionSteps = nil
	}
	return spec
}

func cloneEndpoint(ep profile.Endpoint) profile.Endpoint {
	if ep.SSH != nil {
		cp := *ep.SSH
		cp.Env = slices.Clone(ep.SSH.Env)
		cp.Forwards = slices.Clone(ep.SSH.Forwards)
		ep.SSH = &cp
	}
	if ep.Files != nil {
		cp := *ep.Files
		ep.Files = &cp
	}
	if ep.GatewayRoute != nil {
		route := make([]profile.GatewayHop, len(*ep.GatewayRoute))
		for i, hop := range *ep.GatewayRoute {
			route[i] = cloneGatewayHop(hop)
		}
		ep.GatewayRoute = &route
	}
	return ep
}

func cloneGatewayHop(hop profile.GatewayHop) profile.GatewayHop {
	if hop.SSH != nil {
		cp := cloneEndpoint(*hop.SSH)
		hop.SSH = &cp
	}
	if hop.SOCKS != nil {
		cp := *hop.SOCKS
		hop.SOCKS = &cp
	}
	if hop.Mesh != nil {
		hop.Mesh = hop.Mesh.Clone()
	}
	if hop.WG != nil {
		cp := *hop.WG
		cp.Addresses = slices.Clone(hop.WG.Addresses)
		cp.AllowedIPs = slices.Clone(hop.WG.AllowedIPs)
		cp.DNS = slices.Clone(hop.WG.DNS)
		hop.WG = &cp
	}
	return hop
}

func cloneErrorText(t errcode.Text) errcode.Text {
	if len(t.Args) > 0 {
		t.Args = maps.Clone(t.Args)
	} else {
		t.Args = nil
	}
	if len(t.Parts) > 0 {
		parts := make([]errcode.Text, len(t.Parts))
		for i, part := range t.Parts {
			parts[i] = cloneErrorText(part)
		}
		t.Parts = parts
	} else {
		t.Parts = nil
	}
	return t
}

func effectiveProfileID(spec *SessionSpec) string {
	if spec == nil {
		return ""
	}
	if spec.ProfileID != "" {
		return spec.ProfileID
	}
	return spec.Endpoint.ID
}

func matchesProfile(spec *SessionSpec, profileID string) bool {
	if spec == nil || profileID == "" {
		return false
	}
	return spec.ProfileID == profileID || spec.Endpoint.ID == profileID
}

func ownerOf(task *Task[SessionSpec]) Owner {
	if task != nil && task.MCP != nil {
		return OwnerMCP
	}
	return OwnerDesktop
}
