// Package settingsview implements the standalone desktop Settings view covering
// General, Appearance, Terminal, Files, Shortcuts, Keys & Credentials, Vault
// Security/Unlock, Device Migration, Software Updates, and About/Licenses.
package settingsview

import (
	"context"
	"image/color"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

// Category identifies a top-level Settings navigation category.
type Category int

const (
	CategoryGeneral Category = iota
	CategoryAppearance
	CategoryTerminal
	CategoryFiles
	CategoryShortcuts
	CategoryKeys
	CategoryAbout
	categoryCount
)

var categoryIDs = [categoryCount]string{
	CategoryGeneral:    "general",
	CategoryAppearance: "appearance",
	CategoryTerminal:   "terminal",
	CategoryFiles:      "files",
	CategoryShortcuts:  "shortcuts",
	CategoryKeys:       "keys",
	CategoryAbout:      "about",
}

// ID returns the persisted string identifier for c.
func (c Category) ID() string {
	if c < 0 || c >= categoryCount {
		return categoryIDs[CategoryTerminal]
	}
	return categoryIDs[c]
}

// CategoryByID maps a persisted settings category identifier to its Category.
func CategoryByID(id string) (Category, bool) {
	for i, candidate := range categoryIDs {
		if candidate == id {
			return Category(i), true
		}
	}
	return CategoryTerminal, false
}

// SystemThemePreferences carries OS-level visual preferences used to resolve
// application accent, contrast, and translucency tokens.
type SystemThemePreferences struct {
	Accent             color.NRGBA
	HighContrast       bool
	ReduceTransparency bool
}

// Deps supplies external services, host capabilities, and shell callbacks to
// View without importing internal/desktop, desktop/shell, or sibling views.
type Deps struct {
	App     *coreapp.App
	Host    desktophost.ShellActions
	Dialogs desktophost.Dialogs

	// Palette returns the active design-token theme. Optional; defaults to
	// ThemeEnv().Tokens or theme.Current().
	Palette func() *theme.Theme
	// ThemeEnv returns per-frame translucency/contrast/motion preferences.
	ThemeEnv func() desktophost.ThemeEnv
	// Surfaces caches derived terminal chrome palettes updated on appearance changes.
	Surfaces *vt.SurfaceCache

	// ValidateMigrationMCP optionally validates MCP tables during migration preflight.
	ValidateMigrationMCP func(context.Context, *store.Store) error
	// LicenseTexts maps license file stems (e.g. "mygo", "radix-colors") to their
	// full notice text for the About/Licenses modal.
	LicenseTexts map[string]string
	// AppIcon optionally overrides the decoded Burrow icon bitmap on About.
	AppIcon *ui.Bitmap

	// Host/OS integration hooks (all optional with safe defaults).
	AppVersion              func() string
	DataDirectory           func() string
	Languages               func() []string
	SetLocale               func(locale string)
	SetAppTheme             func(mode string)
	SystemTheme             func() (isDark bool, prefs SystemThemePreferences)
	CopyText                func(text string) error
	OpenExternal            func(url string) error
	CheckForUpdates         func()
	AutomaticUpdateChecks   func() bool
	SetAutomaticUpdate      func(on bool)
	ConfigureUpdater        func(prefs svccatalog.Preferences)
	ApplyBackgroundPrefs    func(prefs svccatalog.Preferences) error
	SaveCatalog             func(ctx context.Context, changes *store.VaultChanges) error
	PersistBeforeExport     func(done func(error))
	CheckThemeInUse         func(name string) string
	ExtraKeyUseRefs         func(keyID string) []string
	ExtraKeyUseCount        func(keyID string) int
	IsBusy                  func() bool
	OnPrefsApplied          func(svccatalog.Preferences)
	OnTerminalConfigChanged func()
	OnPasswordsCleared      func(profileIDs []string)
	OnMigrationStaged       func(stageDir string)
	OnVaultLocked           func()
	OnVaultUnlocked         func()
	OnVaultStatusChanged    func()
	OnDirty                 func()
}

// View owns Settings, Credentials, Vault Security/Unlock, Device Migration,
// Updates, and About UI state and rendering.
type View struct {
	deps Deps

	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
	uiMu    sync.Mutex

	fallbackCatalog *svccatalog.Service
	surfaces        *vt.SurfaceCache

	catalogRev    uint64
	catalogSynced bool
	prefs         svccatalog.Preferences
	prefsLoadErr  error
	prefsSave     preferenceSaveState
	hosts         []svccatalog.HostRecord
	keys          []store.Key

	appearance         int
	reduceTransparency bool
	category           Category
	sidebarWidth       float32

	searchHandle       ui.Handle
	query              string
	scroll             [categoryCount]ui.ScrollState
	notice             locales.Text
	allSchemes         bool
	recording          string
	pendingBinding     string
	conflictAction     string
	licenseIndex       int
	licenseModalCtrl   uikit.ModalController
	licenseScroll      ui.ScrollState
	updateMirrorDraft  string
	updateMirrorLoaded bool

	choosingDefaultLocalDir bool
	terminal                terminalState
	lastTerminalErr         error

	credentials    credentialState
	security       securityState
	migrationDraft *migrationDraft
	migrationStage string
}

var _ desktophost.ModalSource = (*View)(nil)

// New constructs a standalone Settings view backed by deps.
func New(deps Deps) *View {
	parentCtx := context.Background()
	if deps.App != nil && deps.App.Context() != nil {
		parentCtx = deps.App.Context()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	surfaces := deps.Surfaces
	if surfaces == nil {
		surfaces = vt.NewSurfaceCache()
	}
	v := &View{
		deps:       deps,
		ctx:        ctx,
		cancel:     cancel,
		surfaces:   surfaces,
		appearance: 2,
		category:   CategoryTerminal,
		terminal:   defaultTerminalState(),
	}
	v.syncFromCatalog()
	v.syncVaultStatus()
	return v
}

// Close cancels background tasks owned by View, waits for them to finish, and
// scrubs transient secrets.
func (v *View) Close() {
	if v == nil {
		return
	}
	v.cancelCredentialWork()
	if v.cancel != nil {
		v.cancel()
	}
	v.workers.Wait()
	v.clearSecurityInputs()
	if v.migrationDraft != nil {
		v.discardMigrationDraft(v.migrationDraft)
		v.migrationDraft = nil
	}
}

// Wait blocks until all background goroutines started by View have exited.
func (v *View) Wait() {
	if v == nil {
		return
	}
	v.workers.Wait()
}

// ActiveModal implements host.ModalSource, reporting the identifier of the
// highest-priority active modal or capture owned by View, or "".
func (v *View) ActiveModal() string {
	if v == nil {
		return ""
	}
	switch {
	case v.security.unlockModalOpen:
		return "unlock-modal"
	case v.security.dialog != nil:
		return "security-dialog"
	case v.migrationDraft != nil:
		return "migration-dialog"
	case v.credentials.draft != nil:
		return "credential-dialog"
	case v.licenseIndex > 0:
		return "licenses-modal"
	case v.recording != "":
		return "shortcut-capture"
	default:
		return ""
	}
}

// Render renders the full Settings page (category sidebar and scrollable
// content panel).
func (v *View) Render(c *ui.Context) {
	if v == nil {
		return
	}
	v.syncFromCatalog()
	v.syncVaultStatus()
	v.Tick(c)
	t := v.palette()
	env := v.themeEnv()
	if v.sidebarWidth <= 0 {
		v.sidebarWidth = t.Size.Sider
	}

	ui.Row(c).Key("settings-page").Fill().Gap(8).Children(func() {
		uikit.Card(c, env.CardProps(c, uikit.CardSidebar)).Width(v.sidebarWidth).Shrink(0).FillHeight().Children(func() {
			v.settingsSidebar(c)
		})
		v.settingsContent(c)
		edge := uikit.SidebarDivider(c, locales.T("messageResizeSettingsSidebar"), v.sidebarWidth, 1)
		uikit.ResizeGutter(c, edge, &v.sidebarWidth, t.Size.SiderMinWidth, t.Size.SiderMaxWidth, false)
	})
}

// RenderModals renders all active dialogs owned by Settings (credentials,
// vault protection, unlock modal, device migration, and third-party licenses).
func (v *View) RenderModals(c *ui.Context) {
	if v == nil {
		return
	}
	v.syncFromCatalog()
	v.syncVaultStatus()
	v.credentialDialogs(c)
	v.applicationSecurityDialog(c)
	v.migrationDialog(c)
	v.unlockModal(c)
	v.licenseModal(c)
}

// Tick flushes debounced preference saves and synchronizes catalog changes.
// Call every frame from the shell (even when Settings is not the active section)
// so recent edits persist within the debounce window.
func (v *View) Tick(c *ui.Context) {
	if v == nil || c == nil {
		return
	}
	v.syncFromCatalog()
	if !v.prefsSave.ready(c) {
		return
	}
	data, err := v.PreferencesData()
	if err != nil {
		v.prefsSave.complete(nil)
		v.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
		return
	}
	if v.deps.App == nil || v.deps.App.Store() == nil || len(data) == 0 {
		v.prefsSave.complete(nil)
		return
	}
	ch := v.deps.App.SaveSettingAsync(v.appCtx(), "preferences", data)
	v.awaitPersist(ch, nil, func(err error) {
		v.prefsSave.complete(err)
		if err != nil {
			v.notice = locales.ErrorText(err)
			v.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
		}
		v.invalidate()
	})
}

// Category returns the active Settings category.
func (v *View) Category() Category {
	if v == nil {
		return CategoryTerminal
	}
	return v.category
}

// SetCategory switches the active Settings category, cancelling any in-progress
// shortcut capture and persisting LastSettingsTab.
func (v *View) SetCategory(cat Category) {
	if v == nil || cat < 0 || cat >= categoryCount {
		return
	}
	if cat == v.category {
		return
	}
	v.CancelShortcutRecording()
	v.category = cat
	v.prefs.LastSettingsTab = cat.ID()
	v.preferencesChanged()
}

// FocusSearch moves keyboard focus to the Settings search field.
func (v *View) FocusSearch() {
	if v == nil {
		return
	}
	v.searchHandle.Focus()
}

// Query returns the current Settings search query.
func (v *View) Query() string {
	if v == nil {
		return ""
	}
	return v.query
}

// SetQuery updates the Settings search query.
func (v *View) SetQuery(query string) {
	if v == nil {
		return
	}
	v.query = query
}

// ClearTransientState clears ephemeral UI state (search query, shortcut
// capture, notices, license viewer, non-busy drafts) while preserving
// long-lived ui.Handle bindings.
func (v *View) ClearTransientState() {
	if v == nil {
		return
	}
	v.query = ""
	v.notice = locales.Text{}
	v.allSchemes = false
	v.recording, v.pendingBinding, v.conflictAction = "", "", ""
	v.licenseIndex = 0
	v.licenseScroll.Y = 0
	v.updateMirrorDraft = ""
	v.updateMirrorLoaded = false
	for i := range v.scroll {
		v.scroll[i].Y = 0
		v.scroll[i].X = 0
	}
	v.clearSecurityInputs()
	if !v.credentials.busy && v.credentials.draft != nil {
		clear(v.credentials.draft.data)
		v.credentials.draft.passphrase = ""
		v.credentials.draft = nil
	}
	if !v.security.changing && v.security.dialog != nil {
		v.security.dialog.current, v.security.dialog.password, v.security.dialog.confirm = "", "", ""
		v.security.dialog = nil
	}
	if !v.security.busy {
		v.security.unlockModalOpen = false
	}
	if v.migrationDraft != nil && !v.migrationDraft.busy {
		v.discardMigrationDraft(v.migrationDraft)
		v.migrationDraft = nil
	}
}

// IsBusy reports whether an async settings/credential/security/migration
// operation is currently in flight (used by quit guards).
func (v *View) IsBusy() bool {
	if v == nil {
		return false
	}
	return v.credentials.busy ||
		v.terminal.importing ||
		v.security.busy ||
		v.security.changing ||
		(v.migrationDraft != nil && v.migrationDraft.busy)
}

// InteractionBlocked reports whether blocking security or theme operations
// require an application-level input shield.
func (v *View) InteractionBlocked() bool {
	if v == nil {
		return false
	}
	return v.security.changing || v.terminal.importing
}

// Surfaces returns the terminal chrome SurfaceCache updated by Appearance changes.
func (v *View) Surfaces() *vt.SurfaceCache {
	if v == nil {
		return nil
	}
	return v.surfaces
}

// Preferences returns a copy of the current committed application preferences.
func (v *View) Preferences() svccatalog.Preferences {
	if v == nil {
		return svccatalog.Preferences{}
	}
	v.syncFromCatalog()
	return v.prefs.Clone()
}

// Notice returns the current Settings page banner notice.
func (v *View) Notice() locales.Text {
	if v == nil {
		return locales.Text{}
	}
	return v.notice
}

// SetNotice sets the Settings page banner notice.
func (v *View) SetNotice(text locales.Text) {
	if v == nil {
		return
	}
	v.notice = text
}

// ClearNotice clears the Settings page banner notice.
func (v *View) ClearNotice() {
	if v == nil {
		return
	}
	v.notice = locales.Text{}
}

func (v *View) catalogSvc() *svccatalog.Service {
	if v.deps.App != nil {
		return v.deps.App.Catalog()
	}
	if v.fallbackCatalog == nil {
		v.fallbackCatalog = svccatalog.New(svccatalog.Options{SyncGlobalTermTheme: true})
	}
	return v.fallbackCatalog
}

func (v *View) appCtx() context.Context {
	if v.ctx != nil {
		return v.ctx
	}
	return context.Background()
}

func (v *View) businessReady() bool {
	if v.deps.App == nil {
		return !v.security.changing && v.migrationStage == ""
	}
	return v.deps.App.BusinessReady() && !v.security.changing
}

func (v *View) externalBusy() bool {
	return v.deps.IsBusy != nil && v.deps.IsBusy()
}

func (v *View) palette() *theme.Theme {
	if v.deps.Palette != nil {
		if t := v.deps.Palette(); t != nil {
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

func (v *View) themeEnv() desktophost.ThemeEnv {
	if v.deps.ThemeEnv != nil {
		env := v.deps.ThemeEnv()
		if env.Tokens == nil {
			env.Tokens = v.palette()
		}
		return env
	}
	return desktophost.ThemeEnv{
		Tokens:             v.palette(),
		Translucency:       v.prefs.Translucency,
		ReduceTransparency: v.reduceTransparency,
		ReduceMotion:       v.prefs.ReduceMotion,
	}
}

func (v *View) motion(c *ui.Context) uikit.MotionMode {
	return v.themeEnv().Motion(c)
}

func (v *View) reduceMotion(c *ui.Context) bool {
	return v.themeEnv().ReducedMotion(c)
}

func (v *View) invalidate() {
	if v.deps.Host != nil {
		v.deps.Host.Invalidate()
	}
	if v.deps.OnDirty != nil {
		v.deps.OnDirty()
	}
}

func (v *View) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if v.deps.Host != nil {
		v.deps.Host.RunOnUI(fn)
		return
	}
	v.uiMu.Lock()
	defer v.uiMu.Unlock()
	fn()
}

func (v *View) showToast(c *ui.Context, toast desktophost.Toast) {
	if v.deps.Host != nil {
		v.deps.Host.ShowToast(toast)
		return
	}
	if c != nil {
		uikit.Toast(c, toast.ToUIKitProps())
	}
}

func (v *View) persistenceNotice(title func() string, err error) {
	if err == nil {
		return
	}
	v.showToast(nil, desktophost.Toast{
		ID:         "database-write-error",
		Tone:       uikit.ToneDanger,
		TitleText:  locales.Deferred(title),
		DetailText: locales.ErrorText(err),
	})
	v.invalidate()
}

func (v *View) appVersion() string {
	if v.deps.AppVersion != nil {
		if ver := v.deps.AppVersion(); ver != "" {
			return ver
		}
	}
	if v.deps.App != nil {
		if ver := v.deps.App.Capabilities().AppVersion; ver != "" {
			return ver
		}
	}
	return desktophost.AppVersion()
}

func (v *View) dataDirectory() string {
	if v.deps.DataDirectory != nil {
		if dir := v.deps.DataDirectory(); dir != "" {
			return dir
		}
	}
	if v.deps.App != nil {
		return v.deps.App.Capabilities().DataDir
	}
	return ""
}

func (v *View) supportedLocales() []string {
	if v.deps.Languages != nil {
		if langs := v.deps.Languages(); len(langs) > 0 {
			return slices.Clone(langs)
		}
	}
	if v.deps.App != nil {
		if langs := v.deps.App.Capabilities().SupportedLocales; len(langs) > 0 {
			return slices.Clone(langs)
		}
	}
	return []string{"zh-Hans", "en"}
}

func (v *View) copyText(text string) error {
	if v.deps.CopyText != nil {
		return v.deps.CopyText(text)
	}
	desktophost.WriteClipboardText(text)
	return nil
}

func (v *View) openExternal(url string, onErr func(error)) {
	if v.deps.OpenExternal == nil {
		return
	}
	openFn := v.deps.OpenExternal
	ctx := v.appCtx()
	// OpenExternal dispatches synchronously to the native main loop, so keep it
	// detached from v.workers to avoid deadlocking Close() during OnQuit.
	go func() {
		if err := openFn(url); err != nil {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			v.runOnUI(func() {
				if onErr != nil {
					onErr(err)
				}
				v.invalidate()
			})
		}
	}()
}

func (v *View) requestQuit() {
	if v.deps.Host != nil {
		v.deps.Host.RequestQuit()
		return
	}
	desktophost.Quit()
}

func (v *View) awaitPersist(ch <-chan error, cancel context.CancelFunc, done func(error)) {
	if ch == nil {
		if cancel != nil {
			cancel()
		}
		if done != nil {
			done(nil)
		}
		return
	}
	if done == nil && cancel == nil {
		return
	}
	ctx := v.appCtx()
	v.workers.Go(func() {
		err := <-ch
		if cancel != nil {
			cancel()
		}
		if done == nil || ctx.Err() != nil {
			return
		}
		v.runOnUI(func() {
			if ctx.Err() != nil {
				return
			}
			done(err)
		})
	})
}

func (v *View) saveCatalogAsync(changes *store.VaultChanges, done func(error)) {
	if v.deps.SaveCatalog != nil {
		saveFn := v.deps.SaveCatalog
		ctx, cancel := context.WithTimeout(context.WithoutCancel(v.appCtx()), 10*time.Second)
		v.workers.Go(func() {
			err := saveFn(ctx, changes)
			cancel()
			if v.appCtx().Err() != nil {
				return
			}
			v.runOnUI(func() {
				if v.appCtx().Err() != nil {
					return
				}
				v.syncFromCatalog()
				if done != nil {
					done(err)
				}
			})
		})
		return
	}
	if v.deps.App == nil || v.deps.App.Store() == nil {
		if done != nil {
			done(nil)
		}
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(v.appCtx()), 10*time.Second)
	v.awaitPersist(v.deps.App.SaveCatalogWithWorkspaceAsync(saveCtx, nil, changes), cancel, func(err error) {
		v.syncFromCatalog()
		if done != nil {
			done(err)
		}
	})
}

func bilingualKeywords(keys ...string) string {
	var b strings.Builder
	for _, key := range keys {
		b.WriteString(locales.Catalog.Format("zh-Hans", key, nil))
		b.WriteByte(' ')
		b.WriteString(locales.Catalog.Format("en", key, nil))
		b.WriteByte(' ')
	}
	return b.String()
}
