package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/profile"
	"github.com/zeroy1024/Burrow/internal/sshclient"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/wggateway"
	"golang.org/x/crypto/ssh"
	"golang.org/x/net/proxy"
)

const directGateway = "direct"

type (
	socksGateway = profile.SOCKSGateway
	gatewayHop   = profile.GatewayHop
)

type gatewayConfig struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	UpstreamID   string            `json:"upstreamId,omitempty"` // SOCKS5 only; SSH follows its source host
	SSHProfileID string            `json:"sshProfileId,omitempty"`
	SOCKS        *socksGateway     `json:"socks,omitempty"`
	WG           *wggateway.Config `json:"wireguard,omitempty"`
}

func gatewayCredentialKey(id string) string { return "gateway/" + id + "/credential" }
func wgCredentialKey(id string) string      { return "gateway/" + id + "/wireguard" }

func gatewayReference(selection string) string {
	if selection == directGateway {
		return ""
	}
	return selection
}

func cloneWGConfig(config wggateway.Config) wggateway.Config {
	config.Addresses = slices.Clone(config.Addresses)
	config.AllowedIPs = slices.Clone(config.AllowedIPs)
	config.DNS = slices.Clone(config.DNS)
	return config
}

// gatewayCatalog resolves routes over one catalog state. A host is reached
// through its own gateway selection, and an SSH gateway follows the route to
// its source host, as OpenSSH resolves a ProxyJump host with that host's own
// configuration; only a SOCKS5 gateway selects an upstream of its own.
type gatewayCatalog struct {
	gateways []gatewayConfig
	hosts    []host
	fallback string // application default gateway
}

func (a *app) gatewayCatalog() gatewayCatalog {
	return gatewayCatalog{gateways: a.gateways, hosts: a.hosts, fallback: a.defaultGateway}
}

func (r gatewayCatalog) withGateway(g gatewayConfig) gatewayCatalog {
	r.gateways = slices.Clone(r.gateways)
	if i := slices.IndexFunc(r.gateways, func(v gatewayConfig) bool { return v.ID == g.ID }); i < 0 {
		r.gateways = append(r.gateways, g)
	} else {
		r.gateways[i] = g
	}
	return r
}

func (r gatewayCatalog) gateway(id string) (gatewayConfig, bool) {
	if i := slices.IndexFunc(r.gateways, func(g gatewayConfig) bool { return g.ID == id }); i >= 0 {
		return r.gateways[i], true
	}
	return gatewayConfig{}, false
}

func (r gatewayCatalog) sshHost(id string) (host, bool) {
	if i := slices.IndexFunc(r.hosts, func(h host) bool { return h.session.ID == id && h.protocol == "" }); i >= 0 {
		return r.hosts[i], true
	}
	return host{}, false
}

// gatewayLoop names the host or gateway at which a route came back to itself.
type gatewayLoop struct {
	key     string
	message locales.Text
}

func (e *gatewayLoop) Error() string { return e.message.String() }

// hostRoute returns the gateway IDs, first hop first, that reach the host
// with this session ID and gateway selection. A host following the default
// connects directly when the default route itself passes through it; an
// explicit selection that leads back to the host is a loop.
func (r gatewayCatalog) hostRoute(id, selection string, visiting []string) ([]string, error) {
	if id != "" {
		key := "host:" + id
		if slices.Contains(visiting, key) {
			name := id
			if i := slices.IndexFunc(r.hosts, func(h host) bool { return h.session.ID == id }); i >= 0 {
				name = r.hosts[i].name
			}
			return nil, &gatewayLoop{key: key, message: locales.Format(locales.Fn("messageTheRouteForHostPassesThroughItself"), name)}
		}
		visiting = append(visiting[:len(visiting):len(visiting)], key)
	}
	switch selection {
	case directGateway:
		return []string{}, nil
	case "":
		if r.fallback == "" {
			return []string{}, nil
		}
		route, err := r.gatewayRoute(r.fallback, visiting)
		var loop *gatewayLoop
		if id != "" && errors.As(err, &loop) && slices.Contains(visiting, loop.key) {
			return []string{}, nil
		}
		return route, err
	}
	return r.gatewayRoute(selection, visiting)
}

func (r gatewayCatalog) gatewayRoute(id string, visiting []string) ([]string, error) {
	g, ok := r.gateway(id)
	if !ok {
		return nil, locales.Errf("messageGatewayDoesNotExist", id)
	}
	key := "gateway:" + id
	if slices.Contains(visiting, key) {
		return nil, &gatewayLoop{key: key, message: locales.Format(locales.Fn("messageGatewayCreatesARoutingLoop"), g.Name)}
	}
	visiting = append(visiting[:len(visiting):len(visiting)], key)
	var upstream []string
	var err error
	switch g.Kind {
	case "ssh":
		source, ok := r.sshHost(g.SSHProfileID)
		if !ok {
			return nil, locales.Errf("messageTheSshHostReferencedByGatewayDoesNotExist", g.Name)
		}
		upstream, err = r.hostRoute(source.session.ID, source.session.Gateway, visiting)
	case "socks5":
		if g.SOCKS == nil {
			return nil, locales.Err("messageMissingSocks5GatewayConfiguration")
		}
		if g.UpstreamID != "" {
			upstream, err = r.gatewayRoute(g.UpstreamID, visiting)
		}
	case "wireguard":
		if g.WG == nil || g.UpstreamID != "" {
			return nil, locales.Err("wgRouteFirst")
		}
	default:
		return nil, locales.Err("messageUnknownGatewayType")
	}
	if err != nil {
		return nil, err
	}
	return append(upstream, g.ID), nil
}

func (a *app) captureGatewayRoute(h host) ([]gatewayHop, error) {
	if h.session.GatewayRoute != nil {
		return *h.session.GatewayRoute, profile.ValidateRoute(*h.session.GatewayRoute)
	}
	catalog := a.gatewayCatalog()
	ids, err := catalog.hostRoute(h.session.ID, h.session.Gateway, nil)
	if err != nil {
		return nil, err
	}
	route := make([]gatewayHop, 0, len(ids))
	for _, id := range ids {
		g, _ := catalog.gateway(id)
		hop := gatewayHop{ID: g.ID, Name: g.Name, Kind: g.Kind}
		switch g.Kind {
		case "ssh":
			source, _ := catalog.sshHost(g.SSHProfileID)
			endpoint := cloneHostEndpoint(source)
			endpoint.session.Gateway, endpoint.session.GatewayRoute, endpoint.session.Files = directGateway, nil, nil
			if endpoint.session.SSH != nil {
				endpoint.session.SSH = &sshOptions{KeepAlive: endpoint.session.SSH.KeepAlive, HealthCheck: endpoint.session.SSH.HealthCheck}
			}
			stored := snapshotWorkspaceSession(endpoint, endpoint.session, true, 0).Endpoint
			hop.SSH = &stored
		case "socks5":
			opts := *g.SOCKS
			hop.SOCKS = &opts
		default:
			opts := cloneWGConfig(*g.WG)
			hop.WG = &opts
		}
		route = append(route, hop)
	}
	return route, profile.ValidateRoute(route)
}

func (a *app) validateGateways() error {
	ids := map[string]bool{}
	for _, g := range a.gateways {
		if g.ID == "" || g.ID == directGateway || ids[g.ID] || strings.TrimSpace(g.Name) == "" {
			return locales.Err("messageInvalidGatewayNameOrId")
		}
		ids[g.ID] = true
		switch g.Kind {
		case "ssh":
			if g.WG != nil || g.SOCKS != nil || !slices.ContainsFunc(a.hosts, func(h host) bool { return h.session.ID == g.SSHProfileID && h.protocol == "" }) {
				return locales.Errf("messageTheSshHostReferencedByGatewayDoesNotExist", g.Name)
			}
			if g.UpstreamID != "" {
				return locales.Errf("messageTheUpstreamRouteForSshGatewayIsDeterminedByItsSourceHostS", g.Name)
			}
		case "socks5":
			if g.WG != nil || g.SSHProfileID != "" || g.SOCKS == nil {
				return locales.Err("messageInvalidSocks5GatewayConfiguration")
			}
			if err := profile.ValidateSOCKS(*g.SOCKS); err != nil {
				return err
			}
		case "wireguard":
			if g.WG == nil || g.SSHProfileID != "" || g.SOCKS != nil || g.UpstreamID != "" {
				return locales.Err("wgRouteFirst")
			}
			if err := profile.ValidateWireGuard(*g.WG); err != nil {
				return err
			}
		default:
			return locales.Err("messageUnknownGatewayType")
		}
	}
	if a.defaultGateway != "" && !ids[a.defaultGateway] {
		return locales.Err("messageTheDefaultGatewayDoesNotExist")
	}
	for _, g := range a.gateways {
		if _, err := a.captureGatewayRoute(host{session: sessionConfig{Gateway: g.ID}}); err != nil {
			return err
		}
	}
	catalog := a.gatewayCatalog()
	for _, h := range a.hosts {
		if id := gatewayReference(h.session.Gateway); id != "" && !ids[id] {
			return locales.Err("messageTheGatewayReferencedByThisSessionDoesNotExist")
		}
		if _, err := catalog.hostRoute(h.session.ID, h.session.Gateway, nil); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) freezeGatewayRoute(h host) (host, error) {
	route, err := a.captureGatewayRoute(h)
	if err != nil {
		return h, err
	}
	h.session.GatewayRoute = &route
	return h, nil
}

func (a *app) gatewayCatalogValues(c *store.Catalog) error {
	if err := a.validateGateways(); err != nil {
		return err
	}
	c.DefaultGatewayID = a.defaultGateway
	for _, g := range a.gateways {
		data, err := json.Marshal(g)
		if err != nil {
			return err
		}
		c.Gateways = append(c.Gateways, store.Gateway{ID: g.ID, SSHProfileID: g.SSHProfileID, UpstreamID: g.UpstreamID, Value: data})
	}
	return nil
}

// ---------- Runtime Pool & Dialers ----------

type gatewayDialFunc func(context.Context, string, string) (net.Conn, error)

func (f gatewayDialFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

func (f gatewayDialFunc) Dial(network, address string) (net.Conn, error) {
	return f(context.Background(), network, address)
}

type gatewayTransport struct {
	ready  chan struct{}
	cancel context.CancelFunc
	conn   *sshclient.Connection
	guard  func()
	err    error
	refs   int
}

type wgGatewayTransport struct {
	ready, done chan struct{}
	cancel      context.CancelFunc
	tunnel      *wggateway.Tunnel
	configKey   string
	err         error
	refs        int
	closing     bool
}

// Unlike view-owned target groups, these transports are shared by independent
// targets. The mutex owns the registry and leases; I/O never holds it.
type gatewayPool struct {
	mu        sync.Mutex
	entries   map[string]*gatewayTransport
	wireguard map[string]*wgGatewayTransport
	uses      map[string]int
	keyUses   map[string]int
}

func (p *gatewayPool) retainRoute(route []gatewayHop) func() {
	p.mu.Lock()
	if p.uses == nil {
		p.uses, p.keyUses = map[string]int{}, map[string]int{}
	}
	for _, hop := range route {
		p.uses[hop.ID]++
		if hop.SSH != nil && hop.SSH.KeyID != "" {
			p.keyUses[hop.SSH.KeyID]++
		}
	}
	p.mu.Unlock()
	return sync.OnceFunc(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, hop := range route {
			if p.uses[hop.ID]--; p.uses[hop.ID] == 0 {
				delete(p.uses, hop.ID)
			}
			if hop.SSH != nil && hop.SSH.KeyID != "" {
				if p.keyUses[hop.SSH.KeyID]--; p.keyUses[hop.SSH.KeyID] == 0 {
					delete(p.keyUses, hop.SSH.KeyID)
				}
			}
		}
	})
}

func (p *gatewayPool) keyInUse(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keyUses[id] > 0
}

func (p *gatewayPool) inUse(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.uses[id] > 0
}

func (p *gatewayPool) acquire(a *app, ctx context.Context, key string, build func(context.Context) (*sshclient.Connection, error)) (*sshclient.Connection, func(), error) {
	p.mu.Lock()
	if p.entries == nil {
		p.entries = map[string]*gatewayTransport{}
	}
	entry := p.entries[key]
	if entry != nil && entry.conn != nil {
		select {
		case <-entry.conn.Done():
			entry = nil
		default:
		}
	}
	if entry == nil {
		lifetime, cancel := context.WithCancel(a.ctx)
		entry = &gatewayTransport{ready: make(chan struct{}), cancel: cancel}
		p.entries[key] = entry
		current := entry
		a.sshWorkers.Go(func() {
			connection, err := build(lifetime)
			var guard func()
			if err == nil {
				guard, err = connection.Retain()
			}
			p.mu.Lock()
			current.conn, current.err, current.guard = connection, err, guard
			unused := current.refs == 0
			if (err != nil || unused) && p.entries[key] == current {
				delete(p.entries, key)
			}
			close(current.ready)
			p.mu.Unlock()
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
			}
		})
	}
	entry.refs++
	p.mu.Unlock()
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

// WireGuard sharing is independent of SSH/MCP scopes. Two UDP devices with
// the same client/peer identity would compete for the peer's roaming endpoint.
func (a *app) acquireWGGateway(ctx context.Context, hop gatewayHop) (*wggateway.Tunnel, func(), error) {
	p := &a.gatewayPool
	config := *hop.WG
	data, _ := json.Marshal(config)
	configKey, identity := store.EndpointID(data), config.Identity()
	for {
		p.mu.Lock()
		if p.wireguard == nil {
			p.wireguard = map[string]*wgGatewayTransport{}
		}
		entry := p.wireguard[identity]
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
			return nil, nil, locales.Err("wgConflictingIdentity")
		}
		if entry == nil {
			lifetime, cancel := context.WithCancel(a.ctx)
			entry = &wgGatewayTransport{ready: make(chan struct{}), done: make(chan struct{}), cancel: cancel, configKey: configKey}
			p.wireguard[identity] = entry
			current := entry
			a.sshWorkers.Go(func() {
				credential, err := a.wgGatewayCredential(lifetime, hop)
				var tunnel *wggateway.Tunnel
				if err == nil {
					tunnel, err = wggateway.Open(lifetime, config, credential)
				}
				credential.PrivateKey, credential.PresharedKey = "", ""
				p.mu.Lock()
				current.tunnel, current.err = tunnel, err
				unused := current.refs == 0
				if err != nil || unused {
					current.closing = true
					if tunnel == nil && p.wireguard[identity] == current {
						delete(p.wireguard, identity)
					}
				}
				close(current.ready)
				p.mu.Unlock()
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
			})
		}
		entry.refs++
		p.mu.Unlock()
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

func (a *app) wgGatewayCredential(ctx context.Context, hop gatewayHop) (wggateway.Credential, error) {
	data, err := a.vault.Get(ctx, wgCredentialKey(hop.ID))
	if err != nil {
		return wggateway.Credential{}, locales.Errf("wgReadCredential", err)
	}
	defer clear(data)
	var credential wggateway.Credential
	if err := json.Unmarshal(data, &credential); err != nil {
		return credential, err
	}
	if credential.Revision != hop.WG.CredentialRevision {
		return wggateway.Credential{}, locales.Err("wgCredentialChanged")
	}
	return credential, nil
}

func gatewayRuntimeKey(route []gatewayHop, steps []sshDialStep, scope string) string {
	identity := profile.RouteIdentity(route, scope, func(i int) (profile.Endpoint, string, string) {
		step := steps[i]
		h := step.endpoint
		return profile.Endpoint{Config: h.session, Host: h.address, Port: h.port, User: h.user}, step.key.SecretID, step.key.Fingerprint
	})
	return store.EndpointID([]byte(identity))
}

func (a *app) gatewayDialer(ctx context.Context, plan sshDialPlan) (gatewayDialFunc, func(), error) {
	var dial gatewayDialFunc
	releases := []func(){a.gatewayPool.retainRoute(plan.route)}
	release := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
	sshIndex := 0
	for index, hop := range plan.route {
		upstream := dial
		switch hop.Kind {
		case "wireguard":
			if plan.hopProgress != nil {
				plan.hopProgress(index, false)
			}
			tunnel, stop, err := a.acquireWGGateway(ctx, hop)
			if err == nil && plan.hopProgress != nil {
				err = tunnel.Probe(ctx)
			}
			if err != nil {
				if stop != nil {
					stop()
				}
				release()
				return nil, nil, locales.Errf("messageGateway", hop.Name, err)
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
			connection, stop, err := a.gatewayPool.acquire(a, ctx, key, func(lifetime context.Context) (*sshclient.Connection, error) {
				if plan.promptChanged != nil {
					lifetime = context.WithValue(lifetime, mcpPromptObserverKey{}, plan.promptChanged)
				}
				return a.openSSHStep(lifetime, step, plan.trust, upstream, sshSecretsOverride{}, nil)
			})
			if err != nil {
				release()
				return nil, nil, locales.Errf("messageGateway", hop.Name, err)
			}
			releases = append(releases, stop)
			if plan.hopProgress != nil {
				plan.hopProgress(index, true)
			}
			dial = connection.DialContext
		default:
			if plan.hopProgress != nil {
				dial = a.gatewayTestSOCKSDialer(hop, upstream, index, plan.hopProgress)
			} else {
				dial = a.socksGatewayDialer(hop, upstream)
			}
		}
	}
	return dial, release, nil
}

func (a *app) socksGatewayAuth(ctx context.Context, hop gatewayHop) (*proxy.Auth, error) {
	options := *hop.SOCKS
	if options.Username == "" {
		return nil, nil
	}
	password := ""
	if options.PasswordSaved {
		data, err := a.vault.Get(ctx, gatewayCredentialKey(hop.ID))
		if err != nil {
			return nil, locales.Errf("messageReadPassword", err)
		}
		var credential sessionCredential
		err = json.Unmarshal(data, &credential)
		clear(data)
		if err != nil {
			return nil, err
		}
		if credential.Revision != options.PasswordRevision {
			return nil, locales.Err("messageTheSavedSocks5PasswordHasChangedReconnectToUseIt")
		}
		password = credential.Secret
	} else {
		answer := a.askSSH(ctx, &sshPrompt{
			title: locales.Key("messageEnterSocks5GatewayPassword"), address: hop.Name + " · " + options.Username + "@" + options.Address,
		})
		if !answer.accepted {
			return nil, errSSHConnectCanceled
		}
		password = answer.secret
	}
	if len(password) == 0 || len(password) > 255 {
		return nil, locales.Err("messageTheSocks5PasswordMustBeBytes")
	}
	return &proxy.Auth{User: options.Username, Password: password}, nil
}

func (a *app) socksGatewayDialer(hop gatewayHop, upstream gatewayDialFunc) gatewayDialFunc {
	options := *hop.SOCKS
	initialize := func(ctx context.Context) (proxy.ContextDialer, error) {
		auth, err := a.socksGatewayAuth(ctx, hop)
		if err != nil {
			return nil, err
		}
		if upstream == nil {
			upstream = (&net.Dialer{Timeout: 20 * time.Second}).DialContext
		}
		dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(options.Port)), auth, upstream)
		if err != nil {
			return nil, err
		}
		return dialer.(proxy.ContextDialer), nil
	}
	// Cached downstream SSH transports need no upstream authentication. Prepare
	// once on an actual dial, then reuse credentials for FTP data connections.
	var once sync.Once
	var dialer proxy.ContextDialer
	var initializeErr error
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		once.Do(func() { dialer, initializeErr = initialize(ctx) })
		if initializeErr != nil {
			return nil, locales.Errf("messageGateway", hop.Name, initializeErr)
		}
		connection, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, locales.Errf("messageGateway", hop.Name, err)
		}
		return connection, nil
	}
}

func (a *app) openSSHStep(ctx context.Context, step sshDialStep, trust sshclient.HostKeyStore, dial gatewayDialFunc, override sshSecretsOverride, result *connectionTestResult) (*sshclient.Connection, error) {
	setupCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cfg, err := a.sshRuntimeConfig(setupCtx, step, override)
	if err != nil {
		return nil, err
	}
	cfg.HostKeySetup = func(dialSetup context.Context) ssh.HostKeyCallback {
		return a.sshHostKeyCallback(dialSetup, trust, result)
	}
	cfg.HostKeyAlgorithms = a.sshHostKeyAlgorithms(setupCtx, trust, cfg.Host, cfg.Port)
	if dial != nil {
		cfg.DialContext = dial
	}
	if err := setupCtx.Err(); err != nil {
		return nil, err
	}
	deadline, _ := setupCtx.Deadline()
	cfg.SetupTimeout = time.Until(deadline)
	connection, err := sshclient.Dial(ctx, cfg)
	cfg.Password, cfg.Passphrase, cfg.Signer = "", "", nil
	if err != nil && setupCtx.Err() != nil {
		return nil, setupCtx.Err()
	}
	return connection, err
}

// ---------- Connection Probe ----------

type gatewayTestProgress struct {
	route           []gatewayHop
	proven, current atomic.Int32
}

func (a *app) prepareGatewayTest(id string, progress *gatewayTestProgress) (func(context.Context) connectionTestResult, error) {
	route, err := a.captureGatewayRoute(host{session: sessionConfig{Gateway: id}})
	if err != nil {
		return nil, err
	}
	plan, err := a.captureGatewayPlan(route)
	if err != nil {
		return nil, err
	}
	gateway := route[len(route)-1]
	plan.route = route[:len(route)-1]
	plan.gatewayScope = "gateway-test:" + newSessionID()
	progress.route = route
	plan.hopProgress = func(index int, ready bool) {
		if ready {
			progress.proven.Store(int32(index + 1))
			progress.current.Store(int32(index + 1))
		} else {
			progress.current.Store(int32(index))
		}
	}
	return func(parent context.Context) connectionTestResult {
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		defer a.gatewayPool.retainRoute(route[len(route)-1:])()
		result := connectionTestResult{startedAt: time.Now()}
		dial, release, err := a.gatewayDialer(ctx, plan)
		if err == nil {
			defer release()
			progress.current.Store(int32(len(route) - 1))
			switch gateway.Kind {
			case "ssh":
				step := plan.steps[len(plan.steps)-1]
				connection, connectErr := a.openSSHStep(ctx, step, plan.trust, dial, sshSecretsOverride{}, &result)
				err = connectErr
				if err == nil {
					result.Detail = locales.Key("messageSshHandshakeAndAuthenticationSucceeded")
					err = errors.Join(connection.Close(), connection.Wait())
				}
			case "wireguard":
				tunnel, stop, openErr := a.acquireWGGateway(ctx, gateway)
				err = openErr
				if err == nil {
					err = tunnel.Probe(ctx)
					result.Detail = locales.Key("wgHandshakeOK")
				}
				if stop != nil {
					stop()
				}
			default:
				var auth *proxy.Auth
				if auth, err = a.socksGatewayAuth(ctx, gateway); err == nil {
					if dial == nil {
						dial = (&net.Dialer{Timeout: 20 * time.Second}).DialContext
					}
					addr := net.JoinHostPort(strings.Trim(gateway.SOCKS.Address, "[]"), strconv.Itoa(gateway.SOCKS.Port))
					if connection, connectErr := dial(ctx, "tcp", addr); connectErr != nil {
						err = connectErr
					} else {
						stop := closeOnCancel(ctx, connection)
						result.Detail, err = probeSOCKS5(connection, auth)
						stop()
						err = errors.Join(err, connection.Close())
					}
				}
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil {
			progress.proven.Store(int32(len(route)))
		}
		result.Elapsed, result.Err = time.Since(result.startedAt), err
		result.Summary = locales.Format(locales.Fn("messageConnectedMs"), result.Elapsed.Milliseconds())
		if err != nil {
			result.Summary = locales.Key("messageGatewayConnectionFailed")
			if errors.Is(err, context.Canceled) || errors.Is(err, errSSHConnectCanceled) {
				result.Summary = locales.Key("messageTestCancelled")
			} else if errors.Is(err, context.DeadlineExceeded) {
				result.Summary = locales.Key("messageConnectionTimedOut")
			}
			result.Detail = locales.ErrorText(err)
		}
		return result
	}, nil
}

func (a *app) gatewayTestSOCKSDialer(hop gatewayHop, upstream gatewayDialFunc, index int, progress func(int, bool)) gatewayDialFunc {
	if upstream == nil {
		upstream = (&net.Dialer{Timeout: 20 * time.Second}).DialContext
	}
	forward := gatewayDialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		connection, err := upstream(ctx, network, address)
		if err != nil {
			return nil, err
		}
		progress(index, false)
		return &gatewayTestSOCKSConn{Conn: connection, ready: func() { progress(index, true) }}, nil
	})
	dial := a.socksGatewayDialer(hop, forward)
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		progress(index, false)
		return dial(ctx, network, address)
	}
}

// Read only the method/auth replies. Once a proxy authenticates, failures in
// the subsequent relay request belong to reaching the next hop.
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

// Probe only RFC 1928 method negotiation and RFC 1929 authentication.
func probeSOCKS5(connection io.ReadWriter, auth *proxy.Auth) (locales.Text, error) {
	greeting := []byte{5, 1, 0}
	if auth != nil {
		greeting = []byte{5, 2, 0, 2}
	}
	if _, err := connection.Write(greeting); err != nil {
		return locales.Text{}, locales.Errf("messageSocks5Handshake", err)
	}
	var reply [2]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil {
		return locales.Text{}, locales.Errf("messageSocks5Handshake", err)
	}
	if reply[0] != 5 {
		return locales.Text{}, locales.Err("messageTheServerDidNotReturnAValidSocks5Response")
	}
	switch reply[1] {
	case 0:
		return locales.Key("messageSocks5HandshakeSucceededNoAuthenticationRequired"), nil
	case 2:
		if auth == nil {
			return locales.Text{}, locales.Err("messageTheSocks5ServerRequiresAUsernameAndPasswordConfigureAuthentication")
		}
	case 255:
		return locales.Text{}, locales.Err("messageTheSocks5ServerDoesNotAcceptThisAuthenticationMethod")
	default:
		return locales.Text{}, locales.Errf("messageTheSocks5ServerSelectedAnUnsupportedAuthenticationMethod", reply[1])
	}
	request := make([]byte, 0, 3+len(auth.User)+len(auth.Password))
	request = append(request, 1, byte(len(auth.User)))
	request = append(request, auth.User...)
	request = append(request, byte(len(auth.Password)))
	request = append(request, auth.Password...)
	defer clear(request)
	if _, err := connection.Write(request); err != nil {
		return locales.Text{}, locales.Errf("messageSocks5Authentication", err)
	}
	if _, err := io.ReadFull(connection, reply[:]); err != nil {
		return locales.Text{}, locales.Errf("messageSocks5Authentication", err)
	}
	if reply[0] != 1 {
		return locales.Text{}, locales.Err("messageTheSocks5ServerReturnedAnInvalidAuthenticationResponse")
	}
	if reply[1] != 0 {
		return locales.Text{}, locales.Err("messageSocks5UsernameAndPasswordAuthenticationFailed")
	}
	return locales.Key("messageSocks5HandshakeAndAuthenticationSucceeded"), nil
}
