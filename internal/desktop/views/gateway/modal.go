package gatewayview

import (
	"errors"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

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
	value                          svccatalog.GatewayRecord
	port, password                 string
	errorText                      locales.Text
	auth                           int // 0 no auth, 1 username/password (SOCKS5)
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
		if d.value.WG != nil && d.value.WG.CredentialRevision != "" {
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

func (v *View) startGatewayDraft(g svccatalog.GatewayRecord, deleting bool) {
	if g.ID == "" {
		kind := g.Kind
		if !slices.Contains(gatewayKinds, kind) {
			kind = "ssh"
		}
		g = svccatalog.GatewayRecord{ID: svccatalog.NewID(), Kind: kind}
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
		cfg := cloneWGConfig(*g.WG)
		draft.value.WG, draft.wg = &cfg, newWireguardDraft(cfg)
	} else if g.Kind == "wireguard" {
		draft.value.WG = &wggateway.Config{MTU: 1420}
		draft.wg = newWireguardDraft(*draft.value.WG)
	}
	draft.initial = draft.inputValues()
	_, draft.editing = v.catalog().GatewayByID(g.ID)
	v.draft, v.open = draft, true
}

// RenderModals builds the active gateway modal (add/edit SSH, SOCKS5, or
// WireGuard gateway dialog, or delete confirmation dialog).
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
		d.password, d.wg.private, d.wg.psk = "", "", ""
		v.draft = nil
	}
}

func (v *View) gatewayDeleteDialog(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, d *gatewayDraft) {
	refs := v.gatewayReferences(snap, d.value.ID)
	uikit.Modal(c.Key(d.value.ID).Key("delete"), &v.open, uikit.ModalProps{
		Controller: &d.modal, Title: locales.Named("gatewayDeleteTitle", "name", d.value.Name), Width: t.Size.HostDialogWidth,
		Compact: true, Disabled: v.isCatalogSaving(), Motion: env.Motion(c),
	}, func(parts uikit.ModalParts) {
		if len(refs) > 0 {
			uikit.Banner(c, locales.Named("gatewayReferencesRemain", "count", len(refs)), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: sessionAlertIcon})
			groupTitles := gatewayRefGroups()
			ui.Column(c).FillWidth().Padding(4).Radius(t.Radius.Lift).Border(t.Size.Divider, uikit.Color(t.Color.Border.Subtle)).Children(func() {
				for index, ref := range refs {
					ref.detail = groupTitles[ref.kind]
					v.gatewayReferenceRow(c.Key(index), t, snap, ref, false)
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
			uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: len(refs) > 0}, func() { v.deleteGateway(d) })
	})
}

func (v *View) gatewayEditDialog(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, d *gatewayDraft) {
	title := locales.T("messageAddGateway")
	if d.editing {
		title = locales.T("messageEditGateway2")
	}
	dirty := d.inputValues() != d.initial || d.passwordChanged || d.clearPassword
	result := uikit.Modal(c.Key(d.value.ID), &v.open, uikit.ModalProps{
		Controller: &d.modal, Title: title, Dirty: dirty, Disabled: v.isCatalogSaving(),
		CloseKey: "gateway-close", CloseLabel: locales.T("messageCloseGatewaySettings"), Motion: env.Motion(c),
		Header: func(uikit.ModalParts) {
			ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Key("gateway-header-" + d.value.Kind).Shrink(0).
					Transition(ui.ElementTransition{Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}).Children(func() {
					gatewayKindTile(c, t, d.value.Kind, t.Size.ModalIconTile, t.Size.Icon, t.Radius.RailButton)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).PaddingEnd(t.Size.ControlMd).Children(func() {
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
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain}).Padding(0, 12).OnClick(parts.RequestDismiss)
				uikit.Button(c, locales.T("commonSave"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: d.wg.importing}).
					Padding(0, 12).Shrink(0).OnClick(func() { v.saveGateway(d) })
			})
		},
	}, func(parts uikit.ModalParts) {
		modalScrollBody(c, t, parts, "gateway-form-scroll", &d.scroll, locales.T("messageGatewayFormScrollbar"), func() {
			kind := slices.Index(gatewayKinds, d.value.Kind)
			if kind < 0 {
				kind = 0
			}
			ui.Column(c).FillWidth().Shrink(0).Padding(0, 24, 8, 24).Children(func() {
				uikit.Segmented(c.Key("gateway-kind"), &kind, []uikit.SegItem{
					{Label: "SSH", IconSVG: terminalIcon}, {Label: "Socks5", IconSVG: globeIcon}, {Label: "WireGuard", IconSVG: routeIcon},
				}, uikit.SegmentedProps{Motion: env.Motion(c), Label: locales.T("messageGatewayType"), Fill: true, Cards: true, SelectedIconTone: uikit.ToneAccent})
			})
			if gatewayKinds[kind] != d.value.Kind {
				d.value.Kind, d.errorText = gatewayKinds[kind], locales.Text{}
				if d.value.Kind == "wireguard" {
					d.value.UpstreamID = ""
				}
			}
			uikit.FormSection(c, "", func() { v.gatewayDraftFields(c, env, t, snap, d) }).Padding(8, 24, 16, 24)
		})
	})
	if result.Submit {
		v.saveGateway(d)
	}
}

func (v *View) gatewayDraftFields(c *ui.Context, env host.ThemeEnv, t *theme.Theme, snap svccatalog.Snapshot, d *gatewayDraft) {
	uikit.FormRow(c, locales.T("commonName"), uikit.FormRowProps{Key: "name"}, func() ui.Element {
		return uikit.Input(c, &d.value.Name, uikit.InputProps{Label: locales.T("messageGatewayName"), Placeholder: locales.T("messageForExampleBastionHk")})
	})
	loops := func(edit func(*svccatalog.GatewayRecord)) bool {
		candidate := d.value.Clone()
		edit(&candidate)
		var loop *svccatalog.GatewayLoopError
		_, err := v.catalog().GatewayChain(candidate.ID, &candidate)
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
			if loops(func(g *svccatalog.GatewayRecord) { g.SSHProfileID = h.ID }) {
				opt.Detail, opt.Disabled = locales.T("messageWouldCreateARoutingLoop"), true
			}
			options = append(options, opt)
		}
		uikit.FormRow(c, locales.T("messageSshHost"), uikit.FormRowProps{Key: "ssh-host", Help: locales.T("messageUsesThisHostSAddressAuthenticationAndKeepaliveSettingsItsInitialCommandIs")}, func() ui.Element {
			return uikit.Select(c, &d.value.SSHProfileID, options, uikit.SelectProps{Motion: env.Motion(c), Label: locales.T("messageSshHost"), Placeholder: locales.T("messageSelectASavedSshHost")})
		})
		uikit.FormRow(c, locales.T("messageUpstreamGateway"), uikit.FormRowProps{Key: "upstream", Help: locales.T("messageAnSshGatewayUsesItsSourceHostSGatewayRouteJustLikeA")}, func() ui.Element {
			return ui.Row(c).FillWidth().Height(t.Size.Control).Gap(6).AlignItems(ui.Center).Children(func() {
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
	default:
		if d.value.SOCKS == nil {
			d.value.SOCKS = &profile.SOCKSGateway{Port: 1080}
		}
		uikit.FormRow(c, locales.T("messageProxyAddress"), uikit.FormRowProps{Key: "socks-address"}, func() ui.Element {
			return ui.Row(c).FillWidth().Gap(8).Children(func() {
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
			if loops(func(candidate *svccatalog.GatewayRecord) { candidate.UpstreamID = g.ID }) {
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
	if d.value.WG == nil {
		d.value.WG = &wggateway.Config{MTU: 1420}
		d.wg = newWireguardDraft(*d.value.WG)
	}
	uikit.FormRow(c, "WireGuard", uikit.FormRowProps{Key: "wg-import", Help: locales.T("wgUserSpace")}, func() ui.Element {
		return uikit.Button(c, locales.T("wgImport"), uikit.ButtonProps{Disabled: d.wg.importing}).OnClick(func() { v.importWireguard(d) })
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
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		var (
			config     *wggateway.Config
			credential wggateway.Credential
			err        error
		)
		file, openErr := os.Open(path)
		if openErr != nil {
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
		if ctx.Err() != nil {
			credential.PrivateKey, credential.PresharedKey = "", ""
			return
		}
		v.runOnUI(func() {
			defer func() { credential.PrivateKey, credential.PresharedKey = "", "" }()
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
			if config != nil {
				d.value.WG, d.wg = config, newWireguardDraft(*config)
				d.wg.private, d.wg.psk, d.wg.removePSK = credential.PrivateKey, credential.PresharedKey, credential.PresharedKey == ""
				d.errorText = locales.Text{}
				if strings.TrimSpace(d.value.Name) == "" {
					d.value.Name = name
				}
			}
			v.notifyDirty()
		})
	})
}

func (v *View) gatewayRoutePreview(c *ui.Context, t *theme.Theme, d *gatewayDraft) ui.Element {
	chain, err := []svccatalog.GatewayRecord{d.value}, error(nil)
	if d.value.Kind != "ssh" || d.value.SSHProfileID != "" {
		preview := d.value.Clone()
		chain, err = v.catalog().GatewayChain(preview.ID, &preview)
	}
	if err != nil {
		return ui.Row(c).FillWidth().Gap(6).Padding(8, 10).AlignItems(ui.Center).
			Radius(t.Radius.Control).Background(uikit.Color(t.Color.Danger.Subtle)).Children(func() {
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
	g := d.value.Clone()
	switch g.Kind {
	case "ssh":
		g.SOCKS, g.WG, g.UpstreamID = nil, nil, ""
		g.Name = strings.TrimSpace(g.Name)
		changes, err := v.catalog().PrepareDeleteGatewaySecrets(g.ID)
		if err != nil {
			d.errorText = locales.ErrorText(err)
			v.notifyDirty()
			return
		}
		v.commitGatewaySave(d, g, changes)
	case "wireguard":
		if g.WG == nil {
			g.WG = &wggateway.Config{MTU: 1420}
		}
		input := svccatalog.WireGuardSaveInput{
			ID:                 g.ID,
			Name:               g.Name,
			Endpoint:           g.WG.Endpoint,
			PublicKey:          g.WG.PublicKey,
			ClientPublicKey:    g.WG.ClientPublicKey,
			Addresses:          d.wg.addresses,
			AllowedIPs:         d.wg.allowed,
			DNS:                d.wg.dns,
			MTU:                d.wg.mtu,
			Keepalive:          d.wg.keepalive,
			ListenPort:         d.wg.listenPort,
			CredentialRevision: g.WG.CredentialRevision,
			PrivateKey:         d.wg.private,
			PresharedKey:       d.wg.psk,
			RemovePresharedKey: d.wg.removePSK,
		}
		d.wg.importing = true
		v.notifyDirty()
		ctx := v.baseContext()
		cat := v.catalog()
		v.workers.Go(func() {
			prepared, items, err := cat.PrepareWireGuardGateway(ctx, input)
			defer func() {
				for _, item := range items {
					clear(item.Data)
				}
			}()
			var changes *store.VaultChanges
			if err == nil {
				changes, err = cat.PrepareCatalogVaultChanges(items, []string{svccatalog.GatewayCredentialKey(prepared.ID)})
			}
			if ctx.Err() != nil {
				return
			}
			v.runOnUI(func() {
				if v.draft != d || !v.open {
					return
				}
				d.wg.importing = false
				if err != nil {
					d.errorText = locales.ErrorText(err)
					v.notifyDirty()
					return
				}
				v.commitGatewaySave(d, prepared, changes)
			})
		})
	default:
		if g.SOCKS == nil {
			g.SOCKS = &profile.SOCKSGateway{Port: 1080}
		}
		port, _ := strconv.Atoi(d.port)
		username := g.SOCKS.Username
		if d.auth == 0 {
			username = ""
		}
		prepared, items, deleted, err := svccatalog.PrepareSOCKSGateway(svccatalog.SOCKSSaveInput{
			ID:              g.ID,
			Name:            g.Name,
			UpstreamID:      g.UpstreamID,
			Address:         g.SOCKS.Address,
			Port:            port,
			Username:        username,
			Password:        d.password,
			PasswordSaved:   g.SOCKS.PasswordSaved,
			PasswordRev:     g.SOCKS.PasswordRevision,
			PasswordChanged: d.passwordChanged,
			ClearPassword:   d.clearPassword,
		})
		defer func() {
			for _, item := range items {
				clear(item.Data)
			}
		}()
		if err != nil {
			d.errorText = locales.ErrorText(err)
			v.notifyDirty()
			return
		}
		changes, err := v.catalog().PrepareCatalogVaultChanges(items, deleted)
		if err != nil {
			d.errorText = locales.ErrorText(err)
			v.notifyDirty()
			return
		}
		v.commitGatewaySave(d, prepared, changes)
	}
}

func (v *View) commitGatewaySave(d *gatewayDraft, g svccatalog.GatewayRecord, changes *store.VaultChanges) {
	v.commitCatalogMutation(changes, func() error {
		_, err := v.catalog().UpsertGateway(g)
		return err
	}, func(err error) {
		if err != nil {
			d.errorText = locales.ErrorText(err)
			return
		}
		v.cancelGatewayTest()
		v.clearTestResults()
		v.selectGateway(g.ID)
		d.password, d.wg.private, d.wg.psk = "", "", ""
		d.modal.Close()
	})
}

func (v *View) deleteGateway(d *gatewayDraft) {
	if d == nil || v.isCatalogSaving() {
		return
	}
	snap := v.syncSnapshot()
	if len(v.gatewayReferences(snap, d.value.ID)) > 0 {
		d.errorText = locales.Key("messageTheGatewayIsStillReferenced")
		v.notifyDirty()
		return
	}
	changes, err := v.catalog().PrepareDeleteGatewaySecrets(d.value.ID)
	if err != nil {
		d.errorText = locales.ErrorText(err)
		v.notifyDirty()
		return
	}
	id := d.value.ID
	v.commitCatalogMutation(changes, func() error {
		_, err := v.catalog().DeleteGateway(id)
		return err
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
