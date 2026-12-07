//go:build !darwin

package host

import "github.com/zeroy1024/Burrow/internal/infra/vault"

// LegacyUnlockKeys returns nil on non-macOS platforms where macOS Keychain
// vault unlock migration does not apply.
func LegacyUnlockKeys() vault.KeyStore { return nil }
