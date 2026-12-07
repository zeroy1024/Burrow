package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
	"github.com/zeroy1024/Burrow/internal/wggateway"
)

var gatewayKinds = []string{"ssh", "socks5", "wireguard"}

type wireguardDraft struct {
	addresses, allowed, dns    string
	mtu, keepalive, listenPort string
	private, psk               string
	removePSK, importing       bool
}

func newWireguardDraft(config wggateway.Config) wireguardDraft {
	return wireguardDraft{
		addresses: strings.Join(config.Addresses, ", "), allowed: strings.Join(config.AllowedIPs, ", "),
		dns: strings.Join(config.DNS, ", "), mtu: strconv.Itoa(config.MTU),
		keepalive: strconv.Itoa(config.Keepalive), listenPort: strconv.Itoa(config.ListenPort),
	}
}

type gatewayDraft struct {
	initial                        [19]string
	wg                             wireguardDraft
	editing                        bool
	value                          gatewayConfig
	port, password                 string
	errorText                      locales.Text
	auth                           int // 0 无认证，1 用户名密码（SOCKS5）
	passwordChanged, clearPassword bool
	deleting                       bool
	scroll                         ui.ScrollState
	modal                          uikit.ModalController
}

func (d *gatewayDraft) inputValues() [19]string {
	values := [19]string{d.value.Name, d.value.Kind, "", d.value.SSHProfileID, "", "", d.port, strconv.Itoa(d.auth)}
	if d.value.Kind == "socks5" {
		values[2] = d.value.UpstreamID
	}
	if d.value.SOCKS != nil {
		values[4] = d.value.SOCKS.Address
		if d.auth == 1 {
			values[5] = d.value.SOCKS.Username
		}
	}
	if d.value.WG != nil {
		values[8], values[9] = d.value.WG.Endpoint, d.value.WG.PublicKey
		values[10], values[11], values[12] = d.wg.addresses, d.wg.allowed, d.wg.dns
		values[13], values[14], values[15] = d.wg.mtu, d.wg.keepalive, d.wg.listenPort
		values[16], values[17], values[18] = d.wg.private, d.wg.psk, strconv.FormatBool(d.wg.removePSK)
	}
	return values
}

func (d *gatewayDraft) wireguardClientPublicKey() string {
	if d.wg.private == "" {
		if d.value.WG.CredentialRevision != "" {
			return d.value.WG.ClientPublicKey
		}
		return ""
	}
	public, err := wggateway.PublicKey(strings.TrimSpace(d.wg.private))
	if err != nil {
		return ""
	}
	return public
}

// Test results live only for this run of the app; saving any gateway drops
// them, since downstream routes include it.
type gatewayUIState struct {
	selected     string
	collapsed    map[string]bool
	listScroll   ui.ScrollState
	scroll       ui.ScrollState
	open         bool
	draft        *gatewayDraft
	testGateway  string
	testCancel   context.CancelFunc
	testResults  <-chan connectionTestResult
	testProgress *gatewayTestProgress
	results      map[string]gatewayTestRecord
}

type gatewayTestRecord struct {
	result         connectionTestResult
	route          []gatewayHop
	proven, failed int
}

type gatewayTestView struct {
	route                      []gatewayHop
	proven, connecting, failed int
}

func (v gatewayTestView) link(id string) (link, mark gatewayLinkState) {
	index := slices.IndexFunc(v.route, func(hop gatewayHop) bool { return hop.ID == id })
	switch {
	case index < 0:
	case index < v.proven:
		return gatewayLinkOK, gatewayLinkOK
	case index <= v.connecting:
		if index == v.connecting {
			return gatewayLinkFlow, gatewayLinkFlow
		}
		return gatewayLinkFlow, gatewayLinkIdle
	case index == v.failed:
		return gatewayLinkFail, gatewayLinkFail
	}
	return gatewayLinkIdle, gatewayLinkIdle
}

type gatewayRefKind uint8

const (
	gatewayRefDefault gatewayRefKind = iota
	gatewayRefHost
	gatewayRefGateway
	gatewayRefRuntime
)

func gatewayRefGroups() []string {
	return []string{locales.T("messageAppSettings"), locales.T("messageHostsAndSites"), locales.T("messageDownstreamGateways"), locales.T("messageRunning")}
}

type gatewayRef struct {
	kind          gatewayRefKind
	label, detail string
	host          hostID
	gateway       string
}

func (a *app) hostGatewayOptions(d *hostDraft) []uikit.Option[string] {
	options := []uikit.Option[string]{{Value: "", Label: locales.T("messageUseAppDefault")}, {Value: directGateway, Label: locales.T("messageDirect")}}
	catalog := a.gatewayCatalog()
	for _, g := range a.gateways {
		option := uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(g.Kind)}
		if d.editing {
			if h, ok := a.hostByID(d.id); ok {
				var loop *gatewayLoop
				if _, err := catalog.hostRoute(h.session.ID, g.ID, nil); errors.As(err, &loop) {
					option.Detail, option.Disabled = locales.T("messageRoutesThroughThisHost"), true
				}
			}
		}
		options = append(options, option)
	}
	return options
}

func (a *app) gatewayName(id string) string {
	if id == "" || id == directGateway {
		return locales.T("messageDirect")
	}
	if g, ok := a.gatewayByID(id); ok {
		return g.Name
	}
	return locales.T("messageTheGatewayNoLongerExists")
}

func (a *app) gatewayByID(id string) (gatewayConfig, bool) {
	if i := slices.IndexFunc(a.gateways, func(g gatewayConfig) bool { return g.ID == id }); i >= 0 {
		return a.gateways[i], true
	}
	return gatewayConfig{}, false
}

func (a *app) gatewayChain(id string) []gatewayConfig {
	if id == "" {
		return nil
	}
	chain, _ := a.gatewayCatalog().chain(id)
	return chain
}

func (r gatewayCatalog) chain(id string) ([]gatewayConfig, error) {
	ids, err := r.gatewayRoute(id, nil)
	chain := make([]gatewayConfig, 0, len(ids))
	for _, hop := range ids {
		g, _ := r.gateway(hop)
		chain = append(chain, g)
	}
	return chain, err
}

func (a *app) gatewayHost(g gatewayConfig) (host, hostID, bool) {
	id := hostID(g.SSHProfileID)
	if h, ok := a.hostByID(id); ok && h.protocol == "" {
		return h, id, true
	}
	return host{}, "", false
}

func (a *app) gatewayEndpoint(g gatewayConfig) string {
	switch g.Kind {
	case "wireguard":
		return g.WG.Endpoint
	case "ssh":
		if h, _, ok := a.gatewayHost(g); ok {
			return h.address + ":" + strconv.Itoa(h.port)
		}
		return ""
	default:
		return g.SOCKS.Address + ":" + strconv.Itoa(g.SOCKS.Port)
	}
}

func (a *app) gatewayAddress(g gatewayConfig) string {
	if g.Kind == "ssh" {
		if h, _, ok := a.gatewayHost(g); ok {
			return h.user + "@" + h.address + ":" + strconv.Itoa(h.port)
		}
	}
	return a.gatewayEndpoint(g)
}

func gatewayKindLabel(kind string) string {
	switch kind {
	case "wireguard":
		return "WireGuard"
	case "ssh":
		return "SSH"
	default:
		return "SOCKS5"
	}
}

func gatewayLegLabel(kind string) string {
	switch kind {
	case "ssh":
		return locales.T("messageSshTunnel")
	case "wireguard":
		return "WireGuard"
	default:
		return locales.T("messageViaProxy")
	}
}

func gatewayKindLook(kind string) (*ui.SVG, color.NRGBA) {
	choices := theme.Current().Color.AccentChoices
	switch kind {
	case "wireguard":
		return routeIcon, choices.Purple
	case "ssh":
		return terminalIcon, choices.Blue
	default:
		return globeIcon, choices.Purple
	}
}

func gatewayTile(c *ui.Context, icon *ui.SVG, brand color.NRGBA, box, glyph, radius float32) ui.Element {
	t := theme.Current()
	background, ink := t.Color.Surface.Control, t.Color.Icon.Default
	if brand.A != 0 {
		background, ink = t.OSLogoBg(brand), uikit.OSLogoInk(brand)
	}
	return ui.Box(c).Size(box, box).Shrink(0).Radius(radius).Background(uikit.Color(background)).Center().PassThrough().Children(func() {
		ui.Icon(c, icon).Size(glyph, glyph).TextColor(uikit.Color(ink)).PassThrough()
	})
}

func gatewayKindTile(c *ui.Context, kind string, box, glyph, radius float32) ui.Element {
	icon, brand := gatewayKindLook(kind)
	return gatewayTile(c, icon, brand, box, glyph, radius)
}

func gatewayDashes(c *ui.Context, width float32) ui.Element {
	t := theme.Current()
	return ui.Box(c).Width(width).Height(8).Shrink(0).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
		var line ui.Path
		line.MoveTo(r.X, r.Y+r.H/2).LineTo(r.X+r.W, r.Y+r.H/2).Dash(0, 4, 4)
		p.StrokePath(&line, t.Size.FocusRing, uikit.Color(t.Color.Border.ControlHover))
	})
}

func hostKindLabel(h host) string {
	if h.protocol == "" {
		return locales.T("messageSshHost")
	}
	return strings.ToUpper(h.protocol) + locales.T("messageSite")
}

func (a *app) gatewayFollowers() int {
	count := 0
	for _, h := range a.hosts {
		if h.session.Gateway == "" {
			count++
		}
	}
	return count
}

func (a *app) gatewayReferences(id string) []gatewayRef {
	var refs []gatewayRef
	if a.defaultGateway == id {
		refs = append(refs, gatewayRef{kind: gatewayRefDefault, label: locales.T("messageDefaultAppGateway"), detail: locales.Named("gatewayDefaultFollowers", "count", a.gatewayFollowers())})
	}
	for _, h := range a.hosts {
		if h.session.Gateway == id {
			refs = append(refs, gatewayRef{kind: gatewayRefHost, label: h.name, detail: hostKindLabel(h), host: hostID(h.session.ID)})
		}
	}
	for _, g := range a.gateways {
		if g.UpstreamID == id {
			refs = append(refs, gatewayRef{kind: gatewayRefGateway, label: g.Name, detail: locales.T("messageUsesThisGatewayUpstream"), gateway: g.ID})
		}
	}
	return append(refs, a.gatewayRuntimeReferences(id)...)
}

func (a *app) gatewayRuntimeReferences(id string) []gatewayRef {
	var refs []gatewayRef
	runtime := func(label string) {
		refs = append(refs, gatewayRef{kind: gatewayRefRuntime, label: label, detail: locales.T("messageReleasedWhenClosed")})
	}
	if a.gatewayPool.inUse(id) {
		runtime(locales.T("messageActiveGatewayConnection"))
	}
	for _, group := range a.runtimeSSHGroups() {
		if slices.ContainsFunc(group.plan.route, func(h gatewayHop) bool { return h.ID == id }) {
			runtime(locales.T("messageTerminalTransferOrRecoverableTab"))
			break
		}
	}
	files := slices.Clone(a.fileSessions)
	for _, closed := range a.closedTabs {
		if closed.section == sectionFiles {
			files = append(files, closed.file)
		}
	}
	for _, task := range a.transfers.Tasks {
		files = append(files, task.Session)
	}
	if a.mcpBackend != nil {
		for _, session := range a.mcpBackend.sessions {
			if session.connection != nil && (session.connection.transport.Connection() != nil || session.connection.transport.Connecting()) {
				files = append(files, session)
			}
		}
	}
	for _, session := range files {
		if route := session.endpoint.session.GatewayRoute; route != nil && slices.ContainsFunc(*route, func(h gatewayHop) bool { return h.ID == id }) {
			runtime(locales.T("messageFileSessionOrTransfer"))
			break
		}
	}
	return refs
}

func (a *app) gatewayLive(id string) bool { return len(a.gatewayRuntimeReferences(id)) > 0 }

func (a *app) setDefaultGateway(id string) {
	a.commitCatalogMoveAsync(
		func() { a.defaultGateway = id },
		func(err error) { a.persistenceNotice(locales.Fn("messageUnableToSaveDefaultGateway"), err) },
	)
}

func (a *app) selectGateway(id string) {
	if a.gatewayUI.selected != id {
		a.gatewayUI.selected, a.gatewayUI.scroll = id, ui.ScrollState{}
	}
}

func (a *app) openGatewayReference(ref gatewayRef) {
	switch ref.kind {
	case gatewayRefGateway:
		a.selectGateway(ref.gateway)
	case gatewayRefHost:
		h, ok := a.hostByID(ref.host)
		if !ok {
			return
		}
		target := sectionSSH
		if h.protocol != "" {
			target = sectionFiles
		}
		a.switchSection(target)
		a.startEditHostDraft(ref.host)
	}
}

func (a *app) startGatewayDraft(g gatewayConfig, deleting bool) {
	if g.ID == "" {
		kind := g.Kind
		if kind == "" {
			kind = "ssh"
		}
		g = gatewayConfig{ID: newSessionID(), Kind: kind}
	}
	port, auth := "1080", 0
	if g.SOCKS != nil {
		cp := *g.SOCKS
		g.SOCKS = &cp
		port = strconv.Itoa(cp.Port)
		if cp.Username != "" {
			auth = 1
		}
	}
	draft := &gatewayDraft{value: g, port: port, auth: auth, deleting: deleting}
	if g.WG != nil {
		cfg := cloneWGConfig(*g.WG)
		draft.value.WG, draft.wg = &cfg, newWireguardDraft(cfg)
	} else if g.Kind == "wireguard" {
		draft.value.WG = &wggateway.Config{MTU: 1420}
		draft.wg = newWireguardDraft(*draft.value.WG)
	}
	draft.initial = draft.inputValues()
	draft.editing = slices.ContainsFunc(a.gateways, func(v gatewayConfig) bool { return v.ID == g.ID })
	a.gatewayUI.draft, a.gatewayUI.open = draft, true
}

func (a *app) gatewayMenu(g gatewayConfig) []uikit.MenuEntry {
	return []uikit.MenuEntry{
		{ID: "test", Label: locales.T("messageTestConnection"), Icon: uikit.IconPlay, Disabled: a.gatewayTestRunning(g.ID), OnChoose: func() { a.startGatewayTest(g.ID) }},
		{ID: "edit", Label: locales.T("messageEditGateway"), Icon: uikit.IconEdit, OnChoose: func() { a.startGatewayDraft(g, false) }},
		{ID: "default", Label: locales.T("messageSetAsAppDefaultGateway"), Icon: uikit.IconRoute, Disabled: a.defaultGateway == g.ID, OnChoose: func() { a.setDefaultGateway(g.ID) }},
		{ID: "before-delete", Separator: true},
		{ID: "delete", Label: locales.T("messageDeleteGateway"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() { a.startGatewayDraft(g, true) }},
	}
}

// ---------- 页面 ----------

func (a *app) gatewayPage(c *ui.Context) {
	a.collectGatewayTest(c)
	if _, ok := a.gatewayByID(a.gatewayUI.selected); !ok && len(a.gateways) > 0 {
		a.selectGateway(a.gateways[0].ID)
	}
	ui.Column(c).Key("gateway-page").Fill().Gap(8).Children(func() {
		a.gatewayDefaultBar(c)
		if len(a.gateways) == 0 {
			a.gatewayEmptyState(c)
			return
		}
		ui.Row(c).Key("gateway-workspace").Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Gap(8).Children(func() {
			uikit.Card(c, a.cardProps(c, uikit.CardSidebar)).Key("gateway-list").Width(a.page().sidebarWidth).Shrink(0).Children(func() { a.gatewayList(c) })
			uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("gateway-detail").Grow(1).MinWidth(0).Children(func() { a.gatewayDetail(c) })
		})
	})
}

func (a *app) gatewayDefaultBar(c *ui.Context) {
	t := theme.Current()
	uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("gateway-default-bar").FillWidth().Shrink(0).Padding(10, 16).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			uikit.Icon(c, routeIcon, uikit.IconProps{Tone: uikit.ToneSecondary})
			uikit.Text(c, locales.T("messageDefaultAppGateway"), uikit.TextProps{Style: uikit.TextBodyStrong}).Shrink(0)
			selected, glyph := a.defaultGateway, t.Size.IconXs
			options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDirect"), Detail: locales.T("messageNoGateway"), Leading: func() {
				gatewayTile(c, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, 18, glyph, t.Radius.Chip)
			}}}
			for _, g := range a.gateways {
				options = append(options, uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(g.Kind), Leading: func() {
					gatewayKindTile(c, g.Kind, 18, glyph, t.Radius.Chip)
				}})
			}
			input := uikit.Select(c, &selected, options, uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageDefaultAppGateway"), Disabled: len(a.gateways) == 0}).
				Width(t.Size.Sider).Shrink(0)
			if input.Changed() {
				a.setDefaultGateway(selected)
			}
			ui.Row(c).MinWidth(0).Shrink(1).Gap(4).AlignItems(ui.Center).Children(func() {
				chain := a.gatewayChain(a.defaultGateway)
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
			for _, g := range a.gateways {
				if a.gatewayLive(g.ID) {
					live++
				}
			}
			stat := func(label, value string, tone uikit.Tone) {
				ui.Row(c).Key(label).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					uikit.Text(c, label, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
					uikit.Text(c, value, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: tone}).FontFeatures("tnum")
				})
			}
			stat(locales.T("messageUseDefault"), strconv.Itoa(a.gatewayFollowers()), uikit.ToneNeutral)
			stat(locales.T("gatewaysTitle"), strconv.Itoa(len(a.gateways)), uikit.ToneNeutral)
			liveTone := uikit.ToneNeutral
			if live > 0 {
				liveTone = uikit.ToneSuccess
			}
			stat(locales.T("messageInUse"), strconv.Itoa(live), liveTone)
		})
	})
}

func (a *app) gatewayEmptyState(c *ui.Context) {
	t := theme.Current()
	uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("gateway-empty").Grow(1).FillWidth().Center().Role(ui.RoleStatus).Label(locales.T("messageNoGatewaysYet")).Children(func() {
		ui.Column(c).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
				tile := t.Size.ModalIconTile
				gatewayTile(c, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, tile, t.Size.Icon, t.Radius.RailButton)
				gatewayDashes(c, 48)
				ui.Box(c).Size(tile+16, tile+16).Radius(t.Radius.Popover).Center().Background(uikit.Color(t.Color.Accent.Subtle)).Children(func() {
					ui.Icon(c, routeIcon).Size(22, 22).TextColor(uikit.Color(t.Color.Accent.Indicator))
				})
				gatewayDashes(c, 48)
				gatewayTile(c, serverIcon, color.NRGBA{}, tile, t.Size.Icon, t.Radius.RailButton)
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
					button.OnClick(func() { a.startGatewayDraft(gatewayConfig{Kind: kind}, false) }).Children(func() {
						gatewayKindTile(c, kind, t.Size.Control, t.Size.IconSm, t.Radius.Control)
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

// ---------- 列表 ----------

func (a *app) gatewayList(c *ui.Context) {
	page := a.page()
	result := uikit.Sider(c, locales.T("gatewaysTitle"), uikit.SiderProps{
		Motion: a.motion(c), Label: locales.T("messageGatewayList"), AddLabel: locales.T("messageAddGateway"), AddIcon: plusIcon,
		Query: &page.query,
		Search: uikit.SearchProps{Label: locales.T("messageSearchGateways"), Placeholder: locales.T("messageSearchGatewaysAndAddresses"), Icon: searchIcon,
			Handle: &page.search, Kbd: shortcutDisplay(a.shortcutBinding("host.search"))},
	}, func() { a.gatewayListBody(c) })
	result.Root.Width(page.sidebarWidth)
	if result.Add {
		a.startGatewayDraft(gatewayConfig{}, false)
	}
}

func (a *app) gatewayListBody(c *ui.Context) {
	state := &a.gatewayUI
	arrowAnimation := a.catalogDisplaceAnimation()
	query := strings.ToLower(strings.TrimSpace(a.page().query))
	titles := map[string]string{"ssh": locales.T("messageSshGateway"), "socks5": locales.T("messageSocks5Proxy"), "wireguard": locales.T("wgGateway")}
	scrollViewport(c, "gateway-list-viewport", "gateway-list-scroll", &state.listScroll, locales.T("messageGatewayListScrollbar"), func(content ui.Element) {
		content.Padding(2, 8).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				shown := 0
				for _, kind := range gatewayKinds {
					var items []gatewayConfig
					for _, g := range a.gateways {
						if g.Kind == kind && (query == "" || strings.Contains(strings.ToLower(g.Name+" "+a.gatewayAddress(g)), query)) {
							items = append(items, g)
						}
					}
					if len(items) == 0 {
						continue
					}
					open := query != "" || !state.collapsed[kind]
					group := uikit.SiderGroup(c, uikit.SiderGroupProps{
						Key: "gateway-group-" + kind, Title: titles[kind], Count: len(items), Open: &open, Chevron: chevronIcon,
						Motion: a.motion(c), ArrowAnimation: &arrowAnimation, DeferPresentation: true,
					})
					group.Root.Transition(a.catalogTransition(catalogGroupDrag))
					if shown > 0 {
						group.Root.Margin(10, 0, 0, 0)
					}
					group.Present(c, uikit.SiderGroupPresentation{DisableToggle: query != ""})
					if group.Toggled {
						if state.collapsed == nil {
							state.collapsed = map[string]bool{}
						}
						state.collapsed[kind] = !open
					}
					if open {
						for _, g := range items {
							a.gatewayRow(c, g)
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

func (a *app) gatewayRow(c *ui.Context, g gatewayConfig) {
	t := theme.Current()
	selected, address := a.gatewayUI.selected == g.ID, a.gatewayAddress(g)
	row := ui.ButtonBase(c).Key(g.ID).Height(t.Size.CatalogRowHeight).Shrink(0).FillWidth().
		Padding(0, 6, 0, 8).Gap(9).Radius(t.Radius.Control).Role(ui.RoleListItem).
		Label(locales.Named("uikitLabelWithDetail", "label", g.Name, "detail", address)).Selected(selected).FocusRing(false).TextColor(uikit.Color(t.Color.Text.Primary)).
		Transition(a.catalogTransition(catalogHostDrag))
	translucent := a.surfaceTranslucent(c)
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
		a.selectGateway(g.ID)
	}
	hops, isDefault := len(a.gatewayChain(g.ID)), a.defaultGateway == g.ID
	row.Children(func() {
		ui.Box(c).Shrink(0).PassThrough().Children(func() {
			gatewayKindTile(c, g.Kind, t.Size.Control, t.Size.IconSm, t.Radius.Control)
			if a.gatewayLive(g.ID) {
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
		uikit.RowMenuOn(c, row, more, a.gatewayMenu(g), a.motion(c))
	})
}

// ---------- 详情 ----------

func (a *app) gatewayDetail(c *ui.Context) {
	t := theme.Current()
	state := &a.gatewayUI
	g, _ := a.gatewayByID(state.selected)
	refs := a.gatewayReferences(g.ID)
	live := slices.ContainsFunc(refs, func(ref gatewayRef) bool { return ref.kind == gatewayRefRuntime })
	ui.Row(c).Key("gateway-detail-header").FillWidth().Shrink(0).Padding(16, 16, 16, 20).
		Gap(12).AlignItems(ui.Center).BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).Children(func() {
		gatewayKindTile(c, g.Kind, t.Size.ModalIconTile, t.Size.Icon, t.Radius.RailButton)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, g.Name, uikit.TextProps{Style: uikit.TextTitle}).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				uikit.Badge(c, gatewayKindLabel(g.Kind), uikit.BadgeProps{})
				if a.defaultGateway == g.ID {
					uikit.Badge(c, locales.T("messageDefaultGateway"), uikit.BadgeProps{Tone: uikit.ToneAccent})
				}
				if live {
					uikit.Badge(c, locales.T("messageInUse"), uikit.BadgeProps{Tone: uikit.ToneSuccess, Dot: true})
				}
			})
			uikit.Text(c, a.gatewayAddress(g), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary, Mono: true}).
				SingleLine().Ellipsis("…").Selectable()
		})
		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			uikit.Button(c, locales.T("messageTestConnection"), uikit.ButtonProps{Icon: uikit.IconPlay, Disabled: a.gatewayTestRunning(g.ID)}).
				OnClick(func() { a.startGatewayTest(g.ID) })
			uikit.Button(c, locales.T("messageEdit"), uikit.ButtonProps{Icon: uikit.IconEdit}).
				OnClick(func() { a.startGatewayDraft(g, false) })
			more := uikit.IconButton(c, moreIcon, uikit.IconButtonProps{Key: "gateway-more", Label: locales.T("messageMoreGatewayActions"), Variant: uikit.IconFilled})
			uikit.MenuOn(c, more, a.gatewayMenu(g), a.motion(c))
		})
	})
	scrollViewport(c, "gateway-detail-viewport", "gateway-detail-scroll", &state.scroll, locales.T("messageGatewayDetailsScrollbar"), func(content ui.Element) {
		content.Children(func() {
			ui.Column(c).FillWidth().Padding(18, 20, 24, 20).Gap(24).Children(func() {
				ui.Column(c).Key("route").FillWidth().Children(func() {
					gatewaySectionTitle(c, locales.T("messageConnectionRoute"), locales.T("messageOutboundRouteForTerminalFileTransferAndMcpConnectionsUsingThisGateway"), nil)
					a.gatewayRoute(c, g)
					a.gatewayTestStrip(c, g)
				})
				ui.Column(c).Key("facts").FillWidth().Children(func() {
					gatewaySectionTitle(c, locales.T("messageConfiguration"), "", nil)
					a.gatewayFacts(c, g)
				})
				ui.Column(c).Key("references").FillWidth().Children(func() {
					note := ""
					if len(refs) > 0 {
						note = locales.T("messageRemoveAllReferencesBeforeDeletingThisGateway")
					}
					gatewaySectionTitle(c, locales.T("messageReferences"), note, func() { uikit.Count(c, len(refs), uikit.CountProps{}) })
					a.gatewayReferenceGroups(c, refs)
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

func (a *app) gatewayRoute(c *ui.Context, g gatewayConfig) {
	t := theme.Current()
	chain, test, reduced := a.gatewayChain(g.ID), a.gatewayTestHops(g.ID), a.reduceMotion(c)
	ui.Row(c).Key("gateway-route").FillWidth().Padding(24, 18, 22, 18).
		Radius(t.Radius.Card).Background(uikit.Color(t.Color.Surface.Field)).AlignItems(ui.Center).Children(func() {
		gatewayRouteEnd(c, uikit.IconSVG(uikit.IconLaptop), locales.T("messageOrigin"), locales.T("messageThisComputer"), locales.T("messageLocalNetwork"), false)
		for index, hop := range chain {
			label := locales.T("messageDirect")
			if index > 0 {
				label = gatewayLegLabel(chain[index-1].Kind)
			}
			link, mark := test.link(hop.ID)
			gatewayRouteLink(c.Key("link-"+hop.ID), label, link, reduced)
			a.gatewayRouteNode(c, hop, hop.ID == g.ID, mark)
		}
		gatewayRouteLink(c.Key("link-target"), gatewayLegLabel(g.Kind), gatewayLinkTarget, reduced)
		gatewayRouteEnd(c, serverIcon, locales.T("messageDestination2"), locales.T("messageTargetHost"), locales.T("messageDeterminedByTheHostOrSite"), true)
	})
}

func gatewayRouteEnd(c *ui.Context, icon *ui.SVG, kind, title, detail string, target bool) {
	t := theme.Current()
	node := ui.Column(c).Key(kind).Basis(t.Size.Sider/2).Shrink(1).MinWidth(72).
		Padding(10).Gap(2).Radius(t.Radius.Lift).Border(t.Size.Divider, uikit.Color(t.Color.Border.Control))
	if target {
		node.Basis(t.Size.Sider*2/3).Border(t.Size.Divider, uikit.Color(t.Color.Border.ControlHover)).BorderStyle(ui.BorderDashed)
	}
	node.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Margin(0, 0, 6, 0).Children(func() {
			gatewayTile(c, icon, color.NRGBA{}, 20, t.Size.IconXs, t.Radius.Chip)
			uikit.Text(c, kind, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary})
		})
		uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…").MinWidth(0)
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

func (a *app) gatewayRouteNode(c *ui.Context, hop gatewayConfig, current bool, mark gatewayLinkState) {
	t := theme.Current()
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
		node.OnClick(func() { a.selectGateway(hop.ID) })
	}
	node.Basis(t.Size.Sider * 3 / 4).Shrink(1).MinWidth(96).Padding(10).Gap(2).
		Radius(t.Radius.Lift).Background(uikit.Color(t.Color.Surface.Raised)).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Margin(0, 0, 6, 0).PassThrough().Children(func() {
			gatewayKindTile(c, hop.Kind, 20, t.Size.IconXs, t.Radius.Chip)
			uikit.Text(c, gatewayKindLabel(hop.Kind), uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary}).PassThrough()
			ui.Spacer(c).PassThrough()
			switch mark {
			case gatewayLinkFlow:
				uikit.Spinner(c, uikit.SpinnerProps{Size: uikit.SizeXs, Tone: uikit.ToneAccent, Label: locales.T("messageTesting2"), Motion: a.motion(c)}).PassThrough()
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
		endpoint := uikit.Text(c, a.gatewayEndpoint(hop), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary, Mono: true}).
			SingleLine().Ellipsis("…").MinWidth(0)
		uikit.Tip(c, endpoint, a.gatewayAddress(hop), "")
		if current {
			uikit.Badge(c, locales.T("messageThisGateway"), uikit.BadgeProps{Tone: uikit.ToneOnAccent}).Absolute().
				Top(-t.Size.BadgeSmall / 2).Left(10).PassThrough()
		}
	})
}

func gatewayRouteLink(c *ui.Context, label string, state gatewayLinkState, reduced bool) {
	t := theme.Current()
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
		color := uikit.Color(ink)
		arrow.Draw(func(p *ui.Painter, r ui.Rect) {
			y, stroke, end := r.Y+r.H/2, t.Size.FocusRing, r.X+r.W-t.Size.Divider
			span := max(0, end-r.X)
			switch state {
			case gatewayLinkTarget, gatewayLinkFail:
				for x := r.X; x < end; x += 8 {
					x1 := min(end, x+4)
					if x1 > x {
						p.Fill(ui.Rect{X: x, Y: y - stroke/2, W: x1 - x, H: stroke}, color, 0)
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
						p.Fill(ui.Rect{X: x0, Y: y - stroke/2, W: x1 - x0, H: stroke}, color, 0)
					}
				}
			default:
				if span > 0 {
					p.Fill(ui.Rect{X: r.X, Y: y - stroke/2, W: span, H: stroke}, color, 0)
				}
			}
			if head.end != end || head.y != y {
				const tip = float32(4)
				head.end, head.y = end, y
				head.path.Reset().MoveTo(end-tip, y-tip).LineTo(end, y).LineTo(end-tip, y+tip)
			}
			p.StrokePath(&head.path, stroke, color)
		})
	})
}

func (a *app) gatewayTestStrip(c *ui.Context, g gatewayConfig) {
	t := theme.Current()
	strip := func(background color.NRGBA, label string) ui.Element {
		return ui.Row(c).Key("gateway-test-strip").FillWidth().Margin(10, 0, 0, 0).Padding(9, 12).
			Gap(8).Radius(t.Radius.RailButton).Background(uikit.Color(background)).AlignItems(ui.Center).Role(ui.RoleStatus).Label(label)
	}
	retry := func() {
		uikit.Button(c, locales.T("messageTestAgain"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm, Icon: uikit.IconRefresh}).
			Shrink(0).OnClick(func() { a.startGatewayTest(g.ID) })
	}
	chain, test := a.gatewayChain(g.ID), a.gatewayTestHops(g.ID)
	if a.gatewayTestRunning(g.ID) {
		hop := test.route[test.connecting].Name
		message := locales.Named("gatewayConnecting", "name", hop)
		if len(test.route) > 1 {
			message = fmt.Sprintf(locales.T("messageConnectingToHop"), test.connecting+1, len(test.route), hop)
		}
		strip(t.Color.Accent.Subtle, message).Children(func() {
			uikit.Spinner(c, uikit.SpinnerProps{Size: uikit.SizeXs, Tone: uikit.ToneAccent, Label: locales.T("messageTesting2"), Motion: a.motion(c)})
			ui.Text(c, message).FontSize(t.Font.Size.Small).TextColor(uikit.Color(t.Color.Text.AccentStrong)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Shrink(0).OnClick(a.cancelGatewayTest)
		})
		return
	}
	record, tested := a.gatewayUI.results[g.ID]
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
	if test.failed >= 0 {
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

func (a *app) gatewayFacts(c *ui.Context, g gatewayConfig) {
	t := theme.Current()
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
	if chain := a.gatewayChain(g.ID); len(chain) > 1 {
		u := chain[len(chain)-2]
		previous = chip("upstream", func() { gatewayKindTile(c, u.Kind, tile, glyph, t.Radius.Chip) }, u.Name, func() { a.selectGateway(u.ID) })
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
		h, id, _ := a.gatewayHost(g)
		auth := map[string]string{"password": locales.T("commonPassword"), "key": locales.T("messagePrivateKeys"), "agent": "SSH Agent"}[h.session.Auth]
		if h.session.Auth == "password" && h.session.PasswordSaved {
			auth += locales.T("messageSaved")
		}
		keepalive, healthCheck := locales.T("commonClose"), locales.T("commonClose")
		if h.session.SSH != nil && h.session.SSH.KeepAlive > 0 {
			keepalive = strconv.Itoa(h.session.SSH.KeepAlive) + locales.T("messageS")
		}
		if h.session.SSH != nil && h.session.SSH.HealthCheck > 0 {
			healthCheck = strconv.Itoa(h.session.SSH.HealthCheck) + locales.T("messageS")
		}
		editHost = func() { a.openGatewayReference(gatewayRef{kind: gatewayRefHost, host: id}) }
		facts = []fact{
			{label: locales.T("messageSourceHost"), render: chip("source", func() { gatewayTile(c, terminalIcon, color.NRGBA{}, tile, glyph, t.Radius.Chip) }, h.name, editHost)},
			{label: locales.T("messageAddress"), value: a.gatewayAddress(g), mono: true},
			{label: locales.T("messageAuthentication"), value: auth},
			{label: locales.T("tcpKeepalive"), value: keepalive},
			{label: locales.T("sshHealthCheck"), value: healthCheck},
			upstream,
			{label: locales.T("messageConnectionSharing"), value: locales.T("messageMultipleTargetsShareOneSshConnection")},
		}
		note = locales.Named("gatewaySourceSettings", "name", h.name)
	case "wireguard":
		facts = []fact{
			{label: locales.T("wgEndpoint"), value: g.WG.Endpoint, mono: true},
			{label: locales.T("wgAddresses"), value: strings.Join(g.WG.Addresses, ", "), mono: true},
			{label: locales.T("wgAllowedIPs"), value: strings.Join(g.WG.AllowedIPs, ", "), mono: true},
			{label: locales.T("wgDNS"), value: strings.Join(g.WG.DNS, ", "), mono: true},
			{label: locales.T("wgPeerKey"), value: g.WG.PublicKey, mono: true},
			{label: locales.T("wgClientKey"), value: g.WG.ClientPublicKey, mono: true},
			{label: locales.T("wgMTU"), value: strconv.Itoa(g.WG.MTU), mono: true},
			{label: locales.T("messageConnectionSharing"), value: locales.T("wgShared")},
		}
		note = locales.T("wgUserSpace") + " " + locales.T("wgFirstHop")
	default:
		auth, user, password := locales.T("messageNoAuthentication"), "—", "—"
		if g.SOCKS.Username != "" {
			auth, user, password = locales.T("messageUsernameAndPassword"), g.SOCKS.Username, locales.T("messageAskWhenConnecting")
			if g.SOCKS.PasswordSaved {
				password = locales.T("messageSavedInVault")
			}
		}
		facts = []fact{
			{label: locales.T("messageAddress"), value: a.gatewayEndpoint(g), mono: true},
			{label: locales.T("messageAuthentication"), value: auth},
			{label: locales.T("messageUsername"), value: user, mono: g.SOCKS.Username != ""},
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

func (a *app) gatewayReferenceGroups(c *ui.Context, refs []gatewayRef) {
	t := theme.Current()
	if len(refs) == 0 {
		ui.Row(c).FillWidth().Padding(12, 14).Gap(8).AlignItems(ui.Center).Radius(t.Radius.Lift).
			Border(t.Size.Divider, uikit.Color(t.Color.Border.Subtle)).Children(func() {
			uikit.Icon(c, sessionCheckIcon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneSuccess})
			uikit.Text(c, locales.T("messageNoSessionsGatewaysOrActiveConnectionsReferenceThisGatewayItCanBeDeleted"),
				uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		})
		return
	}
	var groups [][]gatewayRef
	for kind := range gatewayRefGroups() {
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
							uikit.Text(c, gatewayRefGroups()[group[0].kind], uikit.TextProps{Style: uikit.TextLabel, Tone: uikit.ToneSecondary})
							uikit.Count(c, len(group), uikit.CountProps{})
						})
						for position, ref := range group {
							a.gatewayReferenceRow(c.Key(position), ref, true)
						}
					})
				}
			})
		}
	})
}

func (a *app) gatewayReferenceRow(c *ui.Context, ref gatewayRef, interactive bool) {
	t := theme.Current()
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
		row.OnClick(func() { a.openGatewayReference(ref) })
	} else {
		row = ui.Row(c).Label(ref.label)
	}
	row.FillWidth().Height(t.Size.ControlLg+2).Padding(0, 6).Gap(8).Radius(t.Radius.ControlSm).
		AlignItems(ui.Center).Description(ref.detail).Children(func() {
		box, glyph, radius := t.Size.ControlSm, t.Size.IconXs, t.Radius.ControlSm
		switch ref.kind {
		case gatewayRefDefault:
			gatewayTile(c, routeIcon, color.NRGBA{}, box, glyph, radius)
		case gatewayRefHost:
			h, _ := a.hostByID(ref.host)
			protocol := map[string]uikit.Protocol{"": uikit.ProtocolSSH, "sftp": uikit.ProtocolSFTP, "ftp": uikit.ProtocolFTP}[h.protocol]
			uikit.ProtocolIcon(c, protocol, uikit.SizeSm)
		case gatewayRefGateway:
			g, _ := a.gatewayByID(ref.gateway)
			gatewayKindTile(c, g.Kind, box, glyph, radius)
		default:
			gatewayTile(c, activityIcon, color.NRGBA{}, box, glyph, radius)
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

// ---------- 测试 ----------

func (a *app) gatewayTestRunning(id string) bool {
	return a.gatewayUI.testResults != nil && a.gatewayUI.testGateway == id
}

func (a *app) gatewayTestHops(id string) gatewayTestView {
	if a.gatewayTestRunning(id) {
		p := a.gatewayUI.testProgress
		return gatewayTestView{route: p.route, proven: int(p.proven.Load()), connecting: int(p.current.Load()), failed: -1}
	}
	record, ok := a.gatewayUI.results[id]
	if !ok {
		return gatewayTestView{connecting: -1, failed: -1}
	}
	return gatewayTestView{route: record.route, proven: record.proven, connecting: -1, failed: record.failed}
}

func (a *app) cancelGatewayTest() {
	state := &a.gatewayUI
	if state.testCancel != nil {
		state.testCancel()
		state.testCancel = nil
	}
	state.testResults, state.testGateway, state.testProgress = nil, "", nil
}

func (a *app) startGatewayTest(id string) {
	a.cancelGatewayTest()
	state := &a.gatewayUI
	delete(state.results, id)
	progress := &gatewayTestProgress{}
	work, err := a.prepareGatewayTest(id, progress)
	if err != nil {
		a.recordGatewayTest(id, gatewayTestRecord{result: connectionTestResult{
			Summary: locales.Key("messageUnableToTestGateway"), Detail: locales.ErrorText(err), Err: err,
		}, failed: -1})
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	results := make(chan connectionTestResult, 1)
	state.testGateway, state.testCancel, state.testResults, state.testProgress = id, cancel, results, progress
	a.sshWorkers.Go(func() { results <- work(ctx) })
}

func (a *app) recordGatewayTest(id string, record gatewayTestRecord) {
	if a.gatewayUI.results == nil {
		a.gatewayUI.results = map[string]gatewayTestRecord{}
	}
	a.gatewayUI.results[id] = record
}

func (a *app) collectGatewayTest(c *ui.Context) {
	state := &a.gatewayUI
	if state.testResults == nil {
		return
	}
	select {
	case result := <-state.testResults:
		id, progress := state.testGateway, state.testProgress
		record := gatewayTestRecord{result: result, route: progress.route, proven: int(progress.proven.Load()), failed: -1}
		if result.Err != nil {
			record.failed = int(progress.current.Load())
		}
		a.cancelGatewayTest()
		a.recordGatewayTest(id, record)
		c.Announce(result.Summary.String())
	default:
		c.After(theme.Current().Motion.Duration.Focus)
	}
}

// ---------- 弹窗 ----------

func (a *app) gatewayDialog(c *ui.Context) {
	state := &a.gatewayUI
	if !state.open || state.draft == nil {
		return
	}
	d := state.draft
	if d.deleting {
		a.gatewayDeleteDialog(c, d)
	} else {
		a.gatewayEditDialog(c, d)
	}
	if !state.open {
		d.password, d.wg.private, d.wg.psk = "", "", ""
		state.draft = nil
	}
}

func (a *app) gatewayDeleteDialog(c *ui.Context, d *gatewayDraft) {
	t := theme.Current()
	refs := a.gatewayReferences(d.value.ID)
	uikit.Modal(c.Key(d.value.ID).Key("delete"), &a.gatewayUI.open, uikit.ModalProps{
		Controller: &d.modal, Title: locales.Named("gatewayDeleteTitle", "name", d.value.Name), Width: t.Size.HostDialogWidth,
		Compact: true, Disabled: a.catalogSaving, Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		if len(refs) > 0 {
			uikit.Banner(c, locales.Named("gatewayReferencesRemain", "count", len(refs)), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: sessionAlertIcon})
			ui.Column(c).FillWidth().Padding(4).Radius(t.Radius.Lift).Border(t.Size.Divider, uikit.Color(t.Color.Border.Subtle)).Children(func() {
				for index, ref := range refs {
					ref.detail = gatewayRefGroups()[ref.kind]
					a.gatewayReferenceRow(c.Key(index), ref, false)
				}
			})
		} else {
			message := locales.T("messageThisCannotBeUndone")
			if d.value.SOCKS != nil && d.value.SOCKS.PasswordSaved {
				message += locales.T("messageTheSavedSocks5PasswordWillAlsoBeRemovedFromVault")
			}
			if d.value.WG != nil {
				message += " " + locales.T("wgDeleteKeys")
			}
			uikit.Text(c, message, uikit.TextProps{Tone: uikit.ToneSecondary})
		}
		if !d.errorText.Empty() {
			uikit.Banner(c, d.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
		}
		modalActionRow(c, parts, locales.T("commonCancel"), locales.T("commonDelete"),
			uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: len(refs) > 0}, func() { a.deleteGateway(d) })
	})
}

func (a *app) gatewayEditDialog(c *ui.Context, d *gatewayDraft) {
	t := theme.Current()
	title := locales.T("messageAddGateway")
	if d.editing {
		title = locales.T("messageEditGateway2")
	}
	dirty := d.inputValues() != d.initial || d.passwordChanged || d.clearPassword
	result := uikit.Modal(c.Key(d.value.ID), &a.gatewayUI.open, uikit.ModalProps{
		Controller: &d.modal, Title: title, Dirty: dirty, Disabled: a.catalogSaving,
		CloseKey: "gateway-close", CloseLabel: locales.T("messageCloseGatewaySettings"), Motion: a.motion(c),
		Header: func(uikit.ModalParts) {
			ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Key("gateway-header-" + d.value.Kind).Shrink(0).
					Transition(ui.ElementTransition{Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}).Children(func() {
					gatewayKindTile(c, d.value.Kind, t.Size.ModalIconTile, t.Size.Icon, t.Radius.RailButton)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).PaddingEnd(t.Size.ControlMd).Children(func() {
					uikit.Text(c, title, uikit.TextProps{Style: uikit.TextTitle}).SingleLine()
					subtitle := locales.T("messageAfterSavingSelectThisGatewayForHostsFileSitesOrTheAppDefault")
					if d.editing {
						subtitle = a.gatewayName(d.value.ID) + " · " + gatewayKindLabel(d.value.Kind)
					}
					uikit.Text(c, subtitle, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine()
				})
			})
		},
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				ui.Spacer(c)
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain}).Padding(0, 12).OnClick(parts.RequestDismiss)
				uikit.Button(c, locales.T("commonSave"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: d.wg.importing}).
					Padding(0, 12).Shrink(0).OnClick(func() { a.saveGateway(d) })
			})
		},
	}, func(parts uikit.ModalParts) {
		modalScrollBody(c, parts, "gateway-form-scroll", &d.scroll, locales.T("messageGatewayFormScrollbar"), func() {
			kind := slices.Index(gatewayKinds, d.value.Kind)
			ui.Column(c).FillWidth().Shrink(0).Padding(0, 24, 8, 24).Children(func() {
				uikit.Segmented(c.Key("gateway-kind"), &kind, []uikit.SegItem{
					{Label: "SSH", IconSVG: terminalIcon}, {Label: "Socks5", IconSVG: globeIcon}, {Label: "WireGuard", IconSVG: routeIcon},
				}, uikit.SegmentedProps{Motion: a.motion(c), Label: locales.T("messageGatewayType"), Fill: true, Cards: true, SelectedIconTone: uikit.ToneAccent})
			})
			if gatewayKinds[kind] != d.value.Kind {
				d.value.Kind, d.errorText = gatewayKinds[kind], locales.Text{}
				if d.value.Kind == "wireguard" {
					d.value.UpstreamID = ""
				}
			}
			uikit.FormSection(c, "", func() { a.gatewayDraftFields(c, d) }).Padding(8, 24, 16, 24)
		})
	})
	if result.Submit {
		a.saveGateway(d)
	}
}

func (a *app) gatewayDraftFields(c *ui.Context, d *gatewayDraft) {
	t := theme.Current()
	uikit.FormRow(c, locales.T("commonName"), uikit.FormRowProps{Key: "name"}, func() ui.Element {
		return uikit.Input(c, &d.value.Name, uikit.InputProps{Label: locales.T("messageGatewayName"), Placeholder: locales.T("messageForExampleBastionHk")})
	})
	catalog := a.gatewayCatalog()
	loops := func(edit func(*gatewayConfig)) bool {
		candidate := d.value
		edit(&candidate)
		var loop *gatewayLoop
		_, err := catalog.withGateway(candidate).gatewayRoute(candidate.ID, nil)
		return errors.As(err, &loop)
	}
	switch d.value.Kind {
	case "ssh":
		var options []uikit.Option[string]
		for _, h := range a.hosts {
			if h.protocol != "" {
				continue
			}
			opt := uikit.Option[string]{Value: h.session.ID, Label: h.name, Detail: h.user + "@" + h.address + ":" + strconv.Itoa(h.port)}
			if loops(func(g *gatewayConfig) { g.SSHProfileID = h.session.ID }) {
				opt.Detail, opt.Disabled = locales.T("messageWouldCreateARoutingLoop"), true
			}
			options = append(options, opt)
		}
		uikit.FormRow(c, locales.T("messageSshHost"), uikit.FormRowProps{Key: "ssh-host", Help: locales.T("messageUsesThisHostSAddressAuthenticationAndKeepaliveSettingsItsInitialCommandIs")}, func() ui.Element {
			return uikit.Select(c, &d.value.SSHProfileID, options, uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageSshHost"), Placeholder: locales.T("messageSelectASavedSshHost")})
		})
		uikit.FormRow(c, locales.T("messageUpstreamGateway"), uikit.FormRowProps{Key: "upstream", Help: locales.T("messageAnSshGatewayUsesItsSourceHostSGatewayRouteJustLikeA")}, func() ui.Element {
			return ui.Row(c).FillWidth().Height(t.Size.Control).Gap(6).AlignItems(ui.Center).Children(func() {
				source, ok := catalog.sshHost(d.value.SSHProfileID)
				if !ok {
					uikit.Text(c, locales.T("messageSelectAnSshHostFirst"), uikit.TextProps{Tone: uikit.ToneTertiary})
					return
				}
				selection := locales.T("messageUseAppDefault")
				switch source.session.Gateway {
				case "":
				case directGateway:
					selection = locales.T("messageDirect")
				default:
					selection = a.gatewayName(source.session.Gateway)
				}
				uikit.Text(c, locales.Named("gatewayFollowName", "name", source.name), uikit.TextProps{}).Shrink(0)
				uikit.Text(c, "· "+selection, uikit.TextProps{Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
	case "wireguard":
		a.wireguardDraftFields(c, d)
	default:
		if d.value.SOCKS == nil {
			d.value.SOCKS = &socksGateway{Port: 1080}
		}
		uikit.FormRow(c, locales.T("messageProxyAddress"), uikit.FormRowProps{Key: "socks-address"}, func() ui.Element {
			return ui.Row(c).FillWidth().Gap(8).Children(func() {
				uikit.Input(c, &d.value.SOCKS.Address, uikit.InputProps{Label: locales.T("messageSocks5Address"), Placeholder: locales.T("messageHostnameOrIp"), Mono: true}).Grow(1)
				uikit.PortInput(c, &d.port, uikit.InputProps{Label: locales.T("messageSocks5Port"), Width: t.Size.PortFieldWidth}).Shrink(0)
			})
		})
		uikit.FormRow(c, locales.T("messageAuthentication"), uikit.FormRowProps{Key: "socks-auth", Align: uikit.RowAlignCenter}, func() ui.Element {
			return uikit.Segmented(c, &d.auth, uikit.SegmentItems([]string{locales.T("messageNoAuthentication"), locales.T("messageUsernameAndPassword")}),
				uikit.SegmentedProps{Motion: a.motion(c), Label: locales.T("messageSocks5Authentication2"), Size: uikit.SizeSm})
		})
		if d.auth == 1 {
			uikit.FormRow(c, locales.T("messageUsername"), uikit.FormRowProps{Key: "socks-user"}, func() ui.Element {
				return uikit.Input(c, &d.value.SOCKS.Username, uikit.InputProps{Label: locales.T("messageSocks5Username")})
			})
			placeholder, help := locales.T("messageLeaveBlankToEnterWhenConnecting"), locales.T("messageSavedPasswordsAreEncryptedInVault")
			if d.value.SOCKS.PasswordSaved {
				placeholder, help = locales.T("messageSavedInVaultLeaveBlankToKeepUnchanged"), ""
			}
			uikit.FormRow(c, locales.T("commonPassword"), uikit.FormRowProps{Key: "socks-password", Help: help}, func() ui.Element {
				input := uikit.PasswordInput(c, &d.password, uikit.InputProps{Label: locales.T("messageSocks5Password"), Placeholder: placeholder}).Input
				if input.Changed() {
					d.passwordChanged = true
				}
				return input
			})
			if d.value.SOCKS.PasswordSaved {
				uikit.FormRow(c, locales.T("messageSavedPassword"), uikit.FormRowProps{Key: "socks-clear", Inline: true}, func() ui.Element {
					return uikit.Checkbox(c, &d.clearPassword, locales.T("messageClearSavedPasswords"), uikit.CheckProps{Motion: a.motion(c)})
				})
			}
		}
		options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDirect"), Detail: locales.T("messageLocalNetwork2")}}
		for _, g := range a.gateways {
			if g.ID == d.value.ID {
				continue
			}
			opt := uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(g.Kind)}
			if loops(func(candidate *gatewayConfig) { candidate.UpstreamID = g.ID }) {
				opt.Detail, opt.Disabled = locales.T("messageWouldCreateARoutingLoop"), true
			}
			options = append(options, opt)
		}
		uikit.FormRow(c, locales.T("messageUpstreamGateway"), uikit.FormRowProps{Key: "upstream", Help: locales.T("messageTheOutboundRouteUsedToConnectToTheProxyServer")}, func() ui.Element {
			return uikit.Select(c, &d.value.UpstreamID, options, uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageUpstreamGateway")})
		})
	}
	uikit.FormRow(c, locales.T("messageRoutePreview"), uikit.FormRowProps{Key: "route-preview"}, func() ui.Element {
		return a.gatewayRoutePreview(c, d)
	})
	if !d.errorText.Empty() {
		uikit.Banner(c, d.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
	}
}

func (a *app) wireguardDraftFields(c *ui.Context, d *gatewayDraft) {
	if d.value.WG == nil {
		d.value.WG = &wggateway.Config{MTU: 1420}
		d.wg = newWireguardDraft(*d.value.WG)
	}
	uikit.FormRow(c, "WireGuard", uikit.FormRowProps{Key: "wg-import", Help: locales.T("wgUserSpace")}, func() ui.Element {
		return uikit.Button(c, locales.T("wgImport"), uikit.ButtonProps{Disabled: d.wg.importing}).OnClick(func() { a.importWireguard(d) })
	})
	field := func(key, label string, value *string, placeholder, help string) {
		uikit.FormRow(c, label, uikit.FormRowProps{Key: key, Help: help}, func() ui.Element {
			return uikit.Input(c, value, uikit.InputProps{Label: label, Placeholder: placeholder, Mono: true})
		})
	}
	field("wg-endpoint", locales.T("wgEndpoint"), &d.value.WG.Endpoint, "vpn.example.com:51820", locales.T("wgFirstHop"))
	field("wg-addresses", locales.T("wgAddresses"), &d.wg.addresses, "10.0.0.2/32", locales.T("wgAddressHelp"))
	field("wg-peer-key", locales.T("wgPeerKey"), &d.value.WG.PublicKey, "", "")
	keyHelp := locales.T("wgSecretHelp")
	if d.value.WG.CredentialRevision != "" {
		keyHelp = locales.T("wgKeepKeys")
	}
	uikit.FormRow(c, locales.T("wgPrivateKey"), uikit.FormRowProps{Key: "wg-private", Help: keyHelp}, func() ui.Element {
		return uikit.PasswordInput(c, &d.wg.private, uikit.InputProps{Label: locales.T("wgPrivateKey"), Mono: true}).Root
	})
	uikit.FormRow(c, locales.T("wgClientKey"), uikit.FormRowProps{Key: "wg-client-key"}, func() ui.Element {
		return ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			uikit.Text(c, d.wireguardClientPublicKey(), uikit.TextProps{Mono: true}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()
			uikit.Button(c, locales.T("wgGenerate"), uikit.ButtonProps{Size: uikit.SizeSm}).OnClick(func() {
				key, err := wggateway.GenerateKey()
				if err != nil {
					d.errorText = locales.ErrorText(err)
					return
				}
				d.wg.private = key
			})
		})
	})
	uikit.FormRow(c, locales.T("wgPSK"), uikit.FormRowProps{Key: "wg-psk", Help: locales.T("wgPSKHelp")}, func() ui.Element {
		return ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input := uikit.PasswordInput(c, &d.wg.psk, uikit.InputProps{Label: locales.T("wgPSK"), Mono: true})
			input.Root.Grow(1).MinWidth(0)
			if input.Input.Changed() && d.wg.psk != "" {
				d.wg.removePSK = false
			}
			uikit.Button(c, locales.T("wgRemovePSK"), uikit.ButtonProps{Size: uikit.SizeSm, Disabled: d.wg.removePSK}).OnClick(func() {
				d.wg.removePSK, d.wg.psk = true, ""
			})
		})
	})
	field("wg-allowed", locales.T("wgAllowedIPs"), &d.wg.allowed, "10.0.0.0/24", "")
	field("wg-dns", locales.T("wgDNS"), &d.wg.dns, "10.0.0.1", locales.T("wgDNSHelp"))
	field("wg-mtu", locales.T("wgMTU"), &d.wg.mtu, "1420", "")
	field("wg-keepalive", locales.T("wgKeepalive"), &d.wg.keepalive, "0", "")
	field("wg-listen", locales.T("wgListenPort"), &d.wg.listenPort, "0", locales.T("wgListenHelp"))
}

func (a *app) importWireguard(d *gatewayDraft) {
	if d.wg.importing {
		return
	}
	d.wg.importing = true
	window, title := a.window, locales.T("wgChooseConfig")
	a.sshWorkers.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: window, Title: title})
		var config *wggateway.Config
		var credential wggateway.Credential
		name := ""
		if err == nil && len(paths) > 0 {
			name = strings.TrimSuffix(filepath.Base(paths[0]), filepath.Ext(paths[0]))
			if file, openErr := os.Open(paths[0]); openErr != nil {
				err = openErr
			} else {
				var data []byte
				data, err = io.ReadAll(io.LimitReader(file, wggateway.MaxConfigSize+1))
				if closeErr := file.Close(); err == nil {
					err = closeErr
				}
				if err == nil {
					var imported wggateway.Config
					if imported, credential, err = wggateway.Parse(data); err == nil {
						config = &imported
					}
				}
				clear(data)
			}
		}
		window.Update(func() {
			defer func() { credential.PrivateKey, credential.PresharedKey = "", "" }()
			if a.gatewayUI.draft != d || !a.gatewayUI.open {
				return
			}
			d.wg.importing = false
			if d.value.Kind != "wireguard" {
				return
			}
			if err != nil {
				d.errorText = locales.ErrorText(err)
				return
			}
			if config != nil {
				d.value.WG, d.wg = config, newWireguardDraft(*config)
				d.wg.private, d.wg.psk, d.wg.removePSK = credential.PrivateKey, credential.PresharedKey, credential.PresharedKey == ""
				d.errorText = locales.Text{}
				if strings.TrimSpace(d.value.Name) == "" {
					d.value.Name = name
				}
			}
		})
	})
}

func parseOptionalInt(text string, invalidErr error) (int, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, invalidErr
	}
	return n, nil
}

func (a *app) prepareWireguardSave(d *gatewayDraft) (gatewayConfig, []vault.PlainItem, error) {
	g := d.value
	g.SOCKS, g.SSHProfileID, g.UpstreamID = nil, "", ""
	config := cloneWGConfig(*g.WG)
	config.Endpoint, config.PublicKey = strings.TrimSpace(config.Endpoint), strings.TrimSpace(config.PublicKey)
	config.Addresses, config.AllowedIPs, config.DNS = wggateway.SplitList(d.wg.addresses), wggateway.SplitList(d.wg.allowed), wggateway.SplitList(d.wg.dns)
	var err error
	if config.MTU, err = strconv.Atoi(strings.TrimSpace(d.wg.mtu)); err != nil {
		return g, nil, locales.Err("wgInvalidMTU")
	}
	if config.Keepalive, err = parseOptionalInt(d.wg.keepalive, locales.Err("wgInvalidKeepalive")); err != nil {
		return g, nil, err
	}
	if config.ListenPort, err = parseOptionalInt(d.wg.listenPort, locales.Err("wgInvalidListenPort")); err != nil {
		return g, nil, err
	}
	var items []vault.PlainItem
	if config.CredentialRevision == "" || d.wg.private != "" || d.wg.psk != "" || d.wg.removePSK {
		var credential wggateway.Credential
		if config.CredentialRevision != "" {
			if credential, err = a.wgGatewayCredential(a.ctx, gatewayHop{ID: g.ID, WG: &config}); err != nil {
				return g, nil, err
			}
		}
		if d.wg.private != "" {
			credential.PrivateKey = strings.TrimSpace(d.wg.private)
		}
		if credential.PrivateKey == "" {
			return g, nil, locales.Err("wgMissingPrivateKey")
		}
		if d.wg.removePSK {
			credential.PresharedKey = ""
		}
		if d.wg.psk != "" {
			credential.PresharedKey = strings.TrimSpace(d.wg.psk)
		}
		if config.ClientPublicKey, err = wggateway.PublicKey(credential.PrivateKey); err != nil {
			return g, nil, err
		}
		if credential.PresharedKey != "" {
			key, err := wggateway.DecodeKey(credential.PresharedKey)
			if err != nil {
				return g, nil, err
			}
			clear(key)
		}
		config.CredentialRevision = newSessionID()
		credential.Revision = config.CredentialRevision
		data, err := json.Marshal(credential)
		if err != nil {
			return g, nil, err
		}
		items = append(items, vault.PlainItem{ID: wgCredentialKey(g.ID), Kind: "gateway_password", Revision: credential.Revision, Data: data})
	}
	g.WG = &config
	return g, items, nil
}

func (a *app) gatewayRoutePreview(c *ui.Context, d *gatewayDraft) ui.Element {
	t := theme.Current()
	chain, err := []gatewayConfig{d.value}, error(nil)
	if d.value.Kind != "ssh" || d.value.SSHProfileID != "" {
		chain, err = a.gatewayCatalog().withGateway(d.value).chain(d.value.ID)
	}
	if err != nil {
		return ui.Row(c).FillWidth().Gap(6).Padding(8, 10).AlignItems(ui.Center).
			Radius(t.Radius.Control).Background(uikit.Color(t.Color.Danger.Subtle)).Children(func() {
			uikit.Icon(c, sessionAlertIcon, uikit.IconProps{Size: uikit.SizeSm}).TextColor(uikit.Color(t.Color.Danger.Default))
			uikit.Text(c, err.Error(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneDanger}).Grow(1).MinWidth(0)
		})
	}
	chain = chain[:len(chain)-1]
	name := strings.TrimSpace(d.value.Name)
	if name == "" {
		name = locales.T("messageNewGateway")
	}
	box, glyph := float32(18), t.Size.IconXs
	chip := func(key string, leading func(), label string, current, target bool) {
		e := ui.Row(c).Key(key).Height(t.Size.ControlSm).Padding(0, 8, 0, 3).Gap(6).
			Radius(t.Radius.ControlSm).AlignItems(ui.Center).Background(uikit.Color(t.Color.Surface.Raised)).
			Border(t.Size.Divider, uikit.Color(t.Color.Border.Raised))
		if current {
			e.Border(t.Size.FocusRing, uikit.Color(t.Color.Accent.Indicator))
		}
		if target {
			e.Padding(0, 8).Background(ui.Transparent).Border(t.Size.Divider, uikit.Color(t.Color.Border.ControlHover)).BorderStyle(ui.BorderDashed)
		}
		e.Children(func() {
			if leading != nil {
				leading()
			}
			tone := uikit.ToneNeutral
			if target {
				tone = uikit.ToneSecondary
			}
			uikit.Text(c, label, uikit.TextProps{Style: uikit.TextSmall, Tone: tone}).SingleLine()
		})
	}
	arrow := func() {
		uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
	}
	return ui.Row(c).FillWidth().Wrap().Gap(6).Padding(8, 10).AlignItems(ui.Center).
		Radius(t.Radius.Control).Background(uikit.Color(t.Color.Surface.Field)).Children(func() {
		chip("local", func() { gatewayTile(c, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, box, glyph, t.Radius.Chip) }, locales.T("messageThisComputer"), false, false)
		for _, hop := range chain {
			arrow()
			chip(hop.ID, func() { gatewayKindTile(c, hop.Kind, box, glyph, t.Radius.Chip) }, hop.Name, false, false)
		}
		arrow()
		chip("self", func() { gatewayKindTile(c, d.value.Kind, box, glyph, t.Radius.Chip) }, name, true, false)
		arrow()
		chip("target", nil, locales.T("messageTargetHost"), false, true)
	})
}

func (a *app) saveGateway(d *gatewayDraft) {
	if a.catalogSaving || d.wg.importing {
		return
	}
	g := d.value
	var items []vault.PlainItem
	var deleted []string
	switch g.Kind {
	case "ssh":
		g.SOCKS, g.WG, g.UpstreamID = nil, nil, ""
		deleted = append(deleted, gatewayCredentialKey(g.ID), wgCredentialKey(g.ID))
	case "wireguard":
		var err error
		if g, items, err = a.prepareWireguardSave(d); err != nil {
			d.errorText = locales.ErrorText(err)
			return
		}
		deleted = append(deleted, gatewayCredentialKey(g.ID))
	default:
		g.WG, g.SSHProfileID = nil, ""
		options := *g.SOCKS
		options.Port, _ = strconv.Atoi(d.port)
		options.Address, options.Username = strings.TrimSpace(options.Address), strings.TrimSpace(options.Username)
		if d.auth == 0 {
			options.Username = ""
		}
		if d.clearPassword || options.Username == "" {
			options.PasswordSaved, options.PasswordRevision = false, ""
			deleted = append(deleted, gatewayCredentialKey(g.ID))
		}
		if d.passwordChanged && d.password != "" && options.Username != "" {
			if len(d.password) > 255 {
				d.errorText = locales.Key("messageTheSocks5PasswordCannotExceedBytes")
				return
			}
			options.PasswordSaved, options.PasswordRevision = true, newSessionID()
			data, err := json.Marshal(sessionCredential{Revision: options.PasswordRevision, Secret: d.password})
			if err != nil {
				d.errorText = locales.ErrorText(err)
				return
			}
			defer clear(data)
			items = append(items, vault.PlainItem{ID: gatewayCredentialKey(g.ID), Kind: "gateway_password", Revision: options.PasswordRevision, Data: data})
			deleted = nil
		}
		deleted = append(deleted, wgCredentialKey(g.ID))
		g.SOCKS = &options
	}
	g.Name = strings.TrimSpace(g.Name)
	for _, item := range items {
		defer clear(item.Data)
	}
	index := slices.IndexFunc(a.gateways, func(v gatewayConfig) bool { return v.ID == g.ID })
	previous := a.gateways
	a.gateways = slices.Clone(previous)
	if index < 0 {
		a.gateways = append(a.gateways, g)
	} else {
		a.gateways[index] = g
	}
	err := a.validateGateways()
	a.gateways = previous
	if err != nil {
		d.errorText = locales.ErrorText(err)
		return
	}
	changes, err := a.vault.Prepare(items, deleted)
	if err != nil {
		d.errorText = locales.ErrorText(err)
		return
	}
	a.commitCatalogSecretsAsync(changes, func() {
		if index < 0 {
			a.gateways = append(a.gateways, g)
		} else {
			a.gateways[index] = g
		}
	}, func(err error) {
		if err != nil {
			d.errorText = locales.ErrorText(err)
			return
		}
		a.cancelGatewayTest()
		a.gatewayUI.results = nil
		a.selectGateway(g.ID)
		d.password, d.wg.private, d.wg.psk = "", "", ""
		d.modal.Close()
	})
}

func (a *app) deleteGateway(d *gatewayDraft) {
	if a.catalogSaving {
		return
	}
	if len(a.gatewayReferences(d.value.ID)) > 0 {
		d.errorText = locales.Key("messageTheGatewayIsStillReferenced")
		return
	}
	changes, err := a.vault.Prepare(nil, []string{gatewayCredentialKey(d.value.ID), wgCredentialKey(d.value.ID)})
	if err != nil {
		d.errorText = locales.ErrorText(err)
		return
	}
	a.commitCatalogSecretsAsync(changes, func() {
		a.gateways = slices.DeleteFunc(a.gateways, func(g gatewayConfig) bool { return g.ID == d.value.ID })
	}, func(err error) {
		if err != nil {
			d.errorText = locales.ErrorText(err)
			return
		}
		if a.gatewayUI.testGateway == d.value.ID {
			a.cancelGatewayTest()
		}
		delete(a.gatewayUI.results, d.value.ID)
		d.modal.Close()
	})
}
