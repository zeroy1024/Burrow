package desktop

import (
	"image/color"

	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"

	"github.com/egoist/mygo/ui"
)

type shellBackgroundKey struct {
	scheme          *termtheme.Scheme
	background, ink color.NRGBA
	darken          float32
}

type shellBackgroundCache struct {
	key      shellBackgroundKey
	inactive color.NRGBA
}

func shellPaneColors(surface ui.Element, scheme *termtheme.Scheme, colors uikit.TerminalColors, shade, inactive float32) uikit.TerminalColors {
	if inactive == 0 || colors.Background.A != 255 || colors.KeepBackground {
		// Preserve the contrast of custom text against the original backdrop.
		return colors
	}
	key := shellBackgroundKey{scheme: scheme, background: colors.Background, ink: colors.Foreground, darken: shade}
	cached := ui.Local(surface, "inactive-shell-background", func() shellBackgroundCache { return shellBackgroundCache{} })
	if cached.key != key {
		cached.key = key
		cached.inactive = inactiveShellBackground(key)
	}
	colors.Background = theme.Mix(colors.Background, cached.inactive, float64(inactive))
	colors.ChromeBackground = colors.Background
	return colors
}

func inactiveShellBackground(key shellBackgroundKey) color.NRGBA {
	// Some ANSI colors already have low contrast by design. Protect the
	// normal foreground and those ANSI colors that are readable today.
	const minimum = 4.5
	foregroundMinimum := min(minimum, theme.Contrast(key.ink, key.background))
	var readable [16]color.NRGBA
	count := 0
	for _, ink := range key.scheme.ANSI {
		if theme.Contrast(ink, key.background) >= minimum {
			readable[count] = ink
			count++
		}
	}
	black := color.NRGBA{A: 255}
	ok := func(bg color.NRGBA) bool {
		if theme.Contrast(key.ink, bg) < foregroundMinimum {
			return false
		}
		for _, ink := range readable[:count] {
			if theme.Contrast(ink, bg) < minimum {
				return false
			}
		}
		return true
	}
	limit := float64(key.darken)
	if darkened := theme.Mix(key.background, black, limit); ok(darkened) {
		return darkened
	}
	low, high := 0.0, limit
	for range 8 {
		amount := (low + high) / 2
		if ok(theme.Mix(key.background, black, amount)) {
			low = amount
		} else {
			high = amount
		}
	}
	return theme.Mix(key.background, black, low)
}

func terminalActivity(c *ui.Context, session *remoteSession, surface *theme.Theme) {
	if session.hasNewOutput {
		uikit.ActivityBadge(c.Key(uikit.ActivityNewOutput), uikit.ActivityNewOutput, surface)
	}
	if session.hasBell {
		uikit.ActivityBadge(c.Key(uikit.ActivityBell), uikit.ActivityBell, surface)
	}
}

func (a *app) terminalCursor(c *ui.Context, session *remoteSession, focused bool, text string, surface *theme.Theme) {
	prefs, scheme := a.terminal.prefs, a.sessionScheme(session)
	width := a.terminalCellWidth()
	height := min(prefs.LineHeight, prefs.FontSize+termtheme.CursorHeightPadding)
	cursor := ui.Box(c).Key("terminal-cursor").Size(width, height).Shrink(0).
		Radius(termtheme.CursorRadius).Margin(0, 0, termtheme.CursorBottomInset, 0).Unselectable()
	if !focused {
		cursor.InsetShadow(
			0,
			0,
			0,
			termtheme.CursorOutlineWidth, uikit.Color(surface.C.PaneFocus.CursorRingUnfocused),
		)
		return
	}
	cursor.Children(func() {
		mark := ui.Box(c).Absolute().Left(0).Bottom(0).Background(uikit.Color(scheme.Cursor))
		switch prefs.CursorShape {
		case termtheme.CursorBar:
			mark.Size(termtheme.CursorBarWidth, height)
		case termtheme.CursorUnderline:
			mark.Size(width, termtheme.CursorUnderlineSize)
		default:
			mark.Size(width, height).Children(func() {
				ui.Text(c, text).TextColor(uikit.Color(scheme.CursorText)).SingleLine()
			})
		}
	})
	if !prefs.CursorBlink {
		return
	}
	if session.cursorStarted.IsZero() {
		session.cursorStarted = c.Now()
	}
	const interval = termtheme.CursorBlinkInterval
	phase := c.Now().Sub(session.cursorStarted) % (2 * interval)
	if phase >= interval {
		cursor.Opacity(0)
	}
	c.After(interval - phase%interval)
}
