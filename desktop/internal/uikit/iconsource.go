package uikit

import (
	"embed"
	"encoding/xml"
	"fmt"
	"image/color"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

type IconName string

// IconName values match their Lucide SVG filenames (except IconMCP which is inline).
const (
	IconClose        IconName = "x"
	IconSearch       IconName = "search"
	IconEye          IconName = "eye"
	IconEyeOff       IconName = "eye-off"
	IconChevronDown  IconName = "chevron-down"
	IconCheck        IconName = "check"
	IconCheckCircle  IconName = "circle-check"
	IconAlertCircle  IconName = "circle-alert"
	IconPlus         IconName = "plus"
	IconMore         IconName = "ellipsis"
	IconSidebar      IconName = "panel-left"
	IconTerminal     IconName = "square-terminal"
	IconFiles        IconName = "folder-sync"
	IconSettings     IconName = "settings"
	IconInfo         IconName = "info"
	IconServer       IconName = "server"
	IconActivity     IconName = "activity"
	IconGrid         IconName = "layout-grid"
	IconExpand       IconName = "maximize-2"
	IconBell         IconName = "bell"
	IconLock         IconName = "lock"
	IconCode         IconName = "code-xml"
	IconArrowLeft    IconName = "chevron-left"
	IconArrowRight   IconName = "chevron-right"
	IconFolder       IconName = "folder"
	IconFolderLock   IconName = "folder-lock"
	IconDocument     IconName = "file-text"
	IconUpload       IconName = "upload"
	IconDownload     IconName = "download"
	IconTrash        IconName = "trash"
	IconPause        IconName = "pause"
	IconPlay         IconName = "play"
	IconRetry        IconName = "rotate-ccw"
	IconCopy         IconName = "copy"
	IconEdit         IconName = "pencil"
	IconImage        IconName = "image"
	IconArchive      IconName = "archive"
	IconKey          IconName = "key-round"
	IconMCP          IconName = "mcp"
	IconShield       IconName = "shield"
	IconBan          IconName = "ban"
	IconSplit        IconName = "columns-2"
	IconRestore      IconName = "minimize-2"
	IconPalette      IconName = "palette"
	IconTextCursor   IconName = "text-cursor"
	IconLaptop       IconName = "laptop"
	IconFolderPlus   IconName = "folder-plus"
	IconRefresh      IconName = "refresh-cw"
	IconSidebarClose IconName = "panel-left-close"
	IconLink         IconName = "link"
	IconHelp         IconName = "circle-question-mark"
	IconRoute        IconName = "route"
	IconGlobe        IconName = "globe"
	IconPower        IconName = "power"
	IconCPU          IconName = "cpu"
	IconMemory       IconName = "memory-stick"
	IconArrowDown    IconName = "arrow-down"
	IconArrowUp      IconName = "arrow-up"
	IconZap          IconName = "zap"
	IconBot          IconName = "bot"
)

// LucideVersion pins the upstream Lucide release (commit 4b203ec9b6002fd74fd5dadc8612220e64289305).
const LucideVersion = "1.67.0"

//go:embed icons/lucide/*.svg
var lucideIcons embed.FS

//go:embed icons/lucide/LICENSE
var LucideLicense string

var namedIcons sync.Map

func IconSVG(name IconName) *ui.SVG {
	stroke := theme.Current().Size.IconStroke
	key := struct {
		Name   IconName
		Stroke float32
	}{name, stroke}
	if icon, ok := namedIcons.Load(key); ok {
		return icon.(*ui.SVG)
	}
	var shapes string
	if name == IconMCP {
		shapes = `<path d="M7.5 4.5 4.5 7.5a3.5 3.5 0 0 0 5 5l6-6a3.5 3.5 0 0 1 5 5l-3 3"/><path d="m16.5 19.5 3-3a3.5 3.5 0 0 0-5-5l-6 6a3.5 3.5 0 0 1-5-5l3-3"/>`
	} else {
		data, err := lucideIcons.ReadFile("icons/lucide/" + string(name) + ".svg")
		if err != nil {
			panic(err)
		}
		var doc struct {
			Shapes string `xml:",innerxml"`
		}
		if err := xml.Unmarshal(data, &doc); err != nil {
			panic(err)
		}
		shapes = doc.Shapes
	}
	icon, _ := namedIcons.LoadOrStore(key, strokedIcon(shapes, stroke))
	return icon.(*ui.SVG)
}

func BrandIcon(shapes string) *ui.SVG { return strokedIcon(shapes, 1.6) }

func LogoIcon(path string) *ui.SVG {
	return ui.MustParseSVG(fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="%s"/></svg>`, path))
}

func strokedIcon(shapes string, stroke float32) *ui.SVG {
	return ui.MustParseSVG(fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"
fill="none" stroke="currentColor" stroke-width="%g" stroke-linecap="round" stroke-linejoin="round">%s</svg>`,
		stroke, shapes))
}

type IconButtonProps struct {
	Label, Shortcut string
	Key             any
	Size            Size
	Variant         IconVariant
	ControlInset    float32 // Distance from the edge of an enclosing control, if any.
	On              *bool
	IconOn          *ui.SVG
	Disabled        bool
	Surface         *theme.Theme
	IconTransition  *ui.ContentTransition
}

type IconVariant uint8

const (
	IconPlain IconVariant = iota
	IconFilled
	IconOnWindow
	IconOnGroup
	IconOnPopup
	iconSearchClear
)

type IconProps struct {
	Size Size
	Tone Tone
}

type IconSource interface{ IconName | *ui.SVG }

func resolveIcon[T IconSource](source T) *ui.SVG {
	switch icon := any(source).(type) {
	case IconName:
		return IconSVG(icon)
	case *ui.SVG:
		return icon
	}
	panic("uikit: unsupported icon source")
}

func iconPx(t *theme.Theme, size Size) float32 {
	switch size {
	case SizeXs:
		return t.Size.IconXs
	case SizeSm:
		return t.Size.IconSm
	default:
		return t.Size.Icon
	}
}

func Icon[T IconSource](c *ui.Context, source T, props IconProps) ui.Element {
	t := theme.Current()
	size := iconPx(t, props.Size)
	ink := Color(t.Color.Icon.Default)
	if props.Tone != ToneNeutral {
		ink = ToneColor(props.Tone)
	}
	return ui.Icon(c, resolveIcon(source)).Size(size, size).TextColor(ink)
}

func IconButton[T IconSource](c *ui.Context, icon T, props IconButtonProps) ui.Element {
	t := theme.Current()
	if props.Surface != nil {
		t = props.Surface
	}
	if props.Key != nil {
		c = c.Key(props.Key)
	}
	var button ui.Element
	if props.On != nil {
		button = ui.ToggleBase(c, props.On)
	} else {
		button = ui.ButtonBase(c)
	}
	button.Label(props.Label).Disabled(props.Disabled)
	on := props.On != nil && *props.On
	ink := styleIconButton(c, button, t, props, on)
	size, glyph := t.Size.ControlMd, t.Size.Icon
	switch props.Size {
	case SizeSm:
		size, glyph = t.Size.ControlSm, t.Size.IconSm
	case SizeXs:
		size, glyph = t.Size.ControlXs, t.Size.IconXs
	}
	button.Size(size, size)
	Tip(c, button, props.Label, props.Shortcut)
	button.Children(func() {
		image := resolveIcon(icon)
		if props.On != nil && *props.On && props.IconOn != nil {
			image = props.IconOn
		}
		fade := Tween(t.Motion.Duration.Focus)
		if props.IconTransition != nil {
			button.TextColor(button.AnimateColor("icon", ink, fade))
			ui.Icon(c, image).Size(glyph, glyph).PassThrough().ContentTransition(*props.IconTransition)
			return
		}
		color := localPaintColor(c, button, "icon", ink, fade)
		ui.Box(c).Size(glyph, glyph).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
			p.Icon(image, r, color.frame(p))
		})
	})
	return StyleDisabled(button, props.Disabled)
}

type IconTileProps struct {
	Size       Size
	Background color.NRGBA
}

// tileRadius maps an icon tile's side length to a consistent corner radius
// across IconTile, OsLogo, ProtocolIcon, and SiderLogo.
func tileRadius(t *theme.Theme, tile float32) float32 {
	switch {
	case tile <= t.Size.BadgeSmall:
		return t.Radius.Chip
	case tile <= t.Size.OsLogo:
		return t.Radius.ControlSm
	default:
		return t.Radius.Control
	}
}

func iconTileMetrics(kind Size) (float32, float32) {
	t := theme.Current()
	size := t.Size.Control
	switch kind {
	case SizeXs, SizeSm:
		size = t.Size.ControlSm
	case SizeLg:
		size = t.Size.ModalIconTile
	}
	return size, tileRadius(t, size)
}

// Optical leading offsets for aligning two-line text columns with adjacent icon tiles.
const (
	iconLabelAboveSm float32 = 3
	iconLabelBelowSm float32 = 2
	iconLabelAboveLg float32 = 4
	iconLabelBelowLg float32 = 2.5
)

// IconLabelColumn aligns the visible text with the tile, allowing for the
// leading above the title and below the subtitle. Wrapped text can grow.
func IconLabelColumn(c *ui.Context, size Size) ui.Element {
	height, _ := iconTileMetrics(size)
	above, below := iconLabelAboveSm, iconLabelBelowSm
	if size == SizeLg {
		above, below = iconLabelAboveLg, iconLabelBelowLg
	}
	return ui.Column(c).Grow(1).MinWidth(0).MinHeight(height+above+below).
		Margin(-above, 0, -below, 0).Justify(ui.SpaceBetween)
}

func IconTile(c *ui.Context, props IconTileProps, glyph func()) ui.Element {
	t := theme.Current()
	size, radius := iconTileMetrics(props.Size)
	bg := t.Color.Surface.Control
	if props.Background.A != 0 {
		bg = props.Background
	}
	return SurfaceFill(ui.Box(c).Size(size, size).Shrink(0).Radius(radius), Color(bg)).Center().Children(glyph)
}
