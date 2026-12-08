package desktop

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

type migrationPassphraseError = svccatalog.MigrationPassphraseError
type migrationCredentialError = svccatalog.MigrationCredentialError

func (a *app) exportPrivateKey(key managedKey) {
	if a.credentials.busy || !a.businessReady() {
		return
	}
	window := a.window
	a.credentialWork(func(ctx context.Context) credentialResult {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      window,
			Title:       locales.T("messageExportPrivateKey"),
			DefaultPath: key.Name,
			Message:     locales.T("messageTheExportedFileContainsAPrivateKeyKeepItSafe"),
		})
		if err != nil || path == "" {
			return credentialResult{err: err}
		}
		if err := a.catalogSvc().ExportPrivateKey(ctx, key.ID, path); err != nil {
			return credentialResult{err: err}
		}
		return credentialResult{notice: locales.Key("messagePrivateKeyExported")}
	})
}

func migrationRollbackNotice(err error) *uikit.ToastProps {
	var detail locales.Text
	if err != nil {
		detail = migrationErrorText(err)
	}
	return &uikit.ToastProps{
		ID: "migration-rolled-back", Title: locales.Key("migrationRolledBack"),
		Detail: detail, Tone: uikit.ToneDanger,
	}
}
