package desktop

import (
	"image/color"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func (a *app) terminalViewColors(c *ui.Context, scheme *termtheme.Scheme, session *remoteSession, protectText bool) uikit.TerminalColors {
	translucent := a.translucencyEnabled(c)
	colors := uikit.ResolveTerminalColors(scheme, a.terminal.prefs.Background, translucent)
	if live := session.terminal; live != nil {
		native, keepBackground := live.view.PaneBackground(c.Now(), protectText, a.reduceMotion(c))
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
		colors.KeepBackground = keepBackground
	} else if protectText && session.agent == nil {
		colors.KeepBackground = transcriptNeedsOriginalBackground(session.transcript, scheme) ||
			transcriptNeedsOriginalBackground(session.output, scheme)
	}
	return colors
}

func (a *app) terminalPreviewColors(c *ui.Context, session *remoteSession) uikit.TerminalColors {
	translucent := a.translucencyEnabled(c)
	colors := uikit.ResolveTerminalColors(a.sessionScheme(session), a.terminal.prefs.Background, translucent)
	if live := session.terminal; live != nil {
		native := live.view.PreviewBackground()
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
	}
	return colors
}

func transcriptNeedsOriginalBackground(lines []terminalLine, scheme *termtheme.Scheme) bool {
	for _, line := range lines {
		for _, span := range line {
			fg := span.Foreground
			if span.Text != "" && (span.Dim || span.Reverse || span.Link != "" && scheme.Link != nil ||
				span.Bold && scheme.Bold != nil || fg.kind == terminalRGB ||
				fg.kind == terminalPalette && fg.index >= 16) {
				return true
			}
		}
	}
	return false
}

var (
	terminalLightSurface = theme.Light()
	terminalDarkSurface  = theme.Dark()
	terminalSurfaceCache = make(map[color.NRGBA]*theme.Theme)
)

func setTerminalSurfaces(light, dark *theme.Theme) {
	terminalLightSurface, terminalDarkSurface = light, dark
	clear(terminalSurfaceCache)
}

// Terminal chrome follows its rendered surface, independently of the app appearance.
func terminalSurface(background color.NRGBA) *theme.Theme {
	if surface := terminalSurfaceCache[background]; surface != nil {
		return surface
	}
	// A remote application can change the background repeatedly. Bound cached
	// palettes while letting a workspace mix several schemes without rebuilding.
	if len(terminalSurfaceCache) >= 2*maxTerminalPanes {
		clear(terminalSurfaceCache)
	}
	surface := uikit.TerminalChrome(background, terminalLightSurface, terminalDarkSurface)
	terminalSurfaceCache[background] = surface
	return surface
}
