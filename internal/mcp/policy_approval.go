package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func requiresApproval(err error) bool {
	var failure *Failure
	return errors.As(err, &failure) && failure.Code == "approval_required"
}

func (d policyDecision) revalidate(next policyDecision, err error) error {
	if d.effect != "ask" || err != nil && !requiresApproval(err) {
		return err
	}
	if next.effect != "ask" || !slices.Equal(d.hits, next.hits) || !slices.Equal(d.matches, next.matches) {
		return failErr("permission_denied", errcode.New("mcpApprovalChanged"))
	}
	return nil
}

func (d policyDecision) labels() string {
	var labels []string
	for i, hit := range d.hits {
		if i == 0 || d.hits[i-1].PolicyID != hit.PolicyID {
			labels = append(labels, fmt.Sprintf("%s · v%d", hit.Name, hit.Version))
		}
	}
	return strings.Join(labels, ", ")
}

// Queue audit changes with transfer state changes, which also write the
// operation timeline. A stale task snapshot must not erase a human decision.
func (s *Service) writePolicyAudit(ctx context.Context, write func(context.Context) error) error {
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var err error
	if s.submitAudit != nil {
		err = s.submitAudit(auditCtx, write)
	} else {
		err = write(auditCtx)
	}
	if err != nil {
		return s.storageFault(err)
	}
	s.Changed()
	return nil
}

func (s *Service) recordApproval(ctx context.Context, stage string, message errcode.Code, req ApprovalRequest) error {
	_, taskID := OperationID(ctx)
	detail := errcode.Key(message).String() + " · " + req.Policies
	if req.Path != "" {
		detail += " · " + req.Side + " " + req.Action + " " + req.Path
	}
	return s.writePolicyAudit(ctx, func(ctx context.Context) error {
		return s.Store.MCPRecordPrompt(ctx, req.OperationID, taskID, store.MCPEvent{Stage: stage, At: time.Now().UTC(), Detail: detail})
	})
}

func (s *Service) awaitApproval(ctx context.Context, req ApprovalRequest, decision policyDecision, approve func(context.Context, ApprovalRequest) error, slotHeld *bool) error {
	if decision.effect == "ask" {
		req.Policies = decision.labels()
		if err := s.recordApproval(ctx, "waiting_user", "mcpApprovalRequired", req); err != nil {
			return err
		}
	}
	// A transfer worker has its own concurrency budget. Only synchronous tool
	// calls own a service slot, which must be released during a human wait.
	if slotHeld != nil {
		<-s.slots
		*slotHeld = false
	}
	err := approve(ctx, req)
	if err == nil {
		err = ctx.Err()
	}
	if decision.effect == "ask" {
		code := errcode.Code("mcpApprovalGranted")
		if err != nil {
			code = errcode.Code("mcpApprovalNotGranted")
		}
		if auditErr := s.recordApproval(ctx, "running", code, req); auditErr != nil {
			return auditErr
		}
	}
	if err != nil {
		var failure *Failure
		if !errors.As(err, &failure) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return failErr("approval_denied", err)
		}
		return err
	}
	if slotHeld != nil {
		select {
		case s.slots <- struct{}{}:
			*slotHeld = true
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

type fileApprovalKey struct{}

// One tool call or transfer attempt owns this scope. Rechecking a file at
// commit must not prompt again or grant access to a sibling or a later retry.
type fileApprovalScope struct {
	details  ApprovalDetails
	identity string
	slotHeld *bool
	approved map[fileAccess]policyDecision
	recorded map[store.MCPHit]bool
}

type fileAccess struct{ side, name, action string }

func (scope *fileApprovalScope) recordHits(ctx context.Context, s *Service, hits []store.MCPHit) error {
	if scope.recorded == nil {
		scope.recorded = make(map[store.MCPHit]bool)
	}
	var fresh []store.MCPHit
	for _, hit := range hits {
		if !scope.recorded[hit] {
			fresh = append(fresh, hit)
			scope.recorded[hit] = true
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	id, _ := OperationID(ctx)
	return s.writePolicyAudit(ctx, func(ctx context.Context) error {
		return s.Store.MCPAddPolicyHits(ctx, id, fresh)
	})
}

func (s *Service) reviewFile(ctx context.Context, scope *fileApprovalScope, keyID, connectionID, side, name, action string, decision policyDecision, evaluate func(Connection) (policyDecision, error)) error {
	access := fileAccess{side, name, action}
	if previous, ok := scope.approved[access]; ok && slices.Equal(previous.hits, decision.hits) && slices.Equal(previous.matches, decision.matches) {
		return nil
	}
	authorize := func() (store.MCPKey, Connection, error) {
		key, current, err := s.Authorize(ctx, keyID, connectionID, capability(scope.details.Tool))
		if err != nil {
			return key, current, err
		}
		if current.ID != connectionID || current.Identity != scope.identity {
			return key, current, failErr("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
		}
		if scope.details.LocalPath != "" {
			local := scope.details.LocalPath
			if side == "local" {
				local = name
			}
			_, err = AuthorizeLocal(key, local, scope.details.Tool == "files_download")
		}
		return key, current, err
	}
	key, connection, err := authorize()
	if err != nil {
		return err
	}
	id, _ := OperationID(ctx)
	req := ApprovalRequest{OperationID: id, KeyID: keyID, KeyName: key.Name, Connection: connection, ApprovalDetails: scope.details}
	req.Side, req.Path, req.Action, req.ActualPath = side, name, action, decision.matches[0].Text
	if err := s.awaitApproval(ctx, req, decision, s.FileApprover, scope.slotHeld); err != nil {
		return err
	}
	_, current, err := authorize()
	if err != nil {
		return err
	}
	next, err := evaluate(current)
	if err := decision.revalidate(next, err); err != nil {
		return err
	}
	if scope.approved == nil {
		scope.approved = make(map[fileAccess]policyDecision)
	}
	scope.approved[access] = decision
	return nil
}
