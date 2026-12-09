package gatewayview

import (
	"fmt"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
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

func (v *View) gatewayReferences(snap svccatalog.Snapshot, id string) []gatewayRef {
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
	if v.deps.App != nil && v.deps.App.Conn().RefCount(svcconn.RefFilter{GatewayID: id}) > 0 {
		addRuntime(locales.T("messageActiveGatewayConnection"))
	}

	var extra RuntimeRefPresence
	if v.deps.ExtraRuntimeRefs != nil {
		extra = v.deps.ExtraRuntimeRefs(id)
	}
	if extra.Terminal {
		addRuntime(locales.T("messageTerminalTransferOrRecoverableTab"))
	}

	hasFileRef := extra.Files
	if !hasFileRef && v.deps.App != nil {
		for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
			route := task.Session.Endpoint.GatewayRoute
			if route != nil && slices.ContainsFunc(*route, func(h profile.GatewayHop) bool { return h.ID == id }) {
				hasFileRef = true
				break
			}
		}
	}
	if hasFileRef {
		addRuntime(locales.T("messageFileSessionOrTransfer"))
	}
	return refs
}

func (v *View) gatewayLive(id string) bool {
	return len(v.gatewayRuntimeReferences(id)) > 0
}

// liveGatewaySet computes which gateways have active runtime references once per
// frame so rendering N rows avoids O(N) Transfer/Conn lock acquisitions.
func (v *View) liveGatewaySet(snap svccatalog.Snapshot) map[string]bool {
	if len(snap.Gateways) == 0 {
		return nil
	}
	var live map[string]bool
	if v.deps.App != nil {
		live = v.deps.App.Conn().ActiveGatewayIDs()
		for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
			route := task.Session.Endpoint.GatewayRoute
			if route == nil {
				continue
			}
			for _, h := range *route {
				if h.ID != "" {
					live[h.ID] = true
				}
			}
		}
	} else {
		live = make(map[string]bool, len(snap.Gateways))
	}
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

func (v *View) openGatewayReference(snap svccatalog.Snapshot, ref gatewayRef) {
	switch ref.kind {
	case gatewayRefGateway:
		v.selectGateway(ref.gateway)
	case gatewayRefHost:
		h, ok := hostByID(snap, ref.host)
		if !ok {
			return
		}
		target := host.SectionSSH
		scope := svccatalog.ScopeSSH
		if h.Endpoint.Protocol != "" {
			target = host.SectionFiles
			scope = svccatalog.ScopeFiles
		}
		if v.deps.Host != nil {
			v.deps.Host.SwitchSection(target)
		}
		if v.deps.OnEditHost != nil {
			v.deps.OnEditHost(scope, h.ID)
		}
	}
}

func (v *View) gatewayMenu(snap svccatalog.Snapshot, g svccatalog.GatewayRecord) []uikit.MenuEntry {
	return []uikit.MenuEntry{
		{ID: "test", Label: locales.T("messageTestConnection"), Icon: uikit.IconPlay, Disabled: v.gatewayTestRunning(g.ID), OnChoose: func() { v.startGatewayTest(g.ID) }},
		{ID: "edit", Label: locales.T("messageEditGateway"), Icon: uikit.IconEdit, OnChoose: func() { v.startGatewayDraft(g, false) }},
		{ID: "default", Label: locales.T("messageSetAsAppDefaultGateway"), Icon: uikit.IconRoute, Disabled: snap.DefaultGatewayID == g.ID, OnChoose: func() { v.setDefaultGateway(g.ID) }},
		{ID: "before-delete", Separator: true},
		{ID: "delete", Label: locales.T("messageDeleteGateway"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() { v.startGatewayDraft(g, true) }},
	}
}

// Render builds the main Gateways section (default bar, empty state or split
// gateway list and detail pane with route diagram, diagnostics, facts, and
// references).
func (v *View) Render(c *ui.Context) {
	if announce := v.takeAnnouncement(); announce != "" {
		c.Announce(announce)
	}
	env := v.themeEnv()
	t := env.Tokens
	snap := v.syncSnapshot()
	if _, ok := gatewayByID(snap, v.selected); !ok && len(snap.Gateways) > 0 {
		v.selectGateway(snap.Gateways[0].ID)
	}
	live := v.liveGatewaySet(snap)
	ui.Column(c).Key("gateway-page").Fill().Gap(8).Children(func() {
		v.gatewayDefaultBar(c, env, t, snap, live)
		if len(snap.Gateways) == 0 {
			v.gatewayEmptyState(c, env, t)
			return
		}
		ui.Row(c).Key("gateway-workspace").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Gap(8).Children(func() {
			uikit.Card(c, env.CardProps(c, uikit.CardSidebar)).Key("gateway-list").Width(v.listWidth(t)).Shrink(0).Children(func() {
				v.gatewayList(c, env, t, snap, live)
			})
			uikit.Card(c, env.CardProps(c, uikit.CardDefault)).Key("gateway-detail").Grow(1).MinWidth(0).Children(func() {
				v.gatewayDetail(c, env, t, snap)
			})
		})
	})
}

func (v *View) gatewayDefaultBar(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, liveGateways map[string]bool) {
	uikit.Card(c, env.CardProps(c, uikit.CardDefault)).Key("gateway-default-bar").FillWidth().Shrink(0).Padding(10, 16).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			uikit.Icon(c, routeIcon, uikit.IconProps{Tone: uikit.ToneSecondary})
			uikit.Text(c, locales.T("messageDefaultAppGateway"), uikit.TextProps{Style: uikit.TextBodyStrong}).Shrink(0)
			selected, glyph := snap.DefaultGatewayID, t.Size.IconXs
			options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDirect"), Detail: locales.T("messageNoGateway"), Leading: func() {
				gatewayTile(c, t, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, 18, glyph, t.Radius.Chip)
			}}}
			for _, g := range snap.Gateways {
				kind := g.Kind
				options = append(options, uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(kind), Leading: func() {
					gatewayKindTile(c, t, kind, 18, glyph, t.Radius.Chip)
				}})
			}
			input := uikit.Select(c, &selected, options, uikit.SelectProps{
				Motion:   env.Motion(c),
				Label:    locales.T("messageDefaultAppGateway"),
				Disabled: len(snap.Gateways) == 0 || v.isCatalogSaving(),
			}).Width(t.Size.Sider).Shrink(0)
			if input.Changed() {
				v.setDefaultGateway(selected)
			}
			ui.Row(c).MinWidth(0).Shrink(1).Gap(4).AlignItems(ui.Center).Children(func() {
				chain := v.gatewayChain(snap.DefaultGatewayID)
				if len(chain) == 0 {
					uikit.Text(c, locales.T("messageConnectDirectlyFromThisComputer"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).SingleLine()
					return
				}
				uikit.Text(c, locales.T("messageThisComputer"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Shrink(0)
				for _, hop := range chain {
					uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
					uikit.Text(c, hop.Name, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary, Mono: true}).SingleLine().Ellipsis("…").MinWidth(0)
				}
			})
			ui.Spacer(c)
			live := 0
			for _, g := range snap.Gateways {
				if liveGateways[g.ID] {
					live++
				}
			}
			stat := func(label, value string, tone uikit.Tone) {
				ui.Row(c).Key(label).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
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
}

func (v *View) gatewayEmptyState(c *ui.Context, env host.ThemeEnv, t *theme.Theme) {
	uikit.Card(c, env.CardProps(c, uikit.CardDefault)).Key("gateway-empty").Grow(1).FillWidth().Center().Role(ui.RoleStatus).Label(locales.T("messageNoGatewaysYet")).Children(func() {
		ui.Column(c).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
				tile := t.Size.ModalIconTile
				gatewayTile(c, t, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, tile, t.Size.Icon, t.Radius.RailButton)
				gatewayDashes(c, t, 48)
				ui.Box(c).Size(tile+16, tile+16).Radius(t.Radius.Popover).Center().Background(uikit.Color(t.Color.Accent.Subtle)).Children(func() {
					ui.Icon(c, routeIcon).Size(22, 22).TextColor(uikit.Color(t.Color.Accent.Indicator))
				})
				gatewayDashes(c, t, 48)
				gatewayTile(c, t, serverIcon, color.NRGBA{}, tile, t.Size.Icon, t.Radius.RailButton)
			})
			uikit.Text(c, locales.T("messageNoGatewaysYet"), uikit.TextProps{Style: uikit.TextTitle})
			uikit.Text(c, locales.T("messageGatewaysRouteYourConnectionsAddAnSshJumpHostOrSocks5ProxyThen"),
				uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).MaxWidth(t.Size.EmptyMaxWidth).TextAlign(ui.Center)
			ui.Row(c).Gap(10).Margin(14, 0, 0, 0).Children(func() {
				choice := func(kind, title, detail string) {
					button := ui.ButtonBase(c).Key(kind).Width(t.Size.Sider).Padding(14).Gap(10).AlignItems(ui.Start).
						Radius(t.Radius.Card).Label(title).FocusRing(false)
					border, background := t.Color.Border.Control, ui.Transparent
					if button.Hovered() {
						border, background = t.Color.Border.ControlHover, uikit.Color(t.Color.State.Hover)
					}
					button.Border(t.Size.Divider, uikit.Color(border)).Background(background)
					if button.FocusVisible() {
						uikit.Shadow(button, t.Shadow.ControlFocus)
					}
					button.OnClick(func() { v.startGatewayDraft(svccatalog.GatewayRecord{Kind: kind}, false) }).Children(func() {
						gatewayKindTile(c, t, kind, t.Size.Control, t.Size.IconSm, t.Radius.Control)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).PassThrough().Children(func() {
							uikit.Text(c, title, uikit.TextProps{Style: uikit.TextHeadline}).PassThrough()
							uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).PassThrough()
						})
					})
				}
				choice("ssh", locales.T("messageAddSshGateway"), locales.T("messageUseASavedSshHostAsAJumpHostWithOptionalUpstreamGateways"))
				choice("socks5", locales.T("messageAddSocks5Proxy"), locales.T("messageEnterAProxyAddressWithOptionalUsernameAndPasswordAuthentication"))
				choice("wireguard", locales.T("wgAdd"), locales.T("wgDescription"))
			})
		})
	})
}

func (v *View) gatewayList(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, liveGateways map[string]bool) {
	result := uikit.Sider(c, locales.T("gatewaysTitle"), uikit.SiderProps{
		Motion: env.Motion(c), Label: locales.T("messageGatewayList"), AddLabel: locales.T("messageAddGateway"), AddIcon: plusIcon,
		Query: &v.query,
		Search: uikit.SearchProps{
			Label:       locales.T("messageSearchGateways"),
			Placeholder: locales.T("messageSearchGatewaysAndAddresses"),
			Icon:        searchIcon,
			Handle:      &v.search,
			Kbd:         uikit.ShortcutDisplay(v.searchShortcut(snap)),
		},
	}, func() {
		v.gatewayListBody(c, env, t, snap, liveGateways)
	})
	result.Root.Width(v.listWidth(t))
	if result.Add {
		v.startGatewayDraft(svccatalog.GatewayRecord{}, false)
	}
}

func (v *View) gatewayListBody(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, liveGateways map[string]bool) {
	arrowAnimation := displaceAnimation(env, t)
	transition := listTransition(env, t)
	query := strings.ToLower(strings.TrimSpace(v.query))
	titles := map[string]string{
		"ssh":       locales.T("messageSshGateway"),
		"socks5":    locales.T("messageSocks5Proxy"),
		"wireguard": locales.T("wgGateway"),
	}
	scrollViewport(c, "gateway-list-viewport", "gateway-list-scroll", &v.listScroll, locales.T("messageGatewayListScrollbar"), func(content ui.Element) {
		content.Padding(2, 8).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				shown := 0
				for _, kind := range gatewayKinds {
					var items []svccatalog.GatewayRecord
					for _, g := range snap.Gateways {
						if g.Kind == kind && (query == "" || strings.Contains(strings.ToLower(g.Name+" "+gatewayAddress(snap, g)), query)) {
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
						group.Root.Margin(10, 0, 0, 0)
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
				if shown == 0 {
					uikit.EmptyMessage(c, locales.T("messageNoMatchingGateways"), uikit.EmptyCatalogSearch)
				}
			})
		})
	})
}

func (v *View) gatewayRow(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, g svccatalog.GatewayRecord, live bool, transition ui.ElementTransition) {
	selected, address := v.selected == g.ID, gatewayAddress(snap, g)
	row := ui.ButtonBase(c).Key(g.ID).Height(t.Size.CatalogRowHeight).Shrink(0).FillWidth().
		Padding(0, 6, 0, 8).Gap(9).Radius(t.Radius.Control).Role(ui.RoleListItem).
		Label(locales.Named("uikitLabelWithDetail", "label", g.Name, "detail", address)).Selected(selected).FocusRing(false).TextColor(uikit.Color(t.Color.Text.Primary)).
		Transition(transition)
	translucent := env.SurfaceTranslucent(c)
	background := ui.Transparent
	if selected {
		background = uikit.Color(t.Color.State.SelectedAccent)
		if translucent {
			background = uikit.Color(t.Color.Accent.Tint16)
		}
	} else if row.Hovered() {
		background = uikit.Color(t.Color.State.RowHover)
		if translucent {
			background = uikit.Color(t.Color.Glass.RowHover)
		}
	}
	row.Background(row.AnimateColor("row-bg", background, uikit.Tween(t.Motion.Duration.Focus)))
	if row.FocusVisible() {
		uikit.Shadow(row, t.Shadow.ControlFocus)
	}
	if row.Clicked() {
		v.selectGateway(g.ID)
	}
	hops, isDefault := len(v.gatewayChain(g.ID)), snap.DefaultGatewayID == g.ID
	row.Children(func() {
		ui.Box(c).Shrink(0).PassThrough().Children(func() {
			gatewayKindTile(c, t, g.Kind, t.Size.Control, t.Size.IconSm, t.Radius.Control)
			if live {
				if translucent {
					dot := ui.Box(c).Absolute().Right(-2).Bottom(-2).Size(t.Size.Dot, t.Size.Dot).Radius(t.Radius.Pill).
						Background(uikit.Color(t.Color.Success.Default)).PassThrough()
					uikit.Shadow(dot, t.Shadow.DotOnline)
				} else {
					ring := uikit.Color(t.Color.Surface.Card)
					if selected {
						ring = uikit.Color(t.Color.State.SelectedAccent)
					}
					dot := t.Size.Dot + 4
					ui.Box(c).Absolute().Right(-3).Bottom(-3).Size(dot, dot).Radius(t.Radius.Pill).
						Background(uikit.Color(t.Color.Success.Default)).Border(2, ring).PassThrough()
				}
			}
		})
		uikit.SiderRowLabel(c, g.Name, address)
		if isDefault || hops > 1 {
			ui.Column(c).Shrink(0).AlignItems(ui.End).Gap(2).PassThrough().Children(func() {
				if isDefault {
					uikit.Badge(c, locales.T("messageDefault"), uikit.BadgeProps{Tone: uikit.ToneAccent}).PassThrough()
				}
				if hops > 1 {
					ui.Row(c).Gap(3).AlignItems(ui.Center).PassThrough().Children(func() {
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

func (v *View) gatewayDetail(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot) {
	g, ok := gatewayByID(snap, v.selected)
	if !ok {
		return
	}
	refs := v.gatewayReferences(snap, g.ID)
	live := slices.ContainsFunc(refs, func(ref gatewayRef) bool { return ref.kind == gatewayRefRuntime })
	ui.Row(c).Key("gateway-detail-header").FillWidth().Shrink(0).Padding(16, 16, 16, 20).
		Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).Children(func() {
		gatewayKindTile(c, t, g.Kind, t.Size.ModalIconTile, t.Size.Icon, t.Radius.RailButton)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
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
		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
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
			ui.Column(c).FillWidth().Padding(18, 20, 24, 20).Gap(24).Children(func() {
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
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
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

func (v *View) gatewayRoute(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, g svccatalog.GatewayRecord) {
	chain, test, reduced := v.gatewayChain(g.ID), v.gatewayTestHops(g.ID), env.ReducedMotion(c)
	ui.Row(c).Key("gateway-route").FillWidth().Padding(24, 18, 22, 18).
		Radius(t.Radius.Card).Background(uikit.Color(t.Color.Surface.Field)).AlignItems(ui.Center).Children(func() {
		gatewayRouteEnd(c, t, uikit.IconSVG(uikit.IconLaptop), locales.T("messageOrigin"), locales.T("messageThisComputer"), locales.T("messageLocalNetwork"), false)
		for index, hop := range chain {
			label := locales.T("messageDirect")
			if index > 0 {
				label = gatewayLegLabel(chain[index-1].Kind)
			}
			link, mark := test.link(hop.ID)
			gatewayRouteLink(c.Key("link-"+hop.ID), t, label, link, reduced)
			v.gatewayRouteNode(c, env, t, snap, hop, hop.ID == g.ID, mark)
		}
		gatewayRouteLink(c.Key("link-target"), t, gatewayLegLabel(g.Kind), gatewayLinkTarget, reduced)
		gatewayRouteEnd(c, t, serverIcon, locales.T("messageDestination2"), locales.T("messageTargetHost"), locales.T("messageDeterminedByTheHostOrSite"), true)
	})
}

func gatewayRouteEnd(c *ui.Context, t *theme.Theme, icon *ui.SVG, kind, title, detail string, target bool) {
	node := ui.Column(c).Key(kind).Basis(t.Size.Sider/2).Shrink(1).MinWidth(72).
		Padding(10).Gap(2).Radius(t.Radius.Lift).Border(t.Size.Divider, uikit.Color(t.Color.Border.Control))
	if target {
		node.Basis(t.Size.Sider*2/3).Border(t.Size.Divider, uikit.Color(t.Color.Border.ControlHover)).BorderStyle(ui.BorderDashed)
	}
	node.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Margin(0, 0, 6, 0).Children(func() {
			gatewayTile(c, t, icon, color.NRGBA{}, 20, t.Size.IconXs, t.Radius.Chip)
			uikit.Text(c, kind, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary})
		})
		uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…").MinWidth(0)
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

func (v *View) gatewayRouteNode(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, hop svccatalog.GatewayRecord, current bool, mark gatewayLinkState) {
	var node ui.Element
	if current {
		node = uikit.Shadow(ui.Column(c).Key(hop.ID), t.Shadow.ControlFocus)
	} else {
		node = ui.ButtonBase(c).Key(hop.ID).Column().AlignItems(ui.Stretch).Label(locales.T("messageViewGateway") + hop.Name).FocusRing(false)
		border := t.Color.Border.Raised
		if node.Hovered() {
			border = t.Color.Border.ControlHover
		}
		node.Border(t.Size.Divider, node.AnimateColor("border", uikit.Color(border), uikit.Tween(t.Motion.Duration.Focus)))
		if node.FocusVisible() {
			uikit.Shadow(node, t.Shadow.ControlFocus)
		}
		node.OnClick(func() { v.selectGateway(hop.ID) })
	}
	node.Basis(t.Size.Sider * 3 / 4).Shrink(1).MinWidth(96).Padding(10).Gap(2).
		Radius(t.Radius.Lift).Background(uikit.Color(t.Color.Surface.Raised)).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Margin(0, 0, 6, 0).PassThrough().Children(func() {
			gatewayKindTile(c, t, hop.Kind, 20, t.Size.IconXs, t.Radius.Chip)
			uikit.Text(c, gatewayKindLabel(hop.Kind), uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary}).PassThrough()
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
				ui.Box(c).Size(18, 18).Radius(t.Radius.Pill).Background(uikit.Color(fill)).Center().PassThrough().Children(func() {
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
				Top(-t.Size.BadgeSmall / 2).Left(10).PassThrough()
		}
	})
}

func gatewayRouteLink(c *ui.Context, t *theme.Theme, label string, state gatewayLinkState, reduced bool) {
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
	ui.Column(c).Basis(t.Size.Control+16).Grow(1).Shrink(1).MinWidth(max(t.Size.ControlLg+10, labelWidth+12)).
		Padding(0, 6).Gap(2).AlignItems(ui.Center).PassThrough().Children(func() {
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextCaption2, Tone: tone}).SingleLine().PassThrough()
		arrow := ui.Box(c).FillWidth().Height(10).PassThrough()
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
				for x := r.X; x < end; x += 8 {
					x1 := min(end, x+4)
					if x1 > x {
						p.Fill(ui.Rect{X: x, Y: y - stroke/2, W: x1 - x, H: stroke}, strokeColor, 0)
					}
				}
			case gatewayLinkFlow:
				const period = 450 * time.Millisecond
				const dash, gap = float32(6), float32(4)
				const cycle = dash + gap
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
				const tip = float32(4)
				head.end, head.y = end, y
				head.path.Reset().MoveTo(end-tip, y-tip).LineTo(end, y).LineTo(end-tip, y+tip)
			}
			p.StrokePath(&head.path, stroke, strokeColor)
		})
	})
}

func (v *View) gatewayTestStrip(c *ui.Context, env host.ThemeEnv, t *theme.Theme, g svccatalog.GatewayRecord) {
	strip := func(background color.NRGBA, label string) ui.Element {
		return ui.Row(c).Key("gateway-test-strip").FillWidth().Margin(10, 0, 0, 0).Padding(9, 12).
			Gap(8).Radius(t.Radius.RailButton).Background(uikit.Color(background)).AlignItems(ui.Center).Role(ui.RoleStatus).Label(label)
	}
	retry := func() {
		uikit.Button(c, locales.T("messageTestAgain"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Icon: uikit.IconRefresh}).
			Shrink(0).OnClick(func() { v.startGatewayTest(g.ID) })
	}
	chain := v.gatewayChain(g.ID)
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
		ui.Row(c).Key("gateway-test-hint").FillWidth().Margin(10, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
			uikit.Icon(c, infoIcon, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
			uikit.Text(c, locales.Named("gatewayTestHint", "via", via, "kind", g.Kind), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0)
		})
		return
	}
	if result.Err == nil {
		strip(t.Color.Success.Subtle, result.Summary.String()).Children(func() {
			uikit.Icon(c, sessionCheckIcon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSuccess})
			uikit.Text(c, result.Summary.String(), uikit.TextProps{Style: uikit.TextBodyStrong, Tone: uikit.ToneSuccess}).Shrink(0)
			uikit.Text(c, result.Detail.String(), uikit.TextProps{Style: uikit.TextSmall}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			retry()
		})
		return
	}
	summary := result.Summary.String()
	if test.failed >= 0 && test.failed < len(test.route) {
		summary = locales.Named("gatewayFailureAtHop", "name", test.route[test.failed].Name, "reason", summary)
	}
	strip(t.Color.Danger.Subtle, summary).AlignItems(ui.Start).Children(func() {
		uikit.Icon(c, sessionAlertIcon, uikit.IconProps{Size: uikit.SizeSm}).TextColor(uikit.Color(t.Color.Danger.Default)).Margin(2, 0, 0, 0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: uikit.ToneDanger})
			uikit.Text(c, result.Detail.String(), uikit.TextProps{Style: uikit.TextFootnote, Mono: true}).Selectable()
		})
		retry()
	})
}

func (v *View) gatewayFacts(c *ui.Context, t *theme.Theme, snap svccatalog.Snapshot, g svccatalog.GatewayRecord) {
	type fact struct {
		label, value string
		mono         bool
		render       func()
	}
	tile, glyph := float32(18), t.Size.IconXs
	chip := func(key string, leading func(), label string, open func()) func() {
		return func() {
			button := ui.ButtonBase(c).Key(key).Height(t.Size.ControlSm).Padding(0, 6, 0, 3).Gap(6).
				Radius(t.Radius.ControlSm).AlignItems(ui.Center).Label(label).FocusRing(false)
			bg := t.Color.Surface.Control
			if button.Hovered() {
				bg = t.Color.Surface.ControlStrong
			}
			button.Background(button.AnimateColor("chip-bg", uikit.Color(bg), uikit.Tween(t.Motion.Duration.Focus)))
			if button.FocusVisible() {
				uikit.Shadow(button, t.Shadow.ControlFocus)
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
		ui.Row(c).Key(start).FillWidth().Gap(24).Children(func() {
			for _, item := range facts[start:min(start+2, len(facts))] {
				ui.Row(c).Key(item.label).Grow(1).Basis(0).MinWidth(0).MinHeight(t.Size.ControlLg+6).
					Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Subtle)).Children(func() {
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
	ui.Row(c).Key("note").FillWidth().Margin(12, 0, 0, 0).Gap(6).AlignItems(ui.Start).Children(func() {
		uikit.Icon(c, infoIcon, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary}).Margin(2, 0, 0, 0)
		uikit.Text(c, note, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0)
		if editHost != nil {
			uikit.Button(c, locales.T("messageEditHost"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Shrink(0).OnClick(editHost)
		}
	})
}

func (v *View) gatewayReferenceGroups(c *ui.Context, t *theme.Theme, snap svccatalog.Snapshot, refs []gatewayRef) {
	if len(refs) == 0 {
		ui.Row(c).FillWidth().Padding(12, 14).Gap(8).AlignItems(ui.Center).Radius(t.Radius.Lift).
			Border(t.Size.Divider, uikit.Color(t.Color.Border.Subtle)).Children(func() {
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
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
		for column := range 2 {
			ui.Column(c).Key(column).Grow(1).Basis(0).MinWidth(0).Gap(10).Children(func() {
				for index := column; index < len(groups); index += 2 {
					group := groups[index]
					ui.Column(c).Key(group[0].kind).FillWidth().Padding(6).Radius(t.Radius.Lift).
						Border(t.Size.Divider, uikit.Color(t.Color.Border.Subtle)).Children(func() {
						ui.Row(c).Padding(4, 6, 6, 6).Gap(6).AlignItems(ui.Center).Children(func() {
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

func (v *View) gatewayReferenceRow(c *ui.Context, t *theme.Theme, snap svccatalog.Snapshot, ref gatewayRef, interactive bool) {
	navigable := interactive && (ref.kind == gatewayRefHost || ref.kind == gatewayRefGateway)
	var row ui.Element
	if navigable {
		label := locales.T("messageEdit2") + ref.label
		if ref.kind == gatewayRefGateway {
			label = locales.T("messageViewGateway") + ref.label
		}
		row = ui.ButtonBase(c).Label(label).FocusRing(false)
		bg := ui.Transparent
		if row.Hovered() {
			bg = uikit.Color(t.Color.State.Hover)
		}
		row.Background(row.AnimateColor("ref-bg", bg, uikit.Tween(t.Motion.Duration.Focus)))
		if row.FocusVisible() {
			uikit.Shadow(row, t.Shadow.ControlFocus)
		}
		row.OnClick(func() { v.openGatewayReference(snap, ref) })
	} else {
		row = ui.Row(c).Label(ref.label)
	}
	row.FillWidth().Height(t.Size.ControlLg+2).Padding(0, 6).Gap(8).Radius(t.Radius.ControlSm).
		AlignItems(ui.Center).Description(ref.detail).Children(func() {
		box, glyph, radius := t.Size.ControlSm, t.Size.IconXs, t.Radius.ControlSm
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
