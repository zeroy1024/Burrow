package mcpview

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

type agentEndpointInfo struct {
	name     string
	protocol string
	user     string
	address  string
	port     int
}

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
	revision     uint64
	expanded     bool
	running      bool
	last         bool
}

type agentVirtualState struct {
	width       float32
	font        ui.Font
	heights     map[string]agentMeasuredCard
	anchorID    string
	anchorY     float32
	anchorLine  int
	anchorLineY float32
	selectedOps map[string][]int
	positions   map[uint64]agentOutputPosition
	focused     agentOutputPosition
	// Metrics inspected by benchmarks/tests.
	lastRenderedCards int
	lastRenderedLines int
}

type agentOutputPosition struct {
	op   string
	line int // Absolute output index, or -1 for the rest of a card.
}

// MyGo clears a selection if an endpoint disappears. Resolve both endpoints
// against the previous tree before a large scroll can replace either one.
func (vs *agentVirtualState) prepareSelection(column ui.Element, style *agentRecordStyle) {
	clear(vs.selectedOps)
	if !column.FocusWithin() && !column.Selecting() {
		vs.focused = agentOutputPosition{}
		return
	}
	if vs.positions == nil {
		vs.positions = make(map[uint64]agentOutputPosition)
		vs.selectedOps = make(map[string][]int)
	}
	pin := func(pos agentOutputPosition) {
		if pos.op != "" {
			vs.selectedOps[pos.op] = append(vs.selectedOps[pos.op], pos.line)
		}
	}
	pin(vs.focused)
	if parts := column.SelectedTexts(); len(parts) > 0 {
		pin(vs.positions[parts[0].ID])
		pin(vs.positions[parts[len(parts)-1].ID])
	}
	clear(vs.positions)
	style.virtual = vs
	style.gaps = make(agentTextGaps)
	vt.SetSelectionCopyText(column, style.gaps.copyText)
}

type agentViewportWindow struct {
	scroll         *vt.ScrollState
	virtual        *agentVirtualState
	viewportHeight float32
}

type agentLineViewport struct {
	active       bool
	cardTop      float32
	visTop       float32
	visBot       float32
	layout       agentTextLayout
	outputOffset float32
	selected     []int
}

const (
	agentCollapsedLimit          = 20
	agentCollapsedHead           = 10
	agentCollapsedTail           = 6
	agentRunningPreview          = 18
	agentLineVirtualThreshold    = 48
	agentBottomCollapseThreshold = 40
	agentOverscanPx              = 320
	agentLineOverscan            = 12
	agentSpanCacheLimit          = 512
)

func (v *View) agentCardList(c *ui.Context, items []agentCardItem, contentWidth float32, scheme *termtheme.Scheme) {
	v.agentCardListVirtual(c, items, contentWidth, scheme, agentViewportWindow{})
}

func (v *View) agentCardListVirtual(c *ui.Context, items []agentCardItem, contentWidth float32, scheme *termtheme.Scheme, viewport agentViewportWindow) {
	t := v.theme()
	prefs := v.termPrefs()
	column := ui.Column(c).FillWidth().MinWidth(0).Selectable()
	colWidth := float32(0)
	if contentWidth > 0 {
		colWidth = max(1, contentWidth-2*t.Space.XL)
		column.Width(colWidth).Shrink(0)
	}
	colors := uikit.ResolveTerminalColors(scheme, prefs.Background, false)
	surface := v.deps.Surfaces.Surface(colors.Background)
	monoFamily := strings.Join(prefs.FontFamily, ", ")
	key := agentRecordPaletteKey{
		theme:      t,
		surface:    surface,
		scheme:     scheme.PaletteKey(),
		background: colors.Background,
		monoFamily: monoFamily,
		monoSize:   prefs.FontSize,
	}
	cache := ui.Local(column, "agent-record-palette", func() agentRecordPaletteCache {
		return agentRecordPaletteCache{}
	})
	if cache.key != key {
		palette := newAgentRecordPalette(t, surface, scheme, colors)
		palette.monoAdvance = measureMonoAdvance(monoFamily, prefs.FontSize)
		cache.key, cache.palette = key, palette
	}
	style := agentRecordStyle{
		agentRecordPalette: &cache.palette,
		paletteKey:         key,
		selected:           vt.Selection(column),
	}
	column.SelectionColor(uikit.Color(style.scheme.SelectionBg))

	railWidth := t.Size.ControlSm + t.Space.MD
	if colWidth == 0 {
		// On the first frame the feed has not been measured yet.
		winW, _ := c.Size()
		colWidth = max(t.Size.McpMainMinWidth, winW-t.Size.McpSessionListWidth-2*t.Space.XL)
	}
	layout := agentTextLayout{
		width:   max(1, colWidth-railWidth-2*(t.Space.MD+t.Size.Hairline)),
		font:    ui.Font{Family: monoFamily, Size: prefs.FontSize, Lang: c.Locale(), LineHeight: prefs.LineHeight / prefs.FontSize},
		advance: style.monoAdvance,
		scheme:  &style.scheme,
	}
	metrics := layout.font.Metrics()
	layout.lineHeight = max(prefs.LineHeight, metrics.Ascent+metrics.Descent)

	virtualActive := viewport.scroll != nil && viewport.virtual != nil && viewport.viewportHeight > 0 && len(items) > 0
	first, last := 0, len(items)-1
	var offsets []float32
	var visTop, visBot float32
	var geometryChanged bool
	if virtualActive {
		vs := viewport.virtual
		vs.prepareSelection(column, &style)
		geometryChanged = vs.heights == nil || vs.width != colWidth || vs.font != layout.font
		if geometryChanged {
			vs.width, vs.font = colWidth, layout.font
			vs.heights = make(map[string]agentMeasuredCard, min(len(items), agentBlockLimit))
		} else if len(vs.heights) > agentBlockLimit*2 {
			clear(vs.heights)
		}
		offsets = make([]float32, len(items)+1)
		scroll := &viewport.scroll.Offset
		autoFollow := scroll.Y >= math.MaxFloat32/2
		anchorIdx := -1
		for i, item := range items {
			opID := item.block.request.OperationID
			if opID == vs.anchorID && anchorIdx < 0 {
				anchorIdx = i
			}
			isLast := i == len(items)-1
			m, ok := vs.heights[opID]
			if !ok || m.revision != item.block.layoutRevision || m.expanded != item.block.expanded || m.running != item.running || m.last != isLast {
				// During resize don't shape the history of every offscreen
				// operation. Mounted cards replace estimates with their bounds.
				m = agentMeasuredCard{revision: item.block.layoutRevision, expanded: item.block.expanded, running: item.running, last: isLast}
				measure := layout
				nearViewport := math.Abs(float64(offsets[i]-scroll.Y)) <= float64(viewport.viewportHeight+agentOverscanPx)
				measure.estimateOnly = !nearViewport && i != anchorIdx && !(isLast && autoFollow)
				m.height, m.outputOffset = estimateAgentCardHeight(t, item, measure, isLast)
				vs.heights[opID] = m
			}
			offsets[i+1] = offsets[i] + m.height
		}
		totalH := offsets[len(items)]
		if !autoFollow && anchorIdx >= 0 && scroll.MaxY > 0 && scroll.Y < scroll.MaxY-4 {
			delta := offsets[anchorIdx] - vs.anchorY
			// A resize or eviction can move the paragraph within the same
			// expanded card. Preserve its position while reading history.
			block := items[anchorIdx].block
			line := vs.anchorLine - block.dropped
			if vs.anchorLineY > 0 && block.expanded && line >= 0 && line+1 < len(block.wrapPrefix) {
				delta += vs.heights[vs.anchorID].outputOffset + float32(block.wrapPrefix[line]) - vs.anchorLineY
			}
			scroll.Y = max(0, scroll.Y+delta)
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
		visibleFirst := agentFindFirstCard(offsets, effectiveY)
		block := items[visibleFirst].block
		vs.anchorID = block.request.OperationID
		vs.anchorY = offsets[visibleFirst]
		vs.anchorLineY = 0
		if block.expanded && len(block.wrapPrefix) > 1 {
			out := vs.heights[vs.anchorID].outputOffset
			rel := effectiveY - vs.anchorY - out - t.Space.XL
			line, exact := slices.BinarySearch(block.wrapPrefix, float64(rel))
			if !exact {
				line--
			}
			if line >= 0 && line+1 < len(block.wrapPrefix) {
				vs.anchorLine = block.dropped + line
				vs.anchorLineY = out + float32(block.wrapPrefix[line])
			}
		}
	}

	renderedCards := 0
	renderedLines := 0
	column.Children(func() {
		render := func(index int) {
			item := items[index]
			opID := item.block.request.OperationID
			isLast := index == len(items)-1
			var lineVP agentLineViewport
			if virtualActive {
				lineVP = agentLineViewport{
					active:       true,
					cardTop:      offsets[index],
					visTop:       visTop,
					visBot:       visBot,
					layout:       layout,
					outputOffset: viewport.virtual.heights[opID].outputOffset,
					selected:     viewport.virtual.selectedOps[opID],
				}
			}
			style.opID = opID
			row, outOffset, linesDrawn := v.agentTimelineStep(c, item.block, item.running, item.source, isLast, &style, lineVP)
			renderedCards++
			renderedLines += linesDrawn
			// Bounds describe the previous frame and may use a different width.
			if virtualActive && !geometryChanged {
				if h := row.Bounds().H; h > 0 {
					m := viewport.virtual.heights[opID]
					m.height = h
					if outOffset > 0 {
						m.outputOffset = outOffset
					}
					viewport.virtual.heights[opID] = m
				}
			}
		}
		if !virtualActive {
			for i := range items {
				render(i)
			}
			return
		}
		var pinned []int
		if len(viewport.virtual.selectedOps) > 0 {
			for i, item := range items {
				if _, ok := viewport.virtual.selectedOps[item.block.request.OperationID]; ok {
					pinned = append(pinned, i)
				}
			}
		}
		// Stable boundaries keep Select All active across subsequent scrolling.
		style.gaps.spacer(c, "feed-start", 0, nil)
		agentRenderWindow(c, style.gaps, offsets, first, last, pinned, render, func(i, j int) string {
			return agentCardsText(items[i:j])
		})
		style.gaps.spacer(c, "feed-end", 0, nil)
	})
	if viewport.virtual != nil {
		viewport.virtual.lastRenderedCards = renderedCards
		viewport.virtual.lastRenderedLines = renderedLines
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

type agentTextLayout struct {
	width, advance, lineHeight float32
	font                       ui.Font
	scheme                     *termtheme.Scheme
	estimateOnly               bool
}

func (layout agentTextLayout) height(line vt.TextLine) float32 {
	if len(line) == 0 {
		return layout.lineHeight
	}
	// Short printable ASCII fits even at one em per glyph. For everything
	// else use the same word breaks, bold runs and fallback fonts as RichText.
	if len(line) == 1 && float32(len(line[0].Text))*layout.font.Size <= layout.width &&
		strings.IndexFunc(line[0].Text, func(r rune) bool { return r < ' ' || r > '~' }) < 0 {
		return layout.lineHeight
	}
	if layout.estimateOnly {
		var width float32
		for _, span := range line {
			for _, r := range span.Text {
				if r >= 0x1100 {
					width += layout.font.Size
				} else {
					width += layout.advance
				}
			}
		}
		return max(1, float32(math.Ceil(float64(width/layout.width)))) * layout.lineHeight
	}
	spans := vt.Spans(line, layout.scheme, vt.TextStyle{}, 0, 0)
	// FixedLineHeight is a minimum. Fallback fonts can be taller, even
	// within one wrapped paragraph, so count DIPs instead of rows.
	_, height := ui.ShapeRichText(spans, layout.font, layout.width).Size()
	return height
}

func estimateAgentCardHeight(t *theme.Theme, item agentCardItem, layout agentTextLayout, last bool) (height, outputOffset float32) {
	block := item.block
	requestText, inputLines := block.preparedInput()
	input := layout
	if block.request.Tool == "ssh_exec" {
		input.width = max(1, input.width-t.Space.SM-layout.advance)
	}
	var inputHeight float32
	for _, line := range inputLines {
		inputHeight += input.height(line)
	}
	inputHeader := t.Size.BadgeMedium
	if requestText != "" {
		inputHeader = t.Size.ControlXs
	}
	height = t.Size.ControlSm + t.Space.SM + t.Size.Hairline
	height += inputHeader + 3*t.Space.SM + inputHeight
	for _, res := range block.results {
		if res.detail != "" && res.exitCode == nil {
			height += t.Size.Hairline + t.Font.LineHeight.Body + 2*t.Space.SM
		}
	}
	totalLines := block.totalLineCount()
	if totalLines > 0 {
		outputHeader := t.Size.ControlXs
		if totalLines > agentCollapsedLimit {
			outputHeader = t.Size.ControlSm
		}
		outputOffset = height + t.Size.Hairline + outputHeader + 2*t.Space.SM
		height = outputOffset + t.Space.SM
		// Collapsed output can hide thousands of lines.
		count := func(start, end int) {
			for i := start; i < end; i++ {
				height += layout.height(block.lineAt(i, block.tailLines))
			}
		}
		switch {
		case totalLines <= agentCollapsedLimit:
			count(0, totalLines)
		case !block.expanded && item.running:
			count(totalLines-agentRunningPreview, totalLines)
			height += t.Size.ControlSm + 2*t.Space.XS
		case !block.expanded:
			count(0, agentCollapsedHead)
			count(totalLines-agentCollapsedTail, totalLines)
			height += t.Size.ControlSm + 4*t.Space.XS
		default:
			if layout.estimateOnly {
				count(0, totalLines)
			} else {
				height += block.ensureWrapPrefix(layout)
			}
			if totalLines > agentBottomCollapseThreshold {
				height += t.Size.ControlSm + t.Space.XS
			}
		}
	}
	if !last {
		height += t.Space.LG
	}
	return height + t.Size.Hairline, outputOffset
}

func (v *View) selectedAgentView(views []*agentView) (*agentView, bool) {
	if len(views) == 0 {
		v.state.selectedAgentID = ""
		return nil, false
	}
	if v.state.selectedAgentID == AllSessionsID && len(views) > 1 {
		return nil, true
	}
	if selected := v.agents[v.state.selectedAgentID]; selected != nil {
		return selected, false
	}
	selected := views[0]
	v.state.selectedAgentID = selected.id
	return selected, false
}

func (v *View) agentSessionsTab(c *ui.Context) {
	views := v.sortedAgentViews()
	if len(views) == 0 {
		uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-agent-sessions-empty").Grow(1).MinHeight(0).FillWidth().Center().Children(func() {
			uikit.EmptyState(c, uikit.EmptyProps{
				IconName: uikit.IconBot,
				Title:    locales.T("agentSessionsEmptyTitle"),
				Detail:   locales.T("agentSessionsEmptyDetail"),
			})
		})
		return
	}
	selected, allMode := v.selectedAgentView(views)
	if !c.WindowHidden() {
		if allMode {
			hadUnread := false
			for _, view := range views {
				if view.unread {
					hadUnread = true
					view.unread = false
				}
			}
			if hadUnread && v.deps.MCP != nil {
				v.deps.MCP.MarkAllRead()
			}
		} else if selected.unread {
			selected.unread = false
			if v.deps.MCP != nil {
				v.deps.MCP.MarkRead(selected.id)
			}
		}
	}
	ui.Row(c).Key("mcp-agent-sessions").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Gap(uikit.WorkspaceGap).Children(func() {
		v.agentSessionListCard(c, views, selected, allMode)
		uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("mcp-agent-session-detail").Grow(1).MinWidth(0).FillHeight().Children(func() {
			if allMode {
				v.agentAllSessionsPane(c, views)
			} else if selected != nil {
				v.agentSessionPane(c, selected)
			}
		})
	})
}

func (v *View) agentSessionListCard(c *ui.Context, views []*agentView, selected *agentView, allMode bool) {
	t := v.theme()
	listWidth := max(t.Size.Sider, t.Size.McpSessionListWidth)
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

	uikit.Card(c, v.cardProps(c, uikit.CardSidebar)).Key("mcp-agent-list-card").Width(listWidth).Shrink(0).FillHeight().Children(func() {
		ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.MD, t.Space.LG).
			AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
			uikit.Text(c, locales.T("trayAgentSessions"), uikit.TextProps{Style: uikit.TextHeadline}).Grow(1)
			uikit.Count(c, len(views), uikit.CountProps{})
		})

		listBox := ui.Box(c).Key("mcp-agent-list-body").Grow(1).MinHeight(0).FillWidth().Clip()
		listBox.Children(func() {
			viewport := ui.Scroll(c.Key("mcp-agent-list-scroll")).TrackScroll(&v.state.agentListScroll).Fill().MinHeight(0).
				Padding(0, t.Space.SM, t.Space.SM).Label(locales.T("agentSessionsListLabel"))
			viewport.Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					if len(views) > 1 {
						runningTotal := v.agentRunningCount()
						allRow, allText := uikit.ListRowWithText(c, uikit.ListRowProps{
							Key: AllSessionsID, Label: locales.T("agentSessionsAllActivity"),
							Selected: allMode, Focused: true, PaddingY: t.Space.SM,
						})
						allRow.AlignItems(ui.Center).Children(func() {
							tileBg := theme.WithAlpha(t.Color.Accent.Default, .12)
							if allMode {
								tileBg = t.Color.Surface.Card
							}
							uikit.IconTile(c, uikit.IconTileProps{Background: tileBg}, func() {
								uikit.Icon(c, uikit.IconActivity, uikit.IconProps{Tone: uikit.ToneAccent})
							})
							uikit.IconLabelColumn(c, uikit.SizeDefault).PassThrough().Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
									uikit.Text(c, locales.T("agentSessionsAllActivity"), uikit.TextProps{Style: uikit.TextBodyStrong}).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									if runningTotal > 0 {
										agentRowRunningIndicator(c, t, allMode, false)
									}
								})
								allText(c, locales.Named("agentSessionsSummary", "sessions", len(views), "ops", totalOps), uikit.TextProps{
									Style: uikit.TextCaption, Tone: uikit.ToneSecondary,
								}).SingleLine().Ellipsis("…").FontFeatures("tnum").PassThrough()
							})
						})
						if allRow.Clicked() {
							v.state.selectedAgentID = AllSessionsID
							for _, view := range views {
								view.unread = false
							}
							if v.deps.MCP != nil {
								v.deps.MCP.MarkAllRead()
							}
						}
					}
					groupHeader := func(title string, count int) {
						ui.Row(c).FillWidth().Padding(t.Space.MD, t.Space.SM, t.Space.XS).AlignItems(ui.Center).Children(func() {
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
							Selected: isSelected, Focused: true, PaddingY: t.Space.SM,
						})
						row.AlignItems(ui.Center).Children(func() {
							tileProps := uikit.IconTileProps{}
							iconTone := uikit.ToneNeutral
							if isRunning {
								tileProps.Background = theme.WithAlpha(t.Color.Accent.Default, .12)
								iconTone = uikit.ToneAccent
							}
							if isSelected {
								tileProps.Background = t.Color.Surface.Card
							}
							uikit.IconTile(c, tileProps, func() {
								uikit.Icon(c, agentSessionIcon(h.protocol), uikit.IconProps{Tone: iconTone})
							})
							uikit.IconLabelColumn(c, uikit.SizeDefault).PassThrough().Children(func() {
								ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
									uikit.Text(c, h.name, uikit.TextProps{Style: uikit.TextBodyStrong}).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									switch {
									case isRunning:
										agentRowRunningIndicator(c, t, isSelected, false)
									case view.unread:
										ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
											Background(uikit.Color(t.Color.Accent.Default)).Shrink(0).PassThrough()
									case !view.last.IsZero():
										rowText(c, view.last.Local().Format("15:04"), uikit.TextProps{
											Style: uikit.TextCaption, Tone: uikit.ToneTertiary,
										}).SingleLine().FontFeatures("tnum").Shrink(0).PassThrough()
									}
								})
								ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
									rowText(c, view.keyName, uikit.TextProps{
										Style: uikit.TextCaption, Tone: uikit.ToneSecondary,
									}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
									uikit.Count(c, len(view.blocks), uikit.CountProps{Style: uikit.CountQuiet})
								})
							})
						})
						if row.Clicked() {
							v.state.selectedAgentID = view.id
							view.unread = false
							if v.deps.MCP != nil {
								v.deps.MCP.MarkRead(view.id)
							}
						}
						menu := []uikit.MenuEntry{
							{
								ID: "audit", Label: locales.T("agentSessionsViewAudit"), Icon: uikit.IconDocument,
								OnChoose: func() { v.openAuditForAgent(view) },
							},
							{ID: "sep", Separator: true},
							{
								ID: "clear", Label: locales.T("agentSessionsClearRecord"), Icon: uikit.IconTrash,
								Danger: true, Disabled: isRunning,
								OnChoose: func() { v.clearAgentSession(view) },
							},
						}
						uikit.ContextMenuOn(c, row, menu, v.motion(c))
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
			uikit.Scrollbars(c, listBox, viewport, &v.state.agentListScroll, uikit.ScrollbarProps{
				Label: locales.T("agentSessionsScrollbar"), State: &v.state.agentListBar,
			})
		})
	})
}

func agentRowRunningIndicator(c *ui.Context, t *theme.Theme, selected, onPopup bool) {
	bg := t.Color.Surface.Card
	if onPopup {
		bg = t.Color.Surface.Raised
	} else if selected {
		bg = theme.Composite(t.Color.State.SelectedAccent, t.Color.Surface.Card)
	}
	ink := theme.EnsureContrast(t.Color.Accent.Default, bg, 4.5)
	ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).Shrink(0).Role(ui.RoleStatus).Label(locales.T("messageRunning")).PassThrough().Children(func() {
		ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
			Background(uikit.Color(t.Color.Accent.Default)).Shrink(0).PassThrough()
		ui.Text(c, locales.T("messageRunning")).FontSize(t.Font.Size.Caption).FontWeight(t.Font.Weight.Medium).
			TextColor(uikit.Color(ink)).SingleLine().PassThrough()
	})
}

func (v *View) agentSessionPane(c *ui.Context, view *agentView) {
	h := view.endpoint
	if v.agentRev == 0 || view.itemsRev != v.agentRev || len(view.cachedItems) != len(view.blocks) {
		items := make([]agentCardItem, 0, len(view.blocks))
		for _, block := range view.blocks {
			items = append(items, agentCardItem{
				block:   block,
				running: view.running[block.request.OperationID] == block && !block.queued,
			})
		}
		view.cachedItems = items
		view.itemsRev = v.agentRev
	}
	items := view.cachedItems
	protocol := strings.ToUpper(h.protocol)
	if protocol == "" {
		protocol = "SSH"
	}
	v.renderAgentDetail(c, agentDetailProps{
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

func (v *View) agentAllSessionsPane(c *ui.Context, views []*agentView) {
	if v.agentRev == 0 || v.agentCache.allItemsRev != v.agentRev || v.agentCache.allItemsViewCount != len(views) {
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
		v.agentCache.allItems = items
		v.agentCache.allRunning = runningAny
		v.agentCache.allItemsRev = v.agentRev
		v.agentCache.allItemsViewCount = len(views)
	}
	items := v.agentCache.allItems
	runningAny := v.agentCache.allRunning
	v.renderAgentDetail(c, agentDetailProps{
		key:      AllSessionsID,
		icon:     uikit.IconActivity,
		title:    locales.T("agentSessionsAllActivity"),
		endpoint: locales.Named("agentSessionsSummary", "sessions", len(views), "ops", len(items)),
		operator: locales.T("agentSessionReadOnly"),
		opCount:  len(items),
		running:  runningAny,
		scroll:   &v.state.agentAllScroll,
		virtual:  &v.state.agentAllVirtual,
		widthRef: &v.state.agentAllWidth,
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
	scroll      *vt.ScrollState
	virtual     *agentVirtualState
	widthRef    *float32
	items       []agentCardItem
	sessionView *agentView
}

func (v *View) renderAgentDetail(c *ui.Context, props agentDetailProps) {
	t := v.theme()
	prefs := v.termPrefs()
	scheme := v.feedScheme(t, props.sessionView)

	ui.Row(c).Key("agent-detail-header").FillWidth().Shrink(0).
		Padding(t.Space.MD, t.Space.XL).Gap(t.Space.MD).AlignItems(ui.Center).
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
		uikit.IconLabelColumn(c, uikit.SizeLg).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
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
						Motion: v.motion(c),
					})
					uikit.Badge(c, locales.T("messageRunning"), uikit.BadgeProps{Tone: uikit.ToneAccent, Dot: true})
				} else {
					uikit.Badge(c, locales.T("agentSessionsReadOnlyBadge"), uikit.BadgeProps{Tone: uikit.ToneMuted})
				}
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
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
					ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).Role(ui.RoleStatus).Label(statusLabel).Children(func() {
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
			ui.Row(c).Gap(t.Space.SM).Shrink(0).AlignItems(ui.Center).Children(func() {
				if uikit.Button(c, locales.T("agentSessionsViewAudit"), uikit.ButtonProps{Size: uikit.SizeSm, Icon: uikit.IconDocument}).Clicked() {
					v.openAuditForAgent(props.sessionView)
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
					v.clearAgentSession(props.sessionView)
				}
			})
		}
	})

	feedFrame := ui.Box(c).Key(props.key).Grow(1).MinHeight(0).FillWidth().Clip()
	feedBounds := feedFrame.Bounds()
	if width := feedBounds.W; width > 0 && *props.widthRef != width {
		props.scroll.FollowEnd()
		*props.widthRef = width
	}
	viewportH := feedBounds.H
	if viewportH <= 0 {
		_, viewportH = c.Size()
	}
	feedFrame.Children(func() {
		output := ui.Scroll(c.Key("output")).Fill().MinWidth(0).MinHeight(0).
			Focusable().FocusRing(false).
			TrackScroll(&props.scroll.Offset).
			Padding(t.Space.XL).
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
			TextColor(uikit.Color(t.Color.Text.Primary)).SelectionColor(uikit.Color(scheme.SelectionBg))
		output.Children(func() {
			v.agentCardListVirtual(c, props.items, *props.widthRef, scheme, agentViewportWindow{
				scroll:         props.scroll,
				virtual:        props.virtual,
				viewportHeight: viewportH,
			})
		})
		uikit.Scrollbars(c, feedFrame, output, &props.scroll.Offset, uikit.ScrollbarProps{
			Label: locales.T("agentSessionsScrollbar"), State: &props.scroll.Scrollbar,
		})
	})
}

// RenderAgentPopover renders a compact AI activity indicator button and live
// session popover for the SSH/Files titlebar whenever AI sessions exist.
func (v *View) RenderAgentPopover(c *ui.Context) {
	sessions, running, unread := v.ActiveAgentCounts()
	if sessions == 0 {
		v.agentPopoverOpen = false
		return
	}
	t := v.theme()
	label := locales.Named("agentSessionsTotalCount", "count", sessions)
	if running > 0 {
		label = locales.Named("agentSessionsRunningCount", "count", running)
	}
	button := uikit.IconButton(c, botIcon, uikit.IconButtonProps{
		Key: "agent-activity-toggle", Label: label, Variant: uikit.IconOnWindow,
		On: &v.agentPopoverOpen, Disabled: v.inSettingsSection(),
	}).Expanded(v.agentPopoverOpen)

	dotTarget := float32(0)
	if (running > 0 || unread > 0) && !v.agentPopoverOpen {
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
	panel := uikit.Popover(c, button, &v.agentPopoverOpen, uikit.PopoverProps{
		Width:     t.Size.TrayPanel,
		Placement: uikit.PlacementBottomEnd,
		Label:     locales.T("trayAgentSessions"),
		Motion:    v.motion(c),
	}, func() {
		views := v.sortedAgentViews()
		ui.Row(c).FillWidth().Padding(t.Space.XS).AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
			uikit.Text(c, locales.T("trayAgentSessions"), uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Count(c, len(views), uikit.CountProps{})
			ui.Spacer(c)
			if uikit.Button(c, locales.T("agentSessionsOpenInMcp"), uikit.ButtonProps{
				Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
			}).Clicked() {
				v.RevealSession("")
			}
		})
		uikit.PopupDivider(c)
		listViewport = ui.Scroll(c.Key("agent-popover-scroll")).FillWidth().MinHeight(0).
			MaxHeight(t.Size.TraySessionListMaxHeight).PaddingTop(t.Space.XS)
		listScroll = ui.Local(listViewport, "agent-popover-scroll-state", func() ui.ScrollState { return ui.ScrollState{} })
		listViewport.TrackScroll(listScroll).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for _, view := range views {
					h := view.endpoint
					isRunning := len(view.running) > 0
					row, rowText := uikit.ListRowWithText(c, uikit.ListRowProps{
						Key: view.id, Label: h.name, OnPopup: true, PaddingY: t.Space.XS,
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
						uikit.IconLabelColumn(c, uikit.SizeDefault).PassThrough().Children(func() {
							uikit.Text(c, h.name, uikit.TextProps{Style: uikit.TextBodyStrong}).
								SingleLine().Ellipsis("…").PassThrough()
							rowText(c, view.keyName, uikit.TextProps{
								Style: uikit.TextCaption, Tone: uikit.ToneSecondary,
							}).SingleLine().Ellipsis("…").PassThrough()
						})
						switch {
						case isRunning:
							agentRowRunningIndicator(c, t, false, true)
						case view.unread:
							ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
								Background(uikit.Color(t.Color.Accent.Default)).Shrink(0)
						}
					})
					if row.Clicked() {
						v.RevealSession(view.id)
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

func agentEndpointHost(h agentEndpointInfo) string {
	if h.user != "" {
		return h.user + "@" + h.address
	}
	return h.address
}

func agentEndpointLabel(h agentEndpointInfo) string {
	if h.port > 0 {
		if h.user != "" {
			return fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port)
		}
		return fmt.Sprintf("%s:%d", h.address, h.port)
	}
	return agentEndpointHost(h)
}

func agentBlockPlainText(lines, tail []vt.TextLine) string {
	return vt.PlainText(lines, tail)
}

// Match the selectable labels and output of cards skipped by a large scroll.
func agentCardsText(items []agentCardItem) string {
	var parts []string
	for _, item := range items {
		b := item.block
		parts = append(parts, mcpActionName(b.request.Tool))
		if item.source != "" {
			parts = append(parts, item.source)
		}
		parts = append(parts, b.request.At.Local().Format(time.TimeOnly))
		if item.running {
			parts = append(parts, locales.T("messageRunning"))
		}
		for _, result := range b.results {
			parts = append(parts, result.elapsed.Round(10*time.Millisecond).String(), agentResultLabel(result))
		}
		parts = append(parts, locales.T("agentSessionInput"))
		if b.request.Tool == "ssh_exec" {
			parts = append(parts, "$")
		}
		request, _ := b.preparedInput()
		parts = append(parts, request)
		for i := range b.results {
			if res := &b.results[i]; res.detail != "" && res.exitCode == nil {
				parts = append(parts, res.cleanedDetail())
			}
		}
		n := b.totalLineCount()
		if n == 0 {
			continue
		}
		parts = append(parts, locales.T("agentSessionOutput"))
		if b.dropped > 0 {
			parts = append(parts, fmt.Sprintf(locales.T("agentSessionDropped"), b.dropped))
		}
		switch {
		case b.expanded || n <= agentCollapsedLimit:
			parts = append(parts, b.outputText(0, n))
		case item.running:
			start := n - agentRunningPreview
			parts = append(parts, locales.Named("agentSessionCollapsedLines", "count", start), b.outputText(start, n))
		default:
			start := n - agentCollapsedTail
			parts = append(parts, b.outputText(0, agentCollapsedHead), locales.Named("agentSessionCollapsedLines", "count", start-agentCollapsedHead), b.outputText(start, n))
		}
	}
	return strings.Join(parts, "\n")
}

type agentStatusColors struct {
	bg, ink, detail, dot, border color.NRGBA
}

type agentRecordPaletteKey struct {
	theme, surface *theme.Theme
	scheme         termtheme.PaletteKey
	background     color.NRGBA
	monoFamily     string
	monoSize       float32
}

type agentRecordPaletteCache struct {
	key     agentRecordPaletteKey
	palette agentRecordPalette
}

type agentRecordPalette struct {
	scheme                              termtheme.Scheme
	title, caption, panelCaption, tagBg color.NRGBA
	divider, railColor                  color.NRGBA
	sourceBg, promptInk                 color.NRGBA
	monoAdvance                         float32
	badges                              [uikit.ToneMuted + 1]agentStatusColors
}

type agentRecordStyle struct {
	*agentRecordPalette
	paletteKey         agentRecordPaletteKey
	selected           map[uint64]ui.SelectedText
	virtual            *agentVirtualState
	opID               string
	gaps               agentTextGaps
	selectedParagraphs []func()
	keyboardFocused    bool
}

// Empty selectable paragraphs stand in for virtual spacers. Only a copy
// spanning that spacer reads the underlying lines, without mounting them.
type agentTextGaps map[uint64]func() string

func (g agentTextGaps) spacer(c *ui.Context, key any, height float32, text func() string) {
	if g == nil {
		if height > 0 {
			ui.Box(c).Key(key).Height(height).Shrink(0).PassThrough()
		}
		return
	}
	gap := ui.Text(c, "").Key(key).Height(height).Shrink(0).PassThrough()
	g[gap.ID()] = text
}

func (g agentTextGaps) copyText(parts []ui.SelectedText) string {
	var out strings.Builder
	wrote := false
	for _, part := range parts {
		text, gap := g[part.ID]
		if gap && text == nil {
			continue
		}
		if wrote {
			out.WriteByte('\n')
		}
		wrote = true
		if gap {
			out.WriteString(text())
		} else {
			out.WriteString(string([]rune(part.Text)[part.Start:part.End]))
		}
	}
	return out.String()
}

func measureMonoAdvance(family string, size float32) float32 {
	if size <= 0 {
		size = termtheme.DefaultPrefs().FontSize
	}
	if family != "" {
		w, _ := ui.ShapeText("MMMMMMMMMM", ui.Font{Family: family, Size: size}, 0).Size()
		if w > 0 {
			return w / 10
		}
	}
	return size * 0.62
}

func newAgentRecordPalette(t, surface *theme.Theme, scheme *termtheme.Scheme, colors uikit.TerminalColors) agentRecordPalette {
	cardBg := t.Color.Surface.Card
	boxBg := colors.Background
	tagBg := theme.Composite(theme.WithAlpha(surface.Color.Text.Primary, .06), boxBg)
	palette := agentRecordPalette{
		scheme:       *scheme,
		tagBg:        tagBg,
		divider:      surface.Color.Border.Control,
		sourceBg:     t.Color.Surface.Control,
		promptInk:    theme.EnsureContrast(surface.Color.Accent.Default, boxBg, 4.5),
		railColor:    t.Color.Border.Control,
		title:        t.Color.Text.Primary,
		caption:      theme.EnsureContrast(t.Color.Text.Secondary, cardBg, 4.5),
		panelCaption: theme.EnsureContrast(surface.Color.Text.Secondary, tagBg, 4.5),
	}
	palette.scheme.Background = boxBg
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

func (style *agentRecordStyle) track(paragraph ui.Element, line int) ui.Element {
	if vs := style.virtual; vs != nil {
		pos := agentOutputPosition{style.opID, line}
		vs.positions[paragraph.ID()] = pos
		if paragraph.Focused() {
			vs.focused = pos
		}
	}
	return paragraph
}

func (style *agentRecordStyle) label(c *ui.Context, label string) ui.Element {
	if len(style.selected) == 0 {
		return style.track(ui.Text(c, label), -1)
	}
	paragraph := style.track(ui.RichText(c).SelectionColor(ui.Transparent), -1)
	style.buildParagraph(paragraph, func(selection ui.SelectedText) {
		from := max(0, selection.Start)
		to := min(utf8.RuneCountInString(label), selection.End)
		if from < to {
			spans := vt.AppendSelection(nil, ui.Span{Text: label}, from, to, &style.scheme)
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
// aligned with the node, and an execution card underneath.
func (v *View) agentTimelineStep(c *ui.Context, block *agentBlock, running bool, source string, last bool, style *agentRecordStyle, lineVP agentLineViewport) (ui.Element, float32, int) {
	t := style.paletteKey.theme
	surface := style.paletteKey.surface
	prefs := v.termPrefs()
	request := block.request
	family := t.Font.Family.Ui
	cardTone := agentCardTone(block, running)
	accent := style.badges[cardTone]
	lineStyle := vt.TextStyle{Background: uikit.Color(style.scheme.Background), BoldIsBright: prefs.BoldIsBright}
	linesDrawn := 0

	caption := func(text string, ink color.NRGBA) ui.Element {
		return style.label(c, text).Font(family).FontSize(t.Font.Size.Caption).TextColor(uikit.Color(ink)).SingleLine().Shrink(0)
	}
	renderParagraphLine := func(key any, line vt.TextLine, cachedSpans []ui.Span) ui.Element {
		linesDrawn++
		if len(style.selected) == 0 {
			if cachedSpans == nil {
				cachedSpans = vt.Spans(line, &style.scheme, lineStyle, 0, 0)
			}
			return vt.RichText(c, cachedSpans...).Key(key).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
		}
		paragraph := vt.RichText(c).Key(key).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
		style.buildParagraph(paragraph, func(selection ui.SelectedText) {
			if selection.Start >= selection.End && cachedSpans != nil {
				ui.RichText(c, cachedSpans...)
				return
			}
			ui.RichText(c, vt.Spans(line, &style.scheme, lineStyle, selection.Start, selection.End)...)
		})
		return paragraph
	}
	renderInputLines := func(lines []vt.TextLine, prefix string) {
		ui.Row(c).Key("input").FillWidth().MinWidth(0).Gap(t.Space.SM).AlignItems(ui.Start).Children(func() {
			if prefix != "" {
				style.track(ui.Text(c, prefix), -1).Width(style.monoAdvance).Font(style.paletteKey.monoFamily).FontSize(prefs.FontSize).
					FixedLineHeight(prefs.LineHeight).TextColor(uikit.Color(style.promptInk)).Shrink(0).PassThrough()
			}
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				for idx, line := range lines {
					style.track(renderParagraphLine(idx, line, nil), -1)
				}
			})
		})
	}

	var outputBodyCol ui.Element
	row := ui.Row(c).Key(request.OperationID).FillWidth().MinWidth(0).Gap(t.Space.MD).AlignItems(ui.Stretch)
	row.Children(func() {
		ui.Column(c).Width(t.Size.ControlSm).Shrink(0).AlignItems(ui.Center).Children(func() {
			node := ui.Box(c).Size(t.Size.ControlSm, t.Size.ControlSm).Radius(t.Size.ControlSm/2).Background(uikit.Color(accent.bg)).
				Border(t.Size.Hairline, uikit.Color(accent.border)).Center().Shrink(0)
			node.Children(func() {
				if running {
					uikit.Spinner(c, uikit.SpinnerProps{
						Size:   uikit.SizeXs,
						Tone:   uikit.ToneAccent,
						Label:  locales.T("messageRunning"),
						Motion: v.motion(c),
					})
				} else {
					ui.Icon(c, uikit.IconSVG(agentStepIcon(block, false))).
						Size(t.Size.IconXs, t.Size.IconXs).
						TextColor(uikit.Color(accent.ink)).PassThrough()
				}
			})
			if !last {
				ui.Box(c).Width(t.Size.SparklineStroke).Grow(1).MinHeight(t.Space.MD).Margin(t.Space.XS, 0).
					Background(uikit.Color(style.railColor))
			}
		})

		bottomPad := t.Space.LG
		if last {
			bottomPad = 0
		}
		ui.Column(c).Grow(1).MinWidth(0).PaddingBottom(bottomPad).Gap(t.Space.SM).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).MinHeight(t.Size.ControlSm).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
				style.label(c, mcpActionName(request.Tool)).Font(family).FontSize(t.Font.Size.Body).
					FontWeight(t.Font.Weight.Semibold).TextColor(uikit.Color(style.title)).SingleLine().Shrink(0)
				if source != "" {
					tag := ui.Row(c).MinWidth(0).Height(t.Size.BadgeSmall).PaddingX(t.Space.XS).Radius(t.Radius.ControlSm).AlignItems(ui.Center)
					uikit.Tip(c, tag, source)
					uikit.SurfaceFill(tag, uikit.Color(style.sourceBg)).Children(func() {
						caption(source, style.caption).Shrink(1).MinWidth(0).Ellipsis("…")
					})
				}
				caption(request.At.Local().Format(time.TimeOnly), style.caption).FontFeatures("tnum")
				ui.Spacer(c)
				if running {
					style.pill(c, locales.T("messageRunning"), uikit.ToneAccent, true)
				}
				for index, result := range block.results {
					caption(result.elapsed.Round(10*time.Millisecond).String(), style.caption).FontFeatures("tnum")
					style.pill(c.Key(index), agentResultLabel(result), agentResultTone(result), false)
				}
			})

			borderColor := t.Color.Border.Outline
			if running {
				borderColor = accent.border
			}
			box := ui.Column(c).FillWidth().MinWidth(0).Radius(surface.Radius.Pane).Clip()
			uikit.SurfaceBorder(box, uikit.Color(style.scheme.Background), t.Size.Hairline, uikit.Color(borderColor)).Children(func() {
				sectionTag := func(label string) {
					tag := ui.Row(c).Height(t.Size.BadgeMedium).PaddingX(t.Space.XS).Radius(t.Radius.ControlSm).AlignItems(ui.Center).Shrink(0)
					uikit.SurfaceFill(tag, uikit.Color(style.tagBg)).Children(func() {
						caption(label, style.panelCaption)
					})
				}

				requestText, inputLines := block.preparedInput()
				ui.Column(c).FillWidth().MinWidth(0).Padding(t.Space.SM, t.Space.MD).Gap(t.Space.SM).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
						sectionTag(locales.T("agentSessionInput"))
						ui.Spacer(c)
						if requestText != "" {
							if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{
								Key: "copy-input", Label: locales.T("commonCopy") + locales.T("agentSessionInput"), Size: uikit.SizeXs,
								Surface: surface,
							}).Clicked() {
								v.copyText(requestText)
							}
						}
					})
					prefix := ""
					if request.Tool == "ssh_exec" {
						prefix = "$"
					}
					renderInputLines(inputLines, prefix)
				})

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
						Padding(t.Space.SM, t.Space.MD).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSVG(calloutIcon)).Size(t.Size.IconSm, t.Size.IconSm).
							TextColor(uikit.Color(colors.ink)).Shrink(0).PassThrough()
						style.label(c, text).Font(family).FontSize(t.Font.Size.Footnote).
							TextColor(uikit.Color(colors.detail)).Grow(1).MinWidth(0)
					})
				}

				tail := block.tailLines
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
					abs := block.dropped + idx
					style.track(renderParagraphLine(abs, line, spans), abs)
				}
				ui.Column(c).FillWidth().MinWidth(0).
					BorderWidth(t.Size.Hairline, 0, 0, 0).BorderColor(uikit.Color(style.divider)).
					Padding(t.Space.SM, t.Space.MD).Gap(t.Space.SM).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
						sectionTag(locales.T("agentSessionOutput"))
						if block.dropped > 0 {
							caption(fmt.Sprintf(locales.T("agentSessionDropped"), block.dropped), style.panelCaption)
						}
						ui.Spacer(c)
						if collapsible {
							if block.expanded {
								if uikit.Button(c.Key("collapse-output"), locales.T("agentSessionCollapse"), uikit.ButtonProps{
									Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Surface: surface,
								}).Clicked() {
									block.expanded = false
								}
							} else {
								if uikit.Button(c.Key("expand-output"), locales.Named("agentSessionExpandAll", "count", totalLines), uikit.ButtonProps{
									Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Surface: surface,
								}).Clicked() {
									block.expanded = true
								}
							}
						}
						if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{
							Key: "copy-output", Label: locales.T("commonCopy") + locales.T("agentSessionOutput"), Size: uikit.SizeXs,
							Surface: surface,
						}).Clicked() {
							v.copyText(agentBlockPlainText(block.lines, tail))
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
									ui.Row(c).Key("collapsed-running-banner").FillWidth().Padding(t.Space.XS, 0).AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
										caption(locales.Named("agentSessionCollapsedLines", "count", start), style.panelCaption)
										if uikit.Button(c.Key("expand-inline"), locales.Named("agentSessionExpandAll", "count", totalLines), uikit.ButtonProps{
											Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Surface: surface,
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
									divider := ui.Row(c).Key("collapsed-divider").FillWidth().Margin(t.Space.XS, 0).Padding(t.Space.XS, t.Space.SM).
										Radius(t.Radius.ControlSm).AlignItems(ui.Center).Gap(t.Space.SM)
									uikit.SurfaceFill(divider, uikit.Color(style.tagBg)).Children(func() {
										caption(locales.Named("agentSessionCollapsedLines", "count", hidden), style.panelCaption)
										ui.Spacer(c)
										if uikit.Button(c.Key("expand-middle"), locales.Named("agentSessionExpandAll", "count", totalLines), uikit.ButtonProps{
											Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Surface: surface,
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
							if totalLines > agentLineVirtualThreshold && lineVP.active {
								block.ensureWrapPrefix(lineVP.layout)
								relTop := lineVP.visTop - (lineVP.cardTop + lineVP.outputOffset)
								relBot := lineVP.visBot - (lineVP.cardTop + lineVP.outputOffset)
								lineFirst, lineLast := agentFindLineRange(block.wrapPrefix, relTop, relBot)
								for i := range lineVP.selected {
									lineVP.selected[i] -= block.dropped
								}
								agentRenderWindow(c, style.gaps, block.wrapPrefix, lineFirst, lineLast, lineVP.selected, renderOutputIndex, block.outputText)
							} else {
								for idx := 0; idx < totalLines; idx++ {
									renderOutputIndex(idx)
								}
							}
							if totalLines > agentBottomCollapseThreshold {
								ui.Row(c).Key("collapse-bottom-row").FillWidth().PaddingTop(t.Space.XS).Justify(ui.End).Children(func() {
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

func (b *agentBlock) outputText(start, end int) string {
	final := len(b.lines)
	return vt.PlainText(b.lines[min(start, final):min(end, final)], b.tailLines[max(0, start-final):max(0, end-final)])
}

// A virtual window can also contain up to three disjoint positions for
// keyboard focus and the selection endpoints. Only gaps take a spacer.
func agentRenderWindow[T float32 | float64](c *ui.Context, gaps agentTextGaps, offsets []T, first, last int, pinned []int, render func(int), text func(int, int) string) {
	cursor := 0
	gapTo := func(end int) {
		start := cursor
		if start < end {
			gaps.spacer(c, fmt.Sprintf("skip-%d", start), float32(offsets[end]-offsets[start]), func() string { return text(start, end) })
			cursor = end
		}
	}
	show := func(i int) {
		if i >= cursor && i < len(offsets)-1 {
			gapTo(i)
			render(i)
			cursor++
		}
	}
	slices.Sort(pinned)
	for _, i := range pinned {
		if i < first {
			show(i)
		}
	}
	gapTo(first)
	for i := first; i <= last; i++ {
		render(i)
	}
	cursor = last + 1
	for _, i := range pinned {
		show(i)
	}
	gapTo(len(offsets) - 1)
}

func agentFindLineRange(prefix []float64, relTop, relBot float32) (int, int) {
	totalLines := len(prefix) - 1
	if totalLines <= 0 {
		return 0, -1
	}
	first := 0
	if relTop > 0 {
		lo, hi := 0, totalLines-1
		for lo < hi {
			mid := lo + (hi-lo)/2
			if prefix[mid+1] <= float64(relTop) {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		first = max(0, lo-agentLineOverscan)
	}
	last := totalLines - 1
	if relBot >= 0 {
		lo, hi := first, totalLines-1
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			if prefix[mid] <= float64(relBot) {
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
	t := style.paletteKey.theme

	colors := style.badges[tone]
	ui.Row(c).Height(t.Size.BadgeSmall).Shrink(0).PaddingX(t.Space.SM).Gap(t.Space.XS).AlignItems(ui.Center).Radius(t.Radius.Pill).
		Background(uikit.Color(colors.bg)).Role(ui.RoleStatus).Label(label).Children(func() {
		if dot {
			ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Size.DotSm / 2).
				Background(uikit.Color(colors.dot)).Shrink(0).PassThrough()
		}
		style.label(c, label).Font(t.Font.Family.Ui).FontSize(t.Font.Size.Caption).
			TextColor(uikit.Color(colors.ink)).SingleLine().PassThrough()
	})
}

// The combined feed renders the most recent operations across all sessions.
const agentBlockLimit = 200

// agentView is the read-only record of what one access key does on one
// connection through MCP: one block for each operation.
type agentView struct {
	id           string
	seq          int
	keyID        string
	keyName      string
	connectionID string
	endpoint     agentEndpointInfo
	blocks       []*agentBlock
	running      map[string]*agentBlock // by operation ID
	last         time.Time
	scroll       vt.ScrollState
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
	request mcpadmin.Activity
	// lines are the finished output lines of both streams, as they arrived.
	lines   []vt.TextLine
	streams [2]vt.TextState
	dropped int
	// results has one entry, or for an accepted transfer its queueing and
	// latest task state, replaced when the task is resumed or changes state.
	results  []agentResult
	queued   bool
	expanded bool

	// Render-side caches populated lazily and invalidated only on mutation.

	layoutRevision      uint64
	syncedPendingStdout string
	syncedPendingStderr string
	syncedRunning       bool
	inputPrepared       bool
	inputText           string
	inputLines          []vt.TextLine
	tailLines           []vt.TextLine

	spanKey    agentSpanCacheKey
	lineSpans  map[int][]ui.Span
	wrapWidth  float32
	wrapFont   ui.Font
	wrapPrefix []float64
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

func (b *agentBlock) preparedInput() (string, []vt.TextLine) {
	if !b.inputPrepared {
		b.inputText = agentRequestText(b.request)
		for line := range strings.SplitSeq(b.inputText, "\n") {
			b.inputLines = append(b.inputLines, vt.TextLine{{Text: line, Bold: true}})
		}
		b.inputPrepared = true
	}
	return b.inputText, b.inputLines
}

func (b *agentBlock) totalLineCount() int {
	return len(b.lines) + len(b.tailLines)
}

func (b *agentBlock) lineAt(idx int, tail []vt.TextLine) vt.TextLine {
	if idx < len(b.lines) {
		return b.lines[idx]
	}
	return tail[idx-len(b.lines)]
}

func (b *agentBlock) cachedOutputSpans(absIdx int, line vt.TextLine, scheme *termtheme.Scheme, style vt.TextStyle, key agentSpanCacheKey) []ui.Span {
	if b.spanKey != key || b.lineSpans == nil || len(b.lineSpans) > agentSpanCacheLimit {
		b.spanKey = key
		b.lineSpans = make(map[int][]ui.Span, 64)
	}
	if spans, ok := b.lineSpans[absIdx]; ok {
		return spans
	}
	spans := vt.Spans(line, scheme, style, 0, 0)
	b.lineSpans[absIdx] = spans
	return spans
}

func (b *agentBlock) ensureWrapPrefix(layout agentTextLayout) float32 {
	if b.wrapWidth != layout.width || b.wrapFont != layout.font || len(b.wrapPrefix) == 0 {
		b.wrapWidth, b.wrapFont = layout.width, layout.font
		b.wrapPrefix = append(b.wrapPrefix[:0], 0)
	}
	total := b.totalLineCount()
	for i := len(b.wrapPrefix) - 1; i < total; i++ {
		h := layout.height(b.lineAt(i, b.tailLines))
		b.wrapPrefix = append(b.wrapPrefix, b.wrapPrefix[i]+float64(h))
	}
	return float32(b.wrapPrefix[total])
}

// The store evicts a prefix of complete lines. Retain the parsed text, ANSI
// state and measured heights of the overlap when the output window advances.
func (b *agentBlock) advanceOutput(dropped, count int) {
	delta := dropped - b.dropped
	kept := len(b.lines) - delta
	switch {
	case delta < 0 || kept <= 0 || kept > count:
		b.streams = [2]vt.TextState{}
		b.lines = nil
		b.lineSpans = nil
		b.wrapPrefix = nil
	case delta > 0:
		b.lines = slices.Delete(b.lines, 0, delta)
		for idx := b.dropped; idx < dropped; idx++ {
			delete(b.lineSpans, idx)
		}
		if delta >= len(b.wrapPrefix) {
			b.wrapPrefix = nil
		} else {
			base := b.wrapPrefix[delta]
			b.wrapPrefix = slices.Delete(b.wrapPrefix, 0, delta)
			for i := range b.wrapPrefix {
				b.wrapPrefix[i] -= base
			}
		}
	}
	b.dropped = dropped
	// Pending stdout/stderr can change or become complete without any
	// change in total line count. Only finished lines are reusable.
	b.wrapPrefix = b.wrapPrefix[:min(len(b.wrapPrefix), len(b.lines)+1)]
}

func (v *View) bumpAgentRev() {
	v.agentRev++
}

// syncActivity incrementally reconciles desktop's virtualized agent views with
// the app activity snapshot, parsing only newly appended output lines
// while preserving per-session scroll, virtual height, span, and wrap caches.
func (v *View) syncActivity() {
	if v.deps.MCP == nil {
		return
	}
	rev := v.deps.MCP.ActivityRevision()
	if rev == v.activityRev {
		return
	}
	snap := v.deps.MCP.ActivitySnapshot()
	v.syncActivitySnapshot(snap)
}

func (v *View) syncActivitySnapshot(snap mcpadmin.ActivitySnapshot) {
	if v.agents == nil {
		v.agents = map[string]*agentView{}
	}
	seenSessions := make(map[string]struct{}, len(snap.Sessions))
	for _, s := range snap.Sessions {
		seenSessions[s.ID] = struct{}{}
		view := v.agents[s.ID]
		if view == nil {
			view = &agentView{
				id:           s.ID,
				seq:          int(s.Seq),
				keyID:        s.KeyID,
				connectionID: s.ConnectionID,
				running:      map[string]*agentBlock{},
				scroll:       vt.NewBottomScrollState(),
			}
			v.agents[s.ID] = view
		}
		view.seq = int(s.Seq)
		view.last = s.LastAt
		view.keyID = s.KeyID
		view.keyName = s.KeyName
		view.connectionID = s.ConnectionID
		view.endpoint = agentEndpoint(s.Connection)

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
					request: mcpadmin.Activity{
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

		view.unread = s.Unread
		if viewMutated {
			view.scroll.FollowEnd()
			v.state.agentAllScroll.FollowEnd()
		}
	}

	for id := range v.agents {
		if _, ok := seenSessions[id]; !ok {
			delete(v.agents, id)
			if v.state.selectedAgentID == id {
				v.state.selectedAgentID = ""
			}
		}
	}
	if len(v.agents) <= 1 && v.state.selectedAgentID == AllSessionsID {
		v.state.selectedAgentID = ""
	}
	v.activityRev = snap.Rev
	v.bumpAgentRev()
}

func syncAgentBlockFromSnapshot(b *agentBlock, op mcpadmin.ActivityOperationSnapshot) bool {
	changedResults := resultsDiffer(b.results, op.Results)
	outputChanged := b.dropped != op.DroppedLines ||
		len(b.lines) != len(op.Lines) ||
		b.syncedPendingStdout != op.PendingStdout ||
		b.syncedPendingStderr != op.PendingStderr
	if !outputChanged &&
		b.queued == op.Queued && !changedResults &&
		b.syncedRunning == op.Running {
		return false
	}

	// A streaming line can gain wrapped rows without changing the line count.
	b.layoutRevision++
	b.queued = op.Queued

	if outputChanged {
		b.advanceOutput(op.DroppedLines, len(op.Lines))
		for _, line := range op.Lines[len(b.lines):] {
			streamIdx := 0
			if line.Stderr {
				streamIdx = 1
			}
			parsed, _ := b.streams[streamIdx].Parse(line.Text + "\n")
			if len(parsed) == 0 {
				b.lines = append(b.lines, vt.TextLine{})
			} else {
				b.lines = append(b.lines, parsed...)
			}
		}
		var tail []vt.TextLine
		for streamIdx, raw := range [2]string{op.PendingStdout, op.PendingStderr} {
			if raw == "" {
				continue
			}
			copyState := b.streams[streamIdx]
			parsed, _ := copyState.Parse(raw)
			tail = append(tail, parsed...)
		}
		b.tailLines = tail

		b.syncedPendingStdout = op.PendingStdout
		b.syncedPendingStderr = op.PendingStderr
	}

	if changedResults {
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
	}
	b.syncedRunning = op.Running
	return true
}

func resultsDiffer(local []agentResult, remote []mcpadmin.ActivityResult) bool {
	if len(local) != len(remote) {
		return true
	}
	for i := range local {
		if local[i].status != remote[i].Status || local[i].detail != remote[i].Detail || local[i].elapsed != remote[i].Elapsed {
			return true
		}
		a, b := local[i].exitCode, remote[i].ExitCode
		if (a == nil) != (b == nil) || (a != nil && *a != *b) {
			return true
		}
	}
	return false
}

func agentEndpoint(connection mcpadmin.Connection) agentEndpointInfo {
	return agentEndpointInfo{
		protocol: connection.Protocol,
		name:     connection.Name,
		user:     connection.User,
		address:  connection.Host,
		port:     connection.Port,
	}
}

func (v *View) sortedAgentViews() []*agentView {
	v.syncActivity()
	if len(v.agents) == 0 {
		return nil
	}
	if v.agentRev != 0 && v.agentCache.sortedViewsRev == v.agentRev && v.agentCache.sortedViewsCount == len(v.agents) {
		return v.agentCache.sortedViews
	}
	views := make([]*agentView, 0, len(v.agents))
	for _, view := range v.agents {
		views = append(views, view)
	}
	slices.SortFunc(views, func(left, right *agentView) int {
		if order := right.last.Compare(left.last); order != 0 {
			return order
		}
		return left.seq - right.seq
	})
	if v.agentRev != 0 {
		v.agentCache.sortedViews = views
		v.agentCache.sortedViewsRev = v.agentRev
		v.agentCache.sortedViewsCount = len(v.agents)
	}
	return views
}

func (v *View) agentRunningCount() int {
	if v.deps.MCP != nil {
		return v.deps.MCP.ActivityCounts().Running
	}
	total := 0
	for _, view := range v.agents {
		total += len(view.running)
	}
	return total
}

func (v *View) agentUnreadCount() int {
	if v.deps.MCP != nil {
		return v.deps.MCP.ActivityCounts().Unread
	}
	total := 0
	for _, view := range v.agents {
		if view.unread {
			total++
		}
	}
	return total
}

func (v *View) agentIdleCount() int {
	if v.deps.MCP != nil {
		return v.deps.MCP.ActivityCounts().Idle
	}
	total := 0
	for _, view := range v.agents {
		if len(view.running) == 0 {
			total++
		}
	}
	return total
}

// agentViewFor finds the record of an audited operation's key and connection,
// if this run has one.
func (v *View) agentViewFor(keyID, connectionID string) *agentView {
	v.syncActivity()
	display := connectionID
	for _, connection := range v.connections() {
		if connection.ID == connectionID {
			display = connection.DisplayID()
			break
		}
	}
	return v.agents[keyID+"\x00"+display]
}

func (v *View) clearAgentSession(view *agentView) bool {
	if view == nil || v.deps.MCP == nil {
		return false
	}
	removed := v.deps.MCP.ClearSession(view.id)
	v.syncActivity()
	return removed
}

func (v *View) clearIdleAgentSessions() int {
	if v.deps.MCP == nil {
		return 0
	}
	removed := v.deps.MCP.PruneIdleSessions()
	v.syncActivity()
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
func agentRequestText(event mcpadmin.Activity) string {
	if event.Tool == "ssh_exec" {
		return agentText(event.Command)
	}
	target := agentText(event.Path)
	if event.LocalPath != "" {
		target += "  ⇄  " + agentText(event.LocalPath)
	}
	return target
}
