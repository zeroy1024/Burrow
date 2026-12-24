package uikit

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

// RevealRing draws attention to a control or form row after navigation. Pass trigger for
// one frame. The outline neither affects layout nor takes keyboard focus.
func RevealRing(c *ui.Context, target ui.Element, trigger bool, mode MotionMode) {
	start := ui.Local(target, "uikit.reveal-ring", func() time.Time { return time.Time{} })
	t := theme.Current()
	if trigger {
		*start = c.Now().Add(t.Motion.Duration.Focus)
	}
	period := t.Motion.Duration.Flash
	if start.IsZero() || period <= 0 {
		return
	}
	elapsed := c.Now().Sub(*start)
	if elapsed >= 2*period {
		return
	}
	if elapsed < 0 {
		c.After(-elapsed)
		return
	}
	reduced := MotionReduced(c, mode)
	if reduced {
		c.After(2*period - elapsed)
	}
	ink := Color(t.Color.Accent.Solid)
	at := *start
	target.DrawOver(func(p *ui.Painter, r ui.Rect) {
		elapsed := p.Now().Sub(at)
		if elapsed >= 2*period {
			return
		}
		if !reduced {
			p.AnimationFrame()
		}
		alpha := ringOpacity(elapsed, period, reduced)
		const inset = 6
		rect := ui.Rect{X: r.X - inset, Y: r.Y - inset, W: r.W + 2*inset, H: r.H + 2*inset}
		StrokeRounded(p, rect, ink.Alpha(alpha), min(t.Radius.Card, rect.H/2), t.Size.FocusRing)
	})
}

func ringOpacity(elapsed, period time.Duration, reduced bool) float32 {
	if elapsed < 0 || elapsed >= 2*period {
		return 0
	}
	if reduced {
		return 1
	}
	return float32((1 - math.Cos(2*math.Pi*float64(elapsed)/float64(period))) / 2)
}
