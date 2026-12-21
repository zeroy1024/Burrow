package sshview

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

func TestDesktopDirtyTiles(t *testing.T) {
	d := remote.NewDisplay(nil)
	var tiles desktopTiles
	src := image.NewRGBA(image.Rect(0, 0, 1025, 767))
	red := color.RGBA{R: 230, A: 255}
	draw.Draw(src, src.Rect, image.NewUniform(red), image.Point{}, draw.Src)
	d.Publish(src, src.Rect)
	d.PresentDamage(true, tiles.update)
	if len(tiles.parts) != 6 {
		t.Fatal(len(tiles.parts))
	}
	old := append([]desktopTile(nil), tiles.parts...)
	src.SetRGBA(1024, 766, color.RGBA{G: 255, A: 255})
	d.Publish(src, image.Rect(1024, 766, 1025, 767))
	d.SetCursor(&remote.Cursor{Hidden: true})
	cur, wait := d.PresentDamage(false, tiles.update)
	if !wait || !cur.Hidden || !d.Pending() || tiles.parts[5].pixels != old[5].pixels {
		t.Fatal("cursor should not force a texture upload")
	}
	d.PresentDamage(true, tiles.update)
	for i, tile := range tiles.parts {
		if old[i].bitmap != tile.bitmap || (tile.pixels == old[i].pixels) != (i != 5) {
			t.Fatal("wrong texture replacement", i)
		}
	}
	if tiles.parts[5].pixels.RGBAAt(0, 254).G != 255 {
		t.Fatal("right/bottom damage missing")
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { tiles.paint(p, r) })
	}, 523, 391)
	tt.Frame()
	img := tt.Image()
	for y := 2; y < 389; y++ {
		for x := 2; x < 521; x++ {
			if pixel := img.RGBAAt(x, y); pixel != red {
				t.Fatalf("seam %d,%d: %v", x, y, pixel)
			}
		}
	}
	next := image.NewRGBA(image.Rect(0, 0, 64, 64))
	d.Publish(next, image.Rect(0, 0, 1, 1))
	d.PresentDamage(true, tiles.update)
	if len(tiles.parts) != 1 || tiles.parts[0].pixels.Rect != next.Rect {
		t.Fatal("stale tiles after resize")
	}
}

func TestDesktopHiddenTilesReleaseAndStaticRestore(t *testing.T) {
	notifies := 0
	d := remote.NewDisplay(func() { notifies++ })
	var tiles desktopTiles
	src := image.NewRGBA(image.Rect(0, 0, 600, 400))
	blue := color.RGBA{R: 20, G: 90, B: 220, A: 255}
	draw.Draw(src, src.Rect, image.NewUniform(blue), image.Point{}, draw.Src)
	d.Publish(src, src.Rect)
	if notifies != 1 {
		t.Fatalf("expected 1 notify on initial publish, got %d", notifies)
	}
	d.PresentDamage(true, tiles.update)
	if len(tiles.parts) != 2 || d.Pending() {
		t.Fatalf("expected 2 tiles and clean pending state, got %d pending=%t", len(tiles.parts), d.Pending())
	}

	// Hiding the desktop drops all tiles and marks a deferred full repaint
	// without waking the UI while hidden.
	notifies = 0
	d.SetVisible(false)
	if !tiles.clear() {
		t.Fatal("expected tiles.clear() to report freed tiles")
	}
	d.RequestFullRepaint()
	if len(tiles.parts) != 0 || tiles.clear() {
		t.Fatal("tiles should remain empty after clear")
	}
	if notifies != 0 || d.Pending() {
		t.Fatalf("hidden RequestFullRepaint should not wake UI: notifies=%d pending=%t", notifies, d.Pending())
	}

	// Becoming visible again must wake the UI and restore every pixel from
	// Display.back even when the remote host sends zero new frames.
	d.SetVisible(true)
	if notifies != 1 || !d.Pending() {
		t.Fatalf("expected wakeup and pending repaint on show: notifies=%d pending=%t", notifies, d.Pending())
	}
	d.PresentDamage(true, tiles.update)
	if len(tiles.parts) != 2 || d.Pending() {
		t.Fatalf("expected restored 2 tiles, got %d pending=%t", len(tiles.parts), d.Pending())
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) { tiles.paint(p, r) })
	}, 300, 200)
	tt.Frame()
	if got := tt.Image().RGBAAt(150, 100); got != blue {
		t.Fatalf("restored static desktop pixel = %v, want %v", got, blue)
	}
}
