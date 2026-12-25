//go:build ignore

// Run from the repository root: go run tools/build/pages-tokens.go > website/tokens.css
package main

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

func palette(t *theme.Theme) {
	c := t.Color
	violet := theme.RadixLight.Violet
	if t.IsDark {
		violet = theme.RadixDark.Violet
	}
	for _, v := range []struct {
		name string
		ink  color.NRGBA
	}{
		{"window", c.Bg.Window}, {"card", c.Surface.Card}, {"raised", c.Surface.Raised}, {"terminal", c.Surface.Terminal},
		{"sunken", c.Surface.Sunken}, {"field", c.Surface.Field}, {"control", c.Surface.Control},
		{"control-hover", c.Surface.ControlStrong}, {"row-hover", c.State.RowHover}, {"rail-sel", c.State.RailSelected},
		{"sel-blue", c.State.SelectedAccent}, {"blue-sub", c.Accent.Subtle}, {"blue", c.Accent.Default},
		{"blue-ring", c.Focus.Ring}, {"blue-txt", c.Text.Accent}, {"border", c.Border.Raised},
		{"border-ctrl", c.Border.Control}, {"divider", c.Border.Divider},
		{"ink", c.Text.Primary}, {"sec", c.Text.Secondary}, {"muted", c.Text.Muted},
		{"green", c.Success.Default}, {"green-txt", c.Success.Text}, {"green-sub", c.Success.Subtle},
		{"amber", c.Warning.Default}, {"amber-txt", c.Warning.Text}, {"amber-sub", c.Warning.Subtle},
		{"red", c.Danger.Solid}, {"red-txt", c.Danger.Text}, {"red-sub", c.Danger.Subtle},
		{"red-hover", c.Danger.Hover}, {"red-pressed", c.Danger.Pressed},
		{"violet", violet[8]}, {"violet-sub", violet[2]}, {"tab-bg", c.Glass.TitleTab},
		{"modal-scrim", c.Scrim}, {"dialog-scrim", c.Glass.DialogScrim},
		{"segment-track", c.Surface.SegmentTrack}, {"segment-selected", c.Surface.SegmentSelected},
	} {
		fmt.Printf("  --bw-%s: %s;\n", v.name, termtheme.Hex(v.ink))
	}
	fmt.Printf("  --bw-os-mix: %g%%;\n", t.OSLogoTint()*100)
	for _, role := range []struct {
		name   string
		shadow theme.Shadow
	}{
		{"tab", t.Shadow.TitleTab}, {"segment", t.Shadow.Segment}, {"knob", t.Shadow.SwitchKnob},
		{"popup", t.Shadow.PopupGlass}, {"dialog", t.Shadow.Dialog}, {"modal", t.Shadow.Modal},
	} {
		var layers []string
		for _, layer := range role.shadow {
			value := fmt.Sprintf("%gpx %gpx %gpx %gpx %s", layer.X, layer.Y, layer.Blur, layer.Spread, termtheme.Hex(layer.Color))
			if layer.Inset {
				value = "inset " + value
			}
			layers = append(layers, value)
		}
		if len(layers) == 0 {
			layers = append(layers, "none")
		}
		fmt.Printf("  --bw-shadow-%s: %s;\n", role.name, strings.Join(layers, ", "))
	}
	if t.IsDark {
		return
	}
	for _, name := range termtheme.Names() {
		scheme, _ := termtheme.Lookup(name)
		key := strings.ReplaceAll(strings.ToLower(name), " ", "-")
		// A fixed scheme keeps its own chrome when the app appearance changes.
		ink := theme.ForAppearance(scheme.IsDark()).Color.Text
		fmt.Printf("  --terminal-%s-dark: %t;\n", key, scheme.IsDark())
		fmt.Printf("  --terminal-%s-bg: %s;\n", key, termtheme.Hex(scheme.Background))
		fmt.Printf("  --terminal-%s-title: %s;\n", key, termtheme.Hex(theme.EnsureContrast(ink.Primary, scheme.Background, 4.5)))
		fmt.Printf("  --terminal-%s-muted: %s;\n", key, termtheme.Hex(theme.EnsureContrast(ink.Secondary, scheme.Background, 4.5)))
		terminalInks(key, scheme)
	}
}

func terminalInks(key string, scheme *termtheme.Scheme) {
	fmt.Printf("  --terminal-%s-fg: %s;\n", key, termtheme.Hex(scheme.Foreground))
	fmt.Printf("  --terminal-%s-cursor: %s;\n", key, termtheme.Hex(scheme.Cursor))
	fmt.Printf("  --terminal-%s-ansi:", key)
	for _, ink := range scheme.ANSI[:8] {
		fmt.Printf(" %s", termtheme.Hex(ink))
	}
	fmt.Println(";")
}

func geometry(t *theme.Theme) {
	p, r, s, f := t.Space, t.Radius, t.Size, t.Font.Size
	term := termtheme.DefaultPrefs()
	for _, v := range []struct {
		name string
		px   float32
	}{
		{"terminal-font-size", term.FontSize}, {"terminal-line-height", term.LineHeight},
		{"terminal-min-font-size", termtheme.MinFontSize}, {"terminal-max-font-size", termtheme.MaxFontSize},
		{"terminal-max-line-height", termtheme.MaxLineHeight}, {"terminal-font-step", termtheme.FontStep},
		{"terminal-inset", theme.TerminalInset},
		{"terminal-split-inset", theme.TerminalSplitInset}, {"divider-keyboard-step", s.DividerKeyboardStep}, {"resize-keyboard-step", s.ResizeKeyboardStep},
		{"size-drag-pill-max-width", theme.DragPillMaxWidth}, {"size-drag-grab-x", s.DragGrabX},
		{"size-drag-grab-y", s.DragGrabY}, {"size-drag-preview-width", s.DragPreviewWidth},
		{"size-auto-scroll-zone", s.AutoScrollZone}, {"size-panel-header", s.PanelHeader},
		{"size-keycap", s.Keycap}, {"size-preview-inset", s.PreviewInset},
		{"size-gateway-end-min-width", s.GatewayEndMinWidth}, {"size-gateway-hop-min-width", s.GatewayHopMinWidth},
		{"size-gateway-arrow-height", s.GatewayArrowHeight},
		{"space-xxs", p.XXS}, {"space-xs", p.XS}, {"space-sm", p.SM}, {"space-md", p.MD}, {"space-lg", p.LG},
		{"space-xl", p.XL}, {"space-xxl", p.XXL}, {"space-xxxl", p.XXXL},
		{"radius-window", r.Window}, {"radius-card", r.Card}, {"radius-pane", r.Pane},
		{"radius-lift", r.Lift}, {"radius-popover", r.Popover}, {"radius-control", r.Control},
		{"radius-control-sm", r.ControlSm}, {"radius-chip", r.Chip}, {"radius-pill", r.Pill},
		{"font-caption3", f.Caption3}, {"font-caption2", f.Caption2}, {"font-caption", f.Caption},
		{"font-footnote", f.Footnote}, {"font-small", f.Small}, {"font-body", f.Body},
		{"font-body-lg", f.BodyLg}, {"font-title", f.Title},
		{"size-control-xs", s.ControlXs}, {"size-control-sm", s.ControlSm}, {"size-control-md", s.ControlMd},
		{"size-control", s.Control}, {"size-control-lg", s.ControlLg}, {"size-segmented-item", s.SegmentedItem},
		{"size-icon", s.Icon}, {"size-icon-sm", s.IconSm}, {"size-icon-xs", s.IconXs}, {"size-os-logo", s.OsLogo},
		{"size-titlebar", s.Titlebar}, {"size-rail", s.Rail}, {"size-rail-button", s.RailButton},
		{"size-icon-md", s.IconMd}, {"size-tab-content-height", s.TabContentHeight}, {"size-tab-title-max-width", s.TabTitleMaxWidth},
		{"size-grip-width", s.SplitGripWidth}, {"size-grip-height", s.SplitGripHeight},
		{"size-divider-width", s.DividerHandleWidth}, {"size-divider-height", s.DividerHandleHeight},
		{"size-meter-height", s.MeterHeight}, {"size-switch-width", s.SwitchWidth}, {"size-switch-height", s.SwitchHeight},
		{"size-switch-knob", s.SwitchKnob}, {"size-scheme-height", s.SchemePreviewHeight},
		{"size-scheme-font", s.SchemePreviewFont}, {"size-scheme-line", s.SchemePreviewLineHeight},
		{"line-height-name", t.Font.LineHeight.Name}, {"line-height-sub", t.Font.LineHeight.Sub}, {"line-height-body", t.Font.LineHeight.Body},
		{"blur-modal", t.Glass.ModalBlur}, {"blur-popup", t.Glass.PopupBlur},
		{"size-tab-strip-height", s.TabStripHeight}, {"size-status-bar", s.StatusBar},
		{"sider-width", s.Sider}, {"size-sider-min-width", s.SiderMinWidth}, {"size-sider-max-width", s.SiderMaxWidth},
		{"size-catalog-row-height", s.CatalogRowHeight}, {"size-catalog-group-height", s.GroupRow},
		{"size-pane-header", s.PaneHeader}, {"size-pane-status-bar", s.PaneStatusBar},
		{"size-pane-min-width", s.PaneMinWidth}, {"size-pane-min-height", s.PaneMinHeight},
		{"size-stats-panel", s.StatsPanel}, {"size-stats-section-gap", s.StatsSectionGap},
		{"size-stats-chart-height", s.StatsChartHeight}, {"size-stats-net-chart-height", s.StatsNetChartHeight},
		{"size-stats-value-large", s.StatsValueLarge},
		{"size-list-row", s.ListRow}, {"size-file-toolbar", s.FileToolbar}, {"size-file-row", s.FileRow},
		{"size-file-search-width", s.FileSearchWidth}, {"size-file-owner-width", s.FileOwnerWidth},
		{"size-file-permissions-width", s.FilePermissionsWidth}, {"size-mcp-sidebar", max(s.Sider, s.McpSessionListWidth)},
		{"size-transfer-progress", s.TransferProgressWidth}, {"size-transfer-speed", s.TransferSpeedWidth},
		{"size-transfer-status", s.TransferStatusWidth},
		{"size-file-size-width", s.FileSizeWidth}, {"size-file-date-width", s.FileDateWidth},
		{"size-table-name-min-width", s.TableNameMinWidth}, {"size-pane-min-local", s.PaneMinLocal},
		{"size-pane-min-remote", s.PaneMinRemote}, {"size-dock-header", s.DockHeader}, {"size-dock-row", s.DockRow},
		{"size-settings-content", s.SettingsContent}, {"size-settings-row-height", s.SettingsRowHeight},
		{"size-settings-select", s.SettingsSelect}, {"size-settings-number", s.SettingsNumber},
		{"size-stepper-width", s.StepperWidth}, {"size-extension-icon", s.ExtensionIcon},
		{"size-progress", s.Progress},
		{"size-modal-top-min", s.ModalTopMin}, {"size-modal-icon-tile", s.ModalIconTile}, {"size-dialog-title-size", s.DialogTitleSize},
		{"size-credential-modal", s.CredentialModal}, {"size-mcp-key-modal", s.McpKeyModal},
		{"size-host-dialog-width", s.HostDialogWidth}, {"size-group-dialog-width", s.GroupDialogWidth},
	} {
		fmt.Printf("  --%s: %gpx;\n", v.name, v.px)
	}
	fmt.Printf("  --terminal-min-line-ratio: %g;\n", termtheme.MinLineRatio)
	fmt.Printf("  --size-modal-top-ratio: %.5g%%;\n", s.ModalTopRatio*100)
	fmt.Printf("  --dock-max-rows: %g;\n", s.TransferDockMaxRows)
}

// Sample MyGo's own solver through the settling tail, including overshoot.
func spring(name string, s theme.Spring) string {
	o := ui.SpringOptions{Duration: s.Duration, Bounce: s.Bounce, Stiffness: s.Stiffness, Damping: s.Damping}
	d := o.SettleTime()
	fmt.Printf("  --duration-%s: %dms;\n  --%s: var(--ease-pane);\n", name, d.Milliseconds(), name)
	points := []string{"0"}
	const steps = 24
	for i := 1; i < steps; i++ {
		points = append(points, fmt.Sprintf("%.4f", o.Progress(d*time.Duration(i)/steps)))
	}
	return "  --" + name + ": linear(" + strings.Join(points, ", ") + ", 1);"
}

func main() {
	t := theme.Light()
	fmt.Println("/* Generated by go run tools/build/pages-tokens.go. Edit core/design instead. */")
	fmt.Println(".burrow-win {")
	geometry(t)
	palette(t)
	d := t.Motion.Duration
	for _, v := range []struct {
		name     string
		duration time.Duration
	}{
		{"fast", d.Fast}, {"base", d.Base}, {"collapse", d.Collapse}, {"cancel", d.Cancel},
		{"pane-enter", d.PaneEnter}, {"pane-close", d.PaneClose}, {"zoom", d.Zoom}, {"drop", d.Drop},
	} {
		fmt.Printf("  --duration-%s: %dms;\n", v.name, v.duration.Milliseconds())
	}
	e := t.Motion.Easing.Pane
	fmt.Printf("  --ease-pane: cubic-bezier(%g, %g, %g, %g);\n", e[0], e[1], e[2], e[3])
	smooth := spring("smooth", t.Motion.Spring.Smooth)
	displace := spring("displace", t.Motion.Spring.Displace)
	fmt.Println("}")
	fmt.Println(`:root[data-theme="dark"] .burrow-win {`)
	palette(theme.Dark())
	fmt.Println("}")
	fmt.Println("@supports (animation-timing-function: linear(0, 1)) {\n  .burrow-win {")
	fmt.Println("  " + smooth)
	fmt.Println("  " + displace)
	fmt.Println("  }\n}")
}
