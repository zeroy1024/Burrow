package desktop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/persistence"
	"github.com/zeroy1024/Burrow/internal/profile"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type transferTask = transfer.Task[fileSession]
type transferState = transfer.State
type transferSummary = transfer.Summary

const (
	transferQueued  = transfer.Queued
	transferRunning = transfer.Running
	transferPaused  = transfer.Paused
	transferDone    = transfer.Done
	transferFailed  = transfer.Failed
)

type transferQueueState struct {
	transfer.Queue[fileSession]
	persistenceRevision uint64

	collapsed    bool
	filter       int
	displaySpeed float64
	dockScroll   ui.ScrollState
	dockHeight   float32
	dockResizing bool
	conflicts    []*fileConflict

	storing  bool
	quitDone []func(error)
}

var (
	transferUpIcon    = uikit.IconSVG(uikit.IconUpload)
	transferPauseIcon = uikit.IconSVG(uikit.IconPause)
	transferPlayIcon  = uikit.IconSVG(uikit.IconPlay)
	transferTrashIcon = uikit.IconSVG(uikit.IconTrash)
)

func (q *transferQueueState) summary() transferSummary {
	return transfer.Summarize(q.Tasks)
}

func (a *app) activeTransferSession() *fileSession {
	if a.activeSection() != sectionFiles {
		return nil
	}
	return a.currentFileSession()
}

func (q *transferQueueState) sessionTasks(session *fileSession) []*transferTask {
	tasks := []*transferTask{}
	if session == nil {
		return tasks
	}
	for _, task := range q.Tasks {
		if task.View == session {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func (a *app) detachedTransferCount() int {
	count := 0
	for _, task := range a.transfers.Tasks {
		if !slices.Contains(a.fileSessions, task.View) {
			count++
		}
	}
	return count
}

func (a *app) recoverTransferTabs(c *ui.Context, tasks []*transferTask) {
	recovered := map[string]*fileSession{}
	var first *fileSession
	for _, task := range tasks {
		if slices.Contains(a.fileSessions, task.View) {
			continue
		}
		snapshot := task.Session
		view := task.View
		if view == nil {
			view = recovered[snapshot.restoreID]
			if view == nil {
				view = a.snapshotTransferSession(snapshot)
				if view.restoreID == "" {
					view.restoreID = newSessionID()
				}
			}
		}
		if !slices.Contains(a.fileSessions, view) {
			a.fileSessions = append(a.fileSessions, view)
		}
		// Keep every private endpoint snapshot, while persisting the recovered
		// tab identity for all batches that belonged to the same original tab.
		recovered[view.restoreID] = view
		task.View, snapshot.restoreID = view, view.restoreID
		if first == nil {
			first = view
		}
	}
	if first == nil {
		if len(tasks) == 0 {
			return
		}
		first = tasks[0].View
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
	if a.siteDeletionPending(session.endpoint.session.ID) {
		uikit.Notify(c, "site-deleting", locales.Fn("sessionDeleting"))
		return
	}
	var snapshot *fileSession
	var batch *transferBatch
	for _, entry := range entries {
		sourcePath := entry.path
		if sourcePath == "" {
			pane := session.local
			if sourceRemote {
				pane = session.remote
			}
			sourcePath = transfer.Join(sourceRemote, pane.path, entry.name)
		}
		if !transfer.SafeName(entry.name) || !transfer.ValidPaths(sourcePath, targetPath) {
			title := locales.Fn("messageTheFilenameCannotBeSafelyUsedInTheDestinationPath")
			if !transfer.ValidPaths(sourcePath, targetPath) {
				title = locales.Fn("messageTransferPathEncodingInvalid")
			}
			uikit.Toast(c, uikit.ToastProps{ID: "transfer-invalid-name", Tone: uikit.ToneDanger,
				Title: locales.Deferred(title), Detail: locales.Raw(entry.name)})
			continue
		}
		if snapshot == nil {
			snapshot = a.snapshotTransferSession(session)
			batch = a.transfers.NewBatch(transfer.ParsePolicy(a.prefs.ConflictPolicy))
		}
		task := &transferTask{
			Session: snapshot, View: session, SourceRemote: sourceRemote, SourcePath: sourcePath, TargetPath: targetPath,
			Entry: fileclient.Entry{
				Name: entry.name, Size: entry.size, Directory: entry.dir, Symlink: entry.symlink,
				Modified: entry.modified, Owner: entry.owner, Permissions: entry.permissions,
			},
		}
		a.transfers.Enqueue(task, batch)
	}
	a.persistTransfers()
	a.scheduleTransfers()
}

func (a *app) tickTransfers(c *ui.Context) {
	a.advanceTransferConflicts()
	session := a.activeTransferSession()
	for _, task := range a.transfers.Tasks {
		if task.FailureNotice && session != nil && task.View == session {
			task.FailureNotice = false
			a.transferFailureNotice(c, task)
		}
	}
	a.scheduleTransfers()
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
	tasks := q.sessionTasks(session)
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

func (a *app) filteredTransfers(tasks []*transferTask) []*transferTask {
	q := &a.transfers
	rows := []*transferTask{}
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

func (a *app) transferHeader(c *ui.Context, session *fileSession, tasks []*transferTask) {
	t, q := theme.Current(), &a.transfers
	s := transfer.Summarize(tasks)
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
			button.OnClick(func() { a.recoverTransferTabs(c, q.Tasks) })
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
			q.Tasks = slices.DeleteFunc(q.Tasks, func(task *transferTask) bool {
				return session != nil && task.View == session && task.State == transferDone
			})
			a.persistTransfers()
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

func (a *app) transferRow(c *ui.Context, task *transferTask) {
	states := [...]uikit.TransferState{
		transferQueued: uikit.TransferQueued, transferRunning: uikit.TransferRunning,
		transferPaused: uikit.TransferPaused, transferDone: uikit.TransferDone, transferFailed: uikit.TransferFailed,
	}
	view := uikit.Transfer{
		Key: task.ID, Name: task.Entry.Name, SourcePath: task.SourcePath,
		TargetPath: transfer.Join(!task.SourceRemote, task.TargetPath, task.Entry.Name),
		Amount:     transferBytes(task.Transferred) + " / " + transferBytes(task.Total),
		Percent:    fmt.Sprintf("%d%%", int(transferFraction(task)*100)),
		Value:      transferFraction(task),
		State:      states[task.State], Download: task.SourceRemote, Zebra: task.ID%2 == 0,
		Speed: "0 B/s", Remaining: locales.T("messageRemaining"), Error: task.ErrorText.String(),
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
	menu := []uikit.MenuEntry{}
	menu = append(menu, uikit.MenuEntry{ID: "reveal", Label: locales.T("messageShowInFolder"), Icon: uikit.IconFolder, OnChoose: func() { a.revealTransferredFile(c, task) }})
	uikit.ContextMenuOn(c, result.Root, menu, a.motion(c))
	if result.Root.DoubleClicked() || result.Reveal {
		a.revealTransferredFile(c, task)
	}
	if result.Pause {
		a.pauseTransfer(task)
	}
	if result.Resume || result.Retry {
		a.resumeTransfer(task)
	}
	if result.Cancel {
		a.cancelTransfer(task)
	}
}

func (a *app) transferFailureNotice(c *ui.Context, task *transferTask) {
	uikit.Toast(c, uikit.ToastProps{
		ID: fmt.Sprintf("transfer-failed-%d", task.ID), Title: locales.Concat(locales.Raw(task.Entry.Name), locales.Key("messageTransferFailed")), Detail: locales.FromText(task.ErrorText),
		Tone: uikit.ToneDanger, Action: locales.Key("messageRetry"), OnAction: func() {
			if !slices.Contains(a.transfers.Tasks, task) {
				return
			}
			a.resumeTransfer(task)
		},
	})
}

func (a *app) pauseAllTransfers(c *ui.Context, session *fileSession) {
	tasks := a.transfers.sessionTasks(session)
	s := transfer.Summarize(tasks)
	resume := s.Running+s.Queued == 0 && s.Paused > 0
	changed := false
	for _, task := range tasks {
		if resume && task.State == transferPaused {
			if a.resumeTask(task) {
				changed = true
			}
		} else if !resume && (task.State == transferRunning || task.State == transferQueued) {
			if a.pauseTask(task) {
				changed = true
			}
		}
	}
	if changed {
		a.advanceTransferConflicts()
		a.persistTransfers()
	}
	a.scheduleTransfers()
}

type transferRun = transfer.Run
type transferJob = transfer.Job
type transferBatch = transfer.Batch
type transferNode = transfer.Node
type transferLocks = transfer.Locks
type transferClientResult = transfer.ClientResult
type mcpTransferOwner = transfer.MCPOwner

type transferConflictChoice struct {
	choice   int
	applyAll bool
}

func transferFraction(task *transferTask) float32 {
	if task.State == transferDone {
		return 1
	}
	if task.Total == 0 {
		return 0
	}
	return float32(min(max(float64(task.Transferred)/float64(task.Total), 0), 1))
}

func (a *app) scheduleTransfers() {
	if !a.businessReady() || a.ctx == nil || a.ctx.Err() != nil {
		return
	}
	a.transfers.Schedule(a.prefs.TransferParallel, a.store != nil, func(s *fileSession) bool {
		return s.endpoint.protocol == "ftp" && s.endpoint.session.Auth != "anonymous" && s.ftpSecret == ""
	}, a.startTransfer)
}

func (a *app) startTransfer(task *transferTask, cleanup bool) {
	base := a.ctx
	if task.MCP != nil {
		base = mcpserver.WithOperation(base, task.MCP.OperationID, task.ID)
	}
	run := task.Begin(base, cleanup)
	ctx := run.Context
	job := task.Job
	run.Journal = func() error { return a.journalTransfer(task.ID, run, job) }
	run.JournalNode = func(node *transferNode) error { return a.journalTransferNode(task.ID, run, job, node) }
	a.persistTransfers()
	if !cleanup {
		a.mcpTransferChanged(task, nil)
	}
	if job.DestinationKey == "" {
		job.DestinationKey = "local"
		if !job.SourceRemote {
			h := task.Session.endpoint
			job.DestinationKey = fmt.Sprintf("%q/%q/%q/%d", h.protocol, h.user, strings.ToLower(h.address), h.port)
		}
	}
	a.bindTransferEvents(task, run)
	var wrapSource func(fileclient.Client) fileclient.Client
	if task.MCP != nil && !cleanup {
		wrapSource = func(c fileclient.Client) fileclient.Client { return a.mcpBackend.sourceClient(task, c) }
	}
	locks := &a.transfers.Locks
	// Start the worker before requesting a client: context cancellation must
	// release it even if an application-exit UI callback is never delivered.
	a.sshWorkers.Go(func() {
		var err error
		if task.MCP != nil && !cleanup {
			err = a.mcpBackend.preflightTransfer(ctx, task)
			if err == nil {
				a.window.Update(func() {
					if ctx.Err() != nil || task.Run != run {
						return
					}
					if !a.mcpBackend.service.Accepting() {
						run.AwaitingClient = false
						run.Ready <- transferClientResult{Err: locales.Err("messageMcpServiceStopped")}
						return
					}
					a.requestTransferClient(task, run)
				})
			}
		}
		if err == nil {
			err = run.Work(job, locks, cleanup, wrapSource)
		}
		if journalErr := run.Journal(); journalErr != nil {
			err = errors.Join(err, locales.Errf("messageSaveTransferCheckpoint", journalErr))
		}
		if a.ctx.Err() != nil {
			return
		}
		a.window.Update(func() { a.finishTransfer(task, run, cleanup, err) })
	})
	if cleanup && job.SourceRemote {
		run.AwaitingClient = false
		return
	}
	if task.MCP != nil && !cleanup {
		return
	}
	a.requestTransferClient(task, run)
}

func (a *app) requestTransferClient(task *transferTask, run *transferRun) {
	ctx := run.Context
	if task.Session.endpoint.protocol == "ftp" && task.Session.ftpSecret == "" && sameTransferView(task.View, task.Session) {
		task.Session.ftpSecret = task.View.ftpSecret
	}
	run.Request = a.openFileClient(ctx, task.Session, func(client fileclient.Client, err error) {
		if ctx.Err() != nil {
			if client != nil {
				client.Close()
			}
			return
		}
		run.AwaitingClient = false
		run.Ready <- transferClientResult{Client: client, Err: err}
		a.scheduleTransfers()
	})
}

// A browser's explicit reconnect may adopt edited saved settings. Jobs retain
// this private snapshot and the original shared transport group independently.
func (a *app) snapshotTransferSession(view *fileSession) *fileSession {
	snapshot := a.newFileSession(view.host, view.endpoint, view.temporary, view.connection)
	snapshot.restoreID = view.restoreID
	snapshot.gatewayScope = view.gatewayScope
	snapshot.ftpSecret = view.ftpSecret
	snapshot.local.path, snapshot.remote.path = view.local.path, view.remote.path
	snapshot.local.history, snapshot.remote.history = slices.Clone(view.local.history), slices.Clone(view.remote.history)
	snapshot.local.historyIndex, snapshot.remote.historyIndex = view.local.historyIndex, view.remote.historyIndex
	return snapshot
}

func sameTransferView(view, snapshot *fileSession) bool {
	if view == nil {
		return false
	}
	one, two := view.endpoint, snapshot.endpoint
	if one.address != two.address || one.port != two.port || one.user != two.user || one.protocol != two.protocol ||
		one.session.ID != two.session.ID || one.session.Auth != two.session.Auth || one.session.KeyID != two.session.KeyID ||
		one.session.PasswordSaved != two.session.PasswordSaved || one.session.PasswordRevision != two.session.PasswordRevision || !one.session.UpdatedAt.Equal(two.session.UpdatedAt) {
		return false
	}
	if (one.session.Files == nil) != (two.session.Files == nil) ||
		one.session.Files != nil && *one.session.Files != *two.session.Files {
		return false
	}
	if !profile.SameRoute(one.session.GatewayRoute, two.session.GatewayRoute) {
		return false
	}
	return one.protocol == "ftp" || view.connection == snapshot.connection
}

func (a *app) finishTransfer(task *transferTask, run *transferRun, cleanup bool, err error) {
	if task.Run != run {
		return
	}
	if a.transfers.Finish(task, run, cleanup, err) {
		a.completeFileTransfer(task)
	}
	a.transfers.displaySpeed = a.transfers.summary().Speed
	a.advanceTransferConflicts()
	setMCPTransferOutcome(task, err)
	a.mcpTransferChanged(task, err)
	if task.MCP != nil && task.State == transferDone {
		a.transfers.Tasks = slices.DeleteFunc(a.transfers.Tasks, func(t *transferTask) bool { return t == task })
	}
	a.persistTransfers()
	a.scheduleTransfers()
	a.finishTransferQuitIfReady()
	a.advanceSiteDeletion()
}

func (a *app) pauseTask(task *transferTask) bool {
	if !task.Pause() {
		return false
	}
	a.transfers.displaySpeed = a.transfers.summary().Speed
	a.mcpTransferChanged(task, nil)
	return true
}

func (a *app) pauseTransfer(task *transferTask) {
	if !a.pauseTask(task) {
		return
	}
	a.advanceTransferConflicts()
	a.persistTransfers()
}

func (a *app) resumeTask(task *transferTask) bool {
	if a.transfers.Quitting || a.siteDeletionPending(task.Session.endpoint.session.ID) {
		return false
	}
	if task.CleanupPending {
		return a.cancelTask(task)
	}
	if task.MCP != nil && (a.mcpBackend == nil || !a.mcpBackend.service.Accepting()) {
		a.persistenceNotice(locales.Fn("messageMcpUnavailable"), locales.Err("messageTheMcpServiceIsOffThisTaskCannotBeResumed"))
		return false
	}
	if !task.Resume() {
		return false
	}
	a.mcpTransferChanged(task, nil)
	return true
}

func (a *app) resumeTransfer(task *transferTask) {
	if !a.resumeTask(task) {
		return
	}
	a.advanceTransferConflicts()
	a.persistTransfers()
	a.scheduleTransfers()
}

func (a *app) cancelTask(task *transferTask) bool {
	if !a.transfers.Cancel(task) {
		return false
	}
	a.mcpTransferChanged(task, nil)
	return true
}

func (a *app) cancelTransfer(task *transferTask) {
	if !a.cancelTask(task) {
		return
	}
	a.advanceTransferConflicts()
	a.persistTransfers()
}

func (a *app) bindTransferEvents(task *transferTask, run *transferRun) {
	run.DestinationChanged = func(remote bool, destination string) { a.publishTransferDestination(task, run, remote, destination) }
	run.ResolveConflict = func(ctx context.Context, dir string, entry fileclient.Entry) (int, error) {
		choice, err := a.askTransferConflict(ctx, task, dir, fileEntry{name: entry.Name, size: entry.Size, dir: entry.Directory})
		return choice.choice, err
	}
	run.ProgressChanged = func(bytes, total int64, speed float64) {
		a.window.Update(func() {
			if task.Run != run || run.Context.Err() != nil {
				return
			}
			task.Transferred, task.Total, task.Speed = bytes, total, speed
			a.transfers.displaySpeed = a.transfers.summary().Speed
		})
	}
}

func (a *app) publishTransferDestination(task *transferTask, run *transferRun, sourceRemote bool, destination string) {
	name, directory := transfer.Base(!sourceRemote, destination), transfer.Dir(!sourceRemote, destination)
	a.window.Update(func() {
		if task.Run == run {
			task.Entry.Name, task.TargetPath = name, directory
		}
	})
}

func (a *app) askTransferConflict(ctx context.Context, task *transferTask, target string, entry fileEntry) (transferConflictChoice, error) {
	conflict := &fileConflict{session: task.Session, sourceRemote: task.SourceRemote, target: target,
		entries: []fileEntry{entry}, reply: make(chan transferConflictChoice, 1), ctx: ctx, task: task}
	a.window.Update(func() {
		if ctx.Err() != nil {
			return
		}
		if policy := int(task.Job.Batch.Policy.Load()); policy != 0 {
			conflict.reply <- transferConflictChoice{choice: policy}
			return
		}
		a.transfers.conflicts = append(a.transfers.conflicts, conflict)
		a.advanceTransferConflicts()
	})
	select {
	case answer := <-conflict.reply:
		if answer.choice == 0 {
			return answer, transfer.ErrConflictCanceled
		}
		return answer, nil
	case <-ctx.Done():
		return transferConflictChoice{}, ctx.Err()
	}
}

func (a *app) advanceTransferConflicts() {
	q := &a.transfers
	session := a.activeTransferSession()
	if a.files.conflict != nil && (session == nil || a.files.conflict.task.View != session) {
		a.files.conflict = nil
	}
	q.conflicts = slices.DeleteFunc(q.conflicts, func(conflict *fileConflict) bool {
		if conflict.ctx.Err() != nil {
			if a.files.conflict == conflict {
				a.files.conflict = nil
			}
			return true
		}
		if policy := int(conflict.task.Job.Batch.Policy.Load()); policy != 0 {
			select {
			case conflict.reply <- transferConflictChoice{choice: policy}:
			default:
			}
			if a.files.conflict == conflict {
				a.files.conflict = nil
			}
			return true
		}
		return false
	})
	if session != nil && a.files.dialog == nil && a.files.conflict == nil {
		for _, conflict := range q.conflicts {
			if conflict.task.View == session {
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
	batch := conflict.task.Job.Batch
	tasks := slices.Clone(a.transfers.Tasks)
	// Individual removals may schedule other work. Pause this batch's queued
	// rows first so no remaining selection starts during the cancellation loop.
	for _, task := range tasks {
		if task.Job.Batch == batch && task.State == transferQueued {
			task.State = transferPaused
		}
	}
	select {
	case conflict.reply <- transferConflictChoice{}:
	default:
	}
	a.transfers.conflicts = slices.DeleteFunc(a.transfers.conflicts, func(candidate *fileConflict) bool {
		return candidate.task.Job.Batch == batch
	})
	a.files.conflict = nil
	changed := false
	for _, task := range tasks {
		if task.Job.Batch == batch && task.State != transferDone {
			if a.cancelTask(task) {
				changed = true
			}
		}
	}
	if changed {
		a.persistTransfers()
	}
	a.advanceTransferConflicts()
}

type storedTransferQueue = transfer.Snapshot
type storedTransferTask = transfer.SavedTask
type storedTransferBatch = transfer.SavedBatch
type storedTransferSession = transfer.SavedSession
type storedTransferConnection = transfer.SavedConnection

// prepareTransferQuit leaves the application context alive until every transfer
// worker has relinquished its manifest. Saving then requires no authentication
// or filesystem/remote cleanup, and a failed write leaves usable paused rows.
func (a *app) prepareTransferQuit(done func(error)) {
	q := &a.transfers
	if q.Quitting {
		if !q.storing && len(q.quitDone) == 0 {
			done(nil)
			return
		}
		q.quitDone = append(q.quitDone, done)
		return
	}
	q.quitDone = append(q.quitDone, done)
	q.Quitting = true
	a.syncLifecycle()
	for _, task := range q.Tasks {
		if task.State == transferRunning || task.State == transferQueued {
			task.State, task.Speed = transferPaused, 0
		}
		if task.Run != nil {
			task.Run.Cancel()
			task.Run.Request.Cancel()
		}
	}
	q.displaySpeed = 0
	a.advanceTransferConflicts()
	a.finishTransferQuitIfReady()
}

func (a *app) finishTransferQuitIfReady() {
	q := &a.transfers
	if !q.Quitting || q.storing {
		return
	}
	for _, task := range q.Tasks {
		if task.Run != nil {
			return
		}
	}
	finish := func(err error) {
		q.storing = false
		if err != nil {
			q.Quitting = false
			a.syncLifecycle()
		}
		callbacks := q.quitDone
		q.quitDone = nil
		for _, done := range callbacks {
			done(err)
		}
	}
	if q.StoreErr != nil {
		if len(q.Tasks) == 0 {
			// Preserve a journal rejected at load without trapping an otherwise
			// empty application in an exit/save loop.
			finish(nil)
			return
		}
		finish(locales.Errf("messageTransferHistoryCouldNotBeReadOverwritingBlocked", q.StoreErr))
		return
	}
	if a.store == nil {
		finish(locales.Err("messageTheTransferHistoryDirectoryIsUnavailable"))
		return
	}
	snapshot := a.transferSnapshot()
	if err := snapshot.Validate(); err != nil {
		finish(locales.Errf("messageInvalidTransferHistoryState", err))
		return
	}
	q.storing = true
	a.persist(func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		defer cancel()
		saved, err := persistence.EncodeTransfers(snapshot)
		if err != nil {
			return err
		}
		return a.store.SaveTransfers(ctx, saved)
	}, finish)
}

func (a *app) transferSnapshot() *storedTransferQueue {
	result := &storedTransferQueue{Version: 4, NextID: a.transfers.NextID, NextBatchID: a.transfers.NextBatchID,
		Sessions: []storedTransferSession{}, Connections: []storedTransferConnection{}, Tasks: []storedTransferTask{}}
	groups := map[*sshConnectionGroup]int{}
	groupID := func(group *sshConnectionGroup) int {
		if group == nil {
			return 0
		}
		if id := groups[group]; id != 0 {
			return id
		}
		id := len(groups) + 1
		groups[group] = id
		stored := storedTransferConnection{ID: id,
			Endpoint: snapshotWorkspaceSession(group.endpoint, group.endpoint.session, true, 0).Endpoint}
		result.Connections = append(result.Connections, stored)
		return id
	}
	sessions := map[*fileSession]int{}
	batches := map[*transferBatch]bool{}
	for _, task := range a.transfers.Tasks {
		// Completed rows belong to a restorable tab, not a global history.
		// Keep unfinished checkpoints even when their browser was closed.
		if task.MCP == nil && task.State == transferDone && (!a.prefs.RestoreSessions || !slices.Contains(a.fileSessions, task.View)) {
			continue
		}
		sessionID := sessions[task.Session]
		if sessionID == 0 {
			sessionID = len(sessions) + 1
			sessions[task.Session] = sessionID
			session := task.Session
			result.Sessions = append(result.Sessions, storedTransferSession{
				ID: sessionID, ViewID: session.restoreID,
				Session:   snapshotWorkspaceSession(session.endpoint, session.config, session.temporary, groupID(session.connection)),
				LocalPath: session.local.path, RemotePath: session.remote.path,
			})
		}
		job := task.Job
		if !batches[job.Batch] {
			batches[job.Batch] = true
			result.Batches = append(result.Batches, storedTransferBatch{ID: job.Batch.ID, Policy: int(job.Batch.Policy.Load())})
		}
		result.Tasks = append(result.Tasks, task.Snapshot(sessionID))
	}
	return result
}

func (a *app) readSavedTransfers() (*storedTransferQueue, error) {
	data, err := a.store.ReadTransfers(a.ctx)
	if err != nil {
		return nil, err
	}
	decoded, err := persistence.DecodeTransfers(data)
	if err != nil {
		return nil, err
	}
	return decoded, decoded.Validate()
}

func (a *app) restoreTransfers() (err error) {
	q := &a.transfers
	defer func() { q.StoreErr = err }()
	saved, err := a.readSavedTransfers()
	if err != nil {
		return err
	}
	groups := map[int]*sshConnectionGroup{}
	for _, stored := range saved.Connections {
		endpoint := transferStoredHost(stored.Endpoint)
		group := a.newSSHGroup(endpoint)
		if len(stored.Steps) > 0 {
			group.plan, group.planErr = sshDialPlan{trust: a.store, route: group.plan.route}, nil
			for _, value := range stored.Steps {
				step := sshDialStep{endpoint: transferStoredHost(value)}
				if step.endpoint.session.Auth == "key" {
					var keyErr error
					step.key, keyErr = a.keyByID(step.endpoint.session.KeyID)
					group.planErr = errors.Join(group.planErr, keyErr)
				}
				group.plan.steps = append(group.plan.steps, step)
			}
		}
		groups[stored.ID] = group
	}
	views := map[string]*fileSession{}
	if a.prefs.RestoreSessions {
		for _, session := range a.fileSessions {
			views[session.restoreID] = session
		}
	}
	sessions := map[int]*fileSession{}
	owners := map[int]*fileSession{}
	for _, stored := range saved.Sessions {
		endpoint := transferStoredHost(stored.Session.Endpoint)
		profile := hostID("")
		if a.hasHost(hostID(stored.Session.ProfileID)) {
			profile = hostID(stored.Session.ProfileID)
		}
		session := a.newFileSession(profile, endpoint, stored.Session.Temporary || profile == "", groups[stored.Session.Connection])
		// Ownership follows the original tab identity, independently of profile edits.
		session.restoreID = stored.ViewID
		if stored.ViewID != "" {
			owners[stored.ID] = views[stored.ViewID]
		}
		session.local.path, session.remote.path = stored.LocalPath, stored.RemotePath
		if stored.LocalPath != "" {
			session.local.history, session.local.historyIndex = []string{stored.LocalPath}, 0
		}
		if stored.RemotePath != "" {
			session.remote.history, session.remote.historyIndex = []string{stored.RemotePath}, 0
		}
		sessions[stored.ID] = session
	}
	batches := map[int]*transferBatch{}
	for _, stored := range saved.Batches {
		batch := &transferBatch{ID: stored.ID}
		batch.Policy.Store(int32(stored.Policy))
		batches[stored.ID] = batch
	}
	for _, stored := range saved.Tasks {
		task := transfer.RestoreTask(stored, batches[stored.Batch], sessions[stored.Session], owners[stored.Session])
		q.Tasks = append(q.Tasks, task)
		if task.MCP != nil {
			task.Session.gatewayScope = "mcp:" + task.Session.restoreID
			owner, ownerErr := a.store.MCPTask(a.ctx, task.ID)
			if ownerErr != nil {
				return ownerErr
			}
			if owner.KeyID != task.MCP.KeyID || owner.OperationID != task.MCP.OperationID || owner.ConnectionID != task.MCP.ConnectionID {
				return locales.Err("messageMcpTransferOwnershipDoesNotMatchTheQueue")
			}
			if task.State == transferFailed && (owner.State == "intercepted" || owner.State == "partial_intercepted") {
				task.MCP.Outcome = owner.State
			}
			if a.mcpBackend != nil {
				a.mcpBackend.attachTransfer(task)
			}
		}
	}
	q.NextID, q.NextBatchID = saved.NextID, saved.NextBatchID
	return nil
}

func transferStoredHost(value storedSession) host {
	return cloneHostEndpoint(host{name: value.Name, address: value.Host, port: value.Port, user: value.User,
		protocol: value.Protocol, os: value.OS, system: value.System, session: value.Config})
}
