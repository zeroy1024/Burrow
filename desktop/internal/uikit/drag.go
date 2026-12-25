package uikit

import (
	"image/color"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type DragGhostProps struct {
	Key       any
	Rect      ui.Rect
	Radius    float32
	Animation ui.Animation
}

// DragGhost only draws an already positioned preview; it does not drive a gesture.
func DragGhost(c *ui.Context, props DragGhostProps) ui.Element {
	r := props.Rect
	return ui.Box(c).Key(props.Key).Absolute().Left(r.X).Top(r.Y).Size(r.W, r.H).
		Radius(props.Radius).PassThrough().Transition(ui.ElementTransition{Position: true, Animation: &props.Animation})
}

type DragMorphGhostProps struct {
	Key               any
	PaneRect, TabRect ui.Rect
	// StartRect seeds the first settling frame when a ghost mounts already settling.
	StartRect     ui.Rect
	Tab, Settling bool
	// Drop uses the drop spring for landing; false uses the cancel/return spring.
	Drop   bool
	Motion MotionMode
}

const (
	dragMorphShape   = "drag-morph-shape"
	dragMorphX       = "drag-morph-x"
	dragMorphY       = "drag-morph-y"
	dragMorphW       = "drag-morph-width"
	dragMorphH       = "drag-morph-height"
	dragMorphAlpha   = "drag-morph-tab"
	dragMorphLift    = "drag-morph-lift"
	dragMorphVisible = "visible"
)

// DragMorphGhost keeps pointer movement direct while the same content changes shape.
func DragMorphGhost(c *ui.Context, props DragMorphGhostProps, pane func(), tab func()) ui.Element {
	t := theme.Current()
	ghost := ui.Box(c).Key(props.Key).Absolute().Clip().PassThrough()
	target := float32(0)
	if props.Tab {
		target = 1
	}
	reduced := MotionReduced(c, props.Motion)
	// Seed the first frame of a fresh ghost at its initial shape so it lifts
	// cleanly instead of cross-morphing from the opposite shape.
	seeded := ui.Local(ghost, "drag-morph-seeded", func() bool { return false })
	snap := !*seeded || reduced
	var mix float32
	if snap {
		if !*seeded && props.Settling && props.StartRect.W > 0 && props.StartRect.H > 0 && !reduced {
			ghost.Jump(dragMorphX, props.StartRect.X)
			ghost.Jump(dragMorphY, props.StartRect.Y)
			ghost.Jump(dragMorphW, props.StartRect.W)
			ghost.Jump(dragMorphH, props.StartRect.H)
		}
		*seeded = true
		mix = ghost.Jump(dragMorphShape, target)
	} else {
		mix = ghost.AnimateTo(dragMorphShape, target, Anim(c, t.Motion.Duration.Lift, props.Motion))
	}
	lerp := func(from, to float32) float32 { return from + (to-from)*mix }
	rect := ui.Rect{
		X: lerp(props.PaneRect.X, props.TabRect.X),
		Y: lerp(props.PaneRect.Y, props.TabRect.Y),
		W: lerp(props.PaneRect.W, props.TabRect.W),
		H: lerp(props.PaneRect.H, props.TabRect.H),
	}
	spring := Spring(t.Motion.Spring.Smooth)
	if props.Drop || props.Tab {
		spring = Spring(t.Motion.Spring.Drop)
	}
	spring.Precision = 0.25
	animation := ui.Animation{Spring: spring}
	geometry := func(key string, value float32) float32 {
		if !props.Settling || reduced {
			return ghost.Jump(key, value)
		}
		return ghost.AnimateTo(key, value, animation)
	}
	ghost.Left(geometry(dragMorphX, rect.X)).Top(geometry(dragMorphY, rect.Y)).
		Size(geometry(dragMorphW, rect.W), geometry(dragMorphH, rect.H)).
		Radius(lerp(t.Radius.DropZone, t.Radius.Control))
	if !reduced {
		liftTarget := float32(1)
		if props.Settling {
			liftTarget = 0
		}
		lifted := ui.Local(ghost, "drag-morph-lift-seeded", func() bool { return false })
		if !*lifted {
			*lifted = true
			ghost.Jump(dragMorphLift, 0)
		}
		lift := ghost.AnimateTo(dragMorphLift, liftTarget, Anim(c, t.Motion.Duration.Lift, props.Motion))
		if scale := 1 + (t.Motion.Drag.StandardScale-1)*lift; scale != 1 {
			ghost.Scale(scale, scale)
		}
	}
	visible := target
	if !snap {
		visible = Visual(ghost, dragMorphAlpha, target, t.Motion.Duration.Lift)
	}
	return ghost.Children(func() {
		paneBox := ui.Box(c).Key("pane").Absolute().Left(0).Top(0).Size(props.PaneRect.W, props.PaneRect.H).
			Opacity(1 - visible).Clip().PassThrough()
		if !c.Instant() && 1-visible > 0 {
			paneBox.Cache()
		}
		paneBox.Children(pane)
		tabBox := ui.Box(c).Key("tab").Absolute().Left(0).Top(0).Right(0).Height(t.Size.Control).
			Opacity(visible).Clip().PassThrough()
		if !c.Instant() && visible > 0 && ghost.Settled(dragMorphShape) && ghost.Settled(dragMorphW) {
			tabBox.Cache()
		}
		tabBox.Children(tab)
	})
}

// DragMorphSettled waits for the shape, placement, lift, opacity, and content crossfade.
func DragMorphSettled(ghost ui.Element) bool {
	shape := ghost.Settled(dragMorphShape)
	position := ghost.Settled(dragMorphX) && ghost.Settled(dragMorphY)
	size := ghost.Settled(dragMorphW) && ghost.Settled(dragMorphH)
	lift := ghost.Settled(dragMorphLift)
	return shape && position && size && lift && ghost.Settled(dragMorphAlpha) && ghost.Settled(dragMorphVisible)
}

func StyleDragGhost(ghost ui.Element, visible float32, duration time.Duration) {
	ghost.Opacity(Visual(ghost, dragMorphVisible, visible, duration))
	SurfaceShadow(ghost, ui.Transparent, theme.Current().Shadow.Ghost)
}

// DragPaneContentSize excludes the same insets, header and gap used by the ghost.
func DragPaneContentSize(t *theme.Theme) (width, height float32) {
	return t.Size.DragPreviewWidth - 2*t.Space.MD, t.Size.DragPreviewHeight - 3*t.Space.SM - t.Size.Control
}

func DragPaneGhost(c *ui.Context, background color.NRGBA, surface *theme.Theme) ui.Element {

	ghost := ui.Column(c).Fill().Radius(surface.Radius.DropZone).Clip().PassThrough().
		Padding(surface.Space.SM, surface.Space.MD).Gap(surface.Space.SM)
	return SurfaceFill(ghost, Color(background))
}

func DragPaneHeader(c *ui.Context, surface *theme.Theme) ui.Element {
	return ui.Row(c).Height(surface.Size.Control).Shrink(0).Gap(surface.Space.SM).PassThrough()
}

func DragPaneTitle(c *ui.Context, title string, surface *theme.Theme) ui.Element {
	return ui.Text(c, title).FontSize(surface.Font.Size.Body).FontWeight(theme.Current().Font.Weight.Medium).
		TextColor(Color(surface.Color.Text.Primary)).SingleLine().Ellipsis("…").MinWidth(0).PassThrough()
}

func DragSkeleton(c *ui.Context, surface *theme.Theme) ui.Element {

	return ui.Column(c).FillWidth().Grow(1).Justify(ui.Center).Gap(surface.Space.SM).PassThrough().Children(func() {
		for _, width := range []float32{surface.Size.PreviewLineLong, surface.Size.PreviewLineMedium, surface.Size.PreviewLineLong, surface.Size.PreviewLineShort} {
			ui.Box(c).WidthPercent(width * 100).Height(surface.Size.PreviewLineHeight).Shrink(0).Radius(surface.Radius.Bar).Background(Color(surface.Color.Fill.Skeleton)).PassThrough()
		}
	})
}

const (
	DragPillMaxWidth float32 = theme.DragPillMaxWidth
	DragPillOffsetX  float32 = theme.SpaceLG
	DragPillOffsetY  float32 = theme.SpaceLG
	DropBorderAlpha  float32 = 0.72
)

// DragPillPosition places a floating drag pill below and to the right of
// anchor, flipping it to the opposite side when it would clip the window edge.
func DragPillPosition(c *ui.Context, anchor ui.Point, pillW, pillH float32) ui.Point {
	x := anchor.X + DragPillOffsetX
	y := anchor.Y + DragPillOffsetY
	winW, winH := c.Size()
	if winW > 0 && x+pillW+theme.SpaceSM > winW {
		x = max(theme.SpaceSM, anchor.X-pillW-theme.SpaceMD)
	}
	if winH > 0 && y+pillH+theme.SpaceSM > winH {
		y = max(theme.SpaceSM, anchor.Y-pillH-theme.SpaceMD)
	}
	return ui.Point{X: x, Y: y}
}

// DragPill builds a compact, pointer-adjacent translucent floating pill for
// sidebar drag previews so the target group and drop seam under the cursor
// stay unobstructed.
func DragPill(c *ui.Context, key any) ui.Element {
	t := theme.Current()
	pill := ui.Row(c).Key(key).Absolute().
		Height(t.Size.ControlLg).MaxWidth(DragPillMaxWidth).
		PaddingX(t.Space.SM).Gap(t.Space.SM).AlignItems(ui.Center).
		Radius(t.Radius.Lift).
		TextColor(Color(t.Color.Text.Primary)).
		PassThrough()
	return SurfaceBorder(pill, Color(t.Color.Surface.Raised), t.Size.Hairline, Color(t.Color.Border.Control))
}

type DragPillProps struct {
	Dragging  bool
	Animation ui.Animation
	Motion    MotionMode
}

func StyleDragPill(c *ui.Context, pill ui.Element, props DragPillProps) {
	t := theme.Current()
	targetAlpha := float32(0)
	targetScale := float32(0.94)
	targetShadow := float32(0)
	if props.Dragging {
		targetAlpha = 0.86
		if c.Preferences().ReduceTransparency || c.Preferences().HighContrast {
			targetAlpha = 0.98
		}
		targetScale = 1
		targetShadow = 1
	}
	reduced := MotionReduced(c, props.Motion)
	seeded := ui.Local(pill, "drag-pill-seeded", func() bool { return false })
	pose := ui.Pose{Scale: targetScale}
	poseAnim := props.Animation
	if !*seeded {
		*seeded = true
		if !reduced && !c.Instant() && props.Dragging {
			Visual(pill, "drag-pill-alpha", 0.35, t.Motion.Duration.InstantNonzero)
			pose = ui.Pose{Scale: 0.96}
			poseAnim = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
			c.AnimationFrame()
		}
	}
	alpha := Visual(pill, "drag-pill-alpha", targetAlpha, t.Motion.Duration.Lift)
	if reduced {
		alpha = targetAlpha
	}
	pill.Opacity(alpha)
	if reduced {
		pose.Scale = 1
	}
	pill.AnimatePose(pose, poseAnim)
	shadow := Visual(pill, "drag-pill-shadow", targetShadow, t.Motion.Duration.Lift)
	if reduced {
		shadow = targetShadow
	}
	SurfaceBorderShadow(pill, Color(t.Color.Surface.Raised), t.Size.Hairline, Color(t.Color.Border.Control), t.Shadow.Float, shadow)
}

func DragPillLabel(c *ui.Context, title string) ui.Element {
	t := theme.Current()
	return ui.Text(c, title).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Medium).
		TextColor(Color(t.Color.Text.Primary)).SingleLine().Ellipsis("…").
		MinWidth(0).Shrink(1).PassThrough()
}

func DragPillGroupLabel(c *ui.Context, title string, count int, icon *ui.SVG) {
	t := theme.Current()
	ui.Icon(c, icon).Size(t.Size.IconSm, t.Size.IconSm).TextColor(Color(t.Color.Text.Secondary)).Shrink(0).PassThrough()
	DragPillLabel(c, title)
	ui.Text(c, locales.Named("dragGroupHostCount", "count", count)).
		FontSize(t.Font.Size.Caption).TextColor(Color(t.Color.Text.Quaternary)).
		SingleLine().Shrink(0).PassThrough()
}

func DragPillFileLabel(c *ui.Context, kind FileKind, name string, count int) {
	t := theme.Current()
	icon, ink := fileIconAppearance(kind, name)
	ui.Icon(c, icon).Size(t.Size.IconSm, t.Size.IconSm).TextColor(ink).Shrink(0).PassThrough()
	DragPillLabel(c, name)
	if count > 1 {
		Count(c, count-1, CountProps{Style: CountInline}).TextColor(Color(t.Color.Text.Quaternary)).Shrink(0)
	}
}

func CatalogPlaceholder(c *ui.Context, key any, height float32, transition ui.ElementTransition) ui.Element {
	return ui.Box(c).Key(key).FillWidth().Height(height).Shrink(0).
		Radius(theme.Current().Radius.DropZone).Transition(transition)
}

// StyleCatalogPlaceholder paints a solid-height dashed drop slot inset to match
// sibling row content edges so nesting depth and alignment read clearly.
func StyleCatalogPlaceholder(row ui.Element, active bool, animation ui.Animation) {
	t := theme.Current()
	fillTarget := Color(t.Color.Fill.Placeholder)
	strokeTarget := Color(t.Color.Border.Control)
	if active {
		fillTarget = Color(t.Color.Accent.Tint06)
		strokeTarget = Color(t.Color.Accent.Indicator).Alpha(DropBorderAlpha)
	}
	fill := row.AnimateColor("placeholder-bg", fillTarget, animation)
	stroke := row.AnimateColor("placeholder-stroke", strokeTarget, animation)
	row.Draw(func(p *ui.Painter, r ui.Rect) {
		const insetX float32 = theme.SpaceSM
		box := r
		if box.W > 2*insetX {
			box.X += insetX
			box.W -= 2 * insetX
		}
		FillRounded(p, box, fill, t.Radius.DropZone)
		p.StrokeDashed(box, stroke, t.Radius.DropZone, 1.25)
	})
}

func StylePanePlaceholder(pane ui.Element) {
	pane.Draw(func(p *ui.Painter, r ui.Rect) {
		t := theme.Current()
		FillRounded(p, r, Color(t.Color.Fill.Placeholder), t.Radius.Pane)
		layer := t.Shadow.Placeholder[0]
		p.StrokeDashed(r, Color(layer.Color), t.Radius.Pane, layer.Spread)
	})
}

type DropIndicatorProps struct {
	Background, Border  ui.Color
	Radius, BorderWidth float32
}

// DrawDropIndicator paints a dashed drop target rectangle so all drop zones
// share the same visual language across sidebars, workspaces, tabs, and files.
func DrawDropIndicator(p *ui.Painter, rect ui.Rect, props DropIndicatorProps) {
	FillRounded(p, rect, props.Background, props.Radius)
	if props.BorderWidth > 0 {
		p.StrokeDashed(rect, props.Border, props.Radius, props.BorderWidth)
	}
}

// DrawTabDropSlot paints a dashed insertion slot inside the session tab strip.
func DrawTabDropSlot(p *ui.Painter, rect ui.Rect) {
	if rect.W <= 2 || rect.H <= 2 {
		return
	}
	t := theme.Current()
	box := ui.Rect{X: rect.X + 1, Y: rect.Y + 1, W: rect.W - 2, H: rect.H - 2}
	DrawDropIndicator(p, box, DropIndicatorProps{
		Background:  Color(t.Color.Accent.Tint06),
		Border:      Color(t.Color.Accent.Indicator).Alpha(DropBorderAlpha),
		Radius:      t.Radius.Control,
		BorderWidth: 1.25,
	})
}

// DrawDropExpandBar paints the 2px auto-open progress bar along the bottom edge
// of a hovered drop container (such as a folder row) waiting on AutoExpand.
func DrawDropExpandBar(p *ui.Painter, rect ui.Rect, started time.Time, reduced bool) {
	t := theme.Current()
	h := t.Size.ProgressThin
	bar := ui.Rect{X: rect.X + t.Space.XS, Y: rect.Y + rect.H - h, W: max(0, rect.W-2*t.Space.XS), H: h}
	if bar.W <= 0 {
		return
	}
	p.Fill(bar, Color(t.Color.Accent.Tint15), h/2)
	progress := float32(1)
	if !reduced {
		progress = min(1, max(0, float32(p.Now().Sub(started))/float32(t.Motion.Duration.AutoExpand)))
		if progress < 1 {
			p.AnimationFrame()
		}
	}
	fill := bar
	fill.W *= progress
	if fill.W > 0 {
		p.Fill(fill, Color(t.Color.Accent.Indicator), h/2)
	}
}

type DockPreviewProps struct {
	Target  *ui.Rect
	Visible bool
	Motion  MotionMode
}

type dockPreviewState struct {
	rect  ui.Rect
	shown bool
}

// DockPreview smoothly glides and fades the split/swap drop target indicator.
func DockPreview(c *ui.Context, props DockPreviewProps) ui.Element {
	t := theme.Current()
	box := ui.Box(c).Key("dock-preview").Absolute().PassThrough()
	state := ui.Local(box, "dock-preview-state", func() dockPreviewState { return dockPreviewState{} })
	active := props.Visible && props.Target != nil && props.Target.W > 0 && props.Target.H > 0
	fresh := active && !state.shown
	if active {
		state.rect = *props.Target
	}
	reduced := MotionReduced(c, props.Motion)
	spring := Spring(t.Motion.Spring.Displace)
	spring.Precision = 0.25
	anim := ui.Animation{Spring: spring}
	move := func(key string, value float32) float32 {
		if fresh || reduced {
			return box.Jump(key, value)
		}
		return box.AnimateTo(key, value, anim)
	}
	targetAlpha := float32(0)
	if active {
		targetAlpha = 1
	}
	alpha := Visual(box, "dock-preview-alpha", targetAlpha, t.Motion.Duration.Focus)
	if alpha <= 0 {
		state.shown = false
		return box.Hidden(true)
	}
	state.shown = true
	x := move("dock-x", state.rect.X)
	y := move("dock-y", state.rect.Y)
	w := move("dock-w", state.rect.W)
	h := move("dock-h", state.rect.H)
	bg := Color(t.Color.Accent.Tint035)
	border := Color(t.Color.Accent.Indicator).Alpha(DropBorderAlpha)
	bg.A = uint8(float32(bg.A) * alpha)
	border.A = uint8(float32(border.A) * alpha)
	return box.Left(x).Top(y).Size(max(1, w), max(1, h)).Draw(func(p *ui.Painter, r ui.Rect) {
		DrawDropIndicator(p, r, DropIndicatorProps{
			Background:  bg,
			Border:      border,
			Radius:      t.Radius.DropZone,
			BorderWidth: t.Size.FocusRing,
		})
	})
}

func DropHint(c *ui.Context, label string, bottom float32) ui.Element {
	t := theme.Current()
	return ui.Row(c).Absolute().Bottom(bottom).Left(t.Space.MD).Right(t.Space.MD).Center().PassThrough().Children(func() {
		ui.Text(c, label).Padding(t.Space.XS, t.Space.MD).Radius(t.Radius.Pill).Background(Color(t.Color.Accent.Subtle)).
			TextColor(Color(t.Color.Text.AccentStrong)).FontSize(t.Font.Size.Footnote).PassThrough()
	})
}
