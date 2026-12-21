package catalog

import (
	"context"

	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

// ValidationOptions configures pure catalog migration validation.
type ValidationOptions struct {
	// SupportedLocales lists valid non-empty locale codes. Defaults to
	// ["zh-Hans", "en"] when empty.
	SupportedLocales []string
	// ValidateWorkspace optionally validates store.Catalog.Workspace against
	// the incoming catalog's managed key ID set.
	ValidateWorkspace func(ws *store.Workspace, keyIDs map[string]bool) error
}

// ValidateMigrationCatalog validates an incoming migration's catalog, imported
// terminal themes, preferences, file preferences, and host facts completely in
// memory without mutating any running Service or global termtheme registry.
func ValidateMigrationCatalog(data InitialData, opts ValidationOptions) (map[string]bool, error) {
	locales := opts.SupportedLocales
	if len(locales) == 0 {
		locales = []string{"zh-Hans", "en"}
	}

	parsedCat, err := parseStoreCatalog(data.Catalog)
	if err != nil {
		return nil, err
	}

	keyIDs := make(map[string]bool, len(parsedCat.keys))
	for _, k := range parsedCat.keys {
		keyIDs[k.ID] = true
	}

	if data.Catalog.Workspace != nil && opts.ValidateWorkspace != nil {
		if err := opts.ValidateWorkspace(data.Catalog.Workspace, keyIDs); err != nil {
			return nil, err
		}
	}

	// Validate incoming themes strictly in isolation without touching the
	// process-wide termtheme registry.
	termCfg := DefaultTerminalConfig()
	imported, err := parseStoredThemes(data.Themes)
	if err != nil {
		return nil, err
	}
	termCfg.Imported = imported

	if _, err := decodePreferences(data.PreferencesJSON, data.HasPreferences, termCfg, locales); err != nil {
		return nil, err
	}
	if _, err := decodeFilePrefs(data.FilePrefsJSON, data.HasFilePrefs); err != nil {
		return nil, err
	}
	if _, err := decodeHostFacts(data.HostFactsJSON, data.HasHostFacts); err != nil {
		return nil, err
	}
	return keyIDs, nil
}

// ValidateMigrationStore reads InitialData from db and validates it via
// ValidateMigrationCatalog without mutating any running Service or registry.
func ValidateMigrationStore(ctx context.Context, db *store.Store, opts ValidationOptions) (map[string]bool, error) {
	data, err := ReadInitialData(ctx, db)
	if err != nil {
		return nil, err
	}
	return ValidateMigrationCatalog(data, opts)
}
