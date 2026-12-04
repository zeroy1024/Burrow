package uikit

import (
	"image/color"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type TerminalColors struct {
	Background, ChromeBackground               color.NRGBA
	Foreground, Selection, SelectionForeground color.NRGBA
	ProgramColors                              bool
}

func ResolveTerminalColors(scheme *termtheme.Scheme, source termtheme.BackgroundSource, translucent bool) TerminalColors {
	background := termtheme.TerminalBackground(scheme, theme.Current().Color.Surface.Terminal, source)
	colors := TerminalColors{Foreground: scheme.Foreground, Selection: scheme.SelectionBg, SelectionForeground: scheme.SelectionFg}
	return colors.WithBackground(background, translucent)
}

// WithBackground lets the canvas retain its transparency over the window. The
// controls use a stable backing with the pane color composited over the shell.
func (c TerminalColors) WithBackground(background color.NRGBA, translucent bool) TerminalColors {
	c.ChromeBackground = theme.Composite(background, theme.Current().C.Window.Bg)
	c.Background = background
	if !translucent {
		c.Background = c.ChromeBackground
	}
	return c
}

func TerminalPaneCard(c *ui.Context, radius float32, colors TerminalColors, composite bool) ui.Element {
	frame := ui.Box(c).Key("card-frame").Absolute().Top(0).Right(0).Bottom(0).Left(0).Radius(radius).Clip()
	var card ui.Element
	frame.Children(func() {
		card = ui.Column(c).Key("card").Fill().
			TextColor(Color(colors.Foreground)).SelectionColor(Color(colors.Selection)).Clip()
		if composite {
			// Composite the background and chrome before applying the frame's rounded edge.
			card.Background(Color(colors.Background)).Cache()
		} else {
			// The frame can change size without reallocating a pane-sized texture.
			frame.Background(Color(colors.Background))
		}
	})
	return card
}

// TerminalChrome adapts pane controls and labels to the rendered terminal background.
// The caller owns the base surfaces, accent updates and any caching.
func TerminalChrome(background color.NRGBA, light, dark *theme.Theme) *theme.Theme {
	black, white := color.NRGBA{A: 255}, color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	base := light
	extremeInk, oppositeInk := black, white
	if theme.Contrast(white, background) > theme.Contrast(black, background) {
		base = dark
		extremeInk, oppositeInk = white, black
	}
	surface := *base
	paneFocus := &surface.C.PaneFocus
	bandOpacity := &surface.C.FadeBar.TextBandOpacity
	bandOverOutput := func(base color.NRGBA) color.NRGBA {
		return theme.Composite(theme.WithAlpha(base, float64(*bandOpacity)), extremeInk)
	}
	readable := func(background color.NRGBA) bool {
		return theme.Contrast(extremeInk, background) >= max(4.5, theme.Contrast(oppositeInk, background))
	}
	// A middle-gray imported palette may not have room for translucency.
	if !readable(bandOverOutput(background)) {
		*bandOpacity = 1
	}
	barWorst := bandOverOutput(background)
	backdropWorst := background
	if !surface.IsDark {
		// The whole pane darkens as it loses focus. Choose a safe limit and
		// check bar ink against that endpoint so it works throughout the fade.
		maxShade := paneFocus.InactiveTint
		worst := func(shade float32) color.NRGBA {
			return bandOverOutput(theme.Mix(background, black, float64(shade)))
		}
		safe := maxShade
		if !readable(worst(safe)) {
			var unsafe float32
			safe, unsafe = 0, maxShade
			for range 8 {
				proposed := (safe + unsafe) / 2
				if readable(worst(proposed)) {
					safe = proposed
				} else {
					unsafe = proposed
				}
			}
		}
		paneFocus.InactiveTint = safe
		backdropWorst = theme.Mix(background, black, float64(safe))
		barWorst = bandOverOutput(backdropWorst)
	}
	onBackground := func(source color.NRGBA, minimum float64) color.NRGBA {
		return theme.EnsureContrast(source, backdropWorst, minimum)
	}
	onBar := func(source color.NRGBA, minimum float64) color.NRGBA {
		return theme.EnsureContrast(source, barWorst, minimum)
	}
	primary := onBar(base.C.PaneFocus.NameFocused, 4.5)
	surface.C.Pane.Name = primary
	surface.C.Pane.Host = onBar(surface.C.Pane.Host, 4.5)
	surface.C.Pane.ButtonIcon = onBar(surface.C.Pane.ButtonIcon, 3)
	paneFocus.NameFocused = primary
	paneFocus.NameUnfocused = onBar(paneFocus.NameUnfocused, 4.5)
	paneFocus.HostUnfocused = surface.C.Pane.Host
	paneFocus.KbdBg = theme.Composite(paneFocus.KbdBg, barWorst)
	paneFocus.KbdText = theme.EnsureContrast(paneFocus.KbdText, paneFocus.KbdBg, 4.5)
	paneFocus.CursorRingUnfocused = onBackground(paneFocus.CursorRingUnfocused, 3)
	paneFocus.RingFocused = slices.Clone(paneFocus.RingFocused)
	paneFocus.RingFocused[0].Color = onBackground(paneFocus.RingFocused[0].Color, 3)
	surface.C.PaneFooter.Text = onBar(surface.C.PaneFooter.Text, 4.5)
	surface.C.StatusBar.Text = onBar(surface.C.StatusBar.Text, 4.5)
	surface.C.StatusBar.HostColor = primary
	surface.C.Latency.Normal = onBar(surface.C.Latency.Normal, 4.5)
	surface.C.Latency.Warn = onBar(surface.C.Latency.Warn, 4.5)
	surface.C.Latency.Bad = onBar(surface.C.Latency.Bad, 4.5)
	activity := &surface.C.ActivityBadge
	activity.OutputBg = theme.Composite(activity.OutputBg, barWorst)
	activity.OutputText = theme.EnsureContrast(activity.OutputText, activity.OutputBg, 4.5)
	activity.OutputDot = theme.EnsureContrast(activity.OutputDot, activity.OutputBg, 3)
	activity.BellBg = theme.Composite(activity.BellBg, barWorst)
	activity.BellText = theme.EnsureContrast(activity.BellText, activity.BellBg, 3)
	surface.C.IconButton.Icon = onBar(surface.C.IconButton.Icon, 3)
	surface.C.IconButton.IconSubtle = onBar(surface.C.IconButton.IconSubtle, 3)
	surface.C.IconButton.IconFaint = onBar(surface.C.IconButton.IconFaint, 3)
	surface.C.TitleAction.Icon = onBar(surface.C.TitleAction.Icon, 3)
	surface.C.TitleAction.IconOn = primary
	scrollbar := theme.Composite(surface.C.Scrollbar.Color, background)
	surface.C.Scrollbar.Color = onBackground(scrollbar, 3.1)
	return &surface
}
