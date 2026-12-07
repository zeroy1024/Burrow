package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/profile"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
)

func (a *app) sidebar(c *ui.Context, shown float32) {
	directoryLabel, searchLabel, placeholder := locales.T("messageRemoteHostCatalog"), locales.T("messageSearchHostsAddressesOrOperatingSystems"), locales.T("messageSearchHostsOrTags")
	title, addLabel := locales.T("messageRemoteSessions"), locales.T("messageAddHost")
	if a.section == sectionFiles {
		directoryLabel, searchLabel, placeholder = locales.T("messageFileSiteCatalog"), locales.T("messageSearchSitesAddressesOrOperatingSystems"), locales.T("messageSearchSitesOrTags")
		title, addLabel = locales.T("filesTitle"), locales.T("messageAddSite")
	}
	newBinding := a.shortcutBinding("session.new")
	newModifiers, newKey, _ := bindingToKey(newBinding)
	result := uikit.Sider(c, title, uikit.SiderProps{
		Motion: a.motion(c),
		Label:  directoryLabel, AddLabel: locales.T("commonAdd"), AddIcon: plusIcon,
		Query: &a.page().query,
		Search: uikit.SearchProps{Label: searchLabel, Placeholder: placeholder, Icon: searchIcon,
			Handle: &a.page().search, Kbd: shortcutDisplay(a.shortcutBinding("host.search"))},
		AddMenu: []uikit.MenuEntry{
			{ID: "new-group", Label: locales.T("messageNewGroup"), Icon: uikit.IconFolder, OnChoose: a.startGroupDraft},
			{ID: "new-host", Label: addLabel, Icon: uikit.IconPlus,
				Shortcut: shortcutDisplay(newBinding), Modifiers: newModifiers, ShortcutKey: newKey, OnChoose: a.startHostDraft},
		},
	}, func() { a.catalogList(c) })
	result.Root.Width(a.page().sidebarWidth).Left(a.page().sidebarWidth * (shown - 1))
	if shown > 0 && shown < 1 {
		result.Root.Cache()
	}
}

func (a *app) startGroupDraft() {
	a.page().groupDraft = ""
	a.page().groupDelete = nil
	a.page().groupRename = nil
	a.page().groupDialogOpen = true
}

func (a *app) startGroupRename(group *hostGroup) {
	page := a.page()
	page.groupDraft, page.groupRename, page.groupDelete = group.name, group, nil
	page.groupDialogOpen = true
}

func (a *app) groupDialog(c *ui.Context) {
	t := theme.Current()
	page := a.page()
	if page.groupDelete != nil {
		a.deleteGroupDialog(c)
		return
	}
	target := page.groupRename
	title, action, detail := locales.T("messageNewGroup"), locales.T("messageCreate"), locales.T("messageDragHostsIntoGroupsToOrganizeTheCatalog")
	dialogContext := c.Key("new-group-dialog")
	if target != nil {
		title, action, detail = locales.T("messageRenameGroup2"), locales.T("commonSave"), locales.T("messageEnterANewGroupName")
		dialogContext = c.Key("rename-group-dialog").Key(target)
	}
	save := false
	var name string
	valid := false
	result := uikit.Modal(dialogContext, &page.groupDialogOpen, uikit.ModalProps{
		Controller: &page.groupModal,
		Title:      title, Compact: true, Width: t.Size.GroupDialogWidth,
		Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		input := uikit.Input(c, &page.groupDraft, uikit.InputProps{DeferStyle: true}).
			AutoFocus().Label(locales.T("messageGroupName")).Placeholder(locales.T("messageGroupName")).FillWidth()
		name = strings.TrimSpace(page.groupDraft)
		duplicate := slices.ContainsFunc(a.catalogGroups(), func(group *hostGroup) bool {
			return group != target && strings.EqualFold(group.name, name)
		})
		valid = name != "" && !duplicate && (target == nil || slices.Contains(a.groups, target) && name != target.name)
		message := ""
		if duplicate {
			message = locales.T("messageThisGroupNameAlreadyExists")
			uikit.FieldMessage(c, message, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
		}
		uikit.StyleFormControl(input, message)
		dirty := name != ""
		if target != nil {
			dirty = page.groupDraft != target.name
		}
		parts.SetDirty(dirty)
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			save = uikit.Button(c, action, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !valid}).Clicked()
		})
	})
	if (save || result.Submit) && valid {
		a.queueCatalogMoveAsync(func() {
			if target != nil {
				target.name = name
			} else {
				a.groups = append(a.groups, a.newCatalogGroup(name))
			}
		}, func(err error) {
			if err != nil {
				a.persistenceNotice(locales.Fn("messageUnableToSaveGroup"), err)
				return
			}
			page.groupModal.Close()
			if target == nil {
				page.query = ""
			}
		})
	}
	if !page.groupDialogOpen {
		page.groupRename = nil
	}
}

func (a *app) deleteGroupDialog(c *ui.Context) {
	page := a.page()
	group := page.groupDelete
	destination := a.groupDeleteDestination(group)
	valid := destination != nil && slices.Contains(a.groups, group)
	remove := false
	t := theme.Current()
	result := uikit.Modal(c.Key(group), &page.groupDialogOpen, uikit.ModalProps{
		Controller: &page.groupModal,
		Title:      locales.T("messageDeleteGroup2"), Compact: true, Width: t.Size.GroupDialogWidth,
		Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		detail := fmt.Sprintf(locales.T("messageDeleteGroupConnectionProfilesOpenSessionsAndTransfersWillBeRetained"), group.name)
		if valid && len(group.hosts) > 0 {
			detail = locales.Named("groupDeleteAndMove", "group", group.name, "count", len(group.hosts), "destination", destination.name)
		}
		uikit.Text(c, detail, uikit.TextProps{})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			remove = uikit.Button(c, locales.T("commonDelete"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: !valid}).Clicked()
		})
	})
	if (remove || result.Submit) && valid {
		a.queueCatalogMoveAsync(func() {
			destination.hosts = append(destination.hosts, group.hosts...)
			a.groups = slices.DeleteFunc(a.groups, func(candidate *hostGroup) bool { return candidate == group })
		}, func(err error) {
			if err != nil {
				a.persistenceNotice(locales.Fn("messageUnableToDeleteGroup"), err)
				return
			}
			if page.lastGroup == group {
				page.lastGroup = destination
			}
			key := catalogGroupKey(group)
			delete(page.catalogItems, key)
			if page.catalogFlash != nil && *page.catalogFlash == key {
				page.catalogFlash = nil
			}
			page.groupModal.Close()
		})
	}
	if !page.groupDialogOpen {
		page.groupDelete = nil
	}
}

// Owned by the window thread. The queue must finish cancellation and persist
// its removal before the catalog transaction can retire the profile's secret.
type siteDeletion struct {
	profileID  string
	committing bool
	done       func(error)
}

func (a *app) siteTransfers(profileID string) []*transferTask {
	tasks := []*transferTask{}
	for _, task := range a.transfers.Tasks {
		if task.Session.endpoint.session.ID == profileID {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func transferNeedsCancellation(task *transferTask) bool {
	return task.State != transferDone || task.Run != nil || task.CleanupPending || task.RemoveRequested
}

func (a *app) siteDeletionPending(profileID string) bool {
	return a.siteDeletion != nil && a.siteDeletion.profileID == profileID
}

func (a *app) beginSiteDeletion(profileID string, done func(error)) {
	if a.siteDeletion != nil || a.catalogSaving || a.transfers.Quitting {
		done(locales.Err("messageProcessing2"))
		return
	}
	id := hostID(profileID)
	if !a.hasHost(id) {
		done(locales.Err("sessionUnavailableForTransfer"))
		return
	}
	if err := a.fileSiteDeleteError(id); err != nil {
		done(err)
		return
	}
	if err := a.transfers.StoreErr; err != nil {
		done(err)
		return
	}
	pending := &siteDeletion{profileID: profileID, committing: true, done: done}
	a.siteDeletion = pending
	for _, task := range a.siteTransfers(profileID) {
		if transferNeedsCancellation(task) {
			a.cancelTransfer(task)
		} else {
			// Completed history is retired without changing its MCP audit outcome.
			a.transfers.Tasks = slices.DeleteFunc(a.transfers.Tasks, func(t *transferTask) bool { return t == task })
		}
	}
	drainCore := func(next func(error)) {
		if a.core == nil || !a.core.Transfer().HasActiveForProfile(profileID) {
			next(nil)
			return
		}
		a.sshWorkers.Go(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 15*time.Second)
			defer cancel()
			err := a.core.Transfer().CancelByProfile(ctx, profileID)
			if w := a.windowAtomic.Load(); w != nil {
				w.Update(func() { next(err) })
			} else {
				next(err)
			}
		})
	}
	// Persist even if cancellation was already requested, so retrying after a
	// queue-write failure can clear that error and restart cleanup scheduling.
	drainCore(func(err error) {
		if err != nil {
			a.finishSiteDeletion(err)
			return
		}
		a.persistTransfersDone(func(err error) {
			if err != nil {
				a.finishSiteDeletion(err)
				return
			}
			pending.committing = false
			a.advanceSiteDeletion()
		})
	})
}

func (a *app) finishSiteDeletion(err error) {
	pending := a.siteDeletion
	a.siteDeletion = nil
	pending.done(err)
}

func (a *app) advanceSiteDeletion() {
	pending := a.siteDeletion
	if pending == nil || pending.committing {
		return
	}
	if err := a.transfers.StoreErr; err != nil {
		a.finishSiteDeletion(err)
		return
	}
	if err := a.transfers.WriteErr; err != nil {
		a.finishSiteDeletion(err)
		return
	}
	tasks := a.siteTransfers(pending.profileID)
	for _, task := range tasks {
		if task.Run == nil && !task.RemoveRequested {
			a.finishSiteDeletion(locales.Err("sessionTransferCleanupBlocked"))
			return
		}
	}
	if len(tasks) != 0 {
		return
	}
	pending.committing = true
	a.persistTransfersDone(func(err error) {
		if err != nil {
			a.finishSiteDeletion(err)
			return
		}
		id := hostID(pending.profileID)
		if !a.hasHost(id) {
			a.finishSiteDeletion(locales.Err("sessionUnavailableForTransfer"))
			return
		}
		a.deleteFileSite(id, a.finishSiteDeletion)
	})
}

type sessionConfig = profile.Config
type sshOptions = profile.SSHOptions
type fileOptions = profile.FileOptions

type managedKey struct {
	PublicKey   []byte    `json:"publicKey"`
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	Fingerprint string    `json:"fingerprint"`
	SecretID    string    `json:"secretId"`
	Comment     string    `json:"comment,omitempty"`
	Bits        int       `json:"bits"`
	CreatedAt   time.Time `json:"createdAt"`
}

func newSessionID() string {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		panic(err)
	}
	data[6], data[8] = data[6]&15|64, data[8]&63|128
	h := hex.EncodeToString(data[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func initializeSession(h *host) {
	if h.system == "" {
		h.os = linuxSystem
	}
	if h.session.ID == "" {
		h.session.ID = newSessionID()
	}
	if h.session.Auth == "" {
		h.session.Auth = "password"
	}
	if h.session.CreatedAt.IsZero() {
		h.session.CreatedAt = time.Now().UTC()
	}
	if h.protocol == "" || h.protocol == "ssh" {
		h.protocol = ""
		if h.session.SSH == nil {
			h.session.SSH = &sshOptions{KeepAlive: 30}
		}
		h.session.Files = nil
	} else {
		h.session.SSH = nil
		if h.session.Files == nil {
			h.session.Files = &fileOptions{Encoding: "UTF-8"}
		}
		if h.protocol == "ftp" {
			if h.session.Files.FTPMode == "" {
				h.session.Files.FTPMode = "passive"
			}
			if h.session.Files.FTPTLS == "" {
				h.session.Files.FTPTLS = "explicit"
			}
		}
	}
}

type sessionCredential struct {
	Revision string `json:"revision"`
	Secret   string `json:"secret"`
}

func sessionCredentialKey(id string) string { return "session/" + id + "/credential" }

func privateCredentialKey(id string) string { return "key/" + id + "/private" }

// The caller commits these ciphertext changes with the catalog in one transaction.
func (a *app) prepareSessionSecrets(h *host, password string, changed bool, passphrase string, passphraseChanged bool) (*store.VaultChanges, error) {
	initializeSession(h)
	items := []vault.PlainItem{}
	deleted := []string{}
	defer func() {
		for _, item := range items {
			clear(item.Data)
		}
	}()
	if changed {
		revision := ""
		if password == "" {
			deleted = append(deleted, sessionCredentialKey(h.session.ID))
		} else {
			revision = newSessionID()
			data, err := json.Marshal(sessionCredential{Revision: revision, Secret: password})
			if err != nil {
				return nil, err
			}
			items = append(items, vault.PlainItem{ID: sessionCredentialKey(h.session.ID), Kind: "session_password", Revision: revision, Data: data})
		}
		h.session.PasswordSaved = password != ""
		h.session.PasswordRevision = revision
	}
	if passphraseChanged && h.session.KeyID != "" {
		id := "key/" + h.session.KeyID + "/passphrase"
		if passphrase == "" {
			deleted = append(deleted, id)
		} else {
			items = append(items, vault.PlainItem{ID: id, Kind: "key_passphrase", Revision: newSessionID(), Data: []byte(passphrase)})
		}
	}
	h.session.UpdatedAt = time.Now().UTC()
	return a.vault.Prepare(items, deleted)
}

func (a *app) sessionPassword(h host) (string, error) {
	if !h.session.PasswordSaved {
		return "", nil
	}
	data, err := a.vault.Get(a.ctx, sessionCredentialKey(h.session.ID))
	if err == nil {
		defer clear(data)
		if h.session.PasswordRevision == "" {
			return "", locales.Errf("messageTheSavedPasswordHasChangedEnterItAgainForThisSession", vault.ErrNotFound)
		}
		var credential sessionCredential
		if err := json.Unmarshal(data, &credential); err != nil || credential.Revision == "" || credential.Secret == "" {
			return "", locales.Err("messageInvalidSavedSessionCredentialFormat")
		}
		if credential.Revision != h.session.PasswordRevision {
			return "", locales.Errf("messageTheSavedPasswordDoesNotMatchThisSessionSnapshotEnterItAgain", vault.ErrNotFound)
		}
		return credential.Secret, nil
	}
	if !errors.Is(err, vault.ErrNotFound) {
		return "", locales.Errf("messageReadSessionPassword", err)
	}
	return "", locales.Errf("messageTheSavedPasswordForThisSessionIsNoLongerAvailableEnterItAgain", vault.ErrNotFound)
}

func (a *app) modalAdvancedOpen(protocol string) bool {
	return a.prefs.ModalAdvancedOpen[protocol]
}

func (a *app) setModalAdvancedOpen(protocol string, open bool) {
	if a.prefs.ModalAdvancedOpen == nil {
		a.prefs.ModalAdvancedOpen = map[string]bool{}
	}
	a.prefs.ModalAdvancedOpen[protocol] = open
	a.queuePreferences()
}

func (a *app) keyByID(id string) (managedKey, error) {
	index := slices.IndexFunc(a.keys, func(k managedKey) bool { return k.ID == id })
	if index == -1 {
		return managedKey{}, locales.Err("messageSelectAPrivateKey")
	}
	return a.keys[index], nil
}

func validateSessionCatalog(hosts []host, keys []managedKey) error {
	keyIDs := map[string]bool{}
	for _, k := range keys {
		if k.ID == "" || k.ID == "." || k.ID == ".." || keyIDs[k.ID] || filepath.Base(k.ID) != k.ID {
			return errors.New("invalid or duplicate managed key id")
		}
		keyIDs[k.ID] = true
	}
	byID := map[string]host{}
	for _, h := range hosts {
		if h.session.ID == "" {
			return errors.New("empty session id")
		}
		if _, exists := byID[h.session.ID]; exists {
			return errors.New("duplicate session id")
		}
		byID[h.session.ID] = h
	}
	for _, h := range hosts {
		if err := h.session.Validate(h.protocol, keyIDs); err != nil {
			return err
		}
	}
	return nil
}
