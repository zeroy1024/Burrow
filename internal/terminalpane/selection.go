package terminalpane

import (
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

type selectionABI struct {
	newGesture       func(uintptr, *uintptr) int32
	freeGesture      func(uintptr, uintptr)
	newGestureEvent  func(uintptr, *uintptr, int32) int32
	freeGestureEvent func(uintptr)
	gestureSet       func(uintptr, int32, unsafe.Pointer) int32
	gestureApply     func(uintptr, uintptr, uintptr, *nativeSelection) int32
	hyperlink        func(*gridRef, *byte, uintptr, *uintptr) int32
}
type gesture struct {
	handle uintptr
	events [3]uintptr
}

func (g *grid) openGesture() error {
	if err := nativeError(g.newGesture(0, &g.selection.handle)); err != nil {
		return err
	}
	for i := range g.selection.events {
		if err := nativeError(g.newGestureEvent(0, &g.selection.events[i], int32(i))); err != nil {
			return err
		}
	}
	return nil
}
func (g *grid) closeGesture() {
	for _, e := range g.selection.events {
		if e != 0 {
			g.freeGestureEvent(e)
		}
	}
	if g.selection.handle != 0 {
		g.freeGesture(g.selection.handle, g.term)
	}
	g.selection = gesture{}
}
func (g *grid) refAt(x, y int) (ref gridRef, ok bool) {
	ref.Size = unsafe.Sizeof(ref)
	return ref, g.point(g.term, gridPoint{Tag: 2, X: uint16(x), Y: uint32(y)}, &ref) == 0
}
func (t *Terminal) selectAt(e ui.InputEvent, ref *gridRef) bool {
	g := t.g
	var typ int
	switch e.Kind {
	case ui.InputPointerDown:
		t.pressed = true
		typ = 0
	case ui.InputPointerMove:
		if !t.pressed {
			return false
		}
		typ = 2
	case ui.InputPointerUp:
		if !t.pressed {
			return false
		}
		t.pressed = false
		typ = 1
	}
	ev := g.selection.events[typ]
	g.gestureSet(ev, 0, unsafe.Pointer(ref))
	pos := [2]float64{float64(e.X * t.scale), float64(e.Y * t.scale)}
	if typ != 1 {
		g.gestureSet(ev, 1, unsafe.Pointer(&pos[0]))
	}
	switch typ {
	case 0:
		now := uint64(time.Now().UnixNano())
		interval := uint64(500 * time.Millisecond)
		distance := float64(5 * t.scale)
		g.gestureSet(ev, 3, unsafe.Pointer(&now))
		g.gestureSet(ev, 4, unsafe.Pointer(&interval))
		g.gestureSet(ev, 2, unsafe.Pointer(&distance))
	case 2:
		geometry := [4]uint32{uint32(g.cols), uint32(t.cellPixelsX), uint32(t.layout.Side * t.scale), uint32(t.layout.Height * t.scale)}
		rect := e.Mods&ui.Alt != 0
		g.gestureSet(ev, 8, unsafe.Pointer(&geometry[0]))
		g.gestureSet(ev, 7, unsafe.Pointer(&rect))
	}
	sel := nativeSelection{Size: unsafe.Sizeof(nativeSelection{})}
	rc := g.gestureApply(g.selection.handle, g.term, ev, &sel)
	if typ != 1 {
		if rc == 0 {
			g.setTerm(g.term, 21, unsafe.Pointer(&sel))
		} else if typ == 0 {
			g.setTerm(g.term, 21, nil)
		}
	}
	t.revision++
	return true
}
