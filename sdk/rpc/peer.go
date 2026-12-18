// Package rpc connects a single trusted worker to its owner. Control
// requests are bounded and bidirectional. Bulk bytes never enter the JSON pipe.
package rpc

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"sync"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

const (
	MaxMessage    = 8 << 20
	maxConcurrent = 128
)

type Handler func(context.Context, *Peer, Request, net.Conn) (any, error)

type Request struct {
	ID      uint64
	Method  string            `json:",omitempty"`
	Body    json.RawMessage   `json:",omitempty"`
	Stream  *offer            `json:",omitempty"`
	Reply   bool              `json:",omitempty"`
	Cancel  bool              `json:",omitempty"`
	Failure *contract.Failure `json:",omitempty"`
}

func (r Request) Decode(out any) error {
	if json.Unmarshal(r.Body, out) != nil {
		return contract.ErrProtocol
	}
	return nil
}

// A restricted worker may only consume streams explicitly offered by the host.
type TransportPolicy struct {
	// Check an incoming offer before connecting to a worker-supplied address.
	AcceptStream func(method, address string) bool
	Restricted   bool
	Listen       func() (net.Listener, func(), error)
}

type Peer struct {
	transport TransportPolicy
	ctx       context.Context
	cancel    context.CancelFunc
	send      chan Request
	mu        sync.Mutex
	next      uint64
	pending   map[uint64]chan Request
	running   map[uint64]context.CancelFunc
	handler   Handler
}

func New(r io.Reader, w io.Writer, h Handler) *Peer {
	return NewPeer(r, w, h, TransportPolicy{})
}
func NewPeer(r io.Reader, w io.Writer, h Handler, transport TransportPolicy) *Peer {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Peer{transport: transport, ctx: ctx, cancel: cancel, send: make(chan Request, 16), pending: make(map[uint64]chan Request), running: make(map[uint64]context.CancelFunc), handler: h}
	go p.read(r)
	go p.write(w)
	return p
}

func (p *Peer) Context() context.Context { return p.ctx }
func (p *Peer) Done() <-chan struct{}    { return p.ctx.Done() }
func (p *Peer) Close()                   { p.cancel() }

func (p *Peer) write(w io.Writer) {
	defer p.Close()
	bw := bufio.NewWriter(w)
	for {
		select {
		case <-p.Done():
			return
		case msg := <-p.send:
			b, err := json.Marshal(msg)
			if err != nil || len(b) > MaxMessage {
				return
			}
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], uint32(len(b)))
			if _, err = bw.Write(header[:]); err != nil {
				return
			}
			if _, err = bw.Write(b); err != nil || bw.Flush() != nil {
				return
			}
		}
	}
}

func (p *Peer) read(r io.Reader) {
	defer p.Close()
	br := bufio.NewReader(r)
	limit, concurrent := uint32(MaxMessage), maxConcurrent
	if p.transport.Restricted {
		limit, concurrent = 1<<20, 8
	}
	for p.ctx.Err() == nil {
		var header [4]byte
		if _, err := io.ReadFull(br, header[:]); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(header[:])
		if size == 0 || size > limit {
			return
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		var m Request
		if json.Unmarshal(b, &m) != nil || m.ID == 0 || p.transport.Restricted && (m.Stream != nil || len(m.Method) > 128) {
			return
		}
		if m.Stream != nil && p.transport.AcceptStream != nil && !p.transport.AcceptStream(m.Method, m.Stream.Address) {
			return
		}
		p.mu.Lock()
		switch {
		case m.Reply:
			ch := p.pending[m.ID]
			delete(p.pending, m.ID)
			p.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case m.Cancel:
			cancel := p.running[m.ID]
			p.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		default:
			if m.Method == "" || len(p.running) >= concurrent || p.running[m.ID] != nil {
				p.mu.Unlock()
				return
			}
			ctx, cancel := context.WithCancel(p.ctx)
			p.running[m.ID] = cancel
			p.mu.Unlock()
			go p.respond(ctx, m, cancel)
		}
	}
}

func (p *Peer) respond(ctx context.Context, r Request, cancel context.CancelFunc) {
	defer cancel()
	var result any
	var err error
	var conn net.Conn
	if r.Stream != nil {
		conn, err = Attach(ctx, *r.Stream)
	}
	if err == nil {
		if p.handler == nil {
			err = contract.ErrProtocol
		} else {
			result, err = p.handler(ctx, p, r, conn)
		}
	}
	if conn != nil && err != nil {
		_ = conn.Close()
	}
	reply := Request{ID: r.ID, Reply: true, Failure: contract.EncodeError(err)}
	if err == nil {
		reply.Body, err = json.Marshal(result)
		if err != nil || len(reply.Body) > MaxMessage-512 {
			reply.Body = nil
			reply.Failure = contract.EncodeError(contract.ErrProtocol)
		}
	}
	p.mu.Lock()
	delete(p.running, r.ID)
	p.mu.Unlock()
	select {
	case p.send <- reply:
	case <-p.Done():
	}
}

func (p *Peer) Call(ctx context.Context, method string, in, out any) error {
	return p.call(ctx, method, in, out, nil)
}
func (p *Peer) call(ctx context.Context, method string, in, out any, o *offer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(in)
	if err != nil || len(b) > MaxMessage-1024 || len(method) > 128 {
		return contract.ErrProtocol
	}
	ch := make(chan Request, 1)
	p.mu.Lock()
	if len(p.pending) >= maxConcurrent {
		p.mu.Unlock()
		return contract.ErrBusy
	}
	p.next++
	id := p.next
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	select {
	case <-p.Done():
		return contract.ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	case p.send <- Request{ID: id, Method: method, Body: b, Stream: o}:
	}
	select {
	case <-p.Done():
		return contract.ErrStopped
	case <-ctx.Done():
		select {
		case p.send <- Request{ID: id, Cancel: true}:
		case <-p.Done():
		default:
			p.Close()
		}
		return ctx.Err()
	case reply := <-ch:
		if reply.Failure != nil {
			return reply.Failure.Err()
		}
		if out != nil {
			return reply.Decode(out)
		}
		return nil
	}
}
