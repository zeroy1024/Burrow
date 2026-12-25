package shell

import (
	"context"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	desktopmcp "github.com/zeroy1024/Burrow/desktop/internal/mcp"
	mcpview "github.com/zeroy1024/Burrow/desktop/internal/views/mcp"
)

func TestTrayPanelOpenAndCloseAnimation(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	prevTheme := theme.Current()
	defer theme.Set(prevTheme)

	cardWidth := theme.Current().Size.TrayPanel
	width := int(cardWidth + 2*trayPanelPadX)
	tt := ui.NewTester(s.trayPanelView, width, 520)

	findCard := func() ui.Rect {
		t.Helper()
		r, ok := tt.Find("Burrow")
		if !ok {
			t.Fatalf("tray panel card missing; texts=%v", tt.Texts())
		}
		return r
	}

	// Frame 0 seeds the small emerge scale from the menu bar anchor.
	seedRect := findCard()
	if seedRect.W >= cardWidth*0.5 {
		t.Fatalf("frame 0 card did not seed small emerge scale: width=%v (full=%v)", seedRect.W, cardWidth)
	}

	// After the spring settles, the card rests at full width with all core controls.
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	openRect := findCard()
	if openRect.W < cardWidth-1 || openRect.W > cardWidth+1 {
		t.Fatalf("settled card width = %v, want ~%v", openRect.W, cardWidth)
	}
	for _, want := range []string{
		locales.T("messageMcpService"),
		locales.T("messageOpenBurrow"),
		locales.T("settingsTitle"),
		locales.T("messageQuitApp"),
	} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("tray panel missing control %q; texts=%v", want, tt.Texts())
		}
	}

	// Close requests intercept native close so the retract animation can play.
	if !s.requestCloseTrayPanel() {
		t.Fatal("requestCloseTrayPanel() = false under normal motion, want true")
	}
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	midCloseRect := findCard()
	if midCloseRect.W >= openRect.W*0.85 {
		t.Fatalf("mid-close card did not shrink toward anchor: %v -> %v", openRect.W, midCloseRect.W)
	}
	if s.trayPanel.closeDispatched {
		t.Fatal("closeDispatched fired before retract animation completed")
	}

	// Once trayCloseDuration finishes, the async native close is dispatched.
	tt.Advance(trayCloseDuration)
	tt.Frame()
	if !s.trayPanel.closeDispatched {
		t.Fatal("closeDispatched was not set after retract animation completed")
	}
}

func TestTrayPanelClickHaloDismisses(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	width := int(theme.Current().Size.TrayPanel + 2*trayPanelPadX)
	tt := ui.NewTester(s.trayPanelView, width, 520)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	// Click inside the transparent shadow margin outside the card.
	tt.Press(4, 4)
	tt.Release(4, 4)
	tt.Frame()
	if !s.trayPanel.closing {
		t.Fatal("clicking transparent shadow halo did not start tray panel retract")
	}
}

func TestTrayPanelReducedMotionSkipsAnimation(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	prefs := s.core.Preferences()
	prefs.ReduceMotion = "on"
	if err := s.core.UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}

	cardWidth := theme.Current().Size.TrayPanel
	width := int(cardWidth + 2*trayPanelPadX)
	tt := ui.NewTester(s.trayPanelView, width, 520)
	cardRect, ok := tt.Find("Burrow")
	if !ok {
		t.Fatal("tray panel card missing under reduced motion")
	}
	if cardRect.W < cardWidth-1 {
		t.Fatalf("reduced motion should render full-size card immediately, got width=%v", cardRect.W)
	}
	if s.requestCloseTrayPanel() {
		t.Fatal("requestCloseTrayPanel() = true under reduced motion, want immediate close (false)")
	}
}

func TestTrayPanelRendersLightAndDarkThemes(t *testing.T) {
	s := bootedShellForCatalogTest(t, t.TempDir())
	prevTheme := theme.Current()
	defer theme.Set(prevTheme)

	width := int(theme.Current().Size.TrayPanel + 2*trayPanelPadX)
	for _, tc := range []struct {
		name  string
		theme *theme.Theme
	}{
		{"light", theme.Light()},
		{"dark", theme.Dark()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			theme.Set(tc.theme)
			s.trayPanel = trayPanelState{}
			tt := ui.NewTester(s.trayPanelView, width, 520)
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			if !tt.HasText(locales.T("messageMcpService")) || !tt.HasText(locales.T("messageOpenBurrow")) {
				t.Fatalf("%s theme missing core tray labels: %v", tc.name, tt.Texts())
			}
		})
	}
}

type stubTrayMCPController struct {
	desktopmcp.Controller
	running bool
	today   int
	counts  [trayMCPHistoryBuckets]int
	issues  [trayMCPHistoryBuckets]int
}

func (m stubTrayMCPController) StatusSnapshot() desktopmcp.StatusSnapshot {
	return desktopmcp.StatusSnapshot{
		Running: m.running,
		Config:  desktopmcp.Config{Host: "127.0.0.1", Port: 7802},
	}
}
func (m stubTrayMCPController) ApprovalCount() int   { return 0 }
func (m stubTrayMCPController) DataRevision() uint64 { return 1 }
func (m stubTrayMCPController) CallCountSince(context.Context, time.Time) (int, error) {
	return m.today, nil
}
func (m stubTrayMCPController) CallHistory(_ context.Context, start time.Time, bucket time.Duration, count int) ([]desktopmcp.CallBucket, error) {
	out := make([]desktopmcp.CallBucket, count)
	for i := range count {
		out[i] = desktopmcp.CallBucket{Start: start.Add(time.Duration(i) * bucket)}
		if i < len(m.counts) {
			out[i].Total = m.counts[i]
			out[i].Issues = m.issues[i]
		}
	}
	return out, nil
}

func trayHistoryTester(t *testing.T, stub stubTrayMCPController) (*Shell, *ui.Tester) {
	t.Helper()
	s := bootedShellForCatalogTest(t, t.TempDir())
	dispatch, drain := newTestUIQueue()
	s.uiDispatch = dispatch
	s.mcpCtrl = stub
	t.Cleanup(func() { s.mcpCtrl = nil })

	width := int(theme.Current().Size.TrayPanel + 2*trayPanelPadX)
	tt := ui.NewTester(func(c *ui.Context) {
		drain()
		s.trayPanelView(c)
	}, width, 520)
	s.workers.Wait()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	return s, tt
}

func TestTrayPanelEmptyMCPHistory(t *testing.T) {
	_, tt := trayHistoryTester(t, stubTrayMCPController{running: true})
	chart, ok := tt.AccessByRole(ui.RoleButton, locales.T("trayMcpActivity24h"))
	if !ok || chart.Description != locales.Named("trayMcpCallCount", "count", 0) {
		t.Fatalf("empty chart did not load: %+v", chart)
	}
	r := chart.Bounds
	if r.H != trayMCPChartHeight {
		t.Errorf("empty chart height = %v, want %v", r.H, trayMCPChartHeight)
	}
	// The first zero marker should rest on the same baseline as a non-empty bar.
	x, y := int(r.X+r.W/(2*trayMCPHistoryBuckets)), int(r.Y+r.H)-2
	want := theme.Current().Color.Surface.ControlStrong
	if got := color.NRGBA(tt.Image().RGBAAt(x, y)); got != want {
		t.Errorf("empty chart baseline at (%d, %d) = %v, want %v", x, y, got, want)
	}
}

func TestTrayPanelMCPHistoryChartHoverAndClick(t *testing.T) {
	stub := stubTrayMCPController{running: true, today: 12}
	stub.counts[5] = 4
	stub.counts[15] = 9
	stub.issues[15] = 2
	s, tt := trayHistoryTester(t, stub)

	wantTotal := locales.Named("trayMcpCallCount", "count", 13)
	wantIssues := "· " + locales.Named("trayMcpIssueCount", "count", 2)
	if !tt.HasText(locales.T("trayMcpActivity24h")) || !tt.HasText(wantTotal) || !tt.HasText(wantIssues) {
		t.Fatalf("resting 24h chart missing summary: texts=%v", tt.Texts())
	}

	headerRect, ok := tt.Find(locales.T("trayMcpActivity24h"))
	if !ok {
		t.Fatal("missing 24h chart header")
	}
	chart, ok := tt.AccessByRole(ui.RoleButton, locales.T("trayMcpActivity24h"))
	if !ok || chart.Bounds.H != trayMCPChartHeight {
		t.Fatalf("unexpected 24h chart bounds: %+v", chart.Bounds)
	}
	chartX, chartW := chart.Bounds.X, chart.Bounds.W
	chartY := chart.Bounds.Y + chart.Bounds.H/2

	// Hover bucket 15 (9 calls, 2 issues) and verify header switches to per-hour detail.
	tt.Move(chartX+(15.5/trayMCPHistoryBuckets)*chartW, chartY)
	tt.Frame()
	now := time.Now()
	hour15 := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location()).
		Add(-(trayMCPHistoryBuckets - 1 - 15) * time.Hour)
	wantHover := hour15.Format("15:00") + " · " + locales.Named("trayMcpCallCount", "count", 9)
	if !tt.HasText(wantHover) || !tt.HasText(wantIssues) {
		t.Fatalf("hovered bucket 15 did not update readout (want %q + %q): texts=%v", wantHover, wantIssues, tt.Texts())
	}

	// Moving away restores the 24h aggregate readout.
	tt.Move(headerRect.X, headerRect.Y)
	tt.Frame()
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(wantTotal) {
		t.Fatalf("leaving chart did not restore 24h total %q: texts=%v", wantTotal, tt.Texts())
	}

	// Clicking the chart switches to the MCP Audit Log tab.
	s.SwitchSection(desktophost.SectionSSH)
	tt.Press(chartX+chartW/2, chartY)
	tt.Release(chartX+chartW/2, chartY)
	tt.Frame()
	if s.CurrentSection() != desktophost.SectionMCP || s.mcp.ActiveTab() != mcpview.TabAudit {
		t.Fatalf("clicking chart navigated to section=%v tab=%v, want MCP/TabAudit", s.CurrentSection(), s.mcp.ActiveTab())
	}
}
