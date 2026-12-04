package desktop

import (
	"image/color"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func (a *app) terminalViewColors(c *ui.Context, scheme *termtheme.Scheme, session *remoteSession, checkProgramColors bool) uikit.TerminalColors {
	translucent := a.translucencyEnabled(c)
	colors := uikit.ResolveTerminalColors(scheme, a.terminal.prefs.Background, translucent)
	if live := session.terminal; live != nil {
		native, changed := live.view.PaneBackground(checkProgramColors)
		colors = colors.WithBackground(color.NRGBA{R: native.R, G: native.G, B: native.B, A: native.A}, translucent)
		colors.ProgramColors = changed
	}
	return colors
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
