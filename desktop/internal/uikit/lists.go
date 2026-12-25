package uikit

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type ColumnTextStyle uint8

const (
	ColumnText ColumnTextStyle = iota
	ColumnMetadata
	ColumnMonoMetadata
)

type Column struct {
	ID, Title, SortLabel                       string
	Width, MinWidth, MaxWidth, LeadingWidth    float32
	Align                                      Align
	Sortable, Fixed, RowHeader, MiddleEllipsis bool
	TextStyle                                  ColumnTextStyle
}

// TableState keeps application-owned choices, sorting and widths with the
// virtual list. Keys are complete item identities, never their display names.
type TableState struct {
	List        ui.ListState
	Selection   ui.Selection[string]
	Cursor      int
	Sort        ui.SortOrder
	SortBy      []ui.SortOrder
	dragging    bool
	anchor      string
	cursorKey   string
	initialized bool
}

type TableProps struct {
	Count                      int
	HeaderHeight, FooterHeight float32
	Width                      float32
	Focused, Zebra             bool
	CustomDragPreview          bool
	Label                      string
	Key                        func(int) string
	RowLabel                   func(int) string
	Reveal                     string
	Menu                       func(*ui.Menu, int)
	DropTarget                 func(int) bool
	Underlay                   func()
	Backdrop                   func(int) TableBackdropRow
}

type TableParts struct {
	labels      tableLabels
	Root, Frame ui.Element
	Columns     []Column
	Widths      []float32
	State       *TableState
	RowKey      string
	Focused     bool
}

type TableRow struct {
	Context           *ui.Context
	Element           ui.Element
	DragHandle        ui.Element
	Index             int
	Key               string
	Selected, Focused bool
}

type TableResult struct {
	TableParts
	Open, Menu, Preview, Delete int
}

type TableViewportProps struct {
	Label              string
	MinWidth, PaddingY float32
	Header             func()
	// Empty, set when the table has no rows, takes the place of body. It is
	// centred in the visible body rather than in the rows, which are as wide
	// as MinWidth and start at the top.
	Empty func()
}

func TableViewport(c *ui.Context, scroll *ui.ScrollState, props TableViewportProps, body func()) ui.Element {
	t := theme.Current()
	root := ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).FillWidth()
	contentWidth := max(props.MinWidth, root.LayoutBounds().W)
	root.DrawOver(func(_ *ui.Painter, bounds ui.Rect) {
		if max(props.MinWidth, bounds.W) != contentWidth {
			c.Invalidate()
		}
	})
	return root.Children(func() {
		header := ui.Box(c).Key("header").FillWidth().MinWidth(0).Shrink(0).ClipX()
		viewport := ui.Box(c).Key("body").Grow(1).MinWidth(0).MinHeight(0).FillWidth()
		var scroller ui.Element
		viewport.Children(func() {
			scroller = ui.ScrollBoth(c).Fill().TrackScroll(scroll).Label(props.Label).
				Children(func() {
					rows := ui.Column(c).Width(contentWidth).Shrink(0).
						Padding(props.PaddingY, tableViewportInset(t))
					if props.Empty == nil {
						rows.Children(body)
					}
				})
			if props.Empty != nil {
				ui.Box(c).Key("empty").Absolute().Top(0).Bottom(0).Left(0).Right(0).
					Padding(props.PaddingY, tableViewportInset(t)).Center().Clip().PassThrough().Children(props.Empty)
			}
			Scrollbars(c, viewport, scroller, scroll, ScrollbarProps{
				Label: props.Label + locales.T("messageScrollbar"), Horizontal: true, Vertical: true,
			})
		})
		header.Children(func() {
			ui.Column(c).Width(contentWidth).Shrink(0).
				ScrollWith(scroller).Children(props.Header)
		})
	})
}

// tableViewportInset is the side padding TableViewport keeps around its rows.
func tableViewportInset(t *theme.Theme) float32 { return t.Space.XS }

// TableToolbar holds a TableViewport table's filters above its column header.
func TableToolbar(c *ui.Context) ui.Element {
	t := theme.Current()
	return ui.Column(c).FillWidth().Shrink(0).Padding(t.Space.MD, t.Space.LG).Gap(t.Space.SM).
		BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(Color(t.Color.Border.Divider))
}

// TableHeaderRow titles the columns of a TableViewport table. Its rows are
// ListRow{Table: true} with a TableCell per column, so each width is written
// once and the header and rows share the same padding and gaps.
func TableHeaderRow(c *ui.Context, columns []Column) ui.Element {
	t := theme.Current()

	return ui.Row(c).FillWidth().Height(t.Size.ListRow).Shrink(0).Role(ui.RoleRow).
		PaddingX(tableViewportInset(t)+t.Space.MD).Gap(t.Space.LG).
		BorderWidth(0, 0, t.Size.Divider, 0).BorderColor(Color(t.Color.Border.Divider)).Children(func() {
		for _, column := range columns {
			TableCell(c, column).Role(ui.RoleColumnHeader).Label(column.Title).Children(func() {
				ui.Text(c, column.Title).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).SingleLine().Ellipsis("…")
			})
		}
	})
}

// TableCell contains one cell of a TableViewport row: its column's width, or
// the remaining width when the column has none. Stacked lines share one gap.
func TableCell(c *ui.Context, column Column) ui.Element {
	cell := ui.Column(c).Key(column.ID).Gap(theme.SpaceXS)
	if column.Width > 0 {
		cell.Width(column.Width).Shrink(0)
	} else {
		cell.Basis(0).Grow(1).MinWidth(0)
	}
	switch column.Align {
	case AlignEnd:
		cell.AlignItems(ui.End)
	case AlignCenter:
		cell.AlignItems(ui.Center)
	}
	return cell
}

// DataTable virtualizes rows while keeping selection, ordering and scroll
// state with its caller. Row builders only describe visible presentation.
func DataTable(
	c *ui.Context, state *TableState, scroll *ui.ScrollState, columns []Column,
	props TableProps, row func(TableRow, TableParts), empty func(),
) TableResult {
	t := theme.Current()
	if props.HeaderHeight == 0 {
		props.HeaderHeight = t.Size.ListRow
	}
	result := TableResult{Open: -1, Menu: -1, Preview: -1, Delete: -1}
	parts := TableParts{Columns: columns, State: state}
	parts.Frame = ui.Box(c).Fill().MinWidth(0).MinHeight(0).Role(ui.RoleTable).Label(props.Label).
		Description(locales.Named("tableSelectionDescription", "rows", props.Count, "columns", len(columns), "selected", state.Selection.Len()))
	parts.labels = *ui.Local(parts.Frame, "uikit.table.labels", func() tableLabels { return make(tableLabels) })
	if scroll == nil {
		scroll = ui.Local(parts.Frame, "uikit.table.scroll", func() ui.ScrollState { return ui.ScrollState{} })
	}
	// The pane knows this frame's split width before layout. Bounds still
	// describes the previous frame and would make the columns trail the grip.
	width := props.Width
	if !state.initialized {
		if state.Selection.Len() == 0 {
			state.Cursor = -1
		}
		state.initialized = true
	}
	wasDragging := state.dragging
	state.dragging = false
	state.List.Key = func(index int) any { return props.Key(index) }
	state.List.Label = props.RowLabel
	// Custom Drag sources receive the pointer before the SDK's private row
	// wrapper. Keep a single selection in this adapter, avoiding two consumers.
	state.List.Selection, state.List.Selected = nil, nil
	state.List.Sort, state.List.SortBy = &state.Sort, &state.SortBy
	state.List.KeepOffset = true
	if state.cursorKey != "" && (state.Cursor < 0 || state.Cursor >= props.Count || props.Key(state.Cursor) != state.cursorKey) {
		state.Cursor = -1
		for index := range props.Count {
			if props.Key(index) == state.cursorKey {
				state.Cursor = index
				break
			}
		}
	}
	if props.Reveal != "" {
		for index := range props.Count {
			if props.Key(index) == props.Reveal {
				state.List.ScrollIntoView(index)
				break
			}
		}
	}
	parts.Widths = resolveColumnWidths(columns, state.List.Columns.Widths, width-2*tableViewportInset(t))
	parts.Frame.Children(func() {
		parts.Root = ui.List(c.Key("rows"), &state.List, props.Count).
			Absolute().Top(props.HeaderHeight).Bottom(props.FooterHeight).Left(0).Right(0).
			Focusable().FocusRing(false).TrackScroll(scroll).Label(props.Label + locales.T("messageDataRow")).
			PaddingX(tableViewportInset(t)).Gap(t.Space.XS)
		parts.Root.RowWidth(sumColumnWidths(parts.Widths) + tableWidthExtras(t, len(columns)))
		parts.Root.Rows(func(native ui.ListRow) {
			index := native.Index
			rowContext := native.Context
			key := props.Key(index)
			selected := state.Selection.Has(key)
			element := ListRow(rowContext, ListRowProps{Key: key, Label: props.RowLabel(index), Table: true,
				Odd: props.Zebra && index%2 != 0, Selected: selected, Focused: props.Focused, FocusVisible: state.Cursor == index && parts.Root.FocusVisible()}).Height(t.Size.FileRow)
			target := element
			if props.CustomDragPreview {
				element.Children(func() {
					target = ui.Box(rowContext).Key("row-drag-handle").Absolute().Fill().ZIndex(1).
						Label(props.RowLabel(index)).Role(ui.RoleNone)
				})
			}
			clicked := target.Clicked()
			clickMods := target.ClickModifiers()
			if props.CustomDragPreview && element.Clicked() {
				clicked = true
				clickMods = element.ClickModifiers()
			}
			if clicked {
				state.choose(index, clickMods, props)
				state.List.Focus(rowContext)
			}
			if target.DoubleClicked() {
				result.Open = index
			}
			if target.RightClicked() {
				if !state.Selection.Has(key) {
					state.Select(key)
				}
				result.Menu = index
			}
			if props.Menu != nil {
				target.ContextMenu(func(menu *ui.Menu) {
					if !state.Selection.Has(key) {
						state.Select(key)
					}
					result.Menu = index
					props.Menu(menu, index)
				})
			}
			rowParts := parts
			rowParts.RowKey, rowParts.Focused = key, props.Focused
			row(TableRow{Context: rowContext, Element: element, DragHandle: target, Index: index, Key: key, Selected: selected, Focused: props.Focused}, rowParts)
			if target.Dragging() {
				// MyGo builds a focused row even outside its virtual viewport.
				// Retaining that row also retains its custom native Drag source.
				target.Focus().FocusRing(false)
				state.dragging = true
			}
			if props.DropTarget != nil && props.DropTarget(index) {
				element.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
					DrawDropIndicator(painter, rect, DropIndicatorProps{Background: Color(t.Color.Accent.Tint06),
						Border: Color(t.Color.Accent.Indicator).Alpha(DropBorderAlpha), Radius: theme.InsetRadius(t.Radius.Card, tableViewportInset(t)), BorderWidth: 1.25})
				})
			}
		})
		if props.Count == 0 && empty != nil {
			ui.Box(c).Key("empty").Absolute().Top(props.HeaderHeight).Bottom(props.FooterHeight).
				Left(t.Space.SM).Right(t.Space.SM).Center().Clip().PassThrough().Children(empty)
		}
		if props.Underlay != nil {
			if props.Backdrop != nil {
				paintTableBackdrop(c, parts, scroll, props)
			}
			props.Underlay()
		}
		ui.Box(c).Key("header").Absolute().Top(props.HeaderHeight - t.Size.ListRow).Left(0).Right(0).
			Height(t.Size.ListRow).ClipX().Children(func() {
			SortHeader(c, SortHeaderProps{Columns: columns, State: state, Width: width,
				Scroller: parts.Root, Chevron: IconSVG(IconChevronDown),
				Translucent: props.Underlay != nil && props.Backdrop != nil})
		})
		Scrollbars(c, parts.Frame, parts.Root, scroll, ScrollbarProps{
			Label: props.Label + locales.T("messageScrollbar"), Horizontal: true, Vertical: true,
		})
	})
	if wasDragging && !state.dragging {
		parts.Root.Focus()
	}
	state.tableKeys(parts.Root, props)
	if parts.Root.Shortcut(0, ui.KeyEnter) {
		result.Open = state.Cursor
	}
	if parts.Root.Shortcut(0, ui.KeySpace) {
		result.Preview = state.Cursor
	}
	backspace := parts.Root.Shortcut(0, ui.KeyBackspace)
	forwardDelete := parts.Root.Shortcut(0, ui.KeyDelete)
	if backspace || forwardDelete {
		result.Delete = state.Cursor
	}
	result.TableParts = parts
	return result
}

// Both the virtual rows and the scrolled backdrop use the same column
// gutters and row insets. The viewport adds its own inset on either side.
func tableWidthExtras(t *theme.Theme, columns int) float32 {
	return 2*t.Space.MD + float32(max(0, columns-1))*t.Space.LG
}

func resolveColumnWidths(columns []Column, stored map[string]float32, available float32) []float32 {
	t := theme.Current()
	widths := make([]float32, len(columns))
	fixed, flexible := float32(0), 0
	for i, column := range columns {
		if column.MinWidth == 0 && column.Width == 0 {
			column.MinWidth = t.Size.TableNameMinWidth
		}
		width := column.Width
		if resized, ok := stored[column.ID]; ok && !column.Fixed {
			width = resized
		}
		if width <= 0 {
			flexible++
			continue
		}
		width = max(width, column.MinWidth)
		if column.MaxWidth > 0 {
			width = min(width, column.MaxWidth)
		}
		widths[i] = width
		fixed += width
	}
	gap := tableWidthExtras(t, len(columns))
	for i, column := range columns {
		if column.MinWidth == 0 && column.Width == 0 {
			column.MinWidth = t.Size.TableNameMinWidth
		}
		if widths[i] == 0 {
			widths[i] = max(column.MinWidth, (available-fixed-gap)/float32(max(flexible, 1)))
			if column.MaxWidth > 0 {
				widths[i] = min(widths[i], column.MaxWidth)
			}
		}
	}
	return widths
}

func sumColumnWidths(widths []float32) float32 {
	var total float32
	for _, width := range widths {
		total += width
	}
	return total
}

func MiddleText(text string, width float32, font ui.Font) string {
	var label tableLabel
	return label.fit(text, font, width)
}

// Cells shares column widths with SortHeader, retaining caller-provided order
// and text. A zero-width column takes the remaining space.
func (parts TableParts) Cells(c *ui.Context, values []string) {
	t := theme.Current()
	for index, column := range parts.Columns {
		if index >= len(parts.Widths) {
			break
		}
		raw := ""
		if index < len(values) {
			raw = values[index]
		}
		width := max(0, parts.Widths[index]-column.LeadingWidth)
		font := tableCellFont(column)
		shown := raw
		if column.MiddleEllipsis {
			font.Lang = c.Locale()
			shown = parts.labels.get(raw, font, column.MiddleEllipsis).fit(raw, font, width)
		}
		cell := ui.Text(c, shown).Width(width).Shrink(0).Font(font.Family).FontSize(font.Size).FontFeatures(font.Features).SingleLine().Role(ui.RoleCell).
			Label(column.Title + ": " + raw).Value(raw)
		if column.RowHeader {
			cell.Description(locales.T("messageRowHeading") + column.Title)
		}
		if column.Align == AlignEnd {
			cell.TextAlign(ui.End).FontFeatures("tnum")
		}
		if column.Align == AlignCenter {
			cell.TextAlign(ui.Center)
		}
		if column.TextStyle != ColumnText {
			ink := t.Color.Text.Secondary
			if parts.State.Selection.Has(parts.RowKey) {
				ink = t.Color.Text.Primary
				if parts.Focused {
					ink = t.Color.Text.SelectedAccent
				}
			}
			cell.TextColor(Color(ink))
		}
	}
}

func (state *TableState) Select(key string) {
	state.Selection.Clear()
	state.Selection.Add(key)
	state.Cursor = -1
	state.anchor = key
	state.cursorKey = key
}

func (state *TableState) Clear() {
	state.Selection.Clear()
	state.Cursor = -1
	state.anchor = ""
	state.cursorKey = ""
}

// RetainRows drops choices that disappeared on refresh or filtering. The
// shift anchor can still be a visible row that was command-deselected.
func (state *TableState) RetainRows(count int, key func(int) string) {
	if state.Selection.Len() == 0 && state.cursorKey == "" && state.anchor == "" {
		return
	}
	var kept ui.Selection[string]
	anchor := ""
	state.Cursor = -1
	for i := range count {
		k := key(i)
		if state.Selection.Has(k) {
			kept.Add(k)
		}
		if state.anchor == k {
			anchor = k
		}
		if state.cursorKey == k {
			state.Cursor = i
		}
	}
	state.Selection, state.anchor = kept, anchor
	if state.Cursor < 0 {
		state.cursorKey = ""
	}
}

func (state *TableState) choose(index int, modifiers ui.Modifiers, props TableProps) {
	key := props.Key(index)
	if modifiers&ui.Shift != 0 && state.anchor != "" {
		anchor := -1
		for i := range props.Count {
			if props.Key(i) == state.anchor {
				anchor = i
				break
			}
		}
		if anchor >= 0 {
			if modifiers&ui.Cmd == 0 {
				state.Selection.Clear()
			}
			for i := min(anchor, index); i <= max(anchor, index); i++ {
				state.Selection.Add(props.Key(i))
			}
			state.Cursor = index
			state.cursorKey = key
			return
		}
	}
	if modifiers&ui.Cmd != 0 {
		if state.Selection.Has(key) {
			state.Selection.Remove(key)
		} else {
			state.Selection.Add(key)
		}
	} else {
		state.Selection.Clear()
		state.Selection.Add(key)
	}
	state.Cursor, state.anchor = index, key
	state.cursorKey = key
}

func (state *TableState) tableKeys(list ui.Element, props TableProps) {
	if list.Shortcut(ui.Cmd, ui.KeyA) {
		state.Selection.Clear()
		for i := range props.Count {
			state.Selection.Add(props.Key(i))
		}
		if state.Cursor < 0 && props.Count > 0 {
			state.Cursor = 0
			state.anchor = props.Key(0)
			state.cursorKey = props.Key(0)
		}
		list.SetChanged()
	}
	fileList := theme.Current()
	page := max(1, int(list.Bounds().H/(fileList.Size.FileRow+fileList.Space.XS)))
	for _, mods := range []ui.Modifiers{0, ui.Shift} {
		to := -1
		if list.Shortcut(mods, ui.KeyDown) {
			to = min(max(state.Cursor+1, 0), props.Count-1)
		}
		if list.Shortcut(mods, ui.KeyUp) {
			to = max(state.Cursor-1, 0)
		}
		if list.Shortcut(mods, ui.KeyHome) {
			to = 0
		}
		if list.Shortcut(mods, ui.KeyEnd) {
			to = props.Count - 1
		}
		if list.Shortcut(mods, ui.KeyPageDown) {
			to = min(max(state.Cursor+page, 0), props.Count-1)
		}
		if list.Shortcut(mods, ui.KeyPageUp) {
			to = max(state.Cursor-page, 0)
		}
		if to >= 0 && to < props.Count {
			state.choose(to, mods, props)
			state.List.ScrollIntoView(to)
			list.SetChanged()
		}
	}
}

func (state *TableState) Sorted(column string, modifiers ui.Modifiers) {
	if len(state.SortBy) == 0 && state.Sort.Column != "" {
		state.SortBy = []ui.SortOrder{state.Sort}
	}
	index := slices.IndexFunc(state.SortBy, func(order ui.SortOrder) bool { return order.Column == column })
	if modifiers&(ui.Cmd|ui.Shift) != 0 {
		if index < 0 {
			state.SortBy = append(state.SortBy, ui.SortOrder{Column: column})
		} else if !state.SortBy[index].Descending {
			state.SortBy[index].Descending = true
		} else {
			state.SortBy = slices.Delete(state.SortBy, index, index+1)
		}
	} else {
		descending := state.Sort.Column == column && !state.Sort.Descending
		state.SortBy = []ui.SortOrder{{Column: column, Descending: descending}}
	}
	state.Sort = ui.SortOrder{}
	if len(state.SortBy) > 0 {
		state.Sort = state.SortBy[0]
	}
}

func columnSortLabel(column Column, state *TableState) string {
	label := column.SortLabel
	if label == "" {
		label = locales.Named("tableSortByColumn", "column", column.Title)
	}
	if order, priority, sorted := columnOrder(column, state); sorted {
		direction := locales.T("messageAscending")
		if order.Descending {
			direction = locales.T("messageDescending")
		}
		if len(state.SortBy) > 1 {
			return fmt.Sprintf(locales.T("messageCurrentlySortPriority"), label, direction, priority+1)
		}
		return fmt.Sprintf(locales.T("messageCurrently"), label, direction)
	}
	return label
}

func columnOrder(column Column, state *TableState) (ui.SortOrder, int, bool) {
	for index, order := range state.SortBy {
		if order.Column == column.ID {
			return order, index, true
		}
	}
	if len(state.SortBy) == 0 && state.Sort.Column == column.ID {
		return state.Sort, 0, true
	}
	return ui.SortOrder{}, -1, false
}

// TableBackdropRow supplies real display data for rows just outside the list's
// viewport. It has no selection, drag, keyboard or accessibility ownership.
type TableBackdropRow struct {
	Values  []string
	Leading func(*ui.Painter, ui.Rect)
}

func tableCellFont(column Column) ui.Font {
	t := theme.Current()
	font := ui.Font{Family: t.Font.Family.Ui, Size: t.Font.Size.Body}
	if column.TextStyle == ColumnMonoMetadata {
		font.Family, font.Size = t.Font.Family.Mono, t.Font.Size.Caption
	}
	if column.Align == AlignEnd {
		font.Features = "tnum"
	}
	return font
}

// Paint against the live scroll offsets at paint time. The native List and its
// body bounds stay intact, including virtual rows, reveal, hit tests and the
// auto-scroll edge used by file drags. Only the two chrome bands are drawn.
func paintTableBackdrop(c *ui.Context, parts TableParts, scroll *ui.ScrollState, props TableProps) {
	locale := c.Locale()
	ui.Box(c).Key("table-backdrop").Absolute().Fill().PassThrough().Role(ui.RoleNone).
		Draw(func(p *ui.Painter, frame ui.Rect) {
			t := theme.Current()
			height := t.Size.FileRow
			stride := height + t.Space.XS
			width := max(frame.W-2*tableViewportInset(t), sumColumnWidths(parts.Widths)+tableWidthExtras(t, len(parts.Columns)))
			origin := frame.Y + props.HeaderHeight - scroll.Y
			for _, band := range []ui.Rect{
				{X: frame.X, Y: frame.Y, W: frame.W, H: props.HeaderHeight},
				{X: frame.X, Y: frame.Y + frame.H - props.FooterHeight, W: frame.W, H: props.FooterHeight},
			} {
				if band.H <= 0 {
					continue
				}
				first := max(0, int(math.Floor(float64((band.Y-origin)/stride))))
				last := min(props.Count, int(math.Ceil(float64((band.Y+band.H-origin)/stride))))
				p.Clip(band, 0, func() {
					for index := first; index < last; index++ {
						row := ui.Rect{X: frame.X + tableViewportInset(t) - scroll.X,
							Y: origin + float32(index)*stride, W: width, H: height}
						selected := parts.State.Selection.Has(props.Key(index))
						background, ink := ui.Transparent, Color(t.Color.Text.Primary)
						if props.Zebra && index%2 != 0 {
							background = Color(t.Color.Surface.Zebra)
						}
						if selected {
							background, ink = Color(t.Color.State.RowSelected), Color(t.Color.Text.Primary)
							if props.Focused {
								background, ink = Color(t.Color.State.SelectedAccent), Color(t.Color.Text.SelectedAccent)
							}
						}
						FillRounded(p, row, background, theme.InsetRadius(t.Radius.Card, tableViewportInset(t)))
						data := props.Backdrop(index)
						x := row.X + t.Space.MD
						if data.Leading != nil {
							data.Leading(p, ui.Rect{X: x, Y: row.Y + (height-t.Size.Icon)/2, W: t.Size.Icon, H: t.Size.Icon})
						}
						for i, column := range parts.Columns {
							if i >= len(parts.Widths) {
								break
							}
							raw := ""
							if i < len(data.Values) {
								raw = data.Values[i]
							}
							cell := ui.Rect{X: x + column.LeadingWidth, Y: row.Y, W: max(0, parts.Widths[i]-column.LeadingWidth), H: height}
							if cell.X >= band.X+band.W {
								break
							}
							if raw == "" || cell.X+cell.W <= band.X {
								x += parts.Widths[i] + t.Space.LG
								continue
							}
							font := tableCellFont(column)
							font.Lang = locale
							label := parts.labels.get(raw, font, column.MiddleEllipsis)
							if column.MiddleEllipsis {
								label.fit(raw, font, cell.W)
							}
							layout := label.layout(raw, font)
							w, h := layout.Size()
							tx := cell.X
							if column.Align == AlignEnd {
								tx += cell.W - w
							} else if column.Align == AlignCenter {
								tx += (cell.W - w) / 2
							}
							color := ink
							if column.TextStyle != ColumnText && !selected {
								color = Color(t.Color.Text.Secondary)
							}
							p.Clip(cell, 0, func() { p.TextLayout(layout, tx, cell.Y+(cell.H-h)/2, color) })
							x += parts.Widths[i] + t.Space.LG
						}
					}
				})
			}
		})
}

type SortHeaderProps struct {
	Columns  []Column
	State    *TableState
	Width    float32
	Scroller ui.Element
	Chevron  *ui.SVG
	// Translucent leaves the background to the table's shared glass underlay.
	Translucent bool
}

type SortHeaderParts struct {
	Root             ui.Element
	Buttons          []ui.Element
	Changed, Resized bool
}

func SortHeader(c *ui.Context, props SortHeaderProps) SortHeaderParts {
	t := theme.Current()
	parts := SortHeaderParts{Buttons: make([]ui.Element, len(props.Columns))}
	widths := resolveColumnWidths(props.Columns, props.State.List.Columns.Widths, props.Width-2*tableViewportInset(t))
	parts.Root = ui.Row(c).Height(t.Size.ListRow).PaddingX(tableViewportInset(t) + t.Space.MD).
		Gap(t.Space.LG).FillWidth().Background(Color(t.Color.Surface.Card)).Role(ui.RoleRow)
	if props.Translucent {
		parts.Root.Background(ui.Transparent)
	}
	if props.Scroller.Valid() {
		parts.Root.ScrollWith(props.Scroller)
	}
	parts.Root.Children(func() {
		for index, column := range props.Columns {
			if column.MinWidth == 0 && column.Width == 0 {
				column.MinWidth = t.Size.TableNameMinWidth
			}
			cell := ui.Box(c).Key(column.ID).Width(widths[index]).Height(t.Size.ListRow).Shrink(0).Role(ui.RoleColumnHeader).Label(column.Title)
			order, priority, sorted := columnOrder(column, props.State)
			if sorted {
				direction := locales.T("messageAscending")
				if order.Descending {
					direction = locales.T("messageDescending")
				}
				cell.Value(direction).Description(locales.Named("uikitLabelWithDetail", "label", column.Title, "detail", direction))
			}
			cell.Children(func() {
				button := ui.ButtonBase(c).Key("sort").Fill().Justify(ui.Start).
					TextColor(Color(t.Color.Text.Secondary)).Label(columnSortLabel(column, props.State))
				if column.Align == AlignEnd {
					button.Justify(ui.End)
				}
				if column.Align == AlignCenter {
					button.Justify(ui.Center)
				}
				button.Disabled(!column.Sortable || column.RowHeader)
				if button.Clicked() {
					props.State.Sorted(column.ID, button.ClickModifiers())
					parts.Changed = true
				}
				button.Children(func() {
					ui.Text(c, column.Title).FontSize(t.Font.Size.Footnote).SingleLine()
					if sorted {
						rotation := float32(180)
						if order.Descending {
							rotation = 0
						}
						ui.Icon(c, props.Chevron).Size(t.Font.Size.Caption, t.Font.Size.Caption).Rotate(rotation)
						if len(props.State.SortBy) > 1 {
							Count(c, priority+1, CountProps{}).FontSize(t.Font.Size.Caption2).TextColor(Color(t.Color.Text.Secondary))
						}
					}
				})
				parts.Buttons[index] = button
				if !column.Fixed {
					gap := float32(0)
					if index < len(props.Columns)-1 {
						gap = t.Space.LG
					}
					edge := ui.Box(c).Key("resize").Absolute().Top(0).Bottom(0).Right(-(gap + t.Space.SM) / 2).Width(t.Space.SM).
						Cursor(ui.CursorResizeEW).Focusable().FocusRing(false).Role(ui.RoleSplitter).Label(locales.Named("tableResizeColumn", "column", column.Title)).Center()
					dx, _, dragging := edge.Dragged()
					width := widths[index]
					if dragging && dx != 0 {
						width += dx
					}
					width += DividerKeyDelta(edge, ui.KeyLeft, ui.KeyRight)
					if edge.DoubleClicked() {
						delete(props.State.List.Columns.Widths, column.ID)
						parts.Resized = true
					} else {
						width = max(column.MinWidth, width)
						if column.MaxWidth > 0 {
							width = min(width, column.MaxWidth)
						}
						if width != widths[index] {
							if props.State.List.Columns.Widths == nil {
								props.State.List.Columns.Widths = map[string]float32{}
							}
							// A preceding flexible column would otherwise absorb this delta,
							// leaving the dragged boundary in place. Keep its shown width.
							for previous := range index {
								prior := props.Columns[previous]
								if prior.Width <= 0 && !prior.Fixed {
									props.State.List.Columns.Widths[prior.ID] = widths[previous]
								}
							}
							props.State.List.Columns.Widths[column.ID] = width
							parts.Resized = true
						}
					}
					maximum := column.MaxWidth
					if maximum == 0 {
						maximum = max(props.Width, width)
					}
					edge.Range(float64(column.MinWidth), float64(maximum), float64(width))
					ink := Color(t.Color.Border.Divider)
					if edge.Hovered() || dragging || edge.FocusVisible() {
						ink = Color(t.Color.Accent.Indicator)
					}
					edge.Children(func() {
						Divider(c, DividerProps{Vertical: true}).Background(ink)
					})
				}
			})
		}
	})
	return parts
}

type ListRowProps struct {
	Key                    any
	Label                  string
	Title, Meta            string
	Leading                func()
	Table                  bool
	OnPopup                bool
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
	base := t.Color.Surface.Card
	if props.OnPopup {
		base = t.Color.Surface.Raised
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

	gap, radius, paddingX, role := t.Space.SM, theme.InsetRadius(t.Radius.Card, tableViewportInset(t)), t.Space.MD, ui.RoleListItem
	if props.Table {
		gap, role = t.Space.LG, ui.RoleRow
	}
	if props.OnPopup {
		radius, paddingX = theme.InsetRadius(t.Radius.Popover, PopoverInset), PopoverActionInset
	}
	row := ui.Row(c).Key(props.Key).FillWidth().Shrink(0).Padding(props.PaddingY, paddingX).Gap(gap).Radius(radius).
		Label(props.Label).Role(role).Selected(props.Selected)
	if props.PaddingY > 0 {
		row.MinHeight(t.Size.ListRow)
	} else {
		row.Height(t.Size.ListRow)
	}
	background, text := ui.Transparent, Color(t.Color.Text.Primary)
	translucent := BackdropTranslucent(c)
	if props.Odd {
		background = Color(t.Color.Surface.Zebra)
	}
	if props.OnPopup {
		hover, pressed := t.PopupActionFills(translucent)
		if row.Pressed() {
			background = Color(pressed)
		} else if row.Hovered() {
			background = Color(hover)
		}
	} else if row.Hovered() {
		background = Color(t.Color.State.RowHover)
	}
	if props.Selected {
		if props.Focused {
			if props.OnPopup && translucent {
				background, text = Color(t.Color.Accent.Tint16), Color(t.Color.Text.SelectedAccent)
			} else {
				background, text = Color(t.Color.State.SelectedAccent), Color(t.Color.Text.SelectedAccent)
			}
		} else {
			background, text = Color(t.Color.State.RowSelected), Color(t.Color.Text.Primary)
		}
	}
	animation := Tween(t.Motion.Duration.Focus)
	background = row.AnimateColor("selection", background, animation)
	SurfaceFill(row, background).
		TextColor(row.AnimateColor("selection-text", text, animation))
	row.FocusRing(false)
	if props.FocusVisible || row.FocusVisible() {
		FocusOutline(row, radius, t)
	}
	if props.Title != "" || props.Meta != "" || props.Leading != nil {
		row.Children(func() {
			if props.Leading != nil {
				props.Leading()
			}
			ui.Text(c, props.Title).FontSize(t.Font.Size.Body).SingleLine().Grow(1).MinWidth(0)
			if props.Meta != "" {
				ink := Color(t.Color.Text.Secondary)
				if props.Selected {
					ink = text
				}
				ui.Text(c, props.Meta).FontSize(t.Font.Size.Footnote).TextColor(ink).SingleLine().FontFeatures("tnum")
			}
		})
	}
	return row, color.NRGBA{R: background.R, G: background.G, B: background.B, A: background.A}
}

type PathSegment struct {
	Label, Target string
}

type PathBarProps struct {
	Path      string
	Segments  []PathSegment
	Icon      *ui.SVG
	Separator *ui.SVG
	Motion    MotionMode
}

type PathItem struct {
	Element ui.Element
	Target  string
}

type PathBarParts struct {
	Root   ui.Element
	Items  []PathItem
	Chosen bool
	Target string
	Index  int
}

// PathBar folds by measured width. Navigation and path ownership stay with the caller.
func PathBar(c *ui.Context, props PathBarProps) PathBarParts {
	t := theme.Current()
	family := t.Font.Family.Ui
	font := ui.Font{Family: family, Size: t.Font.Size.Body, Weight: t.Font.Weight.Regular}
	bar := Tip(c, ui.Box(c).Key("file-breadcrumbs").Grow(1).MinWidth(0).Clip().Height(t.Size.ControlMd).
		Radius(t.Radius.ControlSm).
		Font(family).FontSize(font.Size).FontWeight(font.Weight).Label(locales.T("messageCurrentDirectory")+props.Path), props.Path)
	SurfaceFill(bar, Color(t.Color.Surface.Field))
	type pathWidthCache struct {
		valid         bool
		font          ui.Font
		currentWeight int
		labels        []string
		widths        []float32
		ellipsis      float32
	}
	cache := ui.Local(bar, "uikit.pathbar.widths", func() pathWidthCache { return pathWidthCache{} })
	sameSegments := cache.valid && cache.font == font && cache.currentWeight == t.Font.Weight.Semibold && len(cache.labels) == len(props.Segments)
	if sameSegments {
		for i, segment := range props.Segments {
			if cache.labels[i] != segment.Label {
				sameSegments = false
				break
			}
		}
	}
	if !sameSegments {
		cache.valid, cache.font, cache.currentWeight = true, font, t.Font.Weight.Semibold
		cache.labels = make([]string, len(props.Segments))
		cache.widths = make([]float32, len(props.Segments))
		for i, segment := range props.Segments {
			cache.labels[i] = segment.Label
			current := font
			if i == len(props.Segments)-1 {
				current.Weight = t.Font.Weight.Semibold
			}
			cache.widths[i], _ = ui.ShapeText(segment.Label, current, 0).Size()
		}
		cache.ellipsis, _ = ui.ShapeText("…", font, 0).Size()
	}
	widths, ellipsisWidth := cache.widths, cache.ellipsis
	visible := make([]int, len(props.Segments))
	for i := range props.Segments {
		visible[i] = i
	}
	parts := PathBarParts{Root: bar, Index: -1}
	width := bar.LayoutBounds().W
	available := max(0, width-2*t.Space.SM)
	required := func(indices []int) float32 {
		result := t.Size.IconXs + float32(len(indices)-1)*t.Font.Size.Caption +
			float32(2*len(indices)-1)*t.Space.XS
		for _, index := range indices {
			if index < 0 {
				result += ellipsisWidth
			} else {
				result += widths[index]
			}
		}
		return result
	}
	bestWidth := required(visible)
	if bestWidth > available {
		for tail := 2; tail < len(props.Segments); tail++ {
			candidate := []int{0, -1}
			for index := tail; index < len(props.Segments); index++ {
				candidate = append(candidate, index)
			}
			if size := required(candidate); size < bestWidth {
				visible, bestWidth = candidate, size
			}
			if bestWidth <= available {
				break
			}
		}
	}
	bar.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		if r.W != width {
			c.Invalidate()
		}
	})
	bar.Children(func() {
		ui.Row(c).Absolute().Top(0).Bottom(0).Left(t.Space.SM).Right(t.Space.SM).
			Gap(t.Space.XS).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, props.Icon).Size(t.Size.IconXs, t.Size.IconXs).TextColor(Color(t.Color.Text.Muted)).Shrink(0).PassThrough()
			for position, index := range visible {
				if position > 0 {
					ui.Icon(c, props.Separator).Size(t.Font.Size.Caption, t.Font.Size.Caption).
						TextColor(Color(t.Color.Text.Placeholder)).Shrink(0)
				}
				label, target := "…", ""
				if index < 0 {
					target = props.Segments[visible[position+1]-1].Target
				} else {
					label, target = props.Segments[index].Label, props.Segments[index].Target
				}
				key := struct {
					target   string
					overflow bool
				}{target: target, overflow: index < 0}
				item := Tip(c, ui.ButtonBase(c).Key(key).Label(label), target).Shrink(1).MinWidth(0).
					TextColor(Color(t.Color.Text.Muted))
				if index == len(props.Segments)-1 {
					item.TextColor(Color(t.Color.Text.Primary)).FontWeight(t.Font.Weight.Semibold)
				}
				item.Children(func() { ui.Text(c, label).SingleLine().MinWidth(0).FontSize(font.Size).PassThrough() })
				if index < 0 {
					var entries []MenuEntry
					for hidden := visible[position-1] + 1; hidden < visible[position+1]; hidden++ {
						segment := props.Segments[hidden]
						entries = append(entries, MenuEntry{ID: segment.Target, Label: segment.Label, Icon: IconFolder,
							OnChoose: func() { parts.Chosen, parts.Target, parts.Index = true, segment.Target, hidden }})
					}
					MenuOn(c, item, entries, props.Motion)
				} else {
					parts.Items = append(parts.Items, PathItem{Element: item, Target: target})
					if item.Clicked() {
						parts.Chosen, parts.Target, parts.Index = true, target, index
					}
				}
			}
		})
	})
	return parts
}

type SparklinePoint struct {
	At    time.Time
	Value *float64 // Nil breaks the line wherever a reading is missing.
}

type SparklineProps struct {
	Height float32
	Tone   Tone
	Label  string
	// Max is the value at the top edge; 0 means 1, for values given as
	// fractions.
	Max    float64
	Window time.Duration
	// Grid draws dashed lines at the top and middle over a solid baseline.
	Grid bool
}

func Sparkline(c *ui.Context, samples []SparklinePoint, props SparklineProps) ui.Element {
	t := theme.Current()

	height := props.Height
	if height == 0 {
		height = t.Size.SparklineHeight
	}
	width := t.Size.SparklineStroke
	top := props.Max
	if !(top > 0) || math.IsInf(top, 0) {
		top = 1
	}
	tint, stroke := Color(t.Color.Accent.Default), t.Color.Accent.Default
	if props.Tone != ToneNeutral {
		tint = ToneColor(props.Tone)
		stroke = color.NRGBA{R: tint.R, G: tint.G, B: tint.B, A: tint.A}
	}
	fillTint, haloTint := tint.Alpha(t.Opacity.SparklineFill), tint.Alpha(t.Opacity.SparklineHalo)
	card := Color(t.Color.Surface.Card)
	backgrounds := []ui.Color{card}
	if props.Grid {
		backgrounds = append(backgrounds, Color(t.Color.Border.Divider).Over(card))
	}
	contrastInk := func(ink color.NRGBA, background ui.Color) color.NRGBA {
		return theme.EnsureContrast(ink, color.NRGBA{
			R: background.R, G: background.G, B: background.B, A: background.A,
		}, 3.1)
	}
	// A halo only changes the endpoint's background. Keep the rest of the
	// line as colorful as the graph's own grid and shaded area allow.
	endpoint := stroke
	for _, background := range backgrounds {
		filled := fillTint.Over(background)
		stroke = contrastInk(contrastInk(stroke, background), filled)
		endpoint = contrastInk(contrastInk(endpoint, haloTint.Over(background)), haloTint.Over(filled))
	}
	lineInk, dotInk := Color(stroke), Color(endpoint)
	now := c.Now().Round(0)
	start := now.Add(-props.Window)
	return ui.Box(c).Height(height).FillWidth().Role(ui.RoleImage).Label(props.Label).Draw(func(painter *ui.Painter, r ui.Rect) {
		// The line stops a dot's radius short of the right and top edges so
		// the end dot stays inside the box.
		left, right := r.X, r.X+r.W-t.Size.SparklineDotRadius
		upper, base := r.Y+t.Size.SparklineDotRadius, r.Y+r.H-width/2
		if props.Grid {
			grid := Color(t.Color.Border.Divider)
			var dashes ui.Path
			middle := (upper + r.Y + r.H) / 2
			dashes.MoveTo(left, upper).LineTo(r.X+r.W, upper).MoveTo(left, middle).LineTo(r.X+r.W, middle)
			painter.StrokePath(dashes.Cap(ui.ButtCap).Dash(0, 2, 3), 1, grid)
			painter.Line(left, r.Y+r.H-0.5, r.X+r.W, r.Y+r.H-0.5, 1, grid)
		}
		if props.Window <= 0 {
			return
		}
		var line, fill ui.Path
		var x, y float32
		var hasPoint, inSegment bool
		for _, sample := range samples {
			if sample.Value == nil {
				if inSegment {
					fill.LineTo(x, r.Y+r.H).Close()
					inSegment = false
				}
				continue
			}
			position := float32(sample.At.Sub(start)) / float32(props.Window)
			x = left + (right-left)*min(max(position, 0), 1)
			y = base - (base-upper)*float32(min(max(*sample.Value/top, 0), 1))
			hasPoint = true
			if !inSegment {
				line.MoveTo(x, y)
				fill.MoveTo(x, r.Y+r.H).LineTo(x, y)
				inSegment = true
				continue
			}
			line.LineTo(x, y)
			fill.LineTo(x, y)
		}
		if !hasPoint {
			return
		}
		if inSegment {
			fill.LineTo(x, r.Y+r.H).Close()
		}
		painter.FillPathGradient(&fill, ui.LinearGradient{From: fillTint, To: tint.Alpha(0), Angle: 180})
		painter.StrokePath(&line, width, lineInk)
		var halo, dot ui.Path
		painter.FillPath(halo.Circle(x, y, t.Size.SparklineHaloRadius), haloTint)
		painter.FillPath(dot.Circle(x, y, t.Size.SparklineDotRadius), dotInk)
	})
}
