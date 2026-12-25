package uikit

import (
	"fmt"
	"image/color"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type Placement uint8

const (
	PlacementBottom Placement = iota
	PlacementBottomEnd
	PlacementTop
	PlacementLeft
	PlacementRight
)

type PopoverProps struct {
	Width     float32
	Placement Placement
	Label     string
	Motion    MotionMode
}

// Tint alpha controls the blend with the blurred window content. Cover that
// content fully so sharp text underneath cannot bleed through a second time.
var (
	frostedPopupShader = shader.MustCompile(`package main

var Tint vec4
var Corner float
` + cornerDistance + `

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	weights := vec3(0.2126, 0.7152, 0.0722)
	rgb := vec3(0)
	if b.a > 0.001 {
		rgb = clamp(b.rgb/b.a, 0.0, 1.0)
		lum := dot(rgb, weights)
		rgb = clamp(vec3(lum)+(rgb-vec3(lum))*1.2, 0.0, 1.0)
	}
	mixed := mix(rgb, Tint.rgb, Tint.a)
	if Tint.r > 0.5 {
		// Keep secondary labels readable over dark terminals.
		y := dot(mixed, weights)
		if y < 0.89 {
			mixed = mix(Tint.rgb, mixed, 0.11 / (1.0 - y))
		}
	} else {
		// Weight red more heavily for destructive actions on their red hover fill.
		y2 := dot(mixed*mixed, vec3(0.34, 0.7152, 0.0722))
		if y2 > 0.060 {
			mixed = mixed * sqrt(0.060 / y2)
		}
	}
	cover := smoothstep(0.0, 0.35, b.a)
	outRGB := mix(Tint.rgb, mixed, cover)
	// Transparent window chrome has no in-app backdrop to sample.
	outA := mix(0.91, 1.0, cover)
	if Corner > 0 {
		outA *= cornerCoverage(pos, Corner)
	}
	return vec4(outRGB*outA, outA)
}
`)
	frostedPopupTint   = frostedPopupShader.Uniform("Tint")
	frostedPopupCorner = frostedPopupShader.Uniform("Corner")
)

type frostedGlassMaterial struct {
	radius float32
	tint   ui.Color
	values *shader.Values
}

func (m frostedGlassMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if m.radius <= 0 || p.Preferences().ReduceTransparency {
		tint := m.tint
		tint.A = 255
		continuousSurface(tint).PaintMaterial(p, box, radii)
		return
	}
	values := m.values
	if values == nil {
		values = frostedPopupShader.NewValues()
	}
	native, corner := radii[0], float32(0)
	if useCornerShader(p, box, native) {
		box = snapSurface(p, box)
		native, corner = 0, native
	}
	values.Color(frostedPopupTint, m.tint).Float(frostedPopupCorner, corner)
	frostedPopupShader.Draw(p, box, shader.Options{Radius: native, BackdropBlur: m.radius, Values: values})
}

func isGlassPopup(c *ui.Context) bool {
	return BackdropTranslucent(c) && !c.Preferences().ReduceTransparency
}

// PopupHoverBg highlights rows on a raised or frosted popup.
func PopupHoverBg(c *ui.Context, t *theme.Theme) color.NRGBA {
	if isGlassPopup(c) {
		return t.Color.Glass.RowHover
	}
	return t.Color.State.PopupHover
}

func PopupDivider(c *ui.Context) ui.Element {
	t := theme.Current()
	ink := t.Color.Border.PopupDivider
	if isGlassPopup(c) {
		ink = t.Color.Border.OnGlass
	}
	return Divider(c).Background(Color(ink))
}

// Keep headings outside the selectable items so arrow keys skip them.
func popupGroupHeading(c *ui.Context, label string, first bool) {
	t := theme.Current()
	if !first {
		PopupDivider(c).Margin(t.Space.XS, t.Space.XS, 0)
	}
	ui.Text(c, label).Role(ui.RoleHeading).SingleLine().Shrink(0).Padding(t.Space.XS, t.Space.SM).
		FontSize(t.Font.Size.Footnote).FontWeight(t.Font.Weight.Semibold).TextColor(Color(t.Color.Text.Secondary))
}

func popupTransition(c *ui.Context, t *theme.Theme, motion MotionMode) ui.ElementTransition {
	reduced := MotionReduced(c, motion)
	enter := ui.Motion{}
	if !reduced {
		enter.Scale = t.Opacity.PopoverEnterScale
	}
	return ui.ElementTransition{Duration: t.Motion.Duration.Exit, Colors: reduced, Enter: &enter, Exit: &ui.Motion{}}
}

func popupPointerMoved(panel ui.Element, key string) bool {
	x, y, _ := panel.PointerPosition()
	pointer := ui.Point{X: x, Y: y}
	last := ui.Local(panel, key, func() ui.Point { return pointer })
	moved := pointer != *last
	*last = pointer
	return moved
}

func stylePopupGlass(c *ui.Context, panel ui.Element, radius float32, opaqueBg, glassBg color.NRGBA, blur float32, opaqueShadow, glassShadow theme.Shadow) ui.Element {
	panel.Radius(radius)
	if isGlassPopup(c) {
		values := ui.Local(panel, "uikit.popover.glass-values", func() *shader.Values {
			return frostedPopupShader.NewValues()
		})
		return SurfaceMaterialShadow(panel, frostedGlassMaterial{radius: blur, tint: Color(glassBg), values: *values}, glassShadow)
	}
	return SurfaceShadow(panel, Color(opaqueBg), opaqueShadow)
}

func styleSelectPopupSurface(c *ui.Context, panel ui.Element) ui.Element {
	t := theme.Current()
	return stylePopupGlass(c, panel.Padding(PopoverInset), t.Radius.Lift, t.Color.Surface.Raised, t.Color.Glass.PopupBg, t.Glass.PopupBlur, t.Shadow.Lift, t.Shadow.PopupGlass)
}

// PopoverInset separates highlighted rows from their panel. PopoverActionInset
// aligns the content within each row with the surrounding unhighlighted labels.
const (
	PopoverInset       = theme.SpaceXS
	PopoverActionInset = theme.SpaceSM
)

// PopoverSurface shares styling across panels with different placement and dismissal rules.
func PopoverSurface(c *ui.Context, panel ui.Element) ui.Element {
	t := theme.Current()
	return stylePopupGlass(c, panel, t.Radius.Popover, t.Color.Surface.Raised, t.Color.Glass.PopupBg,
		t.Glass.PopupBlur, t.Shadow.Lift, t.Shadow.PopupGlass).Column().Padding(PopoverInset)
}

// PopoverAction is a borderless button with room for a custom label and value.
func PopoverAction(c *ui.Context, label string, disabled bool) ui.Element {
	t := theme.Current()
	row := ui.ButtonBase(c).Label(label).Disabled(disabled).FocusRing(false).Gap(t.Space.SM)
	stylePopoverAction(c, row)
	if row.FocusVisible() && !row.IsDisabled() {
		FocusOutline(row, theme.InsetRadius(t.Radius.Popover, PopoverInset), t)
	}
	return StyleDisabled(row, disabled)
}

func stylePopoverAction(c *ui.Context, row ui.Element) {
	t := theme.Current()
	hover, pressed := t.PopupActionFills(BackdropTranslucent(c))
	row.Height(t.Size.ControlMd).PaddingX(PopoverActionInset).
		Radius(theme.InsetRadius(t.Radius.Popover, PopoverInset)).Justify(ui.Start)
	SurfaceFill(row, animatedControlFill(row, Color(hover).Alpha(0), Color(hover), Color(pressed), t.Motion.Duration.Focus))
}

// Popover leaves opening with its caller and uses the SDK's outside-press,
// Escape, edge avoidance and focus-return lifecycle.
func Popover(c *ui.Context, anchor ui.Element, open *bool, props PopoverProps, body func()) ui.Element {
	t := theme.Current()
	width, height := c.Size()
	return ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		PopoverSurface(c, panel).Label(props.Label).
			MaxWidth(max(0, width-t.Space.XXL)).MaxHeight(max(0, height-t.Space.XXL))
		if props.Width > 0 {
			panel.Width(props.Width)
		}
		switch props.Placement {
		case PlacementBottomEnd:
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(t.Space.XS, 0, 0, 0)
		case PlacementTop:
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, t.Space.XS, 0)
		case PlacementLeft:
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorTopEnd).MarginEnd(t.Space.XS)
		case PlacementRight:
			panel.AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).MarginStart(t.Space.XS)
		default:
			panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(t.Space.XS, 0, 0, 0)
		}
		panel.Transition(popupTransition(c, t, props.Motion)).Children(body)
	})
}

// MenuEntry is one item of an in-window menu.
type MenuEntry struct {
	ID, Label, Shortcut     string
	Group                   string
	Icon                    IconName
	Image                   ui.ImageSource
	Modifiers               ui.Modifiers
	ShortcutKey             ui.Key
	Disabled, Radio, Danger bool
	Separator               bool
	Checked                 *bool
	Children                []MenuEntry
	OnChoose                func()
}

func RowMenuOn(c *ui.Context, row, trigger ui.Element, entries []MenuEntry, motion MotionMode) bool {
	return menuOn(c, trigger, row, entries, false, motion)
}

func ContextMenuOn(c *ui.Context, row ui.Element, entries []MenuEntry, motion MotionMode, targets ...ui.Element) bool {
	return menuOn(c, row, row, entries, true, motion, targets...)
}

func MenuOn(c *ui.Context, trigger ui.Element, entries []MenuEntry, motion MotionMode) ui.Element {
	menuOn(c, trigger, ui.Element{}, entries, false, motion)
	return trigger
}

type menuState struct {
	Open, Context bool
	Point         ui.Point
}

func MenuOpen(trigger ui.Element) bool { return localMenuState(trigger).Open }

func localMenuState(trigger ui.Element) *menuState {
	return ui.Local(trigger, "uikit.menu.state", func() menuState { return menuState{} })
}

func menuOn(c *ui.Context, trigger, row ui.Element, entries []MenuEntry, contextOnly bool, motion MotionMode, targets ...ui.Element) bool {
	state := localMenuState(trigger)
	open, wasOpen, opening := &state.Open, state.Open, false
	keyOpen := !contextOnly && trigger.Shortcut(0, ui.KeyDown)
	if trigger.IsDisabled() || len(entries) == 0 {
		*open = false
	} else {
		context, keyboard := false, false
		if row.ID() != 0 {
			context = row.RightClicked() || trigger.RightClicked()
			for _, target := range targets {
				context = context || target.RightClicked()
			}
			keyboard = row.Shortcut(ui.Shift, ui.KeyF10)
		}
		if context || keyboard {
			bounds := row.Bounds()
			state.Point = ui.Point{X: bounds.X, Y: bounds.Y + bounds.H}
			if context {
				x, y, _ := row.PointerPosition()
				state.Point = ui.Point{X: bounds.X + x, Y: bounds.Y + y}
			}
			*open, state.Context, opening = true, true, true
		} else if !contextOnly && (trigger.Clicked() || keyOpen) {
			*open, state.Context = !*open, false
			opening = *open
		}
	}
	if !contextOnly {
		trigger.Role(ui.RoleMenuButton).Expanded(*open)
		if *open {
			SurfaceFill(trigger.Opacity(1), Color(theme.Current().Color.State.Pressed))
		}
	}
	focusTarget := trigger
	if state.Context {
		focusTarget = row
	}
	chosen := false
	closeMenu := func(restoreFocus bool) {
		*open = false
		if !restoreFocus {
			chosen = true
		} else if !trigger.IsDisabled() {
			focusTarget.Focus()
		}
		c.Invalidate()
	}
	anchor := trigger
	var point *ui.Point
	if *open && state.Context {
		point = &state.Point
		ui.Overlay(c, func() {
			anchor = ui.Box(c).Key(struct {
				Kind    string
				Trigger uint64
			}{"uikit.menu.point", trigger.ID()}).Absolute().Left(point.X).Top(point.Y).
				Size(0, 0).PassThrough().Role(ui.RoleNone)
		})
	}
	outside, picked := menuPopup(c, anchor, open, entries, false, opening, closeMenu, point, motion)
	if picked {
		chosen = true
	}
	if wasOpen && !*open && !outside && !chosen && !trigger.IsDisabled() {
		focusTarget.Focus()
	}
	return opening
}

func menuPopup(c *ui.Context, anchor ui.Element, open *bool, entries []MenuEntry, submenu, focusFirst bool, closeMenu func(bool), point *ui.Point, motion MotionMode) (bool, bool) {
	outside, chosen := false, false
	ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		t := theme.Current()
		panel.Key(struct {
			Kind   string
			Anchor uint64
		}{"uikit.menu", anchor.ID()})
		styleSelectPopupSurface(c, panel).Role(ui.RoleMenu).Label(locales.T("messageActionsMenu2")).Column().KeepFocus().
			Transition(popupTransition(c, t, motion))
		outside = panel.PressedOutside()
		pointerMoved := popupPointerMoved(panel, "uikit.menu.pointer")
		if submenu {
			panel.AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).MarginStart(t.Space.XS)
		}
		_, height := c.Size()
		hasChecks, hasIcons := false, false
		for _, entry := range entries {
			hasChecks = hasChecks || entry.Checked != nil
			hasIcons = hasIcons || entry.Icon != "" || entry.Image != nil
		}
		child := ui.Local(panel, "uikit.menu.child", func() string { return "" })
		if submenu && panel.OverlayShortcut(0, ui.KeyLeft) {
			*open = false
			anchor.Focus()
			c.Invalidate()
		}
		var viewport ui.Element
		if submenu {
			viewport = ui.Scroll(c).MaxHeight(max(0, height-t.Space.XXL)).MinHeight(0).FillWidth()
		} else if point != nil {
			room := max(point.Y, height-point.Y) - t.Space.MD
			viewport = ui.Scroll(c).MaxHeight(max(0, room)).MinHeight(0).FillWidth()
		} else {
			viewport = SelectPopupViewport(c, anchor, panel)
		}
		if submenu || point != nil {
			scroll := ui.Local(viewport, "uikit.menu.scroll", func() ui.ScrollState { return ui.ScrollState{} })
			viewport.TrackScroll(scroll)
			Scrollbars(c, panel, viewport, scroll, ScrollbarProps{Label: locales.T("messageMenuScrollbar")})
		}
		translucent := isGlassPopup(c)
		viewport.FocusGroup(ui.Vertical).Children(func() {
			first := true
			for i, entry := range entries {
				if entry.Separator {
					PopupDivider(c.Key(entry.ID)).Margin(t.Space.XS)
					continue
				}
				if entry.Group != "" && (i == 0 || entry.Group != entries[i-1].Group) {
					popupGroupHeading(c, entry.Group, i == 0)
				}
				item := ui.ButtonBase(c.Key(entry.ID)).Role(ui.RoleMenuItem).Label(entry.Label).
					Height(t.Size.Control).FillWidth().Shrink(0).PaddingX(t.Space.SM).Gap(t.Space.SM).
					Radius(theme.InsetRadius(t.Radius.Lift, PopoverInset)).FocusRing(false).Justify(ui.Start).Disabled(entry.Disabled)
				if entry.Checked != nil {
					role := ui.RoleMenuItemCheckBox
					if entry.Radio {
						role = ui.RoleMenuItemRadio
					}
					item.Role(role).Checked(*entry.Checked)
				}
				if first && !entry.Disabled {
					if focusFirst {
						item.Focus()
					}
					first = false
				}
				if !entry.Disabled && pointerMoved && item.Hovered() {
					item.Focus()
				}
				ink, background := Color(t.Color.Text.Primary), ui.Transparent
				dangerInk := t.Color.Danger.Text
				if translucent {
					dangerInk = t.Color.Glass.DangerText
				}
				if entry.Danger {
					ink = Color(dangerInk)
				}
				if !entry.Disabled && (item.Focused() || *child == entry.ID) {
					background, ink = Color(PopupHoverBg(c, t)), Color(t.Color.Text.Primary)
					if entry.Danger {
						dangerBg := t.Color.Danger.Subtle
						if translucent {
							dangerBg = t.Color.Glass.DangerHover
						}
						background, ink = Color(dangerBg), Color(dangerInk)
					}
				}
				itemAnim := Tween(t.Motion.Duration.Fast)
				animatedInk := item.AnimateColor("fg", ink, itemAnim)
				SurfaceFill(item, item.AnimateColor("bg", background, itemAnim)).TextColor(animatedInk)
				StyleDisabled(item, entry.Disabled)
				item.Children(func() {
					if hasIcons {
						ui.Box(c).Size(t.Size.Icon, t.Size.Icon).Center().PassThrough().Children(func() {
							if entry.Icon != "" {
								ui.Icon(c, IconSVG(entry.Icon)).Size(t.Size.Icon, t.Size.Icon).PassThrough()
							} else if entry.Image != nil {
								ui.Image(c, entry.Image).Size(t.Size.Icon, t.Size.Icon).PassThrough()
							}
						})
					}
					ui.Text(c, entry.Label).FontSize(t.Font.Size.Body).SingleLine().PassThrough()
					ui.Spacer(c).PassThrough()
					if entry.Shortcut != "" {
						Kbd(c, entry.Shortcut, KbdProps{Tone: KbdFlat}).TextColor(animatedInk)
					}
					if hasChecks {
						ui.Box(c).Size(t.Size.Icon, t.Size.Icon).Center().PassThrough().Children(func() {
							if entry.Checked != nil && *entry.Checked {
								ui.Icon(c, IconSVG(IconCheck)).Size(t.Size.IconSm, t.Size.IconSm).PassThrough()
							}
						})
					}
					if len(entry.Children) != 0 {
						ui.Icon(c, IconSVG(IconArrowRight)).Size(t.Size.IconXs, t.Size.IconXs).PassThrough()
					}
				})
				if entry.Disabled {
					continue
				}
				if len(entry.Children) == 0 {
					if *child != "" && (item.Focused() || pointerMoved && item.Hovered()) {
						*child = ""
						c.Invalidate()
					}
					if item.Clicked() || (entry.ShortcutKey != 0 && panel.OverlayShortcut(entry.Modifiers, entry.ShortcutKey)) {
						chosen = true
						closeMenu(false)
						if entry.OnChoose != nil {
							entry.OnChoose()
						}
					}
					continue
				}
				keyOpen := item.Shortcut(0, ui.KeyRight) || item.Clicked()
				if (pointerMoved && item.Hovered() || keyOpen) && *child != entry.ID {
					*child = entry.ID
					c.Invalidate()
				}
				childOpen := *child == entry.ID
				wasChildOpen := childOpen
				item.Expanded(childOpen)
				childOutside, childChosen := menuPopup(c, item, &childOpen, entry.Children, true, keyOpen, closeMenu, nil, motion)
				if childChosen {
					chosen = true
				}
				if wasChildOpen && !childOpen {
					*child = ""
					c.Invalidate()
					if !childOutside && !childChosen {
						item.Focus()
					}
				}
			}
		})
	})
	return outside, chosen
}

type Option[T comparable] struct {
	Value         T
	Label, Detail string
	Group         string
	Disabled      bool
	Leading       func()
}

type SelectProps struct {
	Label, Placeholder, Error, Detail string
	Handle                            *ui.Handle
	Disabled                          bool
	Leading                           func()
	Motion                            MotionMode
}

func selectPopupPanel(c *ui.Context, trigger, panel ui.Element, kind string, motion MotionMode) ui.Element {
	t := theme.Current()
	panel.Key(struct {
		Kind    string
		Trigger uint64
	}{kind, trigger.ID()})
	width, _ := c.Size()
	available := max(0, width-2*PopoverInset)
	return styleSelectPopupSurface(c, panel).MaxWidth(available).MinWidth(min(trigger.Bounds().W, available)).
		Transition(popupTransition(c, t, motion))
}

func styleOptionRow[T comparable](c *ui.Context, item ui.Element, option Option[T], highlighted, checked bool) {
	t := theme.Current()
	StyleDisabled(item, option.Disabled)
	item.FillWidth().MinWidth(0).MinHeight(t.Size.Control).Padding(t.Space.XS, t.Space.SM).Gap(t.Space.SM).
		Radius(theme.InsetRadius(t.Radius.Lift, PopoverInset)).AlignItems(ui.Center)
	bg, fg := ui.Transparent, Color(t.Color.Text.Primary)
	if highlighted {
		bg = Color(PopupHoverBg(c, t))
	}
	anim := Tween(t.Motion.Duration.Fast)
	SurfaceFill(item, item.AnimateColor("bg", bg, anim)).TextColor(item.AnimateColor("fg", fg, anim))
	item.Children(func() {
		if option.Leading != nil {
			option.Leading()
		}
		ui.Text(c, option.Label).FontSize(t.Font.Size.Body).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).PassThrough()
		if option.Detail != "" {
			ui.Text(c, option.Detail).FontSize(t.Font.Size.Footnote).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).PassThrough()
		}
		ui.Spacer(c).PassThrough()
		checkTarget := float32(0)
		if checked {
			checkTarget = 1
		}
		mark := ui.Icon(c, IconSVG(IconCheck)).Size(t.Size.IconSm, t.Size.IconSm).Shrink(0).PassThrough()
		mark.Opacity(Visual(mark, "check", checkTarget, t.Motion.Duration.Fast))
	})
}

func Select[T comparable](c *ui.Context, selected *T, options []Option[T], props SelectProps) ui.Element {
	t := theme.Current()
	reduced := MotionReduced(c, props.Motion)
	parts := ui.SelectBase(c, selected)
	trigger := parts.Trigger.Height(t.Size.Control).FillWidth().MinWidth(0).PaddingX(t.Space.SM).Gap(t.Space.SM).Radius(t.Radius.Control).
		FontSize(t.Font.Size.Body).Label(props.Label).Disabled(props.Disabled).FocusRing(false)
	if props.Handle != nil {
		trigger.Bind(props.Handle)
	}
	label, matched, detail := fmt.Sprint(*selected), false, props.Detail
	var leading func()
	for _, option := range options {
		if option.Value == *selected {
			matched, label, leading = true, option.Label, option.Leading
			if detail == "" {
				detail = option.Detail
			}
			break
		}
	}
	placeholder := props.Placeholder != "" && (!matched || label == "")
	if placeholder {
		label = props.Placeholder
	}
	if props.Leading != nil {
		leading = props.Leading
	}
	trigger.Children(func() {
		if leading != nil {
			leading()
		}
		text := ui.Text(c, label).FontSize(t.Font.Size.Body).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).PassThrough()
		if placeholder {
			text.TextColor(Color(t.Color.Text.InputPlaceholder))
		}
		if detail != "" {
			ui.Text(c, detail).Grow(1).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…").FontSize(t.Font.Size.Footnote).
				TextColor(Color(t.Color.Text.Secondary)).PassThrough()
		} else {
			text.Grow(1)
		}
		if props.Error != "" && !props.Disabled {
			ui.Icon(c, IconSVG(IconAlertCircle)).Size(t.Size.FormErrorIcon, t.Size.FormErrorIcon).
				Shrink(0).TextColor(Color(t.Color.Danger.Text)).PassThrough()
		}
		chevronRot := float32(0)
		if parts.Open() {
			chevronRot = 180
		}
		chevron := Icon(c, IconChevronDown, IconProps{Size: SizeSm, Tone: ToneTertiary}).Key("chevron").Shrink(0).PassThrough()
		if reduced {
			chevron.Rotate(chevronRot)
		} else {
			chevron.AnimatePose(ui.Pose{Rotate: chevronRot}, Anim(c, t.Motion.Duration.Focus, props.Motion))
		}
	})
	StyleDisabled(trigger, props.Disabled)
	focused := trigger.Focused()
	styleFormControlWithOptions(c, trigger, props.Error, trigger.FocusVisible() || parts.Open(), fieldErrorOptions{
		showBubble: !parts.Open() && (focused || trigger.Hovered()),
		announce:   focused,
	})
	if !trigger.IsDisabled() {
		parts.Popup(func(panel ui.Element) {
			selectPopupPanel(c, trigger, panel, "uikit.select", props.Motion)
			SelectPopupViewport(c, trigger, panel).Children(func() {
				for i, option := range options {
					if option.Group != "" && (i == 0 || option.Group != options[i-1].Group) {
						popupGroupHeading(c, option.Group, i == 0)
					}
					// Item reads hover during construction, so its identity must already be assigned.
					c.Key(option.Value)
					var item ui.Element
					if option.Disabled {
						// SelectBase does not skip disabled Items for keyboard selection.
						item = ui.Row(c).Role(ui.RoleListItem).Label(option.Label).Disabled(true)
					} else {
						item = parts.Item(option.Value).Role(ui.RoleListItem).Label(option.Label)
					}
					styleOptionRow(c, item, option, item.Highlighted(), option.Value == *selected)
				}
			})
		})
	}
	return trigger
}

func StringOptions(labels []string) []Option[string] {
	options := make([]Option[string], len(labels))
	for index, label := range labels {
		options[index] = Option[string]{Value: label, Label: label}
	}
	return options
}

// SelectPopupViewport leaves placement with SelectBase while keeping its options
// scrollable within the larger space above or below the trigger.
func SelectPopupViewport(c *ui.Context, trigger, panel ui.Element) ui.Element {
	_, height := c.Size()
	bounds, layout := trigger.Bounds(), trigger.LayoutBounds()
	trigger.DrawOver(func(_ *ui.Painter, rect ui.Rect) {
		if rect.Y != layout.Y || rect.H != layout.H {
			c.Invalidate()
		}
	})
	room := max(bounds.Y, height-bounds.Y-bounds.H) - theme.SpaceXS
	viewport := ui.Scroll(c).FillWidth().MinHeight(0).MaxHeight(max(0, room-2*PopoverInset))
	scroll := ui.Local(viewport, "uikit.popup.scroll", func() ui.ScrollState { return ui.ScrollState{} })
	viewport.TrackScroll(scroll)
	Scrollbars(c, panel, viewport, scroll, ScrollbarProps{Label: locales.T("messageOptionsScrollbar")})
	return viewport
}

type MultiSelectProps struct {
	Label, Placeholder, Error string
	Handle                    *ui.Handle
	Disabled                  bool
	Motion                    MotionMode
}

func MultiSelect[T comparable](c *ui.Context, selected *[]T, options []Option[T], props MultiSelectProps) ui.Element {
	t := theme.Current()
	py, px := chipFieldPadding(t, len(*selected) == 0)
	root := ui.Row(c).FillWidth().MinWidth(0).MinHeight(t.Size.Control).
		Padding(py, py, py, px).Gap(t.Space.XS).AlignItems(ui.Center).
		Radius(t.Radius.Control).Disabled(props.Disabled).
		Focusable().FocusRing(false).Role(ui.RoleComboBox).Label(props.Label)
	if props.Handle != nil {
		root.Bind(props.Handle)
	}
	open := ui.Local(root, "uikit.multiselect.open", func() bool { return false })
	if props.Disabled {
		*open = false
	}
	remove := -1
	var toggle ui.Element
	root.Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Wrap().Gap(t.Space.XS).AlignItems(ui.Center).Children(func() {
			for index, value := range *selected {
				label := fmt.Sprint(value)
				for _, option := range options {
					if option.Value == value {
						label = option.Label
						break
					}
				}
				inputChip(c.Key(value), t).MaxWidthPercent(100).Children(func() {
					ui.Text(c, label).FontSize(t.Font.Size.Footnote).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…").PassThrough()
					if chipRemoveButton(c, t, locales.T("messageRemove")+label, props.Disabled).Clicked() {
						remove = index
					}
				})
			}
			if len(*selected) == 0 {
				ui.Text(c, props.Placeholder).FontSize(t.Font.Size.Body).TextColor(Color(t.Color.Text.InputPlaceholder)).SingleLine().PassThrough()
			}
		})
		if props.Error != "" && !props.Disabled {
			ui.Icon(c, IconSVG(IconAlertCircle)).Size(t.Size.FormErrorIcon, t.Size.FormErrorIcon).
				Shrink(0).TextColor(Color(t.Color.Danger.Text)).PassThrough()
		}
		toggle = IconButton(c, IconChevronDown, IconButtonProps{
			Key: "options", Label: props.Label, Size: SizeSm, Disabled: props.Disabled, ControlInset: t.Space.XXS,
		}).Shrink(0)
	})
	if remove >= 0 {
		*selected = slices.Delete(*selected, remove, remove+1)
		c.Invalidate()
	}
	justOpened := false
	if !props.Disabled && remove < 0 {
		if root.Clicked() || toggle.Clicked() || root.Shortcut(0, ui.KeyDown) || root.Shortcut(0, ui.KeyEnter) || root.Shortcut(0, ui.KeySpace) {
			*open = !*open
			justOpened = *open
			root.Focus()
			c.Invalidate()
		}
	}
	root.Expanded(*open)
	StyleDisabled(root, props.Disabled)
	within := root.FocusWithin()
	styleFormControlWithOptions(c, root, props.Error, root.FocusVisible() || *open, fieldErrorOptions{
		showBubble: !*open && (within || root.Hovered()),
		announce:   within,
	})
	if props.Disabled {
		return root
	}
	ui.PopoverBase(c, root, open, func(panel ui.Element) {
		selectPopupPanel(c, root, panel, "uikit.multiselect", props.Motion).Column().Role(ui.RoleMenu).Label(props.Label).KeepFocus()
		pointerMoved := popupPointerMoved(panel, "uikit.multiselect.pointer")
		SelectPopupViewport(c, root, panel).FocusGroup(ui.Vertical).Children(func() {
			first := true
			for _, option := range options {
				checked := slices.Contains(*selected, option.Value)
				item := ui.ButtonBase(c.Key(option.Value)).Justify(ui.Start).FocusRing(false).
					Role(ui.RoleMenuItemCheckBox).Checked(checked).Label(option.Label).Disabled(option.Disabled)
				if first && !option.Disabled {
					if justOpened {
						item.Focus()
					}
					first = false
				}
				if !option.Disabled && pointerMoved && item.Hovered() {
					item.Focus()
				}
				styleOptionRow(c, item, option, !option.Disabled && item.Focused(), checked)
				if !option.Disabled && item.Clicked() {
					if index := slices.Index(*selected, option.Value); index >= 0 {
						*selected = slices.Delete(*selected, index, index+1)
					} else {
						*selected = append(*selected, option.Value)
					}
					c.Invalidate()
				}
			}
		})
	})
	return root
}

func StyleTooltip(tip ui.Element) ui.Element {
	t := theme.Current()
	tip.MaxWidth(t.Size.TooltipMaxWidth).Padding(t.Space.XS, t.Space.SM).
		Radius(t.Radius.ControlSm).TextColor(Color(t.Color.Tooltip.Text)).FontSize(t.Font.Size.Footnote)
	return SurfaceShadow(tip, Color(t.Color.Tooltip.Bg), t.Shadow.Tooltip)
}

func Tip(c *ui.Context, anchor ui.Element, label string, shortcuts ...string) ui.Element {
	shortcut, description := "", label
	if len(shortcuts) != 0 && shortcuts[0] != "" {
		shortcut = shortcuts[0]
		description += " " + shortcut
	}
	anchor.Description(description)
	attachTip(c, anchor, label, shortcut)
	return anchor
}

func attachTip(c *ui.Context, anchor ui.Element, label, shortcut string) {
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		StyleTooltip(tip).AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, theme.SpaceSM, 0).Children(func() {
			ui.Row(c).Gap(theme.SpaceSM).AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Text(c, label).PassThrough()
				if shortcut != "" {
					Kbd(c, shortcut, KbdProps{Tone: KbdOnInk})
				}
			})
		})
	})
}

func HelpTip(c *ui.Context, hint string) ui.Element {
	t := theme.Current()
	icon := ui.Icon(c, IconSVG(IconHelp)).Size(t.Size.IconSm, t.Size.IconSm).Shrink(0).Label(hint)
	ink := t.Color.Text.Tertiary
	if icon.Hovered() {
		ink = t.Color.Text.Secondary
	}
	icon.TextColor(Color(ink))
	attachTip(c, icon, hint, "")
	return icon
}
