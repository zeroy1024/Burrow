package uikit

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// During a resize only the frozen grid can reuse its bitmap. Caching the
// moving frame invalidates every cell on every width or height change.
func CompositeTerminalPane(animating, remote bool) bool {
	return !remote && !animating
}

// The effect reads the existing Cache layer, including text, fades and
// background. Applying coverage once avoids compositing several softened
// edges and needs no additional pane-sized mask.
type cachedCorners float32

func (cachedCorners) EffectMargin() ui.Point { return ui.Point{} }

func (radius cachedCorners) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	area := snapSurface(p, box)
	// The cache starts at floor(origin), whereas the painted box begins at
	// round(origin). Preserve the source's pixel alignment on fractional DPI.
	x := float32(math.Round(float64(inset.X)))
	y := float32(math.Round(float64(inset.Y)))
	if !useCornerShader(p, area, float32(radius)) {
		p.Clip(area, float32(radius), func() {
			p.ImageRegion(content, ui.Rect{X: x, Y: y, W: area.W * p.Scale(), H: area.H * p.Scale()}, area, ui.ImageOptions{})
		})
		return
	}
	drawCachedCorners(p, area, content, x, y, float32(radius))
}

func drawCachedCorners(p *ui.Painter, area ui.Rect, content *ui.Bitmap, x, y, radius float32) {
	values := layerShader.NewValues().Float(layerRadius, radius).Vec2(layerOrigin, x, y)
	layerShader.Draw(p, area, shader.Options{Values: values, Images: [4]*ui.Bitmap{content}})
}

var (
	layerShader = shader.MustCompile(`package main

var Radius float
var Origin vec2
` + cornerDistance + `
func Fragment(dst vec4, pos vec2) vec4 {
	return image0At(Origin+pos*pixelScale()) * cornerCoverage(pos, Radius)
}
`)
	layerRadius = layerShader.Uniform("Radius")
	layerOrigin = layerShader.Uniform("Origin")
)
