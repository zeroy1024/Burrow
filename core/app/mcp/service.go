package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/shellcmd"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

const MaxText = 1024 * 1024

type ConnectionInfo = mcpadmin.Connection

// Connection keeps the frozen route private to the execution backend.
type Connection struct {
	ConnectionInfo
	runtime *connectionRuntime
}

type TransferRequest struct {
	Operation  store.MCPOperation
	Connection Connection
	Key        store.MCPKey
	RemotePath string
	LocalPath  string
	Download   bool
	Conflict   string
}

type operationContextKey struct{}
type operationContext struct {
	ID     string
	TaskID int
}

func WithOperation(ctx context.Context, id string, taskID int) context.Context {
	return context.WithValue(ctx, operationContextKey{}, operationContext{id, taskID})
}

func OperationID(ctx context.Context) (string, int) {
	value, _ := ctx.Value(operationContextKey{}).(operationContext)
	return value.ID, value.TaskID
}

// Backend executes authorized operations in the MCP connection scope.
type Backend interface {
	Available(context.Context) error
	Connections(context.Context) ([]Connection, error)
	OpenFiles(context.Context, Connection) (fileclient.Client, error)
	// Exec reports output to observe as it arrives; see sshclient.ExecObserved.
	Exec(ctx context.Context, c Connection, command string, observe func(stderr bool, data []byte)) (sshclient.ExecResult, error)
	WriteText(context.Context, Connection, string, string, string, func(context.Context, fileclient.Client, string) error) error
	Enqueue(context.Context, TransferRequest) (store.MCPTask, error)
	ControlTask(context.Context, int, string) error
	Quiesce(context.Context, string, bool) error
}

type Config = mcpadmin.Config

type activeOperation struct {
	approvals                                   []store.MCPHit
	keyID                                       string
	connectionID, capability, identity, command string
	cancel                                      context.CancelFunc
}

type ActivityPhase = mcpadmin.ActivityPhase

const (
	ActivityStarted  = mcpadmin.ActivityStarted
	ActivityOutput   = mcpadmin.ActivityOutput
	ActivityFinished = mcpadmin.ActivityFinished
)

type Activity = mcpadmin.Activity
type ApprovalDetails = mcpadmin.ApprovalDetails

type ApprovalRequest struct {
	ApprovalDetails
	OperationID string
	KeyID       string
	KeyName     string
	Connection  ConnectionInfo
	Command     string
	Uncertain   []shellcmd.Uncertain
}

type CommandApprovalRequest = ApprovalRequest

type Service struct {
	Store   *store.Store
	Backend Backend
	// Observe receives every Activity on the calling goroutine; set it before
	// the service starts. Nil observes nothing.
	Observe func(Activity)
	// CommandApprover may require additional approval even without a policy.
	CommandApprover func(ctx context.Context, req CommandApprovalRequest) error
	// FileApprover runs only for a matching approval policy.
	FileApprover func(ctx context.Context, req ApprovalRequest) error

	ctx         context.Context
	version     string
	notify      func()
	submitAudit func(context.Context, func(context.Context) error) error
	mu          sync.Mutex
	lifecycle   sync.Mutex
	config      Config
	server      *runningServer
	newServer   ServerFactory
	started     time.Time
	lastErr     error
	active      map[string]activeOperation
	fault       atomic.Bool
	accepting   atomic.Bool
	slots       chan struct{}
	authInit    sync.Once
	authSlots   chan struct{}
	httpSlots   chan struct{}
	authLimit   *authRateLimiter
	keyEditMu   sync.Mutex
	authKeyMu   sync.RWMutex
	activeKeys  map[string][32]byte
	policyMu    sync.Mutex
	policyCache map[string]compiledPolicyEntry
	serveWG     sync.WaitGroup
	requests    sync.WaitGroup
	operations  sync.WaitGroup
	inFlight    int
	inFlightCh  chan struct{}
	closing     bool
}

func (s *Service) beginRequest() bool {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return false
	}
	s.requests.Add(1)
	s.inFlight++
	s.mu.Unlock()
	return true
}

func (s *Service) endRequest() {
	s.mu.Lock()
	s.inFlight--
	var ch chan struct{}
	if s.inFlight == 0 && s.inFlightCh != nil {
		ch = s.inFlightCh
		s.inFlightCh = nil
	}
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
	s.requests.Done()
}

func (s *Service) beginOperation() bool {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return false
	}
	s.operations.Add(1)
	s.inFlight++
	s.mu.Unlock()
	return true
}

func (s *Service) endOperation() {
	s.mu.Lock()
	s.inFlight--
	var ch chan struct{}
	if s.inFlight == 0 && s.inFlightCh != nil {
		ch = s.inFlightCh
		s.inFlightCh = nil
	}
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
	s.operations.Done()
}

func (s *Service) waitInFlight(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.inFlight == 0 {
			s.mu.Unlock()
			return nil
		}
		if s.inFlightCh == nil {
			s.inFlightCh = make(chan struct{})
		}
		ch := s.inFlightCh
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type compiledPolicyEntry struct {
	version int
	rules   []compiledCommandRule
}

type compiledCommandRule struct {
	mode       string
	pattern    string
	ignoreCase bool
	cmdReady   bool
	cmdRule    shellcmd.Rule
	re         *regexp.Regexp
}

type authRateLimiter struct {
	mu         sync.Mutex
	tokens     float64
	burst      float64
	ratePerSec float64
	last       time.Time
}

func newAuthRateLimiter(burst int, ratePerSec float64) *authRateLimiter {
	return &authRateLimiter{
		tokens:     float64(burst),
		burst:      float64(burst),
		ratePerSec: ratePerSec,
		last:       time.Now(),
	}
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

func (s *Service) initAuthGuard() {
	s.authInit.Do(func() {
		s.authSlots = make(chan struct{}, 16)
		s.httpSlots = make(chan struct{}, 32)
		s.authLimit = newAuthRateLimiter(20, 10)
	})
}

func (s *Service) acquireHTTPSlot() (func(), bool) {
	s.initAuthGuard()
	select {
	case s.httpSlots <- struct{}{}:
		return func() { <-s.httpSlots }, true
	default:
		return nil, false
	}
}

func (s *Service) acquireAuthSlot() (func(), bool) {
	s.initAuthGuard()
	select {
	case s.authSlots <- struct{}{}:
		return func() { <-s.authSlots }, true
	default:
		return nil, false
	}
}

func (s *Service) authLimiter() *authRateLimiter {
	s.initAuthGuard()
	return s.authLimit
}

func (s *Service) cacheActiveKey(key store.MCPKey) {
	s.authKeyMu.Lock()
	defer s.authKeyMu.Unlock()
	if s.activeKeys == nil {
		s.activeKeys = make(map[string][32]byte)
	}
	if key.State == "active" && len(key.Digest) == 32 {
		var digest [32]byte
		copy(digest[:], key.Digest)
		s.activeKeys[key.ID] = digest
	} else {
		delete(s.activeKeys, key.ID)
	}
}

func (s *Service) evictActiveKey(id string) {
	s.authKeyMu.Lock()
	delete(s.activeKeys, id)
	s.authKeyMu.Unlock()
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

type Failure struct {
	Code    string
	Message string
	Text    errcode.Text
	Hits    []store.MCPHit
	// Matches[i] is the part of the request that triggered Hits[i]. It goes
	// back to the calling agent and is retained in the captured response;
	// audit hits stay deduplicated per rule.
	Matches []Match
}

// MCPFailureCode exposes a structured code to the shared transfer queue.
func (f *Failure) MCPFailureCode() string {
	if f == nil {
		return ""
	}
	return f.Code
}

// Match is the matched command text, or the canonical path for a file rule.
// Context is the whitespace-delimited command word containing Text for text
// rules. A command rule reports the launchers it ran through (Via), or why it
// fell back to keyword matching.
type Match struct {
	Text, Context, Via, Fallback string
}

func (e *Failure) Error() string {
	if e == nil {
		return ""
	}
	if msg := e.Text.String(); msg != "" {
		return msg
	}
	return e.Message
}

func (e *Failure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Text.Err
}

func failErr(code string, err error) error {
	text := errcode.FromError(err)
	return &Failure{Code: code, Message: text.String(), Text: text}
}

func ErrorCode(err error) string {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Code
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	case errors.Is(err, fs.ErrExist):
		return "conflict"
	case errors.Is(err, fs.ErrNotExist):
		return "not_found"
	default:
		return "operation_failed"
	}
}

func NewService(ctx context.Context, db *store.Store, backend Backend, version string, changed func(), newServer ServerFactory) (*Service, error) {
	s := &Service{Store: db, Backend: backend, ctx: ctx, version: version, notify: changed, newServer: newServer,
		config: mcpadmin.DefaultConfig(),
		active: make(map[string]activeOperation), slots: make(chan struct{}, 8),
		activeKeys:  make(map[string][32]byte),
		policyCache: make(map[string]compiledPolicyEntry)}
	s.initAuthGuard()
	var data []byte
	found, err := db.ReadSetting(ctx, "mcp", &data)
	if err != nil {
		return nil, err
	}
	if found {
		if err := json.Unmarshal(data, &s.config); err != nil {
			return nil, fmt.Errorf("read MCP settings: %w", err)
		}
	}
	if s.config.Host == "" || !mcpadmin.ValidPort(s.config.Port) || s.config.RetentionDays < 1 {
		return nil, errors.New("invalid saved MCP settings")
	}
	if err := db.MCPInterrupt(ctx); err != nil {
		return nil, err
	}
	keys, err := db.MCPKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		s.cacheActiveKey(key)
	}
	return s, nil
}

func (s *Service) Changed() {
	if s.notify != nil {
		s.notify()
	}
}

func (s *Service) Status() (Config, bool, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config, s.server != nil && !s.fault.Load(), s.started, s.lastErr
}

func (s *Service) storageFault(err error) error {
	s.fault.Store(true)
	s.accepting.Store(false)
	s.mu.Lock()
	s.lastErr = fmt.Errorf("MCP storage: %w", err)
	for _, op := range s.active {
		op.cancel()
	}
	s.mu.Unlock()
	s.Changed()
	return failErr("audit_unavailable", errcode.New("messageMcpStorageIsUnavailableNewOperationsAreBlocked"))
}

func (s *Service) FailStorage(err error) error { return s.storageFault(err) }

func (s *Service) Accepting() bool { return s.accepting.Load() && !s.fault.Load() }

func (s *Service) DeletePolicy(ctx context.Context, id string) error {
	if err := s.Store.MCPDeletePolicy(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return failErr("not_found", errcode.New("messageThePolicyNoLongerExistsRefreshAndTryAgain"))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.storageFault(err)
	}
	s.Changed()
	return nil
}

func (s *Service) authenticate(ctx context.Context, secret string) (store.MCPKey, error) {
	key, err := s.verifySecret(ctx, secret)
	if err != nil {
		return key, err
	}
	if !s.fault.Load() {
		if err := s.Store.MCPTouchKey(ctx, key.ID); err != nil {
			if ctx.Err() != nil {
				return store.MCPKey{}, ctx.Err()
			}
			if errors.Is(err, sql.ErrNoRows) {
				s.evictActiveKey(key.ID)
				return store.MCPKey{}, failErr("authentication_failed", errcode.New("messageInvalidAccessKey"))
			}
			// A readable key still authenticates recovery controls. Call rejects
			// new business operations after this write fault.
			s.storageFault(err)
		}
	}
	s.cacheActiveKey(key)
	return key, nil
}

func (s *Service) verifySecret(ctx context.Context, secret string) (store.MCPKey, error) {
	var key store.MCPKey
	if secret == "" {
		return key, failErr("authentication_failed", errcode.New("messageMissingAccessKey"))
	}
	id, _, ok := strings.Cut(strings.TrimPrefix(secret, "brw_mcp_"), ".")
	if !ok || len(id) != 26 || len(secret) > 128 || !strings.HasPrefix(secret, "brw_mcp_") {
		return key, failErr("authentication_failed", errcode.New("messageInvalidAccessKey"))
	}
	key, err := s.Store.MCPKey(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		s.evictActiveKey(id)
		return key, failErr("authentication_failed", errcode.New("messageInvalidAccessKey"))
	}
	if err != nil {
		if ctx.Err() != nil {
			return key, ctx.Err()
		}
		return key, s.storageFault(err)
	}
	digest := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(key.Digest, digest[:]) != 1 {
		return store.MCPKey{}, failErr("authentication_failed", errcode.New("messageInvalidAccessKey"))
	}
	if key.State != "active" {
		s.evictActiveKey(id)
		return key, failErr("authentication_failed", errcode.New("messageInvalidAccessKey"))
	}
	return key, nil
}

func (s *Service) CreateKey(ctx context.Context, key store.MCPKey) (store.MCPKey, string, error) {
	key.ID, key.State, key.CreatedAt = rand.Text(), "active", time.Now().UTC()
	secret := "brw_mcp_" + key.ID + "." + base64.RawURLEncoding.EncodeToString(randBytes())
	digest := sha256.Sum256([]byte(secret))
	key.Digest, key.Prefix = digest[:], "brw_mcp_"+key.ID[:8]+"…"
	if err := s.validateKey(ctx, &key); err != nil {
		return store.MCPKey{}, "", err
	}
	if err := s.Store.MCPCreateKey(ctx, key); err != nil {
		if ctx.Err() != nil {
			return store.MCPKey{}, "", ctx.Err()
		}
		return store.MCPKey{}, "", s.storageFault(err)
	}
	s.cacheActiveKey(key)
	s.Changed()
	return key, secret, nil
}

func randBytes() []byte {
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		panic(err)
	}
	return data
}

func (s *Service) validateKey(ctx context.Context, key *store.MCPKey) error {
	key.Grants = slices.Clone(key.Grants)
	key.UploadDirs, key.DownloadDirs = slices.Clone(key.UploadDirs), slices.Clone(key.DownloadDirs)
	key.Name = strings.TrimSpace(key.Name)
	if key.Name == "" || len(key.Name) > 200 {
		return failErr("invalid_argument", errcode.New("messageEnterAValidKeyNameUpToBytes"))
	}
	connections, err := s.Backend.Connections(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for i := range key.Grants {
		g := &key.Grants[i]
		index := slices.IndexFunc(connections, func(c Connection) bool { return c.ID == g.ConnectionID })
		if index < 0 || seen[g.ConnectionID] {
			return failErr("invalid_argument", errcode.New("messageAnAuthorizedConnectionIsMissingOrDuplicated"))
		}
		seen[g.ConnectionID] = true
		c := connections[index]
		if g.Read && !c.Supports("read") || g.Write && !c.Supports("write") || g.Exec && !c.Supports("exec") {
			return failErr("invalid_argument", errcode.New("messageTheConnectionProtocolDoesNotMatchTheGrantedCapabilities"))
		}
		if g.EndpointDigest == "" {
			g.EndpointDigest = c.Identity
		} else if g.EndpointDigest != c.Identity {
			return failErr("invalid_argument", errcode.New("messageConnectionDetailsChangedConfirmAuthorizationAgain"))
		}
	}
	for _, dirs := range [][]string{key.UploadDirs, key.DownloadDirs} {
		for i, dir := range dirs {
			absolute, err := LocalPath(dir)
			if err != nil {
				return err
			}
			dirs[i] = absolute
		}
	}
	return nil
}

func (s *Service) UpdateKey(ctx context.Context, key store.MCPKey) error {
	return s.updateKey(ctx, key, false)
}

func (s *Service) updateKey(ctx context.Context, key store.MCPKey, preserveState bool) error {
	// A concurrent rename or permissions edit must never undo a disable.
	s.keyEditMu.Lock()
	defer s.keyEditMu.Unlock()
	old, err := s.Store.MCPKey(ctx, key.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return failErr("not_found", errcode.New("messageTheKeyNoLongerExistsRefreshAndTryAgain"))
		}
		return err
	}
	if old.State == "revoked" {
		return failErr("invalid_argument", errcode.New("messageARevokedKeyCannotBeRestored"))
	}
	if preserveState {
		key.State = old.State
	}
	if key.State != "active" && key.State != "disabled" && key.State != "revoked" {
		return failErr("invalid_argument", errcode.New("messageInvalidKeyState"))
	}
	key.Digest, key.CreatedAt, key.Prefix, key.LastUsedAt = old.Digest, old.CreatedAt, old.Prefix, old.LastUsedAt
	if key.State == "revoked" {
		key.Grants, key.UploadDirs, key.DownloadDirs = nil, nil, nil
	} else if err := s.validateKey(ctx, &key); err != nil {
		return err
	}
	if err := s.Store.MCPUpdateKey(ctx, key); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return failErr("not_found", errcode.New("messageTheKeyNoLongerExistsRefreshAndTryAgain"))
		}
		if errors.Is(err, store.ErrMCPKeyRevoked) {
			return failErr("invalid_argument", errcode.New("messageARevokedKeyCannotBeRestored"))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.storageFault(err)
	}
	s.cacheActiveKey(key)
	return s.keyChanged(ctx, key)
}

func (s *Service) SetKeyState(ctx context.Context, id, state string) error {
	s.keyEditMu.Lock()
	defer s.keyEditMu.Unlock()
	if state != "active" && state != "disabled" && state != "revoked" {
		return failErr("invalid_argument", errcode.New("messageInvalidKeyState"))
	}
	key, err := s.Store.MCPSetKeyState(ctx, id, state)
	if errors.Is(err, sql.ErrNoRows) {
		return failErr("not_found", errcode.New("messageTheKeyNoLongerExistsRefreshAndTryAgain"))
	}
	if errors.Is(err, store.ErrMCPKeyRevoked) {
		return failErr("invalid_argument", errcode.New("messageARevokedKeyCannotBeRestored"))
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.storageFault(err)
	}
	s.cacheActiveKey(key)
	return s.keyChanged(ctx, key)
}

func (s *Service) keyChanged(ctx context.Context, key store.MCPKey) error {
	// Registered operations are cancelled after the durable change. A request
	// registers before re-reading its current key, closing the admission race.
	s.mu.Lock()
	for _, op := range s.active {
		if op.keyID != key.ID {
			continue
		}
		allowed := key.State == "active" && op.connectionID == ""
		for _, g := range key.Grants {
			if key.State == "active" && g.ConnectionID == op.connectionID && (op.identity == "" || g.EndpointDigest == op.identity) &&
				(op.capability == "read" && g.Read || op.capability == "write" && g.Write || op.capability == "exec" && g.Exec) {
				allowed = true
			}
		}
		if !allowed {
			op.cancel()
		}
	}
	s.mu.Unlock()
	if err := s.Backend.Quiesce(ctx, key.ID, false); err != nil {
		return err
	}
	s.Changed()
	return nil
}

func (s *Service) cancelKey(keyID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, op := range s.active {
		if keyID == "" || op.keyID == keyID {
			op.cancel()
		}
	}
}

func (s *Service) SavePolicy(ctx context.Context, p store.MCPPolicy) error {
	if err := ValidatePolicy(p); err != nil {
		return err
	}
	// Legacy policies may contain inactive rules from the other editor.
	if p.Category == "ssh" {
		p.FileRules = nil
	} else {
		p.CommandRules = nil
	}
	connections, err := s.Backend.Connections(ctx)
	if err != nil {
		return err
	}
	var scoped []string
	for _, id := range p.ConnectionIDs {
		i := slices.IndexFunc(connections, func(c Connection) bool { return c.ID == id })
		if i < 0 || p.Category == "ssh" && !connections[i].Supports("exec") || p.Category == "files" && !connections[i].Supports("read") {
			return failErr("invalid_argument", errcode.New("messageAPolicyConnectionDoesNotExistOrHasAnIncompatibleProtocol"))
		}
		if !slices.Contains(scoped, id) {
			scoped = append(scoped, id)
		}
		// A newly selected merged file connection protects its members too.
		// Persist those IDs so later regrouping cannot drop the restriction.
		// Explicit legacy member scopes remain unchanged.
		if p.Category == "files" && connections[i].DisplayID() == id {
			for _, c := range connections {
				if c.DisplayID() == id && !slices.Contains(scoped, c.ID) {
					scoped = append(scoped, c.ID)
				}
			}
		}
	}
	p.ConnectionIDs = scoped
	if len(p.ConnectionIDs) > 1000 {
		return failErr("invalid_argument", errcode.New("messageTheNumberOfPolicyConnectionsExceedsTheLimit"))
	}
	if p.ID == "" {
		p.ID, p.Version = rand.Text(), 1
	}
	if err := s.Store.MCPSavePolicy(ctx, p); err != nil {
		if errors.Is(err, store.ErrMCPPolicyVersion) {
			return failErr("conflict", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.storageFault(err)
	}
	s.recheckActiveCommands(ctx)
	s.Changed()
	return nil
}

func (s *Service) SetPolicyEnabled(ctx context.Context, id string, enabled bool) error {
	if err := s.Store.MCPSetPolicyEnabled(ctx, id, enabled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return failErr("not_found", errcode.New("messageThePolicyNoLongerExistsRefreshAndTryAgain"))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.storageFault(err)
	}
	s.recheckActiveCommands(ctx)
	s.Changed()
	return nil
}

func (s *Service) recheckActiveCommands(ctx context.Context) {
	s.mu.Lock()
	active := make([]activeOperation, 0, len(s.active))
	for _, op := range s.active {
		active = append(active, op)
	}
	s.mu.Unlock()
	for _, op := range active {
		if op.capability == "exec" && op.command != "" {
			var decision policyDecision
			_, err := s.checkCommand(ctx, op.keyID, op.connectionID, op.command, false, &decision)
			if err != nil && !(requiresApproval(err) && slices.Equal(decision.hits, op.approvals)) {
				op.cancel()
			}
		}
	}
}

func (s *Service) Authorize(ctx context.Context, keyID, connectionID, capability string) (store.MCPKey, Connection, error) {
	key, err := s.Store.MCPKey(ctx, keyID)
	if err != nil {
		return key, Connection{}, err
	}
	if key.State != "active" || !s.Accepting() {
		return key, Connection{}, failErr("permission_denied", errcode.New("messageTheAccessKeyIsNoLongerValidOrTheServiceHasStoppedAccepting"))
	}
	connections, err := s.Backend.Connections(ctx)
	if err != nil {
		return key, Connection{}, err
	}
	return authorizeConnection(key, connections, connectionID, capability)
}

func authorizeConnection(key store.MCPKey, connections []Connection, connectionID, capability string) (store.MCPKey, Connection, error) {
	index := slices.IndexFunc(connections, func(c Connection) bool { return c.ID == connectionID })
	if index >= 0 {
		requested := connections[index]
		if grantedConnection(key, requested, capability) {
			return key, requested, nil
		}
		// The merged entry can use an existing member grant, but the returned
		// source keeps that grant's credentials, policies and task identity.
		// A legacy member ID never inherits permissions from another member.
		if requested.ID == requested.DisplayID() {
			for _, c := range connections {
				if c.DisplayID() == requested.ID && grantedConnection(key, c, capability) {
					return key, c, nil
				}
			}
		}
	}
	return key, Connection{}, failErr("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
}

func LocalPath(name string) (string, error) {
	if strings.ContainsRune(name, 0) || name == "" {
		return "", failErr("invalid_argument", errcode.New("messageLocalPathCannotBeEmpty"))
	}
	if name == "~" || strings.HasPrefix(name, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if name == "~" {
			name = home
		} else {
			name = filepath.Join(home, strings.TrimPrefix(name, "~/"))
		}
	}
	if !filepath.IsAbs(name) {
		return "", failErr("invalid_argument", errcode.New("messageLocalPathMustBeAbsolute"))
	}
	return filepath.Clean(name), nil
}

func grantedConnection(key store.MCPKey, c Connection, capability string) bool {
	if !c.Supports(capability) {
		return false
	}
	for _, g := range key.Grants {
		if g.ConnectionID == c.ID && g.EndpointDigest == c.Identity &&
			(capability == "read" && g.Read || capability == "write" && g.Write || capability == "exec" && g.Exec) {
			return true
		}
	}
	return false
}

func visibleConnections(key store.MCPKey, connections []Connection, protocol string) []map[string]any {
	byID := make(map[string]Connection, len(connections))
	for _, c := range connections {
		byID[c.ID] = c
	}
	visible := []map[string]any{}
	indices := map[string]int{}
	for _, c := range connections {
		if protocol != "" && c.Protocol != protocol {
			continue
		}
		read, write, exec := grantedConnection(key, c, "read"), grantedConnection(key, c, "write"), grantedConnection(key, c, "exec")
		if !read && !write && !exec {
			continue
		}
		id := c.DisplayID()
		if protocol != "" {
			// Preserve explicit protocol filters and legacy source IDs.
			id = c.ID
		}
		index, found := indices[id]
		if !found {
			index = len(visible)
			indices[id] = index
			visible = append(visible, map[string]any{"connection": byID[id], "files_read": false, "files_write": false, "ssh_exec": false})
		}
		item := visible[index]
		item["files_read"] = item["files_read"].(bool) || read
		item["files_write"] = item["files_write"].(bool) || write
		item["ssh_exec"] = item["ssh_exec"].(bool) || exec
	}
	return visible
}
