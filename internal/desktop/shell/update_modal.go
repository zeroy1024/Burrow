package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

var (
	updateDownloadIcon = uikit.IconSVG(uikit.IconDownload)
	updateRefreshIcon  = uikit.IconSVG(uikit.IconRefresh)
	updateCheckIcon    = uikit.IconSVG(uikit.IconCheckCircle)
	updateAlertIcon    = uikit.IconSVG(uikit.IconAlertCircle)
	updateInfoIcon     = uikit.IconSVG(uikit.IconInfo)
)

func (s *Shell) checkForUpdates() {
	if s.updater == nil || !s.businessReady() || s.settings.ActiveModal() == "migration-dialog" {
		return
	}
	s.showMainWindow()
	s.updater.CheckForUpdates()
}

func (s *Shell) openUpdateModal() {
	if s.updater == nil {
		return
	}
	s.showMainWindow()
	s.updateModalOpen = true
	s.updateNotesScroll.Y = 0
	s.Invalidate()
}

func (s *Shell) onUpdaterChange(_ desktophost.UpdateSnapshot) {
	s.RunOnUI(func() {
		s.Invalidate()
	})
}

func (s *Shell) onUpdaterPresent(snap desktophost.UpdateSnapshot) {
	s.RunOnUI(func() {
		if !s.workspaceVisible() {
			return
		}
		if snap.UserInitiated {
			s.openUpdateModal()
			return
		}
		if s.window != nil && s.window.IsVisible() && !s.AnyModalOpen() {
			s.openUpdateModal()
			return
		}
		s.Invalidate()
	})
}

func (s *Shell) renderUpdateModal(c *ui.Context) {
	if !s.updateModalOpen || s.updater == nil {
		return
	}
	snap := s.updater.Snapshot()
	if snap.Phase == desktophost.UpdateIdle {
		s.updateModalOpen = false
		return
	}

	t := theme.Current()
	title, subtitle, icon := s.updateModalHeading(snap)
	open := true
	installing := snap.Phase == desktophost.UpdateInstalling

	result := uikit.Modal(
		c.Key("update-modal"),
		&open,
		uikit.ModalProps{
			Controller:      &s.updateModal,
			Title:           title,
			Subtitle:        subtitle,
			Icon:            icon,
			Width:           t.Size.Modal,
			DismissDisabled: installing,
			Motion:          s.motion(c),
			Footer: func(parts uikit.ModalParts) {
				s.renderUpdateModalFooter(c, parts, snap)
			},
		},
		func(parts uikit.ModalParts) {
			uikit.ModalBody(c).Children(func() {
				s.renderUpdateModalBody(c, parts, snap)
			})
		},
	)

	if result.Dismissed || !open {
		s.updateModalOpen = false
		s.updateNotesScroll.Y = 0
		if snap.Phase == desktophost.UpdateChecking {
			s.updater.Cancel()
		} else {
			s.updater.Dismiss()
		}
	}
}

func (s *Shell) updateModalHeading(snap desktophost.UpdateSnapshot) (title, subtitle string, icon *ui.SVG) {
	currentVersion := fmt.Sprintf(locales.T("updateCurrentVersion"), s.appVersion)
	switch snap.Phase {
	case desktophost.UpdateChecking:
		return locales.T("updateChecking"), currentVersion, updateRefreshIcon
	case desktophost.UpdateUpToDate:
		return locales.T("updateUpToDateTitle"), currentVersion, updateCheckIcon
	case desktophost.UpdateUnavailable:
		return locales.T("updateUnavailableTitle"), currentVersion, updateInfoIcon
	case desktophost.UpdateAvailable:
		return fmt.Sprintf(locales.T("updateAvailableTitle"), snap.Version), currentVersion, updateDownloadIcon
	case desktophost.UpdateDownloading:
		return locales.T("updateDownloadingTitle"), snap.Version, updateDownloadIcon
	case desktophost.UpdateInstalling:
		return locales.T("updateInstallingTitle"), snap.Version, updateDownloadIcon
	case desktophost.UpdateReadyToRelaunch:
		return locales.T("updateReadyTitle"), snap.Version, updateCheckIcon
	case desktophost.UpdateError:
		if snap.ErrorStage == desktophost.UpdateErrorInstall {
			return locales.T("updateInstallFailedTitle"), snap.Version, updateAlertIcon
		}
		return locales.T("updateCheckFailedTitle"), currentVersion, updateAlertIcon
	default:
		return locales.T("updateTitle"), currentVersion, updateInfoIcon
	}
}

func (s *Shell) renderUpdateModalBody(c *ui.Context, parts uikit.ModalParts, snap desktophost.UpdateSnapshot) {
	t := theme.Current()
	motion := s.motion(c)
	switch snap.Phase {
	case desktophost.UpdateChecking:
		uikit.Progress(c, uikit.ProgressProps{
			Value:  -1,
			Motion: motion,
			Label:  locales.T("updateChecking"),
		})

	case desktophost.UpdateUpToDate:
		uikit.Text(c, fmt.Sprintf(locales.T("updateUpToDateMessage"), s.appVersion), uikit.TextProps{})

	case desktophost.UpdateUnavailable:
		msg := locales.T("updateUnavailableInstall")
		if snap.DevBuild {
			msg = locales.T("updateUnavailableDev")
		}
		uikit.Text(c, msg, uikit.TextProps{})

	case desktophost.UpdateAvailable:
		if missing := s.core.PluginPreflight(s.catalog.HasSources(), false); len(missing) > 0 {
			uikit.Banner(c, locales.Named("pluginRequired", "names", strings.Join(missing, ", ")), uikit.BannerProps{Tone: uikit.ToneWarning, Icon: updateAlertIcon})
		}
		localized := desktophost.ExtractLocalizedNotes(snap.Notes, locales.Locale())
		if blocks := desktophost.ParseReleaseNotes(localized); len(blocks) > 0 {
			uikit.Text(c, locales.T("updateReleaseNotes"), uikit.TextProps{
				Style: uikit.TextLabel,
				Tone:  uikit.ToneSecondary,
			})
			reserve := (18 + t.Size.ModalIconTile + 14) + (14 + t.Size.Control + 16) + 96
			maxH := min(float32(280), max(float32(120), parts.Bounds.MaxHeight-reserve))
			ui.Box(c).FillWidth().Radius(t.Radius.Card).
				Background(uikit.Color(t.Color.Surface.SettingsGroup)).
				Border(t.Size.Divider, uikit.Color(t.Color.Border.Outline)).
				Padding(10, 12).
				Children(func() {
					viewer := ui.Scroll(c).Key("update-notes-scroll").FillWidth().MaxHeight(maxH).
						TrackScroll(&s.updateNotesScroll).Children(func() {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							for idx, block := range blocks {
								s.renderReleaseNoteBlock(c.Key(idx), block)
							}
						})
					})
					uikit.Scrollbars(c, parts.Panel, viewer, &s.updateNotesScroll, uikit.ScrollbarProps{
						Label: locales.T("updateReleaseNotesScrollbar"),
					})
				})
		}
		autoDownloads := snap.AutomaticDownloads
		if uikit.Checkbox(c, &autoDownloads, locales.T("updateAutomaticDownloads"), uikit.CheckProps{
			Motion: motion,
		}).Changed() {
			s.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), s.updater.SetAutomaticDownloads(autoDownloads))
		}

	case desktophost.UpdateDownloading:
		var msg string
		value := float32(-1)
		if snap.Total > 0 {
			msg = fmt.Sprintf(
				locales.T("updateDownloadingProgress"),
				snap.Version,
				desktophost.FormatUpdateBytes(snap.Downloaded),
				desktophost.FormatUpdateBytes(snap.Total),
			)
			value = float32(snap.Downloaded) / float32(snap.Total)
		} else {
			msg = fmt.Sprintf(locales.T("updateDownloadingVersion"), snap.Version)
		}
		uikit.Text(c, msg, uikit.TextProps{Tone: uikit.ToneSecondary})
		uikit.Progress(c, uikit.ProgressProps{
			Value:  value,
			Motion: motion,
			Label:  locales.T("updateDownloadingTitle"),
		})

	case desktophost.UpdateInstalling:
		uikit.Text(c, fmt.Sprintf(locales.T("updateInstallingMessage"), snap.Version), uikit.TextProps{})
		uikit.Progress(c, uikit.ProgressProps{
			Value:  -1,
			Motion: motion,
			Label:  locales.T("updateInstallingTitle"),
		})

	case desktophost.UpdateReadyToRelaunch:
		uikit.Text(c, fmt.Sprintf(locales.T("updateReadyMessage"), snap.Version), uikit.TextProps{})

	case desktophost.UpdateError:
		detail := ""
		if snap.Err != nil {
			detail = strings.TrimSpace(locales.ErrorText(snap.Err).String())
		}
		if detail != "" {
			uikit.Banner(c, detail, uikit.BannerProps{
				Tone: uikit.ToneDanger,
				Icon: updateAlertIcon,
			})
		}
	}
}

func (s *Shell) renderReleaseNoteBlock(c *ui.Context, block desktophost.NoteBlock) {
	switch block.Kind {
	case desktophost.NoteHeading:
		uikit.Text(c, block.Text, uikit.TextProps{Style: uikit.TextBodyStrong}).Selectable()
	case desktophost.NoteBullet:
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
			uikit.Text(c, "\u2022", uikit.TextProps{Tone: uikit.ToneSecondary}).Shrink(0)
			uikit.Text(c, block.Text, uikit.TextProps{}).Grow(1).MinWidth(0).Selectable()
		})
	default:
		uikit.Text(c, block.Text, uikit.TextProps{}).Selectable()
	}
}

func (s *Shell) renderUpdateModalFooter(c *ui.Context, parts uikit.ModalParts, snap desktophost.UpdateSnapshot) {
	switch snap.Phase {
	case desktophost.UpdateChecking:
		uikit.ModalFooter(c).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(func() {
				s.updater.Cancel()
				parts.Close()
			})
		})

	case desktophost.UpdateUpToDate, desktophost.UpdateUnavailable:
		uikit.ModalFooter(c).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).
				OnClick(parts.RequestDismiss)
		})

	case desktophost.UpdateAvailable:
		uikit.ModalFooter(c).Children(func() {
			uikit.Button(c, locales.T("updateSkipVersion"), uikit.ButtonProps{}).OnClick(func() {
				if err := s.updater.SkipAvailableVersion(); err != nil {
					s.persistenceNotice(locales.Fn("messageUnableToSaveSettings"), err)
					return
				}
				parts.Close()
			})
			ui.Spacer(c)
			uikit.Button(c, locales.T("updateRemindLater"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			uikit.Button(c, locales.T("updateInstallAction"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).
				OnClick(s.updater.InstallUpdate)
		})

	case desktophost.UpdateDownloading:
		uikit.ModalFooter(c).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(s.updater.Cancel)
		})

	case desktophost.UpdateInstalling:
		// Installation cannot be canceled mid-flight.

	case desktophost.UpdateReadyToRelaunch:
		uikit.ModalFooter(c).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("updateLater"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			uikit.Button(c, locales.T("updateRelaunchNow"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).
				OnClick(func() {
					parts.Close()
					s.RequestRelaunch()
				})
		})

	case desktophost.UpdateError:
		uikit.ModalFooter(c).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			uikit.Button(c, locales.T("messageRetry"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(func() {
				if snap.ErrorStage == desktophost.UpdateErrorInstall {
					s.updater.InstallUpdate()
				} else {
					s.updater.CheckForUpdates()
				}
			})
		})
	}
}
