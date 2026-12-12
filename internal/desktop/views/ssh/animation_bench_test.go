package sshview

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func liveAnimationPane(tb testing.TB, blink bool) *ui.Tester {
	tb.Helper()
	v := newTestView(host.ThemeEnv{ReduceMotion: "off", Translucency: true})
	v.terminalPrefs.CursorBlink = blink
	session := v.newDisconnectedSession("prod", profile.Endpoint{Name: "Prod", Port: 22}, false, nil)
	reader, writer := io.Pipe()
	tb.Cleanup(func() { v.Close(); writer.Close() })
	live, err := vt.New(terminal.Options{
		Conn: terminalSurfaceTestStream{reader}, Theme: v.sshColors(session), Font: v.sshFont(), NoBlink: !blink,
	}, 120, 40, func() {})
	if err != nil {
		tb.Fatal(err)
	}
	session.terminal = &sshTerminal{view: live}
	session.focusPending = true
	v.tabs.Items = []*workspaceTab{{paneTab: paneTab{Root: &terminalLayout{Session: session}, Focused: session}}}
	const width, height = 1180, 780
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
	}, width, height)
	tt.SetScale(2)
	live.Feed([]byte(strings.Repeat("2026-01-02 15:04:05 INFO worker-04 completed request method=GET path=/assets/index.html status=200 bytes=4018 time=12ms\r\n", 120)))
	tt.Frame()
	tt.Advance(2 * time.Second)
	if _, ok := tt.TextCaret(); !ok {
		tb.Fatal("terminal is not focused")
	}
	return tt
}

func TestLivePaneOverlayAnimation(t *testing.T) {
	tt := liveAnimationPane(t, true)
	before := tt.Image()
	tt.Advance(600 * time.Millisecond)
	off := tt.Image()
	tt.Advance(600 * time.Millisecond)
	if bytes.Equal(before.Pix, off.Pix) || !bytes.Equal(before.Pix, tt.Image().Pix) {
		t.Fatal("the cursor did not disappear and reappear over the same grid")
	}

	tt.Scroll(400, 300, 0, -90)
	shown := tt.Image()
	tt.Advance(1150 * time.Millisecond)
	fading := tt.Image()
	tt.Advance(200 * time.Millisecond)
	hidden := tt.Image()
	if bytes.Equal(shown.Pix, fading.Pix) || bytes.Equal(fading.Pix, hidden.Pix) || bytes.Equal(shown.Pix, hidden.Pix) {
		t.Fatal("scrollbar must show, fade, then disappear")
	}
	for y := range shown.Rect.Dy() {
		start := y * shown.Stride
		end := start + (shown.Rect.Dx()-24)*4
		if !bytes.Equal(shown.Pix[start:end], fading.Pix[start:end]) || !bytes.Equal(shown.Pix[start:end], hidden.Pix[start:end]) {
			t.Fatalf("scrollbar fade changed the terminal outside its strip at y=%d", y)
		}
	}
}

func BenchmarkLivePaneCursorBlink(b *testing.B) {
	tt := liveAnimationPane(b, true)
	b.ReportAllocs()
	for b.Loop() {
		tt.Advance(600 * time.Millisecond)
	}
}

func BenchmarkLivePaneScrollbarFade(b *testing.B) {
	tt := liveAnimationPane(b, false)
	dy := float32(-90)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		tt.Scroll(400, 300, 0, dy)
		dy = -dy
		b.StartTimer()
		tt.Advance(1350 * time.Millisecond)
	}
}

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
