package uikit

import (
	"image/color"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type Placement uint8

const (
	PlacementBottom Placement = iota
	PlacementBottomEnd
	PlacementTop
	PlacementLeft
	PlacementRight
)

type PopoverProps struct {
	Width     float32
	Placement Placement
	Label     string
	Motion    MotionMode
}

// frostedPopupShader composites a Gaussian-blurred window backdrop with a
// milky frosted tint and slight saturation lift. Where window content exists
// (b.a > 0), output alpha ramps to 1 so sharp unblurred text on translucent
// cards underneath never ghosts through via SrcOver.
var (
	frostedPopupShader = shader.MustCompile(`package main

var Tint vec4
var Saturation float

func Fragment(dst vec4, pos vec2) vec4 {
	b := backdropSample(pos)
	rgb := vec3(0)
	if b.a > 0.001 {
		rgb = clamp(b.rgb/b.a, 0.0, 1.0)
		lum := dot(rgb, vec3(0.2126, 0.7152, 0.0722))
		rgb = clamp(vec3(lum)+(rgb-vec3(lum))*Saturation, 0.0, 1.0)
	}
	mixed := mix(rgb, Tint.rgb, Tint.a)
	cover := smoothstep(0.0, 0.35, b.a)
	outRGB := mix(Tint.rgb, mixed, cover)
	outA := mix(Tint.a, 1.0, cover)
	return vec4(outRGB*outA, outA)
}
`)
	frostedPopupTint       = frostedPopupShader.Uniform("Tint")
	frostedPopupSaturation = frostedPopupShader.Uniform("Saturation")
)

type frostedGlassMaterial struct {
	radius float32
	tint   ui.Color
	values *shader.Values
}

func (m frostedGlassMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if m.radius <= 0 || p.Preferences().ReduceTransparency {
		tint := m.tint
		tint.A = 255
		p.FillRadii(box, radii, tint)
		return
	}
	values := m.values
	if values == nil {
		values = frostedPopupShader.NewValues()
	}
	values.Color(frostedPopupTint, m.tint).Float(frostedPopupSaturation, 1.4)
	frostedPopupShader.Draw(p, box, shader.Options{
		Radius:       radii[0],
		BackdropBlur: m.radius,
		Values:       values,
	})
}

func stylePopupGlass(
	c *ui.Context,
	panel ui.Element,
	radius float32,
	opaqueBg, glassBg color.NRGBA,
	blur float32,
	opaqueShadow, glassShadow theme.Shadow,
) ui.Element {
	panel.Radius(radius)
	if BackdropTranslucent(c) && !c.Preferences().ReduceTransparency {
		values := ui.Local(panel, "uikit.popover.glass-values", func() *shader.Values {
			return frostedPopupShader.NewValues()
		})
		return Shadow(panel.Material(frostedGlassMaterial{radius: blur, tint: Color(glassBg), values: *values}), glassShadow)
	}
	return Shadow(panel.Background(Color(opaqueBg)), opaqueShadow)
}

// Popover leaves opening with its caller and uses the SDK's outside-press,
// Escape, edge avoidance and focus-return lifecycle.
func Popover(c *ui.Context, anchor ui.Element, open *bool, props PopoverProps, body func()) ui.Element {
	t := theme.Current()
	width, height := c.Size()
	return ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
		p := t.C.Popover
		stylePopupGlass(c, panel, p.Radius, p.Bg, p.BgOnGlass, p.Blur, p.Shadow, p.ShadowOnGlass).
			Column().Padding(p.Padding).Label(props.Label).
			MaxWidth(max(0, width-2*t.Space.N12)).MaxHeight(max(0, height-2*t.Space.N12))
		if props.Width > 0 {
			panel.Width(props.Width)
		}
		switch props.Placement {
		case PlacementBottomEnd:
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(t.Space.N4, 0, 0, 0)
		case PlacementTop:
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, t.Space.N4, 0)
		case PlacementLeft:
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorTopEnd).MarginEnd(t.Space.N4)
		case PlacementRight:
			panel.AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).MarginStart(t.Space.N4)
		default:
			panel.AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(t.Space.N4, 0, 0, 0)
		}
		enter := ui.Motion{}
		reduced := MotionReduced(c, props.Motion)
		if !reduced {
			enter.Scale = t.Opacity.PopoverEnterScale
		}
		panel.Transition(ui.ElementTransition{Duration: t.Motion.Duration.Exit, Colors: reduced, Enter: &enter, Exit: &ui.Motion{}})
		panel.Children(body)
	})
}
