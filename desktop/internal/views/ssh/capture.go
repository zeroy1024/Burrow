package sshview

import (
	"io"
	"math"
	"sync"

	nativeterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

type terminalPreview struct {
	top  float32
	view *vt.Terminal
	err  error
}

// Only the first lifted frame uses this effect. Copy the visible body of
// the cached card before the source is hidden or reused after the drop.
type terminalCapture struct {
	terminal    *sshTerminal
	top, bottom float32
	bitmap      *ui.Bitmap
	missed      bool
}

func (*terminalCapture) EffectMargin() ui.Point { return ui.Point{} }

func (capture *terminalCapture) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	if capture.bitmap != nil {
		return
	}
	scale := p.Scale()
	x := float32(math.Ceil(float64(inset.X + terminalInset*scale)))
	y := float32(math.Ceil(float64(inset.Y + capture.top*scale)))
	w := int(inset.X + (box.W-terminalInset)*scale - x)
	h := int(inset.Y + (box.H-capture.bottom)*scale - y)
	if w <= 0 || h <= 0 {
		return
	}
	canvas := ui.NewCanvas(w, h)
	canvas.Draw(p, func(cp *ui.Painter) {
		dst := ui.Rect{W: float32(w), H: float32(h)}
		cp.ImageRegion(content, ui.Rect{X: x, Y: y, W: dst.W, H: dst.H}, dst, ui.ImageOptions{})
	})
	capture.bitmap = canvas.Bitmap()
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
	view, err := vt.NewWithPalette(nativeterm.Options{
		Conn: conn, Font: snapshot.Font, Theme: &colors, Transparent: true,
		NoClipboardWrite: true, ClipboardRead: nativeterm.ClipboardDeny,
	}, snapshot.Columns, snapshot.Rows, nil, live.extended)
	if err != nil {
		conn.Close()
		return &terminalPreview{top: snapshot.TopInset, err: err}
	}
	view.Feed(snapshot.Data)
	return &terminalPreview{view: view, top: snapshot.TopInset}
}

func (v *View) nativeTerminalDragContents(c *ui.Context, session *remoteSession, viewport terminalDragViewport, width, height float32, background ui.Color) bool {
	if session.terminal == nil {
		return false
	}
	if d := v.drag; d != nil && d.session == session && d.capture != nil && d.capture.terminal == session.terminal && !d.capture.missed {
		capture := d.capture
		// The source paints before the drag overlay in the same frame.
		ui.Box(c).Size(width, height).Clip().PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
			if capture.bitmap == nil {
				// A culled or oversized source has no effect texture.
				capture.missed = true
				c.Invalidate()
				return
			}
			drawTerminalCapture(p, r, capture.bitmap, viewport.Width)
		})
		return true
	}
	if v.terminalPreviews == nil {
		v.terminalPreviews = make(map[*remoteSession]*terminalPreview)
	}
	preview := v.terminalPreviews[session]
	if preview == nil {
		preview = newTerminalPreview(session.terminal, background)
		v.terminalPreviews[session] = preview
	}
	sourceWidth := viewport.Width
	sourceHeight := viewport.BodyHeight
	scale := min(width/sourceWidth, height/sourceHeight)
	ui.Box(c).Size(width, height).Clip().PassThrough().Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Size(sourceWidth, sourceHeight).
			Scale(scale, scale).TransformOrigin(0, 0).Clip().PassThrough().Children(func() {
			ui.Box(c).Absolute().Left(terminalInset).Top(preview.top).
				Width(sourceWidth - 2*terminalInset).Height(max(1, sourceHeight-preview.top)).Clip().PassThrough().Children(func() {
				if preview.err != nil {
					uikit.Text(
						c,
						locales.T("messageUnableToDisplayTerminalSnapshot")+preview.err.Error(),
						uikit.TextProps{Style: uikit.TextSmall},
					).PassThrough()
					return
				}
				ui.Box(c).Fill().PassThrough().Draw(preview.view.DrawPreview)
			})
		})
	})
	return true
}

func drawTerminalCapture(p *ui.Painter, r ui.Rect, bitmap *ui.Bitmap, width float32) {
	w := width - 2*terminalInset
	pixelsX, pixelsY := bitmap.Size()
	h := w * float32(pixelsY) / float32(pixelsX)
	scale := min(r.W/width, r.H/h)
	p.ImageRegion(bitmap, ui.Rect{}, ui.Rect{X: r.X + terminalInset*scale, Y: r.Y, W: w * scale, H: h * scale}, ui.ImageOptions{})
}

func (v *View) clearTerminalPreviews() {
	for session, preview := range v.terminalPreviews {
		if preview.view != nil {
			preview.view.Close()
		}
		delete(v.terminalPreviews, session)
	}
}
