package desktop

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/sshclient"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func TestTerminalPaneZoomSurvivesWorkspaceResize(t *testing.T) {
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	left := a.newDisconnectedSession("left", host{name: "Left", port: 22}, false, nil)
	below := a.newDisconnectedSession("below", host{name: "Below", port: 22}, false, nil)
	right := a.newDisconnectedSession("right", host{name: "Right", port: 22}, false, nil)
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{
			First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: below}, Stacked: true, Ratio: .5,
		},
		Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	a.tabs.Items = []*workspaceTab{tab}
	workspace := ui.Point{X: 660, Y: 400}
	var shown ui.Rect
	var zoomAndResize bool
	var sidebarProgress float32
	tt := ui.NewTester(func(c *ui.Context) {
		if zoomAndResize {
			zoomAndResize = false
			a.togglePaneZoom(c, tab, left)
			workspace.X -= 16
		}
		a.beginWorkspaceFrame(c)
		root := ui.Column(c).Fill()
		target := float32(0)
		if tab.Maximized {
			target = 1
		}
		spring := uikit.Spring(theme.Current().Motion.Spring.Smooth)
		sidebarProgress = root.AnimateTo("sidebar-reference", target, ui.Animation{Spring: spring})
		root.Children(func() { a.terminals(c, workspace) })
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
	if shown.W <= start.W || shown.W >= workspace.X || shown.H <= start.H || shown.H >= workspace.Y {
		t.Fatalf("zoom skipped its intermediate geometry: start=%v shown=%v target=%v", start, shown, workspace)
	}
	progress := (shown.W - start.W) / (workspace.X - start.W)
	if math.Abs(float64(progress-sidebarProgress)) > .001 {
		t.Fatalf("zoom progress = %g, want sidebar progress %g", progress, sidebarProgress)
	}
	if left.contentWidth != start.W || left.contentHeight != start.H {
		t.Fatalf("terminal reflowed during zoom: %g×%g", left.contentWidth, left.contentHeight)
	}
}

func TestBatch2DesktopLifecycleEdgeCases(t *testing.T) {
	// 1. updatePaneClosures emptying a tab with another tab present must not nil-panic.
	a := &app{prefs: appPreferences{ReduceMotion: "off"}}
	a.terminal.prefs = termtheme.DefaultPrefs()
	s1 := a.newDisconnectedSession("s1", host{name: "S1", port: 22}, false, nil)
	s2 := a.newDisconnectedSession("s2", host{name: "S2", port: 22}, false, nil)
	s1.closing = true
	s1.closeStarted = time.Now().Add(-10 * time.Second)
	tab1 := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{Session: s1}, Focused: s1}}
	tab2 := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{Session: s2}, Focused: s2}}
	a.tabs.Items = []*workspaceTab{tab1, tab2}
	tt := ui.NewTester(func(c *ui.Context) {
		a.updatePaneClosures(c)
	}, 200, 100)
	tt.Frame()
	if len(a.tabs.Items) != 1 || a.tabs.Items[0] != tab2 {
		t.Fatalf("tabs after updatePaneClosures = %v, want only tab2", a.tabs.Items)
	}

	// 2. startSSHHostFacts must not panic when transport connection is nil after prior probe.
	group := a.newSSHGroup(host{name: "H", address: "10.0.0.1", port: 22})
	group.facts = hostFactsProbe{connection: new(sshclient.Connection)}
	a.startSSHHostFacts(group)

	// 3. clearWorkspaceGestures must flush pending fileDrag callbacks so pane listing cannot deadlock.
	flushedDir, flushedDisc := false, false
	a.files.drag = &fileDrag{
		publishDirectory:  func() { flushedDir = true },
		publishDisconnect: func() { flushedDisc = true },
	}
	a.clearWorkspaceGestures()
	if !flushedDir || !flushedDisc || a.files.drag != nil {
		t.Fatalf("clearWorkspaceGestures did not flush file drag callbacks: dir=%v disc=%v drag=%v", flushedDir, flushedDisc, a.files.drag)
	}

	// 4. anyModalOpen must detect Gateway, Forward, and MCP modals.
	if a.anyModalOpen() {
		t.Fatal("anyModalOpen unexpectedly true on clean app")
	}
	a.mcp.keyModal.Open = true
	if !a.anyModalOpen() {
		t.Fatal("anyModalOpen missed mcp.keyModal")
	}
	a.mcp.keyModal.Open = false
	a.gatewayUI.open, a.gatewayUI.draft = true, &gatewayDraft{}
	if !a.anyModalOpen() {
		t.Fatal("anyModalOpen missed gatewayUI modal")
	}
	a.gatewayUI.open, a.gatewayUI.draft = false, nil
	a.forwardUI.dialog = &forwardDialog{}
	if !a.anyModalOpen() {
		t.Fatal("anyModalOpen missed forwardUI dialog")
	}
}
