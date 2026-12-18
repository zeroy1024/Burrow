package remotedesktop

import (
	"sync"

	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

type queued struct {
	event remote.Input
	epoch uint64
	move  bool
}

// Never move a click, a drag's starting point or a wheel transition. A slow
// transport only needs the latest of consecutive pure motion samples. Keep
// discrete events in order and bound both event count and retained text.
type inputQueue struct {
	mu                      sync.Mutex
	items                   [256]queued
	start, count, textBytes int
	buttons                 byte
	epoch                   uint64
	ready                   chan struct{}
}

func (q *inputQueue) reset() {
	clear(q.items[:])
	q.start, q.count, q.textBytes, q.buttons = 0, 0, 0, 0
}

func (q *inputQueue) push(s *Session, in remote.Input, epoch uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if s.ctx.Err() != nil || s.policy.State().Epoch != epoch {
		return false
	}
	if q.epoch != epoch {
		q.reset()
		q.epoch = epoch
	}
	move := in.Kind == remote.Pointer && in.Buttons == q.buttons && in.Buttons&^7 == 0
	if move && q.count > 0 {
		last := &q.items[(q.start+q.count-1)%len(q.items)]
		if last.move {
			last.event.X, last.event.Y = in.X, in.Y
			return true
		}
	}
	if q.count == len(q.items) || q.textBytes+len(in.Text) > 2<<20 {
		// Losing a release event can leave a key or button held indefinitely.
		if !move {
			s.cancel(errInputOverflow)
		}
		return false
	}
	if in.Kind == remote.Pointer {
		q.buttons = in.Buttons
	}
	if in.Kind == remote.Release {
		q.buttons = 0
	}
	q.items[(q.start+q.count)%len(q.items)] = queued{event: in, epoch: epoch, move: move}
	q.count++
	q.textBytes += len(in.Text)
	if q.count == 1 {
		select {
		case q.ready <- struct{}{}:
		default:
		}
	}
	return true
}

func (q *inputQueue) pop() (queued, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.count == 0 {
		return queued{}, false
	}
	event := q.items[q.start]
	q.items[q.start] = queued{}
	q.textBytes -= len(event.event.Text)
	q.start = (q.start + 1) % len(q.items)
	q.count--
	return event, true
}

func (s *Session) sendInputs() {
	var epoch uint64
	var held bool
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.input.ready:
		}
		for s.ctx.Err() == nil {
			q, ok := s.input.pop()
			if !ok {
				break
			}
			state := s.policy.State()
			if !state.Active() || state.Epoch != q.epoch {
				continue
			}
			// A pause can invalidate an already queued key-up. Release the
			// driver's held state before accepting input under the new policy.
			if held && epoch != q.epoch && q.event.Kind != remote.Release {
				if err := s.sendEvent(remote.Input{Kind: remote.Release}, q.epoch); err != nil {
					s.cancel(err)
					return
				}
				held = false
				if s.policy.State() != state {
					continue
				}
			}
			epoch = q.epoch
			if err := s.write(q); err != nil {
				s.cancel(err)
				return
			}
			switch q.event.Kind {
			case remote.Release:
				held = false
			case remote.Key, remote.Pointer, remote.Text:
				held = held || q.event.Down || q.event.Buttons != 0 || q.event.Kind == remote.Text
			}
		}
	}
}
