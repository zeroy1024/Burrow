package uikit

import (
	"image/color"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type KbdTone uint8

const (
	KbdKeycap KbdTone = iota
	KbdFlat
	KbdOnInk
	KbdOnAccent
	kbdOnDanger
)

type KbdProps struct {
	Tone     KbdTone
	FontSize float32
	Text     *color.NRGBA
}

// ShortcutDisplay uses the platform's command modifier and key labels.
func ShortcutDisplay(binding string) string {
	if runtime.GOOS == "darwin" {
		return strings.NewReplacer(
			"Cmd+", "⌘", "Shift+", "⇧", "Alt+", "⌥", "Ctrl+", "⌃", "Super+", "⌘",
			"Left", "←", "Right", "→", "Up", "↑", "Down", "↓",
		).Replace(binding)
	}
	if runtime.GOOS == "windows" {
		return strings.NewReplacer("Cmd+", "Ctrl+", "Super+", "Win+").Replace(binding)
	}
	return strings.ReplaceAll(binding, "Cmd+", "Ctrl+")
}

// ShortcutKeys splits a binding into one ShortcutDisplay label per key, for
// a keycap each.
func ShortcutKeys(binding string) []string {
	keys := strings.Split(binding, "+")
	last := len(keys) - 1
	for index, key := range keys[:last] {
		keys[index] = strings.TrimSuffix(ShortcutDisplay(key+"+"), "+")
	}
	keys[last] = ShortcutDisplay(keys[last])
	return keys
}

// Kbd is decorative. Flat hints add no padding or height to the original text.
func Kbd(c *ui.Context, keys string, props KbdProps) ui.Element {
	t := theme.Current()
	p := t.C.Kbd
	fontSize := props.FontSize
	if fontSize == 0 {
		fontSize = p.FontSize
	}
	text, background := p.Text, p.Bg
	switch props.Tone {
	case KbdOnInk:
		text, background = p.InkText, p.InkBg
	case KbdOnAccent:
		text, background = p.AccentText, p.AccentBg
	case kbdOnDanger:
		text, background = p.DangerText, p.DangerBg
	}
	if props.Text != nil {
		text = *props.Text
	}
	e := ui.Text(c, keys).FontSize(fontSize).TextColor(Color(text)).SingleLine().Role(ui.RoleNone).PassThrough()
	if props.Tone == KbdFlat {
		return e
	}
	e.Height(p.Height).MinWidth(p.MinWidth).Padding(0, p.PaddingX).Radius(p.Radius).Background(Color(background)).
		FixedLineHeight(p.Height).TextAlign(ui.Center)
	if props.Tone == KbdKeycap {
		e.Border(t.Size.Divider, Color(p.Border)).FixedLineHeight(p.Height - 2*t.Size.Divider)
	}
	return e
}
