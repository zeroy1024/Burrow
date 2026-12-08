package desktop

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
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
		d.detached = a.pointer.Y > bar.Y+bar.H+t.Size.TabDetachDistance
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
	zone := t.Motion.Drag.AutoScrollZone
	step := t.Motion.Drag.AutoScrollMax * float32(t.Motion.Duration.FrameInterval.Seconds())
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
			c.After(t.Motion.Duration.FrameInterval)
		}
	}
	if !source.fromTab {
		if d == nil || d.phase != dragActive {
			origin := source.session.frame.Bounds(c)
			d = &paneDragState{kind: dragPane, session: source.session, originTab: source.tab, origin: origin,
				grab: ui.Point{X: t.Size.DragPreviewWidth / 2, Y: t.Size.DragGrabY}, morphSeed: true,
				paneRect: ui.Rect{X: origin.X, Y: origin.Y, W: t.Size.DragPreviewWidth, H: t.Size.DragPreviewHeight},
				viewport: terminalDragViewportFor(source.tab, source.session)}
			a.drag = d
		}
		d.overTabs = true
		d.tabRect = ui.Rect{X: slotX,
			Y: r.Y + (r.H-t.Size.Control)/2, W: paneWidth, H: t.Size.Control}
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
		x += width + 2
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
		x += w + 2
		if i > 0 {
			total += 2
		}
		total += w
	}
	if index == len(a.tabs.Items) {
		slotX = x
	}
	space := float32(0)
	if width > 0 {
		space = width + 2
		for i, tab := range a.tabs.Items {
			if i >= index {
				c.Resolve(tab.frame).Left(space)
			}
		}
	}
	// Keep the scroll range while the same spring restores the neighbours.
	// Removing it immediately would clamp scrollX and visibly jump the strip.
	animation := a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)})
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
	r := tab.frame.Bounds(c)
	r.X = a.tabScroll.Bounds(c).X - a.tabScroll.X
	for _, before := range a.tabs.Items[:index] {
		r.X += before.frame.Bounds(c).W + 2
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

	r := ui.Rect{W: t.Size.DragPreviewWidth, H: t.Size.DragPreviewHeight}
	grab := ui.Point{X: min(d.grab.X, r.W/2), Y: t.Size.DragGrabY}
	r.X, r.Y = a.pointer.X-grab.X, a.pointer.Y-grab.Y
	animation := ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	visible := float32(1)
	fadeDuration := t.Motion.Spring.Smooth.Duration
	if (d.phase == dragReturning || d.phase == dragPaneLanding) && d.returnStarted.IsZero() {
		d.returnStarted = c.Now()
	}
	if d.phase == dragReturning {
		r.X, r.Y = d.returnRect.X, d.returnRect.Y
		animation = a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
		visible = 0
	} else if d.phase == dragPaneLanding {
		r = paneGhostLandingRect(d.returnRect, t.Size.DragPreviewWidth, t.Size.DragPreviewHeight, 8)
		animation = a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Drop)})
		visible = 0
		fadeDuration = t.Motion.Spring.Drop.Duration
	}
	// Return the compact preview to its source without stretching it into a pane.
	ghost := uikit.DragGhost(c, uikit.DragGhostProps{Key: d, Rect: r, Radius: t.Radius.DropZone, Animation: animation})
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
	pane := ui.Rect{W: t.Size.DragPreviewWidth, H: t.Size.DragPreviewHeight}
	switch d.phase {
	case dragActive:
		pane.X, pane.Y = a.pointer.X-min(d.grab.X, t.Size.DragPreviewWidth/2), a.pointer.Y-t.Size.DragGrabY
		d.paneRect = pane
	case dragReturning:
		if d.kind == dragPane {
			pane = paneGhostLandingRect(d.returnRect, t.Size.DragPreviewWidth, t.Size.DragPreviewHeight, 8)
		} else {
			pane = d.paneRect
		}
	case dragPaneLanding:
		pane = paneGhostLandingRect(d.returnRect, t.Size.DragPreviewWidth, t.Size.DragPreviewHeight, 8)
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
				Y: a.pointer.Y - min(d.grab.Y, t.Size.Control/2), W: width, H: t.Size.Control}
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
		Motion:   a.motion(c),
	}, func() {
		colors := a.terminalPreviewColors(c, d.session)
		background := colors.ChromeBackground
		surface := a.terminalSurface(background)
		uikit.DragPaneGhost(c, background, surface).Children(func() {
			uikit.DragPaneHeader(c, surface).Children(func() {
				uikit.StatusDot(c, connectionIndicatorState(d.session.state), uikit.StatusDotProps{
					Motion: a.motion(c),
				}).PassThrough()
				uikit.DragPaneTitle(c, d.session.endpoint.name, surface)
			})
			width := t.Size.DragPreviewWidth - 10 - 12
			height := t.Size.DragPreviewHeight - 2*7 - t.Size.Control - 8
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
	fadeDuration := t.Motion.Spring.Smooth.Duration
	switch d.phase {
	case dragReturning:
		// Keep a tab solid while flying back to its slot (the real tab stays hidden until settled).
		if d.kind == dragPane {
			visible = 0
		}
	case dragPaneLanding:
		visible = 0
		fadeDuration = t.Motion.Spring.Drop.Duration
	}
	uikit.StyleDragGhost(ghost, visible, fadeDuration)
	if d.phase != dragActive && !seed && targetKnown && uikit.DragMorphSettled(ghost) {
		if d.phase == dragReturning && d.kind == dragPane && !a.reduceMotion(c) {
			d.session.splitFadePending = true
		}
		d.phase = dragLanded
		c.AnimationFrame()
	}
}

func (a *app) paneDragPreview(c *ui.Context, session *remoteSession) {
	background := a.terminalPreviewColors(c, session).ChromeBackground
	surface := a.terminalSurface(background)
	// PassThrough is per element in MyGo; every preview descendant must opt out of hit testing.
	uikit.DragPaneGhost(c, background, surface).Children(func() {
		uikit.DragPaneHeader(c, surface).Children(func() {
			uikit.ConnectionDot(c, connectionIndicatorState(session.state), surface.Size.DotSm)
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
		inset := t.Size.PreviewInset
		r.X, r.Y, r.W, r.H = r.X+inset, r.Y+inset, r.W-2*inset, r.H-2*inset
		switch plan.zone {
		case dropLeft:
			r.W = (r.W - 8) / 2
		case dropRight:
			r.W = (r.W - 8) / 2
			r.X += r.W + 8
		case dropTop:
			r.H = (r.H - 8) / 2
		case dropBottom:
			r.H = (r.H - 8) / 2
			r.Y += r.H + 8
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
		h, ok := a.hostByID(source.id)
		if !ok {
			return
		}
		targetNode := tab.Root.Find(target)
		if targetNode == nil {
			return
		}
		session = a.newDisconnectedSession(source.id, h, false, nil)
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
				} else {
					if source.tab.Focused == session {
						source.tab.Focused = source.tab.Root.FirstSession()
						a.setPaneZoom(source.tab, false)
					}
					a.syncPaneZoom(source.tab)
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
	a.markPaneLayout(tab, t.Motion.Spring.Drop.Duration)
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

const maxTerminalPanes = workspace.MaxPanes

type terminalLayout = workspace.Layout[remoteSession]
type paneTab = workspace.Tab[remoteSession]

type panePlacement struct {
	session  *remoteSession
	rect     ui.Rect
	resizing bool
}

type splitPlacement struct {
	node         *terminalLayout
	rect, parent ui.Rect
}

func minimumLayoutSize(n *terminalLayout) ui.Point {
	if n == nil {
		return ui.Point{}
	}
	t := theme.Current()
	if n.Session != nil {
		return ui.Point{X: t.Size.PaneMinWidth, Y: t.Size.PaneMinHeight}
	}
	a, b := minimumLayoutSize(n.First), minimumLayoutSize(n.Second)
	if n.Stacked {
		return ui.Point{X: max(a.X, b.X), Y: a.Y + b.Y + 8}
	}
	return ui.Point{X: a.X + b.X + 8, Y: max(a.Y, b.Y)}
}

func placeLayout(n *terminalLayout, r ui.Rect, panes *[]panePlacement, splits *[]splitPlacement) {
	if n == nil {
		return
	}
	if n.Session != nil {
		*panes = append(*panes, panePlacement{session: n.Session, rect: r})
		return
	}
	first, second, gap := divideLayout(n, r)
	*splits = append(*splits, splitPlacement{node: n, rect: gap, parent: r})
	placeLayout(n.First, first, panes, splits)
	placeLayout(n.Second, second, panes, splits)
}

func clampSplitRatio(ratio, axis, firstMin, secondMin float32) float32 {
	const minRatio, maxRatio = float32(0.05), float32(0.95)
	if math.IsNaN(float64(ratio)) || math.IsInf(float64(ratio), 0) {
		ratio = 0.5
	}
	if axis <= 0 {
		return min(max(ratio, minRatio), maxRatio)
	}
	lo := firstMin / axis
	hi := 1 - secondMin/axis
	if lo >= hi {
		if sum := firstMin + secondMin; sum > 0 {
			ratio = firstMin / sum
		} else {
			ratio = 0.5
		}
	} else {
		ratio = min(max(ratio, lo), hi)
	}
	return min(max(ratio, minRatio), maxRatio)
}

func divideLayout(n *terminalLayout, r ui.Rect) (first, second, gap ui.Rect) {
	first, second, gap = r, r, r
	if n == nil || n.First == nil || n.Second == nil {
		return first, second, gap
	}
	a, b := minimumLayoutSize(n.First), minimumLayoutSize(n.Second)
	if n.Stacked {
		axis := r.H - 8
		if axis <= 0 {
			gapH := min(max(0, r.H), 8)
			first.H = 0
			gap.Y, gap.H = r.Y, gapH
			second.Y, second.H = r.Y+gapH, 0
			return first, second, gap
		}
		ratio := clampSplitRatio(n.Ratio, axis, a.Y, b.Y)
		first.H = axis * ratio
		second.Y, second.H = r.Y+first.H+8, max(0, axis-first.H)
		gap.Y, gap.H = r.Y+first.H, 8
	} else {
		axis := r.W - 8
		if axis <= 0 {
			gapW := min(max(0, r.W), 8)
			first.W = 0
			gap.X, gap.W = r.X, gapW
			second.X, second.W = r.X+gapW, 0
			return first, second, gap
		}
		ratio := clampSplitRatio(n.Ratio, axis, a.X, b.X)
		first.W = axis * ratio
		second.X, second.W = r.X+first.W+8, max(0, axis-first.W)
		gap.X, gap.W = r.X+first.W, 8
	}
	return first, second, gap
}

// Preserve displayed proportions when removing a pane releases a size constraint.
func copyLayoutAt(n *terminalLayout, r ui.Rect) *terminalLayout {
	if n == nil {
		return nil
	}
	copied := *n
	if n.Session == nil {
		first, second, _ := divideLayout(n, r)
		axis := r.W - 8
		firstSize := first.W
		if n.Stacked {
			axis = r.H - 8
			firstSize = first.H
		}
		if axis <= 0 {
			if math.IsNaN(float64(n.Ratio)) || n.Ratio <= 0 || n.Ratio >= 1 {
				copied.Ratio = 0.5
			} else {
				copied.Ratio = clampSplitRatio(n.Ratio, 0, 0, 0)
			}
		} else {
			copied.Ratio = clampSplitRatio(firstSize/axis, axis, 0, 0)
		}
		copied.First, copied.Second = copyLayoutAt(n.First, first), copyLayoutAt(n.Second, second)
	}
	return &copied
}

type dropZone = workspace.Side

const (
	dropCenter = workspace.Center
	dropLeft   = workspace.Left
	dropRight  = workspace.Right
	dropTop    = workspace.Top
	dropBottom = workspace.Bottom
)

func zoneAt(x, y, w, h float32, edgeOnly bool) dropZone {
	if w <= 0 || h <= 0 {
		if edgeOnly {
			return dropLeft
		}
		return dropCenter
	}
	t := theme.Current()
	x, y = x/w, y/h
	edge := t.Opacity.DropEdgeRatio
	if !edgeOnly && x >= edge && x <= 1-edge && y >= edge && y <= 1-edge {
		return dropCenter
	}
	zone, nearest := dropLeft, x
	for _, edge := range []struct {
		zone     dropZone
		distance float32
	}{
		{zone: dropRight, distance: 1 - x},
		{zone: dropTop, distance: y},
		{zone: dropBottom, distance: 1 - y},
	} {
		if edge.distance < nearest {
			zone, nearest = edge.zone, edge.distance
		}
	}
	return zone
}

func canSplit(r ui.Rect, zone dropZone) bool {
	t := theme.Current()
	minimumWidth, minimumHeight, gap := t.Size.PaneMinWidth, t.Size.PaneMinHeight, float32(8)
	if zone == dropTop || zone == dropBottom {
		return r.H >= 2*minimumHeight+gap && r.W >= minimumWidth
	}
	return r.W >= 2*minimumWidth+gap && r.H >= minimumHeight
}

func (a *app) beginWorkspaceFrame(c *ui.Context) {
	t := theme.Current()
	a.dragSeen = false
	a.dockPreview = nil
	if d := a.drag; d != nil {
		pressed := d.pressed
		d.pressed = false
		returnTimeout := 2 * t.Motion.Spring.Smooth.Duration
		landingTimeout := 2 * t.Motion.Spring.Drop.Duration
		if d.kind == dragHost {
			returnTimeout = t.Motion.Spring.Smooth.Duration
			landingTimeout = t.Motion.Spring.Drop.Duration
		}
		if d.phase == dragLanded {
			a.drag = nil
		} else if d.phase == dragReturning && !pressed && !d.returnStarted.IsZero() && c.Now().Sub(d.returnStarted) >= returnTimeout {
			if d.kind == dragPane && d.session != nil && !a.reduceMotion(c) {
				d.session.splitFadePending = true
			}
			a.drag = nil
		} else if d.phase == dragPaneLanding && (d.landingTab != a.currentTab() || !d.returnStarted.IsZero() && c.Now().Sub(d.returnStarted) >= landingTimeout) {
			a.drag = nil
		} else if d.kind == dragTab && d.phase == dragActive {
			bar := a.tabScroll.Bounds(c)
			d.detached = a.pointer.Y > bar.Y+bar.H+t.Size.TabDetachDistance
		}
		if d.kind == dragPane && d.phase == dragActive {
			d.overTabs = false
		}
	}
	reduced := a.reduceMotion(c)
	for _, tab := range a.tabs.Items {
		if reduced {
			tab.layoutUntil, tab.layoutPending = time.Time{}, false
			continue
		}
		if tab.layoutPending {
			tab.layoutUntil, tab.layoutPending = c.Now().Add(tab.layoutDuration), false
		}
	}
}

func (a *app) updatePaneClosures(c *ui.Context) {
	t := theme.Current()
	// Snapshot the tab slice: removePane can delete an emptied tab from
	// a.tabs.Items (zeroing the trailing slot in the backing array).
	for _, tab := range slices.Clone(a.tabs.Items) {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if !session.closing {
				continue
			}
			if session.closeStarted.IsZero() {
				session.closeStarted = c.Now()
			}
			remaining := t.Motion.Duration.PaneClose - c.Now().Sub(session.closeStarted)
			if remaining <= 0 {
				a.removePane(tab, session)
				if tab.Root == nil {
					break
				}
			} else {
				c.After(remaining)
			}
		}
	}
}

func (a *app) markPaneLayout(tab *workspaceTab, duration time.Duration) {
	tab.layoutDuration, tab.layoutPending = duration, true
}

type paneRelayout struct {
	pending   bool
	entering  []*remoteSession
	focusFrom *remoteSession
	from      map[*remoteSession]ui.Rect
}

func (a *app) startPaneRelayout(tab *workspaceTab, entering *remoteSession) {
	if a.currentTab() != tab || a.activeSection() != sectionSSH {
		return
	}
	a.resizing = nil
	tab.relayout.pending = true
	if entering != nil {
		tab.relayout.entering = append(tab.relayout.entering, entering)
		tab.relayout.focusFrom = tab.Focused
	}
}

func (a *app) finishPaneRelayout(c *ui.Context, tab *workspaceTab) {
	relayout := tab.relayout
	tab.relayout = paneRelayout{}
	var focus *remoteSession
	for _, session := range relayout.entering {
		if !session.closing && tab.Root.Find(session) != nil {
			session.splitFadePending = true
			focus = session
		}
	}
	if focus != nil && tab.Focused == relayout.focusFrom {
		a.focusSession(tab, focus)
	}
}

func (a *app) paneRelayoutProgress(c *ui.Context, area ui.Element, tab *workspaceTab, panes []panePlacement) float32 {
	const motion = "pane-relayout"
	relayout := &tab.relayout
	owner := ui.Local(area, "pane-relayout-tab", func() int { return -1 })
	if *owner != tab.id {
		*owner = tab.id
		if !relayout.pending {
			a.finishPaneRelayout(c, tab)
		}
	}
	if a.reduceMotion(c) || slices.Contains(relayout.entering, tab.Focused) {
		a.finishPaneRelayout(c, tab)
		return 1
	}
	if relayout.pending {
		workspace := a.workArea.Bounds(c)
		relayout.from = make(map[*remoteSession]ui.Rect, len(panes))
		for _, placement := range panes {
			session := placement.session
			if session.closing || slices.Contains(relayout.entering, session) {
				continue
			}
			visible := visiblePaneBounds(c, session, workspace)
			if visible.W > 0 && visible.H > 0 && visible != placement.rect {
				relayout.from[session] = visible
			}
		}
		relayout.pending = false
		area.Jump(motion, 0)
	}
	if len(relayout.from) == 0 {
		a.finishPaneRelayout(c, tab)
		return 1
	}
	animation := ui.Animation{Spring: uikit.Spring(theme.Current().Motion.Spring.Smooth)}
	progress := area.AnimateTo(motion, 1, a.positionAnimation(animation))
	if area.Settled(motion) {
		a.finishPaneRelayout(c, tab)
		return 1
	}
	return min(max(progress, 0), 1)
}

func visiblePaneBounds(c *ui.Context, session *remoteSession, workspace ui.Rect) ui.Rect {
	visible := session.frame.Bounds(c)
	visible.X -= workspace.X
	visible.Y -= workspace.Y
	return visible
}

func (a *app) enforcePaneMinimum(c *ui.Context) {
	t := theme.Current()
	if a.window == nil {
		return
	}
	active := a.activeSection()
	minimum := ui.Point{X: t.Size.PaneMinWidth, Y: t.Size.PaneMinHeight}
	if active == sectionFiles {
		minimum.X = t.Size.PaneMinRemote
		if a.files.localOpen {
			minimum.X += t.Size.PaneMinLocal + 8
		}
	} else if active == sectionSSH {
		if tab := a.currentTab(); tab != nil {
			minimum = minimumLayoutSize(tab.Root)
		}
	}
	width := minimum.X + t.Size.Rail + 8
	if active.HasCatalog() && !a.page().sidebarCollapsed {
		width += a.page().sidebarWidth + 8
	}
	if active == sectionSSH && a.statusVisible {
		width += t.Size.StatsPanel + 8
	}
	if active == sectionSSH && a.forwardUI.visible && a.forwardSession() != nil {
		minimum.Y += forwardMinimumHeight() + 8
	}
	size := [2]int{
		max(int(t.Size.WindowMinWidth), int(math.Ceil(float64(width)))),
		max(int(t.Size.WindowMinHeight), int(minimum.Y+t.Size.Titlebar+8)),
	}
	if size == a.minimumWindow {
		return
	}
	a.minimumWindow = size
	a.window.SetMinimumSize(size[0], size[1])
	w, h := c.Size()
	if w < float32(size[0]) || h < float32(size[1]) {
		a.window.SetContentSize(max(int(w), size[0]), max(int(h), size[1]))
	}
}

func (a *app) setPaneZoom(tab *workspaceTab, maximized bool) {
	t := theme.Current()
	if tab.Maximized == maximized {
		return
	}
	tab.Maximized, tab.zoomFrom, tab.zoomPane = maximized, tab.zoomMix, nil
	a.markPaneLayout(tab, t.Motion.Duration.Zoom)
}

func (a *app) togglePaneZoom(c *ui.Context, tab *workspaceTab, session *remoteSession) {
	visible := visiblePaneBounds(c, session, a.workArea.Bounds(c))
	a.focusSession(tab, session)
	a.setPaneZoom(tab, !tab.Maximized)
	if visible.W > 0 && visible.H > 0 {
		tab.zoomPane, tab.zoomBounds = session, visible
	}
}

func (a *app) zoomProgress(c *ui.Context, area ui.Element, tab *workspaceTab) float32 {
	const motion = "pane-zoom"
	target := float32(0)
	if tab.Maximized {
		target = 1
	}
	owner := ui.Local(area, "pane-zoom-tab", func() int { return -1 })
	focusChanged := tab.zoomPane != nil && tab.zoomPane != tab.Focused
	if *owner != tab.id || a.reduceMotion(c) || focusChanged {
		*owner = tab.id
		tab.zoomMix, tab.zoomPane = area.Jump(motion, target), nil
		return 1
	}
	animation := ui.Animation{Spring: uikit.Spring(theme.Current().Motion.Spring.Smooth)}
	tab.zoomMix = min(max(area.AnimateTo(motion, target, a.positionAnimation(animation)), 0), 1)
	if area.Settled(motion) {
		tab.zoomPane = nil
		return 1
	}
	span := target - tab.zoomFrom
	if span == 0 {
		return 1
	}
	return min(max((tab.zoomMix-tab.zoomFrom)/span, 0), 1)
}

func interpolatePaneBounds(from, to ui.Rect, fraction float32) ui.Rect {
	return ui.Rect{
		X: from.X + (to.X-from.X)*fraction,
		Y: from.Y + (to.Y-from.Y)*fraction,
		W: max(1, from.W+(to.W-from.W)*fraction),
		H: max(1, from.H+(to.H-from.H)*fraction),
	}
}

func (a *app) paneMotion(c *ui.Context, pane ui.Element, tab *workspaceTab, placement panePlacement) {
	t := theme.Current()
	session := placement.session
	reduced := a.reduceMotion(c)
	if reduced {
		session.revealing = false
	}
	animation := ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)}
	if tab.layoutDuration == t.Motion.Duration.Zoom {
		spring := uikit.Spring(t.Motion.Spring.Smooth)
		// Settle at subpixel distance so the terminal can adopt its final grid promptly.
		spring.Precision = .5
		animation = ui.Animation{Spring: spring}
	}
	animation = a.positionAnimation(animation)
	transition := ui.ElementTransition{Position: true, Size: true, Animation: &animation}
	instant := ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	if a.resizing != nil {
		transition.Animation = &instant
	}
	// The workspace already animates its size; a second spring would lag behind it.
	if !placement.resizing && session != tab.zoomPane && !session.revealing && !tab.workspaceResizedAt.Equal(c.Now()) {
		pane.Transition(transition)
	}
	if tab.Maximized && tab.Focused != session && tab.zoomMix >= 1 {
		pane.Hidden(true)
	}
}

func startPaneReveal(session *remoteSession) {
	session.revealing, session.revealStarted = true, time.Time{}
}

func paneReveal(c *ui.Context, card ui.Element, session *remoteSession, background ui.Color) {
	if !session.revealing {
		return
	}
	t := theme.Current()

	card.Children(func() {
		ui.Box(c).Key("drop-reveal").Absolute().Top(0).Right(0).Bottom(0).Left(0).
			PassThrough().Draw(func(p *ui.Painter, rect ui.Rect) {
			// The final-size pane content is already painted beneath this overlay.
			if session.revealStarted.IsZero() {
				session.revealStarted = p.Now()
			}
			progress := min(1, float32(p.Now().Sub(session.revealStarted))/float32(t.Motion.Duration.PaneReveal))
			if progress == 1 {
				session.revealing = false
				c.Invalidate()
				return
			}
			veil := 0.36 * (1 - uikit.Easing(t.Motion.Easing.Out)(progress))
			if veil > 0.004 {
				p.Fill(rect, background.Alpha(veil), 0)
			}
			p.AnimationFrameRate(60)
		})
	})
}

func (a *app) terminalDivider(c *ui.Context, split splitPlacement) {
	t := theme.Current()
	node, r := split.node, split.rect
	edge := ui.Box(c).Key(node).Absolute().Left(r.X).Top(r.Y).Size(r.W, r.H).
		Center().Focusable().FocusRing(false).Role(ui.RoleSplitter).Label(locales.T("messageResizeTerminalPanes"))
	axis, delta := split.parent.W-8, float32(0)
	firstMin, secondMin := minimumLayoutSize(node.First).X, minimumLayoutSize(node.Second).X
	firstSize := r.X - split.parent.X
	edge.Cursor(ui.CursorResizeEW)
	dx, dy, held := edge.Dragged()
	if node.Stacked {
		edge.Cursor(ui.CursorResizeNS)
		axis, delta = split.parent.H-8, dy
		firstSize = r.Y - split.parent.Y
		firstMin, secondMin = minimumLayoutSize(node.First).Y, minimumLayoutSize(node.Second).Y
	} else {
		delta = dx
	}
	if held {
		a.resizing = node
		if delta != 0 && axis > 0 {
			node.Ratio = clampSplitRatio((firstSize+delta)/axis, axis, firstMin, secondMin)
		}
	} else if a.resizing == node {
		a.resizing = nil
		c.AnimationFrame()
	}
	animation := ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)}
	if held {
		animation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	}
	animation = a.positionAnimation(animation)
	if !a.currentTab().workspaceResizedAt.Equal(c.Now()) {
		edge.Transition(ui.ElementTransition{Position: true, Size: true, Animation: &animation})
	}
	if edge.DoubleClicked() {
		node.Ratio = .5
		a.markPaneLayout(a.currentTab(), t.Motion.Duration.PaneEnter)
	}
	if edge.Focused() {
		var direction float32
		if edge.Shortcut(0, ui.KeyLeft) || edge.Shortcut(0, ui.KeyUp) {
			direction = -1
		}
		if edge.Shortcut(0, ui.KeyRight) || edge.Shortcut(0, ui.KeyDown) {
			direction = 1
		}
		if direction != 0 && axis > 0 {
			node.Ratio = clampSplitRatio(node.Ratio+direction*t.Size.DividerKeyboardStep/axis, axis, firstMin, secondMin)
			a.markPaneLayout(a.currentTab(), t.Motion.Duration.PaneEnter)
		}
	}
	target := float32(0)
	if edge.Hovered() || held || edge.FocusVisible() {
		target = 1
	}
	edge.Children(func() { uikit.SplitterHandle(c, edge, target, held, node.Stacked) })
}
