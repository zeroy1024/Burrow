package uikit

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

func Rail(c *ui.Context) ui.Element {
	t := theme.Current()
	return ui.Column(c).Width(t.Size.Rail).Shrink(0).Padding(t.Space.XS, t.Space.SM, t.Space.SM).
		Gap(t.Space.XS).AlignItems(ui.Center).Label(locales.T("messageMainNavigation")).Role(ui.RoleTabList).FocusGroup(ui.Vertical)
}

type RailButtonProps struct {
	Key      any
	Label    string
	Icon     *ui.SVG
	Selected bool
	Handle   *ui.Handle
	Motion   MotionMode
}

func RailButton(c *ui.Context, props RailButtonProps) ui.Element {
	t := theme.Current()
	button := ui.ButtonBase(c).Key(props.Key).Size(t.Size.RailButton, t.Size.RailButton).Radius(t.Radius.RailButton).
		Label(props.Label).Description(props.Label).Role(ui.RoleTab).Selected(props.Selected).FocusRing(false)
	if props.Handle != nil {
		button.Bind(props.Handle)
	}
	foreground, background := Color(t.Color.Text.Muted), ui.Transparent
	switch {
	case props.Selected:
		foreground, background = Color(t.Color.Text.Primary), Color(t.Color.State.RailSelected)
	case button.Pressed():
		background = Color(t.Color.State.RailPressed)
	case button.Hovered():
		foreground, background = Color(t.Color.Text.Primary), Color(t.Color.State.RailHover)
	}
	fade := Tween(t.Motion.Duration.Focus)
	// Selected supplies a native accent fill. The rail paints its own fade.
	button.Background(ui.Transparent)
	backgroundKey, iconKey := "background-light", "icon-light"
	if t.IsDark {
		backgroundKey, iconKey = "background-dark", "icon-dark"
	}
	paintBackground(button, localPaintColor(c, button, backgroundKey, background, fade), t.Radius.RailButton)
	ink := localPaintColor(c, button, iconKey, foreground, fade)
	if button.FocusVisible() {
		SurfaceShadow(button, ui.Transparent, t.Shadow.ControlFocus)
	}
	button.Children(func() {
		icon := ui.Box(c).Size(t.Size.IconMd, t.Size.IconMd).PassThrough()
		icon.Draw(func(p *ui.Painter, r ui.Rect) { p.Icon(props.Icon, r, ink.frame(p)) })
		if !MotionReduced(c, props.Motion) {
			scale := float32(1)
			if button.Pressed() {
				scale = 0.9
			}
			icon.AnimatePose(ui.Pose{Scale: scale}, ui.Animation{Spring: Spring(t.Motion.Spring.Displace)})
		}
	})
	ui.TooltipBase(c, button, func(tip ui.Element) {
		StyleTooltip(tip).AttachTo(button, ui.AnchorRight, ui.AnchorLeft).
			MarginStart(t.Space.SM).Children(func() { ui.Text(c, props.Label).PassThrough() })
	})
	return button
}

func TitleBar(c *ui.Context) ui.Element {
	bar := c.TitleBar()
	t := theme.Current()
	return ui.Row(c).Height(max(t.Size.Titlebar, bar.Height)).PaddingEnd(bar.Right).Shrink(0).Gap(t.Space.XS).DragWindow()
}

func TitleBarLeading(c *ui.Context, workspaceWidth float32) ui.Element {
	bar := c.TitleBar()
	t := theme.Current()
	return ui.Row(c).Width(max(workspaceWidth-t.Space.XS-SessionTabsInset(t), bar.Left+t.Size.Titlebar)).Shrink(0).PaddingStart(bar.Left + t.Space.SM).DragWindow()
}

// SessionTabsInset leaves room for the tab shadow. The leading region
// subtracts it so the first visible tab lines up with the first pane.
func SessionTabsInset(t *theme.Theme) float32 {
	return (t.Size.TabStripHeight - t.Size.Control) / 2
}

func SessionTabsViewport(c *ui.Context) ui.Element {
	t := theme.Current()
	return ui.Box(c).Grow(1).MinWidth(0).Height(t.Size.TabStripHeight).
		PaddingX(SessionTabsInset(t)).Clip()
}

func SessionTabsScroll(c *ui.Context, scroll *ui.ScrollState) ui.Element {
	e := ui.ScrollHorizontal(c).FillHeight()
	if scroll != nil {
		e.TrackScroll(scroll)
	}
	width, height := c.Size()
	return e.ScrollbarInsets(0, -width, -height, -width)
}

func SessionTabsRow(c *ui.Context) ui.Element {
	return ui.Row(c).Gap(SessionTabGap).FillHeight().Role(ui.RoleTabList).FocusGroup(ui.Horizontal)
}

func TitleBarActions(c *ui.Context) ui.Element {
	return ui.Row(c).PaddingEnd(theme.SpaceSM).Gap(theme.SpaceXS).Shrink(0)
}

func CountTabs(c *ui.Context, selected *int, items []SegItem, motion MotionMode) ui.Element {
	return Segmented(c, selected, items, SegmentedProps{Size: SizeSm, Motion: motion}).AlignSelf(ui.Center)
}

func SidePanelBody(c *ui.Context) ui.Element {
	return ui.Column(c).Width(theme.Current().Size.StatsPanel).FillHeight()
}

type SidePanelProps struct {
	Title, Subtitle string
	Width           float32
	Open            *bool
	Scroll          *ui.ScrollState
	Scrollbar       *ScrollbarState
	ScrollInput     func(ui.InputEvent) bool
	ContentPaddingX float32
	ContentPaddingY float32
	ScrollOverlay   func(ui.Element, *ui.ScrollState)
	Header          func() bool
	Footer          func()
}

type SidePanelResult struct {
	Root, Viewport ui.Element
	Close          bool
}

func SidePanel(c *ui.Context, props SidePanelProps, body func()) SidePanelResult {
	t := theme.Current()
	padding, width := props.ContentPaddingX, props.Width
	if padding == 0 {
		padding = t.Space.MD
	}
	if width == 0 {
		width = t.Size.StatsPanel
	}
	result := SidePanelResult{Root: ui.Column(c).Width(width).FillHeight()}
	if props.Open != nil && !*props.Open {
		result.Root.Hidden(true)
		return result
	}
	scroll := props.Scroll
	if scroll == nil {
		scroll = ui.Local(result.Root, "uikit.sidepanel.scroll", func() ui.ScrollState { return ui.ScrollState{} })
	}
	// When ScrollOverlay is nil, Scrollbars below already invalidates on MaxY changes.
	if props.ScrollOverlay != nil {
		previousMax := scroll.MaxY
		result.Root.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			if scroll.MaxY != previousMax {
				c.Invalidate()
			}
		})
	}
	result.Root.Children(func() {
		if props.Header != nil {
			result.Close = props.Header()
		} else {
			PaneHeader(c, HeaderProps{Density: DensityTitle, Title: props.Title, Subtitle: props.Subtitle}).
				Root.FillWidth().Height(t.Size.PanelHeader).Padding(0, padding)
		}
		if result.Close && props.Open != nil {
			*props.Open = false
		}
		result.Viewport = ui.Box(c).Key("status-viewport").Basis(0).Grow(1).MinHeight(0).Clip()
		if props.Footer == nil {
			result.Viewport.Radius(0, 0, t.Radius.Card, t.Radius.Card)
		}
		result.Viewport.Children(func() {
			content := ui.Scroll(c).Fill().MinHeight(0).TrackScroll(scroll).Padding(props.ContentPaddingY, padding)
			content.Children(body)
			if scroll.Y < scroll.MaxY {
				ScrollFade(c, EdgeBottom, ScrollFadeProps{Height: t.Size.FadeExtent, Gradient: true, Background: CardSurfaceBg(c, t)})
			}
			if props.ScrollOverlay != nil {
				content.ScrollbarInsets(0, -t.Space.MD, 0, 0)
				if props.ScrollInput != nil {
					content.HandleInput(props.ScrollInput)
				}
				props.ScrollOverlay(result.Viewport, scroll)
			} else {
				Scrollbars(c, result.Viewport, content, scroll, ScrollbarProps{
					Label: props.Title + locales.T("messageScrollbar"), State: props.Scrollbar, Input: props.ScrollInput,
				})
			}
		})
		if props.Footer != nil {
			ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.SM, padding).
				BorderWidth(t.Size.Divider, 0, 0, 0).BorderColor(Color(t.Color.Border.Divider)).
				AlignItems(ui.Center).Gap(t.Space.SM).Children(props.Footer)
		}
	})
	return result
}

func FileWorkspace(c *ui.Context) ui.Element {
	return ui.Column(c).Key("file-workspace").Grow(1).MinWidth(0).MinHeight(0)
}

func FilePanels(c *ui.Context) ui.Element {
	return ui.Box(c).Key("file-panels").Grow(1).FillWidth().MinWidth(0).MinHeight(0).ClipX()
}

func FilePane(c *ui.Context, key any, label string, focus *ui.Handle, focused bool) ui.Element {
	return Pane(c, PaneProps{Key: key, Kind: PaneFile, Label: label, Focused: focused}).Fill().Focusable().FocusRing(false).Bind(focus)
}

func FilePaneHeader(c *ui.Context) ui.Element {
	t := theme.Current()
	return PaneHeader(c, HeaderProps{Density: DensityToolbar}).Root.Height(t.Size.FileToolbar).PaddingX(t.Space.SM).Gap(t.Space.XS).FillWidth()
}

type PaneToggleProps struct {
	Label, Shortcut string
	Icon, IconOn    *ui.SVG
}

func PaneToggle(c *ui.Context, on *bool, props PaneToggleProps) ui.Element {
	t := theme.Current()
	surface := *t
	surface.Color.Icon.Default = t.Color.Text.Muted
	return IconButton(c, props.Icon, IconButtonProps{Label: props.Label, Shortcut: props.Shortcut, On: on, IconOn: props.IconOn, Surface: &surface})
}

func FilePaneFooter(c *ui.Context, props ...FooterProps) ui.Element {
	var footer FooterProps
	if len(props) != 0 {
		footer = props[0]
	}
	return PaneFooter(c, footer).Absolute().Bottom(0).Left(0).Right(0).Height(theme.Current().Size.StatusBar)
}

func FileDivider(c *ui.Context, left float32) ui.Element {
	return ui.Box(c).Key("file-divider").Absolute().Left(left).Top(0).Bottom(0).
		Width(WorkspaceGap).Cursor(ui.CursorResizeEW).Focusable().Role(ui.RoleSplitter).Label(locales.T("messageResizeLocalPane"))
}

func StyleFileDivider(c *ui.Context, divider ui.Element, dragging bool) {
	t := theme.Current()
	if divider.Hovered() || dragging || divider.FocusVisible() {
		ink := t.Color.Text.Placeholder
		if dragging {
			ink = t.Color.Accent.Indicator
		}
		divider.Center().Children(func() {
			ui.Box(c).Size(t.Size.SplitGripWidth, t.Size.SplitGripHeight).Radius(t.Radius.Pill).Background(Color(ink)).PassThrough()
		})
	}
}

func PaneLabel(c *ui.Context, label string, localOpen, active bool) ui.Element {
	t := theme.Current()
	bg, ink, weight := ui.Transparent, Color(t.Color.Text.Muted), t.Font.Weight.Medium
	if localOpen && active {
		bg, ink, weight = Color(t.Color.Accent.Subtle), Color(t.Color.Text.AccentStrong), t.Font.Weight.Semibold
	} else if !localOpen {
		ink, weight = Color(t.Color.Text.Primary), t.Font.Weight.Semibold
	}
	badge := ui.Row(c).Height(t.Size.ControlMd).PaddingX(t.Space.SM).Radius(t.Radius.ControlSm).Shrink(0)
	animation := Tween(t.Motion.Duration.Focus)
	return SurfaceFill(badge, badge.AnimateColor("label-bg", bg, animation)).Children(func() {
		text := ui.Text(c, label).FontSize(t.Font.Size.Body).FontWeight(weight).SingleLine()
		text.TextColor(text.AnimateColor("label-fg", ink, animation))
	})
}

type HistoryParts struct{ Back, Forward ui.Element }
type HistoryButtonProps struct{ BackShortcut, ForwardShortcut string }

func HistoryButtons(c *ui.Context, canBack, canForward bool, backIcon, forwardIcon *ui.SVG, options ...HistoryButtonProps) HistoryParts {
	var props HistoryButtonProps
	if len(options) != 0 {
		props = options[0]
	}
	return HistoryParts{
		Back:    IconButton(c, backIcon, IconButtonProps{Key: locales.T("messageBack"), Label: locales.T("messageBack"), Shortcut: props.BackShortcut, Disabled: !canBack}),
		Forward: IconButton(c, forwardIcon, IconButtonProps{Key: locales.T("messageForward"), Label: locales.T("messageForward"), Shortcut: props.ForwardShortcut, Disabled: !canForward}),
	}
}

type ScrollFadeProps struct {
	Height, TextBandOpacity        float32
	Translucent, Gradient, Uniform bool
	Background, MaskTint           ui.Color
}

func ScrollFade(c *ui.Context, edge Edge, options ...ScrollFadeProps) ui.Element {
	t := theme.Current()
	props := ScrollFadeProps{Gradient: true}
	if len(options) != 0 {
		props = options[0]
	}
	if props.Height == 0 {
		props.Height = t.Size.FadeExtent
	}
	if props.Background.A == 0 {
		props.Background = Color(t.Color.Surface.Card)
	}
	if props.MaskTint.A == 0 {
		props.MaskTint = Color(t.Color.Text.Primary)
	}
	angle := float32(180)
	root := ui.Box(c).Absolute().Left(0).Right(0).Height(props.Height).PassThrough()
	if edge == EdgeBottom {
		angle = 0
		root.Bottom(0)
	} else {
		root.Top(0)
	}
	root.Children(func() {
		band := func() ui.Element { return ui.Box(c).Absolute().Fill().PassThrough() }
		if props.Gradient {
			band().LinearGradient(ui.LinearGradient{From: props.Background, To: ui.Transparent, Angle: angle})
			return
		}
		if !props.Translucent || c.Preferences().ReduceTransparency {
			band().Background(props.Background)
			return
		}
		if props.TextBandOpacity > 0 {
			band().Material(glass.Blur{
				Radius: t.Glass.Bar.Blur,
				Mask:   &ui.LinearGradient{From: props.MaskTint, To: ui.Transparent, Angle: angle, Start: 2*t.Glass.Fade.TextBandExtent - 1, End: t.Glass.Fade.TextBandExtent},
			})
			band().LinearGradient(ui.LinearGradient{From: props.Background.Alpha(props.TextBandOpacity), To: ui.Transparent, Angle: angle, Start: t.Glass.Fade.TextBandExtent, End: 1})
			return
		}
		if props.Uniform {
			band().Material(glass.Blur{Radius: t.Glass.Bar.Blur})
			band().Background(props.Background.Alpha(t.Glass.Fade.TintMid))
			return
		}
		band().Material(glass.Blur{
			Radius: t.Glass.Fade.Blur2,
			Mask: &ui.LinearGradient{
				From: props.MaskTint, To: ui.Transparent, Angle: angle,
				Start: t.Glass.Fade.Mask2Solid, End: t.Glass.Fade.Mask2End,
			},
		})
		band().LinearGradient(ui.LinearGradient{Angle: angle, Stops: []ui.GradientStop{
			{Color: props.Background.Alpha(t.Glass.Fade.TintStart), At: 0},
			{Color: props.Background.Alpha(t.Glass.Fade.TintMid), At: t.Glass.Fade.TintMidStop},
			{Color: props.Background.Alpha(t.Glass.Fade.TintEnd), At: 1},
		}})
	})
	return root
}
