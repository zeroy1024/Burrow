package host

import (
	"image/color"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

// OSLogo describes an operating system's vector icon and official brand color
// for explicit registration with uikit.
type OSLogo struct {
	Name  string
	Icon  *ui.SVG
	Brand color.NRGBA
}

var osLogosOnce sync.Once

// RegisterOSLogos installs the supplied OS logos into uikit once before views
// are built, replacing package-level init() side effects.
func RegisterOSLogos(logos []OSLogo) {
	if len(logos) == 0 {
		return
	}
	osLogosOnce.Do(func() {
		for _, logo := range logos {
			uikit.RegisterOS(logo.Name, uikit.OSAsset{Icon: logo.Icon, Brand: logo.Brand})
		}
	})
}
