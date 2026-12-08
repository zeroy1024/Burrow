package settingsview

import (
	"errors"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

var errAppUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

type securityState struct {
	busy, changing             bool
	migration, requirePassword bool
	status, password           string
	errorText                  locales.Text
	dialog                     *protectionDraft
	unlockModalOpen            bool
	unlockModalCtrl            uikit.ModalController
	migrationKey               *svccatalog.MigrationPassphraseError
	migrationPassword          *svccatalog.MigrationCredentialError
	migrationPhrases           map[string]string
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

func (v *View) syncVaultStatus() {
	if v.deps.App == nil || v.security.changing || v.security.busy {
		return
	}
	if v.deps.App.Vault() == nil {
		if st := v.deps.App.Catalog().VaultStatus(); st.Blocked {
			v.security.status = "blocked"
			if st.Error != "" && v.security.errorText.Empty() {
				v.security.errorText = locales.Raw(st.Error)
			}
		}
		return
	}
	st := v.deps.App.Catalog().VaultStatus()
	v.security.requirePassword = st.RequirePassword
	v.security.migration = st.State == "pending_migration"
	switch {
	case st.Blocked:
		v.security.status = "blocked"
	case st.State == "pending_migration":
		v.security.status = "migration"
	case st.State == "ready" && st.RequirePassword && !st.Unlocked:
		v.security.status = "locked"
	case st.Unlocked && v.deps.App.BusinessReady():
		v.security.status = "ready"
	}
}

// OpenProtectionDialog opens the vault password protection dialog for enabling,
// changing, or disabling password protection.
func (v *View) OpenProtectionDialog(kind svccatalog.ProtectionChangeKind) {
	if v.credentials.busy || v.security.changing || v.externalBusy() {
		return
	}
	v.security.dialog = &protectionDraft{kind: string(kind)}
	v.invalidate()
}

// ProtectionChanging reports whether a vault password protection rekey
// operation is currently in flight.
func (v *View) ProtectionChanging() bool {
	return v != nil && v.security.changing
}

// OpenUnlock opens the unlock / legacy vault migration modal.
func (v *View) OpenUnlock() {
	if v == nil {
		return
	}
	v.syncVaultStatus()
	v.security.unlockModalOpen = true
	v.invalidate()
}

// CloseUnlock closes the unlock modal when no unlock operation is in flight.
func (v *View) CloseUnlock() {
	if v == nil || v.security.busy {
		return
	}
	v.security.password = ""
	v.security.unlockModalOpen = false
	v.invalidate()
}

// SetStartupError marks the startup unlock screen blocked with err.
func (v *View) SetStartupError(err error) {
	if v == nil || err == nil {
		return
	}
	v.security.errorText = locales.ErrorText(err)
	v.security.status = "blocked"
	v.invalidate()
}

// SubmitUnlock submits the entered unlock password or legacy migration
// credential off the UI thread.
func (v *View) SubmitUnlock() {
	v.submitStartup()
}

func (v *View) submitStartup() {
	if v.security.busy || v.deps.App == nil || v.deps.App.Vault() == nil || v.security.status == "blocked" {
		return
	}
	v.security.busy = true
	v.security.errorText = locales.Text{}
	state := v.deps.App.Catalog().VaultStatus().State
	input := []byte(v.security.password)
	v.security.password = ""
	phrases := map[string]string{}
	for id, phrase := range v.security.migrationPhrases {
		phrases[id] = phrase
	}
	if v.security.migrationKey != nil {
		phrases[v.security.migrationKey.ID] = string(input)
	}
	if v.security.migrationPassword != nil {
		phrases[v.security.migrationPassword.ID] = string(input)
	}
	ctx := v.appCtx()
	v.workers.Go(func() {
		defer clear(input)
		var err error
		if state == "pending_migration" {
			err = v.deps.App.MigrateLegacyVault(ctx, phrases)
		} else {
			err = v.deps.App.UnlockVault(ctx, input)
		}
		if ctx.Err() != nil {
			return
		}
		v.runOnUI(func() {
			if ctx.Err() != nil {
				return
			}
			var missing *svccatalog.MigrationPassphraseError
			var missingPassword *svccatalog.MigrationCredentialError
			if errors.As(err, &missing) || errors.As(err, &missingPassword) {
				v.security.migrationKey = missing
				v.security.migrationPassword = missingPassword
				v.security.migrationPhrases = phrases
			}
			v.security.busy = false
			if err != nil {
				v.security.errorText = locales.ErrorText(err)
				if v.deps.App.Catalog().VaultStatus().Blocked {
					v.security.status = "blocked"
					if v.deps.OnVaultLocked != nil {
						v.deps.OnVaultLocked()
					}
				}
				v.invalidate()
				return
			}
			v.security.errorText = locales.Text{}
			v.security.password = ""
			for id := range v.security.migrationPhrases {
				delete(v.security.migrationPhrases, id)
			}
			v.security.migrationKey = nil
			v.security.migrationPassword = nil
			v.security.migration = false
			v.security.status = "ready"
			if v.security.unlockModalOpen {
				v.security.unlockModalCtrl.Close()
			}
			v.syncFromCatalog()
			if v.deps.OnVaultUnlocked != nil {
				v.deps.OnVaultUnlocked()
			}
			if v.deps.OnVaultStatusChanged != nil {
				v.deps.OnVaultStatusChanged()
			}
			v.invalidate()
		})
	})
}

// RenderUnlockScreen renders the standalone startup unlock / legacy credential
// migration screen when the application launches with a locked or pending vault.
func (v *View) RenderUnlockScreen(c *ui.Context) {
	if v == nil {
		return
	}
	v.syncVaultStatus()
	t := v.palette()
	uikit.Install(c)
	c.Root().Background(uikit.Color(t.Color.Bg.Window))
	ui.Column(c).Fill().Children(func() {
		uikit.TitleBar(c).FillWidth()
		ui.Column(c).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			uikit.Card(c).Width(t.Size.CredentialModal).Padding(24).Children(func() {
				v.renderUnlockForm(c, true, nil)
			})
		})
	})
}

func (v *View) unlockModal(c *ui.Context) {
	if !v.security.unlockModalOpen {
		return
	}
	t := v.palette()
	open := true
	title := locales.T("messageUnlock")
	if v.security.migration {
		title = locales.T("messageMigrateSavedCredentials")
	}
	result := uikit.Modal(
		c.Key("vault-unlock-modal"),
		&open,
		uikit.ModalProps{
			Controller: &v.security.unlockModalCtrl,
			Title:      title,
			Width:      t.Size.CredentialModal,
			Disabled:   v.security.busy,
			Motion:     v.motion(c),
		},
		func(parts uikit.ModalParts) {
			uikit.ModalBody(c).Children(func() {
				v.renderUnlockForm(c, false, parts.RequestDismiss)
			})
		},
	)
	if result.Dismissed && !v.security.busy {
		v.security.password = ""
		v.security.unlockModalOpen = false
	}
}

func (v *View) renderUnlockForm(c *ui.Context, startupMode bool, onCancel func()) {
	ui.Column(c).FillWidth().Gap(16).Children(func() {
		if startupMode {
			uikit.Text(c, "Burrow", uikit.TextProps{Style: uikit.TextTitle})
		}
		migration := v.security.migration
		title := locales.T("messageEnterYourUnlockPasswordToOpenTheApp")
		if !v.security.requirePassword {
			title = locales.T("messageOpeningTheApp")
		}
		if migration {
			title = locales.T("messageMigrateSavedCredentials")
		}
		if v.security.status == "blocked" {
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
		showPassword := !migration && v.security.requirePassword || v.security.migrationKey != nil || v.security.migrationPassword != nil
		submitted := false
		if showPassword && v.security.status != "blocked" {
			label := locales.T("messageUnlockPassword")
			if v.security.migrationKey != nil {
				label = locales.T("messageOriginalKeyPassphrase")
			}
			if v.security.migrationPassword != nil {
				label = locales.T("messageSessionPassword")
			}
			field := uikit.PasswordInput(c, &v.security.password, uikit.InputProps{Label: label, Disabled: v.security.busy})
			submitted = field.Input.AutoFocus().Submitted()
		}
		if !v.security.errorText.Empty() {
			uikit.Banner(c, v.security.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		if v.security.busy {
			uikit.Text(c, locales.T("messageProcessing"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		}
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			if startupMode {
				uikit.Button(c, locales.T("messageQuitApp"), uikit.ButtonProps{}).OnClick(v.requestQuit)
			} else if onCancel != nil {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: v.security.busy}).OnClick(onCancel)
			}
			if v.coreVault() != nil && v.security.status != "blocked" && (migration || v.security.requirePassword) {
				label := locales.T("messageUnlock")
				if migration {
					label = locales.T("messageReadAndMigrateCredentials")
				}
				if uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: v.security.busy}).Clicked() || submitted {
					v.submitStartup()
				}
			}
		})
	})
}

func (v *View) applicationSecuritySettings(c *ui.Context) {
	on := v.security.requirePassword
	disabled := v.credentials.busy || v.security.changing || v.externalBusy()
	fields := []settingField{
		{
			id: "MessageRequireUnlockingWhenOpeningTheApp", label: locales.T("messageRequireUnlockingWhenOpeningTheApp"),
			help: locales.T("messageRequireTheUnlockPasswordEachTimeBurrowStarts"),
			control: func() {
				selected := on
				if uikit.Switch(c, &selected, uikit.ToggleProps{
					Label:    locales.T("messageRequireUnlockingWhenOpeningTheApp"),
					Disabled: disabled,
					Motion:   v.motion(c),
				}).Changed() {
					kind := svccatalog.ProtectionEnable
					if on {
						kind = svccatalog.ProtectionDisable
					}
					v.OpenProtectionDialog(kind)
				}
			},
		},
	}
	if on {
		fields = append(fields, settingField{
			id: "change-password", label: locales.T("messageChangePassword"),
			control: func() {
				uikit.Button(c, locales.T("messageChangePassword2"), uikit.ButtonProps{Disabled: disabled}).
					OnClick(func() { v.OpenProtectionDialog(svccatalog.ProtectionChange) })
			},
		})
	}
	v.settingsGroup(c, "MessageAppUnlock", locales.T("messageAppUnlock"), "", fields)
}

func (v *View) applicationSecurityDialog(c *ui.Context) {
	d := v.security.dialog
	if d == nil {
		return
	}
	t := v.palette()
	title := locales.T("messageSetUnlockPassword")
	switch d.kind {
	case string(svccatalog.ProtectionChange):
		title = locales.T("messageChangeUnlockPassword")
	case string(svccatalog.ProtectionDisable):
		title = locales.T("messageDisableAppUnlock")
	}
	d.submitted = false
	open := true
	submit := false
	props := uikit.ModalProps{
		Controller: &d.modal,
		Title:      title,
		Width:      t.Size.CredentialModal,
		Disabled:   v.security.changing,
		Motion:     v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Justify(ui.End).Children(func() {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: v.security.changing}).
					OnClick(parts.RequestDismiss)
				submit = uikit.Button(c, locales.T("commonSave"), uikit.ButtonProps{
					Variant: uikit.ButtonPrimary, Disabled: v.security.changing,
				}).Clicked()
			})
		},
	}
	result := uikit.Modal(
		c.Key("application-security").Key(d),
		&open,
		props,
		func(uikit.ModalParts) {
			uikit.ModalBody(c).Children(func() {
				if d.kind != string(svccatalog.ProtectionEnable) {
					d.passwordField(c, protectionCurrent, locales.T("messageCurrentPassword"), &d.current)
				}
				if d.kind != string(svccatalog.ProtectionDisable) {
					d.passwordField(c, protectionNew, locales.T("messageNewPassword"), &d.password)
					d.passwordField(c, protectionConfirm, locales.T("messageConfirmPassword"), &d.confirm)
					uikit.Text(c, locales.T("messageKeepYourUnlockPasswordSafeSavedPasswordsAndManagedPrivateKeysCannotBe"),
						uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).FillWidth()
				} else {
					uikit.Text(c, locales.T("messageBurrowWillOpenWithoutAnUnlockPasswordYourSavedCredentialsWillBeKept"),
						uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).FillWidth()
				}
				if !d.errorText.Empty() {
					uikit.Banner(c, d.errorText.String(), uikit.BannerProps{
						Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle),
					})
				}
				if v.security.changing {
					uikit.Text(c, locales.T("messageProcessing"), uikit.TextProps{
						Style: uikit.TextFootnote, Tone: uikit.ToneSecondary,
					})
				}
			})
		},
	)
	if (submit || result.Submit || d.submitted) && !v.security.changing {
		v.changeApplicationProtection(d)
	}
	if result.Dismissed && !v.security.changing {
		d.current, d.password, d.confirm = "", "", ""
		v.security.dialog = nil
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
	if d.kind == string(svccatalog.ProtectionEnable) {
		fields = fields[1:]
	}
	if d.kind == string(svccatalog.ProtectionDisable) {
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
		first := field == protectionCurrent || d.kind == string(svccatalog.ProtectionEnable) && field == protectionNew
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
			uikit.FieldMessage(c, state.errorText.String(), uikit.FieldMessageProps{Tone: uikit.ToneDanger})
		}
	})
}

func (v *View) changeApplicationProtection(d *protectionDraft) {
	if !v.businessReady() || v.credentials.busy || v.externalBusy() || v.deps.App == nil {
		return
	}
	if !d.validate() {
		v.invalidate()
		return
	}
	protected := d.kind != string(svccatalog.ProtectionDisable)
	req := svccatalog.ProtectionChangeRequest{
		Kind:    svccatalog.ProtectionChangeKind(d.kind),
		Current: d.current,
		New:     d.password,
		Confirm: d.confirm,
	}
	v.security.changing = true
	d.errorText = locales.Text{}
	if v.deps.OnVaultStatusChanged != nil {
		v.deps.OnVaultStatusChanged()
	}
	v.invalidate()

	ctx := v.appCtx()
	v.workers.Go(func() {
		err := v.deps.App.ChangeVaultProtection(ctx, req)
		req.Current, req.New, req.Confirm = "", "", ""
		v.runOnUI(func() {
			v.security.changing = false
			var cleanup *svccatalog.ProtectionCleanupError
			if err != nil && !errors.As(err, &cleanup) {
				if errors.Is(err, vault.ErrUnlock) {
					d.verificationError = locales.ErrorText(err)
					d.fields[protectionCurrent].errorText = d.verificationError
					d.fields[protectionCurrent].handle.Focus()
				} else {
					d.errorText = locales.ErrorText(err)
				}
				status := v.deps.App.Catalog().VaultStatus()
				if !status.Unlocked {
					v.security.status = "blocked"
					v.security.errorText = locales.ErrorText(err)
					if v.deps.OnVaultLocked != nil {
						v.deps.OnVaultLocked()
					}
				}
				if v.deps.OnVaultStatusChanged != nil {
					v.deps.OnVaultStatusChanged()
				}
				v.invalidate()
				return
			}
			d.current, d.password, d.confirm = "", "", ""
			d.modal.Close()
			v.security.requirePassword = protected
			if cleanup != nil {
				v.credentials.notice = locales.Concat(
					locales.Key("messageUnlockSettingsSavedButPreviousUnlockMaterialCouldNotBeCleanedUp"),
					locales.ErrorText(cleanup.Cause),
				)
			}
			if v.deps.OnVaultStatusChanged != nil {
				v.deps.OnVaultStatusChanged()
			}
			v.invalidate()
		})
	})
}

var securitySearchKeywords = sync.OnceValue(func() string {
	return bilingualKeywords(
		"messageAppUnlock", "messageRequireUnlockingWhenOpeningTheApp",
		"messageChangePassword", "messageUnlockPassword",
	) + " application unlock password"
})

func (v *View) securitySettingsMatch() bool {
	return v.SettingMatches(locales.T("messageAppUnlock"), securitySearchKeywords())
}

func (v *View) clearSecurityInputs() {
	v.security.password = ""
	if d := v.security.dialog; d != nil {
		d.current, d.password, d.confirm = "", "", ""
	}
	for id := range v.security.migrationPhrases {
		delete(v.security.migrationPhrases, id)
	}
}
