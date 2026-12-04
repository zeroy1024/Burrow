package desktop

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

func TestSplitPaneKeepsOutputAndStatusReadableWhenUnfocused(t *testing.T) {
	for _, scheme := range []string{termtheme.DefaultLight, termtheme.DefaultDark} {
		for _, mode := range []struct {
			name        string
			translucent bool
		}{
			{name: "glass", translucent: true},
			{name: "solid"},
		} {
			t.Run(scheme+"/"+mode.name, func(t *testing.T) {
				palette, _ := termtheme.Lookup(scheme)
				a := &app{prefs: appPreferences{ReduceMotion: "off", Translucency: mode.translucent}}
				a.terminal.prefs = termtheme.DefaultPrefs()
				left := a.newDisconnectedSession(0, host{name: "Left", port: 22}, false, nil)
				right := a.newDisconnectedSession(1, host{name: "Right", port: 22}, false, nil)
				left.config.SSH.TermScheme = termtheme.Fixed(scheme).String()
				left.output = []terminalLine{{
					{Text: "Review one shell while typing into the other.", Foreground: terminalIndexed(4)},
				}}
				tab := &workspaceTab{paneTab: paneTab{
					Root: &terminalLayout{
						First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
					},
					Focused: left,
				}}
				a.tabs.Items = []*workspaceTab{tab}
				const width, height = 660, 216
				test := ui.NewTester(func(c *ui.Context) {
					a.beginWorkspaceFrame(c)
					ui.Column(c).Fill().Children(func() { a.terminals(c, ui.Point{X: width, Y: height}) })
				}, width, height)
				test.Move(width-4, height/2)
				test.Advance(time.Second)
				focused := test.Image()
				activeBody := assertPaneBackgroundMatchesBars(t, "focused", focused)

				tab.Focused = right
				test.Frame()
				surface := theme.Current()
				test.Advance(surface.C.PaneFocus.Transition / 2)
				midway := assertPaneBackgroundMatchesBars(t, "during focus fade", test.Image())
				test.Advance(time.Second)
				unfocused := test.Image()
				passiveBody := assertPaneBackgroundMatchesBars(t, "unfocused", unfocused)
				if activeBody != palette.Background || termtheme.Luminance(passiveBody) >= termtheme.Luminance(activeBody) {
					t.Fatalf("focus loss did not darken the pane: %v -> %v", activeBody, passiveBody)
				}
				if midway == activeBody || midway == passiveBody {
					t.Fatalf("focus fade skipped the intermediate background: %v -> %v -> %v", activeBody, midway, passiveBody)
				}

				bodyStart := int(surface.C.Pane.HeaderHeight)
				ink := color.RGBA(palette.Color(4))
				ansiUnchanged := false
				for y := bodyStart + 4; y < bodyStart+22; y++ {
					for x := 10; x < width/2-12; x++ {
						if focused.RGBAAt(x, y) == ink && unfocused.RGBAAt(x, y) == ink {
							ansiUnchanged = true
						}
					}
				}
				if !ansiUnchanged || theme.Contrast(palette.Color(4), passiveBody) < 4.5 ||
					theme.Contrast(palette.Foreground, passiveBody) < 4.5 {
					t.Fatalf("focus loss changed readable terminal colors: ANSI=%v, background=%v", ansiUnchanged, passiveBody)
				}
				footerStart := height - int(surface.C.PaneFooter.Height)
				// The pane dimensions at the trailing end are plain text on the pane background.
				footer := image.Rect(width/2-76, footerStart+4, width/2-12, height-4)
				var footerContrast float64
				for y := footer.Min.Y; y < footer.Max.Y; y++ {
					for x := footer.Min.X; x < footer.Max.X; x++ {
						footerContrast = max(footerContrast, theme.Contrast(color.NRGBA(unfocused.RGBAAt(x, y)), passiveBody))
					}
				}
				if footerContrast < 4.5 {
					t.Fatalf("unfocused status text contrast = %.2f, want at least 4.5", footerContrast)
				}
			})
		}
	}
}

func assertPaneBackgroundMatchesBars(t *testing.T, state string, frame *image.RGBA) color.NRGBA {
	t.Helper()
	const blankX = 80
	height := frame.Bounds().Dy()
	header := color.NRGBA(frame.RGBAAt(blankX, 6))
	body := color.NRGBA(frame.RGBAAt(blankX, height/2))
	footer := color.NRGBA(frame.RGBAAt(blankX, height-6))
	if header != body || footer != body {
		t.Fatalf("%s: blank pane background differs across the title, body and status bar: %v, %v, %v",
			state, header, body, footer)
	}
	return body
}

func TestTerminalPaneRelayoutAnimatesSurvivor(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	top := a.newDisconnectedSession(0, host{name: "Shell", port: 22}, false, nil)
	top.config.SSH.TermScheme = termtheme.Fixed(termtheme.DefaultDark).String()
	tab := &workspaceTab{paneTab: workspace.NewTab(top)}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 660, Y: 416}
	var bottom *remoteSession
	var shown, bottomShown ui.Rect
	var split, closeBottom, resizeOnRemoval bool
	tt := ui.NewTester(func(c *ui.Context) {
		if split {
			split = false
			a.splitSession(top, true)
			bottom = tab.Root.Sessions()[1]
			workspace.Y -= 16
		}
		if closeBottom {
			closeBottom = false
			a.closePane(tab, tab.Focused)
		}
		a.updatePaneClosures(c)
		if resizeOnRemoval && tab.Root.Count() == 1 {
			resizeOnRemoval = false
			workspace.Y += 16
		}
		a.beginWorkspaceFrame(c)
		c.Root().Background(ui.RGB(210, 212, 216))
		root := ui.Column(c).Fill()
		root.Children(func() { a.terminals(c, workspace) })
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			shown = top.frame.Bounds(c)
			if bottom != nil {
				bottomShown = bottom.frame.Bounds(c)
			}
		})
	}, 660, 416)
	// Sample geometry in DIPs without rasterizing a full-size image under -race.
	const scale = .5
	tt.SetScale(scale)
	tt.Advance(32 * time.Millisecond)
	full := shown
	split = true
	tt.Frame()
	if tab.Root.Count() != 2 || shown != full {
		t.Fatalf("split started at %v with %d panes, want the visible geometry %v", shown, tab.Root.Count(), full)
	}
	half := (workspace.Y - theme.Current().C.Pane.Gap) / 2
	tt.Advance(80 * time.Millisecond)
	if shown.Y != full.Y || shown.H <= half || shown.H >= full.H {
		t.Fatalf("existing pane did not retract through an intermediate frame: %v", shown)
	}
	if bottomShown.H != 0 || tab.Focused != top {
		t.Fatalf("new pane was visible or focused during retraction: %v, focused pane %d", bottomShown, tab.Focused.id)
	}
	const sampleX, sampleY = int(530 * scale), int(364 * scale)
	empty := tt.Image().RGBAAt(sampleX, sampleY)
	for i := 0; i < 36 && bottomShown.H == 0; i++ {
		tt.Advance(16 * time.Millisecond)
	}
	if shown.H != half || bottomShown.H != half || tab.Focused != bottom {
		t.Fatalf("reveal must start after the layout settles: top=%v bottom=%v focus=%d", shown, bottomShown, tab.Focused.id)
	}
	tt.Advance(48 * time.Millisecond)
	fading := tt.Image().RGBAAt(sampleX, sampleY)
	tt.Advance(240 * time.Millisecond)
	opaque := tt.Image().RGBAAt(sampleX, sampleY)
	if fading == empty || fading == opaque {
		t.Fatalf("new pane skipped its opacity transition: empty=%v fade=%v solid=%v", empty, fading, opaque)
	}

	closeBottom, resizeOnRemoval = true, true
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	if tab.Root.Count() != 2 || shown.H != half {
		t.Fatalf("survivor moved while the closed pane was fading: %v", shown)
	}
	tt.Advance(144 * time.Millisecond)
	if tab.Root.Count() != 1 || shown.Y != full.Y || shown.H <= half || shown.H >= full.H {
		t.Fatalf("survivor did not expand through an intermediate frame: %v", shown)
	}
	tt.Advance(560 * time.Millisecond)
	if shown != full {
		t.Fatalf("survivor settled at %v, want %v", shown, full)
	}
}

func TestTerminalPaneDropKeepsTargetFarEdgeAnchored(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	top := a.newDisconnectedSession(0, host{name: "Top", port: 22}, false, nil)
	middle := a.newDisconnectedSession(1, host{name: "Middle", port: 22}, false, nil)
	bottom := a.newDisconnectedSession(2, host{name: "Bottom", port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{
			First: &terminalLayout{Session: top}, Second: &terminalLayout{Session: middle}, Stacked: true, Ratio: .5,
		},
		Second: &terminalLayout{Session: bottom}, Stacked: true, Ratio: 2.0 / 3,
	}, Focused: middle}}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 660, Y: 600}
	var targetBounds, movedBounds ui.Rect
	var drop bool
	tt := ui.NewTester(func(c *ui.Context) {
		if drop {
			drop = false
			source := paneTransfer{session: middle, tab: tab}
			plan, ok := a.planPaneDrop(c, top, source, dropLeft)
			if !ok || plan.zone != dropLeft {
				t.Fatal("left edge drop did not create the requested split")
			}
			a.dockSession(tab, top, source, plan)
		}
		a.beginWorkspaceFrame(c)
		root := ui.Column(c).Fill()
		root.Children(func() { a.terminals(c, workspace) })
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			targetBounds, movedBounds = top.frame.Bounds(c), middle.frame.Bounds(c)
		})
	}, 660, 600)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	start := targetBounds
	drop = true
	tt.Frame()
	if targetBounds != start || movedBounds.W != 0 {
		t.Fatalf("drop jumped before retraction: target=%v moved=%v start=%v", targetBounds, movedBounds, start)
	}
	for range 5 {
		tt.Advance(16 * time.Millisecond)
		if math.Abs(float64(targetBounds.X+targetBounds.W-(start.X+start.W))) > .1 || movedBounds.W != 0 {
			t.Fatalf("target lost its right anchor or revealed the moved pane early: target=%v moved=%v", targetBounds, movedBounds)
		}
	}
	if targetBounds.X <= start.X || targetBounds.W >= start.W || tab.Focused != top {
		t.Fatalf("target did not retract in place with focus: %v", targetBounds)
	}
	tt.Advance(650 * time.Millisecond)
	if gap := targetBounds.X - (movedBounds.X + movedBounds.W); gap != theme.Current().C.Pane.Gap || tab.Focused != middle {
		t.Fatalf("drop did not settle in the left slot: target=%v moved=%v", targetBounds, movedBounds)
	}
}
