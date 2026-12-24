package vt

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/domain/remote"
)

type streamSize struct{ cols, rows int }
type outbound struct {
	epoch  uint64
	data   []byte
	resize streamSize
	user   bool
}

// Terminal owns exactly one VT and one SSH stream. The render state is a
// frame of that VT; scrolling the view never resizes the remote PTY.
type Terminal struct {
	policy                   *remote.Policy
	clearPending             bool
	erase                    eraseObserver
	outputPending            bool
	mu                       sync.Mutex
	g                        *grid
	input                    encoders
	opts                     terminal.Options
	useSelectionText         bool
	wake                     func()
	done                     chan struct{}
	closeOnce                sync.Once
	closed, ended, bell      bool
	follow                   bool
	fraction                 float64
	cellPixelsX, cellPixelsY int
	revision                 uint64
	lastRevision             uint64
	viewportRevision         uint64 // Last revision containing only viewport moves since a refresh.
	visible                  frame
	layout                   Layout
	scale, baseline          float32
	paint                    rowPainter
	font                     ui.Font
	requestedHeight          float32
	startBlink               time.Time
	focused                  bool
	preedit                  string
	preeditCaret             int
	inputOwner               uint64
	pressed                  bool
	heldKeys                 map[ghosttyKey]pendingKey
	remoteButtons            uint32
	lastPointer              ui.Point
	dragBar                  bool
	barGrip                  float32
	barSeen                  time.Time
	barBack                  float64
	barLit                   bool
	barInk                   scrollbarInk
	lag, slideDistance       float64
	animatedAt, typingUntil  time.Time
	pending                  pendingKey
	lastError                error
	writeMu                  sync.Mutex
	writeReady               *sync.Cond
	out                      []outbound
	outBytes                 int
	onWriteDrop              func()
	dropNotified             bool
	stopped                  bool
}

func cursorShapeCode(style terminal.CursorStyle) (cursorVisualStyle, bool) {
	switch style {
	case terminal.CursorBlock:
		return cursorStyleBlock, true
	case terminal.CursorBar:
		return cursorStyleBar, true
	case terminal.CursorUnderline:
		return cursorStyleUnderline, true
	default:
		return 0, false
	}
}

func New(opts terminal.Options, cols, rows int, wake func()) (*Terminal, error) {
	return newTerminal(opts, cols, rows, wake, nil, false)
}

// NewWithPalette receives a fully resolved Burrow scheme. Missing fields have
// already been filled by the parser, so even a zero-alpha color is intentional.
func NewWithPalette(opts terminal.Options, cols, rows int, wake func(), extended map[int]color.NRGBA) (*Terminal, error) {
	return newTerminal(opts, cols, rows, wake, extended, true)
}

func newTerminal(opts terminal.Options, cols, rows int, wake func(), extended map[int]color.NRGBA, explicit bool) (*Terminal, error) {
	if opts.Conn == nil || opts.Theme == nil {
		return nil, errors.New("an SSH stream and terminal theme are required")
	}
	shape, ok := cursorShapeCode(opts.Cursor)
	if !ok {
		return nil, errors.New("invalid cursor style")
	}
	if wake == nil {
		wake = func() {}
	}
	g, err := newGrid(cols, rows)
	if err != nil {
		return nil, err
	}
	input, err := g.newInput()
	if err != nil {
		g.close()
		return nil, err
	}
	t := &Terminal{g: g, input: input, opts: opts, wake: wake, done: make(chan struct{}), follow: true, cellPixelsX: 8, cellPixelsY: 16, revision: 1}
	if managed, ok := opts.Conn.(interface{ Policy() *remote.Policy }); ok {
		t.policy = managed.Policy()
	}
	t.writeReady = sync.NewCond(&t.writeMu)
	callbackOwners.Store(g.term, t)
	for n, p := range nativeCallbacks() {
		if err := nativeError(g.setPointer(g.term, n, p)); err != nil {
			callbackOwners.Delete(g.term)
			g.freeInput(input)
			g.close()
			return nil, err
		}
	}
	blink := !opts.NoBlink
	g.setTerm(g.term, termOptDefaultCursorStyle, unsafe.Pointer(&shape))
	g.setTerm(g.term, termOptDefaultCursorBlink, unsafe.Pointer(&blink))
	cluster := modeValue{Mode: modeGraphemeCluster, Enabled: true}
	g.setTerm(g.term, termOptModeDefault, unsafe.Pointer(&cluster))
	t.theme(opts.Theme, extended, explicit)
	t.setFont(opts.Font)
	go t.writeLoop()
	go t.readLoop()
	return t, nil
}
func face(f terminal.Font) (ui.Font, float32) {
	font := ui.Font{Family: f.Family, Size: f.Size, Features: strings.Join(f.Features, ",")}
	m := font.Metrics()
	height := m.Ascent + m.Descent + m.LineGap
	if f.LineHeight > 0 {
		height *= f.LineHeight
	}
	return font, height
}

// Measure uses the native font metrics before requesting the initial SSH PTY.
func Measure(w, h, header, footer, side float32, f terminal.Font, scale float32) Layout {
	font, height := face(f)
	cw, ch, _ := fontGrid(font, height, scale)
	return NewLayout(w, h, header, footer, side, cw, ch)
}
func (t *Terminal) setFont(f terminal.Font) {
	t.opts.Font = f
	t.font, t.requestedHeight = face(f)
	t.layout = Layout{}
	t.paint = rowPainter{}
	t.revision++
}
func (t *Terminal) SetFont(f terminal.Font) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.setFont(f)
	}
}

func (t *Terminal) theme(th *terminal.Theme, extended map[int]color.NRGBA, explicit bool) {
	resolved := *th
	if !explicit {
		// Unresolved MyGo themes use zero values to request native defaults.
		if resolved.Cursor.A == 0 {
			resolved.Cursor = resolved.Foreground
		}
		if resolved.CursorText.A == 0 {
			resolved.CursorText = resolved.Background
		}
		if resolved.Selection.A == 0 {
			resolved.Selection = resolved.Foreground.Alpha(.33)
		}
	}
	t.useSelectionText = explicit || resolved.SelectionText.A != 0
	t.opts.Theme = &resolved
	toRGB := func(c ui.Color) rgb { return rgb{c.R, c.G, c.B} }
	fg, bg, cur := toRGB(th.Foreground), toRGB(th.Background), toRGB(resolved.Cursor)
	g := t.g
	g.setTerm(g.term, termOptColorForeground, unsafe.Pointer(&fg))
	g.setTerm(g.term, termOptColorBackground, unsafe.Pointer(&bg))
	g.setTerm(g.term, termOptColorCursor, unsafe.Pointer(&cur))
	var pal [256]rgb
	scheme := termtheme.Scheme{Extended: extended}
	// Ghostty reports RGB. Retain the configured inks only for themes that
	// need an alpha channel, keeping the ordinary opaque rendering path cheap.
	inks := cellInks{foreground: th.Foreground}
	copy(inks.palette[:], th.Palette[:])
	needsAlpha := th.Foreground.A != 255
	for i := range pal {
		if i >= len(th.Palette) {
			c := scheme.Color(i)
			inks.palette[i] = ui.Color{R: c.R, G: c.G, B: c.B, A: c.A}
		}
		pal[i] = toRGB(inks.palette[i])
		needsAlpha = needsAlpha || inks.palette[i].A != 255
	}
	g.inks = nil
	if explicit && needsAlpha {
		g.inks = &inks
	}
	g.setTerm(g.term, termOptColorPalette, unsafe.Pointer(&pal[0]))
	t.paint.rows = nil
	t.revision++
}

// PaneBackground prepares the frame used by ViewOnBackground. The pane
// backdrop and its text must both use that frame, even when SSH output arrives
// between building the scene and painting it.
func (t *Terminal) PaneBackground(now time.Time, reduceMotion bool) ui.Color {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.layout.Rows == 0 {
		return t.opts.Theme.Background
	}
	t.refresh(now, reduceMotion)
	return t.backgroundColor(t.visible.colors.Background)
}

// PreviewBackground reads the last frame without changing the frame currently
// shared by the pane's text and chrome.
func (t *Terminal) PreviewBackground() ui.Color {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.visible.rows) == 0 {
		return t.opts.Theme.Background
	}
	return t.backgroundColor(t.visible.colors.Background)
}

func (t *Terminal) backgroundColor(current rgb) ui.Color {
	return configuredColor(current, t.opts.Theme.Background)
}

func (t *Terminal) SetTheme(th *terminal.Theme) {
	t.setTheme(th, nil, false)
}

func (t *Terminal) SetThemeWithPalette(th *terminal.Theme, extended map[int]color.NRGBA) {
	t.setTheme(th, extended, true)
}

func (t *Terminal) setTheme(th *terminal.Theme, extended map[int]color.NRGBA, explicit bool) {
	if th == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.theme(th, extended, explicit)
	}
}

// SetCursor updates the terminal's default cursor shape and blink state.
func (t *Terminal) SetCursor(style terminal.CursorStyle, blink bool) {
	shape, ok := cursorShapeCode(style)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.g.setTerm(t.g.term, termOptDefaultCursorStyle, unsafe.Pointer(&shape))
	t.g.setTerm(t.g.term, termOptDefaultCursorBlink, unsafe.Pointer(&blink))
	t.opts.Cursor = style
	t.opts.NoBlink = !blink
	t.revision++
}
func (t *Terminal) Feed(b []byte) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.report(t.erase.write(t, b))
	t.revision++
	visible := t.inputOwner != 0
	bell := t.bell
	t.bell = false
	t.mu.Unlock()
	if bell && t.opts.OnBell != nil {
		t.opts.OnBell()
	}
	if visible {
		t.wake()
	}
}
func (t *Terminal) readLoop() {
	buf := make([]byte, 64<<10)
	for {
		n, err := t.opts.Conn.Read(buf)
		if n > 0 {
			t.Feed(buf[:n])
		}
		if err != nil {
			break
		}
	}
	t.mu.Lock()
	if !t.closed {
		t.g.write([]byte("\r\n\x1b[0;2m[Disconnected]\x1b[0m"))
		t.revision++
	}
	t.ended = true
	t.mu.Unlock()
	t.stopWrites()
	close(t.done)
	t.wake()
	if fn := t.opts.OnExit; fn != nil {
		fn(0)
	}
}
func (t *Terminal) stopWrites() {
	t.writeMu.Lock()
	t.stopped = true
	t.out = nil
	t.outBytes = 0
	t.dropNotified = false
	t.writeReady.Broadcast()
	t.writeMu.Unlock()
}

// SetOnWriteDrop registers a callback invoked when explicit user input is
// dropped because the outbound SSH write queue reached maxTerminalOutboundBytes.
func (t *Terminal) SetOnWriteDrop(fn func()) {
	t.writeMu.Lock()
	t.onWriteDrop = fn
	t.writeMu.Unlock()
}

const maxTerminalOutboundBytes = 4 << 20

func (t *Terminal) queueWrite(b []byte) {
	if len(b) != 0 {
		t.enqueue(outbound{data: bytes.Clone(b)})
	}
}
func (t *Terminal) queueUserWrite(b []byte) {
	if len(b) != 0 {
		t.enqueue(outbound{data: bytes.Clone(b), user: true})
	}
}
func (t *Terminal) enqueue(m outbound) {
	if t.policy != nil && len(m.data) > 0 {
		state := t.policy.State()
		if !state.Active() {
			return
		}
		m.epoch = state.Epoch
	}
	var notifyDrop func()
	t.writeMu.Lock()
	if !t.stopped {
		// Consecutive resizes without intervening input can share the latest size.
		if n := len(t.out); m.resize.cols > 0 && n > 0 && t.out[n-1].resize.cols > 0 {
			t.out[n-1] = m
			t.writeReady.Signal()
		} else if len(m.data) > 0 && t.outBytes+len(m.data) > maxTerminalOutboundBytes {
			// Drop overflowed outbound bursts (e.g. remote VT query amplification
			// under SSH receive-window backpressure) rather than exhausting memory.
			// Surface feedback when explicit user input cannot be queued.
			if m.user && t.onWriteDrop != nil {
				if len(t.out) == 0 || !t.dropNotified {
					if len(t.out) > 0 {
						t.dropNotified = true
					}
					notifyDrop = t.onWriteDrop
				}
			}
		} else {
			t.outBytes += len(m.data)
			t.out = append(t.out, m)
			t.writeReady.Signal()
		}
	}
	t.writeMu.Unlock()
	if notifyDrop != nil {
		notifyDrop()
	}
}
func (t *Terminal) writeLoop() {
	defer t.stopWrites()
	for {
		t.writeMu.Lock()
		for !t.stopped && len(t.out) == 0 {
			t.writeReady.Wait()
		}
		if t.stopped {
			t.writeMu.Unlock()
			return
		}
		q := t.out
		t.out = nil
		t.outBytes = 0
		t.dropNotified = false
		t.writeMu.Unlock()
		for _, m := range q {
			var err error
			if m.resize.cols > 0 {
				if c, ok := t.opts.Conn.(interface{ Resize(int, int) error }); ok {
					err = c.Resize(m.resize.cols, m.resize.rows)
				}
			} else {
				if t.policy != nil {
					state := t.policy.State()
					if !state.Active() || state.Epoch != m.epoch {
						continue
					}
				}
				var n int
				n, err = t.opts.Conn.Write(m.data)
				if err == nil && n != len(m.data) {
					err = io.ErrShortWrite
				}
			}
			if err != nil {
				t.mu.Lock()
				t.report(err)
				t.mu.Unlock()
				return
			}
		}
	}
}
func (t *Terminal) Close() error {
	var err error
	t.closeOnce.Do(func() {
		t.stopWrites()
		err = t.opts.Conn.Close()
		t.mu.Lock()
		defer t.mu.Unlock()
		t.closed = true
		t.visible = frame{}
		t.paint = rowPainter{}
		callbackOwners.Delete(t.g.term)
		t.g.freeInput(t.input)
		t.g.close()
	})
	return err
}
func (t *Terminal) Done() <-chan struct{} { return t.done }
func (t *Terminal) Size() (int, int)      { t.mu.Lock(); defer t.mu.Unlock(); return t.g.cols, t.g.rows }
func (t *Terminal) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return ""
	}
	return string(t.g.formatScreen(false, false))
}

// Snapshot describes the active grid replayed by an independent drag preview.
type Snapshot struct {
	Data          []byte
	Font          terminal.Font
	Columns, Rows int
	TopInset      float32
}

func (t *Terminal) Snapshot() (Snapshot, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return Snapshot{}, io.ErrClosedPipe
	}
	bar, err := t.g.scrollbar()
	if err != nil {
		return Snapshot{}, err
	}
	page, _, err := t.g.locate(&t.g.pageStart)
	if err != nil {
		return Snapshot{}, err
	}
	font := t.opts.Font
	font.Size = t.font.Size
	return Snapshot{
		Data: t.g.formatScreen(true, true), Font: font, Columns: t.g.cols, Rows: t.g.rows,
		TopInset: TopInset(t.layout.Header, t.layout.Side) + t.layout.visibleHistoryHeight(bar.Total-bar.Len, page.Y),
	}, nil
}
func (t *Terminal) History() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.g.alternate() {
		return nil
	}
	h := t.g.formatScreen(true, false)
	return append(bytes.TrimRight(h, "\r\n"), '\r', '\n')
}

// Err reports a local renderer or transport failure after Done closes.
func (t *Terminal) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastError
}
func (t *Terminal) report(err error) {
	if err == nil || t.closed || t.lastError != nil {
		return
	}
	t.lastError = err
	// Closing the stream wakes the reader and runs the normal session-exit
	// path. A transport close must not hold the renderer's mutex.
	go t.opts.Conn.Close()
}

const (
	maxGridDimension = 4096
	maxGridCells     = 1 << 20
)

func (t *Terminal) updateLayout(w, h, header, footer, side, scale float32) bool {
	l := t.layout
	if l.Width == w && l.Height == h && l.Header == header && l.Footer == footer && l.Side == side && t.scale == scale {
		return false
	}
	cw, ch, baseline := l.CellWidth, l.LineHeight, t.baseline
	if cw == 0 || t.scale != scale {
		cw, ch, baseline = fontGrid(t.font, t.requestedHeight, scale)
	}
	l = NewLayout(w, h, header, footer, side, cw, ch)
	// The native grid allocates for both dimensions, so bound their product too.
	cols := min(max(l.Columns, 1), maxGridDimension)
	rows := min(max(l.Rows, 1), maxGridDimension, maxGridCells/cols)
	l.Columns, l.Rows = cols, rows
	resized := t.g.cols != cols || t.g.rows != rows
	x := max(1, int(math.Round(float64(cw*scale))))
	y := max(1, int(math.Round(float64(ch*scale))))
	if resized || t.cellPixelsX != x || t.cellPixelsY != y {
		protect, err := t.g.protectPageOnResize(cols, rows)
		if err != nil {
			t.report(err)
			return false
		}
		if protect {
			pull := false
			if err := nativeError(t.g.setTerm(t.g.term, termOptResizePullScrollback, unsafe.Pointer(&pull))); err != nil {
				t.report(err)
				return false
			}
			defer func() {
				t.report(nativeError(t.g.setTerm(t.g.term, termOptResizePullScrollback, nil)))
			}()
		}
		if err := nativeError(t.g.resize(t.g.term, uint16(cols), uint16(rows), uint32(x), uint32(y))); err != nil {
			t.report(err)
			return false
		}
		t.g.cols, t.g.rows = cols, rows
		t.cellPixelsX, t.cellPixelsY = x, y
		if resized {
			t.enqueue(outbound{resize: streamSize{cols, rows}})
		}
	}
	t.layout, t.scale, t.baseline = l, scale, baseline
	t.visible = frame{}
	t.paint = rowPainter{}
	t.g.releaseKittyBytes()
	t.resetSlide()
	t.revision++
	return true
}

// Before the page scrolls, whole rows start at the body top. Once a
// preceding row exists, its trailing pixels occupy the spare height.
func (t *Terminal) livePosition(tail uint64) float64 {
	if t.layout.Rows == 0 {
		return float64(tail)
	}
	return float64(tail) - float64(t.layout.visibleHistoryHeight(tail, t.visible.pageStart.Y))/float64(t.layout.LineHeight)
}

func (t *Terminal) position(s scrollRange) float64 {
	last := t.livePosition(s.Total - s.Len)
	if t.follow {
		return last
	}
	return min(last, float64(s.Offset)+t.fraction)
}

// Project drawing and input from the same actual VT viewport. While the
// user reads history its position stays anchored as live output fills up.
func (t *Terminal) viewLayout(s scrollRange) Layout {
	l := t.layout
	l.GridTop += float32(float64(s.Offset)-t.position(s)+t.lag) * l.LineHeight
	return l
}

func (t *Terminal) scrollTo(p float64) {
	bar, err := t.g.scrollbar()
	if err != nil {
		t.report(err)
		return
	}
	last := t.livePosition(bar.Total - bar.Len)
	p = min(last, max(0, p))
	t.resetSlide()
	wasFollowing := t.follow
	t.follow = p == last
	if t.follow {
		t.fraction = 0
		t.g.scroll(t.g.term, scrollRequest{Tag: scrollViewportBottom})
	} else {
		base := int(p)
		t.fraction = p - float64(base)
		// Motion within a row is a paint offset. The VT viewport and its
		// copied cells only need updating when crossing a row boundary.
		if !wasFollowing && uint64(base) == bar.Offset {
			return
		}
		t.g.at(base)
	}
	viewportOnly := t.lastRevision == t.revision || t.viewportRevision == t.revision
	t.revision++
	if viewportOnly {
		t.viewportRevision = t.revision
	}
}
func (t *Terminal) bottom() {
	if !t.follow {
		t.scrollTo(math.Inf(1))
	}
}

type abi struct {
	untilGround  func(uintptr, *byte, uintptr, *uintptr) int32
	trackPoint   func(uintptr, gridPoint, *uintptr) int32
	movePoint    func(uintptr, uintptr, gridPoint) int32
	trackedPoint func(uintptr, pointTag, unsafe.Pointer) int32
	freePoint    func(uintptr)
	refRow       func(*gridRef, *uint64) int32
	rowDataPtr   uintptr
	selectionABI
	imageABI
	protocolABI
	newTerm                                  func(uintptr, *uintptr, uint16, uint16) int32
	newState, newIter, newCells              func(uintptr, *uintptr) int32
	freeTerm, freeState, freeIter, freeCells func(uintptr)
	setTerm                                  func(uintptr, termOption, unsafe.Pointer) int32
	getTerm                                  func(uintptr, termQuery, unsafe.Pointer) int32
	setState                                 func(uintptr, renderStateOption, unsafe.Pointer) int32
	getState                                 func(uintptr, renderStateKey, unsafe.Pointer) int32
	getRowPtr                                uintptr
	getCellPtr                               uintptr
	nextRowPtr                               uintptr
	selectCellPtr                            uintptr
	writeVT                                  func(uintptr, *byte, uintptr)
	resize                                   func(uintptr, uint16, uint16, uint32, uint32) int32
	scroll                                   func(uintptr, scrollRequest)
	begin                                    func(uintptr, uintptr) int32
	end, clean                               func(uintptr) int32
}

// Hot-path VT row/cell accessors invoke C symbols directly through purego.SyscallN
// using grid-owned argument storage so neither purego.RegisterFunc reflection nor
// variadic []uintptr slices allocate per cell.
func (g *grid) nextRow(iter uintptr) bool {
	g.scratch.args[0] = iter
	r1, _, _ := purego.SyscallN(g.nextRowPtr, g.scratch.args[:1]...)
	return byte(r1) != 0
}

func (g *grid) getRow(iter uintptr, key renderRowKey, out unsafe.Pointer) int32 {
	// Pinning out in heap-owned g.scratch.out forces escape analysis to keep
	// out off the goroutine stack (immune to stack growth across SyscallN) and
	// keeps it reachable for GC until cleared after the call.
	g.scratch.out = out
	g.scratch.args[0] = iter
	g.scratch.args[1] = uintptr(key)
	g.scratch.args[2] = uintptr(out)
	r1, _, _ := purego.SyscallN(g.getRowPtr, g.scratch.args[:3]...)
	g.scratch.out = nil
	return int32(r1)
}

func (g *grid) rowData(raw uint64, key rowDataKey, out unsafe.Pointer) int32 {
	g.scratch.out = out
	g.scratch.args[0] = uintptr(raw)
	g.scratch.args[1] = uintptr(key)
	g.scratch.args[2] = uintptr(out)
	r1, _, _ := purego.SyscallN(g.rowDataPtr, g.scratch.args[:3]...)
	g.scratch.out = nil
	return int32(r1)
}

func (g *grid) selectCell(cells uintptr, x uint16) int32 {
	g.scratch.args[0] = cells
	g.scratch.args[1] = uintptr(x)
	r1, _, _ := purego.SyscallN(g.selectCellPtr, g.scratch.args[:2]...)
	return int32(r1)
}

func (g *grid) getCell(cells uintptr, key renderCellKey, out unsafe.Pointer) int32 {
	g.scratch.out = out
	g.scratch.args[0] = cells
	g.scratch.args[1] = uintptr(key)
	g.scratch.args[2] = uintptr(out)
	r1, _, _ := purego.SyscallN(g.getCellPtr, g.scratch.args[:3]...)
	g.scratch.out = nil
	return int32(r1)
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
		"selection_gesture_new": &a.newGesture, "selection_gesture_free": &a.freeGesture, "selection_gesture_event_new": &a.newGestureEvent, "selection_gesture_event_free": &a.freeGestureEvent,
		"selection_gesture_event_set": &a.gestureSet, "selection_gesture_event": &a.gestureApply, "grid_ref_hyperlink_uri": &a.hyperlink,
		"kitty_graphics_get": &a.graphicsGet, "kitty_graphics_image": &a.imageByID, "kitty_graphics_image_get": &a.imageGet,
		"kitty_graphics_placement_iterator_new": &a.newPlacements, "kitty_graphics_placement_iterator_free": &a.freePlacements,
		"kitty_graphics_placement_next": &a.nextPlacement, "kitty_graphics_placement_get": &a.placementGet, "kitty_graphics_placement_render_info": &a.placementInfo,
		"terminal_new": &a.newTerm, "terminal_free": &a.freeTerm, "terminal_set": &a.setTerm, "terminal_get": &a.getTerm, "terminal_vt_write": &a.writeVT, "terminal_resize": &a.resize, "terminal_scroll_viewport": &a.scroll,
		"render_state_new": &a.newState, "render_state_free": &a.freeState, "render_state_set": &a.setState, "render_state_get": &a.getState,
		"render_state_begin_update": &a.begin, "render_state_end_update": &a.end, "render_state_clean": &a.clean,
		"render_state_row_iterator_new": &a.newIter, "render_state_row_iterator_free": &a.freeIter,
		"render_state_row_cells_new": &a.newCells, "render_state_row_cells_free": &a.freeCells,
	} {
		addr, err := symbol(h, "ghostty_"+name)
		if err != nil {
			return nil, fmt.Errorf("Ghostty %s: %w", name, err)
		}
		purego.RegisterFunc(dst, addr)
	}
	for name, dst := range map[string]*uintptr{
		"row_get":                        &a.rowDataPtr,
		"render_state_row_iterator_next": &a.nextRowPtr,
		"render_state_row_get":           &a.getRowPtr,
		"render_state_row_cells_select":  &a.selectCellPtr,
		"render_state_row_cells_get":     &a.getCellPtr,
	} {
		addr, err := symbol(h, "ghostty_"+name)
		if err != nil {
			return nil, fmt.Errorf("Ghostty %s: %w", name, err)
		}
		*dst = addr
	}
	if err := a.bindProtocol(h); err != nil {
		return nil, err
	}
	return a, nil
})

func nativeError(rc int32) error {
	if rc != abiSuccess {
		return fmt.Errorf("Ghostty VT returned %d", rc)
	}
	return nil
}

type grid struct {
	pageStart, outputStart uintptr
	selection              gesture
	inks                   *cellInks
	*abi
	term, state, iterator, cells, placementsIt uintptr
	cols, rows                                 int
	kittyBytes                                 uint64
	kittyBudget                                *kittyBudget
	scratch                                    rowCellScratch
}

func newGrid(cols, rows int) (*grid, error) {
	if cols <= 0 || cols > maxGridDimension || rows <= 0 || rows > maxGridDimension || rows > maxGridCells/cols {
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
	imageLimit := uint64(64 << 20)
	if err := nativeError(g.setTerm(g.term, termOptKittyImageStorageLimit, unsafe.Pointer(&imageLimit))); err != nil {
		g.close()
		return nil, err
	}
	limit := uintptr(10 << 20)
	if err := nativeError(g.setTerm(g.term, termOptScrollbackMaxBytes, unsafe.Pointer(&limit))); err != nil {
		g.close()
		return nil, err
	}
	return g, nil
}
func (g *grid) close() {
	g.releaseKittyBytes()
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
	err := nativeError(g.getTerm(g.term, termQueryScrollbar, unsafe.Pointer(&s)))
	return s, err
}
func (g *grid) at(row int) {
	g.scroll(g.term, scrollRequest{Tag: scrollViewportRow, Value: [2]uint64{uint64(max(0, row))}})
}
func (g *grid) setOverscan(above, below uint16) error {
	req := overscanRequest{Above: above, Below: below}
	return nativeError(g.setState(g.state, renderStateOptOverscan, unsafe.Pointer(&req)))
}

type protocolABI struct {
	setPointer                                       func(uintptr, callbackKey, uintptr) int32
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
	keyAction                                        func(uintptr, keyAction)
	keyCode                                          func(uintptr, ghosttyKey)
	mouseAction                                      func(uintptr, mouseAction)
	mouseButton                                      func(uintptr, mouseButton)
	keyMods, keyConsumed, mouseMods                  func(uintptr, uint16)
	keyRune                                          func(uintptr, uint32)
	keyText                                          func(uintptr, *byte, uintptr)
	mouseClear                                       func(uintptr)
	mousePosition                                    func(uintptr, mousePos)
	mouseOpt                                         func(uintptr, mouseOptKey, unsafe.Pointer)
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

func (g *grid) mode(n terminalMode) bool {
	m := modeValue{Mode: n}
	return g.getTerm(g.term, termQueryMode, unsafe.Pointer(&m)) == abiSuccess && m.Enabled
}
func (g *grid) alternate() bool {
	var v termScreen
	return g.getTerm(g.term, termQueryActiveScreen, unsafe.Pointer(&v)) == abiSuccess && v == termScreenAlternate
}
func (g *grid) tracking() bool {
	var v bool
	return g.getTerm(g.term, termQueryMouseTracking, unsafe.Pointer(&v)) == abiSuccess && v
}
func (g *grid) selected() string {
	var data *byte
	var n uintptr
	f := selectFormat{Size: unsafe.Sizeof(selectFormat{}), Emit: formatterPlain, Unwrap: true, Trim: true}
	if g.selectionText(g.term, 0, f, &data, &n) != abiSuccess || data == nil {
		return ""
	}
	defer g.free(0, unsafe.Pointer(data), n)
	return string(unsafe.Slice(data, n))
}
func (g *grid) formatScreen(vt, restore bool) []byte {
	o := formatOptions{Size: unsafe.Sizeof(formatOptions{}), Emit: formatterPlain, Unwrap: !vt, Trim: !restore}
	o.Extra.Size = unsafe.Sizeof(o.Extra)
	o.Extra.Screen.Size = unsafe.Sizeof(o.Extra.Screen)
	if vt {
		o.Emit = formatterVT
	}
	if restore {
		// Drag previews replay indexed cells in a fresh terminal. Keep both
		// imported palette entries and OSC 4 overrides out of saved history.
		o.Extra.Palette = true
		o.Extra.Modes = true
		o.Extra.Region = true
		o.Extra.Tabs = true
		o.Extra.Directory = true
		o.Extra.Keyboard = true
		o.Extra.Screen = screenFormat{unsafe.Sizeof(screenFormat{}), true, true, true, true, true, true}
	}
	var f uintptr
	if g.newFormatter(0, &f, g.term, o) != abiSuccess {
		return nil
	}
	defer g.freeFormatter(f)
	var data *byte
	var n uintptr
	if g.format(f, 0, &data, &n) != abiSuccess || data == nil {
		return nil
	}
	defer g.free(0, unsafe.Pointer(data), n)
	b := bytes.Clone(unsafe.Slice(data, n))
	if restore && !g.alternate() {
		bar, _ := g.scrollbar()
		x, y := g.cursorPosition()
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
	g.mouseOpt(e.mouse, mouseOptTrackLastCell, unsafe.Pointer(&one))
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
	if rc != abiSuccess || n > uintptr(len(out)) {
		return nil
	}
	return out[:n]
}

func (g *grid) keyBytes(e encoders, action keyAction, code ghosttyKey, mods, consumed uint16, base rune, text string) []byte {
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
func (g *grid) mouseBytes(e encoders, l Layout, scale float32, act mouseAction, button mouseButton, mods uint16, x, y float32, down bool) []byte {
	g.mouseSync(e.mouse, g.term)
	s := mouseSize{Size: unsafe.Sizeof(mouseSize{}), Width: uint32(l.CellWidth * float32(l.Columns) * scale), Height: uint32(l.LineHeight * float32(l.Rows) * scale), CellW: uint32(l.CellWidth * scale), CellH: uint32(l.LineHeight * scale)}
	g.mouseOpt(e.mouse, mouseOptSize, unsafe.Pointer(&s))
	g.mouseOpt(e.mouse, mouseOptAnyButtonPressed, unsafe.Pointer(&down))
	g.mouseAction(e.pointer, act)
	if button == mouseButtonUnknown {
		g.mouseClear(e.pointer)
	} else {
		g.mouseButton(e.pointer, button)
	}
	g.mouseMods(e.pointer, mods)
	g.mousePosition(e.pointer, mousePos{max(0, (x-l.Side)*scale), max(0, (y-l.GridTop)*scale)})
	var out [128]byte
	var n uintptr
	if g.mouseEncode(e.mouse, e.pointer, &out[0], uintptr(len(out)), &n) != abiSuccess {
		return nil
	}
	return out[:n]
}
func (g *grid) pasteBytes(text string) []byte {
	data := []byte(text)
	if len(data) == 0 {
		return nil
	}
	bracketed := g.mode(modeBracketedPaste)
	return retryOutOfSpace(len(data)+32, func(buf []byte, n *uintptr) int32 {
		return g.paste(&data[0], uintptr(len(data)), bracketed, &buf[0], uintptr(len(buf)), n)
	})
}

var callbackOwners sync.Map // native terminal handle -> owning session
var nativeCallbacks = sync.OnceValue(func() map[callbackKey]uintptr {
	return map[callbackKey]uintptr{
		callbackWritePTY: purego.NewCallback(func(handle, _ uintptr, p *byte, n uintptr) uintptr {
			if v, ok := callbackOwners.Load(handle); ok && n > 0 {
				v.(*Terminal).queueWrite(unsafe.Slice(p, n))
			}
			return 0
		}),
		callbackBell: purego.NewCallback(func(handle, _ uintptr) uintptr {
			if v, ok := callbackOwners.Load(handle); ok {
				v.(*Terminal).bell = true
			}
			return 0
		}),
		callbackSize: purego.NewCallback(func(handle, _ uintptr, out *colorReport) uintptr {
			if v, ok := callbackOwners.Load(handle); ok {
				t := v.(*Terminal)
				*out = colorReport{uint16(t.g.rows), uint16(t.g.cols), uint32(t.cellPixelsX), uint32(t.cellPixelsY)}
				return 1
			}
			return 0
		}),
	}
})

type imageABI struct {
	graphicsGet    func(uintptr, kittyGraphicsKey, unsafe.Pointer) int32
	imageGet       func(uintptr, kittyImageKey, unsafe.Pointer) int32
	placementGet   func(uintptr, kittyPlacementKey, unsafe.Pointer) int32
	imageByID      func(uintptr, uint32) uintptr
	newPlacements  func(uintptr, *uintptr) int32
	freePlacements func(uintptr)
	nextPlacement  func(uintptr) bool
	placementInfo  func(uintptr, uintptr, uintptr, *placementInfo) int32
}

const (
	maxKittyImageSide   = 8192
	maxKittyPaneBytes   = 128 << 20
	maxKittyGlobalBytes = 256 << 20
)

// kittyBudget caps decoded Kitty RGBA bitmaps across all open terminal panes.
type kittyBudget struct {
	mu    sync.Mutex
	used  uint64
	limit uint64
}

func (b *kittyBudget) tryReserve(bytes uint64) bool {
	if bytes == 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if bytes > b.limit || b.used > b.limit-bytes {
		return false
	}
	b.used += bytes
	return true
}

func (b *kittyBudget) release(bytes uint64) {
	if bytes == 0 {
		return
	}
	b.mu.Lock()
	if bytes >= b.used {
		b.used = 0
	} else {
		b.used -= bytes
	}
	b.mu.Unlock()
}

func (b *kittyBudget) usedBytes() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

var globalKittyBudget = kittyBudget{limit: maxKittyGlobalBytes}

func (g *grid) budget() *kittyBudget {
	if g.kittyBudget != nil {
		return g.kittyBudget
	}
	return &globalKittyBudget
}

func (g *grid) releaseKittyBytes() {
	if g.kittyBytes == 0 {
		return
	}
	g.budget().release(g.kittyBytes)
	g.kittyBytes = 0
}

type picture struct {
	bitmap     *ui.Bitmap
	generation uint64
	bytes      uint64
}
type placement struct {
	*picture
	src    ui.Rect
	info   placementInfo
	dx, dy uint32
	z      int32
}

func (g *grid) placements(cache map[uint32]*picture, rows []screenRow, l Layout, scale float32) ([]placement, map[uint32]*picture) {
	var store uintptr
	if g.getTerm(g.term, termQueryKittyGraphics, unsafe.Pointer(&store)) != abiSuccess || store == 0 {
		g.releaseKittyBytes()
		return nil, nil
	}
	if g.graphicsGet(store, kittyGraphicsPlacementIterator, unsafe.Pointer(&g.placementsIt)) != abiSuccess {
		g.releaseKittyBytes()
		return nil, nil
	}
	type pendingPlacement struct {
		imageID     uint32
		placementID uint32
		virtual     bool
		p           placement
	}
	type pendingImage struct {
		id  uint32
		img uintptr
		gen uint64
	}
	var pending []pendingPlacement
	var orderedImages []pendingImage
	var seenImages map[uint32]struct{}
	for g.nextPlacement(g.placementsIt) {
		var id uint32
		g.placementGet(g.placementsIt, kittyPlacementImageID, unsafe.Pointer(&id))
		img := g.imageByID(store, id)
		if img == 0 {
			continue
		}
		p := placement{info: placementInfo{Size: unsafe.Sizeof(placementInfo{})}}
		var virtual bool
		g.placementGet(g.placementsIt, kittyPlacementIsVirtual, unsafe.Pointer(&virtual))
		if !virtual {
			if g.placementInfo(g.placementsIt, img, g.term, &p.info) != abiSuccess || !p.info.Visible ||
				p.info.Width == 0 || p.info.Height == 0 || p.info.W == 0 || p.info.H == 0 {
				continue
			}
			p.src = ui.Rect{X: float32(p.info.X), Y: float32(p.info.Y), W: float32(p.info.W), H: float32(p.info.H)}
		}
		var gen uint64
		g.imageGet(img, kittyImageGeneration, unsafe.Pointer(&gen))
		g.placementGet(g.placementsIt, kittyPlacementXOffset, unsafe.Pointer(&p.dx))
		g.placementGet(g.placementsIt, kittyPlacementYOffset, unsafe.Pointer(&p.dy))
		g.placementGet(g.placementsIt, kittyPlacementZ, unsafe.Pointer(&p.z))
		var placementID uint32
		if virtual {
			g.placementGet(g.placementsIt, kittyPlacementID, unsafe.Pointer(&placementID))
			g.placementGet(g.placementsIt, kittyPlacementColumns, unsafe.Pointer(&p.info.Columns))
			g.placementGet(g.placementsIt, kittyPlacementRows, unsafe.Pointer(&p.info.Rows))
		}
		pending = append(pending, pendingPlacement{imageID: id, placementID: placementID, virtual: virtual, p: p})
		if _, seen := seenImages[id]; !seen {
			if seenImages == nil {
				seenImages = make(map[uint32]struct{})
			}
			seenImages[id] = struct{}{}
			orderedImages = append(orderedImages, pendingImage{id: id, img: img, gen: gen})
		}
	}
	if len(pending) == 0 {
		g.releaseKittyBytes()
		return nil, nil
	}

	// Reclaim bytes from dropped or stale cached bitmaps before decoding new
	// ones so in-place image updates do not false-fail under a tight budget.
	var current map[uint32]*picture
	var usedBytes uint64
	var toDecode []pendingImage
	for _, item := range orderedImages {
		if cached := cache[item.id]; cached != nil && cached.generation == item.gen {
			if usedBytes+cached.bytes <= maxKittyPaneBytes {
				if current == nil {
					current = make(map[uint32]*picture, len(orderedImages))
				}
				current[item.id] = cached
				usedBytes += cached.bytes
			}
			continue
		}
		toDecode = append(toDecode, item)
	}
	if g.kittyBytes > usedBytes {
		g.budget().release(g.kittyBytes - usedBytes)
		g.kittyBytes = usedBytes
	}
	for _, item := range toDecode {
		if usedBytes >= maxKittyPaneBytes {
			break
		}
		bitmap, decodedBytes := g.bitmap(item.img, maxKittyPaneBytes-usedBytes)
		if bitmap == nil {
			continue
		}
		if current == nil {
			current = make(map[uint32]*picture, len(orderedImages))
		}
		current[item.id] = &picture{bitmap: bitmap, generation: item.gen, bytes: decodedBytes}
		usedBytes += decodedBytes
		g.kittyBytes += decodedBytes
	}

	var placements []placement
	type imageKey struct{ id, placement uint32 }
	var virtuals map[imageKey]placement
	for _, entry := range pending {
		pic := current[entry.imageID]
		if pic == nil {
			continue
		}
		p := entry.p
		p.picture = pic
		if entry.virtual {
			if virtuals == nil {
				virtuals = make(map[imageKey]placement)
			}
			virtuals[imageKey{entry.imageID, entry.placementID}] = p
		} else {
			placements = append(placements, p)
		}
	}
	if len(virtuals) > 0 {
		for _, row := range rows {
			var prev virtualCell
			last := -2
			for _, cell := range row.cells {
				v, ok := placeholderCell(cell, prev, cell.column == last+1)
				if !ok {
					continue
				}
				prev, last = v, cell.column
				pl, ok := virtuals[imageKey{v.image, v.placement}]
				if !ok && v.placement == 0 {
					best := uint32(0xffffffff)
					for k, p := range virtuals {
						if k.id == v.image && k.placement <= best {
							pl, best, ok = p, k.placement, true
						}
					}
				}
				if ok {
					if tile, ok := pl.placeholderTile(v, cell.column, row.y, l, scale); ok {
						placements = append(placements, tile)
					}
				}
			}
		}
	}
	slices.SortStableFunc(placements, func(a, b placement) int { return cmp.Compare(a.z, b.z) })
	return placements, current
}
func (g *grid) bitmap(img uintptr, maxBytes uint64) (*ui.Bitmap, uint64) {
	var w, h uint32
	var format kittyImageFormat
	var ptr *byte
	var length uintptr
	for _, v := range []struct {
		key kittyImageKey
		out unsafe.Pointer
	}{
		{kittyImageWidth, unsafe.Pointer(&w)},
		{kittyImageHeight, unsafe.Pointer(&h)},
		{kittyImageFormatKey, unsafe.Pointer(&format)},
		{kittyImageDataPtr, unsafe.Pointer(&ptr)},
		{kittyImageDataLen, unsafe.Pointer(&length)},
	} {
		if g.imageGet(img, v.key, v.out) != abiSuccess {
			return nil, 0
		}
	}
	var channels uint64
	switch format {
	case kittyFormatRGB:
		channels = 3
	case kittyFormatRGBA:
		channels = 4
	case kittyFormatGrayAlpha:
		channels = 2
	case kittyFormatGray:
		channels = 1
	}
	if channels == 0 || ptr == nil || w == 0 || h == 0 || w > maxKittyImageSide || h > maxKittyImageSide {
		return nil, 0
	}
	pixels := uint64(w) * uint64(h)
	decodedBytes := pixels * 4
	// Never size a Go allocation from an incomplete, oversized, or inconsistent native image.
	if pixels > uint64(length)/channels || decodedBytes > maxBytes || !g.budget().tryReserve(decodedBytes) {
		return nil, 0
	}
	raw := unsafe.Slice(ptr, int(pixels*channels))
	dst := image.NewNRGBA(image.Rect(0, 0, int(w), int(h)))
	if channels == 4 {
		copy(dst.Pix, raw)
	} else {
		for i := 0; i < int(pixels); i++ {
			off := i * int(channels)
			v := raw[off]
			r, g, b, a := v, v, v, byte(255)
			if channels == 3 {
				g, b = raw[off+1], raw[off+2]
			} else if channels == 2 {
				a = raw[off+1]
			}
			j := 4 * i
			dst.Pix[j], dst.Pix[j+1], dst.Pix[j+2], dst.Pix[j+3] = r, g, b, a
		}
	}
	return ui.NewBitmap(dst), decodedBytes
}
func (t *Terminal) paintPictures(p *ui.Painter, r ui.Rect, lineY func(int) float32, layer int) {
	if t.scale <= 0 {
		return
	}
	for _, pl := range t.visible.pictures {
		z := 1
		if pl.z < 0 {
			z = 0
		}
		if pl.z < -(1 << 30) {
			z = -1
		}
		if z != layer {
			continue
		}
		info := pl.info
		dst := ui.Rect{X: r.X + t.layout.Side + float32(info.Col)*t.layout.CellWidth + float32(pl.dx)/t.scale, Y: lineY(int(info.Row)) + float32(pl.dy)/t.scale, W: float32(info.Width) / t.scale, H: float32(info.Height) / t.scale}
		if dst.Y+dst.H <= r.Y || dst.Y >= r.Y+r.H {
			continue
		}
		p.ImageRegion(pl.bitmap, pl.src, dst, ui.ImageOptions{})
	}
}

// eraseObserver identifies complete ED and DECSTBM instructions in the VT byte stream.
// Ghostty still consumes every byte and owns the cursor, screens and history.
type eraseObserver struct {
	state        escapeState
	private      bool
	intermediate byte
	params       [2]int
	paramCount   int
	marginTop    int
	marginBottom int
}

type escapeState uint8

const (
	ground escapeState = iota
	escape
	csiStart
	csiParameter
	csiTrailing
)

// ESC starts a new escape sequence even inside a control string. Printable
// payloads, including "[2J" in titles or graphics data, pass through unchanged.
func (o *eraseObserver) write(t *Terminal, data []byte) error {
	g := t.g
	start := 0
	if len(data) == 0 {
		return nil
	}
	if t.clearPending {
		// Inserting a local scroll into a partial SSH escape or UTF-8 character
		// would cancel that sequence. Let Ghostty finish exactly its prefix first.
		var consumed uintptr
		rc := g.untilGround(g.term, &data[0], uintptr(len(data)), &consumed)
		if rc == noValue {
			return nil
		}
		if err := nativeError(rc); err != nil {
			return err
		}
		t.clearPending = false
		o.state = ground
		if !g.alternate() {
			t.clearLocal()
		}
		data = data[consumed:]
	}
	if err := t.trackOutput(); err != nil {
		return err
	}
	for i := 0; i < len(data); i++ {
		if o.state == ground {
			n := bytes.IndexByte(data[i:], 0x1b)
			if n < 0 {
				break
			}
			i += n
		}
		b := data[i]
		switch {
		case b == 0x1b:
			o.state = escape
			continue
		case b == 0x18 || b == 0x1a:
			o.state = ground
			continue
		case b < 0x20 || b == 0x7f:
			continue
		case o.state == escape && b == '[':
			o.state = csiStart
			o.private = false
			o.intermediate = 0
			o.params = [2]int{}
			o.paramCount = 0
			continue
		case o.state == escape && b == 'c':
			o.marginTop, o.marginBottom = 0, 0
			o.state = ground
			continue
		case o.state == csiStart && (b == '?' || b == '>' || b == '<' || b == '='):
			o.private = true
			o.state = csiParameter
			continue
		}
		params := o.state == csiStart || o.state == csiParameter
		switch {
		case params && b >= '0' && b <= '9':
			o.state = csiParameter
			idx := min(o.paramCount, 1)
			if o.params[idx] < 100000 {
				o.params[idx] = o.params[idx]*10 + int(b-'0')
			}
		case params && b == ';':
			o.state = csiParameter
			o.paramCount++
		case (params || o.state == csiTrailing) && b >= 0x20 && b <= 0x2f:
			o.intermediate = b
			o.state = csiTrailing
		case (params || o.state == csiTrailing) && b == 'J' && o.intermediate == 0 && o.params[0] <= 2:
			// Apply the prefix before consulting the actual screen and cursor. The
			// suffix may already contain new output or another screen switch.
			g.write(data[start : i+1])
			start = i + 1
			o.state = ground
			if g.alternate() || !g.erasedWholeScreen(byte(o.params[0])) {
				continue
			}
			// Selective erases can leave protected text, and scrolling a custom
			// region moves its contents without adding a row to history.
			if !o.private && o.paramCount == 0 && !t.hasCustomScrollMargin() {
				if err := g.separateClearedPage(o.params[0]); err != nil {
					return err
				}
			}
			if err := t.startPage(); err != nil {
				return err
			}
			if err := t.trackOutput(); err != nil {
				return err
			}
		case (params || o.state == csiTrailing) && b == 'r' && !o.private && o.intermediate == 0:
			o.marginTop, o.marginBottom = o.params[0], o.params[1]
			o.state = ground
		case o.state == csiTrailing && b == 'p' && !o.private && o.intermediate == '!':
			o.marginTop, o.marginBottom = 0, 0
			o.state = ground
		default:
			o.state = ground
		}
	}
	g.write(data[start:])
	return nil
}
func (g *grid) erasedWholeScreen(mode byte) bool {
	if mode == 2 {
		return true
	}
	x, y := g.cursorPosition()
	if mode == 0 {
		return x == 0 && y == 0
	}
	return int(x) == g.cols-1 && int(y) == g.rows-1
}

func (g *grid) cursorPosition() (x, y uint16) {
	g.getTerm(g.term, termQueryCursorX, unsafe.Pointer(&x))
	g.getTerm(g.term, termQueryCursorY, unsafe.Pointer(&y))
	return
}

func (g *grid) rowWraps(point gridPoint) (bool, error) {
	ref := gridRef{Size: unsafe.Sizeof(gridRef{})}
	if err := nativeError(g.point(g.term, point, &ref)); err != nil {
		return false, err
	}
	var raw uint64
	if err := nativeError(g.refRow(&ref, &raw)); err != nil {
		return false, err
	}
	g.scratch.wrapped = false
	err := nativeError(g.rowData(raw, rowDataWrap, unsafe.Pointer(&g.scratch.wrapped)))
	return g.scratch.wrapped, err
}

// A saved row can still soft-wrap into the erased screen. End that logical
// line with a blank row before Ghostty sees the new prompt or reflows the grid.
func (g *grid) separateClearedPage(mode int) error {
	bar, err := g.scrollbar()
	if err != nil || bar.Total == bar.Len {
		return err
	}
	wrapped, err := g.rowWraps(gridPoint{Tag: pointTagScreen, Y: uint32(bar.Total - bar.Len - 1)})
	if err != nil || !wrapped {
		return err
	}
	// ED 0 at home can leave the first row marked as a continuation.
	// Insert a fresh row in that case, then scroll it into history locally.
	if mode == 0 {
		g.write([]byte("\x1b[L"))
	}
	g.write([]byte("\x1b[S"))
	return nil
}

// ACTIVE refers to the live screen even while the user reads history.
func (g *grid) trackActiveTop(handle *uintptr) error {
	if *handle == 0 {
		return nativeError(g.trackPoint(g.term, gridPoint{Tag: pointTagActive}, handle))
	}
	return nativeError(g.movePoint(*handle, g.term, gridPoint{Tag: pointTagActive}))
}

func (t *Terminal) startPage() error {
	t.resetSlide()
	return t.g.trackActiveTop(&t.g.pageStart)
}

func (g *grid) locate(handle *uintptr) (pagePoint, bool, error) {
	if *handle == 0 || g.alternate() {
		return pagePoint{}, false, nil
	}
	var p pagePoint
	switch rc := g.trackedPoint(*handle, pointTagScreen, unsafe.Pointer(&p)); rc {
	case abiSuccess:
		return p, true, nil
	case noValue: // the marked page was pruned or reset.
		g.freePoint(*handle)
		*handle = 0
		return pagePoint{}, false, nil
	default:
		return p, false, nativeError(rc)
	}
}

func (g *grid) protectPageOnResize(cols, rows int) (bool, error) {
	if cols == g.cols && rows <= g.rows {
		return false, nil
	}
	start, ok, err := g.locate(&g.pageStart)
	if err != nil || !ok {
		return false, err
	}
	// Reflow can merge pre-clear cells into the active screen. Pure growth
	// can pull history normally when every pulled row belongs to this page.
	if cols != g.cols {
		return true, nil
	}
	bar, err := g.scrollbar()
	if err != nil {
		return false, err
	}
	first := int(start.Y)
	if start.X != 0 {
		first++
	}
	earliest := max(0, int(bar.Total-bar.Len)-(rows-g.rows))
	return earliest < first, nil
}

// Follow the active top across a batch of remote writes, including writes
// that arrive between a gesture landing at the bottom and its next paint.
func (t *Terminal) trackOutput() error {
	if !t.follow || t.outputPending || t.layout.Rows == 0 || t.g.alternate() {
		return nil
	}
	if err := t.g.trackActiveTop(&t.g.outputStart); err != nil {
		return err
	}
	t.outputPending = true
	return nil
}
func (t *Terminal) outputDistance(bar scrollRange) float64 {
	if !t.outputPending {
		return 0
	}
	p, ok, err := t.g.locate(&t.g.outputStart)
	t.report(err)
	if !ok {
		return 0
	}
	// Ghostty scrolls by whole rows. The first visible movement uses up the
	// space below the previous grid before any text needs to leave the body.
	return max(0, t.livePosition(bar.Total-bar.Len)-t.livePosition(uint64(p.Y)))
}

type pageClip struct{ top, prefixWidth, prefixBottom float32 }

// Gradually uncover the actual history as the viewport leaves the live tail.
func (t *Terminal) pageClip() pageClip {
	f, l := t.visible, t.layout
	if !f.hasPageStart {
		return pageClip{}
	}
	live := t.livePosition(f.scroll.Total - f.scroll.Len)
	cut := float64(l.GridTop) + (float64(f.pageStart.Y)-live)*float64(l.LineHeight)
	if t.follow {
		cut += t.lag * float64(l.LineHeight)
	} else {
		cut -= (live - t.position(f.scroll)) * float64(l.LineHeight)
	}
	clamp := func(y float64) float32 { return float32(math.Max(0, math.Min(float64(l.Height), y))) }
	mask := pageClip{top: clamp(cut)}
	// Reflow can join a saved soft wrap and the first post-clear cell on
	// the same physical row. The tracked column separates the two.
	if f.pageStart.X > 0 && cut+float64(l.LineHeight) > 0 {
		mask.prefixWidth = min(l.Width, l.Side+float32(f.pageStart.X)*l.CellWidth)
		mask.prefixBottom = clamp(cut + float64(l.LineHeight))
	}
	return mask
}
func (m pageClip) topAt(x float32) float32 {
	if x < m.prefixWidth {
		return m.prefixBottom
	}
	return m.top
}

func (t *Terminal) hasCustomScrollMargin() bool {
	return t.erase.marginTop > 1 || (t.erase.marginBottom > 0 && t.erase.marginBottom < t.g.rows)
}

func (t *Terminal) clearLocal() {
	_, y := t.g.cursorPosition()
	scroll := int(y)
	// Keep the whole editing line when the prompt or input wraps across rows.
	for scroll > 0 {
		wraps, err := t.g.rowWraps(gridPoint{Tag: pointTagActive, Y: uint32(scroll - 1)})
		if err != nil || !wraps {
			break
		}
		scroll--
	}
	t.bottom()
	t.g.setTerm(t.g.term, termOptSelection, nil)
	// Do not inject SU/CUU while DECSTBM margins are active; scrolling inside a
	// sub-region discards lines without pushing them to scrollback and misplaces
	// the cursor relative to the remote program.
	if scroll > 0 && !t.hasCustomScrollMargin() {
		t.g.write(fmt.Appendf(nil, "\x1b[%dS\x1b[%dA", scroll, scroll))
	}
	t.report(t.startPage())
	t.revision++
}

// Kitty Unicode placeholders encode the image and placement in style colors
// and the source cell in combining marks. Adjacent placeholders can omit marks.
const kittyPlaceholder = '\U0010eeee'

type virtualCell struct {
	image, placement uint32
	row, col         int
}

func pictureID(c styleColor) uint32 {
	switch c.Tag {
	case styleColorPalette:
		return uint32(c.Value[0])
	case styleColorRGB:
		return uint32(c.Value[0])<<16 | uint32(c.Value[1])<<8 | uint32(c.Value[2])
	}
	return 0
}
func placeholderCell(c glyphCell, prev virtualCell, adjacent bool) (virtualCell, bool) {
	if c.kitty == nil {
		return virtualCell{}, false
	}
	r, n := utf8.DecodeRuneInString(c.text)
	if r != kittyPlaceholder {
		return virtualCell{}, false
	}
	v := virtualCell{image: c.kitty.image, placement: c.kitty.placement}
	if adjacent && prev.image&0xffffff == v.image && prev.placement == v.placement {
		v.image, v.row, v.col = prev.image, prev.row, prev.col+1
	}
	for i, mark := range []rune(c.text[n:]) {
		idx, ok := slices.BinarySearch(kittyMarks, mark)
		if !ok {
			continue
		}
		switch i {
		case 0:
			v.row = idx
		case 1:
			v.col = idx
		case 2:
			if idx < 256 {
				v.image = v.image&0xffffff | uint32(idx)<<24
			}
		}
	}
	return v, true
}
func (placement placement) placeholderTile(c virtualCell, column, row int, l Layout, scale float32) (placement, bool) {
	if placement.picture == nil || placement.bitmap == nil {
		return placement, false
	}
	w, h := placement.bitmap.Size()
	cw, ch := l.CellWidth*scale, l.LineHeight*scale
	if w <= 0 || h <= 0 || cw <= 0 || ch <= 0 {
		return placement, false
	}
	cols, rows := placement.info.Columns, placement.info.Rows
	if cols == 0 {
		cols = uint32(math.Ceil(float64(w) / float64(cw)))
	}
	if rows == 0 {
		rows = uint32(math.Ceil(float64(h) / float64(ch)))
	}
	width, height := float32(cols)*cw, float32(rows)*ch
	factor := min(width/float32(w), height/float32(h))
	left, top := (width-float32(w)*factor)/2, (height-float32(h)*factor)/2
	x, y := float32(c.col)*cw, float32(c.row)*ch
	x0, y0 := max(left, x), max(top, y)
	x1, y1 := min(width-left, x+cw), min(height-top, y+ch)
	if x0 >= x1 || y0 >= y1 {
		return placement, false
	}
	placement.src = ui.Rect{X: (x0 - left) / factor, Y: (y0 - top) / factor, W: (x1 - x0) / factor, H: (y1 - y0) / factor}
	placement.dx, placement.dy = uint32(x0-x), uint32(y0-y)
	placement.info.Col, placement.info.Row = int32(column), int32(row)
	placement.info.Width, placement.info.Height = uint32(x1-x0), uint32(y1-y0)
	if placement.info.Width == 0 || placement.info.Height == 0 {
		return placement, false
	}
	return placement, true
}

// Ordered code points from the Kitty graphics protocol rowcolumn-diacritics table.
var kittyMarks = []rune{
	0x0305, 0x030d, 0x030e, 0x0310, 0x0312, 0x033d, 0x033e, 0x033f, 0x0346, 0x034a,
	0x034b, 0x034c, 0x0350, 0x0351, 0x0352, 0x0357, 0x035b, 0x0363, 0x0364, 0x0365,
	0x0366, 0x0367, 0x0368, 0x0369, 0x036a, 0x036b, 0x036c, 0x036d, 0x036e, 0x036f,
	0x0483, 0x0484, 0x0485, 0x0486, 0x0487, 0x0592, 0x0593, 0x0594, 0x0595, 0x0597,
	0x0598, 0x0599, 0x059c, 0x059d, 0x059e, 0x059f, 0x05a0, 0x05a1, 0x05a8, 0x05a9,
	0x05ab, 0x05ac, 0x05af, 0x05c4, 0x0610, 0x0611, 0x0612, 0x0613, 0x0614, 0x0615,
	0x0616, 0x0617, 0x0657, 0x0658, 0x0659, 0x065a, 0x065b, 0x065d, 0x065e, 0x06d6,
	0x06d7, 0x06d8, 0x06d9, 0x06da, 0x06db, 0x06dc, 0x06df, 0x06e0, 0x06e1, 0x06e2,
	0x06e4, 0x06e7, 0x06e8, 0x06eb, 0x06ec, 0x0730, 0x0732, 0x0733, 0x0735, 0x0736,
	0x073a, 0x073d, 0x073f, 0x0740, 0x0741, 0x0743, 0x0745, 0x0747, 0x0749, 0x074a,
	0x07eb, 0x07ec, 0x07ed, 0x07ee, 0x07ef, 0x07f0, 0x07f1, 0x07f3, 0x0816, 0x0817,
	0x0818, 0x0819, 0x081b, 0x081c, 0x081d, 0x081e, 0x081f, 0x0820, 0x0821, 0x0822,
	0x0823, 0x0825, 0x0826, 0x0827, 0x0829, 0x082a, 0x082b, 0x082c, 0x082d, 0x0951,
	0x0953, 0x0954, 0x0f82, 0x0f83, 0x0f86, 0x0f87, 0x135d, 0x135e, 0x135f, 0x17dd,
	0x193a, 0x1a17, 0x1a75, 0x1a76, 0x1a77, 0x1a78, 0x1a79, 0x1a7a, 0x1a7b, 0x1a7c,
	0x1b6b, 0x1b6d, 0x1b6e, 0x1b6f, 0x1b70, 0x1b71, 0x1b72, 0x1b73, 0x1cd0, 0x1cd1,
	0x1cd2, 0x1cda, 0x1cdb, 0x1ce0, 0x1dc0, 0x1dc1, 0x1dc3, 0x1dc4, 0x1dc5, 0x1dc6,
	0x1dc7, 0x1dc8, 0x1dc9, 0x1dcb, 0x1dcc, 0x1dd1, 0x1dd2, 0x1dd3, 0x1dd4, 0x1dd5,
	0x1dd6, 0x1dd7, 0x1dd8, 0x1dd9, 0x1dda, 0x1ddb, 0x1ddc, 0x1ddd, 0x1dde, 0x1ddf,
	0x1de0, 0x1de1, 0x1de2, 0x1de3, 0x1de4, 0x1de5, 0x1de6, 0x1dfe, 0x20d0, 0x20d1,
	0x20d4, 0x20d5, 0x20d6, 0x20d7, 0x20db, 0x20dc, 0x20e1, 0x20e7, 0x20e9, 0x20f0,
	0x2cef, 0x2cf0, 0x2cf1, 0x2de0, 0x2de1, 0x2de2, 0x2de3, 0x2de4, 0x2de5, 0x2de6,
	0x2de7, 0x2de8, 0x2de9, 0x2dea, 0x2deb, 0x2dec, 0x2ded, 0x2dee, 0x2def, 0x2df0,
	0x2df1, 0x2df2, 0x2df3, 0x2df4, 0x2df5, 0x2df6, 0x2df7, 0x2df8, 0x2df9, 0x2dfa,
	0x2dfb, 0x2dfc, 0x2dfd, 0x2dfe, 0x2dff, 0xa66f, 0xa67c, 0xa67d, 0xa6f0, 0xa6f1,
	0xa8e0, 0xa8e1, 0xa8e2, 0xa8e3, 0xa8e4, 0xa8e5, 0xa8e6, 0xa8e7, 0xa8e8, 0xa8e9,
	0xa8ea, 0xa8eb, 0xa8ec, 0xa8ed, 0xa8ee, 0xa8ef, 0xa8f0, 0xa8f1, 0xaab0, 0xaab2,
	0xaab3, 0xaab7, 0xaab8, 0xaabe, 0xaabf, 0xaac1, 0xfe20, 0xfe21, 0xfe22, 0xfe23,
	0xfe24, 0xfe25, 0xfe26, 0x10a0f, 0x10a38, 0x1d185, 0x1d186, 0x1d187, 0x1d188, 0x1d189,
	0x1d1aa, 0x1d1ab, 0x1d1ac, 0x1d1ad, 0x1d242, 0x1d243, 0x1d244,
}
