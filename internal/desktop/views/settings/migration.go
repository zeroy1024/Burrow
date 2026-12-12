package settingsview

import (
	"errors"
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

type migrationStep int

const (
	migrationExport migrationStep = iota + 1
	migrationChoose
	migrationDecrypt
	migrationUnlock
	migrationReplace
)

type migrationDraft struct {
	step   migrationStep
	modal  uikit.ModalController
	busy   bool
	path   string
	stage  string
	secret string
	repeat string
	err    locales.Text
}

// OpenMigrationExport opens the encrypted device migration export wizard.
func (v *View) OpenMigrationExport() {
	if v == nil || v.migrationDraft != nil {
		return
	}
	v.migrationDraft = &migrationDraft{step: migrationExport}
	v.invalidate()
}

// StartMigrationImport opens the file picker and starts the encrypted device
// migration import wizard.
func (v *View) StartMigrationImport() {
	v.chooseMigration()
}

// MigrationErrorText converts migration and vault errors into localized text.
func MigrationErrorText(err error) locales.Text {
	var mismatch *app.MigrationVersionMismatch
	switch {
	case errors.As(err, &mismatch):
		if mismatch.Upgrade {
			return locales.Format(locales.Fn("migrationUpgradeRequired"), mismatch.Current, mismatch.Exported)
		}
		return locales.Format(locales.Fn("migrationVersionUnsupported"), mismatch.Current, mismatch.Exported)
	case errors.Is(err, app.ErrMigrationVersion):
		return locales.Key("migrationVersionUnknown")
	case errors.Is(err, app.ErrMigrationInvalid):
		return locales.Key("migrationPackageInvalid")
	case errors.Is(err, app.ErrMigrationDecrypt):
		return locales.Key("migrationDecryptFailed")
	case errors.Is(err, app.ErrUnlock):
		return locales.Key("migrationSourceUnlockFailed")
	default:
		return locales.ErrorText(err)
	}
}

// MigrationRollbackToast builds a danger toast reporting a rolled-back migration.
func MigrationRollbackToast(err error) desktophost.Toast {
	var detail locales.Text
	if err != nil {
		detail = MigrationErrorText(err)
	}
	return desktophost.Toast{
		ID:         "migration-rolled-back",
		TitleText:  locales.Key("migrationRolledBack"),
		DetailText: detail,
		Tone:       uikit.ToneDanger,
	}
}

func (v *View) migrationUpdatePending() bool {
	return v.deps.UpdateSnapshot != nil && v.deps.UpdateSnapshot().Phase == desktophost.UpdateReadyToRelaunch
}

func (v *View) migrationSettings(c *ui.Context) {
	pending := v.migrationUpdatePending()
	description := locales.T("migrationImportDescription")
	if pending {
		description = locales.T("migrationUpdatePending")
	}
	v.settingsGroup(c, "migration", locales.T("migrationTitle"), "", []settingField{
		{
			id: "migration-export", label: locales.T("migrationExport"), description: locales.T("migrationExportDescription"),
			control: func() {
				uikit.Button(c, locales.T("migrationExport"), uikit.ButtonProps{}).OnClick(func() {
					v.OpenMigrationExport()
				})
			},
		},
		{
			id: "migration-import", label: locales.T("migrationImport"), description: description,
			control: func() {
				uikit.Button(c, locales.T("migrationImport"), uikit.ButtonProps{Disabled: pending}).OnClick(v.chooseMigration)
			},
		},
	})
}

func migrationFilters() []desktophost.FileFilter {
	return []desktophost.FileFilter{{Name: locales.T("migrationFileType"), Extensions: []string{app.MigrationExtension}}}
}

func (v *View) chooseMigration() {
	if v.deps.Dialogs == nil {
		return
	}
	d := &migrationDraft{step: migrationChoose, busy: true}
	v.migrationDraft = d
	v.invalidate()

	v.deps.Dialogs.OpenFileAsync(v.appCtx(), desktophost.OpenFileOptions{
		Title:   locales.T("migrationImport"),
		Filters: migrationFilters(),
	}, func(path string, err error) {
		if err != nil {
			d.busy = false
			d.err = MigrationErrorText(err)
			v.invalidate()
			return
		}
		if path == "" {
			d.busy = false
			d.modal.Close()
			v.invalidate()
			return
		}
		v.workers.Go(func() {
			checkErr := v.deps.App.CheckMigrationVersion(path)
			v.runOnUI(func() {
				d.busy = false
				if checkErr != nil {
					d.err = MigrationErrorText(checkErr)
					v.invalidate()
					return
				}
				d.path = path
				d.step = migrationDecrypt
				v.invalidate()
			})
		})
	})
}

func (v *View) migrationDialog(c *ui.Context) {
	d := v.migrationDraft
	if d == nil {
		return
	}
	title, action := locales.T("migrationImport"), locales.T("migrationContinue")
	description := ""
	variant := uikit.ButtonPrimary
	switch d.step {
	case migrationExport:
		title, action = locales.T("migrationExport"), locales.T("migrationExport")
		description = locales.T("migrationPasswordAdvice")
	case migrationDecrypt:
		description = filepath.Base(d.path)
	case migrationUnlock:
		description = locales.T("migrationSourceUnlockDescription")
	case migrationReplace:
		title, action = locales.T("migrationReplaceTitle"), locales.T("migrationReplaceAction")
		description = locales.T("migrationReplaceDescription")
		variant = uikit.ButtonDanger
	}

	open, buttonSubmitted, inputSubmitted := true, false, false
	result := uikit.Modal(
		c.Key("device-migration").Key(d),
		&open,
		uikit.ModalProps{
			Controller: &d.modal,
			Title:      title,
			Width:      v.palette().Size.CredentialModal,
			Disabled:   d.busy,
			Motion:     v.motion(c),
			Footer: func(parts uikit.ModalParts) {
				uikit.ModalFooter(c).Justify(ui.End).Children(func() {
					uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: d.busy}).
						OnClick(parts.RequestDismiss)
					if d.step != migrationChoose {
						buttonSubmitted = uikit.Button(c, action, uikit.ButtonProps{Variant: variant, Disabled: d.busy}).Clicked()
					}
				})
			},
		},
		func(uikit.ModalParts) {
			uikit.ModalBody(c).Children(func() {
				if description != "" {
					uikit.Text(c, description, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).FillWidth()
				}
				switch d.step {
				case migrationExport, migrationDecrypt:
					inputSubmitted = d.passwordField(c.Key(d.step), locales.T("migrationPackagePassword"), &d.secret, true)
				case migrationUnlock:
					inputSubmitted = d.passwordField(c.Key(d.step), locales.T("migrationSourceUnlockPassword"), &d.secret, true)
				}
				if d.step == migrationExport {
					inputSubmitted = d.passwordField(c.Key("repeat"), locales.T("messageConfirmPassword"), &d.repeat, false) ||
						inputSubmitted
				}
				if !d.err.Empty() {
					uikit.Banner(c, d.err.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
				}
				if d.busy {
					uikit.Text(c, locales.T("messageProcessing"), uikit.TextProps{
						Style: uikit.TextFootnote, Tone: uikit.ToneSecondary,
					})
				}
			})
		},
	)
	submitted := buttonSubmitted || d.step != migrationReplace && (inputSubmitted || result.Submit)
	if submitted && !d.busy && !result.Closing && !result.Dismissed {
		v.submitMigration(d)
	}
	if result.Dismissed {
		v.discardMigrationDraft(d)
		v.migrationDraft = nil
	}
}

func (v *View) discardMigrationDraft(d *migrationDraft) {
	if d == nil {
		return
	}
	d.secret, d.repeat = "", ""
	if d.stage != "" {
		if err := v.deps.App.DiscardMigrationDraft(d.stage); err != nil {
			v.persistenceNotice(locales.Fn("migrationCleanupFailed"), err)
		}
		d.stage = ""
	}
}

func (d *migrationDraft) passwordField(c *ui.Context, label string, value *string, focus bool) bool {
	var submitted bool
	uikit.FormRow(c, label, uikit.FormRowProps{}, func() ui.Element {
		input := uikit.PasswordInput(c, value, uikit.InputProps{Label: label, Disabled: d.busy}).Input.FillWidth()
		if focus && !d.busy {
			input.AutoFocus()
		}
		submitted = input.Submitted()
		return input
	})
	return submitted
}

func (v *View) submitMigration(d *migrationDraft) {
	d.err = locales.Text{}
	switch d.step {
	case migrationExport:
		if err := v.deps.App.ValidateMigrationPassword(d.secret, d.repeat); err != nil {
			d.err = MigrationErrorText(err)
			return
		}
		v.exportMigration(d)
	case migrationDecrypt, migrationUnlock:
		if d.secret == "" {
			d.err = locales.Key("migrationPasswordRequired")
			return
		}
		v.validateMigration(d)
	case migrationReplace:
		if v.migrationUpdatePending() {
			d.err = locales.Key("migrationUpdatePending")
			return
		}
		stage := d.stage
		d.busy = true
		ctx := v.appCtx()
		v.workers.Go(func() {
			err := v.deps.App.StageMigration(ctx, stage)
			v.runOnUI(func() {
				d.busy = false
				if err != nil {
					d.err = MigrationErrorText(err)
					v.invalidate()
					return
				}
				d.stage = ""
				d.modal.Close()
				v.requestQuit()
			})
		})
	}
}

func (v *View) exportMigration(d *migrationDraft) {
	if v.deps.Dialogs == nil {
		return
	}
	d.busy = true
	password := d.secret
	d.secret, d.repeat = "", ""
	version := v.appVersion()
	v.invalidate()

	v.deps.Dialogs.SaveFileAsync(v.appCtx(), desktophost.SaveFileOptions{
		Title:       locales.T("migrationExport"),
		Filters:     migrationFilters(),
		DefaultPath: "Burrow-" + version + "." + app.MigrationExtension,
	}, func(path string, err error) {
		if err != nil || path == "" {
			d.busy = false
			if err != nil {
				d.err = MigrationErrorText(err)
			}
			v.invalidate()
			return
		}
		if v.deps.PrepareExport != nil {
			if err := v.deps.PrepareExport(); err != nil {
				d.busy = false
				d.err = MigrationErrorText(err)
				v.invalidate()
				return
			}
		}
		ctx := v.appCtx()
		v.workers.Go(func() {
			err := v.deps.App.ExportMigration(ctx, path, password)
			v.runOnUI(func() {
				d.busy = false
				if err != nil {
					d.err = MigrationErrorText(err)
					v.invalidate()
					return
				}
				v.showToast(nil, desktophost.Toast{
					ID:        "migration-exported",
					TitleText: locales.Key("migrationExported"),
					Tone:      uikit.ToneSuccess,
				})
				d.modal.Close()
				v.invalidate()
			})
		})
	})
}

func (v *View) validateMigration(d *migrationDraft) {
	d.busy = true
	password := d.secret
	d.secret = ""
	stage, step, path := d.stage, d.step, d.path
	ctx := v.appCtx()
	v.invalidate()

	v.workers.Go(func() {
		var err error
		var requiresPassword bool
		if step == migrationUnlock {
			err = v.deps.App.VerifyMigrationPassword(ctx, stage, password)
		} else {
			stage, requiresPassword, err = v.deps.App.InspectMigration(ctx, path, password)
		}
		if ctx.Err() != nil {
			if stage != "" && step != migrationUnlock {
				_ = v.deps.App.DiscardMigrationDraft(stage)
			}
			return
		}
		v.runOnUI(func() {
			d.busy = false
			d.stage = stage
			if err != nil {
				d.err = MigrationErrorText(err)
				v.invalidate()
				return
			}
			d.step = migrationReplace
			if requiresPassword {
				d.step = migrationUnlock
			}
			v.invalidate()
		})
	})
}
