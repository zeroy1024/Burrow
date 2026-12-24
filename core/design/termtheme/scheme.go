package termtheme

import (
	"bufio"
	"bytes"
	"embed"
	"errors"
	"fmt"
	"image/color"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scheme is one terminal color scheme.
type Scheme struct {
	Name string
	// Background fills the terminal area (and tints the pane fade bars)
	// unless the user chose BackgroundCard.
	Background  color.NRGBA
	Foreground  color.NRGBA
	Cursor      color.NRGBA
	CursorText  color.NRGBA
	SelectionBg color.NRGBA
	SelectionFg color.NRGBA
	// Bold is the color for bold text when the scheme defines one
	// (Ghostty key "bold-color"); nil means "use the regular color".
	Bold *color.NRGBA
	// Link is the color for detected hyperlinks; nil means the renderer
	// should keep the text color and only underline. Non-standard key
	// "link-color" (Ghostty ignores it).
	Link *color.NRGBA
	// ANSI is the 16-color palette: 0–7 normal, 8–15 bright.
	ANSI [16]color.NRGBA
	// Extended holds optional overrides for palette indexes 16–255
	// ("palette = 123=#rrggbb"). Usually empty.
	Extended map[int]color.NRGBA
	// Comments are the leading "#" comment lines (source/license notes),
	// kept so Format can write them back.
	Comments []string
}

// PaletteKey is a comparable value identity for a Scheme's rendering colors,
// allowing render caches to hit across cloned *Scheme pointers.
type PaletteKey struct {
	Name         string
	Background   color.NRGBA
	Foreground   color.NRGBA
	Cursor       color.NRGBA
	CursorText   color.NRGBA
	SelectionBg  color.NRGBA
	SelectionFg  color.NRGBA
	HasBold      bool
	Bold         color.NRGBA
	HasLink      bool
	Link         color.NRGBA
	ANSI         [16]color.NRGBA
	ExtendedHash uint64
}

// PaletteKey returns a comparable value key covering every color used to render
// terminal or ANSI text with s.
func (s *Scheme) PaletteKey() PaletteKey {
	if s == nil {
		return PaletteKey{}
	}
	key := PaletteKey{
		Name:        s.Name,
		Background:  s.Background,
		Foreground:  s.Foreground,
		Cursor:      s.Cursor,
		CursorText:  s.CursorText,
		SelectionBg: s.SelectionBg,
		SelectionFg: s.SelectionFg,
		ANSI:        s.ANSI,
	}
	if s.Bold != nil {
		key.HasBold = true
		key.Bold = *s.Bold
	}
	if s.Link != nil {
		key.HasLink = true
		key.Link = *s.Link
	}
	if len(s.Extended) > 0 {
		keys := make([]int, 0, len(s.Extended))
		for idx := range s.Extended {
			keys = append(keys, idx)
		}
		sort.Ints(keys)
		var h uint64 = 14695981039346656037
		const prime uint64 = 1099511628211
		for _, idx := range keys {
			c := s.Extended[idx]
			for _, b := range [5]byte{byte(idx), c.R, c.G, c.B, c.A} {
				h ^= uint64(b)
				h *= prime
			}
		}
		key.ExtendedHash = h
	}
	return key
}

// Default colors used when a file leaves a key out. They match Ghostty's
// built-in defaults; ANSI falls back to the xterm palette.
var (
	defaultBackground = color.NRGBA{0x28, 0x2c, 0x34, 0xff}
	defaultForeground = color.NRGBA{0xff, 0xff, 0xff, 0xff}
)

// XtermANSI is the standard xterm 16-color palette used as fallback.
var XtermANSI = [16]color.NRGBA{
	{0x00, 0x00, 0x00, 0xff}, {0xcd, 0x00, 0x00, 0xff}, {0x00, 0xcd, 0x00, 0xff}, {0xcd, 0xcd, 0x00, 0xff},
	{0x00, 0x00, 0xee, 0xff}, {0xcd, 0x00, 0xcd, 0xff}, {0x00, 0xcd, 0xcd, 0xff}, {0xe5, 0xe5, 0xe5, 0xff},
	{0x7f, 0x7f, 0x7f, 0xff}, {0xff, 0x00, 0x00, 0xff}, {0x00, 0xff, 0x00, 0xff}, {0xff, 0xff, 0x00, 0xff},
	{0x5c, 0x5c, 0xff, 0xff}, {0xff, 0x00, 0xff, 0xff}, {0x00, 0xff, 0xff, 0xff}, {0xff, 0xff, 0xff, 0xff},
}

const (
	// maxCommentBodyBytes caps parsed comment/name payloads so untrusted files
	// stay bounded while Format's "# name: <v>\n" / "# <c>\n" framing always
	// fits within maxScanLineBytes on re-Parse.
	maxCommentBodyBytes = 64 * 1024
	maxScanLineBytes    = maxCommentBodyBytes + 64
	maxThemeInputBytes  = 1 << 20
)

// Parse reads a Ghostty-format theme. Missing keys get fallbacks:
// background/foreground → Ghostty defaults, cursor-color → foreground,
// cursor-text → background, selection-background → foreground,
// selection-foreground → background (inverse video), ANSI → xterm.
// Name is taken from a "# name: X" comment if present.
func Parse(r io.Reader) (*Scheme, error) {
	s := &Scheme{}
	var have = map[string]bool{}
	var ansiSet [16]bool
	recognized := false
	lr := &io.LimitedReader{R: r, N: maxThemeInputBytes + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 4096), maxScanLineBytes)
	ln := 0
	leading := true
	for sc.Scan() {
		ln++
		line := strings.TrimSpace(sc.Text())
		if ln == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			body := strings.TrimSpace(strings.TrimPrefix(line, "#"))
			if v, ok := cutKey(body, "name"); ok && s.Name == "" {
				if len(v) > maxCommentBodyBytes {
					return nil, fmt.Errorf("termtheme: line %d: scheme name exceeds %d bytes", ln, maxCommentBodyBytes)
				}
				s.Name = v
			} else if leading {
				if len(body) > maxCommentBodyBytes {
					return nil, fmt.Errorf("termtheme: line %d: comment exceeds %d bytes", ln, maxCommentBodyBytes)
				}
				s.Comments = append(s.Comments, body)
			}
			continue
		}
		leading = false
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue // not a key = value line; ignore like unknown keys
		}
		key = strings.TrimSpace(key)
		val = unquote(strings.TrimSpace(val))
		var dst *color.NRGBA
		switch key {
		case "background":
			dst = &s.Background
		case "foreground":
			dst = &s.Foreground
		case "cursor-color":
			dst = &s.Cursor
		case "cursor-text":
			dst = &s.CursorText
		case "selection-background":
			dst = &s.SelectionBg
		case "selection-foreground":
			dst = &s.SelectionFg
		case "bold-color":
			c, err := ParseColor(val)
			if err != nil {
				// Ghostty also accepts "bright" here; treat non-colors as unset.
				continue
			}
			s.Bold = &c
			recognized = true
			continue
		case "link-color":
			c, err := ParseColor(val)
			if err != nil {
				return nil, fmt.Errorf("termtheme: line %d: %w", ln, err)
			}
			s.Link = &c
			recognized = true
			continue
		case "palette":
			is, cs, ok := strings.Cut(val, "=")
			if !ok {
				return nil, fmt.Errorf("termtheme: line %d: palette needs N=#rrggbb", ln)
			}
			idx, err := strconv.Atoi(strings.TrimSpace(is))
			if err != nil || idx < 0 || idx > 255 {
				return nil, fmt.Errorf("termtheme: line %d: bad palette index %q", ln, is)
			}
			c, err := ParseColor(strings.TrimSpace(cs))
			if err != nil {
				return nil, fmt.Errorf("termtheme: line %d: %w", ln, err)
			}
			if idx < 16 {
				s.ANSI[idx] = c
				ansiSet[idx] = true
			} else {
				if s.Extended == nil {
					s.Extended = map[int]color.NRGBA{}
				}
				s.Extended[idx] = c
			}
			recognized = true
			continue
		default:
			continue // unknown key
		}
		c, err := ParseColor(val)
		if err != nil {
			return nil, fmt.Errorf("termtheme: line %d (%s): %w", ln, key, err)
		}
		*dst = c
		have[key] = true
		recognized = true
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if lr.N == 0 {
		return nil, fmt.Errorf("termtheme: input exceeds %d bytes", maxThemeInputBytes)
	}
	if !recognized {
		return nil, errors.New("termtheme: no color scheme entries found")
	}
	if !have["background"] {
		s.Background = defaultBackground
	}
	if !have["foreground"] {
		s.Foreground = defaultForeground
	}
	if !have["cursor-color"] {
		s.Cursor = s.Foreground
	}
	if !have["cursor-text"] {
		s.CursorText = s.Background
	}
	if !have["selection-background"] {
		s.SelectionBg = s.Foreground
	}
	if !have["selection-foreground"] {
		s.SelectionFg = s.Background
	}
	for i, ok := range ansiSet {
		if !ok {
			s.ANSI[i] = XtermANSI[i]
		}
	}
	return s, nil
}

// Load parses a theme file. When the file has no "# name:" comment the
// file's base name (without extension) is used, as Ghostty does.
func Load(path string) (*Scheme, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		base := filepath.Base(path)
		if ext := filepath.Ext(base); ext == ".ghostty" || ext == ".conf" {
			base = strings.TrimSuffix(base, ext)
		}
		s.Name = strings.TrimSpace(base)
	}
	if s.Name == "" || s.Name == "." || s.Name == ".." {
		return nil, fmt.Errorf("%s: empty scheme name", path)
	}
	return s, nil
}

// Format writes the scheme in Ghostty format. The output can be read back
// by Parse and by Ghostty itself (except the non-standard link-color).
func Format(w io.Writer, s *Scheme) error {
	var b bytes.Buffer
	if s.Name != "" {
		fmt.Fprintf(&b, "# name: %s\n", s.Name)
	}
	for _, c := range s.Comments {
		fmt.Fprintf(&b, "# %s\n", c)
	}
	for i, c := range s.ANSI {
		fmt.Fprintf(&b, "palette = %d=%s\n", i, Hex(c))
	}
	if len(s.Extended) > 0 {
		keys := make([]int, 0, len(s.Extended))
		for k := range s.Extended {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "palette = %d=%s\n", k, Hex(s.Extended[k]))
		}
	}
	fmt.Fprintf(&b, "background = %s\n", Hex(s.Background))
	fmt.Fprintf(&b, "foreground = %s\n", Hex(s.Foreground))
	fmt.Fprintf(&b, "cursor-color = %s\n", Hex(s.Cursor))
	fmt.Fprintf(&b, "cursor-text = %s\n", Hex(s.CursorText))
	fmt.Fprintf(&b, "selection-background = %s\n", Hex(s.SelectionBg))
	fmt.Fprintf(&b, "selection-foreground = %s\n", Hex(s.SelectionFg))
	if s.Bold != nil {
		fmt.Fprintf(&b, "bold-color = %s\n", Hex(*s.Bold))
	}
	if s.Link != nil {
		fmt.Fprintf(&b, "link-color = %s\n", Hex(*s.Link))
	}
	_, err := w.Write(b.Bytes())
	return err
}

// Write saves the scheme to path in Ghostty format.
func Write(path string, s *Scheme) error {
	var b bytes.Buffer
	if err := Format(&b, s); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// Clone returns a deep copy, so callers can tweak a scheme safely.
func (s *Scheme) Clone() *Scheme {
	c := *s
	if s.Bold != nil {
		b := *s.Bold
		c.Bold = &b
	}
	if s.Link != nil {
		l := *s.Link
		c.Link = &l
	}
	if s.Extended != nil {
		c.Extended = make(map[int]color.NRGBA, len(s.Extended))
		for k, v := range s.Extended {
			c.Extended[k] = v
		}
	}
	c.Comments = append([]string(nil), s.Comments...)
	return &c
}

// Color returns the color for a 256-color palette index: 0–15 from the
// scheme, 16–231 the xterm 6×6×6 cube, 232–255 the xterm grayscale ramp.
// Explicit "palette = N=" overrides win. Out-of-range indexes return the
// foreground.
func (s *Scheme) Color(index int) color.NRGBA {
	if c, ok := s.Extended[index]; ok {
		return c
	}
	switch {
	case index >= 0 && index < 16:
		return s.ANSI[index]
	case index >= 16 && index < 232:
		return Xterm256(index)
	case index >= 232 && index < 256:
		return Xterm256(index)
	}
	return s.Foreground
}

// Xterm256 returns the standard xterm color for index 16–255 (and the
// xterm ANSI color for 0–15).
func Xterm256(index int) color.NRGBA {
	switch {
	case index < 0:
		return XtermANSI[0]
	case index < 16:
		return XtermANSI[index]
	case index < 232:
		i := index - 16
		lv := func(v int) uint8 {
			if v == 0 {
				return 0
			}
			return uint8(55 + 40*v)
		}
		return color.NRGBA{lv(i / 36), lv(i / 6 % 6), lv(i % 6), 0xff}
	case index < 256:
		g := uint8(8 + 10*(index-232))
		return color.NRGBA{g, g, g, 0xff}
	}
	return XtermANSI[15]
}

// IsDark reports whether the scheme background is dark (relative
// luminance below 0.5).
func (s *Scheme) IsDark() bool { return Luminance(s.Background) < 0.5 }

// Luminance is the WCAG relative luminance of c (alpha ignored).
func Luminance(c color.NRGBA) float64 {
	ch := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.04045 {
			return f / 12.92
		}
		return pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}

// ParseColor accepts "#rrggbb", "rrggbb", "#rgb", "rgb", and
// "#rrggbbaa" / "rrggbbaa".
func ParseColor(v string) (color.NRGBA, error) {
	h := strings.TrimPrefix(strings.TrimSpace(v), "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) == 6 {
		h += "ff"
	}
	if len(h) != 8 {
		return color.NRGBA{}, fmt.Errorf("bad color %q", v)
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return color.NRGBA{}, fmt.Errorf("bad color %q", v)
	}
	return color.NRGBA{uint8(n >> 24), uint8(n >> 16), uint8(n >> 8), uint8(n)}, nil
}

// Hex formats c as "#rrggbb" (or "#rrggbbaa" when not opaque).
func Hex(c color.NRGBA) string {
	if c.A == 0xff {
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
}

func cutKey(body, key string) (string, bool) {
	for _, sep := range []string{":", "="} {
		if k, v, ok := strings.Cut(body, sep); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

//go:embed schemes/*
var bundled embed.FS

// Names of the bundled default schemes.
const (
	DefaultLight = "Catppuccin Latte"
	DefaultDark  = "Catppuccin Mocha"
)

// ModeKind says how the terminal scheme is chosen.
type ModeKind int

const (
	// FollowApp uses DefaultLight / DefaultDark (or the configured pair)
	// based on the app appearance.
	FollowApp ModeKind = iota
	// FixedScheme always uses one named scheme.
	FixedScheme
)

// Mode is the user's 终端配色 setting.
type Mode struct {
	Kind ModeKind
	Name string // scheme name when Kind == FixedScheme
}

// FollowAppTheme returns the "跟随主题" mode.
func FollowAppTheme() Mode { return Mode{Kind: FollowApp} }

// Fixed returns a mode that always uses the named scheme.
func Fixed(name string) Mode { return Mode{Kind: FixedScheme, Name: name} }

// String encodes the mode for settings storage: "follow" or "fixed:<name>".
func (m Mode) String() string {
	if m.Kind == FixedScheme {
		return "fixed:" + m.Name
	}
	return "follow"
}

// ParseMode decodes Mode.String(); anything unknown means FollowAppTheme.
func ParseMode(s string) Mode {
	if name, ok := strings.CutPrefix(s, "fixed:"); ok && name != "" {
		return Fixed(name)
	}
	return FollowAppTheme()
}

var (
	regMu        sync.RWMutex
	registry     = map[string]*Scheme{}
	bundledNames = map[string]bool{}
	pairMu       sync.RWMutex
	lightDef     = DefaultLight
	darkDef      = DefaultDark
)

func init() {
	files, err := fs.Glob(bundled, "schemes/*")
	if err != nil {
		panic(err)
	}
	for _, p := range files {
		f, err := bundled.Open(p)
		if err != nil {
			panic(err)
		}
		s, err := Parse(f)
		f.Close()
		if err != nil {
			panic(fmt.Sprintf("termtheme: bundled %s: %v", p, err))
		}
		if s.Name == "" {
			s.Name = path.Base(p)
		}
		registry[s.Name] = s
		bundledNames[s.Name] = true
	}
	cur = registry[DefaultLight]
}

// Register adds or replaces an imported scheme by name; bundled schemes are
// immutable so they cannot be overwritten into an unremovable state.
func Register(s *Scheme) {
	if s == nil || strings.TrimSpace(s.Name) == "" {
		return
	}
	regMu.Lock()
	if !bundledNames[s.Name] {
		registry[s.Name] = s.Clone()
	}
	regMu.Unlock()
}

// IsBundled reports whether the app ships this scheme.
func IsBundled(name string) bool {
	regMu.RLock()
	defer regMu.RUnlock()
	return bundledNames[name]
}

// Unregister removes an imported scheme after the caller removes its persisted file.
// The caller must first check settings and session references.
func Unregister(name string) error {
	regMu.Lock()
	defer regMu.Unlock()
	if bundledNames[name] {
		return fmt.Errorf("cannot remove bundled scheme %q", name)
	}
	if _, ok := registry[name]; !ok {
		return fmt.Errorf("unknown scheme %q", name)
	}
	delete(registry, name)
	return nil
}

// Import loads a Ghostty theme file and registers it. The caller should
// copy the file into the app's themes directory so it survives restarts,
// then call Import on every file there at startup.
func Import(path string) (*Scheme, error) {
	s, err := Load(path)
	if err != nil {
		return nil, err
	}
	if IsBundled(s.Name) {
		return nil, fmt.Errorf("termtheme: cannot overwrite bundled scheme %q", s.Name)
	}
	Register(s)
	return s, nil
}

// Lookup returns a copy of the named scheme.
func Lookup(name string) (*Scheme, bool) {
	regMu.RLock()
	s, ok := registry[name]
	regMu.RUnlock()
	if !ok {
		return nil, false
	}
	return s.Clone(), true
}

// Names lists registered schemes, sorted.
func Names() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// SetFollowPair changes which schemes FollowAppTheme uses.
func SetFollowPair(light, dark string) {
	pairMu.Lock()
	lightDef, darkDef = light, dark
	pairMu.Unlock()
}

// Resolve picks the scheme for a mode and app appearance. A fixed scheme
// that is not registered falls back to the follow pair.
func Resolve(m Mode, appDark bool) *Scheme {
	pairMu.RLock()
	light, dark := lightDef, darkDef
	pairMu.RUnlock()
	return ResolveWith(m, appDark, light, dark, Lookup)
}

// ResolveWith applies the same fallback order to a catalog snapshot or the desktop registry.
func ResolveWith(m Mode, appDark bool, light, dark string, lookup func(string) (*Scheme, bool)) *Scheme {
	if m.Kind == FixedScheme {
		if s, ok := lookup(m.Name); ok {
			return s
		}
	}
	name, fallback := light, DefaultLight
	if appDark {
		name, fallback = dark, DefaultDark
	}
	if s, ok := lookup(name); ok {
		return s
	}
	s, _ := Lookup(fallback)
	return s
}

// Apply resolves the mode and makes it current. Call it at startup, when
// the setting changes and when the app appearance changes.
func Apply(m Mode, appDark bool) *Scheme {
	s := Resolve(m, appDark)
	Set(s)
	return s
}

var (
	curMu     sync.RWMutex
	cur       *Scheme
	listeners = map[int]func(*Scheme){}
	nextID    int
)

// Current returns the active scheme. Treat it as read-only; the renderer
// should call it every frame instead of caching colors.
func Current() *Scheme {
	curMu.RLock()
	defer curMu.RUnlock()
	return cur
}

// Set makes s the active scheme and notifies listeners (outside the lock).
func Set(s *Scheme) {
	if s == nil {
		return
	}
	s = s.Clone()
	curMu.Lock()
	cur = s
	fns := make([]func(*Scheme), 0, len(listeners))
	for _, f := range listeners {
		fns = append(fns, f)
	}
	curMu.Unlock()
	for _, f := range fns {
		f(s)
	}
}

// OnChange registers fn to run after every Set (use it to request a
// redraw). The returned func unregisters it.
func OnChange(fn func(*Scheme)) (cancel func()) {
	curMu.Lock()
	id := nextID
	nextID++
	listeners[id] = fn
	curMu.Unlock()
	return func() {
		curMu.Lock()
		delete(listeners, id)
		curMu.Unlock()
	}
}

// BackgroundSource is the 终端背景 setting: what fills the terminal area
// inside the pane card. The pane's top/bottom fade bars must tint with the
// same color.
type BackgroundSource int

const (
	// BackgroundScheme (default) always uses the scheme's own Background,
	// in every mode and app appearance.
	BackgroundScheme BackgroundSource = iota
	// BackgroundCard always uses the app's pane card color (theme C.Pane.Bg).
	BackgroundCard
)

// String encodes the setting for storage: "scheme" or "card".
func (b BackgroundSource) String() string {
	if b == BackgroundCard {
		return "card"
	}
	return "scheme"
}

// ParseBackgroundSource decodes BackgroundSource.String(); anything unknown
// means BackgroundScheme.
func ParseBackgroundSource(v string) BackgroundSource {
	if v == "card" {
		return BackgroundCard
	}
	return BackgroundScheme
}

// TerminalBackground returns the color that fills the terminal area (and
// tints the pane fade bars): s.Background for BackgroundScheme, card for
// BackgroundCard. Pass theme.Current().Color.Surface.Terminal as card.
func TerminalBackground(s *Scheme, card color.NRGBA, src BackgroundSource) color.NRGBA {
	if src == BackgroundCard {
		return card
	}
	return s.Background
}

// CursorShape is the terminal cursor shape.
type CursorShape int

const (
	CursorBlock CursorShape = iota
	CursorBar
	CursorUnderline
)

// Cursor metrics belong to terminal rendering, independently of app controls.
const (
	CursorHeightPadding float32 = 3.5
	CursorRadius        float32 = 1
	CursorBottomInset   float32 = 1.5
	CursorBarWidth      float32 = 1.5
	CursorUnderlineSize float32 = 2
	CursorBlinkInterval         = 500 * time.Millisecond
)

// Prefs are terminal font/cursor preferences. They are not part of a
// scheme and do not change when the scheme changes.
type Prefs struct {
	FontFamily  []string // fallback chain
	FontSize    float32  // logical px
	LineHeight  float32  // logical px
	CursorShape CursorShape
	CursorBlink bool
	// Background is the 终端背景 option (default BackgroundScheme).
	Background BackgroundSource
	// BoldIsBright renders bold text in ANSI 0–7 with the bright 8–15
	// color (xterm behaviour).
	BoldIsBright bool
}

// The font picker and the website preview share these editing bounds.
// Imported preferences have a separate, wider validation range.
const (
	MinFontSize   = 9
	MaxFontSize   = 24
	FontStep      = 0.5
	MinLineRatio  = 1.2
	MaxLineHeight = 40
)

// LineHeightForFontSize preserves the default proportions until the user
// sets a custom line height.
func LineHeightForFontSize(size float32) float32 {
	p := DefaultPrefs()
	return float32(math.Round(float64(size) * float64(p.LineHeight) / float64(p.FontSize)))
}

// DefaultPrefs uses JetBrains Mono at 13px with a 19px line height.
func DefaultPrefs() Prefs {
	return Prefs{
		FontFamily:  []string{"JetBrains Mono", "Menlo", "monospace"},
		FontSize:    13,
		LineHeight:  19,
		CursorShape: CursorBlock,
		CursorBlink: true,
		Background:  BackgroundScheme,
	}
}

func pow(x, y float64) float64 { return math.Pow(x, y) }

// Licenses contains the complete notices distributed with the bundled schemes.
//
//go:embed LICENSES.md
var Licenses string
