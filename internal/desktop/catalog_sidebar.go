package desktop

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func (a *app) catalogTransition(kind catalogDragKind) ui.ElementTransition {
	t := theme.Current()
	animation := a.catalogDisplaceAnimation()
	if d := a.page().catalogDrag; d != nil && d.kind == catalogGroupDrag && kind == catalogHostDrag {
		duration := t.Motion.Duration.Collapse
		if d.phase != catalogDragging {
			duration = t.Motion.Duration.Restore
		}
		animation = a.positionAnimation(uikit.Tween(duration))
	}
	return ui.ElementTransition{
		Position: true, Size: true, Animation: &animation,
		Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true},
	}
}

func (a *app) catalogList(c *ui.Context) {
	viewport := ui.Box(c).Key("catalog-viewport").Grow(1).MinHeight(0).Clip()
	viewport.Children(func() {
		content := ui.Scroll(c.Key("session-list")).TrackScroll(&a.page().catalogScroll).Fill().MinHeight(0).Padding(2, 8).Children(func() {
			ui.Column(c).Key("catalog-items").FillWidth().Children(func() {
				a.page().catalogSlots = a.catalogPlan(c)
				for i, slot := range a.page().catalogSlots {
					gap := float32(2)
					if slot.key.kind == catalogGroupDrag {
						gap = 10
						if i == 0 {
							gap = 0
						}
					}
					if slot.placeholder {
						a.catalogPlaceholder(c, slot).Margin(gap, 0, 0, 0)
						continue
					}
					item := a.catalogItem(c, slot).Margin(gap, 0, 0, 0)
					if slot.key.kind == catalogGroupDrag {
						if bounds := item.Bounds(); bounds.W > 0 && bounds.H > 0 {
							a.page().catalogSlots[i].headerRect = bounds
						}
					}
				}
				if d := a.page().catalogDrag; d != nil && d.phase == catalogDragging {
					// Keep the actual pressed node alive, under the same parent/key,
					// while the placeholder alone takes part in the preview layout.
					built := slices.ContainsFunc(a.page().catalogSlots, func(slot catalogSlot) bool {
						return slot.key == d.key && !slot.placeholder
					})
					if !built {
						slot := catalogSlot{key: d.key, group: d.group, rect: d.origin}
						a.catalogItem(c, slot).Absolute().Left(0).Top(d.originContentY).FillWidth().Margin(0)
					}
					if d.kind == catalogGroupDrag && d.collapseFrames < 2 {
						// Prime every row's collapse Exit before removing it, including
						// rows built before the source header in the first drag frame.
						newFrame := d.collapseFrames == 0 || !c.Now().Equal(d.collapseSample)
						if newFrame {
							d.collapseFrames++
							d.collapseSample = c.Now()
						}
						c.AnimationFrame()
					}
				}
				if len(a.page().catalogSlots) == 0 && strings.TrimSpace(a.page().query) != "" {
					uikit.EmptyMessage(c, locales.T("messageNoMatchingHosts"), uikit.EmptyCatalogSearch)
				}
			})
		})
		uikit.Scrollbars(c, viewport, content, &a.page().catalogScroll, uikit.ScrollbarProps{
			Label: locales.T("messageSessionSidebarScrollbar"), State: &a.page().catalogScrollbar,
		})
	})
	if a.section == sectionSSH {
		a.syncCatalogWorkspacePreview(c)
	}
}

func (a *app) catalogItem(c *ui.Context, slot catalogSlot) ui.Element {
	var row ui.Element
	if slot.key.kind == catalogGroupDrag {
		row = a.catalogHeader(c, slot)
	} else {
		row = a.catalogHostRow(c, slot)
	}
	d := a.page().catalogDrag
	if d != nil && d.key == slot.key && !d.finished {
		row.Opacity(0)
	} else {
		row.Transition(a.catalogTransition(slot.key.kind))
	}
	return row
}

func (a *app) catalogPlaceholder(c *ui.Context, slot catalogSlot) ui.Element {
	t := theme.Current()
	animation := a.catalogDisplaceAnimation()
	row := uikit.CatalogPlaceholder(c, "catalog-placeholder", slot.rect.H, ui.ElementTransition{
		Position: true, Size: true, Animation: &animation, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true},
	})
	background := uikit.Color(t.Color.Fill.Placeholder)
	shadow := t.Shadow.Placeholder
	if a.page().catalogDrag.placeholderReady && containsCatalogPoint(a.page().catalogScroll.Bounds(c), a.pointer) {
		background = uikit.Color(t.Color.Accent.Tint06)
		shadow = t.Shadow.PlaceholderAccent
	}
	uikit.StyleCatalogPlaceholder(row, background, shadow, catalogColorAnimation())
	if !a.page().catalogDrag.placeholderReady {
		a.page().catalogDrag.placeholderReady = true
		c.AnimationFrame()
	}
	return row
}

func (a *app) catalogHeader(c *ui.Context, slot catalogSlot) ui.Element {
	group := slot.group
	expanded := a.catalogExpanded(group)
	count := a.catalogModeCount(group.hosts)
	arrowAnimation := a.catalogDisplaceAnimation()
	result := uikit.SiderGroup(c, uikit.SiderGroupProps{
		Key: slot.key, Title: group.name, Open: &expanded, Count: count,
		Chevron: chevronIcon, Motion: a.motion(c),
		ArrowAnimation: &arrowAnimation, DeferPresentation: true,
	})
	header := result.Root
	// The existing source is tracked before any hover, count, or landing styling.
	a.trackCatalogDrag(c, header, slot)
	highlight := a.page().catalogDrag != nil && a.page().catalogDrag.phase == catalogDragging &&
		a.page().catalogDrag.kind == catalogHostDrag && a.page().catalogDrag.hoverGroup == group
	motion := a.catalogMotion(slot.key)
	if count != motion.count {
		motion.down, motion.count = count < motion.count, count
	}
	result.Present(c, uikit.SiderGroupPresentation{
		Highlighted: highlight, DisableToggle: a.page().catalogDrag != nil, CountDown: motion.down,
	})
	if result.Toggled {
		a.page().lastGroup = group
		groupID := group.stableID
		nextCollapsed := !a.groupCollapsed(group)
		a.commitCatalogMoveAsync(
			func() error { return a.catalogSvc().SetGroupCollapsed(groupID, nextCollapsed) },
			func(err error) { a.persistenceNotice(locales.Fn("messageUnableToSaveGroupState"), err) },
		)
	}
	var menu []uikit.MenuEntry
	if a.page().catalogDrag == nil {
		menu = a.catalogGroupMenu(c, group)
	}
	uikit.ContextMenuOn(c, header, menu, a.motion(c))
	if highlight && a.groupCollapsed(group) && !a.page().catalogDrag.autoExpanded[group] {
		header.Children(func() {
			uikit.SiderGroupExpand(c, a.page().catalogDrag.hoverStarted, a.reduceMotion(c))
		})
	}
	return header
}

func (a *app) catalogGroupMenu(c *ui.Context, group *hostGroup) []uikit.MenuEntry {
	addLabel := locales.T("messageAddHost")
	if group.scope == sectionFiles {
		addLabel = locales.T("messageAddSite")
	}
	return []uikit.MenuEntry{
		{ID: "add", Label: addLabel, Icon: uikit.IconPlus, OnChoose: func() {
			a.page().lastGroup = group
			a.startHostDraft()
		}},
		{ID: "new-group", Label: locales.T("messageNewGroup"), Icon: uikit.IconFolder, OnChoose: a.startGroupDraft},
		{ID: "rename-group", Label: locales.T("messageRenameGroup"), Icon: uikit.IconEdit, OnChoose: func() {
			a.startGroupRename(group)
		}},
		{ID: "before-delete", Separator: true},
		{ID: "delete-group", Label: locales.T("messageDeleteGroup"), Icon: uikit.IconTrash, Danger: true,
			Disabled: a.groupDeleteDestination(group) == nil, OnChoose: func() {
				a.page().groupDelete = group
				a.page().groupRename = nil
				a.page().groupDialogOpen = true
			}},
	}
}

func (a *app) catalogHostMenu(c *ui.Context, id hostID) []uikit.MenuEntry {
	h, ok := a.hostByID(id)
	if !ok {
		return nil
	}
	connectLabel, editLabel, deleteLabel := locales.T("messageConnectHost"), locales.T("messageEditHost"), locales.T("messageDeleteHost")
	if a.section == sectionFiles {
		connectLabel, editLabel, deleteLabel = locales.T("messageConnectSite"), locales.T("messageEditSite"), locales.T("messageDeleteSite")
	}
	menu := []uikit.MenuEntry{
		{ID: "connect", Label: connectLabel, Icon: uikit.IconTerminal, OnChoose: func() {
			a.openCatalogHost(id)
			if a.section == sectionFiles {
				session := a.currentFileSession()
				if session.state == disconnected || session.state == connectionFailed {
					a.reconnectFileSession(session)
				}
			}
		}},
		{ID: "after-connect", Separator: true},
		{ID: "edit", Label: editLabel, Icon: uikit.IconEdit, OnChoose: func() {
			for _, group := range a.catalogGroups() {
				if slices.Contains(group.hosts, id) {
					a.page().lastGroup = group
					break
				}
			}
			a.startEditHostDraft(id)
		}},
		{ID: "copy", Label: locales.T("messageCopyAddress"), Icon: uikit.IconCopy, OnChoose: func() {
			address := fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port)
			if a.section == sectionFiles {
				protocol := "sftp"
				if h.protocol == "ftp" {
					protocol = "ftp"
				}
				address = protocol + "://" + address
			}
			mygo.Clipboard.WriteText(address)
		}},
		{ID: "before-delete", Separator: true},
		{ID: "delete", Label: deleteLabel, Icon: uikit.IconTrash, Danger: true, OnChoose: func() {
			a.page().draft = hostDraft{id: id, name: h.name, deleting: true, deleteProfileID: h.session.ID}
			a.page().addHostOpen = true
		}},
	}
	if h.protocol == "" || h.protocol == "sftp" {
		label := locales.T("messageQuickAddToSftp")
		if h.protocol == "sftp" {
			label = locales.T("messageQuickAddToSsh")
		}
		menu = slices.Insert(menu, 3, uikit.MenuEntry{
			ID: "add-other-protocol", Label: label, Icon: uikit.IconPlus,
			OnChoose: func() {
				// Finish building the source catalog before switching its page state.
				a.window.Update(func() { a.startOtherProtocolDraft(id) })
			},
		})
	}
	return menu
}

func (a *app) catalogHostRow(c *ui.Context, slot catalogSlot) ui.Element {
	t := theme.Current()
	id := slot.key.host
	h, ok := a.hostByID(id)
	if !ok {
		return ui.Box(c)
	}
	_, system := a.hostSystem(h)
	result := uikit.SiderRow(c, uikit.SiderRowProps{
		Key: slot.key, Title: h.name, Subtitle: h.user + "@" + h.address, Description: system,
		Logo: func() { a.catalogHostIcon(c, id) }, DragValue: hostDrag{id: id, group: slot.group},
		DeferPresentation: true, Motion: a.motion(c),
	})
	row := result.Root
	if row.Clicked() {
		a.page().lastGroup = slot.group
	}
	// Presentation reuses this same source after the custom drag controller runs.
	a.trackCatalogDrag(c, row, slot)
	animation := catalogColorAnimation()
	flashing := a.page().catalogFlash != nil && *a.page().catalogFlash == slot.key
	seeding := flashing && a.page().catalogFlashSeed > 0
	if flashing {
		animation = ui.Animation{Duration: t.Motion.Duration.Flash, Ease: uikit.Easing(t.Motion.Easing.Out)}
		if seeding {
			animation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
		}
	}
	if a.page().catalogDrag == nil {
		result.SetMenu(a.catalogHostMenu(c, id))
	}
	result.Present(c, uikit.SiderRowPresentation{
		InteractionDisabled: a.page().catalogDrag != nil, Flashing: flashing, Seeding: seeding, Animation: &animation,
	})
	if seeding {
		if result.Seeded {
			a.page().catalogFlashSeed = 0
			a.page().catalogFlashUntil = c.Now().Add(t.Motion.Duration.Flash)
		}
		c.AnimationFrame()
	}
	if result.Open {
		a.openCatalogHost(id)
	}
	return row
}

func (a *app) catalogHostContents(c *ui.Context, id hostID) {
	h, ok := a.hostByID(id)
	if !ok {
		return
	}
	a.catalogHostIcon(c, id)
	uikit.SiderRowLabel(c, h.name, h.user+"@"+h.address)
}

func (a *app) catalogDragPreview(c *ui.Context) {
	t := theme.Current()
	d := a.page().catalogDrag
	if d == nil || d.finished {
		return
	}
	if d.workspacePreview != nil && a.drag == d.workspacePreview {
		return
	}
	// This root sibling sits above the clipped sidebar and never takes layout
	// space or pointer input. The native source node only drives the gesture.
	ghost := uikit.DragLift(c, d, ui.Point{X: d.origin.W, Y: d.origin.H})
	scale, shadow := float32(1), float32(0)
	if d.phase == catalogDragging {
		ghost.Left(d.origin.X).Top(d.visualY)
		if !c.Now().Equal(d.started) {
			scale, shadow = t.Motion.Drag.LiftScale, 1
		}
	} else {
		animation := a.catalogLandingAnimation()
		if d.phase == catalogCanceling {
			animation = a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
		}
		animation.Spring.Velocity = d.velocityY
		ghost.Left(d.settleBase.X).Top(d.settleBase.Y).Width(d.settleBase.W).
			Draggable(&d.offset, ui.DraggableOptions{Axis: ui.Vertical, Animation: animation})
		if d.settleSeed {
			d.settleSeed = false
			d.offset = ui.Point{}
			c.AnimationFrame()
		} else if !ghost.Transitioning() && c.Now().Sub(d.settleStarted) >= t.Motion.Duration.Lift {
			d.finished = true
			if d.phase == catalogSettling && d.kind == catalogHostDrag {
				key := d.key
				a.page().catalogFlash, a.page().catalogFlashSeed = &key, 2
				a.page().catalogFlashUntil = c.Now().Add(t.Motion.Duration.Flash)
			}
			c.AnimationFrame()
		}
		dragOffset := ghost.DragOffset()
		if !d.finished {
			if remaining := t.Motion.Duration.Lift - c.Now().Sub(d.settleStarted); remaining > 0 {
				c.After(remaining)
			} else if ghost.Transitioning() && dragOffset == (ui.Point{}) {
				// AnimatePose settles without scheduling a build and Transitioning()
				// lags one frame; wake once more when Draggable is already at rest.
				c.AnimationFrame()
			}
		}
	}
	if a.reduceMotion(c) {
		scale = 1
	}
	returningGroup := d.kind == catalogGroupDrag && d.phase != catalogDragging
	if returningGroup {
		// Keep the return spring's position, but stop presenting a lifted stack
		// once the real list has restored this group's expanded state.
		ghost.AnimatePose(ui.Pose{Scale: 1}, ui.Animation{Duration: t.Motion.Duration.InstantNonzero})
	} else {
		lift := a.positionAnimation(uikit.Tween(t.Motion.Duration.Lift))
		uikit.StyleDragLift(c, ghost, uikit.DragLiftProps{Scale: scale, Shadow: shadow,
			Animation: lift, Motion: a.motion(c)})
	}
	ghost.Children(func() {
		if d.kind == catalogGroupDrag && !returningGroup {
			// Paint the sheets before the front card so their shadows remain behind it.
			for _, offset := range []float32{6, 6 / 2} {
				uikit.DragLiftSheet(c, offset, d.origin.H)
			}
		}
		card := uikit.DragLiftCard(c)
		if returningGroup {

			card.Background(ui.Transparent).Padding(0, 8).Gap(4)
		}
		card.Children(func() {
			if d.kind == catalogHostDrag {
				a.catalogHostContents(c, d.host.id)
				return
			}
			uikit.DragGroupLabel(c, d.group.name, a.catalogModeCount(d.group.hosts), chevronIcon,
				uikit.DragGroupLabelProps{Dragging: !returningGroup, Expanded: a.catalogExpanded(d.group)})
		})
	})
}

func (a *app) catalogDisplaceAnimation() ui.Animation {
	return a.positionAnimation(ui.Animation{Spring: uikit.Spring(theme.Current().Motion.Spring.Displace)})
}

func (a *app) catalogLandingAnimation() ui.Animation {
	return a.positionAnimation(ui.Animation{Spring: uikit.Spring(theme.Current().Motion.Spring.Drop)})
}

func catalogColorAnimation() ui.Animation {
	return uikit.Tween(theme.Current().Motion.Duration.Focus)
}

type catalogDragKind uint8

const (
	catalogHostDrag catalogDragKind = iota
	catalogGroupDrag
)

type catalogDragPhase uint8

const (
	catalogDragging catalogDragPhase = iota
	catalogSettling
	catalogCanceling
)

type catalogKey struct {
	kind  catalogDragKind
	host  hostID
	group string
}

func catalogHostKey(id hostID) catalogKey {
	return catalogKey{kind: catalogHostDrag, host: id}
}

func catalogGroupKey(group *hostGroup) catalogKey {
	if group.stableID != "" {
		return catalogKey{kind: catalogGroupDrag, group: group.stableID}
	}
	return catalogKey{kind: catalogGroupDrag, group: strconv.Itoa(group.id)}
}

type catalogItemMotion struct {
	offset ui.Point
	count  int
	down   bool
}

type catalogSlot struct {
	key         catalogKey
	group       *hostGroup
	rect        ui.Rect
	headerRect  ui.Rect
	placeholder bool
}

type catalogDragState struct {
	kind             catalogDragKind
	phase            catalogDragPhase
	key              catalogKey
	host             hostDrag
	group            *hostGroup
	origin           ui.Rect
	originContentY   float32
	visualY          float32
	velocityY        float32
	targetGroup      *hostGroup
	targetIndex      int // Index after removing the source, in the unfiltered group.
	held             bool
	pressed          bool
	released         bool
	awaitingRelease  bool
	externalDrop     bool
	started          time.Time
	lastFrame        time.Time
	hoverGroup       *hostGroup
	hoverStarted     time.Time
	autoExpanded     map[*hostGroup]bool
	offset           ui.Point
	settleSeed       bool
	settleBase       ui.Rect
	settleStarted    time.Time
	finished         bool
	placeholderReady bool
	collapseFrames   int
	collapseSample   time.Time
	workspacePreview *paneDragState
}

func (a *app) catalogMotion(key catalogKey) *catalogItemMotion {
	if a.page().catalogItems == nil {
		a.page().catalogItems = map[catalogKey]*catalogItemMotion{}
	}
	if a.page().catalogItems[key] == nil {
		a.page().catalogItems[key] = &catalogItemMotion{}
	}
	return a.page().catalogItems[key]
}

func (a *app) beginCatalogFrame(c *ui.Context) {
	if a.page().catalogFlash != nil && !a.page().catalogFlashUntil.IsZero() && !c.Now().Before(a.page().catalogFlashUntil) {
		a.page().catalogFlash = nil
		a.page().catalogFlashSeed, a.page().catalogFlashUntil = 0, time.Time{}
	}
	d := a.page().catalogDrag
	if d == nil {
		return
	}
	d.held, d.pressed, d.released = false, false, false
	if d.phase == catalogDragging && c.Shortcut(0, ui.KeyEscape) {
		a.settleCatalogDrag(c, false)
	}
}

func (a *app) catalogHostTransfer() (hostDrag, bool, bool) {
	d := a.page().catalogDrag
	if d == nil || d.kind != catalogHostDrag || d.phase != catalogDragging {
		return hostDrag{}, false, false
	}
	return d.host, true, d.released
}

func (a *app) syncCatalogWorkspacePreview(c *ui.Context) {
	t := theme.Current()
	d := a.page().catalogDrag
	if d == nil || d.kind != catalogHostDrag || d.phase != catalogDragging {
		return
	}
	if containsCatalogPoint(a.page().catalogScroll.Bounds(c), a.pointer) {
		if d.workspacePreview != nil && a.drag == d.workspacePreview {
			a.drag = nil
		}
		return
	}
	if d.workspacePreview == nil {
		endpoint, _ := a.hostByID(d.host.id)
		session := &remoteSession{
			host: d.host.id, endpoint: endpoint, state: disconnected,
		}
		d.workspacePreview = &paneDragState{
			kind: dragHost, session: session, origin: d.origin, detached: true,
			grab: ui.Point{X: t.Size.DragGrabX, Y: t.Size.DragGrabY}, order: []*workspaceTab{},
		}
	}
	a.drag, a.dragSeen = d.workspacePreview, d.held
}

func (a *app) trackCatalogDrag(c *ui.Context, row ui.Element, slot catalogSlot) {
	t := theme.Current()
	motion := a.catalogMotion(slot.key)
	d := a.page().catalogDrag
	active := d != nil && d.key == slot.key
	_, _, held := row.Dragged()
	_, releaseVelocityY, released := row.DragEnded()
	settlingSource := active && d.phase != catalogDragging
	blockGesture := settlingSource && d.awaitingRelease
	if settlingSource {
		d.pressed = held
		if blockGesture && !held {
			d.awaitingRelease = false
		}
	}
	idle := !held && !released
	options := ui.DraggableOptions{Axis: ui.Vertical, Animation: a.catalogLandingAnimation()}
	if idle || blockGesture {
		// Only the root overlay animates a landing or return. Keep the native
		// gesture current, and clear its own offset before another press catches it.
		motion.offset = ui.Point{}
		options.Bounds, options.Rigid = &ui.Rect{}, true
		options.Animation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	}
	// MyGo exposes neither a threshold nor a hold delay in DraggableOptions.
	row.Draggable(&motion.offset, options)
	offset := row.DragOffset()
	if settlingSource && (blockGesture || idle) {
		return
	}
	dragging := row.Dragging()
	// DragOffset also includes spring motion after release. Only an actual
	// release can identify a quick drag that began and ended between builds.
	continuing := active && !settlingSource
	endedDrag := released && (continuing || offset.Y != 0)
	if !dragging && !endedDrag {
		return
	}
	if d != nil && d.phase != catalogDragging {
		// A new gesture takes over from a previous landing or return flight.
		a.catalogMotion(d.key).offset = ui.Point{}
		a.page().catalogDrag, d = nil, nil
	}
	if d == nil {
		if a.drag != nil && a.drag.phase != dragActive {
			a.drag = nil
		}
		origin := row.Bounds()
		viewport := a.page().catalogScroll.Bounds(c)
		d = &catalogDragState{
			kind: slot.key.kind, key: slot.key, group: slot.group,
			origin: origin, originContentY: origin.Y - viewport.Y - 2 + a.page().catalogScroll.Y,
			visualY:     origin.Y + offset.Y,
			targetGroup: slot.group, started: c.Now(), lastFrame: c.Now(),
			autoExpanded: map[*hostGroup]bool{},
		}
		if d.kind == catalogHostDrag {
			d.host = hostDrag{id: slot.key.host, group: slot.group}
			if slot.group != nil {
				d.targetIndex = max(0, slices.Index(slot.group.hosts, d.host.id))
			}
		} else {
			d.targetIndex = max(0, slices.Index(a.catalogGroups(), slot.group))
			if a.reduceMotion(c) {
				d.collapseFrames = 2
			}
		}
		a.page().catalogDrag = d
		c.AnimationFrame()
	}
	if d.key == slot.key && d.phase == catalogDragging {
		d.held, d.pressed, d.released = dragging, dragging, released
		if dragging {
			row.Cursor(ui.CursorGrabbing)
			_, d.velocityY = row.DragVelocity()
		} else {
			d.velocityY = releaseVelocityY
		}
		// The source remains anchored in content coordinates while the scroll
		// moves beneath it. Its gesture offset is independent of preview order.
		d.visualY = d.origin.Y + offset.Y
	}
}

func (a *app) catalogExpanded(group *hostGroup) bool {
	d := a.page().catalogDrag
	if d != nil && d.phase == catalogDragging {
		if d.kind == catalogGroupDrag && d.collapseFrames >= 2 {
			return false
		}
		if d.autoExpanded[group] {
			return true
		}
	}
	return !a.groupCollapsed(group) || strings.TrimSpace(a.page().query) != ""
}

func (a *app) catalogMatches(group *hostGroup, id hostID) bool {
	if group == nil {
		return false
	}
	h, ok := a.hostByID(id)
	if !ok {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(a.page().query))
	if !a.catalogModeMatches(h) {
		return false
	}
	style, system := a.hostSystem(h)
	text := h.name + " " + h.user + " " + h.address + " " + style.name + " " + system + " " + group.name
	return strings.Contains(strings.ToLower(text), query)
}

func (a *app) catalogPreviewHosts(group *hostGroup) []hostID {
	if group == nil {
		return nil
	}
	ids := slices.Clone(group.hosts)
	d := a.page().catalogDrag
	if d != nil && d.kind == catalogHostDrag && d.phase == catalogDragging && group == d.host.group {
		if index := slices.Index(ids, d.host.id); index >= 0 {
			ids = slices.Delete(ids, index, index+1)
		}
	}
	return ids
}

// Every header and host is a sibling of the same Column. MyGo keys include
// their parent; nesting hosts in group columns would lose identity across groups.
func (a *app) catalogPlan(c *ui.Context) []catalogSlot {
	t := theme.Current()
	viewport := a.page().catalogScroll.Bounds(c)
	y := viewport.Y + 2 - a.page().catalogScroll.Y
	width := max(0, viewport.W-2*8)
	slots := []catalogSlot{}
	d := a.page().catalogDrag
	draggingGroup := d != nil && d.phase == catalogDragging && d.kind == catalogGroupDrag
	groups := a.catalogGroups()
	if draggingGroup {
		if index := slices.Index(groups, d.group); index >= 0 {
			groups = slices.Delete(groups, index, index+1)
			pos := min(max(d.targetIndex, 0), len(groups))
			groups = slices.Insert(groups, pos, d.group)
		}
	}
	for _, group := range groups {
		ids := a.catalogPreviewHosts(group)
		visible := slices.ContainsFunc(group.hosts, func(id hostID) bool { return a.catalogMatches(group, id) })
		if !visible && strings.TrimSpace(a.page().query) != "" && (d == nil || d.targetGroup != group) {
			continue
		}
		if len(slots) > 0 {
			y += 10
		}
		slot := catalogSlot{
			key: catalogGroupKey(group), group: group,
			rect:        ui.Rect{X: viewport.X + 8, Y: y, W: width, H: t.Size.GroupRow},
			placeholder: draggingGroup && group == d.group,
		}
		slot.headerRect = slot.rect
		slots = append(slots, slot)
		y += t.Size.GroupRow
		if !a.catalogExpanded(group) {
			continue
		}
		for position := 0; position <= len(ids); position++ {
			if d != nil && d.phase == catalogDragging && d.kind == catalogHostDrag &&
				d.targetGroup == group && d.targetIndex == position {
				y += 2
				slots = append(slots, catalogSlot{
					key: d.key, group: group, placeholder: true,
					rect: ui.Rect{X: viewport.X + 8, Y: y, W: width, H: t.Size.CatalogRowHeight},
				})
				y += t.Size.CatalogRowHeight
			}
			if position == len(ids) || !a.catalogMatches(group, ids[position]) {
				continue
			}
			y += 2
			slots = append(slots, catalogSlot{
				key: catalogHostKey(ids[position]), group: group,
				rect: ui.Rect{X: viewport.X + 8, Y: y, W: width, H: t.Size.CatalogRowHeight},
			})
			y += t.Size.CatalogRowHeight
		}
	}
	return slots
}

func containsCatalogPoint(r ui.Rect, p ui.Point) bool {
	return p.X >= r.X && p.X <= r.X+r.W && p.Y >= r.Y && p.Y <= r.Y+r.H
}

func (a *app) updateCatalogDestination(c *ui.Context) {
	d := a.page().catalogDrag
	if d == nil {
		return
	}
	if !containsCatalogPoint(a.page().catalogScroll.Bounds(c), a.pointer) {
		d.hoverGroup, d.hoverStarted = nil, time.Time{}
		return
	}
	// The first drag frame still has the pre-drag slots. Exclude the source
	// by its key even before the preview replaces it with a placeholder.
	if d.kind == catalogGroupDrag {
		groups := a.catalogGroups()
		if from := slices.Index(groups, d.group); from >= 0 {
			groups = slices.Delete(groups, from, from+1)
		}
		index := min(max(d.targetIndex, 0), len(groups))
		for _, slot := range a.page().catalogSlots {
			if slot.placeholder || slot.key == d.key {
				continue
			}
			if slot.key.kind != catalogGroupDrag {
				continue
			}
			candidate := slices.Index(groups, slot.group)
			if candidate < 0 {
				continue
			}
			if a.pointer.Y < slot.rect.Y+slot.rect.H/2 {
				index = min(index, candidate)
				break
			}
			index = max(index, candidate+1)
		}
		d.targetIndex = index
		return
	}
	var group *hostGroup
	var header *hostGroup
	var first *hostGroup
	var firstY, groupY float32
	for _, slot := range a.page().catalogSlots {
		if slot.key.kind != catalogGroupDrag {
			continue
		}
		if first == nil || slot.headerRect.Y < firstY {
			first, firstY = slot.group, slot.headerRect.Y
		}
		above := slot.headerRect.Y <= a.pointer.Y
		if above && (group == nil || slot.headerRect.Y >= groupY) {
			group, groupY = slot.group, slot.headerRect.Y
		}
		if containsCatalogPoint(slot.headerRect, a.pointer) {
			header = slot.group
		}
	}
	if header != nil {
		group = header
	}
	if group == nil {
		group = first
	}
	if group == nil {
		return
	}
	if d.hoverGroup != header {
		d.hoverGroup, d.hoverStarted = header, c.Now()
	}
	if header != nil && a.groupCollapsed(header) && !d.autoExpanded[header] {
		remaining := theme.Current().Motion.Duration.AutoExpand - c.Now().Sub(d.hoverStarted)
		if remaining <= 0 {
			d.autoExpanded[header] = true
		} else {
			c.After(remaining)
		}
	}
	ids := a.catalogPreviewHosts(group)
	position := len(ids)
	if header == nil && a.catalogExpanded(group) {
		// Keep the position among hidden rows until a visible neighbor's
		// midpoint is crossed; filtering alone must not reorder the catalog.
		if group == d.targetGroup {
			position = min(max(d.targetIndex, 0), len(ids))
		} else if group == d.host.group {
			if idx := slices.Index(group.hosts, d.host.id); idx >= 0 {
				position = min(idx, len(ids))
			}
		}
		for _, slot := range a.page().catalogSlots {
			if slot.placeholder || slot.key == d.key {
				continue
			}
			if slot.group != group || slot.key.kind != catalogHostDrag {
				continue
			}
			candidate := slices.Index(ids, slot.key.host)
			if candidate < 0 {
				continue
			}
			if a.pointer.Y < slot.rect.Y+slot.rect.H/2 {
				position = min(position, candidate)
				break
			}
			position = max(position, candidate+1)
		}
	}
	d.targetGroup, d.targetIndex = group, position
}

func (a *app) scrollCatalogDrag(c *ui.Context) {
	t := theme.Current()
	d := a.page().catalogDrag
	now := c.Now()
	// A drag can sit idle between frames. Do not apply that time as one scroll step.
	dt := float32(min(now.Sub(d.lastFrame), 2*t.Motion.Duration.FrameInterval).Seconds())
	d.lastFrame = now
	r := a.page().catalogScroll.Bounds(c)
	if !containsCatalogPoint(r, a.pointer) {
		return
	}
	zone := t.Motion.Drag.AutoScrollZone
	var depth float32
	if a.pointer.Y < r.Y+zone {
		depth = -min(1, (r.Y+zone-a.pointer.Y)/zone)
	} else if a.pointer.Y > r.Y+r.H-zone {
		depth = min(1, (a.pointer.Y-(r.Y+r.H-zone))/zone)
	}
	previous := a.page().catalogScroll.Y
	if depth == 0 || depth < 0 && previous <= 0 || depth > 0 && previous >= a.page().catalogScroll.MaxY {
		return
	}
	speed := t.Motion.Drag.AutoScrollMax * depth * depth
	if depth < 0 {
		speed = -speed
	}
	a.page().catalogScroll.Y = min(max(previous+speed*dt, 0), a.page().catalogScroll.MaxY)
	if a.page().catalogScroll.Y != previous {
		delta := a.page().catalogScroll.Y - previous
		for i := range a.page().catalogSlots {
			a.page().catalogSlots[i].rect.Y -= delta
			if a.page().catalogSlots[i].key.kind == catalogGroupDrag {
				a.page().catalogSlots[i].headerRect.Y -= delta
			}
		}
	}
	c.AnimationFrame()
}

func (a *app) finishCatalogDrag(c *ui.Context) {
	d := a.page().catalogDrag
	if d == nil {
		return
	}
	if d.phase != catalogDragging {
		if d.finished && !d.pressed {
			a.page().catalogDrag = nil
			c.AnimationFrame()
		}
		return
	}
	if d.held {
		a.scrollCatalogDrag(c)
		group, index, hover, expanded := d.targetGroup, d.targetIndex, d.hoverGroup, len(d.autoExpanded)
		a.updateCatalogDestination(c)
		if group != d.targetGroup || index != d.targetIndex || hover != d.hoverGroup || expanded != len(d.autoExpanded) {
			c.AnimationFrame()
		}
		return
	}
	if !d.released {
		a.settleCatalogDrag(c, false)
		return
	}
	inside := containsCatalogPoint(a.page().catalogScroll.Bounds(c), a.pointer)
	if inside && !d.externalDrop {
		// Recompute at the release point, including a final pointer move that
		// arrived in the same frame as the release.
		a.updateCatalogDestination(c)
	}
	a.settleCatalogDrag(c, inside && !d.externalDrop)
}

func (a *app) settleCatalogDrag(c *ui.Context, commit bool) {
	t := theme.Current()
	d := a.page().catalogDrag
	if d == nil {
		return
	}
	// Capture the preview landing slot while d.phase is still catalogDragging so
	// a queued save (when a prior catalog save is in flight) still settles to the
	// dropped slot instead of the pre-move order.
	previewBase, hasPreviewBase := d.origin, false
	if commit {
		for _, slot := range a.catalogPlan(c) {
			if slot.key == d.key {
				previewBase, hasPreviewBase = slot.rect, true
				break
			}
			if d.kind == catalogHostDrag && slot.group == d.targetGroup && slot.key.kind == catalogGroupDrag {
				previewBase, hasPreviewBase = ui.Rect{X: slot.rect.X, Y: slot.rect.Y, W: slot.rect.W, H: t.Size.CatalogRowHeight}, true
			}
		}
	}
	d.phase = catalogCanceling
	d.awaitingRelease = !d.released
	applied := false
	if commit {
		d.phase = catalogSettling
		a.queueCatalogMoveAsync(func() error {
			if d.kind == catalogHostDrag {
				if d.targetGroup != nil {
					if err := a.catalogSvc().MoveHost(string(d.host.id), d.targetGroup.stableID, d.targetIndex); err != nil {
						return err
					}
				}
			} else if d.group != nil {
				if err := a.catalogSvc().MoveGroup(d.group.stableID, d.targetIndex); err != nil {
					return err
				}
			}
			for group := range d.autoExpanded {
				if err := a.catalogSvc().SetGroupCollapsed(group.stableID, false); err != nil {
					return err
				}
			}
			applied = true
			return nil
		}, func(err error) {
			if err != nil {
				a.persistenceNotice(locales.Fn("messageUnableToSaveOrderPreviousPositionsRestored"), err)
				if a.page().catalogDrag == d {
					d.phase = catalogCanceling
					d.settleBase = d.origin
					d.offset = ui.Point{Y: d.visualY - d.origin.Y}
					d.settleSeed = true
					d.finished = false
					if a.window != nil {
						a.window.Invalidate()
					}
				}
				if a.page().catalogFlash != nil && *a.page().catalogFlash == d.key {
					a.page().catalogFlash = nil
				}
			}
		})
	}
	// Collapsed flags were never changed while dragging; cancellation simply
	// discards the temporary expansion map and preview order.
	d.hoverGroup, d.hoverStarted = nil, time.Time{}
	d.offset, d.settleSeed, d.settleStarted = ui.Point{}, true, c.Now()
	d.settleBase = d.origin
	if commit && !applied && hasPreviewBase {
		d.settleBase = previewBase
	} else {
		for _, slot := range a.catalogPlan(c) {
			if slot.key == d.key {
				d.settleBase = slot.rect
				break
			}
			if d.kind == catalogHostDrag && slot.group == d.targetGroup && slot.key.kind == catalogGroupDrag {
				d.settleBase = ui.Rect{X: slot.rect.X, Y: slot.rect.Y, W: slot.rect.W, H: t.Size.CatalogRowHeight}
			}
		}
	}
	d.offset.Y = d.visualY - d.settleBase.Y
	a.catalogMotion(d.key).offset = ui.Point{}
	if d.workspacePreview != nil && a.drag == d.workspacePreview {
		// The workspace preview handles returning to the source. A successful
		// drop restores the catalog row without starting a second row flight.
		if !d.externalDrop {
			a.drag.phase, a.drag.returnStarted = dragReturning, c.Now()
			a.drag.returnRect = d.settleBase
		}
		d.finished = true
	}
	c.AnimationFrame()
}
