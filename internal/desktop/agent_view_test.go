package desktop

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func TestAgentRecordStatusColorsFollowActualCardBackground(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scheme     string
		background color.NRGBA
	}{
		{name: "light", scheme: termtheme.DefaultLight},
		{name: "dark", scheme: termtheme.DefaultDark},
		{name: "card background override", scheme: "Nord", background: theme.Hex("#7a7a7a")},
		{name: "translucent terminal card", scheme: "Nord", background: theme.Hex("#14141622")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme, ok := termtheme.Lookup(tc.scheme)
			if !ok {
				t.Fatalf("missing scheme %q", tc.scheme)
			}
			colors := uikit.ResolveTerminalColors(scheme, termtheme.BackgroundScheme, true)
			if tc.background.A > 0 {
				colors = colors.WithBackground(tc.background, true)
			}
			style := newAgentRecordPalette(scheme, colors)
			cardBg := theme.Composite(style.cardTint, colors.ChromeBackground)
			if colors.Background.A != 255 && style.cardTint.A != 255 {
				t.Fatal("text panels over a translucent shell need a predictable backing")
			}
			if contrast := theme.Contrast(style.caption, cardBg); contrast < 4.5 {
				t.Errorf("caption contrast = %.2f, want at least 4.5", contrast)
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
					pill := style.badges[gotTone]
					if contrast := theme.Contrast(pill.ink, pill.bg); contrast < 4.5 {
						t.Errorf("pill contrast = %.2f, want at least 4.5", contrast)
					}
					if contrast := theme.Contrast(pill.detail, cardBg); contrast < 4.5 {
						t.Errorf("detail contrast = %.2f, want at least 4.5", contrast)
					}
				})
			}
		})
	}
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
			for _, tone := range []uikit.Tone{uikit.ToneMuted, uikit.ToneAccent, uikit.ToneSuccess, uikit.ToneWarning, uikit.ToneDanger} {
				pill := palette.badges[tone]
				if contrast := theme.Contrast(pill.ink, pill.bg); contrast < 4.5 {
					t.Errorf("native tone %v pill contrast = %.2f, want at least 4.5", tone, contrast)
				}
				if contrast := theme.Contrast(pill.detail, pill.bg); contrast < 4.5 {
					t.Errorf("native tone %v detail contrast = %.2f, want at least 4.5", tone, contrast)
				}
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
	colors := uikit.ResolveTerminalColors(scheme, termtheme.BackgroundScheme, true)
	a := new(app)
	a.terminal.prefs = termtheme.DefaultPrefs()
	viewRecord := &agentView{
		blocks: []*agentBlock{{
			request: mcpserver.Activity{OperationID: "test", Tool: "ssh_exec", Command: "printf"},
			lines: []terminalLine{
				{{Text: first, Foreground: terminalIndexed(1)}},
				{{Text: second}},
			},
		}},
	}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		c.Root().Background(uikit.Color(colors.Background))
		a.agentCards(c, viewRecord, 0, scheme, colors)
	}, 600, 300)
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
	if !hasColor(firstLine, scheme.SelectionFg) || !hasColor(secondLine, scheme.SelectionFg) {
		t.Fatal("selected output did not render the scheme's selection foreground")
	}
	view.SetFocused(false)
	if hasColor(firstLine, scheme.SelectionBg) || !hasColor(firstLine, scheme.Color(1)) {
		t.Fatal("losing the keyboard while still drawn active did not hide the selection")
	}
	view.SetFocused(true)
	if !hasColor(firstLine, scheme.SelectionFg) {
		t.Fatal("keyboard focus did not restore the selection foreground")
	}
	view.SetWindowActive(false)
	if !hasColor(firstLine, scheme.SelectionFg) {
		t.Fatal("inactive appearance hid the selection while the keyboard remained focused")
	}
	view.SetWindowActive(true)
	view.SetClipboard("")
	view.Key(ui.Cmd, ui.KeyC)
	if got, want := view.Clipboard(), first+"\n"+second; got != want {
		t.Fatalf("copied after restoring focus %q, want %q", got, want)
	}

	caption := locales.AgentSessionOutput()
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
	if !hasColor(captionBox, scheme.SelectionBg) {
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
	if _, ok := emptyView.Find(locales.AgentSessionsEmptyTitle()); !ok {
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
	if _, ok := tabView.Find(locales.AgentSessionsAllActivity()); !ok {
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
