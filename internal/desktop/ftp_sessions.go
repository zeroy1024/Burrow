package desktop

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/localfs"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type fileSession struct {
	endpoint       host
	temporary      bool
	connection     *sshConnectionGroup
	gatewayErr     error
	gatewayScope   string
	runtime        *fileRuntime
	localRuntime   *fileRuntime
	ftpSecret      string
	config         sessionConfig
	id             int
	restoreID      string
	transferScroll ui.ScrollState
	host           hostID
	state          connectionState
	errorText      locales.Text
	connectedAt    time.Time
	local          *filePaneState
	remote         *filePaneState
}

func (a *app) currentFileSession() *fileSession {
	if a.activeFile < 0 || a.activeFile >= len(a.fileSessions) {
		return nil
	}
	return a.fileSessions[a.activeFile]
}

func (a *app) activateFileTab(index int) {
	if index < 0 || index >= len(a.fileSessions) {
		return
	}
	session := a.fileSessions[index]
	if index != a.activeFile && a.deferWorkspaceDragAction(func() { a.activateFileTab(slices.Index(a.fileSessions, session)) }) {
		return
	}
	a.selectFileTab(index)
	a.focusWorkspace()
}

func (a *app) selectFileTab(index int) {
	if index < 0 || index >= len(a.fileSessions) {
		return
	}
	session := a.fileSessions[index]
	if index != a.activeFile && a.deferWorkspaceDragAction(func() { a.selectFileTab(slices.Index(a.fileSessions, session)) }) {
		return
	}
	a.settingsUI.previousFocus = ui.Handle{}
	a.closeSettings()
	a.activeFile = index
}

func (a *app) openCatalogHost(id hostID) {
	if a.section == sectionFiles {
		a.openFileHost(id)
		return
	}
	a.openHost(id)
}

func (a *app) openFileHost(id hostID) {
	a.closeSettings()
	a.openNewFileHost(id)
}

func (a *app) newFileSession(id hostID, endpoint host, temporary bool, connection *sshConnectionGroup) *fileSession {
	var gatewayErr error
	endpoint = cloneHostEndpoint(endpoint)
	if endpoint.session.Files == nil {
		endpoint.session.Files = &fileOptions{Encoding: "UTF-8"}
	}
	a.nextFileSession++
	if connection == nil && endpoint.protocol != "ftp" {
		connection = a.newSSHGroup(endpoint)
	}
	if connection != nil && connection.planErr == nil {
		route := connection.plan.route
		endpoint.session.GatewayRoute = &route
	} else if endpoint.protocol == "ftp" && endpoint.session.GatewayRoute == nil {
		endpoint, gatewayErr = a.freezeGatewayRoute(endpoint)
	}
	session := &fileSession{
		id: a.nextFileSession, restoreID: newSessionID(), host: id, endpoint: endpoint, config: endpoint.session,
		temporary: temporary, connection: connection, gatewayErr: gatewayErr,
		local: newFilePane(false), remote: newFilePane(true),
	}
	a.restoreFileSession(session)
	return session
}

func (a *app) openNewFileHost(id hostID) {
	session := a.newFileSession(id, a.hosts[id], false, nil)
	a.fileSessions = append(a.fileSessions, session)
	a.activeFile = len(a.fileSessions) - 1
	a.startFileSession(session, false)
	if a.activeSection() == sectionFiles {
		a.focusWorkspace()
	}
}

func (a *app) closeFileSession(index int) {
	if index < 0 || index >= len(a.fileSessions) {
		return
	}
	a.disconnectFileSession(a.fileSessions[index])
	a.closeLocalFiles(a.fileSessions[index])
	closedActive := index == a.activeFile
	a.fileSessions = slices.Delete(a.fileSessions, index, index+1)
	switch {
	case len(a.fileSessions) == 0:
		a.activeFile = 0
	case index < a.activeFile:
		a.activeFile--
	case a.activeFile >= len(a.fileSessions):
		a.activeFile = len(a.fileSessions) - 1
	}
	if closedActive && len(a.fileSessions) > 0 && a.activeSection() == sectionFiles {
		a.focusWorkspace()
	}
}

func (a *app) fileTitleBar(c *ui.Context, shown float32) {
	bar := uikit.TitleBar(c)
	if len(a.agents) == 0 {
		bar.PaddingEnd(8)
	}
	bar.Children(func() {
		a.titleBarSidebarToggle(c, shown, locales.T("messageCollapseSiteSidebar"), locales.T("messageExpandSiteSidebar"))
		tabs := uikit.SessionTabs(c, uikit.SessionTabsProps{
			Scroll: &a.fileTabScroll, ScrollKey: "file-session-tabs", Motion: a.motion(c),
			BuildTabs: func(list ui.Element) {
				var closing *fileSession
				for index, session := range a.fileSessions {
					if a.fileTabButton(c, list, index, session) {
						closing = session
					}
				}
				if closing != nil {
					a.requestCloseFileTab(slices.Index(a.fileSessions, closing))
				}
			},
			BuildAdd: func() { a.titleBarAddMenu(c, locales.T("messageNewFileSession"), false, a.openFileHost) },
		})
		if tabs.Select >= 0 {
			a.selectFileTab(tabs.Select)
		}
		if len(a.agents) > 0 {
			uikit.TitleBarActions(c).Children(func() {
				a.agentActivityToggle(c)
			})
		}
	})
}

func (a *app) fileTabButton(c *ui.Context, list ui.Element, index int, session *fileSession) bool {
	h := session.endpoint
	selected := a.activeFile == index
	hint := fmt.Sprintf("%s@%s:%d", h.user, h.address, h.port)
	switch session.state {
	case connecting:
		hint = locales.T("messageConnectingTo") + h.address + "…"
	case disconnected:
		hint = locales.T("messageDisconnectedSelectToReconnect")
	case connectionFailed:
		hint = session.errorText.String()
	}
	props := uikit.SessionTabProps{
		Key: session, Title: h.name, Hint: hint, Selected: selected, Variant: uikit.SessionTabFiles,
		State: connectionIndicatorState(session.state), CloseLabel: locales.T("messageCloseFileTab") + h.name, CloseIcon: closeIcon,
		ReduceMotion: a.reduceMotion(c),
	}
	button := uikit.SessionTab(c, props)
	input := uikit.SessionTabInput(c, list, button, index, len(a.fileSessions))
	if input.Select >= 0 {
		a.selectFileTab(input.Select)
	}
	button.OnClick(func() {
		a.activateFileTab(slices.Index(a.fileSessions, session))
	})
	closing := input.Close
	menu := []uikit.MenuEntry{
		{ID: "edit", Label: locales.T("messageEditSession"), Icon: uikit.IconEdit,
			Disabled: session.temporary || session.host < 0, OnChoose: func() { a.startEditHostDraft(session.host) }},
		{ID: "after-edit", Separator: true},
	}
	if session.state == connected || session.state == connecting {
		menu = append(menu, uikit.MenuEntry{
			ID: "disconnect", Label: locales.T("messageDisconnectFileSession"), Icon: uikit.IconPause,
			OnChoose: func() { a.disconnectFileSession(session) },
		})
	} else {
		menu = append(menu, uikit.MenuEntry{
			ID: "reconnect", Label: locales.T("messageReconnect"), Icon: uikit.IconRetry,
			OnChoose: func() { a.reconnectFileSession(session) },
		})
	}
	menu = append(menu, uikit.MenuEntry{ID: "before-close", Separator: true}, uikit.MenuEntry{
		ID: "close", Label: locales.T("messageCloseTab"), Icon: uikit.IconClose, Danger: true,
		OnChoose: func() { closing = true },
	})
	button.Children(func() {
		props.State = connectionIndicatorState(session.state)
		parts := uikit.SessionTabContents(c, button, props)
		parts.Close.OnClick(func() { a.requestCloseFileTab(slices.Index(a.fileSessions, session)) })
		uikit.ContextMenuOn(c, button, menu, a.motion(c), parts.Close)
	})
	return closing
}

func connectionIndicatorState(state connectionState) uikit.ConnState {
	return [...]uikit.ConnState{
		disconnected:     uikit.ConnDisconnected,
		connected:        uikit.ConnConnected,
		connecting:       uikit.ConnConnecting,
		connectionFailed: uikit.ConnError,
	}[state]
}

func (a *app) catalogHostIcon(c *ui.Context, id hostID) {
	h := a.hosts[id]
	if a.section == sectionFiles {
		protocol := uikit.ProtocolSFTP
		if h.protocol == "ftp" {
			protocol = uikit.ProtocolFTP
		}
		uikit.ProtocolIcon(c, protocol, uikit.SizeDefault)
		return
	}
	style, _ := a.hostSystem(h)
	uikit.OsLogo(c, style.name, uikit.SizeDefault)
}

func (a *app) fileSiteDeleteError(id hostID) error {
	deleted := a.hosts[id]
	for _, g := range a.gateways {
		if g.SSHProfileID == deleted.session.ID {
			return locales.Errf("messageThisHostIsReferencedByGatewayUpdateTheGatewayFirst", g.Name)
		}
	}
	for _, group := range a.runtimeSSHGroups() {
		for _, hop := range group.plan.route {
			if hop.SSH != nil && hop.SSH.ID == deleted.session.ID {
				return locales.Errf("messageThisHostIsUsedByAGatewayConnectionCloseRelatedSessionsAndTransfers")
			}
		}
	}
	return nil
}

func (a *app) deleteFileSite(id hostID, done func(error)) {
	if int(id) < 0 || int(id) >= len(a.hosts) {
		done(locales.Err("sessionUnavailableForTransfer"))
		return
	}
	profileID := a.hosts[id].session.ID
	a.whenCatalogIdle(func() {
		currentID := hostID(slices.IndexFunc(a.hosts, func(h host) bool { return h.session.ID == profileID }))
		if currentID < 0 {
			done(locales.Err("sessionUnavailableForTransfer"))
			return
		}
		a.deleteFileSiteNow(currentID, done)
	})
}

func (a *app) deleteFileSiteNow(id hostID, done func(error)) {
	deleted := a.hosts[id]
	if err := a.fileSiteDeleteError(id); err != nil {
		done(err)
		return
	}
	if len(a.siteTransfers(deleted.session.ID)) != 0 {
		done(locales.Err("messageCancelOrRemoveThisSessionSTransfersFirst"))
		return
	}
	previousWorkspace := a.savedWorkspace
	// Exclude tabs bound to the deleted profile before committing so a crash
	// before the post-commit tab cleanup cannot resurrect removed host tabs.
	a.savedWorkspace = a.workspaceSnapshotExcluding(deleted.session.ID)
	changes, err := a.vault.Prepare(nil, []string{sessionCredentialKey(deleted.session.ID)})
	if err != nil {
		a.savedWorkspace = previousWorkspace
		done(err)
		return
	}
	a.commitCatalogSecretsAsync(changes, func() {
		a.hosts = slices.Delete(a.hosts, int(id), int(id)+1)
		for _, group := range a.groups {
			group.hosts = slices.DeleteFunc(group.hosts, func(candidate hostID) bool { return candidate == id })
			for i, candidate := range group.hosts {
				if candidate > id {
					group.hosts[i]--
				}
			}
		}
	}, func(err error) {
		if err != nil {
			a.savedWorkspace = previousWorkspace
			done(err)
			return
		}

		// Hidden page drafts still refer to the compacted host array.
		for i := range a.pages {
			page := &a.pages[i]
			if !page.draft.editing && !page.draft.deleting {
				continue
			}
			if page.draft.id == id {
				if page.draft.deleting && page.draft.saving {
					continue
				}
				page.draft.cancelTest()
				page.draft, page.addHostOpen = hostDraft{}, false
			} else if page.draft.id > id {
				page.draft.id--
			}
		}
		for i := len(a.fileSessions) - 1; i >= 0; i-- {
			session := a.fileSessions[i]
			if !session.temporary && session.endpoint.session.ID == deleted.session.ID {
				a.closeFileSession(i)
			}
		}
		remainingFiles := map[*fileSession]bool{}
		for _, session := range a.fileSessions {
			remainingFiles[session] = true
		}
		for _, task := range a.transfers.Tasks {
			remainingFiles[task.Session] = true
		}
		if a.mcpBackend != nil {
			for _, session := range a.mcpBackend.sessions {
				remainingFiles[session] = true
			}
		}
		for _, closed := range a.closedTabs {
			if closed.section == sectionFiles {
				remainingFiles[closed.file] = true
			}
		}
		a.closedTabs = slices.DeleteFunc(a.closedTabs, func(candidate closedWorkspaceTab) bool {
			if candidate.section == sectionFiles {
				return !candidate.file.temporary && candidate.file.endpoint.session.ID == deleted.session.ID
			}
			return !candidate.temporary && candidate.endpoint.session.ID == deleted.session.ID
		})
		for session := range remainingFiles {
			if !session.temporary && session.endpoint.session.ID == deleted.session.ID {
				session.host, session.temporary = -1, true
			} else if session.host > id {
				session.host--
			}
		}
		for i := len(a.tabs.Items) - 1; i >= 0; i-- {
			tab := a.tabs.Items[i]
			removedFocused := false
			for _, session := range tab.Root.Sessions() {
				if !session.temporary && session.endpoint.session.ID == deleted.session.ID {
					releaseSSH(session)
					tab.Root = tab.Root.Remove(session)
					if tab.Focused == session && tab.Root != nil {
						tab.Focused = tab.Root.FirstSession()
						removedFocused = true
					}
				} else if session.host > id {
					session.host--
				}
			}
			if tab.Root == nil {
				a.closeTab(i)
			} else {
				if removedFocused {
					a.setPaneZoom(tab, false)
				}
				a.syncPaneZoom(tab)
			}
		}
		for i, candidate := range a.closedTabs {
			if candidate.section != sectionFiles && candidate.host > id {
				a.closedTabs[i].host--
			}
		}
		a.workspaceSave.last = nil
		done(nil)
	})
}

func (a *app) deleteSiteDialogContents(c *ui.Context, parts uikit.ModalParts) bool {
	d := &a.page().draft
	tasks := a.siteTransfers(d.deleteProfileID)
	needsCancellation := slices.ContainsFunc(tasks, transferNeedsCancellation)
	var confirm bool
	uikit.Text(
		c,
		locales.T("messageRemoveThisEntryFromTheCurrentCatalogAndCloseItsSessionsServerFiles"),
		uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
	)
	if len(tasks) > 0 {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, locales.Named("sessionRelatedTransfers", "count", len(tasks)), uikit.TextProps{Style: uikit.TextBodyStrong})
			ui.Spacer(c)
			uikit.Button(c, locales.T("sessionViewTransfers"), uikit.ButtonProps{Size: uikit.SizeSm, Disabled: d.saving}).OnClick(func() {
				d.viewDeleteTransfers = true
				parts.RequestDismiss()
			})
		})
		list := ui.Scroll(c).FillWidth().MinHeight(0).MaxHeight(parts.Bounds.MaxHeight / 2).TrackScroll(&d.scroll).Children(func() {
			for _, task := range tasks {
				ui.Column(c).Key(task.ID).FillWidth().Gap(4).Padding(8, 0).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						source := locales.T("sessionManualTransfer")
						if task.MCP != nil {
							source = "MCP"
						}
						uikit.Badge(c, source, uikit.BadgeProps{})
						uikit.Text(c, task.Entry.Name, uikit.TextProps{}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						state := [...]func() string{
							transferQueued: locales.Fn("messageQueued"), transferRunning: locales.Fn("messageRunning"),
							transferPaused: locales.Fn("messagePaused"), transferDone: locales.Fn("messageCompleted"),
							transferFailed: locales.Fn("messageTransferFailed2"),
						}[task.State]()
						if task.RemoveRequested {
							state = locales.T("messageCancellationRequested")
						} else if task.CleanupPending {
							state = locales.T("sessionTransferCleanupPending")
						}
						uikit.Badge(c, state, uikit.BadgeProps{Tone: uikit.ToneMuted})
					})
					uikit.Text(c, task.SourcePath+" → "+task.TargetPath, uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
					if task.ErrorText.String() != "" {
						uikit.Text(c, task.ErrorText.String(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneDanger})
					}
				})
			}
		})
		uikit.Scrollbars(c, parts.Panel, list, &d.scroll, uikit.ScrollbarProps{Label: locales.T("messageTransferListScrollbar")})
	}
	if d.deleteError.String() != "" {
		uikit.Banner(c, d.deleteError.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
	} else if d.saving {
		status := locales.T("sessionWaitingForTransfers")
		if len(tasks) == 0 {
			status = locales.T("sessionDeleting")
		}
		uikit.Text(c, status, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
	} else if needsCancellation {
		uikit.Text(c, locales.T("sessionCancelTransfersNotice"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
	}
	ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
		uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{Disabled: d.saving}).OnClick(parts.RequestDismiss)
		label := locales.T("commonDelete")
		if needsCancellation {
			label = locales.T("sessionCancelTransfersAndDelete")
		}
		if d.saving {
			label = locales.T("messageProcessing2")
		}
		confirm = uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonDanger, Disabled: d.saving}).Clicked()
	})
	return confirm
}

func (a *app) confirmDeleteSite() {
	page := a.page()
	d := &page.draft
	d.saving, d.deleteError = true, locales.Text{}
	a.beginSiteDeletion(d.deleteProfileID, func(err error) {
		d.saving = false
		if err != nil {
			d.deleteError = locales.ErrorText(err)
			return
		}
		page.draft.modal.Close()
	})
}

type fileEntry struct {
	name, path         string
	size               int64
	dir                bool
	symlink            bool
	modified           time.Time
	permissions, owner string
}

type filePaneEntriesCache struct {
	valid   bool
	path    string
	query   string
	raw     []fileEntry
	sort    ui.SortOrder
	sortBy  []ui.SortOrder
	entries []fileEntry
	rows    *filePaneRowCache
}

type filePaneRowCache struct {
	entries []fileEntry
	locale  string
	kinds   []uikit.FileKind
	values  [][]string
}

func (c *filePaneRowCache) get(index int) (uikit.FileKind, []string) {
	if c == nil || index < 0 || index >= len(c.entries) {
		return uikit.FileRegular, nil
	}
	if c.values[index] == nil {
		c.kinds[index], c.values[index] = fileTableRowData(c.entries[index], c.locale)
	}
	return c.kinds[index], c.values[index]
}

type filePaneState struct {
	loading      bool
	errorText    locales.Text
	path         string
	remote       bool
	directories  map[string][]fileEntry
	entriesCache filePaneEntriesCache
	table        uikit.TableState
	scroll       ui.ScrollState
	focus        ui.Handle
	history      []string
	historyIndex int
	query        string
	searchOpen   bool
	search       ui.Handle
	reveal       string
	hoverFolder  string
	hoverStarted time.Time
}

type fileWorkspaceState struct {
	localOpen, activeRemote bool
	ratio                   float32
	localPaths              map[string]string
	resizing                bool
	notice                  *uikit.ToastProps
	dialog                  *fileActionDialog
	conflict                *fileConflict
	drag                    *fileDrag
	dragSeen                bool
}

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

type fileDrag struct {
	afterCancel       func()
	publishDirectory  func()
	publishDisconnect func()
	session           *fileSession
	remote            bool
	entries           []fileEntry
}

func (d *fileDrag) cancelRequested() bool {
	return d.afterCancel != nil || d.publishDirectory != nil || d.publishDisconnect != nil
}

type fileConflict struct {
	session      *fileSession
	sourceRemote bool
	entries      []fileEntry
	target       string
	index        int
	applyAll     bool
	choice       int
	ctx          context.Context
	reply        chan transferConflictChoice
	task         *transferTask
}

func newFilePane(remote bool) *filePaneState {
	p := &filePaneState{
		remote: remote, directories: map[string][]fileEntry{}, historyIndex: -1,
		table: uikit.TableState{Cursor: -1, Sort: ui.SortOrder{Column: "name"}},
	}
	if !remote {
		p.path = "~"
	}
	return p
}

func (p *filePaneState) entries() []fileEntry {
	raw := p.directories[p.path]
	cache := &p.entriesCache
	sameRaw := len(raw) == len(cache.raw) && (len(raw) == 0 || &raw[0] == &cache.raw[0])
	if cache.valid && sameRaw && cache.path == p.path && cache.query == p.query &&
		cache.sort == p.table.Sort && slices.Equal(cache.sortBy, p.table.SortBy) {
		return cache.entries
	}
	entries := make([]fileEntry, 0, len(raw))
	query := strings.ToLower(p.query)
	for _, entry := range raw {
		if query == "" || strings.Contains(strings.ToLower(entry.name), query) {
			entries = append(entries, entry)
		}
	}
	orders := p.table.SortBy
	if len(orders) == 0 && p.table.Sort.Column != "" {
		orders = []ui.SortOrder{p.table.Sort}
	}
	slices.SortStableFunc(entries, func(a, b fileEntry) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		for _, order := range orders {
			comparison := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
			switch order.Column {
			case "size":
				comparison = cmp.Compare(a.size, b.size)
			case "modified":
				comparison = a.modified.Compare(b.modified)
			}
			if order.Descending {
				comparison = -comparison
			}
			if comparison != 0 {
				return comparison
			}
		}
		return 0
	})
	cache.valid, cache.path, cache.query, cache.raw = true, p.path, p.query, raw
	cache.sort, cache.sortBy = p.table.Sort, slices.Clone(p.table.SortBy)
	cache.entries, cache.rows = entries, nil
	return entries
}

func (p *filePaneState) rowCacheFor(entries []fileEntry, formatLocale string) *filePaneRowCache {
	cache := &p.entriesCache
	sameEntries := cache.rows != nil && cache.rows.locale == formatLocale &&
		len(cache.rows.entries) == len(entries) &&
		(len(entries) == 0 || &cache.rows.entries[0] == &entries[0])
	if sameEntries {
		return cache.rows
	}
	rows := &filePaneRowCache{
		entries: entries,
		locale:  formatLocale,
		kinds:   make([]uikit.FileKind, len(entries)),
		values:  make([][]string, len(entries)),
	}
	cache.rows = rows
	return rows
}

func (p *filePaneState) selection() []fileEntry {
	if p.table.Selection.Len() == 0 {
		return nil
	}
	return p.selectionFromEntries(p.entries())
}

func (p *filePaneState) selectionFromEntries(entries []fileEntry) []fileEntry {
	count := p.table.Selection.Len()
	if count == 0 {
		return nil
	}
	selected := make([]fileEntry, 0, min(count, len(entries)))
	for _, entry := range entries {
		if p.table.Selection.Has(entry.path) {
			selected = append(selected, entry)
		}
	}
	return selected
}

func (a *app) navigateFiles(c *ui.Context, session *fileSession, pane *filePaneState, target string) {
	a.queueFileDirectory(session, pane, fileNavigation{path: target, historyIndex: -1})
}

func (a *app) fileHistory(c *ui.Context, session *fileSession, pane *filePaneState, delta int) {
	index := pane.historyIndex + delta
	if index < 0 || index >= len(pane.history) {
		return
	}
	a.queueFileDirectory(session, pane, fileNavigation{path: pane.history[index], historyIndex: index})
}

func fileWritable(pane *filePaneState, target string) bool {
	// ACLs and server permissions are authoritative at I/O time.
	return !pane.loading && target != ""
}

func (a *app) requestFileTransfer(c *ui.Context, drag fileDrag, target *filePaneState, directory string) {
	if drag.remote == target.remote || len(drag.entries) == 0 {
		return
	}
	a.enqueueFiles(c, drag.session, drag.remote, slices.Clone(drag.entries), directory)
}

func (a *app) resolveFileConflicts(c *ui.Context) {
	conflict := a.files.conflict
	if conflict == nil {
		return
	}
	if conflict.applyAll {
		conflict.task.Job.Batch.Policy.Store(int32(conflict.choice))
		a.persistTransfers()
	}
	select {
	case conflict.reply <- transferConflictChoice{choice: conflict.choice, applyAll: conflict.applyAll}:
	default:
	}
	a.transfers.conflicts = slices.DeleteFunc(a.transfers.conflicts, func(candidate *fileConflict) bool { return candidate == conflict })
	a.files.conflict = nil
	a.advanceTransferConflicts()
}

func (a *app) completeFileTransfer(task *transferTask) {
	view := task.View
	if view == nil || !slices.Contains(a.fileSessions, view) || !task.SourceRemote && !sameTransferView(view, task.Session) {
		return
	}
	pane := view.remote
	if task.SourceRemote {
		pane = view.local
	}
	if pane.remote && view.state != connected {
		return
	}
	a.refreshFilePane(view, pane)
}

func (a *app) revealTransferredFile(c *ui.Context, task *transferTask) {
	if task.SourceRemote {
		location, err := localFileLocation(transfer.Join(false, task.TargetPath, task.Entry.Name))
		if err != nil {
			uikit.Toast(
				c,
				uikit.ToastProps{ID: "transfer-reveal-error", Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToLocateFile"), Detail: locales.ErrorText(err)},
			)
			return
		}
		a.sshWorkers.Go(func() {
			_, err := os.Lstat(location)
			if a.ctx.Err() != nil {
				return
			}
			a.window.Update(func() {
				if err != nil {
					a.files.notice = &uikit.ToastProps{ID: "transfer-reveal-error", Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToLocateFile"), Detail: locales.ErrorText(err)}
					return
				}
				mygo.Shell.ShowItemInFolder(location)
			})
		})
		return
	}
	view := task.View
	if !sameTransferView(view, task.Session) || !slices.Contains(a.fileSessions, view) {
		view = nil
	}
	index := slices.Index(a.fileSessions, view)
	if view == nil {
		endpoint := task.Session.endpoint
		profile := hostID(slices.IndexFunc(a.hosts, func(candidate host) bool {
			return candidate.session.ID == endpoint.session.ID && candidate.protocol == endpoint.protocol
		}))
		view = a.newFileSession(profile, endpoint, task.Session.temporary || profile < 0, task.Session.connection)
		view.ftpSecret = task.Session.ftpSecret
		a.fileSessions = append(a.fileSessions, view)
		index = len(a.fileSessions) - 1
	}
	// A separate destination browser does not acquire this task's ownership.
	a.switchSection(sectionFiles)
	a.activeFile = index
	if view.state != connected && view.state != connecting {
		a.startFileSession(view, false)
	}
	pane := view.remote
	pane.reveal = transfer.Join(pane.remote, task.TargetPath, task.Entry.Name)
	pane.query = ""
	a.files.activeRemote = pane.remote
	a.queueFileDirectory(view, pane, fileNavigation{path: task.TargetPath, historyIndex: -1})
	pane.focus.Focus()
}

func (a *app) fileDialogs(c *ui.Context) {
	if a.files.dialog != nil {
		if a.files.dialog.kind == "preview" {
			a.filePreviewModal(c, a.files.dialog)
		} else {
			a.fileActionModal(c)
		}
	}
	if a.files.conflict != nil {
		a.fileConflictModal(c)
	}
}

func (a *app) filePreviewModal(c *ui.Context, dialog *fileActionDialog) {
	t := theme.Current()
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
		Title: locales.T("messageFilePreview"), Subtitle: locales.Named("filesPreviewSubtitle", "source", source, "kind", kind), Icon: uikit.IconSVG(icon), Width: t.Size.HostDialogWidth,
		CloseLabel: locales.T("messageCloseFilePreview"), Motion: a.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				uikit.Button(c, locales.T("messageCopyPath"), uikit.ButtonProps{Icon: uikit.IconCopy}).OnClick(func() { mygo.Clipboard.WriteText(entry.path) })
				ui.Spacer(c)
				uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(parts.RequestDismiss)
			})
		},
	}, func(parts uikit.ModalParts) {
		scroll := ui.Local(parts.Panel, "uikit.file-preview.scroll", func() ui.ScrollState { return ui.ScrollState{} })
		scroller := ui.Scroll(c).FillWidth().MinHeight(0).Shrink(1).TrackScroll(scroll).Children(func() {
			uikit.ModalBody(c).Children(func() {
				uikit.KeyValue(c, []uikit.KV{
					{Key: locales.T("commonName"), Value: entry.name}, {Key: locales.T("messageType"), Value: kind}, {Key: locales.T("messageSize"), Value: transferBytes(entry.size)},
					{Key: locales.T("messageModified"), Value: localizedDate(entry.modified, i18n.MediumStyle, i18n.MediumStyle)},
					{Key: locales.T("messagePermissions"), Value: entry.permissions, Mono: true}, {Key: locales.T("messageOwner"), Value: entry.owner},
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
		a.files.dialog = nil
	}
}

func (a *app) fileActionModal(c *ui.Context) {
	t := theme.Current()
	dialog := a.files.dialog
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
		Compact:    true, Width: t.Size.HostDialogWidth, Title: title, Disabled: dialog.busy, Motion: a.motion(c),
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
			uikit.Banner(c, dialog.errorText.String(), uikit.BannerProps{Tone: uikit.ToneDanger, Icon: sessionAlertIcon})
		}
		ui.Row(c).Key("actions").Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			clicked = uikit.Button(c, action, uikit.ButtonProps{
				Variant: variant, Disabled: nameError != "", Loading: dialog.busy,
				Motion: a.motion(c),
			}).Clicked()
		})
	})
	if (clicked || submitted || result.Submit) && nameError == "" {
		if a.applyFileAction(c, dialog) {
			current.SetDirty(false)
			dialog.modal.Close()
			return
		}
	}
	if !open {
		a.files.dialog = nil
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

func (a *app) fileConflictModal(c *ui.Context) {
	t := theme.Current()
	conflict := a.files.conflict
	entry := conflict.entries[conflict.index]
	open := true
	var choice int
	result := uikit.Modal(c.Key(conflict), &open, uikit.ModalProps{
		Compact: true, Width: t.Size.HostDialogWidth, Title: locales.T("messageAnItemWithThisNameAlreadyExists"), Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, entry.name, uikit.TextProps{Style: uikit.TextHeadline})
		uikit.Text(
			c,
			locales.T("messageDestination")+transfer.Join(!conflict.sourceRemote, conflict.target, entry.name),
			uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary},
		)
		uikit.Checkbox(c, &conflict.applyAll, locales.T("messageApplyThisChoiceToAllConflicts"), uikit.CheckProps{Motion: a.motion(c)})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			if uikit.Button(c, locales.T("messageSkip"), uikit.ButtonProps{}).Clicked() {
				choice = 2
			}
			if uikit.Button(c, locales.T("messageKeepBoth"), uikit.ButtonProps{}).Clicked() {
				choice = 3
			}
			if uikit.Button(c, locales.T("messageOverwrite"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked() {
				choice = 1
			}
		})
	})
	if choice == 0 && result.Submit {
		choice = 1
	}
	if choice != 0 {
		conflict.choice = choice
		result.Close()
	}
	if !open {
		if conflict.choice != 0 {
			a.resolveFileConflicts(c)
		} else {
			a.cancelFileConflict()
		}
	}
}

type filePreferencesState struct {
	save    preferenceSaveState
	loadErr error
}

type filePreferences struct {
	LocalPaneOpen         bool              `json:"localPaneOpen"`
	LocalRatio            float32           `json:"localRatio"`
	LocalPaths            map[string]string `json:"localPaths"`
	TransferDockCollapsed bool              `json:"transferDockCollapsed"`
	TransferFilter        int               `json:"transferFilter"`
	TransferDockHeight    float32           `json:"transferDockHeight,omitempty"`
}

func (a *app) fileSiteKey(session *fileSession) string {
	if session.temporary {
		return ""
	}
	return session.endpoint.session.ID
}

func (a *app) restoreFileSession(session *fileSession) {
	// New tabs use configured directories; workspace restoration reapplies saved paths separately.
	local := a.prefs.DefaultLocalDir
	if options := session.config.Files; options != nil {
		if options.LocalDir != "" {
			local = options.LocalDir
		}
		if options.RemoteDir != "" {
			session.remote.path = options.RemoteDir
			session.remote.history = []string{options.RemoteDir}
			session.remote.historyIndex = 0
		}
	}
	if local != "" {
		session.local.path = local
		session.local.history = []string{local}
		session.local.historyIndex = 0
	}
}

func (a *app) refreshFileInitialDirectories(session *fileSession, previous fileOptions) {
	options := session.config.Files
	reset := func(pane *filePaneState, location string) {
		pane.path, pane.history, pane.historyIndex = location, nil, -1
		pane.directories = map[string][]fileEntry{}
		pane.query, pane.errorText, pane.reveal, pane.hoverFolder = "", locales.Text{}, "", ""
		pane.table.Clear()
		pane.table.List.ScrollTo(0, 0)
		pane.scroll = ui.ScrollState{Handle: pane.scroll.Handle}
	}
	if options.RemoteDir != previous.RemoteDir {
		reset(session.remote, options.RemoteDir)
	}
	if options.LocalDir != previous.LocalDir {
		// Cancel an outstanding listing before the old runtime can publish its path.
		a.closeLocalFiles(session)
		location := options.LocalDir
		if location == "" {
			location = a.prefs.DefaultLocalDir
		}
		if location == "" {
			location = "~"
		}
		reset(session.local, location)
		if key := a.fileSiteKey(session); key != "" {
			a.files.localPaths[key] = location
		}
	}
}

func (a *app) loadFilePreferences() error {
	err := a.readFilePreferences()
	a.filePrefs.loadErr = err
	return err
}

func (a *app) readFilePreferences() error {
	var data []byte
	found, err := a.store.ReadSetting(a.ctx, "files", &data)
	if err != nil || !found {
		return err
	}
	prefs := filePreferences{LocalRatio: theme.Current().Opacity.SplitDefaultRatio}
	if err := json.Unmarshal(data, &prefs); err != nil {
		return err
	}
	if prefs.LocalRatio <= 0 || prefs.LocalRatio >= 1 || prefs.TransferFilter < 0 || prefs.TransferFilter > 2 || prefs.TransferDockHeight < 0 {
		return locales.Errf("messageInvalidFilePaneSettings")
	}
	a.files.localOpen, a.files.ratio = prefs.LocalPaneOpen, prefs.LocalRatio
	a.files.localPaths = maps.Clone(prefs.LocalPaths)
	if a.files.localPaths == nil {
		a.files.localPaths = map[string]string{}
	}
	a.transfers.collapsed, a.transfers.filter = prefs.TransferDockCollapsed, prefs.TransferFilter
	a.transfers.dockHeight = prefs.TransferDockHeight
	return nil
}

func (a *app) saveFilePreferences(c *ui.Context) {
	if err := a.writeFilePreferences(); err != nil {
		uikit.Toast(
			c,
			uikit.ToastProps{ID: locales.T("messageUnableToSaveFileTransferPreferences") + err.Error(), Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToSaveFileTransferPreferences2"), Detail: locales.ErrorText(err)},
		)
	}
}

func (a *app) writeFilePreferences() error {
	if a.filePrefs.loadErr != nil {
		return locales.Errf("messageTheOriginalConfigurationCouldNotBeReadOverwritingBlocked", a.filePrefs.loadErr)
	}
	a.filePrefs.save = preferenceSaveState{dirty: true}
	if a.window != nil {
		a.window.Invalidate()
	}
	return nil
}

func (a *app) tickFilePreferences(c *ui.Context) {
	if !a.filePrefs.save.ready(c) {
		return
	}
	data, err := a.filePreferencesData()
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveFileTransferPreferences2"), err)
		return
	}
	a.persist(
		func() error { return a.store.SaveSetting(a.ctx, "files", data) },
		func(err error) { a.persistenceNotice(locales.Fn("messageUnableToSaveFileTransferPreferences2"), err) },
	)
}

func (a *app) filePreferencesData() ([]byte, error) {
	if a.filePrefs.loadErr != nil {
		return nil, locales.Errf("messageTheOriginalConfigurationCouldNotBeReadOverwritingBlocked", a.filePrefs.loadErr)
	}
	prefs := filePreferences{LocalPaneOpen: a.files.localOpen, LocalRatio: a.files.ratio, LocalPaths: a.files.localPaths,
		TransferDockCollapsed: a.transfers.collapsed, TransferFilter: a.transfers.filter, TransferDockHeight: a.transfers.dockHeight}
	return json.Marshal(prefs)
}

func (a *app) applyFileAction(c *ui.Context, dialog *fileActionDialog) bool {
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
	a.sshWorkers.Go(func() {
		var err error
		var reveal string
		switch kind {
		case "mkdir":
			reveal = transfer.Join(remote, directory, name)
			err = client.Mkdir(ctx, reveal)
		case "rename":
			reveal = transfer.Join(remote, directory, name)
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
		a.window.Update(func() {
			dialog.busy = false
			if err != nil {
				dialog.errorText = locales.ErrorText(err)
				if a.files.dialog != dialog {
					a.files.notice = &uikit.ToastProps{ID: "file-action-error", Tone: uikit.ToneDanger, Title: locales.Key("messageFileOperationFailed"), Detail: locales.ErrorText(err)}
				}
			} else {
				if a.files.dialog == dialog {
					dialog.modal.Close()
				}
				pane.table.Clear()
				pane.reveal = reveal
			}
			if run.ctx.Err() == nil {
				a.refreshFilePane(dialog.session, pane)
			}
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
