package shell

import (
	"image/color"
	"strings"

	"github.com/egoist/mygo/ui"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

type systemStyle struct {
	name  string
	color color.NRGBA
	icon  *ui.SVG
}

func brandColor(hex uint32) color.NRGBA {
	return color.NRGBA{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex), A: 0xff}
}

// Colors are the logos' official ones; uikit.OSLogoInk adjusts contrast per theme.
var osSystems = [profile.SystemCount]systemStyle{
	profile.SystemUbuntu:        {name: "Ubuntu", color: brandColor(0xE95420), icon: uikit.LogoIcon(ubuntuLogo)},
	profile.SystemDebian:        {name: "Debian", color: brandColor(0xA81D33), icon: uikit.LogoIcon(debianLogo)},
	profile.SystemCentOS:        {name: "CentOS", color: brandColor(0x262577), icon: uikit.LogoIcon(centosLogo)},
	profile.SystemAlpine:        {name: "Alpine", color: brandColor(0x0D597F), icon: uikit.LogoIcon(alpineLogo)},
	profile.SystemFedora:        {name: "Fedora", color: brandColor(0x51A2DA), icon: uikit.LogoIcon(fedoraLogo)},
	profile.SystemLinux:         {name: "Linux", color: brandColor(0xFCC624), icon: uikit.LogoIcon(linuxLogo)},
	profile.SystemArch:          {name: "Arch", color: brandColor(0x1793D1), icon: uikit.LogoIcon(archLogo)},
	profile.SystemMacOS:         {name: "macOS", color: brandColor(0x000000), icon: uikit.LogoIcon(appleLogo)},
	profile.SystemWindows:       {name: "Windows", color: brandColor(0x0078D4), icon: uikit.LogoIcon(windowsLogo)},
	profile.SystemRedHat:        {name: "Red Hat", color: brandColor(0xEE0000), icon: uikit.LogoIcon(redHatLogo)},
	profile.SystemRockyLinux:    {name: "Rocky Linux", color: brandColor(0x10B981), icon: uikit.LogoIcon(rockyLogo)},
	profile.SystemAlmaLinux:     {name: "AlmaLinux", color: brandColor(0x000000), icon: uikit.LogoIcon(almaLogo)},
	profile.SystemOpenSUSE:      {name: "openSUSE", color: brandColor(0x73BA25), icon: uikit.LogoIcon(openSUSELogo)},
	profile.SystemKali:          {name: "Kali", color: brandColor(0x557C94), icon: uikit.LogoIcon(kaliLogo)},
	profile.SystemLinuxMint:     {name: "Linux Mint", color: brandColor(0x86BE43), icon: uikit.LogoIcon(mintLogo)},
	profile.SystemRaspberryPiOS: {name: "Raspberry Pi OS", color: brandColor(0xA22846), icon: uikit.LogoIcon(raspberryPiLogo)},
	profile.SystemDeepin:        {name: "deepin", color: brandColor(0x007CFF), icon: uikit.LogoIcon(deepinLogo)},
	profile.SystemFreeBSD:       {name: "FreeBSD", color: brandColor(0xAB2B28), icon: uikit.LogoIcon(freeBSDLogo)},
}

// RegisterOSLogos explicitly registers all built-in OS brand logos with
// desktop/host once before views render, avoiding package init() side effects.
func RegisterOSLogos() {
	logos := make([]desktophost.OSLogo, 0, len(osSystems))
	for _, system := range osSystems {
		logos = append(logos, desktophost.OSLogo{
			Name:  system.name,
			Icon:  system.icon,
			Brand: system.color,
		})
	}
	desktophost.RegisterOSLogos(logos)
}

func resolveOSIcon(name string) (*ui.SVG, color.NRGBA, bool) {
	for _, system := range osSystems {
		if strings.EqualFold(system.name, name) {
			return system.icon, system.color, true
		}
	}
	return nil, color.NRGBA{}, false
}
