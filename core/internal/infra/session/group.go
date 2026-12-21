package session

import (
	"context"
	"errors"
	"iter"
	"net/netip"
	"slices"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
)

// Group owns an authenticated transport and serializes channel-opening requests.
// Its zero value is ready for use. The caller serializes group access, request
// completion, and cancellation on one owner (for example, an event loop).
type Group struct {
	transport  *transport
	lifetime   context.Context
	generation int
	dial       *Dial
	queue      []*Request
	opening    *Request
}

type transport struct {
	conn     *sshclient.Connection
	ctx      context.Context
	services *ShellServices
}

func (g *Group) Connection() *sshclient.Connection {
	if g.transport == nil {
		return nil
	}
	return g.transport.conn
}
func (g *Group) Lifetime() context.Context { return g.lifetime }
func (g *Group) Generation() int           { return g.generation }
func (g *Group) Connecting() bool          { return g.dial != nil }
func (g *Group) Opening() *Request         { return g.opening }
func (g *Group) QueueLength() int          { return len(g.queue) }

// Waiting yields the contexts currently waiting for shared authentication.
func (g *Group) Waiting() iter.Seq[context.Context] {
	return func(yield func(context.Context) bool) {
		if g.dial != nil {
			for _, r := range g.dial.waiters {
				if !yield(r.Context) {
					return
				}
			}
		}
	}
}

// Request reserves one turn to start a channel. Ready and Failed run on the owner.
type Request struct {
	Context context.Context
	Ready   func(*sshclient.Connection)
	Failed  func(error)

	group     *Group
	transport *transport
	release   func()
}

// Acquire reuses the current connection or joins a dial. The first waiter
// receives the Dial and must run it on a worker. A request is submitted once.
func (g *Group) Acquire(parent context.Context, r *Request) *Dial {
	if r.Context.Err() != nil {
		return nil
	}
	r.group = g
	if g.transport != nil {
		err := g.reserve(r, g.transport)
		if err == nil {
			g.next()
			return nil
		}
		if !errors.Is(err, sshclient.ErrClosed) {
			r.Failed(err)
			return nil
		}
		g.transport = nil
	}
	if g.dial != nil && g.dial.ctx.Err() == nil {
		g.dial.waiters = append(g.dial.waiters, r)
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	g.generation++
	g.lifetime = ctx
	g.dial = &Dial{group: g, ctx: ctx, cancel: cancel, waiters: []*Request{r}}
	return g.dial
}

func (g *Group) reserve(r *Request, t *transport) error {
	release, err := t.conn.Retain()
	if err != nil {
		return err
	}
	r.release, r.transport = release, t
	g.queue = append(g.queue, r)
	return nil
}

func (g *Group) next() {
	if g.opening != nil {
		return
	}
	for len(g.queue) > 0 {
		r := g.queue[0]
		g.queue[0] = nil
		g.queue = g.queue[1:]
		if r.Context.Err() != nil {
			r.releaseLease()
			continue
		}
		g.opening = r
		r.Ready(r.transport.conn)
		return
	}
}

func (r *Request) releaseLease() {
	if r.release != nil {
		r.release()
		r.release = nil
	}
}

// Complete releases the setup reservation and lets the next consumer open a
// channel. An established channel has its own independent sshclient lease.
func (r *Request) Complete() {
	if r == nil || r.group == nil {
		return
	}
	r.releaseLease()
	if g := r.group; g.opening == r {
		g.opening = nil
		g.next()
	}
}

// Cancel withdraws the request after its context is canceled. An in-flight
// opener keeps its turn until Complete, even if its consumer has disappeared.
func (r *Request) Cancel() {
	if r == nil || r.group == nil {
		return
	}
	r.releaseLease()
	g := r.group
	if d := g.dial; d != nil {
		if i := slices.Index(d.waiters, r); i >= 0 {
			d.waiters = slices.Delete(d.waiters, i, i+1)
			if len(d.waiters) == 0 {
				d.cancel()
			}
		}
	}
	if i := slices.Index(g.queue, r); i >= 0 {
		g.queue = slices.Delete(g.queue, i, i+1)
	}
}

// Dial is one generation of authentication, shared by its waiters.
type Dial struct {
	group   *Group
	ctx     context.Context
	cancel  context.CancelFunc
	waiters []*Request
}

// Run dials and waits on a worker. post schedules callbacks in order on the
// group's owner. A late completion can never replace a newer transport.
func (d *Dial) Run(connect func(context.Context) (*sshclient.Connection, error), post func(func())) {
	conn, err := connect(d.ctx)
	post(func() { d.publish(conn, err) })
	if conn != nil {
		conn.Wait()
		d.cancel()
		post(func() {
			if d.group.Connection() == conn {
				d.group.transport = nil
			}
		})
	}
}

func (d *Dial) publish(conn *sshclient.Connection, err error) {
	g := d.group
	waiters := d.waiters
	d.waiters = nil
	if g.dial == d {
		g.dial = nil
	}
	if canceled := d.ctx.Err(); canceled != nil {
		err = canceled
	}
	var guard func()
	if err == nil {
		// Reserve the transport until every live waiter has its own lease.
		guard, err = conn.Retain()
	}
	if err != nil {
		d.cancel()
		if conn != nil {
			conn.Close()
		}
		for _, r := range waiters {
			if r.Context.Err() == nil {
				r.Failed(err)
			}
		}
		return
	}
	defer guard()
	g.transport = &transport{conn: conn, ctx: d.ctx}
	for _, r := range waiters {
		if r.Context.Err() == nil {
			if err := g.reserve(r, g.transport); err != nil {
				r.Failed(err)
			}
		}
	}
	g.next()
}

const (
	sampleInterval = 2 * time.Second
	sampleTimeout  = 5 * time.Second
	MonitorGap     = sampleInterval + sampleTimeout
)

// Monitor samples on a worker until the last shell or transport closes.
// publish receives the wall-clock sample time, including gaps across sleep.
func (s *ShellServices) Monitor(sampler hostinfo.Sampler, publish func(time.Time, hostinfo.Metrics, error)) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var last time.Time
	for s.ctx.Err() == nil {
		select {
		case <-s.ctx.Done():
			return
		case <-s.Connection().Done():
			return
		case <-timer.C:
		}
		started := time.Now().Round(0)
		metrics, err := s.sample(sampler)
		if s.ctx.Err() != nil {
			return
		}
		at := time.Now().Round(0)
		if err == nil {
			if at.Before(started) || at.Sub(started) > sampleTimeout {
				sampler.Reset()
				timer.Reset(0)
				continue
			}
			if !last.IsZero() && (at.Before(last) || at.Sub(last) > MonitorGap) {
				metrics.CPU, metrics.Down, metrics.Up, metrics.Top = nil, nil, nil, nil
			}
			last = at
		}
		publish(at, metrics, err)
		if errors.Is(err, hostinfo.ErrUnsupported) {
			return
		}
		timer.Reset(sampleInterval)
	}
}

func (s *ShellServices) sample(sampler hostinfo.Sampler) (hostinfo.Metrics, error) {
	release, err := s.Connection().Retain()
	if err != nil {
		return hostinfo.Metrics{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(s.ctx, sampleTimeout)
	defer cancel()
	return sampler.Sample(ctx)
}

// ShellServices is shared by live shells on one authenticated transport.
// The final shell closes its listeners even if SFTP still holds the transport.
type ShellServices struct {
	transport *transport
	ctx       context.Context
	cancel    context.CancelFunc
	users     int
	forwards  map[*Forward]struct{}
}

func (t *transport) holdShell() *ShellServices {
	if t.services == nil {
		ctx, cancel := context.WithCancel(t.ctx)
		t.services = &ShellServices{transport: t, ctx: ctx, cancel: cancel, forwards: make(map[*Forward]struct{})}
	}
	t.services.users++
	return t.services
}

func (s *ShellServices) Context() context.Context          { return s.ctx }
func (s *ShellServices) Connection() *sshclient.Connection { return s.transport.conn }

func (s *ShellServices) release() {
	s.users--
	if s.users == 0 {
		s.cancel()
		for forward := range s.forwards {
			forward.Close()
		}
		s.transport.services = nil
	}
}

type Forward struct {
	owner    *ShellServices
	listener *sshclient.ForwardListener
	ctx      context.Context
	cancel   context.CancelFunc
}

// Listen starts one TCP forward, or a SOCKS proxy when target is empty.
// Call Listen and Close on the owner; Wait may block on a worker.
func (s *ShellServices) Listen(bind netip.AddrPort, target string, onError func(error)) (*Forward, error) {
	ctx, cancel := context.WithCancel(s.ctx)
	listener, err := s.Connection().ListenForward(ctx, bind, target, onError)
	if err != nil {
		cancel()
		return nil, err
	}
	f := &Forward{owner: s, listener: listener, ctx: ctx, cancel: cancel}
	s.forwards[f] = struct{}{}
	return f, nil
}

func (f *Forward) Context() context.Context { return f.ctx }
func (f *Forward) Wait() error              { return f.listener.Wait() }
func (f *Forward) Traffic() *sshclient.ForwardTraffic {
	return f.listener.Traffic()
}

func (f *Forward) Close() {
	delete(f.owner.forwards, f)
	f.cancel()
	f.listener.Close()
}

// Shell owns a single PTY channel, independently of any terminal view.
// Open runs on a worker; Close and the ready callback run on the group's owner.
type Shell struct {
	Request  Request
	cancel   context.CancelFunc
	stream   *sshclient.Conn
	services *ShellServices
}

func NewShell(parent context.Context) *Shell {
	ctx, cancel := context.WithCancel(parent)
	return &Shell{Request: Request{Context: ctx}, cancel: cancel}
}

func (s *Shell) Context() context.Context { return s.Request.Context }
func (s *Shell) Stream() *sshclient.Conn  { return s.stream }
func (s *Shell) Services() *ShellServices { return s.services }

// Close withdraws a pending open or closes only this shell's channel.
func (s *Shell) Close() {
	s.EndServices()
	s.cancel()
	s.Request.Cancel()
	if s.stream != nil {
		s.stream.Close()
	}
}

// EndServices drops this shell's interest in monitoring and forwarding.
func (s *Shell) EndServices() {
	if s.services != nil {
		s.services.release()
		s.services = nil
	}
}

func (s *Shell) Open(connection *sshclient.Connection, opts sshclient.ShellOptions,
	post func(func()), ready func(),
) {
	parent := s.Context()
	ctx, cancel := context.WithCancel(parent)
	setup, endSetup := context.WithTimeout(ctx, 2*time.Minute)
	defer endSetup()
	stop := context.AfterFunc(setup, cancel)
	defer stop()
	var channel *sshclient.Conn
	var err error
	for {
		if err = connection.WaitChannelReady(setup); err != nil {
			break
		}
		channel, err = connection.OpenShell(ctx, opts)
		if !errors.Is(err, sshclient.ErrChannelPending) {
			break
		}
	}
	if err != nil {
		if reason := setup.Err(); reason != nil {
			err = reason
		}
		cancel()
		post(func() {
			s.Request.Complete()
			if parent.Err() == nil {
				s.Request.Failed(err)
			}
		})
		return
	}
	var notified atomic.Bool
	// Attach the reader before waiting for a potentially large initial echo.
	post(func() {
		s.Request.Complete()
		if ctx.Err() != nil || parent.Err() != nil {
			channel.Close()
			if parent.Err() == nil && notified.CompareAndSwap(false, true) && s.Request.Failed != nil {
				reason := setup.Err()
				if reason == nil {
					reason = ctx.Err()
				}
				s.Request.Failed(reason)
			}
			return
		}
		s.stream = channel
		s.services = s.Request.transport.holdShell()
		ready()
	})
	select {
	case <-channel.InitializationDone():
	case <-setup.Done():
	}
	stopped := stop()
	setupErr := setup.Err()
	endSetup()
	if !stopped && setupErr == nil {
		setupErr = context.DeadlineExceeded
	}
	if setupErr != nil {
		cancel()
		if parent.Err() == nil && notified.CompareAndSwap(false, true) {
			if opts.OnError != nil {
				opts.OnError(setupErr)
			} else if s.Request.Failed != nil {
				post(func() {
					if parent.Err() == nil {
						s.Request.Failed(setupErr)
					}
				})
			}
		}
	}
	channel.Wait()
	post(func() {
		cancel()
		s.EndServices()
	})
}
