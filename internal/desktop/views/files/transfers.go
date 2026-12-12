package filesview

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

type transferDockState struct {
	collapsed    bool
	filter       int
	dockScroll   ui.ScrollState
	dockHeight   float32
	dockResizing bool
}

type fileConflict struct {
	req       svctransfer.ConflictRequest
	ctx       context.Context
	applyAll  bool
	choice    int
	replyOnce sync.Once
	reply     chan svctransfer.ConflictDecision
}

func (c *fileConflict) respond(decision svctransfer.ConflictDecision) {
	if c == nil {
		return
	}
	c.replyOnce.Do(func() {
		select {
		case c.reply <- decision:
		default:
		}
	})
}

func summarizeTaskSnapshots(tasks []svctransfer.TaskSnapshot) svctransfer.Summary {
	var s svctransfer.Summary
	for _, task := range tasks {
		switch task.State {
		case svctransfer.Queued:
			s.Queued++
		case svctransfer.Running:
			s.Running++
			s.Speed += task.Speed
		case svctransfer.Paused:
			s.Paused++
		case svctransfer.Done:
			s.Done++
		}
		if task.State != svctransfer.Done && task.State != svctransfer.Failed {
			s.Bytes += task.Transferred
			s.Total += max(task.Total, task.Transferred)
		}
	}
	return s
}

func transferFraction(task svctransfer.TaskSnapshot) float32 {
	if task.State == svctransfer.Done {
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

func (v *View) sessionTransferTasks(session *fileSession) []svctransfer.TaskSnapshot {
	if session == nil || v.deps.App == nil || session.restoreID == "" {
		return nil
	}
	return v.deps.App.Transfer().TasksForView(session.restoreID)
}

func (v *View) detachedTransferCount() int {
	if v.deps.App == nil {
		return 0
	}
	return v.deps.App.Transfer().DetachedCount(v.ActiveViewIDs())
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

func (v *View) sessionFromSpec(spec svctransfer.SessionSpec) *fileSession {
	ep := svccatalog.CloneEndpoint(spec.Endpoint)
	svccatalog.InitializeEndpoint(&ep)
	profileID := ""
	if !spec.Temporary && v.deps.App != nil {
		if saved, ok := v.deps.App.Catalog().HostByID(spec.ProfileID); ok && saved.Endpoint.Protocol == ep.Protocol {
			profileID = saved.ID
		} else if saved, ok := v.deps.App.Catalog().HostByID(ep.ID); ok && saved.Endpoint.Protocol == ep.Protocol {
			profileID = saved.ID
		}
	}
	temporary := spec.Temporary || profileID == ""
	var group *fileConnectionGroup
	if !isFTPProtocol(ep.Protocol) {
		if spec.ConnectionID != "" {
			for _, existing := range v.allConnectionGroups() {
				if existing.id == spec.ConnectionID {
					group = existing
					break
				}
			}
		}
		if group == nil {
			group = v.newConnectionGroup(ep)
			if spec.ConnectionID != "" {
				group.id = spec.ConnectionID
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

func (v *View) transferSessionSpec(session *fileSession) svctransfer.SessionSpec {
	groupID := ""
	if session.connection != nil {
		groupID = session.connection.id
	}
	return svctransfer.SessionSpec{
		ProfileID:    session.endpoint.ID,
		ViewID:       session.restoreID,
		RestoreID:    session.restoreID,
		GatewayScope: session.gatewayScope,
		Endpoint:     svccatalog.CloneEndpoint(session.endpoint),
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
	one := view.endpoint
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
	if isFTPProtocol(one.Protocol) {
		return true
	}
	// Workspace and transfer journals number their connections independently.
	// Only the original tab identity survives both restorations.
	if strings.HasPrefix(spec.ConnectionID, "restored:") && spec.RestoreID != "" && view.restoreID == spec.RestoreID {
		return true
	}
	return spec.ConnectionID == "" || (view.connection != nil && view.connection.id == spec.ConnectionID)
}

func (v *View) reattachSessionTransfers(session *fileSession) {
	if v.deps.App == nil || session == nil || session.restoreID == "" {
		return
	}
	snap := v.deps.App.Transfer().Snapshot()
	var ids []int
	for _, task := range snap.Tasks {
		if task.Owner == svctransfer.OwnerDesktop && task.RestoreID == session.restoreID && task.ViewID != session.restoreID {
			ids = append(ids, task.ID)
		}
	}
	if len(ids) > 0 {
		v.deps.App.Transfer().AttachView(ids, session.restoreID)
	}
}

// RecoverTransferTabs reopens file tabs for detached desktop transfers in tasks
// without automatically connecting or resuming paused transfers.
func (v *View) RecoverTransferTabs(tasks []svctransfer.TaskSnapshot) {
	if v == nil || v.deps.App == nil {
		return
	}
	activeViews := v.ActiveViewIDs()
	recovered := map[string]*fileSession{}
	attachIDs := map[string][]int{}
	var first *fileSession
	for _, task := range tasks {
		if task.Owner != svctransfer.OwnerDesktop {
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
				session.restoreID = svccatalog.NewID()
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
		v.deps.App.Transfer().AttachView(ids, viewID)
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
	v.advanceConflicts()
	v.saveFilePreferences()
	v.notifyWorkspaceChanged()
}

func (v *View) requestFileTransfer(drag fileDrag, target *filePaneState, directory string) {
	if drag.remote == target.remote || len(drag.entries) == 0 {
		return
	}
	v.enqueueFiles(drag.session, drag.remote, slices.Clone(drag.entries), directory)
}

func (v *View) enqueueFiles(session *fileSession, sourceRemote bool, entries []fileEntry, targetPath string) {
	if v.deps.App == nil || v.deps.App.Store() == nil {
		v.showPersistenceToast(locales.Key("messageUnableToSaveTransferHistory"), locales.Err("messageTheTransferHistoryDirectoryIsUnavailable"))
		return
	}
	if v.siteDeletionPending(session.endpoint.ID) {
		v.showToast(host.Toast{
			ID:        "site-deleting",
			Tone:      uikit.ToneNeutral,
			TitleText: locales.Key("sessionDeleting"),
		})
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
			title := locales.Key("messageTheFilenameCannotBeSafelyUsedInTheDestinationPath")
			if !svctransfer.ValidPaths(sourcePath, targetPath) {
				title = locales.Key("messageTransferPathEncodingInvalid")
			}
			v.showToast(host.Toast{
				ID:         "transfer-invalid-name",
				Tone:       uikit.ToneDanger,
				TitleText:  title,
				DetailText: locales.Raw(entry.name),
			})
			continue
		}
		batchEntries = append(batchEntries, svctransfer.EnqueueEntry{
			SourcePath: sourcePath,
			Entry: fileclient.Entry{
				Name:        entry.name,
				Size:        entry.size,
				Directory:   entry.dir,
				Symlink:     entry.symlink,
				Modified:    entry.modified,
				Owner:       entry.owner,
				Permissions: entry.permissions,
			},
		})
	}
	if len(batchEntries) == 0 {
		return
	}
	if _, err := v.deps.App.Transfer().EnqueueBatch(svctransfer.EnqueueBatchRequest{
		Context:        v.lifetimeCtx(),
		Owner:          svctransfer.OwnerDesktop,
		Session:        v.transferSessionSpec(session),
		SourceRemote:   sourceRemote,
		TargetPath:     targetPath,
		Entries:        batchEntries,
		ConflictPolicy: v.preferences().ConflictPolicy,
	}); err != nil {
		v.showPersistenceToast(locales.Key("messageUnableToSaveTransferHistory"), err)
	}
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
	v.advanceConflicts()
	if v.deps.App == nil {
		return
	}
	snap := v.deps.App.Transfer().Snapshot()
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
		if task.FailureNotice && task.Owner == svctransfer.OwnerDesktop && task.ViewID == session.restoreID {
			v.deps.App.Transfer().AckFailureNotice(task.ID)
			v.transferFailureNotice(task)
		}
	}
}

func (v *View) completeTransfer(task svctransfer.TaskSnapshot) {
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

func (v *View) revealTransferredFile(task svctransfer.TaskSnapshot) {
	if task.SourceRemote {
		location, err := localFileLocation(svctransfer.Join(false, task.TargetPath, task.Entry.Name))
		if err != nil {
			v.showToast(host.Toast{
				ID:         "transfer-reveal-error",
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageUnableToLocateFile"),
				DetailText: locales.ErrorText(err),
			})
			return
		}
		ctx := v.lifetimeCtx()
		v.goWorker(func() {
			_, statErr := os.Lstat(location)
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
		session.restoreID = svccatalog.NewID()
		v.sessions = append(v.sessions, session)
		v.notifyActiveViewsChanged()
		index = len(v.sessions) - 1
	}
	// A separate destination browser does not acquire this task's ownership.
	if v.deps.Host != nil {
		v.deps.Host.SwitchSection(host.SectionFiles)
	}
	v.active = index
	v.syncConflictViewState()
	if session.state != connConnected && session.state != connConnecting {
		v.startSession(session, false)
	}
	pane := session.remote
	pane.reveal = svctransfer.Join(pane.remote, task.TargetPath, task.Entry.Name)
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

func filteredTransfers(tasks []svctransfer.TaskSnapshot, filter int) []svctransfer.TaskSnapshot {
	rows := make([]svctransfer.TaskSnapshot, 0, len(tasks))
	for _, task := range tasks {
		if filter == 1 && (task.State == svctransfer.Done || task.State == svctransfer.Failed) {
			continue
		}
		if filter == 2 && task.State != svctransfer.Done {
			continue
		}
		rows = append(rows, task)
	}
	return rows
}

func (v *View) renderTransferHeader(c *ui.Context, session *fileSession, tasks []svctransfer.TaskSnapshot) {
	t, q := v.theme(), &v.transfers
	s := summarizeTaskSnapshots(tasks)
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
					v.RecoverTransferTabs(v.deps.App.Transfer().Snapshot().Tasks)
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
				v.deps.App.Transfer().ClearFinished(session.restoreID)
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

func (v *View) renderTransferFilters(c *ui.Context, summary svctransfer.Summary, total int) {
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

func (v *View) renderTransferRow(c *ui.Context, task svctransfer.TaskSnapshot) {
	states := [...]uikit.TransferState{
		svctransfer.Queued:  uikit.TransferQueued,
		svctransfer.Running: uikit.TransferRunning,
		svctransfer.Paused:  uikit.TransferPaused,
		svctransfer.Done:    uikit.TransferDone,
		svctransfer.Failed:  uikit.TransferFailed,
	}
	rowView := uikit.Transfer{
		Key:        task.ID,
		Name:       task.Entry.Name,
		SourcePath: task.SourcePath,
		TargetPath: svctransfer.Join(!task.SourceRemote, task.TargetPath, task.Entry.Name),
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
	if task.State == svctransfer.Running {
		rowView.Speed = transferBytes(int64(task.Speed)) + "/s"
		rowView.Remaining = transferRemaining(task.Total-task.Transferred, task.Speed)
	}
	if task.State == svctransfer.Done {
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

func (v *View) transferFailureNotice(task svctransfer.TaskSnapshot) {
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
	s := summarizeTaskSnapshots(tasks)
	if s.Running+s.Queued == 0 && s.Paused > 0 {
		v.deps.App.Transfer().ResumeAll(session.restoreID)
	} else {
		v.deps.App.Transfer().PauseAll(session.restoreID)
	}
	v.advanceConflicts()
}

func (v *View) pauseTransfer(taskID int) {
	if v.deps.App == nil {
		return
	}
	_ = v.deps.App.Transfer().Pause(taskID)
	v.advanceConflicts()
}

func (v *View) resumeTransfer(taskID int) {
	if v.deps.App == nil {
		return
	}
	if task, ok := v.deps.App.Transfer().Task(taskID); ok {
		if v.siteDeletionPending(task.ProfileID) {
			return
		}
		if task.CleanupPending {
			_ = v.deps.App.Transfer().Remove(taskID)
		} else {
			_ = v.deps.App.Transfer().Resume(taskID)
		}
	}
	v.advanceConflicts()
}

func (v *View) cancelTransfer(taskID int) {
	if v.deps.App == nil {
		return
	}
	_ = v.deps.App.Transfer().Remove(taskID)
	v.advanceConflicts()
}

// ResolveConflict implements app.ConflictResolver with Ch3 bidirectional ctx
// cancellation and sync.Once decision delivery.
func (v *View) ResolveConflict(ctx context.Context, req svctransfer.ConflictRequest) (svctransfer.ConflictDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return svctransfer.ConflictDecision{}, err
	}
	if v == nil || v.closed.Load() {
		return svctransfer.ConflictDecision{Action: svctransfer.ConflictPause}, nil
	}
	conflict := &fileConflict{
		req:   req,
		ctx:   ctx,
		reply: make(chan svctransfer.ConflictDecision, 1),
	}
	v.runOnUI(func() {
		if ctx.Err() != nil {
			return
		}
		v.conflictMu.Lock()
		if v.closed.Load() {
			v.conflictMu.Unlock()
			conflict.respond(svctransfer.ConflictDecision{Action: svctransfer.ConflictPause})
			return
		}
		v.conflicts = append(v.conflicts, conflict)
		v.advanceConflictsLocked()
		v.conflictMu.Unlock()
		v.markDirty()
	})
	select {
	case decision := <-conflict.reply:
		return decision, nil
	case <-ctx.Done():
		v.runOnUI(func() {
			v.advanceConflicts()
			v.markDirty()
		})
		return svctransfer.ConflictDecision{}, ctx.Err()
	case <-v.lifetimeCtx().Done():
		return svctransfer.ConflictDecision{Action: svctransfer.ConflictPause}, nil
	}
}

func (v *View) currentConflict() *fileConflict {
	v.conflictMu.Lock()
	defer v.conflictMu.Unlock()
	return v.activeConflict
}

func (v *View) advanceConflicts() {
	v.syncConflictViewState()
	v.conflictMu.Lock()
	v.advanceConflictsLocked()
	v.conflictMu.Unlock()
}

func (v *View) advanceConflictsLocked() {
	if v.activeConflict != nil && (v.activeConflictViewID == "" || v.activeConflict.req.ViewID != v.activeConflictViewID) {
		v.activeConflict = nil
	}
	v.conflicts = slices.DeleteFunc(v.conflicts, func(conflict *fileConflict) bool {
		if conflict.ctx == nil || conflict.ctx.Err() != nil {
			if v.activeConflict == conflict {
				v.activeConflict = nil
			}
			return true
		}
		return false
	})
	if v.activeConflictViewID != "" && !v.dialogOpen && v.activeConflict == nil {
		for _, conflict := range v.conflicts {
			// A background transfer may have reached the prompt between closing
			// its tab and reattaching it through Recover Transfers.
			if conflict.req.ViewID == "" && v.deps.App != nil {
				if task, ok := v.deps.App.Transfer().Task(conflict.req.TaskID); ok {
					conflict.req.ViewID = cmp.Or(task.ViewID, task.RestoreID)
				}
			}
			if conflict.req.ViewID == v.activeConflictViewID {
				v.activeConflict = conflict
				break
			}
		}
	}
}

func (v *View) resolveActiveConflict() {
	v.conflictMu.Lock()
	conflict := v.activeConflict
	if conflict == nil {
		v.conflictMu.Unlock()
		return
	}
	decision := svctransfer.ConflictDecision{
		Action:   svctransfer.ConflictAction(conflict.choice),
		ApplyAll: conflict.applyAll,
	}
	v.conflicts = slices.DeleteFunc(v.conflicts, func(candidate *fileConflict) bool { return candidate == conflict })
	v.activeConflict = nil
	v.advanceConflictsLocked()
	v.conflictMu.Unlock()

	conflict.respond(decision)
	v.markDirty()
}

func (v *View) cancelActiveConflict() {
	v.conflictMu.Lock()
	conflict := v.activeConflict
	if conflict == nil {
		v.conflictMu.Unlock()
		return
	}
	var canceled []*fileConflict
	v.conflicts = slices.DeleteFunc(v.conflicts, func(candidate *fileConflict) bool {
		if candidate == conflict || candidate.req.BatchID == conflict.req.BatchID {
			canceled = append(canceled, candidate)
			return true
		}
		return false
	})
	v.activeConflict = nil
	v.advanceConflictsLocked()
	v.conflictMu.Unlock()

	conflict.respond(svctransfer.ConflictDecision{Action: svctransfer.ConflictCancel})
	for _, sibling := range canceled {
		sibling.respond(svctransfer.ConflictDecision{Action: svctransfer.ConflictCancel})
	}
	v.markDirty()
}

// CancelAllConflicts dismisses pending prompts without a user cancellation.
func (v *View) CancelAllConflicts() {
	if v == nil {
		return
	}
	v.conflictMu.Lock()
	pending := v.conflicts
	v.conflicts = nil
	v.activeConflict = nil
	v.conflictMu.Unlock()

	for _, conflict := range pending {
		conflict.respond(svctransfer.ConflictDecision{Action: svctransfer.ConflictPause})
	}
}
