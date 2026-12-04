package uikit

import (
	"image/color"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type ProgressProps struct {
	Value, Height float32
	Track, Fill   color.NRGBA
	Animation     ui.Animation
	Tone          ProgressTone
	Thin          bool
	Motion        MotionMode
	Label         string
}

type ProgressTone uint8

const (
	ProgressRunning ProgressTone = iota
	ProgressPaused
	ProgressDone
	ProgressError
)

func Progress(c *ui.Context, props ProgressProps) ui.Element {
	t := theme.Current()
	p := t.C.Progress
	height := props.Height
	if height == 0 {
		height = p.Height
	}
	if props.Thin {
		height = t.Space.N2
	}
	track, fill := p.Track, p.Fill
	switch props.Tone {
	case ProgressPaused:
		fill = p.FillPaused
	case ProgressDone:
		fill = p.FillDone
	case ProgressError:
		fill = p.FillError
	}
	if props.Track.A != 0 {
		track = props.Track
	}
	if props.Fill.A != 0 {
		fill = props.Fill
	}
	bar := ui.Box(c).Height(height).Radius(p.Radius).Background(Color(track)).FillWidth().
		Role(ui.RoleProgress).Label(props.Label)
	ink := Color(theme.EnsureContrast(fill, theme.Composite(track, t.C.Card.Bg), 3.1))
	if props.Value < 0 {
		bar.Value(locales.MessageInProgress()).Range(0, 1, -1)
		if MotionReduced(c, props.Motion) {
			return bar.Clip().Children(func() {
				ui.Box(c).Fill().Stripes(ink, height*2, height*2, 45)
			})
		}
		start := *ui.Local(bar, "uikit.progress.start", c.Now)
		period := max(t.Motion.Duration.Spin, time.Millisecond)
		return bar.Draw(func(painter *ui.Painter, track ui.Rect) {
			phase := float32(painter.Now().Sub(start)%period) / float32(period)
			segment := track
			segment.X += track.W * (phase*1.4 - .4)
			segment.W *= .4
			painter.Clip(track, p.Radius, func() { painter.Fill(segment, ink, p.Radius) })
			painter.AnimationFrame()
		})
	}
	bar.Range(0, 1, float64(props.Value))
	shown := props.Value
	if MotionReduced(c, props.Motion) {
		bar.Jump("progress", props.Value)
	} else {
		shown = bar.AnimateTo("progress", props.Value, props.Animation)
	}
	rtl := c.Direction() == ui.RightToLeft
	return bar.Draw(func(painter *ui.Painter, track ui.Rect) {
		segment := track
		segment.W *= min(max(shown, 0), 1)
		if rtl {
			segment.X += track.W - segment.W
		}
		if segment.W > 0 {
			painter.Clip(track, p.Radius, func() { painter.Fill(segment, ink, p.Radius) })
		}
	})
}
