package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

func BenchmarkStartupSplashReveal(b *testing.B) {
	b.ReportAllocs()
	var totalBuilds int
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		sp := startupSplash{visible: true, played: true}
		var builds int
		tt := ui.NewTester(func(c *ui.Context) {
			builds++
			uikit.Install(c)
			sp.advance(c.Now(), true, false)
			root := ui.Column(c).Fill()
			root.Children(func() {
				header := ui.Box(c).Key("header").FillWidth().Height(36).Background(ui.RGB(40, 44, 52))
				sp.pose(c, header, splashTabs)
				ui.Row(c).Grow(1).Children(func() {
					rail := ui.Box(c).Key("rail").Width(52).FillHeight().Background(ui.RGB(32, 36, 44))
					sp.pose(c, rail, splashRail)
					side := ui.Box(c).Key("side").Width(220).FillHeight().Background(ui.RGB(36, 40, 48))
					sp.pose(c, side, splashSidebar)
					main := ui.Box(c).Key("main").Grow(1).FillHeight().Background(ui.RGB(20, 24, 30))
					sp.pose(c, main, splashMainPane)
				})
			})
			if sp.visible && (!sp.behindWorkspace() || c.Now().Sub(sp.opening) < uikit.StartupSplashVeilEnd) {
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
	s := New(Config{})
	b.Cleanup(func() {
		s.closeConnections()
		if s.coreDirtyUnsub != nil {
			s.coreDirtyUnsub()
		}
		_ = s.core.Close()
	})
	prefs := s.core.Catalog().Snapshot().Preferences
	prefs.ReduceMotion = "off"
	prefs.Translucency = true
	_ = s.core.Catalog().UpdatePreferences(prefs)
	s.ssh.OpenEndpoint(profile.Endpoint{
		Name: "Prod", Host: "10.0.0.1", User: "ops", Port: 22,
	}, "")
	s.catalog.SetSidebarWidth(svccatalog.ScopeSSH, 240)

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		uikit.SetBackdropTranslucent(c, true)
		s.ssh.BeginFrame(c, ui.Point{}, true)
		t := theme.Current()
		root := ui.Row(c).Fill()
		target := float32(1)
		if s.catalog.SidebarCollapsed(svccatalog.ScopeSSH) {
			target = 0
		}
		shown := root.AnimateTo("sidebar", target, ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)})
		w, h := c.Size()
		root.Children(func() {
			ui.Box(c).Key("sidebar").Width(240 * shown).MarginEnd(8 * shown).FillHeight().Background(ui.RGB(38, 42, 48))
			s.ssh.RenderWorkspace(c, ui.Point{X: max(0, w-(240+8)*shown), Y: h})
		})
	}, 960, 540)
	tt.Advance(500 * time.Millisecond)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		s.catalog.ToggleSidebar(svccatalog.ScopeSSH)
		tt.Frame()
		b.StartTimer()
		tt.Advance(200 * time.Millisecond)
	}
}
