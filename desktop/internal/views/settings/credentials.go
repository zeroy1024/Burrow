package settingsview

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type credentialState struct {
	draft                      *credentialDraft
	busy                       bool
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
	pending                                         app.PendingKeyImport
	remember                                        bool
	errorText                                       locales.Text
}

type credentialResult struct {
	key   *app.ManagedKey
	draft *credentialDraft

	clearedIDs []string
	closeDraft bool
	publicKey  string
	notice     locales.Text
	err        error
}

type credentialFormValues struct {
	name, comment, keyType string
	remember               bool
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

func (v *View) keyReferences(id string) app.KeyReferences {
	var refs app.KeyReferences
	if v.deps.ExtraKeyUseRefs != nil {
		refs.Profiles = v.deps.ExtraKeyUseRefs(id)
	}
	if v.deps.ExtraKeyUseCount != nil {
		refs.Other = v.deps.ExtraKeyUseCount(id)
	}
	return refs
}
func (v *View) KeyUseCount(id string) int {
	return v.deps.App.KeyUseCount(id, v.keyReferences(id))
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
	key, ok := v.deps.App.Key(id)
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
	key, ok := v.deps.App.Key(id)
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

func (v *View) credentialWork(work func(context.Context) credentialResult) {
	if v.credentials.busy || !v.businessReady() {
		return
	}
	v.cancelCredentialWork()
	ctx, cancel := context.WithCancel(v.appCtx())
	v.credentials.cancel = cancel
	serial := v.credentials.serial
	v.credentials.busy = true
	if v.credentials.draft != nil {
		v.credentials.draft.errorText = locales.Text{}
	}
	v.invalidate()

	v.workers.Go(func() {
		result := work(ctx)
		v.runOnUI(func() {
			if ctx.Err() != nil || v.credentials.serial != serial {
				if result.draft != nil {
					result.draft.pending.Clear()
				}
				return
			}
			v.syncFromCatalog()
			if result.clearedIDs != nil && v.deps.OnPasswordsCleared != nil {
				v.deps.OnPasswordsCleared(result.clearedIDs)
			}
			cancel()
			v.credentials.cancel = nil
			v.credentials.busy = false
			if result.err != nil {
				if v.credentials.draft != nil {
					v.credentials.draft.errorText = locales.ErrorText(result.err)
				} else {
					v.showToast(nil, desktophost.Toast{
						ID:         "credentials-error",
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("messageKeysCredentials"),
						DetailText: locales.ErrorText(result.err),
					})
				}
			} else if result.draft != nil {
				v.credentials.draft = result.draft
			} else {
				if result.key != nil {
					v.credentials.flashID = result.key.ID
					v.credentials.flashAt = time.Time{}
					v.dismissCredentialDraft()
				}
				if result.closeDraft {
					v.dismissCredentialDraft()
				}
				if result.publicKey != "" {
					if copyErr := v.copyText(result.publicKey); copyErr != nil {
						v.showToast(nil, desktophost.Toast{
							ID:         "credentials-error",
							Tone:       uikit.ToneDanger,
							TitleText:  locales.Key("messageKeysCredentials"),
							DetailText: locales.ErrorText(copyErr),
						})
					} else {
						v.showToast(nil, desktophost.Toast{
							ID:        "credentials-public-key-copied",
							Tone:      uikit.ToneSuccess,
							TitleText: locales.Key("messagePublicKeyCopied"),
						})
					}
				}
				if !result.notice.Empty() {
					v.showToast(nil, desktophost.Toast{
						ID:        "credentials-notice",
						Tone:      uikit.ToneSuccess,
						TitleText: result.notice,
					})
				}
			}
			v.invalidate()
		})
	})
}

func (v *View) dismissCredentialDraft() {
	if v.credentials.draft != nil {
		v.credentials.draft.pending.Clear()
		v.credentials.draft.passphrase = ""
		v.credentials.draft.modal.Close()
	}
}

func (v *View) choosePrivateKey() {
	if v.credentials.busy || !v.businessReady() || v.deps.Dialogs == nil {
		return
	}
	v.credentials.busy = true
	v.invalidate()
	v.deps.Dialogs.OpenFileAsync(v.appCtx(), desktophost.OpenFileOptions{
		Title:           locales.T("messageImportSshPrivateKey"),
		ShowHiddenFiles: true,
	}, func(path string, err error) {
		v.credentials.busy = false
		if err != nil {
			v.showToast(nil, desktophost.Toast{
				ID:         "credentials-error",
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageImportSshPrivateKey"),
				DetailText: locales.ErrorText(locales.Errf("messageChoosePrivateKey", err)),
			})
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
		key, pending, err := v.deps.App.ImportKeyFile(ctx, path)
		if pending != nil {
			return credentialResult{draft: &credentialDraft{kind: "import", name: pending.Name, pending: *pending, remember: true}}
		}
		return savedKeyResult(key, err)
	})
}

func savedKeyResult(key app.ManagedKey, err error) credentialResult {
	return credentialResult{key: &key, err: err, notice: locales.Key("messageKeySavedYouCanSelectItInTheSessionAuthenticationOptions")}
}

func (v *View) beginKeyGeneration() {
	if v.credentials.busy {
		return
	}
	comment, problem := desktophost.DefaultKeyComment()
	if !problem.Empty() {
		v.showToast(nil, desktophost.Toast{
			ID:        "credentials-error",
			Tone:      uikit.ToneDanger,
			TitleText: problem,
		})
		return
	}
	v.credentials.draft = &credentialDraft{
		kind:     "generate",
		keyType:  "Ed25519",
		comment:  comment,
		remember: true,
	}
	v.invalidate()
}

func (v *View) submitCredentialDraft() {
	d := v.credentials.draft
	if d == nil || v.credentials.busy {
		return
	}
	input := app.KeyInput{Name: d.name, KeyType: d.keyType, Comment: d.comment, Passphrase: d.passphrase, RememberPassphrase: d.remember}
	pending, kind := d.pending.Clone(), d.kind
	v.credentialWork(func(ctx context.Context) credentialResult {
		defer pending.Clear()
		switch kind {
		case "import":
			return savedKeyResult(v.deps.App.ImportKey(ctx, pending, input))
		case "generate":
			return savedKeyResult(v.deps.App.GenerateKey(ctx, input))
		default:
			return credentialResult{err: locales.Err("messageUnknownKeyOperation")}
		}
	})
}

func (v *View) renameManagedKey(d *credentialDraft) {
	id, name := d.keyID, d.name
	v.credentialWork(func(ctx context.Context) credentialResult {
		return credentialResult{closeDraft: true, err: v.deps.App.RenameKey(ctx, id, name)}
	})
}

func (v *View) deleteManagedKey(d *credentialDraft) {
	id, refs := d.keyID, v.keyReferences(d.keyID)
	v.credentialWork(func(ctx context.Context) credentialResult {
		return credentialResult{closeDraft: true, notice: locales.Key("messageManagedPrivateKeyDeleted"), err: v.deps.App.DeleteKey(ctx, id, refs)}
	})
}

func (v *View) clearCredentialPasswords() {
	v.credentialWork(func(ctx context.Context) credentialResult {
		ids, err := v.deps.App.ClearStoredPasswords(ctx)
		if err == nil && ids == nil {
			ids = []string{}
		}
		return credentialResult{closeDraft: true, clearedIDs: ids, notice: locales.Key("messageAllSavedSessionPasswordsCleared"), err: err}
	})
}

func (v *View) copyManagedPublicKey(key app.ManagedKey) {
	v.credentialWork(func(ctx context.Context) credentialResult {
		if ctx.Err() != nil {
			return credentialResult{err: ctx.Err()}
		}
		return credentialResult{publicKey: string(key.PublicKey)}
	})
}

func (v *View) exportPrivateKey(key app.ManagedKey) {
	if v.credentials.busy || !v.businessReady() || v.deps.Dialogs == nil {
		return
	}
	v.credentials.busy = true
	v.invalidate()
	v.deps.Dialogs.SaveFileAsync(v.appCtx(), desktophost.SaveFileOptions{
		Title:       locales.T("messageExportPrivateKey"),
		DefaultPath: key.Name,
		Message:     locales.T("messageTheExportedFileContainsAPrivateKeyKeepItSafe"),
	}, func(path string, err error) {
		v.credentials.busy = false
		if err != nil {
			v.showToast(nil, desktophost.Toast{
				ID:         "credentials-error",
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageExportPrivateKey"),
				DetailText: locales.ErrorText(err),
			})
			v.invalidate()
			return
		}
		if path == "" {
			v.invalidate()
			return
		}
		v.credentialWork(func(ctx context.Context) credentialResult {
			if err := v.deps.App.ExportPrivateKey(ctx, key.ID, path); err != nil {
				return credentialResult{err: err}
			}
			return credentialResult{notice: locales.Key("messagePrivateKeyExported")}
		})
	})
}

func probeAgentState(parent context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	return app.ProbeSSHAgent(ctx)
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
			).Padding(t.Space.SM, t.Space.MD)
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
			row := uikit.SettingsRow(c, uikit.SettingsRowProps{Key: key.ID, Gap: t.Space.MD})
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
					p.AnimationFrame()
				})
			}
			row.Children(func() {
				uikit.IconTile(c, uikit.IconTileProps{Size: uikit.SizeLg}, func() {
					uikit.Icon(c, uikit.IconKey, uikit.IconProps{Tone: uikit.ToneMuted})
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
					uikit.Text(c, key.Name, uikit.TextProps{Style: uikit.TextBodyStrong})
					ui.Row(c).Gap(t.Space.SM).Children(func() {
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
						Label: locales.T("messageKeyActions"), Disabled: v.credentials.busy, Variant: uikit.IconOnGroup,
					}),
					v.managedKeyMenu(key),
					v.motion(c),
				)
			})
		}
	})
	v.credentialGroup(c, "ssh-agent", nil, func() {
		uikit.SettingsRow(c, uikit.SettingsRowProps{Gap: t.Space.MD}).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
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
				if socket := desktophost.AgentSocket(); socket != "" {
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
				v.showToast(nil, desktophost.Toast{
					ID:         "credentials-error",
					Tone:       uikit.ToneDanger,
					TitleText:  locales.Key("messageAboutSshAgent"),
					DetailText: locales.ErrorText(err),
				})
			})
		})
	})
	count := 0
	for _, h := range v.hosts {
		if h.Endpoint.PasswordSaved {
			count++
		}
	}
	if v.deps.ManagedPasswordCount != nil {
		count += v.deps.ManagedPasswordCount()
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
	v.renderSettingsGroup(c, uikit.SettingsGroupProps{Title: title, Actions: actions}, content)
}

func (v *View) credentialRow(c *ui.Context, label, help string, control func()) {
	if !v.SettingMatches(label, help) {
		return
	}
	uikit.SettingsRow(c, uikit.SettingsRowProps{
		Gap: theme.SpaceMD, Title: label, Help: help, Control: control,
	})
}

func (v *View) managedKeyMenu(key app.ManagedKey) []uikit.MenuEntry {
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
		parts.Panel.Padding(t.Space.LG, t.Space.XXL).Gap(t.Space.MD)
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
		ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Space.SM).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: v.credentials.busy}).
				OnClick(parts.RequestDismiss)
			variant := uikit.ButtonPrimary
			if d.kind == "delete" || d.kind == "clear-passwords" {
				variant = uikit.ButtonDanger
			}
			uikit.Button(c, action, uikit.ButtonProps{Variant: variant, Loading: v.credentials.busy, Motion: v.motion(c)}).
				OnClick(submit)
		})
	})
	if result.Submit && !v.credentials.busy {
		submit()
	}
	if result.Dismissed && !v.credentials.busy {
		d.pending.Clear()
		d.passphrase = ""
		v.credentials.draft = nil
	}
}

func credentialField(c *ui.Context, label string, control func() ui.Element) {
	uikit.FormRow(c, label, uikit.FormRowProps{Inline: true}, control)
}
