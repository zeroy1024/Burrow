package gatewayview

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type meshDraft struct {
	config profile.MeshConfig
	secret string
	reset  bool
}

func (d *gatewayDraft) initKind() {
	if d.value.Kind == "wireguard" && d.value.WG == nil {
		d.value.WG = &profile.WireGuardConfig{MTU: 1420}
		d.wg = newWireguardDraft(*d.value.WG)
	}
	if !profile.IsMesh(d.value.Kind) {
		d.value.Mesh = nil
		return
	}
	if d.meshes == nil {
		d.meshes = make(map[string]*meshDraft)
	}
	fields := d.meshes[d.value.Kind]
	if fields == nil {
		fields = &meshDraft{}
		if d.value.Mesh != nil {
			fields.config = *d.value.Mesh
		}
		d.meshes[d.value.Kind] = fields
	}
	d.value.Mesh = &fields.config
}

func (d *gatewayDraft) chooseKind(kind string) {
	if d.value.Kind == "socks5" {
		d.socksUpstream, d.value.UpstreamID = d.value.UpstreamID, ""
	}
	if kind == "socks5" {
		d.value.UpstreamID = d.socksUpstream
	}
	d.value.Kind, d.errorText = kind, locales.Text{}
	d.value.Mesh = nil
	d.initKind()
}

func (d *gatewayDraft) scrubSecrets() {
	d.password, d.wg.private, d.wg.psk = "", "", ""
	for _, fields := range d.meshes {
		fields.secret = ""
	}
}

func (d *gatewayDraft) meshFields(c *ui.Context) {
	fields := d.meshes[d.value.Kind]
	cfg := &fields.config
	field := func(key, label string, value *string, placeholder, help string) {
		uikit.FormRow(c, label, uikit.FormRowProps{Key: key, Help: help}, func() ui.Element {
			return uikit.Input(c, value, uikit.InputProps{Label: label, Placeholder: placeholder, Mono: true})
		})
	}
	password := func(key, label, help string) {
		if cfg.SecretSaved && !fields.reset {
			help = locales.T("meshKeepSecret")
		}
		uikit.FormRow(c, label, uikit.FormRowProps{Key: key, Help: help}, func() ui.Element {
			return uikit.PasswordInput(c, &fields.secret, uikit.InputProps{Label: label, Mono: true}).Root
		})
	}
	switch d.value.Kind {
	case "easytier":
		field("et-name", locales.T("meshNetworkName"), &cfg.NetworkName, "HomeLab", locales.T("meshFirstHop"))
		password("et-secret", locales.T("meshNetworkSecret"), locales.T("meshEasySecretHelp"))
		field("et-peers", locales.T("meshPeers"), &cfg.Peers, "tcp://node.example.com:11010", locales.T("meshPeersHelp"))
		field("et-address", locales.T("meshVirtualIP"), &cfg.IPv4, "10.144.0.3/24", locales.T("meshIPv4Help"))
	case "zerotier":
		field("zt-id", locales.T("meshNetworkID"), &cfg.NetworkID, "8056c2e21c000001", locales.T("meshZeroHelp"))
		uikit.FormRow(c, locales.T("meshNodeID"), uikit.FormRowProps{Key: "zt-local", Help: locales.T("meshZeroLimit")}, func() ui.Element {
			return uikit.Text(c, locales.T("meshZeroIdentity"), uikit.TextProps{Tone: uikit.ToneSecondary})
		})
	case "tailscale":
		field("ts-hostname", locales.T("meshHostname"), &cfg.Hostname, "burrow", locales.T("meshTailHostnameHelp"))
		field("ts-control", locales.T("meshControlServer"), &cfg.ControlURL, locales.T("meshDefaultControl"), locales.T("meshControlHelp"))
		password("ts-key", locales.T("meshAuthKey"), locales.T("meshAuthHelp"))
	}
	if cfg.CredentialRevision != "" && (d.value.Kind != "easytier" || cfg.SecretSaved) {
		label, help := locales.T("meshResetIdentity"), locales.T("meshResetHelp")
		if d.value.Kind == "easytier" {
			label, help = locales.T("meshClearSecret"), locales.T("meshClearHelp")
		}
		uikit.FormRow(c, locales.T("meshStoredData"), uikit.FormRowProps{Key: "reset-" + d.value.Kind, Help: help}, func() ui.Element {
			return uikit.Checkbox(c, &fields.reset, label)
		})
	}
}

type meshFact struct {
	label, value string
	mono         bool
}

func meshFacts(g app.GatewayRecord) []meshFact {
	m := g.Mesh
	if m == nil {
		return nil
	}
	var facts []meshFact
	add := func(label, value string, mono bool) { facts = append(facts, meshFact{label, value, mono}) }
	switch g.Kind {
	case "easytier":
		add(locales.T("meshNetworkName"), m.NetworkName, false)
		addr := m.IPv4
		if addr == "" {
			addr = locales.T("meshAutomatic")
		}
		add(locales.T("meshVirtualIP"), addr, m.IPv4 != "")
		add(locales.T("meshPeers"), m.Peers, true)
		if m.SecretSaved {
			add(locales.T("meshNetworkSecret"), locales.T("messageSavedInVault"), false)
		}
	case "zerotier":
		add(locales.T("meshNetworkID"), m.NetworkID, true)
	case "tailscale":
		add(locales.T("meshHostname"), gatewayEndpoint(app.CatalogSnapshot{}, g), true)
		ctrl := m.ControlURL
		if ctrl == "" {
			ctrl = locales.T("meshDefaultControl")
		}
		add(locales.T("meshControlServer"), ctrl, m.ControlURL != "")
		auth := locales.T("meshWebLogin")
		if m.SecretSaved {
			auth = locales.T("messageSavedInVault")
		}
		add(locales.T("meshAuthKey"), auth, false)
	}
	return facts
}

// Authentication is interactive only here. A connection requested by another
// client cannot open a browser on behalf of the desktop user.
func (v *View) liveTunnel(c *ui.Context, g app.GatewayRecord) {
	if g.Mesh == nil && g.WG == nil {
		return
	}
	status, ok := v.deps.App.GatewayTunnel(g.ID)
	if !ok {
		return
	}
	label := locales.T("meshConnecting")
	if status.State == app.TunnelOnline {
		label = locales.T("meshOnline")
	}
	if status.State == app.TunnelNeedsAuth {
		label = locales.T("meshAwaitApproval")
		if status.AuthURL != "" {
			label = locales.T("meshAwaitLogin")
		}
	}
	if status.NodeID != "" {
		label += " · " + locales.T("meshNodeID") + " " + status.NodeID
	}
	if len(status.VirtualIPs) > 0 {
		label += " · " + strings.Join(status.VirtualIPs, ", ")
	}
	ui.Row(c).Key("mesh-status").FillWidth().MarginTop(theme.SpaceSM).Gap(theme.SpaceSM).AlignItems(ui.Center).Role(ui.RoleStatus).Label(label).Children(func() {
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).Grow(1).MinWidth(0).Selectable()
		if status.AuthURL != "" && v.deps.OpenExternal != nil {
			uikit.Button(c, locales.T("meshWebLogin"), uikit.ButtonProps{Size: uikit.SizeSm, Variant: uikit.ButtonPrimary}).Shrink(0).OnClick(func() {
				open := v.deps.OpenExternal
				go func() {
					if err := open(status.AuthURL); err != nil {
						v.runOnUI(func() {
							if v.deps.Host != nil {
								v.deps.Host.ShowToast(host.Toast{TitleText: locales.Key("meshLoginFailed"), Tone: uikit.ToneDanger})
							}
						})
					}
				}()
			})
		}
	})
}
