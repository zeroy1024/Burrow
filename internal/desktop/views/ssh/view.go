// Package sshview implements the remote workspace, split-pane terminals,
// desktop surfaces, and the forwarding and monitor tools for local SSH.
package sshview

import (
	"context"
	"image/color"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	nativeterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

// HostDrag is the native drag payload dropped onto the SSH workspace to open
// or dock a catalog host by profile ID.
type HostDrag struct {
	HostID string
}

// CatalogHostDrag describes an active custom sidebar host drag hovering over
// the SSH workspace.
type CatalogHostDrag struct {
	HostID string
	Origin ui.Rect
}

// ActiveSessionSummary is a lightweight immutable summary for the tray.
type ActiveSessionSummary struct {
	SessionID        int
	Name             string
	Subtitle         string
	Managed, Desktop bool
	OSLogo           string
	Connecting       bool
	LatencyMS        int
}

// Deps supplies all external services, shell callbacks, and platform hooks
// required by View. Every field is optional and nil-safe for standalone testing.
type Deps struct {
	App      *app.App
	Host     host.ShellActions
	Theme    func() *theme.Theme
	ThemeEnv func() host.ThemeEnv
	Surfaces *vt.SurfaceCache

	SaveWorkspace func()

	OnOpenFilesForHost   func(hostID string)
	OnManagedUnavailable func(asset.Ref)
	OnAddHost            func()
	OnEditHost           func(hostID string)
	OnRDPSettings        func(profile.Endpoint, bool)
	RDPSettingsBusy      func() bool
	OnLastTabClosed      func()
	OnDirty              func()

	AnimateStartupPane   func(c *ui.Context, pane ui.Element, primary bool)
	AnimateStartupStatus func(c *ui.Context, status ui.Element)

	CopyText         func(text string) error
	ShortcutBinding  func(actionID string) string
	WindowVisible    func() bool
	ToggleFullScreen func()
	CatalogDrag      func() (CatalogHostDrag, bool, bool)
	OnCatalogDrop    func()
	ResolveOSIcon    func(name string) (*ui.SVG, color.NRGBA, bool)
}

// View owns the desktop SSH terminal workspace state, split-pane tabs,
// Ghostty VT sessions, port forwarding dock, and server status sidebar.
type View struct {
	deps Deps

	ctx     context.Context
	cancel  context.CancelFunc
	closed  atomic.Bool
	workers sync.WaitGroup

	// Fallback headless catalog used only when Deps.App is nil (e.g. unit tests).

	catalogRev    uint64
	catalogSynced bool

	// Instance-owned terminal settings and GPU/color/font/surface caches.
	terminalMode        termtheme.Mode
	terminalPrefs       termtheme.Prefs
	terminalFollowLight string
	terminalFollowDark  string
	terminalRevision    uint64
	fontCache           sshFontCache
	colorCache          map[sshColorsKey]nativeterm.Theme
	surfaces            *vt.SurfaceCache
	cellWidth           float32
	cellFont            ui.Font
	prefs               app.Preferences

	// Workspace tabs, split panes, and closed-tab history.
	tabs        workspace.Tabs[workspaceTab]
	nextTab     int
	nextSession int

	tabScroll  ui.ScrollState
	tabPress   ui.Point
	closedTabs []closedWorkspaceTab

	challenges []*challenge

	// Close confirmation modal state.
	closeRequest     *workspaceTab
	closePaneRequest *paneCloseRequest
	closeConfirmed   bool

	// Drag, resize, and capture preview state.
	workArea         ui.Handle
	sshAreaSize      ui.Point
	sshAreaScale     float32
	pointer          ui.Point
	drag             *paneDragState
	dragSeen         bool
	pendingDock      func()
	dockPreview      *ui.Rect
	dockPreviewHeld  ui.Rect
	dockPreviewLost  time.Time
	resizing         *terminalLayout
	terminalPreviews map[*remoteSession]*terminalPreview
	catalogPreview   *paneDragState

	// Port forwarding dock and server status sidebar state.
	forwardUI       forwardPanel
	forwardSaving   bool
	statusVisible   bool
	statusCache     app.MonitorCache
	monitorView     monitorView
	windowHidden    bool
	statusScroll    ui.ScrollState
	statusScrollbar uikit.ScrollbarState

	// Per-frame coordination between BeginFrame and Render.
	framePreparedAt time.Time
	framePrepared   bool
	sectionActive   bool
}

var _ host.ModalSource = (*View)(nil)

// New constructs a standalone SSH workspace View with instance-owned caches.
func New(deps Deps) *View {
	ctx, cancel := context.WithCancel(context.Background())
	surfaces := deps.Surfaces
	if surfaces == nil {
		surfaces = vt.NewSurfaceCacheWithLimit(2 * maxTerminalPanes)
	}
	cfg := app.DefaultTerminalConfig()
	v := &View{
		deps:                deps,
		ctx:                 ctx,
		cancel:              cancel,
		terminalMode:        cfg.Mode,
		terminalPrefs:       cfg.Prefs,
		terminalFollowLight: cfg.FollowLight,
		terminalFollowDark:  cfg.FollowDark,
		prefs:               app.DefaultPreferences(),
		colorCache:          make(map[sshColorsKey]nativeterm.Theme),
		surfaces:            surfaces,
		sectionActive:       true,
	}
	v.SyncCatalog()
	v.syncMonitoring(nil, false, true)
	return v
}

// ActiveModal implements host.ModalSource and reports the currently open
// SSH-owned modal identifier, or "" when none is open.
func (v *View) ActiveModal() string {
	if v == nil {
		return ""
	}
	if len(v.challenges) > 0 {
		return "managed-authorization"
	}
	if v.closeRequest != nil {
		return "close-tab"
	}
	if v.closePaneRequest != nil {
		return "close-pane"
	}
	if v.forwardUI.dialog != nil {
		return "forward-dialog"
	}
	if v.tlsGuideSession() != nil {
		return "rdp-tls-guide"
	}
	return ""
}

// Close releases all live SSH sessions, terminal renderers, previews, and
// background worker goroutines owned by this view.
func (v *View) Close() {
	if v == nil || v.closed.Swap(true) {
		return
	}
	if v.cancel != nil {
		v.cancel()
	}
	v.workers.Wait()
	v.clearTerminalPreviews()
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			releaseSession(session)
		}
	}
}

// BeginFrame advances per-frame workspace animations, pane closures, drag
// timeouts, and latency polling. Shells should invoke this once per frame at
// the root before RenderTabs / Render / RenderDragOverlay.
func (v *View) BeginFrame(c *ui.Context, pointer ui.Point, active bool) {
	v.pointer = pointer
	v.sectionActive = active
	if !active || !v.StatusVisible() || c.WindowHidden() {
		v.statusCache = app.MonitorCache{}
	}
	v.framePrepared = true
	v.framePreparedAt = c.Now()
	if v.drag == nil {
		v.clearTerminalPreviews()
	}
	v.updatePaneClosures(c)
	if active {
		v.beginWorkspaceFrame(c)
	}
	hidden := v.windowHidden || c.WindowHidden() || active && !v.windowVisible()
	v.syncMonitoring(c, active, hidden)
	v.syncDesktops(active && !hidden, c.WindowActive())
}

// Render builds the SSH workspace body (split-pane terminals, port forwarding
// dock, and animated server status sidebar) filling its parent container.
func (v *View) Render(c *ui.Context) {
	container := ui.Row(c).Key("ssh-view-root").Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch)
	bounds := container.LayoutBounds()
	size := ui.Point{X: bounds.W, Y: bounds.H}
	if size.X <= 0 || size.Y <= 0 {
		w, h := c.Size()
		size = ui.Point{X: w, Y: h}
	}
	container.Children(func() {
		v.RenderWorkspace(c, size)
	})
}

// RenderWorkspace builds the SSH workspace body (terminals + port forwarding
// dock + animated server status sidebar) using an explicit available size so
// animations like sidebar collapse/expand update terminal bounds without
// one-frame layout lag.
func (v *View) RenderWorkspace(c *ui.Context, available ui.Point) {
	if !v.framePrepared || !v.framePreparedAt.Equal(c.Now()) {
		x, y, _ := c.Root().PointerPosition()
		v.BeginFrame(c, ui.Point{X: x, Y: y}, v.isActiveSection())
	}
	t := v.tokens()
	panel := ui.Row(c).Key("ssh-view-panel").Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch)
	statusTarget := float32(1)
	if !v.StatusVisible() {
		statusTarget = 0
	}
	statusSpring := uikit.Spring(t.Motion.Spring.Smooth)
	statusSpring.Precision = 0.002
	motion := v.positionAnimation(ui.Animation{Spring: statusSpring})
	statusShown := panel.AnimateTo("status", statusTarget, motion)
	if v.StatusVisible() && statusShown == 0 && motion.Duration == 0 {
		// Start moving the pane boundary while the new status body is still transparent.
		panel.Jump("status", float32(statusSpring.Progress(t.Motion.Duration.FrameInterval/2)))
		statusShown = panel.AnimateTo("status", statusTarget, motion)
	}
	statusOpacity := uikit.Visual(panel, "status-opacity", statusTarget, t.Motion.Duration.Sidebar)
	panel.Children(func() {
		statusWidth := (t.Size.StatsPanel + 8) * statusShown
		size := ui.Point{
			X: max(0, available.X-statusWidth),
			Y: max(0, available.Y),
		}
		v.sshWorkspace(c, size)
		v.renderStatusCard(c, statusShown, statusOpacity)
	})
}

// RenderModals renders the port forwarding dialog and active close-tab /
// close-pane confirmation modals owned by View.
func (v *View) RenderModals(c *ui.Context) {
	v.renderForwardDialog(c)
	v.renderCloseConfirmModal(c)
	v.renderChallenge(c)
	if s := v.tlsGuideSession(); s != nil && v.ActiveModal() == "rdp-tls-guide" && s.runtime.tlsGuide.Render(c, v.motion(c)) {
		v.deps.OnRDPSettings(s.endpoint, s.temporary)
		c.Invalidate()
	}
}

func (v *View) tlsGuideSession() *remoteSession {
	if !v.sectionActive || v.deps.RDPSettingsBusy != nil && v.deps.RDPSettingsBusy() {
		return nil
	}
	tab := v.currentTab()
	if tab != nil && tab.Focused != nil {
		s := tab.Focused
		if s.state == connectionFailed && s.runtime != nil && s.runtime.tlsGuide.Open() {
			return s
		}
	}
	return nil
}

// SyncCatalog refreshes cached preferences and terminal configuration from
// the app when its revision advances.
func (v *View) SyncCatalog() {
	svc := v.deps.App
	if svc == nil {
		return
	}
	rev := svc.CatalogRevision()
	if v.catalogSynced && rev == v.catalogRev {
		return
	}
	snap := svc.CatalogSnapshot()
	v.catalogRev = snap.Rev
	v.catalogSynced = true
	v.prefs = snap.Preferences
	termChanged := v.terminalMode != snap.TerminalConfig.Mode ||
		v.terminalFollowLight != snap.TerminalConfig.FollowLight ||
		v.terminalFollowDark != snap.TerminalConfig.FollowDark ||
		!sameTermPrefs(v.terminalPrefs, snap.TerminalConfig.Prefs)
	v.terminalMode = snap.TerminalConfig.Mode
	v.terminalFollowLight = snap.TerminalConfig.FollowLight
	v.terminalFollowDark = snap.TerminalConfig.FollowDark
	v.terminalPrefs = snap.TerminalConfig.Prefs
	if termChanged {
		v.invalidateTerminalCaches()
	}
}

// SyncTerminalConfig forces terminal typography/theme caches to refresh from
// the catalog and pushes updated fonts, colors, and cursor styles to all live
// Ghostty VT sessions.
func (v *View) SyncTerminalConfig() {
	v.catalogSynced = false
	v.SyncCatalog()
	v.invalidateTerminalCaches()
	termtheme.SetFollowPair(v.terminalFollowLight, v.terminalFollowDark)
	termtheme.Apply(v.terminalMode, v.tokens().IsDark)
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if session.terminal != nil {
				v.syncSSHTerminal(session)
			}
		}
	}
	v.invalidate()
}

func (v *View) invalidateTerminalCaches() {
	v.cellWidth = 0
	v.terminalRevision++
	v.fontCache = sshFontCache{}
	clear(v.colorCache)
}

func sameTermPrefs(a, b termtheme.Prefs) bool {
	return a.FontSize == b.FontSize &&
		a.LineHeight == b.LineHeight &&
		a.CursorShape == b.CursorShape &&
		a.CursorBlink == b.CursorBlink &&
		a.BoldIsBright == b.BoldIsBright &&
		a.Background == b.Background &&
		slices.Equal(a.FontFamily, b.FontFamily)
}

// SetSurfaceSchemes updates the light and dark base themes on this view's
// instance-owned SurfaceCache.
func (v *View) SetSurfaceSchemes(light, dark *theme.Theme) {
	v.terminalSurfaces().SetSchemes(light, dark)
}

// MinimumSize returns the minimum content size required by the active tab's
// split-pane tree plus any open status sidebar or port forwarding dock.
func (v *View) MinimumSize() ui.Point {
	t := v.tokens()
	minimum := ui.Point{X: t.Size.PaneMinWidth, Y: t.Size.PaneMinHeight}
	if tab := v.currentTab(); tab != nil {
		minimum = minimumLayoutSize(tab.Root, t)
	}
	if v.StatusVisible() {
		minimum.X += t.Size.StatsPanel + 8
	}
	if v.forwardUI.visible && v.forwardSession() != nil {
		minimum.Y += forwardMinimumHeight(t) + 8
	}
	return minimum
}

// ClearTransientGestures cancels any active pane/tab drag, divider resize,
// pending dock action, or drag preview capture.
func (v *View) ClearTransientGestures() {
	if d := v.drag; d != nil && d.kind == dragTab && d.phase == dragActive {
		v.tabs.RestoreOrder(d.order)
	}
	v.drag, v.resizing, v.pendingDock, v.dockPreview = nil, nil, nil, nil
	v.dockPreviewHeld, v.dockPreviewLost = ui.Rect{}, time.Time{}
	v.catalogPreview = nil
	v.clearTerminalPreviews()
}

// WorkspaceSnapshot serializes the SSH tabs, active tab index, and shared
// connection groups into a workspace.Snapshot.
func (v *View) WorkspaceSnapshot() workspace.Snapshot {
	return v.WorkspaceSnapshotExcluding("")
}

// WorkspaceSnapshotExcluding serializes the SSH workspace while omitting any
// non-temporary session belonging to excludeProfileID.
func (v *View) WorkspaceSnapshotExcluding(excludeProfileID string) workspace.Snapshot {
	result := workspace.Snapshot{
		Version:  2,
		Tabs:     []workspace.SavedTab{},
		FileTabs: []workspace.FileTab{},
		Section:  workspace.SSH,
	}
	groups := map[*sshConnectionGroup]int{}
	connectionID := func(group *sshConnectionGroup) int {
		if group == nil {
			return 0
		}
		if id, exists := groups[group]; exists {
			return id
		}
		id := len(groups) + 1
		groups[group] = id
		stored := snapshotWorkspaceSession(group.Endpoint(), true, 0)
		result.Connections = append(result.Connections, workspace.Connection{ID: id, Endpoint: stored.Endpoint})
		return id
	}
	savePane := func(s *remoteSession) *workspace.Session {
		if s.managed != nil {
			result.Version = workspace.RemoteVersion
			ref := *s.managed
			return &workspace.Session{Managed: &ref}
		}
		if profile.IsDesktop(s.endpoint.Protocol) {
			result.Version = workspace.RemoteVersion
		}
		stored := snapshotWorkspaceSession(s.endpoint, s.temporary, connectionID(s.connection))
		return &stored
	}
	var filterLayout func(n *workspace.Layout[remoteSession]) (*workspace.Layout[workspace.Session], []*remoteSession)
	filterLayout = func(n *workspace.Layout[remoteSession]) (*workspace.Layout[workspace.Session], []*remoteSession) {
		if n == nil {
			return nil, nil
		}
		if n.Session != nil {
			if excludeProfileID != "" && !n.Session.temporary && n.Session.endpoint.ID == excludeProfileID {
				return nil, nil
			}
			return &workspace.Layout[workspace.Session]{Session: savePane(n.Session)}, []*remoteSession{n.Session}
		}
		first, firstSessions := filterLayout(n.First)
		second, secondSessions := filterLayout(n.Second)
		if first == nil {
			return second, secondSessions
		}
		if second == nil {
			return first, firstSessions
		}
		return &workspace.Layout[workspace.Session]{First: first, Second: second, Stacked: n.Stacked, Ratio: n.Ratio}, append(firstSessions, secondSessions...)
	}
	activeSSH := v.tabs.Active
	for i, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		if excludeProfileID == "" {
			result.Tabs = append(result.Tabs, workspace.SaveTab(tab.paneTab, savePane))
			continue
		}
		root, kept := filterLayout(tab.Root)
		if root == nil {
			if i < v.tabs.Active {
				activeSSH--
			}
			continue
		}
		focused := slices.Index(kept, tab.Focused)
		maximized := tab.Maximized && len(kept) > 1
		if focused < 0 {
			focused = 0
			maximized = false
		}
		result.Tabs = append(result.Tabs, workspace.SavedTab{Root: root, Focused: focused, Maximized: maximized})
	}
	if len(result.Tabs) == 0 {
		activeSSH = 0
	} else if activeSSH >= len(result.Tabs) {
		activeSSH = len(result.Tabs) - 1
	} else if activeSSH < 0 {
		activeSSH = 0
	}
	result.ActiveSSH = activeSSH
	return result
}

func snapshotWorkspaceSession(ep profile.Endpoint, temporary bool, connection int) workspace.Session {
	stored := profile.CloneEndpoint(ep)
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

// RestoreWorkspace hydrates disconnected remote tabs and shared SSH groups
// from a previously validated workspace.Snapshot.
func (v *View) RestoreWorkspace(saved workspace.Snapshot) {
	groups := map[int]*sshConnectionGroup{}
	for _, connection := range saved.Connections {
		if connection.Endpoint.Protocol != "" && connection.Endpoint.Protocol != "ssh" && connection.Endpoint.Protocol != "sftp" {
			continue
		}
		groups[connection.ID] = v.newSSHGroup(connection.Endpoint)
	}
	restore := func(stored workspace.Session) (string, profile.Endpoint, bool, *sshConnectionGroup) {
		ep := profile.CloneEndpoint(stored.Endpoint)
		profile.InitializeEndpoint(&ep)
		id := ""
		if stored.ProfileID != "" && v.hasCatalogHost(stored.ProfileID) {
			id = stored.ProfileID
		}
		temporary := stored.Temporary || id == ""
		var group *sshConnectionGroup
		if stored.Connection > 0 {
			group = groups[stored.Connection]
		}
		return id, ep, temporary, group
	}
	for _, stored := range saved.Tabs {
		if stored.Root == nil {
			continue
		}
		tab := workspace.RestoreTab(stored, func(s *workspace.Session) *remoteSession {
			if s.Managed != nil {
				return v.newManagedSession(*s.Managed, profile.Endpoint{})
			}
			id, ep, temporary, group := restore(*s)
			return v.newDisconnectedSession(id, ep, temporary, group)
		})
		v.nextTab++
		v.tabs.Items = append(v.tabs.Items, &workspaceTab{id: v.nextTab, paneTab: tab})
	}
	if len(v.tabs.Items) == 0 {
		v.tabs.Active = 0
	} else {
		v.tabs.Active = min(max(saved.ActiveSSH, 0), len(v.tabs.Items)-1)
		if focused := v.tabs.Items[v.tabs.Active].Focused; focused != nil {
			// Let Enter reach the active pane's connect prompt without a click first.
			focused.focusPending = true
		}
	}
	v.notifyWorkspaceChanged()
}

// CloseByProfile removes all non-temporary SSH panes and closed-tab history
// entries bound to profileID, releasing their connections and pruning empty tabs.
func (v *View) CloseByProfile(profileID string) {
	if profileID == "" {
		return
	}
	v.closedTabs = slices.DeleteFunc(v.closedTabs, func(candidate closedWorkspaceTab) bool {
		return !candidate.temporary && candidate.endpoint.ID == profileID
	})
	for i := len(v.tabs.Items) - 1; i >= 0; i-- {
		tab := v.tabs.Items[i]
		if tab == nil || tab.Root == nil {
			continue
		}
		removedFocused := false
		for _, session := range tab.Root.Sessions() {
			if !session.temporary && session.endpoint.ID == profileID {
				releaseSession(session)
				tab.Root = tab.Root.Remove(session)
				if tab.Focused == session && tab.Root != nil {
					tab.Focused = tab.Root.FirstSession()
					removedFocused = true
				}
			}
		}
		if tab.Root == nil {
			v.closeTab(i)
		} else {
			if removedFocused {
				v.setPaneZoom(tab, false)
			}
			v.syncPaneZoom(tab)
		}
	}
	if v.closeRequest != nil && !slices.Contains(v.tabs.Items, v.closeRequest) {
		v.closeRequest = nil
	}
	if v.closePaneRequest != nil && (!slices.Contains(v.tabs.Items, v.closePaneRequest.tab) || v.closePaneRequest.tab.Root.Find(v.closePaneRequest.session) == nil) {
		v.closePaneRequest = nil
	}
	v.notifyWorkspaceChanged()
}

// Busy reports whether an asynchronous port-forwarding catalog save is in flight.
func (v *View) Busy() bool {
	return v.forwardSaving || (v.forwardUI.dialog != nil && v.forwardUI.dialog.busy)
}

// ImportedThemeUse returns a localized reason if an imported terminal scheme is
// referenced by any open SSH pane, recoverable closed tab, or active connection
// group snapshot, or "" if unused by this view.
func (v *View) ImportedThemeUse(name string) string {
	fixed := termtheme.Fixed(name)
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if session.endpoint.SSH != nil && termtheme.ParseMode(session.endpoint.SSH.TermScheme) == fixed {
				return locales.T("messageUsedByAnOpenSession")
			}
		}
	}
	for _, closed := range v.closedTabs {
		if options := closed.endpoint.SSH; options != nil && termtheme.ParseMode(options.TermScheme) == fixed {
			return locales.T("messageUsedByARecoverableSession")
		}
	}
	for _, group := range v.runtimeSSHGroups() {
		if options := group.Endpoint().SSH; options != nil && termtheme.ParseMode(options.TermScheme) == fixed {
			return locales.T("messageUsedByAConnectionSnapshot")
		}
		if route := group.Endpoint().GatewayRoute; route != nil {
			for _, hop := range *route {
				if hop.SSH != nil && hop.SSH.SSH != nil && termtheme.ParseMode(hop.SSH.SSH.TermScheme) == fixed {
					return locales.T("messageUsedByAConnectionSnapshot")
				}
			}
		}
	}
	return ""
}

// A frozen route is retained until its open or recoverable pane is gone.
// Include independent desktop panes as well as shared SSH connections.
func (v *View) eachEndpointConfig(add func(profile.Config)) {
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			add(session.endpoint.Config)
		}
	}
	for _, closed := range v.closedTabs {
		add(closed.endpoint.Config)
	}
	for _, group := range v.runtimeSSHGroups() {
		add(group.Endpoint().Config)
	}

}

func (v *View) hasRouteHop(matches func(profile.GatewayHop) bool) bool {
	found := false
	v.eachEndpointConfig(func(cfg profile.Config) {
		if !found && cfg.GatewayRoute != nil {
			found = slices.ContainsFunc(*cfg.GatewayRoute, matches)
		}
	})
	return found
}

func (v *View) HasActiveGatewayReference(profileID string) bool {
	return v != nil && profileID != "" && v.hasRouteHop(func(hop profile.GatewayHop) bool { return hop.SSH != nil && hop.SSH.ID == profileID })
}

func (v *View) HasGatewayRef(gatewayID string) bool {
	return v != nil && gatewayID != "" && v.hasRouteHop(func(hop profile.GatewayHop) bool { return hop.ID == gatewayID })
}

// KeyUseRefs returns the unique profile/hop IDs referencing managed SSH key
// keyID across open tabs, recoverable closed tabs, and runtime connection groups.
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
	v.eachEndpointConfig(add)
	out := make([]string, 0, len(refs))
	for id := range refs {
		out = append(out, id)
	}
	return out
}

// KeyUseCount returns the number of unique profile/hop references to managed
// SSH key keyID across open tabs, recoverable closed tabs, and runtime
// connection groups.
func (v *View) KeyUseCount(keyID string) int {
	return len(v.KeyUseRefs(keyID))
}

// ClearSavedPasswordFlags clears cached PasswordSaved/PasswordRevision flags on
// open tabs, closed tabs, and runtime connection groups whose profile ID is in
// profileIDs.
func (v *View) ClearSavedPasswordFlags(profileIDs map[string]bool) {
	if v == nil || len(profileIDs) == 0 {
		return
	}
	clearEP := func(ep *profile.Endpoint) {
		if ep == nil || !profileIDs[ep.ID] {
			return
		}
		ep.PasswordSaved = false
		ep.PasswordRevision = ""
	}
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			clearEP(&session.endpoint)
		}
	}
	for i := range v.closedTabs {
		clearEP(&v.closedTabs[i].endpoint)
	}
	for _, group := range v.runtimeSSHGroups() {
		group.ClearPasswords(profileIDs)
	}
}

// ActiveSessions deduplicates only local SSH groups. A desktop or managed
// pane owns its transport even when it shares a site or network route.
func (v *View) ActiveSessions() []ActiveSessionSummary {
	if v == nil {
		return nil
	}
	var list []ActiveSessionSummary
	seen := map[any]bool{}
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if session.closing || session.state == disconnected || session.state == connectionFailed {
				continue
			}
			key := any(session)
			if session.connection != nil {
				key = session.connection
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			var osLogo, subtitle string
			switch {
			case session.managed != nil:
				subtitle = "JumpServer · " + strings.ToUpper(session.managed.Protocol)
			case session.endpoint.Protocol == "vnc":
				subtitle = "VNC · " + session.endpoint.Host
			default:
				osLogo, _ = v.hostSystem(session.endpoint)
				subtitle = session.endpoint.User + "@" + session.endpoint.Host
			}
			list = append(list, ActiveSessionSummary{
				SessionID: session.id,
				Name:      session.endpoint.Name,
				Subtitle:  subtitle, Managed: session.managed != nil, Desktop: session.isDesktop(),
				OSLogo:     osLogo,
				Connecting: session.state == connecting,
				LatencyMS:  v.sessionLatencyMS(session),
			})
		}
	}
	return list
}

// SampleActiveSessionsLatency refreshes passive RTT readings for all open live
// sessions (used while the tray flyout is open).
func (v *View) SampleActiveSessionsLatency(c *ui.Context) {
	if v == nil || c == nil {
		return
	}
	var live []*remoteSession
	seen := map[any]bool{}
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if session.closing || session.state == disconnected || session.state == connectionFailed {
				continue
			}
			key := any(session)
			if session.connection != nil {
				key = session.connection
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			if session.desktop != nil {
				session.desktop.sampleLatency(c)
				continue
			}
			live = append(live, session)
		}
	}
	if len(live) > 0 {
		v.sampleSSHLatency(c, live)
	}
}

// FocusSessionByID activates the tab containing sessionID and focuses that pane.
// Returns false if the session no longer exists or is closing.
func (v *View) FocusSessionByID(sessionID int) bool {
	if v == nil || sessionID <= 0 {
		return false
	}
	for i, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if session.id == sessionID && !session.closing {
				v.selectTab(i)
				v.focusSession(tab, session)
				return true
			}
		}
	}
	return false
}

// OpenTabCountForHost returns the number of open non-temporary SSH panes for
// hostID across all tabs.
func (v *View) OpenTabCountForHost(hostID string) int {
	if hostID == "" {
		return 0
	}
	count := 0
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, session := range tab.Root.Sessions() {
			if !session.temporary && session.host == hostID {
				count++
			}
		}
	}
	return count
}

// StatusVisible reports whether the server status/monitor sidebar is open.
func (v *View) StatusVisible() bool { return v.statusVisible && v.supportsSSHControls() }

// ForwardsVisible reports whether the port forwarding dock is open.
func (v *View) ForwardsVisible() bool { return v.forwardUI.visible && v.forwardSession() != nil }

// --- Internal dependency helpers ---

func (v *View) viewCtx() context.Context {
	if v.ctx != nil {
		return v.ctx
	}
	return context.Background()
}

func (v *View) businessReady() bool {
	if v.deps.App == nil {
		return false
	}
	return v.deps.App.BusinessReady()
}

func (v *View) hasCatalogHost(id string) bool {
	if id == "" {
		return false
	}
	return v.deps.App != nil && v.deps.App.HasHost(id)
}

func (v *View) catalogHostByID(id string) (profile.Endpoint, bool) {
	if id == "" {
		return profile.Endpoint{}, false
	}
	if v.deps.App == nil {
		return profile.Endpoint{}, false
	}
	rec, ok := v.deps.App.Host(id)
	if !ok {
		return profile.Endpoint{}, false
	}
	return rec.Endpoint, profile.IsRemote(rec.Endpoint.Protocol)
}

func (v *View) catalogSaving() bool {
	return v.forwardSaving
}

func (v *View) isActiveSection() bool {
	if v.deps.Host != nil {
		return v.deps.Host.CurrentSection() == host.SectionSSH
	}
	return v.sectionActive
}

func (v *View) windowVisible() bool {
	if v.deps.WindowVisible != nil {
		return v.deps.WindowVisible()
	}
	return true
}

func (v *View) runOnUI(fn func()) {
	if fn == nil || v.closed.Load() {
		return
	}
	if v.deps.Host != nil {
		v.deps.Host.RunOnUI(func() {
			if v.closed.Load() {
				return
			}
			fn()
		})
		return
	}
	fn()
}

func (v *View) invalidate() {
	if v.deps.Host != nil {
		v.deps.Host.Invalidate()
	}
}

func (v *View) showToast(c *ui.Context, toast host.Toast) {
	if v.deps.Host != nil {
		v.deps.Host.ShowToast(toast)
		return
	}
	if c != nil {
		uikit.Toast(c, toast.ToUIKitProps())
	}
}

func (v *View) notifyDirty() {
	if v.deps.OnDirty != nil {
		v.deps.OnDirty()
	}
}

func (v *View) notifyWorkspaceChanged() {
	if v.deps.SaveWorkspace != nil {
		v.deps.SaveWorkspace()
	}
	v.notifyDirty()
}

func (v *View) themeEnv() host.ThemeEnv {
	var env host.ThemeEnv
	if v.deps.ThemeEnv != nil {
		env = v.deps.ThemeEnv()
	}
	if env.Tokens == nil {
		if v.deps.Theme != nil {
			env.Tokens = v.deps.Theme()
		}
		if env.Tokens == nil {
			env.Tokens = theme.Current()
		}
	}
	return env
}

func (v *View) tokens() *theme.Theme {
	return v.themeEnv().Tokens
}

func (v *View) reduceMotion(c *ui.Context) bool {
	return v.themeEnv().ReducedMotion(c)
}

func (v *View) motion(c *ui.Context) uikit.MotionMode {
	return v.themeEnv().Motion(c)
}

func (v *View) positionAnimation(animation ui.Animation) ui.Animation {
	return v.themeEnv().PositionAnimation(animation)
}

func (v *View) translucencyEnabled() bool {
	return v.themeEnv().TranslucencyEnabled()
}

func (v *View) cardProps(c *ui.Context, variant uikit.CardVariant) uikit.CardProps {
	return v.themeEnv().CardProps(c, variant)
}

func (v *View) shortcutBinding(id string) string {
	if v.deps.ShortcutBinding != nil {
		return v.deps.ShortcutBinding(id)
	}
	if binding, ok := v.prefs.Keymap[id]; ok {
		return binding
	}
	switch id {
	case "tab.select.1":
		return "Cmd+1"
	case "tab.select.2":
		return "Cmd+2"
	case "tab.select.3":
		return "Cmd+3"
	case "tab.select.4":
		return "Cmd+4"
	case "pane.split":
		return "Cmd+D"
	case "tab.close":
		return "Cmd+W"
	default:
		return ""
	}
}

func (v *View) confirmCloseActive() bool {
	v.SyncCatalog()
	return v.prefs.ConfirmCloseActive
}

func (v *View) terminalSurfaces() *vt.SurfaceCache {
	if v.surfaces == nil {
		v.surfaces = vt.NewSurfaceCacheWithLimit(2 * maxTerminalPanes)
	}
	return v.surfaces
}

// Terminal chrome follows its rendered surface, independently of the app appearance.
func (v *View) terminalSurface(background color.NRGBA) *theme.Theme {
	return v.terminalSurfaces().Surface(background)
}
