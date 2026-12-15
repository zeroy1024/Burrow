// Package ansi provides a UI-agnostic ANSI SGR and OSC 8 hyperlink parser
// shared between desktop renderers and cross-language bridge clients (for
// example MCP live AI session transcripts and terminal theme previews).
package ansi

import (
	"image/color"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
)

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
	KindValue  ColorKind `json:"kind,omitempty"`
	IndexValue uint8     `json:"index,omitempty"`
	RGBValue   uint32    `json:"rgb,omitempty"`
}

// IndexedColor returns a 256-color palette reference.
func IndexedColor(index uint8) Color {
	return Color{KindValue: ColorPalette, IndexValue: index}
}

// RGBColor returns a 24-bit SGR truecolor value.
func RGBColor(r, g, b uint8) Color {
	return Color{KindValue: ColorRGB, RGBValue: uint32(r)<<16 | uint32(g)<<8 | uint32(b)}
}

func (c Color) Kind() ColorKind { return c.KindValue }
func (c Color) Index() uint8    { return c.IndexValue }
func (c Color) RGB() uint32     { return c.RGBValue }
func (c Color) IsDefault() bool { return c.KindValue == ColorDefault }

// ResolveNRGBA maps the semantic color against scheme, falling back to defaultColor.
func (c Color) ResolveNRGBA(scheme *termtheme.Scheme, defaultColor color.NRGBA) color.NRGBA {
	switch c.KindValue {
	case ColorPalette:
		return scheme.Color(int(c.IndexValue))
	case ColorRGB:
		return color.NRGBA{R: uint8(c.RGBValue >> 16), G: uint8(c.RGBValue >> 8), B: uint8(c.RGBValue), A: 255}
	}
	return defaultColor
}

// Span is a uniformly styled run of text parsed from terminal or ANSI output.
type Span struct {
	Text       string `json:"text"`
	Foreground Color  `json:"fg,omitzero"`
	Background Color  `json:"bg,omitzero"`
	Bold       bool   `json:"bold,omitempty"`
	Dim        bool   `json:"dim,omitempty"`
	Reverse    bool   `json:"reverse,omitempty"`
	Underline  bool   `json:"underline,omitempty"`
	Link       string `json:"link,omitempty"`
}

// Line is one logical line of styled text spans.
type Line []Span

// Bytes returns the total UTF-8 byte length across all spans in the line.
func (line Line) Bytes() int {
	n := 0
	for _, span := range line {
		n += len(span.Text)
	}
	return n
}

// SplitBytes splits line into UTF-8-safe chunks each at most limit bytes long.
func (line Line) SplitBytes(limit int) []Line {
	if limit <= 0 || line.Bytes() <= limit {
		return []Line{line}
	}
	var out []Line
	var cur Line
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
func PlainText(groups ...[]Line) string {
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

// NeedsOriginalBackground reports whether any styled span depends on the
// original terminal background for contrast.
func NeedsOriginalBackground(lines []Line, scheme *termtheme.Scheme) bool {
	for _, line := range lines {
		for _, span := range line {
			fg := span.Foreground
			if span.Text != "" && (span.Dim || span.Reverse || span.Link != "" && scheme.Link != nil ||
				span.Bold && scheme.Bold != nil || fg.KindValue == ColorRGB ||
				fg.KindValue == ColorPalette && fg.IndexValue >= 16) {
				return true
			}
		}
	}
	return false
}

// State carries SGR and OSC 8 hyperlink attributes across Parse calls.
// Copying State by value produces an independent parser snapshot.
type State struct {
	style Span
}

// Parse parses complete output lines, including SGR and OSC 8 sequences, and
// reports whether an activity bell (BEL outside OSC terminators) occurred.
func (state *State) Parse(text string) ([]Line, bool) {
	lines := []Line{}
	line := Line{}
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
			line = Line{}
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

func (state *State) escape(text string, start int) int {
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

func (state *State) sgr(sequence string) {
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
			state.style = Span{Link: link}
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
