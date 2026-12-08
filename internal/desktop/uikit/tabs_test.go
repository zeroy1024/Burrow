package uikit

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestTabTitleFollowsTheWindowMaterialImmediately(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })

	const scale = 3
	for _, props := range []SessionTabProps{
		{Variant: SessionTabTerminal, Title: "Atlas Terminal", State: ConnDisconnected},
		{Variant: SessionTabFiles, Title: "Atlas Files", State: ConnError, Selected: true},
	} {
		props.ReduceMotion = true
		var material color.NRGBA
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			c.Root().Background(Color(material))
			tab := SessionTab(c, props).Absolute().Top(16).Left(18)
			tab.Children(func() { SessionTabContents(c, tab, props) })
		}, 300, 76)
		tt.SetScale(scale)
		// Use sampled macOS backdrops; revisit light before the transition settles.
		for _, dark := range []bool{false, true, false} {
			theme.Set(theme.ForAppearance(dark))
			material = theme.Hex("#e7e5e6")
			if dark {
				material = theme.Hex("#424142")
			}
			tt.Frame()
			for _, advance := range []time.Duration{0, 80 * time.Millisecond} {
				tt.Advance(advance)
				img := tt.Image()
				bg := color.NRGBA(img.RGBAAt(24*scale, 30*scale))
				_, ratio := strongestButtonInk(img, image.Rect(52*scale, 23*scale, 98*scale, 37*scale), bg)
				if ratio < 4.5 {
					t.Fatalf("%s dark=%t after %s: title contrast %.2f", props.Title, dark, advance, ratio)
				}
			}
		}
	}
}
