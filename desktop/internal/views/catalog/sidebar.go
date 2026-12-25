package catalogview

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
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

type sidebarMotionKey app.Scope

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
	sourceID string
	kind     catalogDragKind
	hostID   string
	groupID  string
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

const (
	catalogIndent float32 = theme.SpaceMD
	catalogInsetX         = uikit.SiderListInset
	catalogInsetY         = uikit.SiderListInset
)

type catalogSlot struct {
	hasChildren bool
	indent      float32
	key         catalogKey
	groupID     string
	rect        ui.Rect
	headerRect  ui.Rect
	placeholder bool
}

type catalogDragState struct {
	sourceOrder            []app.SourcePlacement
	pending                bool
	kind                   catalogDragKind
	phase                  catalogDragPhase
	key                    catalogKey
	host                   hostDrag
	groupID                string
	origin                 ui.Rect
	originContentY         float32
	dragOriginY            float32
	visualX                float32
	visualY                float32
	pillWidth              float32
	pillRect               ui.Rect
	velocityY              float32
	targetGroupID          string
	invalidTarget          bool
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
func (v *View) BeginFrame(c *ui.Context, scope app.Scope) {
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
func (v *View) AnimateSidebarShown(owner ui.Element, scope app.Scope) float32 {
	scope = normalizeScope(scope)
	page := v.state(scope)
	shown := uikit.SidebarShown(owner, sidebarMotionKey(scope), page.sidebarCollapsed, v.themeEnv().ReduceMotion)
	page.shown = shown
	page.shownAnimated = true
	return shown
}

func (v *View) currentShown(scope app.Scope) float32 {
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
func (v *View) RenderSidebar(c *ui.Context, scope app.Scope) ui.Element {
	scope = normalizeScope(scope)
	width := v.SidebarWidth(scope)
	shown := v.currentShown(scope)

	sidebar := uikit.Card(c, v.themeEnv().CardProps(c, uikit.CardSidebar)).
		Key("sessions").Width(width * shown).Shrink(0).
		MarginEnd(uikit.WorkspaceGap * shown).Hidden(shown == 0)
	sidebar.Children(func() {
		v.sidebarContents(c, scope, shown)
	})
	return sidebar
}

// RenderSidebarResizeHandle builds the interactive resize gutter overlaid on
// the gap beside scope's sidebar. Call inside the workspace row after sibling
// content cards so the handle sits above both adjacent cards.
func (v *View) RenderSidebarResizeHandle(c *ui.Context, scope app.Scope) ui.Element {
	scope = normalizeScope(scope)
	t := v.tokens()
	page := v.state(scope)
	shown := v.currentShown(scope)
	label := locales.T("messageResizeSessionSidebar")
	if scope == app.ScopeFiles {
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
func (v *View) RenderDragOverlay(c *ui.Context, scope app.Scope) {
	scope = normalizeScope(scope)
	v.finishCatalogDrag(c, scope)
	v.catalogDragPreview(c, scope)
}

func (v *View) sidebarContents(c *ui.Context, scope app.Scope, shown float32) {
	page := v.state(scope)
	directoryLabel := locales.T("messageRemoteHostCatalog")
	searchLabel := locales.T("messageSearchHostsAddressesOrOperatingSystems")
	placeholder := locales.T("messageSearchHostsOrTags")
	title := locales.T("messageRemoteSessions")
	addLabel := locales.T("messageAddHost")
	if scope == app.ScopeFiles {
		directoryLabel = locales.T("messageFileSiteCatalog")
		searchLabel = locales.T("messageSearchSitesAddressesOrOperatingSystems")
		placeholder = locales.T("messageSearchSitesOrTags")
		title = locales.T("filesTitle")
		addLabel = locales.T("messageAddSite")
	}
	newBinding := v.shortcutBinding("session.new")
	newModifiers, newKey, _ := bindingToKey(newBinding)
	menu := []uikit.MenuEntry{
		{ID: "new-group", Label: locales.T("messageNewGroup"), Icon: uikit.IconFolder, OnChoose: func() { v.startGroupDraft(scope) }},
		{
			ID: "new-host", Label: addLabel, Icon: uikit.IconPlus,
			Shortcut: uikit.ShortcutDisplay(newBinding), Modifiers: newModifiers, ShortcutKey: newKey,
			OnChoose: func() { v.startHostDraft(scope) },
		},
	}
	if scope == app.ScopeSSH && v.deps.App != nil {
		if v.deps.ExtensionEnabled("jumpserver") {
			menu = append(menu,
				uikit.MenuEntry{ID: "before-extensions", Separator: true},
				uikit.MenuEntry{ID: "add-jms", Label: locales.T("jmsAdd"), Image: jumpServerMark, OnChoose: func() { v.editSource(nil, false) }},
			)
		}
		if v.managed.id != "" && v.managed.identity != "" {
			placeholder = locales.T("jmsSearch")
			searchLabel = placeholder
		}
	}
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
		AddMenu: menu,
	}, func() {
		v.catalogList(c, scope)
	})
	result.Slide(v.SidebarWidth(scope), shown)
}

func (v *View) catalogTransition(scope app.Scope, kind catalogDragKind) ui.ElementTransition {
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

func (v *View) catalogList(c *ui.Context, scope app.Scope) {
	page := v.state(scope)
	viewport := ui.Box(c).Key("catalog-viewport").Grow(1).MinHeight(0).Clip()
	viewport.Children(func() {
		content := ui.Scroll(c.Key("session-list")).TrackScroll(&page.catalogScroll).Fill().MinHeight(0).Padding(catalogInsetY, catalogInsetX).Children(func() {
			if scope == app.ScopeSSH {
				v.pruneManagedTrees()
			}
			local := ui.Column(c).Key("catalog-items").FillWidth().Shrink(0)
			local.Children(func() {
				page.catalogSlots = v.catalogPlan(c, scope)
				for i, slot := range page.catalogSlots {
					var item ui.Element
					if slot.placeholder {
						item = v.catalogPlaceholder(c, scope, slot)
					} else {
						item = v.catalogItem(c, scope, slot)
					}
					item.MarginStart(slot.indent)
					if slot.indent > 0 && slot.rect.W > 0 {
						item.MaxWidth(slot.rect.W)
					}
					if slot.placeholder {
						continue
					}
					if slot.key.kind == catalogGroupDrag {
						if bounds := item.Bounds(); bounds.W > 0 && bounds.H > 0 {
							page.catalogSlots[i].headerRect = bounds
						}
						if id := slot.key.sourceID; id != "" && id == v.managed.id && showSourceBody(page.catalogDrag) {
							oldHeight := page.managedHeight
							v.managedContents(c.Key(id), v.sourceByID(id), v.deps.App.SourceIdentity(id))
							if delta := page.managedHeight - oldHeight; delta != 0 {
								for j := i + 1; j < len(page.catalogSlots); j++ {
									page.catalogSlots[j].rect.Y += delta
									page.catalogSlots[j].headerRect.Y += delta
								}
							}
						}
					}
				}
				if d := page.catalogDrag; d != nil && d.phase == catalogDragging {
					// Keep the actual pressed node alive, under the same parent/key,
					// while the dashed placeholder takes part in the preview layout.
					built := slices.ContainsFunc(page.catalogSlots, func(slot catalogSlot) bool {
						return slot.key == d.key && !slot.placeholder
					})
					if !built {
						slot := catalogSlot{key: d.key, groupID: d.groupID, rect: d.origin}
						v.catalogItem(c, scope, slot).Height(d.origin.H).Absolute().Left(0).Top(d.originContentY).FillWidth().Margin(0)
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
				if strings.TrimSpace(page.query) != "" && !slices.ContainsFunc(page.catalogSlots, func(s catalogSlot) bool { return s.key.sourceID == "" }) && !(scope == app.ScopeSSH && v.managed.identity != "") {
					uikit.EmptyMessage(c, locales.T("messageNoMatchingHosts"), uikit.EmptyCompact)
				}
			})
		})
		uikit.Scrollbars(c, viewport, content, &page.catalogScroll, uikit.ScrollbarProps{
			Label: locales.T("messageSessionSidebarScrollbar"), State: &page.catalogScrollbar,
		})
	})
	if scope == app.ScopeSSH {
		v.syncCatalogWorkspacePreview(c, scope)
	}
}

func (v *View) catalogItem(c *ui.Context, scope app.Scope, slot catalogSlot) ui.Element {
	var row ui.Element
	if id := slot.key.sourceID; id != "" {
		row = v.sourceGroup(c.Key(id), slot, v.sourceByID(id), v.deps.App.SourceIdentity(id))
	} else if slot.key.kind == catalogGroupDrag {
		row = v.catalogHeader(c, scope, slot)
	} else {
		row = v.catalogHostRow(c, scope, slot)
	}
	d := v.state(scope).catalogDrag
	if d != nil && d.key == slot.key {
		if d.phase == catalogDragging {
			row.Opacity(0)
		}
		transition := v.catalogTransition(scope, slot.key.kind)
		transition.Enter = nil
		transition.Position = false
		row.Transition(transition)
	} else {
		row.Transition(v.catalogTransition(scope, slot.key.kind))
	}
	return row
}

func (v *View) catalogPlaceholder(c *ui.Context, scope app.Scope, slot catalogSlot) ui.Element {
	page := v.state(scope)
	animation := v.catalogDisplaceAnimation()
	row := uikit.CatalogPlaceholder(c, "catalog-placeholder", slot.rect.H, ui.ElementTransition{
		Position: true, Size: true, Animation: &animation, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true},
	})
	active := page.catalogDrag != nil && !page.catalogDrag.invalidTarget && page.catalogDrag.placeholderReady && v.insideLocalCatalog(c, page)
	uikit.StyleCatalogPlaceholder(row, active, v.catalogColorAnimation())
	if page.catalogDrag != nil && !page.catalogDrag.placeholderReady {
		page.catalogDrag.placeholderReady = true
		c.AnimationFrame()
	}
	return row
}

func (v *View) catalogHeader(c *ui.Context, scope app.Scope, slot catalogSlot) ui.Element {
	page := v.state(scope)
	group, ok := v.groupByID(slot.groupID)
	if !ok {
		return ui.Box(c)
	}
	expanded := v.catalogExpanded(scope, group) || slot.hasChildren
	count := v.groupCount(scope, group)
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
		page.catalogDrag.hoverGroupID == group.ID && !page.catalogDrag.invalidTarget
	motion := v.catalogMotion(scope, slot.key)
	if count != motion.count {
		motion.down, motion.count = count < motion.count, count
	}
	result.Present(c, uikit.SiderGroupPresentation{
		Highlighted: highlight, DisableToggle: page.catalogDrag != nil && (page.catalogDrag.phase == catalogDragging || page.catalogDrag.pending), CountDown: motion.down,
	})
	if result.Toggled && strings.TrimSpace(page.query) == "" {
		page.lastGroupID = group.ID
		groupID := group.ID
		nextCollapsed := !group.Collapsed
		v.runCatalogEdit(
			func(ctx context.Context) error { return v.deps.App.SetGroupCollapsed(ctx, groupID, nextCollapsed) },
			func(err error) { v.persistenceNotice(locales.Fn("messageUnableToSaveGroupState"), err) },
		)
	}
	var menu []uikit.MenuEntry
	if page.catalogDrag == nil {
		menu = v.catalogGroupMenu(scope, group)
	}
	uikit.ContextMenuOn(c, header, menu, v.motion(c))
	if highlight && page.catalogDrag.kind == catalogHostDrag && group.Collapsed && !page.catalogDrag.autoExpanded[group.ID] {
		header.Children(func() {
			uikit.SiderGroupExpand(c, page.catalogDrag.hoverStarted, v.reduceMotion(c))
		})
	}
	return header
}

func (v *View) catalogGroupMenu(scope app.Scope, group app.GroupRecord) []uikit.MenuEntry {
	page := v.state(scope)
	addLabel := locales.T("messageAddHost")
	if group.Scope == app.ScopeFiles {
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
		{ID: "new-child", Label: locales.T("groupNewChild"), Icon: uikit.IconFolder, Disabled: v.groupTree().Depth[groupID] >= app.MaxGroupDepth, OnChoose: func() {
			v.startGroupDraft(scope)
			page.groupParentID = groupID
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
				page.groupError = locales.Text{}
				page.groupDialogOpen = true
			},
		},
	}
}

func (v *View) catalogHostMenu(scope app.Scope, id string) []uikit.MenuEntry {
	rec, ok := v.hostByID(id)
	if !ok {
		return nil
	}
	ep := rec.Endpoint
	page := v.state(scope)
	connectLabel, editLabel, deleteLabel := locales.T("messageConnectHost"), locales.T("messageEditHost"), locales.T("messageDeleteHost")
	if scope == app.ScopeFiles {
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
			if profile.IsDesktop(ep.Protocol) {
				address = ep.Protocol + "://" + net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
			}
			if scope == app.ScopeFiles {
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

func catalogHostIcon(c *ui.Context, scope app.Scope, ep profile.Endpoint, logoName string) {
	if scope == app.ScopeFiles {
		protocol := uikit.SiderSFTP
		if ep.Protocol == "ftp" {
			protocol = uikit.SiderFTP
		}
		uikit.SiderLogo(c, "", protocol)
		return
	}
	if ep.Protocol == "vnc" {
		uikit.SiderLogo(c, "", uikit.SiderVNC)
		return
	}
	uikit.SiderLogo(c, logoName, uikit.SiderServer)
}

func catalogHostIconCompact(c *ui.Context, scope app.Scope, ep profile.Endpoint, logoName string) {
	if scope == app.ScopeFiles {
		protocol := uikit.SiderSFTP
		if ep.Protocol == "ftp" {
			protocol = uikit.SiderFTP
		}
		uikit.SiderLogoCompact(c, "", protocol)
		return
	}
	if ep.Protocol == "vnc" {
		uikit.SiderLogoCompact(c, "", uikit.SiderVNC)
		return
	}
	uikit.SiderLogoCompact(c, logoName, uikit.SiderServer)
}

func (v *View) catalogHostRow(c *ui.Context, scope app.Scope, slot catalogSlot) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	id := slot.key.hostID
	rec, ok := v.hostByID(id)
	if !ok {
		return ui.Box(c)
	}
	ep := rec.Endpoint
	logoName, system := v.hostSystem(ep)
	result := uikit.SiderRow(c, uikit.SiderRowProps{
		Key:               slot.key,
		Title:             ep.Name,
		Compact:           true,
		Subtitle:          hostSubtitle(ep),
		Description:       system,
		Logo:              func() { catalogHostIcon(c, scope, ep, logoName) },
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

func (v *View) catalogHostPillContents(c *ui.Context, scope app.Scope, id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	logoName, _ := v.hostSystem(rec.Endpoint)
	catalogHostIconCompact(c, scope, rec.Endpoint, logoName)
	uikit.DragPillLabel(c, rec.Endpoint.Name)
}

func (v *View) catalogPillPosition(c *ui.Context, d *catalogDragState) ui.Point {
	t := v.tokens()
	anchor := v.pointer
	if anchor == (ui.Point{}) {
		anchor = ui.Point{X: d.origin.X + t.Space.XXL, Y: d.dragOriginY + d.origin.H/2}
	}
	pillW := d.pillWidth
	if pillW <= 0 {
		pillW = min(uikit.DragPillMaxWidth, max(88, d.origin.W*0.65))
	}
	return uikit.DragPillPosition(c, anchor, pillW, t.Size.ControlLg)
}

func (v *View) catalogPillLanding(d *catalogDragState) ui.Point {
	pillH := v.tokens().Size.ControlLg
	return ui.Point{
		X: d.settleBase.X + theme.SpaceSM,
		Y: d.settleBase.Y + (d.settleBase.H-pillH)/2,
	}
}

func (v *View) catalogDragPreview(c *ui.Context, scope app.Scope) {
	t := v.tokens()
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil || d.finished || d.workspacePreviewActive {
		return
	}
	// This root sibling sits above the clipped sidebar and never takes layout
	// space or pointer input. The native source node only drives the gesture.
	pill := uikit.DragPill(c, d)
	if bounds := pill.Bounds(); bounds.W > 0 {
		d.pillWidth = bounds.W
	}
	pillH := t.Size.ControlLg
	if d.phase == catalogDragging {
		pos := v.catalogPillPosition(c, d)
		d.visualX, d.visualY = pos.X, pos.Y
		w := d.pillWidth
		if w <= 0 {
			w = min(uikit.DragPillMaxWidth, max(88, d.origin.W*0.65))
		}
		d.pillRect = ui.Rect{X: pos.X, Y: pos.Y, W: w, H: pillH}
		pill.Left(pos.X).Top(pos.Y)
	} else {
		animation := v.catalogLandingAnimation()
		if d.phase == catalogCanceling {
			animation = v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
		}
		target := v.catalogPillLanding(d)
		pill.Left(target.X).Top(target.Y).
			Draggable(&d.offset, ui.DraggableOptions{Animation: animation})
		minWait := t.Motion.Duration.Lift
		if v.reduceMotion(c) {
			minWait = 0
		}
		if d.settleSeed {
			d.settleSeed = false
			d.offset = ui.Point{}
			c.AnimationFrame()
		} else if !pill.Transitioning() && c.Now().Sub(d.settleStarted) >= minWait {
			d.finished = true
			if d.phase == catalogSettling && d.kind == catalogHostDrag {
				key := d.key
				page.catalogFlash, page.catalogFlashSeed = &key, 2
				page.catalogFlashUntil = c.Now().Add(t.Motion.Duration.Flash)
			}
			c.AnimationFrame()
		}
		dragOffset := pill.DragOffset()
		if !d.finished {
			if remaining := minWait - c.Now().Sub(d.settleStarted); remaining > 0 {
				c.After(remaining)
			} else if pill.Transitioning() && dragOffset == (ui.Point{}) {
				// AnimatePose settles without scheduling a build and Transitioning()
				// lags one frame; wake once more when Draggable is already at rest.
				c.AnimationFrame()
			}
		}
	}
	lift := v.positionAnimation(uikit.Tween(t.Motion.Duration.Lift))
	uikit.StyleDragPill(c, pill, uikit.DragPillProps{
		Dragging:  d.phase == catalogDragging,
		Animation: lift,
		Motion:    v.motion(c),
	})
	pill.Children(func() {
		if d.kind == catalogHostDrag {
			v.catalogHostPillContents(c, scope, d.host.hostID)
			return
		}
		if d.key.sourceID != "" {
			v.sourcePill(c, d.key.sourceID)
		} else if grp, ok := v.groupByID(d.groupID); ok {
			uikit.DragPillGroupLabel(c, grp.Name, v.groupCount(scope, grp), folderIcon)
		}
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

func (v *View) catalogMotion(scope app.Scope, key catalogKey) *catalogItemMotion {
	page := v.state(scope)
	if page.catalogItems == nil {
		page.catalogItems = map[catalogKey]*catalogItemMotion{}
	}
	if page.catalogItems[key] == nil {
		page.catalogItems[key] = &catalogItemMotion{}
	}
	return page.catalogItems[key]
}

func (v *View) syncCatalogWorkspacePreview(c *ui.Context, scope app.Scope) {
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
		ep = profile.CloneEndpoint(rec.Endpoint)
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

func (v *View) trackCatalogDrag(c *ui.Context, scope app.Scope, row ui.Element, slot catalogSlot) {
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
			originContentY: origin.Y - viewport.Y - catalogInsetY + page.catalogScroll.Y,
			dragOriginY:    origin.Y,
			targetGroupID:  slot.groupID,
			insideSidebar:  true,
			started:        c.Now(),
			lastFrame:      c.Now(),
			autoExpanded:   map[string]bool{},
		}
		pos := v.catalogPillPosition(c, d)
		d.visualX, d.visualY = pos.X, pos.Y
		if d.kind == catalogHostDrag {
			d.host = hostDrag{hostID: slot.key.hostID, groupID: slot.groupID}
			if grp, ok := v.groupByID(slot.groupID); ok {
				d.targetIndex = max(0, slices.Index(grp.HostIDs, d.host.hostID))
			}
		} else {
			d.targetGroupID, d.targetIndex = v.groupOriginalPosition(scope, slot.groupID)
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
		d.dragOriginY = d.origin.Y
		pos := v.catalogPillPosition(c, d)
		d.visualX, d.visualY = pos.X, pos.Y
	}
}

func (v *View) catalogExpanded(scope app.Scope, group app.GroupRecord) bool {
	page := v.state(scope)
	d := page.catalogDrag
	if d != nil && (d.phase == catalogDragging || d.pending) {
		if d.phase == catalogDragging && d.kind == catalogGroupDrag && d.collapseFrames >= 2 {
			return false
		}
		if d.autoExpanded[group.ID] {
			return true
		}
	}
	return !group.Collapsed || strings.TrimSpace(page.query) != ""
}

func catalogModeMatches(scope app.Scope, ep profile.Endpoint) bool {
	if scope == app.ScopeFiles {
		return ep.Protocol == "sftp" || ep.Protocol == "ftp"
	}
	return profile.IsRemote(ep.Protocol)
}

func (v *View) groupCount(scope app.Scope, g app.GroupRecord) int {
	n := v.catalogModeCount(scope, g.HostIDs)
	for _, child := range v.groupTree().Children[g.ID] {
		n += v.groupCount(scope, child)
	}
	return n
}

func (v *View) catalogModeCount(scope app.Scope, ids []string) int {
	count := 0
	for _, id := range ids {
		if rec, ok := v.hostByID(id); ok && catalogModeMatches(scope, rec.Endpoint) {
			count++
		}
	}
	return count
}

func (v *View) catalogMatches(scope app.Scope, group app.GroupRecord, hostID string) bool {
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
	text := ep.Name + " " + ep.User + " " + ep.Host + " " + logoName + " " + system + " " + v.groupTree().Path[group.ID] + " " + ep.Protocol
	return strings.Contains(strings.ToLower(text), query)
}

// VisibleGroups returns the ordered groups in scope that are visible under the
// current search filter.
func (v *View) VisibleGroups(scope app.Scope) []app.GroupRecord {
	scope = normalizeScope(scope)
	page := v.state(scope)
	query := strings.TrimSpace(page.query)
	groups := v.groupsForScope(scope)
	if query == "" {
		return groups
	}
	tree := v.groupTree()
	match := map[string]bool{}
	for i := len(groups) - 1; i >= 0; i-- {
		g := groups[i]
		if match[g.ID] || strings.Contains(strings.ToLower(tree.Path[g.ID]), strings.ToLower(query)) || slices.ContainsFunc(g.HostIDs, func(id string) bool { return v.catalogMatches(scope, g, id) }) {
			match[g.ID], match[g.ParentID] = true, true
		}
	}
	visible := slices.DeleteFunc(groups, func(g app.GroupRecord) bool { return !match[g.ID] })
	return visible
}

// MatchingHosts returns the ordered hosts in groupID that match scope and the
// current search filter.
func (v *View) MatchingHosts(scope app.Scope, groupID string) []app.HostRecord {
	scope = normalizeScope(scope)
	group, ok := v.groupByID(groupID)
	if !ok || group.Scope != scope {
		return nil
	}
	var out []app.HostRecord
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

func catalogHostsWithout(group app.GroupRecord, excludeHostID string) []string {
	ids := slices.Clone(group.HostIDs)
	if excludeHostID != "" {
		if index := slices.Index(ids, excludeHostID); index >= 0 {
			ids = slices.Delete(ids, index, index+1)
		}
	}
	return ids
}

func (v *View) groupOriginalPosition(scope app.Scope, groupID string) (string, int) {
	grp, ok := v.groupByID(groupID)
	if !ok {
		return "", 0
	}
	pos := 0
	for _, g := range v.groupTree().Children[grp.ParentID] {
		if g.ID == grp.ID {
			break
		}
		if g.Scope == scope {
			pos++
		}
	}
	return grp.ParentID, pos
}

func (v *View) catalogPreviewHosts(scope app.Scope, group app.GroupRecord) []string {
	d := v.state(scope).catalogDrag
	if d != nil && d.kind == catalogHostDrag && (d.phase == catalogDragging || d.pending) && (group.ID == d.host.groupID || d.pending) {
		return catalogHostsWithout(group, d.host.hostID)
	}
	return slices.Clone(group.HostIDs)
}

// Every header and host is a sibling of the same Column. MyGo keys include
// their parent; nesting hosts in group columns would lose identity across groups.
func (v *View) catalogPlan(c *ui.Context, scope app.Scope) []catalogSlot {
	page := v.state(scope)
	viewport := page.catalogScroll.Bounds(c)
	sizes := v.tokens().Size
	y := viewport.Y + catalogInsetY - page.catalogScroll.Y
	width := max(0, viewport.W-2*catalogInsetX)
	slots := []catalogSlot{}
	d := page.catalogDrag
	preview := d != nil && (d.phase == catalogDragging || d.pending)
	movingGroup := preview && d.kind == catalogGroupDrag
	draggingGroup := movingGroup && d.phase == catalogDragging
	groups := v.VisibleGroups(scope)
	tree := v.groupTree()
	if movingGroup && d.key.sourceID == "" {
		if moved, err := app.PreviewGroupMove(v.groupsForScope(scope), d.groupID, d.targetGroupID, d.targetIndex); err == nil {
			tree = app.IndexGroups(moved)
		}
	}
	visible := make(map[string]bool, len(groups))
	for _, g := range groups {
		visible[g.ID] = true
	}

	// Use one geometry for layout, drag previews and hit testing.
	add := func(key catalogKey, id string, indent float32, placeholder bool) {
		height := sizes.CatalogRowHeight
		if key.kind == catalogGroupDrag {
			height = sizes.GroupRow
		}
		r := ui.Rect{X: viewport.X + catalogInsetX + indent, Y: y, W: max(0, width-indent), H: height}
		slots = append(slots, catalogSlot{key: key, groupID: id, rect: r, headerRect: r, indent: indent, placeholder: placeholder})
		y += height
	}
	var visit func([]app.GroupRecord, float32)
	visit = func(children []app.GroupRecord, indent float32) {
		for _, group := range children {
			if !visible[group.ID] {
				continue
			}
			header := len(slots)
			placeholder := draggingGroup && group.ID == d.groupID
			add(catalogGroupKey(group.ID), group.ID, indent, placeholder)
			if placeholder {
				continue
			}
			expanded := v.catalogExpanded(scope, group)
			if !expanded && !draggingGroup {
				continue
			}
			childIndent := indent + catalogIndent
			visit(tree.Children[group.ID], childIndent)
			slots[header].hasChildren = len(slots) > header+1
			if expanded {
				ids := v.catalogPreviewHosts(scope, group)
				for position := 0; position <= len(ids); position++ {
					if preview && d.kind == catalogHostDrag && d.targetGroupID == group.ID && d.targetIndex == position {
						add(d.key, group.ID, childIndent, d.phase == catalogDragging)
					}
					if position < len(ids) && v.catalogMatches(scope, group, ids[position]) {
						add(catalogHostKey(ids[position]), group.ID, childIndent, false)
					}
				}
			}
		}
	}
	if scope != app.ScopeSSH || len(v.managed.sources) == 0 {
		visit(tree.Children[""], 0)
	} else {
		order := v.sourceOrder
		if movingGroup && d.sourceOrder != nil {
			order = d.sourceOrder
		}
		for _, key := range v.catalogRoots(tree, order) {
			if key.sourceID == "" {
				if group, ok := v.groupByID(key.groupID); ok {
					visit([]app.GroupRecord{group}, 0)
				}
				continue
			}
			add(key, "", 0, draggingGroup && key == d.key)
			if key.sourceID == v.managed.id && showSourceBody(d) {
				y += page.managedHeight
			}
		}
	}
	return slots
}

func containsCatalogPoint(r ui.Rect, p ui.Point) bool {
	return r.Contains(p.X, p.Y)
}

// The middle of a header accepts children. Its edges place a sibling.
// A pointer over the placeholder keeps the current destination stable.
func (v *View) groupDrop(scope app.Scope, d *catalogDragState, slots []catalogSlot, y float32) {
	tree := v.groupTree()
	parent, anchor := "", ""
	var rootAnchor catalogKey
	after := false
	d.hoverGroupID = ""
	d.invalidTarget = false
	for _, slot := range slots {
		if slot.key.kind != catalogGroupDrag {
			continue
		}
		r := slot.rect
		if slot.placeholder || slot.key == d.key {
			if y >= r.Y && y < r.Y+r.H {
				return
			}
			continue
		}
		if y >= r.Y+r.H {
			continue
		}
		if slot.key.sourceID != "" || d.key.sourceID != "" {
			rootAnchor = slot.key
			after = y > r.Y+r.H/2 || (y == r.Y+r.H/2 && d.origin.Y < r.Y)
			for rootAnchor.groupID != "" {
				g, ok := v.groupByID(rootAnchor.groupID)
				if !ok || g.ParentID == "" {
					break
				}
				rootAnchor = catalogGroupKey(g.ParentID)
				after = true
			}
			break
		}
		g, ok := v.groupByID(slot.groupID)
		if !ok {
			return
		}
		if y >= r.Y+r.H*0.25 && y <= r.Y+r.H*0.75 {
			parent = g.ID
			d.hoverGroupID = g.ID
		} else {
			parent, anchor = g.ParentID, g.ID
			rootAnchor = slot.key
			after = y > r.Y+r.H/2
		}
		break
	}
	pos := 0
	for _, g := range tree.Children[parent] {
		if g.Scope != scope || g.ID == d.groupID {
			continue
		}
		if g.ID == anchor {
			if after {
				pos++
			}
			break
		}
		pos++
	}
	moved, ok := v.groupByID(d.groupID)
	if d.key.sourceID == "" {
		d.invalidTarget = !ok || !tree.CanParent(d.groupID, parent) || slices.ContainsFunc(tree.Children[parent], func(g app.GroupRecord) bool {
			return g.Scope == scope && g.ID != d.groupID && strings.EqualFold(g.Name, moved.Name)
		})
		if d.invalidTarget {
			d.hoverGroupID = ""
			return
		}
	}
	if scope == app.ScopeSSH && len(v.managed.sources) > 0 && (parent == "" || moved.ParentID == "") {
		order, localIndex := v.moveRoot(tree, d.key, rootAnchor, after, parent == "")
		d.sourceOrder = order
		if parent == "" {
			pos = localIndex
		}
	} else {
		d.sourceOrder = nil
	}
	d.targetGroupID, d.targetIndex = parent, pos
}

// A parent's own hosts follow its entire subtree. The nearest preceding
// header can belong to a child, so always use the row's owner.
func catalogHostTarget(slots []catalogSlot, p ui.Point) (groupID, headerID string) {
	for i, slot := range slots {
		if slot.key.kind == catalogGroupDrag && containsCatalogPoint(slot.headerRect, p) {
			return slot.groupID, slot.groupID
		}
		if i == 0 || p.Y >= slot.rect.Y {
			groupID = slot.groupID
		}
	}
	return groupID, ""
}

func (v *View) insideLocalCatalog(c *ui.Context, page *scopeState) bool {
	r := page.catalogScroll.Bounds(c)
	if !containsCatalogPoint(r, v.pointer) {
		return false
	}
	if d := page.catalogDrag; d != nil && d.kind == catalogHostDrag {
		id, _ := catalogHostTarget(page.catalogSlots, v.pointer)
		return id != ""
	}
	return true
}

func (v *View) updateCatalogDestination(c *ui.Context, scope app.Scope) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil {
		return
	}
	if !v.insideLocalCatalog(c, page) {
		d.hoverGroupID, d.hoverStarted = "", time.Time{}
		return
	}
	if d.kind == catalogGroupDrag {
		v.groupDrop(scope, d, page.catalogSlots, v.pointer.Y)
		return
	}
	groupID, headerID := catalogHostTarget(page.catalogSlots, v.pointer)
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
	ids := catalogHostsWithout(group, d.host.hostID)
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

func (v *View) scrollCatalogDrag(c *ui.Context, scope app.Scope) {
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

func (v *View) finishCatalogDrag(c *ui.Context, scope app.Scope) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil {
		return
	}
	if d.phase != catalogDragging {
		if d.finished && !d.pressed && !d.pending {
			page.catalogDrag = nil
			c.AnimationFrame()
		}
		return
	}
	if d.held {
		v.scrollCatalogDrag(c, scope)
		order := d.sourceOrder
		group, index, hover, expanded := d.targetGroupID, d.targetIndex, d.hoverGroupID, len(d.autoExpanded)
		v.updateCatalogDestination(c, scope)
		if !slices.Equal(order, d.sourceOrder) || group != d.targetGroupID || index != d.targetIndex || hover != d.hoverGroupID || expanded != len(d.autoExpanded) {
			c.AnimationFrame()
		}
		return
	}
	if !d.released {
		v.settleCatalogDrag(c, scope, false)
		return
	}
	inside := v.insideLocalCatalog(c, page)
	if inside && !d.externalDrop {
		// Recompute at the release point, including a final pointer move that
		// arrived in the same frame as the release.
		v.updateCatalogDestination(c, scope)
	}
	v.settleCatalogDrag(c, scope, inside && !d.externalDrop && !d.invalidTarget)
}

func (v *View) settleCatalogDrag(c *ui.Context, scope app.Scope, commit bool) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil {
		return
	}
	// Restore expanded rows before computing the landing. Keep the new
	// order visible until the asynchronous save publishes its snapshot.
	d.phase = catalogCanceling
	d.awaitingRelease = !d.released
	if commit {
		d.phase = catalogSettling
		d.pending = true
	}
	d.hoverGroupID, d.hoverStarted = "", time.Time{}
	d.settleSeed, d.settleStarted = true, c.Now()
	d.settleBase = d.origin
	for _, slot := range v.catalogPlan(c, scope) {
		if slot.key == d.key {
			d.settleBase = slot.rect
			break
		}
		if d.kind == catalogHostDrag && slot.groupID == d.targetGroupID && slot.key.kind == catalogGroupDrag {
			// When the target stays folded there is no host slot. Center
			// the returning host on the header without shrinking the card.
			d.settleBase = slot.rect
			d.settleBase.Y += (slot.rect.H - d.origin.H) / 2
			d.settleBase.H = d.origin.H
		}
	}
	landing := v.catalogPillLanding(d)
	d.offset = ui.Point{X: d.visualX - landing.X, Y: d.visualY - landing.Y}
	v.catalogMotion(scope, d.key).offset = ui.Point{}
	if commit {
		kind := d.kind
		hostID := d.host.hostID
		groupID := d.groupID
		targetGroupID := d.targetGroupID
		targetIndex := d.targetIndex
		autoExpanded := make([]string, 0, len(d.autoExpanded))
		for gid := range d.autoExpanded {
			autoExpanded = append(autoExpanded, gid)
		}
		move := app.CatalogMove{GroupID: groupID, Position: targetIndex, Expand: autoExpanded, SourceOrder: d.sourceOrder}
		if kind == catalogHostDrag {
			move.HostID, move.GroupID = hostID, targetGroupID
		} else {
			move.ParentID = &targetGroupID
		}
		v.runCatalogEdit(func(ctx context.Context) error {
			return v.deps.App.MoveCatalogItem(ctx, move)
		}, func(err error) {
			d.pending = false
			if err == nil && move.SourceOrder != nil {
				v.sourceOrder = move.SourceOrder
			}
			if err != nil {
				v.persistenceNotice(locales.Fn("messageUnableToSaveOrderPreviousPositionsRestored"), err)
				if page.catalogDrag == d {
					d.phase = catalogCanceling
					d.settleBase = d.origin
					landing := v.catalogPillLanding(d)
					d.offset = ui.Point{X: d.visualX - landing.X, Y: d.visualY - landing.Y}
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
	if d.workspacePreviewActive {
		if v.deps.OnHostDragSettle != nil {
			v.deps.OnHostDragSettle(scope, d.settleBase, d.externalDrop)
		}
		d.finished = true
	}
	c.AnimationFrame()
}
