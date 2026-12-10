// Package gatewayview provides the standalone desktop Gateways view,
// including SSH jump, SOCKS5 proxy, and WireGuard gateway management,
// WireGuard .conf import, and event-driven chain diagnostics.
package gatewayview

import (
	"context"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

const directGateway = svccatalog.DirectGateway

var (
	gatewayKinds = []string{"ssh", "socks5", "wireguard"}

	errAppUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

	terminalIcon     = uikit.IconSVG(uikit.IconTerminal)
	plusIcon         = uikit.IconSVG(uikit.IconPlus)
	searchIcon       = uikit.IconSVG(uikit.IconSearch)
	chevronIcon      = uikit.IconSVG(uikit.IconChevronDown)
	moreIcon         = uikit.IconSVG(uikit.IconMore)
	infoIcon         = uikit.IconSVG(uikit.IconInfo)
	serverIcon       = uikit.IconSVG(uikit.IconServer)
	activityIcon     = uikit.IconSVG(uikit.IconActivity)
	routeIcon        = uikit.IconSVG(uikit.IconRoute)
	globeIcon        = uikit.IconSVG(uikit.IconGlobe)
	sessionAlertIcon = uikit.IconSVG(uikit.IconAlertCircle)
	sessionCheckIcon = uikit.IconSVG(uikit.IconCheckCircle)
)

// RuntimeRefPresence reports whether UI-managed open or recoverable workspace
// tabs (outside service/conn and service/transfer) currently pin a gateway in
// their captured route snapshots.
type RuntimeRefPresence struct {
	Terminal bool
	Files    bool
}

// Deps supplies the headless app coordinator, host contracts, and narrow
// cross-view callbacks required by the Gateways view.
type Deps struct {
	App *coreapp.App

	Host    host.ShellActions
	Dialogs host.Dialogs

	// ThemeEnv returns the active visual and accessibility environment. When
	// nil (or when Tokens is nil), theme.Current() is used.
	ThemeEnv func() host.ThemeEnv

	// SaveCatalog durably commits the current catalog state alongside optional
	// encrypted vault changes. When nil and App.Store() != nil, View falls back
	// to App.SaveCatalogWithWorkspace(ctx, nil, vaultChanges).
	SaveCatalog func(ctx context.Context, vaultChanges *store.VaultChanges) error

	// IsCatalogSaving optionally reports whether another view or shell workflow
	// is currently persisting catalog state.
	IsCatalogSaving func() bool

	// ExtraRuntimeRefs optionally reports open or recoverable terminal/file tab
	// references to gatewayID that are not tracked directly by App.Conn() or
	// App.Transfer().
	ExtraRuntimeRefs func(gatewayID string) RuntimeRefPresence

	// OnEditHost is invoked when the user clicks a host reference or SSH source
	// host chip to inspect or edit that saved host.
	OnEditHost func(scope svccatalog.Scope, hostID string)

	// OnDirty is invoked outside internal locks when asynchronous view state
	// (chain test progress/completion, WireGuard import, catalog saves) changes.
	OnDirty func()
}

// View owns the Gateways section UI state, modals, and event-driven chain test
// diagnostics without depending on internal/desktop or sibling view packages.
type View struct {
	deps            Deps
	fallbackCatalog *svccatalog.Service

	snap       svccatalog.Snapshot
	snapRev    uint64
	snapSynced bool

	selected     string
	query        string
	search       ui.Handle
	sidebarWidth float32
	collapsed    map[string]bool
	listScroll   ui.ScrollState
	scroll       ui.ScrollState

	open   bool
	draft  *gatewayDraft
	saving atomic.Bool

	testMu          sync.Mutex
	testGen         uint64
	activeTest      *activeGatewayTest
	results         map[string]gatewayTestRecord
	pendingAnnounce string

	workers sync.WaitGroup
}

var _ host.ModalSource = (*View)(nil)

// New constructs a standalone Gateways View.
func New(deps Deps) *View {
	return &View{deps: deps}
}

// ActiveModal implements host.ModalSource and reports the active gateway modal
// identifier, or "" when no gateway modal is open.
func (v *View) ActiveModal() string {
	if v == nil || !v.open || v.draft == nil {
		return ""
	}
	if v.draft.deleting {
		return "gateway-delete"
	}
	if v.draft.wg.importing {
		return "gateway-wireguard-import"
	}
	return "gateway-dialog"
}

// Busy reports whether a gateway catalog persistence write or WireGuard
// import/credential preparation is currently in flight.
func (v *View) Busy() bool {
	if v == nil {
		return false
	}
	return v.saving.Load() || (v.draft != nil && v.draft.wg.importing)
}

// OpenAddDialog opens the modal to create a new SSH gateway.
func (v *View) OpenAddDialog() {
	v.OpenAddDialogWithKind("ssh")
}

// OpenAddDialogWithKind opens the modal to create a new gateway of kind
// ("ssh", "socks5", or "wireguard"). Unknown kinds default to "ssh".
func (v *View) OpenAddDialogWithKind(kind string) {
	if !slices.Contains(gatewayKinds, kind) {
		kind = "ssh"
	}
	v.startGatewayDraft(svccatalog.GatewayRecord{Kind: kind}, false)
	v.notifyDirty()
}

// OpenEditDialog opens the editor modal for gatewayID when it exists in the
// catalog.
func (v *View) OpenEditDialog(gatewayID string) {
	g, ok := v.catalog().GatewayByID(gatewayID)
	if !ok {
		return
	}
	v.startGatewayDraft(g, false)
	v.notifyDirty()
}

// OpenDeleteDialog opens the delete confirmation modal for gatewayID when it
// exists in the catalog.
func (v *View) OpenDeleteDialog(gatewayID string) {
	g, ok := v.catalog().GatewayByID(gatewayID)
	if !ok {
		return
	}
	v.startGatewayDraft(g, true)
	v.notifyDirty()
}

// SelectGateway selects gatewayID in the detail panel and resets detail scroll.
func (v *View) SelectGateway(gatewayID string) {
	v.selectGateway(gatewayID)
}

// SelectedGateway returns the currently selected gateway ID.
func (v *View) SelectedGateway() string {
	return v.selected
}

// SetSidebarWidth updates the gateway list sidebar width. Non-positive values
// fall back to theme.Current().Size.Sider.
func (v *View) SetSidebarWidth(width float32) {
	v.sidebarWidth = width
}

// FocusSearch moves keyboard focus to the gateway sidebar search input.
func (v *View) FocusSearch() {
	v.search.Focus()
}

// StartTest starts an event-driven connectivity test for gatewayID's full hop
// chain. Any previously running test is cancelled first.
func (v *View) StartTest(gatewayID string) {
	v.startGatewayTest(gatewayID)
}

// CancelTest cancels any active gateway chain connectivity test.
func (v *View) CancelTest() {
	v.cancelGatewayTest()
}

// ClearSecrets scrubs sensitive in-memory credential drafts (SOCKS5 password,
// WireGuard private key and preshared key) without tearing down open dialogs.
func (v *View) ClearSecrets() {
	if v == nil || v.draft == nil {
		return
	}
	v.draft.password, v.draft.wg.private, v.draft.wg.psk = "", "", ""
}

// ClearTransientState cancels any active chain test, clears cached diagnostic
// results, scrubs in-memory secret drafts, and dismisses transient dialogs.
func (v *View) ClearTransientState() {
	if v == nil {
		return
	}
	v.cancelGatewayTest()
	v.clearTestResults()
	v.ClearSecrets()
	v.open = false
	v.draft = nil
	v.notifyDirty()
}

// Wait blocks until all view-owned background goroutines (chain tests,
// WireGuard file reads/key derivation, and async catalog commits) exit.
func (v *View) Wait() {
	if v == nil {
		return
	}
	v.workers.Wait()
}

func (v *View) catalog() *svccatalog.Service {
	if v.deps.App != nil {
		return v.deps.App.Catalog()
	}
	if v.fallbackCatalog == nil {
		v.fallbackCatalog = svccatalog.New(svccatalog.Options{})
	}
	return v.fallbackCatalog
}

func (v *View) syncSnapshot() svccatalog.Snapshot {
	cat := v.catalog()
	rev := cat.Rev()
	if v.snapSynced && v.snapRev == rev {
		return v.snap
	}
	v.snap = cat.Snapshot()
	v.snapRev = v.snap.Rev
	v.snapSynced = true
	return v.snap
}

func (v *View) baseContext() context.Context {
	if v.deps.App != nil && v.deps.App.Context() != nil {
		return v.deps.App.Context()
	}
	return context.Background()
}

func (v *View) themeEnv() host.ThemeEnv {
	if v.deps.ThemeEnv != nil {
		env := v.deps.ThemeEnv()
		if env.Tokens == nil {
			env.Tokens = theme.Current()
		}
		return env
	}
	return host.ThemeEnv{Tokens: theme.Current()}
}

func (v *View) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if v.deps.Host != nil {
		v.deps.Host.RunOnUI(fn)
		return
	}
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

func (v *View) isCatalogSaving() bool {
	if v.saving.Load() {
		return true
	}
	if v.deps.IsCatalogSaving != nil {
		return v.deps.IsCatalogSaving()
	}
	return false
}

func (v *View) listWidth(t *theme.Theme) float32 {
	if v.sidebarWidth > 0 {
		return v.sidebarWidth
	}
	return t.Size.Sider
}

func (v *View) searchShortcut(snap svccatalog.Snapshot) string {
	if binding, ok := snap.Preferences.Keymap["host.search"]; ok {
		return binding
	}
	return "Cmd+F"
}

func (v *View) selectGateway(id string) {
	if v.selected != id {
		v.selected, v.scroll = id, ui.ScrollState{}
	}
}

func (v *View) setDefaultGateway(id string) {
	v.commitCatalogMutation(nil, func() error {
		return v.catalog().SetDefaultGateway(id)
	}, func(err error) {
		if err == nil {
			return
		}
		if v.deps.Host != nil {
			v.deps.Host.ShowToast(host.Toast{
				ID:         "database-write-error",
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageUnableToSaveDefaultGateway"),
				DetailText: locales.ErrorText(err),
			})
		}
	})
}

func (v *View) commitCatalogMutation(changes *store.VaultChanges, mutate func() error, done func(error)) {
	if v.isCatalogSaving() {
		return
	}
	cat := v.catalog()
	cp := cat.Checkpoint()
	if err := mutate(); err != nil {
		cat.Restore(cp)
		v.snapSynced = false
		if done != nil {
			done(err)
		}
		v.notifyDirty()
		return
	}
	v.snapSynced = false

	saveFn := v.deps.SaveCatalog
	if saveFn == nil {
		if v.deps.App != nil && v.deps.App.Store() != nil {
			app := v.deps.App
			saveFn = func(ctx context.Context, vc *store.VaultChanges) error {
				return app.SaveCatalogWithWorkspace(ctx, nil, vc)
			}
		} else {
			if done != nil {
				done(nil)
			}
			v.notifyDirty()
			return
		}
	}

	v.saving.Store(true)
	v.notifyDirty()
	baseCtx := v.baseContext()
	v.workers.Go(func() {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), 10*time.Second)
		err := saveFn(saveCtx, changes)
		cancel()
		if baseCtx.Err() != nil {
			v.saving.Store(false)
			return
		}
		v.runOnUI(func() {
			v.saving.Store(false)
			if baseCtx.Err() != nil {
				return
			}
			if err != nil {
				cat.Restore(cp)
			}
			if done != nil {
				done(err)
			}
			v.notifyDirty()
		})
	})
}

func cloneWGConfig(config wggateway.Config) wggateway.Config {
	config.Addresses = slices.Clone(config.Addresses)
	config.AllowedIPs = slices.Clone(config.AllowedIPs)
	config.DNS = slices.Clone(config.DNS)
	return config
}

func gatewayByID(snap svccatalog.Snapshot, id string) (svccatalog.GatewayRecord, bool) {
	if i := slices.IndexFunc(snap.Gateways, func(g svccatalog.GatewayRecord) bool { return g.ID == id }); i >= 0 {
		return snap.Gateways[i], true
	}
	return svccatalog.GatewayRecord{}, false
}

func hostByID(snap svccatalog.Snapshot, id string) (svccatalog.HostRecord, bool) {
	if id == "" {
		return svccatalog.HostRecord{}, false
	}
	if i := slices.IndexFunc(snap.Hosts, func(h svccatalog.HostRecord) bool { return h.ID == id }); i >= 0 {
		return snap.Hosts[i], true
	}
	return svccatalog.HostRecord{}, false
}

func gatewayName(snap svccatalog.Snapshot, id string) string {
	if id == "" || id == directGateway {
		return locales.T("messageDirect")
	}
	if g, ok := gatewayByID(snap, id); ok {
		return g.Name
	}
	return locales.T("messageTheGatewayNoLongerExists")
}

func (v *View) gatewayChain(id string) []svccatalog.GatewayRecord {
	if id == "" {
		return nil
	}
	chain, _ := v.catalog().GatewayChain(id, nil)
	return chain
}

func gatewayHost(snap svccatalog.Snapshot, g svccatalog.GatewayRecord) (svccatalog.HostRecord, string, bool) {
	if h, ok := hostByID(snap, g.SSHProfileID); ok && h.Endpoint.Protocol == "" {
		return h, h.ID, true
	}
	return svccatalog.HostRecord{}, "", false
}

func gatewayEndpoint(snap svccatalog.Snapshot, g svccatalog.GatewayRecord) string {
	switch g.Kind {
	case "wireguard":
		if g.WG == nil {
			return ""
		}
		return g.WG.Endpoint
	case "ssh":
		if h, _, ok := gatewayHost(snap, g); ok {
			return h.Endpoint.Host + ":" + strconv.Itoa(h.Endpoint.Port)
		}
		return ""
	default:
		if g.SOCKS == nil {
			return ""
		}
		return g.SOCKS.Address + ":" + strconv.Itoa(g.SOCKS.Port)
	}
}

func gatewayAddress(snap svccatalog.Snapshot, g svccatalog.GatewayRecord) string {
	if g.Kind == "ssh" {
		if h, _, ok := gatewayHost(snap, g); ok {
			return h.Endpoint.User + "@" + h.Endpoint.Host + ":" + strconv.Itoa(h.Endpoint.Port)
		}
	}
	return gatewayEndpoint(snap, g)
}

func gatewayKindLabel(kind string) string {
	switch kind {
	case "wireguard":
		return "WireGuard"
	case "ssh":
		return "SSH"
	default:
		return "SOCKS5"
	}
}

func gatewayLegLabel(kind string) string {
	switch kind {
	case "ssh":
		return locales.T("messageSshTunnel")
	case "wireguard":
		return "WireGuard"
	default:
		return locales.T("messageViaProxy")
	}
}

func gatewayKindLook(t *theme.Theme, kind string) (*ui.SVG, color.NRGBA) {
	choices := t.Color.AccentChoices
	switch kind {
	case "wireguard":
		return routeIcon, choices.Purple
	case "ssh":
		return terminalIcon, choices.Blue
	default:
		return globeIcon, choices.Purple
	}
}

func gatewayTile(c *ui.Context, t *theme.Theme, icon *ui.SVG, brand color.NRGBA, box, glyph, radius float32) ui.Element {
	background, ink := t.Color.Surface.Control, t.Color.Icon.Default
	if brand.A != 0 {
		background, ink = t.OSLogoBg(brand), uikit.OSLogoInk(brand)
	}
	return ui.Box(c).Size(box, box).Shrink(0).Radius(radius).Background(uikit.Color(background)).Center().PassThrough().Children(func() {
		ui.Icon(c, icon).Size(glyph, glyph).TextColor(uikit.Color(ink)).PassThrough()
	})
}

func gatewayKindTile(c *ui.Context, t *theme.Theme, kind string, box, glyph, radius float32) ui.Element {
	icon, brand := gatewayKindLook(t, kind)
	return gatewayTile(c, t, icon, brand, box, glyph, radius)
}

func gatewayDashes(c *ui.Context, t *theme.Theme, width float32) ui.Element {
	return ui.Box(c).Width(width).Height(8).Shrink(0).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
		var line ui.Path
		line.MoveTo(r.X, r.Y+r.H/2).LineTo(r.X+r.W, r.Y+r.H/2).Dash(0, 4, 4)
		p.StrokePath(&line, t.Size.FocusRing, uikit.Color(t.Color.Border.ControlHover))
	})
}

func hostKindLabel(ep profile.Endpoint) string {
	if ep.Protocol == "" {
		return locales.T("messageSshHost")
	}
	return strings.ToUpper(ep.Protocol) + locales.T("messageSite")
}

func gatewayFollowers(snap svccatalog.Snapshot) int {
	count := 0
	for _, h := range snap.Hosts {
		if h.Endpoint.Gateway == "" {
			count++
		}
	}
	return count
}

func displaceAnimation(env host.ThemeEnv, t *theme.Theme) ui.Animation {
	return env.PositionAnimation(ui.Animation{Spring: uikit.Spring(t.Motion.Spring.Displace)})
}

func listTransition(env host.ThemeEnv, t *theme.Theme) ui.ElementTransition {
	animation := displaceAnimation(env, t)
	return ui.ElementTransition{
		Position: true, Height: true, Animation: &animation,
		Enter: &ui.Motion{Collapse: true}, Exit: &ui.Motion{Collapse: true},
	}
}

func scrollViewport(c *ui.Context, viewportKey, scrollKey string, state *ui.ScrollState, label string, body func(scroller ui.Element)) {
	viewport := ui.Box(c).Key(viewportKey).Grow(1).MinHeight(0).FillWidth().Clip()
	viewport.Children(func() {
		content := ui.Scroll(c.Key(scrollKey)).TrackScroll(state).Fill().MinHeight(0)
		body(content)
		uikit.Scrollbars(c, viewport, content, state, uikit.ScrollbarProps{Label: label})
	})
}

func modalScrollBody(c *ui.Context, t *theme.Theme, parts uikit.ModalParts, key string, state *ui.ScrollState, label string, body func()) {
	reserve := (18 + t.Size.ModalIconTile + 14) + (14 + t.Size.Control + 16)
	scroller := ui.Scroll(c).Key(key).FillWidth().MinHeight(0).Shrink(1).
		MaxHeight(parts.Bounds.MaxHeight - reserve).TrackScroll(state).Children(body)
	uikit.Scrollbars(c, parts.Panel, scroller, state, uikit.ScrollbarProps{Label: label})
}

func modalActionRow(c *ui.Context, parts uikit.ModalParts, cancelLabel, actionLabel string, actionProps uikit.ButtonProps, onAction func()) {
	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
		if uikit.Button(c, cancelLabel, uikit.ButtonProps{}).Clicked() {
			parts.RequestDismiss()
		}
		if uikit.Button(c, actionLabel, actionProps).Clicked() {
			onAction()
		}
	})
}
