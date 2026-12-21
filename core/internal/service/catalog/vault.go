package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"golang.org/x/crypto/ssh"
)

// ProtectionMode describes how the vault DEK is wrapped.
type ProtectionMode string

const (
	ProtectionLocal    ProtectionMode = "local"
	ProtectionPassword ProtectionMode = "password"
)

// ProtectionChangeKind selects the vault protection transition to perform.
type ProtectionChangeKind string

const (
	ProtectionEnable  ProtectionChangeKind = "enable"
	ProtectionChange  ProtectionChangeKind = "change"
	ProtectionDisable ProtectionChangeKind = "disable"
)

// VaultStatus is an immutable, FFI-friendly summary of the credential vault.
type VaultStatus struct {
	Ready           bool           `json:"ready"`
	Initialized     bool           `json:"initialized"`
	RequirePassword bool           `json:"requirePassword"`
	Unlocked        bool           `json:"unlocked"`
	ProtectionMode  ProtectionMode `json:"protectionMode"`
	MigrationNeeded bool           `json:"migrationNeeded"`
	Blocked         bool           `json:"blocked"`
	Busy            bool           `json:"busy"`
	Changing        bool           `json:"changing"`
	State           string         `json:"state"`
	Error           string         `json:"error,omitempty"`
}

// ErrLegacySecretNotFound signals that a requested pre-vault credential does
// not exist in the platform legacy secret store.
var ErrLegacySecretNotFound = errors.New("legacy secret not found")

// LegacyCredentialStore reads pre-vault passwords and passphrases from legacy
// OS secret storage (injected by desktop/host without importing mygo here).
type LegacyCredentialStore interface {
	Get(account string) ([]byte, error)
}

// MigrationPassphraseError reports that a legacy encrypted private key requires
// its original passphrase to complete migration into the vault.
type MigrationPassphraseError struct {
	ID   string
	Name string
}

func (e *MigrationPassphraseError) Error() string {
	return errcode.Concat("",
		errcode.Key("messageMigratingPrivateKey"),
		errcode.RawText(e.Name),
		errcode.Key("messageRequiresItsOriginalPassphrase"),
	).String()
}

// MigrationCredentialError reports that a legacy session password could not be
// found in OS storage and must be re-entered to complete migration.
type MigrationCredentialError struct {
	ID   string
	Name string
}

func (e *MigrationCredentialError) Error() string {
	return errcode.Concat("",
		errcode.Key("messageMigratingSession"),
		errcode.RawText(e.Name),
		errcode.Key("messageRequiresTheMissingSavedPasswordToBeEnteredAgain"),
	).String()
}

// ProtectionCleanupError reports that the vault protection change committed
// durably, but deleting the superseded local key file failed.
type ProtectionCleanupError struct {
	Cause error
}

func (e *ProtectionCleanupError) Error() string {
	if e == nil || e.Cause == nil {
		return ""
	}
	return e.Cause.Error()
}

func (e *ProtectionCleanupError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ProtectionChangeRequest validates and initiates a vault protection change.
type ProtectionChangeRequest struct {
	Kind    ProtectionChangeKind
	Current string
	New     string
	Confirm string
}

// PreparedProtectionChange is a validated, single-use handle returned by
// PrepareProtectionChange and consumed by ApplyProtectionChange or
// CancelProtectionChange.
type PreparedProtectionChange struct {
	token           uint64
	requirePassword bool
	current         []byte
	next            []byte
}

func (p *PreparedProtectionChange) scrub() {
	clear(p.current)
	clear(p.next)
	p.current = nil
	p.next = nil
	p.token = 0
}

// AttachVault binds an opened vault.Manager (or open error) to the service.
func (s *Service) AttachVault(vm *vault.Manager, openErr error) {
	s.mu.Lock()
	s.setVaultLocked(vm, openErr)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
}

// OpenVault opens a vault.Manager on db/dataDir using the service's injected
// LegacyKeyStore and attaches it.
func (s *Service) OpenVault(ctx context.Context, db *store.Store, dataDir string) error {
	s.mu.RLock()
	legacyKeys := s.legacyKeyStore
	s.mu.RUnlock()

	vm, err := vault.OpenWithKeyStore(ctx, db, dataDir, legacyKeys)
	s.mu.Lock()
	if dataDir != "" {
		s.dataDir = dataDir
	}
	s.setVaultLocked(vm, err)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return err
}

// CloseVault clears the in-memory vault DEK and detaches the vault manager.
func (s *Service) CloseVault() {
	s.mu.Lock()
	vm := s.vault
	s.vault = nil
	s.vaultStatus = VaultStatus{State: "unattached"}
	s.protectionToken = 0
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if vm != nil {
		vm.Close()
	}
	if dirty != nil {
		dirty()
	}
}

// VaultStatus returns the current immutable vault status snapshot.
func (s *Service) VaultStatus() VaultStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentVaultStatusLocked()
}

func (s *Service) setVaultLocked(vm *vault.Manager, openErr error) {
	s.vault = vm
	s.protectionToken = 0
	if openErr != nil {
		s.vaultStatus = VaultStatus{
			State:   "blocked",
			Blocked: true,
			Error:   openErr.Error(),
		}
		return
	}
	if vm == nil {
		s.vaultStatus = VaultStatus{State: "unattached"}
		return
	}
	s.vaultStatus = computeVaultStatus(vm, false, false, "")
}

func (s *Service) currentVaultStatusLocked() VaultStatus {
	if s.vault == nil {
		return s.vaultStatus
	}
	st := computeVaultStatus(s.vault, s.vaultStatus.Busy, s.vaultStatus.Changing, s.vaultStatus.Error)
	if s.vaultStatus.Blocked {
		st.Blocked = true
		st.Ready = false
		st.State = "blocked"
	}
	return st
}

func computeVaultStatus(vm *vault.Manager, busy, changing bool, errMsg string) VaultStatus {
	state := vm.State()
	reqPwd := vm.RequiresPassword()
	unlocked := vm.Unlocked()
	mode := ProtectionLocal
	if reqPwd {
		mode = ProtectionPassword
	}
	blocked := state == "blocked"
	initialized := state == "ready"
	migrationNeeded := state == "pending_migration"
	ready := initialized && unlocked && !blocked && !changing
	return VaultStatus{
		Ready:           ready,
		Initialized:     initialized,
		RequirePassword: reqPwd,
		Unlocked:        unlocked,
		ProtectionMode:  mode,
		MigrationNeeded: migrationNeeded,
		Blocked:         blocked,
		Busy:            busy,
		Changing:        changing,
		State:           state,
		Error:           errMsg,
	}
}

// InitVault initializes a pending_init or pending_migration vault with optional
// migrated items and key secret ID updates.
func (s *Service) InitVault(ctx context.Context, items []vault.PlainItem, keySecretMap map[string]string) error {
	s.mu.Lock()
	if s.vault == nil {
		s.mu.Unlock()
		return vault.ErrLocked
	}
	if s.vaultStatus.Busy || s.vaultStatus.Changing {
		s.mu.Unlock()
		return errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	}
	vm := s.vault
	s.vaultStatus.Busy = true
	s.vaultStatus.Error = ""
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}

	err := vm.Initialize(ctx, items, keySecretMap)

	s.mu.Lock()
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	if s.vault == vm {
		s.vaultStatus = computeVaultStatus(vm, false, false, errText)
	}
	s.rev++
	dirty = s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return err
}

// UnlockVault unlocks a password-protected vault and updates VaultStatus.
func (s *Service) UnlockVault(ctx context.Context, password []byte) error {
	s.mu.Lock()
	if s.vault == nil {
		s.mu.Unlock()
		return vault.ErrLocked
	}
	if s.vaultStatus.Busy || s.vaultStatus.Changing {
		s.mu.Unlock()
		return errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	}
	vm := s.vault
	s.vaultStatus.Busy = true
	s.vaultStatus.Error = ""
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}

	secret := bytes.Clone(password)
	defer clear(secret)
	err := vm.Unlock(ctx, secret)

	s.mu.Lock()
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	if s.vault == vm {
		s.vaultStatus = computeVaultStatus(vm, false, false, errText)
	}
	s.rev++
	dirty = s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return err
}

// LockVault zeroes the vault's in-memory DEK so all subsequent secret reads
// and vault writes are denied with vault.ErrLocked until unlocked again.
func (s *Service) LockVault() {
	s.mu.Lock()
	vm := s.vault
	s.mu.Unlock()

	if vm != nil {
		vm.Close()
	}

	s.mu.Lock()
	if s.vault == vm && vm != nil {
		s.vaultStatus = computeVaultStatus(vm, false, false, "")
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
}

const (
	ProtectionCurrentField = iota
	ProtectionNewField
	ProtectionConfirmField
	ProtectionFieldCount
)

// FieldErrors reports each applicable error without changing the vault.
func (req ProtectionChangeRequest) FieldErrors() [ProtectionFieldCount]error {
	var issues [ProtectionFieldCount]error
	if req.Kind != ProtectionEnable && req.Current == "" {
		issues[ProtectionCurrentField] = errcode.New("messageEnterTheCurrentPassword")
	}
	if req.Kind == ProtectionDisable {
		return issues
	}
	if req.New == "" {
		issues[ProtectionNewField] = errcode.New("messageEnterANewPassword")
	} else {
		issues[ProtectionNewField] = vault.ValidatePassword(req.New)
	}
	if req.Confirm == "" {
		issues[ProtectionConfirmField] = errcode.New("messageEnterTheNewPasswordAgain")
	} else if req.Confirm != req.New {
		issues[ProtectionConfirmField] = errcode.New("messageThePasswordsDoNotMatch")
	}
	return issues
}

func ValidateProtectionChange(req ProtectionChangeRequest) error {
	switch req.Kind {
	case ProtectionEnable, ProtectionChange, ProtectionDisable:
		for _, err := range req.FieldErrors() {
			if err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("unsupported protection change kind")
	}
}

// PrepareProtectionChange validates req, ensures the vault is unlocked and idle,
// marks VaultStatus.Changing = true, and returns a single-use handle to execute
// on the serialized persistence writer via ApplyProtectionChange.
func (s *Service) PrepareProtectionChange(req ProtectionChangeRequest) (PreparedProtectionChange, error) {
	if err := ValidateProtectionChange(req); err != nil {
		return PreparedProtectionChange{}, err
	}

	s.mu.Lock()
	if s.vault == nil || !s.vault.Unlocked() {
		s.mu.Unlock()
		return PreparedProtectionChange{}, vault.ErrLocked
	}
	if s.vaultStatus.Busy || s.vaultStatus.Changing || s.vaultStatus.Blocked || s.vault.State() != "ready" {
		s.mu.Unlock()
		return PreparedProtectionChange{}, errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	}
	s.protectionToken++
	token := s.protectionToken
	s.vaultStatus.Changing = true
	s.vaultStatus.Ready = false
	s.vaultStatus.Error = ""
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}

	return PreparedProtectionChange{
		token:           token,
		requirePassword: req.Kind != ProtectionDisable,
		current:         []byte(req.Current),
		next:            []byte(req.New),
	}, nil
}

// CancelProtectionChange aborts an unapplied PreparedProtectionChange, clearing
// VaultStatus.Changing and scrubbing secret buffers.
func (s *Service) CancelProtectionChange(prepared PreparedProtectionChange) {
	defer prepared.scrub()
	if prepared.token == 0 {
		return
	}

	s.mu.Lock()
	if s.protectionToken != prepared.token || !s.vaultStatus.Changing {
		s.mu.Unlock()
		return
	}
	if s.vault != nil {
		s.vaultStatus = computeVaultStatus(s.vault, false, false, "")
	} else {
		s.vaultStatus.Changing = false
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
}

// ApplyProtectionChange executes a prepared vault protection transition, retires
// any obsolete local wrapping key file after durable commit, and reconciles
// VaultStatus. If cleanup of the superseded local key file fails, it returns
// *ProtectionCleanupError while still reflecting the committed protection mode.
func (s *Service) ApplyProtectionChange(ctx context.Context, prepared PreparedProtectionChange) error {
	defer prepared.scrub()

	s.mu.Lock()
	if prepared.token == 0 || s.protectionToken != prepared.token || !s.vaultStatus.Changing {
		s.mu.Unlock()
		return errors.New("invalid or expired protection change token")
	}
	vm := s.vault
	if vm == nil {
		s.vaultStatus.Changing = false
		s.mu.Unlock()
		return vault.ErrLocked
	}
	s.mu.Unlock()

	current := string(prepared.current)
	next := string(prepared.next)
	obsolete, err := vm.ChangeProtection(ctx, current, next, prepared.requirePassword)
	current, next = "", ""

	var cleanupErr error
	if err == nil {
		if ce := obsolete.Run(RemoveSecretFile); ce != nil {
			cleanupErr = &ProtectionCleanupError{Cause: ce}
		}
	}

	s.mu.Lock()
	if s.vault == vm {
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		st := computeVaultStatus(vm, false, false, errText)
		if err != nil && vm.State() == "blocked" {
			st.Ready = false
			st.Blocked = true
			st.State = "blocked"
		}
		s.vaultStatus = st
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	if err != nil {
		return err
	}
	return cleanupErr
}

// MigrateLegacyVault migrates pre-vault OS-stored session passwords and disk
// private key files into a pending_migration vault atomically.
func (s *Service) MigrateLegacyVault(ctx context.Context, db *store.Store, temporary map[string]string) error {
	s.mu.Lock()
	if s.vault == nil {
		s.mu.Unlock()
		return vault.ErrLocked
	}
	if s.vaultStatus.Busy || s.vaultStatus.Changing {
		s.mu.Unlock()
		return errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	}
	vm := s.vault
	source := s.legacyCredStore
	dataDir := s.dataDir
	s.vaultStatus.Busy = true
	s.vaultStatus.Error = ""
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}

	err := migrateLegacyVaultData(ctx, db, vm, source, dataDir, temporary)

	s.mu.Lock()
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	if s.vault == vm {
		s.vaultStatus = computeVaultStatus(vm, false, false, errText)
	}
	s.rev++
	dirty = s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return err
}

func migrateLegacyVaultData(ctx context.Context, db *store.Store, vm *vault.Manager, source LegacyCredentialStore, dataDir string, temporary map[string]string) error {
	cat, err := db.ReadCatalog(ctx)
	if err != nil {
		return err
	}
	profiles, err := db.LegacyCredentialProfiles(ctx)
	if err != nil {
		return err
	}
	readLegacy := func(account string) ([]byte, error) {
		if source == nil {
			return nil, ErrLegacySecretNotFound
		}
		return source.Get(account)
	}

	items := []vault.PlainItem{}
	defer func() {
		for _, item := range items {
			clear(item.Data)
		}
	}()

	latest := make(map[string]profile.Endpoint, len(cat.Profiles))
	for _, p := range cat.Profiles {
		var ep profile.Endpoint
		if err := json.Unmarshal(p.Value, &ep); err != nil {
			return err
		}
		latest[ep.ID] = ep
	}

	seen := map[string]bool{}
	for _, data := range profiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		var ep profile.Endpoint
		if err := json.Unmarshal(data, &ep); err != nil {
			return err
		}
		if !ep.PasswordSaved || seen[ep.ID] {
			continue
		}
		if current, present := latest[ep.ID]; present && current.PasswordSaved {
			ep = current
		}
		id := SessionCredentialKey(ep.ID)
		var value []byte
		if explicit, present := temporary[id]; present {
			if explicit == "" || ep.PasswordRevision == "" {
				return errcode.New("messageTheReEnteredPasswordOrPreviousCredentialVersionIsInvalid")
			}
			value, err = json.Marshal(sessionCredential{Revision: ep.PasswordRevision, Secret: explicit})
		} else {
			value, err = readLegacy(id)
		}
		if errors.Is(err, ErrLegacySecretNotFound) {
			return &MigrationCredentialError{ID: id, Name: ep.Name}
		}
		if err != nil {
			return errcode.Errorf("messageMigratePasswordForSession", ep.Name, err)
		}
		var cred sessionCredential
		if err := json.Unmarshal(value, &cred); err != nil || cred.Revision == "" || cred.Secret == "" {
			clear(value)
			return errcode.New("messageInvalidLegacySessionCredentialFormat")
		}
		items = append(items, vault.PlainItem{
			ID:       SessionCredentialKey(ep.ID),
			Kind:     "session_password",
			Revision: cred.Revision,
			Data:     value,
		})
		seen[ep.ID] = true
	}

	keys := map[string]string{}
	for _, key := range cat.Keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		expected := filepath.Join(dataDir, "keys", key.ID)
		if !localfs.ValidName(key.ID) || filepath.Clean(key.SecretID) != expected {
			return errcode.New("messageInvalidLegacyManagedPrivateKeyPath")
		}
		info, err := os.Lstat(expected)
		if err != nil {
			return errcode.Errorf("messageMigratePrivateKey", key.Name, err)
		}
		if !info.Mode().IsRegular() {
			return errcode.New("messageALegacyManagedPrivateKeyMustBeARegularFile")
		}
		if err := localfs.CheckPrivate(expected, info); err != nil {
			return err
		}
		data, err := os.ReadFile(expected)
		if err != nil {
			return err
		}
		id := PrivateCredentialKey(key.ID)
		items = append(items, vault.PlainItem{
			ID:       id,
			Kind:     "private_key",
			Revision: key.ID,
			Data:     data,
		})
		phrase, err := readLegacy(PassphraseCredentialKey(key.ID))
		saved := err == nil
		if err != nil && !errors.Is(err, ErrLegacySecretNotFound) {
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
				return &MigrationPassphraseError{ID: key.ID, Name: key.Name}
			}
			signer, parseErr = ssh.ParsePrivateKeyWithPassphrase(data, password)
			if parseErr != nil {
				clear(phrase)
				return &MigrationPassphraseError{ID: key.ID, Name: key.Name}
			}
		}
		if saved {
			savedPhrase := bytes.Clone(password)
			clear(phrase)
			items = append(items, vault.PlainItem{
				ID:       PassphraseCredentialKey(key.ID),
				Kind:     "key_passphrase",
				Revision: key.ID,
				Data:     savedPhrase,
			})
		}
		if parseErr != nil {
			return errcode.Errorf("messageVerifyPrivateKey", key.Name, parseErr)
		}
		public, _, _, _, err := ssh.ParseAuthorizedKey(key.PublicKey)
		if err != nil {
			return err
		}
		if !bytes.Equal(public.Marshal(), signer.PublicKey().Marshal()) || ssh.FingerprintSHA256(public) != key.Fingerprint {
			return errcode.New("messageTheMigratedPublicKeyDoesNotMatchTheSavedFingerprint")
		}
		keys[key.ID] = id
	}

	return vm.Initialize(ctx, items, keys)
}

func (s *Service) unlockedVault() (*vault.Manager, error) {
	s.mu.RLock()
	vm := s.vault
	blocked := s.vaultStatus.Blocked
	s.mu.RUnlock()
	if vm == nil || blocked || !vm.Unlocked() {
		return nil, vault.ErrLocked
	}
	return vm, nil
}

// ReadSecret decrypts and returns raw secret bytes for ref from the vault.
// Always denies reads with vault.ErrLocked when the vault is locked or detached.
// The caller should zero the returned slice after use.
func (s *Service) ReadSecret(ctx context.Context, ref string) ([]byte, error) {
	vm, err := s.unlockedVault()
	if err != nil {
		return nil, err
	}
	return vm.Get(ctx, ref)
}

// PrepareCatalogVaultChanges encrypts items and builds deletions for the active
// vault epoch. Denies writes with vault.ErrLocked when locked or detached.
func (s *Service) PrepareCatalogVaultChanges(items []vault.PlainItem, deleted []string) (*store.VaultChanges, error) {
	vm, err := s.unlockedVault()
	if err != nil {
		return nil, err
	}
	return vm.Prepare(items, deleted)
}

// SessionPassword decrypts the saved password for saved host hostID, validating
// revision integrity against the host record.
func (s *Service) SessionPassword(ctx context.Context, hostID string) (string, error) {
	rec, ok := s.HostByID(hostID)
	if !ok {
		return "", errcode.New("sessionUnavailableForTransfer")
	}
	return s.EndpointPassword(ctx, rec.Endpoint)
}

// EndpointPassword decrypts the saved password for ep (which may be a saved
// host or an immutable connection/transfer snapshot), validating revision match.
func (s *Service) EndpointPassword(ctx context.Context, ep profile.Endpoint) (string, error) {
	if !ep.PasswordSaved {
		return "", nil
	}
	data, err := s.ReadSecret(ctx, SessionCredentialKey(ep.ID))
	if err == nil {
		defer clear(data)
		if ep.PasswordRevision == "" {
			return "", errcode.Wrap("messageTheSavedPasswordHasChangedEnterItAgainForThisSession", vault.ErrNotFound)
		}
		var cred sessionCredential
		if err := json.Unmarshal(data, &cred); err != nil || cred.Revision == "" || cred.Secret == "" {
			return "", errcode.New("messageInvalidSavedSessionCredentialFormat")
		}
		if cred.Revision != ep.PasswordRevision {
			return "", errcode.Wrap("messageTheSavedPasswordDoesNotMatchThisSessionSnapshotEnterItAgain", vault.ErrNotFound)
		}
		return cred.Secret, nil
	}
	if !errors.Is(err, vault.ErrNotFound) {
		return "", errcode.Wrap("messageReadSessionPassword", err)
	}
	return "", errcode.Wrap("messageTheSavedPasswordForThisSessionIsNoLongerAvailableEnterItAgain", vault.ErrNotFound)
}

// GatewayPassword decrypts the saved SOCKS5 password for gatewayID.
func (s *Service) GatewayPassword(ctx context.Context, gatewayID string) (string, error) {
	g, ok := s.GatewayByID(gatewayID)
	if !ok {
		return "", errcode.Errorf("messageGatewayDoesNotExist", gatewayID)
	}
	if g.Kind != "socks5" || g.SOCKS == nil {
		return "", errcode.New("messageInvalidSocks5GatewayConfiguration")
	}
	return s.SOCKSGatewayPassword(ctx, g.ID, *g.SOCKS)
}

// SOCKSGatewayPassword decrypts and validates the saved SOCKS5 password for a
// captured hop or gateway configuration.
func (s *Service) SOCKSGatewayPassword(ctx context.Context, gatewayID string, opts profile.SOCKSGateway) (string, error) {
	if opts.Username == "" || !opts.PasswordSaved {
		return "", nil
	}
	data, err := s.ReadSecret(ctx, GatewayCredentialKey(gatewayID))
	if err != nil {
		return "", errcode.Wrap("messageReadPassword", err)
	}
	var cred sessionCredential
	err = json.Unmarshal(data, &cred)
	clear(data)
	if err != nil {
		return "", err
	}
	if cred.Revision != opts.PasswordRevision {
		return "", errcode.New("messageTheSavedSocks5PasswordHasChangedReconnectToUseIt")
	}
	if len(cred.Secret) == 0 || len(cred.Secret) > 255 {
		return "", errcode.New("messageTheSocks5PasswordMustBeBytes")
	}
	return cred.Secret, nil
}

// WireGuardCredential decrypts and validates the saved WireGuard credential for
// gatewayID.
func (s *Service) WireGuardCredential(ctx context.Context, gatewayID string) (WireGuardCredential, error) {
	g, ok := s.GatewayByID(gatewayID)
	if !ok {
		return WireGuardCredential{}, errcode.Errorf("messageGatewayDoesNotExist", gatewayID)
	}
	if g.Kind != "wireguard" || g.WG == nil {
		return WireGuardCredential{}, errcode.New("wgRouteFirst")
	}
	return s.WireGuardCredentialForHop(ctx, g.ID, g.WG.CredentialRevision)
}

// WireGuardCredentialForHop decrypts and validates the WireGuard credential for
// a captured hop or gateway ID + expected credential revision.
func (s *Service) WireGuardCredentialForHop(ctx context.Context, gatewayID, expectedRevision string) (WireGuardCredential, error) {
	data, err := s.ReadSecret(ctx, WireGuardCredentialKey(gatewayID))
	if err != nil {
		return WireGuardCredential{}, errcode.Wrap("wgReadCredential", err)
	}
	defer clear(data)
	var cred WireGuardCredential
	if err := json.Unmarshal(data, &cred); err != nil {
		return WireGuardCredential{}, err
	}
	if cred.Revision != expectedRevision {
		return WireGuardCredential{}, errcode.New("wgCredentialChanged")
	}
	return cred, nil
}

// WireGuardPrivateKey decrypts and returns only the WireGuard private key for
// gatewayID.
func (s *Service) WireGuardPrivateKey(ctx context.Context, gatewayID string) (string, error) {
	cred, err := s.WireGuardCredential(ctx, gatewayID)
	if err != nil {
		return "", err
	}
	key := cred.PrivateKey
	cred.PrivateKey, cred.PresharedKey = "", ""
	return key, nil
}

// SSHPrivateKey decrypts and returns the PEM bytes of managed key keyID.
// The caller should zero the returned slice after use.
func (s *Service) SSHPrivateKey(ctx context.Context, keyID string) ([]byte, error) {
	k, ok := s.KeyByID(keyID)
	if !ok {
		return nil, errcode.New("messageSelectAPrivateKey")
	}
	return s.ReadSecret(ctx, k.SecretID)
}

// SSHKeyPassphrase decrypts and returns the saved passphrase for managed key
// keyID, or vault.ErrNotFound when no passphrase was saved.
func (s *Service) SSHKeyPassphrase(ctx context.Context, keyID string) (string, error) {
	if _, ok := s.KeyByID(keyID); !ok {
		return "", errcode.New("messageSelectAPrivateKey")
	}
	data, err := s.ReadSecret(ctx, PassphraseCredentialKey(keyID))
	if err != nil {
		return "", err
	}
	passphrase := string(data)
	clear(data)
	return passphrase, nil
}
