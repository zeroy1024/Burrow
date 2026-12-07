package desktop

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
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
				left := a.newDisconnectedSession("left", host{name: "Left", port: 22}, false, nil)
				right := a.newDisconnectedSession("right", host{name: "Right", port: 22}, false, nil)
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
				test.Advance(surface.Motion.Duration.Focus / 2)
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

				bodyStart := int(surface.Size.PaneHeader)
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
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	top := a.newDisconnectedSession("shell", host{name: "Shell", port: 22}, false, nil)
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
	half := (workspace.Y - 8) / 2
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
	top := a.newDisconnectedSession("top", host{name: "Top", port: 22}, false, nil)
	middle := a.newDisconnectedSession("middle", host{name: "Middle", port: 22}, false, nil)
	bottom := a.newDisconnectedSession("bottom", host{name: "Bottom", port: 22}, false, nil)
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
	if gap := targetBounds.X - (movedBounds.X + movedBounds.W); gap != 8 || tab.Focused != middle {
		t.Fatalf("drop did not settle in the left slot: target=%v moved=%v", targetBounds, movedBounds)
	}
}

func TestTerminalPaneSwapAnimatesTargetAndLandsGhost(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	left := a.newDisconnectedSession("left", host{name: "Left", port: 22}, false, nil)
	right := a.newDisconnectedSession("right", host{name: "Right", port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .38,
	}, Focused: left}}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 760, Y: 400}
	var leftBounds, rightBounds ui.Rect
	var startSwap bool
	tt := ui.NewTester(func(c *ui.Context) {
		a.beginWorkspaceFrame(c)
		if startSwap {
			startSwap = false
			area := a.workArea.Bounds(c)
			a.drag = &paneDragState{
				kind: dragPane, phase: dragActive, session: left, originTab: tab,
				origin: leftBounds, paneRect: ui.Rect{X: 420, Y: 120, W: 220, H: 140},
				viewport: terminalDragViewportFor(tab, left),
			}
			source := paneTransfer{session: left, tab: tab}
			plan, ok := a.planPaneDrop(c, right, source, dropCenter)
			if !ok || plan.zone != dropCenter {
				t.Fatal("center drop did not plan a swap")
			}
			a.dockSession(tab, right, source, plan, area)
		}
		root := ui.Column(c).Fill()
		root.Children(func() {
			a.terminals(c, workspace)
			a.dragPreview(c)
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
	if a.drag == nil || a.drag.phase != dragPaneLanding {
		t.Fatalf("swap did not start ghost landing phase: drag=%+v", a.drag)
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
	if tab.Focused != left || a.drag != nil {
		t.Fatalf("swap did not settle focus and drag state: focused=%d drag=%+v", tab.Focused.id, a.drag)
	}
}

func TestTerminalPaneCancelReturnKeepsOriginLiftedAndIgnoresStaleTabHover(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	left := a.newDisconnectedSession("left", host{name: "Left", port: 22}, false, nil)
	right := a.newDisconnectedSession("right", host{name: "Right", port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 660, Y: 400}
	var triggerCancel bool
	tt := ui.NewTester(func(c *ui.Context) {
		a.beginWorkspaceFrame(c)
		root := ui.Column(c).Fill()
		root.Children(func() {
			a.terminals(c, workspace)
			if triggerCancel {
				triggerCancel = false
				a.drag = &paneDragState{
					kind: dragPane, phase: dragActive, session: left, originTab: tab,
					origin:   left.frame.Bounds(c),
					paneRect: ui.Rect{X: 380, Y: 180, W: 220, H: 140},
					tabRect:  ui.Rect{X: 120, Y: 8, W: 140, H: 28},
					overTabs: true,
					viewport: terminalDragViewportFor(tab, left),
				}
				a.finishWorkspaceDrag(c)
			}
			a.dragPreview(c)
		})
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)

	triggerCancel = true
	tt.Frame()
	if a.drag == nil || a.drag.phase != dragReturning {
		t.Fatalf("cancel did not enter dragReturning: %+v", a.drag)
	}
	if a.drag.overTabs {
		t.Fatal("cancel left stale overTabs=true, which would steer return ghost into tab strip")
	}
	if !a.lifted(left) {
		t.Fatal("origin pane flashed back immediately instead of staying lifted during return flight")
	}

	tt.Advance(80 * time.Millisecond)
	if a.drag == nil || a.drag.phase != dragReturning || !a.lifted(left) {
		t.Fatalf("return flight ended prematurely: drag=%+v lifted=%v", a.drag, a.lifted(left))
	}

	tt.Advance(800 * time.Millisecond)
	if a.drag != nil || a.lifted(left) {
		t.Fatalf("return flight did not settle: drag=%+v lifted=%v", a.drag, a.lifted(left))
	}
}

func TestTerminalPaneDropRejectsNoOpAndKeepsPreviewInsideTarget(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	first := a.newDisconnectedSession("first", host{name: "First", port: 22}, false, nil)
	second := a.newDisconnectedSession("second", host{name: "Second", port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: first}, Second: &terminalLayout{Session: second}, Ratio: .5,
	}, Focused: first}}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 660, Y: 400}
	var noopValid bool
	tt := ui.NewTester(func(c *ui.Context) {
		a.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { a.terminals(c, workspace) })
		_, noopValid = a.planPaneDrop(c, second, paneTransfer{session: first, tab: tab}, dropLeft)
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	if noopValid {
		t.Fatal("dropping left pane onto right pane's left edge in an equal 2-pane split should be rejected as a no-op")
	}
}

func TestDockPreviewHoldsAcrossDividerGap(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	left := a.newDisconnectedSession("left", host{name: "Left", port: 22}, false, nil)
	right := a.newDisconnectedSession("right", host{name: "Right", port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 660, Y: 400}
	a.drag = &paneDragState{kind: dragPane, phase: dragActive, session: left, originTab: tab}
	preview := ui.Rect{X: 340, Y: 4, W: 316, H: 392}
	showPreview := true
	a.pointer = ui.Point{X: 330, Y: 200}
	tt := ui.NewTester(func(c *ui.Context) {
		a.beginWorkspaceFrame(c)
		if showPreview {
			p := preview
			a.dockPreview = &p
		}
		ui.Column(c).Fill().Children(func() { a.terminals(c, workspace) })
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	if a.dockPreviewHeld != preview {
		t.Fatalf("dockPreviewHeld = %v, want %v", a.dockPreviewHeld, preview)
	}

	// Simulate pointer crossing the 8px divider gap for 32ms (< 80ms hold).
	showPreview = false
	tt.Frame()
	tt.Advance(32 * time.Millisecond)
	if a.dockPreviewHeld != preview {
		t.Fatalf("dock preview dropped immediately while crossing divider gap: held=%v", a.dockPreviewHeld)
	}

	// Staying in the gap past the hold window clears the held preview.
	tt.Advance(100 * time.Millisecond)
	if a.dockPreviewHeld.W != 0 {
		t.Fatalf("dock preview did not clear after lingering in gap: held=%v", a.dockPreviewHeld)
	}
}

func TestDragSinglePaneTabIntoAnotherTabLandsWithoutPanic(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	destSession := a.newDisconnectedSession("dest", host{name: "Dest", port: 22}, false, nil)
	srcSession := a.newDisconnectedSession("source", host{name: "Source", port: 22}, false, nil)
	destTab := &workspaceTab{id: 1, paneTab: workspace.NewTab(destSession)}
	srcTab := &workspaceTab{id: 2, paneTab: workspace.NewTab(srcSession)}
	a.tabs.Items = []*workspaceTab{destTab, srcTab}
	a.tabs.Active = 0
	workspaceSize := ui.Point{X: 660, Y: 400}
	var dockFromTab bool
	tt := ui.NewTester(func(c *ui.Context) {
		a.beginWorkspaceFrame(c)
		if dockFromTab {
			dockFromTab = false
			area := a.workArea.Bounds(c)
			a.drag = &paneDragState{
				kind: dragTab, phase: dragActive, session: srcSession, originTab: srcTab,
				detached: true,
				paneRect: ui.Rect{X: 400, Y: 140, W: 220, H: 140},
				tabRect:  ui.Rect{X: 200, Y: 8, W: 140, H: 28},
			}
			source := paneTransfer{tab: srcTab, session: srcSession, fromTab: true}
			plan, ok := a.planPaneDrop(c, destSession, source, dropRight)
			if !ok {
				t.Fatal("dragging a single-pane tab onto another tab's right edge should be valid")
			}
			a.dockSession(destTab, destSession, source, plan, area)
		}
		ui.Column(c).Fill().Children(func() {
			a.terminals(c, workspaceSize)
			a.dragPreview(c)
		})
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)

	dockFromTab = true
	tt.Frame()
	if srcTab.Root != nil {
		t.Fatal("source single-pane tab should have had its sole session removed")
	}
	if a.drag == nil || a.drag.phase != dragPaneLanding {
		t.Fatalf("expected dragPaneLanding after cross-tab dock, got %+v", a.drag)
	}
	tt.Advance(80 * time.Millisecond)
	tt.Advance(700 * time.Millisecond)
	if destTab.Root.Count() != 2 || a.drag != nil {
		t.Fatalf("cross-tab dock did not settle cleanly: count=%d drag=%+v", destTab.Root.Count(), a.drag)
	}
}

func TestGroupedTabCannotBeDraggedFromTabStrip(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	left := a.newDisconnectedSession("left", host{name: "Left", port: 22}, false, nil)
	right := a.newDisconnectedSession("right", host{name: "Right", port: 22}, false, nil)
	other := a.newDisconnectedSession("other", host{name: "Other", port: 22}, false, nil)
	grouped := &workspaceTab{id: 1, paneTab: paneTab{
		Root: &terminalLayout{
			First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
		},
		Focused: left,
	}}
	single := &workspaceTab{id: 2, paneTab: workspace.NewTab(other)}
	a.tabs.Items = []*workspaceTab{grouped, single}
	a.tabs.Active = 1
	workspaceSize := ui.Point{X: 660, Y: 400}
	var allowed bool
	tt := ui.NewTester(func(c *ui.Context) {
		a.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { a.terminals(c, workspaceSize) })
		_, allowed = a.planPaneDrop(c, other, paneTransfer{tab: grouped, session: left, fromTab: true}, dropRight)
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	if allowed {
		t.Fatal("a grouped multi-pane tab should not be allowed to dock via fromTab transfer")
	}
}
