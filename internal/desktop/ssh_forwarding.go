package desktop

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	sshsession "github.com/zeroy1024/Burrow/internal/infra/session"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

const defaultForwardListenHost = profile.DefaultForwardListenHost

type sshForwardRule = profile.ForwardRule

func (a *app) forwardingHost(endpoint host) int {
	index, ok := a.hostIndexByID(hostID(endpoint.session.ID))
	if !ok {
		return -1
	}
	saved := a.hosts[index]
	if saved.protocol == "" && saved.address == endpoint.address && saved.port == endpoint.port && saved.user == endpoint.user {
		return index
	}
	return -1
}

func (a *app) savedForwardRules(endpoint host) []sshForwardRule {
	index := a.forwardingHost(endpoint)
	if index < 0 || a.hosts[index].session.SSH == nil {
		return nil
	}
	return slices.Clone(a.hosts[index].session.SSH.Forwards)
}

func (a *app) savedForwardSnapshots(endpoint host) []svcconn.ForwardSnapshot {
	rules := a.savedForwardRules(endpoint)
	rows := make([]svcconn.ForwardSnapshot, 0, len(rules))
	for _, rule := range rules {
		rows = append(rows, svcconn.ForwardSnapshot{
			Rule:   rule,
			Saved:  true,
			Status: svcconn.ForwardStopped,
		})
	}
	return rows
}

func (a *app) attachForwards(session *remoteSession, services *sshsession.ShellServices) {
	if a.core == nil || session == nil || session.connection == nil || services == nil {
		return
	}
	group := session.connection
	if group.fwdSynced == services {
		return
	}
	group.fwdSynced = services
	if !session.temporary {
		rules := a.savedForwardRules(session.endpoint)
		_ = a.core.Conn().SyncForwards(svcconn.ScopeTerminal, group.id, rules, true)
	}
}

func (a *app) forwardGroupID(session *remoteSession) (string, bool) {
	if a.core == nil || session == nil || session.connection == nil || session.ssh == nil || session.state != connected {
		return "", false
	}
	services := session.ssh.Services()
	if services == nil || services.Context().Err() != nil {
		return "", false
	}
	return session.connection.id, true
}

func (a *app) startForward(groupID string, rule sshForwardRule, saved bool) {
	if a.core == nil || groupID == "" {
		return
	}
	_, _ = a.core.Conn().StartForward(svcconn.ScopeTerminal, groupID, rule, saved)
}

func (a *app) stopForward(groupID, ruleID string) {
	if a.core == nil || groupID == "" {
		return
	}
	_ = a.core.Conn().StopForward(svcconn.ScopeTerminal, groupID, ruleID)
}

func (a *app) testForward(groupID, ruleID, overrideTarget string) {
	if a.core == nil || groupID == "" {
		return
	}
	a.sshWorkers.Go(func() {
		ctx, cancel := context.WithTimeout(a.appCtx(), 5*time.Second)
		defer cancel()
		_ = a.core.Conn().TestForward(ctx, svcconn.ScopeTerminal, groupID, ruleID, overrideTarget)
	})
}

func (a *app) persistForward(endpoint host, before, after *sshForwardRule, done func(error)) {
	index := a.forwardingHost(endpoint)
	if index < 0 || a.catalogSaving {
		done(locales.Err("forwardSavedHostChanged"))
		return
	}
	h := cloneHostEndpoint(a.hosts[index])
	initializeSession(&h)
	options := *h.session.SSH
	options.Forwards = slices.Clone(options.Forwards)
	if before != nil {
		position := slices.IndexFunc(options.Forwards, func(rule sshForwardRule) bool { return rule.ID == before.ID })
		if position < 0 || options.Forwards[position] != *before {
			done(locales.Err("forwardSavedRuleChanged"))
			return
		}
		options.Forwards = slices.Delete(options.Forwards, position, position+1)
		if after != nil {
			options.Forwards = slices.Insert(options.Forwards, position, *after)
		}
	} else if after != nil {
		options.Forwards = append(options.Forwards, *after)
	}
	h.session.SSH = &options
	ep := endpointFromHost(h)
	a.commitCatalogMoveAsync(func() error {
		_, err := a.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep.ID, Endpoint: ep}, "")
		return err
	}, done)
}

type forwardPanel struct {
	visible bool
	height  float32
	dialog  *forwardDialog
	scroll  ui.ScrollState
	bar     scrollbarState
}

func (a *app) forwardSession() *remoteSession {
	if tab := a.currentTab(); tab != nil && !tab.Focused.closing {
		return tab.Focused
	}
	return nil
}

func (a *app) forwardRows(session *remoteSession) []svcconn.ForwardSnapshot {
	if groupID, ok := a.forwardGroupID(session); ok {
		return a.core.Conn().ForwardSnapshots(svcconn.ScopeTerminal, groupID)
	}
	if session == nil || session.temporary {
		return nil
	}
	return a.savedForwardSnapshots(session.endpoint)
}

func (a *app) forwardToggle(c *ui.Context) {
	t := theme.Current()
	session := a.forwardSession()
	if session == nil {
		a.forwardUI.visible = false
	}
	count := 0
	if groupID, ok := a.forwardGroupID(session); ok {
		for _, row := range a.core.Conn().ForwardSnapshots(svcconn.ScopeTerminal, groupID) {
			if row.Status == svcconn.ForwardListening {
				count++
			}
		}
	}
	label := locales.T("forwardTitle")
	if count > 0 {
		label += " · " + fmt.Sprintf(locales.T("forwardActiveCount"), count)
	}
	button := uikit.IconButton(c, routeIcon, uikit.IconButtonProps{
		Key: "ssh-forward-toggle", Label: label, Variant: uikit.IconOnWindow,
		On: &a.forwardUI.visible, Disabled: session == nil,
	}).Expanded(a.forwardUI.visible)
	dotTarget := float32(0)
	if count > 0 && !a.forwardUI.visible {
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

func forwardMinimumHeight() float32 {
	p := theme.Current()
	return p.Size.DockHeader + p.Size.DockRow
}

func (a *app) sshWorkspace(c *ui.Context, size ui.Point) {
	const heightMotion = "forward-dock-height"
	t := theme.Current()

	work := ui.Column(c).Key("ssh-workspace").Grow(1).MinWidth(0).MinHeight(0)
	session := a.forwardSession()
	open := session != nil && a.forwardUI.visible
	minimum := float32(0)
	if tab := a.currentTab(); tab != nil {
		minimum = minimumLayoutSize(tab.Root).Y
	}
	gutter := float32(8)
	available := max(0, size.Y-minimum)
	minHeight := forwardMinimumHeight()
	maxHeight := max(minHeight, available-gutter)
	lastHeight := ui.Local(work, "forward-dock-content-height", func() float32 { return 0 })
	var rows []svcconn.ForwardSnapshot
	var target, opacityTarget float32
	if open {
		rows = a.forwardRows(session)
		desired := t.Size.DockHeader + min(float32(max(len(rows), 1)), t.Size.TransferDockMaxRows)*t.Size.DockRow
		if a.forwardUI.height > 0 {
			desired = a.forwardUI.height
		}
		*lastHeight = min(max(desired, minHeight), maxHeight)
		target, opacityTarget = *lastHeight+gutter, 1
	}
	spring := uikit.Spring(t.Motion.Spring.Smooth)
	spring.Precision = 0.25
	reserved := work.AnimateTo(heightMotion, target, a.positionAnimation(ui.Animation{Spring: spring}))
	reduced := a.reduceMotion(c)
	if reduced {
		reserved = target
	}
	reserved = min(max(0, reserved), available)
	opacity := uikit.Visual(work, "forward-dock-opacity", opacityTarget, t.Motion.Duration.Sidebar)
	work.Children(func() {
		if open && maxHeight > minHeight && reserved >= minHeight+gutter {
			divider, height := a.forwardUI.resizeHandle(c, reserved-gutter, minHeight, maxHeight)
			if height != reserved-gutter {
				*lastHeight = height
				reserved = work.Jump(heightMotion, height+gutter)
			}
			divider.Top(size.Y - reserved)
		}
		a.terminals(c, ui.Point{X: size.X, Y: size.Y - reserved})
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
				a.forwardDock(c, session, rows, size.X, *lastHeight)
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

func (a *app) forwardDock(c *ui.Context, session *remoteSession, rows []svcconn.ForwardSnapshot, width, height float32) {
	t := theme.Current()
	groupID, connected := a.forwardGroupID(session)
	dock := uikit.TransferDock(c).Key("ssh-forwarding").Height(height).Label(locales.T("forwardTitle")).
		Transition(ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Sidebar, Exit: &ui.Motion{}})
	count := 0
	for _, row := range rows {
		if row.Status == svcconn.ForwardListening {
			count++
		}
	}
	dock.Children(func() {
		card := uikit.TransferDockCard(c)
		card.Children(func() {
			uikit.TransferHeader(c).Children(func() {
				uikit.TransferHeaderTitle(c, locales.T("forwardTitle"), routeIcon)
				uikit.TransferHeaderSummary(c, session.endpoint.name)
				ui.Spacer(c)
				if connected {
					uikit.TransferHeaderSummary(c, fmt.Sprintf(locales.T("forwardActiveCount"), count))
				} else {
					uikit.TransferHeaderSummary(c, locales.T("messageDisconnected"))
				}
				uikit.TransferAction(c, "forward-new", locales.T("forwardNew"), plusIcon, !connected).
					OnClick(func() { a.openForwardDialog(session, groupID, nil, forwardEdit) })
				uikit.TransferAction(c, "forward-hide", locales.T("forwardHide"), closeIcon, false).
					OnClick(func() { a.forwardUI.visible = false })
			})
			if len(rows) == 0 {
				uikit.TransferDockEmpty(c, locales.T("forwardEmpty"))
				return
			}
			viewport := ui.Box(c).Fill().MinHeight(0).Clip()
			viewport.Children(func() {
				scroll := ui.Scroll(c).Fill().TrackScroll(&a.forwardUI.scroll).Children(func() {
					for i, row := range rows {
						a.forwardDockRow(c.Key(row.Rule.ID), session, groupID, connected, row, width, i%2 == 1)
					}
				})
				uikit.Scrollbars(c, viewport, scroll, &a.forwardUI.scroll, uikit.ScrollbarProps{
					Label: locales.T("forwardTitle"), State: &a.forwardUI.bar,
				})
			})
		})
	})
}

func forwardRuleKindLabel(rule sshForwardRule) string {
	if rule.SOCKS {
		return locales.T("forwardSOCKS")
	}
	return locales.T("forwardLocal")
}

func forwardRuleTitle(rule sshForwardRule) string {
	if rule.Name != "" {
		return rule.Name
	}
	return forwardRuleKindLabel(rule)
}

func forwardSnapshotDetail(row svcconn.ForwardSnapshot) (string, uikit.Tone) {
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

func (a *app) forwardDockRow(c *ui.Context, session *remoteSession, groupID string, connected bool, row svcconn.ForwardSnapshot, width float32, zebra bool) {
	t := theme.Current()
	motion := a.motion(c)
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
			if compact {
				sub = row.Rule.LocalAddress() + " · " + address
				if detail != "" {
					sub = detail
				}
			}
			text := uikit.Text(c, sub, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary, Mono: compact}).SingleLine().Ellipsis("…")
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
		} else if row.Status == svcconn.ForwardListening {
			status, statusTone = locales.T("forwardListening"), uikit.ToneSuccess
		}
		uikit.Badge(c, status, uikit.BadgeProps{Dot: true, Tone: statusTone})
		a.forwardRowActions(c, session, groupID, connected, row, motion)
	})
}

func (a *app) forwardRowActions(c *ui.Context, session *remoteSession, groupID string, connected bool, row svcconn.ForwardSnapshot, motion uikit.MotionMode) {
	listening := row.Status == svcconn.ForwardListening
	uikit.TransferAction(c, "copy", locales.T("forwardCopyAddress"), uikit.IconSVG(uikit.IconCopy), !listening).OnClick(func() {
		value := row.Rule.LocalAddress()
		if row.Rule.SOCKS {
			value = (&url.URL{Scheme: "socks5", Host: value}).String()
		}
		if err := mygo.Clipboard.Write(transfer.TextData(value)); err != nil {
			uikit.Toast(c, uikit.ToastProps{
				ID: "forward-copy-address", Tone: uikit.ToneDanger, Title: locales.ErrorText(err),
			})
			return
		}
		uikit.Toast(c, uikit.ToastProps{
			ID: "forward-copy-address", Tone: uikit.ToneSuccess, Title: locales.Key("messageCopied"),
		})
	})
	uikit.TransferAction(c, "test", locales.T("forwardTestTarget"), activityIcon, !listening || row.Testing).
		OnClick(func() {
			if row.Rule.SOCKS {
				rowCopy := row
				a.openForwardDialog(session, groupID, &rowCopy, forwardTest)
			} else {
				a.testForward(groupID, row.Rule.ID, "")
			}
		})
	if listening {
		uikit.TransferAction(c, "stop", locales.T("forwardStop"), uikit.IconSVG(uikit.IconPause), false).OnClick(func() {
			a.stopForward(groupID, row.Rule.ID)
		})
	} else {
		uikit.TransferAction(c, "start", locales.T("forwardStart"), uikit.IconSVG(uikit.IconPlay), !connected).
			OnClick(func() { a.startForward(groupID, row.Rule, row.Saved) })
	}
	menu := uikit.TransferAction(c, "options", locales.T("forwardRuleOptions"), moreIcon, listening)
	uikit.MenuOn(c, menu, []uikit.MenuEntry{
		{ID: "edit", Label: locales.T("forwardEdit"), Icon: uikit.IconEdit, Disabled: !connected,
			OnChoose: func() {
				rowCopy := row
				a.openForwardDialog(session, groupID, &rowCopy, forwardEdit)
			}},
		{ID: "delete", Label: locales.T("forwardDelete"), Icon: uikit.IconTrash, Danger: true,
			OnChoose: func() {
				rowCopy := row
				a.openForwardDialog(session, groupID, &rowCopy, forwardDelete)
			}},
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
	endpoint   host
	row        *svcconn.ForwardSnapshot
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

func (a *app) openForwardDialog(session *remoteSession, groupID string, row *svcconn.ForwardSnapshot, action forwardDialogAction) {
	d := &forwardDialog{
		action: action, groupID: groupID, endpoint: session.endpoint, row: row, target: "127.0.0.1",
		listen:  defaultForwardListenHost,
		canSave: !session.temporary && a.forwardingHost(session.endpoint) >= 0,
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
	a.forwardUI.dialog = d
}

func (a *app) sshForwardDialog(c *ui.Context) {
	d := a.forwardUI.dialog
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
	p := theme.Current()
	open, submitted := true, false
	props := uikit.ModalProps{
		Title: title, Width: p.Size.CredentialModal, Controller: &d.modal,
		Disabled: d.busy, Motion: a.motion(c),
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
		props.Header = func(uikit.ModalParts) { forwardRuleHeader(c, title, d.endpoint.name) }
	}
	result := uikit.Modal(c.Key("ssh-forward-dialog").Key(d), &open, props, func(parts uikit.ModalParts) {
		fields := func() {
			if d.action == forwardDelete {
				uikit.Text(c, forwardRuleTitle(d.row.Rule), uikit.TextProps{})
			} else {
				a.forwardFields(c, d)
			}
			if !d.err.Empty() {
				uikit.FieldMessage(c, d.err.String(), uikit.FieldMessageProps{Tone: uikit.ToneDanger})
			}
		}
		if d.action == forwardEdit {
			a.forwardRuleForm(c, d, parts, fields)
			return
		}
		uikit.ModalBody(c).Children(func() {
			uikit.Text(c, d.endpoint.name, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
			fields()
		})
	})
	if (submitted || result.Submit && d.action != forwardDelete) && !d.busy && !result.Closing && !result.Dismissed {
		a.submitForwardDialog(d)
	}
	if result.Dismissed {
		a.forwardUI.dialog = nil
	}
}

func forwardRuleHeader(c *ui.Context, title, hostName string) {
	t := theme.Current()

	ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).
		Gap(12).AlignItems(ui.Center).Children(func() {
		uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
			uikit.Icon(c, routeIcon, uikit.IconProps{}).TextColor(uikit.Color(t.Color.Text.Strong))
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).PaddingEnd(t.Size.ControlMd).Children(func() {
			uikit.Text(c, title, uikit.TextProps{Style: uikit.TextTitle}).SingleLine().Ellipsis("…")
			uikit.Text(c, hostName, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine().Ellipsis("…")
		})
	})
}

func (a *app) forwardRuleForm(c *ui.Context, d *forwardDialog, parts uikit.ModalParts, fields func()) {
	modalScrollBody(c, parts, "forward-form-scroll", &d.scroll, locales.T("forwardTitle"), func() {
		ui.Column(c).FillWidth().Shrink(0).Padding(0, 24, 8, 24).Children(func() {
			uikit.Segmented(c.Key("forward-kind"), &d.kind, []uikit.SegItem{
				{Label: locales.T("forwardLocal"), IconSVG: routeIcon},
				{Label: locales.T("forwardSOCKS"), IconSVG: globeIcon},
			}, uikit.SegmentedProps{Label: locales.T("forwardType"), Fill: true, Cards: true, SelectedIconTone: uikit.ToneAccent, Motion: a.motion(c)}).Disabled(d.busy)
		})
		uikit.FormSection(c, "", fields).Padding(8, 24, 16, 24)
	})
}

func (a *app) forwardFields(c *ui.Context, d *forwardDialog) {
	motion := a.motion(c)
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
		row := theme.Current()
		ui.Box(c).FillWidth().PaddingStart(row.Size.FormLabel + 12).Children(func() {
			uikit.Checkbox(c, &d.saved, locales.T("forwardSaveHost"), uikit.CheckProps{Disabled: d.busy || a.catalogSaving, Motion: motion})
		})
	}
}

func (a *app) forwardGroupLive(groupID string) bool {
	if a.core == nil || groupID == "" {
		return false
	}
	services, ok := a.core.Conn().ShellServices(svcconn.ScopeTerminal, groupID)
	return ok && services != nil && services.Context().Err() == nil
}

func (a *app) submitForwardDialog(d *forwardDialog) {
	d.err = locales.Text{}
	if d.action == forwardDelete {
		a.commitForwardDialog(d, nil)
		return
	}
	if !a.forwardGroupLive(d.groupID) {
		d.err = locales.Key("forwardNeedsSSH")
		return
	}
	targetPort, _ := strconv.Atoi(strings.TrimSpace(d.targetPort))
	if d.action == forwardTest {
		address, err := sshclient.ForwardTarget(d.target, targetPort)
		if err != nil {
			d.err = locales.Key("forwardInvalidTarget")
			return
		}
		a.testForward(d.groupID, d.row.Rule.ID, address)
		d.modal.Close()
		return
	}
	port, _ := strconv.Atoi(strings.TrimSpace(d.port))
	rule := &sshForwardRule{
		Name: strings.TrimSpace(d.name), ListenHost: strings.TrimSpace(d.listen), LocalPort: port, SOCKS: d.kind == 1,
	}
	if rule.ListenHost == "" {
		d.err = locales.Key("forwardInvalidListenHost")
		return
	}
	bind, err := rule.BindAddress()
	if err != nil {
		d.err = locales.ErrorText(err)
		return
	}
	rule.ListenHost = bind.Addr().String()
	if !rule.SOCKS {
		address, err := sshclient.ForwardTarget(d.target, targetPort)
		if err != nil {
			d.err = locales.Key("forwardInvalidTarget")
			return
		}
		targetHost, _, err := net.SplitHostPort(address)
		if err != nil {
			d.err = locales.Key("forwardInvalidTarget")
			return
		}
		rule.TargetHost, rule.TargetPort = targetHost, targetPort
	}
	if _, err := rule.Target(); err != nil {
		d.err = locales.ErrorText(err)
		return
	}
	if d.row == nil {
		rule.ID = newSessionID()
	} else {
		rule.ID = d.row.Rule.ID
	}
	a.commitForwardDialog(d, rule)
}

func (a *app) commitForwardDialog(d *forwardDialog, rule *sshForwardRule) {
	var before, after *sshForwardRule
	if d.row != nil && d.row.Saved {
		r := d.row.Rule
		before = &r
	}
	if rule != nil && d.saved && d.canSave {
		after = rule
	}
	apply := func(err error) {
		d.busy = false
		if err != nil {
			d.err = locales.ErrorText(err)
			return
		}
		d.modal.Close()
		if !a.forwardGroupLive(d.groupID) {
			return
		}
		if d.row != nil {
			if rule == nil {
				_ = a.core.Conn().RemoveForward(svcconn.ScopeTerminal, d.groupID, d.row.Rule.ID)
			} else {
				_ = a.core.Conn().SetForwardRule(svcconn.ScopeTerminal, d.groupID, *rule, after != nil)
			}
			return
		}
		a.startForward(d.groupID, *rule, after != nil)
	}
	if before == nil && after == nil {
		apply(nil)
		return
	}
	d.busy = true
	a.persistForward(d.endpoint, before, after, apply)
}
