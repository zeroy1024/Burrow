package catalogview

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

var (
	sessionKeyIcon   = uikit.IconSVG(uikit.IconKey)
	sessionAlertIcon = uikit.IconSVG(uikit.IconAlertCircle)
	sessionCheckIcon = uikit.IconSVG(uikit.IconCheckCircle)
)

type pageDialogKey struct {
	scope app.Scope
	kind  string
}

type hostDraft struct {
	tlsGuide                                              *desktophost.RDPTLSGuide
	guideLegacyTLS                                        bool
	vnc, initialVNC                                       profile.VNCOptions
	rdp, initialRDP                                       profile.RDPOptions
	afterClose                                            func()
	credentialSource                                      *profile.Endpoint
	name, address, user, port, group, groupID, system     string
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
	advancedRevealInstant                                 bool
	revealField                                           string
	modal                                                 uikit.ModalController
	errors                                                map[string]locales.Text
	focused                                               map[string]bool
	handles                                               map[string]*ui.Handle
	scroll                                                ui.ScrollState
	testing                                               bool
	testSeq                                               uint64
	testCancel                                            context.CancelFunc
	testResult                                            *app.ConnectionTestResult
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
	initialValues                                         [23]string
	initialEnv                                            []string
	initialPortEdited                                     bool
	initialLegacyAlgorithms                               bool
}

// RenderModals builds any currently open host/site, quick-connect, delete, or
// group dialogs across SSH and Files scopes and returns the rendered modal
// panel elements.
func (v *View) RenderModals(c *ui.Context) []ui.Element {
	var panels []ui.Element
	if panel := v.managedModal(c); panel.Valid() {
		panels = append(panels, panel)
	}
	for _, scope := range []app.Scope{app.ScopeSSH, app.ScopeFiles} {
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

func (v *View) hostDialog(c *ui.Context, scope app.Scope) ui.Element {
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
			} else if !d.editing {
				v.remoteProtocolPicker(c, d)
			}
			uikit.FormSection(c, "", func() { v.sessionDraftFields(c, scope, d, parts.RequestDismiss) }).
				Padding(8, 24, 16, 24)
			v.sessionAdvanced(c, scope, d)
		})
		v.sessionDraftFooter(c, scope, d, parts.RequestDismiss)
		uikit.Scrollbars(c, panel, formScroll, &d.scroll, uikit.ScrollbarProps{Label: locales.T("messageSessionFormScrollbar")})
		if !d.closing && !d.saving && !d.tlsGuide.Open() {
			if !d.quickConnect && panel.OverlayShortcut(ui.Cmd, ui.KeyS) {
				v.saveSessionDraft(c, scope, d, false)
			}
			if panel.OverlayShortcut(ui.Cmd, ui.KeyT) {
				v.startDraftTest(c, scope, d)
			}
			if d.submitted || panel.OverlayShortcut(0, ui.KeyEnter) {
				if d.quickConnect {
					v.submitQuickConnect(c, scope, d)
				} else {
					v.saveSessionDraft(c, scope, d, true)
				}
			}
		}
	})
	if !dialog.Closing && d.tlsGuide.Render(c, v.motion(c)) {
		d.revealLegacyTLS()
		c.Invalidate()
	}
	if dialog.DismissCanceled {
		d.afterClose = nil
	}
	if dialog.Submit && !d.saving && !d.closing && !d.tlsGuide.Open() {
		if d.quickConnect {
			v.submitQuickConnect(c, scope, d)
		} else {
			v.saveSessionDraft(c, scope, d, true)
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
	return locales.T("remoteSessionNew")
}

func (v *View) sessionDraftHeader(c *ui.Context, d *hostDraft) {
	t := v.tokens()

	ui.Row(c).FillWidth().Shrink(0).Padding(18, 16, 14, 24).
		Gap(12).AlignItems(ui.Center).Children(func() {
		if d.desktop() {
			uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
				uikit.Icon(c, uikit.IconLaptop, uikit.IconProps{}).TextColor(uikit.Color(t.Color.Text.Strong))
			})
		} else if !d.files {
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
		uikit.IconLabelColumn(c, uikit.SizeLg).Basis(0).PaddingEnd(t.Size.ControlMd).Children(func() {
			uikit.Text(c, v.sessionDraftTitle(d), uikit.TextProps{Style: uikit.TextTitle}).SingleLine()
			subtitle := locales.T("messageTerminalSessionAppearsUnderSessionsAfterSaving")
			if d.desktop() {
				subtitle = locales.T("remoteDesktop") + " · " + d.protocol
			} else if d.quickConnect {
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
	})
}

func (v *View) sessionInput(c *ui.Context, scope app.Scope, d *hostDraft, key, label string, value *string, mono bool) ui.Element {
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
	return v.sessionInputState(c, scope, d, key, value, e)
}

func (v *View) sessionInputState(c *ui.Context, scope app.Scope, d *hostDraft, key string, value *string, e ui.Element) ui.Element {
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
	d.applyReveal(key, e)
	uikit.StyleFormControl(c, e, d.errors[key].String())
	if e.Submitted() {
		d.submitted = true
	}
	return e
}

func (v *View) sessionDraftFields(c *ui.Context, scope app.Scope, d *hostDraft, dismiss func()) {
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
	if d.desktop() {
		v.desktopCredentials(c, scope, d)
	} else {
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
	}
	transition := v.sessionCollapseTransition(c)
	if d.auth != "anonymous" && !(d.protocol == "VNC" && d.vnc.Security == "none") {
		ui.Column(c).Key("auth-" + d.auth).FillWidth().Gap(12).Transition(transition).Children(func() {
			switch d.auth {
			case "password":
				desc := locales.T("messageSaveInSystemCredentialStore")
				if d.desktop() {
					desc = locales.T("desktopVaultHint")
				}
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
			tree := v.groupTree()
			var options []uikit.Option[string]
			for _, g := range tree.Ordered {
				if g.Scope == scope {
					options = append(options, uikit.Option[string]{Value: g.ID, Label: tree.Path[g.ID]})
				}
			}
			options = append(options, uikit.Option[string]{Value: "", Label: locales.T("messageNewGroup2")})
			input := uikit.Select(c, &d.groupID, options, uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageGroup")})
			if input.Changed() {
				if d.groupID == "" {
					d.creatingGroup = true
				} else if g, ok := v.groupByID(d.groupID); ok {
					d.group = g.Name
				}
				d.changed("group")
			}
			return input
		})
	}
}

func (v *View) startAgentProbe(scope app.Scope, d *hostDraft) {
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
		probeFn = app.ProbeSSHAgent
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

func (v *View) sessionPortInput(c *ui.Context, scope app.Scope, d *hostDraft) {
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

func (v *View) sessionPasswordField(c *ui.Context, scope app.Scope, d *hostDraft, key, label, description string, value *string) {
	v.sessionField(c, d, key, label, description, func() ui.Element {
		if d.handles[key] == nil {
			d.handles[key] = &ui.Handle{}
		}
		parts := uikit.PasswordInput(c, value, uikit.InputProps{
			Label: label, Handle: d.handles[key], Mono: true, DeferStyle: true,
		})
		input := v.sessionInputState(c, scope, d, key, value, parts.Input)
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
		} else {
			d.changed("key")
		}
	}
	d.applyReveal("key", input)
	return input
}

func (v *View) sessionCollapseTransition(c *ui.Context) ui.ElementTransition {
	t := v.tokens()
	if v.reduceMotion(c) {
		return ui.ElementTransition{Duration: t.Motion.Duration.Collapse, Enter: &ui.Motion{}, Exit: &ui.Motion{}}
	}
	return ui.ElementTransition{Duration: t.Motion.Duration.Collapse, Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true}}
}

func (v *View) sessionDraftFooter(c *ui.Context, scope app.Scope, d *hostDraft, dismiss func()) {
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
				v.submitQuickConnect(c, scope, d)
			})
			return
		}
		label := locales.T("messageSaveOnly")
		if d.editing {
			label = locales.T("commonSave")
		}
		uikit.Button(c, label, uikit.ButtonProps{Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() {
			v.saveSessionDraft(c, scope, d, false)
		})
		uikit.Button(c, locales.T("messageSaveAndConnect"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Kbd: "↩", Disabled: disabled}).Padding(0, 12).Shrink(0).OnClick(func() {
			v.saveSessionDraft(c, scope, d, true)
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

func (v *View) chooseSessionDirectory(scope app.Scope, d *hostDraft) {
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

func (v *View) startHostDraft(scope app.Scope) {
	v.openSiteDraft(app.NewSiteInput(normalizeScope(scope)), nil)
}

func (v *View) startQuickConnectDraft(scope app.Scope) {
	in := app.NewSiteInput(normalizeScope(scope))
	in.Temporary = true
	v.openSiteDraft(in, nil)
}

func (v *View) startOtherProtocolDraft(id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	target := app.ScopeFiles
	if rec.Endpoint.Protocol == "sftp" {
		target = app.ScopeSSH
	}
	v.switchToScope(target)
	v.openSiteDraft(app.CopySiteInput(rec, target, nil), &rec)
}

func (v *View) startEditHostDraft(id string) {
	rec, ok := v.hostByID(id)
	if !ok {
		return
	}
	v.openSiteDraft(app.EditSiteInput(rec, v.syncSnapshot().Groups), &rec)
}

func (v *View) openSiteDraft(in app.SiteInput, source *app.HostRecord) {
	scope := in.Scope()
	page := v.state(scope)
	page.draft.cancelTest()
	page.draft.cancelAgent()
	d := hostDraft{
		vnc: in.VNC, rdp: in.RDP,
		id: in.ID, editing: in.ID != "", files: scope == app.ScopeFiles, quickConnect: in.Temporary,
		protocol: strings.ToUpper(in.Protocol), auth: in.Auth, keyID: in.KeyID, gateway: in.Gateway,
		name: in.Name, address: in.Host, user: in.User, port: in.Port, portEdited: in.PortEdited,
		group: in.Group, groupID: in.GroupID, legacyAlgorithms: in.LegacyAlgorithms, credentialSource: in.CredentialSource,
		keepalive: in.KeepAlive, healthCheck: in.HealthCheck, initCommand: in.InitCommand,
		termScheme: in.TermScheme, platform: in.Platform, env: in.Env,
		remoteDir: in.Files.RemoteDir, localDir: in.Files.LocalDir, encoding: in.Files.Encoding,
		ftpMode: in.Files.FTPMode, ftpTLS: in.Files.FTPTLS,
	}
	if d.protocol == "" {
		d.protocol = "SSH"
	}
	if source != nil {
		d.system = systemDisplayNameByIndex(source.Endpoint.OS)
		d.passwordSaved = in.CredentialSource != nil || d.editing && source.Endpoint.PasswordSaved
	}
	if d.group == "" && !d.editing && !d.quickConnect {
		groups := v.groupsForScope(scope)
		d.creatingGroup = len(groups) == 0
		if len(groups) > 0 {
			d.group, d.groupID = groups[0].Name, groups[0].ID
		}
		if last, ok := v.groupByID(page.lastGroupID); ok && last.Scope == scope {
			d.group, d.groupID = last.Name, last.ID
		}
	}
	d.advanced = v.modalAdvancedOpen(strings.ToLower(d.protocol)) || d.hasAdvanced()
	d.initState()
	page.draft, page.addHostOpen = d, true
}

func (d *hostDraft) initState() {
	d.errors, d.focused, d.handles = map[string]locales.Text{}, map[string]bool{}, map[string]*ui.Handle{}
	d.generation = profile.NewID()
	d.initialValues, d.initialEnv, d.initialPortEdited = d.inputValues(), slices.Clone(d.env), d.portEdited
	d.initialLegacyAlgorithms = d.legacyAlgorithms
	d.initialRDP, d.initialVNC = d.rdp, d.vnc
}

func (d *hostDraft) inputValues() [23]string {
	return [23]string{
		d.name, d.address, d.user, d.port, d.group, d.groupID, d.system,
		d.protocol, d.auth, d.keyID, d.gateway, d.keepalive, d.initCommand, d.termScheme, d.platform,
		d.remoteDir, d.localDir, d.encoding, d.ftpMode, d.ftpTLS, d.envInput, d.newGroup, d.healthCheck,
	}
}

func (d *hostDraft) dirty() bool {
	return d.rdp != d.initialRDP || d.vnc != d.initialVNC || d.inputValues() != d.initialValues || !slices.Equal(d.env, d.initialEnv) ||
		d.portEdited != d.initialPortEdited || d.legacyAlgorithms != d.initialLegacyAlgorithms ||
		d.passwordChanged || d.passphraseChanged
}

func (d *hostDraft) defaultPort() int {
	return d.input().DefaultPort()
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
	delete(d.errors, field)
	if field == "name" || field == "group" {
		return
	}
	if field == "key" {
		d.passphrase = ""
		d.passphraseChanged = false
	}
	d.cancelTest()
	d.tlsGuide = nil
	d.guideLegacyTLS = false
	d.testVisible = false
	d.testResult = nil
	if field == "protocol" || field == "auth" {
		delete(d.errors, "user")
	}
}

func (d *hostDraft) changeProtocol(protocol string) {
	in := d.input()
	in.ChangeProtocol(protocol)
	if d.desktop() || profile.IsDesktop(in.Protocol) {
		d.cancelAgent()
		d.credentialSource, d.passwordSaved = nil, false
		d.password, d.passphrase, d.keyID = "", "", ""
		d.passwordChanged, d.passphraseChanged = false, false
	}
	d.protocol, d.port, d.auth = strings.ToUpper(in.Protocol), in.Port, in.Auth
	if d.protocol == "" {
		d.protocol = "SSH"
	}
	d.changed("protocol")
}

func (d *hostDraft) hasAdvanced() bool {
	if d.desktop() {
		return *d.displayOptions() != (profile.DisplayOptions{}) ||
			d.protocol == "RDP" && (d.rdp.LegacyTLS || d.rdp.DPI != 0 || d.rdp.PhysicalKeyboard) ||
			d.protocol == "VNC" && d.vnc.Encoding != ""
	}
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
	if d.desktop() {
		if d.protocol == "RDP" && d.rdp.LegacyTLS {
			return locales.T("rdpLegacyTLS")
		}
		return locales.T("remoteDesktop")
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
			parts = append(parts, platformDisplayName(profile.Platform(d.platform)))
		}
	}
	return strings.Join(parts, " · ")
}

func (d *hostDraft) input() app.SiteInput {
	in := app.SiteInput{
		ID: d.id, Name: d.name, Host: d.address, Port: d.port, User: d.user,
		Auth: d.auth, KeyID: d.keyID, Gateway: d.gateway, PortEdited: d.portEdited,
		LegacyAlgorithms: d.legacyAlgorithms, KeepAlive: d.keepalive, HealthCheck: d.healthCheck,
		InitCommand: d.initCommand, TermScheme: d.termScheme, Platform: d.platform, Env: slices.Clone(d.env),
		Group: d.group, GroupID: d.groupID, CreateGroup: d.creatingGroup, Temporary: d.quickConnect,
		Password: d.password, PasswordChanged: d.passwordChanged,
		Passphrase: d.passphrase, PassphraseChanged: d.passphraseChanged,
	}
	if d.passwordSaved {
		in.CredentialSource = d.credentialSource
	}
	if d.creatingGroup {
		in.Group, in.GroupID = d.newGroup, ""
	}
	if d.envInput != "" {
		in.Env = append(in.Env, d.envInput)
	}
	if d.desktop() {
		in.Protocol = strings.ToLower(d.protocol)
		in.RDP, in.VNC = d.rdp, d.vnc
		in.LegacyAlgorithms = false
	} else if d.files {
		in.Protocol = strings.ToLower(d.protocol)
		in.Files = profile.FileOptions{RemoteDir: d.remoteDir, LocalDir: d.localDir, Encoding: d.encoding, FTPMode: d.ftpMode, FTPTLS: d.ftpTLS}
	}
	return in
}

func (v *View) draftError(_ app.Scope, d *hostDraft, field string) locales.Text {
	return locales.FromText(errcode.Key(d.input().FieldError(v.syncSnapshot(), field)))
}

func (d *hostDraft) applyReveal(key string, e ui.Element) {
	if d.revealField == key {
		e.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollCenter})
		d.revealField = ""
	}
}

func (v *View) validateDraft(c *ui.Context, _ app.Scope, d *hostDraft) bool {
	issues := d.input().Issues(v.syncSnapshot())
	d.errors = map[string]locales.Text{}
	for _, issue := range issues {
		d.errors[issue.Field] = locales.FromText(errcode.Key(issue.Code))
	}
	if len(issues) == 0 {
		return true
	}
	field := issues[0].Field
	switch field {
	case "keepalive", "healthCheck", "command", "env", "remoteDir", "localDir", "certificate", "resolution":
		if !d.advanced {
			d.advanced = true
			d.advancedRevealInstant = true
		}
	}
	if d.handles == nil {
		d.handles = map[string]*ui.Handle{}
	}
	if d.handles[field] == nil {
		d.handles[field] = &ui.Handle{}
	}
	d.handles[field].Focus()
	d.revealField = field
	c.Invalidate()
	return false
}

func (v *View) draftEndpoint(d *hostDraft) profile.Endpoint {
	return v.deps.App.SiteEndpoint(d.input())
}

func (v *View) startDraftTest(c *ui.Context, scope app.Scope, d *hostDraft) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || d.testing || !v.validateDraft(c, scope, d) {
		return
	}
	in := d.input()
	generation := d.generation

	ctx, cancel := context.WithCancel(v.baseContext())
	v.testSeq++
	seq := v.testSeq
	d.tlsGuide = nil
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
		res := v.deps.App.TestSite(ctx, in)
		v.runOnUI(func() {
			cur := &v.state(scope).draft
			if cur.generation != generation || cur.testSeq != seq || !cur.testing {
				return
			}
			cur.testing = false
			cur.testCancel = nil
			if res.DesktopPin != "" && cur.desktop() {
				cur.displayOptions().CertificateSHA256 = res.DesktopPin
			}
			cur.testResult = &res
			cur.testVisible = true
			if cur.protocol == "RDP" && !cur.rdp.LegacyTLS {
				cur.tlsGuide = desktophost.NewRDPTLSGuide(res.Err, net.JoinHostPort(profile.NormalizeHost(in.Host), in.Port))
			}
			v.notifyDirty()
		})
	})
}

func (v *View) submitQuickConnect(c *ui.Context, scope app.Scope, d *hostDraft) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || !v.validateDraft(c, scope, d) {
		return
	}
	ep, tempPassword, err := v.deps.App.QuickSite(d.input())
	if err != nil {
		v.persistenceNotice(locales.Fn("messageConnectionFailed2"), err)
		return
	}
	v.closeSessionDraft(d)
	if v.deps.OnQuickConnect != nil {
		v.deps.OnQuickConnect(ep, tempPassword)
	}
	v.notifyDirty()
}

func (v *View) saveSessionDraft(c *ui.Context, scope app.Scope, d *hostDraft, connect bool) {
	if d.saving || d.closing || strings.TrimSpace(d.address) == "" || !v.validateDraft(c, scope, d) {
		return
	}
	d.saving = true
	in, generation := d.input(), d.generation
	tested := d.testResult
	var result app.SavedSite
	v.runCatalogEdit(func(ctx context.Context) error {
		var err error
		result, err = v.deps.App.SaveSite(ctx, in, tested)
		return err
	}, func(err error) {
		if d.generation != generation {
			return
		}
		d.saving = false
		if err != nil {
			v.persistenceNotice(locales.Fn("messageUnableToSaveSession"), err)
			return
		}
		if result.FactsError != nil {
			v.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), result.FactsError)
		}
		v.state(scope).query = ""
		v.closeSessionDraft(d)
		if connect {
			targetScope := result.Scope()
			open := func() {
				v.switchToScope(targetScope)
				v.openHost(targetScope, result.ID)
			}
			if v.deps.Host != nil && v.currentHostSection() != sectionForScope(targetScope) {
				d.afterClose = open
			} else {
				open()
			}
		}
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

func (v *View) sessionAdvanced(c *ui.Context, scope app.Scope, d *hostDraft) {
	reduced := v.reduceMotion(c) || d.advancedRevealInstant
	if d.advanced {
		d.advancedRevealInstant = false
	}
	trigger := uikit.Section(c, &d.advanced, uikit.SectionProps{
		Key:     "advanced",
		Title:   locales.T("messageAdvanced"),
		Summary: d.advancedSummary(),
		Chevron: chevronIcon,
		Reduced: reduced,
	}, func() {
		if d.desktop() {
			v.desktopAdvanced(c, d)
		} else if d.files {
			v.sessionFileAdvanced(c, scope, d)
		} else {
			v.sessionSSHAdvanced(c, scope, d)
		}
	})
	if trigger.Changed() {
		v.setModalAdvancedOpen(strings.ToLower(d.protocol), d.advanced)
	}
}

func (v *View) sessionSSHAdvanced(c *ui.Context, scope app.Scope, d *hostDraft) {
	t := v.tokens()

	v.sessionField(c, d, "platform", locales.T("messageRemoteSystem"), "", func() ui.Element {
		options := []uikit.Option[string]{{Value: "", Label: locales.T("messageDetectAutomatically")}}
		for _, platform := range profile.PlatformOverrides {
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
		Error:          d.errors["env"].String(),
		Mono:           true,
		PreserveCommas: true,
		CommitOnBlur:   true,
		Handle:         d.handles["env"],
		Draft:          &d.envInput,
		Validate: func(value string) error {
			if !profile.ValidEnvironmentEntry(value) {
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
	d.applyReveal("env", result.Root)
	return result.Input
}

func (v *View) sessionFileAdvanced(c *ui.Context, scope app.Scope, d *hostDraft) {
	t := v.tokens()
	v.sessionField(c, d, "remoteDir", locales.T("messageRemoteDirectory"), locales.T("messageDirectoryOpenedAfterConnectingLeaveBlankForTheLoginDirectory"), func() ui.Element {
		return v.sessionInput(c, scope, d, "remoteDir", locales.T("messageRemoteDirectory"), &d.remoteDir, true)
	})
	v.sessionField(c, d, "localDir", locales.T("messageLocalDirectories"), locales.T("messageOpenedWhenShowingTheLocalPaneLeaveBlankForTheDefaultInSettings"), func() ui.Element {
		var input ui.Element
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			input = v.sessionInput(c, scope, d, "localDir", locales.T("messageLocalDirectories"), &d.localDir, true).Basis(0).Grow(1)
			uikit.IconButton(c, folderIcon, uikit.IconButtonProps{
				Key:      "choose-directory",
				Label:    locales.T("messageChooseLocalDirectory"),
				Variant:  uikit.IconFilled,
				Disabled: d.choosingDirectory || v.deps.Dialogs == nil,
			}).Size(t.Size.Control, t.Size.Control).OnClick(func() {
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

func (v *View) siteTransfers(profileID string) []app.TransferTask {
	return v.deps.App.SiteTransfers(profileID)
}

func transferNeedsCancellation(task app.TransferTask) bool {
	return task.State != app.TransferDone || task.Active || task.CleanupPending || task.RemoveRequested
}

func transferStateLabel(task app.TransferTask) string {
	if task.RemoveRequested {
		return locales.T("messageCancellationRequested")
	}
	if task.CleanupPending {
		return locales.T("sessionTransferCleanupPending")
	}
	switch task.State {
	case app.TransferQueued:
		return locales.T("messageQueued")
	case app.TransferRunning:
		return locales.T("messageRunning")
	case app.TransferPaused:
		return locales.T("messagePaused")
	case app.TransferDone:
		return locales.T("messageCompleted")
	default:
		return locales.T("messageTransferFailed2")
	}
}

func (v *View) deleteSiteDialogContents(c *ui.Context, scope app.Scope, parts uikit.ModalParts) bool {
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
						if task.Owner == app.OwnerMCP {
							source = "MCP"
						}
						uikit.Badge(c, source, uikit.BadgeProps{})
						uikit.Text(c, task.Entry.Name, uikit.TextProps{}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						uikit.Badge(c, transferStateLabel(task), uikit.BadgeProps{})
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

func (v *View) confirmDeleteSite(scope app.Scope) {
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
	v.siteDeleting = profileID
	v.notifyDirty()
	v.workers.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(v.baseContext()), 20*time.Second)
		defer cancel()
		err := v.deps.App.DeleteSite(ctx, profileID)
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
