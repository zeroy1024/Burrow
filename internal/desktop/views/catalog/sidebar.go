package catalogview

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

var (
	plusIcon       = uikit.IconSVG(uikit.IconPlus)
	searchIcon     = uikit.IconSVG(uikit.IconSearch)
	chevronIcon    = uikit.IconSVG(uikit.IconChevronDown)
	terminalIcon   = uikit.IconSVG(uikit.IconTerminal)
	infoIcon       = uikit.IconSVG(uikit.IconInfo)
	folderIcon     = uikit.IconSVG(uikit.IconFolder)
	folderLockIcon = uikit.IconSVG(uikit.IconFolderLock)
)

type sidebarMotionKey svccatalog.Scope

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
	kind    catalogDragKind
	hostID  string
	groupID string
}

func catalogHostKey(id string) catalogKey {
	return catalogKey{kind: catalogHostDrag, hostID: id}
}

func catalogGroupKey(groupID string) catalogKey {
	return catalogKey{kind: catalogGroupDrag, groupID: groupID}
}

type hostDrag struct {
	hostID  string
	groupID string
}

type catalogItemMotion struct {
	offset ui.Point
	count  int
	down   bool
}

type catalogSlot struct {
	key         catalogKey
	groupID     string
	rect        ui.Rect
	headerRect  ui.Rect
	placeholder bool
}

type catalogDragState struct {
	kind                   catalogDragKind
	phase                  catalogDragPhase
	key                    catalogKey
	host                   hostDrag
	groupID                string
	origin                 ui.Rect
	originContentY         float32
	visualY                float32
	velocityY              float32
	targetGroupID          string
	targetIndex            int // Index after removing the source, in the unfiltered group.
	held                   bool
	pressed                bool
	released               bool
	awaitingRelease        bool
	externalDrop           bool
	insideSidebar          bool
	workspacePreviewActive bool
	started                time.Time
	lastFrame              time.Time
	hoverGroupID           string
	hoverStarted           time.Time
	autoExpanded           map[string]bool
	offset                 ui.Point
	settleSeed             bool
	settleBase             ui.Rect
	settleStarted          time.Time
	finished               bool
	placeholderReady       bool
	collapseFrames         int
	collapseSample         time.Time
}

// BeginFrame prepares per-frame pointer tracking, landing flash expiration,
// and Escape-key cancellation for active catalog drags. Call once per frame
// before rendering the sidebar and workspace for scope.
func (v *View) BeginFrame(c *ui.Context, scope svccatalog.Scope) {
	scope = normalizeScope(scope)
	v.showCatalogLoadErrorIfNeeded()
	if root := c.Root(); root.Valid() {
		x, y, _ := root.PointerPosition()
		v.pointer = ui.Point{X: x, Y: y}
	}
	page := v.state(scope)
	if page.catalogFlash != nil && !page.catalogFlashUntil.IsZero() && !c.Now().Before(page.catalogFlashUntil) {
		page.catalogFlash = nil
		page.catalogFlashSeed, page.catalogFlashUntil = 0, time.Time{}
	}
	d := page.catalogDrag
	if d == nil {
		return
	}
	d.held, d.pressed, d.released = false, false, false
	if d.phase == catalogDragging && c.Shortcut(0, ui.KeyEscape) {
		v.settleCatalogDrag(c, scope, false)
	}
}

// AnimateSidebarShown advances the smooth spring animation for scope's sidebar
// collapse/expand transition on owner (typically the shell root element) and
// stores the current frame's visibility progress [0..1] for RenderSidebar and
// RenderSidebarResizeHandle.
func (v *View) AnimateSidebarShown(owner ui.Element, scope svccatalog.Scope) float32 {
	scope = normalizeScope(scope)
	t := v.tokens()
	page := v.state(scope)
	target := float32(1)
	if page.sidebarCollapsed {
		target = 0
	}
	spring := uikit.Spring(t.Motion.Spring.Smooth)
	spring.Precision = 0.002
	shown := owner.AnimateTo(sidebarMotionKey(scope), target, v.positionAnimation(ui.Animation{Spring: spring}))
	page.shown = shown
	page.shownAnimated = true
	return shown
}

func (v *View) currentShown(scope svccatalog.Scope) float32 {
	page := v.state(scope)
	if page.shownAnimated {
		return page.shown
	}
	if page.sidebarCollapsed {
		return 0
	}
	return 1
}

// RenderSidebar builds the catalog sidebar card, header, search bar, add menu,
// and scrollable group/host list for scope.
func (v *View) RenderSidebar(c *ui.Context, scope svccatalog.Scope) ui.Element {
	scope = normalizeScope(scope)
	width := v.SidebarWidth(scope)
	shown := v.currentShown(scope)

	sidebar := uikit.Card(c, v.themeEnv().CardProps(c, uikit.CardSidebar)).
		Key("sessions").Width(width * shown).Shrink(0).
		MarginEnd(8 * shown).Hidden(shown == 0)
	sidebar.Children(func() {
		v.sidebarContents(c, scope, shown)
	})
	return sidebar
}

// RenderSidebarResizeHandle builds the interactive resize gutter overlaid on
// the gap beside scope's sidebar. Call inside the workspace row after sibling
// content cards so the handle sits above both adjacent cards.
func (v *View) RenderSidebarResizeHandle(c *ui.Context, scope svccatalog.Scope) ui.Element {
	scope = normalizeScope(scope)
	t := v.tokens()
	page := v.state(scope)
	shown := v.currentShown(scope)
	label := locales.T("messageResizeSessionSidebar")
	if scope == svccatalog.ScopeFiles {
		label = locales.T("messageResizeSiteSidebar")
	}
	width := v.SidebarWidth(scope)
	edge := uikit.SidebarDivider(c, label, width*shown, shown)
	uikit.ResizeGutter(c, edge, &page.sidebarWidth, t.Size.SiderMinWidth, t.Size.SiderMaxWidth, false)
	return edge
}

// RenderDragOverlay finalizes active sidebar drag tracking and paints the
// lifted drag preview card above clipped containers. Call at the root column
// level after rendering the workspace row.
func (v *View) RenderDragOverlay(c *ui.Context, scope svccatalog.Scope) {
	scope = normalizeScope(scope)
	v.finishCatalogDrag(c, scope)
	v.catalogDragPreview(c, scope)
}

func (v *View) sidebarContents(c *ui.Context, scope svccatalog.Scope, shown float32) {
	page := v.state(scope)
	directoryLabel := locales.T("messageRemoteHostCatalog")
	searchLabel := locales.T("messageSearchHostsAddressesOrOperatingSystems")
	placeholder := locales.T("messageSearchHostsOrTags")
	title := locales.T("messageRemoteSessions")
	addLabel := locales.T("messageAddHost")
	if scope == svccatalog.ScopeFiles {
		directoryLabel = locales.T("messageFileSiteCatalog")
		searchLabel = locales.T("messageSearchSitesAddressesOrOperatingSystems")
		placeholder = locales.T("messageSearchSitesOrTags")
		title = locales.T("filesTitle")
		addLabel = locales.T("messageAddSite")
	}
	newBinding := v.shortcutBinding("session.new")
	newModifiers, newKey, _ := bindingToKey(newBinding)
	result := uikit.Sider(c, title, uikit.SiderProps{
		Motion:   v.motion(c),
		Label:    directoryLabel,
		AddLabel: locales.T("commonAdd"),
		AddIcon:  plusIcon,
		Query:    &page.query,
		Search: uikit.SearchProps{
			Label:       searchLabel,
			Placeholder: placeholder,
			Icon:        searchIcon,
			Handle:      &page.search,
			Kbd:         uikit.ShortcutDisplay(v.shortcutBinding("host.search")),
		},
		AddMenu: []uikit.MenuEntry{
			{ID: "new-group", Label: locales.T("messageNewGroup"), Icon: uikit.IconFolder, OnChoose: func() { v.startGroupDraft(scope) }},
			{
				ID: "new-host", Label: addLabel, Icon: uikit.IconPlus,
				Shortcut: uikit.ShortcutDisplay(newBinding), Modifiers: newModifiers, ShortcutKey: newKey,
				OnChoose: func() { v.startHostDraft(scope) },
			},
		},
	}, func() { v.catalogList(c, scope) })
	width := v.SidebarWidth(scope)
	result.Root.Width(width).Left(width * (shown - 1))
	if shown > 0 && shown < 1 {
		result.Root.Cache()
	}
}

func (v *View) catalogTransition(scope svccatalog.Scope, kind catalogDragKind) ui.ElementTransition {
	t := v.tokens()
	animation := v.catalogDisplaceAnimation()
	if d := v.state(scope).catalogDrag; d != nil && d.kind == catalogGroupDrag && kind == catalogHostDrag {
		duration := t.Motion.Duration.Collapse
		if d.phase != catalogDragging {
			duration = t.Motion.Duration.Restore
		}
		animation = v.positionAnimation(uikit.Tween(duration))
	}
	return ui.ElementTransition{
		Position: true, Height: true, Animation: &animation,
		Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true},
	}
}

func (v *View) catalogList(c *ui.Context, scope svccatalog.Scope) {
	page := v.state(scope)
	viewport := ui.Box(c).Key("catalog-viewport").Grow(1).MinHeight(0).Clip()
	viewport.Children(func() {
		content := ui.Scroll(c.Key("session-list")).TrackScroll(&page.catalogScroll).Fill().MinHeight(0).Padding(2, 8).Children(func() {
			ui.Column(c).Key("catalog-items").FillWidth().Children(func() {
				page.catalogSlots = v.catalogPlan(c, scope)
				for i, slot := range page.catalogSlots {
					gap := float32(2)
					if slot.key.kind == catalogGroupDrag {
						gap = 10
						if i == 0 {
							gap = 0
						}
					}
					if slot.placeholder {
						v.catalogPlaceholder(c, scope, slot).Margin(gap, 0, 0, 0)
						continue
					}
					item := v.catalogItem(c, scope, slot).Margin(gap, 0, 0, 0)
					if slot.key.kind == catalogGroupDrag {
						if bounds := item.Bounds(); bounds.W > 0 && bounds.H > 0 {
							page.catalogSlots[i].headerRect = bounds
						}
					}
				}
				if d := page.catalogDrag; d != nil && d.phase == catalogDragging {
					// Keep the actual pressed node alive, under the same parent/key,
					// while the placeholder alone takes part in the preview layout.
					built := slices.ContainsFunc(page.catalogSlots, func(slot catalogSlot) bool {
						return slot.key == d.key && !slot.placeholder
					})
					if !built {
						slot := catalogSlot{key: d.key, groupID: d.groupID, rect: d.origin}
						v.catalogItem(c, scope, slot).Absolute().Left(0).Top(d.originContentY).FillWidth().Margin(0)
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
				if len(page.catalogSlots) == 0 && strings.TrimSpace(page.query) != "" {
					uikit.EmptyMessage(c, locales.T("messageNoMatchingHosts"), uikit.EmptyCatalogSearch)
				}
			})
		})
		uikit.Scrollbars(c, viewport, content, &page.catalogScroll, uikit.ScrollbarProps{
			Label: locales.T("messageSessionSidebarScrollbar"), State: &page.catalogScrollbar,
		})
	})
	if scope == svccatalog.ScopeSSH {
		v.syncCatalogWorkspacePreview(c, scope)
	}
}

func (v *View) catalogItem(c *ui.Context, scope svccatalog.Scope, slot catalogSlot) ui.Element {
	var row ui.Element
	if slot.key.kind == catalogGroupDrag {
		row = v.catalogHeader(c, scope, slot)
	} else {
		row = v.catalogHostRow(c, scope, slot)
	}
	d := v.state(scope).catalogDrag
	if d != nil && d.key == slot.key && !d.finished {
		row.Opacity(0)
	} else {
		row.Transition(v.catalogTransition(scope, slot.key.kind))
	}
	return row
}

func (v *View) catalogPlaceholder(c *ui.Context, scope svccatalog.Scope, slot catalogSlot) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	animation := v.catalogDisplaceAnimation()
	row := uikit.CatalogPlaceholder(c, "catalog-placeholder", slot.rect.H, ui.ElementTransition{
		Position: true, Height: true, Animation: &animation, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true},
	})
	background := uikit.Color(t.Color.Fill.Placeholder)
	shadow := t.Shadow.Placeholder
	if page.catalogDrag != nil && page.catalogDrag.placeholderReady && containsCatalogPoint(page.catalogScroll.Bounds(c), v.pointer) {
		background = uikit.Color(t.Color.Accent.Tint06)
		shadow = t.Shadow.PlaceholderAccent
	}
	uikit.StyleCatalogPlaceholder(row, background, shadow, v.catalogColorAnimation())
	if page.catalogDrag != nil && !page.catalogDrag.placeholderReady {
		page.catalogDrag.placeholderReady = true
		c.AnimationFrame()
	}
	return row
}

func (v *View) catalogHeader(c *ui.Context, scope svccatalog.Scope, slot catalogSlot) ui.Element {
	page := v.state(scope)
	group, ok := v.groupByID(slot.groupID)
	if !ok {
		return ui.Box(c)
	}
	expanded := v.catalogExpanded(scope, group)
	count := v.catalogModeCount(scope, group.HostIDs)
	arrowAnimation := v.catalogDisplaceAnimation()
	result := uikit.SiderGroup(c, uikit.SiderGroupProps{
		Key: slot.key, Title: group.Name, Open: &expanded, Count: count,
		Chevron: chevronIcon, Motion: v.motion(c),
		ArrowAnimation: &arrowAnimation, DeferPresentation: true,
	})
	header := result.Root
	// Track the source before any hover, count, or landing styling.
	v.trackCatalogDrag(c, scope, header, slot)
	highlight := page.catalogDrag != nil && page.catalogDrag.phase == catalogDragging &&
		page.catalogDrag.kind == catalogHostDrag && page.catalogDrag.hoverGroupID == group.ID
	motion := v.catalogMotion(scope, slot.key)
	if count != motion.count {
		motion.down, motion.count = count < motion.count, count
	}
	result.Present(c, uikit.SiderGroupPresentation{
		Highlighted: highlight, DisableToggle: page.catalogDrag != nil, CountDown: motion.down,
	})
	if result.Toggled {
		page.lastGroupID = group.ID
		groupID := group.ID
		nextCollapsed := !group.Collapsed
		v.commitCatalogMoveAsync(
			func() error { return v.catalogSvc().SetGroupCollapsed(groupID, nextCollapsed) },
			func(err error) { v.persistenceNotice(locales.Fn("messageUnableToSaveGroupState"), err) },
		)
	}
	var menu []uikit.MenuEntry
	if page.catalogDrag == nil {
		menu = v.catalogGroupMenu(scope, group)
	}
	uikit.ContextMenuOn(c, header, menu, v.motion(c))
	if highlight && group.Collapsed && !page.catalogDrag.autoExpanded[group.ID] {
		header.Children(func() {
			uikit.SiderGroupExpand(c, page.catalogDrag.hoverStarted, v.reduceMotion(c))
		})
	}
	return header
}

func (v *View) catalogGroupMenu(scope svccatalog.Scope, group svccatalog.GroupRecord) []uikit.MenuEntry {
	page := v.state(scope)
	addLabel := locales.T("messageAddHost")
	if group.Scope == svccatalog.ScopeFiles {
		addLabel = locales.T("messageAddSite")
	}
	_, canDelete := v.groupDeleteDestination(group.ID)
	groupID := group.ID
	return []uikit.MenuEntry{
		{ID: "add", Label: addLabel, Icon: uikit.IconPlus, OnChoose: func() {
			page.lastGroupID = groupID
			v.startHostDraft(scope)
		}},
		{ID: "new-group", Label: locales.T("messageNewGroup"), Icon: uikit.IconFolder, OnChoose: func() {
			v.startGroupDraft(scope)
		}},
		{ID: "rename-group", Label: locales.T("messageRenameGroup"), Icon: uikit.IconEdit, OnChoose: func() {
			if latest, ok := v.groupByID(groupID); ok {
				v.startGroupRename(latest)
			}
		}},
		{ID: "before-delete", Separator: true},
		{
			ID: "delete-group", Label: locales.T("messageDeleteGroup"), Icon: uikit.IconTrash, Danger: true,
			Disabled: !canDelete, OnChoose: func() {
				page.groupDeleteID = groupID
				page.groupRenameID = ""
				page.groupDialogOpen = true
			},
		},
	}
}

func (v *View) catalogHostMenu(scope svccatalog.Scope, id string) []uikit.MenuEntry {
	rec, ok := v.hostByID(id)
	if !ok {
		return nil
	}
	ep := rec.Endpoint
	page := v.state(scope)
	connectLabel, editLabel, deleteLabel := locales.T("messageConnectHost"), locales.T("messageEditHost"), locales.T("messageDeleteHost")
	if scope == svccatalog.ScopeFiles {
		connectLabel, editLabel, deleteLabel = locales.T("messageConnectSite"), locales.T("messageEditSite"), locales.T("messageDeleteSite")
	}
	menu := []uikit.MenuEntry{
		{ID: "connect", Label: connectLabel, Icon: uikit.IconTerminal, OnChoose: func() {
			v.openHost(scope, id)
		}},
		{ID: "after-connect", Separator: true},
		{ID: "edit", Label: editLabel, Icon: uikit.IconEdit, OnChoose: func() {
			if gid := v.hostGroupID(id); gid != "" {
				page.lastGroupID = gid
			}
			v.startEditHostDraft(id)
		}},
		{ID: "copy", Label: locales.T("messageCopyAddress"), Icon: uikit.IconCopy, OnChoose: func() {
			address := fmt.Sprintf("%s@%s:%d", ep.User, ep.Host, ep.Port)
			if scope == svccatalog.ScopeFiles {
				protocol := "sftp"
				if ep.Protocol == "ftp" {
					protocol = "ftp"
				}
				address = protocol + "://" + address
			}
			if v.deps.CopyText != nil {
				v.deps.CopyText(address)
			}
		}},
		{ID: "before-delete", Separator: true},
		{ID: "delete", Label: deleteLabel, Icon: uikit.IconTrash, Danger: true, OnChoose: func() {
			v.OpenDeleteHost(id)
		}},
	}
	if ep.Protocol == "" || ep.Protocol == "sftp" {
		label := locales.T("messageQuickAddToSftp")
		if ep.Protocol == "sftp" {
			label = locales.T("messageQuickAddToSsh")
		}
		menu = slices.Insert(menu, 3, uikit.MenuEntry{
			ID: "add-other-protocol", Label: label, Icon: uikit.IconPlus,
			OnChoose: func() {
				// Finish building the source catalog before switching page state.
				v.runOnUI(func() { v.OpenOtherProtocolHost(id) })
			},
		})
	}
	return menu
}

func (v *View) catalogHostIcon(c *ui.Context, scope svccatalog.Scope, id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	ep := rec.Endpoint
	if scope == svccatalog.ScopeFiles {
		protocol := uikit.ProtocolSFTP
		if ep.Protocol == "ftp" {
			protocol = uikit.ProtocolFTP
		}
		uikit.ProtocolIcon(c, protocol, uikit.SizeDefault)
		return
	}
	logoName, _ := v.hostSystem(ep)
	uikit.OsLogo(c, logoName, uikit.SizeDefault)
}

func (v *View) catalogHostRow(c *ui.Context, scope svccatalog.Scope, slot catalogSlot) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	id := slot.key.hostID
	rec, ok := v.hostByID(id)
	if !ok {
		return ui.Box(c)
	}
	ep := rec.Endpoint
	_, system := v.hostSystem(ep)
	result := uikit.SiderRow(c, uikit.SiderRowProps{
		Key:               slot.key,
		Title:             ep.Name,
		Subtitle:          ep.User + "@" + ep.Host,
		Description:       system,
		Logo:              func() { v.catalogHostIcon(c, scope, id) },
		DragValue:         hostDrag{hostID: id, groupID: slot.groupID},
		DeferPresentation: true,
		Motion:            v.motion(c),
	})
	row := result.Root
	if row.Clicked() {
		page.lastGroupID = slot.groupID
	}
	// Presentation reuses this same source after the custom drag controller runs.
	v.trackCatalogDrag(c, scope, row, slot)
	animation := v.catalogColorAnimation()
	flashing := page.catalogFlash != nil && *page.catalogFlash == slot.key
	seeding := flashing && page.catalogFlashSeed > 0
	if flashing {
		animation = ui.Animation{Duration: t.Motion.Duration.Flash, Ease: uikit.Easing(t.Motion.Easing.Out)}
		if seeding {
			animation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
		}
	}
	if page.catalogDrag == nil {
		result.SetMenu(v.catalogHostMenu(scope, id))
	}
	result.Present(c, uikit.SiderRowPresentation{
		InteractionDisabled: page.catalogDrag != nil, Flashing: flashing, Seeding: seeding, Animation: &animation,
	})
	if seeding {
		if result.Seeded {
			page.catalogFlashSeed = 0
			page.catalogFlashUntil = c.Now().Add(t.Motion.Duration.Flash)
		}
		c.AnimationFrame()
	}
	if result.Open {
		v.openHost(scope, id)
	}
	return row
}

func (v *View) catalogHostContents(c *ui.Context, scope svccatalog.Scope, id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	v.catalogHostIcon(c, scope, id)
	uikit.SiderRowLabel(c, rec.Endpoint.Name, rec.Endpoint.User+"@"+rec.Endpoint.Host)
}

func (v *View) catalogDragPreview(c *ui.Context, scope svccatalog.Scope) {
	t := v.tokens()
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil || d.finished {
		return
	}
	if d.workspacePreviewActive {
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
		animation := v.catalogLandingAnimation()
		if d.phase == catalogCanceling {
			animation = v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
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
				page.catalogFlash, page.catalogFlashSeed = &key, 2
				page.catalogFlashUntil = c.Now().Add(t.Motion.Duration.Flash)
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
	if v.reduceMotion(c) {
		scale = 1
	}
	returningGroup := d.kind == catalogGroupDrag && d.phase != catalogDragging
	if returningGroup {
		// Keep the return spring's position, but stop presenting a lifted stack
		// once the real list has restored this group's expanded state.
		ghost.AnimatePose(ui.Pose{Scale: 1}, ui.Animation{Duration: t.Motion.Duration.InstantNonzero})
	} else {
		lift := v.positionAnimation(uikit.Tween(t.Motion.Duration.Lift))
		uikit.StyleDragLift(c, ghost, uikit.DragLiftProps{
			Scale: scale, Shadow: shadow, Animation: lift, Motion: v.motion(c),
		})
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
				v.catalogHostContents(c, scope, d.host.hostID)
				return
			}
			if grp, ok := v.groupByID(d.groupID); ok {
				uikit.DragGroupLabel(c, grp.Name, v.catalogModeCount(scope, grp.HostIDs), chevronIcon,
					uikit.DragGroupLabelProps{Dragging: !returningGroup, Expanded: v.catalogExpanded(scope, grp)})
			}
		})
	})
}

func (v *View) catalogDisplaceAnimation() ui.Animation {
	return v.positionAnimation(ui.Animation{Spring: uikit.Spring(v.tokens().Motion.Spring.Displace)})
}

func (v *View) catalogLandingAnimation() ui.Animation {
	return v.positionAnimation(ui.Animation{Spring: uikit.Spring(v.tokens().Motion.Spring.Drop)})
}

func (v *View) catalogColorAnimation() ui.Animation {
	return uikit.Tween(v.tokens().Motion.Duration.Focus)
}

func (v *View) catalogMotion(scope svccatalog.Scope, key catalogKey) *catalogItemMotion {
	page := v.state(scope)
	if page.catalogItems == nil {
		page.catalogItems = map[catalogKey]*catalogItemMotion{}
	}
	if page.catalogItems[key] == nil {
		page.catalogItems[key] = &catalogItemMotion{}
	}
	return page.catalogItems[key]
}

func (v *View) syncCatalogWorkspacePreview(c *ui.Context, scope svccatalog.Scope) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil || d.kind != catalogHostDrag || d.phase != catalogDragging {
		return
	}
	d.insideSidebar = containsCatalogPoint(page.catalogScroll.Bounds(c), v.pointer)
	if v.deps.OnHostDragPreview == nil {
		d.workspacePreviewActive = false
		return
	}
	var ep profile.Endpoint
	if rec, ok := v.hostByID(d.host.hostID); ok {
		ep = svccatalog.CloneEndpoint(rec.Endpoint)
	}
	d.workspacePreviewActive = v.deps.OnHostDragPreview(scope, HostDragTransfer{
		HostID:        d.host.hostID,
		GroupID:       d.host.groupID,
		Endpoint:      ep,
		Origin:        d.origin,
		Held:          d.held,
		Released:      d.released,
		InsideSidebar: d.insideSidebar,
	})
}

func (v *View) trackCatalogDrag(c *ui.Context, scope svccatalog.Scope, row ui.Element, slot catalogSlot) {
	t := v.tokens()
	page := v.state(scope)
	motion := v.catalogMotion(scope, slot.key)
	d := page.catalogDrag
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
	options := ui.DraggableOptions{Axis: ui.Vertical, Animation: v.catalogLandingAnimation()}
	if idle || blockGesture {
		// Only the root overlay animates a landing or return. Keep the native
		// gesture current, and clear its own offset before another press catches it.
		motion.offset = ui.Point{}
		options.Bounds, options.Rigid = &ui.Rect{}, true
		options.Animation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	}
	row.Draggable(&motion.offset, options)
	offset := row.DragOffset()
	if settlingSource && (blockGesture || idle) {
		return
	}
	dragging := row.Dragging()
	continuing := active && !settlingSource
	endedDrag := released && (continuing || offset.Y != 0)
	if !dragging && !endedDrag {
		return
	}
	if d != nil && d.phase != catalogDragging {
		// A new gesture takes over from a previous landing or return flight.
		v.catalogMotion(scope, d.key).offset = ui.Point{}
		page.catalogDrag, d = nil, nil
	}
	if d == nil {
		origin := row.Bounds()
		viewport := page.catalogScroll.Bounds(c)
		d = &catalogDragState{
			kind:           slot.key.kind,
			key:            slot.key,
			groupID:        slot.groupID,
			origin:         origin,
			originContentY: origin.Y - viewport.Y - 2 + page.catalogScroll.Y,
			visualY:        origin.Y + offset.Y,
			targetGroupID:  slot.groupID,
			insideSidebar:  true,
			started:        c.Now(),
			lastFrame:      c.Now(),
			autoExpanded:   map[string]bool{},
		}
		if d.kind == catalogHostDrag {
			d.host = hostDrag{hostID: slot.key.hostID, groupID: slot.groupID}
			if grp, ok := v.groupByID(slot.groupID); ok {
				d.targetIndex = max(0, slices.Index(grp.HostIDs, d.host.hostID))
			}
		} else {
			groups := v.groupsForScope(scope)
			d.targetIndex = max(0, slices.IndexFunc(groups, func(g svccatalog.GroupRecord) bool { return g.ID == slot.groupID }))
			if v.reduceMotion(c) {
				d.collapseFrames = 2
			}
		}
		page.catalogDrag = d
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
		d.visualY = d.origin.Y + offset.Y
	}
}

func (v *View) catalogExpanded(scope svccatalog.Scope, group svccatalog.GroupRecord) bool {
	page := v.state(scope)
	d := page.catalogDrag
	if d != nil && d.phase == catalogDragging {
		if d.kind == catalogGroupDrag && d.collapseFrames >= 2 {
			return false
		}
		if d.autoExpanded[group.ID] {
			return true
		}
	}
	return !group.Collapsed || strings.TrimSpace(page.query) != ""
}

func catalogModeMatches(scope svccatalog.Scope, ep profile.Endpoint) bool {
	if scope == svccatalog.ScopeFiles {
		return ep.Protocol == "sftp" || ep.Protocol == "ftp"
	}
	return ep.Protocol == ""
}

func (v *View) catalogModeCount(scope svccatalog.Scope, ids []string) int {
	count := 0
	for _, id := range ids {
		if rec, ok := v.hostByID(id); ok && catalogModeMatches(scope, rec.Endpoint) {
			count++
		}
	}
	return count
}

func (v *View) catalogMatches(scope svccatalog.Scope, group svccatalog.GroupRecord, hostID string) bool {
	rec, ok := v.hostByID(hostID)
	if !ok {
		return false
	}
	ep := rec.Endpoint
	if !catalogModeMatches(scope, ep) {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(v.state(scope).query))
	if query == "" {
		return true
	}
	logoName, system := v.hostSystem(ep)
	text := ep.Name + " " + ep.User + " " + ep.Host + " " + logoName + " " + system + " " + group.Name
	return strings.Contains(strings.ToLower(text), query)
}

// VisibleGroups returns the ordered groups in scope that are visible under the
// current search filter.
func (v *View) VisibleGroups(scope svccatalog.Scope) []svccatalog.GroupRecord {
	scope = normalizeScope(scope)
	page := v.state(scope)
	query := strings.TrimSpace(page.query)
	groups := v.groupsForScope(scope)
	if query == "" {
		return groups
	}
	var visible []svccatalog.GroupRecord
	for _, group := range groups {
		if slices.ContainsFunc(group.HostIDs, func(id string) bool { return v.catalogMatches(scope, group, id) }) {
			visible = append(visible, group)
		}
	}
	return visible
}

// MatchingHosts returns the ordered hosts in groupID that match scope and the
// current search filter.
func (v *View) MatchingHosts(scope svccatalog.Scope, groupID string) []svccatalog.HostRecord {
	scope = normalizeScope(scope)
	group, ok := v.groupByID(groupID)
	if !ok || group.Scope != scope {
		return nil
	}
	var out []svccatalog.HostRecord
	for _, id := range group.HostIDs {
		if !v.catalogMatches(scope, group, id) {
			continue
		}
		if rec, ok := v.hostByID(id); ok {
			out = append(out, rec)
		}
	}
	return out
}

func (v *View) catalogPreviewHosts(scope svccatalog.Scope, group svccatalog.GroupRecord) []string {
	ids := slices.Clone(group.HostIDs)
	d := v.state(scope).catalogDrag
	if d != nil && d.kind == catalogHostDrag && d.phase == catalogDragging && group.ID == d.host.groupID {
		if index := slices.Index(ids, d.host.hostID); index >= 0 {
			ids = slices.Delete(ids, index, index+1)
		}
	}
	return ids
}

// Every header and host is a sibling of the same Column. MyGo keys include
// their parent; nesting hosts in group columns would lose identity across groups.
func (v *View) catalogPlan(c *ui.Context, scope svccatalog.Scope) []catalogSlot {
	t := v.tokens()
	page := v.state(scope)
	viewport := page.catalogScroll.Bounds(c)
	y := viewport.Y + 2 - page.catalogScroll.Y
	width := max(0, viewport.W-2*8)
	slots := []catalogSlot{}
	d := page.catalogDrag
	draggingGroup := d != nil && d.phase == catalogDragging && d.kind == catalogGroupDrag
	groups := v.groupsForScope(scope)
	if draggingGroup {
		if index := slices.IndexFunc(groups, func(g svccatalog.GroupRecord) bool { return g.ID == d.groupID }); index >= 0 {
			dragged := groups[index]
			groups = slices.Delete(groups, index, index+1)
			pos := min(max(d.targetIndex, 0), len(groups))
			groups = slices.Insert(groups, pos, dragged)
		}
	}
	for _, group := range groups {
		ids := v.catalogPreviewHosts(scope, group)
		visible := slices.ContainsFunc(group.HostIDs, func(id string) bool { return v.catalogMatches(scope, group, id) })
		if !visible && strings.TrimSpace(page.query) != "" && (d == nil || d.targetGroupID != group.ID) {
			continue
		}
		if len(slots) > 0 {
			y += 10
		}
		slot := catalogSlot{
			key:         catalogGroupKey(group.ID),
			groupID:     group.ID,
			rect:        ui.Rect{X: viewport.X + 8, Y: y, W: width, H: t.Size.GroupRow},
			placeholder: draggingGroup && group.ID == d.groupID,
		}
		slot.headerRect = slot.rect
		slots = append(slots, slot)
		y += t.Size.GroupRow
		if !v.catalogExpanded(scope, group) {
			continue
		}
		for position := 0; position <= len(ids); position++ {
			if d != nil && d.phase == catalogDragging && d.kind == catalogHostDrag &&
				d.targetGroupID == group.ID && d.targetIndex == position {
				y += 2
				slots = append(slots, catalogSlot{
					key:         d.key,
					groupID:     group.ID,
					placeholder: true,
					rect:        ui.Rect{X: viewport.X + 8, Y: y, W: width, H: t.Size.CatalogRowHeight},
				})
				y += t.Size.CatalogRowHeight
			}
			if position == len(ids) || !v.catalogMatches(scope, group, ids[position]) {
				continue
			}
			y += 2
			slots = append(slots, catalogSlot{
				key:     catalogHostKey(ids[position]),
				groupID: group.ID,
				rect:    ui.Rect{X: viewport.X + 8, Y: y, W: width, H: t.Size.CatalogRowHeight},
			})
			y += t.Size.CatalogRowHeight
		}
	}
	return slots
}

func containsCatalogPoint(r ui.Rect, p ui.Point) bool {
	return p.X >= r.X && p.X <= r.X+r.W && p.Y >= r.Y && p.Y <= r.Y+r.H
}

func (v *View) updateCatalogDestination(c *ui.Context, scope svccatalog.Scope) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil {
		return
	}
	if !containsCatalogPoint(page.catalogScroll.Bounds(c), v.pointer) {
		d.hoverGroupID, d.hoverStarted = "", time.Time{}
		return
	}
	if d.kind == catalogGroupDrag {
		groups := v.groupsForScope(scope)
		if from := slices.IndexFunc(groups, func(g svccatalog.GroupRecord) bool { return g.ID == d.groupID }); from >= 0 {
			groups = slices.Delete(groups, from, from+1)
		}
		index := min(max(d.targetIndex, 0), len(groups))
		for _, slot := range page.catalogSlots {
			if slot.placeholder || slot.key == d.key || slot.key.kind != catalogGroupDrag {
				continue
			}
			candidate := slices.IndexFunc(groups, func(g svccatalog.GroupRecord) bool { return g.ID == slot.groupID })
			if candidate < 0 {
				continue
			}
			if v.pointer.Y < slot.rect.Y+slot.rect.H/2 {
				index = min(index, candidate)
				break
			}
			index = max(index, candidate+1)
		}
		d.targetIndex = index
		return
	}
	var groupID, headerID, firstID string
	var firstY, groupY float32
	for _, slot := range page.catalogSlots {
		if slot.key.kind != catalogGroupDrag {
			continue
		}
		if firstID == "" || slot.headerRect.Y < firstY {
			firstID, firstY = slot.groupID, slot.headerRect.Y
		}
		above := slot.headerRect.Y <= v.pointer.Y
		if above && (groupID == "" || slot.headerRect.Y >= groupY) {
			groupID, groupY = slot.groupID, slot.headerRect.Y
		}
		if containsCatalogPoint(slot.headerRect, v.pointer) {
			headerID = slot.groupID
		}
	}
	if headerID != "" {
		groupID = headerID
	}
	if groupID == "" {
		groupID = firstID
	}
	group, ok := v.groupByID(groupID)
	if !ok {
		return
	}
	if d.hoverGroupID != headerID {
		d.hoverGroupID, d.hoverStarted = headerID, c.Now()
	}
	if headerID != "" {
		if headerGrp, ok := v.groupByID(headerID); ok && headerGrp.Collapsed && !d.autoExpanded[headerID] {
			remaining := v.tokens().Motion.Duration.AutoExpand - c.Now().Sub(d.hoverStarted)
			if remaining <= 0 {
				d.autoExpanded[headerID] = true
			} else {
				c.After(remaining)
			}
		}
	}
	ids := v.catalogPreviewHosts(scope, group)
	position := len(ids)
	if headerID == "" && v.catalogExpanded(scope, group) {
		// Keep the position among hidden rows until a visible neighbor's
		// midpoint is crossed; filtering alone must not reorder the catalog.
		if groupID == d.targetGroupID {
			position = min(max(d.targetIndex, 0), len(ids))
		} else if groupID == d.host.groupID {
			if idx := slices.Index(group.HostIDs, d.host.hostID); idx >= 0 {
				position = min(idx, len(ids))
			}
		}
		for _, slot := range page.catalogSlots {
			if slot.placeholder || slot.key == d.key {
				continue
			}
			if slot.groupID != groupID || slot.key.kind != catalogHostDrag {
				continue
			}
			candidate := slices.Index(ids, slot.key.hostID)
			if candidate < 0 {
				continue
			}
			if v.pointer.Y < slot.rect.Y+slot.rect.H/2 {
				position = min(position, candidate)
				break
			}
			position = max(position, candidate+1)
		}
	}
	d.targetGroupID, d.targetIndex = groupID, position
}

func (v *View) scrollCatalogDrag(c *ui.Context, scope svccatalog.Scope) {
	t := v.tokens()
	page := v.state(scope)
	d := page.catalogDrag
	now := c.Now()
	// A drag can sit idle between frames. Do not apply that time as one scroll step.
	dt := float32(min(now.Sub(d.lastFrame), 2*t.Motion.Duration.FrameInterval).Seconds())
	d.lastFrame = now
	r := page.catalogScroll.Bounds(c)
	if !containsCatalogPoint(r, v.pointer) {
		return
	}
	zone := t.Motion.Drag.AutoScrollZone
	var depth float32
	if v.pointer.Y < r.Y+zone {
		depth = -min(1, (r.Y+zone-v.pointer.Y)/zone)
	} else if v.pointer.Y > r.Y+r.H-zone {
		depth = min(1, (v.pointer.Y-(r.Y+r.H-zone))/zone)
	}
	previous := page.catalogScroll.Y
	if depth == 0 || depth < 0 && previous <= 0 || depth > 0 && previous >= page.catalogScroll.MaxY {
		return
	}
	speed := t.Motion.Drag.AutoScrollMax * depth * depth
	if depth < 0 {
		speed = -speed
	}
	page.catalogScroll.Y = min(max(previous+speed*dt, 0), page.catalogScroll.MaxY)
	if page.catalogScroll.Y != previous {
		delta := page.catalogScroll.Y - previous
		for i := range page.catalogSlots {
			page.catalogSlots[i].rect.Y -= delta
			if page.catalogSlots[i].key.kind == catalogGroupDrag {
				page.catalogSlots[i].headerRect.Y -= delta
			}
		}
	}
	c.AnimationFrame()
}

func (v *View) finishCatalogDrag(c *ui.Context, scope svccatalog.Scope) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil {
		return
	}
	if d.phase != catalogDragging {
		if d.finished && !d.pressed {
			page.catalogDrag = nil
			c.AnimationFrame()
		}
		return
	}
	if d.held {
		v.scrollCatalogDrag(c, scope)
		group, index, hover, expanded := d.targetGroupID, d.targetIndex, d.hoverGroupID, len(d.autoExpanded)
		v.updateCatalogDestination(c, scope)
		if group != d.targetGroupID || index != d.targetIndex || hover != d.hoverGroupID || expanded != len(d.autoExpanded) {
			c.AnimationFrame()
		}
		return
	}
	if !d.released {
		v.settleCatalogDrag(c, scope, false)
		return
	}
	inside := containsCatalogPoint(page.catalogScroll.Bounds(c), v.pointer)
	if inside && !d.externalDrop {
		// Recompute at the release point, including a final pointer move that
		// arrived in the same frame as the release.
		v.updateCatalogDestination(c, scope)
	}
	v.settleCatalogDrag(c, scope, inside && !d.externalDrop)
}

func (v *View) settleCatalogDrag(c *ui.Context, scope svccatalog.Scope, commit bool) {
	t := v.tokens()
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil {
		return
	}
	// Capture the preview landing slot while d.phase is still catalogDragging so
	// a queued save still settles to the dropped slot instead of the pre-move order.
	previewBase, hasPreviewBase := d.origin, false
	if commit {
		for _, slot := range v.catalogPlan(c, scope) {
			if slot.key == d.key {
				previewBase, hasPreviewBase = slot.rect, true
				break
			}
			if d.kind == catalogHostDrag && slot.groupID == d.targetGroupID && slot.key.kind == catalogGroupDrag {
				previewBase, hasPreviewBase = ui.Rect{X: slot.rect.X, Y: slot.rect.Y, W: slot.rect.W, H: t.Size.CatalogRowHeight}, true
			}
		}
	}
	d.phase = catalogCanceling
	d.awaitingRelease = !d.released
	applied := false
	if commit {
		d.phase = catalogSettling
		kind := d.kind
		hostID := d.host.hostID
		groupID := d.groupID
		targetGroupID := d.targetGroupID
		targetIndex := d.targetIndex
		autoExpanded := make([]string, 0, len(d.autoExpanded))
		for gid := range d.autoExpanded {
			autoExpanded = append(autoExpanded, gid)
		}
		v.queueCatalogMoveAsync(func() error {
			if kind == catalogHostDrag {
				if targetGroupID != "" {
					if err := v.catalogSvc().MoveHost(hostID, targetGroupID, targetIndex); err != nil {
						return err
					}
				}
			} else if groupID != "" {
				if err := v.catalogSvc().MoveGroup(groupID, targetIndex); err != nil {
					return err
				}
			}
			for _, gid := range autoExpanded {
				if err := v.catalogSvc().SetGroupCollapsed(gid, false); err != nil {
					return err
				}
			}
			applied = true
			return nil
		}, func(err error) {
			if err != nil {
				v.persistenceNotice(locales.Fn("messageUnableToSaveOrderPreviousPositionsRestored"), err)
				if page.catalogDrag == d {
					d.phase = catalogCanceling
					d.settleBase = d.origin
					d.offset = ui.Point{Y: d.visualY - d.origin.Y}
					d.settleSeed = true
					d.finished = false
					v.notifyDirty()
				}
				if page.catalogFlash != nil && *page.catalogFlash == d.key {
					page.catalogFlash = nil
				}
			}
		})
	}
	d.hoverGroupID, d.hoverStarted = "", time.Time{}
	d.offset, d.settleSeed, d.settleStarted = ui.Point{}, true, c.Now()
	d.settleBase = d.origin
	if commit && !applied && hasPreviewBase {
		d.settleBase = previewBase
	} else {
		for _, slot := range v.catalogPlan(c, scope) {
			if slot.key == d.key {
				d.settleBase = slot.rect
				break
			}
			if d.kind == catalogHostDrag && slot.groupID == d.targetGroupID && slot.key.kind == catalogGroupDrag {
				d.settleBase = ui.Rect{X: slot.rect.X, Y: slot.rect.Y, W: slot.rect.W, H: t.Size.CatalogRowHeight}
			}
		}
	}
	d.offset.Y = d.visualY - d.settleBase.Y
	v.catalogMotion(scope, d.key).offset = ui.Point{}
	if d.workspacePreviewActive {
		if v.deps.OnHostDragSettle != nil {
			v.deps.OnHostDragSettle(scope, d.settleBase, d.externalDrop)
		}
		d.finished = true
	}
	c.AnimationFrame()
}
