// Package mcpview implements Burrow's standalone desktop view for MCP service
// management (access keys, interception policies, audit log + detail drawer,
// command approval dialog, and 4-layer virtualized live AI sessions).
package mcpview

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
)

// Tab identifies one of the top-level tabs on the MCP page.
type Tab int

const (
	TabKeys      Tab = 0
	TabPolicies  Tab = 1
	TabAudit     Tab = 2
	TabSessions  Tab = 3
	TabApprovals Tab = 4
)

// AllSessionsID selects the merged live activity stream across all AI sessions.
const AllSessionsID = "__all__"

// Deps holds injected dependencies for an isolated MCP desktop view.
// All function fields are optional and fall back to safe defaults when nil.
type Deps struct {
	App            *app.App
	MCP            *mcpctrl.Controller
	Host           host.ShellActions
	Dialogs        host.Dialogs
	Theme          func() *theme.Theme
	ThemeEnv       func() host.ThemeEnv
	Surfaces       *vt.SurfaceCache
	TermScheme     func(dark bool) *termtheme.Scheme
	TermPrefs      func() termtheme.Prefs
	CopyText       func(string)
	OpenInFolder   func(string)
	ShowMainWindow func()
	FormatLocale   func() string
	OnDirty        func()
	Workers        *sync.WaitGroup
}

// AgentSessionSummary is a lightweight immutable summary of one live AI session
// for tray flyouts and external navigation chrome.
type AgentSessionSummary struct {
	ID           string
	Name         string
	Protocol     string
	KeyName      string
	EndpointHost string
	RunningCount int
	Unread       bool
	OpCount      int
	LastAt       time.Time
}

type mcpKeyGrant struct {
	EndpointDigest, ConnectionID, Name, Protocol, Endpoint string
	Warning                                                locales.Text
	SupportsFiles, SupportsSSH                             bool
	AllowRead, AllowWrite, AllowExec                       bool
	Sources                                                []store.MCPGrant
}

type mcpSecretKey struct {
	ID, Name, Prefix, State, GrantsSummary, PolicyHint string
	UploadDirs, DownloadDirs                           []string
	LastUsed, CreatedAt                                string
	Grants                                             []mcpKeyGrant
}

type mcpFileRule struct {
	Side, Kind, Path string
	IncludeSubdir    bool
	DeniedActions    map[string]bool
}

type mcpCommandRule struct {
	Mode, Pattern string
	IgnoreCase    bool
}

type mcpPolicy struct {
	Effect                                                string
	KeyIDs, Connections, KeyNames                         []string
	ID, Name, Description, Category, ConnSummary, ConnSub string
	RulePrimary, RuleSub, HitsSummary                     string
	Version                                               int
	Enabled, AllConnections, AllKeys                      bool
	FileRules                                             []mcpFileRule
	CmdRules                                              []mcpCommandRule
}

type mcpAuditFileItem struct {
	Path, PolicyTag, Size, State string
}

type mcpAuditTask struct {
	ID, Title, Subtitle, Transferred, Total, Speed, WaitingPrompt string
	Fraction                                                      float32
	Paused, CancelRequest, CleanupOnly                            bool
}

type mcpPolicyHitSnapshot struct {
	PolicyID, PolicyName, Category, RuleSummary, Action, Effect, HitCountText string
	Version                                                                   int
	MatchSaved                                                                bool
	MatchText, MatchContext, MatchVia, MatchFallback                          string
}

type mcpAuditItem struct {
	Approval, ApprovalTime, ProcessingTime                       string
	Waiting                                                      bool
	Action, ConnectionID, ID, Time, Day, KeyID, KeyName          string
	ConnName, ConnProtocol, ConnHost, ConnPort, ConnUser         string
	ActionType, Summary, Duration, StartTime, EndTime            string
	CommandText, ExitCodeText, OutputStatus                      string
	RequestJSON, ResponseJSON, Stdout, Stderr                    string
	LocalPath, RemotePath, TransferStat                          string
	FileTotal                                                    int
	FileCounts                                                   map[string]int
	Status                                                       uikit.Status
	IsCommand, ResponseSaved, ResponseTruncated, FileBodyOmitted bool
	PayloadSaved, DetailLoaded                                   bool
	PolicyHits                                                   []mcpPolicyHitSnapshot
	Task                                                         *mcpAuditTask
	Timeline                                                     []uikit.TimelineItem
	Files                                                        []mcpAuditFileItem
}

type mcpKeyModalDraft struct {
	modal                                          uikit.ModalController
	draftID                                        uint64
	Open, OneTimeView, SavedConfirmed, OnlyGranted bool
	EditingID, GeneratedKey, Name, Query           string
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
}

type mcpPolicyDeleteDialog struct {
	modal          uikit.ModalController
	Open           bool
	PolicyID, Name string
}

type mcpPolicyDraft struct {
	Effect                       string
	modal                        uikit.ModalController
	EditingID, Name, Description string
	Version, CategorySeg         int
	Enabled                      bool
	NameError, SaveError         locales.Text
	Connections, SelectedKeys    []string
	FileRules                    []mcpFileRule
	CmdRules                     []mcpCommandRule
	Scroll                       ui.ScrollState
}

type mcpUIState struct {
	approvalQueue                                                                        bool
	queueScroll                                                                          ui.ScrollState
	comparison                                                                           *fileComparison
	probe                                                                                *policyProbeForm
	auditApprovalFilter                                                                  string
	auditResponseTab, keyPage, auditTotal, auditFiltered, todayCalls, todayIntercepts    int
	activeTab, policyCategorySeg, auditFileFilter, auditPage, policyPage                 int
	loadedDataRev                                                                        uint64
	detail                                                                               *mcpAuditItem
	refreshed, started                                                                   time.Time
	running, busy, refreshing, refreshDue, refreshFailed, autoPrune                      bool
	policyModalOpen, auditDrawerOpen, auditFilesOpen                                     bool
	listenModalOpen, retentionOpen, configModalOpen                                      bool
	auditPolicyID, query, host, port, retentionDays, hostDraft, portDraft                string
	selectedKeyID, selectedPolicyID, selectedAuditID, selectedAgentID                    string
	policyConnFilter, policyKeyFilter, policyStateFilter                                 string
	auditKeyFilter, auditConnFilter, auditTypeFilter, auditTimeFilter, auditResultFilter string
	auditDrawerWidth, agentAllWidth                                                      float32
	keysScroll, policiesScroll, auditScroll, drawerScroll, agentListScroll               ui.ScrollState
	agentListBar                                                                         uikit.ScrollbarState
	agentAllScroll                                                                       vt.ScrollState
	agentAllVirtual                                                                      agentVirtualState
	rawKeys                                                                              []store.MCPKey
	rawPolicies                                                                          []store.MCPPolicy
	keys                                                                                 []mcpSecretKey
	policies                                                                             []mcpPolicy
	audits                                                                               []mcpAuditItem
	pendingApprovals                                                                     []mcpctrl.PendingApproval
	approvalScroll                                                                       ui.ScrollState
	approvalID                                                                           string
	keyModal                                                                             mcpKeyModalDraft
	keyConfirm                                                                           mcpKeyConfirmDialog
	policyDelete                                                                         mcpPolicyDeleteDialog
	policyDraft                                                                          mcpPolicyDraft
}

// View owns all UI state, caches, modals, and live AI session virtualization
// for Burrow's MCP section. All View methods are UI-thread owned except where
// noted (Wait/Close).
type View struct {
	deps  Deps
	state mcpUIState

	agents           map[string]*agentView
	agentRev         uint64
	activityRev      uint64
	approvalRev      uint64
	agentCache       agentFeedCache
	nextAgentSeq     int
	agentPopoverOpen bool

	termPrefsRev    uint64
	termPrefsCached termtheme.Prefs
	termPrefsValid  bool

	ownedWG sync.WaitGroup
}

var _ host.ModalSource = (*View)(nil)

// New constructs a standalone MCP View configured with deps.
func New(deps Deps) *View {
	if deps.Surfaces == nil {
		deps.Surfaces = &vt.SurfaceCache{}
	}
	v := &View{
		deps: deps,
	}
	v.initState()
	return v
}

func (v *View) initState() {
	v.state = mcpUIState{
		host:                "127.0.0.1",
		port:                "7801",
		activeTab:           int(TabAudit),
		auditDrawerWidth:    v.theme().Size.McpDrawerWidth,
		agentAllScroll:      vt.NewBottomScrollState(),
		policyConnFilter:    "all",
		policyKeyFilter:     "all",
		policyStateFilter:   "all",
		auditKeyFilter:      "all",
		auditConnFilter:     "all",
		auditTypeFilter:     "all",
		auditTimeFilter:     "today",
		auditResultFilter:   "all",
		auditApprovalFilter: "all",
		auditFilesOpen:      true,
		auditPage:           1,
		policyPage:          1,
		keyPage:             1,
		retentionDays:       "30",
	}
}

// SetController attaches or replaces the headless MCP controller.
func (v *View) SetController(ctrl *mcpctrl.Controller) {
	v.clearComparison()
	v.state.probe = nil
	v.state.pendingApprovals = nil
	v.state.approvalID = ""
	v.deps.MCP = ctrl
	v.activityRev = 0
	v.approvalRev = 0
	v.state.approvalQueue = false
	v.state.loadedDataRev = 0
	v.state.refreshDue = true
	v.SyncFromController()
}

// Wait blocks until all async background workers owned internally by View finish.
// When Deps.Workers was supplied, callers join that WaitGroup directly.
func (v *View) Wait() {
	v.ownedWG.Wait()
}

// ActiveModal implements host.ModalSource, reporting the identifier of any
// currently open MCP modal dialog or "" when none is open.
func (v *View) ActiveModal() string {
	switch {
	case v.HasPendingApproval():
		if v.queueVisible() {
			return ""
		}
		return "mcp-approval"
	case v.state.policyModalOpen:
		return "mcp-policy"
	case v.state.policyDelete.Open:
		return "mcp-policy-delete"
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
	case v.state.probe != nil:
		return "mcp-policy-probe"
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
	if tab < TabKeys || tab > TabApprovals {
		return
	}
	v.state.activeTab = int(tab)
	v.notifyDirty()
}

// Busy reports whether an asynchronous MCP management operation is in flight.
func (v *View) Busy() bool {
	return v.state.busy
}

// HasPendingApproval reports whether at least one interactive approval
// request is awaiting user decision.
func (v *View) HasPendingApproval() bool {
	if v.deps.MCP != nil {
		return v.deps.MCP.Approvals().Len() > 0
	}
	return len(v.state.pendingApprovals) > 0
}

// ClearTransientState dismisses transient overlay state such as the AI activity
// popover when switching away from a section.
func (v *View) ClearTransientState() {
	v.agentPopoverOpen = false
}

// HandleShortcut executes an MCP section keyboard shortcut identified by its
// shortcut action ID ("session.new", "tab.select.1".."tab.select.4").
func (v *View) HandleShortcut(actionID string) bool {
	switch actionID {
	case "session.new":
		if Tab(v.state.activeTab) == TabPolicies {
			v.OpenNewPolicyModal()
		} else {
			v.OpenNewKeyModal()
		}
		v.notifyDirty()
		return true
	case "tab.select.1":
		v.SetTab(TabKeys)
		return true
	case "tab.select.2":
		v.SetTab(TabPolicies)
		return true
	case "tab.select.3":
		v.SetTab(TabAudit)
		return true
	case "tab.select.4":
		v.SetTab(TabSessions)
		return true
	case "tab.select.5":
		v.SetTab(TabApprovals)
		return true
	default:
		return false
	}
}

// ActiveAgentCounts syncs live AI activity from the controller and returns the
// total session count, active running operation count, and unread session count.
func (v *View) ActiveAgentCounts() (sessions, running, unread int) {
	v.syncActivity()
	sessions = len(v.agents)
	for _, view := range v.agents {
		running += len(view.running)
		if view.unread {
			unread++
		}
	}
	return sessions, running, unread
}

// AgentSessions returns live AI session summaries sorted latest-active first.
func (v *View) AgentSessions() []AgentSessionSummary {
	views := v.sortedAgentViews()
	if len(views) == 0 {
		return nil
	}
	out := make([]AgentSessionSummary, 0, len(views))
	for _, item := range views {
		out = append(out, AgentSessionSummary{
			ID:           item.id,
			Name:         item.endpoint.name,
			Protocol:     item.endpoint.protocol,
			KeyName:      item.keyName,
			EndpointHost: agentEndpointHost(item.endpoint),
			RunningCount: len(item.running),
			Unread:       item.unread,
			OpCount:      len(item.blocks),
			LastAt:       item.last,
		})
	}
	return out
}

// RevealSession switches to the MCP AI Sessions tab, closes the activity
// popover, selects sessionID (or keeps/selects the latest session when empty),
// and marks the revealed session read.
func (v *View) RevealSession(sessionID string) {
	v.syncActivity()
	v.agentPopoverOpen = false
	if v.deps.Host != nil {
		v.deps.Host.SwitchSection(host.SectionMCP)
	}
	v.state.activeTab = int(TabSessions)
	if sessionID != "" {
		if sessionID == AllSessionsID {
			v.state.selectedAgentID = AllSessionsID
			for _, item := range v.agents {
				item.unread = false
			}
			if v.deps.MCP != nil {
				v.deps.MCP.Activity().MarkAllRead()
			}
			v.notifyDirty()
			return
		}
		if target := v.agents[sessionID]; target != nil {
			v.state.selectedAgentID = target.id
			target.unread = false
			if v.deps.MCP != nil {
				v.deps.MCP.Activity().MarkRead(target.id)
			}
			v.notifyDirty()
			return
		}
	}
	if v.state.selectedAgentID == AllSessionsID {
		for _, item := range v.agents {
			item.unread = false
		}
		if v.deps.MCP != nil {
			v.deps.MCP.Activity().MarkAllRead()
		}
		v.notifyDirty()
		return
	}
	if selected := v.agents[v.state.selectedAgentID]; selected != nil {
		selected.unread = false
		if v.deps.MCP != nil {
			v.deps.MCP.Activity().MarkRead(selected.id)
		}
		v.notifyDirty()
		return
	}
	if views := v.sortedAgentViews(); len(views) > 0 {
		v.state.selectedAgentID = views[0].id
		views[0].unread = false
		if v.deps.MCP != nil {
			v.deps.MCP.Activity().MarkRead(views[0].id)
		}
	}
	v.notifyDirty()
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

// SyncFromController reconciles live activity, pending approvals, and listener
// status after an app.TopicMCP notification, including while the page is hidden.
func (v *View) SyncFromController() {
	if v.deps.MCP == nil {
		return
	}
	v.syncActivity()
	v.syncPendingApprovals()
	cfg, running, started, _ := v.deps.MCP.Service().Status()
	v.state.running, v.state.started = running, started
	v.state.host, v.state.port = cfg.Host, strconv.Itoa(cfg.Port)
	if !v.state.retentionOpen {
		v.state.retentionDays = strconv.Itoa(cfg.RetentionDays)
		v.state.autoPrune = cfg.AutoPrune
	}
}

// Tick loads persisted MCP data only while the main window shows the MCP page.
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
		c.After(time.Second)
	}
	if v.state.refreshing {
		return
	}
	recent := time.Since(v.state.refreshed) < time.Second
	if v.state.refreshFailed && recent && !v.state.refreshDue {
		return
	}
	filter := v.auditFilter()
	var detailID string
	if v.state.auditDrawerOpen {
		detailID = v.state.selectedAuditID
	}
	query := v.auditQuerySignature(filter, detailID)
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
			data    mcpData
			dataErr error
		)
		if connErr == nil {
			data, dataErr = readData(ctx, ctrl, filter, detailID, locale)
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
			} else if err := v.applyData(data, locale); err != nil {
				v.showErrorToast(locales.Fn("messageUnableToParseMcpAuditData"), err)
			} else {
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

func (v *View) surfaceTranslucent(c *ui.Context) bool {
	return v.themeEnv().SurfaceTranslucent(c)
}

func (v *View) cardProps(c *ui.Context, variant uikit.CardVariant) uikit.CardProps {
	return v.themeEnv().CardProps(c, variant)
}

func (v *View) termPrefs() termtheme.Prefs {
	if v.deps.TermPrefs != nil {
		return v.deps.TermPrefs()
	}
	if v.deps.App != nil {
		if cat := v.deps.App.Catalog(); cat != nil {
			rev := cat.Rev()
			if !v.termPrefsValid || v.termPrefsRev != rev {
				v.termPrefsCached = cat.Snapshot().TerminalConfig.Prefs
				v.termPrefsRev = rev
				v.termPrefsValid = true
			}
			return v.termPrefsCached
		}
	}
	if !v.termPrefsValid {
		v.termPrefsCached = termtheme.DefaultPrefs()
		v.termPrefsValid = true
	}
	return v.termPrefsCached
}

func (v *View) feedScheme(t *theme.Theme, session *agentView) *termtheme.Scheme {
	if session != nil && v.deps.App != nil {
		if cat := v.deps.App.Catalog(); cat != nil {
			if host, ok := cat.HostByID(session.connectionID); ok && host.Endpoint.SSH != nil && host.Endpoint.SSH.TermScheme != "" {
				return termtheme.Resolve(termtheme.ParseMode(host.Endpoint.SSH.TermScheme), t.IsDark)
			}
		}
	}
	if v.deps.TermScheme != nil {
		if scheme := v.deps.TermScheme(t.IsDark); scheme != nil {
			return scheme
		}
	}
	return termtheme.Current()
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

func (v *View) inSettingsSection() bool {
	return v.deps.Host != nil && v.deps.Host.CurrentSection() == host.SectionSettings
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
	return fmt.Sprintf("{\n  \"mcpServers\": {\n    \"burrow\": {\n      \"url\": %q,\n      \"headers\": {\n        \"Authorization\": \"Bearer <YOUR_SECRET_KEY>\"\n      }\n    }\n  }\n}", "http://"+v.listenAddress()+"/mcp")
}

func (v *View) openAuditForAgent(view *agentView) {
	if view == nil {
		return
	}
	v.state.activeTab = int(TabAudit)
	v.state.auditPolicyID, v.state.auditPage = "", 1
	v.state.auditKeyFilter, v.state.auditConnFilter = view.keyID, view.connectionID
	v.state.auditApprovalFilter = "all"
	v.state.auditTypeFilter, v.state.auditResultFilter = "all", "all"
}

func (v *View) syncPendingApprovals() {
	if v.deps.MCP == nil {
		return
	}
	queue := v.deps.MCP.Approvals()
	revision := queue.Rev()
	if v.approvalRev == revision {
		return
	}
	v.approvalRev = revision
	pending := queue.PendingApprovals()
	previous := v.state.pendingApprovals
	v.state.pendingApprovals = pending
	for _, old := range previous {
		if !slices.ContainsFunc(pending, func(p mcpctrl.PendingApproval) bool { return p.ID == old.ID }) {
			if old.ID == v.state.approvalID {
				v.state.approvalQueue = v.ActiveTab() == TabApprovals
				v.clearComparison()
				v.state.approvalID = ""
			}
			if v.deps.Host != nil {
				title := locales.Key("mcpReviewGone")
				if !old.ExpiresAt.IsZero() && !time.Now().Before(old.ExpiresAt) {
					title = locales.Key("mcpReviewTimeout")
				}
				v.deps.Host.ShowToast(host.Toast{ID: old.ID, TitleText: title, Detail: old.KeyName + " · " + old.Connection.Name, Tone: uikit.ToneWarning})
			}
		}
	}
	if len(pending) > 0 && len(previous) == 0 {
		v.state.approvalQueue = false
		if v.deps.ShowMainWindow != nil {
			v.deps.ShowMainWindow()
		}
	}
}

func (v *View) decideApproval(id string, allow bool) {
	if v.deps.MCP != nil {
		queue := v.deps.MCP.Approvals()
		if allow {
			if !queue.Approve(id) {
				return
			}
		} else if !queue.Deny(id, "") {
			return
		}
	}
	v.clearComparison()
	v.state.approvalID = ""
	v.state.pendingApprovals = slices.DeleteFunc(v.state.pendingApprovals, func(p mcpctrl.PendingApproval) bool { return p.ID == id })
	v.state.approvalQueue = v.ActiveTab() == TabApprovals
	v.notifyDirty()
}
