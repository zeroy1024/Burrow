package vt

import (
	"image/color"
	"sync"
	"testing"

	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestSurfaceCacheCachesAndInvalidatesOnSetSchemes(t *testing.T) {
	cache := NewSurfaceCache()
	lightBg := color.NRGBA{R: 245, G: 245, B: 245, A: 255}
	darkBg := color.NRGBA{R: 18, G: 20, B: 24, A: 255}

	firstLight := cache.Surface(lightBg)
	if firstLight.IsDark {
		t.Fatal("light terminal background resolved to a dark chrome theme")
	}
	if again := cache.Surface(lightBg); again != firstLight {
		t.Fatal("expected cached light chrome pointer on second lookup")
	}
	firstDark := cache.Surface(darkBg)
	if !firstDark.IsDark {
		t.Fatal("dark terminal background resolved to a light chrome theme")
	}
	if cache.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", cache.Len())
	}

	accent := theme.Hex("#8e5cf7")
	customLight := theme.WithAccent(theme.Light(), accent)
	customDark := theme.WithAccent(theme.Dark(), accent)
	cache.SetSchemes(customLight, customDark)
	if cache.Len() != 0 {
		t.Fatalf("SetSchemes did not clear cached surfaces: Len() = %d", cache.Len())
	}
	gotLight, gotDark := cache.Schemes()
	if gotLight != customLight || gotDark != customDark {
		t.Fatal("Schemes() did not return updated base themes")
	}
	if cache.BaseSurface(false) != customLight || cache.BaseSurface(true) != customDark {
		t.Fatal("BaseSurface() did not return expected scheme for appearance")
	}

	updatedLight := cache.Surface(lightBg)
	if updatedLight == firstLight || updatedLight.Color.Accent.Default != accent {
		t.Fatalf("updated surface did not pick up new accent: got %v, want %v", updatedLight.Color.Accent.Default, accent)
	}
}

func TestSurfaceCacheEvictsAtLimitAndSupportsZeroValue(t *testing.T) {
	cache := NewSurfaceCacheWithLimit(2)
	bg1 := color.NRGBA{R: 10, G: 10, B: 10, A: 255}
	bg2 := color.NRGBA{R: 20, G: 20, B: 20, A: 255}
	bg3 := color.NRGBA{R: 30, G: 30, B: 30, A: 255}

	cache.Surface(bg1)
	cache.Surface(bg2)
	if cache.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", cache.Len())
	}
	cache.Surface(bg3)
	if cache.Len() != 1 {
		t.Fatalf("cache did not evict when exceeding limit: Len() = %d", cache.Len())
	}

	var zero SurfaceCache
	surface := zero.Surface(bg1)
	if surface == nil || !surface.IsDark {
		t.Fatalf("zero-value SurfaceCache failed to resolve dark background: %+v", surface)
	}
	zero.SetSchemes(nil, nil)
	light, dark := zero.Schemes()
	if light == nil || dark == nil {
		t.Fatal("SetSchemes(nil, nil) did not fall back to default light/dark themes")
	}
}

func TestSurfaceCacheConcurrentAccess(t *testing.T) {
	cache := NewSurfaceCache()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 32 {
				bg := color.NRGBA{R: uint8((id*17 + i) % 255), G: uint8(i * 5), B: 40, A: 255}
				if got := cache.Surface(bg); got == nil {
					t.Errorf("Surface returned nil")
				}
				if i%11 == 0 {
					cache.SetSchemes(theme.Light(), theme.Dark())
				}
			}
		}(g)
	}
	wg.Wait()
}
