// Package mcp provides Burrow's headless L4 MCP protocol entrypoint, control
// surface, Ch3 command approval queue, and bounded live AI activity stream.
//
// It composes *app.App, service/catalog, service/conn (strictly under
// conn.ScopeMCP), service/transfer, and store.Store without
// any UI framework or localization runtime dependencies.
package mcp

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

var (
	// ErrAppUnavailable reports that the application is locked, migrating,
	// booting, or quitting and cannot serve MCP requests.
	ErrAppUnavailable = errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

	// ErrControllerClosed reports operations invoked after Controller.Close.
	ErrControllerClosed = errors.New("MCP controller is closed")

	// ErrMCPTransfersDraining reports that Controller.Close rejected new MCP
	// work and signaled active MCP transfers to pause, but one or more workers
	// were still draining when the close wait expired. Application-owned
	// transfer persistence continues recording their audit state as they finish.
	ErrMCPTransfersDraining = errors.New("MCP transfers are still draining")

	mcpCloseQuiesceTimeout = 5 * time.Second
)

// Options configures a headless MCP Controller.
type Options struct {
	// RequireCommandApproval configures the built-in ApprovalQueue to fail
	// closed (FallbackDeny) when no interactive approver UI is attached.
	// When false and ApprovalFallback is nil, commands proceed while headless
	// and automatically enter interactive approval once
	// Approvals().SetInteractiveApproverAttached(true) is called.
	RequireCommandApproval bool

	// QueuePolicyApprovals lets a desktop host wake its window for an explicit
	// approval policy without opting into approval for every SSH command.
	QueuePolicyApprovals bool

	// ApprovalFallback explicitly overrides the fallback policy used when no
	// interactive approver UI is attached.
	ApprovalFallback *FallbackPolicy

	// ApprovalTimeout optionally bounds how long a pending approval
	// waits before timing out with context.DeadlineExceeded. Zero waits until
	// explicitly approved/denied, caller ctx expires, or CancelAll is called.
	ApprovalTimeout time.Duration

	// InteractiveApproverAttached marks an interactive approver UI as attached
	// immediately on construction.
	InteractiveApproverAttached bool

	// CommandApprover optionally overrides the built-in ApprovalQueue as
	// Service.CommandApprover.
	CommandApprover func(ctx context.Context, req CommandApprovalRequest) error

	// ActivityMinOutputInterval overrides the default 33ms output burst
	// coalescing interval. Zero selects DefaultActivityOutputInterval; a
	// negative value disables burst throttling.
	ActivityMinOutputInterval time.Duration

	// OnStorageFault optionally observes asynchronous MCP audit or transfer
	// state persistence errors. Always invoked outside internal locks.
	OnStorageFault func(error)

	// OnStartFault observes an automatic start failure.
	OnStartFault func(error)
}

// Controller is the headless L4 coordinator for Burrow's MCP subsystem.
// It owns the Service, headless Backend, Ch3 ApprovalQueue,
// and bounded ActivityStore, wiring lifecycle shutdown, memory trimming,
// transfer queue hooks, and ScopeMCP prompt observation onto *app.App.
type Controller struct {
	app            *app.App
	service        *Service
	backend        *AppBackend
	approvals      *ApprovalQueue
	activity       *ActivityStore
	onStorageFault func(error)
	onStartFault   func(error)
	lifecycle      *app.LifecycleHooks
	controlMu      sync.Mutex
	quitWasRunning bool
	unregisterTrim func()

	mu          sync.RWMutex
	rev         uint64
	connections []Connection

	closing     atomic.Bool
	closed      atomic.Bool
	dataRev     atomic.Uint64
	asyncMu     sync.Mutex
	asyncClosed bool
	asyncWG     sync.WaitGroup
	pruneOnce   sync.Once
	pruneStop   chan struct{}
	closeOnce   sync.Once
	closeErr    error
}

// New constructs a headless MCP Controller bound to an already-booted *app.App.
// It attaches lifecycle, transfer, and prompt handlers to the headless core.
func New(a *app.App, opts Options) (*Controller, error) {
	if a == nil {
		return nil, errors.New("app is required")
	}
	db := a.Store()
	if db == nil {
		return nil, app.ErrNotBooted
	}

	c := &Controller{
		app:            a,
		onStorageFault: opts.OnStorageFault,
		onStartFault:   opts.OnStartFault,
		pruneStop:      make(chan struct{}),
	}

	fallback := FallbackAllow
	if opts.RequireCommandApproval {
		fallback = FallbackDeny
	}
	if opts.ApprovalFallback != nil {
		fallback = *opts.ApprovalFallback
	}
	c.approvals = NewApprovalQueue(ApprovalOptions{
		Timeout:              opts.ApprovalTimeout,
		Fallback:             fallback,
		InteractiveAttached:  opts.InteractiveApproverAttached,
		QueuePolicyApprovals: opts.QueuePolicyApprovals,
		OnDirty:              c.markDirty,
	})

	limits := ActivityLimitsFromProfile(a.Profile())
	if opts.ActivityMinOutputInterval < 0 {
		limits.MinOutputInterval = 0
	} else if opts.ActivityMinOutputInterval > 0 {
		limits.MinOutputInterval = opts.ActivityMinOutputInterval
	}
	c.activity = NewActivityStore(limits, c.markDirty)

	c.backend = &AppBackend{
		app:  a,
		ctrl: c,
	}

	version := a.Capabilities().AppVersion
	if version == "" {
		version = "dev"
	}
	svc, err := NewService(a.Context(), db, c.backend, version, c.markDataDirty)
	if err != nil {
		c.activity.Close()
		c.approvals.Close()
		return nil, err
	}
	c.service = svc
	c.backend.service = svc
	svc.Observe = c.activity.Push
	svc.submitAudit = a.PersistWriter().Submit
	svc.FileApprover = c.approvals.Request
	if opts.CommandApprover != nil {
		svc.CommandApprover = opts.CommandApprover
	} else {
		svc.CommandApprover = c.approvals.Request
	}

	initialized := false
	defer func() {
		if !initialized {
			_ = svc.Close()
			c.activity.Close()
			c.approvals.Close()
		}
	}()

	if a.BusinessReady() {
		if _, err := c.backend.Connections(a.Context()); err != nil {
			return nil, err
		}
	}

	c.lifecycle = &app.LifecycleHooks{
		Attach: func() {
			c.unregisterTrim = a.RegisterTrimHook(c.activity.TrimMemory)
			a.Transfer().SetMCPHooks(c.transferHooks())
			a.Conn().SetPromptStateHook(c.handlePromptState)
		},
		Ready:       c.startOnReady,
		Suspend:     c.suspend,
		PrepareQuit: c.prepareQuit,
		QuitAborted: c.quitAborted,
		Close:       c.Close,
	}
	if err := a.AttachLifecycle(c.lifecycle); err != nil {
		return nil, err
	}

	initialized = true
	return c, nil
}

// App returns the bound *app.App coordinator.
func (c *Controller) App() *app.App { return c.app }

// Service returns the underlying *Service protocol handler.
func (c *Controller) Service() *Service { return c.service }

// Backend returns the headless Backend implementation.
func (c *Controller) Backend() *AppBackend { return c.backend }

// Approvals returns the command and file approval queue.
func (c *Controller) Approvals() *ApprovalQueue { return c.approvals }

// Activity returns the bounded live AI session activity store.
func (c *Controller) Activity() *ActivityStore { return c.activity }

// DataRevision tracks changes to the persisted MCP management data.
func (c *Controller) DataRevision() uint64 { return c.dataRev.Load() }

func (c *Controller) markDataDirty() {
	c.dataRev.Add(1)
	c.markDirty()
}

func (c *Controller) markDirty() {
	c.mu.Lock()
	c.rev++
	c.mu.Unlock()
	if c.app != nil {
		c.app.NotifyDirty(app.TopicMCP)
	}
}

func (c *Controller) setCachedConnections(conns []Connection) {
	sanitized := make([]Connection, len(conns))
	for i, item := range conns {
		sanitized[i] = sanitizeConnection(item)
	}
	c.mu.Lock()
	c.connections = sanitized
	c.mu.Unlock()
}

func (c *Controller) cachedConnections() []Connection {
	c.mu.RLock()
	out := make([]Connection, len(c.connections))
	for i, item := range c.connections {
		out[i] = sanitizeConnection(item)
	}
	c.mu.RUnlock()
	return out
}

func (c *Controller) transferHooks() svctransfer.MCPHooks {
	return svctransfer.MCPHooks{
		OnMCPProgress:      c.recordTransferProgress,
		OnMCPStateChange:   c.handleTransferStateChange,
		MCPAccepting:       c.accepting,
		MCPPreflight:       c.backend.preflightTransfer,
		MCPWrapSource:      c.backend.sourceClient,
		MCPCheck:           c.backend.checkTransferNode,
		MCPFinish:          c.backend.finishTransferNode,
		EnrichMCPContext:   c.backend.enrichTransferContext,
		ClassifyMCPOutcome: classifyTransferOutcome,
	}
}

func (c *Controller) isClosing() bool {
	return c.closing.Load() || c.closed.Load()
}

func (c *Controller) accepting() bool {
	if c.isClosing() || c.app == nil || c.service == nil {
		return false
	}
	return c.app.BusinessReady() && c.service.Accepting()
}

func (c *Controller) recordTransferProgress(ctx context.Context, taskID int, transferred, total int64) error {
	db := c.app.Store()
	if db == nil {
		return nil
	}
	return db.MCPProgress(ctx, taskID, max(transferred, 0), max(total, 0))
}

func (c *Controller) handlePromptState(ctx context.Context, waiting bool, detail errcode.Text) {
	if c.closed.Load() || c.app == nil || c.service == nil {
		return
	}
	id, taskID := OperationID(ctx)
	if id == "" {
		return
	}
	detailStr := detail.String()
	done := c.app.PersistWriter().SubmitAsync(c.app.Context(), func(wctx context.Context) error {
		db := c.app.Store()
		if db == nil {
			return nil
		}
		status := "running"
		if waiting {
			status = "waiting_user"
		}
		err := db.MCPRecordPrompt(wctx, id, taskID, store.MCPEvent{Stage: status, Detail: detailStr, At: time.Now().UTC()})
		if err != nil && !errors.Is(err, context.Canceled) {
			return errors.Join(errcode.New("messageUnableToRecordMcpWaitingState"), err)
		}
		return err
	})
	c.startAsync(func() {
		c.observeAsyncPersist(done)
	})
}

func (c *Controller) handleTransferStateChange(task svctransfer.TaskSnapshot, result error) {
	if c.closed.Load() || c.app == nil || c.service == nil || task.Owner != svctransfer.OwnerMCP {
		return
	}
	snapshot := mcpTaskSnapshot(task, result)
	if task.State != svctransfer.Queued || task.RemoveRequested {
		c.backend.sourceApprovals.Delete(task.MCPOperationID)
	}
	cleanupOnly := task.MCPCleanupOnly
	if !cleanupOnly {
		c.activity.RecordTransferState(snapshot.OperationID, snapshot.State, snapshot.Error)
	}
	if !task.MCPFinalizedAt.IsZero() {
		c.markDataDirty()
		return
	}
	done := c.app.PersistWriter().SubmitAsync(context.WithoutCancel(c.app.Context()), func(wctx context.Context) error {
		db := c.app.Store()
		if db == nil {
			return nil
		}
		saveCtx, cancel := context.WithTimeout(wctx, 10*time.Second)
		defer cancel()
		if cleanupOnly {
			return db.MCPSaveTaskEvent(saveCtx, snapshot)
		}
		op, err := db.MCPOperation(saveCtx, snapshot.OperationID)
		if err != nil {
			return err
		}
		if op.TaskID == snapshot.ID && (op.Status == "completed" || op.Status == "cancelled" || snapshot.WouldOverwritePrompt(op.Status)) {
			return nil
		}
		if err := db.MCPSaveTask(saveCtx, snapshot); err != nil {
			return err
		}
		op.Status, op.Error = snapshot.State, snapshot.Error
		if snapshot.State == "queued" || snapshot.State == "running" || snapshot.State == "paused" || snapshot.State == "cancel_requested" {
			op.FinishedAt, op.ErrorCode = time.Time{}, ""
		}
		if result != nil {
			var failure *Failure
			if errors.As(result, &failure) {
				op.ErrorCode = failure.Code
				for _, hit := range failure.Hits {
					if !slices.Contains(op.Hits, hit) {
						op.Hits = append(op.Hits, hit)
					}
				}
			}
		}
		if snapshot.State == "failed" || snapshot.State == "cancelled" ||
			snapshot.State == "intercepted" || snapshot.State == "partial_intercepted" {
			op.FinishedAt = time.Now().UTC()
		}
		if n := len(op.Timeline); n == 0 || op.Timeline[n-1].Stage != op.Status || op.Timeline[n-1].Detail != op.Error {
			op.Timeline = append(op.Timeline, store.MCPEvent{Stage: op.Status, Detail: op.Error, At: time.Now().UTC()})
		}
		return db.MCPFinish(saveCtx, op)
	})
	c.startAsync(func() {
		c.observeAsyncPersist(done)
	})
}

func (c *Controller) startAsync(fn func()) bool {
	c.asyncMu.Lock()
	if c.asyncClosed {
		c.asyncMu.Unlock()
		return false
	}
	c.asyncWG.Add(1)
	c.asyncMu.Unlock()
	go func() {
		defer c.asyncWG.Done()
		fn()
	}()
	return true
}

func (c *Controller) observeAsyncPersist(done <-chan error) {
	err := <-done
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, app.ErrPersistWriterClosed) && c.app.Phase() != app.PhaseQuitting {
		if c.service != nil {
			_ = c.service.FailStorage(err)
		}
		if c.onStorageFault != nil {
			c.onStorageFault(err)
		}
	}
	if !c.closed.Load() {
		c.markDataDirty()
	}
}

func (c *Controller) closeMCPTransports() {
	if c.app != nil && c.app.Conn() != nil {
		c.app.Conn().CloseScope(conn.ScopeMCP)
	}
}
