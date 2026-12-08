package sshview

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
)

type terminalSurfaceTestStream struct{ *io.PipeReader }

func (terminalSurfaceTestStream) Write(data []byte) (int, error) { return len(data), nil }

func TestTransparentTerminalBackgroundMatchesHistoryAndLiveGrid(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	for _, test := range []struct {
		theme      *theme.Theme
		background color.NRGBA
	}{
		{theme.Light(), theme.Hex("#14141622")},
		{theme.Dark(), theme.Hex("#f7f7f722")},
	} {
		t.Run(test.theme.Name, func(t *testing.T) {
			theme.Set(test.theme)
			scheme := &termtheme.Scheme{Background: test.background, Foreground: test.theme.Color.Text.Primary}
			backdrop := theme.Hex("#7082ac")
			stable := theme.Composite(scheme.Background, test.theme.Color.Bg.Window)
			env := host.ThemeEnv{Tokens: test.theme, Translucency: true}
			v := New(Deps{ThemeEnv: func() host.ThemeEnv { return env }})
			t.Cleanup(v.Close)
			session := new(remoteSession)
			reader, writer := io.Pipe()
			t.Cleanup(func() { writer.Close() })
			live, err := vt.New(terminal.Options{
				Conn:        terminalSurfaceTestStream{reader},
				Font:        terminal.Font{Family: "monospace", Size: 12},
				Theme:       &terminal.Theme{Background: uikit.Color(scheme.Background), Foreground: uikit.Color(scheme.Foreground)},
				Transparent: true,
			}, 10, 4, func() {})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				live.Close()
				<-live.Done()
			})
			view := ui.NewTester(func(c *ui.Context) {
				c.Root().Background(uikit.Color(backdrop))
				colors := v.terminalViewColors(c, scheme, session, true)
				card := uikit.TerminalPaneCard(c, 8, colors, true)
				if session.terminal != nil {
					card.Children(func() {
						vt.ViewOnBackground(c, live, 0, 0, 4, uikit.Color(colors.ChromeBackground), false).Fill()
					})
				}
			}, 200, 100)
			check := func(label string, want color.NRGBA) {
				t.Helper()
				view.Frame()
				got := color.NRGBA(view.Image().RGBAAt(170, 60))
				// Source-over rounding can differ by one between color math and the renderer.
				closeByte := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 1 }
				if !closeByte(got.R, want.R) || !closeByte(got.G, want.G) || !closeByte(got.B, want.B) || got.A != want.A {
					t.Errorf("%s background = %v, want %v", label, got, want)
				}
			}
			raw := theme.Composite(scheme.Background, backdrop)
			check("saved history", raw)
			history := view.Image().RGBAAt(170, 60)
			session.terminal = &sshTerminal{view: live}
			check("live terminal", raw)
			if got := view.Image().RGBAAt(170, 60); got != history {
				t.Fatalf("live terminal background %v differs from saved history %v", got, history)
			}
			env.ReduceTransparency = true
			check("reduced transparency", stable)
			env.ReduceTransparency = false
			env.Translucency = false
			check("app transparency disabled", stable)
			env.Translucency = true
			live.Feed([]byte(fmt.Sprintf("\x1b]11;#%02x%02x%02x\x07", scheme.Background.R, scheme.Background.G, scheme.Background.B)))
			check("remote RGB matches the translucent scheme", raw)
			live.Feed([]byte("\x1b]11;#296237\x07"))
			check("remote background override", theme.Hex("#296237"))
			live.Feed([]byte("\x1b]111\x07"))
			check("remote background reset", raw)
		})
	}
}

func TestRemoteColorsKeepInactiveTerminalBackground(t *testing.T) {
	scheme, _ := termtheme.Lookup(termtheme.DefaultDark)
	v := newTestView(host.ThemeEnv{Translucency: true})
	t.Cleanup(v.Close)
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	colors := terminal.Theme{Background: uikit.Color(scheme.Background), Foreground: uikit.Color(scheme.Foreground)}
	for i, ink := range scheme.ANSI {
		colors.Palette[i] = uikit.Color(ink)
	}
	live, err := vt.New(terminal.Options{
		Conn:  terminalSurfaceTestStream{reader},
		Font:  terminal.Font{Family: "monospace", Size: 12},
		Theme: &colors,
	}, 10, 4, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		live.Close()
		<-live.Done()
	})
	session := &remoteSession{terminal: &sshTerminal{view: live}}
	view := ui.NewTester(func(c *ui.Context) {
		resolved := v.terminalViewColors(c, scheme, session, true)
		body := ui.Box(c).Fill()
		paneColors := shellPaneColors(body, scheme, resolved, .14, 1)
		if paneColors.Background != paneColors.ChromeBackground {
			t.Fatalf("live grid and bars use different opaque colors: %+v", paneColors)
		}
		background := uikit.Color(paneColors.Background)
		body.Background(background).Children(func() {
			vt.ViewOnBackground(c, live, 0, 0, 4, background, false).Fill()
		})
	}, 200, 100)
	view.Frame()
	inactive := view.Image().RGBAAt(170, 60)
	if inactive == color.RGBA(scheme.Background) {
		t.Fatal("the default palette should have a distinct inactive background")
	}
	for _, test := range []struct {
		name, set, reset string
		ink              color.NRGBA
	}{
		{"foreground", "\x1b]10;#969696\x07", "\x1b]110\x07", scheme.Background},
		{"first 16 colors", "\x1b]4;4;#969696\x07", "\x1b]104;4\x07", scheme.Background},
		{"extended palette", "\x1b]4;200;#969696\x07", "\x1b]104;200\x07", scheme.Background},
		{"background", "\x1b]11;#296237\x07", "\x1b]111\x07", theme.Hex("#296237")},
		{"indexed cell", "\x1b[H\x1b[38;5;197mcolor\x1b[0m", "\x1b[H\x1b[2K", scheme.Background},
		{"truecolor cell", "\x1b[H\x1b[38;2;114;114;114mcolor\x1b[0m", "\x1b[H\x1b[2K", scheme.Background},
		{"faint cell", "\x1b[H\x1b[2mfaint\x1b[0m", "\x1b[H\x1b[2K", scheme.Background},
		{"reverse cell", "\x1b[H\x1b[7mreverse\x1b[0m", "\x1b[H\x1b[2K", scheme.Background},
	} {
		t.Run(test.name, func(t *testing.T) {
			live.Feed([]byte(test.set))
			for _, frame := range []string{"new VT colors", "cached frame"} {
				view.Frame()
				if got := color.NRGBA(view.Image().RGBAAt(170, 60)); got != test.ink {
					t.Errorf("%s: inactive background = %v, want %v", frame, got, test.ink)
				}
			}
			live.Feed([]byte(test.reset))
			view.Frame()
			if got := view.Image().RGBAAt(170, 60); got != inactive {
				t.Errorf("reset inactive background = %v, want %v", got, inactive)
			}
		})
	}
}

func TestLiveTerminalUsesOneFrameForTextAndBackground(t *testing.T) {
	scheme, _ := termtheme.Lookup(termtheme.DefaultLight)
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	ink := uikit.Color(scheme.Foreground)
	live, err := vt.New(terminal.Options{
		Conn: terminalSurfaceTestStream{reader},
		Font: terminal.Font{Family: "monospace", Size: 14},
		Theme: &terminal.Theme{
			Background: uikit.Color(scheme.Background),
			Foreground: ink,
		},
		NoBlink: true,
	}, 20, 4, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { live.Close(); <-live.Done() })
	v := New(Deps{})
	t.Cleanup(v.Close)
	session := &remoteSession{terminal: &sshTerminal{view: live}}
	var betweenBuildAndDraw []byte
	view := ui.NewTester(func(c *ui.Context) {
		colors := v.terminalViewColors(c, scheme, session, false)
		if betweenBuildAndDraw != nil {
			live.Feed(betweenBuildAndDraw)
			betweenBuildAndDraw = nil
			// A drag preview may read the colors during the same build.
			v.terminalPreviewColors(session)
		}
		card := uikit.TerminalPaneCard(c, 0, colors, true)
		card.Children(func() {
			vt.ViewOnBackground(c, live, 0, 0, 4, uikit.Color(colors.ChromeBackground), false).Fill()
		})
	}, 230, 120)

	live.Feed([]byte("first frame"))
	view.Frame()
	before := view.Image()
	betweenBuildAndDraw = []byte("\x1b[?5h\rSECOND")
	view.Frame()
	if !bytes.Equal(before.Pix, view.Image().Pix) {
		t.Fatal("output received after preparing the pane changed the current frame")
	}

	view.Frame()
	after := view.Image()
	if got := color.NRGBA(after.RGBAAt(160, 80)); got != scheme.Foreground {
		t.Fatalf("reverse-screen background = %v, want %v", got, scheme.Foreground)
	}
	if bytes.Equal(before.Pix, after.Pix) {
		t.Fatal("rebuilding the pane did not paint the updated frame")
	}
}

func TestTerminalSurfaceCacheIsInstanceOwned(t *testing.T) {
	v1 := New(Deps{})
	v2 := New(Deps{})
	t.Cleanup(v1.Close)
	t.Cleanup(v2.Close)

	accent := theme.Hex("#ff3b30")
	v1.SetSurfaceSchemes(theme.WithAccent(theme.Light(), accent), theme.WithAccent(theme.Dark(), accent))

	bg := color.NRGBA{R: 20, G: 24, B: 30, A: 255}
	s1 := v1.terminalSurface(bg)
	s2 := v2.terminalSurface(bg)
	if s1.Color.Accent.Default != accent {
		t.Fatalf("v1 surface accent = %v, want %v", s1.Color.Accent.Default, accent)
	}
	if s2.Color.Accent.Default == accent {
		t.Fatalf("updating v1 terminal surfaces leaked into v2: %v", s2.Color.Accent.Default)
	}
}
