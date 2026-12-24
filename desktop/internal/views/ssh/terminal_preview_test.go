package sshview

import (
	"image"
	"image/color"
	"image/draw"
	"io"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

func TestDisconnectedSplitDragPreviewKeepsFirstRowPosition(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "on"})
	t.Cleanup(v.Close)
	left := v.newDisconnectedSession("left", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("right", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	left.output = []vt.TextLine{{{Text: "First row", Background: vt.RGBColor(255, 0, 255)}}}
	tab := &workspaceTab{paneTab: paneTab{Root: &terminalLayout{
		First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5,
	}, Focused: left}}
	v.tabs.Items = []*workspaceTab{tab}

	const width, height, scale = 660, 216, 2
	var preview bool
	tt := ui.NewTester(func(c *ui.Context) {
		v.beginWorkspaceFrame(c)
		if preview {
			viewport := terminalDragViewportFor(tab, left, v.tokens())
			v.terminalDragContents(c, left, viewport, viewport.Width, viewport.BodyHeight, v.terminalPreviewColors(left))
			return
		}
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
	}, width, height)
	tt.SetScale(scale)
	firstRowY := func(bodyTop int) int {
		t.Helper()
		frame := tt.Image()
		for y := bodyTop; y < bodyTop+40*scale; y++ {
			for x := 8 * scale; x < 80*scale; x++ {
				if frame.RGBAAt(x, y) == (color.RGBA{R: 255, B: 255, A: 255}) {
					return y - bodyTop
				}
			}
		}
		t.Fatal("first row was not painted")
		return 0
	}

	tt.Frame()
	want := firstRowY(int(v.tokens().Size.PaneHeader * scale))
	preview = true
	tt.Frame()
	if got := firstRowY(0); got != want {
		t.Fatalf("first row starts at pixel %d in the drag preview, want %d to match the pane body", got, want)
	}
}

func TestCapturedPreviewKeepsBodyEdges(t *testing.T) {
	const width, bodyHeight, scale = 432, 655, 2
	src := image.NewRGBA(image.Rect(0, 0, 416, bodyHeight))
	first, last := color.RGBA{255, 0, 255, 255}, color.RGBA{0, 255, 255, 255}
	draw.Draw(src, image.Rect(32, 2, 112, 21), image.NewUniform(first), image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(32, 636, 112, bodyHeight), image.NewUniform(last), image.Point{}, draw.Src)
	bitmap := ui.NewBitmap(src)
	preview := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { drawTerminalCapture(p, r, bitmap, width) })
	}, width, bodyHeight)
	preview.SetScale(scale)
	preview.Frame()
	im := preview.Image()
	if top, bottom := im.RGBAAt(55*scale, 4*scale), im.RGBAAt(55*scale, (bodyHeight-2)*scale); top != first || bottom != last {
		t.Fatalf("preview row colors at 4 and 653 pt: got %v and %v, want %v and %v", top, bottom, first, last)
	}
}

func TestDragFallbackPreservesIndexedBackgroundAlpha(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	colors := terminal.DarkTheme()
	colors.Background = ui.RGB(0, 0, 0)
	colors.Palette[1] = ui.RGBA(255, 0, 0, 0)
	colors.Palette[2] = ui.RGBA(0, 255, 0, .5)
	extended := map[int]color.NRGBA{200: {B: 255, A: 55}}
	live, err := vt.NewWithPalette(terminal.Options{
		Conn: terminalSurfaceTestStream{reader}, Theme: colors, NoBlink: true,
		Font: terminal.Font{Family: "monospace", Size: 13},
	}, 32, 6, nil, extended)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	live.Feed([]byte("\x1b[?25l\x1b[41m     \x1b[42m     \x1b[48;5;200m     \x1b[0m"))
	preview := newTerminalPreview(&sshTerminal{view: live, colors: *colors, extended: extended}, colors.Background)
	if preview.err != nil {
		t.Fatal(preview.err)
	}
	defer preview.view.Close()
	view := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(colors.Background).Draw(preview.view.DrawPreview)
	}, 300, 120)
	view.Frame()
	image := view.Image()
	seen := map[color.RGBA]bool{}
	for x := 0; x < image.Bounds().Dx(); x++ {
		seen[image.RGBAAt(x, 5)] = true
	}
	if len(seen) != 3 || !seen[color.RGBA{A: 255}] || !seen[color.RGBA{G: 128, A: 255}] || !seen[color.RGBA{B: 55, A: 255}] {
		t.Fatalf("unexpected drag preview fills over black: %v", seen)
	}
}

func TestLiveDragCapturesOnlySourceBodyOnLift(t *testing.T) {
	v := newTestView(host.ThemeEnv{ReduceMotion: "on"})
	left := v.newDisconnectedSession("l", profile.Endpoint{Name: "Left", Port: 22}, false, nil)
	right := v.newDisconnectedSession("r", profile.Endpoint{Name: "Right", Port: 22}, false, nil)
	reader, writer := io.Pipe()
	t.Cleanup(func() { v.Close(); writer.Close() })
	live, err := vt.New(terminal.Options{Conn: terminalSurfaceTestStream{reader}, Theme: v.sshColors(left), Font: v.sshFont()}, 40, 8, func() {})
	if err != nil {
		t.Fatal(err)
	}
	left.terminal = &sshTerminal{view: live}
	v.tabs.Items = []*workspaceTab{{paneTab: paneTab{Root: &terminalLayout{First: &terminalLayout{Session: left}, Second: &terminalLayout{Session: right}, Ratio: .5}, Focused: left}}}
	const width, height = 808, 316
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		x, y, _ := c.Root().PointerPosition()
		v.BeginFrame(c, ui.Point{X: x, Y: y}, true)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
		v.RenderDragOverlay(c)
	}, width, height)
	tt.SetScale(2)
	tt.Frame()
	live.Feed([]byte("\x1b[?25l\x1b[48;2;255;0;255m       \x1b[0m"))
	tt.Advance(time.Second)
	tt.Press(120, 18)
	if v.drag != nil {
		t.Fatal("press alone started a drag")
	}
	tt.Move(250, 105)
	tt.Frame()
	if v.drag == nil || v.drag.capture == nil || v.drag.capture.bitmap == nil || v.drag.capture.missed || len(v.terminalPreviews) > 0 {
		t.Fatal("visible drag did not reuse the source layer")
	}
	bitmap := v.drag.capture.bitmap
	w, h := bitmap.Size()
	if w != (400-16)*2 || h != int(v.drag.viewport.BodyHeight*2) {
		t.Fatalf("captured %dx%d pixels, viewport %+v", w, h, v.drag.viewport)
	}
	preview := ui.Render(func(c *ui.Context) { ui.Image(c, bitmap).Fill() }, w, h, 1)
	if got := preview.RGBAAt(8, 20); got != (color.RGBA{R: 255, B: 255, A: 255}) {
		t.Fatalf("missing first row in drag image: %v", got)
	}
	live.Feed([]byte("\x1b[2J"))
	tt.Move(310, 140)
	if v.drag.capture.bitmap != bitmap {
		t.Fatal("output replaced the in-flight preview")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Release(310, 140)
	tt.Advance(time.Second)
	if v.drag != nil {
		t.Fatal("canceled drag retained its capture")
	}
}
