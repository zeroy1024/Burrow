package theme

import (
	"image/color"
	"math"
	"slices"
)

type AccentPreset string

const (
	AccentBlue     AccentPreset = "radix:blue"
	AccentPurple   AccentPreset = "radix:purple"
	AccentPink     AccentPreset = "radix:pink"
	AccentRed      AccentPreset = "radix:red"
	AccentOrange   AccentPreset = "radix:orange"
	AccentYellow   AccentPreset = "radix:yellow"
	AccentGreen    AccentPreset = "radix:green"
	AccentGraphite AccentPreset = "radix:graphite"
)

var (
	black = color.NRGBA{A: 255}
	white = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
)

// Composite blends foreground over an opaque background in sRGB.
func Composite(foreground, background color.NRGBA) color.NRGBA {
	if foreground.A == 255 {
		return foreground
	}
	alpha := float64(foreground.A) / 255
	foreground.A = 255
	return Mix(background, foreground, alpha)
}

// Contrast returns the WCAG contrast ratio against an opaque background.
func Contrast(foreground, background color.NRGBA) float64 {
	x, y := luminance(Composite(foreground, background)), luminance(background)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// EnsureContrast keeps a readable foreground or moves it toward the most
// contrasting neutral until it meets minimum.
func EnsureContrast(foreground, background color.NRGBA, minimum float64) color.NRGBA {
	if Contrast(foreground, background) >= minimum {
		return foreground
	}
	target := contrastingNeutral(background)
	low, high := 0.0, 1.0
	for range 8 {
		mid := (low + high) / 2
		if Contrast(Mix(foreground, target, mid), background) >= minimum {
			high = mid
		} else {
			low = mid
		}
	}
	return Mix(foreground, target, high)
}

func contrastingNeutral(background color.NRGBA) color.NRGBA {
	if Contrast(black, background) > Contrast(white, background) {
		return black
	}
	return white
}

func luminance(c color.NRGBA) float64 {
	ch := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	return .2126*ch(c.R) + .7152*ch(c.G) + .0722*ch(c.B)
}

// WithAccentPreset resolves a Radix accent for a base light or dark theme.
func WithAccentPreset(t *Theme, preset AccentPreset) *Theme {
	if preset == AccentBlue {
		return t
	}
	style, ok := radixAccent(preset, t.IsDark)
	if !ok {
		return t
	}
	s := t.Semantic
	setAccentTint(&s, style.Base)
	s.Color.Accent.Solid, s.Color.Accent.Hover, s.Color.Accent.Pressed = style.Solid, style.Hover, style.Pressed
	s.Color.Accent.Subtle, s.Color.State.SelectedAccent, s.Color.Text.OnAccent = style.Subtle, style.Selected, style.OnSolid
	setAccentKeycap(&s, style.OnSolid)
	s.Color.Accent.Indicator = readableShade(style.IndicatorCandidates[:], s.Color.Surface.Card, 3)
	s.Color.Accent.OnIndicator = indicatorInk(s.Color.Accent.Indicator, style.OnSolid)
	s.Color.Text.Accent, s.Color.Text.AccentStrong, s.Color.Text.SelectedAccent = style.TextCandidates[0], style.TextCandidates[0], style.TextCandidates[0]
	return New(t.Name, t.IsDark, s)
}

// WithAccent rebuilds accent-dependent tokens without mutating the source theme.
func WithAccent(t *Theme, c color.NRGBA) *Theme {
	s := t.Semantic
	setAccentTint(&s, c)
	base := Composite(c, s.Color.Surface.Card)
	solid, ink := solidAccent(base)
	s.Color.Accent.Solid, s.Color.Text.OnAccent = solid, ink
	mix, textBase := .09, black
	if t.IsDark {
		mix, textBase = .16, white
	}
	var hover, pressed color.NRGBA
	if t.IsDark {
		hover, pressed = Mix(solid, white, .12), Mix(solid, black, .12)
	} else {
		shade := white
		if ink == white {
			shade = black
		}
		hover, pressed = Mix(solid, shade, .10), Mix(solid, shade, .20)
	}
	if hover == solid || pressed == solid || pressed == hover {
		hover, pressed = Mix(solid, ink, .15), Mix(solid, ink, .25)
	}
	s.Color.Accent.Hover, s.Color.Accent.Pressed = hover, pressed
	setAccentKeycap(&s, ink)
	s.Color.Accent.Subtle = Mix(s.Color.Surface.Card, base, mix)
	s.Color.State.SelectedAccent = Mix(s.Color.Surface.Card, base, mix*1.5)
	s.Color.Accent.Indicator = EnsureContrast(base, s.Color.Surface.Card, 3)
	s.Color.Accent.OnIndicator = indicatorInk(s.Color.Accent.Indicator, ink)
	textColor := Mix(base, textBase, .15)
	s.Color.Text.Accent = EnsureContrast(textColor, s.Color.Surface.Card, 4.5)
	s.Color.Text.AccentStrong = EnsureContrast(textColor, s.Color.Accent.Subtle, 4)
	s.Color.Text.SelectedAccent = EnsureContrast(textColor, s.Color.State.SelectedAccent, 4)
	return New(t.Name, t.IsDark, s)
}

func indicatorInk(indicator, onSolid color.NRGBA) color.NRGBA {
	if onSolid == white && Contrast(white, indicator) >= 3 {
		return white
	}
	return contrastingNeutral(indicator)
}

func solidAccent(background color.NRGBA) (fill, text color.NRGBA) {
	if Contrast(white, background) >= 3 {
		return background, white
	}
	if ink := RadixLight.Gray[11]; Contrast(ink, background) >= 4.5 {
		return background, ink
	}
	return background, contrastingNeutral(background)
}

func readableShade(shades []color.NRGBA, background color.NRGBA, minimum float64) color.NRGBA {
	for _, shade := range shades {
		if Contrast(shade, background) >= minimum {
			return shade
		}
	}
	return EnsureContrast(shades[len(shades)-1], background, minimum)
}

func setAccentKeycap(s *Semantic, ink color.NRGBA) {
	shade := white
	if ink == white {
		shade = black
	}
	shade.A = s.Color.Keycap.AccentBg.A
	s.Color.Keycap.AccentBg = shade
}

func setAccentTint(s *Semantic, c color.NRGBA) {
	a := &s.Color.Accent
	a.Default = c
	for _, tint := range [...]*color.NRGBA{
		&a.Tint035, &a.Tint06, &a.Tint08, &a.Tint10, &a.Tint13, &a.Tint15,
		&a.Tint16, &a.Tint18, &a.Tint28, &a.Tint35, &a.Tint50,
	} {
		*tint = accentTint(c, tint.A)
	}
	s.Shadow.Flash = recolorAccentShadow(s.Shadow.Flash, c)
	s.Shadow.PlaceholderAccent = recolorAccentShadow(s.Shadow.PlaceholderAccent, c)
	s.Shadow.ThemeSelected = recolorAccentShadow(s.Shadow.ThemeSelected, c)
	s.Shadow.ThemeSelected[0].Color = s.Color.Accent.Tint16
}

func accentTint(c color.NRGBA, alpha uint8) color.NRGBA {
	c.A = uint8((uint16(c.A)*uint16(alpha) + 127) / 255)
	return c
}

func recolorAccentShadow(source Shadow, c color.NRGBA) Shadow {
	layers := append(Shadow(nil), source...)
	for i := range layers {
		layers[i].Color = accentTint(c, layers[i].Color.A)
	}
	return layers
}

// WithSurfacePreferences resolves system contrast and transparency choices once per palette change.
func WithSurfacePreferences(t *Theme, highContrast, reduceTransparency bool) *Theme {
	if !highContrast && !reduceTransparency {
		return t
	}
	s := t.Semantic
	if reduceTransparency {
		s.Color.Tooltip.Bg.A = 255
	}
	if highContrast {
		increaseContrast(&s)
	}
	return New(t.Name, t.IsDark, s)
}

func increaseContrast(s *Semantic) {
	c := &s.Color
	group := Composite(c.Surface.SettingsGroup, c.Surface.Card)
	ensure := func(bg color.NRGBA, ratio float64, targets ...*color.NRGBA) {
		for _, p := range targets {
			*p = EnsureContrast(*p, bg, ratio)
		}
	}
	ensure(group, 7, &c.Text.Secondary, &c.Text.Tertiary, &c.Text.Muted, &c.Text.Quaternary, &c.Text.Placeholder, &c.Border.FieldHover, &c.Focus.Ring)
	ensure(group, 4.5, &c.Text.Accent, &c.Icon.Default, &c.Icon.Subtle, &c.Border.Field)
	ensure(group, 3, &c.Icon.Faint, &c.Border.SettingsRow)
	ensure(c.Surface.Raised, 3, &c.Border.PopupDivider)
	ensure(c.Surface.ControlStrong, 7, &c.Text.InputPlaceholder)
	c.Border.Input = EnsureContrast(c.Border.Field, c.Surface.Control, 4.5)
	c.Border.InputHover = EnsureContrast(c.Border.FieldHover, c.Surface.ControlStrong, 7)
	ensure(c.Accent.Subtle, 4.5, &c.Text.AccentStrong)
	ensure(c.State.SelectedAccent, 4.5, &c.Text.SelectedAccent)
	ensure(c.Success.Subtle, 4.5, &c.Success.Text)
	ensure(c.Warning.Subtle, 4.5, &c.Warning.Text, &c.Warning.TextStrong)
	ensure(c.Danger.Subtle, 4.5, &c.Danger.Text)
	c.Accent.Solid, c.Accent.Hover, c.Accent.Pressed = strengthenSolidStates(c.Accent.Solid, c.Accent.Hover, c.Accent.Pressed, c.Text.OnAccent)
	c.Danger.Solid, c.Danger.Hover, c.Danger.Pressed = strengthenSolidStates(c.Danger.Solid, c.Danger.Hover, c.Danger.Pressed, c.Danger.OnSolid)
	c.Border.Control = EnsureContrast(c.Border.Control, c.Surface.Control, 3)
	c.Border.Raised = EnsureContrast(Composite(c.Border.Raised, c.Surface.Raised), c.Surface.Raised, 3.1)
	c.Border.Outline = EnsureContrast(c.Border.Raised, c.Surface.ControlPressed, 3)
	c.Switch.KnobOff = EnsureContrast(c.Switch.KnobOff, c.Border.ControlHover, 3)
	c.Status.Scrollbar = WithAlpha(c.Status.Scrollbar, .75)
	for _, outline := range []*Shadow{&s.Shadow.ControlFocus, &s.Shadow.InputFocus, &s.Shadow.InputError, &s.Shadow.FocusRing} {
		layers := slices.Clone(*outline)
		layers[0].Color = EnsureContrast(layers[0].Color, group, 7)
		layers[0].Spread = max(2, layers[0].Spread)
		*outline = layers
	}
	rim := Shadow{{Spread: s.Size.Divider, Color: c.Border.Outline}}
	for _, shadow := range []*Shadow{
		&s.Shadow.Lift, &s.Shadow.Dialog, &s.Shadow.Modal, &s.Shadow.Tooltip, &s.Shadow.CardInset,
		&s.Shadow.TitleTab, &s.Shadow.Ghost, &s.Shadow.LiftStack,
	} {
		*shadow = slices.Concat(rim, *shadow)
	}
}

func strengthenSolidStates(solid, hover, pressed, ink color.NRGBA) (color.NRGBA, color.NRGBA, color.NRGBA) {
	solid, hover, pressed = EnsureContrast(solid, ink, 4.5), EnsureContrast(hover, ink, 4.5), EnsureContrast(pressed, ink, 4.5)
	target := contrastingNeutral(ink)
	if hover == solid {
		hover = Mix(solid, target, .12)
	}
	if pressed == solid || pressed == hover {
		pressed = Mix(hover, target, .15)
	}
	return solid, hover, pressed
}
