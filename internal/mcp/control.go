package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
	coretransfer "github.com/zeroy1024/Burrow/internal/transfer"
)

// StatusSnapshot is a pure-value, immutable point-in-time summary of the MCP
// subsystem suitable for Desktop UI, mobile/Pad clients, and FFI boundaries.
type StatusSnapshot struct {
	Rev              uint64           `json:"rev"`
	Config           mcpserver.Config `json:"config"`
	Running          bool             `json:"running"`
	Accepting        bool             `json:"accepting"`
	StartedAt        time.Time        `json:"startedAt,omitempty"`
	LastError        string           `json:"lastError,omitempty"`
	ConnectionCount  int              `json:"connectionCount"`
	PendingApprovals int              `json:"pendingApprovals"`
	RunningOps       int              `json:"runningOps"`
	UnreadSessions   int              `json:"unreadSessions"`
	IdleSessions     int              `json:"idleSessions"`
	QueuedTasks      int              `json:"queuedTasks"`
	PausedTasks      int              `json:"pausedTasks"`
}

// GrantTemplate describes one merged display connection entry available for
// assigning key permissions, preserving underlying SSH/SFTP source grant IDs.
type GrantTemplate struct {
	ConnectionID   string           `json:"connectionId"`
	EndpointDigest string           `json:"endpointDigest"`
	Name           string           `json:"name"`
	Protocol       string           `json:"protocol"`
	Endpoint       string           `json:"endpoint"`
	SupportsFiles  bool             `json:"supportsFiles"`
	SupportsSSH    bool             `json:"supportsSsh"`
	Sources        []store.MCPGrant `json:"sources"`
}

// OperationPage holds a filtered page of audit operations along with summary
// counters and associated file-event and task rows.
type OperationPage struct {
	Operations       []store.MCPOperation            `json:"operations"`
	Filtered         int                             `json:"filtered"`
	Total            int                             `json:"total"`
	TodayCalls       int                             `json:"todayCalls"`
	TodayIntercepted int                             `json:"todayIntercepted"`
	Files            map[string][]store.MCPFileEvent `json:"files,omitempty"`
	FileTotals       map[string]int                  `json:"fileTotals,omitempty"`
	FileStates       map[string]map[string]int       `json:"fileStates,omitempty"`
	Tasks            map[int]store.MCPTask           `json:"tasks,omitempty"`
}

// OperationDetail holds full audit details for one operation, including its
// latest file summary, optional transfer task, and optional captured payload.
type OperationDetail struct {
	Operation  store.MCPOperation     `json:"operation"`
	Files      []store.MCPFileEvent   `json:"files,omitempty"`
	FileTotal  int                    `json:"fileTotal"`
	FileStates map[string]int         `json:"fileStates,omitempty"`
	Task       *store.MCPTask         `json:"task,omitempty"`
	Payload    *store.MCPAuditPayload `json:"payload,omitempty"`
}

// Start begins serving MCP HTTP requests when the application is PhaseReady.
func (c *Controller) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	if _, err := c.RefreshConnections(ctx); err != nil {
		return err
	}
	err := c.service.Start(ctx)
	c.markDirty()
	return err
}

// StartIfEnabled starts the MCP HTTP server only if the saved MCP config has
// Enabled set and the application is PhaseReady.
func (c *Controller) StartIfEnabled(ctx context.Context) error {
	if c.closed.Load() || !c.app.BusinessReady() {
		return nil
	}
	cfg, _, _, _ := c.service.Status()
	if !cfg.Enabled {
		return nil
	}
	return c.Start(ctx)
}

// Stop stops the MCP HTTP server, cancels all pending command approvals,
// quiesces in-flight MCP tasks, and closes every transport in conn.ScopeMCP
// while leaving conn.ScopeTerminal completely untouched. Stop is idempotent and
// wired directly into app.SetStopMCP.
func (c *Controller) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.approvals != nil {
		c.approvals.CancelAll()
	}
	var err error
	if c.service != nil {
		err = c.service.Stop(ctx)
	}
	c.closeMCPTransports()
	if !c.closed.Load() {
		c.markDirty()
	}
	return err
}

// Close permanently shuts down the MCP controller, unregistering its trim hook,
// closing the approval queue, activity batcher, HTTP service, and ScopeMCP
// transports. Close is idempotent.
func (c *Controller) Close() error {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.unregisterTrim != nil {
			c.unregisterTrim()
		}
		if c.approvals != nil {
			c.approvals.Close()
		}
		if c.activity != nil {
			c.activity.Close()
		}
		if c.service != nil {
			c.closeErr = c.service.Close()
		}
		c.closeMCPTransports()
		c.asyncWG.Wait()
	})
	return c.closeErr
}

// Configure updates and persists the MCP listener and audit retention settings.
// When disabling the service, pending approvals are canceled and ScopeMCP
// transports are closed.
func (c *Controller) Configure(ctx context.Context, cfg mcpserver.Config) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	if cfg.Enabled {
		if _, err := c.RefreshConnections(ctx); err != nil {
			return err
		}
	}
	err := c.service.Configure(ctx, cfg)
	if err == nil && !cfg.Enabled {
		c.approvals.CancelAll()
		c.closeMCPTransports()
	}
	c.markDirty()
	return err
}

// StatusSnapshot returns an immutable point-in-time summary of MCP runtime,
// approval, activity, and transfer queue counters.
func (c *Controller) StatusSnapshot() StatusSnapshot {
	cfg, running, started, lastErr := c.service.Status()
	c.mu.RLock()
	rev := c.rev
	connCount := len(c.connections)
	c.mu.RUnlock()

	runningOps, unreadSessions, idleSessions := c.activity.Counts()
	queuedTasks, pausedTasks := 0, 0
	if tr := c.app.Transfer(); tr != nil {
		for _, task := range tr.Snapshot().Tasks {
			if task.Owner != svctransfer.OwnerMCP {
				continue
			}
			switch task.State {
			case coretransfer.Queued:
				queuedTasks++
			case coretransfer.Paused:
				pausedTasks++
			}
		}
	}
	errText := ""
	if lastErr != nil {
		errText = lastErr.Error()
	}
	return StatusSnapshot{
		Rev:              rev,
		Config:           cfg,
		Running:          running,
		Accepting:        c.accepting(),
		StartedAt:        started,
		LastError:        errText,
		ConnectionCount:  connCount,
		PendingApprovals: c.approvals.Len(),
		RunningOps:       runningOps,
		UnreadSessions:   unreadSessions,
		IdleSessions:     idleSessions,
		QueuedTasks:      queuedTasks,
		PausedTasks:      pausedTasks,
	}
}

// RefreshConnections recaptures all catalog hosts into MCP connection entries,
// updates the cached snapshot, and returns a pure-value copy.
func (c *Controller) RefreshConnections(ctx context.Context) ([]mcpserver.Connection, error) {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return nil, err
	}
	conns, err := c.backend.Connections(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mcpserver.Connection, len(conns))
	for i, item := range conns {
		out[i] = sanitizeConnection(item)
	}
	c.markDirty()
	return out, nil
}

// ConnectionsSnapshot returns the latest cached pure-value MCP connections list.
func (c *Controller) ConnectionsSnapshot() []mcpserver.Connection {
	return c.cachedConnections()
}

// ConnectionFilterIDs expands a display connection ID into all underlying
// source IDs (including canonical SFTP members) for audit filtering.
func (c *Controller) ConnectionFilterIDs(id string) []string {
	if id == "" || id == "all" {
		return nil
	}
	ids := []string{id}
	for _, item := range c.cachedConnections() {
		if item.CanonicalID == id {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

// GrantTemplates builds merged connection grant candidates from the cached
// connection snapshot for key-management UIs.
func (c *Controller) GrantTemplates() []GrantTemplate {
	connections := c.cachedConnections()
	byID := make(map[string]mcpserver.Connection, len(connections))
	for _, item := range connections {
		byID[item.ID] = item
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
				SupportsFiles:  primary.Supports("read"),
				SupportsSSH:    primary.Supports("exec"),
				Sources:        []store.MCPGrant{{ConnectionID: id, EndpointDigest: primary.Identity}},
			})
		}
		if item.ID != id {
			grants[index].Sources = append(grants[index].Sources, store.MCPGrant{
				ConnectionID:   item.ID,
				EndpointDigest: item.Identity,
			})
		}
	}
	return grants
}

// ListKeys reads all persisted MCP access keys (without secrets).
func (c *Controller) ListKeys(ctx context.Context) ([]store.MCPKey, error) {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return nil, err
	}
	db := c.app.Store()
	if db == nil {
		return nil, app.ErrNotBooted
	}
	keys, err := db.MCPKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.MCPKey, len(keys))
	for i, k := range keys {
		out[i] = cloneMCPKey(k)
	}
	return out, nil
}

// CreateKey validates and creates a new MCP access key, returning the persisted
// key record and its one-time plaintext bearer secret.
func (c *Controller) CreateKey(ctx context.Context, key store.MCPKey) (store.MCPKey, string, error) {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return store.MCPKey{}, "", err
	}
	created, secret, err := c.service.CreateKey(ctx, key)
	if err != nil {
		return store.MCPKey{}, "", err
	}
	return cloneMCPKey(created), secret, nil
}

// UpdateKey validates and updates an existing non-revoked MCP access key,
// immediately cancelling or quiescing any active work that lost authorization.
func (c *Controller) UpdateKey(ctx context.Context, key store.MCPKey) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	return c.service.UpdateKey(ctx, key)
}

// SetKeyState transitions an MCP access key to "active", "disabled", or
// "revoked" and quiesces affected active work.
func (c *Controller) SetKeyState(ctx context.Context, id, state string) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	return c.service.SetKeyState(ctx, id, state)
}

// DeleteKey permanently revokes an MCP access key via SetKeyState(ctx, id,
// "revoked"). Keys are irreversibly revoked rather than hard-deleted so audit
// history remains intact while clearing grants, directories, and active work.
func (c *Controller) DeleteKey(ctx context.Context, id string) error {
	return c.SetKeyState(ctx, id, "revoked")
}

// ListPolicies reads all persisted MCP command and file interception policies.
func (c *Controller) ListPolicies(ctx context.Context) ([]store.MCPPolicy, error) {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return nil, err
	}
	db := c.app.Store()
	if db == nil {
		return nil, app.ErrNotBooted
	}
	policies, err := db.MCPPolicies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.MCPPolicy, len(policies))
	for i, p := range policies {
		out[i] = cloneMCPPolicy(p)
	}
	return out, nil
}

// SavePolicy validates and saves an MCP interception policy and re-evaluates
// active SSH commands against the updated rule set.
func (c *Controller) SavePolicy(ctx context.Context, policy store.MCPPolicy) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	return c.service.SavePolicy(ctx, policy)
}

// SetPolicyEnabled enables or disables an existing MCP interception policy.
func (c *Controller) SetPolicyEnabled(ctx context.Context, id string, enabled bool) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	return c.service.SetPolicyEnabled(ctx, id, enabled)
}

// DeletePolicy removes an existing MCP interception policy by ID.
func (c *Controller) DeletePolicy(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	return c.service.DeletePolicy(ctx, id)
}

// ListOperations queries paginated MCP audit operations along with overall/today
// totals and per-operation file and task summaries.
func (c *Controller) ListOperations(ctx context.Context, filter store.MCPOperationFilter) (OperationPage, error) {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return OperationPage{}, err
	}
	db := c.app.Store()
	if db == nil {
		return OperationPage{}, app.ErrNotBooted
	}

	page := OperationPage{
		Files:      make(map[string][]store.MCPFileEvent),
		FileTotals: make(map[string]int),
		FileStates: make(map[string]map[string]int),
		Tasks:      make(map[int]store.MCPTask),
	}
	var err error
	page.Operations, page.Filtered, err = db.MCPOperations(ctx, filter)
	if err != nil {
		return OperationPage{}, err
	}
	_, page.Total, err = db.MCPOperations(ctx, store.MCPOperationFilter{Limit: 1})
	if err != nil {
		return OperationPage{}, err
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	_, page.TodayCalls, err = db.MCPOperations(ctx, store.MCPOperationFilter{Since: today, Limit: 1, ToolsOnly: true})
	if err != nil {
		return OperationPage{}, err
	}
	_, page.TodayIntercepted, err = db.MCPOperations(ctx, store.MCPOperationFilter{
		Since:    today,
		Statuses: []string{"intercepted", "partial_intercepted"},
		Limit:    1,
	})
	if err != nil {
		return OperationPage{}, err
	}
	for _, op := range page.Operations {
		files, fileTotal, fileStates, err := db.MCPFileSummary(ctx, op.ID, 1000, 0)
		if err != nil {
			return OperationPage{}, err
		}
		page.Files[op.ID] = files
		page.FileTotals[op.ID] = fileTotal
		page.FileStates[op.ID] = fileStates
		if op.TaskID > 0 {
			task, err := db.MCPTask(ctx, op.TaskID)
			if err != nil {
				return OperationPage{}, err
			}
			page.Tasks[task.ID] = task
		}
	}
	return page, nil
}

// OperationDetail loads the complete audit detail for a single operation ID,
// including file events, associated transfer task, and captured request/response
// payload when present.
func (c *Controller) OperationDetail(ctx context.Context, id string) (OperationDetail, error) {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return OperationDetail{}, err
	}
	db := c.app.Store()
	if db == nil {
		return OperationDetail{}, app.ErrNotBooted
	}
	op, err := db.MCPOperation(ctx, id)
	if err != nil {
		return OperationDetail{}, err
	}
	files, total, states, err := db.MCPFileSummary(ctx, op.ID, 1000, 0)
	if err != nil {
		return OperationDetail{}, err
	}
	detail := OperationDetail{
		Operation:  op,
		Files:      files,
		FileTotal:  total,
		FileStates: states,
	}
	if op.TaskID > 0 {
		task, err := db.MCPTask(ctx, op.TaskID)
		if err != nil {
			return OperationDetail{}, err
		}
		detail.Task = &task
	}
	payload, err := db.MCPPayload(ctx, op.ID)
	if err == nil {
		detail.Payload = &payload
	} else if !errors.Is(err, sql.ErrNoRows) {
		return OperationDetail{}, err
	}
	return detail, nil
}

// PruneAudit deletes finished MCP audit records older than retentionDays.
func (c *Controller) PruneAudit(ctx context.Context, retentionDays int) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if err := c.checkReady(ctx); err != nil {
		return err
	}
	if retentionDays < 1 || retentionDays > 3650 {
		return errcode.New("messageInvalidMcpListenerOrRetentionConfiguration")
	}
	db := c.app.Store()
	if db == nil {
		return app.ErrNotBooted
	}
	if err := db.MCPPrune(ctx, time.Now().AddDate(0, 0, -retentionDays)); err != nil {
		return err
	}
	c.markDirty()
	return nil
}

// ControlTask pauses, resumes, or cancels one MCP background transfer task.
func (c *Controller) ControlTask(ctx context.Context, taskID int, action string) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if c.closed.Load() {
		return ErrControllerClosed
	}
	err := c.backend.ControlTask(ctx, taskID, action)
	if err == nil {
		c.markDirty()
	}
	return err
}

// ValidateMigration validates MCP settings, access keys, and interception
// policies in db. It is pure and safe to pass directly to app.ValidateDatabase.
func (c *Controller) ValidateMigration(ctx context.Context, db *store.Store) error {
	return ValidateMigration(ctx, db)
}

// ValidateMigration validates MCP settings, access keys, and interception
// policies in a candidate migration database without touching any running
// service. Ready to pass directly into app.ValidateDatabase.
func ValidateMigration(ctx context.Context, db *store.Store) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if db == nil {
		return errors.New("database store is nil")
	}
	var mcpData []byte
	found, err := db.ReadSetting(ctx, "mcp", &mcpData)
	if err != nil {
		return err
	}
	if found {
		var cfg mcpserver.Config
		if err := json.Unmarshal(mcpData, &cfg); err != nil {
			return fmt.Errorf("read MCP settings: %w", err)
		}
		if cfg.Host == "" || cfg.Port < 1 || cfg.Port > 65535 || cfg.RetentionDays < 1 || cfg.RetentionDays > 3650 {
			return errcode.New("messageInvalidMcpListenerOrRetentionConfiguration")
		}
	}
	keys, err := db.MCPKeys(ctx)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key.ID == "" || strings.TrimSpace(key.Name) == "" || len(key.Name) > 200 ||
			(key.State != "active" && key.State != "disabled" && key.State != "revoked") || len(key.Digest) == 0 {
			return errors.New("invalid MCP key record")
		}
		if key.State != "revoked" {
			for _, dirs := range [][]string{key.UploadDirs, key.DownloadDirs} {
				for _, dir := range dirs {
					if _, err := mcpserver.LocalPath(dir); err != nil {
						return err
					}
				}
			}
		}
	}
	policies, err := db.MCPPolicies(ctx)
	if err != nil {
		return err
	}
	for _, p := range policies {
		if p.ID == "" || p.Version < 1 {
			return errors.New("invalid MCP policy record")
		}
		if err := mcpserver.ValidatePolicy(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) checkReady(ctx context.Context) error {
	if c.closed.Load() {
		return ErrControllerClosed
	}
	return c.backend.Available(ctx)
}

func cloneMCPKey(k store.MCPKey) store.MCPKey {
	k.Digest = slices.Clone(k.Digest)
	k.Grants = slices.Clone(k.Grants)
	k.UploadDirs = slices.Clone(k.UploadDirs)
	k.DownloadDirs = slices.Clone(k.DownloadDirs)
	return k
}

func cloneMCPPolicy(p store.MCPPolicy) store.MCPPolicy {
	p.ConnectionIDs = slices.Clone(p.ConnectionIDs)
	p.KeyIDs = slices.Clone(p.KeyIDs)
	p.CommandRules = slices.Clone(p.CommandRules)
	if len(p.FileRules) > 0 {
		rules := make([]store.MCPFileRule, len(p.FileRules))
		for i, r := range p.FileRules {
			r.DeniedActions = maps.Clone(r.DeniedActions)
			rules[i] = r
		}
		p.FileRules = rules
	}
	return p
}
