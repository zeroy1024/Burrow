package app

import "context"

// Keep grants out of both the settings table and the password-clear namespace.
const oauthPrefix = "jumpserver-oauth/"

func oauthSecretID(id string) string { return oauthPrefix + id + "/grant" }

func (a *App) deleteOAuth(id string) <-chan error {
	vm, db := a.Vault(), a.Store()
	if vm == nil || db == nil {
		return errChan(ErrNotBooted)
	}
	changes, err := vm.Prepare(nil, []string{oauthSecretID(id)})
	if err != nil {
		return errChan(err)
	}
	return a.writer.SubmitAsync(context.Background(), func(ctx context.Context) error { return db.SaveVaultChanges(ctx, changes) })
}
