package uikit

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func benchSiblingRows(c *ui.Context, count int) {
	t := theme.Current()
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		for i := range count {
			ui.Row(c).Key(i).FillWidth().Height(24).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("Session row %02d", i)).FontSize(t.Font.Size.Body).SingleLine()
				ui.Spacer(c)
				ui.Text(c, "10.0.0.1:22").FontSize(t.Font.Size.Footnote).SingleLine()
			})
		}
	})
}

func BenchmarkProgressAnimation(b *testing.B) {
	t := theme.Current()
	value := float32(0.1)
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			Progress(c, ProgressProps{
				Value:     value,
				Animation: ui.Animation{Spring: Spring(t.Motion.Spring.Smooth)},
				Tone:      ProgressRunning,
				Motion:    MotionAllow,
				Label:     "Transfer",
			})
			benchSiblingRows(c, 50)
		})
	}, 720, 480)
	tt.Advance(500 * time.Millisecond)

	b.ReportAllocs()
	var totalBuilds int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if i%2 == 0 {
			value = 0.85
		} else {
			value = 0.15
		}
		tt.Frame()
		builds = 0
		b.StartTimer()
		tt.Advance(200 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkMeterAnimation(b *testing.B) {
	level := 0.2
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			for i := range 4 {
				Meter(c.Key(i), level+float64(i)*0.05, 0, 1, MeterProps{Label: "CPU", Value: "20%", Motion: MotionAllow})
			}
			benchSiblingRows(c, 40)
		})
	}, 420, 520)
	tt.Advance(300 * time.Millisecond)

	b.ReportAllocs()
	var totalBuilds int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if i%2 == 0 {
			level = 0.72
		} else {
			level = 0.24
		}
		tt.Frame()
		builds = 0
		b.StartTimer()
		tt.Advance(150 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkSwitchAnimation(b *testing.B) {
	on := false
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			Switch(c, &on, ToggleProps{Label: "Cursor blink", Motion: MotionAllow})
			benchSiblingRows(c, 50)
		})
	}, 720, 520)
	tt.Advance(500 * time.Millisecond)

	b.ReportAllocs()
	var totalBuilds int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		on = !on
		tt.Frame()
		builds = 0
		b.StartTimer()
		tt.Advance(300 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkPermissionCheckboxAnimation(b *testing.B) {
	for _, n := range []int{10, 50, 100} {
		b.Run(fmt.Sprintf("%dRows", n), func(b *testing.B) {
			rows := make([]PermissionMatrixRow, n)
			for i := range rows {
				name := fmt.Sprintf("prod-%03d", i)
				rows[i] = PermissionMatrixRow{
					ID: name, Name: name, Protocol: "ssh", Endpoint: "user@host:22",
					SupportsSSH: true, SupportsFiles: true,
				}
			}
			builds := 0
			tt := ui.NewTester(func(c *ui.Context) {
				builds++
				Install(c)
				ui.Scroll(c).Fill().Children(func() {
					PermissionMatrix(c, rows, "", MotionAllow, nil)
				})
			}, 720, 520)
			tt.Advance(time.Second)
			b.ReportAllocs()
			var totalBuilds int
			for b.Loop() {
				b.StopTimer()
				rows[0].AllowRead = !rows[0].AllowRead
				tt.Frame()
				builds = 0
				b.StartTimer()
				tt.Advance(300 * time.Millisecond)
				totalBuilds += builds
			}
			b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
		})
	}
}

func BenchmarkSlidingSelectionAnimation(b *testing.B) {
	selected := 0
	items := []SegItem{{Label: "General"}, {Label: "Terminal"}, {Label: "Appearance"}, {Label: "Shortcuts"}}
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			Segmented(c, &selected, items, SegmentedProps{Label: "Category", Motion: MotionAllow})
			benchSiblingRows(c, 50)
		})
	}, 720, 520)
	tt.Advance(500 * time.Millisecond)

	b.ReportAllocs()
	var totalBuilds int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		selected = (selected + 1) % len(items)
		tt.Frame()
		builds = 0
		b.StartTimer()
		tt.Advance(350 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkScrollbarFadeAnimation(b *testing.B) {
	var scroll ui.ScrollState
	var state ScrollbarState
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		host := ui.Box(c).Fill()
		host.Children(func() {
			scroller := ui.Scroll(c).Fill().TrackScroll(&scroll).Children(func() {
				benchSiblingRows(c, 80)
			})
			Scrollbars(c, host, scroller, &scroll, ScrollbarProps{Label: "List", State: &state})
		})
	}, 420, 360)
	tt.Advance(time.Second)

	b.ReportAllocs()
	var totalBuilds int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if i%2 == 0 {
			scroll.Y = 120
		} else {
			scroll.Y = 24
		}
		tt.Frame()
		builds = 0
		b.StartTimer()
		tt.Advance(1200 * time.Millisecond)
		totalBuilds += builds
	}
	b.ReportMetric(float64(totalBuilds)/float64(b.N), "builds/op")
}

func BenchmarkTabSpinnerAnimation(b *testing.B) {
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		ui.Row(c).Padding(8).Gap(8).Children(func() {
			TabSpinner(c, SpinnerProps{Motion: MotionAllow})
			ui.Text(c, "prod-web-01")
		})
	}, 200, 48)
	tt.SetScale(2)

	b.ReportAllocs()
	builds = 0
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Advance(160 * time.Millisecond)
	}
	b.ReportMetric(float64(builds)/float64(b.N), "builds/op")
}

func BenchmarkSpinnerAnimation(b *testing.B) {
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Row(c).Padding(8).Children(func() {
			Spinner(c, SpinnerProps{Size: SizeMd, Motion: MotionAllow})
		})
	}, 64, 64)
	tt.SetScale(2)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Advance(250 * time.Millisecond)
	}
}

func BenchmarkStartupSplashIntro(b *testing.B) {
	var age time.Duration
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		DrawStartupSplash(c, StartupSplashFrame{
			Age:    age,
			Window: Color(theme.Current().Color.Bg.Window),
		})
	}, 960, 640)
	tt.SetScale(2)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		age = time.Duration((i%40)+1) * 16 * time.Millisecond
		tt.Frame()
	}
}

func BenchmarkScrollFadeBlur(b *testing.B) {
	bg := Color(theme.Current().Color.Surface.Terminal)
	var tick int
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Box(c).Fill().Background(bg).Children(func() {
			ui.Column(c).Fill().Padding(8).Gap(4).Children(func() {
				for i := range 20 {
					ui.Text(c, fmt.Sprintf("[%04d] deploy@prod:~/srv$ tail -f /var/log/app.log line=%d", tick, i)).SingleLine()
				}
			})
			ScrollFade(c.Key("top"), EdgeTop, ScrollFadeProps{Height: 36, Background: bg, Translucent: true})
			ScrollFade(c.Key("bottom"), EdgeBottom, ScrollFadeProps{Height: 28, Background: bg, Translucent: true})
		})
	}, 640, 360)
	tt.SetScale(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tick++
		tt.Frame()
	}
}
