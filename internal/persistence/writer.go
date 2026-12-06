package persistence

import "sync"

type request struct {
	work func() error
	done func(error)
}

// Writer executes database writes in order and dispatches their results to the owner.
type Writer struct {
	post    func(func())
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []request
	closed  bool
	stopped chan struct{}
}

func NewWriter(post func(func())) *Writer {
	p := &Writer{post: post, stopped: make(chan struct{})}
	p.cond = sync.NewCond(&p.mu)
	go func() {
		defer close(p.stopped)
		for {
			p.mu.Lock()
			for len(p.queue) == 0 && !p.closed {
				p.cond.Wait()
			}
			if len(p.queue) == 0 && p.closed {
				p.mu.Unlock()
				return
			}
			r := p.queue[0]
			p.queue[0] = request{}
			p.queue = p.queue[1:]
			if len(p.queue) == 0 {
				p.queue = nil
			}
			p.mu.Unlock()

			var err error
			if r.work != nil {
				err = r.work()
			}
			if r.done != nil && p.post != nil {
				p.mu.Lock()
				closing := p.closed
				p.mu.Unlock()
				if !closing {
					done := r.done
					p.post(func() { done(err) })
				}
			}
		}
	}()
	return p
}

func (p *Writer) Close() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.cond.Broadcast()
	}
	p.mu.Unlock()
	<-p.stopped
}

func (p *Writer) Submit(work func() error, done func(error)) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.queue = append(p.queue, request{work: work, done: done})
	p.cond.Signal()
	p.mu.Unlock()
}
