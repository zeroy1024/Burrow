package sshview

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

func (v *View) terminals(c *ui.Context, size ui.Point) {
	t := v.tokens()
	area := ui.Box(c).Key("terminals").Grow(1).MinWidth(0).MinHeight(0).Bind(&v.workArea)
	v.sshAreaSize = size
	area.DrawOver(func(p *ui.Painter, _ ui.Rect) { v.sshAreaScale = p.Scale() })
	tab := v.currentTab()
	if tab == nil {
		if animate := v.deps.AnimateStartupPane; animate != nil {
			animate(c, area, true)
		}
		_, over := ui.DragOver[HostDrag](area)
		source, dropped := ui.Drop[HostDrag](area)
		catalogSource, catalogOver, catalogDropped := v.catalogHostDropTarget(area)
		if catalogOver {
			source, over, dropped = catalogSource, true, catalogDropped
			area.Cursor(ui.CursorGrabbing)
		}
		if over {
			area.DrawOver(func(p *ui.Painter, r ui.Rect) {
				inset := t.Size.PreviewInset
				box := ui.Rect{X: r.X + inset, Y: r.Y + inset, W: max(0, r.W-2*inset), H: max(0, r.H-2*inset)}
				uikit.DrawDropIndicator(p, box, uikit.DropIndicatorProps{
					Background:  uikit.Color(t.Color.Accent.Tint035),
					Border:      uikit.Color(t.Color.Accent.Indicator).Alpha(uikit.DropBorderAlpha),
					Radius:      t.Radius.DropZone,
					BorderWidth: t.Size.FocusRing,
				})
			})
		}
		if dropped {
			hostID := source.HostID
			fromCatalog := catalogDropped
			v.pendingDock = func() {
				v.OpenHost(hostID)
				if current := v.currentTab(); current != nil && current.Focused != nil {
					startPaneReveal(current.Focused)
				}
				if fromCatalog && v.deps.OnCatalogDrop != nil {
					v.deps.OnCatalogDrop()
				}
				if v.drag != nil {
					if current := v.currentTab(); current != nil {
						v.drag.session = current.Focused
					}
					v.drag.phase = dragLanded
				}
			}
		}
		area.Children(func() {
			parts := uikit.EmptyState(c, uikit.EmptyProps{
				Kind:   uikit.EmptyTerminal,
				Icon:   uikit.IconSVG(uikit.IconTerminal),
				Title:  locales.T("messageSelectAHostToStartASession"),
				Detail: locales.T("messageDragAHostFromTheSidebarIntoATerminalPane"),
				Action: locales.T("messageAddHost"),
			})
			parts.Action.OnClick(func() {
				if v.deps.OnAddHost != nil {
					v.deps.OnAddHost()
				}
			})
		})
		return
	}
	minimum := minimumLayoutSize(tab.Root, t)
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
	var panes []panePlacement
	v.terminalCellWidth()
	zoomProgress := v.zoomProgress(c, area, tab)
	area.Children(func() {
		var divider layoutDivider
		if !tab.Maximized && tab.zoomMix == 0 && len(tab.relayout.from) == 0 && !tab.relayout.pending {
			divider = func(n *terminalLayout, parent ui.Rect) ui.Element { return v.terminalDivider(c, n, parent) }
		}
		placeLayout(tab.Root, bounds, t, &panes, divider)
	})
	relayoutProgress := v.paneRelayoutProgress(c, area, tab, panes)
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
				targets[i] = v.terminalPane(c, tab, placement, len(panes))
			}
		}
		for i, placement := range panes {
			if placement.session == focusedSession && !placement.session.closeMaximized {
				targets[i] = v.terminalPane(c, tab, placement, len(panes))
			}
		}
		for i, placement := range panes {
			if placement.session.closeMaximized {
				placement.rect = bounds
				targets[i] = v.terminalPane(c, tab, placement, len(panes))
			}
		}
		// Register after every source has been built, including a source rendered last for focus.
		_, catalogActive, _ := v.catalogHostTransfer()
		if v.drag != nil && v.drag.phase == dragActive || catalogActive {
			for i, placement := range panes {
				if placement.session.closing || slices.Contains(tab.relayout.entering, placement.session) ||
					tab.Maximized && placement.session != tab.Focused {
					continue
				}
				targets[i].Children(func() {
					// Keep the scroll container out of the drag hit chain: MyGo auto-scrolls its ancestors.
					surface := ui.Box(c).Key("pane-drop-surface").Absolute().Top(0).Right(0).Bottom(0).Left(0)
					v.paneDrop(c, surface, placement.session, true)
				})
			}
		}
		draggingInWorkspace := (v.drag != nil && v.drag.phase == dragActive && !v.drag.overTabs) || catalogActive
		previewTarget := v.dockPreview
		if previewTarget != nil {
			v.dockPreviewHeld = *previewTarget
			v.dockPreviewLost = time.Time{}
		} else if draggingInWorkspace && v.dockPreviewHeld.W > 0 {
			areaBounds := v.workArea.Bounds(c)
			insideArea := v.pointer.X >= areaBounds.X && v.pointer.X < areaBounds.X+areaBounds.W &&
				v.pointer.Y >= areaBounds.Y && v.pointer.Y < areaBounds.Y+areaBounds.H
			if insideArea {
				if v.dockPreviewLost.IsZero() {
					v.dockPreviewLost = c.Now()
				}
				const gapHold = 80 * time.Millisecond
				if remaining := gapHold - c.Now().Sub(v.dockPreviewLost); remaining > 0 {
					held := v.dockPreviewHeld
					previewTarget = &held
					c.After(remaining)
				} else {
					v.dockPreviewHeld = ui.Rect{}
				}
			} else {
				v.dockPreviewHeld, v.dockPreviewLost = ui.Rect{}, time.Time{}
			}
		} else {
			v.dockPreviewHeld, v.dockPreviewLost = ui.Rect{}, time.Time{}
		}
		uikit.DockPreview(c, uikit.DockPreviewProps{
			Target:  previewTarget,
			Visible: previewTarget != nil,
			Motion:  v.motion(c),
		})
	})
}

func (v *View) terminalCellWidth() float32 {
	prefs := v.terminalPrefs
	font := ui.Font{Family: strings.Join(prefs.FontFamily, ", "), Size: prefs.FontSize}
	if v.cellWidth == 0 || v.cellFont != font {
		v.cellFont = font
		v.cellWidth, _ = ui.ShapeText("M", font, 0).Size()
	}
	return v.cellWidth
}

func (v *View) terminalPane(c *ui.Context, tab *workspaceTab, placement panePlacement, count int) ui.Element {
	t := v.tokens()
	session, rect := placement.session, placement.rect
	// Keep the wrapper in the split layout while the SDK fades an inert copy.
	pane := ui.Box(c).Key(session).Absolute().Left(rect.X).Top(rect.Y).Size(rect.W, rect.H).
		PassThrough().Bind(&session.frame)
	if session.closing {
		return pane
	}
	// Keep siblings through the zoom transition, then unmount their grids
	// so background output no longer invalidates a fully covered workspace.
	covered := tab.Maximized && tab.zoomMix == 1 && tab.zoomPane == nil && tab.Focused != session
	if covered || slices.Contains(tab.relayout.entering, session) {
		return pane.Hidden(true)
	}
	s := v.sessionScheme(session)
	prefs := v.terminalPrefs
	if session.terminal != nil {
		v.syncSSHTerminal(session)
	}
	multiple := count > 1
	colors := v.terminalViewColors(c, s, session, multiple)
	surface := v.terminalSurface(colors.ChromeBackground)

	h := session.endpoint
	var headerHeight float32
	if multiple {
		headerHeight = surface.Size.PaneHeader
	}
	topPadding, bottomPadding := headerHeight+vt.TopInset(headerHeight, 8), surface.Size.PaneStatusBar+8
	v.paneMotion(c, pane, tab, placement)
	focused := tab.Focused == session
	if animate := v.deps.AnimateStartupPane; animate != nil {
		animate(c, pane, focused)
	}
	_, catalogActive, _ := v.catalogHostTransfer()
	transitioning := pane.Transitioning() || c.Now().Before(tab.layoutUntil)
	dividerMoving := v.resizing != nil && (session.contentWidth != rect.W || session.contentHeight != rect.H)
	animatingBounds := dividerMoving || placement.resizing || session == tab.zoomPane ||
		(tab.workspaceResizedAt.Equal(c.Now()) || pane.Transitioning() || focused && tab.layoutDuration == t.Motion.Duration.Zoom && (tab.layoutPending || transitioning)) && !v.reduceMotion(c)
	// Divider drags reuse the frozen grid, including the rows sampled behind both bars.
	suspendGlass := animatingBounds && !dividerMoving
	layoutMoving := tab.workspaceResizedAt.Equal(c.Now()) || transitioning || animatingBounds
	activeDrag := v.drag != nil && v.drag.phase != dragTabLanding && v.drag.phase != dragPaneLanding
	frozen := !session.revealing && (activeDrag || catalogActive || layoutMoving)
	if session.contentWidth == 0 || !frozen {
		if session.contentWidth != rect.W || session.contentHeight != rect.H {
			session.scroll.FollowEnd()
			session.contentWidth, session.contentHeight = rect.W, rect.H
		}
		if session.terminal == nil && session.desktop == nil {
			grid := vt.NewLayout(rect.W, rect.H, headerHeight, surface.Size.PaneStatusBar, 8, v.cellWidth, prefs.LineHeight)
			session.columns, session.rows = grid.Columns, grid.Rows
		}
	}
	if layoutMoving && v.resizing == nil && !session.revealing {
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
	if !v.reduceMotion(c) {
		exit.Scale = t.Opacity.PaneCloseScale
	}
	exitAnimation := uikit.Tween(t.Motion.Duration.PaneClose)
	paneProps := uikit.PaneProps{
		Key:      "surface",
		Label:    session.paneLabel(),
		Surface:  surface,
		Focused:  focused,
		Multiple: multiple,
		Lifted:   v.lifted(session),
	}
	var paneSurface ui.Element
	pane.Children(func() {
		paneSurface = uikit.Pane(c, paneProps).Fill().Opacity(opacity).
			Transition(ui.ElementTransition{Colors: true, Animation: &exitAnimation, Exit: &exit}).
			OnClick(func() { v.focusSession(tab, session) })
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
	translucent := v.translucencyEnabled() && !c.Preferences().HighContrast
	var card, chrome ui.Element
	paneSurface.Children(func() {
		// Remote desktop surfaces already manage their own tiled GPU textures;
		// skip the redundant pane-sized offscreen .Cache() layer.
		card = uikit.TerminalPaneCard(c, surface.Radius.Pane, colors, !animatingBounds && session.desktop == nil)
		uikit.StylePaneFocus(paneSurface, card, paneProps)
		var output ui.Element
		var overlay func(*ui.Painter, ui.Rect)
		card.Children(func() {
			body := ui.Box(c).Key("terminal-body").Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough()
			if suspendGlass && session.desktop == nil {
				body.Bottom(surface.Size.PaneStatusBar).Clip()
			}
			body.Children(func() {
				if session.desktop != nil {
					v.desktopSurface(c.Key("desktop"), tab, session, headerHeight, surface.Size.PaneStatusBar, rect, frozen)
				} else if session.terminal != nil {
					output, overlay = v.sshTerminalView(c.Key("live-output"), session, headerHeight, surface.Size.PaneStatusBar, 8, background)
					output.Absolute().Left(0).Top(0).Size(session.contentWidth, session.contentHeight)
					if animatingBounds {
						output.Cache()
					}
				} else {
					// Scrollbars decorates this same scroll node without replacing its handle.
					output := ui.Scroll(c.Key("output")).Fill().MinWidth(0).MinHeight(0).
						Bind(&session.focus).Focusable().FocusRing(false).
						TrackScroll(&scroll.Offset).Padding(topPadding, 8, bottomPadding, 8).Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
						TextColor(uikit.Color(colors.Foreground)).SelectionColor(uikit.Color(colors.Selection)).Cache().
						OnClick(func() { v.focusSession(tab, session) })
					if animatingBounds {
						output.Absolute().Top(0).Left(0).Size(session.contentWidth, session.contentHeight)
					}
					if session.focusPending {
						if v.sshSessionFocused(session) {
							output.Focus()
						}
						session.focusPending = false
					}
					output.Children(func() {
						v.terminalLines(c, session, focused, colors, surface)
					})
					// The scrollbar owns the node's input handler, so Enter rides on its hook.
					vt.PaneScrollbar(c, card, output, scroll, locales.T("messageTerminalScrollbar"), surface, func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEnter || ev.Mods != 0 || !session.awaitingConnect() {
							return false
						}
						v.connectSession(session)
						return true
					})
				}
			})
			edge := uikit.ScrollFadeProps{
				Background:  background,
				Translucent: translucent && !suspendGlass,
				Uniform:     true,
			}
			if multiple {
				edge.Height = surface.Size.PaneHeader
				uikit.ScrollFade(c.Key("header-glass"), uikit.EdgeTop, edge)
			}
			edge.Height = surface.Size.PaneStatusBar
			uikit.ScrollFade(c.Key("footer-glass"), uikit.EdgeBottom, edge)
		})
		// Keep the edge materials with the grid so the rounded corners are
		// composited once. Changing a reading or button leaves that cache intact.
		chrome = ui.Box(c).Key("pane-chrome").Absolute().Fill().PassThrough().
			Radius(surface.Radius.Pane).Clip().TextColor(uikit.Color(colors.Foreground))
		chrome.Children(func() {
			var header ui.Element
			if multiple {
				// A shared drag ancestor lets the title and bell keep their own hover targets.
				header = uikit.PaneHeader(c, uikit.HeaderProps{Key: "identity", Density: uikit.DensityCompact, Surface: surface}).Root.
					Absolute().Top(0).Left(0).Padding(0, 0, 0, 14).Label(locales.T("messageDragPane") + h.Name).
					OnClick(func() { v.focusSession(tab, session) })
				v.paneDragHandle(c, header, paneTransfer{tab: tab, session: session})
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
						binding := v.shortcutBinding(fmt.Sprintf("tab.select.%d", number))
						uikit.PaneShortcut(c, uikit.ShortcutDisplay(binding), focused, surface).Hidden(binding == "")
						uikit.Tip(c, uikit.PaneTitle(c, h.Name, appearance, surface), h.Name+" · "+session.loginLabel())
						uikit.PaneLogin(c, session.loginLabel(), appearance, surface)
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
					splitShortcut = uikit.ShortcutDisplay(v.shortcutBinding("pane.split"))
					closeShortcut = uikit.ShortcutDisplay(v.shortcutBinding("tab.close"))
				}
				split := uikit.PaneIconButton(c, locales.T("messageSplit")+h.Name, uikit.IconSVG(uikit.IconSplit), surface, uikit.PaneIconButtonProps{
					Shortcut: splitShortcut,
					Disabled: count >= maxTerminalPanes || session.closing || !canSplit(session.layoutRect, dropRight, t) && !canSplit(session.layoutRect, dropBottom, t),
				}).Absolute().Top(0).Left(0).Size(surface.Size.ControlXs, surface.Size.ControlSm)
				keyboardFocus = split.FocusVisible()
				split.OnClick(func() { v.splitSession(session, stacked) })
				if multiple {
					icon, label := uikit.IconSVG(uikit.IconExpand), locales.T("messageMaximizePane")
					if tab.Maximized {
						icon, label = uikit.IconSVG(uikit.IconRestore), locales.T("messageRestorePane")
					}
					animation := uikit.Anim(c, t.Motion.Duration.Focus, v.motion(c))
					expand := uikit.PaneIconButton(c.Key("pane-zoom"), label+h.Name, icon, surface, uikit.PaneIconButtonProps{
						IconTransition: &ui.ContentTransition{Animation: &animation},
					}).Absolute().Top(0).Left(surface.Size.ControlXs+2).Size(surface.Size.ControlXs, surface.Size.ControlSm)
					keyboardFocus = keyboardFocus || expand.FocusVisible()
					expand.OnClick(func() {
						v.togglePaneZoom(c, tab, session)
					})
					closeBtn := uikit.PaneIconButton(c, locales.T("messageClosePane2")+h.Name, uikit.IconSVG(uikit.IconClose), surface, uikit.PaneIconButtonProps{
						Shortcut: closeShortcut,
					}).Absolute().Top(0).Left(2*(surface.Size.ControlXs+2)).Size(surface.Size.ControlXs, surface.Size.ControlSm)
					keyboardFocus = keyboardFocus || closeBtn.FocusVisible()
					closeBtn.OnClick(func() { v.requestClosePane(tab, session) })
				}
			})
			target := surface.Opacity.Hidden
			showForPane := multiple && (focused || hovered)
			if showForPane || nearActions || keyboardFocus {
				target = 1
			}
			actionVisibility := uikit.StylePaneActions(actions, target, surface)
			if overlay != nil {
				// While the viewport moves or controls cover the grid, keep the
				// original stacking order and the output's own geometry.
				if frozen || session.revealing || paneProps.Lifted || !multiple && actionVisibility > 0 {
					output.Children(func() { ui.Box(c).Absolute().Fill().PassThrough().Draw(overlay) })
				} else {
					paneSurface.DrawOver(func(p *ui.Painter, r ui.Rect) {
						p.Clip(r, surface.Radius.Pane, func() { overlay(p, r) })
					})
				}
			}
			if multiple {
				header.Right(8 + (actionsWidth+10)*actionVisibility)
			}
			uikit.PaneFooter(c, uikit.FooterProps{Key: "status", Surface: surface}).Absolute().Bottom(0).Left(0).Right(0).
				PassThrough().Children(func() {
				v.paneFooterContent(c, session, surface)
			})
		})
	})
	v.paneReveal(c, chrome, session, background)
	if v.lifted(session) {
		chrome.Opacity(0)
		if session.terminal != nil && v.drag.capture == nil && !animatingBounds {
			v.drag.capture = &terminalCapture{terminal: session.terminal, top: headerHeight, bottom: surface.Size.PaneStatusBar}
			card.Effect(v.drag.capture)
		} else {
			card.Opacity(0)
		}
		uikit.StylePanePlaceholder(paneSurface)
	}
	return pane
}

type shellBackgroundKey struct {
	ansi            [16]color.NRGBA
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
	var ansi [16]color.NRGBA
	if scheme != nil {
		ansi = scheme.ANSI
	}
	key := shellBackgroundKey{ansi: ansi, background: colors.Background, ink: colors.Foreground, darken: shade}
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
	for _, ink := range key.ansi {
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

func (v *View) terminalCursor(c *ui.Context, session *remoteSession, focused bool, text string, surface *theme.Theme) {
	prefs, scheme := v.terminalPrefs, v.sessionScheme(session)
	width := v.terminalCellWidth()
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

func (v *View) sessionScheme(session *remoteSession) *termtheme.Scheme {
	if session != nil && session.endpoint.SSH != nil && session.endpoint.SSH.TermScheme != "" {
		return termtheme.Resolve(termtheme.ParseMode(session.endpoint.SSH.TermScheme), v.tokens().IsDark)
	}
	return termtheme.Current()
}

func (v *View) terminalViewColors(c *ui.Context, scheme *termtheme.Scheme, session *remoteSession, protectText bool) uikit.TerminalColors {
	translucent := v.translucencyEnabled()
	colors := uikit.ResolveTerminalColors(scheme, v.terminalPrefs.Background, translucent)
	if live := session.terminal; live != nil && !c.WindowHidden() {
		native, keepBackground := live.view.PaneBackground(c.Now(), protectText, v.reduceMotion(c))
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
		colors.KeepBackground = keepBackground
	} else if protectText {
		colors.KeepBackground = vt.TranscriptNeedsOriginalBackground(session.transcript, scheme) ||
			vt.TranscriptNeedsOriginalBackground(session.output, scheme)
	}
	return colors
}

func (v *View) terminalPreviewColors(session *remoteSession) uikit.TerminalColors {
	translucent := v.translucencyEnabled()
	colors := uikit.ResolveTerminalColors(v.sessionScheme(session), v.terminalPrefs.Background, translucent)
	if live := session.terminal; live != nil {
		native := live.view.PreviewBackground()
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
	}
	return colors
}

// reconnectHint ends the output of a pane that has no shell, as a shell ends
// its output with a prompt: Enter connects. A live terminal gets the same
// hint fed into it (showReconnectHint).
func reconnectHint(session *remoteSession) []vt.TextLine {
	if !session.awaitingConnect() {
		return nil
	}
	if len(session.transcript) == 0 && len(session.output) == 0 {
		return []vt.TextLine{
			{{Text: locales.T("messageSessionRestoredNotConnectedYet")}},
			{{Text: fmt.Sprintf(locales.T("messagePressEnterToConnectTo"), session.loginLabel()), Dim: true}},
		}
	}
	return []vt.TextLine{{{Text: locales.T("messagePressEnterToReconnect"), Dim: true}}}
}

func (v *View) terminalLines(c *ui.Context, session *remoteSession, focused bool, colors uikit.TerminalColors, surface *theme.Theme) {
	h := session.endpoint
	scheme, prefs := v.sessionScheme(session), v.terminalPrefs
	style := vt.TextStyle{Background: uikit.Color(colors.ChromeBackground), BoldIsBright: prefs.BoldIsBright}
	column := ui.Column(c).FillWidth().MinWidth(0).Selectable().SelectionColor(uikit.Color(scheme.SelectionBg))
	if session.contentWidth > 0 {
		column.Width(max(1, session.contentWidth-2*8)).Shrink(0)
	}
	// Native text selection owns keyboard focus. Sync the pane without moving
	// that focus to the scroll view, which would hide the selection.
	if column.FocusWithin() {
		if current := v.currentTab(); current != nil && current.Focused != session {
			current.Focused = session
			session.hasNewOutput, session.hasBell = false, false
			session.cursorStarted = time.Time{}
			c.AnimationFrame()
		}
	}
	selected := vt.Selection(column)
	lineView := func(line vt.TextLine) {
		paragraph := ui.RichText(c).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
		selection := selected[paragraph.ID()]
		spans := vt.Spans(line, scheme, style, selection.Start, selection.End)
		paragraph.Children(func() { ui.RichText(c, spans...) })
	}
	column.Children(func() {
		for _, line := range session.transcript {
			lineView(line)
		}
		for _, line := range session.output {
			lineView(line)
		}
		if hint := reconnectHint(session); len(hint) > 0 {
			for _, line := range hint[:len(hint)-1] {
				lineView(line)
			}
			// The last hint line takes the cursor, as a shell prompt does.
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.End).Children(func() {
				paragraph := ui.RichText(c).MinWidth(0).Shrink(1).FixedLineHeight(prefs.LineHeight)
				selection := selected[paragraph.ID()]
				paragraph.Children(func() {
					ui.RichText(c, vt.Spans(hint[len(hint)-1], scheme, style, selection.Start, selection.End)...)
				})
				v.terminalCursor(c, session, focused, " ", surface)
			})
			return
		}
		if session.state != connected {
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.End).Children(func() {
			prompt := vt.TextLine{
				{Text: h.User + "@" + h.Name, Foreground: vt.IndexedColor(2), Bold: true},
				{Text: ":/srv/app", Foreground: vt.IndexedColor(4), Bold: true},
				{Text: "# "},
			}
			paragraph := ui.RichText(c).MinWidth(0).Shrink(1).FixedLineHeight(prefs.LineHeight)
			selection := selected[paragraph.ID()]
			paragraph.Children(func() {
				ui.RichText(c, vt.Spans(prompt, scheme, style, selection.Start, selection.End)...)
			})
			v.terminalCursor(c, session, focused, " ", surface)
		})
	})
}

type terminalDragViewport struct {
	Width, BodyHeight, TopInset, ScrollY float32
}

func terminalDragViewportFor(tab *workspaceTab, session *remoteSession, surface *theme.Theme) terminalDragViewport {
	var headerHeight float32
	if tab != nil && tab.Root != nil && tab.Root.Count() > 1 {
		headerHeight = surface.Size.PaneHeader
	}
	return terminalDragViewport{
		Width:      session.contentWidth,
		BodyHeight: session.contentHeight - headerHeight - surface.Size.PaneStatusBar,
		TopInset:   vt.TopInset(headerHeight, 8),
		ScrollY:    min(session.scroll.Offset.Y, session.scroll.Offset.MaxY),
	}
}

func (v *View) terminalDragContents(c *ui.Context, session *remoteSession, viewport terminalDragViewport, width, height float32, colors uikit.TerminalColors) {
	if d := session.desktop; d != nil && len(d.tiles.parts) > 0 {
		ui.Box(c).Size(width, height).Clip().PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
			dst := desktopRect(d.size, r.W, r.H, p.Scale(), false, ui.Point{})
			dst.X += r.X
			dst.Y += r.Y
			d.tiles.paint(p, dst)
		})
		return
	}
	if v.nativeTerminalDragContents(c, session, viewport, width, height, uikit.Color(colors.ChromeBackground)) {
		return
	}
	prefs, scheme := v.terminalPrefs, v.sessionScheme(session)
	style := vt.TextStyle{Background: uikit.Color(colors.ChromeBackground), BoldIsBright: prefs.BoldIsBright}
	sourceWidth := viewport.Width
	sourceHeight := viewport.BodyHeight
	scale := min(width/sourceWidth, height/sourceHeight)
	ui.Box(c).Size(width, height).Clip().PassThrough().Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Size(sourceWidth, sourceHeight).
			Scale(scale, scale).TransformOrigin(0, 0).Clip().PassThrough().
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).
			TextColor(uikit.Color(colors.Foreground)).Children(func() {
			ui.Column(c).Absolute().Left(8).Top(viewport.TopInset - viewport.ScrollY).
				Width(sourceWidth - 2*8).MinWidth(0).Shrink(0).PassThrough().Children(func() {
				lineView := func(line vt.TextLine) {
					paragraph := ui.RichText(c).FillWidth().MinWidth(0).
						FixedLineHeight(prefs.LineHeight).Shrink(0).PassThrough()
					paragraph.Children(func() {
						ui.RichText(c, vt.Spans(line, scheme, style, 0, 0)...).PassThrough()
					})
				}
				for _, line := range session.transcript {
					lineView(line)
				}
				for _, line := range session.output {
					lineView(line)
				}
				for _, line := range reconnectHint(session) {
					lineView(line)
				}
				if session.state != connected {
					return
				}
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.End).PassThrough().Children(func() {
					h := session.endpoint
					prompt := vt.TextLine{
						{Text: h.User + "@" + h.Name, Foreground: vt.IndexedColor(2), Bold: true},
						{Text: ":/srv/app", Foreground: vt.IndexedColor(4), Bold: true},
						{Text: "# "},
					}
					ui.RichText(c).MinWidth(0).Shrink(1).FixedLineHeight(prefs.LineHeight).PassThrough().
						Children(func() {
							ui.RichText(c, vt.Spans(prompt, scheme, style, 0, 0)...).PassThrough()
						})
					cursorHeight := min(prefs.LineHeight, prefs.FontSize+termtheme.CursorHeightPadding)
					ui.Box(c).Size(v.cellWidth, cursorHeight).Shrink(0).Radius(termtheme.CursorRadius).
						Margin(0, 0, termtheme.CursorBottomInset, 0).PassThrough().Children(func() {
						mark := ui.Box(c).Absolute().Left(0).Bottom(0).
							Background(uikit.Color(scheme.Cursor)).PassThrough()
						switch prefs.CursorShape {
						case termtheme.CursorBar:
							mark.Size(termtheme.CursorBarWidth, cursorHeight)
						case termtheme.CursorUnderline:
							mark.Size(v.cellWidth, termtheme.CursorUnderlineSize)
						default:
							mark.Size(v.cellWidth, cursorHeight)
						}
					})
				})
			})
		})
	})
}
