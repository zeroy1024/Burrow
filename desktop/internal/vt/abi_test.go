package vt

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type packedField struct {
	LSB   int `json:"lsb"`
	Width int `json:"width"`
	Arms  map[string]struct {
		Bits map[string]packedField `json:"bits"`
	} `json:"arms"`
}

type ghosttyTypeManifest struct {
	ABI struct {
		PointerSize int `json:"pointer_size"`
	} `json:"abi"`
	Types map[string]struct {
		Kind   string `json:"kind"`
		Size   uintptr
		Align  uintptr
		Fields map[string]struct {
			Offset uintptr `json:"offset"`
		} `json:"fields"`
		Values map[string]int64       `json:"values"`
		Bits   map[string]packedField `json:"bits"`
	} `json:"types"`
}

func loadGhosttyManifest(t *testing.T) ghosttyTypeManifest {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Fatal(err)
	}
	path, err := terminal.LibraryPath()
	if err != nil {
		t.Fatal(err)
	}
	h, err := openLibrary(path)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := symbol(h, "ghostty_type_json")
	if err != nil {
		t.Fatal(err)
	}
	var typeJSON func() *byte
	purego.RegisterFunc(&typeJSON, addr)
	ptr := typeJSON()
	if ptr == nil {
		t.Fatal("ghostty_type_json returned nil")
	}
	var n uintptr
	for *(*byte)(unsafe.Add(unsafe.Pointer(ptr), n)) != 0 {
		n++
	}
	var m ghosttyTypeManifest
	if err := json.Unmarshal(unsafe.Slice(ptr, n), &m); err != nil {
		t.Fatalf("parse ghostty_type_json: %v", err)
	}
	return m
}

func TestGhosttyABIManifestContract(t *testing.T) {
	m := loadGhosttyManifest(t)
	cell := m.Types["GhosttyCell"]
	tag, content := cell.Bits["content_tag"], cell.Bits["content"]
	code := content.Arms["CODEPOINT"].Bits["codepoint"]
	value, ok := m.Types["GhosttyCellContentTag"].Values["CODEPOINT"]
	if cell.Size != 8 || !ok || value != 0 || tag.LSB != 0 || tag.Width != cellContentShift ||
		content.LSB+code.LSB != cellContentShift || code.Width < 7 {
		t.Fatal("packed ASCII fast path no longer matches GhosttyCell")
	}
	index := content.Arms["BG_COLOR_PALETTE"].Bits["index"]
	if m.Types["GhosttyCellContentTag"].Values["BG_COLOR_PALETTE"] != cellBGPalette ||
		content.LSB+index.LSB != cellContentShift || index.Width != 8 {
		t.Fatal("packed background index no longer matches GhosttyCell")
	}
	if got, want := m.ABI.PointerSize, int(unsafe.Sizeof(uintptr(0))); got != want {
		t.Fatalf("pointer_size = %d, want %d", got, want)
	}

	var (
		sr   scrollRequest
		srg  scrollRange
		rid  rowID
		c    rgb
		sc   styleColor
		cs   cellStyle
		fc   frameColors
		fcur frameCursor
		cv   cellsView
		ov   overscanRequest
		gp   gridPoint
		pp   pagePoint
		gr   gridRef
		ns   nativeSelection
		sf   selectFormat
		scf  screenFormat
		fe   formatExtra
		fo   formatOptions
		selr selectionRange
		mv   modeValue
		ms   mouseSize
		mp   mousePos
		cr   colorReport
		pi   placementInfo
		gg   gestureGeometry
		sp   surfacePos
	)

	type structSpec struct {
		name   string
		size   uintptr
		align  uintptr
		fields map[string]uintptr
	}
	for _, want := range []structSpec{
		{"GhosttyTerminalScrollViewport", unsafe.Sizeof(sr), unsafe.Alignof(sr), map[string]uintptr{
			"tag": unsafe.Offsetof(sr.Tag), "value": unsafe.Offsetof(sr.Value),
		}},
		{"GhosttyTerminalScrollbar", unsafe.Sizeof(srg), unsafe.Alignof(srg), map[string]uintptr{
			"total": unsafe.Offsetof(srg.Total), "offset": unsafe.Offsetof(srg.Offset), "len": unsafe.Offsetof(srg.Len),
		}},
		{"GhosttyRenderStateRowId", unsafe.Sizeof(rid), unsafe.Alignof(rid), map[string]uintptr{"bits": 0}},
		{"GhosttyColorRgb", unsafe.Sizeof(c), unsafe.Alignof(c), map[string]uintptr{
			"r": unsafe.Offsetof(c.R), "g": unsafe.Offsetof(c.G), "b": unsafe.Offsetof(c.B),
		}},
		{"GhosttyStyleColor", unsafe.Sizeof(sc), unsafe.Alignof(sc), map[string]uintptr{
			"tag": unsafe.Offsetof(sc.Tag), "value": unsafe.Offsetof(sc.Value),
		}},
		{"GhosttyStyle", unsafe.Sizeof(cs), unsafe.Alignof(cs), map[string]uintptr{
			"size": unsafe.Offsetof(cs.Size), "fg_color": unsafe.Offsetof(cs.FG), "bg_color": unsafe.Offsetof(cs.BG),
			"underline_color": unsafe.Offsetof(cs.UnderlineColor), "bold": unsafe.Offsetof(cs.Bold),
			"italic": unsafe.Offsetof(cs.Italic), "faint": unsafe.Offsetof(cs.Faint), "blink": unsafe.Offsetof(cs.Blink),
			"inverse": unsafe.Offsetof(cs.Inverse), "invisible": unsafe.Offsetof(cs.Invisible),
			"strikethrough": unsafe.Offsetof(cs.Strike), "overline": unsafe.Offsetof(cs.Overline),
			"underline": unsafe.Offsetof(cs.Underline),
		}},
		{"GhosttyRenderStateColors", unsafe.Sizeof(fc), unsafe.Alignof(fc), map[string]uintptr{
			"size": unsafe.Offsetof(fc.Size), "background": unsafe.Offsetof(fc.Background),
			"foreground": unsafe.Offsetof(fc.Foreground), "cursor": unsafe.Offsetof(fc.Cursor),
			"cursor_has_value": unsafe.Offsetof(fc.HasCursor), "palette": unsafe.Offsetof(fc.Palette),
		}},
		{"GhosttyRenderStateCursor", unsafe.Sizeof(fcur), unsafe.Alignof(fcur), map[string]uintptr{
			"size": unsafe.Offsetof(fcur.Size), "viewport_has_value": unsafe.Offsetof(fcur.InView),
			"viewport_x": unsafe.Offsetof(fcur.X), "viewport_y": unsafe.Offsetof(fcur.Y),
			"wide_tail": unsafe.Offsetof(fcur.WideTail), "visible": unsafe.Offsetof(fcur.Visible),
			"blinking": unsafe.Offsetof(fcur.Blinking), "password_input": unsafe.Offsetof(fcur.Password),
			"visual_style": unsafe.Offsetof(fcur.Shape),
		}},
		{"GhosttyCellsView", unsafe.Sizeof(cv), unsafe.Alignof(cv), map[string]uintptr{
			"ptr": unsafe.Offsetof(cv.cells), "len": unsafe.Offsetof(cv.len),
		}},
		{"GhosttyRenderStateOverscan", unsafe.Sizeof(ov), unsafe.Alignof(ov), map[string]uintptr{
			"above": unsafe.Offsetof(ov.Above), "below": unsafe.Offsetof(ov.Below),
		}},
		{"GhosttyPoint", unsafe.Sizeof(gp), unsafe.Alignof(gp), map[string]uintptr{
			"tag": unsafe.Offsetof(gp.Tag), "value": unsafe.Offsetof(gp.X),
		}},
		{"GhosttyPointCoordinate", unsafe.Sizeof(pp), unsafe.Alignof(pp), map[string]uintptr{
			"x": unsafe.Offsetof(pp.X), "y": unsafe.Offsetof(pp.Y),
		}},
		{"GhosttyGridRef", unsafe.Sizeof(gr), unsafe.Alignof(gr), map[string]uintptr{
			"size": unsafe.Offsetof(gr.Size), "node": unsafe.Offsetof(gr.Node),
			"x": unsafe.Offsetof(gr.X), "y": unsafe.Offsetof(gr.Y),
		}},
		{"GhosttySelection", unsafe.Sizeof(ns), unsafe.Alignof(ns), map[string]uintptr{
			"size": unsafe.Offsetof(ns.Size), "start": unsafe.Offsetof(ns.Start),
			"end": unsafe.Offsetof(ns.End), "rectangle": unsafe.Offsetof(ns.Rectangular),
		}},
		{"GhosttyTerminalSelectionFormatOptions", unsafe.Sizeof(sf), unsafe.Alignof(sf), map[string]uintptr{
			"size": unsafe.Offsetof(sf.Size), "emit": unsafe.Offsetof(sf.Emit),
			"unwrap": unsafe.Offsetof(sf.Unwrap), "trim": unsafe.Offsetof(sf.Trim),
			"selection": unsafe.Offsetof(sf.Selection),
		}},
		{"GhosttyFormatterScreenExtra", unsafe.Sizeof(scf), unsafe.Alignof(scf), map[string]uintptr{
			"size": unsafe.Offsetof(scf.Size), "cursor": unsafe.Offsetof(scf.Cursor),
			"style": unsafe.Offsetof(scf.Style), "hyperlink": unsafe.Offsetof(scf.Hyperlink),
			"protection": unsafe.Offsetof(scf.Protection), "kitty_keyboard": unsafe.Offsetof(scf.KittyKeyboard),
			"charsets": unsafe.Offsetof(scf.Charsets),
		}},
		{"GhosttyFormatterTerminalExtra", unsafe.Sizeof(fe), unsafe.Alignof(fe), map[string]uintptr{
			"size": unsafe.Offsetof(fe.Size), "palette": unsafe.Offsetof(fe.Palette),
			"modes": unsafe.Offsetof(fe.Modes), "scrolling_region": unsafe.Offsetof(fe.Region),
			"tabstops": unsafe.Offsetof(fe.Tabs), "pwd": unsafe.Offsetof(fe.Directory),
			"keyboard": unsafe.Offsetof(fe.Keyboard), "screen": unsafe.Offsetof(fe.Screen),
		}},
		{"GhosttyFormatterTerminalOptions", unsafe.Sizeof(fo), unsafe.Alignof(fo), map[string]uintptr{
			"size": unsafe.Offsetof(fo.Size), "emit": unsafe.Offsetof(fo.Emit),
			"unwrap": unsafe.Offsetof(fo.Unwrap), "trim": unsafe.Offsetof(fo.Trim),
			"extra": unsafe.Offsetof(fo.Extra), "selection": unsafe.Offsetof(fo.Selection),
		}},
		{"GhosttyRenderStateRowSelection", unsafe.Sizeof(selr), unsafe.Alignof(selr), map[string]uintptr{
			"size": unsafe.Offsetof(selr.Size), "start_x": unsafe.Offsetof(selr.First), "end_x": unsafe.Offsetof(selr.Last),
		}},
		{"GhosttyTerminalModeConfig", unsafe.Sizeof(mv), unsafe.Alignof(mv), map[string]uintptr{
			"mode": unsafe.Offsetof(mv.Mode), "value": unsafe.Offsetof(mv.Enabled),
		}},
		{"GhosttyMouseEncoderSize", unsafe.Sizeof(ms), unsafe.Alignof(ms), map[string]uintptr{
			"size": unsafe.Offsetof(ms.Size), "screen_width": unsafe.Offsetof(ms.Width),
			"screen_height": unsafe.Offsetof(ms.Height), "cell_width": unsafe.Offsetof(ms.CellW),
			"cell_height": unsafe.Offsetof(ms.CellH), "padding_top": unsafe.Offsetof(ms.Top),
			"padding_bottom": unsafe.Offsetof(ms.Bottom), "padding_right": unsafe.Offsetof(ms.Right),
			"padding_left": unsafe.Offsetof(ms.Left),
		}},
		{"GhosttyMousePosition", unsafe.Sizeof(mp), unsafe.Alignof(mp), map[string]uintptr{
			"x": unsafe.Offsetof(mp.X), "y": unsafe.Offsetof(mp.Y),
		}},
		{"GhosttySizeReportSize", unsafe.Sizeof(cr), unsafe.Alignof(cr), map[string]uintptr{
			"rows": unsafe.Offsetof(cr.Rows), "columns": unsafe.Offsetof(cr.Cols),
			"cell_width": unsafe.Offsetof(cr.CellW), "cell_height": unsafe.Offsetof(cr.CellH),
		}},
		{"GhosttyKittyGraphicsPlacementRenderInfo", unsafe.Sizeof(pi), unsafe.Alignof(pi), map[string]uintptr{
			"size": unsafe.Offsetof(pi.Size), "pixel_width": unsafe.Offsetof(pi.Width),
			"pixel_height": unsafe.Offsetof(pi.Height), "grid_cols": unsafe.Offsetof(pi.Columns),
			"grid_rows": unsafe.Offsetof(pi.Rows), "viewport_col": unsafe.Offsetof(pi.Col),
			"viewport_row": unsafe.Offsetof(pi.Row), "viewport_visible": unsafe.Offsetof(pi.Visible),
			"source_x": unsafe.Offsetof(pi.X), "source_y": unsafe.Offsetof(pi.Y),
			"source_width": unsafe.Offsetof(pi.W), "source_height": unsafe.Offsetof(pi.H),
		}},
		{"GhosttySelectionGestureGeometry", unsafe.Sizeof(gg), unsafe.Alignof(gg), map[string]uintptr{
			"columns": unsafe.Offsetof(gg.Columns), "cell_width": unsafe.Offsetof(gg.CellWidth),
			"padding_left": unsafe.Offsetof(gg.PaddingLeft), "screen_height": unsafe.Offsetof(gg.ScreenHeight),
		}},
		{"GhosttySurfacePosition", unsafe.Sizeof(sp), unsafe.Alignof(sp), map[string]uintptr{
			"x": unsafe.Offsetof(sp.X), "y": unsafe.Offsetof(sp.Y),
		}},
	} {
		got, ok := m.Types[want.name]
		if !ok {
			t.Errorf("manifest missing struct %s", want.name)
			continue
		}
		if got.Size != want.size {
			t.Errorf("%s size: Go=%d, libghostty=%d", want.name, want.size, got.Size)
		}
		if got.Align != want.align {
			t.Errorf("%s align: Go=%d, libghostty=%d", want.name, want.align, got.Align)
		}
		for field, offset := range want.fields {
			f, ok := got.Fields[field]
			if !ok {
				t.Errorf("%s missing field %s in manifest", want.name, field)
				continue
			}
			if f.Offset != offset {
				t.Errorf("%s.%s offset: Go=%d, libghostty=%d", want.name, field, offset, f.Offset)
			}
		}
	}

	type enumSpec struct {
		typ, name string
		got       int64
	}
	for _, e := range []enumSpec{
		// GhosttyResult
		{"GhosttyResult", "SUCCESS", int64(abiSuccess)},
		{"GhosttyResult", "OUT_OF_SPACE", int64(outOfSpace)},
		{"GhosttyResult", "NO_VALUE", int64(noValue)},
		// GhosttyTerminalOption (value options + callback options)
		{"GhosttyTerminalOption", "WRITE_PTY", int64(callbackWritePTY)},
		{"GhosttyTerminalOption", "BELL", int64(callbackBell)},
		{"GhosttyTerminalOption", "SIZE", int64(callbackSize)},
		{"GhosttyTerminalOption", "COLOR_FOREGROUND", int64(termOptColorForeground)},
		{"GhosttyTerminalOption", "COLOR_BACKGROUND", int64(termOptColorBackground)},
		{"GhosttyTerminalOption", "COLOR_CURSOR", int64(termOptColorCursor)},
		{"GhosttyTerminalOption", "COLOR_PALETTE", int64(termOptColorPalette)},
		{"GhosttyTerminalOption", "KITTY_IMAGE_STORAGE_LIMIT", int64(termOptKittyImageStorageLimit)},
		{"GhosttyTerminalOption", "SELECTION", int64(termOptSelection)},
		{"GhosttyTerminalOption", "DEFAULT_CURSOR_STYLE", int64(termOptDefaultCursorStyle)},
		{"GhosttyTerminalOption", "DEFAULT_CURSOR_BLINK", int64(termOptDefaultCursorBlink)},
		{"GhosttyTerminalOption", "SCROLLBACK_MAX_BYTES", int64(termOptScrollbackMaxBytes)},
		{"GhosttyTerminalOption", "MODE_DEFAULT", int64(termOptModeDefault)},
		{"GhosttyTerminalOption", "RESIZE_PULL_SCROLLBACK", int64(termOptResizePullScrollback)},
		// GhosttyTerminalData
		{"GhosttyTerminalData", "CURSOR_X", int64(termQueryCursorX)},
		{"GhosttyTerminalData", "CURSOR_Y", int64(termQueryCursorY)},
		{"GhosttyTerminalData", "ACTIVE_SCREEN", int64(termQueryActiveScreen)},
		{"GhosttyTerminalData", "SCROLLBAR", int64(termQueryScrollbar)},
		{"GhosttyTerminalData", "MOUSE_TRACKING", int64(termQueryMouseTracking)},
		{"GhosttyTerminalData", "KITTY_GRAPHICS", int64(termQueryKittyGraphics)},
		{"GhosttyTerminalData", "MODE", int64(termQueryMode)},
		{"GhosttyTerminalData", "VT_GROUND", int64(termQueryVTGround)},
		// GhosttyTerminalScreen
		{"GhosttyTerminalScreen", "PRIMARY", int64(termScreenPrimary)},
		{"GhosttyTerminalScreen", "ALTERNATE", int64(termScreenAlternate)},
		// Cursor visual styles
		{"GhosttyTerminalCursorStyle", "BAR", int64(cursorStyleBar)},
		{"GhosttyTerminalCursorStyle", "BLOCK", int64(cursorStyleBlock)},
		{"GhosttyTerminalCursorStyle", "UNDERLINE", int64(cursorStyleUnderline)},
		{"GhosttyTerminalCursorStyle", "BLOCK_HOLLOW", int64(cursorStyleBlockHollow)},
		{"GhosttyRenderStateCursorVisualStyle", "BAR", int64(cursorStyleBar)},
		{"GhosttyRenderStateCursorVisualStyle", "BLOCK", int64(cursorStyleBlock)},
		{"GhosttyRenderStateCursorVisualStyle", "UNDERLINE", int64(cursorStyleUnderline)},
		{"GhosttyRenderStateCursorVisualStyle", "BLOCK_HOLLOW", int64(cursorStyleBlockHollow)},
		// Scroll & point tags
		{"GhosttyTerminalScrollViewportTag", "BOTTOM", int64(scrollViewportBottom)},
		{"GhosttyTerminalScrollViewportTag", "ROW", int64(scrollViewportRow)},
		{"GhosttyPointTag", "ACTIVE", int64(pointTagActive)},
		{"GhosttyPointTag", "SCREEN", int64(pointTagScreen)},
		// Render state options, data, dirty, rows, cells
		{"GhosttyRenderStateOption", "OVERSCAN", int64(renderStateOptOverscan)},
		{"GhosttyRenderStateData", "DIRTY", int64(renderStateDirty)},
		{"GhosttyRenderStateData", "ROW_ITERATOR", int64(renderStateRowIterator)},
		{"GhosttyRenderStateData", "CURSOR", int64(renderStateCursor)},
		{"GhosttyRenderStateData", "COLORS", int64(renderStateColors)},
		{"GhosttyRenderStateDirty", "FALSE", int64(renderDirtyFalse)},
		{"GhosttyRenderStateDirty", "PARTIAL", int64(renderDirtyPartial)},
		{"GhosttyRenderStateDirty", "FULL", int64(renderDirtyFull)},
		{"GhosttyRenderStateRowData", "DIRTY", int64(renderRowDirty)},
		{"GhosttyRenderStateRowData", "RAW", int64(renderRowRaw)},
		{"GhosttyRenderStateRowData", "CELLS", int64(renderRowCells)},
		{"GhosttyRenderStateRowData", "SELECTION", int64(renderRowSelection)},
		{"GhosttyRenderStateRowData", "CELLS_RAW", int64(renderRowCellsRaw)},
		{"GhosttyRenderStateRowData", "VIEWPORT_Y", int64(renderRowViewportY)},
		{"GhosttyRenderStateRowData", "ID", int64(renderRowID)},
		{"GhosttyRenderStateRowCellsData", "STYLE", int64(renderCellStyle)},
		{"GhosttyRenderStateRowCellsData", "GRAPHEMES_LEN", int64(renderCellGraphemesLen)},
		{"GhosttyRenderStateRowCellsData", "GRAPHEMES_BUF", int64(renderCellGraphemesBuf)},
		{"GhosttyRenderStateRowCellsData", "BG_COLOR", int64(renderCellBGColor)},
		{"GhosttyRenderStateRowCellsData", "FG_COLOR", int64(renderCellFGColor)},
		{"GhosttyRowData", "WRAP", int64(rowDataWrap)},
		// Kitty graphics
		{"GhosttyKittyGraphicsData", "PLACEMENT_ITERATOR", int64(kittyGraphicsPlacementIterator)},
		{"GhosttyKittyGraphicsImageData", "WIDTH", int64(kittyImageWidth)},
		{"GhosttyKittyGraphicsImageData", "HEIGHT", int64(kittyImageHeight)},
		{"GhosttyKittyGraphicsImageData", "FORMAT", int64(kittyImageFormatKey)},
		{"GhosttyKittyGraphicsImageData", "DATA_PTR", int64(kittyImageDataPtr)},
		{"GhosttyKittyGraphicsImageData", "DATA_LEN", int64(kittyImageDataLen)},
		{"GhosttyKittyGraphicsImageData", "GENERATION", int64(kittyImageGeneration)},
		{"GhosttyKittyImageFormat", "RGB", int64(kittyFormatRGB)},
		{"GhosttyKittyImageFormat", "RGBA", int64(kittyFormatRGBA)},
		{"GhosttyKittyImageFormat", "GRAY_ALPHA", int64(kittyFormatGrayAlpha)},
		{"GhosttyKittyImageFormat", "GRAY", int64(kittyFormatGray)},
		{"GhosttyKittyGraphicsPlacementData", "IMAGE_ID", int64(kittyPlacementImageID)},
		{"GhosttyKittyGraphicsPlacementData", "PLACEMENT_ID", int64(kittyPlacementID)},
		{"GhosttyKittyGraphicsPlacementData", "IS_VIRTUAL", int64(kittyPlacementIsVirtual)},
		{"GhosttyKittyGraphicsPlacementData", "X_OFFSET", int64(kittyPlacementXOffset)},
		{"GhosttyKittyGraphicsPlacementData", "Y_OFFSET", int64(kittyPlacementYOffset)},
		{"GhosttyKittyGraphicsPlacementData", "COLUMNS", int64(kittyPlacementColumns)},
		{"GhosttyKittyGraphicsPlacementData", "ROWS", int64(kittyPlacementRows)},
		{"GhosttyKittyGraphicsPlacementData", "Z", int64(kittyPlacementZ)},
		// Mouse & Key & Gesture & Formatter & StyleColor
		{"GhosttyMouseEncoderOption", "SIZE", int64(mouseOptSize)},
		{"GhosttyMouseEncoderOption", "ANY_BUTTON_PRESSED", int64(mouseOptAnyButtonPressed)},
		{"GhosttyMouseEncoderOption", "TRACK_LAST_CELL", int64(mouseOptTrackLastCell)},
		{"GhosttyMouseAction", "PRESS", int64(mouseActionPress)},
		{"GhosttyMouseAction", "RELEASE", int64(mouseActionRelease)},
		{"GhosttyMouseAction", "MOTION", int64(mouseActionMotion)},
		{"GhosttyMouseButton", "UNKNOWN", int64(mouseButtonUnknown)},
		{"GhosttyMouseButton", "LEFT", int64(mouseButtonLeft)},
		{"GhosttyMouseButton", "FOUR", int64(mouseButtonFour)},
		{"GhosttyMouseButton", "FIVE", int64(mouseButtonFive)},
		{"GhosttyKeyAction", "RELEASE", int64(keyActionRelease)},
		{"GhosttyKeyAction", "PRESS", int64(keyActionPress)},
		{"GhosttyKeyAction", "REPEAT", int64(keyActionRepeat)},
		{"GhosttyKey", "UNIDENTIFIED", int64(keyUnidentified)},
		{"GhosttyKey", "BACKQUOTE", int64(keyBackquote)},
		{"GhosttyKey", "BACKSLASH", int64(keyBackslash)},
		{"GhosttyKey", "BRACKET_LEFT", int64(keyBracketLeft)},
		{"GhosttyKey", "BRACKET_RIGHT", int64(keyBracketRight)},
		{"GhosttyKey", "COMMA", int64(keyComma)},
		{"GhosttyKey", "DIGIT_0", int64(keyDigit0)},
		{"GhosttyKey", "EQUAL", int64(keyEqual)},
		{"GhosttyKey", "A", int64(keyA)},
		{"GhosttyKey", "MINUS", int64(keyMinus)},
		{"GhosttyKey", "PERIOD", int64(keyPeriod)},
		{"GhosttyKey", "QUOTE", int64(keyQuote)},
		{"GhosttyKey", "SEMICOLON", int64(keySemicolon)},
		{"GhosttyKey", "SLASH", int64(keySlash)},
		{"GhosttyKey", "BACKSPACE", int64(keyBackspace)},
		{"GhosttyKey", "CONTEXT_MENU", int64(keyContextMenu)},
		{"GhosttyKey", "ENTER", int64(keyEnter)},
		{"GhosttyKey", "SPACE", int64(keySpace)},
		{"GhosttyKey", "TAB", int64(keyTab)},
		{"GhosttyKey", "DELETE", int64(keyDelete)},
		{"GhosttyKey", "END", int64(keyEnd)},
		{"GhosttyKey", "HOME", int64(keyHome)},
		{"GhosttyKey", "INSERT", int64(keyInsert)},
		{"GhosttyKey", "PAGE_DOWN", int64(keyPageDown)},
		{"GhosttyKey", "PAGE_UP", int64(keyPageUp)},
		{"GhosttyKey", "ARROW_DOWN", int64(keyArrowDown)},
		{"GhosttyKey", "ARROW_LEFT", int64(keyArrowLeft)},
		{"GhosttyKey", "ARROW_RIGHT", int64(keyArrowRight)},
		{"GhosttyKey", "ARROW_UP", int64(keyArrowUp)},
		{"GhosttyKey", "ESCAPE", int64(keyEscape)},
		{"GhosttyKey", "F1", int64(keyF1)},
		{"GhosttySelectionGestureEventType", "PRESS", int64(gestureEventPress)},
		{"GhosttySelectionGestureEventType", "RELEASE", int64(gestureEventRelease)},
		{"GhosttySelectionGestureEventType", "DRAG", int64(gestureEventDrag)},
		{"GhosttySelectionGestureEventOption", "REF", int64(gestureOptRef)},
		{"GhosttySelectionGestureEventOption", "POSITION", int64(gestureOptPosition)},
		{"GhosttySelectionGestureEventOption", "REPEAT_DISTANCE", int64(gestureOptRepeatDistance)},
		{"GhosttySelectionGestureEventOption", "TIME_NS", int64(gestureOptTimeNS)},
		{"GhosttySelectionGestureEventOption", "REPEAT_INTERVAL_NS", int64(gestureOptRepeatIntervalNS)},
		{"GhosttySelectionGestureEventOption", "RECTANGLE", int64(gestureOptRectangle)},
		{"GhosttySelectionGestureEventOption", "GEOMETRY", int64(gestureOptGeometry)},
		{"GhosttyFormatterFormat", "PLAIN", int64(formatterPlain)},
		{"GhosttyFormatterFormat", "VT", int64(formatterVT)},
		{"GhosttyStyleColorTag", "NONE", int64(styleColorNone)},
		{"GhosttyStyleColorTag", "PALETTE", int64(styleColorPalette)},
		{"GhosttyStyleColorTag", "RGB", int64(styleColorRGB)},
	} {
		typ, ok := m.Types[e.typ]
		if !ok {
			t.Errorf("manifest missing enum %s", e.typ)
			continue
		}
		want, ok := typ.Values[e.name]
		if !ok {
			t.Errorf("%s missing value %s in manifest", e.typ, e.name)
			continue
		}
		if e.got != want {
			t.Errorf("%s.%s = %d, manifest has %d", e.typ, e.name, e.got, want)
		}
	}
}

func TestGhosttyABILiveRoundTrip(t *testing.T) {
	g, err := newGrid(40, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.close)

	// Cursor position, styled cell colors, soft-wrap, and scrollbar round-trip.
	longURL := "https://burrow.example/" + strings.Repeat("path/", 64) + "end"
	g.write([]byte(
		"\x1b]8;;" + longURL + "\x1b\\link\x1b]8;;\x1b\\ " +
			"\x1b[38;2;12;34;56;48;2;78;90;12mRGB\x1b[0m\r\n" +
			strings.Repeat("x", 45) + "\r\n",
	))
	for i := range 12 {
		g.write(fmt.Appendf(nil, "line-%02d\r\n", i))
	}
	cx, cy := g.cursorPosition()
	if cx != 0 || cy != 7 {
		t.Fatalf("cursorPosition = (%d, %d), want (0, 7)", cx, cy)
	}
	bar, err := g.scrollbar()
	if err != nil {
		t.Fatal(err)
	}
	if bar.Len != 8 || bar.Total <= bar.Len || bar.Offset != bar.Total-bar.Len {
		t.Fatalf("unexpected scrollbar: %+v", bar)
	}

	// Scroll viewport to top row and back to bottom.
	g.at(0)
	topBar, err := g.scrollbar()
	if err != nil || topBar.Offset != 0 {
		t.Fatalf("at(0) scrollbar = %+v, err=%v", topBar, err)
	}
	// Hyperlink lookup on row 0 exercises the >256 byte outOfSpace retry path.
	ref, ok := g.refAt(1, 0)
	if !ok {
		t.Fatal("refAt(1, 0) failed")
	}
	term := &Terminal{g: g}
	if got := term.linkAt(&ref, 1, 0); got != longURL {
		t.Fatalf("OSC 8 hyperlink = %q, want %q", got, longURL)
	}

	// Selection round-trip through selectAll, setTerm(termOptSelection), frame, and selected().
	sel := nativeSelection{Size: unsafe.Sizeof(nativeSelection{})}
	if err := nativeError(g.selectAll(g.term, &sel)); err != nil {
		t.Fatalf("selectAll: %v", err)
	}
	if err := nativeError(g.setTerm(g.term, termOptSelection, unsafe.Pointer(&sel))); err != nil {
		t.Fatalf("setTerm(selection): %v", err)
	}
	if got := g.selected(); !strings.Contains(got, "link RGB") || !strings.Contains(got, "line-11") {
		t.Fatalf("selected() = %q", got)
	}
	layout := NewLayout(320, 160, 0, 0, 0, 8, 16)
	f, err := g.frame(layout, 1, frame{}, false)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	var sawSelected, sawWrapped, sawRGB bool
	for _, row := range f.rows {
		if row.selected {
			sawSelected = true
		}
		if row.wrapped {
			sawWrapped = true
		}
		for _, cell := range row.cells {
			if cell.text == "R" && cell.fg == ui.RGB(12, 34, 56) && cell.bg == ui.RGB(78, 90, 12) {
				sawRGB = true
			}
		}
	}
	if !sawSelected || !sawWrapped || !sawRGB {
		t.Fatalf("frame flags: selected=%v wrapped=%v rgb=%v", sawSelected, sawWrapped, sawRGB)
	}
	if err := nativeError(g.setTerm(g.term, termOptSelection, nil)); err != nil {
		t.Fatalf("clear selection: %v", err)
	}
	if got := g.selected(); got != "" {
		t.Fatalf("selection not cleared: %q", got)
	}

	// Scroll back to bottom and check alternate screen, mouse tracking, DEC modes, and VT ground state.
	g.scroll(g.term, scrollRequest{Tag: scrollViewportBottom})
	if g.alternate() || g.tracking() || g.mode(modeBracketedPaste) || g.mode(modeFocusEvent) {
		t.Fatal("unexpected modes active before enabling")
	}
	g.write([]byte("\x1b[?1049h\x1b[?1000h\x1b[?2004h\x1b[?1004h\x1b[?1007h"))
	if !g.alternate() || !g.tracking() || !g.mode(modeBracketedPaste) || !g.mode(modeFocusEvent) || !g.mode(modeAltScroll) {
		t.Fatalf("modes did not activate: alt=%v track=%v paste=%v focus=%v altScroll=%v",
			g.alternate(), g.tracking(), g.mode(modeBracketedPaste), g.mode(modeFocusEvent), g.mode(modeAltScroll))
	}
	var ground bool
	if err := nativeError(g.getTerm(g.term, termQueryVTGround, unsafe.Pointer(&ground))); err != nil || !ground {
		t.Fatalf("termQueryVTGround at ground = (%v, %v), want (true, nil)", ground, err)
	}
	g.write([]byte("\x1b[38;2;"))
	if err := nativeError(g.getTerm(g.term, termQueryVTGround, unsafe.Pointer(&ground))); err != nil || ground {
		t.Fatalf("termQueryVTGround mid-CSI = (%v, %v), want (false, nil)", ground, err)
	}
	g.write([]byte("1;2;3m\x1b[?1049l"))
	if g.alternate() {
		t.Fatal("failed to leave alternate screen")
	}

	// Kitty graphics ABI round-trip.
	if err := nativeError(g.resize(g.term, 40, 8, 8, 16)); err != nil {
		t.Fatal(err)
	}
	g.write(kittyRGBAEscape(7, 4, 4, 200, 100, 50, 255))
	kf, err := g.frame(layout, 1, frame{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(kf.pictures) != 1 || kf.bitmaps[7] == nil || kf.bitmaps[7].bytes != 4*4*4 {
		t.Fatalf("kitty frame = %d pictures, bitmaps=%+v", len(kf.pictures), kf.bitmaps)
	}
	w, h := kf.bitmaps[7].bitmap.Size()
	if w != 4 || h != 4 {
		t.Fatalf("decoded kitty bitmap size = %dx%d, want 4x4", w, h)
	}
}

func kittyRGBAEscape(id, width, height int, r, g, b, a byte) []byte {
	raw := make([]byte, width*height*4)
	for i := 0; i < len(raw); i += 4 {
		raw[i], raw[i+1], raw[i+2], raw[i+3] = r, g, b, a
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	const chunk = 4096
	var out bytes.Buffer
	for off := 0; off < len(encoded); off += chunk {
		end := min(off+chunk, len(encoded))
		more := 0
		if end < len(encoded) {
			more = 1
		}
		if off == 0 {
			fmt.Fprintf(&out, "\x1b_Ga=T,f=32,s=%d,v=%d,i=%d,q=2,m=%d;%s\x1b\\", width, height, id, more, encoded[off:end])
		} else {
			fmt.Fprintf(&out, "\x1b_Gm=%d;%s\x1b\\", more, encoded[off:end])
		}
	}
	return out.Bytes()
}

func newTestKittyTerminal(t *testing.T, budget *kittyBudget) *Terminal {
	t.Helper()
	r, w := io.Pipe()
	term, err := New(terminal.Options{
		Conn:  testStream{r, make(chan string, 16)},
		Theme: terminal.DarkTheme(),
		Font:  terminal.Font{Family: "monospace", Size: 13},
	}, 20, 8, func() {})
	if err != nil {
		w.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		term.Close()
		w.Close()
	})
	term.mu.Lock()
	term.g.kittyBudget = budget
	term.updateLayout(320, 200, 0, 0, 0, 1)
	term.mu.Unlock()
	return term
}

func TestKittyGlobalBudgetAccountingAndRelease(t *testing.T) {
	if maxKittyGlobalBytes != 256<<20 {
		t.Fatalf("maxKittyGlobalBytes = %d, want %d", maxKittyGlobalBytes, 256<<20)
	}

	const (
		imgSide  = 64
		imgBytes = imgSide * imgSide * 4 // 16 KiB decoded RGBA
	)
	shared := &kittyBudget{limit: imgBytes + imgBytes/2} // Room for 1 image across all panes, not 2.
	p1 := newTestKittyTerminal(t, shared)
	p2 := newTestKittyTerminal(t, shared)

	refresh := func(term *Terminal) frame {
		term.mu.Lock()
		defer term.mu.Unlock()
		term.refresh(term.animatedAt, true)
		return term.visible
	}

	// Pane 1 loads a 16 KiB image -> accepted and accounted.
	p1.Feed(kittyRGBAEscape(1, imgSide, imgSide, 255, 0, 0, 255))
	f1 := refresh(p1)
	if len(f1.pictures) != 1 || shared.usedBytes() != imgBytes {
		t.Fatalf("pane 1 load: pictures=%d used=%d, want 1 and %d", len(f1.pictures), shared.usedBytes(), imgBytes)
	}

	// Pane 2 tries to load another 16 KiB image -> rejected by global cap.
	p2.Feed(kittyRGBAEscape(1, imgSide, imgSide, 0, 255, 0, 255))
	f2 := refresh(p2)
	if len(f2.pictures) != 0 || shared.usedBytes() != imgBytes {
		t.Fatalf("pane 2 over global budget: pictures=%d used=%d, want 0 and %d", len(f2.pictures), shared.usedBytes(), imgBytes)
	}

	// Pane 1 deletes its image -> eviction releases its bytes from the global budget.
	p1.Feed([]byte("\x1b_Ga=d,d=A,q=2\x1b\\"))
	f1 = refresh(p1)
	if len(f1.pictures) != 0 || shared.usedBytes() != 0 {
		t.Fatalf("pane 1 eviction: pictures=%d used=%d, want 0 and 0", len(f1.pictures), shared.usedBytes())
	}

	// Pane 2 can now decode its image on the next refresh.
	p2.Feed([]byte(" "))
	f2 = refresh(p2)
	if len(f2.pictures) != 1 || shared.usedBytes() != imgBytes {
		t.Fatalf("pane 2 after eviction: pictures=%d used=%d, want 1 and %d", len(f2.pictures), shared.usedBytes(), imgBytes)
	}
	genBefore := f2.bitmaps[1].generation

	// In-place replacement of the same image ID releases stale generation bytes first.
	p2.Feed(kittyRGBAEscape(1, imgSide, imgSide, 0, 0, 255, 255))
	f2 = refresh(p2)
	if len(f2.pictures) != 1 || f2.bitmaps[1].generation == genBefore || shared.usedBytes() != imgBytes {
		t.Fatalf("pane 2 in-place replace: pictures=%d gen=%d->%d used=%d",
			len(f2.pictures), genBefore, f2.bitmaps[1].generation, shared.usedBytes())
	}

	// Resizing drops cached visible bitmaps and releases budget until the next refresh.
	p2.mu.Lock()
	p2.updateLayout(360, 220, 0, 0, 0, 1)
	p2.mu.Unlock()
	if got := shared.usedBytes(); got != 0 {
		t.Fatalf("after updateLayout: used=%d, want 0", got)
	}
	f2 = refresh(p2)
	if len(f2.pictures) != 1 || shared.usedBytes() != imgBytes {
		t.Fatalf("after post-resize refresh: pictures=%d used=%d, want 1 and %d", len(f2.pictures), shared.usedBytes(), imgBytes)
	}

	// Closing the pane releases its global budget exactly once.
	p2.Close()
	p2.Close()
	if got := shared.usedBytes(); got != 0 {
		t.Fatalf("after Close: used=%d, want 0", got)
	}

	// Default package-level globalKittyBudget integration check.
	baseline := globalKittyBudget.usedBytes()
	pGlobal := newTestKittyTerminal(t, nil)
	const smallSide = 32
	const smallBytes = smallSide * smallSide * 4
	pGlobal.Feed(kittyRGBAEscape(2, smallSide, smallSide, 10, 20, 30, 255))
	fg := refresh(pGlobal)
	if len(fg.pictures) != 1 || globalKittyBudget.usedBytes() != baseline+smallBytes {
		t.Fatalf("globalKittyBudget after feed: pictures=%d used=%d, want 1 and %d",
			len(fg.pictures), globalKittyBudget.usedBytes(), baseline+smallBytes)
	}
	pGlobal.Close()
	if got := globalKittyBudget.usedBytes(); got != baseline {
		t.Fatalf("globalKittyBudget after Close = %d, want %d", got, baseline)
	}

	// Concurrent reserve/release must never exceed limit or leak.
	conc := &kittyBudget{limit: 4096}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				if conc.tryReserve(1024) {
					if conc.usedBytes() > conc.limit {
						t.Errorf("concurrent budget exceeded limit: %d > %d", conc.usedBytes(), conc.limit)
					}
					conc.release(1024)
				}
			}
		}()
	}
	wg.Wait()
	if got := conc.usedBytes(); got != 0 {
		t.Fatalf("concurrent budget leaked %d bytes", got)
	}
}

func TestKittyBudgetReleasedOnWindowHiddenDetach(t *testing.T) {
	const (
		imgSide  = 64
		imgBytes = imgSide * imgSide * 4
	)
	shared := &kittyBudget{limit: imgBytes * 4}
	term := newTestKittyTerminal(t, shared)
	term.Feed(kittyRGBAEscape(1, imgSide, imgSide, 0, 128, 255, 255))

	tester := ui.NewTester(func(c *ui.Context) {
		View(c, term, 0, 0, 0).Fill()
	}, 320, 200)
	tester.Frame()
	if got := shared.usedBytes(); got != imgBytes {
		t.Fatalf("budget after visible render = %d, want %d", got, imgBytes)
	}

	tester.SetWindowHidden(true)
	tester.Frame()
	if got := shared.usedBytes(); got != 0 {
		t.Fatalf("budget after hidden detach = %d, want 0", got)
	}

	tester.SetWindowHidden(false)
	tester.Frame()
	if got := shared.usedBytes(); got != imgBytes {
		t.Fatalf("budget after re-show = %d, want %d", got, imgBytes)
	}
}
