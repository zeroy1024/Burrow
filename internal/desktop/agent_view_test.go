package desktop

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func TestAgentRecordStatusColorsFollowActualCardBackground(t *testing.T) {
	for _, tc := range []struct {
		name        string
		dark        bool
		translucent bool
	}{
		{name: "native light", dark: false, translucent: false},
		{name: "native dark", dark: true, translucent: false},
		{name: "native translucent light", dark: false, translucent: true},
		{name: "native translucent dark", dark: true, translucent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := theme.ForAppearance(tc.dark)
			palette := newNativeAgentRecordPalette(s, agentFeedScheme(s), tc.translucent)
			cardBg := theme.Composite(palette.cardTint, s.Color.Surface.Card)
			if contrast := theme.Contrast(palette.caption, cardBg); contrast < 4.5 {
				t.Errorf("native caption contrast = %.2f, want at least 4.5", contrast)
			}
			for _, status := range []struct {
				value string
				tone  uikit.Tone
			}{
				{value: "queued", tone: uikit.ToneMuted},
				{value: "running", tone: uikit.ToneAccent},
				{value: "completed", tone: uikit.ToneSuccess},
				{value: "intercepted", tone: uikit.ToneWarning},
				{value: "permission_denied", tone: uikit.ToneDanger},
			} {
				t.Run(status.value, func(t *testing.T) {
					gotTone := agentResultTone(agentResult{status: status.value})
					if gotTone != status.tone {
						t.Errorf("tone = %v, want %v", gotTone, status.tone)
					}
					pill := palette.badges[gotTone]
					if contrast := theme.Contrast(pill.ink, pill.bg); contrast < 4.5 {
						t.Errorf("native tone %v pill contrast = %.2f, want at least 4.5", gotTone, contrast)
					}
					if contrast := theme.Contrast(pill.detail, pill.bg); contrast < 4.5 {
						t.Errorf("native tone %v detail contrast = %.2f, want at least 4.5", gotTone, contrast)
					}
				})
			}
		})
	}
}

func TestAgentRecordSelectionPreservesANSIAndCopiesAcrossParagraphs(t *testing.T) {
	const first, second = "MMMM 色", "Mundo 世界"
	const scale = 2
	scheme, ok := termtheme.Lookup("Nord")
	if !ok {
		t.Fatal("missing Nord scheme")
	}
	palette := newNativeAgentRecordPalette(theme.Current(), scheme, false)
	a := new(app)
	a.terminal.prefs = termtheme.DefaultPrefs()
	items := []agentCardItem{{
		block: &agentBlock{
			request: mcpserver.Activity{OperationID: "test", Tool: "ssh_exec", Command: "printf"},
			lines: []terminalLine{
				{{Text: first, Foreground: terminalIndexed(1)}},
				{{Text: second}},
			},
		},
	}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		c.Root().Background(uikit.Color(theme.Current().Color.Surface.Card))
		a.agentCardList(c, items, 0, scheme)
	}, 600, 360)
	view.SetScale(scale)
	firstLine, ok := view.Find(first)
	if !ok {
		t.Fatal("first output line not rendered")
	}
	secondLine, ok := view.Find(second)
	if !ok {
		t.Fatal("second output line not rendered")
	}
	hasColor := func(r ui.Rect, ink color.NRGBA) bool {
		img := view.Image()
		bounds := image.Rect(int(r.X*scale), int(r.Y*scale), int((r.X+r.W)*scale), int((r.Y+r.H)*scale))
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				if ink == color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA) {
					return true
				}
			}
		}
		return false
	}
	if !hasColor(firstLine, scheme.Color(1)) {
		t.Fatal("unselected output did not render its ANSI color")
	}
	view.Press(secondLine.X+secondLine.W-1, secondLine.Y+secondLine.H/2)
	view.Move(firstLine.X+1, firstLine.Y+firstLine.H/2)
	view.Release(firstLine.X+1, firstLine.Y+firstLine.H/2)
	view.Key(ui.Cmd, ui.KeyC)
	if got, want := view.Clipboard(), first+"\n"+second; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
	if !hasColor(firstLine, palette.scheme.SelectionFg) || !hasColor(secondLine, palette.scheme.SelectionFg) {
		t.Fatal("selected output did not render the scheme's selection foreground")
	}
	view.SetFocused(false)
	if hasColor(firstLine, palette.scheme.SelectionBg) || !hasColor(firstLine, scheme.Color(1)) {
		t.Fatal("losing the keyboard while still drawn active did not hide the selection")
	}
	view.SetFocused(true)
	if !hasColor(firstLine, palette.scheme.SelectionFg) {
		t.Fatal("keyboard focus did not restore the selection foreground")
	}
	view.SetWindowActive(false)
	if !hasColor(firstLine, palette.scheme.SelectionFg) {
		t.Fatal("inactive appearance hid the selection while the keyboard remained focused")
	}
	view.SetWindowActive(true)
	view.SetClipboard("")
	view.Key(ui.Cmd, ui.KeyC)
	if got, want := view.Clipboard(), first+"\n"+second; got != want {
		t.Fatalf("copied after restoring focus %q, want %q", got, want)
	}

	caption := locales.T("agentSessionOutput")
	captionBox, ok := view.Find(caption)
	if !ok {
		t.Fatal("output caption not rendered")
	}
	view.Press(captionBox.X, captionBox.Y+captionBox.H/2)
	view.Move(secondLine.X+secondLine.W-1, secondLine.Y+secondLine.H/2)
	view.Release(secondLine.X+secondLine.W-1, secondLine.Y+secondLine.H/2)
	view.Key(ui.Cmd, ui.KeyC)
	if got, want := view.Clipboard(), caption+"\n"+first+"\n"+second; got != want {
		t.Fatalf("copied across caption and output %q, want %q", got, want)
	}
	if !hasColor(captionBox, palette.scheme.SelectionBg) {
		t.Fatal("selected output caption lost its highlight")
	}
}

func TestMCPAgentSessionsTabRendersSessionsAndAllActivity(t *testing.T) {
	a := &app{ctx: t.Context(), section: sectionMCP}
	a.terminal.prefs = termtheme.DefaultPrefs()
	a.initMCPUI()
	a.mcp.activeTab = mcpTabSessions

	emptyView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { a.mcpAgentSessionsTab(c) })
	}, 900, 560)
	if _, ok := emptyView.Find(locales.T("agentSessionsEmptyTitle")); !ok {
		t.Fatal("empty state title not rendered when no AI sessions exist")
	}

	t0 := time.Unix(1700000200, 0)
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-a",
		Phase:       mcpserver.ActivityStarted,
		KeyID:       "k1",
		KeyName:     "ops-bot",
		Tool:        "ssh_exec",
		Command:     "uptime",
		Connection:  mcpserver.Connection{ID: "c1", Name: "web-01", Host: "10.0.0.1", User: "root", Port: 22},
		At:          t0,
	})
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-b",
		Phase:       mcpserver.ActivityStarted,
		KeyID:       "k2",
		KeyName:     "sync-bot",
		Tool:        "files_list",
		Path:        "/srv/app",
		Connection:  mcpserver.Connection{ID: "c2", Name: "files-01", Protocol: "sftp", Host: "10.0.0.2", User: "deploy", Port: 22},
		At:          t0.Add(time.Second),
	})

	tabView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { a.mcpAgentSessionsTab(c) })
	}, 960, 600)
	if _, ok := tabView.Find(locales.T("agentSessionsAllActivity")); !ok {
		t.Fatal("all live activity row not rendered when multiple AI sessions exist")
	}
	if _, ok := tabView.Find("/srv/app"); !ok {
		t.Fatal("latest AI session card input not rendered")
	}

	a.mcp.selectedAgentID = agentAllSessionsID
	allView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { a.mcpAgentSessionsTab(c) })
	}, 960, 600)
	if _, ok := allView.Find("uptime"); !ok {
		t.Fatal("all activity stream did not include first session command")
	}
	if _, ok := allView.Find("/srv/app"); !ok {
		t.Fatal("all activity stream did not include second session path")
	}
}

func TestAgentActivityTogglePopoverRevealsMCPSession(t *testing.T) {
	a := &app{ctx: t.Context(), section: sectionSSH}
	a.terminal.prefs = termtheme.DefaultPrefs()
	a.initMCPUI()

	a.agentActivity(mcpserver.Activity{
		OperationID: "op-pop",
		Phase:       mcpserver.ActivityStarted,
		KeyID:       "k1",
		KeyName:     "ops-bot",
		Tool:        "ssh_exec",
		Command:     "ls",
		Connection:  mcpserver.Connection{ID: "c1", Name: "edge-01", Host: "10.0.0.5", User: "admin", Port: 22},
		At:          time.Unix(1700000300, 0),
	})

	a.agentPopoverOpen = true
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Row(c).Fill().Justify(ui.End).AlignItems(ui.Start).Padding(8).Children(func() {
			a.agentActivityToggle(c)
		})
	}, 640, 420)

	if _, ok := view.Find("edge-01"); !ok {
		t.Fatal("AI session popover did not render the active session row")
	}
	view.Click("edge-01")
	if a.section != sectionMCP || a.mcp.activeTab != mcpTabSessions {
		t.Fatalf("clicking popover row landed on section=%v tab=%d, want MCP AI sessions", a.section, a.mcp.activeTab)
	}
	if a.agentPopoverOpen {
		t.Fatal("popover remained open after selecting a session")
	}
}

func seedHeavyAgentSessions(sessions, opsPerSession, linesPerOp int) *app {
	a := &app{ctx: nil, section: sectionMCP}
	a.terminal.prefs = termtheme.DefaultPrefs()
	a.initMCPUI()
	a.mcp.activeTab = mcpTabSessions
	a.mcp.selectedAgentID = agentAllSessionsID

	var payload strings.Builder
	payload.Grow(linesPerOp * 28)
	for i := range linesPerOp {
		fmt.Fprintf(&payload, "cloud-node-%04d.example.com\n", i)
	}
	outputBytes := []byte(payload.String())
	exitZero := 0
	t0 := time.Unix(1700000000, 0)

	opSeq := 0
	for s := range sessions {
		conn := mcpserver.Connection{
			ID:       fmt.Sprintf("conn-%02d", s),
			Name:     fmt.Sprintf("Host %02d", s),
			Protocol: "ssh",
			Host:     fmt.Sprintf("10.0.0.%d", s+1),
			User:     "root",
			Port:     22,
		}
		for range opsPerSession {
			opSeq++
			opID := fmt.Sprintf("op-%04d", opSeq)
			at := t0.Add(time.Duration(opSeq) * time.Second)
			a.agentActivity(mcpserver.Activity{
				OperationID: opID,
				Phase:       mcpserver.ActivityStarted,
				KeyID:       "k-codex",
				KeyName:     "codex",
				Tool:        "ssh_exec",
				Command:     fmt.Sprintf("cat /etc/domains-%04d.txt", opSeq),
				Connection:  conn,
				At:          at,
			})
			a.agentActivity(mcpserver.Activity{
				OperationID: opID,
				Phase:       mcpserver.ActivityOutput,
				KeyID:       "k-codex",
				KeyName:     "codex",
				Connection:  conn,
				Data:        outputBytes,
				At:          at.Add(10 * time.Millisecond),
			})
			a.agentActivity(mcpserver.Activity{
				OperationID: opID,
				Phase:       mcpserver.ActivityFinished,
				KeyID:       "k-codex",
				KeyName:     "codex",
				Connection:  conn,
				Status:      "completed",
				ExitCode:    &exitZero,
				At:          at.Add(20 * time.Millisecond),
			})
		}
	}
	return a
}

func TestAgentFeedVirtualizesCardsCollapsesAndVirtualizesExpandedLines(t *testing.T) {
	// 21 sessions × 10 ops = 210 total ops (trimmed to 200 in All Live Activity),
	// each with 2000 output lines = 400,000 lines in the feed.
	a := seedHeavyAgentSessions(21, 10, 2000)

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { a.mcpAgentSessionsTab(c) })
	}, 1100, 680)
	// Let bounds stabilize across a second frame.
	tt.Frame()

	if len(a.agentCache.allItems) != agentBlockLimit {
		t.Fatalf("allItems = %d, want %d", len(a.agentCache.allItems), agentBlockLimit)
	}
	vs := &a.mcp.agentAllVirtual
	if vs.lastRenderedCards <= 0 || vs.lastRenderedCards > 12 {
		t.Fatalf("collapsed virtual feed rendered %d cards, want 1..12 out of 200", vs.lastRenderedCards)
	}
	if vs.lastRenderedLines <= 0 || vs.lastRenderedLines > 260 {
		t.Fatalf("collapsed virtual feed rendered %d lines, want 1..260 out of 400,000", vs.lastRenderedLines)
	}

	// Steady frames reuse the cached sorted allItems slice without rebuilding.
	firstItemPtr := &a.agentCache.allItems[0]
	tt.Frame()
	if &a.agentCache.allItems[0] != firstItemPtr {
		t.Fatal("allItems cache rebuilt on steady frame without agentRev change")
	}

	// Copy still produces all 2000 lines even while the block is collapsed.
	lastBlock := a.agentCache.allItems[len(a.agentCache.allItems)-1].block
	if lastBlock.expanded {
		t.Fatal("2000-line block should start collapsed")
	}
	plain := agentBlockPlainText(lastBlock.lines, lastBlock.cachedTail())
	if got := strings.Count(plain, "\n") + 1; got != 2000 {
		t.Fatalf("plain text line count = %d, want 2000", got)
	}

	// Expanding a 2000-line block must virtualize lines instead of rendering all 2000 lines.
	lastBlock.expanded = true
	tt.Frame()
	tt.Frame()
	if vs.lastRenderedLines <= 0 || vs.lastRenderedLines > 160 {
		t.Fatalf("expanded 2000-line block rendered %d lines, want 1..160 via line virtualization", vs.lastRenderedLines)
	}
	if _, ok := tt.Find(locales.T("agentSessionCollapse")); !ok {
		t.Fatal("collapse button not rendered on expanded long output")
	}

	// Scroll anchoring: when scrolled away from bottom and older ops get evicted,
	// scroll offset compensates so the visible anchor card does not jump.
	lastBlock.expanded = false
	a.mcp.agentAllScroll.Offset.Y = 4000
	tt.Frame()
	tt.Frame()
	anchorBefore := vs.anchorID
	scrollBefore := a.mcp.agentAllScroll.Offset.Y
	if anchorBefore == "" {
		t.Fatal("expected non-empty virtual scroll anchor")
	}
	conn0 := mcpserver.Connection{ID: "conn-00", Name: "Host 00", Protocol: "ssh", Host: "10.0.0.1", User: "root", Port: 22}
	for i := range 5 {
		opID := fmt.Sprintf("op-new-%d", i)
		at := time.Unix(1700010000+int64(i), 0)
		a.agentActivity(mcpserver.Activity{OperationID: opID, Phase: mcpserver.ActivityStarted, KeyID: "k-codex", KeyName: "codex", Tool: "ssh_exec", Command: "date", Connection: conn0, At: at})
		a.agentActivity(mcpserver.Activity{OperationID: opID, Phase: mcpserver.ActivityFinished, KeyID: "k-codex", KeyName: "codex", Connection: conn0, Status: "completed", At: at})
	}
	tt.Frame()
	if vs.anchorID != anchorBefore {
		t.Fatalf("scroll anchor jumped after evicting 5 older blocks: got %q, want %q", vs.anchorID, anchorBefore)
	}
	if a.mcp.agentAllScroll.Offset.Y >= scrollBefore {
		t.Fatalf("scroll.Y did not shift up to compensate for 5 evicted blocks: before=%v after=%v", scrollBefore, a.mcp.agentAllScroll.Offset.Y)
	}
}

func BenchmarkMCPAgentAllSessions200x2000(b *testing.B) {
	a := seedHeavyAgentSessions(21, 10, 2000)
	// Keep one operation running to include live Spinner animation overhead.
	conn := mcpserver.Connection{ID: "conn-00", Name: "Host 00", Protocol: "ssh", Host: "10.0.0.1", User: "root", Port: 22}
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-live",
		Phase:       mcpserver.ActivityStarted,
		KeyID:       "k-codex",
		KeyName:     "codex",
		Tool:        "ssh_exec",
		Command:     "tail -f /var/log/app.log",
		Connection:  conn,
		At:          time.Unix(1700020000, 0),
	})
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-live",
		Phase:       mcpserver.ActivityOutput,
		KeyID:       "k-codex",
		KeyName:     "codex",
		Connection:  conn,
		Data:        []byte(strings.Repeat("streaming-line-output.example.com\n", 500)),
		At:          time.Unix(1700020001, 0),
	})

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { a.mcpAgentSessionsTab(c) })
	}, 1100, 680)
	tt.Frame()

	b.Run("collapsed_live", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tt.Frame()
		}
		b.ReportMetric(float64(a.mcp.agentAllVirtual.lastRenderedCards), "cards/frame")
		b.ReportMetric(float64(a.mcp.agentAllVirtual.lastRenderedLines), "lines/frame")
	})

	// Expand a 2000-line block and scroll through it continuously to benchmark line virtualization.
	targetBlock := a.agentCache.allItems[len(a.agentCache.allItems)-2].block
	targetBlock.expanded = true
	tt.Frame()
	tt.Frame()
	baseY := max(float32(0), a.mcp.agentAllScroll.Offset.MaxY-20000)

	b.Run("expanded_2000_scroll", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			a.mcp.agentAllScroll.Offset.Y = baseY + float32((i%40)*120)
			tt.Frame()
		}
		b.ReportMetric(float64(a.mcp.agentAllVirtual.lastRenderedCards), "cards/frame")
		b.ReportMetric(float64(a.mcp.agentAllVirtual.lastRenderedLines), "lines/frame")
	})
}
