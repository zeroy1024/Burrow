package host

import (
	"runtime"
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/desktop/assets"
)

// WindowContentVibrancy reports whether the current OS supports translucent
// window content surfaces behind application cards.
func WindowContentVibrancy() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows"
}

// WindowVibrancy returns the preferred native backdrop material for the main
// desktop window on the current platform.
func WindowVibrancy() mygo.Vibrancy {
	switch runtime.GOOS {
	case "darwin":
		return mygo.VibrancySidebar
	case "windows":
		return mygo.VibrancyMica
	default:
		return mygo.VibrancyNone
	}
}

// DesiredWindowVibrancy resolves the active main-window material for the
// current translucency state.
func DesiredWindowVibrancy(translucent bool) mygo.Vibrancy {
	if translucent {
		return WindowVibrancy()
	}
	return mygo.VibrancyNone
}

// FlyoutVibrancy returns the preferred native backdrop material for the tray
// flyout panel on the current platform.
func FlyoutVibrancy() mygo.Vibrancy {
	switch runtime.GOOS {
	case "darwin":
		return mygo.VibrancyPopover
	case "windows":
		return mygo.VibrancyAcrylic
	default:
		return mygo.VibrancyNone
	}
}

// ShowDockIfHidden restores the macOS Dock icon when the main window returns
// from background-only mode.
func ShowDockIfHidden() {
	if runtime.GOOS == "darwin" && mygo.App.ActivationPolicy() != mygo.ActivationPolicyRegular {
		mygo.App.Dock.Show()
	}
}

// HideDock hides the macOS Dock icon while running in background mode.
func HideDock() {
	if runtime.GOOS == "darwin" {
		mygo.App.Dock.Hide()
	}
}

// TrayPanelSupported reports whether tray icon clicks open a flyout panel.
// Linux AppIndicator only supports native menus.
func TrayPanelSupported() bool { return runtime.GOOS != "linux" }

// TrayHandlers connects native tray click and menu actions to the shell.
type TrayHandlers struct {
	OnOpen         func()
	OnToggleMCP    func()
	OnOpenSettings func()
	OnTogglePanel  func()
}

// TrayLabels holds the current localized labels and enabled flags for the
// native tray menu items.
type TrayLabels struct {
	PendingApprovals int
	Open             string
	Settings         string
	SettingsEnabled  bool
	Status           string
	Toggle           string
	ToggleEnabled    bool
}

// FlyoutConfig describes a tray flyout window's dimensions and content view.
type FlyoutConfig struct {
	Width          int
	Height         int
	Gap            int
	CornerRadius   int
	Shadow         bool
	Translucent    bool
	Content        func(*ui.Context)
	OnCloseRequest func() bool
	OnClosed       func()
}

// Tray owns the OS status-bar icon, its native menu, and the optional flyout
// panel. All methods are nil-safe.
type Tray struct {
	pendingApprovals                     int
	icon                                 *mygo.Tray
	open, status, toggle, settings, quit *mygo.MenuItem
	err                                  error
	panel                                *mygo.Window
	panelWidth                           int
	panelHeight                          int
	allowPanelClose                      bool
	onPanelClosed                        func()
}

// Active reports whether the native tray icon is currently installed.
func (t *Tray) Active() bool {
	return t != nil && t.icon != nil
}

// Err returns the last error encountered when creating the native tray icon.
func (t *Tray) Err() error {
	if t == nil {
		return nil
	}
	return t.err
}

// Panel returns the open flyout window, or nil when the flyout is closed.
func (t *Tray) Panel() *mygo.Window {
	if t == nil {
		return nil
	}
	return t.panel
}

// PanelOpen reports whether the tray flyout panel is currently open.
func (t *Tray) PanelOpen() bool {
	return t != nil && t.panel != nil
}

// Ensure creates the native tray icon and its context menu if not yet active.
func (t *Tray) Ensure(handlers TrayHandlers) error {
	if t == nil {
		return nil
	}
	if t.icon != nil {
		return nil
	}
	t.open = &mygo.MenuItem{Click: menuClick(handlers.OnOpen)}
	t.status = &mygo.MenuItem{Disabled: true}
	t.toggle = &mygo.MenuItem{Click: menuClick(handlers.OnToggleMCP)}
	t.settings = &mygo.MenuItem{Click: menuClick(handlers.OnOpenSettings)}
	t.quit = &mygo.MenuItem{Role: mygo.RoleQuit}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		t.open,
		mygo.Separator(),
		t.status,
		t.toggle,
		mygo.Separator(),
		t.settings,
		t.quit,
	})
	options := mygo.TrayOptions{
		ID: "burrow", Icon: assets.IconPNG, ToolTip: "Burrow", Menu: menu,
	}
	if runtime.GOOS == "darwin" {
		options.Icon = assets.TrayTemplatePNG
		options.IconIsTemplate = true
	}
	if TrayPanelSupported() {
		// Without a menu the click reaches OnClick; the native menu stays
		// on the secondary click.
		options.Menu = nil
	}
	icon, err := mygo.NewTray(options)
	if err != nil {
		*t = Tray{err: err}
		return err
	}
	t.err = nil
	t.icon = icon
	if TrayPanelSupported() {
		if handlers.OnTogglePanel != nil {
			icon.OnClick(handlers.OnTogglePanel)
		}
		icon.OnRightClick(func() {
			t.ClosePanel()
			// Set for this popup only, so that clicks keep toggling the panel.
			icon.SetMenu(menu)
			defer icon.SetMenu(nil)
			icon.PopUpMenu()
		})
	}
	return nil
}

// Destroy closes any open flyout panel, destroys the native tray icon, and
// resets the tray state.
func (t *Tray) Destroy() {
	if t == nil {
		return
	}
	t.ClosePanel()
	if t.icon != nil {
		t.icon.Destroy()
	}
	*t = Tray{}
}

func SetApprovalBadge(count int) {
	if runtime.GOOS != "darwin" {
		return
	}
	label := ""
	if count > 0 {
		label = strconv.Itoa(count)
	}
	mygo.App.Dock.SetBadge(label)
}

// UpdateMenu refreshes the native tray menu labels and enabled states and
// invalidates an open flyout panel.
func (t *Tray) UpdateMenu(labels TrayLabels) {
	if t == nil || t.icon == nil {
		return
	}
	t.InvalidatePanel()
	if runtime.GOOS == "darwin" && t.pendingApprovals != labels.PendingApprovals {
		t.pendingApprovals = labels.PendingApprovals
		title := ""
		if t.pendingApprovals > 0 {
			title = "🟠 " + strconv.Itoa(t.pendingApprovals)
		}
		t.icon.SetTitle(title)
	}
	setMenuLabel(t.open, labels.Open)
	setMenuLabel(t.settings, labels.Settings)
	setMenuEnabled(t.settings, labels.SettingsEnabled)
	setMenuLabel(t.status, labels.Status)
	setMenuLabel(t.toggle, labels.Toggle)
	setMenuEnabled(t.toggle, labels.ToggleEnabled)
}

// ClearQuitAccelerator clears any keyboard accelerator from the tray's quit
// menu item so only the main app menu owns Command+Q on macOS.
func (t *Tray) ClearQuitAccelerator() {
	if t != nil && t.quit != nil {
		t.quit.SetAccelerator("")
	}
}

// OpenPanel opens the tray flyout panel anchored to the native tray icon.
func (t *Tray) OpenPanel(cfg FlyoutConfig) *mygo.Window {
	if t == nil || t.icon == nil {
		return nil
	}
	t.ClosePanel()
	width := cfg.Width
	height := t.panelHeight
	if height == 0 || t.panelWidth != width {
		height = cfg.Height
	}
	material := mygo.VibrancyNone
	if cfg.Translucent {
		material = FlyoutVibrancy()
	}
	t.allowPanelClose = false
	panel := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         t.icon,
		Placement:    mygo.PlacementBottom,
		Gap:          cfg.Gap,
		Width:        width,
		Height:       height,
		Focusable:    true,
		Shadow:       cfg.Shadow,
		Vibrancy:     material,
		CornerRadius: cfg.CornerRadius,
		Content:      ui.View(cfg.Content),
	})
	t.panel = panel
	t.panelWidth = width
	t.panelHeight = height
	t.onPanelClosed = cfg.OnClosed
	if cfg.OnCloseRequest != nil {
		onCloseRequest := cfg.OnCloseRequest
		panel.OnClose(func(e *mygo.CloseEvent) {
			if t.panel == panel && !t.allowPanelClose && onCloseRequest() {
				e.PreventDefault()
			}
		})
	}
	panel.OnClosed(func() {
		if t.panel == panel {
			t.panel = nil
			t.allowPanelClose = false
			cb := t.onPanelClosed
			t.onPanelClosed = nil
			if cb != nil {
				cb()
			}
		}
	})
	return panel
}

// ClosePanel closes the flyout panel immediately if it is currently open.
func (t *Tray) ClosePanel() {
	if t == nil || t.panel == nil {
		return
	}
	panel := t.panel
	cb := t.onPanelClosed
	t.panel = nil
	t.allowPanelClose = true
	t.onPanelClosed = nil
	panel.Close()
	t.allowPanelClose = false
	if cb != nil {
		cb()
	}
}

// ClosePanelAsync schedules an immediate panel close on the flyout's event loop,
// safe to call from inside a ui.View build pass.
func (t *Tray) ClosePanelAsync() {
	if t == nil || t.panel == nil {
		return
	}
	panel := t.panel
	panel.Update(func() {
		if t.panel == panel {
			t.ClosePanel()
		}
	})
}

// ResizePanel updates the remembered flyout dimensions and resizes the open
// panel when measured content size changes.
func (t *Tray) ResizePanel(width, height int) {
	if t == nil || width <= 0 || height <= 0 {
		return
	}
	if width == t.panelWidth && height == t.panelHeight {
		return
	}
	t.panelWidth = width
	t.panelHeight = height
	if t.panel != nil {
		t.panel.SetSize(width, height)
	}
}

// PanelAnchorOrigin returns the normalized transform origin [0..1] on the card
// that aligns with the native tray icon, plus whether the flyout opened above
// the icon (e.g. Windows bottom taskbar).
func (t *Tray) PanelAnchorOrigin(cardWidth, padX float32) (originX, originY float32, above bool) {
	if t == nil || t.icon == nil || t.panel == nil || cardWidth <= 0 {
		return 0.5, 0, false
	}
	return panelAnchorOrigin(t.icon.Bounds(), t.panel.Bounds(), cardWidth, padX)
}

func panelAnchorOrigin(trayRect, panelRect mygo.Rectangle, cardWidth, padX float32) (originX, originY float32, above bool) {
	if cardWidth <= 0 || trayRect.Width <= 0 || trayRect.Height <= 0 || panelRect.Width <= 0 || panelRect.Height <= 0 {
		return 0.5, 0, false
	}
	trayCenterX := float32(trayRect.X) + float32(trayRect.Width)/2
	cardLeftX := float32(panelRect.X) + padX
	originX = max(0.12, min(0.88, (trayCenterX-cardLeftX)/cardWidth))
	trayCenterY := float32(trayRect.Y) + float32(trayRect.Height)/2
	panelCenterY := float32(panelRect.Y) + float32(panelRect.Height)/2
	if trayCenterY > panelCenterY {
		return originX, 1, true
	}
	return originX, 0, false
}

// InvalidatePanel schedules a redraw on the open flyout panel, if any.
func (t *Tray) InvalidatePanel() {
	if t != nil && t.panel != nil {
		t.panel.Invalidate()
	}
}

// AppMenuLabels holds localized titles for the native application menu bar.
type AppMenuLabels struct {
	Settings        string
	CheckUpdates    string
	Tabs            string
	PreviousTab     string
	NextTab         string
	RunInBackground string
}

// AppMenuHandlers connects native menu actions back to the shell.
type AppMenuHandlers struct {
	OnSettings     func()
	OnCheckUpdates func()
	OnPreviousTab  func()
	OnNextTab      func()
	OnBackground   func()
}

// AppMenu owns the native application menu items that update dynamically at
// runtime. All methods are nil-safe.
type AppMenu struct {
	settings     *mygo.MenuItem
	checkUpdates *mygo.MenuItem
	tabs         *mygo.MenuItem
	previousTab  *mygo.MenuItem
	nextTab      *mygo.MenuItem
	background   *mygo.MenuItem
	quit         *mygo.MenuItem
}

// InstallAppMenu installs the native desktop application menu bar on macOS.
// Windows and Linux use hidden custom titlebars without a menu bar; installing
// an app menu there intercepts F10/Alt inside terminals and opens a macOS-shaped
// menu bar, while tab cycling and text editing are already handled in-app.
func InstallAppMenu(labels AppMenuLabels, handlers AppMenuHandlers) *AppMenu {
	if runtime.GOOS != "darwin" {
		return nil
	}
	m := &AppMenu{
		settings: &mygo.MenuItem{
			Label: labels.Settings,
			Click: menuClick(handlers.OnSettings),
		},
		checkUpdates: &mygo.MenuItem{
			Label: labels.CheckUpdates,
			Click: menuClick(handlers.OnCheckUpdates),
		},
		previousTab: &mygo.MenuItem{
			Label: labels.PreviousTab, Accelerator: "Ctrl+Shift+Tab",
			Click: menuClick(handlers.OnPreviousTab),
		},
		nextTab: &mygo.MenuItem{
			Label: labels.NextTab, Accelerator: "Ctrl+Tab",
			Click: menuClick(handlers.OnNextTab),
		},
		background: &mygo.MenuItem{
			Label: labels.RunInBackground, Hidden: true,
			Click: menuClick(handlers.OnBackground),
		},
		quit: &mygo.MenuItem{Role: mygo.RoleQuit},
	}
	m.tabs = &mygo.MenuItem{
		Label: labels.Tabs, Submenu: []*mygo.MenuItem{m.previousTab, m.nextTab},
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Burrow", Submenu: []*mygo.MenuItem{
			m.settings, m.checkUpdates,
			{Type: mygo.MenuItemSeparator}, m.background, m.quit,
		}},
		{Role: mygo.RoleEditMenu},
		m.tabs,
		{Role: mygo.RoleWindowMenu},
	})
	mygo.App.SetMenu(menu)
	return m
}

// SetLabels updates the localized labels of the installed native menu bar.
func (m *AppMenu) SetLabels(labels AppMenuLabels) {
	if m == nil {
		return
	}
	setMenuLabel(m.settings, labels.Settings)
	setMenuLabel(m.checkUpdates, labels.CheckUpdates)
	setMenuLabel(m.tabs, labels.Tabs)
	setMenuLabel(m.previousTab, labels.PreviousTab)
	setMenuLabel(m.nextTab, labels.NextTab)
	setMenuLabel(m.background, labels.RunInBackground)
}

// SyncQuitShortcut updates macOS Command+Q ownership between Quit and Run in
// Background while keeping the tray's Quit item free of an accelerator.
func (m *AppMenu) SyncQuitShortcut(cmdQBackground bool, tray *Tray) {
	if runtime.GOOS != "darwin" {
		return
	}
	quitShortcut, backgroundShortcut := "Cmd+Q", ""
	if cmdQBackground {
		quitShortcut, backgroundShortcut = "", "Cmd+Q"
	}
	// Keep explicit quit actions intact; only the app menu owns Command+Q.
	if m != nil {
		if m.quit != nil {
			m.quit.SetAccelerator(quitShortcut)
		}
		if m.background != nil {
			m.background.SetAccelerator(backgroundShortcut)
			m.background.SetVisible(cmdQBackground)
		}
	}
	tray.ClearQuitAccelerator()
}

// OnLocaleChanged subscribes to host locale updates and returns an unsubscribe
// callback.
func OnLocaleChanged(fn func(string)) func() {
	return mygo.App.OnLocaleChanged(fn)
}

func menuClick(fn func()) func(*mygo.MenuItem, *mygo.Window) {
	return func(*mygo.MenuItem, *mygo.Window) {
		if fn != nil {
			fn()
		}
	}
}

func setMenuLabel(item *mygo.MenuItem, label string) {
	if item != nil {
		item.SetLabel(label)
	}
}

func setMenuEnabled(item *mygo.MenuItem, enabled bool) {
	if item != nil {
		item.SetEnabled(enabled)
	}
}
