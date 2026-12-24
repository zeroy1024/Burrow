package sshview

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

func newTestView(env host.ThemeEnv) *View {
	return New(Deps{
		ThemeEnv: func() host.ThemeEnv { return env },
	})
}

func TestSessionCardOnlyReplacesDefaultBackground(t *testing.T) {
	base := theme.Light()
	v := New(Deps{ThemeEnv: func() host.ThemeEnv { return host.ThemeEnv{Tokens: base} }})
	t.Cleanup(v.Close)
	session := v.newDisconnectedSession("ssh", profile.Endpoint{Name: "Shell", Port: 22}, false, nil)
	for _, name := range termtheme.Names() {
		scheme, _ := termtheme.Lookup(name)
		session.endpoint.SSH.TermScheme = termtheme.Fixed(name).String()
		for _, dark := range []bool{false, true} {
			base = theme.ForAppearance(dark)
			for _, source := range []termtheme.BackgroundSource{termtheme.BackgroundCard, termtheme.BackgroundScheme} {
				v.terminalPrefs.Background = source
				want := scheme.PaletteKey()
				want.Background = termtheme.TerminalBackground(scheme, base.Color.Surface.Terminal, source)
				live, history := v.sshColors(session), v.sessionScheme(session)
				if history.PaletteKey() != want || live.Foreground != uikit.Color(want.Foreground) ||
					live.Background != uikit.Color(want.Background) || live.Cursor != uikit.Color(want.Cursor) ||
					live.CursorText != uikit.Color(want.CursorText) || live.Selection != uikit.Color(want.SelectionBg) ||
					live.SelectionText != uikit.Color(want.SelectionFg) {
					t.Fatalf("%s on %s (%s): live grid or history altered the palette", name, base.Name, source)
				}
				for i, ink := range want.ANSI {
					if live.Palette[i] != uikit.Color(ink) {
						t.Fatalf("%s on %s (%s): changed ANSI %d", name, base.Name, source, i)
					}
				}
			}
		}
	}
}

func TestSplitPaneLoginUsesSpaceUpToActions(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "on"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Host: "metrics.production.example.com", User: "operator", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{
		Root: &terminalLayout{
			First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
		},
		Focused: left,
	}}
	v.tabs.Items = []*workspaceTab{tab}
	const width, height = 660, 216
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
	}, width, height)
	tt.Advance(time.Second)
	login, found := tt.Find(left.loginLabel())
	split, shown := tt.Find(locales.T("messageSplit") + left.endpoint.Name)
	if !found || !shown || login.W <= 0 || split.X-login.X-login.W != theme.Current().Space.SM {
		t.Fatalf("expected one gap between login %v and split action %v", login, split)
	}
}

func TestSplitPanePreservesTerminalInksAndStatusContrastWhenUnfocused(t *testing.T) {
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
				v := newTestView(host.ThemeEnv{ReduceMotion: "off", Translucency: mode.translucent})
				t.Cleanup(v.Close)
				left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
				right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
				left.endpoint.SSH.TermScheme = termtheme.Fixed(scheme).String()
				left.output = []vt.TextLine{{
					{Text: "Review one shell", Foreground: vt.IndexedColor(4)}, {Text: " while typing into the other."},
				}}
				tab := &workspaceTab{paneTab: paneTab{
					Root: &terminalLayout{
						First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
					},
					Focused: left,
				}}
				v.tabs.Items = []*workspaceTab{tab}
				const width, height = 660, 216
				test := ui.NewTester(func(c *ui.Context) {
					v.beginWorkspaceFrame(c)
					ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
				}, width, height)
				test.Move(width-4, height/2)
				test.Advance(time.Second)
				focused := test.Image()
				activeBody := assertPaneBackgroundMatchesBars(t, "focused", focused)

				tab.Focused = right
				test.Frame()
				surface := theme.Current()
				test.Advance(surface.Motion.Duration.Focus / 2)
				midway := assertPaneBackgroundMatchesBars(t, "during focus change", test.Image())
				test.Advance(time.Second)
				unfocused := test.Image()
				passiveBody := assertPaneBackgroundMatchesBars(t, "unfocused", unfocused)
				if activeBody != palette.Background || midway != activeBody || passiveBody != activeBody {
					t.Fatalf("focus changed the terminal background: %v -> %v -> %v, want %v", activeBody, midway, passiveBody, palette.Background)
				}

				bodyStart := int(surface.Size.PaneHeader)
				// Both inks come from the scheme, even if it deliberately uses a low-contrast color.
				for _, ink := range []color.RGBA{color.RGBA(palette.Color(4)), color.RGBA(palette.Foreground)} {
					unchanged := false
					for y := bodyStart + 4; y < bodyStart+22 && !unchanged; y++ {
						for x := 10; x < width/2-12; x++ {
							if focused.RGBAAt(x, y) == ink && unfocused.RGBAAt(x, y) == ink {
								unchanged = true
								break
							}
						}
					}
					if !unchanged {
						t.Fatalf("terminal ink %v missing after focus change", ink)
					}
				}
				footerStart := height - int(surface.Size.PaneStatusBar)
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
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	top := v.newDisconnectedSession("shell", profile.Endpoint{Name: "Shell", Port: 22}, false, nil)
	top.endpoint.SSH.TermScheme = termtheme.Fixed(termtheme.DefaultDark).String()
	tab := &workspaceTab{paneTab: workspace.NewTab(top)}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 660, Y: 416}
	var bottom *remoteSession
	var shown, bottomShown ui.Rect
	var split, closeBottom, resizeOnRemoval bool
	tt := ui.NewTester(func(c *ui.Context) {
		if split {
			split = false
			v.splitSession(top, true)
			bottom = tab.Root.Sessions()[1]
			workspaceSize.Y -= 16
		}
		if closeBottom {
			closeBottom = false
			v.closePane(tab, tab.Focused)
		}
		v.updatePaneClosures(c)
		if resizeOnRemoval && tab.Root.Count() == 1 {
			resizeOnRemoval = false
			workspaceSize.Y += 16
		}
		v.beginWorkspaceFrame(c)
		c.Root().Background(ui.RGB(210, 212, 216))
		root := ui.Column(c).Fill()
		root.Children(func() { v.terminals(c, workspaceSize) })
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
	half := (workspaceSize.Y - 8) / 2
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
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	top := v.newDisconnectedSession("top", profile.Endpoint{Name: "Top", Port: 22}, false, nil)
	middle := v.newDisconnectedSession("middle", profile.Endpoint{Name: "Middle", Port: 22}, false, nil)
	bottom := v.newDisconnectedSession("bottom", profile.Endpoint{Name: "Bottom", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{
			First: &terminalLayout{Session: top}, Second: &terminalLayout{Session: middle}, Stacked: true, Ratio: .5,
		},
		Second: &terminalLayout{Session: bottom}, Stacked: true, Ratio: 2.0 / 3,
	}, Focused: middle}}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 660, Y: 600}
	var targetBounds, movedBounds ui.Rect
	var drop bool
	tt := ui.NewTester(func(c *ui.Context) {
		if drop {
			drop = false
			source := paneTransfer{session: middle, tab: tab}
			plan, ok := v.planPaneDrop(c, top, source, dropLeft)
			if !ok || plan.zone != dropLeft {
				t.Fatal("left edge drop did not create the requested split")
			}
			v.dockSession(tab, top, source, plan)
		}
		v.beginWorkspaceFrame(c)
		root := ui.Column(c).Fill()
		root.Children(func() { v.terminals(c, workspaceSize) })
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
	if gap := targetBounds.X - (movedBounds.X + movedBounds.W); gap != 8 || tab.Focused != middle {
		t.Fatalf("drop did not settle in the left slot: target=%v moved=%v", targetBounds, movedBounds)
	}
}

func TestTerminalPaneSwapAnimatesTargetAndLandsGhost(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .38,
	}, Focused: left}}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 760, Y: 400}
	var leftBounds, rightBounds ui.Rect
	var startSwap bool
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		if startSwap {
			startSwap = false
			area := v.workArea.Bounds(c)
			v.drag = &paneDragState{
				kind: dragPane, phase: dragActive, session: left, originTab: tab,
				origin: leftBounds, paneRect: ui.Rect{X: 420, Y: 120, W: 220, H: 140},
				viewport: terminalDragViewportFor(tab, left, v.tokens()),
			}
			source := paneTransfer{session: left, tab: tab}
			plan, ok := v.planPaneDrop(c, right, source, dropCenter)
			if !ok || plan.zone != dropCenter {
				t.Fatal("center drop did not plan a swap")
			}
			v.dockSession(tab, right, source, plan, area)
		}
		root := ui.Column(c).Fill()
		root.Children(func() {
			v.terminals(c, workspaceSize)
			v.dragPreview(c)
		})
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			leftBounds, rightBounds = left.frame.Bounds(c), right.frame.Bounds(c)
		})
	}, 760, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	leftStart, rightStart := leftBounds, rightBounds

	startSwap = true
	tt.Frame()
	if v.drag == nil || v.drag.phase != dragPaneLanding {
		t.Fatalf("swap did not start ghost landing phase: drag=%+v", v.drag)
	}
	if left.revealing {
		t.Fatal("swap should not combine blur paneReveal with relayout opacity fade")
	}

	tt.Advance(80 * time.Millisecond)
	if rightBounds.X >= rightStart.X || rightBounds.X <= leftStart.X {
		t.Fatalf("swapped target did not glide through an intermediate frame: start=%v got=%v dest=%v",
			rightStart, rightBounds, leftStart)
	}
	if right.contentWidth != rightStart.W {
		t.Fatalf("unequal-width swapped target reflowed mid-flight: contentWidth=%g, want %g", right.contentWidth, rightStart.W)
	}
	if leftBounds.W != 0 {
		t.Fatalf("dragged pane appeared before swapped target cleared its slot: left=%v", leftBounds)
	}

	tt.Advance(700 * time.Millisecond)
	if math.Abs(float64(rightBounds.X-leftStart.X)) > .5 || math.Abs(float64(leftBounds.X-rightStart.X)) > .5 {
		t.Fatalf("swap did not settle into exchanged slots: left=%v right=%v", leftBounds, rightBounds)
	}
	if tab.Focused != left || v.drag != nil {
		t.Fatalf("swap did not settle focus and drag state: focused=%d drag=%+v", tab.Focused.id, v.drag)
	}
}

func TestTerminalPaneCancelReturnKeepsOriginLiftedAndIgnoresStaleTabHover(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 660, Y: 400}
	var triggerCancel bool
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		root := ui.Column(c).Fill()
		root.Children(func() {
			v.terminals(c, workspaceSize)
			if triggerCancel {
				triggerCancel = false
				v.drag = &paneDragState{
					kind: dragPane, phase: dragActive, session: left, originTab: tab,
					origin:   left.frame.Bounds(c),
					paneRect: ui.Rect{X: 380, Y: 180, W: 220, H: 140},
					tabRect:  ui.Rect{X: 120, Y: 8, W: 140, H: 28},
					overTabs: true,
					viewport: terminalDragViewportFor(tab, left, v.tokens()),
				}
				v.finishWorkspaceDrag(c)
			}
			v.dragPreview(c)
		})
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)

	triggerCancel = true
	tt.Frame()
	if v.drag == nil || v.drag.phase != dragReturning {
		t.Fatalf("cancel did not enter dragReturning: %+v", v.drag)
	}
	if v.drag.overTabs {
		t.Fatal("cancel left stale overTabs=true, which would steer return ghost into tab strip")
	}
	if !v.lifted(left) {
		t.Fatal("origin pane flashed back immediately instead of staying lifted during return flight")
	}

	tt.Advance(80 * time.Millisecond)
	if v.drag == nil || v.drag.phase != dragReturning || !v.lifted(left) {
		t.Fatalf("return flight ended prematurely: drag=%+v lifted=%v", v.drag, v.lifted(left))
	}

	tt.Advance(800 * time.Millisecond)
	if v.drag != nil || v.lifted(left) {
		t.Fatalf("return flight did not settle: drag=%+v lifted=%v", v.drag, v.lifted(left))
	}
}

func TestTerminalPaneDropRejectsNoOpAndKeepsPreviewInsideTarget(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	first := v.newDisconnectedSession("first", profile.Endpoint{Name: "First", Port: 22}, false, nil)
	second := v.newDisconnectedSession("second", profile.Endpoint{Name: "Second", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: first}, Second: &terminalLayout{Session: second}, Ratio: .5,
	}, Focused: first}}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 660, Y: 400}
	var noopValid bool
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { v.terminals(c, workspaceSize) })
		_, noopValid = v.planPaneDrop(c, second, paneTransfer{session: first, tab: tab}, dropLeft)
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	if noopValid {
		t.Fatal("dropping left pane onto right pane's left edge in an equal 2-pane split should be rejected as a no-op")
	}
}

func TestDockPreviewHoldsAcrossDividerGap(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 660, Y: 400}
	v.drag = &paneDragState{kind: dragPane, phase: dragActive, session: left, originTab: tab}
	preview := ui.Rect{X: 340, Y: 4, W: 316, H: 392}
	showPreview := true
	v.pointer = ui.Point{X: 330, Y: 200}
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		if showPreview {
			p := preview
			v.dockPreview = &p
		}
		ui.Column(c).Fill().Children(func() { v.terminals(c, workspaceSize) })
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	if v.dockPreviewHeld != preview {
		t.Fatalf("dockPreviewHeld = %v, want %v", v.dockPreviewHeld, preview)
	}

	// Simulate pointer crossing the 8px divider gap for 32ms (< 80ms hold).
	showPreview = false
	tt.Frame()
	tt.Advance(32 * time.Millisecond)
	if v.dockPreviewHeld != preview {
		t.Fatalf("dock preview dropped immediately while crossing divider gap: held=%v", v.dockPreviewHeld)
	}

	// Staying in the gap past the hold window clears the held preview.
	tt.Advance(100 * time.Millisecond)
	if v.dockPreviewHeld.W != 0 {
		t.Fatalf("dock preview did not clear after lingering in gap: held=%v", v.dockPreviewHeld)
	}
}

func TestDragSinglePaneTabIntoAnotherTabLandsWithoutPanic(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	destSession := v.newDisconnectedSession("dest", profile.Endpoint{Name: "Dest", Port: 22}, false, nil)
	srcSession := v.newDisconnectedSession("source", profile.Endpoint{Name: "Source", Port: 22}, false, nil)
	destTab := &workspaceTab{id: 1, paneTab: workspace.NewTab(destSession)}
	srcTab := &workspaceTab{id: 2, paneTab: workspace.NewTab(srcSession)}
	v.tabs.Items = []*workspaceTab{destTab, srcTab}
	v.tabs.Active = 0
	workspaceSize := ui.Point{X: 660, Y: 400}
	var dockFromTab bool
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		if dockFromTab {
			dockFromTab = false
			area := v.workArea.Bounds(c)
			v.drag = &paneDragState{
				kind: dragTab, phase: dragActive, session: srcSession, originTab: srcTab,
				detached: true,
				paneRect: ui.Rect{X: 400, Y: 140, W: 220, H: 140},
				tabRect:  ui.Rect{X: 200, Y: 8, W: 140, H: 28},
			}
			source := paneTransfer{tab: srcTab, session: srcSession, fromTab: true}
			plan, ok := v.planPaneDrop(c, destSession, source, dropRight)
			if !ok {
				t.Fatal("dragging a single-pane tab onto another tab's right edge should be valid")
			}
			v.dockSession(destTab, destSession, source, plan, area)
		}
		ui.Column(c).Fill().Children(func() {
			v.terminals(c, workspaceSize)
			v.dragPreview(c)
		})
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)

	dockFromTab = true
	tt.Frame()
	if srcTab.Root != nil {
		t.Fatal("source single-pane tab should have had its sole session removed")
	}
	if v.drag == nil || v.drag.phase != dragPaneLanding {
		t.Fatalf("expected dragPaneLanding after cross-tab dock, got %+v", v.drag)
	}
	tt.Advance(80 * time.Millisecond)
	tt.Advance(700 * time.Millisecond)
	if destTab.Root.Count() != 2 || v.drag != nil {
		t.Fatalf("cross-tab dock did not settle cleanly: count=%d drag=%+v", destTab.Root.Count(), v.drag)
	}
}

func TestPaneDragShowsDashedTabDropSlot(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "on"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	v.nextTab = 1
	v.tabs.Items = []*workspaceTab{{id: 1, paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}}
	const width = 760
	height := v.tokens().Size.TabStripHeight
	var firstTab ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		x, y, _ := c.Root().PointerPosition()
		v.BeginFrame(c, ui.Point{X: x, Y: y}, true)
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).FillWidth().Height(height).Children(func() { v.RenderTabs(c) })
			v.terminals(c, ui.Point{X: width, Y: 320})
		})
		v.RenderDragOverlay(c)
		c.Root().DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			firstTab = v.tabs.Items[0].frame.Bounds(c)
		})
	}, width, int(height)+320)
	tt.Advance(time.Second)
	slotTop := int((height - v.tokens().Size.Control) / 2)
	slotBottom := slotTop + int(v.tokens().Size.Control)
	hasAccentInRect := func(rect ui.Rect) bool {
		img := tt.Image()
		x0, y0 := max(0, int(rect.X)), max(0, int(rect.Y))
		x1, y1 := min(img.Bounds().Dx(), int(rect.X+rect.W)), min(img.Bounds().Dy(), int(rect.Y+rect.H))
		accentPixels := 0
		for y := y0; y < y1; y++ {
			// Sample the top/bottom border bands of the tab slot and outer strip
			// edges, skipping the central text band where Windows ClearType
			// subpixel antialiasing produces blue fringes on dark glyphs.
			if y >= slotTop+3 && y < slotBottom-2 {
				continue
			}
			for x := x0; x < x1; x++ {
				px := img.RGBAAt(x, y)
				if int(px.B)-int(px.R) > 80 {
					accentPixels++
				}
			}
		}
		return accentPixels >= 16
	}
	checkSlot := func(rect ui.Rect, want bool) {
		t.Helper()
		if got := hasAccentInRect(rect); got != want {
			t.Fatalf("dashed tab slot in %+v: got accent=%t, want %t", rect, got, want)
		}
	}
	dragToStrip := func(label string) {
		t.Helper()
		handle, ok := tt.Find(locales.T(label) + left.endpoint.Name)
		if !ok {
			t.Fatalf("missing drag handle %s", label)
		}
		tt.Press(handle.X+handle.W/2, handle.Y+handle.H/2)
		tt.Move(width/2, height/2)
	}
	fullStrip := ui.Rect{X: 0, Y: 0, W: width, H: height}
	checkSlot(fullStrip, false)
	restingX := firstTab.X
	dragToStrip("messageDragPane")
	slotRect := v.drag.tabRect
	if slotRect.W <= 0 || slotRect.H <= 0 {
		t.Fatalf("expected non-empty insertion slot rect, got %+v", slotRect)
	}
	checkSlot(slotRect, true)
	// Strip outer border must no longer highlight the far right edge outside the slot.
	checkSlot(ui.Rect{X: width - 40, Y: 0, W: 40, H: height}, false)
	if firstTab.X != restingX || firstTab.X != firstTab.Y || firstTab.X != height-firstTab.Y-firstTab.H {
		t.Fatalf("uneven tab clearance or shift on drag: tab=%v restingX=%v height=%v", firstTab, restingX, height)
	}
	tt.Key(0, ui.KeyEscape)
	checkSlot(slotRect, false)
	tt.Release(width/2, height/2)
	tt.Advance(time.Second)
	dragToStrip("messageDragPane")
	slotRect = v.drag.tabRect
	checkSlot(slotRect, true)
	tt.Move(width/2, height+80)
	checkSlot(slotRect, false)
	tt.Move(width/2, height/2)
	checkSlot(slotRect, true)
	tt.Release(width/2, height/2)
	tt.Advance(time.Second)
	checkSlot(fullStrip, false)
	if v.TabCount() != 2 || v.currentTab().Focused != left {
		t.Fatal("dropping on the dashed tab slot did not detach the pane")
	}
	tt.Advance(time.Second)
	dragToStrip("messageDragTab")
	if v.drag == nil || v.drag.kind != dragTab {
		t.Fatal("expected tab reorder")
	}
	// Reordering a tab inside the strip also renders a dashed placeholder at its slot.
	checkSlot(fullStrip, true)
	tt.Release(width/2, height/2)
	tt.Advance(time.Second)
	checkSlot(fullStrip, false)
}

func TestGroupedTabCannotBeDraggedFromTabStrip(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	other := v.newDisconnectedSession("other", profile.Endpoint{Name: "Other", Port: 22}, false, nil)
	grouped := &workspaceTab{id: 1, paneTab: paneTab{
		Root: &terminalLayout{
			First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
		},
		Focused: left,
	}}
	single := &workspaceTab{id: 2, paneTab: workspace.NewTab(other)}
	v.tabs.Items = []*workspaceTab{grouped, single}
	v.tabs.Active = 1
	workspaceSize := ui.Point{X: 660, Y: 400}
	var allowed bool
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { v.terminals(c, workspaceSize) })
		_, allowed = v.planPaneDrop(c, other, paneTransfer{tab: grouped, session: left, fromTab: true}, dropRight)
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	if allowed {
		t.Fatal("a grouped multi-pane tab should not be allowed to dock via fromTab transfer")
	}
}

func TestOverflowTabStripClipsDashedSlotBeforeAddButton(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "on"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "split-left-node", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "split-right-node", Port: 22}, false, nil)
	v.tabs.Items = []*workspaceTab{{id: 1, paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}}
	for i := 2; i <= 8; i++ {
		s := v.newDisconnectedSession("extra", profile.Endpoint{Name: "production-server-node-" + string(rune('0'+i)), Port: 22}, false, nil)
		v.tabs.Items = append(v.tabs.Items, &workspaceTab{id: i, paneTab: workspace.NewTab(s)})
	}
	v.nextTab = 9
	const width = 460
	height := v.tokens().Size.TabStripHeight
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		x, y, _ := c.Root().PointerPosition()
		v.BeginFrame(c, ui.Point{X: x, Y: y}, true)
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).FillWidth().Height(height).Children(func() { v.RenderTabs(c) })
			v.terminals(c, ui.Point{X: width, Y: 280})
		})
		v.RenderDragOverlay(c)
	}, width, int(height)+280)
	tt.Advance(time.Second)
	if v.tabScroll.MaxX <= 0 {
		t.Fatalf("expected overflowing tab strip, got MaxX=%v", v.tabScroll.MaxX)
	}
	addRect, ok := tt.Find(locales.T("messageNewSession"))
	if !ok {
		t.Fatal("missing tab strip add button")
	}
	// Scroll to the tail of the overflowing tab strip so the final tab sits right
	// beside the + button, then drag a split pane into the right-most visible
	// insertion slot so the dashed slot reaches the scroller/add boundary.
	v.tabScroll.X = v.tabScroll.MaxX
	tt.Frame()
	lastTab, ok := tt.Find(locales.T("messageDragTab") + "production-server-node-8")
	if !ok {
		t.Fatal("missing final tab drag handle")
	}
	handle, ok := tt.Find(locales.T("messageDragPane") + left.endpoint.Name)
	if !ok {
		t.Fatal("missing pane drag handle")
	}
	tt.Press(handle.X+handle.W/2, handle.Y+handle.H/2)
	// Hover the left half of the final tab so the new slot opens right before it
	// (partially overlapping the right edge beside +), then also hover past its
	// trailing edge. Neither position may bleed accent pixels onto +.
	tt.Move(lastTab.X+8, height/2)
	tt.Frame()

	img := tt.Image()
	slotTop := int((height - v.tokens().Size.Control) / 2)
	slotBottom := slotTop + int(v.tokens().Size.Control)
	accentIn := func(rect ui.Rect, borderOnly bool) int {
		x0, y0 := max(0, int(rect.X)), max(0, int(rect.Y))
		x1, y1 := min(img.Bounds().Dx(), int(rect.X+rect.W)), min(img.Bounds().Dy(), int(rect.Y+rect.H))
		n := 0
		for y := y0; y < y1; y++ {
			if borderOnly && y >= slotTop+3 && y < slotBottom-2 {
				continue
			}
			for x := x0; x < x1; x++ {
				px := img.RGBAAt(x, y)
				if int(px.B)-int(px.R) > 80 {
					n++
				}
			}
		}
		return n
	}
	if got := accentIn(ui.Rect{X: 0, Y: 0, W: addRect.X - 2, H: height}, true); got < 16 {
		t.Fatalf("expected dashed tab drop slot inside scroller, got %d accent pixels (slot=%+v add=%+v)", got, v.drag.tabRect, addRect)
	}
	if got := accentIn(addRect, false); got != 0 {
		t.Fatalf("dashed tab drop slot bled onto + button %+v (%d accent pixels)", addRect, got)
	}
	tt.Move(addRect.X-6, height/2)
	tt.Frame()
	img = tt.Image()
	if got := accentIn(addRect, false); got != 0 {
		t.Fatalf("trailing dashed tab drop slot bled onto + button %+v (%d accent pixels)", addRect, got)
	}
	tt.Release(addRect.X-6, height/2)
}
