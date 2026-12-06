package uikit

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
)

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
		label = locales.MessageCopy() + value
	}
	root := ui.ButtonBase(c).Height(t.Size.ControlSm).Gap(t.Space.N6).
		Radius(t.Radius.ControlSm).AlignItems(ui.Center).FocusRing(false).Label(label)
	if props.Plain {
		root.Padding(0, t.Space.N6).Background(ui.Transparent).Justify(ui.Start)
	} else {
		root.Padding(0, t.Space.N8).Border(t.Size.Hairline, Color(t.Color.Border.Control)).
			Background(Color(t.Color.Surface.Sunken))
	}
	if props.Key != nil {
		root.Key(props.Key)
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
	if root.Hovered() {
		root.Background(Color(t.Color.State.Hover))
	}
	if root.FocusVisible() {
		Shadow(root, t.C.Button.FocusShadow)
	}
	root.Children(func() {
		text := ui.Text(c, value).Font(strings.Join(t.Font.Family.Mono, ", ")).FontSize(t.Font.Size.Footnote).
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
		}
		if props.ButtonLabel != "" {
			btnText := props.ButtonLabel
			if copied {
				btnText = locales.MessageCopied()
			}
			ui.Row(c).Gap(t.Space.N4).AlignItems(ui.Center).PassThrough().Children(func() {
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
	trigger := ui.ButtonBase(c).Height(t.Size.ControlSm).Padding(0, t.Space.N10).Gap(t.Space.N6).
		Radius(t.Radius.ControlSm).Border(t.Size.Hairline, Color(t.Color.Border.Control)).
		Background(Color(t.Color.Surface.Card)).AlignItems(ui.Center).FocusRing(false).Label(aria)
	if props.Key != nil {
		trigger.Key(props.Key)
	}
	if trigger.Hovered() {
		trigger.Background(Color(t.Color.State.Hover))
	}
	if trigger.FocusVisible() {
		Shadow(trigger, t.C.Button.FocusShadow)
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
		summary = locales.McpPaginationSummary(props.Total, pageSize)
	}
	return ui.Row(c).FillWidth().Height(t.Size.StatusBar+t.Space.N8).Shrink(0).
		Padding(0, t.Space.N14).BorderWidth(t.Size.Divider, 0, 0, 0).BorderColor(Color(t.Color.Border.Divider)).
		AlignItems(ui.Center).Gap(t.Space.N8).Children(func() {
		ui.Text(c, summary).FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Secondary)).FontFeatures("tnum")
		ui.Spacer(c)
		prev := IconButton(c.Key("prev"), IconArrowLeft, IconButtonProps{Label: locales.MessagePreviousPage(), Size: SizeXs, Disabled: *page <= 1})
		if prev.Clicked() && *page > 1 {
			*page--
		}
		for _, slot := range paginationSlots(*page, totalPages) {
			if slot <= 0 {
				ui.Text(c.Key(slot), "…").FontSize(t.Font.Size.Footnote).TextColor(Color(t.Color.Text.Tertiary)).Padding(0, t.Space.N4)
				continue
			}
			pageNum := slot
			active := *page == pageNum
			btn := ui.ButtonBase(c.Key(pageNum)).Size(t.Size.ControlXs, t.Size.ControlXs).Radius(t.Radius.ControlSm).
				Center().FocusRing(false).Label(locales.McpPageNumber(pageNum))
			bg, fg := ui.Transparent, Color(t.Color.Text.Secondary)
			if active {
				bg, fg = Color(t.Color.Accent.Solid), Color(t.Color.Text.OnAccent)
			} else if btn.Hovered() {
				bg, fg = Color(t.Color.State.Hover), Color(t.Color.Text.Primary)
			}
			btn.Background(bg).TextColor(fg)
			if btn.FocusVisible() {
				Shadow(btn, t.C.Button.FocusShadow)
			}
			btn.Children(func() {
				ui.Text(c, strconv.Itoa(pageNum)).FontSize(t.Font.Size.Footnote).FontWeight(t.Font.Weight.Semibold).
					FontFeatures("tnum").SingleLine().PassThrough()
			})
			if btn.Clicked() {
				*page = pageNum
			}
		}
		next := IconButton(c.Key("next"), IconArrowRight, IconButtonProps{Label: locales.MessageNextPage(), Size: SizeXs, Disabled: *page >= totalPages})
		if next.Clicked() && *page < totalPages {
			*page++
		}
	})
}

func paginationSlots(page, totalPages int) []int {
	if totalPages <= 7 {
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
	slots := make([]int, 0, 9)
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
			ui.Row(c).Key(idx).FillWidth().Gap(t.Space.N10).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Width(t.Space.N14).Shrink(0).AlignItems(ui.Center).Children(func() {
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
					dot := ui.Box(c).Size(t.Size.Dot, t.Size.Dot).Radius(t.Radius.Pill).Margin(t.Space.N4, 0, 0, 0)
					if item.Pending {
						dot.Border(t.Size.Hairline*2, Color(dotColor))
					} else {
						dot.Background(Color(dotColor))
					}
					if !last {
						ui.Box(c).Width(t.Size.Divider).Grow(1).MinHeight(t.Space.N12).Background(Color(t.Color.Border.Subtle))
					}
				})
				ui.Row(c).Grow(1).MinWidth(0).Padding(0, 0, t.Space.N8, 0).Gap(t.Space.N8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, item.Stage).FontSize(t.Font.Size.Small).FontWeight(t.Font.Weight.Semibold).
						TextColor(Color(t.Color.Text.Primary)).Shrink(0)
					ui.Text(c, item.Detail).Grow(1).MinWidth(0).FontSize(t.Font.Size.Footnote).
						TextColor(Color(t.Color.Text.Secondary)).SingleLine().Ellipsis("…")
					if item.Time != "" {
						ui.Text(c, item.Time).Font(strings.Join(t.Font.Family.Mono, ", ")).FontSize(t.Font.Size.Caption).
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
// Key authorization modal as one bordered panel with row dividers. empty is
// shown in place of rows when there are none.
func PermissionMatrix(
	c *ui.Context, rows []PermissionMatrixRow, empty string, motion MotionMode,
	onToggle func(id, capability string, enabled bool),
) ui.Element {
	t := theme.Current()
	colW := t.C.Mcp.PermissionColumn
	return Inset(c, InsetProps{Raised: true}).FillWidth().Padding(0).Clip().Children(func() {
		ui.Row(c).FillWidth().Height(t.Size.ControlLg).Padding(0, t.Space.N12).Gap(t.Space.N4).
			Background(Color(t.Color.Surface.Sunken)).AlignItems(ui.Center).Children(func() {
			Text(c, locales.MessageConnect(), TextProps{Style: TextFootnote, Tone: ToneSecondary}).
				FontWeight(t.Font.Weight.Medium).Grow(1).MinWidth(0)
			for _, header := range []string{locales.MessageFileRead(), locales.MessageFileWrite(), locales.MessageCommandExecution()} {
				Text(c, header, TextProps{Style: TextFootnote, Tone: ToneSecondary}).
					FontWeight(t.Font.Weight.Medium).Width(colW).Shrink(0).TextAlign(ui.Center)
			}
		})
		Divider(c)
		if len(rows) == 0 {
			ui.Box(c).FillWidth().Padding(t.Space.N18, t.Space.N12).Center().Children(func() {
				Text(c, empty, TextProps{Style: TextSmall, Tone: ToneSecondary})
			})
			return
		}
		for index, row := range rows {
			item := row
			if index > 0 {
				Divider(c)
			}
			ui.Column(c).Key(item.ID).FillWidth().Padding(t.Space.N8, t.Space.N12).Gap(t.Space.N6).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.N4).Children(func() {
					ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Space.N10).Children(func() {
						kind := ProtocolFTP
						switch item.Protocol {
						case "ssh":
							kind = ProtocolSSH
						case "sftp":
							kind = ProtocolSFTP
						}
						ProtocolIcon(c, kind, SizeSm)
						ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.N2).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.N6).Children(func() {
								Text(c, item.Name, TextProps{Style: TextBody}).FontWeight(t.Font.Weight.Semibold).
									SingleLine().Ellipsis("…").MinWidth(0)
								if item.Merged > 1 {
									Badge(c, locales.McpMergedConfigurations(item.Merged), BadgeProps{Tone: ToneMuted})
								}
							})
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.N6).Children(func() {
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
									Label(locales.McpCapabilityUnsupported(strings.ToUpper(item.Protocol), capLabel))
								return
							}
							val := current
							check := Checkbox(c, &val, item.Name+" "+capLabel, CheckProps{HideLabel: true, Motion: motion})
							if check.Changed() && onToggle != nil {
								onToggle(item.ID, capKey, val)
							}
						})
					}
					cell("read", locales.MessageFileRead(), item.SupportsFiles, item.AllowRead)
					cell("write", locales.MessageFileWrite(), item.SupportsFiles, item.AllowWrite)
					cell("exec", locales.MessageCommandExecution(), item.SupportsSSH, item.AllowExec)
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
		{ID: "browse", Label: locales.MessageBrowse(), Hint: locales.MessageDirectoriesAndAttributes()},
		{ID: "read", Label: locales.MessageRead(), Hint: locales.MessageContentsAndTransfers()},
		{ID: "create", Label: locales.MessageCreate(), Hint: locales.MessageCreateAndUpload()},
		{ID: "write", Label: locales.MessageWrite(), Hint: locales.MessageModifyAndOverwrite()},
		{ID: "rename", Label: locales.MessageRename3(), Hint: locales.MessageToolNotAvailableYet(), Deferred: true},
		{ID: "move", Label: locales.MessageMove(), Hint: locales.MessageToolNotAvailableYet(), Deferred: true},
		{ID: "delete", Label: locales.CommonDelete(), Hint: locales.MessageToolNotAvailableYet(), Deferred: true},
	}
}

// PolicyActionMatrix renders the 7-action multi-select grid for a file policy path rule.
func PolicyActionMatrix(c *ui.Context, selected map[string]bool, items []PolicyActionItem, onToggle func(id string, checked bool)) ui.Element {
	t := theme.Current()
	return ui.Row(c).FillWidth().Gap(t.Space.N6).AlignItems(ui.Stretch).Children(func() {
		for _, action := range items {
			item := action
			checked := selected[item.ID]
			bg := t.Color.Surface.Card
			border := t.Color.Border.Control
			fg := t.Color.Text.Primary
			hintFg := t.Color.Text.Tertiary
			if checked {
				if item.Deferred {
					bg = t.Color.Warning.Subtle
					border = t.Color.Warning.Text
					fg = t.Color.Warning.TextStrong
					hintFg = t.Color.Warning.Text
				} else {
					bg = t.Color.Danger.Subtle
					border = t.Color.Danger.Text
					fg = t.Color.Danger.Text
					hintFg = t.Color.Danger.Text
				}
			}
			tile := ui.ButtonBase(c.Key(item.ID)).Grow(1).Basis(0).MinWidth(0).Padding(t.Space.N6, t.Space.N6).
				Radius(t.Radius.ControlSm).Background(Color(bg)).Border(t.Size.Hairline, Color(border)).
				Column().AlignItems(ui.Start).Gap(t.Space.N2).FocusRing(false).
				Role(ui.RoleCheckBox).Checked(checked).Label(locales.McpBlockAction(item.Label))
			if tile.Hovered() && !checked {
				tile.Background(Color(t.Color.State.Hover))
			}
			if tile.FocusVisible() {
				Shadow(tile, t.C.Button.FocusShadow)
			}
			tile.Children(func() {
				ui.Row(c).Gap(t.Space.N4).AlignItems(ui.Center).PassThrough().Children(func() {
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
	return ui.Column(c).FillWidth().Padding(t.Space.N10, t.Space.N8, t.Space.N10, t.Space.N12).Gap(t.Space.N8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.N10).Children(func() {
			IconTile(c, IconTileProps{Size: SizeSm}, func() { Icon(c, props.Icon, IconProps{Size: SizeSm}) })
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Space.N2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(t.Space.N6).Children(func() {
					Text(c, props.Title, TextProps{Style: TextBody}).FontWeight(t.Font.Weight.Semibold).SingleLine()
					count := locales.MessageNoneAdded()
					if len(paths) > 0 {
						count = fmt.Sprintf(locales.Message2(), len(paths))
					}
					Badge(c, count, BadgeProps{Tone: ToneMuted})
				})
				Text(c, props.Description, TextProps{Style: TextCaption, Tone: ToneSecondary})
			})
			if Button(c.Key("add"), locales.MessageAddDirectory(), ButtonProps{Variant: ButtonPlain, Size: SizeSm, Icon: IconPlus}).
				TextColor(Color(t.Color.Text.Accent)).Clicked() && props.OnAdd != nil {
				props.OnAdd()
			}
		})
		if len(paths) == 0 {
			return
		}
		// Paths align with the title text, past the icon tile.
		ui.Column(c).FillWidth().PaddingStart(t.C.IconTile.SizeSm + t.Space.N10).Gap(t.Space.N4).Children(func() {
			for idx, dir := range paths {
				removeIdx := idx
				dirPath := dir
				Inset(c, InsetProps{Compact: true}).Key(dirPath).FillWidth().Shrink(0).Padding(t.Space.N2, t.Space.N2, t.Space.N2, t.Space.N8).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space.N8).Children(func() {
						Icon(c, IconFolder, IconProps{Size: SizeSm})
						Text(c, dirPath, TextProps{Style: TextMono}).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if IconButton(c, IconClose, IconButtonProps{Key: "rm", Label: locales.MessageRemoveDirectory() + dirPath, Size: SizeXs}).Clicked() && props.OnRemove != nil {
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
	t := theme.Current()
	return ui.Column(c).FillWidth().Gap(t.Space.N10).Children(func() {
		Banner(c, locales.MessageCopyAndSaveThisKeySecurelyItsPlainTextCannotBeViewedAgain(), BannerProps{
			Tone: ToneWarning, Icon: IconSVG(IconAlertCircle),
		})
		ui.Column(c).FillWidth().Gap(t.Space.N4).Children(func() {
			Text(c, locales.McpPlainTextKeyName(props.KeyName), TextProps{Style: TextFootnote, Tone: ToneSecondary})
			copyRes := CopyField(c, props.Secret, CopyFieldProps{
				Key: "secret-copy", Label: locales.MessageCopyAccessKey(), ButtonLabel: locales.MessageCopyKey(), Fill: true,
			})
			if copyRes.Copied && props.OnCopySecret != nil {
				props.OnCopySecret()
			}
		})
		if CodeBlock(c.Key("config"), locales.MessageClientConfigurationReplaceTheKeyPlaceholder(), props.ConfigJSON).Copy && props.OnCopyConfig != nil {
			props.OnCopyConfig()
		}
		if props.Confirmed != nil {
			Checkbox(c, props.Confirmed, locales.MessageIHaveCopiedAndSecurelySavedTheKey(), CheckProps{Motion: props.Motion})
		}
	})
}
