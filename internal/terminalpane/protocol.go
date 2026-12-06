package terminalpane

import (
	"bytes"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type gridPoint struct {
	Tag int32
	_   uint32
	X   uint16
	_   uint16
	Y   uint32
	_   uint64
}
type gridRef struct {
	Size, Node uintptr
	X, Y       uint16
}
type nativeSelection struct {
	Size        uintptr
	Start, End  gridRef
	Rectangular bool
}
type selectFormat struct {
	Size         uintptr
	Emit         int32
	Unwrap, Trim bool
	Selection    uintptr
}
type screenFormat struct {
	Size                                                          uintptr
	Cursor, Style, Hyperlink, Protection, KittyKeyboard, Charsets bool
}
type formatExtra struct {
	Size                                              uintptr
	Palette, Modes, Region, Tabs, Directory, Keyboard bool
	Screen                                            screenFormat
}
type formatOptions struct {
	Size         uintptr
	Emit         int32
	Unwrap, Trim bool
	Extra        formatExtra
	Selection    uintptr
}
type selectionRange struct {
	Size        uintptr
	First, Last uint16
}
type modeValue struct {
	Mode    uint16
	Enabled bool
}
type mouseSize struct {
	Size                                                  uintptr
	Width, Height, CellW, CellH, Top, Bottom, Right, Left uint32
}
type mousePos struct{ X, Y float32 }
type colorReport struct {
	Rows, Cols   uint16
	CellW, CellH uint32
}

type protocolABI struct {
	setPointer                                       func(uintptr, int32, uintptr) int32
	point                                            func(uintptr, gridPoint, *gridRef) int32
	selectAll                                        func(uintptr, *nativeSelection) int32
	selectionText                                    func(uintptr, uintptr, selectFormat, **byte, *uintptr) int32
	newFormatter                                     func(uintptr, *uintptr, uintptr, formatOptions) int32
	format                                           func(uintptr, uintptr, **byte, *uintptr) int32
	freeFormatter                                    func(uintptr)
	free                                             func(uintptr, unsafe.Pointer, uintptr)
	newKey, newKeyEvent, newMouse, newMouseEvent     func(uintptr, *uintptr) int32
	freeKey, freeKeyEvent, freeMouse, freeMouseEvent func(uintptr)
	keySync, mouseSync                               func(uintptr, uintptr)
	keyAction, keyCode, mouseAction, mouseButton     func(uintptr, int32)
	keyMods, keyConsumed, mouseMods                  func(uintptr, uint16)
	keyRune                                          func(uintptr, uint32)
	keyText                                          func(uintptr, *byte, uintptr)
	mouseClear                                       func(uintptr)
	mousePosition                                    func(uintptr, mousePos)
	mouseOpt                                         func(uintptr, int32, unsafe.Pointer)
	keyEncode, mouseEncode                           func(uintptr, uintptr, *byte, uintptr, *uintptr) int32
	paste                                            func(*byte, uintptr, bool, *byte, uintptr, *uintptr) int32
}

func (a *abi) bindProtocol(h uintptr) error {
	p := &a.protocolABI
	for name, f := range map[string]any{
		"terminal_set": &p.setPointer, "terminal_grid_ref": &p.point, "terminal_select_all": &p.selectAll, "terminal_selection_format_alloc": &p.selectionText, "formatter_terminal_new": &p.newFormatter, "formatter_format_alloc": &p.format, "formatter_free": &p.freeFormatter, "free": &p.free,
		"key_encoder_new": &p.newKey, "key_event_new": &p.newKeyEvent, "key_encoder_free": &p.freeKey, "key_event_free": &p.freeKeyEvent, "key_encoder_setopt_from_terminal": &p.keySync, "key_event_set_action": &p.keyAction, "key_event_set_key": &p.keyCode, "key_event_set_mods": &p.keyMods, "key_event_set_consumed_mods": &p.keyConsumed, "key_event_set_unshifted_codepoint": &p.keyRune, "key_event_set_utf8": &p.keyText, "key_encoder_encode": &p.keyEncode,
		"mouse_encoder_new": &p.newMouse, "mouse_event_new": &p.newMouseEvent, "mouse_encoder_free": &p.freeMouse, "mouse_event_free": &p.freeMouseEvent, "mouse_encoder_setopt_from_terminal": &p.mouseSync, "mouse_encoder_setopt": &p.mouseOpt, "mouse_event_set_action": &p.mouseAction, "mouse_event_set_button": &p.mouseButton, "mouse_event_clear_button": &p.mouseClear, "mouse_event_set_mods": &p.mouseMods, "mouse_event_set_position": &p.mousePosition, "mouse_encoder_encode": &p.mouseEncode, "paste_encode": &p.paste,
	} {
		addr, err := symbol(h, "ghostty_"+name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(f, addr)
	}
	return nil
}

func (g *grid) mode(n uint16) bool {
	m := modeValue{Mode: n}
	return g.getTerm(g.term, 37, unsafe.Pointer(&m)) == 0 && m.Enabled
}
func (g *grid) alternate() bool {
	var v int32
	return g.getTerm(g.term, 6, unsafe.Pointer(&v)) == 0 && v == 1
}
func (g *grid) tracking() bool {
	var v bool
	return g.getTerm(g.term, 11, unsafe.Pointer(&v)) == 0 && v
}
func (g *grid) selected() string {
	var data *byte
	var n uintptr
	f := selectFormat{Size: unsafe.Sizeof(selectFormat{}), Unwrap: true, Trim: true}
	if g.selectionText(g.term, 0, f, &data, &n) != 0 || data == nil {
		return ""
	}
	defer g.free(0, unsafe.Pointer(data), n)
	return string(unsafe.Slice(data, n))
}
func (g *grid) formatScreen(vt, restore bool) []byte {
	o := formatOptions{Size: unsafe.Sizeof(formatOptions{}), Unwrap: !vt, Trim: !restore}
	o.Extra.Size = unsafe.Sizeof(o.Extra)
	o.Extra.Screen.Size = unsafe.Sizeof(o.Extra.Screen)
	if vt {
		o.Emit = 1
	}
	if restore {
		o.Extra.Modes = true
		o.Extra.Region = true
		o.Extra.Tabs = true
		o.Extra.Directory = true
		o.Extra.Keyboard = true
		o.Extra.Screen = screenFormat{unsafe.Sizeof(screenFormat{}), true, true, true, true, true, true}
	}
	var f uintptr
	if g.newFormatter(0, &f, g.term, o) != 0 {
		return nil
	}
	defer g.freeFormatter(f)
	var data *byte
	var n uintptr
	if g.format(f, 0, &data, &n) != 0 || data == nil {
		return nil
	}
	defer g.free(0, unsafe.Pointer(data), n)
	b := bytes.Clone(unsafe.Slice(data, n))
	if restore && !g.alternate() {
		bar, _ := g.scrollbar()
		var x, y uint16
		g.getTerm(g.term, 3, unsafe.Pointer(&x))
		g.getTerm(g.term, 4, unsafe.Pointer(&y))
		pos := bytes.LastIndex(b, fmt.Appendf(nil, "\x1b[%d;%dH", y+1, x+1))
		if pos >= 0 && bar.Total > bar.Len {
			missing := int(bar.Total) - bytes.Count(b[:pos], []byte("\r\n")) - 1
			if missing > 0 {
				padded := make([]byte, 0, len(b)+2*missing)
				padded = append(padded, b[:pos]...)
				padded = append(padded, bytes.Repeat([]byte("\r\n"), missing)...)
				b = append(padded, b[pos:]...)
			}
		}
	}
	return b
}

type encoders struct{ key, event, mouse, pointer uintptr }

func (g *grid) newInput() (encoders, error) {
	var e encoders
	for _, f := range []struct {
		fn  func(uintptr, *uintptr) int32
		dst *uintptr
	}{{g.newKey, &e.key}, {g.newKeyEvent, &e.event}, {g.newMouse, &e.mouse}, {g.newMouseEvent, &e.pointer}} {
		if err := nativeError(f.fn(0, f.dst)); err != nil {
			g.freeInput(e)
			return encoders{}, err
		}
	}
	one := true
	g.mouseOpt(e.mouse, 4, unsafe.Pointer(&one))
	return e, nil
}
func (g *grid) freeInput(e encoders) {
	if e.pointer != 0 {
		g.freeMouseEvent(e.pointer)
	}
	if e.mouse != 0 {
		g.freeMouse(e.mouse)
	}
	if e.event != 0 {
		g.freeKeyEvent(e.event)
	}
	if e.key != 0 {
		g.freeKey(e.key)
	}
}
func retryOutOfSpace(initial int, encode func(buf []byte, n *uintptr) int32) []byte {
	if initial < 1 {
		initial = 1
	}
	out := make([]byte, initial)
	var n uintptr
	rc := encode(out, &n)
	if rc == outOfSpace && n > 0 {
		out = make([]byte, n)
		rc = encode(out, &n)
	}
	if rc != 0 || n > uintptr(len(out)) {
		return nil
	}
	return out[:n]
}

func (g *grid) keyBytes(e encoders, action, code int32, mods, consumed uint16, base rune, text string) []byte {
	g.keySync(e.key, g.term)
	g.keyAction(e.event, action)
	g.keyCode(e.event, code)
	g.keyMods(e.event, mods)
	g.keyConsumed(e.event, consumed)
	g.keyRune(e.event, uint32(base))
	data := []byte(text)
	var pin runtime.Pinner
	defer pin.Unpin()
	if len(data) > 0 {
		pin.Pin(&data[0])
	}
	g.keyText(e.event, unsafe.SliceData(data), uintptr(len(data)))
	out := retryOutOfSpace(128+len(data), func(buf []byte, n *uintptr) int32 {
		return g.keyEncode(e.key, e.event, &buf[0], uintptr(len(buf)), n)
	})
	g.keyText(e.event, nil, 0)
	return out
}
func (g *grid) mouseBytes(e encoders, l Layout, scale float32, act, button int32, mods uint16, x, y float32, down bool) []byte {
	g.mouseSync(e.mouse, g.term)
	s := mouseSize{Size: unsafe.Sizeof(mouseSize{}), Width: uint32(l.CellWidth * float32(l.Columns) * scale), Height: uint32(l.LineHeight * float32(l.Rows) * scale), CellW: uint32(l.CellWidth * scale), CellH: uint32(l.LineHeight * scale)}
	g.mouseOpt(e.mouse, 2, unsafe.Pointer(&s))
	g.mouseOpt(e.mouse, 3, unsafe.Pointer(&down))
	g.mouseAction(e.pointer, act)
	if button == 0 {
		g.mouseClear(e.pointer)
	} else {
		g.mouseButton(e.pointer, button)
	}
	g.mouseMods(e.pointer, mods)
	g.mousePosition(e.pointer, mousePos{max(0, (x-l.Side)*scale), max(0, (y-l.GridTop)*scale)})
	var out [128]byte
	var n uintptr
	if g.mouseEncode(e.mouse, e.pointer, &out[0], uintptr(len(out)), &n) != 0 {
		return nil
	}
	return out[:n]
}
func (g *grid) pasteBytes(text string) []byte {
	data := []byte(text)
	if len(data) == 0 {
		return nil
	}
	bracketed := g.mode(2004)
	return retryOutOfSpace(len(data)+32, func(buf []byte, n *uintptr) int32 {
		return g.paste(&data[0], uintptr(len(data)), bracketed, &buf[0], uintptr(len(buf)), n)
	})
}

var callbackOwners sync.Map // native terminal handle -> owning session
var nativeCallbacks = sync.OnceValue(func() map[int32]uintptr {
	return map[int32]uintptr{
		1: purego.NewCallback(func(handle, _ uintptr, p *byte, n uintptr) uintptr {
			if v, ok := callbackOwners.Load(handle); ok && n > 0 {
				v.(*Terminal).queueWrite(unsafe.Slice(p, n))
			}
			return 0
		}),
		2: purego.NewCallback(func(handle, _ uintptr) uintptr {
			if v, ok := callbackOwners.Load(handle); ok {
				v.(*Terminal).bell = true
			}
			return 0
		}),
		6: purego.NewCallback(func(handle, _ uintptr, out *colorReport) uintptr {
			if v, ok := callbackOwners.Load(handle); ok {
				t := v.(*Terminal)
				*out = colorReport{uint16(t.g.rows), uint16(t.g.cols), uint32(t.cellPixelsX), uint32(t.cellPixelsY)}
				return 1
			}
			return 0
		}),
	}
})
