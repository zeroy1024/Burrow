package uikit

import (
	"image/color"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

type ListRowProps struct {
	Key                    any
	Label                  string
	Title, Meta            string
	Leading                func()
	Table                  bool
	OnGlass                bool
	FocusVisible           bool
	Odd, Selected, Focused bool
	// PaddingY lets a row of stacked lines grow to its content; zero keeps
	// the fixed row height.
	PaddingY float32
}

func ListRow(c *ui.Context, props ListRowProps) ui.Element {
	row, _ := listRow(c, props)
	return row
}

// ListRowWithText provides labels whose metadata tones follow the painted row,
// including while selection or hover changes the background.
func ListRowWithText(c *ui.Context, props ListRowProps) (ui.Element, func(*ui.Context, string, TextProps) ui.Element) {
	row, background := listRow(c, props)
	t := theme.Current()
	base := t.C.Card.Bg
	if props.OnGlass && BackdropTranslucent(c) {
		base = t.Color.Glass.SidebarBackdrop
	}
	surface := theme.Composite(background, base)
	secondary := Color(theme.EnsureContrast(t.Color.Text.Secondary, surface, 4.6))
	tertiary := Color(theme.EnsureContrast(t.Color.Text.Tertiary, surface, 4.6))
	return row, func(c *ui.Context, value string, props TextProps) ui.Element {
		label := Text(c, value, props)
		switch props.Tone {
		case ToneSecondary:
			label.TextColor(secondary)
		case ToneTertiary:
			label.TextColor(tertiary)
		}
		return label
	}
}

func listRow(c *ui.Context, props ListRowProps) (ui.Element, color.NRGBA) {
	t := theme.Current()
	p := t.C.ListRow
	paddingX, gap, radius, role := p.PaddingX, p.Gap, p.Radius, ui.RoleListItem
	if props.Table {
		paddingX, gap, radius, role = t.C.FileList.RowPaddingX, t.C.FileList.ColumnGap, t.C.FileList.RowRadius, ui.RoleRow
	}
	row := ui.Row(c).Key(props.Key).FillWidth().Shrink(0).Padding(props.PaddingY, paddingX).Gap(gap).Radius(radius).
		Label(props.Label).Role(role).Selected(props.Selected)
	if props.PaddingY > 0 {
		row.MinHeight(p.Height)
	} else {
		row.Height(p.Height)
	}
	background, text := ui.Transparent, Color(t.Color.Text.Primary)
	translucent := BackdropTranslucent(c)
	vibrantList := props.OnGlass && translucent
	if props.Odd {
		if translucent && !props.OnGlass {
			background = Color(t.C.FileList.ZebraOnGlass)
		} else {
			background = Color(t.C.FileList.Zebra)
		}
	}
	if row.Hovered() {
		if vibrantList {
			background = Color(p.BgHoverOnGlass)
		} else {
			background = Color(p.BgHover)
		}
	}
	if props.Selected {
		if props.Focused {
			if vibrantList {
				background, text = Color(p.BgSelectedOnGlass), Color(t.C.FilePaneFocus.SelTextActive)
			} else {
				background, text = Color(t.C.FilePaneFocus.SelBgActive), Color(t.C.FilePaneFocus.SelTextActive)
			}
		} else {
			background, text = Color(t.C.FilePaneFocus.SelBgInactive), Color(t.C.FilePaneFocus.SelTextInactive)
		}
	}
	animation := Tween(t.C.FilePaneFocus.Transition)
	background = row.AnimateColor("selection", background, animation)
	row.Background(background).
		TextColor(row.AnimateColor("selection-text", text, animation))
	row.FocusRing(false)
	if props.FocusVisible || row.FocusVisible() {
		Shadow(row, t.C.Button.FocusShadow)
	}
	if props.Title != "" || props.Meta != "" || props.Leading != nil {
		row.Children(func() {
			if props.Leading != nil {
				props.Leading()
			}
			ui.Text(c, props.Title).FontSize(t.Font.Size.Body).SingleLine().Grow(1).MinWidth(0)
			if props.Meta != "" {
				ink := Color(p.Meta)
				if props.Selected {
					ink = text
				}
				ui.Text(c, props.Meta).FontSize(t.Font.Size.Footnote).TextColor(ink).SingleLine().FontFeatures("tnum")
			}
		})
	}
	return row, color.NRGBA{R: background.R, G: background.G, B: background.B, A: background.A}
}
