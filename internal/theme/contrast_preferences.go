package theme

import (
	"image/color"
	"slices"
)

// WithSurfacePreferences resolves the system contrast and transparency choices
// once per palette change, including custom controls and SDK overlays.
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
	c.Text.Secondary = EnsureContrast(c.Text.Secondary, group, 7)
	c.Text.Tertiary = EnsureContrast(c.Text.Tertiary, group, 7)
	c.Text.Muted = EnsureContrast(c.Text.Muted, group, 7)
	c.Text.Quaternary = EnsureContrast(c.Text.Quaternary, group, 7)
	c.Text.Placeholder = EnsureContrast(c.Text.Placeholder, group, 7)
	c.Text.Accent = EnsureContrast(c.Text.Accent, group, 4.5)
	c.Text.AccentStrong = EnsureContrast(c.Text.AccentStrong, c.Accent.Subtle, 4.5)
	c.Text.SelectedAccent = EnsureContrast(c.Text.SelectedAccent, c.State.SelectedAccent, 4.5)
	c.Success.Text = EnsureContrast(c.Success.Text, c.Success.Subtle, 4.5)
	c.Warning.Text = EnsureContrast(c.Warning.Text, c.Warning.Subtle, 4.5)
	c.Warning.TextStrong = EnsureContrast(c.Warning.TextStrong, c.Warning.Subtle, 4.5)
	c.Danger.Text = EnsureContrast(c.Danger.Text, c.Danger.Subtle, 4.5)
	c.Accent.Solid, c.Accent.Hover, c.Accent.Pressed = strengthenSolidStates(
		c.Accent.Solid, c.Accent.Hover, c.Accent.Pressed, c.Text.OnAccent,
	)
	c.Danger.Solid, c.Danger.Hover, c.Danger.Pressed = strengthenSolidStates(
		c.Danger.Solid, c.Danger.Hover, c.Danger.Pressed, c.Danger.OnSolid,
	)
	c.Icon.Default = EnsureContrast(c.Icon.Default, group, 4.5)
	c.Icon.Subtle = EnsureContrast(c.Icon.Subtle, group, 4.5)
	c.Icon.Faint = EnsureContrast(c.Icon.Faint, group, 3)
	c.Border.Control = EnsureContrast(c.Border.Control, c.Surface.Control, 3)
	c.Border.Field = EnsureContrast(c.Border.Field, group, 4.5)
	c.Border.FieldHover = EnsureContrast(c.Border.FieldHover, group, 7)
	c.Border.SettingsRow = EnsureContrast(c.Border.SettingsRow, group, 3)
	c.Border.Raised = EnsureContrast(Composite(c.Border.Raised, c.Surface.Raised), c.Surface.Raised, 3.1)
	c.Switch.KnobOff = EnsureContrast(c.Switch.KnobOff, c.Border.ControlHover, 3)
	c.Status.Scrollbar = WithAlpha(c.Status.Scrollbar, .75)
	c.Focus.Ring = EnsureContrast(c.Focus.Ring, group, 7)

	for _, outline := range []*Shadow{&s.Shadow.ControlFocus, &s.Shadow.InputFocus, &s.Shadow.InputError, &s.Shadow.FocusRing} {
		layers := slices.Clone(*outline)
		layers[0].Color = EnsureContrast(layers[0].Color, group, 7)
		layers[0].Spread = max(2, layers[0].Spread)
		*outline = layers
	}
	// These panels can appear over another panel with the same fill.
	// Keep their existing elevation shadows beneath the accessibility outline.
	rim := Shadow{{Spread: s.Size.Divider, Color: c.Border.Raised}}
	for _, shadow := range []*Shadow{&s.Shadow.Lift, &s.Shadow.Dialog, &s.Shadow.Modal, &s.Shadow.Tooltip} {
		*shadow = slices.Concat(rim, *shadow)
	}
}

func strengthenSolidStates(solid, hover, pressed, ink color.NRGBA) (color.NRGBA, color.NRGBA, color.NRGBA) {
	solid = EnsureContrast(solid, ink, 4.5)
	hover = EnsureContrast(hover, ink, 4.5)
	pressed = EnsureContrast(pressed, ink, 4.5)
	target := contrastingNeutral(ink)
	if hover == solid {
		hover = Mix(solid, target, .12)
	}
	if pressed == solid || pressed == hover {
		pressed = Mix(hover, target, .15)
	}
	return solid, hover, pressed
}
