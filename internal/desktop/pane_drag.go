package desktop

import (
	"fmt"
	"slices"
	"time"

	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"

	"github.com/egoist/mygo/ui"
)

type paneTransfer struct {
	tab     *workspaceTab
	session *remoteSession
	fromTab bool
}

func paneDropCanSwap(value any) bool {
	source, ok := value.(paneTransfer)
	return ok && !source.fromTab
}

type paneDragKind uint8

const (
	dragPane paneDragKind = iota
	dragTab
	dragHost
)

type paneDragPhase uint8

const (
	dragActive paneDragPhase = iota
	dragReturning
	dragLanded
	dragTabLanding
	dragPaneLanding
)

type paneDragState struct {
	afterCancel        func()
	pressed            bool
	kind               paneDragKind
	phase              paneDragPhase
	session            *remoteSession
	originTab          *workspaceTab
	origin, returnRect ui.Rect
	grab               ui.Point
	detached           bool
	order              []*workspaceTab
	returnStarted      time.Time
	overTabs           bool
	tabRect, paneRect  ui.Rect
	landingTab         *workspaceTab
	morphSeed          bool
	viewport           terminalDragViewport
}

const paneTabSlotMotion = "pane-tab-slot"

// MyGo has no public value-drag cancellation API. Keep its pressed source
// mounted until release, reject the drop, then run one requested action.
func (a *app) deferWorkspaceDragAction(action func()) bool {
	if d := a.drag; d != nil && d.kind != dragHost && (d.phase == dragActive || d.pressed) {
		if d.afterCancel == nil {
			d.afterCancel = action
		}
		d.phase = dragActive
		return true
	}
	if d := a.files.drag; d != nil {
		if d.afterCancel == nil {
			d.afterCancel = action
		}
		return true
	}
	return false
}

func (a *app) paneDragHandle(c *ui.Context, source ui.Element, transfer paneTransfer) {
	if a.activeSection() != sectionSSH {
		return
	}
	t := theme.Current()
	// A grouped multi-pane tab is not dragged from the tab strip (drag
	// individual panes by their headers).
	if transfer.session.closing || transfer.fromTab && transfer.tab.Root.Count() > 1 {
		return
	}
	if d := a.drag; d != nil && d.phase == dragActive && transfer.fromTab &&
		d.kind == dragTab && d.originTab == transfer.tab {
		transfer.session = d.session
	}
	if d := a.drag; d != nil &&
		(d.kind == dragTab && transfer.fromTab && d.originTab == transfer.tab ||
			d.kind == dragPane && !transfer.fromTab && d.session == transfer.session) {
		d.pressed = source.Pressed()
	}
	// MyGo fixes its native threshold at 4 DIPs; it exposes no hold-delay option.
	source.Drag(transfer).Cursor(ui.CursorDefault).FocusRing(false)
	if transfer.fromTab {
		source.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			if source.Valid() && transfer.tab == a.currentTab() {
				a.terminalCapture.tabHandle, a.terminalCapture.tabSource = source.Bounds(), transfer.session
			}
		})
	} else {
		source.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				a.captureTerminalPress(transfer.session, false)
			}
			if ev.Kind == ui.InputPointerUp && ev.Button == 0 && a.drag == nil {
				a.clearTerminalPreviews()
			}
			return false
		})
	}
	if capture := &a.terminalCapture; capture.pressed && capture.session == transfer.session && capture.fromTab == transfer.fromTab {
		source.Bind(&capture.handle)
		capture.bound = true
	}
	if !source.Dragging() {
		return
	}
	source.Cursor(ui.CursorGrabbing)
	a.dragSeen = true
	if a.drag != nil {
		if a.drag.phase == dragActive {
			return
		}
		a.drag = nil
	}
	r := transfer.session.frame.Bounds(c)
	kind := dragPane
	if transfer.fromTab {
		kind, r = dragTab, transfer.tab.frame.Bounds(c)
	}
	d := &paneDragState{
		kind: kind, session: transfer.session, originTab: transfer.tab, origin: r,
		grab: ui.Point{X: a.pointer.X - r.X, Y: a.pointer.Y - r.Y}, order: []*workspaceTab{},
		morphSeed: kind == dragPane || kind == dragTab,
		viewport:  terminalDragViewportFor(transfer.tab, transfer.session),
	}
	if transfer.fromTab {
		d.order = slices.Clone(a.tabs.Items)
		bar := a.tabScroll.Bounds(c)
		d.grab = ui.Point{X: a.tabPress.X + bar.X - r.X, Y: a.tabPress.Y + bar.Y - r.Y}
		d.detached = a.pointer.Y > bar.Y+bar.H+t.C.Desktop.TabDetachDistance
		d.tabRect = r
	}
	a.drag = d
	a.terminalCapture.pressed = false
}

func (a *app) tabStripTarget(c *ui.Context, parts uikit.TabsResult) {
	if a.activeSection() != sectionSSH {
		return
	}
	strip := parts.Root
	t := theme.Current()
	if a.drag != nil && a.drag.afterCancel != nil {
		return
	}
	source, over := ui.DragOver[paneTransfer](strip)
	dropped, released := ui.Drop[paneTransfer](strip)
	if released {
		source = dropped
	}
	canExtract := (over || released) && !source.fromTab && source.tab != nil && source.session != nil && source.tab.canSeparateSessions()
	paneWidth := float32(0)
	if canExtract {
		paneWidth = uikit.SessionTabWidth(a.paneTabProps(c, source.session))
	}
	index, slotX := a.paneTabInsertion(c, parts, paneWidth)
	if !over && !released {
		return
	}
	d := a.drag
	if source.fromTab && (d == nil || d.kind != dragTab || d.detached || d.phase != dragActive) {
		return
	}
	if !source.fromTab && !canExtract {
		strip.Cursor(ui.CursorNotAllowed)
		return
	}
	r := parts.Scroller.Bounds()
	var delta float32
	zone := t.C.DropIndicator.AutoScrollZone
	step := t.C.DropIndicator.AutoScrollMax * float32(t.C.Desktop.FrameInterval.Seconds())
	if over && a.pointer.X < r.X+zone {
		depth := min(1, (r.X+zone-a.pointer.X)/zone)
		delta = -step * depth * depth
	}
	if over && a.pointer.X > r.X+r.W-zone {
		depth := min(1, (a.pointer.X-(r.X+r.W-zone))/zone)
		delta = step * depth * depth
	}
	if delta != 0 {
		next := min(max(a.tabScroll.X+delta, 0), a.tabScroll.MaxX)
		if next != a.tabScroll.X {
			a.tabScroll.X = next
			c.After(t.C.Desktop.FrameInterval)
		}
	}
	if !source.fromTab {
		if d == nil || d.phase != dragActive {
			origin := source.session.frame.Bounds(c)
			d = &paneDragState{kind: dragPane, session: source.session, originTab: source.tab, origin: origin,
				grab: ui.Point{X: t.C.DragGhost.Width / 2, Y: t.C.Desktop.DragGrabY}, morphSeed: true,
				paneRect: ui.Rect{X: origin.X, Y: origin.Y, W: t.C.DragGhost.Width, H: t.C.DragGhost.Height},
				viewport: terminalDragViewportFor(source.tab, source.session)}
			a.drag = d
		}
		d.overTabs = true
		d.tabRect = ui.Rect{X: slotX,
			Y: r.Y + (r.H-t.C.Tab.Height)/2, W: paneWidth, H: t.C.Tab.Height}
		strip.Cursor(ui.CursorGrabbing)
		if released {
			a.pendingDock = func() {
				tab := a.detachPaneToTab(source.tab, source.session, index, a.workArea.Bounds(c))
				if tab == nil {
					return
				}
				// The inserted real tab now owns the space; do not retain a
				// second animated tail after the model has been committed.
				parts.Row.Jump(paneTabSlotMotion, 0)
				startPaneReveal(source.session)
				d.phase, d.landingTab = dragTabLanding, tab
			}
		}
		return
	}

	// Reconstruct the slots from their widths, independent of position animations.
	from := slices.Index(a.tabs.Items, d.originTab)
	if from < 0 {
		return
	}
	to := from
	center := a.pointer.X - d.grab.X + d.origin.W/2
	x := r.X - a.tabScroll.X
	for i, tab := range a.tabs.Items {
		width := tab.frame.Bounds(c).W
		if i < from && center < x+width/2 {
			to = min(to, i)
		}
		if i > from && center > x+width/2 {
			to = max(to, i)
		}
		x += width + t.C.Titlebar.TabsGap
	}
	if to != from {
		a.tabs.Move(from, to)
		c.AnimationFrame()
	}
	if released {
		d.phase, d.returnStarted = dragReturning, c.Now()
		d.returnRect = a.tabSlot(c, d.originTab)
	}
}

func (a *app) paneTabInsertion(c *ui.Context, parts uikit.TabsResult, width float32) (int, float32) {
	t := theme.Current()
	index, x := len(a.tabs.Items), parts.Scroller.Bounds().X-a.tabScroll.X
	slotX, total := x, float32(0)
	for i, tab := range a.tabs.Items {
		w := tab.frame.Bounds(c).W
		if index == len(a.tabs.Items) && a.pointer.X < x+w/2 {
			index, slotX = i, x
		}
		x += w + t.C.Titlebar.TabsGap
		if i > 0 {
			total += t.C.Titlebar.TabsGap
		}
		total += w
	}
	if index == len(a.tabs.Items) {
		slotX = x
	}
	space := float32(0)
	if width > 0 {
		space = width + t.C.Titlebar.TabsGap
		for i, tab := range a.tabs.Items {
			if i >= index {
				c.Resolve(tab.frame).Left(space)
			}
		}
	}
	// Keep the scroll range while the same spring restores the neighbours.
	// Removing it immediately would clamp scrollX and visibly jump the strip.
	animation := a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.C.ReorderMotion.TabDisplace)})
	gap := parts.Row.AnimateTo(paneTabSlotMotion, space, animation)
	if space > 0 || !parts.Row.Settled(paneTabSlotMotion) {
		parts.Row.Width(total + max(0, gap)).Shrink(0)
	}
	return index, slotX
}

func (a *app) tabSlot(c *ui.Context, tab *workspaceTab) ui.Rect {
	if tab == nil {
		return ui.Rect{}
	}
	index := slices.Index(a.tabs.Items, tab)
	if index < 0 {
		return ui.Rect{}
	}
	t := theme.Current()
	r := tab.frame.Bounds(c)
	r.X = a.tabScroll.Bounds(c).X - a.tabScroll.X
	for _, before := range a.tabs.Items[:index] {
		r.X += before.frame.Bounds(c).W + t.C.Titlebar.TabsGap
	}
	return r
}

func (a *app) lifted(session *remoteSession) bool {
	d := a.drag
	return d != nil && (d.phase == dragActive || d.phase == dragReturning) && d.session == session &&
		d.kind != dragHost && (d.kind == dragPane || d.detached)
}

func (a *app) finishWorkspaceDrag(c *ui.Context) {
	d := a.drag
	if d == nil || d.phase != dragActive {
		return
	}
	if d.afterCancel != nil {
		if d.pressed {
			return
		}
		if d.kind == dragTab {
			a.tabs.RestoreOrder(d.order)
		}
		a.drag = nil
		a.clearTerminalPreviews()
		d.afterCancel()
		c.AnimationFrame()
		return
	}
	if a.dragSeen {
		return
	}
	if d.kind == dragTab {
		a.tabs.RestoreOrder(d.order)
		d.detached = false
	}
	d.overTabs = false
	d.phase, d.returnStarted, d.returnRect = dragReturning, c.Now(), d.origin
	switch d.kind {
	case dragTab:
		d.returnRect = a.tabSlot(c, d.originTab)
	case dragPane:
		d.returnRect = d.session.frame.Bounds(c)
	}
	c.AnimationFrame()
}

func (a *app) dragPreview(c *ui.Context) {
	d := a.drag
	if d == nil || d.phase == dragLanded {
		return
	}
	if d.kind == dragPane || d.kind == dragTab {
		a.paneTabDragPreview(c, d)
		return
	}
	t := theme.Current()
	p := t.C.DragGhost
	r := ui.Rect{W: p.Width, H: p.Height}
	grab := ui.Point{X: min(d.grab.X, r.W/2), Y: t.C.Desktop.DragGrabY}
	r.X, r.Y = a.pointer.X-grab.X, a.pointer.Y-grab.Y
	animation := ui.Animation{Duration: t.C.Desktop.InstantDuration}
	visible := float32(1)
	fadeDuration := t.C.ReorderMotion.Cancel.Duration
	if (d.phase == dragReturning || d.phase == dragPaneLanding) && d.returnStarted.IsZero() {
		d.returnStarted = c.Now()
	}
	if d.phase == dragReturning {
		r.X, r.Y = d.returnRect.X, d.returnRect.Y
		animation = a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.C.ReorderMotion.Cancel)})
		visible = 0
	} else if d.phase == dragPaneLanding {
		r = paneGhostLandingRect(d.returnRect, p.Width, p.Height, t.Space.N8)
		animation = a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.C.ReorderMotion.PaneDrop)})
		visible = 0
		fadeDuration = t.C.ReorderMotion.PaneDrop.Duration
	}
	// Return the compact preview to its source without stretching it into a pane.
	ghost := uikit.DragGhost(c, uikit.DragGhostProps{Key: d, Rect: r, Radius: p.Radius, Animation: animation})
	uikit.StyleDragGhost(ghost, visible, fadeDuration)
	ghost.Children(func() {
		a.paneDragPreview(c, d.session)
	})
}

func paneGhostLandingRect(slot ui.Rect, width, height, topInset float32) ui.Rect {
	if slot.W <= 0 || slot.H <= 0 {
		return ui.Rect{X: slot.X, Y: slot.Y, W: width, H: height}
	}
	return ui.Rect{
		X: slot.X + max(0, (slot.W-width)/2),
		Y: slot.Y + min(topInset, max(0, (slot.H-height)/2)),
		W: width,
		H: height,
	}
}

func (a *app) paneTabProps(c *ui.Context, session *remoteSession) uikit.SessionTabProps {
	return uikit.SessionTabProps{
		Key: session.id, Title: session.endpoint.name, Selected: true,
		State: connectionIndicatorState(session.state), CloseIcon: closeIcon,
		ReduceMotion: a.reduceMotion(c),
	}
}

func (a *app) paneTabDragPreview(c *ui.Context, d *paneDragState) {
	t := theme.Current()
	p := t.C.DragGhost
	targetKnown := true
	if d.phase == dragTabLanding {
		targetKnown = false
		if slices.Index(a.tabs.Items, d.landingTab) < 0 {
			a.drag = nil
			return
		}
		// The newly inserted tab gets its first committed bounds after layout.
		// Until then retain the real insertion slot shown during the drag.
		if rect := d.landingTab.frame.Bounds(c); rect.W > 0 && rect.H > 0 {
			d.tabRect, targetKnown = rect, true
		}
	}
	if (d.phase == dragReturning || d.phase == dragPaneLanding) && d.returnStarted.IsZero() {
		d.returnStarted = c.Now()
	}
	pane := ui.Rect{W: p.Width, H: p.Height}
	switch d.phase {
	case dragActive:
		pane.X, pane.Y = a.pointer.X-min(d.grab.X, p.Width/2), a.pointer.Y-t.C.Desktop.DragGrabY
		d.paneRect = pane
	case dragReturning:
		if d.kind == dragPane {
			pane = paneGhostLandingRect(d.returnRect, p.Width, p.Height, t.Space.N8)
		} else {
			pane = d.paneRect
		}
	case dragPaneLanding:
		pane = paneGhostLandingRect(d.returnRect, p.Width, p.Height, t.Space.N8)
	case dragTabLanding:
		pane = d.paneRect
	}
	var tabTarget bool
	switch {
	case d.phase == dragTabLanding:
		tabTarget = true
	case d.phase == dragPaneLanding:
		tabTarget = false
	case d.phase == dragReturning:
		tabTarget = d.kind == dragTab
	case d.kind == dragTab:
		tabTarget = !d.detached
	default:
		tabTarget = d.overTabs
	}
	tabProps := a.paneTabProps(c, d.session)
	if d.kind == dragTab && d.originTab != nil && d.originTab.Root != nil && d.originTab.Root.Count() > 1 {
		tabProps.Extra = d.originTab.Root.Count() - 1
	}
	tab := d.tabRect
	switch d.phase {
	case dragActive:
		if d.kind == dragTab {
			tab = ui.Rect{X: a.pointer.X - d.grab.X, Y: a.pointer.Y - d.grab.Y, W: d.origin.W, H: d.origin.H}
			d.tabRect = tab
		} else {
			width := uikit.SessionTabWidth(tabProps)
			// Hovering changes only the shape held at the pointer. Insertion and
			// neighbour movement begin on release, as for a tab dragged into Shell.
			tab = ui.Rect{X: a.pointer.X - min(d.grab.X, width/2),
				Y: a.pointer.Y - min(d.grab.Y, t.C.Tab.Height/2), W: width, H: t.C.Tab.Height}
		}
	case dragReturning:
		if d.kind == dragTab {
			tab = d.returnRect
		}
	}
	seed := d.morphSeed
	if seed {
		// A fast native drop can arrive before the first drag preview frame.
		// Seed the initial shape once so it still morphs instead of popping in.
		if d.kind == dragPane {
			tabTarget = false
		} else {
			tabTarget = !d.detached
		}
		d.morphSeed = false
		c.AnimationFrame()
	}
	startRect := d.paneRect
	if d.kind == dragTab && d.phase == dragReturning {
		startRect = d.tabRect
	}
	ghost := uikit.DragMorphGhost(c, uikit.DragMorphGhostProps{
		Key: d, PaneRect: pane, TabRect: tab, StartRect: startRect, Tab: tabTarget,
		Settling: d.phase != dragActive,
		Drop:     d.phase == dragTabLanding || d.phase == dragPaneLanding,
		Motion:   uikit.MotionOverride(a.reduceMotion(c)),
	}, func() {
		colors := a.terminalPreviewColors(c, d.session)
		background := colors.ChromeBackground
		surface := terminalSurface(background)
		uikit.DragPaneGhost(c, background, surface).Children(func() {
			uikit.DragPaneHeader(c, surface).Children(func() {
				uikit.StatusDot(c, connectionIndicatorState(d.session.state), uikit.StatusDotProps{
					Motion: uikit.MotionOverride(a.reduceMotion(c)),
				}).PassThrough()
				uikit.DragPaneTitle(c, d.session.endpoint.name, surface)
			})
			width := p.Width - p.PaddingLeft - p.PaddingRight
			height := p.Height - 2*p.PaddingY - p.HeaderHeight - t.Space.N8
			if d.viewport.Width > 0 && d.viewport.BodyHeight > 0 {
				a.terminalDragContents(c, d.session, d.viewport, width, height, colors)
			} else {
				uikit.DragSkeleton(c, surface)
			}
		})
	}, func() {
		uikit.SessionTabPreview(c, tabProps).FillWidth()
	})
	visible := float32(1)
	fadeDuration := t.C.ReorderMotion.Cancel.Duration
	switch d.phase {
	case dragReturning:
		// Keep a tab solid while flying back to its slot (the real tab stays hidden until settled).
		if d.kind == dragPane {
			visible = 0
		}
	case dragPaneLanding:
		visible = 0
		fadeDuration = t.C.ReorderMotion.PaneDrop.Duration
	}
	uikit.StyleDragGhost(ghost, visible, fadeDuration)
	if d.phase != dragActive && !seed && targetKnown && uikit.DragMorphSettled(ghost) {
		if d.phase == dragReturning && d.kind == dragPane && !a.reduceMotion(c) {
			d.session.splitFadeStarted = c.Now()
		}
		d.phase = dragLanded
		c.AnimationFrame()
	}
}

func (a *app) paneDragPreview(c *ui.Context, session *remoteSession) {
	background := a.terminalPreviewColors(c, session).ChromeBackground
	surface := terminalSurface(background)
	// PassThrough is per element in MyGo; every preview descendant must opt out of hit testing.
	uikit.DragPaneGhost(c, background, surface).Children(func() {
		uikit.DragPaneHeader(c, surface).Children(func() {
			uikit.ConnectionDot(c, connectionIndicatorState(session.state), surface.C.Tab.DotSize)
			uikit.DragPaneTitle(c, session.endpoint.name, surface)
		})
		uikit.DragSkeleton(c, surface)
	})
}

func (a *app) paneDrop(c *ui.Context, pane ui.Element, target *remoteSession, catalog bool) {
	if a.drag != nil && a.drag.afterCancel != nil {
		return
	}
	t := theme.Current()
	payload, over := ui.DragOver[any](pane)
	value, dropped := ui.Drop[any](pane)
	if dropped {
		payload = value
	}
	var source hostDrag
	var catalogOver, catalogDropped bool
	if catalog {
		source, catalogOver, catalogDropped = a.catalogPaneDropTarget(c, target)
		if catalogOver {
			payload, over, dropped = source, true, catalogDropped
		}
	}
	if !over && !dropped {
		return
	}
	tab := a.currentTab()
	x, y, _ := pane.PointerPosition()
	edgeOnly := tab.Root.Count() == 1 || !paneDropCanSwap(payload)
	zone := zoneAt(x, y, pane.Bounds().W, pane.Bounds().H, edgeOnly)
	plan, valid := a.planPaneDrop(c, target, payload, zone)
	if !valid {
		pane.Cursor(ui.CursorNotAllowed)
		return
	}
	pane.Cursor(ui.CursorGrabbing)
	if over {
		// Anchor the drop indicator to the currently visible target card so it
		// never bleeds over neighbouring panes that have not retracted yet.
		r := target.layoutRect
		inset := t.C.Desktop.PreviewInset
		r.X, r.Y, r.W, r.H = r.X+inset, r.Y+inset, r.W-2*inset, r.H-2*inset
		switch plan.zone {
		case dropLeft:
			r.W = (r.W - t.C.Pane.Gap) / 2
		case dropRight:
			r.W = (r.W - t.C.Pane.Gap) / 2
			r.X += r.W + t.C.Pane.Gap
		case dropTop:
			r.H = (r.H - t.C.Pane.Gap) / 2
		case dropBottom:
			r.H = (r.H - t.C.Pane.Gap) / 2
			r.Y += r.H + t.C.Pane.Gap
		}
		a.dockPreview = &r
	}
	if dropped {
		workArea := a.workArea.Bounds(c)
		a.pendingDock = func() {
			a.dockSession(tab, target, payload, plan, workArea)
			if catalogDropped {
				if d := a.page().catalogDrag; d != nil {
					d.externalDrop = true
				}
			}
		}
	}
}

// Catalog drags use Draggable rather than Drag, so their own preview and
// edge scrolling remain in control while the same hosts can dock in a pane.
func (a *app) catalogHostDropTarget(element ui.Element) (hostDrag, bool, bool) {
	source, active, released := a.catalogHostTransfer()
	if !active {
		return source, false, false
	}
	r := element.Bounds()
	inside := a.pointer.X >= r.X && a.pointer.X < r.X+r.W &&
		a.pointer.Y >= r.Y && a.pointer.Y < r.Y+r.H
	return source, inside, inside && released
}

func (a *app) catalogPaneDropTarget(c *ui.Context, target *remoteSession) (hostDrag, bool, bool) {
	source, active, released := a.catalogHostTransfer()
	if !active {
		return source, false, false
	}
	tab := a.currentTab()
	if tab == nil {
		return source, false, false
	}
	sessions := tab.Root.Sessions()
	if focused := slices.Index(sessions, tab.Focused); focused >= 0 {
		sessions = slices.Delete(sessions, focused, focused+1)
		sessions = append(sessions, tab.Focused)
	}
	// The focused wrapper paints last. Select one target in reverse paint
	// order, using persistent wrappers rather than newly created drop shields.
	for i := len(sessions) - 1; i >= 0; i-- {
		candidate := sessions[i]
		if tab.Maximized && candidate != tab.Focused {
			continue
		}
		r := candidate.frame.Bounds(c)
		insideX := a.pointer.X >= r.X && a.pointer.X < r.X+r.W
		insideY := a.pointer.Y >= r.Y && a.pointer.Y < r.Y+r.H
		if !insideX || !insideY {
			continue
		}
		selected := candidate == target
		return source, selected, selected && released
	}
	return source, false, false
}

type paneDropPlan struct {
	zone      dropZone
	target    ui.Rect
	remaining *terminalLayout
}

func (a *app) planPaneDrop(c *ui.Context, target *remoteSession, value any, zone dropZone) (paneDropPlan, bool) {
	tab := a.currentTab()
	plan := paneDropPlan{zone: zone, target: target.layoutRect}
	if target.closing {
		return plan, false
	}
	var local *remoteSession
	switch source := value.(type) {
	case paneTransfer:
		if source.session == target || source.session.closing {
			return plan, false
		}
		if source.fromTab && (source.tab.Root != nil && source.tab.Root.Count() > 1 || a.drag != nil && !a.drag.detached) {
			return plan, false
		}
		if source.tab == tab {
			local = source.session
		}
	case hostDrag:
	default:
		return plan, false
	}
	if zone == dropCenter {
		return plan, paneDropCanSwap(value)
	}
	if local != nil {
		area, minimum := a.workArea.Bounds(c), minimumLayoutSize(tab.Root)
		canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
		remaining := copyLayoutAt(tab.Root, canvas).Remove(local)
		panes, splits := []panePlacement{}, []splitPlacement{}
		placeLayout(remaining, canvas, &panes, &splits)
		for _, pane := range panes {
			if pane.session == target {
				plan.target = pane.rect
				break
			}
		}
		plan.remaining = remaining
	}
	if !canSplit(plan.target, zone) {
		// Header and sidebar drops must preserve every destination session.
		// Only an existing Shell pane may fall back to swapping positions.
		return paneDropPlan{zone: dropCenter, target: target.layoutRect}, paneDropCanSwap(value)
	}
	if local != nil && sameLocalDropLayout(plan.remaining, target, local, zone, a.workArea.Bounds(c)) {
		return plan, false
	}
	return plan, local != nil || tab.Root.Count() < maxTerminalPanes
}

func sameLocalDropLayout(remaining *terminalLayout, target, local *remoteSession, zone dropZone, area ui.Rect) bool {
	if remaining == nil || local.layoutRect.W <= 0 || target.layoutRect.W <= 0 {
		return false
	}
	minimum := minimumLayoutSize(remaining)
	canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
	simulated := copyLayoutAt(remaining, canvas)
	node := simulated.Find(target)
	if node == nil {
		return false
	}
	node.Insert(local, zone)
	panes, splits := []panePlacement{}, []splitPlacement{}
	minAfter := minimumLayoutSize(simulated)
	placeLayout(simulated, ui.Rect{W: max(area.W, minAfter.X), H: max(area.H, minAfter.Y)}, &panes, &splits)
	closeRect := func(a, b ui.Rect) bool {
		diff := func(x, y float32) float32 {
			if x > y {
				return x - y
			}
			return y - x
		}
		return diff(a.X, b.X) < 1 && diff(a.Y, b.Y) < 1 && diff(a.W, b.W) < 1 && diff(a.H, b.H) < 1
	}
	var gotLocal, gotTarget ui.Rect
	for _, pane := range panes {
		if pane.session == local {
			gotLocal = pane.rect
		} else if pane.session == target {
			gotTarget = pane.rect
		}
	}
	return closeRect(gotLocal, local.layoutRect) && closeRect(gotTarget, target.layoutRect)
}

func (a *app) dockSession(tab *workspaceTab, target *remoteSession, value any, plan paneDropPlan, workArea ...ui.Rect) {
	if tab == nil || target == nil || tab.Root == nil {
		return
	}
	t := theme.Current()
	zone := plan.zone
	var session *remoteSession
	var localSwap bool
	switch source := value.(type) {
	case hostDrag:
		if int(source.id) < 0 || int(source.id) >= len(a.hosts) {
			return
		}
		targetNode := tab.Root.Find(target)
		if targetNode == nil {
			return
		}
		session = a.newDisconnectedSession(source.id, a.hosts[source.id], false, nil)
		targetNode.Insert(session, zone)
		a.startSSHSession(session, false)
	case paneTransfer:
		session = source.session
		if session == nil || source.tab == nil {
			return
		}
		if zone == dropCenter && !source.fromTab {
			srcNode := source.tab.Root.Find(session)
			dstNode := tab.Root.Find(target)
			if srcNode == nil || dstNode == nil {
				return
			}
			srcNode.Session, dstNode.Session = target, session
			localSwap = source.tab == tab
			if source.tab != tab && source.tab.Focused == session {
				source.tab.Focused = target
			}
		} else {
			if source.tab == tab {
				if plan.remaining == nil || plan.remaining.Find(target) == nil {
					return
				}
				tab.Root = plan.remaining
			} else {
				if source.tab.Root.Find(session) == nil || tab.Root.Find(target) == nil {
					return
				}
				source.tab.Root = source.tab.Root.Remove(session)
				if source.tab.Root == nil {
					if index := slices.Index(a.tabs.Items, source.tab); index >= 0 {
						a.tabs.Remove(index)
					}
					if active := slices.Index(a.tabs.Items, tab); active >= 0 {
						a.tabs.Active = active
					}
				} else if source.tab.Focused == session {
					source.tab.Focused = source.tab.Root.FirstSession()
				}
			}
			targetNode := tab.Root.Find(target)
			if targetNode == nil {
				return
			}
			targetNode.Insert(session, zone)
		}
	default:
		return
	}
	if localSwap || (tab.Focused != target && tab.Focused == session) || tab.Root.Count() > 1 {
		// Keep the retracting or swapped target visible with focus during the
		// relayout, then finishPaneRelayout transfers focus to the landed session.
		a.focusSession(tab, target)
	}
	a.setPaneZoom(tab, false)
	a.startPaneRelayout(tab, session)
	a.markPaneLayout(tab, t.C.ReorderMotion.PaneDrop.Duration)
	if !tab.relayout.pending {
		a.focusSession(tab, session)
		startPaneReveal(session)
	}
	if a.drag != nil {
		a.drag.session = session
		a.drag.overTabs = false
		a.drag.landingTab = tab
		a.drag.returnStarted = time.Time{}
		var area ui.Rect
		if len(workArea) > 0 {
			area = workArea[0]
		}
		if area.W > 0 && area.H > 0 {
			minimum := minimumLayoutSize(tab.Root)
			canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
			panes, splits := []panePlacement{}, []splitPlacement{}
			placeLayout(tab.Root, canvas, &panes, &splits)
			for _, pane := range panes {
				if pane.session == session {
					landed := pane.rect
					landed.X += area.X
					landed.Y += area.Y
					a.drag.returnRect = landed
					a.drag.phase = dragPaneLanding
					return
				}
			}
		}
		a.drag.phase = dragLanded
	}
}

func (a *app) paneSizeLabel(session *remoteSession) string {
	return fmt.Sprintf("%d × %d", session.columns, session.rows)
}
