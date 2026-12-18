// Package remotedesktop owns the network workers for one independent pane.
package remotedesktop

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/netstats"
)

// Receive owns the decoder. Send is serialized on a separate worker so the
// UI never blocks on a socket. Close must interrupt both.
type Driver interface {
	Receive(context.Context, *remote.Display) error
	Send(context.Context, remote.Input) error
	Close() error
}

var errInputOverflow = errcode.New("remoteInputOverflow")

type Session struct {
	ctx      context.Context
	cancel   context.CancelCauseFunc
	driver   Driver
	display  *remote.Display
	policy   *remote.Policy
	readOnly bool
	input    inputQueue
	done     chan struct{}
	meter    *netstats.Meter
	probe    chan struct{}
	latency  atomic.Int64
}

func Start(parent context.Context, driver Driver, policy *remote.Policy, readOnly bool, notify func()) *Session {
	return StartMetered(parent, driver, policy, readOnly, notify, nil)
}

func StartMetered(parent context.Context, driver Driver, policy *remote.Policy, readOnly bool, notify func(), meter *netstats.Meter) *Session {
	ctx, cancel := context.WithCancelCause(parent)
	s := &Session{ctx: ctx, cancel: cancel, driver: driver, display: remote.NewDisplay(notify), policy: policy, readOnly: readOnly, input: inputQueue{ready: make(chan struct{}, 1)}, done: make(chan struct{})}
	s.meter = meter
	s.latency.Store(-1)
	if meter.Direct() {
		s.probe = make(chan struct{}, 1)
	}
	go s.run(notify)
	return s
}
func (s *Session) run(notify func()) {
	defer close(s.done)
	var workers sync.WaitGroup
	workers.Go(func() { s.cancel(s.driver.Receive(s.ctx, s.display)) })
	workers.Go(s.sendInputs)
	// Keep socket calls off the UI thread. No timer runs for hidden panes.
	for s.ctx.Err() == nil {
		select {
		case <-s.probe:
			ms := int64(s.meter.LatencyMS())
			if s.latency.Swap(ms) != ms && notify != nil && s.ctx.Err() == nil {
				notify()
			}
		case <-s.ctx.Done():
		}
	}
	s.policy.Close()
	_ = s.driver.Close()
	workers.Wait()
	s.input.mu.Lock()
	s.input.reset()
	s.input.mu.Unlock()
	s.display.SetClipboard("")
}

// A process-backed driver must carry the queued generation all the way
// to the authority. Reading a newer generation here could replay stale input.
func (s *Session) sendEvent(event remote.Input, epoch uint64) error {
	if d, ok := s.driver.(interface {
		SendEpoch(context.Context, remote.Input, uint64) error
	}); ok {
		return d.SendEpoch(s.ctx, event, epoch)
	}
	return s.driver.Send(s.ctx, event)
}

// A text commit occupies one queue slot, even when composed of many runes.
// Recheck authorization while writing so a long commit cannot cross a pause.
func (s *Session) write(q queued) error {
	if q.event.Kind != remote.Text {
		return s.sendEvent(q.event, q.epoch)
	}
	for _, r := range q.event.Text {
		if s.policy.State().Epoch != q.epoch || s.ctx.Err() != nil {
			return nil
		}
		if r < ' ' || r == 127 {
			continue
		}
		sym := uint32(r)
		if r > 255 {
			sym |= 0x01000000
		}
		e := remote.Input{Kind: remote.Key, Keysym: sym, Down: true}
		if err := s.sendEvent(e, q.epoch); err != nil {
			return err
		}
		e.Down = false
		if err := s.sendEvent(e, q.epoch); err != nil {
			return err
		}
	}
	return nil
}

// RequiresScanCodes selects hardware keyboard input for native RDP when
// requested by the profile or required by the negotiated server capabilities.
func (s *Session) RequiresScanCodes() bool {
	driver, ok := s.driver.(interface{ RequiresScanCodes() bool })
	return ok && driver.RequiresScanCodes()
}

// Drivers without clipboard negotiation use Unicode text.
func (s *Session) SupportsUnicodeClipboard() bool {
	driver, ok := s.driver.(interface{ SupportsUnicodeClipboard() bool })
	return !ok || driver.SupportsUnicodeClipboard()
}

func (s *Session) Display() *remote.Display { return s.display }
func (s *Session) Policy() *remote.Policy   { return s.policy }
func (s *Session) Done() <-chan struct{}    { return s.done }
func (s *Session) Close() error             { s.cancel(context.Canceled); return nil }
func (s *Session) Wait() error {
	<-s.done
	err := context.Cause(s.ctx)
	if errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// Refresh only requests a repaint. It never forwards user input, including
// when a read-only desktop requests it through the same serialized queue.
func (s *Session) CanRefresh() bool {
	driver, ok := s.driver.(interface{ CanRefresh() bool })
	return ok && driver.CanRefresh()
}

func (s *Session) Send(in remote.Input) bool {
	state := s.policy.State()
	if !state.Active() || s.ctx.Err() != nil {
		return false
	}
	if in.Kind == remote.Refresh {
		return s.CanRefresh() && s.input.push(s, remote.Input{Kind: remote.Refresh}, state.Epoch)
	}
	if s.readOnly {
		return false
	}
	if in.Kind == remote.Text && (s.RequiresScanCodes() || len(in.Text) > 16384 || !utf8.ValidString(in.Text)) {
		return false
	}
	if in.Kind == remote.Clipboard && (!s.policy.AllowsClipboard(true, in.Text) || !s.SupportsUnicodeClipboard() && strings.IndexFunc(in.Text, func(r rune) bool { return r > 255 }) >= 0) {
		return false
	}
	return s.input.push(s, in, state.Epoch)
}

// SampleLatency schedules a passive read for a directly connected desktop.
func (s *Session) SampleLatency() bool {
	if s.probe == nil || s.ctx.Err() != nil {
		return false
	}
	select {
	case s.probe <- struct{}{}:
	default:
	}
	return true
}

func (s *Session) LatencyMS() int {
	if s.ctx.Err() != nil {
		return -1
	}
	return int(s.latency.Load())
}

func (s *Session) Traffic() (received, sent uint64) {
	if s.meter == nil {
		return 0, 0
	}
	return s.meter.Received.Load(), s.meter.Sent.Load()
}
