package desktop

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

func TestSharedFramesHoldUntilAck(t *testing.T) {
	wake := make(Wake, 1)
	d := NewStreamDisplay(wake.Notify)
	shared := make([]byte, 8*8*4)
	f := &frameWriter{pixels: shared}
	d.shared = f
	src := image.NewRGBA(image.Rect(0, 0, 6, 4))
	for i := range src.Pix {
		src.Pix[i] = byte(i + 1)
	}
	take := func(seq uint64, rect image.Rectangle) {
		t.Helper()
		select {
		case <-wake:
		default:
			t.Fatal("missing update notification")
		}
		var msg Update
		d.takeFrame(&msg)
		if msg.Frame != seq || msg.Damage != rect {
			t.Fatal("wrong frame", msg)
		}
	}
	d.Publish(src, image.Rect(2, 2, 3, 3))
	take(1, src.Rect)
	if f.spill != nil || !bytes.Equal(shared[:len(src.Pix)], src.Pix) {
		t.Fatal("first frame not written directly")
	}
	first := bytes.Clone(shared)
	for _, x := range []int{1, 4, 2} {
		src.SetRGBA(x, 1, color.RGBA{R: 200, A: 255})
		d.Publish(src, image.Rect(x, 1, x+1, 2))
	}
	take(0, image.Rectangle{})
	if !bytes.Equal(first, shared) || d.ackFrame(2) {
		t.Fatal("unread frame overwritten or wrong ack accepted")
	}
	if !d.ackFrame(1) || d.ackFrame(1) {
		t.Fatal("incorrect acknowledgement handling")
	}
	take(2, image.Rect(1, 1, 5, 2))
	if !bytes.Equal(shared[:len(src.Pix)], src.Pix) {
		t.Fatal("disjoint damage lost or gap corrupted")
	}
	spill := &f.spill[0]
	smaller := image.NewRGBA(image.Rect(0, 0, 3, 3))
	d.Publish(smaller, image.Rect(0, 0, 1, 1))
	if spill != &f.spill[0] || !bytes.Equal(shared[:len(src.Pix)], src.Pix) {
		t.Fatal("resize replaced reusable storage or touched in-flight pixels")
	}
	if !d.ackFrame(2) {
		t.Fatal("ack failed")
	}
	take(3, smaller.Rect)
	if !bytes.Equal(shared[:len(smaller.Pix)], smaller.Pix) {
		t.Fatal("incomplete resize")
	}
}

func TestPublishFrameStrideAndOwnership(t *testing.T) {
	d := NewDisplay(nil)
	size := image.Pt(5, 3)
	full := image.Rectangle{Max: size}
	dirty := image.Rect(2, 1, 4, 3)
	buf := make([]byte, 5*3*4)
	if d.PublishFrame(size, dirty, buf) || d.PublishFrame(size, full, buf[:59]) || d.PublishFrame(size, image.Rect(1, 1, 6, 2), buf) {
		t.Fatal("invalid initial frame accepted")
	}
	if !d.PublishFrame(size, full, buf) {
		t.Fatal("initial frame rejected")
	}
	d.PresentDamage(true, func(*image.RGBA, image.Rectangle) {})
	for i := range buf {
		buf[i] = byte(i)
	}
	if !d.PublishFrame(size, dirty, buf) {
		t.Fatal("damage rejected")
	}
	clear(buf)
	d.PresentDamage(true, func(img *image.RGBA, r image.Rectangle) {
		if r != dirty || img.RGBAAt(2, 1).R != 28 || img.RGBAAt(3, 2).R != 52 || img.RGBAAt(4, 2).R != 0 {
			t.Fatal("bad stride or retained shared memory")
		}
	})
}
