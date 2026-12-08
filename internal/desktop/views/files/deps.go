// Package filesview implements the standalone dual-pane SFTP/FTP/local file
// browser, transfer dock, file operation dialogs, and Ch3 transfer conflict
// resolver modal for Burrow's desktop shell.
package filesview

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

// Deps injects headless services, desktop host adapters, theme preferences, and
// persistence/notification hooks into View. All fields are nil-safe for tests.
type Deps struct {
	App           *coreapp.App
	Host          host.ShellActions
	Dialogs       host.Dialogs
	Theme         func() *theme.Theme
	ThemeEnv      func() host.ThemeEnv
	SaveFilePrefs func(svccatalog.FilePrefs)
	SaveWorkspace func()
	OnDirty       func()

	// Optional platform and shell integration hooks (all nil-safe).
	Context              func() context.Context
	Workers              *sync.WaitGroup
	CopyText             func(text string)
	ShowInFolder         func(path string)
	FormatLocale         func() string
	OnEditHost           func(hostID string)
	OnActiveViewsChanged func(active map[string]bool)
	OnLastTabClosed      func()
	OnBeforeActivateTab  func()
	DeferDragAction      func(action func()) bool
}

// WorkspaceState captures the persistable file tabs, shared SFTP connection
// snapshots, and active tab index owned by View.
type WorkspaceState struct {
	FileTabs    []workspace.FileTab
	Connections []workspace.Connection
	ActiveFile  int
}

// TitleBarOptions configures optional leading, add-menu, and trailing chrome
// rendered around the file session tab strip by RenderTitleBar.
type TitleBarOptions struct {
	Leading  func(c *ui.Context)
	BuildAdd func(c *ui.Context)
	Trailing func(c *ui.Context)
}

var errAppUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

func (v *View) theme() *theme.Theme {
	if v.deps.Theme != nil {
		if t := v.deps.Theme(); t != nil {
			return t
		}
	}
	if v.deps.ThemeEnv != nil {
		if env := v.deps.ThemeEnv(); env.Tokens != nil {
			return env.Tokens
		}
	}
	return theme.Current()
}

func (v *View) themeEnv() host.ThemeEnv {
	if v.deps.ThemeEnv != nil {
		env := v.deps.ThemeEnv()
		if env.Tokens == nil {
			env.Tokens = v.theme()
		}
		return env
	}
	return host.ThemeEnv{Tokens: v.theme()}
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

func (v *View) translucencyEnabled() bool {
	return v.themeEnv().TranslucencyEnabled()
}

func (v *View) formatLocale() string {
	if v.deps.FormatLocale != nil {
		return v.deps.FormatLocale()
	}
	return host.FormatLocale()
}

func (v *View) localizedDate(value time.Time, date, clock i18n.Style) string {
	return i18n.FormatDate(v.formatLocale(), value, i18n.DateOptions{Date: date, Time: clock})
}

func (v *View) copyText(text string) {
	if v.deps.CopyText != nil {
		v.deps.CopyText(text)
		return
	}
	host.WriteClipboardText(text)
}

func (v *View) showInFolder(location string) {
	if v.deps.ShowInFolder != nil {
		v.deps.ShowInFolder(location)
	}
}

func (v *View) showToast(toast host.Toast) {
	if v.deps.Host != nil {
		v.deps.Host.ShowToast(toast)
	}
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

func (v *View) markDirty() {
	if v.deps.OnDirty != nil {
		v.deps.OnDirty()
		return
	}
	if v.deps.Host != nil {
		v.deps.Host.Invalidate()
	}
}

func (v *View) notifyWorkspaceChanged() {
	if v.deps.SaveWorkspace != nil {
		v.deps.SaveWorkspace()
	}
}

func (v *View) notifyActiveViewsChanged() {
	v.syncConflictViewState()
	if v.deps.OnActiveViewsChanged != nil {
		v.deps.OnActiveViewsChanged(v.ActiveViewIDs())
	}
}

func (v *View) workers() *sync.WaitGroup {
	if v.deps.Workers != nil {
		return v.deps.Workers
	}
	return &v.ownedWG
}

func (v *View) goWorker(fn func()) {
	v.workers().Go(fn)
}

func (v *View) lifetimeCtx() context.Context {
	if v.ctx != nil {
		return v.ctx
	}
	if v.deps.Context != nil {
		if ctx := v.deps.Context(); ctx != nil {
			return ctx
		}
	}
	if v.deps.App != nil {
		if ctx := v.deps.App.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (v *View) businessReady() bool {
	if v.deps.App == nil {
		return false
	}
	return v.deps.App.BusinessReady()
}

func (v *View) preferences() svccatalog.Preferences {
	if v.deps.App != nil {
		return v.deps.App.Catalog().Snapshot().Preferences
	}
	return svccatalog.DefaultPreferences(svccatalog.DefaultTerminalConfig())
}

func (v *View) siteDeletionPending(profileID string) bool {
	return v.deps.App != nil && profileID != "" && v.deps.App.SiteDeletionPending(profileID)
}

func isFTPProtocol(protocol string) bool {
	p := strings.ToLower(protocol)
	return p == "ftp" || p == "ftps"
}
