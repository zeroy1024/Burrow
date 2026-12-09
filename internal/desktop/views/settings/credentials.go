package settingsview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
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
	key        *store.Key
	draft      *credentialDraft
	deletedID  string
	clearedIDs []string
	changes    *store.VaultChanges
	publicKey  string
	notice     locales.Text
	err        error
}

type credentialFormValues struct {
	name, comment, keyType string
	remember               bool
}

// CredentialNotice returns the current Credentials section status/error notice.
func (v *View) CredentialNotice() locales.Text {
	if v == nil {
		return locales.Text{}
	}
	return v.credentials.notice
}

// CancelCredentialWork aborts any in-flight credential crypto or I/O task.
func (v *View) CancelCredentialWork() {
	v.cancelCredentialWork()
}

func (v *View) cancelCredentialWork() {
	if v.credentials.cancel != nil {
		v.credentials.cancel()
		v.credentials.cancel = nil
	}
	v.credentials.serial++
	v.credentials.busy = false
}

func (v *View) coreVault() *vault.Manager {
	if v.deps.App != nil {
		return v.deps.App.Vault()
	}
	return nil
}

// KeyUseCount counts all static catalog hosts, gateway route hops, live
// connections, active transfer tasks, and optional shell session references
// using managed key id.
func (v *View) KeyUseCount(id string) int {
	v.syncFromCatalog()
	references := map[string]bool{}
	if v.deps.App != nil && v.deps.App.Conn().Snapshot().ActiveKeyUses[id] > 0 {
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
	for _, h := range v.hosts {
		addConfig(h.Endpoint.Config)
	}
	if v.deps.App != nil {
		for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
			addConfig(task.Session.Endpoint.Config)
		}
	}
	if v.deps.ExtraKeyUseRefs != nil {
		for _, ref := range v.deps.ExtraKeyUseRefs(id) {
			references[ref] = true
		}
	}
	if len(references) == 0 && v.deps.App != nil && v.deps.App.Conn().RefCount(svcconn.RefFilter{KeyID: id}) > 0 {
		references["conn/"+id] = true
	}
	count := len(references)
	if v.deps.ExtraKeyUseCount != nil {
		count += v.deps.ExtraKeyUseCount(id)
	}
	return count
}

// BeginKeyImport opens the native file picker to import an SSH private key.
func (v *View) BeginKeyImport() {
	v.choosePrivateKey()
}

// BeginKeyGeneration opens the Generate SSH Key modal prefilled with the
// current OS user@hostname comment.
func (v *View) BeginKeyGeneration() {
	v.beginKeyGeneration()
}

// OpenClearPasswordsDialog opens the confirmation modal to clear all saved
// session passwords.
func (v *View) OpenClearPasswordsDialog() {
	if v.credentials.busy {
		return
	}
	v.credentials.draft = &credentialDraft{kind: "clear-passwords"}
	v.invalidate()
}

// OpenRenameKeyDialog opens the rename modal for managed key id.
func (v *View) OpenRenameKeyDialog(id string) {
	if v.credentials.busy {
		return
	}
	key, ok := v.catalogSvc().KeyByID(id)
	if !ok {
		return
	}
	v.credentials.draft = &credentialDraft{kind: "rename", keyID: key.ID, name: key.Name}
	v.invalidate()
}

// OpenDeleteKeyDialog opens the delete confirmation modal for managed key id.
func (v *View) OpenDeleteKeyDialog(id string) {
	if v.credentials.busy {
		return
	}
	key, ok := v.catalogSvc().KeyByID(id)
	if !ok {
		return
	}
	v.credentials.draft = &credentialDraft{kind: "delete", keyID: key.ID, name: key.Name}
	v.invalidate()
}

// RefreshSSHAgent probes the local ssh-agent off the UI thread.
func (v *View) RefreshSSHAgent() {
	v.refreshCredentialAgent()
}

// Crypto and vault secret operations run off the UI thread; catalog mutations
// and atomic SQLite persistence serialize through catalog.Service and
// App.SaveCatalogWithWorkspace with checkpoint rollback on failure.
func (v *View) credentialWork(work func(context.Context) credentialResult) {
	if v.credentials.busy || !v.businessReady() {
		return
	}
	v.cancelCredentialWork()
	ctx, cancel := context.WithCancel(v.appCtx())
	v.credentials.cancel = cancel
	serial := v.credentials.serial
	v.credentials.busy = true
	v.credentials.notice = locales.Text{}
	v.invalidate()

	v.workers.Go(func() {
		result := work(ctx)
		v.runOnUI(func() {
			if ctx.Err() != nil || v.credentials.serial != serial {
				if result.draft != nil {
					clear(result.draft.data)
				}
				return
			}
			cp := v.catalogSvc().Checkpoint()
			mutated := false
			if result.err == nil {
				if result.key != nil {
					if _, err := v.catalogSvc().UpsertKey(*result.key); err != nil {
						result.err = err
					} else {
						mutated = true
					}
				}
				if result.err == nil && result.deletedID != "" {
					if _, err := v.catalogSvc().DeleteKey(result.deletedID); err != nil {
						result.err = err
					} else {
						mutated = true
					}
				}
				if result.err == nil && len(result.clearedIDs) > 0 {
					clearedIDs, changes, err := v.catalogSvc().ClearStoredPasswords(result.clearedIDs)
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
				v.syncFromCatalog()
			}
			finish := func(err error) {
				if err != nil {
					if mutated {
						v.catalogSvc().Restore(cp)
						v.syncFromCatalog()
					}
					result.err = err
				} else if len(result.clearedIDs) > 0 {
					v.clearRuntimePasswordFlags(result.clearedIDs)
				}
				cancel()
				v.credentials.cancel = nil
				v.credentials.busy = false
				if result.err != nil {
					v.credentials.notice = locales.ErrorText(result.err)
					if v.credentials.draft != nil {
						v.credentials.draft.errorText = locales.ErrorText(result.err)
					}
				} else if result.draft != nil {
					v.credentials.draft = result.draft
				} else {
					if result.key != nil {
						v.credentials.flashID = result.key.ID
						v.credentials.flashAt = time.Time{}
						v.dismissCredentialDraft()
					}
					if result.deletedID != "" || len(result.clearedIDs) > 0 {
						v.dismissCredentialDraft()
					}
					if result.publicKey != "" {
						if copyErr := v.copyText(result.publicKey); copyErr != nil {
							v.credentials.notice = locales.ErrorText(copyErr)
						} else {
							v.credentials.notice = locales.Key("messagePublicKeyCopied")
						}
					}
					if !result.notice.Empty() {
						v.credentials.notice = result.notice
					}
				}
				v.invalidate()
			}
			if result.err == nil && result.changes != nil {
				v.saveCatalogAsync(result.changes, finish)
			} else {
				finish(result.err)
			}
		})
	})
}

func (v *View) clearRuntimePasswordFlags(ids []string) {
	if v.deps.App != nil {
		for _, id := range ids {
			v.deps.App.Conn().ClearCachedPassword(id)
		}
	}
	if v.deps.OnPasswordsCleared != nil {
		v.deps.OnPasswordsCleared(slices.Clone(ids))
	}
}

func (v *View) dismissCredentialDraft() {
	if v.credentials.draft != nil {
		clear(v.credentials.draft.data)
		v.credentials.draft.passphrase = ""
		v.credentials.draft.modal.Close()
	}
}

func (v *View) choosePrivateKey() {
	if v.credentials.busy || !v.businessReady() || v.deps.Dialogs == nil {
		return
	}
	v.credentials.busy = true
	v.credentials.notice = locales.Text{}
	v.invalidate()
	v.deps.Dialogs.OpenFileAsync(v.appCtx(), desktophost.OpenFileOptions{
		Title:           locales.T("messageImportSshPrivateKey"),
		ShowHiddenFiles: true,
	}, func(path string, err error) {
		v.credentials.busy = false
		if err != nil {
			v.credentials.notice = locales.ErrorText(locales.Errf("messageChoosePrivateKey", err))
			v.invalidate()
			return
		}
		if path == "" {
			v.invalidate()
			return
		}
		v.importPrivateKeyPath(path)
	})
}

func (v *View) importPrivateKeyPath(path string) {
	v.credentialWork(func(ctx context.Context) credentialResult {
		data, err := svccatalog.ReadPrivateKeyFile(path)
		if err != nil {
			return credentialResult{err: locales.Errf("messageReadPrivateKey", err)}
		}
		defer clear(data)
		res, err := v.prepareImportedKey(ctx, filepath.Base(path), data, "", "", false)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return credentialResult{draft: &credentialDraft{
				kind:     "import",
				name:     filepath.Base(path),
				data:     slices.Clone(data),
				remember: true,
			}}
		}
		if err != nil {
			return credentialResult{err: err}
		}
		return res
	})
}

func (v *View) prepareImportedKey(ctx context.Context, name string, data []byte, comment, passphrase string, remember bool) (credentialResult, error) {
	// Use a scratch Service sharing the same vault so key crypto and vault
	// encryption run off-thread without mutating live catalog until commit.
	scratch := svccatalog.New(svccatalog.Options{Vault: v.coreVault()})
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
	key := res.Key
	return credentialResult{
		key:     &key,
		changes: res.VaultChanges,
		notice:  locales.Key("messageKeySavedYouCanSelectItInTheSessionAuthenticationOptions"),
	}, nil
}

func (v *View) beginKeyGeneration() {
	if v.credentials.busy {
		return
	}
	current, err := user.Current()
	if err != nil {
		v.credentials.notice = locales.Concat(locales.Key("messageReadCurrentUsername"), locales.ErrorText(err))
		return
	}
	hostname, err := os.Hostname()
	if err != nil {
		v.credentials.notice = locales.Concat(locales.Key("messageReadLocalHostname"), locales.ErrorText(err))
		return
	}
	v.credentials.draft = &credentialDraft{
		kind:     "generate",
		keyType:  "Ed25519",
		comment:  current.Username + "@" + hostname,
		remember: true,
	}
	v.invalidate()
}

func (v *View) submitCredentialDraft() {
	d := v.credentials.draft
	if d == nil || v.credentials.busy {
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
	v.credentialWork(func(ctx context.Context) credentialResult {
		defer clear(snapshot.data)
		switch snapshot.kind {
		case "import":
			res, err := v.prepareImportedKey(ctx, snapshot.name, snapshot.data, snapshot.comment, snapshot.passphrase, snapshot.remember)
			if err != nil {
				return credentialResult{err: err}
			}
			return res
		case "generate":
			scratch := svccatalog.New(svccatalog.Options{Vault: v.coreVault()})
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
			key := res.Key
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

func (v *View) renameManagedKey(d *credentialDraft) {
	if v.credentials.busy || !v.businessReady() {
		return
	}
	name := strings.TrimSpace(d.name)
	if name == "" {
		d.errorText = locales.Key("messageEnterAKeyName")
		return
	}
	key, ok := v.catalogSvc().KeyByID(d.keyID)
	if !ok {
		d.errorText = locales.Key("messageTheKeyNoLongerExists")
		return
	}
	cp := v.catalogSvc().Checkpoint()
	key.Name = name
	if _, err := v.catalogSvc().UpsertKey(key); err != nil {
		d.errorText = locales.ErrorText(err)
		return
	}
	v.syncFromCatalog()
	v.credentials.busy = true
	v.saveCatalogAsync(nil, func(err error) {
		v.credentials.busy = false
		if err != nil {
			v.catalogSvc().Restore(cp)
			v.syncFromCatalog()
			d.errorText = locales.ErrorText(err)
			v.invalidate()
			return
		}
		v.dismissCredentialDraft()
		v.invalidate()
	})
}

func (v *View) deleteManagedKey(d *credentialDraft) {
	if v.KeyUseCount(d.keyID) > 0 {
		d.errorText = locales.Key("messageThisKeyIsUsedByASessionAndCannotBeDeleted")
		return
	}
	key, ok := v.catalogSvc().KeyByID(d.keyID)
	if !ok {
		d.errorText = locales.Key("messageTheKeyNoLongerExists")
		return
	}
	v.credentialWork(func(ctx context.Context) credentialResult {
		if err := ctx.Err(); err != nil {
			return credentialResult{err: err}
		}
		changes, err := v.catalogSvc().PrepareDeleteKeySecrets(key.ID)
		return credentialResult{
			deletedID: key.ID,
			changes:   changes,
			notice:    locales.Key("messageManagedPrivateKeyDeleted"),
			err:       err,
		}
	})
}

func (v *View) clearCredentialPasswords() {
	v.syncFromCatalog()
	var ids []string
	for _, h := range v.hosts {
		if h.Endpoint.PasswordSaved {
			ids = append(ids, h.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	v.credentialWork(func(ctx context.Context) credentialResult {
		if err := ctx.Err(); err != nil {
			return credentialResult{err: err}
		}
		return credentialResult{
			clearedIDs: ids,
			notice:     locales.Key("messageAllSavedSessionPasswordsCleared"),
		}
	})
}

func (v *View) copyManagedPublicKey(key store.Key) {
	v.credentialWork(func(ctx context.Context) credentialResult {
		if ctx.Err() != nil {
			return credentialResult{err: ctx.Err()}
		}
		return credentialResult{publicKey: string(key.PublicKey)}
	})
}

func (v *View) exportPrivateKey(key store.Key) {
	if v.credentials.busy || !v.businessReady() || v.deps.Dialogs == nil {
		return
	}
	v.credentials.busy = true
	v.credentials.notice = locales.Text{}
	v.invalidate()
	v.deps.Dialogs.SaveFileAsync(v.appCtx(), desktophost.SaveFileOptions{
		Title:       locales.T("messageExportPrivateKey"),
		DefaultPath: key.Name,
		Message:     locales.T("messageTheExportedFileContainsAPrivateKeyKeepItSafe"),
	}, func(path string, err error) {
		v.credentials.busy = false
		if err != nil {
			v.credentials.notice = locales.ErrorText(err)
			v.invalidate()
			return
		}
		if path == "" {
			v.invalidate()
			return
		}
		v.credentialWork(func(ctx context.Context) credentialResult {
			if err := v.catalogSvc().ExportPrivateKey(ctx, key.ID, path); err != nil {
				return credentialResult{err: err}
			}
			return credentialResult{notice: locales.Key("messagePrivateKeyExported")}
		})
	})
}

func probeAgentState(parent context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	return svccatalog.ProbeSSHAgent(ctx)
}

func (v *View) refreshCredentialAgent() {
	if v.credentials.agentLoading {
		return
	}
	v.credentials.agentLoading = true
	v.invalidate()
	ctx := v.appCtx()
	v.workers.Go(func() {
		count, err := probeAgentState(ctx)
		if ctx.Err() != nil {
			return
		}
		v.runOnUI(func() {
			v.credentials.agentLoading = false
			v.credentials.agentChecked = true
			v.credentials.agentCount, v.credentials.agentError = count, err
			v.invalidate()
		})
	})
}

var (
	privateKeysSearchKeywords = sync.OnceValue(func() string {
		return bilingualKeywords("messagePrivateKeys", "messageImport2", "messageGenerate2")
	})
	sshAgentSearchKeywords = sync.OnceValue(func() string {
		return bilingualKeywords("messageRefresh", "messageSshAgentNotChecked", "messageSshAgentNotDetected") + " ssh-agent add refresh"
	})
	savedPasswordsSearchKeywords = sync.OnceValue(func() string {
		return bilingualKeywords("messageSavedPasswords", "messageClearAll2", "messagePasswordsAndKeyPassphrasesAreEncryptedOnThisDevice")
	})
)

func (v *View) keySettings(c *ui.Context) {
	t := v.palette()
	v.applicationSecuritySettings(c)
	v.credentialGroup(c, locales.T("messagePrivateKeys"), func() {
		uikit.Button(c, locales.T("messageImport2"), uikit.ButtonProps{Disabled: v.credentials.busy}).OnClick(v.choosePrivateKey)
		uikit.Button(c, locales.T("messageGenerate2"), uikit.ButtonProps{Disabled: v.credentials.busy}).OnClick(v.beginKeyGeneration)
	}, func() {
		if len(v.keys) == 0 {
			uikit.Text(
				c,
				locales.T("messageNoPrivateKeysYetImportAKeyToUseItWithSshOr"),
				uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary},
			).Padding(9, 14)
		}
		for _, key := range v.keys {
			key := key
			query := strings.ToLower(strings.TrimSpace(v.query))
			if query != "" && !strings.Contains(
				strings.ToLower(
					locales.T("messagePrivateKeys")+" "+locales.T("messageKeysCredentials")+" "+key.Name+" "+key.Kind+" "+key.Fingerprint+" ",
				),
				query,
			) {
				continue
			}
			row := uikit.SettingsRow(c, uikit.SettingsRowProps{Key: key.ID, Gap: 12})
			if v.credentials.flashID == key.ID {
				if v.credentials.flashAt.IsZero() {
					v.credentials.flashAt = c.Now()
				}
				started := v.credentials.flashAt
				row.Draw(func(p *ui.Painter, rect ui.Rect) {
					elapsed := p.Now().Sub(started)
					if elapsed >= t.Motion.Duration.Flash {
						return
					}
					alpha := 1 - float32(elapsed)/float32(t.Motion.Duration.Flash)
					ink := theme.WithAlpha(t.Color.Accent.Default, float64(alpha)*float64(t.Color.Accent.Tint10.A)/255)
					p.Fill(rect, uikit.Color(ink), 0)
					p.AnimationFrameRate(60)
				})
			}
			row.Children(func() {
				uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
					uikit.Icon(c, uikit.IconKey, uikit.IconProps{Tone: uikit.ToneMuted})
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					uikit.Text(c, key.Name, uikit.TextProps{Style: uikit.TextBodyStrong})
					ui.Row(c).Gap(8).Children(func() {
						uikit.Text(
							c,
							fmt.Sprintf(locales.T("messageBits"), key.Kind, key.Bits),
							uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary},
						)
						fingerprint := uikit.Button(c, key.Fingerprint, uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeXs}).
							Label(locales.T("messageCopyPrivateKeyFingerprint")).Padding(0).Height(t.Font.LineHeight.Sub).
							Font(t.Font.Family.Mono).FontSize(t.Font.Size.Footnote).TextColor(uikit.Color(t.Color.Text.Secondary)).
							OnClick(func() { _ = v.copyText(key.Fingerprint) })
						uikit.Tip(c, fingerprint, locales.T("messageCopyFingerprint"))
					})
					uikit.Text(c, locales.T("messageEncryptedInBurrow"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
					uikit.Text(c, locales.Named("keysUsageCount", "count", v.KeyUseCount(key.ID)), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
				})
				uikit.MenuOn(
					c,
					uikit.IconButton(c, uikit.IconSVG(uikit.IconMore), uikit.IconButtonProps{
						Label: locales.T("messageKeyActions"), Disabled: v.credentials.busy,
					}),
					v.managedKeyMenu(key),
					v.motion(c),
				)
			})
		}
	})
	v.credentialGroup(c, "ssh-agent", nil, func() {
		uikit.SettingsRow(c, uikit.SettingsRowProps{Gap: 12}).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				label, tone := locales.T("messageSshAgentNotChecked"), uikit.ToneSecondary
				if v.credentials.agentLoading {
					label = locales.T("messageCheckingSshAgent")
				} else if v.credentials.agentChecked {
					if v.credentials.agentError != nil {
						label = locales.T("messageSshAgentNotDetected")
					} else {
						label = locales.Named("keysAgentConnectedCount", "count", v.credentials.agentCount)
						tone = uikit.ToneSuccess
					}
				}
				uikit.Text(c, label, uikit.TextProps{Style: uikit.TextBody, Tone: tone})
				if socket := os.Getenv("SSH_AUTH_SOCK"); socket != "" {
					uikit.MiddleLabel(c, socket, uikit.MiddleLabelProps{
						Font:  ui.Font{Family: t.Font.Family.Mono, Size: t.Font.Size.Footnote, Weight: t.Font.Weight.Regular},
						Color: uikit.Color(t.Color.Text.Secondary), Path: true, Prefix: "SSH_AUTH_SOCK=",
					}).FillWidth()
				}
				if v.credentials.agentError != nil {
					uikit.Text(c, v.credentials.agentError.Error(), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
				}
			})
			uikit.Button(c, locales.T("messageRefresh"), uikit.ButtonProps{Disabled: v.credentials.agentLoading}).
				OnClick(v.refreshCredentialAgent)
		})
		uikit.Button(c, locales.T("messageAboutSshAgent"), uikit.ButtonProps{}).OnClick(func() {
			v.openExternal("https://www.openssh.com/manual.html", func(err error) {
				v.credentials.notice = locales.ErrorText(err)
			})
		})
	})
	count := 0
	for _, h := range v.hosts {
		if h.Endpoint.PasswordSaved {
			count++
		}
	}
	v.credentialGroup(c, locales.T("messageSavedPasswords"), nil, func() {
		v.credentialRow(c, locales.Named("keysSavedPasswordCount", "count", count), locales.T("messagePasswordsAndKeyPassphrasesAreEncryptedOnThisDevice"), func() {
			uikit.Button(
				c,
				locales.T("messageClearAll2"),
				uikit.ButtonProps{Variant: uikit.ButtonDangerPlain, Disabled: count == 0 || v.credentials.busy},
			).OnClick(func() { v.OpenClearPasswordsDialog() })
		})
	})
	if v.credentials.busy {
		uikit.Text(c, locales.T("messageProcessingKey"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
	}
	if !v.credentials.notice.Empty() {
		uikit.Text(c, v.credentials.notice.String(), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
	}
}

func (v *View) credentialGroup(c *ui.Context, title string, actions, content func()) {
	if strings.TrimSpace(v.query) != "" {
		description := ""
		switch title {
		case locales.T("messagePrivateKeys"):
			description = privateKeysSearchKeywords()
			for _, key := range v.keys {
				description += " " + key.Name + " " + key.Kind + " " + key.Fingerprint
			}
		case "ssh-agent":
			description = sshAgentSearchKeywords()
		case locales.T("messageSavedPasswords"):
			description = savedPasswordsSearchKeywords()
		}
		if !v.SettingMatches(title, description) {
			return
		}
	}
	uikit.SettingsGroup(c, uikit.SettingsGroupProps{Title: title, Actions: actions}, content)
}

func (v *View) credentialRow(c *ui.Context, label, help string, control func()) {
	if !v.SettingMatches(label, help) {
		return
	}
	uikit.SettingsRow(c, uikit.SettingsRowProps{
		Gap: 12, Title: label, Help: help, Control: control,
	})
}

func (v *View) managedKeyMenu(key store.Key) []uikit.MenuEntry {
	used := v.KeyUseCount(key.ID)
	label := locales.T("messageDelete")
	if used > 0 {
		label = locales.Named("keysDeleteUsedCount", "count", used)
	}
	return []uikit.MenuEntry{
		{ID: "rename", Label: locales.T("messageRename2"), Icon: uikit.IconEdit, OnChoose: func() {
			v.credentials.draft = &credentialDraft{kind: "rename", keyID: key.ID, name: key.Name}
		}},
		{ID: "copy-public", Label: locales.T("messageCopyPublicKey"), Icon: uikit.IconCopy, OnChoose: func() { v.copyManagedPublicKey(key) }},
		{ID: "export", Label: locales.T("messageExportPrivateKey2"), Icon: uikit.IconFolder, OnChoose: func() { v.exportPrivateKey(key) }},
		{ID: "before-delete", Separator: true},
		{ID: "delete", Label: label, Icon: uikit.IconTrash, Disabled: used > 0, Danger: true, OnChoose: func() {
			v.credentials.draft = &credentialDraft{kind: "delete", keyID: key.ID, name: key.Name}
		}},
	}
}

func (v *View) credentialDialogs(c *ui.Context) {
	d := v.credentials.draft
	if d == nil {
		return
	}
	t := v.palette()
	title, action := locales.T("messageImportPrivateKey"), locales.T("messageImport")
	switch d.kind {
	case "generate":
		title, action = locales.T("messageGenerateSshKey"), locales.T("messageGenerate")
	case "rename":
		title, action = locales.T("messageRenameKey"), locales.T("commonSave")
	case "delete":
		title, action = locales.T("messageDeleteKey"), locales.T("commonDelete")
	case "clear-passwords":
		title, action = locales.T("messageClearSavedPasswords"), locales.T("messageClearAll")
	}
	open := true
	props := uikit.ModalProps{
		Width:      t.Size.CredentialModal,
		Title:      title,
		Disabled:   v.credentials.busy,
		Controller: &d.modal,
		CloseLabel: locales.T("messageCloseKeyWindow"),
		Motion:     v.motion(c),
	}
	props.Header = func(parts uikit.ModalParts) {
		parts.Panel.Padding(18, 24, 16).Gap(14)
		uikit.ModalHeader(c, props)
	}
	submit := func() {
		switch d.kind {
		case "rename":
			v.renameManagedKey(d)
		case "delete":
			v.deleteManagedKey(d)
		case "clear-passwords":
			v.clearCredentialPasswords()
		default:
			v.submitCredentialDraft()
		}
	}
	result := uikit.Modal(c.Key("credential-dialog").Key(d), &open, props, func(parts uikit.ModalParts) {
		current := credentialFormValues{name: d.name, comment: d.comment, keyType: d.keyType, remember: d.remember}
		initial := ui.Local(parts.Panel, "uikit.credentials.initial", func() credentialFormValues { return current })
		parts.SetDirty(current != *initial || d.passphrase != "")
		switch d.kind {
		case "delete":
			uikit.Text(c, fmt.Sprintf(locales.T("messageDeleteTheManagedPrivateKeyThisCannotBeUndone"), d.name), uikit.TextProps{})
		case "clear-passwords":
			uikit.Text(c, locales.T("messageClearAllSavedSessionPasswordsYouWillNeedToEnterThemAgainWhen"), uikit.TextProps{})
		default:
			credentialField(c, locales.T("commonName"), func() ui.Element {
				return uikit.Input(c, &d.name, uikit.InputProps{}).Label(locales.T("messageKeyName")).AutoFocus().FillWidth()
			})
			if d.kind == "generate" {
				credentialField(c, locales.T("messageType"), func() ui.Element {
					return uikit.Select(
						c.Key(v.credentials.busy),
						&d.keyType,
						uikit.StringOptions([]string{"Ed25519", "RSA 4096"}),
						uikit.SelectProps{Motion: v.motion(c), Label: locales.T("messageKeyType"), Disabled: v.credentials.busy},
					).Label(locales.T("messageKeyType"))
				})
				credentialField(c, locales.T("messageComment"), func() ui.Element {
					return uikit.Input(c, &d.comment, uikit.InputProps{}).Label(locales.T("messageKeyComment")).FillWidth()
				})
			}
			if d.kind == "generate" || d.kind == "import" {
				credentialField(c, locales.T("messagePassphrase"), func() ui.Element {
					return uikit.PasswordInput(
						c,
						&d.passphrase,
						uikit.InputProps{Label: locales.T("messagePrivateKeyPassphrase"), Mono: true},
					).Input.FillWidth()
				})
				uikit.Checkbox(
					c, &d.remember, locales.T("messageSaveTheKeyPassphraseWithEncryption"),
					uikit.CheckProps{Motion: v.motion(c)},
				)
			}
		}
		if !d.errorText.Empty() {
			uikit.Banner(c, d.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		if v.credentials.busy {
			uikit.Text(c, locales.T("messageProcessing"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		}
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: v.credentials.busy}).
				OnClick(parts.RequestDismiss)
			variant := uikit.ButtonPrimary
			if d.kind == "delete" || d.kind == "clear-passwords" {
				variant = uikit.ButtonDanger
			}
			uikit.Button(c, action, uikit.ButtonProps{Variant: variant, Disabled: v.credentials.busy}).
				OnClick(submit)
		})
	})
	if result.Submit && !v.credentials.busy {
		submit()
	}
	if result.Dismissed && !v.credentials.busy {
		clear(d.data)
		d.passphrase = ""
		v.credentials.draft = nil
	}
}

func credentialField(c *ui.Context, label string, control func() ui.Element) {
	uikit.FormRow(c, label, uikit.FormRowProps{Inline: true}, control)
}
