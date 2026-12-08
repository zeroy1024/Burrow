package desktop

import (
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

var errAppUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

type applicationSecurityState struct {
	ready, initialized, busy, changing bool
	migration, requirePassword         bool
	status, password                   string
	errorText                          locales.Text
	dialog                             *protectionDraft
	migrationKey                       *migrationPassphraseError
	migrationPassword                  *migrationCredentialError
	migrationPhrases                   map[string]string
}

const (
	protectionCurrent = iota
	protectionNew
	protectionConfirm
	protectionFieldCount
)

type protectionFieldState struct {
	handle    ui.Handle
	focused   bool
	errorText locales.Text
}

type protectionDraft struct {
	modal                            uikit.ModalController
	kind, current, password, confirm string
	errorText                        locales.Text
	verificationError                locales.Text
	fields                           [protectionFieldCount]protectionFieldState
	submitted                        bool
}

type appLifecyclePhase = coreapp.Phase

const (
	phaseBooting   = coreapp.PhaseBooting
	phaseLocked    = coreapp.PhaseLocked
	phaseReady     = coreapp.PhaseReady
	phaseMigrating = coreapp.PhaseMigrating
	phaseQuitting  = coreapp.PhaseQuitting
)

func (a *app) lifecyclePhase() appLifecyclePhase {
	if a.quitPending || a.quitReady || (a.core != nil && a.core.Transfer().Snapshot().Quitting) || (a.ctx != nil && a.ctx.Err() != nil) {
		return phaseQuitting
	}
	if !a.security.ready {
		if a.security.migration || a.security.status == "migration" {
			return phaseMigrating
		}
		if a.security.status == "locked" || a.security.status == "blocked" || a.security.requirePassword {
			return phaseLocked
		}
		return phaseBooting
	}
	if a.security.changing {
		return phaseLocked
	}
	if a.migrationStage != "" {
		return phaseMigrating
	}
	return phaseReady
}

func (a *app) businessReady() bool {
	return a.lifecyclePhase() == phaseReady
}

// syncLifecycle publishes the UI-thread lifecycle phase for background readers
// such as the updater and closes updateReadyCh on first entry into phaseReady.
func (a *app) syncLifecycle() {
	phase := a.lifecyclePhase()
	a.publishedPhase.Store(uint32(phase))
	if a.core != nil {
		a.core.SetPhase(phase)
	}
	if phase == phaseReady && a.updateReadyCh != nil {
		a.updateReadyOnce.Do(func() { close(a.updateReadyCh) })
	}
}

func (a *app) updatesAllowed() bool {
	if a.core != nil {
		return a.core.BusinessReady()
	}
	return appLifecyclePhase(a.publishedPhase.Load()) == phaseReady
}

func (a *app) initializeBusiness() error {
	if a.security.initialized {
		return errors.New("application already initialized")
	}
	a.syncCatalogView()
	loadErrs := a.catalogSvc().LoadErrors()
	if loadErrs.Preferences != nil {
		return loadErrs.Preferences
	}
	a.catalogError = loadErrs.Catalog
	if a.catalogError != nil {
		return a.catalogError
	}
	if a.core != nil {
		if wsErr := a.core.WorkspaceLoadErr(); wsErr != nil {
			a.catalogError = wsErr
			return wsErr
		}
	}
	a.files.ratio = theme.Current().Opacity.SplitDefaultRatio
	a.files.activeRemote = true
	a.files.localPaths = map[string]string{}
	if err := a.applyLoadedFilePreferences(); err != nil {
		return err
	}
	if loadErrs.HostFacts != nil {
		a.persistenceNotice(locales.Fn("messageUnableToReadHostInformation"), loadErrs.HostFacts)
	}
	if a.core != nil {
		a.savedWorkspace = a.core.SavedWorkspace()
	}
	a.restoreWorkspace()
	if a.core != nil {
		if err := a.core.Transfer().Snapshot().StoreErr; err != nil {
			return err
		}
		if a.prefs.RestoreSessions {
			a.core.Transfer().ReconcileViews(a.activeTransferViewMap())
		} else {
			a.core.Transfer().ReconcileViews(nil)
		}
		a.core.Transfer().SetMaxConcurrent(a.prefs.TransferParallel)
	}
	a.initMCPUI()
	a.security.initialized = true
	a.security.ready = true
	a.security.status = "ready"
	a.security.errorText = locales.Text{}
	a.security.password = ""
	for id := range a.security.migrationPhrases {
		delete(a.security.migrationPhrases, id)
	}
	a.security.migrationKey = nil
	a.security.migrationPassword = nil
	a.security.migration = false
	a.syncLifecycle()
	if err := a.initMCPBackend(); err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToInitializeMcp"), err)
	}
	if len(a.tabs.Items) > 0 && a.section == sectionSSH {
		a.activateTab(a.tabs.Active)
	}
	a.startMCPBackend()
	a.refreshTray()
	return nil
}

func (a *app) completeStartup(err error) {
	a.security.busy = false
	if a.ctx.Err() != nil {
		return
	}
	if err == nil {
		err = a.initializeBusiness()
	}
	if err != nil {
		a.security.errorText = locales.ErrorText(err)
		a.security.status = "blocked"
		a.syncLifecycle()
	}
	a.window.Invalidate()
}

func (a *app) beginStartup() {
	if a.core == nil || a.core.Vault() == nil || a.security.busy || a.security.ready {
		return
	}
	status := a.core.Catalog().VaultStatus()
	if status.State == "pending_migration" {
		a.security.status = "migration"
		a.syncLifecycle()
		return
	}
	if status.State == "ready" && status.RequirePassword && !status.Unlocked {
		a.security.status = "locked"
		a.syncLifecycle()
		return
	}
	if a.security.status != "blocked" && a.prefsLoadErr == nil {
		a.splash.arm()
	}
	a.security.busy = true
	bootErr := a.coreBootErr
	a.coreBootErr = nil
	a.sshWorkers.Go(func() {
		err := bootErr
		if err == nil && status.State == "pending_init" {
			err = a.core.Catalog().InitVault(a.ctx, nil, nil)
		}
		a.window.Update(func() { a.completeStartup(err) })
	})
}

func (a *app) submitStartup() {
	if a.security.busy || a.core == nil || a.core.Vault() == nil || a.security.status == "blocked" {
		return
	}
	a.security.busy = true
	a.security.errorText = locales.Text{}
	state := a.core.Catalog().VaultStatus().State
	input := []byte(a.security.password)
	a.security.password = ""
	phrases := map[string]string{}
	for id, phrase := range a.security.migrationPhrases {
		phrases[id] = phrase
	}
	if a.security.migrationKey != nil {
		phrases[a.security.migrationKey.ID] = string(input)
	}
	if a.security.migrationPassword != nil {
		phrases[a.security.migrationPassword.ID] = string(input)
	}
	a.sshWorkers.Go(func() {
		defer clear(input)
		var err error
		if state == "pending_migration" {
			err = a.core.MigrateLegacyVault(a.ctx, phrases)
		} else {
			err = a.core.UnlockVault(a.ctx, input)
		}
		a.window.Update(func() {
			if a.ctx.Err() != nil {
				return
			}
			var missing *migrationPassphraseError
			var missingPassword *migrationCredentialError
			if errors.As(err, &missing) || errors.As(err, &missingPassword) {
				a.security.migrationKey = missing
				a.security.migrationPassword = missingPassword
				a.security.migrationPhrases = phrases
			}
			if err != nil {
				a.security.busy = false
				a.security.errorText = locales.ErrorText(err)
				if a.core.Catalog().VaultStatus().Blocked {
					a.security.status = "blocked"
					a.syncLifecycle()
				}
				a.window.Invalidate()
				return
			}
			a.completeStartup(nil)
		})
	})
}

func (a *app) startupView(c *ui.Context) {
	t := theme.Current()
	a.theme = uikit.Install(c)
	c.Root().Background(uikit.Color(t.Color.Bg.Window))
	ui.Column(c).Fill().Children(func() {
		uikit.TitleBar(c).FillWidth()
		ui.Column(c).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			uikit.Card(c).Width(t.Size.CredentialModal).Padding(24).Children(func() {
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					uikit.Text(c, "Burrow", uikit.TextProps{Style: uikit.TextTitle})
					migration := a.security.migration
					title := locales.T("messageEnterYourUnlockPasswordToOpenTheApp")
					if !a.security.requirePassword {
						title = locales.T("messageOpeningTheApp")
					}
					if a.security.status == "blocked" {
						title = locales.T("messageUnableToOpenTheApp")
					}
					if migration {
						title = locales.T("messageMigrateSavedCredentials")
					}
					if a.security.status == "blocked" {
						title = locales.T("messageUnableToOpenTheApp")
					}
					uikit.Text(c, title, uikit.TextProps{Style: uikit.TextBodyStrong})
					if migration {
						uikit.Text(
							c,
							locales.T("messageReadExistingSystemCredentialsAndManagedKeysOnceToMigrateThemNormalUse"),
							uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
						)
					}
					showPassword := !migration && a.security.requirePassword || a.security.migrationKey != nil || a.security.migrationPassword != nil
					submitted := false
					if showPassword && a.security.status != "blocked" {
						label := locales.T("messageUnlockPassword")
						if a.security.migrationKey != nil {
							label = locales.T("messageOriginalKeyPassphrase")
						}
						if a.security.migrationPassword != nil {
							label = locales.T("messageSessionPassword")
						}
						field := uikit.PasswordInput(c, &a.security.password, uikit.InputProps{Label: label, Disabled: a.security.busy})
						submitted = field.Input.AutoFocus().Submitted()
					}
					if !a.security.errorText.Empty() {
						uikit.Banner(c, a.security.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
					}
					if a.security.busy {
						uikit.Text(c, locales.T("messageProcessing"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
					}
					ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
						uikit.Button(c, locales.T("messageQuitApp"), uikit.ButtonProps{}).OnClick(func() { mygo.App.Quit() })
						if a.coreVault() != nil && a.security.status != "blocked" && (migration || a.security.requirePassword) {
							label := locales.T("messageUnlock")
							if migration {
								label = locales.T("messageReadAndMigrateCredentials")
							}
							if uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: a.security.busy}).Clicked() || submitted {
								a.submitStartup()
							}
						}
					})
				})
			})
		})
	})
}

func (a *app) applicationSecuritySettings(c *ui.Context) {
	on := a.security.requirePassword
	fields := []settingField{
		{"MessageRequireUnlockingWhenOpeningTheApp", locales.T("messageRequireUnlockingWhenOpeningTheApp"), "", locales.T("messageRequireTheUnlockPasswordEachTimeBurrowStarts"), func() {
			selected := on
			if uikit.Switch(c, &selected, uikit.ToggleProps{
				Label: locales.T("messageRequireUnlockingWhenOpeningTheApp"), Disabled: a.credentials.busy || a.catalogSaving || a.security.changing,
				Motion: a.motion(c),
			}).Changed() {
				kind := "enable"
				if on {
					kind = "disable"
				}
				a.security.dialog = &protectionDraft{kind: kind}
			}
		}},
	}
	if on {
		fields = append(fields, settingField{"change-password", locales.T("messageChangePassword"), "", "", func() {
			uikit.Button(
				c,
				locales.T("messageChangePassword2"),
				uikit.ButtonProps{Disabled: a.credentials.busy || a.catalogSaving || a.security.changing},
			).OnClick(func() { a.security.dialog = &protectionDraft{kind: "change"} })
		}})
	}
	a.settingsGroup(c, "MessageAppUnlock", locales.T("messageAppUnlock"), "", fields)
}

func (a *app) applicationSecurityDialog(c *ui.Context) {
	d := a.security.dialog
	if d == nil {
		return
	}
	t := theme.Current()
	title := locales.T("messageSetUnlockPassword")
	if d.kind == "change" {
		title = locales.T("messageChangeUnlockPassword")
	}
	if d.kind == "disable" {
		title = locales.T("messageDisableAppUnlock")
	}
	d.submitted = false
	open := true
	submit := false
	props := uikit.ModalProps{
		Controller: &d.modal,
		Title:      title,
		Width:      t.Size.CredentialModal,
		Disabled:   a.security.changing,
		Motion:     a.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Justify(ui.End).Children(func() {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: a.security.changing}).
					OnClick(parts.RequestDismiss)
				submit = uikit.Button(c, locales.T("commonSave"), uikit.ButtonProps{
					Variant: uikit.ButtonPrimary, Disabled: a.security.changing,
				}).Clicked()
			})
		},
	}
	result := uikit.Modal(
		c.Key("application-security").Key(d),
		&open,
		props,
		func(parts uikit.ModalParts) {
			uikit.ModalBody(c).Children(func() {
				if d.kind != "enable" {
					d.passwordField(
						c,
						protectionCurrent,
						locales.T("messageCurrentPassword"),
						&d.current,
					)
				}
				if d.kind != "disable" {
					d.passwordField(
						c,
						protectionNew,
						locales.T("messageNewPassword"),
						&d.password,
					)
					d.passwordField(
						c,
						protectionConfirm,
						locales.T("messageConfirmPassword"),
						&d.confirm,
					)
					uikit.Text(c, locales.T("messageKeepYourUnlockPasswordSafeSavedPasswordsAndManagedPrivateKeysCannotBe"),
						uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).FillWidth()
				} else {
					uikit.Text(c, locales.T("messageBurrowWillOpenWithoutAnUnlockPasswordYourSavedCredentialsWillBeKept"),
						uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).FillWidth()
				}
				if !d.errorText.Empty() {
					uikit.Banner(c, d.errorText.String(), uikit.BannerProps{
						Tone: uikit.ToneDanger, Icon: sessionAlertIcon,
					})
				}
				if a.security.changing {
					uikit.Text(c, locales.T("messageProcessing"), uikit.TextProps{
						Style: uikit.TextFootnote, Tone: uikit.ToneSecondary,
					})
				}
			})
		},
	)
	if (submit || result.Submit || d.submitted) && !a.security.changing {
		a.changeApplicationProtection(d)
	}
	if result.Dismissed && !a.security.changing {
		d.current, d.password, d.confirm = "", "", ""
		a.security.dialog = nil
	}
}

func (d *protectionDraft) fieldError(field int) locales.Text {
	switch field {
	case protectionCurrent:
		if d.current == "" {
			return locales.Key("messageEnterTheCurrentPassword")
		}
		return d.verificationError
	case protectionNew:
		if d.password == "" {
			return locales.Key("messageEnterANewPassword")
		}
		if err := vault.ValidatePassword(d.password); err != nil {
			return locales.ErrorText(err)
		}
	case protectionConfirm:
		if d.confirm == "" {
			return locales.Key("messageEnterTheNewPasswordAgain")
		}
		if d.confirm != d.password {
			return locales.Key("messageThePasswordsDoNotMatch")
		}
	}
	return locales.Text{}
}

func (d *protectionDraft) validate() bool {
	fields := []int{protectionCurrent, protectionNew, protectionConfirm}
	if d.kind == "enable" {
		fields = fields[1:]
	}
	if d.kind == "disable" {
		fields = fields[:1]
	}
	first := -1
	for _, field := range fields {
		message := d.fieldError(field)
		d.fields[field].errorText = message
		if !message.Empty() && first == -1 {
			first = field
		}
	}
	if first != -1 {
		d.fields[first].handle.Focus()
		return false
	}
	return true
}

func (d *protectionDraft) passwordField(c *ui.Context, field int, label string, value *string) {
	state := &d.fields[field]
	parts := uikit.FormRow(c, label, uikit.FormRowProps{Key: field}, func() ui.Element {
		input := uikit.PasswordInput(c, value, uikit.InputProps{
			Label: label, Handle: &state.handle, DeferStyle: true,
		}).Input.FillWidth()
		first := field == protectionCurrent || d.kind == "enable" && field == protectionNew
		if first {
			input.AutoFocus()
		}
		if input.Changed() {
			state.errorText = locales.Text{}
			d.errorText = locales.Text{}
			if field == protectionCurrent {
				d.verificationError = locales.Text{}
			}
			if field == protectionNew && d.confirm != "" {
				d.fields[protectionConfirm].errorText = d.fieldError(protectionConfirm)
			}
		}
		if state.focused && !input.Focused() {
			state.errorText = d.fieldError(field)
		}
		state.focused = input.Focused()
		uikit.StyleFormControl(input, state.errorText.String())
		if input.Submitted() {
			d.submitted = true
		}
		return input
	})
	parts.Body.Children(func() {
		if !state.errorText.Empty() {
			uikit.FieldMessage(c, state.errorText.String(), uikit.FieldMessageProps{
				Tone: uikit.ToneDanger,
			})
		}
	})
}

func (a *app) changeApplicationProtection(d *protectionDraft) {
	if !a.businessReady() || a.credentials.busy || a.catalogSaving || a.savingSession() || a.core == nil {
		return
	}
	if !d.validate() {
		a.window.Invalidate()
		return
	}
	protected := d.kind != "disable"
	req := svccatalog.ProtectionChangeRequest{
		Kind:    svccatalog.ProtectionChangeKind(d.kind),
		Current: d.current,
		New:     d.password,
		Confirm: d.confirm,
	}
	a.security.changing = true
	a.syncLifecycle()
	a.refreshTray()
	d.errorText = locales.Text{}
	ctx := a.appCtx()
	a.sshWorkers.Go(func() {
		err := a.core.ChangeVaultProtection(ctx, req)
		req.Current, req.New, req.Confirm = "", "", ""
		a.dispatchUI(func() {
			a.security.changing = false
			defer a.refreshTray()
			var cleanup *protectionCleanupError
			if err != nil && !errors.As(err, &cleanup) {
				if errors.Is(err, vault.ErrUnlock) {
					d.verificationError = locales.ErrorText(err)
					d.fields[protectionCurrent].errorText = d.verificationError
					d.fields[protectionCurrent].handle.Focus()
				} else {
					d.errorText = locales.ErrorText(err)
				}
				status := a.core.Catalog().VaultStatus()
				if !status.Unlocked {
					a.security.ready = false
					a.security.status = "blocked"
					a.security.errorText = locales.ErrorText(err)
					a.syncLifecycle()
				} else {
					a.syncLifecycle()
				}
				if a.window != nil {
					a.window.Invalidate()
				}
				return
			}
			a.syncLifecycle()
			d.current, d.password, d.confirm = "", "", ""
			d.modal.Close()
			a.security.requirePassword = protected
			if cleanup != nil {
				a.credentials.notice = locales.Concat(
					locales.Key("messageUnlockSettingsSavedButPreviousUnlockMaterialCouldNotBeCleanedUp"),
					locales.ErrorText(cleanup.Cause),
				)
			}
			if a.window != nil {
				a.window.Invalidate()
			}
		})
	})
}

type protectionCleanupError = svccatalog.ProtectionCleanupError

func (a *app) securitySettingsMatch() bool {
	return a.settingMatches(
		locales.T("messageAppUnlock"),
		"打开应用时需要解锁 修改密码 解锁密码 application unlock password",
	)
}

func (a *app) clearSecurityInputs() {
	a.security.password = ""
	if d := a.gatewayUI.draft; d != nil {
		d.wg.private, d.wg.psk = "", ""
	}
	if d := a.security.dialog; d != nil {
		d.current, d.password, d.confirm = "", "", ""
	}
	for id := range a.security.migrationPhrases {
		delete(a.security.migrationPhrases, id)
	}
}
