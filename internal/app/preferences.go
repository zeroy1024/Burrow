package app

import (
	"context"
	"net/netip"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
)

type (
	Preferences        = catalog.Preferences
	FilePrefs          = catalog.FilePrefs
	TerminalPrefsInput = catalog.TerminalPrefsInput
	TerminalConfig     = catalog.TerminalConfig
)

const SystemAccent = catalog.SystemAccent

// The native updater checks redirects and DNS results against the same policy as saved preferences.
func ValidateUpdateMirror(raw string) (string, error) { return catalog.ValidateUpdateMirror(raw) }
func ValidateUpdateRemoteHost(host string) error      { return catalog.ValidateUpdateRemoteHost(host) }
func ValidateUpdateIP(ip netip.Addr) error            { return catalog.ValidateUpdateIP(ip) }

func DefaultTerminalConfig() TerminalConfig { return catalog.DefaultTerminalConfig() }

func DefaultPreferences() Preferences {
	return catalog.DefaultPreferences(catalog.DefaultTerminalConfig())
}

func DefaultFilePrefs() FilePrefs { return catalog.DefaultFilePrefs() }

func (a *App) Preferences() Preferences { return a.catalog.Preferences() }

func (a *App) applyTransferLimit(limit int) {
	if opts := a.caps.TransferOptions; opts != nil && opts.MaxConcurrent > 0 {
		limit = opts.MaxConcurrent
	} else if a.profile.Name != "desktop" {
		limit = min(limit, a.profile.MaxTransferConcurrency)
	}
	a.transfer.SetMaxConcurrent(limit)
}

// UpdatePreferences applies settings immediately. Each client chooses when to
// flush a burst of edits. Independent dialog state belongs to its own command.
func (a *App) UpdatePreferences(next Preferences) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	cur := a.Preferences()
	next.ModalAdvancedOpen = cur.ModalAdvancedOpen
	next.EnabledExtensions = cur.EnabledExtensions
	next.ExtensionsMigrationVersion = cur.ExtensionsMigrationVersion
	if err := a.catalog.UpdatePreferences(next); err != nil {
		return err
	}
	a.applyTransferLimit(next.TransferParallel)
	return nil
}

func (a *App) UpdateTerminalPrefs(input TerminalPrefsInput) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	return a.catalog.UpdateTerminalPrefs(input)
}

func (a *App) SavePreferencesAsync(ctx context.Context) <-chan error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	return a.savePreferencesAsync(ctx)
}

func (a *App) savePreferencesAsync(ctx context.Context) <-chan error {
	data, err := a.catalog.EncodePreferences()
	if err != nil {
		return errChan(err)
	}
	return a.SaveSettingAsync(ctx, "preferences", data)
}

func (a *App) SaveAdvancedPreference(ctx context.Context, protocol string, open bool) <-chan error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	prefs := a.Preferences()
	if prefs.ModalAdvancedOpen[protocol] == open {
		return errChan(nil)
	}
	if prefs.ModalAdvancedOpen == nil {
		prefs.ModalAdvancedOpen = map[string]bool{}
	}
	prefs.ModalAdvancedOpen[protocol] = open
	if err := a.catalog.UpdatePreferences(prefs); err != nil {
		return errChan(err)
	}
	return a.savePreferencesAsync(ctx)
}

func (a *App) ImportTerminalTheme(ctx context.Context, path string) error {
	filename, data, _, err := catalog.ReadImportedThemeFile(path)
	if err != nil {
		return err
	}
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if err := a.catalog.LoadErrors().Preferences; err != nil {
		return err
	}
	record, err := a.catalog.CheckImportTerminalTheme(filename, data)
	if err != nil {
		return err
	}
	if err := a.SaveTheme(ctx, record); err != nil {
		return err
	}
	_, _, err = a.catalog.ImportTerminalTheme(filename, data, true)
	return err
}

func (a *App) CheckThemeDeletion(name string) error {
	if termtheme.IsBundled(name) {
		return errcode.New("messageBuiltInSchemesCannotBeDeleted")
	}
	if err := a.catalog.ImportedThemeCatalogUse(name); err != nil {
		return err
	}
	if _, ok := a.catalog.Snapshot().TerminalConfig.Imported[name]; !ok {
		return errcode.Errorf("messageColorSchemeFileNotFound", name)
	}
	return nil
}

func (a *App) DeleteTerminalTheme(ctx context.Context, name string) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if err := a.CheckThemeDeletion(name); err != nil {
		return err
	}
	if err := a.DeleteTheme(ctx, name); err != nil {
		return err
	}
	return a.catalog.DeleteTerminalTheme(name)
}

const DefaultFileSplitRatio = catalog.DefaultFileSplitRatio

func ValidateFilePrefs(prefs FilePrefs) error        { return catalog.ValidateFilePrefs(prefs) }
func (a *App) UpdateFilePrefs(prefs FilePrefs) error { return a.catalog.UpdateFilePrefs(prefs) }

func (a *App) SaveFilePrefsAsync(ctx context.Context) <-chan error {
	data, err := a.catalog.EncodeFilePrefs()
	if err != nil {
		return errChan(err)
	}
	return a.SaveSettingAsync(ctx, "files", data)
}
