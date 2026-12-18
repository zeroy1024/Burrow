package settingsview

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

type pluginPage struct {
	operationGeneration uint64
	filter              int
	id, action          string
	cancel              context.CancelFunc
	confirm             *pluginConfirmation
	loaded              bool
	pending             chan pluginUsage
	revision            uint64
	usage               map[string]app.PluginImpact
	err, usageErr       locales.Text
}

type pluginUsage struct {
	counts map[string]app.PluginImpact
	err    error
}

type pluginConfirmation struct {
	discard       func()
	custom        func(*ui.Context)
	info          app.PluginInfo
	action, label string
	modal         uikit.ModalController
}

func (v *View) loadPluginUsage() {
	p := &v.plugins
	if p.pending != nil {
		select {
		case result := <-p.pending:
			p.pending = nil
			p.usage, p.usageErr = result.counts, locales.ErrorText(result.err)
		default:
			return
		}
	}
	if v.deps.App == nil || !v.businessReady() || p.loaded && p.revision == v.catalogRev {
		return
	}
	ready := make(chan pluginUsage, 1)
	p.loaded, p.revision, p.pending = true, v.catalogRev, ready
	v.workers.Go(func() {
		usage, err := v.deps.App.PluginUsage(v.appCtx())
		ready <- pluginUsage{usage, err}
		v.invalidate()
	})
}

func (v *View) pluginOperation(id, action, path string) {
	v.pluginRequest(id, action, path, nil)
}
func (v *View) pluginRequest(id, action, path string, accepted *app.PluginReview) {
	p := &v.plugins
	if p.action != "" || v.deps.App == nil || !v.businessReady() {
		return
	}
	p.operationGeneration++
	generation := p.operationGeneration
	p.id, p.action, p.err = id, action, locales.Text{}
	ctx, cancel := context.WithCancel(v.appCtx())
	p.cancel = cancel
	v.workers.Go(func() {
		defer cancel()
		var err error
		if accepted == nil {
			err = v.deps.App.PluginOperation(ctx, id, action, path)
		} else {
			err = v.deps.App.ConfirmPlugin(ctx, id, action, path, *accepted)
		}
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		v.runOnUI(func() {
			var review *app.PluginReview
			errors.As(err, &review)
			if generation != p.operationGeneration || !v.businessReady() {
				if review != nil {
					review.Discard()
				}
				if generation == p.operationGeneration {
					p.id, p.action, p.cancel = "", "", nil
				}
				return
			}
			if review != nil {
				v.permissionDialog(*review, action, func() { v.pluginRequest(id, action, path, review) })
				err = nil
			}
			p.id, p.action, p.err = "", "", locales.ErrorText(err)
			p.cancel = nil
			v.invalidate()
		})
	})
	v.invalidate()
}

func (v *View) choosePlugin() {
	if v.deps.Dialogs == nil || v.plugins.action != "" {
		return
	}
	v.plugins.action = "choose"
	v.deps.Dialogs.OpenFileAsync(v.appCtx(), desktophost.OpenFileOptions{
		Title: locales.T("pluginImport"), Filters: []desktophost.FileFilter{{Name: locales.T("pluginFile"), Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		v.plugins.action = ""
		v.plugins.err = locales.ErrorText(err)
		if path != "" && err == nil {
			v.pluginOperation("", "import", path)
		}
		v.invalidate()
	})
}

func pluginUsageText(impact app.PluginImpact) string {
	var parts []string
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

func (v *View) pluginSettings(c *ui.Context) {
	if v.deps.App == nil {
		return
	}
	v.loadPluginUsage()
	p := &v.plugins
	motion := v.motion(c)
	available := v.deps.App.Plugins()
	errLoad := v.deps.App.PluginLoadError()
	busy := p.action != "" || !v.businessReady() || errLoad != nil
	for _, err := range []locales.Text{locales.ErrorText(errLoad), p.err, p.usageErr} {
		if !err.Empty() {
			uikit.Banner(c, err.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
	}
	if err := v.deps.App.PluginCatalogError(); err != nil && p.err.Empty() {
		uikit.Banner(c, locales.ErrorText(err).String(), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
	}
	var missing []string
	for _, info := range available {
		if (!info.Enabled || info.Broken) && p.usage[info.ID] != (app.PluginImpact{}) {
			missing = append(missing, info.Name)
		}
	}
	if len(missing) > 0 {
		uikit.Banner(c, locales.Named("pluginRequired", "names", strings.Join(missing, ", ")), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		uikit.Segmented(c.Key("plugin-filter"), &p.filter, uikit.SegmentItems([]string{locales.T("pluginAll"), locales.T("pluginInstalled"), locales.T("pluginUpdates")}), uikit.SegmentedProps{Label: locales.T("pluginsTitle"), Size: uikit.SizeSm, Motion: motion})
		ui.Spacer(c)
		if p.cancel != nil {
			uikit.Progress(c, uikit.ProgressProps{Value: -1, Motion: motion, Label: locales.T("messageProcessing")}).Width(100)
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Size: uikit.SizeSm, Motion: motion}).OnClick(p.cancel)
			return
		}
		uikit.Button(c, locales.T("pluginImport"), uikit.ButtonProps{Icon: uikit.IconUpload, Size: uikit.SizeSm, Disabled: busy || v.deps.Dialogs == nil, Loading: p.action == "import", Motion: motion}).OnClick(v.choosePlugin)
		uikit.Button(c, locales.T("pluginRefresh"), uikit.ButtonProps{Icon: uikit.IconRefresh, Size: uikit.SizeSm, Disabled: busy, Loading: p.action == "refresh", Motion: motion}).OnClick(func() { v.pluginOperation("", "refresh", "") })
	})
	visible := 0
	for _, group := range []struct {
		title    string
		networks bool
	}{
		{locales.T("gatewayTunnelsAndNetworks"), true}, {locales.T("pluginRemote"), false},
	} {
		var rows []app.PluginInfo
		for _, info := range available {
			network := info.ID != "rdp" && info.ID != "vnc" && info.ID != "jumpserver"
			if group.networks != network || p.filter == 1 && !info.Installed || p.filter == 2 && !info.Update {
				continue
			}
			rows = append(rows, info)
		}
		if len(rows) == 0 {
			continue
		}
		visible += len(rows)
		uikit.SettingsGroup(c, uikit.SettingsGroupProps{Key: group.title, Title: group.title}, func() {
			for i, info := range rows {
				v.pluginRow(c, info, busy, i != 0)
			}
		})
	}
	if visible == 0 {
		msg := locales.T("pluginsEmpty")
		if p.filter == 2 {
			msg = locales.T("pluginsNoUpdates")
		}
		uikit.EmptyMessage(c, msg, uikit.EmptySettingsSearch)
	}
}

func pluginDetail(info app.PluginInfo) string {
	state := locales.T("pluginReady")
	switch {
	case info.Broken:
		state = locales.T("pluginBroken")
	case !info.Installed:
		switch info.ID {
		case "jumpserver":
			state = locales.T("pluginJMSDetail")
		case "rdp":
			state = locales.T("pluginRDPDetail")
		case "vnc":
			state = locales.T("pluginVNCDetail")
		case "wireguard":
			state = locales.T("pluginWGDetail")
		case "easytier":
			state = locales.T("pluginETDetail")
		case "zerotier":
			state = locales.T("pluginZTDetail")
		case "tailscale":
			state = locales.T("pluginTSDetail")
		}
		if info.DownloadBytes > 0 {
			state += fmt.Sprintf(" · %.1f MiB", float64(info.DownloadBytes)/(1<<20))
		}
		return state
	case !info.Enabled:
		state = locales.T("pluginOff")
	case info.Running > 0:
		state = locales.Named("pluginRunning", "count", info.Running)
	}
	version := info.Version
	if info.Update && info.Version != info.Latest {
		version += " → " + info.Latest
	}
	return fmt.Sprintf("%s · %s · %.1f MiB", state, version, float64(info.Bytes)/(1<<20))
}

func (v *View) pluginRow(c *ui.Context, info app.PluginInfo, busy, divider bool) {
	p := &v.plugins
	motion := v.motion(c)
	uikit.SettingsRow(c, uikit.SettingsRowProps{Key: info.ID, Gap: 12, Divider: divider}).Children(func() {
		if v.deps.PluginIcon != nil {
			ui.Box(c).Size(32, 32).Shrink(0).Center().Children(func() { v.deps.PluginIcon(c, info.ID) })
		}
		ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(3).Children(func() {
			uikit.Text(c, info.Name, uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Text(c, pluginDetail(info), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).FillWidth()
			if usage := pluginUsageText(p.usage[info.ID]); usage != "" {
				uikit.Text(c, usage, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
			}
		})
		action, label := "install", locales.T("pluginInstall")
		variant := uikit.ButtonPrimary
		switch {
		case info.Broken:
			label = locales.T("pluginRepair")
		case info.NeedsConsent:
			action, label = "enable", locales.T("pluginEnable")
		case info.Update:
			label = locales.T("pluginUpdate")
		case info.Installed && !info.Enabled:
			action, label = "enable", locales.T("pluginEnable")
		case info.Installed:
			action, label, variant = "disable", locales.T("pluginDisable"), uikit.ButtonSecondary
		}
		unavailable := info.Unavailable && action == "install"
		if unavailable {
			label, variant = locales.T("pluginUnavailable"), uikit.ButtonSecondary
		}
		disabled := busy || info.Running != 0
		button := uikit.Button(c, label, uikit.ButtonProps{Size: uikit.SizeSm, Variant: variant, Motion: motion, Disabled: disabled || unavailable, Loading: p.id == info.ID && p.action == action}).OnClick(func() {
			if action == "disable" {
				v.confirmPlugin(info, action, label)
				return
			}
			v.pluginOperation(info.ID, action, "")
		})
		if info.Running != 0 {
			uikit.Tip(c, button, locales.T("pluginBusy"))
		} else if unavailable {
			uikit.Tip(c, button, locales.T("pluginNotListed"))
		}
		if info.Installed {
			var menu []uikit.MenuEntry
			if info.Update && !info.Broken {
				if info.Enabled {
					menu = append(menu, uikit.MenuEntry{ID: "disable", Label: locales.T("pluginDisable"), Icon: uikit.IconPower, OnChoose: func() { v.confirmPlugin(info, "disable", locales.T("pluginDisable")) }})
				} else {
					menu = append(menu, uikit.MenuEntry{ID: "enable", Label: locales.T("pluginEnable"), Icon: uikit.IconPower, OnChoose: func() { v.pluginOperation(info.ID, "enable", "") }})
				}
			}
			if info.Previous != "" {
				menu = append(menu, uikit.MenuEntry{ID: "rollback", Label: locales.Named("pluginReturnVersion", "version", info.Previous), Icon: uikit.IconRetry, OnChoose: func() { v.confirmPlugin(info, "rollback", locales.T("pluginRollback")) }})
			}
			menu = append(menu, uikit.MenuEntry{ID: "uninstall", Label: locales.T("pluginUninstall"), Icon: uikit.IconTrash, Danger: true, OnChoose: func() { v.confirmPlugin(info, "uninstall", locales.T("pluginUninstall")) }})
			for i := range menu {
				menu[i].Disabled = disabled
			}
			if !info.NeedsConsent {
				menu = append([]uikit.MenuEntry{v.permissionEntry(info.ID)}, menu...)
			}
			uikit.MenuOn(c, uikit.IconButton(c, uikit.IconSVG(uikit.IconMore), uikit.IconButtonProps{Label: locales.Named("pluginActions", "name", info.Name), Disabled: busy, Variant: uikit.IconOnGroup}), menu, motion)
		}
	})
}

func (v *View) confirmPlugin(info app.PluginInfo, action, label string) {
	v.plugins.confirm = &pluginConfirmation{info: info, action: action, label: label}
	v.invalidate()
}

func (v *View) pluginDialog(c *ui.Context) {
	d := v.plugins.confirm
	if d == nil {
		return
	}
	if d.custom != nil {
		d.custom(c)
		return
	}
	open, submit := true, false
	body := locales.T("pluginKeep")
	variant := uikit.ButtonDanger
	if d.action == "rollback" {
		body = locales.Named("pluginReturnVersion", "version", d.info.Previous)
		variant = uikit.ButtonPrimary
	}
	result := uikit.Modal(c.Key("plugin-dialog").Key(d), &open, uikit.ModalProps{
		Controller: &d.modal, Centered: true, Title: d.label + " " + d.info.Name, Width: v.palette().Size.CredentialModal, Motion: v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Justify(ui.End).Children(func() {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
				submit = uikit.Button(c, d.label, uikit.ButtonProps{Variant: variant}).Clicked()
			})
		},
	}, func(uikit.ModalParts) {
		uikit.ModalBody(c).Children(func() {
			uikit.Text(c, body, uikit.TextProps{Tone: uikit.ToneSecondary}).FillWidth()
			if usage := pluginUsageText(v.plugins.usage[d.info.ID]); usage != "" {
				uikit.Text(c, usage, uikit.TextProps{Style: uikit.TextBodyStrong})
			}
		})
	})
	if submit && !result.Closing && !result.Dismissed {
		d.modal.Close()
		v.pluginOperation(d.info.ID, d.action, "")
	}
	if result.Dismissed {
		v.plugins.confirm = nil
	}
}
