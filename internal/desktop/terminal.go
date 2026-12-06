package desktop

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/terminalpane"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"

	"github.com/egoist/mygo/ui"
)

func (a *app) terminals(c *ui.Context, size ui.Point) {
	t := theme.Current()
	area := ui.Box(c).Key("terminals").Grow(1).MinWidth(0).MinHeight(0).Bind(&a.workArea)
	a.sshAreaSize = size
	area.DrawOver(func(p *ui.Painter, _ ui.Rect) { a.sshAreaScale = p.Scale() })
	tab := a.currentTab()
	if tab == nil {
		a.splash.pose(c, area, splashMainPane)
		_, over := ui.DragOver[hostDrag](area)
		source, dropped := ui.Drop[hostDrag](area)
		catalogSource, catalogOver, catalogDropped := a.catalogHostDropTarget(area)
		if catalogOver {
			source, over, dropped = catalogSource, true, catalogDropped
			area.Cursor(ui.CursorGrabbing)
		}
		if over {
			area.DrawOver(func(p *ui.Painter, r ui.Rect) {
				uikit.DrawDropIndicator(p, r, uikit.DropIndicatorProps{Background: uikit.Color(t.C.DropIndicator.ZoneBg), Radius: t.C.DropIndicator.ZoneRadius})
			})
		}
		if dropped {
			a.pendingDock = func() {
				a.openHost(source.id)
				startPaneReveal(a.currentTab().Focused)
				if catalogDropped {
					a.page().catalogDrag.externalDrop = true
				}
				if a.drag != nil {
					a.drag.session, a.drag.phase = a.currentTab().Focused, dragLanded
				}
			}
		}
		area.Children(func() {
			parts := uikit.EmptyState(c, uikit.EmptyProps{Kind: uikit.EmptyTerminal, Icon: terminalIcon,
				Title: locales.MessageSelectAHostToStartASession(), Detail: locales.MessageDragAHostFromTheSidebarIntoATerminalPane(), Action: locales.MessageAddSshHost()})
			parts.Action.OnClick(func() { a.startHostDraft() })
		})
		return
	}
	minimum := minimumLayoutSize(tab.Root)
	area.MinWidth(minimum.X).MinHeight(minimum.Y)
	size.X, size.Y = max(size.X, minimum.X), max(size.Y, minimum.Y)
	if tab.workspaceSize != size {
		// MyGo can rebuild several times at the same frame time after input.
		tab.workspaceSize, tab.workspaceResizedAt = size, c.Now()
	}
	bounds := ui.Rect{W: size.X, H: size.Y}
	panes, splits := []panePlacement{}, []splitPlacement{}
	a.terminalCellWidth()
	placeLayout(tab.Root, bounds, &panes, &splits)
	zoomProgress := a.zoomProgress(c, area, tab)
	relayoutProgress := a.paneRelayoutProgress(c, area, tab, panes)
	if tab.Maximized || tab.zoomMix > 0 {
		area.Clip()
	}
	targets := make([]ui.Element, len(panes))
	// Text selection can change focus during a pane build. Keep this frame's
	// sibling order stable so that each session is built exactly once.
	focusedSession := tab.Focused
	for i := range panes {
		placement := &panes[i]
		session := placement.session
		session.layoutRect = placement.rect
		if session == focusedSession && tab.Maximized {
			placement.rect = bounds
		}
		if session == tab.zoomPane {
			placement.rect = interpolatePaneBounds(tab.zoomBounds, placement.rect, zoomProgress)
		} else if from, moving := tab.relayout.from[session]; moving {
			placement.resizing = true
			placement.rect = interpolatePaneBounds(from, placement.rect, relayoutProgress)
		}
	}
	area.Children(func() {
		// Stable siblings let layout transitions follow sessions across arbitrary tree edits.
		for i, placement := range panes {
			if placement.session != focusedSession && !placement.session.closeMaximized {
				targets[i] = a.terminalPane(c, tab, placement)
			}
		}
		for i, placement := range panes {
			if placement.session == focusedSession {
				targets[i] = a.terminalPane(c, tab, placement)
			}
		}
		for _, placement := range panes {
			if placement.session.closeMaximized {
				placement.rect = bounds
				a.terminalPane(c, tab, placement)
			}
		}
		if !tab.Maximized && tab.zoomMix == 0 && len(tab.relayout.from) == 0 {
			for _, split := range splits {
				a.terminalDivider(c, split)
			}
		}
		// Register after every source has been built, including a source rendered last for focus.
		_, catalogActive, _ := a.catalogHostTransfer()
		if a.drag != nil && a.drag.phase == dragActive || catalogActive {
			for i, placement := range panes {
				if placement.session.closing || slices.Contains(tab.relayout.entering, placement.session) ||
					tab.Maximized && placement.session != tab.Focused {
					continue
				}
				targets[i].Children(func() {
					// Keep the scroll container out of the drag hit chain: MyGo auto-scrolls its ancestors.
					surface := ui.Box(c).Key("pane-drop-surface").Absolute().Top(0).Right(0).Bottom(0).Left(0)
					a.paneDrop(
						c,
						surface,
						placement.session,
						true,
					)
				})
			}
		}
		draggingInWorkspace := (a.drag != nil && a.drag.phase == dragActive && !a.drag.overTabs) || catalogActive
		previewTarget := a.dockPreview
		if previewTarget != nil {
			a.dockPreviewHeld = *previewTarget
			a.dockPreviewLost = time.Time{}
		} else if draggingInWorkspace && a.dockPreviewHeld.W > 0 {
			areaBounds := a.workArea.Bounds(c)
			insideArea := a.pointer.X >= areaBounds.X && a.pointer.X < areaBounds.X+areaBounds.W &&
				a.pointer.Y >= areaBounds.Y && a.pointer.Y < areaBounds.Y+areaBounds.H
			if insideArea {
				if a.dockPreviewLost.IsZero() {
					a.dockPreviewLost = c.Now()
				}
				const gapHold = 80 * time.Millisecond
				if remaining := gapHold - c.Now().Sub(a.dockPreviewLost); remaining > 0 {
					held := a.dockPreviewHeld
					previewTarget = &held
					c.After(remaining)
				} else {
					a.dockPreviewHeld = ui.Rect{}
				}
			} else {
				a.dockPreviewHeld, a.dockPreviewLost = ui.Rect{}, time.Time{}
			}
		} else {
			a.dockPreviewHeld, a.dockPreviewLost = ui.Rect{}, time.Time{}
		}
		uikit.DockPreview(c, uikit.DockPreviewProps{
			Target:  previewTarget,
			Visible: previewTarget != nil,
			Motion:  uikit.MotionOverride(a.reduceMotion(c)),
		})
	})
}

func (a *app) terminalCellWidth() float32 {
	prefs := a.terminal.prefs
	font := ui.Font{Family: strings.Join(prefs.FontFamily, ", "), Size: prefs.FontSize}
	if a.cellWidth == 0 || a.cellFont != font {
		a.cellFont = font
		a.cellWidth, _ = ui.ShapeText("M", font, 0).Size()
	}
	return a.cellWidth
}

func (a *app) terminalPane(c *ui.Context, tab *workspaceTab, placement panePlacement) ui.Element {
	t := theme.Current()
	session, rect := placement.session, placement.rect
	// Keep the wrapper in the split layout while the SDK fades an inert copy.
	pane := ui.Box(c).Key(session).Absolute().Left(rect.X).Top(rect.Y).Size(rect.W, rect.H).
		PassThrough().Bind(&session.frame)
	if session.closing {
		return pane
	}
	if slices.Contains(tab.relayout.entering, session) {
		return pane.Hidden(true)
	}
	s := a.sessionScheme(session)
	prefs := a.terminal.prefs
	if session.terminal != nil {
		a.syncSSHTerminal(session)
	}
	count := tab.Root.Count()
	multiple := count > 1
	colors := a.terminalViewColors(c, s, session, multiple)
	surface := terminalSurface(colors.ChromeBackground)
	p, f, status := surface.C.Pane, surface.C.PaneFocus, surface.C.StatusBar
	h := session.endpoint
	var headerHeight float32
	// An agent's record has the header band of a split pane for its label,
	// so that the label never lies over the transcript.
	headed := multiple || session.agent != nil
	if headed {
		headerHeight = p.HeaderHeight
	}
	topPadding, bottomPadding := headerHeight+p.ContentSide, status.HeightPane+p.ContentSide
	a.paneMotion(c, pane, tab, placement)
	part := splashSplitPane
	if tab.Focused == session {
		part = splashMainPane
	}
	a.splash.pose(c, pane, part)
	_, catalogActive, _ := a.catalogHostTransfer()
	focused := tab.Focused == session
	transitioning := pane.Transitioning() || c.Now().Before(tab.layoutUntil)
	animatingBounds := placement.resizing || session == tab.zoomPane ||
		(pane.Transitioning() || focused && tab.layoutDuration == t.C.Desktop.ZoomDuration && (tab.layoutPending || transitioning)) && !a.reduceMotion(c)
	layoutMoving := tab.workspaceResizedAt.Equal(c.Now()) || transitioning || animatingBounds
	activeDrag := a.drag != nil && a.drag.phase != dragTabLanding && a.drag.phase != dragPaneLanding
	frozen := !session.revealing && (activeDrag || catalogActive || a.resizing != nil || layoutMoving)
	if session.contentWidth == 0 || !frozen {
		if session.contentWidth != rect.W || session.contentHeight != rect.H {
			if session.scroll.offset.Y >= session.scroll.offset.MaxY {
				session.scroll.offset.Y = math.MaxFloat32
			}
			session.contentWidth, session.contentHeight = rect.W, rect.H
		}
		if session.terminal == nil {
			grid := terminalpane.NewLayout(rect.W, rect.H, headerHeight, status.HeightPane, p.ContentSide, a.cellWidth, prefs.LineHeight)
			session.columns, session.rows = grid.Columns, grid.Rows
		}
	} else if layoutMoving {
		c.After(p.FrameInterval)
	}

	scroll := &session.scroll
	opacity := float32(1)
	if !focused {
		opacity = 1 - tab.zoomMix
	}
	if !session.splitFadeStarted.IsZero() {
		reveal := t.C.PaneReveal
		progress := min(1, float32(c.Now().Sub(session.splitFadeStarted))/float32(reveal.Duration))
		if progress < 1 {
			opacity *= uikit.Easing(reveal.Easing)(progress)
			c.AnimationFrame()
		} else {
			session.splitFadeStarted = time.Time{}
		}
	}
	exit := ui.Motion{}
	if !a.reduceMotion(c) {
		exit.Scale = t.C.Desktop.PaneCloseScale
	}
	exitAnimation := uikit.Tween(t.C.Desktop.PaneCloseDuration)
	paneProps := uikit.PaneProps{
		Key: "surface", Label: h.name + locales.MessageSshTerminal(), Surface: surface,
		Focused: focused, Multiple: multiple, Lifted: a.lifted(session),
	}
	var paneSurface ui.Element
	pane.Children(func() {
		paneSurface = uikit.Pane(c, paneProps).Fill().Opacity(opacity).
			Transition(ui.ElementTransition{Colors: true, Animation: &exitAnimation, Exit: &exit}).
			OnClick(func() { a.focusSession(tab, session) })
	})
	hovered := paneSurface.Hovered()
	appearance := uikit.PaneVisualStyle(pane, focused, hovered, multiple, surface)
	if session.agent == nil {
		colors = shellPaneColors(pane, s, colors, f.InactiveTint, appearance.Inactive)
	}
	background := uikit.Color(colors.ChromeBackground)
	translucent := a.translucencyEnabled(c) && !c.Preferences().HighContrast
	var card ui.Element
	paneSurface.Children(func() {
		card = uikit.TerminalPaneCard(c, p.Radius, colors, !animatingBounds)
		uikit.StylePaneFocus(paneSurface, card, paneProps)
		card.Children(func() {
			body := ui.Box(c).Key("terminal-body").Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough()
			if animatingBounds {
				body.Bottom(status.HeightPane).Clip()
			}
			body.Children(func() {
				if session.terminal != nil {
					output := a.sshTerminalView(
						c.Key("live-output"),
						session,
						headerHeight,
						status.HeightPane,
						p.ContentSide,
						background,
					).
						Absolute().Left(0).Top(0).Size(session.contentWidth, session.contentHeight)
					if animatingBounds {
						output.Cache()
					}
					a.recordTerminalCapture(c, session, output, card, headerHeight, status.HeightPane)
				} else {
					// Scrollbars decorates this same scroll node without replacing its handle.
					output := ui.Scroll(c.Key("output")).Fill().MinWidth(0).MinHeight(0).
						Bind(&session.focus).Focusable().FocusRing(false).
						TrackScroll(&scroll.offset).Padding(
						topPadding,
						p.ContentSide,
						bottomPadding,
						p.ContentSide,
					).Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
						TextColor(uikit.Color(colors.Foreground)).SelectionColor(uikit.Color(colors.Selection)).Cache().
						OnClick(func() { a.focusSession(tab, session) })
					if animatingBounds {
						output.Absolute().Top(0).Left(0).Size(session.contentWidth, session.contentHeight)
					}
					if session.focusPending {
						if a.sshSessionFocused(session) {
							output.Focus()
						}
						session.focusPending = false
					}
					output.Children(func() {
						if session.agent != nil {
							a.agentCards(c, session, s, colors)
						} else {
							a.terminalLines(c, session, focused, colors, surface)
						}
					})
					// The scrollbar owns the node's input handler, so Enter rides on its hook.
					terminalScrollbar(c, card, output, scroll, surface, func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEnter || ev.Mods != 0 || !session.awaitingConnect() {
							return false
						}
						a.connectSession(session)
						return true
					})
				}
			})
			edge := uikit.ScrollFadeProps{
				Background:  background,
				Translucent: translucent && !animatingBounds,
			}
			if session.agent != nil {
				edge.TextBandOpacity = surface.C.FadeBar.TextBandOpacity
			}
			if headed {
				edge.Height = p.HeaderHeight
				uikit.ScrollFade(c.Key("header-glass"), uikit.EdgeTop, edge)
			}
			edge.Height = status.HeightPane
			uikit.ScrollFade(c.Key("footer-glass"), uikit.EdgeBottom, edge)
			var header ui.Element
			if multiple {
				// A shared drag ancestor lets the title and bell keep their own hover targets.
				header = uikit.PaneHeader(c, uikit.HeaderProps{Key: "identity", Density: uikit.DensityCompact, Surface: surface}).Root.
					Absolute().Top(0).Left(0).Padding(0, 0, 0, p.HeaderPaddingLeft).Label(locales.MessageDragPane() + h.name).
					OnClick(func() { a.focusSession(tab, session) })
				a.paneDragHandle(c, header, paneTransfer{tab: tab, session: session})
				header.Children(func() {
					content := ui.Row(c).Key("drag-header-content").Grow(1).MinWidth(0).
						FillHeight().AlignItems(ui.Center).Gap(surface.C.PaneHeader.Gap)
					if header.Dragging() {
						// The SDK redraws the drag source with root opacity ignored.
						// Hide its content instead, leaving our one card preview visible.
						content.Opacity(0)
					}
					content.Children(func() {
						number := slices.Index(tab.Root.Sessions(), session) + 1
						binding := a.shortcutBinding(fmt.Sprintf("tab.select.%d", number))
						uikit.PaneShortcut(c, shortcutDisplay(binding), focused, surface).Hidden(binding == "")
						uikit.Tip(c, uikit.PaneTitle(c, h.name, appearance, surface), fmt.Sprintf("%s · %s@%s:%d", h.name, h.user, h.address, h.port))
						uikit.PaneLogin(c, fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port), appearance, surface)
						if !focused {
							terminalActivity(c, session, surface)
						}
					})
				})
			}
			actionsWidth := p.ActionWidth
			if multiple {
				actionsWidth = 3*p.ActionWidth + 2*p.ActionGap
			}
			actions := uikit.PaneActions(c, actionsWidth, surface)
			// An agent's record cannot be split; its corner carries the AI chip instead.
			actions.Hidden(session.agent != nil)
			x, y, over := paneSurface.PointerPosition()
			inActionBand := x >= paneSurface.Bounds().W-actionsWidth-p.ActionRevealPadding && y <= p.HeaderHeight+p.ActionRight
			nearActions := over && inActionBand
			var keyboardFocus bool
			bounds := pane.Bounds()
			stacked := count > 1 && bounds.H > bounds.W
			actions.Children(func() {
				if !multiple {
					blur := float32(0)
					if translucent {
						blur = p.ActionBlur
					}
					uikit.PaneActionBackdrop(c, actionsWidth, blur, background, surface)
				}
				splitShortcut, closeShortcut := "", ""
				if focused {
					splitShortcut = shortcutDisplay(a.shortcutBinding("pane.split"))
					closeShortcut = shortcutDisplay(a.shortcutBinding("tab.close"))
				}
				split := uikit.PaneIconButton(c, locales.MessageSplit()+h.name, splitIcon, surface, uikit.PaneIconButtonProps{
					Shortcut: splitShortcut,
					Disabled: count >= maxTerminalPanes || session.closing || !canSplit(session.layoutRect, dropRight) && !canSplit(session.layoutRect, dropBottom),
				}).Absolute().Top(0).Left(0).Size(p.ActionWidth, p.ActionHeight)
				keyboardFocus = split.FocusVisible()
				split.OnClick(func() { a.splitSession(session, stacked) })
				if multiple {
					icon, label := expandIcon, locales.MessageMaximizePane()
					if tab.Maximized {
						icon, label = restoreIcon, locales.MessageRestorePane()
					}
					animation := uikit.Anim(c, t.C.IconButton.Transition, uikit.MotionOverride(a.reduceMotion(c)))
					expand := uikit.PaneIconButton(c.Key("pane-zoom"), label+h.name, icon, surface, uikit.PaneIconButtonProps{
						IconTransition: &ui.ContentTransition{Animation: &animation},
					}).Absolute().Top(0).Left(p.ActionWidth+p.ActionGap).Size(p.ActionWidth, p.ActionHeight)
					keyboardFocus = keyboardFocus || expand.FocusVisible()
					expand.OnClick(func() {
						a.togglePaneZoom(c, tab, session)
					})
					close := uikit.PaneIconButton(c, locales.MessageClosePane2()+h.name, closeIcon, surface, uikit.PaneIconButtonProps{
						Shortcut: closeShortcut,
					}).Absolute().Top(0).Left(2*(p.ActionWidth+p.ActionGap)).Size(p.ActionWidth, p.ActionHeight)
					keyboardFocus = keyboardFocus || close.FocusVisible()
					close.OnClick(func() { a.requestClosePane(tab, session) })
				}
			})
			target := f.ButtonsOpacityUnfocused
			showForPane := multiple && (focused || hovered)
			if showForPane || nearActions || keyboardFocus {
				target = 1
			}
			actionVisibility := uikit.StylePaneActions(actions, target, surface)
			if multiple {
				header.Right(p.HeaderPaddingRight + (actionsWidth+t.Space.N10)*actionVisibility)
			}
			uikit.PaneFooter(c, uikit.FooterProps{Key: "status", Surface: surface}).Absolute().Bottom(0).Left(0).Right(0).
				PassThrough().Children(func() {
				if agent := session.agent; agent != nil {
					// The lock and the operator stand where a shell shows its connection.
					uikit.PaneMetric(c, uikit.IconLock, fmt.Sprintf(locales.AgentSessionOperatedBy(), agent.keyName), locales.AgentSessionReadOnly(), surface)
				} else {
					uikit.ConnectionBadge(c, connectionIndicatorState(session.state), surface)
					a.paneReadings(c, session, surface)
				}
				ui.Spacer(c)
				// A record of cards has no character grid to report.
				if session.agent == nil {
					ui.Text(c, a.paneSizeLabel(session)).FontSize(status.FontSize).SingleLine()
				}
			})
		})
		if agent := session.agent; agent != nil {
			uikit.PaneHairline(c, surface)
			ringOpacity := float32(1)
			if multiple && !focused {
				ringOpacity = surface.C.AgentPane.RingUnfocusedOpacity
				if hovered {
					ringOpacity = surface.C.AgentPane.RingHoverOpacity
				}
			}
			// The outline turns only while the agent has an operation under way.
			uikit.AgentRing(c, t.C.Pane.Radius, len(agent.running) > 0 && !a.reduceMotion(c)).
				Opacity(uikit.Visual(pane, "agent-ring-opacity", ringOpacity, f.Transition))
			uikit.AgentChip(c, locales.AgentSessionLabel(), fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port), p.HeaderHeight, surface)
		} else if appearance.Inactive > 0 {
			uikit.PaneHairline(c, surface).Opacity(appearance.Inactive)
		}
	})
	paneReveal(c, card, session)
	if a.lifted(session) {
		card.Opacity(0)
		uikit.StylePanePlaceholder(paneSurface)
	}
	return pane
}
