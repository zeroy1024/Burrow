package settingsview

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/migration"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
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

// StagedMigration returns the staged import directory awaiting application
// restart, or "" when none is staged.
func (v *View) StagedMigration() string {
	if v == nil {
		return ""
	}
	return v.migrationStage
}

// TakeStagedMigration returns and clears the staged import directory so the
// desktop shell can schedule it during quit/relaunch.
func (v *View) TakeStagedMigration() string {
	if v == nil {
		return ""
	}
	stage := v.migrationStage
	v.migrationStage = ""
	return stage
}

// DiscardStagedMigration removes any staged migration directory and restores
// App's phase out of PhaseMigrating.
func (v *View) DiscardStagedMigration() {
	if v == nil || v.migrationStage == "" {
		return
	}
	if err := os.RemoveAll(v.migrationStage); err != nil {
		v.persistenceNotice(locales.Fn("migrationCleanupFailed"), err)
	}
	v.migrationStage = ""
	if v.deps.App != nil {
		v.deps.App.SetMigrationStage("")
	}
	if v.deps.OnMigrationStaged != nil {
		v.deps.OnMigrationStaged("")
	}
	v.invalidate()
}

// ValidateMigrationRecords validates a staged incoming SQLite database in
// memory without mutating any live catalog or global theme registry.
func (v *View) ValidateMigrationRecords(ctx context.Context, db *store.Store) error {
	if ctx == nil {
		ctx = v.appCtx()
	}
	return coreapp.ValidateDatabase(ctx, db, svccatalog.Options{
		SupportedLocales: v.supportedLocales(),
	}, v.deps.ValidateMigrationMCP)
}

// MigrationErrorText converts migration and vault errors into localized text.
func MigrationErrorText(err error) locales.Text {
	var mismatch *migration.VersionMismatch
	switch {
	case errors.As(err, &mismatch):
		if mismatch.Upgrade {
			return locales.Format(locales.Fn("migrationUpgradeRequired"), mismatch.Current, mismatch.Exported)
		}
		return locales.Format(locales.Fn("migrationVersionUnsupported"), mismatch.Current, mismatch.Exported)
	case errors.Is(err, migration.ErrVersion):
		return locales.Key("migrationVersionUnknown")
	case errors.Is(err, migration.ErrInvalid):
		return locales.Key("migrationPackageInvalid")
	case errors.Is(err, migration.ErrDecrypt):
		return locales.Key("migrationDecryptFailed")
	case errors.Is(err, vault.ErrUnlock):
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

func (v *View) migrationSettings(c *ui.Context) {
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
			id: "migration-import", label: locales.T("migrationImport"), description: locales.T("migrationImportDescription"),
			control: func() {
				uikit.Button(c, locales.T("migrationImport"), uikit.ButtonProps{}).OnClick(v.chooseMigration)
			},
		},
	})
}

func migrationFilters() []desktophost.FileFilter {
	return []desktophost.FileFilter{{Name: locales.T("migrationFileType"), Extensions: []string{migration.Extension}}}
}

func (v *View) chooseMigration() {
	if v.deps.Dialogs == nil {
		return
	}
	d := &migrationDraft{step: migrationChoose, busy: true}
	v.migrationDraft = d
	version := v.appVersion()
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
			checkErr := migration.CheckVersion(path, version)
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
		if err := os.RemoveAll(d.stage); err != nil {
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
		length := utf8.RuneCountInString(d.secret)
		switch {
		case !migration.ValidVersion(v.appVersion()):
			d.err = MigrationErrorText(migration.ErrVersion)
		case length < 12 || length > 128:
			d.err = locales.Key("migrationPasswordLength")
		case d.secret != d.repeat:
			d.err = locales.Key("migrationPasswordsDiffer")
		default:
			v.exportMigration(d)
		}
	case migrationDecrypt, migrationUnlock:
		if d.secret == "" {
			d.err = locales.Key("migrationPasswordRequired")
			return
		}
		v.validateMigration(d)
	case migrationReplace:
		stage := d.stage
		d.stage = ""
		v.migrationStage = stage
		if v.deps.App != nil {
			v.deps.App.SetMigrationStage(stage)
		}
		if v.deps.OnMigrationStaged != nil {
			v.deps.OnMigrationStaged(stage)
		}
		d.modal.Close()
		v.requestQuit()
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
		DefaultPath: "Burrow-" + version + "." + migration.Extension,
	}, func(path string, err error) {
		if err != nil || path == "" {
			d.busy = false
			if err != nil {
				d.err = MigrationErrorText(err)
			}
			v.invalidate()
			return
		}
		suffix := "." + migration.Extension
		if !strings.HasSuffix(strings.ToLower(path), suffix) {
			path += suffix
			if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
				d.busy = false
				d.err = locales.Key("migrationChooseNewName")
				v.invalidate()
				return
			}
		}
		persist := func(done func(error)) {
			if v.deps.PersistBeforeExport != nil {
				v.deps.PersistBeforeExport(done)
				return
			}
			if v.deps.App == nil || v.deps.App.Store() == nil {
				done(nil)
				return
			}
			if v.prefsLoadErr == nil {
				if _, prefErr := v.PreferencesData(); prefErr != nil {
					done(prefErr)
					return
				}
			}
			v.awaitPersist(v.deps.App.SaveDesktopStateAsync(v.appCtx(), nil), nil, done)
		}
		persist(func(persistErr error) {
			if persistErr != nil {
				d.busy = false
				d.err = MigrationErrorText(persistErr)
				v.invalidate()
				return
			}
			v.writeMigration(d, path, password)
		})
	})
}

func (v *View) writeMigration(d *migrationDraft, path, password string) {
	if v.deps.App == nil {
		d.busy = false
		v.invalidate()
		return
	}
	dir := v.dataDirectory()
	version := v.appVersion()
	ch := v.deps.App.PersistWriter().SubmitAsync(v.appCtx(), func(ctx context.Context) error {
		return migration.Export(ctx, v.coreVault(), migration.ExportOptions{
			Directory:   dir,
			Destination: path,
			Version:     version,
			Password:    password,
		})
	})
	v.awaitPersist(ch, nil, func(err error) {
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
}

func (v *View) validateMigration(d *migrationDraft) {
	d.busy = true
	password := d.secret
	d.secret = ""
	stage, step, path := d.stage, d.step, d.path
	dir := v.dataDirectory()
	version := v.appVersion()
	ctx := v.appCtx()
	var liveStore *store.Store
	if v.deps.App != nil {
		liveStore = v.deps.App.Store()
	}
	v.invalidate()

	v.workers.Go(func() {
		var err error
		var requiresPassword bool
		if step == migrationUnlock {
			unlock := []byte(password)
			err = migration.VerifyPassword(ctx, stage, unlock)
			clear(unlock)
		} else {
			stage, err = migration.Extract(ctx, migration.ImportOptions{
				Directory: dir,
				Source:    path,
				Version:   version,
				Password:  password,
			})
			if err == nil {
				requiresPassword, err = migration.Preflight(ctx, liveStore, stage, func(db *store.Store) error {
					return v.ValidateMigrationRecords(ctx, db)
				})
				if err != nil {
					err = errors.Join(err, os.RemoveAll(stage))
					stage = ""
				}
			}
		}
		if ctx.Err() != nil {
			if stage != "" && step != migrationUnlock {
				_ = os.RemoveAll(stage)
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
