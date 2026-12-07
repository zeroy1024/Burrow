// Package catalog provides the headless, thread-safe catalog, credential,
// gateway configuration, preference, terminal theme, and vault service.
package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	"golang.org/x/crypto/ssh"
)

// Options configures a catalog Service instance.
type Options struct {
	// Vault optionally attaches an already-opened vault manager.
	Vault *vault.Manager
	// VaultOpenErr records a startup vault open failure when Vault could not be opened.
	VaultOpenErr error
	// LegacyKeyStore reads legacy macOS Keychain automatic-unlock keys without
	// importing UI/platform bindings in service/catalog.
	LegacyKeyStore vault.KeyStore
	// LegacyCredentialStore reads pre-vault session passwords and key passphrases
	// during one-time legacy credential migration.
	LegacyCredentialStore LegacyCredentialStore
	// DataDir is the application data directory (used by legacy key migration).
	DataDir string
	// SupportedLocales lists valid non-empty locale codes for Preferences validation.
	// Defaults to ["zh-Hans", "en"] when empty.
	SupportedLocales []string
	// SyncGlobalTermTheme mirrors loaded/imported/deleted terminal themes into
	// termtheme's process-wide registry when true. Leave false for isolated instances.
	SyncGlobalTermTheme bool
	// OnDirty is invoked outside the service mutex after every state mutation.
	OnDirty func()
}

// LoadErrors captures per-section startup decode errors recorded by Load or
// LoadSettings so callers can surface notices while refusing to overwrite
// unreadable persisted sections.
type LoadErrors struct {
	Catalog     error
	Terminal    error
	Preferences error
	FilePrefs   error
	HostFacts   error
}

// InitialData holds the raw store records needed to hydrate or validate catalog state.
type InitialData struct {
	Catalog         store.Catalog
	Themes          []store.Theme
	PreferencesJSON []byte
	HasPreferences  bool
	FilePrefsJSON   []byte
	HasFilePrefs    bool
	HostFactsJSON   []byte
	HasHostFacts    bool
}

// Snapshot is an immutable, deep-copied, FFI-friendly point-in-time view of all
// catalog, preference, terminal theme, and vault status state.
type Snapshot struct {
	Rev              uint64                    `json:"rev"`
	Hosts            []HostRecord              `json:"hosts"`
	Groups           []GroupRecord             `json:"groups"`
	Gateways         []GatewayRecord           `json:"gateways"`
	DefaultGatewayID string                    `json:"defaultGatewayId,omitempty"`
	Keys             []store.Key               `json:"keys"`
	HostFacts        map[string]hostinfo.Facts `json:"hostFacts"`
	Preferences      Preferences               `json:"preferences"`
	FilePrefs        FilePrefs                 `json:"filePrefs"`
	TerminalConfig   TerminalConfig            `json:"terminalConfig"`
	VaultStatus      VaultStatus               `json:"vaultStatus"`
}

// Checkpoint captures a deep copy of the catalog entities (hosts, groups,
// gateways, default gateway, keys) so callers can roll back optimistic edits
// when durable persistence fails.
type Checkpoint struct {
	hosts            []HostRecord
	groups           []GroupRecord
	nextGroupID      int
	gateways         []GatewayRecord
	defaultGatewayID string
	keys             []store.Key
}

// Service is the single mutex-protected serial owner of host catalog, groups,
// gateways, managed key metadata, host facts, preferences, file preferences,
// terminal theme configuration, and vault lifecycle/secrets.
type Service struct {
	mu sync.RWMutex

	rev uint64

	hosts            []HostRecord
	hostIndex        map[string]int
	groups           []GroupRecord
	nextGroupID      int
	gateways         []GatewayRecord
	defaultGatewayID string
	keys             []store.Key
	hostFacts        map[string]hostinfo.Facts
	prefs            Preferences
	filePrefs        FilePrefs
	terminal         TerminalConfig

	catalogLoadErr   error
	terminalLoadErr  error
	prefsLoadErr     error
	filePrefsLoadErr error
	hostFactsLoadErr error

	vault           *vault.Manager
	vaultStatus     VaultStatus
	protectionToken uint64

	legacyKeyStore      vault.KeyStore
	legacyCredStore     LegacyCredentialStore
	dataDir             string
	supportedLocales    []string
	syncGlobalTermTheme bool
	onDirty             func()
}

// New constructs a catalog Service initialized with defaults.
func New(opts Options) *Service {
	locales := slices.Clone(opts.SupportedLocales)
	if len(locales) == 0 {
		locales = []string{"zh-Hans", "en"}
	}
	term := DefaultTerminalConfig()
	s := &Service{
		hosts:               []HostRecord{},
		groups:              []GroupRecord{},
		gateways:            []GatewayRecord{},
		keys:                []store.Key{},
		hostFacts:           map[string]hostinfo.Facts{},
		prefs:               DefaultPreferences(term),
		filePrefs:           DefaultFilePrefs(),
		terminal:            term,
		legacyKeyStore:      opts.LegacyKeyStore,
		legacyCredStore:     opts.LegacyCredentialStore,
		dataDir:             opts.DataDir,
		supportedLocales:    locales,
		syncGlobalTermTheme: opts.SyncGlobalTermTheme,
		onDirty:             opts.OnDirty,
	}
	s.setVaultLocked(opts.Vault, opts.VaultOpenErr)
	return s
}

// ReadSettingsData loads only the non-secret settings and theme rows needed
// before vault unlock (themes, preferences, file preferences).
func ReadSettingsData(ctx context.Context, db *store.Store) (InitialData, error) {
	var data InitialData
	themes, err := db.Themes(ctx)
	if err != nil {
		return data, err
	}
	data.Themes = themes

	var prefsJSON []byte
	found, err := db.ReadSetting(ctx, "preferences", &prefsJSON)
	if err != nil {
		return data, err
	}
	data.PreferencesJSON = prefsJSON
	data.HasPreferences = found

	var filesJSON []byte
	found, err = db.ReadSetting(ctx, "files", &filesJSON)
	if err != nil {
		return data, err
	}
	data.FilePrefsJSON = filesJSON
	data.HasFilePrefs = found

	return data, nil
}

// LoadSettings hydrates only imported terminal themes, preferences, and file
// preferences without mutating catalog entities or host facts. Safe to invoke
// before vault unlock so appearance, locale, and updater settings take effect
// immediately.
func (s *Service) LoadSettings(data InitialData) error {
	s.mu.Lock()
	syncThemes := s.syncGlobalTermTheme
	locales := slices.Clone(s.supportedLocales)
	oldImported := make([]string, 0, len(s.terminal.Imported))
	for name := range s.terminal.Imported {
		oldImported = append(oldImported, name)
	}
	s.mu.Unlock()

	termCfg := DefaultTerminalConfig()
	parsedThemes, themeErr := parseStoredThemes(data.Themes)
	if themeErr == nil {
		termCfg.Imported = parsedThemes
	}

	prefs, prefsErr := decodePreferences(data.PreferencesJSON, data.HasPreferences, termCfg, locales)
	if prefsErr == nil {
		termCfg.Mode = termtheme.ParseMode(prefs.TermMode)
		termCfg.ModeString = termCfg.Mode.String()
		termCfg.FollowLight = prefs.TermFollowLight
		termCfg.FollowDark = prefs.TermFollowDark
		termCfg.Prefs = cloneTermPrefs(prefs.Term)
		termCfg.Prefs.Background = termtheme.ParseBackgroundSource(prefs.TermBackground)
		termCfg.Background = termCfg.Prefs.Background.String()
		prefs.Term.Background = termCfg.Prefs.Background
	}

	filePrefs, filePrefsErr := decodeFilePrefs(data.FilePrefsJSON, data.HasFilePrefs)

	if syncThemes {
		for _, oldName := range oldImported {
			if _, keep := termCfg.Imported[oldName]; !keep {
				_ = termtheme.Unregister(oldName)
			}
		}
		for _, imported := range termCfg.Imported {
			termtheme.Register(imported.Scheme)
		}
		termtheme.SetFollowPair(termCfg.FollowLight, termCfg.FollowDark)
	}

	s.mu.Lock()
	s.terminalLoadErr = themeErr
	s.prefsLoadErr = prefsErr
	s.filePrefsLoadErr = filePrefsErr
	termCfg.Revision = s.terminal.Revision + 1
	s.terminal = termCfg
	if prefsErr == nil {
		s.prefs = prefs
	} else {
		s.prefs = DefaultPreferences(termCfg)
	}
	if filePrefsErr == nil {
		s.filePrefs = filePrefs
	} else {
		s.filePrefs = DefaultFilePrefs()
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return errors.Join(themeErr, prefsErr, filePrefsErr)
}

// LoadErrors returns the per-section decode errors recorded during the most
// recent Load or LoadSettings call.
func (s *Service) LoadErrors() LoadErrors {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return LoadErrors{
		Catalog:     s.catalogLoadErr,
		Terminal:    s.terminalLoadErr,
		Preferences: s.prefsLoadErr,
		FilePrefs:   s.filePrefsLoadErr,
		HostFacts:   s.hostFactsLoadErr,
	}
}

// ReadInitialData loads all catalog, theme, and settings rows from db without
// mutating any Service or global registry.
func ReadInitialData(ctx context.Context, db *store.Store) (InitialData, error) {
	var data InitialData
	cat, err := db.ReadCatalog(ctx)
	if err != nil {
		return data, err
	}
	data.Catalog = cat

	themes, err := db.Themes(ctx)
	if err != nil {
		return data, err
	}
	data.Themes = themes

	var prefsJSON []byte
	found, err := db.ReadSetting(ctx, "preferences", &prefsJSON)
	if err != nil {
		return data, err
	}
	data.PreferencesJSON = prefsJSON
	data.HasPreferences = found

	var filesJSON []byte
	found, err = db.ReadSetting(ctx, "files", &filesJSON)
	if err != nil {
		return data, err
	}
	data.FilePrefsJSON = filesJSON
	data.HasFilePrefs = found

	var factsJSON []byte
	found, err = db.ReadSetting(ctx, "hostFacts", &factsJSON)
	if err != nil {
		return data, err
	}
	data.HostFactsJSON = factsJSON
	data.HasHostFacts = found

	return data, nil
}

// Load hydrates catalog entities, imported terminal themes, preferences, file
// preferences, and host facts from InitialData. Each section records its own
// load error guard so corrupted persisted data is never silently overwritten.
func (s *Service) Load(data InitialData) error {
	s.mu.Lock()
	syncThemes := s.syncGlobalTermTheme
	locales := slices.Clone(s.supportedLocales)
	oldImported := make([]string, 0, len(s.terminal.Imported))
	for name := range s.terminal.Imported {
		oldImported = append(oldImported, name)
	}
	s.mu.Unlock()

	termCfg := DefaultTerminalConfig()
	parsedThemes, themeErr := parseStoredThemes(data.Themes)
	if themeErr == nil {
		termCfg.Imported = parsedThemes
	}

	parsedCatalog, catalogErr := parseStoreCatalog(data.Catalog)

	prefs, prefsErr := decodePreferences(data.PreferencesJSON, data.HasPreferences, termCfg, locales)
	if prefsErr == nil {
		termCfg.Mode = termtheme.ParseMode(prefs.TermMode)
		termCfg.ModeString = termCfg.Mode.String()
		termCfg.FollowLight = prefs.TermFollowLight
		termCfg.FollowDark = prefs.TermFollowDark
		termCfg.Prefs = cloneTermPrefs(prefs.Term)
		termCfg.Prefs.Background = termtheme.ParseBackgroundSource(prefs.TermBackground)
		termCfg.Background = termCfg.Prefs.Background.String()
		prefs.Term.Background = termCfg.Prefs.Background
	}

	filePrefs, filePrefsErr := decodeFilePrefs(data.FilePrefsJSON, data.HasFilePrefs)
	hostFacts, hostFactsErr := decodeHostFacts(data.HostFactsJSON, data.HasHostFacts)

	if syncThemes {
		for _, oldName := range oldImported {
			if _, keep := termCfg.Imported[oldName]; !keep {
				_ = termtheme.Unregister(oldName)
			}
		}
		for _, imported := range termCfg.Imported {
			termtheme.Register(imported.Scheme)
		}
		termtheme.SetFollowPair(termCfg.FollowLight, termCfg.FollowDark)
	}

	s.mu.Lock()
	s.terminalLoadErr = themeErr
	s.catalogLoadErr = catalogErr
	s.prefsLoadErr = prefsErr
	s.filePrefsLoadErr = filePrefsErr
	s.hostFactsLoadErr = hostFactsErr

	if catalogErr == nil {
		s.hosts = parsedCatalog.hosts
		s.groups = parsedCatalog.groups
		s.nextGroupID = parsedCatalog.nextGroupID
		s.gateways = parsedCatalog.gateways
		s.defaultGatewayID = parsedCatalog.defaultGatewayID
		s.keys = parsedCatalog.keys
		s.rebuildHostIndexLocked()
	} else {
		s.emptyCatalogLocked()
	}

	termCfg.Revision = s.terminal.Revision + 1
	s.terminal = termCfg
	if prefsErr == nil {
		s.prefs = prefs
	} else {
		s.prefs = DefaultPreferences(termCfg)
	}
	if filePrefsErr == nil {
		s.filePrefs = filePrefs
	} else {
		s.filePrefs = DefaultFilePrefs()
	}
	if hostFactsErr == nil {
		s.hostFacts = hostFacts
	} else {
		s.hostFacts = map[string]hostinfo.Facts{}
	}

	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return errors.Join(catalogErr, themeErr, prefsErr, filePrefsErr, hostFactsErr)
}

// Rev returns the current monotonic state revision.
func (s *Service) Rev() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rev
}

// Snapshot returns a deep-copied, immutable view of all service state.
func (s *Service) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	hosts := make([]HostRecord, len(s.hosts))
	for i, h := range s.hosts {
		hosts[i] = h.Clone()
	}
	groups := make([]GroupRecord, len(s.groups))
	for i, g := range s.groups {
		groups[i] = g.Clone()
	}
	gateways := make([]GatewayRecord, len(s.gateways))
	for i, g := range s.gateways {
		gateways[i] = g.Clone()
	}
	keys := make([]store.Key, len(s.keys))
	for i, k := range s.keys {
		keys[i] = cloneKey(k)
	}
	facts := make(map[string]hostinfo.Facts, len(s.hostFacts))
	maps.Copy(facts, s.hostFacts)

	return Snapshot{
		Rev:              s.rev,
		Hosts:            hosts,
		Groups:           groups,
		Gateways:         gateways,
		DefaultGatewayID: s.defaultGatewayID,
		Keys:             keys,
		HostFacts:        facts,
		Preferences:      s.prefs.Clone(),
		FilePrefs:        s.filePrefs.Clone(),
		TerminalConfig:   s.terminal.Clone(),
		VaultStatus:      s.currentVaultStatusLocked(),
	}
}

// Checkpoint captures a deep copy of catalog entities for rollback on save error.
func (s *Service) Checkpoint() Checkpoint {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cp := Checkpoint{
		hosts:            make([]HostRecord, len(s.hosts)),
		groups:           make([]GroupRecord, len(s.groups)),
		nextGroupID:      s.nextGroupID,
		gateways:         make([]GatewayRecord, len(s.gateways)),
		defaultGatewayID: s.defaultGatewayID,
		keys:             make([]store.Key, len(s.keys)),
	}
	for i, h := range s.hosts {
		cp.hosts[i] = h.Clone()
	}
	for i, g := range s.groups {
		cp.groups[i] = g.Clone()
	}
	for i, g := range s.gateways {
		cp.gateways[i] = g.Clone()
	}
	for i, k := range s.keys {
		cp.keys[i] = cloneKey(k)
	}
	return cp
}

// Restore rolls back catalog entities to a previously captured Checkpoint.
func (s *Service) Restore(cp Checkpoint) {
	s.mu.Lock()
	s.hosts = make([]HostRecord, len(cp.hosts))
	for i, h := range cp.hosts {
		s.hosts[i] = h.Clone()
	}
	s.groups = make([]GroupRecord, len(cp.groups))
	for i, g := range cp.groups {
		s.groups[i] = g.Clone()
	}
	s.nextGroupID = cp.nextGroupID
	s.gateways = make([]GatewayRecord, len(cp.gateways))
	for i, g := range cp.gateways {
		s.gateways[i] = g.Clone()
	}
	s.defaultGatewayID = cp.defaultGatewayID
	s.keys = make([]store.Key, len(cp.keys))
	for i, k := range cp.keys {
		s.keys[i] = cloneKey(k)
	}
	s.rebuildHostIndexLocked()
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
}

// EncodeStoreCatalog validates and serializes the catalog state into a
// store.Catalog ready for atomic SQLite persistence by internal/app.
func (s *Service) EncodeStoreCatalog() (store.Catalog, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.catalogLoadErr != nil {
		return store.Catalog{}, fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
	}
	if err := ValidateSessionCatalog(s.hosts, s.keys); err != nil {
		return store.Catalog{}, err
	}
	if err := validateGateways(s.gateways, s.hosts, s.defaultGatewayID); err != nil {
		return store.Catalog{}, err
	}

	c := store.Catalog{
		DefaultGatewayID: s.defaultGatewayID,
	}
	for _, g := range s.gateways {
		data, err := json.Marshal(g)
		if err != nil {
			return store.Catalog{}, err
		}
		c.Gateways = append(c.Gateways, store.Gateway{
			ID:           g.ID,
			SSHProfileID: g.SSHProfileID,
			UpstreamID:   g.UpstreamID,
			Value:        data,
		})
	}
	for _, k := range s.keys {
		c.Keys = append(c.Keys, cloneKey(k))
	}

	seenProfiles := make(map[string]bool, len(s.hosts))
	for order, g := range s.groups {
		groupID := g.ID
		if groupID == "" {
			return store.Catalog{}, errors.New("group id must not be empty")
		}
		scope := string(ScopeSSH)
		if g.Scope == ScopeFiles {
			scope = string(ScopeFiles)
		}
		c.Groups = append(c.Groups, store.Group{
			ID:        groupID,
			Scope:     scope,
			Name:      g.Name,
			Position:  order,
			Collapsed: g.Collapsed,
		})
		for position, id := range g.HostIDs {
			idx, ok := s.hostIndexLookupLocked(id)
			if !ok {
				return store.Catalog{}, errors.New("group references missing profile")
			}
			if seenProfiles[id] {
				return store.Catalog{}, errors.New("every profile must belong to exactly one group")
			}
			seenProfiles[id] = true

			ep := CloneEndpoint(s.hosts[idx].Endpoint)
			InitializeEndpoint(&ep)
			if ep.UpdatedAt.IsZero() {
				ep.UpdatedAt = time.Now().UTC()
			}
			data, err := json.Marshal(ep)
			if err != nil {
				return store.Catalog{}, err
			}
			c.Profiles = append(c.Profiles, store.Profile{
				ID:        ep.ID,
				GroupID:   groupID,
				Position:  position,
				KeyID:     ep.KeyID,
				GatewayID: GatewayReference(ep.Gateway),
				Value:     data,
			})
		}
	}
	if len(c.Profiles) != len(s.hosts) {
		return store.Catalog{}, errors.New("every profile must belong to exactly one group")
	}
	return c, nil
}

func (s *Service) emptyCatalogLocked() {
	s.gateways = []GatewayRecord{}
	s.defaultGatewayID = ""
	s.hosts = []HostRecord{}
	s.hostIndex = nil
	s.keys = []store.Key{}
	s.groups = []GroupRecord{}
	s.nextGroupID = 0
}

type parsedCatalogData struct {
	hosts            []HostRecord
	groups           []GroupRecord
	nextGroupID      int
	gateways         []GatewayRecord
	defaultGatewayID string
	keys             []store.Key
}

func parseStoreCatalog(c store.Catalog) (parsedCatalogData, error) {
	out := parsedCatalogData{
		hosts:            make([]HostRecord, 0, len(c.Profiles)),
		groups:           make([]GroupRecord, 0, len(c.Groups)),
		gateways:         make([]GatewayRecord, 0, len(c.Gateways)),
		defaultGatewayID: c.DefaultGatewayID,
		keys:             make([]store.Key, 0, len(c.Keys)),
	}
	groupIndex := make(map[string]int, len(c.Groups))
	for _, g := range c.Groups {
		if g.ID == "" {
			return out, errors.New("empty group id")
		}
		if _, exists := groupIndex[g.ID]; exists {
			return out, errors.New("duplicate group id")
		}
		scope := ScopeSSH
		switch g.Scope {
		case "", string(ScopeSSH):
			scope = ScopeSSH
		case string(ScopeFiles):
			scope = ScopeFiles
		default:
			return out, errors.New("invalid group scope")
		}
		index := len(out.groups)
		groupIndex[g.ID] = index
		out.groups = append(out.groups, GroupRecord{
			ID:        g.ID,
			OrderID:   index,
			Scope:     scope,
			Name:      g.Name,
			HostIDs:   []string{},
			Collapsed: g.Collapsed,
		})
	}
	out.nextGroupID = len(out.groups)

	for _, p := range c.Profiles {
		var ep profile.Endpoint
		if err := json.Unmarshal(p.Value, &ep); err != nil {
			return out, err
		}
		if ep.ID != p.ID || ep.KeyID != p.KeyID {
			return out, errors.New("profile identity does not match database references")
		}
		if GatewayReference(ep.Gateway) != p.GatewayID {
			return out, errors.New("profile gateway reference does not match database")
		}
		groupIdx, exists := groupIndex[p.GroupID]
		if !exists {
			return out, errors.New("profile group does not exist")
		}
		ep = CloneEndpoint(ep)
		if ep.Protocol == "ssh" {
			ep.Protocol = ""
		}
		if err := validateEndpointFields(ep); err != nil {
			return out, err
		}
		scope := ScopeSSH
		if ep.Protocol == "sftp" || ep.Protocol == "ftp" {
			scope = ScopeFiles
		} else if ep.Protocol != "" {
			return out, errors.New("invalid profile protocol")
		}
		g := &out.groups[groupIdx]
		if g.Scope != scope || p.Position != len(g.HostIDs) {
			return out, errors.New("invalid profile group or order")
		}
		g.HostIDs = append(g.HostIDs, ep.ID)
		out.hosts = append(out.hosts, HostRecord{ID: ep.ID, Endpoint: ep})
	}

	for _, k := range c.Keys {
		if err := validateKeyRecord(k); err != nil {
			return out, err
		}
		out.keys = append(out.keys, cloneKey(k))
	}

	if err := ValidateSessionCatalog(out.hosts, out.keys); err != nil {
		return out, err
	}

	for _, record := range c.Gateways {
		var g GatewayRecord
		if err := json.Unmarshal(record.Value, &g); err != nil {
			return out, err
		}
		if g.ID != record.ID || g.SSHProfileID != record.SSHProfileID || g.UpstreamID != record.UpstreamID {
			return out, errors.New("gateway references do not match database")
		}
		out.gateways = append(out.gateways, g.Clone())
	}

	if err := validateGateways(out.gateways, out.hosts, out.defaultGatewayID); err != nil {
		return out, err
	}

	return out, nil
}

func validateEndpointFields(ep profile.Endpoint) error {
	if strings.TrimSpace(ep.Name) == "" || !profile.ValidHost(ep.Host) ||
		strings.ContainsAny(ep.Host+ep.User, "\r\n\x00") ||
		ep.Port < 1 || ep.Port > 65535 ||
		ep.OS < 0 || ep.OS >= profile.SystemCount {
		return errors.New("invalid profile endpoint")
	}
	if ep.Protocol != "" && ep.Protocol != "sftp" && ep.Protocol != "ftp" {
		return errors.New("invalid profile protocol")
	}
	return nil
}

func validateKeyRecord(k store.Key) error {
	public, _, _, _, err := ssh.ParseAuthorizedKey(k.PublicKey)
	if err != nil {
		return fmt.Errorf("parse managed public key: %w", err)
	}
	if ssh.FingerprintSHA256(public) != k.Fingerprint {
		return errors.New("managed public key fingerprint mismatch")
	}
	if _, err := time.Parse(time.RFC3339Nano, k.CreatedAt); err != nil {
		return err
	}
	if k.SecretID != PrivateCredentialKey(k.ID) {
		return errors.New("managed key credential reference mismatch")
	}
	return nil
}

func cloneKey(k store.Key) store.Key {
	k.PublicKey = bytes.Clone(k.PublicKey)
	return k
}

func decodeHostFacts(data []byte, found bool) (map[string]hostinfo.Facts, error) {
	if !found {
		return map[string]hostinfo.Facts{}, nil
	}
	var values map[string]hostinfo.Facts
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, errcode.New("messageInvalidHostInformationFormat")
	}
	for key, facts := range values {
		// Records saved before platform detection were all collected from Linux.
		if facts.Platform == "" {
			facts.Platform = hostinfo.Linux
			values[key] = facts
		}
		if key == "" || !facts.Valid() {
			return nil, errcode.New("messageInvalidHostInformationRecord")
		}
	}
	return values, nil
}
