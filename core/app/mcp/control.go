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

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	svctransfer "github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

type StatusSnapshot = mcpadmin.StatusSnapshot
type GrantTemplate = mcpadmin.GrantTemplate
type OperationPage = mcpadmin.OperationPage
type OperationDetail = mcpadmin.OperationDetail

// Start begins serving MCP HTTP requests when the application is PhaseReady.
func (c *Controller) Start(ctx context.Context) error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	return c.start(ctx)
}

func (c *Controller) start(ctx context.Context) error {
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
	if err == nil {
		c.startAutoPrune()
	}
	c.markDirty()
	return err
}

func (c *Controller) runAutoPruneOnce() {
	if c.isClosing() || c.app == nil || !c.app.BusinessReady() || c.service == nil {
		return
	}
	cfg, _, _, _ := c.service.Status()
	if !cfg.AutoPrune || !mcpadmin.ValidRetentionDays(cfg.RetentionDays) {
		return
	}
	db := c.app.Store()
	if db == nil {
		return
	}
	done := c.app.PersistWriter().SubmitAsync(c.app.Context(), func(wctx context.Context) error {
		if c.isClosing() || c.app == nil || !c.app.BusinessReady() || c.service == nil {
			return nil
		}
		latest, _, _, _ := c.service.Status()
		if !latest.AutoPrune || !mcpadmin.ValidRetentionDays(latest.RetentionDays) {
			return nil
		}
		pruneCtx, cancel := context.WithTimeout(wctx, 10*time.Second)
		defer cancel()
		cutoff := time.Now().AddDate(0, 0, -latest.RetentionDays)
		if err := db.MCPPrune(pruneCtx, cutoff); err != nil {
			return err
		}
		c.markDataDirty()
		return nil
	})
	c.startAsync(func() {
		c.observeAutoPrune(done)
	})
}

func (c *Controller) observeAutoPrune(done <-chan error) {
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, app.ErrPersistWriterClosed) && c.app.Phase() != app.PhaseQuitting {
			if c.onStorageFault != nil {
				c.onStorageFault(fmt.Errorf("prune MCP audit records: %w", err))
			}
		}
	case <-c.pruneStop:
	}
}

func (c *Controller) startAutoPrune() bool {
	started := false
	c.pruneOnce.Do(func() {
		started = true
		c.startAsync(func() {
			c.runAutoPruneOnce()
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-c.pruneStop:
					return
				case <-c.app.Context().Done():
					return
				case <-ticker.C:
					c.runAutoPruneOnce()
				}
			}
		})
	})
	return started
}

// StartIfEnabled starts the MCP HTTP server if Enabled is set, and resumes
// scheduled audit pruning if AutoPrune is enabled, when the application is
// PhaseReady.
func (c *Controller) StartIfEnabled(ctx context.Context) error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	return c.startIfEnabled(ctx)
}

func (c *Controller) startIfEnabled(ctx context.Context) error {
	if c.isClosing() || !c.app.BusinessReady() {
		return nil
	}
	cfg, _, _, _ := c.service.Status()
	if cfg.AutoPrune {
		c.startAutoPrune()
	}
	if !cfg.Enabled {
		return nil
	}
	return c.start(ctx)
}

// Automatic transitions are serialized with explicit start and configuration.
func (c *Controller) startOnReady() {
	ctx, cancel := context.WithTimeout(c.app.Context(), 5*time.Second)
	defer cancel()
	if err := c.StartIfEnabled(ctx); err != nil && c.onStartFault != nil {
		c.onStartFault(err)
	}
}

func (c *Controller) suspend(ctx context.Context) error {
	if err := c.Stop(ctx); err != nil {
		return errcode.Wrap("messageUnableToStopTheMcpService", err)
	}
	return nil
}

func (c *Controller) prepareQuit(ctx context.Context) error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	_, c.quitWasRunning, _, _ = c.service.Status()
	if err := c.stop(ctx); err != nil {
		return errcode.Wrap("messageUnableToStopTheMcpService", err)
	}
	return nil
}

func (c *Controller) quitAborted() error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	wasRunning := c.quitWasRunning
	c.quitWasRunning = false
	if !wasRunning || c.isClosing() {
		return nil
	}
	ctx, cancel := context.WithTimeout(c.app.Context(), 5*time.Second)
	defer cancel()
	if err := c.start(ctx); err != nil {
		return errcode.Wrap("messageUnableToStartTheMcpService", err)
	}
	return nil
}

// Stop stops the MCP HTTP server, cancels all pending command approvals,
// quiesces in-flight MCP tasks, and closes every transport in conn.ScopeMCP
// while leaving conn.ScopeTerminal completely untouched. Stop is idempotent.
func (c *Controller) Stop(ctx context.Context) error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	return c.stop(ctx)
}

func (c *Controller) stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.approvals != nil {
		c.approvals.CancelAll()
	}
	var err error
	if c.service != nil {
		err = c.service.stopWith(ctx, c.closeMCPTransports)
	}
	c.closeMCPTransports()
	if !c.closed.Load() {
		c.markDirty()
	}
	return err
}

// Close permanently shuts down the MCP controller, stopping HTTP requests,
// quiescing running MCP transfers while preserving audit state transitions and
// file finalization hooks, closing ScopeMCP transports, and waiting for
// background audit observers. If MCP transfers are still draining when the
// close wait expires, Close returns an error wrapping ErrMCPTransfersDraining
// while application-side persistence continues recording their audit updates.
// Close is idempotent.
func (c *Controller) Close() error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	c.closeOnce.Do(func() {
		// Reject new incoming work immediately while keeping handleTransferStateChange
		// active until MCP transfers finish quiescing so paused/final audit states
		// are recorded.
		c.closing.Store(true)
		if c.pruneStop != nil {
			close(c.pruneStop)
		}
		if c.approvals != nil {
			c.approvals.Close()
		}
		if c.service != nil {
			c.closeErr = c.service.Close()
		}
		var tr *svctransfer.Service
		appRef := c.app
		if appRef != nil {
			tr = appRef.Transfer()
		}
		if tr != nil {
			_ = tr.QuiesceByMCPKey("", true)
		}
		c.closeMCPTransports()
		if tr != nil {
			quiesceCtx, cancel := context.WithTimeout(context.Background(), mcpCloseQuiesceTimeout)
			quiesceErr := tr.WaitMCPQuiesced(quiesceCtx)
			cancel()
			if quiesceErr != nil {
				c.closeErr = errors.Join(c.closeErr, fmt.Errorf("%w: %v", ErrMCPTransfersDraining, quiesceErr))
			}
		}
		c.closed.Store(true)
		c.asyncMu.Lock()
		c.asyncClosed = true
		c.asyncMu.Unlock()
		if tr != nil {
			// Install stateless fail-closed hooks so this closed Controller can be
			// released without allowing paused or straggling MCP transfers to resume
			// or bypass authorization checks, while per-file audit writes continue
			// through App.RecordMCPTransferNode and task/operation states commit
			// atomically via App.SaveTransfersWithMCP.
			tr.SetMCPHooks(svctransfer.MCPHooks{
				MCPAccepting: func() bool { return false },
				MCPCheck: func(context.Context, svctransfer.TaskSnapshot, fileclient.Client, fileclient.Client, *svctransfer.Node, string) error {
					return ErrControllerClosed
				},
				MCPFinish: func(ctx context.Context, task svctransfer.TaskSnapshot, node *svctransfer.Node, result error) error {
					if appRef == nil {
						return nil
					}
					return appRef.RecordMCPTransferNode(ctx, task, node, result)
				},
			})
		}
		if appRef != nil {
			if cn := appRef.Conn(); cn != nil {
				cn.SetPromptStateHook(nil)
			}
		}
		if c.unregisterTrim != nil {
			c.unregisterTrim()
		}
		if c.activity != nil {
			c.activity.Close()
		}
		c.asyncWG.Wait()
		if appRef != nil {
			appRef.DetachLifecycle(c.lifecycle)
		}
	})
	return c.closeErr
}

// Configure updates and persists the MCP listener and audit retention settings.
// When disabling the service, pending approvals are canceled and ScopeMCP
// transports are closed.
func (c *Controller) Configure(ctx context.Context, cfg Config) error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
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
	prevCfg, _, _, _ := c.service.Status()
	var beforeDrain func()
	if !cfg.Enabled {
		beforeDrain = func() {
			c.approvals.CancelAll()
			c.closeMCPTransports()
		}
	}
	err := c.service.configureWith(ctx, cfg, beforeDrain)
	if err == nil {
		if !cfg.Enabled {
			c.quitWasRunning = false
			c.approvals.CancelAll()
			c.closeMCPTransports()
		}
		if cfg.Enabled || cfg.AutoPrune {
			started := c.startAutoPrune()
			if !started && cfg.AutoPrune && !prevCfg.AutoPrune {
				c.startAsync(c.runAutoPruneOnce)
			}
		}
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
			case svctransfer.Queued:
				queuedTasks++
			case svctransfer.Paused:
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
func (c *Controller) RefreshConnections(ctx context.Context) ([]ConnectionInfo, error) {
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
	out := make([]ConnectionInfo, len(conns))
	for i, item := range conns {
		out[i] = cloneConnectionInfo(item.ConnectionInfo)
	}
	return out, nil
}

// ConnectionsSnapshot returns the latest cached pure-value MCP connections list.
func (c *Controller) ConnectionsSnapshot() []ConnectionInfo {
	return c.cachedConnections()
}

// GrantTemplates builds merged connection grant candidates from the cached
// connection snapshot for key-management UIs.
func (c *Controller) GrantTemplates() []GrantTemplate {
	connections := c.cachedConnections()
	byID := make(map[string]ConnectionInfo, len(connections))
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
func (c *Controller) ListKeys(ctx context.Context) ([]mcpadmin.Key, error) {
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
	out := make([]mcpadmin.Key, len(keys))
	for i, k := range keys {
		out[i] = mcpadmin.Key{
			ID: k.ID, Name: k.Name, Prefix: k.Prefix, State: k.State,
			CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt, Grants: k.Grants,
			UploadDirs: k.UploadDirs, DownloadDirs: k.DownloadDirs,
		}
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
// totals and per-operation task summaries. File details are loaded on demand.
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

	page := OperationPage{Tasks: make(map[int]store.MCPTask)}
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
	page.TodayCalls, err = db.MCPCallCountSince(ctx, today)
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

// CallCountSince returns the audit count of tool calls since the given time.
func (c *Controller) CallCountSince(ctx context.Context, since time.Time) (int, error) {
	if err := c.checkReady(ctx); err != nil {
		return 0, err
	}
	db := c.app.Store()
	if db == nil {
		return 0, app.ErrNotBooted
	}
	return db.MCPCallCountSince(ctx, since)
}

// CallHistory returns bucketed tool call counts starting at start.
func (c *Controller) CallHistory(ctx context.Context, start time.Time, bucket time.Duration, count int) ([]mcpadmin.CallBucket, error) {
	if err := c.checkReady(ctx); err != nil {
		return nil, err
	}
	db := c.app.Store()
	if db == nil {
		return nil, app.ErrNotBooted
	}
	return db.MCPCallHistory(ctx, start, bucket, count)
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
	if !mcpadmin.ValidRetentionDays(retentionDays) {
		return errcode.New("messageInvalidMcpListenerOrRetentionConfiguration")
	}
	db := c.app.Store()
	if db == nil {
		return app.ErrNotBooted
	}
	if err := db.MCPPrune(ctx, time.Now().AddDate(0, 0, -retentionDays)); err != nil {
		return err
	}
	c.markDataDirty()
	return nil
}

// ControlTask pauses, resumes, or cancels one MCP background transfer task.
func (c *Controller) ControlTask(ctx context.Context, taskID int, action string) error {
	if ctx == nil {
		ctx = c.app.Context()
	}
	if c.isClosing() {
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
		var cfg Config
		if err := json.Unmarshal(mcpData, &cfg); err != nil {
			return fmt.Errorf("read MCP settings: %w", err)
		}
		if !cfg.ValidSettings() {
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
					if _, err := LocalPath(dir); err != nil {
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
		if err := ValidatePolicy(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) checkReady(ctx context.Context) error {
	if c.isClosing() {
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
