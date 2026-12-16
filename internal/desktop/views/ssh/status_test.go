package sshview

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	svcmonitor "github.com/zeroy1024/Burrow/internal/service/monitor"
)

func TestServerStatusIdentifiesDisconnectedPinnedSession(t *testing.T) {
	const name = "Build server"
	v := New(Deps{})
	t.Cleanup(v.Close)
	session := &remoteSession{
		endpoint: profile.Endpoint{
			Name:   name,
			Config: profile.Config{SSH: &profile.SSHOptions{Platform: string(hostinfo.Windows)}},
		},
	}
	v.tabs.Items = []*workspaceTab{{paneTab: workspace.NewTab(session)}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.serverStatus(c)
	}, 320, 460)
	for _, label := range []string{locales.T("messageServerStatus"), name, platformDisplayName(hostinfo.Windows)} {
		if _, ok := view.Find(label); !ok {
			t.Errorf("server status did not show %q", label)
		}
	}
}

func TestMonitorTopTenScrollsAndShrinksToAvailableProcesses(t *testing.T) {
	var scroll ui.ScrollState
	metrics := hostinfo.Metrics{}
	for i := 1; i <= 10; i++ {
		metrics.Top = append(metrics.Top, hostinfo.Process{Name: fmt.Sprintf("worker-%d", i), CPU: float64(11 - i)})
	}
	const height = 220
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		uikit.SidePanel(c, uikit.SidePanelProps{Scroll: &scroll, ContentPaddingX: 16}, func() {
			statusProcesses(c, theme.Current(), metrics, false, true)
		})
	}, 204, height)
	if _, ok := view.Find(locales.MonitorProcessRanking(10)); !ok {
		t.Fatal("missing Top 10 heading")
	}
	view.Scroll(100, 150, 0, 300)
	if row, ok := view.Find("worker-10"); !ok || scroll.Y <= 0 || row.H <= 0 || row.Y+row.H > height {
		t.Fatalf("tenth process is unreachable: row=%+v, scroll=%+v", row, scroll)
	}
	metrics.Top = metrics.Top[:2]
	view.Frame()
	if _, ok := view.Find("worker-2"); !ok || scroll.MaxY != 0 {
		t.Fatal("short process list retained empty rows")
	}
}

func TestMonitorUptimeBounds(t *testing.T) {
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), 1e15 + 1, 2e19} {
		v := bad
		if got := monitorUptime(&v, false); got != "—" {
			t.Fatalf("monitorUptime(%v) = %q, want —", bad, got)
		}
		if got := monitorUptime(&v, true); got != "—" {
			t.Fatalf("monitorUptime(%v, brief) = %q, want —", bad, got)
		}
	}
	if got := monitorUptime(nil, false); got != "—" {
		t.Fatalf("monitorUptime(nil) = %q, want —", got)
	}
	ok := 90061.0
	if got := monitorUptime(&ok, false); got == "—" || got == "" {
		t.Fatalf("monitorUptime(90061) = %q, want formatted uptime", got)
	}
}

func TestServerStatusGuardsInvalidDiskStats(t *testing.T) {
	for _, stats := range []*hostinfo.Usage{
		{Total: 0, Free: 0},
		{Total: 100, Free: 200},
	} {
		snap := &svcmonitor.TargetSnapshot{
			Metrics: &hostinfo.Metrics{DiskKey: "root"},
			DiskKey: "root",
			Disk:    stats,
		}
		view := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			ui.Column(c).Children(func() {
				statusMetrics(c, theme.Current(), snap, false, true)
			})
		}, 320, 640)
		if _, foundNaN := view.Find("NaN%"); foundNaN {
			t.Fatalf("disk stats %+v rendered NaN%%", *stats)
		}
	}
}

func TestPlatformDisplayNameAndMonitorUnavailableLocalization(t *testing.T) {
	if got, want := platformDisplayName(hostinfo.Other), locales.T("messageOtherSystem"); got != want {
		t.Fatalf("platformDisplayName(Other) = %q, want %q", got, want)
	}
	if got := platformDisplayName(hostinfo.Darwin); got != "macOS" {
		t.Fatalf("platformDisplayName(Darwin) = %q, want macOS", got)
	}

	snap := &svcmonitor.TargetSnapshot{
		Metrics: &hostinfo.Metrics{
			Unavailable: []string{hostinfo.MetricCPU, hostinfo.MetricMemory, hostinfo.MetricMount},
		},
		DiskError: errors.New("sftp unavailable"),
	}
	want := locales.T("messageUnavailable") + "CPU" + locales.T("commonListSeparator") +
		locales.T("messageMemory") + locales.T("commonListSeparator") +
		locales.T("messageMountInformation") + locales.T("commonListSeparator") +
		locales.T("messageDiskCapacity")
	if got := monitorNotice(snap); got != want {
		t.Fatalf("monitorNotice = %q, want %q", got, want)
	}
}

func TestSparklinePointsConversion(t *testing.T) {
	if got := sparklinePoints(nil); got != nil {
		t.Fatalf("sparklinePoints(nil) = %v, want nil", got)
	}
	now := time.Now().Round(0)
	v1, v2 := 12.5, 45.0
	samples := []svcmonitor.SamplePoint{
		{At: now.Add(-2 * time.Second), Value: &v1},
		{At: now, Value: &v2},
	}
	points := sparklinePoints(samples)
	if len(points) != 2 || points[0].Value == nil || *points[0].Value != 12.5 || !points[0].At.Equal(samples[0].At) || points[1].Value == nil || *points[1].Value != 45.0 {
		t.Fatalf("unexpected sparkline points: %+v", points)
	}
}
