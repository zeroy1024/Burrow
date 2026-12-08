package filesview

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

type fileActionDialog struct {
	modal     uikit.ModalController
	busy      bool
	session   *fileSession
	pane      *filePaneState
	preview   fileEntry
	kind      string
	name      string
	original  string
	errorText locales.Text
}

func (v *View) renderDialogs(c *ui.Context) {
	if v.dialog != nil {
		if v.dialog.kind == "preview" {
			v.renderPreviewModal(c, v.dialog)
		} else {
			v.renderActionModal(c)
		}
	}
	if v.currentConflict() != nil {
		v.renderConflictModal(c)
	}
}

func (v *View) renderPreviewModal(c *ui.Context, dialog *fileActionDialog) {
	t := v.theme()
	entry := dialog.preview
	open := true
	kind, source, icon := locales.T("messageFile"), locales.T("messageLocal"), uikit.IconDocument
	if entry.dir {
		kind, icon = locales.T("messageFolder"), uikit.IconFolder
	}
	if dialog.pane.remote {
		source = locales.T("messageRemote")
	}
	uikit.Modal(c.Key("file-preview-dialog"), &open, uikit.ModalProps{
		Title:      locales.T("messageFilePreview"),
		Subtitle:   locales.Named("filesPreviewSubtitle", "source", source, "kind", kind),
		Icon:       uikit.IconSVG(icon),
		Width:      t.Size.HostDialogWidth,
		CloseLabel: locales.T("messageCloseFilePreview"),
		Motion:     v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				uikit.Button(c, locales.T("messageCopyPath"), uikit.ButtonProps{Icon: uikit.IconCopy}).OnClick(func() {
					v.copyText(entry.path)
				})
				ui.Spacer(c)
				uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(parts.RequestDismiss)
			})
		},
	}, func(parts uikit.ModalParts) {
		scroll := ui.Local(parts.Panel, "uikit.file-preview.scroll", func() ui.ScrollState { return ui.ScrollState{} })
		scroller := ui.Scroll(c).FillWidth().MinHeight(0).Shrink(1).TrackScroll(scroll).Children(func() {
			uikit.ModalBody(c).Children(func() {
				uikit.KeyValue(c, []uikit.KV{
					{Key: locales.T("commonName"), Value: entry.name},
					{Key: locales.T("messageType"), Value: kind},
					{Key: locales.T("messageSize"), Value: transferBytes(entry.size)},
					{Key: locales.T("messageModified"), Value: v.localizedDate(entry.modified, i18n.MediumStyle, i18n.MediumStyle)},
					{Key: locales.T("messagePermissions"), Value: entry.permissions, Mono: true},
					{Key: locales.T("messageOwner"), Value: entry.owner},
				})
				field := uikit.FormRow(c, locales.T("messagePath"), uikit.FormRowProps{Inline: true})
				field.Body.Children(func() {
					uikit.Input(c, &dialog.preview.path, uikit.InputProps{Label: locales.T("messageFilePath"), Mono: true}).ReadOnly(true).FillWidth().AutoFocus()
				})
			})
		})
		uikit.Scrollbars(c, parts.Panel, scroller, scroll, uikit.ScrollbarProps{Label: locales.T("messageFilePreviewScrollbar")})
	})
	if !open {
		v.setDialog(nil)
		v.advanceConflicts()
	}
}

func (v *View) renderActionModal(c *ui.Context) {
	t := v.theme()
	dialog := v.dialog
	title, action, variant := locales.T("messageNewFolder"), locales.T("messageCreate"), uikit.ButtonPrimary
	switch dialog.kind {
	case "rename":
		title, action = locales.T("messageRename"), locales.T("commonSave")
	case "delete":
		title, action, variant = locales.T("messageDeleteFile"), locales.T("commonDelete"), uikit.ButtonDanger
	}
	open := true
	var nameError string
	var submitted, clicked bool
	var current uikit.ModalParts
	result := uikit.Modal(c.Key(dialog), &open, uikit.ModalProps{
		Controller: &dialog.modal,
		Compact:    true,
		Width:      t.Size.HostDialogWidth,
		Title:      title,
		Disabled:   dialog.busy,
		Motion:     v.motion(c),
	}, func(parts uikit.ModalParts) {
		current = parts
		uikit.Text(
			c,
			locales.T("messageThisOperationAffectsActualFilesInTheCurrentDirectory"),
			uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
		)
		if dialog.kind == "delete" {
			count := ui.Local(parts.Panel, "uikit.file-action.selection-count", func() int { return len(dialog.pane.selection()) })
			message := locales.Named("filesDeleteSelectedConfirm", "count", *count)
			if dialog.original != "" {
				message = fmt.Sprintf(locales.T("messageDelete2"), dialog.original)
			}
			uikit.Text(c, message, uikit.TextProps{})
		} else {
			initial := ui.Local(parts.Panel, "uikit.file-action.initial-name", func() string { return dialog.name })
			input := uikit.Input(c, &dialog.name, uikit.InputProps{Label: locales.T("commonName"), DeferStyle: true}).AutoFocus().FillWidth()
			if input.Changed() {
				dialog.errorText = locales.Text{}
			}
			nameError = fileActionNameError(dialog)
			uikit.StyleFormControl(input, nameError)
			parts.SetDirty(dialog.name != *initial)
			submitted = input.Submitted()
			if nameError != "" {
				uikit.FieldMessage(c, nameError, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
			}
		}
		if !dialog.errorText.Empty() {
			uikit.Banner(c, dialog.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: uikit.IconSVG(uikit.IconAlertCircle)})
		}
		ui.Row(c).Key("actions").Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			clicked = uikit.Button(c, action, uikit.ButtonProps{
				Variant:  variant,
				Disabled: nameError != "",
				Loading:  dialog.busy,
				Motion:   v.motion(c),
			}).Clicked()
		})
	})
	if (clicked || submitted || result.Submit) && nameError == "" {
		if v.applyFileAction(dialog) {
			current.SetDirty(false)
			dialog.modal.Close()
			return
		}
	}
	if !open {
		v.setDialog(nil)
		v.advanceConflicts()
	}
}

func fileActionNameError(dialog *fileActionDialog) string {
	if dialog.kind == "delete" {
		return ""
	}
	name := dialog.name
	invalid := strings.TrimSpace(name) == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00")
	if !dialog.pane.remote {
		invalid = invalid || !localfs.ValidName(name)
	}
	if invalid {
		return locales.T("messageEnterAValidNameWithoutAndDoNotUseOr")
	}
	for _, entry := range dialog.pane.directories[dialog.pane.path] {
		if dialog.kind == "rename" && entry.name == dialog.original {
			continue
		}
		if entry.name == name {
			return locales.T("messageAFileOrFolderWithThisNameAlreadyExistsInThisDirectory")
		}
	}
	return ""
}

func (v *View) applyFileAction(dialog *fileActionDialog) bool {
	if dialog.busy {
		return false
	}
	if message := fileActionNameError(dialog); message != "" {
		dialog.errorText = locales.Raw(message)
		return false
	}
	pane := dialog.pane
	run := dialog.session.localRuntime
	if pane.remote {
		run = dialog.session.runtime
	}
	if run == nil || run.client == nil || run.ctx.Err() != nil {
		dialog.errorText = locales.Key("messageFileSessionIsNotConnected")
		return false
	}
	name, directory, kind := dialog.name, pane.path, dialog.kind
	selected := slices.Clone(pane.selection())
	if dialog.original != "" {
		selected = nil
		for _, entry := range pane.directories[directory] {
			if entry.name == dialog.original {
				selected = []fileEntry{entry}
				break
			}
		}
		if len(selected) == 0 {
			dialog.errorText = locales.Key("messageTheSelectedItemNoLongerExistsRefreshTheDirectory")
			return false
		}
	}
	dialog.busy, dialog.errorText = true, locales.Text{}
	client, ctx := run.client, run.ctx
	remote := pane.remote
	v.goWorker(func() {
		var err error
		var reveal string
		switch kind {
		case "mkdir":
			reveal = svctransfer.Join(remote, directory, name)
			err = client.Mkdir(ctx, reveal)
		case "rename":
			reveal = svctransfer.Join(remote, directory, name)
			if selected[0].path != reveal {
				err = client.Rename(ctx, selected[0].path, reveal, fileclient.RenameOptions{NoReplace: true})
			}
		case "delete":
			if len(selected) == 0 {
				err = locales.Err("messageNoItemsSelectedForDeletion")
			}
			for index, entry := range selected {
				if err != nil {
					break
				}
				if err = removeFileTree(ctx, client, entry.path, 0); err != nil {
					err = locales.Errf("messageDeletedItems", index, len(selected), entry.name, err)
				}
			}
		default:
			err = locales.Errf("messageUnsupportedFileOperation", kind)
		}
		v.runOnUI(func() {
			dialog.busy = false
			if err != nil {
				dialog.errorText = locales.ErrorText(err)
				if v.dialog != dialog {
					v.showToast(host.Toast{
						ID:         "file-action-error",
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("messageFileOperationFailed"),
						DetailText: locales.ErrorText(err),
					})
				}
			} else {
				if v.dialog == dialog {
					dialog.modal.Close()
				}
				pane.table.Clear()
				pane.reveal = reveal
			}
			if run.ctx.Err() == nil {
				v.refreshPane(dialog.session, pane)
			}
			v.markDirty()
		})
	})
	return false
}

// Lstat is repeated at every level: links are unlinked, never traversed.
// A malicious server cannot turn a recursive deletion into a parent traversal.
func removeFileTree(ctx context.Context, client fileclient.Client, location string, depth int) error {
	if remover, ok := client.(fileclient.TreeRemover); ok {
		return remover.RemoveTree(ctx, location)
	}
	if depth > 256 {
		return locales.Err("messageDirectoryNestingIsTooDeepDeletionStopped")
	}
	entry, err := client.Stat(ctx, location)
	if err != nil {
		return err
	}
	if entry.Directory && !entry.Symlink {
		entries, err := client.ReadDir(ctx, location)
		if err != nil {
			return err
		}
		for _, child := range entries {
			if child.Name == "" || child.Name == "." || child.Name == ".." || strings.ContainsAny(child.Name, "/\x00") {
				return locales.Err("messageTheServerReturnedAnInvalidDirectoryEntry")
			}
			if err := removeFileTree(ctx, client, path.Join(location, child.Name), depth+1); err != nil {
				return err
			}
		}
	}
	return client.Remove(ctx, location, entry.Directory && !entry.Symlink)
}

func (v *View) renderConflictModal(c *ui.Context) {
	t := v.theme()
	conflict := v.currentConflict()
	if conflict == nil {
		return
	}
	entry := conflict.req.Entry
	open := true
	var choice int
	result := uikit.Modal(c.Key(conflict), &open, uikit.ModalProps{
		Compact: true,
		Width:   t.Size.HostDialogWidth,
		Title:   locales.T("messageAnItemWithThisNameAlreadyExists"),
		Motion:  v.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, entry.Name, uikit.TextProps{Style: uikit.TextHeadline})
		uikit.Text(
			c,
			locales.T("messageDestination")+svctransfer.Join(!conflict.req.SourceRemote, conflict.req.TargetDir, entry.Name),
			uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
		)
		uikit.Checkbox(c, &conflict.applyAll, locales.T("messageApplyThisChoiceToAllConflicts"), uikit.CheckProps{Motion: v.motion(c)})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			if uikit.Button(c, locales.T("messageSkip"), uikit.ButtonProps{}).Clicked() {
				choice = int(svctransfer.ConflictSkip)
			}
			if uikit.Button(c, locales.T("messageKeepBoth"), uikit.ButtonProps{}).Clicked() {
				choice = int(svctransfer.ConflictRename)
			}
			if uikit.Button(c, locales.T("messageOverwrite"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
				choice = int(svctransfer.ConflictOverwrite)
			}
		})
	})
	if choice == 0 && result.Submit {
		choice = int(svctransfer.ConflictOverwrite)
	}
	if choice != 0 {
		conflict.choice = choice
		result.Close()
	}
	if !open {
		if conflict.choice != 0 {
			v.resolveActiveConflict()
		} else {
			v.cancelActiveConflict()
		}
	}
}

func (v *View) renderCloseTabModal(c *ui.Context) {
	open := v.closeRequest != nil
	if !open {
		return
	}
	t := v.theme()
	fileRequest := v.closeRequest
	closeRequested := false
	result := uikit.Modal(c.Key(fileRequest), &open, uikit.ModalProps{
		Title:   locales.T("messageCloseActiveConnection"),
		Compact: true,
		Width:   t.Size.GroupDialogWidth,
		Motion:  v.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageClosingThisTabWillEndTheFileSession"), uikit.TextProps{})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			closeRequested = uikit.Button(c, locales.T("messageCloseTab"), uikit.ButtonProps{Variant: uikit.ButtonDanger}).Clicked()
		})
	})
	if closeRequested || result.Submit {
		v.closeConfirmed = true
		result.Close()
	}
	if result.Dismissed && v.closeConfirmed {
		v.closeRequest = nil
		v.closeConfirmed = false
		if index := slices.Index(v.sessions, fileRequest); index >= 0 {
			v.pushClosedTab(fileRequest)
			v.closeSessionAt(index)
			if v.deps.OnLastTabClosed != nil {
				v.deps.OnLastTabClosed()
			}
		}
	}
	if !open {
		v.closeRequest = nil
		v.closeConfirmed = false
	}
}
