package mcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

var (
	ErrAuthBusy      = errors.New("Too many concurrent authentication requests")
	ErrAuthLimited   = errors.New("Too many failed authentication attempts")
	ErrUnauthorized  = errors.New("Unauthorized")
	ErrRequestsBusy  = errors.New("Too many concurrent MCP requests")
	ErrStorage       = errors.New("MCP storage unavailable")
	ErrAuditStorage  = errors.New("MCP audit storage unavailable")
	ErrAuditEncoding = errors.New("MCP audit encoding failed")
)

// Protocol is the only capability passed to a transport. It cannot perform
// administrative actions or execute a tool on behalf of a supplied key ID.
type Protocol struct{ service *Service }

func (s *Service) Protocol() Protocol { return Protocol{service: s} }

func (p Protocol) Version() string { return p.service.version }

// Begin tracks the entire request, including reads and authentication, for shutdown.
func (p Protocol) Begin(ctx context.Context) (end func(), err error) {
	s := p.service
	if !s.beginRequest() {
		return nil, errors.New("MCP stopped")
	}
	if err := s.Backend.Available(ctx); err != nil {
		s.endRequest()
		return nil, err
	}
	return s.endRequest, nil
}

// Caller is valid for one authenticated request. Tool discovery uses this
// snapshot, while execution rechecks current grants and policy in the store.
type Caller struct {
	service *Service
	key     store.MCPKey
	secret  string
	release func()
}

func (p Protocol) Authenticate(ctx context.Context, secret string) (*Caller, error) {
	s := p.service
	key, err := s.authenticateCaller(ctx, secret)
	if err != nil {
		return nil, err
	}
	release, ok := s.acquireHTTPSlot()
	if !ok {
		return nil, ErrRequestsBusy
	}
	return &Caller{service: s, key: key, secret: secret, release: release}, nil
}

func (c *Caller) Release() { c.release() }

func (s *Service) authenticateCaller(ctx context.Context, secret string) (store.MCPKey, error) {
	release, ok := s.acquireAuthSlot()
	if !ok {
		return store.MCPKey{}, ErrAuthBusy
	}
	defer release()
	if s.authLimiter().limited() && (secret == "" || !s.matchesCachedActiveKey(secret)) {
		return store.MCPKey{}, ErrAuthLimited
	}
	key, err := s.authenticate(ctx, secret)
	if err == nil {
		return key, nil
	}
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return store.MCPKey{}, ctx.Err()
	}
	if ErrorCode(err) == "audit_unavailable" {
		return store.MCPKey{}, ErrStorage
	}
	s.authLimiter().penalize()
	op := store.MCPOperation{ID: rand.Text(), Action: "authentication", Status: "authentication_failed",
		KeyID: key.ID, KeyName: key.Name, StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC(), ErrorCode: "authentication_failed"}
	if op.KeyName == "" {
		op.KeyName = errcode.Key("messageUnknownClient").String()
	}
	auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer auditCancel()
	payload := store.MCPAuditPayload{
		Request:  json.RawMessage(`{"body_omitted":"Authentication failed; authentication request body omitted"}`),
		Response: json.RawMessage(`{"http_status":401,"data":{"error":{"code":"authentication_failed","message":"Authentication failed"}}}`),
	}
	if err := s.Store.MCPBeginWithPayload(auditCtx, op, payload); err != nil {
		// Failed authentication must not cancel unrelated authorized operations.
		return store.MCPKey{}, ErrStorage
	}
	s.Changed()
	return store.MCPKey{}, ErrUnauthorized
}

// Request binds a single audited envelope to the authenticated caller.
type Request struct {
	caller *Caller
	audit  *inboundAudit
	tool   string
	batch  bool
}

func (r *Request) Batch() bool { return r.batch }
