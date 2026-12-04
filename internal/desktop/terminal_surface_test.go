package desktop

import (
	"fmt"
	"image/color"
	"io"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/terminalpane"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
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
			stable := theme.Composite(scheme.Background, test.theme.C.Window.Bg)
			a := &app{prefs: appPreferences{Translucency: true}}
			session := new(remoteSession)
			reader, writer := io.Pipe()
			t.Cleanup(func() { writer.Close() })
			live, err := terminalpane.New(terminal.Options{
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
				colors := a.terminalViewColors(c, scheme, session, true)
				card := uikit.TerminalPaneCard(c, 8, colors, true)
				if session.terminal != nil {
					card.Children(func() {
						terminalpane.ViewOnBackground(c, live, 0, 0, 4, uikit.Color(colors.ChromeBackground)).Fill()
					})
				}
			}, 200, 100)
			check := func(label string, want color.NRGBA) {
				t.Helper()
				view.Frame()
				got := color.NRGBA(view.Image().RGBAAt(170, 60))
				// Source-over rounding can differ by one between color math and the renderer.
				close := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 1 }
				if !close(got.R, want.R) || !close(got.G, want.G) || !close(got.B, want.B) || got.A != want.A {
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
			a.reduceTransparency = true
			check("reduced transparency", stable)
			a.reduceTransparency = false
			a.prefs.Translucency = false
			check("app transparency disabled", stable)
			a.prefs.Translucency = true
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
	a := &app{prefs: appPreferences{Translucency: true}}
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	colors := terminal.Theme{Background: uikit.Color(scheme.Background), Foreground: uikit.Color(scheme.Foreground)}
	for i, ink := range scheme.ANSI {
		colors.Palette[i] = uikit.Color(ink)
	}
	live, err := terminalpane.New(terminal.Options{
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
		resolved := a.terminalViewColors(c, scheme, session, true)
		body := ui.Box(c).Fill()
		colors := shellPaneColors(body, scheme, resolved, .14, 1)
		if colors.Background != colors.ChromeBackground {
			t.Fatalf("live grid and bars use different opaque colors: %+v", colors)
		}
		background := uikit.Color(colors.Background)
		body.Background(background).Children(func() {
			terminalpane.ViewOnBackground(c, live, 0, 0, 4, background).Fill()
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
