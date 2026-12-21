package uikit

import (
	"math"
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/assets"
)

const (
	splashHoleTime       = 280 * time.Millisecond
	splashPeekAt         = 220 * time.Millisecond
	splashPeekTime       = 380 * time.Millisecond
	splashLeftEarAt      = 550 * time.Millisecond
	splashRightEarAt     = 700 * time.Millisecond
	splashEarTime        = 350 * time.Millisecond
	splashBlinkAt        = 819 * time.Millisecond
	splashBlinkTime      = 98 * time.Millisecond
	splashAnticipateAt   = 950 * time.Millisecond
	splashAnticipateTime = 72 * time.Millisecond
	splashDuckAt         = splashAnticipateAt + splashAnticipateTime
	splashDuckTime       = 178 * time.Millisecond
	splashMorphTime      = 470 * time.Millisecond
	splashVeilFadeAt     = 110 * time.Millisecond
	splashVeilFadeTime   = 415 * time.Millisecond
	splashHoleBounce     = .08
	splashPeekBounce     = .18
	splashRabbitRatio    = .266
	splashArtWidth       = 512
	splashArtHeight      = 446
	splashBackdropSize   = 128
)

// StartupSplashVeilEnd is when the artwork no longer contributes to the handoff.
const StartupSplashVeilEnd = splashVeilFadeAt + splashVeilFadeTime

var (
	splashBackdrop = splashSVG("backdrop")
	splashLeftEar  = splashSVG("left-ear")
	splashRightEar = splashSVG("right-ear")
	splashHead     = splashSVG("head")
	splashPrompt   = splashSVG("prompt")
	splashCursor   = splashSVG("cursor")
	splashInk      = ui.Hex("#111a2b")
	splashBlue     = Color(theme.Hex("#0090ff"))
)

func splashSVG(name string) *ui.SVG {
	data, err := assets.Splash.ReadFile("splash/" + name + ".svg")
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(data)
}

// StartupSplashFrame describes the current time in the startup scene and handoff.
type StartupSplashFrame struct {
	Age, OpeningAge, StillFade time.Duration
	Window                     ui.Color
	Opening, Reduced           bool
}

// StartupSplashOrigin is the point at which the logo and workspace meet.
func StartupSplashOrigin(width, height float32) ui.Point {
	return ui.Point{X: width * .5, Y: height * .595}
}

// DrawStartupSplash builds the vector artwork within the caller's input shield.
func DrawStartupSplash(c *ui.Context, frame StartupSplashFrame) {
	width, height := c.Size()
	if width <= 0 || height <= 0 {
		return
	}
	origin := StartupSplashOrigin(width, height)
	opacity, morph := float32(1), float32(0)
	if frame.Opening {
		if frame.Reduced {
			opacity -= splashEase(frame.OpeningAge, frame.StillFade)
		} else {
			morph = splashEase(frame.OpeningAge, splashMorphTime)
			opacity -= splashEase(frame.OpeningAge-splashVeilFadeAt, splashVeilFadeTime)
		}
	}
	if opacity <= 0 {
		return
	}
	layer := ui.Box(c).Key("splash-scene").Absolute().Fill().PassThrough().Opacity(opacity)
	if morph == 1 && frame.Window.A == 255 {
		// The opaque window fill covers the backdrop, and the rim has faded out.
		layer.Background(frame.Window)
		return
	}
	artScale := height * splashRabbitRatio / splashArtHeight
	hole, peek := float32(1), float32(1)
	if !frame.Reduced {
		hole = layer.AnimateTo("hole", splashAfter(frame.Age, 0), ui.Animation{Spring: Spring(theme.Spring{Duration: splashHoleTime, Bounce: splashHoleBounce})})
		peek = layer.AnimateTo("peek", splashAfter(frame.Age, splashPeekAt), ui.Animation{Spring: Spring(theme.Spring{Duration: splashPeekTime, Bounce: splashPeekBounce})})
	}
	holeWidth := max(float32(1), splashMix(1, 583*artScale, hole))
	holeHeight := max(float32(1), splashMix(1, 169*artScale, hole))
	size := ui.Point{X: splashMix(holeWidth, width, morph), Y: splashMix(holeHeight, height, morph)}
	center := ui.Point{X: origin.X, Y: splashMix(origin.Y, height/2, morph)}
	holeRect := ui.Rect{X: center.X - size.X/2, Y: center.Y - size.Y/2, W: size.X, H: size.Y}
	windowRadius := theme.Current().Radius.Window
	radius := ui.Point{X: splashMix(size.X/2, windowRadius, morph), Y: splashMix(size.Y/2, windowRadius, morph)}
	rim := (1 - morph) * min(1, hole)
	// Reuse the same small gradient texture in the intro and the handoff.
	backdrop := ui.Local(layer, "splash-backdrop", func() handoffBackdrop { return handoffBackdrop{} })
	if runtime.GOOS == "darwin" && backdrop.accelerated && !frame.Reduced && opacity < 1 && morph < 1 && frame.Age >= splashDuckAt+splashDuckTime {
		drawSplashHandoff(layer.Opacity(1), backdrop, holeRect, radius, artScale, rim, morph, opacity, frame.Window)
		return
	}
	layer.Children(func() {
		ui.Box(c).Absolute().Fill().PassThrough().Draw(func(p *ui.Painter, bounds ui.Rect) {
			backdrop.accelerated = p.Accelerated()
			p.Image(backdrop.image(p.Scale()), bounds, ui.FillBox)
			if morph > 0 {
				p.Fill(bounds, frame.Window.Alpha(morph), 0)
			}
			withSplashRoundRect(p, holeRect, radius, func(local ui.Rect) {
				p.Fill(local, splashInk.Mix(frame.Window, morph), radius.Y)
				p.Stroke(local, splashBlue.Alpha(.06*rim), radius.Y, 21*artScale)
				p.Stroke(local, splashBlue.Alpha(.13*rim), radius.Y, 10*artScale)
				p.Stroke(local, splashBlue.Alpha(.92*rim), radius.Y, 3.2*artScale)
			})
		})
		drawSplashRabbit(c, frame, origin, artScale, peek)
		if morph < 1 {
			ui.Box(c).Absolute().Fill().PassThrough().Draw(func(p *ui.Painter, _ ui.Rect) {
				withSplashRoundRect(p, holeRect, radius, func(local ui.Rect) {
					lip := ui.Rect{X: local.X, Y: local.Y + local.H - radius.Y, W: local.W, H: radius.Y}
					p.Clip(lip, 0, func() {
						p.Stroke(local, splashBlue.Alpha(.78*rim), radius.Y, 4.5*artScale)
						p.Stroke(local, ui.Hex("#8acbff").Alpha(.72*rim), radius.Y, 1.6*artScale)
					})
				})
			})
		}
	})
}

// Stretch a native rounded rectangle to get elliptical corners without rebuilding
// and uploading path masks at each intermediate window size.
func withSplashRoundRect(p *ui.Painter, rect ui.Rect, radius ui.Point, draw func(ui.Rect)) {
	if rect.W <= 0 || rect.H <= 0 || radius.X <= 0 || radius.Y <= 0 {
		return
	}
	stretch := radius.X / radius.Y
	if stretch <= 0 || math.IsNaN(float64(stretch)) || math.IsInf(float64(stretch), 0) {
		return
	}
	rect.W /= stretch
	p.Transform(ui.Scaling(stretch, 1), rect.X, rect.Y, func() { draw(rect) })
}

func drawSplashRabbit(c *ui.Context, frame StartupSplashFrame, origin ui.Point, scale, peek float32) {
	w, h := splashArtWidth*scale, splashArtHeight*scale
	top := origin.Y - h*peek
	var left, right, lean float32
	eye := float32(1)
	if !frame.Reduced {
		lift := splashProgress(frame.Age-splashPeekAt, splashPeekTime)
		lean = 7 * float32(math.Sin(math.Pi*float64(lift)))
		left = -lean - 17*splashEarFlick(frame.Age-splashLeftEarAt)
		right = -lean + 18*splashEarFlick(frame.Age-splashRightEarAt)
		blink := splashProgress(frame.Age-splashBlinkAt, splashBlinkTime)
		eye -= .92 * float32(math.Sin(math.Pi*float64(blink)))
		anticipate := splashEase(frame.Age-splashAnticipateAt, splashAnticipateTime)
		duck := splashProgress(frame.Age-splashDuckAt, splashDuckTime)
		top += h * (-.045*anticipate + 1.13*duck*duck)
	}
	if top >= origin.Y {
		return
	}
	// The ears share the head's bounds and never receive input. Draw them in
	// the same pass, keeping just the blinking cursor on its own opacity layer.
	ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(origin.Y).Clip().PassThrough().Children(func() {
		ui.Box(c).Absolute().Left(origin.X-w/2).Top(top).Size(w, h).PassThrough().
			TransformOrigin(.5, 1).Rotate(-lean * .23).Draw(func(p *ui.Painter, rect ui.Rect) {
			earY := rect.Y + (560-260)*scale
			p.Transform(ui.Rotation(left), rect.X+(410-256)*scale, earY, func() { p.Image(splashLeftEar, rect, ui.FillBox) })
			p.Transform(ui.Rotation(right), rect.X+(597-256)*scale, earY, func() { p.Image(splashRightEar, rect, ui.FillBox) })
			p.Image(splashHead, rect, ui.FillBox)
			p.Image(splashPrompt, rect, ui.FillBox)
		}).Children(func() {
			ui.Image(c, splashCursor).Absolute().Fill().PassThrough().Opacity(eye)
		})
	})
}

func splashAfter(age, start time.Duration) float32 {
	if age > start {
		return 1
	}
	return 0
}

func splashProgress(age, duration time.Duration) float32 {
	if duration <= 0 {
		if age >= 0 {
			return 1
		}
		return 0
	}
	return float32(min(1, max(0, float64(age)/float64(duration))))
}

func splashEase(age, duration time.Duration) float32 {
	t := splashProgress(age, duration)
	return t * t * (3 - 2*t)
}

func splashMix(from, to, progress float32) float32 {
	return from + (to-from)*progress
}

func splashEarFlick(age time.Duration) float32 {
	t := float64(splashProgress(age, splashEarTime))
	return float32(math.Sin(3.2*math.Pi*t) * (1 - t) * (1 - t))
}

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

var (
	splashHandoffHole     = splashHandoff.Uniform("Hole")
	splashHandoffAnchor   = splashHandoff.Uniform("Anchor")
	splashHandoffStretch  = splashHandoff.Uniform("Stretch")
	splashHandoffCorner   = splashHandoff.Uniform("Corner")
	splashHandoffWash     = splashHandoff.Uniform("Wash")
	splashHandoffInk      = splashHandoff.Uniform("Ink")
	splashHandoffGlow     = splashHandoff.Uniform("Glow")
	splashHandoffLip      = splashHandoff.Uniform("Lip")
	splashHandoffWidths   = splashHandoff.Uniform("Widths")
	splashHandoffLipWidth = splashHandoff.Uniform("LipWidth")
	splashHandoffLipTop   = splashHandoff.Uniform("LipTop")
	splashHandoffTint     = splashHandoff.Uniform("Tint")
	splashHandoffLipTint  = splashHandoff.Uniform("LipTint")
	splashHandoffFade     = splashHandoff.Uniform("Fade")
)

type handoffBackdrop struct {
	accelerated bool
	pixels      int
	bitmap      *ui.Bitmap
	values      *shader.Values
}

func (b *handoffBackdrop) image(scale float32) *ui.Bitmap {
	pixels := max(1, int(math.Round(float64(scale*splashBackdropSize))))
	if b.pixels != pixels {
		b.pixels = pixels
		b.bitmap = ui.NewBitmap(splashBackdrop.Image(pixels, pixels, nil))
	}
	return b.bitmap
}

// Composite the backdrop, hole and rim directly without a full-window intermediate.
func drawSplashHandoff(layer ui.Element, backdrop *handoffBackdrop, hole ui.Rect, radius ui.Point, artScale, rim, morph, opacity float32, window ui.Color) {
	if backdrop.values == nil {
		backdrop.values = splashHandoff.NewValues()
	}
	layer.Draw(func(p *ui.Painter, bounds ui.Rect) {
		ds := p.Scale()
		if hole.W <= 0 || hole.H <= 0 || radius.X <= 0 || radius.Y <= 0 {
			return
		}
		stretch := radius.X / radius.Y
		if stretch <= 0 || math.IsNaN(float64(stretch)) || math.IsInf(float64(stretch), 0) {
			return
		}
		x, y := (hole.X-bounds.X)*ds, (hole.Y-bounds.Y)*ds
		round := func(x float32) float32 { return float32(math.Round(float64(x))) }
		line := func(width float32) float32 { return width * artScale * ds }
		alpha := func(a float32) float32 { return float32(splashBlue.Alpha(a*rim).A) / 255 }
		sx, sy := round(x), round(y)
		backdrop.values.
			Vec4(splashHandoffHole, sx, sy, round(x+hole.W/stretch*ds)-sx, round(y+hole.H*ds)-sy).
			Vec2(splashHandoffAnchor, x, y).
			Float(splashHandoffStretch, stretch).
			Float(splashHandoffCorner, radius.Y*ds).
			Color(splashHandoffWash, window.Alpha(morph)).
			Color(splashHandoffInk, splashInk.Mix(window, morph)).
			Color(splashHandoffGlow, splashBlue).
			Color(splashHandoffLip, ui.Hex("#8acbff")).
			Vec4(splashHandoffWidths, line(21), line(10), line(3.2), line(4.5)).
			Float(splashHandoffLipWidth, line(1.6)).
			Float(splashHandoffLipTop, round(y+(hole.H-radius.Y)*ds)).
			Vec4(splashHandoffTint, alpha(.06), alpha(.13), alpha(.92), alpha(.78)).
			Float(splashHandoffLipTint, alpha(.72)).
			Float(splashHandoffFade, opacity)
		splashHandoff.Draw(p, bounds, shader.Options{
			Images: [4]*ui.Bitmap{backdrop.image(ds)},
			Values: backdrop.values,
		})
	})
}
