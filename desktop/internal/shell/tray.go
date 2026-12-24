package shell

import (
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/design/theme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	mcpview "github.com/zeroy1024/Burrow/desktop/internal/views/mcp"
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

const (
	trayPanelPadX          float32 = theme.SpaceXXL
	trayPanelPadTop        float32 = theme.SpaceSM
	trayPanelPadBottom     float32 = theme.SpaceXXXL
	trayPanelAbovePadTop   float32 = theme.SpaceXXL
	trayPanelAbovePadBot   float32 = theme.SpaceMD
	trayPanelDefaultHeight         = 220

	trayMCPHistoryBuckets = 24
	trayMCPChartHeight    = float32(32)

	trayEnterScale     float32 = 0.24
	trayEnterOffsetY   float32 = 12
	trayEnterDuration          = 270 * time.Millisecond
	trayEnterBounce            = 0.13
	trayEnterCacheTime         = 360 * time.Millisecond

	trayCloseScale    float32 = 0.20
	trayCloseOffsetY  float32 = 12
	trayCloseDuration         = 165 * time.Millisecond
)

var trayCloseEase = ui.CubicBezier(0.4, 0, 0.2, 1)

type trayPanelState struct {
	closing         bool
	closeDispatched bool
	reopened        bool
	reduced         bool
	closeAt         time.Time
}

type trayCardAnim struct {
	seeded          bool
	enterCacheUntil time.Time
}

func (s *Shell) toggleTrayPanel() {
	if s.tray.PanelOpen() {
		if s.trayPanel.closing {
			s.trayPanel.closing = false
			s.trayPanel.closeAt = time.Time{}
			s.trayPanel.closeDispatched = false
			s.trayPanel.reopened = true
			s.tray.InvalidatePanel()
			return
		}
		if !s.requestCloseTrayPanel() {
			s.tray.ClosePanel()
		}
		return
	}
	s.openTrayPanel()
}

func (s *Shell) openTrayPanel() {
	t := theme.Current()
	s.trayPanel = trayPanelState{
		reduced: s.themeEnv().ReduceMotion == "on",
	}
	s.tray.OpenPanel(desktophost.FlyoutConfig{
		Width:          int(t.Size.TrayPanel + 2*trayPanelPadX),
		Height:         trayPanelDefaultHeight + int(trayPanelPadTop+trayPanelPadBottom),
		Gap:            0,
		CornerRadius:   0,
		Shadow:         false,
		Translucent:    false,
		Content:        s.trayPanelView,
		OnCloseRequest: s.requestCloseTrayPanel,
		OnClosed: func() {
			s.trayPanel = trayPanelState{}
		},
	})
}

func (s *Shell) requestCloseTrayPanel() bool {
	if s.trayPanel.reduced {
		return false
	}
	if !s.trayPanel.closing {
		s.trayPanel.closing = true
		s.trayPanel.closeAt = time.Time{}
		s.trayPanel.closeDispatched = false
		s.tray.InvalidatePanel()
	}
	return true
}

func (s *Shell) dismissTrayPanel() {
	if !s.requestCloseTrayPanel() {
		s.tray.ClosePanelAsync()
	}
}

func (s *Shell) quitFromTray() {
	quit := s.quitHost
	if quit == nil {
		quit = desktophost.Quit
	}
	if panel := s.tray.Panel(); panel != nil {
		panel.Update(func() {
			s.tray.ClosePanel()
			quit()
		})
		return
	}
	quit()
}

func (s *Shell) trayPanelView(c *ui.Context) {
	t := theme.Current()
	s.highContrast = c.Preferences().HighContrast
	uikit.Install(c)
	// The transparent flyout draws its own elevated card and shadow so the entire
	// surface scales cleanly out of and back into the menu bar icon.
	uikit.SetBackdropTranslucent(c, false)

	cardWidth := t.Size.TrayPanel
	originX, originY, above := s.tray.PanelAnchorOrigin(cardWidth, trayPanelPadX)
	padTop, padBottom := trayPanelPadTop, trayPanelPadBottom
	if above {
		padTop, padBottom = trayPanelAbovePadTop, trayPanelAbovePadBot
	}

	c.Root().Background(ui.Transparent).Column().AlignItems(ui.Start).
		Padding(padTop, trayPanelPadX, padBottom, trayPanelPadX)

	card := uikit.PopoverSurface(c, ui.Column(c.Key("tray-panel-card"))).
		Width(cardWidth).Shrink(0).Gap(t.Space.SM).Label("Burrow")

	card.Children(func() {
		s.trayPanelMCP(c)
		if s.workspaceVisible() {
			s.trayPanelMCPHistory(c)
			s.trayPanelActivity(c)
			s.trayPanelTransfers(c)
		}
		trayPanelDivider(c)
		s.trayPanelActions(c)
	})

	cardBounds := card.LayoutBounds()
	c.Root().HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputPointerDown {
			return false
		}
		if s.trayPanel.closing {
			return true
		}
		if cardBounds.W > 0 && cardBounds.H > 0 && !cardBounds.Contains(ev.X, ev.Y) {
			s.dismissTrayPanel()
			return true
		}
		return false
	})

	s.animateTrayPanelCard(c, card, originX, originY, above)

	// Fit the transparent flyout window to the card's untransformed layout size
	// (never the scaled Bounds) and freeze resizing while closing.
	if !s.trayPanel.closing {
		if height := int(math.Ceil(float64(cardBounds.H))); height > 0 {
			s.tray.ResizePanel(
				int(cardWidth+2*trayPanelPadX),
				height+int(padTop+padBottom),
			)
		}
		c.After(trayPanelRefresh)
	}
}

func (s *Shell) animateTrayPanelCard(c *ui.Context, card ui.Element, originX, originY float32, above bool) {
	t := theme.Current()
	reduced := s.reduceMotion(c)
	s.trayPanel.reduced = reduced
	card.TransformOrigin(originX, originY)

	if reduced || c.Instant() {
		if s.trayPanel.closing && !s.trayPanel.closeDispatched {
			s.trayPanel.closeDispatched = true
			s.tray.ClosePanelAsync()
		}
		return
	}

	enterY, closeY := -trayEnterOffsetY, -trayCloseOffsetY
	if above {
		enterY, closeY = trayEnterOffsetY, trayCloseOffsetY
	}
	anim := ui.Local(card, "tray-panel-anim", func() trayCardAnim { return trayCardAnim{} })

	if s.trayPanel.closing {
		if s.trayPanel.closeAt.IsZero() {
			s.trayPanel.closeAt = c.Now()
		}
		card.Cache()
		card.AnimatePose(ui.Pose{Scale: trayCloseScale, Y: closeY, Fade: 1}, ui.Animation{
			Duration: trayCloseDuration,
			Ease:     trayCloseEase,
		})
		if remaining := trayCloseDuration - c.Now().Sub(s.trayPanel.closeAt); remaining > 0 {
			c.After(remaining)
		} else if !s.trayPanel.closeDispatched {
			s.trayPanel.closeDispatched = true
			s.tray.ClosePanelAsync()
		}
		return
	}

	if !anim.seeded {
		anim.seeded = true
		anim.enterCacheUntil = c.Now().Add(trayEnterCacheTime)
		card.Cache()
		card.AnimatePose(ui.Pose{Scale: trayEnterScale, Y: enterY, Fade: 0.94}, ui.Animation{
			Duration: t.Motion.Duration.InstantNonzero,
		})
		c.AnimationFrame()
		return
	}

	if s.trayPanel.reopened {
		s.trayPanel.reopened = false
		anim.enterCacheUntil = c.Now().Add(trayEnterCacheTime)
	}
	card.AnimatePose(ui.Pose{Scale: 1, Y: 0, Fade: 0}, ui.Animation{
		Spring: ui.SpringOptions{Duration: trayEnterDuration, Bounce: trayEnterBounce},
	})
	if cacheLeft := anim.enterCacheUntil.Sub(c.Now()); cacheLeft > 0 {
		card.Cache()
		c.After(cacheLeft)
	}
}

func (s *Shell) trayPanelMCP(c *ui.Context) {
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
	ui.Column(c).FillWidth().PaddingTop(uikit.PopoverInset).Gap(uikit.PopoverInset).Children(func() {
		header := ui.Row(c).FillWidth().MinHeight(theme.Current().Size.Control).PaddingX(uikit.PopoverActionInset)
		header.AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
			uikit.Text(c, locales.T("messageMcpService"), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine()
			uikit.Badge(c, status, uikit.BadgeProps{Tone: tone, Dot: true, Size: uikit.SizeMd}).Role(ui.RoleStatus).Label(status)
			ui.Spacer(c)
			on := running
			toggle := uikit.Switch(c.Key("tray-mcp"), &on, uikit.ToggleProps{
				Label:    locales.T("messageEnableMcpService"),
				Disabled: !available || !s.businessReady() || s.mcp.Busy() || s.trayPanel.closing,
				Motion:   s.motion(c),
			})
			if toggle.Changed() && !s.trayPanel.closing {
				s.toggleMCPFromTray()
			}
		})
		if !running {
			return
		}
		ui.Row(c).FillWidth().PaddingEnd(uikit.PopoverActionInset).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.SpaceXS).Children(func() {
			addressCopy := uikit.CopyField(c, address, uikit.CopyFieldProps{
				Key: "tray-mcp-address", Label: locales.T("messageCopyListeningAddress"), Plain: true,
			})
			addressCopy.Root.MinWidth(0).Shrink(1).Disabled(s.trayPanel.closing)
			if addressCopy.Copied && !s.trayPanel.closing {
				desktophost.WriteClipboardText("http://" + address + "/mcp")
			}
			uikit.MCPStat(c, locales.T("messageCallsToday"), s.trayMCPCallsToday(c), false).Shrink(0)
		})
	})
}

func trayPanelDivider(c *ui.Context) {
	ui.Row(c).FillWidth().PaddingX(uikit.PopoverActionInset).Children(func() {
		uikit.Divider(c).Background(uikit.Color(theme.Current().Color.Border.Raised))
	})
}

func (s *Shell) trayPanelActivity(c *ui.Context) {
	approvals := 0
	if s.mcpCtrl != nil {
		approvals = s.mcpCtrl.ApprovalCount()
	}
	agents := len(s.mcp.AgentSessions())
	sessions := len(s.ssh.ActiveSessions())
	if approvals == 0 && agents == 0 && sessions == 0 {
		return
	}

	trayPanelDivider(c)
	// Each action already includes vertical space around its label.
	ui.Column(c).FillWidth().Children(func() {
		if approvals > 0 {
			s.trayPanelApprovals(c, approvals)
		}
		if agents > 0 && s.trayPanelSummaryRow(c, "tray-agent-sessions", locales.T("trayAgentSessions"), agents) {
			sessionsTab := mcpview.TabSessions
			s.openSectionFromTray(desktophost.SectionMCP, &sessionsTab)
		}
		if sessions > 0 && s.trayPanelSummaryRow(c, "tray-active-sessions", locales.T("trayActiveSessions"), sessions) {
			s.openSectionFromTray(desktophost.SectionSSH, nil)
		}
	})
}

func (s *Shell) trayPanelApprovals(c *ui.Context, count int) {
	label := locales.T("mcpQueueOpen")
	pending := fmt.Sprintf(locales.T("mcpQueueCount"), count)
	review := uikit.PopoverAction(c.Key("tray-approvals"), label, s.trayPanel.closing).
		FillWidth().Height(theme.Current().Size.ControlLg).Description(pending)
	review.Children(func() {
		uikit.Badge(c, pending, uikit.BadgeProps{Tone: uikit.ToneWarning, Dot: true}).PassThrough()
		ui.Spacer(c).PassThrough()
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextSmall}).PassThrough()
		uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs}).PassThrough()
	})
	if review.Clicked() && !s.trayPanel.closing {
		s.dismissTrayPanel()
		s.showMainWindow()
		s.mcp.RevealApprovals()
	}
}

func (s *Shell) trayPanelSummaryRow(c *ui.Context, key, title string, count int) bool {
	row := uikit.PopoverAction(c.Key(key), title, !s.businessReady() || s.trayPanel.closing).
		FillWidth().Description(strconv.Itoa(count))
	row.Children(func() {
		uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBody}).SingleLine().Grow(1).PassThrough()
		uikit.Count(c, count, uikit.CountProps{})
		uikit.Icon(c, uikit.IconArrowRight, uikit.IconProps{Size: uikit.SizeXs}).PassThrough()
	})
	return row.Clicked() && !s.trayPanel.closing
}

func (s *Shell) openSectionFromTray(section desktophost.Section, mcpTab *mcpview.Tab) {
	s.dismissTrayPanel()
	s.showMainWindow()
	if !s.businessReady() || s.AnyModalOpen() {
		return
	}
	jump := func() {
		s.SwitchSection(section)
		if mcpTab != nil && s.mcp != nil {
			s.mcp.SetTab(*mcpTab)
		}
	}
	if !s.deferWorkspaceDragAction(jump) {
		jump()
	}
	s.Invalidate()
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

type trayMCPHistoryCache struct {
	start   time.Time
	rev     uint64
	buckets []mcpadmin.CallBucket
	loading bool
}

func (s *Shell) trayMCPHistory(c *ui.Context) (buckets []mcpadmin.CallBucket, start time.Time, ready bool) {
	ctrl := s.mcpCtrl
	cached := ui.Local(c.Root(), "tray-mcp-history-24h", func() trayMCPHistoryCache { return trayMCPHistoryCache{} })
	now := time.Now()
	currentHour := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())
	start = currentHour.Add(-(trayMCPHistoryBuckets - 1) * time.Hour)
	rev := ctrl.DataRevision()
	stale := !cached.start.Equal(start) || cached.rev != rev
	if stale && !cached.loading {
		cached.loading = true
		ctx := s.appCtx()
		s.workers.Go(func() {
			loaded, err := ctrl.CallHistory(ctx, start, time.Hour, trayMCPHistoryBuckets)
			s.RunOnUI(func() {
				cached.loading = false
				if err == nil {
					cached.start, cached.rev, cached.buckets = start, rev, loaded
					s.tray.InvalidatePanel()
				}
			})
		})
	}
	if !cached.start.Equal(start) || len(cached.buckets) != trayMCPHistoryBuckets {
		return nil, start, false
	}
	return cached.buckets, start, true
}

func (s *Shell) trayPanelMCPHistory(c *ui.Context) {
	if s.mcpCtrl == nil {
		return
	}
	t := theme.Current()
	buckets, start, ready := s.trayMCPHistory(c)
	totalCalls, totalIssues, peak := 0, 0, 0
	for _, b := range buckets {
		totalCalls += b.Total
		totalIssues += b.Issues
		if b.Total > peak {
			peak = b.Total
		}
	}

	trayPanelDivider(c)
	section := ui.Column(c.Key("tray-mcp-history")).FillWidth().
		Padding(t.Space.XS, uikit.PopoverActionInset).Gap(t.Space.MD)
	section.Children(func() {
		title := locales.T("trayMcpActivity24h")
		header := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.XS)
		canNavigate := s.businessReady() && !s.trayPanel.closing
		chart := ui.ButtonBase(c.Key("tray-mcp-history-chart")).FillWidth().Height(trayMCPChartHeight).
			Radius(t.Radius.ControlSm).FocusRing(false).Disabled(!canNavigate).Role(ui.RoleButton).Label(title)
		if chart.FocusVisible() {
			uikit.FocusOutline(chart, t.Radius.ControlSm, t)
		}
		hovered := -1
		if x, _, over := chart.PointerPosition(); ready && over && canNavigate {
			hovered = trayMCPChartBarIndex(x, chart.LayoutBounds().W, len(buckets))
		}
		summary := "—"
		issues := totalIssues
		if ready {
			summary = locales.Named("trayMcpCallCount", "count", totalCalls)
			if hovered >= 0 {
				hour := buckets[hovered]
				summary = hour.Start.Format("15:00") + " · " + locales.Named("trayMcpCallCount", "count", hour.Total)
				issues = hour.Issues
			}
		}
		header.Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).
				SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).
				SingleLine().FontFeatures("tnum").Shrink(0)
			if issues > 0 {
				warning := "· " + locales.Named("trayMcpIssueCount", "count", issues)
				uikit.Text(c, warning, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneWarning}).
					SingleLine().FontFeatures("tnum").Shrink(0)
				summary += " " + warning
			}
		})
		chart.Description(summary).Draw(func(p *ui.Painter, r ui.Rect) {
			drawMCPHistoryBars(p, r, t, buckets, peak, hovered)
		})
		if chart.Clicked() && canNavigate {
			auditTab := mcpview.TabAudit
			s.openSectionFromTray(desktophost.SectionMCP, &auditTab)
		}

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
			for _, offset := range [...]int{0, trayMCPHistoryBuckets / 2, trayMCPHistoryBuckets - 1} {
				stamp := start.Add(time.Duration(offset) * time.Hour).Format("15:00")
				uikit.Text(c, stamp, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary}).
					FontFeatures("tnum").SingleLine()
			}
		})
	})
}

func trayMCPChartBarIndex(localX, width float32, count int) int {
	if width <= 0 || count <= 0 {
		return -1
	}
	idx := int(localX / width * float32(count))
	return max(0, min(count-1, idx))
}

func drawMCPHistoryBars(p *ui.Painter, r ui.Rect, t *theme.Theme, buckets []mcpadmin.CallBucket, peak, hovered int) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	const n = trayMCPHistoryBuckets
	gap := t.Space.XS
	barW := (r.W - float32(n-1)*gap) / float32(n)
	if barW < 2 {
		barW = 2
	}
	radius := min(t.Radius.Bar, barW/2)
	emptyH := float32(3)
	minActiveH := float32(6)
	maxActiveH := max(minActiveH, r.H-1)
	bottom := r.Y + r.H

	emptyBase := uikit.Color(t.Color.Surface.ControlStrong)
	emptyHover := uikit.Color(t.Color.Icon.Subtle)
	accentBase := uikit.Color(t.Color.Accent.Default)
	accentHover := uikit.Color(t.Color.Accent.Hover)
	warnBase := uikit.Color(t.Color.Warning.Default)

	for i := range n {
		x := r.X + float32(i)*(barW+gap)
		var total, issues int
		if i < len(buckets) {
			total, issues = buckets[i].Total, buckets[i].Issues
		}
		isHovered := hovered == i
		dimmed := hovered >= 0 && !isHovered

		if total <= 0 || peak <= 0 {
			col := emptyBase
			h := emptyH
			if isHovered {
				col = emptyHover
				h = emptyH + 1.5
			} else if dimmed {
				col = col.Alpha(0.55)
			}
			p.Fill(ui.Rect{X: x, Y: bottom - h, W: barW, H: h}, col, h/2)
			continue
		}

		ratio := float32(total) / float32(peak)
		barH := minActiveH + (maxActiveH-minActiveH)*ratio
		barTop := bottom - barH

		okColor := accentBase
		if isHovered {
			okColor = accentHover
		} else if dimmed {
			okColor = okColor.Alpha(0.38)
		}

		if issues <= 0 {
			p.Fill(ui.Rect{X: x, Y: barTop, W: barW, H: barH}, okColor, radius)
			continue
		}

		issueColor := warnBase
		if dimmed {
			issueColor = issueColor.Alpha(0.45)
		}
		if issues >= total {
			p.Fill(ui.Rect{X: x, Y: barTop, W: barW, H: barH}, issueColor, radius)
			continue
		}

		issueH := max(float32(3), barH*float32(issues)/float32(total))
		if barH-issueH < 2 {
			issueH = max(float32(2), barH-2)
		}
		okH := barH - issueH
		topR := min(radius, issueH/2)
		botR := min(radius, okH/2)
		p.FillRadii(ui.Rect{X: x, Y: barTop, W: barW, H: issueH}, [4]float32{topR, topR, 0, 0}, issueColor)
		p.FillRadii(ui.Rect{X: x, Y: barTop + issueH, W: barW, H: okH}, [4]float32{0, 0, botR, botR}, okColor)
	}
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
	trayPanelDivider(c)
	ui.Column(c).FillWidth().Padding(theme.SpaceXS, uikit.PopoverActionInset).Gap(theme.SpaceMD).Children(func() {
		label := locales.Named("trayTransfersInProgress", "count", len(active))
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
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
	ui.Row(c).FillWidth().Gap(uikit.PopoverInset).AlignItems(ui.Center).Children(func() {
		label := locales.T("messageOpenBurrow")
		open := uikit.PopoverAction(c.Key("tray-open"), label, s.trayPanel.closing)
		open.Grow(1).Height(theme.Current().Size.ControlSm).Children(func() {
			uikit.Text(c, label, uikit.TextProps{Style: uikit.TextBody}).SingleLine().Top(-0.5).PassThrough()
		})
		if open.Clicked() && !s.trayPanel.closing {
			s.dismissTrayPanel()
			s.showMainWindow()
		}
		if uikit.IconButton(c, uikit.IconSettings, uikit.IconButtonProps{
			Key: "tray-settings", Label: locales.T("settingsTitle"),
			Disabled: !s.businessReady() || s.trayPanel.closing, Variant: uikit.IconOnPopup, Size: uikit.SizeSm,
		}).Clicked() && !s.trayPanel.closing {
			s.dismissTrayPanel()
			s.openSettingsFromMenu()
		}
		// Quit runs the same quit sequence as the native menu's Quit role.
		if uikit.IconButton(c, uikit.IconPower, uikit.IconButtonProps{
			Key: "tray-quit", Label: locales.T("messageQuitApp"),
			Disabled: s.trayPanel.closing, Variant: uikit.IconOnPopup, Size: uikit.SizeSm,
		}).Clicked() && !s.trayPanel.closing {
			s.quitFromTray()
		}
	})
}
