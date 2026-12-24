package sshview

import (
	"fmt"
	"io"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

func TestDividerReleaseAndMonitorReversalRestoreBothPanes(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	split := &terminalLayout{First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5}
	v.tabs.Items = []*workspaceTab{{paneTab: paneTab{Root: split, Focused: left}}}
	const width, height = 1100, 520
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() {
			v.RenderWorkspace(c, ui.Point{X: width, Y: height})
		})
	}, width, height)
	tt.Advance(time.Second)
	start, cols := left.layoutRect.W, left.columns
	x := start + 4
	tt.Press(x, height/2)
	tt.Move(x+40, height/2)
	if v.resizing != split || left.columns != cols || math.Abs(float64(left.layoutRect.W-start-40)) > 0.5 {
		t.Fatalf("divider did not move with a frozen grid: width=%f columns=%d", left.layoutRect.W, left.columns)
	}
	tt.Release(x+72, height/2)
	tt.Advance(time.Second)
	tt.Frame()
	if v.resizing != nil || math.Abs(float64(left.layoutRect.W-start-72)) > 1 || left.columns <= cols {
		t.Fatalf("lost release position: width=%f start=%f columns=%d", left.layoutRect.W, start, left.columns)
	}
	lw, rw := left.layoutRect.W, right.layoutRect.W
	lc, rc := left.columns, right.columns
	v.statusVisible = true
	tt.Frame()
	if left.layoutRect.W >= lw || right.layoutRect.W >= rw || left.columns != lc || right.columns != rc {
		t.Fatal("monitor did not start moving the divider with frozen grids on the opening frame")
	}
	tt.Advance(90 * time.Millisecond)
	if left.layoutRect.W >= lw || left.columns != lc || right.columns != rc {
		t.Fatal("monitor opening must shrink the workspace without resizing the grids")
	}
	v.statusVisible = false
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if left.contentWidth != lw || right.contentWidth != rw || left.columns != lc || right.columns != rc {
		t.Fatalf("reversing monitor left stale grids: %g/%g, %d/%d", left.contentWidth, right.contentWidth, left.columns, right.columns)
	}
}

func TestTerminalDividerKeepsRatioAtTemporaryLimit(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "on"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	split := &terminalLayout{First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .7}
	v.tabs.Items = []*workspaceTab{{paneTab: paneTab{Root: split, Focused: left}}}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		w, h := c.Size()
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: w, Y: h}) })
	}, 808, 540)
	tt.Advance(time.Second)
	start := left.layoutRect.W
	saved := 0
	v.deps.SaveWorkspace = func() { saved++ }
	x := start + 4
	tt.Press(x, 250)
	tt.Release(x+20, 250)
	tt.Key(0, ui.KeyRight)
	if start != 520 || split.Ratio != .7 || saved != 0 {
		t.Fatalf("blocked resize changed workspace: left=%v ratio=%v saves=%v", start, split.Ratio, saved)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Advance(time.Second)
	if left.layoutRect.W != start-8 || saved != 1 {
		t.Fatalf("terminal divider moved %g, saves=%v", start-left.layoutRect.W, saved)
	}
}

func TestDividerDragKeepsTerminalBehindBothBars(t *testing.T) {
	v := newTestView(host.ThemeEnv{Translucency: true, ReduceMotion: "off"})
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	reader, writer := io.Pipe()
	t.Cleanup(func() { v.Close(); writer.Close() })
	live, err := vt.New(terminal.Options{Conn: terminalSurfaceTestStream{reader}, Theme: v.sshColors(left), Font: v.sshFont(), NoBlink: true, Transparent: true}, 60, 14, func() {})
	if err != nil {
		t.Fatal(err)
	}
	left.terminal = &sshTerminal{view: live}
	split := &terminalLayout{First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5}
	v.tabs.Items = []*workspaceTab{{paneTab: paneTab{Root: split, Focused: left}}}
	const width, height, scale = 1060, 342, 2
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
	}, width, height)
	tt.SetScale(scale)
	tt.Frame()
	// Scroll into history so the colored stripe extends behind both bars.
	live.Feed([]byte(strings.Repeat("\x1b[48;2;230;40;166m              \x1b[0m\r\n", 100)))
	tt.Frame()
	tt.Scroll(180, 135, 0, -120)
	tt.Advance(time.Second)
	check := func(phase string) {
		t.Helper()
		img := tt.Image()
		stripe := img.RGBAAt(65*scale, height/2*scale)
		size := v.tokens().Size
		for _, bar := range []struct{ outer, inner int }{
			{4, int(size.PaneHeader) - 4},
			{height - 4, height - int(size.PaneStatusBar) + 4},
		} {
			outer := img.RGBAAt(65*scale, bar.outer*scale)
			inner := img.RGBAAt(65*scale, bar.inner*scale)
			if outer != inner || inner == stripe || int(inner.R)-int(inner.G) < 20 {
				t.Errorf("%s: expected uniformly frosted stripe at y=%d and %d, got %v and %v", phase, bar.outer, bar.inner, outer, inner)
			}
		}
	}
	check("before")
	tt.Press(width/2, height/2)
	tt.Move(width/2+52, height/2)
	if v.resizing != split || left.layoutRect.W == left.contentWidth {
		t.Fatal("expected a moving divider with the grid frozen")
	}
	check("moving")
	tt.Advance(600 * time.Millisecond)
	check("held")
	tt.Release(width/2+52, height/2)
	tt.Advance(time.Second)
	check("released")
}

func TestTerminalPaneZoomSurvivesWorkspaceResize(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	below := v.newDisconnectedSession("below", profile.Endpoint{Name: "Below", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{
			First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: below}, Stacked: true, Ratio: .5,
		},
		Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	v.tabs.Items = []*workspaceTab{tab}
	workspaceSize := ui.Point{X: 660, Y: 400}
	var shown ui.Rect
	var zoomAndResize bool
	var sidebarProgress float32
	tt := ui.NewTester(func(c *ui.Context) {
		if zoomAndResize {
			zoomAndResize = false
			v.togglePaneZoom(c, tab, left)
			workspaceSize.X -= 16
		}
		v.beginWorkspaceFrame(c)
		root := ui.Column(c).Fill()
		target := float32(0)
		if tab.Maximized {
			target = 1
		}
		spring := uikit.Spring(theme.Current().Motion.Spring.Smooth)
		sidebarProgress = root.AnimateTo("sidebar-reference", target, ui.Animation{Spring: spring})
		root.Children(func() { v.terminals(c, workspaceSize) })
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) { shown = left.frame.Bounds(c) })
	}, 660, 400)
	tt.SetScale(.5)
	tt.Advance(32 * time.Millisecond)
	start := shown
	zoomAndResize = true
	tt.Frame()
	if shown != start {
		t.Fatalf("first zoom frame is %v, want the previous visible bounds %v", shown, start)
	}
	tt.Advance(64 * time.Millisecond)
	if shown.W <= start.W || shown.W >= workspaceSize.X || shown.H <= start.H || shown.H >= workspaceSize.Y {
		t.Fatalf("zoom skipped its intermediate geometry: start=%v shown=%v target=%v", start, shown, workspaceSize)
	}
	progress := (shown.W - start.W) / (workspaceSize.X - start.W)
	if math.Abs(float64(progress-sidebarProgress)) > .001 {
		t.Fatalf("zoom progress = %g, want sidebar progress %g", progress, sidebarProgress)
	}
	if left.contentWidth != start.W || left.contentHeight != start.H {
		t.Fatalf("terminal reflowed during zoom: %g×%g", left.contentWidth, left.contentHeight)
	}
}

func TestMaximizedPaneSuspendsSiblingPaintUntilRestore(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	rd, wr := io.Pipe()
	t.Cleanup(func() { v.Close(); wr.Close() })
	var wakes atomic.Int32
	live, err := vt.New(terminal.Options{Conn: terminalSurfaceTestStream{rd}, Theme: v.sshColors(right), Font: v.sshFont()}, 60, 20, func() { wakes.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	right.terminal = &sshTerminal{view: live}
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{Ratio: .5, First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}}, Focused: left}}
	v.tabs.Items = []*workspaceTab{tab}
	toggle := false
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		if toggle {
			toggle = false
			v.togglePaneZoom(c, tab, left)
		}
		v.beginWorkspaceFrame(c)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: 800, Y: 500}) })
	}, 800, 500)
	tt.Frame()
	toggle = true
	tt.Frame()
	tt.Advance(2 * time.Second)
	before := wakes.Load()
	live.Feed([]byte("hidden output"))
	if wakes.Load() != before {
		t.Fatal("fully covered sibling still wakes the workspace")
	}
	toggle = true
	tt.Frame()
	tt.Advance(2 * time.Second)
	live.Feed([]byte(" restored"))
	if wakes.Load() != before+1 || !strings.Contains(live.Text(), "hidden output restored") {
		t.Fatal("restore lost output or stopped painting")
	}
	if tab.Focused != left {
		t.Fatal("hidden output moved focus")
	}
	v.focusSession(tab, right)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.TextCaret(); !ok || tab.Focused != right {
		t.Fatal("restored pane cannot receive keyboard input")
	}
}

func TestExitDuringReconnectDoesNotTouchReplacement(t *testing.T) {
	run, view := new(paneRuntime), new(vt.Terminal)
	session := remoteSession{terminal: &sshTerminal{view: view}, runtime: run}
	if !session.acceptsExit(run, view) {
		t.Fatal("missing live exit")
	}
	session.runtime = nil
	if !session.acceptsExit(run, view) {
		t.Fatal("explicit disconnect lost reconnect hint")
	}
	session.runtime = &paneRuntime{}
	if session.acceptsExit(run, view) {
		t.Fatal("old output reached a new attempt")
	}
	session.terminal = &sshTerminal{view: new(vt.Terminal)}
	session.runtime = nil
	if session.acceptsExit(run, view) {
		t.Fatal("old exit reached a replaced terminal")
	}
}

func TestSSHLifecycleEdgeCases(t *testing.T) {
	// 1. updatePaneClosures emptying a tab with another tab present must not nil-panic.
	v := newTestView(host.ThemeEnv{ReduceMotion: "off"})
	t.Cleanup(v.Close)
	s1 := v.newDisconnectedSession("s1", profile.Endpoint{Name: "S1", Port: 22}, false, nil)
	s2 := v.newDisconnectedSession("s2", profile.Endpoint{Name: "S2", Port: 22}, false, nil)
	s1.closing = true
	s1.closeStarted = time.Now().Add(-10 * time.Second)
	tab1 := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{Session: s1}, Focused: s1}}
	tab2 := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{Session: s2}, Focused: s2}}
	v.tabs.Items = []*workspaceTab{tab1, tab2}
	tt := ui.NewTester(func(c *ui.Context) {
		v.updatePaneClosures(c)
	}, 200, 100)
	tt.Frame()
	if len(v.tabs.Items) != 1 || v.tabs.Items[0] != tab2 {
		t.Fatalf("tabs after updatePaneClosures = %v, want only tab2", v.tabs.Items)
	}

	// 2. Disconnected panes can render without a terminal backend.
	if facts, message := v.statusHostFacts(s2); facts != nil || message != "" {
		t.Fatal("unexpected host facts on a detached pane")
	}

	// 3. ActiveModal reports forward-dialog, close-tab, and close-pane accurately.
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("ActiveModal on clean view = %q, want empty", got)
	}
	v.forwardUI.dialog = &forwardDialog{}
	if got := v.ActiveModal(); got != "forward-dialog" {
		t.Fatalf("ActiveModal with forward dialog = %q, want forward-dialog", got)
	}
	v.forwardUI.dialog = nil
	v.closePaneRequest = &paneCloseRequest{tab: tab2, session: s2}
	if got := v.ActiveModal(); got != "close-pane" {
		t.Fatalf("ActiveModal with close-pane = %q, want close-pane", got)
	}
	v.closePaneRequest = nil
	v.closeRequest = tab2
	if got := v.ActiveModal(); got != "close-tab" {
		t.Fatalf("ActiveModal with close-tab = %q, want close-tab", got)
	}
	v.closeRequest = nil
}

func TestSplitDividerClampingAndZeroAxisGuards(t *testing.T) {
	first := &remoteSession{id: 1}
	second := &remoteSession{id: 2}
	root := &terminalLayout{
		First:  &terminalLayout{Session: first},
		Second: &terminalLayout{Session: second},
		Ratio:  0.5,
	}

	// Zero / negative rect axis must not produce NaN, Inf, or negative dimensions.
	for _, stacked := range []bool{false, true} {
		root.Stacked = stacked
		f, s, g := divideLayout(root, ui.Rect{W: 4, H: 4}, theme.Current())
		if f.W < 0 || f.H < 0 || s.W < 0 || s.H < 0 || g.W < 0 || g.H < 0 {
			t.Fatalf("negative rects on tiny axis (stacked=%v): f=%+v s=%+v g=%+v", stacked, f, s, g)
		}
		copied := copyLayoutAt(root, ui.Rect{W: 4, H: 4}, theme.Current())
		if math.IsNaN(float64(copied.Ratio)) || copied.Ratio < 0.05 || copied.Ratio > 0.95 {
			t.Fatalf("copyLayoutAt invalid ratio on tiny axis: %v", copied.Ratio)
		}
	}

	if got := clampSplitRatio(0.9, 100, 80, 80); math.Abs(float64(got-0.5)) > 1e-4 {
		t.Fatalf("equal inverted mins gave %v, want 0.5", got)
	}
	if got := clampSplitRatio(0.1, 100, 90, 30); math.Abs(float64(got-0.75)) > 1e-4 {
		t.Fatalf("3:1 inverted mins gave %v, want 0.75", got)
	}
	if got := clampSplitRatio(0.99, 100, 99, 1); got != 0.95 {
		t.Fatalf("upper clamp gave %v, want 0.95", got)
	}
	if got := clampSplitRatio(0.01, 100, 1, 99); got != 0.05 {
		t.Fatalf("lower clamp gave %v, want 0.05", got)
	}
	if got := clampSplitRatio(float32(math.NaN()), 100, 10, 10); got != 0.5 {
		t.Fatalf("NaN ratio gave %v, want 0.5", got)
	}

	if z := zoneAt(10, 10, 0, 100, false, theme.Current()); z != dropCenter {
		t.Fatalf("zoneAt w=0 edgeOnly=false got %v, want dropCenter", z)
	}
	if z := zoneAt(10, 10, 100, 0, true, theme.Current()); z != dropLeft {
		t.Fatalf("zoneAt h=0 edgeOnly=true got %v, want dropLeft", z)
	}
}

func TestShowSSHMessageStripsControlChars(t *testing.T) {
	session := &remoteSession{}
	raw := "ok\x1b[2J\x1b]52;c;ZXZpbA==\x07\x08\x9b31m\u0085\r\nnext\rline\x7f"
	showSSHMessage(session, raw)
	if len(session.output) != 1 || len(session.output[0]) != 1 {
		t.Fatalf("unexpected output lines: %+v", session.output)
	}
	got := session.output[0][0].Text
	if strings.ContainsAny(got, "\x1b\x07\x08\x9b\r\x7f") || strings.ContainsRune(got, '\u0085') || strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("control chars survived sanitization: %q", got)
	}
	if !strings.Contains(got, "\nnextline") {
		t.Fatalf("normalized newline was lost: %q", got)
	}
}

func TestClosedTabsCapAndRemovePaneClosesEmptyTab(t *testing.T) {
	v := New(Deps{})
	t.Cleanup(v.Close)
	for i := range maxClosedTabs + 5 {
		v.pushClosedTab(closedWorkspaceTab{host: fmt.Sprintf("host-%d", i)})
	}
	if len(v.closedTabs) != maxClosedTabs {
		t.Fatalf("len(closedTabs) = %d, want %d", len(v.closedTabs), maxClosedTabs)
	}
	if v.closedTabs[0].host != "host-5" {
		t.Fatalf("oldest retained closedTab host = %q, want %q", v.closedTabs[0].host, "host-5")
	}

	s := &remoteSession{id: 1}
	tab := &workspaceTab{id: 1, paneTab: workspace.NewTab(s)}
	v.tabs.Items = []*workspaceTab{tab}
	v.tabs.Active = 0
	v.removePane(tab, s)
	if len(v.tabs.Items) != 0 {
		t.Fatalf("removePane left empty tab in v.tabs.Items: %+v", v.tabs.Items)
	}
}
