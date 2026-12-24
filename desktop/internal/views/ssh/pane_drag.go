package sshview

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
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
	capture            *terminalCapture
}

const paneTabSlotMotion = "pane-tab-slot"

// DeferDragAction defers a requested action until an active pane/tab drag is
// released, preventing MyGo value-drag state from losing its pressed source.
func (v *View) DeferDragAction(action func()) bool {
	if d := v.drag; d != nil && d.kind != dragHost && (d.phase == dragActive || d.pressed) {
		if d.afterCancel == nil {
			d.afterCancel = action
		}
		d.phase = dragActive
		return true
	}
	return false
}

// SyncCatalogHostDrag drives the floating terminal preview when a catalog
// sidebar host drag moves out of the sidebar over the SSH workspace.
func (v *View) SyncCatalogHostDrag(hostID string, origin ui.Rect, held bool) {
	t := v.tokens()
	if v.catalogPreview == nil || v.catalogPreview.session == nil || v.catalogPreview.session.host != hostID {
		ep, _ := v.catalogHostByID(hostID)
		session := &remoteSession{
			host:     hostID,
			endpoint: ep,
			state:    disconnected,
		}
		v.catalogPreview = &paneDragState{
			kind:     dragHost,
			session:  session,
			origin:   origin,
			detached: true,
			grab:     ui.Point{X: t.Size.DragGrabX, Y: t.Size.DragGrabY},
			order:    []*workspaceTab{},
		}
	}
	v.drag, v.dragSeen = v.catalogPreview, held
}

// ClearCatalogHostDrag hides the floating terminal preview when a sidebar host
// drag moves back into the sidebar or finishes.
func (v *View) ClearCatalogHostDrag() {
	if v.catalogPreview != nil && v.drag == v.catalogPreview {
		v.drag = nil
	}
	v.catalogPreview = nil
}

// FinishCatalogHostDrag completes a catalog sidebar host drag that had moved
// over the SSH workspace. Unaccepted drops animate back to returnRect; accepted
// drops let the landed preview complete cleanly.
func (v *View) FinishCatalogHostDrag(returnRect ui.Rect, externalDrop bool) {
	if v.catalogPreview == nil || v.drag != v.catalogPreview {
		return
	}
	if !externalDrop {
		now := v.framePreparedAt
		if now.IsZero() {
			now = time.Now()
		}
		v.drag.phase = dragReturning
		v.drag.returnStarted = now
		v.drag.returnRect = returnRect
	}
}

// RenderDragOverlay commits any queued dock drop, advances drag cancellation or
// return flights, and paints the active drag ghost at window coordinates.
func (v *View) RenderDragOverlay(c *ui.Context) {
	if v.pendingDock != nil {
		pending := v.pendingDock
		v.pendingDock = nil
		pending()
		c.AnimationFrame()
	}
	v.finishWorkspaceDrag(c)
	v.dragPreview(c)
}

func (v *View) paneDragHandle(c *ui.Context, source ui.Element, transfer paneTransfer) {
	if !v.isActiveSection() {
		return
	}
	t := v.tokens()
	// A grouped multi-pane tab is not dragged from the tab strip (drag
	// individual panes by their headers).
	if transfer.session.closing || transfer.fromTab && transfer.tab.Root.Count() > 1 {
		return
	}
	if d := v.drag; d != nil && d.phase == dragActive && transfer.fromTab &&
		d.kind == dragTab && d.originTab == transfer.tab {
		transfer.session = d.session
	}
	if d := v.drag; d != nil &&
		(d.kind == dragTab && transfer.fromTab && d.originTab == transfer.tab ||
			d.kind == dragPane && !transfer.fromTab && d.session == transfer.session) {
		d.pressed = source.Pressed()
	}
	// MyGo fixes its native threshold at 4 DIPs; it exposes no hold-delay option.
	source.Drag(transfer).Cursor(ui.CursorDefault).FocusRing(false)
	if !source.Dragging() {
		return
	}
	source.Cursor(ui.CursorGrabbing)
	v.dragSeen = true
	if v.drag != nil {
		if v.drag.phase == dragActive {
			return
		}
		v.drag = nil
	}
	r := transfer.session.frame.Bounds(c)
	kind := dragPane
	if transfer.fromTab {
		kind, r = dragTab, transfer.tab.frame.Bounds(c)
	}
	d := &paneDragState{
		kind:      kind,
		session:   transfer.session,
		originTab: transfer.tab,
		origin:    r,
		grab:      ui.Point{X: v.pointer.X - r.X, Y: v.pointer.Y - r.Y},
		order:     []*workspaceTab{},
		morphSeed: kind == dragPane || kind == dragTab,
		viewport:  terminalDragViewportFor(transfer.tab, transfer.session, t),
	}
	if transfer.fromTab {
		d.order = slices.Clone(v.tabs.Items)
		bar := v.tabScroll.Bounds(c)
		d.grab = ui.Point{X: v.tabPress.X + bar.X - r.X, Y: v.tabPress.Y + bar.Y - r.Y}
		d.detached = v.pointer.Y > bar.Y+bar.H+t.Size.TabDetachDistance
		d.tabRect = r
	}
	v.drag = d
}

func (v *View) tabStripTarget(c *ui.Context, parts uikit.TabsResult) {
	if !v.isActiveSection() {
		return
	}
	strip := parts.Root
	t := v.tokens()
	if v.drag != nil && v.drag.afterCancel != nil {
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
		paneWidth = uikit.SessionTabWidth(v.paneTabProps(c, source.session))
	}
	index, slotX := v.paneTabInsertion(c, parts, paneWidth)
	drawSlot := func(x, width float32) {
		if width <= 0 {
			return
		}
		stripBounds := strip.Bounds()
		scrollerBounds := parts.Scroller.Bounds()
		offsetX := x - stripBounds.X
		padX := uikit.SessionTabsInset(t)
		leftClip := max(0, scrollerBounds.X-stripBounds.X)
		rightClip := padX
		if len(v.tabs.Items) > 0 {
			rightClip += t.Size.ControlMd + uikit.SessionTabGap
		}
		if v.tabScroll.MaxX > 0 && scrollerBounds.W > 0 {
			rightClip = max(rightClip, (stripBounds.X+stripBounds.W)-(scrollerBounds.X+scrollerBounds.W))
		}
		strip.DrawOver(func(p *ui.Painter, bounds ui.Rect) {
			clip := ui.Rect{X: bounds.X + leftClip, Y: bounds.Y, W: max(0, bounds.W-leftClip-rightClip), H: bounds.H}
			p.Clip(clip, 0, func() {
				slot := ui.Rect{
					X: bounds.X + offsetX,
					Y: bounds.Y + (bounds.H-t.Size.Control)/2,
					W: width,
					H: t.Size.Control,
				}
				uikit.DrawTabDropSlot(p, slot)
			})
		})
	}
	if !over && !released {
		if d := v.drag; d != nil && d.kind == dragTab && !d.detached && d.phase == dragActive {
			if slot := v.tabSlot(c, d.originTab); slot.W > 0 {
				drawSlot(slot.X, slot.W)
			}
		}
		return
	}
	d := v.drag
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
	if over && v.pointer.X < r.X+zone {
		depth := min(1, (r.X+zone-v.pointer.X)/zone)
		delta = -step * depth * depth
	}
	if over && v.pointer.X > r.X+r.W-zone {
		depth := min(1, (v.pointer.X-(r.X+r.W-zone))/zone)
		delta = step * depth * depth
	}
	if delta != 0 {
		next := min(max(v.tabScroll.X+delta, 0), v.tabScroll.MaxX)
		if next != v.tabScroll.X {
			v.tabScroll.X = next
			c.After(t.Motion.Duration.FrameInterval)
		}
	}
	if !source.fromTab {
		if d == nil || d.phase != dragActive {
			origin := source.session.frame.Bounds(c)
			d = &paneDragState{
				kind:      dragPane,
				session:   source.session,
				originTab: source.tab,
				origin:    origin,
				grab:      ui.Point{X: t.Size.DragPreviewWidth / 2, Y: t.Size.DragGrabY},
				morphSeed: true,
				paneRect:  ui.Rect{X: origin.X, Y: origin.Y, W: t.Size.DragPreviewWidth, H: t.Size.DragPreviewHeight},
				viewport:  terminalDragViewportFor(source.tab, source.session, t),
			}
			v.drag = d
		}
		d.overTabs = true
		d.tabRect = ui.Rect{
			X: slotX,
			Y: r.Y + (r.H-t.Size.Control)/2,
			W: paneWidth,
			H: t.Size.Control,
		}
		strip.Cursor(ui.CursorGrabbing)
		if released {
			workArea := v.workArea.Bounds(c)
			v.pendingDock = func() {
				tab := v.detachPaneToTab(source.tab, source.session, index, workArea)
				if tab == nil {
					return
				}
				// The inserted real tab now owns the space; do not retain a
				// second animated tail after the model has been committed.
				parts.Row.Jump(paneTabSlotMotion, 0)
				startPaneReveal(source.session)
				d.phase, d.landingTab = dragTabLanding, tab
			}
		} else {
			drawSlot(slotX, paneWidth)
		}
		return
	}

	// Reconstruct the slots from their widths, independent of position animations.
	from := slices.Index(v.tabs.Items, d.originTab)
	if from < 0 {
		return
	}
	to := from
	center := v.pointer.X - d.grab.X + d.origin.W/2
	x := r.X - v.tabScroll.X
	for i, tab := range v.tabs.Items {
		width := tab.frame.Bounds(c).W
		if i < from && center < x+width/2 {
			to = min(to, i)
		}
		if i > from && center > x+width/2 {
			to = max(to, i)
		}
		x += width + uikit.SessionTabGap
	}
	if to != from {
		v.tabs.Move(from, to)
		v.notifyWorkspaceChanged()
		c.AnimationFrame()
	}
	if released {
		d.phase, d.returnStarted = dragReturning, c.Now()
		d.returnRect = v.tabSlot(c, d.originTab)
	} else if slot := v.tabSlot(c, d.originTab); slot.W > 0 {
		drawSlot(slot.X, slot.W)
	}
}

func (v *View) paneTabInsertion(c *ui.Context, parts uikit.TabsResult, width float32) (int, float32) {
	t := v.tokens()
	index, x := len(v.tabs.Items), parts.Scroller.Bounds().X-v.tabScroll.X
	slotX, total := x, float32(0)
	for i, tab := range v.tabs.Items {
		w := tab.frame.Bounds(c).W
		if index == len(v.tabs.Items) && v.pointer.X < x+w/2 {
			index, slotX = i, x
		}
		x += w + uikit.SessionTabGap
		if i > 0 {
			total += uikit.SessionTabGap
		}
		total += w
	}
	if index == len(v.tabs.Items) {
		slotX = x
	}
	space := float32(0)
	if width > 0 {
		space = width + uikit.SessionTabGap
		for i, tab := range v.tabs.Items {
			if i >= index {
				c.Resolve(tab.frame).Left(space)
			}
		}
	}
	// Keep the scroll range while the same spring restores the neighbours.
	// Removing it immediately would clamp scrollX and visibly jump the strip.
	animation := v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)})
	gap := parts.Row.AnimateTo(paneTabSlotMotion, space, animation)
	if space > 0 || !parts.Row.Settled(paneTabSlotMotion) {
		parts.Row.Width(total + max(0, gap)).Shrink(0)
	}
	return index, slotX
}

func (v *View) tabSlot(c *ui.Context, tab *workspaceTab) ui.Rect {
	if tab == nil {
		return ui.Rect{}
	}
	index := slices.Index(v.tabs.Items, tab)
	if index < 0 {
		return ui.Rect{}
	}
	r := tab.frame.Bounds(c)
	r.X = v.tabScroll.Bounds(c).X - v.tabScroll.X
	for _, before := range v.tabs.Items[:index] {
		r.X += before.frame.Bounds(c).W + uikit.SessionTabGap
	}
	return r
}

func (v *View) lifted(session *remoteSession) bool {
	d := v.drag
	return d != nil && (d.phase == dragActive || d.phase == dragReturning) && d.session == session &&
		d.kind != dragHost && (d.kind == dragPane || d.detached)
}

func (v *View) finishWorkspaceDrag(c *ui.Context) {
	d := v.drag
	if d == nil || d.phase != dragActive {
		return
	}
	if d.afterCancel != nil {
		if d.pressed {
			return
		}
		if d.kind == dragTab {
			v.tabs.RestoreOrder(d.order)
		}
		v.drag = nil
		v.clearTerminalPreviews()
		d.afterCancel()
		c.AnimationFrame()
		return
	}
	if v.dragSeen {
		return
	}
	if d.kind == dragTab {
		v.tabs.RestoreOrder(d.order)
		d.detached = false
	}
	d.overTabs = false
	d.phase, d.returnStarted, d.returnRect = dragReturning, c.Now(), d.origin
	switch d.kind {
	case dragTab:
		d.returnRect = v.tabSlot(c, d.originTab)
	case dragPane:
		d.returnRect = d.session.frame.Bounds(c)
	}
	c.AnimationFrame()
}

func (v *View) dragPreview(c *ui.Context) {
	d := v.drag
	if d == nil || d.phase == dragLanded {
		return
	}
	if d.kind == dragPane || d.kind == dragTab {
		v.paneTabDragPreview(c, d)
		return
	}
	t := v.tokens()

	r := ui.Rect{W: t.Size.DragPreviewWidth, H: t.Size.DragPreviewHeight}
	grab := ui.Point{X: min(d.grab.X, r.W/2), Y: t.Size.DragGrabY}
	r.X, r.Y = v.pointer.X-grab.X, v.pointer.Y-grab.Y
	animation := ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	visible := float32(1)
	fadeDuration := t.Motion.Spring.Smooth.Duration
	if (d.phase == dragReturning || d.phase == dragPaneLanding) && d.returnStarted.IsZero() {
		d.returnStarted = c.Now()
	}
	if d.phase == dragReturning {
		r.X, r.Y = d.returnRect.X, d.returnRect.Y
		animation = v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
		visible = 0
	} else if d.phase == dragPaneLanding {
		r = paneGhostLandingRect(d.returnRect, t.Size.DragPreviewWidth, t.Size.DragPreviewHeight, t.Space.SM)
		animation = v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Drop)})
		visible = 0
		fadeDuration = t.Motion.Spring.Drop.Duration
	}
	// Return the compact preview to its source without stretching it into a pane.
	ghost := uikit.DragGhost(c, uikit.DragGhostProps{Key: d, Rect: r, Radius: t.Radius.DropZone, Animation: animation})
	uikit.StyleDragGhost(ghost, visible, fadeDuration)
	ghost.Children(func() {
		v.paneDragPreview(c, d.session)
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

func (v *View) paneTabProps(c *ui.Context, session *remoteSession) uikit.SessionTabProps {
	return uikit.SessionTabProps{
		Key:          session.id,
		Title:        session.endpoint.Name,
		Selected:     true,
		State:        connectionIndicatorState(session.state),
		CloseIcon:    uikit.IconSVG(uikit.IconClose),
		ReduceMotion: v.reduceMotion(c),
	}
}

func (v *View) paneTabDragPreview(c *ui.Context, d *paneDragState) {
	t := v.tokens()

	targetKnown := true
	if d.phase == dragTabLanding {
		targetKnown = false
		if slices.Index(v.tabs.Items, d.landingTab) < 0 {
			v.drag = nil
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
		pane.X, pane.Y = v.pointer.X-min(d.grab.X, t.Size.DragPreviewWidth/2), v.pointer.Y-t.Size.DragGrabY
		d.paneRect = pane
	case dragReturning:
		if d.kind == dragPane {
			pane = paneGhostLandingRect(d.returnRect, t.Size.DragPreviewWidth, t.Size.DragPreviewHeight, t.Space.SM)
		} else {
			pane = d.paneRect
		}
	case dragPaneLanding:
		pane = paneGhostLandingRect(d.returnRect, t.Size.DragPreviewWidth, t.Size.DragPreviewHeight, t.Space.SM)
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
	tabProps := v.paneTabProps(c, d.session)
	if d.kind == dragTab && d.originTab != nil && d.originTab.Root != nil && d.originTab.Root.Count() > 1 {
		tabProps.Extra = d.originTab.Root.Count() - 1
	}
	tab := d.tabRect
	switch d.phase {
	case dragActive:
		if d.kind == dragTab {
			tab = ui.Rect{X: v.pointer.X - d.grab.X, Y: v.pointer.Y - d.grab.Y, W: d.origin.W, H: d.origin.H}
			d.tabRect = tab
		} else {
			width := uikit.SessionTabWidth(tabProps)
			// Hovering changes only the shape held at the pointer. Insertion and
			// neighbour movement begin on release, as for a tab dragged into Shell.
			tab = ui.Rect{
				X: v.pointer.X - min(d.grab.X, width/2),
				Y: v.pointer.Y - min(d.grab.Y, t.Size.Control/2),
				W: width,
				H: t.Size.Control,
			}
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
		Key:       d,
		PaneRect:  pane,
		TabRect:   tab,
		StartRect: startRect,
		Tab:       tabTarget,
		Settling:  d.phase != dragActive,
		Drop:      d.phase == dragTabLanding || d.phase == dragPaneLanding,
		Motion:    v.motion(c),
	}, func() {
		colors := v.terminalPreviewColors(d.session)
		background := colors.ChromeBackground
		surface := v.terminalSurface(background)
		uikit.DragPaneGhost(c, background, surface).Children(func() {
			uikit.DragPaneHeader(c, surface).Children(func() {
				uikit.StatusDot(c, connectionIndicatorState(d.session.state), uikit.StatusDotProps{
					Motion: v.motion(c),
				}).PassThrough()
				uikit.DragPaneTitle(c, d.session.endpoint.Name, surface)
			})
			width, height := uikit.DragPaneContentSize(t)
			if d.viewport.Width > 0 && d.viewport.BodyHeight > 0 {
				v.terminalDragContents(c, d.session, d.viewport, width, height, colors)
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
		if d.phase == dragReturning && d.kind == dragPane && !v.reduceMotion(c) {
			d.session.splitFadePending = true
		}
		d.phase = dragLanded
		c.AnimationFrame()
	}
}

func (v *View) paneDragPreview(c *ui.Context, session *remoteSession) {
	background := v.terminalPreviewColors(session).ChromeBackground
	surface := v.terminalSurface(background)
	// PassThrough is per element in MyGo; every preview descendant must opt out of hit testing.
	uikit.DragPaneGhost(c, background, surface).Children(func() {
		uikit.DragPaneHeader(c, surface).Children(func() {
			uikit.ConnectionDot(c, connectionIndicatorState(session.state), surface.Size.DotSm)
			uikit.DragPaneTitle(c, session.endpoint.Name, surface)
		})
		uikit.DragSkeleton(c, surface)
	})
}

func (v *View) paneDrop(c *ui.Context, pane ui.Element, target *remoteSession, catalog bool) {
	if v.drag != nil && v.drag.afterCancel != nil {
		return
	}
	t := v.tokens()
	payload, over := ui.DragOver[any](pane)
	value, dropped := ui.Drop[any](pane)
	if dropped {
		payload = value
	}
	var source HostDrag
	var catalogOver, catalogDropped bool
	if catalog {
		source, catalogOver, catalogDropped = v.catalogPaneDropTarget(c, target)
		if catalogOver {
			payload, over, dropped = source, true, catalogDropped
		}
	}
	if !over && !dropped {
		return
	}
	tab := v.currentTab()
	x, y, _ := pane.PointerPosition()
	edgeOnly := tab.Root.Count() == 1 || !paneDropCanSwap(payload)
	zone := zoneAt(x, y, pane.Bounds().W, pane.Bounds().H, edgeOnly, t)
	plan, valid := v.planPaneDrop(c, target, payload, zone)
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
			r.W = (r.W - uikit.WorkspaceGap) / 2
		case dropRight:
			r.W = (r.W - uikit.WorkspaceGap) / 2
			r.X += r.W + uikit.WorkspaceGap
		case dropTop:
			r.H = (r.H - uikit.WorkspaceGap) / 2
		case dropBottom:
			r.H = (r.H - uikit.WorkspaceGap) / 2
			r.Y += r.H + uikit.WorkspaceGap
		}
		v.dockPreview = &r
	}
	if dropped {
		workArea := v.workArea.Bounds(c)
		fromCatalog := catalogDropped
		v.pendingDock = func() {
			v.dockSession(tab, target, payload, plan, workArea)
			if fromCatalog && v.deps.OnCatalogDrop != nil {
				v.deps.OnCatalogDrop()
			}
		}
	}
}

func (v *View) catalogHostTransfer() (HostDrag, bool, bool) {
	if v.deps.CatalogDrag == nil {
		return HostDrag{}, false, false
	}
	drag, active, released := v.deps.CatalogDrag()
	if !active || drag.HostID == "" {
		return HostDrag{}, false, false
	}
	return HostDrag{HostID: drag.HostID}, true, released
}

// Catalog drags use Draggable rather than Drag, so their own preview and
// edge scrolling remain in control while the same hosts can dock in a pane.
func (v *View) catalogHostDropTarget(element ui.Element) (HostDrag, bool, bool) {
	source, active, released := v.catalogHostTransfer()
	if !active {
		return source, false, false
	}
	r := element.Bounds()
	inside := v.pointer.X >= r.X && v.pointer.X < r.X+r.W &&
		v.pointer.Y >= r.Y && v.pointer.Y < r.Y+r.H
	return source, inside, inside && released
}

func (v *View) catalogPaneDropTarget(c *ui.Context, target *remoteSession) (HostDrag, bool, bool) {
	source, active, released := v.catalogHostTransfer()
	if !active {
		return source, false, false
	}
	tab := v.currentTab()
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
		insideX := v.pointer.X >= r.X && v.pointer.X < r.X+r.W
		insideY := v.pointer.Y >= r.Y && v.pointer.Y < r.Y+r.H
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

func (v *View) planPaneDrop(c *ui.Context, target *remoteSession, value any, zone dropZone) (paneDropPlan, bool) {
	t := v.tokens()
	tab := v.currentTab()
	plan := paneDropPlan{zone: zone, target: target.layoutRect}
	if tab == nil || target == nil || target.closing {
		return plan, false
	}
	var local *remoteSession
	switch source := value.(type) {
	case paneTransfer:
		if source.session == target || source.session.closing {
			return plan, false
		}
		if source.fromTab && (source.tab.Root != nil && source.tab.Root.Count() > 1 || v.drag != nil && !v.drag.detached) {
			return plan, false
		}
		if source.tab == tab {
			local = source.session
		}
	case HostDrag:
	default:
		return plan, false
	}
	if zone == dropCenter {
		return plan, paneDropCanSwap(value)
	}
	if local != nil {
		area, minimum := v.workArea.Bounds(c), minimumLayoutSize(tab.Root, t)
		canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
		remaining := copyLayoutAt(tab.Root, canvas, t).Remove(local)
		var panes []panePlacement
		placeLayout(remaining, canvas, t, &panes, nil)
		for _, pane := range panes {
			if pane.session == target {
				plan.target = pane.rect
				break
			}
		}
		plan.remaining = remaining
	}
	if !canSplit(plan.target, zone, t) {
		// Header and sidebar drops must preserve every destination session.
		// Only an existing Shell pane may fall back to swapping positions.
		return paneDropPlan{zone: dropCenter, target: target.layoutRect}, paneDropCanSwap(value)
	}
	if local != nil && sameLocalDropLayout(plan.remaining, target, local, zone, v.workArea.Bounds(c), t) {
		return plan, false
	}
	return plan, local != nil || tab.Root.Count() < maxTerminalPanes
}

func sameLocalDropLayout(remaining *terminalLayout, target, local *remoteSession, zone dropZone, area ui.Rect, t *theme.Theme) bool {
	if remaining == nil || local.layoutRect.W <= 0 || target.layoutRect.W <= 0 {
		return false
	}
	minimum := minimumLayoutSize(remaining, t)
	canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
	simulated := copyLayoutAt(remaining, canvas, t)
	node := simulated.Find(target)
	if node == nil {
		return false
	}
	node.Insert(local, zone)
	var panes []panePlacement
	minAfter := minimumLayoutSize(simulated, t)
	placeLayout(simulated, ui.Rect{W: max(area.W, minAfter.X), H: max(area.H, minAfter.Y)}, t, &panes, nil)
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

func (v *View) dockSession(tab *workspaceTab, target *remoteSession, value any, plan paneDropPlan, workArea ...ui.Rect) {
	if tab == nil || target == nil || tab.Root == nil {
		return
	}
	t := v.tokens()
	zone := plan.zone
	var session *remoteSession
	var localSwap bool
	switch source := value.(type) {
	case HostDrag:
		ep, ok := v.catalogHostByID(source.HostID)
		if !ok {
			return
		}
		targetNode := tab.Root.Find(target)
		if targetNode == nil {
			return
		}
		session = v.newDisconnectedSession(source.HostID, ep, false, nil)
		targetNode.Insert(session, zone)
		v.startSession(session, false)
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
					if index := slices.Index(v.tabs.Items, source.tab); index >= 0 {
						v.tabs.Remove(index)
					}
					if active := slices.Index(v.tabs.Items, tab); active >= 0 {
						v.tabs.Active = active
					}
				} else {
					if source.tab.Focused == session {
						source.tab.Focused = source.tab.Root.FirstSession()
						v.setPaneZoom(source.tab, false)
					}
					v.syncPaneZoom(source.tab)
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
		v.focusSession(tab, target)
	}
	v.setPaneZoom(tab, false)
	v.startPaneRelayout(tab, session)
	v.markPaneLayout(tab, t.Motion.Spring.Drop.Duration)
	if !tab.relayout.pending {
		v.focusSession(tab, session)
		startPaneReveal(session)
	}
	v.notifyWorkspaceChanged()
	if v.drag != nil {
		v.drag.session = session
		v.drag.overTabs = false
		v.drag.landingTab = tab
		v.drag.returnStarted = time.Time{}
		var area ui.Rect
		if len(workArea) > 0 {
			area = workArea[0]
		}
		if area.W > 0 && area.H > 0 {
			minimum := minimumLayoutSize(tab.Root, t)
			canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
			var panes []panePlacement
			placeLayout(tab.Root, canvas, t, &panes, nil)
			for _, pane := range panes {
				if pane.session == session {
					landed := pane.rect
					landed.X += area.X
					landed.Y += area.Y
					v.drag.returnRect = landed
					v.drag.phase = dragPaneLanding
					return
				}
			}
		}
		v.drag.phase = dragLanded
	}
}

func paneSizeLabel(session *remoteSession) string {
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

type layoutDivider func(node *terminalLayout, parent ui.Rect) ui.Element

func minimumLayoutSize(n *terminalLayout, t *theme.Theme) ui.Point {
	if n == nil {
		return ui.Point{}
	}
	if t == nil {
		t = theme.Current()
	}
	if n.Session != nil {
		return ui.Point{X: t.Size.PaneMinWidth, Y: t.Size.PaneMinHeight}
	}
	a, b := minimumLayoutSize(n.First, t), minimumLayoutSize(n.Second, t)
	if n.Stacked {
		return ui.Point{X: max(a.X, b.X), Y: a.Y + b.Y + uikit.WorkspaceGap}
	}
	return ui.Point{X: a.X + b.X + uikit.WorkspaceGap, Y: max(a.Y, b.Y)}
}

func placeLayout(n *terminalLayout, r ui.Rect, t *theme.Theme, panes *[]panePlacement, divider layoutDivider) {
	if n == nil {
		return
	}
	if n.Session != nil {
		*panes = append(*panes, panePlacement{session: n.Session, rect: r})
		return
	}
	// Consume this frame's input before placing either child. A nested
	// divider then sees its parent's updated bounds in the same pass.
	var edge ui.Element
	if divider != nil {
		edge = divider(n, r)
	}
	first, second, gap := divideLayout(n, r, t)
	if divider != nil {
		edge.Left(gap.X).Top(gap.Y).Size(gap.W, gap.H)
	}
	placeLayout(n.First, first, t, panes, divider)
	placeLayout(n.Second, second, t, panes, divider)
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

func divideLayout(n *terminalLayout, r ui.Rect, t *theme.Theme) (first, second, gap ui.Rect) {
	first, second, gap = r, r, r
	if n == nil || n.First == nil || n.Second == nil {
		return first, second, gap
	}
	a, b := minimumLayoutSize(n.First, t), minimumLayoutSize(n.Second, t)
	if n.Stacked {
		axis := r.H - uikit.WorkspaceGap
		if axis <= 0 {
			gapH := min(max(0, r.H), uikit.WorkspaceGap)
			first.H = 0
			gap.Y, gap.H = r.Y, gapH
			second.Y, second.H = r.Y+gapH, 0
			return first, second, gap
		}
		ratio := clampSplitRatio(n.Ratio, axis, a.Y, b.Y)
		first.H = axis * ratio
		second.Y, second.H = r.Y+first.H+uikit.WorkspaceGap, max(0, axis-first.H)
		gap.Y, gap.H = r.Y+first.H, uikit.WorkspaceGap
	} else {
		axis := r.W - uikit.WorkspaceGap
		if axis <= 0 {
			gapW := min(max(0, r.W), uikit.WorkspaceGap)
			first.W = 0
			gap.X, gap.W = r.X, gapW
			second.X, second.W = r.X+gapW, 0
			return first, second, gap
		}
		ratio := clampSplitRatio(n.Ratio, axis, a.X, b.X)
		first.W = axis * ratio
		second.X, second.W = r.X+first.W+uikit.WorkspaceGap, max(0, axis-first.W)
		gap.X, gap.W = r.X+first.W, uikit.WorkspaceGap
	}
	return first, second, gap
}

// Preserve displayed proportions when removing a pane releases a size constraint.
func copyLayoutAt(n *terminalLayout, r ui.Rect, t *theme.Theme) *terminalLayout {
	if n == nil {
		return nil
	}
	copied := *n
	if n.Session == nil {
		first, second, _ := divideLayout(n, r, t)
		axis := r.W - uikit.WorkspaceGap
		firstSize := first.W
		if n.Stacked {
			axis = r.H - uikit.WorkspaceGap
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
		copied.First, copied.Second = copyLayoutAt(n.First, first, t), copyLayoutAt(n.Second, second, t)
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

func zoneAt(x, y, w, h float32, edgeOnly bool, t *theme.Theme) dropZone {
	if w <= 0 || h <= 0 {
		if edgeOnly {
			return dropLeft
		}
		return dropCenter
	}
	if t == nil {
		t = theme.Current()
	}
	x, y = x/w, y/h
	edge := t.Opacity.DropEdgeRatio
	if !edgeOnly && x >= edge && x <= 1-edge && y >= edge && y <= 1-edge {
		return dropCenter
	}
	zone, nearest := dropLeft, x
	for _, candidate := range []struct {
		zone     dropZone
		distance float32
	}{
		{zone: dropRight, distance: 1 - x},
		{zone: dropTop, distance: y},
		{zone: dropBottom, distance: 1 - y},
	} {
		if candidate.distance < nearest {
			zone, nearest = candidate.zone, candidate.distance
		}
	}
	return zone
}

func canSplit(r ui.Rect, zone dropZone, t *theme.Theme) bool {
	if t == nil {
		t = theme.Current()
	}
	minimumWidth, minimumHeight, gap := t.Size.PaneMinWidth, t.Size.PaneMinHeight, float32(uikit.WorkspaceGap)
	if zone == dropTop || zone == dropBottom {
		return r.H >= 2*minimumHeight+gap && r.W >= minimumWidth
	}
	return r.W >= 2*minimumWidth+gap && r.H >= minimumHeight
}

func (v *View) beginWorkspaceFrame(c *ui.Context) {
	t := v.tokens()
	v.dragSeen = false
	v.dockPreview = nil
	if d := v.drag; d != nil {
		pressed := d.pressed
		d.pressed = false
		returnTimeout := 2 * t.Motion.Spring.Smooth.Duration
		landingTimeout := 2 * t.Motion.Spring.Drop.Duration
		if d.kind == dragHost {
			returnTimeout = t.Motion.Spring.Smooth.Duration
			landingTimeout = t.Motion.Spring.Drop.Duration
		}
		if d.phase == dragLanded {
			v.drag = nil
		} else if d.phase == dragReturning && !pressed && !d.returnStarted.IsZero() && c.Now().Sub(d.returnStarted) >= returnTimeout {
			if d.kind == dragPane && d.session != nil && !v.reduceMotion(c) {
				d.session.splitFadePending = true
			}
			v.drag = nil
		} else if d.phase == dragPaneLanding && (d.landingTab != v.currentTab() || !d.returnStarted.IsZero() && c.Now().Sub(d.returnStarted) >= landingTimeout) {
			v.drag = nil
		} else if d.kind == dragTab && d.phase == dragActive {
			bar := v.tabScroll.Bounds(c)
			d.detached = v.pointer.Y > bar.Y+bar.H+t.Size.TabDetachDistance
		}
		if d.kind == dragPane && d.phase == dragActive {
			d.overTabs = false
		}
	}
	reduced := v.reduceMotion(c)
	for _, tab := range v.tabs.Items {
		if reduced {
			tab.layoutUntil, tab.layoutPending = time.Time{}, false
			continue
		}
		if tab.layoutPending {
			tab.layoutUntil, tab.layoutPending = c.Now().Add(tab.layoutDuration), false
		}
	}
}

func (v *View) updatePaneClosures(c *ui.Context) {
	t := v.tokens()
	// Snapshot the tab slice: removePane can delete an emptied tab from
	// v.tabs.Items (zeroing the trailing slot in the backing array).
	for _, tab := range slices.Clone(v.tabs.Items) {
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
				v.removePane(tab, session)
				if tab.Root == nil {
					break
				}
			} else {
				c.After(remaining)
			}
		}
	}
}

func (v *View) markPaneLayout(tab *workspaceTab, duration time.Duration) {
	tab.layoutDuration, tab.layoutPending = duration, true
}

type paneRelayout struct {
	pending   bool
	entering  []*remoteSession
	focusFrom *remoteSession
	from      map[*remoteSession]ui.Rect
}

func (v *View) startPaneRelayout(tab *workspaceTab, entering *remoteSession) {
	if v.currentTab() != tab || !v.isActiveSection() {
		return
	}
	v.resizing = nil
	tab.relayout.pending = true
	if entering != nil {
		tab.relayout.entering = append(tab.relayout.entering, entering)
		tab.relayout.focusFrom = tab.Focused
	}
}

func (v *View) finishPaneRelayout(tab *workspaceTab) {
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
		v.focusSession(tab, focus)
	}
}

func (v *View) paneRelayoutProgress(c *ui.Context, area ui.Element, tab *workspaceTab, panes []panePlacement) float32 {
	const motion = "pane-relayout"
	relayout := &tab.relayout
	owner := ui.Local(area, "pane-relayout-tab", func() int { return -1 })
	if *owner != tab.id {
		*owner = tab.id
		if !relayout.pending {
			v.finishPaneRelayout(tab)
		}
	}
	if v.reduceMotion(c) || slices.Contains(relayout.entering, tab.Focused) {
		v.finishPaneRelayout(tab)
		return 1
	}
	if relayout.pending {
		workspaceBounds := v.workArea.Bounds(c)
		relayout.from = make(map[*remoteSession]ui.Rect, len(panes))
		for _, placement := range panes {
			session := placement.session
			if session.closing || slices.Contains(relayout.entering, session) {
				continue
			}
			visible := visiblePaneBounds(c, session, workspaceBounds)
			if visible.W > 0 && visible.H > 0 && visible != placement.rect {
				relayout.from[session] = visible
			}
		}
		relayout.pending = false
		area.Jump(motion, 0)
	}
	if len(relayout.from) == 0 {
		v.finishPaneRelayout(tab)
		return 1
	}
	animation := ui.Animation{Spring: uikit.Spring(v.tokens().Motion.Spring.Smooth)}
	progress := area.AnimateTo(motion, 1, v.positionAnimation(animation))
	if area.Settled(motion) {
		v.finishPaneRelayout(tab)
		return 1
	}
	return min(max(progress, 0), 1)
}

func visiblePaneBounds(c *ui.Context, session *remoteSession, workspaceBounds ui.Rect) ui.Rect {
	visible := session.frame.Bounds(c)
	visible.X -= workspaceBounds.X
	visible.Y -= workspaceBounds.Y
	return visible
}

func (v *View) setPaneZoom(tab *workspaceTab, maximized bool) {
	t := v.tokens()
	if tab == nil || tab.Maximized == maximized {
		return
	}
	tab.Maximized, tab.zoomFrom, tab.zoomPane = maximized, tab.zoomMix, nil
	v.markPaneLayout(tab, t.Motion.Duration.Zoom)
}

func (v *View) togglePaneZoom(c *ui.Context, tab *workspaceTab, session *remoteSession) {
	visible := visiblePaneBounds(c, session, v.workArea.Bounds(c))
	v.focusSession(tab, session)
	v.setPaneZoom(tab, !tab.Maximized)
	if visible.W > 0 && visible.H > 0 {
		tab.zoomPane, tab.zoomBounds = session, visible
	}
}

func (v *View) zoomProgress(c *ui.Context, area ui.Element, tab *workspaceTab) float32 {
	const motion = "pane-zoom"
	target := float32(0)
	if tab.Maximized {
		target = 1
	}
	owner := ui.Local(area, "pane-zoom-tab", func() int { return -1 })
	focusChanged := tab.zoomPane != nil && tab.zoomPane != tab.Focused
	if *owner != tab.id || v.reduceMotion(c) || focusChanged {
		*owner = tab.id
		tab.zoomMix, tab.zoomPane = area.Jump(motion, target), nil
		return 1
	}
	animation := ui.Animation{Spring: uikit.Spring(v.tokens().Motion.Spring.Smooth)}
	tab.zoomMix = min(max(area.AnimateTo(motion, target, v.positionAnimation(animation)), 0), 1)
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

func (v *View) paneMotion(c *ui.Context, pane ui.Element, tab *workspaceTab, placement panePlacement) {
	t := v.tokens()
	session := placement.session
	reduced := v.reduceMotion(c)
	if reduced {
		session.revealing = false
	}
	if v.resizing != nil {
		return
	}
	animation := ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)}
	if tab.layoutDuration == t.Motion.Duration.Zoom {
		spring := uikit.Spring(t.Motion.Spring.Smooth)
		// Settle at subpixel distance so the terminal can adopt its final grid promptly.
		spring.Precision = .5
		animation = ui.Animation{Spring: spring}
	}
	animation = v.positionAnimation(animation)
	transition := ui.ElementTransition{Position: true, Size: true, Animation: &animation}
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

func (v *View) paneReveal(c *ui.Context, card ui.Element, session *remoteSession, background ui.Color) {
	if !session.revealing {
		return
	}
	t := v.tokens()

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
			p.AnimationFrame()
		})
	})
}

func (v *View) terminalDivider(c *ui.Context, node *terminalLayout, parent ui.Rect) ui.Element {
	t := v.tokens()
	edge := ui.Box(c).Key(node).Absolute().ZIndex(1).
		Center().Focusable().FocusRing(false).Role(ui.RoleSplitter).Label(locales.T("messageResizeTerminalPanes"))
	dx, dy, held := edge.Dragged()
	axis, delta := parent.W-uikit.WorkspaceGap, dx
	edge.Cursor(ui.CursorResizeEW)
	if node.Stacked {
		edge.Cursor(ui.CursorResizeNS)
		axis, delta = parent.H-uikit.WorkspaceGap, dy
	}
	move := func(distance float32) bool {
		if distance == 0 || axis <= 0 {
			return false
		}
		a, b := minimumLayoutSize(node.First, t), minimumLayoutSize(node.Second, t)
		firstMin, secondMin := a.X, b.X
		if node.Stacked {
			firstMin, secondMin = a.Y, b.Y
		}
		current := clampSplitRatio(node.Ratio, axis, firstMin, secondMin)
		next := clampSplitRatio(current+distance/axis, axis, firstMin, secondMin)
		if next == current {
			return false
		}
		node.Ratio = next
		return true
	}
	if held {
		if move(delta) {
			v.resizing = node
		}
	} else if v.resizing == node {
		v.resizing = nil
		v.notifyWorkspaceChanged()
		c.AnimationFrame()
	}
	if tab := v.currentTab(); !held && tab != nil && !tab.workspaceResizedAt.Equal(c.Now()) {
		animation := v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)})
		edge.Transition(ui.ElementTransition{Position: true, Size: true, Animation: &animation})
	}
	if edge.DoubleClicked() {
		node.Ratio = .5
		if tab := v.currentTab(); tab != nil {
			v.markPaneLayout(tab, t.Motion.Duration.PaneEnter)
		}
		v.notifyWorkspaceChanged()
	}
	if edge.Focused() {
		var direction float32
		if edge.Shortcut(0, ui.KeyLeft) || edge.Shortcut(0, ui.KeyUp) {
			direction = -1
		}
		if edge.Shortcut(0, ui.KeyRight) || edge.Shortcut(0, ui.KeyDown) {
			direction = 1
		}
		if move(direction * t.Size.DividerKeyboardStep) {
			if tab := v.currentTab(); tab != nil {
				v.markPaneLayout(tab, t.Motion.Duration.PaneEnter)
			}
			v.notifyWorkspaceChanged()
		}
	}
	target := float32(0)
	if edge.Hovered() || held || edge.FocusVisible() {
		target = 1
	}
	edge.Children(func() { uikit.SplitterHandle(c, edge, target, held, node.Stacked) })
	return edge
}
