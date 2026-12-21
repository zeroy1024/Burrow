package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/extension"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

const (
	// DefaultFileSplitRatio matches theme.Light().Opacity.SplitDefaultRatio.
	DefaultFileSplitRatio float32 = 0.5
	// SystemAccent selects the OS accent color.
	SystemAccent = "system"
	// DefaultAccentHex is the default blue accent persisted by desktop builds.
	DefaultAccentHex = "#0a84ff"
	// MaxImportedThemeBytes caps imported Ghostty theme files at 1 MiB.
	MaxImportedThemeBytes = 1 << 20
	// CurrentExtensionsMigrationVersion marks completion of one-time legacy
	// plugin/config migration into EnabledExtensions.
	CurrentExtensionsMigrationVersion = 1
)

var legacyAccentHexes = [...]string{
	"#0a84ff",
	"#8e5cf7",
	"#ec4899",
	"#ff3b30",
	"#ff9500",
	"#f5b400",
	"#30c45a",
	"#8e8e93",
}

// Preferences holds persisted application settings (settings["preferences"]).
type Preferences struct {
	Version                    int               `json:"version"`
	Locale                     string            `json:"locale"`
	RestoreSessions            bool              `json:"restoreSessions"`
	LastTabClose               string            `json:"lastTabClose"`
	WindowClose                string            `json:"windowClose"`
	CmdQBackground             bool              `json:"cmdQBackground"`
	HideDockInBackground       bool              `json:"hideDockInBackground"`
	ShowTray                   bool              `json:"showTray"`
	ConfirmCloseActive         bool              `json:"confirmCloseActive"`
	UpdateChannel              string            `json:"updateChannel"`
	UpdateSystemProxy          bool              `json:"updateSystemProxy"`
	UpdateMirror               string            `json:"updateMirror"`
	AppTheme                   string            `json:"appTheme"`
	Accent                     string            `json:"accent"`
	ReduceMotion               string            `json:"reduceMotion"`
	Translucency               bool              `json:"translucency"`
	TermMode                   string            `json:"termMode"`
	TermFollowLight            string            `json:"termFollowLight"`
	TermFollowDark             string            `json:"termFollowDark"`
	TermBackground             string            `json:"termBackground"`
	Term                       termtheme.Prefs   `json:"term"`
	LineHeightEdited           bool              `json:"lineHeightEdited"`
	DefaultLocalDir            string            `json:"defaultLocalDir"`
	TransferParallel           int               `json:"transferParallel"`
	ConflictPolicy             string            `json:"conflictPolicy"`
	Keymap                     map[string]string `json:"keymap"`
	LastSettingsTab            string            `json:"lastSettingsTab"`
	ModalAdvancedOpen          map[string]bool   `json:"modalAdvancedOpen"`
	EnabledExtensions          map[string]bool   `json:"enabledExtensions,omitempty"`
	ExtensionsMigrationVersion int               `json:"extensionsMigrationVersion,omitempty"`
}

// BackgroundEnabled reports whether closing the window or Cmd+Q keeps the app
// running in the background.
func (p Preferences) BackgroundEnabled() bool {
	return p.WindowClose == "background" || (runtime.GOOS == "darwin" && p.CmdQBackground)
}

// Clone returns a deep copy of p.
func (p Preferences) Clone() Preferences {
	p.Term = cloneTermPrefs(p.Term)
	p.Keymap = maps.Clone(p.Keymap)
	if p.Keymap == nil {
		p.Keymap = map[string]string{}
	}
	p.ModalAdvancedOpen = maps.Clone(p.ModalAdvancedOpen)
	if p.ModalAdvancedOpen == nil {
		p.ModalAdvancedOpen = map[string]bool{}
	}
	p.EnabledExtensions = maps.Clone(p.EnabledExtensions)
	if p.EnabledExtensions == nil {
		p.EnabledExtensions = map[string]bool{}
	}
	return p
}

// FilePrefs holds persisted file browser UI preferences (settings["files"]).
type FilePrefs struct {
	HideDotfiles          bool              `json:"hideDotfiles,omitempty"`
	LocalPaneOpen         bool              `json:"localPaneOpen"`
	LocalRatio            float32           `json:"localRatio"`
	LocalPaths            map[string]string `json:"localPaths"`
	TransferDockCollapsed bool              `json:"transferDockCollapsed"`
	TransferFilter        int               `json:"transferFilter"`
	TransferDockHeight    float32           `json:"transferDockHeight,omitempty"`
}

// Clone returns a deep copy of f.
func (f FilePrefs) Clone() FilePrefs {
	f.LocalPaths = maps.Clone(f.LocalPaths)
	if f.LocalPaths == nil {
		f.LocalPaths = map[string]string{}
	}
	return f
}

// ImportedTheme represents one user-imported custom Ghostty terminal scheme.
type ImportedTheme struct {
	Name     string            `json:"name"`
	Filename string            `json:"filename"`
	Source   []byte            `json:"source,omitempty"`
	Scheme   *termtheme.Scheme `json:"-"`
}

// Clone returns a deep copy of t.
func (t ImportedTheme) Clone() ImportedTheme {
	t.Source = bytes.Clone(t.Source)
	if t.Scheme != nil {
		t.Scheme = t.Scheme.Clone()
	}
	return t
}

// TerminalConfig holds headless terminal scheme and typography preferences
// without any GPU font or color caches.
type TerminalConfig struct {
	Mode        termtheme.Mode           `json:"-"`
	ModeString  string                   `json:"mode"`
	FollowLight string                   `json:"followLight"`
	FollowDark  string                   `json:"followDark"`
	Background  string                   `json:"background"`
	Prefs       termtheme.Prefs          `json:"prefs"`
	Imported    map[string]ImportedTheme `json:"imported,omitempty"`
	Revision    uint64                   `json:"revision"`
}

// Clone returns a deep copy of c.
func (c TerminalConfig) Clone() TerminalConfig {
	c.Prefs = cloneTermPrefs(c.Prefs)
	imported := make(map[string]ImportedTheme, len(c.Imported))
	for k, v := range c.Imported {
		imported[k] = v.Clone()
	}
	c.Imported = imported
	return c
}

// TerminalPrefsInput specifies a terminal preferences update.
type TerminalPrefsInput struct {
	Mode             termtheme.Mode
	FollowLight      string
	FollowDark       string
	Prefs            termtheme.Prefs
	LineHeightEdited *bool
}

func cloneTermPrefs(p termtheme.Prefs) termtheme.Prefs {
	p.FontFamily = slices.Clone(p.FontFamily)
	return p
}

// DefaultTerminalConfig returns the default headless terminal settings.
func DefaultTerminalConfig() TerminalConfig {
	prefs := termtheme.DefaultPrefs()
	mode := termtheme.FollowAppTheme()
	return TerminalConfig{
		Mode:        mode,
		ModeString:  mode.String(),
		FollowLight: termtheme.DefaultLight,
		FollowDark:  termtheme.DefaultDark,
		Background:  prefs.Background.String(),
		Prefs:       prefs,
		Imported:    map[string]ImportedTheme{},
	}
}

// DefaultPreferences returns the default application Preferences aligned with term.
func DefaultPreferences(term TerminalConfig) Preferences {
	return Preferences{
		Version:            1,
		RestoreSessions:    true,
		LastTabClose:       "keep",
		ConfirmCloseActive: true,
		WindowClose:        "quit",
		ShowTray:           true,
		UpdateChannel:      "preview",
		UpdateSystemProxy:  true,
		AppTheme:           "system",
		Accent:             DefaultAccentHex,
		ReduceMotion:       "system",
		Translucency:       true,
		TermMode:           term.Mode.String(),
		TermFollowLight:    term.FollowLight,
		TermFollowDark:     term.FollowDark,
		TermBackground:     term.Prefs.Background.String(),
		Term:               cloneTermPrefs(term.Prefs),
		DefaultLocalDir:    "~",
		TransferParallel:   3,
		ConflictPolicy:     "ask",
		Keymap:             map[string]string{},
		LastSettingsTab:    "terminal",
		ModalAdvancedOpen:  map[string]bool{},
		EnabledExtensions:  map[string]bool{},
	}
}

// DefaultFilePrefs returns the default file pane preferences.
func DefaultFilePrefs() FilePrefs {
	return FilePrefs{
		LocalRatio: DefaultFileSplitRatio,
		LocalPaths: map[string]string{},
	}
}

// ValidateFilePrefs validates file pane and transfer dock preference invariants.
func ValidateFilePrefs(p FilePrefs) error {
	if p.LocalRatio <= 0 || p.LocalRatio >= 1 || p.TransferFilter < 0 || p.TransferFilter > 2 || p.TransferDockHeight < 0 {
		return errcode.New("messageInvalidFilePaneSettings")
	}
	return nil
}

// ValidateTerminalConfig validates terminal scheme references and typography fields.
func ValidateTerminalConfig(mode, followLight, followDark, background string, prefs termtheme.Prefs, imported map[string]ImportedTheme) error {
	if !slices.Contains([]string{"scheme", "card"}, background) {
		return errcode.New("messageInvalidTerminalBackgroundSource")
	}
	hasTheme := func(name string) bool {
		_, ok := imported[name]
		return ok || termtheme.IsBundled(name)
	}
	if mode != "follow" {
		name, ok := strings.CutPrefix(mode, "fixed:")
		if !ok {
			return errcode.New("messageInvalidTerminalColorSchemeMode")
		}
		if !hasTheme(name) {
			return errcode.New("messageTheTerminalColorSchemeDoesNotExist")
		}
	}
	for _, name := range []string{followLight, followDark} {
		if !hasTheme(name) {
			return errcode.New("messageTheLightOrDarkTerminalColorSchemeDoesNotExist")
		}
	}
	if len(prefs.FontFamily) == 0 {
		return errors.New("font_family must contain a font")
	}
	for _, family := range prefs.FontFamily {
		if strings.TrimSpace(family) == "" {
			return errors.New("font_family must not contain an empty font")
		}
	}
	if prefs.FontSize < 6 || prefs.FontSize > 48 {
		return errors.New("font_size must be between 6 and 48")
	}
	if prefs.LineHeight < 6 || prefs.LineHeight > 80 {
		return errors.New("line_height must be between 6 and 80")
	}
	if prefs.CursorShape < termtheme.CursorBlock || prefs.CursorShape > termtheme.CursorUnderline {
		return errors.New("unknown cursor_shape")
	}
	return nil
}

// ValidateAccent validates an accent preference string ("system", legacy hex
// preset, or valid CSS hex color) and returns its parsed color when non-system.
func ValidateAccent(value string) (ink color.NRGBA, isSystem bool, err error) {
	if value == SystemAccent {
		return color.NRGBA{}, true, nil
	}
	for _, preset := range legacyAccentHexes {
		if strings.EqualFold(value, preset) {
			c, _ := termtheme.ParseColor(preset)
			return c, false, nil
		}
	}
	c, err := termtheme.ParseColor(value)
	if err != nil {
		return color.NRGBA{}, false, err
	}
	return c, false, nil
}

// ValidateUpdateMirror validates an optional HTTPS update mirror URL, rejecting
// credentials, queries, fragments, localhost, and non-public IP literals.
func ValidateUpdateMirror(raw string) (string, error) {
	mirror := strings.TrimSpace(raw)
	if mirror == "" {
		return "", nil
	}
	u, err := url.Parse(mirror)
	if err != nil {
		return "", fmt.Errorf("invalid update mirror URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid update mirror URL %q: updates need HTTPS without credentials, query, or fragment", mirror)
	}
	if err := ValidateUpdateRemoteHost(u.Host); err != nil {
		return "", err
	}
	return strings.TrimSuffix(mirror, "/"), nil
}

// ValidateUpdateRemoteHost validates a hostname or literal before update
// settings are saved or an HTTP request is sent.
func ValidateUpdateRemoteHost(host string) error {
	hostname := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	}
	hostname = strings.Trim(hostname, "[]")
	if hostname == "" {
		return errors.New("update URL is missing a host")
	}
	dnsName := strings.TrimSuffix(strings.ToLower(hostname), ".")
	if dnsName == "localhost" || strings.HasSuffix(dnsName, ".localhost") {
		return fmt.Errorf("refusing local update host %q", hostname)
	}
	if ip, err := netip.ParseAddr(hostname); err == nil {
		return ValidateUpdateIP(ip)
	}
	return nil
}

// These non-public IANA ranges also satisfy Go's IsGlobalUnicast predicate.
var nonPublicUpdateRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
}

// ValidateUpdateIP applies the same address policy to literals and DNS results.
func ValidateUpdateIP(ip netip.Addr) error {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return fmt.Errorf("refusing non-public update IP %s", ip)
	}
	for _, prefix := range nonPublicUpdateRanges {
		if prefix.Contains(ip) {
			return fmt.Errorf("refusing non-public update IP %s", ip)
		}
	}
	return nil
}

var validShortcutKeyNames = map[string]bool{
	"Enter": true, "Space": true, "Tab": true, "Backspace": true, "Delete": true,
	"Left": true, "Right": true, "Up": true, "Down": true,
	"[": true, "]": true, "\\": true, ",": true, ".": true, "/": true,
	"-": true, "=": true, ";": true, "'": true, "`": true,
	"0": true, "1": true, "2": true, "3": true, "4": true, "5": true, "6": true, "7": true, "8": true, "9": true,
	"A": true, "B": true, "C": true, "D": true, "E": true, "F": true, "G": true, "H": true, "I": true, "J": true,
	"K": true, "L": true, "M": true, "N": true, "O": true, "P": true, "Q": true, "R": true, "S": true, "T": true,
	"U": true, "V": true, "W": true, "X": true, "Y": true, "Z": true,
	"F1": true, "F2": true, "F3": true, "F4": true, "F5": true, "F6": true,
	"F7": true, "F8": true, "F9": true, "F10": true, "F11": true, "F12": true,
}

// ValidShortcutBinding reports whether binding uses valid modifier and key
// names matching desktop's bindingToKey parser.
func ValidShortcutBinding(binding string) bool {
	parts := strings.Split(binding, "+")
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "Cmd", "Ctrl", "Alt", "Shift", "Super":
		default:
			return false
		}
	}
	return validShortcutKeyNames[parts[len(parts)-1]]
}

// ValidatePreferences validates all fields of p against imported themes and
// supported locale codes.
func ValidatePreferences(p Preferences, imported map[string]ImportedTheme, supportedLocales []string) error {
	if p.Locale != "" && len(supportedLocales) > 0 && !slices.Contains(supportedLocales, p.Locale) {
		return errcode.New("messageInvalidInterfaceLanguage")
	}
	if p.Keymap == nil || p.ModalAdvancedOpen == nil {
		return errcode.New("messageSettingsMapsCannotBeNull")
	}
	if p.Version != 1 {
		return errcode.Errorf("messageUnsupportedSettingsVersion", p.Version)
	}
	if !slices.Contains([]string{"light", "dark", "system"}, p.AppTheme) {
		return errcode.New("messageInvalidAppTheme")
	}
	if !slices.Contains([]string{"system", "on", "off"}, p.ReduceMotion) {
		return errcode.New("messageInvalidReducedMotionSetting")
	}
	if !slices.Contains([]string{"keep", "closeWindow", "quit"}, p.LastTabClose) {
		return errcode.New("messageInvalidTabCloseSetting")
	}
	if !slices.Contains([]string{"quit", "background"}, p.WindowClose) {
		return errcode.New("messageInvalidWindowCloseSetting")
	}
	if !slices.Contains([]string{"stable", "preview"}, p.UpdateChannel) {
		return errcode.New("messageInvalidUpdateChannel")
	}
	if _, err := ValidateUpdateMirror(p.UpdateMirror); err != nil {
		return err
	}
	if p.BackgroundEnabled() && !p.ShowTray {
		return errcode.New("messageBackgroundRunningRequiresTrayIcon")
	}
	if !slices.Contains([]string{"ask", "overwrite", "skip", "rename"}, p.ConflictPolicy) {
		return errcode.New("messageInvalidFileConflictSetting")
	}
	if p.TransferParallel < 1 || p.TransferParallel > 8 {
		return errcode.New("messageConcurrentTransfersMustBeBetweenAnd")
	}
	if _, _, err := ValidateAccent(p.Accent); err != nil {
		return errcode.Wrap("messageInvalidAccentColor", err)
	}
	if err := ValidateTerminalConfig(p.TermMode, p.TermFollowLight, p.TermFollowDark, p.TermBackground, p.Term, imported); err != nil {
		return err
	}
	for _, binding := range p.Keymap {
		if binding != "" && !ValidShortcutBinding(binding) {
			return errcode.Errorf("messageInvalidShortcut", binding)
		}
	}
	if p.ExtensionsMigrationVersion < 0 {
		return extension.ErrInvalid
	}
	for id := range p.EnabledExtensions {
		if !extension.Known(id) {
			return extension.ErrInvalid
		}
	}
	return nil
}

// ParseImportedTheme parses Ghostty theme bytes and derives a fallback name
// from filename when no "# name:" header is present.
func ParseImportedTheme(filename string, data []byte) (*termtheme.Scheme, error) {
	if len(data) > MaxImportedThemeBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", MaxImportedThemeBytes)
	}
	scheme, err := termtheme.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	scheme.Name = strings.TrimSpace(scheme.Name)
	if scheme.Name == "" {
		name := filepath.Base(filename)
		if ext := filepath.Ext(name); ext == ".conf" || ext == ".ghostty" {
			name = strings.TrimSuffix(name, ext)
		}
		scheme.Name = strings.TrimSpace(name)
	}
	if scheme.Name == "" || scheme.Name == "." || scheme.Name == ".." {
		return nil, errors.New("terminal color scheme name must not be empty")
	}
	return scheme, nil
}

// ReadImportedThemeFile reads a Ghostty theme file from path up to
// MaxImportedThemeBytes and parses it.
func ReadImportedThemeFile(path string) (filename string, data []byte, scheme *termtheme.Scheme, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, nil, err
	}
	defer f.Close()
	if info, statErr := f.Stat(); statErr == nil && info.Size() > MaxImportedThemeBytes {
		return "", nil, nil, fmt.Errorf("import terminal theme: file exceeds %d bytes", MaxImportedThemeBytes)
	}
	data, err = io.ReadAll(io.LimitReader(f, MaxImportedThemeBytes+1))
	if err != nil {
		return "", nil, nil, err
	}
	if len(data) > MaxImportedThemeBytes {
		return "", nil, nil, fmt.Errorf("import terminal theme: file exceeds %d bytes", MaxImportedThemeBytes)
	}
	filename = filepath.Base(path)
	scheme, err = ParseImportedTheme(filename, data)
	if err != nil {
		return "", nil, nil, fmt.Errorf("import terminal theme: %w", err)
	}
	return filename, data, scheme, nil
}

func parseStoredThemes(themes []store.Theme) (map[string]ImportedTheme, error) {
	imported := make(map[string]ImportedTheme, len(themes))
	for _, saved := range themes {
		scheme, err := ParseImportedTheme(saved.Filename, saved.Source)
		if err != nil {
			return nil, err
		}
		if scheme.Name != saved.Name || termtheme.IsBundled(scheme.Name) {
			return nil, fmt.Errorf("invalid imported theme %q", saved.Name)
		}
		imported[scheme.Name] = ImportedTheme{
			Name:     scheme.Name,
			Filename: saved.Filename,
			Source:   bytes.Clone(saved.Source),
			Scheme:   scheme,
		}
	}
	return imported, nil
}

func decodePreferences(data []byte, found bool, term TerminalConfig, supportedLocales []string) (Preferences, error) {
	prefs := DefaultPreferences(term)
	if !found {
		return prefs, nil
	}
	if err := json.Unmarshal(data, &prefs); err != nil {
		return prefs, errcode.Wrap("messageReadSettings", err)
	}
	if err := ValidatePreferences(prefs, term.Imported, supportedLocales); err != nil {
		return prefs, errcode.Wrap("messageReadSettings", err)
	}
	if prefs.EnabledExtensions == nil {
		prefs.EnabledExtensions = map[string]bool{}
	}
	return prefs, nil
}

func decodeFilePrefs(data []byte, found bool) (FilePrefs, error) {
	prefs := DefaultFilePrefs()
	if !found {
		return prefs, nil
	}
	if err := json.Unmarshal(data, &prefs); err != nil {
		return prefs, err
	}
	if err := ValidateFilePrefs(prefs); err != nil {
		return prefs, err
	}
	if prefs.LocalPaths == nil {
		prefs.LocalPaths = map[string]string{}
	}
	return prefs, nil
}

// Preferences returns the current settings without copying host and key records.
func (s *Service) Preferences() Preferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prefs.Clone()
}

// UpdatePreferences validates and replaces application Preferences, keeping
// TerminalConfig synchronized.
func (s *Service) UpdatePreferences(next Preferences) error {
	s.mu.Lock()
	if s.prefsLoadErr != nil {
		err := errcode.Wrap("messageTheOriginalSettingsCouldNotBeReadOverwritingBlocked", s.prefsLoadErr)
		s.mu.Unlock()
		return err
	}
	if err := ValidatePreferences(next, s.terminal.Imported, s.supportedLocales); err != nil {
		s.mu.Unlock()
		return err
	}
	candidate := next.Clone()
	s.prefs = candidate
	s.terminal.Mode = termtheme.ParseMode(candidate.TermMode)
	s.terminal.ModeString = s.terminal.Mode.String()
	s.terminal.FollowLight = candidate.TermFollowLight
	s.terminal.FollowDark = candidate.TermFollowDark
	s.terminal.Prefs = cloneTermPrefs(candidate.Term)
	s.terminal.Prefs.Background = termtheme.ParseBackgroundSource(candidate.TermBackground)
	s.terminal.Background = s.terminal.Prefs.Background.String()
	s.prefs.Term.Background = s.terminal.Prefs.Background
	s.terminal.Revision++
	syncGlobal := s.syncGlobalTermTheme
	followLight, followDark := s.terminal.FollowLight, s.terminal.FollowDark
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if syncGlobal {
		termtheme.SetFollowPair(followLight, followDark)
	}
	if dirty != nil {
		dirty()
	}
	return nil
}

// UpdateFilePrefs validates and replaces file browser UI preferences.
func (s *Service) UpdateFilePrefs(next FilePrefs) error {
	s.mu.Lock()
	if s.filePrefsLoadErr != nil {
		err := errcode.Wrap("messageTheOriginalConfigurationCouldNotBeReadOverwritingBlocked", s.filePrefsLoadErr)
		s.mu.Unlock()
		return err
	}
	if err := ValidateFilePrefs(next); err != nil {
		s.mu.Unlock()
		return err
	}
	s.filePrefs = next.Clone()
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return nil
}

// UpdateTerminalPrefs validates and updates terminal scheme/font preferences,
// keeping Preferences synchronized.
func (s *Service) UpdateTerminalPrefs(input TerminalPrefsInput) error {
	s.mu.Lock()
	if s.terminalLoadErr != nil {
		err := s.terminalLoadErr
		s.mu.Unlock()
		return err
	}
	if s.prefsLoadErr != nil {
		err := s.prefsLoadErr
		s.mu.Unlock()
		return err
	}
	modeStr := input.Mode.String()
	bgStr := input.Prefs.Background.String()
	if err := ValidateTerminalConfig(modeStr, input.FollowLight, input.FollowDark, bgStr, input.Prefs, s.terminal.Imported); err != nil {
		s.mu.Unlock()
		return err
	}

	s.terminal.Mode = input.Mode
	s.terminal.ModeString = modeStr
	s.terminal.FollowLight = input.FollowLight
	s.terminal.FollowDark = input.FollowDark
	s.terminal.Background = bgStr
	s.terminal.Prefs = cloneTermPrefs(input.Prefs)
	s.terminal.Revision++

	s.prefs.TermMode = modeStr
	s.prefs.TermFollowLight = input.FollowLight
	s.prefs.TermFollowDark = input.FollowDark
	s.prefs.TermBackground = bgStr
	s.prefs.Term = cloneTermPrefs(input.Prefs)
	if input.LineHeightEdited != nil {
		s.prefs.LineHeightEdited = *input.LineHeightEdited
	}

	syncGlobal := s.syncGlobalTermTheme
	followLight, followDark := s.terminal.FollowLight, s.terminal.FollowDark
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if syncGlobal {
		termtheme.SetFollowPair(followLight, followDark)
	}
	if dirty != nil {
		dirty()
	}
	return nil
}

// CheckImportTerminalTheme validates filename and data against bundled schemes
// and already imported themes without mutating service state, returning the
// store.Theme record ready to persist.
func (s *Service) CheckImportTerminalTheme(filename string, data []byte) (store.Theme, error) {
	baseName := filepath.Base(filename)
	scheme, err := ParseImportedTheme(baseName, data)
	if err != nil {
		return store.Theme{}, fmt.Errorf("import terminal theme: %w", err)
	}
	if termtheme.IsBundled(scheme.Name) {
		return store.Theme{}, errcode.Errorf("messageBuiltInColorSchemeCannotBeOverwrittenChangeItsNameBeforeImporting", scheme.Name)
	}

	s.mu.RLock()
	err = s.validateImportTerminalThemeLocked(baseName, scheme.Name, data, false)
	s.mu.RUnlock()
	if err != nil {
		return store.Theme{}, err
	}
	return store.Theme{
		Name:     scheme.Name,
		Filename: baseName,
		Source:   bytes.Clone(data),
	}, nil
}

func (s *Service) validateImportTerminalThemeLocked(baseName, schemeName string, data []byte, activate bool) error {
	if s.terminalLoadErr != nil {
		return s.terminalLoadErr
	}
	for _, old := range s.terminal.Imported {
		if old.Filename == baseName && old.Name != schemeName {
			return errcode.Errorf("messageAColorSchemeFileNamedAlreadyExists", baseName)
		}
		if old.Name == schemeName && old.Filename != baseName {
			return errcode.Errorf("messageColorSchemeNameIsAlreadyUsedByFile", schemeName, old.Filename)
		}
		if old.Name == schemeName && old.Filename == baseName && !bytes.Equal(old.Source, data) {
			return errcode.Errorf("messageAColorSchemeFileNamedAlreadyExistsRenameItBeforeImporting", baseName)
		}
	}
	if activate && s.prefsLoadErr != nil {
		return s.prefsLoadErr
	}
	return nil
}

// ImportTerminalTheme validates and registers an imported custom Ghostty theme,
// rejecting bundled overwrites and filename/name conflicts (while allowing
// idempotent re-imports of identical bytes). When activate is true, the theme
// becomes the active fixed terminal scheme.
func (s *Service) ImportTerminalTheme(filename string, data []byte, activate bool) (ImportedTheme, store.Theme, error) {
	baseName := filepath.Base(filename)
	scheme, err := ParseImportedTheme(baseName, data)
	if err != nil {
		return ImportedTheme{}, store.Theme{}, fmt.Errorf("import terminal theme: %w", err)
	}
	if termtheme.IsBundled(scheme.Name) {
		return ImportedTheme{}, store.Theme{}, errcode.Errorf("messageBuiltInColorSchemeCannotBeOverwrittenChangeItsNameBeforeImporting", scheme.Name)
	}

	s.mu.Lock()
	if err := s.validateImportTerminalThemeLocked(baseName, scheme.Name, data, activate); err != nil {
		s.mu.Unlock()
		return ImportedTheme{}, store.Theme{}, err
	}

	rawCopy := bytes.Clone(data)
	entry := ImportedTheme{
		Name:     scheme.Name,
		Filename: baseName,
		Source:   rawCopy,
		Scheme:   scheme.Clone(),
	}
	if s.terminal.Imported == nil {
		s.terminal.Imported = map[string]ImportedTheme{}
	}
	s.terminal.Imported[scheme.Name] = entry
	if activate {
		s.terminal.Mode = termtheme.Fixed(scheme.Name)
		s.terminal.ModeString = s.terminal.Mode.String()
		s.prefs.TermMode = s.terminal.ModeString
	}
	s.terminal.Revision++
	syncGlobal := s.syncGlobalTermTheme
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if syncGlobal {
		termtheme.Register(scheme)
	}
	if dirty != nil {
		dirty()
	}
	record := store.Theme{
		Name:     scheme.Name,
		Filename: baseName,
		Source:   bytes.Clone(rawCopy),
	}
	return entry.Clone(), record, nil
}

// ImportTerminalThemeFile reads a Ghostty theme file from path and imports it.
func (s *Service) ImportTerminalThemeFile(path string, activate bool) (ImportedTheme, store.Theme, error) {
	filename, data, _, err := ReadImportedThemeFile(path)
	if err != nil {
		return ImportedTheme{}, store.Theme{}, err
	}
	return s.ImportTerminalTheme(filename, data, activate)
}

// ImportedThemeCatalogUse returns a non-nil error describing why name cannot be
// deleted if it is referenced by follow slots, the global fixed scheme, or any
// saved host's SSH terminal scheme.
func (s *Service) ImportedThemeCatalogUse(name string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.importedThemeCatalogUseLocked(name)
}

func (s *Service) importedThemeCatalogUseLocked(name string) error {
	if name == s.terminal.FollowLight || name == s.terminal.FollowDark {
		return errcode.New("messageUsedByTheLightOrDarkSchemeSlot")
	}
	if s.terminal.Mode.Kind == termtheme.FixedScheme && s.terminal.Mode.Name == name {
		return errcode.New("messageUsedByTheGlobalTerminal")
	}
	target := termtheme.Fixed(name)
	for _, h := range s.hosts {
		if h.Endpoint.SSH != nil && termtheme.ParseMode(h.Endpoint.SSH.TermScheme) == target {
			return errcode.New("messageUsedByASavedSession")
		}
	}
	return nil
}

// DeleteTerminalTheme removes an imported theme if it is not bundled and not
// referenced by catalog settings or saved hosts.
func (s *Service) DeleteTerminalTheme(name string) error {
	if termtheme.IsBundled(name) {
		return errcode.New("messageBuiltInSchemesCannotBeDeleted")
	}

	s.mu.Lock()
	if err := s.importedThemeCatalogUseLocked(name); err != nil {
		s.mu.Unlock()
		return err
	}
	if _, ok := s.terminal.Imported[name]; !ok {
		s.mu.Unlock()
		return errcode.Errorf("messageColorSchemeFileNotFound", name)
	}
	delete(s.terminal.Imported, name)
	s.terminal.Revision++
	syncGlobal := s.syncGlobalTermTheme
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if syncGlobal {
		_ = termtheme.Unregister(name)
	}
	if dirty != nil {
		dirty()
	}
	return nil
}

// ResolveTerminalScheme resolves mode against this service's imported themes
// first and bundled schemes second, falling back to the follow pair.
func (s *Service) ResolveTerminalScheme(mode termtheme.Mode, appDark bool) *termtheme.Scheme {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.terminal.ResolveScheme(mode, appDark)
}

// ResolveScheme uses the same fallback order for live sessions and previews.
func (c TerminalConfig) ResolveScheme(mode termtheme.Mode, appDark bool) *termtheme.Scheme {
	lookup := func(name string) (*termtheme.Scheme, bool) {
		if imported, ok := c.Imported[name]; ok && imported.Scheme != nil {
			return imported.Scheme.Clone(), true
		}
		if termtheme.IsBundled(name) {
			return termtheme.Lookup(name)
		}
		return nil, false
	}

	return termtheme.ResolveWith(mode, appDark, c.FollowLight, c.FollowDark, lookup)
}

// UpdateHostFacts stores newer collected facts for key, ignoring stale samples
// whose CollectedAt is not strictly after the existing record.
func (s *Service) UpdateHostFacts(key string, facts hostinfo.Facts) (updated bool, err error) {
	if key == "" || !facts.Valid() {
		return false, errcode.New("messageInvalidHostInformationRecord")
	}

	s.mu.Lock()
	if s.hostFacts == nil {
		s.hostFacts = map[string]hostinfo.Facts{}
	}
	if previous, ok := s.hostFacts[key]; ok && !facts.CollectedAt.After(previous.CollectedAt) {
		s.mu.Unlock()
		return false, nil
	}
	s.hostFacts[key] = facts
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return true, nil
}

// HostFactsByKey returns the saved facts for key, if present.
func (s *Service) HostFactsByKey(key string) (hostinfo.Facts, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	facts, ok := s.hostFacts[key]
	return facts, ok
}

// EncodePreferences validates and marshals current preferences for persistence
// under settings["preferences"].
func (s *Service) EncodePreferences() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.prefsLoadErr != nil {
		return nil, errcode.Wrap("messageTheOriginalSettingsCouldNotBeReadOverwritingBlocked", s.prefsLoadErr)
	}
	prefs := s.prefs.Clone()
	prefs.TermMode = s.terminal.Mode.String()
	prefs.TermFollowLight = s.terminal.FollowLight
	prefs.TermFollowDark = s.terminal.FollowDark
	prefs.TermBackground = s.terminal.Prefs.Background.String()
	prefs.Term = cloneTermPrefs(s.terminal.Prefs)
	if err := ValidatePreferences(prefs, s.terminal.Imported, s.supportedLocales); err != nil {
		return nil, err
	}
	return json.Marshal(prefs)
}

// EncodeFilePrefs validates and marshals current file browser preferences for
// persistence under settings["files"].
func (s *Service) EncodeFilePrefs() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.filePrefsLoadErr != nil {
		return nil, errcode.Wrap("messageTheOriginalConfigurationCouldNotBeReadOverwritingBlocked", s.filePrefsLoadErr)
	}
	if err := ValidateFilePrefs(s.filePrefs); err != nil {
		return nil, err
	}
	return json.Marshal(s.filePrefs)
}

// EncodeHostFacts marshals current host facts for persistence under
// settings["hostFacts"].
func (s *Service) EncodeHostFacts() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.hostFactsLoadErr != nil {
		return nil, s.hostFactsLoadErr
	}
	return json.Marshal(s.hostFacts)
}
