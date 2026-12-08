package desktop

import (
	"fmt"
	"image/color"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

type settingsCategory struct {
	id, label, subtitle string
	icon                *ui.SVG
}

func settingsCategories() []settingsCategory {
	return []settingsCategory{
		{"general", locales.T("messageGeneral"), locales.T("messageLanguageStartupAndTabs"), settingsIcon},
		{"appearance", locales.T("messageAppearance"), locales.T("messageThemeAccentAndMotion"), paletteIcon},
		{"terminal", locales.T("messageTerminal"), locales.T("messageColorsBackgroundFontAndCursorChangesApplyImmediately"), terminalIcon},
		{"files", locales.T("filesTitle"), locales.T("messageDirectoriesTransfersAndNameConflicts"), filesIcon},
		{"shortcuts", locales.T("messageKeyboardShortcuts"), locales.T("messageClickAShortcutToRecordEscCancelsDeleteClears"), textCursorIcon},
		{"keys", locales.T("messageKeysCredentials"), locales.T("messagePrivateKeysSshAgentAndSavedPasswords"), lockIcon},
		{"about", locales.T("aboutTitle"), locales.T("messageBurrowAndOpenSourceLicenses"), infoIcon},
	}
}

type settingField struct {
	id                       any
	label, description, help string
	control                  func()
}

func (a *app) settingsPage(c *ui.Context) {
	if !a.settingsUI.open {
		return
	}
	t := theme.Current()

	ui.Row(c).Key("settings-page").Fill().Gap(8).Children(func() {
		uikit.Card(c, a.cardProps(c, uikit.CardSidebar)).Width(t.Size.Sider).Shrink(0).FillHeight().Children(func() { a.settingsSidebar(c, 1) })
		a.settings(c)
	})
}

func (a *app) settingsSidebar(c *ui.Context, shown float32) {
	ui.Column(c).Fill().Children(func() {
		uikit.SiderHeader(c, uikit.SiderHeaderProps{Title: locales.T("settingsTitle"), HideAdd: true})
		a.sidebarSearch(c.Key("settings-search"), &a.settingsUI.query, &a.settingsUI.search,
			locales.T("messageSearchSettings"), locales.T("messageSearchSettings"))
		categories := settingsCategories()
		navList := ui.Column(c).Key("settings-nav-list").FillWidth().Padding(2, 8).Gap(2)
		items := make([]ui.Element, len(categories))
		navList.Children(func() {
			for index, category := range categories {
				items[index] = uikit.SettingsNavItem(c, uikit.SettingsNavItemProps{
					Key: category.id, Label: category.label, Icon: category.icon,
					Selected: a.settingsCategory == index,
				}).OnClick(func() { a.selectSettingsCategory(index) })
			}
		})
		uikit.AnimateSettingsNavPill(c, navList, items, a.settingsCategory, a.reduceMotion(c))
		ui.Box(c).Grow(1)
		ui.Row(c).FillWidth().
			Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			uikit.Icon(c, infoIcon, uikit.IconProps{Tone: uikit.ToneTertiary})
			uikit.Text(c, "Burrow "+appVersion(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneTertiary})
		})
	})
}

func (a *app) settings(c *ui.Context) {
	if a.settingsUI.recording != "" {
		searching := strings.TrimSpace(a.settingsUI.query) != ""
		visible := !searching && a.settingsCategory == 4 || searching && a.settingsCategoryHasMatch(4)
		if visible {
			visible = slices.ContainsFunc(defaultShortcutActions(), func(action shortcutAction) bool {
				return action.id == a.settingsUI.recording && a.settingMatches(
					action.label,
					action.group+locales.T("messageKeyboardShortcuts"),
				)
			})
		}
		if !visible {
			a.settingsUI.recording, a.settingsUI.pendingBinding, a.settingsUI.conflictAction = "", "", ""
		}
	}
	t := theme.Current()

	searching := strings.TrimSpace(a.settingsUI.query) != ""
	reduced := a.reduceMotion(c)
	var switchTransition ui.ElementTransition
	if !reduced {
		enter := ui.Motion{Opacity: 1, Y: 4}
		anim := ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}
		switchTransition = ui.ElementTransition{
			Animation: &anim,
			Enter:     &enter,
		}
	}
	stageKey := any(a.settingsCategory)
	if searching {
		stageKey = "search"
	}
	// The navigation has a fixed width, so the content takes the remainder.
	uikit.Card(c, a.cardProps(c, uikit.CardDefault)).Key("settings-content").Basis(0).Grow(1).MinWidth(0).FillHeight().Children(func() {
		ui.Row(c).FillWidth().Shrink(0).Padding(16, 14, 14, t.Size.SettingsHeaderPaddingX).
			BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).AlignItems(ui.Center).Children(func() {
			category := settingsCategories()[a.settingsCategory]
			ui.Box(c).Key("settings-header-stage").Basis(0).Grow(1).MinWidth(0).Children(func() {
				header := ui.Column(c).Key(stageKey).FillWidth().Gap(4)
				if !reduced {
					header.Transition(switchTransition)
				}
				header.Children(func() {
					title, subtitle := category.label, category.subtitle
					if searching {
						title, subtitle = locales.T("messageSearchResults"), locales.T("messageMatchingSettingNamesAndDescriptionsChangesApplyImmediately")
					}
					uikit.Text(c, title, uikit.TextProps{Style: uikit.TextTitle})
					uikit.Text(c, subtitle, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
				})
			})
		})
		viewport := ui.Box(c).Basis(0).Grow(1).MinHeight(0).FillWidth()
		scroll := &a.settingsUI.scroll[a.settingsCategory]
		previousMax := scroll.MaxY
		viewport.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			if scroll.MaxY != previousMax {
				c.Invalidate()
			}
		})
		viewport.Children(func() {
			contentScroll := ui.Scroll(c).Fill().TrackScroll(scroll).Children(func() {
				ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Box(c).Key("settings-content-stage").FillWidth().MaxWidth(t.Size.SettingsContent + 2*t.Size.SettingsHeaderPaddingX).Children(func() {
						content := ui.Column(c).Key(stageKey).FillWidth().
							Padding(20, t.Size.SettingsHeaderPaddingX).Gap(22)
						if !reduced {
							content.Transition(switchTransition)
						}
						content.Children(func() {
							if !a.settingsUI.notice.Empty() {
								uikit.Banner(c, a.settingsUI.notice.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
							}
							if searching {
								count := 0
								for index := range settingsCategories() {
									if a.settingsCategoryHasMatch(index) {
										a.settingsCategoryContent(c, index)
										count++
									}
								}
								if count == 0 {
									uikit.EmptyMessage(c, locales.T("messageNoMatchingSettings"), uikit.EmptySettingsSearch)
								}
							} else {
								a.settingsCategoryContent(c, a.settingsCategory)
							}
						})
					})
				})
			})
			if scroll.Y < scroll.MaxY {
				uikit.ScrollFade(c, uikit.EdgeBottom, uikit.ScrollFadeProps{
					Height: t.Size.SettingsFadeHeight, Gradient: true, Background: uikit.CardSurfaceBg(c, t),
				})
			}
			uikit.Scrollbars(
				c,
				viewport,
				contentScroll,
				scroll,
				uikit.ScrollbarProps{Label: locales.T("messageSettingsContentScrollbar")},
			)
		})
	})
}

func (a *app) settingsCategoryContent(c *ui.Context, index int) {
	switch index {
	case 0:
		a.generalSettings(c)
	case 1:
		a.appearanceSettings(c)
	case 2:
		a.terminalSettings(c)
	case 3:
		a.fileSettings(c)
	case 4:
		a.shortcutSettings(c)
	case 5:
		a.keySettings(c)
	case 6:
		a.aboutSettings(c)
	}
}

func (a *app) settingMatches(label, description string) bool {
	query := strings.ToLower(strings.TrimSpace(a.settingsUI.query))
	if query == "" {
		return true
	}
	needle := []rune(query)
	at := 0
	for _, r := range strings.ToLower(label + " " + description) {
		if r == needle[at] {
			at++
			if at == len(needle) {
				return true
			}
		}
	}
	return false
}

func (a *app) settingsCategoryHasMatch(index int) bool {
	texts := []string{
		"语言 跟随系统 简体中文 English 启动时恢复会话 关闭最后一个选项卡时 关闭活动连接前确认 自动显示 AI 会话 agent MCP 后台运行 关闭主窗口 菜单栏 托盘 程序坞 隐藏 Dock Command Q ⌘Q",
		"应用主题 浅色 深色 跟随系统 强调色 预览 减少动态效果 窗口半透明 全局背景 毛玻璃 标题栏 玻璃栏 macOS",
		"配色方案 跟随应用明暗 固定一种 浅色外观时 深色外观时 配色 终端背景 字体 字号 行高 光标 样式 闪烁",
		"默认本地目录 同时传输数 同名冲突",
		"快捷键 操作 新建会话 关闭选项卡 重新打开关闭的选项卡 切换到 上一个 下一个 显示 隐藏侧栏 终端模式 文件传输模式 拆分窗格 搜索当前页面 设置",
		"私钥 导入 生成 ssh-agent 已保存的密码 添加到 agent 密钥与凭据",
		"关于 版本 GitHub 项目 地址 仓库 zeroy1024 Burrow 软件更新 检查更新 自动检查 更新渠道 正式版 预览版 系统代理 GitHub 镜像 开源许可 MyGo Catppuccin JetBrains Mono",
	}
	english := []string{"language system startup restore sessions close last tab active connection confirmation background main window menu bar tray hide dock icon command q cmd q", "app theme light dark system accent preview reduce motion window translucency global background blur macOS", "color scheme follow app fixed light dark terminal background font size line height cursor style blink", "default local directory concurrent transfers name conflict", "keyboard shortcuts new close reopen select tabs previous next sidebar terminal file mode split search current page settings", "private key import generate ssh-agent saved passwords add to agent credentials", "about version GitHub project repository URL zeroy1024 Burrow software update check for updates automatic channel stable preview system proxy GitHub mirror open source license MyGo Catppuccin JetBrains Mono"}
	if index == 0 && (a.settingMatches(locales.T("migrationExport"), locales.T("migrationExportDescription")) ||
		a.settingMatches(locales.T("migrationImport"), locales.T("migrationImportDescription"))) {
		return true
	}
	if index == 6 {
		for _, notice := range dependencyNotices {
			if a.settingMatches(notice.name.String(), notice.license) {
				return true
			}
		}
	}
	return (index == 5 && a.securitySettingsMatch()) || a.settingMatches(settingsCategories()[index].label, texts[index]+english[index])
}

func (a *app) settingsText(c *ui.Context, text string, props uikit.TextProps, size float32) {
	query := []rune(strings.ToLower(strings.TrimSpace(a.settingsUI.query)))
	if len(query) == 0 {
		uikit.Text(c, text, props).FontSize(size)
		return
	}
	font, col := uikit.TextFont(props.Style), uikit.ToneColor(props.Tone)
	font.Size = size
	var spans []ui.Span
	at := 0
	for _, r := range text {
		ink := col
		if at < len(query) && unicode.ToLower(r) == query[at] {
			ink = uikit.Color(theme.Current().Color.Text.Accent)
			at++
		}
		spans = append(spans, ui.Span{Text: string(r), Color: ink})
	}
	ui.RichText(c, spans...).Font(font.Family).FontSize(font.Size).FontWeight(font.Weight)
}

func (a *app) settingsGroup(c *ui.Context, id, title, help string, fields []settingField) {
	if strings.TrimSpace(a.settingsUI.query) != "" {
		fields = slices.DeleteFunc(fields, func(field settingField) bool {
			return !a.settingMatches(field.label, field.description) && !a.settingMatches(field.label, field.help)
		})
	}
	if len(fields) == 0 {
		return
	}
	t := theme.Current()

	uikit.SettingsGroup(c, uikit.SettingsGroupProps{Key: id, Title: title, Help: help}, func() {
		for index, field := range fields {
			uikit.SettingsRow(c, uikit.SettingsRowProps{
				Key: field.id, Gap: 16, Title: field.label, Detail: field.description,
				Divider: index > 0,
				Text: func() {
					uikit.SettingsLabel(c, field.help, func() {
						a.settingsText(c, field.label, uikit.TextProps{}, t.Font.Size.BodyLg)
					})
					if field.description != "" {
						a.settingsText(c, field.description, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}, t.Font.Size.Footnote)
					}
				},
				Control: func() {
					ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(field.control)
				},
			})
		}
	})
}

func (a *app) settingsSegment(c *ui.Context, id, label string, options []string, current int, change func(int)) {
	items := make([]uikit.SegItem, len(options))
	for index, label := range options {
		items[index] = uikit.SegItem{Label: label}
	}
	if uikit.Segmented(c.Key(id), &current, items, uikit.SegmentedProps{Motion: a.motion(c), Label: label}).Changed() {
		change(current)
	}
}

func (a *app) preferenceSwitch(c *ui.Context, label string, value *bool) {
	p := theme.Current()
	if uikit.Switch(c, value, uikit.ToggleProps{Label: label, Motion: a.motion(c)}).Size(p.Size.SwitchWidth, p.Size.SwitchHeight).Label(label).Changed() {
		a.preferencesChanged()
	}
}

func (a *app) generalSettings(c *ui.Context) {
	a.settingsGroup(c, "SettingsLanguage", locales.T("settingsLanguage"), "", []settingField{{"SettingsLanguage", locales.T("settingsLanguage"), "", locales.T("messageChangesApplyImmediately"), func() {
		options := []uikit.Option[string]{{Value: "", Label: locales.T("settingsLanguageSystem")}}
		for _, tag := range mygo.App.Languages() {
			options = append(options, uikit.Option[string]{Value: tag, Label: i18n.Autonym(tag)})
		}
		if uikit.Select(c, &a.prefs.Locale, options, uikit.SelectProps{Motion: a.motion(c), Label: locales.T("settingsLanguage")}).
			Width(theme.Current().Size.SettingsContent / 3).Label(locales.T("settingsLanguage")).Changed() {
			mygo.App.SetLocale(a.prefs.Locale)
			a.preferencesChanged()
		}
	}}})
	a.settingsGroup(c, "MessageStartupTabs", locales.T("messageStartupTabs"), "", []settingField{
		{"MessageRestoreSessionsOnStartup", locales.T("messageRestoreSessionsOnStartup"), "", locales.T("messageReopenTabsFromThePreviousSessionWithoutSubmittingPasswords"), func() {
			a.preferenceSwitch(
				c,
				locales.T("messageRestoreSessionsOnStartup"),
				&a.prefs.RestoreSessions,
			)
		}},
		{"MessageWhenTheLastTabCloses", locales.T("messageWhenTheLastTabCloses"), "", "", func() {
			values := []string{"keep", "closeWindow", "quit"}
			a.settingsSegment(c, "last-tab-close", locales.T("messageWhenTheLastTabCloses"), []string{locales.T("messageKeepWindow"), locales.T("messageCloseWindow"), locales.T("messageQuitApp")}, slices.Index(values, a.prefs.LastTabClose), func(index int) { a.prefs.LastTabClose = values[index]; a.preferencesChanged() })
		}},
		{"MessageConfirmBeforeClosingAnActiveConnection", locales.T("messageConfirmBeforeClosingAnActiveConnection"), "", "", func() {
			a.preferenceSwitch(c, locales.T("messageConfirmBeforeClosingAnActiveConnection"), &a.prefs.ConfirmCloseActive)
		}},
	})
	backgroundFields := []settingField{
		{"MessageWhenTheMainWindowCloses", locales.T("messageWhenTheMainWindowCloses"), "",
			locales.T("messageBackgroundRunningKeepsServicesAndConnections"), func() {
				values := []string{"quit", "background"}
				a.settingsSegment(
					c,
					"window-close",
					locales.T("messageWhenTheMainWindowCloses"),
					[]string{locales.T("messageQuitApp"), locales.T("messageRunInBackground")},
					slices.Index(values, a.prefs.WindowClose),
					func(index int) { a.setBackgroundPreferences(values[index], a.prefs.ShowTray, a.prefs.CmdQBackground) },
				)
			}},
		{"MessageShowTrayIcon", locales.T("messageShowTrayIcon"), "", locales.T("messageBackgroundRunningRequiresTrayIcon"), func() {
			shown := a.prefs.ShowTray
			if uikit.Switch(c, &shown, uikit.ToggleProps{
				Label: locales.T("messageShowTrayIcon"), Disabled: a.prefs.BackgroundEnabled(),
				Motion: a.motion(c),
			}).Changed() {
				a.setBackgroundPreferences(a.prefs.WindowClose, shown, a.prefs.CmdQBackground)
			}
		}},
	}
	if runtime.GOOS == "darwin" {
		backgroundFields = slices.Insert(backgroundFields, 2, settingField{
			id: "MessageHideDockIcon", label: locales.T("messageHideDockIcon"),
			help: locales.T("messageHideDockIconHelp"), control: func() {
				a.preferenceSwitch(c, locales.T("messageHideDockIcon"), &a.prefs.HideDockInBackground)
			},
		}, settingField{
			id: "MessageCommandQBackground", label: locales.T("messageCommandQBackground"),
			help: locales.T("messageCommandQBackgroundHelp"), control: func() {
				enabled := a.prefs.CmdQBackground
				if uikit.Switch(c, &enabled, uikit.ToggleProps{
					Label:  locales.T("messageCommandQBackground"),
					Motion: a.motion(c),
				}).Changed() {
					a.setBackgroundPreferences(a.prefs.WindowClose, a.prefs.ShowTray, enabled)
				}
			},
		})
	}
	a.settingsGroup(c, "MessageBackgroundRunning", locales.T("messageBackgroundRunning"), "", backgroundFields)
	a.migrationSettings(c)
}

func (a *app) appearanceSettings(c *ui.Context) {
	t := theme.Current()
	a.settingsGroup(c, "MessageAppTheme", locales.T("messageAppTheme"), "", []settingField{{"MessageAppTheme", locales.T("messageAppTheme"), "", "", func() {
		ui.Row(c).Gap(12).Width(t.Size.SettingsContent * 2 / 3).Children(func() {
			choice := a.appearance
			for index, label := range []string{locales.T("messageLight2"), locales.T("messageDark2"), locales.T("settingsLanguageSystem")} {
				uikit.ThemeCard(c, uikit.ThemeCardProps{Key: index, Label: label, Appearance: index,
					Selected: a.appearance == index, Choice: &choice, Motion: a.motion(c),
				}).OnClick(func() { a.setAppearance(index) })
			}
			if choice != a.appearance {
				a.setAppearance(choice)
			}
		})
	}}})
	a.settingsGroup(c, "MessageAccentColor", locales.T("messageAccentColor"), "", []settingField{{"MessageAccentColor", locales.T("messageAccentColor"), a.accentName(), "", func() {

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			colors := make([]color.NRGBA, 0, len(appAccentOptions))
			for _, option := range appAccentOptions {
				colors = append(colors, option.swatch(t))
			}
			choose := func(value string) {
				a.prefs.Accent = value
				a.syncAppearance()
				a.preferencesChanged()
			}
			uikit.AccentSwatch(c, uikit.AccentSwatchProps{
				Key: systemAccent, Label: locales.T("settingsLanguageSystem"), Selected: a.prefs.Accent == systemAccent,
				Colors: colors, SystemGradient: true,
			}).OnClick(func() { choose(systemAccent) })
			selected := savedAccentOption(a.prefs.Accent)
			for index, option := range appAccentOptions {
				uikit.AccentSwatch(c, uikit.AccentSwatchProps{
					Key: option.preset, Label: option.label(), Selected: selected == &appAccentOptions[index],
					Colors: colors[index : index+1],
				}).OnClick(func() { choose(option.legacy) })
			}
		})
	}}, {"MessagePreview", locales.T("messagePreview"), "", "", func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			uikit.Button(c, locales.T("messagePrimary"), uikit.ButtonProps{Variant: uikit.ButtonPrimary})
			a.settingsSegment(c, "accent-preview", locales.T("messagePreview"), []string{locales.T("messageOne"), locales.T("messageTwo")}, 0, func(int) {})
			on := true
			uikit.Progress(c.Key("accent-progress-preview"), uikit.ProgressProps{
				Value: 0.5, Height: t.Size.Progress, Track: t.Color.Border.Subtle, Fill: t.Color.Accent.Default,
			}).Width(24 * 2)
			uikit.Switch(
				c,
				&on,
				uikit.ToggleProps{Label: locales.T("messageSwitchPreview"), Disabled: true, Motion: a.motion(c)},
			)
		})
	}}})
	a.settingsGroup(c, "MessageAccessibility", locales.T("messageAccessibility"), locales.T("messageSystemReducedMotionStillAppliesToMygoControlsWhenAppReducedMotionIs"), []settingField{
		{"MessageReduceMotion", locales.T("messageReduceMotion"), "", locales.T("messageReduceMovementAndScalingWhileRetainingFadesAndColorTransitions"), func() {
			values := []string{"system", "on", "off"}
			a.settingsSegment(c, "reduce-motion", locales.T("messageReduceMotion"), []string{locales.T("settingsLanguageSystem"), locales.T("messageAlwaysOn"), locales.T("commonClose")}, slices.Index(values, a.prefs.ReduceMotion), func(index int) { a.prefs.ReduceMotion = values[index]; a.preferencesChanged() })
		}},
		{"MessageWindowTranslucency", locales.T("messageWindowTranslucency"), "", locales.T("messageFrostedWindowBackgroundOnMacosAndBlurWithinBarsDisabledWhenTheSystem"), func() {
			value := a.prefs.Translucency
			locked := a.reduceTransparency
			if locked {
				value = false
			}
			if uikit.Switch(
				c,
				&value,
				uikit.ToggleProps{Label: locales.T("messageWindowTranslucency"), Disabled: locked, Motion: a.motion(c)},
			).Changed() {
				a.prefs.Translucency = value
				a.syncAppearance()
				a.preferencesChanged()
			}
		}},
	})
}

const systemAccent = "system"

type appAccentOption struct {
	preset theme.AccentPreset
	legacy string
	label  func() string
	swatch func(*theme.Theme) color.NRGBA
}

// The picker keeps its original stored hex values for older application builds.
var appAccentOptions = [...]appAccentOption{
	{theme.AccentBlue, "#0a84ff", locales.Fn("messageBlue"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Blue }},
	{theme.AccentPurple, "#8e5cf7", locales.Fn("messagePurple"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Purple }},
	{theme.AccentPink, "#ec4899", locales.Fn("messagePink"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Pink }},
	{theme.AccentRed, "#ff3b30", locales.Fn("messageRed"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Red }},
	{theme.AccentOrange, "#ff9500", locales.Fn("messageOrange"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Orange }},
	{theme.AccentYellow, "#f5b400", locales.Fn("messageYellow"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Yellow }},
	{theme.AccentGreen, "#30c45a", locales.Fn("messageGreen"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Green }},
	{theme.AccentGraphite, "#8e8e93", locales.Fn("messageGraphite"),
		func(t *theme.Theme) color.NRGBA { return t.Color.AccentChoices.Graphite }},
}

func (a *app) accentName() string {
	if a.prefs.Accent == systemAccent {
		return locales.T("settingsLanguageSystem")
	}
	if option := savedAccentOption(a.prefs.Accent); option != nil {
		return option.label()
	}
	return a.prefs.Accent
}

func (a *app) terminalSettings(c *ui.Context) {
	if strings.TrimSpace(a.settingsUI.query) == "" {
		a.terminalPreview(c)
	}
	a.terminalColorSettings(c)
	a.terminalTextSettings(c)
}

func (a *app) terminalPreview(c *ui.Context) {
	t := theme.Current()
	scheme := termtheme.Current()
	prefs := a.terminal.prefs
	colors := uikit.ResolveTerminalColors(scheme, prefs.Background, false)
	style := terminalTextStyle{background: uikit.Color(colors.Background), boldIsBright: prefs.BoldIsBright}
	uikit.SettingsGroupBody(c).Clip().Children(func() {
		ui.Row(c).FillWidth().Padding(10, 14).Children(func() {
			uikit.SettingsGroupTitle(c, locales.T("messagePreview"), "", func() {
				uikit.Text(
					c,
					fmt.Sprintf(
						"%s · %s %.1f / %.0f · %s",
						scheme.Name,
						prefs.FontFamily[0],
						prefs.FontSize,
						prefs.LineHeight,
						[]string{locales.T("messageBlockCursor"), locales.T("messageBarCursor"), locales.T("messageUnderlineCursor")}[prefs.CursorShape],
					),
					uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary},
				)
			})
		})
		ui.Column(c).FillWidth().Padding(14).Background(uikit.Color(colors.Background)).
			TextColor(uikit.Color(colors.Foreground)).SelectionColor(uikit.Color(colors.Selection)).
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).Children(func() {
			ui.RichText(c, terminalSpans(terminalPreviewOutput(), scheme, style, 0, 0)...).
				FixedLineHeight(prefs.LineHeight).FillWidth()
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.RichText(c, terminalSpans(terminalLine{{Text: "deploy@prod-web-01", Foreground: terminalIndexed(2)}, {Text: ":/srv/app", Foreground: terminalIndexed(4)}, {Text: "$ "}}, scheme, style, 0, 0)...).FixedLineHeight(prefs.LineHeight)
				width := prefs.FontSize / 2
				height := prefs.FontSize
				if prefs.CursorShape == termtheme.CursorBar {
					width = t.Size.Divider
				} else if prefs.CursorShape == termtheme.CursorUnderline {
					height = t.Size.Divider
				}
				cursor := ui.Box(c).Size(width, height)
				ink := uikit.Color(scheme.Cursor)
				if !prefs.CursorBlink {
					cursor.Background(ink)
					return
				}
				// Blinking only changes paint, not the layout of the settings page.
				cursor.Draw(func(p *ui.Painter, r ui.Rect) {
					interval := termtheme.CursorBlinkInterval
					phase := time.Duration(p.Now().UnixNano())
					if phase/interval%2 == 0 {
						p.Fill(r, ink, 0)
					}
					p.After(interval - phase%interval)
				})
			})
		})
	})
}

func terminalPreviewOutput() terminalLine {
	return terminalLine{
		{Text: "deploy@prod-web-01", Foreground: terminalIndexed(2)},
		{Text: ":/srv/app", Foreground: terminalIndexed(4)},
		{Text: "$ git status -sb\n"},
		{Text: "## main...origin/main\n", Foreground: terminalIndexed(2)},
		{Text: " M ", Foreground: terminalIndexed(1)},
		{Text: "config/nginx.conf\n"},
		{Text: "?? ", Foreground: terminalIndexed(1)},
		{Text: "scripts/backup.sh"},
	}
}

func (a *app) terminalColorSettings(c *ui.Context) {
	if a.settingMatches(
		locales.T("messageColorSchemes"),
		"方案 跟随应用明暗 固定一种 配色 浅色外观时 深色外观时",
	) {
		uikit.SettingsGroup(c, uikit.SettingsGroupProps{
			Title: locales.T("messageColorSchemes"),
			Help:  locales.T("messageClickACardToAssignItsLightOrDarkSlotImportAcceptsGhostty"),
			Actions: func() {
				uikit.Button(
					c,
					locales.T("messageImportScheme"),
					uikit.ButtonProps{Disabled: a.terminal.importing},
				).OnClick(a.chooseTerminalTheme)
			},
		}, func() {
			uikit.SettingsRow(c, uikit.SettingsRowProps{
				Gap: 16, Title: locales.T("messageMode"), Help: locales.T("messageFollowSwitchBetweenTheLightAndDarkSchemesWithAppAppearance"),
				Control: func() {
					index := 0
					if a.terminal.mode.Kind == termtheme.FixedScheme {
						index = 1
					}
					a.settingsSegment(c, "scheme-mode", locales.T("messageColorSchemeMode"), []string{locales.T("messageFollowAppAppearance"), locales.T("messageFixedScheme")}, index, func(index int) {
						a.changeTerminalSettings(func() {
							if index == 0 {
								a.terminal.mode = termtheme.FollowAppTheme()
							} else {
								a.terminal.mode = termtheme.Fixed(termtheme.Current().Name)
							}
						})
					})
				},
			})
			names := termtheme.Names()
			a.schemeGrid(c, names)
			options := settingsSchemeOptions(c, names)
			if a.terminal.mode.Kind == termtheme.FollowApp {
				a.schemeSelectRow(c, locales.T("messageLightAppearance"), &a.terminal.followLight, options)
				a.schemeSelectRow(c, locales.T("messageDarkAppearance"), &a.terminal.followDark, options)
			} else {
				selected := a.terminal.mode.Name
				a.schemeSelectRow(c, locales.T("messageScheme"), &selected, options)
				if selected != a.terminal.mode.Name {
					a.changeTerminalSettings(func() { a.terminal.mode = termtheme.Fixed(selected) })
				}
			}
		})
	}
	a.settingsGroup(c, "MessageBackground", locales.T("messageBackground"), "", []settingField{{"MessageTerminalBackground", locales.T("messageTerminalBackground"), "", locales.T("messageSchemeUseItsBackgroundInAnyAppearanceMatchCardUseTheCardBackground"), func() {
		a.settingsSegment(c, "terminal-bg", locales.T("messageTerminalBackground"), []string{locales.T("messageSchemeDefault"), locales.T("messageMatchCard")}, int(a.terminal.prefs.Background), func(index int) {
			a.changeTerminalSettings(func() { a.terminal.prefs.Background = termtheme.BackgroundSource(index) })
		})
	}}})
}

func (a *app) schemeSelectRow(c *ui.Context, label string, value *string, options []uikit.Option[string]) {
	uikit.SettingsRow(c, uikit.SettingsRowProps{
		Key: label, Gap: 16, Divider: true, Title: label,
		Control: func() {
			selected := *value
			// The value is a per-frame copy; key the control independently of it.
			uikit.Select(c.Key("settings-scheme"), &selected, options, uikit.SelectProps{
				Motion: a.motion(c), Label: label,
			}).Width(theme.Current().Size.SettingsSelect)
			if selected != *value {
				a.changeTerminalSettings(func() { *value = selected })
			}
		},
	})
}

func (a *app) schemeGrid(c *ui.Context, allNames []string) {
	names := []string{termtheme.DefaultLight, termtheme.DefaultDark, "Dracula", "Nord"}
	for _, name := range allNames {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	count := len(names)
	if !a.settingsUI.allSchemes && count > 8 {
		names = names[:8]
	}
	ui.Column(c).FillWidth().Padding(6, 14, 16).Gap(12).Children(func() {
		for start := 0; start < len(names); start += 4 {
			ui.Row(c).FillWidth().Gap(12).Children(func() {
				for index := start; index < start+4; index++ {
					if index < len(names) {
						a.schemeCard(c, names[index])
					} else {
						ui.Box(c).Grow(1)
					}
				}
			})
		}
		if count > 8 {
			label := locales.Named("settingsSchemesCount", "count", count)
			if a.settingsUI.allSchemes {
				label = locales.T("messageShowFewer")
			}
			uikit.Button(c, label, uikit.ButtonProps{}).OnClick(func() { a.settingsUI.allSchemes = !a.settingsUI.allSchemes })
		}
	})
}

func (a *app) schemeCard(c *ui.Context, name string) {
	t := theme.Current()

	scheme, ok := termtheme.Lookup(name)
	if !ok {
		return
	}
	selected := a.terminal.mode.Kind == termtheme.FixedScheme && a.terminal.mode.Name == name
	badge := ""
	if a.terminal.mode.Kind == termtheme.FollowApp {
		if name == a.terminal.followLight {
			selected = true
			badge = locales.T("messageLight")
		}
		if name == a.terminal.followDark {
			selected = true
			badge = locales.T("messageDark")
		}
	}
	colors := uikit.ResolveTerminalColors(scheme, termtheme.BackgroundScheme, false)
	style := terminalTextStyle{background: uikit.Color(colors.Background), boldIsBright: a.terminal.prefs.BoldIsBright}
	item := uikit.SchemeCard(c, uikit.SchemeCardProps{
		Name: name, Badge: badge, Selected: selected, Background: colors.Background, Colors: scheme.ANSI[:8],
	}, func() {
		lines := [3]terminalLine{
			{{Text: "deploy@web", Foreground: terminalIndexed(2)}, {Text: ":~$ ls"}},
			{{Text: "src  ", Foreground: terminalIndexed(4)}, {Text: "bin  ", Foreground: terminalIndexed(6)}, {Text: "a.js", Foreground: terminalIndexed(5)}},
			{{Text: "WARN ", Foreground: terminalIndexed(3)}, {Text: "ERR ", Foreground: terminalIndexed(1)}, {Text: "ok"}},
		}
		for _, line := range lines {
			ui.RichText(c, terminalSpans(line, scheme, style, 0, 0)...).
				Height(t.Size.SchemePreviewLineHeight).FixedLineHeight(t.Size.SchemePreviewLineHeight).SingleLine().PassThrough()
		}
	}).OnClick(func() {
		a.changeTerminalSettings(func() {
			if a.terminal.mode.Kind == termtheme.FixedScheme {
				a.terminal.mode = termtheme.Fixed(name)
			} else if scheme.IsDark() {
				a.terminal.followDark = name
			} else {
				a.terminal.followLight = name
			}
		})
	})
	if _, imported := a.terminal.imported[name]; imported && !termtheme.IsBundled(name) {
		item.ContextMenu(a.importedThemeMenu(c, name))
	}
}

var terminalFontOptions = sync.OnceValue(func() []uikit.Option[string] {
	var fonts []string
	for _, family := range ui.FontFamilies() {
		if family.Monospaced {
			fonts = append(fonts, family.Name)
		}
	}
	if index := slices.Index(fonts, "JetBrains Mono"); index > 0 {
		copy(fonts[1:index+1], fonts[:index])
		fonts[0] = "JetBrains Mono"
	}
	return uikit.StringOptions(fonts)
})

func (a *app) terminalTextSettings(c *ui.Context) {
	t := theme.Current()
	a.settingsGroup(c, "MessageFont", locales.T("messageFont"), "", []settingField{
		{"MessageFont", locales.T("messageFont"), "", "", func() {
			selected := a.terminal.prefs.FontFamily[0]
			if uikit.Select(
				c,
				&selected,
				terminalFontOptions(),
				uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageFont")},
			).Width(t.Size.SettingsSelect).Label(locales.T("messageFont")).Changed() {
				a.changeTerminalSettings(func() { a.terminal.prefs.FontFamily = []string{selected, "monospace"} })
			}
		}},
		{"MessageFontSize", locales.T("messageFontSize"), "", "", func() {
			value := float64(a.terminal.prefs.FontSize)
			if settingsNumberInput(c, locales.T("messageFontSize"), &value, 9, 24, 0.5, t.Size.SettingsNumber) {
				a.changeTerminalSettings(func() {
					a.terminal.prefs.FontSize = float32(value)
					if !a.prefs.LineHeightEdited {
						defaults := termtheme.DefaultPrefs()
						a.terminal.prefs.LineHeight = float32(math.Round(
							value * float64(defaults.LineHeight) / float64(defaults.FontSize),
						))
					}
					a.terminal.prefs.LineHeight = max(a.terminal.prefs.LineHeight, float32(math.Ceil(value*1.2)))
				})
			}
			uikit.Text(c, "px", uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneTertiary})
		}},
		{"MessageLineHeight", locales.T("messageLineHeight"), "", "", func() {
			value := float64(a.terminal.prefs.LineHeight)
			if settingsNumberInput(c, locales.T("messageLineHeight"), &value, math.Ceil(float64(a.terminal.prefs.FontSize)*1.2), 40, 1, t.Size.SettingsNumber) {
				a.changeTerminalSettings(func() { a.terminal.prefs.LineHeight = float32(value); a.prefs.LineHeightEdited = true })
			}
			uikit.Text(c, "px", uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneTertiary})
		}},
	})
	a.settingsGroup(c, "MessageCursor", locales.T("messageCursor"), "", []settingField{
		{"MessageStyle", locales.T("messageStyle"), "", "", func() {
			a.settingsSegment(c, "cursor-shape", locales.T("messageCursorStyle"), []string{locales.T("messageBlock"), locales.T("messageBar"), locales.T("messageUnderline")}, int(a.terminal.prefs.CursorShape), func(index int) {
				a.changeTerminalSettings(func() { a.terminal.prefs.CursorShape = termtheme.CursorShape(index) })
			})
		}},
		{"MessageBlink", locales.T("messageBlink"), "", "", func() {
			value := a.terminal.prefs.CursorBlink
			if uikit.Switch(
				c,
				&value,
				uikit.ToggleProps{Label: locales.T("messageCursorBlink"), Motion: a.motion(c)},
			).Changed() {
				a.changeTerminalSettings(func() { a.terminal.prefs.CursorBlink = value })
			}
		}},
	})
}

func (a *app) fileSettings(c *ui.Context) {
	t := theme.Current()
	a.settingsGroup(c, "MessageDirectories", locales.T("messageDirectories"), "", []settingField{{"MessageDefaultLocalDirectory", locales.T("messageDefaultLocalDirectory"), "", locales.T("messageDirectoryOpenedWhenShowingTheLocalPane"), func() {
		if uikit.Input(
			c,
			&a.prefs.DefaultLocalDir,
			uikit.InputProps{Mono: true, Label: locales.T("messageDefaultLocalDirectory")},
		).Width(t.Size.SettingsSelect).Changed() {
			a.preferencesChanged()
		}
		uikit.IconButton(
			c,
			filesIcon,
			uikit.IconButtonProps{Key: "default-local-folder", Label: locales.T("messageChooseLocalDirectory"), Disabled: a.choosingDefaultLocalDir},
		).OnClick(a.chooseDefaultLocalDirectory)
	}}})
	a.settingsGroup(c, "MessageTransfers", locales.T("messageTransfers"), "", []settingField{
		{"MessageConcurrentTransfers", locales.T("messageConcurrentTransfers"), "", "", func() {
			value := float64(a.prefs.TransferParallel)
			if settingsNumberInput(c, locales.T("messageConcurrentTransfers"), &value, 1, 8, 1, t.Size.SettingsNumber) {
				a.prefs.TransferParallel = int(value)
				a.preferencesChanged()
			}
		}},
		{"MessageNameConflicts", locales.T("messageNameConflicts"), "", "", func() {
			values := []string{"ask", "overwrite", "skip", "rename"}
			a.settingsSegment(c, "conflict-policy", locales.T("messageNameConflicts"), []string{locales.T("messageAsk"), locales.T("messageOverwrite"), locales.T("messageSkip"), locales.T("messageRename")}, slices.Index(values, a.prefs.ConflictPolicy), func(index int) { a.prefs.ConflictPolicy = values[index]; a.preferencesChanged() })
		}},
	})
}

func (a *app) chooseDefaultLocalDirectory() {
	window := a.window
	if window == nil || a.choosingDefaultLocalDir {
		return
	}
	a.choosingDefaultLocalDir = true
	a.sshWorkers.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: window, Title: locales.T("messageDefaultLocalDirectory"), Directory: true})
		window.Update(func() {
			a.choosingDefaultLocalDir = false
			if err != nil {
				if a.settingsUI.open {
					a.settingsUI.notice = locales.ErrorText(err)
				} else {
					a.files.notice = &uikit.ToastProps{
						ID: locales.T("messageUnableToChooseLocalDirectory") + err.Error(), Tone: uikit.ToneDanger,
						Title: locales.Key("messageUnableToChooseLocalDirectory2"), Detail: locales.ErrorText(err),
					}
				}
				return
			}
			if len(paths) > 0 {
				a.prefs.DefaultLocalDir = paths[0]
				a.preferencesChanged()
			}
		})
	})
}
