package gatewayview

import (
	"context"
	"errors"
	"image/color"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type wireguardDraft struct {
	addresses, allowed, dns    string
	mtu, keepalive, listenPort string
	private, psk               string
	removePSK, importing       bool
}

func newWireguardDraft(config profile.WireGuardConfig) wireguardDraft {
	return wireguardDraft{
		addresses: strings.Join(config.Addresses, ", "), allowed: strings.Join(config.AllowedIPs, ", "),
		dns: strings.Join(config.DNS, ", "), mtu: strconv.Itoa(config.MTU),
		keepalive: strconv.Itoa(config.Keepalive), listenPort: strconv.Itoa(config.ListenPort),
	}
}

type gatewayDraft struct {
	meshes                         map[string]*meshDraft
	initial                        [27]string
	wg                             wireguardDraft
	editing                        bool
	value                          app.GatewayRecord
	socksUpstream                  string
	port, password                 string
	errorText                      locales.Text
	auth                           int // 0 no auth, 1 username/password (SOCKS5)
	passwordChanged, clearPassword bool
	deleting                       bool
	scroll                         ui.ScrollState
	modal                          uikit.ModalController
}

// Compare only the active form. Visiting another protocol may initialize its
// defaults even when the user makes no edits.
func (d *gatewayDraft) inputValues() [27]string {
	values := [27]string{d.value.Name, d.value.Kind}
	switch d.value.Kind {
	case "ssh":
		values[3] = d.value.SSHProfileID
	case "socks5":
		values[2], values[6], values[7] = d.value.UpstreamID, d.port, strconv.Itoa(d.auth)
		if d.value.SOCKS != nil {
			values[4] = d.value.SOCKS.Address
			if d.auth == 1 {
				values[5] = d.value.SOCKS.Username
			}
		}
	case "wireguard":
		values[8], values[9] = d.value.WG.Endpoint, d.value.WG.PublicKey
		values[10], values[11], values[12] = d.wg.addresses, d.wg.allowed, d.wg.dns
		values[13], values[14], values[15] = d.wg.mtu, d.wg.keepalive, d.wg.listenPort
		values[16], values[17], values[18] = d.wg.private, d.wg.psk, strconv.FormatBool(d.wg.removePSK)
	case "easytier", "zerotier", "tailscale":
		fields := d.meshes[d.value.Kind]
		m := fields.config
		values[19], values[20], values[21] = m.NetworkName, m.IPv4, m.Peers
		values[22], values[23], values[24] = m.NetworkID, m.Hostname, m.ControlURL
		values[25], values[26] = fields.secret, strconv.FormatBool(fields.reset)
	}
	return values
}

func (d *gatewayDraft) wireguardClientPublicKey() string {
	return app.WireGuardClientKey(d.wg.private, d.value.WG)
}

func (v *View) startGatewayDraft(g app.GatewayRecord, deleting bool) {
	if g.ID == "" {
		kind := g.Kind
		if !slices.Contains(gatewayKinds, kind) {
			kind = "ssh"
		}
		g = app.GatewayRecord{ID: profile.NewID(), Kind: kind}
	} else {
		g = g.Clone()
	}
	port, auth := "1080", 0
	if g.SOCKS != nil {
		port = strconv.Itoa(g.SOCKS.Port)
		if g.SOCKS.Username != "" {
			auth = 1
		}
	}
	draft := &gatewayDraft{value: g, port: port, auth: auth, deleting: deleting}
	if g.WG != nil {
		draft.wg = newWireguardDraft(*g.WG)
	}
	draft.initKind()
	draft.initial = draft.inputValues()
	_, draft.editing = v.deps.App.Gateway(g.ID)
	v.draft, v.open = draft, true
}

// RenderModals builds the gateway editor or deletion confirmation.
func (v *View) RenderModals(c *ui.Context) {
	if !v.open || v.draft == nil {
		return
	}
	env := v.themeEnv()
	t := env.Tokens
	snap := v.syncSnapshot()
	d := v.draft
	if d.deleting {
		v.gatewayDeleteDialog(c, env, t, snap, d)
	} else {
		v.gatewayEditDialog(c, env, t, snap, d)
	}
	if !v.open {
		d.scrubSecrets()
		v.draft = nil
	}
}

func (v *View) gatewayDeleteDialog(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, d *gatewayDraft) {
	refs := v.gatewayReferences(snap, d.value.ID)
	uikit.Modal(c.Key(d.value.ID).Key("delete"), &v.open, uikit.ModalProps{
		Controller: &d.modal, Title: locales.Named("gatewayDeleteTitle", "name", d.value.Name), Width: t.Size.HostDialogWidth,
		Compact: true, Disabled: v.isCatalogSaving(), Motion: env.Motion(c),
	}, func(parts uikit.ModalParts) {
		if len(refs) > 0 {
			uikit.Banner(c, locales.Named("gatewayReferencesRemain", "count", len(refs)), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: sessionAlertIcon})
			groupTitles := gatewayRefGroups()
			panel := gatewayReferencePanel(ui.Column(c), t, t.Color.Surface.Sunken).MinHeight(0).Shrink(1)
			panel.Children(func() {
				list := ui.Scroll(c).Key("gateway-delete-references").FillWidth().MinHeight(0).Shrink(1).
					MaxHeight(parts.Bounds.MaxHeight / 2).TrackScroll(&d.scroll).Children(func() {
					for index, ref := range refs {
						ref.detail = groupTitles[ref.kind]
						v.gatewayReferenceRow(c.Key(index), t, snap, ref, false)
					}
				})
				uikit.Scrollbars(c, panel, list, &d.scroll, uikit.ScrollbarProps{Label: locales.T("messageReferences")})
			})
		} else {
			message := locales.T("messageThisCannotBeUndone")
			if d.value.SOCKS != nil && d.value.SOCKS.PasswordSaved {
				message += locales.T("messageTheSavedSocks5PasswordWillAlsoBeRemovedFromVault")
			}
			if d.value.WG != nil {
				message += " " + locales.T("wgDeleteKeys")
			}
			if d.value.Mesh != nil {
				message += " " + locales.T("meshDeleteIdentity")
			}
			uikit.Text(c, message, uikit.TextProps{Tone: uikit.ToneSecondary})
		}
		if !d.errorText.Empty() {
			uikit.Banner(c, d.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
		}
		parts.ActionRow(locales.T("commonCancel"), locales.T("commonDelete"),
			uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: len(refs) > 0}, func() { v.deleteGateway(d) })
	})
}

func (v *View) gatewayEditDialog(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, d *gatewayDraft) {
	title := locales.T("messageAddGateway")
	if d.editing {
		title = locales.T("messageEditGateway2")
	}
	dirty := d.inputValues() != d.initial || d.value.Kind == "socks5" && (d.passwordChanged || d.clearPassword)
	result := uikit.Modal(c.Key(d.value.ID), &v.open, uikit.ModalProps{
		Controller: &d.modal, Title: title, Dirty: dirty, Disabled: v.isCatalogSaving(),
		CloseKey: "gateway-close", CloseLabel: locales.T("messageCloseGatewaySettings"), Motion: env.Motion(c),
		Header: func(uikit.ModalParts) {
			uikit.ModalHeaderRow(c).Children(func() {
				ui.Box(c).Key("gateway-header-" + d.value.Kind).Shrink(0).
					Transition(ui.ElementTransition{Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}).Children(func() {
					gatewayKindTile(c, t, d.value.Kind, t.Size.ModalIconTile, t.Size.Icon, t.Radius.RailButton)
				})
				uikit.IconLabelColumn(c, uikit.SizeLg).Children(func() {
					uikit.Text(c, title, uikit.TextProps{Style: uikit.TextTitle}).SingleLine()
					subtitle := locales.T("messageAfterSavingSelectThisGatewayForHostsFileSitesOrTheAppDefault")
					if d.editing {
						subtitle = gatewayName(snap, d.value.ID) + " · " + gatewayKindLabel(d.value.Kind)
					}
					uikit.Text(c, subtitle, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine()
				})
			})
		},
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				ui.Spacer(c)
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain}).OnClick(parts.RequestDismiss)
				uikit.Button(c, locales.T("commonSave"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: d.wg.importing}).
					Shrink(0).OnClick(func() { v.saveGateway(d) })
			})
		},
	}, func(parts uikit.ModalParts) {
		parts.ScrollBody("gateway-form-scroll", &d.scroll, locales.T("messageGatewayFormScrollbar"), func() {
			uikit.ModalForm(c, func() { v.gatewayDraftFields(c, env, t, snap, d) })
		})
	})
	if result.Submit {
		v.saveGateway(d)
	}
}

func (v *View) gatewayDraftFields(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap app.CatalogSnapshot, d *gatewayDraft) {
	kindLabel := locales.T("messageGatewayType")
	uikit.FormRow(c, kindLabel, uikit.FormRowProps{Key: "gateway-kind"}, func() ui.Element {
		options := make([]uikit.Option[string], 0, len(gatewayKinds))
		for _, kind := range gatewayKinds {
			if kind != d.value.Kind && !v.kindAvailable(kind) {
				continue
			}
			options = append(options, uikit.Option[string]{
				Value: kind, Label: gatewayKindLabel(kind), Group: gatewayKindGroup(kind),
				Leading: func() { gatewayKindTile(c, t, kind, t.Size.BadgeSmall, t.Size.IconXs, t.Radius.Chip) },
			})
		}
		motion := env.Motion(c)
		var input ui.Element
		ui.Row(c).FillWidth().Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
			kind := d.value.Kind
			input = uikit.Select(c, &kind, options, uikit.SelectProps{
				Motion: motion, Label: kindLabel, Disabled: d.wg.importing,
			}).Basis(0).Grow(1)
			if kind != d.value.Kind {
				d.chooseKind(kind)
			}
			if kind == "wireguard" {
				uikit.Button(c.Key("wg-import"), locales.T("wgImport"), uikit.ButtonProps{
					Icon: uikit.IconDocument, Loading: d.wg.importing, Motion: motion,
				}).Shrink(0).OnClick(func() { v.importWireguard(d) })
			}
		})
		if d.value.Kind == "wireguard" {
			uikit.FieldMessage(c, locales.T("wgUserSpace"), uikit.FieldMessageProps{})
		}
		return input
	})
	uikit.FormRow(c, locales.T("commonName"), uikit.FormRowProps{Key: "name"}, func() ui.Element {
		return uikit.Input(c, &d.value.Name, uikit.InputProps{Label: locales.T("messageGatewayName"), Placeholder: locales.T("messageForExampleBastionHk")})
	})
	loops := func(edit func(*app.GatewayRecord)) bool {
		candidate := d.value.Clone()
		edit(&candidate)
		var loop *app.GatewayLoopError
		_, err := v.deps.App.GatewayChain(candidate.ID, &candidate)
		return errors.As(err, &loop)
	}
	switch d.value.Kind {
	case "ssh":
		var options []uikit.Option[string]
		for _, h := range snap.Hosts {
			if h.Endpoint.Protocol != "" {
				continue
			}
			opt := uikit.Option[string]{
				Value:  h.ID,
				Label:  h.Endpoint.Name,
				Detail: h.Endpoint.User + "@" + h.Endpoint.Host + ":" + strconv.Itoa(h.Endpoint.Port),
			}
			if loops(func(g *app.GatewayRecord) { g.SSHProfileID = h.ID }) {
				opt.Detail, opt.Disabled = locales.T("messageWouldCreateARoutingLoop"), true
			}
			options = append(options, opt)
		}
		uikit.FormRow(c, locales.T("messageSshHost"), uikit.FormRowProps{Key: "ssh-host", Help: locales.T("messageUsesThisHostSAddressAuthenticationAndKeepaliveSettingsItsInitialCommandIs")}, func() ui.Element {
			return uikit.Select(c, &d.value.SSHProfileID, options, uikit.SelectProps{Motion: env.Motion(c), Label: locales.T("messageSshHost"), Placeholder: locales.T("messageSelectASavedSshHost")})
		})
		uikit.FormRow(c, locales.T("messageUpstreamGateway"), uikit.FormRowProps{Key: "upstream", Help: locales.T("messageAnSshGatewayUsesItsSourceHostSGatewayRouteJustLikeA")}, func() ui.Element {
			return ui.Row(c).FillWidth().Height(t.Size.Control).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
				source, _, ok := gatewayHost(snap, d.value)
				if !ok {
					uikit.Text(c, locales.T("messageSelectAnSshHostFirst"), uikit.TextProps{Tone: uikit.ToneTertiary})
					return
				}
				selection := locales.T("messageUseAppDefault")
				switch source.Endpoint.Gateway {
				case "":
				case directGateway:
					selection = locales.T("messageDirect")
				default:
					selection = gatewayName(snap, source.Endpoint.Gateway)
				}
				uikit.Text(c, locales.Named("gatewayFollowName", "name", source.Endpoint.Name), uikit.TextProps{}).Shrink(0)
				uikit.Text(c, "· "+selection, uikit.TextProps{Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
	case "wireguard":
		v.wireguardDraftFields(c, d)
	case "easytier", "zerotier", "tailscale":
		d.meshFields(c)
	default:
		if d.value.SOCKS == nil {
			d.value.SOCKS = &profile.SOCKSGateway{Port: 1080}
		}
		uikit.FormRow(c, locales.T("messageProxyAddress"), uikit.FormRowProps{Key: "socks-address"}, func() ui.Element {
			return ui.Row(c).FillWidth().Gap(t.Space.SM).Children(func() {
				uikit.Input(c, &d.value.SOCKS.Address, uikit.InputProps{Label: locales.T("messageSocks5Address"), Placeholder: locales.T("messageHostnameOrIp"), Mono: true}).Grow(1)
				uikit.PortInput(c, &d.port, uikit.InputProps{Label: locales.T("messageSocks5Port"), Width: t.Size.PortFieldWidth}).Shrink(0)
			})
		})
		uikit.FormRow(c, locales.T("messageAuthentication"), uikit.FormRowProps{Key: "socks-auth", Align: uikit.RowAlignCenter}, func() ui.Element {
			return uikit.Segmented(c, &d.auth, uikit.SegmentItems([]string{locales.T("messageNoAuthentication"), locales.T("messageUsernameAndPassword")}),
				uikit.SegmentedProps{Motion: env.Motion(c), Label: locales.T("messageSocks5Authentication2"), Size: uikit.SizeSm})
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
					return uikit.Checkbox(c, &d.clearPassword, locales.T("messageClearSavedPasswords"), uikit.CheckProps{Motion: env.Motion(c)})
				})
			}
		}
		options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDirect"), Detail: locales.T("messageLocalNetwork2")}}
		for _, g := range snap.Gateways {
			if g.ID == d.value.ID {
				continue
			}
			opt := uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(g.Kind)}
			if loops(func(candidate *app.GatewayRecord) { candidate.UpstreamID = g.ID }) {
				opt.Detail, opt.Disabled = locales.T("messageWouldCreateARoutingLoop"), true
			}
			options = append(options, opt)
		}
		uikit.FormRow(c, locales.T("messageUpstreamGateway"), uikit.FormRowProps{Key: "upstream", Help: locales.T("messageTheOutboundRouteUsedToConnectToTheProxyServer")}, func() ui.Element {
			return uikit.Select(c, &d.value.UpstreamID, options, uikit.SelectProps{Motion: env.Motion(c), Label: locales.T("messageUpstreamGateway")})
		})
	}
	uikit.FormRow(c, locales.T("messageRoutePreview"), uikit.FormRowProps{Key: "route-preview"}, func() ui.Element {
		return v.gatewayRoutePreview(c, t, d)
	})
	if !d.errorText.Empty() {
		uikit.Banner(c, d.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
	}
}

func (v *View) wireguardDraftFields(c *ui.Context, d *gatewayDraft) {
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
		return ui.Row(c).FillWidth().Gap(theme.SpaceSM).AlignItems(ui.Center).Children(func() {
			uikit.Text(c, d.wireguardClientPublicKey(), uikit.TextProps{Mono: true}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()
			uikit.Button(c, locales.T("wgGenerate"), uikit.ButtonProps{Size: uikit.SizeSm}).OnClick(func() {
				key, err := app.GenerateWireGuardKey()
				if err != nil {
					d.errorText = locales.ErrorText(err)
					return
				}
				d.wg.private = key
			})
		})
	})
	uikit.FormRow(c, locales.T("wgPSK"), uikit.FormRowProps{Key: "wg-psk", Help: locales.T("wgPSKHelp")}, func() ui.Element {
		return ui.Row(c).FillWidth().Gap(theme.SpaceSM).AlignItems(ui.Center).Children(func() {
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

func (v *View) importWireguard(d *gatewayDraft) {
	if d == nil || d.wg.importing || v.deps.Dialogs == nil {
		return
	}
	d.wg.importing = true
	v.notifyDirty()
	ctx := v.baseContext()
	v.deps.Dialogs.OpenFileAsync(ctx, host.OpenFileOptions{Title: locales.T("wgChooseConfig")}, func(path string, err error) {
		if v.draft != d || !v.open {
			return
		}
		if err != nil || path == "" {
			d.wg.importing = false
			if err != nil && d.value.Kind == "wireguard" {
				d.errorText = locales.ErrorText(err)
			}
			v.notifyDirty()
			return
		}
		v.readWireGuardImportFile(d, path)
	})
}

func (v *View) readWireGuardImportFile(d *gatewayDraft, path string) {
	ctx := v.baseContext()
	v.workers.Go(func() {
		imported, err := app.ReadWireGuardConfig(path)
		if ctx.Err() != nil {
			imported.PrivateKey, imported.PresharedKey = "", ""
			return
		}
		v.runOnUI(func() {
			defer func() { imported.PrivateKey, imported.PresharedKey = "", "" }()
			if v.draft != d || !v.open {
				return
			}
			d.wg.importing = false
			if d.value.Kind != "wireguard" {
				v.notifyDirty()
				return
			}
			if err != nil {
				d.errorText = locales.ErrorText(err)
				v.notifyDirty()
				return
			}
			d.value.WG, d.wg = &imported.Config, newWireguardDraft(imported.Config)
			d.wg.private, d.wg.psk, d.wg.removePSK = imported.PrivateKey, imported.PresharedKey, imported.PresharedKey == ""
			d.errorText = locales.Text{}
			if strings.TrimSpace(d.value.Name) == "" {
				d.value.Name = imported.Name
			}
			v.notifyDirty()
		})
	})
}

func (v *View) gatewayRoutePreview(c *ui.Context, t *theme.Theme, d *gatewayDraft) ui.Element {
	chain, err := []app.GatewayRecord{d.value}, error(nil)
	if d.value.Kind != "ssh" || d.value.SSHProfileID != "" {
		preview := d.value.Clone()
		chain, err = v.deps.App.GatewayChain(preview.ID, &preview)
	}
	if err != nil {
		row := ui.Row(c).FillWidth().Gap(t.Space.SM).Padding(t.Space.SM).AlignItems(ui.Center).Radius(t.Radius.Control)
		return uikit.SurfaceFill(row, uikit.Color(t.Color.Danger.Subtle)).Children(func() {
			uikit.Icon(c, sessionAlertIcon, uikit.IconProps{Size: uikit.SizeSm}).TextColor(uikit.Color(t.Color.Danger.Default))
			uikit.Text(c, locales.ErrorText(err).String(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneDanger}).Grow(1).MinWidth(0)
		})
	}
	if len(chain) > 0 {
		chain = chain[:len(chain)-1]
	}
	name := strings.TrimSpace(d.value.Name)
	if name == "" {
		name = locales.T("messageNewGateway")
	}
	box, glyph := t.Size.Icon, t.Size.IconXs
	chip := func(key string, leading func(), label string, current, target bool) {
		width, edge := t.Size.Divider, t.Color.Border.Outline
		if current {
			width, edge = t.Size.FocusRing, t.Color.Accent.Indicator
		}
		e := gatewayChip(ui.Row(c).Key(key), t, width, theme.InsetRadius(t.Radius.Card, t.Space.XS)).MaxWidthPercent(100)
		if target {
			e.PaddingX(t.Space.SM-width).Border(width, uikit.Color(t.Color.Border.ControlHover)).BorderStyle(ui.BorderDashed)
		} else {
			uikit.SurfaceBorder(e, uikit.Color(t.Color.Surface.Raised), width, uikit.Color(edge))
		}
		e.Children(func() {
			if leading != nil {
				leading()
			}
			tone := uikit.ToneNeutral
			if target {
				tone = uikit.ToneSecondary
			}
			uikit.Text(c, label, uikit.TextProps{Style: uikit.TextSmall, Tone: tone}).MinWidth(0).SingleLine().Ellipsis("…")
		})
	}
	arrow := func() {
		uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs, Tone: uikit.ToneTertiary})
	}
	preview := ui.Row(c).FillWidth().Wrap().Gap(t.Space.XS).Padding(t.Space.XS).AlignItems(ui.Center).Radius(t.Radius.Card)
	return uikit.SurfaceFill(preview, uikit.Color(t.Color.Surface.Sunken)).Children(func() {
		chip("local", func() { gatewayTile(c, t, uikit.IconSVG(uikit.IconLaptop), color.NRGBA{}, box, glyph, t.Radius.Chip) }, locales.T("messageThisComputer"), false, false)
		for _, hop := range chain {
			arrow()
			kind := hop.Kind
			chip(hop.ID, func() { gatewayKindTile(c, t, kind, box, glyph, t.Radius.Chip) }, hop.Name, false, false)
		}
		arrow()
		chip("self", func() { gatewayKindTile(c, t, d.value.Kind, box, glyph, t.Radius.Chip) }, name, true, false)
		arrow()
		chip("target", nil, locales.T("messageTargetHost"), false, true)
	})
}

func (v *View) saveGateway(d *gatewayDraft) {
	if d == nil || v.isCatalogSaving() || d.wg.importing {
		return
	}
	input := app.GatewayInput{Gateway: d.value.Clone()}
	switch d.value.Kind {
	case "socks5":
		input.Port, input.Password, input.Authenticate = d.port, d.password, d.auth == 1
		input.PasswordChanged, input.ClearPassword = d.passwordChanged, d.clearPassword
	case "wireguard":
		input.Addresses, input.AllowedIPs, input.DNS = d.wg.addresses, d.wg.allowed, d.wg.dns
		input.MTU, input.Keepalive, input.ListenPort = d.wg.mtu, d.wg.keepalive, d.wg.listenPort
		input.PrivateKey, input.PresharedKey, input.RemovePresharedKey = d.wg.private, d.wg.psk, d.wg.removePSK
	case "easytier", "zerotier", "tailscale":
		fields := d.meshes[d.value.Kind]
		input.MeshSecret, input.ResetMeshIdentity = fields.secret, fields.reset
	}
	var saved app.GatewayRecord
	v.commitCatalogMutation(func(ctx context.Context) error {
		var err error
		saved, err = v.deps.App.SaveGateway(ctx, input)
		return err
	}, func(err error) {
		if err != nil {
			d.errorText = locales.ErrorText(err)
			return
		}
		v.cancelGatewayTest()
		v.clearTestResults()
		if !d.editing {
			v.query = ""
		}
		delete(v.collapsed, saved.Kind)
		v.selectGateway(saved.ID)
		d.scrubSecrets()
		d.modal.Close()
	})
}

func (v *View) deleteGateway(d *gatewayDraft) {
	if d == nil || v.isCatalogSaving() {
		return
	}
	id := d.value.ID
	refs := v.workspaceRefs(id)
	v.commitCatalogMutation(func(ctx context.Context) error {
		return v.deps.App.DeleteGateway(ctx, id, refs)
	}, func(err error) {
		if err != nil {
			d.errorText = locales.ErrorText(err)
			return
		}
		if v.gatewayTestRunning(id) {
			v.cancelGatewayTest()
		}
		v.deleteTestResult(id)
		d.modal.Close()
	})
}
