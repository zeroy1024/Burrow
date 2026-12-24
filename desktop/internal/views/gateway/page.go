package gatewayview

import (
	"fmt"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type gatewayRefKind uint8

const (
	gatewayRefDefault gatewayRefKind = iota
	gatewayRefHost
	gatewayRefGateway
	gatewayRefRuntime
)

func gatewayRefGroups() []string {
	return []string{
		locales.T("messageAppSettings"),
		locales.T("messageHostsAndSites"),
		locales.T("messageDownstreamGateways"),
		locales.T("messageRunning"),
	}
}

type gatewayRef struct {
	kind          gatewayRefKind
	label, detail string
	host          string
	gateway       string
}

func (v *View) gatewayReferences(snap app.CatalogSnapshot, id string) []gatewayRef {
	var refs []gatewayRef
	if snap.DefaultGatewayID == id {
		refs = append(refs, gatewayRef{
			kind:   gatewayRefDefault,
			label:  locales.T("messageDefaultAppGateway"),
			detail: locales.Named("gatewayDefaultFollowers", "count", gatewayFollowers(snap)),
		})
	}
	for _, h := range snap.Hosts {
		if h.Endpoint.Gateway == id {
			refs = append(refs, gatewayRef{
				kind:   gatewayRefHost,
				label:  h.Endpoint.Name,
				detail: hostKindLabel(h.Endpoint),
				host:   h.ID,
			})
		}
	}
	for _, g := range snap.Gateways {
		if g.UpstreamID == id {
			refs = append(refs, gatewayRef{
				kind:    gatewayRefGateway,
				label:   g.Name,
				detail:  locales.T("messageUsesThisGatewayUpstream"),
				gateway: g.ID,
			})
		}
	}
	return append(refs, v.gatewayRuntimeReferences(id)...)
}

func (v *View) gatewayRuntimeReferences(id string) []gatewayRef {
	var refs []gatewayRef
	addRuntime := func(label string) {
		refs = append(refs, gatewayRef{
			kind:   gatewayRefRuntime,
			label:  label,
			detail: locales.T("messageReleasedWhenClosed"),
		})
	}
	usage := v.deps.App.GatewayUsage(id, v.workspaceRefs(id))
	if usage.Connected {
		addRuntime(locales.T("messageActiveGatewayConnection"))
	}
	if usage.Terminal {
		addRuntime(locales.T("messageTerminalTransferOrRecoverableTab"))
	}
	if usage.Files {
		addRuntime(locales.T("messageFileSessionOrTransfer"))
	}
	return refs
}

func (v *View) workspaceRefs(id string) RuntimeRefPresence {
	if v.deps.ExtraRuntimeRefs != nil {
		return v.deps.ExtraRuntimeRefs(id)
	}
	return RuntimeRefPresence{}
}

func (v *View) gatewayLive(id string) bool {
	return len(v.gatewayRuntimeReferences(id)) > 0
}

// liveGatewaySet computes which gateways have active runtime references once per
// frame so rendering N rows avoids O(N) Transfer/Conn lock acquisitions.
func (v *View) liveGatewaySet(snap app.CatalogSnapshot) map[string]bool {
	if len(snap.Gateways) == 0 {
		return nil
	}
	live := v.deps.App.ActiveGatewayIDs()
	if v.deps.ExtraRuntimeRefs != nil {
		for _, g := range snap.Gateways {
			if live[g.ID] {
				continue
			}
			extra := v.deps.ExtraRuntimeRefs(g.ID)
			if extra.Terminal || extra.Files {
				live[g.ID] = true
			}
		}
	}
	return live
}

func (v *View) openGatewayReference(snap app.CatalogSnapshot, ref gatewayRef) {
	switch ref.kind {
	case gatewayRefGateway:
		v.selectGateway(ref.gateway)
	case gatewayRefHost:
		h, ok := hostByID(snap, ref.host)
		if !ok {
			return
		}
		target := host.SectionSSH
		scope := app.ScopeSSH
		if h.Scope() == app.ScopeFiles {
			target = host.SectionFiles
			scope = app.ScopeFiles
		}
		if v.deps.Host != nil {
			v.deps.Host.SwitchSection(target)
		}
		if v.deps.OnEditHost != nil {
			v.deps.OnEditHost(scope, h.ID)
		}
	}
}

func (v *View) gatewayMenu(snap app.CatalogSnapshot, g app.GatewayRecord) []uikit.MenuEntry {
	return []uikit.MenuEntry{
		{ID: "test", Label: locales.T("messageTestConnection"), Icon: uikit.IconPlay, Disabled: v.gatewayTestRunning(g.ID), OnChoose: func() { v.startGatewayTest(g.ID) }},
		{ID: "edit", Label: locales.T("messageEditGateway"), Icon: uikit.IconEdit, OnChoose: func() { v.startGatewayDraft(g, false) }},
		{ID: "default", Label: locales.T("messageSetAsAppDefaultGateway"), Icon: uikit.IconRoute, Disabled: snap.DefaultGatewayID == g.ID, OnChoose: func() { v.setDefaultGateway(g.ID) }},
		{ID: "before-delete", Separator: true},
		{ID: "delete", Label: locales.T("messageDeleteGateway"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() { v.startGatewayDraft(g, true) }},
	}
}

// Render keeps the gateway sidebar available even before the first gateway is saved.
func (v *View) Render(c *ui.Context) {
	if announce := v.takeAnnouncement(); announce != "" {
		c.Announce(announce)
	}
	env := v.themeEnv()
	t := env.Tokens
	snap := v.syncSnapshot()
	if v.sidebarWidth == 0 {
		v.sidebarWidth = t.Size.Sider
	}
	live := v.liveGatewaySet(snap)
	workspace := uikit.Workspace(c, host.SectionGateways)
	shown := uikit.SidebarShown(workspace, "gateway-sidebar", v.sidebarCollapsed, env.ReduceMotion)
	width := v.sidebarWidth * shown
	workspace.Children(func() {
		uikit.Card(c, env.CardProps(c, uikit.CardSidebar)).Key("gateway-list").
			Width(width).Shrink(0).MarginEnd(uikit.WorkspaceGap * shown).Hidden(shown == 0).Children(func() {
			v.gatewayList(c, env, t, snap, live, shown)
		})
		ui.Column(c).Key("gateway-workspace").Grow(1).MinWidth(0).MinHeight(0).Gap(uikit.WorkspaceGap).Children(func() {
			if len(snap.Gateways) > 0 {
				v.gatewayDefaultBar(c, env, t, snap, live)
			}
			g, ok := gatewayByID(snap, v.selected)
			if !ok {
				v.selectGateway("")
				title, detail := locales.T("gatewayChooseTitle"), locales.T("gatewayChooseHint")
				if len(snap.Gateways) == 0 {
					title, detail = locales.T("messageNoGatewaysYet"), locales.T("gatewayAddHint")
				}
				uikit.EmptyState(c, uikit.EmptyProps{Kind: uikit.EmptyConnection, Icon: routeIcon, Title: title, Detail: detail})
				return
			}
			uikit.Card(c, env.CardProps(c, uikit.CardDefault)).Key("gateway-detail").Grow(1).MinHeight(0).FillWidth().Children(func() {
				v.gatewayDetail(c, env, t, snap, g)
			})
		})
		edge := uikit.SidebarDivider(c, locales.T("messageResizeGatewaySidebar"), width, shown)
		uikit.ResizeGutter(c, edge, &v.sidebarWidth, t.Size.SiderMinWidth, t.Size.SiderMaxWidth, false)
	})
}

func (v *View) gatewayDefaultBar(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, liveGateways map[string]bool) {
	uikit.Card(c, env.CardProps(c, uikit.CardDefault)).Key("gateway-default-bar").FillWidth().Shrink(0).Padding(t.Space.SM, t.Space.LG).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(t.Space.MD).Shrink(0).Children(func() {
				uikit.Icon(c, routeIcon, uikit.IconProps{Tone: uikit.ToneSecondary})
				uikit.Text(c, locales.T("messageDefaultAppGateway"), uikit.TextProps{Style: uikit.TextBodyStrong}).Shrink(0)
				selected, glyph := snap.DefaultGatewayID, t.Size.IconXs
				options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDirect"), Detail: locales.T("messageNoGateway"), Leading: func() {
					gatewayTile(c, t, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, t.Size.BadgeSmall, glyph, t.Radius.Chip)
				}}}
				for _, g := range snap.Gateways {
					kind := g.Kind
					options = append(options, uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(kind), Leading: func() {
						gatewayKindTile(c, t, kind, t.Size.BadgeSmall, glyph, t.Radius.Chip)
					}})
				}
				input := uikit.Select(c, &selected, options, uikit.SelectProps{
					Motion:   env.Motion(c),
					Label:    locales.T("messageDefaultAppGateway"),
					Disabled: v.isCatalogSaving(),
				}).Width(t.Size.Sider).Shrink(0)
				if input.Changed() {
					v.setDefaultGateway(selected)
				}
			})
			// Keep the route and counts together when the sidebar leaves less room.
			ui.Row(c).Grow(1).Basis(t.Size.GatewaySummaryWidth).MinWidth(0).AlignItems(ui.Center).Gap(t.Space.MD).Children(func() {
				ui.Row(c).Grow(1).Basis(0).MinWidth(0).Clip().Gap(t.Space.XS).AlignItems(ui.Center).Children(func() {
					chain := v.gatewayChain(snap.DefaultGatewayID)
					if len(chain) == 0 {
						uikit.Text(c, locales.T("messageConnectDirectlyFromThisComputer"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).MinWidth(0).SingleLine().Ellipsis("…")
						return
					}
					uikit.Text(c, locales.T("messageThisComputer"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Shrink(0)
					for _, hop := range chain {
						uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
						uikit.Text(c, hop.Name, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary, Mono: true}).SingleLine().Ellipsis("…").MinWidth(0)
					}
				})
				live := 0
				for _, g := range snap.Gateways {
					if liveGateways[g.ID] {
						live++
					}
				}
				stat := func(label, value string, tone uikit.Tone) {
					ui.Row(c).Key(label).Gap(t.Space.XS).AlignItems(ui.Center).Shrink(0).Children(func() {
						uikit.Text(c, label, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
						uikit.Text(c, value, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: tone}).FontFeatures("tnum")
					})
				}
				stat(locales.T("messageUseDefault"), strconv.Itoa(gatewayFollowers(snap)), uikit.ToneNeutral)
				stat(locales.T("gatewaysTitle"), strconv.Itoa(len(snap.Gateways)), uikit.ToneNeutral)
				liveTone := uikit.ToneNeutral
				if live > 0 {
					liveTone = uikit.ToneSuccess
				}
				stat(locales.T("messageInUse"), strconv.Itoa(live), liveTone)
			})
		})
	})
}

func (v *View) gatewayList(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, liveGateways map[string]bool, shown float32) {
	menu := make([]uikit.MenuEntry, 0, len(gatewayKinds)+1)
	var hasPlugins bool
	for _, kind := range gatewayKinds {
		if !v.kindAvailable(kind) {
			continue
		}
		if !hasPlugins && !builtinGatewayKind(kind) {
			menu = append(menu, uikit.MenuEntry{ID: "before-plugins", Separator: true})
			hasPlugins = true
		}
		look := gatewayKindLook(t, kind)
		menu = append(menu, uikit.MenuEntry{
			ID: kind, Label: gatewayKindLabel(kind),
			Icon: look.icon, Image: look.logo,
			OnChoose: func() { v.OpenAddDialogWithKind(kind) },
		})
	}
	result := uikit.Sider(c, locales.T("gatewaysTitle"), uikit.SiderProps{
		Motion: env.Motion(c), Label: locales.T("messageGatewayList"),
		AddLabel: locales.T("messageAddGateway"), AddIcon: plusIcon, AddMenu: menu,
		Query: &v.query,
		Search: uikit.SearchProps{
			Label:       locales.T("messageSearchGateways"),
			Placeholder: locales.T("messageSearchGatewaysAndAddresses"),
			Icon:        searchIcon,
			Kbd:         uikit.ShortcutDisplay(v.searchShortcut(snap)),
		},
	}, func() {
		v.gatewayListBody(c, env, t, snap, liveGateways)
	})
	result.Slide(v.sidebarWidth, shown)
	if v.focusSearch && shown > 0 {
		result.SearchInput.Focus()
		v.focusSearch = false
	}
}

func (v *View) gatewayListBody(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, liveGateways map[string]bool) {
	arrowAnimation := displaceAnimation(env, t)
	transition := listTransition(env, t)
	query := strings.ToLower(strings.TrimSpace(v.query))
	titles := map[string]string{
		"ssh":       locales.T("messageSshGateway"),
		"socks5":    locales.T("messageSocks5Proxy"),
		"wireguard": locales.T("wgGateway"),
		"easytier":  locales.T("meshEasyTitle"), "zerotier": locales.T("meshZeroTitle"), "tailscale": locales.T("meshTailTitle"),
	}
	scrollViewport(c, "gateway-list-viewport", "gateway-list-scroll", &v.listScroll, locales.T("messageGatewayListScrollbar"), func(content ui.Element) {
		content.Padding(t.Space.XS, t.Space.SM).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				shown := 0
				for _, kind := range gatewayKinds {
					var items []app.GatewayRecord
					for _, g := range snap.Gateways {
						if g.Kind == kind && (query == "" || strings.Contains(strings.ToLower(g.Name+" "+gatewayKindLabel(g.Kind)+" "+gatewayAddress(snap, g)), query)) {
							items = append(items, g)
						}
					}
					if len(items) == 0 {
						continue
					}
					open := query != "" || !v.collapsed[kind]
					group := uikit.SiderGroup(c, uikit.SiderGroupProps{
						Key: "gateway-group-" + kind, Title: titles[kind], Count: len(items), Open: &open, Chevron: chevronIcon,
						Motion: env.Motion(c), ArrowAnimation: &arrowAnimation, DeferPresentation: true,
					})
					group.Root.Transition(transition)
					if shown > 0 {
						group.Root.MarginTop(t.Space.MD)
					}
					group.Present(c, uikit.SiderGroupPresentation{DisableToggle: query != ""})
					if group.Toggled {
						if v.collapsed == nil {
							v.collapsed = map[string]bool{}
						}
						v.collapsed[kind] = !open
					}
					if open {
						for _, g := range items {
							v.gatewayRow(c, env, t, snap, g, liveGateways[g.ID], transition)
						}
					}
					shown += len(items)
				}
				if shown == 0 && query != "" {
					uikit.EmptyMessage(c, locales.T("messageNoMatchingGateways"), uikit.EmptyCompact)
				}
			})
		})
	})
}

func (v *View) gatewayRow(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, g app.GatewayRecord, live bool, transition ui.ElementTransition) {
	selected, address := v.selected == g.ID, gatewayAddress(snap, g)
	row := uikit.SiderRowBase(c, g.ID).
		Label(locales.Named("uikitLabelWithDetail", "label", g.Name, "detail", address)).Selected(selected).FocusRing(false).
		Transition(transition)
	background := ui.Transparent
	if selected {
		background = uikit.Color(t.Color.State.SelectedAccent)
	} else if row.Hovered() {
		background = uikit.Color(t.Color.State.RowHover)
	}
	uikit.SurfaceFill(row, row.AnimateColor("row-bg", background, uikit.Tween(t.Motion.Duration.Focus)))
	if row.FocusVisible() {
		uikit.FocusOutline(row, t.Radius.Control, t)
	}
	if row.Clicked() {
		v.selectGateway(g.ID)
	}
	hops, isDefault := len(v.gatewayChain(g.ID)), snap.DefaultGatewayID == g.ID
	row.Children(func() {
		ui.Box(c).Shrink(0).PassThrough().Children(func() {
			gatewayKindTile(c, t, g.Kind, t.Size.Control, t.Size.IconSm, t.Radius.Control)
			if live {
				ring := uikit.Color(t.Color.Surface.Card)
				if selected {
					ring = uikit.Color(t.Color.State.SelectedAccent)
				}
				stroke := 2 * t.Size.Divider
				dot := t.Size.Dot + 2*stroke
				ui.Box(c).Absolute().Right(-t.Size.DotHalo).Bottom(-t.Size.DotHalo).Size(dot, dot).Radius(t.Radius.Pill).
					Background(uikit.Color(t.Color.Success.Default)).Border(stroke, ring).PassThrough()
			}
		})
		uikit.SiderRowLabel(c, g.Name, address)
		if isDefault || hops > 1 {
			ui.Column(c).Shrink(0).AlignItems(ui.End).Gap(t.Space.XS).PassThrough().Children(func() {
				if isDefault {
					uikit.Badge(c, locales.T("messageDefault"), uikit.BadgeProps{Tone: uikit.ToneAccent}).PassThrough()
				}
				if hops > 1 {
					ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
						uikit.Icon(c, routeIcon, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary}).PassThrough()
						uikit.Text(c, locales.Named("gatewayHopCount", "count", hops), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).PassThrough()
					})
				}
			})
		}
		more := uikit.SiderMore(c, row, uikit.SiderMoreProps{Icon: moreIcon, Label: locales.Named("actionsForName", "name", g.Name)})
		uikit.RowMenuOn(c, row, more, v.gatewayMenu(snap, g), env.Motion(c))
	})
}

func (v *View) gatewayDetail(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, g app.GatewayRecord) {
	refs := v.gatewayReferences(snap, g.ID)
	live := slices.ContainsFunc(refs, func(ref gatewayRef) bool { return ref.kind == gatewayRefRuntime })
	ui.Row(c).Key("gateway-detail-header").FillWidth().Shrink(0).Padding(t.Space.LG, t.Space.XL).
		Gap(t.Space.MD).AlignItems(ui.Center).BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).Children(func() {
		gatewayKindTile(c, t, g.Kind, t.Size.ModalIconTile, t.Size.Icon, t.Radius.RailButton)
		uikit.IconLabelColumn(c, uikit.SizeLg).Children(func() {
			ui.Row(c).MinWidth(0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, g.Name, uikit.TextProps{Style: uikit.TextTitle}).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				uikit.Badge(c, gatewayKindLabel(g.Kind), uikit.BadgeProps{})
				if snap.DefaultGatewayID == g.ID {
					uikit.Badge(c, locales.T("messageDefaultGateway"), uikit.BadgeProps{Tone: uikit.ToneAccent})
				}
				if live {
					uikit.Badge(c, locales.T("messageInUse"), uikit.BadgeProps{Tone: uikit.ToneSuccess, Dot: true})
				}
			})
			uikit.Text(c, gatewayAddress(snap, g), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary, Mono: true}).
				SingleLine().Ellipsis("…").Selectable()
		})
		ui.Row(c).Shrink(0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
			uikit.Button(c, locales.T("messageTestConnection"), uikit.ButtonProps{Icon: uikit.IconPlay, Disabled: v.gatewayTestRunning(g.ID)}).
				OnClick(func() { v.startGatewayTest(g.ID) })
			uikit.Button(c, locales.T("messageEdit"), uikit.ButtonProps{Icon: uikit.IconEdit}).
				OnClick(func() { v.startGatewayDraft(g, false) })
			more := uikit.IconButton(c, moreIcon, uikit.IconButtonProps{Key: "gateway-more", Label: locales.T("messageMoreGatewayActions"), Variant: uikit.IconFilled})
			uikit.MenuOn(c, more, v.gatewayMenu(snap, g), env.Motion(c))
		})
	})
	scrollViewport(c, "gateway-detail-viewport", "gateway-detail-scroll", &v.scroll, locales.T("messageGatewayDetailsScrollbar"), func(content ui.Element) {
		content.Children(func() {
			ui.Column(c).FillWidth().Padding(t.Space.XL).Gap(t.Space.XXL).Children(func() {
				ui.Column(c).Key("route").FillWidth().Children(func() {
					gatewaySectionTitle(c, locales.T("messageConnectionRoute"), locales.T("messageOutboundRouteForTerminalFileTransferAndMcpConnectionsUsingThisGateway"), nil)
					v.gatewayRoute(c, env, t, snap, g)
					v.gatewayTestStrip(c, env, t, g)
				})
				ui.Column(c).Key("facts").FillWidth().Children(func() {
					gatewaySectionTitle(c, locales.T("messageConfiguration"), "", nil)
					v.gatewayFacts(c, t, snap, g)
				})
				ui.Column(c).Key("references").FillWidth().Children(func() {
					note := ""
					if len(refs) > 0 {
						note = locales.T("messageRemoveAllReferencesBeforeDeletingThisGateway")
					}
					gatewaySectionTitle(c, locales.T("messageReferences"), note, func() { uikit.Count(c, len(refs), uikit.CountProps{}) })
					v.gatewayReferenceGroups(c, t, snap, refs)
				})
			})
		})
	})
}

func gatewaySectionTitle(c *ui.Context, title, note string, count func()) {
	ui.Row(c).FillWidth().Gap(theme.SpaceSM).AlignItems(ui.Center).MarginBottom(theme.SpaceSM).Children(func() {
		uikit.Text(c, title, uikit.TextProps{Style: uikit.TextHeadline}).Shrink(0)
		if count != nil {
			count()
			ui.Spacer(c)
		}
		if note != "" {
			uikit.Text(c, note, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

type gatewayLinkState uint8

const (
	gatewayLinkIdle gatewayLinkState = iota
	gatewayLinkTarget
	gatewayLinkFlow
	gatewayLinkOK
	gatewayLinkFail
)

func (v *View) gatewayRoute(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, g app.GatewayRecord) {
	chain, test, reduced := v.gatewayChain(g.ID), v.gatewayTestHops(g.ID), env.ReducedMotion(c)
	route := ui.Box(c).Key("gateway-route").FillWidth().MinWidth(0).Radius(t.Radius.Card).Clip()
	uikit.SurfaceFill(route, uikit.Color(t.Color.Surface.Sunken)).Children(func() {
		scroll := ui.ScrollHorizontal(c).FillWidth().MinWidth(0).TrackScroll(&v.routeScroll)
		scroll.Children(func() {
			// Keep the existing flex layout until even the minimum node widths
			// no longer fit. The links' translated labels also need room.
			body := ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.XL).AlignItems(ui.Center)
			minWidth := 2*(t.Space.XL+t.Size.GatewayEndMinWidth) + float32(len(chain))*t.Size.GatewayHopMinWidth
			body.Children(func() {
				gatewayRouteEnd(c, t, uikit.IconSVG(uikit.IconLaptop), locales.T("messageOrigin"), locales.T("messageThisComputer"), locales.T("messageLocalNetwork"), false)
				for index, hop := range chain {
					label := locales.T("messageDirect")
					if index > 0 {
						label = gatewayLegLabel(chain[index-1].Kind)
					}
					link, mark := test.link(hop.ID)
					minWidth += gatewayRouteLink(c.Key("link-"+hop.ID), t, label, link, reduced)
					v.gatewayRouteNode(c, env, t, snap, hop, hop.ID == g.ID, mark)
				}
				minWidth += gatewayRouteLink(c.Key("link-target"), t, gatewayLegLabel(g.Kind), gatewayLinkTarget, reduced)
				gatewayRouteEnd(c, t, serverIcon, locales.T("messageDestination2"), locales.T("messageTargetHost"), locales.T("messageDeterminedByTheHostOrSite"), true)
			})
			body.MinWidth(minWidth)
		})
		uikit.Scrollbars(c, route, scroll, &v.routeScroll, uikit.ScrollbarProps{Horizontal: true, Label: locales.T("messageConnectionRoute")})
	})
}

func gatewayRouteEnd(c *ui.Context, t *theme.Theme, icon *ui.SVG, kind, title, detail string, target bool) {
	node := ui.Column(c).Key(kind).Basis(t.Size.Sider / 2).Shrink(1).MinWidth(t.Size.GatewayEndMinWidth).
		Padding(t.Space.SM - t.Size.Divider).Gap(t.Space.XS).Radius(t.Radius.Control)
	if target {
		node.Basis(t.Size.Sider*2/3).Border(t.Size.Divider, uikit.Color(t.Color.Border.ControlHover)).BorderStyle(ui.BorderDashed)
	} else {
		uikit.SurfaceBorder(node, uikit.Color(t.Color.Surface.Raised), t.Size.Divider, uikit.Color(t.Color.Border.Outline))
	}
	node.Children(func() {
		ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).MarginBottom(t.Space.XS).Children(func() {
			gatewayTile(c, t, icon, color.NRGBA{}, t.Size.BadgeMedium, t.Size.IconXs, t.Radius.Chip)
			uikit.Text(c, kind, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0)
		})
		uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…").MinWidth(0)
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

func (v *View) gatewayRouteNode(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, hop app.GatewayRecord, current bool, mark gatewayLinkState) {
	var node ui.Element
	fill := uikit.Color(t.Color.Surface.Raised)
	if current {
		node = uikit.SurfaceShadow(ui.Column(c).Key(hop.ID).Padding(t.Space.SM), fill, t.Shadow.ControlFocus)
	} else {
		node = ui.ButtonBase(c).Key(hop.ID).Column().AlignItems(ui.Stretch).Label(locales.T("messageViewGateway") + hop.Name).
			FocusRing(false).Padding(t.Space.SM - t.Size.Divider)
		fill = uikit.RaisedFill(t, node)
		uikit.SurfaceBorder(node, fill, t.Size.Divider, uikit.Color(t.Color.Border.Outline))
		if node.FocusVisible() {
			uikit.FocusOutline(node, t.Radius.Control, t)
		}
		node.OnClick(func() { v.selectGateway(hop.ID) })
	}
	node.Basis(t.Size.Sider * 3 / 4).Shrink(1).MinWidth(t.Size.GatewayHopMinWidth).Gap(t.Space.XS).Radius(t.Radius.Control)
	node.Children(func() {
		ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).MarginBottom(t.Space.XS).PassThrough().Children(func() {
			gatewayKindTile(c, t, hop.Kind, t.Size.BadgeMedium, t.Size.IconXs, t.Radius.Chip)
			uikit.Text(c, gatewayKindLabel(hop.Kind), uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary}).
				SingleLine().Ellipsis("…").MinWidth(0).PassThrough()
			ui.Spacer(c).PassThrough()
			switch mark {
			case gatewayLinkFlow:
				uikit.Spinner(c, uikit.SpinnerProps{Size: uikit.SizeXs, Tone: uikit.ToneAccent, Label: locales.T("messageTesting2"), Motion: env.Motion(c)}).PassThrough()
			case gatewayLinkOK, gatewayLinkFail:
				icon, tone := uikit.IconCheck, uikit.ToneSuccess
				if mark == gatewayLinkFail {
					icon, tone = uikit.IconClose, uikit.ToneDanger
				}
				fill, ink, _ := uikit.BadgeColors(t, tone)
				ui.Box(c).Size(t.Size.BadgeSmall, t.Size.BadgeSmall).Radius(t.Radius.Pill).Background(uikit.Color(fill)).Center().PassThrough().Children(func() {
					uikit.Icon(c, icon, uikit.IconProps{Size: uikit.SizeXs}).TextColor(uikit.Color(ink)).PassThrough()
				})
			}
		})
		uikit.Text(c, hop.Name, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…").MinWidth(0).PassThrough()
		endpoint := uikit.Text(c, gatewayEndpoint(snap, hop), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary, Mono: true}).
			SingleLine().Ellipsis("…").MinWidth(0)
		uikit.Tip(c, endpoint, gatewayAddress(snap, hop), "")
		if current {
			uikit.Badge(c, locales.T("messageThisGateway"), uikit.BadgeProps{Tone: uikit.ToneOnAccent}).Absolute().
				Top(-t.Size.BadgeSmall / 2).Left(t.Space.SM).PassThrough()
		}
	})
}

func gatewayRouteLink(c *ui.Context, t *theme.Theme, label string, state gatewayLinkState, reduced bool) float32 {
	ink, tone := t.Color.Border.ControlHover, uikit.ToneTertiary
	switch state {
	case gatewayLinkTarget:
		ink = t.Color.Text.Quaternary
	case gatewayLinkFlow:
		ink, tone = t.Color.Accent.Indicator, uikit.ToneAccent
	case gatewayLinkOK:
		ink = t.Color.Success.Text
	case gatewayLinkFail:
		ink = t.Color.Danger.Text
	}
	labelWidth, _ := ui.ShapeText(label, uikit.TextFont(uikit.TextCaption2), 0).Size()
	minWidth := max(t.Size.Control+t.Space.MD, labelWidth+2*t.Space.XS)
	ui.Column(c).Basis(t.Size.Control + t.Space.LG).Grow(1).Shrink(1).MinWidth(minWidth).
		PaddingX(t.Space.XS).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextCaption2, Tone: tone}).SingleLine().PassThrough()
		arrow := ui.Box(c).FillWidth().Height(t.Size.GatewayArrowHeight).PassThrough()
		type cachedHead struct {
			end, y float32
			path   ui.Path
		}
		head := ui.Local(arrow, "gateway-route-arrow", func() cachedHead { return cachedHead{} })
		strokeColor := uikit.Color(ink)
		arrow.Draw(func(p *ui.Painter, r ui.Rect) {
			y, stroke, end := r.Y+r.H/2, t.Size.FocusRing, r.X+r.W-t.Size.Divider
			span := max(0, end-r.X)
			switch state {
			case gatewayLinkTarget, gatewayLinkFail:
				for x := r.X; x < end; x += 2 * t.Space.XS {
					x1 := min(end, x+t.Space.XS)
					if x1 > x {
						p.Fill(ui.Rect{X: x, Y: y - stroke/2, W: x1 - x, H: stroke}, strokeColor, 0)
					}
				}
			case gatewayLinkFlow:
				const period = 450 * time.Millisecond
				dash := 4 * stroke
				cycle := dash + t.Space.XS
				offset := float32(0)
				if !reduced {
					offset = float32(p.Now().UnixNano()%int64(period)) / float32(period) * cycle
					p.AnimationFrameRate(30)
				}
				for x := r.X + offset - cycle; x < end; x += cycle {
					x0, x1 := max(r.X, x), min(end, x+dash)
					if x1 > x0 {
						p.Fill(ui.Rect{X: x0, Y: y - stroke/2, W: x1 - x0, H: stroke}, strokeColor, 0)
					}
				}
			default:
				if span > 0 {
					p.Fill(ui.Rect{X: r.X, Y: y - stroke/2, W: span, H: stroke}, strokeColor, 0)
				}
			}
			if head.end != end || head.y != y {
				tip := r.H/2 - t.Size.Divider
				head.end, head.y = end, y
				head.path.Reset().MoveTo(end-tip, y-tip).LineTo(end, y).LineTo(end-tip, y+tip)
			}
			p.StrokePath(&head.path, stroke, strokeColor)
		})
	})
	return minWidth
}

func (v *View) gatewayTestStrip(c *ui.Context, env host.ThemeEnv, t *theme.Theme, g app.GatewayRecord) {
	strip := func(background color.NRGBA, label string) ui.Element {
		row := ui.Row(c).Key("gateway-test-strip").FillWidth().MarginTop(t.Space.SM).Padding(t.Space.SM, t.Space.MD).
			Gap(t.Space.SM).Radius(t.Radius.Control).AlignItems(ui.Center).Role(ui.RoleStatus).Label(label)
		return uikit.SurfaceFill(row, uikit.Color(background))
	}
	retry := func() {
		uikit.Button(c, locales.T("messageTestAgain"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Icon: uikit.IconRefresh}).
			Shrink(0).OnClick(func() { v.startGatewayTest(g.ID) })
	}
	chain := v.gatewayChain(g.ID)
	if len(chain) > 0 {
		v.liveTunnel(c, chain[0])
	}
	running, test, record, tested := v.gatewayTestDisplay(g.ID)
	if running {
		hopIdx := test.connecting
		if hopIdx < 0 {
			hopIdx = 0
		}
		hop := g.Name
		if hopIdx < len(test.route) {
			hop = test.route[hopIdx].Name
		}
		message := locales.Named("gatewayConnecting", "name", hop)
		if len(test.route) > 1 {
			message = fmt.Sprintf(locales.T("messageConnectingToHop"), hopIdx+1, len(test.route), hop)
		}
		strip(t.Color.Accent.Subtle, message).Children(func() {
			uikit.Spinner(c, uikit.SpinnerProps{Size: uikit.SizeXs, Tone: uikit.ToneAccent, Label: locales.T("messageTesting2"), Motion: env.Motion(c)})
			ui.Text(c, message).FontSize(t.Font.Size.Small).TextColor(uikit.Color(t.Color.Text.AccentStrong)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Shrink(0).OnClick(v.cancelGatewayTest)
		})
		return
	}
	result := record.result
	if !tested {
		via := locales.T("messageDirectly")
		if len(chain) > 1 {
			via = locales.T("messageViaUpstreamGateway")
		}
		ui.Row(c).Key("gateway-test-hint").FillWidth().MarginTop(t.Space.SM).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
			uikit.Icon(c, infoIcon, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
			uikit.Text(c, locales.Named("gatewayTestHint", "via", via, "kind", g.Kind), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0)
		})
		return
	}
	if result.Err == nil {
		strip(t.Color.Success.Subtle, result.Summary.String()).Children(func() {
			uikit.Icon(c, sessionCheckIcon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSuccess})
			uikit.Text(c, result.Summary.String(), uikit.TextProps{Style: uikit.TextBodyStrong, Tone: uikit.ToneSuccess}).Shrink(0)
			uikit.Text(c, result.Detail.String(), uikit.TextProps{Style: uikit.TextSmall}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()
			retry()
		})
		return
	}
	summary := result.Summary.String()
	if test.failed >= 0 && test.failed < len(test.route) {
		summary = locales.Named("gatewayFailureAtHop", "name", test.route[test.failed].Name, "reason", summary)
	}
	strip(t.Color.Danger.Subtle, summary).AlignItems(ui.Start).Children(func() {
		uikit.Icon(c, sessionAlertIcon, uikit.IconProps{Size: uikit.SizeSm}).TextColor(uikit.Color(t.Color.Danger.Default))
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
			uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: uikit.ToneDanger})
			uikit.Text(c, result.Detail.String(), uikit.TextProps{Style: uikit.TextFootnote, Mono: true}).Selectable()
		})
		retry()
	})
}

func gatewayChip(row ui.Element, t *theme.Theme, border float32) ui.Element {
	return row.Height(t.Size.ControlSm).Padding(0, t.Space.SM-border, 0, t.Space.XS-border).Gap(t.Space.XS).
		Radius(theme.InsetRadius(t.Radius.Card, t.Space.XS)).AlignItems(ui.Center)
}

func (v *View) gatewayFacts(c *ui.Context, t *theme.Theme, snap app.CatalogSnapshot, g app.GatewayRecord) {
	type fact struct {
		label, value string
		mono         bool
		render       func()
	}
	tile, glyph := t.Size.Icon, t.Size.IconXs
	chip := func(key string, leading func(), label string, open func()) func() {
		return func() {
			button := gatewayChip(ui.ButtonBase(c).Key(key), t, 0).Label(label).FocusRing(false)
			uikit.SurfaceFill(button, uikit.ControlFill(t, button, uikit.Color(t.Color.Surface.Control)))
			if button.FocusVisible() {
				uikit.FocusOutline(button, theme.InsetRadius(t.Radius.Card, t.Space.XS), t)
			}
			button.OnClick(open).Children(func() {
				leading()
				uikit.Text(c, label, uikit.TextProps{Style: uikit.TextSmall}).SingleLine().PassThrough()
				uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary}).PassThrough()
			})
		}
	}
	previous := func() { uikit.Text(c, locales.T("messageDirect"), uikit.TextProps{}).Shrink(0) }
	if chain := v.gatewayChain(g.ID); len(chain) > 1 {
		u := chain[len(chain)-2]
		previous = chip("upstream", func() { gatewayKindTile(c, t, u.Kind, tile, glyph, t.Radius.Chip) }, u.Name, func() { v.selectGateway(u.ID) })
	}
	upstream := fact{label: locales.T("messageUpstreamGateway"), render: func() {
		previous()
		if g.Kind == "ssh" {
			uikit.Text(c, locales.T("messageUseSourceHostRoute"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0)
		}
	}}
	var facts []fact
	note := locales.T("messageTheProxyResolvesTheTargetHostnameFtpFtpsThroughAGatewayRequiresPassive")
	var editHost func()
	switch g.Kind {
	case "ssh":
		h, id, ok := gatewayHost(snap, g)
		auth := map[string]string{"password": locales.T("commonPassword"), "key": locales.T("messagePrivateKeys"), "agent": "SSH Agent"}[h.Endpoint.Auth]
		if h.Endpoint.Auth == "password" && h.Endpoint.PasswordSaved {
			auth += locales.T("messageSaved")
		}
		keepalive, healthCheck := locales.T("commonClose"), locales.T("commonClose")
		if h.Endpoint.SSH != nil && h.Endpoint.SSH.KeepAlive > 0 {
			keepalive = strconv.Itoa(h.Endpoint.SSH.KeepAlive) + locales.T("messageS")
		}
		if h.Endpoint.SSH != nil && h.Endpoint.SSH.HealthCheck > 0 {
			healthCheck = strconv.Itoa(h.Endpoint.SSH.HealthCheck) + locales.T("messageS")
		}
		sourceFact := fact{label: locales.T("messageSourceHost"), value: "—"}
		if ok {
			editHost = func() { v.openGatewayReference(snap, gatewayRef{kind: gatewayRefHost, host: id}) }
			sourceFact = fact{
				label:  locales.T("messageSourceHost"),
				render: chip("source", func() { gatewayTile(c, t, terminalIcon, color.NRGBA{}, tile, glyph, t.Radius.Chip) }, h.Endpoint.Name, editHost),
			}
		}
		facts = []fact{
			sourceFact,
			{label: locales.T("messageAddress"), value: gatewayAddress(snap, g), mono: true},
			{label: locales.T("messageAuthentication"), value: auth},
			{label: locales.T("tcpKeepalive"), value: keepalive},
			{label: locales.T("sshHealthCheck"), value: healthCheck},
			upstream,
			{label: locales.T("messageConnectionSharing"), value: locales.T("messageMultipleTargetsShareOneSshConnection")},
		}
		note = locales.Named("gatewaySourceSettings", "name", h.Endpoint.Name)
	case "easytier", "zerotier", "tailscale":
		for _, f := range meshFacts(g) {
			facts = append(facts, fact{label: f.label, value: f.value, mono: f.mono})
		}
		facts = append(facts, fact{label: locales.T("messageConnectionSharing"), value: locales.T("wgShared")})
		note = locales.T("meshFirstHop")
		if g.Kind == "zerotier" {
			note += " " + locales.T("meshZeroLimit")
		}
	case "wireguard":
		var wg profile.WireGuardConfig
		if g.WG != nil {
			wg = *g.WG
		}
		facts = []fact{
			{label: locales.T("wgEndpoint"), value: wg.Endpoint, mono: true},
			{label: locales.T("wgAddresses"), value: strings.Join(wg.Addresses, ", "), mono: true},
			{label: locales.T("wgAllowedIPs"), value: strings.Join(wg.AllowedIPs, ", "), mono: true},
			{label: locales.T("wgDNS"), value: strings.Join(wg.DNS, ", "), mono: true},
			{label: locales.T("wgPeerKey"), value: wg.PublicKey, mono: true},
			{label: locales.T("wgClientKey"), value: wg.ClientPublicKey, mono: true},
			{label: locales.T("wgMTU"), value: strconv.Itoa(wg.MTU), mono: true},
			{label: locales.T("messageConnectionSharing"), value: locales.T("wgShared")},
		}
		note = locales.T("wgUserSpace") + " " + locales.T("wgFirstHop")
	default:
		auth, user, password := locales.T("messageNoAuthentication"), "—", "—"
		if g.SOCKS != nil && g.SOCKS.Username != "" {
			auth, user, password = locales.T("messageUsernameAndPassword"), g.SOCKS.Username, locales.T("messageAskWhenConnecting")
			if g.SOCKS.PasswordSaved {
				password = locales.T("messageSavedInVault")
			}
		}
		facts = []fact{
			{label: locales.T("messageAddress"), value: gatewayEndpoint(snap, g), mono: true},
			{label: locales.T("messageAuthentication"), value: auth},
			{label: locales.T("messageUsername"), value: user, mono: g.SOCKS != nil && g.SOCKS.Username != ""},
			{label: locales.T("commonPassword"), value: password},
			upstream,
			{label: locales.T("messageConnectionMode"), value: locales.T("messageASeparateConnectionForEachTarget")},
		}
	}
	for start := 0; start < len(facts); start += 2 {
		ui.Row(c).Key(start).FillWidth().Gap(t.Space.XXL).Children(func() {
			for _, item := range facts[start:min(start+2, len(facts))] {
				ui.Row(c).Key(item.label).Grow(1).Basis(0).MinWidth(0).MinHeight(t.Size.Control+t.Space.SM).
					Gap(t.Space.MD).AlignItems(ui.Center).BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Subtle)).Children(func() {
					uikit.Text(c, item.label, uikit.TextProps{Tone: uikit.ToneSecondary}).Width(t.Size.FormLabel).Shrink(0).SingleLine()
					if item.render != nil {
						item.render()
						return
					}
					uikit.Text(c, item.value, uikit.TextProps{Mono: item.mono}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()
				})
			}
		})
	}
	ui.Row(c).Key("note").FillWidth().MarginTop(t.Space.MD).Gap(t.Space.SM).AlignItems(ui.Start).Children(func() {
		uikit.Icon(c, infoIcon, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
		uikit.Text(c, note, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0)
		if editHost != nil {
			uikit.Button(c, locales.T("messageEditHost"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Shrink(0).OnClick(editHost)
		}
	})
}

func gatewayReferencePanel(panel ui.Element, t *theme.Theme, background color.NRGBA) ui.Element {
	panel.FillWidth().Padding(t.Space.XS - t.Size.Divider).Radius(t.Radius.Lift)
	return uikit.SurfaceBorder(panel, uikit.Color(background), t.Size.Divider, uikit.Color(t.Color.Border.Outline))
}

func (v *View) gatewayReferenceGroups(c *ui.Context, t *theme.Theme, snap app.CatalogSnapshot, refs []gatewayRef) {
	if len(refs) == 0 {
		gatewayReferencePanel(ui.Row(c), t, t.Color.Surface.SettingsGroup).
			Padding(t.Space.MD - t.Size.Divider).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
			uikit.Icon(c, sessionCheckIcon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSuccess})
			uikit.Text(c, locales.T("messageNoSessionsGatewaysOrActiveConnectionsReferenceThisGatewayItCanBeDeleted"),
				uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		})
		return
	}
	groupTitles := gatewayRefGroups()
	var groups [][]gatewayRef
	for kind := range groupTitles {
		var group []gatewayRef
		for _, ref := range refs {
			if ref.kind == gatewayRefKind(kind) {
				group = append(group, ref)
			}
		}
		if len(group) > 0 {
			groups = append(groups, group)
		}
	}
	ui.Row(c).FillWidth().Gap(t.Space.SM).AlignItems(ui.Start).Children(func() {
		for column := range 2 {
			ui.Column(c).Key(column).Grow(1).Basis(0).MinWidth(0).Gap(t.Space.SM).Children(func() {
				for index := column; index < len(groups); index += 2 {
					group := groups[index]
					gatewayReferencePanel(ui.Column(c).Key(group[0].kind), t, t.Color.Surface.SettingsGroup).Children(func() {
						ui.Row(c).Padding(t.Space.XS).Gap(t.Space.XS).AlignItems(ui.Center).Children(func() {
							uikit.Text(c, groupTitles[group[0].kind], uikit.TextProps{Style: uikit.TextLabel, Tone: uikit.ToneSecondary})
							uikit.Count(c, len(group), uikit.CountProps{})
						})
						for position, ref := range group {
							v.gatewayReferenceRow(c.Key(position), t, snap, ref, true)
						}
					})
				}
			})
		}
	})
}

func (v *View) gatewayReferenceRow(c *ui.Context, t *theme.Theme, snap app.CatalogSnapshot, ref gatewayRef, interactive bool) {
	navigable := interactive && (ref.kind == gatewayRefHost || ref.kind == gatewayRefGateway)
	var row ui.Element
	rowRadius := theme.InsetRadius(t.Radius.Lift, t.Space.XS)
	if navigable {
		label := locales.T("messageEdit2") + ref.label
		if ref.kind == gatewayRefGateway {
			label = locales.T("messageViewGateway") + ref.label
		}
		row = ui.ButtonBase(c).Label(label).FocusRing(false)
		uikit.SurfaceFill(row, uikit.ControlFill(t, row, uikit.Color(t.Color.Surface.SettingsGroup)))
		if row.FocusVisible() {
			uikit.FocusOutline(row, rowRadius, t)
		}
		row.OnClick(func() { v.openGatewayReference(snap, ref) })
	} else {
		row = ui.Row(c).Label(ref.label)
	}
	row.FillWidth().Shrink(0).Height(t.Size.ControlSm + 2*t.Space.XS).PaddingX(t.Space.XS).Gap(t.Space.SM).Radius(rowRadius).
		AlignItems(ui.Center).Description(ref.detail).Children(func() {
		box, glyph, radius := t.Size.ControlSm, t.Size.IconXs, theme.InsetRadius(rowRadius, t.Space.XS)
		switch ref.kind {
		case gatewayRefDefault:
			gatewayTile(c, t, routeIcon, color.NRGBA{}, box, glyph, radius)
		case gatewayRefHost:
			h, _ := hostByID(snap, ref.host)
			protocol := map[string]uikit.Protocol{"": uikit.ProtocolSSH, "sftp": uikit.ProtocolSFTP, "ftp": uikit.ProtocolFTP}[h.Endpoint.Protocol]
			uikit.ProtocolIcon(c, protocol, uikit.SizeSm)
		case gatewayRefGateway:
			g, _ := gatewayByID(snap, ref.gateway)
			gatewayKindTile(c, t, g.Kind, box, glyph, radius)
		default:
			gatewayTile(c, t, activityIcon, color.NRGBA{}, box, glyph, radius)
		}
		uikit.Text(c, ref.label, uikit.TextProps{}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
		uikit.Text(c, ref.detail, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Shrink(0).SingleLine().PassThrough()
		if navigable {
			shown := float32(0)
			if row.Hovered() || row.FocusVisible() {
				shown = 1
			}
			uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary}).PassThrough().
				Opacity(uikit.Visual(row, "ref-go", shown, t.Motion.Duration.Focus))
		}
	})
}
