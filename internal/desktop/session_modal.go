package desktop

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

var (
	sessionKeyIcon   = uikit.IconSVG(uikit.IconKey)
	sessionAlertIcon = uikit.IconSVG(uikit.IconAlertCircle)
	sessionCheckIcon = uikit.IconSVG(uikit.IconCheckCircle)
)

func (a *app) hostDialog(c *ui.Context) {
	page := a.page()
	d := &page.draft
	if d.deleting {
		requested := false
		result := uikit.Modal(c.Key("delete-site-dialog"), &page.addHostOpen, uikit.ModalProps{
			Controller:      &d.modal,
			DismissDisabled: d.saving,
			Title:           locales.Named("sessionDeleteTitle", "name", d.name), Compact: true,
			Width: theme.Current().Size.HostDialogWidth, Motion: a.motion(c),
		}, func(parts uikit.ModalParts) {
			requested = a.deleteSiteDialogContents(c, parts)
		})
		if !d.saving && !result.Closing && (requested || result.Submit) {
			a.confirmDeleteSite()
		}
		if result.Dismissed {
			profileID, viewTransfers := d.deleteProfileID, d.viewDeleteTransfers
			page.draft = hostDraft{}
			if viewTransfers {
				a.recoverTransferTabs(c, a.siteTransfers(profileID))
			}
		}
		return
	}
	if d.errors == nil {
		d.initState()
	}
	if d.agentResults != nil {
		select {
		case result := <-d.agentResults:
			d.agentCount, d.agentError, d.agentResults = result.count, result.err, nil
		default:
			c.After(theme.Current().Motion.Duration.Focus)
		}
	}
	if d.testResults != nil {
		select {
		case result := <-d.testResults:
			d.cancelTest()
			d.testResult = &result
			d.testVisible = true
		default:
			c.After(theme.Current().Motion.Duration.Focus)
		}
	}
	t := theme.Current()

	d.submitted = false
	dialog := uikit.Modal(c.Key(d.generation), &page.addHostOpen, uikit.ModalProps{
		Title: a.sessionDraftTitle(d), Disabled: d.saving, Dirty: d.dirty(),
		Controller: &d.modal, Motion: a.motion(c),
		CloseKey: "session-close", CloseLabel: locales.T("messageCloseSessionSettings"),
		Header: func(uikit.ModalParts) { a.sessionDraftHeader(c, d) },
	}, func(parts uikit.ModalParts) {
		panel, bounds := parts.Panel, parts.Bounds
		noticeHeight := float32(0)
		if count := a.draftOpenTabs(d); count > 0 {
			// Banner fills its parent's content width. Inset that content with
			// padding rather than adding margins outside an already full width.
			notice := ui.Box(c).FillWidth().MinWidth(0).Shrink(0).
				Padding(0, 24, 12, 24).Children(func() {
				uikit.Banner(c, locales.Named("sessionOpenTabsNotice", "count", count), uikit.BannerProps{Icon: infoIcon})
			})
			noticeHeight = notice.LayoutBounds().H
		}
		headerHeight := 18 + t.Size.ModalIconTile + 14
		footerHeight := 14 + t.Size.Control + 16
		formScroll := ui.Scroll(c).Key("session-form-scroll").FillWidth().MinHeight(0).Shrink(1).
			MaxHeight(bounds.MaxHeight - headerHeight - footerHeight - noticeHeight).TrackScroll(&d.scroll).Children(func() {
			if d.files {
				a.sessionProtocolPicker(c, d)
			}
			uikit.FormSection(c, "", func() { a.sessionDraftFields(c, d, parts.RequestDismiss) }).
				Padding(8, 24, 16, 24)
			a.sessionAdvanced(c, d)
		})
		a.sessionDraftFooter(c, d, parts.RequestDismiss)
		uikit.Scrollbars(c, panel, formScroll, &d.scroll, uikit.ScrollbarProps{Label: locales.T("messageSessionFormScrollbar")})
		if !d.closing && !d.saving {
			if panel.OverlayShortcut(ui.Cmd, ui.KeyS) {
				a.saveSessionDraft(c, d, false)
			}
			if panel.OverlayShortcut(ui.Cmd, ui.KeyT) {
				a.startDraftTest(c, d)
			}
			if d.submitted || panel.OverlayShortcut(0, ui.KeyEnter) {
				a.saveSessionDraft(c, d, true)
			}
		}
	})
	if dialog.DismissCanceled {
		d.afterClose = nil
	}
	if dialog.Submit && !d.saving && !d.closing {
		a.saveSessionDraft(c, d, true)
	}
	if dialog.Closing && !d.closing {
		a.closeSessionDraft(d)
	}
	if dialog.Dismissed && d.afterClose != nil {
		afterClose := d.afterClose
		d.afterClose = nil
		afterClose()
		c.Invalidate()
	}
}

func (a *app) sessionDraftTitle(d *hostDraft) string {
	if d.editing {
		return locales.T("messageEditSession2")
	}
	if d.files {
		return locales.T("messageNewFtpSftpSession")
	}
	return locales.T("messageNewSshSession")
}

func (a *app) sessionDraftHeader(c *ui.Context, d *hostDraft) {
	t := theme.Current()

	ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).
		Gap(12).AlignItems(ui.Center).Children(func() {
		uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
			if d.files {
				protocol := theme.Current()
				icon, fg, bg := folderLockIcon, protocol.Color.Protocol.SftpGlyph, protocol.Color.Protocol.SftpBg
				if d.protocol == "FTP" {
					icon, fg, bg = folderIcon, protocol.Color.Protocol.FtpGlyph, protocol.Color.Protocol.FtpBg
				}
				ui.Box(c).Key("protocol-header-" + d.protocol).Fill().Radius(t.Radius.RailButton).Background(uikit.Color(bg)).Center().
					Transition(ui.ElementTransition{Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}).
					Children(func() { uikit.Icon(c, icon, uikit.IconProps{}).TextColor(uikit.Color(fg)) })
			} else if style, ok := a.draftSystemStyle(d); ok {
				ui.Box(c).Fill().Radius(t.Radius.RailButton).Background(uikit.Color(t.OSLogoBg(style.color))).Center().Children(func() {
					ui.Image(c, style.icon).Size(t.Size.OsGlyph, t.Size.OsGlyph).TextColor(uikit.Color(uikit.OSLogoInk(style.color)))
				})
			} else {
				uikit.Icon(c, terminalIcon, uikit.IconProps{}).TextColor(uikit.Color(t.Color.Text.Strong))
			}
		})
		ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(2).PaddingEnd(t.Size.ControlMd).Children(func() {
			uikit.Text(c, a.sessionDraftTitle(d), uikit.TextProps{Style: uikit.TextTitle}).SingleLine()
			subtitle := locales.T("messageTerminalSessionAppearsUnderSessionsAfterSaving")
			if d.files {
				subtitle = locales.T("messageFileTransferSessionAppearsUnderSitesAfterSaving")
			}
			if d.editing {
				if h, ok := a.hostByID(d.id); ok {
					subtitle = h.name + " · " + d.protocol
				}
			}
			uikit.Text(c, subtitle, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine()
		})
	})
}

func (a *app) sessionProtocolPicker(c *ui.Context, d *hostDraft) {
	selected := 0
	if d.protocol == "FTP" {
		selected = 1
	}
	before := selected
	ui.Column(c).FillWidth().Shrink(0).Padding(0, 24, 8, 24).Children(func() {
		uikit.Segmented(
			c.Key("file-protocol"),
			&selected,
			[]uikit.SegItem{
				{Label: "SFTP", IconSVG: folderLockIcon, Detail: locales.T("messageEncryptedTransferOverSsh")},
				{Label: "FTP", IconSVG: folderIcon, Detail: locales.T("messageClassicFtpWithOptionalTls")},
			},
			uikit.SegmentedProps{
				Motion:           a.motion(c),
				Label:            locales.T("messageProtocol"),
				Fill:             true,
				Cards:            true,
				SelectedIconTone: uikit.ToneAccent,
			},
		)
	})
	if before != selected {
		a.setModalAdvancedOpen(strings.ToLower(d.protocol), d.advanced)
		d.changeProtocol([]string{"SFTP", "FTP"}[selected])
		d.advanced = a.modalAdvancedOpen(strings.ToLower(d.protocol))
	}
}

func (a *app) sessionField(c *ui.Context, d *hostDraft, key, label, description string, content func() ui.Element) {
	parts := uikit.FormRow(c, label, uikit.FormRowProps{Key: key}, content)
	// The fixed label leaves the rest of the row to the body. It does not
	// need to measure the natural width of its controls to claim that space.
	parts.Body.Basis(0).Children(func() {
		if description != "" {
			uikit.FieldMessage(c, description, uikit.FieldMessageProps{})
		}
		message := d.errors[key]
		if key == "host" && message.Empty() {
			message = d.errors["port"]
		}
		if !message.Empty() {
			uikit.FieldMessage(c, message.String(), uikit.FieldMessageProps{Tone: uikit.ToneDanger})
		}
	})
}

func (a *app) sessionInput(c *ui.Context, d *hostDraft, key, label string, value *string, mono bool) ui.Element {
	if d.handles[key] == nil {
		d.handles[key] = &ui.Handle{}
	}
	props := uikit.InputProps{Label: label, Handle: d.handles[key], Mono: mono, DeferStyle: true, Disabled: key == "anonymous"}
	var e ui.Element
	if key == "port" {
		e = uikit.PortInput(c.Key(key), value, props)
	} else {
		e = uikit.Input(c.Key(key), value, props)
	}
	e.FillWidth().MinWidth(0)
	return a.sessionInputState(d, key, value, e)
}

func (a *app) sessionInputState(d *hostDraft, key string, value *string, e ui.Element) ui.Element {
	if key == "name" {
		e.AutoFocus()
		if d.editing && !d.selectedName {
			e.SetTextSelection(0, utf8.RuneCountInString(*value))
			d.selectedName = true
		}
	}
	if e.Changed() {
		d.changed(key)
		if key == "password" {
			d.passwordChanged = true
		}
		if key == "passphrase" {
			d.passphraseChanged = true
		}
		if key == "port" {
			d.portEdited = true
			if *value != "" {
				d.errors[key] = a.draftError(d, key)
			}
		}
	}
	if d.focused[key] && !e.Focused() {
		if key == "port" && *value == "" {
			d.portEdited = false
			*value = strconv.Itoa(d.defaultPort())
		}
		d.errors[key] = a.draftError(d, key)
	}
	d.focused[key] = e.Focused()
	uikit.StyleFormControl(e, d.errors[key].String())
	if e.Submitted() {
		d.submitted = true
	}
	return e
}

func (a *app) sessionDraftFields(c *ui.Context, d *hostDraft, dismiss func()) {
	t := theme.Current()
	a.sessionField(c, d, "name", locales.T("commonName"), "", func() ui.Element {
		return a.sessionInput(c, d, "name", locales.T("commonName"), &d.name, false).Placeholder(locales.T("messageOptionalDefaultsToHostname"))
	})
	a.sessionField(c, d, "host", locales.T("messageHost"), "", func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input = a.sessionInput(c, d, "host", locales.T("messageHost"), &d.address, true).Basis(0).Grow(1).Placeholder(locales.T("messageHostnameOrIp"))
			ui.Text(c, locales.T("messagePort")).Shrink(0).FontSize(t.Font.Size.Body).TextColor(uikit.Color(t.Color.Text.Muted))
			a.sessionPortInput(c, d)
		})
		return input
	})
	a.sessionField(c, d, "user", locales.T("messageUsername"), "", func() ui.Element {
		if d.auth == "anonymous" {
			anonymous := "anonymous"
			return a.sessionInput(c, d, "anonymous", locales.T("messageUsername"), &anonymous, true)
		} else {
			return a.sessionInput(c, d, "user", locales.T("messageUsername"), &d.user, true).Placeholder("root")
		}
	})
	a.sessionField(c, d, "auth", locales.T("messageAuthenticationMethod"), "", func() ui.Element {
		values, labels := []string{"password", "key", "agent"}, []string{locales.T("commonPassword"), locales.T("messagePrivateKeys"), "Agent"}
		if d.protocol == "FTP" {
			values, labels = []string{"password", "anonymous"}, []string{locales.T("commonPassword"), locales.T("messageAnonymous")}
		}
		index := slices.Index(values, d.auth)
		input := uikit.Segmented(
			c.Key("auth"),
			&index,
			uikit.SegmentItems(labels),
			uikit.SegmentedProps{Motion: a.motion(c), Label: locales.T("messageAuthenticationMethod")},
		)
		if input.Changed() {
			d.auth = values[index]
			d.changed("auth")
		}
		return input
	})
	transition := a.sessionCollapseTransition(c)
	if d.auth != "anonymous" {
		ui.Column(c).Key("auth-" + d.auth).FillWidth().Gap(12).Transition(transition).Children(func() {
			switch d.auth {
			case "password":
				a.sessionPasswordField(c, d, "password", locales.T("commonPassword"), locales.T("messageSaveInSystemCredentialStore"), &d.password)
			case "key":
				a.sessionField(c, d, "key", locales.T("messagePrivateKeys"), "", func() ui.Element {
					var input ui.Element
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						input = a.sessionKeySelect(c, d)
						uikit.Button(c, locales.T("messageManage"), uikit.ButtonProps{Size: uikit.SizeSm}).Shrink(0).OnClick(func() { d.afterClose = a.openCredentialSettings; dismiss() })
					})
					return input
				})
				a.sessionPasswordField(c, d, "passphrase", locales.T("messagePassphrase"), "", &d.passphrase)
			case "agent":
				if !d.listedAgent {
					results := make(chan sessionAgentResult, 1)
					d.agentResults = results
					a.sshWorkers.Go(func() { count, err := agentState(); results <- sessionAgentResult{count: count, err: err} })
					d.listedAgent = true
				}
				a.sessionField(c, d, "agent", "Agent", "", func() ui.Element {
					if d.agentResults != nil {
						return uikit.Text(c, locales.T("messageCheckingSshAgent"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
					}
					color, icon, text := t.Color.Success.Text, sessionCheckIcon, locales.Named("keysAgentDetectedCount", "count", d.agentCount)
					if d.agentError != nil {
						color, icon, text = t.Color.Warning.Text, sessionAlertIcon, locales.T("messageSshAgentNotDetectedSshAuthSock")
					}
					return ui.Row(c).Height(t.Size.Control).Gap(6).AlignItems(ui.Center).Children(func() {
						uikit.Icon(c, icon, uikit.IconProps{Size: uikit.SizeSm}).TextColor(uikit.Color(color))
						uikit.Text(c, text, uikit.TextProps{Style: uikit.TextSmall}).TextColor(uikit.Color(color))
					})
				})
			}
		})
	}

	a.sessionField(c, d, "gateway", locales.T("messageConnectionGateway"), "", func() ui.Element {
		input := uikit.Select(c, &d.gateway, a.hostGatewayOptions(d), uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageConnectionGateway")})
		if input.Changed() {
			d.changed("gateway")
		}
		return input
	})
	a.sessionField(c, d, "group", locales.T("messageGroup"), "", func() ui.Element {
		if d.creatingGroup {
			return a.sessionInput(c, d, "group", locales.T("messageNewGroup"), &d.newGroup, false).Placeholder(locales.T("messageNewGroupName"))
		}
		options := append(a.groupNames(), locales.T("messageNewGroup2"))
		previous := d.group
		input := uikit.Select(c, &d.group, uikit.StringOptions(options), uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageGroup")})
		if input.Changed() {
			if d.group == locales.T("messageNewGroup2") {
				d.group = previous
				d.creatingGroup = true
			}
			d.changed("group")
		}
		return input
	})
}

func (a *app) sessionPortInput(c *ui.Context, d *hostDraft) {
	t := theme.Current()

	ui.Box(c).Key("port-field").Width(t.Size.FormLabel).Height(t.Size.Control).Shrink(0).Children(func() {
		input := a.sessionInput(c, d, "port", locales.T("messagePort"), &d.port, true)
		if input.Focused() || d.portEdited {
			return
		}
		// TextInput keeps keyboard editing. Its unfocused text is painted by
		// Text so automatic protocol/TLS updates can crossfade independently.
		input.TextColor(ui.Transparent)
		animation := uikit.Tween(t.Motion.Duration.Focus)
		// The editor's content starts after both its border and padding.
		// This overlay is a sibling, so include that border in its own inset.
		inset := 9 + t.Size.Divider
		ui.Row(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(0, inset).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Text(c, d.port).Role(ui.RoleNone).Font(t.Font.Family.Mono).FontSize(t.Size.InputMonoSize).LetterSpacing(t.Font.Tracking.InputMono).
				FixedLineHeight(t.Font.LineHeight.Input).TextColor(uikit.Color(t.Color.Text.Primary)).SingleLine().PassThrough().ContentTransition(ui.ContentTransition{Animation: &animation})
		})
	})
}

func (a *app) sessionPasswordField(c *ui.Context, d *hostDraft, key, label, description string, value *string) {
	a.sessionField(c, d, key, label, description, func() ui.Element {
		if d.handles[key] == nil {
			d.handles[key] = &ui.Handle{}
		}
		parts := uikit.PasswordInput(c, value, uikit.InputProps{
			Label: label, Handle: d.handles[key], Mono: true, DeferStyle: true,
		})
		input := a.sessionInputState(d, key, value, parts.Input)
		savedPassword := key == "password" && d.passwordSaved && !d.passwordChanged
		if savedPassword && !input.Composing() {
			p := theme.Current()
			// Native placeholders use muted text; paint the saved marker in the input's style.
			parts.Root.Children(func() {
				ui.Row(c).Key("saved-password-mask").Absolute().Top(0).Right(p.Size.Control).Bottom(0).
					Left(9 + p.Size.Divider).AlignItems(ui.Center).PassThrough().Children(func() {
					ui.Text(c, "••••••••••").Role(ui.RoleNone).Font(p.Font.Family.Mono).
						FontSize(p.Size.InputMonoSize).LetterSpacing(p.Font.Tracking.InputMono).FixedLineHeight(p.Font.LineHeight.Input).
						TextColor(uikit.Color(p.Color.Text.Primary)).SingleLine().PassThrough()
				})
			})
		}
		if key == "passphrase" {
			input.Placeholder(locales.T("messagePrivateKeyPassphraseLeaveBlankIfNone"))
		}
		return input
	})
}

func (a *app) sessionKeySelect(c *ui.Context, d *hostDraft) ui.Element {
	previous := d.keyID
	if d.handles["key"] == nil {
		d.handles["key"] = &ui.Handle{}
	}
	options := make([]uikit.Option[string], 0, len(a.keys)+2)
	options = append(options, uikit.Option[string]{Value: "", Label: locales.T("messageSelectAPrivateKey"), Disabled: true})
	for _, key := range a.keys {
		options = append(options, uikit.Option[string]{Value: key.ID, Label: key.Name,
			Detail: key.Type + " · " + abbreviateFingerprint(key.Fingerprint)})
	}
	options = append(options, uikit.Option[string]{Value: "__import__", Label: locales.T("messageImportPrivateKey2")})
	input := uikit.Select(c.Key("private-key"), &d.keyID, options, uikit.SelectProps{
		Motion: a.motion(c),
		Label:  locales.T("messagePrivateKeys"), Placeholder: locales.T("messageSelectAPrivateKey"), Handle: d.handles["key"], Error: d.errors["key"].String(),
		Leading: func() {
			uikit.Icon(c, sessionKeyIcon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneTertiary}).PassThrough()
		},
	})
	if previous != d.keyID {
		if d.keyID == "__import__" {
			d.keyID = previous
			a.choosePrivateKey()
		}
		d.changed("key")
	}
	return input
}

func abbreviateFingerprint(value string) string {
	if len(value) <= 24 {
		return value
	}
	return value[:16] + "…" + value[len(value)-4:]
}

func (a *app) sessionCollapseTransition(c *ui.Context) ui.ElementTransition {
	if a.reduceMotion(c) {
		return ui.ElementTransition{Duration: theme.Current().Motion.Duration.Collapse, Enter: &ui.Motion{}, Exit: &ui.Motion{}}
	}
	return ui.ElementTransition{Duration: theme.Current().Motion.Duration.Collapse, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true}}
}

func (a *app) sessionDraftFooter(c *ui.Context, d *hostDraft, dismiss func()) {

	uikit.ModalFooter(c).Children(func() {
		disabled := strings.TrimSpace(d.address) == ""
		uikit.Button(c, locales.T("messageTestConnection"), uikit.ButtonProps{Disabled: disabled || d.testResults != nil}).Padding(0, 12).Shrink(0).OnClick(func() { a.startDraftTest(c, d) })
		a.sessionTestResult(c, d)
		ui.Spacer(c)
		uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain}).Padding(0, 12).OnClick(dismiss)
		label := locales.T("messageSaveOnly")
		if d.editing {
			label = locales.T("commonSave")
		}
		uikit.Button(c, label, uikit.ButtonProps{Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() { a.saveSessionDraft(c, d, false) })
		uikit.Button(c, locales.T("messageSaveAndConnect"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() { a.saveSessionDraft(c, d, true) })
	})
}

func (a *app) sessionTestResult(c *ui.Context, d *hostDraft) {
	if d.testResult == nil && d.testResults == nil {
		return
	}
	state := uikit.TestState{Visible: d.testVisible}
	if d.testResults == nil {
		state.State = uikit.TestOK
		if d.testResult.Err != nil {
			state.State = uikit.TestFailed
		}
		state.Summary, state.Detail = d.testResult.Summary.String(), d.testResult.Detail.String()
		state.ID, state.Elapsed = fmt.Sprintf("%p", d.testResult), d.testResult.Elapsed
	}
	uikit.TestResult(c, &state, uikit.TestResultProps{Motion: a.motion(c),
		SuccessIcon: sessionCheckIcon, FailureIcon: sessionAlertIcon, InfoIcon: infoIcon})
}

func (a *app) chooseSessionDirectory(d *hostDraft) {
	if d.choosingDirectory {
		return
	}
	d.choosingDirectory = true
	generation := d.generation
	a.sshWorkers.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.window, Title: locales.T("messageChooseLocalDirectory"), Directory: true})
		mygo.RunOnMain(func() {
			if d.generation != generation {
				return
			}
			d.choosingDirectory = false
			if err != nil {
				a.terminalError = locales.Errf("messageChooseLocalDirectory2", err)
			} else if len(paths) > 0 {
				d.localDir = paths[0]
				d.changed("localDir")
			}
			if a.window != nil {
				a.window.Invalidate()
			}
		})
	})
}

type hostDraft struct {
	afterClose                                            func()
	credentialSource                                      *host
	name, address, user, port, group, system              string
	protocol, auth, keyID, password, passphrase           string
	gateway, keepalive, initCommand, termScheme, platform string
	healthCheck                                           string
	remoteDir, localDir, encoding, ftpMode, ftpTLS        string
	env                                                   []string
	envInput, newGroup                                    string
	id                                                    hostID
	deleteProfileID                                       string
	deleteError                                           locales.Text
	viewDeleteTransfers                                   bool
	editing, deleting, files, portEdited                  bool
	passwordChanged, passphraseChanged, passwordSaved     bool
	advanced, closing, selectedName, creatingGroup        bool
	modal                                                 uikit.ModalController
	errors                                                map[string]locales.Text
	focused                                               map[string]bool
	handles                                               map[string]*ui.Handle
	scroll                                                ui.ScrollState
	testCancel                                            context.CancelFunc
	testResults                                           <-chan connectionTestResult
	testResult                                            *connectionTestResult
	testVisible                                           bool
	choosingDirectory                                     bool
	listedAgent                                           bool
	agentCount                                            int
	agentError                                            error
	submitted                                             bool
	saving                                                bool
	agentResults                                          <-chan sessionAgentResult
	generation                                            string
	initialValues                                         [22]string
	initialEnv                                            []string
	initialPortEdited                                     bool
}

type sessionAgentResult struct {
	count int
	err   error
}

var environmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=.*$`)

func (a *app) startHostDraft() {
	page := a.page()
	page.draft.cancelTest()
	protocol := "SSH"
	if a.section == sectionFiles {
		protocol = "SFTP"
	}
	groups := a.catalogGroups()
	page.draft = hostDraft{
		port: "22", protocol: protocol, files: a.section == sectionFiles,
		auth: "password", keepalive: "30", healthCheck: "0", encoding: "UTF-8", ftpMode: "passive", ftpTLS: "explicit",
		creatingGroup: len(groups) == 0, advanced: a.modalAdvancedOpen(strings.ToLower(protocol)),
	}
	if len(groups) > 0 {
		page.draft.group = groups[0].name
	}
	if page.lastGroup != nil {
		page.draft.group = page.lastGroup.name
	}
	page.draft.initState()
	page.addHostOpen = true
}

func (a *app) startOtherProtocolDraft(id hostID) {
	h, ok := a.hostByID(id)
	if !ok {
		return
	}
	source := cloneHostEndpoint(h)
	target := sectionFiles
	if source.protocol == "sftp" {
		target = sectionSSH
	}
	a.switchSection(target)
	a.startHostDraft()
	d := &a.page().draft
	d.name, d.address, d.user = source.name, source.address, source.user
	d.port, d.system = strconv.Itoa(source.port), systems[source.os].name
	d.auth, d.keyID, d.gateway = source.session.Auth, source.session.KeyID, source.session.Gateway
	d.portEdited = source.session.PortEdited || source.port != d.defaultPort()
	d.passwordSaved = d.auth == "password" && source.session.PasswordSaved
	if d.passwordSaved {
		// Read the captured credential only when the user tests or saves the new profile.
		d.credentialSource = &source
	}
	d.initState()
}

func (a *app) startEditHostDraft(id hostID) {
	h, ok := a.hostByID(id)
	if !ok {
		return
	}
	a.closeSettings()
	page := a.page()
	page.draft.cancelTest()
	protocol := "SSH"
	if h.protocol != "" && h.protocol != "ssh" {
		protocol = "SFTP"
		if h.protocol == "ftp" {
			protocol = "FTP"
		}
	}
	d := hostDraft{
		id: id, editing: true, files: h.protocol != "" && h.protocol != "ssh", protocol: protocol,
		name: h.name, address: h.address, user: h.user, port: strconv.Itoa(h.port),
		system: systems[h.os].name, auth: h.session.Auth, keyID: h.session.KeyID,
		gateway: h.session.Gateway, passwordSaved: h.session.PasswordSaved, keepalive: "30", healthCheck: "0", encoding: "UTF-8", ftpMode: "passive", ftpTLS: "explicit",
	}
	if d.auth == "" {
		d.auth = "password"
	}
	for _, group := range a.catalogGroups() {
		if slices.Contains(group.hosts, id) {
			d.group = group.name
			break
		}
	}
	if p := h.session.SSH; p != nil && !d.files {
		d.keepalive, d.initCommand, d.termScheme = strconv.Itoa(p.KeepAlive), p.InitCommand, p.TermScheme
		d.healthCheck = strconv.Itoa(p.HealthCheck)
		d.platform = p.Platform
		d.env = slices.Clone(p.Env)
	}
	if p := h.session.Files; p != nil && d.files {
		d.remoteDir, d.localDir, d.encoding = p.RemoteDir, p.LocalDir, p.Encoding
		if d.encoding == "" {
			d.encoding = "UTF-8"
		}
		if p.FTPMode != "" {
			d.ftpMode = p.FTPMode
		}
		if p.FTPTLS != "" {
			d.ftpTLS = p.FTPTLS
		}
	}
	d.portEdited = h.session.PortEdited || h.port != d.defaultPort()
	d.advanced = a.modalAdvancedOpen(strings.ToLower(protocol)) || d.hasAdvanced()
	d.initState()
	page.draft, page.addHostOpen = d, true
}

func (d *hostDraft) initState() {
	d.errors, d.focused, d.handles = map[string]locales.Text{}, map[string]bool{}, map[string]*ui.Handle{}
	d.generation = newSessionID()
	d.initialValues, d.initialEnv, d.initialPortEdited = d.inputValues(), slices.Clone(d.env), d.portEdited
}

func (d *hostDraft) inputValues() [22]string {
	return [22]string{d.name, d.address, d.user, d.port, d.group, d.system,
		d.protocol, d.auth, d.keyID, d.gateway, d.keepalive, d.initCommand, d.termScheme, d.platform,
		d.remoteDir, d.localDir, d.encoding, d.ftpMode, d.ftpTLS, d.envInput, d.newGroup, d.healthCheck}
}

func (d *hostDraft) dirty() bool {
	return d.inputValues() != d.initialValues || !slices.Equal(d.env, d.initialEnv) ||
		d.portEdited != d.initialPortEdited || d.passwordChanged || d.passphraseChanged
}

func (d *hostDraft) defaultPort() int {
	if d.protocol == "FTP" {
		if d.ftpTLS == "implicit" {
			return 990
		}
		return 21
	}
	return 22
}

func (d *hostDraft) cancelTest() {
	if d.testCancel != nil {
		d.testCancel()
		d.testCancel = nil
	}
	d.testResults = nil
}

func (d *hostDraft) changed(field string) {
	d.cancelTest()
	d.testVisible = false
	delete(d.errors, field)
	if field == "protocol" || field == "auth" {
		delete(d.errors, "user")
	}
}

func (d *hostDraft) changeProtocol(protocol string) {
	d.protocol = protocol
	if !d.portEdited {
		d.port = strconv.Itoa(d.defaultPort())
	}
	if protocol == "FTP" && (d.auth == "key" || d.auth == "agent") || protocol != "FTP" && d.auth == "anonymous" {
		d.auth = "password"
	}
	d.changed("protocol")
}

func (d *hostDraft) hasAdvanced() bool {
	if d.files {
		return d.remoteDir != "" || d.localDir != "" || d.encoding != "UTF-8" || d.protocol == "FTP" && (d.ftpMode != "passive" || d.ftpTLS != "explicit")
	}
	return d.keepalive != "30" || d.healthCheck != "0" || d.initCommand != "" || d.termScheme != "" || len(d.env) > 0 || d.platform != ""
}

func (d *hostDraft) advancedSummary(a *app) string {
	if !d.hasAdvanced() {
		return locales.T("messageAllDefaults")
	}
	parts := []string{}
	if d.files {
		if d.remoteDir != "" {
			parts = append(parts, d.remoteDir)
		}
		if d.localDir != "" {
			parts = append(parts, locales.T("messageLocalDirectories"))
		}
		if d.encoding != "UTF-8" {
			parts = append(parts, d.encoding)
		}
		if d.protocol == "FTP" {
			parts = append(parts, map[string]string{"none": locales.T("messageUnencrypted"), "explicit": locales.T("messageExplicitTls"), "implicit": locales.T("messageImplicitTls")}[d.ftpTLS])
		}
	} else {
		if d.keepalive != "30" {
			parts = append(parts, locales.T("tcpKeepalive")+" "+d.keepalive+locales.T("messageS"))
		}
		if d.healthCheck != "0" {
			parts = append(parts, locales.T("sshHealthCheck")+" "+d.healthCheck+locales.T("messageS"))
		}
		if d.initCommand != "" {
			parts = append(parts, locales.T("messageInitialCommand"))
		}
		if d.termScheme != "" {
			parts = append(parts, strings.TrimPrefix(d.termScheme, "fixed:"))
		}
		if len(d.env) > 0 {
			parts = append(parts, locales.Named("sessionEnvironmentCount", "count", len(d.env)))
		}
		if d.platform != "" {
			parts = append(parts, platformDisplayName(hostinfo.Platform(d.platform)))
		}
	}
	return strings.Join(parts, " · ")
}

func (a *app) draftError(d *hostDraft, field string) locales.Text {
	switch field {
	case "host":
		h := strings.TrimSpace(d.address)
		if h == "" {
			return locales.Key("messageEnterAHost")
		}
		if !profile.ValidHost(h) {
			return locales.Key("messageInvalidHostFormat")
		}
	case "port":
		p, err := strconv.Atoi(d.port)
		if err != nil || p < 1 || p > 65535 {
			return locales.Key("messagePortMustBeBetweenAnd")
		}
	case "user":
		if strings.ContainsAny(d.user, "\r\n\x00") {
			return locales.Key("messageEnterAUsername")
		}
		if d.files && d.protocol == "FTP" && d.auth != "anonymous" && strings.TrimSpace(d.user) == "" {
			return locales.Key("messageEnterAUsername")
		}
	case "key":
		if d.auth == "key" && !slices.ContainsFunc(a.keys, func(k managedKey) bool { return k.ID == d.keyID }) {
			return locales.Key("messageSelectAPrivateKey")
		}
	case "keepalive":
		if !d.files {
			p, err := strconv.Atoi(d.keepalive)
			if err != nil || p < 0 || p > 3600 {
				return locales.Key("messageSeconds")
			}
		}
	case "healthCheck":
		if !d.files {
			interval, err := strconv.Atoi(d.healthCheck)
			if err != nil || interval < 0 || interval > 3600 {
				return locales.Key("sshHealthCheckInvalid")
			}
		}
	case "env":
		if !d.files {
			for _, v := range d.env {
				if !environmentPattern.MatchString(v) {
					return locales.Key("messageUseTheFormatKeyValue")
				}
			}
			if d.envInput != "" && !environmentPattern.MatchString(d.envInput) {
				return locales.Key("messageUseTheFormatKeyValue")
			}
		}
	case "name":
		if d.creatingGroup {
			return locales.Text{}
		}
		name := strings.TrimSpace(d.name)
		if name == "" {
			name = strings.TrimSpace(d.address)
		}
		for _, group := range a.catalogGroups() {
			if group.name == d.group {
				for _, id := range group.hosts {
					if h, ok := a.hostByID(id); ok && (!d.editing || id != d.id) && strings.EqualFold(name, h.name) {
						return locales.Key("messageASessionWithThisNameAlreadyExistsInThisGroup")
					}
				}
			}
		}
	case "group":
		if d.creatingGroup {
			if strings.TrimSpace(d.newGroup) == "" {
				return locales.Key("messageEnterAGroupName")
			}
			for _, group := range a.catalogGroups() {
				if strings.EqualFold(strings.TrimSpace(d.newGroup), group.name) {
					return locales.Key("messageThisGroupNameAlreadyExists")
				}
			}
		}
	}
	return locales.Text{}
}

func (a *app) validateDraft(d *hostDraft) bool {
	d.errors = map[string]locales.Text{}
	first := ""
	for _, field := range []string{"name", "host", "port", "user", "key", "group", "keepalive", "healthCheck", "env"} {
		if message := a.draftError(d, field); !message.Empty() {
			d.errors[field] = message
			if first == "" {
				first = field
			}
		}
	}
	if first != "" {
		if h := d.handles[first]; h != nil {
			h.Focus()
		}
		return false
	}
	return true
}

func (a *app) draftHost(d *hostDraft) host {
	h := host{os: linuxSystem}
	if d.editing {
		if existing, ok := a.hostByID(d.id); ok {
			h = existing
		}
	}
	h.name, h.address, h.user = strings.TrimSpace(d.name), profile.NormalizeHost(d.address), strings.TrimSpace(d.user)
	if h.name == "" {
		h.name = h.address
	}
	h.port, _ = strconv.Atoi(d.port)
	h.protocol = ""
	if d.files {
		h.protocol = strings.ToLower(d.protocol)
	}
	h.session.Auth, h.session.KeyID, h.session.PortEdited = d.auth, d.keyID, d.portEdited
	h.session.Gateway, h.session.GatewayRoute = d.gateway, nil
	if d.auth != "key" {
		h.session.KeyID = ""
	}
	if d.auth == "anonymous" {
		h.user = "anonymous"
	}
	previousSSH := h.session.SSH
	h.session.SSH, h.session.Files = nil, nil
	if d.files {
		h.session.Files = &fileOptions{RemoteDir: d.remoteDir, LocalDir: d.localDir, Encoding: d.encoding}
		if d.protocol == "FTP" {
			h.session.Files.FTPMode, h.session.Files.FTPTLS = d.ftpMode, d.ftpTLS
		}
	} else {
		keepalive, _ := strconv.Atoi(d.keepalive)
		healthCheck, _ := strconv.Atoi(d.healthCheck)
		env := slices.Clone(d.env)
		if d.envInput != "" {
			env = append(env, d.envInput)
		}
		h.session.SSH = &sshOptions{KeepAlive: keepalive, HealthCheck: healthCheck, InitCommand: d.initCommand, TermScheme: d.termScheme, Env: env, Platform: d.platform}
		if previousSSH != nil {
			h.session.SSH.Forwards = previousSSH.Forwards
		}
	}
	return h
}

func (a *app) startDraftTest(c *ui.Context, d *hostDraft) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || d.testResults != nil || !a.validateDraft(d) {
		return
	}
	h := a.draftHost(d)
	ep := endpointFromHost(h)
	route, err := a.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		d.testResult = &connectionTestResult{Summary: locales.Key("messageUnableToTestGateway"), Detail: locales.ErrorText(err), Err: err}
		d.testVisible = true
		return
	}
	var credSource *profile.Endpoint
	if d.auth == "password" && d.passwordSaved && !d.passwordChanged && d.credentialSource != nil {
		src := endpointFromHost(*d.credentialSource)
		credSource = &src
	}
	password := d.password
	passwordChanged := d.passwordChanged || !d.passwordSaved
	passphrase := d.passphrase
	passphraseEdited := d.passphraseChanged
	ctx, cancel := context.WithCancel(a.appCtx())
	results := make(chan connectionTestResult, 1)
	d.testCancel, d.testResults, d.testResult, d.testVisible = cancel, results, nil, true
	c.Announce(locales.T("messageConnecting"))
	a.sshWorkers.Go(func() {
		defer cancel()
		if a.core == nil {
			results <- connectionTestResult{Summary: locales.Key("messageUnableToReadSavedPassword"), Err: errAppUnavailable}
			return
		}
		spec := svcconn.EndpointSpec{
			ProfileID: ep.ID,
			Endpoint:  ep,
			Route:     route,
		}
		if d.auth == "password" {
			if credSource != nil {
				pw, err := a.catalogSvc().EndpointPassword(ctx, *credSource)
				if err != nil {
					results <- connectionTestResult{Summary: locales.Key("messageUnableToReadSavedPassword"), Detail: locales.ErrorText(err), Err: err}
					return
				}
				spec.TempPassword = &pw
			} else if passwordChanged {
				pw := password
				spec.TempPassword = &pw
			}
		}
		if d.auth == "key" && passphraseEdited {
			pp := passphrase
			spec.TempPassphrase = &pp
		}
		res := a.core.Conn().TestConnection(ctx, spec)
		results <- connectionTestFromConn(res)
	})
	c.AnimationFrame()
}

func (a *app) saveSessionDraft(c *ui.Context, d *hostDraft, connect bool) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || !a.validateDraft(d) {
		return
	}
	d.saving = true
	a.whenCatalogIdle(func() {
		if d.editing && !a.hasHost(d.id) {
			d.saving = false
			return
		}
		facts := a.draftHostFacts(d)
		h := a.draftHost(d)
		initializeSession(&h)
		ep := endpointFromHost(h)
		factsKey := ""
		if facts != nil {
			route, err := a.catalogSvc().CaptureGatewayRoute(ep)
			if err != nil {
				a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
				d.saving = false
				return
			}
			factsKey = svccatalog.HostFactsKey(route, ep)
		}
		if d.credentialSource != nil && d.auth == "password" && d.passwordSaved && !d.passwordChanged {
			sourceEP := endpointFromHost(*d.credentialSource)
			ctx := a.appCtx()
			a.sshWorkers.Go(func() {
				password, err := a.catalogSvc().EndpointPassword(ctx, sourceEP)
				a.dispatchUI(func() {
					if err != nil {
						a.persistenceNotice(locales.Fn("messageUnableToReadTheSourceSessionPassword"), err)
						d.saving = false
						return
					}
					a.commitSessionDraft(d, h, facts, factsKey, password, true, connect)
				})
			})
			return
		}
		a.commitSessionDraft(d, h, facts, factsKey, d.password, d.passwordChanged, connect)
	})
}

func (a *app) commitSessionDraft(d *hostDraft, h host, facts *hostinfo.Facts, factsKey, password string, passwordChanged, connect bool) {
	changes, err := a.prepareSessionSecrets(&h, password, passwordChanged, d.passphrase, d.passphraseChanged)
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveCredentials"), err)
		d.saving = false
		return
	}
	id := hostID(h.session.ID)
	ep := endpointFromHost(h)
	targetScope := scopeFromSection(sectionSSH)
	if d.files {
		targetScope = svccatalog.ScopeFiles
	}
	groupName := d.group
	if d.creatingGroup {
		groupName = strings.TrimSpace(d.newGroup)
	}
	a.commitCatalogSecretsAsync(changes, func() error {
		var groupID string
		if d.creatingGroup {
			grp, err := a.catalogSvc().UpsertGroup(targetScope, "", groupName)
			if err != nil {
				return err
			}
			groupID = grp.ID
		} else if existing := a.findGroupByName(sectionFromScope(targetScope), groupName); existing != nil {
			groupID = existing.stableID
		}
		if _, err := a.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep.ID, Endpoint: ep}, groupID); err != nil {
			return err
		}
		if groupID != "" {
			_ = a.catalogSvc().SetGroupCollapsed(groupID, false)
		}
		return nil
	}, func(err error) {
		d.saving = false
		if err != nil {
			a.persistenceNotice(locales.Fn("messageUnableToSaveSession"), err)
			return
		}
		if facts != nil {
			a.rememberHostFacts(factsKey, *facts)
		}

		a.page().query = ""
		a.closeSessionDraft(d)
		if connect {
			target := sectionSSH
			if d.files {
				target = sectionFiles
			}
			open := func() {
				a.switchSection(target)
				if target == sectionFiles {
					a.openNewFileHost(id)
				} else {
					a.openHost(id)
				}
			}
			if target != a.section {
				d.afterClose = open
			} else {
				open()
			}
		}
	})
}

func (a *app) closeSessionDraft(d *hostDraft) {
	d.cancelTest()
	d.password, d.passphrase = "", ""
	d.closing = true
	d.modal.Close()
}

func (a *app) draftOpenTabs(d *hostDraft) int {
	if !d.editing {
		return 0
	}
	n := 0
	for _, tab := range a.tabs.Items {
		if slices.ContainsFunc(tab.Root.Sessions(), func(s *remoteSession) bool { return s.host == d.id }) {
			n++
		}
	}
	for _, s := range a.fileSessions {
		if s.host == d.id {
			n++
		}
	}
	return n
}

func (d *hostDraft) schemeName() string {
	if d.termScheme == "" {
		return ""
	}
	return strings.TrimPrefix(d.termScheme, "fixed:")
}

func (a *app) sessionAdvanced(c *ui.Context, d *hostDraft) {
	trigger := uikit.Section(c, &d.advanced, uikit.SectionProps{
		Key: "advanced", Title: locales.T("messageAdvanced"), Summary: d.advancedSummary(a), Chevron: chevronIcon,
		Reduced: a.reduceMotion(c),
	}, func() {
		if d.files {
			a.sessionFileAdvanced(c, d)
		} else {
			a.sessionSSHAdvanced(c, d)
		}
	})
	if trigger.Changed() {
		a.setModalAdvancedOpen(strings.ToLower(d.protocol), d.advanced)
	}
}

func (a *app) sessionSSHAdvanced(c *ui.Context, d *hostDraft) {
	t := theme.Current()

	a.sessionField(c, d, "platform", locales.T("messageRemoteSystem"), "", func() ui.Element {
		options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDetectAutomatically")}}
		for _, platform := range hostinfo.Overrides {
			options = append(options, uikit.Option[string]{Value: string(platform), Label: platformDisplayName(platform)})
		}
		input := uikit.Select(c, &d.platform, options, uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageRemoteSystem")}).Width(t.Size.TransferProgressWidth)
		if input.Changed() {
			d.changed("platform")
		}
		return input
	})
	a.sessionField(c, d, "keepalive", locales.T("tcpKeepalive"), locales.T("tcpKeepaliveHelp"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input = a.sessionInput(c, d, "keepalive", locales.T("messageKeepaliveSeconds"), &d.keepalive, true).Width(t.Size.FormLabel).Shrink(0)
			uikit.Text(c, locales.T("messageSecondsDisablesKeepalive"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
		})
		return input
	})
	a.sessionField(c, d, "healthCheck", locales.T("sshHealthCheck"), locales.T("sshHealthCheckHelp"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input = a.sessionInput(c, d, "healthCheck", locales.T("sshHealthCheck"), &d.healthCheck, true).
				Width(t.Size.FormLabel).Shrink(0)
			uikit.Text(c, locales.T("sshHealthCheckDisabled"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
		})
		return input
	})
	a.sessionField(c, d, "command", locales.T("messageInitialCommand"), "", func() ui.Element {
		return a.sessionInput(c, d, "command", locales.T("messageInitialCommand"), &d.initCommand, true)
	})
	a.sessionField(
		c,
		d,
		"scheme",
		locales.T("messageTerminalColorScheme"),
		"",
		func() ui.Element { return a.sessionSchemeSelect(c, d) },
	)
	a.sessionField(
		c,
		d,
		"env",
		locales.T("messageEnvironmentVariables"),
		"",
		func() ui.Element { return a.sessionEnvironment(c, d) },
	)
}

func (a *app) sessionSchemeSelect(c *ui.Context, d *hostDraft) ui.Element {
	t := theme.Current()
	selected := d.schemeName()
	options := make([]uikit.Option[string], 0, len(termtheme.Names())+1)
	options = append(options, uikit.Option[string]{Value: "", Label: locales.T("messageUseGlobalSetting")})
	for _, name := range termtheme.Names() {
		scheme, ok := termtheme.Lookup(name)
		if !ok {
			continue
		}
		options = append(options, uikit.Option[string]{Value: name, Label: name, Leading: func() {
			ui.Box(c).Size(t.Size.IconSm, t.Size.IconSm).Radius(t.Radius.Chip).
				Background(uikit.Color(scheme.Background)).PassThrough()
		}})
	}
	props := uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageTerminalColorScheme")}
	if selected == "" {
		props.Detail = a.terminal.followLight + " / " + a.terminal.followDark
		props.Leading = func() {
			ui.Row(c).Shrink(0).PassThrough().Children(func() {
				for _, name := range []string{a.terminal.followLight, a.terminal.followDark} {
					if scheme, ok := termtheme.Lookup(name); ok {
						ui.Box(c).Size(6, t.Size.IconSm).Background(uikit.Color(scheme.Background)).PassThrough()
					}
				}
			})
		}
	}
	input := uikit.Select(c.Key("session-scheme"), &selected, options, props)
	if selected != d.schemeName() {
		d.termScheme = ""
		if selected != "" {
			d.termScheme = termtheme.Fixed(selected).String()
		}
		d.changed("scheme")
	}
	return input
}

func (a *app) sessionEnvironment(c *ui.Context, d *hostDraft) ui.Element {
	if d.handles["env"] == nil {
		d.handles["env"] = &ui.Handle{}
	}
	result := uikit.ChipInput(c, &d.env, uikit.ChipInputProps{
		Label: locales.T("messageEnvironmentVariableKeyValue"), Placeholder: "KEY=VALUE", Mono: true,
		PreserveCommas: true, CommitOnBlur: true, Handle: d.handles["env"], Draft: &d.envInput,
		Validate: func(value string) error {
			if !environmentPattern.MatchString(value) {
				return locales.Err("messageUseTheFormatKeyValue")
			}
			return nil
		},
	})
	if result.Changed {
		d.changed("env")
	}
	if result.Error != "" {
		d.errors["env"] = locales.Key("messageUseTheFormatKeyValue")
	}
	return result.Input
}

func (a *app) sessionFileAdvanced(c *ui.Context, d *hostDraft) {
	t := theme.Current()
	a.sessionField(c, d, "remoteDir", locales.T("messageRemoteDirectory"), locales.T("messageDirectoryOpenedAfterConnectingLeaveBlankForTheLoginDirectory"), func() ui.Element {
		return a.sessionInput(c, d, "remoteDir", locales.T("messageRemoteDirectory"), &d.remoteDir, true)
	})
	a.sessionField(c, d, "localDir", locales.T("messageLocalDirectories"), locales.T("messageOpenedWhenShowingTheLocalPaneLeaveBlankForTheDefaultInSettings"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			input = a.sessionInput(c, d, "localDir", locales.T("messageLocalDirectories"), &d.localDir, true).Basis(0).Grow(1)
			surface := *t
			surface.Size.ControlMd = t.Size.Control
			surface.Color.Surface.Control = t.Color.Surface.Control
			uikit.IconButton(c, folderIcon, uikit.IconButtonProps{Key: "choose-directory", Label: locales.T("messageChooseLocalDirectory"), Variant: uikit.IconFilled,
				Disabled: d.choosingDirectory, Surface: &surface}).
				Border(surface.Size.Divider, uikit.Color(surface.Color.Border.Control)).OnClick(func() { a.chooseSessionDirectory(d) })
		})
		return input
	})
	a.sessionField(c, d, "encoding", locales.T("messageFilenameEncoding"), "", func() ui.Element {
		input := uikit.Select(
			c,
			&d.encoding,
			uikit.StringOptions([]string{"UTF-8", "GBK", "GB18030", "Big5", "Shift_JIS", "EUC-KR", "ISO-8859-1"}),
			uikit.SelectProps{Motion: a.motion(c), Label: locales.T("messageFilenameEncoding")},
		).Width(t.Size.TransferProgressWidth)
		if input.Changed() {
			d.changed("encoding")
		}
		return input
	})
	if d.protocol == "FTP" {
		ui.Column(c).Key("ftp-options").FillWidth().Gap(12).Transition(a.sessionCollapseTransition(c)).Children(func() {
			a.sessionField(c, d, "ftpMode", locales.T("messageTransferMode"), "", func() ui.Element {
				selected := 0
				if d.ftpMode == "active" {
					selected = 1
				}
				input := uikit.Segmented(
					c,
					&selected,
					uikit.SegmentItems([]string{locales.T("messagePassivePasv"), locales.T("messageActivePort")}),
					uikit.SegmentedProps{Motion: a.motion(c), Label: locales.T("messageFtpMode")},
				)
				if input.Changed() {
					d.ftpMode = []string{"passive", "active"}[selected]
					d.changed("ftpMode")
				}
				return input
			})
			description := map[string]string{"none": locales.T("messageUnencryptedPasswordsCanBeIntercepted"), "explicit": locales.T("messageAuthTlsUsesTheSamePort"), "implicit": locales.T("messageImplicitTlsDefaultPort")}[d.ftpTLS]
			a.sessionField(c, d, "ftpTLS", locales.T("messageEncryption"), description, func() ui.Element {
				values := []string{"none", "explicit", "implicit"}
				selected := slices.Index(values, d.ftpTLS)
				input := uikit.Segmented(
					c,
					&selected,
					uikit.SegmentItems([]string{locales.T("messageNone"), locales.T("messageExplicitTls"), locales.T("messageImplicitTls")}),
					uikit.SegmentedProps{Motion: a.motion(c), Label: "TLS"},
				)
				if input.Changed() {
					d.ftpTLS = values[selected]
					if !d.portEdited {
						d.port = strconv.Itoa(d.defaultPort())
					}
					d.changed("ftpTLS")
				}
				return input
			})
		})
	}
}
