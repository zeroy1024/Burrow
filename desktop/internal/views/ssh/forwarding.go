package sshview

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

const defaultForwardListenHost = profile.DefaultForwardListenHost

func (v *View) forwardGroupID(session *remoteSession) (string, bool) {
	if session == nil || session.connection == nil || session.state != connected || !session.sshHandle().Active() {
		return "", false
	}
	return session.connection.ID(), true
}

func (v *View) testForward(groupID, ruleID, overrideTarget string) {
	v.workers.Go(func() {
		_ = v.deps.App.TestForward(v.viewCtx(), groupID, ruleID, overrideTarget)
	})
}

type forwardPanel struct {
	visible bool
	height  float32
	dialog  *forwardDialog
	scroll  ui.ScrollState
	bar     uikit.ScrollbarState
}

func (v *View) forwardSession() *remoteSession {
	if tab := v.currentTab(); tab != nil && tab.Focused != nil && !tab.Focused.closing && tab.Focused.localSSH() {
		return tab.Focused
	}
	return nil
}

func (v *View) forwardRows(session *remoteSession) []app.ForwardSnapshot {
	if groupID, ok := v.forwardGroupID(session); ok {
		return v.deps.App.ForwardSnapshots(groupID)
	}
	if session == nil || session.temporary {
		return nil
	}
	if v.deps.App == nil {
		return nil
	}
	return v.deps.App.SavedForwardSnapshots(session.endpoint)
}

func (v *View) forwardToggle(c *ui.Context) {
	t := v.tokens()
	session := v.forwardSession()
	if session == nil {
		v.forwardUI.visible = false
	}
	count := 0
	if groupID, ok := v.forwardGroupID(session); ok {
		for _, row := range v.deps.App.ForwardSnapshots(groupID) {
			if row.Status == app.ForwardListening {
				count++
			}
		}
	}
	label := locales.T("forwardTitle")
	if count > 0 {
		label += " · " + fmt.Sprintf(locales.T("forwardActiveCount"), count)
	}
	button := uikit.IconButton(c, uikit.IconSVG(uikit.IconRoute), uikit.IconButtonProps{
		Key:      "ssh-forward-toggle",
		Label:    label,
		Variant:  uikit.IconOnWindow,
		On:       &v.forwardUI.visible,
		Disabled: session == nil,
	}).Expanded(v.forwardUI.visible)
	dotTarget := float32(0)
	if count > 0 && !v.forwardUI.visible {
		dotTarget = 1
	}
	if opacity := uikit.Visual(button, "forward-running-dot", dotTarget, t.Motion.Duration.Focus); opacity > 0 {
		button.DrawOver(func(p *ui.Painter, r ui.Rect) {
			size := t.Size.DotSm
			p.Fill(ui.Rect{X: r.X + r.W - size - 2, Y: r.Y + 2, W: size, H: size},
				uikit.Color(t.Color.Success.Default).Alpha(opacity), size/2)
		})
	}
}

func forwardMinimumHeight(t *theme.Theme) float32 {
	if t == nil {
		t = theme.Current()
	}
	return t.Size.DockHeader + t.Size.DockRow
}

func (v *View) sshWorkspace(c *ui.Context, size ui.Point) {
	const heightMotion = "forward-dock-height"
	t := v.tokens()

	work := ui.Column(c).Key("ssh-workspace").Grow(1).MinWidth(0).MinHeight(0)
	session := v.forwardSession()
	open := session != nil && v.forwardUI.visible
	minimum := float32(0)
	if tab := v.currentTab(); tab != nil {
		minimum = minimumLayoutSize(tab.Root, t).Y
	}
	gutter := float32(8)
	available := max(0, size.Y-minimum)
	minHeight := forwardMinimumHeight(t)
	maxHeight := max(minHeight, available-gutter)
	lastHeight := ui.Local(work, "forward-dock-content-height", func() float32 { return 0 })
	var rows []app.ForwardSnapshot
	var target, opacityTarget float32
	if open {
		rows = v.forwardRows(session)
		desired := t.Size.DockHeader + min(float32(max(len(rows), 1)), t.Size.TransferDockMaxRows)*t.Size.DockRow
		if v.forwardUI.height > 0 {
			desired = v.forwardUI.height
		}
		*lastHeight = min(max(desired, minHeight), maxHeight)
		target, opacityTarget = *lastHeight+gutter, 1
	}
	spring := uikit.Spring(t.Motion.Spring.Smooth)
	spring.Precision = 0.25
	if !open {
		// Match local-pane-close: collapse cleanly with the opacity fade instead
		// of trailing out subpixel unchanged frames after the dock is invisible.
		spring = ui.SpringOptions{Duration: t.Motion.Duration.Collapse, Precision: 0.75}
	}
	reserved := work.AnimateTo(heightMotion, target, v.positionAnimation(ui.Animation{Spring: spring}))
	reduced := v.reduceMotion(c)
	if reduced {
		reserved = target
	}
	reserved = min(max(0, reserved), available)
	opacity := uikit.Visual(work, "forward-dock-opacity", opacityTarget, t.Motion.Duration.Sidebar)
	work.Children(func() {
		if open && maxHeight > minHeight && reserved >= minHeight+gutter {
			divider, height := v.forwardUI.resizeHandle(c, reserved-gutter, minHeight, maxHeight)
			if height != reserved-gutter {
				*lastHeight = height
				reserved = work.Jump(heightMotion, height+gutter)
			}
			divider.Top(size.Y - reserved)
		}
		v.terminals(c, ui.Point{X: size.X, Y: size.Y - reserved})
		if !open && reserved == 0 && opacity == 0 {
			return
		}
		gap := gutter * min(1, reserved/(minHeight+gutter))
		viewport := ui.Box(c).Key("ssh-forward-dock-viewport").FillWidth().Height(reserved-gap).Shrink(0).
			Margin(gap, 0, 0, 0).Clip().Opacity(opacity)
		if !open {
			viewport.PassThrough()
			if reduced && opacity > 0 {
				// Match the monitor's reduced-motion exit: restore terminal space before the visual copy fades.
				viewport.Absolute().Left(0).Right(0).Bottom(0).Height(*lastHeight)
			}
		}
		viewport.Children(func() {
			if open {
				v.forwardDock(c, session, rows, size.X, *lastHeight)
			}
		})
	})
}

func (f *forwardPanel) resizeHandle(c *ui.Context, height, minHeight, maxHeight float32) (ui.Element, float32) {
	divider := uikit.TransferDockDivider(c, locales.T("forwardResize"), locales.T("messageDragToResizeDoubleClickToReset"))
	_, dy, dragging := divider.Dragged()
	delta := -dy
	step := float32(10)
	if divider.Shortcut(0, ui.KeyUp) {
		delta += step
	}
	if divider.Shortcut(0, ui.KeyDown) {
		delta -= step
	}
	resized := min(max(height+delta, minHeight), maxHeight)
	if resized != height {
		f.height = resized
	}
	if divider.DoubleClicked() {
		f.height = 0
		c.AnimationFrame()
	}
	divider.Range(float64(minHeight), float64(maxHeight), float64(resized))
	uikit.TransferDockGrip(c, divider, dragging || divider.FocusVisible())
	return divider, resized
}

func (v *View) forwardDock(c *ui.Context, session *remoteSession, rows []app.ForwardSnapshot, width, height float32) {
	t := v.tokens()
	groupID, isConnected := v.forwardGroupID(session)
	dock := uikit.TransferDock(c).Key("ssh-forwarding").Height(height).Label(locales.T("forwardTitle")).
		Transition(ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Sidebar, Exit: &ui.Motion{}})
	count := 0
	for _, row := range rows {
		if row.Status == app.ForwardListening {
			count++
		}
	}
	dock.Children(func() {
		card := uikit.TransferDockCard(c)
		card.Children(func() {
			uikit.TransferHeader(c).Children(func() {
				uikit.TransferHeaderTitle(c, locales.T("forwardTitle"), uikit.IconSVG(uikit.IconRoute))
				uikit.TransferHeaderSummary(c, session.endpoint.Name)
				ui.Spacer(c)
				if isConnected {
					uikit.TransferHeaderSummary(c, fmt.Sprintf(locales.T("forwardActiveCount"), count))
				} else {
					uikit.TransferHeaderSummary(c, locales.T("messageDisconnected"))
				}
				uikit.TransferAction(c, "forward-new", locales.T("forwardNew"), uikit.IconSVG(uikit.IconPlus), !isConnected).
					OnClick(func() { v.openForwardDialog(session, groupID, nil, forwardEdit) })
				uikit.TransferAction(c, "forward-hide", locales.T("forwardHide"), uikit.IconSVG(uikit.IconClose), false).
					OnClick(func() { v.forwardUI.visible = false })
			})
			if len(rows) == 0 {
				uikit.TransferDockEmpty(c, locales.T("forwardEmpty"))
				return
			}
			viewport := ui.Box(c).Fill().MinHeight(0).Clip()
			viewport.Children(func() {
				scroll := ui.Scroll(c).Fill().TrackScroll(&v.forwardUI.scroll).Children(func() {
					for i, row := range rows {
						v.forwardDockRow(c.Key(row.Rule.ID), session, groupID, isConnected, row, width, i%2 == 1)
					}
				})
				uikit.Scrollbars(c, viewport, scroll, &v.forwardUI.scroll, uikit.ScrollbarProps{
					Label: locales.T("forwardTitle"),
					State: &v.forwardUI.bar,
				})
			})
		})
	})
}

func forwardRuleKindLabel(rule profile.ForwardRule) string {
	if rule.SOCKS {
		return locales.T("forwardSOCKS")
	}
	return locales.T("forwardLocal")
}

func forwardRuleTitle(rule profile.ForwardRule) string {
	if rule.Name != "" {
		return rule.Name
	}
	return forwardRuleKindLabel(rule)
}

func forwardSnapshotDetail(row app.ForwardSnapshot) (string, uikit.Tone) {
	switch {
	case !row.StartError.Empty():
		return locales.FromText(row.StartError).String(), uikit.ToneDanger
	case !row.TargetError.Empty():
		return locales.FromText(row.TargetError).String(), uikit.ToneDanger
	case row.Testing:
		return locales.T("forwardTesting"), uikit.ToneSecondary
	case row.Tested:
		return locales.T("forwardTargetReachable"), uikit.ToneSuccess
	default:
		return "", uikit.ToneNeutral
	}
}

func (v *View) forwardDockRow(c *ui.Context, session *remoteSession, groupID string, isConnected bool, row app.ForwardSnapshot, width float32, zebra bool) {
	t := v.tokens()
	motion := v.motion(c)
	compact := width < t.Size.FileCompactWidth
	address, _ := row.Rule.Target()
	if row.Rule.SOCKS {
		address = locales.T("forwardClientDestination")
	}
	detail, tone := forwardSnapshotDetail(row)
	container := ui.Row(c).FillWidth().Height(t.Size.DockRow).Shrink(0).
		Padding(0, 8).Gap(8).AlignItems(ui.Center)
	if zebra {
		container.Background(uikit.Color(t.Color.Surface.Zebra))
	}
	container.Children(func() {
		label := ui.Column(c).MinWidth(0).Gap(2)
		if compact {
			label.Grow(1)
		} else {
			label.Width(width * .22)
		}
		label.Children(func() {
			uikit.Text(c, forwardRuleTitle(row.Rule), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
			sub := forwardRuleKindLabel(row.Rule)
			if !row.Saved {
				sub += " · " + locales.T("forwardTemporary")
			}
			subTone := uikit.ToneSecondary
			subMono := compact
			if compact {
				sub = row.Rule.LocalAddress() + " · " + address
				if detail != "" {
					sub = detail
					subMono = false
					if tone != uikit.ToneNeutral {
						subTone = tone
					}
				}
			}
			text := uikit.Text(c, sub, uikit.TextProps{Style: uikit.TextCaption, Tone: subTone, Mono: subMono}).SingleLine().Ellipsis("…")
			uikit.Tip(c, text, sub)
		})
		if !compact {
			uikit.Text(c, row.Rule.LocalAddress(), uikit.TextProps{Style: uikit.TextMono}).Width(width * .22).SingleLine().Ellipsis("…")
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				uikit.Text(c, address, uikit.TextProps{Style: uikit.TextFootnote, Mono: !row.Rule.SOCKS}).SingleLine().Ellipsis("…")
				if detail != "" {
					text := uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextCaption, Tone: tone}).SingleLine().Ellipsis("…")
					uikit.Tip(c, text, detail)
				}
			})
		}
		status, statusTone := locales.T("forwardStopped"), uikit.ToneMuted
		if !row.StartError.Empty() {
			status, statusTone = locales.T("forwardFailed"), uikit.ToneDanger
		} else if row.Status == app.ForwardListening {
			status, statusTone = locales.T("forwardListening"), uikit.ToneSuccess
		}
		uikit.Badge(c, status, uikit.BadgeProps{Dot: true, Tone: statusTone})
		v.forwardRowActions(c, session, groupID, isConnected, row, motion)
	})
}

func (v *View) forwardRowActions(c *ui.Context, session *remoteSession, groupID string, isConnected bool, row app.ForwardSnapshot, motion uikit.MotionMode) {
	listening := row.Status == app.ForwardListening
	uikit.TransferAction(c, "copy", locales.T("forwardCopyAddress"), uikit.IconSVG(uikit.IconCopy), !listening || v.deps.CopyText == nil).OnClick(func() {
		if v.deps.CopyText == nil {
			return
		}
		value := row.Rule.LocalAddress()
		if row.Rule.SOCKS {
			value = (&url.URL{Scheme: "socks5", Host: value}).String()
		}
		if err := v.deps.CopyText(value); err != nil {
			v.showToast(c, host.Toast{
				ID:        "forward-copy-address",
				Tone:      uikit.ToneDanger,
				TitleText: locales.ErrorText(err),
			})
			return
		}
		v.showToast(c, host.Toast{
			ID:        "forward-copy-address",
			Tone:      uikit.ToneSuccess,
			TitleText: locales.Key("messageCopied"),
		})
	})
	uikit.TransferAction(c, "test", locales.T("forwardTestTarget"), uikit.IconSVG(uikit.IconActivity), !listening || row.Testing).
		OnClick(func() {
			if row.Rule.SOCKS {
				rowCopy := row
				v.openForwardDialog(session, groupID, &rowCopy, forwardTest)
			} else {
				v.testForward(groupID, row.Rule.ID, "")
			}
		})
	if listening {
		uikit.TransferAction(c, "stop", locales.T("forwardStop"), uikit.IconSVG(uikit.IconPause), false).OnClick(func() {
			_ = v.deps.App.StopForward(groupID, row.Rule.ID)
		})
	} else {
		uikit.TransferAction(c, "start", locales.T("forwardStart"), uikit.IconSVG(uikit.IconPlay), !isConnected).
			OnClick(func() { _ = v.deps.App.StartForward(groupID, row.Rule, row.Saved) })
	}
	menu := uikit.TransferAction(c, "options", locales.T("forwardRuleOptions"), uikit.IconSVG(uikit.IconMore), listening)
	uikit.MenuOn(c, menu, []uikit.MenuEntry{
		{
			ID:       "edit",
			Label:    locales.T("forwardEdit"),
			Icon:     uikit.IconEdit,
			Disabled: !isConnected,
			OnChoose: func() {
				rowCopy := row
				v.openForwardDialog(session, groupID, &rowCopy, forwardEdit)
			},
		},
		{
			ID:     "delete",
			Label:  locales.T("forwardDelete"),
			Icon:   uikit.IconTrash,
			Danger: true,
			OnChoose: func() {
				rowCopy := row
				v.openForwardDialog(session, groupID, &rowCopy, forwardDelete)
			},
		},
	}, motion)
}

type forwardDialogAction int

const (
	forwardEdit forwardDialogAction = iota
	forwardTest
	forwardDelete
)

type forwardDialog struct {
	action     forwardDialogAction
	modal      uikit.ModalController
	scroll     ui.ScrollState
	groupID    string
	endpoint   profile.Endpoint
	row        *app.ForwardSnapshot
	kind       int
	name       string
	listen     string
	port       string
	target     string
	targetPort string
	saved      bool
	canSave    bool
	busy       bool
	err        locales.Text
}

func (v *View) openForwardDialog(session *remoteSession, groupID string, row *app.ForwardSnapshot, action forwardDialogAction) {
	hasHost := v.deps.App.CanSaveForward(session.endpoint)
	d := &forwardDialog{
		action:   action,
		groupID:  groupID,
		endpoint: profile.CloneEndpoint(session.endpoint),
		row:      row,
		target:   "127.0.0.1",
		listen:   defaultForwardListenHost,
		canSave:  !session.temporary && hasHost,
	}
	if row != nil && action == forwardEdit {
		d.name, d.saved = row.Rule.Name, row.Saved
		d.listen = row.Rule.EffectiveListenHost()
		d.port = strconv.Itoa(row.Rule.LocalPort)
		if row.Rule.SOCKS {
			d.kind = 1
		} else {
			d.target, d.targetPort = row.Rule.TargetHost, strconv.Itoa(row.Rule.TargetPort)
		}
	}
	v.forwardUI.dialog = d
}

func (v *View) renderForwardDialog(c *ui.Context) {
	d := v.forwardUI.dialog
	if d == nil {
		return
	}
	title, action := locales.T("forwardNew"), locales.T("forwardStart")
	variant := uikit.ButtonPrimary
	switch d.action {
	case forwardTest:
		title, action = locales.T("forwardTestTarget"), locales.T("forwardTest")
	case forwardDelete:
		title, action, variant = locales.T("forwardDeleteConfirm"), locales.T("forwardDelete"), uikit.ButtonDanger
	default:
		if d.row != nil {
			title, action = locales.T("forwardEdit"), locales.T("commonSave")
		}
	}
	p := v.tokens()
	open, submitted := true, false
	props := uikit.ModalProps{
		Title:      title,
		Width:      p.Size.CredentialModal,
		Controller: &d.modal,
		Disabled:   d.busy,
		Motion:     v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Justify(ui.End).Children(func() {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain, Disabled: d.busy}).
					Padding(0, 12).OnClick(parts.RequestDismiss)
				submitted = uikit.Button(c, action, uikit.ButtonProps{Variant: variant, Disabled: d.busy}).
					Padding(0, 12).Shrink(0).Clicked()
			})
		},
	}
	if d.action == forwardEdit {
		props.Width = p.Size.Modal
		props.Header = func(uikit.ModalParts) { forwardRuleHeader(c, p, title, d.endpoint.Name) }
	}
	result := uikit.Modal(c.Key("ssh-forward-dialog").Key(d), &open, props, func(parts uikit.ModalParts) {
		fields := func() {
			if d.action == forwardDelete {
				uikit.Text(c, forwardRuleTitle(d.row.Rule), uikit.TextProps{})
			} else {
				v.forwardFields(c, d)
			}
			if !d.err.Empty() {
				uikit.Banner(c, d.err.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
			}
		}
		if d.action == forwardEdit {
			v.forwardRuleForm(c, d, parts, fields)
			return
		}
		uikit.ModalBody(c).Children(func() {
			uikit.Text(c, d.endpoint.Name, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
			fields()
		})
	})
	if (submitted || result.Submit && d.action != forwardDelete) && !d.busy && !result.Closing && !result.Dismissed {
		v.submitForwardDialog(d)
	}
	if result.Dismissed {
		v.forwardUI.dialog = nil
	}
}

func forwardRuleHeader(c *ui.Context, t *theme.Theme, title, hostName string) {
	ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).
		Gap(12).AlignItems(ui.Center).Children(func() {
		uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
			uikit.Icon(c, uikit.IconRoute, uikit.IconProps{}).TextColor(uikit.Color(t.Color.Text.Strong))
		})
		uikit.IconLabelColumn(c, uikit.SizeLg).PaddingEnd(t.Size.ControlMd).Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextTitle}).SingleLine().Ellipsis("…")
			uikit.Text(c, hostName, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
		})
	})
}

func (v *View) forwardRuleForm(c *ui.Context, d *forwardDialog, parts uikit.ModalParts, fields func()) {
	t := v.tokens()
	reserve := (18 + t.Size.ModalIconTile + 14) + (14 + t.Size.Control + 16)
	scroller := ui.Scroll(c).Key("forward-form-scroll").FillWidth().MinHeight(0).Shrink(1).
		MaxHeight(parts.Bounds.MaxHeight - reserve).TrackScroll(&d.scroll).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Padding(0, 24, 8, 24).Children(func() {
			uikit.Segmented(c.Key("forward-kind"), &d.kind, []uikit.SegItem{
				{Label: locales.T("forwardLocal"), IconSVG: uikit.IconSVG(uikit.IconRoute)},
				{Label: locales.T("forwardSOCKS"), IconSVG: uikit.IconSVG(uikit.IconGlobe)},
			}, uikit.SegmentedProps{
				Label:            locales.T("forwardType"),
				Fill:             true,
				Cards:            true,
				SelectedIconTone: uikit.ToneAccent,
				Motion:           v.motion(c),
			}).Disabled(d.busy)
		})
		uikit.FormSection(c, "", fields).Padding(8, 24, 16, 24)
	})
	uikit.Scrollbars(c, parts.Panel, scroller, &d.scroll, uikit.ScrollbarProps{Label: locales.T("forwardTitle")})
}

func (v *View) forwardFields(c *ui.Context, d *forwardDialog) {
	motion := v.motion(c)
	field := func(key, label string, value *string, mono bool) uikit.FormRowParts {
		return uikit.FormRow(c, label, uikit.FormRowProps{Key: key}, func() ui.Element {
			return uikit.Input(c, value, uikit.InputProps{Label: label, Mono: mono, Disabled: d.busy}).FillWidth().MinWidth(0)
		})
	}
	if d.action == forwardEdit {
		field("forward-name", locales.T("commonName"), &d.name, false)
		listener := field("forward-listen", locales.T("forwardListenHost"), &d.listen, true)
		if ip, err := profile.ParseForwardListenIP(d.listen); err == nil && !ip.IsLoopback() {
			hint := locales.T("forwardNonLoopbackHelp")
			if d.kind == 1 {
				hint = locales.T("forwardSOCKSNonLoopbackHelp")
			}
			listener.Body.Children(func() { uikit.FieldMessage(c, hint, uikit.FieldMessageProps{Tone: uikit.ToneWarning}) })
		}
		field("forward-local", locales.T("forwardLocalPort"), &d.port, true)
	}
	if d.action == forwardTest || d.kind == 0 {
		field("forward-target", locales.T("forwardTargetHost"), &d.target, true)
		field("forward-target-port", locales.T("forwardTargetPort"), &d.targetPort, true)
	}
	if d.action == forwardEdit && d.canSave {
		row := v.tokens()
		ui.Box(c).FillWidth().PaddingStart(row.Size.FormLabel + 12).Children(func() {
			uikit.Checkbox(c, &d.saved, locales.T("forwardSaveHost"), uikit.CheckProps{Disabled: d.busy || v.catalogSaving(), Motion: motion})
		})
	}
}

func (v *View) submitForwardDialog(d *forwardDialog) {
	d.err = locales.Text{}
	input := app.ForwardInput{Name: d.name, Listen: d.listen, Port: d.port, Target: d.target, TargetPort: d.targetPort, SOCKS: d.kind == 1}
	if d.action == forwardTest {
		if !v.deps.App.ForwardGroupLive(d.groupID) {
			d.err = locales.Key("forwardNeedsSSH")
			return
		}
		address, err := input.TestAddress()
		if err != nil {
			d.err = locales.ErrorText(err)
			return
		}
		v.testForward(d.groupID, d.row.Rule.ID, address)
		d.modal.Close()
		return
	}
	change := app.ForwardChange{GroupID: d.groupID, Endpoint: profile.CloneEndpoint(d.endpoint), Previous: d.row, Save: d.saved && d.canSave}
	if d.action != forwardDelete {
		change.Input = &input
	}
	d.busy, v.forwardSaving = true, true
	v.workers.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(v.viewCtx()), 10*time.Second)
		defer cancel()
		applied, err := v.deps.App.ApplyForward(ctx, change)
		v.runOnUI(func() {
			d.busy, v.forwardSaving = false, false
			if !applied {
				d.err = locales.ErrorText(err)
			} else {
				d.modal.Close()
				if err != nil {
					v.showToast(nil, host.Toast{ID: "forward-runtime-error", Tone: uikit.ToneDanger, TitleText: locales.Key("forwardTitle"), DetailText: locales.ErrorText(err)})
				}
			}
			v.notifyDirty()
			v.invalidate()
		})
	})
}
