package vt

import (
	"image/color"
	"math"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/ansi"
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

type (
	ColorKind = ansi.ColorKind
	Color     = ansi.Color
	TextSpan  = ansi.Span
	TextLine  = ansi.Line
	TextState = ansi.State
)

const (
	ColorDefault = ansi.ColorDefault
	ColorPalette = ansi.ColorPalette
	ColorRGB     = ansi.ColorRGB
)

func IndexedColor(index uint8) Color        { return ansi.IndexedColor(index) }
func RGBColor(r, g, b uint8) Color          { return ansi.RGBColor(r, g, b) }
func PlainText(groups ...[]TextLine) string { return ansi.PlainText(groups...) }
func TranscriptNeedsOriginalBackground(lines []TextLine, scheme *termtheme.Scheme) bool {
	return ansi.NeedsOriginalBackground(lines, scheme)
}

func resolveUIColor(c Color, scheme *termtheme.Scheme, defaultColor ui.Color) ui.Color {
	fallback := color.NRGBA{R: defaultColor.R, G: defaultColor.G, B: defaultColor.B, A: defaultColor.A}
	resolved := c.ResolveNRGBA(scheme, fallback)
	return ui.Color{R: resolved.R, G: resolved.G, B: resolved.B, A: resolved.A}
}

// TextStyle controls how semantic spans resolve against a terminal color scheme.
type TextStyle struct {
	Background   ui.Color
	BoldIsBright bool
}

// SpanColors resolves the rendered foreground and background colors for span.
func SpanColors(span TextSpan, scheme *termtheme.Scheme, style TextStyle) (ui.Color, ui.Color) {
	foreground := span.Foreground
	if span.Bold && style.BoldIsBright && foreground.Kind() == ColorPalette && foreground.Index() < 8 {
		foreground = IndexedColor(foreground.Index() + 8)
	}
	fg := resolveUIColor(foreground, scheme, uikit.Color(scheme.Foreground))
	bg := resolveUIColor(span.Background, scheme, style.Background)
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
		if run.Background.Kind() != ColorDefault || run.Reverse {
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
