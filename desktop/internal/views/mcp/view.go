// Package mcpview implements Burrow's desktop MCP management view with two
// tabs (Access Keys and unified Activity/Audit Log with live output preview)
// and a global confirmation modal.
package mcpview

import (
	"context"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	desktopmcp "github.com/zeroy1024/Burrow/desktop/internal/mcp"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

// Tab identifies one of the two tabs on the MCP page.
type Tab int

const (
	TabKeys  Tab = 0
	TabAudit Tab = 1
)

// Deps holds injected dependencies for an isolated MCP desktop view.
type Deps struct {
	App            *app.App
	MCP            desktopmcp.Controller
	Host           host.ShellActions
	Dialogs        host.Dialogs
	Theme          func() *theme.Theme
	ThemeEnv       func() host.ThemeEnv
	CopyText       func(string)
	ShowMainWindow func()
	FormatLocale   func() string
	OnDirty        func()
	Workers        *sync.WaitGroup
}

type mcpKeyGrant = desktopmcp.KeyGrant

type mcpSecretKey struct {
	ID, Name, Prefix, State, ApprovalMode, GrantsSummary string
	UploadDirs, DownloadDirs                             []string
	LastUsed, CreatedAt                                  string
	Grants                                               []mcpKeyGrant
}

type mcpAuditItem struct {
	ID, KeyID, KeyName                         string
	ConnectionID, ConnName                     string
	Action, ActionType, Summary                string
	Time, Day, StartTime, EndTime, Duration    string
	ErrorCode, ErrorText                       string
	LiveOutput                                 string
	LiveTruncated, Running, IsCommand, Waiting bool
	Status                                     uikit.Status
}

type mcpKeyModalDraft struct {
	modal                                          uikit.ModalController
	draftID                                        uint64
	Open, OneTimeView, SavedConfirmed, OnlyGranted bool
	EditingID, GeneratedKey, Name, Query           string
	ApprovalMode                                   string
	NameHandle                                     ui.Handle
	EditingMeta, NameError                         locales.Text
	Grants                                         []mcpKeyGrant
	UploadDirs, DownloadDirs                       []string
	Scroll                                         ui.ScrollState
	GrantedSnapshot                                map[string]bool
}

type mcpKeyConfirmDialog struct {
	modal               uikit.ModalController
	Open                bool
	KeyID, Name, Action string
	Error               locales.Text
}

type mcpUIState struct {
	activeTab, keyPage, auditPage         int
	auditTotal, auditFiltered             int
	todayCalls, todayIssues               int
	loadedDataRev                         uint64
	refreshed, started                    time.Time
	running, busy, refreshing, refreshDue bool
	refreshFailed, autoPrune              bool
	auditDrawerOpen, listenModalOpen      bool
	retentionOpen, configModalOpen        bool
	listenModal                           uikit.ModalController
	listenError                           locales.Text
	query                                 desktopmcp.AuditQuery
	host, port, retentionDays             string
	hostDraft, portDraft                  string
	selectedKeyID, selectedAuditID        string
	auditKeyFilter, auditConnFilter       string
	auditTypeFilter, auditTimeFilter      string
	auditResultFilter                     string
	auditDrawerWidth                      float32
	keysScroll, auditScroll, drawerScroll ui.ScrollState
	keys                                  []mcpSecretKey
	audits                                []mcpAuditItem
	liveEntries                           []desktopmcp.LiveEntry
	liveByID                              map[string]desktopmcp.LiveEntry
	pendingApprovals                      []desktopmcp.PendingApproval
	approvalScroll                        ui.ScrollState
	approvalID                            string
	keyModal                              mcpKeyModalDraft
	keyConfirm                            mcpKeyConfirmDialog
}

// View owns all UI state, caches, and modals for Burrow's MCP section.
type View struct {
	deps  Deps
	state mcpUIState

	liveRev     uint64
	approvalRev uint64
	ownedWG     sync.WaitGroup
}

var _ host.ModalSource = (*View)(nil)

// New constructs a standalone MCP View configured with deps.
func New(deps Deps) *View {
	v := &View{deps: deps}
	v.initState()
	return v
}

func (v *View) initState() {
	defaults := desktopmcp.DefaultConfig()
	v.state = mcpUIState{
		host:              defaults.Host,
		port:              strconv.Itoa(defaults.Port),
		activeTab:         int(TabAudit),
		auditDrawerWidth:  v.theme().Size.McpDrawerWidth,
		auditKeyFilter:    "all",
		auditConnFilter:   "all",
		auditTypeFilter:   "all",
		auditTimeFilter:   "all",
		auditResultFilter: "all",
		auditPage:         1,
		keyPage:           1,
		retentionDays:     strconv.Itoa(defaults.RetentionDays),
		liveByID:          map[string]desktopmcp.LiveEntry{},
	}
}

// SetController attaches or replaces the MCP controller.
func (v *View) SetController(ctrl desktopmcp.Controller) {
	v.state.pendingApprovals = nil
	v.state.approvalID = ""
	v.state.liveEntries = nil
	v.state.liveByID = map[string]desktopmcp.LiveEntry{}
	v.deps.MCP = ctrl
	v.liveRev = 0
	v.approvalRev = 0
	v.state.loadedDataRev = 0
	v.state.refreshDue = true
	v.SyncFromController()
}

// Wait blocks until all async background workers owned internally by View finish.
func (v *View) Wait() {
	v.ownedWG.Wait()
}

// ActiveModal implements host.ModalSource.
func (v *View) ActiveModal() string {
	switch {
	case v.HasPendingApproval():
		return "mcp-approval"
	case v.state.keyModal.Open:
		return "mcp-key"
	case v.state.keyConfirm.Open:
		return "mcp-key-confirm"
	case v.state.listenModalOpen:
		return "mcp-listen"
	case v.state.retentionOpen:
		return "mcp-retention"
	case v.state.configModalOpen:
		return "mcp-client-config"
	default:
		return ""
	}
}

// ActiveTab returns the currently selected MCP tab.
func (v *View) ActiveTab() Tab {
	return Tab(v.state.activeTab)
}

// SetTab switches the active MCP tab.
func (v *View) SetTab(tab Tab) {
	if tab < TabKeys || tab > TabAudit {
		return
	}
	v.state.activeTab = int(tab)
	v.notifyDirty()
}

// Busy reports whether an asynchronous MCP management operation is in flight.
func (v *View) Busy() bool {
	return v.state.busy
}

// HasPendingApproval reports whether at least one confirmation request is queued.
func (v *View) HasPendingApproval() bool {
	if v.deps.MCP != nil {
		return v.deps.MCP.ApprovalCount() > 0
	}
	return len(v.state.pendingApprovals) > 0
}

// RunningCount reports how many MCP tool operations are actively executing.
func (v *View) RunningCount() int {
	if v.deps.MCP != nil {
		return v.deps.MCP.RunningCount()
	}
	count := 0
	for _, e := range v.state.liveEntries {
		if e.Running {
			count++
		}
	}
	return count
}

// ClearTransientState resets transient overlay state when switching sections.
func (v *View) ClearTransientState() {}

// HandleShortcut executes an MCP section keyboard shortcut.
func (v *View) HandleShortcut(actionID string) bool {
	switch actionID {
	case "session.new":
		v.OpenNewKeyModal()
		v.notifyDirty()
		return true
	case "tab.select.1":
		v.SetTab(TabKeys)
		return true
	case "tab.select.2":
		v.SetTab(TabAudit)
		return true
	default:
		return false
	}
}

// ToggleService starts or stops the MCP HTTP service asynchronously.
func (v *View) ToggleService() {
	if !v.businessReady() || v.state.busy || v.deps.MCP == nil {
		return
	}
	ctrl := v.deps.MCP
	snap := ctrl.StatusSnapshot()
	cfg := snap.Config
	cfg.Enabled = !snap.Running
	ctx := v.ctx()
	v.runWork(func() error { return ctrl.Configure(ctx, cfg) }, func(err error) {
		if err != nil && v.deps.ShowMainWindow != nil {
			v.deps.ShowMainWindow()
		}
	})
}

// SyncFromController reconciles pending approvals, live entries, and listener
// status after an app.TopicMCP notification.
func (v *View) SyncFromController() {
	if v.deps.MCP == nil {
		return
	}
	v.syncLive()
	v.syncPendingApprovals()
	cfg, running, started := v.deps.MCP.RuntimeStatus()
	v.state.running, v.state.started = running, started
	v.state.host, v.state.port = cfg.Host, strconv.Itoa(cfg.Port)
	if !v.state.retentionOpen {
		v.state.retentionDays = strconv.Itoa(cfg.RetentionDays)
		v.state.autoPrune = cfg.AutoPrune
	}
}

func (v *View) syncLive() {
	if v.deps.MCP == nil {
		return
	}
	rev := v.deps.MCP.LiveRevision()
	if v.liveRev == rev {
		return
	}
	snapRev, entries := v.deps.MCP.LiveSnapshot()
	v.liveRev = snapRev
	v.state.liveEntries = entries
	byID := make(map[string]desktopmcp.LiveEntry, len(entries))
	for _, e := range entries {
		byID[e.OperationID] = e
	}
	v.state.liveByID = byID
}

func (v *View) syncPendingApprovals() {
	if v.deps.MCP == nil {
		return
	}
	revision := v.deps.MCP.ApprovalRevision()
	if v.approvalRev == revision {
		return
	}
	v.approvalRev = revision
	pending := v.deps.MCP.PendingApprovals()
	previous := v.state.pendingApprovals
	v.state.pendingApprovals = pending
	for _, old := range previous {
		if !slices.ContainsFunc(pending, func(p desktopmcp.PendingApproval) bool { return p.ID == old.ID }) {
			if old.ID == v.state.approvalID {
				v.state.approvalID = ""
			}
			if v.deps.Host != nil {
				title := locales.Key("mcpReviewGone")
				if !old.ExpiresAt.IsZero() && !time.Now().Before(old.ExpiresAt) {
					title = locales.Key("mcpReviewTimeout")
				}
				v.deps.Host.ShowToast(host.Toast{
					ID:        old.ID,
					TitleText: title,
					Detail:    old.KeyName + " · " + old.Connection.Name,
					Tone:      uikit.ToneWarning,
				})
			}
		}
	}
	if len(pending) > 0 && len(previous) == 0 {
		if v.deps.ShowMainWindow != nil {
			v.deps.ShowMainWindow()
		}
	}
}

// Tick loads persisted MCP data while the main window displays the MCP page.
func (v *View) Tick(c *ui.Context) {
	ctrl := v.deps.MCP
	if ctrl == nil {
		return
	}
	v.SyncFromController()
	hidden := c != nil && c.WindowHidden()
	if hidden || !v.inMCPSection() || !v.businessReady() {
		return
	}
	if c != nil {
		if v.RunningCount() > 0 {
			c.After(250 * time.Millisecond)
		} else {
			c.After(time.Second)
		}
	}
	if v.state.refreshing {
		return
	}
	recent := time.Since(v.state.refreshed) < time.Second
	if v.state.refreshFailed && recent && !v.state.refreshDue {
		return
	}
	query := v.auditQuery()
	dataRev := ctrl.DataRevision()
	current := v.state.loadedDataRev == dataRev && v.state.query == query
	if current && recent && !v.state.refreshDue {
		return
	}
	v.state.refreshDue = false
	v.state.refreshing = true
	ctx := v.ctx()
	locale := v.formatLocale()
	v.goWorker(func() {
		_, connErr := ctrl.RefreshConnections(ctx)
		var (
			data    desktopmcp.AdminData
			dataErr error
		)
		if connErr == nil {
			data, dataErr = ctrl.ReadAdminData(ctx, query)
		}
		v.runOnUI(func() {
			v.state.refreshing = false
			if ctrl != v.deps.MCP {
				v.notifyDirty()
				return
			}
			v.state.refreshed = time.Now()
			v.state.refreshFailed = true
			if connErr != nil {
				if !isBenignMCPError(connErr) {
					v.showErrorToast(locales.Fn("messageUnableToReadMcpConnections"), connErr)
				}
			} else if dataErr != nil {
				if !isBenignMCPError(dataErr) {
					v.showErrorToast(locales.Fn("messageUnableToReadMcpData"), dataErr)
				}
			} else {
				v.applyData(data, locale)
				v.state.refreshFailed = false
				v.state.loadedDataRev, v.state.query = dataRev, query
			}
			v.notifyDirty()
		})
	})
}

// Refresh requests a reload on the next visible MCP frame.
func (v *View) Refresh() {
	v.state.refreshDue = true
	v.notifyDirty()
}

func (v *View) theme() *theme.Theme {
	if v.deps.Theme != nil {
		if t := v.deps.Theme(); t != nil {
			return t
		}
	}
	if v.deps.ThemeEnv != nil {
		if env := v.deps.ThemeEnv(); env.Tokens != nil {
			return env.Tokens
		}
	}
	return theme.Current()
}

func (v *View) themeEnv() host.ThemeEnv {
	if v.deps.ThemeEnv != nil {
		env := v.deps.ThemeEnv()
		if env.Tokens == nil {
			env.Tokens = v.theme()
		}
		return env
	}
	return host.ThemeEnv{Tokens: v.theme()}
}

func (v *View) motion(c *ui.Context) uikit.MotionMode {
	return v.themeEnv().Motion(c)
}

func (v *View) reduceMotion(c *ui.Context) bool {
	return v.themeEnv().ReducedMotion(c)
}

func (v *View) positionAnimation(anim ui.Animation) ui.Animation {
	return v.themeEnv().PositionAnimation(anim)
}

func (v *View) cardProps(c *ui.Context, variant uikit.CardVariant) uikit.CardProps {
	return v.themeEnv().CardProps(c, variant)
}

func (v *View) ctx() context.Context {
	if v.deps.App != nil {
		if ctx := v.deps.App.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (v *View) businessReady() bool {
	if v.deps.App != nil {
		return v.deps.App.BusinessReady()
	}
	return v.deps.MCP != nil
}

func (v *View) inMCPSection() bool {
	if v.deps.Host == nil {
		return true
	}
	return v.deps.Host.CurrentSection() == host.SectionMCP
}

func (v *View) goWorker(fn func()) {
	wg := v.deps.Workers
	if wg == nil {
		wg = &v.ownedWG
	}
	wg.Go(fn)
}

func (v *View) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if v.deps.Host != nil {
		v.deps.Host.RunOnUI(fn)
		return
	}
	fn()
}

func (v *View) notifyDirty() {
	if v.deps.OnDirty != nil {
		v.deps.OnDirty()
	}
	if v.deps.Host != nil {
		v.deps.Host.Invalidate()
	}
}

func (v *View) showErrorToast(title func() string, err error) {
	if err == nil || v.deps.Host == nil {
		return
	}
	v.deps.Host.ShowToast(host.Toast{
		ID:         "database-write-error",
		Tone:       uikit.ToneDanger,
		TitleText:  locales.Deferred(title),
		DetailText: locales.ErrorText(err),
	})
	v.deps.Host.Invalidate()
}

func (v *View) copyText(text string) {
	if v.deps.CopyText != nil {
		v.deps.CopyText(text)
		return
	}
	host.WriteClipboardText(text)
}

func (v *View) formatLocale() string {
	if v.deps.FormatLocale != nil {
		if loc := v.deps.FormatLocale(); loc != "" {
			return loc
		}
	}
	return host.FormatLocale()
}

func (v *View) listenAddress() string {
	return net.JoinHostPort(v.state.host, v.state.port)
}

func (v *View) clientConfigJSON() string {
	return desktopmcp.ClientConfigJSON(v.listenAddress())
}
