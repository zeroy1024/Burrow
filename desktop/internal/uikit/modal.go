package uikit

import (
	"time"

	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// modalBackdropShader composites a lightly blurred window backdrop with a
// subtle scrim. In transparent chrome regions (macOS vibrancy / Windows Mica),
// uncovered alpha (1 - b.a) is filled with WindowBg so SrcOver replaces sharp
// unblurred icons and tabs underneath instead of ghosting them.
var (
	modalBackdropShader = shader.MustCompile(`package main

var WindowBg vec4
var Scrim vec4

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	rgb := clamp(b.rgb+WindowBg.rgb*(1.0-b.a), 0.0, 1.0)
	outRGB := mix(rgb, Scrim.rgb, Scrim.a)
	return vec4(outRGB, 1.0)
}
`)
	modalBackdropWindowBg = modalBackdropShader.Uniform("WindowBg")
	modalBackdropScrim    = modalBackdropShader.Uniform("Scrim")
)

type modalBackdropMaterial struct {
	radius   float32
	windowBg ui.Color
	scrim    ui.Color
	fallback ui.Color
	values   *shader.Values
}

func (m modalBackdropMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	m.paint(p, box, radii, p.Accelerated())
}

func (m modalBackdropMaterial) paint(p *ui.Painter, box ui.Rect, radii [4]float32, accelerated bool) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if m.radius > 0 && accelerated && !p.Preferences().ReduceTransparency {
		values := m.values
		if values == nil {
			values = modalBackdropShader.NewValues()
		}
		values.Color(modalBackdropWindowBg, m.windowBg).Color(modalBackdropScrim, m.scrim)
		modalBackdropShader.Draw(p, box, shader.Options{Radius: radii[0], BackdropBlur: m.radius, Values: values})
		return
	}
	p.FillRadii(box, radii, m.fallback)
}

type ModalProps struct {
	Label, Title, Subtitle string
	Icon                   *ui.SVG
	IconColor              ui.Color
	Disabled, Dirty        bool
	Width                  float32
	// DismissDisabled blocks closing while keeping the content interactive.
	DismissDisabled bool
	// Centered starts a standard form in the center and lets it grow downward.
	Centered bool
	// Compact keeps a centered confirmation/input layout. Width is its content
	// width, matching the GroupDialogWidth and HostDialogWidth tokens.
	Compact        bool
	Motion         MotionMode
	Controller     *ModalController
	CloseKey       any
	CloseLabel     string
	Header, Footer func(ModalParts)
}

type ModalBounds struct {
	Top, MaxWidth, MaxHeight float32
}

type modalState struct {
	initialHeight                                               float32
	Requested, CloseRequested, Confirm, Discard, Closing, Dirty bool
	EnterStarted, EnterCacheUntil, CloseStarted                 time.Time
}

type modalLayerKey struct {
	owner uint64
	part  string
}

// ModalController requests an exit after a successful asynchronous operation.
// Call Close on the UI thread and keep the modal mounted until Dismissed.
type ModalController struct{ requested bool }

func (controller *ModalController) Close() { controller.requested = true }

type ModalParts struct {
	Panel, Backdrop ui.Element
	Bounds          ModalBounds
	state           *modalState
	context         *ui.Context
}

func (parts ModalParts) SetDirty(dirty bool) { parts.state.Dirty = dirty }

func (parts ModalParts) RequestDismiss() {
	parts.state.Requested = true
	parts.context.Invalidate()
}

// Close exits a completed dialog without asking to discard its saved fields.
func (parts ModalParts) Close() {
	parts.state.CloseRequested = true
	parts.context.Invalidate()
}

type ModalResult struct {
	Panel, Backdrop                    ui.Element
	Dismissed, Submit, DismissCanceled bool
	Closing                            bool
	Close                              func()
}

func modalBackground(c *ui.Context) *ui.Color {
	return ui.Local(c.Root(), "uikit.modal.background", func() ui.Color { return ui.Transparent })
}

// Modal owns confirmation, animation and removal for every dismissal path.
func Modal(c *ui.Context, open *bool, props ModalProps, body func(ModalParts)) ModalResult {
	result := ModalResult{}
	if !*open {
		return result
	}
	t := theme.Current()
	// Keep the controller outside DialogBase so a completed exit never mounts
	// a final backdrop. The anchor has no layout or painted content.
	anchor := ui.Box(c).Absolute().Size(0, 0).PassThrough().Role(ui.RoleNone)
	// A replacement draft can occupy the same slot before the old exit ends.
	if props.Controller != nil {
		anchor.Key(props.Controller)
	}
	state := ui.Local(anchor, "uikit.modal.state", func() modalState { return modalState{} })
	state.Dirty = props.Dirty
	if props.Controller != nil && props.Controller.requested {
		props.Controller.requested = false
		state.CloseRequested = true
	}
	if state.CloseRequested && !state.Closing {
		state.CloseRequested = false
		state.Closing, state.CloseStarted = true, c.Now()
	}
	if state.Closing {
		remaining := t.Motion.Duration.Exit - c.Now().Sub(state.CloseStarted)
		if remaining <= 0 {
			*state = modalState{}
			*open, result.Dismissed = false, true
			return result
		}
		c.After(remaining)
	}
	requestClose := func() {
		state.CloseRequested = true
		c.Invalidate()
	}
	result.Close = requestClose
	width, height := c.Size()
	top := max(t.Size.ModalTopMin, height*t.Size.ModalTopRatio)
	if props.Centered {
		top = t.Space.XXL
	}
	bounds := ModalBounds{Top: top, MaxWidth: max(0, width-2*t.Space.XXL), MaxHeight: max(0, height-top-t.Space.XXL)}
	panelWidth := props.Width
	if panelWidth == 0 {
		panelWidth = t.Size.Modal
	}
	if props.Compact {
		bounds = ModalBounds{Top: t.Space.XL, MaxWidth: max(0, width-2*t.Space.XL), MaxHeight: max(0, height-2*t.Space.XL)}
		if props.Width == 0 {
			panelWidth = t.Size.GroupDialogWidth
		}
		panelWidth += 2 * t.Space.XL
	}
	label := props.Title
	if props.Label != "" {
		label = props.Label
	}
	reduced := MotionReduced(c, props.Motion)
	scale, y := float32(1), float32(0)
	if state.EnterStarted.IsZero() {
		state.EnterStarted = c.Now()
		if !reduced {
			cacheDuration := max(t.Motion.Duration.Focus, Spring(t.Motion.Spring.Smooth).SettleTime())
			state.EnterCacheUntil = state.EnterStarted.Add(cacheDuration)
		}
	}
	backdropAnimation := Tween(t.Motion.Duration.Focus)
	// Sample the middle of the first frame, so the form and its shadow
	// are already visible when the cached panel is first composited.
	if c.Now().Equal(state.EnterStarted) && !c.Instant() {
		firstSample := float32(t.Motion.Duration.FrameInterval/2) / float32(backdropAnimation.Duration)
		anchor.Jump("opacity", backdropAnimation.Ease(firstSample))
		if !reduced {
			scale, y = t.Opacity.ModalEnterScale, 6
		}
	}
	opacityTarget := float32(1)
	panelAnimation := ui.Animation{Spring: Spring(t.Motion.Spring.Smooth)}
	if reduced {
		panelAnimation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
	}
	if state.Closing {
		opacityTarget = 0
		backdropAnimation = ui.Animation{Duration: t.Motion.Duration.Exit, Ease: Easing(t.Motion.Easing.In)}
		if !reduced {
			scale, y = t.Opacity.ModalExitScale, 4
			panelAnimation = backdropAnimation
		}
	}
	backdropAnimation.NonMotion = true
	opacity := anchor.AnimateTo("opacity", opacityTarget, backdropAnimation)
	scrim := t.Color.Scrim
	glassScrim := t.Color.Glass.ModalScrim
	if props.Compact {
		scrim = t.Color.Overlay.Backdrop
		glassScrim = t.Color.Glass.DialogScrim
	}
	blurredBackdrop := BackdropTranslucent(c) && t.Glass.ModalBlur > 0
	dialogOpen := true
	anchor.Children(func() {
		// Keep the backdrop in a childless overlay so backdrop blur does not
		// disable group-opacity fading on the dialog panel.
		ui.Overlay(c.Key(modalLayerKey{owner: anchor.ID(), part: "scrim"}), func() {
			scrimLayer := ui.Box(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).
				PassThrough().Role(ui.RoleNone)
			if blurredBackdrop {
				values := ui.Local(scrimLayer, "uikit.modal.backdrop-values", func() *shader.Values {
					return modalBackdropShader.NewValues()
				})
				scrimLayer.Material(modalBackdropMaterial{
					radius:   t.Glass.ModalBlur,
					windowBg: Color(t.Color.Bg.Window),
					scrim:    Color(glassScrim),
					fallback: Color(scrim),
					values:   *values,
				})
			} else {
				scrimLayer.Background(Color(scrim))
			}
			scrimLayer.Opacity(opacity)
		})
		ui.DialogBase(c.Key(modalLayerKey{owner: anchor.ID(), part: "dialog"}), &dialogOpen, func(backdrop, panel ui.Element) {
			dismissDisabled := props.Disabled || props.DismissDisabled || state.Closing
			result.Panel, result.Backdrop = panel, backdrop
			backdrop.Column().AlignItems(ui.Center)
			if h := panel.LayoutBounds().H; props.Centered && !props.Compact && h > 0 {
				// Follow the section's animated height only when the bottom edge
				// runs out of room. Never constrain measurement to the old gap.
				if state.initialHeight == 0 {
					state.initialHeight = h
				}
				origin := (height - state.initialHeight) / 2
				top = max(bounds.Top, min(origin, height-t.Space.XXL-h))
				backdrop.Justify(ui.Start).Padding(top, 0, 0, 0)
				panel.Shrink(0)
			} else if props.Centered || props.Compact {
				backdrop.Justify(ui.Center).Padding(bounds.Top)
			} else {
				backdrop.Justify(ui.Start).Padding(top, 0, 0, 0)
			}
			// Scope the focus fill to this panel, including when dialogs nest.
			background := modalBackground(c)
			outer := *background
			defer func() { *background = outer }()
			panel.Column().Width(panelWidth).MaxWidth(bounds.MaxWidth).MaxHeight(bounds.MaxHeight).
				Padding(0).Gap(0).Radius(t.Radius.Window).Label(label)
			layers := t.Shadow.Modal
			if props.Compact {
				*background = Color(t.Color.Surface.Raised)
				panel.Padding(t.Space.XL).Gap(t.Space.MD)
				layers = t.Shadow.Dialog
			} else {
				*background = Color(t.Color.Surface.Card)
			}
			SurfaceShadow(panel, *background, layers)
			if panel.Dismissed() && !dismissDisabled {
				state.Requested = true
			}
			backdrop.Opacity(opacity)
			panel.AnimatePose(ui.Pose{Y: y, Scale: scale}, panelAnimation)
			if !reduced && !c.Instant() {
				// Keep the form cached while the backdrop fades and the panel's
				// scale spring is active (turning Cache off mid-scale forces
				// per-frame scaled glyph/shadow rasterization), then return to
				// direct painting once Scale has settled.
				openingCache := state.EnterCacheUntil.Sub(c.Now())
				if state.Closing || openingCache > 0 {
					panel.Cache()
					if !state.Closing {
						c.After(openingCache)
					}
				}
			}
			parts := ModalParts{Panel: panel, Backdrop: backdrop, Bounds: bounds, state: state, context: c}
			if props.Header != nil {
				props.Header(parts)
			} else if props.Title != "" {
				if props.Compact {
					Text(c, props.Title, TextProps{Style: TextTitle}).FontSize(t.Size.DialogTitleSize)
				} else {
					ModalHeaderRow(c).Children(func() { modalHeading(c, props) })
				}
			}
			body(parts)
			if props.Footer != nil {
				props.Footer(parts)
			}
			if !props.Compact {
				closeLabel := props.CloseLabel
				if closeLabel == "" {
					closeLabel = locales.T("messageCloseWindow")
				}
				if IconButton(c, IconClose, IconButtonProps{
					Key: props.CloseKey, Label: closeLabel, Size: SizeSm, Disabled: dismissDisabled,
				}).Absolute().Top(t.Space.LG).Right(t.Space.XXL).Clicked() {
					parts.RequestDismiss()
				}
			}
			if !props.Disabled && !state.Closing && !state.Confirm {
				result.Submit = panel.OverlayShortcut(ui.Cmd, ui.KeyEnter)
			}
			if state.Requested {
				state.Requested = false
				if !dismissDisabled {
					if state.Dirty {
						state.Confirm = true
					} else {
						requestClose()
					}
				}
			}
			if props.Disabled || state.Closing {
				ui.Overlay(c.Key(modalLayerKey{owner: anchor.ID(), part: "input"}), func() {
					InputShield(c).Modal().AutoFocus().Role(ui.RoleStatus).Label(locales.T("messageProcessing2"))
				})
			}
		})
	})
	if state.Confirm {
		confirm := Modal(c.Key(modalLayerKey{owner: anchor.ID(), part: "confirm"}), &state.Confirm, ModalProps{
			Title: locales.T("messageDiscardUnsavedChanges"), Compact: true, Motion: props.Motion,
		}, func(parts ModalParts) {
			Text(c, locales.T("messageUnsavedChangesInThisWindowWillBeLostIfYouCloseIt"), TextProps{})
			parts.ActionRow(locales.T("messageKeepEditing"), locales.T("messageDiscardChanges"), ButtonProps{Variant: ButtonDanger}, func() {
				state.Discard = true
				parts.Close()
			})
		})
		confirm.Panel.Role(ui.RoleAlertDialog).Label(locales.T("messageDiscardUnsavedChanges2"))
		if confirm.Submit {
			state.Discard = true
			confirm.Close()
		}
		if confirm.Dismissed {
			if state.Discard {
				state.Discard = false
				requestClose()
			} else {
				result.DismissCanceled = true
			}
		}
	}
	result.Closing = state.Closing || state.CloseRequested
	return result
}

// Reserve the close button's hit area and one gap even when a subtitle wraps.
func ModalHeaderRow(c *ui.Context) ui.Element {
	t := theme.Current()
	end := t.Space.XXL + t.Size.ControlSm + t.Space.SM
	return ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.LG, end, t.Space.LG, t.Space.XXL).
		Gap(t.Space.MD).AlignItems(ui.Center)
}

// ModalHeader is also used inside panels that own their padding.
func ModalHeader(c *ui.Context, props ModalProps) ui.Element {
	return ModalHeaderRow(c).Padding(0).Children(func() { modalHeading(c, props) })
}

func modalHeading(c *ui.Context, props ModalProps) {
	t := theme.Current()
	if props.Icon != nil {
		IconTile(c, IconTileProps{Size: SizeLg}, func() {
			icon := ui.Icon(c, props.Icon).Size(t.Size.Icon, t.Size.Icon).PassThrough()
			if props.IconColor.A != 0 {
				icon.TextColor(props.IconColor)
			}
		})
	}
	var labels ui.Element
	if props.Icon != nil && props.Subtitle != "" {
		labels = IconLabelColumn(c, SizeLg)
	} else {
		labels = ui.Column(c).Grow(1).MinWidth(0).Gap(theme.SpaceXS)
	}
	labels.Basis(0).Children(func() {
		ui.Text(c, props.Title).FontSize(t.Font.Size.Title).FontWeight(t.Font.Weight.Semibold)
		if props.Subtitle != "" {
			ui.Text(c, props.Subtitle).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary))
		}
	})
}

func ModalBody(c *ui.Context) ui.Element {
	return ui.Column(c).FillWidth().MinHeight(0).Padding(theme.SpaceSM, theme.SpaceXXL, theme.SpaceLG).
		Gap(theme.SpaceMD)
}

func ModalForm(c *ui.Context, fields func()) ui.Element {
	return FormSection(c, "", fields).Padding(theme.SpaceSM, theme.SpaceXXL, theme.SpaceLG)
}

func ModalFooter(c *ui.Context) ui.Element {
	t := theme.Current()
	return ui.Row(c).FillWidth().Shrink(0).Padding(theme.SpaceLG, theme.SpaceXXL).
		BorderWidth(t.Size.Divider, 0, 0, 0).BorderColor(Color(t.Color.Border.Divider)).Gap(theme.SpaceSM).AlignItems(ui.Center)
}

// BodyMaxHeight reserves one icon header and one control footer. Scrollable
// bodies can still shrink if a translated heading wraps onto another line.
func (parts ModalParts) BodyMaxHeight() float32 {
	size := theme.Current().Size
	return max(0, parts.Bounds.MaxHeight-size.ModalIconTile-size.Control-size.Divider-4*theme.SpaceLG)
}

func (parts ModalParts) ScrollBody(key string, state *ui.ScrollState, label string, body func()) {
	parts.scrollSection(key, state, label, parts.BodyMaxHeight(), body)
}

// ScrollDetails lets a compact dialog's variable text shrink before the
// input and actions. A short message still takes only its natural height.
func (parts ModalParts) ScrollDetails(label string, body func()) {
	t := theme.Current()
	state := ui.Local(parts.Panel, "uikit.modal.details", func() ui.ScrollState { return ui.ScrollState{} })
	parts.scrollSection("details", state, label, parts.Bounds.MaxHeight, func() {
		ui.Column(parts.context).FillWidth().Gap(t.Space.MD).Children(body)
	})
}

func (parts ModalParts) scrollSection(key string, state *ui.ScrollState, label string, limit float32, body func()) {
	c := parts.context
	scroller := ui.Scroll(c).Key(key).FillWidth().MinHeight(0).Shrink(1).
		MaxHeight(limit).TrackScroll(state).Children(body)
	Scrollbars(c, parts.Panel, scroller, state, ScrollbarProps{Label: label})
}

func (parts ModalParts) ActionRow(cancelLabel, actionLabel string, props ButtonProps, onAction func()) {
	c := parts.context
	ui.Row(c).FillWidth().Justify(ui.End).Gap(theme.SpaceSM).Children(func() {
		Button(c, cancelLabel, ButtonProps{}).OnClick(parts.RequestDismiss)
		if Button(c, actionLabel, props).Clicked() {
			onAction()
		}
	})
}

// CloseConfirmation shares the destructive action and keyboard handling.
// The owner decides whether to act immediately or after the exit animation.
func CloseConfirmation(c *ui.Context, open *bool, props ModalProps, detail, action string) ModalResult {
	props.Compact = true
	confirmed := false
	result := Modal(c, open, props, func(parts ModalParts) {
		Text(c, detail, TextProps{})
		parts.ActionRow(locales.T("commonCancel"), action, ButtonProps{Variant: ButtonDanger}, func() {
			confirmed = true
		})
	})
	result.Submit = result.Submit || confirmed
	return result
}
