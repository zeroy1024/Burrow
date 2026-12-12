package mcpview

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app/mcp"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
)

type stubShellActions struct {
	section      host.Section
	toasts       []host.Toast
	invalidated  int
	revealedID   string
	runOnUICount int
}

func (s *stubShellActions) Invalidate()                    { s.invalidated++ }
func (s *stubShellActions) RunOnUI(fn func())              { s.runOnUICount++; fn() }
func (s *stubShellActions) ShowToast(t host.Toast)         { s.toasts = append(s.toasts, t) }
func (s *stubShellActions) OpenHostSession(string)         {}
func (s *stubShellActions) OpenFileSession(string)         {}
func (s *stubShellActions) RevealAgentSession(id string)   { s.revealedID = id }
func (s *stubShellActions) SwitchSection(sec host.Section) { s.section = sec }
func (s *stubShellActions) CurrentSection() host.Section   { return s.section }
func (s *stubShellActions) RequestQuit()                   {}
func (s *stubShellActions) AnyModalOpen() bool             { return false }

func TestAgentRecordStatusColorsFollowActualCardBackground(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		scheme string
	}{
		{name: "light app with a dark terminal", scheme: "Dracula"},
		{name: "dark app with a light terminal", dark: true, scheme: termtheme.DefaultLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := theme.ForAppearance(tc.dark)
			scheme := termtheme.Resolve(termtheme.Fixed(tc.scheme), s.IsDark)
			colors := uikit.ResolveTerminalColors(scheme, termtheme.BackgroundScheme, false)
			var surfaces vt.SurfaceCache
			palette := newAgentRecordPalette(s, surfaces.Surface(colors.Background), scheme, colors)
			if contrast := theme.Contrast(palette.caption, s.Color.Surface.Card); contrast < 4.5 {
				t.Errorf("timeline caption contrast = %.2f, want at least 4.5", contrast)
			}
			if contrast := theme.Contrast(palette.panelCaption, palette.tagBg); contrast < 4.5 {
				t.Errorf("record section label contrast = %.2f, want at least 4.5", contrast)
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

func TestAgentRecordTracksTerminalSchemeAndBackground(t *testing.T) {
	previous := termtheme.Current()
	t.Cleanup(func() { termtheme.Set(previous) })
	prefs := termtheme.DefaultPrefs()
	v := New(Deps{TermPrefs: func() termtheme.Prefs { return prefs }})
	items := []agentCardItem{{block: &agentBlock{
		request: mcp.Activity{OperationID: "themed-record", Tool: "ssh_exec", Command: "echo sample"},
		lines:   []vt.TextLine{{{Text: "themed sample output"}}},
	}}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.agentCardList(c, items, 600, v.feedScheme(v.theme(), nil))
	}, 600, 360)

	checkBackground := func(want color.NRGBA) {
		t.Helper()
		view.Frame()
		line, ok := view.Find("themed sample output")
		if !ok {
			t.Fatal("sample output not rendered")
		}
		got := color.NRGBAModel.Convert(view.Image().At(int(line.X+line.W-3), int(line.Y+line.H/2)))
		if got != want {
			t.Fatalf("output background = %v, want %v", got, want)
		}
	}
	for _, name := range []string{"Dracula", "Nord"} {
		scheme := termtheme.Apply(termtheme.Fixed(name), false)
		checkBackground(scheme.Background)
	}
	prefs.Background = termtheme.BackgroundCard
	checkBackground(uikit.ResolveTerminalColors(termtheme.Current(), prefs.Background, false).Background)
}

func TestAgentRecordSelectionPreservesANSIAndCopiesAcrossParagraphs(t *testing.T) {
	const first, second = "MMMM 色", "Mundo 世界"
	const scale = 2
	scheme, ok := termtheme.Lookup("Nord")
	if !ok {
		t.Fatal("missing Nord scheme")
	}
	colors := uikit.ResolveTerminalColors(scheme, termtheme.BackgroundScheme, false)
	var surfaces vt.SurfaceCache
	palette := newAgentRecordPalette(theme.Current(), surfaces.Surface(colors.Background), scheme, colors)
	v := New(Deps{
		TermPrefs: func() termtheme.Prefs { return termtheme.DefaultPrefs() },
	})
	items := []agentCardItem{{
		block: &agentBlock{
			request: mcp.Activity{OperationID: "test", Tool: "ssh_exec", Command: "printf"},
			lines: []vt.TextLine{
				{{Text: first, Foreground: vt.IndexedColor(1)}},
				{{Text: second}},
			},
		},
	}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		c.Root().Background(uikit.Color(theme.Current().Color.Surface.Card))
		v.agentCardList(c, items, 0, scheme)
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

func newActivityFeed(t testing.TB, deps Deps) (*View, *mcp.ActivityStore) {
	t.Helper()
	core, controller := bootAppAndMCPController(t)
	deps.App, deps.MCP = core, controller
	return New(deps), controller.Activity()
}

func TestMCPAgentSessionsTabRendersSessionsAndAllActivity(t *testing.T) {
	shell := &stubShellActions{section: host.SectionMCP}
	v, activity := newActivityFeed(t, Deps{
		Host:      shell,
		TermPrefs: func() termtheme.Prefs { return termtheme.DefaultPrefs() },
	})
	v.SetTab(TabSessions)

	emptyView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.agentSessionsTab(c) })
	}, 900, 560)
	if _, ok := emptyView.Find(locales.T("agentSessionsEmptyTitle")); !ok {
		t.Fatal("empty state title not rendered when no AI sessions exist")
	}

	t0 := time.Unix(1700000200, 0)
	activity.Record(mcp.Activity{
		OperationID: "op-a",
		Phase:       mcp.ActivityStarted,
		KeyID:       "k1",
		KeyName:     "ops-bot",
		Tool:        "ssh_exec",
		Command:     "uptime",
		Connection:  mcp.ConnectionInfo{ID: "c1", Name: "web-01", Host: "10.0.0.1", User: "root", Port: 22},
		At:          t0,
	})
	activity.Record(mcp.Activity{
		OperationID: "op-b",
		Phase:       mcp.ActivityStarted,
		KeyID:       "k2",
		KeyName:     "sync-bot",
		Tool:        "files_list",
		Path:        "/srv/app",
		Connection:  mcp.ConnectionInfo{ID: "c2", Name: "files-01", Protocol: "sftp", Host: "10.0.0.2", User: "deploy", Port: 22},
		At:          t0.Add(time.Second),
	})

	tabView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.agentSessionsTab(c) })
	}, 960, 600)
	if _, ok := tabView.Find(locales.T("agentSessionsAllActivity")); !ok {
		t.Fatal("all live activity row not rendered when multiple AI sessions exist")
	}
	if _, ok := tabView.Find("/srv/app"); !ok {
		t.Fatal("latest AI session card input not rendered")
	}

	v.state.selectedAgentID = AllSessionsID
	allView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.agentSessionsTab(c) })
	}, 960, 600)
	if _, ok := allView.Find("uptime"); !ok {
		t.Fatal("all activity stream did not include first session command")
	}
	if _, ok := allView.Find("/srv/app"); !ok {
		t.Fatal("all activity stream did not include second session path")
	}
}

func TestAgentActivityTogglePopoverRevealsMCPSession(t *testing.T) {
	shell := &stubShellActions{section: host.SectionSSH}
	v, activity := newActivityFeed(t, Deps{
		Host:      shell,
		TermPrefs: func() termtheme.Prefs { return termtheme.DefaultPrefs() },
	})

	activity.Record(mcp.Activity{
		OperationID: "op-pop",
		Phase:       mcp.ActivityStarted,
		KeyID:       "k1",
		KeyName:     "ops-bot",
		Tool:        "ssh_exec",
		Command:     "ls",
		Connection:  mcp.ConnectionInfo{ID: "c1", Name: "edge-01", Host: "10.0.0.5", User: "admin", Port: 22},
		At:          time.Unix(1700000300, 0),
	})

	v.agentPopoverOpen = true
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Row(c).Fill().Justify(ui.End).AlignItems(ui.Start).Padding(8).Children(func() {
			v.RenderAgentPopover(c)
		})
	}, 640, 420)

	if _, ok := view.Find("edge-01"); !ok {
		t.Fatal("AI session popover did not render the active session row")
	}
	view.Click("edge-01")
	if shell.section != host.SectionMCP || v.ActiveTab() != TabSessions {
		t.Fatalf("clicking popover row landed on section=%v tab=%d, want MCP AI sessions", shell.section, v.ActiveTab())
	}
	if v.agentPopoverOpen {
		t.Fatal("popover remained open after selecting a session")
	}
}

func seedHeavyAgentSessions(t testing.TB, sessions, opsPerSession, linesPerOp int) (*View, *mcp.ActivityStore) {
	shell := &stubShellActions{section: host.SectionMCP}
	v, activity := newActivityFeed(t, Deps{
		Host:      shell,
		TermPrefs: func() termtheme.Prefs { return termtheme.DefaultPrefs() },
	})
	v.SetTab(TabSessions)
	v.state.selectedAgentID = AllSessionsID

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
		conn := mcp.ConnectionInfo{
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
			activity.Record(mcp.Activity{
				OperationID: opID,
				Phase:       mcp.ActivityStarted,
				KeyID:       "k-codex",
				KeyName:     "codex",
				Tool:        "ssh_exec",
				Command:     fmt.Sprintf("cat /etc/domains-%04d.txt", opSeq),
				Connection:  conn,
				At:          at,
			})
			activity.Record(mcp.Activity{
				OperationID: opID,
				Phase:       mcp.ActivityOutput,
				KeyID:       "k-codex",
				KeyName:     "codex",
				Connection:  conn,
				Data:        outputBytes,
				At:          at.Add(10 * time.Millisecond),
			})
			activity.Record(mcp.Activity{
				OperationID: opID,
				Phase:       mcp.ActivityFinished,
				KeyID:       "k-codex",
				KeyName:     "codex",
				Connection:  conn,
				Status:      "completed",
				ExitCode:    &exitZero,
				At:          at.Add(20 * time.Millisecond),
			})
		}
	}
	v.syncActivity()
	return v, activity
}

func TestAgentFeedVirtualizesCardsCollapsesAndVirtualizesExpandedLines(t *testing.T) {
	// 21 sessions × 10 ops = 210 total ops (trimmed to 200 in All Live Activity),
	// each with 2000 output lines = 400,000 lines in the feed.
	v, activity := seedHeavyAgentSessions(t, 21, 10, 2000)

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.agentSessionsTab(c) })
	}, 1100, 680)
	// Let bounds stabilize across a second frame.
	tt.Frame()

	if len(v.agentCache.allItems) != agentBlockLimit {
		t.Fatalf("allItems = %d, want %d", len(v.agentCache.allItems), agentBlockLimit)
	}
	vs := &v.state.agentAllVirtual
	if vs.lastRenderedCards <= 0 || vs.lastRenderedCards > 12 {
		t.Fatalf("collapsed virtual feed rendered %d cards, want 1..12 out of 200", vs.lastRenderedCards)
	}
	if vs.lastRenderedLines <= 0 || vs.lastRenderedLines > 260 {
		t.Fatalf("collapsed virtual feed rendered %d lines, want 1..260 out of 400,000", vs.lastRenderedLines)
	}

	// Steady frames reuse the cached sorted allItems slice without rebuilding.
	firstItemPtr := &v.agentCache.allItems[0]
	tt.Frame()
	if &v.agentCache.allItems[0] != firstItemPtr {
		t.Fatal("allItems cache rebuilt on steady frame without agentRev change")
	}

	// Copy still produces all 2000 lines even while the block is collapsed.
	lastBlock := v.agentCache.allItems[len(v.agentCache.allItems)-1].block
	if lastBlock.expanded {
		t.Fatal("2000-line block should start collapsed")
	}
	plain := agentBlockPlainText(lastBlock.lines, lastBlock.tailLines)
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
	v.state.agentAllScroll.Offset.Y = 4000
	tt.Frame()
	tt.Frame()
	anchorBefore := vs.anchorID
	scrollBefore := v.state.agentAllScroll.Offset.Y
	if anchorBefore == "" {
		t.Fatal("expected non-empty virtual scroll anchor")
	}
	conn0 := mcp.ConnectionInfo{ID: "conn-00", Name: "Host 00", Protocol: "ssh", Host: "10.0.0.1", User: "root", Port: 22}
	for i := range 5 {
		opID := fmt.Sprintf("op-new-%d", i)
		at := time.Unix(1700010000+int64(i), 0)
		activity.Record(mcp.Activity{OperationID: opID, Phase: mcp.ActivityStarted, KeyID: "k-codex", KeyName: "codex", Tool: "ssh_exec", Command: "date", Connection: conn0, At: at})
		activity.Record(mcp.Activity{OperationID: opID, Phase: mcp.ActivityFinished, KeyID: "k-codex", KeyName: "codex", Connection: conn0, Status: "completed", At: at})
	}
	tt.Frame()
	if vs.anchorID != anchorBefore {
		t.Fatalf("scroll anchor jumped after evicting 5 older blocks: got %q, want %q", vs.anchorID, anchorBefore)
	}
	if v.state.agentAllScroll.Offset.Y >= scrollBefore {
		t.Fatalf("scroll.Y did not shift up to compensate for 5 evicted blocks: before=%v after=%v", scrollBefore, v.state.agentAllScroll.Offset.Y)
	}
}

func BenchmarkMCPAgentAllSessions200x2000(b *testing.B) {
	v, activity := seedHeavyAgentSessions(b, 21, 10, 2000)
	// Keep one operation running to include live Spinner animation overhead.
	conn := mcp.ConnectionInfo{ID: "conn-00", Name: "Host 00", Protocol: "ssh", Host: "10.0.0.1", User: "root", Port: 22}
	activity.Record(mcp.Activity{
		OperationID: "op-live",
		Phase:       mcp.ActivityStarted,
		KeyID:       "k-codex",
		KeyName:     "codex",
		Tool:        "ssh_exec",
		Command:     "tail -f /var/log/app.log",
		Connection:  conn,
		At:          time.Unix(1700020000, 0),
	})
	activity.Record(mcp.Activity{
		OperationID: "op-live",
		Phase:       mcp.ActivityOutput,
		KeyID:       "k-codex",
		KeyName:     "codex",
		Connection:  conn,
		Data:        []byte(strings.Repeat("streaming-line-output.example.com\n", 500)),
		At:          time.Unix(1700020001, 0),
	})

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.agentSessionsTab(c) })
	}, 1100, 680)
	tt.Frame()

	b.Run("collapsed_live", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tt.Frame()
		}
		b.ReportMetric(float64(v.state.agentAllVirtual.lastRenderedCards), "cards/frame")
		b.ReportMetric(float64(v.state.agentAllVirtual.lastRenderedLines), "lines/frame")
	})

	// Expand a 2000-line block and scroll through it continuously to benchmark line virtualization.
	targetBlock := v.agentCache.allItems[len(v.agentCache.allItems)-2].block
	targetBlock.expanded = true
	tt.Frame()
	tt.Frame()
	baseY := max(float32(0), v.state.agentAllScroll.Offset.MaxY-20000)

	b.Run("expanded_2000_scroll", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			v.state.agentAllScroll.Offset.Y = baseY + float32((i%40)*120)
			tt.Frame()
		}
		b.ReportMetric(float64(v.state.agentAllVirtual.lastRenderedCards), "cards/frame")
		b.ReportMetric(float64(v.state.agentAllVirtual.lastRenderedLines), "lines/frame")
	})
}
