package host

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

// Section identifies a top-level workspace page in the desktop shell.
// It aliases workspace.Section so persisted workspace snapshots and desktop
// views share the same enum values without conversion glue.
type Section = workspace.Section

const (
	SectionSSH      Section = workspace.SSH
	SectionFiles    Section = workspace.Files
	SectionGateways Section = workspace.Gateways
	SectionMCP      Section = workspace.MCP
	SectionSettings Section = workspace.Settings
)

// Toast describes a transient notification delivered through the desktop
// shell's central toast slot.
type Toast struct {
	ID          string
	Title       string
	Detail      string
	Tone        uikit.Tone
	ActionLabel string
	Shortcut    string
	Timeout     time.Duration
	OnAction    func()
	// TitleText, DetailText, and ActionText optionally carry locale-reactive
	// text; when non-empty they take precedence over the plain string fields.
	TitleText  locales.Text
	DetailText locales.Text
	ActionText locales.Text
}

// ToUIKitProps converts a shell Toast into uikit.ToastProps.
func (t Toast) ToUIKitProps() uikit.ToastProps {
	title := t.TitleText
	if title.Empty() && t.Title != "" {
		title = locales.Raw(t.Title)
	}
	detail := t.DetailText
	if detail.Empty() && t.Detail != "" {
		detail = locales.Raw(t.Detail)
	}
	action := t.ActionText
	if action.Empty() && t.ActionLabel != "" {
		action = locales.Raw(t.ActionLabel)
	}
	return uikit.ToastProps{
		ID:       t.ID,
		Title:    title,
		Detail:   detail,
		Action:   action,
		Tone:     t.Tone,
		Shortcut: t.Shortcut,
		Timeout:  t.Timeout,
		OnAction: t.OnAction,
	}
}

// ModalSource reports the name of any currently open modal owned by a view or
// shell subsystem, or "" when none is open.
type ModalSource interface {
	ActiveModal() string
}

// ModalSourceFunc adapts a function to ModalSource.
type ModalSourceFunc func() string

// ActiveModal invokes f and returns the active modal name, or "".
func (f ModalSourceFunc) ActiveModal() string {
	if f == nil {
		return ""
	}
	return f()
}

// ModalRegistry aggregates ModalSource entries in registration order so the
// desktop shell can guard menus, tray actions, and global shortcuts centrally.
type ModalRegistry struct {
	sources []ModalSource
}

// Register appends a ModalSource to the registry.
func (r *ModalRegistry) Register(source ModalSource) {
	if r == nil || source == nil {
		return
	}
	r.sources = append(r.sources, source)
}

// ActiveModal returns the first non-empty modal identifier across all
// registered sources, or "" when no modal is open.
func (r *ModalRegistry) ActiveModal() string {
	if r == nil {
		return ""
	}
	for _, source := range r.sources {
		if name := source.ActiveModal(); name != "" {
			return name
		}
	}
	return ""
}

// AnyOpen reports whether any registered ModalSource currently has an open modal.
func (r *ModalRegistry) AnyOpen() bool {
	return r.ActiveModal() != ""
}

// ThemeEnv carries per-frame visual and accessibility preferences from the
// desktop shell into views.
type ThemeEnv struct {
	Tokens             *theme.Theme
	UITheme            *ui.Theme
	Translucency       bool
	ReduceTransparency bool
	HighContrast       bool
	ReduceMotion       string
}

// TranslucencyEnabled reports whether translucent surfaces are enabled for the
// current user and OS accessibility preferences.
func (e ThemeEnv) TranslucencyEnabled() bool {
	return e.Translucency && !e.ReduceTransparency
}

// SurfaceTranslucent reports whether cards on c should render with translucent
// glass fills.
func (e ThemeEnv) SurfaceTranslucent(c *ui.Context) bool {
	if c == nil {
		return false
	}
	return WindowContentVibrancy() && e.TranslucencyEnabled() && c.Vibrancy() && !c.Preferences().HighContrast
}

// CardProps returns standard clipped card properties matching the active
// translucency state.
func (e ThemeEnv) CardProps(c *ui.Context, variant uikit.CardVariant) uikit.CardProps {
	return uikit.CardProps{
		Clip:        true,
		Variant:     variant,
		Translucent: e.SurfaceTranslucent(c),
	}
}

// ReducedMotion reports whether motion should be reduced on c.
func (e ThemeEnv) ReducedMotion(c *ui.Context) bool {
	return uikit.Reduced(c, e.ReduceMotion)
}

// Motion returns the resolved uikit.MotionMode for controls rendered on c.
func (e ThemeEnv) Motion(c *ui.Context) uikit.MotionMode {
	return uikit.MotionOverride(e.ReducedMotion(c))
}

// PositionAnimation adjusts a position animation according to the user's
// reduced-motion setting.
func (e ThemeEnv) PositionAnimation(animation ui.Animation) ui.Animation {
	return uikit.Position(animation, e.ReduceMotion)
}

// ShellActions defines the narrow navigation and coordination contract passed
// from desktop/shell to desktop/views/* so views never import desktop/shell or
// one another.
type ShellActions interface {
	Invalidate()
	RunOnUI(func())
	ShowToast(Toast)
	OpenHostSession(hostID string)
	OpenFileSession(hostID string)
	RevealAgentSession(sessionID string)
	SwitchSection(Section)
	CurrentSection() Section
	RequestQuit()
	AnyModalOpen() bool
}
