package vt

import (
	"math"
	"math/bits"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"golang.org/x/text/width"
)

type physicalKey struct {
	code ghosttyKey
	base rune
}
type pendingKey struct {
	physicalKey
	mods         ui.Modifiers
	action       keyAction
	taken, local bool
}

// GhosttyKey uses physical key positions; text events carry the characters
// actually committed by the active keyboard layout or input method.
var specialKeys = map[ui.Key]physicalKey{
	ui.KeyBackquote: {keyBackquote, '`'}, ui.KeyBackslash: {keyBackslash, '\\'}, ui.KeyBracketLeft: {keyBracketLeft, '['}, ui.KeyBracketRight: {keyBracketRight, ']'}, ui.KeyComma: {keyComma, ','}, ui.KeyEqual: {keyEqual, '='},
	ui.KeyMinus: {keyMinus, '-'}, ui.KeyPeriod: {keyPeriod, '.'}, ui.KeyQuote: {keyQuote, '\''}, ui.KeySemicolon: {keySemicolon, ';'}, ui.KeySlash: {keySlash, '/'},
	ui.KeyBackspace: {keyBackspace, 0}, ui.KeyContextMenu: {keyContextMenu, 0}, ui.KeyEnter: {keyEnter, '\r'}, ui.KeySpace: {keySpace, ' '}, ui.KeyTab: {keyTab, '\t'},
	ui.KeyDelete: {keyDelete, 0}, ui.KeyEnd: {keyEnd, 0}, ui.KeyHome: {keyHome, 0}, ui.KeyInsert: {keyInsert, 0}, ui.KeyPageDown: {keyPageDown, 0}, ui.KeyPageUp: {keyPageUp, 0},
	ui.KeyDown: {keyArrowDown, 0}, ui.KeyLeft: {keyArrowLeft, 0}, ui.KeyRight: {keyArrowRight, 0}, ui.KeyUp: {keyArrowUp, 0}, ui.KeyEscape: {keyEscape, 0},
}

func keyFor(key ui.Key) physicalKey {
	switch {
	case key >= ui.KeyA && key <= ui.KeyZ:
		i := key - ui.KeyA
		return physicalKey{keyA + ghosttyKey(i), 'a' + rune(i)}
	case key >= ui.Key0 && key <= ui.Key9:
		i := key - ui.Key0
		return physicalKey{keyDigit0 + ghosttyKey(i), '0' + rune(i)}
	case key >= ui.KeyF1 && key <= ui.KeyF12:
		return physicalKey{keyF1 + ghosttyKey(key-ui.KeyF1), 0}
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
	t.g.setTerm(t.g.term, termOptSelection, nil)
	t.revision++
	t.queueUserWrite(b)
}
func (t *Terminal) command(s ui.Services, name string) bool {
	switch name {
	case "copy":
		if copied := t.g.selected(); copied != "" && t.policy.AllowsClipboard(false, copied) {
			s.WriteClipboard(copied)
		}
	case "paste":
		if t.policy.AllowsClipboard(true, "") {
			if text := s.ReadClipboard(); t.policy.AllowsClipboard(true, text) {
				t.typeBytes(t.g.pasteBytes(text))
			}
		}
	case "selectAll":
		sel := nativeSelection{Size: unsafe.Sizeof(nativeSelection{})}
		if t.g.selectAll(t.g.term, &sel) == abiSuccess {
			t.g.setTerm(t.g.term, termOptSelection, unsafe.Pointer(&sel))
			t.revision++
		}
	default:
		return false
	}
	return true
}
func (t *Terminal) rememberPress(k pendingKey) {
	if t.heldKeys == nil {
		t.heldKeys = make(map[ghosttyKey]pendingKey)
	}
	t.heldKeys[k.code] = k
}

func (t *Terminal) releaseKey(code ghosttyKey, mods ui.Modifiers) {
	if k, ok := t.heldKeys[code]; ok {
		delete(t.heldKeys, code)
		t.queueUserWrite(t.g.keyBytes(t.input, keyActionRelease, code, uint16(mods), 0, k.base, ""))
	}
}

func (t *Terminal) setFocus(focused bool) {
	if !focused {
		t.pending, t.preedit, t.preeditCaret = pendingKey{}, "", 0
		t.pressed, t.dragBar = false, false
		for code, k := range t.heldKeys {
			t.releaseKey(code, k.mods)
		}
		for mask := t.remoteButtons; mask != 0; mask &= mask - 1 {
			button := bits.TrailingZeros32(mask)
			t.remoteButtons &^= 1 << button
			t.queueUserWrite(t.g.mouseBytes(t.input, t.layout, t.scale, mouseActionRelease, mouseButtonLeft+mouseButton(button), 0, t.lastPointer.X, t.lastPointer.Y, t.remoteButtons != 0))
		}
	}
	if t.focused == focused {
		return
	}
	t.focused = focused
	if t.g.mode(modeFocusEvent) {
		if focused {
			t.queueWrite([]byte("\x1b[I"))
		} else {
			t.queueWrite([]byte("\x1b[O"))
		}
	}
}

func (t *Terminal) keyDown(e ui.InputEvent, s ui.Services) bool {
	k := keyFor(e.Key)
	t.pending = pendingKey{}
	if t.shortcut(e, s) {
		t.pending = pendingKey{physicalKey: k, taken: true, local: true}
		return true
	}
	if e.Mods&ui.Super != 0 || k.code == keyUnidentified {
		return false
	}
	action := keyActionPress
	if e.Repeat {
		action = keyActionRepeat
	}
	if k.base >= ' ' && (e.Mods&(ui.Ctrl|ui.Alt) == 0 || (runtime.GOOS == "darwin" && e.Mods&ui.Ctrl == 0 && !t.opts.OptionAsAlt) || (runtime.GOOS == "windows" && e.Mods&(ui.Ctrl|ui.Alt) == ui.Ctrl|ui.Alt)) {
		t.pending = pendingKey{physicalKey: k, mods: e.Mods, action: action}
		return true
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
	if len(data) > 0 {
		t.rememberPress(pendingKey{physicalKey: k, mods: e.Mods})
	}
	t.typeBytes(data)
	t.pending.taken = true
	return true
}
func (t *Terminal) inputEvent(owner uint64, e ui.InputEvent, s ui.Services) bool {
	t.mu.Lock()
	if t.closed || owner == 0 || owner != t.inputOwner {
		t.mu.Unlock()
		return false
	}
	if e.Kind == ui.InputKeyDown {
		if t.preedit != "" {
			t.mu.Unlock()
			return false
		}
		if fn := t.opts.OnKey; fn != nil {
			// Reconnect can call Feed or replace the terminal.
			t.mu.Unlock()
			handled := fn(e.Mods, e.Key)
			t.mu.Lock()
			if handled || t.closed || owner != t.inputOwner {
				t.mu.Unlock()
				return handled
			}
		}
	}
	defer t.mu.Unlock()
	switch e.Kind {
	case ui.InputKeyDown:
		return t.keyDown(e, s)
	case ui.InputKeyUp:
		if t.pending.taken && (t.pending.code == keyUnidentified || t.pending.code == keyFor(e.Key).code) {
			local := t.pending.local
			t.pending = pendingKey{}
			if local {
				return true
			}
		}
		t.releaseKey(keyFor(e.Key).code, e.Mods)
	case ui.InputText:
		k := t.pending
		t.pending = pendingKey{}
		t.preedit = ""
		if !k.taken && e.Text != "" {
			data := []byte(e.Text)
			if k.code != keyUnidentified {
				t.rememberPress(k)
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
		if track || (t.follow && t.g.alternate() && t.g.mode(modeAltScroll) && e.Mods&ui.Shift == 0) {
			if e.DY == 0 {
				return false
			}
			button, key := mouseButtonFive, ui.KeyDown
			if e.DY < 0 {
				button, key = mouseButtonFour, ui.KeyUp
			}
			count := max(1, int(math.Round(math.Abs(float64(e.DY/l.LineHeight)))))
			for range count {
				if track {
					t.queueUserWrite(t.g.mouseBytes(t.input, l, t.scale, mouseActionPress, button, uint16(e.Mods), e.X, e.Y, false))
				} else {
					k := keyFor(key)
					t.queueUserWrite(t.g.keyBytes(t.input, keyActionPress, k.code, 0, 0, 0, ""))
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
	mask := uint32(1) << uint(e.Button)
	remote := t.remoteButtons&mask != 0
	if e.Kind == ui.InputPointerDown {
		remote = track
	} else if e.Kind == ui.InputPointerMove && e.Button < 0 {
		remote = t.remoteButtons != 0 || (!t.pressed && track)
	}
	if remote {
		act := mouseActionMotion
		btn := mouseButton(e.Button) + mouseButtonLeft
		switch e.Kind {
		case ui.InputPointerDown:
			t.remoteButtons |= mask
			act = mouseActionPress
		case ui.InputPointerUp:
			t.remoteButtons &^= mask
			act = mouseActionRelease
		default:
			if t.remoteButtons == 0 {
				btn = mouseButtonUnknown
			}
		}
		t.lastPointer = ui.Point{X: e.X, Y: e.Y}
		t.queueUserWrite(t.g.mouseBytes(t.input, l, t.scale, act, btn, uint16(e.Mods), e.X, e.Y, t.remoteButtons != 0))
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
	viewRow := max(0, min(l.Rows-1, int(math.Floor(float64((e.Y-l.GridTop)/l.LineHeight)))))
	y := max(0, min(int(bar.Total)-1, int(bar.Offset)+viewRow))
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
		if link := t.linkAt(&ref, x, viewRow); link != "" {
			services.OpenURL(link)
			return true
		}
	}
	return t.selectAt(e, &ref)
}

var defaultBindings = terminal.DefaultKeybinds()

func (t *Terminal) shortcut(e ui.InputEvent, s ui.Services) bool {
	for _, b := range defaultBindings {
		if b.Mods != e.Mods || b.Key != e.Key {
			continue
		}
		performed := t.perform(b.Action, b.Performable, s)
		return performed || !b.Performable
	}
	return false
}
func (t *Terminal) perform(action terminal.Action, performable bool, s ui.Services) bool {
	switch action {
	case terminal.ActionCopy:
		text := t.g.selected()
		if !t.policy.AllowsClipboard(false, text) {
			return true
		}
		if text == "" {
			return false
		}
		s.WriteClipboard(text)
		if performable {
			t.g.setTerm(t.g.term, termOptSelection, nil)
			t.revision++
		}
	case terminal.ActionPaste:
		if !t.policy.AllowsClipboard(true, "") {
			return true
		}
		text := s.ReadClipboard()
		if !t.policy.AllowsClipboard(true, text) {
			return true
		}
		if text == "" {
			return false
		}
		t.typeBytes(t.g.pasteBytes(text))
	case terminal.ActionSelectAll:
		return t.command(s, "selectAll")
	case terminal.ActionResetFontSize, terminal.ActionIncreaseFontSize, terminal.ActionDecreaseFontSize:
		t.zoom(action)
	case terminal.ActionClearScreen:
		if t.g.alternate() {
			return false
		}
		var ready bool
		if err := nativeError(t.g.getTerm(t.g.term, termQueryVTGround, unsafe.Pointer(&ready))); err != nil {
			t.report(err)
			return false
		}
		if ready {
			t.clearLocal()
		} else {
			t.clearPending = true
		}
	case terminal.ActionScrollPageUp, terminal.ActionScrollPageDown, terminal.ActionScrollToTop, terminal.ActionScrollToBottom:
		if t.g.alternate() {
			return false
		}
		bar, err := t.g.scrollbar()
		if err != nil {
			t.report(err)
			return false
		}
		delta := float64(max(1, t.g.rows-1))
		switch action {
		case terminal.ActionScrollPageUp:
			delta = -delta
		case terminal.ActionScrollToTop:
			delta = math.Inf(-1)
		case terminal.ActionScrollToBottom:
			delta = math.Inf(1)
		}
		t.scrollTo(t.position(bar) + delta)
	default:
		return false
	}
	return true
}
func (t *Terminal) zoom(action terminal.Action) {
	size := t.font.Size
	switch action {
	case terminal.ActionIncreaseFontSize:
		size = min(96, size+1)
	case terminal.ActionDecreaseFontSize:
		size = max(6, size-1)
	default:
		size = t.opts.Font.Size
	}
	base := t.opts.Font
	base.Size = size
	t.font, t.requestedHeight = face(base)
	t.layout = Layout{}
	t.revision++
}

func (t *Terminal) menu(m *ui.Menu, s ui.Services) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.g.tracking() {
		return
	}
	for _, entry := range []struct {
		label    string
		action   terminal.Action
		disabled bool
	}{
		{locales.T("commonCopy"), terminal.ActionCopy, t.g.selected() == "" || !t.policy.AllowsClipboard(false, t.g.selected())},
		{locales.T("commonPaste"), terminal.ActionPaste, !t.policy.AllowsClipboard(true, "")},
		{locales.T("commonSelectAll"), terminal.ActionSelectAll, false},
		{locales.T("terminalClearScreen"), terminal.ActionClearScreen, t.g.alternate()},
	} {
		item := m.Item(entry.label).Disabled(entry.disabled)
		for _, binding := range defaultBindings {
			if binding.Action == entry.action {
				item.Shortcut(binding.Mods, binding.Key)
				break
			}
		}
		if item.Chosen() {
			t.perform(entry.action, false, s)
		}
	}
}

type selectionABI struct {
	newGesture       func(uintptr, *uintptr) int32
	freeGesture      func(uintptr, uintptr)
	newGestureEvent  func(uintptr, *uintptr, gestureEventType) int32
	freeGestureEvent func(uintptr)
	gestureSet       func(uintptr, gestureEventOption, unsafe.Pointer) int32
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
	for i, typ := range [3]gestureEventType{gestureEventPress, gestureEventRelease, gestureEventDrag} {
		if err := nativeError(g.newGestureEvent(0, &g.selection.events[i], typ)); err != nil {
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
	return ref, g.point(g.term, gridPoint{Tag: pointTagScreen, X: uint16(x), Y: uint32(y)}, &ref) == abiSuccess
}
func (t *Terminal) selectAt(e ui.InputEvent, ref *gridRef) bool {
	g := t.g
	var typ gestureEventType
	switch e.Kind {
	case ui.InputPointerDown:
		t.pressed = true
		typ = gestureEventPress
	case ui.InputPointerMove:
		if !t.pressed {
			return false
		}
		typ = gestureEventDrag
	case ui.InputPointerUp:
		if !t.pressed {
			return false
		}
		t.pressed = false
		typ = gestureEventRelease
	}
	ev := g.selection.events[typ]
	g.gestureSet(ev, gestureOptRef, unsafe.Pointer(ref))
	pos := surfacePos{X: float64(e.X * t.scale), Y: float64(e.Y * t.scale)}
	if typ != gestureEventRelease {
		g.gestureSet(ev, gestureOptPosition, unsafe.Pointer(&pos))
	}
	switch typ {
	case gestureEventPress:
		now := uint64(time.Now().UnixNano())
		interval := uint64(500 * time.Millisecond)
		distance := float64(5 * t.scale)
		g.gestureSet(ev, gestureOptTimeNS, unsafe.Pointer(&now))
		g.gestureSet(ev, gestureOptRepeatIntervalNS, unsafe.Pointer(&interval))
		g.gestureSet(ev, gestureOptRepeatDistance, unsafe.Pointer(&distance))
	case gestureEventDrag:
		geometry := gestureGeometry{
			Columns:      uint32(g.cols),
			CellWidth:    uint32(t.cellPixelsX),
			PaddingLeft:  uint32(t.layout.Side * t.scale),
			ScreenHeight: uint32(t.layout.Height * t.scale),
		}
		rect := e.Mods&ui.Alt != 0
		g.gestureSet(ev, gestureOptGeometry, unsafe.Pointer(&geometry))
		g.gestureSet(ev, gestureOptRectangle, unsafe.Pointer(&rect))
	}
	sel := nativeSelection{Size: unsafe.Sizeof(nativeSelection{})}
	rc := g.gestureApply(g.selection.handle, g.term, ev, &sel)
	if typ != gestureEventRelease {
		if rc == abiSuccess {
			g.setTerm(g.term, termOptSelection, unsafe.Pointer(&sel))
		} else if typ == gestureEventPress {
			g.setTerm(g.term, termOptSelection, nil)
		}
	}
	t.revision++
	return true
}

var printedLink = regexp.MustCompile(`(?i)(https?://|mailto:)[^[:space:]<>"']+`)

func cellColumns(text string) int {
	if text == "" {
		return 1
	}
	r, _ := utf8.DecodeRuneInString(text)
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func (t *Terminal) linkAt(ref *gridRef, col, viewRow int) string {
	var small [256]byte
	var n uintptr
	rc := t.g.hyperlink(ref, &small[0], uintptr(len(small)), &n)
	var link string
	switch rc {
	case abiSuccess:
		link = string(small[:n])
	case outOfSpace:
		data := make([]byte, n)
		if n > 0 && t.g.hyperlink(ref, &data[0], n, &n) == abiSuccess {
			link = string(data[:n])
		}
	}
	if link == "" {
		list := t.visible.rows
		for i, r := range list {
			if r.y == viewRow {
				start := i
				for start > 0 && list[start-1].wrapped {
					start--
				}
				var line strings.Builder
				offset := -1
				for j := start; j < len(list); j++ {
					x := 0
					for _, c := range list[j].cells {
						if c.text == "" && c.column < x {
							// Spacer tail of the preceding wide grapheme.
							continue
						}
						for x < c.column {
							line.WriteByte(' ')
							x++
						}
						cellStart := line.Len()
						if c.text == "" {
							line.WriteByte(' ')
							x = c.column + 1
						} else {
							line.WriteString(c.text)
							x = c.column + cellColumns(c.text)
						}
						if j == i && col >= c.column && col < x {
							offset = cellStart
						}
					}
					if !list[j].wrapped {
						break
					}
				}
				text := line.String()
				for _, bounds := range printedLink.FindAllStringIndex(text, -1) {
					if offset >= bounds[0] && offset < bounds[1] {
						link = strings.TrimRight(text[bounds[0]:bounds[1]], ".,;:!?)]}")
						break
					}
				}
				break
			}
		}
	}
	parsed, err := url.Parse(link)
	if err != nil {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		if parsed.Host != "" {
			return link
		}
	case "mailto":
		return link
	}
	return ""
}

// Layout describes the logical PTY inside the fixed pane chrome. All distances
// are DIPs, including the cell metrics rounded to the device pixel grid.
type Layout struct {
	Columns, Rows                                                       int
	Width, Height, Header, Footer, Side, CellWidth, LineHeight, GridTop float32
}

const topInset = theme.TerminalSplitInset

// TopInset returns the vertical gap between the pane header (or top edge when
// header is zero) and the first terminal row.
func TopInset(header, side float32) float32 {
	if header > 0 {
		return topInset
	}
	return max(topInset, side)
}

func NewLayout(width, height, header, footer, side, cellWidth, lineHeight float32) Layout {
	cols, rows := 1, 1
	inset := TopInset(header, side)
	if cellWidth > 0 {
		cols = min(max(1, int((width-2*side)/cellWidth)), 65535)
	}
	if lineHeight > 0 {
		rows = min(max(1, int((height-header-footer-inset)/lineHeight)), 65535)
	}
	return Layout{Columns: cols, Rows: rows, Width: width, Height: height, Header: header, Footer: footer, Side: side, CellWidth: cellWidth, LineHeight: lineHeight, GridTop: header + inset}
}

func (l Layout) RowTop(viewportY int) float32 {
	return l.GridTop + float32(viewportY)*l.LineHeight
}

// Height available for the trailing slice of a preceding row once output overflows.
func (l Layout) partialHeight() float32 {
	return max(0, l.Height-l.Footer-l.RowTop(l.Rows))
}

// At the live edge, a preceding post-clear row fills the spare vertical space.
func (l Layout) visibleHistoryHeight(tail uint64, pageStart uint32) float32 {
	if tail <= uint64(pageStart) {
		return 0
	}
	return l.partialHeight()
}

func (l Layout) overscan() (uint16, uint16) {
	above := math.Ceil(float64(max(0, l.GridTop)/l.LineHeight)) + 1
	below := math.Ceil(float64((l.Footer+l.partialHeight())/l.LineHeight)) + 1
	return uint16(min(above, 65535)), uint16(min(below, 65535))
}
