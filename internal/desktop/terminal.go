package desktop

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/terminalpane"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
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
				uikit.DrawDropIndicator(p, r, uikit.DropIndicatorProps{Background: uikit.Color(t.Color.Accent.Tint035), Radius: t.Radius.DropZone})
			})
		}
		if dropped {
			a.pendingDock = func() {
				a.openHost(source.id)
				if tab := a.currentTab(); tab != nil && tab.Focused != nil {
					startPaneReveal(tab.Focused)
				}
				if catalogDropped {
					if d := a.page().catalogDrag; d != nil {
						d.externalDrop = true
					}
				}
				if a.drag != nil {
					if tab := a.currentTab(); tab != nil {
						a.drag.session = tab.Focused
					}
					a.drag.phase = dragLanded
				}
			}
		}
		area.Children(func() {
			parts := uikit.EmptyState(c, uikit.EmptyProps{Kind: uikit.EmptyTerminal, Icon: terminalIcon,
				Title: locales.T("messageSelectAHostToStartASession"), Detail: locales.T("messageDragAHostFromTheSidebarIntoATerminalPane"), Action: locales.T("messageAddSshHost")})
			parts.Action.OnClick(func() { a.startHostDraft() })
		})
		return
	}
	minimum := minimumLayoutSize(tab.Root)
	area.MinWidth(minimum.X).MinHeight(minimum.Y)
	size.X, size.Y = max(size.X, minimum.X), max(size.Y, minimum.Y)
	if tab.workspaceSize != size {
		// MyGo can rebuild several times at the same frame time after input;
		// ignore the initial zero -> size layout of a newly mounted tab.
		if tab.workspaceSize != (ui.Point{}) {
			tab.workspaceResizedAt = c.Now()
		}
		tab.workspaceSize = size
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
			if placement.session == focusedSession && !placement.session.closeMaximized {
				targets[i] = a.terminalPane(c, tab, placement)
			}
		}
		for i, placement := range panes {
			if placement.session.closeMaximized {
				placement.rect = bounds
				targets[i] = a.terminalPane(c, tab, placement)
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
					a.paneDrop(c, surface, placement.session, true)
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
			Motion:  a.motion(c),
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

	h := session.endpoint
	var headerHeight float32
	if multiple {
		headerHeight = surface.Size.PaneHeader
	}
	topPadding, bottomPadding := headerHeight+8, surface.Size.PaneStatusBar+8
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
		(tab.workspaceResizedAt.Equal(c.Now()) || pane.Transitioning() || focused && tab.layoutDuration == t.Motion.Duration.Zoom && (tab.layoutPending || transitioning)) && !a.reduceMotion(c)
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
			grid := terminalpane.NewLayout(rect.W, rect.H, headerHeight, surface.Size.PaneStatusBar, 8, a.cellWidth, prefs.LineHeight)
			session.columns, session.rows = grid.Columns, grid.Rows
		}
	}
	if layoutMoving && !session.revealing {
		c.After(surface.Motion.Duration.FrameInterval)
	}

	scroll := &session.scroll
	opacity := float32(1)
	if !focused {
		opacity = 1 - tab.zoomMix
	}
	if session.splitFadePending {
		session.splitFadePending = false
		session.splitFadeStarted = c.Now()
	}
	splitFading := false
	if !session.splitFadeStarted.IsZero() {
		if remaining := t.Motion.Duration.PaneReveal - c.Now().Sub(session.splitFadeStarted); remaining <= 0 {
			session.splitFadeStarted = time.Time{}
		} else {
			splitFading = true
			if c.Now().Equal(session.splitFadeStarted) {
				c.AnimationFrame()
			} else {
				c.After(remaining)
			}
		}
	}
	exit := ui.Motion{}
	if !a.reduceMotion(c) {
		exit.Scale = t.Opacity.PaneCloseScale
	}
	exitAnimation := uikit.Tween(t.Motion.Duration.PaneClose)
	paneProps := uikit.PaneProps{
		Key: "surface", Label: h.name + locales.T("messageSshTerminal"), Surface: surface,
		Focused: focused, Multiple: multiple, Lifted: a.lifted(session),
	}
	var paneSurface ui.Element
	pane.Children(func() {
		paneSurface = uikit.Pane(c, paneProps).Fill().Opacity(opacity).
			Transition(ui.ElementTransition{Colors: true, Animation: &exitAnimation, Exit: &exit}).
			OnClick(func() { a.focusSession(tab, session) })
		if splitFading {
			fade := float32(0)
			fadeAnim := uikit.Tween(t.Motion.Duration.PaneReveal)
			if c.Now().Equal(session.splitFadeStarted) {
				fade = 1
				fadeAnim = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
			}
			paneSurface.AnimatePose(ui.Pose{Fade: fade}, fadeAnim)
		}
	})
	hovered := paneSurface.Hovered()
	appearance := uikit.PaneVisualStyle(pane, focused, hovered, multiple, surface)
	colors = shellPaneColors(pane, s, colors, surface.Opacity.InactivePaneTint, appearance.Inactive)
	background := uikit.Color(colors.ChromeBackground)
	translucent := a.translucencyEnabled(c) && !c.Preferences().HighContrast
	var card ui.Element
	paneSurface.Children(func() {
		card = uikit.TerminalPaneCard(c, surface.Radius.Pane, colors, !animatingBounds)
		uikit.StylePaneFocus(paneSurface, card, paneProps)
		card.Children(func() {
			body := ui.Box(c).Key("terminal-body").Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough()
			if animatingBounds {
				body.Bottom(surface.Size.PaneStatusBar).Clip()
			}
			body.Children(func() {
				if session.terminal != nil {
					output := a.sshTerminalView(c.Key("live-output"), session, headerHeight, surface.Size.PaneStatusBar, 8, background).
						Absolute().Left(0).Top(0).Size(session.contentWidth, session.contentHeight)
					if animatingBounds {
						output.Cache()
					}
					a.recordTerminalCapture(c, session, output, card, headerHeight, surface.Size.PaneStatusBar)
				} else {
					// Scrollbars decorates this same scroll node without replacing its handle.
					output := ui.Scroll(c.Key("output")).Fill().MinWidth(0).MinHeight(0).
						Bind(&session.focus).Focusable().FocusRing(false).
						TrackScroll(&scroll.offset).Padding(topPadding, 8, bottomPadding, 8).Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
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
						a.terminalLines(c, session, focused, colors, surface)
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
			if multiple {
				edge.Height = surface.Size.PaneHeader
				uikit.ScrollFade(c.Key("header-glass"), uikit.EdgeTop, edge)
			}
			edge.Height = surface.Size.PaneStatusBar
			uikit.ScrollFade(c.Key("footer-glass"), uikit.EdgeBottom, edge)
			var header ui.Element
			if multiple {
				// A shared drag ancestor lets the title and bell keep their own hover targets.
				header = uikit.PaneHeader(c, uikit.HeaderProps{Key: "identity", Density: uikit.DensityCompact, Surface: surface}).Root.
					Absolute().Top(0).Left(0).Padding(0, 0, 0, 14).Label(locales.T("messageDragPane") + h.name).
					OnClick(func() { a.focusSession(tab, session) })
				a.paneDragHandle(c, header, paneTransfer{tab: tab, session: session})
				header.Children(func() {
					content := ui.Row(c).Key("drag-header-content").Grow(1).MinWidth(0).
						FillHeight().AlignItems(ui.Center).Gap(7)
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
			actionsWidth := surface.Size.ControlXs
			if multiple {
				actionsWidth = 3*surface.Size.ControlXs + 2*2
			}
			actions := uikit.PaneActions(c, actionsWidth, surface)
			x, y, over := paneSurface.PointerPosition()
			inActionBand := x >= paneSurface.Bounds().W-actionsWidth-surface.Size.PaneActionRevealPadding && y <= surface.Size.PaneHeader+8
			nearActions := over && inActionBand
			var keyboardFocus bool
			bounds := pane.Bounds()
			stacked := count > 1 && bounds.H > bounds.W
			actions.Children(func() {
				if !multiple {
					blur := float32(0)
					if translucent {
						blur = surface.Glass.PaneActionBlur
					}
					uikit.PaneActionBackdrop(c, actionsWidth, blur, background, surface)
				}
				splitShortcut, closeShortcut := "", ""
				if focused {
					splitShortcut = shortcutDisplay(a.shortcutBinding("pane.split"))
					closeShortcut = shortcutDisplay(a.shortcutBinding("tab.close"))
				}
				split := uikit.PaneIconButton(c, locales.T("messageSplit")+h.name, splitIcon, surface, uikit.PaneIconButtonProps{
					Shortcut: splitShortcut,
					Disabled: count >= maxTerminalPanes || session.closing || !canSplit(session.layoutRect, dropRight) && !canSplit(session.layoutRect, dropBottom),
				}).Absolute().Top(0).Left(0).Size(surface.Size.ControlXs, surface.Size.ControlSm)
				keyboardFocus = split.FocusVisible()
				split.OnClick(func() { a.splitSession(session, stacked) })
				if multiple {
					icon, label := expandIcon, locales.T("messageMaximizePane")
					if tab.Maximized {
						icon, label = restoreIcon, locales.T("messageRestorePane")
					}
					animation := uikit.Anim(c, t.Motion.Duration.Focus, a.motion(c))
					expand := uikit.PaneIconButton(c.Key("pane-zoom"), label+h.name, icon, surface, uikit.PaneIconButtonProps{
						IconTransition: &ui.ContentTransition{Animation: &animation},
					}).Absolute().Top(0).Left(surface.Size.ControlXs+2).Size(surface.Size.ControlXs, surface.Size.ControlSm)
					keyboardFocus = keyboardFocus || expand.FocusVisible()
					expand.OnClick(func() {
						a.togglePaneZoom(c, tab, session)
					})
					close := uikit.PaneIconButton(c, locales.T("messageClosePane2")+h.name, closeIcon, surface, uikit.PaneIconButtonProps{
						Shortcut: closeShortcut,
					}).Absolute().Top(0).Left(2*(surface.Size.ControlXs+2)).Size(surface.Size.ControlXs, surface.Size.ControlSm)
					keyboardFocus = keyboardFocus || close.FocusVisible()
					close.OnClick(func() { a.requestClosePane(tab, session) })
				}
			})
			target := surface.Opacity.Hidden
			showForPane := multiple && (focused || hovered)
			if showForPane || nearActions || keyboardFocus {
				target = 1
			}
			actionVisibility := uikit.StylePaneActions(actions, target, surface)
			if multiple {
				header.Right(8 + (actionsWidth+10)*actionVisibility)
			}
			uikit.PaneFooter(c, uikit.FooterProps{Key: "status", Surface: surface}).Absolute().Bottom(0).Left(0).Right(0).
				PassThrough().Children(func() {
				uikit.ConnectionBadge(c, connectionIndicatorState(session.state), surface)
				a.paneReadings(c, session, surface)
				ui.Spacer(c)
				ui.Text(c, a.paneSizeLabel(session)).FontSize(surface.Font.Size.Footnote).SingleLine()
			})
		})
		if appearance.Inactive > 0 {
			uikit.PaneHairline(c, surface).Opacity(appearance.Inactive)
		}
	})
	paneReveal(c, card, session, background)
	if a.lifted(session) {
		card.Opacity(0)
		uikit.StylePanePlaceholder(paneSurface)
	}
	return pane
}

type shellBackgroundKey struct {
	scheme          *termtheme.Scheme
	background, ink color.NRGBA
	darken          float32
}

type shellBackgroundCache struct {
	key      shellBackgroundKey
	inactive color.NRGBA
}

func shellPaneColors(surface ui.Element, scheme *termtheme.Scheme, colors uikit.TerminalColors, shade, inactive float32) uikit.TerminalColors {
	if inactive == 0 || colors.Background.A != 255 || colors.KeepBackground {
		// Preserve the contrast of custom text against the original backdrop.
		return colors
	}
	key := shellBackgroundKey{scheme: scheme, background: colors.Background, ink: colors.Foreground, darken: shade}
	cached := ui.Local(surface, "inactive-shell-background", func() shellBackgroundCache { return shellBackgroundCache{} })
	if cached.key != key {
		cached.key = key
		cached.inactive = inactiveShellBackground(key)
	}
	colors.Background = theme.Mix(colors.Background, cached.inactive, float64(inactive))
	colors.ChromeBackground = colors.Background
	return colors
}

func inactiveShellBackground(key shellBackgroundKey) color.NRGBA {
	// Some ANSI colors already have low contrast by design. Protect the
	// normal foreground and those ANSI colors that are readable today.
	const minimum = 4.5
	foregroundMinimum := min(minimum, theme.Contrast(key.ink, key.background))
	var readable [16]color.NRGBA
	count := 0
	for _, ink := range key.scheme.ANSI {
		if theme.Contrast(ink, key.background) >= minimum {
			readable[count] = ink
			count++
		}
	}
	black := color.NRGBA{A: 255}
	ok := func(bg color.NRGBA) bool {
		if theme.Contrast(key.ink, bg) < foregroundMinimum {
			return false
		}
		for _, ink := range readable[:count] {
			if theme.Contrast(ink, bg) < minimum {
				return false
			}
		}
		return true
	}
	limit := float64(key.darken)
	if darkened := theme.Mix(key.background, black, limit); ok(darkened) {
		return darkened
	}
	low, high := 0.0, limit
	for range 8 {
		amount := (low + high) / 2
		if ok(theme.Mix(key.background, black, amount)) {
			low = amount
		} else {
			high = amount
		}
	}
	return theme.Mix(key.background, black, low)
}

func terminalActivity(c *ui.Context, session *remoteSession, surface *theme.Theme) {
	if session.hasNewOutput {
		uikit.ActivityBadge(c.Key(uikit.ActivityNewOutput), uikit.ActivityNewOutput, surface)
	}
	if session.hasBell {
		uikit.ActivityBadge(c.Key(uikit.ActivityBell), uikit.ActivityBell, surface)
	}
}

func (a *app) terminalCursor(c *ui.Context, session *remoteSession, focused bool, text string, surface *theme.Theme) {
	prefs, scheme := a.terminal.prefs, a.sessionScheme(session)
	width := a.terminalCellWidth()
	height := min(prefs.LineHeight, prefs.FontSize+termtheme.CursorHeightPadding)
	cursor := ui.Box(c).Key("terminal-cursor").Size(width, height).Shrink(0).
		Radius(termtheme.CursorRadius).Margin(0, 0, termtheme.CursorBottomInset, 0).Unselectable()
	if !focused {
		cursor.InsetShadow(0, 0, 0, termtheme.CursorOutlineWidth, uikit.Color(surface.Color.Pane.CursorRing))
		return
	}
	cursor.Children(func() {
		mark := ui.Box(c).Absolute().Left(0).Bottom(0).Background(uikit.Color(scheme.Cursor))
		switch prefs.CursorShape {
		case termtheme.CursorBar:
			mark.Size(termtheme.CursorBarWidth, height)
		case termtheme.CursorUnderline:
			mark.Size(width, termtheme.CursorUnderlineSize)
		default:
			mark.Size(width, height).Children(func() {
				ui.Text(c, text).TextColor(uikit.Color(scheme.CursorText)).SingleLine()
			})
		}
	})
	if !prefs.CursorBlink {
		return
	}
	if session.cursorStarted.IsZero() {
		session.cursorStarted = c.Now()
	}
	const interval = termtheme.CursorBlinkInterval
	phase := c.Now().Sub(session.cursorStarted) % (2 * interval)
	if phase >= interval {
		cursor.Opacity(0)
	}
	c.After(interval - phase%interval)
}

type scrollbarState = uikit.ScrollbarState

type terminalScrollState struct {
	offset ui.ScrollState
	scrollbarState
}

func terminalScrollbar(c *ui.Context, frame, output ui.Element, state *terminalScrollState, surface *theme.Theme, input func(ui.InputEvent) bool) {
	uikit.Scrollbars(c, frame, output, &state.offset, uikit.ScrollbarProps{
		Label: locales.T("messageTerminalScrollbar"), State: &state.scrollbarState,
		Top: surface.Size.PaneHeader, Bottom: surface.Size.PaneStatusBar,
		Color: uikit.Color(surface.Color.Status.Scrollbar), Input: input,
	})
}

func (a *app) terminalViewColors(c *ui.Context, scheme *termtheme.Scheme, session *remoteSession, protectText bool) uikit.TerminalColors {
	translucent := a.translucencyEnabled(c)
	colors := uikit.ResolveTerminalColors(scheme, a.terminal.prefs.Background, translucent)
	if live := session.terminal; live != nil {
		native, keepBackground := live.view.PaneBackground(c.Now(), protectText, a.reduceMotion(c))
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
		colors.KeepBackground = keepBackground
	} else if protectText {
		colors.KeepBackground = transcriptNeedsOriginalBackground(session.transcript, scheme) ||
			transcriptNeedsOriginalBackground(session.output, scheme)
	}
	return colors
}

func (a *app) terminalPreviewColors(c *ui.Context, session *remoteSession) uikit.TerminalColors {
	translucent := a.translucencyEnabled(c)
	colors := uikit.ResolveTerminalColors(a.sessionScheme(session), a.terminal.prefs.Background, translucent)
	if live := session.terminal; live != nil {
		native := live.view.PreviewBackground()
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
	}
	return colors
}

func transcriptNeedsOriginalBackground(lines []terminalLine, scheme *termtheme.Scheme) bool {
	for _, line := range lines {
		for _, span := range line {
			fg := span.Foreground
			if span.Text != "" && (span.Dim || span.Reverse || span.Link != "" && scheme.Link != nil ||
				span.Bold && scheme.Bold != nil || fg.kind == terminalRGB ||
				fg.kind == terminalPalette && fg.index >= 16) {
				return true
			}
		}
	}
	return false
}

var (
	terminalLightSurface = theme.Light()
	terminalDarkSurface  = theme.Dark()
	terminalSurfaceCache = make(map[color.NRGBA]*theme.Theme)
)

func setTerminalSurfaces(light, dark *theme.Theme) {
	terminalLightSurface, terminalDarkSurface = light, dark
	clear(terminalSurfaceCache)
}

// Terminal chrome follows its rendered surface, independently of the app appearance.
func terminalSurface(background color.NRGBA) *theme.Theme {
	if surface := terminalSurfaceCache[background]; surface != nil {
		return surface
	}
	// A remote application can change the background repeatedly. Bound cached
	// palettes while letting a workspace mix several schemes without rebuilding.
	if len(terminalSurfaceCache) >= 2*maxTerminalPanes {
		clear(terminalSurfaceCache)
	}
	surface := uikit.TerminalChrome(background, terminalLightSurface, terminalDarkSurface)
	terminalSurfaceCache[background] = surface
	return surface
}

type terminalColorKind uint8

const (
	terminalDefault terminalColorKind = iota
	terminalPalette
	terminalRGB
)

// Buffer colors retain their source so changing the scheme also recolors history.
// RGB stores only SGR truecolor input, never a resolved palette entry.
type terminalColor struct {
	kind  terminalColorKind
	index uint8
	rgb   uint32
}

func terminalIndexed(index uint8) terminalColor {
	return terminalColor{kind: terminalPalette, index: index}
}

type terminalSpan struct {
	Text                   string
	Foreground, Background terminalColor
	Bold, Dim, Reverse     bool
	Underline              bool
	Link                   string
}

type terminalLine []terminalSpan

type terminalTextState struct {
	style terminalSpan
}

// parse handles the prototype's complete output lines, including SGR and OSC 8.
// Cursor movement and screen editing belong to a future terminal emulator.
func (state *terminalTextState) parse(text string) ([]terminalLine, bool) {
	lines := []terminalLine{}
	line := terminalLine{}
	var pending strings.Builder
	bell := false
	flush := func() {
		if pending.Len() == 0 {
			return
		}
		span := state.style
		span.Text = pending.String()
		line = append(line, span)
		pending.Reset()
	}
	ended := strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	for i := 0; i < len(text); {
		switch text[i] {
		case '\n':
			flush()
			lines = append(lines, line)
			line = terminalLine{}
			i++
		case '\a':
			bell = true
			i++
		case '\r':
			i++
		case '\x1b':
			flush()
			i = state.escape(text, i)
		default:
			pending.WriteByte(text[i])
			i++
		}
	}
	flush()
	if len(line) > 0 || strings.ContainsRune(text, '\n') || ended {
		lines = append(lines, line)
	}
	return lines, bell
}

func (state *terminalTextState) escape(text string, start int) int {
	if start+1 >= len(text) {
		return len(text)
	}
	switch text[start+1] {
	case '[':
		for end := start + 2; end < len(text); end++ {
			if text[end] >= 0x40 && text[end] <= 0x7e {
				if text[end] == 'm' {
					state.sgr(text[start+2 : end])
				}
				return end + 1
			}
		}
	case ']':
		for end := start + 2; end < len(text); end++ {
			length := 0
			if text[end] == '\a' {
				length = 1
			}
			if text[end] == '\x1b' && end+1 < len(text) && text[end+1] == '\\' {
				length = 2
			}
			if length != 0 {
				if command, ok := strings.CutPrefix(text[start+2:end], "8;"); ok {
					if _, link, ok := strings.Cut(command, ";"); ok {
						state.style.Link = link
					}
				}
				return end + length
			}
		}
	default:
		return start + 2
	}
	return len(text)
}

func (state *terminalTextState) sgr(sequence string) {
	parts := strings.Split(sequence, ";")
	values := make([]int, len(parts))
	for i, part := range parts {
		if part == "" {
			continue
		}
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return
		}
		values[i] = value
	}
	for i := 0; i < len(values); i++ {
		value := values[i]
		switch {
		case value == 0:
			link := state.style.Link
			state.style = terminalSpan{Link: link}
		case value == 1:
			state.style.Bold = true
		case value == 2:
			state.style.Dim = true
		case value == 4:
			state.style.Underline = true
		case value == 7:
			state.style.Reverse = true
		case value == 22:
			state.style.Bold, state.style.Dim = false, false
		case value == 24:
			state.style.Underline = false
		case value == 27:
			state.style.Reverse = false
		case value == 39:
			state.style.Foreground = terminalColor{}
		case value == 49:
			state.style.Background = terminalColor{}
		case value >= 30 && value <= 37:
			state.style.Foreground = terminalIndexed(uint8(value - 30))
		case value >= 40 && value <= 47:
			state.style.Background = terminalIndexed(uint8(value - 40))
		case value >= 90 && value <= 97:
			state.style.Foreground = terminalIndexed(uint8(value - 90 + 8))
		case value >= 100 && value <= 107:
			state.style.Background = terminalIndexed(uint8(value - 100 + 8))
		case value == 38 || value == 48:
			color, consumed, valid := terminalExtendedColor(values[i+1:])
			i += consumed
			if valid {
				if value == 38 {
					state.style.Foreground = color
				} else {
					state.style.Background = color
				}
			}
		}
	}
}

func terminalExtendedColor(values []int) (terminalColor, int, bool) {
	if len(values) == 0 {
		return terminalColor{}, 0, false
	}
	switch values[0] {
	case 5:
		if len(values) < 2 {
			return terminalColor{}, len(values), false
		}
		if values[1] > 255 {
			return terminalColor{}, 2, false
		}
		return terminalIndexed(uint8(values[1])), 2, true
	case 2:
		if len(values) < 4 {
			return terminalColor{}, len(values), false
		}
		if values[1] > 255 || values[2] > 255 || values[3] > 255 {
			return terminalColor{}, 4, false
		}
		rgb := uint32(values[1])<<16 | uint32(values[2])<<8 | uint32(values[3])
		return terminalColor{kind: terminalRGB, rgb: rgb}, 4, true
	}
	return terminalColor{}, 1, false
}

func (source terminalColor) resolve(s *termtheme.Scheme, defaultColor ui.Color) ui.Color {
	switch source.kind {
	case terminalPalette:
		return uikit.Color(s.Color(int(source.index)))
	case terminalRGB:
		return ui.Color{R: uint8(source.rgb >> 16), G: uint8(source.rgb >> 8), B: uint8(source.rgb), A: 255}
	}
	return defaultColor
}

type terminalTextStyle struct {
	background   ui.Color
	boldIsBright bool
}

func terminalSpanColors(span terminalSpan, scheme *termtheme.Scheme, style terminalTextStyle) (ui.Color, ui.Color) {
	foreground := span.Foreground
	if span.Bold && style.boldIsBright && foreground.kind == terminalPalette && foreground.index < 8 {
		foreground.index += 8
	}
	fg := foreground.resolve(scheme, uikit.Color(scheme.Foreground))
	bg := span.Background.resolve(scheme, style.background)
	if span.Bold && scheme.Bold != nil {
		fg = uikit.Color(*scheme.Bold)
	}
	if span.Link != "" && scheme.Link != nil {
		fg = uikit.Color(*scheme.Link)
	}
	if span.Reverse {
		fg, bg = bg, fg
	}
	if span.Dim {
		fg = fg.Alpha(0.5)
	}
	return fg, bg
}

func terminalSpans(line terminalLine, scheme *termtheme.Scheme, style terminalTextStyle, start, end int) []ui.Span {
	spans := make([]ui.Span, 0, len(line))
	at := 0
	for _, run := range line {
		fg, bg := terminalSpanColors(run, scheme, style)
		span := ui.Span{
			Text: run.Text, Color: fg, Underline: run.Underline || run.Link != "",
		}
		if run.Background.kind != terminalDefault || run.Reverse {
			span.Background = bg
		}
		if run.Bold {
			span.Weight = 700
		}
		length := utf8.RuneCountInString(run.Text)
		from, to := max(0, start-at), min(length, end-at)
		spans = appendTerminalSelection(spans, span, from, to, scheme)
		at += length
	}
	return spans
}

func appendTerminalSelection(spans []ui.Span, span ui.Span, from, to int, scheme *termtheme.Scheme) []ui.Span {
	if from >= to {
		return append(spans, span)
	}
	runes := []rune(span.Text)
	if from > 0 {
		before := span
		before.Text = string(runes[:from])
		spans = append(spans, before)
	}
	selected := span
	selected.Text = string(runes[from:to])
	selected.Color = uikit.Color(scheme.SelectionFg)
	selected.Background = uikit.Color(scheme.SelectionBg)
	spans = append(spans, selected)
	if to < len(runes) {
		after := span
		after.Text = string(runes[to:])
		spans = append(spans, after)
	}
	return spans
}

// reconnectHint ends the output of a pane that has no shell, as a shell ends
// its output with a prompt: Enter connects. A live terminal gets the same
// hint fed into it (showReconnectHint).
func reconnectHint(c *ui.Context, session *remoteSession) []terminalLine {
	if !session.awaitingConnect() {
		return nil
	}
	if len(session.transcript) == 0 && len(session.output) == 0 {
		h := session.endpoint
		return []terminalLine{
			{{Text: locales.T("messageSessionRestoredNotConnectedYet")}},
			{{Text: fmt.Sprintf(locales.T("messagePressEnterToConnectTo"), fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port)), Dim: true}},
		}
	}
	return []terminalLine{{{Text: locales.T("messagePressEnterToReconnect"), Dim: true}}}
}

func (a *app) terminalLines(c *ui.Context, session *remoteSession, focused bool, colors uikit.TerminalColors, surface *theme.Theme) {
	h := session.endpoint
	scheme, prefs := a.sessionScheme(session), a.terminal.prefs
	style := terminalTextStyle{background: uikit.Color(colors.ChromeBackground), boldIsBright: prefs.BoldIsBright}
	column := ui.Column(c).FillWidth().MinWidth(0).Selectable().SelectionColor(uikit.Color(scheme.SelectionBg))
	if session.contentWidth > 0 {
		column.Width(max(1, session.contentWidth-2*8)).Shrink(0)
	}
	// Native text selection owns keyboard focus. Sync the pane without moving
	// that focus to the scroll view, which would hide the selection.
	if column.FocusWithin() && a.currentTab().Focused != session {
		a.currentTab().Focused = session
		session.hasNewOutput, session.hasBell = false, false
		session.cursorStarted = time.Time{}
		c.AnimationFrame()
	}
	selected := terminalSelection(column)
	lineView := func(line terminalLine) {
		paragraph := ui.RichText(c).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
		selection := selected[paragraph.ID()]
		spans := terminalSpans(line, scheme, style, selection.Start, selection.End)
		paragraph.Children(func() { ui.RichText(c, spans...) })
	}
	column.Children(func() {
		for _, line := range session.transcript {
			lineView(line)
		}
		for _, line := range session.output {
			lineView(line)
		}
		if hint := reconnectHint(c, session); len(hint) > 0 {
			for _, line := range hint[:len(hint)-1] {
				lineView(line)
			}
			// The last hint line takes the cursor, as a shell prompt does.
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.End).Children(func() {
				paragraph := ui.RichText(c).MinWidth(0).Shrink(1).FixedLineHeight(prefs.LineHeight)
				selection := selected[paragraph.ID()]
				paragraph.Children(func() {
					ui.RichText(c, terminalSpans(hint[len(hint)-1], scheme, style, selection.Start, selection.End)...)
				})
				a.terminalCursor(c, session, focused, " ", surface)
			})
			return
		}
		if session.state != connected {
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.End).Children(func() {
			prompt := terminalLine{
				{Text: h.user + "@" + h.name, Foreground: terminalIndexed(2), Bold: true},
				{Text: ":/srv/app", Foreground: terminalIndexed(4), Bold: true},
				{Text: "# "},
			}
			paragraph := ui.RichText(c).MinWidth(0).Shrink(1).FixedLineHeight(prefs.LineHeight)
			selection := selected[paragraph.ID()]
			paragraph.Children(func() {
				ui.RichText(c, terminalSpans(prompt, scheme, style, selection.Start, selection.End)...)
			})
			a.terminalCursor(c, session, focused, " ", surface)
		})
	})
}

func terminalSelection(scope ui.Element) map[uint64]ui.SelectedText {
	if !scope.FocusWithin() {
		return nil
	}
	parts := scope.SelectedTexts()
	selected := make(map[uint64]ui.SelectedText, len(parts))
	for _, part := range parts {
		selected[part.ID] = part
	}
	return selected
}

type terminalDragViewport struct {
	Width, BodyHeight, ScrollY float32
}

func terminalDragViewportFor(tab *workspaceTab, session *remoteSession) terminalDragViewport {
	surface := theme.Current()
	bodyHeight := session.contentHeight - surface.Size.PaneStatusBar
	if tab.Root.Count() > 1 {
		bodyHeight -= surface.Size.PaneHeader
	}
	return terminalDragViewport{
		Width: session.contentWidth, BodyHeight: bodyHeight,
		ScrollY: min(session.scroll.offset.Y, session.scroll.offset.MaxY),
	}
}

func (a *app) terminalDragContents(c *ui.Context, session *remoteSession, viewport terminalDragViewport, width, height float32, colors uikit.TerminalColors) {
	if a.nativeTerminalDragContents(c, session, viewport, width, height, uikit.Color(colors.ChromeBackground)) {
		return
	}
	prefs, scheme := a.terminal.prefs, a.sessionScheme(session)
	style := terminalTextStyle{background: uikit.Color(colors.ChromeBackground), boldIsBright: prefs.BoldIsBright}
	sourceWidth := viewport.Width
	sourceHeight := viewport.BodyHeight
	scale := min(width/sourceWidth, height/sourceHeight)
	ui.Box(c).Size(width, height).Clip().PassThrough().Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Size(sourceWidth, sourceHeight).
			Scale(scale, scale).TransformOrigin(0, 0).Clip().PassThrough().
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
			TextColor(uikit.Color(colors.Foreground)).Children(func() {
			ui.Column(c).Absolute().Left(8).Top(8 - viewport.ScrollY).
				Width(sourceWidth - 2*8).MinWidth(0).Shrink(0).PassThrough().Children(func() {
				lineView := func(line terminalLine) {
					paragraph := ui.RichText(c).FillWidth().MinWidth(0).
						FixedLineHeight(prefs.LineHeight).Shrink(0).PassThrough()
					paragraph.Children(func() {
						ui.RichText(c, terminalSpans(line, scheme, style, 0, 0)...).PassThrough()
					})
				}
				for _, line := range session.transcript {
					lineView(line)
				}
				for _, line := range session.output {
					lineView(line)
				}
				for _, line := range reconnectHint(c, session) {
					lineView(line)
				}
				if session.state != connected {
					return
				}
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.End).PassThrough().Children(func() {
					h := session.endpoint
					prompt := terminalLine{
						{Text: h.user + "@" + h.name, Foreground: terminalIndexed(2), Bold: true},
						{Text: ":/srv/app", Foreground: terminalIndexed(4), Bold: true},
						{Text: "# "},
					}
					ui.RichText(c).MinWidth(0).Shrink(1).FixedLineHeight(prefs.LineHeight).PassThrough().
						Children(func() {
							ui.RichText(c, terminalSpans(prompt, scheme, style, 0, 0)...).PassThrough()
						})
					cursorHeight := min(prefs.LineHeight, prefs.FontSize+termtheme.CursorHeightPadding)
					ui.Box(c).Size(a.cellWidth, cursorHeight).Shrink(0).Radius(termtheme.CursorRadius).
						Margin(0, 0, termtheme.CursorBottomInset, 0).PassThrough().Children(func() {
						mark := ui.Box(c).Absolute().Left(0).Bottom(0).
							Background(uikit.Color(scheme.Cursor)).PassThrough()
						switch prefs.CursorShape {
						case termtheme.CursorBar:
							mark.Size(termtheme.CursorBarWidth, cursorHeight)
						case termtheme.CursorUnderline:
							mark.Size(a.cellWidth, termtheme.CursorUnderlineSize)
						default:
							mark.Size(a.cellWidth, cursorHeight)
						}
					})
				})
			})
		})
	})
}
