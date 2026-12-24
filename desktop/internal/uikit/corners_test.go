package uikit

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

func TestResizingTerminalReusesFrozenGrid(t *testing.T) {
	if !CompositeTerminalPane(false, false) || CompositeTerminalPane(false, true) || CompositeTerminalPane(true, true) {
		t.Fatal("only a settled terminal pane should be composited")
	}
	var width float32 = 960
	view := ui.NewRecorder(func(c *ui.Context) {
		composite := CompositeTerminalPane(true, false)
		ui.Box(c).Width(width).Height(800).Children(func() {
			colors := TerminalColors{Background: color.NRGBA{A: 255}}
			card := TerminalPaneCard(c, theme.Current().Radius.Pane, colors, composite)
			card.Children(func() {
				ui.Box(c).Absolute().Left(0).Top(0).Size(960, 800).Cache().Children(func() {
					ui.Text(c, "frozen grid")
				})
			})
		})
	}, ui.RecorderOptions{Width: 1920, Height: 1080, Scale: 1.25})
	defer view.Close()
	view.Frame(0)
	view.Frame(time.Second)
	for i := 1; i <= 24; i++ {
		width -= 6
		frame := view.Frame(time.Second + time.Duration(i)*time.Second/60)
		for _, canvas := range frame.Canvases {
			if canvas.W >= 600 && canvas.H >= 600 {
				t.Fatalf("frame %d redrew %dx%d pixels for a frozen grid", i, canvas.W, canvas.H)
			}
		}
	}
}

// Exercise the non-Metal shader in MyGo's software interpreter, even when
// the host normally uses native continuous corners.
func TestContinuousSurface(t *testing.T) {
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		render := func(portable bool) *image.RGBA {
			return ui.Render(func(c *ui.Context) {
				ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Draw(func(p *ui.Painter, r ui.Rect) {
					ink := ui.RGB(255, 255, 255)
					if portable {
						drawContinuous(p, r, ink, 12, 0, ui.Transparent)
					} else {
						p.Fill(r, ink, 12)
					}
				})
			}, 64, 40, scale)
		}
		got := render(true)
		w, h := got.Bounds().Dx(), got.Bounds().Dy()
		if got.RGBAAt(0, 0).R != 0 || got.RGBAAt(w/2, h/2).R != 255 || got.RGBAAt(0, h/2).R != 255 {
			t.Fatalf("scale %v: surface failed to cover its interior or clip its corners", scale)
		}
		if runtime.GOOS == "darwin" {
			want := render(false)
			// Compare integrated coverage per corner, allowing anti-aliasing
			// to distribute the same edge between neighboring device pixels.
			var delta int
			for i := 0; i < len(got.Pix); i += 4 {
				delta += int(got.Pix[i]) - int(want.Pix[i])
			}
			if delta < -4*255 || delta > 4*255 {
				t.Errorf("scale %v: corner area differs by %.2f device pixels", scale, float64(delta)/(4*255))
			}
		}
	}
}

func TestContinuousSurfaceFractionalScale(t *testing.T) {
	const scale = 1.25
	const size = 26
	white := ui.RGB(255, 255, 255)
	blue := ui.RGB(0, 0, 255)
	black := ui.RGB(0, 0, 0)
	// With both ends snapped, the same control can occupy 32 or 33 pixels.
	for _, start := range []float32{2, 4} {
		lo := int(math.Round(float64(start * scale)))
		hi := int(math.Round(float64((start + size) * scale)))
		center := (lo + hi) / 2
		box := ui.Rect{X: start, Y: start, W: size, H: size}
		for _, border := range []bool{false, true} {
			edge := white
			width := float32(0)
			if border {
				edge, width = blue, 1/scale
			}
			got := ui.Render(func(c *ui.Context) {
				ui.Box(c).Fill().Background(black).Draw(func(p *ui.Painter, _ ui.Rect) {
					drawContinuous(p, box, white, 8, width, edge)
				})
			}, 36, 36, scale)
			for i := lo - 1; i <= hi; i++ {
				want := white
				switch i {
				case lo - 1, hi:
					want = black
				case lo, hi - 1:
					want = edge
				}
				pixel := color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}
				if got.RGBAAt(i, center) != pixel || got.RGBAAt(center, i) != pixel {
					t.Fatalf("origin=%v border=%t at %d: row=%v column=%v, want %v", start, border, i, got.RGBAAt(i, center), got.RGBAAt(center, i), want)
				}
			}
		}
	}
}

func TestContinuousCacheMatchesSurface(t *testing.T) {
	const scale = 1.25
	white := ui.RGB(255, 255, 255)
	// The cache starts at floor(2 * 1.25), the surface at round(2 * 1.25).
	src := image.NewRGBA(image.Rect(0, 0, 33, 33))
	draw.Draw(src, image.Rect(1, 1, 33, 33), image.White, image.Point{}, draw.Src)
	bitmap := ui.NewBitmap(src)
	render := func(cache bool) *image.RGBA {
		return ui.Render(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Draw(func(p *ui.Painter, _ ui.Rect) {
				r := ui.Rect{X: 2, Y: 2, W: 26, H: 26}
				if cache {
					drawCachedCorners(p, snapSurface(p, r), bitmap, 1, 1, 8)
				} else {
					drawContinuous(p, r, white, 8, 0, ui.Transparent)
				}
			})
		}, 36, 36, scale)
	}
	got, want := render(true), render(false)
	for i, v := range got.Pix {
		if v != want.Pix[i] {
			t.Fatalf("cache byte %d = %d, want %d", i, v, want.Pix[i])
		}
	}
}

func TestCachedCornersSoftwareFallback(t *testing.T) {
	render := func(cache bool) *image.RGBA {
		return ui.Render(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
				card := ui.Box(c).Absolute().Top(2).Left(2).Size(26, 26).Background(ui.RGB(255, 255, 255))
				if cache {
					card.Cache().Effect(cachedCorners(8))
				} else {
					card.Radius(8)
				}
			})
		}, 36, 36, 1.25)
	}
	got, want := render(true), render(false)
	for i, v := range got.Pix {
		if v != want.Pix[i] {
			t.Fatalf("cache fallback byte %d = %d, want %d", i, v, want.Pix[i])
		}
	}
}

func TestContinuousShadowExcludesInterior(t *testing.T) {
	for _, blur := range []float32{0, 4} {
		got := ui.Render(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Draw(func(p *ui.Painter, _ ui.Rect) {
				drawShadow(p, ui.Rect{X: 8, Y: 8, W: 24, H: 24}, 6, theme.ShadowLayer{
					Spread: 2, Blur: blur, Color: color.NRGBA{R: 255, A: 255},
				})
			})
		}, 40, 40, 1.25)
		if got.RGBAAt(9, 25).R == 0 || got.RGBAAt(10, 25).R != 0 || got.RGBAAt(25, 25).R != 0 {
			t.Fatalf("blur %v: shadow must stop at the surface edge, got %v %v %v", blur, got.RGBAAt(9, 25), got.RGBAAt(10, 25), got.RGBAAt(25, 25))
		}
	}
}

func TestContinuousShadowFollowsTightCorners(t *testing.T) {
	// 1.528665 * 8 exceeds half of 24. The curves meet in the middle,
	// so even the center of an edge can be only partially covered.
	render := func(shadow bool) *image.RGBA {
		return ui.Render(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Draw(func(p *ui.Painter, _ ui.Rect) {
				box := ui.Rect{X: 8, Y: 8, W: 24, H: 24}
				if shadow {
					drawShadow(p, box, 8, theme.ShadowLayer{Spread: 8, Color: color.NRGBA{R: 255, A: 255}})
				} else {
					drawContinuous(p, box, ui.RGB(255, 0, 0), 8, 0, ui.Transparent)
				}
			})
		}, 40, 40, 1.25)
	}
	shadow, fill := render(true), render(false)
	for y := 10; y < 40; y++ {
		for x := 10; x < 40; x++ {
			total := int(shadow.RGBAAt(x, y).R) + int(fill.RGBAAt(x, y).R)
			if total < 254 || total > 256 {
				t.Fatalf("shadow and fill at (%d,%d) cover %d/255", x, y, total)
			}
		}
	}
}
