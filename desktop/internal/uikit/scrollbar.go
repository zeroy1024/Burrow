package uikit

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

type scrollbarAxis struct {
	last         float32
	visibleUntil time.Time
}

// ScrollbarState contains presentation and gesture timing only. The caller
// keeps the native ScrollState, including offsets, handles, glides and list
// anchors.
type ScrollbarState struct {
	x, y scrollbarAxis
	// gesture is when this scroller last took a scroll event, for Contain.
	gesture time.Time
}

type ScrollbarProps struct {
	Label                string
	Horizontal, Vertical bool
	Top, Bottom          float32
	Left, Right          float32
	Color                ui.Color
	State                *ScrollbarState
	Input                func(ui.InputEvent) bool
	// Contain keeps a vertical scroll gesture that moved this scroller from
	// passing to the containers around it once the content reaches an edge.
	Contain bool
}

// Scrollbars decorates an existing native scroll/list without adding a parent
// around its content. host is its non-scrolling frame, built in the same pass.
// The caller binds scroller to offset with TrackScroll before building content.
func Scrollbars(c *ui.Context, host, scroller ui.Element, offset *ui.ScrollState, props ScrollbarProps) {
	t := theme.Current()

	if !props.Horizontal && !props.Vertical {
		props.Vertical = true
	}
	if props.Color.A == 0 {
		props.Color = Color(t.Color.Status.Scrollbar)
	}
	state := props.State
	if state == nil {
		state = ui.Local(host, "uikit.scrollbars", func() ScrollbarState { return ScrollbarState{} })
	}
	// SDK thumbs paint after the scroll node's clip is restored. Move them
	// outside the window, including padded popovers, while retaining native
	// wheel, keyboard, virtual-list and programmatic scrolling.
	windowWidth, windowHeight := c.Size()
	scroller.ScrollbarInsets(0, -windowWidth, -windowHeight, -windowWidth)
	scroller.HandleInput(func(event ui.InputEvent) bool {
		if props.Input != nil && props.Input(event) {
			return true
		}
		// A bar shows as its content moves (drawAxis). Every scroller around
		// the pointer sees the event before MyGo picks the one to move, so
		// seeing it shows a bar only where this scroller keeps it.
		if props.Contain && event.Kind == ui.InputScroll && state.contain(offset, event, t.Motion.Duration.ScrollGesture) {
			state.y.visibleUntil = event.Time.Add(t.Motion.Duration.ScrollbarHold)
			c.Invalidate()
			return true
		}
		return false
	})
	frame, bounds := host.LayoutBounds(), scroller.LayoutBounds()
	scrollerHandle := offset.Handle
	maxX, maxY := offset.MaxX, offset.MaxY
	positionX, positionY := offset.X, offset.Y
	host.Children(func() {
		// This observer does not replace the host's own DrawOver (table sizing,
		// drag hit boxes, fades). Refresh once after layout measures a new range.
		ui.Box(c).Key("scrollbar-layout").Absolute().Fill().PassThrough().Role(ui.RoleNone).
			DrawOver(func(_ *ui.Painter, _ ui.Rect) {
				// Exit copies still paint, but their live scroller has been unmounted.
				current := c.Resolve(scrollerHandle)
				if !current.Valid() {
					return
				}
				if current.LayoutBounds() != bounds || offset.MaxX != maxX || offset.MaxY != maxY ||
					offset.X != positionX || offset.Y != positionY {
					c.Invalidate()
				}
			})
		area := ui.Box(c).Key("scrollbar-frame").Absolute().Left(bounds.X-frame.X).Top(bounds.Y-frame.Y).
			Size(bounds.W, bounds.H).PassThrough().Role(ui.RoleNone)
		area.Children(func() {
			if props.Vertical {
				state.drawAxis(c, area, offset, &state.y, props, false, bounds.W, bounds.H)
			}
			if props.Horizontal {
				state.drawAxis(c, area, offset, &state.x, props, true, bounds.W, bounds.H)
			}
		})
	})
}

func (state *ScrollbarState) drawAxis(c *ui.Context, area ui.Element, offset *ui.ScrollState, axis *scrollbarAxis, props ScrollbarProps, horizontal bool, width, height float32) {
	t := theme.Current()
	now := c.Now()
	position, limit, viewport := offset.Y, offset.MaxY, height
	trackWidth, thumbWidth := t.Space.MD, c.Theme().ScrollbarWidth
	thumbInset := (trackWidth - thumbWidth) / 2
	start, end, cross := props.Top, props.Bottom, props.Right
	key := "vertical"
	if horizontal {
		position, limit, viewport = offset.X, offset.MaxX, width
		start, end, cross, key = props.Left, props.Right, props.Bottom, "horizontal"
		if props.Vertical && offset.MaxY > 0 {
			end += trackWidth
		}
	} else if props.Horizontal && offset.MaxX > 0 {
		end += trackWidth
	}
	// Callers write math.MaxFloat32 to pin to the bottom before layout clamps it.
	if limit > 0 {
		position = min(max(position, 0), limit)
	} else {
		position = 0
	}
	if axis.last != position {
		axis.last, axis.visibleUntil = position, now.Add(t.Motion.Duration.ScrollbarHold)
	}
	fade := ui.Local(area, "uikit.scrollbar.fade."+key, func() paintScalar { return paintScalar{} })
	length := viewport - start - end - 2*t.Space.XS
	if limit <= 0 || length <= t.Size.ScrollbarMinThumb {
		fade.Set(now, 0, Tween(t.Motion.Duration.ScrollbarFade), c.Instant())
		return
	}
	thumbSize := min(length, max(t.Size.ScrollbarMinThumb, length*viewport/(viewport+limit)))
	travel := length - thumbSize
	if travel <= 0 {
		return
	}
	set := func(value float32) {
		value = min(max(value, 0), limit)
		if horizontal {
			offset.X = value
		} else {
			offset.Y = value
		}
		axis.visibleUntil = now.Add(t.Motion.Duration.ScrollbarHold)
		c.Invalidate()
	}
	track := ui.Box(c.Key(key)).Absolute().KeepFocus().Label(props.Label).HandleInput(func(event ui.InputEvent) bool {
		if event.Kind != ui.InputScroll {
			return false
		}
		delta := event.DY
		if horizontal && event.DX != 0 {
			delta = event.DX
		}
		if delta == 0 {
			return false
		}
		set(position + delta)
		return true
	})
	if horizontal {
		track.Left(start + t.Space.XS).Right(end + t.Space.XS).Bottom(cross).Height(trackWidth)
	} else {
		track.Top(start + t.Space.XS).Bottom(end + t.Space.XS).Right(cross).Width(trackWidth)
	}
	x, y, over := area.PointerPosition()
	near := over && x >= width-cross-t.Size.ScrollbarRevealZone && y >= start && y <= height-end
	if horizontal {
		near = over && y >= height-cross-min(t.Size.ScrollbarRevealZone, trackWidth) && x >= start && x <= width-end
	}
	dragging := false
	animation, instant := Tween(t.Motion.Duration.ScrollbarFade), c.Instant()
	track.Children(func() {
		thumb := ui.Box(c).Key("thumb").Absolute().KeepFocus().Draw(func(p *ui.Painter, r ui.Rect) {
			target := float32(0)
			if near || dragging {
				target = 1
			} else if remaining := axis.visibleUntil.Sub(p.Now()); remaining > 0 {
				target = 1
				p.After(remaining)
			}
			fade.Set(p.Now(), target, animation, instant)
			if alpha := fade.frame(p); alpha > 0 {
				p.Fill(r, props.Color.Alpha(alpha), t.Radius.Pill)
			}
		})
		if horizontal {
			thumb.Bottom(thumbInset).Height(thumbWidth).Left(travel * position / limit).Width(thumbSize)
		} else {
			thumb.Right(thumbInset).Width(thumbWidth).Top(travel * position / limit).Height(thumbSize)
		}
		if dx, dy, held := thumb.Dragged(); held {
			dragging = true
			delta := dy
			if horizontal {
				delta = dx
			}
			if delta != 0 {
				set(position + delta*limit/travel)
			}
			axis.visibleUntil = now.Add(t.Motion.Duration.ScrollbarHold)
		}
	})
	if track.Clicked() {
		x, y, _ := track.PointerPosition()
		at := y
		if horizontal {
			at = x
		}
		set((at - thumbSize/2) * limit / travel)
	}
}

// contain reports whether to take a vertical scroll event that would carry
// the gesture past an edge. MyGo hands every event to the innermost container
// that can still move, so without it the rest of a gesture, momentum
// included, scrolls the page around. A gesture that reaches the scroller at
// its edge, from outside or freshly, still passes on, as it does on the
// platforms' own scroll views.
func (state *ScrollbarState) contain(offset *ui.ScrollState, event ui.InputEvent, gap time.Duration) bool {
	if offset.MaxY <= 0 || event.DY == 0 {
		return false
	}
	edge := event.DY < 0 && offset.Y <= 0 || event.DY > 0 && offset.Y >= offset.MaxY
	if edge && event.Time.Sub(state.gesture) >= gap {
		return false
	}
	state.gesture = event.Time
	return edge
}
