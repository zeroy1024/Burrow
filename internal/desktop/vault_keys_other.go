//go:build !darwin

package desktop

import (
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/vault"
)

func legacyUnlockKeys() vault.KeyStore {
	return desktophost.LegacyUnlockKeys()
}
