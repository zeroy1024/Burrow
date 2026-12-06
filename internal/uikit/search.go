package uikit

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type SearchVariant uint8

const (
	SearchSunken SearchVariant = iota
	SearchFilter
)

type SearchProps struct {
	Variant                 SearchVariant
	Label, Placeholder, Kbd string
	Icon                    *ui.SVG
	Handle                  *ui.Handle
	Height                  float32
	Disabled, ReadOnly      bool
}

type SearchParts struct {
	Root, Input, Clear ui.Element
	Changed            bool
}

// SearchField keeps the input's full hit area; only its clear action takes a
// separate hit target. Cmd+F remains scoped to the active page by its caller.
func SearchField(c *ui.Context, value *string, props SearchProps) SearchParts {
	previous := *value
	t := theme.Current()
	p := t.C.Search
	height := props.Height
	if height == 0 {
		height = p.Height
	}
	shortcut := props.Kbd
	rightPadding, leftPadding := p.PaddingX, p.PaddingX
	if props.Icon != nil {
		leftPadding += t.Size.Icon + p.Gap
	}
	clear := props.Variant == SearchFilter && *value != "" && !props.ReadOnly
	if shortcut != "" && !clear {
		width, _ := ui.ShapeText(shortcut, ui.Font{Family: strings.Join(t.Font.Family.Ui, ", "), Size: p.KbdSize}, 0).Size()
		rightPadding += width + p.Gap
	}
	if clear {
		rightPadding += height
	}
	parts := SearchParts{Root: ui.Box(c).Height(height).Shrink(0).Radius(p.Radius).Disabled(props.Disabled)}
	if props.Variant == SearchSunken {
		bg := Color(p.Bg)
		if BackdropTranslucent(c) {
			bg = Color(p.BgOnGlass)
		}
		parts.Root.Margin(0, p.MarginX, p.MarginBottom, p.MarginX).Background(bg)
	} else {
		parts.Root.Background(Color(t.C.Input.Bg))
	}
	parts.Root.Children(func() {
		parts.Input = ui.TextInputBase(c.Key("input"), value).Fill().MinWidth(0).
			Padding(0, rightPadding, 0, leftPadding).Radius(p.Radius).
			FontSize(p.FontSize).FixedLineHeight(p.LineHeight).TextColor(Color(t.Color.Text.Primary)).
			Placeholder(props.Placeholder).Label(props.Label).ReadOnly(props.ReadOnly).FocusRing(false)
		if props.Handle != nil {
			parts.Input.Bind(props.Handle)
		}
		if shortcut != "" {
			parts.Input.Description(shortcut)
		}
		if !props.ReadOnly && parts.Input.Shortcut(0, ui.KeyEscape) {
			*value = ""
			c.Invalidate()
		}
		ui.Row(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(0, p.PaddingX).
			Gap(p.Gap).AlignItems(ui.Center).PassThrough().Children(func() {
			if props.Icon != nil {
				ui.Icon(c, props.Icon).Size(t.Size.Icon, t.Size.Icon).Shrink(0).TextColor(Color(p.Text)).PassThrough()
			}
			ui.Spacer(c).PassThrough()
			if shortcut != "" && !clear {
				Kbd(c, shortcut, KbdProps{Tone: KbdFlat, FontSize: p.KbdSize, Text: &p.KbdText}).Shrink(0)
			}
		})
		if clear {
			parts.Clear = IconButton(c, IconClose, IconButtonProps{Key: "clear", Label: locales.MessageClearSearch()}).
				Absolute().Top(0).Bottom(0).Right(0).Size(height, height).KeepFocus()
			if parts.Clear.Clicked() {
				*value = ""
				parts.Input.Focus()
				c.Invalidate()
			}
		}
	})
	StyleDisabled(parts.Root, props.Disabled)
	focused := parts.Input.Focused() && !parts.Input.IsDisabled()
	if props.Variant == SearchFilter {
		styleFormControl(parts.Root, "", focused)
	} else {
		focus := float32(0)
		if focused {
			focus = 1
		}
		ShadowOpacity(parts.Root, t.C.Input.FocusShadow, Visual(parts.Root, "input-focus", focus, t.C.Input.Transition))
	}
	parts.Changed = parts.Input.Changed() || *value != previous
	return parts
}
