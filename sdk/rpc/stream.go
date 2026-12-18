package rpc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"io"
	"net"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

type offer = contract.StreamOffer

// Some Unix kernels default to tiny local stream buffers. Leave enough room
// for a full SSH window or a run of desktop rectangles without an IPC stall.
func tuneStream(c net.Conn) {
	if s, ok := c.(*net.UnixConn); ok {
		_ = s.SetReadBuffer(256 << 10)
		_ = s.SetWriteBuffer(256 << 10)
	}
}
func Attach(ctx context.Context, o offer) (net.Conn, error) {
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := dialLocal(setup, o.Address)
	if err != nil {
		return nil, err
	}
	tuneStream(c)
	if deadline, ok := setup.Deadline(); ok {
		_ = c.SetWriteDeadline(deadline)
	}
	if _, err = c.Write(o.Key[:]); err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = c.SetWriteDeadline(time.Time{})
	return c, nil
}

// Open authenticates one private stream per operation. The setup context
// expires after the reply. The returned stream belongs to the caller.
func (p *Peer) Open(ctx context.Context, method string, in, out any) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	listen := ListenLocal
	if p.transport.Restricted || p.transport.Listen != nil {
		if p.transport.Listen == nil {
			return nil, contract.ErrProtocol
		}
		listen = p.transport.Listen
	}
	l, cleanup, err := listen()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	o := offer{Address: l.Addr().String()}
	rand.Read(o.Key[:])
	// Bound local authentication without limiting the subsequent operation
	// (for example, a certificate dialog). A broken worker may fail to
	// connect and never send the control reply.
	call, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ready := make(chan net.Conn, 1)
	reject := func() { cancel(contract.ErrProtocol); ready <- nil }
	setup, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	go func() {
		finish := context.AfterFunc(setup, func() { _ = l.Close() })
		c, e := l.Accept()
		finish()
		if e != nil {
			reject()
			return
		}
		_ = l.Close()
		tuneStream(c)
		if deadline, ok := setup.Deadline(); ok {
			_ = c.SetReadDeadline(deadline)
		}
		var key [32]byte
		stopRead := context.AfterFunc(setup, func() { _ = c.Close() })
		_, e = io.ReadFull(c, key[:])
		if !stopRead() || e != nil || subtle.ConstantTimeCompare(key[:], o.Key[:]) != 1 {
			_ = c.Close()
			reject()
			return
		}
		_ = c.SetReadDeadline(time.Time{})
		ready <- c
	}()
	err = p.call(call, method, in, out, &o)
	if err != nil {
		stop()
	}
	c := <-ready
	if err != nil {
		if c != nil {
			_ = c.Close()
		}
		if err == context.Canceled && context.Cause(call) == contract.ErrProtocol {
			return nil, contract.ErrProtocol
		}
		return nil, err
	}
	if c == nil {
		return nil, contract.ErrProtocol
	}
	return c, nil
}

// Relay supplies one kernel-backed stream per connection. One slow reader
// cannot block control calls or unrelated byte streams.
func Relay(ctx context.Context, a, b net.Conn) {
	closeBoth := sync.OnceFunc(func() { _ = a.Close(); _ = b.Close() })
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	defer closeBoth()
	copyTo := func(dst, src net.Conn) {
		buf := buffers.Get().([]byte)
		_, err := io.CopyBuffer(dst, src, buf)
		clear(buf)
		buffers.Put(buf)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok && err == nil && cw.CloseWrite() == nil {
			return
		}
		closeBoth()
	}
	done := make(chan struct{})
	go func() { defer close(done); copyTo(a, b) }()
	copyTo(b, a)
	<-done
}

var buffers = sync.Pool{New: func() any { return make([]byte, 128<<10) }}
