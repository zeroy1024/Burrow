package desktop

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"

	"github.com/egoist/mygo/ui"
)

// agentCards draws an agent's record in its pane: a card for each operation,
// with the request and the output each in a panel of its own.
func (a *app) agentCards(c *ui.Context, session *remoteSession, scheme *termtheme.Scheme, colors uikit.TerminalColors) {
	t := theme.Current()
	view := session.agent
	column := ui.Column(c).FillWidth().MinWidth(0).Gap(t.Space.N10).Selectable()
	if session.contentWidth > 0 {
		column.Width(max(1, session.contentWidth-2*t.C.Pane.ContentSide)).Shrink(0)
	}
	key := agentRecordPaletteKey{theme: t, scheme: scheme, colors: colors}
	cache := ui.Local(column, "agent-record-palette", func() agentRecordPaletteCache {
		return agentRecordPaletteCache{}
	})
	if cache.key != key {
		cache.key, cache.palette = key, newAgentRecordPalette(scheme, colors)
	}
	style := agentRecordStyle{agentRecordPalette: &cache.palette, selected: terminalSelection(column)}
	column.SelectionColor(uikit.Color(style.scheme.SelectionBg))
	column.Children(func() {
		for _, block := range view.blocks {
			running := view.running[block.request.OperationID] == block && !block.queued
			a.agentCard(c, block, running, &style)
		}
	})
	for _, build := range style.selectedParagraphs {
		build()
	}
}

type agentStatusColors struct {
	bg, ink, detail color.NRGBA
}

type agentRecordPaletteKey struct {
	theme  *theme.Theme
	scheme *termtheme.Scheme
	colors uikit.TerminalColors
}

type agentRecordPaletteCache struct {
	key     agentRecordPaletteKey
	palette agentRecordPalette
}

type agentRecordPalette struct {
	scheme               termtheme.Scheme
	background           color.NRGBA
	title, caption, icon color.NRGBA
	cardTint, panelTint  color.NRGBA
	badges               [uikit.ToneMuted + 1]agentStatusColors
}

type agentRecordStyle struct {
	*agentRecordPalette
	selected           map[uint64]ui.SelectedText
	selectedParagraphs []func()
	keyboardFocused    bool
}

func newAgentRecordPalette(scheme *termtheme.Scheme, colors uikit.TerminalColors) agentRecordPalette {
	background := colors.ChromeBackground
	surface := terminalSurface(background)
	alpha := float64(colors.Foreground.A) / 255
	tint := theme.WithAlpha(colors.Foreground, .05*alpha)
	cardBg := theme.Composite(tint, background)
	if colors.Background.A < 255 {
		tint = cardBg
	}
	palette := agentRecordPalette{
		scheme:     *scheme,
		background: background,
		cardTint:   tint,
		panelTint:  theme.WithAlpha(colors.Foreground, .06*alpha),
		title:      theme.EnsureContrast(surface.Color.Text.Primary, cardBg, 4.5),
		caption:    theme.EnsureContrast(surface.Color.Text.Secondary, cardBg, 4.5),
		icon:       theme.EnsureContrast(surface.Color.Icon.Default, cardBg, 3),
	}
	palette.scheme.SelectionBg = theme.Composite(scheme.SelectionBg, cardBg)
	palette.scheme.SelectionFg = theme.EnsureContrast(scheme.SelectionFg, palette.scheme.SelectionBg, 4.5)
	for _, tone := range []uikit.Tone{uikit.ToneMuted, uikit.ToneAccent, uikit.ToneSuccess, uikit.ToneWarning, uikit.ToneDanger} {
		_, text, dot := uikit.BadgeColors(surface, tone)
		badgeBg := theme.Composite(theme.WithAlpha(dot, .16), cardBg)
		palette.badges[tone] = agentStatusColors{
			bg:     badgeBg,
			ink:    theme.EnsureContrast(text, badgeBg, 4.5),
			detail: theme.EnsureContrast(text, cardBg, 4.5),
		}
	}
	return palette
}

func (style *agentRecordStyle) label(c *ui.Context, label string) ui.Element {
	if len(style.selected) == 0 {
		return ui.Text(c, label)
	}
	paragraph := ui.RichText(c)
	style.buildParagraph(paragraph, func(selection ui.SelectedText) {
		if selection.Start < selection.End && strings.HasPrefix(label, selection.Text) {
			spans := appendTerminalSelection(nil, ui.Span{Text: label}, selection.Start, selection.End, &style.scheme)
			ui.RichText(c, spans...)
			return
		}
		ui.Text(c, label)
	})
	return paragraph
}

func (style *agentRecordStyle) buildParagraph(paragraph ui.Element, build func(ui.SelectedText)) {
	if len(style.selected) != 0 {
		// FocusWithin keeps its last descendant when the window loses the
		// keyboard. Check the paragraphs themselves before coloring any
		// selected text, as the focused paragraph can follow other selected text.
		style.keyboardFocused = style.keyboardFocused || paragraph.Focused()
		selection := style.selected[paragraph.ID()]
		if selection.Start < selection.End {
			style.selectedParagraphs = append(style.selectedParagraphs, func() {
				paragraph.Children(func() {
					if !style.keyboardFocused {
						selection = ui.SelectedText{}
					}
					build(selection)
				})
			})
			return
		}
	}
	paragraph.Children(func() { build(ui.SelectedText{}) })
}

func (a *app) agentCard(c *ui.Context, block *agentBlock, running bool, style *agentRecordStyle) {
	t := theme.Current()
	prefs := a.terminal.prefs
	textStyle := terminalTextStyle{background: uikit.Color(style.background), boldIsBright: prefs.BoldIsBright}
	request := block.request
	family := strings.Join(t.Font.Family.Ui, ", ")
	caption := func(text string) ui.Element {
		return style.label(c, text).Font(family).FontSize(t.Font.Size.Caption).TextColor(uikit.Color(style.caption)).SingleLine().Shrink(0)
	}
	// A panel holds terminal text; long lines wrap inside it.
	panel := func(key string, lines []terminalLine) {
		ui.Column(c).Key(key).FillWidth().MinWidth(0).Radius(t.Radius.ControlSm).Background(uikit.Color(style.panelTint)).
			Padding(t.Space.N8, t.Space.N10).Children(func() {
			for _, line := range lines {
				paragraph := ui.RichText(c).FillWidth().MinWidth(0).FixedLineHeight(prefs.LineHeight).Shrink(0)
				style.buildParagraph(paragraph, func(selection ui.SelectedText) {
					ui.RichText(c, terminalSpans(line, &style.scheme, textStyle, selection.Start, selection.End)...)
				})
			}
		})
	}
	ui.Column(c).Key(request.OperationID).FillWidth().MinWidth(0).Radius(t.Radius.Card).Background(uikit.Color(style.cardTint)).
		Padding(t.Space.N10, t.Space.N12, t.Space.N12, t.Space.N12).Gap(t.Space.N8).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
			icon := uikit.IconDocument
			if request.Tool == "ssh_exec" {
				icon = uikit.IconTerminal
			}
			size := t.C.IconButton.IconSizeSm
			ui.Icon(c, uikit.IconSVG(icon)).Size(size, size).TextColor(uikit.Color(style.icon)).Shrink(0)
			style.label(c, mcpActionName(request.Tool)).Font(family).FontSize(t.Font.Size.Footnote).
				FontWeight(t.Font.Weight.Semibold).TextColor(uikit.Color(style.title)).SingleLine().Shrink(0)
			caption(request.At.Local().Format(time.TimeOnly)).FontFeatures("tnum")
			ui.Spacer(c)
			if running {
				style.pill(c, locales.MessageRunning(), uikit.ToneAccent)
			}
			for index, result := range block.results {
				style.pill(c.Key(index), agentResultLabel(result), agentResultTone(result))
				caption(result.elapsed.Round(10 * time.Millisecond).String()).FontFeatures("tnum")
			}
		})
		caption(locales.AgentSessionInput())
		var input []terminalLine
		for line := range strings.SplitSeq(agentRequestText(request), "\n") {
			input = append(input, terminalLine{{Text: line, Bold: true}})
		}
		panel("input", input)
		for index, result := range block.results {
			if result.detail == "" || result.exitCode != nil {
				continue
			}
			text := strings.Join(strings.Fields(agentText(result.detail)), " ")
			style.label(c.Key(index), text).Font(family).FontSize(t.Font.Size.Footnote).
				TextColor(uikit.Color(style.badges[agentResultTone(result)].detail)).FillWidth().MinWidth(0)
		}
		lines := append(block.lines[:len(block.lines):len(block.lines)], block.tail()...)
		if len(lines) == 0 {
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
			caption(locales.AgentSessionOutput())
			if block.dropped > 0 {
				caption(fmt.Sprintf(locales.AgentSessionDropped(), block.dropped))
			}
		})
		panel("output", lines)
	})
}

func agentResultTone(result agentResult) uikit.Tone {
	if code := result.exitCode; code != nil && *code != 0 {
		return uikit.ToneDanger
	}
	switch result.status {
	case "accepted", "validated", "queued", "paused", "interrupted", "cancelled", "skipped":
		return uikit.ToneMuted
	case "running", "waiting", "waiting_user", "cleaning":
		return uikit.ToneAccent
	case "completed":
		return uikit.ToneSuccess
	case "cancel_requested", "cancelling", "intercepted", "partial_intercepted", "partial_failed", "cleanup_pending":
		return uikit.ToneWarning
	default:
		return uikit.ToneDanger
	}
}

func agentResultLabel(result agentResult) string {
	showExit := result.status == "completed" || result.status == "failed"
	if code := result.exitCode; code != nil && showExit {
		return fmt.Sprintf(locales.AgentSessionExit(), *code)
	}
	return mcpStageName(result.status)
}

func (style *agentRecordStyle) pill(c *ui.Context, label string, tone uikit.Tone) {
	t := theme.Current()
	p := t.C.Badge
	colors := style.badges[tone]
	ui.Row(c).Height(p.HeightSm).Shrink(0).Padding(0, p.PaddingXCompact).AlignItems(ui.Center).Radius(p.Radius).
		Background(uikit.Color(colors.bg)).Role(ui.RoleStatus).Label(label).Children(func() {
		style.label(c, label).Font(strings.Join(t.Font.Family.Ui, ", ")).FontSize(p.FontSizeCompact).
			TextColor(uikit.Color(colors.ink)).SingleLine().PassThrough()
	})
}
