package assets

import (
	"bytes"
	"image/png"
	"testing"
)

func TestTrayTemplatePNGIs72x72Monochrome(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(TrayTemplatePNG))
	if err != nil {
		t.Fatalf("decode tray-template.png: %v", err)
	}
	bounds := img.Bounds()
	if bounds.Dx() != 72 || bounds.Dy() != 72 {
		t.Fatalf("tray-template.png size = %dx%d, want 72x72", bounds.Dx(), bounds.Dy())
	}
	hasOpaque := false
	hasTransparent := false
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			if a == 0 {
				hasTransparent = true
				continue
			}
			hasOpaque = true
			if r != 0 || g != 0 || b != 0 {
				t.Fatalf("tray-template.png pixel (%d,%d) has non-black color (%d,%d,%d,a=%d); macOS template must be monochrome black+alpha", x, y, r, g, b, a)
			}
		}
	}
	if !hasOpaque || !hasTransparent {
		t.Fatalf("tray-template.png must contain both opaque mark pixels and transparent background (opaque=%t transparent=%t)", hasOpaque, hasTransparent)
	}
}
