package remote

import (
	"image"
	"image/color"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDisplayCoalescesWithoutMutatingPresentedPixels(t *testing.T) {
	var wakes atomic.Int32
	d := NewDisplay(func() { wakes.Add(1) })
	p := image.NewRGBA(image.Rect(0, 0, 10, 6))
	p.SetRGBA(0, 0, color.RGBA{R: 31, A: 255})
	d.Publish(p, p.Rect)
	var previous *image.RGBA
	d.Present(func(frame *image.RGBA) { previous = frame })
	if previous == nil || previous == p || previous.RGBAAt(0, 0).R != 31 {
		t.Fatal("missing initial copy")
	}
	d.SetVisible(false)
	for i := range 8 {
		p.SetRGBA(i, 0, color.RGBA{G: 41, A: 255})
		d.Publish(p, image.Rect(i, 0, i+1, 1))
	}
	if d.Pending() || previous.RGBAAt(0, 0).R != 31 || wakes.Load() != 1 {
		t.Fatal("front buffer or background wake changed")
	}
	d.SetVisible(true)
	d.SetCursor(&Cursor{Hidden: true})
	if wakes.Load() != 2 {
		t.Fatal("duplicate notification")
	}
	cursor := d.Present(func(frame *image.RGBA) {
		for i := range 8 {
			if frame.RGBAAt(i, 0).G != 41 {
				t.Fatal("lost damage", i)
			}
		}
	})
	if cursor == nil || !cursor.Hidden || d.Pending() {
		t.Fatal("cursor or flag lost")
	}
	d.Publish(p, image.Rect(9, 3, 10, 4))
	d.Present(func(frame *image.RGBA) {
		if frame.RGBAAt(0, 0).G != 41 {
			t.Fatal("stale recycled buffer")
		}
	})
	p = image.NewRGBA(image.Rect(0, 0, 4, 3))
	d.Publish(p, image.Rectangle{})
	if d.Size() != p.Rect.Size() {
		t.Fatal(d.Size())
	}
	d.Present(func(frame *image.RGBA) {
		if frame.Rect != p.Rect {
			t.Fatal("bad resize")
		}
	})
}
func TestDisplayConcurrentDecoderAndUI(t *testing.T) {
	d := NewDisplay(nil)
	var wg sync.WaitGroup
	wg.Go(func() {
		p := image.NewRGBA(image.Rect(0, 0, 100, 30))
		for i := range 1000 {
			p.Pix[0] = byte(i)
			d.Publish(p, p.Rect)
			d.SetClipboard("clip")
		}
	})
	var front *image.RGBA
	for i := range 1000 {
		d.SetVisible(i%3 == 0)
		d.Present(func(p *image.RGBA) { front = p })
		if front != nil && front.Pix[1] != 0 {
			t.Fatal("unexpected pixel")
		}
		_ = d.Clipboard()
	}
	wg.Wait()
	d.Present(func(p *image.RGBA) { front = p })
	if front == nil || front.Pix[0] != 999%256 {
		t.Fatal("wrong final frame")
	}
}
func TestMaxFrame(t *testing.T) {
	for _, p := range []image.Point{image.Pt(8193, 1), image.Pt(1<<30, 1<<30), image.Pt(-1, 1), image.Pt(1, 0), image.Pt(8192, 8192)} {
		if ValidSize(p.X, p.Y) {
			t.Fatal(p)
		}
	}
	if !ValidSize(3840, 2160) {
		t.Fatal("4K")
	}
}

func TestDisplayDownsizeReleasesStaleFrontBuffer(t *testing.T) {
	d := NewDisplay(nil)
	big := image.NewRGBA(image.Rect(0, 0, 3840, 2160))
	d.Publish(big, big.Rect)
	d.Present(func(*image.RGBA) {})
	if d.front == nil || d.front.Rect.Size() != image.Pt(3840, 2160) {
		t.Fatalf("expected 4K front buffer after Present, got %v", d.front)
	}

	small := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	d.Publish(small, small.Rect)
	if d.front != nil {
		t.Fatalf("expected stale 4K front buffer released immediately on resize, got %v", d.front.Rect)
	}
	if d.back == nil || d.back.Rect.Size() != image.Pt(1280, 720) {
		t.Fatalf("expected 720p back buffer, got %v", d.back)
	}

	// Same check via PublishRegion.
	d.Present(func(*image.RGBA) {})
	if d.front == nil {
		t.Fatal("expected front buffer after Present")
	}
	tiny := make([]byte, 4*640*480)
	if !d.PublishRegion(image.Pt(640, 480), image.Rect(0, 0, 640, 480), tiny) {
		t.Fatal("PublishRegion failed")
	}
	if d.front != nil {
		t.Fatalf("expected front buffer cleared on PublishRegion resize, got %v", d.front.Rect)
	}
}
