package catalog

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type sessionCredential struct {
	Revision string `json:"revision"`
	Secret   string `json:"secret"`
}

// Vault secret key constructors matching vault.expectedKind.
func SessionCredentialKey(id string) string    { return "session/" + id + "/credential" }
func PrivateCredentialKey(id string) string    { return "key/" + id + "/private" }
func PassphraseCredentialKey(id string) string { return "key/" + id + "/passphrase" }
func GatewayCredentialKey(id string) string    { return "gateway/" + id + "/credential" }
func WireGuardCredentialKey(id string) string  { return "gateway/" + id + "/wireguard" }

// ImportKeyRequest specifies inputs for importing an SSH private key into the
// catalog and encrypted vault.
type ImportKeyRequest struct {
	Name               string
	Data               []byte
	Passphrase         string
	Comment            string
	RememberPassphrase bool
}

// GenerateKeyRequest specifies inputs for generating a new SSH keypair.
type GenerateKeyRequest struct {
	Name               string
	KeyType            string // "Ed25519" (default) or "RSA 4096"
	Comment            string
	Passphrase         string
	RememberPassphrase bool
}

// KeyOperationResult holds the created key metadata and its prepared encrypted
// vault items for atomic persistence with store.SaveCatalog.
type KeyOperationResult struct {
	Key          store.Key
	VaultChanges *store.VaultChanges
}

// KeyByID returns a deep copy of the managed key metadata identified by id.
func (s *Service) KeyByID(id string) (store.Key, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if i := slices.IndexFunc(s.keys, func(k store.Key) bool { return k.ID == id }); i >= 0 {
		return cloneKey(s.keys[i]), true
	}
	return store.Key{}, false
}

// UpsertKey validates and inserts or updates managed key metadata in the catalog.
func (s *Service) UpsertKey(k store.Key) (store.Key, error) {
	if err := validateKeyRecord(k); err != nil {
		return store.Key{}, err
	}
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return store.Key{}, err
	}
	cloned := cloneKey(k)
	index := slices.IndexFunc(s.keys, func(existing store.Key) bool { return existing.ID == cloned.ID })
	trial := slices.Clone(s.keys)
	if index < 0 {
		trial = append(trial, cloned)
	} else {
		trial[index] = cloned
	}
	if err := ValidateSessionCatalog(s.hosts, trial); err != nil {
		s.mu.Unlock()
		return store.Key{}, err
	}
	s.keys = trial
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return cloneKey(cloned), nil
}

// DeleteKey removes managed key metadata id if no saved host or captured route
// in the catalog references it. Runtime active connection references must be
// checked by the coordinator (e.g. via service/conn.RefCount) before deletion.
func (s *Service) DeleteKey(id string) (store.Key, error) {
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return store.Key{}, err
	}
	index := slices.IndexFunc(s.keys, func(k store.Key) bool { return k.ID == id })
	if index < 0 {
		s.mu.Unlock()
		return store.Key{}, errcode.New("messageSelectAPrivateKey")
	}
	if s.keyCatalogUseCountLocked(id) > 0 {
		s.mu.Unlock()
		return store.Key{}, errors.New("managed private key is still referenced by saved hosts")
	}
	removed := cloneKey(s.keys[index])
	s.keys = slices.Delete(s.keys, index, index+1)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return removed, nil
}

// PrepareDeleteKeySecrets builds vault deletions for a managed key's private
// key and optional saved passphrase.
func (s *Service) PrepareDeleteKeySecrets(keyID string) (*store.VaultChanges, error) {
	return s.PrepareCatalogVaultChanges(nil, []string{
		PrivateCredentialKey(keyID),
		PassphraseCredentialKey(keyID),
	})
}

// PrepareDeleteHostSecrets builds vault deletions for a host's saved password.
func (s *Service) PrepareDeleteHostSecrets(hostID string) (*store.VaultChanges, error) {
	return s.PrepareCatalogVaultChanges(nil, []string{SessionCredentialKey(hostID)})
}

// PrepareDeleteGatewaySecrets removes the gateway's proxy credentials and tunnel identities.
func (s *Service) PrepareDeleteGatewaySecrets(gatewayID string) (*store.VaultChanges, error) {
	return s.PrepareCatalogVaultChanges(nil, []string{
		GatewayCredentialKey(gatewayID),
		WireGuardCredentialKey(gatewayID),
		MeshCredentialKey(gatewayID),
	})
}

// KeyCatalogUseCount returns the number of saved hosts referencing keyID
// directly or through a captured gateway route.
func (s *Service) KeyCatalogUseCount(keyID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.keyCatalogUseCountLocked(keyID)
}

func (s *Service) keyCatalogUseCountLocked(keyID string) int {
	refs := map[string]bool{}
	for _, h := range s.hosts {
		if h.Endpoint.KeyID == keyID {
			refs[h.ID] = true
		}
		if h.Endpoint.GatewayRoute != nil {
			for _, hop := range *h.Endpoint.GatewayRoute {
				if hop.SSH != nil && hop.SSH.KeyID == keyID {
					refs[hop.SSH.ID] = true
				}
			}
		}
	}
	return len(refs)
}

// ImportPrivateKey parses a raw or passphrase-encrypted SSH private key,
// encrypts it into prepared vault changes, and appends the key metadata to the
// catalog. If the key is encrypted and req.Passphrase is empty, it returns the
// underlying *ssh.PassphraseMissingError so callers can prompt for a passphrase.
func (s *Service) ImportPrivateKey(ctx context.Context, req ImportKeyRequest) (KeyOperationResult, error) {
	if err := ctx.Err(); err != nil {
		return KeyOperationResult{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return KeyOperationResult{}, errcode.New("messageEnterAKeyName")
	}
	data := slices.Clone(req.Data)
	defer clear(data)

	var raw any
	var err error
	if req.Passphrase != "" {
		phrase := []byte(req.Passphrase)
		defer clear(phrase)
		raw, err = ssh.ParseRawPrivateKeyWithPassphrase(data, phrase)
		if err != nil {
			return KeyOperationResult{}, errcode.Wrap("messageIncorrectKeyPassphraseOrUnsupportedFormat", err)
		}
	} else {
		raw, err = ssh.ParseRawPrivateKey(data)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return KeyOperationResult{}, err
		}
		if err != nil {
			return KeyOperationResult{}, errcode.Wrap("messageParsePrivateKey", err)
		}
	}

	return s.storeManagedKey(ctx, data, raw, name, req.Comment, req.Passphrase, req.RememberPassphrase)
}

// MaxPrivateKeyFileBytes caps private key file reads to prevent OOM on huge
// or special files.
const MaxPrivateKeyFileBytes = 1 << 20

// ReadPrivateKeyFile reads a regular private key file up to MaxPrivateKeyFileBytes.
func ReadPrivateKeyFile(path string) ([]byte, error) {
	return localfs.ReadRegularLimited(path, MaxPrivateKeyFileBytes)
}

// ImportPrivateKeyFile reads a private key file from path and imports it.
func (s *Service) ImportPrivateKeyFile(ctx context.Context, path, passphrase, comment string, remember bool) (KeyOperationResult, error) {
	if err := ctx.Err(); err != nil {
		return KeyOperationResult{}, err
	}
	data, err := ReadPrivateKeyFile(path)
	if err != nil {
		return KeyOperationResult{}, errcode.Wrap("messageReadPrivateKey", err)
	}
	defer clear(data)
	return s.ImportPrivateKey(ctx, ImportKeyRequest{
		Name:               filepath.Base(path),
		Data:               data,
		Passphrase:         passphrase,
		Comment:            comment,
		RememberPassphrase: remember,
	})
}

// GenerateKey creates a new Ed25519 or RSA 4096 SSH keypair, prepares encrypted
// vault changes, and appends the managed key metadata to the catalog.
func (s *Service) GenerateKey(ctx context.Context, req GenerateKeyRequest) (KeyOperationResult, error) {
	if err := ctx.Err(); err != nil {
		return KeyOperationResult{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return KeyOperationResult{}, errcode.New("messageEnterAKeyName")
	}

	var raw any
	var err error
	switch req.KeyType {
	case "", "Ed25519":
		_, raw, err = ed25519.GenerateKey(rand.Reader)
	case "RSA 4096":
		raw, err = rsa.GenerateKey(rand.Reader, 4096)
	default:
		return KeyOperationResult{}, errcode.New("messageUnknownKeyOperation")
	}
	if err != nil {
		return KeyOperationResult{}, errcode.Wrap("messageGeneratePrivateKey", err)
	}
	if err := ctx.Err(); err != nil {
		return KeyOperationResult{}, err
	}

	var block *pem.Block
	if req.Passphrase != "" {
		phrase := []byte(req.Passphrase)
		defer clear(phrase)
		block, err = ssh.MarshalPrivateKeyWithPassphrase(raw, req.Comment, phrase)
	} else {
		block, err = ssh.MarshalPrivateKey(raw, req.Comment)
	}
	if err != nil {
		return KeyOperationResult{}, errcode.Wrap("messageEncodePrivateKey", err)
	}
	data := pem.EncodeToMemory(block)
	defer clear(data)

	return s.storeManagedKey(ctx, data, raw, name, req.Comment, req.Passphrase, req.RememberPassphrase)
}

func (s *Service) storeManagedKey(ctx context.Context, data []byte, raw any, name, comment, passphrase string, remember bool) (KeyOperationResult, error) {
	if err := ctx.Err(); err != nil {
		return KeyOperationResult{}, err
	}
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return KeyOperationResult{}, errcode.Wrap("messageReadPublicKey", err)
	}
	id := NewID()
	public := ssh.MarshalAuthorizedKey(signer.PublicKey())
	cleanComment := sanitizeKeyComment(comment)
	if cleanComment != "" {
		public = []byte(strings.TrimSpace(string(public)) + " " + cleanComment + "\n")
	}
	items := []vault.PlainItem{
		{ID: PrivateCredentialKey(id), Kind: "private_key", Revision: id, Data: data},
	}
	if remember && passphrase != "" {
		phrase := []byte(passphrase)
		defer clear(phrase)
		items = append(items, vault.PlainItem{
			ID:       PassphraseCredentialKey(id),
			Kind:     "key_passphrase",
			Revision: id,
			Data:     phrase,
		})
	}
	changes, err := s.PrepareCatalogVaultChanges(items, nil)
	if err != nil {
		return KeyOperationResult{}, err
	}

	keyType, bits := ManagedKeyType(raw, signer.PublicKey())
	record := store.Key{
		ID:          id,
		SecretID:    PrivateCredentialKey(id),
		PublicKey:   public,
		Name:        name,
		Kind:        keyType,
		Bits:        bits,
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
		Comment:     comment,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339Nano),
	}

	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return KeyOperationResult{}, err
	}
	s.keys = append(s.keys, cloneKey(record))
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return KeyOperationResult{Key: cloneKey(record), VaultChanges: changes}, nil
}

// ManagedKeyType inspects a parsed private key and returns its display kind and bit length.
func ManagedKeyType(raw any, pub ssh.PublicKey) (string, int) {
	if signer, ok := raw.(crypto.Signer); ok {
		switch public := signer.Public().(type) {
		case *rsa.PublicKey:
			return "RSA", public.N.BitLen()
		case ed25519.PublicKey:
			return "Ed25519", 256
		case *ecdsa.PublicKey:
			return "ECDSA", public.Curve.Params().BitSize
		}
	}
	return pub.Type(), 0
}

// PrepareSessionSecrets updates password metadata on ep and encrypts any
// password or key passphrase changes into VaultChanges for atomic commit with
// store.SaveCatalog.
func (s *Service) PrepareSessionSecrets(ep *profile.Endpoint, password string, passwordChanged bool, passphrase string, passphraseChanged bool) (*store.VaultChanges, error) {
	InitializeEndpoint(ep)
	var items []vault.PlainItem
	var deleted []string
	defer func() {
		for _, item := range items {
			clear(item.Data)
		}
	}()
	if passwordChanged {
		revision := ""
		if password == "" {
			deleted = append(deleted, SessionCredentialKey(ep.ID))
		} else {
			revision = NewID()
			data, err := json.Marshal(sessionCredential{Revision: revision, Secret: password})
			if err != nil {
				return nil, err
			}
			items = append(items, vault.PlainItem{
				ID:       SessionCredentialKey(ep.ID),
				Kind:     "session_password",
				Revision: revision,
				Data:     data,
			})
		}
		ep.PasswordSaved = password != ""
		ep.PasswordRevision = revision
	}
	if passphraseChanged && ep.KeyID != "" {
		id := PassphraseCredentialKey(ep.KeyID)
		if passphrase == "" {
			deleted = append(deleted, id)
		} else {
			items = append(items, vault.PlainItem{
				ID:       id,
				Kind:     "key_passphrase",
				Revision: NewID(),
				Data:     []byte(passphrase),
			})
		}
	}
	ep.UpdatedAt = time.Now().UTC()
	return s.PrepareCatalogVaultChanges(items, deleted)
}

// ClearStoredPasswords prepares vault deletions for saved session passwords and
// clears PasswordSaved/PasswordRevision on matching catalog hosts. When hostIDs
// is empty, all hosts with PasswordSaved == true are cleared.
func (s *Service) ClearStoredPasswords(hostIDs []string) ([]string, *store.VaultChanges, error) {
	s.mu.RLock()
	targets := hostIDs
	if len(targets) == 0 {
		for _, h := range s.hosts {
			if h.Endpoint.PasswordSaved {
				targets = append(targets, h.ID)
			}
		}
	} else {
		targets = slices.Clone(targets)
	}
	s.mu.RUnlock()

	deleted := make([]string, 0, len(targets))
	for _, id := range targets {
		deleted = append(deleted, SessionCredentialKey(id))
	}
	changes, err := s.PrepareCatalogVaultChanges(nil, deleted)
	if err != nil {
		return nil, nil, err
	}

	changedSet := make(map[string]bool, len(targets))
	for _, id := range targets {
		changedSet[id] = true
	}

	s.mu.Lock()
	updatedAt := time.Now().UTC()
	anyChanged := false
	for i := range s.hosts {
		ep := &s.hosts[i].Endpoint
		if changedSet[ep.ID] {
			ep.PasswordSaved = false
			ep.PasswordRevision = ""
			ep.UpdatedAt = updatedAt
			anyChanged = true
		}
	}
	if anyChanged {
		s.rev++
	}
	dirty := s.onDirty
	s.mu.Unlock()

	if anyChanged && dirty != nil {
		dirty()
	}
	return targets, changes, nil
}

// ExportPrivateKey writes a managed private key from the vault to destPath
// atomically via a private temporary file, refusing symlinks or special files
// and securely overwriting staging files on error.
func (s *Service) ExportPrivateKey(ctx context.Context, keyID, destPath string) (retErr error) {
	data, err := s.SSHPrivateKey(ctx, keyID)
	if err != nil {
		return err
	}
	defer clear(data)

	if info, err := os.Lstat(destPath); err == nil {
		if !info.Mode().IsRegular() {
			return errcode.New("messageTheExportDestinationMustBeARegularFile")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(destPath), ".burrow-key-export-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() {
		if temporary != "" {
			if cleanErr := RemoveSecretFile(temporary); cleanErr != nil {
				retErr = errors.Join(retErr, errcode.Wrap("messageCleanUpExportStagingFile", cleanErr))
			}
		}
	}()

	if err := localfs.Protect(file); err != nil {
		return errors.Join(err, file.Close())
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return errcode.Wrap("messageExportPrivateKey3", err)
	}
	if err := os.Rename(temporary, destPath); err != nil {
		return err
	}
	temporary = ""
	return nil
}

// RemoveSecretFile overwrites a regular file with zeroes, truncates, syncs,
// and removes it.
func RemoveSecretFile(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			if size := info.Size(); size > 0 {
				zeros := make([]byte, min(size, 64*1024))
				for remaining := size; remaining > 0; {
					n := min(remaining, int64(len(zeros)))
					if _, werr := f.Write(zeros[:n]); werr != nil {
						break
					}
					remaining -= n
				}
			}
			_ = f.Truncate(0)
			_ = f.Sync()
			_ = f.Close()
		}
	}
	return os.Remove(path)
}

// ProbeSSHAgent queries the platform's local ssh-agent with a bounded timeout
// and returns the count of loaded keys.
func ProbeSSHAgent(ctx context.Context) (int, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := sshclient.DialAgent(probeCtx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return 0, err
	}
	keys, err := agent.NewClient(conn).List()
	return len(keys), err
}

func sanitizeKeyComment(comment string) string {
	if comment == "" {
		return ""
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return ' '
		}
		return r
	}, comment))
}
