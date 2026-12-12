package app

import (
	"cmp"
	"context"
	"slices"
	"sync"
)

// ConflictPrompt identifies one question, even if a task hits several conflicts.
type ConflictPrompt struct {
	ID      uint64
	Request ConflictRequest
}

type pendingConflict struct {
	ConflictPrompt
	ctx   context.Context
	reply chan ConflictDecision
}

// ConflictQueue turns the transfer worker's blocking request into a notification
// and an answer that can be submitted later from any client.
type ConflictQueue struct {
	mu       sync.Mutex
	nextID   uint64
	pending  []*pendingConflict
	closed   bool
	onChange func()
}

func NewConflictQueue(onChange func()) *ConflictQueue {
	return &ConflictQueue{onChange: onChange}
}

func (q *ConflictQueue) notify() {
	if q.onChange != nil {
		q.onChange()
	}
}

func (q *ConflictQueue) ResolveConflict(ctx context.Context, req ConflictRequest) (ConflictDecision, error) {
	if err := ctx.Err(); err != nil {
		return ConflictDecision{}, err
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return ConflictDecision{Action: ConflictPause}, nil
	}
	q.nextID++
	p := &pendingConflict{
		ConflictPrompt: ConflictPrompt{ID: q.nextID, Request: req},
		ctx:            ctx,
		reply:          make(chan ConflictDecision, 1),
	}
	q.pending = append(q.pending, p)
	q.mu.Unlock()
	q.notify()

	select {
	case decision := <-p.reply:
		return decision, nil
	case <-ctx.Done():
		q.mu.Lock()
		q.pending = slices.DeleteFunc(q.pending, func(other *pendingConflict) bool { return other == p })
		q.mu.Unlock()
		q.notify()
		return ConflictDecision{}, ctx.Err()
	}
}

func (q *ConflictQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

// Next returns the first pending prompt for a view, or the oldest prompt across
// all views when viewID is empty.
func (q *ConflictQueue) Next(client *App, viewID string) (ConflictPrompt, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, p := range q.pending {
		if p.ctx.Err() != nil {
			continue
		}
		prompt := p.ConflictPrompt
		// A background task may have reached the prompt before it was reattached.
		if prompt.Request.ViewID == "" && client != nil {
			if task, ok := client.TransferByID(prompt.Request.TaskID); ok {
				prompt.Request.ViewID = cmp.Or(task.ViewID, task.RestoreID)
			}
		}
		if viewID == "" || prompt.Request.ViewID == viewID {
			return prompt, true
		}
	}
	return ConflictPrompt{}, false
}

// Answer rejects stale responses so a delayed action cannot answer a later
// question from the same task or cancel an unrelated batch.
func (q *ConflictQueue) Answer(id uint64, decision ConflictDecision) bool {
	q.mu.Lock()
	i := slices.IndexFunc(q.pending, func(p *pendingConflict) bool { return p.ID == id })
	if i < 0 || q.pending[i].ctx.Err() != nil {
		q.mu.Unlock()
		return false
	}
	batch := q.pending[i].Request.BatchID
	q.pending = slices.DeleteFunc(q.pending, func(p *pendingConflict) bool {
		cancelSibling := decision.Action == ConflictCancel && batch != 0 && p.Request.BatchID == batch
		if p.ID != id && !cancelSibling {
			return false
		}
		p.reply <- decision
		return true
	})
	q.mu.Unlock()
	q.notify()
	return true
}

// Close pauses unresolved tasks without treating client shutdown as a user cancellation.
func (q *ConflictQueue) Close() {
	q.mu.Lock()
	q.closed = true
	for _, p := range q.pending {
		p.reply <- ConflictDecision{Action: ConflictPause}
	}
	q.pending = nil
	q.mu.Unlock()
}
