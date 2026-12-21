package rdp

import (
	"image"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

// Keep in sync with desktop/graphics.rs. EGFX is already composed by
// IronRDP on EndFrame. Classic updates may have no logical frame boundary.
const (
	frameBegin = 1 << iota
	frameEnd
	frameGFX
	frameAVC420
	frameAVC444
	frameDefer
	frameLogonComplete
)

// The native canvas is the decoder's staging surface. Retain only coordinates
// between steps, never a borrowed pointer. The timer borrows it again under
// Client.mu, so a final small change cannot be stranded on an idle desktop.
type frameBatch struct {
	dirty            image.Rectangle
	size             image.Point
	first, last, due time.Time
	armed            time.Time
	timer            *time.Timer
	marked           bool
	sweepY           int
	gap              time.Duration
	mode             uint32
}

func (c *Client) GraphicsMode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.frames.mode&frameAVC444 != 0:
		return "RDPGFX AVC444"
	case c.frames.mode&frameAVC420 != 0:
		return "RDPGFX AVC420"
	case c.frames.mode&frameGFX != 0:
		return "RDPGFX"
	case c.frames.mode&frameEnd != 0:
		return "Surface"
	default:
		return "Bitmap/Orders"
	}
}

func (f *frameBatch) cancel() {
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	f.dirty = image.Rectangle{}
	f.marked = false
}

func (f *frameBatch) add(rect image.Rectangle, now time.Time) {
	fullWidth := rect.Dx() == f.size.X
	if f.dirty.Empty() {
		f.first = now
		f.sweepY = 0
	}
	switch {
	case !fullWidth:
		if f.sweepY > 0 {
			f.sweepY = -1
		}
	case f.sweepY > 0 && rect.Min.Y == f.sweepY:
		f.sweepY = rect.Max.Y
	case f.sweepY == 0 && rect.Min.Y == 0 && rect.Dy() <= f.size.Y/6:
		// A small unrelated order can precede the first strip in a burst.
		f.sweepY = rect.Max.Y
	default:
		f.sweepY = -1
	}
	if elapsed := now.Sub(f.last); !f.dirty.Empty() && elapsed < 20*time.Millisecond {
		f.gap = (3*f.gap + elapsed) / 4
	}
	f.last = now
	f.dirty = f.dirty.Union(rect)
	// Coalesce bursts, not individual TCP packets. Keep latency bounded even
	// if updates arrive continuously or the peer loses a surface marker.
	wait := min(10*time.Millisecond, max(2*time.Millisecond, 2*f.gap))
	limit := 35 * time.Millisecond
	// Broad horizontal strips and sustained bursts are likely to be
	// partial repaints. A single large drawing order is often already complete.
	if (rect.Dx() >= f.size.X/3 && rect.Dy() <= f.size.Y/6) ||
		(now.After(f.first) && f.dirty.Dx()*f.dirty.Dy() >= f.size.X*f.size.Y/5) {
		wait = max(wait, 10*time.Millisecond)
	}
	// Give a contiguous top-down repaint time to finish. Repeated changes
	// to the same rows immediately return to the normal latency budget.
	if f.sweepY > 0 {
		// Win7 can send a 720p repaint as 24 strips in bursts 30–55 ms
		// apart. Only extend the deadline while whole rows advance.
		limit = 400 * time.Millisecond
		wait = 80 * time.Millisecond
		if f.sweepY == f.size.Y {
			wait = 2 * time.Millisecond
		}
	}
	if f.marked {
		limit = 150 * time.Millisecond
		wait = limit
	}
	f.due = now.Add(wait)
	if until := f.first.Add(limit); f.due.After(until) {
		f.due = until
	}
}

func (c *Client) output(d *remote.Display, r reply) error {
	f := &c.frames
	if r.state != active {
		if c.awaitingDesktop {
			d.SetAwaitingDesktop(false)
			c.awaitingDesktop = false
		}
		f.cancel()
		return r.present(d, c.policy)
	}
	size := image.Pt(int(r.width), int(r.height))
	if f.size != size {
		f.cancel()
		f.size = size
	}
	// A non-black welcome screen may predate SaveSessionInfo. Once the
	// server confirms logon, only a subsequent graphics update counts as
	// desktop progress. Pointer and virtual-channel traffic do not count.
	if r.graphics&frameLogonComplete != 0 && !c.logonSeen {
		c.logonSeen = true
		c.awaitingDesktop = true
		d.SetAwaitingDesktop(true)
		c.armDisplayCheck()
	}
	f.mode |= r.graphics
	if r.graphics&frameBegin != 0 {
		f.marked = true
		if !f.dirty.Empty() {
			f.due = f.first.Add(150 * time.Millisecond)
		}
	}
	if r.right != 0 {
		if !remote.ValidSize(size.X, size.Y) || r.pixels == nil || r.left >= r.right || r.top >= r.bottom || r.right > r.width || r.bottom > r.height {
			return errcode.New("remoteInvalidSize")
		}
		if c.awaitingDesktop {
			c.awaitingDesktop = false
			d.SetAwaitingDesktop(false)
		}
		f.add(image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom)), time.Now())
	}
	if r.graphics&frameEnd != 0 || (!f.marked && r.right != 0 && (r.graphics&frameGFX != 0 ||
		r.left == 0 && r.top == 0 && r.right == r.width && r.bottom == r.height)) {
		return f.commit(d, r, c.policy)
	}
	// Cursor and clipboard events must never expose an unfinished graphic.
	r.right = 0
	if err := r.present(d, c.policy); err != nil {
		return err
	}
	// The final strip can shorten the quiet window. Move the alarm up
	// without reusing a timer whose callback may already be waiting on mu.
	if f.timer != nil && f.due.Before(f.armed) && f.timer.Stop() {
		f.timer = nil
	}
	if !f.dirty.Empty() && f.timer == nil {
		f.armed = f.due
		var timer *time.Timer
		timer = time.AfterFunc(time.Until(f.due), func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if f.timer != timer || c.handle == 0 {
				return
			}
			if wait := time.Until(f.due); wait > 0 {
				f.armed = f.due
				timer.Reset(wait)
				return
			}
			canvas, err := c.invoke(snapshot, nil)
			if err == nil {
				err = f.commit(d, canvas, c.policy)
			}
			if err != nil {
				f.cancel()
				c.raw.Close()
			}
		})
		f.timer = timer
	}
	return nil
}

func (f *frameBatch) commit(d *remote.Display, r reply, p *remote.Policy) error {
	if !f.dirty.Empty() {
		r.left, r.top = uint32(f.dirty.Min.X), uint32(f.dirty.Min.Y)
		r.right, r.bottom = uint32(f.dirty.Max.X), uint32(f.dirty.Max.Y)
	}
	f.cancel()
	return r.present(d, p)
}

// Check after activation, and restart the deadline on the first confirmed
// login. A peer without explicit redraw support only gets the blank check.
// Old ABI 3 libraries do not advertise these optional operations.
func (c *Client) armDisplayCheck() {
	c.cancelDisplayCheck()
	if c.handle == 0 || c.state != active || c.capabilities&4 == 0 {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(2*time.Second, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.displayCheck != timer {
			return
		}
		c.displayCheck = nil
		op := uint32(redrawBlank)
		if c.awaitingDesktop && c.capabilities&8 != 0 {
			op = redrawDesktop
		}
		if _, err := c.invoke(op, nil); err != nil {
			c.redrawErr = err
			c.raw.Close()
		}
	})
	c.displayCheck = timer
}

func (c *Client) cancelDisplayCheck() {
	if c.displayCheck != nil {
		c.displayCheck.Stop()
		c.displayCheck = nil
	}
}
