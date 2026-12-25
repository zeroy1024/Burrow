package mcpview

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	desktopmcp "github.com/zeroy1024/Burrow/desktop/internal/mcp"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func isBenignMCPError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, desktopmcp.ErrAppUnavailable) || errors.Is(err, desktopmcp.ErrServiceClosed)
}

func (v *View) connections() []desktopmcp.Connection {
	if v.deps.MCP == nil {
		return nil
	}
	return v.deps.MCP.ConnectionsSnapshot()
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

func (v *View) auditQuery() desktopmcp.AuditQuery {
	return desktopmcp.AuditQuery{
		Page:         v.state.auditPage,
		ConnectionID: v.state.auditConnFilter,
		KeyID:        v.state.auditKeyFilter,
		Action:       v.state.auditTypeFilter,
		Result:       v.state.auditResultFilter,
		Period:       v.state.auditTimeFilter,
	}
}

func (v *View) applyData(data desktopmcp.AdminData, locale string) {
	v.state.todayCalls = data.Page.TodayCalls
	v.state.todayIssues = data.Page.TodayIssues
	v.state.auditTotal = data.Page.Total
	v.state.auditFiltered = data.Page.Filtered

	v.state.keys = make([]mcpSecretKey, 0, len(data.Keys))
	for _, key := range data.Keys {
		grants := v.grantTemplates()
		var summary []string
		for i := range grants {
			grants[i].LoadPermissions(key.Grants)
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
			ID:            key.ID,
			Name:          key.Name,
			Prefix:        key.Prefix,
			State:         key.State,
			ApprovalMode:  key.ApprovalMode,
			GrantsSummary: strings.Join(summary, locales.T("commonListSeparator")),
			Grants:        grants,
			UploadDirs:    slices.Clone(key.UploadDirs),
			DownloadDirs:  slices.Clone(key.DownloadDirs),
			LastUsed:      lastUsed,
			CreatedAt:     localizedDate(locale, key.CreatedAt.Local(), i18n.MediumStyle, i18n.ShortStyle),
		})
	}

	audits := make([]mcpAuditItem, 0, len(data.Page.Operations))
	for _, op := range data.Page.Operations {
		audits = append(audits, mcpAuditView(op, locale))
	}
	v.state.audits = audits
	if v.state.selectedAuditID == "" && len(audits) > 0 {
		v.state.selectedAuditID = audits[0].ID
	}
}

// visibleAudits merges active live entries at the top of page 1 and enriches
// persisted rows with in-memory trailing live output when available.
func (v *View) visibleAudits() []mcpAuditItem {
	locale := v.formatLocale()
	base := make([]mcpAuditItem, 0, len(v.state.audits)+len(v.state.liveEntries))
	seen := make(map[string]bool, len(v.state.audits))

	if v.state.auditPage <= 1 {
		for _, entry := range v.state.liveEntries {
			if !entry.Running || !v.liveMatchesFilters(entry) {
				continue
			}
			seen[entry.OperationID] = true
			base = append(base, liveAuditView(entry, locale))
		}
	}

	for _, item := range v.state.audits {
		if seen[item.ID] {
			continue
		}
		if entry, ok := v.state.liveByID[item.ID]; ok {
			item.LiveOutput = entry.Output
			item.LiveTruncated = entry.Truncated
			if entry.Running {
				item.Running = true
				item.Waiting = entry.Status == "waiting_user"
				item.Status = mcpUIStatus(entry.Status)
				item.EndTime = locales.T("messageInProgress")
				item.Duration = time.Since(entry.StartedAt).Round(time.Second).String()
			}
		}
		base = append(base, item)
	}
	return base
}

func (v *View) liveMatchesFilters(entry desktopmcp.LiveEntry) bool {
	if v.state.auditKeyFilter != "all" && v.state.auditKeyFilter != "" && entry.KeyID != v.state.auditKeyFilter {
		return false
	}
	if v.state.auditConnFilter != "all" && v.state.auditConnFilter != "" {
		ids := desktopmcp.ConnectionFilterIDs(v.connections(), v.state.auditConnFilter)
		if !slices.Contains(ids, entry.ConnectionID) {
			return false
		}
	}
	if v.state.auditTypeFilter != "all" && v.state.auditTypeFilter != "" && entry.Action != v.state.auditTypeFilter {
		return false
	}
	if v.state.auditResultFilter != "all" && v.state.auditResultFilter != "" && v.state.auditResultFilter != "running" {
		return false
	}
	return true
}

func liveAuditView(entry desktopmcp.LiveEntry, locale string) mcpAuditItem {
	started := entry.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	endTime := locales.T("messageInProgress")
	duration := time.Since(started).Round(time.Second).String()
	if !entry.Running && !entry.FinishedAt.IsZero() {
		endTime = localizedDate(locale, entry.FinishedAt.Local(), i18n.MediumStyle, i18n.MediumStyle)
		duration = entry.FinishedAt.Sub(started).Round(time.Millisecond).String()
	}
	actionType := mcpActionName(entry.Action)
	if actionType == "" {
		actionType = entry.Action
	}
	return mcpAuditItem{
		ID:            entry.OperationID,
		KeyID:         entry.KeyID,
		KeyName:       entry.KeyName,
		ConnectionID:  entry.ConnectionID,
		ConnName:      entry.ConnectionName,
		Action:        entry.Action,
		ActionType:    actionType,
		Summary:       entry.Summary,
		Time:          localizedDate(locale, started.Local(), i18n.NoStyle, i18n.MediumStyle),
		Day:           localizedDateOptions(locale, started.Local(), i18n.DateOptions{Skeleton: "MMMd"}),
		StartTime:     localizedDate(locale, started.Local(), i18n.MediumStyle, i18n.MediumStyle),
		EndTime:       endTime,
		Duration:      duration,
		ErrorText:     entry.Error,
		LiveOutput:    entry.Output,
		LiveTruncated: entry.Truncated,
		Running:       entry.Running,
		IsCommand:     entry.Action == "ssh_exec",
		Waiting:       entry.Status == "waiting_user",
		Status:        mcpUIStatus(entry.Status),
	}
}

func mcpAuditView(op desktopmcp.Operation, locale string) mcpAuditItem {
	started := op.StartedAt
	endTime := locales.T("messageInProgress")
	duration := time.Since(started).Round(time.Second).String()
	if !op.FinishedAt.IsZero() {
		endTime = localizedDate(locale, op.FinishedAt.Local(), i18n.MediumStyle, i18n.MediumStyle)
		duration = op.FinishedAt.Sub(started).Round(time.Millisecond).String()
	}
	actionType := mcpActionName(op.Action)
	if actionType == "" {
		actionType = op.Action
	}
	return mcpAuditItem{
		ID:           op.ID,
		KeyID:        op.KeyID,
		KeyName:      op.KeyName,
		ConnectionID: op.ConnectionID,
		ConnName:     op.ConnectionName,
		Action:       op.Action,
		ActionType:   actionType,
		Summary:      op.Summary,
		Time:         localizedDate(locale, started.Local(), i18n.NoStyle, i18n.MediumStyle),
		Day:          localizedDateOptions(locale, started.Local(), i18n.DateOptions{Skeleton: "MMMd"}),
		StartTime:    localizedDate(locale, started.Local(), i18n.MediumStyle, i18n.MediumStyle),
		EndTime:      endTime,
		Duration:     duration,
		ErrorCode:    op.ErrorCode,
		ErrorText:    op.Error,
		Running:      op.Status == "running" || op.Status == "waiting_user",
		IsCommand:    op.Action == "ssh_exec",
		Waiting:      op.Status == "waiting_user",
		Status:       mcpUIStatus(op.Status),
	}
}

func (v *View) connectionOptions(all bool) []uikit.Option[string] {
	var options []uikit.Option[string]
	if all {
		options = append(options, uikit.Option[string]{Value: "all", Label: locales.T("messageAll")})
	}
	for _, c := range v.connections() {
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
	v.runWorkWithToast(true, work, done)
}

func (v *View) runWorkWithToast(toastOnError bool, work func() error, done func(error)) {
	if v.deps.MCP == nil {
		v.showErrorToast(locales.Fn("messageMcpUnavailable"), locales.Err("messageTheMcpBackendWasNotInitializedSuccessfully"))
		return
	}
	if v.state.busy {
		if toastOnError {
			v.showErrorToast(locales.Fn("messageMcpOperationNotPerformed"), locales.Err("messageAnotherMcpManagementOperationIsInProgressTryAgainShortly"))
		}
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
			if err != nil && toastOnError {
				v.showErrorToast(locales.Fn("messageMcpOperationFailed"), err)
			}
			if done != nil {
				done(err)
			}
			v.Refresh()
		})
	})
}

func (v *View) configureBackend(update func(*desktopmcp.Config)) {
	ctrl := v.deps.MCP
	if ctrl == nil {
		return
	}
	syncRetention := func() {
		actual, _, _ := ctrl.RuntimeStatus()
		v.state.retentionDays = strconv.Itoa(actual.RetentionDays)
		v.state.autoPrune = actual.AutoPrune
	}
	if v.state.busy {
		syncRetention()
		v.showErrorToast(locales.Fn("messageMcpOperationNotPerformed"), locales.Err("messageAnotherMcpManagementOperationIsInProgressTryAgainShortly"))
		v.Refresh()
		return
	}
	cfg, _, _ := ctrl.RuntimeStatus()
	update(&cfg)
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.Configure(ctx, cfg) }, func(error) {
		syncRetention()
	})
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

func (v *View) configureListener(host string, port int) {
	ctrl := v.deps.MCP
	if ctrl == nil {
		return
	}
	v.state.listenError = locales.Text{}
	if v.state.busy {
		v.state.listenError = locales.Key("messageAnotherMcpManagementOperationIsInProgressTryAgainShortly")
		return
	}
	cfg, _, _ := ctrl.RuntimeStatus()
	cfg.Host, cfg.Port = host, port
	ctx := v.ctx()
	v.runWorkWithToast(false, func() error { return ctrl.Configure(ctx, cfg) }, func(err error) {
		if err != nil {
			if v.state.listenModalOpen {
				v.state.listenError = locales.ErrorText(err)
			} else {
				v.showErrorToast(locales.Fn("messageMcpOperationFailed"), err)
			}
			return
		}
		if v.state.listenModalOpen {
			v.state.listenModal.Close()
		}
	})
}

func (v *View) saveKey() {
	draft := &v.state.keyModal
	draft.NameError = locales.Text{}
	input := desktopmcp.KeyEdit{
		ID:           draft.EditingID,
		Name:         draft.Name,
		ApprovalMode: draft.ApprovalMode,
		UploadDirs:   slices.Clone(draft.UploadDirs),
		DownloadDirs: slices.Clone(draft.DownloadDirs),
		Grants:       cloneMCPGrants(draft.Grants),
	}
	var keyID, secret string
	ctrl, ctx := v.deps.MCP, v.ctx()
	v.runWorkWithToast(false, func() error {
		var err error
		keyID, secret, err = ctrl.SaveKeyEdit(ctx, input)
		return err
	}, func(err error) {
		if err != nil {
			if draft.Open {
				draft.NameError = locales.ErrorText(err)
				draft.Scroll.ScrollTo(0, 0, v.positionAnimation(ui.Animation{}))
				draft.NameHandle.Focus()
			} else {
				v.showErrorToast(locales.Fn("messageMcpOperationFailed"), err)
			}
			return
		}
		v.state.selectedKeyID = keyID
		if draft.EditingID != "" {
			draft.modal.Close()
		} else {
			draft.GeneratedKey, draft.OneTimeView, draft.SavedConfirmed = secret, true, false
		}
	})
}

func (v *View) setKeyState(id, state string, done func(error)) {
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.SetKeyState(ctx, id, state) }, done)
}

func (v *View) confirmKeyState(id, state string) {
	ctrl := v.deps.MCP
	ctx := v.ctx()
	v.state.keyConfirm.Error = locales.Text{}
	v.runWorkWithToast(false, func() error { return ctrl.SetKeyState(ctx, id, state) }, func(err error) {
		if err != nil {
			if v.state.keyConfirm.Open && v.state.keyConfirm.KeyID == id {
				v.state.keyConfirm.Error = locales.ErrorText(err)
			} else {
				v.showErrorToast(locales.Fn("messageMcpOperationFailed"), err)
			}
			return
		}
		if v.state.keyConfirm.Open && v.state.keyConfirm.KeyID == id {
			v.state.keyConfirm.modal.Close()
		}
	})
}

func approvalModeLabel(mode string) string {
	switch mode {
	case "":
		return locales.T("mcpApprovalShortInherit")
	case desktopmcp.ApprovalAuto:
		return locales.T("mcpApprovalModeAuto")
	case desktopmcp.ApprovalAll:
		return locales.T("mcpApprovalModeAll")
	default:
		return locales.T("mcpApprovalModeWritesAndExec")
	}
}

func approvalModeHint(mode string) (string, uikit.Tone) {
	switch mode {
	case desktopmcp.ApprovalAuto:
		return locales.T("mcpApprovalHintAuto"), uikit.ToneWarning
	case desktopmcp.ApprovalAll:
		return locales.T("mcpApprovalHintAll"), uikit.ToneSecondary
	default:
		return locales.T("mcpApprovalHintWritesAndExec"), uikit.ToneSecondary
	}
}

func (v *View) connectionApprovalModeOptions(c *ui.Context) []uikit.Option[string] {
	icon := func(name uikit.IconName) func() {
		return func() {
			uikit.Icon(c, name, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSecondary}).Shrink(0).PassThrough()
		}
	}
	return []uikit.Option[string]{
		{Value: "", Label: locales.T("mcpApprovalShortInherit"), Leading: icon(uikit.IconLink)},
		{Value: desktopmcp.ApprovalWritesAndExec, Label: locales.T("mcpApprovalShortWritesAndExec"), Leading: icon(uikit.IconShield)},
		{Value: desktopmcp.ApprovalAuto, Label: locales.T("mcpApprovalShortAuto"), Leading: icon(uikit.IconZap)},
		{Value: desktopmcp.ApprovalAll, Label: locales.T("mcpApprovalShortAll"), Leading: icon(uikit.IconLock)},
	}
}

func mcpActionName(value string) string {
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
	}[value]
}

func mcpUIStatus(value string) uikit.Status {
	statuses := map[string]uikit.Status{
		"running":               uikit.StatusRunning,
		"waiting_user":          uikit.StatusRunning,
		"completed":             uikit.StatusDone,
		"approval_denied":       uikit.StatusPermissionDenied,
		"permission_denied":     uikit.StatusPermissionDenied,
		"authentication_failed": uikit.StatusAuthFailed,
		"intercepted":           uikit.StatusIntercepted,
		"interrupted":           uikit.StatusInterrupted,
		"cancelled":             uikit.StatusPaused,
		"timed_out":             uikit.StatusError,
		"failed":                uikit.StatusError,
	}
	if st, ok := statuses[value]; ok {
		return st
	}
	return uikit.StatusError
}

// AuditKeyName maps the sentinel local-user audit key name to its localized label.
func AuditKeyName(name string) string {
	if name == desktopmcp.LocalUserKeyName {
		return locales.T("messageBurrowLocalUser")
	}
	return name
}

func localizedDate(locale string, value time.Time, date, clock i18n.Style) string {
	return localizedDateOptions(locale, value, i18n.DateOptions{Date: date, Time: clock})
}

func localizedDateOptions(locale string, value time.Time, options i18n.DateOptions) string {
	return i18n.FormatDate(locale, value, options)
}
