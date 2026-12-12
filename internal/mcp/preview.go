package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

// PolicyProbe evaluates one action against saved grants and rules without
// opening a transport, queuing an approval or writing an operation.
type PolicyProbe struct {
	KeyID, ConnectionID, Side, Action, Value string
}

type PolicyPreview struct {
	Effect string
	Hits   []store.MCPHit
}

func (s *Service) PreviewPolicy(ctx context.Context, p PolicyProbe) (PolicyPreview, error) {
	var result PolicyPreview
	key, err := s.Store.MCPKey(ctx, p.KeyID)
	if err != nil {
		return result, err
	}
	if key.State != "active" {
		return result, failErr("permission_denied", errcode.New("messageTheAccessKeyIsInvalidOrMcpStorageIsUnavailable"))
	}
	conns, err := s.Backend.Connections(ctx)
	if err != nil {
		return result, err
	}
	access := "read"
	switch p.Action {
	case "exec":
		access = "exec"
	case "read", "browse", "write", "create":
		if p.Side != "local" && p.Side != "remote" {
			return result, failErr("invalid_argument", errcode.New("messageInvalidFileActionType"))
		}
		write := p.Action == "write" || p.Action == "create"
		if p.Side == "local" {
			// Grants describe the remote side: reading locally uploads, writing downloads.
			write = !write
		}
		if write {
			access = "write"
		}
	default:
		return result, failErr("invalid_argument", errcode.New("messageInvalidFileActionType"))
	}
	_, c, err := authorizeConnection(key, conns, p.ConnectionID, access)
	if err != nil {
		return result, err
	}
	var d policyDecision
	if p.Action == "exec" {
		if strings.TrimSpace(p.Value) == "" || len(p.Value) > 65536 || strings.ContainsRune(p.Value, 0) {
			return result, failErr("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
		}
		_, err = s.checkCommand(ctx, key.ID, c.ID, p.Value, false, &d)
	} else {
		if len(p.Value) > 4096 || strings.ContainsRune(p.Value, 0) {
			return result, failErr("invalid_argument", errcode.New("messageInvalidFilePathRule"))
		}
		canonical := canonicalLocal
		if p.Side == "local" {
			p.Value, err = AuthorizeLocal(key, p.Value, access == "read")
			if err != nil {
				return result, err
			}
		} else {
			if !path.IsAbs(p.Value) || strings.ContainsRune(p.Value, '\\') || hasDotPathSegment(p.Value) {
				return result, failErr("invalid_argument", errcode.New("messageRemoteRulesMustUseAbsolutePaths"))
			}
			// Do not contact the remote server to resolve aliases in an offline preview.
			canonical = func(name string) (string, error) { return path.Clean(name), nil }
		}
		err = s.matchFile(ctx, &d, key.ID, c, p.Side, p.Value, p.Action, canonical, canonical)
	}
	if err != nil && !requiresApproval(err) && errorCode(err) != "intercepted" {
		return result, err
	}
	result.Hits = d.allHits
	result.Effect = d.effect
	if result.Effect == "" {
		result.Effect = "allow"
	}
	return result, nil
}

const MaxComparisonBytes = 128 << 10

// ReadApprovalOriginal is available only to the local reviewer. A write
// approval never implies a read grant or satisfies a separate read prompt.
func (c *Controller) ReadApprovalOriginal(ctx context.Context, id string) (text string, err error) {
	entry := c.approvals.findEntry(id)
	if entry == nil {
		return "", ErrApprovalCanceled
	}
	req := entry.snapshot
	if req.Tool != "files_write" || req.Side != "remote" || req.Action != "write" ||
		len(req.Text) > MaxComparisonBytes || strings.ContainsRune(req.Text, 0) || !utf8.ValidString(req.Text) {
		return "", ErrApprovalDenied
	}
	s := c.service
	authorize := func() (Connection, error) {
		if c.approvals.findEntry(id) != entry {
			return Connection{}, ErrApprovalCanceled
		}
		_, current, err := s.Authorize(ctx, req.KeyID, req.ConnectionID, "read")
		if err != nil {
			return Connection{}, err
		}
		if current.ID != req.ConnectionID || current.Identity != req.Connection.Identity {
			return Connection{}, ErrApprovalDenied
		}
		return current, nil
	}
	current, err := authorize()
	if err != nil {
		return "", err
	}
	client, err := s.Backend.OpenFiles(ctx, current)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := client.Close(); closeErr != nil {
			text, err = "", errors.Join(err, closeErr)
		}
	}()
	check := func(conn Connection) error {
		actual, err := canonicalRemote(ctx, client, req.Path)
		if err != nil {
			return err
		}
		if actual != req.ActualPath {
			return ErrApprovalDenied
		}
		var decision policyDecision
		resolve := func(p string) (string, error) { return canonicalRemote(ctx, client, p) }
		return s.matchFile(ctx, &decision, req.KeyID, conn, "remote", req.Path, "read", resolve, resolve, req.Connection.DisplayID())
	}
	if err := check(current); err != nil {
		return "", err
	}
	info, err := client.Stat(ctx, req.Path)
	if err != nil {
		return "", err
	}
	if info.Directory || info.Symlink || !info.ModeKnown || !info.Mode.IsRegular() || info.Size > MaxComparisonBytes {
		return "", ErrApprovalDenied
	}
	r, err := client.OpenRead(ctx, req.Path, 0)
	if err != nil {
		return "", err
	}
	data, readErr := io.ReadAll(io.LimitReader(r, MaxComparisonBytes+1))
	if err := errors.Join(readErr, r.Close()); err != nil {
		return "", err
	}
	if len(data) > MaxComparisonBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", ErrApprovalDenied
	}
	latest, err := authorize()
	if err != nil {
		return "", err
	}
	if err := check(latest); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.approvals.findEntry(id) != entry {
		return "", ErrApprovalCanceled
	}
	return string(data), nil
}
