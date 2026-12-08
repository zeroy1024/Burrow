package catalogview

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

func (v *View) startGroupDraft(scope svccatalog.Scope) {
	page := v.state(scope)
	page.groupDraft = ""
	page.groupDeleteID = ""
	page.groupRenameID = ""
	page.groupDialogOpen = true
}

func (v *View) startGroupRename(group svccatalog.GroupRecord) {
	page := v.state(group.Scope)
	page.groupDraft = group.Name
	page.groupRenameID = group.ID
	page.groupDeleteID = ""
	page.groupDialogOpen = true
}

func (v *View) groupDraftValidation(scope svccatalog.Scope, renameID, rawName string) (trimmed string, duplicate bool, valid bool) {
	trimmed = strings.TrimSpace(rawName)
	groups := v.groupsForScope(scope)
	duplicate = slices.ContainsFunc(groups, func(g svccatalog.GroupRecord) bool {
		return g.ID != renameID && strings.EqualFold(g.Name, trimmed)
	})
	if renameID == "" {
		return trimmed, duplicate, trimmed != "" && !duplicate
	}
	target, exists := v.groupByID(renameID)
	valid = trimmed != "" && !duplicate && exists && target.Scope == scope && trimmed != target.Name
	return trimmed, duplicate, valid
}

func (v *View) groupDialog(c *ui.Context, scope svccatalog.Scope) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	if page.groupDeleteID != "" {
		return v.deleteGroupDialog(c, scope)
	}
	renameID := page.groupRenameID
	target, hasTarget := v.groupByID(renameID)
	title := locales.T("messageNewGroup")
	action := locales.T("messageCreate")
	detail := locales.T("messageDragHostsIntoGroupsToOrganizeTheCatalog")
	dialogContext := c.Key("new-group-dialog")
	if renameID != "" {
		title = locales.T("messageRenameGroup2")
		action = locales.T("commonSave")
		detail = locales.T("messageEnterANewGroupName")
		dialogContext = c.Key("rename-group-dialog").Key(renameID)
	}
	save := false
	var name string
	valid := false
	result := uikit.Modal(dialogContext, &page.groupDialogOpen, uikit.ModalProps{
		Controller: &page.groupModal,
		Title:      title,
		Compact:    true,
		Width:      t.Size.GroupDialogWidth,
		Motion:     v.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		input := uikit.Input(c, &page.groupDraft, uikit.InputProps{DeferStyle: true}).
			AutoFocus().Label(locales.T("messageGroupName")).Placeholder(locales.T("messageGroupName")).FillWidth()
		var duplicate bool
		name, duplicate, valid = v.groupDraftValidation(scope, renameID, page.groupDraft)
		message := ""
		if duplicate {
			message = locales.T("messageThisGroupNameAlreadyExists")
			uikit.FieldMessage(c, message, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
		}
		uikit.StyleFormControl(input, message)
		dirty := name != ""
		if renameID != "" && hasTarget {
			dirty = page.groupDraft != target.Name
		}
		parts.SetDirty(dirty)
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			save = uikit.Button(c, action, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !valid}).Clicked()
		})
	})
	if (save || result.Submit) && valid {
		v.submitGroupDraft(scope, renameID, name)
	}
	if !page.groupDialogOpen {
		page.groupRenameID = ""
	}
	return result.Panel
}

func (v *View) submitGroupDraft(scope svccatalog.Scope, renameID, name string) {
	page := v.state(scope)
	v.queueCatalogMoveAsync(func() error {
		if renameID != "" {
			_, err := v.catalogSvc().RenameGroup(renameID, name)
			return err
		}
		_, err := v.catalogSvc().UpsertGroup(scope, "", name)
		return err
	}, func(err error) {
		if err != nil {
			v.persistenceNotice(locales.Fn("messageUnableToSaveGroup"), err)
			return
		}
		page.groupModal.Close()
		if renameID == "" {
			page.query = ""
		}
	})
}

func (v *View) deleteGroupDialog(c *ui.Context, scope svccatalog.Scope) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	groupID := page.groupDeleteID
	group, exists := v.groupByID(groupID)
	destination, hasDest := v.groupDeleteDestination(groupID)
	valid := exists && hasDest
	remove := false
	result := uikit.Modal(c.Key(groupID), &page.groupDialogOpen, uikit.ModalProps{
		Controller: &page.groupModal,
		Title:      locales.T("messageDeleteGroup2"),
		Compact:    true,
		Width:      t.Size.GroupDialogWidth,
		Motion:     v.motion(c),
	}, func(parts uikit.ModalParts) {
		detail := fmt.Sprintf(locales.T("messageDeleteGroupConnectionProfilesOpenSessionsAndTransfersWillBeRetained"), group.Name)
		if valid && len(group.HostIDs) > 0 {
			detail = locales.Named("groupDeleteAndMove", "group", group.Name, "count", len(group.HostIDs), "destination", destination.Name)
		}
		uikit.Text(c, detail, uikit.TextProps{})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			remove = uikit.Button(c, locales.T("commonDelete"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: !valid}).Clicked()
		})
	})
	if (remove || result.Submit) && valid {
		v.submitDeleteGroup(scope, groupID, destination.ID)
	}
	if !page.groupDialogOpen {
		page.groupDeleteID = ""
	}
	return result.Panel
}

func (v *View) submitDeleteGroup(scope svccatalog.Scope, groupID, destinationID string) {
	page := v.state(scope)
	v.queueCatalogMoveAsync(func() error {
		_, err := v.catalogSvc().DeleteGroup(groupID, destinationID)
		return err
	}, func(err error) {
		if err != nil {
			v.persistenceNotice(locales.Fn("messageUnableToDeleteGroup"), err)
			return
		}
		if page.lastGroupID == groupID {
			page.lastGroupID = destinationID
		}
		key := catalogGroupKey(groupID)
		delete(page.catalogItems, key)
		if page.catalogFlash != nil && *page.catalogFlash == key {
			page.catalogFlash = nil
		}
		page.groupModal.Close()
	})
}
