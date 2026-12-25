package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/agenttools"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

// Options configures a desktop MCP Service.
type Options struct {
	ApprovalTimeout             time.Duration
	InteractiveApproverAttached bool
	OnStartFault                func(error)
}

type runningServer struct {
	listener net.Listener
	server   *http.Server
	port     int
}

type authRateLimiter struct {
	mu         sync.Mutex
	tokens     float64
	burst      float64
	ratePerSec float64
	last       time.Time
}

func newAuthRateLimiter(burst int, ratePerSec float64) *authRateLimiter {
	return &authRateLimiter{tokens: float64(burst), burst: float64(burst), ratePerSec: ratePerSec, last: time.Now()}
}

func (l *authRateLimiter) refillLocked(now time.Time) {
	if now.After(l.last) {
		l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.ratePerSec)
		l.last = now
	}
}

func (l *authRateLimiter) limited() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refillLocked(time.Now())
	return l.tokens < 1
}

func (l *authRateLimiter) penalize() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refillLocked(time.Now())
	l.tokens = max(0, l.tokens-1)
}

// Service owns the desktop MCP HTTP listener, key auth cache, confirmation
// gate, and lightweight live output store.
type Service struct {
	app          *app.App
	runtime      *agenttools.Runtime
	approvals    *ApprovalGate
	live         *LiveStore
	version      string
	onStartFault func(error)
	lifecycle    *app.LifecycleHooks

	controlMu      sync.Mutex
	quitWasRunning bool

	mu          sync.RWMutex
	config      Config
	server      *runningServer
	started     time.Time
	lastErr     error
	rev         uint64
	connections []Connection
	closing     bool
	closed      atomic.Bool
	accepting   atomic.Bool
	dataRev     atomic.Uint64

	authKeyMu  sync.RWMutex
	activeKeys map[string][32]byte
	authSlots  chan struct{}
	httpSlots  chan struct{}
	callSlots  chan struct{}
	authLimit  *authRateLimiter

	serveWG    sync.WaitGroup
	inFlightWG sync.WaitGroup
	pruneOnce  sync.Once
	pruneStop  chan struct{}
	pruneWG    sync.WaitGroup
	closeOnce  sync.Once
	closeErr   error
}

var _ Controller = (*Service)(nil)

// New constructs and attaches a desktop MCP Service to a booted *app.App.
func New(a *app.App, opts Options) (*Service, error) {
	if a == nil {
		return nil, errors.New("app is required")
	}
	version := a.Capabilities().AppVersion
	if version == "" {
		version = "dev"
	}

	s := &Service{
		app:          a,
		runtime:      agenttools.New(a),
		version:      version,
		onStartFault: opts.OnStartFault,
		config:       DefaultConfig(),
		activeKeys:   make(map[string][32]byte),
		authSlots:    make(chan struct{}, 16),
		httpSlots:    make(chan struct{}, 32),
		callSlots:    make(chan struct{}, 8),
		authLimit:    newAuthRateLimiter(20, 10),
		pruneStop:    make(chan struct{}),
	}
	s.approvals = NewApprovalGate(opts.ApprovalTimeout, opts.InteractiveApproverAttached, s.markDirty)
	s.live = NewLiveStore(s.markDirty)

	ctx := a.Context()
	if data, found, err := a.MCPReadConfig(ctx); err != nil {
		s.cleanupInit()
		return nil, err
	} else if found {
		if err := json.Unmarshal(data, &s.config); err != nil {
			s.cleanupInit()
			return nil, fmt.Errorf("read MCP settings: %w", err)
		}
		if !s.config.ValidSettings() {
			s.config = DefaultConfig()
		}
	}
	if err := a.MCPInterruptOperations(ctx); err != nil {
		s.cleanupInit()
		return nil, err
	}
	if keys, err := a.MCPKeys(ctx); err == nil {
		for _, k := range keys {
			s.cacheActiveKey(k)
		}
	}
	if a.BusinessReady() {
		if conns, err := s.runtime.Connections(ctx); err == nil {
			s.setCachedConnections(conns)
		}
	}

	s.lifecycle = &app.LifecycleHooks{
		Ready:       s.startOnReady,
		Suspend:     s.suspend,
		PrepareQuit: s.prepareQuit,
		QuitAborted: s.quitAborted,
		Close:       s.Close,
	}
	if err := a.AttachLifecycle(s.lifecycle); err != nil {
		s.cleanupInit()
		return nil, err
	}
	return s, nil
}

func (s *Service) cleanupInit() {
	s.approvals.Close()
	s.live.Close()
}

func (s *Service) markDataDirty() {
	s.dataRev.Add(1)
	s.markDirty()
}

func (s *Service) markDirty() {
	s.mu.Lock()
	s.rev++
	s.mu.Unlock()
	if s.app != nil {
		s.app.NotifyDirty(app.TopicMCP)
	}
}

func (s *Service) DataRevision() uint64 { return s.dataRev.Load() }

func (s *Service) Accepting() bool {
	if s.closed.Load() || s.app == nil {
		return false
	}
	return s.app.BusinessReady() && s.accepting.Load()
}

func (s *Service) RuntimeStatus() (Config, bool, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.config
	if s.server != nil && s.server.port > 0 {
		cfg.Port = s.server.port
	}
	return cfg, s.server != nil, s.started
}

func (s *Service) StatusSnapshot() StatusSnapshot {
	s.mu.RLock()
	cfg := s.config
	running := s.server != nil
	if running && s.server.port > 0 {
		cfg.Port = s.server.port
	}
	started := s.started
	lastErr := ""
	if s.lastErr != nil {
		lastErr = s.lastErr.Error()
	}
	rev := s.rev
	connCount := len(s.connections)
	s.mu.RUnlock()

	return StatusSnapshot{
		Rev:              rev,
		Config:           cfg,
		Running:          running,
		Accepting:        s.Accepting(),
		StartedAt:        started,
		LastError:        lastErr,
		ConnectionCount:  connCount,
		PendingApprovals: s.approvals.Len(),
		RunningOps:       s.live.RunningCount(),
	}
}

func (s *Service) setCachedConnections(conns []Connection) {
	s.mu.Lock()
	s.connections = slices.Clone(conns)
	s.mu.Unlock()
}

func (s *Service) ConnectionsSnapshot() []Connection {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.connections)
}

func (s *Service) RefreshConnections(ctx context.Context) ([]Connection, error) {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return nil, err
	}
	conns, err := s.runtime.Connections(ctx)
	if err != nil {
		return nil, err
	}
	s.setCachedConnections(conns)
	return slices.Clone(conns), nil
}

func (s *Service) GrantTemplates() []GrantTemplate {
	connections := s.ConnectionsSnapshot()
	byID := make(map[string]Connection, len(connections))
	for _, c := range connections {
		byID[c.ID] = c
	}
	var grants []GrantTemplate
	indices := make(map[string]int, len(connections))
	for _, item := range connections {
		id := item.DisplayID()
		index, found := indices[id]
		if !found {
			primary := byID[id]
			index = len(grants)
			indices[id] = index
			grants = append(grants, GrantTemplate{
				ConnectionID:   id,
				EndpointDigest: primary.Identity,
				Name:           primary.Name,
				Protocol:       primary.Protocol,
				Endpoint:       primary.User + "@" + net.JoinHostPort(primary.Host, strconv.Itoa(primary.Port)),
				SupportsFiles:  primary.Supports(agenttools.CapabilityRead),
				SupportsSSH:    primary.Supports(agenttools.CapabilityExec),
				Sources:        []Grant{{ConnectionID: id, EndpointDigest: primary.Identity}},
			})
		}
		if item.ID != id {
			grants[index].Sources = append(grants[index].Sources, Grant{
				ConnectionID:   item.ID,
				EndpointDigest: item.Identity,
			})
		}
	}
	return grants
}

// ---------- Lifecycle ----------

func (s *Service) checkReady(ctx context.Context) error {
	if s.closed.Load() {
		return ErrServiceClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if s.app == nil || !s.app.BusinessReady() {
		return ErrAppUnavailable
	}
	return nil
}

func (s *Service) Start(ctx context.Context) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.startLocked(ctx)
}

func (s *Service) startLocked(ctx context.Context) error {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	if _, err := s.RefreshConnections(ctx); err != nil {
		return err
	}

	s.mu.Lock()
	if s.server != nil {
		s.mu.Unlock()
		return nil
	}
	cfg := s.config
	s.mu.Unlock()

	host := CanonicalLoopbackHost(cfg.Host)
	if host == "" {
		return errcode.New("messageMcpCurrentlyOnlySupportsListeningOnALocalLoopbackAddress")
	}
	addr := net.JoinHostPort(host, strconv.Itoa(cfg.Port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Lock()
		s.lastErr = err
		s.mu.Unlock()
		s.markDirty()
		return err
	}
	actualPort := cfg.Port
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
		actualPort = tcpAddr.Port
	}
	httpSrv := s.newHTTPServer(cfg, actualPort)
	running := &runningServer{listener: listener, server: httpSrv, port: actualPort}

	s.mu.Lock()
	s.server = running
	s.started = time.Now()
	s.lastErr = nil
	s.closing = false
	s.accepting.Store(true)
	s.mu.Unlock()

	s.serveWG.Add(1)
	go func() {
		defer s.serveWG.Done()
		err := httpSrv.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			if s.server == running {
				s.lastErr = err
				s.server = nil
				s.accepting.Store(false)
			}
			s.mu.Unlock()
			s.markDirty()
		}
	}()

	s.startAutoPrune()
	s.markDirty()
	return nil
}

func (s *Service) StartIfEnabled(ctx context.Context) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if s.closed.Load() || !s.app.BusinessReady() {
		return nil
	}
	s.mu.RLock()
	cfg := s.config
	s.mu.RUnlock()
	if cfg.AutoPrune {
		s.startAutoPrune()
	}
	if !cfg.Enabled {
		return nil
	}
	return s.startLocked(ctx)
}

func (s *Service) Stop(ctx context.Context) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.stopLocked(ctx)
}

func (s *Service) stopLocked(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.accepting.Store(false)
	s.approvals.CancelAll()

	s.mu.Lock()
	running := s.server
	s.server = nil
	s.closing = true
	s.mu.Unlock()

	var shutdownErr error
	if running != nil {
		graceCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		shutdownErr = running.server.Shutdown(graceCtx)
		cancel()
		if shutdownErr != nil {
			_ = running.server.Close()
			if errors.Is(shutdownErr, context.DeadlineExceeded) {
				shutdownErr = nil
			}
		}
	}
	s.runtime.CloseConnections()
	s.serveWG.Wait()
	s.inFlightWG.Wait()

	s.mu.Lock()
	s.closing = false
	s.mu.Unlock()
	if !s.closed.Load() {
		s.markDirty()
	}
	return shutdownErr
}

func (s *Service) Configure(ctx context.Context, cfg Config) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	if CanonicalLoopbackHost(cfg.Host) == "" {
		return errcode.New("messageMcpCurrentlyOnlySupportsListeningOnALocalLoopbackAddress")
	}
	if !ValidPort(cfg.Port) {
		return errcode.New("messagePortMustBeBetweenAnd")
	}
	if !ValidRetentionDays(cfg.RetentionDays) {
		return errcode.New("messageInvalidRetentionPeriod")
	}

	s.mu.RLock()
	prev := s.config
	wasRunning := s.server != nil
	s.mu.RUnlock()

	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := s.app.MCPConfigure(ctx, data); err != nil {
		return err
	}
	s.mu.Lock()
	s.config = cfg
	s.mu.Unlock()

	listenerChanged := prev.Host != cfg.Host || prev.Port != cfg.Port
	if !cfg.Enabled {
		s.quitWasRunning = false
		err = s.stopLocked(ctx)
	} else if !wasRunning || listenerChanged {
		if wasRunning {
			_ = s.stopLocked(ctx)
		}
		err = s.startLocked(ctx)
	}
	if cfg.AutoPrune {
		s.startAutoPrune()
	}
	s.markDataDirty()
	return err
}

func (s *Service) Close() error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.pruneStop)
		s.approvals.Close()
		s.closeErr = s.stopLocked(context.Background())
		s.live.Close()
		s.pruneWG.Wait()
		if s.app != nil && s.lifecycle != nil {
			s.app.DetachLifecycle(s.lifecycle)
		}
	})
	return s.closeErr
}

func (s *Service) startOnReady() {
	ctx, cancel := context.WithTimeout(s.app.Context(), 5*time.Second)
	defer cancel()
	if err := s.StartIfEnabled(ctx); err != nil && s.onStartFault != nil {
		s.onStartFault(err)
	}
}

func (s *Service) suspend(ctx context.Context) error {
	if err := s.Stop(ctx); err != nil {
		return errcode.Wrap("messageUnableToStopTheMcpService", err)
	}
	return nil
}

func (s *Service) prepareQuit(ctx context.Context) error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.mu.RLock()
	s.quitWasRunning = s.server != nil
	s.mu.RUnlock()
	if err := s.stopLocked(ctx); err != nil {
		return errcode.Wrap("messageUnableToStopTheMcpService", err)
	}
	return nil
}

func (s *Service) quitAborted() error {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	wasRunning := s.quitWasRunning
	s.quitWasRunning = false
	if !wasRunning || s.closed.Load() {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.app.Context(), 5*time.Second)
	defer cancel()
	if err := s.startLocked(ctx); err != nil {
		return errcode.Wrap("messageUnableToStartTheMcpService", err)
	}
	return nil
}

func (s *Service) startAutoPrune() {
	s.pruneOnce.Do(func() {
		s.pruneWG.Add(1)
		go func() {
			defer s.pruneWG.Done()
			s.runAutoPruneOnce()
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-s.pruneStop:
					return
				case <-s.app.Context().Done():
					return
				case <-ticker.C:
					s.runAutoPruneOnce()
				}
			}
		}()
	})
}

func (s *Service) runAutoPruneOnce() {
	if s.closed.Load() || s.app == nil || !s.app.BusinessReady() {
		return
	}
	s.mu.RLock()
	cfg := s.config
	s.mu.RUnlock()
	if !cfg.AutoPrune || !ValidRetentionDays(cfg.RetentionDays) {
		return
	}
	ctx, cancel := context.WithTimeout(s.app.Context(), 10*time.Second)
	defer cancel()
	if err := s.app.MCPPruneOperations(ctx, time.Now().AddDate(0, 0, -cfg.RetentionDays)); err == nil {
		s.markDataDirty()
	}
}

// ---------- Request Tracking & Auth ----------

func (s *Service) beginRequest() bool {
	s.mu.RLock()
	if s.closing || s.closed.Load() {
		s.mu.RUnlock()
		return false
	}
	s.inFlightWG.Add(1)
	s.mu.RUnlock()
	return true
}

func (s *Service) endRequest() { s.inFlightWG.Done() }

func (s *Service) beginOperation() bool { return s.beginRequest() }
func (s *Service) endOperation()        { s.endRequest() }

func (s *Service) acquireAuthSlot() (func(), bool) {
	select {
	case s.authSlots <- struct{}{}:
		return func() { <-s.authSlots }, true
	default:
		return nil, false
	}
}

func (s *Service) acquireHTTPSlot() (func(), bool) {
	select {
	case s.httpSlots <- struct{}{}:
		return func() { <-s.httpSlots }, true
	default:
		return nil, false
	}
}

func (s *Service) cacheActiveKey(key app.MCPKey) {
	s.authKeyMu.Lock()
	defer s.authKeyMu.Unlock()
	if key.State == "active" && len(key.Digest) == 32 {
		var digest [32]byte
		copy(digest[:], key.Digest)
		s.activeKeys[key.ID] = digest
	} else {
		delete(s.activeKeys, key.ID)
	}
}

func (s *Service) matchesCachedActiveKey(secret string) bool {
	id, _, ok := strings.Cut(strings.TrimPrefix(secret, "brw_mcp_"), ".")
	if !ok || len(id) != 26 || len(secret) > 128 || !strings.HasPrefix(secret, "brw_mcp_") {
		return false
	}
	s.authKeyMu.RLock()
	expected, found := s.activeKeys[id]
	s.authKeyMu.RUnlock()
	if !found {
		return false
	}
	digest := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(expected[:], digest[:]) == 1
}

func (s *Service) authenticateCaller(ctx context.Context, secret string) (app.MCPKey, error) {
	release, ok := s.acquireAuthSlot()
	if !ok {
		return app.MCPKey{}, ErrAuthBusy
	}
	defer release()

	if s.authLimit.limited() && (secret == "" || !s.matchesCachedActiveKey(secret)) {
		return app.MCPKey{}, ErrAuthLimited
	}
	key, err := s.authenticate(ctx, secret)
	if err == nil {
		return key, nil
	}
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return app.MCPKey{}, ctx.Err()
	}
	s.authLimit.penalize()
	now := time.Now().UTC()
	keyName := key.Name
	if keyName == "" {
		keyName = errcode.Key("messageUnknownClient").String()
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	_ = s.app.MCPBeginOperation(auditCtx, Operation{
		ID:         "op_" + rand.Text(),
		KeyID:      key.ID,
		KeyName:    keyName,
		Action:     "authentication",
		Status:     "authentication_failed",
		ErrorCode:  "authentication_failed",
		Error:      "Authentication failed",
		StartedAt:  now,
		FinishedAt: now,
	})
	cancel()
	s.markDataDirty()
	return app.MCPKey{}, ErrUnauthorized
}

func (s *Service) authenticate(ctx context.Context, secret string) (app.MCPKey, error) {
	if !strings.HasPrefix(secret, "brw_mcp_") || len(secret) > 128 {
		return app.MCPKey{}, ErrUnauthorized
	}
	id, _, ok := strings.Cut(strings.TrimPrefix(secret, "brw_mcp_"), ".")
	if !ok || len(id) != 26 {
		return app.MCPKey{}, ErrUnauthorized
	}
	key, err := s.app.MCPKey(ctx, id)
	if err != nil {
		return app.MCPKey{}, ErrUnauthorized
	}
	digest := sha256.Sum256([]byte(secret))
	if len(key.Digest) != len(digest) || subtle.ConstantTimeCompare(key.Digest, digest[:]) != 1 {
		return app.MCPKey{}, ErrUnauthorized
	}
	if key.State != "active" {
		return key, ErrUnauthorized
	}
	_ = s.app.MCPTouchKey(ctx, key.ID)
	s.cacheActiveKey(key)
	return key, nil
}

// ---------- Admin & Management API ----------

func toPublicKey(k app.MCPKey) Key {
	mode := k.ApprovalMode
	if !app.ValidMCPApprovalMode(mode) {
		mode = ApprovalWritesAndExec
	}
	return Key{
		ID:           k.ID,
		Name:         k.Name,
		Prefix:       k.Prefix,
		State:        k.State,
		ApprovalMode: mode,
		CreatedAt:    k.CreatedAt,
		LastUsedAt:   k.LastUsedAt,
		Grants:       slices.Clone(k.Grants),
		UploadDirs:   slices.Clone(k.UploadDirs),
		DownloadDirs: slices.Clone(k.DownloadDirs),
	}
}

func (s *Service) ReadAdminData(ctx context.Context, q AuditQuery) (AdminData, error) {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return AdminData{}, err
	}
	conns := s.ConnectionsSnapshot()
	if len(conns) == 0 {
		if refreshed, err := s.RefreshConnections(ctx); err == nil {
			conns = refreshed
		}
	}
	rawKeys, err := s.app.MCPKeys(ctx)
	if err != nil {
		return AdminData{}, err
	}
	keys := make([]Key, len(rawKeys))
	for i, k := range rawKeys {
		keys[i] = toPublicKey(k)
	}

	now := time.Now()
	filter := buildAuditFilter(q, conns, now)
	ops, filtered, err := s.app.MCPOperations(ctx, filter)
	if err != nil {
		return AdminData{}, err
	}
	_, total, err := s.app.MCPOperations(ctx, app.MCPOperationFilter{Limit: 1})
	if err != nil {
		return AdminData{}, err
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	todayCalls, _ := s.app.MCPCallCountSince(ctx, dayStart)
	_, todayIssues, _ := s.app.MCPOperations(ctx, app.MCPOperationFilter{
		ToolsOnly: true,
		Since:     dayStart,
		Statuses:  []string{"failed", "approval_denied", "permission_denied", "timed_out", "cancelled", "interrupted"},
		Limit:     1,
	})

	return AdminData{
		Connections: conns,
		Keys:        keys,
		Page: OperationPage{
			Operations:  ops,
			Filtered:    filtered,
			Total:       total,
			TodayCalls:  todayCalls,
			TodayIssues: todayIssues,
		},
	}, nil
}

func buildAuditFilter(q AuditQuery, connections []Connection, now time.Time) app.MCPOperationFilter {
	f := app.MCPOperationFilter{
		Limit:  AuditPageSize,
		Offset: max(0, q.Page-1) * AuditPageSize,
	}
	if q.KeyID != "" && q.KeyID != "all" {
		f.KeyID = q.KeyID
	}
	f.ConnectionIDs = ConnectionFilterIDs(connections, q.ConnectionID)
	switch q.Action {
	case "ssh_exec", "connections_list", "files_list", "files_stat", "files_read", "files_write", "files_upload", "files_download", "authentication":
		f.Action = q.Action
	case "files":
		f.ActionPrefix = "files_"
	}
	switch q.Result {
	case "completed", "done":
		f.Status = "completed"
	case "running":
		f.Statuses = []string{"running", "waiting_user"}
	case "denied":
		f.Statuses = []string{"approval_denied", "permission_denied", "authentication_failed", "intercepted"}
	case "failed":
		f.Statuses = []string{"failed", "timed_out", "cancelled", "interrupted"}
	}
	switch q.Period {
	case "today":
		f.Since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	case "7d":
		f.Since = now.AddDate(0, 0, -7)
	case "30d":
		f.Since = now.AddDate(0, 0, -30)
	}
	return f
}

func normalizeLocalDirs(dirs []string) ([]string, error) {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		clean, err := LocalPath(d)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return nil, errcode.New("messageTheLocalPathIsOutsideThisKeySAuthorizedDirectories")
		}
		if !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	return out, nil
}

func (s *Service) SaveKeyEdit(ctx context.Context, edit KeyEdit) (string, string, error) {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return "", "", err
	}
	name := strings.TrimSpace(edit.Name)
	if name == "" || len(name) > 120 {
		return "", "", errcode.New("messageEnterAKeyName")
	}
	mode := edit.ApprovalMode
	if !app.ValidMCPApprovalMode(mode) {
		mode = ApprovalWritesAndExec
	}
	uploadDirs, err := normalizeLocalDirs(edit.UploadDirs)
	if err != nil {
		return "", "", err
	}
	downloadDirs, err := normalizeLocalDirs(edit.DownloadDirs)
	if err != nil {
		return "", "", err
	}
	var grants []Grant
	for _, g := range edit.Grants {
		for _, src := range g.Sources {
			if !src.Read && !src.Write && !src.Exec {
				continue
			}
			srcMode := src.ApprovalMode
			if srcMode != "" && !app.ValidMCPApprovalMode(srcMode) {
				srcMode = ""
			}
			grants = append(grants, Grant{
				ConnectionID:   src.ConnectionID,
				EndpointDigest: src.EndpointDigest,
				Read:           src.Read,
				Write:          src.Write,
				Exec:           src.Exec,
				ApprovalMode:   srcMode,
			})
		}
	}

	if edit.ID == "" {
		id := rand.Text()
		rawToken := make([]byte, 24)
		if _, err := rand.Read(rawToken); err != nil {
			return "", "", err
		}
		secret := "brw_mcp_" + id + "." + base64.RawURLEncoding.EncodeToString(rawToken)
		digest := sha256.Sum256([]byte(secret))
		prefix := secret[:min(16, len(secret))] + "…"
		key := app.MCPKey{
			ID:           id,
			Name:         name,
			Prefix:       prefix,
			State:        "active",
			ApprovalMode: mode,
			Digest:       digest[:],
			CreatedAt:    time.Now().UTC(),
			Grants:       grants,
			UploadDirs:   uploadDirs,
			DownloadDirs: downloadDirs,
		}
		if err := s.app.MCPCreateKey(ctx, key); err != nil {
			return "", "", err
		}
		s.cacheActiveKey(key)
		s.markDataDirty()
		return id, secret, nil
	}

	existing, err := s.app.MCPKey(ctx, edit.ID)
	if err != nil {
		return "", "", err
	}
	existing.Name = name
	existing.ApprovalMode = mode
	existing.Grants = grants
	existing.UploadDirs = uploadDirs
	existing.DownloadDirs = downloadDirs
	if err := s.app.MCPUpdateKey(ctx, existing); err != nil {
		return "", "", err
	}
	s.cacheActiveKey(existing)
	s.markDataDirty()
	return existing.ID, "", nil
}

func (s *Service) SetKeyState(ctx context.Context, id, state string) error {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	updated, err := s.app.MCPSetKeyState(ctx, id, state)
	if err != nil {
		return err
	}
	s.cacheActiveKey(updated)
	if state != "active" {
		s.approvals.CancelAll()
		s.runtime.CloseConnections()
	}
	s.markDataDirty()
	return nil
}

func (s *Service) PruneAudit(ctx context.Context, days int) error {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	if !ValidRetentionDays(days) {
		return errcode.New("messageInvalidRetentionPeriod")
	}
	if err := s.app.MCPPruneOperations(ctx, time.Now().AddDate(0, 0, -days)); err != nil {
		return err
	}
	s.markDataDirty()
	return nil
}

func (s *Service) CallCountSince(ctx context.Context, since time.Time) (int, error) {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return 0, err
	}
	return s.app.MCPCallCountSince(ctx, since)
}

func (s *Service) CallHistory(ctx context.Context, start time.Time, bucket time.Duration, count int) ([]CallBucket, error) {
	if ctx == nil {
		ctx = s.app.Context()
	}
	if err := s.checkReady(ctx); err != nil {
		return nil, err
	}
	return s.app.MCPCallHistory(ctx, start, bucket, count)
}

// ---------- Confirmation Gate & Live Preview Facade ----------

func (s *Service) SetInteractiveApproverAttached(attached bool) {
	s.approvals.SetInteractiveAttached(attached)
}

func (s *Service) Approvals() *ApprovalGate            { return s.approvals }
func (s *Service) ApprovalCount() int                  { return s.approvals.Len() }
func (s *Service) ApprovalRevision() uint64            { return s.approvals.Rev() }
func (s *Service) PendingApprovals() []PendingApproval { return s.approvals.Pending() }
func (s *Service) DecideApproval(id string, allow bool) bool {
	return s.approvals.Decide(id, allow)
}

func (s *Service) Live() *LiveStore                    { return s.live }
func (s *Service) RunningCount() int                   { return s.live.RunningCount() }
func (s *Service) LiveRevision() uint64                { return s.live.Rev() }
func (s *Service) LiveSnapshot() (uint64, []LiveEntry) { return s.live.Snapshot() }
func (s *Service) LiveEntry(opID string) (LiveEntry, bool) {
	return s.live.Entry(opID)
}
