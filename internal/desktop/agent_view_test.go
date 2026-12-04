package desktop

import (
	"image"
	"image/color"
	"testing"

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
	session := &remoteSession{
		agent: &agentView{
			blocks: []*agentBlock{{
				request: mcpserver.Activity{OperationID: "test", Tool: "ssh_exec", Command: "printf"},
				lines: []terminalLine{
					{{Text: first, Foreground: terminalIndexed(1)}},
					{{Text: second}},
				},
			}},
		},
	}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		c.Root().Background(uikit.Color(colors.Background))
		a.agentCards(c, session, scheme, colors)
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
