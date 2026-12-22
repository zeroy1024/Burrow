package sshview

import (
	"image"
	"math"
	"runtime"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/domain/remote"
)

func (d *desktopView) position(x, y float32) (image.Point, bool) {
	r := d.frame
	if r.W <= 0 || r.H <= 0 || d.size.X == 0 || d.size.Y == 0 {
		return image.Point{}, false
	}
	fx, fy := (x-r.X)/r.W, (y-r.Y)/r.H
	return image.Pt(min(d.size.X-1, max(0, int(fx*float32(d.size.X)))), min(d.size.Y-1, max(0, int(fy*float32(d.size.Y))))), fx >= 0 && fx < 1 && fy >= 0 && fy < 1
}

func (d *desktopView) release() {
	d.panning = false
	d.scroll = ui.Point{}
	if d.touched && d.session.Send(remote.Input{Kind: remote.Release}) {
		d.touched = false
	}
	d.buttons = 0
	clear(d.held)
}

func desktopPanTrigger(e ui.InputEvent, goos string) bool {
	if e.Button == 2 {
		return true
	}
	if e.Button != 0 {
		return false
	}
	if goos == "darwin" {
		return e.Mods&ui.Super != 0
	}
	return e.Mods&(ui.Ctrl|ui.Alt) == ui.Ctrl|ui.Alt
}

func (d *desktopView) input(e ui.InputEvent, focused, readOnly bool) bool {
	if e.Canceled {
		d.release()
		return true
	}
	if d.mode == "actual" && e.Kind == ui.InputPointerDown && desktopPanTrigger(e, runtime.GOOS) {
		d.release()
		d.panning = true
		d.panButton = e.Button
		d.panStart = ui.Point{X: e.X - d.frame.X, Y: e.Y - d.frame.Y}
		return true
	}
	if d.panning {
		switch e.Kind {
		case ui.InputPointerDown:
			return true
		case ui.InputPointerMove:
			d.pan = ui.Point{X: e.X - d.panStart.X, Y: e.Y - d.panStart.Y}
			return true
		case ui.InputPointerUp:
			if e.Button == d.panButton {
				d.panning = false
			}
			return true
		}
	}
	if !focused || readOnly || !d.session.Policy().State().Active() {
		return false
	}
	switch e.Kind {
	case ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerUp, ui.InputScroll:
		d.pointer = ui.Point{X: e.X, Y: e.Y}
		p, inside := d.position(e.X, e.Y)
		if !inside && d.buttons == 0 {
			return false
		}
		switch e.Kind {
		case ui.InputPointerDown, ui.InputPointerUp:
			if e.Button < 0 || e.Button > 2 {
				return false
			}
			mask := [...]byte{1, 4, 2}[e.Button]
			if e.Kind == ui.InputPointerDown {
				if !inside {
					return false
				}
				d.buttons |= mask
				d.touched = true
			} else {
				if d.buttons&mask == 0 {
					return false
				}
				d.buttons &^= mask
			}
		case ui.InputScroll:
			d.wheel(&d.scroll.Y, e.DY, e.Precise, 8, 16, p)
			d.wheel(&d.scroll.X, e.DX, e.Precise, 32, 64, p)
			return true
		}
		return d.session.Send(remote.Input{Kind: remote.Pointer, X: p.X, Y: p.Y, Buttons: d.buttons})
	case ui.InputText:
		if d.session.RequiresScanCodes() {
			return true
		}
		if e.Mods&(ui.Super|ui.Ctrl|ui.Alt) != 0 {
			return false
		}
		return d.session.Send(remote.Input{Kind: remote.Text, Text: e.Text})
	case ui.InputKeyDown, ui.InputKeyUp:
		return d.key(e)
	}
	return false
}

func (d *desktopView) wheel(delta *float32, amount float32, precise bool, back, forward byte, p image.Point) {
	if amount == 0 {
		return
	}
	*delta += amount
	steps := int(*delta / 30)
	if !precise && steps == 0 {
		steps = int(math.Copysign(1, float64(amount)))
	}
	if !precise {
		*delta = 0
	} else {
		*delta -= float32(steps) * 30
	}
	mask := forward
	if steps < 0 {
		steps = -steps
		mask = back
	}
	for range min(steps, 12) {
		d.session.Send(remote.Input{Kind: remote.Pointer, X: p.X, Y: p.Y, Buttons: d.buttons | mask})
		d.session.Send(remote.Input{Kind: remote.Pointer, X: p.X, Y: p.Y, Buttons: d.buttons})
	}
}

// X11 keysym and IBM set 1 scan code. The high byte 0xE0 marks an extended
// scan. Printable characters normally arrive as a separate IME commit.
type keyPair struct {
	sym  uint32
	scan uint16
}

var desktopModifiers = map[ui.KeyCode]keyPair{
	ui.CodeControlLeft: {0xffe3, 0x1d}, ui.CodeControlRight: {0xffe4, 0xe01d},
	ui.CodeAltLeft: {0xffe9, 0x38}, ui.CodeAltRight: {0xffea, 0xe038},
	ui.CodeShiftLeft: {0xffe1, 0x2a}, ui.CodeShiftRight: {0xffe2, 0x36},
	ui.CodeCapsLock: {0xffe5, 0x3a}, ui.CodeNumpadEnter: {0xff8d, 0xe01c},
	ui.CodeNumLock: {0xff7f, 0x45}, ui.CodeScrollLock: {0xff14, 0x46},
}
var numpadKeys = map[ui.KeyCode]keyPair{
	ui.CodeNumpad0: {0xffb0, 0x52}, ui.CodeNumpad1: {0xffb1, 0x4f}, ui.CodeNumpad2: {0xffb2, 0x50},
	ui.CodeNumpad3: {0xffb3, 0x51}, ui.CodeNumpad4: {0xffb4, 0x4b}, ui.CodeNumpad5: {0xffb5, 0x4c},
	ui.CodeNumpad6: {0xffb6, 0x4d}, ui.CodeNumpad7: {0xffb7, 0x47}, ui.CodeNumpad8: {0xffb8, 0x48},
	ui.CodeNumpad9: {0xffb9, 0x49}, ui.CodeNumpadDecimal: {0xffae, 0x53}, ui.CodeNumpadDivide: {0xffaf, 0xe035},
	ui.CodeNumpadMultiply: {0xffaa, 0x37}, ui.CodeNumpadAdd: {0xffab, 0x4e}, ui.CodeNumpadSubtract: {0xffad, 0x4a},
}

var desktopKeys = map[ui.Key]keyPair{
	ui.KeyEscape: {0xff1b, 1}, ui.KeyEnter: {0xff0d, 0x1c}, ui.KeyBackspace: {0xff08, 14}, ui.KeyTab: {0xff09, 15},
	ui.KeyDelete: {0xffff, 0xe053}, ui.KeyInsert: {0xff63, 0xe052}, ui.KeyHome: {0xff50, 0xe047}, ui.KeyEnd: {0xff57, 0xe04f},
	ui.KeyPageUp: {0xff55, 0xe049}, ui.KeyPageDown: {0xff56, 0xe051}, ui.KeyContextMenu: {0xff67, 0xe05d},
	ui.KeyLeft: {0xff51, 0xe04b}, ui.KeyRight: {0xff53, 0xe04d}, ui.KeyDown: {0xff54, 0xe050}, ui.KeyUp: {0xff52, 0xe048},
	ui.KeySpace: {32, 57}, ui.KeyMinus: {45, 12}, ui.KeyEqual: {61, 13}, ui.KeyBracketLeft: {91, 26}, ui.KeyBracketRight: {93, 27},
	ui.KeySemicolon: {59, 39}, ui.KeyQuote: {39, 40}, ui.KeyBackquote: {96, 41}, ui.KeyBackslash: {92, 43},
	ui.KeyComma: {44, 51}, ui.KeyPeriod: {46, 52}, ui.KeySlash: {47, 53},
}

func desktopKey(k ui.Key) keyPair {
	switch {
	case k >= ui.KeyA && k <= ui.KeyZ:
		i := k - ui.KeyA
		return keyPair{'a' + uint32(i), [...]uint16{30, 48, 46, 32, 18, 33, 34, 35, 23, 36, 37, 38, 50, 49, 24, 25, 16, 19, 31, 20, 22, 47, 17, 45, 21, 44}[i]}
	case k >= ui.Key0 && k <= ui.Key9:
		i := k - ui.Key0
		return keyPair{'0' + uint32(i), uint16((i+9)%10 + 2)}
	case k >= ui.KeyF1 && k <= ui.KeyF12:
		i := k - ui.KeyF1
		return keyPair{0xffbe + uint32(i), [...]uint16{59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 87, 88}[i]}
	}
	return desktopKeys[k]
}

func (d *desktopView) key(e ui.InputEvent) bool {
	id := e.Code
	if id == ui.CodeUnknown {
		id = 0x100 + ui.KeyCode(e.Key)
	}
	if e.Kind == ui.InputKeyUp {
		if in, ok := d.held[id]; ok {
			delete(d.held, id)
			in.Down = false
			return d.session.Send(in)
		}
		return false
	}
	if e.Mods&ui.Super != 0 {
		return false
	}
	k, modifier := desktopModifiers[e.Code]
	scans := d.session.RequiresScanCodes()
	if !modifier && (scans || e.Mods&(ui.Ctrl|ui.Alt) != 0) {
		k, modifier = numpadKeys[e.Code]
	}
	if !modifier {
		k = desktopKey(e.Key)
		if physical := desktopKey(e.PhysicalKey); physical.scan != 0 {
			k.scan = physical.scan
			if k.sym == 0 {
				k.sym = physical.sym
			}
		}
		if k.sym == 0 {
			return false
		}
		if !scans && k.sym < 256 && e.Mods&(ui.Ctrl|ui.Alt) == 0 {
			return true
		}
	}
	if d.held == nil {
		d.held = make(map[ui.KeyCode]remote.Input)
	}
	in := remote.Input{Kind: remote.Key, Keysym: k.sym, Scan: k.scan, Down: true}
	d.held[id] = in
	d.touched = true
	return d.session.Send(in)
}

func (d *desktopView) secureAttention() {
	d.release()
	keys := [...]keyPair{desktopModifiers[ui.CodeControlLeft], desktopModifiers[ui.CodeAltLeft], desktopKeys[ui.KeyDelete]}
	for _, k := range keys {
		d.session.Send(remote.Input{Kind: remote.Key, Keysym: k.sym, Scan: k.scan, Down: true})
	}
	for i := len(keys) - 1; i >= 0; i-- {
		d.session.Send(remote.Input{Kind: remote.Key, Keysym: keys[i].sym, Scan: keys[i].scan})
	}
}
