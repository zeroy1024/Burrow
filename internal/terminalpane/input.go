package terminalpane

import (
	"math"
	"runtime"
	"time"
	"unsafe"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type physicalKey struct {
	code int32
	base rune
}
type pendingKey struct {
	physicalKey
	mods         ui.Modifiers
	action       int32
	taken, local bool
}

// GhosttyKey uses physical key positions; text events carry the characters
// actually committed by the active keyboard layout or input method.
var specialKeys = map[ui.Key]physicalKey{
	ui.KeyBackquote: {1, '`'}, ui.KeyBackslash: {2, '\\'}, ui.KeyBracketLeft: {3, '['}, ui.KeyBracketRight: {4, ']'}, ui.KeyComma: {5, ','}, ui.KeyEqual: {16, '='},
	ui.KeyMinus: {46, '-'}, ui.KeyPeriod: {47, '.'}, ui.KeyQuote: {48, '\''}, ui.KeySemicolon: {49, ';'}, ui.KeySlash: {50, '/'},
	ui.KeyBackspace: {53, 0}, ui.KeyContextMenu: {55, 0}, ui.KeyEnter: {58, '\r'}, ui.KeySpace: {63, ' '}, ui.KeyTab: {64, '\t'},
	ui.KeyDelete: {68, 0}, ui.KeyEnd: {69, 0}, ui.KeyHome: {71, 0}, ui.KeyInsert: {72, 0}, ui.KeyPageDown: {73, 0}, ui.KeyPageUp: {74, 0},
	ui.KeyDown: {75, 0}, ui.KeyLeft: {76, 0}, ui.KeyRight: {77, 0}, ui.KeyUp: {78, 0}, ui.KeyEscape: {120, 0},
}

func keyFor(key ui.Key) physicalKey {
	switch {
	case key >= ui.KeyA && key <= ui.KeyZ:
		i := key - ui.KeyA
		return physicalKey{20 + int32(i), 'a' + rune(i)}
	case key >= ui.Key0 && key <= ui.Key9:
		i := key - ui.Key0
		return physicalKey{6 + int32(i), '0' + rune(i)}
	case key >= ui.KeyF1 && key <= ui.KeyF12:
		return physicalKey{121 + int32(key-ui.KeyF1), 0}
	}
	return specialKeys[key]
}
func (t *Terminal) typeBytes(b []byte) {
	if len(b) == 0 {
		return
	}
	t.bottom()
	t.lag = 0
	t.startBlink = time.Now()
	t.typingUntil = t.startBlink.Add(120 * time.Millisecond)
	t.g.setTerm(t.g.term, 21, nil)
	t.revision++
	t.queueWrite(b)
}
func (t *Terminal) command(s ui.Services, name string) bool {
	switch name {
	case "copy":
		if copied := t.g.selected(); copied != "" {
			s.WriteClipboard(copied)
		}
	case "paste":
		t.typeBytes(t.g.pasteBytes(s.ReadClipboard()))
	case "selectAll":
		sel := nativeSelection{Size: unsafe.Sizeof(nativeSelection{})}
		if t.g.selectAll(t.g.term, &sel) == 0 {
			t.g.setTerm(t.g.term, 21, unsafe.Pointer(&sel))
			t.revision++
		}
	default:
		return false
	}
	return true
}
func (t *Terminal) keyDown(e ui.InputEvent, s ui.Services) bool {
	k := keyFor(e.Key)
	t.pending = pendingKey{}
	if t.shortcut(e, s) {
		t.pending = pendingKey{physicalKey: k, taken: true, local: true}
		return true
	}
	if e.Mods&ui.Super != 0 || k.code == 0 {
		return false
	}
	action := int32(1)
	if e.Repeat {
		action = 2
	}
	if k.base >= ' ' && (e.Mods&(ui.Ctrl|ui.Alt) == 0 || (runtime.GOOS == "darwin" && e.Mods&ui.Ctrl == 0 && !t.opts.OptionAsAlt) || (runtime.GOOS == "windows" && e.Mods&(ui.Ctrl|ui.Alt) == ui.Ctrl|ui.Alt)) {
		t.pending = pendingKey{physicalKey: k, mods: e.Mods, action: action}
		return true
	}
	if t.preedit != "" {
		return false
	}
	typed := ""
	if e.Mods&ui.Alt != 0 && e.Mods&ui.Ctrl == 0 && k.base >= ' ' {
		typed = string(k.base)
	}
	data := t.g.keyBytes(t.input, action, k.code, uint16(e.Mods), 0, k.base, typed)
	if len(data) == 0 && e.Mods == ui.Ctrl {
		switch e.Key {
		case ui.KeyI:
			data = []byte{'\t'}
		case ui.KeyM:
			data = []byte{'\r'}
		case ui.KeyBracketLeft:
			data = []byte{27}
		}
	}
	t.typeBytes(data)
	t.pending.taken = true
	return true
}
func (t *Terminal) event(e ui.InputEvent, s ui.Services) bool {
	if e.Kind == ui.InputKeyDown && t.opts.OnKey != nil && t.opts.OnKey(e.Mods, e.Key) {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	switch e.Kind {
	case ui.InputKeyDown:
		return t.keyDown(e, s)
	case ui.InputKeyUp:
		if t.pending.taken && (t.pending.code == 0 || t.pending.code == keyFor(e.Key).code) {
			local := t.pending.local
			t.pending = pendingKey{}
			if local {
				return true
			}
		}
		k := keyFor(e.Key)
		if k.code == 0 || t.preedit != "" || e.Mods&ui.Super != 0 {
			return false
		}
		t.queueWrite(t.g.keyBytes(t.input, 0, k.code, uint16(e.Mods), 0, k.base, ""))
	case ui.InputText:
		k := t.pending
		t.pending = pendingKey{}
		t.preedit = ""
		if !k.taken && e.Text != "" {
			data := []byte(e.Text)
			if k.code != 0 {
				if b := t.g.keyBytes(t.input, k.action, k.code, uint16(k.mods), uint16(k.mods&(ui.Alt|ui.Shift)), k.base, e.Text); len(b) > 0 {
					data = b
				}
			}
			t.typeBytes(data)
		}
	case ui.InputCompose:
		t.pending = pendingKey{}
		t.preedit, t.preeditCaret = e.Text, e.Caret
		t.bottom()
		t.lag = 0
	case ui.InputCommand:
		return t.command(s, e.Text)
	case ui.InputScroll, ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove:
		return t.pointer(e, s)
	default:
		return false
	}
	return true
}
func (t *Terminal) pointer(e ui.InputEvent, services ui.Services) bool {
	if t.layout.Rows == 0 {
		return false
	}
	bar, err := t.g.scrollbar()
	if err != nil {
		t.report(err)
		return false
	}
	l := t.viewLayout(bar)
	pos := t.position(bar)
	sb := t.scrollbar(bar)
	if e.Kind == ui.InputPointerDown && e.Button == 0 && t.overScrollbar(e.X, e.Y) && sb.Scrolls() {
		start, h := sb.Thumb()
		t.barGrip = e.Y - start
		if t.barGrip < 0 || t.barGrip > h {
			t.barGrip = h / 2
		}
		t.dragBar = true
	}
	if t.dragBar && (e.Kind == ui.InputPointerDown || e.Kind == ui.InputPointerMove || e.Kind == ui.InputPointerUp) {
		offset := sb.OffsetAt(e.Y - t.barGrip)
		if offset >= sb.Content-sb.View {
			t.scrollTo(math.Inf(1))
		} else {
			t.scrollTo(float64(offset) / float64(l.LineHeight))
		}
		if e.Kind == ui.InputPointerUp {
			t.dragBar = false
		}
		return true
	}
	track := t.follow && t.g.tracking() && e.Mods&ui.Shift == 0
	if e.Kind == ui.InputScroll {
		zoomMod := ui.Ctrl
		if runtime.GOOS == "darwin" {
			zoomMod = ui.Super
		}
		if e.Mods == zoomMod && e.DY != 0 {
			action := terminal.ActionDecreaseFontSize
			if e.DY < 0 {
				action = terminal.ActionIncreaseFontSize
			}
			t.zoom(action)
			return true
		}
		if track || (t.follow && t.g.alternate() && t.g.mode(1007) && e.Mods&ui.Shift == 0) {
			if e.DY == 0 {
				return false
			}
			button, key := int32(5), ui.KeyDown
			if e.DY < 0 {
				button, key = 4, ui.KeyUp
			}
			count := max(1, int(math.Round(math.Abs(float64(e.DY/l.LineHeight)))))
			for range count {
				if track {
					t.queueWrite(t.g.mouseBytes(t.input, l, t.scale, 0, button, uint16(e.Mods), e.X, e.Y, false))
				} else {
					k := keyFor(key)
					t.queueWrite(t.g.keyBytes(t.input, 1, k.code, 0, 0, 0, ""))
				}
			}
		} else {
			if e.DY == 0 || (t.follow && e.DY > 0) {
				return true
			}
			if t.follow {
				pos -= t.lag + t.outputDistance(bar)
			} // Hand off the displayed position once, on leaving live output.
			t.scrollTo(pos + float64(e.DY/l.LineHeight))
		}
		return true
	}
	// Once pressed, keep the same recipient through release even when Shift
	// changes. A hover without a press can still follow the current mode.
	remote := t.remotePressed
	if e.Kind == ui.InputPointerDown || (e.Kind == ui.InputPointerMove && e.Button < 0 && !t.pressed) {
		remote = track
	}
	if remote {
		act := int32(2)
		btn := int32(e.Button + 1)
		switch e.Kind {
		case ui.InputPointerDown:
			t.remotePressed = true
			act = 0
		case ui.InputPointerUp:
			t.remotePressed = false
			act = 1
		default:
			if !t.remotePressed {
				btn = 0
			}
		}
		t.queueWrite(t.g.mouseBytes(t.input, l, t.scale, act, btn, uint16(e.Mods), e.X, e.Y, t.remotePressed))
		return true
	}
	if e.Button != 0 && e.Kind != ui.InputPointerMove {
		return false
	}
	if top := t.pageClip().topAt(e.X); e.Y < top {
		if !t.pressed {
			return false
		}
		e.Y = top
	}
	x := max(0, min(l.Columns-1, int(math.Floor(float64((e.X-l.Side)/l.CellWidth)))))
	y := max(0, min(int(bar.Total)-1, int(bar.Offset)+int(math.Floor(float64((e.Y-l.GridTop)/l.LineHeight)))))
	ref, ok := t.g.refAt(x, y)
	if !ok || e.Canceled {
		t.pressed = false
		return false
	}
	linkMod := ui.Ctrl
	if runtime.GOOS == "darwin" {
		linkMod = ui.Super
	}
	if e.Kind == ui.InputPointerDown && e.Mods == linkMod {
		if link := t.linkAt(&ref, x, y); link != "" {
			services.OpenURL(link)
			return true
		}
	}
	return t.selectAt(e, &ref)
}
