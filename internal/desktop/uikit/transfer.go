package uikit

import (
	"image/color"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
)

func TransferDock(c *ui.Context) ui.Element {
	return ui.Column(c).Key("transfer-dock").Shrink(0)
}

func TransferDockCard(c *ui.Context) ui.Element {
	t := theme.Current()

	card := ui.Column(c).Key("transfer-dock-card").Fill().MinHeight(0).Radius(t.Radius.Card)
	if BackdropTranslucent(c) {
		Shadow(card.Background(Color(t.Color.Surface.Card).Alpha(t.Opacity.CardFrosted)), t.Shadow.CardTranslucent)
	} else {
		Shadow(card.Background(Color(t.Color.Surface.Card)), t.Shadow.CardInset)
	}
	return card.Clip()
}

func TransferDockEmpty(c *ui.Context, message string) ui.Element {
	t := theme.Current()
	return Text(c, message, TextProps{Style: TextFootnote, Tone: ToneSecondary}).
		Height(t.Size.DockRow).Padding(12).TextColor(Color(t.Color.Text.Secondary))
}

func TransferDockDivider(c *ui.Context, label, hint string) ui.Element {
	return Tip(c, ui.Box(c).Key("transfer-dock-divider").Absolute().Left(0).Right(0).
		Top(-8).Height(8).Cursor(ui.CursorResizeNS).Focusable().FocusRing(false).Role(ui.RoleSplitter).Label(label), hint)
}

func TransferDockGrip(c *ui.Context, divider ui.Element, active bool) {
	p := theme.Current()
	ink := p.Color.Text.Placeholder
	if active {
		ink = p.Color.Accent.Indicator
	}
	divider.Center().Children(func() {
		ui.Box(c).Size(p.Size.SplitGripHeight, 4).Radius(4).Background(Color(ink)).PassThrough()
	})
}

func TransferHeader(c *ui.Context) ui.Element {
	t := theme.Current()
	return ui.Row(c).Height(t.Size.DockHeader).Shrink(0).Padding(0, 8).Gap(6).AlignItems(ui.Center)
}

func TransferHeaderTitle(c *ui.Context, title string, icon *ui.SVG) {
	t := theme.Current()
	ui.Icon(c, icon).Size(t.Size.Icon, t.Size.Icon).TextColor(Color(t.Color.Accent.Indicator))
	Text(c, title, TextProps{Style: TextBodyStrong}).FontWeight(t.Font.Weight.Semibold).SingleLine()
}

func TransferHeaderSummary(c *ui.Context, summary string) ui.Element {
	t := theme.Current()
	return Text(c, summary, TextProps{Style: TextFootnote, Tone: ToneSecondary}).
		TextColor(Color(t.Color.Text.Secondary)).SingleLine().Shrink(1)
}

func TransferFilters(c *ui.Context, label string, selected *int, items []SegItem, motion MotionMode) ui.Element {
	return CountTabs(c, selected, items, motion).Label(label)
}

func TransferAction(c *ui.Context, key, label string, icon *ui.SVG, disabled bool) ui.Element {
	t := theme.Current()
	surface := *t
	surface.Color.Icon.Default = t.Color.Icon.Subtle
	return IconButton(c, icon, IconButtonProps{Key: key, Label: label, Size: SizeSm, Disabled: disabled, Surface: &surface})
}

type transferRowProps struct {
	Key   any
	Zebra bool
}

func transferRowShell(c *ui.Context, props transferRowProps) ui.Element {
	t := theme.Current()

	row := ui.Row(c).Key(props.Key).Height(t.Size.DockRow).Shrink(0).FillWidth().Padding(0, 12).
		Gap(8).AlignItems(ui.Center).Radius(t.Radius.ControlSm)
	if props.Zebra {
		zebra := t.Color.Surface.Zebra
		if BackdropTranslucent(c) {
			zebra = t.Color.Glass.Zebra
		}
		row.Background(Color(zebra))
	}
	return row
}

func TransferIcon(c *ui.Context, icon *ui.SVG, background, foreground color.NRGBA) ui.Element {
	t := theme.Current()
	return IconTile(c, IconTileProps{Background: background}, func() {
		ui.Icon(c, icon).Size(t.Size.Icon, t.Size.Icon).TextColor(Color(foreground))
	})
}

func TransferNameColumn(c *ui.Context) ui.Element {
	return ui.Column(c).Grow(1).MinWidth(0).Gap(2)
}

func TransferName(c *ui.Context, name string) ui.Element {
	t := theme.Current()
	return Text(c, name, TextProps{Style: TextBodyStrong}).FontSize(t.Font.Size.Body).TextColor(Color(t.Color.Text.Primary)).SingleLine()
}

func TransferPath(c *ui.Context, path string) ui.Element {
	t := theme.Current()
	return MiddleLabel(c, path, MiddleLabelProps{
		Font:  ui.Font{Family: t.Font.Family.Mono, Size: t.Font.Size.Caption},
		Color: Color(t.Color.Text.Secondary), Path: true,
	}).FillWidth()
}

func TransferProgressColumn(c *ui.Context, amount, percent string, progress func()) ui.Element {
	t := theme.Current()

	return ui.Column(c).Width(t.Size.TransferProgressWidth).Shrink(0).Gap(3).Children(func() {
		ui.Row(c).FillWidth().Children(func() {
			TransferDetail(c, amount, t.Color.Text.Secondary, false)
			ui.Spacer(c)
			TransferDetail(c, percent, t.Color.Text.Secondary, false)
		})
		progress()
	})
}

func TransferSpeedColumn(c *ui.Context) ui.Element {
	return ui.Column(c).Width(theme.Current().Size.TransferSpeedWidth).Shrink(0).Gap(2)
}

func TransferDetail(c *ui.Context, text string, foreground color.NRGBA, tooltip bool) ui.Element {
	item := Text(c, text, TextProps{Style: TextFootnote}).FontSize(theme.Current().Font.Size.Caption).TextColor(Color(foreground)).SingleLine()
	if tooltip {
		return Tip(c, item, text)
	}
	return item
}

func TransferStatus(c *ui.Context) ui.Element {
	return ui.Row(c).Width(theme.Current().Size.TransferStatusWidth).Shrink(0).Justify(ui.End).AlignItems(ui.Center)
}

func TransferActions(c *ui.Context) ui.Element {
	t := theme.Current()

	return ui.Row(c).Key("transfer-actions").Width(2*t.Size.ControlSm + 8).Shrink(0).Gap(8).Justify(ui.End).AlignItems(ui.Center)
}

type TransferState uint8

const (
	TransferQueued TransferState = iota
	TransferRunning
	TransferPaused
	TransferDone
	TransferFailed
)

// Transfer is a display snapshot. Queue ownership, elapsed time and task
// operations remain in the application that consumes TransferRowResult.
type Transfer struct {
	Key                                                          any
	Name, SourcePath, TargetPath                                 string
	Amount, Percent, Speed, Remaining, Elapsed, Completed, Error string
	Value                                                        float32
	State                                                        TransferState
	Download, Zebra, Disabled                                    bool
	Motion                                                       MotionMode
}

type TransferRowResult struct {
	Root                                 ui.Element
	Pause, Resume, Retry, Reveal, Cancel bool
}

func TransferRow(c *ui.Context, transfer *Transfer) TransferRowResult {
	t := theme.Current()

	result := TransferRowResult{Root: transferRowShell(c, transferRowProps{Key: transfer.Key, Zebra: transfer.Zebra}).Disabled(transfer.Disabled)}
	StyleDisabled(result.Root, transfer.Disabled)
	row := result.Root
	compact := row.Bounds().W < t.Size.FileCompactWidth
	progressTone, status := ProgressPaused, StatusPaused
	icon, bg, ink := IconUpload, t.Color.Accent.Subtle, t.Color.Accent.Indicator
	if transfer.Download {
		icon, bg, ink = IconDownload, t.Color.Surface.Control, t.Color.Text.Muted
	}
	switch transfer.State {
	case TransferRunning:
		progressTone, status = ProgressRunning, StatusRunning
	case TransferPaused:
		progressTone, status = ProgressPaused, StatusPaused
	case TransferDone:
		progressTone, status = ProgressDone, StatusDone
		icon, bg, ink = IconCheck, t.Color.Success.Subtle, t.Color.Success.Text
	case TransferFailed:
		progressTone, status = ProgressError, StatusError
		icon, bg, ink = IconAlertCircle, t.Color.Danger.Subtle, t.Color.Danger.Text
	}
	progress := func() {
		progressSpring := Spring(t.Motion.Spring.Smooth)
		progressSpring.Precision = 0.003
		Progress(c, ProgressProps{Value: transfer.Value, Tone: progressTone, Motion: transfer.Motion, Label: transfer.Name + locales.T("messageTransferProgress"), Animation: ui.Animation{Spring: progressSpring}})
	}
	row.Children(func() {
		TransferIcon(c, IconSVG(icon), bg, ink)
		TransferNameColumn(c).Children(func() {
			TransferName(c, transfer.Name)
			if !compact {
				TransferPath(c, transfer.SourcePath+" → "+transfer.TargetPath)
				return
			}
			detail := transfer.Amount + " · " + transfer.Percent
			foreground := t.Color.Text.Secondary
			switch transfer.State {
			case TransferRunning:
				detail += " · " + transfer.Remaining
			case TransferDone:
				detail = transfer.TargetPath
			case TransferFailed:
				detail, foreground = transfer.Error, t.Color.Danger.Text
			}
			TransferDetail(c, detail, foreground, true)
			if transfer.State != TransferDone && transfer.State != TransferFailed {
				progress()
			}
		})
		if !compact {
			TransferProgressColumn(c, transfer.Amount, transfer.Percent, progress)
			TransferSpeedColumn(c).Children(func() {
				primary, secondary, foreground := transfer.Speed, transfer.Remaining, t.Color.Text.Secondary
				switch transfer.State {
				case TransferRunning:
					foreground = t.Color.Text.Accent
				case TransferDone:
					primary, secondary = transfer.Elapsed, transfer.Completed
				case TransferFailed:
					primary, secondary = locales.T("messageTransferFailed2"), transfer.Error
				}
				TransferDetail(c, primary, foreground, false)
				TransferDetail(c, secondary, t.Color.Text.Secondary, true)
			})
		}
		TransferStatus(c).Children(func() {
			if compact && transfer.State == TransferRunning {
				TransferDetail(c, transfer.Speed, t.Color.Text.Accent, false)
			} else if transfer.State == TransferQueued {
				Badge(c, locales.T("messageQueued"), BadgeProps{Tone: ToneMuted, Dot: true})
			} else {
				StatusPill(c, status)
			}
		})
		TransferActions(c).Children(func() {
			if transfer.State == TransferDone {
				result.Reveal = TransferAction(c, "reveal", locales.T("messageShowInFolder"), IconSVG(IconFolder), transfer.Disabled).Clicked()
				return
			}
			icon, label := IconPause, locales.T("messagePauseTransfer")
			if transfer.State == TransferPaused {
				icon, label = IconPlay, locales.T("messageResumeTransfer")
			}
			if transfer.State == TransferFailed {
				icon, label = IconRetry, locales.T("messageRetryTransfer")
			}
			if TransferAction(c, "toggle-transfer", label, IconSVG(icon), transfer.Disabled).Clicked() {
				switch transfer.State {
				case TransferPaused:
					result.Resume = true
				case TransferFailed:
					result.Retry = true
				default:
					result.Pause = true
				}
			}
			label = locales.T("messageCancelTransfer")
			if transfer.State == TransferFailed {
				label = locales.T("messageRemoveFailedTask")
			}
			result.Cancel = TransferAction(c, "remove-transfer", label, IconSVG(IconClose), transfer.Disabled).Clicked()
		})
	})
	return result
}
