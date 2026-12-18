package remotedesktop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

type recordingDriver struct {
	started, block, closed chan struct{}
	start                  sync.Once
	mu                     sync.Mutex
	sent                   []remote.Input
}

func newRecordingDriver() *recordingDriver {
	return &recordingDriver{started: make(chan struct{}), block: make(chan struct{}), closed: make(chan struct{})}
}
func (r *recordingDriver) Receive(ctx context.Context, d *remote.Display) error {
	<-r.closed
	return ctx.Err()
}
func (r *recordingDriver) Send(ctx context.Context, in remote.Input) error {
	r.start.Do(func() { close(r.started) })
	select {
	case <-r.block:
	case <-r.closed:
		return context.Canceled
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, in)
	return nil
}
func (r *recordingDriver) Close() error { close(r.closed); return nil }

func TestInputEpochAndUnicode(t *testing.T) {
	r := newRecordingDriver()
	p := remote.NewPolicy(nil)
	s := Start(t.Context(), r, p, false, nil)
	defer s.Close()
	if s.Send(remote.Input{Kind: remote.Clipboard, Text: "secret"}) || !s.Send(remote.Input{Kind: remote.Pointer}) {
		t.Fatal("default permissions")
	}
	<-r.started
	if !s.Send(remote.Input{Kind: remote.Key, Keysym: 'x'}) {
		t.Fatal("enqueue")
	}
	p.Pause(true)
	if s.Send(remote.Input{Kind: remote.Pointer}) {
		t.Fatal("input allowed while paused")
	}
	p.Pause(false)
	close(r.block)
	s.Send(remote.Input{Kind: remote.Text, Text: "A\u4e2d"})
	for until := time.Now().Add(time.Second); ; {
		r.mu.Lock()
		n := len(r.sent)
		r.mu.Unlock()
		if n >= 5 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("writer blocked", n)
		}
		time.Sleep(time.Millisecond)
	}
	_ = s.Close()
	_ = s.Close()
	if err := s.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(r.sent) != 5 || r.sent[1].Keysym != 'A' || r.sent[3].Keysym != 0x01004e2d || r.sent[4].Down {
		t.Fatal("stale or incorrect input", r.sent)
	}
}

func TestFullQueueInterruptsBlockedDriver(t *testing.T) {
	r := newRecordingDriver()
	s := Start(t.Context(), r, remote.NewPolicy(nil), false, nil)
	s.Send(remote.Input{Kind: remote.Key})
	<-r.started
	for range 257 {
		s.Send(remote.Input{Kind: remote.Key})
	}
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("close did not interrupt both workers")
	}
	if err := s.Wait(); err == nil || errors.Is(err, context.Canceled) {
		t.Fatal("missing failure")
	}
	if s.Send(remote.Input{Kind: remote.Key}) || !s.Policy().State().Closed {
		t.Fatal("input after close")
	}
}

func TestViewOnlyAndParentCancellation(t *testing.T) {
	r := newRecordingDriver()
	p := remote.NewPolicy(nil)
	p.SetGrants(remote.Grants{Copy: true, Paste: true})
	p.EnableClipboard(true)
	ctx, cancel := context.WithCancel(t.Context())
	s := Start(ctx, r, p, true, nil)
	for _, kind := range []remote.InputKind{remote.Pointer, remote.Key, remote.Clipboard, remote.Resize, remote.Text} {
		if s.Send(remote.Input{Kind: kind, Text: "text"}) {
			t.Fatal("read-only input", kind)
		}
	}
	s.Display().SetClipboard("private")
	cancel()
	if err := s.Wait(); err != nil || s.Display().Clipboard() != "" {
		t.Fatal(err)
	}
}

func TestMotionBurstPreservesDragEndpointsAndWheel(t *testing.T) {
	r := newRecordingDriver()
	s := Start(t.Context(), r, remote.NewPolicy(nil), false, nil)
	defer s.Close()
	press := remote.Input{Kind: remote.Pointer, X: 19, Y: 11, Buttons: 1}
	release := remote.Input{Kind: remote.Pointer, X: 7001, Y: 12}
	s.Send(remote.Input{Kind: remote.Key, Keysym: 'x'})
	<-r.started
	s.Send(press)
	for x := 20; x <= 7000; x++ {
		if !s.Send(remote.Input{Kind: remote.Pointer, X: x, Y: 12, Buttons: 1}) {
			t.Fatal("movement overflow", x)
		}
	}
	events := []remote.Input{
		release,
		{Kind: remote.Pointer, X: 29, Y: 13, Buttons: 8},
		{Kind: remote.Pointer, X: 29, Y: 13},
		{Kind: remote.Key, Keysym: 'y', Down: true},
		{Kind: remote.Release},
	}
	for _, e := range events {
		if !s.Send(e) {
			t.Fatal("lost transition", e)
		}
	}
	close(r.block)
	waitSent(t, r, 3+len(events))
	s.Close()
	if err := s.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(r.sent) != 3+len(events) || r.sent[1] != press || r.sent[2].X != 7000 || r.sent[2].Buttons != 1 {
		t.Fatal("wrong drag", len(r.sent))
	}
	for i, e := range events {
		if r.sent[i+3] != e {
			t.Fatal("wrong event", i, r.sent[i+3])
		}
	}
}

func waitSent(t *testing.T, r *recordingDriver, n int) {
	t.Helper()
	for until := time.Now().Add(time.Second); ; {
		r.mu.Lock()
		count := len(r.sent)
		r.mu.Unlock()
		if count >= n {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("wrote %d, expected %d", count, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestInvalidateReleaseAndClipboardDuringPause(t *testing.T) {
	r := newRecordingDriver()
	p := remote.NewPolicy(nil)
	p.SetGrants(remote.Grants{Paste: true})
	p.EnableClipboard(true)
	s := Start(t.Context(), r, p, false, nil)
	defer s.Close()
	s.Send(remote.Input{Kind: remote.Key, Keysym: 'a', Down: true})
	<-r.started
	s.Send(remote.Input{Kind: remote.Clipboard, Text: "stale"})
	s.Send(remote.Input{Kind: remote.Release})
	p.Pause(true)
	p.Pause(false)
	next := remote.Input{Kind: remote.Pointer, X: 32}
	s.Send(next)
	close(r.block)
	waitSent(t, r, 3)
	s.Close()
	if err := s.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(r.sent) != 3 || r.sent[1].Kind != remote.Release || r.sent[2] != next {
		t.Fatal("held input or stale clipboard", r.sent)
	}
	if s.input.count != 0 || s.input.textBytes != 0 {
		t.Fatal("stale data in closed queue")
	}
}

func TestQueuedClipboardBound(t *testing.T) {
	r := newRecordingDriver()
	p := remote.NewPolicy(nil)
	p.SetGrants(remote.Grants{Paste: true})
	p.EnableClipboard(true)
	s := Start(t.Context(), r, p, false, nil)
	defer s.Close()
	s.Send(remote.Input{Kind: remote.Key})
	<-r.started
	data := remote.Input{Kind: remote.Clipboard, Text: strings.Repeat("a", 1<<20)}
	if !s.Send(data) || !s.Send(data) || s.Send(data) {
		t.Fatal("incorrect clipboard budget")
	}
	if !errors.Is(s.Wait(), errInputOverflow) {
		t.Fatal("missing overflow result")
	}
	for _, q := range s.input.items {
		if q.event.Text != "" {
			t.Fatal("clipboard retained")
		}
	}
}
