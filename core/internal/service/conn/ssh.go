package conn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type sshDialStep struct {
	endpoint profile.Endpoint
	key      KeyMeta
}

// sshDialPlan holds immutable value snapshots captured before launching dial
// workers so concurrent catalog edits never affect an in-flight dial.
type sshDialPlan struct {
	route          []profile.GatewayHop
	gatewayScope   string
	promptObserver func(waiting bool, detail errcode.Text)
	hopProgress    func(index int, ready bool)
	steps          []sshDialStep
}

type sshSecretsOverride struct {
	password   *string
	passphrase *string
}

func (s *Service) captureRoutePlan(ctx context.Context, route []profile.GatewayHop, gatewayScope string) (sshDialPlan, error) {
	plan := sshDialPlan{
		route:        profile.CloneGatewayHops(route),
		gatewayScope: gatewayScope,
	}
	for _, hop := range plan.route {
		if hop.Kind != "ssh" {
			continue
		}
		if hop.SSH == nil {
			return sshDialPlan{}, errcode.New("messageInvalidSshGatewaySnapshot")
		}
		step := sshDialStep{endpoint: profile.CloneEndpoint(*hop.SSH)}
		if step.endpoint.Auth == "key" {
			meta, err := s.resolveKeyMeta(ctx, step.endpoint.KeyID)
			if err != nil {
				return sshDialPlan{}, err
			}
			step.key = meta
		}
		plan.steps = append(plan.steps, step)
	}
	return plan, nil
}

func (s *Service) captureEndpointPlan(ctx context.Context, scope Scope, spec EndpointSpec) (sshDialPlan, string, error) {
	if !profile.SupportsFiles(strings.ToLower(spec.Endpoint.Protocol)) {
		return sshDialPlan{}, "", errcode.New("remoteUnsupported")
	}
	spec = cloneSpec(spec)
	if err := profile.ValidateRoute(spec.Route); err != nil {
		return sshDialPlan{}, "", err
	}
	gatewayScope := spec.GatewayScope
	if gatewayScope == "" && scope != ScopeTerminal {
		if spec.GroupID != "" {
			gatewayScope = string(scope) + ":" + spec.GroupID
		} else {
			gatewayScope = string(scope) + ":" + spec.ProfileID
		}
	}
	plan, err := s.captureRoutePlan(ctx, spec.Route, gatewayScope)
	if err != nil {
		return sshDialPlan{}, "", err
	}
	step := sshDialStep{endpoint: spec.Endpoint}
	if step.endpoint.Auth == "key" {
		meta, err := s.resolveKeyMeta(ctx, step.endpoint.KeyID)
		if err != nil {
			return sshDialPlan{}, "", err
		}
		step.key = meta
	}
	plan.steps = append(plan.steps, step)
	return plan, dialPlanKey(scope, spec.ProfileID, plan), nil
}

func (s *Service) resolveKeyMeta(ctx context.Context, keyID string) (KeyMeta, error) {
	if keyID == "" {
		return KeyMeta{}, errcode.New("messageSelectAPrivateKey")
	}
	if s.secrets == nil {
		return KeyMeta{ID: keyID, SecretID: "key/" + keyID + "/private"}, nil
	}
	meta, err := s.secrets.SSHKeyMeta(ctx, keyID)
	if err != nil {
		return KeyMeta{}, err
	}
	if meta.ID == "" {
		meta.ID = keyID
	}
	if meta.SecretID == "" {
		meta.SecretID = "key/" + meta.ID + "/private"
	}
	return meta, nil
}

func dialPlanKey(scope Scope, profileID string, plan sshDialPlan) string {
	var b []byte
	b = fmt.Appendf(b, "%q %q %q\n", scope, profileID, gatewayRuntimeKey(plan.route, plan.steps, plan.gatewayScope))
	for _, step := range plan.steps {
		ep := step.endpoint
		keepalive, healthCheck := 0, 0
		if ep.SSH != nil {
			keepalive = ep.SSH.KeepAlive
			healthCheck = ep.SSH.HealthCheck
		}
		b = fmt.Appendf(b, "%q %q %d %q %q %q %t %q %t %d %d %q %q %q\n",
			ep.ID, ep.Host, ep.Port, ep.User, ep.Auth, ep.KeyID,
			ep.PasswordSaved, ep.PasswordRevision, ep.LegacyAlgorithms,
			keepalive, healthCheck, step.key.ID, step.key.SecretID, step.key.Fingerprint)
	}
	return sha256Hex(b)
}

func sameDialPlan(left, right sshDialPlan) bool {
	if gatewayRuntimeKey(left.route, left.steps, left.gatewayScope) != gatewayRuntimeKey(right.route, right.steps, right.gatewayScope) {
		return false
	}
	if len(left.steps) != len(right.steps) {
		return false
	}
	liveness := func(ep profile.Endpoint) [2]int {
		if ep.SSH != nil {
			return [2]int{ep.SSH.KeepAlive, ep.SSH.HealthCheck}
		}
		return [2]int{}
	}
	for i, one := range left.steps {
		two := right.steps[i]
		a, b := one.endpoint, two.endpoint
		if a.Host != b.Host || a.Port != b.Port || a.User != b.User || a.ID != b.ID ||
			a.Auth != b.Auth || a.KeyID != b.KeyID || a.PasswordSaved != b.PasswordSaved || a.PasswordRevision != b.PasswordRevision ||
			a.LegacyAlgorithms != b.LegacyAlgorithms ||
			liveness(a) != liveness(b) ||
			one.key.ID != two.key.ID || one.key.SecretID != two.key.SecretID || one.key.Fingerprint != two.key.Fingerprint {
			return false
		}
	}
	return true
}

func (s *Service) resolveOrCreateGroupLocked(scope Scope, spec EndpointSpec, plan sshDialPlan, planKey string) *connGroup {
	scope = normalizeScope(scope)
	groups := s.scopeGroupsLocked(scope)

	groupID := spec.GroupID
	if groupID == "" {
		groupID = string(scope) + ":" + spec.ProfileID + ":" + planKey[:16]
	}
	if existing := groups[groupID]; existing != nil && !existing.closed {
		if sameDialPlan(existing.plan, plan) {
			return existing
		}
		if connection := s.closeGroupLocked(existing); connection != nil {
			s.goWorkerLocked(func() { _ = connection.Close() })
		}
	}

	gctx, gcancel := context.WithCancel(s.ctx)
	g := &connGroup{
		id:           groupID,
		scope:        scope,
		profileID:    spec.ProfileID,
		endpoint:     profile.CloneEndpoint(spec.Endpoint),
		plan:         plan,
		planKey:      planKey,
		ctx:          gctx,
		cancel:       gcancel,
		activeShells: make(map[*sshsession.Shell]struct{}),
	}
	if g.scope != ScopeTerminal {
		g.plan.promptObserver = func(waiting bool, detail errcode.Text) {
			s.mu.Lock()
			var waitingCtxs []context.Context
			for wctx := range g.transport.Waiting() {
				waitingCtxs = append(waitingCtxs, wctx)
			}
			s.mu.Unlock()
			for _, wctx := range waitingCtxs {
				s.notifyPromptState(wctx, waiting, detail)
			}
		}
	}
	groups[groupID] = g
	return g
}

// ReconnectGroup returns prevGroupID if it exists in scope with an identical
// dial plan; otherwise it allocates a new GroupID for the refreshed endpoint so
// existing sibling panes keep their previous group untouched.
func (s *Service) ReconnectGroup(ctx context.Context, scope Scope, prevGroupID string, spec EndpointSpec) (string, error) {
	scope = normalizeScope(scope)
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	spec = cloneSpec(spec)
	plan, planKey, err := s.captureEndpointPlan(ctx, scope, spec)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", ErrServiceClosed
	}
	if prevGroupID != "" {
		if existing := s.findGroupLocked(scope, prevGroupID); existing != nil && !existing.closed && sameDialPlan(existing.plan, plan) {
			s.mu.Unlock()
			return prevGroupID, nil
		}
	}
	newID := string(scope) + ":" + strconv.FormatUint(s.nextSequenceLocked(), 10)
	spec.GroupID = newID
	_ = s.resolveOrCreateGroupLocked(scope, spec, plan, planKey)
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	return newID, nil
}

// OpenShell opens an interactive PTY shell in the target scope and group.
// Service stops at ShellHandle.Stream() (ShellStream: io.ReadWriteCloser +
// Resize + Wait). Canceling ctx cancels the open/authentication setup; once
// returned, the shell stays open until ShellHandle.Close() or group/scope close.
func (s *Service) OpenShell(ctx context.Context, scope Scope, spec EndpointSpec, opts PTYOptions) (*ShellHandle, error) {
	scope = normalizeScope(scope)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	if !profile.IsSSH(strings.ToLower(spec.Endpoint.Protocol)) {
		return nil, errcode.New("remoteUnsupported")
	}
	spec = cloneSpec(spec)
	cols, rows := opts.Columns, opts.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	if cols < 1 || rows < 1 {
		return nil, errors.New("SSH terminal size must be positive")
	}

	plan, planKey, err := s.captureEndpointPlan(ctx, scope, spec)
	if err != nil {
		return nil, err
	}
	override := sshSecretsOverride{password: spec.TempPassword, passphrase: spec.TempPassphrase}

	env := slices.Clone(opts.Env)
	initCommand := opts.InitCommand
	if spec.Endpoint.SSH != nil {
		if env == nil {
			env = slices.Clone(spec.Endpoint.SSH.Env)
		}
		if initCommand == "" {
			initCommand = spec.Endpoint.SSH.InitCommand
		}
	}

	type openOutcome struct {
		stream   *sshclient.Conn
		services *sshsession.ShellServices
		conn     *sshclient.Connection
		err      error
	}
	readyCh := make(chan openOutcome, 1)
	var resolveOnce sync.Once
	resolve := func(out openOutcome) {
		resolveOnce.Do(func() { readyCh <- out })
	}

	var (
		group    *connGroup
		sh       *sshsession.Shell
		attached bool
		canceled bool
	)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrServiceClosed
	}
	group = s.resolveOrCreateGroupLocked(scope, spec, plan, planKey)
	sh = sshsession.NewShell(group.ctx)
	group.activeShells[sh] = struct{}{}

	sh.Request.Failed = func(err error) {
		// Runs under Service.mu. Resolve before pruning cancels group.ctx so
		// callers always observe the underlying dial error.
		group.lastErr = err
		resolve(openOutcome{err: err})
		delete(group.activeShells, sh)
		sh.Close()
		s.pruneGroupIfIdleLocked(group)
	}
	sh.Request.Ready = func(connection *sshclient.Connection) {
		// Runs under Service.mu.
		group.serverVer = connection.ServerVersion()
		group.lastErr = nil
		shellOpts := sshclient.ShellOptions{
			Columns:     cols,
			Rows:        rows,
			Env:         env,
			InitCommand: initCommand,
			OnError: func(err error) {
				s.runSerialized(func() {
					if !group.closed {
						group.lastErr = err
					}
				})
				if opts.OnError != nil {
					opts.OnError(err)
				}
			},
		}
		if !s.goWorkerLocked(func() {
			sh.Open(connection, shellOpts, s.postSerialized, func() {
				// Runs under Service.mu.
				if canceled || group.closed || ctx.Err() != nil {
					delete(group.activeShells, sh)
					sh.Close()
					s.pruneGroupIfIdleLocked(group)
					err := ctx.Err()
					if err == nil {
						err = ErrServiceClosed
					}
					resolve(openOutcome{err: err})
					return
				}
				attached = true
				group.lastErr = nil
				resolve(openOutcome{
					stream:   sh.Stream(),
					services: sh.Services(),
					conn:     connection,
				})
			})
			// sh.Open returns after channel.Wait() and EndServices() post.
			s.runSerialized(func() {
				delete(group.activeShells, sh)
				s.cleanupGroupServicesLocked(group)
				s.pruneGroupIfIdleLocked(group)
			})
			resolve(openOutcome{err: ErrServiceClosed})
		}) {
			delete(group.activeShells, sh)
			sh.Request.Complete()
			sh.Close()
			resolve(openOutcome{err: ErrServiceClosed})
		}
	}

	dial := group.transport.Acquire(group.ctx, &sh.Request)
	if dial != nil {
		if !s.goWorkerLocked(func() { s.runGroupDial(group, dial, override) }) {
			delete(group.activeShells, sh)
			sh.Close()
			s.mu.Unlock()
			return nil, ErrServiceClosed
		}
	}
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()

	stopCancel := context.AfterFunc(ctx, func() {
		s.runSerialized(func() {
			if attached {
				return
			}
			canceled = true
			delete(group.activeShells, sh)
			sh.Close()
			s.pruneGroupIfIdleLocked(group)
		})
		resolve(openOutcome{err: ctx.Err()})
	})
	defer stopCancel()

	var out openOutcome
	select {
	case out = <-readyCh:
	case <-group.ctx.Done():
		select {
		case out = <-readyCh:
		default:
			s.runSerialized(func() {
				if !attached {
					canceled = true
					delete(group.activeShells, sh)
					sh.Close()
					s.pruneGroupIfIdleLocked(group)
				}
			})
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, ErrServiceClosed
		}
	}
	if out.err != nil {
		return nil, out.err
	}

	handle := &ShellHandle{
		service:       s,
		scope:         scope,
		groupID:       group.id,
		group:         group,
		shell:         sh,
		stream:        out.stream,
		services:      out.services,
		runner:        sshHostRunner{connection: out.conn, monitoring: true},
		serverVersion: out.conn.ServerVersion(),
		ctx:           sh.Context(),
		closeOnce: sync.OnceFunc(func() {
			s.closeShell(group, sh)
		}),
	}
	return handle, nil
}

func (s *Service) closeShell(group *connGroup, sh *sshsession.Shell) {
	s.runSerialized(func() {
		delete(group.activeShells, sh)
		sh.Close()
		s.cleanupGroupServicesLocked(group)
		s.pruneGroupIfIdleLocked(group)
	})
}

// Exec executes a non-PTY command on an SSH connection group in scope.
// Concurrent calls targeting the same (scope, spec) share one SSH transport.
func (s *Service) Exec(
	ctx context.Context,
	scope Scope,
	spec EndpointSpec,
	command string,
	observe func(stderr bool, data []byte),
) (sshclient.ExecResult, error) {
	scope = normalizeScope(scope)
	if err := ctx.Err(); err != nil {
		return sshclient.ExecResult{}, err
	}
	if strings.TrimSpace(command) == "" {
		return sshclient.ExecResult{}, errors.New("SSH command must not be empty")
	}
	if err := s.checkOpen(); err != nil {
		return sshclient.ExecResult{}, err
	}
	spec = cloneSpec(spec)
	plan, planKey, err := s.captureEndpointPlan(ctx, scope, spec)
	if err != nil {
		return sshclient.ExecResult{}, err
	}
	override := sshSecretsOverride{password: spec.TempPassword, passphrase: spec.TempPassphrase}

	type execOutcome struct {
		result sshclient.ExecResult
		err    error
	}
	readyCh := make(chan execOutcome, 1)
	var resolveOnce sync.Once
	resolve := func(out execOutcome) {
		resolveOnce.Do(func() { readyCh <- out })
	}

	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()

	var (
		group       *connGroup
		req         *sshsession.Request
		dispatched  bool
		decremented bool
	)

	finishExecAccountingLocked := func() {
		if !decremented {
			decremented = true
			group.activeExecs--
			s.pruneGroupIfIdleLocked(group)
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return sshclient.ExecResult{}, ErrServiceClosed
	}
	group = s.resolveOrCreateGroupLocked(scope, spec, plan, planKey)
	group.activeExecs++

	stopGroupCancel := context.AfterFunc(group.ctx, cancelExec)
	req = &sshsession.Request{Context: execCtx}
	req.Failed = func(err error) {
		// Runs under Service.mu. Resolve before pruning cancels group.ctx so
		// callers always receive the real failure rather than ErrServiceClosed.
		group.lastErr = err
		resolve(execOutcome{err: err})
		finishExecAccountingLocked()
	}
	req.Ready = func(connection *sshclient.Connection) {
		// Runs under Service.mu.
		dispatched = true
		group.serverVer = connection.ServerVersion()
		group.lastErr = nil
		if !s.goWorkerLocked(func() {
			output, err := connection.ExecObservedWithSetup(execCtx, command, observe, func() {
				s.runSerialized(req.Complete)
			})
			s.runSerialized(func() {
				// Releasing the last request can cancel the group's context.
				resolve(execOutcome{result: output, err: err})
				req.Complete()
				finishExecAccountingLocked()
			})
		}) {
			req.Complete()
			finishExecAccountingLocked()
			resolve(execOutcome{err: ErrServiceClosed})
		}
	}

	dial := group.transport.Acquire(group.ctx, req)
	if dial != nil {
		if !s.goWorkerLocked(func() { s.runGroupDial(group, dial, override) }) {
			req.Cancel()
			finishExecAccountingLocked()
			s.mu.Unlock()
			stopGroupCancel()
			return sshclient.ExecResult{}, ErrServiceClosed
		}
	}
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	defer stopGroupCancel()

	stopCancel := context.AfterFunc(execCtx, func() {
		s.runSerialized(func() {
			req.Cancel()
			if !dispatched {
				finishExecAccountingLocked()
			}
		})
	})
	defer stopCancel()

	select {
	case out := <-readyCh:
		return out.result, out.err
	case <-execCtx.Done():
		select {
		case out := <-readyCh:
			return out.result, out.err
		default:
		}
		s.runSerialized(func() {
			req.Cancel()
			if !dispatched {
				finishExecAccountingLocked()
			}
		})
		if ctx.Err() != nil {
			return sshclient.ExecResult{}, ctx.Err()
		}
		return sshclient.ExecResult{}, ErrServiceClosed
	}
}

func (s *Service) runGroupDial(group *connGroup, dial *sshsession.Dial, override sshSecretsOverride) {
	var releaseGateway func()
	defer func() {
		if releaseGateway != nil {
			releaseGateway()
		}
		s.runSerialized(func() {
			s.cleanupGroupServicesLocked(group)
			s.pruneGroupIfIdleLocked(group)
		})
	}()
	dial.Run(func(dialCtx context.Context) (*sshclient.Connection, error) {
		conn, release, err := s.dialSSHPlan(dialCtx, group.scope, group.plan, override, nil)
		if err != nil {
			return nil, err
		}
		releaseGateway = release
		return conn, nil
	}, s.postSerialized)
}

// ShellServices returns the active *session.ShellServices for (scope, groupID),
// intended for service/monitor attachment.
func (s *Service) ShellServices(scope Scope, groupID string) (*sshsession.ShellServices, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		return nil, false
	}
	svc := g.liveServicesLocked()
	return svc, svc != nil
}

// HostRunner returns a hostinfo.Runner backed by the current live SSH transport
// of (scope, groupID).
func (s *Service) HostRunner(scope Scope, groupID string) (hostinfo.Runner, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		return nil, false
	}
	conn := g.transport.Connection()
	if conn == nil {
		return nil, false
	}
	return NewHostRunner(conn), true
}

// SampleLatency triggers a passive TCP RTT reading for (scope, groupID) if one
// is due and not backgrounded, updating the group's latency snapshot.
func (s *Service) SampleLatency(scope Scope, groupID string) {
	now := time.Now()
	s.mu.Lock()
	if s.closed || s.backgrounded {
		s.mu.Unlock()
		return
	}
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return
	}
	conn := g.transport.Connection()
	if conn == nil {
		s.mu.Unlock()
		return
	}
	if g.latency.connection != conn {
		g.latency = sshLatencyState{connection: conn}
	}
	if g.latency.unsupported || g.latency.pending || now.Before(g.latency.next) {
		s.mu.Unlock()
		return
	}
	g.latency.pending = true
	g.latency.next = now.Add(s.latencyGap)
	s.goWorkerLocked(func() {
		elapsed, err := conn.TCPRTT()
		s.runSerialized(func() {
			if g.closed || g.transport.Connection() != conn || g.latency.connection != conn {
				return
			}
			g.latency.pending = false
			if err != nil {
				g.latency.updated = time.Time{}
				if errors.Is(err, errors.ErrUnsupported) {
					g.latency.unsupported = true
				}
				return
			}
			g.latency.elapsed = elapsed
			g.latency.updated = time.Now()
		})
	})
	s.mu.Unlock()
}

// CollectHostFacts launches an asynchronous hostinfo.Collect probe once per
// transport generation for (scope, groupID). Collected facts are published in
// Snapshot and forwarded to Options.OnHostFacts outside the mutex.
func (s *Service) CollectHostFacts(scope Scope, groupID string) {
	s.CollectHostFactsWithResult(scope, groupID, nil)
}

// CollectHostFactsWithResult calls finished outside service locks when a newly
// started probe publishes its result. Already available facts are in GroupSnapshot.
func (s *Service) CollectHostFactsWithResult(scope Scope, groupID string, finished func()) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return
	}
	conn := g.transport.Connection()
	if conn == nil || g.facts.connection == conn {
		s.mu.Unlock()
		return
	}
	g.facts = hostFactsProbe{connection: conn, pending: true}
	release, err := conn.Retain()
	if err != nil {
		g.facts.pending = false
		g.facts.errText = errcode.FromError(err)
		s.rev++
		s.mu.Unlock()
		s.notifyDirty()
		return
	}
	lifetime := g.transport.Lifetime()
	generation := g.transport.Generation()
	factsKey := hostFactsKeyParts(g.plan.route, g.endpoint)
	var platform hostinfo.Platform
	if g.endpoint.SSH != nil {
		platform = hostinfo.Platform(g.endpoint.SSH.Platform)
	}
	ok := s.goWorkerLocked(func() {
		defer release()
		facts, collectErr := hostinfo.Collect(lifetime, NewHostRunner(conn), conn.ServerVersion(), platform)
		var published *hostinfo.Facts
		s.mu.Lock()
		stale := g.closed || g.transport.Generation() != generation || g.transport.Connection() != conn || lifetime.Err() != nil
		if !stale {
			g.facts.pending = false
			if collectErr != nil {
				g.facts.errText = errcode.FromError(collectErr)
			} else {
				cp := facts
				g.facts.facts = &cp
				g.facts.errText = errcode.Text{}
				published = &cp
			}
			s.rev++
		}
		s.mu.Unlock()
		if !stale {
			if published != nil && s.onHostFacts != nil {
				s.onHostFacts(factsKey, *published)
			}
			if finished != nil {
				finished()
			}
			s.notifyDirty()
		}
	})
	if !ok {
		release()
		g.facts.pending = false
	} else {
		s.rev++
	}
	s.mu.Unlock()
	if ok {
		s.notifyDirty()
	}
}

func (s *Service) dialSSHPlan(
	ctx context.Context,
	scope Scope,
	plan sshDialPlan,
	override sshSecretsOverride,
	testOut *ConnectionTestResult,
) (*sshclient.Connection, func(), error) {
	if plan.promptObserver != nil {
		ctx = context.WithValue(ctx, promptObserverKey{}, plan.promptObserver)
	}
	lease, err := s.dialGatewayChain(ctx, scope, plan)
	if err != nil {
		return nil, nil, err
	}
	connection, err := s.openSSHStep(ctx, scope, plan.steps[len(plan.steps)-1], s.directAwareDial(lease), override, testOut)
	if err != nil {
		lease.Release()
		return nil, nil, err
	}
	return connection, lease.Release, nil
}

func (s *Service) openSSHStep(
	ctx context.Context,
	scope Scope,
	step sshDialStep,
	dial DialFunc,
	override sshSecretsOverride,
	testOut *ConnectionTestResult,
) (*sshclient.Connection, error) {
	setupCtx, cancel := context.WithTimeout(ctx, s.setupTimeout)
	defer cancel()

	cfg, err := s.sshRuntimeConfig(setupCtx, scope, step, override)
	if err != nil {
		return nil, err
	}
	if s.hostKeys == nil {
		return nil, ErrHostKeyStoreRequired
	}
	cfg.HostKeySetup = func(dialSetup context.Context) ssh.HostKeyCallback {
		return s.sshHostKeyCallback(dialSetup, scope, step.endpoint.ID, testOut)
	}
	cfg.HostKeyAlgorithms = sshclient.PreferredHostKeyAlgorithmsWithLegacy(setupCtx, s.hostKeys, cfg.Host, cfg.Port, cfg.LegacyAlgorithms)
	if dial != nil {
		cfg.DialContext = dial
	} else if s.customBaseDial {
		cfg.DialContext = s.baseDial
	}
	if err := setupCtx.Err(); err != nil {
		return nil, err
	}
	if deadline, ok := setupCtx.Deadline(); ok {
		cfg.SetupTimeout = time.Until(deadline)
	}
	connection, err := s.dialSSH(ctx, cfg)
	cfg.Password, cfg.Passphrase, cfg.Signer = "", "", nil
	if err != nil && setupCtx.Err() != nil {
		return nil, setupCtx.Err()
	}
	return connection, err
}

func (s *Service) sshRuntimeConfig(
	ctx context.Context,
	scope Scope,
	step sshDialStep,
	override sshSecretsOverride,
) (sshclient.Config, error) {
	ep := step.endpoint
	cfg := sshclient.Config{
		Host:             strings.Trim(ep.Host, "[]"),
		Port:             ep.Port,
		User:             ep.User,
		Auth:             ep.Auth,
		LegacyAlgorithms: ep.LegacyAlgorithms,
		KeepAlive:        30 * time.Second,
	}
	if cfg.User == "" {
		current, err := user.Current()
		if err != nil {
			return cfg, err
		}
		cfg.User = current.Username
	}
	if options := ep.SSH; options != nil {
		cfg.KeepAlive = time.Duration(options.KeepAlive) * time.Second
		cfg.HealthCheck = time.Duration(options.HealthCheck) * time.Second
	}
	address := cfg.User + "@" + net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	cfg.KeyboardInteractive = func(userName, instruction string, questions []string, echoes []bool) ([]string, error) {
		answers := make([]string, 0, len(questions))
		for index, question := range questions {
			reply, err := s.promptAuth(ctx, AuthPromptRequest{
				Kind:        AuthPromptKeyboardInteractive,
				Scope:       scope,
				ProfileID:   ep.ID,
				Address:     address,
				Title:       errcode.Key("messageSshInteractiveAuthentication"),
				Detail:      errcode.RawText(instruction + "\n" + question),
				Instruction: instruction,
				Question:    question,
				Echo:        index < len(echoes) && echoes[index],
			})
			if err != nil {
				clear(answers)
				return nil, err
			}
			if !reply.Accepted {
				clear(answers)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, ErrCanceled
			}
			answers = append(answers, reply.Secret)
		}
		return answers, nil
	}

	switch cfg.Auth {
	case "", "password":
		cfg.Auth = "password"
		if override.password != nil {
			cfg.Password = *override.password
			return cfg, nil
		}
		if ep.PasswordSaved && s.secrets != nil {
			secret, err := s.secrets.SessionPassword(ctx, ep.ID, ep.PasswordRevision)
			if err == nil {
				cfg.Password = secret
				return cfg, nil
			}
			if !isSecretNotFound(err) {
				return cfg, errcode.Errorf("messageReadSessionPassword", err)
			}
		}
		reply, err := s.promptAuth(ctx, AuthPromptRequest{
			Kind:      AuthPromptSSHPassword,
			Scope:     scope,
			ProfileID: ep.ID,
			Address:   address,
			Title:     errcode.Key("messageEnterSshPassword"),
		})
		if err != nil {
			return cfg, err
		}
		if !reply.Accepted {
			if ctx.Err() != nil {
				return cfg, ctx.Err()
			}
			return cfg, ErrCanceled
		}
		cfg.Password = reply.Secret

	case "key":
		if s.secrets == nil {
			return cfg, errcode.Errorf("messageReadPrivateKey", ErrSecretNotFound)
		}
		data, err := s.secrets.SSHPrivateKey(ctx, step.key.SecretID)
		if err != nil {
			return cfg, errcode.Errorf("messageReadPrivateKey", err)
		}
		defer clear(data)
		cfg.Signer, err = ssh.ParsePrivateKey(data)
		var encrypted *ssh.PassphraseMissingError
		if err == nil {
			return cfg, nil
		}
		if !errors.As(err, &encrypted) {
			return cfg, errcode.Errorf("messageParsePrivateKey", err)
		}
		if override.passphrase != nil {
			cfg.Passphrase = *override.passphrase
		} else {
			secret, err := s.secrets.SSHKeyPassphrase(ctx, step.key.ID)
			if err != nil && !isSecretNotFound(err) {
				return cfg, errcode.Errorf("messageReadPrivateKeyPassphrase", err)
			}
			cfg.Passphrase = secret
		}
		if cfg.Passphrase == "" {
			reply, err := s.promptAuth(ctx, AuthPromptRequest{
				Kind:      AuthPromptSSHPassphrase,
				Scope:     scope,
				ProfileID: ep.ID,
				Address:   address,
				Title:     errcode.Key("messageEnterPrivateKeyPassphrase"),
			})
			if err != nil {
				return cfg, err
			}
			if !reply.Accepted {
				if ctx.Err() != nil {
					return cfg, ctx.Err()
				}
				return cfg, ErrCanceled
			}
			cfg.Passphrase = reply.Secret
		}
		passBytes := []byte(cfg.Passphrase)
		cfg.Signer, err = ssh.ParsePrivateKeyWithPassphrase(data, passBytes)
		clear(passBytes)
		cfg.Passphrase = ""
		if err != nil {
			return cfg, errcode.Errorf("messageParsePrivateKey", err)
		}

	case "agent":
		// Handled by sshclient.Dial via local ssh-agent.

	default:
		return cfg, errcode.Errorf("messageUnsupportedSshAuthenticationMethod", cfg.Auth)
	}
	return cfg, nil
}

func (s *Service) sshHostKeyCallback(ctx context.Context, scope Scope, profileID string, testOut *ConnectionTestResult) ssh.HostKeyCallback {
	verify := sshclient.KnownHosts(ctx, s.hostKeys, func(hostname, fingerprint, keyType string) bool {
		decision, err := s.promptHostKey(ctx, HostKeyPromptRequest{
			Scope:       scope,
			ProfileID:   profileID,
			Hostname:    hostname,
			Fingerprint: fingerprint,
			KeyType:     keyType,
			Title:       errcode.Key("messageTrustTheServerSHostKey"),
		})
		if err != nil || !decision.Trusted {
			return false
		}
		if testOut != nil {
			testOut.NewHost = true
			testOut.Fingerprint = fingerprint
		}
		return true
	})
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := verify(hostname, remote, key)
		var mismatch *knownhosts.KeyError
		if errors.As(err, &mismatch) && len(mismatch.Want) > 0 {
			return &HostKeyChangedError{
				Old:     ssh.FingerprintSHA256(mismatch.Want[0].Key),
				Current: ssh.FingerprintSHA256(key),
			}
		}
		return err
	}
}

// NewHostRunner returns a hostinfo.Runner backed by one live SSH connection.
func NewHostRunner(connection *sshclient.Connection) hostinfo.Runner {
	return sshHostRunner{connection: connection}
}

type sshHostRunner struct {
	connection *sshclient.Connection
	monitoring bool
}

func (r sshHostRunner) Exec(ctx context.Context, command string) ([]byte, error) {
	return r.connection.Exec(ctx, command)
}

func (r sshHostRunner) ExecCommand(ctx context.Context, command string) (sshclient.ExecResult, error) {
	if r.monitoring {
		result, err := r.connection.ExecMonitor(ctx, command)
		if errors.Is(err, sshclient.ErrMonitorYield) {
			err = hostinfo.ErrSamplingDeferred
		}
		return result, err
	}
	return r.connection.ExecCommand(ctx, command)
}

func (r sshHostRunner) Files(ctx context.Context) (hostinfo.Files, error) {
	if r.monitoring {
		clientCtx, cancel := context.WithCancelCause(ctx)
		client, err := fileclient.NewMonitorSFTP(clientCtx, r.connection, func() {
			cancel(hostinfo.ErrSamplingDeferred)
		})
		if err != nil {
			if errors.Is(err, sshclient.ErrMonitorYield) || errors.Is(context.Cause(clientCtx), hostinfo.ErrSamplingDeferred) {
				err = hostinfo.ErrSamplingDeferred
			}
			cancel(nil)
			return nil, err
		}
		return sftpHostFiles{client: client, cancel: func() { cancel(nil) }, ctx: clientCtx}, nil
	}
	clientCtx, cancel := context.WithCancel(ctx)
	client, err := openSFTPManaged(clientCtx, cancel, r.connection, fileclient.SFTPOptions{})
	if err != nil {
		cancel()
		return nil, err
	}
	return sftpHostFiles{client: client, cancel: cancel, ctx: clientCtx}, nil
}

type sftpHostFiles struct {
	client fileclient.Client
	cancel context.CancelFunc
	ctx    context.Context
}

func (f sftpHostFiles) probeError(err error) error {
	if errors.Is(context.Cause(f.ctx), hostinfo.ErrSamplingDeferred) {
		return hostinfo.ErrSamplingDeferred
	}
	return err
}

func (f sftpHostFiles) StatFilesystem(ctx context.Context, name string) (hostinfo.Usage, error) {
	stats, err := f.client.(fileclient.FilesystemStatter).StatFilesystem(ctx, name)
	return hostinfo.Usage{Total: stats.Total, Free: stats.Free, Reserved: stats.Reserved}, f.probeError(err)
}

func (f sftpHostFiles) ReadFile(ctx context.Context, name string, read func(io.Reader) error) error {
	stream, err := f.client.OpenRead(ctx, name, 0)
	if err != nil {
		return f.probeError(err)
	}
	return f.probeError(errors.Join(read(stream), stream.Close()))
}

func (f sftpHostFiles) Close() error {
	f.cancel()
	return f.client.Close()
}
