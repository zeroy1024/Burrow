package desktop

import (
	"image"
	"image/draw"
)

// FrameBytes reserves the ValidSize limit. Pages are faulted in on use.
const FrameBytes = 4 * (16 << 20)

// One frame may be in flight. The decoder normally writes straight into
// the mapping. While the host owns it, keep coalescing damage in a reusable
// spill buffer. All fields are protected by Display.mu.
type frameWriter struct {
	pixels   []byte
	spill    []byte
	sequence uint64
	busy     bool
}

func (d *Display) publishShared(src *image.RGBA, changed image.Rectangle) {
	f := d.shared
	size := src.Rect.Size()
	n := 4 * size.X * size.Y
	if src.Rect.Min != (image.Point{}) || !ValidSize(size.X, size.Y) || n > len(f.pixels) {
		d.mu.Unlock()
		return
	}
	if d.back == nil || d.back.Rect != src.Rect {
		changed = src.Rect
		d.damage = image.Rectangle{}
		d.back = &image.RGBA{Pix: f.pixels[:n], Rect: src.Rect, Stride: 4 * size.X}
	}
	changed = changed.Intersect(src.Rect)
	if changed.Empty() {
		d.mu.Unlock()
		return
	}
	previous := d.damage
	d.damage = previous.Union(changed)
	if f.busy {
		if cap(f.spill) < n {
			f.spill = make([]byte, n)
		}
		// Both decoders supply a complete canvas. Include gaps between disjoint
		// rectangles, even when the spill still contains an older frame.
		dst := image.RGBA{Pix: f.spill[:n], Rect: src.Rect, Stride: d.back.Stride}
		if d.damage != previous {
			changed = d.damage
		}
		draw.Draw(&dst, changed, src, changed.Min, draw.Src)
	} else {
		draw.Draw(d.back, changed, src, changed.Min, draw.Src)
	}
	d.signal()
}

func (d *Display) takeFrame(msg *Update) *Cursor {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.shared
	if !f.busy && !d.damage.Empty() {
		f.sequence++
		f.busy = true
		msg.Size, msg.Damage, msg.Frame = d.back.Rect.Size(), d.damage, f.sequence
		d.damage = image.Rectangle{}
	}
	d.pending = false
	return d.cursor
}

func (d *Display) ackFrame(seq uint64) bool {
	d.mu.Lock()
	f := d.shared
	if f == nil || !f.busy || seq != f.sequence {
		d.mu.Unlock()
		return false
	}
	f.busy = false
	if d.damage.Empty() {
		d.mu.Unlock()
		return true
	}
	src := image.RGBA{Pix: f.spill, Rect: d.back.Rect, Stride: d.back.Stride}
	draw.Draw(d.back, d.damage, &src, d.damage.Min, draw.Src)
	d.signal()
	return true
}
