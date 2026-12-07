package desktop

import (
	"bytes"
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	mcpctrl "github.com/zeroy1024/Burrow/internal/mcp"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type agentCardItem struct {
	block   *agentBlock
	running bool
	source  string
}

type agentFeedCache struct {
	sortedViewsRev    uint64
	sortedViewsCount  int
	sortedViews       []*agentView
	allItemsRev       uint64
	allItemsViewCount int
	allItems          []agentCardItem
	allRunning        bool
}

type agentMeasuredCard struct {
	height       float32
	outputOffset float32
	lines        int
	expanded     bool
	results      int
	running      bool
	last         bool
}

type agentVirtualState struct {
	width       float32
	fontSize    float32
	lineHeight  float32
	heights     map[string]agentMeasuredCard
	anchorID    string
	anchorY     float32
	selectedOps map[string]struct{}
	// Metrics inspected by benchmarks/tests.
	lastRenderedCards int
	lastRenderedLines int
}

type agentViewportWindow struct {
	scroll         *terminalScrollState
	virtual        *agentVirtualState
	viewportHeight float32
}

type agentLineViewport struct {
	active   bool
	cardTop  float32
	visTop   float32
	visBot   float32
	textW    float32
	measured agentMeasuredCard
	hasMeas  bool
}

const (
	agentCollapsedLimit       = 20
	agentCollapsedHead        = 10
	agentCollapsedTail        = 6
	agentRunningPreview       = 18
	agentLineVirtualThreshold = 48
	agentOverscanPx           = 320
	agentLineOverscan         = 12
	agentSpanCacheLimit       = 512
)

func (a *app) agentCardList(c *ui.Context, items []agentCardItem, contentWidth float32, scheme *termtheme.Scheme) {
	a.agentCardListVirtual(c, items, contentWidth, scheme, agentViewportWindow{})
}

func (a *app) agentCardListVirtual(c *ui.Context, items []agentCardItem, contentWidth float32, scheme *termtheme.Scheme, viewport agentViewportWindow) {
	t := theme.Current()
	prefs := a.terminal.prefs
	column := ui.Column(c).FillWidth().MinWidth(0).Selectable()
	colWidth := float32(0)
	if contentWidth > 0 {
		colWidth = max(1, contentWidth-2*20)
		column.Width(colWidth).Shrink(0)
	}
	translucent := a.surfaceTranslucent(c)
	monoFamily := strings.Join(prefs.FontFamily, ", ")
	key := agentRecordPaletteKey{
		theme:       t,
		scheme:      scheme,
		translucent: translucent,
		monoFamily:  monoFamily,
		monoSize:    prefs.FontSize,
	}
	cache := ui.Local(column, "agent-record-palette", func() agentRecordPaletteCache {
		return agentRecordPaletteCache{}
	})
	if cache.key != key {
		palette := newNativeAgentRecordPalette(t, scheme, translucent)
		palette.monoAdvance = measureMonoAdvance(monoFamily, prefs.FontSize)
		cache.key, cache.palette = key, palette
	}
	style := agentRecordStyle{
		agentRecordPalette: &cache.palette,
		paletteKey:         key,
		selected:           terminalSelection(column),
	}
	column.SelectionColor(uikit.Color(style.scheme.SelectionBg))

	textWidth := max(float32(120), colWidth-24-12-24)
	if colWidth == 0 {
		textWidth = 640
	}

	virtualActive := viewport.scroll != nil && viewport.virtual != nil && viewport.viewportHeight > 0 && len(items) > 0
	first, last := 0, len(items)-1
	var offsets []float32
	var visTop, visBot float32
	if virtualActive {
		vs := viewport.virtual
		if vs.heights == nil || vs.width != colWidth || vs.fontSize != prefs.FontSize || vs.lineHeight != prefs.LineHeight {
			vs.width, vs.fontSize, vs.lineHeight = colWidth, prefs.FontSize, prefs.LineHeight
			vs.heights = make(map[string]agentMeasuredCard, min(len(items), agentBlockLimit))
			vs.anchorID = ""
		}
		offsets = make([]float32, len(items)+1)
		anchorIdx := -1
		for i, item := range items {
			opID := item.block.request.OperationID
			if opID == vs.anchorID && anchorIdx < 0 {
				anchorIdx = i
			}
			totalLines := item.block.totalLineCount()
			isLast := i == len(items)-1
			var h float32
			if m, ok := vs.heights[opID]; ok &&
				m.lines == totalLines && m.expanded == item.block.expanded &&
				m.results == len(item.block.results) && m.running == item.running && m.last == isLast {
				h = m.height
			} else {
				h = estimateAgentCardHeight(item, totalLines, textWidth, style.monoAdvance, prefs, isLast)
			}
			offsets[i+1] = offsets[i] + h
		}
		totalH := offsets[len(items)]
		scroll := &viewport.scroll.offset
		autoFollow := scroll.Y >= math.MaxFloat32/2
		if !autoFollow && anchorIdx >= 0 && scroll.MaxY > 0 && scroll.Y < scroll.MaxY-4 {
			if delta := offsets[anchorIdx] - vs.anchorY; delta != 0 {
				scroll.Y = max(0, scroll.Y+delta)
			}
		}
		effectiveY := scroll.Y
		if autoFollow {
			effectiveY = max(0, totalH-viewport.viewportHeight)
		} else {
			effectiveY = min(max(0, effectiveY), max(0, totalH-viewport.viewportHeight))
		}
		visTop = effectiveY - agentOverscanPx
		visBot = effectiveY + viewport.viewportHeight + agentOverscanPx

		first = agentFindFirstCard(offsets, visTop)
		last = agentFindLastCard(offsets, visBot, first)
		if len(style.selected) > 0 && len(vs.selectedOps) > 0 {
			for i, item := range items {
				if _, ok := vs.selectedOps[item.block.request.OperationID]; ok {
					if i < first {
						first = i
					}
					if i > last {
						last = i
					}
				}
			}
		}
		visibleFirst := agentFindFirstCard(offsets, effectiveY)
		vs.anchorID = items[visibleFirst].block.request.OperationID
		vs.anchorY = offsets[visibleFirst]
	}

	renderedCards := 0
	renderedLines := 0
	var nextSelectedOps map[string]struct{}

	column.Children(func() {
		if virtualActive && offsets[first] > 0 {
			ui.Box(c).Key("agent-virtual-top").Height(offsets[first]).Shrink(0).PassThrough()
		}
		for index := first; index <= last; index++ {
			item := items[index]
			opID := item.block.request.OperationID
			isLast := index == len(items)-1
			var lineVP agentLineViewport
			if virtualActive {
				m, hasMeas := viewport.virtual.heights[opID]
				lineVP = agentLineViewport{
					active:   true,
					cardTop:  offsets[index],
					visTop:   visTop,
					visBot:   visBot,
					textW:    textWidth,
					measured: m,
					hasMeas:  hasMeas,
				}
			}
			prevSelCount := len(style.selectedParagraphs)
			row, outOffset, linesDrawn := a.agentTimelineStep(c, item.block, item.running, item.source, isLast, &style, lineVP)
			renderedCards++
			renderedLines += linesDrawn
			if len(style.selectedParagraphs) > prevSelCount {
				if nextSelectedOps == nil {
					nextSelectedOps = map[string]struct{}{}
				}
				nextSelectedOps[opID] = struct{}{}
			}
			if virtualActive {
				if h := row.Bounds().H; h > 0 {
					vs := viewport.virtual
					if len(vs.heights) > agentBlockLimit*2 {
						clear(vs.heights)
					}
					prev := vs.heights[opID]
					if outOffset <= 0 {
						outOffset = prev.outputOffset
					}
					vs.heights[opID] = agentMeasuredCard{
						height:       h,
						outputOffset: outOffset,
						lines:        item.block.totalLineCount(),
						expanded:     item.block.expanded,
						results:      len(item.block.results),
						running:      item.running,
						last:         isLast,
					}
				}
			}
		}
		if virtualActive {
			if botH := offsets[len(items)] - offsets[last+1]; botH > 0 {
				ui.Box(c).Key("agent-virtual-bot").Height(botH).Shrink(0).PassThrough()
			}
		}
	})
	if viewport.virtual != nil {
		viewport.virtual.lastRenderedCards = renderedCards
		viewport.virtual.lastRenderedLines = renderedLines
		if len(style.selected) == 0 {
			viewport.virtual.selectedOps = nil
		} else {
			viewport.virtual.selectedOps = nextSelectedOps
		}
	}
	for _, build := range style.selectedParagraphs {
		build()
	}
}

func agentFindFirstCard(offsets []float32, visTop float32) int {
	n := len(offsets) - 1
	if n <= 0 || visTop <= 0 {
		return 0
	}
	lo, hi := 0, n-1
	for lo < hi {
		mid := lo + (hi-lo)/2
		if offsets[mid+1] < visTop {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

func agentFindLastCard(offsets []float32, visBot float32, first int) int {
	n := len(offsets) - 1
	if n <= 0 {
		return -1
	}
	lo, hi := first, n-1
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if offsets[mid] <= visBot {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func estimateAgentLineRows(line terminalLine, textWidth, monoAdvance float32) int {
	if textWidth <= 0 || monoAdvance <= 0 || len(line) == 0 {
		return 1
	}
	byteLen := 0
	for _, span := range line {
		byteLen += len(span.Text)
	}
	if float32(byteLen)*monoAdvance <= textWidth*0.85 {
		return 1
	}
	cols := 0
	for _, span := range line {
		for _, r := range span.Text {
			if r >= 0x1100 {
				cols += 2
			} else {
				cols++
			}
		}
	}
	maxCols := max(1, int(textWidth/monoAdvance))
	if cols <= maxCols {
		return 1
	}
	return (cols + maxCols - 1) / maxCols
}

func estimateAgentCardHeight(item agentCardItem, totalLines int, textWidth, monoAdvance float32, prefs termtheme.Prefs, last bool) float32 {
	lineH := max(float32(14), prefs.LineHeight)
	_, inputLines := item.block.preparedInput()
	inputRows := 0
	for _, line := range inputLines {
		inputRows += estimateAgentLineRows(line, textWidth, monoAdvance)
	}
	if inputRows == 0 {
		inputRows = 1
	}
	// Step header (24) + gap (8) + input section chrome (48) + input lines.
	h := float32(24+8+48) + float32(inputRows)*lineH
	for _, res := range item.block.results {
		if res.detail != "" && res.exitCode == nil {
			h += 38
		}
	}
	if totalLines > 0 {
		h += 48 // Output section padding + header row + divider.
		switch {
		case totalLines <= agentCollapsedLimit:
			h += float32(totalLines) * lineH
		case !item.block.expanded:
			if item.running {
				h += float32(min(totalLines, agentRunningPreview))*lineH + 28
			} else {
				h += float32(agentCollapsedHead+agentCollapsedTail)*lineH + 34
			}
		default:
			tail := item.block.cachedTail()
			rows := item.block.ensureWrapPrefix(totalLines, tail, textWidth, monoAdvance)
			h += float32(rows)*lineH + 28
		}
	}
	if !last {
		h += 18
	}
	return h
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
			if a.mcpCtrl != nil {
				a.mcpCtrl.Activity().MarkAllRead()
			}
			return nil, true
		}
		a.mcp.selectedAgentID = views[0].id
	}
	if selected := a.agents[a.mcp.selectedAgentID]; selected != nil {
		if selected.unread && a.mcpCtrl != nil {
			a.mcpCtrl.Activity().MarkRead(selected.id)
		}
		selected.unread = false
		return selected, false
	}
	selected := views[0]
	a.mcp.selectedAgentID = selected.id
	if selected.unread && a.mcpCtrl != nil {
		a.mcpCtrl.Activity().MarkRead(selected.id)
	}
	selected.unread = false
	return selected, false
}

func (a *app) mcpAgentSessionsTab(c *ui.Context) {
	views := a.sortedAgentViews()
	if len(views) == 0 {
		uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("mcp-agent-sessions-empty").Grow(1).MinHeight(0).FillWidth().Center().Children(func() {
			uikit.EmptyState(c, uikit.EmptyProps{
				IconName: uikit.IconBot,
				Title:    locales.T("agentSessionsEmptyTitle"),
				Detail:   locales.T("agentSessionsEmptyDetail"),
			})
		})
		return
	}
	selected, allMode := a.selectedAgentView(views)
	ui.Row(c).Key("mcp-agent-sessions").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Gap(8).Children(func() {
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
	listWidth := max(t.Size.Sider, float32(276))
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
		ui.Row(c).FillWidth().Shrink(0).Padding(14, 14, 10, 16).
			AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, locales.T("trayAgentSessions"), uikit.TextProps{Style: uikit.TextHeadline}).Grow(1)
			uikit.Count(c, len(views), uikit.CountProps{})
		})

		listBox := ui.Box(c).Key("mcp-agent-list-body").Grow(1).MinHeight(0).FillWidth().Clip()
		listBox.Children(func() {
			viewport := ui.Scroll(c.Key("mcp-agent-list-scroll")).TrackScroll(&a.mcp.agentListScroll).Fill().MinHeight(0).
				Padding(0, 8, 8, 8).Label(locales.T("agentSessionsListLabel"))
			viewport.Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					if len(views) > 1 {
						runningTotal := a.agentRunningCount()
						allRow, allText := uikit.ListRowWithText(c, uikit.ListRowProps{
							Key: agentAllSessionsID, Label: locales.T("agentSessionsAllActivity"),
							OnGlass: translucent, Selected: allMode, Focused: true, PaddingY: 8,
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
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).PassThrough().Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
									uikit.Text(c, locales.T("agentSessionsAllActivity"), uikit.TextProps{Style: uikit.TextBodyStrong}).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									if runningTotal > 0 {
										agentRowRunningIndicator(c, allMode, translucent)
									}
								})
								allText(c, locales.Named("agentSessionsSummary", "sessions", len(views), "ops", totalOps), uikit.TextProps{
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
						ui.Row(c).FillWidth().Padding(12, 8, 4, 8).AlignItems(ui.Center).Children(func() {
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
							OnGlass: translucent, Selected: isSelected, Focused: true, PaddingY: 8,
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
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).PassThrough().Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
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
								ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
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
								ID: "audit", Label: locales.T("agentSessionsViewAudit"), Icon: uikit.IconDocument,
								OnChoose: func() { a.openMCPAuditForAgent(view) },
							},
							{ID: "sep", Separator: true},
							{
								ID: "clear", Label: locales.T("agentSessionsClearRecord"), Icon: uikit.IconTrash,
								Danger: true, Disabled: isRunning,
								OnChoose: func() { a.clearAgentSession(view) },
							},
						}
						uikit.ContextMenuOn(c, row, menu, a.motion(c))
					}
					if len(runningViews) > 0 {
						groupHeader(locales.T("messageInProgress"), len(runningViews))
						for _, view := range runningViews {
							renderSessionRow(view)
						}
					}
					if len(idleViews) > 0 {
						groupHeader(locales.T("agentSessionsRecent"), len(idleViews))
						for _, view := range idleViews {
							renderSessionRow(view)
						}
					}
				})
			})
			uikit.Scrollbars(c, listBox, viewport, &a.mcp.agentListScroll, uikit.ScrollbarProps{
				Label: locales.T("agentSessionsScrollbar"), State: &a.mcp.agentListBar,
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
			bg = theme.Composite(t.Color.Accent.Tint16, bg)
		}
	} else if selected {
		bg = theme.Composite(t.Color.State.SelectedAccent, t.Color.Surface.Card)
	}
	ink := theme.EnsureContrast(t.Color.Accent.Default, bg, 4.5)
	ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Role(ui.RoleStatus).Label(locales.T("messageRunning")).PassThrough().Children(func() {
		ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
			Background(uikit.Color(t.Color.Accent.Default)).Shrink(0).PassThrough()
		ui.Text(c, locales.T("messageRunning")).FontSize(t.Font.Size.Caption).FontWeight(t.Font.Weight.Medium).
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
	if a.agentRev == 0 || view.itemsRev != a.agentRev || len(view.cachedItems) != len(view.blocks) {
		items := make([]agentCardItem, 0, len(view.blocks))
		for _, block := range view.blocks {
			items = append(items, agentCardItem{
				block:   block,
				running: view.running[block.request.OperationID] == block && !block.queued,
			})
		}
		view.cachedItems = items
		view.itemsRev = a.agentRev
	}
	items := view.cachedItems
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
		operator:    fmt.Sprintf(locales.T("agentSessionOperatedBy"), view.keyName),
		opCount:     len(items),
		running:     len(view.running) > 0,
		scroll:      &view.scroll,
		virtual:     &view.virtual,
		widthRef:    &view.contentWidth,
		items:       items,
		sessionView: view,
	})
}

func (a *app) agentAllSessionsPane(c *ui.Context, views []*agentView) {
	if a.agentRev == 0 || a.agentCache.allItemsRev != a.agentRev || a.agentCache.allItemsViewCount != len(views) {
		total := 0
		for _, view := range views {
			total += len(view.blocks)
		}
		items := make([]agentCardItem, 0, total)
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
		a.agentCache.allItems = items
		a.agentCache.allRunning = runningAny
		a.agentCache.allItemsRev = a.agentRev
		a.agentCache.allItemsViewCount = len(views)
	}
	items := a.agentCache.allItems
	runningAny := a.agentCache.allRunning
	a.renderAgentDetail(c, agentDetailProps{
		key:      agentAllSessionsID,
		icon:     uikit.IconActivity,
		title:    locales.T("agentSessionsAllActivity"),
		endpoint: locales.Named("agentSessionsSummary", "sessions", len(views), "ops", len(items)),
		operator: locales.T("agentSessionReadOnly"),
		opCount:  len(items),
		running:  runningAny,
		scroll:   &a.mcp.agentAllScroll,
		virtual:  &a.mcp.agentAllVirtual,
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
	virtual     *agentVirtualState
	widthRef    *float32
	items       []agentCardItem
	sessionView *agentView
}

func (a *app) renderAgentDetail(c *ui.Context, props agentDetailProps) {
	t := theme.Current()
	prefs := a.terminal.prefs
	scheme := agentFeedScheme(t)

	// 1. Detail card header (matches Gateway .d-head proportions)
	ui.Row(c).Key("agent-detail-header").FillWidth().Shrink(0).
		Padding(14, 20).Gap(12).AlignItems(ui.Center).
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
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, props.title, uikit.TextProps{Style: uikit.TextHeadline}).SingleLine().Ellipsis("…")
				if props.protocol != "" {
					uikit.Badge(c, props.protocol, uikit.BadgeProps{Tone: uikit.ToneMuted}).
						Radius(t.Radius.ControlSm).Font(t.Font.Family.Mono)
				}
				if props.running {
					uikit.Spinner(c, uikit.SpinnerProps{
						Size:   uikit.SizeXs,
						Tone:   uikit.ToneAccent,
						Label:  locales.T("messageRunning"),
						Motion: a.motion(c),
					})
					uikit.Badge(c, locales.T("messageRunning"), uikit.BadgeProps{Tone: uikit.ToneAccent, Dot: true})
				} else {
					uikit.Badge(c, locales.T("agentSessionsReadOnlyBadge"), uikit.BadgeProps{Tone: uikit.ToneMuted})
				}
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				if props.endpoint != "" {
					style := uikit.TextMono
					if props.sessionView == nil {
						style = uikit.TextFootnote
					}
					uikit.Text(c, props.endpoint, uikit.TextProps{Style: style, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
				}
				if props.sessionView != nil {
					uikit.Text(c, "·", uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
					statusLabel := locales.T("agentSessionReadOnly") + " " + props.operator
					ui.Row(c).Gap(4).AlignItems(ui.Center).Role(ui.RoleStatus).Label(statusLabel).Children(func() {
						uikit.Icon(c, uikit.IconLock, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary}).PassThrough()
						uikit.Text(c, props.operator, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).SingleLine().PassThrough()
					})
					uikit.Text(c, "·", uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
					uikit.Text(c, locales.Named("agentSessionsOpCount", "count", props.opCount), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).
						SingleLine().FontFeatures("tnum")
				}
			})
		})
		if props.sessionView != nil {
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
				if uikit.Button(c, locales.T("agentSessionsViewAudit"), uikit.ButtonProps{Size: uikit.SizeSm, Icon: uikit.IconDocument}).Clicked() {
					a.openMCPAuditForAgent(props.sessionView)
				}
				if uikit.IconButton(
					c,
					uikit.IconTrash,
					uikit.IconButtonProps{
						Key:      "clear-agent-session",
						Label:    locales.T("agentSessionsClearRecord"),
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
	feedBounds := feedFrame.Bounds()
	if width := feedBounds.W; width > 0 && *props.widthRef != width {
		if props.scroll.offset.Y >= props.scroll.offset.MaxY {
			props.scroll.offset.Y = math.MaxFloat32
		}
		*props.widthRef = width
	}
	viewportH := feedBounds.H
	if viewportH <= 0 {
		_, winH := c.Size()
		viewportH = max(0, winH-200)
	}
	feedFrame.Children(func() {
		output := ui.Scroll(c.Key("output")).Fill().MinWidth(0).MinHeight(0).
			Focusable().FocusRing(false).
			TrackScroll(&props.scroll.offset).
			Padding(18, 20).
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
			TextColor(uikit.Color(t.Color.Text.Primary)).SelectionColor(uikit.Color(scheme.SelectionBg))
		output.Children(func() {
			a.agentCardListVirtual(c, props.items, *props.widthRef, scheme, agentViewportWindow{
				scroll:         props.scroll,
				virtual:        props.virtual,
				viewportHeight: viewportH,
			})
		})
		uikit.Scrollbars(c, feedFrame, output, &props.scroll.offset, uikit.ScrollbarProps{
			Label: locales.T("agentSessionsScrollbar"), State: &props.scroll.scrollbarState,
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
	label := locales.Named("agentSessionsTotalCount", "count", len(a.agents))
	if running > 0 {
		label = locales.Named("agentSessionsRunningCount", "count", running)
	}
	button := uikit.IconButton(c, botIcon, uikit.IconButtonProps{
		Key: "agent-activity-toggle", Label: label, Variant: uikit.IconOnWindow,
		On: &a.agentPopoverOpen, Disabled: a.activeSection() == sectionSettings,
	}).Expanded(a.agentPopoverOpen)

	dotTarget := float32(0)
	if (running > 0 || unread > 0) && !a.agentPopoverOpen {
		dotTarget = 1
	}
	if opacity := uikit.Visual(button, "agent-activity-dot", dotTarget, t.Motion.Duration.Focus); opacity > 0 {
		button.DrawOver(func(p *ui.Painter, r ui.Rect) {
			size := t.Size.DotSm
			p.Fill(ui.Rect{X: r.X + r.W - size - 2, Y: r.Y + 2, W: size, H: size},
				uikit.Color(t.Color.Accent.Default).Alpha(opacity), size/2)
		})
	}

	var listViewport ui.Element
	var listScroll *ui.ScrollState
	panel := uikit.Popover(c, button, &a.agentPopoverOpen, uikit.PopoverProps{
		Width:     t.Size.TrayPanel,
		Placement: uikit.PlacementBottomEnd,
		Label:     locales.T("trayAgentSessions"),
		Motion:    a.motion(c),
	}, func() {
		views := a.sortedAgentViews()
		ui.Row(c).FillWidth().Padding(4, 6, 6, 6).AlignItems(ui.Center).Gap(6).Children(func() {
			uikit.Text(c, locales.T("trayAgentSessions"), uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Count(c, len(views), uikit.CountProps{})
			ui.Spacer(c)
			if uikit.Button(c, locales.T("agentSessionsOpenInMcp"), uikit.ButtonProps{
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
			MaxHeight(t.Size.TraySessionListMaxHeight).Padding(4, 0, 0, 0)
		listScroll = ui.Local(listViewport, "agent-popover-scroll-state", func() ui.ScrollState { return ui.ScrollState{} })
		listViewport.TrackScroll(listScroll).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, view := range views {
					h := view.endpoint
					isRunning := len(view.running) > 0
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: view.id, Label: h.name, OnGlass: translucent, PaddingY: 6,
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
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).PassThrough().Children(func() {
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
			Label: locales.T("agentSessionsScrollbar"),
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

func agentBlockPlainText(lines, tail []terminalLine) string {
	var b strings.Builder
	first := true
	writeLines := func(src []terminalLine) {
		for _, line := range src {
			if !first {
				b.WriteByte('\n')
			}
			first = false
			for _, span := range line {
				b.WriteString(span.Text)
			}
		}
	}
	writeLines(lines)
	writeLines(tail)
	return b.String()
}

type agentStatusColors struct {
	bg, ink, detail, dot, border color.NRGBA
}

type agentRecordPaletteKey struct {
	theme       *theme.Theme
	scheme      *termtheme.Scheme
	translucent bool
	monoFamily  string
	monoSize    float32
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
	monoAdvance          float32
	badges               [uikit.ToneMuted + 1]agentStatusColors
}

type agentRecordStyle struct {
	*agentRecordPalette
	paletteKey         agentRecordPaletteKey
	selected           map[uint64]ui.SelectedText
	selectedParagraphs []func()
	keyboardFocused    bool
}

func measureMonoAdvance(family string, size float32) float32 {
	if size <= 0 {
		size = 13
	}
	if family != "" {
		w, _ := ui.ShapeText("MMMMMMMMMM", ui.Font{Family: family, Size: size}, 0).Size()
		if w > 0 {
			return w / 10
		}
	}
	return size * 0.62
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
		monoAdvance: 8,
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

func (style *agentRecordStyle) label(c *ui.Context, label string) ui.Element {
	if len(style.selected) == 0 {
		return ui.Text(c, label)
	}
	paragraph := ui.RichText(c)
	style.buildParagraph(paragraph, func(selection ui.SelectedText) {
		from := max(0, selection.Start)
		to := min(utf8.RuneCountInString(label), selection.End)
		if from < to {
			spans := appendTerminalSelection(nil, ui.Span{Text: label}, from, to, &style.scheme)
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
func (a *app) agentTimelineStep(c *ui.Context, block *agentBlock, running bool, source string, last bool, style *agentRecordStyle, lineVP agentLineViewport) (ui.Element, float32, int) {
	t := theme.Current()
	prefs := a.terminal.prefs
	request := block.request
	family := t.Font.Family.Ui
	cardTone := agentCardTone(block, running)
	accent := style.badges[cardTone]
	lineStyle := terminalTextStyle{background: uikit.Color(style.background), boldIsBright: prefs.BoldIsBright}
	linesDrawn := 0

	caption := func(text string) ui.Element {
		return style.label(c, text).Font(family).FontSize(t.Font.Size.Caption).TextColor(uikit.Color(style.caption)).SingleLine().Shrink(0)
	}
	renderParagraphLine := func(key any, line terminalLine, cachedSpans []ui.Span) {
		linesDrawn++
		if len(style.selected) == 0 {
			if cachedSpans == nil {
				cachedSpans = terminalSpans(line, &style.scheme, lineStyle, 0, 0)
			}
			ui.RichText(c, cachedSpans...).Key(key).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
			return
		}
		paragraph := ui.RichText(c).Key(key).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
		style.buildParagraph(paragraph, func(selection ui.SelectedText) {
			if selection.Start >= selection.End && cachedSpans != nil {
				ui.RichText(c, cachedSpans...)
				return
			}
			ui.RichText(c, terminalSpans(line, &style.scheme, lineStyle, selection.Start, selection.End)...)
		})
	}
	renderInputLines := func(lines []terminalLine, prefix string) {
		ui.Row(c).Key("input").FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
			if prefix != "" {
				ui.Text(c, prefix).Font(t.Font.Family.Mono).FontSize(prefs.FontSize).
					FixedLineHeight(prefs.LineHeight).TextColor(uikit.Color(style.promptInk)).Shrink(0).PassThrough()
			}
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				for idx, line := range lines {
					renderParagraphLine(idx, line, nil)
				}
			})
		})
	}

	var outputBodyCol ui.Element
	row := ui.Row(c).Key(request.OperationID).FillWidth().MinWidth(0).Gap(12).AlignItems(ui.Stretch)
	row.Children(func() {
		// Left vertical timeline node & rail
		ui.Column(c).Width(24).Shrink(0).AlignItems(ui.Center).Children(func() {
			node := ui.Box(c).Size(24, 24).Radius(12).Background(uikit.Color(accent.bg)).
				Border(t.Size.Hairline, uikit.Color(accent.border)).Center().Shrink(0)
			node.Children(func() {
				if running {
					uikit.Spinner(c, uikit.SpinnerProps{
						Size:   uikit.SizeXs,
						Tone:   uikit.ToneAccent,
						Label:  locales.T("messageRunning"),
						Motion: a.motion(c),
					})
				} else {
					ui.Icon(c, uikit.IconSVG(agentStepIcon(block, false))).
						Size(t.Size.IconXs, t.Size.IconXs).
						TextColor(uikit.Color(accent.ink)).PassThrough()
				}
			})
			if !last {
				ui.Box(c).Width(1.5).Grow(1).MinHeight(12).Margin(4, 0, 4, 0).
					Background(uikit.Color(style.railColor))
			}
		})

		// Right step header + crisp elevated execution box
		bottomPad := float32(18)
		if last {
			bottomPad = 0
		}
		ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, bottomPad, 0).Gap(8).Children(func() {
			// Step header aligned with the 24px timeline node
			ui.Row(c).FillWidth().MinWidth(0).MinHeight(24).Gap(8).AlignItems(ui.Center).Children(func() {
				style.label(c, mcpActionName(request.Tool)).Font(family).FontSize(t.Font.Size.Body).
					FontWeight(t.Font.Weight.Semibold).TextColor(uikit.Color(style.title)).SingleLine().Shrink(0)
				if source != "" {
					ui.Row(c).Height(t.Size.BadgeSmall).Padding(0, 6).Radius(t.Radius.ControlSm).
						Background(uikit.Color(style.sourceBg)).AlignItems(ui.Center).Shrink(0).Children(func() {
						caption(source)
					})
				}
				caption(request.At.Local().Format(time.TimeOnly)).FontFeatures("tnum")
				ui.Spacer(c)
				if running {
					style.pill(c, locales.T("messageRunning"), uikit.ToneAccent, true)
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
					ui.Row(c).Height(20).Padding(0, 6).Radius(t.Radius.ControlSm).
						Background(uikit.Color(tagBg)).AlignItems(ui.Center).Shrink(0).Children(func() {
						caption(label)
					})
				}

				// Input section (precomputed once per block)
				requestText, inputLines := block.preparedInput()
				ui.Column(c).FillWidth().MinWidth(0).Padding(10, 12).Gap(6).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						sectionTag(locales.T("agentSessionInput"))
						ui.Spacer(c)
						if requestText != "" {
							if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{
								Key: "copy-input", Label: locales.T("commonCopy") + locales.T("agentSessionInput"), Size: uikit.SizeXs,
							}).Clicked() {
								mygo.Clipboard.WriteText(requestText)
							}
						}
					})
					prefix := ""
					if request.Tool == "ssh_exec" {
						prefix = "$"
					}
					renderInputLines(inputLines, prefix)
				})

				// Error / policy interception strip
				for index := range block.results {
					result := &block.results[index]
					if result.detail == "" || result.exitCode != nil {
						continue
					}
					text := result.cleanedDetail()
					tone := agentResultTone(*result)
					colors := style.badges[tone]
					calloutIcon := uikit.IconAlertCircle
					if result.status == "intercepted" || result.status == "partial_intercepted" {
						calloutIcon = uikit.IconShield
					}
					ui.Row(c.Key(index)).FillWidth().MinWidth(0).
						Background(uikit.Color(colors.bg)).
						BorderWidth(t.Size.Hairline, 0, 0, 0).BorderColor(uikit.Color(colors.border)).
						Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSVG(calloutIcon)).Size(t.Size.IconSm, t.Size.IconSm).
							TextColor(uikit.Color(colors.ink)).Shrink(0).PassThrough()
						style.label(c, text).Font(family).FontSize(t.Font.Size.Footnote).
							TextColor(uikit.Color(colors.detail)).Grow(1).MinWidth(0)
					})
				}

				// Output section (zero slice cloning; collapsible preview + line virtualization)
				tail := block.cachedTail()
				totalLines := len(block.lines) + len(tail)
				if totalLines == 0 {
					return
				}
				collapsible := totalLines > agentCollapsedLimit
				spanKey := agentSpanCacheKey{palette: style.paletteKey, boldIsBright: prefs.BoldIsBright}
				renderOutputIndex := func(idx int) {
					line := block.lineAt(idx, tail)
					var spans []ui.Span
					if idx < len(block.lines) {
						spans = block.cachedOutputSpans(block.dropped+idx, line, &style.scheme, lineStyle, spanKey)
					}
					renderParagraphLine(block.dropped+idx, line, spans)
				}
				ui.Column(c).FillWidth().MinWidth(0).
					BorderWidth(t.Size.Hairline, 0, 0, 0).BorderColor(uikit.Color(style.divider)).
					Padding(10, 12).Gap(6).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						sectionTag(locales.T("agentSessionOutput"))
						if block.dropped > 0 {
							caption(fmt.Sprintf(locales.T("agentSessionDropped"), block.dropped))
						}
						ui.Spacer(c)
						if collapsible {
							if block.expanded {
								if uikit.Button(c.Key("collapse-output"), locales.T("agentSessionCollapse"), uikit.ButtonProps{
									Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
								}).Clicked() {
									block.expanded = false
								}
							} else {
								if uikit.Button(c.Key("expand-output"), locales.Named("agentSessionExpandAll", "count", totalLines), uikit.ButtonProps{
									Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
								}).Clicked() {
									block.expanded = true
								}
							}
						}
						if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{
							Key: "copy-output", Label: locales.T("commonCopy") + locales.T("agentSessionOutput"), Size: uikit.SizeXs,
						}).Clicked() {
							mygo.Clipboard.WriteText(agentBlockPlainText(block.lines, tail))
						}
					})

					outputBodyCol = ui.Column(c).Key("output").FillWidth().MinWidth(0)
					outputBodyCol.Children(func() {
						switch {
						case !collapsible:
							for idx := 0; idx < totalLines; idx++ {
								renderOutputIndex(idx)
							}
						case !block.expanded:
							if running {
								start := max(0, totalLines-agentRunningPreview)
								if start > 0 {
									ui.Row(c).Key("collapsed-running-banner").FillWidth().Padding(4, 0, 6, 0).AlignItems(ui.Center).Gap(8).Children(func() {
										caption(locales.Named("agentSessionCollapsedLines", "count", start))
										if uikit.Button(c.Key("expand-inline"), locales.Named("agentSessionExpandAll", "count", totalLines), uikit.ButtonProps{
											Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
										}).Clicked() {
											block.expanded = true
										}
									})
								}
								for idx := start; idx < totalLines; idx++ {
									renderOutputIndex(idx)
								}
							} else {
								headEnd := min(agentCollapsedHead, totalLines)
								tailStart := max(headEnd, totalLines-agentCollapsedTail)
								for idx := 0; idx < headEnd; idx++ {
									renderOutputIndex(idx)
								}
								if hidden := tailStart - headEnd; hidden > 0 {
									ui.Row(c).Key("collapsed-divider").FillWidth().Margin(4, 0).Padding(4, 8).
										Radius(t.Radius.ControlSm).Background(uikit.Color(tagBg)).
										AlignItems(ui.Center).Gap(8).Children(func() {
										caption(locales.Named("agentSessionCollapsedLines", "count", hidden))
										ui.Spacer(c)
										if uikit.Button(c.Key("expand-middle"), locales.Named("agentSessionExpandAll", "count", totalLines), uikit.ButtonProps{
											Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
										}).Clicked() {
											block.expanded = true
										}
									})
								}
								for idx := tailStart; idx < totalLines; idx++ {
									renderOutputIndex(idx)
								}
							}
						default:
							// Expanded output: virtualize lines when long and inside an active scroll viewport.
							if totalLines > agentLineVirtualThreshold && lineVP.active {
								lineH := max(float32(14), prefs.LineHeight)
								totalRows := block.ensureWrapPrefix(totalLines, tail, lineVP.textW, style.monoAdvance)
								outOffset := lineVP.measured.outputOffset
								if !lineVP.hasMeas || outOffset <= 0 {
									outOffset = 128
								}
								relTop := lineVP.visTop - (lineVP.cardTop + outOffset)
								relBot := lineVP.visBot - (lineVP.cardTop + outOffset)
								lineFirst, lineLast := agentFindLineRange(block.wrapPrefix, lineH, relTop, relBot, totalLines)
								if topH := float32(block.wrapPrefix[lineFirst]) * lineH; topH > 0 {
									ui.Box(c).Key("lines-top-spacer").Height(topH).Shrink(0).PassThrough()
								}
								for idx := lineFirst; idx <= lineLast; idx++ {
									renderOutputIndex(idx)
								}
								if botRows := totalRows - block.wrapPrefix[lineLast+1]; botRows > 0 {
									ui.Box(c).Key("lines-bot-spacer").Height(float32(botRows) * lineH).Shrink(0).PassThrough()
								}
							} else {
								for idx := 0; idx < totalLines; idx++ {
									renderOutputIndex(idx)
								}
							}
							if totalLines > 40 {
								ui.Row(c).Key("collapse-bottom-row").FillWidth().Padding(6, 0, 0, 0).Justify(ui.End).Children(func() {
									if uikit.Button(c.Key("collapse-bottom"), locales.T("agentSessionCollapse"), uikit.ButtonProps{
										Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
									}).Clicked() {
										block.expanded = false
									}
								})
							}
						}
					})
				})
			})
		})
	})

	var outOffset float32
	if outputBodyCol.ID() != 0 {
		rb, ob := row.Bounds(), outputBodyCol.Bounds()
		if rb.H > 0 && ob.Y >= rb.Y {
			outOffset = ob.Y - rb.Y
		}
	}
	return row, outOffset, linesDrawn
}

func agentFindLineRange(prefix []int, lineH, relTop, relBot float32, totalLines int) (int, int) {
	if totalLines <= 0 {
		return 0, -1
	}
	first := 0
	if relTop > 0 {
		targetRow := int(relTop / lineH)
		lo, hi := 0, totalLines-1
		for lo < hi {
			mid := lo + (hi-lo)/2
			if prefix[mid+1] <= targetRow {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		first = max(0, lo-agentLineOverscan)
	}
	last := totalLines - 1
	if relBot >= 0 {
		targetRow := int(math.Ceil(float64(relBot / lineH)))
		lo, hi := first, totalLines-1
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			if prefix[mid] <= targetRow {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		last = min(totalLines-1, lo+agentLineOverscan)
	} else {
		last = min(totalLines-1, first+agentLineOverscan)
	}
	return first, last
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
		return fmt.Sprintf(locales.T("agentSessionExit"), *code)
	}
	return mcpStageName(result.status)
}

func (style *agentRecordStyle) pill(c *ui.Context, label string, tone uikit.Tone, dot bool) {
	t := theme.Current()

	colors := style.badges[tone]
	ui.Row(c).Height(t.Size.BadgeSmall).Shrink(0).Padding(0, 7).Gap(4).AlignItems(ui.Center).Radius(t.Radius.Pill).
		Background(uikit.Color(colors.bg)).Role(ui.RoleStatus).Label(label).Children(func() {
		if dot {
			ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
				Background(uikit.Color(colors.dot)).Shrink(0).PassThrough()
		}
		style.label(c, label).Font(t.Font.Family.Ui).FontSize(t.Font.Size.Caption).
			TextColor(uikit.Color(colors.ink)).SingleLine().PassThrough()
	})
}

// The record keeps the latest sessions and blocks, and each block its latest output lines.
const (
	agentSessionLimit   = 50
	agentBlockLimit     = 200
	agentLineLimit      = 2000
	agentBlockByteLimit = 512 * 1024
	// agentPendingLimit ends an output line that has no line feed.
	agentPendingLimit = 16 * 1024
	agentStringLimit  = 4 * 1024
)

// agentAllSessionsID selects the merged live activity stream across all AI sessions.
const agentAllSessionsID = "__all__"

// agentView is the read-only record of what one access key does on one
// connection through MCP: one block for each operation. Each call is an
// independent non-PTY operation, so it lives in MCP live sessions rather than
// crowding manual terminal tabs.
type agentView struct {
	id           string
	seq          int
	keyID        string
	keyName      string
	connectionID string
	endpoint     host
	blocks       []*agentBlock
	running      map[string]*agentBlock // by operation ID
	last         time.Time
	scroll       terminalScrollState
	virtual      agentVirtualState
	contentWidth float32
	unread       bool
	itemsRev     uint64
	cachedItems  []agentCardItem
}

type agentSpanCacheKey struct {
	palette      agentRecordPaletteKey
	boldIsBright bool
}

// agentBlock is one operation: its request, its output and how it ended.
type agentBlock struct {
	request mcpserver.Activity
	// lines are the finished output lines of both streams, as they arrived.
	lines   []terminalLine
	bytes   int
	streams [2]agentStream
	// dropped counts earlier lines given up to agentLineLimit / agentBlockByteLimit.
	dropped int
	// results has one entry, or for an accepted transfer its queueing and
	// latest task state, replaced when the task is resumed or changes state.
	results  []agentResult
	queued   bool
	expanded bool

	// Render-side caches populated lazily and invalidated only on mutation.
	syncedFromCore      bool
	syncedDropped       int
	syncedLines         int
	syncedPendingStdout string
	syncedPendingStderr string
	syncedResults       int
	syncedRunning       bool
	inputPrepared       bool
	inputText           string
	inputLines          []terminalLine
	tailLines           []terminalLine
	tailDirty           bool
	spanKey             agentSpanCacheKey
	lineSpans           map[int][]ui.Span
	wrapWidth           float32
	wrapAdvance         float32
	wrapDropped         int
	wrapCount           int
	wrapPrefix          []int
}

// agentStream is stdout or stderr: what of an escape sequence and of a line
// is still to come, and the colors in force.
type agentStream struct {
	filter  agentFilter
	text    terminalTextState
	pending []byte
}

type agentResult struct {
	status, detail string
	cleanDetail    string
	exitCode       *int
	elapsed        time.Duration
}

func (r *agentResult) cleanedDetail() string {
	if r.cleanDetail == "" && r.detail != "" {
		r.cleanDetail = strings.Join(strings.Fields(agentText(r.detail)), " ")
	}
	return r.cleanDetail
}

func (b *agentBlock) preparedInput() (string, []terminalLine) {
	if !b.inputPrepared {
		b.inputText = agentRequestText(b.request)
		for line := range strings.SplitSeq(b.inputText, "\n") {
			b.inputLines = append(b.inputLines, terminalLine{{Text: line, Bold: true}})
		}
		b.inputPrepared = true
	}
	return b.inputText, b.inputLines
}

func (b *agentBlock) cachedTail() []terminalLine {
	if b.syncedFromCore {
		return b.tailLines
	}
	hasPending := len(b.streams[0].pending) > 0 || len(b.streams[1].pending) > 0
	if !hasPending {
		b.tailLines = nil
		b.tailDirty = false
		return nil
	}
	if b.tailDirty || len(b.tailLines) == 0 {
		b.tailLines = b.tail()
		b.tailDirty = false
	}
	return b.tailLines
}

func (b *agentBlock) totalLineCount() int {
	return len(b.lines) + len(b.cachedTail())
}

func (b *agentBlock) lineAt(idx int, tail []terminalLine) terminalLine {
	if idx < len(b.lines) {
		return b.lines[idx]
	}
	return tail[idx-len(b.lines)]
}

func (b *agentBlock) cachedOutputSpans(absIdx int, line terminalLine, scheme *termtheme.Scheme, style terminalTextStyle, key agentSpanCacheKey) []ui.Span {
	if b.spanKey != key || b.lineSpans == nil || len(b.lineSpans) > agentSpanCacheLimit {
		b.spanKey = key
		b.lineSpans = make(map[int][]ui.Span, 64)
	}
	if spans, ok := b.lineSpans[absIdx]; ok {
		return spans
	}
	spans := terminalSpans(line, scheme, style, 0, 0)
	b.lineSpans[absIdx] = spans
	return spans
}

func (b *agentBlock) ensureWrapPrefix(totalLines int, tail []terminalLine, textWidth, monoAdvance float32) int {
	if b.wrapWidth == textWidth && b.wrapAdvance == monoAdvance &&
		b.wrapDropped == b.dropped && b.wrapCount == totalLines && len(b.wrapPrefix) == totalLines+1 {
		return b.wrapPrefix[totalLines]
	}
	prefix := make([]int, totalLines+1)
	for i := 0; i < totalLines; i++ {
		prefix[i+1] = prefix[i] + estimateAgentLineRows(b.lineAt(i, tail), textWidth, monoAdvance)
	}
	b.wrapWidth, b.wrapAdvance = textWidth, monoAdvance
	b.wrapDropped, b.wrapCount = b.dropped, totalLines
	b.wrapPrefix = prefix
	return prefix[totalLines]
}

func (a *app) bumpAgentRev() {
	a.agentRev++
}

// syncMCPActivity incrementally reconciles desktop's virtualized agent views
// with headless mcpCtrl.Activity(), parsing only newly appended output lines
// while preserving per-session scroll, virtual height, span, and wrap caches.
func (a *app) syncMCPActivity() {
	if a.mcpCtrl == nil {
		return
	}
	store := a.mcpCtrl.Activity()
	rev := store.Rev()
	if rev == a.mcpActivityRev {
		return
	}
	snap := store.ActivitySnapshot()
	a.syncMCPActivitySnapshot(snap, store)
}

func (a *app) syncMCPActivitySnapshot(snap mcpctrl.ActivitySnapshot, store *mcpctrl.ActivityStore) {
	if a.agents == nil {
		a.agents = map[string]*agentView{}
	}
	seenSessions := make(map[string]struct{}, len(snap.Sessions))
	for _, s := range snap.Sessions {
		seenSessions[s.ID] = struct{}{}
		view := a.agents[s.ID]
		if view == nil {
			view = &agentView{
				id:           s.ID,
				seq:          int(s.Seq),
				keyID:        s.KeyID,
				connectionID: s.ConnectionID,
				running:      map[string]*agentBlock{},
				scroll:       terminalScrollState{offset: ui.ScrollState{Y: math.MaxFloat32}},
			}
			a.agents[s.ID] = view
		}
		view.seq = int(s.Seq)
		view.last = s.LastAt
		view.keyID = s.KeyID
		view.keyName = s.KeyName
		view.connectionID = s.ConnectionID
		view.endpoint = a.agentEndpointFor(s.Connection)

		existingBlocks := make(map[string]*agentBlock, len(view.blocks))
		for _, blk := range view.blocks {
			existingBlocks[blk.request.OperationID] = blk
		}

		nextBlocks := make([]*agentBlock, len(s.Operations))
		nextRunning := make(map[string]*agentBlock, s.RunningCount)
		viewMutated := len(view.blocks) != len(s.Operations)

		for i, op := range s.Operations {
			blk := existingBlocks[op.OperationID]
			if blk == nil {
				blk = &agentBlock{
					request: mcpserver.Activity{
						OperationID: op.OperationID,
						KeyID:       s.KeyID,
						KeyName:     s.KeyName,
						Tool:        op.Tool,
						Command:     op.Command,
						Path:        op.Path,
						LocalPath:   op.LocalPath,
						Connection:  s.Connection,
						At:          op.StartedAt,
					},
					syncedFromCore: true,
				}
				blk.preparedInput()
				viewMutated = true
			}
			if syncAgentBlockFromSnapshot(blk, op) {
				viewMutated = true
			}
			nextBlocks[i] = blk
			if op.Running {
				nextRunning[op.OperationID] = blk
			}
		}

		view.blocks = nextBlocks
		view.running = nextRunning

		if s.Unread && a.agentSessionVisible(view) {
			view.unread = false
			if store != nil {
				store.MarkRead(s.ID)
			}
		} else {
			view.unread = s.Unread
		}
		if viewMutated {
			if view.scroll.offset.Y >= view.scroll.offset.MaxY {
				view.scroll.offset.Y = math.MaxFloat32
			}
			if a.mcp.agentAllScroll.offset.Y >= a.mcp.agentAllScroll.offset.MaxY {
				a.mcp.agentAllScroll.offset.Y = math.MaxFloat32
			}
		}
	}

	for id := range a.agents {
		if _, ok := seenSessions[id]; !ok {
			delete(a.agents, id)
			if a.mcp.selectedAgentID == id {
				a.mcp.selectedAgentID = ""
			}
		}
	}
	if len(a.agents) <= 1 && a.mcp.selectedAgentID == agentAllSessionsID {
		a.mcp.selectedAgentID = ""
	}
	if store != nil {
		a.mcpActivityRev = store.Rev()
	} else {
		a.mcpActivityRev = snap.Rev
	}
	a.bumpAgentRev()
}

func syncAgentBlockFromSnapshot(b *agentBlock, op mcpctrl.ActivityOperationSnapshot) bool {
	if b.syncedFromCore &&
		b.syncedDropped == op.DroppedLines &&
		b.syncedLines == len(op.Lines) &&
		b.syncedPendingStdout == op.PendingStdout &&
		b.syncedPendingStderr == op.PendingStderr &&
		b.syncedResults == len(op.Results) &&
		b.syncedRunning == op.Running {
		return false
	}

	b.syncedFromCore = true
	b.queued = op.Queued
	b.bytes = op.OutputBytes
	b.dropped = op.DroppedLines

	rebuild := b.syncedDropped != op.DroppedLines || len(op.Lines) < b.syncedLines
	if rebuild {
		b.streams[0].text = terminalTextState{}
		b.streams[1].text = terminalTextState{}
		b.lines = nil
		b.lineSpans = nil
		b.wrapPrefix = nil
		b.syncedLines = 0
		b.syncedDropped = op.DroppedLines
	}

	if len(op.Lines) > b.syncedLines {
		for _, line := range op.Lines[b.syncedLines:] {
			streamIdx := 0
			if line.Stderr {
				streamIdx = 1
			}
			parsed, _ := b.streams[streamIdx].text.parse(line.Text + "\n")
			if streamIdx == 1 {
				agentMarkErrors(parsed)
			}
			if len(parsed) == 0 {
				b.lines = append(b.lines, terminalLine{})
			} else {
				b.lines = append(b.lines, parsed...)
			}
		}
		b.syncedLines = len(op.Lines)
	}

	if rebuild || b.syncedPendingStdout != op.PendingStdout || b.syncedPendingStderr != op.PendingStderr {
		var tail []terminalLine
		for streamIdx, raw := range [2]string{op.PendingStdout, op.PendingStderr} {
			if raw == "" {
				continue
			}
			copyState := b.streams[streamIdx].text
			parsed, _ := copyState.parse(raw)
			if streamIdx == 1 {
				agentMarkErrors(parsed)
			}
			tail = append(tail, parsed...)
		}
		b.tailLines = tail
		b.tailDirty = false
		b.syncedPendingStdout = op.PendingStdout
		b.syncedPendingStderr = op.PendingStderr
	}

	if len(b.results) != len(op.Results) || resultsDiffer(b.results, op.Results) {
		results := make([]agentResult, len(op.Results))
		for i, r := range op.Results {
			results[i] = agentResult{
				status:      r.Status,
				detail:      r.Detail,
				cleanDetail: r.CleanDetail,
				exitCode:    r.ExitCode,
				elapsed:     r.Elapsed,
			}
		}
		b.results = results
		b.syncedResults = len(op.Results)
	}
	b.syncedRunning = op.Running
	return true
}

func resultsDiffer(local []agentResult, remote []mcpctrl.ActivityResult) bool {
	if len(local) != len(remote) {
		return true
	}
	for i := range local {
		if local[i].status != remote[i].Status || local[i].detail != remote[i].Detail || local[i].elapsed != remote[i].Elapsed {
			return true
		}
	}
	return false
}

func (a *app) agentEndpointFor(connection mcpserver.Connection) host {
	if existing, ok := a.hostByID(hostID(connection.DisplayID())); ok {
		endpoint := cloneHostEndpoint(existing)
		endpoint.protocol = connection.Protocol
		endpoint.name, endpoint.user, endpoint.address, endpoint.port = connection.Name, connection.User, connection.Host, connection.Port
		return endpoint
	}
	return agentEndpoint(connection)
}

// agentActivity runs on the window thread for every MCP activity, in order.
func (a *app) agentActivity(event mcpserver.Activity) {
	if a.ctx != nil && a.ctx.Err() != nil {
		return
	}
	displayID := event.Connection.DisplayID()
	id := event.KeyID + "\x00" + displayID
	view := a.agents[id]
	if event.Phase == mcpserver.ActivityStarted {
		if view == nil {
			a.nextAgentSeq++
			view = &agentView{
				id:           id,
				seq:          a.nextAgentSeq,
				keyID:        event.KeyID,
				connectionID: displayID,
				running:      map[string]*agentBlock{},
				scroll:       terminalScrollState{offset: ui.ScrollState{Y: math.MaxFloat32}},
			}
			if a.agents == nil {
				a.agents = map[string]*agentView{}
			}
			a.agents[id] = view
		}
		view.last, view.keyID, view.keyName, view.connectionID = event.At, event.KeyID, event.KeyName, displayID
		view.endpoint = agentEndpoint(event.Connection)
		block := &agentBlock{request: event}
		block.preparedInput()
		view.running[event.OperationID] = block
		view.blocks = append(view.blocks, block)
		view.trimBlocks()
		a.trimAgentViews()
		a.bumpAgentRev()
		a.agentChanged(view)
		return
	}
	if view == nil {
		return
	}
	block := view.running[event.OperationID]
	if block == nil {
		return
	}
	view.last = event.At
	if event.Phase == mcpserver.ActivityOutput {
		stream := 0
		if event.Stderr {
			stream = 1
		}
		block.write(stream, event.Data)
		a.bumpAgentRev()
		a.agentChanged(view)
		return
	}
	block.flush()
	res := agentResult{
		status: event.Status, detail: event.Error, exitCode: event.ExitCode, elapsed: event.At.Sub(block.request.At),
	}
	res.cleanedDetail()
	block.results = append(block.results, res)
	if event.Status == "queued" {
		block.queued = true
	} else {
		delete(view.running, event.OperationID)
		view.trimBlocks()
	}
	a.bumpAgentRev()
	a.agentChanged(view)
}

func agentEndpoint(connection mcpserver.Connection) host {
	var endpoint host
	endpoint.protocol = connection.Protocol
	endpoint.name, endpoint.user, endpoint.address, endpoint.port = connection.Name, connection.User, connection.Host, connection.Port
	return endpoint
}

func (a *app) trimAgentViews() {
	for len(a.agents) > agentSessionLimit {
		var oldest *agentView
		for _, view := range a.agents {
			if len(view.running) > 0 {
				continue
			}
			if oldest == nil || view.last.Before(oldest.last) || (view.last.Equal(oldest.last) && view.seq < oldest.seq) {
				oldest = view
			}
		}
		if oldest == nil {
			return
		}
		delete(a.agents, oldest.id)
		if a.mcp.selectedAgentID == oldest.id {
			a.mcp.selectedAgentID = ""
		}
	}
}

// A burst can exceed the limit while its operations are still running.
func (v *agentView) trimBlocks() {
	excess := len(v.blocks) - agentBlockLimit
	if excess <= 0 {
		return
	}
	v.blocks = slices.DeleteFunc(v.blocks, func(block *agentBlock) bool {
		if excess == 0 || v.running[block.request.OperationID] == block {
			return false
		}
		excess--
		return true
	})
}

// write adds a chunk of one stream: its finished lines join the block, and
// the rest waits for its line feed.
func (b *agentBlock) write(stream int, data []byte) {
	s := &b.streams[stream]
	s.pending = append(s.pending, s.filter.filter(data)...)
	b.tailDirty = true
	end := bytes.LastIndexByte(s.pending, '\n') + 1
	if end == 0 && len(s.pending) > agentPendingLimit {
		end = len(s.pending)
		// The writer may split a UTF-8 rune across chunks.
		for at := end - 1; at > end-utf8.UTFMax; at-- {
			if utf8.RuneStart(s.pending[at]) {
				if !utf8.FullRune(s.pending[at:]) {
					end = at
				}
				break
			}
		}
	}
	if end == 0 {
		return
	}
	b.add(stream, s.pending[:end])
	s.pending = append(s.pending[:0], s.pending[end:]...)
	if cap(s.pending) > 4*agentPendingLimit && len(s.pending) <= agentPendingLimit {
		s.pending = slices.Clone(s.pending)
	}
}

// flush ends the lines left unfinished when the operation ends.
func (b *agentBlock) flush() {
	for stream := range b.streams {
		if s := &b.streams[stream]; len(s.pending) > 0 {
			b.add(stream, s.pending)
			s.pending = nil
		}
	}
	b.tailLines = nil
	b.tailDirty = false
}

func terminalLineBytes(line terminalLine) int {
	n := 0
	for _, span := range line {
		n += len(span.Text)
	}
	return n
}

func splitTerminalLineBytes(line terminalLine, limit int) []terminalLine {
	if limit <= 0 || terminalLineBytes(line) <= limit {
		return []terminalLine{line}
	}
	var out []terminalLine
	var cur terminalLine
	curBytes := 0
	flushLine := func() {
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
			curBytes = 0
		}
	}
	for _, span := range line {
		for len(span.Text) > 0 {
			avail := limit - curBytes
			if avail <= 0 {
				flushLine()
				avail = limit
			}
			if len(span.Text) <= avail {
				cur = append(cur, span)
				curBytes += len(span.Text)
				break
			}
			cut := avail
			for cut > 0 && !utf8.RuneStart(span.Text[cut]) {
				cut--
			}
			if cut == 0 {
				if curBytes > 0 {
					flushLine()
					continue
				}
				_, cut = utf8.DecodeRuneInString(span.Text)
			}
			part := span
			part.Text = span.Text[:cut]
			cur = append(cur, part)
			curBytes += cut
			span.Text = span.Text[cut:]
			if curBytes >= limit {
				flushLine()
			}
		}
	}
	flushLine()
	return out
}

func (b *agentBlock) add(stream int, text []byte) {
	lines, _ := b.streams[stream].text.parse(strings.ToValidUTF8(string(text), "\uFFFD"))
	if stream == 1 {
		agentMarkErrors(lines)
	}
	for _, line := range lines {
		for _, chunk := range splitTerminalLineBytes(line, agentPendingLimit) {
			b.lines = append(b.lines, chunk)
			b.bytes += terminalLineBytes(chunk)
		}
	}
	drop := 0
	for len(b.lines)-drop > agentLineLimit || (len(b.lines)-drop > 1 && b.bytes > agentBlockByteLimit) {
		b.bytes -= terminalLineBytes(b.lines[drop])
		drop++
	}
	if drop > 0 {
		// Copy to release the text of the lines given up.
		b.lines, b.dropped = slices.Clone(b.lines[drop:]), b.dropped+drop
	}
}

// tail is the unfinished line of each stream, shown while its rest is awaited.
func (b *agentBlock) tail() []terminalLine {
	var lines []terminalLine
	for stream := range b.streams {
		s := b.streams[stream]
		if len(s.pending) == 0 {
			continue
		}
		// s is a copy: parsing ahead must not move the stream's own colors.
		parsed, _ := s.text.parse(strings.ToValidUTF8(string(s.pending), "\uFFFD"))
		if stream == 1 {
			agentMarkErrors(parsed)
		}
		for _, line := range parsed {
			lines = append(lines, splitTerminalLineBytes(line, agentPendingLimit)...)
		}
	}
	return lines
}

// agentMarkErrors gives stderr text that has no color of its own the palette's red.
func agentMarkErrors(lines []terminalLine) {
	for _, line := range lines {
		for i := range line {
			if line[i].Foreground.kind == terminalDefault {
				line[i].Foreground = terminalIndexed(1)
			}
		}
	}
}

// agentChanged follows new content when the record was scrolled to its end.
func (a *app) agentChanged(view *agentView) {
	if view.scroll.offset.Y >= view.scroll.offset.MaxY {
		view.scroll.offset.Y = math.MaxFloat32
	}
	if a.mcp.agentAllScroll.offset.Y >= a.mcp.agentAllScroll.offset.MaxY {
		a.mcp.agentAllScroll.offset.Y = math.MaxFloat32
	}
	if !a.agentSessionVisible(view) {
		view.unread = true
	}
}

func (a *app) agentSessionVisible(view *agentView) bool {
	if a.activeSection() != sectionMCP || a.mcp.activeTab != mcpTabSessions {
		return false
	}
	if a.mcp.selectedAgentID == agentAllSessionsID {
		return true
	}
	if a.mcp.selectedAgentID == view.id {
		return true
	}
	if a.mcp.selectedAgentID == "" {
		views := a.sortedAgentViews()
		return len(views) > 0 && views[0] == view
	}
	return false
}

func (a *app) sortedAgentViews() []*agentView {
	a.syncMCPActivity()
	if len(a.agents) == 0 {
		return nil
	}
	if a.agentRev != 0 && a.agentCache.sortedViewsRev == a.agentRev && a.agentCache.sortedViewsCount == len(a.agents) {
		return a.agentCache.sortedViews
	}
	views := make([]*agentView, 0, len(a.agents))
	for _, view := range a.agents {
		views = append(views, view)
	}
	slices.SortFunc(views, func(left, right *agentView) int {
		if order := right.last.Compare(left.last); order != 0 {
			return order
		}
		return left.seq - right.seq
	})
	if a.agentRev != 0 {
		a.agentCache.sortedViews = views
		a.agentCache.sortedViewsRev = a.agentRev
		a.agentCache.sortedViewsCount = len(a.agents)
	}
	return views
}

func (a *app) agentRunningCount() int {
	a.syncMCPActivity()
	total := 0
	for _, view := range a.agents {
		total += len(view.running)
	}
	return total
}

func (a *app) agentUnreadCount() int {
	a.syncMCPActivity()
	total := 0
	for _, view := range a.agents {
		if view.unread {
			total++
		}
	}
	return total
}

func (a *app) agentIdleCount() int {
	a.syncMCPActivity()
	total := 0
	for _, view := range a.agents {
		if len(view.running) == 0 {
			total++
		}
	}
	return total
}

// agentViewFor finds the record of an audited operation's key and connection,
// if this run has one.
func (a *app) agentViewFor(keyID, connectionID string) *agentView {
	a.syncMCPActivity()
	display := connectionID
	for _, connection := range a.mcpConnections() {
		if connection.ID == connectionID {
			display = connection.DisplayID()
			break
		}
	}
	return a.agents[keyID+"\x00"+display]
}

// revealAgentSession switches to the MCP live sessions tab and selects the
// requested session (or keeps/selects the latest session when view is nil).
func (a *app) revealAgentSession(view *agentView) {
	a.syncMCPActivity()
	a.agentPopoverOpen = false
	a.switchSection(sectionMCP)
	a.mcp.activeTab = mcpTabSessions
	if view != nil {
		a.mcp.selectedAgentID = view.id
		view.unread = false
		if a.mcpCtrl != nil {
			a.mcpCtrl.Activity().MarkRead(view.id)
		}
		return
	}
	if a.mcp.selectedAgentID == agentAllSessionsID {
		for _, item := range a.agents {
			item.unread = false
		}
		if a.mcpCtrl != nil {
			a.mcpCtrl.Activity().MarkAllRead()
		}
		return
	}
	if selected := a.agents[a.mcp.selectedAgentID]; selected != nil {
		selected.unread = false
		if a.mcpCtrl != nil {
			a.mcpCtrl.Activity().MarkRead(selected.id)
		}
		return
	}
	if views := a.sortedAgentViews(); len(views) > 0 {
		a.mcp.selectedAgentID = views[0].id
		views[0].unread = false
		if a.mcpCtrl != nil {
			a.mcpCtrl.Activity().MarkRead(views[0].id)
		}
	}
}

func (a *app) clearAgentSession(view *agentView) bool {
	if view == nil || len(view.running) > 0 {
		return false
	}
	if a.mcpCtrl != nil {
		a.mcpCtrl.Activity().ClearSession(view.id)
		a.mcpActivityRev = a.mcpCtrl.Activity().Rev()
	}
	delete(a.agents, view.id)
	if a.mcp.selectedAgentID == view.id {
		a.mcp.selectedAgentID = ""
	}
	a.bumpAgentRev()
	return true
}

func (a *app) clearIdleAgentSessions() int {
	if a.mcpCtrl != nil {
		a.mcpCtrl.Activity().PruneIdleSessions()
		a.mcpActivityRev = a.mcpCtrl.Activity().Rev()
	}
	removed := 0
	for id, view := range a.agents {
		if len(view.running) > 0 {
			continue
		}
		delete(a.agents, id)
		if a.mcp.selectedAgentID == id {
			a.mcp.selectedAgentID = ""
		}
		removed++
	}
	if len(a.agents) <= 1 && a.mcp.selectedAgentID == agentAllSessionsID {
		a.mcp.selectedAgentID = ""
	}
	if removed > 0 {
		a.bumpAgentRev()
	}
	return removed
}

// agentText keeps control characters out of request text.
func agentText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, value)
}

// agentRequestText is what the operation was asked to run, read or write.
func agentRequestText(event mcpserver.Activity) string {
	if event.Tool == "ssh_exec" {
		return agentText(event.Command)
	}
	target := agentText(event.Path)
	if event.LocalPath != "" {
		target += "  ⇄  " + agentText(event.LocalPath)
	}
	return target
}

// agentFilter passes command output on with its colors but nothing else that
// is not text: of the escape sequences only SGR survives, and of the control
// characters only tab, line feed and carriage return. A sequence may be split
// between chunks.
type agentFilter struct {
	state       int
	pending     []byte
	stringBytes int
}

const (
	agentGround = iota
	agentEscape
	agentCSI
	agentString // OSC, DCS, APC, PM and SOS run to BEL or ST
	agentStringEscape
)

func (f *agentFilter) filter(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for _, b := range data {
		switch f.state {
		case agentGround:
			switch {
			case b == 0x1b:
				f.state, f.pending = agentEscape, append(f.pending[:0], b)
			case b == '\n' || b == '\r' || b == '\t' || b >= 0x20 && b != 0x7f:
				out = append(out, b)
			}
		case agentEscape:
			switch b {
			case '[':
				f.state, f.pending = agentCSI, append(f.pending, b)
			case ']', 'P', '_', '^', 'X':
				f.state, f.stringBytes = agentString, 0
			default:
				f.state = agentGround
			}
		case agentCSI:
			switch {
			case b >= 0x40 && b <= 0x7e:
				if b == 'm' {
					out = append(append(out, f.pending...), b)
				}
				f.state = agentGround
			case b == 0x1b:
				f.state, f.pending = agentEscape, append(f.pending[:0], b)
			case len(f.pending) < 64:
				f.pending = append(f.pending, b)
			default:
				f.state = agentGround
			}
		case agentString:
			switch b {
			case 0x07:
				f.state, f.stringBytes = agentGround, 0
			case 0x1b:
				f.stringBytes++
				if f.stringBytes >= agentStringLimit {
					f.state, f.stringBytes = agentGround, 0
				} else {
					f.state = agentStringEscape
				}
			default:
				f.stringBytes++
				if f.stringBytes >= agentStringLimit {
					f.state, f.stringBytes = agentGround, 0
				}
			}
		case agentStringEscape:
			if b == '\\' {
				f.state, f.stringBytes = agentGround, 0
			} else {
				f.stringBytes++
				if f.stringBytes >= agentStringLimit {
					f.state, f.stringBytes = agentGround, 0
				} else if b != 0x1b {
					f.state = agentString
				}
			}
		}
	}
	return out
}
