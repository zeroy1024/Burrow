package uikit

import (
	"image/color"
	"time"

	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// SiderListInset is the uniform inset kept around sidebar list rows so their
// corners stay concentric with the enclosing CardSidebar.
const SiderListInset = theme.SpaceXS

type SiderProps struct {
	Label, AddLabel, Footer string
	AddIcon, FooterIcon     *ui.SVG
	AddMenu                 []MenuEntry
	Query                   *string
	Search                  SearchProps
	Motion                  MotionMode
}

type SiderResult struct {
	Root, AddButton, SearchInput ui.Element
	Add                          bool
}

// SidebarShown returns the visible fraction of a collapsible workspace sidebar.
func SidebarShown(owner ui.Element, key any, collapsed bool, reduceMotion string) float32 {
	target := float32(1)
	if collapsed {
		target = 0
	}
	spring := Spring(theme.Current().Motion.Spring.Smooth)
	spring.Precision = 0.002
	return owner.AnimateTo(key, target, Position(ui.Animation{Spring: spring}, reduceMotion))
}

// Keep the list at its full width while the parent card slides closed.
func (s SiderResult) Slide(width, shown float32) {
	s.Root.Width(width).Left(width * (shown - 1))
	if shown > 0 && shown < 1 {
		s.Root.Cache()
	}
}

func Sider(c *ui.Context, title string, props SiderProps, body func()) SiderResult {
	label := props.Label
	if label == "" {
		label = title
	}
	root := ui.Column(c).Width(theme.Current().Size.Sider).FillHeight().Role(ui.RoleGroup).Label(label)
	query := props.Query
	if query == nil {
		query = ui.Local(root, "uikit.sider.query", func() string { return "" })
	}
	result := SiderResult{Root: root}
	root.Children(func() {
		icon := props.AddIcon
		if icon == nil {
			icon = IconSVG(IconPlus)
		}
		addLabel := props.AddLabel
		if addLabel == "" {
			addLabel = locales.T("commonAdd")
		}
		header := SiderHeader(c, SiderHeaderProps{Title: title, AddLabel: addLabel, AddIcon: icon})
		result.AddButton, result.Add = header.Add, header.Add.Clicked()
		if len(props.AddMenu) != 0 {
			MenuOn(c, header.Add, props.AddMenu, props.Motion)
		}
		search := props.Search
		if search.Label == "" {
			search.Label = locales.Named("siderSearchLabel", "title", title)
		}
		if search.Placeholder == "" {
			search.Placeholder = search.Label
		}
		search.Variant = SearchSunken
		if search.Icon == nil {
			search.Icon = IconSVG(IconSearch)
		}
		result.SearchInput = SearchField(c.Key("host-search"), query, search).Input
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Role(ui.RoleList).Label(title).Children(body)
		if props.Footer != "" {
			footerIcon := props.FooterIcon
			if footerIcon == nil {
				footerIcon = IconSVG(IconServer)
			}
			SiderFooter(c, footerIcon, props.Footer)
		}
	})
	return result
}

type SiderHeaderProps struct {
	Title, AddLabel string
	AddIcon         *ui.SVG
	HideAdd         bool
}

type SiderHeaderParts struct {
	Root, Add ui.Element
}

func SiderHeader(c *ui.Context, props SiderHeaderProps) SiderHeaderParts {
	t := theme.Current()

	var parts SiderHeaderParts
	header := PaneHeader(c, HeaderProps{Density: DensityTitle, Title: props.Title, Center: func() {
		if !props.HideAdd {
			btnProps := IconButtonProps{Label: props.AddLabel, Variant: IconFilled, Size: SizeMd}
			parts.Add = IconButton(c, props.AddIcon, btnProps).
				Size(t.Size.Control, t.Size.Control)
		}
	}})
	parts.Root = header.Root.Height(t.Size.PanelHeader).
		Padding(t.Space.SM, t.Space.SM, t.Space.SM, t.Space.LG).Gap(0)
	return parts
}

func SiderFooter(c *ui.Context, icon *ui.SVG, text string) ui.Element {
	t := theme.Current()

	return ui.Row(c).Shrink(0).Gap(t.Space.SM).Padding(t.Space.SM, t.Space.LG).
		BorderWidth(t.Size.Hairline, 0, 0, 0).BorderColor(Color(t.Color.Border.Subtle)).TextColor(Color(t.Color.Text.Secondary)).Children(func() {
		Icon(c, icon, IconProps{Size: SizeSm, Tone: ToneSecondary}).PassThrough()
		Text(c, text, TextProps{Style: TextSmall, Tone: ToneSecondary}).PassThrough()
	})
}

type SiderGroupProps struct {
	Trailing          func() // Optional replacement for the count.
	Key               any
	Title             string
	Count             int
	Open              *bool
	Body              func()
	Chevron           *ui.SVG
	Motion            MotionMode
	ArrowAnimation    *ui.Animation
	DeferPresentation bool
}

type SiderGroupPresentation struct {
	Highlighted, DisableToggle, CountDown bool
}

type SiderGroupResult struct {
	Root    ui.Element
	Toggled bool
	Dropped any
	Over    bool
	props   SiderGroupProps
}

func SiderGroup(c *ui.Context, props SiderGroupProps) SiderGroupResult {
	p := theme.Current()
	result := SiderGroupResult{props: props, Root: ui.ButtonBase(c).Key(props.Key).Height(p.Size.GroupRow).
		Shrink(0).FillWidth().Padding(0, p.Space.MD).Gap(p.Space.XS).Radius(theme.InsetRadius(p.Radius.Card, SiderListInset)).
		Label(props.Title).Expanded(*props.Open).TextColor(Color(p.Color.Text.Secondary))}
	if !props.DeferPresentation {
		result.Present(c, SiderGroupPresentation{})
	}
	return result
}

// Present is also used after the application's custom gesture controller has
// updated the original source node, without nesting it in a new group parent.
func (result *SiderGroupResult) Present(c *ui.Context, view SiderGroupPresentation) {
	props := result.props
	if !props.DeferPresentation {
		_, result.Over = ui.DragOver[any](result.Root)
		if value, dropped := ui.Drop[any](result.Root); dropped {
			result.Dropped = value
		}
	}
	view.Highlighted = view.Highlighted || result.Over
	if !view.DisableToggle && result.Root.Clicked() {
		*props.Open = !*props.Open
		result.Toggled = true
	}
	result.Root.Expanded(*props.Open)
	StyleSiderGroup(result.Root, view.Highlighted)
	if result.Root.FocusVisible() {
		t := theme.Current()
		FocusOutline(result.Root, theme.InsetRadius(t.Radius.Card, SiderListInset), t)
	}
	arrow := props.Chevron
	if arrow == nil {
		arrow = IconSVG(IconChevronDown)
	}
	animation := Anim(c, theme.Current().Motion.Duration.Focus, props.Motion)
	if props.ArrowAnimation != nil {
		animation = *props.ArrowAnimation
	}
	result.Root.Children(func() {
		SiderGroupContents(c, SiderGroupContentProps{Trailing: props.Trailing, Title: props.Title, Expanded: *props.Open,
			Highlighted: view.Highlighted, Count: props.Count, CountDown: view.CountDown,
			Chevron: arrow, ArrowAnimation: animation, Motion: props.Motion})
	})
	if *props.Open && props.Body != nil {
		props.Body()
	}
}

func StyleSiderGroup(header ui.Element, highlighted bool) {
	p := theme.Current()
	background := ui.Transparent
	ringTarget := float32(0)
	if highlighted {
		background = Color(p.Color.Accent.Tint10)
		ringTarget = 1
	}
	SurfaceFill(header, header.AnimateColor("header-bg", background, Tween(p.Motion.Duration.Focus)))
	if ring := Visual(header, "header-stroke", ringTarget, p.Motion.Duration.Focus); ring > 0 {
		ShadowOpacity(header, p.Shadow.PlaceholderAccent, ring)
	}
}

type SiderGroupContentProps struct {
	Trailing              func()
	Title                 string
	Expanded, Highlighted bool
	Count                 int
	CountDown             bool
	Chevron               *ui.SVG
	ArrowAnimation        ui.Animation
	Motion                MotionMode
}

func SiderGroupContents(c *ui.Context, props SiderGroupContentProps) {
	t := theme.Current()

	text, chevron := Color(t.Color.Text.Secondary), Color(t.Color.Text.Secondary)
	if props.Highlighted {
		text, chevron = Color(t.Color.Text.AccentStrong), Color(t.Color.Accent.Indicator)
	}
	rotation := float32(-90)
	if props.Expanded {
		rotation = 0
	}
	animation := Tween(t.Motion.Duration.Focus)
	arrow := ui.Icon(c, props.Chevron).Key("chevron").Size(t.Font.Size.Caption, t.Font.Size.Caption)
	arrow.TextColor(arrow.AnimateColor("color", chevron, animation)).AnimatePose(ui.Pose{Rotate: rotation}, props.ArrowAnimation)
	label := ui.Text(c, props.Title).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Medium)
	label.TextColor(label.AnimateColor("color", text, animation))
	if props.Trailing != nil {
		label.MinWidth(0).Grow(1).SingleLine().Ellipsis("…")
		props.Trailing()
		return
	}
	ui.Spacer(c)
	countAnimation := ui.Animation{Spring: Spring(t.Motion.Spring.Content)}
	if MotionReduced(c, props.Motion) {
		countAnimation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	}
	countInk := t.Color.Text.Quaternary
	if props.Highlighted {
		countInk = t.Color.Accent.Indicator
	}
	Count(c, props.Count, CountProps{Style: CountQuiet}).Key("count").TextColor(Color(countInk)).
		ContentTransition(ui.ContentTransition{Numeric: true, Down: props.CountDown, Animation: &countAnimation})
}

func SiderGroupExpand(c *ui.Context, started time.Time, reduced bool) {
	p := theme.Current()
	ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(p.Size.ProgressThin).
		PassThrough().Draw(func(painter *ui.Painter, rect ui.Rect) {
		DrawDropExpandBar(painter, rect, started, reduced)
	})
}

type SiderRowProps struct {
	Key                    any
	Logo                   func()
	Title, Subtitle        string
	DragValue              any
	Menu                   []MenuEntry
	MoreLabel, Description string
	Compact                bool // Compact catalog label and action button.
	DeferPresentation      bool
	Motion                 MotionMode
}

type SiderRowPresentation struct {
	InteractionDisabled bool
	Flashing, Seeding   bool
	Animation           *ui.Animation
}

type SiderRowResult struct {
	Root, More ui.Element
	Open, Menu bool
	Dropped    any
	Over       bool
	Seeded     bool
	props      SiderRowProps
}

// SiderRowBase shares geometry between hosts with transient focus and gateways
// with persistent selection. Each list owns its own input and selection state.
func SiderRowBase(c *ui.Context, key any) ui.Element {
	t := theme.Current()
	return ui.ButtonBase(c).Key(key).Height(t.Size.CatalogRowHeight).Shrink(0).FillWidth().
		PaddingX(t.Space.MD).Gap(t.Space.SM).Radius(theme.InsetRadius(t.Radius.Card, SiderListInset)).
		Role(ui.RoleListItem).TextColor(Color(t.Color.Text.Primary))
}

// SiderRow uses native focus for its transient active background, independently
// of open sessions. The caller does not provide selection or connection state.
func SiderRow(c *ui.Context, props SiderRowProps) SiderRowResult {
	rowLabel := props.Title
	if props.Subtitle != "" {
		rowLabel = locales.Named("uikitLabelWithDetail", "label", props.Title, "detail", props.Subtitle)
	}
	result := SiderRowResult{props: props, Root: SiderRowBase(c, props.Key).
		Label(rowLabel).Description(props.Subtitle)}
	if !props.DeferPresentation {
		result.Present(c, SiderRowPresentation{})
	}
	return result
}

func (result *SiderRowResult) SetMenu(entries []MenuEntry) {
	result.props.Menu = entries
}

func (result *SiderRowResult) Present(c *ui.Context, view SiderRowPresentation) {
	t := theme.Current()

	props, row := result.props, result.Root
	nativeLift := false
	if !props.DeferPresentation {
		if props.DragValue != nil {
			row.Drag(props.DragValue).Cursor(ui.CursorDefault)
			if row.Dragging() {
				nativeLift = true
				row.Cursor(ui.CursorGrabbing).Opacity(t.Opacity.DragSource)
			}
		}
		_, result.Over = ui.DragOver[any](row)
		if value, dropped := ui.Drop[any](row); dropped {
			result.Dropped = value
		}
	}
	if !props.DeferPresentation && props.DragValue != nil {
		pose := ui.Pose{Scale: 1}
		shadow := float32(0)
		if nativeLift {
			shadow = 1
			if !MotionReduced(c, props.Motion) {
				pose.Scale, pose.Rotate = t.Motion.Drag.StandardScale, t.Motion.Drag.StandardRotation
			}
		}
		row.AnimatePose(pose, Anim(c, t.Motion.Duration.Lift, props.Motion))
		ShadowOpacity(row, t.Shadow.Lift, Visual(row, "uikit.sider-row.lift", shadow, t.Motion.Duration.Lift))
	}
	background := ui.Transparent
	if !view.InteractionDisabled {
		if row.Focused() {
			background = Color(t.Color.State.SelectedAccent)
		} else if row.Hovered() {
			background = Color(t.Color.State.RowHover)
		}
	}
	key := "row-bg"
	animation := Tween(t.Motion.Duration.Focus)
	if view.Animation != nil {
		animation = *view.Animation
	}
	if result.Over {
		background = Color(t.Color.Accent.Tint035)
	}
	if view.Flashing {
		key, background = "landing-bg", ui.Transparent
		if view.Seeding {
			background = Color(t.Color.Accent.Tint10)
		}
	}
	shown := row.AnimateColor(key, background, animation)
	SurfaceFill(row, shown)
	if view.Flashing {
		ShadowOpacity(row, t.Shadow.Flash, float32(shown.A)/float32(t.Color.Accent.Tint10.A))
	}
	if row.FocusVisible() && !view.InteractionDisabled {
		FocusOutline(row, theme.InsetRadius(t.Radius.Card, SiderListInset), t)
	}
	result.Seeded = shown == background
	if !view.InteractionDisabled {
		result.Open = row.DoubleClicked() || row.Focused() && row.Shortcut(0, ui.KeyEnter)
	}
	row.Children(func() {
		if props.Logo != nil {
			props.Logo()
		}
		if props.Compact {
			CompactSiderRowLabel(c, props.Title, props.Subtitle)
		} else {
			SiderRowLabel(c, props.Title, props.Subtitle)
		}
		label := props.MoreLabel
		if label == "" {
			label = locales.T("messageMoreActionsFor") + props.Title
		}
		result.More = SiderMore(c, row, SiderMoreProps{Label: label, Description: props.Description,
			Icon: IconSVG(IconMore), Disabled: view.InteractionDisabled, Compact: props.Compact, RowBackground: shown})
		// Even when dragging has removed the menu entries, the disabled trigger
		// must pass through RowMenuOn once to clear a previously open popover.
		if len(props.Menu) != 0 || view.InteractionDisabled {
			result.Menu = RowMenuOn(c, row, result.More, props.Menu, props.Motion)
		}
	})
}

func SiderRowLabel(c *ui.Context, title, subtitle string) {
	HostLabel(c, title, subtitle, HostLabelProps{Stacked: true, Profile: HostLabelCatalog}).Basis(0).Grow(1).MinWidth(0)
}

func CompactSiderRowLabel(c *ui.Context, title, subtitle string) {
	HostLabel(c, title, subtitle, HostLabelProps{Stacked: true, Profile: HostLabelCompactCatalog}).Basis(0).Grow(1).MinWidth(0)
}

type SiderMoreProps struct {
	RowBackground      ui.Color
	Compact            bool
	Label, Description string
	Icon               *ui.SVG
	Disabled           bool
}

func SiderMore(c *ui.Context, row ui.Element, props SiderMoreProps) ui.Element {
	t := theme.Current()

	surface := *t
	size := SizeSm
	if props.Compact {
		size = SizeXs
		// The row mask already provides contrast behind the floating icon.
		surface.Color.State.Hover = color.NRGBA{}
		surface.Color.State.Pressed = color.NRGBA{}
	} else {
		surface.Color.State.Hover = t.Color.Surface.ControlStrong
	}
	action := IconButton(c, props.Icon, IconButtonProps{Key: "host-actions", Label: props.Label,
		Size: size, Variant: IconPlain, Disabled: props.Disabled, Surface: &surface}).Description(props.Description)
	target := float32(0)
	if !props.Disabled && (siderActionHovered(row, props.Compact) || action.Hovered() || action.FocusVisible() || MenuOpen(action)) {
		target = 1
	}
	opacity := Visual(action, "more", target, t.Motion.Duration.Focus)
	if props.Compact {
		action.Absolute().Right(t.Space.MD).TopPercent(50).TranslatePercent(0, -50).ZIndex(1)
		if props.Disabled {
			opacity = 0
		}
		if opacity > 0 {
			bg := props.RowBackground
			tint := theme.Composite(color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: bg.A}, t.Color.Surface.Card)
			siderActionMask(c, Color(tint), opacity)
		}
	}
	return action.Opacity(opacity)
}

func siderActionWidth() float32 {
	t := theme.Current()
	return t.Size.ControlXs + t.Space.MD + t.Size.IconSm
}

func siderActionHovered(row ui.Element, compact bool) bool {
	if !compact {
		return row.Hovered() || row.FocusVisible()
	}
	// Reveal within the mask without extending the button's click or drag hit area.
	x, _, over := row.PointerPosition()
	return over && row.Hovered() && x >= row.Bounds().W-siderActionWidth()
}

// Fade the row into the action area without taking space from either label.
// Pass pointer events through the mask so the row remains draggable.
func siderActionMask(c *ui.Context, tint ui.Color, opacity float32) {
	t := theme.Current()
	width := siderActionWidth()
	fade := t.Size.IconSm / width
	band := func() ui.Element {
		return ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Width(width).
			Radius(0, t.Radius.Control, t.Radius.Control, 0).PassThrough()
	}
	if !c.Preferences().ReduceTransparency && !c.Preferences().HighContrast {
		band().Material(glass.Blur{Radius: t.Glass.PaneActionBlur, Mask: &ui.LinearGradient{
			Angle: 90, From: ui.Transparent, To: tint.Alpha(opacity), End: fade,
		}})
		opacity *= t.Glass.Fade.TintMid
	}
	band().LinearGradient(ui.LinearGradient{Angle: 90, From: tint.Alpha(0), To: tint.Alpha(opacity), End: fade})
}
