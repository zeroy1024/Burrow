package vt

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func TestTerminalPaletteAndTruecolorRemainSemantic(t *testing.T) {
	var state TextState
	var output strings.Builder
	for index := range 256 {
		fmt.Fprintf(&output, "\x1b[38;5;%dmx", index)
	}
	output.WriteString("\x1b[38;2;12;34;56mx\x1b[0mx")
	lines, bell := state.Parse(output.String())
	if bell || len(lines) != 1 || len(lines[0]) != 258 {
		t.Fatalf("unexpected parsed output: %d lines, bell=%v", len(lines), bell)
	}
	light, _ := termtheme.Lookup(termtheme.DefaultLight)
	dark, _ := termtheme.Lookup(termtheme.DefaultDark)
	style := TextStyle{}
	for index, run := range lines[0][:256] {
		if run.Foreground.Kind() != ColorPalette || int(run.Foreground.Index()) != index {
			t.Fatalf("color %d lost its palette index: %+v", index, run.Foreground)
		}
		for _, scheme := range []*termtheme.Scheme{light, dark} {
			fg, _ := SpanColors(run, scheme, style)
			if fg != uikit.Color(scheme.Color(index)) {
				t.Fatalf("color %d did not resolve against %s", index, scheme.Name)
			}
		}
	}
	truecolor := lines[0][256]
	if truecolor.Foreground.Kind() != ColorRGB || truecolor.Foreground.RGB() != 0x0c2238 {
		t.Fatalf("truecolor was not preserved: %+v", truecolor.Foreground)
	}
	for _, scheme := range []*termtheme.Scheme{light, dark} {
		fg, _ := SpanColors(truecolor, scheme, style)
		if fg != (ui.Color{R: 12, G: 34, B: 56, A: 255}) {
			t.Fatalf("%s changed truecolor: %+v", scheme.Name, fg)
		}
		fg, _ = SpanColors(lines[0][257], scheme, style)
		if fg != uikit.Color(scheme.Foreground) {
			t.Fatalf("%s did not resolve the default foreground", scheme.Name)
		}
	}
}

func TestTerminalSGRAttributesAcrossLines(t *testing.T) {
	var state TextState
	lines, _ := state.Parse("\x1b[1;2;4;7;31;44mfirst\nsecond\n")
	if len(lines) != 2 || lines[0][0].Foreground.Index() != 1 || lines[0][0].Background.Index() != 4 {
		t.Fatalf("incorrect basic SGR colors: %+v", lines)
	}
	for _, line := range lines {
		run := line[0]
		if !run.Bold || !run.Dim || !run.Underline || !run.Reverse {
			t.Fatalf("attributes did not survive a newline: %+v", run)
		}
	}
	next, _ := state.Parse("next\x1b[22;24;27;39;49mdefault")
	if !next[0][0].Bold || next[0][1] != (TextSpan{Text: "default"}) {
		t.Fatalf("SGR state or reset was lost across calls: %+v", next)
	}
	bright, _ := state.Parse("\x1b[90;107mx\x1b[97;100my")
	if bright[0][0].Foreground.Index() != 8 || bright[0][0].Background.Index() != 15 ||
		bright[0][1].Foreground.Index() != 15 || bright[0][1].Background.Index() != 8 {
		t.Fatalf("incorrect bright SGR colors: %+v", bright)
	}
	invalid, _ := state.Parse("\x1b[38;5;256mA\x1b[48;2;1;2;999mB")
	if invalid[0][0].Foreground.Index() != 15 || invalid[0][1].Background.Index() != 8 {
		t.Fatalf("invalid extended colors changed attributes: %+v", invalid)
	}
}

func TestTerminalBoldDimReverseAndBackground(t *testing.T) {
	scheme, _ := termtheme.Lookup(termtheme.DefaultLight)
	style := TextStyle{BoldIsBright: true}
	run := TextSpan{Foreground: IndexedColor(1), Bold: true}
	fg, _ := SpanColors(run, scheme, style)
	if fg != uikit.Color(scheme.ANSI[9]) {
		t.Fatalf("bold ANSI color did not brighten: %+v", fg)
	}
	bold := color.NRGBA{R: 18, G: 52, B: 86, A: 255}
	scheme.Bold = &bold
	fg, _ = SpanColors(run, scheme, style)
	if fg != uikit.Color(scheme.ANSI[9]) {
		t.Fatalf("theme bold color replaced the bright ANSI foreground: %+v", fg)
	}
	run.Foreground = Color{}
	fg, _ = SpanColors(run, scheme, style)
	if fg != uikit.Color(bold) {
		t.Fatalf("default bold text ignored the theme: %+v", fg)
	}
	run.Background, run.Reverse, run.Dim = IndexedColor(4), true, true
	fg, bg := SpanColors(run, scheme, style)
	if fg != uikit.Color(scheme.ANSI[4]).Alpha(0.5) || bg != uikit.Color(bold) {
		t.Fatalf("reverse and dim resolved incorrectly: fg=%+v bg=%+v", fg, bg)
	}
	for _, source := range []termtheme.BackgroundSource{termtheme.BackgroundScheme, termtheme.BackgroundCard} {
		run = TextSpan{Reverse: true}
		expected := termtheme.TerminalBackground(scheme, theme.Current().Color.Surface.Terminal, source)
		style.Background = uikit.Color(uikit.ResolveTerminalColors(scheme, source, false).Background)
		fg, bg = SpanColors(run, scheme, style)
		if fg != uikit.Color(expected) || bg != uikit.Color(scheme.Foreground) {
			t.Fatalf("reverse did not use background source %s", source)
		}
	}
}

func TestTerminalExplicitColorsOverrideBoldAndLinkDefaults(t *testing.T) {
	scheme, _ := termtheme.Lookup("Nord")
	scheme.Bold = &color.NRGBA{R: 10, G: 20, B: 30, A: 255}
	scheme.Link = &color.NRGBA{R: 40, G: 50, B: 60, A: 255}
	var state TextState
	lines, _ := state.Parse("\x1b[1;31mred\x1b]8;;https://example.com\a\x1b[38;5;200mindexed" +
		"\x1b[38;2;1;2;3mrgb\x1b[39mlink\x1b]8;;\abold\x1b[0mplain")
	spans := Spans(lines[0], scheme, TextStyle{}, 0, 0)
	want := []ui.Color{uikit.Color(scheme.ANSI[1]), uikit.Color(scheme.Color(200)), ui.RGB(1, 2, 3),
		uikit.Color(*scheme.Link), uikit.Color(*scheme.Bold), uikit.Color(scheme.Foreground)}
	if len(spans) != len(want) {
		t.Fatalf("unexpected spans: %+v", spans)
	}
	for i, span := range spans {
		if span.Color != want[i] || span.Underline != (i >= 1 && i <= 3) || (span.Weight == 700) != (i < 5) {
			t.Errorf("unexpected style on %q: %+v, want color %v", span.Text, span, want[i])
		}
	}
}

func TestTerminalOSCLinksAndBell(t *testing.T) {
	var state TextState
	lines, bell := state.Parse("\x1b]8;;https://example.com\alink\x1b[0m stays linked\x1b]8;;\x1b\\ plain\a")
	if !bell || len(lines) != 1 || len(lines[0]) != 3 {
		t.Fatalf("incorrect OSC/BEL parsing: %+v bell=%v", lines, bell)
	}
	if lines[0][0].Link != "https://example.com" || lines[0][1].Link != "https://example.com" ||
		lines[0][2].Link != "" {
		t.Fatalf("OSC link state did not open/reset/close correctly: %+v", lines[0])
	}
	_, bell = state.Parse("\x1b]8;;https://example.com\aquiet\x1b]8;;\a")
	if bell {
		t.Fatal("OSC terminators were treated as activity bells")
	}
	scheme, _ := termtheme.Lookup(termtheme.DefaultLight)
	style := TextStyle{Background: uikit.Color(scheme.Background)}
	spans := Spans(lines[0], scheme, style, 0, 0)
	if !spans[0].Underline || !spans[1].Underline || spans[2].Underline {
		t.Fatalf("link underlines did not follow OSC state: %+v", spans)
	}
	link := color.NRGBA{R: 1, G: 2, B: 3, A: 255}
	scheme.Link = &link
	fg, _ := SpanColors(lines[0][0], scheme, style)
	if fg != uikit.Color(link) {
		t.Fatal("explicit link color was ignored")
	}
}

func TestTerminalSelectionUsesRuneOffsets(t *testing.T) {
	scheme, _ := termtheme.Lookup(termtheme.DefaultLight)
	line := TextLine{
		{Text: "a你b", Foreground: IndexedColor(1)},
		{Text: "好c", Foreground: IndexedColor(2)},
	}
	spans := Spans(line, scheme, TextStyle{Background: uikit.Color(scheme.Background)}, 1, 4)
	if len(spans) != 4 || spans[0].Text != "a" || spans[1].Text != "你b" ||
		spans[2].Text != "好" || spans[3].Text != "c" {
		t.Fatalf("selection split byte offsets instead of rune offsets: %+v", spans)
	}
	for _, index := range []int{1, 2} {
		if spans[index].Color != uikit.Color(scheme.SelectionFg) ||
			spans[index].Background != uikit.Color(scheme.SelectionBg) {
			t.Fatalf("selected span %d did not use the scheme colors", index)
		}
	}
	if spans[0].Color != uikit.Color(scheme.ANSI[1]) || spans[3].Color != uikit.Color(scheme.ANSI[2]) {
		t.Fatal("selection changed colors outside its range")
	}
}

func TestTerminalRichTextPreservesTransparentInks(t *testing.T) {
	scheme, _ := termtheme.Lookup("Nord")
	scheme.ANSI[1].A = 0
	scheme.SelectionFg.A, scheme.SelectionBg.A = 0, 0
	bg := uikit.Color(scheme.Background)
	view := ui.NewTester(func(c *ui.Context) {
		c.Root().Column().Background(bg).TextColor(uikit.Color(scheme.Foreground))
		style := TextStyle{Background: bg}
		RichText(c, Spans(TextLine{{Text: "transparent", Foreground: IndexedColor(1)}}, scheme, style, 0, 0)...)
		RichText(c).Children(func() {
			ui.RichText(c, Spans(TextLine{{Text: "selected"}}, scheme, style, 0, 8)...)
		})
		RichText(c, Spans(TextLine{{Text: "visible"}}, scheme, style, 0, 0)...)
	}, 200, 120)
	view.Frame()
	img := view.Image()
	for _, label := range []string{"transparent", "selected", "visible"} {
		r, ok := view.Find(label)
		if !ok || r.W == 0 || r.H == 0 {
			t.Fatalf("missing %q", label)
		}
		painted := false
		for y := int(math.Ceil(float64(r.Y))); y < int(r.Y+r.H); y++ {
			for x := int(r.X); x < int(r.X+r.W); x++ {
				if img.RGBAAt(x, y) != color.RGBA(scheme.Background) {
					painted = true
				}
			}
		}
		if painted != (label == "visible") {
			t.Errorf("%q painted=%v", label, painted)
		}
	}
}

func TestTextLineSplitBytesAndPlainText(t *testing.T) {
	line := TextLine{
		{Text: "你", Foreground: IndexedColor(2)},
		{Text: "好世界", Foreground: IndexedColor(4)},
	}
	if got := line.Bytes(); got != len("你好世界") {
		t.Fatalf("Bytes() = %d, want %d", got, len("你好世界"))
	}
	chunks := line.SplitBytes(4)
	if len(chunks) != 4 {
		t.Fatalf("SplitBytes(4) produced %d chunks, want 4: %+v", len(chunks), chunks)
	}
	if got := PlainText(chunks); got != "你\n好\n世\n界" {
		t.Fatalf("PlainText(chunks) = %q, want %q", got, "你\n好\n世\n界")
	}
	for i, chunk := range chunks {
		if chunk.Bytes() > 4 {
			t.Fatalf("chunk %d exceeded byte limit: %d", i, chunk.Bytes())
		}
	}
}

func TestScrollStateFollowEnd(t *testing.T) {
	scroll := NewBottomScrollState()
	if scroll.Offset.Y != math.MaxFloat32 {
		t.Fatalf("NewBottomScrollState Y = %v, want MaxFloat32", scroll.Offset.Y)
	}
	scroll.Offset = ui.ScrollState{Y: 80, MaxY: 100}
	scroll.FollowEnd()
	if scroll.Offset.Y != 80 {
		t.Fatalf("FollowEnd moved scrolled-up viewport to %v", scroll.Offset.Y)
	}
	scroll.Offset = ui.ScrollState{Y: 100, MaxY: 100}
	scroll.FollowEnd()
	if scroll.Offset.Y != math.MaxFloat32 {
		t.Fatalf("FollowEnd did not pin bottom viewport: %v", scroll.Offset.Y)
	}
}
