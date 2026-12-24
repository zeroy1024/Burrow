package settingsview

import (
	"image/color"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type settingsCategoryMeta struct {
	cat                 Category
	id, label, subtitle string
	icon                *ui.SVG
}

func settingsCategories() [categoryCount]settingsCategoryMeta {
	return [categoryCount]settingsCategoryMeta{
		CategoryGeneral: {
			cat: CategoryGeneral, id: CategoryGeneral.ID(),
			label: locales.T("messageGeneral"), subtitle: locales.T("messageLanguageStartupAndTabs"),
			icon: uikit.IconSVG(uikit.IconSettings),
		},
		CategoryAppearance: {
			cat: CategoryAppearance, id: CategoryAppearance.ID(),
			label: locales.T("messageAppearance"), subtitle: locales.T("messageThemeAccentAndMotion"),
			icon: uikit.IconSVG(uikit.IconPalette),
		},
		CategoryTerminal: {
			cat: CategoryTerminal, id: CategoryTerminal.ID(),
			label: locales.T("messageTerminal"), subtitle: locales.T("messageColorsBackgroundFontAndCursorChangesApplyImmediately"),
			icon: uikit.IconSVG(uikit.IconTerminal),
		},
		CategoryFiles: {
			cat: CategoryFiles, id: CategoryFiles.ID(),
			label: locales.T("filesTitle"), subtitle: locales.T("messageDirectoriesTransfersAndNameConflicts"),
			icon: uikit.IconSVG(uikit.IconFiles),
		},
		CategoryShortcuts: {
			cat: CategoryShortcuts, id: CategoryShortcuts.ID(),
			label: locales.T("messageKeyboardShortcuts"), subtitle: locales.T("messageClickAShortcutToRecordEscCancelsDeleteClears"),
			icon: uikit.IconSVG(uikit.IconTextCursor),
		},
		CategoryExtensions: {
			cat: CategoryExtensions, id: CategoryExtensions.ID(),
			label: locales.T("extensionsTitle"), subtitle: locales.T("extensionsSubtitle"), icon: uikit.IconSVG(uikit.IconGrid),
		},
		CategoryKeys: {
			cat: CategoryKeys, id: CategoryKeys.ID(),
			label: locales.T("messageKeysCredentials"), subtitle: locales.T("messagePrivateKeysSshAgentAndSavedPasswords"),
			icon: uikit.IconSVG(uikit.IconLock),
		},
		CategoryAbout: {
			cat: CategoryAbout, id: CategoryAbout.ID(),
			label: locales.T("aboutTitle"), subtitle: locales.T("messageBurrowAndOpenSourceLicenses"),
			icon: uikit.IconSVG(uikit.IconInfo),
		},
	}
}

type settingField struct {
	id                       any
	label, description, help string
	keywords                 string
	control                  func()
}

func (v *View) settingsSidebar(c *ui.Context) {
	ui.Column(c).Fill().Children(func() {
		uikit.SiderHeader(c, uikit.SiderHeaderProps{Title: locales.T("settingsTitle"), HideAdd: true})
		uikit.SearchField(c.Key("settings-search"), &v.query, uikit.SearchProps{
			Label:       locales.T("messageSearchSettings"),
			Placeholder: locales.T("messageSearchSettings"),
			Kbd:         ShortcutDisplay(v.ShortcutBinding("host.search")),
			Icon:        uikit.IconSVG(uikit.IconSearch),
			Handle:      &v.searchHandle,
		})
		categories := settingsCategories()
		navList := ui.Column(c).Key("settings-nav-list").FillWidth().Padding(theme.SpaceXS, theme.SpaceSM)
		items := make([]ui.Element, len(categories))
		navList.Children(func() {
			for index, category := range categories {
				cat := Category(index)
				items[index] = uikit.SettingsNavItem(c, uikit.SettingsNavItemProps{
					Key:      category.id,
					Label:    category.label,
					Icon:     category.icon,
					Selected: v.category == cat,
				}).OnClick(func() { v.SetCategory(cat) })
			}
		})
		uikit.AnimateSettingsNavPill(c, navList, items, int(v.category), v.reduceMotion(c))
		ui.Box(c).Grow(1)
		ui.Row(c).FillWidth().
			Padding(theme.SpaceSM, theme.SpaceLG).Gap(theme.SpaceSM).AlignItems(ui.Center).Children(func() {
			uikit.Icon(c, uikit.IconSVG(uikit.IconInfo), uikit.IconProps{Tone: uikit.ToneTertiary})
			uikit.Text(c, "Burrow "+v.appVersion(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneTertiary})
		})
	})
}

func (v *View) settingsContent(c *ui.Context) {
	if v.recording != "" {
		searching := strings.TrimSpace(v.query) != ""
		visible := !searching && v.category == CategoryShortcuts || searching && v.CategoryHasMatch(CategoryShortcuts)
		if visible {
			visible = slices.ContainsFunc(DefaultShortcutActions(), func(action ShortcutAction) bool {
				return action.ID == v.recording && v.SettingMatches(
					action.Label,
					action.Group+locales.T("messageKeyboardShortcuts"),
				)
			})
		}
		if !visible {
			v.CancelShortcutRecording()
		}
	}
	t := v.palette()
	env := v.themeEnv()
	searching := strings.TrimSpace(v.query) != ""
	reduced := v.reduceMotion(c)
	var switchTransition ui.ElementTransition
	if !reduced {
		enter := ui.Motion{Opacity: 1, Y: 4}
		anim := ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}
		switchTransition = ui.ElementTransition{
			Colors:    true,
			Animation: &anim,
			Enter:     &enter,
		}
	}
	stageKey := any(v.category)
	if searching {
		stageKey = "search"
	}
	categories := settingsCategories()
	// The navigation has a fixed width, so the content takes the remainder.
	uikit.Card(c, env.CardProps(c, uikit.CardDefault)).Key("settings-content").Basis(0).Grow(1).MinWidth(0).FillHeight().Children(func() {
		ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.LG, t.Size.SettingsHeaderPaddingX).
			BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(uikit.Color(t.Color.Border.Divider)).AlignItems(ui.Center).Children(func() {
			category := categories[v.category]
			ui.Box(c).Key("settings-header-stage").Basis(0).Grow(1).MinWidth(0).Children(func() {
				header := ui.Column(c).Key(stageKey).FillWidth().Gap(t.Space.XS)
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
		scroll := &v.scroll[v.category]
		viewport.Children(func() {
			contentScroll := ui.Scroll(c).Fill().TrackScroll(scroll).Children(func() {
				ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Box(c).Key("settings-content-stage").FillWidth().MaxWidth(t.Size.SettingsContent + 2*t.Size.SettingsHeaderPaddingX).Children(func() {
						content := ui.Column(c).Key(stageKey).FillWidth().
							Padding(t.Space.XL, t.Size.SettingsHeaderPaddingX).Gap(t.Space.XL)
						if !reduced {
							content.Transition(switchTransition)
						}
						content.Children(func() {
							if !v.notice.Empty() {
								uikit.Banner(c, v.notice.String(), uikit.BannerProps{
									Tone: uikit.ToneDanger,
									Icon: uikit.IconSVG(uikit.IconAlertCircle),
									Trailing: func() {
										if uikit.IconButton(c, uikit.IconClose, uikit.IconButtonProps{
											Label: locales.T("commonClose"),
											Size:  uikit.SizeSm,
										}).Clicked() {
											v.ClearNotice()
										}
									},
								})
							}
							if searching {
								// A category can match keywords without producing any visible rows.
								v.searchMatched = false
								for index := Category(0); index < categoryCount; index++ {
									if v.CategoryHasMatch(index) {
										v.settingsCategoryContent(c, index)
									}
								}
								if !v.searchMatched {
									uikit.EmptyMessage(c, locales.T("messageNoMatchingSettings"), uikit.EmptySettingsSearch)
								}
							} else {
								v.settingsCategoryContent(c, v.category)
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

func (v *View) settingsCategoryContent(c *ui.Context, cat Category) {
	switch cat {
	case CategoryGeneral:
		v.generalSettings(c)
	case CategoryAppearance:
		v.appearanceSettings(c)
	case CategoryTerminal:
		v.terminalSettings(c)
	case CategoryFiles:
		v.fileSettings(c)
	case CategoryShortcuts:
		v.shortcutSettings(c)
	case CategoryExtensions:
		v.extensionSettings(c)
	case CategoryKeys:
		v.keySettings(c)
	case CategoryAbout:
		v.aboutSettings(c)
	}
}

// SettingMatches reports whether the current search query matches label/description
// using case-insensitive rune subsequence matching.
func (v *View) SettingMatches(label, description string) bool {
	query := strings.ToLower(strings.TrimSpace(v.query))
	if query == "" {
		return true
	}
	needle := []rune(query)
	if matchesSettingText(needle, label+" "+description) {
		return true
	}
	aliases := categorySearchCorpus().aliases
	for _, text := range []string{label, description} {
		for _, alias := range aliases[text] {
			if matchesSettingText(needle, alias) {
				return true
			}
		}
	}
	return false
}

func matchesSettingText(needle []rune, text string) bool {
	at := 0
	for _, r := range strings.ToLower(text) {
		if r == needle[at] {
			at++
			if at == len(needle) {
				return true
			}
		}
	}
	return false
}

type settingsSearchIndex struct {
	categories [categoryCount]string
	aliases    map[string][]string
}

var categorySearchCorpus = sync.OnceValue(func() settingsSearchIndex {
	index := settingsSearchIndex{aliases: make(map[string][]string)}
	keywords := func(keys ...string) string {
		return indexKeywords(index.aliases, keys...)
	}
	index.categories = [categoryCount]string{
		CategoryGeneral: keywords(
			"messageGeneral", "settingsLanguage", "settingsLanguageSystem",
			"messageStartupTabs", "messageRestoreSessionsOnStartup",
			"messageWhenTheLastTabCloses", "messageKeepWindow", "messageCloseWindow", "messageQuitApp",
			"messageConfirmBeforeClosingAnActiveConnection", "messageBackgroundRunning",
			"messageWhenTheMainWindowCloses", "messageRunInBackground",
			"messageShowTrayIcon", "messageHideDockIcon", "messageCommandQBackground",
			"messageChangesApplyImmediately", "messageReopenTabsFromThePreviousSessionWithoutSubmittingPasswords",
			"messageBackgroundRunningKeepsServicesAndConnections", "messageBackgroundRunningRequiresTrayIcon",
			"messageHideDockIconHelp", "messageCommandQBackgroundHelp",
			"migrationTitle", "migrationExport", "migrationExportDescription",
			"migrationImport", "migrationImportDescription",
		) + "English agent MCP Dock Command Q ⌘Q",
		CategoryAppearance: keywords(
			"messageAppearance", "messageAppTheme", "messageLight2", "messageDark2",
			"settingsLanguageSystem", "messageAccentColor", "messagePreview",
			"messageAccessibility", "messageReduceMotion", "messageWindowTranslucency",
			"messageReduceMovementAndScalingWhileRetainingFadesAndColorTransitions",
			"messageFrostedWindowBackgroundOnMacosAndBlurWithinBarsDisabledWhenTheSystem",
		) + "macOS blur glass",
		CategoryTerminal: keywords(
			"messageTerminal", "messageColorSchemes", "messageFollowAppAppearance",
			"messageFixedScheme", "messageLightAppearance", "messageDarkAppearance",
			"messageScheme", "messageTerminalBackground", "messageSchemeDefault",
			"messageMatchCard", "messageFont", "messageFontSize", "messageLineHeight",
			"messageCursor", "messageStyle", "messageBlink", "messageImportScheme",
			"messageSchemeUseItsBackgroundInAnyAppearanceMatchCardUseTheCardBackground",
		) + cursorStyleKeywords() + cursorBlinkKeywords(),
		CategoryFiles: keywords(
			"filesTitle", "messageDirectories", "messageDefaultLocalDirectory", "messageDirectoryOpenedWhenShowingTheLocalPane",
			"messageTransfers", "messageConcurrentTransfers", "messageNameConflicts",
			"messageAsk", "messageOverwrite", "messageSkip", "messageRename",
		),
		CategoryShortcuts: keywords(
			"messageKeyboardShortcuts", "messageNewSession", "messageClosePaneOrTab",
			"messageReopenClosedTab", "messageReconnectCurrentSession",
			"messageSelectPaneOrTab", "messagePreviousPaneOrTab", "messageNextPaneOrTab",
			"messageToggleSidebar", "messageTerminalMode", "messageFileTransferMode",
			"messageSplitPane", "messageSearchCurrentPage", "settingsTitle",
		),
		CategoryExtensions: keywords("extensionsTitle", "extensionsSubtitle", "gatewayTunnelsAndNetworks", "extensionsCategoryBastion", "extensionDisableAction") + "WireGuard EasyTier ZeroTier Tailscale JumpServer",
		CategoryKeys: keywords(
			"messageKeysCredentials", "messagePrivateKeys", "messageImport2", "messageGenerate2",
			"messageSavedPasswords", "messageClearAll2", "messageAppUnlock",
			"messageRequireUnlockingWhenOpeningTheApp", "messageChangePassword", "messageUnlockPassword",
			"messageRequireTheUnlockPasswordEachTimeBurrowStarts",
		) + "ssh-agent add refresh credentials",
		CategoryAbout: keywords(
			"aboutTitle", "aboutProject", "messageBurrowVersion", "updateTitle",
			"updateCheck", "updateAutomatic", "updateChannel", "updateChannelStable",
			"updateChannelPreview", "updateSystemProxy", "updateMirror",
			"updateAutomaticDetail", "updateChannelDetail", "updateSystemProxyDetail", "updateMirrorDetail",
			"messageOpenSourceLicenses",
		) + "GitHub zeroy1024 Burrow MyGo Catppuccin Dracula Nord JetBrains Mono",
	}
	return index
})

// CategoryHasMatch reports whether category cat contains any setting matching the
// active search query.
func (v *View) CategoryHasMatch(cat Category) bool {
	if cat < 0 || cat >= categoryCount {
		return false
	}
	if cat == CategoryAbout {
		for _, notice := range v.dependencyNotices() {
			if v.SettingMatches(notice.Name.String(), notice.License) {
				return true
			}
		}
	}
	if cat == CategoryKeys && v.securitySettingsMatch() {
		return true
	}
	categories := settingsCategories()
	return v.SettingMatches(categories[cat].label, categorySearchCorpus().categories[cat])
}

func (v *View) settingsText(c *ui.Context, text string, props uikit.TextProps, size float32) {
	query := []rune(strings.ToLower(strings.TrimSpace(v.query)))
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
			ink = uikit.Color(v.palette().Color.Text.Accent)
			at++
		}
		spans = append(spans, ui.Span{Text: string(r), Color: ink})
	}
	ui.RichText(c, spans...).Font(font.Family).FontSize(font.Size).FontWeight(font.Weight)
}

func (v *View) renderSettingsGroup(c *ui.Context, props uikit.SettingsGroupProps, content func()) {
	v.searchMatched = true
	uikit.SettingsGroup(c, props, content)
}

func (v *View) settingsGroup(c *ui.Context, id, title, help string, fields []settingField) {
	if !v.SettingMatches(title, help) {
		fields = slices.DeleteFunc(fields, func(field settingField) bool {
			return !v.SettingMatches(field.label, field.description) && !v.SettingMatches(field.label, field.help) &&
				(field.keywords == "" || !v.SettingMatches("", field.keywords))
		})
	}
	if len(fields) == 0 {
		return
	}
	t := v.palette()
	v.renderSettingsGroup(c, uikit.SettingsGroupProps{Key: id, Title: title, Help: help}, func() {
		for index, field := range fields {
			uikit.SettingsRow(c, uikit.SettingsRowProps{
				Key: field.id, Gap: t.Space.LG, Title: field.label, Detail: field.description,
				Divider: index > 0,
				Text: func() {
					uikit.SettingsLabel(c, field.help, func() {
						v.settingsText(c, field.label, uikit.TextProps{}, t.Font.Size.BodyLg)
					})
					if field.description != "" {
						v.settingsText(c, field.description, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}, t.Font.Size.Footnote)
					}
				},
				Control: func() {
					ui.Row(c).Gap(t.Space.SM).Shrink(0).AlignItems(ui.Center).Children(field.control)
				},
			})
		}
	})
}

func (v *View) settingsSegment(c *ui.Context, id, label string, options []string, current int, change func(int)) {
	items := make([]uikit.SegItem, len(options))
	for index, option := range options {
		items[index] = uikit.SegItem{Label: option}
	}
	if uikit.Segmented(c.Key(id), &current, items, uikit.SegmentedProps{Motion: v.motion(c), Label: label}).Changed() {
		change(current)
	}
}

func (v *View) preferenceSwitch(c *ui.Context, label string, value *bool) {
	t := v.palette()
	if uikit.Switch(c, value, uikit.ToggleProps{Label: label, Motion: v.motion(c)}).
		Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(label).Changed() {
		v.preferencesChanged()
	}
}

func settingsNumberInput(c *ui.Context, label string, value *float64, lo, hi, step float64, width float32) bool {
	return uikit.NumberInput(c, value, uikit.NumberInputProps{
		Key: label, Label: label, Min: lo, Max: hi, Step: step, Width: width,
	})
}

func (v *View) generalSettings(c *ui.Context) {
	v.settingsGroup(c, "SettingsLanguage", locales.T("settingsLanguage"), "", []settingField{{
		id: "SettingsLanguage", label: locales.T("settingsLanguage"), help: locales.T("messageChangesApplyImmediately"),
		control: func() {
			options := []uikit.Option[string]{{Value: "", Label: locales.T("settingsLanguageSystem")}}
			for _, tag := range v.supportedLocales() {
				options = append(options, uikit.Option[string]{Value: tag, Label: i18n.Autonym(tag)})
			}
			if uikit.Select(c, &v.prefs.Locale, options, uikit.SelectProps{Motion: v.motion(c), Label: locales.T("settingsLanguage")}).
				Width(v.palette().Size.SettingsContent / 3).Label(locales.T("settingsLanguage")).Changed() {
				if v.deps.SetLocale != nil {
					v.deps.SetLocale(v.prefs.Locale)
				}
				v.preferencesChanged()
			}
		},
	}})
	v.settingsGroup(c, "MessageStartupTabs", locales.T("messageStartupTabs"), "", []settingField{
		{
			id: "MessageRestoreSessionsOnStartup", label: locales.T("messageRestoreSessionsOnStartup"),
			help: locales.T("messageReopenTabsFromThePreviousSessionWithoutSubmittingPasswords"),
			control: func() {
				v.preferenceSwitch(c, locales.T("messageRestoreSessionsOnStartup"), &v.prefs.RestoreSessions)
			},
		},
		{
			id: "MessageWhenTheLastTabCloses", label: locales.T("messageWhenTheLastTabCloses"),
			control: func() {
				values := []string{"keep", "closeWindow", "quit"}
				v.settingsSegment(c, "last-tab-close", locales.T("messageWhenTheLastTabCloses"),
					[]string{locales.T("messageKeepWindow"), locales.T("messageCloseWindow"), locales.T("messageQuitApp")},
					slices.Index(values, v.prefs.LastTabClose),
					func(index int) {
						v.prefs.LastTabClose = values[index]
						v.preferencesChanged()
					})
			},
		},
		{
			id: "MessageConfirmBeforeClosingAnActiveConnection", label: locales.T("messageConfirmBeforeClosingAnActiveConnection"),
			control: func() {
				v.preferenceSwitch(c, locales.T("messageConfirmBeforeClosingAnActiveConnection"), &v.prefs.ConfirmCloseActive)
			},
		},
	})
	backgroundFields := []settingField{
		{
			id: "MessageWhenTheMainWindowCloses", label: locales.T("messageWhenTheMainWindowCloses"),
			help: locales.T("messageBackgroundRunningKeepsServicesAndConnections"),
			control: func() {
				values := []string{"quit", "background"}
				v.settingsSegment(c, "window-close", locales.T("messageWhenTheMainWindowCloses"),
					[]string{locales.T("messageQuitApp"), locales.T("messageRunInBackground")},
					slices.Index(values, v.prefs.WindowClose),
					func(index int) { v.setBackgroundPreferences(values[index], v.prefs.ShowTray, v.prefs.CmdQBackground) },
				)
			},
		},
		{
			id: "MessageShowTrayIcon", label: locales.T("messageShowTrayIcon"),
			help: locales.T("messageBackgroundRunningRequiresTrayIcon"),
			control: func() {
				shown := v.prefs.ShowTray
				if uikit.Switch(c, &shown, uikit.ToggleProps{
					Label:    locales.T("messageShowTrayIcon"),
					Disabled: v.prefs.BackgroundEnabled(),
					Motion:   v.motion(c),
				}).Changed() {
					v.setBackgroundPreferences(v.prefs.WindowClose, shown, v.prefs.CmdQBackground)
				}
			},
		},
	}
	if runtime.GOOS == "darwin" {
		backgroundFields = slices.Insert(backgroundFields, 2,
			settingField{
				id: "MessageHideDockIcon", label: locales.T("messageHideDockIcon"),
				help: locales.T("messageHideDockIconHelp"),
				control: func() {
					v.preferenceSwitch(c, locales.T("messageHideDockIcon"), &v.prefs.HideDockInBackground)
				},
			},
			settingField{
				id: "MessageCommandQBackground", label: locales.T("messageCommandQBackground"),
				help: locales.T("messageCommandQBackgroundHelp"),
				control: func() {
					enabled := v.prefs.CmdQBackground
					if uikit.Switch(c, &enabled, uikit.ToggleProps{
						Label:  locales.T("messageCommandQBackground"),
						Motion: v.motion(c),
					}).Changed() {
						v.setBackgroundPreferences(v.prefs.WindowClose, v.prefs.ShowTray, enabled)
					}
				},
			},
		)
	}
	v.settingsGroup(c, "MessageBackgroundRunning", locales.T("messageBackgroundRunning"), "", backgroundFields)
	v.migrationSettings(c)
}

func (v *View) appearanceSettings(c *ui.Context) {
	t := v.palette()
	env := v.themeEnv()
	v.settingsGroup(c, "MessageAppTheme", locales.T("messageAppTheme"), "", []settingField{{
		id: "MessageAppTheme", label: locales.T("messageAppTheme"),
		control: func() {
			ui.Row(c).Gap(t.Space.MD).Width(t.Size.SettingsContent * 2 / 3).Children(func() {
				choice := v.appearance
				for index, label := range []string{locales.T("messageLight2"), locales.T("messageDark2"), locales.T("settingsLanguageSystem")} {
					uikit.ThemeCard(c, uikit.ThemeCardProps{
						Key: index, Label: label, Appearance: index,
						Selected: v.appearance == index, Choice: &choice, Motion: v.motion(c),
					}).OnClick(func() { v.SetAppearance(index) })
				}
				if choice != v.appearance {
					v.SetAppearance(choice)
				}
			})
		},
	}})
	v.settingsGroup(c, "MessageAccentColor", locales.T("messageAccentColor"), "", []settingField{
		{
			id: "MessageAccentColor", label: locales.T("messageAccentColor"), description: v.AccentName(),
			control: func() {
				ui.Row(c).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
					colors := make([]color.NRGBA, 0, len(appAccentOptions))
					for _, option := range appAccentOptions {
						colors = append(colors, option.swatch(t))
					}
					choose := func(value string) {
						v.prefs.Accent = value
						v.SyncAppearance()
						v.preferencesChanged()
					}
					uikit.AccentSwatch(c, uikit.AccentSwatchProps{
						Key: systemAccent, Label: locales.T("settingsLanguageSystem"), Selected: v.prefs.Accent == systemAccent,
						Colors: colors, SystemGradient: true,
					}).OnClick(func() { choose(systemAccent) })
					selected := savedAccentOption(v.prefs.Accent)
					for index, option := range appAccentOptions {
						uikit.AccentSwatch(c, uikit.AccentSwatchProps{
							Key: option.preset, Label: option.label(), Selected: selected == &appAccentOptions[index],
							Colors: colors[index : index+1],
						}).OnClick(func() { choose(option.legacy) })
					}
				})
			},
		},
		{
			id: "MessagePreview", label: locales.T("messagePreview"),
			control: func() {
				ui.Row(c).Gap(t.Space.MD).AlignItems(ui.Center).Children(func() {
					uikit.Button(c, locales.T("messagePrimary"), uikit.ButtonProps{Variant: uikit.ButtonPrimary})
					v.settingsSegment(c, "accent-preview", locales.T("messagePreview"), []string{locales.T("messageOne"), locales.T("messageTwo")}, 0, func(int) {})
					on := true
					uikit.Progress(c.Key("accent-progress-preview"), uikit.ProgressProps{
						Value: 0.5, Height: t.Size.Progress, Track: t.Color.Border.Subtle, Fill: t.Color.Accent.Default,
					}).Width(2 * t.Size.ControlSm)
					uikit.Switch(c, &on, uikit.ToggleProps{Label: locales.T("messageSwitchPreview"), Disabled: true, Motion: v.motion(c)})
				})
			},
		},
	})
	v.settingsGroup(c, "MessageAccessibility", locales.T("messageAccessibility"), locales.T("messageSystemReducedMotionStillAppliesToMygoControlsWhenAppReducedMotionIs"), []settingField{
		{
			id: "MessageReduceMotion", label: locales.T("messageReduceMotion"),
			help: locales.T("messageReduceMovementAndScalingWhileRetainingFadesAndColorTransitions"),
			control: func() {
				values := []string{"system", "on", "off"}
				v.settingsSegment(c, "reduce-motion", locales.T("messageReduceMotion"),
					[]string{locales.T("settingsLanguageSystem"), locales.T("messageAlwaysOn"), locales.T("commonClose")},
					slices.Index(values, v.prefs.ReduceMotion),
					func(index int) {
						v.prefs.ReduceMotion = values[index]
						v.preferencesChanged()
					})
			},
		},
		{
			id: "MessageWindowTranslucency", label: locales.T("messageWindowTranslucency"),
			help: locales.T("messageFrostedWindowBackgroundOnMacosAndBlurWithinBarsDisabledWhenTheSystem"),
			control: func() {
				value := v.prefs.Translucency
				locked := env.ReduceTransparency || v.reduceTransparency
				if locked {
					value = false
				}
				if uikit.Switch(c, &value, uikit.ToggleProps{
					Label: locales.T("messageWindowTranslucency"), Disabled: locked, Motion: v.motion(c),
				}).Changed() {
					v.prefs.Translucency = value
					v.SyncAppearance()
					v.preferencesChanged()
				}
			},
		},
	})
}

func (v *View) fileSettings(c *ui.Context) {
	t := v.palette()
	v.settingsGroup(c, "MessageDirectories", locales.T("messageDirectories"), "", []settingField{{
		id: "MessageDefaultLocalDirectory", label: locales.T("messageDefaultLocalDirectory"),
		help: locales.T("messageDirectoryOpenedWhenShowingTheLocalPane"),
		control: func() {
			if uikit.Input(c, &v.prefs.DefaultLocalDir, uikit.InputProps{
				Mono: true, Label: locales.T("messageDefaultLocalDirectory"),
			}).Width(t.Size.SettingsSelect).Changed() {
				v.preferencesChanged()
			}
			uikit.IconButton(c, uikit.IconSVG(uikit.IconFiles), uikit.IconButtonProps{
				Key:      "default-local-folder",
				Variant:  uikit.IconOnGroup,
				Label:    locales.T("messageChooseLocalDirectory"),
				Disabled: v.choosingDefaultLocalDir,
			}).OnClick(v.chooseDefaultLocalDirectory)
		},
	}})
	v.settingsGroup(c, "MessageTransfers", locales.T("messageTransfers"), "", []settingField{
		{
			id: "MessageConcurrentTransfers", label: locales.T("messageConcurrentTransfers"),
			control: func() {
				value := float64(v.prefs.TransferParallel)
				if settingsNumberInput(c, locales.T("messageConcurrentTransfers"), &value, 1, 8, 1, t.Size.SettingsNumber) {
					v.prefs.TransferParallel = int(value)
					v.preferencesChanged()
				}
			},
		},
		{
			id: "MessageNameConflicts", label: locales.T("messageNameConflicts"),
			control: func() {
				values := []string{"ask", "overwrite", "skip", "rename"}
				v.settingsSegment(c, "conflict-policy", locales.T("messageNameConflicts"),
					[]string{locales.T("messageAsk"), locales.T("messageOverwrite"), locales.T("messageSkip"), locales.T("messageRename")},
					slices.Index(values, v.prefs.ConflictPolicy),
					func(index int) {
						v.prefs.ConflictPolicy = values[index]
						v.preferencesChanged()
					})
			},
		},
	})
}

func (v *View) chooseDefaultLocalDirectory() {
	if v.deps.Dialogs == nil || v.choosingDefaultLocalDir {
		return
	}
	v.choosingDefaultLocalDir = true
	v.deps.Dialogs.OpenDirectoryAsync(v.appCtx(), desktophost.OpenFileOptions{
		Title: locales.T("messageDefaultLocalDirectory"),
	}, func(dir string, err error) {
		v.choosingDefaultLocalDir = false
		if err != nil {
			v.showToast(nil, desktophost.Toast{
				ID:         locales.T("messageUnableToChooseLocalDirectory") + err.Error(),
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageUnableToChooseLocalDirectory2"),
				DetailText: locales.ErrorText(err),
			})
			v.invalidate()
			return
		}
		if dir != "" {
			v.prefs.DefaultLocalDir = dir
			v.preferencesChanged()
		}
	})
}
