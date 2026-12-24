package uikit

import (
	"math"
	"strconv"

	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

var sessionTabsFade = shader.MustCompile(`package main

var LeftExtent float
var RightExtent float

func ColorEffect(pos vec2, color vec4) vec4 {
	right := rectSize().x
	opacity := float(1)
	if RightExtent > 0 {
		opacity *= clamp((right-pos.x)/RightExtent, 0, 1)
	}
	if LeftExtent > 0 {
		opacity *= clamp(pos.x/LeftExtent, 0, 1)
	}
	return color * opacity
}
`)

type ConnState uint8

const (
	ConnDisconnected ConnState = iota
	ConnConnecting
	ConnConnected
	ConnError
)

func (state ConnState) Label() string {
	switch state {
	case ConnConnected:
		return locales.T("messageConnected")
	case ConnConnecting:
		return locales.T("messageConnecting2")
	case ConnError:
		return locales.T("messageConnectionFailed")
	}
	return locales.T("messageDisconnected")
}

// SessionTabGap also separates the tabs in the drag layout.
const SessionTabGap = theme.SpaceXS

type SessionTabVariant uint8

const (
	SessionTabTerminal SessionTabVariant = iota
	SessionTabFiles
)

type SessionTabProps struct {
	Key                   any
	Title, Hint           string
	Selected              bool
	Variant               SessionTabVariant
	State                 ConnState
	ReduceMotion          bool
	Handle                *ui.Handle
	Extra                 int
	CloseLabel, DragLabel string
	CloseIcon             *ui.SVG
}

func sessionTabMotion() ui.Animation {
	return ui.Animation{Spring: Spring(theme.Current().Motion.Spring.Displace)}
}

func SessionTab(c *ui.Context, props SessionTabProps) ui.Element {
	t := theme.Current()

	button := ui.ButtonBase(c.Key(props.Key)).Height(t.Size.Control).
		PaddingX(t.Space.SM).Gap(t.Space.SM).Radius(t.Radius.Control).FocusRing(false)
	if props.Handle != nil {
		button.Bind(props.Handle)
	}
	var revealOptions ui.ScrollIntoViewOptions
	if !props.ReduceMotion {
		motion := sessionTabMotion()
		button.Transition(ui.ElementTransition{
			Position: true, Animation: &motion,
			Exit: &ui.Motion{Collapse: true}, ExitDuration: t.Motion.Duration.Collapse, ExitEase: Easing(t.Motion.Easing.Out),
		})
		if props.Selected && button.Bounds().W > 0 {
			revealOptions.Animation = &motion
		}
	}
	button.AlignItems(ui.Center).Role(ui.RoleTab).Label(props.Title).Selected(props.Selected)
	selected := ui.Local(button, "uikit.tabs.selected", func() bool { return false })
	button.Children(func() {
		// Keep the selected tab clear of the scroller's edge fade.
		reveal := ui.Box(c.Key("tab-reveal")).Absolute().Left(0).Top(0).Bottom(0).
			Right(-t.Size.FadeExtent).PassThrough().Role(ui.RoleNone)
		if props.Selected && !*selected {
			// Reveal once so later frames still allow manual scrolling.
			reveal.ScrollIntoView(revealOptions)
		}
	})
	*selected = props.Selected
	foreground := sessionTabForeground(props, button.Hovered())
	animation := Tween(t.Motion.Duration.Focus)
	hint := props.Hint
	if hint != "" {
		hint += " · "
	}
	hint += props.State.Label()
	if button.Bounds().W >= t.Size.TabTitleMaxWidth+sessionTabLeadingWidth(props)+t.Size.Icon+4*t.Space.SM {
		hint = props.Title + " · " + hint
	}
	Tip(c, button, hint)
	background := ui.Transparent
	if props.Selected {
		background = Color(t.Color.Glass.TitleTab)
	} else if button.Hovered() {
		background = Color(t.Color.State.TabHover)
	}
	// The window material switches appearance immediately. Only interpolate
	// between tab states that belong to the same light or dark palette.
	textKey, fillKey := "text-light", "fill-light"
	if t.IsDark {
		textKey, fillKey = "text-dark", "fill-dark"
	}
	button.TextColor(button.AnimateColor(textKey, foreground, animation))
	fill := button.AnimateColor(fillKey, background, animation)
	if props.Selected {
		SurfaceShadow(button, fill, t.Shadow.TitleTab)
	} else {
		SurfaceFill(button, fill)
	}
	if button.FocusVisible() {
		FocusOutline(button, t.Radius.Control, t)
	}
	return button
}

type SessionTabParts struct {
	Close, DragHandle ui.Element
}

// SessionTabWidth measures the same label and close slot used by live tabs.
func SessionTabWidth(props SessionTabProps) float32 {
	t := theme.Current()

	font := ui.Font{Family: t.Font.Family.Ui, Size: t.Font.Size.Body, Weight: t.Font.Weight.Medium}
	titleWidth, _ := ui.ShapeText(props.Title, font, 0).Size()
	width := sessionTabLeadingWidth(props) + min(titleWidth, t.Size.TabTitleMaxWidth) + t.Size.Icon + 4*t.Space.SM
	if props.Extra > 0 {
		font.Size, font.Weight, font.Features = t.Font.Size.Caption, t.Font.Weight.Regular, "tnum"
		countWidth, _ := ui.ShapeText("+"+strconv.Itoa(props.Extra), font, 0).Size()
		width += t.Space.SM + countWidth
	}
	return width
}

// SessionTabPreview draws a selected tab without input, focus, or tooltip ownership.
func SessionTabPreview(c *ui.Context, props SessionTabProps) ui.Element {
	t := theme.Current()

	props.Selected = true
	preview := ui.Row(c).Key(props.Key).Height(t.Size.Control).Shrink(0).
		PaddingX(t.Space.SM).Gap(t.Space.SM).Radius(t.Radius.Control).
		Center().TextColor(sessionTabForeground(props, false)).Clip().PassThrough()
	SurfaceShadow(preview, Color(t.Color.Glass.TitleTab), t.Shadow.TitleTab)
	return preview.Children(func() {
		sessionTabLabel(c, props)
		ui.Box(c).Key("close-tab").Size(t.Size.Icon, t.Size.TabContentHeight).Shrink(0).Center().PassThrough().Children(func() {
			ui.Icon(c, props.CloseIcon).Size(t.Size.Icon, t.Size.Icon).
				TextColor(Color(t.Color.Icon.Default)).PassThrough()
		})
	})
}

func sessionTabForeground(props SessionTabProps, hovered bool) ui.Color {
	t := theme.Current()
	if props.State == ConnError && props.Selected {
		return Color(t.Color.Danger.OnTitleTab)
	}
	if props.Selected || hovered {
		return Color(t.Color.Text.Primary)
	}
	return Color(t.Color.Text.Secondary)
}

func sessionTabLeadingWidth(props SessionTabProps) float32 {
	t := theme.Current()
	if props.Variant == SessionTabTerminal && props.Extra > 0 {
		return t.Size.IconXs
	}
	return t.Size.TabSpinner
}

func sessionTabLabel(c *ui.Context, props SessionTabProps) {
	p := theme.Current()
	ui.Box(c).Width(sessionTabLeadingWidth(props)).Height(p.Size.TabContentHeight).Shrink(0).Center().PassThrough().Children(func() {
		if props.Variant == SessionTabTerminal && props.Extra > 0 {
			Icon(c, IconGrid, IconProps{Size: SizeXs, Tone: ToneSecondary}).PassThrough()
			return
		}
		StatusDot(c.Key("connection-indicator"), props.State, StatusDotProps{
			Motion: MotionOverride(props.ReduceMotion),
		}).PassThrough()
	})
	ui.Text(c, props.Title).FontSize(p.Font.Size.Body).FontWeight(p.Font.Weight.Medium).
		FixedLineHeight(p.Size.TabContentHeight).Top(p.Size.TabTitleOffset).MaxWidth(p.Size.TabTitleMaxWidth).SingleLine().PassThrough()
	if props.Extra > 0 {
		Count(c, props.Extra, CountProps{Style: CountInline}).FixedLineHeight(p.Size.TabContentHeight).Top(p.Size.TabCountOffset)
	}
}

// SessionTabContents leaves close, activation, menus and drag ownership with the caller.
func SessionTabContents(c *ui.Context, root ui.Element, props SessionTabProps) SessionTabParts {
	t := theme.Current()

	sessionTabLabel(c, props)
	// Extend the hit area into both gaps, keeping the icon and drag preview aligned.
	side := t.Size.TabContentHeight
	closeButton := IconButton(c, props.CloseIcon, IconButtonProps{
		Key: "close-tab", Label: props.CloseLabel, ControlInset: (t.Size.Control - side) / 2,
	})
	closeButton.Size(side, side).Shrink(0).MarginX((t.Size.Icon - side) / 2)
	parts := SessionTabParts{Close: closeButton}
	visible := float32(0)
	if props.Selected || root.Hovered() || parts.Close.FocusVisible() {
		visible = 1
	}
	parts.Close.Opacity(Visual(parts.Close, "visible", visible, t.Motion.Duration.Focus))
	if props.Variant == SessionTabTerminal {
		parts.DragHandle = ui.Box(c).Key("tab-drag-handle").Absolute().Top(0).Bottom(0).Left(0).Right(t.Size.TabDragHandleInset).Label(props.DragLabel)
	}
	return parts
}

type TabInputResult struct {
	Select int
	Close  bool
}

type tabMiddleInput struct {
	Up      ui.Point
	Target  uint64
	Pending bool
	Hits    []tabHit
}

type tabHit struct {
	ID    uint64
	Rect  ui.Rect
	Width float32
}

// SessionTabInput keeps keyboard and middle-click events independent from
// the caller's left-button drag source and workspace lifecycle.
func SessionTabInput(c *ui.Context, list, tab ui.Element, index, count int) TabInputResult {
	follow := ui.Local(list, "uikit.tabs.follow", func() int { return -1 })
	if *follow == index {
		tab.Focus().ScrollIntoView()
		*follow = -1
	}
	middle := ui.Local(list, "uikit.tabs.middle", func() tabMiddleInput { return tabMiddleInput{} })
	bounds := tab.Bounds()
	inside := func(point ui.Point) bool {
		return point.X >= bounds.X && point.Y >= bounds.Y && point.X < bounds.X+bounds.W && point.Y < bounds.Y+bounds.H
	}
	result := TabInputResult{Select: -1, Close: middle.Pending && middle.Target == tab.ID() && inside(middle.Up)}
	slot := len(middle.Hits)
	middle.Hits = append(middle.Hits, tabHit{ID: tab.ID(), Width: bounds.W})
	// Paint follows commit, so this records the current transformed hit box;
	// clipped-out tabs keep an empty rectangle and cannot catch a middle press.
	tab.Draw(func(_ *ui.Painter, _ ui.Rect) {
		if tab.Valid() {
			middle.Hits[slot].Rect = tab.Bounds()
		}
	})
	if result.Close {
		middle.Pending = false
	}
	if count == 0 {
		return result
	}
	// These scoped registrations also cover the close button's focus. The SDK
	// checks them before its FocusGroup moves focus, so selection follows once.
	switch {
	case tab.Shortcut(0, ui.KeyLeft):
		result.Select = (index - 1 + count) % count
	case tab.Shortcut(0, ui.KeyRight):
		result.Select = (index + 1) % count
	case tab.Shortcut(0, ui.KeyHome):
		result.Select = 0
	case tab.Shortcut(0, ui.KeyEnd):
		result.Select = count - 1
	}
	if result.Select >= 0 {
		*follow = result.Select
		c.Invalidate()
	}
	return result
}

type TabsResult struct {
	Root, Row, Scroller ui.Element
	Select              int
}

type SessionTabsProps struct {
	Scroll     *ui.ScrollState
	ScrollKey  any
	Motion     MotionMode
	StripInput func(ui.InputEvent) bool
	// BuildTabs preserves the caller's tab sources. BuildAdd places the action
	// beside the scroller so it stays visible without following scroll offsets.
	BuildTabs  func(list ui.Element)
	BuildAdd   func()
	AfterBuild func(strip ui.Element)
}

// SessionTabs owns the shared viewport, scroller and keyboard group.
func SessionTabs(c *ui.Context, props SessionTabsProps) TabsResult {
	result := TabsResult{Root: SessionTabsViewport(c).Row().Gap(SessionTabGap), Select: -1}
	scroll := props.Scroll
	if scroll == nil {
		scroll = ui.Local(result.Root, "uikit.tabs.scroll", func() ui.ScrollState { return ui.ScrollState{} })
	}
	result.Root.Children(func() {
		scrollerCtx := c
		if props.ScrollKey != nil {
			scrollerCtx = c.Key(props.ScrollKey)
		}
		result.Scroller = SessionTabsScroll(scrollerCtx, scroll)
		result.Scroller.Children(func() {
			result.Row = SessionTabsRow(c)
			middle := ui.Local(result.Row, "uikit.tabs.middle", func() tabMiddleInput { return tabMiddleInput{} })
			previousCount := len(middle.Hits)
			middle.Hits = middle.Hits[:0]
			result.Row.Children(func() {
				if props.BuildTabs != nil {
					props.BuildTabs(result.Row)
				}
			})
			animateTabRowClose(result.Row, middle.Hits, previousCount, MotionReduced(c, props.Motion))
		})
		middle := ui.Local(result.Row, "uikit.tabs.middle", func() tabMiddleInput { return tabMiddleInput{} })
		if count := len(middle.Hits); count != 0 {
			switch {
			case result.Row.Shortcut(0, ui.KeyLeft), result.Row.Shortcut(0, ui.KeyEnd):
				result.Select = count - 1
			case result.Row.Shortcut(0, ui.KeyRight), result.Row.Shortcut(0, ui.KeyHome):
				result.Select = 0
			}
			if result.Select >= 0 {
				follow := ui.Local(result.Row, "uikit.tabs.follow", func() int { return -1 })
				*follow = result.Select
				c.Invalidate()
			}
		}
		middle.Pending = false
		// MyGo delivers to the nearest handler without bubbling false results.
		// Keep middle presses and the existing strip controller in this one handler.
		stripInput := func(event ui.InputEvent) bool {
			if event.Button == 2 && (event.Kind == ui.InputPointerDown || event.Kind == ui.InputPointerUp) {
				bounds := scroll.Bounds(c)
				point := ui.Point{X: bounds.X + event.X, Y: bounds.Y + event.Y}
				if event.Kind == ui.InputPointerDown {
					middle.Target = 0
					for index := len(middle.Hits) - 1; index >= 0; index-- {
						hit := middle.Hits[index]
						if point.X >= hit.Rect.X && point.Y >= hit.Rect.Y && point.X < hit.Rect.X+hit.Rect.W && point.Y < hit.Rect.Y+hit.Rect.H {
							middle.Target = hit.ID
							break
						}
					}
				} else {
					middle.Up = point
					middle.Pending = !event.Canceled && event.X >= 0 && event.Y >= 0 && event.X < bounds.W && event.Y < bounds.H
					c.Invalidate()
				}
				return true
			}
			if props.StripInput != nil && props.StripInput(event) {
				return true
			}
			if event.Kind == ui.InputScroll && math.Abs(float64(event.DY)) > math.Abs(float64(event.DX)) {
				scroll.X = min(max(scroll.X+event.DY, 0), scroll.MaxX)
				c.Invalidate()
				return true
			}
			return false
		}
		if props.AfterBuild != nil {
			props.AfterBuild(result.Scroller)
		}
		result.Scroller.HandleInput(stripInput)
		if len(middle.Hits) > 0 {
			sessionTabsActions(c, &result, scroll, props)
		}
	})
	return result
}

// Shrink the scroll range with the tabs so the scroller neither clips the
// moving tail nor jumps the adjacent add button to its final position.
func animateTabRowClose(row ui.Element, tabs []tabHit, previousCount int, reduced bool) {
	const key = "tab-close-width"
	moving := !row.Settled(key)
	if reduced || len(tabs) > previousCount {
		if moving {
			row.Jump(key, 0)
		}
		return
	}
	if !moving {
		if len(tabs) == previousCount {
			return
		}
		row.Jump(key, row.LayoutBounds().W)
	}
	width := float32(max(0, len(tabs)-1)) * SessionTabGap
	for _, tab := range tabs {
		width += tab.Width
	}
	row.Width(max(0, row.AnimateTo(key, width, sessionTabMotion()))).Shrink(0)
}

func sessionTabsActions(c *ui.Context, parts *TabsResult, scroll *ui.ScrollState, props SessionTabsProps) {
	t := theme.Current()
	maxX, scrollX := scroll.MaxX, scroll.X
	if maxX > 0 {
		parts.Scroller.Effect(sessionTabsFade.Effect(shader.Options{Uniforms: map[string]any{
			"LeftExtent":  min(t.Size.FadeExtent, scrollX),
			"RightExtent": min(t.Size.FadeExtent, maxX-scrollX),
		}}))
	}
	if props.BuildAdd != nil {
		add := ui.Row(c.Key("tab-add")).Size(t.Size.ControlMd, t.Size.ControlMd).Shrink(0).Center()
		if !MotionReduced(c, props.Motion) {
			// Layout moves + with the tabs. Only its exit needs a transition.
			add.Transition(ui.ElementTransition{
				Duration: -1, ExitDuration: t.Motion.Duration.Collapse, ExitEase: Easing(t.Motion.Easing.Out),
				Exit: &ui.Motion{X: -parts.Scroller.Bounds().W},
			})
		}
		add.Children(props.BuildAdd)
	}
	// Layout updates the scroll range after the view built the edge fades.
	ui.Box(c).Key("tab-action-layout").Absolute().Fill().PassThrough().Role(ui.RoleNone).
		DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			if scroll.MaxX != maxX || scroll.X != scrollX {
				c.Invalidate()
			}
		})
}
