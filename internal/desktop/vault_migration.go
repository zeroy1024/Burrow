package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/localfs"
	"github.com/zeroy1024/Burrow/internal/migration"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
	"golang.org/x/crypto/ssh"
)

type migrationPassphraseError struct{ ID, Name string }

func (e *migrationPassphraseError) Error() string {
	return locales.T("messageMigratingPrivateKey") + e.Name + locales.T("messageRequiresItsOriginalPassphrase")
}

type migrationCredentialError struct{ ID, Name string }

func (e *migrationCredentialError) Error() string {
	return locales.T("messageMigratingSession") + e.Name + locales.T("messageRequiresTheMissingSavedPasswordToBeEnteredAgain")
}

func (a *app) migrateVault(ctx context.Context, temporary map[string]string) error {
	catalog, err := a.store.ReadCatalog(ctx)
	if err != nil {
		return err
	}
	profiles, err := a.store.LegacyCredentialProfiles(ctx)
	if err != nil {
		return err
	}
	source := legacyCredentialStore()
	items := []vault.PlainItem{}
	defer func() {
		for _, item := range items {
			clear(item.Data)
		}
	}()
	latest := map[string]storedSession{}
	for _, profile := range catalog.Profiles {
		var endpoint storedSession
		if err := json.Unmarshal(profile.Value, &endpoint); err != nil {
			return err
		}
		latest[endpoint.ID] = endpoint
	}
	seen := map[string]bool{}
	for _, data := range profiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		var endpoint storedSession
		if err := json.Unmarshal(data, &endpoint); err != nil {
			return err
		}
		if !endpoint.PasswordSaved || seen[endpoint.ID] {
			continue
		}
		if current, present := latest[endpoint.ID]; present && current.PasswordSaved {
			endpoint = current
		}
		id := sessionCredentialKey(endpoint.ID)
		var value []byte
		if explicit, present := temporary[id]; present {
			if explicit == "" || endpoint.PasswordRevision == "" {
				return locales.Err("messageTheReEnteredPasswordOrPreviousCredentialVersionIsInvalid")
			}
			value, err = json.Marshal(sessionCredential{Revision: endpoint.PasswordRevision, Secret: explicit})
		} else {
			value, err = source.Get(id)
		}
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return &migrationCredentialError{ID: id, Name: endpoint.Name}
		}
		if err != nil {
			return locales.Errf("messageMigratePasswordForSession", endpoint.Name, err)
		}
		var credential sessionCredential
		if err := json.Unmarshal(value, &credential); err != nil || credential.Revision == "" || credential.Secret == "" {
			clear(value)
			return locales.Err("messageInvalidLegacySessionCredentialFormat")
		}
		// The saved latest revision remains authoritative. Immutable stale snapshots
		// continue to fail their normal revision comparison after migration.
		items = append(items, vault.PlainItem{ID: sessionCredentialKey(endpoint.ID), Kind: "session_password", Revision: credential.Revision, Data: value})
		seen[endpoint.ID] = true
	}
	keys := map[string]string{}
	for _, key := range catalog.Keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		expected := filepath.Join(a.dataDirectory, "keys", key.ID)
		if !localfs.ValidName(key.ID) || filepath.Clean(key.SecretID) != expected {
			return locales.Err("messageInvalidLegacyManagedPrivateKeyPath")
		}
		info, err := os.Lstat(expected)
		if err != nil {
			return locales.Errf("messageMigratePrivateKey", key.Name, err)
		}
		if !info.Mode().IsRegular() {
			return locales.Err("messageALegacyManagedPrivateKeyMustBeARegularFile")
		}
		if err := localfs.CheckPrivate(expected, info); err != nil {
			return err
		}
		data, err := os.ReadFile(expected)
		if err != nil {
			return err
		}
		id := privateCredentialKey(key.ID)
		items = append(items, vault.PlainItem{ID: id, Kind: "private_key", Revision: key.ID, Data: data})
		phrase, err := source.Get("key/" + key.ID + "/passphrase")
		saved := err == nil
		if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return err
		}
		password := phrase
		if explicit, present := temporary[key.ID]; present {
			password = []byte(explicit)
			defer clear(password)
		}
		signer, parseErr := ssh.ParsePrivateKey(data)
		var missing *ssh.PassphraseMissingError
		if errors.As(parseErr, &missing) {
			if len(password) == 0 {
				return &migrationPassphraseError{ID: key.ID, Name: key.Name}
			}
			signer, parseErr = ssh.ParsePrivateKeyWithPassphrase(data, password)
			if parseErr != nil {
				clear(phrase)
				return &migrationPassphraseError{ID: key.ID, Name: key.Name}
			}
		}
		if saved {
			savedPhrase := bytes.Clone(password)
			clear(phrase)
			items = append(items, vault.PlainItem{ID: "key/" + key.ID + "/passphrase", Kind: "key_passphrase", Revision: key.ID, Data: savedPhrase})
		}
		if parseErr != nil {
			return locales.Errf("messageVerifyPrivateKey", key.Name, parseErr)
		}
		public, _, _, _, err := ssh.ParseAuthorizedKey(key.PublicKey)
		if err != nil {
			return err
		}
		if !bytes.Equal(public.Marshal(), signer.PublicKey().Marshal()) || ssh.FingerprintSHA256(public) != key.Fingerprint {
			return locales.Err("messageTheMigratedPublicKeyDoesNotMatchTheSavedFingerprint")
		}
		keys[key.ID] = id
	}
	if err := a.vault.Initialize(ctx, items, keys); err != nil {
		return err
	}
	return nil
}

func (a *app) exportManagedKey(key managedKey) {
	parent := a.window
	a.credentialWork(func(ctx context.Context) (result credentialResult) {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: locales.T("messageExportPrivateKey"), DefaultPath: key.Name, Message: locales.T("messageTheExportedFileContainsAPrivateKeyKeepItSafe")})
		if err != nil {
			return credentialResult{err: err}
		}
		if path == "" || ctx.Err() != nil {
			return credentialResult{}
		}
		data, err := a.vault.Get(ctx, key.SecretID)
		if err != nil {
			return credentialResult{err: err}
		}
		defer clear(data)
		// The native save dialog confirms overwrites; never follow an existing
		// symlink or special file to a different destination.
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() {
				return credentialResult{err: locales.Err("messageTheExportDestinationMustBeARegularFile")}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return credentialResult{err: err}
		}
		file, err := os.CreateTemp(filepath.Dir(path), ".burrow-key-export-*")
		if err != nil {
			return credentialResult{err: err}
		}
		temporary := file.Name()
		defer func() {
			if temporary != "" {
				if err := removeSecretFile(temporary); err != nil {
					result.err = errors.Join(result.err, locales.Errf("messageCleanUpExportStagingFile", err))
				}
			}
		}()
		if err := localfs.Protect(file); err != nil {
			return credentialResult{err: errors.Join(err, file.Close())}
		}
		_, writeErr := file.Write(data)
		if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
			return credentialResult{err: locales.Errf("messageExportPrivateKey3", err)}
		}
		if err := os.Rename(temporary, path); err != nil {
			return credentialResult{err: err}
		}
		temporary = ""
		return credentialResult{notice: locales.Key("messagePrivateKeyExported")}
	})
}

func removeSecretFile(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			if size := info.Size(); size > 0 {
				zeros := make([]byte, min(size, 64*1024))
				for remaining := size; remaining > 0; {
					n := min(remaining, int64(len(zeros)))
					if _, werr := f.Write(zeros[:n]); werr != nil {
						break
					}
					remaining -= n
				}
			}
			_ = f.Truncate(0)
			_ = f.Sync()
			_ = f.Close()
		}
	}
	return os.Remove(path)
}

type desktopData struct {
	db       *store.Store
	vault    *vault.Manager
	vaultErr error
	notice   *uikit.ToastProps
}

func openDesktopData(ctx context.Context, directory string) (desktopData, error) {
	name := filepath.Join(directory, "burrow.db")
	var data desktopData
	var restore *migration.Restore
	var err error
	data.db, err = store.OpenPrepared(ctx, name, func() error {
		recovered, err := migration.Recover(directory)
		if err != nil {
			return err
		}
		if recovered {
			data.notice = migrationRollbackNotice(nil)
		}
		if err := migration.CleanStaging(directory); err != nil {
			data.notice = &uikit.ToastProps{
				ID: "migration-cleanup", Title: locales.Key("migrationCleanupFailed"),
				Detail: locales.ErrorText(err), Tone: uikit.ToneWarning,
			}
		}
		restore, err = migration.Apply(directory, appVersion())
		if err == nil {
			return nil
		}
		// An apply failure can leave some files switched. Restore them before
		// SQLite opens either database.
		if restore != nil {
			if _, rollbackErr := migration.Recover(directory); rollbackErr != nil {
				restore = nil
				return errors.Join(err, rollbackErr)
			}
		}
		restore = nil
		data.notice = migrationRollbackNotice(err)
		return nil
	})
	if err == nil {
		data.vault, data.vaultErr = vault.OpenWithKeyStore(ctx, data.db, directory, legacyUnlockKeys())
	}
	if restore == nil {
		return data, err
	}

	switch {
	case err == nil && data.vaultErr != nil:
		err = data.vaultErr
	case err == nil && data.vault.State() != "ready":
		err = migration.ErrInvalid
	}
	if err == nil {
		backup, commitErr := restore.Commit()
		if backup != "" {
			data.notice = &uikit.ToastProps{
				ID:     "migration-imported",
				Title:  locales.Key("migrationImported"),
				Detail: locales.Format(locales.Fn("migrationBackupLocation"), backup),
				Tone:   uikit.ToneSuccess,
			}
			if commitErr != nil {
				data.notice.Tone = uikit.ToneWarning
				data.notice.Detail = locales.Format(locales.Fn("migrationBackupSyncFailed"), backup, commitErr)
			}
			return data, nil
		}
		err = commitErr
	}

	if data.vault != nil {
		data.vault.Close()
	}
	if data.db != nil {
		err = errors.Join(err, data.db.Close())
	}
	data.notice = migrationRollbackNotice(err)
	data.db, err = store.OpenPrepared(ctx, name, func() error {
		_, rollbackErr := migration.Recover(directory)
		return rollbackErr
	})
	if err == nil {
		data.vault, data.vaultErr = vault.OpenWithKeyStore(ctx, data.db, directory, legacyUnlockKeys())
	}
	return data, err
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
