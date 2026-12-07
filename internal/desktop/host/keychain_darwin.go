//go:build darwin

package host

import (
	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
)

// LegacyUnlockKeys returns the macOS Keychain reader used to migrate release
// vaults created before file-backed and password vaults.
func LegacyUnlockKeys() vault.KeyStore {
	// Only old release vaults need this reader. File-backed and password vaults
	// never call it, and migrated Keychain items remain available to old backups.
	if !mygo.App.IsPackaged() || mygo.App.Name() != "Burrow" {
		return nil
	}
	return mygo.Secrets.Service("dev.burrow.app.vault-unlock")
}
