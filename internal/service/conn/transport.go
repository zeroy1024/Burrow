package conn

import (
	"context"
	"net"
	"sync"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
)

// TransportKindDirect is the built-in root transport using the host network stack.
const TransportKindDirect = "direct"

// TransportMeta describes static routing and gating capabilities of a
// registered transport driver.
type TransportMeta struct {
	Kind string
	// RootOnly marks drivers that own the underlying host socket / userspace
	// netstack (direct, wireguard, easytier, zerotier, tailscale) and therefore
	// must occupy hop 0 with no upstream dialer.
	RootOnly bool
	// ExtensionID is empty for built-in core transports (direct, ssh, socks5)
	// and non-empty for optional extensions gated by user preferences.
	ExtensionID string
}

// TransportChainStep carries the full scoped route context into a driver so
// Scope isolation, gatewayScope, configKey reuse, NeedsAuth status reporting,
// and Probe diagnostics stay intact across all transport kinds.
type TransportChainStep struct {
	Service      *Service
	Scope        Scope
	Hop          profile.GatewayHop
	Index        int
	RoutePrefix  []profile.GatewayHop
	SSHStep      *sshDialStep
	SSHSteps     []sshDialStep
	GatewayScope string
	PromptObs    func(bool, errcode.Text)
	HopProgress  func(index int, done bool)
	Probe        bool
}

// TransportLease represents an acquired dialer and its cleanup lease.
// Dial is always non-nil on a successful AcquireTransport or dialGatewayChain.
type TransportLease struct {
	Dial    DialFunc
	Release func()
	Direct  bool
	Detail  errcode.Text
}

// TransportDriver is the uniform peer interface implemented by every transport
// kind (direct, wireguard, tailscale, easytier, zerotier, ssh, socks5, and
// future protocols).
type TransportDriver interface {
	Meta() TransportMeta
	Chain(ctx context.Context, step TransportChainStep, upstream DialFunc) (TransportLease, error)
}

func (s *Service) registerDefaultTransports(opts Options) {
	s.transports = make(map[string]TransportDriver, 8)
	s.RegisterTransport(directTransportDriver{})
	s.RegisterTransport(sshTransportDriver{})
	s.RegisterTransport(socks5TransportDriver{})
	for _, kind := range []string{"wireguard", "easytier", "zerotier", "tailscale"} {
		s.RegisterTransport(overlayTransportDriver{kind: kind, extensionID: kind})
	}
	for _, driver := range opts.Transports {
		if driver != nil {
			s.RegisterTransport(driver)
		}
	}
}

// RegisterTransport installs or replaces a transport driver in Service's
// uniform peer registry. Call during initialization or tests before dialing.
func (s *Service) RegisterTransport(driver TransportDriver) {
	if driver == nil {
		return
	}
	kind := driver.Meta().Kind
	if kind == "" {
		return
	}
	s.mu.Lock()
	if s.transports == nil {
		s.transports = make(map[string]TransportDriver)
	}
	s.transports[kind] = driver
	s.mu.Unlock()
}

// TransportDriver looks up a registered transport driver by kind.
func (s *Service) TransportDriver(kind string) (TransportDriver, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	driver, ok := s.transports[kind]
	return driver, ok
}

// AcquireTransport resolves and acquires a unified dialer lease for route.
// An empty route uses the registered "direct" transport and returns a non-nil
// Dial with Direct=true.
func (s *Service) AcquireTransport(
	ctx context.Context,
	scope Scope,
	route []profile.GatewayHop,
	gatewayScope string,
) (TransportLease, error) {
	scope = normalizeScope(scope)
	if err := s.checkOpen(); err != nil {
		return TransportLease{}, err
	}
	route = profile.CloneGatewayHops(route)
	if err := profile.ValidateRoute(route); err != nil {
		return TransportLease{}, err
	}
	dialCtx, cancelDial := context.WithCancel(ctx)
	stopLink := context.AfterFunc(s.ctx, cancelDial)
	defer stopLink()
	defer cancelDial()

	plan, err := s.captureRoutePlan(dialCtx, route, gatewayScope)
	if err != nil {
		return TransportLease{}, err
	}
	lease, err := s.dialGatewayChain(dialCtx, scope, plan)
	if err != nil {
		return TransportLease{}, err
	}
	untrack, ok := s.trackStandaloneRoute(scope, plan.route, plan.steps)
	if !ok {
		lease.Release()
		return TransportLease{}, ErrServiceClosed
	}
	chainRelease := lease.Release
	lease.Release = sync.OnceFunc(func() {
		chainRelease()
		untrack()
	})
	return lease, nil
}

// CloseTransportKind closes all active pooled overlay tunnels of the given kind
// (for example when a user disables an extension) without disturbing sibling
// transport kinds.
func (s *Service) CloseTransportKind(kind string) {
	if s == nil || kind == "" {
		return
	}
	s.gatewayPool.closeOverlayKind(kind)
}

// directAwareDial returns nil for pure direct routes when no custom test base
// dialer is configured, preserving direct TCP socket RTT detection in sshclient
// and active-mode checks in fileclient.
func (s *Service) directAwareDial(lease TransportLease) DialFunc {
	if lease.Direct && !s.customBaseDial {
		return nil
	}
	return lease.Dial
}

type directTransportDriver struct{}

func (directTransportDriver) Meta() TransportMeta {
	return TransportMeta{Kind: TransportKindDirect, RootOnly: true}
}

func (directTransportDriver) Chain(_ context.Context, step TransportChainStep, _ DialFunc) (TransportLease, error) {
	return TransportLease{
		Dial:   step.Service.baseDial,
		Direct: true,
	}, nil
}

type sshTransportDriver struct{}

func (sshTransportDriver) Meta() TransportMeta {
	return TransportMeta{Kind: "ssh", RootOnly: false}
}

func (sshTransportDriver) Chain(ctx context.Context, step TransportChainStep, upstream DialFunc) (TransportLease, error) {
	s := step.Service
	key := gatewayRuntimeKey(step.RoutePrefix, step.SSHSteps, step.GatewayScope)
	if step.HopProgress != nil {
		step.HopProgress(step.Index, false)
	}
	hopUpstream := upstream
	if step.Index == 0 && !s.customBaseDial {
		hopUpstream = nil
	}
	connection, stop, err := s.gatewayPool.acquireSSH(ctx, key, step.Hop.ID, func(lifetime context.Context) (*sshclient.Connection, error) {
		if step.PromptObs != nil {
			lifetime = context.WithValue(lifetime, promptObserverKey{}, step.PromptObs)
		}
		return s.openSSHStep(lifetime, step.Scope, *step.SSHStep, hopUpstream, sshSecretsOverride{}, nil)
	})
	if err != nil {
		return TransportLease{}, errcode.Errorf("messageGateway", step.Hop.Name, err)
	}
	if step.HopProgress != nil {
		step.HopProgress(step.Index, true)
	}
	return TransportLease{
		Dial:    connection.DialContext,
		Release: stop,
	}, nil
}

type socks5TransportDriver struct{}

func (socks5TransportDriver) Meta() TransportMeta {
	return TransportMeta{Kind: "socks5", RootOnly: false}
}

func (socks5TransportDriver) Chain(_ context.Context, step TransportChainStep, upstream DialFunc) (TransportLease, error) {
	s := step.Service
	var dial DialFunc
	if step.HopProgress != nil {
		dial = s.gatewayTestSOCKSDialer(step.Scope, step.Hop, upstream, step.Index, step.HopProgress)
	} else {
		dial = s.socksGatewayDialer(step.Scope, step.Hop, upstream)
	}
	return TransportLease{Dial: dial}, nil
}

type overlayTransportDriver struct {
	kind        string
	extensionID string
}

func (d overlayTransportDriver) Meta() TransportMeta {
	return TransportMeta{Kind: d.kind, RootOnly: true, ExtensionID: d.extensionID}
}

func (d overlayTransportDriver) Chain(ctx context.Context, step TransportChainStep, _ DialFunc) (TransportLease, error) {
	s := step.Service
	if step.HopProgress != nil {
		step.HopProgress(step.Index, false)
	}
	lease, err := s.acquireOverlay(ctx, step.Hop, step.Probe || step.HopProgress != nil)
	if err != nil {
		return TransportLease{}, errcode.Errorf("messageGateway", step.Hop.Name, err)
	}
	if step.HopProgress != nil {
		step.HopProgress(step.Index, true)
	}
	return TransportLease{
		Dial:    lease.dial,
		Release: lease.release,
		Detail:  lease.detail,
	}, nil
}

// Keep unused net import avoided if refactored; DialFunc references net.Conn via types.go.
var _ func(context.Context, string, string) (net.Conn, error) = DialFunc(nil)
