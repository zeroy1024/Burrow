package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/extension"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

const legacyPluginStateLimit = 1 << 20

// ExtensionCategory groups optional extensions on the Settings → Extensions page.
type ExtensionCategory = extension.Category

// ExtensionInfo describes the state and active runtime usage of one optional extension.
type ExtensionInfo struct {
	ID       string
	Name     string
	Category ExtensionCategory
	Enabled  bool
	Active   int
}

// ExtensionImpact summarizes persisted configurations and active runtime usage
// tied to one optional extension.
type ExtensionImpact struct {
	Gateways       int
	Hosts          int
	Sites          int
	Active         int
	DefaultGateway bool
}

// ExtensionEnabled reports whether built-in optional extension id is enabled.
func (a *App) ExtensionEnabled(id string) bool {
	if !extension.Known(id) {
		return false
	}
	return a.catalog.Preferences().EnabledExtensions[id]
}

// Extensions returns all optional built-in extensions in display order.
func (a *App) Extensions() []ExtensionInfo {
	prefs := a.catalog.Preferences()
	active := a.extensionActiveCounts()
	specs := extension.Specs()
	out := make([]ExtensionInfo, len(specs))
	for i, spec := range specs {
		out[i] = ExtensionInfo{
			ID:       spec.ID,
			Name:     spec.Name,
			Category: spec.Category,
			Enabled:  prefs.EnabledExtensions[spec.ID],
			Active:   active[spec.ID],
		}
	}
	return out
}

func (a *App) extensionActiveCounts() map[string]int {
	counts := make(map[string]int)
	for _, entry := range a.conn.Snapshot().GatewayEntries {
		if id, ok := extension.ForTransport(entry.Kind); ok {
			counts[id]++
		}
	}
	a.managed.mu.RLock()
	if n := len(a.managed.logins); n > 0 {
		counts[extension.JumpServer] = n
	}
	a.managed.mu.RUnlock()
	return counts
}

// ExtensionUsage inspects saved gateways, hosts, JumpServer sites, default
// gateway routing, and live runtime connections for every optional extension.
// It never requests secrets or starts a tunnel.
func (a *App) ExtensionUsage(ctx context.Context) (map[string]ExtensionImpact, error) {
	if err := a.checkBusinessReady(); err != nil {
		return nil, err
	}
	sites, err := a.Sources(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]ExtensionImpact)
	snap := a.CatalogSnapshot()
	for _, g := range snap.Gateways {
		if extension.Known(g.Kind) {
			v := counts[g.Kind]
			v.Gateways++
			counts[g.Kind] = v
		}
	}
	if snap.DefaultGatewayID != "" {
		if route, err := a.catalog.ResolveGatewayRoute(snap.DefaultGatewayID); err == nil {
			for _, hop := range route {
				if id, ok := extension.ForTransport(hop.Kind); ok {
					v := counts[id]
					v.DefaultGateway = true
					counts[id] = v
				}
			}
		}
	}
	addRoute := func(route []profile.GatewayHop, isSite bool) {
		seen := make(map[string]bool)
		for _, hop := range route {
			id, ok := extension.ForTransport(hop.Kind)
			if !ok || seen[id] {
				continue
			}
			seen[id] = true
			v := counts[id]
			if isSite {
				v.Sites++
			} else {
				v.Hosts++
			}
			counts[id] = v
		}
	}
	for _, h := range snap.Hosts {
		if route, err := a.catalog.CaptureGatewayRoute(h.Endpoint); err == nil {
			addRoute(route, false)
		}
	}
	if len(sites) > 0 {
		v := counts[extension.JumpServer]
		v.Sites += len(sites)
		counts[extension.JumpServer] = v
	}
	for _, src := range sites {
		if route, err := a.catalog.ResolveGatewayRoute(src.Gateway); err == nil {
			addRoute(route, true)
		}
	}
	for id, active := range a.extensionActiveCounts() {
		if active > 0 {
			v := counts[id]
			v.Active = active
			counts[id] = v
		}
	}
	return counts, nil
}

// SetExtensionEnabled enables or disables built-in optional extension id,
// persists the setting, and disconnects active tunnels or managed logins when
// disabling while preserving all saved configurations and credentials.
func (a *App) SetExtensionEnabled(ctx context.Context, id string, enabled bool) error {
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	spec, ok := extension.Lookup(id)
	if !ok {
		return extension.ErrInvalid
	}
	if ctx == nil {
		ctx = context.Background()
	}

	a.settingsMu.Lock()
	prefs := a.Preferences()
	prev := prefs.EnabledExtensions[id]
	prevVersion := prefs.ExtensionsMigrationVersion
	if prev == enabled && prevVersion >= catalog.CurrentExtensionsMigrationVersion {
		a.settingsMu.Unlock()
		return nil
	}
	prefs.EnabledExtensions[id] = enabled
	prefs.ExtensionsMigrationVersion = catalog.CurrentExtensionsMigrationVersion
	if err := a.catalog.UpdatePreferences(prefs); err != nil {
		a.settingsMu.Unlock()
		return err
	}
	done := a.savePreferencesAsync(ctx)
	a.settingsMu.Unlock()

	if err := waitPersistResult(ctx, done); err != nil {
		a.settingsMu.Lock()
		rollback := a.Preferences()
		if rollback.EnabledExtensions[id] == enabled {
			rollback.EnabledExtensions[id] = prev
			rollback.ExtensionsMigrationVersion = prevVersion
			_ = a.catalog.UpdatePreferences(rollback)
		}
		a.settingsMu.Unlock()
		return err
	}

	if !enabled {
		if spec.TransportKind != "" {
			a.conn.CloseTransportKind(spec.TransportKind)
		}
		if id == extension.JumpServer {
			a.drainManaged(ctx)
		}
		a.NotifyDirty(TopicConn)
	}
	return nil
}

// checkExtensionsEnabled verifies that primary (if non-empty) and every
// extension-backed hop in route are enabled. It reports a distinct default-exit
// error when the global default gateway depends on a disabled extension and
// never allows falling back to direct.
func (a *App) checkExtensionsEnabled(primary string, route []profile.GatewayHop) error {
	var disabled []string
	add := func(id string) {
		if id != "" && extension.Known(id) && !a.ExtensionEnabled(id) && !slices.Contains(disabled, id) {
			disabled = append(disabled, id)
		}
	}
	add(primary)
	defaultID := a.catalog.Snapshot().DefaultGatewayID
	usesDefault := false
	for _, hop := range route {
		if defaultID != "" && hop.ID == defaultID {
			usesDefault = true
		}
		if id, ok := extension.ForTransport(hop.Kind); ok {
			add(id)
		}
	}
	switch len(disabled) {
	case 0:
		return nil
	case 1:
		if usesDefault && disabled[0] != primary {
			return extension.DefaultGatewayDisabledError(disabled[0])
		}
		return extension.DisabledError(disabled[0])
	default:
		return extension.RequiredError(disabled)
	}
}

type legacyPluginState struct {
	Entries map[string]struct {
		Current struct {
			Slot string `json:"Slot"`
		} `json:"Current"`
		Enabled bool `json:"Enabled"`
	} `json:"Entries"`
}

// migrateExtensions performs the one-time versioned migration into
// Preferences.EnabledExtensions:
//   - If legacy plugins/state.json exists: enable only extensions that were
//     installed and enabled; keep disabled or uninstalled ones off even if
//     saved configs remain in SQLite.
//   - If plugins/state.json does not exist: enable extensions that already
//     have persisted gateways or JumpServer sources (pre-plugin upgrade); on a
//     fresh install all extensions stay off.
func (a *App) migrateExtensions(ctx context.Context, db *store.Store, snap catalog.Snapshot) error {
	if snap.Preferences.ExtensionsMigrationVersion >= catalog.CurrentExtensionsMigrationVersion {
		return nil
	}
	enabled := make(map[string]bool)

	statePath := filepath.Join(a.caps.DataDir, "plugins", "state.json")
	rawState, stateErr := localfs.ReadRegularLimited(statePath, legacyPluginStateLimit)
	if stateErr == nil {
		var legacy legacyPluginState
		if json.Unmarshal(rawState, &legacy) == nil && legacy.Entries != nil {
			for _, id := range extension.IDs() {
				entry := legacy.Entries[id]
				if entry.Current.Slot != "" && entry.Enabled {
					enabled[id] = true
				}
			}
		}
	} else if errors.Is(stateErr, os.ErrNotExist) {
		for _, g := range snap.Gateways {
			if extension.Known(g.Kind) {
				enabled[g.Kind] = true
			}
		}
		var rawSources []byte
		if found, err := db.ReadSetting(ctx, sourcesKey, &rawSources); err == nil && found {
			var sources []asset.Source
			if json.Unmarshal(rawSources, &sources) == nil && len(sources) > 0 {
				enabled[extension.JumpServer] = true
			}
		}
	}

	next := snap.Preferences.Clone()
	next.EnabledExtensions = enabled
	next.ExtensionsMigrationVersion = catalog.CurrentExtensionsMigrationVersion
	if err := a.catalog.UpdatePreferences(next); err != nil {
		return err
	}
	data, err := a.catalog.EncodePreferences()
	if err != nil {
		return err
	}
	if err := db.SaveSetting(ctx, "preferences", data); err != nil {
		return err
	}
	cleanupLegacyPluginsDir(filepath.Join(a.caps.DataDir, "plugins"))
	return nil
}

var legacyOfficialPluginIDs = []string{
	extension.WireGuard,
	extension.EasyTier,
	extension.ZeroTier,
	extension.Tailscale,
	extension.JumpServer,
	"rdp",
	"vnc",
}

// cleanupLegacyPluginsDir silently removes known official plugin artifacts
// from older plugin-era installations without touching symlinks, unexpected
// subdirectories, or unrelated user files.
func cleanupLegacyPluginsDir(root string) {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(root, name)
		switch {
		case entry.Type().IsRegular() && (name == "state.json" ||
			hasNumericSuffix(name, ".state-") ||
			hasNumericSuffix(name, ".package-")):
			_ = os.Remove(path)
		case entry.IsDir() && (hasNumericSuffix(name, ".install-") || isOfficialLegacySlot(name)):
			removeFlatSlotDir(path)
		}
	}
	// Remove the directory itself only if completely empty.
	_ = os.Remove(root)
}

func hasNumericSuffix(name, prefix string) bool {
	if len(name) <= len(prefix) || name[:len(prefix)] != prefix {
		return false
	}
	for i := len(prefix); i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

func isOfficialLegacySlot(name string) bool {
	for _, id := range legacyOfficialPluginIDs {
		prefix := id + "-"
		if len(name) > len(prefix) && name[:len(prefix)] == prefix {
			valid := true
			for i := len(prefix); i < len(name); i++ {
				c := name[i]
				if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
					valid = false
					break
				}
			}
			if valid {
				return true
			}
		}
	}
	return false
}

func removeFlatSlotDir(dir string) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, f := range files {
		if !f.Type().IsRegular() {
			return
		}
	}
	for _, f := range files {
		_ = os.Remove(filepath.Join(dir, f.Name()))
	}
	_ = os.Remove(dir)
}
