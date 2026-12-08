package desktop

import (
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/infra/shellcmd"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
)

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
	PolicyID, PolicyName, Category, RuleSummary, Action, ForbiddenText, HitCountText string
	Version                                                                          int
	MatchSaved                                                                       bool
	MatchText, MatchContext, MatchVia, MatchFallback                                 string
}

type mcpAuditItem struct {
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

const (
	mcpTabKeys     = 0
	mcpTabPolicies = 1
	mcpTabAudit    = 2
	mcpTabSessions = 3
)

type mcpUIState struct {
	auditResponseTab, keyPage, auditTotal, auditFiltered, todayCalls, todayIntercepts    int
	activeTab, policyCategorySeg, auditFileFilter, auditPage, policyPage                 int
	lastStatusRev                                                                        uint64
	detail                                                                               *mcpAuditItem
	refreshed                                                                            time.Time
	running, busy, refreshing, refreshDue                                                bool
	policyModalOpen, auditDrawerOpen, auditFilesOpen                                     bool
	listenModalOpen, retentionOpen, configModalOpen                                      bool
	auditPolicyID, query, host, port, uptime, retentionDays, hostDraft, portDraft        string
	selectedKeyID, selectedPolicyID, selectedAuditID, selectedAgentID                    string
	policyConnFilter, policyKeyFilter, policyStateFilter                                 string
	auditKeyFilter, auditConnFilter, auditTypeFilter, auditTimeFilter, auditResultFilter string
	auditDrawerWidth, agentAllWidth                                                      float32
	keysScroll, policiesScroll, auditScroll, drawerScroll, agentListScroll               ui.ScrollState
	agentListBar                                                                         scrollbarState
	agentAllScroll                                                                       terminalScrollState
	agentAllVirtual                                                                      agentVirtualState
	rawKeys                                                                              []store.MCPKey
	rawPolicies                                                                          []store.MCPPolicy
	keys                                                                                 []mcpSecretKey
	policies                                                                             []mcpPolicy
	audits                                                                               []mcpAuditItem
	pendingApprovals                                                                     []mcpctrl.PendingApproval
	approvalModal                                                                        uikit.ModalController
	keyModal                                                                             mcpKeyModalDraft
	keyConfirm                                                                           mcpKeyConfirmDialog
	policyDelete                                                                         mcpPolicyDeleteDialog
	policyDraft                                                                          mcpPolicyDraft
}

func (a *app) initMCPUI() {
	a.mcp = mcpUIState{
		host: "127.0.0.1", port: "7801", activeTab: mcpTabAudit, auditDrawerWidth: theme.Current().Size.McpDrawerWidth,
		agentAllScroll:   vt.NewBottomScrollState(),
		policyConnFilter: "all", policyKeyFilter: "all", policyStateFilter: "all",
		auditKeyFilter: "all", auditConnFilter: "all", auditTypeFilter: "all", auditTimeFilter: "today", auditResultFilter: "all",
		auditFilesOpen: true, auditPage: 1, policyPage: 1, keyPage: 1, retentionDays: "30",
	}
}

func (a *app) openMCPAuditForAgent(view *agentView) {
	if view == nil {
		return
	}
	a.mcp.activeTab = mcpTabAudit
	a.mcp.auditPolicyID, a.mcp.auditPage = "", 1
	a.mcp.auditKeyFilter, a.mcp.auditConnFilter = view.keyID, view.connectionID
	a.mcp.auditTypeFilter, a.mcp.auditResultFilter = "all", "all"
}

func (a *app) mcpListenAddress() string { return net.JoinHostPort(a.mcp.host, a.mcp.port) }

func (a *app) mcpClientConfigJSON() string {
	return fmt.Sprintf("{\n  \"mcpServers\": {\n    \"burrow\": {\n      \"url\": %q,\n      \"headers\": {\n        \"Authorization\": \"Bearer <YOUR_SECRET_KEY>\"\n      }\n    }\n  }\n}", "http://"+a.mcpListenAddress()+"/mcp")
}

func mcpPageSlice[T any](items []T, page *int, size int) []T {
	n := len(items)
	*page = min(max(*page, 1), max(1, (n+size-1)/size))
	off := (*page - 1) * size
	return items[min(off, n):min(off+size, n)]
}

func (a *app) mcpPage(c *ui.Context) {
	t := theme.Current()
	ui.Column(c).Key("mcp-page").Fill().Gap(8).Children(func() {
		uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("mcp-header-card").FillWidth().Shrink(0).Children(func() {
			a.mcpServiceBarRow(c)
			a.mcpTabBarRow(c)
		})
		if !a.mcp.running {
			res := uikit.Banner(c, locales.Named("mcpStoppedTransferNotice", "count", a.mcpPausedTasks()), uikit.BannerProps{
				Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconInfo), Actions: []string{locales.T("messageViewRelatedTasks")},
			})
			if res.ActionIndex == 0 {
				a.mcp.activeTab = mcpTabAudit
				if opID := a.mcpFirstPausedOperationID(); opID != "" {
					a.mcp.selectedAuditID, a.mcp.auditDrawerOpen = opID, true
				}
			}
		}
		if a.mcp.activeTab == mcpTabSessions {
			a.mcpAgentSessionsTab(c)
			return
		}
		workspace := ui.Row(c).Key("mcp-workspace").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch)
		target := float32(0)
		if a.mcp.activeTab == mcpTabAudit && a.mcp.auditDrawerOpen {
			target = 1
		}
		initialized := ui.Local(workspace, "audit-drawer-initialized", func() bool { return false })
		if !*initialized {
			workspace.Jump("audit-drawer-open", 0)
			*initialized = true
		}
		shown := workspace.AnimateTo("audit-drawer-open", target, a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}))
		if a.reduceMotion(c) {
			shown = workspace.Jump("audit-drawer-open", target)
		}
		workspace.Children(func() {
			uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("mcp-main-card").Grow(1).MinWidth(0).FillHeight().Children(func() {
				switch a.mcp.activeTab {
				case mcpTabKeys:
					a.mcpKeysTab(c)
				case mcpTabPolicies:
					a.mcpPoliciesTab(c)
				default:
					a.mcpAuditTab(c)
				}
			})
			if target != 0 || shown > 0 {
				windowWidth, _ := c.Size()
				minWidth := t.Size.McpDrawerMinWidth
				maxWidth := max(minWidth, windowWidth-t.Size.Rail-24-t.Size.McpMainMinWidth)
				a.mcp.auditDrawerWidth = min(max(a.mcp.auditDrawerWidth, minWidth), maxWidth)
				if target == 1 && workspace.Settled("audit-drawer-open") {
					divider := uikit.DrawerDivider(c, "mcp-audit-resize", locales.T("messageResizeAuditDetails"), a.mcp.auditDrawerWidth)
					if uikit.ResizeGutter(c, divider, &a.mcp.auditDrawerWidth, minWidth, maxWidth, true) {
						c.Invalidate()
					}
				}
				ui.Box(c).Key("mcp-audit-drawer-viewport").Width(a.mcp.auditDrawerWidth * shown).
					MarginStart(8 * shown).Shrink(0).FillHeight().Clip().Children(func() {
					if target == 1 {
						transition := ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{}}
						uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("mcp-audit-drawer").Width(a.mcp.auditDrawerWidth).Shrink(0).FillHeight().
							Transition(transition).Children(func() { a.mcpAuditDrawer(c) })
					}
				})
			}
		})
	})
}

func (a *app) mcpServiceBarRow(c *ui.Context) {
	t := theme.Current()
	ui.Row(c).Key("mcp-service-bar").FillWidth().Shrink(0).Padding(10, 16).
		BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).
		AlignItems(ui.Center).Gap(14).Children(func() {
		if uikit.Switch(c, &a.mcp.running, uikit.ToggleProps{Label: locales.T("messageEnableMcpService"), Motion: a.motion(c)}).Changed() {
			a.configureMCPBackend()
		}
		uikit.Text(c, locales.T("messageMcpService"), uikit.TextProps{Style: uikit.TextBodyStrong})
		statusText, statusTone := locales.T("messageRunning"), uikit.ToneSuccess
		if !a.mcp.running {
			statusText, statusTone = locales.T("messageOff"), uikit.ToneNeutral
		}
		uikit.Badge(c, statusText, uikit.BadgeProps{Tone: statusTone, Dot: true, Size: uikit.SizeMd})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			uikit.Text(c, locales.T("messageListeningAddress"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
			addr := a.mcpListenAddress()
			if uikit.CopyField(c, addr, uikit.CopyFieldProps{Key: "mcp-listen-addr", Label: locales.T("messageCopyListeningAddress")}).Copied {
				mygo.Clipboard.WriteText("http://" + addr + "/mcp")
			}
		})
		activeKeys, enabledPolicies := a.mcp.enabledCounts()
		statPair := func(label, val string, warn bool) {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, label, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
				tone := uikit.ToneNeutral
				if warn {
					tone = uikit.ToneWarning
				}
				uikit.Text(c, val, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: tone}).FontFeatures("tnum")
			})
		}
		statPair(locales.T("messageUptime"), a.mcp.uptime, false)
		statPair(locales.T("messageEnableKey"), strconv.Itoa(activeKeys), false)
		statPair(locales.T("messageEnablePolicy"), strconv.Itoa(enabledPolicies), false)
		statPair(locales.T("messageCallsToday"), strconv.Itoa(a.mcp.todayCalls), false)
		statPair(locales.T("messageBlockedToday"), strconv.Itoa(a.mcp.todayIntercepts), a.mcp.todayIntercepts > 0)
		ui.Spacer(c)
		ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
			if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{Key: "mcp-copy-config", Label: locales.T("messageCopyClientConfiguration")}).Clicked() {
				mygo.Clipboard.WriteText(a.mcpClientConfigJSON())
				a.mcp.configModalOpen = true
			}
			if uikit.IconButton(c, uikit.IconEdit, uikit.IconButtonProps{Key: "mcp-edit-listen", Label: locales.T("messageEditListenerConfiguration")}).Clicked() {
				a.mcp.hostDraft, a.mcp.portDraft, a.mcp.listenModalOpen = a.mcp.host, a.mcp.port, true
			}
		})
	})
}

func (m *mcpUIState) enabledCounts() (activeKeys, enabledPolicies int) {
	for _, k := range m.keys {
		if k.State == "active" {
			activeKeys++
		}
	}
	for _, p := range m.policies {
		if p.Enabled {
			enabledPolicies++
		}
	}
	return activeKeys, enabledPolicies
}

func (a *app) mcpTabBarRow(c *ui.Context) {
	auditCount, agentCount := a.mcp.auditTotal, len(a.agents)
	activeKeys, enabledPolicies := a.mcp.enabledCounts()
	ui.Row(c).Key("mcp-tab-bar").FillWidth().Shrink(0).Padding(8, 14).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
		uikit.Segmented(c, &a.mcp.activeTab, []uikit.SegItem{
			{Label: locales.T("messageAccessKeys"), Icon: uikit.IconKey, Count: &activeKeys},
			{Label: locales.T("messageInterceptionPolicies"), Icon: uikit.IconShield, Count: &enabledPolicies},
			{Label: locales.T("messageAuditLog"), Icon: uikit.IconDocument, Count: &auditCount},
			{Label: locales.T("trayAgentSessions"), Icon: uikit.IconBot, Count: &agentCount},
		}, uikit.SegmentedProps{Motion: a.motion(c), Label: locales.T("messageMcpTabs"), CountMax: 99})
		ui.Spacer(c)
		switch a.mcp.activeTab {
		case mcpTabKeys:
			if uikit.Button(c, locales.T("messageNewKey"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Icon: uikit.IconPlus}).Clicked() {
				a.openNewMCPKeyModal()
			}
		case mcpTabPolicies:
			if uikit.Button(c, locales.T("messageNewPolicy"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Icon: uikit.IconPlus}).Clicked() {
				a.openNewMCPPolicyModal()
			}
		case mcpTabAudit:
			if uikit.Button(c, locales.Named("mcpRetentionAction", "days", a.mcp.retentionDays), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Clicked() {
				a.mcp.retentionOpen = true
			}
			if uikit.IconButton(c, uikit.IconRefresh, uikit.IconButtonProps{Key: "audit-refresh", Label: locales.T("messageRefreshAuditLog"), Size: uikit.SizeSm}).Clicked() {
				a.refreshMCPBackend()
			}
		case mcpTabSessions:
			if a.agentIdleCount() > 0 && uikit.Button(c, locales.T("agentSessionsClearIdle"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Icon: uikit.IconTrash}).Clicked() {
				a.clearIdleAgentSessions()
			}
		}
	})
}

func mcpKeyColumns(t *theme.Theme) []uikit.Column {
	return []uikit.Column{
		{ID: "name", Title: locales.T("messageKeyNameId"), Width: t.Size.McpNameColumn},
		{ID: "state", Title: locales.T("messageStatus"), Width: t.Size.McpBadgeColumn},
		{ID: "grants", Title: locales.T("messageConnectionGrants")},
		{ID: "dirs", Title: locales.T("messageDirectoryGrants"), Width: t.Size.McpNameColumn},
		{ID: "used", Title: locales.T("messageLastUsedCreated"), Width: t.Size.McpTimeColumn},
	}
}

func mcpPolicyColumns(t *theme.Theme) []uikit.Column {
	return []uikit.Column{
		{ID: "name", Title: locales.T("messagePolicyNameDescription"), Width: t.Size.McpNameColumn},
		{ID: "category", Title: locales.T("messageCategory"), Width: t.Size.McpBadgeColumn},
		{ID: "connections", Title: locales.T("messageApplicableConnections"), Width: t.Size.McpScopeColumn},
		{ID: "keys", Title: locales.T("messageApplicableKeys"), Width: t.Size.McpKeysColumn},
		{ID: "rules", Title: locales.T("messageRuleSummary")},
		{ID: "state", Title: locales.T("messageStatusMatches"), Width: t.Size.McpScopeColumn},
	}
}

func mcpAuditColumns(t *theme.Theme) []uikit.Column {
	return []uikit.Column{
		{ID: "time", Title: locales.T("messageTime"), Width: t.Size.McpAuditTimeColumn},
		{ID: "key", Title: locales.T("messageKeyName"), Width: t.Size.McpAuditKeyColumn},
		{ID: "connection", Title: locales.T("messageTargetConnection"), Width: t.Size.McpAuditConnectionColumn},
		{ID: "action", Title: locales.T("messageActionType"), Width: t.Size.McpAuditActionColumn},
		{ID: "summary", Title: locales.T("messageCommandOrPathSummary")},
		{ID: "status", Title: locales.T("messageStatus"), Width: t.Size.McpAuditStatusColumn},
		{ID: "duration", Title: locales.T("messageDuration"), Width: t.Size.McpAuditDurationColumn, Align: uikit.AlignEnd},
	}
}

func (a *app) mcpKeysTab(c *ui.Context) {
	t := theme.Current()
	ordered := slices.Clone(a.mcp.keys)
	slices.SortStableFunc(ordered, func(l, r mcpSecretKey) int {
		if (l.State == "revoked") != (r.State == "revoked") {
			if l.State == "revoked" {
				return 1
			}
			return -1
		}
		return 0
	})
	pageItems := mcpPageSlice(ordered, &a.mcp.keyPage, 20)
	columns := mcpKeyColumns(t)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		props := uikit.TableViewportProps{
			Label: locales.T("messageAccessKeyList"), MinWidth: t.Size.McpTableMinWidth, PaddingY: 8,
			Header: func() { uikit.TableHeaderRow(c, columns) },
		}
		if len(ordered) == 0 {
			props.Empty = func() {
				uikit.EmptyState(c, uikit.EmptyProps{
					IconName: uikit.IconKey, Title: locales.T("messageNoAccessKeysYet"),
					Detail: locales.T("messageCreateAKeyAndGrantConnectionAccessSoAnMcpClientCanUse"), Action: locales.T("messageNewKey"),
				}).Action.OnClick(a.openNewMCPKeyModal)
			}
		}
		uikit.TableViewport(c, &a.mcp.keysScroll, props, func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for _, keyItem := range pageItems {
					revoked := keyItem.State == "revoked"
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: keyItem.ID, Label: keyItem.Name, Table: true, PaddingY: 10,
						Selected: a.mcp.selectedKeyID == keyItem.ID, Focused: true,
					})
					row.OnClick(func() { a.mcp.selectedKeyID = keyItem.ID })
					var menuEntries []uikit.MenuEntry
					if !revoked {
						toggleLabel := locales.T("messageDisableKey2")
						if keyItem.State == "disabled" {
							toggleLabel = locales.T("messageEnableKey")
						}
						menuEntries = []uikit.MenuEntry{
							{ID: "edit", Label: locales.T("messageEditKey"), Icon: uikit.IconEdit, OnChoose: func() { a.openEditMCPKeyModal(keyItem.ID) }},
							{ID: "toggle", Label: toggleLabel, Icon: uikit.IconPause, OnChoose: func() {
								if keyItem.State == "disabled" {
									a.setMCPBackendKeyState(keyItem.ID, "active", nil)
								} else {
									a.mcp.keyConfirm = mcpKeyConfirmDialog{Open: true, KeyID: keyItem.ID, Name: keyItem.Name, Action: "disable"}
								}
							}},
							{ID: "sep", Separator: true},
							{ID: "revoke", Label: locales.T("messageRevokeKey2"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() {
								a.mcp.keyConfirm = mcpKeyConfirmDialog{Open: true, KeyID: keyItem.ID, Name: keyItem.Name, Action: "revoke"}
							}},
						}
					}
					row.Children(func() {
						uikit.TableCell(c, columns[0]).Children(func() {
							uikit.Text(c, keyItem.Name, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
							rowText(c, keyItem.ID+" · "+keyItem.Prefix, uikit.TextProps{Style: uikit.TextMono, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[1]).AlignItems(ui.Start).Children(func() {
							st := uikit.StatusEnabled
							if keyItem.State == "disabled" {
								st = uikit.StatusDisabled
							} else if revoked {
								st = uikit.StatusRevoked
							}
							uikit.StatusPill(c, st)
						})
						uikit.TableCell(c, columns[2]).Children(func() {
							uikit.Text(c, keyItem.GrantsSummary, uikit.TextProps{Style: uikit.TextSmall}).SingleLine().Ellipsis("…")
							rowText(c, keyItem.PolicyHint, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[3]).Children(func() {
							upText, downText := locales.T("messageUploadNotAuthorized"), locales.T("messageDownloadNotAuthorized")
							if len(keyItem.UploadDirs) > 0 {
								upText = locales.T("messageUpload2") + keyItem.UploadDirs[0]
							}
							if len(keyItem.DownloadDirs) > 0 {
								downText = locales.T("messageDownload2") + keyItem.DownloadDirs[0]
							}
							if revoked {
								upText, downText = "—", "—"
							}
							rowText(c, upText, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
							rowText(c, downText, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[4]).Children(func() {
							ui.Row(c).FillWidth().Gap(6).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									uikit.Text(c, keyItem.LastUsed, uikit.TextProps{Style: uikit.TextFootnote}).SingleLine().Ellipsis("…")
									rowText(c, keyItem.CreatedAt, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
								})
								if len(menuEntries) > 0 {
									more := uikit.SiderMore(c, row, uikit.SiderMoreProps{Icon: moreIcon, Label: locales.Named("actionsForName", "name", keyItem.Name)})
									uikit.RowMenuOn(c, row, more, menuEntries, a.motion(c))
								}
							})
						})
					})
				}
			})
		})
		uikit.Pagination(c, &a.mcp.keyPage, uikit.PaginationProps{Total: len(ordered), PageSize: 20, Summary: locales.Named("mcpKeysCount", "count", len(ordered))})
	})
}

func (a *app) mcpPoliciesTab(c *ui.Context) {
	t := theme.Current()
	connectionIDs := a.mcpConnectionFilterIDs(a.mcp.policyConnFilter)
	totalAll, totalSSH, totalFiles := len(a.mcp.policies), 0, 0
	var filtered []mcpPolicy
	for _, p := range a.mcp.policies {
		if p.Category == "ssh" {
			totalSSH++
		} else {
			totalFiles++
		}
		if (a.mcp.policyCategorySeg == 1 && p.Category != "ssh") ||
			(a.mcp.policyCategorySeg == 2 && p.Category != "files") ||
			(a.mcp.policyStateFilter == "enabled" && !p.Enabled) ||
			(a.mcp.policyStateFilter == "disabled" && p.Enabled) ||
			(len(connectionIDs) > 0 && !slices.ContainsFunc(p.Connections, func(id string) bool { return slices.Contains(connectionIDs, id) })) ||
			(a.mcp.policyKeyFilter != "all" && !p.AllKeys && !slices.Contains(p.KeyIDs, a.mcp.policyKeyFilter)) {
			continue
		}
		filtered = append(filtered, p)
	}
	pageItems := mcpPageSlice(filtered, &a.mcp.policyPage, 20)
	columns := mcpPolicyColumns(t)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		props := uikit.TableViewportProps{
			Label: locales.T("messageInterceptionPolicies"), MinWidth: t.Size.McpTableMinWidth, PaddingY: 8,
			Header: func() {
				uikit.TableToolbar(c).Children(func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						uikit.Segmented(c, &a.mcp.policyCategorySeg, []uikit.SegItem{
							{Label: locales.T("messageAll"), Count: &totalAll},
							{Label: locales.T("messageCommandPolicy"), Count: &totalSSH},
							{Label: locales.T("messageFilePolicy"), Count: &totalFiles},
						}, uikit.SegmentedProps{Motion: a.motion(c), Size: uikit.SizeSm, Label: locales.T("messageFilterPolicyCategories")})
						uikit.FilterChip(c, locales.T("messageApplicableConnections"), &a.mcp.policyConnFilter, a.mcpConnectionOptions(-1, true), uikit.FilterChipProps{Motion: a.motion(c), Key: "pol-conn-filter"})
						uikit.FilterChip(c, locales.T("messageApplicableKeys"), &a.mcp.policyKeyFilter, a.mcpKeyOptions(true), uikit.FilterChipProps{Motion: a.motion(c), Key: "pol-key-filter"})
						uikit.FilterChip(c, locales.T("messageStatus"), &a.mcp.policyStateFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "enabled", Label: locales.T("messageEnabled")}, {Value: "disabled", Label: locales.T("messageDisabled")},
						}, uikit.FilterChipProps{Motion: a.motion(c), Key: "pol-state-filter"})
					})
					uikit.Banner(c, locales.T("messageAnActionIsAllowedOnlyIfTheKeyIsAuthorizedAndNoEnabled"), uikit.BannerProps{Icon: uikit.IconSVG(uikit.IconShield)})
				})
				uikit.TableHeaderRow(c, columns)
			},
		}
		switch {
		case totalAll == 0:
			props.Empty = func() {
				uikit.EmptyState(c, uikit.EmptyProps{
					IconName: uikit.IconShield, Title: locales.T("messageNoInterceptionPoliciesYet"),
					Detail: locales.T("messageCreateAPolicyToBlockMcpCommandsOrFileOperationsThatMatchIts"), Action: locales.T("messageNewPolicy"),
				}).Action.OnClick(a.openNewMCPPolicyModal)
			}
		case len(filtered) == 0:
			props.Empty = func() {
				uikit.EmptyState(c, uikit.EmptyProps{
					IconName: uikit.IconShield, Title: locales.T("messageNoMatchingResults"),
					Detail: locales.T("messageNoInterceptionPoliciesMatchTheCurrentFilters"), Action: locales.T("messageResetFilters"),
				}).Action.OnClick(func() {
					a.mcp.policyCategorySeg, a.mcp.policyConnFilter, a.mcp.policyKeyFilter, a.mcp.policyStateFilter = 0, "all", "all", "all"
				})
			}
		}
		uikit.TableViewport(c, &a.mcp.policiesScroll, props, func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for _, pol := range pageItems {
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: pol.ID, Label: pol.Name, Table: true, PaddingY: 10,
						Selected: a.mcp.selectedPolicyID == pol.ID, Focused: true,
					})
					row.OnClick(func() { a.mcp.selectedPolicyID = pol.ID })
					toggleLabel := locales.T("messageDisablePolicy")
					if !pol.Enabled {
						toggleLabel = locales.T("messageEnablePolicy")
					}
					entries := []uikit.MenuEntry{
						{ID: "edit", Label: locales.T("messageEditPolicy"), Icon: uikit.IconEdit, OnChoose: func() {
							a.mcp.selectedPolicyID, a.mcp.policyModalOpen = pol.ID, true
							a.loadPolicyIntoDraft(&pol)
						}},
						{ID: "toggle", Label: toggleLabel, Icon: uikit.IconPause, OnChoose: func() { a.toggleMCPBackendPolicy(pol.ID) }},
						{ID: "audit", Label: locales.T("messageViewMatchingAuditRecords"), Icon: uikit.IconDocument, OnChoose: func() {
							a.mcp.activeTab, a.mcp.auditResultFilter, a.mcp.auditPolicyID, a.mcp.auditPage = mcpTabAudit, "intercepted", pol.ID, 1
							a.mcp.auditKeyFilter, a.mcp.auditConnFilter, a.mcp.auditTypeFilter = "all", "all", "all"
						}},
						{ID: "sep", Separator: true},
						{ID: "delete", Label: locales.T("messageDeletePolicy2"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() {
							a.mcp.policyDelete = mcpPolicyDeleteDialog{Open: true, PolicyID: pol.ID, Name: pol.Name}
						}},
					}
					row.Children(func() {
						uikit.TableCell(c, columns[0]).Children(func() {
							uikit.Text(c, pol.Name, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
							rowText(c, fmt.Sprintf("%s · v%d", pol.Description, pol.Version), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[1]).AlignItems(ui.Start).Children(func() {
							if pol.Category == "ssh" {
								uikit.Badge(c, locales.T("messageCommandPolicy"), uikit.BadgeProps{Tone: uikit.ToneWarning})
							} else {
								uikit.Badge(c, locales.T("messageFilePolicy"), uikit.BadgeProps{Tone: uikit.ToneAccent})
							}
						})
						uikit.TableCell(c, columns[2]).Children(func() {
							uikit.Text(c, pol.ConnSummary, uikit.TextProps{Style: uikit.TextFootnote}).SingleLine().Ellipsis("…")
							rowText(c, pol.ConnSub, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[3]).Children(func() {
							keyTitle, keySub := locales.T("messageAllKeys"), locales.T("messageIncludesKeysAddedLater")
							if !pol.AllKeys {
								keyTitle, keySub = strings.Join(pol.KeyNames, ", "), locales.Named("mcpSelectedKeysCount", "count", len(pol.KeyNames))
							}
							uikit.Text(c, keyTitle, uikit.TextProps{Style: uikit.TextFootnote}).SingleLine().Ellipsis("…")
							rowText(c, keySub, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[4]).Children(func() {
							uikit.Text(c, pol.RulePrimary, uikit.TextProps{Style: uikit.TextMono}).SingleLine().Ellipsis("…")
							rowText(c, pol.RuleSub, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[5]).Children(func() {
							ui.Row(c).FillWidth().Gap(6).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									st := uikit.StatusDisabled
									if pol.Enabled {
										st = uikit.StatusEnabled
									}
									uikit.StatusPill(c, st).AlignSelf(ui.Start)
									rowText(c, pol.HitsSummary, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
								})
								more := uikit.SiderMore(c, row, uikit.SiderMoreProps{Icon: moreIcon, Label: locales.Named("actionsForName", "name", pol.Name)})
								if uikit.RowMenuOn(c, row, more, entries, a.motion(c)) {
									a.mcp.selectedPolicyID = pol.ID
								}
							})
						})
					})
				}
			})
		})
		uikit.Pagination(c, &a.mcp.policyPage, uikit.PaginationProps{Total: len(filtered), PageSize: 20, Summary: locales.Named("mcpPoliciesCount", "count", len(filtered))})
	})
}

func mcpAuditKeyName(name string) string {
	if name == store.LocalUserKeyName {
		return locales.T("messageBurrowLocalUser")
	}
	return name
}

func (a *app) mcpAuditTab(c *ui.Context) {
	t := theme.Current()
	filtered, columns := a.mcp.audits, mcpAuditColumns(t)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		props := uikit.TableViewportProps{
			Label: locales.T("messageAuditLog"), MinWidth: t.Size.McpTableMinWidth, PaddingY: 6,
			Header: func() {
				uikit.TableToolbar(c).Children(func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						uikit.FilterChip(c, locales.T("messageAccessKeys"), &a.mcp.auditKeyFilter, a.mcpKeyOptions(true), uikit.FilterChipProps{Motion: a.motion(c), Key: "aud-key-filter"})
						uikit.FilterChip(c, locales.T("messageTargetConnection"), &a.mcp.auditConnFilter, a.mcpConnectionOptions(-1, true), uikit.FilterChipProps{Motion: a.motion(c), Key: "aud-conn-filter"})
						uikit.FilterChip(c, locales.T("messageActionType"), &a.mcp.auditTypeFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "files_upload", Label: locales.T("messageFileUpload")},
							{Value: "ssh_exec", Label: locales.T("messageCommandExecution")}, {Value: "files_read", Label: locales.T("messageFileRead")},
							{Value: "policy.", Label: locales.T("messagePolicyManagement")}, {Value: "mcp.", Label: locales.T("messageProtocolRequest")},
							{Value: "authentication", Label: locales.T("messageAuthenticationFailed")},
						}, uikit.FilterChipProps{Motion: a.motion(c), Key: "aud-type-filter"})
						uikit.FilterChip(c, locales.T("messageTime"), &a.mcp.auditTimeFilter, []uikit.Option[string]{
							{Value: "today", Label: locales.T("messageToday2")}, {Value: "7d", Label: locales.T("messageLastDays")}, {Value: "30d", Label: locales.T("messageLastDays2")},
						}, uikit.FilterChipProps{Motion: a.motion(c), Key: "aud-time-filter"})
						uikit.FilterChip(c, locales.T("messageResult"), &a.mcp.auditResultFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "intercepted", Label: locales.T("messageBlockedByPolicy")},
							{Value: "denied", Label: locales.T("messagePermissionDeniedAuthenticationFailed")}, {Value: "done", Label: locales.T("messageCompleted")},
						}, uikit.FilterChipProps{Motion: a.motion(c), Key: "aud-res-filter"})
					})
				})
				uikit.TableHeaderRow(c, columns)
			},
		}
		if len(filtered) == 0 {
			props.Empty = func() {
				uikit.EmptyState(c, uikit.EmptyProps{
					IconName: uikit.IconDocument, Title: locales.T("messageNoMatchingResults"),
					Detail: locales.T("messageNoAuditRecordsMatchTheCurrentFilters"), Action: locales.T("messageResetFilters"),
				}).Action.OnClick(func() {
					a.mcp.auditKeyFilter, a.mcp.auditConnFilter, a.mcp.auditTypeFilter, a.mcp.auditResultFilter = "all", "all", "all", "all"
				})
			}
		}
		uikit.TableViewport(c, &a.mcp.auditScroll, props, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, item := range filtered {
					keyName := mcpAuditKeyName(item.KeyName)
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: item.ID, Label: keyName + " " + item.ActionType, Table: true, PaddingY: 8,
						Selected: a.mcp.selectedAuditID == item.ID && a.mcp.auditDrawerOpen, Focused: true,
					})
					row.OnClick(func() { a.mcp.selectedAuditID, a.mcp.auditDrawerOpen = item.ID, true })
					row.Children(func() {
						uikit.TableCell(c, columns[0]).Children(func() {
							uikit.Text(c, item.Time, uikit.TextProps{Style: uikit.TextNumeric})
							rowText(c, item.Day, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
						})
						uikit.TableCell(c, columns[1]).Children(func() {
							uikit.Text(c, keyName, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[2]).Children(func() {
							uikit.Text(c, item.ConnName, uikit.TextProps{Style: uikit.TextSmall}).SingleLine().Ellipsis("…")
							rowText(c, item.ConnProtocol, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
						})
						uikit.TableCell(c, columns[3]).Children(func() {
							ui.Row(c).FillWidth().Gap(4).Children(func() {
								icon := uikit.IconDocument
								switch {
								case item.IsCommand:
									icon = uikit.IconTerminal
								case item.Action == "files_upload":
									icon = uikit.IconUpload
								case strings.HasPrefix(item.Action, "policy."):
									icon = uikit.IconShield
								}
								uikit.Icon(c, icon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSecondary})
								uikit.Text(c, item.ActionType, uikit.TextProps{Style: uikit.TextSmall}).SingleLine()
							})
						})
						uikit.TableCell(c, columns[4]).Children(func() {
							uikit.Text(c, item.Summary, uikit.TextProps{Style: uikit.TextMono}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[5]).AlignItems(ui.Start).Children(func() { uikit.StatusPill(c, item.Status) })
						uikit.TableCell(c, columns[6]).Children(func() {
							rowText(c, item.Duration, uikit.TextProps{Style: uikit.TextNumeric, Tone: uikit.ToneSecondary})
						})
					})
				}
			})
		})
		uikit.Pagination(c, &a.mcp.auditPage, uikit.PaginationProps{Total: a.mcp.auditFiltered, PageSize: 20, Summary: locales.Named("mcpAuditsCount", "count", a.mcp.auditFiltered)})
	})
}

// ---------- Policy, Key & Audit Dialogs ----------

func (a *app) loadPolicyIntoDraft(pol *mcpPolicy) {
	if pol == nil {
		return
	}
	catSeg := 1
	if pol.Category == "ssh" {
		catSeg = 0
	}
	connections, keys := slices.Clone(pol.Connections), slices.Clone(pol.KeyIDs)
	for _, c := range a.mcpConnections() {
		if c.CanonicalID != "" && slices.Contains(pol.Connections, c.CanonicalID) {
			connections = slices.DeleteFunc(connections, func(id string) bool { return id == c.ID })
		}
	}
	if pol.AllConnections {
		connections = []string{}
	}
	if pol.AllKeys {
		keys = []string{}
	}
	var fileRules []mcpFileRule
	for _, r := range pol.FileRules {
		fileRules = append(fileRules, mcpFileRule{Side: r.Side, Kind: r.Kind, Path: r.Path, IncludeSubdir: r.IncludeSubdir, DeniedActions: maps.Clone(r.DeniedActions)})
	}
	if len(fileRules) == 0 {
		fileRules = []mcpFileRule{{Side: "remote", Kind: "dir", Path: "/var/www/shop/public/config", IncludeSubdir: true,
			DeniedActions: map[string]bool{"create": true, "write": true, "rename": true, "move": true, "delete": true}}}
	}
	cmdRules := slices.Clone(pol.CmdRules)
	if len(cmdRules) == 0 {
		cmdRules = []mcpCommandRule{{Mode: "command", Pattern: "rm -rf /"}, {Mode: "command", Pattern: "mkfs.*"}}
	}
	a.mcp.policyDraft = mcpPolicyDraft{
		EditingID: pol.ID, Version: pol.Version, Name: pol.Name, Description: pol.Description, Enabled: pol.Enabled,
		CategorySeg: catSeg, Connections: connections, SelectedKeys: keys, FileRules: fileRules, CmdRules: cmdRules,
	}
}

func (a *app) openNewMCPPolicyModal() {
	a.mcp.selectedPolicyID, a.mcp.policyModalOpen = "", true
	a.mcp.policyDraft = mcpPolicyDraft{
		Version: 1, Enabled: true, Connections: []string{}, SelectedKeys: []string{},
		FileRules: []mcpFileRule{{Side: "remote", Kind: "dir", Path: "/etc/nginx/ssl", IncludeSubdir: true, DeniedActions: map[string]bool{"read": true, "write": true, "delete": true}}},
		CmdRules:  []mcpCommandRule{{Mode: "command", Pattern: "rm -rf /"}},
	}
}

func (a *app) mcpPolicyModal(c *ui.Context) {
	if !a.mcp.policyModalOpen {
		return
	}
	t := theme.Current()
	draft := &a.mcp.policyDraft
	title, idBadge := locales.T("messageEditInterceptionPolicy"), fmt.Sprintf("%s · v%d", draft.EditingID, draft.Version)
	if draft.EditingID == "" {
		title, idBadge = locales.T("messageNewInterceptionPolicy"), locales.T("messageDraftV1")
	}
	ruleInvalid := false
	if draft.CategorySeg == 0 {
		for _, r := range draft.CmdRules {
			ruleInvalid = ruleInvalid || commandRuleError(r) != ""
		}
	}
	saveRequested := false
	dialog := uikit.Modal(c.Key("mcp-policy-modal"), &a.mcp.policyModalOpen, uikit.ModalProps{
		Controller: &draft.modal, Disabled: a.mcpBusy(), Title: title, Subtitle: idBadge, Icon: uikit.IconSVG(uikit.IconShield),
		Width: t.Size.McpPolicyModal, CloseLabel: locales.T("messageClosePolicyWindow"), Motion: a.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				if draft.CategorySeg == 1 {
					uikit.Text(c, locales.T("messageCheckedActionsAreBlockedRenameMoveAndDeleteToolsAreNotAvailableYet"),
						uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				} else {
					ui.Spacer(c)
				}
				if uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).Clicked() {
					parts.RequestDismiss()
				}
				saveRequested = uikit.Button(c, locales.T("messageSavePolicy"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: ruleInvalid || a.mcpBusy()}).Clicked()
			})
		},
	}, func(parts uikit.ModalParts) {
		modalScrollBody(c, parts, "mcp-policy-form-scroll", &draft.Scroll, locales.T("messagePolicyFormScrollbar"), func() {
			ui.Column(c).FillWidth().Padding(12, 24).Gap(14).Children(func() { a.mcpPolicyFields(c) })
		})
	})
	if (saveRequested || dialog.Submit) && !ruleInvalid {
		a.saveMCPBackendPolicy()
	}
}

func (a *app) mcpPolicyFields(c *ui.Context) {
	t := theme.Current()
	draft := &a.mcp.policyDraft
	if !draft.SaveError.Empty() {
		uikit.Banner(c, draft.SaveError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			uikit.Text(c, locales.T("messageDetailsAndScope"), uikit.TextProps{Style: uikit.TextBodyStrong})
			ui.Spacer(c)
			uikit.Text(c, fmt.Sprintf(locales.T("messageSavingUpdatesThisPolicyToVItTakesEffectWhenEnabled"), draft.Version+1),
				uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
		})
		uikit.FormRow(c, locales.T("messagePolicyName"), uikit.FormRowProps{Error: draft.NameError.String()}, func() ui.Element {
			var name ui.Element
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				name = uikit.Input(c, &draft.Name, uikit.InputProps{
					Label: locales.T("messagePolicyName"), Placeholder: locales.T("messageForExampleProductionConfigurationProtection"), Error: draft.NameError.String(),
				}).Grow(1)
				uikit.Text(c, locales.T("messageEnable"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
				uikit.Switch(c, &draft.Enabled, uikit.ToggleProps{Label: locales.T("messageEnableThisPolicy"), Motion: a.motion(c)})
			})
			if name.Changed() && !draft.NameError.Empty() {
				draft.NameError = locales.Text{}
				c.Invalidate()
			}
			return name
		})
		uikit.FormRow(c, locales.T("messageDescription"), uikit.FormRowProps{}, func() ui.Element {
			return uikit.Input(c, &draft.Description, uikit.InputProps{Label: locales.T("messageDescription"), Placeholder: locales.T("messageDescribeWhatThisPolicyBlocksAndProtects")})
		})
		uikit.FormRow(c, locales.T("messagePolicyCategory"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			var category ui.Element
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				prev := draft.CategorySeg
				category = uikit.Segmented(c, &draft.CategorySeg, uikit.SegmentItems([]string{locales.T("messageCommandPolicy"), locales.T("messageFilePolicy")}),
					uikit.SegmentedProps{Motion: a.motion(c), Size: uikit.SizeSm, Label: locales.T("messagePolicyCategory")})
				if prev != draft.CategorySeg {
					draft.Connections = []string{}
				}
				uikit.Text(c, locales.T("messageOnlyConnectionsSupportedByThisCategoryAreShown"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
			})
			return category
		})
		uikit.FormRow(c, locales.T("messageApplicableConnections"), uikit.FormRowProps{}, func() ui.Element {
			candidates := a.mcpConnectionOptions(draft.CategorySeg, false)
			for _, conn := range a.mcpConnections() {
				if slices.Contains(draft.Connections, conn.ID) && !slices.ContainsFunc(candidates, func(o uikit.Option[string]) bool { return o.Value == conn.ID }) {
					candidates = append(candidates, uikit.Option[string]{Value: conn.ID, Label: conn.Name + locales.T("messageOriginalConfiguration")})
				}
			}
			return uikit.MultiSelect(c.Key("policy-connections"), &draft.Connections, candidates, uikit.MultiSelectProps{
				Label: locales.T("messageApplicableConnections"), Placeholder: locales.T("messageAllConnectionsLeaveEmptyForAll"),
			})
		})
		uikit.FormRow(c, locales.T("messageApplicableKeys"), uikit.FormRowProps{}, func() ui.Element {
			var options []uikit.Option[string]
			for _, k := range a.mcp.keys {
				if k.State != "revoked" {
					options = append(options, uikit.Option[string]{Value: k.ID, Label: k.Name})
				}
			}
			return uikit.MultiSelect(c.Key("policy-keys"), &draft.SelectedKeys, options, uikit.MultiSelectProps{
				Label: locales.T("messageApplicableKeys"), Placeholder: locales.T("messageAllKeysLeaveEmptyForAll"),
			})
		})
	})

	uikit.Divider(c, uikit.DividerProps{})

	if draft.CategorySeg == 1 {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				uikit.Text(c, locales.T("messageFileInterceptionRules"), uikit.TextProps{Style: uikit.TextBodyStrong})
				ui.Spacer(c)
				if uikit.Button(c, locales.T("messageAddPathRule"), uikit.ButtonProps{Size: uikit.SizeSm}).Clicked() {
					draft.FileRules = append(draft.FileRules, mcpFileRule{
						Side: "remote", Kind: "dir", Path: "/data/protected", IncludeSubdir: true,
						DeniedActions: map[string]bool{"write": true, "delete": true},
					})
				}
			})
			actions, remove := uikit.DefaultFilePolicyActions(), -1
			for idx := range draft.FileRules {
				rule := &draft.FileRules[idx]
				uikit.Inset(c).Key(idx).FillWidth().Gap(8).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						uikit.Text(c, fmt.Sprintf(locales.T("messageRule"), idx+1), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
						ui.Spacer(c)
						if len(draft.FileRules) > 1 && uikit.Button(c.Key("del-f"), locales.T("commonDelete"), uikit.ButtonProps{Variant: uikit.ButtonDangerPlain, Size: uikit.SizeSm}).Clicked() {
							remove = idx
						}
					})
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						uikit.FilterChip(c, locales.T("messageLocation"), &rule.Side, []uikit.Option[string]{
							{Value: "remote", Label: locales.T("messageRemotePath")}, {Value: "local", Label: locales.T("messageLocalPath")},
						}, uikit.FilterChipProps{Motion: a.motion(c), Key: fmt.Sprintf("side-%d", idx)})
						uikit.FilterChip(c, locales.T("messageType"), &rule.Kind, []uikit.Option[string]{
							{Value: "dir", Label: locales.T("messageDirectories")}, {Value: "file", Label: locales.T("messageFile")},
						}, uikit.FilterChipProps{Motion: a.motion(c), Key: fmt.Sprintf("kind-%d", idx)})
						uikit.Input(c.Key(fmt.Sprintf("path-%d", idx)), &rule.Path, uikit.InputProps{Mono: true, Label: locales.T("messageProtectedPath"), Placeholder: "/var/www/shop/public/config"}).Grow(1)
						if rule.Kind == "dir" {
							uikit.Checkbox(c.Key(fmt.Sprintf("sub-%d", idx)), &rule.IncludeSubdir, locales.T("messageIncludeSubdirectories"), uikit.CheckProps{Motion: a.motion(c)})
						}
					})
					uikit.PolicyActionMatrix(c.Key(fmt.Sprintf("act-%d", idx)), rule.DeniedActions, actions, func(id string, checked bool) {
						if rule.DeniedActions == nil {
							rule.DeniedActions = map[string]bool{}
						}
						rule.DeniedActions[id] = checked
					})
				})
			}
			if remove >= 0 {
				draft.FileRules = slices.Delete(draft.FileRules, remove, remove+1)
				c.Invalidate()
			}
		})
		return
	}

	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			uikit.Text(c, locales.T("messageCommandInterceptionRules"), uikit.TextProps{Style: uikit.TextBodyStrong})
			ui.Spacer(c)
			if uikit.Button(c, locales.T("messageAddCommandRule"), uikit.ButtonProps{Size: uikit.SizeSm}).Clicked() {
				draft.CmdRules = append(draft.CmdRules, mcpCommandRule{Mode: "command", Pattern: "shutdown"})
			}
		})
		remove := -1
		for idx := range draft.CmdRules {
			cmdRule := &draft.CmdRules[idx]
			ruleErr := commandRuleError(*cmdRule)
			uikit.Inset(c).Key(idx).FillWidth().Gap(4).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					uikit.Select(c.Key(fmt.Sprintf("cmode-%d", idx)), &cmdRule.Mode, []uikit.Option[string]{
						{Value: "command", Label: locales.T("messageCommandMatch")}, {Value: "exact", Label: locales.T("messageExactMatch")},
						{Value: "regex", Label: locales.T("messageRegularExpression")}, {Value: "contains", Label: locales.T("messageSubstringMatch")},
					}, uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageMatchMode")}).Width(t.Size.McpRuleModeWidth).Shrink(0)
					uikit.Input(c.Key(fmt.Sprintf("cpat-%d", idx)), &cmdRule.Pattern, uikit.InputProps{Mono: true, Label: locales.T("messageMatchPattern"), Placeholder: "rm -rf /", Error: ruleErr}).Grow(1)
					uikit.Badge(c, locales.T("messageBlockMatches"), uikit.BadgeProps{Tone: uikit.ToneDanger})
					if len(draft.CmdRules) > 1 && uikit.Button(c.Key("del-c"), locales.T("commonDelete"), uikit.ButtonProps{Variant: uikit.ButtonDangerPlain, Size: uikit.SizeSm}).Clicked() {
						remove = idx
					}
				})
				switch {
				case ruleErr != "":
					uikit.FieldMessage(c, ruleErr, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
				case cmdRule.Mode == "contains":
					uikit.FieldMessage(c, locales.T("messageSubstringMatchingAlsoMatchesRmInWordsSuchAsFormatCommandMatchingIs"), uikit.FieldMessageProps{Tone: uikit.ToneWarning})
				}
				if cmdRule.Mode == "command" {
					uikit.Checkbox(c.Key(fmt.Sprintf("cicase-%d", idx)), &cmdRule.IgnoreCase, locales.T("messageIgnoreCaseInArguments"), uikit.CheckProps{Motion: a.motion(c)})
				}
			})
		}
		if remove >= 0 {
			draft.CmdRules = slices.Delete(draft.CmdRules, remove, remove+1)
			c.Invalidate()
		}
		uikit.Text(c, locales.T("messageCommandMatchingChecksCommandNamesAndArgumentsIncludingCombinationsWithPipesSudoBash"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
		uikit.Text(c, locales.T("messageCommandPoliciesHelpPreventMistakesUnparseablePartsAreConservativelyBlockedByKeywordsThey"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
	})
}

func (a *app) currentMCPAudit() *mcpAuditItem {
	if a.mcp.detail != nil && a.mcp.detail.ID == a.mcp.selectedAuditID {
		return a.mcp.detail
	}
	for i := range a.mcp.audits {
		if a.mcp.audits[i].ID == a.mcp.selectedAuditID {
			return &a.mcp.audits[i]
		}
	}
	if a.mcp.selectedAuditID == "" && len(a.mcp.audits) > 0 {
		return &a.mcp.audits[0]
	}
	return nil
}

func (a *app) mcpAuditDrawer(c *ui.Context) {
	item := a.currentMCPAudit()
	if item == nil {
		return
	}
	t := theme.Current()
	snapshotHeader := func(title, detail string) {
		uikit.Divider(c, uikit.DividerProps{})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong})
			ui.Spacer(c)
			uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
		})
	}
	panel := uikit.SidePanel(c, uikit.SidePanelProps{
		Title: locales.T("messageOperationDetails"), Width: a.mcp.auditDrawerWidth, Scroll: &a.mcp.drawerScroll, ContentPaddingX: 14,
		Header: func() bool {
			closed := false
			ui.Row(c).FillWidth().Height(t.Size.PanelHeader).Padding(0, 14).
				BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).
				AlignItems(ui.Center).Gap(8).Children(func() {
				uikit.Text(c, locales.T("messageOperationDetails"), uikit.TextProps{Style: uikit.TextHeadline})
				if uikit.CopyField(c, item.ID, uikit.CopyFieldProps{Key: "copy-op-id", Label: locales.T("messageCopyOperationId")}).Copied {
					mygo.Clipboard.WriteText(item.ID)
				}
				uikit.StatusPill(c, item.Status)
				ui.Spacer(c)
				if view := a.agentViewFor(item.KeyID, item.ConnectionID); view != nil {
					if uikit.IconButton(c, uikit.IconBot, uikit.IconButtonProps{Key: "view-agent-session", Label: locales.T("agentSessionView"), Size: uikit.SizeSm}).Clicked() {
						a.revealAgentSession(view)
					}
				}
				if uikit.IconButton(c, closeIcon, uikit.IconButtonProps{Key: "close-audit-drawer", Label: locales.T("messageCloseDetailsDrawer"), Size: uikit.SizeSm}).Clicked() {
					closed = true
				}
			})
			return closed
		},
	}, func() {
		ui.Column(c).FillWidth().Padding(12, 0).Gap(12).Children(func() {
			uikit.Text(c, locales.T("messageDetails"), uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.KeyValueGrid(c, 2, []uikit.KV{
				{Key: locales.T("messageKeyName"), Render: func() {
					uikit.Text(c, mcpAuditKeyName(item.KeyName), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
				}},
				{Key: locales.T("messageKeyId"), Value: item.KeyID, ValueMono: true},
				{Key: locales.T("messageStarted"), Value: item.StartTime},
				{Key: locales.T("messageFinished"), Value: item.EndTime},
				{Key: locales.T("messageActionType"), Value: item.ActionType},
				{Key: locales.T("messageResult"), Render: func() { uikit.StatusPill(c, item.Status) }},
			})
			if item.ConnectionID != "" {
				snapshotHeader(locales.T("messageTargetSnapshot"), locales.T("messageConnectionDetailsCapturedAtCallTimeLaterChangesDoNotAffectThisRecord"))
				uikit.KeyValueGrid(c, 2, []uikit.KV{
					{Key: locales.T("messageHost"), Value: item.ConnHost + " (" + item.ConnName + ")", ValueMono: true},
					{Key: locales.T("messagePort"), Value: item.ConnPort, ValueMono: true},
					{Key: locales.T("messageAccount"), Value: item.ConnUser, ValueMono: true},
					{Key: locales.T("messageProtocol"), Value: item.ConnProtocol},
				})
			}
			if item.IsCommand {
				uikit.Divider(c, uikit.DividerProps{})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					uikit.Text(c, locales.T("messageCommandDetails"), uikit.TextProps{Style: uikit.TextBodyStrong})
					warnIcon := uikit.Icon(c, uikit.IconInfo, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneWarning})
					uikit.Tip(c, warnIcon, locales.T("messageCommandsMayContainSensitiveArgumentsTreatAuditRecordsAsSensitiveLocalDataAutomatic"))
					uikit.Text(c, locales.T("messageCommandsMayContainSensitiveArgumentsKeepAuditRecordsSecure"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneWarning})
				})
				mcpCopyableCode(c.Key("command-source"), locales.T("messageOriginalCommand"), item.CommandText)
				uikit.KeyValue(c, []uikit.KV{
					{Key: locales.T("messageExitCode"), Value: item.ExitCodeText, ValueMono: true},
					{Key: locales.T("messageOutputAndStatus"), Value: item.OutputStatus},
				})
			} else if item.LocalPath != "" || item.RemotePath != "" {
				uikit.Divider(c, uikit.DividerProps{})
				uikit.Text(c, locales.T("messageFileInformation"), uikit.TextProps{Style: uikit.TextBodyStrong})
				var fileKVs []uikit.KV
				if item.LocalPath != "" {
					fileKVs = append(fileKVs, uikit.KV{Key: locales.T("messageLocalPath"), Value: item.LocalPath, ValueMono: true})
				}
				if item.RemotePath != "" {
					fileKVs = append(fileKVs, uikit.KV{Key: locales.T("messageRemotePath"), Value: item.RemotePath, ValueMono: true})
				}
				if item.TransferStat != "" {
					fileKVs = append(fileKVs, uikit.KV{Key: locales.T("messageTransferStatistics"), Value: item.TransferStat})
				}
				uikit.KeyValue(c, fileKVs)
			}
			uikit.Divider(c, uikit.DividerProps{})
			if !item.DetailLoaded {
				uikit.Text(c, locales.T("messageLoadingRequestAndResponse"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
			} else {
				if !item.PayloadSaved {
					uikit.Banner(c, locales.T("messageTheFullRequestAndResponseWereNotSavedOnlyAvailableSummariesAreShown"), uikit.BannerProps{Tone: uikit.ToneNeutral})
				}
				if item.FileBodyOmitted {
					uikit.Banner(c, locales.T("messageFileContentsAreNotStoredInTheAuditRequestsAndResponsesRetainPaths"), uikit.BannerProps{Tone: uikit.ToneNeutral})
				}
				mcpCopyableCode(c.Key("audit-request"), locales.T("messageRequestData"), item.RequestJSON)
				if item.IsCommand && item.ResponseSaved && !item.ResponseTruncated {
					ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
						uikit.Segmented(c, &a.mcp.auditResponseTab, uikit.SegmentItems([]string{locales.T("messageOutput"), "JSON"}),
							uikit.SegmentedProps{Motion: a.motion(c), Label: locales.T("messageResponseView"), Size: uikit.SizeSm})
					})
				}
				if item.ResponseTruncated {
					uikit.Banner(c, locales.T("messageTheResponseExceededTheAuditCollectionLimitAndItsBodyWasNotSaved"), uikit.BannerProps{Tone: uikit.ToneWarning})
				}
				if !item.ResponseSaved && item.PayloadSaved {
					uikit.Text(c, locales.T("messageNoResponseHasBeenRecordedTheCallMayStillBeRunningOrMay"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
				} else if item.IsCommand && item.ResponseSaved && !item.ResponseTruncated && a.mcp.auditResponseTab == 0 {
					mcpCopyableCode(c.Key("audit-stdout"), locales.T("messageStandardOutputStdout"), item.Stdout)
					mcpCopyableCode(c.Key("audit-stderr"), locales.T("messageStandardErrorStderr"), item.Stderr)
				} else {
					mcpCopyableCode(c.Key("audit-response"), locales.T("messageResponseData"), item.ResponseJSON)
				}
			}
			if len(item.PolicyHits) > 0 {
				snapshotHeader(locales.T("messageMatchedInterceptionPolicies"), locales.T("messageRulesCapturedAtDecisionTimeLaterChangesDoNotAffectThisRecord"))
				for i, hit := range item.PolicyHits {
					uikit.Inset(c, uikit.InsetProps{Tone: uikit.ToneWarning}).Key(i).FillWidth().Gap(6).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							uikit.Badge(c, hit.Category, uikit.BadgeProps{Tone: uikit.ToneWarning})
							uikit.Text(c, hit.PolicyName, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
							uikit.Text(c, fmt.Sprintf("%s · v%d", hit.PolicyID, hit.Version), uikit.TextProps{Style: uikit.TextMono, Tone: uikit.ToneSecondary})
							ui.Spacer(c)
							uikit.Badge(c, hit.HitCountText, uikit.BadgeProps{Tone: uikit.ToneWarning, Dot: true})
						})
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							uikit.Text(c, locales.T("messageMatchedRule")+hit.RuleSummary, uikit.TextProps{Style: uikit.TextMono}).Grow(1).MinWidth(0)
							uikit.Text(c, hit.ForbiddenText, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneDanger})
						})
						if hit.MatchSaved {
							basis := locales.T("messageTextMatch")
							if strings.HasPrefix(hit.RuleSummary, "command: ") {
								basis = locales.T("messageCommandMatch")
							}
							if hit.MatchFallback != "" {
								basis = locales.T("messageConservativeKeywordRejection") + hit.MatchFallback
							}
							uikit.Text(c, locales.T("messageDecisionBasis")+basis, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
							if hit.MatchVia != "" {
								uikit.Text(c, locales.T("messageVia")+hit.MatchVia, uikit.TextProps{Style: uikit.TextMono, Tone: uikit.ToneSecondary})
							}
							mcpCopyableCode(c.Key("matched"), locales.T("messageMatchedFragment"), hit.MatchText)
							if hit.MatchContext != "" && hit.MatchContext != hit.MatchText {
								mcpCopyableCode(c.Key("match-context"), locales.T("messageContainingText"), hit.MatchContext)
							}
						}
					})
				}
			}
			if item.Task != nil {
				task := item.Task
				snapshotHeader(locales.T("messageRelatedTask"), task.ID+locales.T("messageContinuesAfterTheClientDisconnects"))
				uikit.Inset(c.Key("audit-task")).FillWidth().Gap(8).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeSm, Background: t.Color.Accent.Subtle}, func() {
							uikit.Icon(c, uikit.IconUpload, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneAccent})
						})
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							uikit.Text(c, task.Title, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
							uikit.Text(c, task.Subtitle, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
						})
						pauseLabel, pauseIcon, action := locales.T("messagePause"), uikit.IconPause, "pause"
						if task.Paused {
							pauseLabel, pauseIcon, action = locales.T("messageResume"), uikit.IconPlay, "resume"
						}
						if task.CleanupOnly {
							pauseLabel, action = locales.T("messageRetryCleanup"), "cancel"
						}
						if uikit.Button(c.Key("task-pause"), pauseLabel, uikit.ButtonProps{Size: uikit.SizeSm, Icon: pauseIcon, Disabled: task.CancelRequest}).Clicked() {
							a.controlMCPBackendTask(task.ID, action)
						}
						cancelLabel := locales.T("commonCancel")
						if task.CancelRequest {
							cancelLabel = locales.T("messageCancellationRequested")
						}
						if !task.CleanupOnly && uikit.Button(c.Key("task-cancel"), cancelLabel, uikit.ButtonProps{Variant: uikit.ButtonDangerPlain, Size: uikit.SizeSm, Disabled: task.CancelRequest}).Clicked() {
							a.controlMCPBackendTask(task.ID, "cancel")
						}
					})
					progTone := uikit.ProgressRunning
					if task.Paused {
						progTone = uikit.ProgressPaused
					}
					uikit.Progress(c, uikit.ProgressProps{Value: task.Fraction, Tone: progTone, Label: locales.T("messageTaskTransferProgress"), Motion: a.motion(c)}).FillWidth()
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						uikit.Text(c, fmt.Sprintf("%s / %s   %d%%", task.Transferred, task.Total, int(task.Fraction*100)), uikit.TextProps{Style: uikit.TextFootnote}).FontFeatures("tnum")
						ui.Spacer(c)
						uikit.Text(c, task.Speed, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneAccent}).FontFeatures("tnum")
					})
					if task.WaitingPrompt != "" {
						if uikit.Banner(c, task.WaitingPrompt, uikit.BannerProps{
							Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle), Action: locales.T("messageAcknowledgedAndHidden"),
						}).Action {
							a.showMainWindow()
						}
					}
				})
			}
			if len(item.Timeline) > 0 {
				uikit.Divider(c, uikit.DividerProps{})
				uikit.Text(c, locales.T("messageLifecycle"), uikit.TextProps{Style: uikit.TextBodyStrong})
				uikit.Timeline(c, item.Timeline)
			}
			if len(item.Files) > 0 {
				uikit.Divider(c, uikit.DividerProps{})
				uikit.Disclosure(c.Key("audit-files"), &a.mcp.auditFilesOpen, uikit.DisclosureProps{
					Title: locales.T("messagePerFileDetails"), TitleStyle: uikit.TextBodyStrong, Meta: locales.Named("commonFileCount", "count", item.FileTotal), Motion: a.motion(c),
				}, func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						cntAll, cntOk, cntBlock, cntFail, cntSkip := item.FileTotal, item.FileCounts["completed"], item.FileCounts["intercepted"], item.FileCounts["failed"], item.FileCounts["skipped"]
						cntPend := item.FileCounts["running"] + item.FileCounts["pending"] + item.FileCounts["interrupted"]
						uikit.Segmented(c, &a.mcp.auditFileFilter, []uikit.SegItem{
							{Label: locales.T("messageAll"), Count: &cntAll}, {Label: locales.T("messageSucceeded"), Count: &cntOk},
							{Label: locales.T("messageIntercepted"), Count: &cntBlock}, {Label: locales.T("messageFailed"), Count: &cntFail},
							{Label: locales.T("messageSkip"), Count: &cntSkip}, {Label: locales.T("messageIncomplete"), Count: &cntPend},
						}, uikit.SegmentedProps{Motion: a.motion(c), Size: uikit.SizeSm, Label: locales.T("messageFilterPerFileResults")})
						filterStates := [...]string{"", "ok", "intercepted", "failed", "skipped", "pending"}
						type fileStyle struct {
							rowTone, tone uikit.Tone
							icon          uikit.IconName
							label         string
						}
						styles := map[string]fileStyle{
							"ok":          {uikit.ToneNeutral, uikit.ToneSuccess, uikit.IconCheck, locales.T("messageSucceeded")},
							"intercepted": {uikit.ToneWarning, uikit.ToneWarning, uikit.IconBan, locales.T("messageBlockedByPolicy")},
							"failed":      {uikit.ToneDanger, uikit.ToneDanger, uikit.IconClose, locales.T("messageFailed")},
							"skipped":     {uikit.ToneNeutral, uikit.ToneSecondary, uikit.IconArrowRight, locales.T("messageSkip")},
							"pending":     {uikit.ToneNeutral, uikit.ToneAccent, uikit.IconActivity, locales.T("messageIncomplete")},
						}
						want := ""
						if a.mcp.auditFileFilter > 0 && a.mcp.auditFileFilter < len(filterStates) {
							want = filterStates[a.mcp.auditFileFilter]
						}
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							for idx, f := range item.Files {
								if want != "" && f.State != want {
									continue
								}
								st, ok := styles[f.State]
								if !ok {
									st = styles["ok"]
								}
								uikit.Inset(c, uikit.InsetProps{Tone: st.rowTone, Compact: true}).Key(idx).FillWidth().Children(func() {
									ui.Row(c).FillWidth().Gap(6).Children(func() {
										uikit.Icon(c, st.icon, uikit.IconProps{Size: uikit.SizeSm, Tone: st.tone})
										uikit.Text(c, f.Path, uikit.TextProps{Style: uikit.TextMono}).SingleLine().Ellipsis("…")
										if f.PolicyTag != "" {
											uikit.Badge(c, f.PolicyTag, uikit.BadgeProps{Tone: uikit.ToneWarning})
										}
										ui.Spacer(c)
										uikit.Text(c, f.Size, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).FontFeatures("tnum")
										uikit.Text(c, st.label, uikit.TextProps{Style: uikit.TextCaption, Tone: st.tone})
									})
								})
							}
						})
					})
				})
			}
		})
	})
	if panel.Close {
		a.mcp.auditDrawerOpen = false
		c.Invalidate()
	}
}

func (a *app) openNewMCPKeyModal() {
	grants := a.mcpGrants()
	for i := range grants {
		grants[i].AllowRead, grants[i].AllowWrite, grants[i].AllowExec = false, false, false
	}
	nextID := a.mcp.keyModal.draftID + 1
	a.mcp.keyModal = mcpKeyModalDraft{draftID: nextID, Open: true, Grants: grants, UploadDirs: []string{}, DownloadDirs: []string{}}
}

func (a *app) openEditMCPKeyModal(id string) {
	for _, k := range a.mcp.keys {
		if k.ID == id {
			grants := cloneMCPGrants(k.Grants)
			if len(grants) == 0 {
				grants = a.mcpGrants()
			}
			nextID := a.mcp.keyModal.draftID + 1
			a.mcp.keyModal = mcpKeyModalDraft{
				draftID: nextID, Open: true, EditingID: k.ID, Name: k.Name, Grants: grants,
				EditingMeta:  locales.Concat(locales.Concat(locales.Raw(k.Prefix), locales.Key("messageCreated")), locales.Raw(k.CreatedAt)),
				UploadDirs:   slices.Clone(k.UploadDirs),
				DownloadDirs: slices.Clone(k.DownloadDirs),
			}
			return
		}
	}
}

func (a *app) pickMCPDirectory(forUpload bool) {
	window := a.window
	if window == nil || !a.mcp.keyModal.Open || a.mcp.keyModal.OneTimeView {
		return
	}
	draftID := a.mcp.keyModal.draftID
	title := locales.T("messageChooseDownloadDestination")
	if forUpload {
		title = locales.T("messageChooseUploadSource")
	}
	a.sshWorkers.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: window, Title: title, Directory: true})
		if a.ctx.Err() != nil {
			return
		}
		window.Update(func() {
			if err != nil || len(paths) == 0 || !a.mcp.keyModal.Open || a.mcp.keyModal.OneTimeView || a.mcp.keyModal.draftID != draftID {
				return
			}
			target := &a.mcp.keyModal.DownloadDirs
			if forUpload {
				target = &a.mcp.keyModal.UploadDirs
			}
			if !slices.Contains(*target, paths[0]) {
				*target = append(*target, paths[0])
			}
		})
	})
}

func (a *app) mcpDialogs(c *ui.Context) {
	a.mcpPolicyModal(c)
	a.mcpPolicyDeleteModal(c)
	a.mcpKeyModal(c)
	a.mcpKeyConfirmModal(c)
	a.mcpListenModal(c)
	a.mcpRetentionModal(c)
	a.mcpClientConfigModal(c)
}

func (a *app) mcpKeyModal(c *ui.Context) {
	if !a.mcp.keyModal.Open {
		return
	}
	t := theme.Current()
	draft := &a.mcp.keyModal
	title, subtitle := locales.T("messageNewAccessKey"), locales.T("messageGenerateCredentialsForAnMcpClientAndGrantPermissionsPerConnection")
	if draft.EditingID != "" {
		title, subtitle = locales.T("messageEditAccessKey"), draft.EditingMeta.String()
	}
	if draft.OneTimeView {
		title, subtitle = locales.T("messageAccessKeyCreated"), locales.T("messageThisKeyIsShownOnlyOnceCopyAndSaveItThenConfirmBelow")
	}
	uikit.Modal(c.Key("mcp-key-modal"), &draft.Open, uikit.ModalProps{
		Controller: &draft.modal, Title: title, Subtitle: subtitle, Icon: uikit.IconSVG(uikit.IconKey),
		Width: t.Size.McpKeyModal, Disabled: a.mcpBusy(), DismissDisabled: draft.OneTimeView && !draft.SavedConfirmed, Motion: a.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				if draft.OneTimeView {
					uikit.Text(c, locales.T("messageIfYouLoseThisKeyRevokeItAndGenerateANewOne"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).Grow(1)
					if uikit.Button(c, locales.T("messageDone"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !draft.SavedConfirmed}).Clicked() {
						parts.RequestDismiss()
					}
					return
				}
				if draft.EditingID == "" {
					uikit.Text(c, locales.T("messageTheKeyIsShownInPlainTextOnlyOnceAfterCreationCopyAnd"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).Grow(1)
				} else {
					ui.Spacer(c)
				}
				if uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).Clicked() {
					parts.RequestDismiss()
				}
				saveLabel := locales.T("messageGenerateKey")
				if draft.EditingID != "" {
					saveLabel = locales.T("messageSaveKey")
				}
				if uikit.Button(c, saveLabel, uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
					a.saveMCPBackendKey()
				}
			})
		},
	}, func(parts uikit.ModalParts) {
		if draft.OneTimeView {
			uikit.ModalBody(c).Children(func() {
				uikit.OneTimeSecretCard(c, uikit.OneTimeSecretProps{
					KeyName: draft.Name, Secret: draft.GeneratedKey, ConfigJSON: a.mcpClientConfigJSON(),
					Confirmed: &draft.SavedConfirmed, Motion: a.motion(c),
					OnCopySecret: func() { mygo.Clipboard.WriteText(draft.GeneratedKey) },
					OnCopyConfig: func() { mygo.Clipboard.WriteText(a.mcpClientConfigJSON()) },
				})
			})
			return
		}
		viewport := ui.Box(c).FillWidth().MaxHeight(parts.Bounds.MaxHeight - 150).MinHeight(0)
		viewport.Children(func() {
			scroller := ui.Scroll(c).Fill().TrackScroll(&draft.Scroll).Padding(8, 24, 16)
			scroller.Children(func() {
				ui.Column(c).FillWidth().Gap(24).Children(func() {
					a.mcpKeyNameField(c, draft)
					a.mcpKeyGrantsSection(c, draft)
					a.mcpKeyDirsSection(c, draft)
				})
			})
			uikit.Scrollbars(c, viewport, scroller, &draft.Scroll, uikit.ScrollbarProps{Label: locales.T("messageKeyAuthorizationFormScrollbar")})
		})
	})
}

const mcpKeyFilterMin = 8

func mcpKeySectionHeader(c *ui.Context, title, description string, trailing func()) {
	ui.Row(c).FillWidth().AlignItems(ui.End).Gap(12).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Text(c, description, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		})
		if trailing != nil {
			trailing()
		}
	})
}

func (a *app) mcpKeyNameField(c *ui.Context, draft *mcpKeyModalDraft) {
	ui.Column(c).FillWidth().Gap(6).Role(ui.RoleGroup).Label(locales.T("messageKeyName")).Children(func() {
		var name ui.Element
		uikit.Text(c, locales.T("messageKeyName"), uikit.TextProps{Style: uikit.TextLabel}).OnClick(func() { name.Focus() })
		name = uikit.Input(c, &draft.Name, uikit.InputProps{Label: locales.T("messageKeyName"), Placeholder: locales.T("messageForExampleClaudeDesktop"), Error: draft.NameError.String()})
		if name.Changed() && !draft.NameError.Empty() {
			draft.NameError = locales.Text{}
			c.Invalidate()
		}
		if !draft.NameError.Empty() {
			name.Error(draft.NameError.String())
			uikit.FieldMessage(c, draft.NameError.String(), uikit.FieldMessageProps{Tone: uikit.ToneDanger})
		} else {
			uikit.FieldMessage(c, locales.T("messageUseASeparateKeyForEachClientSoYouCanDisableOrRevoke"), uikit.FieldMessageProps{})
		}
	})
}

func (a *app) mcpKeyGrantsSection(c *ui.Context, draft *mcpKeyModalDraft) {
	granted, execs := 0, 0
	for _, g := range draft.Grants {
		if g.AllowRead || g.AllowWrite || g.AllowExec {
			granted++
		}
		if g.AllowExec {
			execs++
		}
	}
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		mcpKeySectionHeader(c, locales.T("messageConnectionPermissions"), locales.T("messageNoPermissionsAreGrantedByDefaultGrantedActionsRemainSubjectToInterceptionPolicies"), func() {
			tone := uikit.ToneSecondary
			if granted > 0 {
				tone = uikit.ToneAccent
			}
			uikit.Text(c, locales.Named("mcpAuthorizedConnections", "granted", granted, "total", len(draft.Grants)), uikit.TextProps{Style: uikit.TextFootnote, Tone: tone}).Shrink(0)
		})
		filtering := len(draft.Grants) > mcpKeyFilterMin
		if filtering {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				uikit.SearchField(c.Key("grant-query"), &draft.Query, uikit.SearchProps{
					Variant: uikit.SearchFilter, Icon: uikit.IconSVG(uikit.IconSearch),
					Label: locales.T("messageSearchConnections"), Placeholder: locales.T("messageSearchNamesOrAddresses"),
				}).Root.Grow(1).MinWidth(0)
				if uikit.Checkbox(c.Key("only-granted"), &draft.OnlyGranted, locales.T("messageShowAuthorizedOnly"), uikit.CheckProps{Motion: a.motion(c)}).Changed() {
					draft.GrantedSnapshot = nil
					if draft.OnlyGranted {
						draft.GrantedSnapshot = map[string]bool{}
						for _, g := range draft.Grants {
							if g.AllowRead || g.AllowWrite || g.AllowExec {
								draft.GrantedSnapshot[g.ConnectionID] = true
							}
						}
					}
				}
			})
		}
		query := strings.ToLower(strings.TrimSpace(draft.Query))
		var rows []uikit.PermissionMatrixRow
		for _, g := range draft.Grants {
			if filtering && ((draft.OnlyGranted && !draft.GrantedSnapshot[g.ConnectionID]) || (query != "" && !strings.Contains(strings.ToLower(g.Name+" "+g.Endpoint), query))) {
				continue
			}
			rows = append(rows, uikit.PermissionMatrixRow{
				ID: g.ConnectionID, Name: g.Name, Protocol: g.Protocol, Endpoint: g.Endpoint, Warning: g.Warning.String(), Merged: len(g.Sources),
				SupportsFiles: g.SupportsFiles, SupportsSSH: g.SupportsSSH, AllowRead: g.AllowRead, AllowWrite: g.AllowWrite, AllowExec: g.AllowExec,
			})
		}
		empty := locales.T("messageNoMatchingConnections")
		if len(draft.Grants) == 0 {
			empty = locales.T("messageNoSavedConnectionsYet")
		}
		uikit.PermissionMatrix(c, rows, empty, a.motion(c), func(id, capability string, enabled bool) {
			for i := range draft.Grants {
				if draft.Grants[i].ConnectionID == id {
					draft.Grants[i].setPermission(capability, enabled)
					c.Invalidate()
					return
				}
			}
		})
		if execs > 0 {
			uikit.Banner(c, locales.Named("mcpCommandGrantWarning", "count", execs), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		} else {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				uikit.Icon(c, uikit.IconInfo, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneSecondary})
				uikit.Text(c, locales.T("messageSshFileAccessUsesSftpCommandExecutionCanReadAndWriteRemoteFiles"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0)
			})
		}
	})
}

func (a *app) mcpKeyDirsSection(c *ui.Context, draft *mcpKeyModalDraft) {
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		mcpKeySectionHeader(c, locales.T("messageLocalDirectories"), locales.T("messageLimitMcpTransfersToTheseLocalDirectoriesAndTheirSubdirectoriesFilePoliciesStill"), nil)
		uikit.Inset(c, uikit.InsetProps{Raised: true}).FillWidth().Padding(0).Clip().Children(func() {
			uikit.DirectoryListEditor(c.Key("up-dirs"), draft.UploadDirs, uikit.DirectoryListEditorProps{
				Title: locales.T("messageUploadSources"), Description: locales.T("messageLocalFilesCanBeReadFromTheseDirectoriesAndUploadedToTheRemote"),
				Icon: uikit.IconUpload, OnAdd: func() { a.pickMCPDirectory(true) },
				OnRemove: func(idx int) { draft.UploadDirs = slices.Delete(draft.UploadDirs, idx, idx+1) },
			})
			uikit.Divider(c)
			uikit.DirectoryListEditor(c.Key("down-dirs"), draft.DownloadDirs, uikit.DirectoryListEditorProps{
				Title: locales.T("messageDownloadDestinations"), Description: locales.T("messageRemoteFilesCanBeDownloadedToTheseDirectories"),
				Icon: uikit.IconDownload, OnAdd: func() { a.pickMCPDirectory(false) },
				OnRemove: func(idx int) { draft.DownloadDirs = slices.Delete(draft.DownloadDirs, idx, idx+1) },
			})
		})
	})
}

func mcpCopyableCode(c *ui.Context, label, value string) {
	if uikit.CodeBlock(c, label, value).Copy {
		mygo.Clipboard.WriteText(value)
	}
}

func (a *app) mcpCompactModalProps(c *ui.Context, title string) uikit.ModalProps {
	return uikit.ModalProps{Title: title, Compact: true, Width: theme.Current().Size.McpDialog, Motion: a.motion(c)}
}

func (a *app) mcpKeyConfirmModal(c *ui.Context) {
	if !a.mcp.keyConfirm.Open {
		return
	}
	dlg := &a.mcp.keyConfirm
	isRevoke := dlg.Action == "revoke"
	title, btnLabel, variant := fmt.Sprintf(locales.T("messageDisableKey"), dlg.Name), locales.T("messageDisableKey2"), uikit.ButtonPrimary
	if isRevoke {
		title, btnLabel, variant = fmt.Sprintf(locales.T("messageRevokeKey"), dlg.Name), locales.T("messageRevokeKey2"), uikit.ButtonDanger
	}
	props := a.mcpCompactModalProps(c, title)
	props.Controller, props.Disabled = &dlg.modal, a.mcpBusy()
	uikit.Modal(c.Key("mcp-key-confirm"), &dlg.Open, props, func(parts uikit.ModalParts) {
		p := uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}
		uikit.Text(c, locales.T("messageImmediatelyRejectSubsequentMcpRequestsUsingThisKey"), p)
		uikit.Text(c, locales.Named("mcpCancelQueuedTasks", "count", a.mcpQueuedTasks(dlg.KeyID)), p)
		uikit.Text(c, locales.T("messageRetainAuditHistoryAndTheKeyNameRecordedAtTheTime"), p)
		if isRevoke {
			uikit.Banner(c, locales.T("messageToSuspendAccessTemporarilyChooseDisableKeyPermanentRevocationCannotBeUndone"), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		modalActionRow(c, parts, locales.T("commonCancel"), btnLabel, uikit.ButtonProps{Variant: variant}, func() {
			state := "disabled"
			if isRevoke {
				state = "revoked"
			}
			a.setMCPBackendKeyState(dlg.KeyID, state, func(err error) {
				if err == nil {
					dlg.modal.Close()
				}
			})
		})
	})
}

func (a *app) mcpPolicyDeleteModal(c *ui.Context) {
	if !a.mcp.policyDelete.Open {
		return
	}
	dlg := &a.mcp.policyDelete
	busy := a.mcpBusy()
	props := a.mcpCompactModalProps(c, fmt.Sprintf(locales.T("messageDeletePolicy"), dlg.Name))
	props.Controller = &dlg.modal
	props.Disabled = busy
	uikit.Modal(c.Key("mcp-policy-delete"), &dlg.Open, props, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageAfterDeletionThisPolicyWillNoLongerBlockFutureOperationsThisCannotBe"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		modalActionRow(c, parts, locales.T("commonCancel"), locales.T("messageDeletePolicy2"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: busy}, func() {
			a.deleteMCPBackendPolicy(dlg.PolicyID)
		})
	})
}

func (a *app) mcpListenModal(c *ui.Context) {
	if !a.mcp.listenModalOpen {
		return
	}
	var host, hostError string
	uikit.Modal(c.Key("mcp-listen-modal"), &a.mcp.listenModalOpen, a.mcpCompactModalProps(c, locales.T("messageEditListenerConfiguration")), func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageOnlyLocalListeningIsSupportedSavingAlsoUpdatesTheClientConfiguration"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		uikit.FormRow(c, locales.T("messageListeningHost"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			input := uikit.Input(c, &a.mcp.hostDraft, uikit.InputProps{Label: locales.T("messageListeningHost"), Placeholder: "127.0.0.1", Mono: true, DeferStyle: true})
			host = strings.TrimSpace(a.mcp.hostDraft)
			address, err := url.Parse("http://" + net.JoinHostPort(host, "1"))
			switch {
			case host == "":
				hostError = locales.T("messageEnterAListeningHost")
			case err != nil || address.Hostname() != host:
				hostError = locales.T("messageEnterOnlyAnIpAddressOrHostnameWithoutASchemePathOrPort")
			case strings.Contains(host, ":") && net.ParseIP(host) == nil:
				hostError = locales.T("messageEnterAValidIpv6AddressOrAHostnameWithoutAPort")
			}
			uikit.StyleFormControl(input, hostError)
			if hostError != "" {
				uikit.FieldMessage(c, hostError, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
			}
			return input
		})
		uikit.FormRow(c, locales.T("messageListeningPort"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			return uikit.PortInput(c, &a.mcp.portDraft, uikit.InputProps{Label: locales.T("messageListeningPort"), Placeholder: "7801"})
		})
		portNum, err := strconv.Atoi(a.mcp.portDraft)
		valid := hostError == "" && err == nil && portNum >= 1 && portNum <= 65535
		modalActionRow(c, parts, locales.T("commonCancel"), locales.T("messageSaveConfiguration"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !valid}, func() {
			a.mcp.host, a.mcp.port = host, a.mcp.portDraft
			a.configureMCPBackend()
			parts.RequestDismiss()
		})
	})
}

func (a *app) mcpRetentionModal(c *ui.Context) {
	if !a.mcp.retentionOpen {
		return
	}
	busy := a.mcpBusy()
	props := a.mcpCompactModalProps(c, locales.T("messageAuditRetention"))
	props.Disabled = busy
	uikit.Modal(c.Key("mcp-retention-modal"), &a.mcp.retentionOpen, props, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageCleanupRemovesFinishedOperationsAndTheirPerFileDetailsActiveTasksUnverifiedStates"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, locales.T("messageRetentionPeriod"), uikit.TextProps{Style: uikit.TextSmall})
			prev := a.mcp.retentionDays
			uikit.FilterChip(c, locales.T("messageKeepTheLast"), &a.mcp.retentionDays, []uikit.Option[string]{
				{Value: "7", Label: locales.T("messageDays")}, {Value: "30", Label: locales.T("messageDays2")}, {Value: "90", Label: locales.T("messageDays3")},
			}, uikit.FilterChipProps{Motion: a.motion(c), Key: "ret-days"}).Disabled(busy)
			if prev != a.mcp.retentionDays {
				a.configureMCPBackend()
			}
		})
		modalActionRow(c, parts, locales.T("commonClose"), locales.T("messageCleanUpRecords"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: busy}, func() {
			if a.mcpBusy() {
				return
			}
			a.pruneMCPBackend(func() { a.mcp.retentionOpen = false })
		})
	})
}

func (a *app) mcpClientConfigModal(c *ui.Context) {
	if !a.mcp.configModalOpen {
		return
	}
	cfg := a.mcpClientConfigJSON()
	uikit.Modal(c.Key("mcp-client-cfg-modal"), &a.mcp.configModalOpen, a.mcpCompactModalProps(c, locales.T("messageClientConfiguration")), func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageConfigurationCopiedReplaceYourSecretKeyWithYourSavedKey"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		mcpCopyableCode(c.Key("client-config"), locales.T("messageConfigurationContent"), cfg)
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			if uikit.Button(c, locales.T("messageDone2"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
				parts.Close()
			}
		})
	})
}

func (a *app) hasMCPApprovalModal() bool {
	if a.mcpCtrl != nil && a.mcpCtrl.Approvals().Len() > 0 {
		return true
	}
	return len(a.mcp.pendingApprovals) > 0
}

func (a *app) pendingMCPApprovals() []mcpctrl.PendingApproval {
	if a.mcpCtrl != nil {
		pending := a.mcpCtrl.Approvals().PendingApprovals()
		a.mcp.pendingApprovals = pending
		return pending
	}
	return a.mcp.pendingApprovals
}

func (a *app) approveMCPApproval(id string) {
	if a.mcpCtrl != nil {
		a.mcpCtrl.Approvals().Approve(id)
		a.mcp.pendingApprovals = a.mcpCtrl.Approvals().PendingApprovals()
		return
	}
	a.mcp.pendingApprovals = slices.DeleteFunc(a.mcp.pendingApprovals, func(item mcpctrl.PendingApproval) bool {
		return item.ID == id
	})
}

func (a *app) denyMCPApproval(id string) {
	if a.mcpCtrl != nil {
		a.mcpCtrl.Approvals().Deny(id, "")
		a.mcp.pendingApprovals = a.mcpCtrl.Approvals().PendingApprovals()
		return
	}
	a.mcp.pendingApprovals = slices.DeleteFunc(a.mcp.pendingApprovals, func(item mcpctrl.PendingApproval) bool {
		return item.ID == id
	})
}

func (a *app) mcpApprovalDialog(c *ui.Context) {
	pending := a.pendingMCPApprovals()
	if len(pending) == 0 {
		return
	}
	req := pending[0]
	open := true
	subtitle := req.Connection.Name
	if req.KeyName != "" && subtitle != "" {
		subtitle = req.KeyName + " · " + subtitle
	} else if req.KeyName != "" {
		subtitle = req.KeyName
	}
	endpoint := ""
	if req.Connection.Host != "" {
		hostPort := req.Connection.Host
		if req.Connection.Port > 0 {
			hostPort = net.JoinHostPort(req.Connection.Host, strconv.Itoa(req.Connection.Port))
		}
		if req.Connection.User != "" {
			endpoint = req.Connection.User + "@" + hostPort
		} else {
			endpoint = hostPort
		}
	}
	approved, denied := false, false
	props := a.mcpCompactModalProps(c, locales.T("messageCommandExecution"))
	props.Controller = &a.mcp.approvalModal
	props.Subtitle = subtitle
	props.Icon = uikit.IconSVG(uikit.IconShield)
	result := uikit.Modal(c.Key("mcp-approval-modal").Key(req.ID), &open, props, func(parts uikit.ModalParts) {
		if endpoint != "" {
			uikit.Text(c, endpoint, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary, Mono: true}).SingleLine().Ellipsis("…")
		}
		mcpCopyableCode(c.Key("mcp-approval-command"), locales.T("messageOriginalCommand"), req.Command)
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			if uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).Clicked() {
				denied = true
				parts.Close()
			}
			if uikit.Button(c, locales.T("messageExecute"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
				approved = true
				parts.Close()
			}
		})
	})
	switch {
	case approved || result.Submit:
		a.approveMCPApproval(req.ID)
	case denied || result.Dismissed || !open:
		a.denyMCPApproval(req.ID)
	}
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
