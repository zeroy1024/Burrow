package uikit

import (
	"image/color"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

type ShortcutFieldProps struct {
	Label     string
	Keys      []string
	Text      string
	Recording bool
	Error     string
}

// ShortcutField is a shortcut recorder of fixed width, so the fields of a
// settings group line up. It shows one keycap per key, else Text; the caller
// owns recording and key input. Error rings it as a conflicting binding.
func ShortcutField(c *ui.Context, props ShortcutFieldProps) ui.Element {
	t := theme.Current()

	e := ui.ButtonBase(c).Width(t.Size.SettingsShortcut).Height(t.Size.Control).Padding(0, 9).Gap(4).
		Radius(t.Radius.Control).FontSize(t.Font.Size.Body).Label(props.Label).FocusRing(false)
	focused := props.Recording || e.FocusVisible()
	styleFormControl(c, e, props.Error, focused)
	value := props.Text
	if len(props.Keys) > 0 {
		value = strings.Join(props.Keys, " ")
	}
	e.Description(value)
	e.Children(func() {
		if len(props.Keys) == 0 {
			ink := t.Color.Text.InputPlaceholder
			if props.Recording {
				ink = t.Color.Text.Accent
			}
			ui.Text(c, props.Text).TextColor(Color(ink)).SingleLine().PassThrough()
			return
		}
		ink, background := t.Color.Text.Secondary, t.Color.Surface.Keycap
		if t.IsDark {
			ink = t.Color.Text.Primary
			if !c.Preferences().HighContrast {
				background = t.Color.Surface.InputChip
			}
		} else if focused {
			background = t.Color.Surface.Control
		}
		for index, key := range props.Keys {
			Kbd(c.Key(index), key, KbdProps{Text: &ink}).Background(Color(background))
		}
	})
	return e
}

type SettingsGroupProps struct {
	Key     any
	Title   string
	Help    string
	Actions func()
}

func SettingsGroup(c *ui.Context, props SettingsGroupProps, content func()) ui.Element {
	group := ui.Column(c).FillWidth().Gap(8)
	if props.Key != nil {
		group.Key(props.Key)
	}
	group.Children(func() {
		SettingsGroupTitle(c, props.Title, props.Help, props.Actions)
		SettingsGroupBody(c).Children(content)
	})
	return group
}

// SettingsGroupTitle heads a settings group: its title with any help, and
// any actions at its trailing end.
func SettingsGroupTitle(c *ui.Context, title, help string, actions func()) ui.Element {
	t := theme.Current()

	heading := func() ui.Element {
		return SettingsLabel(c, help, func() {
			ui.Text(c, title).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Semibold).TextColor(Color(t.Color.Text.Muted))
		})
	}
	if actions == nil {
		return heading()
	}
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		heading().Basis(0).Grow(1).MinWidth(0)
		actions()
	})
}

func SettingsGroupBody(c *ui.Context) ui.Element {
	p := theme.Current()
	bg := p.Color.Surface.SettingsGroup
	if BackdropTranslucent(c) {
		bg = p.Color.Glass.Inset
	}
	return ui.Themed(c, groupTheme(c, p)).FillWidth().Radius(p.Radius.Card).Background(Color(bg)).Border(p.Size.Hairline, Color(p.Color.Border.Outline))
}

func SettingsDivider(c *ui.Context) ui.Element {
	t := theme.Current()

	return ui.Row(c).FillWidth().Padding(0, 0, 0, 14).Children(func() {
		ui.Box(c).FillWidth().Height(t.Size.Divider).Background(Color(t.Color.Border.SettingsRow))
	})
}

type SettingsRowProps struct {
	Key                 any
	Gap                 float32
	Inline              bool
	Title, Detail, Help string
	Text                func()
	Control             func()
	Divider             bool
}

func SettingsRow(c *ui.Context, props SettingsRowProps) ui.Element {
	if props.Divider {
		SettingsDivider(c)
	}
	p := theme.Current()
	row := ui.Row(c).FillWidth().Gap(props.Gap).AlignItems(ui.Center)
	if props.Key != nil {
		row.Key(props.Key)
	}
	if !props.Inline {
		row.MinHeight(p.Size.SettingsRowHeight).Padding(9, 14)
	}
	if props.Title != "" || props.Text != nil || props.Control != nil {
		row.Children(func() {
			SettingsTextColumn(c).Children(func() {
				if props.Text != nil {
					props.Text()
				} else {
					SettingsLabel(c, props.Help, func() {
						ui.Text(c, props.Title).FontSize(p.Font.Size.BodyLg).TextColor(Color(p.Color.Text.Primary))
					})
					if props.Detail != "" {
						ui.Text(c, props.Detail).FontSize(p.Font.Size.Footnote).TextColor(Color(p.Color.Text.Secondary))
					}
				}
			})
			if props.Control != nil {
				props.Control()
			}
		})
	}
	return row
}

// SettingsLabel puts a HelpTip after the label that label builds, when help
// is not empty; hints are not shown on the page itself.
func SettingsLabel(c *ui.Context, help string, label func()) ui.Element {
	return ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		label()
		if help != "" {
			HelpTip(c, help)
		}
	})
}

func SettingsTextColumn(c *ui.Context) ui.Element {
	return ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(4)
}

type SettingsNavItemProps struct {
	Key      any
	Label    string
	Icon     *ui.SVG
	Selected bool
}

func SettingsNavItem(c *ui.Context, props SettingsNavItemProps) ui.Element {
	t := theme.Current()

	item := ui.ButtonBase(c).Key(props.Key).FillWidth().Height(t.Size.ModalIconTile).
		Padding(0, 8).Radius(t.Radius.Control).Justify(ui.Start).AlignItems(ui.Center).
		Gap(9).Label(props.Label).Selected(props.Selected).FocusRing(false)
	if item.FocusVisible() && !item.IsDisabled() {
		Shadow(item, t.Shadow.ControlFocus)
	}
	fg, icon := Color(t.Color.Text.Primary), Color(t.Color.Text.Secondary)
	if props.Selected {
		fg, icon = Color(t.Color.Text.AccentStrong), Color(t.Color.Accent.Indicator)
	}
	anim := Tween(t.Motion.Duration.Focus)
	return item.TextColor(item.AnimateColor("fg", fg, anim)).Children(func() {
		ui.Box(c).Size(t.Size.ControlXs, t.Size.ControlXs).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ic := ui.Icon(c, props.Icon).Size(t.Size.Icon, t.Size.Icon)
			ic.TextColor(ic.AnimateColor("icon", icon, anim)).PassThrough()
		})
		ui.Text(c, props.Label).FontSize(t.Font.Size.Body).FontWeight(t.Font.Weight.Medium).PassThrough()
	})
}

func AnimateSettingsNavPill(c *ui.Context, list ui.Element, items []ui.Element, selected int, reduceMotion bool) {
	t := theme.Current()

	bg, hover := Color(t.Color.Accent.Subtle), Color(t.Color.State.Hover)
	if BackdropTranslucent(c) {
		bg = Color(t.Color.Accent.Tint16)
		hover = Color(t.Color.Glass.RowHover)
	}
	paintSlidingSelection(c, list, items, selected, slidingSelectionStyle{
		background: bg, hover: hover, radius: t.Radius.Control,
		feedback: Tween(t.Motion.Duration.Focus), reduced: reduceMotion || c.Preferences().ReduceMotion,
	})
}

type ThemeCardProps struct {
	Key        any
	Label      string
	Appearance int
	Selected   bool
	Choice     *int
	Motion     MotionMode
}

func styleSelectableCard(item ui.Element, selected bool, t *theme.Theme) float32 {
	target, borderColor := float32(0), Color(t.Color.Border.Outline)
	if selected {
		target, borderColor = 1, Color(t.Color.Accent.Indicator)
	}
	progress := Visual(item, "selected", target, t.Motion.Duration.Focus)
	item.Border(t.Size.Divider+(t.Size.ProgressThin-t.Size.Divider)*progress, item.AnimateColor("border", borderColor, Tween(t.Motion.Duration.Focus)))
	if item.FocusVisible() && !item.IsDisabled() {
		Shadow(item, t.Shadow.ControlFocus)
	}
	return progress
}

func ThemeCard(c *ui.Context, props ThemeCardProps) ui.Element {
	t := theme.Current()
	var item ui.Element
	ui.Column(c).Grow(1).Gap(8).Children(func() {
		item = ui.ButtonBase(c).Key(props.Key).FillWidth().AspectRatio(t.Size.ThemeAspect).Radius(t.Radius.Lift).Clip().Label(props.Label).Selected(props.Selected).FocusRing(false)
		ShadowOpacity(item, t.Shadow.ThemeSelected, styleSelectableCard(item, props.Selected, t))
		item.Children(func() {
			preview := ui.Box(c).Fill().PassThrough()
			preview.Draw(func(painter *ui.Painter, rect ui.Rect) { drawThemeThumbnail(painter, rect, props.Appearance, t) })
			if item.Hovered() && !props.Selected {
				preview.DrawOver(func(p *ui.Painter, rect ui.Rect) {
					p.Fill(rect, Color(t.Color.Accent.Tint08), t.Radius.Lift)
				})
			}
		})
		ui.Row(c).Justify(ui.Center).Gap(6).AlignItems(ui.Center).Children(func() {
			Radio(c, props.Choice, props.Appearance, props.Label, CheckProps{Motion: props.Motion})
		})
	})
	return item
}

type AccentSwatchProps struct {
	Key            any
	Label          string
	Selected       bool
	Colors         []color.NRGBA
	SystemGradient bool
}

func AccentSwatch(c *ui.Context, props AccentSwatchProps) ui.Element {
	t := theme.Current()

	swatch := ui.ButtonBase(c).Key(props.Key).Size(t.Size.AccentSwatch, t.Size.AccentSwatch).Radius(t.Size.AccentSwatch).Label(props.Label).Selected(props.Selected)
	if props.SystemGradient {
		swatch.Draw(func(painter *ui.Painter, r ui.Rect) {
			painter.Clip(r, r.W/2, func() {
				for i, ink := range props.Colors {
					slice := r
					slice.X += float32(i) * r.W / float32(len(props.Colors))
					slice.W = r.W / float32(len(props.Colors))
					painter.Fill(slice, Color(ink), 0)
				}
			})
		})
	} else if len(props.Colors) > 0 {
		swatch.Background(Color(props.Colors[0]))
	}
	ringTarget := float32(0)
	if props.Selected {
		ringTarget = 1
	}
	ring := theme.Shadow{{Spread: t.Size.AccentRingGap, Color: t.Color.Surface.Card}, {Spread: t.Size.AccentRingGap + t.Size.AccentRing, Color: t.Color.Accent.Indicator}}
	ShadowOpacity(swatch, ring, Visual(swatch, "ring", ringTarget, t.Motion.Duration.Focus))
	return Tip(c, swatch, props.Label)
}

func drawThemeThumbnail(p *ui.Painter, r ui.Rect, index int, t *theme.Theme) {
	light, dark := theme.ForAppearance(false), theme.ForAppearance(true)
	sample := light
	if index == 1 {
		sample = dark
	}
	p.Fill(r, Color(sample.Color.Bg.Window), t.Radius.Lift)
	body := ui.Rect{X: r.X + 6, Y: r.Y + 12, W: r.W - 2*6, H: r.H - 18}
	p.Fill(body, Color(sample.Color.Surface.Card), t.Radius.Control)
	sidebar := body
	sidebar.W = body.W / 4
	p.Fill(sidebar, Color(sample.Color.Surface.Control), t.Radius.Control)
	if index == 2 {
		right := r
		right.X += r.W / 2
		right.W = r.W / 2
		p.Fill(right, Color(dark.Color.Bg.Window), 0)
		right.X += 4
		right.Y += 12
		right.W -= 10
		right.H -= 18
		p.Fill(right, Color(dark.Color.Surface.Card), t.Radius.Control)
	}
	for i := range 3 {
		line := ui.Rect{X: body.X + body.W/3, Y: body.Y + 8 + float32(i)*8, W: body.W / 2, H: 2}
		p.Fill(line, Color(sample.Color.Border.Control), 2)
	}
}

type SchemeCardProps struct {
	Name       string
	Badge      string
	Selected   bool
	Background color.NRGBA
	Colors     []color.NRGBA
}

func SchemeCard(c *ui.Context, props SchemeCardProps, preview func()) ui.Element {
	t := theme.Current()
	item := ui.ButtonBase(c).Key(props.Name).Grow(1).Basis(0).MinWidth(0).Padding(5).Radius(t.Radius.Lift).
		Label(props.Name).Selected(props.Selected).TextColor(Color(t.Color.Text.Primary)).FocusRing(false)
	item.Background(ControlFill(t, item, Color(t.Color.Surface.Control)))
	styleSelectableCard(item, props.Selected, t)
	item.Children(func() {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Column(c).FillWidth().Height(t.Size.SchemePreviewHeight).Radius(t.Radius.ControlSm).Padding(6).
				Background(Color(props.Background)).Font(t.Font.Family.Mono).FontSize(t.Size.SchemePreviewFont).Clip().Children(preview)
			schemeCardPalette(c, props.Colors)
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, props.Name).Grow(1).MinWidth(0).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Medium).SingleLine().PassThrough()
				if props.Badge != "" {
					ui.Text(c, props.Badge).FontSize(t.Font.Size.Caption2).FontWeight(t.Font.Weight.Semibold).TextColor(Color(t.Color.Text.AccentStrong)).Background(Color(t.Color.Accent.Subtle)).Radius(t.Radius.Chip).PassThrough()
				}
			})
		})
	})
	return item
}

func schemeCardPalette(c *ui.Context, colors []color.NRGBA) {
	palette := ui.Box(c).FillWidth().PassThrough()
	if len(colors) == 0 {
		return
	}
	p := theme.Current()
	rtl := c.Direction() == ui.RightToLeft
	palette.Height(p.Size.Progress).Draw(func(painter *ui.Painter, r ui.Rect) {
		width := (r.W - float32(len(colors)-1)*2) / float32(len(colors))
		if width <= 0 {
			return
		}
		x, step := r.X, width+2
		if rtl {
			x, step = r.X+r.W-width, -step
		}
		for _, ink := range colors {
			painter.Fill(ui.Rect{X: x, Y: r.Y, W: width, H: r.H}, Color(ink), p.Radius.Hair)
			x += step
		}
	})
}
