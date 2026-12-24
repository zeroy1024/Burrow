package settingsview

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/extension"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type extensionPage struct {
	operationGeneration uint64
	togglingID          string
	cancel              context.CancelFunc
	confirm             *extensionConfirmation
	loaded              bool
	pending             chan extensionUsageResult
	revision            uint64
	usage               map[string]app.ExtensionImpact
}

type extensionUsageResult struct {
	counts map[string]app.ExtensionImpact
	err    error
}

type extensionConfirmation struct {
	info   app.ExtensionInfo
	impact app.ExtensionImpact
	modal  uikit.ModalController
	err    locales.Text
}

func (p *extensionPage) dismissConfirmation() {
	if p.confirm != nil {
		p.confirm.modal.Close()
		p.confirm = nil
	}
}

func (v *View) loadExtensionUsage() {
	p := &v.extensions
	if p.pending != nil {
		select {
		case result := <-p.pending:
			p.pending = nil
			p.usage = result.counts
			if result.err != nil {
				v.showToast(nil, desktophost.Toast{
					ID:         "extensions-usage-error",
					Tone:       uikit.ToneDanger,
					TitleText:  locales.Key("extensionsTitle"),
					DetailText: locales.ErrorText(result.err),
				})
			}
		default:
			return
		}
	}
	if v.deps.App == nil || !v.businessReady() || p.loaded && p.revision == v.catalogRev {
		return
	}
	ready := make(chan extensionUsageResult, 1)
	p.loaded, p.revision, p.pending = true, v.catalogRev, ready
	v.workers.Go(func() {
		usage, err := v.deps.App.ExtensionUsage(v.appCtx())
		ready <- extensionUsageResult{counts: usage, err: err}
		v.invalidate()
	})
}

func (v *View) setExtensionEnabled(id string, enabled bool) {
	p := &v.extensions
	if p.togglingID != "" || v.deps.App == nil || !v.businessReady() {
		return
	}
	p.operationGeneration++
	generation := p.operationGeneration
	p.togglingID = id
	if p.confirm != nil && p.confirm.info.ID == id {
		p.confirm.err = locales.Text{}
	}
	ctx, cancel := context.WithCancel(v.appCtx())
	p.cancel = cancel
	v.workers.Go(func() {
		defer cancel()
		err := v.deps.App.SetExtensionEnabled(ctx, id, enabled)
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		v.runOnUI(func() {
			if generation != p.operationGeneration {
				return
			}
			p.togglingID = ""
			p.cancel = nil
			p.loaded = false
			if err != nil {
				if p.confirm != nil && p.confirm.info.ID == id {
					p.confirm.err = locales.ErrorText(err)
				} else {
					v.showToast(nil, desktophost.Toast{
						ID:         "extensions-toggle-error-" + id,
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("extensionsTitle"),
						DetailText: locales.ErrorText(err),
					})
				}
			} else if p.confirm != nil && p.confirm.info.ID == id {
				p.confirm.modal.Close()
			}
			v.invalidate()
		})
	})
	v.invalidate()
}

func extensionUsageText(impact app.ExtensionImpact) string {
	var parts []string
	if impact.DefaultGateway {
		parts = append(parts, locales.T("extensionDefaultGatewayBadge"))
	}
	if impact.Gateways > 0 {
		parts = append(parts, locales.Named("pluginGateways", "count", impact.Gateways))
	}
	if impact.Hosts > 0 {
		parts = append(parts, locales.Named("pluginHosts", "count", impact.Hosts))
	}
	if impact.Sites > 0 {
		parts = append(parts, locales.Named("pluginSites", "count", impact.Sites))
	}
	return strings.Join(parts, " · ")
}

func extensionDetail(info app.ExtensionInfo) string {
	var desc string
	switch info.ID {
	case extension.WireGuard:
		desc = locales.T("pluginWGDetail")
	case extension.EasyTier:
		desc = locales.T("pluginETDetail")
	case extension.ZeroTier:
		desc = locales.T("pluginZTDetail")
	case extension.Tailscale:
		desc = locales.T("pluginTSDetail")
	case extension.JumpServer:
		desc = locales.T("pluginJMSDetail")
	}
	if info.Active > 0 {
		active := locales.Named("extensionActiveCount", "count", info.Active)
		if desc == "" {
			return active
		}
		return active + " · " + desc
	}
	return desc
}

func (v *View) extensionSettings(c *ui.Context) {
	if v.deps.App == nil {
		return
	}
	v.loadExtensionUsage()
	p := &v.extensions
	available := v.deps.App.Extensions()
	busy := p.togglingID != "" || !v.businessReady()

	var disabledWithConfig []string
	var disabledDefault string
	for _, info := range available {
		impact := p.usage[info.ID]
		if !info.Enabled && (impact.Gateways > 0 || impact.Hosts > 0 || impact.Sites > 0 || impact.DefaultGateway) {
			if impact.DefaultGateway && disabledDefault == "" {
				disabledDefault = info.Name
			}
			disabledWithConfig = append(disabledWithConfig, info.Name)
		}
	}
	if disabledDefault != "" {
		uikit.Banner(c, locales.Named("extensionDefaultGatewayDisabled", "name", disabledDefault), uikit.BannerProps{
			Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle),
		})
	} else if len(disabledWithConfig) > 0 {
		uikit.Banner(c, locales.Named("extensionRequired", "names", strings.Join(disabledWithConfig, ", ")), uikit.BannerProps{
			Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle),
		})
	}

	groups := []struct {
		category app.ExtensionCategory
		title    string
	}{
		{extension.CategoryNetwork, locales.T("gatewayTunnelsAndNetworks")},
		{extension.CategoryBastion, locales.T("extensionsCategoryBastion")},
	}
	for _, group := range groups {
		var rows []app.ExtensionInfo
		for _, info := range available {
			if info.Category != group.category {
				continue
			}
			if !v.SettingMatches(info.Name, group.title) && !v.SettingMatches(info.Name, extensionDetail(info)) {
				continue
			}
			rows = append(rows, info)
		}
		if len(rows) == 0 {
			continue
		}
		v.renderSettingsGroup(c, uikit.SettingsGroupProps{Key: string(group.category), Title: group.title}, func() {
			for i, info := range rows {
				v.extensionRow(c, info, busy, i != 0)
			}
		})
	}
}

func (v *View) extensionRow(c *ui.Context, info app.ExtensionInfo, busy, divider bool) {
	p := &v.extensions
	t := v.palette()
	motion := v.motion(c)
	impact := p.usage[info.ID]
	uikit.SettingsRow(c, uikit.SettingsRowProps{Key: info.ID, Gap: t.Space.MD, Divider: divider}).Children(func() {
		if v.deps.ExtensionIcon != nil {
			ui.Box(c).Size(t.Size.ExtensionIcon, t.Size.ExtensionIcon).Shrink(0).Center().Children(func() { v.deps.ExtensionIcon(c, info.ID) })
		}
		ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
			uikit.Text(c, info.Name, uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Text(c, extensionDetail(info), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).FillWidth()
			if usage := extensionUsageText(impact); usage != "" {
				uikit.Text(c, usage, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
			}
		})
		enabled := info.Enabled
		sw := uikit.Switch(c.Key("ext-switch-"+info.ID), &enabled, uikit.ToggleProps{
			Label:    info.Name,
			Disabled: busy,
			Motion:   motion,
		}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(info.Name)
		if sw.Changed() {
			if enabled {
				v.setExtensionEnabled(info.ID, true)
				return
			}
			if info.Active > 0 || impact.DefaultGateway || impact.Gateways > 0 || impact.Hosts > 0 || impact.Sites > 0 {
				v.extensions.confirm = &extensionConfirmation{info: info, impact: impact}
				v.invalidate()
				return
			}
			v.setExtensionEnabled(info.ID, false)
		}
	})
}

func (v *View) extensionDialog(c *ui.Context) {
	d := v.extensions.confirm
	if d == nil {
		return
	}
	toggling := v.extensions.togglingID == d.info.ID
	open, submit := true, false
	result := uikit.Modal(c.Key("extension-dialog").Key(d), &open, uikit.ModalProps{
		Controller:      &d.modal,
		Centered:        true,
		Title:           locales.Named("extensionDisableTitle", "name", d.info.Name),
		Width:           v.palette().Size.CredentialModal,
		Disabled:        toggling,
		DismissDisabled: toggling,
		Motion:          v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Justify(ui.End).Children(func() {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: toggling}).OnClick(parts.RequestDismiss)
				submit = uikit.Button(c, locales.T("extensionDisableAction"), uikit.ButtonProps{
					Variant: uikit.ButtonDanger,
					Loading: toggling,
					Motion:  v.motion(c),
				}).Clicked()
			})
		},
	}, func(uikit.ModalParts) {
		uikit.ModalBody(c).Children(func() {
			uikit.Text(c, locales.T("extensionDisableKeep"), uikit.TextProps{Tone: uikit.ToneSecondary}).FillWidth()
			if d.impact.DefaultGateway {
				uikit.Banner(c, locales.Named("extensionDefaultGatewayDisabled", "name", d.info.Name), uikit.BannerProps{
					Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle),
				})
			}
			if d.info.Active > 0 {
				uikit.Text(c, locales.Named("extensionDisableDisconnect", "count", d.info.Active), uikit.TextProps{Tone: uikit.ToneWarning}).FillWidth()
			}
			if usage := extensionUsageText(d.impact); usage != "" {
				uikit.Text(c, usage, uikit.TextProps{Style: uikit.TextBodyStrong})
			}
			if !d.err.Empty() {
				uikit.Banner(c, d.err.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
			}
		})
	})
	if submit && !toggling && !result.Closing && !result.Dismissed {
		v.setExtensionEnabled(d.info.ID, false)
	}
	if result.Dismissed && !toggling {
		v.extensions.confirm = nil
	}
}
