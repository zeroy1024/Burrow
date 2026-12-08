package desktop

import (
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	"golang.org/x/crypto/ssh"
)

type credentialState struct {
	draft                      *credentialDraft
	busy                       bool
	notice                     locales.Text
	serial                     uint64
	cancel                     context.CancelFunc
	agentLoading, agentChecked bool
	agentCount                 int
	agentError                 error
	flashID                    string
	flashAt                    time.Time
}

type credentialDraft struct {
	modal                                           uikit.ModalController
	kind, name, keyType, comment, passphrase, keyID string
	data                                            []byte
	remember                                        bool
	errorText                                       locales.Text
}

type credentialResult struct {
	key        *managedKey
	draft      *credentialDraft
	deletedID  string
	clearedIDs []string
	changes    *store.VaultChanges
	publicKey  string
	notice     locales.Text
	err        error
}

func (a *app) openCredentialSettings() { a.openSettingsCategory(5) }

func (a *app) cancelCredentialWork() {
	if a.credentials.cancel != nil {
		a.credentials.cancel()
		a.credentials.cancel = nil
	}
	a.credentials.serial++
	a.credentials.busy = false
}

// Crypto and vault secret operations run off the UI thread; catalog mutations
// and atomic SQLite persistence serialize through core.Catalog() and
// core.SaveCatalogWithWorkspace with checkpoint rollback on failure.
func (a *app) credentialWork(work func(context.Context) credentialResult) {
	if a.credentials.busy || !a.businessReady() {
		return
	}
	a.cancelCredentialWork()
	ctx, cancel := context.WithCancel(a.appCtx())
	a.credentials.cancel = cancel
	serial := a.credentials.serial
	a.credentials.busy = true
	a.credentials.notice = locales.Text{}
	a.publishWorkspaceSnapshot()
	a.sshWorkers.Go(func() {
		result := work(ctx)
		var stage func()
		stage = func() {
			if ctx.Err() != nil || a.credentials.serial != serial {
				if result.draft != nil {
					clear(result.draft.data)
				}
				return
			}
			if a.catalogSaving {
				a.catalogReady = append(a.catalogReady, stage)
				return
			}
			cp := a.catalogSvc().Checkpoint()
			mutated := false
			if result.err == nil {
				if result.key != nil {
					if _, err := a.catalogSvc().UpsertKey(storeKeyFromManaged(*result.key)); err != nil {
						result.err = err
					} else {
						mutated = true
					}
				}
				if result.err == nil && result.deletedID != "" {
					if _, err := a.catalogSvc().DeleteKey(result.deletedID); err != nil {
						result.err = err
					} else {
						mutated = true
					}
				}
				if result.err == nil && len(result.clearedIDs) > 0 {
					clearedIDs, changes, err := a.catalogSvc().ClearStoredPasswords(result.clearedIDs)
					if err != nil {
						result.err = err
					} else {
						result.clearedIDs = clearedIDs
						result.changes = changes
						mutated = true
					}
				}
			}
			if mutated {
				a.syncCatalogView()
			}
			finish := func(err error) {
				if err != nil {
					if mutated {
						a.catalogSvc().Restore(cp)
						a.syncCatalogView()
					}
					result.err = err
				} else if len(result.clearedIDs) > 0 {
					a.clearRuntimePasswordFlags(result.clearedIDs)
				}
				cancel()
				a.credentials.cancel = nil
				a.credentials.busy = false
				if result.err != nil {
					a.credentials.notice = locales.ErrorText(result.err)
					if a.credentials.draft != nil {
						a.credentials.draft.errorText = locales.ErrorText(result.err)
					}
				} else if result.draft != nil {
					a.credentials.draft = result.draft
				} else {
					if result.key != nil {
						a.credentials.flashID = result.key.ID
						a.credentials.flashAt = time.Time{}
						a.dismissCredentialDraft()
					}
					if result.deletedID != "" || len(result.clearedIDs) > 0 {
						a.dismissCredentialDraft()
					}
					if result.publicKey != "" {
						mygo.Clipboard.WriteText(result.publicKey)
						a.credentials.notice = locales.Key("messagePublicKeyCopied")
					}
					if !result.notice.Empty() {
						a.credentials.notice = result.notice
					}
				}
				if a.window != nil {
					a.window.Invalidate()
				}
			}
			if result.err == nil && result.changes != nil {
				a.saveCatalogSecretsAsync(result.changes, finish)
			} else {
				finish(result.err)
			}
		}
		mygo.RunOnMain(stage)
	})
}

func (a *app) clearRuntimePasswordFlags(ids []string) {
	changed := map[string]bool{}
	for _, id := range ids {
		changed[id] = true
	}
	updated := time.Now().UTC()
	clearFlag := func(config *sessionConfig) {
		if changed[config.ID] {
			config.PasswordSaved, config.PasswordRevision, config.UpdatedAt = false, "", updated
		}
	}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			clearFlag(&session.config)
			clearFlag(&session.endpoint.session)
		}
	}
	if a.core != nil {
		for profileID := range changed {
			a.core.Conn().ClearCachedPassword(profileID)
		}
	}
	files := map[*fileSession]bool{}
	for _, session := range a.fileSessions {
		files[session] = true
	}
	for i := range a.closedTabs {
		closed := &a.closedTabs[i]
		if closed.section == sectionFiles && closed.file != nil {
			files[closed.file] = true
		} else {
			clearFlag(&closed.endpoint.session)
		}
	}
	for session := range files {
		clearFlag(&session.config)
		clearFlag(&session.endpoint.session)
	}
}

func (a *app) dismissCredentialDraft() {
	if a.credentials.draft != nil {
		clear(a.credentials.draft.data)
		a.credentials.draft.passphrase = ""
		a.credentials.draft.modal.Close()
	}
}

func (a *app) choosePrivateKey() {
	if a.credentials.busy {
		return
	}
	parent := a.window
	a.credentialWork(func(ctx context.Context) credentialResult {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: locales.T("messageImportSshPrivateKey"), ShowHiddenFiles: true})
		if err != nil {
			return credentialResult{err: locales.Errf("messageChoosePrivateKey", err)}
		}
		if len(paths) == 0 || ctx.Err() != nil {
			return credentialResult{}
		}
		data, err := os.ReadFile(paths[0])
		if err != nil {
			return credentialResult{err: locales.Errf("messageReadPrivateKey", err)}
		}
		defer clear(data)
		// Parse without mutating catalog yet so catalogSaving serialization stays intact.
		res, err := a.prepareImportedKey(ctx, filepath.Base(paths[0]), data, "", "", false)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return credentialResult{draft: &credentialDraft{kind: "import", name: filepath.Base(paths[0]), data: slices.Clone(data), remember: true}}
		}
		if err != nil {
			return credentialResult{err: err}
		}
		return res
	})
}

func (a *app) prepareImportedKey(ctx context.Context, name string, data []byte, comment, passphrase string, remember bool) (credentialResult, error) {
	// Use a scratch Service sharing the same vault so key crypto and vault
	// encryption run off-thread without mutating live catalog until stage().
	scratch := svccatalog.New(svccatalog.Options{Vault: a.coreVault()})
	res, err := scratch.ImportPrivateKey(ctx, svccatalog.ImportKeyRequest{
		Name:               name,
		Data:               data,
		Comment:            comment,
		Passphrase:         passphrase,
		RememberPassphrase: remember,
	})
	if err != nil {
		return credentialResult{}, err
	}
	key := managedKeyFromStore(res.Key)
	return credentialResult{
		key:     &key,
		changes: res.VaultChanges,
		notice:  locales.Key("messageKeySavedYouCanSelectItInTheSessionAuthenticationOptions"),
	}, nil
}

func (a *app) beginKeyGeneration() {
	if a.credentials.busy {
		return
	}
	current, err := user.Current()
	if err != nil {
		a.credentials.notice = locales.Concat(locales.Key("messageReadCurrentUsername"), locales.ErrorText(err))
		return
	}
	hostname, err := os.Hostname()
	if err != nil {
		a.credentials.notice = locales.Concat(locales.Key("messageReadLocalHostname"), locales.ErrorText(err))
		return
	}
	a.credentials.draft = &credentialDraft{kind: "generate", keyType: "Ed25519", comment: current.Username + "@" + hostname, remember: true}
}

func (a *app) submitCredentialDraft() {
	d := a.credentials.draft
	if d == nil || a.credentials.busy {
		return
	}
	name := strings.TrimSpace(d.name)
	if name == "" {
		d.errorText = locales.Key("messageEnterAKeyName")
		return
	}
	snapshot := *d
	snapshot.name = name
	snapshot.data = slices.Clone(d.data)
	a.credentialWork(func(ctx context.Context) credentialResult {
		defer clear(snapshot.data)
		switch snapshot.kind {
		case "import":
			res, err := a.prepareImportedKey(ctx, snapshot.name, snapshot.data, snapshot.comment, snapshot.passphrase, snapshot.remember)
			if err != nil {
				return credentialResult{err: err}
			}
			return res
		case "generate":
			scratch := svccatalog.New(svccatalog.Options{Vault: a.coreVault()})
			res, err := scratch.GenerateKey(ctx, svccatalog.GenerateKeyRequest{
				Name:               snapshot.name,
				KeyType:            snapshot.keyType,
				Comment:            snapshot.comment,
				Passphrase:         snapshot.passphrase,
				RememberPassphrase: snapshot.remember,
			})
			if err != nil {
				return credentialResult{err: err}
			}
			key := managedKeyFromStore(res.Key)
			return credentialResult{
				key:     &key,
				changes: res.VaultChanges,
				notice:  locales.Key("messageKeySavedYouCanSelectItInTheSessionAuthenticationOptions"),
			}
		default:
			return credentialResult{err: locales.Err("messageUnknownKeyOperation")}
		}
	})
}

func (a *app) keyUseCount(id string) int {
	references := map[string]bool{}
	if a.core != nil && a.core.Conn().RefCount(svcconn.RefFilter{KeyID: id}) > 0 {
		references["conn/"+id] = true
	}
	add := func(config sessionConfig) {
		if config.KeyID == id {
			references[config.ID] = true
		}
		if config.GatewayRoute != nil {
			for _, hop := range *config.GatewayRoute {
				if hop.SSH != nil && hop.SSH.KeyID == id {
					references[hop.SSH.ID] = true
				}
			}
		}
	}
	for _, h := range a.hosts {
		add(h.session)
	}
	groups := map[*sshConnectionGroup]bool{}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			add(session.endpoint.session)
			add(session.config)
			if session.connection != nil {
				groups[session.connection] = true
			}
		}
	}
	fileSessions := map[*fileSession]bool{}
	for _, session := range a.fileSessions {
		fileSessions[session] = true
	}
	for _, closed := range a.closedTabs {
		if closed.section == sectionFiles {
			fileSessions[closed.file] = true
			continue
		}
		add(closed.endpoint.session)
		if closed.connection != nil {
			groups[closed.connection] = true
		}
	}
	for session := range fileSessions {
		add(session.endpoint.session)
		add(session.config)
		if session.connection != nil {
			groups[session.connection] = true
		}
	}
	for group := range groups {
		add(group.endpoint.session)
	}
	if a.core != nil {
		for _, task := range a.core.Transfer().Snapshot().Tasks {
			add(task.Session.Endpoint.Config)
		}
	}
	return len(references)
}

func (a *app) copyManagedPublicKey(key managedKey) {
	a.credentialWork(func(ctx context.Context) credentialResult {
		if ctx.Err() != nil {
			return credentialResult{err: ctx.Err()}
		}
		return credentialResult{publicKey: string(key.PublicKey)}
	})
}

func agentState() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return svccatalog.ProbeSSHAgent(ctx)
}

func (a *app) refreshCredentialAgent() {
	if a.credentials.agentLoading {
		return
	}
	a.credentials.agentLoading = true
	a.sshWorkers.Go(func() {
		count, err := agentState()
		mygo.RunOnMain(func() {
			a.credentials.agentLoading = false
			a.credentials.agentChecked = true
			a.credentials.agentCount, a.credentials.agentError = count, err
			if a.window != nil {
				a.window.Invalidate()
			}
		})
	})
}
