package uikit

import (
	"image/color"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

// SiderDevice identifies a fallback when a row has no OS brand.
type SiderDevice uint8

const (
	SiderServer SiderDevice = iota
	SiderSwitch
	SiderRouter
	SiderFirewall
	SiderDatabase
	SiderCloud
	SiderWeb
	SiderSFTP
	SiderFTP
	SiderVNC
)

type siderMark struct {
	glyph, detail *ui.SVG
	brand         color.NRGBA
}

// Both paths share the same 24-unit view box. Only the detail gets the accent.
var siderDevices = [...]siderMark{
	SiderServer: {
		brand:  theme.Hex("55809e"),
		glyph:  strokedIcon(`<rect x="2" y="3" width="20" height="8" rx="2.5"/><rect x="2" y="13" width="20" height="8" rx="2.5"/><path d="M6 7h1m-1 10h1M14 7h4m-4 10h4"/>`, 2),
		detail: strokedIcon(`<path d="M6 7h1m-1 10h1"/>`, 2.7),
	},
	SiderSwitch: {
		brand:  theme.Hex("13877d"),
		glyph:  strokedIcon(`<rect x="1.5" y="10" width="21" height="10" rx="2.5" fill="currentColor" fill-opacity=".22"/><path d="M5.5 14v2m4.3-2v2m4.4-2v2m4.3-2v2M5 5.5h14m-12-2-2 2 2 2m10-4 2 2-2 2"/>`, 2),
		detail: strokedIcon(`<path d="M5 5.5h14m-12-2-2 2 2 2m10-4 2 2-2 2"/>`, 2),
	},
	SiderRouter: {
		brand:  theme.Hex("2b87bc"),
		glyph:  strokedIcon(`<rect x="2" y="13" width="20" height="7" rx="2.5" fill="currentColor" fill-opacity=".25"/><path d="M6 16.5h.2m4 0h.2M5 7q7-6 14 0M8.5 10q3.5-3 7 0"/>`, 2.2),
		detail: strokedIcon(`<path d="M5 7q7-6 14 0M8.5 10q3.5-3 7 0"/>`, 2.3),
	},
	SiderFirewall: {
		brand:  theme.Hex("d16548"),
		glyph:  strokedIcon(`<path d="M12 2 21 6v5q0 7-9 11-9-4-9-11V6Z" fill="currentColor" fill-opacity=".22"/><path d="M3 9h18M4 15h16M12 9v6M8 5v4m8 6v4"/>`, 2),
		detail: strokedIcon(`<path d="M4 9h16M5 15h14M12 9v6M8 5v4m8 6v4"/>`, 1.9),
	},
	SiderDatabase: {
		brand:  theme.Hex("8967bd"),
		glyph:  strokedIcon(`<ellipse cx="12" cy="6" rx="8.5" ry="3.5" fill="currentColor" fill-opacity=".3"/><path d="M3.5 6v12c0 4.7 17 4.7 17 0V6M3.5 12c0 4.7 17 4.7 17 0"/>`, 2.1),
		detail: strokedIcon(`<ellipse cx="12" cy="6" rx="8.5" ry="3.5" fill="currentColor" fill-opacity=".22"/>`, 2.1),
	},
	SiderCloud: {
		brand:  theme.Hex("408ec2"),
		glyph:  strokedIcon(`<path d="M6 19a5 5 0 0 1-.7-10A7 7 0 0 1 19 10a4.6 4.6 0 0 1-1 9Z" fill="currentColor" fill-opacity=".3"/>`, 2.3),
		detail: strokedIcon(`<path d="M5.3 9A7 7 0 0 1 19 10"/>`, 2.3),
	},
	SiderWeb: {
		brand:  theme.Hex("4e79b8"),
		glyph:  strokedIcon(`<circle cx="12" cy="12" r="9.5"/><ellipse cx="12" cy="12" rx="4" ry="9.5"/><path d="M3 12h18"/>`, 2),
		detail: strokedIcon(`<ellipse cx="12" cy="12" rx="4" ry="9.5"/><path d="M4 12h16"/>`, 1.8),
	},
	SiderSFTP: {
		brand:  theme.Hex("269878"),
		glyph:  strokedIcon(`<path d="M10 20H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h5l3 3h8a2 2 0 0 1 2 2" fill="currentColor" fill-opacity=".2"/><rect x="13" y="14" width="9" height="7" rx="1.6"/><path d="M15 14v-2a2.5 2.5 0 0 1 5 0v2"/>`, 2),
		detail: strokedIcon(`<rect x="13" y="14" width="9" height="7" rx="1.6"/><path d="M15 14v-2a2.5 2.5 0 0 1 5 0v2"/>`, 2.2),
	},
	SiderFTP: {
		brand:  theme.Hex("c68423"),
		glyph:  strokedIcon(`<path d="M2 18V6a2 2 0 0 1 2-2h5l3 3h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2Z" fill="currentColor" fill-opacity=".25"/><path d="M2 10h20"/>`, 2),
		detail: strokedIcon(`<path d="M2 10h20v8a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2Z" fill="currentColor" fill-opacity=".24"/>`, 2),
	},
	SiderVNC: {
		brand:  theme.Hex("7666c6"),
		glyph:  strokedIcon(`<rect x="2" y="3.5" width="20" height="14" rx="2.5" fill="currentColor" fill-opacity=".2"/><path d="M8 21h8m-4-3v3M6.5 8l3 2.5-3 2.5m6 0h4"/>`, 2),
		detail: strokedIcon(`<path d="M6.5 8l3 2.5-3 2.5m6 0h4"/>`, 2.2),
	},
}

func siderIcon(platform string, fallback SiderDevice) siderMark {
	key := strings.ToLower(strings.TrimSpace(platform))
	asset, ok := osAssets[key]
	if !ok {
		if int(fallback) >= len(siderDevices) {
			fallback = SiderServer
		}
		return siderDevices[fallback]
	}
	mark := siderMark{glyph: asset.Icon, brand: asset.Brand}
	switch key {
	case "macos":
		mark.brand = theme.Hex("596474")
	case "linux":
		mark.brand = theme.Hex("d39512")
	case "almalinux":
		mark.brand = theme.Hex("38838b")
	}
	return mark
}

func (mark siderMark) colors() (tint, ink, accent color.NRGBA, opacity, edge float32) {
	t := theme.Current()
	tint = theme.Mix(mark.brand, t.Color.Text.Secondary, .16)
	opacity, edge = .087, .07
	if t.IsDark {
		opacity, edge = .145, .065
	}
	bg := theme.Mix(t.Color.Surface.Card, tint, float64(opacity))
	accent = OSLogoInkOn(tint, bg)
	ink = accent
	if mark.detail != nil {
		ink = theme.Mix(t.Color.Text.Secondary, accent, .24)
	}
	return
}

// SiderLogo shares the same geometry across local rows, managed assets and drag previews.
func SiderLogo(c *ui.Context, platform string, fallback SiderDevice) {
	t := theme.Current()
	siderLogoSized(c, platform, fallback, t.Size.OsLogo, t.Size.OsGlyph, tileRadius(t, t.Size.OsLogo))
}

// SiderLogoCompact renders a compact icon tile for floating drag pills.
func SiderLogoCompact(c *ui.Context, platform string, fallback SiderDevice) {
	t := theme.Current()
	siderLogoSized(c, platform, fallback, t.Size.BadgeSmall, t.Size.IconXs, tileRadius(t, t.Size.BadgeSmall))
}

func siderLogoSized(c *ui.Context, platform string, fallback SiderDevice, tile, glyph, radius float32) {
	mark := siderIcon(platform, fallback)
	tint, ink, accent, opacity, edge := mark.colors()
	box := ui.Box(c).Size(tile, tile).Shrink(0).Radius(radius).Center().PassThrough()
	SurfaceBorder(box, Color(tint).Alpha(opacity), theme.Current().Size.Hairline, Color(accent).Alpha(edge)).Children(func() {
		ui.Image(c, mark.glyph).Size(glyph, glyph).TextColor(Color(ink)).PassThrough()
		if mark.detail != nil {
			inset := (tile - glyph) / 2
			ui.Image(c, mark.detail).Size(glyph, glyph).Absolute().Top(inset).Left(inset).TextColor(Color(accent)).PassThrough()
		}
	})
}
