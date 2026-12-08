package desktop

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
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
		scope := scopeFromSection(a.section)
		a.queueCatalogMoveAsync(func() error {
			if target != nil {
				_, err := a.catalogSvc().RenameGroup(target.stableID, name)
				return err
			}
			_, err := a.catalogSvc().UpsertGroup(scope, "", name)
			return err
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
		a.queueCatalogMoveAsync(func() error {
			_, err := a.catalogSvc().DeleteGroup(group.stableID, destination.stableID)
			return err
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

type siteDeletion struct {
	profileID string
	done      func(error)
}

func (a *app) siteTransfers(profileID string) []svctransfer.TaskSnapshot {
	if a.core == nil || profileID == "" {
		return nil
	}
	snap := a.core.Transfer().Snapshot()
	var tasks []svctransfer.TaskSnapshot
	for _, task := range snap.Tasks {
		if task.ProfileID == profileID || task.Session.Endpoint.ID == profileID {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func (a *app) siteDeletionPending(profileID string) bool {
	if a.siteDeletion != nil && a.siteDeletion.profileID == profileID {
		return true
	}
	return a.core != nil && a.core.SiteDeletionPending(profileID)
}

func (a *app) beginSiteDeletion(profileID string, done func(error)) {
	if a.siteDeletion != nil || a.catalogSaving || a.lifecyclePhase() == phaseQuitting {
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
	if a.core == nil {
		done(locales.Err("sessionUnavailableForTransfer"))
		return
	}
	if err := a.core.Transfer().Snapshot().StoreErr; err != nil {
		done(err)
		return
	}
	a.siteDeletion = &siteDeletion{profileID: profileID, done: done}
	a.publishWorkspaceSnapshot()
	a.sshWorkers.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.appCtx()), 20*time.Second)
		defer cancel()
		err := a.core.DeleteSite(ctx, profileID)
		a.dispatchUI(func() {
			pending := a.siteDeletion
			a.siteDeletion = nil
			a.syncCatalogView()
			if err == nil {
				a.cleanupDeletedSiteUI(id)
			}
			if pending != nil && pending.done != nil {
				pending.done(err)
			}
		})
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

func managedKeyFromStore(k store.Key) managedKey {
	created, _ := time.Parse(time.RFC3339Nano, k.CreatedAt)
	return managedKey{
		PublicKey:   slices.Clone(k.PublicKey),
		ID:          k.ID,
		Name:        k.Name,
		Type:        k.Kind,
		Fingerprint: k.Fingerprint,
		SecretID:    k.SecretID,
		Comment:     k.Comment,
		Bits:        k.Bits,
		CreatedAt:   created,
	}
}

func storeKeyFromManaged(k managedKey) store.Key {
	created := ""
	if !k.CreatedAt.IsZero() {
		created = k.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return store.Key{
		PublicKey:   slices.Clone(k.PublicKey),
		ID:          k.ID,
		Name:        k.Name,
		Kind:        k.Type,
		Fingerprint: k.Fingerprint,
		SecretID:    k.SecretID,
		Comment:     k.Comment,
		Bits:        k.Bits,
		CreatedAt:   created,
	}
}

func newSessionID() string { return svccatalog.NewID() }

func initializeSession(h *host) {
	if h.system == "" {
		h.os = linuxSystem
	}
	ep := endpointFromHost(*h)
	svccatalog.InitializeEndpoint(&ep)
	h.protocol = ep.Protocol
	h.session = ep.Config
}

func (a *app) prepareSessionSecrets(h *host, password string, changed bool, passphrase string, passphraseChanged bool) (*store.VaultChanges, error) {
	initializeSession(h)
	ep := endpointFromHost(*h)
	changes, err := a.catalogSvc().PrepareSessionSecrets(&ep, password, changed, passphrase, passphraseChanged)
	if err != nil {
		return nil, err
	}
	h.protocol = ep.Protocol
	h.session = ep.Config
	return changes, nil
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
	if k, ok := a.catalogSvc().KeyByID(id); ok {
		return managedKeyFromStore(k), nil
	}
	index := slices.IndexFunc(a.keys, func(k managedKey) bool { return k.ID == id })
	if index == -1 {
		return managedKey{}, locales.Err("messageSelectAPrivateKey")
	}
	return a.keys[index], nil
}
