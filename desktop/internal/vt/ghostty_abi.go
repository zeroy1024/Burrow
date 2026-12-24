package vt

// Typed C ABI constants and mirrored structs for the libghostty-vt revision
// bundled by github.com/egoist/mygo/plugins/terminal. All values and struct
// layouts are verified against ghostty_type_json in abi_test.go.

// GhosttyResult codes checked explicitly by callers.
const (
	abiSuccess int32 = 0  // GHOSTTY_SUCCESS
	outOfSpace int32 = -3 // GHOSTTY_OUT_OF_SPACE
	noValue    int32 = -4 // GHOSTTY_NO_VALUE
)

// termOption maps to GhosttyTerminalOption (value-pointer options passed to ghostty_terminal_set).
type termOption int32

const (
	termOptColorForeground        termOption = 11 // GHOSTTY_TERMINAL_OPT_COLOR_FOREGROUND
	termOptColorBackground        termOption = 12 // GHOSTTY_TERMINAL_OPT_COLOR_BACKGROUND
	termOptColorCursor            termOption = 13 // GHOSTTY_TERMINAL_OPT_COLOR_CURSOR
	termOptColorPalette           termOption = 14 // GHOSTTY_TERMINAL_OPT_COLOR_PALETTE
	termOptKittyImageStorageLimit termOption = 15 // GHOSTTY_TERMINAL_OPT_KITTY_IMAGE_STORAGE_LIMIT
	termOptSelection              termOption = 21 // GHOSTTY_TERMINAL_OPT_SELECTION
	termOptDefaultCursorStyle     termOption = 22 // GHOSTTY_TERMINAL_OPT_DEFAULT_CURSOR_STYLE
	termOptDefaultCursorBlink     termOption = 23 // GHOSTTY_TERMINAL_OPT_DEFAULT_CURSOR_BLINK
	termOptScrollbackMaxBytes     termOption = 27 // GHOSTTY_TERMINAL_OPT_SCROLLBACK_MAX_BYTES
	termOptModeDefault            termOption = 33 // GHOSTTY_TERMINAL_OPT_MODE_DEFAULT
	termOptResizePullScrollback   termOption = 40 // GHOSTTY_TERMINAL_OPT_RESIZE_PULL_SCROLLBACK
)

// callbackKey maps to the callback subset of GhosttyTerminalOption passed by
// function pointer via setPointer.
type callbackKey int32

const (
	callbackWritePTY callbackKey = 1 // GHOSTTY_TERMINAL_OPT_WRITE_PTY
	callbackBell     callbackKey = 2 // GHOSTTY_TERMINAL_OPT_BELL
	callbackSize     callbackKey = 6 // GHOSTTY_TERMINAL_OPT_SIZE
)

// termQuery maps to GhosttyTerminalData passed to ghostty_terminal_get.
type termQuery int32

const (
	termQueryCursorX       termQuery = 3  // GHOSTTY_TERMINAL_DATA_CURSOR_X
	termQueryCursorY       termQuery = 4  // GHOSTTY_TERMINAL_DATA_CURSOR_Y
	termQueryActiveScreen  termQuery = 6  // GHOSTTY_TERMINAL_DATA_ACTIVE_SCREEN
	termQueryScrollbar     termQuery = 9  // GHOSTTY_TERMINAL_DATA_SCROLLBAR
	termQueryMouseTracking termQuery = 11 // GHOSTTY_TERMINAL_DATA_MOUSE_TRACKING
	termQueryKittyGraphics termQuery = 30 // GHOSTTY_TERMINAL_DATA_KITTY_GRAPHICS
	termQueryMode          termQuery = 37 // GHOSTTY_TERMINAL_DATA_MODE
	termQueryVTGround      termQuery = 38 // GHOSTTY_TERMINAL_DATA_VT_GROUND
)

// termScreen maps to GhosttyTerminalScreen.
type termScreen int32

const (
	termScreenPrimary   termScreen = 0 // GHOSTTY_TERMINAL_SCREEN_PRIMARY
	termScreenAlternate termScreen = 1 // GHOSTTY_TERMINAL_SCREEN_ALTERNATE
)

// cursorVisualStyle maps to GhosttyTerminalCursorStyle and GhosttyRenderStateCursorVisualStyle.
type cursorVisualStyle int32

const (
	cursorStyleBar         cursorVisualStyle = 0
	cursorStyleBlock       cursorVisualStyle = 1
	cursorStyleUnderline   cursorVisualStyle = 2
	cursorStyleBlockHollow cursorVisualStyle = 3
)

// terminalMode encodes DEC private terminal modes (GhosttyMode).
type terminalMode uint16

const (
	modeFocusEvent      terminalMode = 1004
	modeAltScroll       terminalMode = 1007
	modeBracketedPaste  terminalMode = 2004
	modeGraphemeCluster terminalMode = 2027
)

// scrollViewportTag maps to GhosttyTerminalScrollViewportTag.
type scrollViewportTag int32

const (
	scrollViewportBottom scrollViewportTag = 1 // GHOSTTY_SCROLL_VIEWPORT_BOTTOM
	scrollViewportRow    scrollViewportTag = 3 // GHOSTTY_SCROLL_VIEWPORT_ROW
)

// pointTag maps to GhosttyPointTag.
type pointTag int32

const (
	pointTagActive pointTag = 0 // GHOSTTY_POINT_TAG_ACTIVE
	pointTagScreen pointTag = 2 // GHOSTTY_POINT_TAG_SCREEN
)

// renderStateOption maps to GhosttyRenderStateOption passed to ghostty_render_state_set.
type renderStateOption int32

const (
	renderStateOptOverscan renderStateOption = 1 // GHOSTTY_RENDER_STATE_OPTION_OVERSCAN
)

// renderStateKey maps to GhosttyRenderStateData passed to ghostty_render_state_get.
type renderStateKey int32

const (
	renderStateDirty       renderStateKey = 3  // GHOSTTY_RENDER_STATE_DATA_DIRTY
	renderStateRowIterator renderStateKey = 4  // GHOSTTY_RENDER_STATE_DATA_ROW_ITERATOR
	renderStateCursor      renderStateKey = 18 // GHOSTTY_RENDER_STATE_DATA_CURSOR
	renderStateColors      renderStateKey = 19 // GHOSTTY_RENDER_STATE_DATA_COLORS
)

// renderStateDirtyState maps to GhosttyRenderStateDirty.
type renderStateDirtyState int32

const (
	renderDirtyFalse   renderStateDirtyState = 0
	renderDirtyPartial renderStateDirtyState = 1
	renderDirtyFull    renderStateDirtyState = 2
)

// renderRowKey maps to GhosttyRenderStateRowData passed to ghostty_render_state_row_get.
type renderRowKey int32

const (
	renderRowDirty     renderRowKey = 1 // GHOSTTY_RENDER_STATE_ROW_DATA_DIRTY
	renderRowRaw       renderRowKey = 2 // GHOSTTY_RENDER_STATE_ROW_DATA_RAW
	renderRowCells     renderRowKey = 3 // GHOSTTY_RENDER_STATE_ROW_DATA_CELLS
	renderRowSelection renderRowKey = 4 // GHOSTTY_RENDER_STATE_ROW_DATA_SELECTION
	renderRowCellsRaw  renderRowKey = 5 // GHOSTTY_RENDER_STATE_ROW_DATA_CELLS_RAW
	renderRowViewportY renderRowKey = 6 // GHOSTTY_RENDER_STATE_ROW_DATA_VIEWPORT_Y
	renderRowID        renderRowKey = 7 // GHOSTTY_RENDER_STATE_ROW_DATA_ID
)

// renderCellKey maps to GhosttyRenderStateRowCellsData passed to ghostty_render_state_row_cells_get.
type renderCellKey int32

const (
	renderCellStyle        renderCellKey = 2 // GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_STYLE
	renderCellGraphemesLen renderCellKey = 3 // GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_GRAPHEMES_LEN
	renderCellGraphemesBuf renderCellKey = 4 // GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_GRAPHEMES_BUF
	renderCellBGColor      renderCellKey = 5 // GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_BG_COLOR
	renderCellFGColor      renderCellKey = 6 // GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_FG_COLOR
)

// rowDataKey maps to GhosttyRowData passed to ghostty_row_get.
type rowDataKey int32

const (
	rowDataWrap rowDataKey = 1 // GHOSTTY_ROW_DATA_WRAP
)

// kittyGraphicsKey maps to GhosttyKittyGraphicsData passed to ghostty_kitty_graphics_get.
type kittyGraphicsKey int32

const (
	kittyGraphicsPlacementIterator kittyGraphicsKey = 1 // GHOSTTY_KITTY_GRAPHICS_DATA_PLACEMENT_ITERATOR
)

// kittyImageKey maps to GhosttyKittyGraphicsImageData passed to ghostty_kitty_graphics_image_get.
type kittyImageKey int32

const (
	kittyImageWidth      kittyImageKey = 3 // GHOSTTY_KITTY_IMAGE_DATA_WIDTH
	kittyImageHeight     kittyImageKey = 4 // GHOSTTY_KITTY_IMAGE_DATA_HEIGHT
	kittyImageFormatKey  kittyImageKey = 5 // GHOSTTY_KITTY_IMAGE_DATA_FORMAT
	kittyImageDataPtr    kittyImageKey = 7 // GHOSTTY_KITTY_IMAGE_DATA_DATA_PTR
	kittyImageDataLen    kittyImageKey = 8 // GHOSTTY_KITTY_IMAGE_DATA_DATA_LEN
	kittyImageGeneration kittyImageKey = 9 // GHOSTTY_KITTY_IMAGE_DATA_GENERATION
)

// kittyImageFormat maps to GhosttyKittyImageFormat.
type kittyImageFormat int32

const (
	kittyFormatRGB       kittyImageFormat = 0 // GHOSTTY_KITTY_IMAGE_FORMAT_RGB
	kittyFormatRGBA      kittyImageFormat = 1 // GHOSTTY_KITTY_IMAGE_FORMAT_RGBA
	kittyFormatGrayAlpha kittyImageFormat = 3 // GHOSTTY_KITTY_IMAGE_FORMAT_GRAY_ALPHA
	kittyFormatGray      kittyImageFormat = 4 // GHOSTTY_KITTY_IMAGE_FORMAT_GRAY
)

// kittyPlacementKey maps to GhosttyKittyGraphicsPlacementData passed to ghostty_kitty_graphics_placement_get.
type kittyPlacementKey int32

const (
	kittyPlacementImageID   kittyPlacementKey = 1  // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_IMAGE_ID
	kittyPlacementID        kittyPlacementKey = 2  // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_PLACEMENT_ID
	kittyPlacementIsVirtual kittyPlacementKey = 3  // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_IS_VIRTUAL
	kittyPlacementXOffset   kittyPlacementKey = 4  // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_X_OFFSET
	kittyPlacementYOffset   kittyPlacementKey = 5  // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_Y_OFFSET
	kittyPlacementColumns   kittyPlacementKey = 10 // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_COLUMNS
	kittyPlacementRows      kittyPlacementKey = 11 // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_ROWS
	kittyPlacementZ         kittyPlacementKey = 12 // GHOSTTY_KITTY_GRAPHICS_PLACEMENT_DATA_Z
)

// mouseOptKey maps to GhosttyMouseEncoderOption passed to ghostty_mouse_encoder_setopt.
type mouseOptKey int32

const (
	mouseOptSize             mouseOptKey = 2 // GHOSTTY_MOUSE_ENCODER_OPT_SIZE
	mouseOptAnyButtonPressed mouseOptKey = 3 // GHOSTTY_MOUSE_ENCODER_OPT_ANY_BUTTON_PRESSED
	mouseOptTrackLastCell    mouseOptKey = 4 // GHOSTTY_MOUSE_ENCODER_OPT_TRACK_LAST_CELL
)

// mouseAction maps to GhosttyMouseAction.
type mouseAction int32

const (
	mouseActionPress   mouseAction = 0
	mouseActionRelease mouseAction = 1
	mouseActionMotion  mouseAction = 2
)

// mouseButton maps to GhosttyMouseButton.
type mouseButton int32

const (
	mouseButtonUnknown mouseButton = 0
	mouseButtonLeft    mouseButton = 1
	mouseButtonFour    mouseButton = 4
	mouseButtonFive    mouseButton = 5
)

// keyAction maps to GhosttyKeyAction.
type keyAction int32

const (
	keyActionRelease keyAction = 0
	keyActionPress   keyAction = 1
	keyActionRepeat  keyAction = 2
)

// ghosttyKey maps to GhosttyKey physical key codes.
type ghosttyKey int32

const (
	keyUnidentified ghosttyKey = 0
	keyBackquote    ghosttyKey = 1
	keyBackslash    ghosttyKey = 2
	keyBracketLeft  ghosttyKey = 3
	keyBracketRight ghosttyKey = 4
	keyComma        ghosttyKey = 5
	keyDigit0       ghosttyKey = 6
	keyEqual        ghosttyKey = 16
	keyA            ghosttyKey = 20
	keyMinus        ghosttyKey = 46
	keyPeriod       ghosttyKey = 47
	keyQuote        ghosttyKey = 48
	keySemicolon    ghosttyKey = 49
	keySlash        ghosttyKey = 50
	keyBackspace    ghosttyKey = 53
	keyContextMenu  ghosttyKey = 55
	keyEnter        ghosttyKey = 58
	keySpace        ghosttyKey = 63
	keyTab          ghosttyKey = 64
	keyDelete       ghosttyKey = 68
	keyEnd          ghosttyKey = 69
	keyHome         ghosttyKey = 71
	keyInsert       ghosttyKey = 72
	keyPageDown     ghosttyKey = 73
	keyPageUp       ghosttyKey = 74
	keyArrowDown    ghosttyKey = 75
	keyArrowLeft    ghosttyKey = 76
	keyArrowRight   ghosttyKey = 77
	keyArrowUp      ghosttyKey = 78
	keyEscape       ghosttyKey = 120
	keyF1           ghosttyKey = 121
)

// gestureEventType maps to GhosttySelectionGestureEventType.
type gestureEventType int32

const (
	gestureEventPress   gestureEventType = 0
	gestureEventRelease gestureEventType = 1
	gestureEventDrag    gestureEventType = 2
)

// gestureEventOption maps to GhosttySelectionGestureEventOption.
type gestureEventOption int32

const (
	gestureOptRef              gestureEventOption = 0
	gestureOptPosition         gestureEventOption = 1
	gestureOptRepeatDistance   gestureEventOption = 2
	gestureOptTimeNS           gestureEventOption = 3
	gestureOptRepeatIntervalNS gestureEventOption = 4
	gestureOptRectangle        gestureEventOption = 7
	gestureOptGeometry         gestureEventOption = 8
)

// formatterFormat maps to GhosttyFormatterFormat.
type formatterFormat int32

const (
	formatterPlain formatterFormat = 0
	formatterVT    formatterFormat = 1
)

// styleColorTag maps to GhosttyStyleColorTag.
type styleColorTag int32

const (
	styleColorNone    styleColorTag = 0
	styleColorPalette styleColorTag = 1
	styleColorRGB     styleColorTag = 2
)

// C ABI structs mirrored from libghostty-vt.

type scrollRequest struct {
	Tag     scrollViewportTag
	Padding int32
	Value   [2]uint64
}

type scrollRange struct{ Total, Offset, Len uint64 }

type rowID [2]uint64

type rgb struct{ R, G, B uint8 }

type styleColor struct {
	_     [0]uint64 // match C union 8-byte alignment
	Tag   styleColorTag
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
	Shape                                 cursorVisualStyle
}

// Packed GhosttyCell content starts after the low tag bits.
const (
	cellContentShift = 2
	cellContentMask  = 1<<cellContentShift - 1
	cellBGPalette    = 2 // GHOSTTY_CELL_CONTENT_TAG_BG_COLOR_PALETTE
)

type cellsView struct {
	cells *uint64
	len   uintptr
}

type overscanRequest struct {
	Above, Below uint16
}

type gridPoint struct {
	Tag pointTag
	_   uint32
	X   uint16
	_   uint16
	Y   uint32
	_   uint64
}

type pagePoint struct {
	X uint16
	Y uint32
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
	Emit         formatterFormat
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
	Emit         formatterFormat
	Unwrap, Trim bool
	Extra        formatExtra
	Selection    uintptr
}

type selectionRange struct {
	Size        uintptr
	First, Last uint16
}

type modeValue struct {
	Mode    terminalMode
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

type placementInfo struct {
	Size                         uintptr
	Width, Height, Columns, Rows uint32
	Col, Row                     int32
	Visible                      bool
	X, Y, W, H                   uint32
}

type gestureGeometry struct {
	Columns, CellWidth, PaddingLeft, ScreenHeight uint32
}

type surfacePos struct{ X, Y float64 }
