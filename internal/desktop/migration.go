package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/migration"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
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

func (a *app) migrationSettings(c *ui.Context) {
	a.settingsGroup(c, "migration", locales.T("migrationTitle"), "", []settingField{
		{
			id: "migration-export", label: locales.T("migrationExport"), description: locales.T("migrationExportDescription"),
			control: func() {
				uikit.Button(c, locales.T("migrationExport"), uikit.ButtonProps{}).OnClick(func() {
					a.migrationDraft = &migrationDraft{step: migrationExport}
				})
			},
		},
		{
			id: "migration-import", label: locales.T("migrationImport"), description: locales.T("migrationImportDescription"),
			control: func() {
				uikit.Button(c, locales.T("migrationImport"), uikit.ButtonProps{}).OnClick(a.chooseMigration)
			},
		},
	})
}

func migrationFilters() []mygo.FileFilter {
	return []mygo.FileFilter{{Name: locales.T("migrationFileType"), Extensions: []string{migration.Extension}}}
}

func (a *app) chooseMigration() {
	d := &migrationDraft{step: migrationChoose, busy: true}
	a.migrationDraft = d
	a.syncLifecycle()
	parent := a.window
	a.sshWorkers.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent, Title: locales.T("migrationImport"), Filters: migrationFilters(),
		})
		if err == nil && len(paths) != 0 {
			err = migration.CheckVersion(paths[0], appVersion())
		}
		parent.Update(func() {
			d.busy = false
			a.syncLifecycle()
			if err != nil {
				d.err = migrationErrorText(err)
				return
			}
			if len(paths) == 0 {
				d.modal.Close()
				return
			}
			d.path = paths[0]
			d.step = migrationDecrypt
		})
	})
}

func (a *app) migrationDialog(c *ui.Context) {
	d := a.migrationDraft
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
			Controller: &d.modal, Title: title, Width: theme.Current().Size.CredentialModal,
			Disabled: d.busy, Motion: a.motion(c),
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
					uikit.Banner(c, d.err.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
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
		a.submitMigration(d)
	}
	if result.Dismissed {
		d.secret, d.repeat = "", ""
		a.migrationDraft = nil
		if d.stage != "" {
			if err := os.RemoveAll(d.stage); err != nil {
				a.persistenceNotice(locales.Fn("migrationCleanupFailed"), err)
			}
		}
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

func (a *app) submitMigration(d *migrationDraft) {
	d.err = locales.Text{}
	switch d.step {
	case migrationExport:
		length := utf8.RuneCountInString(d.secret)
		switch {
		case !migration.ValidVersion(appVersion()):
			d.err = migrationErrorText(migration.ErrVersion)
		case length < 12 || length > 128:
			d.err = locales.Key("migrationPasswordLength")
		case d.secret != d.repeat:
			d.err = locales.Key("migrationPasswordsDiffer")
		default:
			a.exportMigration(d)
		}
	case migrationDecrypt, migrationUnlock:
		if d.secret == "" {
			d.err = locales.Key("migrationPasswordRequired")
			return
		}
		a.validateMigration(d)
	case migrationReplace:
		a.migrationStage, d.stage = d.stage, ""
		a.syncLifecycle()
		d.modal.Close()
		mygo.App.Quit()
	}
}

func (a *app) exportMigration(d *migrationDraft) {
	d.busy = true
	a.syncLifecycle()
	parent := a.window
	password := d.secret
	d.secret, d.repeat = "", ""
	a.sshWorkers.Go(func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: parent, Title: locales.T("migrationExport"), Filters: migrationFilters(),
			DefaultPath: "Burrow-" + appVersion() + "." + migration.Extension,
		})
		parent.Update(func() {
			if err != nil || path == "" {
				d.busy = false
				a.syncLifecycle()
				if err != nil {
					d.err = migrationErrorText(err)
				}
				return
			}
			suffix := "." + migration.Extension
			if !strings.HasSuffix(strings.ToLower(path), suffix) {
				path += suffix
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					d.busy = false
					a.syncLifecycle()
					d.err = locales.Key("migrationChooseNewName")
					return
				}
			}
			a.persistBeforeClose(func(err error) {
				if err != nil {
					d.busy = false
					a.syncLifecycle()
					d.err = migrationErrorText(err)
					return
				}
				a.persistTransfersDone(func(err error) {
					if err != nil {
						d.busy = false
						a.syncLifecycle()
						d.err = migrationErrorText(err)
						return
					}
					a.writeMigration(d, path, password)
				})
			})
		})
	})
}

func (a *app) writeMigration(d *migrationDraft, path, password string) {
	a.persist(func() error {
		return migration.Export(a.ctx, a.vault, migration.ExportOptions{
			Directory: a.dataDirectory, Destination: path, Version: appVersion(), Password: password,
		})
	}, func(err error) {
		d.busy = false
		a.syncLifecycle()
		if err != nil {
			d.err = migrationErrorText(err)
			return
		}
		a.files.notice = &uikit.ToastProps{
			ID: "migration-exported", Title: locales.Key("migrationExported"),
			Tone: uikit.ToneSuccess,
		}
		d.modal.Close()
	})
}

func (a *app) validateMigration(d *migrationDraft) {
	d.busy = true
	a.syncLifecycle()
	password := d.secret
	d.secret = ""
	stage, step, path := d.stage, d.step, d.path
	a.sshWorkers.Go(func() {
		var err error
		var requiresPassword bool
		if step == migrationUnlock {
			unlock := []byte(password)
			err = migration.VerifyPassword(a.ctx, stage, unlock)
			clear(unlock)
		} else {
			stage, err = migration.Extract(a.ctx, migration.ImportOptions{
				Directory: a.dataDirectory, Source: path, Version: appVersion(), Password: password,
			})
			if err == nil {
				requiresPassword, err = migration.Preflight(a.ctx, a.store, stage, a.validateMigrationRecords)
				if err != nil {
					err = errors.Join(err, os.RemoveAll(stage))
					stage = ""
				}
			}
		}
		a.window.Update(func() {
			d.busy = false
			d.stage = stage
			a.syncLifecycle()
			if err != nil {
				d.err = migrationErrorText(err)
				return
			}
			d.step = migrationReplace
			if requiresPassword {
				d.step = migrationUnlock
			}
		})
	})
}

func (a *app) validateMigrationRecords(db *store.Store) error {
	snapshot := &app{ctx: a.ctx, store: db, terminal: defaultTerminalSettings()}
	if err := snapshot.loadCatalog(); err != nil {
		return err
	}
	// The incoming database has its own schemes. Validate those without
	// registering them in the currently running application.
	snapshot.terminal.imported = make(map[string]string)
	if err := snapshot.readTerminalThemes(func(scheme *termtheme.Scheme, filename string) {
		snapshot.terminal.imported[scheme.Name] = filename
	}); err != nil {
		return err
	}
	if _, err := snapshot.readAppPreferences(); err != nil {
		return locales.Errf("messageReadSettings", err)
	}
	if err := snapshot.loadFilePreferences(); err != nil {
		return err
	}
	// Transfer manifests use native absolute paths. Validate them on the
	// receiving platform before replacing its data.
	_, err := snapshot.readSavedTransfers()
	if err != nil {
		return locales.Errf("migrationTransferHistoryInvalid", err)
	}
	if err := validateMigrationMCP(snapshot.ctx, db); err != nil {
		return err
	}
	return nil
}

func validateMigrationMCP(ctx context.Context, db *store.Store) error {
	var mcpData []byte
	found, err := db.ReadSetting(ctx, "mcp", &mcpData)
	if err != nil {
		return err
	}
	if found {
		var cfg mcpserver.Config
		if err := json.Unmarshal(mcpData, &cfg); err != nil {
			return fmt.Errorf("read MCP settings: %w", err)
		}
		if cfg.Host == "" || cfg.Port < 1 || cfg.Port > 65535 || cfg.RetentionDays < 1 || cfg.RetentionDays > 3650 {
			return locales.Err("messageInvalidMcpListenerOrRetentionConfiguration")
		}
	}
	keys, err := db.MCPKeys(ctx)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key.ID == "" || strings.TrimSpace(key.Name) == "" || len(key.Name) > 200 ||
			(key.State != "active" && key.State != "disabled" && key.State != "revoked") || len(key.Digest) == 0 {
			return errors.New("invalid MCP key record")
		}
		if key.State != "revoked" {
			for _, dirs := range [][]string{key.UploadDirs, key.DownloadDirs} {
				for _, dir := range dirs {
					if _, err := mcpserver.LocalPath(dir); err != nil {
						return err
					}
				}
			}
		}
	}
	policies, err := db.MCPPolicies(ctx)
	if err != nil {
		return err
	}
	for _, p := range policies {
		if p.ID == "" || p.Version < 1 {
			return errors.New("invalid MCP policy record")
		}
		if err := mcpserver.ValidatePolicy(p); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) discardRequestedMigration() {
	if a.migrationStage == "" {
		return
	}
	if err := os.RemoveAll(a.migrationStage); err != nil {
		a.persistenceNotice(locales.Fn("migrationCleanupFailed"), err)
	}
	a.migrationStage = ""
	a.syncLifecycle()
}

func migrationErrorText(err error) locales.Text {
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
