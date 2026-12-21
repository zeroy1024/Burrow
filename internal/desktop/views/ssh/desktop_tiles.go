package sshview

import (
	"image"
	"image/draw"

	"github.com/egoist/mygo/ui"
)

// MyGo uploads a whole Bitmap on Update. Keep a stable texture per tile so
// moving a caret doesn't upload a 4K desktop. All replacements happen on the
// UI thread before painting. A detached tile is reused by the next update of
// the same size, including the shorter right and bottom edges.
const desktopTileSize = 512

type desktopTile struct {
	rect   image.Rectangle
	pixels *image.RGBA
	bitmap *ui.Bitmap
}
type desktopTiles struct {
	size  image.Point
	parts []desktopTile
	spare map[image.Point]*image.RGBA
}

func (t *desktopTiles) clear() bool {
	if len(t.parts) == 0 && len(t.spare) == 0 && t.size == (image.Point{}) {
		return false
	}
	*t = desktopTiles{}
	return true
}

func (t *desktopTiles) update(src *image.RGBA, damage image.Rectangle) {
	if t.size != src.Rect.Size() {
		*t = desktopTiles{size: src.Rect.Size(), spare: make(map[image.Point]*image.RGBA, 4)}
		for y := 0; y < t.size.Y; y += desktopTileSize {
			for x := 0; x < t.size.X; x += desktopTileSize {
				r := image.Rect(x, y, x+desktopTileSize, y+desktopTileSize).Intersect(src.Rect)
				t.parts = append(t.parts, desktopTile{rect: r})
			}
		}
		damage = src.Rect
	}
	for i := range t.parts {
		tile := &t.parts[i]
		if !tile.rect.Overlaps(damage) {
			continue
		}
		size := tile.rect.Size()
		dst := t.spare[size]
		if dst == nil {
			dst = image.NewRGBA(image.Rectangle{Max: size})
		}
		draw.Draw(dst, dst.Rect, src, tile.rect.Min, draw.Src)
		if tile.bitmap == nil {
			tile.bitmap = ui.NewBitmap(dst)
		} else {
			tile.bitmap.Update(dst)
		}
		t.spare[size], tile.pixels = tile.pixels, dst
	}
}

func (t *desktopTiles) paint(p *ui.Painter, dst ui.Rect) {
	if dst.W <= 0 || dst.H <= 0 || len(t.parts) == 0 {
		return
	}
	kx, ky := dst.W/float32(t.size.X), dst.H/float32(t.size.Y)
	// Compute shared edges from the same coordinates for fractional zoom.
	for _, tile := range t.parts {
		x, y := dst.X+float32(tile.rect.Min.X)*kx, dst.Y+float32(tile.rect.Min.Y)*ky
		right, bottom := dst.X+float32(tile.rect.Max.X)*kx, dst.Y+float32(tile.rect.Max.Y)*ky
		p.ImageRegion(tile.bitmap, ui.Rect{}, ui.Rect{X: x, Y: y, W: right - x, H: bottom - y}, ui.ImageOptions{})
	}
}
