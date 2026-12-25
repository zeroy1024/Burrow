package uikit

import (
	"math"
	"runtime"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

// SurfaceFill keeps MyGo's native continuous shape on macOS. Other GPU
// renderers get the same contour as the launch animation without a layer
// or a pane-sized path mask. Use this on the final background of a surface.
func SurfaceFill(e ui.Element, ink ui.Color) ui.Element {
	if runtime.GOOS == "darwin" {
		return e.Background(ink)
	}
	return e.Material(continuousSurface(ink))
}

type continuousSurface ui.Color

func (s continuousSurface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	r := radii[0]
	if radii != [4]float32{r, r, r, r} {
		p.FillRadii(box, radii, ui.Color(s))
		return
	}
	FillRounded(p, box, ui.Color(s), r)
}

// SurfaceBorder preserves layout and the input's hit target. The paint pass
// computes both edges of the stroke using the same curve as the fill.
func SurfaceBorder(e ui.Element, fill ui.Color, width float32, edge ui.Color) ui.Element {
	return surfaceBorder(e, fill, width, edge, 0)
}

// Extra emphasis goes inside the border without consuming layout space.
func surfaceBorder(e ui.Element, fill ui.Color, width float32, edge ui.Color, extra float32) ui.Element {
	if runtime.GOOS == "darwin" {
		if extra > 0 {
			e.InsetShadow(0, 0, 0, extra, edge)
		}
		return e.Background(fill).Border(width, edge)
	}
	return e.Border(width, ui.Transparent).Material(borderedSurface{fill, width, edge, extra})
}

type borderedSurface struct {
	fill  ui.Color
	width float32
	edge  ui.Color
	extra float32
}

func (b borderedSurface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if b.extra > 0 && useCornerShader(p, box, radii[0]) {
		drawContinuous(p, box, b.fill, radii[0], snappedBorder(p, b.width)+b.extra, b.edge)
		return
	}
	drawSurface(p, box, radii[0], b.fill, b.width+b.extra, b.edge)
}

// FocusOutline draws the ring outside the control's painted contour. Leave
// Draw free for controls that animate their fill independently of layout.
func FocusOutline(e ui.Element, radius float32, t *theme.Theme) ui.Element {
	e.FocusRing(false)
	layers := t.Shadow.ControlFocus
	if runtime.GOOS == "darwin" {
		return Shadow(e, layers)
	}
	return e.DrawOver(func(p *ui.Painter, box ui.Rect) {
		for i := len(layers) - 1; i >= 0; i-- {
			ShadowRounded(p, box, radius, layers[i])
		}
	})
}

// SurfaceShadow casts the surface's actual silhouette. Blurred inset shadows
// and native macOS shadows retain the renderer's own handling of the border.
func SurfaceShadow(e ui.Element, fill ui.Color, layers theme.Shadow) ui.Element {
	if runtime.GOOS == "darwin" || len(layers) == 0 {
		return Shadow(SurfaceFill(e, fill), layers)
	}
	return SurfaceMaterialShadow(e, continuousSurface(fill), layers)
}

func scaleShadow(layers theme.Shadow, opacity float32) theme.Shadow {
	scaled := make(theme.Shadow, len(layers))
	for i, layer := range layers {
		layer.Color.A = uint8(math.Round(float64(float32(layer.Color.A) * opacity)))
		scaled[i] = layer
	}
	return scaled
}

// SurfaceBorderShadow combines a continuous-corner border with an outer shadow
// scaled by opacity so floating bordered surfaces stay consistent off macOS.
func SurfaceBorderShadow(e ui.Element, fill ui.Color, width float32, edge ui.Color, layers theme.Shadow, opacity float32) ui.Element {
	if opacity <= 0 || len(layers) == 0 {
		return SurfaceBorder(e, fill, width, edge)
	}
	scaled := scaleShadow(layers, opacity)
	if runtime.GOOS == "darwin" {
		return Shadow(SurfaceBorder(e, fill, width, edge), scaled)
	}
	return SurfaceMaterialShadow(e.Border(width, ui.Transparent), borderedSurface{fill, width, edge, 0}, scaled)
}

func SurfaceMaterialShadow(e ui.Element, fill ui.Material, layers theme.Shadow) ui.Element {
	if runtime.GOOS == "darwin" || len(layers) == 0 {
		return Shadow(e.Material(fill), layers)
	}
	for i := len(layers) - 1; i >= 0; i-- {
		if sh := layers[i]; sh.Inset && !insetRing(sh) {
			e.InsetShadow(sh.X, sh.Y, sh.Blur, sh.Spread, Color(sh.Color))
		}
	}
	return e.Material(shadowedSurface{fill, layers})
}

type shadowedSurface struct {
	fill   ui.Material
	layers theme.Shadow
}

func insetRing(sh theme.ShadowLayer) bool {
	return sh.Inset && sh.Blur == 0 && sh.X == 0 && sh.Y == 0 && sh.Spread > 0
}

func (s shadowedSurface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	for i := len(s.layers) - 1; i >= 0; i-- {
		if sh := s.layers[i]; !sh.Inset && sh.Color.A != 0 {
			ShadowRounded(p, box, radii[0], sh)
		}
	}
	s.fill.PaintMaterial(p, box, radii)
	for i := len(s.layers) - 1; i >= 0; i-- {
		if sh := s.layers[i]; insetRing(sh) && sh.Color.A != 0 {
			// Preserve fractional shadow spreads, including the pane hairline.
			if useCornerShader(p, box, radii[0]) {
				drawContinuous(p, box, ui.Transparent, radii[0], sh.Spread, Color(sh.Color))
			} else {
				p.Stroke(box, Color(sh.Color), radii[0], sh.Spread)
			}
		}
	}
}

// MyGo snaps both edges of the draw quad independently, but passes the
// unsnapped size to rectSize(). At 125% a 26dp control can cover
// 32 or 33 pixels depending on its origin. Match the actual draw quad.
func snapSurface(p *ui.Painter, box ui.Rect) ui.Rect {
	scale := p.Scale()
	snap := func(v float32) float32 { return float32(math.Round(float64(v*scale))) / scale }
	x, y := snap(box.X), snap(box.Y)
	return ui.Rect{X: x, Y: y, W: snap(box.X+box.W) - x, H: snap(box.Y+box.H) - y}
}

// Keep the native fast path for pills, circles and software renderers. The
// latter would otherwise interpret a shader for every pixel of every panel.
func useCornerShader(p *ui.Painter, box ui.Rect, radius float32) bool {
	return runtime.GOOS != "darwin" && radius > 0 && 2*radius < min(box.W, box.H) && p.Accelerated()
}

func FillRounded(p *ui.Painter, box ui.Rect, ink ui.Color, radius float32) {
	drawSurface(p, box, radius, ink, 0, ui.Transparent)
}

func StrokeRounded(p *ui.Painter, box ui.Rect, ink ui.Color, radius, width float32) {
	drawSurface(p, box, radius, ui.Transparent, width, ink)
}

func snappedBorder(p *ui.Painter, width float32) float32 {
	return max(1, float32(math.Round(float64(p.Scale()*width)))) / p.Scale()
}

func drawSurface(p *ui.Painter, box ui.Rect, radius float32, fill ui.Color, width float32, edge ui.Color) {
	if box.W <= 0 || box.H <= 0 || (fill.A == 0 && (width <= 0 || edge.A == 0)) {
		return
	}
	if useCornerShader(p, box, radius) {
		if width > 0 {
			width = snappedBorder(p, width)
		}
		drawContinuous(p, box, fill, radius, width, edge)
		return
	}
	if fill.A != 0 {
		p.Fill(box, fill, radius)
	}
	if width > 0 && edge.A != 0 {
		p.Stroke(box, edge, radius, width)
	}
}

func drawContinuous(p *ui.Painter, box ui.Rect, ink ui.Color, radius, width float32, edge ui.Color) {
	// Draw copies the uniforms before returning. Reuse their backing memory
	// across all the rows of a list, without sharing state across windows.
	values := surfaceValues.Get().(*shader.Values)
	values.Float(surfaceRadius, radius).Color(surfaceInk, ink).Float(surfaceWidth, width).Color(surfaceEdge, edge)
	surfaceShader.Draw(p, snapSurface(p, box), shader.Options{Values: values})
	surfaceValues.Put(values)
}

const cornerDistance = `
// Match the symmetric case of MyGo's continuous-corner distance in the
// unstretched device-pixel rectangle (MyGo contributors, MIT).
func distance(p vec2, rect vec4, radius float) float {
	inside := min(p-rect.xy, rect.xy+rect.zw-p)
	edge := -min(inside.x, inside.y)
	r := min(radius, min(rect.z, rect.w)*0.5)
	extent := r * 1.528665
	if r <= 0.0 || max(inside.x, inside.y) >= extent {
		return edge
	}
	v := 1.0 - inside/extent
	n := length(v)
	ratio := min(v.x, v.y) / max(v.x, v.y)
	curve := ((((ratio*-0.926054+3.15601)*ratio-3.64122)*ratio+1.26803)*ratio + 0.268531)
	continuous := n + 1.0 - 1.0/(1.0-ratio*ratio*min(n, 1.0)*curve)
	circular := length(max(vec2(0.0), v*1.528665-0.528665))*0.654166 + 0.345834
	clampXY := clamp((1.528665-rect.zw/(2.0*r))/0.528665, vec2(0.0), vec2(1.0))
	lean := 1.0
	if v.y <= v.x {
		lean = -1.0
	}
	ease := clamp(0.5-lean+lean*ratio, 0.0, 1.0)
	shrink := mix(extent, r, max(clampXY.x, clampXY.y))
	d := min(max(shrink-inside.x, shrink-inside.y), 0.0)
	return max(edge, d+extent*(mix(continuous, circular, mix(clampXY.x, clampXY.y, ease))-1.0))
}

func cornerCoverage(pos vec2, radius float) float {
	d := distance(pos, vec4(0.0, 0.0, rectSize()), radius)
	return clamp(0.5 - d * pixelScale(), 0.0, 1.0)
}
`

var (
	surfaceShader = shader.MustCompile(`package main

var Ink vec4
var Radius float
var Edge vec4
var Width float
` + cornerDistance + `
func Fragment(dst vec4, pos vec2) vec4 {
	outer := cornerCoverage(pos, Radius)
	fill := vec4(Ink.rgb * Ink.a, Ink.a)
	if Width <= 0.0 || Edge.a == 0.0 {
		return fill * outer
	}
	innerSize := rectSize() - vec2(2.0*Width)
	inner := 0.0
	if min(innerSize.x, innerSize.y) > 0 {
		d := distance(pos, vec4(Width, Width, innerSize), max(0.0, Radius-Width))
		inner = clamp(0.5 - d * pixelScale(), 0.0, outer)
	}
	a := (outer - inner) * Edge.a
	return vec4(Edge.rgb*a, a) + fill * (outer-a)
}
`)
	surfaceInk    = surfaceShader.Uniform("Ink")
	surfaceRadius = surfaceShader.Uniform("Radius")
	surfaceWidth  = surfaceShader.Uniform("Width")
	surfaceEdge   = surfaceShader.Uniform("Edge")
	surfaceValues = sync.Pool{New: func() any { return surfaceShader.NewValues() }}
)

// ShadowRounded draws an outer shadow only outside the casting contour.
// Translucent surfaces, in particular glass menus, must not show it inside.
func ShadowRounded(p *ui.Painter, box ui.Rect, radius float32, sh theme.ShadowLayer) {
	if sh.Color.A == 0 {
		return
	}
	if !useCornerShader(p, box, radius) {
		p.Shadow(box, radius, sh.X, sh.Y, sh.Blur, sh.Spread, Color(sh.Color))
		return
	}
	drawShadow(p, box, radius, sh)
}

func drawShadow(p *ui.Painter, box ui.Rect, radius float32, sh theme.ShadowLayer) {
	cast := snapSurface(p, ui.Rect{X: box.X + sh.X - sh.Spread, Y: box.Y + sh.Y - sh.Spread, W: box.W + 2*sh.Spread, H: box.H + 2*sh.Spread})
	box = snapSurface(p, box)
	// Like the native painter, use blur/2 as sigma and stop at three sigma.
	margin := 1.5 * sh.Blur
	area := snapSurface(p, ui.Rect{X: cast.X - margin, Y: cast.Y - margin, W: cast.W + 2*margin, H: cast.H + 2*margin})
	values := shadowShader.NewValues().Color(shadowInk, Color(sh.Color)).
		Vec3(shadowShape, radius, max(0, radius+sh.Spread), sh.Blur/2).
		Vec4(shadowBounds, box.X-area.X, box.Y-area.Y, box.W, box.H).
		Vec4(shadowCast, cast.X-area.X, cast.Y-area.Y, cast.W, cast.H)
	shadowShader.Draw(p, area, shader.Options{Values: values})
}

var (
	shadowShader = shader.MustCompile(`package main

var Ink vec4
var Shape vec3
var Bounds vec4
var Cast vec4
` + cornerDistance + `
func Fragment(dst vec4, pos vec2) vec4 {
	outside := clamp(0.5 + distance(pos, Bounds, Shape.x)*pixelScale(), 0.0, 1.0)
	if outside == 0.0 {
		return vec4(0.0)
	}
	d := distance(pos, Cast, Shape.y)
	amount := clamp(0.5-d*pixelScale(), 0.0, 1.0)
	if Shape.z*pixelScale() >= 0.5 {
		// Approximate the Gaussian falloff along the local edge normal.
		x := clamp(d/Shape.z, -3.0, 3.0)
		amount = 1.0 / (1.0 + exp(x*(1.59577+0.07135*x*x)))
	}
	a := Ink.a * amount * outside
	return vec4(Ink.rgb*a, a)
}
`)
	shadowInk    = shadowShader.Uniform("Ink")
	shadowShape  = shadowShader.Uniform("Shape")
	shadowBounds = shadowShader.Uniform("Bounds")
	shadowCast   = shadowShader.Uniform("Cast")
)
