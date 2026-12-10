package sshview

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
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
		capturedTerminalDragContents(c, bitmap, terminalDragViewport{Width: width, BodyHeight: bodyHeight}, width, bodyHeight)
	}, width, bodyHeight)
	preview.SetScale(scale)
	preview.Frame()
	im := preview.Image()
	if top, bottom := im.RGBAAt(55*scale, 4*scale), im.RGBAAt(55*scale, (bodyHeight-2)*scale); top != first || bottom != last {
		t.Fatalf("preview row colors at 4 and 653 pt: got %v and %v, want %v and %v", top, bottom, first, last)
	}
}
