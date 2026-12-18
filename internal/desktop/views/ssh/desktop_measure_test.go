//go:build desktopintegration && (darwin || linux)

package sshview

import (
	"context"
	"image"
	"image/color"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/test/fixtures/desktop"
)

var remoteSizes = []image.Point{image.Pt(1920, 1080), image.Pt(2560, 1440), image.Pt(3840, 2160)}

func usage(t *testing.T) (int64, int64) {
	t.Helper()
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		t.Fatal(err)
	}
	rss := int64(u.Maxrss)
	if runtime.GOOS == "linux" {
		rss *= 1024
	}
	return u.Utime.Nano() + u.Stime.Nano(), rss
}

// Use a fixed number of verified samples. RSS is the process high water mark,
// including worker goroutines, native allocations and prior cases in the process.
func measure(t *testing.T, name string, n int, update func(int)) {
	t.Helper()
	for i := 0; i < 4; i++ {
		update(i)
	}
	runtime.GC()
	samples := make([]time.Duration, n)
	cpu, _ := usage(t)
	started := time.Now()
	for i := range n {
		start := time.Now()
		update(i)
		samples[i] = time.Since(start)
	}
	wall := time.Since(started)
	end, rss := usage(t)
	slices.Sort(samples)
	t.Logf("%s n=%d p50_ms=%.2f p95_ms=%.2f max_ms=%.2f cpu_pct=%.1f peak_rss_mib=%.1f", name, n,
		float64(samples[n/2])/1e6, float64(samples[(n*95+99)/100-1])/1e6, float64(samples[n-1])/1e6,
		float64(end-cpu)*100/float64(wall), float64(rss)/(1<<20))
}

// Send a real click. The remote X11 peer changes its window color. Stop the
// timer when the changed pixels are available to the UI, before GPU upload.
func TestRemoteInputLatency(t *testing.T) {
	for _, backend := range []string{"tiger", "xrdp"} {
		t.Run(backend, func(t *testing.T) {
			f, ep := fixtureEndpoint(t, backend, 0)
			a := app.New(app.Capabilities{DataDir: t.TempDir()}, app.DesktopProfile())
			defer a.Close()
			if err := a.Boot(t.Context()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 140*time.Second)
			defer cancel()
			wake := make(chan struct{}, 1)
			s, err := a.OpenDesktop(ctx, app.DesktopOptions{Endpoint: ep, Password: f.Password, Notify: func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { s.Close(); s.Wait() }()
			var size image.Point
			var sample color.RGBA
			wait := func(dim image.Point, want byte) {
				t.Helper()
				timer := time.NewTimer(12 * time.Second)
				defer timer.Stop()
				for {
					select {
					case <-wake:
						s.Display().Present(func(img *image.RGBA) { size = img.Rect.Size(); sample = img.RGBAAt(10, 10) })
						if size == dim && (want == 0 || want == 1 && sample.G > 240 && sample.B < 15 || want == 2 && sample.B > 240 && sample.G < 15) {
							return
						}
					case <-s.Done():
						t.Fatal("disconnected", s.Wait())
					case <-timer.C:
						t.Fatal("missing reply", dim, want, size, sample)
					}
				}
			}
			wait(image.Pt(1024, 768), 0)
			disp := "DISPLAY=:1"
			if backend == "xrdp" {
				disp = "DISPLAY=:10"
			}
			desktop.Docker(t, "exec", "-u", "desktop", "-e", disp, f.ID, "sh", "-c", `for i in $(seq 1 100);do if xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null|grep -q 'window id';then exit 0;fi;sleep .1;done;exit 1`)
			desktop.Docker(t, "exec", "-d", "-u", "desktop", "-e", disp, f.ID, "python3", "/usr/local/bin/paint.py")
			wait(image.Pt(1024, 768), 1)
			for _, dim := range remoteSizes {
				if !s.Send(remote.Input{Kind: remote.Resize, X: dim.X, Y: dim.Y}) {
					t.Fatal("resize refused")
				}
				wait(dim, 1)
				measure(t, backend+dim.String(), 40, func(i int) {
					for _, button := range []byte{1, 0} {
						if !s.Send(remote.Input{Kind: remote.Pointer, X: 70, Y: 70, Buttons: button}) {
							t.Fatal("input refused")
						}
					}
					wait(dim, byte(2-i%2))
				})
			}
		})
	}
}

// Headless MyGo uses a software surface. These measurements include app
// composition and painting, with no network, GPU presentation or vsync wait.
func TestRemoteFrameCost(t *testing.T) {
	t.Run("ssh", func(t *testing.T) {
		v := newTestView(host.ThemeEnv{ReduceMotion: "off", Translucency: true})
		s := v.newDisconnectedSession("lab", profile.Endpoint{Name: "Lab", Port: 22}, false, nil)
		reader, writer := io.Pipe()
		t.Cleanup(func() { v.Close(); writer.Close() })
		live, err := vt.New(terminal.Options{Conn: terminalSurfaceTestStream{reader}, Theme: v.sshColors(s), Font: v.sshFont(), NoBlink: true}, 120, 40, func() {})
		if err != nil {
			t.Fatal(err)
		}
		s.terminal = &sshTerminal{view: live}
		s.focusPending = true
		v.tabs.Items = []*workspaceTab{{paneTab: paneTab{Root: &terminalLayout{Session: s}, Focused: s}}}
		tt := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			v.beginWorkspaceFrame(c)
			ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: 1180, Y: 780}) })
		}, 1180, 780)
		tt.SetScale(2)
		const line = "worker-04 completed request method=GET path=/assets/index.html status=200 bytes=4018 time=12ms\r\n"
		live.Feed([]byte(strings.Repeat(line, 120)))
		tt.Frame()
		tt.Advance(time.Second)
		measure(t, "ssh-line", 40, func(i int) {
			live.Feed([]byte(strconv.Itoa(i) + " " + line))
			tt.Advance(time.Second / 60)
			tt.Frame()
		})
	})
	for _, dim := range remoteSizes {
		t.Run(dim.String(), func(t *testing.T) {
			v, _, s, _ := desktopTestView(t)
			d := s.desktop.session.Display()
			src := image.NewRGBA(image.Rectangle{Max: dim})
			for i := 3; i < len(src.Pix); i += 4 {
				src.Pix[i] = 255
			}
			d.Publish(src, src.Rect)
			tt := ui.NewTester(func(c *ui.Context) {
				uikit.Install(c)
				v.beginWorkspaceFrame(c)
				ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: 1180, Y: 780}) })
			}, 1180, 780)
			tt.SetScale(2)
			tt.Frame()
			tt.Advance(time.Second)
			for _, update := range []image.Rectangle{image.Rect(0, 0, 128, 128), src.Rect} {
				measure(t, "surface"+dim.String()+" damage="+update.Size().String(), 40, func(i int) {
					src.Pix[0] = byte(1 + i)
					d.Publish(src, update)
					tt.Advance(time.Second / 60)
					tt.Frame()
					if d.Pending() || s.desktop.size != dim {
						t.Fatal("frame not presented", s.desktop.size)
					}
				})
			}
		})
	}
}
