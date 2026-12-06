package terminalpane

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type streamSize struct{ cols, rows int }
type outbound struct {
	data   []byte
	resize streamSize
}

// Terminal owns exactly one VT and one SSH stream. The render state is a
// frame of that VT; scrolling the view never resizes the remote PTY.
type Terminal struct {
	clearPending             bool
	erase                    eraseObserver
	outputPending            bool
	mu                       sync.Mutex
	g                        *grid
	input                    encoders
	opts                     terminal.Options
	themePalette             [256]rgb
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
	pressed, remotePressed   bool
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
	stopped                  bool
}

func cursorShapeCode(style terminal.CursorStyle) (int32, bool) {
	switch style {
	case terminal.CursorBlock:
		return 1, true
	case terminal.CursorBar:
		return 0, true
	case terminal.CursorUnderline:
		return 2, true
	default:
		return 0, false
	}
}

func New(opts terminal.Options, cols, rows int, wake func()) (*Terminal, error) {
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
	g.setTerm(g.term, 22, unsafe.Pointer(&shape))
	g.setTerm(g.term, 23, unsafe.Pointer(&blink))
	cluster := modeValue{Mode: 2027, Enabled: true}
	g.setTerm(g.term, 33, unsafe.Pointer(&cluster))
	t.theme(opts.Theme)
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
func (t *Terminal) theme(th *terminal.Theme) {
	resolved := *th
	if resolved.Cursor.A == 0 {
		resolved.Cursor = resolved.Foreground
	}
	if resolved.CursorText.A == 0 {
		resolved.CursorText = resolved.Background
	}
	if resolved.Selection.A == 0 {
		resolved.Selection = resolved.Foreground.Alpha(.33)
	}
	t.opts.Theme = &resolved
	toRGB := func(c ui.Color) rgb { return rgb{c.R, c.G, c.B} }
	fg, bg, cur := toRGB(th.Foreground), toRGB(th.Background), toRGB(resolved.Cursor)
	g := t.g
	g.setTerm(g.term, 11, unsafe.Pointer(&fg))
	g.setTerm(g.term, 12, unsafe.Pointer(&bg))
	g.setTerm(g.term, 13, unsafe.Pointer(&cur))
	var pal [256]rgb
	for i, c := range th.Palette {
		pal[i] = toRGB(c)
	}
	shades := [6]uint8{0, 95, 135, 175, 215, 255}
	for i := 0; i < 216; i++ {
		pal[16+i] = rgb{shades[i/36], shades[(i/6)%6], shades[i%6]}
	}
	for i := 0; i < 24; i++ {
		v := uint8(8 + 10*i)
		pal[232+i] = rgb{v, v, v}
	}
	g.setTerm(g.term, 14, unsafe.Pointer(&pal[0]))
	t.themePalette = pal
	t.revision++
}

// PaneBackground prepares the frame used by ViewOnBackground. The pane
// backdrop and its text must both use that frame, even when SSH output arrives
// between building the scene and painting it.
func (t *Terminal) PaneBackground(now time.Time, protectText, reduceMotion bool) (ui.Color, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.layout.Rows == 0 {
		return t.opts.Theme.Background, false
	}
	t.refresh(now, reduceMotion)
	c := &t.visible.colors
	background := t.backgroundColor(c.Background)
	keepBackground := protectText && (t.visible.keepBackground || t.programColors(background, c))
	return background, keepBackground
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

func (t *Terminal) programColors(background ui.Color, colors *frameColors) bool {
	configured := t.opts.Theme.Foreground
	return background != t.opts.Theme.Background ||
		colors.Foreground != (rgb{configured.R, configured.G, configured.B}) ||
		colors.Palette != t.themePalette
}

func (t *Terminal) backgroundColor(current rgb) ui.Color {
	configured := t.opts.Theme.Background
	if current == (rgb{configured.R, configured.G, configured.B}) {
		return configured
	}
	// Ghostty's OSC background overrides are RGB values.
	return colorOf(current)
}
func (t *Terminal) SetTheme(th *terminal.Theme) {
	if th == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.theme(th)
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
	t.g.setTerm(t.g.term, 22, unsafe.Pointer(&shape))
	t.g.setTerm(t.g.term, 23, unsafe.Pointer(&blink))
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
	bell := t.bell
	t.bell = false
	t.mu.Unlock()
	if bell && t.opts.OnBell != nil {
		t.opts.OnBell()
	}
	t.wake()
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
	t.writeReady.Broadcast()
	t.writeMu.Unlock()
}
func (t *Terminal) queueWrite(b []byte) {
	if len(b) != 0 {
		t.enqueue(outbound{data: bytes.Clone(b)})
	}
}
func (t *Terminal) enqueue(m outbound) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.stopped {
		return
	}
	// Consecutive resizes without intervening input can share the latest size.
	if n := len(t.out); m.resize.cols > 0 && n > 0 && t.out[n-1].resize.cols > 0 {
		t.out[n-1] = m
	} else {
		t.out = append(t.out, m)
	}
	t.writeReady.Signal()
}
func (t *Terminal) writeLoop() {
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
		t.writeMu.Unlock()
		for _, m := range q {
			var err error
			if m.resize.cols > 0 {
				if c, ok := t.opts.Conn.(interface{ Resize(int, int) error }); ok {
					err = c.Resize(m.resize.cols, m.resize.rows)
				}
			} else {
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
		TopInset: topInset + t.layout.visibleHistoryHeight(bar.Total-bar.Len, page.Y),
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
	cols := min(max(l.Columns, 1), 65535)
	rows := min(max(l.Rows, 1), 65535)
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
			if err := nativeError(t.g.setTerm(t.g.term, 40, unsafe.Pointer(&pull))); err != nil {
				t.report(err)
				return false
			}
			defer func() { t.report(nativeError(t.g.setTerm(t.g.term, 40, nil))) }()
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
		t.g.scroll(t.g.term, scrollRequest{Tag: 1})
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
