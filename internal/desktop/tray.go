package desktop

import (
	"fmt"
	"math"
	"net"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/assets"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type trayState struct {
	icon                                 *mygo.Tray
	open, status, toggle, settings, quit *mygo.MenuItem
	err                                  error
	// panel is the open flyout of a click on the icon, nil while closed;
	// panelHeight is its last measured height, which it opens at again.
	panel       *mygo.Window
	panelHeight int
}

// trayPanelSupported reports whether the icon reports clicks, so a click can
// open the panel. Linux's AppIndicator only shows menus.
func trayPanelSupported() bool { return runtime.GOOS != "linux" }

func (a *app) syncTray() error {
	if !a.prefs.ShowTray {
		a.destroyTray()
		return nil
	}
	if a.tray.icon != nil {
		a.refreshTray()
		return nil
	}
	a.tray.open = &mygo.MenuItem{Click: func(*mygo.MenuItem, *mygo.Window) { a.showMainWindow() }}
	a.tray.status = &mygo.MenuItem{Disabled: true}
	a.tray.toggle = &mygo.MenuItem{Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleMCPFromTray() }}
	a.tray.settings = &mygo.MenuItem{Click: func(*mygo.MenuItem, *mygo.Window) { a.openSettingsFromMenu() }}
	a.tray.quit = &mygo.MenuItem{Role: mygo.RoleQuit}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		a.tray.open,
		mygo.Separator(),
		a.tray.status,
		a.tray.toggle,
		mygo.Separator(),
		a.tray.settings,
		a.tray.quit,
	})
	options := mygo.TrayOptions{
		ID: "burrow", Icon: assets.IconPNG, ToolTip: "Burrow", Menu: menu,
	}
	if runtime.GOOS == "darwin" {
		options.Icon = assets.TrayTemplatePNG
		options.IconIsTemplate = true
	}
	if trayPanelSupported() {
		// Without a menu the click reaches OnClick; the native menu stays
		// on the secondary click.
		options.Menu = nil
	}
	icon, err := mygo.NewTray(options)
	if err != nil {
		a.tray = trayState{err: err}
		return err
	}
	a.tray.err = nil
	a.tray.icon = icon
	if trayPanelSupported() {
		icon.OnClick(a.toggleTrayPanel)
		icon.OnRightClick(func() {
			a.closeTrayPanel()
			// Set for this popup only, so that clicks keep toggling the panel.
			icon.SetMenu(menu)
			defer icon.SetMenu(nil)
			icon.PopUpMenu()
		})
	}
	a.syncQuitShortcut()
	a.refreshTray()
	return nil
}

func (a *app) destroyTray() {
	a.closeTrayPanel()
	if a.tray.icon != nil {
		a.tray.icon.Destroy()
	}
	a.tray = trayState{}
}

func (a *app) refreshTray() {
	if a.tray.icon == nil {
		return
	}
	if a.tray.panel != nil {
		a.tray.panel.Invalidate()
	}
	a.tray.open.SetLabel(locales.T("messageOpenBurrow"))
	a.tray.settings.SetLabel(locales.T("messageSettings"))
	a.tray.settings.SetEnabled(a.businessReady())
	status := locales.T("messageMcpUnavailable")
	running := false
	available := a.mcpBackend != nil && a.mcpBackend.service != nil
	if !a.security.ready {
		status = locales.T("messageWaitingForAppUnlock")
	} else if available {
		_, active, _, err := a.mcpBackend.service.Status()
		running = active
		status = locales.T("messageOff")
		if running {
			status = locales.T("messageRunning")
		}
		if err != nil {
			status = locales.T("messageMcpServiceError")
		}
	}
	a.tray.status.SetLabel(fmt.Sprintf(locales.T("messageTrayMcpStatus"), status))
	label := locales.T("messageStartMcpService")
	if running {
		label = locales.T("messageStopMcpService")
	}
	a.tray.toggle.SetLabel(label)
	a.tray.toggle.SetEnabled(available && a.businessReady() && !a.mcpBusy())
}

func (a *app) toggleMCPFromTray() {
	if !a.businessReady() || a.mcpBusy() {
		return
	}
	service := a.mcpBackend.service
	cfg, running, _, _ := service.Status()
	cfg.Enabled = !running
	a.mcpWork(func() error { return service.Configure(a.ctx, cfg) }, func(err error) {
		if err != nil {
			a.showMainWindow()
		}
	})
}

func (a *app) setBackgroundPreferences(closeAction string, showTray, cmdQBackground bool) {
	previousClose, previousTray, previousCmdQ := a.prefs.WindowClose, a.prefs.ShowTray, a.prefs.CmdQBackground
	a.prefs.WindowClose, a.prefs.CmdQBackground = closeAction, cmdQBackground
	if a.prefs.backgroundEnabled() {
		showTray = true
	}
	a.prefs.ShowTray = showTray
	trayChanged := showTray != previousTray
	needsBackgroundIcon := a.prefs.backgroundEnabled() && a.tray.icon == nil
	if trayChanged || needsBackgroundIcon {
		if err := a.syncTray(); err != nil {
			a.prefs.WindowClose, a.prefs.ShowTray = previousClose, previousTray
			a.prefs.CmdQBackground = previousCmdQ
			a.reportTrayError(err)
			return
		}
	}
	a.syncQuitShortcut()
	a.preferencesChanged()
}

func (a *app) reportTrayError(err error) {
	if err == nil {
		return
	}
	a.settingsUI.notice = locales.Concat(locales.Key("messageUnableToCreateTrayIcon"), locales.Raw(": "), locales.ErrorText(err))
	a.persistenceNotice(locales.Fn("messageUnableToCreateTrayIcon"), err)
}

func (a *app) showMainWindow() {
	if a.window != nil {
		if runtime.GOOS == "darwin" && mygo.App.ActivationPolicy() != mygo.ActivationPolicyRegular {
			mygo.App.Dock.Show()
		}
		a.window.Show()
		a.refreshTray()
	}
}

func (a *app) hideMainWindow() {
	if a.quitPending {
		return
	}
	if a.tray.icon == nil {
		a.reportTrayError(a.tray.err)
		return
	}
	a.splash.dismiss()
	a.window.Hide()
	if runtime.GOOS == "darwin" && a.prefs.HideDockInBackground {
		mygo.App.Dock.Hide()
	}
	if !a.security.initialized {
		return
	}
	// Hidden windows need no frames. Flush the same snapshot as quitting,
	// after an in-flight catalog write, without stopping any services.
	save := func() {
		a.persistBeforeClose(func(err error) {
			if err != nil {
				a.persistenceNotice(locales.Fn("messageUnableToSaveBeforeHiding"), err)
				a.showMainWindow()
			}
		})
	}
	if a.catalogSaving {
		a.catalogReady = append(a.catalogReady, save)
		return
	}
	save()
}

// trayPanelRefresh redraws the open panel for values that change without an
// event of their own: transfer progress and latency samples.
const trayPanelRefresh = time.Second

// trayPanelHeight is the height the panel first opens at, before it has
// measured its content.
const trayPanelHeight = 240

func (a *app) toggleTrayPanel() {
	if a.tray.panel != nil {
		a.closeTrayPanel()
		return
	}
	t := theme.Current()
	height := a.tray.panelHeight
	if height == 0 {
		height = trayPanelHeight
	}
	material := mygo.VibrancyNone
	if a.prefs.Translucency && !a.reduceTransparency && !a.highContrast {
		material = flyoutVibrancy()
	}
	panel := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         a.tray.icon,
		Placement:    mygo.PlacementBottom,
		Gap:          int(4),
		Width:        int(t.Size.TrayPanel),
		Height:       height,
		Focusable:    true,
		Shadow:       true,
		Vibrancy:     material,
		CornerRadius: int(t.Radius.Window),
		Content:      ui.View(a.trayPanelView),
	})
	a.tray.panel = panel
	panel.OnClosed(func() {
		if a.tray.panel == panel {
			a.tray.panel = nil
		}
	})
}

func (a *app) closeTrayPanel() {
	if a.tray.panel != nil {
		a.tray.panel.Close()
		a.tray.panel = nil
	}
}

func (a *app) trayPanelView(c *ui.Context) {
	t := theme.Current()
	a.highContrast = c.Preferences().HighContrast
	uikit.Install(c)
	translucent := a.surfaceTranslucent(c)
	uikit.SetBackdropTranslucent(c, translucent)

	c.Root().Background(ui.Transparent)
	bg := uikit.Color(t.Color.Surface.Raised)
	if translucent {
		bg = uikit.Color(t.Color.Glass.PopupBg)
	}
	var sessions []trayPanelSession
	if a.security.ready {
		sessions = a.trayPanelSessions()
	}
	content := ui.Column(c).Width(t.Size.TrayPanel).Shrink(0).Radius(t.Radius.Window).
		Background(bg).Label("Burrow").Children(func() {
		a.trayPanelMCP(c)
		if a.security.ready {
			a.trayPanelAgents(c)
			a.trayPanelSessionList(c, sessions)
			a.trayPanelTransfers(c)
		}
		trayPanelDivider(c)
		a.trayPanelActions(c)
	})
	if c.Preferences().HighContrast {
		content.InsetShadow(0, 0, 0, t.Size.Divider, uikit.Color(t.Color.Border.Raised))
	}
	// Native UI does not fit a flyout to its content: follow the column's
	// height as sessions and transfers come and go.
	if height := int(math.Ceil(float64(content.Bounds().H))); height > 0 && height != a.tray.panelHeight {
		a.tray.panelHeight = height
		if a.tray.panel != nil {
			a.tray.panel.SetSize(int(t.Size.TrayPanel), height)
		}
	}
	if a.ctx.Err() == nil {
		live := make([]*remoteSession, 0, len(sessions))
		for _, item := range sessions {
			live = append(live, item.session)
		}
		a.sampleSSHLatency(c, live)
	}
	c.After(trayPanelRefresh)
}

func (a *app) trayPanelMCP(c *ui.Context) {
	t := theme.Current()
	status, tone := locales.T("messageMcpUnavailable"), uikit.ToneNeutral
	available := a.mcpBackend != nil && a.mcpBackend.service != nil
	running, address := false, ""
	if !a.security.ready {
		status = locales.T("messageWaitingForAppUnlock")
	} else if available {
		cfg, active, _, err := a.mcpBackend.service.Status()
		running = active
		status = locales.T("messageOff")
		if running {
			status, tone = locales.T("messageRunning"), uikit.ToneSuccess
			address = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
		}
		if err != nil {
			status, tone = locales.T("messageMcpServiceError"), uikit.ToneDanger
		}
	}
	ui.Column(c).FillWidth().Padding(12, 14).Gap(12).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			on := running
			toggle := uikit.Switch(c.Key("tray-mcp"), &on, uikit.ToggleProps{
				Label:    locales.T("messageEnableMcpService"),
				Disabled: !available || !a.businessReady() || a.mcpBusy(),
				Motion:   a.motion(c),
			})
			if toggle.Changed() {
				a.toggleMCPFromTray()
			}
			uikit.Text(c, locales.T("messageMcpService"), uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Badge(c, status, uikit.BadgeProps{Tone: tone, Dot: true}).Role(ui.RoleStatus).Label(status)
		})
		if !running {
			return
		}
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				addressCopy := uikit.CopyField(c, address, uikit.CopyFieldProps{
					Key: "tray-mcp-address", Label: locales.T("messageCopyListeningAddress"), Plain: true,
				})
				addressCopy.Root.AlignSelf(ui.Start).MinWidth(0)
				if addressCopy.Copied {
					mygo.Clipboard.WriteText("http://" + address + "/mcp")
				}
			})
			calls := locales.T("messageCallsToday") + " " + strconv.Itoa(a.mcp.todayCalls)
			uikit.Badge(c, calls, uikit.BadgeProps{Tone: uikit.ToneMuted}).
				Radius(t.Radius.ControlSm).FontFeatures("tnum").Margin(0, 0, 2, 0)
		})
	})
}

// trayPanelAgents lists this run's AI session records, the latest active first.
func (a *app) trayPanelAgents(c *ui.Context) {
	views := a.sortedAgentViews()
	if len(views) == 0 {
		return
	}
	trayPanelList(c.Key("tray-agent-sessions"), locales.T("trayAgentSessions"), len(views)).Children(func() {
		for _, view := range views {
			h := view.endpoint
			row := uikit.ListRow(c, uikit.ListRowProps{
				Key: view.id, Label: h.name, OnGlass: a.surfaceTranslucent(c), PaddingY: 6,
			}).AlignItems(ui.Center)
			row.Children(func() {
				uikit.IconTile(c, uikit.IconTileProps{}, func() { uikit.Icon(c, uikit.IconBot, uikit.IconProps{}) })
				uikit.SiderRowLabel(c, h.name, view.keyName+" · "+agentEndpointHost(h))
				if len(view.running) > 0 {
					uikit.Badge(c, locales.T("messageRunning"), uikit.BadgeProps{Tone: uikit.ToneAccent, Dot: true})
				}
			})
			if row.Clicked() {
				a.openAgentFromTray(view)
			}
		}
	})
}

func (a *app) openAgentFromTray(view *agentView) {
	a.closeTrayPanel()
	a.showMainWindow()
	if !a.businessReady() || a.security.dialog != nil || a.windowDialogOpen() {
		return
	}
	reveal := func() { a.revealAgentSession(view) }
	if !a.deferWorkspaceDragAction(reveal) {
		reveal()
	}
	a.window.Invalidate()
}

type trayPanelSession struct {
	tab     *workspaceTab
	session *remoteSession
}

// trayPanelSessions lists the open SSH sessions of every tab, one row for each
// connection, which the panes of a split share.
func (a *app) trayPanelSessions() []trayPanelSession {
	var list []trayPanelSession
	seen := map[any]bool{}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			if session.closing || session.state == disconnected {
				continue
			}
			key := any(session)
			if session.connection != nil {
				key = session.connection
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			list = append(list, trayPanelSession{tab: tab, session: session})
		}
	}
	return list
}

func (a *app) trayPanelSessionList(c *ui.Context, sessions []trayPanelSession) {
	if len(sessions) == 0 {
		return
	}
	trayPanelList(c.Key("tray-active-sessions"), locales.T("trayActiveSessions"), len(sessions)).Children(func() {
		for _, item := range sessions {
			session, h := item.session, item.session.endpoint
			row := uikit.ListRow(c, uikit.ListRowProps{
				Key: session.id, Label: h.name, OnGlass: a.surfaceTranslucent(c), PaddingY: 6,
			}).AlignItems(ui.Center)
			row.Children(func() {
				style, _ := a.hostSystem(h)
				uikit.OsLogo(c, style.name, uikit.SizeDefault)
				uikit.SiderRowLabel(c, h.name, h.user+"@"+h.address)
				if session.state == connecting {
					uikit.StatusPill(c, uikit.StatusConnecting)
				} else {
					uikit.Latency(c, sshLatencyMS(session, c.Now()), uikit.LatencyProps{})
				}
			})
			if row.Clicked() {
				a.openSessionFromTray(item.tab, session)
			}
		}
	})
}

func trayPanelList(c *ui.Context, title string, count int) ui.Element {
	t := theme.Current()
	section := ui.Column(c).FillWidth()
	var viewport ui.Element
	var scroll *ui.ScrollState
	section.Children(func() {
		trayPanelDivider(c)
		header := ui.Row(c).FillWidth().Padding(8, 14, 4, 14).AlignItems(ui.Center)
		header.Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).Grow(1)
			uikit.Count(c, count, uikit.CountProps{})
		})
		viewport = ui.Scroll(c).FillWidth().MinHeight(0).MaxHeight(t.Size.TraySessionListMaxHeight).
			Padding(0, 6).Margin(0, 0, 6, 0)
		scroll = ui.Local(viewport, "tray-session-scroll", func() ui.ScrollState { return ui.ScrollState{} })
		viewport.TrackScroll(scroll)
	})
	uikit.Scrollbars(c, section, viewport, scroll, uikit.ScrollbarProps{Label: title + locales.T("messageScrollbar")})
	return viewport
}

func (a *app) openSessionFromTray(tab *workspaceTab, session *remoteSession) {
	a.closeTrayPanel()
	a.showMainWindow()
	if !a.businessReady() || a.security.dialog != nil || a.windowDialogOpen() {
		return
	}
	focus := func() {
		// A drag that finishes first may have reordered or closed the tab.
		index := slices.Index(a.tabs.Items, tab)
		if index < 0 || session == nil || session.closing || tab == nil || tab.Root == nil || tab.Root.Find(session) == nil {
			return
		}
		a.switchSection(sectionSSH)
		a.selectTab(index)
		a.focusSession(tab, session)
	}
	if !a.deferWorkspaceDragAction(focus) {
		focus()
	}
	a.window.Invalidate()
}

func (a *app) trayPanelTransfers(c *ui.Context) {
	active := slices.DeleteFunc(slices.Clone(a.transfers.Tasks), func(task *transferTask) bool {
		return task.State == transferDone || task.State == transferFailed
	})
	if len(active) == 0 {
		return
	}
	s := transfer.Summarize(active)
	fraction := float32(0)
	if s.Total > 0 {
		fraction = float32(float64(s.Bytes) / float64(s.Total))
	}
	tone := uikit.ProgressRunning
	if s.Running == 0 {
		tone = uikit.ProgressPaused
	}
	trayPanelDivider(c)
	ui.Column(c).FillWidth().Padding(10, 14).Gap(6).Children(func() {
		label := locales.Named("trayTransfersInProgress", "count", len(active))
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, label, uikit.TextProps{Style: uikit.TextFootnote}).Grow(1).SingleLine()
			detail := strconv.Itoa(int(fraction*100)) + "%"
			if s.Running > 0 {
				detail += " · " + transferBytes(int64(s.Speed)) + "/s"
			}
			uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).
				SingleLine().FontFeatures("tnum")
		})
		uikit.Progress(c, uikit.ProgressProps{
			Value: fraction, Tone: tone, Label: label, Motion: a.motion(c),
		})
	})
}

func (a *app) trayPanelActions(c *ui.Context) {
	t := theme.Current()

	ui.Row(c).FillWidth().Padding(6).Gap(2).AlignItems(ui.Center).Children(func() {
		label := locales.T("messageOpenBurrow")
		open := ui.ButtonBase(c.Key("tray-open")).Label(label).Height(t.Size.Control).Grow(1).MinWidth(0).
			Padding(0, 8).Radius(t.Radius.ControlSm).FocusRing(false).Justify(ui.Start)
		background := ui.Transparent
		if open.Hovered() || open.FocusVisible() {
			hoverBg := t.Color.State.Hover
			if a.surfaceTranslucent(c) {
				hoverBg = t.Color.Glass.RowHover
			}
			background = uikit.Color(hoverBg)
		}
		open.Background(background).TextColor(uikit.Color(t.Color.Text.Primary)).Children(func() {
			ui.Text(c, label).FontSize(t.Font.Size.Body).SingleLine().PassThrough()
		})
		if open.Clicked() {
			a.closeTrayPanel()
			a.showMainWindow()
		}
		if uikit.IconButton(c, uikit.IconSettings, uikit.IconButtonProps{
			Key: "tray-settings", Label: locales.T("settingsTitle"), Disabled: !a.businessReady(),
		}).Clicked() {
			a.closeTrayPanel()
			a.openSettingsFromMenu()
		}
		// Quit runs the same quit sequence as the native menu's Quit role.
		if uikit.IconButton(c, uikit.IconPower, uikit.IconButtonProps{
			Key: "tray-quit", Label: locales.T("messageQuitApp"),
		}).Clicked() {
			a.closeTrayPanel()
			mygo.App.Quit()
		}
	})
}

func trayPanelDivider(c *ui.Context) ui.Element {
	divider := uikit.Divider(c)
	if uikit.BackdropTranslucent(c) {
		divider.Background(uikit.Color(theme.Current().Color.Border.OnGlass))
	}
	return divider
}
