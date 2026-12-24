package uikit

import (
	"fmt"
	"image/color"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type OSAsset struct {
	Icon  *ui.SVG
	Brand color.NRGBA
}

var (
	osAssets    = map[string]OSAsset{}
	domainLinux = BrandIcon(`<ellipse cx="12" cy="14" rx="6" ry="8" fill="currentColor"/><ellipse cx="12" cy="15" rx="4" ry="5.5" fill="white" stroke="none"/><circle cx="12" cy="6" r="3.5" fill="currentColor"/><path d="m10 7 2 2 2-2M8 19l-3 2h5m6-2 3 2h-5"/>`)
)

// RegisterOS installs application resources before the first view is built.
func RegisterOS(name string, asset OSAsset) { osAssets[strings.ToLower(name)] = asset }

func OsLogo(c *ui.Context, name string, size Size) {
	t := theme.Current()
	asset, ok := osAssets[strings.ToLower(name)]
	if !ok {
		asset, ok = osAssets["linux"]
	}
	if !ok {
		asset = OSAsset{Icon: domainLinux, Brand: t.Color.Text.Primary}
	}
	tile := domainSize(size, t.Size.OsLogo)
	glyph := tile * t.Size.OsGlyph / t.Size.OsLogo
	box := ui.Box(c).Size(tile, tile).Shrink(0).Radius(t.Radius.Control).Center().PassThrough()
	SurfaceFill(box, Color(t.OSLogoBg(asset.Brand))).Children(func() {
		ui.Image(c, asset.Icon).Size(glyph, glyph).TextColor(Color(OSLogoInk(asset.Brand))).PassThrough()
	})
}

// OSLogoInk is the glyph color for a brand on its tinted tile. Official colors
// stay unless they lack contrast there, as black Apple on a dark card or yellow
// Tux on a light one; the glyph then moves toward black or white. Thin logos
// read darker on dark surfaces, so dark mode asks for more.
func OSLogoInk(brand color.NRGBA) color.NRGBA {
	return OSLogoInkOn(brand, theme.Current().OSLogoBg(brand))
}

// OSLogoInkOn keeps an unboxed logo legible on its surrounding surface.
func OSLogoInkOn(brand, background color.NRGBA) color.NRGBA {
	t := theme.Current()
	minimum, target := 3.0, color.NRGBA{A: 0xff}
	if t.IsDark {
		minimum, target = 4.5, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	}
	ink := brand
	for step := 0; step < 24 && theme.Contrast(ink, background) < minimum; step++ {
		ink = theme.Mix(ink, target, 0.08)
	}
	return ink
}

type Protocol uint8

const (
	ProtocolSFTP Protocol = iota
	ProtocolFTP
	ProtocolSSH
	ProtocolVNC
)

func ProtocolIcon(c *ui.Context, protocol Protocol, size Size) {
	p := theme.Current()
	background, foreground, icon := p.Color.Protocol.SftpBg, p.Color.Protocol.SftpGlyph, IconSVG(IconFolderLock)
	if protocol == ProtocolFTP {
		background, foreground, icon = p.Color.Protocol.FtpBg, p.Color.Protocol.FtpGlyph, IconSVG(IconFolder)
	}
	if protocol == ProtocolVNC {
		background, foreground, icon = p.OSLogoBg(p.Color.Accent.Default), OSLogoInk(p.Color.Accent.Default), IconSVG(IconLaptop)
	}
	if protocol == ProtocolSSH {
		background = theme.Current().Color.Surface.Control
		foreground = theme.Current().Color.Icon.Default
		icon = IconSVG(IconTerminal)
	}
	iconTile(c, icon, size, background, foreground)
}

func iconTile(c *ui.Context, icon *ui.SVG, size Size, background, foreground color.NRGBA) {
	p := theme.Current()
	tile := domainSize(size, p.Size.OsLogo)
	glyph := tile * p.Size.OsGlyph / p.Size.OsLogo
	radius := p.Radius.Control
	if size == SizeSm {
		radius = theme.InsetRadius(radius, p.Space.XS)
	}
	box := ui.Box(c).Size(tile, tile).Shrink(0).Radius(radius).Center().PassThrough()
	SurfaceFill(box, Color(background)).Children(func() { ui.Icon(c, icon).Size(glyph, glyph).TextColor(Color(foreground)).PassThrough() })
}

type FileKind uint8

const (
	FileRegular FileKind = iota
	FileDirectory
	FileCode
	FileImage
	FileArchive
	FileKey
	FileLink
)

type FileIconProps struct{ Selected, Focused bool }

func FileIcon(c *ui.Context, kind FileKind, name string, options ...FileIconProps) ui.Element {
	icon, ink := fileIconAppearance(kind, name, options...)
	return ui.Icon(c, icon).Size(theme.Current().Size.Icon, theme.Current().Size.Icon).TextColor(ink).Shrink(0).PassThrough()
}

// PaintFileIcon shares the actual file icon and selection colours with FileIcon
// for decorative drawings that must not create another input or reader target.
func PaintFileIcon(p *ui.Painter, rect ui.Rect, kind FileKind, name string, options ...FileIconProps) {
	icon, ink := fileIconAppearance(kind, name, options...)
	p.Icon(icon, rect, ink)
}

func fileIconAppearance(kind FileKind, name string, options ...FileIconProps) (*ui.SVG, ui.Color) {
	t := theme.Current()
	if kind == FileRegular {
		kind = fileKind(name)
	}
	icon, ink := IconSVG(IconDocument), t.Color.Icon.Subtle
	switch kind {
	case FileDirectory:
		icon, ink = IconSVG(IconFolder), t.Color.Icon.Folder
	case FileCode:
		icon = IconSVG(IconCode)
	case FileImage:
		icon = IconSVG(IconImage)
	case FileArchive:
		icon = IconSVG(IconArchive)
	case FileKey:
		icon = IconSVG(IconKey)
	case FileLink:
		icon = IconSVG(IconLink)
	}
	if len(options) > 0 && options[0].Selected {
		ink = t.Color.Text.Primary
		if options[0].Focused {
			ink = t.Color.Text.SelectedAccent
		}
	}
	return icon, Color(ink)
}

func fileKind(name string) FileKind {
	name = strings.ToLower(name)
	for _, extension := range []string{".tar.gz", ".tar.bz2", ".tgz", ".zip", ".gz", ".bz2", ".xz", ".7z", ".rar", ".tar"} {
		if strings.HasSuffix(name, extension) {
			return FileArchive
		}
	}
	for _, extension := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".avif", ".ico"} {
		if strings.HasSuffix(name, extension) {
			return FileImage
		}
	}
	for _, extension := range []string{".go", ".js", ".jsx", ".ts", ".tsx", ".css", ".html", ".json", ".yaml", ".yml", ".sh", ".py", ".rs", ".toml", ".xml"} {
		if strings.HasSuffix(name, extension) {
			return FileCode
		}
	}
	if strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".pub") || strings.HasSuffix(name, ".key") || strings.HasPrefix(name, "id_") {
		return FileKey
	}
	return FileRegular
}

func domainSize(size Size, standard float32) float32 {
	t := theme.Current()
	switch size {
	case SizeXs:
		return t.Size.Icon
	case SizeSm:
		return t.Size.ControlSm
	case SizeLg:
		return standard + t.Space.XS
	}
	return standard
}

type HostLabelProfile uint8

const (
	HostLabelDefault HostLabelProfile = iota
	HostLabelCatalog
	HostLabelCompactCatalog
)

type HostLabelProps struct {
	Stacked, Dim bool
	Profile      HostLabelProfile
}

func HostLabel(c *ui.Context, name, userHost string, props HostLabelProps) ui.Element {
	t := theme.Current()
	root := ui.Row(c).Gap(t.Space.SM).MinWidth(0).PassThrough()
	if props.Stacked {
		root.Column().Gap(0)
	}
	nameFont := ui.Font{Family: t.Font.Family.Ui, Size: t.Font.Size.Body, Weight: t.Font.Weight.Medium}
	metaFont := ui.Font{Family: t.Font.Family.Mono, Size: t.Font.Size.Footnote}
	nameLine, metaLine := float32(0), float32(0)
	metaInk := Color(t.Color.Text.Secondary)
	if props.Profile == HostLabelCatalog || props.Profile == HostLabelCompactCatalog {
		nameFont.Size, nameFont.Weight, nameLine = t.Font.Size.BodyLg, t.Font.Weight.Medium, t.Font.LineHeight.Name
		metaFont.Family, metaFont.Size, metaLine = t.Font.Family.Mono, t.Font.Size.Footnote, t.Font.LineHeight.Sub
		if props.Profile == HostLabelCompactCatalog {
			metaFont.Size, metaFont.Weight = t.Font.Size.Caption, t.Font.Weight.Regular
		}
		metaInk = Color(t.Color.Text.Secondary)
	}
	return root.Children(func() {
		ink := t.Color.Text.Primary
		if props.Dim {
			ink = t.Color.Text.Secondary
		}
		nameLabel := MiddleLabel(c, name, MiddleLabelProps{Font: nameFont, Color: Color(ink), LineHeight: nameLine})
		metaLabel := MiddleLabel(c, userHost, MiddleLabelProps{Font: metaFont, Color: metaInk, LineHeight: metaLine})
		if props.Stacked {
			nameLabel.FillWidth()
			metaLabel.FillWidth()
		} else {
			nameLabel.Basis(cachedTextWidth(nameLabel, name, nameFont)).Shrink(1)
			metaLabel.Grow(1)
		}
	})
}

type MiddleLabelProps struct {
	Font       ui.Font
	Color      ui.Color
	LineHeight float32
	Path       bool
	Prefix     string
}

func cachedTextWidth(e ui.Element, text string, font ui.Font) float32 {
	type textWidthCache struct {
		valid bool
		text  string
		font  ui.Font
		width float32
	}
	cache := ui.Local(e, "uikit.text.width", func() textWidthCache { return textWidthCache{} })
	if !cache.valid || cache.text != text || cache.font != font {
		measured, _ := ui.ShapeText(text, font, 0).Size()
		cache.valid, cache.text, cache.font = true, text, font
		cache.width = float32(math.Ceil(float64(measured)))
	}
	return cache.width
}

func middleLabel(c *ui.Context, text string, font ui.Font, ink ui.Color, lineHeight float32, path bool) ui.Element {
	return MiddleLabel(c, text, MiddleLabelProps{Font: font, Color: ink, LineHeight: lineHeight, Path: path})
}

// middleRowLabel sizes its flex basis to the full text so horizontal rows
// allocate full space when available instead of ratcheting to truncated text.
func middleRowLabel(c *ui.Context, text string, font ui.Font, ink ui.Color, lineHeight float32, path bool) ui.Element {
	e := middleLabel(c, text, font, ink, lineHeight, path)
	return e.Basis(cachedTextWidth(e, text, font)).Shrink(1)
}

// MiddleLabel measures the available width while retaining the complete label
// for assistive technology. Prefix is preserved before shortening the content.
func MiddleLabel(c *ui.Context, text string, props MiddleLabelProps) ui.Element {
	box := ui.Box(c).MinWidth(0).PassThrough().Role(ui.RoleText).Label(props.Prefix + text)
	width := box.LayoutBounds().W
	type middleLabelCache struct {
		valid  bool
		text   string
		prefix string
		font   ui.Font
		path   bool
		width  float32
		shown  string
	}
	cache := ui.Local(box, "uikit.middle.label", func() middleLabelCache { return middleLabelCache{} })
	if !cache.valid || cache.text != text || cache.prefix != props.Prefix || cache.font != props.Font || cache.path != props.Path || cache.width != width {
		shown := text
		if width > 0 {
			available := width
			if props.Prefix != "" {
				prefixWidth, _ := ui.ShapeText(props.Prefix, props.Font, 0).Size()
				available = max(0, width-prefixWidth)
			}
			if props.Path {
				shown = MiddlePath(text, available, props.Font)
			} else {
				shown = MiddleText(text, available, props.Font)
			}
		}
		cache.valid, cache.text, cache.prefix, cache.font, cache.path, cache.width, cache.shown = true, text, props.Prefix, props.Font, props.Path, width, shown
	}
	shown := cache.shown
	box.Children(func() {
		text := ui.Text(c, props.Prefix+shown).Font(props.Font.Family).FontSize(props.Font.Size).FontWeight(props.Font.Weight).
			TextColor(props.Color).SingleLine().MinWidth(0).PassThrough()
		if props.LineHeight > 0 {
			text.FixedLineHeight(props.LineHeight)
			box.Height(props.LineHeight)
		}
	})
	box.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		if r.W != width {
			c.Invalidate()
		}
	})
	return box
}

// MiddlePath spends the available room on the basename before its directory.
func MiddlePath(text string, width float32, font ui.Font) string {
	if measured, _ := ui.ShapeText(text, font, 0).Size(); measured <= width {
		return text
	}
	separator := strings.LastIndexAny(text, "/\\")
	if separator < 0 {
		return MiddleText(text, width, font)
	}
	name := text[separator+1:]
	suffix := text[separator:]
	nameWidth, _ := ui.ShapeText(name, font, 0).Size()
	suffixWidth, _ := ui.ShapeText(suffix, font, 0).Size()
	if nameWidth >= width {
		return MiddleText(name, width, font)
	}
	markerWidth, _ := ui.ShapeText("…", font, 0).Size()
	if suffixWidth+markerWidth > width {
		return name
	}
	return MiddleText(text[:separator], width-suffixWidth, font) + suffix
}

func ConnectionDot(c *ui.Context, state ConnState, size float32) {
	t := theme.Current()
	ink, halo := Color(t.Color.Status.Offline), Color(t.Color.Status.Offline)
	if state == ConnConnected {
		ink, halo = Color(t.Color.Success.Default), Color(t.Color.Success.Halo)
	}
	if state == ConnConnecting {
		ink, halo = Color(t.Color.Warning.Default), Color(t.Color.Warning.Halo)
	}
	ui.Box(c).Size(size+2*t.Size.DotHalo, size+2*t.Size.DotHalo).Center().PassThrough().Children(func() {
		dot := ui.Box(c).Size(size, size).Radius(t.Radius.Pill).Background(ink).PassThrough()
		if state != ConnDisconnected {
			dot.Border(t.Size.DotHalo, halo).Size(size+2*t.Size.DotHalo, size+2*t.Size.DotHalo).
				Background(ui.Transparent).Children(func() {
				ui.Box(c).Fill().Radius(t.Radius.Pill).Background(ink).PassThrough()
			})
		}
	})
}

func ConnectionBadge(c *ui.Context, state ConnState, surface *theme.Theme) ui.Element {
	status := [...]Status{
		ConnDisconnected: StatusDisconnected, ConnConnecting: StatusConnecting,
		ConnConnected: StatusConnected, ConnError: StatusError,
	}[state]
	return StatusPill(c, status, StatusPillProps{Surface: surface})
}

func ProtocolBadge(c *ui.Context, protocol string) ui.Element {
	return Badge(c, protocol+locales.T("messageConnectedDemo"), BadgeProps{Tone: ToneSuccess, Dot: true})
}

type LatencyProps struct {
	Surface *theme.Theme
	// Label makes this a pane-footer reading: an icon before the value, named
	// by Label for assistive technology. Empty shows the value alone.
	Label string
}

func Latency(c *ui.Context, ms int, props LatencyProps) ui.Element {
	t := theme.Current()
	surface := props.Surface
	if surface == nil {
		surface = t
	}

	value := "—"
	ink := surface.Color.Text.Secondary
	if ms >= 0 {
		value = fmt.Sprintf("%d ms", ms)
		if float32(ms) >= surface.Size.LatencyBad {
			ink = surface.Color.Danger.Text
		} else if float32(ms) >= surface.Size.LatencyWarn {
			ink = surface.Color.Warning.Text
		}
	}
	if props.Label != "" {
		return paneReading(c, IconZap, value, props.Label, Color(ink), surface)
	}
	return ui.Text(c, value).FontSize(surface.Font.Size.Footnote).SingleLine().TextColor(Color(ink)).FontFeatures("tnum")
}

// PaneMetric is a pane-footer reading whose icon stands in for a caption;
// label names it for assistive technology.
func PaneMetric(c *ui.Context, icon IconName, value, label string, surface *theme.Theme) ui.Element {
	if surface == nil {
		surface = theme.Current()
	}
	return paneReading(c, icon, value, label, Color(surface.Color.Text.Secondary), surface)
}

func paneReading(c *ui.Context, icon IconName, value, label string, ink ui.Color, surface *theme.Theme) ui.Element {
	size := surface.Size.IconXs
	return ui.Row(c).Shrink(0).Gap(surface.Space.XS).AlignItems(ui.Center).Label(label + " " + value).Children(func() {
		ui.Icon(c, IconSVG(icon)).Size(size, size).TextColor(ink)
		ui.Text(c, value).FontSize(surface.Font.Size.Footnote).SingleLine().TextColor(ink).FontFeatures("tnum")
	})
}
