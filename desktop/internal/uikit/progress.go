package uikit

import (
	"image/color"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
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

	height := props.Height
	if height == 0 {
		height = t.Size.Progress
	}
	if props.Thin {
		height = 2
	}
	track, fill := t.Color.Border.Subtle, t.Color.Accent.Default
	switch props.Tone {
	case ProgressPaused:
		fill = t.Color.Status.Paused
	case ProgressDone:
		fill = t.Color.Success.Default
	case ProgressError:
		fill = t.Color.Danger.Default
	}
	if props.Track.A != 0 {
		track = props.Track
	}
	if props.Fill.A != 0 {
		fill = props.Fill
	}
	bar := ui.Box(c).Height(height).Radius(t.Radius.Bar).Background(Color(track)).FillWidth().
		Role(ui.RoleProgress).Label(props.Label)
	ink := Color(theme.EnsureContrast(fill, theme.Composite(track, t.Color.Surface.Card), 3.1))
	if props.Value < 0 {
		bar.Value(locales.T("messageInProgress")).Range(0, 1, -1)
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
			painter.Clip(track, t.Radius.Bar, func() { painter.Fill(segment, ink, t.Radius.Bar) })
			painter.AnimationFrame()
		})
	}
	bar.Range(0, 1, float64(props.Value))
	motion := ui.Local(bar, "uikit.progress.motion", func() paintScalar { return paintScalar{} })
	motion.Set(c.Now(), props.Value, props.Animation, MotionReduced(c, props.Motion) || c.Instant())
	rtl := c.Direction() == ui.RightToLeft
	return bar.Draw(func(painter *ui.Painter, track ui.Rect) {
		scale := painter.Scale()
		if scale <= 0 {
			scale = 1
		}
		trackPx := float64(track.W * scale)
		motion.setPixelSpan(trackPx)
		shown, moving := motion.Sample(painter.Now())
		if moving {
			motion.scheduleNextPixel(painter, painter.Now(), trackPx)
		}
		segment := track
		segment.W *= min(max(shown, 0), 1)
		if rtl {
			segment.X += track.W - segment.W
		}
		if segment.W > 0 {
			painter.Clip(track, t.Radius.Bar, func() { painter.Fill(segment, ink, t.Radius.Bar) })
		}
	})
}
