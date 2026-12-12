package uikit

import (
	"time"

	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"

	"github.com/egoist/mygo/ui"
)

type ModalProps struct {
	Label, Title, Subtitle string
	Icon                   *ui.SVG
	Disabled, Dirty        bool
	Width                  float32
	// DismissDisabled blocks closing while keeping the content interactive.
	DismissDisabled bool
	// Compact keeps a centered confirmation/input layout. Width is its content
	// width, matching the Dialog.GroupWidth/HostWidth tokens.
	Compact        bool
	ContentGap     float32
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
	bounds := ModalBounds{Top: top, MaxWidth: max(0, width-48), MaxHeight: max(0, height-top-24)}
	panelWidth := props.Width
	if panelWidth == 0 {
		panelWidth = t.Size.Modal
	}
	if props.Compact {
		bounds = ModalBounds{Top: 20, MaxWidth: max(0, width-40), MaxHeight: max(0, height-40)}
		if props.Width == 0 {
			panelWidth = t.Size.GroupDialogWidth
		}
		panelWidth += 40
	}
	label := props.Title
	if props.Label != "" {
		label = props.Label
	}
	dialogOpen := true
	anchor.Children(func() {
		ui.DialogBase(c.Key(modalLayerKey{owner: anchor.ID(), part: "dialog"}), &dialogOpen, func(backdrop, panel ui.Element) {
			dismissDisabled := props.Disabled || props.DismissDisabled || state.Closing
			result.Panel, result.Backdrop = panel, backdrop
			backdrop.Column().Justify(ui.Start).AlignItems(ui.Center).Padding(top, 0, 0, 0)
			// Scope the focus fill to this panel, including when dialogs nest.
			background := modalBackground(c)
			outer := *background
			defer func() { *background = outer }()
			panel.Column().Width(panelWidth).MaxWidth(bounds.MaxWidth).MaxHeight(bounds.MaxHeight).
				Padding(0).Gap(0).Radius(t.Radius.Window).Label(label)
			if props.Compact {
				*background = Color(t.Color.Surface.Raised)
				backdrop.Justify(ui.Center).Padding(20)
				gap := props.ContentGap
				if gap == 0 {
					gap = 14
				}
				panel.Padding(20).Gap(gap).Radius(t.Radius.Card)
				Shadow(panel, t.Shadow.Dialog)
			} else {
				*background = Color(t.Color.Surface.Card)
				Shadow(panel, t.Shadow.Modal)
			}
			panel.Background(*background)
			if panel.Dismissed() && !dismissDisabled {
				state.Requested = true
			}
			reduced := MotionReduced(c, props.Motion)
			fade, scale, y := float32(0), float32(1), float32(0)
			if state.EnterStarted.IsZero() {
				state.EnterStarted = c.Now()
				if !reduced {
					cacheDuration := max(t.Motion.Duration.Focus, Spring(t.Motion.Spring.Smooth).SettleTime())
					state.EnterCacheUntil = state.EnterStarted.Add(cacheDuration)
				}
			}
			// A frame may rebuild the view before committing its first pose.
			// Keep that pose for every pass of the opening frame.
			if c.Now().Equal(state.EnterStarted) {
				fade = 1
				if !reduced {
					scale, y = t.Opacity.ModalEnterScale, 6
				}
				c.AnimationFrame()
			}
			backdropAnimation := Tween(t.Motion.Duration.Focus)
			panelAnimation := ui.Animation{Spring: Spring(t.Motion.Spring.Smooth)}
			if reduced {
				panelAnimation = ui.Animation{Duration: t.Motion.Duration.InstantNonzero}
			}
			if state.Closing {
				fade = 1
				backdropAnimation = ui.Animation{Duration: t.Motion.Duration.Exit, Ease: Easing(t.Motion.Easing.In)}
				if !reduced {
					scale, y = t.Opacity.ModalExitScale, 4
					panelAnimation = backdropAnimation
				}
			}
			scrim := t.Color.Scrim
			if props.Compact {
				scrim = t.Color.Overlay.Backdrop
			}
			backdrop.Background(Color(scrim)).AnimatePose(ui.Pose{Fade: fade}, backdropAnimation)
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
					ModalHeader(c, props).Padding(18, 24, 14)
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
				}).Absolute().Top(18).Right(16).Clicked() {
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
			Title: locales.T("messageDiscardUnsavedChanges"), Compact: true, Motion: props.Motion, ContentGap: 12,
		}, func(parts ModalParts) {
			Text(c, locales.T("messageUnsavedChangesInThisWindowWillBeLostIfYouCloseIt"), TextProps{})
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if Button(c, locales.T("messageKeepEditing"), ButtonProps{}).Clicked() {
					parts.RequestDismiss()
				}
				if Button(c, locales.T("messageDiscardChanges"), ButtonProps{Variant: ButtonDanger}).Clicked() {
					state.Discard = true
					parts.Close()
				}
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

func ModalHeader(c *ui.Context, props ModalProps) ui.Element {
	t := theme.Current()

	return ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		if props.Icon != nil {
			IconTile(c, IconTileProps{Size: SizeLg}, func() {
				ui.Icon(c, props.Icon).Size(t.Size.Icon, t.Size.Icon).PassThrough()
			})
		}
		ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, props.Title).FontSize(t.Font.Size.Title).FontWeight(t.Font.Weight.Semibold)
			if props.Subtitle != "" {
				ui.Text(c, props.Subtitle).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary))
			}
		})
	})
}

func ModalBody(c *ui.Context) ui.Element {
	return ui.Column(c).FillWidth().MinHeight(0).Padding(8, 24, 16).
		Gap(12)
}

func ModalFooter(c *ui.Context) ui.Element {
	t := theme.Current()
	return ui.Row(c).FillWidth().Shrink(0).Padding(14, 16, 16, 24).
		BorderWidth(t.Size.Divider, 0, 0, 0).BorderColor(Color(t.Color.Border.Divider)).Gap(8).AlignItems(ui.Center)
}
