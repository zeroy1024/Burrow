package desktop

import (
	"context"
	"fmt"
	"slices"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

type transferTask = svctransfer.TaskSnapshot
type transferState = svctransfer.State
type transferSummary = svctransfer.Summary

const (
	transferQueued  = svctransfer.Queued
	transferRunning = svctransfer.Running
	transferPaused  = svctransfer.Paused
	transferDone    = svctransfer.Done
	transferFailed  = svctransfer.Failed
)

type transferQueueState struct {
	collapsed    bool
	filter       int
	dockScroll   ui.ScrollState
	dockHeight   float32
	dockResizing bool
	conflicts    []*fileConflict
}

var (
	transferUpIcon    = uikit.IconSVG(uikit.IconUpload)
	transferPauseIcon = uikit.IconSVG(uikit.IconPause)
	transferPlayIcon  = uikit.IconSVG(uikit.IconPlay)
	transferTrashIcon = uikit.IconSVG(uikit.IconTrash)
)

func summarizeTaskSnapshots(tasks []svctransfer.TaskSnapshot) transferSummary {
	var s transferSummary
	for _, task := range tasks {
		switch task.State {
		case transferQueued:
			s.Queued++
		case transferRunning:
			s.Running++
			s.Speed += task.Speed
		case transferPaused:
			s.Paused++
		case transferDone:
			s.Done++
		}
		if task.State != transferDone && task.State != transferFailed {
			s.Bytes += task.Transferred
			s.Total += max(task.Total, task.Transferred)
		}
	}
	return s
}

func transferNeedsCancellation(task svctransfer.TaskSnapshot) bool {
	return task.State != transferDone || task.Active || task.CleanupPending || task.RemoveRequested
}

func (a *app) activeTransferSession() *fileSession {
	if a.activeSection() != sectionFiles {
		return nil
	}
	return a.currentFileSession()
}

func (a *app) sessionTransferTasks(session *fileSession) []svctransfer.TaskSnapshot {
	if session == nil || a.core == nil || session.restoreID == "" {
		return nil
	}
	return a.core.Transfer().TasksForView(session.restoreID)
}

func (a *app) detachedTransferCount() int {
	if a.core == nil {
		return 0
	}
	return a.core.Transfer().DetachedCount(a.activeTransferViewMap())
}

func (a *app) fileSessionByRestoreID(restoreID string) *fileSession {
	if restoreID == "" {
		return nil
	}
	for _, s := range a.fileSessions {
		if s.restoreID == restoreID {
			return s
		}
	}
	return nil
}

func (a *app) fileSessionFromSpec(spec svctransfer.SessionSpec) *fileSession {
	endpoint := hostFromEndpoint(spec.Endpoint)
	initializeSession(&endpoint)
	profileID := hostID("")
	if !spec.Temporary {
		if saved, ok := a.hostByID(hostID(spec.ProfileID)); ok && saved.protocol == endpoint.protocol {
			profileID = hostID(saved.session.ID)
		} else if saved, ok := a.hostByID(hostID(endpoint.session.ID)); ok && saved.protocol == endpoint.protocol {
			profileID = hostID(saved.session.ID)
		}
	}
	temporary := spec.Temporary || profileID == ""
	var group *sshConnectionGroup
	if endpoint.protocol != "ftp" {
		if spec.ConnectionID != "" {
			for _, existing := range a.runtimeSSHGroups() {
				if existing.id == spec.ConnectionID {
					group = existing
					break
				}
			}
		}
		if group == nil {
			group = a.newSSHGroup(endpoint)
			if spec.ConnectionID != "" {
				group.id = spec.ConnectionID
			}
		}
	}
	view := a.newFileSession(profileID, endpoint, temporary, group)
	if spec.RestoreID != "" {
		view.restoreID = spec.RestoreID
	}
	view.gatewayScope = spec.GatewayScope
	if spec.LocalDir != "" {
		view.local.path, view.local.history = spec.LocalDir, []string{spec.LocalDir}
		view.local.historyIndex = 0
	}
	if spec.RemoteDir != "" {
		view.remote.path, view.remote.history = spec.RemoteDir, []string{spec.RemoteDir}
		view.remote.historyIndex = 0
	}
	return view
}

func (a *app) transferSessionSpec(session *fileSession) svctransfer.SessionSpec {
	groupID := ""
	if session.connection != nil {
		groupID = session.connection.id
	}
	return svctransfer.SessionSpec{
		ProfileID:    session.endpoint.session.ID,
		ViewID:       session.restoreID,
		RestoreID:    session.restoreID,
		GatewayScope: session.gatewayScope,
		Endpoint:     endpointFromHost(session.endpoint),
		LocalDir:     session.local.path,
		RemoteDir:    session.remote.path,
		Temporary:    session.temporary,
		ConnectionID: groupID,
	}
}

func sameTransferViewSpec(view *fileSession, spec svctransfer.SessionSpec) bool {
	if view == nil {
		return false
	}
	one := endpointFromHost(view.endpoint)
	two := spec.Endpoint
	if one.Host != two.Host || one.Port != two.Port || one.User != two.User || one.Protocol != two.Protocol ||
		one.ID != two.ID || one.Auth != two.Auth || one.KeyID != two.KeyID ||
		one.PasswordSaved != two.PasswordSaved || one.PasswordRevision != two.PasswordRevision || !one.UpdatedAt.Equal(two.UpdatedAt) {
		return false
	}
	if (one.Files == nil) != (two.Files == nil) || (one.Files != nil && *one.Files != *two.Files) {
		return false
	}
	if !profile.SameRoute(one.GatewayRoute, two.GatewayRoute) {
		return false
	}
	if one.Protocol == "ftp" {
		return true
	}
	return spec.ConnectionID == "" || (view.connection != nil && view.connection.id == spec.ConnectionID)
}

func (a *app) reattachFileSessionTransfers(session *fileSession) {
	if a.core == nil || session == nil || session.restoreID == "" {
		return
	}
	snap := a.core.Transfer().Snapshot()
	var ids []int
	for _, task := range snap.Tasks {
		if task.Owner == svctransfer.OwnerDesktop && task.RestoreID == session.restoreID && task.ViewID != session.restoreID {
			ids = append(ids, task.ID)
		}
	}
	if len(ids) > 0 {
		a.core.Transfer().AttachView(ids, session.restoreID)
	}
}

func (a *app) recoverTransferTabs(c *ui.Context, tasks []svctransfer.TaskSnapshot) {
	if a.core == nil {
		return
	}
	activeViews := a.activeTransferViewMap()
	recovered := map[string]*fileSession{}
	attachIDs := map[string][]int{}
	var first *fileSession
	for _, task := range tasks {
		if task.Owner != svctransfer.OwnerDesktop {
			continue
		}
		if task.ViewID != "" && activeViews[task.ViewID] {
			if first == nil {
				first = a.fileSessionByRestoreID(task.ViewID)
			}
			continue
		}
		key := task.RestoreID
		view := a.fileSessionByRestoreID(key)
		if view == nil && key != "" {
			view = recovered[key]
		}
		if view == nil {
			// Check if a closed tab matches this restoreID to revive its UI state cleanly.
			for _, closed := range a.closedTabs {
				if closed.section == sectionFiles && closed.file != nil && key != "" && closed.file.restoreID == key {
					view = closed.file
					break
				}
			}
		}
		if view == nil {
			view = a.fileSessionFromSpec(task.Session)
			if view.restoreID == "" {
				view.restoreID = newSessionID()
			}
		}
		if !slices.Contains(a.fileSessions, view) {
			a.fileSessions = append(a.fileSessions, view)
		}
		recovered[view.restoreID] = view
		attachIDs[view.restoreID] = append(attachIDs[view.restoreID], task.ID)
		if first == nil {
			first = view
		}
	}
	for viewID, ids := range attachIDs {
		a.core.Transfer().AttachView(ids, viewID)
	}
	a.syncActiveTransferViews()
	if first == nil {
		return
	}
	a.closedTabs = slices.DeleteFunc(a.closedTabs, func(closed closedWorkspaceTab) bool {
		return closed.section == sectionFiles && slices.Contains(a.fileSessions, closed.file)
	})
	a.transfers.filter, a.transfers.collapsed = 0, false
	a.switchSection(sectionFiles)
	a.activateFileTab(slices.Index(a.fileSessions, first))
	a.advanceTransferConflicts()
	a.saveFilePreferences(c)
}

func (a *app) enqueueFiles(c *ui.Context, session *fileSession, sourceRemote bool, entries []fileEntry, targetPath string) {
	if a.core == nil || a.core.Store() == nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), locales.Err("messageTheTransferHistoryDirectoryIsUnavailable"))
		return
	}
	if a.siteDeletionPending(session.endpoint.session.ID) {
		uikit.Notify(c, "site-deleting", locales.Fn("sessionDeleting"))
		return
	}
	var batchEntries []svctransfer.EnqueueEntry
	for _, entry := range entries {
		sourcePath := entry.path
		if sourcePath == "" {
			pane := session.local
			if sourceRemote {
				pane = session.remote
			}
			sourcePath = svctransfer.Join(sourceRemote, pane.path, entry.name)
		}
		if !svctransfer.SafeName(entry.name) || !svctransfer.ValidPaths(sourcePath, targetPath) {
			title := locales.Fn("messageTheFilenameCannotBeSafelyUsedInTheDestinationPath")
			if !svctransfer.ValidPaths(sourcePath, targetPath) {
				title = locales.Fn("messageTransferPathEncodingInvalid")
			}
			uikit.Toast(c, uikit.ToastProps{ID: "transfer-invalid-name", Tone: uikit.ToneDanger,
				Title: locales.Deferred(title), Detail: locales.Raw(entry.name)})
			continue
		}
		batchEntries = append(batchEntries, svctransfer.EnqueueEntry{
			SourcePath: sourcePath,
			Entry: fileclient.Entry{
				Name: entry.name, Size: entry.size, Directory: entry.dir, Symlink: entry.symlink,
				Modified: entry.modified, Owner: entry.owner, Permissions: entry.permissions,
			},
		})
	}
	if len(batchEntries) == 0 {
		return
	}
	if _, err := a.core.Transfer().EnqueueBatch(svctransfer.EnqueueBatchRequest{
		Context:        a.appCtx(),
		Owner:          svctransfer.OwnerDesktop,
		Session:        a.transferSessionSpec(session),
		SourceRemote:   sourceRemote,
		TargetPath:     targetPath,
		Entries:        batchEntries,
		ConflictPolicy: a.prefs.ConflictPolicy,
	}); err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), err)
	}
}

func (a *app) tickTransfers(c *ui.Context) {
	a.advanceTransferConflicts()
	if a.core == nil {
		return
	}
	snap := a.core.Transfer().Snapshot()
	if snap.WriteErr != nil {
		msg := snap.WriteErr.Error()
		if msg != a.lastTransferWriteErr {
			a.lastTransferWriteErr = msg
			a.persistenceNotice(locales.Fn("messageUnableToSaveTransferHistory"), snap.WriteErr)
		}
	} else {
		a.lastTransferWriteErr = ""
	}
	session := a.activeTransferSession()
	if session == nil {
		return
	}
	for _, task := range snap.Tasks {
		if task.FailureNotice && task.Owner == svctransfer.OwnerDesktop && task.ViewID == session.restoreID {
			a.core.Transfer().AckFailureNotice(task.ID)
			a.transferFailureNotice(c, task)
		}
	}
}

func transferBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, suffix := float64(bytes), "B"
	for _, label := range []string{"KB", "MB", "GB", "TB"} {
		value /= unit
		suffix = label
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

func transferRemaining(bytes int64, speed float64) string {
	if speed == 0 {
		return locales.T("messageRemaining")
	}
	seconds := float64(bytes) / speed
	if seconds < 1 {
		return locales.T("messageAlmostDone")
	}
	n := int(seconds)
	return fmt.Sprintf(locales.T("messageAboutRemaining"), n/60, n%60)
}

func (a *app) transferDock(c *ui.Context, maxHeight float32) {
	t, q := theme.Current(), &a.transfers

	session := a.activeTransferSession()
	tasks := a.sessionTransferTasks(session)
	dock := uikit.TransferDock(c).Key(session)
	rows := a.filteredTransfers(tasks)
	scroll := &q.dockScroll
	if session != nil {
		scroll = &session.transferScroll
	}
	rowsTarget := float32(1)
	if q.collapsed {
		rowsTarget = 0
	}
	rowsShown := dock.AnimateTo("rows", rowsTarget, a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}))
	minHeight := t.Size.DockHeader + t.Size.DockRow
	maxHeight = max(minHeight, maxHeight)
	height := t.Size.DockHeader + min(float32(max(len(rows), 1)), t.Size.TransferDockMaxRows)*t.Size.DockRow
	if q.dockHeight > 0 {
		height = q.dockHeight
	}
	height = min(max(height, minHeight), maxHeight)
	setHeight := func() {
		dock.Height(t.Size.DockHeader + (height-t.Size.DockHeader)*max(0, rowsShown))
	}
	setHeight()
	dock.Margin(8, 0, 0, 0).Children(func() {
		card := uikit.TransferDockCard(c)
		card.Children(func() {
			a.transferHeader(c, session, tasks)
			if !q.collapsed {
				// Only the inert exit copy remains while the dock closes.
				list := ui.Local(dock, "transfer-list-state", func() ui.ListState { return ui.ListState{KeepOffset: true} })
				scroller := ui.List(c.Key("transfer-rows"), list, max(1, len(rows))).Grow(1).MinHeight(0).TrackScroll(scroll).
					Transition(ui.ElementTransition{Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{}}).
					ItemKey(func(index int) any {
						if len(rows) == 0 {
							return "empty"
						}
						return rows[index].ID
					}).Rows(func(row ui.ListRow) {
					if len(rows) != 0 {
						a.transferRow(row.Context, rows[row.Index])
						return
					}
					message := locales.T("messageNoTransfersInThisCategory")
					if len(tasks) == 0 {
						message = locales.T("messageNoTransfersYet")
					}
					uikit.TransferDockEmpty(row.Context, message)
				})
				uikit.Scrollbars(c, card, scroller, scroll, uikit.ScrollbarProps{Label: locales.T("messageTransferListScrollbar")})
			}
		})
		if q.collapsed || !dock.Settled("rows") {
			return
		}
		// Keep the gap outside the clipped card so it remains a full-height hit target.
		divider := uikit.TransferDockDivider(c, locales.T("messageResizeTransferPanel"), locales.T("messageDragToResizeDoubleClickToReset"))
		_, dy, dragging := divider.Dragged()
		if dragging && dy != 0 {
			height = min(max(height-dy, minHeight), maxHeight)
			q.dockHeight, q.dockResizing = height, true
			setHeight()
		}
		if q.dockResizing && !dragging {
			q.dockResizing = false
			a.saveFilePreferences(c)
		}
		if divider.DoubleClicked() {
			q.dockHeight = 0
			a.saveFilePreferences(c)
		}
		step := float32(0)
		if divider.Shortcut(0, ui.KeyUp) {
			step = 10
		}
		if divider.Shortcut(0, ui.KeyDown) {
			step = -10
		}
		if step != 0 {
			height = min(max(height+step, minHeight), maxHeight)
			q.dockHeight = height
			setHeight()
			a.saveFilePreferences(c)
		}
		divider.Range(float64(minHeight), float64(maxHeight), float64(height))
		if divider.Hovered() || dragging || divider.FocusVisible() {
			uikit.TransferDockGrip(c, divider, dragging)
		}
	})
}

func (a *app) filteredTransfers(tasks []svctransfer.TaskSnapshot) []svctransfer.TaskSnapshot {
	q := &a.transfers
	rows := make([]svctransfer.TaskSnapshot, 0, len(tasks))
	for _, task := range tasks {
		if q.filter == 1 && (task.State == transferDone || task.State == transferFailed) {
			continue
		}
		if q.filter == 2 && task.State != transferDone {
			continue
		}
		rows = append(rows, task)
	}
	return rows
}

func (a *app) transferHeader(c *ui.Context, session *fileSession, tasks []svctransfer.TaskSnapshot) {
	t, q := theme.Current(), &a.transfers
	s := summarizeTaskSnapshots(tasks)
	header := uikit.TransferHeader(c)
	compact := header.Bounds().W < t.Size.FileCompactWidth
	header.Children(func() {
		uikit.TransferHeaderTitle(c, locales.T("messageTransfers"), filesIcon)
		a.transferFilters(c, s, len(tasks))
		ui.Spacer(c)
		if count := a.detachedTransferCount(); count > 0 {
			button := uikit.Button(c, locales.Named("transferRecoverCount", "count", count), uikit.ButtonProps{
				Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
			}).Key("recover-transfers").Shrink(0)
			uikit.Tip(c, button, locales.T("messageReopenTheTransferSTabWithoutConnectingOrResumingTheTransfer"))
			button.OnClick(func() {
				if a.core != nil {
					a.recoverTransferTabs(c, a.core.Transfer().Snapshot().Tasks)
				}
			})
		} else if !compact {
			uikit.TransferHeaderSummary(
				c,
				locales.T("messageTotalSpeed")+transferBytes(int64(s.Speed))+"/s · "+transferRemaining(s.Total-s.Bytes, s.Speed),
			)
		}
		pauseIcon, pauseLabel := transferPauseIcon, locales.T("messagePauseAll")
		if s.Running+s.Queued == 0 && s.Paused > 0 {
			pauseIcon, pauseLabel = transferPlayIcon, locales.T("messageResumeAll")
		}
		uikit.TransferAction(c, "pause-all", pauseLabel, pauseIcon, s.Running+s.Queued+s.Paused == 0).
			OnClick(func() { a.pauseAllTransfers(c, session) })
		uikit.TransferAction(c, "clear-done", locales.T("messageClearCompleted"), transferTrashIcon, s.Done == 0).OnClick(func() {
			if a.core != nil && session != nil {
				a.core.Transfer().ClearFinished(session.restoreID)
			}
		})
		label := locales.T("messageCollapseTransferList")
		if q.collapsed {
			label = locales.T("messageExpandTransferList")
		}
		button := uikit.TransferAction(c, "toggle-dock", label, chevronIcon, false).Expanded(!q.collapsed)
		rotation := float32(0)
		if q.collapsed {
			rotation = 180
		}
		button.AnimatePose(ui.Pose{Rotate: rotation}, a.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}))
		button.OnClick(func() {
			q.collapsed = !q.collapsed
			a.saveFilePreferences(c)
		})
	})
}

func (a *app) transferFilters(c *ui.Context, summary transferSummary, total int) {
	q := &a.transfers
	active, done := summary.Running+summary.Queued+summary.Paused, summary.Done
	items := []uikit.SegItem{{Label: locales.T("messageAll"), Count: &total}, {Label: locales.T("messageInProgress"), Count: &active}, {Label: locales.T("messageCompleted"), Count: &done}}
	if uikit.TransferFilters(c, locales.T("messageTransferCategory"), &q.filter, items, a.motion(c)).Changed() {
		a.saveFilePreferences(c)
	}
}

func (a *app) transferRow(c *ui.Context, task svctransfer.TaskSnapshot) {
	states := [...]uikit.TransferState{
		transferQueued: uikit.TransferQueued, transferRunning: uikit.TransferRunning,
		transferPaused: uikit.TransferPaused, transferDone: uikit.TransferDone, transferFailed: uikit.TransferFailed,
	}
	view := uikit.Transfer{
		Key: task.ID, Name: task.Entry.Name, SourcePath: task.SourcePath,
		TargetPath: svctransfer.Join(!task.SourceRemote, task.TargetPath, task.Entry.Name),
		Amount:     transferBytes(task.Transferred) + " / " + transferBytes(task.Total),
		Percent:    fmt.Sprintf("%d%%", int(transferFraction(task)*100)),
		Value:      transferFraction(task),
		State:      states[task.State], Download: task.SourceRemote, Zebra: task.ID%2 == 0,
		Speed: "0 B/s", Remaining: locales.T("messageRemaining"), Error: locales.FromText(task.ErrorText).String(),
		Motion: a.motion(c),
	}
	if task.State == transferRunning {
		view.Speed = transferBytes(int64(task.Speed)) + "/s"
		view.Remaining = transferRemaining(task.Total-task.Transferred, task.Speed)
	}
	if task.State == transferDone {
		view.Elapsed = fmt.Sprintf(locales.T("messageCompletedInS"), task.Completed.Sub(task.Started).Seconds())
		view.Completed = localizedDate(task.Completed, i18n.NoStyle, i18n.MediumStyle) + locales.T("messageCompleted2")
	}
	result := uikit.TransferRow(c, &view)
	menu := []uikit.MenuEntry{
		{ID: "reveal", Label: locales.T("messageShowInFolder"), Icon: uikit.IconFolder, OnChoose: func() { a.revealTransferredFile(c, task) }},
	}
	uikit.ContextMenuOn(c, result.Root, menu, a.motion(c))
	if result.Root.DoubleClicked() || result.Reveal {
		a.revealTransferredFile(c, task)
	}
	if result.Pause {
		a.pauseTransfer(task.ID)
	}
	if result.Resume || result.Retry {
		a.resumeTransfer(task.ID)
	}
	if result.Cancel {
		a.cancelTransfer(task.ID)
	}
}

func (a *app) transferFailureNotice(c *ui.Context, task svctransfer.TaskSnapshot) {
	taskID := task.ID
	uikit.Toast(c, uikit.ToastProps{
		ID: fmt.Sprintf("transfer-failed-%d", taskID), Title: locales.Concat(locales.Raw(task.Entry.Name), locales.Key("messageTransferFailed")), Detail: locales.FromText(task.ErrorText),
		Tone: uikit.ToneDanger, Action: locales.Key("messageRetry"), OnAction: func() {
			a.resumeTransfer(taskID)
		},
	})
}

func (a *app) pauseAllTransfers(c *ui.Context, session *fileSession) {
	if a.core == nil || session == nil {
		return
	}
	tasks := a.sessionTransferTasks(session)
	s := summarizeTaskSnapshots(tasks)
	if s.Running+s.Queued == 0 && s.Paused > 0 {
		a.core.Transfer().ResumeAll(session.restoreID)
	} else {
		a.core.Transfer().PauseAll(session.restoreID)
	}
	a.advanceTransferConflicts()
}

func transferFraction(task svctransfer.TaskSnapshot) float32 {
	if task.State == transferDone {
		return 1
	}
	if task.Total == 0 {
		return 0
	}
	return float32(min(max(float64(task.Transferred)/float64(task.Total), 0), 1))
}

func (a *app) pauseTransfer(taskID int) {
	if a.core == nil {
		return
	}
	_ = a.core.Transfer().Pause(taskID)
	a.advanceTransferConflicts()
}

func (a *app) resumeTransfer(taskID int) {
	if a.core == nil {
		return
	}
	if task, ok := a.core.Transfer().Task(taskID); ok {
		if a.siteDeletionPending(task.ProfileID) {
			return
		}
		if task.CleanupPending {
			_ = a.core.Transfer().Remove(taskID)
		} else {
			_ = a.core.Transfer().Resume(taskID)
		}
	}
	a.advanceTransferConflicts()
}

func (a *app) cancelTransfer(taskID int) {
	if a.core == nil {
		return
	}
	_ = a.core.Transfer().Remove(taskID)
	a.advanceTransferConflicts()
}

// resolveTransferConflict is core.Transfer()'s Ch3 interactive conflict resolver
// with bidirectional ctx cancellation and sync.Once decision delivery.
func (a *app) resolveTransferConflict(ctx context.Context, req svctransfer.ConflictRequest) (svctransfer.ConflictDecision, error) {
	if a.windowAtomic.Load() == nil {
		return svctransfer.ConflictDecision{Action: svctransfer.ConflictCancel}, nil
	}
	conflict := &fileConflict{
		req:   req,
		ctx:   ctx,
		reply: make(chan svctransfer.ConflictDecision, 1),
	}
	a.dispatchUI(func() {
		if ctx.Err() != nil {
			return
		}
		a.transfers.conflicts = append(a.transfers.conflicts, conflict)
		a.advanceTransferConflicts()
	})
	select {
	case decision := <-conflict.reply:
		return decision, nil
	case <-ctx.Done():
		a.dispatchUI(a.advanceTransferConflicts)
		return svctransfer.ConflictDecision{}, ctx.Err()
	}
}

func (a *app) advanceTransferConflicts() {
	q := &a.transfers
	session := a.activeTransferSession()
	if a.files.conflict != nil && (session == nil || a.files.conflict.req.ViewID != session.restoreID) {
		a.files.conflict = nil
	}
	q.conflicts = slices.DeleteFunc(q.conflicts, func(conflict *fileConflict) bool {
		if conflict.ctx == nil || conflict.ctx.Err() != nil {
			if a.files.conflict == conflict {
				a.files.conflict = nil
			}
			return true
		}
		return false
	})
	if session != nil && a.files.dialog == nil && a.files.conflict == nil {
		for _, conflict := range q.conflicts {
			if conflict.req.ViewID == session.restoreID {
				a.files.conflict = conflict
				break
			}
		}
	}
}

func (a *app) cancelFileConflict() {
	conflict := a.files.conflict
	if conflict == nil {
		return
	}
	conflict.respond(svctransfer.ConflictDecision{Action: svctransfer.ConflictCancel})
	a.transfers.conflicts = slices.DeleteFunc(a.transfers.conflicts, func(candidate *fileConflict) bool {
		return candidate == conflict || candidate.req.BatchID == conflict.req.BatchID
	})
	a.files.conflict = nil
	a.advanceTransferConflicts()
}

func (a *app) cancelAllFileConflicts() {
	for _, conflict := range a.transfers.conflicts {
		conflict.respond(svctransfer.ConflictDecision{Action: svctransfer.ConflictCancel})
	}
	a.transfers.conflicts = nil
	a.files.conflict = nil
}
