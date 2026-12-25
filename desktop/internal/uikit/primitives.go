// Package uikit provides the shared token-based native UI adapters used by Burrow.
package uikit

import (
	"image/color"
	"math"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type Size uint8

const (
	SizeDefault Size = iota
	SizeXs
	SizeSm
	SizeMd
	SizeLg
)

type Tone uint8

const (
	ToneNeutral Tone = iota
	ToneSecondary
	ToneTertiary
	ToneAccent
	ToneSuccess
	ToneWarning
	ToneDanger
	ToneMuted
	ToneOnAccent
)

type Align uint8

const (
	AlignStart Align = iota
	AlignEnd
	AlignCenter
)

type Density uint8

const (
	DensityCompact Density = iota
	DensityToolbar
	DensityTitle
)

type Edge uint8

const (
	EdgeTop Edge = iota
	EdgeBottom
)

type Status uint8

const (
	StatusConnected Status = iota
	StatusConnecting
	StatusDisconnected
	StatusError
	StatusRunning
	StatusDone
	StatusPaused
	StatusIntercepted
	StatusPartialIntercepted
	StatusPermissionDenied
	StatusAuthFailed
	StatusPartialFailed
	StatusRevoked
	StatusDisabled
	StatusEnabled
	StatusStopping
	StatusInterrupted
)

type MotionMode uint8

const (
	MotionSystem MotionMode = iota
	MotionReduce
	MotionAllow
)

// InputShield blocks a transient surface without applying Disabled's visual dimming.
func InputShield(c *ui.Context) ui.Element {
	return ui.Box(c).Absolute().Fill().Focusable().FocusRing(false).
		HandleInput(func(ui.InputEvent) bool { return true }).OnClick(func() {})
}

type DividerProps struct {
	Vertical bool
	Inset    float32
}

func Divider(c *ui.Context, options ...DividerProps) ui.Element {
	var props DividerProps
	if len(options) != 0 {
		props = options[0]
	}
	t := theme.Current()
	e := ui.Box(c).Shrink(0).Background(Color(t.Color.Border.Divider)).PassThrough()
	if props.Vertical {
		return e.Width(t.Size.Divider).Height(t.Size.SeparatorShort).Margin(props.Inset, 0)
	}
	return e.Height(t.Size.Divider).FillWidth().Margin(0, props.Inset)
}

type TextStyle uint8

const (
	TextBody TextStyle = iota
	TextBodyStrong
	TextHeadline
	TextTitle
	TextSmall
	TextFootnote
	TextCaption
	TextMono
	TextNumeric
	TextLabel
	TextCaption2
)

type TextProps struct {
	Style TextStyle
	Tone  Tone
	Mono  bool
}

func TextFont(style TextStyle) ui.Font {
	t := theme.Current()
	size, weight := t.Font.Size.Body, t.Font.Weight.Regular
	switch style {
	case TextBodyStrong:
		weight = t.Font.Weight.Medium
	case TextHeadline:
		size, weight = t.Font.Size.BodyLg, t.Font.Weight.Semibold
	case TextTitle:
		size, weight = t.Font.Size.Title, t.Font.Weight.Semibold
	case TextSmall:
		size = t.Font.Size.Small
	case TextFootnote, TextMono:
		size = t.Font.Size.Footnote
	case TextCaption:
		size = t.Font.Size.Caption
	case TextLabel:
		size, weight = t.Font.Size.Small, t.Font.Weight.Medium
	case TextCaption2:
		size = t.Font.Size.Caption2
	}
	family := t.Font.Family.Ui
	if style == TextMono {
		family = t.Font.Family.Mono
	}
	return ui.Font{Family: family, Size: size, Weight: weight}
}

func Text(c *ui.Context, text string, props TextProps) ui.Element {
	font := TextFont(props.Style)
	e := ui.Text(c, text).FontSize(font.Size).FontWeight(font.Weight).TextColor(ToneColor(props.Tone))
	if props.Style == TextMono || props.Mono {
		e.Font(theme.Current().Font.Family.Mono)
	}
	if props.Style == TextNumeric {
		e.FontFeatures("tnum")
	}
	return e
}

func ToneColor(tone Tone) ui.Color {
	t := theme.Current()
	ink := t.Color.Text.Primary
	switch tone {
	case ToneSecondary:
		ink = t.Color.Text.Secondary
	case ToneTertiary:
		ink = t.Color.Text.Tertiary
	case ToneAccent:
		ink = t.Color.Text.Accent
	case ToneSuccess:
		ink = t.Color.Success.Text
	case ToneWarning:
		ink = t.Color.Warning.TextStrong
	case ToneDanger:
		ink = t.Color.Danger.Text
	case ToneMuted:
		ink = t.Color.Text.Muted
	case ToneOnAccent:
		ink = t.Color.Text.OnAccent
	}
	return Color(ink)
}

type KbdTone uint8

const (
	KbdKeycap KbdTone = iota
	KbdFlat
	KbdOnInk
	KbdOnAccent
	kbdOnDanger
)

type KbdProps struct {
	Tone       KbdTone
	FontSize   float32
	Text       *color.NRGBA
	Background *color.NRGBA
}

func ShortcutDisplay(binding string) string {
	switch runtime.GOOS {
	case "darwin":
		return strings.NewReplacer("Cmd+", "⌘", "Shift+", "⇧", "Alt+", "⌥", "Ctrl+", "⌃", "Super+", "⌘", "Left", "←", "Right", "→", "Up", "↑", "Down", "↓").Replace(binding)
	case "windows":
		return strings.NewReplacer("Cmd+", "Ctrl+", "Super+", "Win+").Replace(binding)
	default:
		return strings.ReplaceAll(binding, "Cmd+", "Ctrl+")
	}
}

func ShortcutKeys(binding string) []string {
	keys := strings.Split(binding, "+")
	last := len(keys) - 1
	for i, key := range keys[:last] {
		keys[i] = strings.TrimSuffix(ShortcutDisplay(key+"+"), "+")
	}
	keys[last] = ShortcutDisplay(keys[last])
	return keys
}

func Kbd(c *ui.Context, keys string, props KbdProps) ui.Element {
	t := theme.Current()
	fontSize := props.FontSize
	if fontSize == 0 {
		fontSize = t.Font.Size.Caption
	}
	text, background := t.Color.Text.Tertiary, t.Color.Surface.Keycap
	switch props.Tone {
	case KbdOnInk:
		text, background = t.Color.Keycap.InkText, t.Color.Keycap.InkBg
	case KbdOnAccent:
		text, background = t.Color.Text.OnAccent, t.Color.Keycap.AccentBg
	case kbdOnDanger:
		text, background = t.Color.Danger.OnSolid, t.Color.Keycap.DangerBg
	}
	if props.Text != nil {
		text = *props.Text
	}
	if props.Background != nil {
		background = *props.Background
	}
	e := ui.Text(c, keys).FontSize(fontSize).TextColor(Color(text)).SingleLine().Role(ui.RoleNone).PassThrough()
	if props.Tone == KbdFlat {
		return e
	}
	e.Height(t.Size.Keycap).MinWidth(t.Size.Keycap).PaddingX(t.Space.XS).Radius(t.Radius.Keycap).
		FixedLineHeight(t.Size.Keycap).TextAlign(ui.Center)
	if props.Tone == KbdKeycap {
		e.FixedLineHeight(t.Size.Keycap - 2*t.Size.Divider)
		return SurfaceBorder(e, Color(background), t.Size.Divider, Color(t.Color.Border.Outline))
	}
	return SurfaceFill(e, Color(background))
}

type KV struct {
	Key, Value      string
	Mono, ValueMono bool
	Dim             bool
	Render          func()
}

func kvValueText(c *ui.Context, t *theme.Theme, item KV) ui.Element {
	ink := t.Color.Text.Primary
	if item.Dim {
		ink = t.Color.Text.Tertiary
	}
	val := ui.Text(c, item.Value).FontSize(t.Font.Size.Footnote).TextColor(Color(ink)).FontFeatures("tnum").SingleLine().Ellipsis("…").MinWidth(0)
	if item.ValueMono {
		val.Font(t.Font.Family.Mono)
	}
	return val
}

func KeyValue(c *ui.Context, rows []KV) ui.Element {
	t := theme.Current()
	return ui.Column(c).FillWidth().Children(func() {
		for _, item := range rows {
			ui.Row(c).Key(item.Key).FillWidth().MinHeight(t.Size.KeyValueRow).Gap(t.Space.SM).Children(func() {
				name := ui.Text(c, item.Key).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).Shrink(0)
				if item.Mono {
					name.Font(t.Font.Family.Mono)
				}
				ui.Spacer(c)
				if item.Render != nil {
					item.Render()
					return
				}
				kvValueText(c, t, item)
			})
		}
	})
}

func KeyValueGrid(c *ui.Context, columns int, rows []KV) ui.Element {
	t := theme.Current()
	columns = max(1, columns)
	return ui.Column(c).FillWidth().Gap(t.Space.XS).Children(func() {
		for start := 0; start < len(rows); start += columns {
			end := min(start+columns, len(rows))
			ui.Row(c).Key(start).FillWidth().Gap(t.Space.LG).AlignItems(ui.Center).Children(func() {
				for _, item := range rows[start:end] {
					ui.Row(c).Key(item.Key).Grow(1).Basis(0).MinWidth(0).MinHeight(t.Size.KeyValueRow).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
						name := ui.Text(c, item.Key).Width(t.Size.ControlLg * 1.8).Shrink(0).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).SingleLine()
						if item.Mono {
							name.Font(t.Font.Family.Mono)
						}
						if item.Render != nil {
							ui.Row(c).Grow(1).MinWidth(0).Gap(t.Space.XS).AlignItems(ui.Center).Children(item.Render)
							return
						}
						kvValueText(c, t, item).Grow(1)
					})
				}
				for pad := end - start; pad < columns; pad++ {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			})
		}
	})
}

type CodeBlockResult struct {
	Root   ui.Element
	Copy   bool
	Scroll *ui.ScrollState
}

// LiveCodeBlockProps configures optional inline metadata rendered on the single
// header row of LiveCodeBlock alongside its label and copy button.
type LiveCodeBlockProps struct {
	Badge     string
	BadgeTone Tone
	Meta      string
}

type codeBlockTailState struct {
	initialized bool
	following   bool
	shown       string
}

func CodeBlock(c *ui.Context, label, value string) CodeBlockResult {
	return renderCodeBlock(c, label, value, false, LiveCodeBlockProps{})
}

// LiveCodeBlock renders a read-only monospace output box that shares the same
// single-row header style as CodeBlock and stays pinned to the latest trailing
// output as new text streams in. Scrolling up pauses auto-follow until the user
// scrolls back to the bottom.
func LiveCodeBlock(c *ui.Context, label, value string, props ...LiveCodeBlockProps) CodeBlockResult {
	var p LiveCodeBlockProps
	if len(props) > 0 {
		p = props[0]
	}
	return renderCodeBlock(c, label, value, true, p)
}

func renderCodeBlock(c *ui.Context, label, value string, followTail bool, liveProps LiveCodeBlockProps) CodeBlockResult {
	t := theme.Current()
	result := CodeBlockResult{Root: ui.Column(c).FillWidth().MinWidth(0).Gap(t.Space.XS)}
	scroll := ui.Local(result.Root, "uikit.codeblock.scroll", func() ui.ScrollState { return ui.ScrollState{} })
	state := ui.Local(result.Root, "uikit.codeblock.tail", func() codeBlockTailState { return codeBlockTailState{} })
	result.Scroll = scroll

	if followTail {
		const bottomSlop float32 = 4
		if !state.initialized {
			state.initialized = true
			state.following = true
			state.shown = value
			scroll.Y = math.MaxFloat32
		} else {
			if scroll.MaxY > 0 {
				if scroll.Y < scroll.MaxY-bottomSlop {
					state.following = false
				} else {
					state.following = true
				}
			}
			if state.shown != value {
				state.shown = value
				if state.following {
					scroll.Y = math.MaxFloat32
				}
			}
		}
	}

	result.Root.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
			Text(c, label, TextProps{Style: TextFootnote, Tone: ToneSecondary}).SingleLine().Shrink(0)
			if liveProps.Badge != "" {
				Badge(c, liveProps.Badge, BadgeProps{Tone: liveProps.BadgeTone, Dot: true})
			}
			ui.Spacer(c)
			if liveProps.Meta != "" {
				Text(c, liveProps.Meta, TextProps{Style: TextCaption, Tone: ToneTertiary}).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			}
			result.Copy = IconButton(c, IconCopy, IconButtonProps{Key: "copy", Label: locales.T("commonCopy") + label, Size: SizeSm}).Shrink(0).Clicked()
		})
		content := ui.TextAreaBase(c, &value).FillWidth().MinWidth(0).Lines(2, 12).ReadOnly(true).TrackScroll(scroll).
			Label(label).Padding(t.Space.SM).Radius(t.Radius.ControlSm).
			Font(t.Font.Family.Mono).FontSize(t.Font.Size.Footnote).
			FixedLineHeight(t.Font.LineHeight.Input).TextColor(Color(t.Color.Text.Primary))
		SurfaceBorder(content, Color(t.Color.Surface.Sunken), t.Size.Hairline, Color(t.Color.Border.Outline))
		if !followTail && state.shown != value {
			content.SetTextSelection(0, 0)
			state.shown = value
		}
		Scrollbars(c, result.Root, content, scroll, ScrollbarProps{Label: label + locales.T("messageScrollbar"), Contain: true})
	})
	return result
}

type MeterProps struct {
	Label, Value string
	Motion       MotionMode
}

func Meter(c *ui.Context, value, low, high float64, props MeterProps) ui.Element {
	if high <= low {
		panic("uikit: Meter upper bound must exceed its lower bound")
	}
	t := theme.Current()
	fraction := min(max((value-low)/(high-low), 0), 1)
	ink := t.Color.Accent.Default
	if fraction >= float64(t.Size.MeterCriticalRatio) {
		ink = t.Color.Danger.Default
	} else if fraction >= float64(t.Size.MeterWarnRatio) {
		ink = t.Color.Warning.Default
	}
	container := ui.Box(c).Height(t.Size.MeterHeight).FillWidth().Radius(t.Radius.Bar).Background(Color(t.Color.Border.Subtle)).Role(ui.RoleMeter).
		Label(props.Label).Value(props.Value).Range(low, high, value)
	type meterMotion struct {
		level paintScalar
		color paintColor
	}
	motion := ui.Local(container, "uikit.meter.motion", func() meterMotion { return meterMotion{} })
	anim := Tween(t.Motion.Duration.Focus)
	now, instant := c.Now(), c.Instant()
	motion.level.Set(now, float32(fraction), anim, MotionReduced(c, props.Motion) || instant)
	ink = theme.EnsureContrast(ink, theme.Composite(t.Color.Border.Subtle, t.Color.Surface.Card), 3.1)
	motion.color.Set(now, Color(ink), anim, instant)
	rtl := c.Direction() == ui.RightToLeft
	return container.Draw(func(painter *ui.Painter, track ui.Rect) {
		scale := painter.Scale()
		if scale <= 0 {
			scale = 1
		}
		trackPx := float64(track.W * scale)
		motion.level.setPixelSpan(trackPx)
		sampleAt := painter.Now()
		shown, movingLevel := motion.level.Sample(sampleAt)
		fillColor, movingColor := motion.color.Sample(sampleAt)
		if movingColor {
			painter.AnimationFrame()
		} else if movingLevel {
			motion.level.scheduleNextPixel(painter, sampleAt, trackPx)
		}
		fill := track
		fill.W *= min(max(shown, 0), 1)
		if rtl {
			fill.X += track.W - fill.W
		}
		if fill.W > 0 {
			painter.Fill(fill, fillColor, t.Radius.Bar)
		}
	})
}

type EmptyKind uint8

const (
	EmptyGeneric EmptyKind = iota
	EmptyTerminal
	EmptyFiles
	EmptyConnection
)

type EmptyProps struct {
	Kind                 EmptyKind
	Icon                 *ui.SVG
	IconName             IconName
	Title, Detail, Error string
	Action               string
}

type EmptyParts struct {
	Root, Action ui.Element
}

type EmptyMessageKind uint8

const (
	EmptyFolder EmptyMessageKind = iota
	EmptySettingsSearch
	EmptyCompact
)

// An empty tray with three short rays above its opening.
var emptyTray = strokedIcon(`<path d="M12 2v2.5M5.5 3.5l1.75 2M18.5 3.5l-1.75 2"/>
<path d="M2 14.5l3.6-5.4A2 2 0 0 1 7.26 8.2h9.48a2 2 0 0 1 1.66.9l3.6 5.4V20a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2z"/>
<path d="M2 14.5h5.5l1.5 3h6l1.5-3H22"/>`, 1.4)

func EmptyMessage(c *ui.Context, text string, kind EmptyMessageKind) ui.Element {
	t := theme.Current()
	switch kind {
	case EmptyCompact:
		root := ui.Column(c).FillWidth().Padding(t.Space.MD, t.Space.SM).Gap(t.Space.XS).AlignItems(ui.Center).Role(ui.RoleStatus).Label(text)
		root.Children(func() {
			ui.Icon(c, emptyTray).Size(t.Size.EmptyIcon, t.Size.EmptyIcon).TextColor(Color(t.Color.Text.Tertiary)).PassThrough()
			ui.Text(c, text).FillWidth().FontSize(t.Font.Size.Small).TextColor(Color(t.Color.Text.Secondary)).TextAlign(ui.Center)
		})
		return root
	case EmptyFolder:
		return ui.Text(c, text).FillWidth().Padding(t.Space.XXL).TextAlign(ui.Center).TextColor(Color(t.Color.Text.Secondary))
	default:
		return ui.Text(c, text).FontSize(t.Font.Size.Body).TextColor(Color(t.Color.Text.Tertiary))
	}
}

func EmptyState(c *ui.Context, props EmptyProps) EmptyParts {
	t := theme.Current()
	var root ui.Element
	if props.Kind != EmptyGeneric {
		root = Card(c, CardProps{Clip: true, Translucent: BackdropTranslucent(c)})
	} else {
		root = ui.Column(c)
	}
	root.Role(ui.RoleStatus).Label(props.Title)
	switch props.Kind {
	case EmptyTerminal:
		root.Fill().MinWidth(0)
	case EmptyFiles, EmptyConnection:
		root.Grow(1).FillWidth()
	default:
		root.FillWidth()
	}
	parts := EmptyParts{Root: root.Center().Gap(t.Space.MD)}
	parts.Root.Children(func() {
		icon := props.Icon
		if props.IconName != "" {
			icon = IconSVG(props.IconName)
		}
		if icon != nil {
			tile := ui.Box(c).Size(t.Size.Titlebar, t.Size.Titlebar).Radius(t.Radius.Card).Center()
			SurfaceFill(tile, Color(t.Color.Surface.Control)).Children(func() {
				ui.Icon(c, icon).Size(t.Size.Icon, t.Size.Icon).TextColor(Color(t.Color.Text.Secondary)).PassThrough()
			})
		}
		ui.Text(c, props.Title).FontSize(t.Font.Size.BodyLg).FontWeight(t.Font.Weight.Semibold).MaxWidth(t.Size.EmptyMaxWidth).TextAlign(ui.Center)
		if props.Error != "" {
			FieldMessage(c, props.Error, FieldMessageProps{Tone: ToneDanger}).MaxWidth(t.Size.EmptyMaxWidth)
		}
		if props.Detail != "" {
			ui.Text(c, props.Detail).FontSize(t.Font.Size.Small).TextColor(Color(t.Color.Text.Secondary)).MaxWidth(t.Size.EmptyMaxWidth).TextAlign(ui.Center)
		}
		if props.Action != "" {
			parts.Action = Button(c, props.Action, ButtonProps{})
		}
	})
	return parts
}

type SectionProps struct {
	Key            any
	Title, Summary string
	Chevron        *ui.SVG
	Reduced        bool
}

func Section(c *ui.Context, open *bool, props SectionProps, body func()) ui.Element {
	t := theme.Current()
	var trigger ui.Element
	root := ui.Column(c).FillWidth().BorderWidth(t.Size.Divider, 0, 0, 0).BorderColor(Color(t.Color.Border.Divider))
	if props.Key != nil {
		root.Key(props.Key)
	}
	root.Children(func() {
		parts := ui.CollapsibleBase(c, open)
		trigger = parts.Trigger.FillWidth().Height(t.Size.Titlebar).PaddingX(t.Space.XXL).Gap(t.Space.SM).AlignItems(ui.Center).Label(props.Title)
		target := float32(0)
		if *open {
			target = 1
		}
		progress := target
		if !props.Reduced {
			progress = trigger.AnimateTo("advanced-progress", target, Tween(t.Motion.Duration.Collapse))
		}
		trigger.Children(func() {
			ui.Icon(c, props.Chevron).Size(t.Size.CollapseChevron, t.Size.CollapseChevron).Rotate(-t.Size.CollapseChevronRotate + t.Size.CollapseChevronRotate*progress).
				TextColor(Color(t.Color.Text.Secondary)).PassThrough()
			ui.Text(c, props.Title).FontSize(t.Font.Size.BodyLg).FontWeight(t.Font.Weight.Semibold).TextColor(Color(t.Color.Text.Primary)).PassThrough()
			summary := ui.Text(c, props.Summary).Grow(1).MinWidth(0).SingleLine().FontSize(t.Font.Size.Small).TextColor(Color(t.Color.Text.Tertiary)).PassThrough()
			summary.Opacity(Visual(summary, "summary", 1-target, t.Motion.Duration.Exit))
		})
		if *open {
			motion := &ui.Motion{Collapse: !props.Reduced}
			ui.Column(c).Key("section-content").FillWidth().Shrink(0).Padding(0, t.Space.XXL, t.Space.XL).Gap(t.Space.MD).
				Transition(ui.ElementTransition{Colors: props.Reduced, Height: !props.Reduced, Duration: t.Motion.Duration.Collapse, Enter: motion, Exit: motion}).Children(body)
		}
	})
	return trigger
}

type DisclosureProps struct {
	Title      string
	TitleStyle TextStyle
	TitleTone  Tone
	Meta       string
	Motion     MotionMode
}

func Disclosure(c *ui.Context, open *bool, props DisclosureProps, body func()) ui.Element {
	t := theme.Current()
	return ui.Column(c).FillWidth().Children(func() {
		parts := ui.CollapsibleBase(c, open)
		reduced := MotionReduced(c, props.Motion)
		progress := parts.Progress()
		if reduced {
			if *open {
				progress = 1
			} else {
				progress = 0
			}
		}
		trigger := parts.Trigger.FillWidth().Gap(t.Space.XS).Radius(t.Radius.ControlSm).FocusRing(false).Label(props.Title)
		if trigger.FocusVisible() {
			FocusOutline(trigger, t.Radius.ControlSm, t)
		}
		trigger.Children(func() {
			Text(c, props.Title, TextProps{Style: props.TitleStyle, Tone: props.TitleTone}).SingleLine().PassThrough()
			ui.Spacer(c).PassThrough()
			if props.Meta != "" {
				Text(c, props.Meta, TextProps{Style: TextCaption, Tone: ToneTertiary}).FontFeatures("tnum").SingleLine().PassThrough()
			}
			ui.Icon(c, IconSVG(IconChevronDown)).Size(t.Size.CollapseChevron, t.Size.CollapseChevron).
				Rotate(-t.Size.CollapseChevronRotate * (1 - progress)).TextColor(Color(t.Color.Text.Secondary)).PassThrough()
		})
		panel := func() { ui.Column(c).FillWidth().PaddingTop(t.Space.SM).Children(body) }
		if reduced {
			if *open {
				panel()
			}
			return
		}
		parts.Panel(panel)
	})
}
