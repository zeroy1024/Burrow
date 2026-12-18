package uikit

import (
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"testing"
)

func TestSiderIconContrast(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	for _, dark := range []bool{false, true} {
		th := theme.ForAppearance(dark)
		theme.Set(th)
		for id, mark := range siderDevices {
			if mark.glyph == nil || mark.detail == nil {
				t.Fatalf("missing icon layer for %d", id)
			}
			tint, ink, accent, opacity, _ := mark.colors()
			bg := theme.Mix(th.Color.Surface.Card, tint, float64(opacity))
			if theme.Contrast(ink, bg) < 3 || theme.Contrast(accent, bg) < 3 {
				t.Errorf("insufficient contrast for device %d (dark=%t)", id, dark)
			}
		}
	}
}
