package theme

import (
	"image/color"
	"math"
)

var black = color.NRGBA{A: 255}
var white = color.NRGBA{R: 255, G: 255, B: 255, A: 255}

// Composite blends foreground over an opaque background in sRGB.
func Composite(foreground, background color.NRGBA) color.NRGBA {
	if foreground.A == 255 {
		return foreground
	}
	alpha := float64(foreground.A) / 255
	foreground.A = 255
	return Mix(background, foreground, alpha)
}

// Contrast returns the WCAG contrast ratio against an opaque background.
func Contrast(foreground, background color.NRGBA) float64 {
	x, y := luminance(Composite(foreground, background)), luminance(background)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// EnsureContrast keeps a readable foreground or moves it toward the most
// contrasting neutral until it meets minimum. It returns that neutral when
// the requested ratio cannot be reached on this background.
func EnsureContrast(foreground, background color.NRGBA, minimum float64) color.NRGBA {
	if Contrast(foreground, background) >= minimum {
		return foreground
	}
	target := contrastingNeutral(background)
	low, high := 0.0, 1.0
	for range 8 {
		mid := (low + high) / 2
		if Contrast(Mix(foreground, target, mid), background) >= minimum {
			high = mid
		} else {
			low = mid
		}
	}
	return Mix(foreground, target, high)
}

func contrastingNeutral(background color.NRGBA) color.NRGBA {
	if Contrast(black, background) > Contrast(white, background) {
		return black
	}
	return white
}

func luminance(c color.NRGBA) float64 {
	channel := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	return .2126*channel(c.R) + .7152*channel(c.G) + .0722*channel(c.B)
}
