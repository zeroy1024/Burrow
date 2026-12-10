package uikit

import (
	"fmt"
	"image/color"
	"slices"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
)

type PaneKind uint8

const (
	PaneTerminal PaneKind = iota
	PaneFile
)

type PaneProps struct {
	Key                       any
	Label                     string
	Kind                      PaneKind
	Focused, Multiple, Lifted bool
	Surface                   *theme.Theme
}

type PaneSlots struct {
	Header, Body, Footer func()
}

// Pane styles only the frame and presentation slots. Session handles, layout
// animation, terminal colors and work lifetimes remain with the application.
func Pane(c *ui.Context, props PaneProps, slots ...PaneSlots) ui.Element {
	t := props.Surface
	if t == nil {
		t = theme.Current()
	}
	root := ui.Box(c).MinWidth(0).MinHeight(0).Radius(t.Radius.Pane).Role(ui.RoleGroup).Label(props.Label)
	if props.Key != nil {
		root.Key(props.Key)
	}
	if props.Kind == PaneFile {
		focusTarget := float32(0)
		if props.Focused {
			focusTarget = 1
		}
		focusMotion := ui.Local(root, "file-pane-focus", func() paintScalar { return paintScalar{} })
		focusMotion.Set(c.Now(), focusTarget, Tween(t.Motion.Duration.Focus), c.Instant())
		bg := Color(t.Color.Surface.Card)
		if BackdropTranslucent(c) {
			bg = bg.Alpha(t.Opacity.CardFrosted)
			Shadow(root, t.Shadow.CardTranslucent)
		}
		focusRing := Color(t.Color.Focus.Ring)
		restingRing := focusRing.Alpha(0)
		if c.Preferences().HighContrast {
			// Paint inside the pane so the file panels' clip keeps all four edges.
			restingRing = Color(t.Color.Border.Raised)
		}
		root.Background(bg).Radius(t.Radius.Card).Clip()
		root.DrawOver(func(p *ui.Painter, rect ui.Rect) {
			focus, moving := focusMotion.Sample(p.Now())
			if moving {
				p.AnimationFrame()
			}
			ink := restingRing.Mix(focusRing, focus)
			if ink.A > 0 {
				width := t.Size.Divider + (t.Size.FocusRing-t.Size.Divider)*focus
				p.Stroke(rect, ink, t.Radius.Card, width)
			}
		})
	}
	if len(slots) != 0 {
		root.Column().Children(func() {
			for _, slot := range []func(){slots[0].Header, slots[0].Body, slots[0].Footer} {
				if slot != nil {
					slot()
				}
			}
		})
	}
	return root
}

type PaneAppearance struct {
	TitleColor, LoginColor ui.Color
	TitleWeight            int
	Inactive               float32
}

func PaneVisualStyle(pane ui.Element, focused, hovered, multiple bool, surface *theme.Theme) PaneAppearance {

	style := PaneAppearance{
		TitleColor: Color(surface.Color.Text.Primary), LoginColor: Color(surface.Color.Text.Secondary), TitleWeight: surface.Font.Weight.Semibold,
	}
	if multiple && !focused {
		style.Inactive = 1
		style.TitleColor, style.LoginColor, style.TitleWeight = Color(surface.Color.Text.Muted), Color(surface.Color.Text.Disabled), surface.Font.Weight.Medium
		if hovered {
			style.TitleColor = Color(surface.Color.Text.Primary)
		}
	}
	style.TitleColor = pane.AnimateColor("host-color", style.TitleColor, Tween(surface.Motion.Duration.Focus))
	style.LoginColor = pane.AnimateColor("login-color", style.LoginColor, Tween(surface.Motion.Duration.Focus))
	style.Inactive = Visual(pane, "inactive-pane-tint", style.Inactive, surface.Motion.Duration.Focus)
	return style
}

type HeaderAction struct {
	Key      any
	Icon     IconName
	Label    string
	Shortcut string
	On       *bool
	Disabled bool
}

type HeaderProps struct {
	Key             any
	Density         Density
	Title, Subtitle string
	Leading, Center func()
	Actions         []HeaderAction
	Surface         *theme.Theme
}

type HeaderResult struct {
	Root    ui.Element
	Buttons []ui.Element
	Action  int
}

func PaneHeader(c *ui.Context, props HeaderProps) HeaderResult {
	t := props.Surface
	if t == nil {
		t = theme.Current()
	}

	height := t.Size.PaneHeader
	if props.Density == DensityToolbar {
		height = t.Size.FileHeader
	} else if props.Density == DensityTitle {
		height = t.Size.PanelHeader
	}
	result := HeaderResult{Action: -1, Buttons: make([]ui.Element, 0, len(props.Actions))}
	result.Root = ui.Row(c).Height(height).MinWidth(0).Shrink(0).Padding(0, 8, 0, 14).
		Gap(7).AlignItems(ui.Center)
	if props.Key != nil {
		result.Root.Key(props.Key)
	}
	result.Root.Children(func() {
		if props.Leading != nil {
			props.Leading()
		}
		if props.Title != "" || props.Subtitle != "" {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				font := t.Font.Size.Body
				if props.Density == DensityTitle {
					font = t.Font.Size.BodyLg
				}
				if props.Title != "" {
					ui.Text(c, props.Title).FontSize(font).FontWeight(t.Font.Weight.Semibold).SingleLine().Ellipsis("…").MinWidth(0).PassThrough()
				}
				if props.Subtitle != "" {
					ui.Text(c, props.Subtitle).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).
						SingleLine().Ellipsis("…").PassThrough()
				}
			})
		}
		if props.Center != nil {
			props.Center()
		}
		if props.Title == "" && props.Subtitle == "" && props.Center == nil && len(props.Actions) != 0 {
			ui.Spacer(c).PassThrough()
		}
		for index, action := range props.Actions {
			key := action.Key
			if key == nil {
				key = action.Label
			}
			button := IconButton(c.Key(key), action.Icon, IconButtonProps{
				Label: action.Label, Shortcut: action.Shortcut, On: action.On,
				Disabled: action.Disabled, Size: SizeSm, Surface: t,
			})
			result.Buttons = append(result.Buttons, button)
			if button.Clicked() || button.Changed() {
				result.Action = index
			}
		}
	})
	return result
}

func PaneShortcut(c *ui.Context, keys string, focused bool, surface *theme.Theme) ui.Element {
	text, background := Color(surface.Color.Pane.KbdText), Color(surface.Color.Fill.Quiet)
	if focused {
		text, background = Color(surface.Color.Text.OnAccent), Color(surface.Color.Accent.Solid)
	}
	return ui.Text(c, keys).FontSize(surface.Font.Size.Caption2).FontWeight(surface.Font.Weight.Medium).
		FixedLineHeight(surface.Font.LineHeight.Keycap).SingleLine().Padding(3, 5).Radius(surface.Radius.Chip).
		Background(background).TextColor(text)
}

func PaneTitle(c *ui.Context, title string, style PaneAppearance, surface *theme.Theme) ui.Element {
	return ui.Text(c, title).FontSize(surface.Font.Size.Body).FontWeight(style.TitleWeight).TextColor(style.TitleColor).
		SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
}

func PaneLogin(c *ui.Context, login string, style PaneAppearance, surface *theme.Theme) ui.Element {

	return ui.Text(c, login).Font(surface.Font.Family.Mono).FontSize(surface.Font.Size.Footnote).TextColor(style.LoginColor).
		SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
}

func PaneActions(c *ui.Context, width float32, surface *theme.Theme) ui.Element {

	return ui.Box(c).Key("pane-actions").Absolute().Top(6).Right(8).Size(width, surface.Size.ControlSm)
}

func PaneActionBackdrop(c *ui.Context, width, blurRadius float32, background ui.Color, surface *theme.Theme) {

	material := ui.Box(c).Absolute().Top(0).Left(0).Size(width, surface.Size.ControlSm).Radius(surface.Radius.Control).PassThrough()
	tint := background
	if blurRadius > 0 && !c.Preferences().ReduceTransparency {
		material.Material(glass.Blur{Radius: blurRadius})
		tint = background.Alpha(max(surface.Opacity.PaneActionTint, surface.Glass.Fade.TextBandOpacity))
	}
	ui.Box(c).Absolute().Top(0).Left(0).Size(width, surface.Size.ControlSm).Radius(surface.Radius.Control).PassThrough().
		Background(tint)
}

type PaneIconButtonProps struct {
	Shortcut       string
	Disabled       bool
	IconTransition *ui.ContentTransition
}

func PaneIconButton(c *ui.Context, label string, icon *ui.SVG, surface *theme.Theme, options ...PaneIconButtonProps) ui.Element {
	props := PaneIconButtonProps{}
	if len(options) != 0 {
		props = options[0]
	}
	return IconButton(c, icon, IconButtonProps{
		Label: label, Surface: surface, Shortcut: props.Shortcut, Disabled: props.Disabled,
		IconTransition: props.IconTransition,
	})
}

func StylePaneActions(actions ui.Element, target float32, surface *theme.Theme) float32 {
	visibility := Visual(actions, "visibility", target, surface.Motion.Duration.Focus)
	actions.Opacity(visibility)
	return visibility
}

type FooterProps struct {
	Key        any
	Leading    IconName
	LeadingSVG *ui.SVG
	Source     string
	Items      []string
	Trailing   string
	TrailingFn func()
	NoDividers bool
	Surface    *theme.Theme
}

func PaneFooter(c *ui.Context, props FooterProps) ui.Element {
	t := props.Surface
	if t == nil {
		t = theme.Current()
	}

	root := ui.Row(c).Height(t.Size.PaneStatusBar).Padding(0, 14).Gap(10).
		TextColor(Color(t.Color.Text.Secondary)).FontSize(t.Font.Size.Footnote).AlignItems(ui.Center)
	if props.Key != nil {
		root.Key(props.Key)
	}
	root.Children(func() {
		if props.Leading != "" {
			Icon(c, props.Leading, IconProps{Tone: ToneSecondary}).Shrink(0).PassThrough()
		} else if props.LeadingSVG != nil {
			Icon(c, props.LeadingSVG, IconProps{Tone: ToneSecondary}).Shrink(0).PassThrough()
		}
		font := ui.Font{Family: t.Font.Family.Ui, Size: t.Font.Size.Footnote}
		if props.Source != "" {
			sourceFont := font
			sourceFont.Weight = t.Font.Weight.Semibold
			middleRowLabel(c, props.Source, sourceFont, Color(t.Color.Text.Primary), 0, false)
		}
		for index, text := range props.Items {
			if (index > 0 || props.Source != "") && !props.NoDividers {
				Divider(c, DividerProps{Vertical: true})
			}
			middleRowLabel(c, text, font, Color(t.Color.Text.Secondary), 0, false)
		}
		if props.Trailing != "" || props.TrailingFn != nil {
			ui.Spacer(c).PassThrough()
		}
		if props.Trailing != "" {
			ui.Text(c, props.Trailing).SingleLine().PassThrough()
		}
		if props.TrailingFn != nil {
			props.TrailingFn()
		}
	})
	return root
}

func FormatSelection(total, selected int, bytes int64) string {
	text := locales.Named("commonItemCount", "count", total)
	if selected == 0 {
		return text
	}
	unit, amount := "B", float64(bytes)
	for _, next := range []string{"KB", "MB", "GB", "TB"} {
		if amount < 1024 {
			break
		}
		amount, unit = amount/1024, next
	}
	if unit == "B" {
		return locales.Named("filesSelectionSummary", "total", total, "selected", selected, "size", fmt.Sprintf("%d B", bytes))
	}
	return locales.Named("filesSelectionSummary", "total", total, "selected", selected, "size", fmt.Sprintf("%.1f %s", amount, unit))
}

func PaneHairline(c *ui.Context, surface *theme.Theme) ui.Element {

	hairline := ui.Box(c).Key("hairline").Absolute().Top(0).Right(0).Bottom(0).Left(0).Radius(surface.Radius.Pane).PassThrough()
	return Shadow(hairline, surface.Shadow.PaneOutline)
}

func StylePaneFocus(pane, card ui.Element, props PaneProps) {
	if props.Lifted {
		return
	}

	focusTarget, hoverTarget := float32(0), float32(0)
	if props.Multiple && props.Focused {
		focusTarget = 1
	}
	if props.Multiple && !props.Focused && pane.Hovered() {
		hoverTarget = 1
	}
	focus := Visual(pane, "focus-ring", focusTarget, props.Surface.Motion.Duration.Focus)
	hover := Visual(pane, "hover-ring", hoverTarget, props.Surface.Motion.Duration.Focus)
	if !props.Multiple {
		return
	}
	ShadowOpacity(pane, props.Surface.Shadow.HoverRing, hover)
	if focus > 0 {
		ring := props.Surface.Shadow.FocusRing[0]
		ink := Color(ring.Color).Alpha(focus)
		card.DrawOver(func(p *ui.Painter, rect ui.Rect) {
			p.Stroke(rect, ink, props.Surface.Radius.Pane, ring.Spread)
		})
	}
}

type TerminalColors struct {
	Background, ChromeBackground               color.NRGBA
	Foreground, Selection, SelectionForeground color.NRGBA
	KeepBackground                             bool
}

func ResolveTerminalColors(scheme *termtheme.Scheme, source termtheme.BackgroundSource, translucent bool) TerminalColors {
	background := termtheme.TerminalBackground(scheme, theme.Current().Color.Surface.Terminal, source)
	colors := TerminalColors{Foreground: scheme.Foreground, Selection: scheme.SelectionBg, SelectionForeground: scheme.SelectionFg}
	return colors.WithBackground(background, translucent)
}

// WithBackground lets the canvas retain its transparency over the window. The
// controls use a stable backing with the pane color composited over the shell.
func (c TerminalColors) WithBackground(background color.NRGBA, translucent bool) TerminalColors {
	c.ChromeBackground = theme.Composite(background, theme.Current().Color.Bg.Window)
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
	bandOpacity := &surface.Glass.Fade.TextBandOpacity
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
		maxShade := surface.Opacity.InactivePaneTint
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
		surface.Opacity.InactivePaneTint = safe
		backdropWorst = theme.Mix(background, black, float64(safe))
		barWorst = bandOverOutput(backdropWorst)
	}
	onBackground := func(source color.NRGBA, minimum float64) color.NRGBA {
		return theme.EnsureContrast(source, backdropWorst, minimum)
	}
	onBar := func(source color.NRGBA, minimum float64) color.NRGBA {
		return theme.EnsureContrast(source, barWorst, minimum)
	}
	primary := onBar(base.Color.Text.Primary, 4.5)
	secondary := onBar(base.Color.Text.Secondary, 4.5)
	surface.Color.Text.Primary = primary
	surface.Color.Text.Secondary = secondary
	surface.Color.Text.Muted = onBar(base.Color.Text.Muted, 4.5)
	surface.Color.Text.Disabled = secondary
	surface.Color.Fill.Quiet = theme.Composite(base.Color.Fill.Quiet, barWorst)
	surface.Color.Pane.KbdText = theme.EnsureContrast(base.Color.Pane.KbdText, surface.Color.Fill.Quiet, 4.5)
	surface.Color.Pane.CursorRing = onBackground(base.Color.Pane.CursorRing, 3)
	surface.Shadow.FocusRing = slices.Clone(base.Shadow.FocusRing)
	surface.Shadow.FocusRing[0].Color = onBackground(surface.Shadow.FocusRing[0].Color, 3)
	surface.Color.Warning.Text = onBar(base.Color.Warning.Text, 4.5)
	surface.Color.Danger.Text = onBar(base.Color.Danger.Text, 4.5)
	surface.Color.Accent.Tint10 = theme.Composite(base.Color.Accent.Tint10, barWorst)
	surface.Color.Text.Accent = theme.EnsureContrast(base.Color.Text.Accent, surface.Color.Accent.Tint10, 4.5)
	surface.Color.Accent.Indicator = theme.EnsureContrast(base.Color.Accent.Indicator, surface.Color.Accent.Tint10, 3)
	surface.Color.Warning.Tint14 = theme.Composite(base.Color.Warning.Tint14, barWorst)
	surface.Color.Pane.BellText = theme.EnsureContrast(base.Color.Pane.BellText, surface.Color.Warning.Tint14, 3)
	surface.Color.Icon.Default = onBar(base.Color.Icon.Default, 3)
	surface.Color.Icon.Subtle = onBar(base.Color.Icon.Subtle, 3)
	surface.Color.Icon.Faint = onBar(base.Color.Icon.Faint, 3)
	surface.Color.Text.Action = onBar(base.Color.Text.Action, 3)
	scrollbar := theme.Composite(base.Color.Status.Scrollbar, background)
	surface.Color.Status.Scrollbar = onBackground(scrollbar, 3.1)
	return &surface
}
