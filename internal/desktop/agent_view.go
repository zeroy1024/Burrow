package desktop

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type agentCardItem struct {
	block   *agentBlock
	running bool
	source  string
}

// agentCards draws an agent's record: a card for each operation, with the
// request and the output each in a panel of its own.
func (a *app) agentCards(c *ui.Context, view *agentView, contentWidth float32, scheme *termtheme.Scheme, colors uikit.TerminalColors) {
	items := make([]agentCardItem, 0, len(view.blocks))
	for _, block := range view.blocks {
		items = append(items, agentCardItem{
			block:   block,
			running: view.running[block.request.OperationID] == block && !block.queued,
		})
	}
	a.agentCardList(c, items, contentWidth, scheme, colors, false)
}

func (a *app) agentCardList(c *ui.Context, items []agentCardItem, contentWidth float32, scheme *termtheme.Scheme, colors uikit.TerminalColors, nativeSurface bool) {
	t := theme.Current()
	gap := t.Space.N10
	if nativeSurface {
		gap = 0
	}
	column := ui.Column(c).FillWidth().MinWidth(0).Gap(gap).Selectable()
	if contentWidth > 0 {
		side := t.C.Pane.ContentSide
		if nativeSurface {
			side = t.Space.N20
		}
		column.Width(max(1, contentWidth-2*side)).Shrink(0)
	}
	translucent := a.surfaceTranslucent(c)
	key := agentRecordPaletteKey{theme: t, scheme: scheme, colors: colors, native: nativeSurface, translucent: translucent}
	cache := ui.Local(column, "agent-record-palette", func() agentRecordPaletteCache {
		return agentRecordPaletteCache{}
	})
	if cache.key != key {
		if nativeSurface {
			cache.key, cache.palette = key, newNativeAgentRecordPalette(t, scheme, translucent)
		} else {
			cache.key, cache.palette = key, newAgentRecordPalette(scheme, colors)
		}
	}
	style := agentRecordStyle{agentRecordPalette: &cache.palette, selected: terminalSelection(column)}
	column.SelectionColor(uikit.Color(style.scheme.SelectionBg))
	column.Children(func() {
		for index, item := range items {
			if nativeSurface {
				a.agentTimelineStep(c, item.block, item.running, item.source, index == len(items)-1, &style)
			} else {
				a.agentCard(c, item.block, item.running, item.source, &style)
			}
		}
	})
	for _, build := range style.selectedParagraphs {
		build()
	}
}

func (a *app) selectedAgentView(views []*agentView) (*agentView, bool) {
	if len(views) == 0 {
		a.mcp.selectedAgentID = ""
		return nil, false
	}
	if a.mcp.selectedAgentID == agentAllSessionsID {
		if len(views) > 1 {
			for _, view := range views {
				view.unread = false
			}
			return nil, true
		}
		a.mcp.selectedAgentID = views[0].id
	}
	if selected := a.agents[a.mcp.selectedAgentID]; selected != nil {
		selected.unread = false
		return selected, false
	}
	selected := views[0]
	a.mcp.selectedAgentID = selected.id
	selected.unread = false
	return selected, false
}

func (a *app) mcpAgentSessionsTab(c *ui.Context) {
	t := theme.Current()
	views := a.sortedAgentViews()
	if len(views) == 0 {
		uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("mcp-agent-sessions-empty").Grow(1).MinHeight(0).FillWidth().Center().Children(func() {
			uikit.EmptyState(c, uikit.EmptyProps{
				IconName: uikit.IconBot,
				Title:    locales.AgentSessionsEmptyTitle(),
				Detail:   locales.AgentSessionsEmptyDetail(),
			})
		})
		return
	}
	selected, allMode := a.selectedAgentView(views)
	ui.Row(c).Key("mcp-agent-sessions").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Gap(t.C.Window.Gutter).Children(func() {
		a.agentSessionListCard(c, views, selected, allMode)
		uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("mcp-agent-session-detail").Grow(1).MinWidth(0).FillHeight().Children(func() {
			if allMode {
				a.agentAllSessionsPane(c, views)
			} else if selected != nil {
				a.agentSessionPane(c, selected)
			}
		})
	})
}

func (a *app) agentSessionListCard(c *ui.Context, views []*agentView, selected *agentView, allMode bool) {
	t := theme.Current()
	listWidth := max(t.C.Sider.Width, float32(276))
	totalOps := 0
	var runningViews, idleViews []*agentView
	for _, view := range views {
		totalOps += len(view.blocks)
		if len(view.running) > 0 {
			runningViews = append(runningViews, view)
		} else {
			idleViews = append(idleViews, view)
		}
	}

	translucent := a.surfaceTranslucent(c)
	uikit.Card(c, a.cardProps(c, uikit.CardSidebar)).Key("mcp-agent-list-card").Width(listWidth).Shrink(0).FillHeight().Children(func() {
		// Card title header (matches Gateway / SSH sidebar cards)
		ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.N14, t.Space.N14, t.Space.N10, t.Space.N16).
			AlignItems(ui.Center).Gap(t.Space.N8).Children(func() {
			uikit.Text(c, locales.TrayAgentSessions(), uikit.TextProps{Style: uikit.TextHeadline}).Grow(1)
			uikit.Count(c, len(views), uikit.CountProps{})
		})

		listBox := ui.Box(c).Key("mcp-agent-list-body").Grow(1).MinHeight(0).FillWidth().Clip()
		listBox.Children(func() {
			viewport := ui.Scroll(c.Key("mcp-agent-list-scroll")).TrackScroll(&a.mcp.agentListScroll).Fill().MinHeight(0).
				Padding(0, t.Space.N8, t.Space.N8, t.Space.N8).Label(locales.AgentSessionsListLabel())
			viewport.Children(func() {
				ui.Column(c).FillWidth().Gap(t.Space.N2).Children(func() {
					if len(views) > 1 {
						runningTotal := a.agentRunningCount()
						allRow, allText := uikit.ListRowWithText(c, uikit.ListRowProps{
							Key: agentAllSessionsID, Label: locales.AgentSessionsAllActivity(),
							OnGlass: translucent, Selected: allMode, Focused: true, PaddingY: t.Space.N8,
						})
						allRow.AlignItems(ui.Center).Children(func() {
							tileBg := theme.WithAlpha(t.Color.Accent.Default, .12)
							if allMode {
								if translucent {
									tileBg = t.Color.Glass.SelectedTile
								} else {
									tileBg = t.Color.Surface.Card
								}
							}
							uikit.IconTile(c, uikit.IconTileProps{Background: tileBg}, func() {
								uikit.Icon(c, uikit.IconActivity, uikit.IconProps{Tone: uikit.ToneAccent})
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.N2).PassThrough().Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N6).AlignItems(ui.Center).PassThrough().Children(func() {
									uikit.Text(c, locales.AgentSessionsAllActivity(), uikit.TextProps{Style: uikit.TextBodyStrong}).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									if runningTotal > 0 {
										agentRowRunningIndicator(c, allMode, translucent)
									}
								})
								allText(c, locales.AgentSessionsSummary(len(views), totalOps), uikit.TextProps{
									Style: uikit.TextCaption, Tone: uikit.ToneSecondary,
								}).SingleLine().Ellipsis("…").FontFeatures("tnum").PassThrough()
							})
						})
						if allRow.Clicked() {
							a.mcp.selectedAgentID = agentAllSessionsID
							for _, view := range views {
								view.unread = false
							}
						}
					}
					groupHeader := func(title string, count int) {
						ui.Row(c).FillWidth().Padding(t.Space.N12, t.Space.N8, t.Space.N4, t.Space.N8).AlignItems(ui.Center).Children(func() {
							uikit.Text(c, title, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).
								FontWeight(t.Font.Weight.Medium).Grow(1)
							uikit.Text(c, fmt.Sprintf("%d", count), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).
								FontFeatures("tnum")
						})
					}
					renderSessionRow := func(view *agentView) {
						h := view.endpoint
						isRunning := len(view.running) > 0
						isSelected := !allMode && selected == view
						row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
							Key: view.id, Label: h.name,
							OnGlass: translucent, Selected: isSelected, Focused: true, PaddingY: t.Space.N8,
						})
						row.AlignItems(ui.Center).Children(func() {
							tileProps := uikit.IconTileProps{}
							iconTone := uikit.ToneNeutral
							if isRunning {
								tileProps.Background = theme.WithAlpha(t.Color.Accent.Default, .12)
								iconTone = uikit.ToneAccent
							}
							if isSelected {
								if translucent {
									tileProps.Background = t.Color.Glass.SelectedTile
								} else {
									tileProps.Background = t.Color.Surface.Card
								}
							}
							uikit.IconTile(c, tileProps, func() {
								uikit.Icon(c, agentSessionIcon(h.protocol), uikit.IconProps{Tone: iconTone})
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.N2).PassThrough().Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N6).AlignItems(ui.Center).PassThrough().Children(func() {
									uikit.Text(c, h.name, uikit.TextProps{Style: uikit.TextBodyStrong}).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									switch {
									case isRunning:
										agentRowRunningIndicator(c, isSelected, translucent)
									case view.unread:
										ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
											Background(uikit.Color(t.Color.Accent.Default)).Shrink(0).PassThrough()
									case !view.last.IsZero():
										rowText(c, view.last.Local().Format("15:04"), uikit.TextProps{
											Style: uikit.TextCaption, Tone: uikit.ToneTertiary,
										}).SingleLine().FontFeatures("tnum").Shrink(0).PassThrough()
									}
								})
								ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N6).AlignItems(ui.Center).PassThrough().Children(func() {
									rowText(c, view.keyName, uikit.TextProps{
										Style: uikit.TextCaption, Tone: uikit.ToneSecondary,
									}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									uikit.Count(c, len(view.blocks), uikit.CountProps{Style: uikit.CountQuiet})
								})
							})
						})
						if row.Clicked() {
							a.mcp.selectedAgentID = view.id
							view.unread = false
						}
						menu := []uikit.MenuEntry{
							{
								ID: "audit", Label: locales.AgentSessionsViewAudit(), Icon: uikit.IconDocument,
								OnChoose: func() { a.openMCPAuditForAgent(view) },
							},
							{ID: "sep", Separator: true},
							{
								ID: "clear", Label: locales.AgentSessionsClearRecord(), Icon: uikit.IconTrash,
								Danger: true, Disabled: isRunning,
								OnChoose: func() { a.clearAgentSession(view) },
							},
						}
						uikit.ContextMenuOn(c, row, menu, uikit.MotionOverride(a.reduceMotion(c)))
					}
					if len(runningViews) > 0 {
						groupHeader(locales.MessageInProgress(), len(runningViews))
						for _, view := range runningViews {
							renderSessionRow(view)
						}
					}
					if len(idleViews) > 0 {
						groupHeader(locales.AgentSessionsRecent(), len(idleViews))
						for _, view := range idleViews {
							renderSessionRow(view)
						}
					}
				})
			})
			uikit.Scrollbars(c, listBox, viewport, &a.mcp.agentListScroll, uikit.ScrollbarProps{
				Label: locales.AgentSessionsScrollbar(), State: &a.mcp.agentListBar,
			})
		})
	})
}

func agentRowRunningIndicator(c *ui.Context, selected, onGlass bool) {
	t := theme.Current()
	bg := t.Color.Surface.Card
	if onGlass {
		bg = t.Color.Glass.SidebarBackdrop
		if selected {
			bg = theme.Composite(t.C.ListRow.BgSelectedOnGlass, bg)
		}
	} else if selected {
		bg = theme.Composite(t.C.FilePaneFocus.SelBgActive, t.Color.Surface.Card)
	}
	ink := theme.EnsureContrast(t.Color.Accent.Default, bg, 4.5)
	ui.Row(c).Gap(t.Space.N4).AlignItems(ui.Center).Shrink(0).Role(ui.RoleStatus).Label(locales.MessageRunning()).PassThrough().Children(func() {
		ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
			Background(uikit.Color(t.Color.Accent.Default)).Shrink(0).PassThrough()
		ui.Text(c, locales.MessageRunning()).FontSize(t.Font.Size.Caption).FontWeight(t.Font.Weight.Medium).
			TextColor(uikit.Color(ink)).SingleLine().PassThrough()
	})
}

func agentFeedScheme(t *theme.Theme) *termtheme.Scheme {
	name := termtheme.DefaultLight
	if t.IsDark {
		name = termtheme.DefaultDark
	}
	if scheme, ok := termtheme.Lookup(name); ok {
		return scheme
	}
	return termtheme.Current()
}

func (a *app) agentSessionPane(c *ui.Context, view *agentView) {
	h := view.endpoint
	items := make([]agentCardItem, 0, len(view.blocks))
	for _, block := range view.blocks {
		items = append(items, agentCardItem{
			block:   block,
			running: view.running[block.request.OperationID] == block && !block.queued,
		})
	}
	protocol := strings.ToUpper(h.protocol)
	if protocol == "" {
		protocol = "SSH"
	}
	a.renderAgentDetail(c, agentDetailProps{
		key:         view.id,
		icon:        agentSessionIcon(h.protocol),
		title:       h.name,
		protocol:    protocol,
		endpoint:    agentEndpointLabel(h),
		operator:    fmt.Sprintf(locales.AgentSessionOperatedBy(), view.keyName),
		opCount:     len(items),
		running:     len(view.running) > 0,
		scroll:      &view.scroll,
		widthRef:    &view.contentWidth,
		items:       items,
		sessionView: view,
	})
}

func (a *app) agentAllSessionsPane(c *ui.Context, views []*agentView) {
	items := make([]agentCardItem, 0)
	runningAny := false
	for _, view := range views {
		if len(view.running) > 0 {
			runningAny = true
		}
		source := view.endpoint.name
		if view.keyName != "" {
			source += " · " + view.keyName
		}
		for _, block := range view.blocks {
			items = append(items, agentCardItem{
				block:   block,
				running: view.running[block.request.OperationID] == block && !block.queued,
				source:  source,
			})
		}
	}
	slices.SortStableFunc(items, func(left, right agentCardItem) int {
		if order := left.block.request.At.Compare(right.block.request.At); order != 0 {
			return order
		}
		return strings.Compare(left.block.request.OperationID, right.block.request.OperationID)
	})
	if over := len(items) - agentBlockLimit; over > 0 {
		items = items[over:]
	}
	a.renderAgentDetail(c, agentDetailProps{
		key:      agentAllSessionsID,
		icon:     uikit.IconActivity,
		title:    locales.AgentSessionsAllActivity(),
		endpoint: locales.AgentSessionsSummary(len(views), len(items)),
		operator: locales.AgentSessionReadOnly(),
		opCount:  len(items),
		running:  runningAny,
		scroll:   &a.mcp.agentAllScroll,
		widthRef: &a.mcp.agentAllWidth,
		items:    items,
	})
}

type agentDetailProps struct {
	key         any
	icon        uikit.IconName
	title       string
	protocol    string
	endpoint    string
	operator    string
	opCount     int
	running     bool
	scroll      *terminalScrollState
	widthRef    *float32
	items       []agentCardItem
	sessionView *agentView
}

func (a *app) renderAgentDetail(c *ui.Context, props agentDetailProps) {
	t := theme.Current()
	prefs := a.terminal.prefs
	scheme := agentFeedScheme(t)
	colors := uikit.TerminalColors{
		Background:       t.Color.Surface.Card,
		ChromeBackground: t.Color.Surface.Card,
		Foreground:       t.Color.Text.Primary,
		Selection:        scheme.SelectionBg,
	}

	// 1. Detail card header (matches Gateway .d-head proportions)
	ui.Row(c).Key("agent-detail-header").FillWidth().Shrink(0).
		Padding(t.Space.N14, t.Space.N20).Gap(t.Space.N12).AlignItems(ui.Center).
		BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).Children(func() {
		tileProps := uikit.IconTileProps{Size: uikit.SizeLg}
		iconTone := uikit.ToneNeutral
		if props.running || props.sessionView == nil {
			tileProps.Background = theme.WithAlpha(t.Color.Accent.Default, .12)
			iconTone = uikit.ToneAccent
		}
		uikit.IconTile(c, tileProps, func() {
			uikit.Icon(c, props.icon, uikit.IconProps{Tone: iconTone})
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.N2).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, props.title, uikit.TextProps{Style: uikit.TextHeadline}).SingleLine().Ellipsis("…")
				if props.protocol != "" {
					uikit.Badge(c, props.protocol, uikit.BadgeProps{Tone: uikit.ToneMuted}).
						Radius(t.Radius.ControlSm).Font(strings.Join(t.Font.Family.Mono, ", "))
				}
				if props.running {
					uikit.Spinner(c, uikit.SpinnerProps{
						Size:   uikit.SizeXs,
						Tone:   uikit.ToneAccent,
						Label:  locales.MessageRunning(),
						Motion: uikit.MotionOverride(a.reduceMotion(c)),
					})
					uikit.Badge(c, locales.MessageRunning(), uikit.BadgeProps{Tone: uikit.ToneAccent, Dot: true})
				} else {
					uikit.Badge(c, locales.AgentSessionsReadOnlyBadge(), uikit.BadgeProps{Tone: uikit.ToneMuted})
				}
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
				if props.endpoint != "" {
					style := uikit.TextMono
					if props.sessionView == nil {
						style = uikit.TextFootnote
					}
					uikit.Text(c, props.endpoint, uikit.TextProps{Style: style, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
				}
				if props.sessionView != nil {
					uikit.Text(c, "·", uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
					statusLabel := locales.AgentSessionReadOnly() + " " + props.operator
					ui.Row(c).Gap(t.Space.N4).AlignItems(ui.Center).Role(ui.RoleStatus).Label(statusLabel).Children(func() {
						uikit.Icon(c, uikit.IconLock, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary}).PassThrough()
						uikit.Text(c, props.operator, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).SingleLine().PassThrough()
					})
					uikit.Text(c, "·", uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
					uikit.Text(c, locales.AgentSessionsOpCount(props.opCount), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).
						SingleLine().FontFeatures("tnum")
				}
			})
		})
		if props.sessionView != nil {
			ui.Row(c).Gap(t.Space.N6).Shrink(0).AlignItems(ui.Center).Children(func() {
				if uikit.Button(
					c,
					locales.AgentSessionsViewAudit(),
					uikit.ButtonProps{Size: uikit.SizeSm, Icon: uikit.IconDocument},
				).Clicked() {
					a.openMCPAuditForAgent(props.sessionView)
				}
				if uikit.IconButton(
					c,
					uikit.IconTrash,
					uikit.IconButtonProps{
						Key:      "clear-agent-session",
						Label:    locales.AgentSessionsClearRecord(),
						Variant:  uikit.IconFilled,
						Size:     uikit.SizeSm,
						Disabled: props.running,
					},
				).Clicked() {
					a.clearAgentSession(props.sessionView)
				}
			})
		}
	})

	// 2. Scrollable timeline feed
	feedFrame := ui.Box(c).Key(props.key).Grow(1).MinHeight(0).FillWidth().Clip()
	if width := feedFrame.Bounds().W; width > 0 && *props.widthRef != width {
		if props.scroll.offset.Y >= props.scroll.offset.MaxY {
			props.scroll.offset.Y = math.MaxFloat32
		}
		*props.widthRef = width
	}
	feedFrame.Children(func() {
		output := ui.Scroll(c.Key("output")).Fill().MinWidth(0).MinHeight(0).
			Focusable().FocusRing(false).
			TrackScroll(&props.scroll.offset).
			Padding(t.Space.N18, t.Space.N20).
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
			TextColor(uikit.Color(t.Color.Text.Primary)).SelectionColor(uikit.Color(scheme.SelectionBg)).Cache()
		output.Children(func() {
			a.agentCardList(c, props.items, *props.widthRef, scheme, colors, true)
		})
		uikit.Scrollbars(c, feedFrame, output, &props.scroll.offset, uikit.ScrollbarProps{
			Label: locales.AgentSessionsScrollbar(), State: &props.scroll.scrollbarState,
		})
	})
}

// agentActivityToggle renders a compact AI activity indicator button in the
// SSH and Files titlebars whenever AI sessions exist in this run.
func (a *app) agentActivityToggle(c *ui.Context) {
	if len(a.agents) == 0 {
		a.agentPopoverOpen = false
		return
	}
	t := theme.Current()
	running := a.agentRunningCount()
	unread := a.agentUnreadCount()
	label := locales.AgentSessionsTotalCount(len(a.agents))
	if running > 0 {
		label = locales.AgentSessionsRunningCount(running)
	}
	button := uikit.IconButton(c, botIcon, uikit.IconButtonProps{
		Key: "agent-activity-toggle", Label: label, Variant: uikit.IconOnWindow,
		On: &a.agentPopoverOpen, Disabled: a.activeSection() == sectionSettings,
	}).Expanded(a.agentPopoverOpen)

	dotTarget := float32(0)
	if (running > 0 || unread > 0) && !a.agentPopoverOpen {
		dotTarget = 1
	}
	if opacity := uikit.Visual(button, "agent-activity-dot", dotTarget, t.C.IconButton.Transition); opacity > 0 {
		button.DrawOver(func(p *ui.Painter, r ui.Rect) {
			size := t.Size.DotSm
			p.Fill(ui.Rect{X: r.X + r.W - size - t.Space.N2, Y: r.Y + t.Space.N2, W: size, H: size},
				uikit.Color(t.Color.Accent.Default).Alpha(opacity), size/2)
		})
	}

	var listViewport ui.Element
	var listScroll *ui.ScrollState
	panel := uikit.Popover(c, button, &a.agentPopoverOpen, uikit.PopoverProps{
		Width:     t.C.TrayPanel.Width,
		Placement: uikit.PlacementBottomEnd,
		Label:     locales.TrayAgentSessions(),
		Motion:    uikit.MotionOverride(a.reduceMotion(c)),
	}, func() {
		views := a.sortedAgentViews()
		ui.Row(c).FillWidth().Padding(t.Space.N4, t.Space.N6, t.Space.N6, t.Space.N6).AlignItems(ui.Center).Gap(t.Space.N6).Children(func() {
			uikit.Text(c, locales.TrayAgentSessions(), uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Count(c, len(views), uikit.CountProps{})
			ui.Spacer(c)
			if uikit.Button(c, locales.AgentSessionsOpenInMcp(), uikit.ButtonProps{
				Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
			}).Clicked() {
				a.revealAgentSession(nil)
			}
		})
		translucent := a.surfaceTranslucent(c)
		sep := uikit.Divider(c)
		if translucent {
			sep.Background(uikit.Color(t.Color.Border.OnGlass))
		}
		listViewport = ui.Scroll(c.Key("agent-popover-scroll")).FillWidth().MinHeight(0).
			MaxHeight(t.C.TrayPanel.SessionListMaxHeight).Padding(t.Space.N4, 0, 0, 0)
		listScroll = ui.Local(listViewport, "agent-popover-scroll-state", func() ui.ScrollState { return ui.ScrollState{} })
		listViewport.TrackScroll(listScroll).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Space.N2).Children(func() {
				for _, view := range views {
					h := view.endpoint
					isRunning := len(view.running) > 0
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: view.id, Label: h.name, OnGlass: translucent, PaddingY: t.Space.N6,
					})
					row.AlignItems(ui.Center).Children(func() {
						tileProps := uikit.IconTileProps{}
						iconTone := uikit.ToneNeutral
						if isRunning {
							tileProps.Background = theme.WithAlpha(t.Color.Accent.Default, .12)
							iconTone = uikit.ToneAccent
						}
						uikit.IconTile(c, tileProps, func() {
							uikit.Icon(c, agentSessionIcon(h.protocol), uikit.IconProps{Tone: iconTone})
						})
						ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.N2).PassThrough().Children(func() {
							uikit.Text(c, h.name, uikit.TextProps{Style: uikit.TextBodyStrong}).
								SingleLine().Ellipsis("…").PassThrough()
							rowText(c, view.keyName, uikit.TextProps{
								Style: uikit.TextCaption, Tone: uikit.ToneSecondary,
							}).SingleLine().Ellipsis("…").PassThrough()
						})
						switch {
						case isRunning:
							agentRowRunningIndicator(c, false, translucent)
						case view.unread:
							ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
								Background(uikit.Color(t.Color.Accent.Default)).Shrink(0)
						}
					})
					if row.Clicked() {
						a.revealAgentSession(view)
					}
				}
			})
		})
	})
	if listViewport.ID() != 0 {
		uikit.Scrollbars(c, panel, listViewport, listScroll, uikit.ScrollbarProps{
			Label: locales.AgentSessionsScrollbar(),
		})
	}
}

func agentSessionIcon(protocol string) uikit.IconName {
	switch strings.ToLower(protocol) {
	case "sftp", "ftp", "ftps":
		return uikit.IconFiles
	default:
		return uikit.IconTerminal
	}
}

func agentToolIcon(tool string) uikit.IconName {
	switch tool {
	case "ssh_exec":
		return uikit.IconTerminal
	case "files_upload":
		return uikit.IconUpload
	case "files_download":
		return uikit.IconDownload
	case "files_list":
		return uikit.IconFolder
	case "files_write":
		return uikit.IconEdit
	default:
		return uikit.IconDocument
	}
}

func agentEndpointHost(h host) string {
	if h.user != "" {
		return h.user + "@" + h.address
	}
	return h.address
}

func agentEndpointLabel(h host) string {
	if h.port > 0 {
		if h.user != "" {
			return fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port)
		}
		return fmt.Sprintf("%s:%d", h.address, h.port)
	}
	return agentEndpointHost(h)
}

func agentLinesPlainText(lines []terminalLine) string {
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		for _, span := range line {
			b.WriteString(span.Text)
		}
	}
	return b.String()
}

type agentStatusColors struct {
	bg, ink, detail, dot, border color.NRGBA
}

type agentRecordPaletteKey struct {
	theme       *theme.Theme
	scheme      *termtheme.Scheme
	colors      uikit.TerminalColors
	native      bool
	translucent bool
}

type agentRecordPaletteCache struct {
	key     agentRecordPaletteKey
	palette agentRecordPalette
}

type agentRecordPalette struct {
	scheme               termtheme.Scheme
	background           color.NRGBA
	title, caption, icon color.NRGBA
	cardTint, headerTint color.NRGBA
	panelTint            color.NRGBA
	cardBorder           color.NRGBA
	divider              color.NRGBA
	panelBorder          color.NRGBA
	sourceBg             color.NRGBA
	promptInk            color.NRGBA
	railColor            color.NRGBA
	native               bool
	badges               [uikit.ToneMuted + 1]agentStatusColors
}

type agentRecordStyle struct {
	*agentRecordPalette
	selected           map[uint64]ui.SelectedText
	selectedParagraphs []func()
	keyboardFocused    bool
}

func newNativeAgentRecordPalette(t *theme.Theme, scheme *termtheme.Scheme, translucent bool) agentRecordPalette {
	cardBg := t.Color.Surface.Card
	boxBg := t.Color.Surface.Sunken
	paintBg := boxBg
	if translucent {
		paintBg = t.Color.Glass.Inset
		boxBg = theme.Composite(paintBg, cardBg)
	}
	palette := agentRecordPalette{
		scheme:      *scheme,
		background:  boxBg,
		cardTint:    paintBg,
		headerTint:  paintBg,
		panelTint:   paintBg,
		cardBorder:  t.Color.Border.Control,
		divider:     t.Color.Border.Control,
		panelBorder: t.Color.Border.Control,
		sourceBg:    t.Color.Surface.Control,
		promptInk:   theme.EnsureContrast(t.Color.Accent.Default, boxBg, 4.5),
		railColor:   t.Color.Border.Control,
		title:       t.Color.Text.Primary,
		caption:     theme.EnsureContrast(t.Color.Text.Secondary, boxBg, 4.5),
		icon:        t.Color.Icon.Default,
		native:      true,
	}
	palette.scheme.Background = boxBg
	palette.scheme.Foreground = t.Color.Text.Primary
	palette.scheme.SelectionBg = theme.Composite(scheme.SelectionBg, boxBg)
	palette.scheme.SelectionFg = theme.EnsureContrast(scheme.SelectionFg, palette.scheme.SelectionBg, 4.5)
	for _, tone := range []uikit.Tone{uikit.ToneMuted, uikit.ToneAccent, uikit.ToneSuccess, uikit.ToneWarning, uikit.ToneDanger} {
		_, text, dot := uikit.BadgeColors(t, tone)
		badgeBg := theme.Composite(theme.WithAlpha(dot, .14), cardBg)
		palette.badges[tone] = agentStatusColors{
			bg:     badgeBg,
			ink:    theme.EnsureContrast(text, badgeBg, 4.5),
			detail: theme.EnsureContrast(text, badgeBg, 4.5),
			dot:    dot,
			border: theme.Composite(theme.WithAlpha(dot, .34), cardBg),
		}
	}
	return palette
}

func newAgentRecordPalette(scheme *termtheme.Scheme, colors uikit.TerminalColors) agentRecordPalette {
	background := colors.ChromeBackground
	surface := terminalSurface(background)
	alpha := float64(colors.Foreground.A) / 255
	tint := theme.WithAlpha(colors.Foreground, .05*alpha)
	cardBg := theme.Composite(tint, background)
	if colors.Background.A < 255 {
		tint = cardBg
	}
	panelBg := theme.Composite(theme.WithAlpha(colors.Foreground, .06*alpha), cardBg)
	palette := agentRecordPalette{
		scheme:      *scheme,
		background:  background,
		cardTint:    tint,
		headerTint:  tint,
		panelTint:   theme.WithAlpha(colors.Foreground, .06*alpha),
		cardBorder:  theme.WithAlpha(colors.Foreground, .10*alpha),
		divider:     theme.WithAlpha(colors.Foreground, .08*alpha),
		panelBorder: theme.WithAlpha(colors.Foreground, .08*alpha),
		sourceBg:    theme.WithAlpha(colors.Foreground, .08*alpha),
		promptInk:   theme.EnsureContrast(surface.Color.Accent.Default, panelBg, 4.5),
		railColor:   theme.WithAlpha(colors.Foreground, .12*alpha),
		title:       theme.EnsureContrast(surface.Color.Text.Primary, cardBg, 4.5),
		caption:     theme.EnsureContrast(surface.Color.Text.Secondary, cardBg, 4.5),
		icon:        theme.EnsureContrast(surface.Color.Icon.Default, cardBg, 3),
	}
	palette.scheme.SelectionBg = theme.Composite(scheme.SelectionBg, cardBg)
	palette.scheme.SelectionFg = theme.EnsureContrast(scheme.SelectionFg, palette.scheme.SelectionBg, 4.5)
	for _, tone := range []uikit.Tone{uikit.ToneMuted, uikit.ToneAccent, uikit.ToneSuccess, uikit.ToneWarning, uikit.ToneDanger} {
		_, text, dot := uikit.BadgeColors(surface, tone)
		badgeBg := theme.Composite(theme.WithAlpha(dot, .16), cardBg)
		palette.badges[tone] = agentStatusColors{
			bg:     badgeBg,
			ink:    theme.EnsureContrast(text, badgeBg, 4.5),
			detail: theme.EnsureContrast(text, cardBg, 4.5),
			dot:    dot,
			border: theme.Composite(theme.WithAlpha(dot, .28), cardBg),
		}
	}
	return palette
}

func (style *agentRecordStyle) label(c *ui.Context, label string) ui.Element {
	if len(style.selected) == 0 {
		return ui.Text(c, label)
	}
	paragraph := ui.RichText(c)
	style.buildParagraph(paragraph, func(selection ui.SelectedText) {
		if selection.Start < selection.End && strings.HasPrefix(label, selection.Text) {
			spans := appendTerminalSelection(nil, ui.Span{Text: label}, selection.Start, selection.End, &style.scheme)
			ui.RichText(c, spans...)
			return
		}
		ui.Text(c, label)
	})
	return paragraph
}

func (style *agentRecordStyle) buildParagraph(paragraph ui.Element, build func(ui.SelectedText)) {
	if len(style.selected) != 0 {
		// FocusWithin keeps its last descendant when the window loses the
		// keyboard. Check the paragraphs themselves before coloring any
		// selected text, as the focused paragraph can follow other selected text.
		style.keyboardFocused = style.keyboardFocused || paragraph.Focused()
		selection := style.selected[paragraph.ID()]
		if selection.Start < selection.End {
			style.selectedParagraphs = append(style.selectedParagraphs, func() {
				paragraph.Children(func() {
					if !style.keyboardFocused {
						selection = ui.SelectedText{}
					}
					build(selection)
				})
			})
			return
		}
	}
	paragraph.Children(func() { build(ui.SelectedText{}) })
}

func agentCardTone(block *agentBlock, running bool) uikit.Tone {
	if running {
		return uikit.ToneAccent
	}
	if len(block.results) == 0 {
		return uikit.ToneMuted
	}
	return agentResultTone(block.results[len(block.results)-1])
}

func agentStepIcon(block *agentBlock, running bool) uikit.IconName {
	if running {
		return agentToolIcon(block.request.Tool)
	}
	if len(block.results) == 0 {
		return agentToolIcon(block.request.Tool)
	}
	last := block.results[len(block.results)-1]
	if last.exitCode != nil && *last.exitCode != 0 {
		return uikit.IconAlertCircle
	}
	switch last.status {
	case "completed":
		return uikit.IconCheck
	case "intercepted", "partial_intercepted":
		return uikit.IconShield
	case "failed", "timed_out", "permission_denied", "partial_failed":
		return uikit.IconAlertCircle
	default:
		return agentToolIcon(block.request.Tool)
	}
}

// agentTimelineStep renders one MCP operation in the native timeline layout:
// a left semantic status rail connected between steps, a step title header
// aligned with the node, and a crisp bordered execution card underneath.
func (a *app) agentTimelineStep(c *ui.Context, block *agentBlock, running bool, source string, last bool, style *agentRecordStyle) {
	t := theme.Current()
	prefs := a.terminal.prefs
	request := block.request
	family := strings.Join(t.Font.Family.Ui, ", ")
	cardTone := agentCardTone(block, running)
	accent := style.badges[cardTone]

	caption := func(text string) ui.Element {
		return style.label(c, text).Font(family).FontSize(t.Font.Size.Caption).TextColor(uikit.Color(style.caption)).SingleLine().Shrink(0)
	}
	renderLines := func(key string, lines []terminalLine, prefix string, textBG color.NRGBA) {
		lineStyle := terminalTextStyle{background: uikit.Color(textBG), boldIsBright: prefs.BoldIsBright}
		ui.Row(c).Key(key).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Start).Children(func() {
			if prefix != "" {
				ui.Text(c, prefix).Font(strings.Join(t.Font.Family.Mono, ", ")).FontSize(prefs.FontSize).
					FixedLineHeight(prefs.LineHeight).TextColor(uikit.Color(style.promptInk)).Shrink(0).PassThrough()
			}
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				for _, line := range lines {
					paragraph := ui.RichText(c).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
					style.buildParagraph(paragraph, func(selection ui.SelectedText) {
						ui.RichText(c, terminalSpans(line, &style.scheme, lineStyle, selection.Start, selection.End)...)
					})
				}
			})
		})
	}

	ui.Row(c).Key(request.OperationID).FillWidth().MinWidth(0).Gap(t.Space.N12).AlignItems(ui.Stretch).Children(func() {
		// Left vertical timeline node & rail
		ui.Column(c).Width(24).Shrink(0).AlignItems(ui.Center).Children(func() {
			node := ui.Box(c).Size(24, 24).Radius(12).Background(uikit.Color(accent.bg)).
				Border(t.Size.Hairline, uikit.Color(accent.border)).Center().Shrink(0)
			node.Children(func() {
				if running {
					uikit.Spinner(c, uikit.SpinnerProps{
						Size:   uikit.SizeXs,
						Tone:   uikit.ToneAccent,
						Label:  locales.MessageRunning(),
						Motion: uikit.MotionOverride(a.reduceMotion(c)),
					})
				} else {
					ui.Icon(c, uikit.IconSVG(agentStepIcon(block, false))).
						Size(t.C.IconButton.IconSizeXs, t.C.IconButton.IconSizeXs).
						TextColor(uikit.Color(accent.ink)).PassThrough()
				}
			})
			if !last {
				ui.Box(c).Width(1.5).Grow(1).MinHeight(t.Space.N12).Margin(t.Space.N4, 0, t.Space.N4, 0).
					Background(uikit.Color(style.railColor))
			}
		})

		// Right step header + crisp elevated execution box
		bottomPad := t.Space.N18
		if last {
			bottomPad = 0
		}
		ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, bottomPad, 0).Gap(t.Space.N8).Children(func() {
			// Step header aligned with the 24px timeline node
			ui.Row(c).FillWidth().MinWidth(0).MinHeight(24).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
				style.label(c, mcpActionName(request.Tool)).Font(family).FontSize(t.Font.Size.Body).
					FontWeight(t.Font.Weight.Semibold).TextColor(uikit.Color(style.title)).SingleLine().Shrink(0)
				if source != "" {
					ui.Row(c).Height(t.C.Badge.HeightSm).Padding(0, t.Space.N6).Radius(t.Radius.ControlSm).
						Background(uikit.Color(style.sourceBg)).AlignItems(ui.Center).Shrink(0).Children(func() {
						caption(source)
					})
				}
				caption(request.At.Local().Format(time.TimeOnly)).FontFeatures("tnum")
				ui.Spacer(c)
				if running {
					style.pill(c, locales.MessageRunning(), uikit.ToneAccent, true)
				}
				for index, result := range block.results {
					caption(result.elapsed.Round(10 * time.Millisecond).String()).FontFeatures("tnum")
					style.pill(c.Key(index), agentResultLabel(result), agentResultTone(result), false)
				}
			})

			// Unified sunken execution container (matches uikit.CodeBlock / uikit.Inset)
			borderColor := style.cardBorder
			if running {
				borderColor = accent.border
			}
			box := ui.Column(c).FillWidth().MinWidth(0).Radius(t.Radius.Control).
				Background(uikit.Color(style.panelTint)).
				Border(t.Size.Hairline, uikit.Color(borderColor)).Clip()
			box.Children(func() {
				tagBg := theme.Composite(theme.WithAlpha(t.Color.Text.Primary, .06), style.panelTint)
				sectionTag := func(label string) {
					ui.Row(c).Height(20).Padding(0, t.Space.N6).Radius(t.Radius.ControlSm).
						Background(uikit.Color(tagBg)).AlignItems(ui.Center).Shrink(0).Children(func() {
						caption(label)
					})
				}

				// Input section
				requestText := agentRequestText(request)
				ui.Column(c).FillWidth().MinWidth(0).Padding(t.Space.N10, t.Space.N12).Gap(t.Space.N6).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
						sectionTag(locales.AgentSessionInput())
						ui.Spacer(c)
						if requestText != "" {
							if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{
								Key: "copy-input", Label: locales.CommonCopy() + locales.AgentSessionInput(), Size: uikit.SizeXs,
							}).Clicked() {
								mygo.Clipboard.WriteText(requestText)
							}
						}
					})
					var input []terminalLine
					for line := range strings.SplitSeq(requestText, "\n") {
						input = append(input, terminalLine{{Text: line, Bold: true}})
					}
					prefix := ""
					if request.Tool == "ssh_exec" {
						prefix = "$"
					}
					renderLines("input", input, prefix, style.background)
				})

				// Error / policy interception strip
				for index, result := range block.results {
					if result.detail == "" || result.exitCode != nil {
						continue
					}
					text := strings.Join(strings.Fields(agentText(result.detail)), " ")
					tone := agentResultTone(result)
					colors := style.badges[tone]
					calloutIcon := uikit.IconAlertCircle
					if result.status == "intercepted" || result.status == "partial_intercepted" {
						calloutIcon = uikit.IconShield
					}
					ui.Row(c.Key(index)).FillWidth().MinWidth(0).
						Background(uikit.Color(colors.bg)).
						BorderWidth(t.Size.Hairline, 0, 0, 0).BorderColor(uikit.Color(colors.border)).
						Padding(t.Space.N8, t.Space.N12).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSVG(calloutIcon)).Size(t.Size.IconSm, t.Size.IconSm).
							TextColor(uikit.Color(colors.ink)).Shrink(0).PassThrough()
						style.label(c, text).Font(family).FontSize(t.Font.Size.Footnote).
							TextColor(uikit.Color(colors.detail)).Grow(1).MinWidth(0)
					})
				}

				// Output section (identical background, header, and body geometry as Input)
				lines := append(block.lines[:len(block.lines):len(block.lines)], block.tail()...)
				if len(lines) == 0 {
					return
				}
				ui.Column(c).FillWidth().MinWidth(0).
					BorderWidth(t.Size.Hairline, 0, 0, 0).BorderColor(uikit.Color(style.divider)).
					Padding(t.Space.N10, t.Space.N12).Gap(t.Space.N6).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
						sectionTag(locales.AgentSessionOutput())
						if block.dropped > 0 {
							caption(fmt.Sprintf(locales.AgentSessionDropped(), block.dropped))
						}
						ui.Spacer(c)
						if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{
							Key: "copy-output", Label: locales.CommonCopy() + locales.AgentSessionOutput(), Size: uikit.SizeXs,
						}).Clicked() {
							mygo.Clipboard.WriteText(agentLinesPlainText(lines))
						}
					})
					renderLines("output", lines, "", style.background)
				})
			})
		})
	})
}

func (a *app) agentCard(c *ui.Context, block *agentBlock, running bool, source string, style *agentRecordStyle) {
	t := theme.Current()
	prefs := a.terminal.prefs
	request := block.request
	family := strings.Join(t.Font.Family.Ui, ", ")
	cardTone := agentCardTone(block, running)
	accent := style.badges[cardTone]

	caption := func(text string) ui.Element {
		return style.label(c, text).Font(family).FontSize(t.Font.Size.Caption).TextColor(uikit.Color(style.caption)).SingleLine().Shrink(0)
	}
	panel := func(key string, lines []terminalLine) {
		lineStyle := terminalTextStyle{background: uikit.Color(style.background), boldIsBright: prefs.BoldIsBright}
		ui.Column(c).Key(key).FillWidth().MinWidth(0).Radius(t.Radius.ControlSm).
			Background(uikit.Color(style.panelTint)).
			Border(t.Size.Hairline, uikit.Color(style.panelBorder)).
			Padding(t.Space.N8, t.Space.N12).Children(func() {
			for _, line := range lines {
				paragraph := ui.RichText(c).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
				style.buildParagraph(paragraph, func(selection ui.SelectedText) {
					ui.RichText(c, terminalSpans(line, &style.scheme, lineStyle, selection.Start, selection.End)...)
				})
			}
		})
	}

	ui.Column(c).Key(request.OperationID).FillWidth().MinWidth(0).Radius(t.Radius.Card).
		Background(uikit.Color(style.cardTint)).
		Padding(t.Space.N10, t.Space.N12, t.Space.N12, t.Space.N12).Gap(t.Space.N8).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
			icon := agentToolIcon(request.Tool)
			ui.Icon(c, uikit.IconSVG(icon)).Size(t.Size.IconSm, t.Size.IconSm).TextColor(uikit.Color(accent.ink)).Shrink(0)
			style.label(c, mcpActionName(request.Tool)).Font(family).FontSize(t.Font.Size.Footnote).
				FontWeight(t.Font.Weight.Semibold).TextColor(uikit.Color(style.title)).SingleLine().Shrink(0)
			if source != "" {
				caption(source)
			}
			caption(request.At.Local().Format(time.TimeOnly)).FontFeatures("tnum")
			ui.Spacer(c)
			if running {
				style.pill(c, locales.MessageRunning(), uikit.ToneAccent, true)
			}
			for index, result := range block.results {
				caption(result.elapsed.Round(10 * time.Millisecond).String()).FontFeatures("tnum")
				style.pill(c.Key(index), agentResultLabel(result), agentResultTone(result), false)
			}
		})
		caption(locales.AgentSessionInput())
		var input []terminalLine
		for line := range strings.SplitSeq(agentRequestText(request), "\n") {
			input = append(input, terminalLine{{Text: line, Bold: true}})
		}
		panel("input", input)
		for index, result := range block.results {
			if result.detail == "" || result.exitCode != nil {
				continue
			}
			text := strings.Join(strings.Fields(agentText(result.detail)), " ")
			style.label(c.Key(index), text).Font(family).FontSize(t.Font.Size.Footnote).
				TextColor(uikit.Color(style.badges[agentResultTone(result)].detail)).FillWidth().MinWidth(0)
		}
		lines := append(block.lines[:len(block.lines):len(block.lines)], block.tail()...)
		if len(lines) == 0 {
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
			caption(locales.AgentSessionOutput())
			if block.dropped > 0 {
				caption(fmt.Sprintf(locales.AgentSessionDropped(), block.dropped))
			}
		})
		panel("output", lines)
	})
}

func agentResultTone(result agentResult) uikit.Tone {
	if code := result.exitCode; code != nil && *code != 0 {
		return uikit.ToneDanger
	}
	switch result.status {
	case "accepted", "validated", "queued", "paused", "interrupted", "cancelled", "skipped":
		return uikit.ToneMuted
	case "running", "waiting", "waiting_user", "cleaning":
		return uikit.ToneAccent
	case "completed":
		return uikit.ToneSuccess
	case "cancel_requested", "cancelling", "intercepted", "partial_intercepted", "partial_failed", "cleanup_pending":
		return uikit.ToneWarning
	default:
		return uikit.ToneDanger
	}
}

func agentResultLabel(result agentResult) string {
	showExit := result.status == "completed" || result.status == "failed"
	if code := result.exitCode; code != nil && showExit {
		return fmt.Sprintf(locales.AgentSessionExit(), *code)
	}
	return mcpStageName(result.status)
}

func (style *agentRecordStyle) pill(c *ui.Context, label string, tone uikit.Tone, dot bool) {
	t := theme.Current()
	p := t.C.Badge
	colors := style.badges[tone]
	ui.Row(c).Height(p.HeightSm).Shrink(0).Padding(0, p.PaddingXCompact).Gap(t.Space.N4).AlignItems(ui.Center).Radius(p.Radius).
		Background(uikit.Color(colors.bg)).Role(ui.RoleStatus).Label(label).Children(func() {
		if dot {
			ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
				Background(uikit.Color(colors.dot)).Shrink(0).PassThrough()
		}
		style.label(c, label).Font(strings.Join(t.Font.Family.Ui, ", ")).FontSize(p.FontSizeCompact).
			TextColor(uikit.Color(colors.ink)).SingleLine().PassThrough()
	})
}
