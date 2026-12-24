package sshview

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func TestServerStatusIdentifiesDisconnectedPinnedSession(t *testing.T) {
	const name = "Build server"
	v := New(Deps{})
	t.Cleanup(v.Close)
	session := &remoteSession{
		endpoint: profile.Endpoint{
			Name:   name,
			Config: profile.Config{SSH: &profile.SSHOptions{Platform: string(testkit.PlatformWindows)}},
		},
	}
	v.tabs.Items = []*workspaceTab{{paneTab: workspace.NewTab(session)}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.serverStatus(c)
	}, 320, 460)
	for _, label := range []string{locales.T("messageServerStatus"), name, platformDisplayName(testkit.PlatformWindows)} {
		if _, ok := view.Find(label); !ok {
			t.Errorf("server status did not show %q", label)
		}
	}
}

func TestMonitorLoadStaysInsideStatusPanel(t *testing.T) {
	th := theme.Current()
	cpu := 100.0
	metrics := coreapp.Metrics{CPU: &cpu, Cores: 16}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		uikit.SidePanel(c, uikit.SidePanelProps{ContentPaddingX: th.Space.LG}, func() {
			statusCPU(c, th, metrics, nil, true, false)
		})
	}, int(th.Size.StatsPanel), 300)
	font := uikit.TextFont(uikit.TextCaption)
	font.Family = th.Font.Family.Mono
	for _, load := range []string{"1.10 1.46 2.57", "16.21 16.44 16.89", "120.12 125.06 123.45", "1001.01 1250.11 1234.05"} {
		metrics.Load = load
		view.Frame()
		view.Frame()
		parts := []string{load}
		if _, ok := view.Find(load); !ok {
			parts = strings.SplitN(load, " ", 2)
		}
		caption := locales.T("messageLoad")
		for i, part := range append(parts, caption) {
			r, ok := view.Find(part)
			face := font
			if part == caption {
				face = uikit.TextFont(uikit.TextCaption2)
				face.Size = th.Font.Size.Caption3
			} else if len(parts) > 1 && i == 0 {
				face.Size = th.Font.Size.Caption3
			}
			w, _ := ui.ShapeText(part, face, 0).Size()
			if !ok || r.W+0.1 < w || r.X+r.W > th.Size.StatsPanel-th.Space.LG+0.1 {
				t.Fatalf("load %q clipped: %v, need %g", part, r, w)
			}
		}
	}
}

func TestMonitorTopTenScrollsAndShrinksToAvailableProcesses(t *testing.T) {
	var scroll ui.ScrollState
	metrics := coreapp.Metrics{}
	for i := 1; i <= 10; i++ {
		metrics.Top = append(metrics.Top, testkit.MetricProcess{Name: fmt.Sprintf("worker-%d", i), CPU: float64(11 - i)})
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
	for _, stats := range []*testkit.MetricUsage{
		{Total: 0, Free: 0},
		{Total: 100, Free: 200},
	} {
		snap := &coreapp.MonitorSnapshot{
			Metrics: &coreapp.Metrics{DiskKey: "root"},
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
	if got, want := platformDisplayName(testkit.PlatformOther), locales.T("messageOtherSystem"); got != want {
		t.Fatalf("platformDisplayName(Other) = %q, want %q", got, want)
	}
	if got := platformDisplayName(testkit.PlatformDarwin); got != "macOS" {
		t.Fatalf("platformDisplayName(Darwin) = %q, want macOS", got)
	}

	snap := &coreapp.MonitorSnapshot{
		Metrics: &coreapp.Metrics{
			Unavailable: []string{testkit.MetricCPU, testkit.MetricMemory, testkit.MetricMount},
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
	samples := []coreapp.SamplePoint{
		{At: now.Add(-2 * time.Second), Value: &v1},
		{At: now, Value: &v2},
	}
	points := sparklinePoints(samples)
	if len(points) != 2 || points[0].Value == nil || *points[0].Value != 12.5 || !points[0].At.Equal(samples[0].At) || points[1].Value == nil || *points[1].Value != 45.0 {
		t.Fatalf("unexpected sparkline points: %+v", points)
	}
}
