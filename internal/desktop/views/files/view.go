package filesview

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

const maxClosedTabs = 20

var (
	_ host.ModalSource         = (*View)(nil)
	_ coreapp.ConflictResolver = (*View)(nil)
)

// View owns the dual-pane file browser sessions, file operation modals,
// transfer dock projection, and Ch3 transfer conflict queue.
type View struct {
	deps Deps

	ctx     context.Context
	cancel  context.CancelFunc
	ownedWG sync.WaitGroup
	closed  atomic.Bool

	sessions     []*fileSession
	closedTabs   []*fileSession
	active       int
	nextSession  int
	nextGroup    int
	tabScroll    ui.ScrollState
	localOpen    bool
	activeRemote bool
	ratio        float32
	localPaths   map[string]string
	resizing     bool

	dialog         *fileActionDialog
	closeRequest   *fileSession
	closeConfirmed bool
	drag           *fileDrag
	dragSeen       bool

	transfers            transferDockState
	lastTransferWriteErr string

	conflictMu           sync.Mutex
	activeConflict       *fileConflict
	conflicts            []*fileConflict
	activeConflictViewID string
	dialogOpen           bool
}

// New constructs a standalone file browser and transfer dock view.
func New(deps Deps) *View {
	parent := context.Background()
	if deps.Context != nil {
		if c := deps.Context(); c != nil {
			parent = c
		}
	} else if deps.App != nil {
		if c := deps.App.Context(); c != nil {
			parent = c
		}
	}
	ctx, cancel := context.WithCancel(parent)
	v := &View{
		deps:         deps,
		ctx:          ctx,
		cancel:       cancel,
		activeRemote: true,
		ratio:        svccatalog.DefaultFileSplitRatio,
		localPaths:   map[string]string{},
	}
	v.SyncFilePrefs()
	return v
}

// Close cancels lifetime work, rejects pending conflicts, disconnects active
// sessions, and waits for internally owned worker goroutines.
func (v *View) Close() {
	if v == nil {
		return
	}
	if v.closed.Swap(true) {
		return
	}
	if v.cancel != nil {
		v.cancel()
	}
	v.CancelAllConflicts()
	v.ownedWG.Wait()
	v.ClearTransientGestures()
	for _, session := range v.sessions {
		v.disconnectSession(session)
		v.closeLocalFiles(session)
	}
}

// Busy reports whether an asynchronous file mutation (mkdir, rename, delete) is
// currently executing and should guard application quit.
func (v *View) Busy() bool {
	return v != nil && v.dialog != nil && v.dialog.busy
}

// ActiveModal implements host.ModalSource and reports the active modal
// identifier owned by the file view, or "" when none is open.
func (v *View) ActiveModal() string {
	if v == nil {
		return ""
	}
	if v.dialog != nil {
		return "file-dialog"
	}
	if v.currentConflict() != nil {
		return "file-conflict"
	}
	if v.closeRequest != nil {
		return "close-file-tab"
	}
	return ""
}

// SyncFilePrefs reloads file pane and transfer dock preferences from App.Catalog()
// when no file-prefs load error is present.
func (v *View) SyncFilePrefs() error {
	if v == nil || v.deps.App == nil {
		return nil
	}
	loadErr := v.deps.App.Catalog().LoadErrors().FilePrefs
	if loadErr != nil {
		return loadErr
	}
	v.ApplyFilePrefs(v.deps.App.Catalog().Snapshot().FilePrefs)
	return nil
}

// ApplyFilePrefs updates the view's local pane and transfer dock preferences.
func (v *View) ApplyFilePrefs(prefs svccatalog.FilePrefs) {
	if v == nil {
		return
	}
	v.localOpen = prefs.LocalPaneOpen
	if prefs.LocalRatio > 0 && prefs.LocalRatio < 1 {
		v.ratio = prefs.LocalRatio
	} else {
		v.ratio = svccatalog.DefaultFileSplitRatio
	}
	v.localPaths = maps.Clone(prefs.LocalPaths)
	if v.localPaths == nil {
		v.localPaths = map[string]string{}
	}
	v.transfers.collapsed = prefs.TransferDockCollapsed
	if prefs.TransferFilter >= 0 && prefs.TransferFilter <= 2 {
		v.transfers.filter = prefs.TransferFilter
	} else {
		v.transfers.filter = 0
	}
	if prefs.TransferDockHeight >= 0 {
		v.transfers.dockHeight = prefs.TransferDockHeight
	} else {
		v.transfers.dockHeight = 0
	}
}

// FilePrefs returns a deep copy of the view's current persistable FilePrefs.
func (v *View) FilePrefs() svccatalog.FilePrefs {
	if v == nil {
		return svccatalog.DefaultFilePrefs()
	}
	return svccatalog.FilePrefs{
		LocalPaneOpen:         v.localOpen,
		LocalRatio:            v.ratio,
		LocalPaths:            maps.Clone(v.localPaths),
		TransferDockCollapsed: v.transfers.collapsed,
		TransferFilter:        v.transfers.filter,
		TransferDockHeight:    v.transfers.dockHeight,
	}
}

func (v *View) writeFilePreferences() error {
	prefs := v.FilePrefs()
	if v.deps.App != nil {
		if loadErr := v.deps.App.Catalog().LoadErrors().FilePrefs; loadErr != nil {
			return locales.Errf("messageTheOriginalConfigurationCouldNotBeReadOverwritingBlocked", loadErr)
		}
		if err := v.deps.App.Catalog().UpdateFilePrefs(prefs); err != nil {
			return err
		}
	} else if err := svccatalog.ValidateFilePrefs(prefs); err != nil {
		return err
	}
	if v.deps.SaveFilePrefs != nil {
		v.deps.SaveFilePrefs(prefs.Clone())
	}
	v.markDirty()
	return nil
}

func (v *View) saveFilePreferences() {
	if err := v.writeFilePreferences(); err != nil {
		v.showToast(host.Toast{
			ID:         locales.T("messageUnableToSaveFileTransferPreferences") + err.Error(),
			Tone:       uikit.ToneDanger,
			TitleText:  locales.Key("messageUnableToSaveFileTransferPreferences2"),
			DetailText: locales.ErrorText(err),
		})
	}
}

// Render builds the file workspace (empty state, connection state, or dual-pane
// file browser) and the bottom transfer dock.
func (v *View) Render(c *ui.Context) ui.Element {
	v.dragSeen = false
	v.tickTransfers()
	t := v.theme()
	ws := uikit.FileWorkspace(c)
	ws.Children(func() {
		session := v.currentSession()
		if session == nil {
			uikit.EmptyState(c, uikit.EmptyProps{
				Kind:   uikit.EmptyFiles,
				Icon:   uikit.IconSVG(uikit.IconFiles),
				Title:  locales.T("messageSelectASiteToBrowseRemoteFiles"),
				Detail: locales.T("messageOpenAnSftpFtpSessionFromTheSiteSidebar"),
			})
		} else if session.state != connConnected {
			v.renderConnectionPage(c, session)
		} else {
			v.renderPanels(c, session)
		}
		minFileHeight := t.Size.FileToolbar + t.Size.ListRow + t.Size.ListRow + t.Size.StatusBar
		v.renderTransferDock(c, ws.Bounds().H-minFileHeight-8)
	})
	if v.drag != nil && !v.dragSeen {
		drag := v.drag
		v.drag = nil
		v.flushFileDrag(drag)
		c.AnimationFrame()
	}
	return ws
}

// RenderTitleBar renders the full file titlebar including optional leading
// controls, file session tabs, add-site menu, and optional trailing actions.
func (v *View) RenderTitleBar(c *ui.Context, opts TitleBarOptions) ui.Element {
	bar := uikit.TitleBar(c)
	if opts.Trailing == nil {
		bar.PaddingEnd(8)
	}
	bar.Children(func() {
		if opts.Leading != nil {
			opts.Leading(c)
		}
		var buildAdd func()
		if opts.BuildAdd != nil {
			buildAdd = func() { opts.BuildAdd(c) }
		}
		v.RenderTabs(c, buildAdd)
		if opts.Trailing != nil {
			uikit.TitleBarActions(c).Children(func() {
				opts.Trailing(c)
			})
		}
	})
	return bar
}

// RenderTabs renders the file session tab strip and add-site button. When
// buildAdd is nil, a default ScopeFiles catalog menu is rendered from App.Catalog().
func (v *View) RenderTabs(c *ui.Context, buildAdd func()) {
	if buildAdd == nil {
		buildAdd = func() { v.renderDefaultAddMenu(c) }
	}
	tabs := uikit.SessionTabs(c, uikit.SessionTabsProps{
		Scroll:    &v.tabScroll,
		ScrollKey: "file-session-tabs",
		Motion:    v.motion(c),
		BuildTabs: func(list ui.Element) {
			var closing *fileSession
			for index, session := range v.sessions {
				if v.renderTabButton(c, list, index, session) {
					closing = session
				}
			}
			if closing != nil {
				v.RequestCloseTab(slices.Index(v.sessions, closing))
			}
		},
		BuildAdd: buildAdd,
	})
	if tabs.Select >= 0 {
		v.SelectTab(tabs.Select)
	}
}

func (v *View) renderDefaultAddMenu(c *ui.Context) {
	label := locales.T("messageNewFileSession")
	var menu []uikit.MenuEntry
	if v.deps.App != nil {
		snap := v.deps.App.Catalog().Snapshot()
		hostsByID := make(map[string]svccatalog.HostRecord, len(snap.Hosts))
		for _, rec := range snap.Hosts {
			hostsByID[rec.ID] = rec
		}
		for _, group := range snap.Groups {
			if group.Scope != svccatalog.ScopeFiles {
				continue
			}
			entry := uikit.MenuEntry{ID: "group-" + group.ID, Label: group.Name}
			for _, id := range group.HostIDs {
				rec, ok := hostsByID[id]
				if !ok {
					continue
				}
				hostID := id
				entry.Children = append(entry.Children, uikit.MenuEntry{
					ID:       "host-" + hostID,
					Label:    rec.Endpoint.Name,
					OnChoose: func() { v.OpenHost(hostID) },
				})
			}
			entry.Disabled = len(entry.Children) == 0
			menu = append(menu, entry)
		}
	}
	add := uikit.IconButton(c, uikit.IconSVG(uikit.IconPlus), uikit.IconButtonProps{
		Key: label, Label: label, Variant: uikit.IconOnWindow,
	})
	uikit.MenuOn(c, add, menu, v.motion(c))
}

func (v *View) renderTabButton(c *ui.Context, list ui.Element, index int, session *fileSession) bool {
	ep := session.endpoint
	selected := v.active == index
	hint := fmt.Sprintf("%s@%s:%d", ep.User, ep.Host, ep.Port)
	switch session.state {
	case connConnecting:
		hint = locales.T("messageConnectingTo") + ep.Host + "…"
	case connDisconnected:
		hint = locales.T("messageDisconnectedSelectToReconnect")
	case connFailed:
		hint = session.errorText.String()
	}
	props := uikit.SessionTabProps{
		Key:          session,
		Title:        ep.Name,
		Hint:         hint,
		Selected:     selected,
		Variant:      uikit.SessionTabFiles,
		State:        connectionIndicatorState(session.state),
		CloseLabel:   locales.T("messageCloseFileTab") + ep.Name,
		CloseIcon:    uikit.IconSVG(uikit.IconClose),
		ReduceMotion: v.reduceMotion(c),
	}
	button := uikit.SessionTab(c, props)
	input := uikit.SessionTabInput(c, list, button, index, len(v.sessions))
	if input.Select >= 0 {
		v.SelectTab(input.Select)
	}
	button.OnClick(func() {
		v.ActivateTab(slices.Index(v.sessions, session))
	})
	closing := input.Close
	menu := []uikit.MenuEntry{
		{
			ID:       "edit",
			Label:    locales.T("messageEditSession"),
			Icon:     uikit.IconEdit,
			Disabled: session.temporary || session.hostID == "" || v.deps.OnEditHost == nil,
			OnChoose: func() {
				if v.deps.OnEditHost != nil && session.hostID != "" {
					v.deps.OnEditHost(session.hostID)
				}
			},
		},
		{ID: "after-edit", Separator: true},
	}
	if session.state == connConnected || session.state == connConnecting {
		menu = append(menu, uikit.MenuEntry{
			ID:       "disconnect",
			Label:    locales.T("messageDisconnectFileSession"),
			Icon:     uikit.IconPause,
			OnChoose: func() { v.disconnectSession(session) },
		})
	} else {
		menu = append(menu, uikit.MenuEntry{
			ID:       "reconnect",
			Label:    locales.T("messageReconnect"),
			Icon:     uikit.IconRetry,
			OnChoose: func() { v.reconnectSession(session) },
		})
	}
	menu = append(menu,
		uikit.MenuEntry{ID: "before-close", Separator: true},
		uikit.MenuEntry{
			ID:       "close",
			Label:    locales.T("messageCloseTab"),
			Icon:     uikit.IconClose,
			Danger:   true,
			OnChoose: func() { closing = true },
		},
	)
	button.Children(func() {
		props.State = connectionIndicatorState(session.state)
		parts := uikit.SessionTabContents(c, button, props)
		parts.Close.OnClick(func() { v.RequestCloseTab(slices.Index(v.sessions, session)) })
		uikit.ContextMenuOn(c, button, menu, v.motion(c), parts.Close)
	})
	return closing
}

// RenderModals renders all active modals owned by the file view (file preview,
// mkdir/rename/delete dialogs, Ch3 conflict dialog, and close confirmation).
func (v *View) RenderModals(c *ui.Context) {
	v.renderDialogs(c)
	v.renderCloseTabModal(c)
}

// Tick refreshes transfer write-error / failure-notice toasts and advances
// queued conflicts even while another workspace section is visible.
func (v *View) Tick() {
	v.tickTransfers()
}

// OnTransferComplete handles core transfer completion callbacks by refreshing
// the destination pane on the UI thread.
func (v *View) OnTransferComplete(task svctransfer.TaskSnapshot) {
	if task.Owner != svctransfer.OwnerDesktop {
		return
	}
	v.runOnUI(func() {
		v.completeTransfer(task)
		v.markDirty()
	})
}

// OpenHost opens a new file session tab for the saved catalog host hostID.
// When hostID refers to an SSH host, it opens a temporary SFTP session against
// that endpoint.
func (v *View) OpenHost(hostID string) {
	if v == nil || v.deps.App == nil || hostID == "" {
		return
	}
	rec, ok := v.deps.App.Catalog().HostByID(hostID)
	if !ok {
		return
	}
	ep := svccatalog.CloneEndpoint(rec.Endpoint)
	temporary := false
	profileID := rec.ID
	if rec.Scope() != svccatalog.ScopeFiles {
		ep.Protocol = "sftp"
		ep.SSH = nil
		if ep.Files == nil {
			ep.Files = &profile.FileOptions{Encoding: "UTF-8"}
		}
		temporary = true
		profileID = ""
	}
	session := v.newFileSession(profileID, ep, temporary, nil, "")
	v.sessions = append(v.sessions, session)
	v.active = len(v.sessions) - 1
	v.notifyActiveViewsChanged()
	v.notifyWorkspaceChanged()
	v.startSession(session, false)
	if v.isFilesSectionActive() {
		v.FocusActivePane()
	}
	v.markDirty()
}

// OpenEndpoint opens an ad-hoc temporary SFTP/FTP file session tab with an
// optional temporary password forwarded to conn.Service.
func (v *View) OpenEndpoint(ep profile.Endpoint, tempPassword string) {
	if v == nil {
		return
	}
	ep = svccatalog.CloneEndpoint(ep)
	switch strings.ToLower(ep.Protocol) {
	case "", "ssh":
		ep.Protocol = "sftp"
	case "ftps":
		ep.Protocol = "ftp"
		if ep.Files == nil {
			ep.Files = &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "explicit"}
		} else if ep.Files.FTPTLS == "" || ep.Files.FTPTLS == "none" {
			ep.Files.FTPTLS = "explicit"
		}
	}
	svccatalog.InitializeEndpoint(&ep)
	session := v.newFileSession("", ep, true, nil, tempPassword)
	v.sessions = append(v.sessions, session)
	v.active = len(v.sessions) - 1
	v.notifyActiveViewsChanged()
	v.notifyWorkspaceChanged()
	v.startSession(session, false)
	if v.isFilesSectionActive() {
		v.FocusActivePane()
	}
	v.markDirty()
}

// TabCount returns the number of open file session tabs.
func (v *View) TabCount() int {
	if v == nil {
		return 0
	}
	return len(v.sessions)
}

// ActiveTabIndex returns the zero-based index of the active file tab.
func (v *View) ActiveTabIndex() int {
	if v == nil {
		return 0
	}
	return v.active
}

// SelectTab switches the active file tab without forcing keyboard focus.
func (v *View) SelectTab(index int) {
	if v == nil || index < 0 || index >= len(v.sessions) {
		return
	}
	session := v.sessions[index]
	if index != v.active && v.deferDragAction(func() { v.SelectTab(slices.Index(v.sessions, session)) }) {
		return
	}
	if v.deps.OnBeforeActivateTab != nil {
		v.deps.OnBeforeActivateTab()
	}
	v.active = index
	v.syncConflictViewState()
	v.advanceConflicts()
	v.notifyWorkspaceChanged()
	v.markDirty()
}

// ActivateTab switches to the file tab at index and focuses its active pane.
func (v *View) ActivateTab(index int) {
	if v == nil || index < 0 || index >= len(v.sessions) {
		return
	}
	session := v.sessions[index]
	if index != v.active && v.deferDragAction(func() { v.ActivateTab(slices.Index(v.sessions, session)) }) {
		return
	}
	v.SelectTab(index)
	v.FocusActivePane()
}

// CycleTab moves the active file tab forward (+1) or backward (-1) with wrap.
func (v *View) CycleTab(direction int) {
	if v == nil || len(v.sessions) == 0 {
		return
	}
	next := (v.active + direction + len(v.sessions)) % len(v.sessions)
	v.ActivateTab(next)
}

// RequestCloseTab closes tab index immediately or opens the confirmation modal
// when ConfirmCloseActive is enabled and the session is connecting/connected.
func (v *View) RequestCloseTab(index int) {
	if v == nil || index < 0 || index >= len(v.sessions) {
		return
	}
	session := v.sessions[index]
	if session == nil {
		return
	}
	if v.deferDragAction(func() { v.RequestCloseTab(slices.Index(v.sessions, session)) }) {
		return
	}
	if v.preferences().ConfirmCloseActive && (session.state == connConnected || session.state == connConnecting) {
		v.closeRequest = session
		v.closeConfirmed = false
		v.markDirty()
		return
	}
	v.pushClosedTab(session)
	v.closeSessionAt(index)
	if v.deps.OnLastTabClosed != nil {
		v.deps.OnLastTabClosed()
	}
}

// CloseActiveTab requests closing the currently active file session tab.
func (v *View) CloseActiveTab() {
	if v == nil || len(v.sessions) == 0 {
		return
	}
	v.RequestCloseTab(v.active)
}

// ReconnectActive reconnects the active file tab when disconnected or failed.
func (v *View) ReconnectActive() {
	if session := v.currentSession(); session != nil && session.state != connConnected && session.state != connConnecting {
		v.reconnectSession(session)
	}
}

// ReopenClosedTab reopens the most recently closed file tab, reattaching its
// transfer ownership and reconnecting. Returns true if a tab was reopened.
func (v *View) ReopenClosedTab() bool {
	if v == nil || len(v.closedTabs) == 0 {
		return false
	}
	session := v.closedTabs[len(v.closedTabs)-1]
	v.closedTabs = v.closedTabs[:len(v.closedTabs)-1]
	v.sessions = append(v.sessions, session)
	v.active = len(v.sessions) - 1
	v.notifyActiveViewsChanged()
	v.reattachSessionTransfers(session)
	v.reconnectSession(session)
	v.notifyWorkspaceChanged()
	if v.isFilesSectionActive() {
		v.FocusActivePane()
	}
	v.markDirty()
	return true
}

// HasClosedTabs reports whether there is a recently closed file tab available
// to reopen.
func (v *View) HasClosedTabs() bool {
	return v != nil && len(v.closedTabs) > 0
}

// FocusActivePane directs keyboard focus to the active session's focused pane.
func (v *View) FocusActivePane() {
	if h := v.ActiveFocusHandle(); h != (ui.Handle{}) {
		h.Focus()
	}
}

// ActiveFocusHandle returns the ui.Handle of the currently focused pane in the
// active file tab (or zero handle when no file tab is open).
func (v *View) ActiveFocusHandle() ui.Handle {
	session := v.currentSession()
	if session == nil {
		return ui.Handle{}
	}
	if v.localOpen && !v.activeRemote {
		return session.local.focus
	}
	return session.remote.focus
}

// ToggleLocalPane toggles the dual-pane local drawer and persists FilePrefs.
func (v *View) ToggleLocalPane() {
	if v == nil {
		return
	}
	if v.deferDragAction(v.ToggleLocalPane) {
		return
	}
	v.localOpen = !v.localOpen
	if !v.localOpen {
		v.activeRemote = true
		if session := v.currentSession(); session != nil {
			session.remote.focus.Focus()
		}
	}
	v.saveFilePreferences()
}

// ActiveViewIDs returns the set of open file tab restore IDs for transfer
// service view reconciliation and detached-tab tracking.
func (v *View) ActiveViewIDs() map[string]bool {
	views := make(map[string]bool, len(v.sessions))
	if v == nil {
		return views
	}
	for _, s := range v.sessions {
		if s != nil && s.restoreID != "" {
			views[s.restoreID] = true
		}
	}
	return views
}

// OpenTabCountForHost returns the number of open file tabs bound to hostID.
func (v *View) OpenTabCountForHost(hostID string) int {
	if v == nil || hostID == "" {
		return 0
	}
	count := 0
	for _, s := range v.sessions {
		if s != nil && s.hostID == hostID {
			count++
		}
	}
	return count
}

// CloseByProfile closes all non-temporary file tabs bound to profileID and
// removes matching entries from the closed-tab history.
func (v *View) CloseByProfile(profileID string) {
	if v == nil || profileID == "" {
		return
	}
	changed := false
	for i := len(v.sessions) - 1; i >= 0; i-- {
		session := v.sessions[i]
		if !session.temporary && session.endpoint.ID == profileID {
			v.closeSessionAt(i)
			changed = true
		}
	}
	before := len(v.closedTabs)
	v.closedTabs = slices.DeleteFunc(v.closedTabs, func(candidate *fileSession) bool {
		return candidate != nil && !candidate.temporary && candidate.endpoint.ID == profileID
	})
	if len(v.closedTabs) != before {
		changed = true
	}
	if changed {
		v.notifyWorkspaceChanged()
		v.markDirty()
	}
}

// ClearSavedPasswordFlags clears cached PasswordSaved/PasswordRevision flags on
// open and closed file sessions whose profile ID is in profileIDs.
func (v *View) ClearSavedPasswordFlags(profileIDs map[string]bool) {
	if v == nil || len(profileIDs) == 0 {
		return
	}
	clearSession := func(s *fileSession) {
		if s == nil || !profileIDs[s.endpoint.ID] {
			return
		}
		s.endpoint.PasswordSaved = false
		s.endpoint.PasswordRevision = ""
	}
	for _, s := range v.sessions {
		clearSession(s)
	}
	for _, s := range v.closedTabs {
		clearSession(s)
	}
}

// HasGatewayRef reports whether any open or closed file session captures
// gatewayID in its frozen gateway route.
func (v *View) HasGatewayRef(gatewayID string) bool {
	if v == nil || gatewayID == "" {
		return false
	}
	has := func(s *fileSession) bool {
		if s == nil {
			return false
		}
		if route := s.endpoint.GatewayRoute; route != nil {
			if slices.ContainsFunc(*route, func(h profile.GatewayHop) bool { return h.ID == gatewayID }) {
				return true
			}
		}
		if s.connection != nil && s.connection.endpoint.GatewayRoute != nil {
			if slices.ContainsFunc(*s.connection.endpoint.GatewayRoute, func(h profile.GatewayHop) bool { return h.ID == gatewayID }) {
				return true
			}
		}
		return false
	}
	return slices.ContainsFunc(v.sessions, has) || slices.ContainsFunc(v.closedTabs, has)
}

// HasSSHJumpRef reports whether any open or closed SFTP session uses profileID
// as an SSH jump hop in its captured gateway route.
func (v *View) HasSSHJumpRef(profileID string) bool {
	if v == nil || profileID == "" {
		return false
	}
	has := func(s *fileSession) bool {
		if s == nil {
			return false
		}
		checkRoute := func(route *[]profile.GatewayHop) bool {
			if route == nil {
				return false
			}
			for _, hop := range *route {
				if hop.SSH != nil && hop.SSH.ID == profileID {
					return true
				}
			}
			return false
		}
		if checkRoute(s.endpoint.GatewayRoute) {
			return true
		}
		return s.connection != nil && checkRoute(s.connection.endpoint.GatewayRoute)
	}
	return slices.ContainsFunc(v.sessions, has) || slices.ContainsFunc(v.closedTabs, has)
}

// KeyUseRefs returns the unique profile/hop IDs referencing managed SSH key
// keyID across open and recoverable file sessions.
func (v *View) KeyUseRefs(keyID string) []string {
	if v == nil || keyID == "" {
		return nil
	}
	refs := map[string]bool{}
	add := func(cfg profile.Config) {
		if cfg.KeyID == keyID {
			refs[cfg.ID] = true
		}
		if cfg.GatewayRoute != nil {
			for _, hop := range *cfg.GatewayRoute {
				if hop.SSH != nil && hop.SSH.KeyID == keyID {
					refs[hop.SSH.ID] = true
				}
			}
		}
	}
	inspect := func(s *fileSession) {
		if s == nil {
			return
		}
		add(s.endpoint.Config)
		if s.connection != nil {
			add(s.connection.endpoint.Config)
		}
	}
	for _, s := range v.sessions {
		inspect(s)
	}
	for _, s := range v.closedTabs {
		inspect(s)
	}
	out := make([]string, 0, len(refs))
	for id := range refs {
		out = append(out, id)
	}
	return out
}

// KeyUseCount returns the number of unique profile/hop references to managed
// SSH key keyID across open and recoverable file sessions.
func (v *View) KeyUseCount(keyID string) int {
	return len(v.KeyUseRefs(keyID))
}

// ClearTransientGestures cancels in-flight file drag or split-resize gestures
// and flushes any deferred directory/disconnect/action callbacks.
func (v *View) ClearTransientGestures() {
	if v == nil {
		return
	}
	v.resizing = false
	v.transfers.dockResizing = false
	drag := v.drag
	v.drag = nil
	v.flushFileDrag(drag)
}

// DeferDragAction defers action until an active file drag finishes, returning
// true when a file drag is currently in flight.
func (v *View) DeferDragAction(action func()) bool {
	if v == nil || v.drag == nil {
		return false
	}
	if v.drag.afterCancel == nil {
		v.drag.afterCancel = action
	}
	return true
}

func (v *View) deferDragAction(action func()) bool {
	if v.DeferDragAction(action) {
		return true
	}
	if v.deps.DeferDragAction != nil && v.deps.DeferDragAction(action) {
		return true
	}
	return false
}

func (v *View) flushFileDrag(drag *fileDrag) {
	if drag == nil {
		return
	}
	publishDir, publishDisc, afterCancel := drag.publishDirectory, drag.publishDisconnect, drag.afterCancel
	drag.publishDirectory, drag.publishDisconnect, drag.afterCancel = nil, nil, nil
	if publishDir != nil {
		publishDir()
	}
	if publishDisc != nil {
		publishDisc()
	}
	if afterCancel != nil {
		afterCancel()
	}
}

// WorkspaceSnapshot returns the file tabs, SFTP connection groups, and active
// tab index suitable for workspace persistence.
func (v *View) WorkspaceSnapshot() WorkspaceState {
	return v.WorkspaceSnapshotExcluding("")
}

// WorkspaceSnapshotExcluding returns the persistable file workspace state while
// omitting non-temporary sessions matching excludeProfileID.
func (v *View) WorkspaceSnapshotExcluding(excludeProfileID string) WorkspaceState {
	var snap workspace.Snapshot
	v.AppendWorkspaceSnapshot(&snap, excludeProfileID)
	return WorkspaceState{
		FileTabs:    snap.FileTabs,
		Connections: snap.Connections,
		ActiveFile:  snap.ActiveFile,
	}
}

// AppendWorkspaceSnapshot appends file tabs and non-colliding shared connection
// snapshots onto dst, updating dst.ActiveFile.
func (v *View) AppendWorkspaceSnapshot(dst *workspace.Snapshot, excludeProfileID string) {
	if v == nil || dst == nil {
		return
	}
	if dst.FileTabs == nil {
		dst.FileTabs = []workspace.FileTab{}
	}
	nextConnID := 0
	for _, conn := range dst.Connections {
		if conn.ID > nextConnID {
			nextConnID = conn.ID
		}
	}
	groups := map[*fileConnectionGroup]int{}
	connectionID := func(group *fileConnectionGroup) int {
		if group == nil {
			return 0
		}
		if id, exists := groups[group]; exists {
			return id
		}
		nextConnID++
		id := nextConnID
		groups[group] = id
		stored := snapshotWorkspaceSession(group.endpoint, true, 0)
		dst.Connections = append(dst.Connections, workspace.Connection{ID: id, Endpoint: stored.Endpoint})
		return id
	}
	activeFile := v.active
	for i, session := range v.sessions {
		if excludeProfileID != "" && !session.temporary && session.endpoint.ID == excludeProfileID {
			if i < activeFile {
				activeFile--
			}
			continue
		}
		dst.FileTabs = append(dst.FileTabs, workspace.FileTab{
			ID:         session.restoreID,
			Session:    snapshotWorkspaceSession(session.endpoint, session.temporary, connectionID(session.connection)),
			LocalPath:  session.local.path,
			RemotePath: session.remote.path,
		})
	}
	if len(dst.FileTabs) == 0 {
		activeFile = 0
	} else if activeFile >= len(dst.FileTabs) {
		activeFile = len(dst.FileTabs) - 1
	} else if activeFile < 0 {
		activeFile = 0
	}
	dst.ActiveFile = activeFile
}

func snapshotWorkspaceSession(endpoint profile.Endpoint, temporary bool, connection int) workspace.Session {
	stored := svccatalog.CloneEndpoint(endpoint)
	profileID := ""
	if !temporary {
		profileID = stored.ID
	}
	return workspace.Session{
		ProfileID:  profileID,
		Endpoint:   stored,
		Temporary:  temporary,
		Connection: connection,
	}
}

// RestoreWorkspace hydrates disconnected file tabs and their saved local/remote
// paths from a validated workspace snapshot.
func (v *View) RestoreWorkspace(saved *workspace.Snapshot) {
	if v == nil || saved == nil {
		return
	}
	groups := map[int]*fileConnectionGroup{}
	for _, conn := range saved.Connections {
		if isFTPProtocol(conn.Endpoint.Protocol) {
			continue
		}
		ep := svccatalog.CloneEndpoint(conn.Endpoint)
		groups[conn.ID] = v.newConnectionGroup(ep)
	}
	for _, stored := range saved.FileTabs {
		ep := svccatalog.CloneEndpoint(stored.Session.Endpoint)
		svccatalog.InitializeEndpoint(&ep)
		profileID := ""
		if !stored.Session.Temporary && stored.Session.ProfileID != "" && v.hasCatalogHost(stored.Session.ProfileID) {
			profileID = stored.Session.ProfileID
		}
		temporary := stored.Session.Temporary || profileID == ""
		var group *fileConnectionGroup
		if stored.Session.Connection > 0 && !isFTPProtocol(ep.Protocol) {
			group = groups[stored.Session.Connection]
		}
		session := v.newFileSession(profileID, ep, temporary, group, "")
		if stored.ID != "" {
			session.restoreID = stored.ID
		}
		if stored.LocalPath != "" {
			session.local.path = stored.LocalPath
			session.local.history = []string{stored.LocalPath}
			session.local.historyIndex = 0
		}
		session.remote.path, session.remote.history, session.remote.historyIndex = "", []string{}, -1
		if stored.RemotePath != "" {
			session.remote.path = stored.RemotePath
			session.remote.history = []string{stored.RemotePath}
			session.remote.historyIndex = 0
		}
		v.sessions = append(v.sessions, session)
	}
	if len(v.sessions) == 0 {
		v.active = 0
	} else if saved.ActiveFile >= 0 && saved.ActiveFile < len(v.sessions) {
		v.active = saved.ActiveFile
	} else {
		v.active = 0
	}
	v.notifyActiveViewsChanged()
	v.markDirty()
}

func (v *View) hasCatalogHost(id string) bool {
	if v.deps.App == nil || id == "" {
		return false
	}
	return v.deps.App.Catalog().HasHost(id)
}

func (v *View) currentSession() *fileSession {
	if v == nil || v.active < 0 || v.active >= len(v.sessions) {
		return nil
	}
	return v.sessions[v.active]
}

func (v *View) isFilesSectionActive() bool {
	if v.deps.Host == nil {
		return true
	}
	return v.deps.Host.CurrentSection() == host.SectionFiles
}

func (v *View) pushClosedTab(session *fileSession) {
	if session == nil {
		return
	}
	v.closedTabs = append(v.closedTabs, session)
	if excess := len(v.closedTabs) - maxClosedTabs; excess > 0 {
		clear(v.closedTabs[:excess])
		v.closedTabs = slices.Clone(v.closedTabs[excess:])
	}
}

func (v *View) closeSessionAt(index int) {
	if index < 0 || index >= len(v.sessions) {
		return
	}
	closed := v.sessions[index]
	v.disconnectSession(closed)
	v.closeLocalFiles(closed)
	if v.dialog != nil && v.dialog.session == closed {
		v.setDialog(nil)
	}
	if v.closeRequest == closed {
		v.closeRequest = nil
		v.closeConfirmed = false
	}
	closedActive := index == v.active
	v.sessions = slices.Delete(v.sessions, index, index+1)
	if v.deps.App != nil && closed.restoreID != "" {
		v.deps.App.Transfer().DetachView(closed.restoreID)
		if isFTPProtocol(closed.endpoint.Protocol) && !v.hasTransfersForRestoreID(closed.restoreID) {
			v.deps.App.Conn().CloseGroup(svcconn.ScopeTerminal, closed.restoreID)
		}
	}
	switch {
	case len(v.sessions) == 0:
		v.active = 0
	case index < v.active:
		v.active--
	case v.active >= len(v.sessions):
		v.active = len(v.sessions) - 1
	}
	v.notifyActiveViewsChanged()
	v.advanceConflicts()
	v.notifyWorkspaceChanged()
	if closedActive && len(v.sessions) > 0 && v.isFilesSectionActive() {
		v.FocusActivePane()
	}
	v.markDirty()
}

func (v *View) hasTransfersForRestoreID(restoreID string) bool {
	if v.deps.App == nil || restoreID == "" {
		return false
	}
	for _, task := range v.deps.App.Transfer().Snapshot().Tasks {
		if task.Owner == svctransfer.OwnerDesktop && (task.RestoreID == restoreID || task.ViewID == restoreID) {
			return true
		}
	}
	return false
}

func (v *View) setDialog(dialog *fileActionDialog) {
	v.dialog = dialog
	v.syncConflictViewState()
}

func (v *View) syncConflictViewState() {
	activeID := ""
	if v.isFilesSectionActive() {
		if session := v.currentSession(); session != nil {
			activeID = session.restoreID
		}
	}
	dialogOpen := v.dialog != nil
	v.conflictMu.Lock()
	v.activeConflictViewID = activeID
	v.dialogOpen = dialogOpen
	v.conflictMu.Unlock()
}
