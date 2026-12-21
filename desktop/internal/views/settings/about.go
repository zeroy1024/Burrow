package settingsview

import (
	"fmt"
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/desktop/assets"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

// DependencyNotice describes one open-source dependency shown on the About page.
type DependencyNotice struct {
	Key     string
	Name    locales.Text
	License string
	Text    string
}

const aboutAppIconMaxSide = 256

var defaultBurrowIcon = sync.OnceValue(func() *ui.Bitmap {
	bitmap, err := ui.DecodeBitmapScaled(assets.IconPNG, aboutAppIconMaxSide)
	if err != nil {
		panic(err)
	}
	return bitmap
})

func (v *View) appIconBitmap() *ui.Bitmap {
	if v.deps.AppIcon != nil {
		return v.deps.AppIcon
	}
	return defaultBurrowIcon()
}

func (v *View) dependencyNotices() []DependencyNotice {
	lookup := func(key string) string {
		if v.deps.LicenseTexts == nil {
			return ""
		}
		return v.deps.LicenseTexts[key]
	}
	return []DependencyNotice{
		{Key: "mygo", Name: locales.Raw("MyGo"), License: "MIT", Text: lookup("mygo")},
		{Key: "wireguard", Name: locales.Raw("WireGuard / gVisor netstack"), License: "MIT / Apache-2.0", Text: lookup("wireguard")},
		{Key: "easytier", Name: locales.Raw("EasyTier"), License: "LGPL-3.0", Text: lookup("easytier")},
		{Key: "openssl", Name: locales.Raw("OpenSSL"), License: "Apache-2.0", Text: lookup("openssl")},
		{Key: "ironrdp", Name: locales.Raw("IronRDP"), License: "MIT / Apache-2.0", Text: lookup("ironrdp")},
		{Key: "zerotier", Name: locales.Raw("ZeroTier / libzt"), License: "BSL-1.1 / Apache-2.0 / BSD", Text: lookup("zerotier")},
		{Key: "tailscale", Name: locales.Raw("Tailscale / tsnet"), License: "BSD / MIT / Apache-2.0", Text: lookup("tailscale")},
		{Key: "ghostty", Name: locales.Key("messageGhosttyVtAndNativeDependencies"), License: "MIT / Apache-2.0 / BSD-3-Clause / Unicode-3.0", Text: lookup("ghostty")},
		{Key: "sftp", Name: locales.Key("messagePkgSftpAndKrFs"), License: "BSD-2-Clause / BSD-3-Clause", Text: lookup("sftp")},
		{Key: "go", Name: locales.Key("messageGoStandardLibraryGolangOrgXSys"), License: "BSD-3-Clause", Text: lookup("go")},
		{Key: "sqlite", Name: locales.Key("messageModerncSqliteAndRuntimeDependencies"), License: "BSD / MIT", Text: lookup("sqlite")},
		{Key: "mcp", Name: locales.Key("messageMcpGoSdkAndRuntimeDependencies"), License: "Apache-2.0 / MIT / BSD-3-Clause", Text: lookup("mcp")},
		{Key: "lucide", Name: locales.Raw("Lucide Icons " + uikit.LucideVersion), License: "ISC / MIT", Text: uikit.LucideLicense},
		{Key: "radix-colors", Name: locales.Raw("Radix Colors 3.0.0"), License: "MIT", Text: lookup("radix-colors")},
		{Key: "simple-icons", Name: locales.Key("messageSimpleIconsOperatingSystemLogos"), License: "CC0-1.0", Text: lookup("simple-icons")},
		{Key: "age", Name: locales.Raw("age"), License: "BSD-3-Clause", Text: lookup("age")},
		{Key: "x-crypto", Name: locales.Raw("golang.org/x/crypto / x/mod / filippo.io/hpke"), License: "BSD-3-Clause", Text: lookup("x-crypto")},
		{Key: "go-winio", Name: locales.Raw("go-winio"), License: "MIT", Text: lookup("go-winio")},
		{Key: "purego", Name: locales.Raw("PureGo"), License: "Apache-2.0", Text: lookup("purego")},
		{Key: "go-text", Name: locales.Raw("go-text/typesetting"), License: "Unlicense / BSD-3-Clause", Text: lookup("go-text")},
		{Key: "x-image", Name: locales.Raw("golang.org/x/image"), License: "BSD-3-Clause", Text: lookup("x-image")},
		{Key: "x-net", Name: locales.Raw("golang.org/x/net"), License: "BSD-3-Clause", Text: lookup("x-net")},
		{Key: "x-text", Name: locales.Raw("golang.org/x/text"), License: "BSD-3-Clause", Text: lookup("x-text")},
		{Key: "mvdan-sh", Name: locales.Raw("mvdan.cc/sh"), License: "BSD-3-Clause", Text: lookup("mvdan-sh")},
		{Key: "termtheme", Name: locales.Raw("Catppuccin / Dracula / Nord"), License: "MIT", Text: termtheme.Licenses},
		{Key: "jetbrains-mono", Name: locales.Raw("JetBrains Mono"), License: "SIL Open Font License 1.1", Text: lookup("jetbrains-mono")},
	}
}

// DependencyNotices returns the ordered list of third-party dependency notices.
func (v *View) DependencyNotices() []DependencyNotice {
	return v.dependencyNotices()
}

// OpenLicense opens the license modal for the 0-based dependency notice index.
func (v *View) OpenLicense(index int) {
	notices := v.dependencyNotices()
	if index < 0 || index >= len(notices) {
		return
	}
	v.licenseIndex = index + 1
	v.licenseScroll.Y = 0
	v.invalidate()
}

// CloseLicense closes the license modal.
func (v *View) CloseLicense() {
	if v == nil || v.licenseIndex == 0 {
		return
	}
	v.licenseIndex = 0
	v.invalidate()
}

// ApplyUpdatePreferences pushes the committed update channel, proxy, and mirror
// settings to the host updater.
func (v *View) ApplyUpdatePreferences() {
	if v == nil {
		return
	}
	if v.deps.ConfigureUpdater != nil {
		v.deps.ConfigureUpdater(v.prefs.Clone())
		return
	}
	cfg := desktophost.UpdateConfig{
		Prereleases:    v.prefs.UpdateChannel == "preview",
		SystemProxy:    v.prefs.UpdateSystemProxy,
		Mirror:         v.prefs.UpdateMirror,
		AppCtx:         v.appCtx(),
		UnavailableErr: errAppUnavailable,
	}
	if v.deps.App != nil {
		cfg.Ready = v.deps.App.ReadyChan()
		cfg.IsReady = v.deps.App.BusinessReady
	}
	desktophost.ConfigureUpdater(cfg)
}

// CommitUpdateMirrorDraft validates raw and commits the normalized mirror URL
// into preferences without mutating committed state on validation failure.
func (v *View) CommitUpdateMirrorDraft(raw string) error {
	mirror, err := desktophost.ValidateUpdateMirror(raw)
	if err != nil {
		return err
	}
	if mirror != v.prefs.UpdateMirror {
		v.prefs.UpdateMirror = mirror
		v.updatePreferencesChanged()
	}
	return nil
}

func (v *View) updatePreferencesChanged() {
	v.ApplyUpdatePreferences()
	v.preferencesChanged()
}

func (v *View) aboutSettings(c *ui.Context) {
	t := v.palette()
	version := v.appVersion()
	if v.SettingMatches(locales.T("aboutTitle"), locales.T("messageBurrowVersion")) {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(16).Children(func() {
			ui.Image(c, v.appIconBitmap()).Size(t.Size.ModalIconTile*2, t.Size.ModalIconTile*2)
			uikit.Text(c, "Burrow", uikit.TextProps{Style: uikit.TextTitle})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, version, uikit.TextProps{Tone: uikit.ToneSecondary})
				uikit.Button(c, locales.T("commonCopy"), uikit.ButtonProps{}).OnClick(func() {
					if err := v.copyText("Burrow " + version); err != nil {
						v.showToast(c, desktophost.Toast{
							ID:         "about-action-error",
							Tone:       uikit.ToneDanger,
							TitleText:  locales.Key("aboutTitle"),
							DetailText: locales.ErrorText(err),
						})
						return
					}
					v.showToast(c, desktophost.Toast{
						ID:        "about-version-copied",
						Tone:      uikit.ToneSuccess,
						TitleText: locales.Key("messageCopied"),
					})
				})
			})
		})
	}
	projectURL := desktophost.UpdateGitHub + desktophost.UpdateRepository
	v.settingsGroup(c, "AboutProject", locales.T("aboutProject"), "", []settingField{{
		id: "AboutProject", label: locales.T("aboutProject"), description: projectURL,
		control: func() {
			uikit.Button(c, locales.T("aboutOpenInBrowser"), uikit.ButtonProps{}).OnClick(func() {
				v.openExternal(projectURL, func(err error) {
					v.showToast(nil, desktophost.Toast{
						ID:         "about-action-error",
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("aboutTitle"),
						DetailText: locales.ErrorText(err),
					})
				})
			})
			uikit.Button(c, locales.T("messageCopyAddress"), uikit.ButtonProps{}).OnClick(func() {
				if err := v.copyText(projectURL); err != nil {
					v.showToast(c, desktophost.Toast{
						ID:         "about-action-error",
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("aboutTitle"),
						DetailText: locales.ErrorText(err),
					})
					return
				}
				v.showToast(c, desktophost.Toast{
					ID:        "about-project-copied",
					Tone:      uikit.ToneSuccess,
					TitleText: locales.Key("messageCopied"),
				})
			})
		},
	}})
	v.updateSettings(c)

	notices := v.dependencyNotices()
	fields := make([]settingField, 0, len(notices))
	for index, notice := range notices {
		idx := index
		name := notice.Name.String()
		fields = append(fields, settingField{
			id: idx, label: name, description: notice.License,
			control: func() {
				uikit.Button(c, locales.T("messageView"), uikit.ButtonProps{}).OnClick(func() {
					v.OpenLicense(idx)
				})
			},
		})
	}
	v.settingsGroup(c, "MessageOpenSourceLicenses", locales.T("messageOpenSourceLicenses"), "", fields)
}

func (v *View) updateSettings(c *ui.Context) {
	t := v.palette()
	checkUpdates := v.deps.CheckForUpdates
	if checkUpdates == nil {
		checkUpdates = func() {}
	}
	openUpdateModal := v.deps.OpenUpdateModal
	if openUpdateModal == nil {
		openUpdateModal = checkUpdates
	}
	requestRelaunch := v.deps.RequestRelaunch
	if requestRelaunch == nil {
		requestRelaunch = openUpdateModal
	}
	autoChecks := v.deps.AutomaticUpdateChecks
	if autoChecks == nil {
		autoChecks = func() bool { return true }
	}
	setAutoChecks := v.deps.SetAutomaticUpdate
	if setAutoChecks == nil {
		setAutoChecks = func(bool) {}
	}
	var snap desktophost.UpdateSnapshot
	if v.deps.UpdateSnapshot != nil {
		snap = v.deps.UpdateSnapshot()
	}

	checkDesc := fmt.Sprintf(locales.T("updateCurrentVersion"), v.appVersion())
	checkLabel := locales.T("updateCheck")
	var checkVariant uikit.ButtonVariant
	checkDisabled := false
	checkAction := checkUpdates
	switch snap.Phase {
	case desktophost.UpdateChecking:
		checkDesc = locales.T("updateChecking")
		checkDisabled = true
	case desktophost.UpdateAvailable:
		checkDesc = fmt.Sprintf(locales.T("updateAvailableSummary"), snap.Version)
		checkLabel = locales.T("updateViewAction")
		checkVariant = uikit.ButtonPrimary
		checkAction = openUpdateModal
	case desktophost.UpdateDownloading:
		if snap.Total > 0 {
			checkDesc = fmt.Sprintf(
				locales.T("updateDownloadingProgress"),
				snap.Version,
				desktophost.FormatUpdateBytes(snap.Downloaded),
				desktophost.FormatUpdateBytes(snap.Total),
			)
		} else {
			checkDesc = fmt.Sprintf(locales.T("updateDownloadingVersion"), snap.Version)
		}
		checkLabel = locales.T("updateViewProgressAction")
		checkAction = openUpdateModal
	case desktophost.UpdateInstalling:
		checkDesc = locales.T("updateInstallingTitle")
		checkLabel = locales.T("updateViewProgressAction")
		checkAction = openUpdateModal
	case desktophost.UpdateReadyToRelaunch:
		checkDesc = fmt.Sprintf(locales.T("updateReadySummary"), snap.Version)
		checkLabel = locales.T("updateRelaunchNow")
		checkVariant = uikit.ButtonPrimary
		checkAction = requestRelaunch
	case desktophost.UpdateError:
		if snap.ErrorStage == desktophost.UpdateErrorInstall {
			checkDesc = locales.T("updateInstallFailedTitle")
			checkAction = openUpdateModal
		} else {
			checkDesc = locales.T("updateCheckFailedTitle")
		}
		checkLabel = locales.T("messageRetry")
	}

	v.settingsGroup(c, "UpdateTitle", locales.T("updateTitle"), "", []settingField{
		{
			id: "UpdateCheck", label: locales.T("updateCheck"),
			description: checkDesc,
			control: func() {
				uikit.Button(c, checkLabel, uikit.ButtonProps{
					Variant:  checkVariant,
					Disabled: checkDisabled,
				}).OnClick(checkAction)
			},
		},
		{
			id: "UpdateAutomatic", label: locales.T("updateAutomatic"),
			description: locales.T("updateAutomaticDetail"),
			control: func() {
				automatic := autoChecks()
				if uikit.Switch(c, &automatic, uikit.ToggleProps{
					Label: locales.T("updateAutomatic"), Motion: v.motion(c),
				}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(locales.T("updateAutomatic")).Changed() {
					setAutoChecks(automatic)
				}
			},
		},
		{
			id: "UpdateChannel", label: locales.T("updateChannel"),
			description: locales.T("updateChannelDetail"),
			control: func() {
				values := []string{"stable", "preview"}
				v.settingsSegment(c, "update-channel", locales.T("updateChannel"),
					[]string{locales.T("updateChannelStable"), locales.T("updateChannelPreview")},
					slices.Index(values, v.prefs.UpdateChannel),
					func(index int) {
						v.prefs.UpdateChannel = values[index]
						v.updatePreferencesChanged()
					})
			},
		},
		{
			id: "UpdateSystemProxy", label: locales.T("updateSystemProxy"),
			description: locales.T("updateSystemProxyDetail"),
			control: func() {
				if uikit.Switch(c, &v.prefs.UpdateSystemProxy, uikit.ToggleProps{
					Label: locales.T("updateSystemProxy"), Motion: v.motion(c),
				}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(locales.T("updateSystemProxy")).Changed() {
					v.updatePreferencesChanged()
				}
			},
		},
		{
			id: "UpdateMirror", label: locales.T("updateMirror"),
			description: locales.T("updateMirrorDetail"),
			control: func() {
				if !v.updateMirrorLoaded {
					v.updateMirrorDraft = v.prefs.UpdateMirror
					v.updateMirrorLoaded = true
				}
				ui.Column(c).Gap(4).Width(t.Size.SettingsSelect).Children(func() {
					input := uikit.Input(c, &v.updateMirrorDraft, uikit.InputProps{
						Mono: true, Label: locales.T("updateMirror"), Placeholder: "https://", DeferStyle: true,
					}).FillWidth()
					_, err := desktophost.ValidateUpdateMirror(v.updateMirrorDraft)
					errText := ""
					if err != nil {
						errText = locales.ErrorText(err).String()
					}
					uikit.StyleFormControl(c, input, errText)
					if errText == "" && input.Changed() {
						_ = v.CommitUpdateMirrorDraft(v.updateMirrorDraft)
					}
				})
			},
		},
	})
}

func (v *View) licenseModal(c *ui.Context) {
	if v.licenseIndex <= 0 {
		return
	}
	notices := v.dependencyNotices()
	idx := v.licenseIndex - 1
	if idx < 0 || idx >= len(notices) {
		v.licenseIndex = 0
		return
	}
	notice := notices[idx]
	t := v.palette()
	name := notice.Name.String()
	title := name + " · " + notice.License
	open := true
	result := uikit.Modal(
		c.Key("license-modal").Key(idx),
		&open,
		uikit.ModalProps{
			Controller: &v.licenseModalCtrl,
			Title:      title,
			Width:      t.Size.SettingsContent * 3 / 4,
			Motion:     v.motion(c),
			Footer: func(parts uikit.ModalParts) {
				uikit.ModalFooter(c).Justify(ui.End).Children(func() {
					uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).
						OnClick(parts.RequestDismiss)
				})
			},
		},
		func(parts uikit.ModalParts) {
			reserve := (18 + t.Size.ModalIconTile + 14) + (14 + t.Size.Control + 16)
			maxH := min(t.Size.SettingsContent/2, max(120, parts.Bounds.MaxHeight-reserve))
			uikit.ModalBody(c).Children(func() {
				viewer := ui.Scroll(c).Key("license-text-scroll").FillWidth().MaxHeight(maxH).TrackScroll(&v.licenseScroll).Children(func() {
					uikit.Text(c, notice.Text, uikit.TextProps{Style: uikit.TextMono}).Selectable()
				})
				uikit.Scrollbars(c, parts.Panel, viewer, &v.licenseScroll, uikit.ScrollbarProps{
					Label: locales.T("messageLicenseTextScrollbar"),
				})
			})
		},
	)
	if result.Dismissed {
		v.licenseIndex = 0
		v.licenseScroll.Y = 0
	}
}
