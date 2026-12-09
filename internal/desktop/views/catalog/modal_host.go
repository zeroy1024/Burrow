package catalogview

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

var (
	sessionKeyIcon   = uikit.IconSVG(uikit.IconKey)
	sessionAlertIcon = uikit.IconSVG(uikit.IconAlertCircle)
	sessionCheckIcon = uikit.IconSVG(uikit.IconCheckCircle)

	environmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=.*$`)
	errAppUnavailable  = errors.New("application service unavailable")
)

type pageDialogKey struct {
	scope svccatalog.Scope
	kind  string
}

type hostDraft struct {
	afterClose                                            func()
	credentialSource                                      *profile.Endpoint
	name, address, user, port, group, system              string
	protocol, auth, keyID, password, passphrase           string
	gateway, keepalive, initCommand, termScheme, platform string
	healthCheck                                           string
	remoteDir, localDir, encoding, ftpMode, ftpTLS        string
	env                                                   []string
	envInput, newGroup                                    string
	id                                                    string
	deleteProfileID                                       string
	deleteError                                           locales.Text
	viewDeleteTransfers                                   bool
	editing, deleting, quickConnect, files, portEdited    bool
	legacyAlgorithms                                      bool
	passwordChanged, passphraseChanged, passwordSaved     bool
	advanced, closing, selectedName, creatingGroup        bool
	modal                                                 uikit.ModalController
	errors                                                map[string]locales.Text
	focused                                               map[string]bool
	handles                                               map[string]*ui.Handle
	scroll                                                ui.ScrollState
	testing                                               bool
	testSeq                                               uint64
	testCancel                                            context.CancelFunc
	testResult                                            *connectionTestResult
	testVisible                                           bool
	choosingDirectory                                     bool
	listedAgent                                           bool
	agentChecking                                         bool
	agentSeq                                              uint64
	agentCancel                                           context.CancelFunc
	agentCount                                            int
	agentError                                            error
	submitted                                             bool
	saving                                                bool
	generation                                            string
	initialValues                                         [22]string
	initialEnv                                            []string
	initialPortEdited                                     bool
	initialLegacyAlgorithms                               bool
}

// RenderModals builds any currently open host/site, quick-connect, delete, or
// group dialogs across SSH and Files scopes and returns the rendered modal
// panel elements.
func (v *View) RenderModals(c *ui.Context) []ui.Element {
	var panels []ui.Element
	for _, scope := range []svccatalog.Scope{svccatalog.ScopeSSH, svccatalog.ScopeFiles} {
		page := v.state(scope)
		if page.addHostOpen {
			if panel := v.hostDialog(c.Key(pageDialogKey{scope: scope, kind: "host"}), scope); panel.Valid() {
				panels = append(panels, panel)
			}
		}
		if page.groupDialogOpen {
			if panel := v.groupDialog(c.Key(pageDialogKey{scope: scope, kind: "group"}), scope); panel.Valid() {
				panels = append(panels, panel)
			}
		}
	}
	return panels
}

func (v *View) hostDialog(c *ui.Context, scope svccatalog.Scope) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	d := &page.draft
	if d.deleting {
		requested := false
		result := uikit.Modal(c.Key("delete-site-dialog"), &page.addHostOpen, uikit.ModalProps{
			Controller:      &d.modal,
			DismissDisabled: d.saving,
			Title:           locales.Named("sessionDeleteTitle", "name", d.name),
			Compact:         true,
			Width:           t.Size.HostDialogWidth,
			Motion:          v.motion(c),
		}, func(parts uikit.ModalParts) {
			requested = v.deleteSiteDialogContents(c, scope, parts)
		})
		if !d.saving && !result.Closing && (requested || result.Submit) {
			v.confirmDeleteSite(scope)
		}
		if result.Dismissed {
			profileID, viewTransfers := d.deleteProfileID, d.viewDeleteTransfers
			page.draft = hostDraft{}
			if viewTransfers && v.deps.OnViewTransfers != nil {
				v.deps.OnViewTransfers(profileID)
			}
		}
		return result.Panel
	}
	if d.errors == nil {
		d.initState()
	}

	d.submitted = false
	dialog := uikit.Modal(c.Key(d.generation), &page.addHostOpen, uikit.ModalProps{
		Title:      v.sessionDraftTitle(d),
		Disabled:   d.saving,
		Dirty:      d.dirty(),
		Controller: &d.modal,
		Motion:     v.motion(c),
		CloseKey:   "session-close",
		CloseLabel: locales.T("messageCloseSessionSettings"),
		Header:     func(uikit.ModalParts) { v.sessionDraftHeader(c, d) },
	}, func(parts uikit.ModalParts) {
		panel, bounds := parts.Panel, parts.Bounds
		noticeHeight := float32(0)
		if count := v.draftOpenTabs(d); count > 0 {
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
				v.sessionProtocolPicker(c, d)
			}
			uikit.FormSection(c, "", func() { v.sessionDraftFields(c, scope, d, parts.RequestDismiss) }).
				Padding(8, 24, 16, 24)
			v.sessionAdvanced(c, scope, d)
		})
		v.sessionDraftFooter(c, scope, d, parts.RequestDismiss)
		uikit.Scrollbars(c, panel, formScroll, &d.scroll, uikit.ScrollbarProps{Label: locales.T("messageSessionFormScrollbar")})
		if !d.closing && !d.saving {
			if !d.quickConnect && panel.OverlayShortcut(ui.Cmd, ui.KeyS) {
				v.saveSessionDraft(scope, d, false)
			}
			if panel.OverlayShortcut(ui.Cmd, ui.KeyT) {
				v.startDraftTest(c, scope, d)
			}
			if d.submitted || panel.OverlayShortcut(0, ui.KeyEnter) {
				if d.quickConnect {
					v.submitQuickConnect(scope, d)
				} else {
					v.saveSessionDraft(scope, d, true)
				}
			}
		}
	})
	if dialog.DismissCanceled {
		d.afterClose = nil
	}
	if dialog.Submit && !d.saving && !d.closing {
		if d.quickConnect {
			v.submitQuickConnect(scope, d)
		} else {
			v.saveSessionDraft(scope, d, true)
		}
	}
	if dialog.Closing && !d.closing {
		v.closeSessionDraft(d)
	}
	if dialog.Dismissed && d.afterClose != nil {
		afterClose := d.afterClose
		d.afterClose = nil
		afterClose()
		c.Invalidate()
	}
	return dialog.Panel
}

func (v *View) sessionDraftTitle(d *hostDraft) string {
	if d.quickConnect {
		if d.files {
			return locales.T("messageConnectSite")
		}
		return locales.T("messageConnectHost")
	}
	if d.editing {
		return locales.T("messageEditSession2")
	}
	if d.files {
		return locales.T("messageNewFtpSftpSession")
	}
	return locales.T("messageNewSshSession")
}

func (v *View) sessionDraftHeader(c *ui.Context, d *hostDraft) {
	t := v.tokens()

	ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).
		Gap(12).AlignItems(ui.Center).Children(func() {
		if !d.files {
			if osName, ok := v.draftSystemName(d); ok {
				ui.Box(c).Size(t.Size.ModalIconTile, t.Size.ModalIconTile).Shrink(0).Center().Children(func() {
					uikit.OsLogo(c, osName, uikit.SizeLg)
				})
			} else {
				uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
					uikit.Icon(c, terminalIcon, uikit.IconProps{}).TextColor(uikit.Color(t.Color.Text.Strong))
				})
			}
		} else {
			uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
				icon, fg, bg := folderLockIcon, t.Color.Protocol.SftpGlyph, t.Color.Protocol.SftpBg
				if d.protocol == "FTP" {
					icon, fg, bg = folderIcon, t.Color.Protocol.FtpGlyph, t.Color.Protocol.FtpBg
				}
				ui.Box(c).Key("protocol-header-" + d.protocol).Fill().Radius(t.Radius.RailButton).Background(uikit.Color(bg)).Center().
					Transition(ui.ElementTransition{Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}).
					Children(func() { uikit.Icon(c, icon, uikit.IconProps{}).TextColor(uikit.Color(fg)) })
			})
		}
		ui.Column(c).Basis(0).Grow(1).MinWidth(0).Gap(2).PaddingEnd(t.Size.ControlMd).Children(func() {
			uikit.Text(c, v.sessionDraftTitle(d), uikit.TextProps{Style: uikit.TextTitle}).SingleLine()
			subtitle := locales.T("messageTerminalSessionAppearsUnderSessionsAfterSaving")
			if d.quickConnect {
				subtitle = locales.T("forwardTemporary")
			} else if d.files {
				subtitle = locales.T("messageFileTransferSessionAppearsUnderSitesAfterSaving")
			}
			if d.editing {
				if rec, ok := v.hostByID(d.id); ok {
					subtitle = rec.Endpoint.Name + " · " + d.protocol
				}
			}
			uikit.Text(c, subtitle, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary}).SingleLine()
		})
	})
}

func (v *View) sessionProtocolPicker(c *ui.Context, d *hostDraft) {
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
				Motion:           v.motion(c),
				Label:            locales.T("messageProtocol"),
				Fill:             true,
				Cards:            true,
				SelectedIconTone: uikit.ToneAccent,
			},
		)
	})
	if before != selected {
		v.setModalAdvancedOpen(strings.ToLower(d.protocol), d.advanced)
		d.changeProtocol([]string{"SFTP", "FTP"}[selected])
		d.advanced = v.modalAdvancedOpen(strings.ToLower(d.protocol))
	}
}

func (v *View) sessionField(c *ui.Context, d *hostDraft, key, label, description string, content func() ui.Element) {
	parts := uikit.FormRow(c, label, uikit.FormRowProps{Key: key}, content)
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

func (v *View) sessionInput(c *ui.Context, scope svccatalog.Scope, d *hostDraft, key, label string, value *string, mono bool) ui.Element {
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
	return v.sessionInputState(scope, d, key, value, e)
}

func (v *View) sessionInputState(scope svccatalog.Scope, d *hostDraft, key string, value *string, e ui.Element) ui.Element {
	autoFocusKey := "name"
	if d.quickConnect {
		autoFocusKey = "host"
	}
	if key == autoFocusKey {
		e.AutoFocus()
		if key == "name" && d.editing && !d.selectedName {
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
				d.errors[key] = v.draftError(scope, d, key)
			}
		}
	}
	if d.focused[key] && !e.Focused() {
		if key == "port" && *value == "" {
			d.portEdited = false
			*value = strconv.Itoa(d.defaultPort())
		}
		d.errors[key] = v.draftError(scope, d, key)
	}
	d.focused[key] = e.Focused()
	uikit.StyleFormControl(e, d.errors[key].String())
	if e.Submitted() {
		d.submitted = true
	}
	return e
}

func (v *View) sessionDraftFields(c *ui.Context, scope svccatalog.Scope, d *hostDraft, dismiss func()) {
	t := v.tokens()
	if !d.quickConnect {
		v.sessionField(c, d, "name", locales.T("commonName"), "", func() ui.Element {
			return v.sessionInput(c, scope, d, "name", locales.T("commonName"), &d.name, false).Placeholder(locales.T("messageOptionalDefaultsToHostname"))
		})
	}
	v.sessionField(c, d, "host", locales.T("messageHost"), "", func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input = v.sessionInput(c, scope, d, "host", locales.T("messageHost"), &d.address, true).Basis(0).Grow(1).Placeholder(locales.T("messageHostnameOrIp"))
			ui.Text(c, locales.T("messagePort")).Shrink(0).FontSize(t.Font.Size.Body).TextColor(uikit.Color(t.Color.Text.Muted))
			v.sessionPortInput(c, scope, d)
		})
		return input
	})
	v.sessionField(c, d, "user", locales.T("messageUsername"), "", func() ui.Element {
		if d.auth == "anonymous" {
			anonymous := "anonymous"
			return v.sessionInput(c, scope, d, "anonymous", locales.T("messageUsername"), &anonymous, true)
		}
		return v.sessionInput(c, scope, d, "user", locales.T("messageUsername"), &d.user, true).Placeholder("root")
	})
	v.sessionField(c, d, "auth", locales.T("messageAuthenticationMethod"), "", func() ui.Element {
		values, labels := []string{"password", "key", "agent"}, []string{locales.T("commonPassword"), locales.T("messagePrivateKeys"), "Agent"}
		if d.protocol == "FTP" {
			values, labels = []string{"password", "anonymous"}, []string{locales.T("commonPassword"), locales.T("messageAnonymous")}
		}
		index := slices.Index(values, d.auth)
		if index < 0 {
			index = 0
		}
		input := uikit.Segmented(
			c.Key("auth"),
			&index,
			uikit.SegmentItems(labels),
			uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("messageAuthenticationMethod")},
		)
		if input.Changed() {
			d.auth = values[index]
			d.changed("auth")
		}
		return input
	})
	transition := v.sessionCollapseTransition(c)
	if d.auth != "anonymous" {
		ui.Column(c).Key("auth-" + d.auth).FillWidth().Gap(12).Transition(transition).Children(func() {
			switch d.auth {
			case "password":
				desc := locales.T("messageSaveInSystemCredentialStore")
				if d.quickConnect {
					desc = locales.T("messageLeaveBlankToEnterWhenConnecting")
				}
				v.sessionPasswordField(c, scope, d, "password", locales.T("commonPassword"), desc, &d.password)
			case "key":
				v.sessionField(c, d, "key", locales.T("messagePrivateKeys"), "", func() ui.Element {
					var input ui.Element
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						input = v.sessionKeySelect(c, d)
						if v.deps.OnManageCredentials != nil {
							uikit.Button(c, locales.T("messageManage"), uikit.ButtonProps{Size: uikit.SizeSm}).Shrink(0).OnClick(func() {
								d.afterClose = v.deps.OnManageCredentials
								dismiss()
							})
						}
					})
					return input
				})
				v.sessionPasswordField(c, scope, d, "passphrase", locales.T("messagePassphrase"), "", &d.passphrase)
			case "agent":
				if !d.listedAgent {
					v.startAgentProbe(scope, d)
				}
				v.sessionField(c, d, "agent", "Agent", "", func() ui.Element {
					if d.agentChecking {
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

	v.sessionField(c, d, "gateway", locales.T("messageConnectionGateway"), "", func() ui.Element {
		input := uikit.Select(c, &d.gateway, v.hostGatewayOptions(d), uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageConnectionGateway")})
		if input.Changed() {
			d.changed("gateway")
		}
		return input
	})
	if !d.quickConnect {
		v.sessionField(c, d, "group", locales.T("messageGroup"), "", func() ui.Element {
			if d.creatingGroup {
				return v.sessionInput(c, scope, d, "group", locales.T("messageNewGroup"), &d.newGroup, false).Placeholder(locales.T("messageNewGroupName"))
			}
			options := append(v.groupNames(scope), locales.T("messageNewGroup2"))
			previous := d.group
			input := uikit.Select(c, &d.group, uikit.StringOptions(options), uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageGroup")})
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
}

func (v *View) startAgentProbe(scope svccatalog.Scope, d *hostDraft) {
	d.cancelAgent()
	d.listedAgent = true
	d.agentChecking = true
	v.agentSeq++
	seq := v.agentSeq
	d.agentSeq = seq
	generation := d.generation
	probeCtx, cancel := context.WithTimeout(v.baseContext(), 2*time.Second)
	d.agentCancel = cancel
	probeFn := v.probeAgent
	if probeFn == nil {
		probeFn = svccatalog.ProbeSSHAgent
	}
	v.workers.Go(func() {
		defer cancel()
		count, err := probeFn(probeCtx)
		v.runOnUI(func() {
			cur := &v.state(scope).draft
			if cur.generation != generation || cur.agentSeq != seq || !cur.agentChecking {
				return
			}
			cur.agentChecking = false
			cur.agentCancel = nil
			cur.agentCount = count
			cur.agentError = err
			v.notifyDirty()
		})
	})
}

func (v *View) sessionPortInput(c *ui.Context, scope svccatalog.Scope, d *hostDraft) {
	t := v.tokens()

	ui.Box(c).Key("port-field").Width(t.Size.FormLabel).Height(t.Size.Control).Shrink(0).Children(func() {
		input := v.sessionInput(c, scope, d, "port", locales.T("messagePort"), &d.port, true)
		if input.Focused() || d.portEdited {
			return
		}
		// TextInput keeps keyboard editing. Its unfocused text is painted by
		// Text so automatic protocol/TLS updates can crossfade independently.
		input.TextColor(ui.Transparent)
		animation := uikit.Tween(t.Motion.Duration.Focus)
		inset := 9 + t.Size.Divider
		ui.Row(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(0, inset).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Text(c, d.port).Role(ui.RoleNone).Font(t.Font.Family.Mono).FontSize(t.Size.InputMonoSize).LetterSpacing(t.Font.Tracking.InputMono).
				FixedLineHeight(t.Font.LineHeight.Input).TextColor(uikit.Color(t.Color.Text.Primary)).SingleLine().PassThrough().ContentTransition(ui.ContentTransition{Animation: &animation})
		})
	})
}

func (v *View) sessionPasswordField(c *ui.Context, scope svccatalog.Scope, d *hostDraft, key, label, description string, value *string) {
	v.sessionField(c, d, key, label, description, func() ui.Element {
		if d.handles[key] == nil {
			d.handles[key] = &ui.Handle{}
		}
		parts := uikit.PasswordInput(c, value, uikit.InputProps{
			Label: label, Handle: d.handles[key], Mono: true, DeferStyle: true,
		})
		input := v.sessionInputState(scope, d, key, value, parts.Input)
		savedPassword := key == "password" && d.passwordSaved && !d.passwordChanged
		if savedPassword && !input.Composing() {
			p := v.tokens()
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

func (v *View) sessionKeySelect(c *ui.Context, d *hostDraft) ui.Element {
	snap := v.syncSnapshot()
	previous := d.keyID
	if d.handles["key"] == nil {
		d.handles["key"] = &ui.Handle{}
	}
	options := make([]uikit.Option[string], 0, len(snap.Keys)+2)
	options = append(options, uikit.Option[string]{Value: "", Label: locales.T("messageSelectAPrivateKey"), Disabled: true})
	for _, key := range snap.Keys {
		options = append(options, uikit.Option[string]{
			Value:  key.ID,
			Label:  key.Name,
			Detail: key.Kind + " · " + abbreviateFingerprint(key.Fingerprint),
		})
	}
	if v.deps.OnImportPrivateKey != nil {
		options = append(options, uikit.Option[string]{Value: "__import__", Label: locales.T("messageImportPrivateKey2")})
	}
	input := uikit.Select(c.Key("private-key"), &d.keyID, options, uikit.SelectProps{
		Motion:      v.motion(c),
		Label:       locales.T("messagePrivateKeys"),
		Placeholder: locales.T("messageSelectAPrivateKey"),
		Handle:      d.handles["key"],
		Error:       d.errors["key"].String(),
		Leading: func() {
			uikit.Icon(c, sessionKeyIcon, uikit.IconProps{Size: uikit.SizeSm, Tone: uikit.ToneTertiary}).PassThrough()
		},
	})
	if previous != d.keyID {
		if d.keyID == "__import__" {
			d.keyID = previous
			if v.deps.OnImportPrivateKey != nil {
				v.deps.OnImportPrivateKey()
			}
		}
		d.changed("key")
	}
	return input
}

func (v *View) sessionCollapseTransition(c *ui.Context) ui.ElementTransition {
	t := v.tokens()
	if v.reduceMotion(c) {
		return ui.ElementTransition{Duration: t.Motion.Duration.Collapse, Enter: &ui.Motion{}, Exit: &ui.Motion{}}
	}
	return ui.ElementTransition{Duration: t.Motion.Duration.Collapse, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true}}
}

func (v *View) sessionDraftFooter(c *ui.Context, scope svccatalog.Scope, d *hostDraft, dismiss func()) {
	uikit.ModalFooter(c).Children(func() {
		disabled := strings.TrimSpace(d.address) == ""
		uikit.Button(c, locales.T("messageTestConnection"), uikit.ButtonProps{Disabled: disabled || d.testing}).Padding(0, 12).Shrink(0).OnClick(func() {
			v.startDraftTest(c, scope, d)
		})
		v.sessionTestResult(c, d)
		ui.Spacer(c)
		uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Variant: uikit.ButtonPlain}).Padding(0, 12).OnClick(dismiss)
		if d.quickConnect {
			uikit.Button(c, locales.T("messageConnect"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() {
				v.submitQuickConnect(scope, d)
			})
			return
		}
		label := locales.T("messageSaveOnly")
		if d.editing {
			label = locales.T("commonSave")
		}
		uikit.Button(c, label, uikit.ButtonProps{Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() {
			v.saveSessionDraft(scope, d, false)
		})
		uikit.Button(c, locales.T("messageSaveAndConnect"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() {
			v.saveSessionDraft(scope, d, true)
		})
	})
}

func (v *View) sessionTestResult(c *ui.Context, d *hostDraft) {
	if d.testResult == nil && !d.testing {
		return
	}
	state := uikit.TestState{Visible: d.testVisible}
	if !d.testing && d.testResult != nil {
		state.State = uikit.TestOK
		if d.testResult.Err != nil {
			state.State = uikit.TestFailed
		}
		state.Summary, state.Detail = d.testResult.Summary.String(), d.testResult.Detail.String()
		state.ID, state.Elapsed = fmt.Sprintf("%p", d.testResult), d.testResult.Elapsed
	}
	uikit.TestResult(c, &state, uikit.TestResultProps{
		Motion: v.motion(c), SuccessIcon: sessionCheckIcon, FailureIcon: sessionAlertIcon, InfoIcon: infoIcon,
	})
}

func (v *View) chooseSessionDirectory(scope svccatalog.Scope, d *hostDraft) {
	if d.choosingDirectory || v.deps.Dialogs == nil {
		return
	}
	d.choosingDirectory = true
	generation := d.generation
	v.deps.Dialogs.OpenDirectoryAsync(v.baseContext(), desktophost.OpenFileOptions{
		Title: locales.T("messageChooseLocalDirectory"),
	}, func(dir string, err error) {
		cur := &v.state(scope).draft
		if cur.generation != generation {
			return
		}
		cur.choosingDirectory = false
		if err != nil {
			v.showToast(desktophost.Toast{
				ID:         "choose-local-directory-error",
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageChooseLocalDirectory"),
				DetailText: locales.ErrorText(locales.Errf("messageChooseLocalDirectory2", err)),
			})
		} else if dir != "" {
			cur.localDir = dir
			cur.changed("localDir")
		}
		v.notifyDirty()
	})
}

func (v *View) startHostDraft(scope svccatalog.Scope) {
	scope = normalizeScope(scope)
	page := v.state(scope)
	page.draft.cancelTest()
	page.draft.cancelAgent()
	protocol := "SSH"
	if scope == svccatalog.ScopeFiles {
		protocol = "SFTP"
	}
	groups := v.groupsForScope(scope)
	page.draft = hostDraft{
		port:          "22",
		protocol:      protocol,
		files:         scope == svccatalog.ScopeFiles,
		auth:          "password",
		keepalive:     "30",
		healthCheck:   "0",
		encoding:      "UTF-8",
		ftpMode:       "passive",
		ftpTLS:        "explicit",
		creatingGroup: len(groups) == 0,
		advanced:      v.modalAdvancedOpen(strings.ToLower(protocol)),
	}
	if len(groups) > 0 {
		page.draft.group = groups[0].Name
	}
	if page.lastGroupID != "" {
		if grp, ok := v.groupByID(page.lastGroupID); ok && grp.Scope == scope {
			page.draft.group = grp.Name
		}
	}
	page.draft.initState()
	page.addHostOpen = true
}

func (v *View) startQuickConnectDraft(scope svccatalog.Scope) {
	scope = normalizeScope(scope)
	page := v.state(scope)
	page.draft.cancelTest()
	page.draft.cancelAgent()
	protocol := "SSH"
	if scope == svccatalog.ScopeFiles {
		protocol = "SFTP"
	}
	page.draft = hostDraft{
		port:         "22",
		protocol:     protocol,
		files:        scope == svccatalog.ScopeFiles,
		quickConnect: true,
		auth:         "password",
		keepalive:    "30",
		healthCheck:  "0",
		encoding:     "UTF-8",
		ftpMode:      "passive",
		ftpTLS:       "explicit",
		advanced:     v.modalAdvancedOpen(strings.ToLower(protocol)),
	}
	page.draft.initState()
	page.addHostOpen = true
}

func (v *View) startOtherProtocolDraft(id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	source := svccatalog.CloneEndpoint(rec.Endpoint)
	target := svccatalog.ScopeFiles
	if source.Protocol == "sftp" {
		target = svccatalog.ScopeSSH
	}
	v.switchToScope(target)
	v.startHostDraft(target)
	d := &v.state(target).draft
	d.name, d.address, d.user = source.Name, source.Host, source.User
	d.port, d.system = strconv.Itoa(source.Port), systemDisplayNameByIndex(source.OS)
	d.auth, d.keyID, d.gateway = source.Auth, source.KeyID, source.Gateway
	d.legacyAlgorithms = source.LegacyAlgorithms
	if d.auth == "" {
		d.auth = "password"
	}
	d.portEdited = source.PortEdited || source.Port != d.defaultPort()
	d.passwordSaved = d.auth == "password" && source.PasswordSaved
	if d.passwordSaved {
		// Read the captured credential only when the user tests or saves the new profile.
		d.credentialSource = &source
	}
	d.initState()
}

func (v *View) startEditHostDraft(id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	ep := svccatalog.CloneEndpoint(rec.Endpoint)
	scope := rec.Scope()
	page := v.state(scope)
	page.draft.cancelTest()
	page.draft.cancelAgent()
	protocol := "SSH"
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		protocol = "SFTP"
		if ep.Protocol == "ftp" {
			protocol = "FTP"
		}
	}
	d := hostDraft{
		id:               rec.ID,
		editing:          true,
		files:            scope == svccatalog.ScopeFiles,
		protocol:         protocol,
		name:             ep.Name,
		address:          ep.Host,
		user:             ep.User,
		port:             strconv.Itoa(ep.Port),
		system:           systemDisplayNameByIndex(ep.OS),
		auth:             ep.Auth,
		keyID:            ep.KeyID,
		gateway:          ep.Gateway,
		legacyAlgorithms: ep.LegacyAlgorithms,
		passwordSaved:    ep.PasswordSaved,
		keepalive:        "30",
		healthCheck:      "0",
		encoding:         "UTF-8",
		ftpMode:          "passive",
		ftpTLS:           "explicit",
	}
	if d.auth == "" {
		d.auth = "password"
	}
	if gid := v.hostGroupID(rec.ID); gid != "" {
		if grp, ok := v.groupByID(gid); ok {
			d.group = grp.Name
		}
	}
	if p := ep.SSH; p != nil && !d.files {
		d.keepalive, d.initCommand, d.termScheme = strconv.Itoa(p.KeepAlive), p.InitCommand, p.TermScheme
		d.healthCheck = strconv.Itoa(p.HealthCheck)
		d.platform = p.Platform
		d.env = slices.Clone(p.Env)
	}
	if p := ep.Files; p != nil && d.files {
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
	d.portEdited = ep.PortEdited || ep.Port != d.defaultPort()
	d.advanced = v.modalAdvancedOpen(strings.ToLower(protocol)) || d.hasAdvanced()
	d.initState()
	page.draft, page.addHostOpen = d, true
}

func (d *hostDraft) initState() {
	d.errors, d.focused, d.handles = map[string]locales.Text{}, map[string]bool{}, map[string]*ui.Handle{}
	d.generation = svccatalog.NewID()
	d.initialValues, d.initialEnv, d.initialPortEdited = d.inputValues(), slices.Clone(d.env), d.portEdited
	d.initialLegacyAlgorithms = d.legacyAlgorithms
}

func (d *hostDraft) inputValues() [22]string {
	return [22]string{
		d.name, d.address, d.user, d.port, d.group, d.system,
		d.protocol, d.auth, d.keyID, d.gateway, d.keepalive, d.initCommand, d.termScheme, d.platform,
		d.remoteDir, d.localDir, d.encoding, d.ftpMode, d.ftpTLS, d.envInput, d.newGroup, d.healthCheck,
	}
}

func (d *hostDraft) dirty() bool {
	return d.inputValues() != d.initialValues || !slices.Equal(d.env, d.initialEnv) ||
		d.portEdited != d.initialPortEdited || d.legacyAlgorithms != d.initialLegacyAlgorithms ||
		d.passwordChanged || d.passphraseChanged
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
	cancel := d.testCancel
	d.testCancel = nil
	d.testing = false
	if cancel != nil {
		cancel()
	}
}

func (d *hostDraft) cancelAgent() {
	cancel := d.agentCancel
	d.agentCancel = nil
	d.agentChecking = false
	if cancel != nil {
		cancel()
	}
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
		return d.remoteDir != "" || d.localDir != "" || d.encoding != "UTF-8" ||
			(d.protocol == "SFTP" && d.legacyAlgorithms) ||
			d.protocol == "FTP" && (d.ftpMode != "passive" || d.ftpTLS != "explicit")
	}
	return d.keepalive != "30" || d.healthCheck != "0" || d.legacyAlgorithms || d.initCommand != "" || d.termScheme != "" || len(d.env) > 0 || d.platform != ""
}

func (d *hostDraft) advancedSummary() string {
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
		if d.protocol == "SFTP" && d.legacyAlgorithms {
			parts = append(parts, locales.T("sshLegacyAlgorithms"))
		}
		if d.protocol == "FTP" {
			parts = append(parts, map[string]string{
				"none":     locales.T("messageUnencrypted"),
				"explicit": locales.T("messageExplicitTls"),
				"implicit": locales.T("messageImplicitTls"),
			}[d.ftpTLS])
		}
	} else {
		if d.keepalive != "30" {
			parts = append(parts, locales.T("tcpKeepalive")+" "+d.keepalive+locales.T("messageS"))
		}
		if d.healthCheck != "0" {
			parts = append(parts, locales.T("sshHealthCheck")+" "+d.healthCheck+locales.T("messageS"))
		}
		if d.legacyAlgorithms {
			parts = append(parts, locales.T("sshLegacyAlgorithms"))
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

func (v *View) draftError(scope svccatalog.Scope, d *hostDraft, field string) locales.Text {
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
		snap := v.syncSnapshot()
		if d.auth == "key" && !slices.ContainsFunc(snap.Keys, func(k store.Key) bool { return k.ID == d.keyID }) {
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
			for _, entry := range d.env {
				if !environmentPattern.MatchString(entry) {
					return locales.Key("messageUseTheFormatKeyValue")
				}
			}
			if d.envInput != "" && !environmentPattern.MatchString(d.envInput) {
				return locales.Key("messageUseTheFormatKeyValue")
			}
		}
	case "name":
		if d.quickConnect || d.creatingGroup {
			return locales.Text{}
		}
		name := strings.TrimSpace(d.name)
		if name == "" {
			name = strings.TrimSpace(d.address)
		}
		for _, group := range v.groupsForScope(scope) {
			if group.Name == d.group {
				for _, id := range group.HostIDs {
					if rec, ok := v.hostByID(id); ok && (!d.editing || id != d.id) && strings.EqualFold(name, rec.Endpoint.Name) {
						return locales.Key("messageASessionWithThisNameAlreadyExistsInThisGroup")
					}
				}
			}
		}
	case "group":
		if d.quickConnect {
			return locales.Text{}
		}
		if d.creatingGroup {
			if strings.TrimSpace(d.newGroup) == "" {
				return locales.Key("messageEnterAGroupName")
			}
			for _, group := range v.groupsForScope(scope) {
				if strings.EqualFold(strings.TrimSpace(d.newGroup), group.Name) {
					return locales.Key("messageThisGroupNameAlreadyExists")
				}
			}
		}
	}
	return locales.Text{}
}

func (v *View) validateDraft(scope svccatalog.Scope, d *hostDraft) bool {
	d.errors = map[string]locales.Text{}
	first := ""
	for _, field := range []string{"name", "host", "port", "user", "key", "group", "keepalive", "healthCheck", "env"} {
		if message := v.draftError(scope, d, field); !message.Empty() {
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

func (v *View) draftEndpoint(d *hostDraft) profile.Endpoint {
	ep := profile.Endpoint{OS: profile.SystemLinux}
	if d.editing {
		if existing, ok := v.hostByID(d.id); ok {
			ep = svccatalog.CloneEndpoint(existing.Endpoint)
		}
	}
	ep.Name = strings.TrimSpace(d.name)
	ep.Host = profile.NormalizeHost(d.address)
	ep.User = strings.TrimSpace(d.user)
	if ep.Name == "" {
		ep.Name = ep.Host
	}
	ep.Port, _ = strconv.Atoi(d.port)
	ep.Protocol = ""
	if d.files {
		ep.Protocol = strings.ToLower(d.protocol)
	}
	ep.Auth = d.auth
	ep.KeyID = d.keyID
	ep.PortEdited = d.portEdited
	ep.Gateway = d.gateway
	ep.GatewayRoute = nil
	ep.LegacyAlgorithms = d.legacyAlgorithms && (!d.files || d.protocol == "SFTP")
	if d.auth != "key" {
		ep.KeyID = ""
	}
	if d.auth == "anonymous" {
		ep.User = "anonymous"
	}
	previousSSH := ep.SSH
	ep.SSH, ep.Files = nil, nil
	if d.files {
		ep.Files = &profile.FileOptions{RemoteDir: d.remoteDir, LocalDir: d.localDir, Encoding: d.encoding}
		if d.protocol == "FTP" {
			ep.Files.FTPMode, ep.Files.FTPTLS = d.ftpMode, d.ftpTLS
		}
	} else {
		keepalive, _ := strconv.Atoi(d.keepalive)
		healthCheck, _ := strconv.Atoi(d.healthCheck)
		env := slices.Clone(d.env)
		if d.envInput != "" {
			env = append(env, d.envInput)
		}
		ep.SSH = &profile.SSHOptions{
			KeepAlive:   keepalive,
			HealthCheck: healthCheck,
			InitCommand: d.initCommand,
			TermScheme:  d.termScheme,
			Env:         env,
			Platform:    d.platform,
		}
		if previousSSH != nil {
			ep.SSH.Forwards = slices.Clone(previousSSH.Forwards)
		}
	}
	return ep
}

func (v *View) startDraftTest(c *ui.Context, scope svccatalog.Scope, d *hostDraft) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || d.testing || !v.validateDraft(scope, d) {
		return
	}
	ep := v.draftEndpoint(d)
	route, err := v.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		d.testResult = &connectionTestResult{
			Summary: locales.Key("messageUnableToTestGateway"),
			Detail:  locales.ErrorText(err),
			Err:     err,
		}
		d.testVisible = true
		v.notifyDirty()
		return
	}
	var credSource *profile.Endpoint
	if d.auth == "password" && d.passwordSaved && !d.passwordChanged && d.credentialSource != nil {
		src := svccatalog.CloneEndpoint(*d.credentialSource)
		credSource = &src
	}
	password := d.password
	passwordChanged := d.passwordChanged || !d.passwordSaved
	passphrase := d.passphrase
	passphraseEdited := d.passphraseChanged
	auth := d.auth
	temporary := d.quickConnect
	generation := d.generation

	ctx, cancel := context.WithCancel(v.baseContext())
	v.testSeq++
	seq := v.testSeq
	d.testing = true
	d.testSeq = seq
	d.testCancel = cancel
	d.testResult = nil
	d.testVisible = true
	if c != nil {
		c.Announce(locales.T("messageConnecting"))
	}
	v.notifyDirty()

	v.workers.Go(func() {
		defer cancel()
		var res connectionTestResult
		if v.deps.App == nil || v.deps.App.Conn() == nil {
			res = connectionTestResult{Summary: locales.Key("messageUnableToReadSavedPassword"), Err: errAppUnavailable}
		} else {
			spec := svcconn.EndpointSpec{
				ProfileID: ep.ID,
				Endpoint:  ep,
				Route:     route,
				Temporary: temporary,
			}
			var secretErr error
			if auth == "password" {
				if credSource != nil {
					pw, err := v.catalogSvc().EndpointPassword(ctx, *credSource)
					if err != nil {
						secretErr = err
						res = connectionTestResult{
							Summary: locales.Key("messageUnableToReadSavedPassword"),
							Detail:  locales.ErrorText(err),
							Err:     err,
						}
					} else {
						spec.TempPassword = &pw
					}
				} else if passwordChanged {
					pw := password
					spec.TempPassword = &pw
				}
			}
			if auth == "key" && passphraseEdited {
				pp := passphrase
				spec.TempPassphrase = &pp
			}
			if secretErr == nil {
				res = connectionTestFromConn(v.deps.App.Conn().TestConnection(ctx, spec))
			}
		}
		v.runOnUI(func() {
			cur := &v.state(scope).draft
			if cur.generation != generation || cur.testSeq != seq || !cur.testing {
				return
			}
			cur.testing = false
			cur.testCancel = nil
			resultCopy := res
			cur.testResult = &resultCopy
			cur.testVisible = true
			v.notifyDirty()
		})
	})
}

func (v *View) submitQuickConnect(scope svccatalog.Scope, d *hostDraft) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || !v.validateDraft(scope, d) {
		return
	}
	ep := v.draftEndpoint(d)
	svccatalog.InitializeEndpoint(&ep)
	tempPassword := ""
	if d.auth == "password" {
		tempPassword = d.password
	}
	v.closeSessionDraft(d)
	if v.deps.OnQuickConnect != nil {
		v.deps.OnQuickConnect(ep, tempPassword)
	}
	v.notifyDirty()
}

func (v *View) saveSessionDraft(scope svccatalog.Scope, d *hostDraft, connect bool) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || !v.validateDraft(scope, d) {
		return
	}
	d.saving = true
	v.whenCatalogIdle(func() {
		if d.editing && !v.catalogSvc().HasHost(d.id) {
			d.saving = false
			v.notifyDirty()
			return
		}
		facts := v.draftHostFacts(d)
		ep := v.draftEndpoint(d)
		svccatalog.InitializeEndpoint(&ep)
		factsKey := ""
		if facts != nil {
			route, err := v.catalogSvc().CaptureGatewayRoute(ep)
			if err != nil {
				v.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
				d.saving = false
				v.notifyDirty()
				return
			}
			factsKey = svccatalog.HostFactsKey(route, ep)
		}
		if d.credentialSource != nil && d.auth == "password" && d.passwordSaved && !d.passwordChanged {
			sourceEP := svccatalog.CloneEndpoint(*d.credentialSource)
			ctx := v.baseContext()
			generation := d.generation
			v.workers.Go(func() {
				password, err := v.catalogSvc().EndpointPassword(ctx, sourceEP)
				v.runOnUI(func() {
					cur := &v.state(scope).draft
					if cur.generation != generation {
						return
					}
					if err != nil {
						v.persistenceNotice(locales.Fn("messageUnableToReadTheSourceSessionPassword"), err)
						cur.saving = false
						v.notifyDirty()
						return
					}
					v.commitSessionDraft(scope, cur, ep, facts, factsKey, password, true, connect)
				})
			})
			return
		}
		v.commitSessionDraft(scope, d, ep, facts, factsKey, d.password, d.passwordChanged, connect)
	})
}

func (v *View) commitSessionDraft(scope svccatalog.Scope, d *hostDraft, ep profile.Endpoint, facts *hostinfo.Facts, factsKey, password string, passwordChanged, connect bool) {
	changes, err := v.catalogSvc().PrepareSessionSecrets(&ep, password, passwordChanged, d.passphrase, d.passphraseChanged)
	if err != nil {
		v.persistenceNotice(locales.Fn("messageUnableToSaveCredentials"), err)
		d.saving = false
		v.notifyDirty()
		return
	}
	id := ep.ID
	targetScope := svccatalog.ScopeSSH
	if d.files {
		targetScope = svccatalog.ScopeFiles
	}
	groupName := d.group
	if d.creatingGroup {
		groupName = strings.TrimSpace(d.newGroup)
	}
	creatingGroup := d.creatingGroup
	v.commitCatalogSecretsAsync(changes, func() error {
		var groupID string
		if creatingGroup {
			grp, err := v.catalogSvc().UpsertGroup(targetScope, "", groupName)
			if err != nil {
				return err
			}
			groupID = grp.ID
		} else if existing, ok := v.findGroupByName(targetScope, groupName); ok {
			groupID = existing.ID
		}
		if _, err := v.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep.ID, Endpoint: ep}, groupID); err != nil {
			return err
		}
		if groupID != "" {
			_ = v.catalogSvc().SetGroupCollapsed(groupID, false)
		}
		return nil
	}, func(err error) {
		d.saving = false
		if err != nil {
			v.persistenceNotice(locales.Fn("messageUnableToSaveSession"), err)
			return
		}
		if facts != nil && factsKey != "" {
			v.rememberHostFacts(factsKey, *facts)
		}
		v.state(scope).query = ""
		v.closeSessionDraft(d)
		if connect {
			open := func() {
				v.switchToScope(targetScope)
				v.openHost(targetScope, id)
			}
			if v.deps.Host != nil && v.currentHostSection() != sectionForScope(targetScope) {
				d.afterClose = open
			} else {
				open()
			}
		}
	})
}

func (v *View) rememberHostFacts(key string, facts hostinfo.Facts) {
	updated, err := v.catalogSvc().UpdateHostFacts(key, facts)
	if err != nil {
		v.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
		return
	}
	if !updated || v.deps.App == nil || v.deps.App.Store() == nil {
		return
	}
	data, err := v.catalogSvc().EncodeHostFacts()
	if err != nil {
		v.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
		return
	}
	ch := v.deps.App.SaveSettingAsync(v.baseContext(), "hostFacts", data)
	v.workers.Go(func() {
		saveErr := <-ch
		if saveErr == nil {
			return
		}
		v.runOnUI(func() {
			v.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), saveErr)
		})
	})
}

func (v *View) closeSessionDraft(d *hostDraft) {
	d.cancelTest()
	d.cancelAgent()
	d.password, d.passphrase = "", ""
	d.closing = true
	d.modal.Close()
}

func (v *View) draftOpenTabs(d *hostDraft) int {
	if !d.editing || d.id == "" || v.deps.OpenTabCount == nil {
		return 0
	}
	return v.deps.OpenTabCount(d.id)
}

func (d *hostDraft) schemeName() string {
	if d.termScheme == "" {
		return ""
	}
	return strings.TrimPrefix(d.termScheme, "fixed:")
}

func (v *View) sessionAdvanced(c *ui.Context, scope svccatalog.Scope, d *hostDraft) {
	trigger := uikit.Section(c, &d.advanced, uikit.SectionProps{
		Key:     "advanced",
		Title:   locales.T("messageAdvanced"),
		Summary: d.advancedSummary(),
		Chevron: chevronIcon,
		Reduced: v.reduceMotion(c),
	}, func() {
		if d.files {
			v.sessionFileAdvanced(c, scope, d)
		} else {
			v.sessionSSHAdvanced(c, scope, d)
		}
	})
	if trigger.Changed() {
		v.setModalAdvancedOpen(strings.ToLower(d.protocol), d.advanced)
	}
}

func (v *View) sessionSSHAdvanced(c *ui.Context, scope svccatalog.Scope, d *hostDraft) {
	t := v.tokens()

	v.sessionField(c, d, "platform", locales.T("messageRemoteSystem"), "", func() ui.Element {
		options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDetectAutomatically")}}
		for _, platform := range hostinfo.Overrides {
			options = append(options, uikit.Option[string]{Value: string(platform), Label: platformDisplayName(platform)})
		}
		input := uikit.Select(c, &d.platform, options, uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageRemoteSystem")}).Width(t.Size.TransferProgressWidth)
		if input.Changed() {
			d.changed("platform")
		}
		return input
	})
	v.sessionField(c, d, "keepalive", locales.T("tcpKeepalive"), locales.T("tcpKeepaliveHelp"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input = v.sessionInput(c, scope, d, "keepalive", locales.T("messageKeepaliveSeconds"), &d.keepalive, true).Width(t.Size.FormLabel).Shrink(0)
			uikit.Text(c, locales.T("messageSecondsDisablesKeepalive"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
		})
		return input
	})
	v.sessionField(c, d, "healthCheck", locales.T("sshHealthCheck"), locales.T("sshHealthCheckHelp"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			input = v.sessionInput(c, scope, d, "healthCheck", locales.T("sshHealthCheck"), &d.healthCheck, true).
				Width(t.Size.FormLabel).Shrink(0)
			uikit.Text(c, locales.T("sshHealthCheckDisabled"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary})
		})
		return input
	})
	v.sessionField(c, d, "legacyAlgorithms", locales.T("sshLegacyAlgorithms"), locales.T("sshLegacyAlgorithmsHelp"), func() ui.Element {
		input := uikit.Switch(c, &d.legacyAlgorithms, uikit.ToggleProps{
			Label:  locales.T("sshLegacyAlgorithms"),
			Motion: v.motion(c),
		})
		if input.Changed() {
			d.changed("legacyAlgorithms")
		}
		return input
	})
	v.sessionField(c, d, "command", locales.T("messageInitialCommand"), "", func() ui.Element {
		return v.sessionInput(c, scope, d, "command", locales.T("messageInitialCommand"), &d.initCommand, true)
	})
	v.sessionField(c, d, "scheme", locales.T("messageTerminalColorScheme"), "", func() ui.Element {
		return v.sessionSchemeSelect(c, d)
	})
	v.sessionField(c, d, "env", locales.T("messageEnvironmentVariables"), "", func() ui.Element {
		return v.sessionEnvironment(c, d)
	})
}

func (v *View) sessionSchemeSelect(c *ui.Context, d *hostDraft) ui.Element {
	t := v.tokens()
	termCfg := v.syncSnapshot().TerminalConfig
	selected := d.schemeName()
	options := make([]uikit.Option[string], 0, len(termtheme.Names())+1)
	options = append(options, uikit.Option[string]{Value: "", Label: locales.T("messageUseGlobalSetting")})
	for _, name := range termtheme.Names() {
		scheme, ok := termtheme.Lookup(name)
		if !ok {
			continue
		}
		options = append(options, uikit.Option[string]{
			Value: name,
			Label: name,
			Leading: func() {
				ui.Box(c).Size(t.Size.IconSm, t.Size.IconSm).Radius(t.Radius.Chip).
					Background(uikit.Color(scheme.Background)).PassThrough()
			},
		})
	}
	props := uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageTerminalColorScheme")}
	if selected == "" {
		props.Detail = termCfg.FollowLight + " / " + termCfg.FollowDark
		props.Leading = func() {
			ui.Row(c).Shrink(0).PassThrough().Children(func() {
				for _, name := range []string{termCfg.FollowLight, termCfg.FollowDark} {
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

func (v *View) sessionEnvironment(c *ui.Context, d *hostDraft) ui.Element {
	if d.handles["env"] == nil {
		d.handles["env"] = &ui.Handle{}
	}
	result := uikit.ChipInput(c, &d.env, uikit.ChipInputProps{
		Label:          locales.T("messageEnvironmentVariableKeyValue"),
		Placeholder:    "KEY=VALUE",
		Mono:           true,
		PreserveCommas: true,
		CommitOnBlur:   true,
		Handle:         d.handles["env"],
		Draft:          &d.envInput,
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

func (v *View) sessionFileAdvanced(c *ui.Context, scope svccatalog.Scope, d *hostDraft) {
	t := v.tokens()
	v.sessionField(c, d, "remoteDir", locales.T("messageRemoteDirectory"), locales.T("messageDirectoryOpenedAfterConnectingLeaveBlankForTheLoginDirectory"), func() ui.Element {
		return v.sessionInput(c, scope, d, "remoteDir", locales.T("messageRemoteDirectory"), &d.remoteDir, true)
	})
	v.sessionField(c, d, "localDir", locales.T("messageLocalDirectories"), locales.T("messageOpenedWhenShowingTheLocalPaneLeaveBlankForTheDefaultInSettings"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			input = v.sessionInput(c, scope, d, "localDir", locales.T("messageLocalDirectories"), &d.localDir, true).Basis(0).Grow(1)
			surface := *t
			surface.Size.ControlMd = t.Size.Control
			surface.Color.Surface.Control = t.Color.Surface.Control
			uikit.IconButton(c, folderIcon, uikit.IconButtonProps{
				Key:      "choose-directory",
				Label:    locales.T("messageChooseLocalDirectory"),
				Variant:  uikit.IconFilled,
				Disabled: d.choosingDirectory || v.deps.Dialogs == nil,
				Surface:  &surface,
			}).Border(surface.Size.Divider, uikit.Color(surface.Color.Border.Control)).OnClick(func() {
				v.chooseSessionDirectory(scope, d)
			})
		})
		return input
	})
	v.sessionField(c, d, "encoding", locales.T("messageFilenameEncoding"), "", func() ui.Element {
		input := uikit.Select(
			c,
			&d.encoding,
			uikit.StringOptions([]string{"UTF-8", "GBK", "GB18030", "Big5", "Shift_JIS", "EUC-KR", "ISO-8859-1"}),
			uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageFilenameEncoding")},
		).Width(t.Size.TransferProgressWidth)
		if input.Changed() {
			d.changed("encoding")
		}
		return input
	})
	if d.protocol == "SFTP" {
		v.sessionField(c, d, "legacyAlgorithms", locales.T("sshLegacyAlgorithms"), locales.T("sshLegacyAlgorithmsHelp"), func() ui.Element {
			input := uikit.Switch(c, &d.legacyAlgorithms, uikit.ToggleProps{
				Label:  locales.T("sshLegacyAlgorithms"),
				Motion: v.motion(c),
			})
			if input.Changed() {
				d.changed("legacyAlgorithms")
			}
			return input
		})
	}
	if d.protocol == "FTP" {
		ui.Column(c).Key("ftp-options").FillWidth().Gap(12).Transition(v.sessionCollapseTransition(c)).Children(func() {
			v.sessionField(c, d, "ftpMode", locales.T("messageTransferMode"), "", func() ui.Element {
				selected := 0
				if d.ftpMode == "active" {
					selected = 1
				}
				input := uikit.Segmented(
					c,
					&selected,
					uikit.SegmentItems([]string{locales.T("messagePassivePasv"), locales.T("messageActivePort")}),
					uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("messageFtpMode")},
				)
				if input.Changed() {
					d.ftpMode = []string{"passive", "active"}[selected]
					d.changed("ftpMode")
				}
				return input
			})
			description := map[string]string{
				"none":     locales.T("messageUnencryptedPasswordsCanBeIntercepted"),
				"explicit": locales.T("messageAuthTlsUsesTheSamePort"),
				"implicit": locales.T("messageImplicitTlsDefaultPort"),
			}[d.ftpTLS]
			v.sessionField(c, d, "ftpTLS", locales.T("messageEncryption"), description, func() ui.Element {
				values := []string{"none", "explicit", "implicit"}
				selected := slices.Index(values, d.ftpTLS)
				if selected < 0 {
					selected = 1
				}
				input := uikit.Segmented(
					c,
					&selected,
					uikit.SegmentItems([]string{locales.T("messageNone"), locales.T("messageExplicitTls"), locales.T("messageImplicitTls")}),
					uikit.SegmentedProps{Motion: v.motion(c), Label: "TLS"},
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

func (v *View) siteTransfers(profileID string) []svctransfer.TaskSnapshot {
	if v.deps.App == nil || v.deps.App.Transfer() == nil || profileID == "" {
		return nil
	}
	snap := v.deps.App.Transfer().Snapshot()
	var tasks []svctransfer.TaskSnapshot
	for _, task := range snap.Tasks {
		if task.ProfileID == profileID || task.Session.Endpoint.ID == profileID {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func transferNeedsCancellation(task svctransfer.TaskSnapshot) bool {
	return task.State != svctransfer.Done || task.Active || task.CleanupPending || task.RemoveRequested
}

func transferStateLabel(task svctransfer.TaskSnapshot) string {
	if task.RemoveRequested {
		return locales.T("messageCancellationRequested")
	}
	if task.CleanupPending {
		return locales.T("sessionTransferCleanupPending")
	}
	switch task.State {
	case svctransfer.Queued:
		return locales.T("messageQueued")
	case svctransfer.Running:
		return locales.T("messageRunning")
	case svctransfer.Paused:
		return locales.T("messagePaused")
	case svctransfer.Done:
		return locales.T("messageCompleted")
	default:
		return locales.T("messageTransferFailed2")
	}
}

func (v *View) deleteSiteDialogContents(c *ui.Context, scope svccatalog.Scope, parts uikit.ModalParts) bool {
	d := &v.state(scope).draft
	tasks := v.siteTransfers(d.deleteProfileID)
	needsCancellation := slices.ContainsFunc(tasks, transferNeedsCancellation)
	var confirm bool
	uikit.Text(
		c,
		locales.T("messageRemoveThisEntryFromTheCurrentCatalogAndCloseItsSessionsServerFiles"),
		uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
	)
	if len(tasks) > 0 {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, locales.Named("sessionRelatedTransfers", "count", len(tasks)), uikit.TextProps{Style: uikit.TextBodyStrong})
			ui.Spacer(c)
			if v.deps.OnViewTransfers != nil {
				uikit.Button(c, locales.T("sessionViewTransfers"), uikit.ButtonProps{Size: uikit.SizeSm, Disabled: d.saving}).OnClick(func() {
					d.viewDeleteTransfers = true
					parts.RequestDismiss()
				})
			}
		})
		list := ui.Scroll(c).FillWidth().MinHeight(0).MaxHeight(parts.Bounds.MaxHeight / 2).TrackScroll(&d.scroll).Children(func() {
			for _, task := range tasks {
				ui.Column(c).Key(task.ID).FillWidth().Gap(4).Padding(8, 0).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						source := locales.T("sessionManualTransfer")
						if task.Owner == svctransfer.OwnerMCP {
							source = "MCP"
						}
						uikit.Badge(c, source, uikit.BadgeProps{})
						uikit.Text(c, task.Entry.Name, uikit.TextProps{}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						uikit.Badge(c, transferStateLabel(task), uikit.BadgeProps{Tone: uikit.ToneMuted})
					})
					uikit.Text(c, task.SourcePath+" → "+task.TargetPath, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
					if errText := locales.FromText(task.ErrorText).String(); errText != "" {
						uikit.Text(c, errText, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneDanger})
					}
				})
			}
		})
		uikit.Scrollbars(c, parts.Panel, list, &d.scroll, uikit.ScrollbarProps{Label: locales.T("messageTransferListScrollbar")})
	}
	if d.deleteError.String() != "" {
		uikit.Banner(c, d.deleteError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
	} else if d.saving {
		status := locales.T("sessionWaitingForTransfers")
		if len(tasks) == 0 {
			status = locales.T("sessionDeleting")
		}
		uikit.Text(c, status, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
	} else if needsCancellation {
		uikit.Text(c, locales.T("sessionCancelTransfersNotice"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
	}
	ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
		uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: d.saving}).OnClick(parts.RequestDismiss)
		label := locales.T("commonDelete")
		if needsCancellation {
			label = locales.T("sessionCancelTransfersAndDelete")
		}
		if d.saving {
			label = locales.T("messageProcessing2")
		}
		confirm = uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: d.saving}).Clicked()
	})
	return confirm
}

func (v *View) confirmDeleteSite(scope svccatalog.Scope) {
	page := v.state(scope)
	d := &page.draft
	if d.saving {
		return
	}
	profileID := d.deleteProfileID
	d.saving, d.deleteError = true, locales.Text{}
	v.beginSiteDeletion(profileID, func(err error) {
		d.saving = false
		if err != nil {
			d.deleteError = locales.ErrorText(err)
			v.notifyDirty()
			return
		}
		d.modal.Close()
		v.notifyDirty()
	})
}

func (v *View) beginSiteDeletion(profileID string, done func(error)) {
	if v.siteDeleting != "" || v.catalogSaving || v.isQuitting() {
		done(locales.Err("messageProcessing2"))
		return
	}
	if !v.catalogSvc().HasHost(profileID) {
		done(locales.Err("sessionUnavailableForTransfer"))
		return
	}
	if v.deps.App != nil && v.deps.App.Transfer() != nil {
		if err := v.deps.App.Transfer().Snapshot().StoreErr; err != nil {
			done(err)
			return
		}
	}
	deleteFn := v.deps.DeleteSite
	if deleteFn == nil {
		if v.deps.App == nil {
			done(locales.Err("sessionUnavailableForTransfer"))
			return
		}
		appRef := v.deps.App
		deleteFn = appRef.DeleteSite
	}
	v.siteDeleting = profileID
	v.notifyDirty()
	v.workers.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(v.baseContext()), 20*time.Second)
		defer cancel()
		err := deleteFn(ctx, profileID)
		v.runOnUI(func() {
			v.siteDeleting = ""
			if err == nil {
				v.CleanupDeletedHost(profileID)
				if v.deps.OnSiteDeleted != nil {
					v.deps.OnSiteDeleted(profileID)
				}
			}
			if done != nil {
				done(err)
			}
			v.notifyDirty()
		})
	})
}
