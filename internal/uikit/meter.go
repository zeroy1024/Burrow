package uikit

import (
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type MeterProps struct {
	Label, Value string
	Motion       MotionMode
}

func Meter(c *ui.Context, value, low, high float64, props MeterProps) ui.Element {
	if high <= low {
		panic("uikit: Meter upper bound must exceed its lower bound")
	}
	t := theme.Current()
	p := t.C.Progress
	fraction := min(max((value-low)/(high-low), 0), 1)
	ink := p.MeterFill
	if fraction >= float64(p.MeterCritAt) {
		ink = t.Color.Danger.Default
	} else if fraction >= float64(p.MeterWarnAt) {
		ink = t.Color.Warning.Default
	}
	container := ui.Box(c).Height(p.HeightMeter).FillWidth().Radius(p.Radius).Background(Color(p.Track)).Role(ui.RoleMeter).
		Label(props.Label).Value(props.Value).Range(low, high, value)
	shown := float32(fraction)
	if MotionReduced(c, props.Motion) {
		container.Jump("meter", shown)
	} else {
		shown = container.AnimateTo("meter", shown, Tween(t.Motion.Duration.Focus))
	}
	ink = theme.EnsureContrast(ink, theme.Composite(p.Track, t.C.Card.Bg), 3.1)
	fillColor := container.AnimateColor("fill", Color(ink), Tween(t.Motion.Duration.Focus))
	rtl := c.Direction() == ui.RightToLeft
	return container.Draw(func(painter *ui.Painter, track ui.Rect) {
		fill := track
		fill.W *= shown
		if rtl {
			fill.X += track.W - fill.W
		}
		if fill.W > 0 {
			painter.Fill(fill, fillColor, p.Radius)
		}
	})
}
