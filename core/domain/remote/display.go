package remote

import (
	"image"
	"image/draw"
	"sync"
)

// Limit allocation before multiplying untrusted dimensions. This accommodates
// 4K and ultrawide monitors while bounding decoder and presentation buffers.
func ValidSize(w, h int) bool { return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= 16<<20 }

type Cursor struct {
	Pixels  *image.RGBA
	Hotspot image.Point
	Hidden  bool
}

// Display holds the latest committed pixels. Tiled presenters own their front
// textures. Present also supports consumers that retain a whole front image.
// Animation frames may coalesce, protocol deltas may not.
type Display struct {
	mu               sync.Mutex
	front, back      *image.RGBA
	damage           image.Rectangle
	cursor           *Cursor
	clipboard        string
	pending, visible bool
	awaitingDesktop  bool
	notify           func()
	clipboardChanged func()
}

func NewDisplay(notify func()) *Display { return &Display{notify: notify, visible: true} }

// NewStreamDisplay also signals clipboard-only updates to a remote presenter.
func NewStreamDisplay(notify func()) *Display {
	return &Display{notify: notify, clipboardChanged: notify, visible: true}
}

func (d *Display) SetVisible(visible bool) {
	d.mu.Lock()
	notify := visible && !d.visible && d.pending
	d.visible = visible
	d.mu.Unlock()
	if notify && d.notify != nil {
		d.notify()
	}
}

// Pending reports work for a visible surface. Hidden updates stay in the back buffer.
func (d *Display) Pending() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.visible && d.pending }

// RequestFullRepaint marks the entire committed back buffer dirty so a
// presenter that dropped its tile textures can restore a static desktop
// immediately on becoming visible again without waiting for a remote frame.
func (d *Display) RequestFullRepaint() {
	d.mu.Lock()
	if d.back == nil {
		d.mu.Unlock()
		return
	}
	d.damage = d.back.Rect
	d.signal()
}

func (d *Display) Size() image.Point {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.back == nil {
		return image.Point{}
	}
	return d.back.Rect.Size()
}

func (d *Display) signal() {
	notify := !d.pending && d.visible
	d.pending = true
	d.mu.Unlock()
	if notify && d.notify != nil {
		d.notify()
	}
}

// SetAwaitingDesktop marks the interval between confirmed logon and the
// first subsequent graphic. An idle desktop is not a stalled login.
func (d *Display) SetAwaitingDesktop(waiting bool) {
	d.mu.Lock()
	if d.awaitingDesktop == waiting {
		d.mu.Unlock()
		return
	}
	d.awaitingDesktop = waiting
	d.signal()
}

func (d *Display) AwaitingDesktop() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.awaitingDesktop
}

func (d *Display) Publish(src *image.RGBA, changed image.Rectangle) {
	d.mu.Lock()
	if d.back == nil || src.Rect != d.back.Rect {
		d.back = image.NewRGBA(src.Rect)
		d.front = nil
		changed = src.Rect
		d.damage = image.Rectangle{}
	}
	changed = changed.Intersect(src.Rect)
	if changed.Empty() {
		d.mu.Unlock()
		return
	}
	draw.Draw(d.back, changed, src, changed.Min, draw.Src)
	d.damage = d.damage.Union(changed)
	d.signal()
}

// PublishRegion commits a packed rectangle without allocating a second full
// framebuffer in the presenter. A new size must start with a complete frame.
func (d *Display) PublishRegion(size image.Point, r image.Rectangle, pixels []byte) bool {
	bounds := image.Rectangle{Max: size}
	if !ValidSize(size.X, size.Y) || r.Empty() || !r.In(bounds) || len(pixels) != 4*r.Dx()*r.Dy() {
		return false
	}
	return d.commitRegion(bounds, r, &image.RGBA{Pix: pixels, Stride: r.Dx() * 4, Rect: r})
}

// PublishFrame synchronously copies only the damaged rows from a shared
// full-stride framebuffer. The caller can release it on return.
func (d *Display) PublishFrame(size image.Point, r image.Rectangle, pixels []byte) bool {
	bounds := image.Rectangle{Max: size}
	if !ValidSize(size.X, size.Y) || r.Empty() || !r.In(bounds) || len(pixels) < 4*size.X*size.Y {
		return false
	}
	return d.commitRegion(bounds, r, &image.RGBA{Pix: pixels, Stride: size.X * 4, Rect: bounds})
}

func (d *Display) commitRegion(bounds, r image.Rectangle, src *image.RGBA) bool {
	d.mu.Lock()
	if d.back == nil || d.back.Rect != bounds {
		if r != bounds {
			d.mu.Unlock()
			return false
		}
		d.back = image.NewRGBA(bounds)
		d.front = nil
		d.damage = image.Rectangle{}
	}
	draw.Draw(d.back, r, src, r.Min, draw.Src)
	d.damage = d.damage.Union(r)
	d.signal()
	return true
}

// SetCursor takes ownership of an immutable cursor, or nil for the default.
func (d *Display) SetCursor(cursor *Cursor) {
	d.mu.Lock()
	d.cursor = cursor
	d.signal()
}
func (d *Display) SetClipboard(text string) {
	d.mu.Lock()
	d.clipboard = text
	d.mu.Unlock()
	if d.clipboardChanged != nil {
		d.clipboardChanged()
	}
}

// A streamed clipboard can finish after permission has changed. Check its
// original grant while holding the same lock used to clear the old content.
func (d *Display) SetClipboardForEpoch(policy *Policy, epoch uint64, text string) {
	d.mu.Lock()
	allowed := policy != nil && policy.State().Epoch == epoch && policy.AllowsClipboard(false, text)
	if allowed {
		d.clipboard = text
	}
	d.mu.Unlock()
	if allowed && d.clipboardChanged != nil {
		d.clipboardChanged()
	}
}

func (d *Display) Clipboard() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.clipboard
}

// PresentDamage consumes a committed region without swapping the full image.
// The callback must copy the pixels it needs before returning. A deferred
// image still allows the cursor to advance independently.
func (d *Display) PresentDamage(ready bool, replace func(*image.RGBA, image.Rectangle)) (*Cursor, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ready && !d.damage.Empty() {
		replace(d.back, d.damage)
		d.front = nil
		d.damage = image.Rectangle{}
	}
	d.pending = !d.damage.Empty()
	return d.cursor, d.pending
}

// Present runs on the UI thread. replace must synchronously detach the old
// image (Bitmap.Update does this) before its storage can be reused.
func (d *Display) Present(replace func(*image.RGBA)) *Cursor {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.damage.Empty() {
		replace(d.back)
		d.front, d.back = d.back, d.front
		if d.back == nil || d.back.Rect != d.front.Rect {
			d.back = image.NewRGBA(d.front.Rect)
			d.damage = d.front.Rect
		}
		draw.Draw(d.back, d.damage, d.front, d.damage.Min, draw.Src)
		d.damage = image.Rectangle{}
	}
	d.pending = false
	return d.cursor
}

type InputKind uint8

const (
	Pointer InputKind = iota
	Key
	Clipboard
	Resize
	Release
	Text
	Refresh
)

// Key events carry X11 keysyms (VNC/Guacamole) and optional set-1 scan codes
// (RDP). Committed text has no scan code. Pointer coordinates are remote pixels.
type Input struct {
	Kind    InputKind
	X, Y    int
	Buttons byte
	Keysym  uint32
	Scan    uint16
	Down    bool
	Text    string
}
