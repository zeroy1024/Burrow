package vt

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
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
	if fg != uikit.Color(bold) {
		t.Fatalf("explicit bold color was ignored: %+v", fg)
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

func TestTranscriptNeedsOriginalBackground(t *testing.T) {
	scheme, _ := termtheme.Lookup(termtheme.DefaultDark)
	plain := []TextLine{{{Text: "ok", Foreground: IndexedColor(2)}}}
	if TranscriptNeedsOriginalBackground(plain, scheme) {
		t.Fatal("basic ANSI foreground should not force original background")
	}
	cases := []struct {
		name string
		span TextSpan
	}{
		{"dim", TextSpan{Text: "x", Dim: true}},
		{"reverse", TextSpan{Text: "x", Reverse: true}},
		{"extended palette", TextSpan{Text: "x", Foreground: IndexedColor(200)}},
		{"truecolor", TextSpan{Text: "x", Foreground: RGBColor(10, 20, 30)}},
	}
	for _, tc := range cases {
		if !TranscriptNeedsOriginalBackground([]TextLine{{tc.span}}, scheme) {
			t.Errorf("%s should require original background", tc.name)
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
