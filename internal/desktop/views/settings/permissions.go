package settingsview

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func permissionLabel(key string) string {
	k, value, _ := strings.Cut(key, " ")
	var label string
	switch k {
	case "network":
		label = locales.T("pluginAccessNetwork")
	case "credentials":
		label = locales.T("pluginAccessCredentials")
	case "tunnel":
		label = locales.T("pluginAccessTunnel")
	case "temporary":
		label = locales.T("pluginAccessTemporary")
	case "identity":
		label = locales.T("pluginAccessIdentity")
	case "route":
		label = locales.T("pluginAccessRoute")
	case "challenge":
		label = locales.T("pluginAccessChallenge")
	case "assets":
		label = locales.T("pluginAccessAssets")
	case "terminal":
		label = locales.T("pluginAccessTerminal")
	case "display":
		label = locales.T("pluginAccessDisplay")
	case "input":
		label = locales.T("pluginAccessInput")
	case "clipboard":
		label = locales.T("pluginAccessClipboard")
	case "certificate":
		label = locales.T("pluginAccessCertificate")
	case "files":
		label = locales.T("pluginAccessFiles")
	case "process":
		label = locales.T("pluginAccessProcess")
	case "unknown":
		label = locales.T("pluginAccessUnknown")
	case "other":
		label = locales.T("pluginAccessOther")
	default:
		return key
	}
	return strings.TrimSpace(label + " " + value)
}

func (v *View) permissionEntry(id string) uikit.MenuEntry {
	return uikit.MenuEntry{ID: "permissions", Label: locales.T("pluginDetails"), Icon: uikit.IconShield, OnChoose: func() {
		r, err := v.deps.App.PluginDetails(id)
		if err != nil {
			v.plugins.err = locales.ErrorText(err)
			return
		}
		v.permissionDialog(r, "", nil)
	}}
}

type permissionGroup struct {
	title   string
	icon    uikit.IconName
	entries []string
}

// Group by purpose while keeping every declared scope, including unfamiliar ones.
func permissionGroups(declared []string) []permissionGroup {
	var groups []permissionGroup
	for _, entry := range declared {
		key, _, _ := strings.Cut(entry, " ")
		var title string
		var icon uikit.IconName
		switch key {
		case "credentials", "challenge", "certificate":
			title, icon = locales.T("pluginAccessAuthGroup"), uikit.IconKey
		case "network", "tunnel", "route":
			title, icon = locales.T("pluginAccessNetworkGroup"), uikit.IconGlobe
		case "display", "terminal", "input", "assets":
			title, icon = locales.T("pluginAccessSessionGroup"), uikit.IconLaptop
		case "clipboard":
			title, icon = locales.T("pluginAccessClipboardGroup"), uikit.IconCopy
		case "temporary", "identity":
			title, icon = locales.T("pluginAccessStorageGroup"), uikit.IconFolderLock
		default:
			title, icon = locales.T("pluginAccessOtherGroup"), uikit.IconShield
		}
		idx := slices.IndexFunc(groups, func(g permissionGroup) bool { return g.title == title })
		if idx < 0 {
			idx = len(groups)
			groups = append(groups, permissionGroup{title: title, icon: icon})
		}
		groups[idx].entries = append(groups[idx].entries, entry)
	}
	return groups
}

func permissionList(c *ui.Context, declared []string) {
	if len(declared) == 0 {
		uikit.Text(c, locales.T("pluginNoAccess"), uikit.TextProps{Tone: uikit.ToneSecondary})
		return
	}
	uikit.SettingsGroupBody(c).Children(func() {
		for i, g := range permissionGroups(declared) {
			uikit.SettingsRow(c, uikit.SettingsRowProps{Key: g.icon, Gap: 12, Divider: i > 0}).Children(func() {
				uikit.Icon(c, g.icon, uikit.IconProps{Size: uikit.SizeMd, Tone: uikit.ToneAccent})
				ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(3).Children(func() {
					uikit.Text(c, g.title, uikit.TextProps{Style: uikit.TextBodyStrong})
					for _, entry := range g.entries {
						key, target, _ := strings.Cut(entry, " ")
						uikit.Text(c, permissionLabel(key), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).FillWidth()
						if target != "" {
							uikit.Text(c, target, uikit.TextProps{Style: uikit.TextMono}).FillWidth()
						}
					}
				})
			})
		}
	})
}

func scanSummary(keys []string) string {
	var names []string
	for _, key := range keys {
		switch key {
		case "network":
			names = append(names, locales.T("pluginScanNetwork"))
		case "clipboard":
			names = append(names, locales.T("pluginScanClipboard"))
		default:
			names = append(names, permissionLabel(key))
		}
	}
	return strings.Join(names, " · ")
}

func (v *View) permissionDialog(r app.PluginReview, action string, confirm func()) {
	d := &pluginConfirmation{discard: r.Discard}
	showDigest := false
	d.custom = func(c *ui.Context) {
		open, agree := true, false
		title := locales.T("pluginDetails")
		if confirm != nil {
			title = locales.T("pluginReviewTitle")
		}
		subtitle := r.Name + " · " + r.Version
		if !strings.EqualFold(r.Name, r.ID) {
			subtitle += " · " + r.ID
		}
		result := uikit.Modal(c.Key("plugin-dialog").Key(d), &open, uikit.ModalProps{
			Controller: &d.modal, Centered: true, Title: title, Subtitle: subtitle,
			Icon: uikit.IconSVG(uikit.IconShield), Width: v.palette().Size.Modal, Motion: v.motion(c),
			Footer: func(parts uikit.ModalParts) {
				uikit.ModalFooter(c).Justify(ui.End).Children(func() {
					if confirm == nil {
						uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
						return
					}
					uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
					label := locales.T("pluginAgree")
					if action == "enable" {
						label = locales.T("pluginAllow")
					}
					agree = uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked()
				})
			}}, func(uikit.ModalParts) {
			uikit.ModalBody(c).Children(func() {
				_, height := c.Size()
				ui.Scroll(c).FillWidth().MaxHeight(max(100, height-280)).Children(func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						heading := func(s string) { uikit.Text(c, s, uikit.TextProps{Style: uikit.TextBodyStrong}).FillWidth() }
						line := func(s string) { uikit.Text(c, s, uikit.TextProps{Style: uikit.TextSmall}).FillWidth() }
						if r.Legacy {
							uikit.Banner(c, locales.T("pluginLegacy"), uikit.BannerProps{Tone: uikit.ToneWarning})
						}
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							heading(locales.T("pluginDeclared"))
							if confirm != nil && len(r.Declared) > 0 {
								uikit.Text(c, locales.T("pluginReviewNote"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).FillWidth()
							}
						})
						permissionList(c, r.Declared)
						if confirm == nil {
							heading(locales.T("pluginObserved"))
							line(locales.T("pluginObserveNote"))
							if r.AuditError {
								line(locales.T("pluginAuditError"))
							}
							if len(r.Uses) == 0 {
								line(locales.T("pluginNoUse"))
							}
							var keys []string
							for k := range r.Uses {
								keys = append(keys, k)
							}
							slices.Sort(keys)
							for _, k := range keys {
								u := r.Uses[k]
								stamp := func(label string, t int64) {
									if t != 0 {
										line(permissionLabel(k) + " · " + label + " " + time.Unix(t, 0).Local().Format("2006-01-02 15:04:05"))
									}
								}
								stamp(locales.T("pluginLastUse"), u.Last)
								stamp(locales.T("pluginDenied"), u.Denied)
							}
						}
						if len(r.Detected) > 0 {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								line(locales.T("pluginScan") + " · " + scanSummary(r.Detected))
								uikit.Text(c, locales.T("pluginScanNote"), uikit.TextProps{Tone: uikit.ToneSecondary, Style: uikit.TextFootnote}).FillWidth()
							})
						}
						uikit.Disclosure(c.Key("digest"), &showDigest, uikit.DisclosureProps{Title: locales.T("pluginIntegrity"), TitleStyle: uikit.TextSmall, Meta: "SHA-256", Motion: v.motion(c)}, func() {
							line(locales.T("pluginManifestDigest"))
							fingerprint := r.Revision
							if len(fingerprint) == 64 {
								fingerprint = fingerprint[:32] + "\n" + fingerprint[32:]
							}
							uikit.Text(c, fingerprint, uikit.TextProps{Style: uikit.TextMono}).FillWidth()
						})
					})
				})
			})
		})
		if agree && !result.Closing && !result.Dismissed && v.businessReady() {
			d.discard = nil
			d.modal.Close()
			confirm()
		}
		if result.Dismissed && v.plugins.confirm == d {
			v.plugins.dismissConfirmation()
		}
	}
	v.plugins.confirm = d
}

func (p *pluginPage) dismissConfirmation() {
	if p.confirm != nil && p.confirm.discard != nil {
		p.confirm.discard()
	}
	p.confirm = nil
}
