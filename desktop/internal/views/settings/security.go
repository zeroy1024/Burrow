package settingsview

import (
	"errors"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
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
	migrationKey               *app.MigrationPassphraseError
	migrationPassword          *app.MigrationCredentialError
	migrationPhrases           map[string]string
}

type protectionFieldState struct {
	handle    ui.Handle
	focused   bool
	errorText locales.Text
}

type protectionDraft struct {
	modal                      uikit.ModalController
	kind                       app.ProtectionChangeKind
	current, password, confirm string
	errorText                  locales.Text
	verificationError          locales.Text
	fields                     [app.ProtectionFieldCount]protectionFieldState
	submitted                  bool
}

func (v *View) syncVaultStatus() {
	if v.deps.App == nil || v.security.changing || v.security.busy {
		return
	}
	if err := v.deps.App.StartupError(); err != nil {
		v.security.status = "blocked"
		if v.security.errorText.Empty() {
			v.security.errorText = locales.ErrorText(err)
		}
		return
	}
	st := v.deps.App.VaultStatus()
	if st.Blocked && st.Error != "" && v.security.errorText.Empty() {
		v.security.errorText = locales.Raw(st.Error)
	}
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
func (v *View) OpenProtectionDialog(kind app.ProtectionChangeKind) {
	if v.credentials.busy || v.security.changing || v.externalBusy() {
		return
	}
	v.security.dialog = &protectionDraft{kind: kind}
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
	if v.security.busy || v.deps.App == nil || v.deps.App.VaultStatus().State == "unattached" || v.security.status == "blocked" {
		return
	}
	v.security.busy = true
	v.security.errorText = locales.Text{}
	state := v.deps.App.VaultStatus().State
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
			var missing *app.MigrationPassphraseError
			var missingPassword *app.MigrationCredentialError
			if errors.As(err, &missing) || errors.As(err, &missingPassword) {
				v.security.migrationKey = missing
				v.security.migrationPassword = missingPassword
				v.security.migrationPhrases = phrases
			}
			v.security.busy = false
			if err != nil {
				v.security.errorText = locales.ErrorText(err)
				if v.deps.App.VaultStatus().Blocked {
					v.security.status = "blocked"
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
		ui.Column(c).Grow(1).FillWidth().Center().Padding(t.Space.XXL).Children(func() {
			uikit.Card(c).Width(t.Size.CredentialModal).Padding(t.Space.XXL).Children(func() {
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
	ui.Column(c).FillWidth().Gap(theme.SpaceLG).Children(func() {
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
		ui.Row(c).FillWidth().Justify(ui.End).Gap(theme.SpaceSM).Children(func() {
			if startupMode {
				uikit.Button(c, locales.T("messageQuitApp"), uikit.ButtonProps{}).OnClick(v.requestQuit)
			} else if onCancel != nil {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: v.security.busy}).OnClick(onCancel)
			}
			if v.deps.App != nil && v.deps.App.VaultStatus().State != "unattached" && v.security.status != "blocked" && (migration || v.security.requirePassword) {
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
					kind := app.ProtectionEnable
					if on {
						kind = app.ProtectionDisable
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
					OnClick(func() { v.OpenProtectionDialog(app.ProtectionChange) })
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
	case app.ProtectionChange:
		title = locales.T("messageChangeUnlockPassword")
	case app.ProtectionDisable:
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
				if d.kind != app.ProtectionEnable {
					d.passwordField(c, app.ProtectionCurrentField, locales.T("messageCurrentPassword"), &d.current)
				}
				if d.kind != app.ProtectionDisable {
					d.passwordField(c, app.ProtectionNewField, locales.T("messageNewPassword"), &d.password)
					d.passwordField(c, app.ProtectionConfirmField, locales.T("messageConfirmPassword"), &d.confirm)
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

func (d *protectionDraft) request() app.ProtectionChangeRequest {
	return app.ProtectionChangeRequest{Kind: d.kind, Current: d.current, New: d.password, Confirm: d.confirm}
}

func (d *protectionDraft) fieldError(field int, err error) locales.Text {
	if field == app.ProtectionCurrentField && err == nil {
		return d.verificationError
	}
	return locales.ErrorText(err)
}

func (d *protectionDraft) validate() bool {
	first := -1
	for field, err := range d.request().FieldErrors() {
		message := d.fieldError(field, err)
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
	uikit.FormRow(c, label, uikit.FormRowProps{Key: field}, func() ui.Element {
		input := uikit.PasswordInput(c, value, uikit.InputProps{
			Label: label, Handle: &state.handle, DeferStyle: true,
		}).Input.FillWidth()
		first := field == app.ProtectionCurrentField || d.kind == app.ProtectionEnable && field == app.ProtectionNewField
		if first {
			input.AutoFocus()
		}
		if input.Changed() {
			state.errorText = locales.Text{}
			d.errorText = locales.Text{}
			if field == app.ProtectionCurrentField {
				d.verificationError = locales.Text{}
			}
			if field == app.ProtectionNewField && d.confirm != "" {
				d.fields[app.ProtectionConfirmField].errorText = locales.ErrorText(d.request().FieldErrors()[app.ProtectionConfirmField])
			}
		}
		if state.focused && !input.Focused() {
			state.errorText = d.fieldError(field, d.request().FieldErrors()[field])
		}
		state.focused = input.Focused()
		uikit.StyleFormControl(c, input, state.errorText.String())
		if input.Submitted() {
			d.submitted = true
		}
		return input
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
	protected := d.kind != app.ProtectionDisable
	req := d.request()
	v.security.changing = true
	d.errorText = locales.Text{}
	v.invalidate()

	ctx := v.appCtx()
	v.workers.Go(func() {
		err := v.deps.App.ChangeVaultProtection(ctx, req)
		req.Current, req.New, req.Confirm = "", "", ""
		v.runOnUI(func() {
			v.security.changing = false
			var cleanup *app.ProtectionCleanupError
			if err != nil && !errors.As(err, &cleanup) {
				if errors.Is(err, app.ErrUnlock) {
					d.verificationError = locales.ErrorText(err)
					d.fields[app.ProtectionCurrentField].errorText = d.verificationError
					d.fields[app.ProtectionCurrentField].handle.Focus()
				} else {
					d.errorText = locales.ErrorText(err)
				}
				status := v.deps.App.VaultStatus()
				if !status.Unlocked {
					v.security.status = "blocked"
					v.security.errorText = locales.ErrorText(err)
				}
				v.invalidate()
				return
			}
			d.current, d.password, d.confirm = "", "", ""
			d.modal.Close()
			v.security.requirePassword = protected
			if cleanup != nil {
				v.showToast(nil, desktophost.Toast{
					ID:        "vault-protection-cleanup",
					Tone:      uikit.ToneWarning,
					TitleText: locales.Key("messageAppUnlock"),
					DetailText: locales.Concat(
						locales.Key("messageUnlockSettingsSavedButPreviousUnlockMaterialCouldNotBeCleanedUp"),
						locales.ErrorText(cleanup.Cause),
					),
				})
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
