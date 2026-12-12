package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/shellcmd"
)

var (
	// ErrApprovalDenied reports that an interactive approver denied an operation.
	ErrApprovalDenied = errors.New("operation denied")

	// ErrApprovalCanceled reports that pending approvals were canceled (for
	// example on Stop, vault lock, or PrepareQuit).
	ErrApprovalCanceled = errors.New("operation approval canceled")

	// ErrNoInteractiveApprover reports that FallbackDeny rejected an operation
	// because no interactive approver UI is currently attached.
	ErrNoInteractiveApprover = errors.New("no interactive approver is attached")
)

// FallbackPolicy selects how ApprovalQueue handles an approval request
// when no interactive approver UI is attached.
type FallbackPolicy int

const (
	// FallbackDeny fails closed when no interactive approver UI is attached.
	FallbackDeny FallbackPolicy = iota
	// FallbackAllow permits the command immediately when headless/unattached.
	FallbackAllow
	// FallbackQueue enqueues the approval request even without an interactive
	// UI attached (for external CLI/remote pollers).
	FallbackQueue
)

// String returns a human-readable identifier for p.
func (p FallbackPolicy) String() string {
	switch p {
	case FallbackDeny:
		return "deny"
	case FallbackAllow:
		return "allow"
	case FallbackQueue:
		return "queue"
	default:
		return "unknown"
	}
}

// DefaultMaxPendingApprovals caps concurrent queued interactive approvals to
// prevent a single client from exhausting memory or freezing the UI.
const DefaultMaxPendingApprovals = 32

// ApprovalOptions configures an ApprovalQueue.
type ApprovalOptions struct {
	// Timeout optionally bounds how long Request waits before returning
	// context.DeadlineExceeded. Zero imposes no extra timeout beyond ctx.
	Timeout time.Duration
	// Fallback selects behavior when InteractiveAttached is false.
	// Zero value is FallbackDeny (fail closed).
	Fallback FallbackPolicy
	// InteractiveAttached marks whether an interactive approver UI is attached.
	InteractiveAttached bool
	// QueuePolicyApprovals lets a desktop host wake a hidden window without
	// turning on blanket SSH approval.
	QueuePolicyApprovals bool
	// MaxPending caps simultaneously queued approval requests. Zero uses
	// DefaultMaxPendingApprovals.
	MaxPending int
	// OnDirty is invoked outside internal locks whenever pending approvals change.
	OnDirty func()
}

// PendingApproval is an immutable, pure-value snapshot DTO representing one
// queued operation, safe for UI rendering and FFI layers.
type PendingApproval struct {
	ApprovalDetails
	ID           string               `json:"id"`
	OperationID  string               `json:"operationId"`
	KeyID        string               `json:"keyId"`
	KeyName      string               `json:"keyName"`
	ConnectionID string               `json:"connectionId"`
	Connection   Connection           `json:"connection"`
	Command      string               `json:"command"`
	Uncertain    []shellcmd.Uncertain `json:"uncertain,omitempty"`
	RequestedAt  time.Time            `json:"requestedAt"`
	ExpiresAt    time.Time            `json:"expiresAt,omitempty"`
}

type approvalEntry struct {
	snapshot PendingApproval
	resolve  func(error) bool
}

// ApprovalQueue implements command and file approvals with strict bidirectional ctx + sync.Once
// lifecycle guarantees: whichever of Approve, Deny, ctx.Done, Timeout, or
// CancelAll fires first cleans up the pending entry once, notifies OnDirty
// outside the mutex, and unblocks the caller with zero leaked goroutines.
type ApprovalQueue struct {
	onDirty func()

	mu                   sync.Mutex
	closed               bool
	interactiveAttached  bool
	queuePolicyApprovals bool
	fallback             FallbackPolicy
	timeout              time.Duration
	maxPending           int
	rev                  uint64
	nextID               atomic.Uint64
	entries              []*approvalEntry
}

// NewApprovalQueue constructs a thread-safe approval queue.
func NewApprovalQueue(opts ApprovalOptions) *ApprovalQueue {
	maxPending := opts.MaxPending
	if maxPending <= 0 {
		maxPending = DefaultMaxPendingApprovals
	}
	return &ApprovalQueue{
		onDirty:              opts.OnDirty,
		interactiveAttached:  opts.InteractiveAttached,
		queuePolicyApprovals: opts.QueuePolicyApprovals,
		fallback:             opts.Fallback,
		timeout:              opts.Timeout,
		maxPending:           maxPending,
	}
}

func (q *ApprovalQueue) notifyDirty() {
	if q.onDirty != nil {
		q.onDirty()
	}
}

// SetInteractiveApproverAttached updates whether an interactive approver UI is
// currently attached to consume PendingApprovals. Attaching an interactive
// approver upgrades FallbackAllow to FallbackDeny so detaching (e.g. hiding to
// tray) fails closed; detaching under FallbackDeny immediately denies any
// already-queued entries.
func (q *ApprovalQueue) SetInteractiveApproverAttached(attached bool) {
	q.mu.Lock()
	changed := q.interactiveAttached != attached
	q.interactiveAttached = attached
	if attached && q.fallback == FallbackAllow {
		q.fallback = FallbackDeny
		changed = true
	}
	var toDeny []*approvalEntry
	if !attached && q.fallback == FallbackDeny && len(q.entries) > 0 {
		toDeny = q.entries
		q.entries = nil
		changed = true
	}
	if changed {
		q.rev++
	}
	q.mu.Unlock()
	if len(toDeny) > 0 {
		denyErr := &Failure{
			Code:    "approval_denied",
			Message: ErrNoInteractiveApprover.Error(),
			Text:    errcode.FromError(ErrNoInteractiveApprover),
		}
		for _, entry := range toDeny {
			entry.resolve(denyErr)
		}
	}
	if changed {
		q.notifyDirty()
	}
}

// InteractiveApproverAttached reports whether an interactive approver UI is
// attached.
func (q *ApprovalQueue) InteractiveApproverAttached() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.interactiveAttached
}

// SetFallbackPolicy updates the policy applied when no interactive approver UI
// is attached.
func (q *ApprovalQueue) SetFallbackPolicy(policy FallbackPolicy) {
	q.mu.Lock()
	changed := q.fallback != policy
	q.fallback = policy
	if changed {
		q.rev++
	}
	q.mu.Unlock()
	if changed {
		q.notifyDirty()
	}
}

// FallbackPolicy returns the active unattached fallback policy.
func (q *ApprovalQueue) FallbackPolicy() FallbackPolicy {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.fallback
}

// SetTimeout updates the per-request approval timeout for future requests.
// Zero disables the queue-level timeout.
func (q *ApprovalQueue) SetTimeout(d time.Duration) {
	q.mu.Lock()
	q.timeout = d
	q.mu.Unlock()
}

// Timeout returns the configured per-request approval timeout.
func (q *ApprovalQueue) Timeout() time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.timeout
}

// Rev returns the monotonic revision counter incremented on queue mutations.
func (q *ApprovalQueue) Rev() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rev
}

// Len returns the number of currently pending approval requests.
func (q *ApprovalQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.entries)
}

// PendingApprovals returns a deep-copied FIFO snapshot of all currently queued
// approval requests.
func (q *ApprovalQueue) PendingApprovals() []PendingApproval {
	q.mu.Lock()
	out := make([]PendingApproval, len(q.entries))
	for i, e := range q.entries {
		out[i] = clonePendingApproval(e.snapshot)
	}
	q.mu.Unlock()
	return out
}

// A headless default that allows ordinary commands must never grant an
// explicit request for human consent.
func (q *ApprovalQueue) fallbackLocked(req ApprovalRequest) FallbackPolicy {
	if req.Policies != "" && q.fallback == FallbackAllow {
		if q.queuePolicyApprovals {
			return FallbackQueue
		}
		return FallbackDeny
	}
	return q.fallback
}

// Request implements Service.CommandApprover and Service.FileApprover. It blocks until
// Approve(id), Deny(id, reason), ctx.Done(), configured Timeout, or
// CancelAll()/Close() fires.
func (q *ApprovalQueue) Request(ctx context.Context, req ApprovalRequest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return ErrApprovalCanceled
	}
	attached := q.interactiveAttached
	fallback := q.fallbackLocked(req)
	timeout := q.timeout
	q.mu.Unlock()

	if !attached {
		switch fallback {
		case FallbackAllow:
			return nil
		case FallbackDeny:
			return &Failure{
				Code:    "approval_denied",
				Message: ErrNoInteractiveApprover.Error(),
				Text:    errcode.FromError(ErrNoInteractiveApprover),
			}
		case FallbackQueue:
		}
	}

	waitCtx := ctx
	var cancelWait context.CancelFunc
	now := time.Now().UTC()
	if timeout > 0 {
		waitCtx, cancelWait = context.WithTimeout(ctx, timeout)
		defer cancelWait()
	}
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
				removed = q.removeEntry(entry)
			}
			doneCh <- err
		})
		if removed {
			q.notifyDirty()
		}
		return won
	}

	id := "approval-" + strconv.FormatUint(q.nextID.Add(1), 10)
	entry = &approvalEntry{
		snapshot: PendingApproval{
			ApprovalDetails: req.ApprovalDetails,
			ID:              id,
			OperationID:     req.OperationID,
			KeyID:           req.KeyID,
			KeyName:         req.KeyName,
			ConnectionID:    req.Connection.ID,
			Connection:      sanitizeConnection(req.Connection),
			Command:         req.Command,
			Uncertain:       cloneUncertain(req.Uncertain),
			RequestedAt:     now,
			ExpiresAt:       expiresAt,
		},
		resolve: finish,
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return ErrApprovalCanceled
	}
	if err := waitCtx.Err(); err != nil {
		q.mu.Unlock()
		return err
	}
	if !q.interactiveAttached {
		switch q.fallbackLocked(req) {
		case FallbackAllow:
			q.mu.Unlock()
			return nil
		case FallbackDeny:
			q.mu.Unlock()
			return &Failure{
				Code:    "approval_denied",
				Message: ErrNoInteractiveApprover.Error(),
				Text:    errcode.FromError(ErrNoInteractiveApprover),
			}
		case FallbackQueue:
		}
	}
	if q.maxPending > 0 && len(q.entries) >= q.maxPending {
		q.mu.Unlock()
		return failErr("busy", errcode.New("messageTooManyConcurrentMcpRequests"))
	}
	q.entries = append(q.entries, entry)
	q.rev++
	q.mu.Unlock()
	q.notifyDirty()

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

// Approve permits the pending request identified by id. Returns true if this
// call resolved the request, or false if it was already resolved or canceled.
func (q *ApprovalQueue) Approve(id string) bool {
	entry := q.findEntry(id)
	if entry == nil {
		return false
	}
	return entry.resolve(nil)
}

// Deny rejects the pending request identified by id with an optional reason.
// Returns true if this call resolved the request, or false if it was already
// resolved or canceled.
func (q *ApprovalQueue) Deny(id, reason string) bool {
	entry := q.findEntry(id)
	if entry == nil {
		return false
	}
	reason = strings.TrimSpace(reason)
	var cause error = ErrApprovalDenied
	if reason != "" {
		cause = fmt.Errorf("%w: %s", ErrApprovalDenied, reason)
	}
	return entry.resolve(&Failure{
		Code:    "approval_denied",
		Message: cause.Error(),
		Text:    errcode.FromError(cause),
	})
}

// CancelAll cancels every currently pending approval with ErrApprovalCanceled
// without permanently closing the queue (so restarting MCP after unlock works).
func (q *ApprovalQueue) CancelAll() {
	q.mu.Lock()
	entries := slices.Clone(q.entries)
	if len(entries) > 0 {
		q.entries = nil
		q.rev++
	}
	q.mu.Unlock()

	for _, e := range entries {
		e.resolve(ErrApprovalCanceled)
	}
	if len(entries) > 0 {
		q.notifyDirty()
	}
}

// Close permanently closes the queue and cancels every pending approval with
// ErrApprovalCanceled. Subsequent Request calls fail immediately.
func (q *ApprovalQueue) Close() {
	q.mu.Lock()
	alreadyClosed := q.closed
	q.closed = true
	entries := slices.Clone(q.entries)
	if len(entries) > 0 {
		q.entries = nil
		q.rev++
	}
	q.mu.Unlock()

	for _, e := range entries {
		e.resolve(ErrApprovalCanceled)
	}
	if !alreadyClosed && len(entries) > 0 {
		q.notifyDirty()
	}
}

func (q *ApprovalQueue) findEntry(id string) *approvalEntry {
	if id == "" {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, e := range q.entries {
		if e.snapshot.ID == id {
			return e
		}
	}
	return nil
}

func (q *ApprovalQueue) removeEntry(target *approvalEntry) bool {
	q.mu.Lock()
	idx := slices.Index(q.entries, target)
	if idx < 0 {
		q.mu.Unlock()
		return false
	}
	q.entries = slices.Delete(q.entries, idx, idx+1)
	q.rev++
	q.mu.Unlock()
	return true
}

func clonePendingApproval(src PendingApproval) PendingApproval {
	src.Connection = sanitizeConnection(src.Connection)
	src.Uncertain = cloneUncertain(src.Uncertain)
	return src
}

func cloneUncertain(src []shellcmd.Uncertain) []shellcmd.Uncertain {
	if len(src) == 0 {
		return nil
	}
	out := make([]shellcmd.Uncertain, len(src))
	for i, item := range src {
		item.Via = slices.Clone(item.Via)
		out[i] = item
	}
	return out
}
