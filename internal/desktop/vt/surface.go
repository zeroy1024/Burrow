package vt

import (
	"image/color"
	"sync"

	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

// DefaultSurfaceCacheLimit bounds cached chrome palettes while allowing a
// workspace to mix several terminal color schemes without rebuilding.
const DefaultSurfaceCacheLimit = 8

// SurfaceCache caches terminal chrome themes derived from rendered terminal
// backgrounds, independently of the app appearance. A zero SurfaceCache is
// ready to use and safe for concurrent access.
type SurfaceCache struct {
	mu         sync.RWMutex
	light      *theme.Theme
	dark       *theme.Theme
	cache      map[color.NRGBA]*theme.Theme
	maxEntries int
}

// NewSurfaceCache returns a SurfaceCache initialized with the default light
// and dark base themes and DefaultSurfaceCacheLimit capacity.
func NewSurfaceCache() *SurfaceCache {
	return NewSurfaceCacheWithLimit(DefaultSurfaceCacheLimit)
}

// NewSurfaceCacheWithLimit returns a SurfaceCache bounded to maxEntries
// background entries before eviction. Non-positive limits use DefaultSurfaceCacheLimit.
func NewSurfaceCacheWithLimit(maxEntries int) *SurfaceCache {
	if maxEntries <= 0 {
		maxEntries = DefaultSurfaceCacheLimit
	}
	return &SurfaceCache{
		light:      theme.Light(),
		dark:       theme.Dark(),
		cache:      make(map[color.NRGBA]*theme.Theme),
		maxEntries: maxEntries,
	}
}

func (c *SurfaceCache) ensureLocked() {
	if c.light == nil {
		c.light = theme.Light()
	}
	if c.dark == nil {
		c.dark = theme.Dark()
	}
	if c.cache == nil {
		c.cache = make(map[color.NRGBA]*theme.Theme)
	}
	if c.maxEntries <= 0 {
		c.maxEntries = DefaultSurfaceCacheLimit
	}
}

// SetSchemes updates the light and dark base themes used to derive terminal
// chrome palettes and clears previously cached surfaces.
func (c *SurfaceCache) SetSchemes(light, dark *theme.Theme) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if light == nil {
		light = theme.Light()
	}
	if dark == nil {
		dark = theme.Dark()
	}
	c.light, c.dark = light, dark
	clear(c.cache)
}

// Schemes returns the current light and dark base themes.
func (c *SurfaceCache) Schemes() (light, dark *theme.Theme) {
	c.mu.RLock()
	light, dark = c.light, c.dark
	c.mu.RUnlock()
	if light == nil || dark == nil {
		c.mu.Lock()
		c.ensureLocked()
		light, dark = c.light, c.dark
		c.mu.Unlock()
	}
	return light, dark
}

// BaseSurface returns the base light or dark theme configured on the cache.
func (c *SurfaceCache) BaseSurface(dark bool) *theme.Theme {
	lightTheme, darkTheme := c.Schemes()
	if dark {
		return darkTheme
	}
	return lightTheme
}

// Surface resolves and caches the terminal chrome theme adapted to background.
func (c *SurfaceCache) Surface(background color.NRGBA) *theme.Theme {
	c.mu.RLock()
	if surface := c.cache[background]; surface != nil {
		c.mu.RUnlock()
		return surface
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureLocked()
	if surface := c.cache[background]; surface != nil {
		return surface
	}
	// A remote application can change the background repeatedly. Bound cached
	// palettes while letting a workspace mix several schemes without rebuilding.
	if len(c.cache) >= c.maxEntries {
		clear(c.cache)
	}
	surface := uikit.TerminalChrome(background, c.light, c.dark)
	c.cache[background] = surface
	return surface
}

// Len returns the number of cached background entries.
func (c *SurfaceCache) Len() int {
	c.mu.RLock()
	n := len(c.cache)
	c.mu.RUnlock()
	return n
}
