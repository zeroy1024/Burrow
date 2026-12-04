package uikit

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

var splashHandoff = shader.MustCompile(`package main

var Hole vec4
var Anchor vec2
var Stretch float
var Corner float
var Wash vec4
var Ink vec4
var Glow vec4
var Lip vec4
var Widths vec4
var LipWidth float
var LipTop float
var Tint vec4
var LipTint float
var Fade float

func over(color vec4, coverage float, under vec4) vec4 {
	a := color.a * coverage
	return vec4(color.rgb*a, a) + under*(1.0-a)
}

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

func coverage(p vec2, rect vec4, radius float) float {
	d := distance(p, rect, radius)
	reach := 1.0 + 1.0/Stretch
	if d < -reach {
		return 1.0
	}
	if d > reach {
		return 0.0
	}
	count := 0.0
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			delta := (vec2(float(x), float(y))*0.25 - 0.375) / vec2(Stretch, 1.0)
			if distance(p+delta, rect, radius) <= 0.0 {
				count += 1.0
			}
		}
	}
	return count / 16.0
}

func stroke(p vec2, outside, width float) float {
	r := vec4(Hole.xy+width, Hole.zw-2.0*width)
	return clamp(outside-coverage(p, r, max(0.0, Corner-width)), 0.0, 1.0)
}

func Fragment(dst vec4, pos vec2) vec4 {
	texel := pos / rectSize() * image0Size()
	base := image0Sample(clamp(texel, vec2(0.5), image0Size()-0.5))
	base = over(Wash, 1, base)
	p := Anchor + (pos*pixelScale()-Anchor)/vec2(Stretch, 1.0)
	outside := coverage(p, Hole, Corner)
	base = over(Ink, outside, base)
	if outside > 0.0 && distance(p, Hole, Corner) > -max(Widths.x, Widths.w)-2.0 {
		base = over(vec4(Glow.rgb, Tint.x), stroke(p, outside, Widths.x), base)
		base = over(vec4(Glow.rgb, Tint.y), stroke(p, outside, Widths.y), base)
		base = over(vec4(Glow.rgb, Tint.z), stroke(p, outside, Widths.z), base)
		clipY := LipTop
		if p.y > clipY-1.0 {
			lipRect := vec4(Hole.x, clipY, Hole.z, Hole.y+Hole.w-clipY)
			clip := coverage(p, lipRect, 0.0)
			base = over(vec4(Glow.rgb, Tint.w), clip*stroke(p, outside, Widths.w), base)
			base = over(vec4(Lip.rgb, LipTint), clip*stroke(p, outside, LipWidth), base)
		}
	}
	return base * Fade
}
`)

type handoffBackdrop struct {
	pixels int
	bitmap *ui.Bitmap
}

// Composite the backdrop, hole and rim before applying the veil opacity.
// Drawing the overlap directly avoids a window-sized intermediate texture.
func drawSplashHandoff(layer ui.Element, hole ui.Rect, radius ui.Point, artScale, rim, morph, opacity float32, window ui.Color) {
	backdrop := ui.Local(layer, "handoff-backdrop", func() handoffBackdrop { return handoffBackdrop{} })
	layer.Draw(func(p *ui.Painter, bounds ui.Rect) {
		ds := p.Scale()
		pixels := max(1, int(math.Round(float64(ds*splashBackdropSize))))
		if backdrop.pixels != pixels {
			backdrop.pixels = pixels
			backdrop.bitmap = ui.NewBitmap(splashBackdrop.Image(pixels, pixels, nil))
		}
		stretch := radius.X / radius.Y
		x, y := (hole.X-bounds.X)*ds, (hole.Y-bounds.Y)*ds
		round := func(x float32) float32 { return float32(math.Round(float64(x))) }
		line := func(width float32) float32 { return max(1, round(width*artScale*ds)) }
		alpha := func(a float32) float32 { return float32(splashBlue.Alpha(a*rim).A) / 255 }
		sx, sy := round(x), round(y)
		splashHandoff.Draw(p, bounds, shader.Options{
			Images: [4]*ui.Bitmap{backdrop.bitmap},
			Uniforms: map[string]any{
				"Hole":   [4]float32{sx, sy, round(x+hole.W/stretch*ds) - sx, round(y+hole.H*ds) - sy},
				"Anchor": [2]float32{x, y}, "Stretch": stretch, "Corner": radius.Y * ds,
				"Wash": window.Alpha(morph), "Ink": splashInk.Mix(window, morph), "Glow": splashBlue,
				"Lip": ui.Hex("#8acbff"), "Widths": [4]float32{line(21), line(10), line(3.2), line(4.5)},
				"LipWidth": line(1.6), "LipTop": round(y + (hole.H-radius.Y)*ds),
				"Tint":    [4]float32{alpha(.06), alpha(.13), alpha(.92), alpha(.78)},
				"LipTint": alpha(.72), "Fade": opacity,
			},
		})
	})
}
