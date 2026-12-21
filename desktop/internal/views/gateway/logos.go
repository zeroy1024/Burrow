package gatewayview

import (
	"embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

// Original project marks from the official sites and media kits.
//
//go:embed logos/*.png logos/*.svg
var logoFiles embed.FS

var (
	// https://www.wireguard.com/img/icons/favicon-128.png
	wireGuardLogo = embeddedLogo("wireguard.png")
	// https://easytier.cn/easytier.png
	easyTierLogo = embeddedLogo("easytier.png")
	// https://www.zerotier.com/media-kit/ — ZeroTier Icon Gold and Black
	zeroTierLogo = embeddedLogo("zerotier.svg")
	// https://tailscale.com/press — Tailscale_squircle_{blk,wht}_rgb.svg
	tailscaleLogo     = embeddedLogo("tailscale.svg")
	tailscaleDarkLogo = embeddedLogo("tailscale-dark.svg")
)

func embeddedLogo(name string) func() ui.ImageSource {
	return sync.OnceValue(func() ui.ImageSource {
		data, err := logoFiles.ReadFile("logos/" + name)
		if err != nil {
			panic(err)
		}
		logo, err := ui.DecodeImage(data)
		if err != nil {
			panic(err)
		}
		return logo
	})
}
