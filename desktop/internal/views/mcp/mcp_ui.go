package mcpview

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

var (
	moreIcon  = uikit.IconSVG(uikit.IconMore)
	closeIcon = uikit.IconSVG(uikit.IconClose)
	botIcon   = uikit.IconSVG(uikit.IconBot)
)

func mcpPageSlice[T any](items []T, page *int, size int) []T {
	n := len(items)
	*page = min(max(*page, 1), max(1, (n+size-1)/size))
	off := (*page - 1) * size
	return items[min(off, n):min(off+size, n)]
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

// Render builds the MCP management page and its active tab.
func (v *View) Render(c *ui.Context) {
	t := v.theme()
	ui.Column(c).Key("mcp-page").Fill().Gap(8).Children(func() {
		uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-header-card").FillWidth().Shrink(0).Children(func() {
			v.serviceBarRow(c)
			v.tabBarRow(c)
		})
		if !v.state.running {
			res := uikit.Banner(c, locales.Named("mcpStoppedTransferNotice", "count", v.pausedTasks()), uikit.BannerProps{
				Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconInfo), Actions: []string{locales.T("messageViewRelatedTasks")},
			})
			if res.ActionIndex == 0 {
				v.state.activeTab = int(TabAudit)
				if opID := v.firstPausedOperationID(); opID != "" {
					v.state.selectedAuditID, v.state.auditDrawerOpen = opID, true
				}
			}
		}
		if Tab(v.state.activeTab) == TabSessions {
			v.agentSessionsTab(c)
			return
		}
		workspace := ui.Row(c).Key("mcp-workspace").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch)
		target := float32(0)
		if Tab(v.state.activeTab) == TabAudit && v.state.auditDrawerOpen {
			target = 1
		}
		initialized := ui.Local(workspace, "audit-drawer-initialized", func() bool { return false })
		if !*initialized {
			workspace.Jump("audit-drawer-open", 0)
			*initialized = true
		}
		shown := workspace.AnimateTo("audit-drawer-open", target, v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}))
		if v.reduceMotion(c) {
			shown = workspace.Jump("audit-drawer-open", target)
		}
		workspace.Children(func() {
			uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-main-card").Grow(1).MinWidth(0).FillHeight().Children(func() {
				switch Tab(v.state.activeTab) {
				case TabKeys:
					v.keysTab(c)
				case TabPolicies:
					v.policiesTab(c)
				case TabApprovals:
					v.approvalsTab(c)
				default:
					v.auditTab(c)
				}
			})
			if target != 0 || shown > 0 {
				windowWidth, _ := c.Size()
				minWidth := t.Size.McpDrawerMinWidth
				maxWidth := max(minWidth, windowWidth-t.Size.Rail-24-t.Size.McpMainMinWidth)
				v.state.auditDrawerWidth = min(max(v.state.auditDrawerWidth, minWidth), maxWidth)
				if target == 1 && workspace.Settled("audit-drawer-open") {
					divider := uikit.DrawerDivider(c, "mcp-audit-resize", locales.T("messageResizeAuditDetails"), v.state.auditDrawerWidth)
					if uikit.ResizeGutter(c, divider, &v.state.auditDrawerWidth, minWidth, maxWidth, true) {
						c.Invalidate()
					}
				}
				ui.Box(c).Key("mcp-audit-drawer-viewport").Width(v.state.auditDrawerWidth * shown).
					MarginStart(8 * shown).Shrink(0).FillHeight().Clip().Children(func() {
					if target == 1 {
						transition := ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{}}
						uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-audit-drawer").Width(v.state.auditDrawerWidth).Shrink(0).FillHeight().
							Transition(transition).Children(func() { v.auditDrawer(c) })
					}
				})
			}
		})
	})
}

func (v *View) serviceBarRow(c *ui.Context) {
	t := v.theme()
	ui.Row(c).Key("mcp-service-bar").FillWidth().Shrink(0).Padding(10, 16).
		BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).
		AlignItems(ui.Center).Gap(14).Wrap().Children(func() {
		running := v.state.running
		if uikit.Switch(c, &running, uikit.ToggleProps{Label: locales.T("messageEnableMcpService"), Motion: v.motion(c)}).Changed() {
			v.ToggleService()
		}
		uikit.Text(c, locales.T("messageMcpService"), uikit.TextProps{Style: uikit.TextBodyStrong})
		statusText, statusTone := locales.T("messageRunning"), uikit.ToneSuccess
		if !v.state.running {
			statusText, statusTone = locales.T("messageOff"), uikit.ToneNeutral
		}
		uikit.Badge(c, statusText, uikit.BadgeProps{Tone: statusTone, Dot: true, Size: uikit.SizeMd})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			uikit.Text(c, locales.T("messageListeningAddress"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
			addr := v.listenAddress()
			if uikit.CopyField(c, addr, uikit.CopyFieldProps{Key: "mcp-listen-addr", Label: locales.T("messageCopyListeningAddress")}).Copied {
				v.copyText("http://" + addr + "/mcp")
			}
		})
		activeKeys, enabledPolicies := v.state.enabledCounts()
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
		uptime := "—"
		if v.state.running {
			uptime = time.Since(v.state.started).Round(time.Second).String()
		}
		statPair(locales.T("messageUptime"), uptime, false)
		statPair(locales.T("messageEnableKey"), strconv.Itoa(activeKeys), false)
		statPair(locales.T("messageEnablePolicy"), strconv.Itoa(enabledPolicies), false)
		statPair(locales.T("messageCallsToday"), strconv.Itoa(v.state.todayCalls), false)
		statPair(locales.T("messageBlockedToday"), strconv.Itoa(v.state.todayIntercepts), v.state.todayIntercepts > 0)
		ui.Spacer(c)
		ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
			if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{Key: "mcp-copy-config", Label: locales.T("messageCopyClientConfiguration")}).Clicked() {
				v.copyText(v.clientConfigJSON())
				v.state.configModalOpen = true
			}
			if uikit.IconButton(c, uikit.IconEdit, uikit.IconButtonProps{Key: "mcp-edit-listen", Label: locales.T("messageEditListenerConfiguration")}).Clicked() {
				v.state.hostDraft, v.state.portDraft, v.state.listenModalOpen = v.state.host, v.state.port, true
				v.state.listenError = locales.Text{}
			}
		})
	})
}

func (v *View) tabBarRow(c *ui.Context) {
	agentCount, _, _ := v.ActiveAgentCounts()
	auditCount := v.state.auditTotal
	pendingCount := len(v.state.pendingApprovals)
	activeKeys, enabledPolicies := v.state.enabledCounts()
	ui.Row(c).Key("mcp-tab-bar").FillWidth().Shrink(0).Padding(8, 14).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
		uikit.Segmented(c, &v.state.activeTab, []uikit.SegItem{
			{Label: locales.T("messageAccessKeys"), Icon: uikit.IconKey, Count: &activeKeys},
			{Label: locales.T("messageInterceptionPolicies"), Icon: uikit.IconShield, Count: &enabledPolicies},
			{Label: locales.T("messageAuditLog"), Icon: uikit.IconDocument, Count: &auditCount},
			{Label: locales.T("trayAgentSessions"), Icon: uikit.IconBot, Count: &agentCount},
			{Label: locales.T("mcpQueue"), Icon: uikit.IconShield, IconTone: uikit.ToneWarning, Count: &pendingCount},
		}, uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("messageMcpTabs"), CountMax: 99})
		ui.Spacer(c)
		switch Tab(v.state.activeTab) {
		case TabKeys:
			if uikit.Button(c, locales.T("messageNewKey"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Icon: uikit.IconPlus}).Clicked() {
				v.OpenNewKeyModal()
			}
		case TabPolicies:
			if uikit.Button(c, locales.T("mcpDryRun"), uikit.ButtonProps{Size: uikit.SizeSm}).Clicked() {
				v.openProbe()
			}
			if uikit.Button(c, locales.T("messageNewPolicy"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Icon: uikit.IconPlus}).Clicked() {
				v.OpenNewPolicyModal()
			}
		case TabAudit:
			if uikit.Button(c, locales.Named("mcpRetentionAction", "days", v.state.retentionDays), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Clicked() {
				v.state.retentionOpen = true
			}
			if uikit.IconButton(c, uikit.IconRefresh, uikit.IconButtonProps{Key: "audit-refresh", Label: locales.T("messageRefreshAuditLog"), Size: uikit.SizeSm}).Clicked() {
				v.Refresh()
			}
		case TabSessions:
			if v.agentIdleCount() > 0 && uikit.Button(c, locales.T("agentSessionsClearIdle"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Icon: uikit.IconTrash}).Clicked() {
				v.clearIdleAgentSessions()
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

func (v *View) keysTab(c *ui.Context) {
	t := v.theme()
	ordered := slices.Clone(v.state.keys)
	slices.SortStableFunc(ordered, func(l, r mcpSecretKey) int {
		if (l.State == "revoked") != (r.State == "revoked") {
			if l.State == "revoked" {
				return 1
			}
			return -1
		}
		return 0
	})
	pageItems := mcpPageSlice(ordered, &v.state.keyPage, 20)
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
				}).Action.OnClick(v.OpenNewKeyModal)
			}
		}
		uikit.TableViewport(c, &v.state.keysScroll, props, func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for _, keyItem := range pageItems {
					revoked := keyItem.State == "revoked"
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: keyItem.ID, Label: keyItem.Name, Table: true, PaddingY: 10,
						Selected: v.state.selectedKeyID == keyItem.ID, Focused: true,
					})
					row.OnClick(func() { v.state.selectedKeyID = keyItem.ID })
					var menuEntries []uikit.MenuEntry
					if !revoked {
						toggleLabel := locales.T("messageDisableKey2")
						if keyItem.State == "disabled" {
							toggleLabel = locales.T("messageEnableKey")
						}
						menuEntries = []uikit.MenuEntry{
							{ID: "edit", Label: locales.T("messageEditKey"), Icon: uikit.IconEdit, OnChoose: func() { v.OpenEditKeyModal(keyItem.ID) }},
							{ID: "toggle", Label: toggleLabel, Icon: uikit.IconPause, OnChoose: func() {
								if keyItem.State == "disabled" {
									v.setKeyState(keyItem.ID, "active", nil)
								} else {
									v.state.keyConfirm = mcpKeyConfirmDialog{Open: true, KeyID: keyItem.ID, Name: keyItem.Name, Action: "disable"}
								}
							}},
							{ID: "sep", Separator: true},
							{ID: "revoke", Label: locales.T("messageRevokeKey2"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() {
								v.state.keyConfirm = mcpKeyConfirmDialog{Open: true, KeyID: keyItem.ID, Name: keyItem.Name, Action: "revoke"}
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
									uikit.RowMenuOn(c, row, more, menuEntries, v.motion(c))
								}
							})
						})
					})
				}
			})
		})
		uikit.Pagination(c, &v.state.keyPage, uikit.PaginationProps{Total: len(ordered), PageSize: 20, Summary: locales.Named("mcpKeysCount", "count", len(ordered))})
	})
}

func (v *View) policiesTab(c *ui.Context) {
	t := v.theme()
	connectionIDs := mcpadmin.ConnectionFilterIDs(v.connections(), v.state.policyConnFilter)
	totalAll, totalSSH, totalFiles := len(v.state.policies), 0, 0
	var filtered []mcpPolicy
	for _, p := range v.state.policies {
		if p.Category == "ssh" {
			totalSSH++
		} else {
			totalFiles++
		}
		if (v.state.policyCategorySeg == 1 && p.Category != "ssh") ||
			(v.state.policyCategorySeg == 2 && p.Category != "files") ||
			(v.state.policyStateFilter == "enabled" && !p.Enabled) ||
			(v.state.policyStateFilter == "disabled" && p.Enabled) ||
			(len(connectionIDs) > 0 && !slices.ContainsFunc(p.Connections, func(id string) bool { return slices.Contains(connectionIDs, id) })) ||
			(v.state.policyKeyFilter != "all" && !p.AllKeys && !slices.Contains(p.KeyIDs, v.state.policyKeyFilter)) {
			continue
		}
		filtered = append(filtered, p)
	}
	pageItems := mcpPageSlice(filtered, &v.state.policyPage, 20)
	columns := mcpPolicyColumns(t)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		props := uikit.TableViewportProps{
			Label: locales.T("messageInterceptionPolicies"), MinWidth: t.Size.McpTableMinWidth, PaddingY: 8,
			Header: func() {
				uikit.TableToolbar(c).Children(func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						uikit.Segmented(c, &v.state.policyCategorySeg, []uikit.SegItem{
							{Label: locales.T("messageAll"), Count: &totalAll},
							{Label: locales.T("messageCommandPolicy"), Count: &totalSSH},
							{Label: locales.T("messageFilePolicy"), Count: &totalFiles},
						}, uikit.SegmentedProps{Motion: v.motion(c), Size: uikit.SizeSm, Label: locales.T("messageFilterPolicyCategories")})
						uikit.FilterChip(c, locales.T("messageApplicableConnections"), &v.state.policyConnFilter, v.connectionOptions(-1, true), uikit.FilterChipProps{Motion: v.motion(c), Key: "pol-conn-filter"})
						uikit.FilterChip(c, locales.T("messageApplicableKeys"), &v.state.policyKeyFilter, v.keyOptions(true), uikit.FilterChipProps{Motion: v.motion(c), Key: "pol-key-filter"})
						uikit.FilterChip(c, locales.T("messageStatus"), &v.state.policyStateFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "enabled", Label: locales.T("messageEnabled")}, {Value: "disabled", Label: locales.T("messageDisabled")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: "pol-state-filter"})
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
				}).Action.OnClick(v.OpenNewPolicyModal)
			}
		case len(filtered) == 0:
			props.Empty = func() {
				uikit.EmptyState(c, uikit.EmptyProps{
					IconName: uikit.IconShield, Title: locales.T("messageNoMatchingResults"),
					Detail: locales.T("messageNoInterceptionPoliciesMatchTheCurrentFilters"), Action: locales.T("messageResetFilters"),
				}).Action.OnClick(func() {
					v.state.policyCategorySeg, v.state.policyConnFilter, v.state.policyKeyFilter, v.state.policyStateFilter = 0, "all", "all", "all"
				})
			}
		}
		uikit.TableViewport(c, &v.state.policiesScroll, props, func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for _, pol := range pageItems {
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: pol.ID, Label: pol.Name, Table: true, PaddingY: 10,
						Selected: v.state.selectedPolicyID == pol.ID, Focused: true,
					})
					row.OnClick(func() { v.state.selectedPolicyID = pol.ID })
					toggleLabel := locales.T("messageDisablePolicy")
					if !pol.Enabled {
						toggleLabel = locales.T("messageEnablePolicy")
					}
					entries := []uikit.MenuEntry{
						{ID: "edit", Label: locales.T("messageEditPolicy"), Icon: uikit.IconEdit, OnChoose: func() {
							v.state.selectedPolicyID, v.state.policyModalOpen = pol.ID, true
							v.loadPolicyIntoDraft(&pol)
						}},
						{ID: "toggle", Label: toggleLabel, Icon: uikit.IconPause, OnChoose: func() { v.togglePolicy(pol.ID) }},
						{ID: "audit", Label: locales.T("messageViewMatchingAuditRecords"), Icon: uikit.IconDocument, OnChoose: func() {
							v.state.activeTab, v.state.auditResultFilter, v.state.auditPolicyID, v.state.auditPage = int(TabAudit), "policy", pol.ID, 1
							v.state.auditApprovalFilter = "all"
							v.state.auditKeyFilter, v.state.auditConnFilter, v.state.auditTypeFilter = "all", "all", "all"
						}},
						{ID: "sep", Separator: true},
						{ID: "delete", Label: locales.T("messageDeletePolicy2"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() {
							v.state.policyDelete = mcpPolicyDeleteDialog{Open: true, PolicyID: pol.ID, Name: pol.Name}
						}},
					}
					row.Children(func() {
						uikit.TableCell(c, columns[0]).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								label, tone := policyEffect(pol.Effect)
								uikit.Badge(c, label, uikit.BadgeProps{Tone: tone})
								uikit.Text(c, pol.Name, uikit.TextProps{Style: uikit.TextBodyStrong}).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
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
								if uikit.RowMenuOn(c, row, more, entries, v.motion(c)) {
									v.state.selectedPolicyID = pol.ID
								}
							})
						})
					})
				}
			})
		})
		uikit.Pagination(c, &v.state.policyPage, uikit.PaginationProps{Total: len(filtered), PageSize: 20, Summary: locales.Named("mcpPoliciesCount", "count", len(filtered))})
	})
}

func (v *View) auditTab(c *ui.Context) {
	t := v.theme()
	filtered, columns := v.state.audits, mcpAuditColumns(t)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		props := uikit.TableViewportProps{
			Label: locales.T("messageAuditLog"), MinWidth: t.Size.McpTableMinWidth, PaddingY: 6,
			Header: func() {
				uikit.TableToolbar(c).Children(func() {
					ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
						uikit.FilterChip(c, locales.T("messageAccessKeys"), &v.state.auditKeyFilter, v.keyOptions(true), uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-key-filter"})
						uikit.FilterChip(c, locales.T("messageTargetConnection"), &v.state.auditConnFilter, v.connectionOptions(-1, true), uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-conn-filter"})
						uikit.FilterChip(c, locales.T("messageActionType"), &v.state.auditTypeFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "ssh_exec", Label: mcpActionName("ssh_exec")},
							{Value: "files_list", Label: mcpActionName("files_list")}, {Value: "files_stat", Label: mcpActionName("files_stat")},
							{Value: "files_read", Label: mcpActionName("files_read")}, {Value: "files_write", Label: mcpActionName("files_write")},
							{Value: "files_upload", Label: mcpActionName("files_upload")}, {Value: "files_download", Label: mcpActionName("files_download")},
							{Value: "policy.", Label: locales.T("messagePolicyManagement")}, {Value: "mcp.", Label: locales.T("messageProtocolRequest")},
							{Value: "authentication", Label: locales.T("messageAuthenticationFailed")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-type-filter"})
						beforeTime := v.state.auditTimeFilter
						uikit.FilterChip(c, locales.T("messageTime"), &v.state.auditTimeFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "today", Label: locales.T("messageToday2")},
							{Value: "7d", Label: locales.T("messageLastDays")}, {Value: "30d", Label: locales.T("messageLastDays2")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-time-filter"})
						results := []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")}, {Value: "intercepted", Label: locales.T("messageBlockedByPolicy")},
							{Value: "denied", Label: locales.T("messagePermissionDeniedAuthenticationFailed")}, {Value: "done", Label: locales.T("messageCompleted")},
							{Value: "failed", Label: locales.T("messageFailed")},
						}
						if v.state.auditPolicyID != "" {
							results = append(results, uikit.Option[string]{Value: "policy", Label: locales.T("messageMatchedInterceptionPolicies")})
						}
						uikit.FilterChip(c, locales.T("messageResult"), &v.state.auditResultFilter, results, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-res-filter"})
						options := []uikit.Option[string]{{Value: "all", Label: locales.T("messageAll")}}
						for _, id := range []string{"pending", "approved", "denied", "timed_out", "cancelled"} {
							label, _ := approvalLabel(id)
							options = append(options, uikit.Option[string]{Value: id, Label: label})
						}
						beforeApproval := v.state.auditApprovalFilter
						uikit.FilterChip(c, locales.T("mcpApprovalFilter"), &v.state.auditApprovalFilter, options, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-approval-filter"})
						if beforeTime != v.state.auditTimeFilter || beforeApproval != v.state.auditApprovalFilter {
							v.state.auditPage = 1
						}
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
					v.state.auditKeyFilter, v.state.auditConnFilter, v.state.auditTypeFilter, v.state.auditResultFilter = "all", "all", "all", "all"
					v.state.auditTimeFilter, v.state.auditApprovalFilter, v.state.auditPage = "all", "all", 1
				})
			}
		}
		uikit.TableViewport(c, &v.state.auditScroll, props, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, item := range filtered {
					keyName := AuditKeyName(item.KeyName)
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: item.ID, Label: keyName + " " + item.ActionType, Table: true, PaddingY: 8,
						Selected: v.state.selectedAuditID == item.ID && v.state.auditDrawerOpen, Focused: true,
					})
					row.OnClick(func() { v.state.selectedAuditID, v.state.auditDrawerOpen = item.ID, true })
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
						uikit.TableCell(c, columns[5]).AlignItems(ui.Start).Children(func() {
							auditStatus(c, item)
							if item.Approval != "" && !item.Waiting {
								label, tone := approvalLabel(item.Approval)
								uikit.Text(c, label, uikit.TextProps{Style: uikit.TextCaption, Tone: tone}).SingleLine()
							}
						})
						uikit.TableCell(c, columns[6]).Children(func() {
							rowText(c, item.Duration, uikit.TextProps{Style: uikit.TextNumeric, Tone: uikit.ToneSecondary})
						})
					})
				}
			})
		})
		uikit.Pagination(c, &v.state.auditPage, uikit.PaginationProps{Total: v.state.auditFiltered, PageSize: mcpadmin.AuditPageSize, Summary: locales.Named("mcpAuditsCount", "count", v.state.auditFiltered)})
	})
}

// ---------- Policy, Key & Audit Dialogs ----------

func policyEffect(effect string) (string, uikit.Tone) {
	switch effect {
	case "allow":
		return locales.T("mcpPolicyAllow"), uikit.ToneSuccess
	case "ask":
		return locales.T("mcpPolicyAsk"), uikit.ToneWarning
	default:
		return locales.T("mcpPolicyDeny"), uikit.ToneDanger
	}
}

func (v *View) loadPolicyIntoDraft(pol *mcpPolicy) {
	if pol == nil {
		return
	}
	catSeg := 1
	if pol.Category == "ssh" {
		catSeg = 0
	}
	connections, keys := slices.Clone(pol.Connections), slices.Clone(pol.KeyIDs)
	for _, c := range v.connections() {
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
	v.state.policyDraft = mcpPolicyDraft{
		EditingID: pol.ID, Version: pol.Version, Name: pol.Name, Description: pol.Description, Enabled: pol.Enabled,
		Effect:      pol.Effect,
		CategorySeg: catSeg, Connections: connections, SelectedKeys: keys, FileRules: fileRules, CmdRules: cmdRules,
	}
}

// OpenNewPolicyModal defaults to the existing blocking behavior.
func (v *View) OpenNewPolicyModal() {
	v.state.selectedPolicyID, v.state.policyModalOpen = "", true
	v.state.policyDraft = mcpPolicyDraft{
		Version: 1, Enabled: true, Effect: "deny", Connections: []string{}, SelectedKeys: []string{},
		FileRules: []mcpFileRule{{Side: "remote", Kind: "dir", Path: "/etc/nginx/ssl", IncludeSubdir: true, DeniedActions: map[string]bool{"read": true, "write": true, "delete": true}}},
		CmdRules:  []mcpCommandRule{{Mode: "command", Pattern: "rm -rf /"}},
	}
}

func (v *View) policyModal(c *ui.Context) {
	if !v.state.policyModalOpen {
		return
	}
	t := v.theme()
	draft := &v.state.policyDraft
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
	dialog := uikit.Modal(c.Key("mcp-policy-modal"), &v.state.policyModalOpen, uikit.ModalProps{
		Controller: &draft.modal, Disabled: v.Busy(), Title: title, Subtitle: idBadge, Icon: uikit.IconSVG(uikit.IconShield),
		Width: t.Size.McpPolicyModal, CloseLabel: locales.T("messageClosePolicyWindow"), Motion: v.motion(c),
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
				saveRequested = uikit.Button(c, locales.T("messageSavePolicy"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: ruleInvalid || v.Busy()}).Clicked()
			})
		},
	}, func(parts uikit.ModalParts) {
		modalScrollBody(c, t, parts, "mcp-policy-form-scroll", &draft.Scroll, locales.T("messagePolicyFormScrollbar"), func() {
			ui.Column(c).FillWidth().Padding(12, 24).Gap(14).Children(func() { v.policyFields(c) })
		})
	})
	if (saveRequested || dialog.Submit) && !ruleInvalid {
		v.savePolicy()
	}
}

func (v *View) policyFields(c *ui.Context) {
	t := v.theme()
	draft := &v.state.policyDraft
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
		uikit.FormRow(c, locales.T("messagePolicyName"), uikit.FormRowProps{}, func() ui.Element {
			var name ui.Element
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				name = uikit.Input(c, &draft.Name, uikit.InputProps{
					Label: locales.T("messagePolicyName"), Placeholder: locales.T("messageForExampleProductionConfigurationProtection"), Error: draft.NameError.String(), Handle: &draft.NameHandle,
				}).Grow(1)
				uikit.Text(c, locales.T("messageEnable"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
				uikit.Switch(c, &draft.Enabled, uikit.ToggleProps{Label: locales.T("messageEnableThisPolicy"), Motion: v.motion(c)})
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
					uikit.SegmentedProps{Motion: v.motion(c), Size: uikit.SizeSm, Label: locales.T("messagePolicyCategory")})
				if prev != draft.CategorySeg {
					draft.Connections = []string{}
				}
				uikit.Text(c, locales.T("messageOnlyConnectionsSupportedByThisCategoryAreShown"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
			})
			return category
		})
		uikit.FormRow(c, locales.T("mcpPolicyEffect"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			effects := []string{"allow", "ask", "deny"}
			index := slices.Index(effects, draft.Effect)
			if index < 0 {
				index = 2
			}
			choice := uikit.Segmented(c.Key("policy-effect"), &index, uikit.SegmentItems([]string{locales.T("mcpPolicyAllow"), locales.T("mcpPolicyAsk"), locales.T("mcpPolicyDeny")}), uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("mcpPolicyEffect")})
			draft.Effect = effects[index]
			return choice
		})
		hint := locales.T("mcpDenyHint")
		switch draft.Effect {
		case "allow":
			hint = locales.T("mcpAllowHint")
		case "ask":
			hint = locales.T("mcpApprovalHint")
		}
		uikit.Text(c, hint, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
		uikit.FormRow(c, locales.T("messageApplicableConnections"), uikit.FormRowProps{}, func() ui.Element {
			candidates := v.connectionOptions(draft.CategorySeg, false)
			for _, conn := range v.connections() {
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
			for _, k := range v.state.keys {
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
				uikit.Inset(c, uikit.InsetProps{Raised: true}).Key(idx).FillWidth().Gap(8).Children(func() {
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
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: fmt.Sprintf("side-%d", idx)})
						uikit.FilterChip(c, locales.T("messageType"), &rule.Kind, []uikit.Option[string]{
							{Value: "dir", Label: locales.T("messageDirectories")}, {Value: "file", Label: locales.T("messageFile")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: fmt.Sprintf("kind-%d", idx)})
						uikit.Input(c.Key(fmt.Sprintf("path-%d", idx)), &rule.Path, uikit.InputProps{Mono: true, Label: locales.T("messageProtectedPath"), Placeholder: "/var/www/shop/public/config"}).Grow(1)
						if rule.Kind == "dir" {
							uikit.Checkbox(c.Key(fmt.Sprintf("sub-%d", idx)), &rule.IncludeSubdir, locales.T("messageIncludeSubdirectories"), uikit.CheckProps{Motion: v.motion(c)})
						}
					})
					_, tone := policyEffect(draft.Effect)
					uikit.PolicyActionMatrix(c.Key(fmt.Sprintf("act-%d", idx)), rule.DeniedActions, actions, tone, func(id string, checked bool) {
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
			uikit.Inset(c, uikit.InsetProps{Raised: true}).Key(idx).FillWidth().Gap(4).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					uikit.Select(c.Key(fmt.Sprintf("cmode-%d", idx)), &cmdRule.Mode, []uikit.Option[string]{
						{Value: "command", Label: locales.T("messageCommandMatch")}, {Value: "exact", Label: locales.T("messageExactMatch")},
						{Value: "regex", Label: locales.T("messageRegularExpression")}, {Value: "contains", Label: locales.T("messageSubstringMatch")},
					}, uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageMatchMode")}).Width(t.Size.McpRuleModeWidth).Shrink(0)
					uikit.Input(c.Key(fmt.Sprintf("cpat-%d", idx)), &cmdRule.Pattern, uikit.InputProps{Mono: true, Label: locales.T("messageMatchPattern"), Placeholder: "rm -rf /", Error: ruleErr, ErrorAbove: true}).Grow(1)
					label, tone := policyEffect(draft.Effect)
					uikit.Badge(c, label, uikit.BadgeProps{Tone: tone})
					if len(draft.CmdRules) > 1 && uikit.Button(c.Key("del-c"), locales.T("commonDelete"), uikit.ButtonProps{Variant: uikit.ButtonDangerPlain, Size: uikit.SizeSm}).Clicked() {
						remove = idx
					}
				})
				if cmdRule.Mode == "contains" {
					uikit.FieldMessage(c, locales.T("messageSubstringMatchingAlsoMatchesRmInWordsSuchAsFormatCommandMatchingIs"), uikit.FieldMessageProps{Tone: uikit.ToneWarning})
				}
				if cmdRule.Mode == "command" {
					uikit.Checkbox(c.Key(fmt.Sprintf("cicase-%d", idx)), &cmdRule.IgnoreCase, locales.T("messageIgnoreCaseInArguments"), uikit.CheckProps{Motion: v.motion(c)})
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

func (v *View) currentAudit() *mcpAuditItem {
	if v.state.detail != nil && v.state.detail.ID == v.state.selectedAuditID {
		return v.state.detail
	}
	for i := range v.state.audits {
		if v.state.audits[i].ID == v.state.selectedAuditID {
			return &v.state.audits[i]
		}
	}
	if v.state.selectedAuditID == "" && len(v.state.audits) > 0 {
		return &v.state.audits[0]
	}
	return nil
}

func (v *View) auditDrawer(c *ui.Context) {
	item := v.currentAudit()
	if item == nil {
		return
	}
	t := v.theme()
	snapshotHeader := func(title, detail string) {
		uikit.Divider(c, uikit.DividerProps{})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong})
			ui.Spacer(c)
			uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary})
		})
	}
	panel := uikit.SidePanel(c, uikit.SidePanelProps{
		Title: locales.T("messageOperationDetails"), Width: v.state.auditDrawerWidth, Scroll: &v.state.drawerScroll, ContentPaddingX: 14,
		Header: func() bool {
			closed := false
			ui.Row(c).FillWidth().Height(t.Size.PanelHeader).Padding(0, 14).
				BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).
				AlignItems(ui.Center).Gap(8).Children(func() {
				uikit.Text(c, locales.T("messageOperationDetails"), uikit.TextProps{Style: uikit.TextHeadline})
				if uikit.CopyField(c, item.ID, uikit.CopyFieldProps{Key: "copy-op-id", Label: locales.T("messageCopyOperationId")}).Copied {
					v.copyText(item.ID)
				}
				auditStatus(c, *item)
				ui.Spacer(c)
				if view := v.agentViewFor(item.KeyID, item.ConnectionID); view != nil {
					if uikit.IconButton(c, uikit.IconBot, uikit.IconButtonProps{Key: "view-agent-session", Label: locales.T("agentSessionView"), Size: uikit.SizeSm}).Clicked() {
						v.RevealSession(view.id)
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
					uikit.Text(c, AuditKeyName(item.KeyName), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
				}},
				{Key: locales.T("messageKeyId"), Value: item.KeyID, ValueMono: true},
				{Key: locales.T("messageStarted"), Value: item.StartTime},
				{Key: locales.T("messageFinished"), Value: item.EndTime},
				{Key: locales.T("messageActionType"), Value: item.ActionType},
				{Key: locales.T("messageResult"), Render: func() { auditStatus(c, *item) }},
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
				v.copyableCode(c.Key("command-source"), locales.T("messageOriginalCommand"), item.CommandText)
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
				v.copyableCode(c.Key("audit-request"), locales.T("messageRequestData"), item.RequestJSON)
				if item.IsCommand && item.ResponseSaved && !item.ResponseTruncated {
					ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
						uikit.Segmented(c, &v.state.auditResponseTab, uikit.SegmentItems([]string{locales.T("messageOutput"), "JSON"}),
							uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("messageResponseView"), Size: uikit.SizeSm})
					})
				}
				if item.ResponseTruncated {
					uikit.Banner(c, locales.T("messageTheResponseExceededTheAuditCollectionLimitAndItsBodyWasNotSaved"), uikit.BannerProps{Tone: uikit.ToneWarning})
				}
				if !item.ResponseSaved && item.PayloadSaved {
					uikit.Text(c, locales.T("messageNoResponseHasBeenRecordedTheCallMayStillBeRunningOrMay"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
				} else if item.IsCommand && item.ResponseSaved && !item.ResponseTruncated && v.state.auditResponseTab == 0 {
					v.copyableCode(c.Key("audit-stdout"), locales.T("messageStandardOutputStdout"), item.Stdout)
					v.copyableCode(c.Key("audit-stderr"), locales.T("messageStandardErrorStderr"), item.Stderr)
				} else {
					v.copyableCode(c.Key("audit-response"), locales.T("messageResponseData"), item.ResponseJSON)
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
							label, tone := policyEffect(hit.Effect)
							uikit.Text(c, label+" · "+mcpFileActionName(hit.Action), uikit.TextProps{Style: uikit.TextFootnote, Tone: tone})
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
							v.copyableCode(c.Key("matched"), locales.T("messageMatchedFragment"), hit.MatchText)
							if hit.MatchContext != "" && hit.MatchContext != hit.MatchText {
								v.copyableCode(c.Key("match-context"), locales.T("messageContainingText"), hit.MatchContext)
							}
						}
						v.auditPolicyLink(c.Key(hit.PolicyID), hit.PolicyID)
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
						uikit.IconLabelColumn(c, uikit.SizeSm).Children(func() {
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
							v.controlTask(task.ID, action)
						}
						cancelLabel := locales.T("commonCancel")
						if task.CancelRequest {
							cancelLabel = locales.T("messageCancellationRequested")
						}
						if !task.CleanupOnly && uikit.Button(c.Key("task-cancel"), cancelLabel, uikit.ButtonProps{Variant: uikit.ButtonDangerPlain, Size: uikit.SizeSm, Disabled: task.CancelRequest}).Clicked() {
							v.controlTask(task.ID, "cancel")
						}
					})
					progTone := uikit.ProgressRunning
					if task.Paused {
						progTone = uikit.ProgressPaused
					}
					uikit.Progress(c, uikit.ProgressProps{Value: task.Fraction, Tone: progTone, Label: locales.T("messageTaskTransferProgress"), Motion: v.motion(c)}).FillWidth()
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						uikit.Text(c, fmt.Sprintf("%s / %s   %d%%", task.Transferred, task.Total, int(task.Fraction*100)), uikit.TextProps{Style: uikit.TextFootnote}).FontFeatures("tnum")
						ui.Spacer(c)
						uikit.Text(c, task.Speed, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneAccent}).FontFeatures("tnum")
					})
					if task.WaitingPrompt != "" {
						if uikit.Banner(c, task.WaitingPrompt, uikit.BannerProps{
							Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle), Action: locales.T("messageAcknowledgedAndHidden"),
						}).Action && v.deps.ShowMainWindow != nil {
							v.deps.ShowMainWindow()
						}
					}
				})
			}
			if len(item.Timeline) > 0 {
				if item.Approval != "" {
					uikit.KeyValueGrid(c, 2, []uikit.KV{
						{Key: locales.T("mcpWaitingPeriod"), Value: item.ApprovalTime},
						{Key: locales.T("mcpProcessingPeriod"), Value: item.ProcessingTime},
					})
				}
				uikit.Divider(c, uikit.DividerProps{})
				uikit.Text(c, locales.T("messageLifecycle"), uikit.TextProps{Style: uikit.TextBodyStrong})
				uikit.Timeline(c, item.Timeline)
			}
			if len(item.Files) > 0 {
				uikit.Divider(c, uikit.DividerProps{})
				uikit.Disclosure(c.Key("audit-files"), &v.state.auditFilesOpen, uikit.DisclosureProps{
					Title: locales.T("messagePerFileDetails"), TitleStyle: uikit.TextBodyStrong, Meta: locales.Named("commonFileCount", "count", item.FileTotal), Motion: v.motion(c),
				}, func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						cntAll, cntOk, cntBlock, cntFail, cntSkip := item.FileTotal, item.FileCounts["completed"], item.FileCounts["intercepted"], item.FileCounts["failed"], item.FileCounts["skipped"]
						cntPend := item.FileCounts["running"] + item.FileCounts["pending"] + item.FileCounts["interrupted"]
						uikit.Segmented(c, &v.state.auditFileFilter, []uikit.SegItem{
							{Label: locales.T("messageAll"), Count: &cntAll}, {Label: locales.T("messageSucceeded"), Count: &cntOk},
							{Label: locales.T("messageIntercepted"), Count: &cntBlock}, {Label: locales.T("messageFailed"), Count: &cntFail},
							{Label: locales.T("messageSkip"), Count: &cntSkip}, {Label: locales.T("messageIncomplete"), Count: &cntPend},
						}, uikit.SegmentedProps{Motion: v.motion(c), Size: uikit.SizeSm, Label: locales.T("messageFilterPerFileResults")})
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
						if v.state.auditFileFilter > 0 && v.state.auditFileFilter < len(filterStates) {
							want = filterStates[v.state.auditFileFilter]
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
		v.state.auditDrawerOpen = false
		c.Invalidate()
	}
}

// OpenNewKeyModal opens the access key creation dialog with fresh grant rows.
func (v *View) OpenNewKeyModal() {
	grants := v.grantTemplates()
	for i := range grants {
		grants[i].AllowRead, grants[i].AllowWrite, grants[i].AllowExec = false, false, false
	}
	nextID := v.state.keyModal.draftID + 1
	v.state.keyModal = mcpKeyModalDraft{draftID: nextID, Open: true, Grants: grants, UploadDirs: []string{}, DownloadDirs: []string{}}
}

// OpenEditKeyModal opens the access key editor dialog for key id if present.
func (v *View) OpenEditKeyModal(id string) {
	for _, k := range v.state.keys {
		if k.ID == id {
			grants := cloneMCPGrants(k.Grants)
			if len(grants) == 0 {
				grants = v.grantTemplates()
			}
			nextID := v.state.keyModal.draftID + 1
			v.state.keyModal = mcpKeyModalDraft{
				draftID: nextID, Open: true, EditingID: k.ID, Name: k.Name, Grants: grants,
				EditingMeta:  locales.Concat(locales.Concat(locales.Raw(k.Prefix), locales.Key("messageCreated")), locales.Raw(k.CreatedAt)),
				UploadDirs:   slices.Clone(k.UploadDirs),
				DownloadDirs: slices.Clone(k.DownloadDirs),
			}
			return
		}
	}
}

func (v *View) pickDirectory(forUpload bool) {
	if v.deps.Dialogs == nil || !v.state.keyModal.Open || v.state.keyModal.OneTimeView {
		return
	}
	draftID := v.state.keyModal.draftID
	title := locales.T("messageChooseDownloadDestination")
	if forUpload {
		title = locales.T("messageChooseUploadSource")
	}
	v.deps.Dialogs.OpenDirectoryAsync(v.ctx(), host.OpenFileOptions{Title: title}, func(dir string, err error) {
		if err != nil || dir == "" || !v.state.keyModal.Open || v.state.keyModal.OneTimeView || v.state.keyModal.draftID != draftID {
			return
		}
		target := &v.state.keyModal.DownloadDirs
		if forUpload {
			target = &v.state.keyModal.UploadDirs
		}
		if !slices.Contains(*target, dir) {
			*target = append(*target, dir)
		}
		v.notifyDirty()
	})
}

// RenderModals renders all active MCP modals. Section-scoped management modals
// render while the MCP section is active (or when Host is nil in isolated tests);
// the interactive approval modal always renders regardless of section.
func (v *View) RenderModals(c *ui.Context) {
	if v.HasPendingApproval() {
		// Suspend the underlying edit form while the user reviews the queue.
		v.renderApprovalModal(c)
		return
	}
	if v.inMCPSection() {
		v.policyModal(c)
		v.probeModal(c)
		v.policyDeleteModal(c)
		v.keyModal(c)
		v.keyConfirmModal(c)
		v.listenModal(c)
		v.retentionModal(c)
		v.clientConfigModal(c)
	}
}

func (v *View) keyModal(c *ui.Context) {
	if !v.state.keyModal.Open {
		return
	}
	t := v.theme()
	draft := &v.state.keyModal
	title, subtitle := locales.T("messageNewAccessKey"), locales.T("messageGenerateCredentialsForAnMcpClientAndGrantPermissionsPerConnection")
	if draft.EditingID != "" {
		title, subtitle = locales.T("messageEditAccessKey"), draft.EditingMeta.String()
	}
	if draft.OneTimeView {
		title, subtitle = locales.T("messageAccessKeyCreated"), locales.T("messageThisKeyIsShownOnlyOnceCopyAndSaveItThenConfirmBelow")
	}
	uikit.Modal(c.Key("mcp-key-modal"), &draft.Open, uikit.ModalProps{
		Controller: &draft.modal, Title: title, Subtitle: subtitle, Icon: uikit.IconSVG(uikit.IconKey),
		Width: t.Size.McpKeyModal, Disabled: v.Busy(), DismissDisabled: draft.OneTimeView && !draft.SavedConfirmed, Motion: v.motion(c),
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
					v.saveKey()
				}
			})
		},
	}, func(parts uikit.ModalParts) {
		if draft.OneTimeView {
			uikit.ModalBody(c).Children(func() {
				uikit.OneTimeSecretCard(c, uikit.OneTimeSecretProps{
					KeyName: draft.Name, Secret: draft.GeneratedKey, ConfigJSON: v.clientConfigJSON(),
					Confirmed: &draft.SavedConfirmed, Motion: v.motion(c),
					OnCopySecret: func() { v.copyText(draft.GeneratedKey) },
					OnCopyConfig: func() { v.copyText(v.clientConfigJSON()) },
				})
			})
			return
		}
		viewport := ui.Box(c).FillWidth().MaxHeight(parts.Bounds.MaxHeight - 150).MinHeight(0)
		viewport.Children(func() {
			scroller := ui.Scroll(c).Fill().TrackScroll(&draft.Scroll).Padding(8, 24, 16)
			scroller.Children(func() {
				ui.Column(c).FillWidth().Gap(24).Children(func() {
					v.keyNameField(c, draft)
					v.keyGrantsSection(c, draft)
					v.keyDirsSection(c, draft)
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

func (v *View) keyNameField(c *ui.Context, draft *mcpKeyModalDraft) {
	ui.Column(c).FillWidth().Gap(6).Role(ui.RoleGroup).Label(locales.T("messageKeyName")).Children(func() {
		var name ui.Element
		uikit.Text(c, locales.T("messageKeyName"), uikit.TextProps{Style: uikit.TextLabel}).OnClick(func() { name.Focus() })
		name = uikit.Input(c, &draft.Name, uikit.InputProps{Label: locales.T("messageKeyName"), Placeholder: locales.T("messageForExampleClaudeDesktop"), Error: draft.NameError.String(), Handle: &draft.NameHandle})
		if name.Changed() && !draft.NameError.Empty() {
			draft.NameError = locales.Text{}
			c.Invalidate()
		}
		uikit.FieldMessage(c, locales.T("messageUseASeparateKeyForEachClientSoYouCanDisableOrRevoke"), uikit.FieldMessageProps{})
	})
}

func (v *View) keyGrantsSection(c *ui.Context, draft *mcpKeyModalDraft) {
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
				if uikit.Checkbox(c.Key("only-granted"), &draft.OnlyGranted, locales.T("messageShowAuthorizedOnly"), uikit.CheckProps{Motion: v.motion(c)}).Changed() {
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
				ID: g.ConnectionID, Name: g.Name, Protocol: g.Protocol, Endpoint: g.Endpoint, Warning: locales.FromText(g.Warning).String(), Merged: len(g.Sources),
				SupportsFiles: g.SupportsFiles, SupportsSSH: g.SupportsSSH, AllowRead: g.AllowRead, AllowWrite: g.AllowWrite, AllowExec: g.AllowExec,
			})
		}
		empty := locales.T("messageNoMatchingConnections")
		if len(draft.Grants) == 0 {
			empty = locales.T("messageNoSavedConnectionsYet")
		}
		uikit.PermissionMatrix(c, rows, empty, v.motion(c), func(id, capability string, enabled bool) {
			for i := range draft.Grants {
				if draft.Grants[i].ConnectionID == id {
					draft.Grants[i].SetPermission(capability, enabled)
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

func (v *View) keyDirsSection(c *ui.Context, draft *mcpKeyModalDraft) {
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		mcpKeySectionHeader(c, locales.T("messageLocalDirectories"), locales.T("messageLimitMcpTransfersToTheseLocalDirectoriesAndTheirSubdirectoriesFilePoliciesStill"), nil)
		uikit.Inset(c, uikit.InsetProps{Raised: true}).FillWidth().Padding(0).Clip().Children(func() {
			uikit.DirectoryListEditor(c.Key("up-dirs"), draft.UploadDirs, uikit.DirectoryListEditorProps{
				Title: locales.T("messageUploadSources"), Description: locales.T("messageLocalFilesCanBeReadFromTheseDirectoriesAndUploadedToTheRemote"),
				Icon: uikit.IconUpload, OnAdd: func() { v.pickDirectory(true) },
				OnRemove: func(idx int) { draft.UploadDirs = slices.Delete(draft.UploadDirs, idx, idx+1) },
			})
			uikit.Divider(c).Background(uikit.Color(v.theme().Color.Border.SettingsRow))
			uikit.DirectoryListEditor(c.Key("down-dirs"), draft.DownloadDirs, uikit.DirectoryListEditorProps{
				Title: locales.T("messageDownloadDestinations"), Description: locales.T("messageRemoteFilesCanBeDownloadedToTheseDirectories"),
				Icon: uikit.IconDownload, OnAdd: func() { v.pickDirectory(false) },
				OnRemove: func(idx int) { draft.DownloadDirs = slices.Delete(draft.DownloadDirs, idx, idx+1) },
			})
		})
	})
}

func (v *View) copyableCode(c *ui.Context, label, value string) {
	if uikit.CodeBlock(c, label, value).Copy {
		v.copyText(value)
	}
}

func (v *View) compactModalProps(c *ui.Context, title string) uikit.ModalProps {
	return uikit.ModalProps{Title: title, Compact: true, Width: v.theme().Size.McpDialog, Motion: v.motion(c)}
}

func (v *View) keyConfirmModal(c *ui.Context) {
	if !v.state.keyConfirm.Open {
		return
	}
	dlg := &v.state.keyConfirm
	isRevoke := dlg.Action == "revoke"
	title, btnLabel, variant := fmt.Sprintf(locales.T("messageDisableKey"), dlg.Name), locales.T("messageDisableKey2"), uikit.ButtonPrimary
	if isRevoke {
		title, btnLabel, variant = fmt.Sprintf(locales.T("messageRevokeKey"), dlg.Name), locales.T("messageRevokeKey2"), uikit.ButtonDanger
	}
	props := v.compactModalProps(c, title)
	busy := v.Busy()
	props.Controller, props.Disabled, props.DismissDisabled = &dlg.modal, busy, busy
	uikit.Modal(c.Key("mcp-key-confirm"), &dlg.Open, props, func(parts uikit.ModalParts) {
		p := uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}
		uikit.Text(c, locales.T("messageImmediatelyRejectSubsequentMcpRequestsUsingThisKey"), p)
		uikit.Text(c, locales.Named("mcpCancelQueuedTasks", "count", v.queuedTasks(dlg.KeyID)), p)
		uikit.Text(c, locales.T("messageRetainAuditHistoryAndTheKeyNameRecordedAtTheTime"), p)
		if isRevoke {
			uikit.Banner(c, locales.T("messageToSuspendAccessTemporarilyChooseDisableKeyPermanentRevocationCannotBeUndone"), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		if !dlg.Error.Empty() {
			uikit.Banner(c, dlg.Error.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		modalActionRow(c, parts, locales.T("commonCancel"), btnLabel, uikit.ButtonProps{Variant: variant, Loading: busy, Motion: v.motion(c)}, func() {
			state := "disabled"
			if isRevoke {
				state = "revoked"
			}
			v.confirmKeyState(dlg.KeyID, state)
		})
	})
}

func (v *View) policyDeleteModal(c *ui.Context) {
	if !v.state.policyDelete.Open {
		return
	}
	dlg := &v.state.policyDelete
	busy := v.Busy()
	props := v.compactModalProps(c, fmt.Sprintf(locales.T("messageDeletePolicy"), dlg.Name))
	props.Controller = &dlg.modal
	props.Disabled = busy
	props.DismissDisabled = busy
	uikit.Modal(c.Key("mcp-policy-delete"), &dlg.Open, props, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageAfterDeletionThisPolicyWillNoLongerBlockFutureOperationsThisCannotBe"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		if !dlg.Error.Empty() {
			uikit.Banner(c, dlg.Error.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		modalActionRow(c, parts, locales.T("commonCancel"), locales.T("messageDeletePolicy2"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Loading: busy, Motion: v.motion(c)}, func() {
			v.deletePolicy(dlg.PolicyID)
		})
	})
}

func (v *View) listenModal(c *ui.Context) {
	if !v.state.listenModalOpen {
		return
	}
	busy := v.Busy()
	props := v.compactModalProps(c, locales.T("messageEditListenerConfiguration"))
	props.Controller = &v.state.listenModal
	props.Disabled = busy
	props.DismissDisabled = busy
	var listenHost, hostError string
	uikit.Modal(c.Key("mcp-listen-modal"), &v.state.listenModalOpen, props, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageOnlyLocalListeningIsSupportedSavingAlsoUpdatesTheClientConfiguration"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		uikit.FormRow(c, locales.T("messageListeningHost"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			input := uikit.Input(c, &v.state.hostDraft, uikit.InputProps{Label: locales.T("messageListeningHost"), Placeholder: mcpadmin.DefaultConfig().Host, Mono: true, DeferStyle: true})
			if input.Changed() {
				v.state.listenError = locales.Text{}
			}
			host, code := mcpadmin.ListenerHost(v.state.hostDraft)
			listenHost = host
			if code != "" {
				hostError = locales.T(string(code))
			}
			uikit.StyleFormControl(c, input, hostError)
			return input
		})
		uikit.FormRow(c, locales.T("messageListeningPort"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			input := uikit.PortInput(c, &v.state.portDraft, uikit.InputProps{Label: locales.T("messageListeningPort"), Placeholder: strconv.Itoa(mcpadmin.DefaultConfig().Port)})
			if input.Changed() {
				v.state.listenError = locales.Text{}
			}
			return input
		})
		if !v.state.listenError.Empty() {
			uikit.Banner(c, v.state.listenError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		portNum, err := strconv.Atoi(v.state.portDraft)
		valid := hostError == "" && err == nil && mcpadmin.ValidPort(portNum)
		modalActionRow(c, parts, locales.T("commonCancel"), locales.T("messageSaveConfiguration"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !valid, Loading: busy, Motion: v.motion(c)}, func() {
			v.configureListener(listenHost, portNum)
		})
	})
}

func (v *View) retentionModal(c *ui.Context) {
	if !v.state.retentionOpen {
		return
	}
	busy := v.Busy()
	props := v.compactModalProps(c, locales.T("messageAuditRetention"))
	props.Disabled = busy
	uikit.Modal(c.Key("mcp-retention-modal"), &v.state.retentionOpen, props, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageCleanupRemovesFinishedOperationsAndTheirPerFileDetailsActiveTasksUnverifiedStates"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, locales.T("messageRetentionPeriod"), uikit.TextProps{Style: uikit.TextSmall})
			prev := v.state.retentionDays
			uikit.FilterChip(c, locales.T("messageKeepTheLast"), &v.state.retentionDays, []uikit.Option[string]{
				{Value: "7", Label: locales.T("messageDays")}, {Value: "30", Label: locales.T("messageDays2")}, {Value: "90", Label: locales.T("messageDays3")},
			}, uikit.FilterChipProps{Motion: v.motion(c), Key: "ret-days"}).Disabled(busy)
			if prev != v.state.retentionDays {
				days, err := strconv.Atoi(v.state.retentionDays)
				if err == nil {
					v.configureBackend(func(cfg *mcpadmin.Config) { cfg.RetentionDays = days })
				}
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			autoPrune := v.state.autoPrune
			if uikit.Switch(c, &autoPrune, uikit.ToggleProps{Label: locales.T("mcpAutoPrune"), Disabled: busy, Motion: v.motion(c)}).Changed() {
				v.state.autoPrune = autoPrune
				v.configureBackend(func(cfg *mcpadmin.Config) { cfg.AutoPrune = autoPrune })
			}
			uikit.Text(c, locales.T("mcpAutoPrune"), uikit.TextProps{Style: uikit.TextSmall})
		})
		modalActionRow(c, parts, locales.T("commonClose"), locales.T("messageCleanUpRecords"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: busy}, func() {
			if v.Busy() {
				return
			}
			v.pruneBackend(func() { v.state.retentionOpen = false })
		})
	})
}

func (v *View) clientConfigModal(c *ui.Context) {
	if !v.state.configModalOpen {
		return
	}
	cfg := v.clientConfigJSON()
	uikit.Modal(c.Key("mcp-client-cfg-modal"), &v.state.configModalOpen, v.compactModalProps(c, locales.T("messageClientConfiguration")), func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageConfigurationCopiedReplaceYourSecretKeyWithYourSavedKey"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		v.copyableCode(c.Key("client-config"), locales.T("messageConfigurationContent"), cfg)
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			if uikit.Button(c, locales.T("messageDone2"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
				parts.Close()
			}
		})
	})
}

func modalScrollBody(c *ui.Context, t *theme.Theme, parts uikit.ModalParts, key string, state *ui.ScrollState, label string, body func()) {
	reserve := (18 + t.Size.ModalIconTile + 14) + (14 + t.Size.Control + 16)
	scroller := ui.Scroll(c).Key(key).FillWidth().MinHeight(0).Shrink(1).
		MaxHeight(parts.Bounds.MaxHeight - reserve).TrackScroll(state).Children(body)
	uikit.Scrollbars(c, parts.Panel, scroller, state, uikit.ScrollbarProps{Label: label})
}

func modalActionRow(c *ui.Context, parts uikit.ModalParts, cancelLabel, actionLabel string, actionProps uikit.ButtonProps, onAction func()) {
	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
		if uikit.Button(c, cancelLabel, uikit.ButtonProps{}).Clicked() {
			parts.RequestDismiss()
		}
		if uikit.Button(c, actionLabel, actionProps).Clicked() {
			onAction()
		}
	})
}

func approvalLabel(value string) (string, uikit.Tone) {
	switch value {
	case "pending":
		return locales.T("mcpReviewWait"), uikit.ToneWarning
	case "approved":
		return locales.T("mcpApprovalPass"), uikit.ToneSuccess
	case "denied":
		return locales.T("mcpApprovalReject"), uikit.ToneDanger
	case "timed_out":
		return locales.T("mcpApprovalTimeout"), uikit.ToneWarning
	default:
		return locales.T("mcpApprovalWithdrawn"), uikit.ToneSecondary
	}
}

func auditStatus(c *ui.Context, item mcpAuditItem) {
	if item.Waiting {
		uikit.Badge(c, locales.T("mcpReviewWait"), uikit.BadgeProps{Tone: uikit.ToneWarning, Dot: true})
		return
	}
	uikit.StatusPill(c, item.Status)
}

func (v *View) auditPolicyLink(c *ui.Context, id string) {
	for _, policy := range v.state.policies {
		if policy.ID != id {
			continue
		}
		if uikit.Button(c, locales.T("mcpGoToPolicy"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Icon: uikit.IconEdit}).Clicked() {
			v.state.selectedPolicyID = id
			v.loadPolicyIntoDraft(&policy)
			v.state.policyModalOpen = true
		}
		return
	}
	uikit.Text(c, locales.T("mcpPolicyRemoved"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
}
