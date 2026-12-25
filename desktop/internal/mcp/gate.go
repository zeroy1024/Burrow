package mcp

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/agenttools"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

const (
	DefaultApprovalTimeout = 2 * time.Minute
	MaxPendingApprovals    = 32
)

// PendingApproval is the immutable snapshot shown in the confirmation modal.
type PendingApproval struct {
	ID          string
	OperationID string
	KeyID       string
	KeyName     string
	Tool        string
	Capability  agenttools.Capability
	Connection  Connection
	Command     string
	RemotePath  string
	LocalPath   string
	Mode        string
	RequestedAt time.Time
	ExpiresAt   time.Time
}

type approvalEntry struct {
	snapshot PendingApproval
	resolve  func(error) bool
}

// ApprovalGate coordinates interactive desktop confirmations with strict
// single-resolution lifecycle guarantees (Approve / Deny / Timeout / CancelAll).
type ApprovalGate struct {
	onDirty func()
	timeout time.Duration

	mu        sync.Mutex
	closed    bool
	attached  bool
	allowNoUI bool
	rev       uint64
	nextID    atomic.Uint64
	entries   []*approvalEntry
}

func NewApprovalGate(timeout time.Duration, attached bool, onDirty func()) *ApprovalGate {
	if timeout <= 0 {
		timeout = DefaultApprovalTimeout
	}
	return &ApprovalGate{
		onDirty:  onDirty,
		timeout:  timeout,
		attached: attached,
	}
}

func (g *ApprovalGate) notifyDirty() {
	if g.onDirty != nil {
		g.onDirty()
	}
}

// SetInteractiveAttached toggles whether an interactive UI is available to
// answer confirmation requests. Detaching immediately denies queued items.
func (g *ApprovalGate) SetInteractiveAttached(attached bool) {
	g.mu.Lock()
	changed := g.attached != attached
	g.attached = attached
	var toDeny []*approvalEntry
	if !attached && !g.allowNoUI && len(g.entries) > 0 {
		toDeny = g.entries
		g.entries = nil
		changed = true
	}
	if changed {
		g.rev++
	}
	g.mu.Unlock()

	if len(toDeny) > 0 {
		err := &agenttools.Error{Code: "approval_denied", Message: ErrNoApprover.Error(), Text: errcode.FromError(ErrNoApprover)}
		for _, e := range toDeny {
			e.resolve(err)
		}
	}
	if changed {
		g.notifyDirty()
	}
}

func (g *ApprovalGate) Rev() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.rev
}

func (g *ApprovalGate) Len() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.entries)
}

func (g *ApprovalGate) Pending() []PendingApproval {
	g.mu.Lock()
	out := make([]PendingApproval, len(g.entries))
	for i, e := range g.entries {
		out[i] = e.snapshot
	}
	g.mu.Unlock()
	return out
}

func (g *ApprovalGate) Request(ctx context.Context, req PendingApproval) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return &agenttools.Error{Code: "approval_denied", Message: ErrApprovalCancel.Error(), Text: errcode.FromError(ErrApprovalCancel)}
	}
	if !g.attached {
		allow := g.allowNoUI
		g.mu.Unlock()
		if allow {
			return nil
		}
		return &agenttools.Error{Code: "approval_denied", Message: ErrNoApprover.Error(), Text: errcode.FromError(ErrNoApprover)}
	}
	timeout := g.timeout
	g.mu.Unlock()

	waitCtx, cancelWait := context.WithTimeout(ctx, timeout)
	defer cancelWait()
	now := time.Now().UTC()
	expiresAt, _ := waitCtx.Deadline()

	doneCh := make(chan error, 1)
	var once sync.Once
	var entry *approvalEntry
	finish := func(err error) bool {
		won := false
		removed := false
		once.Do(func() {
			if err == nil {
				err = waitCtx.Err()
			}
			won = true
			if entry != nil {
				removed = g.removeEntry(entry)
			}
			doneCh <- err
		})
		if removed {
			g.notifyDirty()
		}
		return won
	}

	req.ID = "approval-" + strconv.FormatUint(g.nextID.Add(1), 10)
	req.RequestedAt = now
	req.ExpiresAt = expiresAt
	entry = &approvalEntry{snapshot: req, resolve: finish}

	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return &agenttools.Error{Code: "approval_denied", Message: ErrApprovalCancel.Error(), Text: errcode.FromError(ErrApprovalCancel)}
	}
	if !g.attached && !g.allowNoUI {
		g.mu.Unlock()
		return &agenttools.Error{Code: "approval_denied", Message: ErrNoApprover.Error(), Text: errcode.FromError(ErrNoApprover)}
	}
	if len(g.entries) >= MaxPendingApprovals {
		g.mu.Unlock()
		return &agenttools.Error{Code: "busy", Text: errcode.Key("messageTooManyConcurrentMcpRequests")}
	}
	g.entries = append(g.entries, entry)
	g.rev++
	g.mu.Unlock()
	g.notifyDirty()

	stopCancel := context.AfterFunc(waitCtx, func() {
		finish(waitCtx.Err())
	})
	defer stopCancel()

	select {
	case err := <-doneCh:
		return err
	case <-waitCtx.Done():
		finish(waitCtx.Err())
		return <-doneCh
	}
}

func (g *ApprovalGate) Decide(id string, allow bool) bool {
	if id == "" {
		return false
	}
	g.mu.Lock()
	var entry *approvalEntry
	for _, e := range g.entries {
		if e.snapshot.ID == id {
			entry = e
			break
		}
	}
	g.mu.Unlock()
	if entry == nil {
		return false
	}
	if allow {
		return entry.resolve(nil)
	}
	return entry.resolve(&agenttools.Error{
		Code:    "approval_denied",
		Message: ErrApprovalDenied.Error(),
		Text:    errcode.FromError(ErrApprovalDenied),
	})
}

func (g *ApprovalGate) CancelAll() {
	g.mu.Lock()
	entries := slices.Clone(g.entries)
	if len(entries) > 0 {
		g.entries = nil
		g.rev++
	}
	g.mu.Unlock()
	if len(entries) > 0 {
		err := &agenttools.Error{Code: "approval_denied", Message: ErrApprovalCancel.Error(), Text: errcode.FromError(ErrApprovalCancel)}
		for _, e := range entries {
			e.resolve(err)
		}
		g.notifyDirty()
	}
}

func (g *ApprovalGate) Close() {
	g.mu.Lock()
	g.closed = true
	entries := slices.Clone(g.entries)
	if len(entries) > 0 {
		g.entries = nil
		g.rev++
	}
	g.mu.Unlock()
	if len(entries) > 0 {
		err := &agenttools.Error{Code: "approval_denied", Message: ErrApprovalCancel.Error(), Text: errcode.FromError(ErrApprovalCancel)}
		for _, e := range entries {
			e.resolve(err)
		}
		g.notifyDirty()
	}
}

func (g *ApprovalGate) removeEntry(target *approvalEntry) bool {
	g.mu.Lock()
	idx := slices.Index(g.entries, target)
	if idx < 0 {
		g.mu.Unlock()
		return false
	}
	g.entries = slices.Delete(g.entries, idx, idx+1)
	g.rev++
	g.mu.Unlock()
	return true
}

// EffectiveApprovalMode resolves the approval mode for a key + connection,
// preferring a per-connection override when set and falling back to key default.
func EffectiveApprovalMode(key app.MCPKey, conn Connection) string {
	for _, grant := range key.Grants {
		if grant.ConnectionID == conn.ID || (conn.CanonicalID != "" && grant.ConnectionID == conn.CanonicalID) {
			if app.ValidMCPApprovalMode(grant.ApprovalMode) {
				return grant.ApprovalMode
			}
		}
	}
	if app.ValidMCPApprovalMode(key.ApprovalMode) {
		return key.ApprovalMode
	}
	return ApprovalWritesAndExec
}

// NeedsApproval determines whether cap requires confirmation under mode.
func NeedsApproval(mode string, cap agenttools.Capability) bool {
	switch mode {
	case ApprovalAuto:
		return false
	case ApprovalAll:
		return true
	default: // ApprovalWritesAndExec
		return cap == agenttools.CapabilityWrite || cap == agenttools.CapabilityExec
	}
}
