package filesview

import (
	"errors"
	"fmt"
	"slices"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type transferDockState struct {
	collapsed    bool
	filter       int
	dockScroll   ui.ScrollState
	dockHeight   float32
	dockResizing bool
}

type fileConflict struct {
	app.ConflictPrompt
	applyAll bool
	choice   app.ConflictAction
}

func transferFraction(task app.TransferTask) float32 {
	if task.State == app.TransferDone {
		return 1
	}
	if task.Total == 0 {
		return 0
	}
	return float32(min(max(float64(task.Transferred)/float64(task.Total), 0), 1))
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

func (v *View) activeTransferSession() *fileSession {
	if !v.isFilesSectionActive() {
		return nil
	}
	return v.currentSession()
}

func (v *View) sessionTransferTasks(session *fileSession) []app.TransferTask {
	if session == nil || v.deps.App == nil || session.restoreID == "" {
		return nil
	}
	return v.deps.App.ViewTransfers(session.restoreID)
}

func (v *View) detachedTransferCount() int {
	if v.deps.App == nil {
		return 0
	}
	return v.deps.App.DetachedTransfers(v.ActiveViewIDs())
}

// HasDetachedTransfers reports whether persisted desktop transfers exist whose
// owning file tab is currently closed.
func (v *View) HasDetachedTransfers() bool {
	return v.detachedTransferCount() > 0
}

func (v *View) sessionByRestoreID(restoreID string) *fileSession {
	if restoreID == "" {
		return nil
	}
	for _, s := range v.sessions {
		if s.restoreID == restoreID {
			return s
		}
	}
	return nil
}

func (v *View) sessionFromSpec(spec app.TransferSession) *fileSession {
	ep := profile.CloneEndpoint(spec.Endpoint)
	profile.InitializeEndpoint(&ep)
	profileID := ""
	if v.deps.App != nil {
		profileID = v.deps.App.TransferHost(spec)
	}
	temporary := spec.Temporary || profileID == ""
	var group *fileConnectionGroup
	if !isFTPProtocol(ep.Protocol) {
		if spec.ConnectionID != "" {
			for _, existing := range v.allConnectionGroups() {
				if existing.ID == spec.ConnectionID {
					group = existing
					break
				}
			}
		}
		if group == nil {
			group = v.newConnectionGroup(ep)
			if spec.ConnectionID != "" {
				group.ID = spec.ConnectionID
			}
		}
	}
	session := v.newFileSession(profileID, ep, temporary, group, "")
	if spec.RestoreID != "" {
		session.restoreID = spec.RestoreID
	}
	session.gatewayScope = spec.GatewayScope
	if spec.LocalDir != "" {
		session.local.path, session.local.history = spec.LocalDir, []string{spec.LocalDir}
		session.local.historyIndex = 0
	}
	if spec.RemoteDir != "" {
		session.remote.path, session.remote.history = spec.RemoteDir, []string{spec.RemoteDir}
		session.remote.historyIndex = 0
	}
	return session
}

func (v *View) allConnectionGroups() []*fileConnectionGroup {
	seen := map[*fileConnectionGroup]struct{}{}
	for _, s := range v.sessions {
		if s != nil && s.connection != nil {
			seen[s.connection] = struct{}{}
		}
	}
	for _, s := range v.closedTabs {
		if s != nil && s.connection != nil {
			seen[s.connection] = struct{}{}
		}
	}
	out := make([]*fileConnectionGroup, 0, len(seen))
	for g := range seen {
		out = append(out, g)
	}
	return out
}

func (v *View) transferSessionSpec(session *fileSession) app.TransferSession {
	groupID := ""
	if session.connection != nil {
		groupID = session.connection.ID
	}
	return app.TransferSession{
		ProfileID:    session.endpoint.ID,
		ViewID:       session.restoreID,
		RestoreID:    session.restoreID,
		GatewayScope: session.gatewayScope,
		Endpoint:     profile.CloneEndpoint(session.endpoint),
		LocalDir:     session.local.path,
		RemoteDir:    session.remote.path,
		Temporary:    session.temporary,
		ConnectionID: groupID,
	}
}

func sameTransferViewSpec(view *fileSession, spec app.TransferSession) bool {
	if view == nil {
		return false
	}
	groupID := ""
	if view.connection != nil {
		groupID = view.connection.ID
	}
	return app.SameTransferSession(app.TransferSession{Endpoint: view.endpoint, ConnectionID: groupID, RestoreID: view.restoreID}, spec)
}

func (v *View) reattachSessionTransfers(session *fileSession) {
	if v.deps.App == nil || session == nil || session.restoreID == "" {
		return
	}
	v.deps.App.ReattachTransfers(session.restoreID)
}

// RecoverTransferTabs reopens file tabs for detached desktop transfers in tasks
// without automatically connecting or resuming paused transfers.
func (v *View) RecoverTransferTabs(tasks []app.TransferTask) {
	if v == nil || v.deps.App == nil {
		return
	}
	activeViews := v.ActiveViewIDs()
	recovered := map[string]*fileSession{}
	attachIDs := map[string][]int{}
	var first *fileSession
	for _, task := range tasks {
		if task.Owner != app.OwnerDesktop {
			continue
		}
		if task.ViewID != "" && activeViews[task.ViewID] {
			if first == nil {
				first = v.sessionByRestoreID(task.ViewID)
			}
			continue
		}
		key := task.RestoreID
		session := v.sessionByRestoreID(key)
		if session == nil && key != "" {
			session = recovered[key]
		}
		if session == nil && key != "" {
			for _, closed := range v.closedTabs {
				if closed != nil && closed.restoreID == key {
					session = closed
					break
				}
			}
		}
		if session == nil {
			session = v.sessionFromSpec(task.Session)
			if session.restoreID == "" {
				session.restoreID = profile.NewID()
			}
		}
		if !slices.Contains(v.sessions, session) {
			v.sessions = append(v.sessions, session)
		}
		recovered[session.restoreID] = session
		attachIDs[session.restoreID] = append(attachIDs[session.restoreID], task.ID)
		if first == nil {
			first = session
		}
	}
	for viewID, ids := range attachIDs {
		v.deps.App.AttachTransfers(ids, viewID)
	}
	v.notifyActiveViewsChanged()
	if first == nil {
		return
	}
	v.closedTabs = slices.DeleteFunc(v.closedTabs, func(closed *fileSession) bool {
		return slices.Contains(v.sessions, closed)
	})
	v.transfers.filter, v.transfers.collapsed = 0, false
	if v.deps.Host != nil {
		v.deps.Host.SwitchSection(host.SectionFiles)
	}
	v.ActivateTab(slices.Index(v.sessions, first))
	v.saveFilePreferences()
	v.notifyWorkspaceChanged()
}

func (v *View) requestFileTransfer(drag fileDrag, target *filePaneState, directory string) {
	if drag.remote == target.remote || len(drag.entries) == 0 || (!target.remote && directory == app.LocalDrivesPath) {
		return
	}
	v.enqueueFiles(drag.session, drag.remote, slices.Clone(drag.entries), directory)
}

func (v *View) enqueueFiles(session *fileSession, sourceRemote bool, entries []fileEntry, targetPath string) {
	if v.deps.App == nil {
		v.showPersistenceToast(locales.Key("messageUnableToSaveTransferHistory"), locales.Err("messageTheTransferHistoryDirectoryIsUnavailable"))
		return
	}
	skipped, err := v.deps.App.EnqueueFiles(v.lifetimeCtx(), v.transferSessionSpec(session), sourceRemote, fileItems(entries), targetPath)
	for _, file := range skipped {
		v.showToast(host.Toast{ID: "transfer-invalid-name", Tone: uikit.ToneDanger, TitleText: locales.Key(string(file.Reason)), DetailText: locales.Raw(file.Name)})
	}
	if errors.Is(err, app.ErrSiteDeletionInProgress) {
		v.showToast(host.Toast{ID: "site-deleting", Tone: uikit.ToneNeutral, TitleText: locales.Key("sessionDeleting")})
		return
	}
	v.showPersistenceToast(locales.Key("messageUnableToSaveTransferHistory"), err)
}

func (v *View) showPersistenceToast(title locales.Text, err error) {
	if err == nil {
		return
	}
	v.showToast(host.Toast{
		ID:         "database-write-error",
		Tone:       uikit.ToneDanger,
		TitleText:  title,
		DetailText: locales.ErrorText(err),
	})
}

func (v *View) tickTransfers() {
	if v.deps.App == nil {
		return
	}
	snap := v.deps.App.Transfers()
	if snap.WriteErr != nil {
		msg := snap.WriteErr.Error()
		if msg != v.lastTransferWriteErr {
			v.lastTransferWriteErr = msg
			v.showPersistenceToast(locales.Key("messageUnableToSaveTransferHistory"), snap.WriteErr)
		}
	} else {
		v.lastTransferWriteErr = ""
	}
	session := v.activeTransferSession()
	if session == nil {
		return
	}
	for _, task := range snap.Tasks {
		if task.FailureNotice && task.Owner == app.OwnerDesktop && task.ViewID == session.restoreID {
			v.deps.App.AcknowledgeTransferFailure(task.ID)
			v.transferFailureNotice(task)
		}
	}
}

func (v *View) completeTransfer(task app.TransferTask) {
	session := v.sessionByRestoreID(task.ViewID)
	if session == nil || (!task.SourceRemote && !sameTransferViewSpec(session, task.Session)) {
		return
	}
	pane, run := session.remote, session.runtime
	if task.SourceRemote {
		pane, run = session.local, session.localRuntime
	}
	if pane.remote && session.state != connConnected {
		return
	}
	if pane.loading && run != nil {
		if run.listing {
			if run.refreshTargets == nil {
				run.refreshTargets = make(map[string]struct{})
			}
			run.refreshTargets[task.TargetPath] = struct{}{}
		}
		return
	}
	if pane.path == task.TargetPath {
		v.refreshPane(session, pane)
	}
}

func (v *View) revealTransferredFile(task app.TransferTask) {
	if task.SourceRemote {
		ctx := v.lifetimeCtx()
		v.goWorker(func() {
			location, statErr := app.LocalTransferLocation(task)
			if ctx.Err() != nil {
				return
			}
			v.runOnUI(func() {
				if statErr != nil {
					v.showToast(host.Toast{
						ID:         "transfer-reveal-error",
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("messageUnableToLocateFile"),
						DetailText: locales.ErrorText(statErr),
					})
					v.markDirty()
					return
				}
				v.showInFolder(location)
			})
		})
		return
	}
	session := v.sessionByRestoreID(task.ViewID)
	if !sameTransferViewSpec(session, task.Session) {
		session = nil
	}
	index := slices.Index(v.sessions, session)
	if session == nil {
		session = v.sessionFromSpec(task.Session)
		session.restoreID = profile.NewID()
		v.sessions = append(v.sessions, session)
		v.notifyActiveViewsChanged()
		index = len(v.sessions) - 1
	}
	// A separate destination browser does not acquire this task's ownership.
	if v.deps.Host != nil {
		v.deps.Host.SwitchSection(host.SectionFiles)
	}
	v.active = index
	if session.state != connConnected && session.state != connConnecting {
		v.startSession(session, false)
	}
	pane := session.remote
	pane.reveal = app.JoinFilePath(pane.remote, task.TargetPath, task.Entry.Name)
	pane.query = ""
	v.activeRemote = pane.remote
	v.queueDirectory(session, pane, fileNavigation{path: task.TargetPath, historyIndex: -1})
	pane.focus.Focus()
	v.notifyWorkspaceChanged()
	v.markDirty()
}

func (v *View) renderTransferDock(c *ui.Context, maxHeight float32) {
	t, q := v.theme(), &v.transfers

	session := v.activeTransferSession()
	tasks := v.sessionTransferTasks(session)
	dock := uikit.TransferDock(c).Key(session)
	rows := filteredTransfers(tasks, q.filter)
	scroll := &q.dockScroll
	if session != nil {
		scroll = &session.transferScroll
	}
	rowsTarget := float32(1)
	if q.collapsed {
		rowsTarget = 0
	}
	rowsShown := dock.AnimateTo("rows", rowsTarget, v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}))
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
			v.renderTransferHeader(c, session, tasks)
			if !q.collapsed {
				// Only the inert exit copy remains while the dock closes.
				list := ui.Local(dock, "transfer-list-state", func() ui.ListState { return ui.ListState{KeepOffset: true} })
				scroller := ui.List(c.Key("transfer-rows"), list, max(1, len(rows))).Grow(1).MinHeight(0).TrackScroll(scroll).
					Transition(ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{}}).
					ItemKey(func(index int) any {
						if len(rows) == 0 {
							return "empty"
						}
						return rows[index].ID
					}).Rows(func(row ui.ListRow) {
					if len(rows) != 0 {
						v.renderTransferRow(row.Context, rows[row.Index])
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
			v.saveFilePreferences()
		}
		if divider.DoubleClicked() {
			q.dockHeight = 0
			v.saveFilePreferences()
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
			v.saveFilePreferences()
		}
		divider.Range(float64(minHeight), float64(maxHeight), float64(height))
		if divider.Hovered() || dragging || divider.FocusVisible() {
			uikit.TransferDockGrip(c, divider, dragging)
		}
	})
}

func filteredTransfers(tasks []app.TransferTask, filter int) []app.TransferTask {
	rows := make([]app.TransferTask, 0, len(tasks))
	for _, task := range tasks {
		if filter == 1 && (task.State == app.TransferDone || task.State == app.TransferFailed) {
			continue
		}
		if filter == 2 && task.State != app.TransferDone {
			continue
		}
		rows = append(rows, task)
	}
	return rows
}

func (v *View) renderTransferHeader(c *ui.Context, session *fileSession, tasks []app.TransferTask) {
	t, q := v.theme(), &v.transfers
	s := app.SummarizeTransfers(tasks)
	header := uikit.TransferHeader(c)
	compact := header.Bounds().W < t.Size.FileCompactWidth
	header.Children(func() {
		uikit.TransferHeaderTitle(c, locales.T("messageTransfers"), uikit.IconSVG(uikit.IconFiles))
		v.renderTransferFilters(c, s, len(tasks))
		ui.Spacer(c)
		if count := v.detachedTransferCount(); count > 0 {
			button := uikit.Button(c, locales.Named("transferRecoverCount", "count", count), uikit.ButtonProps{
				Variant: uikit.ButtonPlain, Size: uikit.SizeSm,
			}).Key("recover-transfers").Shrink(0)
			uikit.Tip(c, button, locales.T("messageReopenTheTransferSTabWithoutConnectingOrResumingTheTransfer"))
			button.OnClick(func() {
				if v.deps.App != nil {
					v.RecoverTransferTabs(v.deps.App.Transfers().Tasks)
				}
			})
		} else if !compact {
			uikit.TransferHeaderSummary(
				c,
				locales.T("messageTotalSpeed")+transferBytes(int64(s.Speed))+"/s · "+transferRemaining(s.Total-s.Bytes, s.Speed),
			)
		}
		pauseIcon, pauseLabel := uikit.IconSVG(uikit.IconPause), locales.T("messagePauseAll")
		if s.Running+s.Queued == 0 && s.Paused > 0 {
			pauseIcon, pauseLabel = uikit.IconSVG(uikit.IconPlay), locales.T("messageResumeAll")
		}
		uikit.TransferAction(c, "pause-all", pauseLabel, pauseIcon, s.Running+s.Queued+s.Paused == 0).
			OnClick(func() { v.pauseAllTransfers(session) })
		uikit.TransferAction(c, "clear-done", locales.T("messageClearCompleted"), uikit.IconSVG(uikit.IconTrash), s.Done == 0).OnClick(func() {
			if v.deps.App != nil && session != nil {
				v.deps.App.ClearFinishedTransfers(session.restoreID)
			}
		})
		label := locales.T("messageCollapseTransferList")
		if q.collapsed {
			label = locales.T("messageExpandTransferList")
		}
		button := uikit.TransferAction(c, "toggle-dock", label, uikit.IconSVG(uikit.IconChevronDown), false).Expanded(!q.collapsed)
		rotation := float32(0)
		if q.collapsed {
			rotation = 180
		}
		button.AnimatePose(ui.Pose{Rotate: rotation}, v.positionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Smooth)}))
		button.OnClick(func() {
			q.collapsed = !q.collapsed
			v.saveFilePreferences()
		})
	})
}

func (v *View) renderTransferFilters(c *ui.Context, summary app.TransferSummary, total int) {
	q := &v.transfers
	active, done := summary.Running+summary.Queued+summary.Paused, summary.Done
	items := []uikit.SegItem{
		{Label: locales.T("messageAll"), Count: &total},
		{Label: locales.T("messageInProgress"), Count: &active},
		{Label: locales.T("messageCompleted"), Count: &done},
	}
	if uikit.TransferFilters(c, locales.T("messageTransferCategory"), &q.filter, items, v.motion(c)).Changed() {
		v.saveFilePreferences()
	}
}

func (v *View) renderTransferRow(c *ui.Context, task app.TransferTask) {
	states := [...]uikit.TransferState{
		app.TransferQueued:  uikit.TransferQueued,
		app.TransferRunning: uikit.TransferRunning,
		app.TransferPaused:  uikit.TransferPaused,
		app.TransferDone:    uikit.TransferDone,
		app.TransferFailed:  uikit.TransferFailed,
	}
	rowView := uikit.Transfer{
		Key:        task.ID,
		Name:       task.Entry.Name,
		SourcePath: task.SourcePath,
		TargetPath: app.JoinFilePath(!task.SourceRemote, task.TargetPath, task.Entry.Name),
		Amount:     transferBytes(task.Transferred) + " / " + transferBytes(task.Total),
		Percent:    fmt.Sprintf("%d%%", int(transferFraction(task)*100)),
		Value:      transferFraction(task),
		State:      states[task.State],
		Download:   task.SourceRemote,
		Zebra:      task.ID%2 == 0,
		Speed:      "0 B/s",
		Remaining:  locales.T("messageRemaining"),
		Error:      locales.FromText(task.ErrorText).String(),
		Motion:     v.motion(c),
	}
	if task.State == app.TransferRunning {
		rowView.Speed = transferBytes(int64(task.Speed)) + "/s"
		rowView.Remaining = transferRemaining(task.Total-task.Transferred, task.Speed)
	}
	if task.State == app.TransferDone {
		rowView.Elapsed = fmt.Sprintf(locales.T("messageCompletedInS"), task.Completed.Sub(task.Started).Seconds())
		rowView.Completed = v.localizedDate(task.Completed, i18n.NoStyle, i18n.MediumStyle) + locales.T("messageCompleted2")
	}
	result := uikit.TransferRow(c, &rowView)
	menu := []uikit.MenuEntry{
		{ID: "reveal", Label: locales.T("messageShowInFolder"), Icon: uikit.IconFolder, OnChoose: func() { v.revealTransferredFile(task) }},
	}
	uikit.ContextMenuOn(c, result.Root, menu, v.motion(c))
	if result.Root.DoubleClicked() || result.Reveal {
		v.revealTransferredFile(task)
	}
	if result.Pause {
		v.pauseTransfer(task.ID)
	}
	if result.Resume || result.Retry {
		v.resumeTransfer(task.ID)
	}
	if result.Cancel {
		v.cancelTransfer(task.ID)
	}
}

func (v *View) transferFailureNotice(task app.TransferTask) {
	taskID := task.ID
	v.showToast(host.Toast{
		ID:         fmt.Sprintf("transfer-failed-%d", taskID),
		TitleText:  locales.Concat(locales.Raw(task.Entry.Name), locales.Key("messageTransferFailed")),
		DetailText: locales.FromText(task.ErrorText),
		Tone:       uikit.ToneDanger,
		ActionText: locales.Key("messageRetry"),
		OnAction: func() {
			v.resumeTransfer(taskID)
		},
	})
}

func (v *View) pauseAllTransfers(session *fileSession) {
	if v.deps.App == nil || session == nil {
		return
	}
	tasks := v.sessionTransferTasks(session)
	s := app.SummarizeTransfers(tasks)
	if s.Running+s.Queued == 0 && s.Paused > 0 {
		v.deps.App.ResumeTransfers(session.restoreID)
	} else {
		v.deps.App.PauseTransfers(session.restoreID)
	}
}

func (v *View) pauseTransfer(taskID int) {
	if v.deps.App == nil {
		return
	}
	_ = v.deps.App.PauseTransfer(taskID)
}

func (v *View) resumeTransfer(taskID int) {
	if v.deps.App == nil {
		return
	}
	_ = v.deps.App.ResumeTransfer(taskID)
}

func (v *View) cancelTransfer(taskID int) {
	if v.deps.App == nil {
		return
	}
	_ = v.deps.App.RemoveTransfer(taskID)
}

func (v *View) currentConflict() *fileConflict {
	if v.deps.Conflicts == nil || v.dialog != nil {
		return nil
	}
	session := v.activeTransferSession()
	if session == nil || session.restoreID == "" {
		return nil
	}
	prompt, ok := v.deps.Conflicts.Next(v.deps.App, session.restoreID)
	if !ok {
		v.activeConflict = nil
		return nil
	}
	if v.activeConflict == nil || v.activeConflict.ID != prompt.ID {
		v.activeConflict = &fileConflict{ConflictPrompt: prompt}
	}
	return v.activeConflict
}

func (v *View) answerConflict(conflict *fileConflict) {
	v.deps.Conflicts.Answer(conflict.ID, app.ConflictDecision{
		Action: conflict.choice, ApplyAll: conflict.applyAll,
	})
	v.markDirty()
}
