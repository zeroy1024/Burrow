package desktop

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"image/png"
	"io"
	"math"
	"sync"

	"github.com/egoist/mygo"
	nativeterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

type sshFontCache struct {
	revision   uint64
	family     []string
	size       float32
	lineHeight float32
	font       nativeterm.Font
	valid      bool
}

type sshColorsKey struct {
	revision    uint64
	appTheme    *theme.Theme
	termCurrent *termtheme.Scheme
	bgSource    termtheme.BackgroundSource
	termScheme  string
}

type terminalSettingsState struct {
	mode        termtheme.Mode
	prefs       termtheme.Prefs
	followLight string
	followDark  string
	loadErr     error
	importing   bool
	imported    map[string]string
	revision    uint64
	fontCache   sshFontCache
	colorCache  map[sshColorsKey]nativeterm.Theme
	surfaces    *vt.SurfaceCache
}

func defaultTerminalSettings() terminalSettingsState {
	cfg := svccatalog.DefaultTerminalConfig()
	return terminalSettingsState{
		mode: cfg.Mode, prefs: cfg.Prefs,
		followLight: cfg.FollowLight, followDark: cfg.FollowDark,
		imported: map[string]string{},
		surfaces: vt.NewSurfaceCacheWithLimit(2 * maxTerminalPanes),
	}
}

func (a *app) applyTerminalSettings() {
	a.cellWidth = 0
	a.terminal.revision++
	a.terminal.fontCache = sshFontCache{}
	clear(a.terminal.colorCache)
	termtheme.SetFollowPair(a.terminal.followLight, a.terminal.followDark)
	termtheme.Apply(a.terminal.mode, theme.Current().IsDark)
}

func (a *app) changeTerminalSettings(change func()) {
	previous := a.terminal
	previousLineHeightEdited := a.prefs.LineHeightEdited
	change()
	if err := a.saveTerminalSettings(); err != nil {
		a.terminal = previous
		a.prefs.LineHeightEdited = previousLineHeightEdited
		a.terminalError = err
		return
	}
	a.applyTerminalSettings()
}

func (a *app) saveTerminalSettings() error {
	edited := a.prefs.LineHeightEdited
	if err := a.catalogSvc().UpdateTerminalPrefs(svccatalog.TerminalPrefsInput{
		Mode:             a.terminal.mode,
		FollowLight:      a.terminal.followLight,
		FollowDark:       a.terminal.followDark,
		Prefs:            a.terminal.prefs,
		LineHeightEdited: &edited,
	}); err != nil {
		return err
	}
	a.syncCatalogView()
	a.preferencesChanged()
	return nil
}

func (a *app) chooseTerminalTheme() {
	if err := a.catalogSvc().LoadErrors().Terminal; err != nil {
		a.terminalError = err
		return
	}
	a.terminal.importing = true
	window := a.window
	a.sshWorkers.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: window, Title: locales.T("messageImportTerminalColorScheme"), Message: locales.T("messageChooseAGhosttyColorSchemeFile")})
		var filename string
		var data []byte
		if err == nil && len(paths) > 0 {
			filename, data, err = a.persistImportedTheme(paths[0])
		}
		window.Update(func() {
			a.terminal.importing = false
			if err != nil {
				a.terminalError = err
				return
			}
			if filename != "" {
				a.activateImportedTheme(filename, data)
			}
		})
	})
}

func (a *app) persistImportedTheme(path string) (string, []byte, error) {
	filename, data, _, err := svccatalog.ReadImportedThemeFile(path)
	if err != nil {
		return "", nil, err
	}
	record, err := a.catalogSvc().CheckImportTerminalTheme(filename, data)
	if err != nil {
		return "", nil, err
	}
	if a.core != nil && a.core.Store() != nil {
		if err := a.core.SaveTheme(a.appCtx(), record); err != nil {
			return "", nil, err
		}
	}
	return filename, data, nil
}

func (a *app) activateImportedTheme(filename string, data []byte) {
	if _, _, err := a.catalogSvc().ImportTerminalTheme(filename, data, true); err != nil {
		a.terminalError = err
		return
	}
	a.syncCatalogView()
	a.preferencesChanged()
	a.applyTerminalSettings()
}

type terminalPreview struct {
	top  float32
	view *nativeterm.Terminal
	err  error
}

type terminalCaptureFrame struct {
	body       ui.Rect
	rootSize   ui.Point
	pixelScale float32
}

// Only the latest press owns pixels. Geometry is updated by painted native
// views, so a pointer event can crop the same frame without retaining Elements.
type terminalCaptureState struct {
	generation uint64
	pressed    bool
	fromTab    bool
	capturing  bool
	bound      bool
	handle     ui.Handle
	session    *remoteSession
	terminal   *sshTerminal
	bitmap     *ui.Bitmap
	cancel     context.CancelFunc
	reason     string
	strip      ui.Rect
	tabHandle  ui.Rect
	tabSource  *remoteSession
}

func (a *app) terminalCapturePressed(c *ui.Context) bool {
	s := &a.terminalCapture
	if !s.pressed || !a.terminalCaptureVisible(s.session) {
		return false
	}
	return s.capturing || !s.bound || c.Resolve(s.handle).Pressed()
}

func (a *app) terminalCaptureVisible(session *remoteSession) bool {
	tab := a.currentTab()
	return session != nil && !session.closing && session.terminal != nil && a.activeSection() == sectionSSH &&
		tab != nil && tab.Root.Find(session) != nil && (!tab.Maximized || tab.Focused == session)
}

func (a *app) recordTerminalCapture(c *ui.Context, session *remoteSession, output, card ui.Element, top, bottom float32) {
	rootWidth, rootHeight := c.Size()
	live := session.terminal
	output.DrawOver(func(painter *ui.Painter, _ ui.Rect) {
		if !output.Valid() || !card.Valid() {
			return
		}
		body, bounds, layout := output.Bounds(), card.Bounds(), card.LayoutBounds()
		if layout.W <= 0 || layout.H <= 0 {
			return
		}
		xScale, yScale := bounds.W/layout.W, bounds.H/layout.H
		side := 8 * xScale
		x0, y0 := max(body.X+side, bounds.X+side), max(body.Y, bounds.Y+top*yScale)
		x1, y1 := min(body.X+body.W-side, bounds.X+bounds.W-side), min(body.Y+body.H, bounds.Y+bounds.H-bottom*yScale)
		live.capture = terminalCaptureFrame{
			body:       ui.Rect{X: x0, Y: y0, W: max(0, x1-x0), H: max(0, y1-y0)},
			rootSize:   ui.Point{X: rootWidth, Y: rootHeight},
			pixelScale: painter.Scale(),
		}
	})
}

// captureTerminalPress runs only from the native pointer-down callback, before
// the drag changes the scene. CapturePage renders that displayed scene; PNG
// decoding and cropping are kept off the window thread.
func (a *app) captureTerminalPress(session *remoteSession, fromTab bool) {
	a.clearTerminalPreviews()
	s := &a.terminalCapture
	if !a.terminalCaptureVisible(session) {
		s.reason = locales.T("messageTheSourcePaneIsHiddenUsingAnIndependentTerminalStateSnapshot")
		return
	}
	frame := session.terminal.capture
	if frame.body.W <= 0 || frame.body.H <= 0 || frame.rootSize.X <= 0 || frame.rootSize.Y <= 0 {
		s.reason = locales.T("messageTheSourceTerminalHasNoRenderedContentYetUsingAnIndependentTerminalState")
		return
	}
	s.session, s.terminal, s.pressed, s.capturing = session, session.terminal, true, true
	s.fromTab = fromTab
	data, err := a.window.CapturePage()
	s.capturing = false
	if err != nil {
		s.reason = locales.T("messageUnableToCaptureSourceTerminal") + err.Error()
		return
	}
	// CapturePage may refresh a held scene. The DrawOver metadata then belongs
	// to that same refreshed scene rather than to its preceding layout.
	frame = s.terminal.capture
	ctx, cancel := context.WithCancel(a.ctx)
	s.cancel = cancel
	generation, terminal := s.generation, s.terminal
	a.sshWorkers.Go(func() {
		dispatched := false
		defer func() {
			if !dispatched {
				cancel()
			}
		}()
		if ctx.Err() != nil {
			return
		}
		cropped, err := cropTerminalCapture(data, frame)
		if ctx.Err() != nil {
			return
		}
		dispatched = true
		a.window.Update(func() {
			defer cancel()
			if ctx.Err() != nil || s.generation != generation || s.session != session || session.terminal != terminal {
				return
			}
			s.cancel = nil
			if err != nil {
				s.reason = locales.T("messageUnableToCropSourceTerminal") + err.Error()
				return
			}
			s.bitmap = ui.NewBitmap(cropped)
			if preview := a.terminalPreviews[session]; preview != nil {
				if preview.view != nil {
					preview.view.Close()
				}
				delete(a.terminalPreviews, session)
			}
		})
	})
}

func cropTerminalCapture(data []byte, frame terminalCaptureFrame) (*image.RGBA, error) {
	source, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	bounds := source.Bounds()
	xScale, yScale := float64(frame.pixelScale), float64(frame.pixelScale)
	r := frame.body
	// Round inward: no pixel outside this native body may bring in a neighbour,
	// an identity header or a footer.
	crop := image.Rect(bounds.Min.X+int(math.Ceil(float64(r.X)*xScale)), bounds.Min.Y+int(math.Ceil(float64(r.Y)*yScale)),
		bounds.Min.X+int(math.Floor(float64(r.X+r.W)*xScale)), bounds.Min.Y+int(math.Floor(float64(r.Y+r.H)*yScale)))
	if crop.Empty() || !crop.In(bounds) {
		return nil, locales.Errf("messageTerminalContentExtendsBeyondTheCapturedWindow")
	}
	result := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	draw.Draw(result, result.Bounds(), source, crop.Min, draw.Src)
	return result, nil
}

func (a *app) captureTerminalTabPress(ev ui.InputEvent) {
	s := &a.terminalCapture
	x, y := s.strip.X+ev.X, s.strip.Y+ev.Y
	r := s.tabHandle
	session := s.tabSource
	tab := a.currentTab()
	if tab == nil || tab.Root.Count() > 1 || tab.Focused != session || x < r.X || y < r.Y || x >= r.X+r.W || y >= r.Y+r.H {
		session = nil
	}
	a.captureTerminalPress(session, true)
}

// The preview never reads or writes a shell. Read waits until disposal so the
// emulator stays on its captured screen; generated replies are discarded.
type terminalPreviewConn struct {
	done chan struct{}
	once sync.Once
}

func (p *terminalPreviewConn) Read(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	<-p.done
	return 0, io.EOF
}

func (p *terminalPreviewConn) Write(data []byte) (int, error) { return len(data), nil }

func (p *terminalPreviewConn) Resize(int, int) error { return nil }

func (p *terminalPreviewConn) Close() error {
	p.once.Do(func() { close(p.done) })
	return nil
}

func newTerminalPreview(live *sshTerminal, background ui.Color) *terminalPreview {
	snapshot, err := live.view.Snapshot()
	if err != nil {
		return &terminalPreview{err: err}
	}
	colors := live.colors
	colors.Background = background
	conn := &terminalPreviewConn{done: make(chan struct{})}
	view, err := nativeterm.New(nativeterm.Options{
		Conn: conn, ResizeByConn: true, Font: snapshot.Font, Theme: &colors,
		Padding: nativeterm.Padding{X: -1, Y: -1}, Transparent: true,
		NoBlink: true, NoDefaultKeybinds: true, NoClipboardWrite: true, ClipboardRead: nativeterm.ClipboardDeny,
	})
	if err != nil {
		conn.Close()
		return &terminalPreview{top: snapshot.TopInset, err: err}
	}
	view.Resize(snapshot.Columns, snapshot.Rows)
	view.Feed(snapshot.Data)
	return &terminalPreview{view: view, top: snapshot.TopInset}
}

func (a *app) nativeTerminalDragContents(c *ui.Context, session *remoteSession, viewport terminalDragViewport, width, height float32, background ui.Color) bool {
	if session.terminal == nil {
		return false
	}
	if capture := &a.terminalCapture; capture.session == session && capture.terminal == session.terminal && capture.bitmap != nil {
		a.capturedTerminalDragContents(c, capture.bitmap, viewport, width, height)
		return true
	}
	if a.terminalPreviews == nil {
		a.terminalPreviews = make(map[*remoteSession]*terminalPreview)
	}
	preview := a.terminalPreviews[session]
	if preview == nil {
		preview = newTerminalPreview(session.terminal, background)
		a.terminalPreviews[session] = preview
	}
	sourceWidth := viewport.Width
	sourceHeight := viewport.BodyHeight
	scale := min(width/sourceWidth, height/sourceHeight)
	ui.Box(c).Size(width, height).Clip().PassThrough().Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Size(sourceWidth, sourceHeight).
			Scale(scale, scale).TransformOrigin(0, 0).Clip().PassThrough().Children(func() {
			ui.Box(c).Absolute().Left(8).Top(preview.top).
				Width(sourceWidth - 2*8).Height(max(1, sourceHeight-preview.top)).Clip().PassThrough().Children(func() {
				if preview.err != nil {
					uikit.Text(
						c,
						locales.T("messageUnableToDisplayTerminalSnapshot")+preview.err.Error(),
						uikit.TextProps{Style: uikit.TextSmall},
					).PassThrough()
					return
				}
				nativeterm.View(c, preview.view).Fill().PassThrough().Unselectable().InputMethod(false).
					HandleInput(nil).ContextMenu(func(*ui.Menu) {})
			})
		})
	})
	return true
}

func (a *app) capturedTerminalDragContents(c *ui.Context, bitmap *ui.Bitmap, viewport terminalDragViewport, width, height float32) {
	side := float32(8)
	contentWidth := viewport.Width - 2*side
	pixelWidth, pixelHeight := bitmap.Size()
	// The capture already spans the body between the bars, including any
	// visible partial rows. Fit that image without cropping it a second time.
	contentHeight := contentWidth * float32(pixelHeight) / float32(pixelWidth)
	scale := min(width/viewport.Width, height/contentHeight)
	ui.Box(c).Size(width, height).Clip().PassThrough().Children(func() {
		ui.Image(c, bitmap).Absolute().Left(side*scale).Top(0).Size(contentWidth*scale, contentHeight*scale).PassThrough()
	})
}

func (a *app) clearTerminalPreviews() {
	s := &a.terminalCapture
	if s.cancel != nil {
		s.cancel()
	}
	// NewBitmap owns its Go pixels; dropping the sole gesture reference lets
	// the SDK retire the texture with the last scene that used it.
	s.generation++
	s.pressed, s.capturing, s.bound, s.fromTab = false, false, false, false
	s.session, s.terminal, s.bitmap, s.cancel, s.reason = nil, nil, nil, nil, ""
	for session, preview := range a.terminalPreviews {
		if preview.view != nil {
			preview.view.Close()
		}
		delete(a.terminalPreviews, session)
	}
}
