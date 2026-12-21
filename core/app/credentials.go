package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"golang.org/x/crypto/ssh"
)

type (
	LegacyKeyStore           = vault.KeyStore
	LegacyCredentialStore    = catalog.LegacyCredentialStore
	VaultStatus              = catalog.VaultStatus
	ProtectionChangeKind     = catalog.ProtectionChangeKind
	ProtectionChangeRequest  = catalog.ProtectionChangeRequest
	ProtectionCleanupError   = catalog.ProtectionCleanupError
	MigrationPassphraseError = catalog.MigrationPassphraseError
	MigrationCredentialError = catalog.MigrationCredentialError
)

const (
	ProtectionEnable  = catalog.ProtectionEnable
	ProtectionChange  = catalog.ProtectionChange
	ProtectionDisable = catalog.ProtectionDisable

	ProtectionCurrentField = catalog.ProtectionCurrentField
	ProtectionNewField     = catalog.ProtectionNewField
	ProtectionConfirmField = catalog.ProtectionConfirmField
	ProtectionFieldCount   = catalog.ProtectionFieldCount
)

var (
	ErrUnlock               = vault.ErrUnlock
	ErrLegacySecretNotFound = catalog.ErrLegacySecretNotFound
)

func (a *App) VaultStatus() VaultStatus         { return a.catalog.VaultStatus() }
func (a *App) Key(id string) (ManagedKey, bool) { return a.catalog.KeyByID(id) }

type KeyReferences struct {
	Profiles []string
	Other    int
}

func (a *App) KeyUseCount(id string, extra KeyReferences) int {
	return a.keyUseCount(id, a.catalog.Snapshot().Hosts, extra)
}

func (a *App) keyUseCount(id string, hosts []HostRecord, extra KeyReferences) int {
	references := map[string]bool{}
	if a.conn.Snapshot().ActiveKeyUses[id] > 0 {
		references["gateway/"+id] = true
	}
	addConfig := func(cfg profile.Config) {
		if cfg.KeyID == id {
			references[cfg.ID] = true
		}
		if cfg.GatewayRoute != nil {
			for _, hop := range *cfg.GatewayRoute {
				if hop.SSH != nil && hop.SSH.KeyID == id {
					references[hop.SSH.ID] = true
				}
			}
		}
	}
	for _, h := range hosts {
		addConfig(h.Endpoint.Config)
	}
	for _, task := range a.transfer.Snapshot().Tasks {
		addConfig(task.Session.Endpoint.Config)
	}
	for _, ref := range extra.Profiles {
		references[ref] = true
	}
	if len(references) == 0 && a.conn.RefCount(conn.RefFilter{KeyID: id}) > 0 {
		references["conn/"+id] = true
	}

	return len(references) + extra.Other
}

type KeyInput struct {
	Name, KeyType, Comment, Passphrase string
	RememberPassphrase                 bool
}

// PendingKeyImport retains the exact encrypted bytes selected by the user.
// A retry never reopens a potentially different file at the same path.
type PendingKeyImport struct {
	Name string
	data []byte
}

func (p PendingKeyImport) Clone() PendingKeyImport {
	p.data = slices.Clone(p.data)
	return p
}

func (p *PendingKeyImport) Clear() {
	clear(p.data)
	p.data = nil
}

func (a *App) ImportKeyFile(ctx context.Context, path string) (ManagedKey, *PendingKeyImport, error) {
	data, err := catalog.ReadPrivateKeyFile(path)
	if err != nil {
		return ManagedKey{}, nil, errcode.Wrap("messageReadPrivateKey", err)
	}
	pending := PendingKeyImport{Name: filepath.Base(path), data: data}
	key, err := a.ImportKey(ctx, pending, KeyInput{Name: pending.Name})
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		return ManagedKey{}, &pending, nil
	}
	pending.Clear()
	return key, nil, err
}

func (a *App) ImportKey(ctx context.Context, pending PendingKeyImport, input KeyInput) (ManagedKey, error) {
	return a.saveKey(ctx, func(draft *catalog.Service) (catalog.KeyOperationResult, error) {
		return draft.ImportPrivateKey(ctx, catalog.ImportKeyRequest{
			Name: input.Name, Data: pending.data, Comment: input.Comment,
			Passphrase: input.Passphrase, RememberPassphrase: input.RememberPassphrase,
		})
	})
}

func (a *App) GenerateKey(ctx context.Context, input KeyInput) (ManagedKey, error) {
	return a.saveKey(ctx, func(draft *catalog.Service) (catalog.KeyOperationResult, error) {
		return draft.GenerateKey(ctx, catalog.GenerateKeyRequest{
			Name: input.Name, KeyType: input.KeyType, Comment: input.Comment,
			Passphrase: input.Passphrase, RememberPassphrase: input.RememberPassphrase,
		})
	})
}

func (a *App) saveKey(ctx context.Context, prepare func(*catalog.Service) (catalog.KeyOperationResult, error)) (ManagedKey, error) {
	var key ManagedKey
	err := a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		res, err := prepare(draft)
		key = res.Key
		return res.VaultChanges, err
	})
	if err != nil {
		return ManagedKey{}, err
	}
	return key, nil
}

func (a *App) RenameKey(ctx context.Context, id, name string) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		key, ok := draft.KeyByID(id)
		if !ok {
			return nil, errcode.New("messageTheKeyNoLongerExists")
		}
		key.Name = strings.TrimSpace(name)
		if key.Name == "" {
			return nil, errcode.New("messageEnterAKeyName")
		}
		_, err := draft.UpsertKey(key)
		return nil, err
	})
}

func (a *App) DeleteKey(ctx context.Context, id string, extra KeyReferences) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		if a.keyUseCount(id, draft.Snapshot().Hosts, extra) > 0 {
			return nil, errcode.New("messageThisKeyIsUsedByASessionAndCannotBeDeleted")
		}
		if _, err := draft.DeleteKey(id); err != nil {
			return nil, err
		}
		return draft.PrepareDeleteKeySecrets(id)
	})
}

func (a *App) ClearStoredPasswords(ctx context.Context) ([]string, error) {
	var ids []string
	err := a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		cleared, changes, err := draft.ClearStoredPasswords(nil)
		if err != nil {
			return nil, err
		}
		secrets, err := a.Store().VaultIDs(ctx, "jumpserver/")
		if err != nil {
			return nil, err
		}
		for id := range secrets {
			changes.Delete = append(changes.Delete, id)
		}
		ids = cleared
		return changes, err
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		a.conn.ClearCachedPassword(id)
	}
	return ids, nil
}

func (a *App) ExportPrivateKey(ctx context.Context, id, path string) error {
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	return a.catalog.ExportPrivateKey(ctx, id, path)
}
