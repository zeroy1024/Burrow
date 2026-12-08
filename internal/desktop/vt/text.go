package vt

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

// ScrollState combines native scroll offset tracking with scrollbar presentation state.
type ScrollState struct {
	Offset    ui.ScrollState
	Scrollbar uikit.ScrollbarState
}

// NewBottomScrollState returns a ScrollState pinned to the bottom of its content.
func NewBottomScrollState() ScrollState {
	return ScrollState{Offset: ui.ScrollState{Y: math.MaxFloat32}}
}

// FollowEnd keeps the scroll position pinned to the bottom when already at the end.
func (s *ScrollState) FollowEnd() {
	if s.Offset.Y >= s.Offset.MaxY {
		s.Offset.Y = math.MaxFloat32
	}
}

// PaneScrollbar attaches a terminal pane scrollbar positioned between the pane
// header and status bar.
func PaneScrollbar(c *ui.Context, frame, output ui.Element, state *ScrollState, label string, surface *theme.Theme, input func(ui.InputEvent) bool) {
	uikit.Scrollbars(c, frame, output, &state.Offset, uikit.ScrollbarProps{
		Label:  label,
		State:  &state.Scrollbar,
		Top:    surface.Size.PaneHeader,
		Bottom: surface.Size.PaneStatusBar,
		Color:  uikit.Color(surface.Color.Status.Scrollbar),
		Input:  input,
	})
}

// ColorKind identifies how a Color was specified in ANSI SGR output.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorPalette
	ColorRGB
)

// Color retains its semantic source so changing the scheme also recolors history.
// RGB stores only SGR truecolor input, never a resolved palette entry.
type Color struct {
	kind  ColorKind
	index uint8
	rgb   uint32
}

// IndexedColor returns a 256-color palette reference.
func IndexedColor(index uint8) Color {
	return Color{kind: ColorPalette, index: index}
}

// RGBColor returns a 24-bit SGR truecolor value.
func RGBColor(r, g, b uint8) Color {
	return Color{kind: ColorRGB, rgb: uint32(r)<<16 | uint32(g)<<8 | uint32(b)}
}

func (c Color) Kind() ColorKind { return c.kind }
func (c Color) Index() uint8    { return c.index }
func (c Color) RGB() uint32     { return c.rgb }
func (c Color) IsDefault() bool { return c.kind == ColorDefault }

// Resolve maps the semantic color against scheme, falling back to defaultColor.
func (c Color) Resolve(scheme *termtheme.Scheme, defaultColor ui.Color) ui.Color {
	switch c.kind {
	case ColorPalette:
		return uikit.Color(scheme.Color(int(c.index)))
	case ColorRGB:
		return ui.Color{R: uint8(c.rgb >> 16), G: uint8(c.rgb >> 8), B: uint8(c.rgb), A: 255}
	}
	return defaultColor
}

// TextSpan is a uniformly styled run of text parsed from terminal or ANSI output.
type TextSpan struct {
	Text                   string
	Foreground, Background Color
	Bold, Dim, Reverse     bool
	Underline              bool
	Link                   string
}

// TextLine is one logical line of styled text spans.
type TextLine []TextSpan

// Bytes returns the total UTF-8 byte length across all spans in the line.
func (line TextLine) Bytes() int {
	n := 0
	for _, span := range line {
		n += len(span.Text)
	}
	return n
}

// SplitBytes splits line into UTF-8-safe chunks each at most limit bytes long.
func (line TextLine) SplitBytes(limit int) []TextLine {
	if limit <= 0 || line.Bytes() <= limit {
		return []TextLine{line}
	}
	var out []TextLine
	var cur TextLine
	curBytes := 0
	flushLine := func() {
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
			curBytes = 0
		}
	}
	for _, span := range line {
		for len(span.Text) > 0 {
			avail := limit - curBytes
			if avail <= 0 {
				flushLine()
				avail = limit
			}
			if len(span.Text) <= avail {
				cur = append(cur, span)
				curBytes += len(span.Text)
				break
			}
			cut := avail
			for cut > 0 && !utf8.RuneStart(span.Text[cut]) {
				cut--
			}
			if cut == 0 {
				if curBytes > 0 {
					flushLine()
					continue
				}
				_, cut = utf8.DecodeRuneInString(span.Text)
			}
			part := span
			part.Text = span.Text[:cut]
			cur = append(cur, part)
			curBytes += cut
			span.Text = span.Text[cut:]
			if curBytes >= limit {
				flushLine()
			}
		}
	}
	flushLine()
	return out
}

// PlainText joins the raw text of one or more line slices separated by newlines.
func PlainText(groups ...[]TextLine) string {
	var b strings.Builder
	first := true
	for _, group := range groups {
		for _, line := range group {
			if !first {
				b.WriteByte('\n')
			}
			first = false
			for _, span := range line {
				b.WriteString(span.Text)
			}
		}
	}
	return b.String()
}

// TranscriptNeedsOriginalBackground reports whether any styled span depends on
// the original terminal background for contrast (dim, reverse, truecolor,
// extended palette, or explicit bold/link colors).
func TranscriptNeedsOriginalBackground(lines []TextLine, scheme *termtheme.Scheme) bool {
	for _, line := range lines {
		for _, span := range line {
			fg := span.Foreground
			if span.Text != "" && (span.Dim || span.Reverse || span.Link != "" && scheme.Link != nil ||
				span.Bold && scheme.Bold != nil || fg.kind == ColorRGB ||
				fg.kind == ColorPalette && fg.index >= 16) {
				return true
			}
		}
	}
	return false
}

// TextState carries SGR and OSC 8 hyperlink attributes across Parse calls.
// Copying TextState by value produces an independent parser snapshot.
type TextState struct {
	style TextSpan
}

// Parse parses complete output lines, including SGR and OSC 8 sequences, and
// reports whether an activity bell (BEL outside OSC terminators) occurred.
func (state *TextState) Parse(text string) ([]TextLine, bool) {
	lines := []TextLine{}
	line := TextLine{}
	var pending strings.Builder
	bell := false
	flush := func() {
		if pending.Len() == 0 {
			return
		}
		span := state.style
		span.Text = pending.String()
		line = append(line, span)
		pending.Reset()
	}
	ended := strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	for i := 0; i < len(text); {
		switch text[i] {
		case '\n':
			flush()
			lines = append(lines, line)
			line = TextLine{}
			i++
		case '\a':
			bell = true
			i++
		case '\r':
			i++
		case '\x1b':
			flush()
			i = state.escape(text, i)
		default:
			pending.WriteByte(text[i])
			i++
		}
	}
	flush()
	if len(line) > 0 || strings.ContainsRune(text, '\n') || ended {
		lines = append(lines, line)
	}
	return lines, bell
}

func (state *TextState) escape(text string, start int) int {
	if start+1 >= len(text) {
		return len(text)
	}
	switch text[start+1] {
	case '[':
		for end := start + 2; end < len(text); end++ {
			if text[end] >= 0x40 && text[end] <= 0x7e {
				if text[end] == 'm' {
					state.sgr(text[start+2 : end])
				}
				return end + 1
			}
		}
	case ']':
		for end := start + 2; end < len(text); end++ {
			length := 0
			if text[end] == '\a' {
				length = 1
			}
			if text[end] == '\x1b' && end+1 < len(text) && text[end+1] == '\\' {
				length = 2
			}
			if length != 0 {
				if command, ok := strings.CutPrefix(text[start+2:end], "8;"); ok {
					if _, link, ok := strings.Cut(command, ";"); ok {
						state.style.Link = link
					}
				}
				return end + length
			}
		}
	default:
		return start + 2
	}
	return len(text)
}

func (state *TextState) sgr(sequence string) {
	parts := strings.Split(sequence, ";")
	values := make([]int, len(parts))
	for i, part := range parts {
		if part == "" {
			continue
		}
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return
		}
		values[i] = value
	}
	for i := 0; i < len(values); i++ {
		value := values[i]
		switch {
		case value == 0:
			link := state.style.Link
			state.style = TextSpan{Link: link}
		case value == 1:
			state.style.Bold = true
		case value == 2:
			state.style.Dim = true
		case value == 4:
			state.style.Underline = true
		case value == 7:
			state.style.Reverse = true
		case value == 22:
			state.style.Bold, state.style.Dim = false, false
		case value == 24:
			state.style.Underline = false
		case value == 27:
			state.style.Reverse = false
		case value == 39:
			state.style.Foreground = Color{}
		case value == 49:
			state.style.Background = Color{}
		case value >= 30 && value <= 37:
			state.style.Foreground = IndexedColor(uint8(value - 30))
		case value >= 40 && value <= 47:
			state.style.Background = IndexedColor(uint8(value - 40))
		case value >= 90 && value <= 97:
			state.style.Foreground = IndexedColor(uint8(value - 90 + 8))
		case value >= 100 && value <= 107:
			state.style.Background = IndexedColor(uint8(value - 100 + 8))
		case value == 38 || value == 48:
			c, consumed, valid := extendedColor(values[i+1:])
			i += consumed
			if valid {
				if value == 38 {
					state.style.Foreground = c
				} else {
					state.style.Background = c
				}
			}
		}
	}
}

func extendedColor(values []int) (Color, int, bool) {
	if len(values) == 0 {
		return Color{}, 0, false
	}
	switch values[0] {
	case 5:
		if len(values) < 2 {
			return Color{}, len(values), false
		}
		if values[1] > 255 {
			return Color{}, 2, false
		}
		return IndexedColor(uint8(values[1])), 2, true
	case 2:
		if len(values) < 4 {
			return Color{}, len(values), false
		}
		if values[1] > 255 || values[2] > 255 || values[3] > 255 {
			return Color{}, 4, false
		}
		return RGBColor(uint8(values[1]), uint8(values[2]), uint8(values[3])), 4, true
	}
	return Color{}, 1, false
}

// TextStyle controls how semantic spans resolve against a terminal color scheme.
type TextStyle struct {
	Background   ui.Color
	BoldIsBright bool
}

// SpanColors resolves the rendered foreground and background colors for span.
func SpanColors(span TextSpan, scheme *termtheme.Scheme, style TextStyle) (ui.Color, ui.Color) {
	foreground := span.Foreground
	if span.Bold && style.BoldIsBright && foreground.kind == ColorPalette && foreground.index < 8 {
		foreground.index += 8
	}
	fg := foreground.Resolve(scheme, uikit.Color(scheme.Foreground))
	bg := span.Background.Resolve(scheme, style.Background)
	if span.Bold && scheme.Bold != nil {
		fg = uikit.Color(*scheme.Bold)
	}
	if span.Link != "" && scheme.Link != nil {
		fg = uikit.Color(*scheme.Link)
	}
	if span.Reverse {
		fg, bg = bg, fg
	}
	if span.Dim {
		fg = fg.Alpha(0.5)
	}
	return fg, bg
}

// Spans converts line into ui.Span values using scheme and style, highlighting
// the half-open rune selection range [start, end).
func Spans(line TextLine, scheme *termtheme.Scheme, style TextStyle, start, end int) []ui.Span {
	spans := make([]ui.Span, 0, len(line))
	at := 0
	for _, run := range line {
		fg, bg := SpanColors(run, scheme, style)
		span := ui.Span{
			Text:      run.Text,
			Color:     fg,
			Underline: run.Underline || run.Link != "",
		}
		if run.Background.kind != ColorDefault || run.Reverse {
			span.Background = bg
		}
		if run.Bold {
			span.Weight = 700
		}
		length := utf8.RuneCountInString(run.Text)
		from, to := max(0, start-at), min(length, end-at)
		spans = AppendSelection(spans, span, from, to, scheme)
		at += length
	}
	return spans
}

// AppendSelection splits span along the half-open rune range [from, to) and
// applies scheme's selection colors to the selected segment.
func AppendSelection(spans []ui.Span, span ui.Span, from, to int, scheme *termtheme.Scheme) []ui.Span {
	if from >= to {
		return append(spans, span)
	}
	runes := []rune(span.Text)
	if from > 0 {
		before := span
		before.Text = string(runes[:from])
		spans = append(spans, before)
	}
	selected := span
	selected.Text = string(runes[from:to])
	selected.Color = uikit.Color(scheme.SelectionFg)
	selected.Background = uikit.Color(scheme.SelectionBg)
	spans = append(spans, selected)
	if to < len(runes) {
		after := span
		after.Text = string(runes[to:])
		spans = append(spans, after)
	}
	return spans
}

// Selection returns the currently selected text ranges keyed by paragraph ID
// when scope owns keyboard focus, or nil otherwise.
func Selection(scope ui.Element) map[uint64]ui.SelectedText {
	if !scope.FocusWithin() {
		return nil
	}
	parts := scope.SelectedTexts()
	selected := make(map[uint64]ui.SelectedText, len(parts))
	for _, part := range parts {
		selected[part.ID] = part
	}
	return selected
}
