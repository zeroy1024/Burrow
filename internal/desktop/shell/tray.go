package shell

import (
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	mcpview "github.com/zeroy1024/Burrow/internal/desktop/views/mcp"
	sshview "github.com/zeroy1024/Burrow/internal/desktop/views/ssh"
)

func (s *Shell) syncTray() error {
	if !s.prefs().ShowTray {
		s.destroyTray()
		return nil
	}
	if s.tray.Active() {
		s.refreshTray()
		return nil
	}
	if err := s.tray.Ensure(desktophost.TrayHandlers{
		OnOpen:         s.showMainWindow,
		OnToggleMCP:    s.toggleMCPFromTray,
		OnOpenSettings: s.openSettingsFromMenu,
		OnTogglePanel:  s.toggleTrayPanel,
	}); err != nil {
		return err
	}
	s.syncQuitShortcut()
	s.refreshTray()
	return nil
}

func (s *Shell) destroyTray() {
	s.tray.Destroy()
}

func (s *Shell) refreshTray() {
	pending := 0
	if s.mcpCtrl != nil && s.workspaceVisible() {
		pending = s.mcpCtrl.ApprovalCount()
	}
	if s.window != nil && s.approvalBadge != pending {
		s.approvalBadge = pending
		desktophost.SetApprovalBadge(pending)
	}
	if !s.tray.Active() {
		return
	}
	status := locales.T("messageMcpUnavailable")
	running := false
	available := s.mcpCtrl != nil
	if !s.workspaceVisible() {
		status = locales.T("messageWaitingForAppUnlock")
	} else if available {
		snap := s.mcpCtrl.StatusSnapshot()
		running = snap.Running
		status = locales.T("messageOff")
		if running {
			status = locales.T("messageRunning")
		}
		if snap.LastError != "" {
			status = locales.T("messageMcpServiceError")
		}
	}
	label := locales.T("messageStartMcpService")
	if running {
		label = locales.T("messageStopMcpService")
	}
	s.tray.UpdateMenu(desktophost.TrayLabels{
		PendingApprovals: pending,
		Open:             locales.T("messageOpenBurrow"),
		Settings:         locales.T("messageSettings"),
		SettingsEnabled:  s.businessReady(),
		Status:           fmt.Sprintf(locales.T("messageTrayMcpStatus"), status),
		Toggle:           label,
		ToggleEnabled:    available && s.businessReady() && !s.mcp.Busy(),
	})
}

func (s *Shell) toggleMCPFromTray() {
	if !s.businessReady() || s.mcp.Busy() || s.mcpCtrl == nil {
		return
	}
	s.mcp.ToggleService()
}

func (s *Shell) applyBackgroundPreferences(prefs coreapp.Preferences) error {
	if !prefs.ShowTray {
		s.destroyTray()
		s.syncQuitShortcutFor(prefs.CmdQBackground)
		return nil
	}
	if !s.tray.Active() {
		if err := s.tray.Ensure(desktophost.TrayHandlers{
			OnOpen:         s.showMainWindow,
			OnToggleMCP:    s.toggleMCPFromTray,
			OnOpenSettings: s.openSettingsFromMenu,
			OnTogglePanel:  s.toggleTrayPanel,
		}); err != nil {
			return err
		}
	}
	s.syncQuitShortcutFor(prefs.CmdQBackground)
	s.refreshTray()
	return nil
}

func (s *Shell) reportTrayError(err error) {
	if err == nil {
		return
	}
	if s.settings != nil {
		s.settings.SetNotice(locales.Concat(locales.Key("messageUnableToCreateTrayIcon"), locales.Raw(": "), locales.ErrorText(err)))
	}
	s.persistenceNotice(locales.Fn("messageUnableToCreateTrayIcon"), err)
}

func (s *Shell) showMainWindow() {
	if s.window != nil {
		desktophost.ShowDockIfHidden()
		s.window.Show()
		s.syncMCPApproverAttached(true)
		s.refreshTray()
	}
}

func (s *Shell) hideMainWindow() {
	if s.core.Phase() == coreapp.PhaseQuitting {
		return
	}
	if !s.tray.Active() {
		s.reportTrayError(s.tray.Err())
		return
	}
	s.splash.dismiss()
	if s.window != nil {
		s.window.Hide()
	}
	s.syncMCPApproverAttached(false)
	if s.prefs().HideDockInBackground {
		desktophost.HideDock()
	}
	if !s.workspaceInitialized {
		return
	}
	// App serializes this snapshot with in-flight writes.
	s.persistBeforeClose(func(err error) {
		if err != nil {
			s.persistenceNotice(locales.Fn("messageUnableToSaveBeforeHiding"), err)
			s.showMainWindow()
		}
	})
}

// trayPanelRefresh redraws the open panel for values that change without an
// event of their own: transfer progress and latency samples.
const trayPanelRefresh = time.Second

// trayPanelHeight is the height the panel first opens at, before it has
// measured its content.
const trayPanelHeight = 240

func (s *Shell) toggleTrayPanel() {
	if s.tray.PanelOpen() {
		s.closeTrayPanel()
		return
	}
	t := theme.Current()
	s.tray.OpenPanel(desktophost.FlyoutConfig{
		Width:        int(t.Size.TrayPanel),
		Height:       trayPanelHeight,
		CornerRadius: int(t.Radius.Window),
		Translucent:  s.prefs().Translucency && !s.reduceTransparency && !s.highContrast,
		Content:      s.trayPanelView,
	})
}

func (s *Shell) closeTrayPanel() {
	s.tray.ClosePanel()
}

func (s *Shell) trayPanelView(c *ui.Context) {
	t := theme.Current()
	s.highContrast = c.Preferences().HighContrast
	uikit.Install(c)
	translucent := s.surfaceTranslucent(c)
	uikit.SetBackdropTranslucent(c, translucent)

	c.Root().Background(ui.Transparent)
	bg := uikit.Color(t.Color.Surface.Raised)
	if translucent {
		bg = uikit.Color(t.Color.Glass.TrayBg)
	}
	var sessions []sshview.ActiveSessionSummary
	if s.workspaceVisible() {
		sessions = s.ssh.ActiveSessions()
	}
	content := ui.Column(c).Width(t.Size.TrayPanel).Shrink(0).Radius(t.Radius.Window).
		Background(bg).Label("Burrow").Children(func() {
		s.trayPanelMCP(c)
		if s.workspaceVisible() {
			if s.mcpCtrl != nil {
				if count := s.mcpCtrl.ApprovalCount(); count > 0 {
					uikit.PopupDivider(c)
					ui.Row(c).FillWidth().Padding(8, 14).AlignItems(ui.Center).Children(func() {
						uikit.Badge(c, fmt.Sprintf(locales.T("mcpQueueCount"), count), uikit.BadgeProps{Tone: uikit.ToneWarning, Dot: true})
						ui.Spacer(c)
						if uikit.Button(c, locales.T("mcpQueueOpen"), uikit.ButtonProps{Size: uikit.SizeSm}).Clicked() {
							s.closeTrayPanel()
							s.showMainWindow()
							s.mcp.RevealApprovals()
						}
					})
				}
			}
			s.trayPanelAgents(c)
			s.trayPanelSessionList(c, sessions)
			s.trayPanelTransfers(c)
		}
		uikit.PopupDivider(c)
		s.trayPanelActions(c)
	})
	if c.Preferences().HighContrast {
		content.InsetShadow(0, 0, 0, t.Size.Divider, uikit.Color(t.Color.Border.Raised))
	}
	// Native UI does not fit a flyout to its content: follow the column's
	// height as sessions and transfers come and go.
	if height := int(math.Ceil(float64(content.Bounds().H))); height > 0 {
		s.tray.ResizePanel(int(t.Size.TrayPanel), height)
	}
	if s.ctx.Err() == nil && len(sessions) > 0 {
		s.ssh.SampleActiveSessionsLatency(c)
	}
	c.After(trayPanelRefresh)
}

func (s *Shell) trayPanelMCP(c *ui.Context) {
	t := theme.Current()
	status, tone := locales.T("messageMcpUnavailable"), uikit.ToneNeutral
	available := s.mcpCtrl != nil
	running, address := false, ""
	if !s.workspaceVisible() {
		status = locales.T("messageWaitingForAppUnlock")
	} else if available {
		snap := s.mcpCtrl.StatusSnapshot()
		running = snap.Running
		status = locales.T("messageOff")
		if running {
			status, tone = locales.T("messageRunning"), uikit.ToneSuccess
			address = net.JoinHostPort(snap.Config.Host, strconv.Itoa(snap.Config.Port))
		}
		if snap.LastError != "" {
			status, tone = locales.T("messageMcpServiceError"), uikit.ToneDanger
		}
	}
	ui.Column(c).FillWidth().Padding(12, 14).Gap(12).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			on := running
			toggle := uikit.Switch(c.Key("tray-mcp"), &on, uikit.ToggleProps{
				Label:    locales.T("messageEnableMcpService"),
				Disabled: !available || !s.businessReady() || s.mcp.Busy(),
				Motion:   s.motion(c),
			})
			if toggle.Changed() {
				s.toggleMCPFromTray()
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
					desktophost.WriteClipboardText("http://" + address + "/mcp")
				}
			})
			calls := locales.T("messageCallsToday") + " " + s.trayMCPCallsToday(c)
			fill, ink := t.PopupBadge(uikit.BackdropTranslucent(c))
			uikit.Badge(c, calls, uikit.BadgeProps{Tone: uikit.ToneMuted}).
				Background(uikit.Color(fill)).TextColor(uikit.Color(ink)).
				Radius(t.Radius.ControlSm).FontFeatures("tnum").Margin(0, 0, 2, 0)
		})
	})
}

type trayMCPCallCount struct {
	day     time.Time
	rev     uint64
	count   int
	loading bool
}

func (s *Shell) trayMCPCallsToday(c *ui.Context) string {
	ctrl := s.mcpCtrl
	cached := ui.Local(c.Root(), "tray-mcp-today-calls", func() trayMCPCallCount { return trayMCPCallCount{} })
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	rev := ctrl.DataRevision()
	stale := !cached.day.Equal(today) || cached.rev != rev
	if stale && !cached.loading {
		cached.loading = true
		ctx := s.appCtx()
		s.workers.Go(func() {
			count, err := ctrl.CallCountSince(ctx, today)
			s.RunOnUI(func() {
				cached.loading = false
				if err == nil {
					cached.day, cached.rev, cached.count = today, rev, count
					s.tray.InvalidatePanel()
				}
			})
		})
	}
	if !cached.day.Equal(today) {
		return "—"
	}
	return strconv.Itoa(cached.count)
}

// trayPanelAgents lists this run's AI session records, the latest active first.
func (s *Shell) trayPanelAgents(c *ui.Context) {
	views := s.mcp.AgentSessions()
	if len(views) == 0 {
		return
	}
	trayPanelList(c.Key("tray-agent-sessions"), locales.T("trayAgentSessions"), len(views)).Children(func() {
		for _, view := range views {
			item := view
			row := uikit.ListRow(c, uikit.ListRowProps{
				Key: item.ID, Label: item.Name, OnPopup: true, PaddingY: 6,
			}).AlignItems(ui.Center)
			row.Children(func() {
				uikit.IconTile(c, uikit.IconTileProps{}, func() { uikit.Icon(c, uikit.IconBot, uikit.IconProps{}) })
				uikit.SiderRowLabel(c, item.Name, item.KeyName+" · "+item.EndpointHost)
				if item.RunningCount > 0 {
					uikit.Badge(c, locales.T("messageRunning"), uikit.BadgeProps{Tone: uikit.ToneAccent, Dot: true})
				}
			})
			if row.Clicked() {
				s.openAgentFromTray(item)
			}
		}
	})
}

func (s *Shell) openAgentFromTray(item mcpview.AgentSessionSummary) {
	s.closeTrayPanel()
	s.showMainWindow()
	if !s.businessReady() || s.AnyModalOpen() {
		return
	}
	reveal := func() { s.RevealAgentSession(item.ID) }
	if !s.deferWorkspaceDragAction(reveal) {
		reveal()
	}
	s.Invalidate()
}

func (s *Shell) trayPanelSessionList(c *ui.Context, sessions []sshview.ActiveSessionSummary) {
	if len(sessions) == 0 {
		return
	}
	trayPanelList(c.Key("tray-active-sessions"), locales.T("trayActiveSessions"), len(sessions)).Children(func() {
		for _, item := range sessions {
			entry := item
			row := uikit.ListRow(c, uikit.ListRowProps{
				Key: entry.SessionID, Label: entry.Name, OnPopup: true, PaddingY: 6,
			}).AlignItems(ui.Center)
			row.Children(func() {
				switch {
				case entry.Managed:
					uikit.Icon(c, uikit.IconGlobe, uikit.IconProps{Size: uikit.SizeDefault})
				case entry.Desktop && entry.OSLogo == "":
					uikit.ProtocolIcon(c, uikit.ProtocolVNC, uikit.SizeDefault)
				default:
					uikit.OsLogo(c, entry.OSLogo, uikit.SizeDefault)
				}
				uikit.SiderRowLabel(c, entry.Name, entry.Subtitle)
				if entry.Connecting {
					uikit.StatusPill(c, uikit.StatusConnecting)
				} else if !entry.Managed {
					uikit.Latency(c, entry.LatencyMS, uikit.LatencyProps{})
				}
			})
			if row.Clicked() {
				s.openSessionFromTray(entry.SessionID)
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
		uikit.PopupDivider(c)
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

func (s *Shell) openSessionFromTray(sessionID int) {
	s.closeTrayPanel()
	s.showMainWindow()
	if !s.businessReady() || s.AnyModalOpen() {
		return
	}
	focus := func() {
		s.SwitchSection(desktophost.SectionSSH)
		s.ssh.FocusSessionByID(sessionID)
	}
	if !s.deferWorkspaceDragAction(focus) {
		focus()
	}
	s.Invalidate()
}

type trayTransferSummary struct {
	Running int
	Bytes   int64
	Total   int64
	Speed   float64
}

func summarizeTrayTransfers(tasks []coreapp.TransferTask) trayTransferSummary {
	var sum trayTransferSummary
	for _, task := range tasks {
		if task.State == coreapp.TransferRunning {
			sum.Running++
			sum.Speed += task.Speed
		}
		if task.State != coreapp.TransferDone && task.State != coreapp.TransferFailed {
			sum.Bytes += task.Transferred
			sum.Total += max(task.Total, task.Transferred)
		}
	}
	return sum
}

func formatTrayBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, suffix := float64(bytes), "B"
	for _, label := range []string{"KB", "MB", "GB", "TB"} {
		value /= unit
		suffix = label
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

func (s *Shell) trayPanelTransfers(c *ui.Context) {
	if s.core == nil {
		return
	}
	active := slices.DeleteFunc(slices.Clone(s.core.Transfers().Tasks), func(task coreapp.TransferTask) bool {
		return task.State == coreapp.TransferDone || task.State == coreapp.TransferFailed
	})
	if len(active) == 0 {
		return
	}
	sum := summarizeTrayTransfers(active)
	fraction := float32(0)
	if sum.Total > 0 {
		fraction = float32(float64(sum.Bytes) / float64(sum.Total))
	}
	tone := uikit.ProgressRunning
	if sum.Running == 0 {
		tone = uikit.ProgressPaused
	}
	uikit.PopupDivider(c)
	ui.Column(c).FillWidth().Padding(10, 14).Gap(6).Children(func() {
		label := locales.Named("trayTransfersInProgress", "count", len(active))
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, label, uikit.TextProps{Style: uikit.TextFootnote}).Grow(1).SingleLine()
			detail := strconv.Itoa(int(fraction*100)) + "%"
			if sum.Running > 0 {
				detail += " · " + formatTrayBytes(int64(sum.Speed)) + "/s"
			}
			uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).
				SingleLine().FontFeatures("tnum")
		})
		uikit.Progress(c, uikit.ProgressProps{
			Value: fraction, Tone: tone, Label: label, Motion: s.motion(c),
		})
	})
}

func (s *Shell) trayPanelActions(c *ui.Context) {
	t := theme.Current()
	surface := *t
	surface.Color.State.Hover, surface.Color.State.Pressed = t.PopupActionFills(uikit.BackdropTranslucent(c))

	ui.Row(c).FillWidth().Padding(8).Gap(2).AlignItems(ui.Center).Children(func() {
		label := locales.T("messageOpenBurrow")
		open := ui.ButtonBase(c.Key("tray-open")).Label(label).Height(t.Size.Control).Grow(1).MinWidth(0).
			Padding(0, 8).Radius(t.Radius.Control).FocusRing(false).Justify(ui.Start)
		if open.FocusVisible() {
			uikit.Shadow(open, t.Shadow.ControlFocus)
		}
		background := ui.Transparent
		if open.Pressed() {
			background = uikit.Color(surface.Color.State.Pressed)
		} else if open.Hovered() || open.FocusVisible() {
			background = uikit.Color(surface.Color.State.Hover)
		}
		open.Background(background).TextColor(uikit.Color(t.Color.Text.Primary)).Children(func() {
			ui.Text(c, label).FontSize(t.Font.Size.Body).SingleLine().PassThrough()
		})
		if open.Clicked() {
			s.closeTrayPanel()
			s.showMainWindow()
		}
		if uikit.IconButton(c, uikit.IconSettings, uikit.IconButtonProps{
			Key: "tray-settings", Label: locales.T("settingsTitle"), Disabled: !s.businessReady(), Surface: &surface,
		}).Clicked() {
			s.closeTrayPanel()
			s.openSettingsFromMenu()
		}
		// Quit runs the same quit sequence as the native menu's Quit role.
		if uikit.IconButton(c, uikit.IconPower, uikit.IconButtonProps{
			Key: "tray-quit", Label: locales.T("messageQuitApp"), Surface: &surface,
		}).Clicked() {
			s.closeTrayPanel()
			desktophost.Quit()
		}
	})
}
