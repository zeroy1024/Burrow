package desktop

import (
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

func configureDataDirectory() (string, error) {
	return desktophost.ConfigureDataDirectory()
}

func legacyCredentialStore() svccatalog.LegacyCredentialStore {
	return desktophost.LegacyCredentialStore()
}
