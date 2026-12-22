package uikit

import (
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type ButtonVariant uint8

const (
	ButtonSecondary ButtonVariant = iota
	ButtonPrimary
	ButtonPlain
	ButtonDanger
	ButtonDangerPlain
)

type ButtonProps struct {
	Variant  ButtonVariant
	Size     Size
	Icon     IconName
	Leading  *ui.SVG
	Kbd      string
	Loading  bool
	Disabled bool
	Motion   MotionMode
	Surface  *theme.Theme
}

// ControlFill animates interaction while keeping the fill in the current palette.
func ControlFill(t *theme.Theme, e ui.Element, rest ui.Color) ui.Color {
	s := t.Color.Surface
	return animatedControlFill(e, rest, Color(s.ControlStrong), Color(s.ControlPressed), t.Motion.Duration.Focus)
}

// RaisedFill animates an elevated surface sitting on Surface.Sunken without
// crossing through the sunken backdrop during hover or press.
func RaisedFill(t *theme.Theme, element ui.Element) ui.Color {
	hover, pressed := t.Color.State.Hover, t.Color.Surface.SettingsGroup
	if t.IsDark {
		hover, pressed = t.Color.Surface.Control, t.Color.Surface.ControlStrong
	}
	return animatedControlFill(element, Color(t.Color.Surface.Raised), Color(hover), Color(pressed), t.Motion.Duration.Focus)
}

func scopedControlFill(c *ui.Context, t *theme.Theme, element ui.Element) ui.Color {
	scoped := c.Theme()
	return animatedControlFill(element, scoped.Surface, scoped.SurfaceHover, scoped.SurfacePressed, t.Motion.Duration.Focus)
}

func animatedControlFill(e ui.Element, rest, hovered, pressed ui.Color, duration time.Duration) ui.Color {
	var hover, press float32
	if !e.IsDisabled() {
		if e.Hovered() {
			hover = 1
		}
		if e.Pressed() {
			press = 1
		}
	}
	fill := rest.Mix(hovered, Visual(e, "control-hover", hover, duration))
	return fill.Mix(pressed, Visual(e, "control-press", press, duration))
}

func styleFilledButton(c *ui.Context, t *theme.Theme, e ui.Element) {
	e.Border(t.Size.Divider, Color(t.Color.Border.Outline)).
		Background(scopedControlFill(c, t, e))
}

func styleButton(c *ui.Context, e ui.Element, t *theme.Theme, variant ButtonVariant, radius float32) ui.Color {
	if variant == ButtonSecondary {
		styleFilledButton(c, t, e)
		return Color(t.Color.Text.Strong)
	}
	bg, hover, pressed, fg := t.Color.Fill.Quiet, t.Color.Surface.Control, t.Color.Surface.ControlStrong, t.Color.Text.Strong
	switch variant {
	case ButtonPrimary:
		bg, hover, pressed, fg = t.Color.Accent.Solid, t.Color.Accent.Hover, t.Color.Accent.Pressed, t.Color.Text.OnAccent
	case ButtonPlain:
		bg.A = 0
	case ButtonDanger:
		bg, hover, pressed, fg = t.Color.Danger.Solid, t.Color.Danger.Hover, t.Color.Danger.Pressed, t.Color.Danger.OnSolid
	case ButtonDangerPlain:
		bg, hover, pressed, fg = t.Color.Danger.Subtle, t.Color.Danger.Subtle, t.Color.Danger.Subtle, t.Color.Danger.Text
		bg.A = 0
	}
	state := 0
	if !e.IsDisabled() {
		if e.Pressed() {
			state = 2
		} else if e.Hovered() {
			state = 1
		}
	}
	shades := [3]ui.Color{Color(bg), Color(hover), Color(pressed)}
	animation := Tween(t.Motion.Duration.Focus)
	switch variant {
	case ButtonPrimary, ButtonDanger:
		// Animate the interaction, so a theme change replaces fill and text together.
		DrawScalar(c, e, "solid-button-state", float32(state), animation, false, func(p *ui.Painter, r ui.Rect, position float32) {
			fill := shades[0].Mix(shades[1], position)
			if position > 1 {
				fill = shades[1].Mix(shades[2], position-1)
			}
			p.Fill(r, fill, radius)
		})
	default:
		paintBackground(e, localPaintColor(c, e, "background", shades[state], animation), radius)
	}
	return Color(fg)
}

func Button(c *ui.Context, label string, props ButtonProps) ui.Element {
	t := props.Surface
	if t == nil {
		t = theme.Current()
	}

	height, padding, radius := t.Size.Control, float32(9), t.Radius.Control
	switch props.Size {
	case SizeSm, SizeXs:
		height, padding, radius = t.Size.ControlSm, 9, t.Radius.ControlSm
	case SizeLg:
		height, padding = t.Size.ButtonLarge, 14
	}
	disabled := props.Disabled || props.Loading
	e := ui.ButtonBase(c).Height(height).Padding(0, padding).Gap(6).
		Radius(radius).FontSize(t.Font.Size.Body).Label(label).Disabled(disabled).FocusRing(false)
	fg := styleButton(c, e, t, props.Variant, radius)
	e.TextColor(fg)
	if e.FocusVisible() && !disabled {
		Shadow(e, t.Shadow.ControlFocus)
	}
	if props.Kbd != "" {
		e.Description(label + " " + props.Kbd)
	}
	e.Children(func() {
		if props.Loading {
			size := SizeSm
			if props.Icon != "" || props.Leading != nil {
				size = SizeMd
			}
			spinner(c, SpinnerProps{Size: size, Label: locales.T("messageProcessing2"), Motion: props.Motion}, fg).PassThrough()
		} else if props.Icon != "" {
			ui.Icon(c, IconSVG(props.Icon)).Size(t.Size.Icon, t.Size.Icon).PassThrough()
		} else if props.Leading != nil {
			ui.Icon(c, props.Leading).Size(t.Size.Icon, t.Size.Icon).PassThrough()
		}
		if label != "" {
			ui.Text(c, label).SingleLine().PassThrough()
		}
		if props.Kbd != "" {
			tone := KbdKeycap
			switch props.Variant {
			case ButtonPrimary:
				tone = KbdOnAccent
			case ButtonDanger:
				tone = kbdOnDanger
			}
			Kbd(c, props.Kbd, KbdProps{Tone: tone}).MarginStart(6 - 6)
		}
	})
	return StyleDisabled(e, disabled)
}

func StyleDisabled(e ui.Element, disabled bool) ui.Element {
	e.Disabled(false)
	if disabled && !e.IsDisabled() {
		e.Disabled(true)
		// MyGo already paints Disabled at 0.5; compensate to the token's total.
		// A disabled ancestor owns the fade for its entire subtree.
		e.Opacity(theme.Current().Opacity.Disabled / 0.5)
	}
	return e
}

func styleIconButton(c *ui.Context, e ui.Element, t *theme.Theme, variant IconVariant, on bool) ui.Color {
	e.Radius(t.Radius.ControlSm).FocusRing(false)
	if e.FocusVisible() && !e.IsDisabled() {
		Shadow(e, t.Shadow.ControlFocus)
	}
	if variant == IconFilled && !on {
		styleFilledButton(c, t, e)
		if e.Hovered() && !e.IsDisabled() {
			return Color(t.Color.Text.Primary)
		}
		return Color(t.Color.Icon.Default)
	}
	bg, ink := ui.Transparent, Color(t.Color.Icon.Default)
	if on {
		bg, ink = Color(t.Color.State.Pressed), Color(t.Color.Text.Primary)
	}
	hover, pressed := Color(t.Color.State.Hover), Color(t.Color.State.Pressed)
	if variant == IconOnGroup {
		hover, pressed = c.Theme().Surface, c.Theme().SurfaceHover
	} else if variant == IconOnPopup {
		over, down := t.PopupActionFills(BackdropTranslucent(c))
		hover, pressed = Color(over), Color(down)
	} else if variant == IconOnWindow {
		hover = Color(t.Color.State.OnWindow)
		if runtime.GOOS == "windows" || (c.Vibrancy() && !c.Preferences().HighContrast) {
			hover, pressed = Color(t.Color.State.RailHover), Color(t.Color.State.RailPressed)
		}
		if on {
			bg, ink = Color(t.Color.Accent.Tint10), Color(t.Color.Accent.Indicator)
			hover, pressed = Color(t.Color.Accent.Tint28), Color(t.Color.Accent.Tint35)
		}
	} else if on {
		hover = bg
	}
	if !e.IsDisabled() {
		switch {
		case e.Pressed():
			bg = pressed
		case e.Hovered():
			bg = hover
			if !on {
				ink = Color(t.Color.Text.Primary)
			}
		}
	}
	fade := Tween(t.Motion.Duration.Focus)
	paintBackground(e, localPaintColor(c, e, "background", bg, fade), t.Radius.ControlSm)
	return ink
}

type ToggleProps struct {
	Label    string
	Disabled bool
	Motion   MotionMode
}

func Switch(c *ui.Context, value *bool, props ToggleProps) ui.Element {
	t := theme.Current()

	e := ui.SwitchBase(c, value).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Radius(t.Size.SwitchHeight / 2).
		Label(props.Label).Disabled(props.Disabled).FocusRing(false)
	target := float32(0)
	if *value {
		target = 1
	}
	pressTarget := float32(0)
	if e.Pressed() && !e.IsDisabled() {
		pressTarget = 1
	}
	type switchMotion struct {
		knob  paintScalar
		press paintScalar
	}
	motion := ui.Local(e, "uikit.switch.motion", func() switchMotion { return switchMotion{} })
	now, instant := c.Now(), MotionReduced(c, props.Motion) || c.Instant()
	knobSpring := Spring(t.Motion.Spring.Smooth)
	knobSpring.Precision = 0.01
	motion.knob.Set(now, target, ui.Animation{Spring: knobSpring}, instant)
	motion.press.Set(now, pressTarget, Tween(t.Motion.Duration.Fast), instant)
	trackOff, trackOn := Color(t.Color.Border.ControlHover), Color(t.Color.Accent.Solid)
	knobOff, knobOn := Color(t.Color.Switch.KnobOff), Color(t.Color.Text.OnAccent)
	rtl := c.Direction() == ui.RightToLeft
	if e.FocusVisible() && !e.IsDisabled() {
		Shadow(e, t.Shadow.ControlFocus)
	}
	e.Draw(func(painter *ui.Painter, rect ui.Rect) {
		sampleAt := painter.Now()
		position, movingKnob := motion.knob.Sample(sampleAt)
		press, movingPress := motion.press.Sample(sampleAt)
		if movingKnob || movingPress {
			painter.AnimationFrame()
		}
		colorMix := min(max(position, 0), 1)
		painter.Fill(rect, trackOff.Mix(trackOn, colorMix), rect.H/2)
		stretch := press * 2
		at := position
		if rtl {
			at = 1 - at
		}
		diameter := rect.H - 2*2
		knob := ui.Rect{X: rect.X + 2 + at*(rect.W-rect.H-stretch), Y: rect.Y + 2, W: diameter + stretch, H: diameter}
		for _, shadow := range t.Shadow.SwitchKnob {
			painter.Shadow(knob, diameter/2, shadow.X, shadow.Y, shadow.Blur, shadow.Spread, Color(shadow.Color))
		}
		painter.Fill(knob, knobOff.Mix(knobOn, colorMix), diameter/2)
	})
	return StyleDisabled(e, props.Disabled)
}

type CheckProps struct {
	Mixed, Disabled bool
	Motion          MotionMode
	// HideLabel keeps label for accessibility only, for a box in a table cell
	// whose column header already names it.
	HideLabel bool
}

func Checkbox(c *ui.Context, value *bool, label string, options ...CheckProps) ui.Element {
	props := CheckProps{}
	if len(options) > 0 {
		props = options[0]
	}
	t := theme.Current()

	row := ui.CheckboxBase(c, value).Gap(8).AlignItems(ui.Center).
		Label(label).Disabled(props.Disabled).FocusRing(false)
	if props.Mixed {
		row.Mixed()
	}
	row.Children(func() {
		active := *value || props.Mixed
		bgTarget, borderTarget := ui.Transparent, Color(t.Color.Border.Check)
		if active {
			bgTarget, borderTarget = Color(t.Color.Accent.Indicator), Color(t.Color.Accent.Indicator)
		} else if row.Hovered() && !row.IsDisabled() {
			borderTarget = Color(t.Color.Accent.Indicator)
		}
		anim := Tween(t.Motion.Duration.Focus)
		box := ui.Box(c).Size(t.Size.Check, t.Size.Check).Radius(t.Radius.Keycap).Shrink(0).PassThrough()
		bg := localPaintColor(c, box, "bg", bgTarget, anim)
		border := localPaintColor(c, box, "border", borderTarget, anim)
		if row.FocusVisible() && !row.IsDisabled() {
			Shadow(box, t.Shadow.ControlFocus)
		}
		reduced := MotionReduced(c, props.Motion)
		box.Draw(func(painter *ui.Painter, rect ui.Rect) {
			fill := bg.frame(painter)
			if fill.A > 0 {
				painter.Fill(rect, fill, t.Radius.Keycap)
			}
			painter.Stroke(rect, border.frame(painter), t.Radius.Keycap, t.Size.Divider)
			if fill.A == 0 {
				return
			}
			alpha := float32(fill.A) / 255
			markProgress := alpha
			if reduced {
				markProgress = 1
			}
			ink := Color(t.Color.Accent.OnIndicator).Alpha(alpha)
			if props.Mixed {
				w := (rect.W / 2) * markProgress
				mark := ui.Rect{X: rect.X + (rect.W-w)/2, Y: rect.Y + rect.H/2 - t.Size.Divider/2,
					W: w, H: t.Size.Divider}
				painter.Fill(mark, ink, t.Size.Divider/2)
				return
			}
			var mark ui.Path
			x0, y0 := rect.X+rect.W/4, rect.Y+rect.H/2
			x1, y1 := rect.X+rect.W*0.45, rect.Y+rect.H*0.7
			x2, y2 := rect.X+rect.W*0.8, rect.Y+rect.H*0.3
			mark.MoveTo(x0, y0)
			if markProgress <= 0.45 {
				k := markProgress / 0.45
				mark.LineTo(x0+(x1-x0)*k, y0+(y1-y0)*k)
			} else {
				k := (markProgress - 0.45) / 0.55
				mark.LineTo(x1, y1).LineTo(x1+(x2-x1)*k, y1+(y2-y1)*k)
			}
			painter.StrokePath(&mark, t.Size.Divider*2, ink)
		})
		if !props.HideLabel {
			ui.Text(c, label).FontSize(t.Font.Size.Body).PassThrough()
		}
	})
	return StyleDisabled(row, props.Disabled)
}

func Radio[T comparable](c *ui.Context, selected *T, value T, label string, options ...CheckProps) ui.Element {
	props := CheckProps{}
	if len(options) > 0 {
		props = options[0]
	}
	t := theme.Current()

	row := ui.RadioBase(c, selected, value).Gap(8).AlignItems(ui.Center).
		Label(label).Disabled(props.Disabled).FocusRing(false)
	row.Children(func() {
		on := *selected == value
		borderTarget, dotTarget := Color(t.Color.Border.Check), float32(0)
		if on {
			borderTarget, dotTarget = Color(t.Color.Accent.Indicator), 1
		} else if row.Hovered() && !row.IsDisabled() {
			borderTarget = Color(t.Color.Accent.Indicator)
		}
		circle := ui.Box(c).Size(t.Size.Check, t.Size.Check).Radius(t.Size.Check / 2).Shrink(0).PassThrough()
		if row.FocusVisible() && !row.IsDisabled() {
			Shadow(circle, t.Shadow.ControlFocus)
		}
		animation := Tween(t.Motion.Duration.Focus)
		border := localPaintColor(c, circle, "border", borderTarget, animation)
		alpha := ui.Local(circle, "dot-alpha", func() paintScalar { return paintScalar{} })
		alpha.Set(c.Now(), dotTarget, animation, c.Instant())
		reduced := MotionReduced(c, props.Motion)
		scale := ui.Local(circle, "dot-scale", func() paintScalar { return paintScalar{} })
		scale.Set(c.Now(), dotTarget, ui.Animation{Spring: Spring(t.Motion.Spring.Smooth)}, reduced || c.Instant())
		circle.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Stroke(r, border.frame(p), r.W/2, t.Size.Divider)
			opacity, size := alpha.frame(p), t.Size.RadioDot*scale.frame(p)
			if reduced {
				size = t.Size.RadioDot
			}
			if opacity > 0 && size > 0 {
				dot := ui.Rect{X: r.X + (r.W-size)/2, Y: r.Y + (r.H-size)/2, W: size, H: size}
				p.Fill(dot, Color(t.Color.Accent.Indicator).Alpha(opacity), size/2)
			}
		})
		ui.Text(c, label).FontSize(t.Font.Size.Body).PassThrough()
	})
	return StyleDisabled(row, props.Disabled)
}

type InputProps struct {
	Label, Placeholder string
	Handle             *ui.Handle
	Mono               bool
	Leading            IconName
	LeadingSVG         *ui.SVG
	Trailing           func()
	Error              string
	ErrorAbove         bool
	ReadOnly, Disabled bool
	Width              float32
	DeferStyle         bool
	Motion             MotionMode
}

// Input returns the actual text control so Changed, Submitted and Bind retain
// their native meanings, including when decorations surround the field.
func Input(c *ui.Context, value *string, p InputProps) ui.Element {
	t := theme.Current()

	var input ui.Element
	build := func() {
		input = ui.TextInputBase(c, value).Height(t.Size.Control).FillWidth().MinWidth(0).
			Padding(0, 9).Radius(t.Radius.Control).FontSize(t.Font.Size.Body).FixedLineHeight(t.Font.LineHeight.Input).
			TextColor(Color(t.Color.Text.Primary)).Label(p.Label).
			ReadOnly(p.ReadOnly).Disabled(p.Disabled).FocusRing(false)
		if p.Handle != nil {
			input.Bind(p.Handle)
		}
		input.Placeholder(p.Placeholder).PlaceholderColor(Color(t.Color.Text.InputPlaceholder))
		if p.Mono {
			input.Font(t.Font.Family.Mono).FontSize(t.Size.InputMonoSize).LetterSpacing(t.Font.Tracking.InputMono)
		}
		if p.Width > 0 && p.Leading == "" && p.LeadingSVG == nil && p.Trailing == nil {
			input.Width(p.Width)
		}
	}
	if p.Leading != "" || p.LeadingSVG != nil || p.Trailing != nil {
		root := ui.Row(c).Height(t.Size.Control).MinWidth(0)
		if p.Width > 0 {
			root.Width(p.Width)
		} else {
			root.FillWidth()
		}
		root.Children(func() {
			build()
			if p.Leading != "" || p.LeadingSVG != nil {
				input.PaddingStart(9 + t.Size.IconSm + 7)
				leading := ui.Row(c).Absolute().Top(0).Bottom(0).Start(9).Center().PassThrough()
				if p.Disabled {
					leading.Opacity(t.Opacity.Disabled)
				}
				leading.Children(func() {
					if p.LeadingSVG != nil {
						ui.Icon(c, p.LeadingSVG).Size(t.Size.IconSm, t.Size.IconSm).TextColor(Color(t.Color.Text.Tertiary)).PassThrough()
					} else {
						Icon(c, p.Leading, IconProps{Size: SizeSm}).TextColor(Color(t.Color.Text.Tertiary)).PassThrough()
					}
				})
			}
			if p.Trailing != nil {
				input.PaddingEnd(t.Size.Control)
				StyleDisabled(ui.Row(c).Absolute().Top(0).Bottom(0).End(0).Center(), p.Disabled).Children(p.Trailing)
			}
		})
	} else {
		build()
	}
	trailingInset := float32(0)
	if p.Trailing != nil {
		trailingInset = t.Size.Control
	}
	*ui.Local(input, "uikit.input.trailing-inset", func() float32 { return 0 }) = trailingInset
	*ui.Local(input, "uikit.input.error-above", func() bool { return false }) = p.ErrorAbove
	StyleDisabled(input, p.Disabled)
	if !p.DeferStyle {
		StyleFormControl(c, input, p.Error)
	}
	return input
}

type fieldErrorOptions struct {
	showBubble   bool
	drawIcon     bool
	announce     bool
	skipAriaBind bool
}

type fieldErrorState struct {
	announced        string
	anchorVisible    bool
	paintedThisBuild bool
}

// StyleFormControl is applied once, after this frame's edit and blur validation.
func StyleFormControl(c *ui.Context, e ui.Element, message string) ui.Element {
	focused := e.Focused()
	return styleFormControlWithOptions(c, e, message, focused, fieldErrorOptions{
		showBubble: focused || e.Hovered(),
		drawIcon:   true,
		announce:   focused,
	})
}

// styleFormControl applies border, fill, and ARIA error styling without a
// floating bubble or announcement (used by controls that surface errors inline,
// such as ShortcutField).
func styleFormControl(c *ui.Context, e ui.Element, message string, focused bool) ui.Element {
	return styleFormControlWithOptions(c, e, message, focused, fieldErrorOptions{})
}

type fieldErrorBubbleKey struct {
	owner uint64
}

func styleFormControlWithOptions(c *ui.Context, e ui.Element, message string, focused bool, opts fieldErrorOptions) ui.Element {
	p := theme.Current()
	border := p.Color.Border.Input
	if message != "" && !opts.skipAriaBind {
		e.Error(message)
	}
	var hover, focus, extra float32
	if !e.IsDisabled() {
		if focused {
			focus = 1
			border = p.Color.Focus.Ring
			extra = p.Shadow.InputFocus[0].Spread - p.Size.Divider
		} else if e.Hovered() {
			hover = 1
			border = p.Color.Border.InputHover
		}
		if message != "" {
			border = p.Shadow.InputError[0].Color
			extra = p.Shadow.InputError[0].Spread - p.Size.Divider
		}
	}
	// Animate interaction only. The fill must switch themes with the text.
	duration := p.Motion.Duration.Focus
	local := c.Theme()
	fill := local.Surface.Mix(local.SurfaceHover, Visual(e, "input-hover", hover, duration))
	focusFill := *modalBackground(c)
	if focusFill == ui.Transparent {
		focusFill = Color(p.Color.Surface.Input)
	}
	fill = fill.Mix(focusFill, Visual(e, "input-focus", focus, duration))
	// Keep the border's space even when transparent so focus never moves the text.
	edge := e.AnimateColor("border", Color(border), Tween(duration))
	e.Background(fill).Border(p.Size.Divider, edge)
	if extra > 0 {
		e.InsetShadow(0, 0, 0, extra, edge)
	}
	attachFieldError(c, e, message, opts)
	return e
}

func fieldErrorIconInsets(width, trailing float32) (rightPad, gap float32) {
	if trailing > 0 {
		return trailing + 2, 6
	}
	if width < 108 {
		return 7, 4
	}
	return 9, 6
}

func rectVisibleInClip(r, vis ui.Rect) bool {
	if r.W <= 0 || r.H <= 0 || vis.W <= 0 || vis.H <= 0 {
		return false
	}
	iw := min(r.X+r.W, vis.X+vis.W) - max(r.X, vis.X)
	ih := min(r.Y+r.H, vis.Y+vis.H) - max(r.Y, vis.Y)
	return iw >= min(r.W, vis.W)*0.5 && ih >= min(r.H, vis.H)*0.5
}

func attachFieldError(c *ui.Context, e ui.Element, message string, opts fieldErrorOptions) {
	state := ui.Local(e, "uikit.field-error.state", func() fieldErrorState {
		return fieldErrorState{anchorVisible: true}
	})
	if message == "" || e.IsDisabled() {
		*state = fieldErrorState{anchorVisible: true}
		return
	}
	if opts.announce && state.announced != message {
		c.Announce(message)
		state.announced = message
	}
	if !opts.showBubble {
		state.anchorVisible = true
	}
	t := theme.Current()
	trailing := *ui.Local(e, "uikit.input.trailing-inset", func() float32 { return 0 })
	size := t.Size.FormErrorIcon
	minWidth := 68 + trailing
	padded := false
	if opts.drawIcon {
		if b := e.Bounds(); b.W >= minWidth {
			rightPad, gap := fieldErrorIconInsets(b.W, trailing)
			e.PaddingEnd(rightPad + size + gap)
			padded = true
		}
	}
	// Only install DrawOver when rendering an icon or tracking scroll clipping
	// for an active bubble; this avoids clobbering SelectPopupViewport's DrawOver
	// while a dropdown popup is open.
	if opts.drawIcon || opts.showBubble {
		state.paintedThisBuild = false
		rtl := c.Direction() == ui.RightToLeft
		icon := IconSVG(IconAlertCircle)
		ink := Color(t.Color.Danger.Text)
		e.DrawOver(func(p *ui.Painter, r ui.Rect) {
			state.paintedThisBuild = true
			if opts.drawIcon && r.W >= minWidth {
				if !padded {
					c.Invalidate()
				}
				rightPad, _ := fieldErrorIconInsets(r.W, trailing)
				x := r.X + r.W - rightPad - size
				if rtl {
					x = r.X + rightPad
				}
				y := r.Y + (r.H-size)/2
				p.Icon(icon, ui.Rect{X: x, Y: y, W: size, H: size}, ink)
			}
			if opts.showBubble {
				if vis := rectVisibleInClip(r, p.Visible()); vis != state.anchorVisible {
					state.anchorVisible = vis
					c.Invalidate()
				}
			}
		})
	}
	if !opts.showBubble || !state.anchorVisible {
		return
	}
	above := *ui.Local(e, "uikit.input.error-above", func() bool { return false })
	at, self := ui.AnchorBottomStart, ui.AnchorTopStart
	marginTop, marginBottom := float32(4), float32(0)
	enterY := float32(-3)
	if above {
		at, self = ui.AnchorTopStart, ui.AnchorBottomStart
		marginTop, marginBottom = 0, 4
		enterY = 3
	}
	ui.Overlay(c.Key(fieldErrorBubbleKey{owner: e.ID()}), func() {
		reduced := c.Preferences().ReduceMotion
		enter := ui.Motion{Y: enterY}
		if reduced {
			enter = ui.Motion{}
		}
		bubble := Shadow(
			ui.Row(c).
				AttachTo(e, at, self).
				Margin(marginTop, 0, marginBottom, 0).
				MaxWidth(t.Size.TooltipMaxWidth).
				Padding(5, 9).
				Gap(5).
				AlignItems(ui.Start).
				Radius(t.Radius.Control).
				Background(Color(t.Color.Danger.Subtle)).
				PassThrough().
				Role(ui.RoleStatus).
				Label(message).
				Transition(ui.ElementTransition{
					Duration: t.Motion.Duration.Fast,
					Colors:   reduced,
					Enter:    &enter,
					Exit:     &ui.Motion{},
				}),
			t.Shadow.Tooltip,
		)
		bubble.Children(func() {
			ui.Icon(c, IconSVG(IconAlertCircle)).Size(t.Size.FormErrorIcon, t.Size.FormErrorIcon).
				Margin(1.5, 0, 0, 0).Shrink(0).TextColor(Color(t.Color.Danger.Text)).PassThrough()
			ui.Text(c, message).MinWidth(0).FontSize(t.Font.Size.Footnote).
				TextColor(Color(t.Color.Danger.Text)).PassThrough()
		})
		// A 1x1 viewport-anchored observer stays unculled even if AttachTo places
		// the bubble outside the window, catching fully culled scroll anchors.
		ui.Box(c.Key("visibility")).Absolute().Left(0).Top(0).Size(1, 1).
			PassThrough().Role(ui.RoleNone).DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			if !state.paintedThisBuild && state.anchorVisible {
				state.anchorVisible = false
				c.Invalidate()
			}
		})
	})
}

type PasswordParts struct {
	Root, Input, Toggle ui.Element
}

func PasswordInput(c *ui.Context, value *string, p InputProps) PasswordParts {
	t := theme.Current()
	parts := PasswordParts{Root: ui.Row(c).FillWidth().MinWidth(0)}
	shown := ui.Local(parts.Root, "uikit.password.reveal", func() bool { return false })
	parts.Root.Children(func() {
		deferStyle := p.DeferStyle
		inner := p
		inner.DeferStyle = true
		parts.Input = Input(c.Key("input"), value, inner).Grow(1).PaddingEnd(t.Size.Control)
		*ui.Local(parts.Input, "uikit.input.trailing-inset", func() float32 { return 0 }) = t.Size.Control
		if !deferStyle {
			StyleFormControl(c, parts.Input, p.Error)
		}
		label := locales.T("messageShowPassword")
		if *shown {
			label = locales.T("messageHidePassword")
		}
		icon := IconEye
		if *shown {
			icon = IconEyeOff
		}
		parts.Toggle = IconButton(c, icon, IconButtonProps{Label: label, Key: "reveal", Size: SizeXs, Disabled: p.Disabled}).
			Absolute().End(4.5).Top((t.Size.Control - t.Size.ControlXs) / 2)
		if parts.Toggle.Clicked() {
			*shown = !*shown
		}
		if !*shown {
			parts.Input.Password()
		}
	})
	return parts
}

// PortInput deliberately retains the raw text, including an empty in-progress
// edit; protocol defaults and persistence belong to the session draft.
func PortInput(c *ui.Context, value *string, p InputProps) ui.Element {
	p.Mono = true
	if *value != "" {
		port, err := strconv.Atoi(*value)
		if err != nil || port < 1 || port > 65535 {
			p.Error = locales.T("messagePortMustBeBetweenAnd")
		}
	}
	return Input(c, value, p)
}

type NumberInputProps struct {
	Key            any
	Label          string
	Min, Max, Step float64
	Width          float32
}

// NumberInput keeps partial text edits while allowing the field width to differ
// from MyGo's fixed 80px NumberInput field.
func NumberInput(c *ui.Context, value *float64, props NumberInputProps) bool {
	t := theme.Current()
	row := ui.Row(c).Key(props.Key).Gap(6).Shrink(0).AlignItems(ui.Center)
	decimals := 0
	if stepText := strconv.FormatFloat(props.Step, 'f', -1, 64); strings.Contains(stepText, ".") {
		decimals = len(stepText) - strings.IndexByte(stepText, '.') - 1
	}
	format := func(v float64) string {
		return strconv.FormatFloat(v, 'f', decimals, 64)
	}
	text := ui.Local(row, "uikit.number.text", func() string { return format(*value) })
	previous, previousText := *value, *text
	set := func(v float64) {
		v = math.Max(props.Min, math.Min(props.Max, v))
		factor := math.Pow10(decimals)
		*value = math.Round(v*factor) / factor
	}
	row.Children(func() {
		input := Input(c.Key("value"), text, InputProps{Label: props.Label}).Width(props.Width).Shrink(0)
		if input.Changed() {
			if v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(*text), " ", ""), 64); err == nil && v >= props.Min && v <= props.Max {
				set(v)
			}
		}
		if input.Shortcut(0, ui.KeyUp) {
			set(*value + props.Step)
			*text = format(*value)
		}
		if input.Shortcut(0, ui.KeyDown) {
			set(*value - props.Step)
			*text = format(*value)
		}
		if !input.Focused() {
			*text = format(*value)
		}
		if ui.Stepper(c, value, props.Min, props.Max, props.Step).Width(20).Height(t.Size.Control).
			BorderColor(Color(t.Color.Border.Outline)).Label(props.Label).Changed() {
			*text = format(*value)
		}
	})
	if *text != previousText {
		c.AnimationFrame()
	}
	return *value != previous
}

type SearchVariant uint8

const (
	SearchSunken SearchVariant = iota
	SearchFilter
)

type SearchProps struct {
	Variant                 SearchVariant
	Label, Placeholder, Kbd string
	Icon                    *ui.SVG
	Handle                  *ui.Handle
	Height                  float32
	Disabled, ReadOnly      bool
}

type SearchParts struct {
	Root, Input, Clear ui.Element
	Changed            bool
}

// SearchField keeps the input's full hit area; only its clear action takes a
// separate hit target. Cmd+F remains scoped to the active page by its caller.
func SearchField(c *ui.Context, value *string, props SearchProps) SearchParts {
	previous := *value
	t := theme.Current()

	height := props.Height
	if height == 0 {
		height = t.Size.ControlLg
	}
	shortcut := props.Kbd
	rightPadding, leftPadding := float32(9), float32(9)
	if props.Icon != nil {
		leftPadding += t.Size.Icon + 6
	}
	clear := props.Variant == SearchFilter && *value != "" && !props.ReadOnly
	parts := SearchParts{Root: ui.Box(c).Height(height).Shrink(0).Radius(t.Radius.Control).Disabled(props.Disabled)}
	if shortcut != "" && !clear {
		type shortcutWidthCache struct {
			text, family string
			size, width  float32
		}
		cached := ui.Local(parts.Root, "uikit.search.kbd-width", func() shortcutWidthCache { return shortcutWidthCache{} })
		if cached.text != shortcut || cached.family != t.Font.Family.Ui || cached.size != t.Font.Size.Caption {
			cached.text, cached.family, cached.size = shortcut, t.Font.Family.Ui, t.Font.Size.Caption
			cached.width, _ = ui.ShapeText(shortcut, ui.Font{Family: t.Font.Family.Ui, Size: t.Font.Size.Caption}, 0).Size()
		}
		rightPadding += cached.width + 6
	}
	if clear {
		rightPadding += height
	}
	if props.Variant == SearchSunken {
		parts.Root.Margin(0, 12, 8, 12)
	}
	parts.Root.Children(func() {
		parts.Input = ui.TextInputBase(c.Key("input"), value).Fill().MinWidth(0).
			Padding(0, rightPadding, 0, leftPadding).Radius(t.Radius.Control).
			FontSize(t.Font.Size.Body).FixedLineHeight(t.Font.LineHeight.Input).TextColor(Color(t.Color.Text.Primary)).
			Placeholder(props.Placeholder).PlaceholderColor(Color(t.Color.Text.InputPlaceholder)).
			Label(props.Label).ReadOnly(props.ReadOnly).FocusRing(false)
		if props.Handle != nil {
			parts.Input.Bind(props.Handle)
		}
		if shortcut != "" {
			parts.Input.Description(shortcut)
		}
		if !props.ReadOnly && *value != "" && parts.Input.Shortcut(0, ui.KeyEscape) {
			*value = ""
			c.Invalidate()
		}
		ui.Row(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(0, 9).
			Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
			if props.Icon != nil {
				ui.Icon(c, props.Icon).Size(t.Size.Icon, t.Size.Icon).Shrink(0).TextColor(Color(t.Color.Text.Secondary)).PassThrough()
			}
			ui.Spacer(c).PassThrough()
			if shortcut != "" && !clear {
				Kbd(c, shortcut, KbdProps{Tone: KbdFlat, FontSize: t.Font.Size.Caption, Text: &t.Color.Text.Tertiary}).Shrink(0)
			}
		})
		if clear {
			parts.Clear = IconButton(c, IconClose, IconButtonProps{Key: "clear", Label: locales.T("messageClearSearch")}).
				Absolute().Top(0).Bottom(0).Right(0).Size(height, height).KeepFocus()
			if parts.Clear.Clicked() {
				*value = ""
				parts.Input.Focus()
				c.Invalidate()
			}
		}
	})
	StyleDisabled(parts.Root, props.Disabled)
	styleFormControl(c, parts.Root, "", parts.Input.Focused())
	parts.Changed = parts.Input.Changed() || *value != previous
	return parts
}

type ChipInputProps struct {
	Label, Placeholder, Error string
	Mono                      bool
	Validate                  func(string) error
	PreserveCommas            bool
	CommitOnBlur              bool
	Disabled, ReadOnly        bool
	Handle                    *ui.Handle
	Draft                     *string
}

type ChipInputResult struct {
	Root, Input ui.Element
	Changed     bool
	Error       string
}

type chipIdentity struct {
	ID    uint64
	Value string
}

type chipIdentities struct {
	Next  uint64
	Items []chipIdentity
}

func (state *chipIdentities) sync(values []string) {
	previous := state.Items
	used := make([]bool, len(previous))
	state.Items = make([]chipIdentity, len(values))
	for index, value := range values {
		id := uint64(0)
		for old, item := range previous {
			if !used[old] && item.Value == value {
				id, used[old] = item.ID, true
				break
			}
		}
		if id == 0 {
			state.Next++
			id = state.Next
		}
		state.Items[index] = chipIdentity{ID: id, Value: value}
	}
}

func ChipInput(c *ui.Context, values *[]string, props ChipInputProps) ChipInputResult {
	t := theme.Current()

	previous := slices.Clone(*values)
	result := ChipInputResult{Root: ui.Row(c).FillWidth().MinHeight(t.Size.Control).Padding(4, 8).
		Gap(4).Wrap().Radius(t.Radius.Control).Role(ui.RoleGroup).
		Label(props.Label).Disabled(props.Disabled)}
	state := ui.Local(result.Root, "uikit.chips.identities", func() chipIdentities { return chipIdentities{} })
	state.sync(*values)
	pendingChange := ui.Local(result.Root, "uikit.chips.changed", func() bool { return false })
	changedBeforeBuild := *pendingChange
	*pendingChange = false
	entry := props.Draft
	if entry == nil {
		entry = ui.Local(result.Root, "uikit.chips.entry", func() string { return "" })
	}
	previousEntry := *entry
	focused := ui.Local(result.Root, "uikit.chips.focused", func() bool { return false })
	commit := func(value string) {
		if value == "" {
			return
		}
		*values = append(*values, value)
		*pendingChange = true
		*entry = ""
	}
	remove := -1
	result.Root.Children(func() {
		for index, item := range state.Items {
			invalid := false
			if props.Validate != nil {
				if err := props.Validate(item.Value); err != nil {
					invalid = true
				}
			}
			chip := ui.Row(c).Key(item.ID).Height(t.Size.ControlXs).Padding(0, 6).Gap(4).
				Radius(t.Radius.Chip).Background(Color(t.Color.Surface.InputChip)).AlignItems(ui.Center)
			if invalid {
				chip.Background(Color(t.Color.Danger.Subtle))
			}
			chip.Children(func() {
				text := ui.Text(c, item.Value).FontSize(t.Font.Size.Footnote).SingleLine().PassThrough()
				if props.Mono {
					text.Font(t.Font.Family.Mono)
				}
				if !props.ReadOnly {
					button := IconButton(c, IconClose, IconButtonProps{Key: "remove", Label: locales.T("messageDelete3") + item.Value, Size: SizeXs}).
						Size(t.Size.IconSm, t.Size.IconSm).Shrink(0)
					if button.Clicked() {
						remove = index
					}
				}
			})
		}
		result.Input = ui.TextInputBase(c.Key("entry"), entry).Height(t.Size.ControlXs).MinWidth(t.Size.FormLabel).Grow(1).
			FontSize(t.Size.InputMonoSize).FixedLineHeight(t.Font.LineHeight.Input).Placeholder(props.Placeholder).
			PlaceholderColor(Color(t.Color.Text.InputPlaceholder)).Label(props.Label).ReadOnly(props.ReadOnly).FocusRing(false)
		if props.Mono {
			result.Input.Font(t.Font.Family.Mono)
		}
		if props.Handle != nil {
			result.Input.Bind(props.Handle)
		}
		if !props.ReadOnly {
			result.Input.OnTextKey(func(key ui.TextKey) bool {
				if key.Mods != 0 {
					return false
				}
				if key.Key == ui.KeyEnter {
					commit(key.Text())
					key.SetText("")
					return true
				}
				if key.Key == ui.KeyBackspace && key.Text() == "" && len(*values) > 0 {
					*values = (*values)[:len(*values)-1]
					*pendingChange = true
					return true
				}
				return false
			})
		}
		if !props.ReadOnly && !props.PreserveCommas && result.Input.Changed() {
			// Character keys arrive as text edits, not OnTextKey events.
			remaining := *entry
			separated := false
			for {
				value, tail, found := strings.Cut(remaining, ",")
				if !found {
					break
				}
				separated = true
				commit(value)
				remaining = tail
			}
			if separated {
				*entry = remaining
				c.Invalidate()
			}
		}
		if props.CommitOnBlur && *focused && !result.Input.Focused() && !props.ReadOnly {
			commit(*entry)
		}
		*focused = result.Input.Focused()
	})
	if remove >= 0 {
		*values = slices.Delete(*values, remove, remove+1)
		c.Invalidate()
	}
	if props.Validate != nil {
		for _, value := range *values {
			if err := props.Validate(value); err != nil {
				result.Error = err.Error()
				break
			}
		}
	}
	result.Changed = changedBeforeBuild || *pendingChange || result.Input.Changed() || previousEntry != *entry || !slices.Equal(previous, *values)
	*pendingChange = false
	errMsg := result.Error
	if errMsg == "" {
		if result.Changed {
			if props.Error != "" {
				c.Invalidate()
			}
		} else {
			errMsg = props.Error
		}
	}
	if errMsg != "" {
		result.Input.Error(errMsg)
	}
	within := result.Root.FocusWithin()
	StyleDisabled(result.Root, props.Disabled)
	styleFormControlWithOptions(c, result.Root, errMsg, within, fieldErrorOptions{
		showBubble:   within || result.Root.Hovered(),
		drawIcon:     true,
		announce:     within,
		skipAriaBind: true,
	})
	return result
}

type SegItem struct {
	Label    string
	Icon     IconName
	IconSVG  *ui.SVG
	IconTone Tone
	Count    *int
	Detail   string
}

type SegmentedProps struct {
	Size             Size
	Fill             bool
	Label            string
	Cards            bool
	Motion           MotionMode
	CountMax         int
	SelectedIconTone Tone
}

func SegmentItems(labels []string) []SegItem {
	items := make([]SegItem, len(labels))
	for index, label := range labels {
		items[index] = SegItem{Label: label}
	}
	return items
}

func Segmented(c *ui.Context, selected *int, items []SegItem, props SegmentedProps) ui.Element {
	t := theme.Current()

	reduced := MotionReduced(c, props.Motion)
	parts := ui.SegmentedBase(c, selected, len(items))
	height := t.Size.SegmentedItem + 2*2
	if props.Size == SizeSm || props.Size == SizeXs {
		height = t.Size.ControlSm
	}
	parts.Track.Padding(2).Radius(t.Radius.Control).Background(Color(t.Color.Surface.SegmentTrack)).Label(props.Label)
	segmentRadius := t.Radius.ControlSm
	if props.Fill {
		parts.Track.FillWidth()
	}
	if props.Cards {
		parts.Track.Padding(4).Radius(t.Radius.Lift)
		segmentRadius = t.Radius.Control
	} else {
		parts.Track.Height(height).AlignSelf(ui.Start)
	}
	segments := make([]ui.Element, len(items))
	// A FormRow label can explicitly focus the compound host. On the rebuild
	// following that request, hand focus to the selected native radio.
	forwardFocus := parts.Track.Focused() && !parts.Track.IsDisabled()
	parts.Track.Children(func() {
		for index, item := range items {
			c.Key(item.Label)
			segment := parts.Segment(index).Radius(segmentRadius).Label(item.Label).
				Padding(0, 9).Gap(6)
			segments[index] = segment
			if forwardFocus && index == *selected {
				segment.Focus()
			}
			if props.Fill {
				segment.Grow(1).Basis(0).MinWidth(0)
			}
			if props.Cards {
				segment.Padding(8, 9).Gap(8)
			} else {
				segment.Height(height - 2*2)
			}
			segment.Children(func() {
				iconSize := t.Size.IconSm
				if props.Cards {
					iconSize = t.Size.ControlXs
				}
				iconTone := item.IconTone
				if index == *selected && props.SelectedIconTone != ToneNeutral {
					iconTone = props.SelectedIconTone
				}
				if item.IconSVG != nil {
					Icon(c, item.IconSVG, IconProps{Size: SizeSm, Tone: iconTone}).Size(iconSize, iconSize).PassThrough()
				} else if item.Icon != "" {
					Icon(c, item.Icon, IconProps{Size: SizeSm, Tone: iconTone}).Size(iconSize, iconSize).PassThrough()
				}
				if item.Detail != "" {
					ui.Column(c).Gap(2).PassThrough().Children(func() {
						ui.Text(c, item.Label).FontSize(t.Font.Size.Body).FontWeight(t.Font.Weight.Semibold).PassThrough()
						ui.Text(c, item.Detail).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).PassThrough()
					})
				} else {
					ui.Text(c, item.Label).FontSize(t.Font.Size.Footnote).SingleLine().PassThrough()
				}
				if item.Count != nil {
					ink := t.Color.Text.Tertiary
					if index == *selected {
						ink = t.Color.Text.Muted
					}
					count := Count(c, *item.Count, CountProps{Style: CountQuiet, Max: props.CountMax}).FontSize(t.Font.Size.Footnote)
					count.TextColor(count.AnimateColor("fg", Color(ink), Tween(t.Motion.Duration.Focus)))
				}
			})
		}
	})
	animation := Tween(t.Motion.Duration.Focus)
	for index, segment := range segments {
		ink := Color(t.Color.Text.Muted)
		if index == *selected {
			ink = Color(t.Color.Text.Primary)
		}
		segment.TextColor(segment.AnimateColor("text", ink, animation))
	}
	paintSlidingSelection(
		c,
		parts.Track,
		segments,
		*selected,
		slidingSelectionStyle{
			background: Color(t.Color.Surface.SegmentSelected),
			hover:      Color(t.Color.State.Hover),
			radius:     segmentRadius,
			shadow:     t.Shadow.Segment,
			feedback:   animation,
			reduced:    reduced,
		},
	)
	return parts.Track
}

type RowAlign uint8

const (
	RowAlignTop RowAlign = iota
	RowAlignCenter
)

type FormRowProps struct {
	Key    any
	Inline bool
	Help   string
	Align  RowAlign
}

type FormRowParts struct {
	Root, Label, Body, Control ui.Element
}

// FormRow's renderer returns the editor, or a compound host that forwards an
// explicit Focus request to its current editor when the SDK rebuilds.
func FormRow(c *ui.Context, label string, props FormRowProps, body ...func() ui.Element) FormRowParts {
	p := theme.Current()
	parts := FormRowParts{Root: ui.Row(c).FillWidth().Gap(12).Role(ui.RoleGroup).Label(label)}
	if props.Inline || props.Align == RowAlignCenter {
		parts.Root.AlignItems(ui.Center)
	} else {
		parts.Root.AlignItems(ui.Start)
	}
	if props.Key != nil {
		parts.Root.Key(props.Key)
	}
	parts.Root.Children(func() {
		parts.Label = ui.Text(c, label).Width(p.Size.FormLabel).Shrink(0).FontSize(p.Font.Size.Body).
			TextColor(Color(p.Color.Text.Muted)).TextAlign(ui.End)
		if props.Inline {
			parts.Body = ui.Row(c).Grow(1).MinWidth(0)
		} else {
			parts.Label.FixedLineHeight(p.Size.Control)
			parts.Body = ui.Column(c).Grow(1).MinWidth(0).Gap(4)
		}
		if len(body) > 0 {
			parts.Body.Children(func() {
				parts.Control = body[0]().Label(label)
				if props.Help != "" {
					FieldMessage(c, props.Help, FieldMessageProps{})
				}
			})
			parts.Label.OnClick(func() { parts.Control.Focus() })
		}
	})
	return parts
}

func FormSection(c *ui.Context, title string, body func()) ui.Element {
	t := theme.Current()
	return ui.Column(c).FillWidth().Gap(12).Role(ui.RoleGroup).Label(title).Children(func() {
		if title != "" {
			ui.Text(c, title).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Semibold).
				TextColor(Color(t.Color.Text.Muted))
		}
		body()
	})
}

type FieldMessageProps struct {
	Tone Tone
	Icon *ui.SVG
}

func FieldMessage(c *ui.Context, message string, props FieldMessageProps) ui.Element {
	t := theme.Current()

	if props.Tone != ToneDanger {
		ink := t.Color.Text.Tertiary
		switch props.Tone {
		case ToneAccent:
			ink = t.Color.Text.Accent
		case ToneSuccess:
			ink = t.Color.Success.Text
		case ToneWarning:
			ink = t.Color.Warning.Text
		}
		return ui.Text(c, message).FontSize(t.Font.Size.Footnote).TextColor(Color(ink))
	}
	row := ui.Row(c).FillWidth().Gap(5).Margin(5-4, 0, 0, 0).
		AlignItems(ui.Center).Role(ui.RoleStatus).Label(message).Children(func() {
		icon := props.Icon
		if icon == nil {
			icon = IconSVG(IconAlertCircle)
		}
		ui.Icon(c, icon).Size(t.Size.FormErrorIcon, t.Size.FormErrorIcon).TextColor(Color(t.Color.Danger.Text)).PassThrough()
		ui.Text(c, message).Grow(1).MinWidth(0).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Danger.Text)).PassThrough()
	})
	announced := ui.Local(row, "uikit.field-message.announced", func() string { return "" })
	if *announced != message {
		c.Announce(message)
		*announced = message
	}
	return row
}

type slidingSelectionStyle struct {
	background, hover, pressed ui.Color
	radius                     float32
	shadow                     theme.Shadow
	feedback                   ui.Animation
	reduced                    bool
}

type slidingSelectionState struct {
	lastSelected            int
	trackWidth, trackHeight float32
	seeded                  bool
	x, y, w, h              paintScalar
	feedback                []paintColor
	bounds                  []ui.Rect
}

// paintSlidingSelection keeps all fills on the track, below the item content.
func paintSlidingSelection(c *ui.Context, track ui.Element, items []ui.Element, selected int, style slidingSelectionStyle) {
	layout := track.LayoutBounds()
	now, instant := c.Now(), c.Instant()
	state := ui.Local(track, "sliding-selection", func() slidingSelectionState {
		return slidingSelectionState{lastSelected: -1}
	})
	hasPill := updateSlidingSelectionBounds(state, items, selected, layout, now, style.reduced, instant)
	if len(state.feedback) != len(items) {
		state.feedback = make([]paintColor, len(items))
	}
	if len(state.bounds) != len(items) {
		state.bounds = make([]ui.Rect, len(items))
	}
	anyFeedbackMoving := false
	for index, item := range items {
		target := ui.Transparent
		switch {
		case style.pressed.A != 0 && item.Pressed():
			target = style.pressed
		case index != selected && item.Hovered():
			target = style.hover
		}
		state.feedback[index].Set(now, target, style.feedback, instant)
		// Selected also applies a native accent fill, so clear it while the
		// track owns the background. The accessibility state is retained.
		item.Background(ui.Transparent)
		if !hasPill {
			// The first frame can paint the selected item before layout is available.
			if index == selected {
				item.Background(style.background)
				Shadow(item, style.shadow)
			} else {
				shown, moving := state.feedback[index].Sample(now)
				if moving {
					anyFeedbackMoving = true
				}
				item.Background(shown)
			}
			continue
		}
		bounds := item.LayoutBounds()
		bounds.X -= layout.X
		bounds.Y -= layout.Y
		state.bounds[index] = bounds
	}
	if !hasPill {
		if anyFeedbackMoving {
			c.AnimationFrame()
		}
		return
	}
	track.Draw(func(p *ui.Painter, rect ui.Rect) {
		sampleAt := p.Now()
		px, mx := state.x.Sample(sampleAt)
		py, my := state.y.Sample(sampleAt)
		pw, mw := state.w.Sample(sampleAt)
		ph, mh := state.h.Sample(sampleAt)
		moving := mx || my || mw || mh
		drawn := ui.Rect{X: rect.X + px, Y: rect.Y + py, W: pw, H: ph}
		for i := range state.feedback {
			col, mc := state.feedback[i].Sample(sampleAt)
			if mc {
				moving = true
			}
			if col.A == 0 {
				continue
			}
			bounds := state.bounds[i]
			bounds.X += rect.X
			bounds.Y += rect.Y
			if style.background.A < 255 && overlaps(bounds, drawn) {
				fillOutsideSelection(p, bounds, drawn, style.radius, col)
			} else {
				p.Fill(bounds, col, style.radius)
			}
		}
		for _, layer := range style.shadow {
			if !layer.Inset {
				p.Shadow(drawn, style.radius, layer.X, layer.Y, layer.Blur, layer.Spread, Color(layer.Color))
			}
		}
		p.Fill(drawn, style.background, style.radius)
		if moving {
			p.AnimationFrame()
		}
	})
}

func updateSlidingSelectionBounds(state *slidingSelectionState, items []ui.Element, selected int, layout ui.Rect, now time.Time, reduced, instant bool) bool {
	previous := state.lastSelected
	state.lastSelected = selected
	if layout.W <= 0 || layout.H <= 0 || selected < 0 || selected >= len(items) {
		state.seeded = false
		return false
	}
	target := items[selected].LayoutBounds()
	if target.W <= 0 || target.H <= 0 {
		state.seeded = false
		return false
	}
	resized := state.trackWidth != layout.W || state.trackHeight != layout.H
	if reduced || !state.seeded || resized {
		from := target
		if !reduced && !state.seeded && previous >= 0 && previous < len(items) {
			if bounds := items[previous].LayoutBounds(); bounds.W > 0 && bounds.H > 0 {
				from = bounds
			}
		}
		state.x.Jump(now, from.X-layout.X)
		state.y.Jump(now, from.Y-layout.Y)
		state.w.Jump(now, from.W)
		state.h.Jump(now, from.H)
		state.seeded = true
	}
	state.trackWidth, state.trackHeight = layout.W, layout.H
	spring := Spring(theme.Current().Motion.Spring.Smooth)
	spring.Precision = 0.25
	animation := ui.Animation{Spring: spring}
	snap := reduced || instant
	state.x.Set(now, target.X-layout.X, animation, snap)
	state.y.Set(now, target.Y-layout.Y, animation, snap)
	state.w.Set(now, target.W, animation, snap)
	state.h.Set(now, target.H, animation, snap)
	return state.w.value > 0 && state.h.value > 0
}

func overlaps(a, b ui.Rect) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func fillOutsideSelection(p *ui.Painter, bounds, pill ui.Rect, radius float32, ink ui.Color) {
	// Subtract the rounded selection with a reverse-wound path so a
	// translucent selection keeps its intended color over the window.
	var path ui.Path
	path.MoveTo(bounds.X, bounds.Y).
		LineTo(bounds.X+bounds.W, bounds.Y).
		LineTo(bounds.X+bounds.W, bounds.Y+bounds.H).
		LineTo(bounds.X, bounds.Y+bounds.H).
		Close()

	left, top := pill.X, pill.Y
	right, bottom := left+pill.W, top+pill.H
	r := min(radius, pill.W/2, pill.H/2)
	d := r * (1 - 0.55228475)
	path.MoveTo(left+r, top).
		CubeTo(left+d, top, left, top+d, left, top+r).
		LineTo(left, bottom-r).
		CubeTo(left, bottom-d, left+d, bottom, left+r, bottom).
		LineTo(right-r, bottom).
		CubeTo(right-d, bottom, right, bottom-d, right, bottom-r).
		LineTo(right, top+r).
		CubeTo(right, top+d, right-d, top, right-r, top).
		Close()
	p.Clip(bounds, radius, func() { p.FillPath(&path, ink) })
}
