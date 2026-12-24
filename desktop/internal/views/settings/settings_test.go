package settingsview

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
	"golang.org/x/crypto/ssh"
)

type stubShell struct {
	uiMu         sync.Mutex
	mu           sync.Mutex
	invalidates  int
	toasts       []desktophost.Toast
	quitRequests int
}

func (s *stubShell) Invalidate() {
	s.mu.Lock()
	s.invalidates++
	s.mu.Unlock()
}

func (s *stubShell) RunOnUI(fn func()) {
	s.uiMu.Lock()
	defer s.uiMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *stubShell) ShowToast(t desktophost.Toast) {
	s.mu.Lock()
	s.toasts = append(s.toasts, t)
	s.mu.Unlock()
}

func (s *stubShell) OpenHostSession(string)            {}
func (s *stubShell) OpenFileSession(string)            {}
func (s *stubShell) RevealAgentSession(string)         {}
func (s *stubShell) SwitchSection(desktophost.Section) {}
func (s *stubShell) CurrentSection() desktophost.Section {
	return desktophost.SectionSettings
}
func (s *stubShell) RequestQuit() {
	s.mu.Lock()
	s.quitRequests++
	s.mu.Unlock()
}
func (s *stubShell) AnyModalOpen() bool { return false }

type stubDialogs struct {
	openPath string
	openErr  error
	dirPath  string
	dirErr   error
	savePath string
	saveErr  error
}

func (d *stubDialogs) OpenFile(desktophost.OpenFileOptions) (string, error) {
	return d.openPath, d.openErr
}
func (d *stubDialogs) OpenFiles(desktophost.OpenFileOptions) ([]string, error) {
	if d.openPath == "" {
		return nil, d.openErr
	}
	return []string{d.openPath}, d.openErr
}
func (d *stubDialogs) OpenDirectory(desktophost.OpenFileOptions) (string, error) {
	return d.dirPath, d.dirErr
}
func (d *stubDialogs) SaveFile(desktophost.SaveFileOptions) (string, error) {
	return d.savePath, d.saveErr
}
func (d *stubDialogs) OpenFileAsync(_ context.Context, _ desktophost.OpenFileOptions, done func(string, error)) {
	if done != nil {
		done(d.openPath, d.openErr)
	}
}
func (d *stubDialogs) OpenFilesAsync(_ context.Context, _ desktophost.OpenFileOptions, done func([]string, error)) {
	if done != nil {
		var paths []string
		if d.openPath != "" {
			paths = []string{d.openPath}
		}
		done(paths, d.openErr)
	}
}
func (d *stubDialogs) OpenDirectoryAsync(_ context.Context, _ desktophost.OpenFileOptions, done func(string, error)) {
	if done != nil {
		done(d.dirPath, d.dirErr)
	}
}
func (d *stubDialogs) SaveFileAsync(_ context.Context, _ desktophost.SaveFileOptions, done func(string, error)) {
	if done != nil {
		done(d.savePath, d.saveErr)
	}
}

func bootedSettingsView(t *testing.T, dataDir string, extra ...func(*Deps)) (*View, *coreapp.App, *stubShell) {
	t.Helper()
	core := coreapp.New(coreapp.Capabilities{
		DataDir:             dataDir,
		AppVersion:          "1.2.3",
		SupportedLocales:    []string{"zh-Hans", "en"},
		SyncGlobalTermTheme: true,
	}, coreapp.DesktopProfile())
	if err := core.Boot(t.Context()); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	shell := &stubShell{}
	autoChecks := true
	deps := Deps{
		App:  core,
		Host: shell,
		LicenseTexts: map[string]string{
			"mygo":         "MIT License (MyGo)",
			"radix-colors": "MIT License (Radix Colors)",
		},
		CheckForUpdates:       func() {},
		AutomaticUpdateChecks: func() bool { return autoChecks },
		SetAutomaticUpdate:    func(on bool) { autoChecks = on },
		ConfigureUpdater:      func(coreapp.Preferences) {},
	}
	for _, fn := range extra {
		fn(&deps)
	}
	v := New(deps)
	if err := v.ApplyLoadedPreferences(); err != nil {
		t.Fatalf("ApplyLoadedPreferences: %v", err)
	}
	t.Cleanup(func() {
		v.Close()
		_ = core.Close()
	})
	return v, core, shell
}

func TestSettingsSearchMatchesTranslatedRowsAndReportsEmptyResults(t *testing.T) {
	t.Cleanup(func() { i18n.SetLocaleFunc(nil) })
	for _, lang := range []string{"zh-Hans", "en"} {
		i18n.SetLocaleFunc(func() string { return lang })
		v := New(Deps{})
		t.Cleanup(v.Close)
		tt := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			v.Render(c)
		}, 940, 588)
		tt.SetScale(1.25)
		for query, key := range map[string]string{"Font size": "messageFontSize", "字号": "messageFontSize", "Bar cursor": "messageStyle"} {
			v.SetQuery(query)
			tt.Frame()
			tt.Advance(time.Second)
			if r, ok := tt.Find(locales.Catalog.Format(lang, key, nil)); !ok || r.H <= 0 || tt.HasText(locales.T("messageNoMatchingSettings")) {
				t.Errorf("%s: %q did not show %s, rect=%v", lang, query, key, r)
			}
		}
		v.SetQuery("Font size Line height")
		tt.Frame()
		tt.Advance(time.Second)
		if !v.CategoryHasMatch(CategoryTerminal) || !tt.HasText(locales.T("messageNoMatchingSettings")) {
			t.Errorf("%s: a match spanning separate fields did not report empty results", lang)
		}
	}
}

func TestSettingsSearchFindsNoticesByName(t *testing.T) {
	v := New(Deps{})
	v.SetQuery("Radix Colors")
	if !v.CategoryHasMatch(CategoryAbout) {
		t.Fatal("About settings should be searched for the Radix Colors notice")
	}

	v.SetQuery("migration")
	if !v.CategoryHasMatch(CategoryGeneral) {
		t.Fatal("General settings should match migration keyword")
	}

	v.SetQuery("unlock")
	if !v.CategoryHasMatch(CategoryKeys) {
		t.Fatal("Keys settings should match unlock keyword")
	}
}

func TestPreferencesRetryAfterWriteFailure(t *testing.T) {
	dir := t.TempDir()
	v, core, shell := bootedSettingsView(t, dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, coreapp.DatabaseFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TRIGGER fail_preferences BEFORE INSERT ON settings WHEN new.key='preferences' BEGIN SELECT RAISE(ABORT, 'save failed'); END"); err != nil {
		t.Fatal(err)
	}
	v.prefsSave.dirty = true
	tt := ui.NewTester(func(c *ui.Context) {
		shell.uiMu.Lock()
		defer shell.uiMu.Unlock()
		v.Tick(c)
	}, 100, 100)
	tt.Advance(301 * time.Millisecond)
	v.Wait()
	if !v.prefsSave.dirty || v.prefsSave.saving {
		t.Fatalf("failed preferences write lost the pending update: %+v", v.prefsSave)
	}
	if _, err := db.Exec("DROP TRIGGER fail_preferences"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(301 * time.Millisecond)
	v.Wait()
	var saved []byte
	found, err := core.Store().ReadSetting(t.Context(), "preferences", &saved)
	if err != nil || !found || v.prefsSave.dirty || v.prefsSave.saving {
		t.Fatalf("preferences retry did not commit: found=%v, pending=%+v, err=%v", found, v.prefsSave, err)
	}
}

func TestAccentPreferencesDistinguishPresetsFromCustomColor(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() {
		theme.Set(previous)
	})
	v := New(Deps{})
	for _, option := range appAccentOptions {
		t.Run(string(option.preset), func(t *testing.T) {
			for _, value := range []string{option.legacy, strings.ToUpper(option.legacy)} {
				v.prefs.Accent = value
				for _, dark := range []bool{false, true} {
					v.ApplyColorPreferences(dark, SystemThemePreferences{})
					want := theme.WithAccentPreset(theme.ForAppearance(dark), option.preset)
					if got := theme.Current(); got.Color.Accent != want.Color.Accent || v.AccentName() != option.label() {
						t.Fatalf("%q dark=%t did not select %s", value, dark, option.preset)
					}
				}
			}
		})
	}
	for _, option := range []struct {
		name, value string
		system, ink color.NRGBA
	}{
		{"legacy swatch from system", systemAccent, theme.Hex("#ff3b30"), theme.Hex("#ff3b30")},
		{"system has no accent", systemAccent, color.NRGBA{}, theme.RadixLight.Blue[8]},
		{"fully transparent custom", "#ff3b3000", color.NRGBA{}, theme.RadixLight.Blue[8]},
		{"custom with alpha", "#ff3b3066", color.NRGBA{}, theme.Hex("#ff3b3066")},
		{"opaque eight-digit custom", "#ff3b30ff", color.NRGBA{}, theme.Hex("#ff3b30")},
	} {
		t.Run(option.name, func(t *testing.T) {
			v.prefs.Accent = option.value
			v.ApplyColorPreferences(false, SystemThemePreferences{Accent: option.system})
			if got := theme.Current().Color.Accent.Default; got != option.ink {
				t.Errorf("%q resolved to %v, want %v", option.value, got, option.ink)
			}
			if v.prefs.Accent != option.value {
				t.Errorf("resolving %q rewrote it to %q", option.value, v.prefs.Accent)
			}
		})
	}
	if _, _, err := ResolveAccentPreference("radix:unknown", color.NRGBA{}); err == nil {
		t.Fatal("unknown preset unexpectedly accepted")
	}
}

func TestSystemContrastFollowsPreferencesAndPreservesAccent(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() {
		theme.Set(previous)
	})
	v := New(Deps{})
	prefs := SystemThemePreferences{Accent: theme.Hex("#30c45a")}
	draw := func() []byte {
		return ui.Render(func(c *ui.Context) {
			uikit.Install(c)
			uikit.Card(c).Fill().Children(func() {
				uikit.SettingsGroupBody(c).Fill().Children(func() {
					uikit.ShortcutField(c, uikit.ShortcutFieldProps{Text: "Unassigned", Label: "Binding"})
					uikit.SettingsDivider(c)
				})
			})
		}, 240, 70, 2).Pix
	}
	for _, darkMode := range []bool{false, true} {
		for _, accent := range []string{"system", "#8e5cf7ff"} {
			v.prefs.Accent = accent
			prefs.HighContrast = false
			v.ApplyColorPreferences(darkMode, prefs)
			normal := theme.Current()
			before := draw()
			prefs.HighContrast = true
			v.ApplyColorPreferences(darkMode, prefs)
			high := theme.Current()
			wantAccent := prefs.Accent
			if accent != "system" {
				wantAccent = theme.Hex(accent)
			}
			if high.Color.Accent.Default != wantAccent || high.IsDark != darkMode {
				t.Fatalf("accent %s, dark %t: preference change replaced the selected appearance", accent, darkMode)
			}
			group := theme.Composite(high.Color.Surface.SettingsGroup, high.Color.Surface.Card)
			if high.Color.Border.Field == normal.Color.Border.Field || theme.Contrast(high.Color.Border.Field, group) < 4.5 ||
				theme.Contrast(high.Color.Text.Placeholder, group) < 7 || high.Color.Status.Scrollbar.A <= normal.Color.Status.Scrollbar.A ||
				high.Shadow.InputFocus[0].Spread <= normal.Shadow.InputFocus[0].Spread || bytes.Equal(before, draw()) {
				t.Fatalf("accent %s, dark %t: high contrast did not strengthen controls", accent, darkMode)
			}
			lightSurface, darkSurface := v.Surfaces().Schemes()
			for _, surface := range []*theme.Theme{lightSurface, darkSurface} {
				if surface.Color.Accent.Default != wantAccent || surface.Color.Status.Scrollbar.A != high.Color.Status.Scrollbar.A {
					t.Fatal("terminal chrome did not follow the accent and contrast preferences")
				}
			}
			prefs.HighContrast = false
			v.ApplyColorPreferences(darkMode, prefs)
			if !bytes.Equal(before, draw()) {
				t.Fatalf("accent %s, dark %t: turning increase contrast off did not restore the original colors", accent, darkMode)
			}
		}
	}
}

func TestNotificationSurfacePreferences(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() {
		theme.Set(previous)
	})
	v := New(Deps{})
	for _, isDark := range []bool{false, true} {
		for _, systemReduced := range []bool{false, true} {
			for _, translucent := range []bool{true, false} {
				v.prefs.Translucency = translucent
				v.ApplyColorPreferences(isDark, SystemThemePreferences{ReduceTransparency: systemReduced})
				s := theme.Current()
				if wantOpaque := systemReduced || !translucent; (s.Color.Tooltip.Bg.A == 255) != wantOpaque ||
					uikit.UITheme(s).Inverse != uikit.Color(s.Color.Tooltip.Bg) {
					t.Errorf("dark=%t reduced=%t translucent=%t: notification and tooltip surfaces disagree with preference", isDark, systemReduced, translucent)
				}
				// White is the lightest backdrop that can show through these dark overlays.
				background := theme.Composite(s.Color.Tooltip.Bg, theme.Hex("#ffffff"))
				if theme.Contrast(s.Color.Toast.Action, background) < 4.5 ||
					theme.Contrast(s.Color.Keycap.InkText, theme.Composite(s.Color.Keycap.InkBg, background)) < 4.5 {
					t.Errorf("%s: notification action or shortcut is faint over white", s.Name)
				}
			}
		}
	}
}

func TestTerminalPreviewOutputPreservesWrappedLayout(t *testing.T) {
	prefs := termtheme.DefaultPrefs()
	scheme := termtheme.Current()
	style := vt.TextStyle{Background: uikit.Color(scheme.Background), BoldIsBright: prefs.BoldIsBright}
	spans := vt.Spans(TerminalPreviewOutput(), scheme, style, 0, 0)
	for _, width := range []int{85, 155, 480} {
		for _, scale := range []float32{1, 1.25, 2} {
			render := func(view func(*ui.Context)) []byte {
				return ui.Render(func(c *ui.Context) {
					ui.Column(c).FillWidth().Background(uikit.Color(scheme.Background)).
						Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).Children(func() { view(c) })
				}, width, 480, scale).Pix
			}
			want := render(func(c *ui.Context) {
				var line []ui.Span
				for _, span := range spans {
					text, end := strings.CutSuffix(span.Text, "\n")
					span.Text = text
					line = append(line, span)
					if end {
						ui.RichText(c, line...).FixedLineHeight(prefs.LineHeight).FillWidth()
						line = nil
					}
				}
				ui.RichText(c, line...).FixedLineHeight(prefs.LineHeight).FillWidth()
			})
			got := render(func(c *ui.Context) {
				ui.RichText(c, spans...).FixedLineHeight(prefs.LineHeight).FillWidth()
			})
			if !bytes.Equal(got, want) {
				t.Fatalf("terminal preview changed at width %d, scale %.2f", width, scale)
			}
		}
	}
}

func TestSettingsDraftCommittedIsolation(t *testing.T) {
	v, _, _ := bootedSettingsView(t, t.TempDir())

	// Invalid UpdateMirror draft must not corrupt committed prefs or block saving.
	if err := v.CommitUpdateMirrorDraft("https://mirror.example/"); err != nil {
		t.Fatalf("valid mirror rejected: %v", err)
	}
	if v.Preferences().UpdateMirror != "https://mirror.example" {
		t.Fatalf("committed UpdateMirror = %q, want normalized URL", v.Preferences().UpdateMirror)
	}
	v.updateMirrorDraft = "http://localhost:8080"
	v.updateMirrorLoaded = true
	if err := v.CommitUpdateMirrorDraft(v.updateMirrorDraft); err == nil {
		t.Fatal("invalid UpdateMirror draft unexpectedly committed")
	}
	if v.Preferences().UpdateMirror != "https://mirror.example" {
		t.Fatalf("invalid draft mutated committed UpdateMirror to %q", v.Preferences().UpdateMirror)
	}
	if err := v.SyncPreferences(); err != nil {
		t.Fatalf("SyncPreferences blocked by invalid mirror draft: %v", err)
	}

	// Invalid terminal mutations via ChangeTerminalSettings must roll back completely.
	beforeTerm := v.TerminalSettings()
	v.prefs.LineHeightEdited = false
	for _, mutate := range []struct {
		name string
		fn   func(*TerminalDraft)
	}{
		{"empty font", func(d *TerminalDraft) { d.Prefs.FontFamily = []string{""} }},
		{"font size out of range", func(d *TerminalDraft) { d.Prefs.FontSize = 99 }},
		{"line height out of range", func(d *TerminalDraft) { d.Prefs.LineHeight = 2; d.LineHeightEdited = true }},
		{"missing fixed theme", func(d *TerminalDraft) { d.Mode = termtheme.Fixed("NonExistentScheme") }},
		{"missing follow light", func(d *TerminalDraft) { d.FollowLight = "NonExistentScheme" }},
		{"invalid cursor shape", func(d *TerminalDraft) { d.Prefs.CursorShape = termtheme.CursorShape(99) }},
	} {
		t.Run(mutate.name, func(t *testing.T) {
			if err := v.ChangeTerminalSettings(mutate.fn); err == nil {
				t.Fatalf("%s: expected validation error", mutate.name)
			}
			if v.LastTerminalError() == nil {
				t.Fatalf("%s: LastTerminalError was nil", mutate.name)
			}
			after := v.TerminalSettings()
			if after.Mode != beforeTerm.Mode || after.FollowLight != beforeTerm.FollowLight ||
				after.Prefs.FontSize != beforeTerm.Prefs.FontSize || after.Prefs.LineHeight != beforeTerm.Prefs.LineHeight ||
				after.Prefs.Background != beforeTerm.Prefs.Background || v.Preferences().LineHeightEdited {
				t.Fatalf("%s: failed mutation leaked into live terminal/prefs state", mutate.name)
			}
			if err := v.SyncPreferences(); err != nil {
				t.Fatalf("%s: SyncPreferences failed after rejected change: %v", mutate.name, err)
			}
		})
	}

	// Invalid shortcut bindings must be rejected without making prefs un-savable.
	if v.StoreShortcut("session.new", "NotAValid+Shortcut") {
		t.Fatal("invalid shortcut unexpectedly stored")
	}
	if _, exists := v.Preferences().Keymap["session.new"]; exists {
		t.Fatalf("invalid shortcut stored in Keymap: %q", v.Preferences().Keymap["session.new"])
	}
	if err := v.SyncPreferences(); err != nil {
		t.Fatalf("SyncPreferences failed after invalid shortcut attempt: %v", err)
	}
}

func TestTerminalSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	v, core, _ := bootedSettingsView(t, dir)
	if err := v.ChangeTerminalSettings(func(d *TerminalDraft) {
		d.Mode = termtheme.Fixed("Dracula")
		d.FollowLight = "Nord"
		d.FollowDark = "Dracula"
		d.Prefs.Background = termtheme.BackgroundCard
		d.Prefs.FontSize = 14
		d.Prefs.LineHeight = 22
		d.Prefs.CursorShape = termtheme.CursorBar
		d.Prefs.CursorBlink = false
		d.Prefs.BoldIsBright = true
	}); err != nil {
		t.Fatalf("ChangeTerminalSettings: %v", err)
	}
	if err := v.FlushPreferences(t.Context()); err != nil {
		t.Fatalf("FlushPreferences: %v", err)
	}
	var data []byte
	if _, err := core.Store().ReadSetting(t.Context(), "preferences", &data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"termMode":"fixed:Dracula"`)) || !bytes.Contains(data, []byte(`"termBackground":"card"`)) {
		t.Fatalf("settings do not use string encodings: %s", data)
	}
	before := v.TerminalSettings()
	v.Close()
	if err := core.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, _, _ := bootedSettingsView(t, dir)
	after := restarted.TerminalSettings()
	if before.Mode != after.Mode || before.FollowLight != after.FollowLight ||
		before.FollowDark != after.FollowDark || !reflect.DeepEqual(before.Prefs, after.Prefs) {
		t.Fatalf("settings did not survive restart: got %#v, want %#v", after, before)
	}
}

func TestImportAndDeleteTerminalTheme(t *testing.T) {
	directory := t.TempDir()
	sourcePath := filepath.Join(directory, "source", "Unnamed Settings Theme")
	if err := os.MkdirAll(filepath.Dir(sourcePath), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte("# source: test fixture\nbackground = #123456\nforeground = #abcdef\n")
	if err := os.WriteFile(sourcePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = termtheme.Unregister("Unnamed Settings Theme") })

	configDir := filepath.Join(directory, "config")
	inUseBySession := false
	v, core, _ := bootedSettingsView(t, configDir, func(d *Deps) {
		d.CheckThemeInUse = func(name string) string {
			if inUseBySession && name == "Unnamed Settings Theme" {
				return "used by open session"
			}
			return ""
		}
	})
	if err := v.ImportTerminalThemeFile(t.Context(), sourcePath); err != nil {
		t.Fatalf("ImportTerminalThemeFile: %v", err)
	}
	if err := v.FlushPreferences(t.Context()); err != nil {
		t.Fatal(err)
	}
	themes, err := core.Store().Themes(t.Context())
	if err != nil || len(themes) == 0 || !bytes.Equal(themes[0].Source, data) {
		t.Fatalf("stored themes mismatch: err=%v themes=%d", err, len(themes))
	}
	if v.TerminalSettings().Mode != termtheme.Fixed("Unnamed Settings Theme") {
		t.Fatalf("mode = %v, want fixed Unnamed Settings Theme", v.TerminalSettings().Mode)
	}
	// Cannot delete while active as global fixed theme.
	if err := v.DeleteImportedTheme("Unnamed Settings Theme"); err == nil {
		t.Fatal("expected delete failure while theme is active")
	}
	// Switch back to FollowApp so catalog ref is clear, then verify shell CheckThemeInUse guard.
	if err := v.ChangeTerminalSettings(func(d *TerminalDraft) { d.Mode = termtheme.FollowAppTheme() }); err != nil {
		t.Fatal(err)
	}
	inUseBySession = true
	if reason := v.ImportedThemeUse("Unnamed Settings Theme"); reason != "used by open session" {
		t.Fatalf("ImportedThemeUse = %q, want shell reason", reason)
	}
	if err := v.DeleteImportedTheme("Unnamed Settings Theme"); err == nil {
		t.Fatal("expected delete failure while shell session uses theme")
	}
	inUseBySession = false
	if err := v.DeleteImportedTheme("Unnamed Settings Theme"); err != nil {
		t.Fatalf("DeleteImportedTheme: %v", err)
	}
	v.Wait()
	if _, exists := v.TerminalSettings().Imported["Unnamed Settings Theme"]; exists {
		t.Fatal("deleted theme still present in Imported map")
	}
}

func TestImportTerminalThemeRejectsInvalidAndConflictingFiles(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "Conflict Theme")
	data := []byte("background = #123456\nforeground = #abcdef\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = termtheme.Unregister("Conflict Theme") })

	v, core, _ := bootedSettingsView(t, filepath.Join(directory, "config"))
	if err := v.ImportTerminalThemeFile(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("background = #654321\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.ImportTerminalThemeFile(t.Context(), path); err == nil || err.Error() != fmt.Sprintf(
		locales.T("messageAColorSchemeFileNamedAlreadyExistsRenameItBeforeImporting"),
		"Conflict Theme",
	) {
		t.Fatalf("expected filename conflict, got %v", err)
	}
	themes, err := core.Store().Themes(t.Context())
	if err != nil || len(themes) == 0 || !bytes.Equal(themes[0].Source, data) {
		t.Fatal("conflicting import overwrote the existing theme")
	}
	if err := os.WriteFile(path, []byte("# broken fixture\nbackground = invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.ImportTerminalThemeFile(t.Context(), path); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("expected error with line number, got %v", err)
	}
}

func TestImportTerminalThemeRejectsDuplicateSchemeName(t *testing.T) {
	directory := t.TempDir()
	t.Cleanup(func() { _ = termtheme.Unregister("Duplicate Settings Theme") })
	v, _, _ := bootedSettingsView(t, filepath.Join(directory, "config"))
	for index, filename := range []string{"first", "second"} {
		path := filepath.Join(directory, filename)
		if err := os.WriteFile(path, []byte("# name: Duplicate Settings Theme\nbackground = #123456\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := v.ImportTerminalThemeFile(t.Context(), path)
		if index == 0 && err != nil {
			t.Fatal(err)
		}
		if index == 1 && (err == nil || err.Error() != fmt.Sprintf(
			locales.T("messageColorSchemeNameIsAlreadyUsedByFile"),
			"Duplicate Settings Theme",
			"first",
		)) {
			t.Fatalf("expected scheme name conflict, got %v", err)
		}
	}
}

func TestShortcutCaptureConflictReplaceAndRollback(t *testing.T) {
	v, _, _ := bootedSettingsView(t, t.TempDir())

	sessionNewDefault := coreapp.DefaultShortcutBinding("session.new")
	modeTerminalDefault := coreapp.DefaultShortcutBinding("mode.terminal")

	v.StartShortcutRecording("mode.terminal")
	if got := v.ActiveModal(); got != "shortcut-capture" {
		t.Fatalf("ActiveModal() = %q, want shortcut-capture", got)
	}
	// Assigning an already-used binding (session.new's default) triggers conflict without mutating Keymap.
	if v.StoreShortcut("mode.terminal", sessionNewDefault) {
		t.Fatal("conflicting binding unexpectedly committed")
	}
	if v.ConflictShortcutAction() != "session.new" || v.PendingShortcutBinding() != sessionNewDefault {
		t.Fatalf("conflict state = (%q, %q), want (session.new, %s)", v.ConflictShortcutAction(), v.PendingShortcutBinding(), sessionNewDefault)
	}
	if v.ShortcutBinding("mode.terminal") != modeTerminalDefault {
		t.Fatalf("conflict mutated committed binding to %q", v.ShortcutBinding("mode.terminal"))
	}

	// Cancel rolls back cleanly without changing committed bindings.
	v.CancelShortcutRecording()
	if v.ActiveModal() != "" || v.ConflictShortcutAction() != "" || v.ShortcutBinding("mode.terminal") != modeTerminalDefault {
		t.Fatal("CancelShortcutRecording did not cleanly roll back capture state")
	}

	// Re-trigger conflict and replace atomically.
	v.StartShortcutRecording("mode.terminal")
	_ = v.StoreShortcut("mode.terminal", sessionNewDefault)
	if !v.ReplaceConflictShortcut() {
		t.Fatal("ReplaceConflictShortcut failed")
	}
	if v.ShortcutBinding("mode.terminal") != sessionNewDefault || v.ShortcutBinding("session.new") != "" {
		t.Fatalf("after replace: mode.terminal=%q session.new=%q", v.ShortcutBinding("mode.terminal"), v.ShortcutBinding("session.new"))
	}

	// Reset restores defaults.
	if !v.ResetShortcuts() {
		t.Fatal("ResetShortcuts failed")
	}
	if v.ShortcutBinding("mode.terminal") != modeTerminalDefault || v.ShortcutBinding("session.new") != sessionNewDefault {
		t.Fatal("ResetShortcuts did not restore default bindings")
	}
}

func TestCredentialsGenerateRenameRefCountDeleteAndClearPasswords(t *testing.T) {
	extraRef := 0
	var extraRefs []string
	var cleared []string
	v, core, _ := bootedSettingsView(t, t.TempDir(), func(d *Deps) {
		d.ExtraKeyUseRefs = func(string) []string { return extraRefs }
		d.ExtraKeyUseCount = func(string) int { return extraRef }
		d.OnPasswordsCleared = func(ids []string) { cleared = append(cleared, ids...) }
	})

	// Generate an Ed25519 key via the draft workflow.
	v.BeginKeyGeneration()
	if got := v.ActiveModal(); got != "credential-dialog" {
		t.Fatalf("ActiveModal() = %q, want credential-dialog", got)
	}
	v.credentials.draft.name = "prod-deploy"
	v.submitCredentialDraft()
	v.Wait()

	snap := core.Catalog().Snapshot()
	if len(snap.Keys) != 1 || snap.Keys[0].Name != "prod-deploy" {
		t.Fatalf("expected 1 generated key named prod-deploy, got %+v", snap.Keys)
	}
	keyID := snap.Keys[0].ID

	// Rename the key.
	v.credentials.draft = &credentialDraft{kind: "rename", keyID: keyID, name: "prod-renamed"}
	v.renameManagedKey(v.credentials.draft)
	v.Wait()
	renamed, ok := core.Catalog().KeyByID(keyID)
	if !ok || renamed.Name != "prod-renamed" {
		t.Fatalf("key rename did not commit: %+v", renamed)
	}

	// Add a host referencing the key + saved password and verify delete is blocked by KeyUseCount.
	group, err := core.Catalog().UpsertGroup(coreapp.ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{
		Name: "app-01", Host: "10.0.0.10", Port: 22, User: "ops",
		Config: profile.Config{ID: "host-1", Auth: "key", KeyID: keyID, PasswordSaved: true},
	}
	if _, err := core.Catalog().UpsertHost(coreapp.HostRecord{ID: ep.ID, Endpoint: ep}, group.ID); err != nil {
		t.Fatal(err)
	}
	if got := v.KeyUseCount(keyID); got != 1 {
		t.Fatalf("KeyUseCount = %d, want 1", got)
	}
	// Duplicate profile ID reported by open/closed view tabs must deduplicate against catalog.
	extraRefs = []string{"host-1", "host-1"}
	if got := v.KeyUseCount(keyID); got != 1 {
		t.Fatalf("KeyUseCount with duplicate ExtraKeyUseRefs = %d, want 1", got)
	}
	extraRefs = nil
	v.credentials.draft = &credentialDraft{kind: "delete", keyID: keyID, name: renamed.Name}
	v.deleteManagedKey(v.credentials.draft)
	v.Wait()
	if v.credentials.draft.errorText.Empty() {
		t.Fatal("deleting referenced key did not set errorText")
	}

	// Clear saved passwords and check callback.
	v.credentials.draft = &credentialDraft{kind: "clear-passwords"}
	v.clearCredentialPasswords()
	v.Wait()
	if len(cleared) != 1 || cleared[0] != "host-1" {
		t.Fatalf("OnPasswordsCleared = %v, want [host-1]", cleared)
	}

	// Remove host ref, check ExtraKeyUseCount still blocks, then clear and delete key.
	if _, err := core.Catalog().DeleteHost("host-1"); err != nil {
		t.Fatal(err)
	}
	extraRef = 1
	if got := v.KeyUseCount(keyID); got != 1 {
		t.Fatalf("KeyUseCount with extraRef = %d, want 1", got)
	}
	extraRef = 0
	v.credentials.draft = &credentialDraft{kind: "delete", keyID: keyID, name: renamed.Name}
	v.deleteManagedKey(v.credentials.draft)
	v.Wait()
	if len(core.Catalog().Snapshot().Keys) != 0 {
		t.Fatalf("key was not deleted: %+v", core.Catalog().Snapshot().Keys)
	}
}

func TestCredentialsImportEncryptedKeyPromptsPassphrase(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test@burrow", []byte("secret-pass"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	dialogs := &stubDialogs{openPath: keyPath}
	v, core, _ := bootedSettingsView(t, t.TempDir(), func(d *Deps) {
		d.Dialogs = dialogs
	})

	v.choosePrivateKey()
	v.Wait()
	if v.credentials.draft == nil || v.credentials.draft.kind != "import" {
		t.Fatalf("expected passphrase import draft, got %+v", v.credentials.draft)
	}
	v.credentials.draft.passphrase = "secret-pass"
	v.submitCredentialDraft()
	v.Wait()
	if len(core.Catalog().Snapshot().Keys) != 1 {
		t.Fatalf("expected imported key in catalog, got %+v", core.Catalog().Snapshot().Keys)
	}
}

func TestVaultProtectionEnableChangeDisableAndUnlock(t *testing.T) {
	v, core, _ := bootedSettingsView(t, t.TempDir())
	unlockedCalls := 0
	defer core.SubscribeDirty(func(topic coreapp.Topic) {
		if topic.Has(coreapp.TopicLifecycle) && core.BusinessReady() {
			unlockedCalls++
		}
	})()

	// Enable password protection: verify validation rejects mismatch first.
	v.OpenProtectionDialog(coreapp.ProtectionEnable)
	if got := v.ActiveModal(); got != "security-dialog" {
		t.Fatalf("ActiveModal() = %q, want security-dialog", got)
	}
	v.security.dialog.password = "strong-pass-123"
	v.security.dialog.confirm = "different-pass"
	if v.security.dialog.validate() {
		t.Fatal("mismatched confirmation unexpectedly passed validation")
	}

	// Valid enable commits cleanly.
	v.security.dialog.confirm = "strong-pass-123"
	v.changeApplicationProtection(v.security.dialog)
	v.Wait()
	if !core.Catalog().VaultStatus().RequirePassword {
		t.Fatal("vault RequirePassword should be true after enabling")
	}

	// Wrong current password returns coreapp.ErrUnlock on current field.
	v.security.dialog = &protectionDraft{
		kind:     coreapp.ProtectionChange,
		current:  "wrong-password",
		password: "new-strong-pass-456",
		confirm:  "new-strong-pass-456",
	}
	v.changeApplicationProtection(v.security.dialog)
	v.Wait()
	if v.security.dialog.verificationError.Empty() {
		t.Fatal("expected verificationError for wrong current password")
	}

	// Lock vault and unlock via OpenUnlock + SubmitUnlock.
	v.security.dialog = nil
	if err := core.LockVault(t.Context()); err != nil {
		t.Fatal(err)
	}
	v.OpenUnlock()
	if got := v.ActiveModal(); got != "unlock-modal" {
		t.Fatalf("ActiveModal() = %q, want unlock-modal", got)
	}
	unlockedCalls = 0
	v.security.password = "strong-pass-123"
	v.SubmitUnlock()
	v.Wait()
	if !core.Catalog().VaultStatus().Unlocked || unlockedCalls != 1 {
		t.Fatalf("unlock failed: unlocked=%v calls=%d err=%q", core.Catalog().VaultStatus().Unlocked, unlockedCalls, v.security.errorText.String())
	}

	// Disable password protection.
	v.security.unlockModalOpen = false
	v.security.dialog = &protectionDraft{
		kind:    coreapp.ProtectionDisable,
		current: "strong-pass-123",
	}
	v.changeApplicationProtection(v.security.dialog)
	v.Wait()
	if core.Catalog().VaultStatus().RequirePassword {
		t.Fatal("vault RequirePassword should be false after disabling")
	}
}

func TestMigrationValidationAndStagingLifecycle(t *testing.T) {
	dir := t.TempDir()
	v, core, shell := bootedSettingsView(t, dir)

	v.OpenMigrationExport()
	if got := v.ActiveModal(); got != "migration-dialog" {
		t.Fatalf("ActiveModal() = %q, want migration-dialog", got)
	}
	// Short password rejected cleanly.
	v.migrationDraft.secret = "short"
	v.migrationDraft.repeat = "short"
	v.submitMigration(v.migrationDraft)
	if v.migrationDraft.err.Empty() {
		t.Fatal("short migration password was accepted")
	}

	// Stage replacement sets core phase to PhaseMigrating and requests quit.
	stageDir := filepath.Join(dir, ".migration-staging-fixture")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	v.migrationDraft = &migrationDraft{step: migrationReplace, stage: stageDir}
	v.deps.UpdateSnapshot = func() desktophost.UpdateSnapshot {
		return desktophost.UpdateSnapshot{Phase: desktophost.UpdateReadyToRelaunch}
	}
	v.submitMigration(v.migrationDraft)
	v.Wait()
	if v.migrationDraft.err.Empty() || v.migrationDraft.stage != stageDir || core.MigrationStage() != "" || shell.quitRequests != 0 {
		t.Fatal("accepted a backup that would fail after the pending update")
	}
	v.deps.UpdateSnapshot = nil
	v.submitMigration(v.migrationDraft)
	v.Wait()
	if core.MigrationStage() != stageDir || core.Phase() != coreapp.PhaseMigrating {
		t.Fatalf("staged=%q phase=%s, want (%q, migrating)", core.MigrationStage(), core.Phase(), stageDir)
	}
	if shell.quitRequests != 1 || v.migrationDraft.stage != "" {
		t.Fatalf("draft still owns staging or did not request quit: quitRequests=%d", shell.quitRequests)
	}

	if err := core.CancelMigration(); err != nil {
		t.Fatal(err)
	}
	if core.MigrationStage() != "" || core.Phase() != coreapp.PhaseReady {
		t.Fatalf("after discard: staged=%q phase=%s", core.MigrationStage(), core.Phase())
	}

	// Migration error formatting covers every sentinel.
	for _, err := range []error{
		&coreapp.MigrationVersionMismatch{Current: "1.0.0", Exported: "2.0.0", Upgrade: true},
		&coreapp.MigrationVersionMismatch{Current: "2.0.0", Exported: "0.1.0", Upgrade: false},
		coreapp.ErrMigrationVersion,
		coreapp.ErrMigrationInvalid,
		coreapp.ErrMigrationDecrypt,
		coreapp.ErrUnlock,
		errors.New("generic"),
	} {
		if MigrationErrorText(err).Empty() {
			t.Fatalf("MigrationErrorText(%v) returned empty text", err)
		}
	}
}

func TestModalSourceCoversAllModalsAndClearTransientState(t *testing.T) {
	v := New(Deps{})
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("clean View reported ActiveModal() = %q", got)
	}

	cases := []struct {
		want  string
		open  func(*View)
		close func(*View)
	}{
		{"unlock-modal", func(v *View) { v.OpenUnlock() }, func(v *View) { v.CloseUnlock() }},
		{"security-dialog", func(v *View) { v.OpenProtectionDialog(coreapp.ProtectionEnable) }, func(v *View) { v.security.dialog = nil }},
		{"migration-dialog", func(v *View) { v.OpenMigrationExport() }, func(v *View) { v.migrationDraft = nil }},
		{"credential-dialog", func(v *View) { v.OpenClearPasswordsDialog() }, func(v *View) { v.credentials.draft = nil }},
		{"licenses-modal", func(v *View) { v.OpenLicense(0) }, func(v *View) { v.CloseLicense() }},
		{"shortcut-capture", func(v *View) { v.StartShortcutRecording("session.new") }, func(v *View) { v.CancelShortcutRecording() }},
	}

	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			tc.open(v)
			if got := v.ActiveModal(); got != tc.want {
				t.Fatalf("ActiveModal() = %q, want %q", got, tc.want)
			}
			tc.close(v)
			if got := v.ActiveModal(); got != "" {
				t.Fatalf("after close: ActiveModal() = %q, want empty", got)
			}
		})
	}

	// ClearTransientState clears every non-busy transient modal/search/notice.
	v.SetQuery("font")
	v.OpenLicense(0)
	v.StartShortcutRecording("session.new")
	v.OpenProtectionDialog(coreapp.ProtectionEnable)
	v.OpenMigrationExport()
	v.OpenClearPasswordsDialog()
	v.OpenUnlock()
	v.ClearTransientState()
	if v.ActiveModal() != "" || v.Query() != "" {
		t.Fatalf("ClearTransientState leaked state: modal=%q query=%q", v.ActiveModal(), v.Query())
	}
}

func TestRenderAllCategoriesAndModalsSmoke(t *testing.T) {
	v, _, _ := bootedSettingsView(t, t.TempDir())

	renderFrame := func(fn func(*ui.Context)) {
		_ = ui.Render(func(c *ui.Context) {
			uikit.Install(c)
			fn(c)
		}, 1024, 720, 1)
	}

	for cat := Category(0); cat < categoryCount; cat++ {
		v.SetCategory(cat)
		renderFrame(func(c *ui.Context) {
			v.Render(c)
			v.RenderModals(c)
		})
	}

	// Search results & empty search results.
	v.SetQuery("font")
	renderFrame(v.Render)
	v.SetQuery("zzzz-no-setting-matches-this")
	renderFrame(v.Render)
	v.SetQuery("")

	// Render every modal without panic.
	v.OpenClearPasswordsDialog()
	renderFrame(v.RenderModals)
	v.ClearTransientState()

	v.OpenProtectionDialog(coreapp.ProtectionEnable)
	renderFrame(v.RenderModals)
	v.ClearTransientState()

	v.OpenMigrationExport()
	renderFrame(v.RenderModals)
	v.ClearTransientState()

	v.OpenLicense(0)
	renderFrame(v.RenderModals)
	v.ClearTransientState()

	v.OpenUnlock()
	renderFrame(v.RenderModals)
	renderFrame(v.RenderUnlockScreen)
	v.ClearTransientState()
}

func TestAboutSettingsRendersUpdateStates(t *testing.T) {
	var snap desktophost.UpdateSnapshot
	v, _, _ := bootedSettingsView(t, t.TempDir(), func(d *Deps) {
		d.UpdateSnapshot = func() desktophost.UpdateSnapshot { return snap }
		d.OpenUpdateModal = func() {}
		d.RequestRelaunch = func() {}
	})
	v.SetCategory(CategoryAbout)

	phases := []desktophost.UpdateSnapshot{
		{Phase: desktophost.UpdateIdle},
		{Phase: desktophost.UpdateChecking},
		{Phase: desktophost.UpdateAvailable, Version: "0.2.0"},
		{Phase: desktophost.UpdateDownloading, Version: "0.2.0", Downloaded: 512 * 1024, Total: 2 * 1024 * 1024},
		{Phase: desktophost.UpdateDownloading, Version: "0.2.0"},
		{Phase: desktophost.UpdateInstalling, Version: "0.2.0"},
		{Phase: desktophost.UpdateReadyToRelaunch, Version: "0.2.0"},
		{Phase: desktophost.UpdateError, ErrorStage: desktophost.UpdateErrorCheck, Err: errors.New("offline")},
		{Phase: desktophost.UpdateError, ErrorStage: desktophost.UpdateErrorInstall, Version: "0.2.0", Err: errors.New("disk full")},
	}
	for _, tc := range phases {
		snap = tc
		_ = ui.Render(func(c *ui.Context) {
			uikit.Install(c)
			v.Render(c)
		}, 1024, 720, 1)
	}
}

func TestDefaultBurrowIconIsDownscaled(t *testing.T) {
	width, height := defaultBurrowIcon().Size()
	if width != aboutAppIconMaxSide || height != aboutAppIconMaxSide {
		t.Fatalf("defaultBurrowIcon().Size() = %dx%d, want %dx%d", width, height, aboutAppIconMaxSide, aboutAppIconMaxSide)
	}
}

func TestShortcutConflictRendersSingleInlineMessage(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	v, _, _ := bootedSettingsView(t, t.TempDir())
	v.SetCategory(CategoryShortcuts)

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 960, 960)
	tt.UseScreenReader()
	tt.Frame()

	defaults := DefaultShortcutActions()
	var modeTermLabel, sessionNewLabel string
	for _, action := range defaults {
		switch action.ID {
		case "mode.terminal":
			modeTermLabel = action.Label
		case "session.new":
			sessionNewLabel = action.Label
		}
	}
	// Focus the mode.terminal shortcut recorder first so shortcutRow keeps recording active.
	if err := tt.Click(modeTermLabel + " " + locales.T("messageKeyboardShortcuts")); err != nil {
		t.Fatalf("click shortcut recorder: %v", err)
	}
	if v.StoreShortcut("mode.terminal", coreapp.DefaultShortcutBinding("session.new")) {
		t.Fatal("expected session.new default shortcut conflict")
	}
	tt.Frame()
	tt.Advance(2 * theme.Current().Motion.Duration.Focus)

	want := fmt.Sprintf(locales.T("messageConflictsWith"), sessionNewLabel)
	statusCount := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleStatus && info.Name == want {
			statusCount++
		}
	}
	if statusCount != 1 {
		t.Fatalf("shortcut conflict status %q rendered %d times, want exactly 1 (no duplicate floating bubble)", want, statusCount)
	}
	annCount := 0
	for _, msg := range tt.Announcements() {
		if msg == want {
			annCount++
		}
	}
	if annCount > 1 {
		t.Fatalf("shortcut conflict announced %d times (%v), want at most 1", annCount, tt.Announcements())
	}
}

func TestSettingsNoticeIsolationAndCredentialToastRouting(t *testing.T) {
	v, core, shell := bootedSettingsView(t, t.TempDir())
	dialogs := &stubDialogs{openErr: errors.New("picker failed")}
	v.deps.Dialogs = dialogs

	// 1. Settings banner notice can be dismissed via its close button and clears on category switch.
	v.SetCategory(CategoryGeneral)
	v.SetNotice(locales.Raw("transient banner"))
	tt := ui.NewTester(func(c *ui.Context) {
		shell.uiMu.Lock()
		defer shell.uiMu.Unlock()
		uikit.Install(c)
		v.Render(c)
		v.RenderModals(c)
	}, 960, 720)
	tt.Frame()
	if !tt.HasText("transient banner") {
		t.Fatalf("expected settings banner text, got %v", tt.Texts())
	}
	if err := tt.Click(locales.T("commonClose")); err != nil {
		t.Fatalf("expected close button on settings banner: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	if !v.Notice().Empty() {
		t.Fatalf("closing banner did not clear Notice(): %q", v.Notice().String())
	}

	v.SetNotice(locales.Raw("cross-tab banner"))
	v.SetCategory(CategoryTerminal)
	if !v.Notice().Empty() {
		t.Fatalf("SetCategory did not clear Notice(): %q", v.Notice().String())
	}

	// 2. Non-modal credential dialog error routes to Danger Toast instead of bottom footnote.
	v.SetCategory(CategoryKeys)
	v.choosePrivateKey()
	shell.mu.Lock()
	toastCount := len(shell.toasts)
	var last desktophost.Toast
	if toastCount > 0 {
		last = shell.toasts[toastCount-1]
	}
	shell.mu.Unlock()
	if toastCount != 1 || last.Tone != uikit.ToneDanger {
		t.Fatalf("expected danger toast from choosePrivateKey error, got count=%d toast=%+v", toastCount, last)
	}

	// 3. Modal credential error stays inside draft.errorText without adding a duplicate toast.
	v.credentials.draft = &credentialDraft{kind: "unknown"}
	v.submitCredentialDraft()
	v.Wait()
	if v.credentials.draft == nil || v.credentials.draft.errorText.Empty() {
		t.Fatalf("expected modal credential error inside draft.errorText")
	}
	shell.mu.Lock()
	afterModalErrCount := len(shell.toasts)
	shell.mu.Unlock()
	if afterModalErrCount != toastCount {
		t.Fatalf("modal credential failure emitted duplicate toast: before=%d after=%d", toastCount, afterModalErrCount)
	}

	// 4. Extension disable confirmation modal stays mounted until async disable completes, then closes.
	if err := core.SetExtensionEnabled(t.Context(), "jumpserver", true); err != nil {
		t.Fatal(err)
	}
	var jmsInfo coreapp.ExtensionInfo
	for _, info := range core.Extensions() {
		if info.ID == "jumpserver" {
			jmsInfo = info
			break
		}
	}
	v.SetCategory(CategoryExtensions)
	v.extensions.confirm = &extensionConfirmation{info: jmsInfo}
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if err := tt.Click(locales.T("extensionDisableAction")); err != nil {
		t.Fatalf("click disable extension: %v (%v)", err, tt.Texts())
	}
	v.Wait()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if v.extensions.confirm != nil {
		t.Fatalf("expected extension confirm dialog to close after disable completed")
	}
}

func TestResolveTerminalFontFallback(t *testing.T) {
	winOpts := uikit.StringOptions([]string{"Courier New", "Consolas", "Cascadia Mono"})
	if got := resolveTerminalFont([]string{"JetBrains Mono", "Menlo", "monospace"}, winOpts); got != "Cascadia Mono" {
		t.Fatalf("windows fallback font = %q, want Cascadia Mono", got)
	}
	linuxOpts := uikit.StringOptions([]string{"Liberation Mono", "DejaVu Sans Mono"})
	if got := resolveTerminalFont([]string{"JetBrains Mono", "Menlo", "monospace"}, linuxOpts); got != "DejaVu Sans Mono" {
		t.Fatalf("linux fallback font = %q, want DejaVu Sans Mono", got)
	}
	macOpts := uikit.StringOptions([]string{"JetBrains Mono", "Menlo", "SF Mono"})
	if got := resolveTerminalFont([]string{"JetBrains Mono", "Menlo", "monospace"}, macOpts); got != "JetBrains Mono" {
		t.Fatalf("installed preferred font = %q, want JetBrains Mono", got)
	}
	if got := resolveTerminalFont([]string{"JetBrains Mono"}, nil); got != "JetBrains Mono" {
		t.Fatalf("empty options fallback = %q, want JetBrains Mono", got)
	}
}
