package sshview

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/egoist/mygo/ui"
)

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
