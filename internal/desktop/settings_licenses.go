package desktop

import (
	"embed"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/assets"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

//go:embed licenses/*.txt
var bundledLicenses embed.FS

func bundledLicense(file string) string {
	data, err := bundledLicenses.ReadFile("licenses/" + file + ".txt")
	if err != nil {
		panic(err)
	}
	return string(data)
}

var burrowIcon = func() *ui.Bitmap {
	bitmap, err := ui.DecodeBitmap(assets.IconPNG)
	if err != nil {
		panic(err)
	}
	return bitmap
}()

var dependencyNotices = []struct {
	name          locales.Text
	license, text string
}{
	{locales.Raw("MyGo"), "MIT", bundledLicense("mygo")},
	{locales.Raw("WireGuard / gVisor netstack"), "MIT / Apache-2.0", bundledLicense("wireguard")},
	{locales.Deferred(locales.MessageGhosttyVtAndNativeDependencies), "MIT / Apache-2.0 / BSD-3-Clause / Unicode-3.0", bundledLicense("ghostty")},
	{locales.Deferred(locales.MessagePkgSftpAndKrFs), "BSD-2-Clause / BSD-3-Clause", bundledLicense("sftp")},
	{locales.Deferred(locales.MessageGoStandardLibraryGolangOrgXSys), "BSD-3-Clause", bundledLicense("go")},
	{locales.Deferred(locales.MessageModerncSqliteAndRuntimeDependencies), "BSD / MIT", bundledLicense("sqlite")},
	{locales.Deferred(locales.MessageMcpGoSdkAndRuntimeDependencies), "Apache-2.0 / MIT / BSD-3-Clause", bundledLicense("mcp")},
	{locales.Raw("Lucide Icons " + uikit.LucideVersion), "ISC / MIT", uikit.LucideLicense},
	{locales.Raw("Radix Colors 3.0.0"), "MIT", bundledLicense("radix-colors")},
	{locales.Deferred(locales.MessageSimpleIconsOperatingSystemLogos), "CC0-1.0", bundledLicense("simple-icons")},
	{locales.Raw("age"), "BSD-3-Clause", bundledLicense("age")},
	{locales.Raw("golang.org/x/crypto / x/mod / filippo.io/hpke"), "BSD-3-Clause", bundledLicense("x-crypto")},
	{locales.Raw("go-winio"), "MIT", bundledLicense("go-winio")},
	{locales.Raw("PureGo"), "Apache-2.0", bundledLicense("purego")},
	{locales.Raw("go-text/typesetting"), "Unlicense / BSD-3-Clause", bundledLicense("go-text")},
	{locales.Raw("golang.org/x/image"), "BSD-3-Clause", bundledLicense("x-image")},
	{locales.Raw("golang.org/x/net"), "BSD-3-Clause", bundledLicense("x-net")},
	{locales.Raw("golang.org/x/text"), "BSD-3-Clause", bundledLicense("x-text")},
	{locales.Raw("mvdan.cc/sh"), "BSD-3-Clause", bundledLicense("mvdan-sh")},
	{locales.Raw("Catppuccin / Dracula / Nord"), "MIT", termtheme.Licenses},
	{locales.Raw("JetBrains Mono"), "SIL Open Font License 1.1", bundledLicense("jetbrains-mono")},
}

func (a *app) aboutSettings(c *ui.Context) {
	t := theme.Current()
	if a.settingMatches(locales.AboutTitle(), locales.MessageBurrowVersion()) {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.N8).Padding(t.Space.N16).Children(func() {
			ui.Image(c, burrowIcon).Size(t.C.Modal.IconTile*2, t.C.Modal.IconTile*2)
			uikit.Text(c, "Burrow", uikit.TextProps{Style: uikit.TextTitle})
			ui.Row(c).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
				uikit.Text(c, appVersion(), uikit.TextProps{Tone: uikit.ToneSecondary})
				uikit.Button(c, locales.CommonCopy(), uikit.ButtonProps{}).OnClick(func() {
					if err := mygo.Clipboard.Write(transfer.TextData("Burrow " + appVersion())); err != nil {
						a.settingsUI.notice = locales.ErrorText(err)
						return
					}
					uikit.Toast(c, uikit.ToastProps{
						ID: "about-version-copied", Tone: uikit.ToneSuccess, Title: locales.Deferred(locales.MessageCopied),
					})
				})
			})
		})
	}
	projectURL := updateGitHub + updateRepository
	a.settingsGroup(c, "AboutProject", locales.AboutProject(), "", []settingField{
		{"AboutProject", locales.AboutProject(), projectURL, "", func() {
			uikit.Button(c, locales.AboutOpenInBrowser(), uikit.ButtonProps{}).OnClick(func() {
				a.sshWorkers.Go(func() {
					if err := mygo.Shell.OpenExternal(projectURL); err != nil {
						mygo.RunOnMain(func() {
							a.settingsUI.notice = locales.ErrorText(err)
							if a.window != nil {
								a.window.Invalidate()
							}
						})
					}
				})
			})
			uikit.Button(c, locales.MessageCopyAddress(), uikit.ButtonProps{}).OnClick(func() {
				if err := mygo.Clipboard.Write(transfer.TextData(projectURL)); err != nil {
					a.settingsUI.notice = locales.ErrorText(err)
					return
				}
				uikit.Toast(c, uikit.ToastProps{
					ID: "about-project-copied", Tone: uikit.ToneSuccess, Title: locales.Deferred(locales.MessageCopied),
				})
			})
		}},
	})
	a.updateSettings(c)
	fields := make([]settingField, 0, len(dependencyNotices))
	for index, notice := range dependencyNotices {
		name := notice.name.String()
		fields = append(fields, settingField{index, name, notice.license, "", func() {
			anchor := uikit.Button(
				c,
				locales.MessageView(),
				uikit.ButtonProps{},
			).OnClick(func() { a.settingsUI.license = index + 1 })
			open := a.settingsUI.license == index+1
			var viewer ui.Element
			var scroll *ui.ScrollState
			panel := uikit.Popover(c, anchor, &open, uikit.PopoverProps{
				Width: t.C.Settings.ContentMax * 3 / 4, Label: name + " · " + notice.license,
				Motion: uikit.MotionOverride(a.reduceMotion(c)),
			}, func() {
				uikit.Text(c, name+" · "+notice.license, uikit.TextProps{Style: uikit.TextBodyStrong}).FontWeight(t.Font.Weight.Semibold)
				viewer = ui.Scroll(c).FillWidth().MaxHeight(t.C.Settings.ContentMax / 3)
				scroll = ui.Local(viewer, "uikit.license.scroll", func() ui.ScrollState { return ui.ScrollState{} })
				viewer.TrackScroll(scroll).Children(func() {
					uikit.Text(c, notice.text, uikit.TextProps{Style: uikit.TextMono}).Selectable()
				})
			}).MaxHeight(t.C.Settings.ContentMax / 2)
			if viewer.ID() != 0 {
				uikit.Scrollbars(c, panel, viewer, scroll, uikit.ScrollbarProps{Label: locales.MessageLicenseTextScrollbar()})
			}
			if !open && a.settingsUI.license == index+1 {
				a.settingsUI.license = 0
			}
		}})
	}
	a.settingsGroup(c, "MessageOpenSourceLicenses", locales.MessageOpenSourceLicenses(), "", fields)
}
