package sshview

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func BenchmarkMonitorPulseAndSkeleton(b *testing.B) {
	var builds int
	var live statusLive
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		uikit.Install(c)
		t := theme.Current()
		if live.beat.IsZero() {
			live = statusLive{label: "Live", ink: t.Color.Success.Default, halo: t.Color.Success.Halo, beat: c.Now()}
		}
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			statusLiveBadge(c, t, live)
			ui.Box(c).Size(240, 14).Draw(func(p *ui.Painter, r ui.Rect) {
				statusSkeleton(p, t, r, true)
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

func BenchmarkPaneRevealBlur(b *testing.B) {
	v := New(Deps{})
	defer v.Close()
	session := &remoteSession{}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		card := ui.Box(c).Fill().Background(ui.RGB(20, 24, 30))
		card.Children(func() {
			ui.Text(c, "deploy@prod-web-01:~$ htop").TextColor(ui.RGB(220, 230, 240))
		})
		v.paneReveal(c, card, session, ui.RGB(20, 24, 30))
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
