package settingsview

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

type terminalState struct {
	mode        termtheme.Mode
	prefs       termtheme.Prefs
	followLight string
	followDark  string
	loadErr     error
	importing   bool
	imported    map[string]string
	revision    uint64
}

func defaultTerminalState() terminalState {
	cfg := app.DefaultTerminalConfig()
	return terminalState{
		mode:        cfg.Mode,
		prefs:       cfg.Prefs,
		followLight: cfg.FollowLight,
		followDark:  cfg.FollowDark,
		imported:    map[string]string{},
	}
}

// TerminalDraft is a mutable copy passed to ChangeTerminalSettings so failed
// validations roll back atomically without leaking into live state.
type TerminalDraft struct {
	Mode             termtheme.Mode
	FollowLight      string
	FollowDark       string
	Prefs            termtheme.Prefs
	LineHeightEdited bool
}

// TerminalSettingsSnapshot exposes the committed terminal theme and font state.
type TerminalSettingsSnapshot struct {
	Mode        termtheme.Mode
	FollowLight string
	FollowDark  string
	Prefs       termtheme.Prefs
	Imported    map[string]string
	Revision    uint64
}

// TerminalSettings returns a copy of the active terminal appearance settings.
func (v *View) TerminalSettings() TerminalSettingsSnapshot {
	v.syncFromCatalog()
	imported := make(map[string]string, len(v.terminal.imported))
	for k, val := range v.terminal.imported {
		imported[k] = val
	}
	prefs := v.terminal.prefs
	prefs.FontFamily = slices.Clone(prefs.FontFamily)
	return TerminalSettingsSnapshot{
		Mode:        v.terminal.mode,
		FollowLight: v.terminal.followLight,
		FollowDark:  v.terminal.followDark,
		Prefs:       prefs,
		Imported:    imported,
		Revision:    v.terminal.revision,
	}
}

// LastTerminalError returns the most recent terminal settings validation or
// import error, or nil if the last terminal operation succeeded.
func (v *View) LastTerminalError() error {
	if v == nil {
		return nil
	}
	return v.lastTerminalErr
}

// ApplyTerminalSettings synchronizes global termtheme state with the current
// terminal settings and notifies listeners.
func (v *View) ApplyTerminalSettings() {
	v.terminal.revision++
	termtheme.SetFollowPair(v.terminal.followLight, v.terminal.followDark)
	termtheme.Apply(v.terminal.mode, v.palette().IsDark)
	if v.deps.OnTerminalConfigChanged != nil {
		v.deps.OnTerminalConfigChanged()
	}
}

// ChangeTerminalSettings applies change to a cloned TerminalDraft, validates
// and commits through the app, and rolls back completely on error.
func (v *View) ChangeTerminalSettings(change func(*TerminalDraft)) error {
	if change == nil {
		return nil
	}
	v.syncFromCatalog()
	prevTerminal := v.terminal
	prevTerminal.prefs.FontFamily = slices.Clone(v.terminal.prefs.FontFamily)
	prevLineHeightEdited := v.prefs.LineHeightEdited

	draft := TerminalDraft{
		Mode:             v.terminal.mode,
		FollowLight:      v.terminal.followLight,
		FollowDark:       v.terminal.followDark,
		Prefs:            v.terminal.prefs,
		LineHeightEdited: v.prefs.LineHeightEdited,
	}
	draft.Prefs.FontFamily = slices.Clone(v.terminal.prefs.FontFamily)
	change(&draft)

	v.terminal.mode = draft.Mode
	v.terminal.followLight = draft.FollowLight
	v.terminal.followDark = draft.FollowDark
	v.terminal.prefs = draft.Prefs
	v.prefs.LineHeightEdited = draft.LineHeightEdited

	if err := v.SaveTerminalSettings(); err != nil {
		v.terminal = prevTerminal
		v.prefs.LineHeightEdited = prevLineHeightEdited
		v.reportTerminalError(err)
		return err
	}
	v.lastTerminalErr = nil
	v.ApplyTerminalSettings()
	return nil
}

// SaveTerminalSettings validates and commits the current terminal settings into
// the app and marks preferences dirty for debounced persistence.
func (v *View) SaveTerminalSettings() error {
	edited := v.prefs.LineHeightEdited
	if err := v.deps.App.UpdateTerminalPrefs(app.TerminalPrefsInput{
		Mode:             v.terminal.mode,
		FollowLight:      v.terminal.followLight,
		FollowDark:       v.terminal.followDark,
		Prefs:            v.terminal.prefs,
		LineHeightEdited: &edited,
	}); err != nil {
		return err
	}
	v.syncFromCatalog()
	v.markPreferencesChanged()
	return nil
}

func (v *View) reportTerminalError(err error) {
	v.lastTerminalErr = err
	if err == nil {
		return
	}
	v.showToast(nil, desktophost.Toast{
		ID:         "terminal-settings-error",
		TitleText:  locales.Key("messageTerminalSettings"),
		DetailText: locales.ErrorText(err),
		Tone:       uikit.ToneDanger,
	})
	v.invalidate()
}

// ImportTerminalThemeFile reads, validates, persists, and activates a custom
// Ghostty color scheme file.
func (v *View) ImportTerminalThemeFile(ctx context.Context, path string) error {
	if ctx == nil {
		ctx = v.appCtx()
	}
	return v.finishThemeImport(v.deps.App.ImportTerminalTheme(ctx, path))
}

func (v *View) finishThemeImport(err error) error {
	if err != nil {
		v.reportTerminalError(err)
		return err
	}
	v.lastTerminalErr = nil
	v.syncFromCatalog()
	v.markPreferencesChanged()
	v.ApplyTerminalSettings()
	return nil
}

func (v *View) chooseTerminalTheme() {
	if err := v.deps.App.LoadErrors().Terminal; err != nil {
		v.reportTerminalError(err)
		return
	}
	if v.deps.Dialogs == nil || v.terminal.importing {
		return
	}
	v.terminal.importing = true
	v.invalidate()
	v.deps.Dialogs.OpenFileAsync(v.appCtx(), desktophost.OpenFileOptions{
		Title:   locales.T("messageImportTerminalColorScheme"),
		Message: locales.T("messageChooseAGhosttyColorSchemeFile"),
	}, func(path string, err error) {
		if err != nil || path == "" {
			v.terminal.importing = false
			if err != nil {
				v.reportTerminalError(err)
			} else {
				v.invalidate()
			}
			return
		}
		ctx := v.appCtx()
		v.workers.Go(func() {
			importErr := v.deps.App.ImportTerminalTheme(ctx, path)
			v.runOnUI(func() {
				v.terminal.importing = false
				_ = v.finishThemeImport(importErr)
				v.invalidate()
			})
		})
	})
}

// ImportedThemeUse returns a localized reason why imported theme name cannot be
// deleted, or "" when it is unused.
func (v *View) ImportedThemeUse(name string) string {
	if err := v.deps.App.CheckThemeDeletion(name); err != nil {
		return locales.ErrorText(err).String()
	}
	if v.deps.CheckThemeInUse != nil {
		if reason := v.deps.CheckThemeInUse(name); reason != "" {
			return reason
		}
	}
	return ""
}

// DeleteImportedTheme deletes an unused custom terminal color scheme from SQLite
// and the app.
func (v *View) DeleteImportedTheme(name string) error {
	if v.terminal.importing {
		return locales.Err("messageProcessingColorScheme")
	}
	if reason := v.ImportedThemeUse(name); reason != "" {
		return errors.New(reason)
	}
	v.terminal.importing = true
	ctx := v.appCtx()
	v.workers.Go(func() {
		err := v.deps.App.DeleteTerminalTheme(ctx, name)
		v.runOnUI(func() {
			v.terminal.importing = false
			if err != nil {
				v.persistenceNotice(locales.Fn("messageUnableToDeleteColorScheme"), err)
				return
			}
			v.syncFromCatalog()
			if v.deps.OnTerminalConfigChanged != nil {
				v.deps.OnTerminalConfigChanged()
			}
			v.invalidate()
		})
	})
	return nil
}

var (
	terminalPreviewOutput = vt.TextLine{
		{Text: "deploy@prod-web-01", Foreground: vt.IndexedColor(2)},
		{Text: ":/srv/app", Foreground: vt.IndexedColor(4)},
		{Text: "$ git status -sb\n"},
		{Text: "## main...origin/main\n", Foreground: vt.IndexedColor(2)},
		{Text: " M ", Foreground: vt.IndexedColor(1)},
		{Text: "config/nginx.conf\n"},
		{Text: "?? ", Foreground: vt.IndexedColor(1)},
		{Text: "scripts/backup.sh"},
	}
	terminalPromptLine = vt.TextLine{
		{Text: "deploy@prod-web-01", Foreground: vt.IndexedColor(2)},
		{Text: ":/srv/app", Foreground: vt.IndexedColor(4)},
		{Text: "$ "},
	}
	schemePreviewOutput = vt.TextLine{
		{Text: "deploy@web", Foreground: vt.IndexedColor(2)},
		{Text: ":~$ ls\n"},
		{Text: "src  ", Foreground: vt.IndexedColor(4)},
		{Text: "bin  ", Foreground: vt.IndexedColor(6)},
		{Text: "a.js\n", Foreground: vt.IndexedColor(5)},
		{Text: "WARN ", Foreground: vt.IndexedColor(3)},
		{Text: "ERR ", Foreground: vt.IndexedColor(1)},
		{Text: "ok"},
	}
)

// TerminalPreviewOutput returns the sample ANSI terminal transcript shown in
// the Terminal settings live preview.
func TerminalPreviewOutput() vt.TextLine {
	return slices.Clone(terminalPreviewOutput)
}

func (v *View) terminalSettings(c *ui.Context) {
	if strings.TrimSpace(v.query) == "" {
		v.terminalPreview(c)
	}
	v.terminalColorSettings(c)
	v.terminalTextSettings(c)
}

func (v *View) terminalPreview(c *ui.Context) {
	t := v.palette()
	scheme := termtheme.Current()
	prefs := v.terminal.prefs
	colors := uikit.ResolveTerminalColors(scheme, prefs.Background, false)
	style := vt.TextStyle{Background: uikit.Color(colors.Background), BoldIsBright: prefs.BoldIsBright}
	uikit.SettingsGroupBody(c).Clip().Children(func() {
		ui.Row(c).FillWidth().Padding(10, 14).Children(func() {
			uikit.SettingsGroupTitle(c, locales.T("messagePreview"), "", func() {
				fontName := resolveTerminalFont(prefs.FontFamily, terminalFontOptions())
				cursorLabels := []string{
					locales.T("messageBlockCursor"),
					locales.T("messageBarCursor"),
					locales.T("messageUnderlineCursor"),
				}
				cursorLabel := cursorLabels[0]
				if int(prefs.CursorShape) >= 0 && int(prefs.CursorShape) < len(cursorLabels) {
					cursorLabel = cursorLabels[prefs.CursorShape]
				}
				uikit.Text(
					c,
					fmt.Sprintf("%s · %s %.1f / %.0f · %s", scheme.Name, fontName, prefs.FontSize, prefs.LineHeight, cursorLabel),
					uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneTertiary},
				)
			})
		})
		ui.Column(c).FillWidth().Padding(14).Background(uikit.Color(colors.Background)).
			TextColor(uikit.Color(colors.Foreground)).SelectionColor(uikit.Color(colors.Selection)).
			Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).Children(func() {
			ui.RichText(c, vt.Spans(terminalPreviewOutput, scheme, style, 0, 0)...).
				FixedLineHeight(prefs.LineHeight).FillWidth()
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.RichText(c, vt.Spans(terminalPromptLine, scheme, style, 0, 0)...).FixedLineHeight(prefs.LineHeight)
				width := prefs.FontSize / 2
				height := prefs.FontSize
				if prefs.CursorShape == termtheme.CursorBar {
					width = t.Size.Divider
				} else if prefs.CursorShape == termtheme.CursorUnderline {
					height = t.Size.Divider
				}
				cursor := ui.Box(c).Size(width, height)
				ink := uikit.Color(scheme.Cursor)
				if !prefs.CursorBlink {
					cursor.Background(ink)
					return
				}
				// Blinking only changes paint, not the layout of the settings page.
				cursor.Draw(func(p *ui.Painter, r ui.Rect) {
					interval := termtheme.CursorBlinkInterval
					phase := time.Duration(p.Now().UnixNano())
					if phase/interval%2 == 0 {
						p.Fill(r, ink, 0)
					}
					p.After(interval - phase%interval)
				})
			})
		})
	})
}

var terminalColorKeywords = sync.OnceValue(func() string {
	return bilingualKeywords(
		"messageColorSchemes", "messageFollowAppAppearance", "messageFixedScheme",
		"messageLightAppearance", "messageDarkAppearance", "messageScheme",
	)
})

func (v *View) terminalColorSettings(c *ui.Context) {
	if v.SettingMatches(locales.T("messageColorSchemes"), terminalColorKeywords()) {
		uikit.SettingsGroup(c, uikit.SettingsGroupProps{
			Title: locales.T("messageColorSchemes"),
			Help:  locales.T("messageClickACardToAssignItsLightOrDarkSlotImportAcceptsGhostty"),
			Actions: func() {
				uikit.Button(
					c,
					locales.T("messageImportScheme"),
					uikit.ButtonProps{Disabled: v.terminal.importing},
				).OnClick(v.chooseTerminalTheme)
			},
		}, func() {
			uikit.SettingsRow(c, uikit.SettingsRowProps{
				Gap: 16, Title: locales.T("messageMode"), Help: locales.T("messageFollowSwitchBetweenTheLightAndDarkSchemesWithAppAppearance"),
				Control: func() {
					index := 0
					if v.terminal.mode.Kind == termtheme.FixedScheme {
						index = 1
					}
					v.settingsSegment(c, "scheme-mode", locales.T("messageColorSchemeMode"),
						[]string{locales.T("messageFollowAppAppearance"), locales.T("messageFixedScheme")},
						index, func(index int) {
							_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
								if index == 0 {
									d.Mode = termtheme.FollowAppTheme()
								} else {
									d.Mode = termtheme.Fixed(termtheme.Current().Name)
								}
							})
						})
				},
			})
			names := termtheme.Names()
			v.schemeGrid(c, names)
			options := v.settingsSchemeOptions(c, names)
			if v.terminal.mode.Kind == termtheme.FollowApp {
				v.schemeSelectRow(c, locales.T("messageLightAppearance"), v.terminal.followLight, options, func(selected string) {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) { d.FollowLight = selected })
				})
				v.schemeSelectRow(c, locales.T("messageDarkAppearance"), v.terminal.followDark, options, func(selected string) {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) { d.FollowDark = selected })
				})
			} else {
				v.schemeSelectRow(c, locales.T("messageScheme"), v.terminal.mode.Name, options, func(selected string) {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) { d.Mode = termtheme.Fixed(selected) })
				})
			}
		})
	}
	v.settingsGroup(c, "MessageBackground", locales.T("messageBackground"), "", []settingField{{
		id: "MessageTerminalBackground", label: locales.T("messageTerminalBackground"),
		help: locales.T("messageSchemeUseItsBackgroundInAnyAppearanceMatchCardUseTheCardBackground"),
		control: func() {
			v.settingsSegment(c, "terminal-bg", locales.T("messageTerminalBackground"),
				[]string{locales.T("messageSchemeDefault"), locales.T("messageMatchCard")},
				int(v.terminal.prefs.Background),
				func(index int) {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
						d.Prefs.Background = termtheme.BackgroundSource(index)
					})
				})
		},
	}})
}

func (v *View) schemeSelectRow(c *ui.Context, label, current string, options []uikit.Option[string], onChange func(string)) {
	uikit.SettingsRow(c, uikit.SettingsRowProps{
		Key: label, Gap: 16, Divider: true, Title: label,
		Control: func() {
			selected := current
			// The value is a per-frame copy; key the control independently of it.
			uikit.Select(c.Key("settings-scheme"), &selected, options, uikit.SelectProps{
				Motion: v.motion(c), Label: label,
			}).Width(v.palette().Size.SettingsSelect)
			if selected != current {
				onChange(selected)
			}
		},
	})
}

func (v *View) schemeGrid(c *ui.Context, allNames []string) {
	names := []string{termtheme.DefaultLight, termtheme.DefaultDark, "Dracula", "Nord"}
	for _, name := range allNames {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	count := len(names)
	if !v.allSchemes && count > 8 {
		names = names[:8]
	}
	ui.Column(c).FillWidth().Padding(6, 14, 16).Gap(12).Children(func() {
		for start := 0; start < len(names); start += 4 {
			ui.Row(c).FillWidth().Gap(12).Children(func() {
				for index := start; index < start+4; index++ {
					if index < len(names) {
						v.schemeCard(c, names[index])
					} else {
						ui.Box(c).Grow(1)
					}
				}
			})
		}
		if count > 8 {
			label := locales.Named("settingsSchemesCount", "count", count)
			if v.allSchemes {
				label = locales.T("messageShowFewer")
			}
			uikit.Button(c, label, uikit.ButtonProps{}).OnClick(func() { v.allSchemes = !v.allSchemes })
		}
	})
}

func (v *View) schemeCard(c *ui.Context, name string) {
	t := v.palette()
	scheme, ok := termtheme.Lookup(name)
	if !ok {
		return
	}
	selected := v.terminal.mode.Kind == termtheme.FixedScheme && v.terminal.mode.Name == name
	badge := ""
	if v.terminal.mode.Kind == termtheme.FollowApp {
		if name == v.terminal.followLight {
			selected = true
			badge = locales.T("messageLight")
		}
		if name == v.terminal.followDark {
			selected = true
			badge = locales.T("messageDark")
		}
	}
	colors := uikit.ResolveTerminalColors(scheme, termtheme.BackgroundScheme, false)
	style := vt.TextStyle{Background: uikit.Color(colors.Background), BoldIsBright: v.terminal.prefs.BoldIsBright}
	item := uikit.SchemeCard(c, uikit.SchemeCardProps{
		Name: name, Badge: badge, Selected: selected, Background: colors.Background, Colors: scheme.ANSI[:8],
	}, func() {
		ui.RichText(c, vt.Spans(schemePreviewOutput, scheme, style, 0, 0)...).
			Height(3 * t.Size.SchemePreviewLineHeight).FixedLineHeight(t.Size.SchemePreviewLineHeight).PassThrough()
	}).OnClick(func() {
		_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
			if d.Mode.Kind == termtheme.FixedScheme {
				d.Mode = termtheme.Fixed(name)
			} else if scheme.IsDark() {
				d.FollowDark = name
			} else {
				d.FollowLight = name
			}
		})
	})
	if _, imported := v.terminal.imported[name]; imported && !termtheme.IsBundled(name) {
		item.ContextMenu(v.importedThemeMenu(c, name))
	}
}

func (v *View) importedThemeMenu(c *ui.Context, name string) func(*ui.Menu) {
	return func(menu *ui.Menu) {
		reason := v.ImportedThemeUse(name)
		label := locales.T("messageDeleteScheme")
		if reason != "" {
			label = locales.Named("commonNameWithReason", "name", label, "reason", reason)
		}
		if menu.Item(label).Disabled(reason != "").Chosen() {
			if err := v.DeleteImportedTheme(name); err != nil {
				v.showToast(c, desktophost.Toast{
					Tone:       uikit.ToneDanger,
					TitleText:  locales.Key("messageUnableToDeleteColorScheme"),
					DetailText: locales.ErrorText(err),
				})
			}
		}
	}
}

func (v *View) settingsSchemeOptions(c *ui.Context, names []string) []uikit.Option[string] {
	t := v.palette()
	options := make([]uikit.Option[string], 0, len(names))
	for _, name := range names {
		scheme, ok := termtheme.Lookup(name)
		if !ok {
			continue
		}
		background := uikit.Color(scheme.Background)
		options = append(options, uikit.Option[string]{Value: name, Label: name, Leading: func() {
			ui.Box(c).Size(t.Size.IconSm, t.Size.IconSm).Radius(t.Radius.Chip).
				Background(background).Border(t.Size.Hairline, uikit.Color(t.Color.Border.Field)).PassThrough()
		}})
	}
	return options
}

var terminalFontOptions = sync.OnceValue(func() []uikit.Option[string] {
	var fonts []string
	for _, family := range ui.FontFamilies() {
		if family.Monospaced {
			fonts = append(fonts, family.Name)
		}
	}
	if index := slices.Index(fonts, "JetBrains Mono"); index > 0 {
		copy(fonts[1:index+1], fonts[:index])
		fonts[0] = "JetBrains Mono"
	}
	return uikit.StringOptions(fonts)
})

var preferredFallbackTerminalFonts = []string{
	"JetBrains Mono",
	"SF Mono",
	"Menlo",
	"Cascadia Mono",
	"Consolas",
	"DejaVu Sans Mono",
	"Ubuntu Mono",
	"Liberation Mono",
	"Noto Sans Mono",
	"Courier New",
}

func resolveTerminalFont(families []string, options []uikit.Option[string]) string {
	if len(options) == 0 {
		if len(families) > 0 {
			return families[0]
		}
		return ""
	}
	match := func(name string) (string, bool) {
		for _, opt := range options {
			if opt.Value == name {
				return opt.Value, true
			}
		}
		for _, opt := range options {
			if strings.EqualFold(opt.Value, name) {
				return opt.Value, true
			}
		}
		return "", false
	}
	for _, family := range families {
		if resolved, ok := match(family); ok {
			return resolved
		}
	}
	for _, fallback := range preferredFallbackTerminalFonts {
		if resolved, ok := match(fallback); ok {
			return resolved
		}
	}
	return options[0].Value
}

func (v *View) terminalTextSettings(c *ui.Context) {
	t := v.palette()
	v.settingsGroup(c, "MessageFont", locales.T("messageFont"), "", []settingField{
		{
			id: "MessageFont", label: locales.T("messageFont"),
			control: func() {
				options := terminalFontOptions()
				selected := resolveTerminalFont(v.terminal.prefs.FontFamily, options)
				if uikit.Select(c, &selected, options, uikit.SelectProps{
					Motion: v.motion(c), Label: locales.T("messageFont"),
				}).Width(t.Size.SettingsSelect).Label(locales.T("messageFont")).Changed() {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
						d.Prefs.FontFamily = []string{selected, "monospace"}
					})
				}
			},
		},
		{
			id: "MessageFontSize", label: locales.T("messageFontSize"),
			control: func() {
				value := float64(v.terminal.prefs.FontSize)
				if settingsNumberInput(c, locales.T("messageFontSize"), &value, 9, 24, 0.5, t.Size.SettingsNumber) {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
						d.Prefs.FontSize = float32(value)
						if !d.LineHeightEdited {
							defaults := termtheme.DefaultPrefs()
							d.Prefs.LineHeight = float32(math.Round(
								value * float64(defaults.LineHeight) / float64(defaults.FontSize),
							))
						}
						d.Prefs.LineHeight = max(d.Prefs.LineHeight, float32(math.Ceil(value*1.2)))
					})
				}
				uikit.Text(c, "px", uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneTertiary})
			},
		},
		{
			id: "MessageLineHeight", label: locales.T("messageLineHeight"),
			control: func() {
				value := float64(v.terminal.prefs.LineHeight)
				if settingsNumberInput(c, locales.T("messageLineHeight"), &value, math.Ceil(float64(v.terminal.prefs.FontSize)*1.2), 40, 1, t.Size.SettingsNumber) {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
						d.Prefs.LineHeight = float32(value)
						d.LineHeightEdited = true
					})
				}
				uikit.Text(c, "px", uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneTertiary})
			},
		},
	})
	v.settingsGroup(c, "MessageCursor", locales.T("messageCursor"), "", []settingField{
		{
			id: "MessageStyle", label: locales.T("messageStyle"),
			control: func() {
				v.settingsSegment(c, "cursor-shape", locales.T("messageCursorStyle"),
					[]string{locales.T("messageBlock"), locales.T("messageBar"), locales.T("messageUnderline")},
					int(v.terminal.prefs.CursorShape),
					func(index int) {
						_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
							d.Prefs.CursorShape = termtheme.CursorShape(index)
						})
					})
			},
		},
		{
			id: "MessageBlink", label: locales.T("messageBlink"),
			control: func() {
				value := v.terminal.prefs.CursorBlink
				if uikit.Switch(c, &value, uikit.ToggleProps{
					Label: locales.T("messageCursorBlink"), Motion: v.motion(c),
				}).Changed() {
					_ = v.ChangeTerminalSettings(func(d *TerminalDraft) {
						d.Prefs.CursorBlink = value
					})
				}
			},
		},
	})
}
