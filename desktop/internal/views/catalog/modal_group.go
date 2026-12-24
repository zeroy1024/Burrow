package catalogview

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func (v *View) startGroupDraft(scope app.Scope) {
	page := v.state(scope)
	page.groupDraft = ""
	page.groupParentID = ""
	page.groupDeleteID = ""
	page.groupRenameID = ""
	page.groupError = locales.Text{}
	page.groupDialogOpen = true
}

func (v *View) startGroupRename(group app.GroupRecord) {
	page := v.state(group.Scope)
	page.groupDraft = group.Name
	page.groupParentID = group.ParentID
	page.groupRenameID = group.ID
	page.groupDeleteID = ""
	page.groupError = locales.Text{}
	page.groupDialogOpen = true
}

func (v *View) groupDraftValidation(scope app.Scope, renameID, rawName string) (trimmed string, duplicate bool, valid bool) {
	trimmed = strings.TrimSpace(rawName)
	groups := v.groupsForScope(scope)
	duplicate = slices.ContainsFunc(groups, func(g app.GroupRecord) bool {
		return g.ParentID == v.state(scope).groupParentID && g.ID != renameID && strings.EqualFold(g.Name, trimmed)
	})
	if renameID == "" {
		return trimmed, duplicate, trimmed != "" && !duplicate
	}
	target, exists := v.groupByID(renameID)
	valid = trimmed != "" && !duplicate && exists && target.Scope == scope && (trimmed != target.Name || target.ParentID != v.state(scope).groupParentID)
	return trimmed, duplicate, valid
}

func (v *View) groupDialog(c *ui.Context, scope app.Scope) ui.Element {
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
	saving := page.groupSaving || v.catalogSaving
	var name string
	valid := false
	result := uikit.Modal(dialogContext, &page.groupDialogOpen, uikit.ModalProps{
		Controller:      &page.groupModal,
		Title:           title,
		Compact:         true,
		Width:           t.Size.GroupDialogWidth,
		Disabled:        saving,
		DismissDisabled: saving,
		Motion:          v.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		input := uikit.Input(c, &page.groupDraft, uikit.InputProps{DeferStyle: true, ErrorAbove: true}).
			AutoFocus().Label(locales.T("messageGroupName")).Placeholder(locales.T("messageGroupName")).FillWidth()
		if input.Changed() {
			page.groupError = locales.Text{}
		}
		uikit.Text(c, locales.T("groupParent"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		tree := v.groupTree()
		options := []uikit.Option[string]{{Value: "", Label: locales.T("groupRoot")}}
		for _, g := range tree.Ordered {
			if g.Scope == scope && tree.CanParent(renameID, g.ID) {
				options = append(options, uikit.Option[string]{Value: g.ID, Label: tree.Path[g.ID]})
			}
		}
		prevParent := page.groupParentID
		uikit.Select(c, &page.groupParentID, options, uikit.SelectProps{Motion: v.motion(c), Label: locales.T("groupParent")}).FillWidth()
		if prevParent != page.groupParentID {
			page.groupError = locales.Text{}
		}
		var duplicate bool
		name, duplicate, valid = v.groupDraftValidation(scope, renameID, page.groupDraft)
		message := ""
		if duplicate {
			message = locales.T("messageThisGroupNameAlreadyExists")
		}
		uikit.StyleFormControl(c, input, message)
		if !page.groupError.Empty() {
			uikit.Banner(c, page.groupError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
		}
		dirty := name != "" || page.groupParentID != ""
		if renameID != "" && hasTarget {
			dirty = page.groupDraft != target.Name || page.groupParentID != target.ParentID
		}
		parts.SetDirty(dirty)
		ui.Row(c).Gap(t.Space.SM).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: saving}).OnClick(parts.RequestDismiss)
			save = uikit.Button(c, action, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !valid, Loading: saving, Motion: v.motion(c)}).Clicked()
		})
	})
	if !saving && !result.Closing && (save || result.Submit) && valid {
		v.submitGroupDraft(scope, renameID, name)
	}
	if !page.groupDialogOpen {
		page.groupRenameID = ""
		page.groupError = locales.Text{}
	}
	return result.Panel
}

func (v *View) submitGroupDraft(scope app.Scope, renameID, name string) {
	page := v.state(scope)
	if page.groupSaving || v.catalogSaving {
		return
	}
	page.groupSaving = true
	page.groupError = locales.Text{}
	parent := page.groupParentID
	v.runCatalogEdit(func(ctx context.Context) error {
		_, err := v.deps.App.SaveGroupIn(ctx, scope, renameID, name, parent)
		return err
	}, func(err error) {
		page.groupSaving = false
		if err != nil {
			if page.groupDialogOpen {
				page.groupError = locales.ErrorText(err)
			} else {
				v.persistenceNotice(locales.Fn("messageUnableToSaveGroup"), err)
			}
			return
		}
		page.groupModal.Close()
		if renameID == "" {
			page.query = ""
		}
	})
}

func (v *View) deleteGroupDialog(c *ui.Context, scope app.Scope) ui.Element {
	t := v.tokens()
	page := v.state(scope)
	groupID := page.groupDeleteID
	group, exists := v.groupByID(groupID)
	destination, hasDest := v.groupDeleteDestination(groupID)
	valid := exists && hasDest
	remove := false
	saving := page.groupSaving || v.catalogSaving
	result := uikit.Modal(c.Key(groupID), &page.groupDialogOpen, uikit.ModalProps{
		Controller:      &page.groupModal,
		Title:           locales.T("messageDeleteGroup2"),
		Compact:         true,
		Width:           t.Size.GroupDialogWidth,
		Disabled:        saving,
		DismissDisabled: saving,
		Motion:          v.motion(c),
	}, func(parts uikit.ModalParts) {
		tree := v.groupTree()
		detail := fmt.Sprintf(locales.T("messageDeleteGroupConnectionProfilesOpenSessionsAndTransfersWillBeRetained"), tree.Path[group.ID])
		if valid && len(group.HostIDs) > 0 {
			detail = locales.Named("groupDeleteAndMove", "group", tree.Path[group.ID], "count", len(group.HostIDs), "destination", tree.Path[destination.ID])
		}
		uikit.Text(c, detail, uikit.TextProps{})
		if len(tree.Children[groupID]) > 0 {
			message := locales.T("groupPromoteChildren")
			conflict := false
			for _, child := range tree.Children[groupID] {
				if slices.ContainsFunc(tree.Children[group.ParentID], func(sibling app.GroupRecord) bool {
					return sibling.Scope == scope && sibling.ID != groupID && strings.EqualFold(child.Name, sibling.Name)
				}) {
					message = fmt.Sprintf(locales.T("groupPromotionConflict"), child.Name)
					valid = false
					conflict = true
					break
				}
			}
			if conflict {
				uikit.Banner(c, message, uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
			} else {
				uikit.Text(c, message, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
			}
		}
		if !page.groupError.Empty() {
			uikit.Banner(c, page.groupError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
		}
		ui.Row(c).Justify(ui.End).Gap(t.Space.SM).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: saving}).OnClick(parts.RequestDismiss)
			remove = uikit.Button(c, locales.T("commonDelete"), uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: !valid, Loading: saving, Motion: v.motion(c)}).Clicked()
		})
	})
	if !saving && !result.Closing && (remove || result.Submit) && valid {
		v.submitDeleteGroup(scope, groupID, destination.ID)
	}
	if !page.groupDialogOpen {
		page.groupDeleteID = ""
		page.groupError = locales.Text{}
	}
	return result.Panel
}

func (v *View) submitDeleteGroup(scope app.Scope, groupID, destinationID string) {
	page := v.state(scope)
	if page.groupSaving || v.catalogSaving {
		return
	}
	page.groupSaving = true
	page.groupError = locales.Text{}
	v.runCatalogEdit(func(ctx context.Context) error {
		return v.deps.App.DeleteGroup(ctx, groupID, destinationID)
	}, func(err error) {
		page.groupSaving = false
		if err != nil {
			if page.groupDialogOpen {
				page.groupError = locales.ErrorText(err)
			} else {
				v.persistenceNotice(locales.Fn("messageUnableToDeleteGroup"), err)
			}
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
