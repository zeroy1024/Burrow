package desktop

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svcmonitor "github.com/zeroy1024/Burrow/internal/service/monitor"

	"github.com/egoist/mygo/ui"
)

// statusLive is the indicator in the header: whether the panel shows
// live samples, is still collecting, or has nothing to collect.
type statusLive struct {
	label     string
	ink, halo color.NRGBA
	// beat is when the latest sample arrived; the dot jumps and settles
	// after it. Zero means it stays still.
	beat time.Time
}

func (a *app) serverStatus(c *ui.Context) {
	t := theme.Current()
	title := locales.T("messageServerStatus")
	headerIcon := systemStyle{icon: uikit.IconSVG(uikit.IconServer), color: t.Color.Icon.Default}
	var session *remoteSession
	var facts *hostinfo.Facts
	var sessionName, systemName, factsMessage string
	var monitorSnap *svcmonitor.TargetSnapshot
	var live statusLive
	var empty uikit.EmptyProps
	var fresh bool
	reduced := a.reduceMotion(c)
	if tab := a.currentTab(); tab != nil {
		session = tab.Focused
		sessionName = session.endpoint.name
		facts, factsMessage = a.statusHostFacts(session)
		if facts != nil {
			headerIcon, systemName = factsStyle(*facts), facts.OSName
		} else {
			headerIcon, systemName = a.hostSystem(session.endpoint)
		}
		if snap, ok := a.sessionMonitorSnapshot(session); ok {
			monitorSnap = &snap
		}
		switch {
		case session.state != connected:
			live, empty = statusOffline(session)
		case monitorSnap != nil && monitorSnap.Unsupported:
			live = statusLive{label: locales.T("messageNotMonitored"), ink: t.Color.Text.Quaternary}
			empty = uikit.EmptyProps{IconName: uikit.IconActivity,
				Title:  platformDisplayName(monitorSnap.Platform) + locales.T("messageDoesNotSupportMonitoringYet"),
				Detail: locales.T("messageMonitoringMetricsAreCurrentlyAvailableOnlyForLinuxBasicInformationIsStillAvailable")}
		default:
			fresh = monitorSnap != nil && monitorSnap.Fresh
			live = samplingStatus(monitorSnap, fresh, reduced)
		}
	}
	uikit.SidePanel(c, uikit.SidePanelProps{
		Title: title, Scroll: &a.statusScroll,
		ContentPaddingX: 16,
		Scrollbar:       &a.statusScrollbar,
		Header: func() bool {
			statusPanelHeader(c, title, sessionName, headerIcon, live)
			return false
		},
	}, func() {
		if session == nil {
			uikit.Text(
				c,
				locales.T("messageSelectATerminalToViewItsStatus"),
				uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
			).Margin(14, -2, 14, -2)
			return
		}
		ui.Column(c).Gap(t.Size.StatsSectionGap).Children(func() {
			var uptime *float64
			if empty.Title != "" {
				uikit.EmptyState(c, empty)
			} else {
				uptime = statusMetrics(c, monitorSnap, fresh, reduced)
			}
			a.statusFacts(c, facts, systemName, factsMessage, uptime)
			ui.Box(c).Height(8)
		})
	})
}

func statusPanelHeader(c *ui.Context, title, sessionName string, icon systemStyle, live statusLive) {
	t := theme.Current()
	header := uikit.PaneHeader(c, uikit.HeaderProps{
		Density:  uikit.DensityTitle,
		Title:    title,
		Subtitle: sessionName,
		Leading: func() {
			ink := uikit.OSLogoInkOn(icon.color, t.Color.Surface.Card)
			ui.Image(c, icon.icon).Size(t.Size.Icon, t.Size.Icon).TextColor(uikit.Color(ink)).Shrink(0).PassThrough()
		},
		Center: func() {
			if live.label != "" {
				statusLiveBadge(c, live)
			}
		},
	})
	header.Root.FillWidth().Height(t.Size.PanelHeader).Padding(0, 16).Gap(6)
	if live.label != "" {
		uikit.Tip(c, header.Root, locales.T("messageFollowsTheFocusedTerminal"))
	}
}

func samplingStatus(snap *svcmonitor.TargetSnapshot, fresh, reduced bool) statusLive {
	t := theme.Current()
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

func statusMetrics(c *ui.Context, snap *svcmonitor.TargetSnapshot, fresh, reduced bool) *float64 {
	var metrics hostinfo.Metrics
	var history svcmonitor.History
	var disk *float64
	var diskUsed, diskTotal uint64
	// Shimmer while a sample is on the way. Failed or unavailable values stay still.
	shimmer, diskShimmer := func(string) bool { return !reduced }, !reduced
	if snap != nil {
		history = snap.History.Window(c.Now().Round(0), svcmonitor.DefaultHistoryWindow)
		if snap.Metrics != nil {
			metrics = *snap.Metrics
			if snap.Disk != nil && snap.DiskKey == metrics.DiskKey {
				if percent, used, total, ok := svcmonitor.DiskUsagePercent(snap.Disk); ok {
					diskUsed, diskTotal = used, total
					disk = &percent
				}
			}
			shimmer = func(item string) bool { return fresh && !reduced && !slices.Contains(metrics.Unavailable, item) }
			diskShimmer = shimmer(hostinfo.MetricMount) && snap.DiskError == nil && snap.DiskErrorText.Empty()
		} else if snap.LastError != nil || !snap.ErrorText.Empty() {
			shimmer, diskShimmer = func(string) bool { return false }, false
		}
		if notice := monitorNotice(snap); notice != "" {
			uikit.Text(c, notice, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
		}
	}
	statusCPU(c, metrics, history.CPU, snap != nil && snap.Metrics != nil, shimmer(hostinfo.MetricCPU))
	statusResources(c, metrics, disk, diskUsed, diskTotal, shimmer(hostinfo.MetricMemory), diskShimmer, reduced)
	statusNetwork(c, metrics, history, shimmer(hostinfo.MetricNetwork))
	statusProcesses(c, metrics, shimmer(hostinfo.MetricTopProcesses), reduced)
	return metrics.Uptime
}

// sparklinePoints converts headless monitor samples to UI sparkline points at
// the rendering boundary.
func sparklinePoints(samples []svcmonitor.SamplePoint) []uikit.SparklinePoint {
	if len(samples) == 0 {
		return nil
	}
	points := make([]uikit.SparklinePoint, len(samples))
	for i, sample := range samples {
		points[i] = uikit.SparklinePoint{At: sample.At, Value: sample.Value}
	}
	return points
}

// paneReadings shows a connected terminal's latency and latest samples in the
// pane footer. They appear together, with a dash until each has a value; a
// narrowing pane drops the wider network rates first, then the other samples.
func (a *app) paneReadings(c *ui.Context, session *remoteSession, surface *theme.Theme) {
	if session.state != connected {
		return
	}

	ui.Row(c).Shrink(0).Gap(12).AlignItems(ui.Center).Children(func() {
		uikit.Latency(c, a.sshLatencyMS(session), uikit.LatencyProps{Surface: surface, Label: locales.T("messageLatency")})
		snap, hasSnap := a.sessionMonitorSnapshot(session)
		if hasSnap && snap.Unsupported || session.layoutRect.W < surface.Size.PaneMetricsMinWidth {
			return
		}
		metrics := hostinfo.Metrics{}
		if hasSnap && snap.Fresh && snap.Metrics != nil {
			metrics = *snap.Metrics
		}
		percent := func(value *float64) string {
			if value == nil {
				return "—"
			}
			return fmt.Sprintf("%.0f%%", *value)
		}
		rate := func(value *float64) string {
			if value == nil {
				return "—"
			}
			number, unit := svcmonitor.FormatByteRate(*value)
			if unit == "" {
				return number
			}
			return number + " " + unit
		}
		uikit.PaneMetric(c.Key("cpu"), uikit.IconCPU, percent(metrics.CPU), "CPU", surface)
		uikit.PaneMetric(c.Key("memory"), uikit.IconMemory, percent(metrics.Memory), locales.T("messageMemory"), surface)
		if session.layoutRect.W < surface.Size.PaneMetricsNetMinWidth {
			return
		}
		uikit.PaneMetric(c.Key("down"), uikit.IconArrowDown, rate(metrics.Down), locales.T("messageDownload3"), surface)
		uikit.PaneMetric(c.Key("up"), uikit.IconArrowUp, rate(metrics.Up), locales.T("messageUpload3"), surface)
	})
}

// statusOffline describes a session that has no live connection.
func statusOffline(session *remoteSession) (statusLive, uikit.EmptyProps) {
	t := theme.Current()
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

func (a *app) statusHostFacts(session *remoteSession) (*hostinfo.Facts, string) {
	var facts *hostinfo.Facts
	var pending bool
	var errorText string
	if group := session.connection; group != nil {
		if key, ok := a.groupFactsKey(group); ok {
			if value, found := a.catalogSvc().HostFactsByKey(key); found {
				facts = &value
			}
		}
		if a.core != nil {
			if snap, ok := a.core.Conn().GroupSnapshot(svcconn.ScopeTerminal, group.id); ok {
				if snap.Facts != nil {
					cp := *snap.Facts
					facts = &cp
				}
				pending = snap.FactsPending && snap.Connected
				errorText = locales.FromText(snap.FactsError).String()
			}
		}
	}
	message := ""
	if pending {
		message = locales.T("messageUpdatingHostInformation")
	}
	if errorText != "" {
		message = locales.T("messageUnableToRetrieveHostInformation3") + errorText
	}
	return facts, message
}

func statusLiveBadge(c *ui.Context, live statusLive) {
	t := theme.Current()
	ui.Row(c).Shrink(0).Gap(5).AlignItems(ui.Center).Role(ui.RoleStatus).Label(live.label).PassThrough().Children(func() {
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
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Baseline).Children(func() {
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
func statusFigure(c *ui.Context, value, unit string, size, unitSize float32, weight int, tone uikit.Tone) ui.Element {
	t := theme.Current()
	spans := []ui.Span{{Text: value, Size: size, Weight: weight, Color: uikit.ToneColor(tone), Features: "tnum"}}
	if unit != "" {
		spans = append(spans, ui.Span{Text: unit, Size: unitSize, Weight: t.Font.Weight.Medium, Color: uikit.Color(t.Color.Text.Secondary)})
	}
	return ui.RichText(c, spans...).SingleLine().Shrink(0)
}

// statusTone colors a usage percentage at the Meter's thresholds.
func statusTone(percent float64) uikit.Tone {
	p := theme.Current()
	switch {
	case percent >= float64(p.Size.MeterCriticalRatio)*100:
		return uikit.ToneDanger
	case percent >= float64(p.Size.MeterWarnRatio)*100:
		return uikit.ToneWarning
	}
	return uikit.ToneNeutral
}

// statusPlaceholder stands in for a bar or chart that has no data yet.
func statusPlaceholder(c *ui.Context, height float32, shimmer bool) {
	ui.Box(c).Height(height).FillWidth().Draw(func(p *ui.Painter, r ui.Rect) {
		statusSkeleton(p, r, shimmer)
	})
}

// statusSkeleton paints a placeholder block. A shimmering one carries a soft
// band three widths wide that sweeps left to right, crossing the block in
// about half of each period, as the sketch's CSS does.
func statusSkeleton(p *ui.Painter, r ui.Rect, shimmer bool) {
	t := theme.Current()
	radius := t.Radius.Bar
	base := uikit.Color(t.Color.Border.Subtle)
	p.Fill(r, base, radius)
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

func statusCPU(c *ui.Context, metrics hostinfo.Metrics, samples []svcmonitor.SamplePoint, sampled, shimmer bool) {
	t := theme.Current()
	cores := "—"
	if metrics.Cores > 0 {
		cores = locales.Named("monitorCoreCount", "count", metrics.Cores)
	}
	ui.Column(c).Gap(8).Children(func() {
		statusHeading(c, "CPU", cores)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
			if metrics.CPU == nil {
				statusFigure(c, "—", "", t.Size.StatsValueLarge, 0, t.Font.Weight.Medium, uikit.ToneTertiary)
			} else {
				statusFigure(c, fmt.Sprintf("%.0f", *metrics.CPU), "%", t.Size.StatsValueLarge, t.Font.Size.Title,
					t.Font.Weight.Medium, statusTone(*metrics.CPU))
			}
			ui.Spacer(c)
			load, high := statusLoad(metrics)
			ui.Column(c).Shrink(0).Gap(2).AlignItems(ui.End).Description(locales.T("messageAverageLoadOverAndMinutes")).Children(func() {
				statusCaption(c, locales.T("messageLoad"))
				tone := uikit.ToneNeutral
				if high {
					tone = uikit.ToneWarning
				}
				uikit.Text(c, load, uikit.TextProps{Style: uikit.TextCaption, Tone: tone, Mono: true}).SingleLine()
			})
		})
		peak, hasSamples := svcmonitor.Peak(samples)
		if !hasSamples {
			statusPlaceholder(c, t.Size.StatsChartHeight, shimmer)
			if sampled && metrics.CPU == nil {
				statusCaption(c, locales.T("messageTwoSamplesAreRequiredToEstablishABaseline"))
			}
			return
		}
		scale := svcmonitor.CPUScale(peak)
		uikit.Sparkline(c, sparklinePoints(samples), uikit.SparklineProps{
			Height: t.Size.StatsChartHeight, Max: scale, Window: svcmonitor.DefaultHistoryWindow, Grid: true, Label: locales.T("messageCpuUsageTrend"),
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			statusCaption(c, fmt.Sprintf(locales.T("messageAboutMinutes"), scale))
			ui.Spacer(c)
			statusCaption(c, fmt.Sprintf(locales.T("messagePeak"), peak))
		})
	})
}

// statusLoad lists the 1, 5 and 15 minute loads; high reports a 1-minute
// load above the core count.
func statusLoad(metrics hostinfo.Metrics) (text string, high bool) {
	fields, _, high := svcmonitor.ParseLoad(metrics.Load, metrics.Cores)
	if len(fields) == 0 {
		return "—", false
	}
	return strings.Join(fields, " "), high
}

func statusResources(
	c *ui.Context, metrics hostinfo.Metrics, disk *float64, diskUsed, diskTotal uint64,
	memoryShimmer, diskShimmer, reduced bool,
) {
	ui.Column(c).Gap(14).Children(func() {
		memory, free := "—", ""
		if metrics.Memory != nil {
			memory = fmt.Sprintf("%.1f / %.1f GB", float64(metrics.MemoryUsed)/1e9, float64(metrics.MemoryTotal)/1e9)
			free = fmt.Sprintf(locales.T("messageGbAvailable"), float64(metrics.MemoryTotal-metrics.MemoryUsed)/1e9)
		}
		statusResource(c, locales.T("messageMemory"), "", metrics.Memory, memory, free, memoryShimmer, reduced)
		usage := "—"
		if disk != nil {
			usage = fmt.Sprintf("%.1f / %.1f GB", float64(diskUsed)/1e9, float64(diskTotal)/1e9)
		}
		statusResource(c, locales.T("messageDisk"), "/", disk, usage, statusFilesystem(metrics), diskShimmer, reduced)
	})
}

func statusResource(c *ui.Context, label, mount string, percent *float64, usage, detail string, shimmer, reduced bool) {
	t := theme.Current()
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Baseline).Children(func() {
			statusLabel(c, label)
			if mount != "" {
				uikit.Text(c, mount, uikit.TextProps{Style: uikit.TextCaption2, Tone: uikit.ToneTertiary, Mono: true}).SingleLine()
			}
			ui.Spacer(c)
			if percent == nil {
				statusFigure(c, "—", "", t.Font.Size.BodyLg, 0, t.Font.Weight.Semibold, uikit.ToneTertiary)
				return
			}
			statusFigure(c, fmt.Sprintf("%.0f", *percent), "%", t.Font.Size.BodyLg, t.Font.Size.Caption2,
				t.Font.Weight.Semibold, statusTone(*percent))
		})
		if percent == nil {
			statusPlaceholder(c, t.Size.MeterHeight, shimmer)
		} else {
			uikit.Meter(c, *percent, 0, 100, uikit.MeterProps{
				Label: label, Value: usage, Motion: uikit.MotionOverride(reduced),
			})
		}
		ui.Row(c).FillWidth().Gap(8).Children(func() {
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

func statusFilesystem(metrics hostinfo.Metrics) string {
	return svcmonitor.FilesystemLabel(metrics.DiskDevice, metrics.Filesystem)
}

func statusNetwork(c *ui.Context, metrics hostinfo.Metrics, history svcmonitor.History, shimmer bool) {
	// Both directions share one scale so their heights compare.
	downPeak, _ := svcmonitor.Peak(history.NetIn)
	upPeak, _ := svcmonitor.Peak(history.NetOut)
	top := max(downPeak, upPeak)
	ui.Column(c).Gap(8).Children(func() {
		statusHeading(c, locales.T("messageNetwork"), locales.T("messageDefaultRouteInterface"))
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			statusRate(c, locales.T("messageDownload3"), metrics.Down, history.NetIn, top, shimmer)
			statusRate(c, locales.T("messageUpload3"), metrics.Up, history.NetOut, top, shimmer)
		})
	})
}

func statusRate(c *ui.Context, label string, value *float64, samples []svcmonitor.SamplePoint, top float64, shimmer bool) {
	t := theme.Current()
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine()
		if value == nil {
			statusFigure(c, "—", "", t.Font.Size.Title, 0, t.Font.Weight.Semibold, uikit.ToneTertiary)
		} else {
			number, unit := svcmonitor.FormatByteRate(*value)
			if unit != "" {
				unit = " " + unit
			}
			statusFigure(c, number, unit, t.Font.Size.Title, t.Font.Size.Caption2, t.Font.Weight.Semibold, uikit.ToneNeutral)
		}
		if _, hasSamples := svcmonitor.Peak(samples); !hasSamples {
			statusPlaceholder(c, t.Size.StatsNetChartHeight, shimmer)
			return
		}
		uikit.Sparkline(c, sparklinePoints(samples), uikit.SparklineProps{
			Height: t.Size.StatsNetChartHeight, Max: top, Window: svcmonitor.DefaultHistoryWindow, Label: label + locales.T("messageTrend"),
		})
	})
}

func statusProcesses(c *ui.Context, metrics hostinfo.Metrics, shimmer, reduced bool) {
	t := theme.Current()
	meta := "CPU"
	if metrics.Processes != nil {
		meta = locales.Named("monitorProcessesCount", "count", *metrics.Processes)
	}
	ui.Column(c).Gap(6).Children(func() {
		statusHeading(c, locales.T("messageTopProcesses"), meta)
		ui.Column(c).Gap(2).Children(func() {
			if len(metrics.Top) == 0 && shimmer {
				// Uneven name lengths, as fractions of the row, read as a list
				// still loading; the value column is a fixed short bar.
				const value = .17
				for index, name := range []float32{.36, .28, .41, .23} {
					ui.Box(c).Key(index).FillWidth().Height(t.Size.KeyValueRow).Draw(func(p *ui.Painter, r ui.Rect) {
						line := t.Size.StatsSkeletonLine
						y := r.Y + (r.H-line)/2
						statusSkeleton(p, ui.Rect{X: r.X, Y: y, W: r.W * name, H: line}, true)
						statusSkeleton(p, ui.Rect{X: r.X + r.W*(1-value), Y: y, W: r.W * value, H: line}, true)
					})
				}
				return
			}
			for index := range 4 {
				name, value, share, active := "—", "—", float32(0), false
				if index < len(metrics.Top) {
					process := metrics.Top[index]
					name, value = process.Name, fmt.Sprintf("%.1f%%", process.CPU)
					share = float32(min(process.CPU/100, 1))
					// A process shown as 0.0% recedes with the empty rows.
					active = process.CPU >= 0.05
				}
				statusProcess(c, index, name, value, share, active, reduced)
			}
		})
	})
}

// statusProcess draws a Top row over a bar of its share of one core.
func statusProcess(c *ui.Context, key int, name, value string, share float32, active, reduced bool) {
	t := theme.Current()
	style, tone := uikit.TextSmall, uikit.ToneTertiary
	if active {
		style, tone = uikit.TextLabel, uikit.ToneNeutral
	}
	row := ui.Row(c).Key(key).FillWidth().Height(t.Size.KeyValueRow).Gap(8).AlignItems(ui.Center)
	uikit.DrawScalar(c, row, "share", share, uikit.Tween(t.Motion.Duration.Focus), reduced, func(p *ui.Painter, r ui.Rect, shownShare float32) {
		if shownShare <= 0 {
			return
		}
		// The bar reaches into the panel padding so the text keeps the column's edge.
		inset := float32(6)
		p.Fill(ui.Rect{X: r.X - inset, Y: r.Y, W: (r.W + 2*inset) * shownShare, H: r.H}, uikit.Color(t.Color.Accent.Tint10), t.Radius.ControlSm)
	})
	row.Children(func() {
		uikit.Text(c, name, uikit.TextProps{Style: uikit.TextMono, Tone: tone}).SingleLine().Ellipsis("…").Basis(0).Grow(1).MinWidth(0)
		uikit.Text(c, value, uikit.TextProps{Style: style, Tone: tone}).FontFeatures("tnum").SingleLine().Shrink(0)
	})
}

// statusFacts shows the host's basic information, which outlives the
// connection; uptime is live and only given while sampling.
func (a *app) statusFacts(
	c *ui.Context,
	facts *hostinfo.Facts,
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
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		statusHeading(c, locales.T("messageOperatingSystem"), meta)
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			if systemName != "" {
				uikit.Text(c, systemName, uikit.TextProps{Style: uikit.TextSmall})
			}
			statusFact(c, locales.T("messageHostname"), hostname, true)
			statusFact(c, locales.T("messageKernel"), kernel, true)
			ui.Row(c).FillWidth().Gap(16).Children(func() {
				statusFact(c, locales.T("messageArchitecture"), arch, true).Shrink(0)
				if uptime != nil {
					statusFact(c, locales.T("messageUptime2"), monitorUptime(uptime, false), false)
				}
			})
			if facts != nil && facts.Platform == hostinfo.Windows {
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
	return ui.Column(c).MinWidth(0).Gap(1).Children(func() {
		statusCaption(c, label)
		style := uikit.TextSmall
		if mono {
			style = uikit.TextMono
		}
		uikit.Text(c, value, uikit.TextProps{Style: style})
	})
}
