package uikit

import (
	"image/color"
	"math"
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

type backdropTranslucentKey struct{}

type backdropTranslucentState struct {
	configured bool
	active     bool
}

func Color(c color.NRGBA) ui.Color {
	return ui.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

// Install refreshes the native theme from the current tokens on each root build.
func Install(c *ui.Context) *ui.Theme {
	t := UITheme(theme.Current())
	c.SetTheme(t)
	return t
}

// SetBackdropTranslucent records whether the window's content area sits over a
// native translucent backdrop (macOS sidebar vibrancy or Windows Mica).
func SetBackdropTranslucent(c *ui.Context, active bool) {
	state := ui.Local(c.Root(), backdropTranslucentKey{}, func() backdropTranslucentState {
		return backdropTranslucentState{}
	})
	state.configured = true
	state.active = active
}

// BackdropTranslucent reports whether content-area cards and sidebars in this
// window should use translucent materials instead of opaque fills.
func BackdropTranslucent(c *ui.Context) bool {
	if c.Preferences().HighContrast || c.Preferences().ReduceTransparency {
		return false
	}
	state := ui.Local(c.Root(), backdropTranslucentKey{}, func() backdropTranslucentState {
		return backdropTranslucentState{}
	})
	if state.configured {
		return state.active
	}
	return (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && c.Vibrancy()
}

func Shadow(e ui.Element, layers theme.Shadow) ui.Element {
	return ShadowOpacity(e, layers, 1)
}

func AnimatedShadow(e ui.Element, key any, layers theme.Shadow, animation ui.Animation) ui.Element {
	animated := make(theme.Shadow, len(layers))
	for i, layer := range layers {
		shown := e.AnimateColor(struct {
			Key   any
			Layer int
		}{Key: key, Layer: i}, Color(layer.Color), animation)
		layer.Color.R, layer.Color.G, layer.Color.B, layer.Color.A = shown.R, shown.G, shown.B, shown.A
		animated[i] = layer
	}
	return Shadow(e, animated)
}

func ShadowOpacity(e ui.Element, layers theme.Shadow, opacity float32) ui.Element {
	// Both APIs append layers in painting order. Token shadows put the first
	// layer on top, so append them back to front, including zero-blur rings.
	for i := len(layers) - 1; i >= 0; i-- {
		layer := layers[i]
		c := Color(layer.Color)
		c.A = uint8(math.Round(float64(float32(c.A) * opacity)))
		if layer.Inset {
			e = e.InsetShadow(layer.X, layer.Y, layer.Blur, layer.Spread, c)
			continue
		}
		e = e.Shadow(layer.X, layer.Y, layer.Blur, layer.Spread, c)
	}
	return e
}

func UITheme(t *theme.Theme) *ui.Theme {
	return &ui.Theme{
		Dark:           t.IsDark,
		Background:     Color(t.Color.Bg.Window),
		Surface:        Color(t.Color.Surface.Control),
		SurfaceHover:   Color(t.Color.Surface.ControlStrong),
		SurfacePressed: Color(t.Color.Surface.ControlPressed),
		Border:         Color(t.Color.Border.Control),
		Text:           Color(t.Color.Text.Primary),
		TextMuted:      Color(t.Color.Text.Secondary),
		Accent:         Color(t.Color.Accent.Solid),
		AccentHover:    Color(t.Color.Accent.Hover),
		AccentPressed:  Color(t.Color.Accent.Pressed),
		AccentText:     Color(t.Color.Text.OnAccent),
		Danger:         Color(t.Color.Danger.Text),
		Warning:        Color(t.Color.Warning.Text),
		Success:        Color(t.Color.Success.Text),
		Selection:      Color(t.Color.State.SelectedAccent),
		Focus:          Color(t.Color.Focus.Ring),
		Inverse:        Color(t.Color.Tooltip.Bg),
		InverseText:    Color(t.Color.Tooltip.Text),
		Scrollbar:      Color(t.Color.Status.Scrollbar),
		ScrollbarWidth: t.Size.ScrollbarWidth,
		Radius:         t.Radius.Control,
		Spacing:        t.Space.XS,
		FontSize:       t.Font.Size.Body,
		Font:           t.Font.Family.Ui,
	}
}

func Spring(s theme.Spring) ui.SpringOptions {
	if s.Stiffness != 0 || s.Damping != 0 {
		return ui.SpringOptions{Stiffness: s.Stiffness, Damping: s.Damping}
	}
	return ui.SpringOptions{Duration: s.Duration, Bounce: s.Bounce}
}

var (
	easingOut    = ui.CubicBezier(0, 0, 0.58, 1)
	easingPane   = ui.CubicBezier(0.2, 0.8, 0.2, 1)
	easingSearch = ui.CubicBezier(0.42, 0, 0.58, 1)
	easingIn     = ui.CubicBezier(0.42, 0, 1, 1)
)

func Easing(b theme.Bezier) ui.Easing {
	switch b {
	case theme.Bezier{0, 0, 0.58, 1}:
		return easingOut
	case theme.Bezier{0.2, 0.8, 0.2, 1}:
		return easingPane
	case theme.Bezier{0.42, 0, 0.58, 1}:
		return easingSearch
	case theme.Bezier{0.42, 0, 1, 1}:
		return easingIn
	default:
		return ui.CubicBezier(b[0], b[1], b[2], b[3])
	}
}

func Tween(duration time.Duration) ui.Animation {
	return ui.Animation{Duration: duration, Ease: Easing(theme.Current().Motion.Easing.Out)}
}

func MotionReduced(c *ui.Context, mode MotionMode) bool {
	if mode == MotionReduce {
		return true
	}
	if mode == MotionAllow {
		return false
	}
	return c.Preferences().ReduceMotion
}

func MotionOverride(reduced bool) MotionMode {
	if reduced {
		return MotionReduce
	}
	return MotionAllow
}

func Dur(c *ui.Context, duration time.Duration, mode ...MotionMode) time.Duration {
	policy := MotionSystem
	if len(mode) != 0 {
		policy = mode[0]
	}
	if MotionReduced(c, policy) {
		return theme.Current().Motion.Duration.InstantNonzero
	}
	return duration
}

func Anim(c *ui.Context, duration time.Duration, mode ...MotionMode) ui.Animation {
	return Tween(Dur(c, duration, mode...))
}

// Visual encodes opacity in an alpha channel so reduced motion keeps color
// and opacity fades while MyGo suppresses positional scalar animations.
func Visual(e ui.Element, key any, target float32, duration time.Duration) float32 {
	c := ui.Color{A: uint8(math.Round(float64(target * 255)))}
	if value := e.AnimateColor(key, c, Tween(duration)); value.A != c.A {
		return float32(value.A) / 255
	}
	return target
}

func Reduced(c *ui.Context, mode string) bool {
	if mode == "on" {
		return true
	}
	if mode == "off" {
		return false
	}
	return c.Preferences().ReduceMotion
}

func Position(animation ui.Animation, mode string) ui.Animation {
	if mode == "on" {
		return ui.Animation{Duration: theme.Current().Motion.Duration.InstantNonzero}
	}
	return animation
}
