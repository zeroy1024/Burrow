package mcpview

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	desktopmcp "github.com/zeroy1024/Burrow/desktop/internal/mcp"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

var (
	moreIcon  = uikit.IconSVG(uikit.IconMore)
	closeIcon = uikit.IconSVG(uikit.IconClose)
)

func mcpPageSlice[T any](items []T, page *int, size int) []T {
	n := len(items)
	*page = min(max(*page, 1), max(1, (n+size-1)/size))
	off := (*page - 1) * size
	return items[min(off, n):min(off+size, n)]
}

func (m *mcpUIState) activeKeyCount() int {
	count := 0
	for _, k := range m.keys {
		if k.State == "active" {
			count++
		}
	}
	return count
}

// Render builds the streamlined 2-tab MCP management page.
func (v *View) Render(c *ui.Context) {
	t := v.theme()
	ui.Column(c).Key("mcp-page").Fill().Gap(uikit.WorkspaceGap).Children(func() {
		uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-header-card").FillWidth().Shrink(0).Children(func() {
			v.serviceBarRow(c)
			v.tabBarRow(c)
		})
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
				default:
					v.auditTab(c)
				}
			})
			if target != 0 || shown > 0 {
				windowWidth, _ := c.Size()
				minWidth := t.Size.McpDrawerMinWidth
				maxWidth := max(minWidth, windowWidth-t.Size.Rail-3*uikit.WorkspaceGap-t.Size.McpMainMinWidth)
				width := min(max(v.state.auditDrawerWidth, minWidth), maxWidth)
				if target == 1 && workspace.Settled("audit-drawer-open") {
					divider := uikit.DrawerDivider(c, "mcp-audit-resize", locales.T("messageResizeAuditDetails"), width)
					if uikit.ResizeGutter(c, divider, &width, minWidth, maxWidth, true) {
						v.state.auditDrawerWidth = width
						c.Invalidate()
					}
				}
				ui.Box(c).Key("mcp-audit-drawer-viewport").Width(width * shown).
					MarginStart(uikit.WorkspaceGap * shown).Shrink(0).FillHeight().Clip().Children(func() {
					if target == 1 {
						transition := ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{}}
						uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-audit-drawer").Width(width).Shrink(0).FillHeight().
							Transition(transition).Children(func() { v.auditDrawer(c, width) })
					}
				})
			}
		})
	})
}

func (v *View) serviceBarRow(c *ui.Context) {
	t := v.theme()
	ui.Row(c).Key("mcp-service-bar").FillWidth().Shrink(0).Padding(t.Space.MD, t.Space.LG).
		BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).
		AlignItems(ui.Center).Gap(t.Space.MD).Wrap().Children(func() {
		running := v.state.running
		if uikit.Switch(c, &running, uikit.ToggleProps{Label: locales.T("messageEnableMcpService"), Motion: v.motion(c)}).Changed() {
			v.ToggleService()
		}
		uikit.Text(c, locales.T("messageMcpService"), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Shrink(0)
		statusText, statusTone := locales.T("messageRunning"), uikit.ToneSuccess
		if !v.state.running {
			statusText, statusTone = locales.T("messageOff"), uikit.ToneNeutral
		}
		uikit.Badge(c, statusText, uikit.BadgeProps{Tone: statusTone, Dot: true, Size: uikit.SizeMd})
		ui.Row(c).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
			uikit.Text(c, locales.T("messageListeningAddress"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).SingleLine().Shrink(0)
			addr := v.listenAddress()
			if uikit.CopyField(c, addr, uikit.CopyFieldProps{Key: "mcp-listen-addr", Label: locales.T("messageCopyListeningAddress")}).Copied {
				v.copyText("http://" + addr + "/mcp")
			}
		})
		uptime := "—"
		if v.state.running && !v.state.started.IsZero() {
			uptime = time.Since(v.state.started).Round(time.Second).String()
		}
		uikit.MCPStat(c, locales.T("messageUptime"), uptime, false)
		uikit.MCPStat(c, locales.T("messageEnableKey"), strconv.Itoa(v.state.activeKeyCount()), false)
		uikit.MCPStat(c, locales.T("messageCallsToday"), strconv.Itoa(v.state.todayCalls), false)
		uikit.MCPStat(c, locales.T("mcpIssuesToday"), strconv.Itoa(v.state.todayIssues), v.state.todayIssues > 0)
		if liveRunning := v.RunningCount(); liveRunning > 0 {
			uikit.Badge(c, locales.Named("mcpLiveRunningCount", "count", liveRunning), uikit.BadgeProps{Tone: uikit.ToneAccent, Dot: true})
		}
		ui.Spacer(c)
		ui.Row(c).Gap(t.Space.SM).Shrink(0).AlignItems(ui.Center).Children(func() {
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
	auditCount := v.state.auditTotal
	activeKeys := v.state.activeKeyCount()
	ui.Row(c).Key("mcp-tab-bar").FillWidth().Shrink(0).Padding(theme.SpaceMD, theme.SpaceLG).AlignItems(ui.Center).Gap(theme.SpaceSM).Wrap().Children(func() {
		uikit.Segmented(c, &v.state.activeTab, []uikit.SegItem{
			{Label: locales.T("messageAccessKeys"), Icon: uikit.IconKey, Count: &activeKeys},
			{Label: locales.T("messageAuditLog"), Icon: uikit.IconDocument, Count: &auditCount},
		}, uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("messageMcpTabs"), CountMax: 99})
		ui.Spacer(c)
		switch Tab(v.state.activeTab) {
		case TabKeys:
			if uikit.Button(c, locales.T("messageNewKey"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Icon: uikit.IconPlus}).Clicked() {
				v.OpenNewKeyModal()
			}
		case TabAudit:
			if uikit.Button(c, locales.Named("mcpRetentionAction", "days", v.state.retentionDays), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Clicked() {
				v.state.retentionOpen = true
			}
			if uikit.IconButton(c, uikit.IconRefresh, uikit.IconButtonProps{Key: "audit-refresh", Label: locales.T("messageRefreshAuditLog"), Size: uikit.SizeSm}).Clicked() {
				v.Refresh()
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
			Label: locales.T("messageAccessKeyList"), MinWidth: t.Size.McpTableMinWidth, PaddingY: t.Space.XS,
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
			ui.Column(c).FillWidth().Gap(t.Space.XS).Children(func() {
				for _, keyItem := range pageItems {
					revoked := keyItem.State == "revoked"
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: keyItem.ID, Label: keyItem.Name, Table: true, PaddingY: t.Space.SM,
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
							summary := keyItem.GrantsSummary
							if summary == "" {
								summary = "—"
							}
							uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextSmall}).SingleLine().Ellipsis("…")
							rowText(c, locales.T("mcpApprovalMode")+": "+approvalModeLabel(keyItem.ApprovalMode), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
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
							ui.Row(c).FillWidth().Gap(t.Space.XS).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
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

func (v *View) auditTab(c *ui.Context) {
	t := v.theme()
	items := v.visibleAudits()
	columns := mcpAuditColumns(t)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		props := uikit.TableViewportProps{
			Label: locales.T("messageAuditLog"), MinWidth: t.Size.McpTableMinWidth, PaddingY: t.Space.XS,
			Header: func() {
				uikit.TableToolbar(c).Children(func() {
					ui.Row(c).FillWidth().Gap(t.Space.SM).Wrap().Children(func() {
						beforeKey := v.state.auditKeyFilter
						beforeConn := v.state.auditConnFilter
						beforeType := v.state.auditTypeFilter
						beforeTime := v.state.auditTimeFilter
						beforeRes := v.state.auditResultFilter

						uikit.FilterChip(c, locales.T("messageAccessKeys"), &v.state.auditKeyFilter, v.keyOptions(true), uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-key-filter"})
						uikit.FilterChip(c, locales.T("messageTargetConnection"), &v.state.auditConnFilter, v.connectionOptions(true), uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-conn-filter"})
						uikit.FilterChip(c, locales.T("messageActionType"), &v.state.auditTypeFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")},
							{Value: "connections_list", Label: mcpActionName("connections_list")},
							{Value: "ssh_exec", Label: mcpActionName("ssh_exec")},
							{Value: "files_list", Label: mcpActionName("files_list")},
							{Value: "files_stat", Label: mcpActionName("files_stat")},
							{Value: "files_read", Label: mcpActionName("files_read")},
							{Value: "files_write", Label: mcpActionName("files_write")},
							{Value: "files_upload", Label: mcpActionName("files_upload")},
							{Value: "files_download", Label: mcpActionName("files_download")},
							{Value: "authentication", Label: mcpActionName("authentication")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-type-filter"})
						uikit.FilterChip(c, locales.T("messageTime"), &v.state.auditTimeFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")},
							{Value: "today", Label: locales.T("messageToday2")},
							{Value: "7d", Label: locales.T("messageLastDays")},
							{Value: "30d", Label: locales.T("messageLastDays2")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-time-filter"})
						uikit.FilterChip(c, locales.T("messageResult"), &v.state.auditResultFilter, []uikit.Option[string]{
							{Value: "all", Label: locales.T("messageAll")},
							{Value: "running", Label: locales.T("messageInProgress")},
							{Value: "completed", Label: locales.T("messageCompleted")},
							{Value: "denied", Label: locales.T("mcpApprovalDenied")},
							{Value: "failed", Label: locales.T("messageFailed")},
						}, uikit.FilterChipProps{Motion: v.motion(c), Key: "aud-res-filter"})

						if beforeKey != v.state.auditKeyFilter || beforeConn != v.state.auditConnFilter ||
							beforeType != v.state.auditTypeFilter || beforeTime != v.state.auditTimeFilter ||
							beforeRes != v.state.auditResultFilter {
							v.state.auditPage = 1
						}
					})
				})
				uikit.TableHeaderRow(c, columns)
			},
		}
		if len(items) == 0 {
			props.Empty = func() {
				uikit.EmptyState(c, uikit.EmptyProps{
					IconName: uikit.IconDocument, Title: locales.T("messageNoMatchingResults"),
					Detail: locales.T("messageNoAuditRecordsMatchTheCurrentFilters"), Action: locales.T("messageResetFilters"),
				}).Action.OnClick(func() {
					v.state.auditKeyFilter, v.state.auditConnFilter, v.state.auditTypeFilter = "all", "all", "all"
					v.state.auditResultFilter, v.state.auditTimeFilter, v.state.auditPage = "all", "all", 1
				})
			}
		}
		uikit.TableViewport(c, &v.state.auditScroll, props, func() {
			ui.Column(c).FillWidth().Children(func() {
				for _, item := range items {
					keyName := AuditKeyName(item.KeyName)
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: item.ID, Label: keyName + " " + item.ActionType, Table: true, PaddingY: t.Space.SM,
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
							conn := item.ConnName
							if conn == "" {
								conn = "—"
							}
							uikit.Text(c, conn, uikit.TextProps{Style: uikit.TextSmall}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[3]).Children(func() {
							ui.Row(c).FillWidth().Gap(t.Space.XS).AlignItems(ui.Center).Children(func() {
								icon := uikit.IconDocument
								switch {
								case item.IsCommand:
									icon = uikit.IconTerminal
								case item.Action == "files_upload":
									icon = uikit.IconUpload
								case item.Action == "files_download":
									icon = uikit.IconDownload
								}
								uikit.Icon(c, icon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSecondary})
								uikit.Text(c, item.ActionType, uikit.TextProps{Style: uikit.TextSmall}).SingleLine()
							})
						})
						uikit.TableCell(c, columns[4]).Children(func() {
							summary := item.Summary
							if summary == "" {
								summary = "—"
							}
							uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextMono}).SingleLine().Ellipsis("…")
						})
						uikit.TableCell(c, columns[5]).AlignItems(ui.Start).Children(func() {
							auditStatus(c, item)
						})
						uikit.TableCell(c, columns[6]).Children(func() {
							rowText(c, item.Duration, uikit.TextProps{Style: uikit.TextNumeric, Tone: uikit.ToneSecondary})
						})
					})
				}
			})
		})
		total := max(v.state.auditFiltered, len(items))
		uikit.Pagination(c, &v.state.auditPage, uikit.PaginationProps{
			Total:    total,
			PageSize: desktopmcp.AuditPageSize,
			Summary:  locales.Named("mcpAuditsCount", "count", total),
		})
	})
}

func (v *View) currentAudit() *mcpAuditItem {
	items := v.visibleAudits()
	for i := range items {
		if items[i].ID == v.state.selectedAuditID {
			item := items[i]
			return &item
		}
	}
	if entry, ok := v.state.liveByID[v.state.selectedAuditID]; ok {
		item := liveAuditView(entry, v.formatLocale())
		return &item
	}
	if v.state.selectedAuditID == "" && len(items) > 0 {
		item := items[0]
		return &item
	}
	return nil
}

func (v *View) auditDrawer(c *ui.Context, width float32) {
	item := v.currentAudit()
	if item == nil {
		return
	}
	t := v.theme()
	panel := uikit.SidePanel(c, uikit.SidePanelProps{
		Title: locales.T("messageOperationDetails"), Width: width, Scroll: &v.state.drawerScroll, ContentPaddingX: t.Space.LG, ContentPaddingY: t.Space.LG,
		Header: func() bool {
			closed := false
			ui.Row(c).FillWidth().Height(t.Size.PanelHeader).PaddingX(t.Space.LG).
				BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).
				AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
				uikit.Text(c, locales.T("messageOperationDetails"), uikit.TextProps{Style: uikit.TextHeadline}).SingleLine().Shrink(0)
				idCopy := uikit.CopyField(c, item.ID, uikit.CopyFieldProps{Key: "copy-op-id", Label: locales.T("messageCopyOperationId")})
				idCopy.Root.MinWidth(0).Shrink(1)
				if idCopy.Copied {
					v.copyText(item.ID)
				}
				auditStatus(c, *item)
				ui.Spacer(c)
				closeBtn := uikit.IconButton(c, closeIcon, uikit.IconButtonProps{Key: "close-audit-drawer", Label: locales.T("messageCloseDetailsDrawer"), Size: uikit.SizeSm})
				closeBtn.Shrink(0)
				if closeBtn.Clicked() {
					closed = true
				}
			})
			return closed
		},
	}, func() {
		ui.Column(c).FillWidth().Gap(t.Space.MD).Children(func() {
			uikit.Text(c, locales.T("messageDetails"), uikit.TextProps{Style: uikit.TextBodyStrong})
			kvs := []uikit.KV{
				{Key: locales.T("messageKeyName"), Render: func() {
					uikit.Text(c, AuditKeyName(item.KeyName), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
				}},
				{Key: locales.T("messageKeyId"), Value: item.KeyID, ValueMono: true},
				{Key: locales.T("messageStarted"), Value: item.StartTime},
				{Key: locales.T("messageFinished"), Value: item.EndTime},
				{Key: locales.T("messageActionType"), Value: item.ActionType},
				{Key: locales.T("messageResult"), Render: func() { auditStatus(c, *item) }},
			}
			if item.ConnName != "" {
				kvs = append(kvs, uikit.KV{Key: locales.T("messageTargetConnection"), Value: item.ConnName})
			}
			uikit.KeyValueGrid(c, 2, kvs)

			if item.Summary != "" {
				uikit.Divider(c, uikit.DividerProps{})
				label := locales.T("messageCommandOrPathSummary")
				if item.IsCommand {
					label = locales.T("messageOriginalCommand")
				}
				v.copyableCode(c.Key("audit-summary"), label, item.Summary)
			}

			if item.Running || item.LiveOutput != "" {
				uikit.Divider(c, uikit.DividerProps{})
				label := locales.T("messageOutput")
				liveProps := uikit.LiveCodeBlockProps{}
				if item.Running {
					label = locales.T("mcpLiveOutput")
					liveProps.Badge = locales.T("messageInProgress")
					liveProps.BadgeTone = uikit.ToneAccent
				}
				if item.LiveTruncated {
					liveProps.Meta = locales.T("mcpLiveOutputTruncated")
				}
				output := item.LiveOutput
				if output == "" {
					output = "…"
				}
				if uikit.LiveCodeBlock(c.Key("audit-live-output-"+item.ID), label, output, liveProps).Copy {
					v.copyText(output)
				}
			}

			if item.ErrorText != "" || item.ErrorCode != "" {
				uikit.Divider(c, uikit.DividerProps{})
				errText := item.ErrorText
				if errText == "" {
					errText = item.ErrorCode
				} else if item.ErrorCode != "" && !strings.Contains(errText, item.ErrorCode) {
					errText = item.ErrorCode + ": " + errText
				}
				uikit.Banner(c, errText, uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
			}
		})
	})
	if panel.Close {
		v.state.auditDrawerOpen = false
		c.Invalidate()
	}
}

// ---------- Key, Listener, Retention & Client Config Modals ----------

// OpenNewKeyModal opens the access key creation dialog with fresh grant rows.
func (v *View) OpenNewKeyModal() {
	grants := v.grantTemplates()
	for i := range grants {
		grants[i].AllowRead, grants[i].AllowWrite, grants[i].AllowExec = false, false, false
		grants[i].SetApprovalMode("")
	}
	nextID := v.state.keyModal.draftID + 1
	v.state.keyModal = mcpKeyModalDraft{
		draftID:      nextID,
		Open:         true,
		ApprovalMode: desktopmcp.ApprovalWritesAndExec,
		Grants:       grants,
		UploadDirs:   []string{},
		DownloadDirs: []string{},
	}
}

// OpenEditKeyModal opens the access key editor dialog for key id if present.
func (v *View) OpenEditKeyModal(id string) {
	for _, k := range v.state.keys {
		if k.ID == id {
			grants := cloneMCPGrants(k.Grants)
			if len(grants) == 0 {
				grants = v.grantTemplates()
			}
			// Show already-authorized connections and fingerprint warnings first
			// so editors do not need to hunt through long host lists.
			slices.SortStableFunc(grants, func(a, b mcpKeyGrant) int {
				rank := func(g mcpKeyGrant) int {
					switch {
					case !g.Warning.Empty():
						return 0
					case g.AllowRead || g.AllowWrite || g.AllowExec:
						return 1
					default:
						return 2
					}
				}
				return rank(a) - rank(b)
			})
			mode := k.ApprovalMode
			if mode == "" {
				mode = desktopmcp.ApprovalWritesAndExec
			}
			nextID := v.state.keyModal.draftID + 1
			v.state.keyModal = mcpKeyModalDraft{
				draftID:      nextID,
				Open:         true,
				EditingID:    k.ID,
				Name:         k.Name,
				ApprovalMode: mode,
				Grants:       grants,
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

// RenderModals renders all active MCP modals. The interactive confirmation
// modal renders across all sections; management modals render in SectionMCP.
func (v *View) RenderModals(c *ui.Context) {
	if v.HasPendingApproval() {
		v.renderApprovalModal(c)
		return
	}
	if v.inMCPSection() {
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
	grantedCount := 0
	for _, g := range draft.Grants {
		if g.AllowRead || g.AllowWrite || g.AllowExec {
			grantedCount++
		}
	}
	uikit.Modal(c.Key("mcp-key-modal"), &draft.Open, uikit.ModalProps{
		Controller: &draft.modal, Title: title, Subtitle: subtitle, Icon: uikit.IconSVG(uikit.IconKey),
		Width: t.Size.McpPolicyModal, Disabled: v.Busy(), DismissDisabled: draft.OneTimeView && !draft.SavedConfirmed, Motion: v.motion(c),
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
					uikit.Text(c, locales.T("messageTheKeyIsShownInPlainTextOnlyOnceAfterCreationCopyAnd"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).Grow(1).MinWidth(0)
				} else {
					summary := locales.Named("mcpKeyFooterSummary", "connections", grantedCount, "uploads", len(draft.UploadDirs), "downloads", len(draft.DownloadDirs))
					uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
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
		parts.ScrollBody("mcp-key-form", &draft.Scroll, locales.T("messageKeyAuthorizationFormScrollbar"), func() {
			uikit.ModalBody(c).Gap(t.Space.XL).Children(func() {
				v.keyBasicSection(c, draft)
				v.keyGrantsSection(c, draft)
				v.keyDirsSection(c, draft)
			})
		})
	})
}

const mcpKeyFilterMin = 4

func mcpKeySectionHeader(c *ui.Context, title, description string, trailing func()) {
	ui.Row(c).FillWidth().AlignItems(ui.End).Gap(theme.SpaceMD).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(theme.SpaceXS).Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Text(c, description, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		})
		if trailing != nil {
			trailing()
		}
	})
}

func (v *View) keyBasicSection(c *ui.Context, draft *mcpKeyModalDraft) {
	t := v.theme()
	if draft.ApprovalMode == "" {
		draft.ApprovalMode = desktopmcp.ApprovalWritesAndExec
	}
	modes := [...]string{desktopmcp.ApprovalWritesAndExec, desktopmcp.ApprovalAuto, desktopmcp.ApprovalAll}
	modeIdx := slices.Index(modes[:], draft.ApprovalMode)
	if modeIdx < 0 {
		modeIdx = 0
	}
	hintText, hintTone := approvalModeHint(draft.ApprovalMode)

	uikit.Inset(c, uikit.InsetProps{Raised: true}).FillWidth().Padding(0).Clip().Children(func() {
		// Row 1: Key name
		ui.Column(c).FillWidth().Padding(t.Space.MD).Gap(t.Space.XS).Role(ui.RoleGroup).Label(locales.T("messageKeyName")).Children(func() {
			var name ui.Element
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.MD).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
					uikit.Text(c, locales.T("messageKeyName"), uikit.TextProps{Style: uikit.TextBody}).FontWeight(t.Font.Weight.Semibold).OnClick(func() { name.Focus() })
					uikit.Text(c, locales.T("messageUseASeparateKeyForEachClientSoYouCanDisableOrRevoke"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
				})
				name = uikit.Input(c, &draft.Name, uikit.InputProps{
					Label: locales.T("messageKeyName"), Placeholder: locales.T("messageForExampleClaudeDesktop"),
					Error: draft.NameError.String(), Handle: &draft.NameHandle,
				}).Width(t.Size.SettingsSelect * 4 / 3).Shrink(0)
			})
			if name.Changed() && !draft.NameError.Empty() {
				draft.NameError = locales.Text{}
				c.Invalidate()
			}
		})

		uikit.Divider(c).Background(uikit.Color(t.Color.Border.SettingsRow))

		// Row 2: Key-level default confirmation mode (3-way Segmented + contextual description)
		ui.Column(c).FillWidth().Padding(t.Space.MD).Gap(t.Space.SM).Role(ui.RoleGroup).Label(locales.T("mcpApprovalMode")).Children(func() {
			uikit.Text(c, locales.T("mcpApprovalMode"), uikit.TextProps{Style: uikit.TextBody}).FontWeight(t.Font.Weight.Semibold)
			uikit.Segmented(c.Key("key-approval-mode"), &modeIdx, []uikit.SegItem{
				{Label: locales.T("mcpApprovalModeWritesAndExec"), Icon: uikit.IconShield},
				{Label: locales.T("mcpApprovalModeAuto"), Icon: uikit.IconZap},
				{Label: locales.T("mcpApprovalModeAll"), Icon: uikit.IconLock},
			}, uikit.SegmentedProps{
				Fill:   true,
				Label:  locales.T("mcpApprovalMode"),
				Motion: v.motion(c),
			})
			if modes[modeIdx] != draft.ApprovalMode {
				draft.ApprovalMode = modes[modeIdx]
				c.Invalidate()
			}
			uikit.FieldMessage(c, hintText, uikit.FieldMessageProps{Tone: hintTone})
		})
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
	ui.Column(c).FillWidth().Gap(theme.SpaceSM).Children(func() {
		mcpKeySectionHeader(c, locales.T("messageConnectionPermissions"), locales.T("mcpConnectionPermissionsHint"), func() {
			tone := uikit.ToneNeutral
			if granted > 0 {
				tone = uikit.ToneAccent
			}
			uikit.Badge(c, locales.Named("mcpAuthorizedConnections", "granted", granted, "total", len(draft.Grants)), uikit.BadgeProps{Tone: tone}).Shrink(0)
		})
		filtering := len(draft.Grants) > mcpKeyFilterMin
		if filtering {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceMD).Children(func() {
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
		connModeOpts := v.connectionApprovalModeOptions(c)
		var rows []uikit.PermissionMatrixRow
		for idx := range draft.Grants {
			g := draft.Grants[idx]
			if filtering && ((draft.OnlyGranted && !draft.GrantedSnapshot[g.ConnectionID]) || (query != "" && !strings.Contains(strings.ToLower(g.Name+" "+g.Endpoint), query))) {
				continue
			}
			grantIdx := idx
			rows = append(rows, uikit.PermissionMatrixRow{
				ID: g.ConnectionID, Name: g.Name, Protocol: g.Protocol, Endpoint: g.Endpoint,
				Warning: locales.FromText(g.Warning).String(), Merged: len(g.Sources),
				SupportsFiles: g.SupportsFiles, SupportsSSH: g.SupportsSSH,
				AllowRead: g.AllowRead, AllowWrite: g.AllowWrite, AllowExec: g.AllowExec,
				ApprovalMode:    g.ApprovalMode,
				ApprovalOptions: connModeOpts,
				OnApprovalMode: func(mode string) {
					draft.Grants[grantIdx].SetApprovalMode(mode)
					c.Invalidate()
				},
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
					if !draft.Grants[i].AllowRead && !draft.Grants[i].AllowWrite && !draft.Grants[i].AllowExec {
						draft.Grants[i].SetApprovalMode("")
					}
					c.Invalidate()
					return
				}
			}
		})
		if execs > 0 {
			uikit.Banner(c, locales.Named("mcpCommandGrantWarning", "count", execs), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		} else {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
				uikit.Icon(c, uikit.IconInfo, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneSecondary})
				uikit.Text(c, locales.T("messageSshFileAccessUsesSftpCommandExecutionCanReadAndWriteRemoteFiles"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0)
			})
		}
	})
}

func (v *View) keyDirsSection(c *ui.Context, draft *mcpKeyModalDraft) {
	ui.Column(c).FillWidth().Gap(theme.SpaceSM).Children(func() {
		mcpKeySectionHeader(c, locales.T("messageLocalDirectories"), locales.T("mcpLocalDirsHint"), nil)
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
		uikit.Text(c, locales.T("messageRetainAuditHistoryAndTheKeyNameRecordedAtTheTime"), p)
		if isRevoke {
			uikit.Banner(c, locales.T("messageToSuspendAccessTemporarilyChooseDisableKeyPermanentRevocationCannotBeUndone"), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		if !dlg.Error.Empty() {
			uikit.Banner(c, dlg.Error.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		parts.ActionRow(locales.T("commonCancel"), btnLabel, uikit.ButtonProps{Variant: variant, Loading: busy, Motion: v.motion(c)}, func() {
			state := "disabled"
			if isRevoke {
				state = "revoked"
			}
			v.confirmKeyState(dlg.KeyID, state)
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
			input := uikit.Input(c, &v.state.hostDraft, uikit.InputProps{Label: locales.T("messageListeningHost"), Placeholder: desktopmcp.DefaultConfig().Host, Mono: true, DeferStyle: true})
			if input.Changed() {
				v.state.listenError = locales.Text{}
			}
			host, code := desktopmcp.ListenerHost(v.state.hostDraft)
			listenHost = host
			if code != "" {
				hostError = locales.T(string(code))
			}
			uikit.StyleFormControl(c, input, hostError)
			return input
		})
		uikit.FormRow(c, locales.T("messageListeningPort"), uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
			input := uikit.PortInput(c, &v.state.portDraft, uikit.InputProps{Label: locales.T("messageListeningPort"), Placeholder: strconv.Itoa(desktopmcp.DefaultConfig().Port)})
			if input.Changed() {
				v.state.listenError = locales.Text{}
			}
			return input
		})
		if !v.state.listenError.Empty() {
			uikit.Banner(c, v.state.listenError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		portNum, err := strconv.Atoi(v.state.portDraft)
		valid := hostError == "" && err == nil && desktopmcp.ValidPort(portNum)
		parts.ActionRow(locales.T("commonCancel"), locales.T("messageSaveConfiguration"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !valid, Loading: busy, Motion: v.motion(c)}, func() {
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
		uikit.Text(c, locales.T("mcpRetentionHint"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
			uikit.Text(c, locales.T("messageRetentionPeriod"), uikit.TextProps{Style: uikit.TextSmall})
			prev := v.state.retentionDays
			uikit.FilterChip(c, locales.T("messageKeepTheLast"), &v.state.retentionDays, []uikit.Option[string]{
				{Value: "7", Label: locales.T("messageDays")},
				{Value: "30", Label: locales.T("messageDays2")},
				{Value: "90", Label: locales.T("messageDays3")},
			}, uikit.FilterChipProps{Motion: v.motion(c), Key: "ret-days"}).Disabled(busy)
			if prev != v.state.retentionDays {
				days, err := strconv.Atoi(v.state.retentionDays)
				if err == nil {
					v.configureBackend(func(cfg *desktopmcp.Config) { cfg.RetentionDays = days })
				}
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
			autoPrune := v.state.autoPrune
			if uikit.Switch(c, &autoPrune, uikit.ToggleProps{Label: locales.T("mcpAutoPrune"), Disabled: busy, Motion: v.motion(c)}).Changed() {
				v.state.autoPrune = autoPrune
				v.configureBackend(func(cfg *desktopmcp.Config) { cfg.AutoPrune = autoPrune })
			}
			uikit.Text(c, locales.T("mcpAutoPrune"), uikit.TextProps{Style: uikit.TextSmall})
		})
		parts.ActionRow(locales.T("commonClose"), locales.T("messageCleanUpRecords"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: busy}, func() {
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
		ui.Row(c).FillWidth().Justify(ui.End).Gap(theme.SpaceSM).Children(func() {
			if uikit.Button(c, locales.T("messageDone2"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
				parts.Close()
			}
		})
	})
}

func auditStatus(c *ui.Context, item mcpAuditItem) {
	if item.Waiting {
		uikit.Badge(c, locales.T("mcpReviewWait"), uikit.BadgeProps{Tone: uikit.ToneWarning, Dot: true})
		return
	}
	uikit.StatusPill(c, item.Status)
}
