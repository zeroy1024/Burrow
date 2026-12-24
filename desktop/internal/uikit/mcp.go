package uikit

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

// MCPStat pairs a quiet label with a tabular value in the service bar and tray.
func MCPStat(c *ui.Context, label, value string, warn bool) ui.Element {
	tone := ToneNeutral
	if warn {
		tone = ToneWarning
	}
	return ui.Row(c).Gap(theme.SpaceXS).AlignItems(ui.Center).Children(func() {
		Text(c, label, TextProps{Style: TextFootnote, Tone: ToneTertiary})
		Text(c, value, TextProps{Style: TextBodyStrong, Tone: tone}).FontFeatures("tnum")
	})
}

type CopyFieldProps struct {
	Key         any
	Label       string
	ButtonLabel string
	Fill        bool
	Plain       bool
}

type CopyFieldResult struct {
	Root   ui.Element
	Copied bool
}

// CopyField renders a monospace value with a copy trigger and transient
// "已复制" feedback. Plain shows an inline action without the field chrome.
func CopyField(c *ui.Context, value string, props CopyFieldProps) CopyFieldResult {
	t := theme.Current()
	label := props.Label
	if label == "" {
		label = locales.T("messageCopy") + value
	}
	root := ui.ButtonBase(c).Height(t.Size.ControlSm).Gap(t.Space.XS).
		Radius(t.Radius.ControlSm).AlignItems(ui.Center).FocusRing(false).Label(label)
	if props.Key != nil {
		root.Key(props.Key)
	}
	if props.Plain {
		stylePopoverAction(c, root)
	} else {
		root.PaddingX(t.Space.SM)
		SurfaceBorder(root, scopedControlFill(c, t, root), t.Size.Hairline, Color(t.Color.Border.Outline))
	}
	if props.Fill {
		root.FillWidth()
	}
	copiedAt := ui.Local(root, "uikit.copyfield.at", func() time.Time { return time.Time{} })
	const copiedDuration = 1500 * time.Millisecond
	result := CopyFieldResult{Root: root}
	if root.Clicked() {
		*copiedAt = c.Now()
		result.Copied = true
	}
	copied := !copiedAt.IsZero() && c.Now().Sub(*copiedAt) < copiedDuration
	if copied {
		c.After(copiedDuration - c.Now().Sub(*copiedAt))
	}
	if root.FocusVisible() {
		radius := t.Radius.ControlSm
		if props.Plain {
			radius = theme.InsetRadius(t.Radius.Popover, PopoverInset)
		}
		FocusOutline(root, radius, t)
	}
	root.Children(func() {
		text := ui.Text(c, value).Font(t.Font.Family.Mono).FontSize(t.Font.Size.Footnote).
			TextColor(Color(t.Color.Text.Primary)).SingleLine().Ellipsis("…").PassThrough()
		if props.Fill {
			text.MinWidth(0)
			if !props.Plain {
				text.Grow(1)
			}
		}
		if props.Plain {
			text.MinWidth(0).FontWeight(t.Font.Weight.Medium)
		}
		icon := IconCopy
		ink := t.Color.Icon.Subtle
		if copied {
			icon = IconCheck
			ink = t.Color.Success.Text
		} else if props.Plain && (root.Hovered() || root.FocusVisible()) {
			ink = t.Color.Text.Primary
		}
		if props.ButtonLabel != "" {
			btnText := props.ButtonLabel
			if copied {
				btnText = locales.T("messageCopied")
			}
			ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Icon(c, IconSVG(icon)).Size(t.Size.IconSm, t.Size.IconSm).TextColor(Color(ink)).PassThrough()
				ui.Text(c, btnText).FontSize(t.Font.Size.Caption).TextColor(Color(ink)).SingleLine().PassThrough()
			})
		} else {
			ui.Icon(c, IconSVG(icon)).Size(t.Size.IconSm, t.Size.IconSm).TextColor(Color(ink)).PassThrough()
		}
	})
	return result
}

type FilterChipProps struct {
	Key    any
	Label  string
	Motion MotionMode
}

// FilterChip renders an inline prefix-labeled dropdown pill ("Secret Key 全部 ▾").
func FilterChip[T comparable](c *ui.Context, prefix string, selected *T, options []Option[T], props FilterChipProps) ui.Element {
	t := theme.Current()
	currentLabel := ""
	for _, opt := range options {
		if opt.Value == *selected {
			currentLabel = opt.Label
			break
		}
	}
	if currentLabel == "" && len(options) > 0 {
		currentLabel = options[0].Label
	}
	aria := props.Label
	if aria == "" {
		aria = prefix + " " + currentLabel
	}
	trigger := ui.ButtonBase(c).Height(t.Size.ControlSm).PaddingX(t.Space.SM).Gap(t.Space.XS).
		Radius(t.Radius.ControlSm).AlignItems(ui.Center).FocusRing(false).Label(aria)
	if props.Key != nil {
		trigger.Key(props.Key)
	}
	var entries []MenuEntry
	for _, opt := range options {
		option := opt
		checked := option.Value == *selected
		entries = append(entries, MenuEntry{
			ID:      fmt.Sprintf("%v", option.Value),
			Label:   option.Label,
			Checked: &checked,
			Radio:   true,
			OnChoose: func() {
				*selected = option.Value
			},
		})
	}
	MenuOn(c, trigger, entries, props.Motion)
	styleFormControl(c, trigger, "", trigger.FocusVisible() || localMenuState(trigger).Open)
	trigger.Children(func() {
		ui.Text(c, prefix).FontSize(t.Font.Size.Small).TextColor(Color(t.Color.Text.Secondary)).SingleLine().Shrink(0).PassThrough()
		ui.Text(c, currentLabel).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Semibold).
			TextColor(Color(t.Color.Text.Primary)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
		ui.Icon(c, IconSVG(IconChevronDown)).Size(t.Size.IconSm, t.Size.IconSm).
			TextColor(Color(t.Color.Icon.Subtle)).Shrink(0).PassThrough()
	})
	return trigger
}

type PaginationProps struct {
	Total, PageSize int
	Summary         string
}

const maxPaginationSlots = 7

// Pagination renders a table footer with total count summary and page buttons.
func Pagination(c *ui.Context, page *int, props PaginationProps) ui.Element {
	t := theme.Current()
	pageSize := max(1, props.PageSize)
	totalPages := max(1, (props.Total+pageSize-1)/pageSize)
	if *page < 1 {
		*page = 1
	} else if *page > totalPages {
		*page = totalPages
	}
	summary := props.Summary
	if summary == "" {
		summary = locales.Named("mcpPaginationSummary", "count", props.Total, "pageSize", pageSize)
	}
	inset, gap, pagePadding := t.Space.LG, t.Space.SM, t.Space.XS
	footer := ui.Row(c).FillWidth().Height(t.Size.StatusBar+t.Space.SM).Shrink(0).
		Padding(0, inset).BorderWidth(t.Size.Divider, 0, 0, 0).BorderColor(Color(t.Color.Border.Divider)).
		AlignItems(ui.Center).Gap(gap)

	// Reserve the widest row so turning a page cannot switch the layout.
	summaryWidth, _ := c.MeasureText(0, ui.Span{Text: summary, Size: t.Font.Size.Footnote, Features: "tnum"})
	numberWidth, _ := c.MeasureText(0, ui.Span{
		Text: strconv.Itoa(totalPages), Size: t.Font.Size.Footnote, Weight: t.Font.Weight.Semibold, Features: "tnum",
	})
	buttonWidth := max(t.Size.ControlXs, numberWidth+2*pagePadding)
	fullWidth := 2*inset + summaryWidth + 2*(t.Size.ControlXs+gap) +
		float32(min(totalPages, maxPaginationSlots))*(buttonWidth+gap)
	compact := footer.LayoutBounds().W < fullWidth
	footer.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		if (r.W < fullWidth) != compact {
			c.Invalidate()
		}
	})
	return footer.Children(func() {
		ui.Text(c, summary).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).
			FontFeatures("tnum").SingleLine().Grow(1).MinWidth(0)
		prev := IconButton(c.Key("prev"), IconArrowLeft, IconButtonProps{Label: locales.T("messagePreviousPage"), Size: SizeXs, Disabled: *page <= 1})
		if prev.Clicked() && *page > 1 {
			*page--
		}
		var slots []int
		if compact {
			ui.Text(c, fmt.Sprintf("%d / %d", *page, totalPages)).FontSize(t.Font.Size.Footnote).
				FontWeight(t.Font.Weight.Semibold).FontFeatures("tnum").SingleLine().Shrink(0)
		} else {
			slots = paginationSlots(*page, totalPages)
		}
		for _, slot := range slots {
			if slot <= 0 {
				ui.Text(c.Key(slot), "…").FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Tertiary)).Padding(0, pagePadding)
				continue
			}
			pageNum := slot
			active := *page == pageNum
			btn := ui.ButtonBase(c.Key(pageNum)).Height(t.Size.ControlXs).MinWidth(t.Size.ControlXs).
				Padding(0, pagePadding).Shrink(0).Radius(t.Radius.ControlSm).Center().FocusRing(false).
				Label(locales.Named("mcpPageNumber", "page", pageNum))
			bg, fg := ui.Transparent, Color(t.Color.Text.Secondary)
			if active {
				bg, fg = Color(t.Color.Accent.Solid), Color(t.Color.Text.OnAccent)
			} else if btn.Hovered() {
				bg, fg = Color(t.Color.State.Hover), Color(t.Color.Text.Primary)
			}
			SurfaceFill(btn, bg).TextColor(fg)
			if btn.FocusVisible() {
				FocusOutline(btn, t.Radius.ControlSm, t)
			}
			btn.Children(func() {
				ui.Text(c, strconv.Itoa(pageNum)).FontSize(t.Font.Size.Footnote).FontWeight(t.Font.Weight.Semibold).
					FontFeatures("tnum").SingleLine().PassThrough()
			})
			if btn.Clicked() {
				*page = pageNum
			}
		}
		next := IconButton(c.Key("next"), IconArrowRight, IconButtonProps{Label: locales.T("messageNextPage"), Size: SizeXs, Disabled: *page >= totalPages})
		if next.Clicked() && *page < totalPages {
			*page++
		}
	})
}

func paginationSlots(page, totalPages int) []int {
	if totalPages <= maxPaginationSlots {
		slots := make([]int, totalPages)
		for i := range slots {
			slots[i] = i + 1
		}
		return slots
	}
	start := max(2, page-1)
	end := min(totalPages-1, page+1)
	if page <= 3 {
		end = max(end, 3)
	}
	if page >= totalPages-2 {
		start = min(start, totalPages-2)
	}
	if start == 3 {
		start = 2
	}
	if end == totalPages-2 {
		end = totalPages - 1
	}
	slots := make([]int, 0, maxPaginationSlots)
	slots = append(slots, 1)
	if start > 2 {
		slots = append(slots, -1)
	}
	for p := start; p <= end; p++ {
		slots = append(slots, p)
	}
	if end < totalPages-1 {
		slots = append(slots, -2)
	}
	return append(slots, totalPages)
}

type TimelineItem struct {
	Tone                Tone
	Stage, Detail, Time string
	Pending             bool
}

// Timeline renders a vertical sequence of operation lifecycle events.
func Timeline(c *ui.Context, items []TimelineItem) ui.Element {
	t := theme.Current()
	return ui.Column(c).FillWidth().Gap(0).Children(func() {
		for idx, item := range items {
			last := idx == len(items)-1
			ui.Row(c).Key(idx).FillWidth().Gap(t.Space.SM).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Width(t.Size.IconSm).Shrink(0).AlignItems(ui.Center).Children(func() {
					dotColor := t.Color.Text.Muted
					switch item.Tone {
					case ToneSuccess:
						dotColor = t.Color.Success.Text
					case ToneWarning:
						dotColor = t.Color.Warning.Text
					case ToneDanger:
						dotColor = t.Color.Danger.Text
					case ToneAccent:
						dotColor = t.Color.Accent.Indicator
					}
					dot := ui.Box(c).Size(t.Size.Dot, t.Size.Dot).Radius(t.Radius.Pill).Margin(t.Space.XS, 0, 0, 0)
					if item.Pending {
						dot.Border(t.Size.Hairline*2, Color(dotColor))
					} else {
						dot.Background(Color(dotColor))
					}
					if !last {
						ui.Box(c).Width(t.Size.Divider).Grow(1).MinHeight(t.Space.MD).Background(Color(t.Color.Border.Subtle))
					}
				})
				ui.Row(c).Grow(1).MinWidth(0).Padding(0, 0, t.Space.SM, 0).Gap(t.Space.SM).AlignItems(ui.Center).Children(func() {
					ui.Text(c, item.Stage).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Semibold).
						TextColor(Color(t.Color.Text.Primary)).Shrink(0)
					ui.Text(c, item.Detail).Grow(1).MinWidth(0).FontSize(t.Font.Size.Footnote).
						TextColor(Color(t.Color.Text.Secondary)).SingleLine().Ellipsis("…")
					if item.Time != "" {
						ui.Text(c, item.Time).Font(t.Font.Family.Mono).FontSize(t.Font.Size.Caption).
							TextColor(Color(t.Color.Text.Tertiary)).FontFeatures("tnum").Shrink(0)
					}
				})
			})
		}
	})
}

type PermissionMatrixRow struct {
	ID, Name string
	// Protocol is the raw connection protocol (ssh, sftp, ftp or ftps);
	// Endpoint is user@host:port.
	Protocol, Endpoint string
	Warning            string
	// Merged counts the saved configurations displayed as this row.
	Merged                     int
	AllowRead, AllowWrite      bool
	AllowExec                  bool
	SupportsFiles, SupportsSSH bool
}

// PermissionMatrix renders the read/write/exec checkbox table of the Secret
// Key authorization modal as one panel with row dividers. empty is
// shown in place of rows when there are none.
func PermissionMatrix(c *ui.Context, rows []PermissionMatrixRow, empty string, motion MotionMode, onToggle func(id, capability string, enabled bool)) ui.Element {
	t := theme.Current()
	colW := t.Size.McpPermissionColumn
	return Inset(c, InsetProps{Raised: true}).FillWidth().Padding(0).Clip().Children(func() {
		ui.Row(c).FillWidth().Height(t.Size.ControlLg).PaddingX(t.Space.MD).Gap(t.Space.XS).
			Background(Color(t.Color.Surface.Sunken)).AlignItems(ui.Center).Children(func() {
			Text(c, locales.T("messageConnect"), TextProps{Style: TextFootnote, Tone: ToneSecondary}).
				FontWeight(t.Font.Weight.Medium).Grow(1).MinWidth(0)
			for _, header := range []string{locales.T("messageFileRead"), locales.T("messageFileWrite"), locales.T("messageCommandExecution")} {
				Text(c, header, TextProps{Style: TextFootnote, Tone: ToneSecondary}).
					FontWeight(t.Font.Weight.Medium).Width(colW).Shrink(0).TextAlign(ui.Center)
			}
		})
		Divider(c).Background(Color(t.Color.Border.SettingsRow))
		if len(rows) == 0 {
			ui.Box(c).FillWidth().Padding(t.Space.LG, t.Space.MD).Center().Children(func() {
				Text(c, empty, TextProps{Style: TextSmall, Tone: ToneSecondary})
			})
			return
		}
		for index, row := range rows {
			item := row
			if index > 0 {
				Divider(c).Background(Color(t.Color.Border.SettingsRow))
			}
			ui.Column(c).Key(item.ID).FillWidth().Padding(t.Space.SM, t.Space.MD).Gap(t.Space.XS).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.XS).Children(func() {
					ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
						kind := ProtocolFTP
						switch item.Protocol {
						case "ssh":
							kind = ProtocolSSH
						case "sftp":
							kind = ProtocolSFTP
						}
						ProtocolIcon(c, kind, SizeSm)
						ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.XS).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.XS).Children(func() {
								Text(c, item.Name, TextProps{Style: TextBody}).FontWeight(t.Font.Weight.Semibold).
									SingleLine().Ellipsis("…").MinWidth(0)
								if item.Merged > 1 {
									Badge(c, locales.Named("mcpMergedConfigurations", "count", item.Merged), BadgeProps{})
								}
							})
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.XS).Children(func() {
								Text(c, strings.ToUpper(item.Protocol), TextProps{Style: TextCaption, Tone: ToneSecondary}).
									FontWeight(t.Font.Weight.Semibold).Shrink(0)
								Text(c, item.Endpoint, TextProps{Style: TextCaption, Tone: ToneSecondary, Mono: true}).
									SingleLine().Ellipsis("…").MinWidth(0)
							})
						})
					})
					cell := func(capKey, capLabel string, supported, current bool) {
						ui.Box(c).Key(capKey).Width(colW).Shrink(0).Center().Children(func() {
							if !supported {
								ui.Text(c, "—").FontSize(t.Font.Size.Small).TextColor(Color(t.Color.Text.Muted)).
									Label(locales.Named("mcpCapabilityUnsupported", "protocol", strings.ToUpper(item.Protocol), "capability", capLabel))
								return
							}
							val := current
							check := Checkbox(c, &val, item.Name+" "+capLabel, CheckProps{HideLabel: true, Motion: motion})
							if check.Changed() && onToggle != nil {
								onToggle(item.ID, capKey, val)
							}
						})
					}
					cell("read", locales.T("messageFileRead"), item.SupportsFiles, item.AllowRead)
					cell("write", locales.T("messageFileWrite"), item.SupportsFiles, item.AllowWrite)
					cell("exec", locales.T("messageCommandExecution"), item.SupportsSSH, item.AllowExec)
				})
				if item.Warning != "" {
					Banner(c, item.Warning, BannerProps{Tone: ToneWarning, Icon: IconSVG(IconAlertCircle)})
				}
			})
		}
	})
}

type PolicyActionItem struct {
	ID, Label, Hint string
	Deferred        bool
}

// DefaultFilePolicyActions returns the 7 file interception actions defined in the MCP spec.
func DefaultFilePolicyActions() []PolicyActionItem {
	return []PolicyActionItem{
		{ID: "browse", Label: locales.T("messageBrowse"), Hint: locales.T("messageDirectoriesAndAttributes")},
		{ID: "read", Label: locales.T("messageRead"), Hint: locales.T("messageContentsAndTransfers")},
		{ID: "create", Label: locales.T("messageCreate"), Hint: locales.T("messageCreateAndUpload")},
		{ID: "write", Label: locales.T("messageWrite"), Hint: locales.T("messageModifyAndOverwrite")},
		{ID: "rename", Label: locales.T("messageRename3"), Hint: locales.T("messageToolNotAvailableYet"), Deferred: true},
		{ID: "move", Label: locales.T("messageMove"), Hint: locales.T("messageToolNotAvailableYet"), Deferred: true},
		{ID: "delete", Label: locales.T("commonDelete"), Hint: locales.T("messageToolNotAvailableYet"), Deferred: true},
	}
}

// PolicyActionMatrix renders the 7-action multi-select grid for a file policy path rule.
func PolicyActionMatrix(c *ui.Context, selected map[string]bool, items []PolicyActionItem, tone Tone, onToggle func(id string, checked bool)) ui.Element {
	t := theme.Current()
	return ui.Row(c).FillWidth().Gap(t.Space.XS).AlignItems(ui.Stretch).Children(func() {
		for _, action := range items {
			item := action
			checked := selected[item.ID]
			tile := ui.ButtonBase(c.Key(item.ID)).Grow(1).Basis(0).MinWidth(0).Padding(t.Space.XS).
				Radius(t.Radius.ControlSm).
				Column().AlignItems(ui.Start).Gap(t.Space.XS).FocusRing(false).
				Role(ui.RoleCheckBox).Checked(checked).Label(locales.Named("mcpBlockAction", "action", item.Label))
			var bg ui.Color
			fg := t.Color.Text.Primary
			hintFg := t.Color.Text.Tertiary
			switch {
			case !checked:
				bg = scopedControlFill(c, t, tile)
			case item.Deferred || tone == ToneWarning:
				bg = Color(t.Color.Warning.Subtle)
				fg, hintFg = t.Color.Warning.TextStrong, t.Color.Warning.Text
			case tone == ToneSuccess:
				bg = Color(t.Color.Success.Subtle)
				fg, hintFg = t.Color.Success.Text, t.Color.Success.Text
			default:
				bg = Color(t.Color.Danger.Subtle)
				fg, hintFg = t.Color.Danger.Text, t.Color.Danger.Text
			}
			SurfaceBorder(tile, bg, t.Size.Hairline, Color(t.Color.Border.Outline))
			if tile.FocusVisible() {
				FocusOutline(tile, t.Radius.ControlSm, t)
			}
			tile.Children(func() {
				ui.Row(c).Gap(t.Space.XS).AlignItems(ui.Center).PassThrough().Children(func() {
					if checked {
						ui.Icon(c, IconSVG(IconCheck)).Size(t.Size.IconSm, t.Size.IconSm).TextColor(Color(fg)).PassThrough()
					} else {
						ui.Box(c).Size(t.Size.Dot, t.Size.Dot).Radius(t.Radius.Hair).
							Border(t.Size.Hairline, Color(t.Color.Border.ControlHover)).PassThrough()
					}
					ui.Text(c, item.Label).FontSize(t.Font.Size.Footnote).FontWeight(t.Font.Weight.Semibold).
						TextColor(Color(fg)).SingleLine().PassThrough()
				})
				ui.Text(c, item.Hint).FontSize(t.Font.Size.Caption).TextColor(Color(hintFg)).SingleLine().Ellipsis("…").PassThrough()
			})
			if tile.Clicked() && onToggle != nil {
				onToggle(item.ID, !checked)
			}
		}
	})
}

type DirectoryListEditorProps struct {
	Title, Description string
	Icon               IconName
	OnAdd              func()
	OnRemove           func(index int)
}

// DirectoryListEditor renders one local directory allowlist group: a title row
// with the count and the add action, then the chosen paths. Callers stack the
// groups inside one shared panel, separated by a Divider.
func DirectoryListEditor(c *ui.Context, paths []string, props DirectoryListEditorProps) ui.Element {
	t := theme.Current()
	return ui.Column(c).FillWidth().Padding(t.Space.SM, t.Space.MD).Gap(t.Space.SM).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
			IconTile(c, IconTileProps{Size: SizeSm}, func() { Icon(c, props.Icon, IconProps{Size: SizeSm}) })
			IconLabelColumn(c, SizeSm).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Space.XS).Children(func() {
					Text(c, props.Title, TextProps{Style: TextBody}).FontWeight(t.Font.Weight.Semibold).SingleLine()
					count := locales.T("messageNoneAdded")
					if len(paths) > 0 {
						count = fmt.Sprintf(locales.T("message2"), len(paths))
					}
					Badge(c, count, BadgeProps{})
				})
				Text(c, props.Description, TextProps{Style: TextCaption, Tone: ToneSecondary})
			})
			if Button(c.Key("add"), locales.T("messageAddDirectory"), ButtonProps{Variant: ButtonPlain, Size: SizeSm, Icon: IconPlus}).
				TextColor(Color(t.Color.Text.Accent)).Clicked() && props.OnAdd != nil {
				props.OnAdd()
			}
		})
		if len(paths) == 0 {
			return
		}
		// Paths align with the title text, past the icon tile.
		pad := t.Space.XS - t.Size.Hairline
		ui.Column(c).FillWidth().PaddingStart(t.Size.ControlSm + t.Space.SM).Gap(t.Space.XS).Children(func() {
			for idx, dir := range paths {
				removeIdx := idx
				dirPath := dir
				Inset(c, InsetProps{Compact: true}).Key(dirPath).FillWidth().Shrink(0).Padding(pad, pad, pad, t.Space.SM).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.SM).Children(func() {
						Icon(c, IconFolder, IconProps{Size: SizeSm})
						Text(c, dirPath, TextProps{Style: TextMono}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if IconButton(c, IconClose, IconButtonProps{Key: "rm", Label: locales.T("messageRemoveDirectory") + dirPath, Size: SizeXs, Variant: IconOnGroup, ControlInset: t.Space.XS}).Clicked() && props.OnRemove != nil {
							props.OnRemove(removeIdx)
						}
					})
				})
			}
		})
	})
}

type OneTimeSecretProps struct {
	KeyName, Secret, ConfigJSON string
	Confirmed                   *bool
	Motion                      MotionMode
	OnCopySecret, OnCopyConfig  func()
}

// OneTimeSecretCard renders the post-creation one-time secret view inside the Key modal.
func OneTimeSecretCard(c *ui.Context, props OneTimeSecretProps) ui.Element {
	return ui.Column(c).FillWidth().Gap(theme.SpaceSM).Children(func() {
		Banner(c, locales.T("messageCopyAndSaveThisKeySecurelyItsPlainTextCannotBeViewedAgain"), BannerProps{
			Tone: ToneWarning, Icon: IconSVG(IconAlertCircle),
		})
		ui.Column(c).FillWidth().Gap(theme.SpaceXS).Children(func() {
			Text(c, locales.Named("mcpPlainTextKeyName", "name", props.KeyName), TextProps{Style: TextFootnote, Tone: ToneSecondary})
			copyRes := CopyField(c, props.Secret, CopyFieldProps{
				Key: "secret-copy", Label: locales.T("messageCopyAccessKey"), ButtonLabel: locales.T("messageCopyKey"), Fill: true,
			})
			if copyRes.Copied && props.OnCopySecret != nil {
				props.OnCopySecret()
			}
		})
		if CodeBlock(c.Key("config"), locales.T("messageClientConfigurationReplaceTheKeyPlaceholder"), props.ConfigJSON).Copy && props.OnCopyConfig != nil {
			props.OnCopyConfig()
		}
		if props.Confirmed != nil {
			Checkbox(c, props.Confirmed, locales.T("messageIHaveCopiedAndSecurelySavedTheKey"), CheckProps{Motion: props.Motion})
		}
	})
}
