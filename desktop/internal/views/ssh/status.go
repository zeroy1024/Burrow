package sshview

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

// monitorNotice explains failed or missing metrics. Collection progress and
// unsupported platforms show in the panel header instead.
func monitorNotice(snap *app.MonitorSnapshot) string {
	if snap == nil {
		return ""
	}
	if !snap.ErrorText.Empty() {
		return locales.T("messageMonitoringCollectionFailed") + locales.FromText(snap.ErrorText).String()
	}
	if snap.LastError != nil {
		return locales.T("messageMonitoringCollectionFailed") + locales.ErrorText(snap.LastError).String()
	}
	if snap.Metrics == nil {
		return ""
	}
	ids := snap.UnavailableMetrics()
	if len(ids) == 0 {
		return ""
	}
	unavailable := make([]string, 0, len(ids))
	for _, id := range ids {
		unavailable = append(unavailable, monitorUnavailableLabel(id))
	}
	return locales.T("messageUnavailable") + strings.Join(unavailable, locales.T("commonListSeparator"))
}

func platformDisplayName(p profile.Platform) string {
	switch p {
	case profile.PlatformLinux, profile.PlatformDarwin, profile.PlatformWindows:
		return p.DisplayName()
	default:
		return locales.T("messageOtherSystem")
	}
}

func monitorUnavailableLabel(id string) string {
	switch id {
	case app.MetricCPU:
		return "CPU"
	case app.MetricMemory:
		return locales.T("messageMemory")
	case app.MetricNetwork:
		return locales.T("messageNetwork")
	case app.MetricLoad:
		return locales.T("messageLoad2")
	case app.MetricUptime:
		return locales.T("messageUptime2")
	case app.MetricProcesses:
		return locales.T("messageProcessCount")
	case app.MetricTopProcesses:
		return locales.T("messageTopProcesses")
	case app.MetricMount:
		return locales.T("messageMountInformation")
	case app.MetricDisk:
		return locales.T("messageDiskCapacity")
	default:
		return id
	}
}

func monitorText(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

// monitorUptime drops the minutes when brief and the host has been up a day.
func monitorUptime(value *float64, brief bool) string {
	days, hours, minutes, ok := app.SplitUptime(value)
	if !ok {
		return "—"
	}
	if brief && days > 0 {
		return fmt.Sprintf(locales.T("messageDH"), days, hours)
	}
	if brief {
		return fmt.Sprintf(locales.T("messageHMin"), hours, minutes)
	}
	return fmt.Sprintf(locales.T("messageDHMin"), days, hours, minutes)
}

// statusLive is the indicator in the header: whether the panel shows
// live samples, is still collecting, or has nothing to collect.
type statusLive struct {
	label     string
	ink, halo color.NRGBA
	// beat is when the latest sample arrived; the dot jumps and settles
	// after it. Zero means it stays still.
	beat time.Time
}

func (v *View) renderStatusCard(c *ui.Context, statusShown, statusOpacity float32) {
	t := v.tokens()
	status := uikit.Card(c, v.cardProps(c, uikit.CardDefault)).Key("status").
		Width(t.Size.StatsPanel * statusShown).Shrink(0).
		MarginStart(uikit.WorkspaceGap * statusShown).Hidden(statusShown == 0 && statusOpacity == 0)
	if !v.StatusVisible() {
		status.PassThrough()
	}
	if v.reduceMotion(c) && !v.StatusVisible() && statusOpacity > 0 {
		// Geometry changes immediately; the old panel can still fade over the
		// expanded workspace without animating its width.
		status.Absolute().Top(0).Right(0).Bottom(0).Width(t.Size.StatsPanel)
	}
	if animate := v.deps.AnimateStartupStatus; animate != nil {
		animate(c, status)
	}
	status.Opacity(statusOpacity).Children(func() {
		if v.StatusVisible() && statusOpacity > 0 {
			uikit.SidePanelBody(c).Key("status-content").Transition(ui.ElementTransition{
				Colors:   true,
				Duration: t.Motion.Duration.Sidebar,
				Exit:     &ui.Motion{},
			}).Children(func() { v.serverStatus(c) })
		}
	})
}

func (v *View) serverStatus(c *ui.Context) {
	t := v.tokens()
	title := locales.T("messageServerStatus")
	var session *remoteSession
	var facts *app.HostFacts
	var osName, sessionName, systemName, factsMessage string
	var monitorSnap *app.MonitorSnapshot
	var live statusLive
	var empty uikit.EmptyProps
	var fresh bool
	reduced := v.reduceMotion(c)
	if tab := v.currentTab(); tab != nil && tab.Focused != nil {
		session = tab.Focused
		sessionName = session.endpoint.Name
		facts, factsMessage = v.statusHostFacts(session)
		if facts != nil {
			osName, systemName = factsOSName(*facts), facts.OSName
		} else {
			osName, systemName = v.hostSystem(session.endpoint)
		}
		if h := session.sshHandle(); session.state == connected && h != nil && !c.WindowHidden() {
			if snap, ok := h.CachedMonitorSnapshot(&v.statusCache); ok {
				monitorSnap = &snap
			}
		}
		switch {
		case session.state != connected:
			live, empty = statusOffline(t, session)
		case monitorSnap != nil && monitorSnap.Unsupported:
			live = statusLive{label: locales.T("messageNotMonitored"), ink: t.Color.Text.Quaternary}
			empty = uikit.EmptyProps{
				IconName: uikit.IconActivity,
				Title:    platformDisplayName(monitorSnap.Platform) + locales.T("messageDoesNotSupportMonitoringYet"),
				Detail:   locales.T("messageMonitoringMetricsAreCurrentlyAvailableOnlyForLinuxBasicInformationIsStillAvailable"),
			}
		default:
			fresh = monitorSnap != nil && monitorSnap.Fresh
			live = samplingStatus(t, monitorSnap, fresh, reduced)
		}
	}
	uikit.SidePanel(c, uikit.SidePanelProps{
		Title:           title,
		Scroll:          &v.statusScroll,
		ContentPaddingX: t.Space.LG,
		Scrollbar:       &v.statusScrollbar,
		Header: func() bool {
			v.statusPanelHeader(c, t, title, sessionName, osName, live)
			return false
		},
	}, func() {
		if session == nil {
			uikit.Text(
				c,
				locales.T("messageSelectATerminalToViewItsStatus"),
				uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
			).Margin(t.Space.MD, 0)
			return
		}
		ui.Column(c).Gap(t.Size.StatsSectionGap).Children(func() {
			var uptime *float64
			if empty.Title != "" {
				uikit.EmptyState(c, empty)
			} else {
				uptime = statusMetrics(c, t, monitorSnap, fresh, reduced)
			}
			statusFacts(c, facts, systemName, factsMessage, uptime)
			ui.Box(c).Height(t.Space.LG)
		})
	})
}

func (v *View) statusPanelHeader(c *ui.Context, t *theme.Theme, title, sessionName, osName string, live statusLive) {
	header := uikit.PaneHeader(c, uikit.HeaderProps{
		Density:  uikit.DensityTitle,
		Title:    title,
		Subtitle: sessionName,
		Leading: func() {
			if osName == "" {
				ink := uikit.OSLogoInkOn(t.Color.Icon.Default, t.Color.Surface.Card)
				ui.Image(c, uikit.IconSVG(uikit.IconServer)).Size(t.Size.Icon, t.Size.Icon).TextColor(uikit.Color(ink)).Shrink(0).PassThrough()
				return
			}
			if v.deps.ResolveOSIcon != nil {
				if svg, brand, ok := v.deps.ResolveOSIcon(osName); ok && svg != nil {
					ink := uikit.OSLogoInkOn(brand, t.Color.Surface.Card)
					ui.Image(c, svg).Size(t.Size.Icon, t.Size.Icon).TextColor(uikit.Color(ink)).Shrink(0).PassThrough()
					return
				}
			}
			uikit.OsLogo(c, osName, uikit.SizeXs)
		},
		Center: func() {
			if live.label != "" {
				statusLiveBadge(c, t, live)
			}
		},
	})
	header.Root.FillWidth().Height(t.Size.PanelHeader).PaddingX(t.Space.LG).Gap(t.Space.SM)
	if live.label != "" {
		uikit.Tip(c, header.Root, locales.T("messageFollowsTheFocusedTerminal"))
	}
}

func samplingStatus(t *theme.Theme, snap *app.MonitorSnapshot, fresh, reduced bool) statusLive {
	switch {
	case fresh && snap != nil:
		live := statusLive{label: locales.T("messageLive"), ink: t.Color.Success.Default, halo: t.Color.Success.Halo}
		if !reduced {
			live.beat = snap.UpdatedAt
		}
		return live
	case snap != nil && snap.Metrics != nil:
		return statusLive{label: locales.T("messageLastCollected"), ink: t.Color.Warning.Default, halo: t.Color.Warning.Halo}
	case snap != nil && (snap.LastError != nil || !snap.ErrorText.Empty()):
		return statusLive{label: locales.T("messageCollectionFailed"), ink: t.Color.Danger.Default, halo: t.Color.Danger.Tint14}
	default:
		return statusLive{label: locales.T("messageCollecting"), ink: t.Color.Warning.Default, halo: t.Color.Warning.Halo}
	}
}

func statusMetrics(c *ui.Context, t *theme.Theme, snap *app.MonitorSnapshot, fresh, reduced bool) *float64 {
	var metrics app.Metrics
	var history app.History
	var disk *float64
	var diskUsed, diskTotal uint64
	// Shimmer while a sample is on the way. Failed or unavailable values stay still.
	shimmer, diskShimmer := func(string) bool { return !reduced }, !reduced
	if snap != nil {
		history = snap.History
		if snap.Metrics != nil {
			metrics = *snap.Metrics
			if snap.DiskKey == metrics.DiskKey {
				disk, diskUsed, diskTotal = snap.DiskPercent, snap.DiskUsed, snap.DiskTotal
			}
			shimmer = func(item string) bool { return fresh && !reduced && !slices.Contains(metrics.Unavailable, item) }
			diskShimmer = shimmer(app.MetricMount) && snap.DiskError == nil && snap.DiskErrorText.Empty()
		} else if snap.LastError != nil || !snap.ErrorText.Empty() {
			shimmer, diskShimmer = func(string) bool { return false }, false
		}
		if notice := monitorNotice(snap); notice != "" {
			uikit.Text(c, notice, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
		}
	}
	statusCPU(c, t, metrics, history.CPU, snap != nil && snap.Metrics != nil, shimmer(app.MetricCPU))
	statusResources(c, t, metrics, disk, diskUsed, diskTotal, shimmer(app.MetricMemory), diskShimmer, reduced)
	statusNetwork(c, t, metrics, history, shimmer(app.MetricNetwork))
	statusProcesses(c, t, metrics, shimmer(app.MetricTopProcesses), reduced)
	return metrics.Uptime
}

// sparklinePoints converts headless monitor samples to UI sparkline points at
// the rendering boundary.
func sparklinePoints(samples []app.SamplePoint) []uikit.SparklinePoint {
	if len(samples) == 0 {
		return nil
	}
	points := make([]uikit.SparklinePoint, len(samples))
	for i, sample := range samples {
		points[i] = uikit.SparklinePoint{At: sample.At, Value: sample.Value}
	}
	return points
}

// Keep network indicators next to the badge in every pane. The desktop
// mode and resolution share the trailing edge and the terminal's palette.
func (v *View) paneFooterContent(c *ui.Context, session *remoteSession, surface *theme.Theme) {
	uikit.ConnectionBadge(c, connectionIndicatorState(session.state), surface)
	v.paneReadings(c, session, surface)
	ui.Spacer(c)
	var status string
	if session.managed != nil && session.isDesktop() {
		status = session.managedStatus()
	} else if session.isDesktop() {
		status = session.desktopStatus()
	}
	if status != "" {
		ui.Text(c, status).FontSize(surface.Font.Size.Footnote).TextColor(uikit.Color(surface.Color.Text.Secondary)).SingleLine().MinWidth(0).Shrink(1)
	}
	ui.Text(c, paneSizeLabel(session)).FontSize(surface.Font.Size.Footnote).SingleLine().Shrink(0)
}

// paneReadings shows a connected terminal's latency and latest samples in the
// pane footer. They appear together, with a dash until each has a value; a
// narrowing pane drops the wider network rates first, then the other samples.
func (v *View) paneReadings(c *ui.Context, session *remoteSession, surface *theme.Theme) {
	desktop := session.isDesktop()
	if session.managed != nil && !desktop {
		ui.Text(c, session.managedStatus()).FontSize(surface.Font.Size.Footnote).SingleLine()
		return
	}
	if session.managed != nil && !session.policy().State().Active() {
		return
	}
	if session.state != connected {
		return
	}
	if desktop {
		if session.desktop == nil || session.closing || !v.sectionActive || c.WindowHidden() {
			return
		}
		session.desktop.sampleLatency(c)
	}
	ui.Row(c).Shrink(0).Gap(surface.Space.MD).AlignItems(ui.Center).Children(func() {
		uikit.Latency(c, v.sessionLatencyMS(session), uikit.LatencyProps{Surface: surface, Label: locales.T("messageLatency")})
		if desktop {
			if session.layoutRect.W >= surface.Size.PaneMetricsNetMinWidth {
				down, up := session.desktop.rates(c)
				paneRates(c, surface, &down, &up)
			}
			return
		}
		if session.layoutRect.W < surface.Size.PaneMetricsMinWidth {
			return
		}
		var metrics app.MonitorReadings
		if h := session.sshHandle(); h != nil {
			metrics = h.MonitorReadings()
			if metrics.Unsupported {
				return
			}
		}
		percent := func(value *float64) string {
			if value == nil {
				return "—"
			}
			return fmt.Sprintf("%.0f%%", *value)
		}
		uikit.PaneMetric(c.Key("cpu"), uikit.IconCPU, percent(metrics.CPU), "CPU", surface)
		uikit.PaneMetric(c.Key("memory"), uikit.IconMemory, percent(metrics.Memory), locales.T("messageMemory"), surface)
		if session.layoutRect.W < surface.Size.PaneMetricsNetMinWidth {
			return
		}
		paneRates(c, surface, metrics.Down, metrics.Up)
	})
}

func paneRates(c *ui.Context, surface *theme.Theme, down, up *float64) {
	rate := func(value *float64) string {
		if value == nil {
			return "—"
		}
		number, unit := app.FormatByteRate(*value)
		if unit == "" {
			return number
		}
		return number + " " + unit
	}
	uikit.PaneMetric(c.Key("down"), uikit.IconArrowDown, rate(down), locales.T("messageDownload3"), surface)
	uikit.PaneMetric(c.Key("up"), uikit.IconArrowUp, rate(up), locales.T("messageUpload3"), surface)
}

// statusOffline describes a session that has no live connection.
func statusOffline(t *theme.Theme, session *remoteSession) (statusLive, uikit.EmptyProps) {
	hint := ""
	if session.awaitingConnect() {
		hint = locales.T("messagePressEnterInTheTerminalToReconnect")
	}
	switch session.state {
	case connecting:
		return statusLive{label: locales.T("messageConnecting2"), ink: t.Color.Warning.Default, halo: t.Color.Warning.Halo},
			uikit.EmptyProps{IconName: uikit.IconServer, Title: locales.T("messageConnecting3"), Detail: locales.T("messageServerStatusCollectionStartsAfterConnecting")}
	case connectionFailed:
		return statusLive{label: locales.T("messageConnectionFailed"), ink: t.Color.Danger.Default, halo: t.Color.Danger.Tint14},
			uikit.EmptyProps{IconName: uikit.IconTerminal, Title: locales.T("messageConnectionFailed"), Detail: hint}
	}
	return statusLive{label: locales.T("messageDisconnected"), ink: t.Color.Text.Quaternary},
		uikit.EmptyProps{IconName: uikit.IconTerminal, Title: locales.T("messageSessionDisconnected"), Detail: hint}
}

func (v *View) statusHostFacts(session *remoteSession) (*app.HostFacts, string) {
	if session.connection == nil {
		return nil, ""
	}
	status := session.connection.Facts()
	message := ""
	if status.Pending {
		message = locales.T("messageUpdatingHostInformation")
	}
	if errorText := locales.FromText(status.Error).String(); errorText != "" {
		message = locales.T("messageUnableToRetrieveHostInformation3") + errorText
	}
	return status.Facts, message
}

func statusLiveBadge(c *ui.Context, t *theme.Theme, live statusLive) {
	ui.Row(c).Shrink(0).Gap(t.Space.XS).AlignItems(ui.Center).Role(ui.RoleStatus).Label(live.label).PassThrough().Children(func() {
		size, ring := t.Size.DotSm, t.Size.DotHalo
		ui.Box(c).Size(size, size).Shrink(0).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
			// The dot and its halo start enlarged at each sample and ease
			// back, as the sketch's heartbeat.
			scale := float32(1)
			if !live.beat.IsZero() {
				if elapsed := p.Now().Sub(live.beat); elapsed < t.Motion.Duration.LiveBeat {
					progress := uikit.Easing(t.Motion.Easing.Out)(float32(max(elapsed, 0)) / float32(t.Motion.Duration.LiveBeat))
					scale = t.Opacity.LiveBeatScale + (1-t.Opacity.LiveBeatScale)*progress
					p.AnimationFrameRate(30)
				}
			}
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			dot, halo := size/2*scale, (size/2+ring)*scale
			if live.halo.A != 0 {
				p.Fill(ui.Rect{X: cx - halo, Y: cy - halo, W: 2 * halo, H: 2 * halo}, uikit.Color(live.halo), halo)
			}
			p.Fill(ui.Rect{X: cx - dot, Y: cy - dot, W: 2 * dot, H: 2 * dot}, uikit.Color(live.ink), dot)
		})
		uikit.Text(c, live.label, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneSecondary}).SingleLine().PassThrough()
	})
}

// statusHeading is a section label with its context on the right.
func statusHeading(c *ui.Context, label, meta string) {
	ui.Row(c).FillWidth().Gap(theme.SpaceSM).AlignItems(ui.Baseline).Children(func() {
		statusLabel(c, label)
		ui.Spacer(c)
		uikit.Text(c, meta, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).FontFeatures("tnum").
			SingleLine().Ellipsis("…").MinWidth(0)
	})
}

func statusLabel(c *ui.Context, label string) ui.Element {
	return uikit.Text(c, label, uikit.TextProps{Style: uikit.TextLabel, Tone: uikit.ToneSecondary}).SingleLine().Shrink(0)
}

func statusCaption(c *ui.Context, text string) ui.Element {
	return uikit.Text(c, text, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary}).FontFeatures("tnum").SingleLine()
}

// statusFigure sets a value with a smaller unit after it.
func statusFigure(c *ui.Context, t *theme.Theme, value, unit string, size, unitSize float32, weight int, tone uikit.Tone) ui.Element {
	if unit == "" {
		return ui.Text(c, value).FontSize(size).FontWeight(weight).TextColor(uikit.ToneColor(tone)).
			FontFeatures("tnum").SingleLine().Shrink(0)
	}
	spans := [2]ui.Span{
		{Text: value, Size: size, Weight: weight, Color: uikit.ToneColor(tone), Features: "tnum"},
		{Text: unit, Size: unitSize, Weight: t.Font.Weight.Medium, Color: uikit.Color(t.Color.Text.Secondary)},
	}
	return ui.RichText(c, spans[:]...).SingleLine().Shrink(0)
}

// statusTone colors a usage percentage at the Meter's thresholds.
func statusTone(t *theme.Theme, percent float64) uikit.Tone {
	switch {
	case percent >= float64(t.Size.MeterCriticalRatio)*100:
		return uikit.ToneDanger
	case percent >= float64(t.Size.MeterWarnRatio)*100:
		return uikit.ToneWarning
	}
	return uikit.ToneNeutral
}

// statusPlaceholder stands in for a bar or chart that has no data yet.
func statusPlaceholder(c *ui.Context, t *theme.Theme, height float32, shimmer bool) {
	ui.Box(c).Height(height).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		statusSkeleton(p, t, r, shimmer)
	})
}

// statusSkeleton paints a placeholder block. A shimmering one carries a soft
// band three widths wide that sweeps left to right, crossing the block in
// about half of each period.
func statusSkeleton(p *ui.Painter, t *theme.Theme, r ui.Rect, shimmer bool) {
	radius := t.Radius.Bar
	base := uikit.Color(t.Color.Border.Subtle)
	uikit.FillRounded(p, r, base, radius)
	if !shimmer {
		return
	}
	elapsed := p.Now().UnixNano() % int64(t.Motion.Duration.Shimmer)
	phase := float32(elapsed) / float32(t.Motion.Duration.Shimmer)
	if phase >= .5 {
		p.After(t.Motion.Duration.Shimmer - time.Duration(elapsed))
		return
	}
	band := ui.Rect{X: r.X + r.W*(6*phase-2), Y: r.Y, W: 3 * r.W, H: r.H}
	stops := [3]ui.GradientStop{
		{Color: base, At: 0}, {Color: uikit.Color(t.Color.Fill.Shimmer), At: .4}, {Color: base, At: .8},
	}
	p.Clip(r, radius, func() {
		p.FillGradient(band, ui.LinearGradient{Angle: 90, Stops: stops[:]}, 0)
	})
	p.AnimationFrameRate(30)
}

func statusCPU(c *ui.Context, t *theme.Theme, metrics app.Metrics, samples []app.SamplePoint, sampled, shimmer bool) {
	cores := "—"
	if metrics.Cores > 0 {
		cores = locales.Named("monitorCoreCount", "count", metrics.Cores)
	}
	ui.Column(c).Gap(t.Space.SM).Children(func() {
		statusHeading(c, "CPU", cores)
		ui.Row(c).FillWidth().Wrap().Gap(t.Space.XS).AlignItems(ui.End).Children(func() {
			if metrics.CPU == nil {
				statusFigure(c, t, "—", "", t.Size.StatsValueLarge, 0, t.Font.Weight.Medium, uikit.ToneTertiary)
			} else {
				statusFigure(c, t, fmt.Sprintf("%.0f", *metrics.CPU), "%", t.Size.StatsValueLarge, t.Font.Size.Small,
					t.Font.Weight.Medium, statusTone(t, *metrics.CPU))
			}
			statusLoad(c, t, metrics)
		})
		peak, hasSamples := app.Peak(samples)
		if !hasSamples {
			statusPlaceholder(c, t, t.Size.StatsChartHeight, shimmer)
			if sampled && metrics.CPU == nil {
				statusCaption(c, locales.T("messageTwoSamplesAreRequiredToEstablishABaseline"))
			}
			return
		}
		scale := app.CPUScale(peak)
		uikit.Sparkline(c, sparklinePoints(samples), uikit.SparklineProps{
			Height: t.Size.StatsChartHeight,
			Max:    scale,
			Window: app.DefaultHistoryWindow,
			Grid:   true,
			Label:  locales.T("messageCpuUsageTrend"),
		})
		ui.Row(c).FillWidth().Gap(t.Space.SM).Children(func() {
			statusCaption(c, fmt.Sprintf(locales.T("messageAboutMinutes"), scale))
			ui.Spacer(c)
			statusCaption(c, fmt.Sprintf(locales.T("messagePeak"), peak))
		})
	})
}

// Keep the last two readings together. Wide fallback fonts may need the
// full panel width below the CPU figure instead of the space beside it.
func statusLoad(c *ui.Context, t *theme.Theme, metrics app.Metrics) {
	fields, _, high := app.ParseLoad(metrics.Load, metrics.Cores)
	load := strings.Join(fields, " ")
	if load == "" {
		load = "—"
	}
	props := uikit.TextProps{Style: uikit.TextCaption, Mono: true}
	if high {
		props.Tone = uikit.ToneWarning
	}
	column := ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).AlignItems(ui.End).
		Description(locales.T("messageAverageLoadOverAndMinutes"))
	type measurement struct {
		text, pair       string
		width, pairWidth float32
	}
	measured := ui.Local(column, "load-width", func() measurement { return measurement{} })
	if measured.text != load {
		font := uikit.TextFont(props.Style)
		font.Family = t.Font.Family.Mono
		*measured = measurement{text: load}
		measured.width, _ = ui.ShapeText(load, font, 0).Size()
		if len(fields) == 3 {
			_, measured.pair, _ = strings.Cut(load, " ")
			measured.pairWidth, _ = ui.ShapeText(measured.pair, font, 0).Size()
		}
	}
	column.Basis(measured.pairWidth).Children(func() {
		ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(t.Space.XS).AlignItems(ui.Center).Children(func() {
			statusCaption(c, locales.T("messageLoad")).FontSize(t.Font.Size.Caption3).FontFeatures("")
			if len(fields) == 3 && measured.width > column.Bounds().W {
				uikit.Text(c, fields[0], props).FontSize(t.Font.Size.Caption3)
				load = measured.pair
			}
		})
		uikit.Text(c, load, props).FillWidth().TextAlign(ui.End)
	})
}

func statusResources(
	c *ui.Context, t *theme.Theme, metrics app.Metrics, disk *float64, diskUsed, diskTotal uint64,
	memoryShimmer, diskShimmer, reduced bool,
) {
	ui.Column(c).Gap(t.Space.MD).Children(func() {
		memory, free := "—", ""
		if metrics.Memory != nil {
			memory = fmt.Sprintf("%.1f / %.1f GB", float64(metrics.MemoryUsed)/1e9, float64(metrics.MemoryTotal)/1e9)
			var avail uint64
			if metrics.MemoryTotal > metrics.MemoryUsed {
				avail = metrics.MemoryTotal - metrics.MemoryUsed
			}
			free = fmt.Sprintf(locales.T("messageGbAvailable"), float64(avail)/1e9)
		}
		statusResource(c, t, locales.T("messageMemory"), "", metrics.Memory, memory, free, memoryShimmer, reduced)
		usage := "—"
		if disk != nil {
			usage = fmt.Sprintf("%.1f / %.1f GB", float64(diskUsed)/1e9, float64(diskTotal)/1e9)
			// Match df's integer display without rounding the sampled value.
			rounded := math.Ceil(*disk)
			disk = &rounded
		}
		statusResource(c, t, locales.T("messageDisk"), "/", disk, usage, statusFilesystem(metrics), diskShimmer, reduced)
	})
}

func statusResource(c *ui.Context, t *theme.Theme, label, mount string, percent *float64, usage, detail string, shimmer, reduced bool) {
	ui.Column(c).Gap(t.Space.XS).Children(func() {
		ui.Row(c).FillWidth().Gap(t.Space.XS).AlignItems(ui.Baseline).Children(func() {
			statusLabel(c, label)
			if mount != "" {
				uikit.Text(c, mount, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary, Mono: true}).SingleLine()
			}
			ui.Spacer(c)
			if percent == nil {
				statusFigure(c, t, "—", "", t.Font.Size.BodyLg, 0, t.Font.Weight.Semibold, uikit.ToneTertiary)
				return
			}
			statusFigure(c, t, fmt.Sprintf("%.0f", *percent), "%", t.Font.Size.BodyLg, t.Font.Size.Caption2,
				t.Font.Weight.Semibold, statusTone(t, *percent))
		})
		if percent == nil {
			statusPlaceholder(c, t, t.Size.MeterHeight, shimmer)
		} else {
			uikit.Meter(c, *percent, 0, 100, uikit.MeterProps{
				Label:  label,
				Value:  usage,
				Motion: uikit.MotionOverride(reduced),
			})
		}
		ui.Row(c).FillWidth().Gap(t.Space.SM).Children(func() {
			uikit.Text(c, usage, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).
				FontFeatures("tnum").SingleLine().Shrink(0)
			ui.Spacer(c)
			if detail != "" {
				uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneTertiary}).
					FontFeatures("tnum").SingleLine().Ellipsis("…").MinWidth(0)
			}
		})
	})
}

func statusFilesystem(metrics app.Metrics) string {
	return app.FilesystemLabel(metrics.DiskDevice, metrics.Filesystem)
}

func statusNetwork(c *ui.Context, t *theme.Theme, metrics app.Metrics, history app.History, shimmer bool) {
	// Both directions share one scale so their heights compare.
	downPeak, _ := app.Peak(history.NetIn)
	upPeak, _ := app.Peak(history.NetOut)
	top := max(downPeak, upPeak)
	ui.Column(c).Gap(t.Space.SM).Children(func() {
		statusHeading(c, locales.T("messageNetwork"), locales.T("messageDefaultRouteInterface"))
		ui.Row(c).FillWidth().Gap(t.Space.SM).Children(func() {
			statusRate(c, t, locales.T("messageDownload3"), metrics.Down, history.NetIn, top, shimmer)
			statusRate(c, t, locales.T("messageUpload3"), metrics.Up, history.NetOut, top, shimmer)
		})
	})
}

func statusRate(c *ui.Context, t *theme.Theme, label string, value *float64, samples []app.SamplePoint, top float64, shimmer bool) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(t.Space.XS).Children(func() {
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine()
		if value == nil {
			statusFigure(c, t, "—", "", t.Font.Size.Title, 0, t.Font.Weight.Semibold, uikit.ToneTertiary)
		} else {
			number, unit := app.FormatByteRate(*value)
			if unit != "" {
				unit = " " + unit
			}
			statusFigure(c, t, number, unit, t.Font.Size.Title, t.Font.Size.Caption2, t.Font.Weight.Semibold, uikit.ToneNeutral)
		}
		if _, hasSamples := app.Peak(samples); !hasSamples {
			statusPlaceholder(c, t, t.Size.StatsNetChartHeight, shimmer)
			return
		}
		uikit.Sparkline(c, sparklinePoints(samples), uikit.SparklineProps{
			Height: t.Size.StatsNetChartHeight,
			Max:    top,
			Window: app.DefaultHistoryWindow,
			Label:  label + locales.T("messageTrend"),
		})
	})
}

func statusProcesses(c *ui.Context, t *theme.Theme, metrics app.Metrics, shimmer, reduced bool) {
	meta := "CPU"
	if metrics.Processes != nil {
		meta = locales.Named("monitorProcessesCount", "count", *metrics.Processes)
	}
	ui.Column(c).Gap(t.Space.XS).Children(func() {
		statusHeading(c, locales.Named("monitorProcessRanking", "limit", app.TopProcessLimit), meta)
		ui.Column(c).Children(func() {
			if len(metrics.Top) == 0 && shimmer {
				// Uneven name lengths, as fractions of the row, read as a list
				// still loading; the value column is a fixed short bar.
				const value = .17
				widths := [...]float32{.36, .28, .41, .23}
				rows := app.TopProcessLimit
				if metrics.Processes != nil {
					rows = min(rows, *metrics.Processes)
				}
				for index := range rows {
					name := widths[index%len(widths)]
					ui.Box(c).Key(index).FillWidth().Height(t.Size.KeyValueRow).Draw(func(p *ui.Painter, r ui.Rect) {
						line := t.Size.StatsSkeletonLine
						y := r.Y + (r.H-line)/2
						statusSkeleton(p, t, ui.Rect{X: r.X, Y: y, W: r.W * name, H: line}, true)
						statusSkeleton(p, t, ui.Rect{X: r.X + r.W*(1-value), Y: y, W: r.W * value, H: line}, true)
					})
				}
				return
			}
			if len(metrics.Top) == 0 {
				statusProcess(c, t, 0, "—", "—", 0, false, reduced)
				return
			}
			for index, process := range metrics.Top {
				share := float32(min(process.CPU/100, 1))
				statusProcess(c, t, index, process.Name, fmt.Sprintf("%.1f%%", process.CPU), share, process.CPU >= 0.05, reduced)
			}
		})
	})
}

// statusProcess draws a Top row over a bar of its share of one core.
func statusProcess(c *ui.Context, t *theme.Theme, key int, name, value string, share float32, active, reduced bool) {
	style, tone := uikit.TextSmall, uikit.ToneTertiary
	if active {
		style, tone = uikit.TextLabel, uikit.ToneNeutral
	}
	row := ui.Row(c).Key(key).FillWidth().Height(t.Size.KeyValueRow).Gap(t.Space.SM).AlignItems(ui.Center)
	uikit.DrawBarScalar(c, row, "share", share, uikit.Tween(t.Motion.Duration.Focus), reduced, func(p *ui.Painter, r ui.Rect, shownShare float32) {
		if shownShare <= 0 {
			return
		}
		// The bar reaches into the panel padding so the text keeps the column's edge.
		inset := t.Space.SM
		uikit.FillRounded(p, ui.Rect{X: r.X - inset, Y: r.Y, W: (r.W + 2*inset) * shownShare, H: r.H}, uikit.Color(t.Color.Accent.Tint10), t.Radius.ControlSm)
	})
	row.Children(func() {
		uikit.Text(c, name, uikit.TextProps{Style: uikit.TextMono, Tone: tone}).SingleLine().Ellipsis("…").Basis(0).Grow(1).MinWidth(0)
		uikit.Text(c, value, uikit.TextProps{Style: style, Tone: tone}).FontFeatures("tnum").SingleLine().Shrink(0)
	})
}

// statusFacts shows the host's basic information, which outlives the
// connection; uptime is live and only given while sampling.
func statusFacts(
	c *ui.Context,
	facts *app.HostFacts,
	systemName, message string,
	uptime *float64,
) {
	meta := ""
	if uptime != nil {
		meta = locales.T("messageUp") + monitorUptime(uptime, true)
	}
	hostname, kernel, arch := "—", "—", "—"
	if facts != nil {
		hostname, kernel, arch = monitorText(facts.Hostname), monitorText(facts.Kernel), monitorText(facts.Arch)
	}
	ui.Column(c).FillWidth().Gap(theme.SpaceSM).Children(func() {
		statusHeading(c, locales.T("messageOperatingSystem"), meta)
		ui.Column(c).FillWidth().Gap(theme.SpaceSM).Children(func() {
			if systemName != "" {
				uikit.Text(c, systemName, uikit.TextProps{Style: uikit.TextSmall})
			}
			statusFact(c, locales.T("messageHostname"), hostname, true)
			statusFact(c, locales.T("messageKernel"), kernel, true)
			ui.Row(c).FillWidth().Gap(theme.SpaceLG).Children(func() {
				statusFact(c, locales.T("messageArchitecture"), arch, true).Shrink(0)
				if uptime != nil {
					statusFact(c, locales.T("messageUptime2"), monitorUptime(uptime, false), false)
				}
			})
			if facts != nil && facts.Platform == profile.PlatformWindows {
				statusFact(c, locales.T("messageDefaultShell"), monitorText(facts.Shell), true)
			}
			if message != "" {
				uikit.Text(c, message, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
			}
		})
	})
}

// statusFact stacks a label over its value, which wraps rather than being cut.
func statusFact(c *ui.Context, label, value string, mono bool) ui.Element {
	return ui.Column(c).MinWidth(0).Children(func() {
		statusCaption(c, label)
		style := uikit.TextSmall
		if mono {
			style = uikit.TextMono
		}
		uikit.Text(c, value, uikit.TextProps{Style: style})
	})
}
