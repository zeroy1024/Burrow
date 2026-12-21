package conn

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
)

type promptObserverKey struct{}

type standaloneRouteRef struct {
	scope      Scope
	gatewayIDs []string
	keyIDs     []string
	profileIDs []string
}

type ftpSecretKey struct {
	scope            Scope
	groupID          string
	profileID        string
	host             string
	port             int
	user             string
	auth             string
	passwordSaved    bool
	passwordRevision string
	updatedAtUnix    int64
	routeIdentity    string
}

type trackedFile struct {
	sharesSSHGroup bool
	scope          Scope
	profileID      string
	groupID        string
	gatewayIDs     []string
	keyIDs         []string
	profileRef     []string
	client         fileclient.Client
	cancel         context.CancelFunc
}

func (f *trackedFile) close() {
	f.cancel()
	if f.client != nil {
		f.client.Close()
	}
}

type sshLatencyState struct {
	connection  *sshclient.Connection
	pending     bool
	unsupported bool
	next        time.Time
	updated     time.Time
	elapsed     time.Duration
}

type hostFactsProbe struct {
	connection *sshclient.Connection
	pending    bool
	facts      *hostinfo.Facts
	errText    errcode.Text
}

type connGroup struct {
	id        string
	scope     Scope
	profileID string
	endpoint  profile.Endpoint
	plan      sshDialPlan
	planKey   string

	ctx    context.Context
	cancel context.CancelFunc
	closed bool

	// transport is strictly serialized under Service.mu.
	transport sshsession.Group

	activeShells map[*sshsession.Shell]struct{}
	activeExecs  int
	activeFiles  int
	lastErr      error
	serverVer    string

	latency sshLatencyState
	facts   hostFactsProbe

	forwards []*forwardEntry
}

func (g *connGroup) isActiveLocked() bool {
	if g.closed {
		return false
	}
	return g.transport.Connecting() ||
		g.transport.Connection() != nil ||
		len(g.activeShells) > 0 ||
		g.activeExecs > 0 ||
		g.activeFiles > 0 ||
		g.hasRunningForwardLocked()
}

func (g *connGroup) hasRunningForwardLocked() bool {
	for _, f := range g.forwards {
		if f.run != nil {
			return true
		}
	}
	return false
}

func (g *connGroup) liveServicesLocked() *sshsession.ShellServices {
	for sh := range g.activeShells {
		if svc := sh.Services(); svc != nil && svc.Context().Err() == nil {
			return svc
		}
	}
	return nil
}

func (g *connGroup) matchesFilterLocked(filter RefFilter) bool {
	if filter.Scope != "" && g.scope != filter.Scope {
		return false
	}
	if filter.ProfileID != "" && !g.referencesProfileLocked(filter.ProfileID) {
		return false
	}
	if filter.GatewayID != "" && !g.referencesGatewayLocked(filter.GatewayID) {
		return false
	}
	if filter.KeyID != "" && !g.referencesKeyLocked(filter.KeyID) {
		return false
	}
	return true
}

func (g *connGroup) referencesProfileAsHopLocked(profileID string) bool {
	for _, hop := range g.plan.route {
		if hop.SSH != nil && hop.SSH.ID == profileID {
			return true
		}
	}
	return false
}

func (g *connGroup) referencesProfileLocked(profileID string) bool {
	if g.profileID == profileID || g.endpoint.ID == profileID {
		return true
	}
	for _, step := range g.plan.steps {
		if step.endpoint.ID == profileID {
			return true
		}
	}
	return g.referencesProfileAsHopLocked(profileID)
}

func (g *connGroup) referencesGatewayLocked(gatewayID string) bool {
	for _, hop := range g.plan.route {
		if hop.ID == gatewayID {
			return true
		}
	}
	return false
}

func (g *connGroup) referencesKeyLocked(keyID string) bool {
	if g.endpoint.KeyID == keyID {
		return true
	}
	for _, step := range g.plan.steps {
		if step.endpoint.KeyID == keyID || step.key.ID == keyID {
			return true
		}
	}
	for _, hop := range g.plan.route {
		if hop.SSH != nil && hop.SSH.KeyID == keyID {
			return true
		}
	}
	return false
}

// Service is the single synchronized owner of Burrow's live SSH, SFTP, FTP,
// gateway pool, and port-forwarding state.
type Service struct {
	checkAdmission   func() error
	extensionEnabled func(id string) bool
	defaultGatewayID func() string

	ctx    context.Context
	cancel context.CancelFunc

	secrets       SecretProvider
	hostKeys      sshclient.HostKeyStore
	prompter      Prompter
	onDirty       func()
	onPromptState atomic.Pointer[func(ctx context.Context, waiting bool, detail errcode.Text)]
	onHostFacts   func(key string, facts hostinfo.Facts)

	setupTimeout  time.Duration
	latencyGap    time.Duration
	latencyMaxAge time.Duration

	dialSSH        func(ctx context.Context, cfg sshclient.Config) (*sshclient.Connection, error)
	transports     map[string]TransportDriver
	overlayDrivers map[string]overlayDriver
	dialFTP        func(ctx context.Context, cfg fileclient.FTPConfig) (fileclient.Client, error)
	openSFTP       func(ctx context.Context, conn *sshclient.Connection, opts fileclient.SFTPOptions) (fileclient.Client, error)
	customOpenSFTP bool
	baseDial       DialFunc
	customBaseDial bool

	gatewayPool *gatewayPool

	mu               sync.Mutex
	closed           bool
	backgrounded     bool
	rev              uint64
	nextID           uint64
	credentialEpoch  uint64
	workers          sync.WaitGroup
	groups           map[Scope]map[string]*connGroup
	activeFiles      map[*trackedFile]struct{}
	standaloneRoutes map[*standaloneRouteRef]struct{}
	ftpSecrets       map[ftpSecretKey]string
}

// New constructs a headless Service instance.
func New(opts Options) *Service {
	parent := opts.ParentContext
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	setupTimeout := opts.SetupTimeout
	if setupTimeout <= 0 {
		setupTimeout = defaultSetupTimeout
	}
	latencyGap := opts.LatencyInterval
	if latencyGap <= 0 {
		latencyGap = defaultLatencyInterval
	}
	latencyMaxAge := opts.LatencyMaxAge
	if latencyMaxAge <= 0 {
		latencyMaxAge = max(defaultLatencyMaxAge, 2*latencyGap)
	}
	dialSSH := opts.DialSSH
	if dialSSH == nil {
		dialSSH = sshclient.Dial
	}
	dialFTP := opts.DialFTP
	if dialFTP == nil {
		dialFTP = fileclient.DialFTP
	}
	openSFTP := opts.OpenSFTP
	customOpenSFTP := openSFTP != nil
	if openSFTP == nil {
		openSFTP = defaultOpenSFTP
	}
	baseDial := opts.BaseDialContext
	customBaseDial := baseDial != nil
	if baseDial == nil {
		baseDial = defaultBaseDial
	}

	s := &Service{
		checkAdmission:   opts.CheckAdmission,
		extensionEnabled: opts.ExtensionEnabled,
		defaultGatewayID: opts.DefaultGatewayID,
		ctx:              ctx,
		cancel:           cancel,
		secrets:          opts.Secrets,
		hostKeys:         opts.HostKeys,
		prompter:         opts.Prompter,
		onDirty:          opts.OnDirty,
		onHostFacts:      opts.OnHostFacts,
		setupTimeout:     setupTimeout,
		latencyGap:       latencyGap,
		latencyMaxAge:    latencyMaxAge,
		dialSSH:          dialSSH,
		overlayDrivers:   map[string]overlayDriver{"wireguard": wireGuardDriver(opts), "easytier": meshDriver(opts), "zerotier": meshDriver(opts), "tailscale": meshDriver(opts)},
		dialFTP:          dialFTP,
		openSFTP:         openSFTP,
		customOpenSFTP:   customOpenSFTP,
		baseDial:         baseDial,
		customBaseDial:   customBaseDial,
		groups:           make(map[Scope]map[string]*connGroup),
		activeFiles:      make(map[*trackedFile]struct{}),
		standaloneRoutes: make(map[*standaloneRouteRef]struct{}),
		ftpSecrets:       make(map[ftpSecretKey]string),
	}
	s.gatewayPool = newGatewayPool(ctx, s.markDirty)
	s.registerDefaultTransports(opts)
	if opts.OnPromptState != nil {
		s.SetPromptStateHook(opts.OnPromptState)
	}
	return s
}

// SetPromptStateHook installs or replaces the callback observing interactive
// prompt wait transitions (such as MCP waiting_user audit timeline updates).
func (s *Service) SetPromptStateHook(fn func(ctx context.Context, waiting bool, detail errcode.Text)) {
	if fn == nil {
		s.onPromptState.Store(nil)
		return
	}
	f := fn
	s.onPromptState.Store(&f)
}

func (s *Service) notifyPromptState(ctx context.Context, waiting bool, detail errcode.Text) {
	if p := s.onPromptState.Load(); p != nil && *p != nil {
		(*p)(ctx, waiting, detail)
	}
}

func (s *Service) checkOpen() error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed || s.ctx.Err() != nil {
		return ErrServiceClosed
	}
	if s.checkAdmission != nil {
		return s.checkAdmission()
	}
	return nil
}

func (s *Service) notifyDirty() {
	if s.onDirty != nil {
		s.onDirty()
	}
}

func (s *Service) markDirty() {
	s.mu.Lock()
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
}

// runSerialized executes fn under Service.mu, bumps rev, and notifies OnDirty
// outside the mutex.
func (s *Service) runSerialized(fn func()) {
	s.mu.Lock()
	fn()
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
}

// postSerialized is passed to session.Dial.Run and session.Shell.Open as their
// single-owner dispatch callback.
func (s *Service) postSerialized(fn func()) {
	s.runSerialized(fn)
}

func (s *Service) goWorkerLocked(fn func()) bool {
	if s.closed {
		return false
	}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		fn()
	}()
	return true
}

func (s *Service) nextSequenceLocked() uint64 {
	s.nextID++
	return s.nextID
}

func (s *Service) scopeGroupsLocked(scope Scope) map[string]*connGroup {
	m := s.groups[scope]
	if m == nil {
		m = make(map[string]*connGroup)
		s.groups[scope] = m
	}
	return m
}

func (s *Service) findGroupLocked(scope Scope, groupID string) *connGroup {
	scope = normalizeScope(scope)
	m := s.groups[scope]
	if m == nil {
		return nil
	}
	return m[groupID]
}

func (s *Service) pruneGroupIfIdleLocked(g *connGroup) {
	if g == nil || g.closed || g.isActiveLocked() {
		return
	}
	if m := s.groups[g.scope]; m != nil && m[g.id] == g {
		delete(m, g.id)
		g.closed = true
		g.cancel()
	}
}

func (s *Service) closeGroupLocked(g *connGroup) *sshclient.Connection {
	if g == nil || g.closed {
		return nil
	}
	g.closed = true
	if m := s.groups[g.scope]; m != nil && m[g.id] == g {
		delete(m, g.id)
	}
	g.cancel()
	for _, f := range g.forwards {
		f.stopLocked()
	}
	for sh := range g.activeShells {
		sh.Close()
	}
	clear(g.activeShells)
	return g.transport.Connection()
}

func (s *Service) trackStandaloneRoute(scope Scope, route []profile.GatewayHop, steps []sshDialStep) (func(), bool) {
	ref := &standaloneRouteRef{scope: normalizeScope(scope)}
	for _, hop := range route {
		ref.gatewayIDs = append(ref.gatewayIDs, hop.ID)
		if hop.SSH != nil {
			if hop.SSH.ID != "" {
				ref.profileIDs = append(ref.profileIDs, hop.SSH.ID)
			}
			if hop.SSH.KeyID != "" {
				ref.keyIDs = append(ref.keyIDs, hop.SSH.KeyID)
			}
		}
	}
	for _, step := range steps {
		if step.endpoint.ID != "" && !slices.Contains(ref.profileIDs, step.endpoint.ID) {
			ref.profileIDs = append(ref.profileIDs, step.endpoint.ID)
		}
		if step.key.ID != "" && !slices.Contains(ref.keyIDs, step.key.ID) {
			ref.keyIDs = append(ref.keyIDs, step.key.ID)
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, false
	}
	s.standaloneRoutes[ref] = struct{}{}
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()

	return sync.OnceFunc(func() {
		s.mu.Lock()
		delete(s.standaloneRoutes, ref)
		s.rev++
		s.mu.Unlock()
		s.notifyDirty()
	}), true
}

// HasGatewayRefForProfile atomically reports whether any active connection
// group, non-shared file client, or standalone gateway route across all scopes
// currently uses profileID as an SSH jump hop.
func (s *Service) HasGatewayRefForProfile(profileID string) bool {
	if profileID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, groups := range s.groups {
		for _, g := range groups {
			if g.isActiveLocked() && g.referencesProfileAsHopLocked(profileID) {
				return true
			}
		}
	}
	for f := range s.activeFiles {
		if f.sharesSSHGroup {
			continue
		}
		if slices.Contains(f.profileRef, profileID) {
			return true
		}
	}
	for r := range s.standaloneRoutes {
		if slices.Contains(r.profileIDs, profileID) {
			return true
		}
	}
	return false
}

// ActiveGatewayIDs returns the set of gateway IDs currently referenced by any
// active connection group, non-shared file client, or standalone gateway route
// across all scopes under a single lock acquisition.
func (s *Service) ActiveGatewayIDs() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	live := map[string]bool{}
	for _, groups := range s.groups {
		for _, g := range groups {
			if !g.isActiveLocked() {
				continue
			}
			for _, hop := range g.plan.route {
				if hop.ID != "" {
					live[hop.ID] = true
				}
			}
		}
	}
	for f := range s.activeFiles {
		if f.sharesSSHGroup {
			continue
		}
		for _, id := range f.gatewayIDs {
			if id != "" {
				live[id] = true
			}
		}
	}
	for r := range s.standaloneRoutes {
		for _, id := range r.gatewayIDs {
			if id != "" {
				live[id] = true
			}
		}
	}
	return live
}

// RefCount returns the total number of active connection references matching
// filter across ScopeTerminal, ScopeMCP, active file clients, and standalone
// gateway dialer leases.
func (s *Service) RefCount(filter RefFilter) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	count := 0
	for scope, groups := range s.groups {
		if filter.Scope != "" && scope != filter.Scope {
			continue
		}
		for _, g := range groups {
			if g.isActiveLocked() && g.matchesFilterLocked(filter) {
				count++
			}
		}
	}
	for f := range s.activeFiles {
		if f.sharesSSHGroup {
			continue
		}
		if filter.Scope != "" && f.scope != filter.Scope {
			continue
		}
		if filter.ProfileID != "" && f.profileID != filter.ProfileID && !slices.Contains(f.profileRef, filter.ProfileID) {
			continue
		}
		if filter.GatewayID != "" && !slices.Contains(f.gatewayIDs, filter.GatewayID) {
			continue
		}
		if filter.KeyID != "" && !slices.Contains(f.keyIDs, filter.KeyID) {
			continue
		}
		count++
	}
	for r := range s.standaloneRoutes {
		if filter.Scope != "" && r.scope != filter.Scope {
			continue
		}
		if filter.ProfileID != "" && !slices.Contains(r.profileIDs, filter.ProfileID) {
			continue
		}
		if filter.GatewayID != "" && !slices.Contains(r.gatewayIDs, filter.GatewayID) {
			continue
		}
		if filter.KeyID != "" && !slices.Contains(r.keyIDs, filter.KeyID) {
			continue
		}
		count++
	}
	return count
}

// CloseGroup closes one connection group in scope along with its shells,
// forwards, and SFTP file clients. Other scopes are never affected.
func (s *Service) CloseGroup(scope Scope, groupID string) {
	scope = normalizeScope(scope)
	var conns []*sshclient.Connection
	var files []*trackedFile

	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	clearedSecrets := false
	if g != nil {
		if conn := s.closeGroupLocked(g); conn != nil {
			conns = append(conns, conn)
		}
	}
	if groupID != "" {
		for f := range s.activeFiles {
			if f.scope == scope && f.groupID == groupID {
				files = append(files, f)
				delete(s.activeFiles, f)
			}
		}
		for k := range s.ftpSecrets {
			if k.scope == scope && k.groupID == groupID {
				delete(s.ftpSecrets, k)
				clearedSecrets = true
			}
		}
	}
	if g != nil || len(files) > 0 || clearedSecrets {
		s.rev++
	}
	s.mu.Unlock()

	for _, f := range files {
		f.close()
	}
	for _, conn := range conns {
		conn.Close()
	}
	if len(conns) > 0 || len(files) > 0 || g != nil {
		s.notifyDirty()
	}
}

// CloseByProfile closes all active groups and file clients matching profileID
// (as target or SSH jump hop) and clears cached FTP secrets for that profile.
// If scopes is empty, all scopes are closed; otherwise only listed scopes.
func (s *Service) CloseByProfile(profileID string, scopes ...Scope) {
	if profileID == "" {
		return
	}
	scopeMatch := func(sc Scope) bool {
		if len(scopes) == 0 {
			return true
		}
		for _, want := range scopes {
			if normalizeScope(want) == sc {
				return true
			}
		}
		return false
	}

	var conns []*sshclient.Connection
	var files []*trackedFile
	changed := false

	s.mu.Lock()
	for sc, groups := range s.groups {
		if !scopeMatch(sc) {
			continue
		}
		for _, g := range slices.Collect(mapValues(groups)) {
			if g.referencesProfileLocked(profileID) {
				changed = true
				if conn := s.closeGroupLocked(g); conn != nil {
					conns = append(conns, conn)
				}
			}
		}
	}
	for f := range s.activeFiles {
		if !scopeMatch(f.scope) {
			continue
		}
		if f.profileID == profileID || slices.Contains(f.profileRef, profileID) {
			changed = true
			files = append(files, f)
			delete(s.activeFiles, f)
		}
	}
	for k := range s.ftpSecrets {
		if scopeMatch(k.scope) && k.profileID == profileID {
			delete(s.ftpSecrets, k)
			changed = true
		}
	}
	s.credentialEpoch++
	if changed {
		s.rev++
	}
	s.mu.Unlock()

	for _, f := range files {
		f.close()
	}
	for _, conn := range conns {
		conn.Close()
	}
	if changed {
		s.notifyDirty()
	}
}

// CloseScope closes every active group, shell, forward, file client, and cached
// FTP secret belonging to scope while leaving other scopes untouched.
func (s *Service) CloseScope(scope Scope) {
	scope = normalizeScope(scope)
	var conns []*sshclient.Connection
	var files []*trackedFile
	changed := false

	s.mu.Lock()
	if groups := s.groups[scope]; len(groups) > 0 {
		for _, g := range slices.Collect(mapValues(groups)) {
			changed = true
			if conn := s.closeGroupLocked(g); conn != nil {
				conns = append(conns, conn)
			}
		}
		delete(s.groups, scope)
	}
	for f := range s.activeFiles {
		if f.scope == scope {
			changed = true
			files = append(files, f)
			delete(s.activeFiles, f)
		}
	}
	for k := range s.ftpSecrets {
		if k.scope == scope {
			delete(s.ftpSecrets, k)
			changed = true
		}
	}
	s.credentialEpoch++
	if changed {
		s.rev++
	}
	s.mu.Unlock()

	for _, f := range files {
		f.close()
	}
	for _, conn := range conns {
		conn.Close()
	}
	if changed {
		s.notifyDirty()
	}
}

// ClearCachedPassword wipes in-memory cached FTP passwords for profileID (or
// all profiles if profileID is empty) and invalidates any in-flight FTP auth
// from resurrecting stale secrets.
func (s *Service) ClearCachedPassword(profileID string) {
	s.mu.Lock()
	s.credentialEpoch++
	if profileID == "" {
		clear(s.ftpSecrets)
	} else {
		for k := range s.ftpSecrets {
			if k.profileID == profileID {
				delete(s.ftpSecrets, k)
			}
		}
	}
	s.mu.Unlock()
}

// OnBackground notifies Service that the host app entered the background
// (mobile/Pad lifecycle). It suppresses background latency probes and prunes
// already-dead transports without forcibly killing still-live connections.
func (s *Service) OnBackground() {
	changed := s.pruneDeadTransports(true)
	if changed {
		s.notifyDirty()
	}
}

// OnForeground notifies Service that the host app returned to the foreground.
// It re-enables latency probing, checks and prunes any transports/gateways that
// died while suspended, and resets stale latency windows.
func (s *Service) OnForeground() {
	changed := s.pruneDeadTransports(false)
	if changed {
		s.notifyDirty()
	}
}

func (s *Service) pruneDeadTransports(backgrounded bool) bool {
	var deadFiles []*trackedFile
	var deadConns []*sshclient.Connection

	s.mu.Lock()
	changed := s.backgrounded != backgrounded
	s.backgrounded = backgrounded

	for _, groups := range s.groups {
		for _, g := range slices.Collect(mapValues(groups)) {
			if conn := g.transport.Connection(); conn != nil {
				select {
				case <-conn.Done():
					// Transport died while suspended; tear down stale shells/forwards.
					if c := s.closeGroupLocked(g); c != nil {
						deadConns = append(deadConns, c)
					}
					changed = true
					continue
				default:
				}
			}
			if !backgrounded {
				// Clear stale latency timestamp on resume so fresh RTT is sampled.
				if !g.latency.updated.IsZero() {
					g.latency.updated = time.Time{}
					g.latency.next = time.Time{}
					changed = true
				}
			}
			if !g.isActiveLocked() {
				s.pruneGroupIfIdleLocked(g)
				changed = true
			}
		}
	}
	for f := range s.activeFiles {
		if f.client == nil {
			continue
		}
		select {
		case <-f.client.Done():
			deadFiles = append(deadFiles, f)
			delete(s.activeFiles, f)
			changed = true
		default:
		}
	}
	if changed {
		s.rev++
	}
	s.mu.Unlock()

	if s.gatewayPool.pruneDead() {
		s.mu.Lock()
		s.rev++
		s.mu.Unlock()
		changed = true
	}

	for _, f := range deadFiles {
		f.close()
	}
	for _, c := range deadConns {
		c.Close()
	}
	return changed
}

// CloseAll shuts down all scopes, groups, shells, forwards, file clients,
// gateway pool transports, and waits for all background workers to exit cleanly.
// CloseAll is idempotent.
func (s *Service) CloseAll() {
	var conns []*sshclient.Connection
	var files []*trackedFile

	s.mu.Lock()
	alreadyClosed := s.closed
	s.closed = true
	s.credentialEpoch++
	for _, groups := range s.groups {
		for _, g := range slices.Collect(mapValues(groups)) {
			if conn := s.closeGroupLocked(g); conn != nil {
				conns = append(conns, conn)
			}
		}
	}
	clear(s.groups)
	for f := range s.activeFiles {
		files = append(files, f)
		delete(s.activeFiles, f)
	}
	clear(s.standaloneRoutes)
	clear(s.ftpSecrets)
	if !alreadyClosed {
		s.rev++
	}
	s.mu.Unlock()

	s.cancel()
	if pq, ok := s.prompter.(*PromptQueue); ok && pq != nil {
		pq.CancelAll()
	}
	for _, f := range files {
		f.close()
	}
	for _, conn := range conns {
		conn.Close()
	}
	s.gatewayPool.closeAll()
	s.workers.Wait()

	if !alreadyClosed {
		s.notifyDirty()
	}
}

// GroupSnapshot returns an immutable snapshot for one connection group in scope.
func (s *Service) GroupSnapshot(scope Scope, groupID string) (GroupSnapshot, bool) {
	scope = normalizeScope(scope)
	now := time.Now()
	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil {
		s.mu.Unlock()
		return GroupSnapshot{}, false
	}
	snap := s.groupSnapshotLocked(g, now)
	s.mu.Unlock()
	return snap, true
}

// Snapshot returns an immutable, deep-copied snapshot of all active groups,
// forwards, latencies, facts, and gateway pool entries.
func (s *Service) Snapshot() Snapshot {
	now := time.Now()
	s.mu.Lock()
	snap := Snapshot{
		Rev:          s.rev,
		Backgrounded: s.backgrounded,
	}
	for _, groups := range s.groups {
		for _, g := range groups {
			snap.Groups = append(snap.Groups, s.groupSnapshotLocked(g, now))
		}
	}
	s.mu.Unlock()

	slices.SortFunc(snap.Groups, func(a, b GroupSnapshot) int {
		if c := cmp.Compare(string(a.Scope), string(b.Scope)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	snap.GatewayEntries, snap.ActiveGatewayUses, snap.ActiveKeyUses = s.gatewayPool.snapshot()
	return snap
}

func (s *Service) groupSnapshotLocked(g *connGroup, now time.Time) GroupSnapshot {
	conn := g.transport.Connection()
	connecting := g.transport.Connecting()
	connected := conn != nil
	state := StateIdle
	switch {
	case connected:
		state = StateConnected
	case connecting:
		state = StateConnecting
	case g.lastErr != nil:
		state = StateFailed
	default:
		state = StateDisconnected
	}

	latencyMS := -1
	latencyKnown := false
	if connected && g.latency.connection == conn && !g.latency.updated.IsZero() && now.Sub(g.latency.updated) < s.latencyMaxAge {
		latencyMS = int(g.latency.elapsed.Milliseconds())
		latencyKnown = true
	}

	forwards := make([]ForwardSnapshot, 0, len(g.forwards))
	for _, f := range g.forwards {
		forwards = append(forwards, f.snapshotLocked(g.scope, g.id))
	}

	return GroupSnapshot{
		ID:                 g.id,
		Scope:              g.scope,
		ProfileID:          g.profileID,
		State:              state,
		Generation:         g.transport.Generation(),
		Connecting:         connecting,
		Connected:          connected,
		ActiveShells:       len(g.activeShells),
		ActiveFiles:        g.activeFiles,
		ActiveExecs:        g.activeExecs,
		QueueLength:        g.transport.QueueLength(),
		ServerVersion:      g.serverVer,
		LatencyMS:          latencyMS,
		LatencyKnown:       latencyKnown,
		LatencyUnsupported: g.latency.unsupported,
		LatencyUpdatedAt:   g.latency.updated,
		Facts:              cloneFacts(g.facts.facts),
		FactsPending:       g.facts.pending,
		FactsError:         g.facts.errText,
		Forwards:           forwards,
		LastError:          errcode.FromError(g.lastErr),
	}
}

func (s *Service) promptAuth(ctx context.Context, req AuthPromptRequest) (AuthPromptReply, error) {
	if s.prompter == nil {
		return AuthPromptReply{}, ErrCanceled
	}
	promptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopServiceCancel := context.AfterFunc(s.ctx, cancel)
	defer stopServiceCancel()

	endObserve := s.beginPromptObserve(ctx, req.Title)
	defer endObserve()

	reply, err := s.prompter.PromptAuth(promptCtx, req)
	if err != nil {
		if ctx.Err() != nil {
			return AuthPromptReply{}, ctx.Err()
		}
		if s.ctx.Err() != nil {
			return AuthPromptReply{}, ErrServiceClosed
		}
		return AuthPromptReply{}, err
	}
	return reply, nil
}

func (s *Service) promptHostKey(ctx context.Context, req HostKeyPromptRequest) (HostKeyDecision, error) {
	if s.prompter == nil {
		return HostKeyDecision{}, ErrCanceled
	}
	promptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopServiceCancel := context.AfterFunc(s.ctx, cancel)
	defer stopServiceCancel()

	endObserve := s.beginPromptObserve(ctx, req.Title)
	defer endObserve()

	decision, err := s.prompter.PromptHostKey(promptCtx, req)
	if err != nil {
		if ctx.Err() != nil {
			return HostKeyDecision{}, ctx.Err()
		}
		if s.ctx.Err() != nil {
			return HostKeyDecision{}, ErrServiceClosed
		}
		return HostKeyDecision{}, err
	}
	return decision, nil
}

func (s *Service) beginPromptObserve(ctx context.Context, detail errcode.Text) func() {
	var obs func(bool, errcode.Text)
	if fn, ok := ctx.Value(promptObserverKey{}).(func(bool, errcode.Text)); ok {
		obs = fn
	}
	if obs != nil {
		obs(true, detail)
	}
	s.notifyPromptState(ctx, true, detail)
	return sync.OnceFunc(func() {
		if obs != nil {
			obs(false, detail)
		}
		s.notifyPromptState(ctx, false, detail)
	})
}

func (s *Service) nextEphemeralID(prefix string) string {
	s.mu.Lock()
	seq := s.nextSequenceLocked()
	s.mu.Unlock()
	return prefix + strconv.FormatUint(seq, 10)
}

func mapValues[K comparable, V any](m map[K]V) func(func(V) bool) {
	return func(yield func(V) bool) {
		for _, v := range m {
			if !yield(v) {
				return
			}
		}
	}
}
