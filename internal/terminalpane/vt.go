package terminalpane

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo/plugins/terminal"
)

// Public C ABI of the Ghostty revision pinned by the terminal plugin.
type scrollRequest struct {
	Tag     int32
	Padding int32
	Value   [2]uint64
}
type scrollRange struct{ Total, Offset, Len uint64 }
type rowID [2]uint64
type rgb struct{ R, G, B uint8 }
type styleColor struct {
	Tag   int32
	Pad   int32
	Value [8]byte
}
type cellStyle struct {
	Size                                                             uintptr
	FG, BG, UnderlineColor                                           styleColor
	Bold, Italic, Faint, Blink, Inverse, Invisible, Strike, Overline bool
	Underline                                                        int32
}
type frameColors struct {
	Size                           uintptr
	Background, Foreground, Cursor rgb
	HasCursor                      bool
	Palette                        [256]rgb
}
type frameCursor struct {
	Size                                  uintptr
	InView                                bool
	X, Y                                  uint16
	WideTail, Visible, Blinking, Password bool
	Shape                                 int32
}

const (
	outOfSpace int32 = -3 // GHOSTTY_OUT_OF_SPACE
	noValue    int32 = -4 // GHOSTTY_NO_VALUE
)

type abi struct {
	untilGround  func(uintptr, *byte, uintptr, *uintptr) int32
	trackPoint   func(uintptr, gridPoint, *uintptr) int32
	movePoint    func(uintptr, uintptr, gridPoint) int32
	trackedPoint func(uintptr, int32, unsafe.Pointer) int32
	freePoint    func(uintptr)
	refRow       func(*gridRef, *uint64) int32
	rowData      func(uint64, int32, unsafe.Pointer) int32
	selectionABI
	imageABI
	protocolABI
	newTerm                                               func(uintptr, *uintptr, uint16, uint16) int32
	newState, newIter, newCells                           func(uintptr, *uintptr) int32
	freeTerm, freeState, freeIter, freeCells              func(uintptr)
	setTerm, getTerm, setState, getState, getRow, getCell func(uintptr, int32, unsafe.Pointer) int32
	nextRow                                               func(uintptr) bool
	selectCell                                            func(uintptr, uint16) int32
	writeVT                                               func(uintptr, *byte, uintptr)
	resize                                                func(uintptr, uint16, uint16, uint32, uint32) int32
	scroll                                                func(uintptr, scrollRequest)
	begin                                                 func(uintptr, uintptr) int32
	end, clean                                            func(uintptr) int32
}

var loadABI = sync.OnceValues(func() (*abi, error) {
	// The upstream loader checks the native ABI manifest (including struct
	// sizes). The module also supplies the platform-specific bundled library.
	if err := terminal.Load(); err != nil {
		return nil, err
	}
	p, err := terminal.LibraryPath()
	if err != nil {
		return nil, err
	}
	h, err := openLibrary(p)
	if err != nil {
		return nil, err
	}
	a := &abi{}
	for name, dst := range map[string]any{
		"terminal_vt_write_until_ground": &a.untilGround,
		"terminal_grid_ref_track":        &a.trackPoint, "tracked_grid_ref_set": &a.movePoint, "tracked_grid_ref_point": &a.trackedPoint, "tracked_grid_ref_free": &a.freePoint, "grid_ref_row": &a.refRow,
		"row_get":               &a.rowData,
		"selection_gesture_new": &a.newGesture, "selection_gesture_free": &a.freeGesture, "selection_gesture_event_new": &a.newGestureEvent, "selection_gesture_event_free": &a.freeGestureEvent,
		"selection_gesture_event_set": &a.gestureSet, "selection_gesture_event": &a.gestureApply, "grid_ref_hyperlink_uri": &a.hyperlink,
		"kitty_graphics_get": &a.graphicsGet, "kitty_graphics_image": &a.imageByID, "kitty_graphics_image_get": &a.imageGet,
		"kitty_graphics_placement_iterator_new": &a.newPlacements, "kitty_graphics_placement_iterator_free": &a.freePlacements,
		"kitty_graphics_placement_next": &a.nextPlacement, "kitty_graphics_placement_get": &a.placementGet, "kitty_graphics_placement_render_info": &a.placementInfo,
		"terminal_new": &a.newTerm, "terminal_free": &a.freeTerm, "terminal_set": &a.setTerm, "terminal_get": &a.getTerm, "terminal_vt_write": &a.writeVT, "terminal_resize": &a.resize, "terminal_scroll_viewport": &a.scroll,
		"render_state_new": &a.newState, "render_state_free": &a.freeState, "render_state_set": &a.setState, "render_state_get": &a.getState,
		"render_state_begin_update": &a.begin, "render_state_end_update": &a.end, "render_state_clean": &a.clean,
		"render_state_row_iterator_new": &a.newIter, "render_state_row_iterator_free": &a.freeIter, "render_state_row_iterator_next": &a.nextRow, "render_state_row_get": &a.getRow,
		"render_state_row_cells_new": &a.newCells, "render_state_row_cells_free": &a.freeCells, "render_state_row_cells_select": &a.selectCell, "render_state_row_cells_get": &a.getCell,
	} {
		addr, err := symbol(h, "ghostty_"+name)
		if err != nil {
			return nil, fmt.Errorf("Ghostty %s: %w", name, err)
		}
		purego.RegisterFunc(dst, addr)
	}
	if err := a.bindProtocol(h); err != nil {
		return nil, err
	}
	return a, nil
})

func nativeError(rc int32) error {
	if rc != 0 {
		return fmt.Errorf("Ghostty VT returned %d", rc)
	}
	return nil
}

type grid struct {
	pageStart, outputStart uintptr
	selection              gesture
	*abi
	term, state, iterator, cells, placementsIt uintptr
	cols, rows                                 int
}

func newGrid(cols, rows int) (*grid, error) {
	if cols <= 0 || cols > 65535 || rows <= 0 || rows > 65535 {
		return nil, errors.New("invalid terminal dimensions")
	}
	a, err := loadABI()
	if err != nil {
		return nil, err
	}
	g := &grid{abi: a, cols: cols, rows: rows}
	err = nativeError(g.newTerm(0, &g.term, uint16(cols), uint16(rows)))
	if err != nil {
		return nil, err
	}
	for _, resource := range []struct {
		new    func(uintptr, *uintptr) int32
		handle *uintptr
	}{{a.newState, &g.state}, {a.newIter, &g.iterator}, {a.newCells, &g.cells}, {a.newPlacements, &g.placementsIt}} {
		if err := nativeError(resource.new(0, resource.handle)); err != nil {
			g.close()
			return nil, err
		}
	}
	if err := g.openGesture(); err != nil {
		g.close()
		return nil, err
	}
	imageLimit := uint64(320 << 20)
	if err := nativeError(g.setTerm(g.term, 15, unsafe.Pointer(&imageLimit))); err != nil {
		g.close()
		return nil, err
	}
	limit := uintptr(10 << 20)
	if err := nativeError(g.setTerm(g.term, 27, unsafe.Pointer(&limit))); err != nil {
		g.close()
		return nil, err
	}
	return g, nil
}
func (g *grid) close() {
	if g.pageStart != 0 {
		g.freePoint(g.pageStart)
		g.pageStart = 0
	}
	if g.outputStart != 0 {
		g.freePoint(g.outputStart)
		g.outputStart = 0
	}
	g.closeGesture()
	if g.placementsIt != 0 {
		g.freePlacements(g.placementsIt)
		g.placementsIt = 0
	}
	if g.cells != 0 {
		g.freeCells(g.cells)
	}
	if g.iterator != 0 {
		g.freeIter(g.iterator)
	}
	if g.state != 0 {
		g.freeState(g.state)
	}
	if g.term != 0 {
		g.freeTerm(g.term)
	}
	g.cells, g.iterator, g.state, g.term = 0, 0, 0, 0
}
func (g *grid) write(b []byte) {
	if len(b) > 0 {
		g.writeVT(g.term, &b[0], uintptr(len(b)))
	}
}
func (g *grid) scrollbar() (scrollRange, error) {
	var s scrollRange
	err := nativeError(g.getTerm(g.term, 9, unsafe.Pointer(&s)))
	return s, err
}
func (g *grid) at(row int) {
	g.scroll(g.term, scrollRequest{Tag: 3, Value: [2]uint64{uint64(max(0, row))}})
}
func (g *grid) setOverscan(above, below uint16) error {
	req := [2]uint16{above, below}
	return nativeError(g.setState(g.state, 1, unsafe.Pointer(&req)))
}
