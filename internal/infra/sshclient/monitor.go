package sshclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

var ErrMonitorYield = errors.New("SSH monitoring yielded its session channel")

const (
	monitorFinishGrace = 50 * time.Millisecond
	monitorCloseBudget = 500 * time.Millisecond
)

type monitorChannel struct {
	cancel        context.CancelCauseFunc
	yield         func()
	done          chan struct{}
	closeTimedOut atomic.Bool
}

func (c *Connection) beginMonitor(ctx context.Context, onYield func()) (context.Context, *monitorChannel, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ctx.Err() != nil {
		return nil, nil, ErrClosed
	}
	if c.userOpens != 0 || c.opening || c.monitor != nil {
		return nil, nil, ErrMonitorYield
	}
	ctx, cancel := context.WithCancelCause(ctx)
	op := &monitorChannel{cancel: cancel, done: make(chan struct{})}
	op.yield = sync.OnceFunc(func() {
		if onYield != nil {
			onYield()
		}
		cancel(ErrMonitorYield)
	})
	c.monitor = op
	return ctx, op, nil
}

func (c *Connection) finishMonitor(op *monitorChannel) {
	c.mu.Lock()
	c.monitor = nil
	close(op.done)
	c.mu.Unlock()
}

func (c *Connection) prioritizeChannelOpen(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.userOpens++
	op := c.monitor
	c.mu.Unlock()
	release := func() {
		c.mu.Lock()
		c.userOpens--
		c.mu.Unlock()
	}
	if op == nil || op.closeTimedOut.Load() {
		return release, nil
	}
	timer := time.NewTimer(monitorFinishGrace)
	defer timer.Stop()
	select {
	case <-op.done:
		return release, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-c.done:
		release()
		return nil, ErrClosed
	case <-timer.C:
		op.yield()
	}
	// Wait for the peer to release the slot. An unresponsive monitor must
	// still let the user attempt an open within their original deadline.
	timer.Reset(monitorCloseBudget)
	select {
	case <-op.done:
		return release, nil
	case <-timer.C:
		op.closeTimedOut.Store(true)
		return release, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-c.done:
		release()
		return nil, ErrClosed
	}
}

// ExecMonitor runs one short monitoring command below terminal and subsystem opens.
func (c *Connection) ExecMonitor(ctx context.Context, command string) (ExecResult, error) {
	ctx, op, err := c.beginMonitor(ctx, nil)
	if err != nil {
		return ExecResult{}, err
	}
	defer op.cancel(nil)
	result, err := c.execObserved(ctx, command, nil, nil, func() { c.finishMonitor(op) })
	if err == nil {
		// The next disk probe can start as soon as the sample is returned.
		select {
		case <-op.done:
		case <-ctx.Done():
			return ExecResult{}, context.Cause(ctx)
		}
	}
	if errors.Is(context.Cause(ctx), ErrMonitorYield) {
		return ExecResult{}, ErrMonitorYield
	}
	return result, err
}

type monitorSFTPStream struct {
	ssh.Channel
	cancel context.CancelCauseFunc
}

func (s monitorSFTPStream) Close() error {
	s.cancel(nil)
	return nil
}

// OpenMonitorSFTP opens a low-priority SFTP channel and keeps its reservation
// until the server closes the channel. onYield cancels the owning disk probe.
func (c *Connection) OpenMonitorSFTP(ctx context.Context, onYield func()) (io.ReadWriteCloser, error) {
	ctx, op, err := c.beginMonitor(ctx, onYield)
	if err != nil {
		return nil, err
	}
	l, releaseSlot, err := c.acquireSlot(ctx, c.execSlots)
	if err != nil {
		op.cancel(nil)
		c.finishMonitor(op)
		return nil, err
	}
	type result struct {
		stream io.ReadWriteCloser
		err    error
	}
	ready := make(chan result, 1)
	go func() {
		defer c.workers.Done()
		defer c.finishMonitor(op)
		defer l.release(false)
		defer releaseSlot()
		defer op.cancel(nil)
		channel, requests, err := c.client.OpenChannel("session", nil)
		if err != nil {
			ready <- result{err: fmt.Errorf("open SSH monitoring subsystem channel: %w", err)}
			return
		}
		abort := sync.OnceFunc(func() {
			c.workers.Go(func() { _ = channel.Close() })
		})
		if !l.bind(abort) {
			abort()
			ready <- result{err: ErrClosed}
			ssh.DiscardRequests(requests)
			return
		}
		c.workers.Go(func() { _, _ = io.Copy(io.Discard, channel.Stderr()) })
		ok, err := channel.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
		releaseSlot()
		if err == nil && !ok {
			err = errors.New("SSH server refused the SFTP subsystem")
		}
		if err != nil {
			abort()
			ready <- result{err: err}
		} else {
			ready <- result{stream: monitorSFTPStream{channel, op.cancel}}
		}
		ssh.DiscardRequests(requests)
	}()
	select {
	case opened := <-ready:
		if opened.err != nil {
			return nil, opened.err
		}
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		return opened.stream, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-c.done:
		op.cancel(nil)
		return nil, ErrClosed
	}
}
