// Package catalogview implements the standalone desktop host/site catalog
// sidebar, group management dialogs, and session add/edit/quick-connect/delete
// modals backed by internal/app and internal/service/catalog.
package catalogview

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

// Compile-time assertion that *View implements desktop/host.ModalSource.
var _ desktophost.ModalSource = (*View)(nil)

// Deps supplies narrow host, dialog, persistence, and coordination hooks so
// catalogview never imports internal/desktop, desktop/shell, or sibling views.
type Deps struct {
	App      *coreapp.App
	Host     desktophost.ShellActions
	Dialogs  desktophost.Dialogs
	Theme    func() *theme.Theme
	ThemeEnv func() desktophost.ThemeEnv

	// SaveCatalog persists optimistic catalog changes and optional encrypted
	// vault updates. When nil, View defaults to App.SaveCatalogWithWorkspace.
	SaveCatalog func(ctx context.Context, vaultChanges *store.VaultChanges) error
	// SavePreferences persists preference updates (such as ModalAdvancedOpen).
	// When nil, View encodes preferences via App.Catalog() and calls App.SaveSetting.
	SavePreferences func(ctx context.Context) error
	// DeleteSite executes the cross-module site deletion saga. When nil, View
	// defaults to App.DeleteSite.
	DeleteSite func(ctx context.Context, hostID string) error

	// OnOpenHost opens/connects a saved host or file site. When nil, View falls
	// back to Host.OpenHostSession / Host.OpenFileSession.
	OnOpenHost func(scope svccatalog.Scope, hostID string)
	// OnQuickConnect opens a temporary session directly without persisting it
	// to the catalog.
	OnQuickConnect func(ep profile.Endpoint, tempPassword string)
	// OnDirty notifies the caller after asynchronous or programmatic state changes.
	OnDirty func()

	// Optional shell coordination hooks for parity with existing desktop behavior.
	CopyText            func(text string)
	OnManageCredentials func()
	OnImportPrivateKey  func()
	OnViewTransfers     func(profileID string)
	OnSiteDeleted       func(hostID string)
	OpenTabCount        func(hostID string) int
	ShortcutBinding     func(actionID string) string
	IsQuitting          func() bool

	// Optional SSH workspace pane-drag handoff hooks when dragging a catalog
	// host outside the sidebar bounds.
	OnHostDragPreview func(scope svccatalog.Scope, drag HostDragTransfer) bool
	OnHostDragSettle  func(scope svccatalog.Scope, settleRect ui.Rect, externalDrop bool)
}

// HostDragTransfer describes an active host drag initiated from the catalog
// sidebar so an external workspace (such as SSH split panes) can accept drops.
type HostDragTransfer struct {
	HostID        string
	GroupID       string
	Endpoint      profile.Endpoint
	Origin        ui.Rect
	Held          bool
	Released      bool
	InsideSidebar bool
}

type scopeIndex int

const (
	scopeIdxSSH scopeIndex = iota
	scopeIdxFiles
	scopeCount
)

func indexForScope(scope svccatalog.Scope) scopeIndex {
	if scope == svccatalog.ScopeFiles {
		return scopeIdxFiles
	}
	return scopeIdxSSH
}

func normalizeScope(scope svccatalog.Scope) svccatalog.Scope {
	if scope == svccatalog.ScopeFiles {
		return svccatalog.ScopeFiles
	}
	return svccatalog.ScopeSSH
}

func sectionForScope(scope svccatalog.Scope) desktophost.Section {
	if scope == svccatalog.ScopeFiles {
		return desktophost.SectionFiles
	}
	return desktophost.SectionSSH
}

type scopeState struct {
	lastGroupID      string
	sidebarCollapsed bool
	sidebarWidth     float32
	shown            float32
	shownAnimated    bool

	query  string
	search ui.Handle

	addHostOpen bool
	draft       hostDraft

	groupDialogOpen bool
	groupModal      uikit.ModalController
	groupDraft      string
	groupDeleteID   string
	groupRenameID   string

	catalogScroll     ui.ScrollState
	catalogScrollbar  uikit.ScrollbarState
	catalogItems      map[catalogKey]*catalogItemMotion
	catalogDrag       *catalogDragState
	catalogSlots      []catalogSlot
	catalogFlash      *catalogKey
	catalogFlashSeed  int
	catalogFlashUntil time.Time
}

// View owns the catalog sidebar UI state, host/site editor & quick-connect
// modal, and group CRUD dialogs across both SSH and Files scopes.
type View struct {
	deps            Deps
	fallbackCatalog *svccatalog.Service

	scopes [scopeCount]scopeState

	snapMu       sync.Mutex
	snap         svccatalog.Snapshot
	snapRev      uint64
	snapValid    bool
	hostByIDMap  map[string]svccatalog.HostRecord
	groupByIDMap map[string]svccatalog.GroupRecord

	pointer ui.Point

	catalogSaving bool
	catalogReady  []func()
	siteDeleting  string
	loadErrShown  bool

	testSeq      uint64
	agentSeq     uint64
	ctx          context.Context
	cancel       context.CancelFunc
	workers      sync.WaitGroup
	fallbackUIMu sync.Mutex

	// probeAgent overrides svccatalog.ProbeSSHAgent in unit tests.
	probeAgent func(context.Context) (int, error)
}

// New constructs a standalone catalog View with initialized per-scope sidebar widths.
func New(deps Deps) *View {
	parent := context.Background()
	if deps.App != nil && deps.App.Context() != nil {
		parent = deps.App.Context()
	}
	ctx, cancel := context.WithCancel(parent)
	v := &View{
		deps:       deps,
		ctx:        ctx,
		cancel:     cancel,
		probeAgent: svccatalog.ProbeSSHAgent,
	}
	defaultWidth := v.tokens().Size.Sider
	for i := range v.scopes {
		v.scopes[i].sidebarWidth = defaultWidth
		v.scopes[i].shown = 1
	}
	return v
}

// Close cancels in-flight async connection tests and agent probes owned by View
// and waits for all background goroutines to finish.
func (v *View) Close() {
	if v == nil {
		return
	}
	for i := range v.scopes {
		v.scopes[i].draft.cancelTest()
		v.scopes[i].draft.cancelAgent()
	}
	if v.cancel != nil {
		v.cancel()
	}
	v.workers.Wait()
}

// Wait blocks until all background goroutines spawned by View finish.
func (v *View) Wait() {
	if v == nil {
		return
	}
	v.workers.Wait()
}

func (v *View) baseContext() context.Context {
	if v.ctx != nil {
		return v.ctx
	}
	if v.deps.App != nil && v.deps.App.Context() != nil {
		return v.deps.App.Context()
	}
	return context.Background()
}

func (v *View) catalogSvc() *svccatalog.Service {
	if v.deps.App != nil && v.deps.App.Catalog() != nil {
		return v.deps.App.Catalog()
	}
	if v.fallbackCatalog == nil {
		v.fallbackCatalog = svccatalog.New(svccatalog.Options{})
	}
	return v.fallbackCatalog
}

func (v *View) syncSnapshot() svccatalog.Snapshot {
	svc := v.catalogSvc()
	rev := svc.Rev()
	v.snapMu.Lock()
	defer v.snapMu.Unlock()
	if v.snapValid && v.snapRev == rev {
		return v.snap
	}
	snap := svc.Snapshot()
	v.snap = snap
	v.snapRev = snap.Rev
	v.snapValid = true
	v.hostByIDMap = make(map[string]svccatalog.HostRecord, len(snap.Hosts))
	for _, h := range snap.Hosts {
		v.hostByIDMap[h.ID] = h
	}
	v.groupByIDMap = make(map[string]svccatalog.GroupRecord, len(snap.Groups))
	for _, g := range snap.Groups {
		v.groupByIDMap[g.ID] = g
	}
	return snap
}

func (v *View) hostByID(id string) (svccatalog.HostRecord, bool) {
	if id == "" {
		return svccatalog.HostRecord{}, false
	}
	v.syncSnapshot()
	v.snapMu.Lock()
	defer v.snapMu.Unlock()
	rec, ok := v.hostByIDMap[id]
	return rec, ok
}

func (v *View) groupByID(id string) (svccatalog.GroupRecord, bool) {
	if id == "" {
		return svccatalog.GroupRecord{}, false
	}
	v.syncSnapshot()
	v.snapMu.Lock()
	defer v.snapMu.Unlock()
	rec, ok := v.groupByIDMap[id]
	return rec, ok
}

func (v *View) groupsForScope(scope svccatalog.Scope) []svccatalog.GroupRecord {
	scope = normalizeScope(scope)
	snap := v.syncSnapshot()
	var groups []svccatalog.GroupRecord
	for _, g := range snap.Groups {
		if g.Scope == scope {
			groups = append(groups, g)
		}
	}
	return groups
}

func (v *View) groupNames(scope svccatalog.Scope) []string {
	groups := v.groupsForScope(scope)
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = g.Name
	}
	return names
}

func (v *View) findGroupByName(scope svccatalog.Scope, name string) (svccatalog.GroupRecord, bool) {
	for _, g := range v.groupsForScope(scope) {
		if g.Name == name {
			return g, true
		}
	}
	return svccatalog.GroupRecord{}, false
}

func (v *View) hostGroupID(hostID string) string {
	snap := v.syncSnapshot()
	for _, g := range snap.Groups {
		if slices.Contains(g.HostIDs, hostID) {
			return g.ID
		}
	}
	return ""
}

func (v *View) groupDeleteDestination(groupID string) (svccatalog.GroupRecord, bool) {
	if groupID == "" {
		return svccatalog.GroupRecord{}, false
	}
	return v.catalogSvc().GroupDeleteDestination(groupID)
}

func (v *View) state(scope svccatalog.Scope) *scopeState {
	return &v.scopes[indexForScope(scope)]
}

func (v *View) themeEnv() desktophost.ThemeEnv {
	if v.deps.ThemeEnv != nil {
		env := v.deps.ThemeEnv()
		if env.Tokens == nil {
			env.Tokens = v.tokens()
		}
		return env
	}
	return desktophost.ThemeEnv{Tokens: v.tokens()}
}

func (v *View) tokens() *theme.Theme {
	if v.deps.Theme != nil {
		if t := v.deps.Theme(); t != nil {
			return t
		}
	}
	if v.deps.ThemeEnv != nil {
		if t := v.deps.ThemeEnv().Tokens; t != nil {
			return t
		}
	}
	return theme.Current()
}

func (v *View) motion(c *ui.Context) uikit.MotionMode {
	return v.themeEnv().Motion(c)
}

func (v *View) reduceMotion(c *ui.Context) bool {
	return v.themeEnv().ReducedMotion(c)
}

func (v *View) positionAnimation(animation ui.Animation) ui.Animation {
	return v.themeEnv().PositionAnimation(animation)
}

func (v *View) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if v.deps.Host != nil {
		v.deps.Host.RunOnUI(fn)
		return
	}
	v.fallbackUIMu.Lock()
	defer v.fallbackUIMu.Unlock()
	fn()
}

func (v *View) notifyDirty() {
	if v.deps.OnDirty != nil {
		v.deps.OnDirty()
	}
	if v.deps.Host != nil {
		v.deps.Host.Invalidate()
	}
}

func (v *View) showToast(toast desktophost.Toast) {
	if v.deps.Host != nil {
		v.deps.Host.ShowToast(toast)
		v.deps.Host.Invalidate()
	}
}

func (v *View) persistenceNotice(title func() string, err error) {
	if err == nil {
		return
	}
	v.showToast(desktophost.Toast{
		ID:         "database-write-error",
		Tone:       uikit.ToneDanger,
		TitleText:  locales.Deferred(title),
		DetailText: locales.ErrorText(err),
	})
}

func (v *View) showCatalogLoadErrorIfNeeded() {
	if v.loadErrShown {
		return
	}
	err := v.catalogSvc().LoadErrors().Catalog
	if err == nil {
		return
	}
	v.loadErrShown = true
	v.showToast(desktophost.Toast{
		ID:         "catalog-load-error",
		Tone:       uikit.ToneDanger,
		TitleText:  locales.Key("messageUnableToLoadHostConfiguration"),
		DetailText: locales.ErrorText(err),
	})
}

func (v *View) isQuitting() bool {
	if v.deps.IsQuitting != nil && v.deps.IsQuitting() {
		return true
	}
	return v.deps.App != nil && v.deps.App.Phase() == coreapp.PhaseQuitting
}

func (v *View) currentHostSection() desktophost.Section {
	if v.deps.Host != nil {
		return v.deps.Host.CurrentSection()
	}
	return desktophost.SectionSSH
}

func (v *View) switchToScope(scope svccatalog.Scope) {
	if v.deps.Host != nil {
		v.deps.Host.SwitchSection(sectionForScope(scope))
	}
}

func (v *View) openHost(scope svccatalog.Scope, hostID string) {
	if hostID == "" {
		return
	}
	scope = normalizeScope(scope)
	if v.deps.OnOpenHost != nil {
		v.deps.OnOpenHost(scope, hostID)
		return
	}
	if v.deps.Host == nil {
		return
	}
	if scope == svccatalog.ScopeFiles {
		v.deps.Host.OpenFileSession(hostID)
		return
	}
	v.deps.Host.OpenHostSession(hostID)
}

// ActiveModal implements host.ModalSource, reporting the active catalog modal
// identifier across both SSH and Files scopes, or "" when no modal is open.
func (v *View) ActiveModal() string {
	if v == nil {
		return ""
	}
	for i := range v.scopes {
		page := &v.scopes[i]
		if page.addHostOpen {
			if page.draft.deleting {
				return "host-delete-dialog"
			}
			return "host-dialog"
		}
		if page.groupDialogOpen {
			if page.groupDeleteID != "" {
				return "group-delete-dialog"
			}
			if page.groupRenameID != "" {
				return "group-rename-dialog"
			}
			return "group-dialog"
		}
	}
	return ""
}

// CatalogSaving reports whether an asynchronous catalog persistence commit is
// currently in flight.
func (v *View) CatalogSaving() bool { return v != nil && v.catalogSaving }

// SavingSession reports whether any host/site modal is currently saving or deleting.
func (v *View) SavingSession() bool {
	if v == nil {
		return false
	}
	for i := range v.scopes {
		if v.scopes[i].draft.saving {
			return true
		}
	}
	return false
}

// SiteDeletionPending reports whether a site deletion saga is currently running.
func (v *View) SiteDeletionPending() bool {
	if v == nil {
		return false
	}
	if v.siteDeleting != "" {
		return true
	}
	if v.deps.App != nil {
		for i := range v.scopes {
			if id := v.scopes[i].draft.deleteProfileID; id != "" && v.deps.App.SiteDeletionPending(id) {
				return true
			}
		}
	}
	return false
}

// Busy reports whether catalog persistence, session saving, or site deletion is
// currently active (useful for shell input shielding and quit guards).
func (v *View) Busy() bool {
	return v.CatalogSaving() || v.SavingSession() || v.SiteDeletionPending()
}

// ToggleSidebar flips the collapsed state of scope's sidebar.
func (v *View) ToggleSidebar(scope svccatalog.Scope) {
	page := v.state(scope)
	page.sidebarCollapsed = !page.sidebarCollapsed
	if !page.shownAnimated {
		if page.sidebarCollapsed {
			page.shown = 0
		} else {
			page.shown = 1
		}
	}
	v.notifyDirty()
}

// SetSidebarCollapsed explicitly sets the collapsed state of scope's sidebar.
func (v *View) SetSidebarCollapsed(scope svccatalog.Scope, collapsed bool) {
	page := v.state(scope)
	if page.sidebarCollapsed == collapsed {
		return
	}
	page.sidebarCollapsed = collapsed
	if !page.shownAnimated {
		if collapsed {
			page.shown = 0
		} else {
			page.shown = 1
		}
	}
	v.notifyDirty()
}

// SidebarCollapsed reports whether scope's sidebar is collapsed.
func (v *View) SidebarCollapsed(scope svccatalog.Scope) bool {
	return v.state(scope).sidebarCollapsed
}

// SidebarWidth returns scope's current sidebar width in logical pixels.
func (v *View) SidebarWidth(scope svccatalog.Scope) float32 {
	page := v.state(scope)
	if page.sidebarWidth <= 0 {
		page.sidebarWidth = v.tokens().Size.Sider
	}
	return page.sidebarWidth
}

// SetSidebarWidth updates scope's sidebar width, clamping it to the theme's
// configured [SiderMinWidth, SiderMaxWidth] range.
func (v *View) SetSidebarWidth(scope svccatalog.Scope, width float32) {
	t := v.tokens()
	clamped := min(max(width, t.Size.SiderMinWidth), t.Size.SiderMaxWidth)
	page := v.state(scope)
	if page.sidebarWidth == clamped {
		return
	}
	page.sidebarWidth = clamped
	v.notifyDirty()
}

// FocusSearch ensures scope's sidebar is expanded and focuses its search field.
func (v *View) FocusSearch(scope svccatalog.Scope) {
	page := v.state(scope)
	page.sidebarCollapsed = false
	page.search.Focus()
	v.notifyDirty()
}

// Query returns the current search filter text for scope.
func (v *View) Query(scope svccatalog.Scope) string {
	return v.state(scope).query
}

// SetQuery sets the search filter text for scope.
func (v *View) SetQuery(scope svccatalog.Scope, query string) {
	page := v.state(scope)
	if page.query == query {
		return
	}
	page.query = query
	v.notifyDirty()
}

// ClearTransientState cancels transient sidebar drags, landing flashes,
// per-row drag offsets, and any in-flight connection tests or agent probes.
func (v *View) ClearTransientState() {
	if v == nil {
		return
	}
	for i := range v.scopes {
		page := &v.scopes[i]
		page.catalogDrag = nil
		page.catalogFlash = nil
		page.catalogFlashSeed = 0
		page.catalogFlashUntil = time.Time{}
		for _, item := range page.catalogItems {
			item.offset = ui.Point{}
		}
		page.draft.cancelTest()
		page.draft.cancelAgent()
	}
}

// CleanupDeletedHost removes stale UI motion/flash keys and closes any open
// edit/delete draft targeting hostID after a host or site has been deleted.
func (v *View) CleanupDeletedHost(hostID string) {
	if v == nil || hostID == "" {
		return
	}
	hostKey := catalogHostKey(hostID)
	for i := range v.scopes {
		page := &v.scopes[i]
		delete(page.catalogItems, hostKey)
		if page.catalogFlash != nil && *page.catalogFlash == hostKey {
			page.catalogFlash = nil
			page.catalogFlashSeed = 0
			page.catalogFlashUntil = time.Time{}
		}
		if page.catalogDrag != nil && page.catalogDrag.kind == catalogHostDrag && page.catalogDrag.host.hostID == hostID {
			page.catalogDrag = nil
		}
		if !page.draft.editing && !page.draft.deleting {
			continue
		}
		if page.draft.id == hostID {
			if page.draft.deleting && page.draft.saving {
				continue
			}
			page.draft.cancelTest()
			page.draft.cancelAgent()
			page.draft = hostDraft{}
			page.addHostOpen = false
		}
	}
}

// OpenAddHost opens the new host/site modal for scope.
func (v *View) OpenAddHost(scope svccatalog.Scope) {
	v.startHostDraft(normalizeScope(scope))
	v.notifyDirty()
}

// OpenEditHost opens the edit modal for an existing host/site by stable ID.
// Missing host IDs are a safe no-op.
func (v *View) OpenEditHost(hostID string) {
	v.startEditHostDraft(hostID)
	v.notifyDirty()
}

// OpenQuickConnect opens the temporary quick-connect modal for scope.
func (v *View) OpenQuickConnect(scope svccatalog.Scope) {
	v.startQuickConnectDraft(normalizeScope(scope))
	v.notifyDirty()
}

// OpenOtherProtocolHost opens a pre-populated add-host draft in the opposite
// protocol scope (SSH -> SFTP or SFTP -> SSH) with lazy credential copying.
func (v *View) OpenOtherProtocolHost(hostID string) {
	v.startOtherProtocolDraft(hostID)
	v.notifyDirty()
}

// OpenCloneHost opens a pre-populated add-host draft in the same scope copied
// from an existing host/site, using lazy credential copying for saved passwords.
func (v *View) OpenCloneHost(hostID string) {
	rec, ok := v.hostByID(hostID)
	if !ok {
		return
	}
	scope := rec.Scope()
	v.startHostDraft(scope)
	page := v.state(scope)
	d := &page.draft
	ep := svccatalog.CloneEndpoint(rec.Endpoint)
	d.name = ep.Name
	d.address = ep.Host
	d.user = ep.User
	d.port = strconv.Itoa(ep.Port)
	d.system = systemDisplayNameByIndex(ep.OS)
	if scope == svccatalog.ScopeFiles {
		if ep.Protocol == "ftp" {
			d.protocol = "FTP"
		} else {
			d.protocol = "SFTP"
		}
	} else {
		d.protocol = "SSH"
	}
	d.auth = ep.Auth
	if d.auth == "" {
		d.auth = "password"
	}
	d.keyID = ep.KeyID
	d.gateway = ep.Gateway
	d.legacyAlgorithms = ep.LegacyAlgorithms
	if gid := v.hostGroupID(hostID); gid != "" {
		if grp, ok := v.groupByID(gid); ok {
			d.group = grp.Name
			d.creatingGroup = false
		}
	}
	if p := ep.SSH; p != nil && !d.files {
		d.keepalive = strconv.Itoa(p.KeepAlive)
		d.healthCheck = strconv.Itoa(p.HealthCheck)
		d.initCommand = p.InitCommand
		d.termScheme = p.TermScheme
		d.platform = p.Platform
		d.env = slices.Clone(p.Env)
	}
	if p := ep.Files; p != nil && d.files {
		d.remoteDir = p.RemoteDir
		d.localDir = p.LocalDir
		if p.Encoding != "" {
			d.encoding = p.Encoding
		}
		if p.FTPMode != "" {
			d.ftpMode = p.FTPMode
		}
		if p.FTPTLS != "" {
			d.ftpTLS = p.FTPTLS
		}
	}
	d.portEdited = ep.PortEdited || ep.Port != d.defaultPort()
	d.passwordSaved = d.auth == "password" && ep.PasswordSaved
	if d.passwordSaved {
		src := ep
		d.credentialSource = &src
	}
	d.advanced = v.modalAdvancedOpen(strings.ToLower(d.protocol)) || d.hasAdvanced()
	d.initState()
	v.notifyDirty()
}

// OpenDeleteHost opens the delete confirmation modal for hostID.
func (v *View) OpenDeleteHost(hostID string) {
	rec, ok := v.hostByID(hostID)
	if !ok {
		return
	}
	scope := rec.Scope()
	page := v.state(scope)
	page.draft.cancelTest()
	page.draft.cancelAgent()
	page.draft = hostDraft{
		id:              rec.ID,
		name:            rec.Endpoint.Name,
		deleting:        true,
		deleteProfileID: rec.ID,
	}
	page.addHostOpen = true
	v.notifyDirty()
}

// OpenAddGroup opens the create-group modal for scope.
func (v *View) OpenAddGroup(scope svccatalog.Scope) {
	v.startGroupDraft(normalizeScope(scope))
	v.notifyDirty()
}

// OpenRenameGroup opens the rename-group modal for groupID.
func (v *View) OpenRenameGroup(groupID string) {
	grp, ok := v.groupByID(groupID)
	if !ok {
		return
	}
	v.startGroupRename(grp)
	v.notifyDirty()
}

// OpenDeleteGroup opens the delete-group confirmation modal for groupID when a
// valid destination group exists in the same scope.
func (v *View) OpenDeleteGroup(groupID string) {
	grp, ok := v.groupByID(groupID)
	if !ok {
		return
	}
	if _, ok := v.groupDeleteDestination(groupID); !ok {
		return
	}
	page := v.state(grp.Scope)
	page.groupDeleteID = grp.ID
	page.groupRenameID = ""
	page.groupDialogOpen = true
	v.notifyDirty()
}

// ActiveHostDrag returns the active catalog host drag transfer for scope, if
// any host drag is currently in the dragging phase.
func (v *View) ActiveHostDrag(scope svccatalog.Scope) (HostDragTransfer, bool) {
	page := v.state(scope)
	d := page.catalogDrag
	if d == nil || d.kind != catalogHostDrag || d.phase != catalogDragging {
		return HostDragTransfer{}, false
	}
	var ep profile.Endpoint
	if rec, ok := v.hostByID(d.host.hostID); ok {
		ep = svccatalog.CloneEndpoint(rec.Endpoint)
	}
	return HostDragTransfer{
		HostID:        d.host.hostID,
		GroupID:       d.host.groupID,
		Endpoint:      ep,
		Origin:        d.origin,
		Held:          d.held,
		Released:      d.released,
		InsideSidebar: d.insideSidebar,
	}, true
}

// MarkExternalDrop informs the catalog drag controller that an external drop
// target (such as an SSH terminal pane) accepted the dragged host.
func (v *View) MarkExternalDrop(scope svccatalog.Scope) {
	if d := v.state(scope).catalogDrag; d != nil {
		d.externalDrop = true
	}
}

func (v *View) beginCatalogMove(change func() error) (func(error), error) {
	svc := v.catalogSvc()
	cp := svc.Checkpoint()
	if err := change(); err != nil {
		svc.Restore(cp)
		return nil, err
	}
	return func(err error) {
		if err != nil {
			svc.Restore(cp)
		}
	}, nil
}

func (v *View) whenCatalogIdle(fn func()) {
	if !v.catalogSaving {
		fn()
		return
	}
	v.catalogReady = append(v.catalogReady, func() {
		v.whenCatalogIdle(fn)
	})
}

func (v *View) queueCatalogMoveAsync(change func() error, done func(error)) {
	v.whenCatalogIdle(func() {
		v.commitCatalogMoveAsync(change, done)
	})
}

func (v *View) commitCatalogMoveAsync(change func() error, done func(error)) {
	v.commitCatalogSecretsAsync(nil, change, done)
}

func (v *View) commitCatalogSecretsAsync(changes *store.VaultChanges, change func() error, done func(error)) {
	complete, err := v.beginCatalogMove(change)
	if err != nil {
		if done != nil {
			done(err)
		}
		return
	}
	v.saveCatalogSecretsAsync(changes, func(saveErr error) {
		complete(saveErr)
		if done != nil {
			done(saveErr)
		}
	})
}

func (v *View) saveCatalogSecretsAsync(changes *store.VaultChanges, done func(error)) {
	saveFn := v.deps.SaveCatalog
	if saveFn == nil {
		if v.deps.App == nil || v.deps.App.Store() == nil {
			if done != nil {
				done(nil)
			}
			v.notifyDirty()
			return
		}
		appRef := v.deps.App
		saveFn = func(ctx context.Context, vc *store.VaultChanges) error {
			return appRef.SaveCatalogWithWorkspace(ctx, nil, vc)
		}
	}
	v.catalogSaving = true
	v.notifyDirty()
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(v.baseContext()), 10*time.Second)
	v.workers.Go(func() {
		defer cancel()
		err := saveFn(saveCtx, changes)
		v.runOnUI(func() {
			v.catalogSaving = false
			if done != nil {
				done(err)
			}
			ready := v.catalogReady
			v.catalogReady = nil
			for _, next := range ready {
				next()
			}
			v.notifyDirty()
		})
	})
}

func (v *View) modalAdvancedOpen(protocol string) bool {
	snap := v.syncSnapshot()
	return snap.Preferences.ModalAdvancedOpen[protocol]
}

func (v *View) setModalAdvancedOpen(protocol string, open bool) {
	svc := v.catalogSvc()
	prefs := svc.Snapshot().Preferences
	if prefs.ModalAdvancedOpen == nil {
		prefs.ModalAdvancedOpen = map[string]bool{}
	}
	if prefs.ModalAdvancedOpen[protocol] == open {
		return
	}
	prefs.ModalAdvancedOpen[protocol] = open
	if err := svc.UpdatePreferences(prefs); err != nil {
		return
	}
	saveFn := v.deps.SavePreferences
	if saveFn == nil {
		if v.deps.App == nil || v.deps.App.Store() == nil {
			return
		}
		data, err := svc.EncodePreferences()
		if err != nil {
			return
		}
		appRef := v.deps.App
		saveFn = func(ctx context.Context) error {
			return appRef.SaveSetting(ctx, "preferences", data)
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(v.baseContext()), 10*time.Second)
	v.workers.Go(func() {
		defer cancel()
		_ = saveFn(saveCtx)
	})
}
