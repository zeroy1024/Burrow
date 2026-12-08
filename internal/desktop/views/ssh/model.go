package sshview

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

type connectionState int

const (
	disconnected connectionState = iota
	connected
	connecting
	connectionFailed
)

func connectionIndicatorState(state connectionState) uikit.ConnState {
	return [...]uikit.ConnState{
		disconnected:     uikit.ConnDisconnected,
		connected:        uikit.ConnConnected,
		connecting:       uikit.ConnConnecting,
		connectionFailed: uikit.ConnError,
	}[state]
}

type workspaceTab struct {
	id int

	paneTab
	frame              ui.Handle
	zoomFrom, zoomMix  float32
	zoomPane           *remoteSession
	zoomBounds         ui.Rect
	relayout           paneRelayout
	layoutDuration     time.Duration
	layoutPending      bool
	layoutUntil        time.Time
	workspaceSize      ui.Point
	workspaceResizedAt time.Time
}

func (tab *workspaceTab) canSeparateSessions() bool {
	if tab == nil || tab.Root == nil {
		return false
	}
	sessions := tab.Root.Sessions()
	if len(sessions) < 2 {
		return false
	}
	for _, session := range sessions {
		if session.closing {
			return false
		}
	}
	return true
}

func (tab *workspaceTab) canClosePane(session *remoteSession) bool {
	if tab == nil || session == nil || session.closing || tab.Root.Find(session) == nil {
		return false
	}
	available := 0
	for _, candidate := range tab.Root.Sessions() {
		if !candidate.closing {
			available++
		}
	}
	return available > 1
}

type remoteSession struct {
	endpoint                    profile.Endpoint
	temporary                   bool
	tempPassword                string
	connection                  *sshConnectionGroup
	ssh                         *sshRuntime
	terminal                    *sshTerminal
	focusPending                bool
	id                          int
	host                        string
	state                       connectionState
	scroll                      vt.ScrollState
	focus                       ui.Handle
	transcript                  []vt.TextLine
	output                      []vt.TextLine
	hasNewOutput                bool
	hasBell                     bool
	cursorStarted               time.Time
	frame                       ui.Handle
	layoutRect                  ui.Rect
	contentWidth, contentHeight float32
	columns, rows               int
	closing                     bool
	closeMaximized              bool
	closeStarted                time.Time
	revealing                   bool
	revealStarted               time.Time
	splitFadePending            bool
	splitFadeStarted            time.Time
}

type closedWorkspaceTab struct {
	endpoint   profile.Endpoint
	temporary  bool
	connection *sshConnectionGroup
	host       string
}

type paneCloseRequest struct {
	tab     *workspaceTab
	session *remoteSession
}

func (v *View) currentTab() *workspaceTab {
	return v.tabs.Current()
}

// TabCount returns the number of open SSH workspace tabs.
func (v *View) TabCount() int {
	return len(v.tabs.Items)
}

// ActiveTabIndex returns the zero-based active SSH tab index.
func (v *View) ActiveTabIndex() int {
	return v.tabs.Active
}

// HasClosedTabs reports whether there is at least one recently closed SSH tab
// that can be reopened.
func (v *View) HasClosedTabs() bool {
	return len(v.closedTabs) > 0
}

func (v *View) newDisconnectedSession(id string, ep profile.Endpoint, temporary bool, connection *sshConnectionGroup) *remoteSession {
	ep = svccatalog.CloneEndpoint(ep)
	ep.Protocol = ""
	ep.Files = nil
	if ep.SSH == nil {
		ep.SSH = &profile.SSHOptions{}
	}
	v.nextSession++
	if connection == nil {
		connection = v.newSSHGroup(ep)
	}
	if connection.planErr == nil {
		ep.GatewayRoute = connection.endpoint.GatewayRoute
	}
	return &remoteSession{
		id:         v.nextSession,
		host:       id,
		endpoint:   ep,
		temporary:  temporary,
		connection: connection,
		scroll:     vt.NewBottomScrollState(),
	}
}

func disconnectSession(session *remoteSession) {
	if session == nil {
		return
	}
	running := terminalRunning(session)
	stopSSH(session)
	session.state = disconnected
	if running {
		// The terminal reports its end with [Disconnected], and its OnExit adds the hint.
		return
	}
	showSSHMessage(session, locales.T("messageSessionDisconnected2"))
	showReconnectHint(session, false)
}

// awaitingConnect reports whether the pane offers a new connection attempt.
func (session *remoteSession) awaitingConnect() bool {
	return session != nil && !session.closing && (session.state == disconnected || session.state == connectionFailed)
}

func appendSessionLines(session *remoteSession, lines ...vt.TextLine) {
	session.scroll.FollowEnd()
	session.output = append(session.output, lines...)
	const maxSessionMessageLines = 4000
	if excess := len(session.output) - maxSessionMessageLines; excess > 0 {
		clear(session.output[:excess])
		session.output = session.output[excess:]
		session.transcript = nil
	}
}

func (v *View) focusSession(tab *workspaceTab, session *remoteSession) {
	if tab == nil || session == nil || session.closing {
		return
	}
	tab.Focused = session
	// The target may still be waiting for its terminal view to be created.
	session.focusPending = true
	session.focus.Focus()
	session.markViewed()
}

func (session *remoteSession) markViewed() {
	session.hasNewOutput, session.hasBell = false, false
	session.cursorStarted = time.Time{}
}

// FocusActive focuses the active tab's focused SSH pane.
func (v *View) FocusActive() {
	if tab := v.currentTab(); tab != nil && tab.Focused != nil {
		v.focusSession(tab, tab.Focused)
	}
}

// SelectTab activates the tab at index and focuses its active pane.
func (v *View) SelectTab(index int) {
	v.activateTab(index)
}

// CycleTab advances the active SSH tab by direction (+1 or -1) with wraparound.
func (v *View) CycleTab(direction int) {
	count := len(v.tabs.Items)
	if count == 0 {
		return
	}
	next := (v.tabs.Active + direction + count) % count
	tab := v.tabs.Items[next]
	action := func() { v.activateTab(slices.Index(v.tabs.Items, tab)) }
	if !v.DeferDragAction(action) {
		action()
	}
}

// SelectPaneOrTab focuses pane index when the current tab has multiple panes,
// or activates tab index otherwise.
func (v *View) SelectPaneOrTab(index int) {
	if tab := v.currentTab(); tab != nil && tab.Root.Count() > 1 {
		sessions := tab.Root.Sessions()
		if index < 0 || index >= len(sessions) {
			return
		}
		target := sessions[index]
		action := func() { v.focusSession(tab, target) }
		if !v.DeferDragAction(action) {
			action()
		}
		return
	}
	if index < 0 || index >= len(v.tabs.Items) {
		return
	}
	tab := v.tabs.Items[index]
	action := func() { v.activateTab(slices.Index(v.tabs.Items, tab)) }
	if !v.DeferDragAction(action) {
		action()
	}
}

// StepPaneOrTab steps focus by delta (+1 / -1) across panes in a split tab, or
// across tabs when the active tab has a single pane.
func (v *View) StepPaneOrTab(delta int) {
	if tab := v.currentTab(); tab != nil && tab.Root.Count() > 1 {
		sessions := tab.Root.Sessions()
		if len(sessions) == 0 {
			return
		}
		idx := slices.Index(sessions, tab.Focused)
		if idx < 0 {
			idx = 0
		}
		v.SelectPaneOrTab((idx + delta + len(sessions)) % len(sessions))
		return
	}
	v.CycleTab(delta)
}

func (v *View) activateTab(index int) {
	if index < 0 || index >= len(v.tabs.Items) {
		return
	}
	v.selectTab(index)
	if tab := v.tabs.Items[index]; tab != nil && tab.Focused != nil {
		tab.Focused.focus.Focus()
	}
}

func (v *View) selectTab(index int) {
	if index < 0 || index >= len(v.tabs.Items) {
		return
	}
	v.tabs.Active = index
	if tab := v.tabs.Items[index]; tab != nil && tab.Focused != nil {
		tab.Focused.markViewed()
	}
	v.notifyWorkspaceChanged()
}

// OpenHost opens a new SSH tab for the saved catalog host identified by hostID
// and starts its connection.
func (v *View) OpenHost(hostID string) {
	ep, ok := v.catalogHostByID(hostID)
	if !ok {
		return
	}
	v.nextTab++
	session := v.newDisconnectedSession(hostID, ep, false, nil)
	v.tabs.Items = append(v.tabs.Items, &workspaceTab{id: v.nextTab, paneTab: workspace.NewTab(session)})
	v.activateTab(len(v.tabs.Items) - 1)
	v.startSSHSession(session, false)
}

// OpenEndpoint opens a new SSH tab for an explicit endpoint snapshot (such as
// a quick-connect or temporary session), optionally providing a one-time
// password for the initial dial.
func (v *View) OpenEndpoint(ep profile.Endpoint, tempPassword string) {
	ep = svccatalog.CloneEndpoint(ep)
	svccatalog.InitializeEndpoint(&ep)
	hostID := ""
	temporary := true
	if tempPassword == "" && ep.ID != "" && v.hasCatalogHost(ep.ID) {
		hostID = ep.ID
		temporary = false
	}
	v.nextTab++
	session := v.newDisconnectedSession(hostID, ep, temporary, nil)
	session.tempPassword = tempPassword
	v.tabs.Items = append(v.tabs.Items, &workspaceTab{id: v.nextTab, paneTab: workspace.NewTab(session)})
	v.activateTab(len(v.tabs.Items) - 1)
	v.startSSHSession(session, false)
}

// SplitActivePane splits the active tab's focused pane. When stacked is
// omitted, orientation follows the pane aspect ratio (stacked when taller than
// wide in an existing split, side-by-side otherwise).
func (v *View) SplitActivePane(stacked ...bool) {
	tab := v.currentTab()
	if tab == nil || tab.Focused == nil {
		return
	}
	session := tab.Focused
	action := func() {
		vertical := tab.Root.Count() > 1 && session.layoutRect.H > session.layoutRect.W
		if len(stacked) > 0 {
			vertical = stacked[0]
		}
		v.splitSession(session, vertical)
	}
	if !v.DeferDragAction(action) {
		action()
	}
}

// CloseActivePane requests closing the focused pane of a multi-pane tab,
// honoring ConfirmCloseActive when the session is connected or connecting.
func (v *View) CloseActivePane() {
	tab := v.currentTab()
	if tab == nil || tab.Focused == nil {
		return
	}
	session := tab.Focused
	action := func() {
		v.requestClosePane(tab, session)
	}
	if !v.DeferDragAction(action) {
		action()
	}
}

// CloseActiveTab requests closing the active SSH tab, honoring
// ConfirmCloseActive when any pane in the tab is connected or connecting.
func (v *View) CloseActiveTab() {
	if len(v.tabs.Items) == 0 {
		return
	}
	v.requestCloseTab(v.tabs.Active)
}

// CloseActivePaneOrTab closes the focused pane when the active tab is split,
// or closes the active tab when it contains a single pane.
func (v *View) CloseActivePaneOrTab() {
	if tab := v.currentTab(); tab != nil && tab.Root != nil && tab.Root.Count() > 1 {
		v.CloseActivePane()
		return
	}
	v.CloseActiveTab()
}

// ToggleZoom maximizes or restores the focused pane in a multi-pane tab.
func (v *View) ToggleZoom() {
	tab := v.currentTab()
	if tab == nil || tab.Focused == nil || tab.Root.Count() <= 1 {
		return
	}
	v.setPaneZoom(tab, !tab.Maximized)
	v.invalidate()
}

// ToggleStatus toggles visibility of the server status/monitor sidebar.
func (v *View) ToggleStatus() {
	v.statusVisible = !v.statusVisible
	v.invalidate()
}

// ToggleForwards toggles visibility of the port forwarding dock.
func (v *View) ToggleForwards() {
	if v.forwardSession() == nil {
		v.forwardUI.visible = false
	} else {
		v.forwardUI.visible = !v.forwardUI.visible
	}
	v.invalidate()
}

// ReconnectActive reconnects the active tab's focused pane if it is currently
// disconnected or failed.
func (v *View) ReconnectActive() {
	tab := v.currentTab()
	if tab == nil || tab.Focused == nil || !tab.Focused.awaitingConnect() {
		return
	}
	session := tab.Focused
	action := func() { v.connectSession(session) }
	if !v.DeferDragAction(action) {
		action()
	}
}

// ReopenLastClosedTab restores the most recently closed SSH tab and starts its
// connection, returning false when the closed-tab stack is empty.
func (v *View) ReopenLastClosedTab() bool {
	if len(v.closedTabs) == 0 {
		return false
	}
	closed := v.closedTabs[len(v.closedTabs)-1]
	v.closedTabs = v.closedTabs[:len(v.closedTabs)-1]
	session := v.newDisconnectedSession(closed.host, closed.endpoint, closed.temporary, closed.connection)
	v.nextTab++
	v.tabs.Items = append(v.tabs.Items, &workspaceTab{id: v.nextTab, paneTab: workspace.NewTab(session)})
	v.activateTab(len(v.tabs.Items) - 1)
	v.startSSHSession(session, false)
	return true
}

func (v *View) ungroupTab(tab *workspaceTab) {
	if tab == nil || tab.Root == nil {
		return
	}
	index := slices.Index(v.tabs.Items, tab)
	if index < 0 || !tab.canSeparateSessions() {
		return
	}
	active, focused := v.currentTab(), tab.Focused
	sessions := tab.Root.Sessions()
	if len(sessions) == 0 {
		return
	}
	separated := make([]*workspaceTab, 0, len(sessions))
	*tab = workspaceTab{id: tab.id, frame: tab.frame, paneTab: workspace.NewTab(sessions[0])}
	separated = append(separated, tab)
	for _, session := range sessions[1:] {
		v.nextTab++
		separated = append(separated, &workspaceTab{id: v.nextTab, paneTab: workspace.NewTab(session)})
	}
	v.tabs.Items = slices.Replace(v.tabs.Items, index, index+1, separated...)
	if active != tab {
		if idx := slices.Index(v.tabs.Items, active); idx >= 0 {
			v.tabs.Active = idx
		} else {
			v.tabs.Active = 0
		}
		v.notifyWorkspaceChanged()
		return
	}
	v.resizing = nil
	if idx := slices.Index(sessions, focused); idx >= 0 {
		v.activateTab(index + idx)
	} else {
		v.activateTab(index)
	}
}

func (v *View) detachPaneToTab(source *workspaceTab, session *remoteSession, index int, area ui.Rect) *workspaceTab {
	if !source.canSeparateSessions() || slices.Index(v.tabs.Items, source) < 0 {
		return nil
	}
	if source.Root.Find(session) == nil {
		return nil
	}
	if index < 0 || index > len(v.tabs.Items) {
		return nil
	}
	t := v.tokens()
	minimum := minimumLayoutSize(source.Root, t)
	canvas := ui.Rect{W: max(area.W, minimum.X), H: max(area.H, minimum.Y)}
	remaining := copyLayoutAt(source.Root, canvas, t).Remove(session)
	focused := source.Focused
	if focused == session {
		focused = remaining.FirstSession()
	}
	*source = workspaceTab{id: source.id, frame: source.frame, paneTab: paneTab{Root: remaining, Focused: focused}}
	v.markPaneLayout(source, t.Motion.Spring.Drop.Duration)
	v.nextTab++
	tab := &workspaceTab{id: v.nextTab, paneTab: workspace.NewTab(session)}
	v.tabs.Items = slices.Insert(v.tabs.Items, index, tab)
	v.resizing = nil
	v.activateTab(index)
	return tab
}

const maxClosedTabs = 20

func (v *View) pushClosedTab(entry closedWorkspaceTab) {
	v.closedTabs = append(v.closedTabs, entry)
	if excess := len(v.closedTabs) - maxClosedTabs; excess > 0 {
		clear(v.closedTabs[:excess])
		v.closedTabs = slices.Clone(v.closedTabs[excess:])
	}
}

func (v *View) closeTab(index int) {
	if index < 0 || index >= len(v.tabs.Items) {
		return
	}
	if tab := v.tabs.Items[index]; tab != nil && tab.Root != nil {
		for _, session := range tab.Root.Sessions() {
			releaseSSH(session)
		}
		session := tab.Focused
		if session == nil {
			session = tab.Root.FirstSession()
		}
		if session != nil {
			v.pushClosedTab(closedWorkspaceTab{
				host:       session.host,
				endpoint:   svccatalog.CloneEndpoint(session.endpoint),
				temporary:  session.temporary,
				connection: session.connection,
			})
		}
	}
	closedActive := index == v.tabs.Active
	v.tabs.Remove(index)
	if closedActive && len(v.tabs.Items) > 0 && v.isActiveSection() {
		v.FocusActive()
	}
	v.notifyWorkspaceChanged()
}

func (v *View) splitSession(session *remoteSession, stacked bool) {
	tab := v.currentTab()
	if tab == nil || session == nil || tab.Root == nil || tab.Root.Count() >= maxTerminalPanes {
		return
	}
	node := tab.Root.Find(session)
	if node == nil || node.Session == nil {
		return
	}
	t := v.tokens()
	zone := dropRight
	if stacked {
		zone = dropBottom
	}
	if !canSplit(session.layoutRect, zone, t) {
		if stacked {
			zone = dropRight
		} else {
			zone = dropBottom
		}
		if !canSplit(session.layoutRect, zone, t) {
			return
		}
	}
	child := v.newDisconnectedSession(session.host, session.endpoint, session.temporary, session.connection)
	node.Insert(child, zone)
	if tab.Focused != session {
		v.focusSession(tab, session)
	}
	v.startPaneRelayout(tab, child)
	if !tab.relayout.pending {
		startPaneReveal(child)
	}
	v.markPaneLayout(tab, t.Motion.Duration.PaneReveal)
	v.setPaneZoom(tab, false)
	v.startSSHSession(child, false)
	v.notifyWorkspaceChanged()
}

func (v *View) closePane(tab *workspaceTab, session *remoteSession) {
	if !tab.canClosePane(session) {
		return
	}
	session.closing = true
	// Close the channel now. The terminal renderer stays alive for the exit copy.
	stopSSH(session)
	if tab.Focused != session {
		return
	}
	session.closeMaximized = tab.Maximized
	v.setPaneZoom(tab, false)
	v.focusRemainingPane(tab)
}

func (v *View) focusRemainingPane(tab *workspaceTab) {
	for _, next := range tab.Root.Sessions() {
		if next.closing {
			continue
		}
		if tab == v.currentTab() && v.isActiveSection() {
			v.focusSession(tab, next)
		} else {
			tab.Focused = next
		}
		return
	}
}

func (v *View) removePane(tab *workspaceTab, session *remoteSession) {
	releaseSSH(session)
	tab.Root = tab.Root.Remove(session)
	if tab.Root == nil {
		if index := slices.Index(v.tabs.Items, tab); index >= 0 {
			v.tabs.Remove(index)
			v.afterLastTabClosed()
		}
		v.notifyWorkspaceChanged()
		return
	}
	v.startPaneRelayout(tab, nil)
	if tab.Focused == session {
		v.focusRemainingPane(tab)
		if tab.Focused == session {
			tab.Focused = tab.Root.FirstSession()
		}
		v.setPaneZoom(tab, false)
	}
	v.syncPaneZoom(tab)
	v.markPaneLayout(tab, v.tokens().Motion.Duration.PaneEnter)
	v.notifyWorkspaceChanged()
}

func (v *View) syncPaneZoom(tab *workspaceTab) {
	if tab == nil || tab.Root == nil {
		return
	}
	live := 0
	for _, s := range tab.Root.Sessions() {
		if !s.closing {
			live++
		}
	}
	if live <= 1 || (tab.zoomPane != nil && tab.Root.Find(tab.zoomPane) == nil) {
		v.setPaneZoom(tab, false)
	}
}

func (v *View) requestCloseTab(index int) {
	if index < 0 || index >= len(v.tabs.Items) {
		return
	}
	tab := v.tabs.Items[index]
	if tab == nil {
		return
	}
	if v.DeferDragAction(func() { v.requestCloseTab(slices.Index(v.tabs.Items, tab)) }) {
		return
	}
	if v.confirmCloseActive() && slices.ContainsFunc(tab.Root.Sessions(), func(s *remoteSession) bool {
		return s.state == connected || s.state == connecting
	}) {
		v.closeRequest, v.closePaneRequest = tab, nil
		return
	}
	v.closeTab(index)
	v.afterLastTabClosed()
}

func (v *View) requestClosePane(tab *workspaceTab, session *remoteSession) {
	if !tab.canClosePane(session) {
		return
	}
	if v.confirmCloseActive() && (session.state == connected || session.state == connecting) {
		v.closePaneRequest = &paneCloseRequest{tab: tab, session: session}
		v.closeRequest = nil
		return
	}
	v.closePane(tab, session)
}

func (v *View) renderCloseConfirmModal(c *ui.Context) {
	open := v.closeRequest != nil || v.closePaneRequest != nil
	if !open {
		return
	}
	t := v.tokens()
	paneRequest := v.closePaneRequest
	var key any = v.closeRequest
	detail := locales.T("messageClosingThisTabWillEndItsSessions")
	button := locales.T("messageCloseTab")
	if paneRequest != nil {
		key, detail, button = paneRequest.session, locales.T("messageClosingThisPaneWillEndItsSession"), locales.T("messageClosePane")
	}
	closeRequested := false
	result := uikit.Modal(c.Key("ssh-close-confirm").Key(key), &open, uikit.ModalProps{
		Title:   locales.T("messageCloseActiveConnection"),
		Compact: true,
		Width:   t.Size.GroupDialogWidth,
		Motion:  v.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, detail, uikit.TextProps{})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			closeRequested = uikit.Button(c, button, uikit.ButtonProps{Variant: uikit.ButtonDanger}).Clicked()
		})
	})
	if closeRequested || result.Submit {
		v.closeConfirmed = true
		result.Close()
	}
	if result.Dismissed && v.closeConfirmed {
		tabRequest := v.closeRequest
		v.closeRequest, v.closePaneRequest = nil, nil
		if paneRequest != nil {
			if slices.Contains(v.tabs.Items, paneRequest.tab) {
				v.closePane(paneRequest.tab, paneRequest.session)
			}
		} else if index := slices.Index(v.tabs.Items, tabRequest); index >= 0 {
			v.closeTab(index)
			v.afterLastTabClosed()
		}
	}
	if !open {
		v.closeRequest, v.closePaneRequest = nil, nil
		v.closeConfirmed = false
	}
}

func (v *View) afterLastTabClosed() {
	if len(v.tabs.Items) > 0 {
		return
	}
	if v.deps.OnLastTabClosed != nil {
		v.deps.OnLastTabClosed()
	}
}

// Explicit reconnect adopts saved changes. Existing channels and background jobs
// keep their captured endpoint; the caller replaces only its own transport group.
func (v *View) latestSessionEndpoint(current profile.Endpoint, temporary bool) (profile.Endpoint, string, bool) {
	if temporary {
		return svccatalog.CloneEndpoint(current), "", false
	}
	ep, id, changed := v.catalogSvc().LatestEndpoint(current, temporary)
	if id == "" {
		return svccatalog.CloneEndpoint(current), "", false
	}
	return ep, id, changed
}

func (v *View) runtimeSSHGroups() []*sshConnectionGroup {
	groups := map[*sshConnectionGroup]struct{}{}
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if session.connection != nil {
				groups[session.connection] = struct{}{}
			}
		}
	}
	// Reopening a closed tab restores its captured plan after catalog edits.
	for _, closed := range v.closedTabs {
		if closed.connection != nil {
			groups[closed.connection] = struct{}{}
		}
	}
	result := make([]*sshConnectionGroup, 0, len(groups))
	for group := range groups {
		result = append(result, group)
	}
	return result
}
