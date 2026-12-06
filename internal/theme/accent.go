package theme

import "image/color"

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

// WithAccentPreset resolves a Radix accent for a base light or dark theme.
func WithAccentPreset(t *Theme, preset AccentPreset) *Theme {
	// The base light and dark themes already use the generated blue roles.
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
	s.Color.Accent.Subtle = style.Subtle
	s.Color.State.SelectedAccent = style.Selected
	s.Color.Text.OnAccent = style.OnSolid
	setAccentKeycap(&s, style.OnSolid)

	s.Color.Accent.Indicator = readableShade(style.IndicatorCandidates[:], s.Color.Surface.Card, 3)
	s.Color.Accent.OnIndicator = contrastingNeutral(s.Color.Accent.Indicator)
	if style.OnSolid == white && Contrast(white, s.Color.Accent.Indicator) >= 3 {
		s.Color.Accent.OnIndicator = white
	}
	s.Color.Text.Accent = style.TextCandidates[0]
	s.Color.Text.AccentStrong = style.TextCandidates[0]
	s.Color.Text.SelectedAccent = style.TextCandidates[0]
	return New(t.Name, t.IsDark, s)
}

// WithAccent rebuilds the accent-dependent tokens without mutating the source
// theme. System and custom colors retain their exact RGBA swatch.
func WithAccent(t *Theme, c color.NRGBA) *Theme {
	s := t.Semantic
	setAccentTint(&s, c)
	base := Composite(c, s.Color.Surface.Card)
	solid, ink := solidAccent(base)
	s.Color.Accent.Solid = solid
	mix, textBase := .09, black
	if t.IsDark {
		mix, textBase = .16, white
	}
	s.Color.Text.OnAccent = ink
	// Keep one foreground for the entire button transition.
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
		// Nearly white or black accents still need distinct interaction states.
		hover, pressed = Mix(solid, ink, .15), Mix(solid, ink, .25)
	}
	s.Color.Accent.Hover, s.Color.Accent.Pressed = hover, pressed
	setAccentKeycap(&s, ink)
	s.Color.Accent.Subtle = Mix(s.Color.Surface.Card, base, mix)
	s.Color.State.SelectedAccent = Mix(s.Color.Surface.Card, base, mix*1.5)
	s.Color.Accent.Indicator = EnsureContrast(base, s.Color.Surface.Card, 3)
	s.Color.Accent.OnIndicator = contrastingNeutral(s.Color.Accent.Indicator)
	if ink == white && Contrast(white, s.Color.Accent.Indicator) >= 3 {
		s.Color.Accent.OnIndicator = white
	}
	textColor := Mix(base, textBase, .15)
	s.Color.Text.Accent = EnsureContrast(textColor, s.Color.Surface.Card, 4.5)
	s.Color.Text.AccentStrong = EnsureContrast(textColor, s.Color.Accent.Subtle, 4)
	s.Color.Text.SelectedAccent = EnsureContrast(textColor, s.Color.State.SelectedAccent, 4)
	return New(t.Name, t.IsDark, s)
}

func solidAccent(background color.NRGBA) (fill, text color.NRGBA) {
	whiteContrast := Contrast(white, background)
	if whiteContrast >= 3 {
		return background, white
	}
	ink := RadixLight.Gray[11]
	if Contrast(ink, background) >= 4.5 {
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
	accent := &s.Color.Accent
	accent.Default = c
	for _, tint := range [...]*color.NRGBA{
		&accent.Tint035, &accent.Tint06, &accent.Tint08, &accent.Tint10, &accent.Tint13, &accent.Tint15,
		&accent.Tint16, &accent.Tint18, &accent.Tint28, &accent.Tint35, &accent.Tint50,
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
