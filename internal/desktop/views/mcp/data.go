package mcpview

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/shellcmd"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

type mcpData struct {
	status                              mcpctrl.StatusSnapshot
	connections                         []mcpctrl.Connection
	payload                             *store.MCPAuditPayload
	detailView                          *mcpAuditItem
	detail                              *store.MCPOperation
	detailMissing                       bool
	fileTotals                          map[string]int
	fileStates                          map[string]map[string]int
	keys                                []store.MCPKey
	policies                            []store.MCPPolicy
	operations                          []store.MCPOperation
	files                               map[string][]store.MCPFileEvent
	tasks                               map[int]store.MCPTask
	total, filtered, calls, intercepted int
}

func isBenignMCPError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, mcpctrl.ErrAppUnavailable)
}

func (v *View) connections() []mcpctrl.Connection {
	if v.deps.MCP == nil {
		return nil
	}
	return v.deps.MCP.ConnectionsSnapshot()
}

func (v *View) connectionFilterIDs(id string) []string {
	if v.deps.MCP == nil {
		if id == "" || id == "all" {
			return nil
		}
		return []string{id}
	}
	return v.deps.MCP.ConnectionFilterIDs(id)
}

func (v *View) grantTemplates() []mcpKeyGrant {
	if v.deps.MCP == nil {
		return nil
	}
	templates := v.deps.MCP.GrantTemplates()
	grants := make([]mcpKeyGrant, 0, len(templates))
	for _, tpl := range templates {
		grants = append(grants, mcpKeyGrant{
			ConnectionID:   tpl.ConnectionID,
			EndpointDigest: tpl.EndpointDigest,
			Name:           tpl.Name,
			Protocol:       tpl.Protocol,
			Endpoint:       tpl.Endpoint,
			SupportsFiles:  tpl.SupportsFiles,
			SupportsSSH:    tpl.SupportsSSH,
			Sources:        slices.Clone(tpl.Sources),
		})
	}
	return grants
}

func cloneMCPGrants(grants []mcpKeyGrant) []mcpKeyGrant {
	cloned := slices.Clone(grants)
	for i := range cloned {
		cloned[i].Sources = slices.Clone(cloned[i].Sources)
	}
	return cloned
}

func (g *mcpKeyGrant) updatePermissions() {
	g.AllowRead, g.AllowWrite, g.AllowExec = false, false, false
	for _, s := range g.Sources {
		g.AllowRead, g.AllowWrite, g.AllowExec = g.AllowRead || s.Read, g.AllowWrite || s.Write, g.AllowExec || s.Exec
	}
}

func (g *mcpKeyGrant) setPermission(capability string, enabled bool) {
	for i := range g.Sources {
		if enabled && i != 0 {
			continue
		}
		switch capability {
		case "read":
			g.Sources[i].Read = enabled
		case "write":
			g.Sources[i].Write = enabled
		case "exec":
			g.Sources[i].Exec = enabled
		}
	}
	g.updatePermissions()
}

func (g *mcpKeyGrant) loadPermissions(grants []store.MCPGrant) {
	legacyFiles := false
	for i := range g.Sources {
		source := &g.Sources[i]
		for _, grant := range grants {
			if grant.ConnectionID != source.ConnectionID {
				continue
			}
			if grant.EndpointDigest != source.EndpointDigest {
				g.Warning = locales.Key("messageConnectionDetailsChangedAndThePreviousGrantIsInvalidSelectPermissionsAgainAnd")
				continue
			}
			source.Read, source.Write, source.Exec = grant.Read, grant.Write, grant.Exec
			legacyFiles = legacyFiles || i > 0 && (grant.Read || grant.Write)
		}
	}
	if legacyFiles && g.Warning.Empty() {
		g.Warning = locales.Key("messageShownAsOneConnectionExistingFileGrantsRetainTheOriginalSftpSettingsNew")
	}
	g.updatePermissions()
}

func (v *View) auditFilter() store.MCPOperationFilter {
	if v.state.auditResultFilter != "intercepted" {
		v.state.auditPolicyID = ""
	}
	f := store.MCPOperationFilter{Limit: 20, Offset: max(v.state.auditPage-1, 0) * 20}
	if v.state.auditKeyFilter != "all" {
		f.KeyID = v.state.auditKeyFilter
	}
	f.ConnectionIDs = v.connectionFilterIDs(v.state.auditConnFilter)
	if v.state.auditTypeFilter != "all" {
		if v.state.auditTypeFilter == "policy." {
			f.ActionPrefix = "policy."
		} else if v.state.auditTypeFilter == "mcp." {
			f.ActionPrefix = "mcp."
		} else {
			f.Action = v.state.auditTypeFilter
		}
	}
	switch v.state.auditResultFilter {
	case "intercepted":
		f.Statuses = []string{"intercepted", "partial_intercepted"}
		f.PolicyID = v.state.auditPolicyID
	case "denied":
		f.Statuses = []string{"permission_denied", "authentication_failed"}
	case "done":
		f.Status = "completed"
	}
	if v.state.auditTimeFilter == "today" {
		now := time.Now()
		f.Since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	} else if v.state.auditTimeFilter == "7d" {
		f.Since = time.Now().AddDate(0, 0, -7)
	} else if v.state.auditTimeFilter == "30d" {
		f.Since = time.Now().AddDate(0, 0, -30)
	}
	return f
}

func (v *View) auditQuerySignature(f store.MCPOperationFilter) string {
	return fmt.Sprintf("%d/%d/%s/%v/%s/%s/%s/%v/%s/%s/%s/%t",
		f.Limit, f.Offset, f.KeyID, f.ConnectionIDs, f.Action, f.ActionPrefix,
		f.Status, f.Statuses, f.PolicyID, v.state.auditTimeFilter,
		v.state.selectedAuditID, v.state.auditDrawerOpen)
}

func (v *View) readData(ctx context.Context, filter store.MCPOperationFilter, detailID, locale string) (mcpData, error) {
	ctrl := v.deps.MCP
	data := mcpData{
		status:      ctrl.StatusSnapshot(),
		connections: ctrl.ConnectionsSnapshot(),
		files:       make(map[string][]store.MCPFileEvent),
		fileTotals:  make(map[string]int),
		fileStates:  make(map[string]map[string]int),
		tasks:       make(map[int]store.MCPTask),
	}
	var err error
	data.keys, err = ctrl.ListKeys(ctx)
	if err != nil {
		return data, err
	}
	data.policies, err = ctrl.ListPolicies(ctx)
	if err != nil {
		return data, err
	}
	page, err := ctrl.ListOperations(ctx, filter)
	if err != nil {
		return data, err
	}
	data.operations = page.Operations
	data.filtered = page.Filtered
	data.total = page.Total
	data.calls = page.TodayCalls
	data.intercepted = page.TodayIntercepted
	data.files = page.Files
	data.fileTotals = page.FileTotals
	data.fileStates = page.FileStates
	data.tasks = page.Tasks
	if detailID != "" {
		detail, err := ctrl.OperationDetail(ctx, detailID)
		if errors.Is(err, sql.ErrNoRows) {
			data.detailMissing = true
		} else if err != nil {
			return data, err
		} else {
			op := detail.Operation
			data.detail = &op
			data.payload = detail.Payload
			var task store.MCPTask
			if detail.Task != nil {
				task = *detail.Task
			}
			view, err := mcpAuditView(op, detail.Files, task, locale)
			if err != nil {
				return data, err
			}
			view.FileTotal, view.FileCounts = detail.FileTotal, detail.FileStates
			if err := mcpAuditPayloadView(&view, op, detail.Payload); err != nil {
				return data, err
			}
			data.detailView = &view
		}
	}
	return data, nil
}

func (v *View) applyData(data mcpData, locale string) {
	v.state.rawKeys, v.state.rawPolicies = data.keys, data.policies
	v.state.lastStatusRev = data.status.Rev
	cfg, running, started := data.status.Config, data.status.Running, data.status.StartedAt
	v.state.running, v.state.host, v.state.port = running, cfg.Host, strconv.Itoa(cfg.Port)
	if !v.state.retentionOpen {
		v.state.retentionDays = strconv.Itoa(cfg.RetentionDays)
	}
	v.state.uptime = "—"
	if running {
		v.state.uptime = time.Since(started).Round(time.Second).String()
	}
	v.state.todayCalls, v.state.todayIntercepts = data.calls, data.intercepted
	v.state.auditTotal, v.state.auditFiltered = data.total, data.filtered
	v.state.keys = nil
	for _, key := range data.keys {
		grants := v.grantTemplates()
		var summary []string
		for i := range grants {
			grants[i].loadPermissions(key.Grants)
			var capabilities []string
			if grants[i].AllowRead {
				capabilities = append(capabilities, locales.T("messageRead"))
			}
			if grants[i].AllowWrite {
				capabilities = append(capabilities, locales.T("messageWrite"))
			}
			if grants[i].AllowExec {
				capabilities = append(capabilities, locales.T("messageExecute"))
			}
			if len(capabilities) > 0 {
				summary = append(summary, grants[i].Name+" ("+strings.Join(capabilities, "/")+")")
			} else if !grants[i].Warning.Empty() {
				summary = append(summary, grants[i].Name+locales.T("messageRequiresAuthorizationAgain"))
			}
		}
		lastUsed := locales.T("messageNeverUsed")
		if !key.LastUsedAt.IsZero() {
			lastUsed = localizedDate(locale, key.LastUsedAt.Local(), i18n.MediumStyle, i18n.ShortStyle)
		}
		v.state.keys = append(v.state.keys, mcpSecretKey{
			ID: key.ID, Name: key.Name, Prefix: key.Prefix, State: key.State,
			GrantsSummary: strings.Join(summary, locales.T("commonListSeparator")),
			PolicyHint:    locales.T("messageSubjectToEnabledInterceptionPolicies"),
			Grants:        grants,
			UploadDirs:    key.UploadDirs, DownloadDirs: key.DownloadDirs,
			LastUsed:  lastUsed,
			CreatedAt: localizedDate(locale, key.CreatedAt.Local(), i18n.MediumStyle, i18n.ShortStyle),
		})
	}
	v.state.policies = nil
	for _, p := range data.policies {
		view := mcpPolicy{
			ID: p.ID, Version: p.Version, Name: p.Name, Description: p.Description, Enabled: p.Enabled,
			Category: p.Category, AllConnections: p.AllConnections, Connections: slices.Clone(p.ConnectionIDs),
			AllKeys: p.AllKeys, KeyIDs: slices.Clone(p.KeyIDs), HitsSummary: "—",
		}
		for _, key := range data.keys {
			if slices.Contains(p.KeyIDs, key.ID) {
				view.KeyNames = append(view.KeyNames, key.Name)
			}
		}
		var names []string
		seen := map[string]bool{}
		for _, c := range data.connections {
			matches := slices.Contains(p.ConnectionIDs, c.ID)
			if p.AllConnections {
				matches = p.Category == "files" && c.Supports("read") || p.Category == "ssh" && c.Supports("exec")
				if matches {
					view.Connections = append(view.Connections, c.ID)
				}
			}
			if matches && !seen[c.DisplayID()] {
				seen[c.DisplayID()] = true
				names = append(names, c.Name)
			}
		}
		view.ConnSummary = strings.Join(names, ", ")
		view.ConnSub = locales.Named("mcpSelectedConnectionsCount", "count", len(names))
		if p.AllConnections {
			view.ConnSummary, view.ConnSub = locales.T("messageAllConnections"), locales.T("messageIncludesConnectionsAddedLater")
		}
		if p.Category == "ssh" {
			for _, r := range p.CommandRules {
				view.CmdRules = append(view.CmdRules, mcpCommandRule{Mode: r.Mode, Pattern: r.Pattern, IgnoreCase: r.IgnoreCase})
			}
		} else {
			for _, r := range p.FileRules {
				view.FileRules = append(view.FileRules, mcpFileRule{Side: r.Side, Kind: r.Kind, Path: r.Path, IncludeSubdir: r.IncludeSubdirs, DeniedActions: r.DeniedActions})
			}
		}
		if len(view.CmdRules) > 0 {
			view.RulePrimary = view.CmdRules[0].Pattern
		}
		if len(view.FileRules) > 0 {
			view.RulePrimary = view.FileRules[0].Path
		}
		view.RuleSub = locales.Named("mcpRuleCount", "count", len(view.CmdRules)+len(view.FileRules))
		if slices.ContainsFunc(view.CmdRules, func(r mcpCommandRule) bool { return r.Mode == "contains" }) {
			view.RuleSub += locales.T("messageIncludesFuzzyMatchingFalsePositivesArePossible")
		}
		v.state.policies = append(v.state.policies, view)
	}
	v.state.audits = nil
	v.state.detail = nil
	if data.detailMissing {
		v.state.selectedAuditID = ""
		v.state.auditDrawerOpen = false
	}
	v.state.detail = data.detailView
	for _, op := range data.operations {
		view, err := mcpAuditView(op, data.files[op.ID], data.tasks[op.TaskID], locale)
		if err != nil {
			v.showErrorToast(locales.Fn("messageUnableToParseMcpAuditData"), err)
			return
		}
		view.FileTotal, view.FileCounts = data.fileTotals[op.ID], data.fileStates[op.ID]
		v.state.audits = append(v.state.audits, view)
	}
	if v.state.selectedAuditID == "" && len(v.state.audits) > 0 {
		v.state.selectedAuditID = v.state.audits[0].ID
	}
	v.state.refreshed = time.Now()
	v.notifyDirty()
}

func (v *View) connectionOptions(category int, all bool) []uikit.Option[string] {
	var options []uikit.Option[string]
	if all {
		options = append(options, uikit.Option[string]{Value: "all", Label: locales.T("messageAll")})
	}
	for _, c := range v.connections() {
		if category == 0 && !c.Supports("exec") || category == 1 && !c.Supports("read") {
			continue
		}
		if c.ID != c.DisplayID() {
			continue
		}
		options = append(options, uikit.Option[string]{Value: c.ID, Label: c.Name + " (" + strings.ToUpper(c.Protocol) + ")"})
	}
	return options
}

func (v *View) keyOptions(all bool) []uikit.Option[string] {
	var options []uikit.Option[string]
	if all {
		options = append(options, uikit.Option[string]{Value: "all", Label: locales.T("messageAll")})
	}
	for _, k := range v.state.keys {
		if k.State != "revoked" || all {
			options = append(options, uikit.Option[string]{Value: k.ID, Label: k.Name})
		}
	}
	return options
}

func (v *View) runWork(work func() error, done func(error)) {
	if v.deps.MCP == nil {
		v.showErrorToast(locales.Fn("messageMcpUnavailable"), locales.Err("messageTheMcpBackendWasNotInitializedSuccessfully"))
		return
	}
	if v.state.busy {
		v.showErrorToast(locales.Fn("messageMcpOperationNotPerformed"), locales.Err("messageAnotherMcpManagementOperationIsInProgressTryAgainShortly"))
		v.Refresh()
		return
	}
	v.state.busy = true
	v.notifyDirty()
	v.goWorker(func() {
		err := work()
		v.runOnUI(func() {
			v.state.busy = false
			v.notifyDirty()
			if err != nil {
				v.showErrorToast(locales.Fn("messageMcpOperationFailed"), err)
			}
			if done != nil {
				done(err)
			}
			v.Refresh()
		})
	})
}

func (v *View) queuedTasks(keyID string) int {
	if v.deps.App == nil || v.deps.App.Transfer() == nil {
		return 0
	}
	count := 0
	for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
		if task.Owner == svctransfer.OwnerMCP && task.MCPKeyID == keyID && task.State == svctransfer.Queued {
			count++
		}
	}
	return count
}

func (v *View) pausedTasks() int {
	if v.deps.MCP != nil {
		return v.deps.MCP.StatusSnapshot().PausedTasks
	}
	if v.deps.App == nil || v.deps.App.Transfer() == nil {
		return 0
	}
	count := 0
	for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
		if task.Owner == svctransfer.OwnerMCP && task.State == svctransfer.Paused {
			count++
		}
	}
	return count
}

func (v *View) firstPausedOperationID() string {
	if v.deps.App == nil || v.deps.App.Transfer() == nil {
		return ""
	}
	for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
		if task.Owner == svctransfer.OwnerMCP && task.State == svctransfer.Paused {
			return task.MCPOperationID
		}
	}
	return ""
}

func (v *View) configureBackend() {
	hostAddr, port, enabled, retention := v.state.host, v.state.port, v.state.running, v.state.retentionDays
	portNumber, err := strconv.Atoi(port)
	if err != nil {
		v.showErrorToast(locales.Fn("messageInvalidListeningPort"), err)
		return
	}
	days, err := strconv.Atoi(retention)
	if err != nil {
		v.showErrorToast(locales.Fn("messageInvalidAuditRetentionPeriod"), err)
		return
	}
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error {
		return ctrl.Configure(ctx, mcpctrl.Config{Host: hostAddr, Port: portNumber, Enabled: enabled, RetentionDays: days})
	}, nil)
}

func (v *View) pruneBackend(onDone func()) {
	days, err := strconv.Atoi(v.state.retentionDays)
	if err != nil {
		v.showErrorToast(locales.Fn("messageInvalidRetentionPeriod"), err)
		return
	}
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.PruneAudit(ctx, days) }, func(err error) {
		if err == nil && onDone != nil {
			onDone()
		}
	})
}

func (v *View) saveKey() {
	draft := &v.state.keyModal
	key := store.MCPKey{ID: draft.EditingID, Name: draft.Name, State: "active", UploadDirs: slices.Clone(draft.UploadDirs), DownloadDirs: slices.Clone(draft.DownloadDirs)}
	if key.ID != "" {
		for _, old := range v.state.rawKeys {
			if old.ID == key.ID {
				key.State = old.State
			}
		}
	}
	for _, g := range draft.Grants {
		for _, source := range g.Sources {
			if source.Read || source.Write || source.Exec {
				key.Grants = append(key.Grants, source)
			}
		}
	}
	var secret string
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error {
		if key.ID != "" {
			return ctrl.UpdateKey(ctx, key)
		}
		var err error
		key, secret, err = ctrl.CreateKey(ctx, key)
		return err
	}, func(err error) {
		if err != nil {
			draft.NameError = locales.ErrorText(err)
			return
		}
		v.state.selectedKeyID = key.ID
		if draft.EditingID != "" {
			draft.modal.Close()
		} else {
			draft.GeneratedKey, draft.OneTimeView, draft.SavedConfirmed = secret, true, false
		}
	})
}

func (v *View) savePolicy() {
	form := &v.state.policyDraft
	form.NameError, form.SaveError = locales.Text{}, locales.Text{}
	if strings.TrimSpace(form.Name) == "" {
		form.NameError = locales.Key("messageEnterAPolicyName")
	} else if len(form.Name) > 200 {
		form.NameError = locales.Key("messageThePolicyNameIsTooLongUseNoMoreThanBytes")
	}
	if !form.NameError.Empty() {
		form.Scroll.ScrollTo(0, 0, v.positionAnimation(ui.Animation{}))
		return
	}
	draft := v.state.policyDraft
	p := store.MCPPolicy{
		ID: draft.EditingID, Version: draft.Version + 1, Name: draft.Name, Description: draft.Description,
		Enabled: draft.Enabled, AllConnections: len(draft.Connections) == 0, AllKeys: len(draft.SelectedKeys) == 0,
		Category: "files", ConnectionIDs: slices.Clone(draft.Connections), KeyIDs: slices.Clone(draft.SelectedKeys),
	}
	if draft.CategorySeg == 0 {
		p.Category = "ssh"
		for _, r := range draft.CmdRules {
			p.CommandRules = append(p.CommandRules, store.MCPCommandRule{Mode: r.Mode, Pattern: r.Pattern, IgnoreCase: r.Mode == "command" && r.IgnoreCase})
		}
	} else {
		for _, r := range draft.FileRules {
			p.FileRules = append(p.FileRules, store.MCPFileRule{Side: r.Side, Kind: r.Kind, Path: r.Path, IncludeSubdirs: r.IncludeSubdir, DeniedActions: maps.Clone(r.DeniedActions)})
		}
	}
	if err := mcpctrl.ValidatePolicy(p); err != nil {
		form.SaveError = locales.ErrorText(err)
		form.Scroll.ScrollTo(0, 0, v.positionAnimation(ui.Animation{}))
		return
	}
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.SavePolicy(ctx, p) }, func(err error) {
		if err == nil {
			form.modal.Close()
		} else {
			form.SaveError = locales.ErrorText(err)
			form.Scroll.ScrollTo(0, 0, v.positionAnimation(ui.Animation{}))
		}
	})
}

func (v *View) setKeyState(id, state string, done func(error)) {
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.SetKeyState(ctx, id, state) }, done)
}

func (v *View) togglePolicy(id string) {
	ctrl := v.deps.MCP
	ctx := v.ctx()
	for _, p := range v.state.rawPolicies {
		if p.ID == id {
			enabled := !p.Enabled
			v.runWork(func() error {
				return ctrl.SetPolicyEnabled(ctx, id, enabled)
			}, nil)
			return
		}
	}
}

func (v *View) deletePolicy(id string) {
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.DeletePolicy(ctx, id) }, func(err error) {
		if err == nil {
			if v.state.policyDelete.PolicyID == id {
				v.state.policyDelete.modal.Close()
			}
			if v.state.selectedPolicyID == id {
				v.state.selectedPolicyID = ""
			}
		}
	})
}

func (v *View) controlTask(id, action string) {
	number, err := strconv.Atoi(id)
	if err != nil {
		v.showErrorToast(locales.Fn("messageInvalidTaskId"), err)
		return
	}
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.ControlTask(ctx, number, action) }, nil)
}

func mcpActionName(value string) string {
	if strings.HasPrefix(value, "mcp.") {
		return locales.T("messageProtocolRequest")
	}
	return map[string]string{
		"connections_list": locales.T("messageConnectionDiscovery"),
		"ssh_exec":         locales.T("messageCommandExecution"),
		"files_list":       locales.T("messageDirectoryListing"),
		"files_stat":       locales.T("messageFileInformation"),
		"files_read":       locales.T("messageFileRead"),
		"files_write":      locales.T("messageFileWrite"),
		"files_upload":     locales.T("messageFileUpload"),
		"files_download":   locales.T("messageFileDownload"),
		"authentication":   locales.T("messageAuthenticationFailed"),
		"tasks_list":       locales.T("messageTaskList"),
		"tasks_get":        locales.T("messageTaskLookup"),
		"tasks_cancel":     locales.T("messageTaskCancellation"),
	}[value]
}

func mcpFileActionName(value string) string {
	if value == "exec" {
		return locales.T("messageCommandExecution")
	}
	for _, action := range uikit.DefaultFilePolicyActions() {
		if action.ID == value {
			return action.Label
		}
	}
	return value
}

func mcpStageName(value string) string {
	names := map[string]string{
		"accepted": locales.T("mcpStateAccepted"), "validated": locales.T("mcpStateValidated"),
		"queued": locales.T("messageQueued"), "running": locales.T("messageRunning"),
		"waiting": locales.T("mcpStateWaiting"), "waiting_user": locales.T("mcpStateWaitingUser"),
		"paused": locales.T("messagePaused"), "completed": locales.T("messageCompleted"),
		"failed": locales.T("messageFailed"), "intercepted": locales.T("messageBlockedByPolicy"),
		"partial_intercepted": locales.T("messagePartiallyBlocked"), "permission_denied": locales.T("messagePermissionDenied"),
		"authentication_failed": locales.T("messageAuthenticationFailed"), "cancel_requested": locales.T("messageCancellationRequested"),
		"cancelled": locales.T("mcpStateCancelled"), "timed_out": locales.T("mcpStateTimedOut"),
		"interrupted": locales.T("mcpStateInterrupted"), "skipped": locales.T("mcpStateSkipped"),
		"cleanup_pending": locales.T("mcpStateCleanupPending"), "cleaning": locales.T("mcpStateCleaning"),
	}
	if name, ok := names[value]; ok {
		return name
	}
	return value
}

func mcpUIStatus(value string) uikit.Status {
	statuses := map[string]uikit.Status{
		"queued": uikit.StatusConnecting, "running": uikit.StatusRunning, "waiting": uikit.StatusRunning, "waiting_user": uikit.StatusRunning,
		"paused": uikit.StatusPaused, "interrupted": uikit.StatusPaused, "completed": uikit.StatusDone,
		"intercepted": uikit.StatusIntercepted, "partial_intercepted": uikit.StatusPartialIntercepted,
		"permission_denied": uikit.StatusPermissionDenied, "authentication_failed": uikit.StatusAuthFailed,
		"cancel_requested": uikit.StatusStopping, "cancelling": uikit.StatusStopping,
	}
	if st, ok := statuses[value]; ok {
		return st
	}
	return uikit.StatusError
}

// AuditKeyName maps the sentinel local-user audit key name to its localized label.
func AuditKeyName(name string) string {
	if name == store.LocalUserKeyName {
		return locales.T("messageBurrowLocalUser")
	}
	return name
}

func formatBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, suffix := float64(bytes), "B"
	for _, label := range []string{"KB", "MB", "GB", "TB"} {
		value /= unit
		suffix = label
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

func localizedDate(locale string, value time.Time, date, clock i18n.Style) string {
	return localizedDateOptions(locale, value, i18n.DateOptions{Date: date, Time: clock})
}

func localizedDateOptions(locale string, value time.Time, options i18n.DateOptions) string {
	return i18n.FormatDate(locale, value, options)
}

func commandRuleError(r mcpCommandRule) string {
	if strings.TrimSpace(r.Pattern) == "" {
		return ""
	}
	switch r.Mode {
	case "regex":
		if _, err := regexp.Compile(r.Pattern); err != nil {
			return locales.T("messageInvalidRegularExpression") + err.Error()
		}
	case "command":
		if _, err := shellcmd.ParseRule(r.Pattern, r.IgnoreCase); err != nil {
			return err.Error()
		}
	}
	return ""
}

func mcpAuditView(op store.MCPOperation, files []store.MCPFileEvent, task store.MCPTask, locale string) (mcpAuditItem, error) {
	var request struct {
		Command string `json:"command"`
		Path    string `json:"path"`
		Local   string `json:"local_path"`
	}
	if err := json.Unmarshal(op.Request, &request); err != nil {
		return mcpAuditItem{}, err
	}
	var target mcpctrl.Connection
	if err := json.Unmarshal(op.Target, &target); err != nil {
		return mcpAuditItem{}, err
	}
	view := mcpAuditItem{
		Action: op.Action, ID: op.ID, KeyID: op.KeyID, KeyName: op.KeyName, ConnectionID: op.ConnectionID,
		Time:     localizedDate(locale, op.StartedAt.Local(), i18n.NoStyle, i18n.MediumStyle),
		Day:      localizedDateOptions(locale, op.StartedAt.Local(), i18n.DateOptions{Skeleton: "MMMd"}),
		ConnName: target.Name, ConnHost: target.Host, ConnPort: strconv.Itoa(target.Port), ConnUser: target.User,
		ConnProtocol: strings.ToUpper(target.Protocol), ActionType: mcpActionName(op.Action), Status: mcpUIStatus(op.Status),
		StartTime: localizedDate(locale, op.StartedAt.Local(), i18n.MediumStyle, i18n.MediumStyle), EndTime: locales.T("messageInProgress"), IsCommand: op.Action == "ssh_exec",
		CommandText: request.Command, RemotePath: request.Path, LocalPath: request.Local, OutputStatus: op.Error, Summary: request.Path,
	}
	if view.ActionType == "" {
		view.ActionType = locales.T("messageManagementOperation")
	}
	if view.IsCommand {
		view.Summary = strings.Join(strings.Fields(request.Command), " ")
	} else if strings.HasPrefix(op.Action, "mcp.") {
		view.Summary = strings.TrimPrefix(op.Action, "mcp.")
	}
	if !op.FinishedAt.IsZero() {
		view.EndTime = localizedDate(locale, op.FinishedAt.Local(), i18n.MediumStyle, i18n.MediumStyle)
		view.Duration = op.FinishedAt.Sub(op.StartedAt).Round(time.Millisecond).String()
	} else {
		view.Duration = time.Since(op.StartedAt).Round(time.Second).String()
	}
	var result struct {
		ExitCode  *int `json:"exit_code"`
		Stdout    int  `json:"stdout_bytes"`
		Stderr    int  `json:"stderr_bytes"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(op.Result, &result); err != nil {
		return view, err
	}
	view.ExitCodeText = locales.T("messageUnknownOrNotExecuted")
	if result.ExitCode != nil {
		view.ExitCodeText = strconv.Itoa(*result.ExitCode)
	}
	if view.IsCommand && op.Error == "" {
		view.OutputStatus = locales.Named("mcpOutputSummary", "stdout", formatBytes(int64(result.Stdout)), "stderr", formatBytes(int64(result.Stderr)), "truncated", strconv.FormatBool(result.Truncated))
	}
	for _, event := range op.Timeline {
		view.Timeline = append(view.Timeline, uikit.TimelineItem{
			Stage: mcpStageName(event.Stage), Detail: event.Detail,
			Time: localizedDate(locale, event.At.Local(), i18n.NoStyle, i18n.MediumStyle),
			Tone: uikit.ToneSecondary,
		})
	}
	for i, h := range op.Hits {
		category := locales.T("messageFilePolicy")
		if h.Category == "ssh" {
			category = locales.T("messageCommandPolicy")
		}
		view.PolicyHits = append(view.PolicyHits, mcpPolicyHitSnapshot{
			PolicyID: h.PolicyID, PolicyName: h.Name, Category: category, Version: h.Version,
			RuleSummary: h.Rule, Action: h.Action, ForbiddenText: mcpFileActionName(h.Action),
			HitCountText: fmt.Sprintf(locales.T("messageMatchOf"), i+1, len(op.Hits)),
		})
	}
	latest := make(map[string]int)
	var summaries []store.MCPFileEvent
	for _, f := range files {
		key := f.Side + "\x00" + f.Path
		if i, ok := latest[key]; ok {
			summaries[i] = f
		} else {
			latest[key] = len(summaries)
			summaries = append(summaries, f)
		}
	}
	for _, f := range summaries {
		state := map[string]string{"completed": "ok", "intercepted": "intercepted", "failed": "failed", "skipped": "skipped", "running": "pending", "pending": "pending", "interrupted": "pending"}[f.Status]
		view.Files = append(view.Files, mcpAuditFileItem{Path: f.Path, State: state, Size: formatBytes(f.Bytes), PolicyTag: mcpFileActionName(f.Action)})
	}
	if task.ID > 0 {
		fraction := float32(0)
		if task.Total > 0 {
			fraction = float32(task.Done) / float32(task.Total)
		}
		view.Task = &mcpAuditTask{
			ID: strconv.Itoa(task.ID), Title: view.ActionType + " → " + target.Name,
			Subtitle: mcpStageName(task.State), Transferred: formatBytes(task.Done), Total: formatBytes(task.Total), Fraction: fraction,
			Paused:        task.State == "paused" || task.State == "interrupted" || task.State == "failed" || task.State == "intercepted" || task.State == "partial_intercepted",
			CancelRequest: task.State == "cancel_requested" || task.State == "cancelled" || task.State == "completed",
		}
		if op.Action == "files_write" {
			view.Task.CleanupOnly = true
			view.Task.Title = locales.T("messageOwnedTemporaryFileCleanup") + target.Name
			view.Task.Subtitle = map[string]string{"cleanup_pending": locales.T("messageWaitingForAManualCleanupRetry"), "cleaning": locales.T("messageCleaningUp"), "completed": locales.T("messageCleanupComplete")}[task.State]
			view.Task.Paused = task.State == "cleanup_pending"
			view.Task.CancelRequest = task.State != "cleanup_pending"
		}
		if task.State == "waiting_user" && len(op.Timeline) > 0 {
			view.Task.WaitingPrompt = locales.T("messageWaitingForUser") + op.Timeline[len(op.Timeline)-1].Detail
		}
		view.TransferStat = formatBytes(task.Done) + " / " + formatBytes(task.Total)
	}
	return view, nil
}

func mcpAuditPayloadView(view *mcpAuditItem, op store.MCPOperation, payload *store.MCPAuditPayload) error {
	view.DetailLoaded = true
	pretty := func(value []byte) (string, error) {
		if len(value) == 0 {
			return "", nil
		}
		var formatted bytes.Buffer
		if err := json.Indent(&formatted, value, "", "  "); err != nil {
			return "", err
		}
		return formatted.String(), nil
	}
	request, response := op.Request, op.Result
	if payload != nil {
		view.PayloadSaved = true
		request, response = payload.Request, payload.Response
		view.ResponseSaved = payload.Response != nil
	}
	var err error
	view.RequestJSON, err = pretty(request)
	if err != nil {
		return err
	}
	view.ResponseJSON, err = pretty(response)
	if err != nil {
		return err
	}
	if view.ResponseSaved {
		var metadata struct {
			Truncated bool `json:"capture_truncated"`
		}
		if err := json.Unmarshal(response, &metadata); err != nil {
			return err
		}
		view.ResponseTruncated = metadata.Truncated
	}
	view.FileBodyOmitted = view.PayloadSaved && (op.Action == "files_read" || op.Action == "files_write")
	if view.IsCommand && view.CommandText == "" && payload != nil {
		var envelope map[string]any
		if err := json.Unmarshal(request, &envelope); err != nil {
			return err
		}
		if params, ok := envelope["params"].(map[string]any); ok {
			if arguments, ok := params["arguments"].(map[string]any); ok {
				view.CommandText, _ = arguments["command"].(string)
			}
		}
	}
	if view.ResponseSaved && view.IsCommand {
		type toolResult struct {
			StructuredContent struct {
				Stdout string `json:"stdout"`
				Stderr string `json:"stderr"`
				Error  struct {
					Hits []struct {
						PolicyID string `json:"policy_id"`
						Version  int    `json:"policy_version"`
						Rule     string `json:"rule"`
						Action   string `json:"action"`
						Matched  string `json:"matched"`
						Context  string `json:"context"`
						Via      string `json:"via"`
						Fallback string `json:"fallback"`
					} `json:"hits"`
				} `json:"error"`
			} `json:"structuredContent"`
		}
		var envelope struct {
			Data struct {
				Result    *toolResult `json:"result"`
				SSEEvents []struct {
					Result *toolResult `json:"result"`
				} `json:"sse_events"`
			} `json:"data"`
		}
		if err := json.Unmarshal(response, &envelope); err != nil {
			return err
		}
		applyResult := func(result *toolResult) {
			if result == nil {
				return
			}
			content := result.StructuredContent
			view.Stdout, view.Stderr = content.Stdout, content.Stderr
			for _, evidence := range content.Error.Hits {
				for i := range view.PolicyHits {
					hit := &view.PolicyHits[i]
					if hit.PolicyID != evidence.PolicyID || hit.Version != evidence.Version ||
						hit.RuleSummary != evidence.Rule || hit.Action != evidence.Action {
						continue
					}
					hit.MatchSaved = true
					hit.MatchText, hit.MatchContext = evidence.Matched, evidence.Context
					hit.MatchVia, hit.MatchFallback = evidence.Via, evidence.Fallback
				}
			}
		}
		applyResult(envelope.Data.Result)
		for _, event := range envelope.Data.SSEEvents {
			applyResult(event.Result)
		}
	}
	return nil
}
