package uikit

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// paintScalar drives a scalar animation inside Painter callbacks so MyGo can
// repaint only the affected Draw part instead of rebuilding the full view tree.
type paintScalar struct {
	init                    bool
	value, velocity, target float64
	at                      time.Time
	moving                  bool
	m, k, c, eps            float64
	curve                   bool
	from                    float64
	start                   time.Time
	duration                time.Duration
	ease                    ui.Easing
	pixelSpan               float64
}

const (
	pixelStepInterval = 8333 * time.Microsecond
	pixelMaxLookahead = 60
)

func clamp01f64(v float64) float64 {
	return min(max(v, 0), 1)
}

func snappedPixel(v, spanPx float64) float64 {
	return math.Round(clamp01f64(v) * spanPx)
}

func (s *paintScalar) setPixelSpan(spanPx float64) {
	if spanPx > 0 {
		s.pixelSpan = spanPx
	}
}

func (s *paintScalar) effectiveEps() float64 {
	if s.pixelSpan > 0 {
		return max(s.eps, 0.5/s.pixelSpan)
	}
	return s.eps
}

func (s *paintScalar) Jump(now time.Time, value float32) {
	v := float64(value)
	s.init, s.value, s.target, s.velocity, s.moving, s.at = true, v, v, 0, false, now
}

func (s *paintScalar) Set(now time.Time, target float32, anim ui.Animation, instant bool) {
	to := float64(target)
	if !s.init {
		s.Jump(now, target)
		return
	}
	s.advance(now)
	if instant {
		s.value, s.target, s.velocity, s.moving, s.at = to, to, 0, false, now
		return
	}
	if to != s.target {
		if !s.moving && s.pixelSpan > 0 && math.Abs(snappedPixel(to, s.pixelSpan)-snappedPixel(s.value, s.pixelSpan)) <= 1 {
			// Skip scheduling multi-frame animation when a stationary bar moves by at
			// most one physical pixel; the triggering paint already shows the new edge.
			s.value, s.target, s.velocity, s.moving = to, to, 0, false
			return
		}
		s.retarget(to, anim)
	} else if s.moving && !s.curve && anim.Duration <= 0 {
		s.m, s.k, s.c, s.eps = springPhysics(anim.Spring)
	}
}

func (s *paintScalar) Sample(now time.Time) (float32, bool) {
	s.advance(now)
	return float32(s.value), s.moving
}

func (s *paintScalar) frame(p *ui.Painter) float32 {
	value, moving := s.Sample(p.Now())
	if moving {
		p.AnimationFrame()
	}
	return value
}

func (s *paintScalar) retarget(target float64, anim ui.Animation) {
	s.target, s.moving = target, true
	if anim.Duration > 0 {
		s.curve, s.from, s.start, s.duration, s.ease = true, s.value, s.at, anim.Duration, anim.Ease
		if s.ease == nil {
			s.ease = ui.EaseOut
		}
		return
	}
	s.curve = false
	s.m, s.k, s.c, s.eps = springPhysics(anim.Spring)
	if v := float64(anim.Spring.Velocity); v != 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
		s.velocity = v
	}
}

func (s *paintScalar) advance(now time.Time) {
	dt := now.Sub(s.at).Seconds()
	if dt <= 0 {
		s.at = now
		return
	}
	s.at = now
	if !s.moving {
		s.velocity = 0
		return
	}
	s.value, s.velocity, s.moving = s.evalAt(now, dt)
}

func (s *paintScalar) evalAt(now time.Time, dt float64) (val, vel float64, moving bool) {
	if s.curve {
		d := s.duration.Seconds()
		t := now.Sub(s.start).Seconds() / d
		if t >= 1 {
			return s.target, 0, false
		}
		t = max(t, 0)
		span := s.target - s.from
		val = s.from + span*float64(s.ease(float32(t)))
		if s.pixelSpan > 0 && math.Abs(val-s.target) <= 0.5/s.pixelSpan {
			return s.target, 0, false
		}
		const h = 1e-3
		lo, hi := max(t-h, 0), min(t+h, 1)
		vel = span * float64(s.ease(float32(hi))-s.ease(float32(lo))) / (hi - lo) / d
		return val, vel, true
	}
	x, v := solvePaintSpring(s.value-s.target, s.velocity, s.m, s.k, s.c, dt)
	val, vel = s.target+x, v
	eps := s.effectiveEps()
	velEps := eps * math.Sqrt(s.k/s.m)
	if s.pixelSpan > 0 && s.c*s.c >= 4*s.m*s.k*(1-1e-6) {
		// For critically/overdamped springs, |v|/(a*e) bounds any remaining
		// overshoot; once position and overshoot stay inside 0.5 physical px,
		// snap cleanly instead of creeping asymptotically across a pixel edge.
		a := (s.c / s.m) / 2
		velEps = max(velEps, 0.5*math.E*a/s.pixelSpan)
	}
	if math.Abs(x) <= eps && math.Abs(v) <= velEps {
		return s.target, 0, false
	}
	return val, vel, true
}

// scheduleNextPixel requests the next repaint at the earliest 120 Hz display
// slot where a [0, 1] fill bar crosses a physical pixel boundary or settles.
func (s *paintScalar) scheduleNextPixel(p *ui.Painter, now time.Time, spanPx float64) {
	if spanPx <= 0 {
		p.AnimationFrame()
		return
	}
	curPx := snappedPixel(s.value, spanPx)
	for step := 1; step <= pixelMaxLookahead; step++ {
		wait := time.Duration(step) * pixelStepInterval
		nextAt := now.Add(wait)
		dt := nextAt.Sub(s.at).Seconds()
		if dt <= 0 {
			continue
		}
		nextVal, _, stillMoving := s.evalAt(nextAt, dt)
		if snappedPixel(nextVal, spanPx) != curPx || !stillMoving {
			if step == 1 {
				p.AnimationFrame()
			} else {
				p.After(wait)
			}
			return
		}
	}
	p.After(time.Duration(pixelMaxLookahead) * pixelStepInterval)
}

const maxSpringBounce = 0.99

func springPhysics(o ui.SpringOptions) (m, k, c, eps float64) {
	m, eps = o.Mass, o.Precision
	if !(m > 0) || math.IsInf(m, 0) {
		m = 1
	}
	if !(eps > 0) || math.IsInf(eps, 0) {
		eps = 0.001
	}
	if o.Stiffness != 0 || o.Damping != 0 {
		k, c = o.Stiffness, o.Damping
		if !(k > 0) || math.IsInf(k, 0) {
			k = 170
		}
		if !(c > 0) || math.IsInf(c, 0) {
			c = 26
		}
	} else {
		d := o.Duration
		if d <= 0 {
			d = 500 * time.Millisecond
		}
		w := 2 * math.Pi / d.Seconds()
		// Keep Bounce strictly inside (-1, 1) so damping stays positive and finite.
		bounce := o.Bounce
		if math.IsNaN(bounce) || math.IsInf(bounce, 0) {
			bounce = 0
		} else {
			bounce = min(max(bounce, -maxSpringBounce), maxSpringBounce)
		}
		ratio := 1 - bounce
		if bounce < 0 {
			ratio = 1 / (1 + bounce)
		}
		k, c = w*w*m, 2*ratio*w*m
	}
	w2, a := k/m, (c/m)/2
	if !(w2 > 0) || !(a > 0) || w2 > 1e12 || a > 1e6 {
		return 1, 170, 26, eps
	}
	decay := a
	if d := a*a - w2; d > 0 {
		decay = w2 / (a + math.Sqrt(d))
	}
	if !(decay >= 1e-2) {
		return 1, 170, 26, eps
	}
	return m, k, c, eps
}

func solvePaintSpring(x, v, m, k, c, dt float64) (float64, float64) {
	if x == 0 && v == 0 {
		return 0, 0
	}
	w := math.Sqrt(k / m)
	a := (c / m) / 2
	switch d := a*a - w*w; {
	case math.Abs(d) < 1e-8*w*w:
		b := v + a*x
		decay := math.Exp(-a * dt)
		return (x + b*dt) * decay, (v - a*b*dt) * decay
	case d < 0:
		f := math.Sqrt(-d)
		sn, cs := math.Sincos(f * dt)
		b := (v + a*x) / f
		decay := math.Exp(-a * dt)
		y := x*cs + b*sn
		return y * decay, (f*(-x*sn+b*cs) - a*y) * decay
	default:
		f := math.Sqrt(d)
		r1 := -w * w / (a + f)
		r2 := -a - f
		c1 := (v - r2*x) / (r1 - r2)
		c2 := x - c1
		u, z := c1*math.Exp(r1*dt), c2*math.Exp(r2*dt)
		return u + z, r1*u + r2*z
	}
}

type paintColor struct {
	init            bool
	from, to, shown ui.Color
	k               paintScalar
}

func (c *paintColor) Set(now time.Time, target ui.Color, anim ui.Animation, instant bool) {
	if !c.init || instant {
		c.init, c.from, c.to, c.shown = true, target, target, target
		c.k.Jump(now, 1)
		return
	}
	if target == c.to {
		return
	}
	// A press can interrupt a hover between frames. Resume at the last
	// displayed color, as the native color transition does.
	c.to = target
	c.from = c.shown
	c.k.Jump(now, 0)
	c.k.Set(now, 1, anim, false)
}

func (c *paintColor) Sample(now time.Time) (ui.Color, bool) {
	t, moving := c.k.Sample(now)
	if moving {
		c.shown = mixPaintColor(c.from, c.to, min(max(t, 0), 1))
	} else {
		c.shown = c.to
	}
	return c.shown, moving
}

func (c *paintColor) frame(p *ui.Painter) ui.Color {
	color, moving := c.Sample(p.Now())
	if moving {
		p.AnimationFrame()
	}
	return color
}

func localPaintColor(c *ui.Context, e ui.Element, key any, target ui.Color, anim ui.Animation) *paintColor {
	color := ui.Local(e, key, func() paintColor { return paintColor{} })
	color.Set(c.Now(), target, anim, c.Instant())
	return color
}

func paintBackground(e ui.Element, color *paintColor, radius float32) {
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		if fill := color.frame(p); fill.A > 0 {
			FillRounded(p, r, fill, radius)
		}
	})
}

func mixPaintColor(a, b ui.Color, t float32) ui.Color {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	if a.A == 0 {
		a.R, a.G, a.B = b.R, b.G, b.B
	} else if b.A == 0 {
		b.R, b.G, b.B = a.R, a.G, a.B
	}
	fa, fb := float32(a.A)/255, float32(b.A)/255
	oa := fa + (fb-fa)*t
	if oa <= 0 {
		return ui.Color{}
	}
	inv := 1 / oa
	ch := func(ca, cb uint8) uint8 {
		pa := float32(ca) * fa
		pb := float32(cb) * fb
		return uint8(min(255, max(0, math.Round(float64((pa+(pb-pa)*t)*inv)))))
	}
	return ui.Color{
		R: ch(a.R, b.R),
		G: ch(a.G, b.G),
		B: ch(a.B, b.B),
		A: uint8(min(255, max(0, math.Round(float64(oa*255))))),
	}
}

// DrawFadeOver animates an overlay opacity inside DrawOver so MyGo repaints
// only the overlay part instead of rebuilding the view tree.
func DrawFadeOver(c *ui.Context, e ui.Element, key any, target float32, duration time.Duration, draw func(p *ui.Painter, r ui.Rect, opacity float32)) {
	fade := ui.Local(e, key, func() paintScalar { return paintScalar{} })
	fade.Set(c.Now(), target, Tween(duration), c.Instant() || duration <= 0)
	if target <= 0 && !fade.moving && fade.value <= 0 {
		return
	}
	e.DrawOver(func(p *ui.Painter, r ui.Rect) {
		opacity := fade.frame(p)
		if opacity > 0 {
			draw(p, r, min(max(opacity, 0), 1))
		}
	})
}

// DrawScalar animates a scalar inside Draw so MyGo repaints only the affected
// element instead of rebuilding the view tree.
func DrawScalar(c *ui.Context, e ui.Element, key any, target float32, anim ui.Animation, instant bool, draw func(p *ui.Painter, r ui.Rect, value float32)) {
	motion := ui.Local(e, key, func() paintScalar { return paintScalar{} })
	motion.Set(c.Now(), target, anim, instant || c.Instant())
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		draw(p, r, motion.frame(p))
	})
}

// DrawBarScalar animates a [0, 1] horizontal bar fill inside Draw, waking only
// when the filled width crosses a physical pixel boundary.
func DrawBarScalar(c *ui.Context, e ui.Element, key any, target float32, anim ui.Animation, instant bool, draw func(p *ui.Painter, r ui.Rect, value float32)) {
	motion := ui.Local(e, key, func() paintScalar { return paintScalar{} })
	motion.Set(c.Now(), target, anim, instant || c.Instant())
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		scale := p.Scale()
		if scale <= 0 {
			scale = 1
		}
		spanPx := float64(r.W * scale)
		motion.setPixelSpan(spanPx)
		sampleAt := p.Now()
		shown, moving := motion.Sample(sampleAt)
		if moving {
			motion.scheduleNextPixel(p, sampleAt, spanPx)
		}
		draw(p, r, shown)
	})
}
