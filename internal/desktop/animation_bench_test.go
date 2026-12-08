package desktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

func BenchmarkStartupSplashReveal(b *testing.B) {
	b.ReportAllocs()
	var totalBuilds int
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		s := startupSplash{visible: true, played: true}
		var builds int
		tt := ui.NewTester(func(c *ui.Context) {
			builds++
			uikit.Install(c)
			s.advance(c.Now(), true, false)
			root := ui.Column(c).Fill()
			root.Children(func() {
				header := ui.Box(c).Key("header").FillWidth().Height(36).Background(ui.RGB(40, 44, 52))
				s.pose(c, header, splashTabs)
				ui.Row(c).Grow(1).Children(func() {
					rail := ui.Box(c).Key("rail").Width(52).FillHeight().Background(ui.RGB(32, 36, 44))
					s.pose(c, rail, splashRail)
					side := ui.Box(c).Key("side").Width(220).FillHeight().Background(ui.RGB(36, 40, 48))
					s.pose(c, side, splashSidebar)
					main := ui.Box(c).Key("main").Grow(1).FillHeight().Background(ui.RGB(20, 24, 30))
					s.pose(c, main, splashMainPane)
				})
			})
			if s.visible && (!s.behindWorkspace() || c.Now().Sub(s.opening) < uikit.StartupSplashVeilEnd) {
				c.AnimationFrame()
			}
		}, 960, 600)
		tt.Advance(splashOpeningAt + uikit.StartupSplashVeilEnd + 16*time.Millisecond)
		builds = 0
		b.StartTimer()
		tt.Advance(320 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkSidebarSlideOverTerminal(b *testing.B) {
	a := &app{prefs: appPreferences{ReduceMotion: "off", Translucency: true}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	session := a.newDisconnectedSession("prod", host{name: "Prod", address: "10.0.0.1", user: "ops", port: 22}, false, nil)
	session.output = make([]terminalLine, 30)
	for i := range session.output {
		session.output[i] = terminalLine{{Text: "deploy@prod-web-01:~/app$ journalctl -f --lines=50"}}
	}
	tab := &workspaceTab{paneTab: workspace.NewTab(session)}
	a.tabs.Items = []*workspaceTab{tab}
	a.pages[sectionSSH].sidebarWidth = 240

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		uikit.SetBackdropTranslucent(c, true)
		a.beginWorkspaceFrame(c)
		t := theme.Current()
		root := ui.Row(c).Fill()
		target := float32(1)
		if a.page().sidebarCollapsed {
			target = 0
		}
		shown := root.AnimateTo("sidebar", target, ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
		w, h := c.Size()
		root.Children(func() {
			ui.Box(c).Key("sidebar").Width(240 * shown).MarginEnd(8 * shown).FillHeight().Background(ui.RGB(38, 42, 48))
			a.terminals(c, ui.Point{X: w - (240+8)*shown, Y: h})
		})
	}, 960, 540)
	tt.Advance(500 * time.Millisecond)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		a.page().sidebarCollapsed = !a.page().sidebarCollapsed
		tt.Frame()
		b.StartTimer()
		tt.Advance(200 * time.Millisecond)
	}
}

func BenchmarkMonitorPulseAndSkeleton(b *testing.B) {
	var builds int
	var live statusLive
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		uikit.Install(c)
		if live.beat.IsZero() {
			t := theme.Current()
			live = statusLive{label: "Live", ink: t.Color.Success.Default, halo: t.Color.Success.Halo, beat: c.Now()}
		}
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			statusLiveBadge(c, live)
			ui.Box(c).Size(240, 14).Draw(func(p *ui.Painter, r ui.Rect) {
				statusSkeleton(p, r, true)
			})
		})
	}, 320, 120)
	tt.SetScale(2)

	b.ReportAllocs()
	var totalBuilds int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		live.beat = tt.Now()
		tt.Frame()
		builds = 0
		b.StartTimer()
		tt.Advance(400 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkGatewayRouteFlow(b *testing.B) {
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		uikit.Install(c)
		ui.Row(c).Fill().Padding(12).AlignItems(ui.Center).Children(func() {
			gatewayRouteLink(c, "WireGuard", gatewayLinkFlow, false)
		})
	}, 260, 60)
	tt.SetScale(2)

	b.ReportAllocs()
	builds = 0
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Advance(300 * time.Millisecond)
	}
	b.ReportMetric(float64(builds)/float64(b.N), "builds/op")
}

func BenchmarkPaneRevealBlur(b *testing.B) {
	session := &remoteSession{}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		card := ui.Box(c).Fill().Background(ui.RGB(20, 24, 30))
		card.Children(func() {
			ui.Text(c, "deploy@prod-web-01:~$ htop").TextColor(ui.RGB(220, 230, 240))
		})
		paneReveal(c, card, session, ui.RGB(20, 24, 30))
	}, 640, 360)
	tt.SetScale(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		startPaneReveal(session)
		tt.Frame()
		b.StartTimer()
		tt.Advance(250 * time.Millisecond)
	}
}
