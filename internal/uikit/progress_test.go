package uikit

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestMeterLevelsRemainVisibleOnTrack(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		surface := theme.WithAccentPreset(base, theme.AccentYellow)
		theme.Set(surface)
		for _, level := range []float64{.6, .8, .95} {
			pixels := ui.Render(func(c *ui.Context) {
				Install(c)
				Meter(c, level, 0, 1, MeterProps{Motion: MotionReduce}).Width(100)
			}, 100, 8, 2)
			fill := color.NRGBAModel.Convert(pixels.At(20, 4)).(color.NRGBA)
			track := color.NRGBAModel.Convert(pixels.At(196, 4)).(color.NRGBA)
			if contrast := theme.Contrast(fill, track); contrast < 3 {
				t.Errorf("%s meter at %.0f%%: fill contrast %.2f", surface.Name, level*100, contrast)
			}
		}
	}
}

func TestProgressStatesContrastWithRenderedTrack(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		surface := theme.WithAccentPreset(base, theme.AccentYellow)
		theme.Set(surface)
		t.Run(surface.Name, func(t *testing.T) {
			for _, state := range []struct {
				name string
				tone ProgressTone
			}{
				{name: "running", tone: ProgressRunning},
				{name: "paused", tone: ProgressPaused},
				{name: "done", tone: ProgressDone},
				{name: "error", tone: ProgressError},
			} {
				t.Run(state.name, func(t *testing.T) {
					pixels := ui.Render(func(c *ui.Context) {
						Install(c)
						c.Root().Background(Color(surface.Color.Surface.Card))
						Progress(c, ProgressProps{
							Value: .6, Height: 8, Tone: state.tone, Motion: MotionReduce,
						}).Width(100)
					}, 100, 10, 2)
					fill := color.NRGBA(pixels.RGBAAt(20, 8))
					track := color.NRGBA(pixels.RGBAAt(180, 8))
					if contrast := theme.Contrast(fill, track); contrast < 3 {
						t.Errorf("fill %v on track %v has %.2f:1 contrast, want at least 3:1", fill, track, contrast)
					}
				})
			}
		})
	}
}

func TestOrangeDataFillStaysColorfulAgainstTheTrack(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	surface := theme.WithAccentPreset(theme.Light(), theme.AccentOrange)
	theme.Set(surface)
	pixels := ui.Render(func(c *ui.Context) {
		Install(c)
		c.Root().Background(Color(surface.Color.Surface.Card))
		ui.Column(c).Gap(4).Children(func() {
			Meter(c, .6, 0, 1, MeterProps{Motion: MotionReduce}).Width(100)
			Progress(c, ProgressProps{Value: .6, Motion: MotionReduce}).Width(100)
		})
	}, 100, 18, 2)
	for _, test := range []struct {
		name string
		y    int
	}{{"meter", 4}, {"progress", 19}} {
		t.Run(test.name, func(t *testing.T) {
			fill := color.NRGBA(pixels.RGBAAt(20, test.y))
			track := color.NRGBA(pixels.RGBAAt(180, test.y))
			orange := theme.RadixDark.Orange[7]
			if int(fill.R)-int(fill.B) < int(orange.R)-int(orange.B) || theme.Contrast(fill, track) < 3 {
				t.Fatalf("fill %v should stay orange and visible on %v", fill, track)
			}
		})
	}
}

func TestProgressPaintPreservesFillAndRoundedClip(t *testing.T) {
	const width, height = 80, 14
	style := theme.Current()
	track := color.NRGBA{R: 40, G: 50, B: 60, A: 255}
	fill := color.NRGBA{R: 230, G: 150, B: 50, A: 255}
	for _, direction := range []ui.Direction{ui.LeftToRight, ui.RightToLeft} {
		for _, value := range []float32{0, 0.031, 0.425, 1} {
			render := func(view func(*ui.Context)) *image.RGBA {
				return ui.Render(func(c *ui.Context) {
					ui.Box(c).Direction(direction).Absolute().Left(4).Top(4).Size(width, height).Children(func() { view(c) })
				}, width+8, height+8, 2)
			}
			want := render(func(c *ui.Context) {
				ui.Box(c).Height(height).Radius(style.Radius.Bar).Background(Color(track)).Clip().FillWidth().Children(func() {
					ui.Box(c).Height(height).WidthPercent(value * 100).Radius(style.Radius.Bar).Background(Color(fill))
				})
			})
			got := render(func(c *ui.Context) {
				Progress(c, ProgressProps{Value: value, Track: track, Fill: fill, Height: height})
			})
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("progress at %.3f with direction %v changed the rendered track or fill", value, direction)
			}
		}
	}
}
