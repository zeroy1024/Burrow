package uikit

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type ToastProps struct {
	ID                    string
	Title, Detail, Action locales.Text
	Tone                  Tone
	Shortcut              string
	Timeout               time.Duration
	OnAction              func()
}

// Toast uses the SDK queue, announcements, hover pause and action lifetime.
// Only the toast's presentation is owned here; the action belongs to its caller.
func Toast(c *ui.Context, props ToastProps) string {
	timeout := props.Timeout
	if timeout == 0 {
		timeout = theme.Current().Motion.Duration.AutoHide
	}
	kind := "info"
	switch props.Tone {
	case ToneSuccess:
		kind = "success"
	case ToneDanger:
		kind = "error"
	case ToneWarning:
		kind = "warning"
	}
	return c.AddToast(ui.Toast{
		ID: props.ID, Title: props.Title.String(), Description: props.Detail.String(), Type: kind,
		Timeout: timeout, Action: props.Action.String(), OnAction: props.OnAction, Data: props,
	})
}

// Notify retains a stable identity and formats its message when displayed.
func Notify(c *ui.Context, id string, message func() string) {
	Toast(c, ToastProps{ID: id, Title: locales.Deferred(message)})
}

var (
	toastOKIcon    = IconSVG(IconCheckCircle)
	toastErrorIcon = IconSVG(IconAlertCircle)
	toastInfoIcon  = IconSVG(IconInfo)
	toastCloseIcon = IconSVG(IconClose)
)

func ToastViewport(c *ui.Context, modes ...MotionMode) ui.Element {
	t := theme.Current()

	mode := MotionSystem
	if len(modes) != 0 {
		mode = modes[0]
	}
	width, _ := c.Size()
	return ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		viewport.Bottom(t.Space.XXL).AlignItems(ui.Center).Gap(t.Space.SM).PaddingX(t.Space.MD)
		for _, toast := range toasts {
			content, ok := toast.Data.(ToastProps)
			if ok {
				toast.Title, toast.Description, toast.Action = content.Title.String(), content.Detail.String(), content.Action.String()
			}
			parts := ui.ToastBase(c, toast)
			root := parts.Root.Row().Width(t.Size.Toast).MaxWidth(width - 2*t.Space.MD).
				Padding(t.Space.SM).Gap(t.Space.SM).Radius(t.Radius.Card).TextColor(Color(t.Color.Tooltip.Text))
			SurfaceShadow(root, Color(t.Color.Tooltip.Bg), t.Shadow.Lift)
			enter := ui.Motion{}
			if !MotionReduced(c, mode) {
				enter.Scale = t.Opacity.PopoverEnterScale
			}
			root.Transition(ui.ElementTransition{Duration: t.Motion.Duration.Exit, Enter: &enter, Exit: &ui.Motion{}})
			root.Children(func() {
				if toast.Type != "" {
					icon, ink := toastOKIcon, t.Color.Toast.Ok
					if toast.Type == "error" {
						icon, ink = toastErrorIcon, t.Color.Toast.Error
					} else if toast.Type == "warning" {
						icon, ink = toastErrorIcon, t.Color.Toast.Warning
					} else if toast.Type == "info" {
						icon, ink = toastInfoIcon, t.Color.Toast.Action
					}
					ui.Icon(c, icon).Size(t.Size.Icon, t.Size.Icon).Shrink(0).TextColor(Color(ink)).PassThrough()
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
					ui.Text(c, toast.Title).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Medium).PassThrough()
					if toast.Description != "" {
						ui.Text(c, toast.Description).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Tooltip.Kbd)).PassThrough()
					}
				})
				btnRadius := t.Radius.ControlSm
				if toast.Action != "" {
					action := parts.ActionButton().Label(toast.Action).Padding(t.Space.XS, t.Space.SM).Gap(t.Space.SM).
						Radius(btnRadius).FocusRing(false).TextColor(Color(t.Color.Toast.Action))
					if action.FocusVisible() {
						FocusOutline(action, btnRadius, t)
					}
					action.Children(func() {
						ui.Text(c, toast.Action).FontSize(t.Font.Size.Small).SingleLine().PassThrough()
						if content.Shortcut != "" {
							Kbd(c, content.Shortcut, KbdProps{Tone: KbdOnInk})
						}
					})
				}
				close := parts.CloseButton().Label(locales.T("messageDismissNotification")).
					Size(t.Size.ControlXs, t.Size.ControlXs).Radius(btnRadius).
					FocusRing(false).TextColor(Color(t.Color.Tooltip.Kbd))
				if close.FocusVisible() {
					FocusOutline(close, btnRadius, t)
				}
				fill := ui.Transparent
				if close.Pressed() {
					fill = Color(t.Color.Keycap.InkBg)
				} else if close.Hovered() {
					fill = Color(t.Color.Keycap.InkBg).Alpha(.5)
				}
				SurfaceFill(close, close.AnimateColor("background", fill, Tween(t.Motion.Duration.Focus)))
				Tip(c, close, locales.T("messageDismissNotification"))
				close.Children(func() { ui.Icon(c, toastCloseIcon).Size(t.Size.IconSm, t.Size.IconSm).PassThrough() })
			})
		}
	})
}
