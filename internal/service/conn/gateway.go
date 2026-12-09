package conn

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	"golang.org/x/net/proxy"
)

type sshGatewayEntry struct {
	key       string
	gatewayID string
	ready     chan struct{}
	cancel    context.CancelFunc
	conn      *sshclient.Connection
	guard     func()
	err       error
	refs      int
}

type wgGatewayEntry struct {
	identity    string
	gatewayID   string
	configKey   string
	ready, done chan struct{}
	cancel      context.CancelFunc
	tunnel      WGTunnel
	err         error
	refs        int
	closing     bool
}

// gatewayPool owns shared SSH jump-host transports and userspace WireGuard
// tunnels across scopes. Its mutex protects only registry/lease state and is
// never held during network I/O or external callbacks.
type gatewayPool struct {
	parent  context.Context
	onDirty func()

	mu        sync.Mutex
	closed    bool
	workers   sync.WaitGroup
	entries   map[string]*sshGatewayEntry
	wireguard map[string]*wgGatewayEntry
	uses      map[string]int
	keyUses   map[string]int
}

func newGatewayPool(parent context.Context, onDirty func()) *gatewayPool {
	return &gatewayPool{
		parent:    parent,
		onDirty:   onDirty,
		entries:   make(map[string]*sshGatewayEntry),
		wireguard: make(map[string]*wgGatewayEntry),
		uses:      make(map[string]int),
		keyUses:   make(map[string]int),
	}
}

func (p *gatewayPool) notifyDirty() {
	if p.onDirty != nil {
		p.onDirty()
	}
}

func (p *gatewayPool) retainRoute(route []profile.GatewayHop) func() {
	if len(route) == 0 {
		return func() {}
	}
	p.mu.Lock()
	for _, hop := range route {
		p.uses[hop.ID]++
		if hop.SSH != nil && hop.SSH.KeyID != "" {
			p.keyUses[hop.SSH.KeyID]++
		}
	}
	p.mu.Unlock()
	p.notifyDirty()
	return sync.OnceFunc(func() {
		p.mu.Lock()
		for _, hop := range route {
			if p.uses[hop.ID]--; p.uses[hop.ID] <= 0 {
				delete(p.uses, hop.ID)
			}
			if hop.SSH != nil && hop.SSH.KeyID != "" {
				if p.keyUses[hop.SSH.KeyID]--; p.keyUses[hop.SSH.KeyID] <= 0 {
					delete(p.keyUses, hop.SSH.KeyID)
				}
			}
		}
		p.mu.Unlock()
		p.notifyDirty()
	})
}

func (p *gatewayPool) acquireSSH(
	ctx context.Context,
	key, gatewayID string,
	build func(context.Context) (*sshclient.Connection, error),
) (*sshclient.Connection, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	if p.closed || p.parent.Err() != nil {
		p.mu.Unlock()
		return nil, nil, ErrServiceClosed
	}
	entry := p.entries[key]
	if entry != nil && entry.conn != nil {
		select {
		case <-entry.conn.Done():
			entry = nil
		default:
		}
	}
	spawned := false
	if entry == nil {
		lifetime, cancel := context.WithCancel(p.parent)
		entry = &sshGatewayEntry{
			key:       key,
			gatewayID: gatewayID,
			ready:     make(chan struct{}),
			cancel:    cancel,
		}
		p.entries[key] = entry
		current := entry
		p.workers.Add(1)
		spawned = true
		go func() {
			defer p.workers.Done()
			connection, err := build(lifetime)
			var guard func()
			if err == nil {
				guard, err = connection.Retain()
			}
			p.mu.Lock()
			if err == nil && p.closed {
				err = ErrServiceClosed
			}
			current.conn, current.err, current.guard = connection, err, guard
			unused := current.refs == 0 || p.closed
			if (err != nil || unused) && p.entries[key] == current {
				delete(p.entries, key)
			}
			close(current.ready)
			p.mu.Unlock()
			p.notifyDirty()
			if err != nil || unused {
				cancel()
				if guard != nil {
					guard()
				}
				if connection != nil {
					connection.Close()
				}
			}
			if connection != nil {
				connection.Wait()
				p.mu.Lock()
				if p.entries[key] == current {
					delete(p.entries, key)
				}
				p.mu.Unlock()
				p.notifyDirty()
			}
		}()
	}
	entry.refs++
	p.mu.Unlock()
	if spawned {
		p.notifyDirty()
	}

	release := sync.OnceFunc(func() {
		p.mu.Lock()
		entry.refs--
		last, guard := entry.refs == 0, entry.guard
		if last && p.entries[key] == entry {
			delete(p.entries, key)
		}
		p.mu.Unlock()
		if last {
			entry.cancel()
			if guard != nil {
				guard()
			}
			p.notifyDirty()
		}
	})

	select {
	case <-ctx.Done():
		release()
		return nil, nil, ctx.Err()
	case <-entry.ready:
		if entry.err != nil {
			release()
			return nil, nil, entry.err
		}
		return entry.conn, release, nil
	}
}

// acquireWG shares WireGuard tunnels by client/peer identity across all scopes.
// Two UDP devices with the same identity would compete for the peer's roaming
// endpoint.
func (p *gatewayPool) acquireWG(
	ctx context.Context,
	hop profile.GatewayHop,
	open func(context.Context, wggateway.Config) (WGTunnel, error),
) (WGTunnel, func(), error) {
	if hop.WG == nil {
		return nil, nil, errcode.New("wgRouteFirst")
	}
	config := *hop.WG
	data, _ := json.Marshal(config)
	configKey, identity := sha256Hex(data), config.Identity()

	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		p.mu.Lock()
		if p.closed || p.parent.Err() != nil {
			p.mu.Unlock()
			return nil, nil, ErrServiceClosed
		}
		entry := p.wireguard[identity]
		if entry != nil && entry.tunnel != nil {
			select {
			case <-entry.tunnel.Done():
				entry.closing = true
			default:
			}
		}
		if entry != nil && entry.closing {
			done := entry.done
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-done:
				continue
			}
		}
		if entry != nil && entry.configKey != configKey {
			p.mu.Unlock()
			return nil, nil, errcode.New("wgConflictingIdentity")
		}
		spawned := false
		if entry == nil {
			lifetime, cancel := context.WithCancel(p.parent)
			entry = &wgGatewayEntry{
				identity:  identity,
				gatewayID: hop.ID,
				configKey: configKey,
				ready:     make(chan struct{}),
				done:      make(chan struct{}),
				cancel:    cancel,
			}
			p.wireguard[identity] = entry
			current := entry
			p.workers.Add(1)
			spawned = true
			go func() {
				defer p.workers.Done()
				tunnel, err := open(lifetime, config)
				p.mu.Lock()
				if err == nil && p.closed {
					err = ErrServiceClosed
				}
				current.tunnel, current.err = tunnel, err
				unused := current.refs == 0 || p.closed
				if err != nil || unused {
					current.closing = true
					if tunnel == nil && p.wireguard[identity] == current {
						delete(p.wireguard, identity)
					}
				}
				close(current.ready)
				p.mu.Unlock()
				p.notifyDirty()
				if err != nil || unused {
					cancel()
					if tunnel != nil {
						tunnel.Close()
					}
				}
				if tunnel != nil {
					<-tunnel.Done()
				}
				cancel()
				p.mu.Lock()
				current.closing = true
				if p.wireguard[identity] == current {
					delete(p.wireguard, identity)
				}
				close(current.done)
				p.mu.Unlock()
				p.notifyDirty()
			}()
		}
		entry.refs++
		p.mu.Unlock()
		if spawned {
			p.notifyDirty()
		}

		release := sync.OnceFunc(func() {
			p.mu.Lock()
			entry.refs--
			last, tunnel := entry.refs == 0, entry.tunnel
			if last {
				entry.closing = true
			}
			p.mu.Unlock()
			if last {
				entry.cancel()
				if tunnel != nil {
					tunnel.Close()
				}
				p.notifyDirty()
			}
		})

		select {
		case <-ctx.Done():
			release()
			return nil, nil, ctx.Err()
		case <-entry.ready:
			if entry.err != nil {
				release()
				return nil, nil, entry.err
			}
			return entry.tunnel, release, nil
		}
	}
}

func (p *gatewayPool) pruneDead() bool {
	p.mu.Lock()
	changed := false
	for k, entry := range p.entries {
		if entry.conn != nil {
			select {
			case <-entry.conn.Done():
				delete(p.entries, k)
				changed = true
			default:
			}
		}
	}
	for _, entry := range p.wireguard {
		if entry.tunnel != nil {
			select {
			case <-entry.tunnel.Done():
				if !entry.closing {
					entry.closing = true
					changed = true
				}
			default:
			}
		}
	}
	p.mu.Unlock()
	return changed
}

func (p *gatewayPool) closeAll() {
	type sshCloseTarget struct {
		cancel context.CancelFunc
		guard  func()
		conn   *sshclient.Connection
	}
	type wgCloseTarget struct {
		cancel context.CancelFunc
		tunnel WGTunnel
	}

	p.mu.Lock()
	p.closed = true
	sshTargets := make([]sshCloseTarget, 0, len(p.entries))
	for k, e := range p.entries {
		sshTargets = append(sshTargets, sshCloseTarget{
			cancel: e.cancel,
			guard:  e.guard,
			conn:   e.conn,
		})
		delete(p.entries, k)
	}
	wgTargets := make([]wgCloseTarget, 0, len(p.wireguard))
	for _, e := range p.wireguard {
		e.closing = true
		wgTargets = append(wgTargets, wgCloseTarget{
			cancel: e.cancel,
			tunnel: e.tunnel,
		})
	}
	clear(p.uses)
	clear(p.keyUses)
	p.mu.Unlock()

	for _, t := range sshTargets {
		t.cancel()
		if t.guard != nil {
			t.guard()
		}
		if t.conn != nil {
			t.conn.Close()
		}
	}
	for _, t := range wgTargets {
		t.cancel()
		if t.tunnel != nil {
			t.tunnel.Close()
		}
	}
	p.workers.Wait()
}

func (p *gatewayPool) snapshot() ([]GatewayPoolEntrySnapshot, map[string]int, map[string]int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	entries := make([]GatewayPoolEntrySnapshot, 0, len(p.entries)+len(p.wireguard))
	for k, e := range p.entries {
		ready := false
		select {
		case <-e.ready:
			ready = e.err == nil && e.conn != nil
		default:
		}
		entries = append(entries, GatewayPoolEntrySnapshot{
			Key:       k,
			Kind:      "ssh",
			GatewayID: e.gatewayID,
			Refs:      e.refs,
			Ready:     ready,
		})
	}
	for identity, e := range p.wireguard {
		ready := false
		select {
		case <-e.ready:
			ready = e.err == nil && e.tunnel != nil
		default:
		}
		entries = append(entries, GatewayPoolEntrySnapshot{
			Key:       e.configKey,
			Kind:      "wireguard",
			GatewayID: e.gatewayID,
			Identity:  identity,
			Refs:      e.refs,
			Ready:     ready,
			Closing:   e.closing,
		})
	}
	slices.SortFunc(entries, func(a, b GatewayPoolEntrySnapshot) int {
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := cmp.Compare(a.GatewayID, b.GatewayID); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})

	uses := make(map[string]int, len(p.uses))
	for k, v := range p.uses {
		uses[k] = v
	}
	keyUses := make(map[string]int, len(p.keyUses))
	for k, v := range p.keyUses {
		keyUses[k] = v
	}
	return entries, uses, keyUses
}

func gatewayRuntimeKey(route []profile.GatewayHop, steps []sshDialStep, scope string) string {
	identity := profile.RouteIdentity(route, scope, func(i int) (profile.Endpoint, string, string) {
		if i < 0 || i >= len(steps) {
			return profile.Endpoint{}, "", ""
		}
		step := steps[i]
		return step.endpoint, step.key.SecretID, step.key.Fingerprint
	})
	return sha256Hex([]byte(identity))
}

func (s *Service) openWGHop(ctx context.Context, hop profile.GatewayHop, cfg wggateway.Config) (WGTunnel, error) {
	if s.secrets == nil {
		return nil, errcode.Errorf("wgReadCredential", ErrSecretNotFound)
	}
	cred, err := s.secrets.WireGuardCredential(ctx, hop.ID, cfg.CredentialRevision)
	if err != nil {
		return nil, errcode.Errorf("wgReadCredential", err)
	}
	defer func() {
		cred.PrivateKey, cred.PresharedKey = "", ""
	}()
	if cred.Revision != cfg.CredentialRevision {
		return nil, errcode.New("wgCredentialChanged")
	}
	return s.openWG(ctx, cfg, cred)
}

// AcquireGatewayDialer builds a chained DialFunc through route (WireGuard,
// SSH jump hops, SOCKS5 proxies) backed by the shared ref-counted gatewayPool.
// Callers must invoke the returned release function when done.
func (s *Service) AcquireGatewayDialer(
	ctx context.Context,
	scope Scope,
	route []profile.GatewayHop,
	gatewayScope string,
) (DialFunc, func(), error) {
	scope = normalizeScope(scope)
	if err := s.checkOpen(); err != nil {
		return nil, nil, err
	}
	route = cloneRoute(route)
	if err := profile.ValidateRoute(route); err != nil {
		return nil, nil, err
	}
	dialCtx, cancelDial := context.WithCancel(ctx)
	stopLink := context.AfterFunc(s.ctx, cancelDial)
	defer stopLink()
	defer cancelDial()

	plan, err := s.captureRoutePlan(dialCtx, route, gatewayScope)
	if err != nil {
		return nil, nil, err
	}
	dial, releaseChain, err := s.dialGatewayChain(dialCtx, scope, plan)
	if err != nil {
		return nil, nil, err
	}
	untrack, ok := s.trackStandaloneRoute(scope, plan.route, plan.steps)
	if !ok {
		releaseChain()
		return nil, nil, ErrServiceClosed
	}
	release := sync.OnceFunc(func() {
		releaseChain()
		untrack()
	})
	return dial, release, nil
}

func (s *Service) dialGatewayChain(ctx context.Context, scope Scope, plan sshDialPlan) (DialFunc, func(), error) {
	var dial DialFunc
	releases := []func(){s.gatewayPool.retainRoute(plan.route)}
	release := sync.OnceFunc(func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	})

	sshIndex := 0
	for index, hop := range plan.route {
		upstream := dial
		switch hop.Kind {
		case "wireguard":
			if plan.hopProgress != nil {
				plan.hopProgress(index, false)
			}
			tunnel, stop, err := s.gatewayPool.acquireWG(ctx, hop, func(lifetime context.Context, cfg wggateway.Config) (WGTunnel, error) {
				return s.openWGHop(lifetime, hop, cfg)
			})
			if err == nil && plan.hopProgress != nil {
				err = tunnel.Probe(ctx)
			}
			if err != nil {
				if stop != nil {
					stop()
				}
				release()
				return nil, nil, errcode.Errorf("messageGateway", hop.Name, err)
			}
			releases = append(releases, stop)
			dial = tunnel.DialContext
			if plan.hopProgress != nil {
				plan.hopProgress(index, true)
			}

		case "ssh":
			step := plan.steps[sshIndex]
			sshIndex++
			key := gatewayRuntimeKey(plan.route[:index+1], plan.steps[:sshIndex], plan.gatewayScope)
			if plan.hopProgress != nil {
				plan.hopProgress(index, false)
			}
			connection, stop, err := s.gatewayPool.acquireSSH(ctx, key, hop.ID, func(lifetime context.Context) (*sshclient.Connection, error) {
				if plan.promptObserver != nil {
					lifetime = context.WithValue(lifetime, promptObserverKey{}, plan.promptObserver)
				}
				return s.openSSHStep(lifetime, scope, step, upstream, sshSecretsOverride{}, nil)
			})
			if err != nil {
				release()
				return nil, nil, errcode.Errorf("messageGateway", hop.Name, err)
			}
			releases = append(releases, stop)
			if plan.hopProgress != nil {
				plan.hopProgress(index, true)
			}
			dial = connection.DialContext

		default: // "socks5"
			if plan.hopProgress != nil {
				dial = s.gatewayTestSOCKSDialer(scope, hop, upstream, index, plan.hopProgress)
			} else {
				dial = s.socksGatewayDialer(scope, hop, upstream)
			}
		}
	}
	return dial, release, nil
}

func (s *Service) socksGatewayAuth(ctx context.Context, scope Scope, hop profile.GatewayHop) (*proxy.Auth, error) {
	if hop.SOCKS == nil {
		return nil, errcode.New("messageMissingSocks5GatewayConfiguration")
	}
	options := *hop.SOCKS
	if options.Username == "" {
		return nil, nil
	}
	password := ""
	if options.PasswordSaved {
		if s.secrets == nil {
			return nil, errcode.Errorf("messageReadPassword", ErrSecretNotFound)
		}
		secret, err := s.secrets.GatewayPassword(ctx, hop.ID, options.PasswordRevision)
		if err != nil {
			if errcode.IsCode(err, "messageTheSavedSocks5PasswordHasChangedReconnectToUseIt") {
				return nil, err
			}
			return nil, errcode.Errorf("messageReadPassword", err)
		}
		password = secret
	} else {
		reply, err := s.promptAuth(ctx, AuthPromptRequest{
			Kind:      AuthPromptSOCKS5Password,
			Scope:     scope,
			ProfileID: hop.ID,
			Address:   hop.Name + " · " + options.Username + "@" + options.Address,
			Title:     errcode.Key("messageEnterSocks5GatewayPassword"),
		})
		if err != nil {
			return nil, err
		}
		if !reply.Accepted {
			return nil, ErrCanceled
		}
		password = reply.Secret
	}
	if len(password) == 0 || len(password) > 255 {
		return nil, errcode.New("messageTheSocks5PasswordMustBeBytes")
	}
	return &proxy.Auth{User: options.Username, Password: password}, nil
}

func (s *Service) socksGatewayDialer(scope Scope, hop profile.GatewayHop, upstream DialFunc) DialFunc {
	options := *hop.SOCKS
	initialize := func(ctx context.Context) (proxy.ContextDialer, error) {
		auth, err := s.socksGatewayAuth(ctx, scope, hop)
		if err != nil {
			return nil, err
		}
		if upstream == nil {
			upstream = s.baseDial
		}
		addr := net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(options.Port))
		dialer, err := proxy.SOCKS5("tcp", addr, auth, upstream)
		if err != nil {
			return nil, err
		}
		return dialer.(proxy.ContextDialer), nil
	}
	// Cached downstream SSH transports need no upstream authentication. Prepare
	// once on an actual dial, then reuse credentials for FTP data connections.
	var once sync.Once
	var dialer proxy.ContextDialer
	var initErr error
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		once.Do(func() { dialer, initErr = initialize(ctx) })
		if initErr != nil {
			return nil, errcode.Errorf("messageGateway", hop.Name, initErr)
		}
		connection, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, errcode.Errorf("messageGateway", hop.Name, err)
		}
		return connection, nil
	}
}

func (s *Service) gatewayTestSOCKSDialer(scope Scope, hop profile.GatewayHop, upstream DialFunc, index int, progress func(int, bool)) DialFunc {
	if upstream == nil {
		upstream = s.baseDial
	}
	forward := DialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		connection, err := upstream(ctx, network, address)
		if err != nil {
			return nil, err
		}
		progress(index, false)
		return &gatewayTestSOCKSConn{Conn: connection, ready: func() { progress(index, true) }}, nil
	})
	dial := s.socksGatewayDialer(scope, hop, forward)
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		progress(index, false)
		return dial(ctx, network, address)
	}
}

// gatewayTestSOCKSConn inspects only RFC 1928/1929 method & auth replies.
// Once a proxy authenticates, failures in the subsequent relay belong to the next hop.
type gatewayTestSOCKSConn struct {
	net.Conn
	ready      func()
	reply      [2]byte
	read       int
	auth, done bool
}

func (c *gatewayTestSOCKSConn) Read(data []byte) (int, error) {
	n, err := c.Conn.Read(data)
	for _, value := range data[:n] {
		if c.done {
			break
		}
		c.reply[c.read] = value
		if c.read++; c.read < len(c.reply) {
			continue
		}
		c.read, c.done = 0, true
		if c.auth {
			if c.reply == [2]byte{1, 0} {
				c.ready()
			}
		} else if c.reply == [2]byte{5, 2} {
			c.auth, c.done = true, false
		} else if c.reply == [2]byte{5, 0} {
			c.ready()
		}
	}
	return n, err
}

// probeSOCKS5 probes only RFC 1928 method negotiation and RFC 1929 authentication.
func probeSOCKS5(connection io.ReadWriter, auth *proxy.Auth) (errcode.Text, error) {
	greeting := []byte{5, 1, 0}
	if auth != nil {
		greeting = []byte{5, 2, 0, 2}
	}
	if _, err := connection.Write(greeting); err != nil {
		return errcode.Text{}, errcode.Errorf("messageSocks5Handshake", err)
	}
	var reply [2]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil {
		return errcode.Text{}, errcode.Errorf("messageSocks5Handshake", err)
	}
	if reply[0] != 5 {
		return errcode.Text{}, errcode.New("messageTheServerDidNotReturnAValidSocks5Response")
	}
	switch reply[1] {
	case 0:
		return errcode.Key("messageSocks5HandshakeSucceededNoAuthenticationRequired"), nil
	case 2:
		if auth == nil {
			return errcode.Text{}, errcode.New("messageTheSocks5ServerRequiresAUsernameAndPasswordConfigureAuthentication")
		}
	case 255:
		return errcode.Text{}, errcode.New("messageTheSocks5ServerDoesNotAcceptThisAuthenticationMethod")
	default:
		return errcode.Text{}, errcode.Errorf("messageTheSocks5ServerSelectedAnUnsupportedAuthenticationMethod", reply[1])
	}
	request := make([]byte, 0, 3+len(auth.User)+len(auth.Password))
	request = append(request, 1, byte(len(auth.User)))
	request = append(request, auth.User...)
	request = append(request, byte(len(auth.Password)))
	request = append(request, auth.Password...)
	defer clear(request)
	if _, err := connection.Write(request); err != nil {
		return errcode.Text{}, errcode.Errorf("messageSocks5Authentication", err)
	}
	if _, err := io.ReadFull(connection, reply[:]); err != nil {
		return errcode.Text{}, errcode.Errorf("messageSocks5Authentication", err)
	}
	if reply[0] != 1 {
		return errcode.Text{}, errcode.New("messageTheSocks5ServerReturnedAnInvalidAuthenticationResponse")
	}
	if reply[1] != 0 {
		return errcode.Text{}, errcode.New("messageSocks5UsernameAndPasswordAuthenticationFailed")
	}
	return errcode.Key("messageSocks5HandshakeAndAuthenticationSucceeded"), nil
}

func defaultBaseDial(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{Timeout: defaultTCPDialTimeout}).DialContext(ctx, network, address)
}
