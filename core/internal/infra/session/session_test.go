package session_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"

	"golang.org/x/crypto/ssh"
)

func sessionTestServer(t *testing.T) sshclient.Config {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		server, channels, requests, err := ssh.NewServerConn(raw, config)
		if err != nil {
			return
		}
		defer server.Close()
		var wg sync.WaitGroup
		wg.Go(func() { ssh.DiscardRequests(requests) })
		for incoming := range channels {
			wg.Go(func() {
				ch, reqs, err := incoming.Accept()
				if err != nil {
					return
				}
				defer ch.Close()
				var chWG sync.WaitGroup
				chWG.Go(func() { io.Copy(ch, ch) })
				for req := range reqs {
					req.Reply(req.Type == "pty-req" || req.Type == "shell", nil)
				}
				chWG.Wait()
			})
		}
		wg.Wait()
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	host, portStr, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return sshclient.Config{
		Host: host, Port: port, User: "tester", Auth: "password",
		HostKey: ssh.FixedHostKey(signer.PublicKey()),
	}
}

func runOwnerLoop(ctx context.Context) (post func(func()), drain func()) {
	ch := make(chan func(), 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case fn := <-ch:
				fn()
			}
		}
	}()
	post = func(fn func()) {
		select {
		case ch <- fn:
		case <-ctx.Done():
		}
	}
	drain = func() {
		<-done
	}
	return post, drain
}

func TestGroupAcquireDialSerializesAndReusesTransport(t *testing.T) {
	cfg := sessionTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	loopCtx, stopLoop := context.WithCancel(ctx)
	post, drain := runOwnerLoop(loopCtx)
	defer func() {
		stopLoop()
		drain()
	}()

	var g session.Group
	if g.Connection() != nil || g.Connecting() {
		t.Fatal("zero Group should have no connection and not be connecting")
	}

	req1Ready := make(chan *sshclient.Connection, 1)
	req2Ready := make(chan *sshclient.Connection, 1)

	var dial *session.Dial
	r1 := &session.Request{
		Context: ctx,
		Ready:   func(c *sshclient.Connection) { req1Ready <- c },
		Failed:  func(err error) { t.Errorf("req1 failed: %v", err) },
	}
	r2 := &session.Request{
		Context: ctx,
		Ready:   func(c *sshclient.Connection) { req2Ready <- c },
		Failed:  func(err error) { t.Errorf("req2 failed: %v", err) },
	}

	readyDial := make(chan *session.Dial, 1)
	post(func() {
		d1 := g.Acquire(ctx, r1)
		if d1 == nil {
			t.Error("first Acquire should return Dial")
		}
		if d2 := g.Acquire(ctx, r2); d2 != nil {
			t.Error("second Acquire during dial should return nil")
		}
		if !g.Connecting() || g.Generation() != 1 {
			t.Errorf("unexpected group state: connecting=%v gen=%d", g.Connecting(), g.Generation())
		}
		count := 0
		for range g.Waiting() {
			count++
		}
		if count != 2 {
			t.Errorf("waiting count = %d, want 2", count)
		}
		readyDial <- d1
	})
	dial = <-readyDial

	dialDone := make(chan struct{})
	go func() {
		defer close(dialDone)
		dial.Run(func(c context.Context) (*sshclient.Connection, error) {
			return sshclient.Dial(c, cfg)
		}, post)
	}()

	c1 := <-req1Ready
	select {
	case <-req2Ready:
		t.Fatal("req2 should wait until req1 completes")
	case <-time.After(30 * time.Millisecond):
	}

	post(func() { r1.Complete() })
	c2 := <-req2Ready
	if c1 != c2 {
		t.Fatal("expected both requests to share the same Connection")
	}

	// Hold a lease via Retain while completing r2, then test Shell + ShellServices.
	rel, err := c1.Retain()
	if err != nil {
		t.Fatal(err)
	}
	post(func() { r2.Complete() })

	sh := session.NewShell(ctx)
	var shellDial *session.Dial
	gotShellDial := make(chan *session.Dial, 1)
	shReady := make(chan struct{})
	sh.Request.Ready = func(conn *sshclient.Connection) {
		go sh.Open(conn, sshclient.ShellOptions{Columns: 80, Rows: 24}, post, func() {
			close(shReady)
		})
	}
	sh.Request.Failed = func(err error) { t.Errorf("shell failed: %v", err) }

	post(func() {
		gotShellDial <- g.Acquire(ctx, &sh.Request)
	})
	shellDial = <-gotShellDial
	if shellDial != nil {
		t.Fatal("Acquire on active transport should not start a new Dial")
	}
	<-shReady

	// Listen a forward on ShellServices, then close shell and verify forward shuts down.
	probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	bindAddr := probe.Addr().(*net.TCPAddr).AddrPort()
	probe.Close()

	svcReady := make(chan *session.Forward, 1)
	post(func() {
		fwd, err := sh.Services().Listen(bindAddr, "example.com:80", nil)
		if err != nil {
			t.Errorf("Services.Listen: %v", err)
		}
		svcReady <- fwd
	})
	fwd := <-svcReady
	rel()

	post(func() { sh.Close() })
	if fwd != nil {
		if err := fwd.Wait(); err != nil {
			t.Fatalf("forward.Wait: %v", err)
		}
	}
	<-dialDone
}

func TestGroupDialFailureAndCancelWaiters(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(ctx)
	post, drain := runOwnerLoop(loopCtx)
	defer func() {
		stopLoop()
		drain()
	}()

	var g session.Group
	failed := make(chan error, 1)
	r1 := &session.Request{
		Context: ctx,
		Ready:   func(*sshclient.Connection) { t.Error("unexpected Ready") },
		Failed:  func(err error) { failed <- err },
	}
	c2Ctx, cancelR2 := context.WithCancel(ctx)
	r2 := &session.Request{
		Context: c2Ctx,
		Ready:   func(*sshclient.Connection) { t.Error("unexpected Ready on canceled r2") },
		Failed:  func(err error) { t.Errorf("canceled r2 should not call Failed: %v", err) },
	}

	dialCh := make(chan *session.Dial, 1)
	post(func() {
		d := g.Acquire(ctx, r1)
		g.Acquire(ctx, r2)
		cancelR2()
		r2.Cancel()
		dialCh <- d
	})
	d := <-dialCh

	wantErr := errors.New("dial boom")
	d.Run(func(context.Context) (*sshclient.Connection, error) {
		return nil, wantErr
	}, post)

	if err := <-failed; !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}

type fakeSampler struct {
	mu      sync.Mutex
	calls   int
	resets  int
	results []struct {
		m   hostinfo.Metrics
		err error
		lag time.Duration
	}
}

func (f *fakeSampler) Sample(ctx context.Context) (hostinfo.Metrics, error) {
	f.mu.Lock()
	idx := f.calls
	f.calls++
	if idx >= len(f.results) {
		f.mu.Unlock()
		return hostinfo.Metrics{}, hostinfo.ErrUnsupported
	}
	res := f.results[idx]
	f.mu.Unlock()
	if res.lag > 0 {
		select {
		case <-time.After(res.lag):
		case <-ctx.Done():
			return hostinfo.Metrics{}, ctx.Err()
		}
	}
	return res.m, res.err
}

func (f *fakeSampler) Reset() {
	f.mu.Lock()
	f.resets++
	f.mu.Unlock()
}

func (f *fakeSampler) Disk(context.Context, string) (hostinfo.Usage, error) {
	return hostinfo.Usage{}, nil
}

func TestShellServicesMonitorStopsOnUnsupported(t *testing.T) {
	cfg := sessionTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(ctx)
	post, drain := runOwnerLoop(loopCtx)
	defer func() {
		stopLoop()
		drain()
	}()

	var g session.Group
	sh := session.NewShell(ctx)
	shReady := make(chan struct{})
	sh.Request.Ready = func(conn *sshclient.Connection) {
		go sh.Open(conn, sshclient.ShellOptions{Columns: 80, Rows: 24}, post, func() {
			close(shReady)
		})
	}
	sh.Request.Failed = func(err error) { t.Errorf("shell failed: %v", err) }

	dialCh := make(chan *session.Dial, 1)
	post(func() { dialCh <- g.Acquire(ctx, &sh.Request) })
	d := <-dialCh
	go d.Run(func(c context.Context) (*sshclient.Connection, error) { return sshclient.Dial(c, cfg) }, post)
	<-shReady

	var svcs *session.ShellServices
	gotSvcs := make(chan *session.ShellServices, 1)
	post(func() { gotSvcs <- sh.Services() })
	svcs = <-gotSvcs

	cpu := 42.0
	sampler := &fakeSampler{
		results: []struct {
			m   hostinfo.Metrics
			err error
			lag time.Duration
		}{
			{m: hostinfo.Metrics{CPU: &cpu}},
			{err: hostinfo.ErrUnsupported},
		},
	}

	var published atomic.Int32
	var gotCPU atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		svcs.Monitor(sampler, func(_ time.Time, m hostinfo.Metrics, err error) {
			n := published.Add(1)
			if n == 1 && err == nil && m.CPU != nil && *m.CPU == 42.0 {
				gotCPU.Store(true)
			}
		})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Monitor did not stop on ErrUnsupported")
	}
	if !gotCPU.Load() || published.Load() != 2 {
		t.Fatalf("Monitor published=%d gotCPU=%v", published.Load(), gotCPU.Load())
	}
	post(func() { sh.Close() })
}
