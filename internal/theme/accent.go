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

	textBackdrop, indicatorBackdrop := accentBackdrops(&s.Color, t.IsDark)
	s.Color.Accent.Indicator = readableShade(style.IndicatorCandidates[:], indicatorBackdrop, 3)
	s.Color.Accent.OnIndicator = contrastingNeutral(s.Color.Accent.Indicator)
	s.Color.Text.Accent = readableShade(style.TextCandidates, textBackdrop, 4.5)
	s.Color.Text.AccentStrong = readableShade(style.TextCandidates, s.Color.Accent.Subtle, 4.5)
	s.Color.Text.SelectedAccent = readableShade(style.TextCandidates, s.Color.State.SelectedAccent, 4.5)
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
		mix, textBase = .18, white
	}
	shade := white
	if ink == white {
		shade = black
	}
	s.Color.Text.OnAccent = ink
	// Keep one foreground for the entire button transition.
	hover, pressed := Mix(solid, shade, .15), Mix(solid, shade, .25)
	if hover == solid || pressed == hover {
		// Nearly white or black accents still need distinct interaction states.
		hover, pressed = Mix(solid, ink, .15), Mix(solid, ink, .25)
	}
	s.Color.Accent.Hover, s.Color.Accent.Pressed = hover, pressed
	setAccentKeycap(&s, ink)
	s.Color.Accent.Subtle = Mix(s.Color.Surface.Card, base, mix)
	s.Color.State.SelectedAccent = Mix(s.Color.Surface.Card, base, mix*1.5)
	textBackdrop, indicatorBackdrop := accentBackdrops(&s.Color, t.IsDark)
	s.Color.Accent.Indicator = EnsureContrast(base, indicatorBackdrop, 3)
	s.Color.Accent.OnIndicator = contrastingNeutral(s.Color.Accent.Indicator)
	if ink == white && Contrast(white, s.Color.Accent.Indicator) >= 3 {
		s.Color.Accent.OnIndicator = white
	}
	textColor := Mix(base, textBase, .15)
	s.Color.Text.Accent = EnsureContrast(textColor, textBackdrop, 4.5)
	s.Color.Text.AccentStrong = EnsureContrast(textColor, s.Color.Accent.Subtle, 4.5)
	s.Color.Text.SelectedAccent = EnsureContrast(textColor, s.Color.State.SelectedAccent, 4.5)
	return New(t.Name, t.IsDark, s)
}

func solidAccent(background color.NRGBA) (fill, text color.NRGBA) {
	whiteContrast := Contrast(white, background)
	// A medium blue or red can carry white lettering with a darker solid fill.
	blue := background.B > background.G && background.G > background.R
	warmSpread := int(background.G) - int(background.B)
	red := background.R > background.G && background.R > background.B && -32 <= warmSpread && warmSpread <= 32
	if whiteContrast >= 4.5 || ((blue || red) && whiteContrast >= 3) {
		return EnsureContrast(background, white, 4.5), white
	}
	ink := RadixLight.Slate[11]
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

func accentBackdrops(c *Colors, dark bool) (text, indicator color.NRGBA) {
	// Plain accent labels also appear in fields and interactive rows. Tinted
	// badges and selected labels are paired directly with their specific fill.
	leastContrast := func(a, b color.NRGBA) color.NRGBA {
		x, y := luminance(a), luminance(b)
		if (dark && y > x) || (!dark && y < x) {
			return b
		}
		return a
	}
	text = c.Surface.Card
	for _, candidate := range [...]color.NRGBA{
		c.Surface.Control, c.Surface.Raised, c.Surface.Input, c.Surface.Zebra, c.State.RowHover,
		Composite(c.Surface.SettingsGroup, c.Surface.Card), Composite(c.Accent.Tint10, c.Surface.Card),
	} {
		text = leastContrast(text, candidate)
	}
	indicator = text
	for _, candidate := range [...]color.NRGBA{
		c.Surface.SegmentTrack, c.Surface.SegmentSelected, c.State.SelectedAccent, c.Accent.Subtle,
		Composite(c.Accent.Tint35, c.Bg.Window),
	} {
		indicator = leastContrast(indicator, candidate)
	}
	return text, indicator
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
