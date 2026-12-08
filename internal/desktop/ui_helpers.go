package desktop

import (
	"fmt"
	"image/color"
	"slices"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

var (
	sidebarIcon    = uikit.IconSVG(uikit.IconSidebar)
	splitIcon      = uikit.IconSVG(uikit.IconSplit)
	terminalIcon   = uikit.IconSVG(uikit.IconTerminal)
	filesIcon      = uikit.IconSVG(uikit.IconFiles)
	mcpIcon        = uikit.IconSVG(uikit.IconMCP)
	settingsIcon   = uikit.IconSVG(uikit.IconSettings)
	plusIcon       = uikit.IconSVG(uikit.IconPlus)
	closeIcon      = uikit.IconSVG(uikit.IconClose)
	searchIcon     = uikit.IconSVG(uikit.IconSearch)
	chevronIcon    = uikit.IconSVG(uikit.IconChevronDown)
	moreIcon       = uikit.IconSVG(uikit.IconMore)
	paletteIcon    = uikit.IconSVG(uikit.IconPalette)
	textCursorIcon = uikit.IconSVG(uikit.IconTextCursor)
	infoIcon       = uikit.IconSVG(uikit.IconInfo)
	serverIcon     = uikit.IconSVG(uikit.IconServer)
	activityIcon   = uikit.IconSVG(uikit.IconActivity)
	expandIcon     = uikit.IconSVG(uikit.IconExpand)
	restoreIcon    = uikit.IconSVG(uikit.IconRestore)
	lockIcon       = uikit.IconSVG(uikit.IconLock)
	routeIcon      = uikit.IconSVG(uikit.IconRoute)
	globeIcon      = uikit.IconSVG(uikit.IconGlobe)
	botIcon        = uikit.IconSVG(uikit.IconBot)
	folderIcon     = uikit.IconSVG(uikit.IconFolder)
	folderLockIcon = uikit.IconSVG(uikit.IconFolderLock)
)

type systemStyle struct {
	name  string
	color color.NRGBA
	icon  *ui.SVG
	ids   []string // os-release ID values shown with this logo
}

// Indexes are persisted for file connections; append new systems only.
const (
	linuxSystem   = profile.SystemLinux
	macOSSystem   = profile.SystemMacOS
	windowsSystem = profile.SystemWindows
)

func brand(hex uint32) color.NRGBA {
	return color.NRGBA{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex), A: 0xff}
}

// Colors are the logos' official ones; uikit.OSLogoInk adjusts contrast per theme.
var systems = [profile.SystemCount]systemStyle{
	profile.SystemUbuntu:        {name: "Ubuntu", color: brand(0xE95420), icon: uikit.LogoIcon(ubuntuLogo), ids: []string{"ubuntu"}},
	profile.SystemDebian:        {name: "Debian", color: brand(0xA81D33), icon: uikit.LogoIcon(debianLogo), ids: []string{"debian"}},
	profile.SystemCentOS:        {name: "CentOS", color: brand(0x262577), icon: uikit.LogoIcon(centosLogo), ids: []string{"centos"}},
	profile.SystemAlpine:        {name: "Alpine", color: brand(0x0D597F), icon: uikit.LogoIcon(alpineLogo), ids: []string{"alpine"}},
	profile.SystemFedora:        {name: "Fedora", color: brand(0x51A2DA), icon: uikit.LogoIcon(fedoraLogo), ids: []string{"fedora"}},
	profile.SystemLinux:         {name: "Linux", color: brand(0xFCC624), icon: uikit.LogoIcon(linuxLogo)},
	profile.SystemArch:          {name: "Arch", color: brand(0x1793D1), icon: uikit.LogoIcon(archLogo), ids: []string{"arch"}},
	profile.SystemMacOS:         {name: "macOS", color: brand(0x000000), icon: uikit.LogoIcon(appleLogo), ids: []string{"macos"}},
	profile.SystemWindows:       {name: "Windows", color: brand(0x0078D4), icon: uikit.LogoIcon(windowsLogo), ids: []string{"windows"}},
	profile.SystemRedHat:        {name: "Red Hat", color: brand(0xEE0000), icon: uikit.LogoIcon(redHatLogo), ids: []string{"rhel"}},
	profile.SystemRockyLinux:    {name: "Rocky Linux", color: brand(0x10B981), icon: uikit.LogoIcon(rockyLogo), ids: []string{"rocky"}},
	profile.SystemAlmaLinux:     {name: "AlmaLinux", color: brand(0x000000), icon: uikit.LogoIcon(almaLogo), ids: []string{"almalinux"}},
	profile.SystemOpenSUSE:      {name: "openSUSE", color: brand(0x73BA25), icon: uikit.LogoIcon(openSUSELogo), ids: []string{"opensuse", "opensuse-leap", "opensuse-tumbleweed", "opensuse-slowroll", "opensuse-microos"}},
	profile.SystemKali:          {name: "Kali", color: brand(0x557C94), icon: uikit.LogoIcon(kaliLogo), ids: []string{"kali"}},
	profile.SystemLinuxMint:     {name: "Linux Mint", color: brand(0x86BE43), icon: uikit.LogoIcon(mintLogo), ids: []string{"linuxmint"}},
	profile.SystemRaspberryPiOS: {name: "Raspberry Pi OS", color: brand(0xA22846), icon: uikit.LogoIcon(raspberryPiLogo), ids: []string{"raspbian"}},
	profile.SystemDeepin:        {name: "deepin", color: brand(0x007CFF), icon: uikit.LogoIcon(deepinLogo), ids: []string{"deepin"}},
	profile.SystemFreeBSD:       {name: "FreeBSD", color: brand(0xAB2B28), icon: uikit.LogoIcon(freeBSDLogo), ids: []string{"freebsd"}},
}

func registerOSLogos() {
	logos := make([]desktophost.OSLogo, 0, len(systems))
	for _, system := range systems {
		logos = append(logos, desktophost.OSLogo{
			Name:  system.name,
			Icon:  system.icon,
			Brand: system.color,
		})
	}
	desktophost.RegisterOSLogos(logos)
}

func (a *app) motion(c *ui.Context) uikit.MotionMode {
	return a.themeEnv().Motion(c)
}

func (a *app) sidebarSearch(c *ui.Context, value *string, focus *ui.Handle, label, placeholder string) {
	uikit.SearchField(c, value, uikit.SearchProps{
		Label: label, Placeholder: placeholder,
		Kbd: shortcutDisplay(a.shortcutBinding("host.search")), Icon: searchIcon, Handle: focus,
	})
}

func settingsNumberInput(c *ui.Context, label string, value *float64, lo, hi, step float64, width float32) bool {
	return uikit.NumberInput(c, value, uikit.NumberInputProps{
		Key: label, Label: label, Min: lo, Max: hi, Step: step, Width: width,
	})
}

func localizedDate(value time.Time, date, clock i18n.Style) string {
	return localizedDateOptions(value, i18n.DateOptions{Date: date, Time: clock})
}

func localizedDateOptions(value time.Time, options i18n.DateOptions) string {
	return i18n.FormatDate(desktophost.FormatLocale(), value, options)
}

func (a *app) refreshLocalizedViews() {
	if a.businessReady() {
		a.refreshMCPBackend()
	}
	if a.window != nil {
		a.window.Invalidate()
	}
}

func scrollViewport(c *ui.Context, viewportKey, scrollKey string, state *ui.ScrollState, label string, body func(scroller ui.Element)) {
	viewport := ui.Box(c).Key(viewportKey).Grow(1).MinHeight(0).FillWidth().Clip()
	viewport.Children(func() {
		content := ui.Scroll(c.Key(scrollKey)).TrackScroll(state).Fill().MinHeight(0)
		body(content)
		uikit.Scrollbars(c, viewport, content, state, uikit.ScrollbarProps{Label: label})
	})
}

func modalScrollBody(c *ui.Context, parts uikit.ModalParts, key string, state *ui.ScrollState, label string, body func()) {
	t := theme.Current()
	reserve := (18 + t.Size.ModalIconTile + 14) + (14 + t.Size.Control + 16)
	scroller := ui.Scroll(c).Key(key).FillWidth().MinHeight(0).Shrink(1).
		MaxHeight(parts.Bounds.MaxHeight - reserve).TrackScroll(state).Children(body)
	uikit.Scrollbars(c, parts.Panel, scroller, state, uikit.ScrollbarProps{Label: label})
}

func modalActionRow(c *ui.Context, parts uikit.ModalParts, cancelLabel, actionLabel string, actionProps uikit.ButtonProps, onAction func()) {
	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
		if uikit.Button(c, cancelLabel, uikit.ButtonProps{}).Clicked() {
			parts.RequestDismiss()
		}
		if uikit.Button(c, actionLabel, actionProps).Clicked() {
			onAction()
		}
	})
}

func (a *app) titleBarSidebarToggle(c *ui.Context, shown float32, collapseLabel, expandLabel string) {
	t := theme.Current()
	uikit.TitleBarLeading(c, t.Size.Rail+(a.page().sidebarWidth+8)*shown).Children(func() {
		label := collapseLabel
		if a.page().sidebarCollapsed {
			label = expandLabel
		}
		uikit.IconButton(c, sidebarIcon, uikit.IconButtonProps{
			Key: "sidebar-toggle", Label: label, Variant: uikit.IconOnWindow,
			Disabled: a.activeSection() == sectionSettings,
		}).OnClick(func() { a.page().sidebarCollapsed = !a.page().sidebarCollapsed })
	})
}

func (a *app) titleBarAddMenu(c *ui.Context, label string, sshOnly bool, onChoose func(hostID)) {
	var menu []uikit.MenuEntry
	for _, group := range a.catalogGroups() {
		entry := uikit.MenuEntry{ID: "group-" + catalogGroupKey(group).group, Label: group.name}
		for _, id := range group.hosts {
			h, ok := a.hostByID(id)
			if !ok || (sshOnly && h.protocol != "") {
				continue
			}
			entry.Children = append(entry.Children, uikit.MenuEntry{
				ID: "host-" + string(id), Label: h.name,
				OnChoose: func() { onChoose(id) },
			})
		}
		entry.Disabled = len(entry.Children) == 0
		menu = append(menu, entry)
	}
	add := uikit.IconButton(c, plusIcon, uikit.IconButtonProps{Key: label, Label: label, Variant: uikit.IconOnWindow})
	uikit.MenuOn(c, add, menu, a.motion(c))
}

func (a *app) titleBar(c *ui.Context, shown float32) {
	uikit.TitleBar(c).Children(func() {
		a.titleBarSidebarToggle(c, shown, locales.T("messageCollapseSessionSidebar"), locales.T("messageExpandSessionSidebar"))
		tabs := uikit.SessionTabs(c, uikit.SessionTabsProps{
			Scroll: &a.tabScroll, ScrollKey: "session-tabs", Motion: a.motion(c),
			StripInput: func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					a.tabPress = ui.Point{X: ev.X, Y: ev.Y}
					a.captureTerminalTabPress(ev)
				}
				return false
			},
			BuildTabs: func(list ui.Element) {
				var pendingAction func()
				for i, tab := range a.tabs.Items {
					if action := a.tabButton(c, list, i, tab); action != nil {
						pendingAction = action
					}
				}
				if pendingAction != nil {
					pendingAction()
				}
			},
			BuildAdd: func() { a.titleBarAddMenu(c, locales.T("messageNewSession"), true, a.openHost) },
		})
		tabs.Scroller.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			if tabs.Scroller.Valid() {
				a.terminalCapture.strip = tabs.Scroller.Bounds()
			}
		})
		a.tabStripTarget(c, tabs)
		if tabs.Select >= 0 {
			a.selectTab(tabs.Select)
		}
		uikit.TitleBarActions(c).Children(func() {
			a.agentActivityToggle(c)
			a.forwardToggle(c)
			uikit.IconButton(c, activityIcon, uikit.IconButtonProps{
				Key: locales.T("messageServerMonitoring"), Label: locales.T("messageServerMonitoring"),
				Variant: uikit.IconOnWindow, On: &a.statusVisible, Disabled: a.activeSection() == sectionSettings,
			}).Expanded(a.statusVisible)
		})
	})
}

func (a *app) tabButton(c *ui.Context, list ui.Element, index int, tab *workspaceTab) func() {
	t := theme.Current()
	var pendingAction func()
	session := tab.Focused
	h := session.endpoint
	hint := fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port)
	switch session.state {
	case connecting:
		hint = locales.T("messageConnectingTo") + h.address + "…"
	case disconnected:
		hint = locales.T("messageDisconnectedReconnectFromTheMenu")
	}
	dragLabel := locales.T("messageDragTab") + h.name
	if tab.Root.Count() > 1 {
		dragLabel = ""
	}
	props := uikit.SessionTabProps{
		Key: tab.id, Title: h.name, Hint: hint, Selected: a.tabs.Active == index,
		State: connectionIndicatorState(session.state), Handle: &tab.frame,
		ReduceMotion: a.reduceMotion(c), PositionAnimation: a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)}),
		Extra: tab.Root.Count() - 1, CloseLabel: locales.T("messageCloseTab2") + h.name, DragLabel: dragLabel, CloseIcon: closeIcon,
	}
	button := uikit.SessionTab(c, props)
	input := uikit.SessionTabInput(c, list, button, index, len(a.tabs.Items))
	if input.Select >= 0 {
		a.selectTab(input.Select)
	}
	if input.Close {
		pendingAction = func() { a.requestCloseTab(slices.Index(a.tabs.Items, tab)) }
	}
	button.OnClick(func() { a.activateTab(slices.Index(a.tabs.Items, tab)) })
	var menu []uikit.MenuEntry
	if tab.Root.Count() > 1 {
		menu = append(menu, uikit.MenuEntry{
			ID: "ungroup", Label: locales.T("messageUngroupSessions"), Icon: uikit.IconGrid,
			Disabled: a.drag != nil || !tab.canSeparateSessions(),
			OnChoose: func() { pendingAction = func() { a.ungroupTab(tab) } },
		})
	} else {
		menu = append(menu, uikit.MenuEntry{
			ID: "edit", Label: locales.T("messageEditSession"), Icon: uikit.IconEdit,
			Disabled: session.temporary || session.host == "", OnChoose: func() { a.startEditHostDraft(session.host) },
		}, uikit.MenuEntry{ID: "after-edit", Separator: true})
		if session.state == connected || session.state == connecting {
			label, icon := locales.T("messageDisconnectSession"), uikit.IconPause
			if session.state == connecting {
				label, icon = locales.T("messageCancelConnection"), uikit.IconClose
			}
			menu = append(menu, uikit.MenuEntry{ID: "disconnect", Label: label, Icon: icon, OnChoose: func() { disconnectSession(session) }})
		} else {
			menu = append(menu, uikit.MenuEntry{ID: "connect", Label: locales.T("messageConnectSession"), Icon: uikit.IconTerminal, OnChoose: func() { a.connectSession(session) }})
		}
	}
	menu = append(menu,
		uikit.MenuEntry{ID: "before-close", Separator: true},
		uikit.MenuEntry{ID: "close", Label: locales.T("messageCloseTab"), Icon: uikit.IconClose, Danger: true, OnChoose: func() { pendingAction = func() { a.requestCloseTab(slices.Index(a.tabs.Items, tab)) } }},
	)
	button.Children(func() {
		props.State = connectionIndicatorState(session.state)
		parts := uikit.SessionTabContents(c, button, props)
		parts.Close.OnClick(func() { a.requestCloseTab(slices.Index(a.tabs.Items, tab)) })
		parts.DragHandle.OnClick(func() { a.activateTab(slices.Index(a.tabs.Items, tab)) })
		a.paneDragHandle(c, parts.DragHandle, paneTransfer{tab: tab, session: tab.Focused, fromTab: true})
		uikit.ContextMenuOn(c, button, menu, a.motion(c), parts.DragHandle, parts.Close)
	})
	if d := a.drag; d != nil && ((d.kind == dragTab && d.originTab == tab && (d.phase == dragActive || d.phase == dragReturning)) || (d.phase == dragTabLanding && d.landingTab == tab)) {
		button.Opacity(0)
	}
	return pendingAction
}
