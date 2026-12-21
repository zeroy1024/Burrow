package mcp

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

var _ mcpadmin.Controller = (*Controller)(nil)

// RuntimeStatus avoids walking the transfer queue on each frame.
func (c *Controller) RuntimeStatus() (Config, bool, time.Time) {
	cfg, running, started, _ := c.service.Status()
	return cfg, running, started
}

func (c *Controller) ReadAdminData(ctx context.Context, query mcpadmin.AuditQuery) (mcpadmin.Data, error) {
	data := mcpadmin.Data{Connections: c.ConnectionsSnapshot()}
	var err error
	if data.Keys, err = c.ListKeys(ctx); err != nil {
		return data, err
	}
	if data.Policies, err = c.ListPolicies(ctx); err != nil {
		return data, err
	}
	filter := auditFilter(query, data.Connections, time.Now())
	if data.Page, err = c.ListOperations(ctx, filter); err != nil {
		return data, err
	}
	if query.DetailID != "" {
		detail, err := c.OperationDetail(ctx, query.DetailID)
		if errors.Is(err, sql.ErrNoRows) {
			data.DetailMissing = true
		} else if err != nil {
			return data, err
		} else {
			data.Detail = &detail
		}
	}
	return data, nil
}

func auditFilter(q mcpadmin.AuditQuery, connections []ConnectionInfo, now time.Time) store.MCPOperationFilter {
	f := store.MCPOperationFilter{Limit: mcpadmin.AuditPageSize, Offset: max(0, q.Page-1) * mcpadmin.AuditPageSize}
	if q.KeyID != "all" {
		f.KeyID = q.KeyID
	}
	if q.Approval != "all" {
		f.Approval = q.Approval
	}
	f.ConnectionIDs = mcpadmin.ConnectionFilterIDs(connections, q.ConnectionID)
	switch q.Action {
	case "policy.", "mcp.":
		f.ActionPrefix = q.Action
	case "all":
	default:
		f.Action = q.Action
	}
	switch q.Result {
	case "policy":
		f.PolicyID = q.PolicyID
	case "intercepted":
		f.Statuses = []string{"intercepted", "partial_intercepted"}
	case "denied":
		f.Statuses = []string{"permission_denied", "authentication_failed"}
	case "done":
		f.Status = "completed"
	case "failed":
		f.Status = "failed"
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

func (c *Controller) SaveKeyEdit(ctx context.Context, edit mcpadmin.KeyEdit) (id, newSecret string, err error) {
	key := store.MCPKey{ID: edit.ID, Name: edit.Name, UploadDirs: slices.Clone(edit.UploadDirs), DownloadDirs: slices.Clone(edit.DownloadDirs)}
	for _, g := range edit.Grants {
		for _, source := range g.Sources {
			if source.Read || source.Write || source.Exec {
				key.Grants = append(key.Grants, source)
			}
		}
	}
	if key.ID == "" {
		created, secret, err := c.CreateKey(ctx, key)
		return created.ID, secret, err
	}
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return "", "", err
	}
	if err := c.service.updateKey(ctx, key, true); err != nil {
		return "", "", err
	}
	return key.ID, "", nil
}

func (c *Controller) SavePolicyEdit(ctx context.Context, p mcpadmin.Policy) error {
	return c.SavePolicy(ctx, mcpadmin.PreparePolicy(p))
}

func (c *Controller) PreviewPolicy(ctx context.Context, p PolicyProbe) (PolicyPreview, error) {
	if err := c.checkReady(ctx); err != nil {
		return PolicyPreview{}, err
	}
	return c.service.PreviewPolicy(ctx, p)
}

func (c *Controller) QueuedTasksForKey(keyID string) int {
	count := 0
	for _, task := range c.app.Transfers().Tasks {
		if task.Owner == app.OwnerMCP && task.MCPKeyID == keyID && task.State == app.TransferQueued {
			count++
		}
	}
	return count
}

func (c *Controller) FirstPausedOperation() string {
	for _, task := range c.app.Transfers().Tasks {
		if task.Owner == app.OwnerMCP && task.State == app.TransferPaused {
			return task.MCPOperationID
		}
	}
	return ""
}

// DetachApprover stops interactive approvals while the host is hidden.
func (c *Controller) DetachApprover() {
	c.approvals.SetInteractiveApproverAttached(false)
}

func (c *Controller) ApprovalCount() int                  { return c.approvals.Len() }
func (c *Controller) ApprovalRevision() uint64            { return c.approvals.Rev() }
func (c *Controller) PendingApprovals() []PendingApproval { return c.approvals.PendingApprovals() }

func (c *Controller) DecideApproval(id string, allow bool) bool {
	if allow {
		return c.approvals.Approve(id)
	}
	return c.approvals.Deny(id, "")
}

func (c *Controller) ActivityRevision() uint64           { return c.activity.Rev() }
func (c *Controller) ActivityCounts() ActivityCounts     { return c.activity.ActivityCounts() }
func (c *Controller) ActivitySnapshot() ActivitySnapshot { return c.activity.ActivitySnapshot() }
func (c *Controller) MarkRead(id string)                 { c.activity.MarkRead(id) }
func (c *Controller) MarkAllRead()                       { c.activity.MarkAllRead() }
func (c *Controller) ClearSession(id string) bool        { return c.activity.ClearSession(id) }
func (c *Controller) PruneIdleSessions() int             { return c.activity.PruneIdleSessions() }
